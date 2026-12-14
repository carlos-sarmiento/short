// Command short serves short links, pastes and files on your own domain.
//
//	short -config /run/short/config.yaml          serve
//	short -config ... snapshot -to DIR            write a consistent backup copy
//	short -config ... import-kutt -from FILE.json import Kutt links (sqlite3 -json export)
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	nr "github.com/carlos-sarmiento/nebartva/go/nebartvaresource"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/carlos-sarmiento/short/internal/config"
	"github.com/carlos-sarmiento/short/internal/mcpserver"
	"github.com/carlos-sarmiento/short/internal/public"
	"github.com/carlos-sarmiento/short/internal/store"
	sweb "github.com/carlos-sarmiento/short/internal/web"
	"github.com/carlos-sarmiento/short/web"
)

var version = "dev"

func main() {
	configPath := flag.String("config", "", "path to the Kalip-rendered config file")
	flag.Parse()
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	var err error
	switch flag.Arg(0) {
	case "":
		err = serve(*configPath, log)
	case "snapshot":
		err = snapshot(*configPath, flag.Args()[1:])
	case "import-kutt":
		err = importKutt(*configPath, flag.Args()[1:])
	default:
		err = fmt.Errorf("unknown command %q", flag.Arg(0))
	}
	if err != nil {
		log.Error("short stopped", "err", err)
		os.Exit(1)
	}
}

func load(path string) (*config.Config, *store.Store, error) {
	if path == "" {
		return nil, nil, errors.New("-config is required")
	}
	cfg, err := config.Load(path)
	if err != nil {
		return nil, nil, err
	}
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		return nil, nil, err
	}
	return cfg, st, nil
}

func serve(configPath string, log *slog.Logger) error {
	cfg, st, err := load(configPath)
	if err != nil {
		return err
	}
	defer st.Close()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	authorizer := nr.NewAuthorizer(cfg.Nebartva)
	policy, err := nr.StandingAccessPolicy("short", "short access", "Create, read, change and delete short links, pastes and files on "+strings.TrimPrefix(cfg.PublicOrigin, "https://")+", including public ones anyone can fetch.")
	if err != nil {
		return err
	}
	mcpSrv := (&mcpserver.Server{Store: st, Origin: cfg.PublicOrigin, Version: version}).New()
	mcpHTTP := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpSrv }, &mcp.StreamableHTTPOptions{Logger: log, DisableLocalhostProtection: true})
	ui, err := fs.Sub(web.Dist, "dist")
	if err != nil {
		return err
	}
	api := &sweb.API{Store: st, Log: log, MaxBytes: cfg.MaxUploadBytes, Origin: cfg.PublicOrigin, UI: ui, Gate: &sweb.Gate{
		Headers: sweb.Headers{User: cfg.Browser.Headers.User, Email: cfg.Browser.Headers.Email, Name: cfg.Browser.Headers.Name, Groups: cfg.Browser.Headers.Groups, GroupSeparator: cfg.Browser.Headers.GroupSeparator},
		Origin:  cfg.PublicOrigin, Proxies: cfg.TrustedProxies(),
		AllowedGroups: cfg.Browser.AllowedGroups, CSRFKey: cfg.CSRFKeyBytes(),
	}}

	mux := http.NewServeMux()
	mux.Handle("/mcp", nr.Middleware(authorizer, nr.MiddlewareOptions{
		RejectOtherCredentials: true, Render: nr.JSONRPCRenderer, MaxBodyBytes: nr.MaximumBodyBytes,
	})(acceptStreamable(mcpHTTP)))
	nr.RegisterCallbacks(mux, cfg.Nebartva, policy, nil)
	health := func(w http.ResponseWriter, r *http.Request) {
		if err := st.Ping(r.Context()); err != nil {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("ok\n"))
	}
	mux.HandleFunc("GET /healthz", health)
	mux.HandleFunc("GET /readyz", health)
	api.Register(mux)

	pub := http.NewServeMux()
	pub.HandleFunc("GET /healthz", health)
	pub.Handle("/", &public.Handler{Store: st, Log: log})

	servers := []*http.Server{
		{Addr: cfg.Listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second},
		{Addr: cfg.PublicListen, Handler: pub, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second},
	}
	errc := make(chan error, len(servers))
	for _, s := range servers {
		go func() { errc <- s.ListenAndServe() }()
	}
	log.Info("short started", "version", version, "listen", cfg.Listen, "public_listen", cfg.PublicListen)
	select {
	case <-ctx.Done():
	case err = <-errc:
		err = fmt.Errorf("http: %w", err)
	}
	shut, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, s := range servers {
		s.Shutdown(shut)
	}
	return err
}

// acceptStreamable lets clients that send no Accept header use the
// streamable transport (the SDK insists on both types).
func acceptStreamable(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a := strings.TrimSpace(r.Header.Get("Accept")); a == "" || a == "*/*" {
			r.Header.Set("Accept", "application/json, text/event-stream")
		}
		next.ServeHTTP(w, r)
	})
}

func snapshot(configPath string, args []string) error {
	fl := flag.NewFlagSet("snapshot", flag.ContinueOnError)
	to := fl.String("to", "", "backup directory")
	if err := fl.Parse(args); err != nil {
		return err
	}
	if *to == "" {
		return errors.New("snapshot: -to is required")
	}
	_, st, err := load(configPath)
	if err != nil {
		return err
	}
	defer st.Close()
	return st.Snapshot(context.Background(), *to)
}

// kuttLink is one row of: sqlite3 -json data.sqlite "select address, target,
// description, banned, created_at from links".
type kuttLink struct {
	Address     string  `json:"address"`
	Target      string  `json:"target"`
	Description *string `json:"description"`
	Banned      int     `json:"banned"`
	CreatedAt   string  `json:"created_at"`
}

func importKutt(configPath string, args []string) error {
	fl := flag.NewFlagSet("import-kutt", flag.ContinueOnError)
	from := fl.String("from", "", "JSON export of Kutt's links table")
	if err := fl.Parse(args); err != nil {
		return err
	}
	raw, err := os.ReadFile(*from)
	if err != nil {
		return err
	}
	var links []kuttLink
	if err := json.Unmarshal(raw, &links); err != nil {
		return fmt.Errorf("import-kutt: %w", err)
	}
	_, st, err := load(configPath)
	if err != nil {
		return err
	}
	defer st.Close()
	ctx := context.Background()
	for _, l := range links {
		if l.Banned != 0 {
			fmt.Printf("skip %s: banned in Kutt\n", l.Address)
			continue
		}
		if _, err := st.Get(ctx, l.Address); err == nil {
			fmt.Printf("skip %s: already present\n", l.Address)
			continue
		}
		created, _ := time.Parse("2006-01-02 15:04:05", l.CreatedAt)
		title := "Imported from Kutt"
		if l.Description != nil && *l.Description != "" {
			title = *l.Description
		}
		// Kutt served every link without authentication, so they stay public.
		if _, err := st.Create(ctx, store.New{Slug: l.Address, Kind: store.KindLink, Visibility: store.Public, Target: l.Target, Title: title, By: "import:kutt", CreatedAt: created}); err != nil {
			return fmt.Errorf("import-kutt %s: %w", l.Address, err)
		}
		fmt.Printf("imported %s\n", l.Address)
	}
	return nil
}
