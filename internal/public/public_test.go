package public

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/carlos-sarmiento/short/internal/store"
)

func setup(t *testing.T) (*store.Store, http.Handler) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, &Handler{Store: st, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func get(h http.Handler, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func TestPublicServesOnlyPublicItems(t *testing.T) {
	st, h := setup(t)
	ctx := context.Background()
	past := time.Now().Add(time.Hour)
	mk := func(n store.New) {
		n.By, n.MaxBytes = "test", 1<<20
		if _, err := st.Create(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	mk(store.New{Slug: "setup", Kind: store.KindPaste, Visibility: store.Public, Body: strings.NewReader("echo hi\n")})
	mk(store.New{Slug: "secret", Kind: store.KindPaste, Visibility: store.Protected, Body: strings.NewReader("token")})
	mk(store.New{Slug: "go", Kind: store.KindLink, Visibility: store.Public, Target: "https://example.com/x"})
	mk(store.New{Slug: "page", Kind: store.KindFile, Visibility: store.Public, ContentType: "text/html", Filename: "a.html", Body: strings.NewReader("<script>1</script>")})
	mk(store.New{Slug: "soon", Kind: store.KindPaste, Visibility: store.Public, ExpiresAt: &past, Body: strings.NewReader("x")})

	rec := get(h, "GET", "/setup")
	if rec.Code != 200 || rec.Body.String() != "echo hi\n" || rec.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("public paste: %d %q %q", rec.Code, rec.Body.String(), rec.Header().Get("Content-Type"))
	}
	rec = get(h, "GET", "/SETUP")
	if rec.Code != 200 {
		t.Fatalf("slugs are case-insensitive: %d", rec.Code)
	}
	for _, p := range []string{"/secret", "/missing"} {
		rec = get(h, "GET", p)
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/p"+p || strings.Contains(rec.Body.String(), "token") {
			t.Fatalf("%s: %d %q", p, rec.Code, rec.Header().Get("Location"))
		}
	}
	rec = get(h, "GET", "/go")
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "https://example.com/x" {
		t.Fatalf("link: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	rec = get(h, "GET", "/page")
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("public item Cache-Control = %q, want no-store so revocation is immediate", cc)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("file served without sandbox: %q", csp)
	}
	rec = get(h, "HEAD", "/setup")
	if rec.Code != 200 || rec.Body.Len() != 0 {
		t.Fatalf("HEAD: %d", rec.Code)
	}
	for _, p := range []string{"/", "/api", "/mcp", "/a/b", "/.env", "/p"} {
		if rec := get(h, "GET", p); rec.Code != http.StatusNotFound {
			t.Fatalf("%s: want 404, got %d", p, rec.Code)
		}
	}
	if rec := get(h, "POST", "/setup"); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST: %d", rec.Code)
	}
	it, _ := st.Get(ctx, "setup")
	if it.Hits != 2 {
		t.Fatalf("hits = %d, want 2 (GETs only)", it.Hits)
	}
	st.Now = func() time.Time { return time.Now().Add(2 * time.Hour) }
}

func TestExpiredIsNotServed(t *testing.T) {
	st, h := setup(t)
	exp := time.Now().Add(50 * time.Millisecond)
	if _, err := st.Create(context.Background(), store.New{Slug: "brief", Kind: store.KindPaste, Visibility: store.Public, ExpiresAt: &exp, Body: strings.NewReader("x"), By: "t", MaxBytes: 10}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	if rec := get(h, "GET", "/brief"); rec.Code != http.StatusSeeOther {
		t.Fatalf("expired: %d", rec.Code)
	}
}
