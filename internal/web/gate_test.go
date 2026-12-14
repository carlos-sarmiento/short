package web

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func testGate() *Gate {
	return &Gate{Headers: DefaultHeaders, Origin: "https://short.example", Proxies: []netip.Addr{netip.MustParseAddr("192.0.2.1")}, AllowedGroups: []string{"admins"}, CSRFKey: make([]byte, 32)}
}

func req(method string, mod func(*http.Request)) *http.Request {
	r := httptest.NewRequest(method, "/api/items", nil)
	r.RemoteAddr = "192.0.2.1:5555"
	r.Header.Set("Remote-User", "alice")
	r.Header.Set("Remote-Groups", "users, admins")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if mod != nil {
		mod(r)
	}
	return r
}

func TestGate(t *testing.T) {
	g := testGate()
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(299) })
	h := g.API(ok)
	token := g.Token(Human{Subject: "alice"})
	cases := []struct {
		name   string
		method string
		mod    func(*http.Request)
		want   int
	}{
		{"read", "GET", nil, 299},
		{"wrong peer", "GET", func(r *http.Request) { r.RemoteAddr = "192.0.2.9:1" }, 401},
		{"machine credential", "GET", func(r *http.Request) { r.Header.Set("Authorization", "Bearer x") }, 401},
		{"no user header", "GET", func(r *http.Request) { r.Header.Del("Remote-User") }, 401},
		{"two user headers", "GET", func(r *http.Request) { r.Header.Add("Remote-User", "bob") }, 401},
		{"no groups header", "GET", func(r *http.Request) { r.Header.Del("Remote-Groups") }, 401},
		{"bad group", "GET", func(r *http.Request) { r.Header.Set("Remote-Groups", "admins,bad group") }, 401},
		{"not allowed", "GET", func(r *http.Request) { r.Header.Set("Remote-Groups", "users") }, 403},
		{"other subject's token", "POST", func(r *http.Request) {
			r.Header.Set("Remote-User", "bob")
			r.Header.Set("Origin", "https://short.example")
			r.Header.Set(CSRFHeader, token)
		}, 403},
		{"cross site", "GET", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, 403},
		{"write without csrf", "POST", func(r *http.Request) { r.Header.Set("Origin", "https://short.example") }, 403},
		{"write wrong origin", "POST", func(r *http.Request) { r.Header.Set("Origin", "https://x"); r.Header.Set(CSRFHeader, token) }, 403},
		{"write", "POST", func(r *http.Request) {
			r.Header.Set("Origin", "https://short.example")
			r.Header.Set(CSRFHeader, token)
		}, 299},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req(c.method, c.mod))
		if rec.Code != c.want {
			t.Errorf("%s: got %d, want %d", c.name, rec.Code, c.want)
		}
	}
}

func TestGateCustomHeaders(t *testing.T) {
	g := testGate()
	g.Headers = Headers{User: "X-Forwarded-User", Groups: "X-Forwarded-Groups"}
	h := g.Page(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := humanOf(r.Context()); got.Subject != "alice" || got.Name != "" {
			t.Errorf("human = %+v", got)
		}
		w.WriteHeader(299)
	}))
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "192.0.2.1:5555"
	r.Header.Set("X-Forwarded-User", "alice")
	r.Header.Set("X-Forwarded-Groups", "admins")
	r.Header.Set("Remote-Name", "ignored")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != 299 {
		t.Fatalf("custom headers: %d", rec.Code)
	}
	r.Header.Del("X-Forwarded-User")
	r.Header.Set("Remote-User", "alice")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != 401 {
		t.Fatalf("default header used when renamed: %d", rec.Code)
	}
}

func TestGateGatewayVariants(t *testing.T) {
	g := testGate()
	g.Headers = Headers{User: "X-Authentik-Username", Groups: "X-Authentik-Groups", Name: "X-Authentik-Name", GroupSeparator: "|"}
	var got Human
	h := g.Page(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = humanOf(r.Context())
		w.WriteHeader(299)
	}))
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "192.0.2.1:5555"
	r.Header.Set("X-Authentik-Username", "alice")
	r.Header.Set("X-Authentik-Groups", "users|admins")
	r.Header.Set("X-Authentik-Name", "Alice Smith")
	r.Header.Set("Remote-Email", "spoofed@example.com")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != 299 || got.Subject != "alice" || got.Name != "Alice Smith" || got.Email != "" {
		t.Fatalf("authentik-style headers: %d %+v", rec.Code, got)
	}
	r.Header.Set("X-Authentik-Name", "Ren%C3%A9e")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if got.Name != "Renée" {
		t.Fatalf("percent-encoded name: %q", got.Name)
	}
}
