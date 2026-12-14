// Package web is the authenticated browser surface behind a forward-auth
// gateway's identity headers: the embedded UI, its JSON API under
// /api, and /p/{slug}, which serves any item (protected ones included) to a
// signed-in user.
package web

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/carlos-sarmiento/short/internal/public"
	"github.com/carlos-sarmiento/short/internal/slug"
	"github.com/carlos-sarmiento/short/internal/store"
)

// API is the browser API and UI.
type API struct {
	Store    *store.Store
	Gate     *Gate
	Log      *slog.Logger
	MaxBytes int64
	Origin   string
	// UI is the built web app (index.html plus assets).
	UI fs.FS
}

// ItemView is an item plus its share URL.
type ItemView struct {
	store.Item
	URL     string `json:"url"`
	Expired bool   `json:"expired"`
}

func (a *API) view(it store.Item) ItemView {
	u := a.Origin + "/" + it.Slug
	if it.Visibility == store.Protected {
		u = a.Origin + "/p/" + it.Slug
	}
	return ItemView{Item: it, URL: u, Expired: it.Expired(time.Now())}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": msg}})
}

func (a *API) fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "No item has that slug.")
	case errors.Is(err, store.ErrExists):
		writeError(w, http.StatusConflict, "slug_taken", "That slug is already in use.")
	case errors.Is(err, store.ErrTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", "The content is larger than the "+strconv.FormatInt(a.MaxBytes>>20, 10)+" MiB limit.")
	case errors.Is(err, store.ErrInvalid):
		writeError(w, http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), "invalid: "))
	default:
		a.Log.Error("api", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "Something went wrong on the server.")
	}
}

// Register mounts the browser routes on mux.
func (a *API) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/session", a.Gate.API(http.HandlerFunc(a.session)))
	mux.Handle("GET /api/items", a.Gate.API(http.HandlerFunc(a.list)))
	mux.Handle("POST /api/items", a.Gate.API(http.HandlerFunc(a.create)))
	mux.Handle("GET /api/items/{slug}", a.Gate.API(http.HandlerFunc(a.get)))
	mux.Handle("PATCH /api/items/{slug}", a.Gate.API(http.HandlerFunc(a.edit)))
	mux.Handle("DELETE /api/items/{slug}", a.Gate.API(http.HandlerFunc(a.remove)))
	mux.Handle("GET /api/events", a.Gate.API(http.HandlerFunc(a.events)))
	mux.Handle("/api/", a.Gate.API(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "No such API route.")
	})))
	mux.Handle("GET /p/{slug}", a.Gate.Page(http.HandlerFunc(a.protected)))
	mux.Handle("HEAD /p/{slug}", a.Gate.Page(http.HandlerFunc(a.protected)))
	mux.Handle("/", a.Gate.Page(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		a.static(w, r)
	})))
}

func (a *API) session(w http.ResponseWriter, r *http.Request) {
	h := humanOf(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"subject": h.Subject, "name": h.Name, "email": h.Email, "read_only": false,
		"csrf": a.Gate.Token(h), "origin": a.Origin, "max_upload_bytes": a.MaxBytes, "slug_pattern": slug.Pattern,
	})
}

func (a *API) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	items, total, err := a.Store.List(r.Context(), store.ListFilter{Kind: q.Get("kind"), Visibility: q.Get("visibility"), Query: q.Get("q"), Limit: limit, Offset: offset})
	if err != nil {
		a.fail(w, err)
		return
	}
	out := make([]ItemView, len(items))
	for i, it := range items {
		out[i] = a.view(it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out, "total": total})
}

func (a *API) get(w http.ResponseWriter, r *http.Request) {
	it, err := a.Store.Get(r.Context(), r.PathValue("slug"))
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, a.view(it))
}

// parseExpiry reads an RFC 3339 time; "" means none.
func parseExpiry(s string) (*time.Time, error) {
	if s == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil, errors.Join(store.ErrInvalid, errors.New("expires_at must be an RFC 3339 time"))
	}
	return &t, nil
}

