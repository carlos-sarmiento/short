// Package config loads short's configuration: one YAML file that Kalip
// installs before the service starts. Every key is required unless marked
// optional; a missing or invalid value stops startup.
package config

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/carlos-sarmiento/nebartva/go/nebartvaresource"
	"gopkg.in/yaml.v3"
)

// File is the top level of the Kalip file.
type File struct {
	Short *Config `yaml:"short"`
}

// Config is the short block.
type Config struct {
	// Listen serves the UI, /api, /p/{slug}, /mcp, health and the Nebartva
	// callbacks. Only the gateway reaches it.
	Listen string `yaml:"listen"`
	// PublicListen serves anonymous GET/HEAD /{slug} for public items only.
	PublicListen string `yaml:"public_listen"`
	// PublicOrigin is the browser origin, e.g. https://short.example.com.
	PublicOrigin string `yaml:"public_origin"`
	DataDir      string `yaml:"data_dir"`
	// CSRFKey signs browser CSRF tokens: base64 of 32 random bytes (SOPS).
	CSRFKey string `yaml:"csrf_key"`
	// MaxUploadBytes bounds one file or paste.
	MaxUploadBytes int64                    `yaml:"max_upload_bytes"`
	Browser        Browser                  `yaml:"browser"`
	Nebartva       *nebartvaresource.Config `yaml:"nebartva"`

	proxies []netip.Addr
}

// Browser is the forward-auth gateway's identity-header contract. The
// gateway (Authelia, Authentik, oauth2-proxy, ...) signs the user in and sets
// the identity headers; short trusts them only from TrustedProxyIPs.
type Browser struct {
	TrustedProxyIPs []string `yaml:"trusted_proxy_ips"`
	AllowedGroups   []string `yaml:"allowed_groups"`
	// Headers is optional; each unset name takes its default.
	Headers BrowserHeaders `yaml:"headers"`
}

// BrowserHeaders names the identity headers. User and Groups must be on every
// request; Email and Name are read when present, and "none" turns either off.
type BrowserHeaders struct {
	User           string `yaml:"user"`            // default Remote-User
	Email          string `yaml:"email"`           // default Remote-Email
	Name           string `yaml:"name"`            // default Remote-Name
	Groups         string `yaml:"groups"`          // default Remote-Groups
	GroupSeparator string `yaml:"group_separator"` // default ","
}

var (
	groupName  = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)
	headerName = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
)

// Load reads, decodes (unknown keys rejected) and validates path.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	return Parse(raw)
}

// Parse decodes and validates raw YAML.
func Parse(raw []byte) (*Config, error) {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	var f File
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	if f.Short == nil {
		return nil, errors.New("config: short block is required")
	}
	if err := f.Short.validate(); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	return f.Short, nil
}

func (c *Config) validate() error {
	var errs []error
	req := func(name, v string) {
		if strings.TrimSpace(v) == "" {
			errs = append(errs, fmt.Errorf("%s is required", name))
		}
	}
	req("listen", c.Listen)
	req("public_listen", c.PublicListen)
	req("data_dir", c.DataDir)
	if c.Listen != "" && c.Listen == c.PublicListen {
		errs = append(errs, errors.New("public_listen must differ from listen"))
	}
	if u, err := url.Parse(c.PublicOrigin); err != nil || u.Scheme != "https" || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.User != nil || u.Fragment != "" {
		errs = append(errs, errors.New("public_origin must be an https origin with no path"))
	} else {
		c.PublicOrigin = "https://" + strings.ToLower(u.Host)
	}
	if k, err := base64.StdEncoding.DecodeString(c.CSRFKey); err != nil || len(k) != 32 {
		errs = append(errs, errors.New("csrf_key must be base64 of exactly 32 bytes"))
	}
	if c.MaxUploadBytes < 1024 || c.MaxUploadBytes > 1<<30 {
		errs = append(errs, errors.New("max_upload_bytes must be between 1024 and 1073741824"))
	}
	hd := &c.Browser.Headers
	for _, f := range []struct {
		key string
		v   *string
		def string
	}{{"user", &hd.User, "Remote-User"}, {"email", &hd.Email, "Remote-Email"}, {"name", &hd.Name, "Remote-Name"}, {"groups", &hd.Groups, "Remote-Groups"}} {
		if *f.v == "" {
			*f.v = f.def
		} else if *f.v == "none" && (f.key == "email" || f.key == "name") {
			*f.v = ""
		} else if !headerName.MatchString(*f.v) {
			errs = append(errs, fmt.Errorf("browser.headers.%s: %q is not a header name", f.key, *f.v))
		}
	}
	switch hd.GroupSeparator {
	case "":
		hd.GroupSeparator = ","
	case ",", "|", ";", " ":
	default:
		errs = append(errs, fmt.Errorf("browser.headers.group_separator: %q is not one of , | ; or a space", hd.GroupSeparator))
	}
	if len(c.Browser.TrustedProxyIPs) == 0 {
		errs = append(errs, errors.New("browser.trusted_proxy_ips is required"))
	}
	for _, ip := range c.Browser.TrustedProxyIPs {
		a, err := netip.ParseAddr(ip)
		if err != nil || a.Zone() != "" {
			errs = append(errs, fmt.Errorf("browser.trusted_proxy_ips: %q is not an IP address without a zone", ip))
			continue
		}
		c.proxies = append(c.proxies, a.Unmap())
	}
	if len(c.Browser.AllowedGroups) == 0 {
		errs = append(errs, errors.New("browser.allowed_groups must list at least one group"))
	}
	for _, g := range c.Browser.AllowedGroups {
		if !groupName.MatchString(g) {
			errs = append(errs, fmt.Errorf("browser.allowed_groups: %q is not a group name", g))
		}
	}
	if c.Nebartva == nil {
		errs = append(errs, errors.New("nebartva block is required"))
	} else if c.Nebartva.ServiceID != "short" {
		errs = append(errs, errors.New("nebartva.service_id must be short"))
	}
	return errors.Join(errs...)
}

// TrustedProxies are the validated, unmapped proxy addresses.
func (c *Config) TrustedProxies() []netip.Addr { return c.proxies }

// CSRFKeyBytes is the decoded CSRF key.
func (c *Config) CSRFKeyBytes() []byte {
	k, _ := base64.StdEncoding.DecodeString(c.CSRFKey)
	return k
}
