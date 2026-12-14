package web

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// CSRFHeader carries the CSRF token on writes.
const CSRFHeader = "X-Short-CSRF"

var (
	groupName  = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)
	identValue = regexp.MustCompile(`^[\x21-\x7e]{1,512}$`)
)

var machineCredentialHeaders = []string{"Authorization", "Agent-Session", "Nebartva-Request"}

// Headers names the forward-auth gateway's identity headers. An empty Email
// or Name is not read. GroupSeparator splits the groups header.
type Headers struct {
	User, Email, Name, Groups string
	GroupSeparator            string
}

// DefaultHeaders are the names Authelia sends.
var DefaultHeaders = Headers{User: "Remote-User", Email: "Remote-Email", Name: "Remote-Name", Groups: "Remote-Groups", GroupSeparator: ","}

// Gate checks the gateway identity of browser requests.
type Gate struct {
	Headers       Headers
	Origin        string
	Proxies       []netip.Addr
	AllowedGroups []string
	CSRFKey       []byte
}

// Human is a browser user verified by the gateway.
type Human struct {
	Subject, Email, Name string
}

// Principal is the audit identity.
func (h Human) Principal() string {
	return "human:" + h.Subject
}

type humanKey struct{}

func humanOf(ctx context.Context) Human {
	h, _ := ctx.Value(humanKey{}).(Human)
	return h
}

func single(h http.Header, name string) string {
	v := h.Values(name)
	if len(v) != 1 || !identValue.MatchString(v[0]) {
		return ""
	}
	return v[0]
}

func parseGroups(h http.Header, name, sep string) ([]string, bool) {
	if sep == "" {
		sep = ","
	}
	v := h.Values(name)
	if len(v) != 1 || len(v[0]) > 4096 {
		return nil, false
	}
	if strings.TrimSpace(v[0]) == "" {
		return []string{}, true
	}
	gs := strings.Split(v[0], sep)
	if len(gs) > 32 {
		return nil, false
	}
	out := make([]string, 0, len(gs))
	for _, g := range gs {
		g = strings.TrimSpace(g)
		if !groupName.MatchString(g) {
			return nil, false
		}
		if !slices.Contains(out, g) {
			out = append(out, g)
		}
	}
	return out, true
}

func displayName(h http.Header, name string) string {
	v := h.Values(name)
	if len(v) != 1 || len(v[0]) > 256 {
		return ""
	}
	// Plain UTF-8 ("Alice Smith") or percent-encoded, as gateways differ.
	n := v[0]
	if strings.Contains(n, "%") {
		if u, err := url.PathUnescape(n); err == nil {
			n = u
		}
	}
	if n == "" || !utf8.ValidString(n) || n != strings.TrimSpace(n) {
		return ""
	}
	if strings.ContainsFunc(n, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) {
		return ""
	}
	return n
}

// Check returns the verified user, or the status to answer: 401 for a
// broken gateway contract, 403 for a user in no allowed group.
func (g *Gate) Check(r *http.Request) (Human, int) {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || ap.Addr().Zone() != "" || !slices.Contains(g.Proxies, ap.Addr().Unmap()) {
		return Human{}, http.StatusUnauthorized
	}
	for _, n := range machineCredentialHeaders {
		if len(r.Header.Values(n)) > 0 {
			return Human{}, http.StatusUnauthorized
		}
	}
	h := Human{Subject: single(r.Header, g.Headers.User)}
	if h.Subject == "" {
		return Human{}, http.StatusUnauthorized
	}
	if g.Headers.Email != "" {
		h.Email = single(r.Header, g.Headers.Email)
	}
	groups, ok := parseGroups(r.Header, g.Headers.Groups, g.Headers.GroupSeparator)
	if !ok {
		return Human{}, http.StatusUnauthorized
	}
	if !slices.ContainsFunc(groups, func(x string) bool { return slices.Contains(g.AllowedGroups, x) }) {
		return Human{}, http.StatusForbidden
	}
	if g.Headers.Name != "" {
		h.Name = displayName(r.Header, g.Headers.Name)
	}
	return h, 0
}

// Token is the CSRF token bound to origin and subject.
func (g *Gate) Token(h Human) string {
	m := hmac.New(sha256.New, g.CSRFKey)
	m.Write([]byte("short-csrf/v2\x00" + g.Origin + "\x00" + h.Subject))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func sameOrigin(r *http.Request) bool {
	s := r.Header.Values("Sec-Fetch-Site")
	return len(s) == 1 && s[0] == "same-origin"
}

func (g *Gate) validWrite(r *http.Request, h Human) bool {
	o := r.Header.Values("Origin")
	if len(o) != 1 || o[0] != g.Origin {
		return false
	}
	t := r.Header.Get(CSRFHeader)
	return t != "" && hmac.Equal([]byte(t), []byte(g.Token(h)))
}

// API guards the browser JSON API: identity, same-origin Fetch Metadata on
// every request, CSRF on writes, no-store.
func (g *Gate) API(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		h, status := g.Check(r)
		switch status {
		case 0:
		case http.StatusForbidden:
			writeError(w, http.StatusForbidden, "group_not_allowed", "This account is not in a group allowed to use short.")
			return
		default:
			writeError(w, http.StatusUnauthorized, "authentication_required", "Sign in through the gateway.")
			return
		}
		if !sameOrigin(r) {
			writeError(w, http.StatusForbidden, "cross_site", "Browser API requests must be same-origin.")
			return
		}
		write := r.Method != http.MethodGet && r.Method != http.MethodHead
		if write && !g.validWrite(r, h) {
			writeError(w, http.StatusForbidden, "csrf_failed", "The request failed the CSRF or origin check. Reload the page and try again.")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), humanKey{}, h)))
	})
}

// Page guards browser navigations (UI and /p/{slug}): identity only.
func (g *Gate) Page(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, status := g.Check(r)
		switch status {
		case 0:
		case http.StatusForbidden:
			http.Error(w, "This account is not in a group allowed to use short.", http.StatusForbidden)
			return
		default:
			http.Error(w, "Sign in through the gateway.", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), humanKey{}, h)))
	})
}