type createJSON struct {
	Kind        string `json:"kind"`
	Slug        string `json:"slug"`
	Visibility  string `json:"visibility"`
	Target      string `json:"target"`
	Title       string `json:"title"`
	Content     string `json:"content"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	ExpiresAt   string `json:"expires_at"`
}

// create takes JSON for links and pastes, multipart (field "file") for files.
func (a *API) create(w http.ResponseWriter, r *http.Request) {
	by := humanOf(r.Context()).Principal()
	r.Body = http.MaxBytesReader(w, r.Body, a.MaxBytes+1<<20)
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	var n store.New
	switch ct {
	case "application/json":
		var in createJSON
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				a.fail(w, store.ErrTooLarge)
				return
			}
			writeError(w, http.StatusBadRequest, "invalid", "The request body is not valid JSON for this route.")
			return
		}
		exp, err := parseExpiry(in.ExpiresAt)
		if err != nil {
			a.fail(w, err)
			return
		}
		n = store.New{Slug: in.Slug, Kind: in.Kind, Visibility: in.Visibility, Target: in.Target, Title: in.Title, Filename: in.Filename, ContentType: in.ContentType, ExpiresAt: exp}
		if in.Kind == store.KindPaste {
			n.Body = strings.NewReader(in.Content)
			if n.ContentType == "" {
				n.ContentType = "text/plain; charset=utf-8"
			}
		}
		if in.Kind == store.KindFile {
			writeError(w, http.StatusBadRequest, "invalid", "Upload files as multipart/form-data.")
			return
		}
	case "multipart/form-data":
		mr, err := r.MultipartReader()
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid", "The multipart body is malformed.")
			return
		}
		fields := map[string]string{}
		for {
			p, err := mr.NextPart()
			if err == io.EOF {
				writeError(w, http.StatusBadRequest, "invalid", "The upload has no file part.")
				return
			}
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid", "The multipart body is malformed.")
				return
			}
			if p.FormName() != "file" {
				v, _ := io.ReadAll(io.LimitReader(p, 4096))
				fields[p.FormName()] = string(v)
				continue
			}
			exp, err := parseExpiry(fields["expires_at"])
			if err != nil {
				a.fail(w, err)
				return
			}
			name := path.Base(strings.ReplaceAll(p.FileName(), "\\", "/"))
			if name == "." || name == "/" {
				name = ""
			}
			ctype := fields["content_type"]
			if ctype == "" {
				ctype = p.Header.Get("Content-Type")
			}
			n = store.New{Slug: fields["slug"], Kind: store.KindFile, Visibility: fields["visibility"], Title: fields["title"], Filename: name, ContentType: safeType(ctype), ExpiresAt: exp, Body: p}
			n.MaxBytes, n.By = a.MaxBytes, by
			it, err := a.Store.Create(r.Context(), n)
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				err = store.ErrTooLarge
			}
			if err != nil {
				a.fail(w, err)
				return
			}
			writeJSON(w, http.StatusCreated, a.view(it))
			return
		}
	default:
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Send application/json or multipart/form-data.")
		return
	}
	n.MaxBytes, n.By = a.MaxBytes, by
	it, err := a.Store.Create(r.Context(), n)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, a.view(it))
}

// safeType keeps a parseable media type and falls back to octet-stream.
func safeType(ct string) string {
	mt, params, err := mime.ParseMediaType(ct)
	if err != nil || len(ct) > 200 {
		return "application/octet-stream"
	}
	return mime.FormatMediaType(mt, params)
}

type editJSON struct {
	Visibility *string `json:"visibility"`
	Title      *string `json:"title"`
	Target     *string `json:"target"`
	// By value: omitted stays empty, an explicit null is the bytes "null".
	ExpiresAt json.RawMessage `json:"expires_at"`
}

func (a *API) edit(w http.ResponseWriter, r *http.Request) {
	var in editJSON
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid", "The request body is not valid JSON for this route.")
		return
	}
	u := store.Update{Visibility: in.Visibility, Title: in.Title, Target: in.Target}
	if len(in.ExpiresAt) > 0 {
		var s *string
		if err := json.Unmarshal(in.ExpiresAt, &s); err != nil {
			writeError(w, http.StatusBadRequest, "invalid", "expires_at must be a string or null.")
			return
		}
		var t *time.Time
		if s != nil {
			var err error
			if t, err = parseExpiry(*s); err != nil {
				a.fail(w, err)
				return
			}
		}
		u.ExpiresAt = &t
	}
	it, err := a.Store.Edit(r.Context(), r.PathValue("slug"), u, humanOf(r.Context()).Principal())
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, a.view(it))
}

func (a *API) remove(w http.ResponseWriter, r *http.Request) {
	if err := a.Store.Delete(r.Context(), r.PathValue("slug"), humanOf(r.Context()).Principal()); err != nil {
		a.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) events(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	ev, err := a.Store.Events(r.Context(), limit)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": ev})
}

// protected serves any unexpired item to a signed-in user.
func (a *API) protected(w http.ResponseWriter, r *http.Request) {
	it, err := a.Store.Get(r.Context(), r.PathValue("slug"))
	if errors.Is(err, store.ErrNotFound) || (err == nil && it.Expired(time.Now())) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		a.Log.Error("protected read", "err", err)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	public.Serve(w, r, a.Store, it, false, a.Log)
}

const uiCSP = "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; font-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

func (a *API) static(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", uiCSP)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "same-origin")
	p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if strings.HasPrefix(p, "assets/") {
		if f, err := fs.Stat(a.UI, p); err == nil && !f.IsDir() {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			http.ServeFileFS(w, r, a.UI, p)
			return
		}
		http.NotFound(w, r)
		return
	}
	if p == "favicon.svg" {
		http.ServeFileFS(w, r, a.UI, p)
		return
	}
	if p != "." && p != "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	b, err := fs.ReadFile(a.UI, "index.html")
	if err != nil {
		http.Error(w, "UI not built", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(b)
}
