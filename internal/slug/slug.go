// Package slug defines the grammar of item addresses. One grammar serves the
// application and the reverse proxy rules in front of the public listener, so
// they cannot disagree about which paths are public reads.
package slug

import (
	"crypto/rand"
	"regexp"
	"strings"
)

// Pattern is the full path grammar of a public read: one segment that starts
// with a letter or digit. Reverse proxy rules for the public listener
// should use the same expression with a leading "/".
const Pattern = `^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`

var re = regexp.MustCompile(Pattern)

// reserved are single-segment paths the service itself uses. A slug may not
// take one, so a public read never shadows an application route.
var reserved = map[string]bool{
	"api": true, "mcp": true, "healthz": true, "readyz": true, "p": true,
	"assets": true, "index.html": true, "favicon.ico": true, "favicon.svg": true,
	"robots.txt": true, ".well-known": true,
}

// Valid reports whether s may name an item.
func Valid(s string) bool {
	return re.MatchString(s) && !reserved[strings.ToLower(s)] && !strings.HasSuffix(s, ".") && !strings.Contains(s, "..")
}

const alphabet = "abcdefghijkmnpqrstuvwxyz23456789"

// Random returns an n-character slug from an unambiguous lowercase alphabet.
func Random(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}
