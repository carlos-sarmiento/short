package web

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/carlos-sarmiento/short/internal/store"
)

func TestAPIRoundTrip(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	g := testGate()
	a := &API{Store: st, Gate: g, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), MaxBytes: 1 << 20, Origin: g.Origin,
		UI: fstest.MapFS{"index.html": {Data: []byte("<!doctype html>ui")}}}
	mux := http.NewServeMux()
	a.Register(mux) // panics on conflicting patterns
	token := g.Token(Human{Subject: "alice"})
	do := func(method, path, body string) *httptest.ResponseRecorder {
		r := req(method, func(r *http.Request) {
			r.Header.Set("Origin", g.Origin)
			r.Header.Set(CSRFHeader, token)
		})
		r.URL.Path = path
		if body != "" {
			r.Body = io.NopCloser(strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		return rec
	}
	if rec := do("POST", "/api/items", `{"kind":"paste","visibility":"protected","slug":"secret","content":"s3cr3t"}`); rec.Code != 201 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/api/items", `{"kind":"link","visibility":"public","slug":"api","target":"https://x.example"}`); rec.Code != 400 {
		t.Fatalf("reserved slug: %d", rec.Code)
	}
	if rec := do("GET", "/p/secret", ""); rec.Code != 200 || rec.Body.String() != "s3cr3t" {
		t.Fatalf("protected read: %d %q", rec.Code, rec.Body)
	}
	if rec := do("PATCH", "/api/items/secret", `{"visibility":"public"}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"url":"https://short.example/secret"`) {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body)
	}
	// expires_at: a value sets it, omitting it keeps it, null clears it.
	expiry := func(want bool, what string) {
		t.Helper()
		it, err := st.Get(t.Context(), "secret")
		if err != nil {
			t.Fatal(err)
		}
		if (it.ExpiresAt != nil) != want {
			t.Fatalf("%s: expires_at = %v", what, it.ExpiresAt)
		}
	}
	if rec := do("PATCH", "/api/items/secret", `{"expires_at":"2099-01-01T00:00:00Z"}`); rec.Code != 200 {
		t.Fatalf("set expiry: %d %s", rec.Code, rec.Body)
	}
	expiry(true, "after set")
	if rec := do("PATCH", "/api/items/secret", `{"title":"kept"}`); rec.Code != 200 {
		t.Fatalf("omit expiry: %d %s", rec.Code, rec.Body)
	}
	expiry(true, "after omitted")
	if rec := do("PATCH", "/api/items/secret", `{"expires_at":null}`); rec.Code != 200 {
		t.Fatalf("clear expiry: %d %s", rec.Code, rec.Body)
	}
	expiry(false, "after null")
	if rec := do("GET", "/", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), "ui") {
		t.Fatalf("ui: %d", rec.Code)
	}
	if rec := do("POST", "/", ""); rec.Code != 405 {
		t.Fatalf("POST /: %d", rec.Code)
	}
	if rec := do("DELETE", "/api/items/secret", ""); rec.Code != 204 {
		t.Fatalf("delete: %d", rec.Code)
	}
}
