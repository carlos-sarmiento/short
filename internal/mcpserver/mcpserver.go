// Package mcpserver is short's MCP surface for agents. The Nebartva
// middleware in front of it admits only agents holding the standing
// short.access grant; every tool may then read and change items.
package mcpserver

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	nr "github.com/carlos-sarmiento/nebartva/go/nebartvaresource"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/carlos-sarmiento/short/internal/store"
)

// Instructions returns the server instructions text for the public origin.
func Instructions(origin string) string {
	return "short (" + origin + ") keeps short links, pastes and files. Each item is public or protected. " +
		"A public item is served to anyone, with no sign-in, at " + origin + "/<slug>; use it for things a machine with no credentials must fetch (curl -fsSL " + origin + "/<slug> | bash). " +
		"A protected item needs a signed-in browser at " + origin + "/p/<slug>; agents read its content with get_item. " +
		"Default visibility is protected: choose public only for content that is safe for anyone on the internet to read. " +
		"Requires the standing Nebartva grant short.access {\"resource\":\"short\"}."
}

// MaxInlineBytes bounds content an MCP call may carry or return.
const MaxInlineBytes = 8 << 20

// Server builds MCP servers over one store.
type Server struct {
	Store   *store.Store
	Origin  string
	Version string
}

type itemOut struct {
	store.Item
	URL     string `json:"url" jsonschema:"where the item is served"`
	Expired bool   `json:"expired"`
}

func (s *Server) out(it store.Item) itemOut {
	u := s.Origin + "/" + it.Slug
	if it.Visibility == store.Protected {
		u = s.Origin + "/p/" + it.Slug
	}
	return itemOut{Item: it, URL: u, Expired: it.Expired(time.Now())}
}

func principal(ctx context.Context) string {
	if v, ok := nr.VerifiedFrom(ctx); ok {
		return "agent:" + v.AgentID()
	}
	return "agent:unknown"
}

type common struct {
	Slug       string `json:"slug,omitempty" jsonschema:"custom slug (letters, digits, '.', '_', '-'; starts with a letter or digit; max 128). Omit for a random one."`
	Visibility string `json:"visibility,omitempty" jsonschema:"public (anyone, no auth) or protected (default)"`
	Title      string `json:"title,omitempty" jsonschema:"optional note shown in the UI"`
	ExpiresAt  string `json:"expires_at,omitempty" jsonschema:"optional RFC 3339 expiry; the item stops being served then"`
}

func (c common) base() (store.New, error) {
	vis := c.Visibility
	if vis == "" {
		vis = store.Protected
	}
	n := store.New{Slug: c.Slug, Visibility: vis, Title: c.Title}
	if c.ExpiresAt != "" {
		t, err := time.Parse(time.RFC3339, c.ExpiresAt)
		if err != nil {
			return n, errors.New("expires_at must be an RFC 3339 time")
		}
		n.ExpiresAt = &t
	}
	return n, nil
}

type linkIn struct {
	common
	Target string `json:"target" jsonschema:"absolute http or https URL to redirect to"`
}

type pasteIn struct {
	common
	Content     string `json:"content" jsonschema:"the text"`
	ContentType string `json:"content_type,omitempty" jsonschema:"media type served; default text/plain; charset=utf-8"`
}

type fileIn struct {
	common
	Filename      string `json:"filename" jsonschema:"file name sent in Content-Disposition"`
	ContentBase64 string `json:"content_base64" jsonschema:"file bytes, standard base64, at most 8 MiB decoded"`
	ContentType   string `json:"content_type,omitempty" jsonschema:"media type served; default application/octet-stream"`
}

type slugIn struct {
	Slug string `json:"slug" jsonschema:"item slug"`
}

type getIn struct {
	Slug           string `json:"slug" jsonschema:"item slug"`
	IncludeContent bool   `json:"include_content,omitempty" jsonschema:"also return the content of a paste or file (text as content, other bytes as content_base64), up to 8 MiB"`
}

type getOut struct {
	itemOut
	Content       string `json:"content,omitempty"`
	ContentBase64 string `json:"content_base64,omitempty"`
}

type listIn struct {
	Kind       string `json:"kind,omitempty" jsonschema:"link, paste or file"`
	Visibility string `json:"visibility,omitempty" jsonschema:"public or protected"`
	Query      string `json:"query,omitempty" jsonschema:"text in slug, title, target or filename"`
	Limit      int    `json:"limit,omitempty" jsonschema:"1-500, default 100"`
	Offset     int    `json:"offset,omitempty"`
}

type listOut struct {
	Items []itemOut `json:"items"`
	Total int       `json:"total"`
}

type updateIn struct {
	Slug       string  `json:"slug" jsonschema:"item slug"`
	Visibility *string `json:"visibility,omitempty" jsonschema:"public or protected"`
	Title      *string `json:"title,omitempty"`
	Target     *string `json:"target,omitempty" jsonschema:"new redirect URL (links only)"`
	ExpiresAt  *string `json:"expires_at,omitempty" jsonschema:"RFC 3339 expiry, or empty string to clear"`
}

type okOut struct {
	OK bool `json:"ok"`
}

func wrap(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrNotFound):
		return errors.New("not found: no item has that slug")
	case errors.Is(err, store.ErrExists):
		return errors.New("slug already in use")
	case errors.Is(err, store.ErrTooLarge):
		return fmt.Errorf("content larger than %d bytes", MaxInlineBytes)
	case errors.Is(err, store.ErrInvalid):
		return err
	default:
		return fmt.Errorf("internal error: %v", err)
	}
}

