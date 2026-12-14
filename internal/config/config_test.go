package config

import (
	"strings"
	"testing"
)

const good = `short:
  listen: 0.0.0.0:8080
  public_listen: 0.0.0.0:8081
  public_origin: https://short.example
  data_dir: /tmp/x
  csrf_key: AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=
  max_upload_bytes: 104857600
  browser:
    trusted_proxy_ips: [192.0.2.1]
    allowed_groups: [admins]
  nebartva:
    authority_url: https://nebartva.example
    service_id: short
    service_token: a-service-token-value-for-tests-only
    validation_token: a-validation-token-value-for-tests
    timeout: 5s
`

func TestParse(t *testing.T) {
	c, err := Parse([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.TrustedProxies()) != 1 || len(c.CSRFKeyBytes()) != 32 {
		t.Fatal("derived values")
	}
	for _, bad := range []string{
		strings.Replace(good, "public_listen: 0.0.0.0:8081", "public_listen: 0.0.0.0:8080", 1),
		strings.Replace(good, "https://short.example", "http://short.example", 1),
		strings.Replace(good, "allowed_groups: [admins]", "allowed_groups: []", 1),
		strings.Replace(good, "service_id: short", "service_id: other", 1),
		good + "  surprise: true\n",
	} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("accepted:\n%s", bad)
		}
	}
}

func TestBrowserHeaders(t *testing.T) {
	c, err := Parse([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	if h := c.Browser.Headers; h.User != "Remote-User" || h.Email != "Remote-Email" || h.Name != "Remote-Name" || h.Groups != "Remote-Groups" {
		t.Fatalf("defaults: %+v", h)
	}
	custom := strings.Replace(good, "    allowed_groups: [admins]\n", "    allowed_groups: [admins]\n    headers:\n      user: X-Forwarded-User\n", 1)
	c, err = Parse([]byte(custom))
	if err != nil {
		t.Fatal(err)
	}
	if c.Browser.Headers.User != "X-Forwarded-User" || c.Browser.Headers.Groups != "Remote-Groups" {
		t.Fatalf("custom: %+v", c.Browser.Headers)
	}
	if _, err := Parse([]byte(strings.Replace(custom, "X-Forwarded-User", "bad header", 1))); err == nil {
		t.Fatal("bad header name accepted")
	}
}

func TestBrowserHeadersOffAndSeparator(t *testing.T) {
	y := strings.Replace(good, "    allowed_groups: [admins]\n", "    allowed_groups: [admins]\n    headers:\n      email: none\n      name: none\n      group_separator: \"|\"\n", 1)
	c, err := Parse([]byte(y))
	if err != nil {
		t.Fatal(err)
	}
	if h := c.Browser.Headers; h.Email != "" || h.Name != "" || h.GroupSeparator != "|" {
		t.Fatalf("got %+v", h)
	}
	if _, err := Parse([]byte(strings.Replace(y, "\"|\"", "\"/\"", 1))); err == nil {
		t.Fatal("bad separator accepted")
	}
	if _, err := Parse([]byte(strings.Replace(y, "email: none", "user: none", 1))); err != nil {
		t.Fatalf("user named none is a header name: %v", err)
	}
}
