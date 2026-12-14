// Package public serves item content: the anonymous public listener
// (GET/HEAD /{slug}, public items only) and the shared response writer the
// authenticated /p/{slug} route also uses.
package public

import (
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/carlos-sarmiento/short/internal/slug"
	"github.com/carlos-sarmiento/short/internal/store"
)

// contentCSP makes every served paste or file an opaque-origin document with
// no script, so an uploaded HTML or SVG file cannot act as the UI origin.
const contentCSP = "default-src 'none'; img-src 'self' data:; media-src 'self'; style-src 'unsafe-inline'; sandbox"

// Handler is the anonymous listener. It never reads identity: it serves a
// public, unexpired item and sends every other slug to /p/{slug}, the
// authenticated route, so a protected item and a missing one look the same.
type Handler struct {
	Store *store.Store
	Log   *slog.Logger
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := r.URL.Path
	if len(name) < 2 || name[0] != '/' {
		http.NotFound(w, r)
		return
	}
	name = name[1:]
	if name == "robots.txt" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("User-agent: *\nDisallow: /\n"))
		return
	}
	if !slug.Valid(name) {
		http.NotFound(w, r)
		return
	}
	it, err := h.Store.Get(r.Context(), name)
	if err == nil && it.Visibility == store.Public && !it.Expired(time.Now()) {
		Serve(w, r, h.Store, it, true, h.Log)
		return
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		h.Log.Error("public read", "slug", name, "err", err)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/p/"+url.PathEscape(name), http.StatusSeeOther)
}

// Serve writes one item: a redirect for a link, the bytes for a paste or
// file. Hits count GETs only.
func Serve(w http.ResponseWriter, r *http.Request, st *store.Store, it store.Item, public bool, log *slog.Logger) {
	hd := w.Header()
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Referrer-Policy", "no-referrer")
	// Never cacheable: making an item protected, deleting it or letting it
	// expire must stop it on the very next fetch, for browsers and shared
	// caches alike.
	if public {
		hd.Set("Cache-Control", "no-store")
	} else {
		hd.Set("Cache-Control", "private, no-store")
	}
	if r.Method == http.MethodGet {
		defer st.Hit(r.Context(), it.Slug)
	}
	if it.Kind == store.KindLink {
		http.Redirect(w, r, it.Target, http.StatusFound)
		return
	}
	f, err := st.OpenBlob(it)
	if err != nil {
		log.Error("open blob", "slug", it.Slug, "err", err)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	defer f.Close()
	hd.Set("Content-Security-Policy", contentCSP)
	hd.Set("Content-Type", it.ContentType)
	hd.Set("Content-Length", strconv.FormatInt(it.Size, 10))
	hd.Set("ETag", `"`+it.SHA256+`"`)
	if it.Filename != "" {
		hd.Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": it.Filename}))
	}
	http.ServeContent(w, r, "", it.UpdatedAt, f)
}