// New builds the MCP server.
func (s *Server) New() *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "short", Version: s.Version}, &mcp.ServerOptions{Instructions: Instructions(s.Origin)})
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true}
	f := false
	t := true
	add := &mcp.ToolAnnotations{DestructiveHint: &f}
	destroy := &mcp.ToolAnnotations{DestructiveHint: &t}

	create := func(ctx context.Context, n store.New) (*mcp.CallToolResult, itemOut, error) {
		n.By, n.MaxBytes = principal(ctx), MaxInlineBytes
		it, err := s.Store.Create(ctx, n)
		if err != nil {
			return nil, itemOut{}, wrap(err)
		}
		return nil, s.out(it), nil
	}

	mcp.AddTool(srv, &mcp.Tool{Name: "create_link", Description: "Create a short link that redirects (302) to target.", Annotations: add},
		func(ctx context.Context, _ *mcp.CallToolRequest, in linkIn) (*mcp.CallToolResult, itemOut, error) {
			n, err := in.base()
			if err != nil {
				return nil, itemOut{}, err
			}
			n.Kind, n.Target = store.KindLink, in.Target
			return create(ctx, n)
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "create_paste", Description: "Create a text paste, served verbatim (e.g. an install script for curl | bash).", Annotations: add},
		func(ctx context.Context, _ *mcp.CallToolRequest, in pasteIn) (*mcp.CallToolResult, itemOut, error) {
			n, err := in.base()
			if err != nil {
				return nil, itemOut{}, err
			}
			n.Kind, n.ContentType, n.Body = store.KindPaste, in.ContentType, strings.NewReader(in.Content)
			return create(ctx, n)
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "create_file", Description: "Upload a file (base64, at most 8 MiB decoded).", Annotations: add},
		func(ctx context.Context, _ *mcp.CallToolRequest, in fileIn) (*mcp.CallToolResult, itemOut, error) {
			n, err := in.base()
			if err != nil {
				return nil, itemOut{}, err
			}
			raw, err := base64.StdEncoding.DecodeString(in.ContentBase64)
			if err != nil {
				return nil, itemOut{}, errors.New("content_base64 is not standard base64")
			}
			n.Kind, n.Filename, n.ContentType, n.Body = store.KindFile, in.Filename, in.ContentType, strings.NewReader(string(raw))
			return create(ctx, n)
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "list_items", Description: "List items newest first.", Annotations: ro},
		func(ctx context.Context, _ *mcp.CallToolRequest, in listIn) (*mcp.CallToolResult, listOut, error) {
			items, total, err := s.Store.List(ctx, store.ListFilter{Kind: in.Kind, Visibility: in.Visibility, Query: in.Query, Limit: in.Limit, Offset: in.Offset})
			if err != nil {
				return nil, listOut{}, wrap(err)
			}
			out := listOut{Items: make([]itemOut, len(items)), Total: total}
			for i, it := range items {
				out.Items[i] = s.out(it)
			}
			return nil, out, nil
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "get_item", Description: "Get one item, optionally with its content (protected items included).", Annotations: ro},
		func(ctx context.Context, _ *mcp.CallToolRequest, in getIn) (*mcp.CallToolResult, getOut, error) {
			it, err := s.Store.Get(ctx, in.Slug)
			if err != nil {
				return nil, getOut{}, wrap(err)
			}
			out := getOut{itemOut: s.out(it)}
			if in.IncludeContent && it.Kind != store.KindLink {
				if it.Size > MaxInlineBytes {
					return nil, getOut{}, fmt.Errorf("content is %d bytes; get_item returns at most %d", it.Size, MaxInlineBytes)
				}
				f, err := s.Store.OpenBlob(it)
				if err != nil {
					return nil, getOut{}, wrap(err)
				}
				defer f.Close()
				b, err := io.ReadAll(f)
				if err != nil {
					return nil, getOut{}, wrap(err)
				}
				if utf8.Valid(b) && (it.Kind == store.KindPaste || strings.HasPrefix(it.ContentType, "text/")) {
					out.Content = string(b)
				} else {
					out.ContentBase64 = base64.StdEncoding.EncodeToString(b)
				}
			}
			return nil, out, nil
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "update_item", Description: "Change an item's visibility, title, link target or expiry.", Annotations: add},
		func(ctx context.Context, _ *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, itemOut, error) {
			u := store.Update{Visibility: in.Visibility, Title: in.Title, Target: in.Target}
			if in.ExpiresAt != nil {
				var t *time.Time
				if *in.ExpiresAt != "" {
					p, err := time.Parse(time.RFC3339, *in.ExpiresAt)
					if err != nil {
						return nil, itemOut{}, errors.New("expires_at must be an RFC 3339 time or empty")
					}
					t = &p
				}
				u.ExpiresAt = &t
			}
			it, err := s.Store.Edit(ctx, in.Slug, u, principal(ctx))
			if err != nil {
				return nil, itemOut{}, wrap(err)
			}
			return nil, s.out(it), nil
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "delete_item", Description: "Delete an item permanently.", Annotations: destroy},
		func(ctx context.Context, _ *mcp.CallToolRequest, in slugIn) (*mcp.CallToolResult, okOut, error) {
			if err := s.Store.Delete(ctx, in.Slug, principal(ctx)); err != nil {
				return nil, okOut{}, wrap(err)
			}
			return nil, okOut{OK: true}, nil
		})
	return srv
}
