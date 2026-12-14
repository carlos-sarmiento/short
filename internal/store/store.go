// Package store keeps items in SQLite and file and paste bytes in a
// content-addressed blob directory next to it.
package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/carlos-sarmiento/short/internal/slug"
)

// Kinds and visibilities.
const (
	KindLink  = "link"
	KindPaste = "paste"
	KindFile  = "file"

	Public    = "public"
	Protected = "protected"
)

// Errors callers map to HTTP and MCP answers.
var (
	ErrNotFound = errors.New("not found")
	ErrExists   = errors.New("slug already in use")
	ErrInvalid  = errors.New("invalid")
	ErrTooLarge = errors.New("too large")
)

// Item is one short link, paste or file.
type Item struct {
	Slug        string     `json:"slug"`
	Kind        string     `json:"kind"`
	Visibility  string     `json:"visibility"`
	Target      string     `json:"target,omitempty"`
	Title       string     `json:"title,omitempty"`
	Filename    string     `json:"filename,omitempty"`
	ContentType string     `json:"content_type,omitempty"`
	Size        int64      `json:"size"`
	SHA256      string     `json:"sha256,omitempty"`
	Hits        int64      `json:"hits"`
	CreatedBy   string     `json:"created_by"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
}

// Expired reports whether the item is past its expiry at now.
func (it Item) Expired(now time.Time) bool { return it.ExpiresAt != nil && !now.Before(*it.ExpiresAt) }

// Event is one audit record.
type Event struct {
	ID        int64     `json:"id"`
	At        time.Time `json:"at"`
	Principal string    `json:"principal"`
	Action    string    `json:"action"`
	Slug      string    `json:"slug"`
	Detail    string    `json:"detail,omitempty"`
}

// Store is the database plus the blob directory.
type Store struct {
	db    *sql.DB
	blobs string
	tmp   string
	Now   func() time.Time
}

const schema = `
CREATE TABLE IF NOT EXISTS items (
  slug TEXT PRIMARY KEY COLLATE NOCASE,
  kind TEXT NOT NULL CHECK (kind IN ('link','paste','file')),
  visibility TEXT NOT NULL CHECK (visibility IN ('public','protected')),
  target TEXT NOT NULL DEFAULT '',
  title TEXT NOT NULL DEFAULT '',
  filename TEXT NOT NULL DEFAULT '',
  content_type TEXT NOT NULL DEFAULT '',
  size INTEGER NOT NULL DEFAULT 0,
  sha256 TEXT NOT NULL DEFAULT '',
  hits INTEGER NOT NULL DEFAULT 0,
  created_by TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  expires_at INTEGER
);
CREATE INDEX IF NOT EXISTS items_created ON items (created_at);
CREATE TABLE IF NOT EXISTS events (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  at INTEGER NOT NULL,
  principal TEXT NOT NULL,
  action TEXT NOT NULL,
  slug TEXT NOT NULL,
  detail TEXT NOT NULL DEFAULT ''
);
`

// Open opens (creating when absent) the store under dir.
func Open(dir string) (*Store, error) {
	s := &Store{blobs: filepath.Join(dir, "blobs"), tmp: filepath.Join(dir, "tmp"), Now: time.Now}
	for _, d := range []string{dir, s.blobs, s.tmp} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "short.db")+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: schema: %w", err)
	}
	s.db = db
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Ping checks the database.
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

const cols = "slug, kind, visibility, target, title, filename, content_type, size, sha256, hits, created_by, created_at, updated_at, expires_at"

func scan(row interface{ Scan(...any) error }) (Item, error) {
	var it Item
	var created, updated int64
	var expires sql.NullInt64
	err := row.Scan(&it.Slug, &it.Kind, &it.Visibility, &it.Target, &it.Title, &it.Filename, &it.ContentType, &it.Size, &it.SHA256, &it.Hits, &it.CreatedBy, &created, &updated, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return it, ErrNotFound
	}
	if err != nil {
		return it, err
	}
	it.CreatedAt, it.UpdatedAt = time.UnixMilli(created).UTC(), time.UnixMilli(updated).UTC()
	if expires.Valid {
		t := time.UnixMilli(expires.Int64).UTC()
		it.ExpiresAt = &t
	}
	return it, nil
}

// Get returns one item, expired or not.
func (s *Store) Get(ctx context.Context, name string) (Item, error) {
	return scan(s.db.QueryRowContext(ctx, "SELECT "+cols+" FROM items WHERE slug = ?", name))
}

// ListFilter narrows List.
type ListFilter struct {
	Kind       string
	Visibility string
	Query      string
	Limit      int
	Offset     int
}

// List returns items newest first and the total matching count.
func (s *Store) List(ctx context.Context, f ListFilter) ([]Item, int, error) {
	where, args := []string{"1=1"}, []any{}
	if f.Kind != "" {
		where, args = append(where, "kind = ?"), append(args, f.Kind)
	}
	if f.Visibility != "" {
		where, args = append(where, "visibility = ?"), append(args, f.Visibility)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		like := "%" + strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_").Replace(q) + "%"
		where = append(where, "(slug LIKE ? ESCAPE '\\' OR title LIKE ? ESCAPE '\\' OR target LIKE ? ESCAPE '\\' OR filename LIKE ? ESCAPE '\\')")
		args = append(args, like, like, like, like)
	}
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 100
	}
	w := strings.Join(where, " AND ")
	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM items WHERE "+w, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT "+cols+" FROM items WHERE "+w+" ORDER BY created_at DESC, slug LIMIT ? OFFSET ?", append(args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Item{}
	for rows.Next() {
		it, err := scan(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, it)
	}
	return out, total, rows.Err()
}

// New describes an item to create. Body is read for pastes and files.
type New struct {
	Slug        string
	Kind        string
	Visibility  string
	Target      string
	Title       string
	Filename    string
	ContentType string
	ExpiresAt   *time.Time
	Body        io.Reader
	MaxBytes    int64
	By          string
	// CreatedAt overrides the creation time (imports only).
	CreatedAt time.Time
}

// Create stores a new item. An empty slug picks a random free one.
func (s *Store) Create(ctx context.Context, n New) (Item, error) {
	if err := validateNew(&n); err != nil {
		return Item{}, err
	}
	now := s.Now().UTC()
	if n.ExpiresAt != nil && !n.ExpiresAt.After(now) {
		return Item{}, fmt.Errorf("%w: expires_at must be in the future", ErrInvalid)
	}
	var sum string
	var size int64
	if n.Kind != KindLink {
		var err error
		sum, size, err = s.putBlob(n.Body, n.MaxBytes)
		if err != nil {
			return Item{}, err
		}
	}
	created := now
	if !n.CreatedAt.IsZero() {
		created = n.CreatedAt.UTC()
	}
	var expires any
	if n.ExpiresAt != nil {
		expires = n.ExpiresAt.UnixMilli()
	}
	random := n.Slug == ""
	for attempt := 0; ; attempt++ {
		if random {
			n.Slug = slug.Random(6 + attempt/4)
		}
		_, err := s.db.ExecContext(ctx, "INSERT INTO items ("+cols+") VALUES (?,?,?,?,?,?,?,?,?,0,?,?,?,?)",
			n.Slug, n.Kind, n.Visibility, n.Target, n.Title, n.Filename, n.ContentType, size, sum, n.By, created.UnixMilli(), now.UnixMilli(), expires)
		if err == nil {
			break
		}
		if !strings.Contains(err.Error(), "UNIQUE") {
			return Item{}, err
		}
		if !random || attempt > 20 {
			return Item{}, ErrExists
		}
	}
	s.audit(ctx, n.By, "create", n.Slug, n.Kind+" "+n.Visibility)
	return s.Get(ctx, n.Slug)
}

func validateNew(n *New) error {
	if n.Slug != "" && !slug.Valid(n.Slug) {
		return fmt.Errorf("%w: slug must match %s and not be a reserved path", ErrInvalid, slug.Pattern)
	}
	if n.Visibility != Public && n.Visibility != Protected {
		return fmt.Errorf("%w: visibility must be public or protected", ErrInvalid)
	}
	if len(n.Title) > 200 || len(n.Filename) > 255 || strings.ContainsAny(n.Filename, "/\\\x00\r\n\"") {
		return fmt.Errorf("%w: title or filename too long or contains forbidden characters", ErrInvalid)
	}
	switch n.Kind {
	case KindLink:
		if !ValidTarget(n.Target) {
			return fmt.Errorf("%w: target must be an absolute http or https URL of at most 4096 bytes", ErrInvalid)
		}
		n.Body = nil
	case KindPaste, KindFile:
		n.Target = ""
		if n.Body == nil {
			return fmt.Errorf("%w: content is required", ErrInvalid)
		}
		if n.ContentType == "" {
			n.ContentType = "text/plain; charset=utf-8"
			if n.Kind == KindFile {
				n.ContentType = "application/octet-stream"
			}
		}
		if len(n.ContentType) > 200 || strings.ContainsAny(n.ContentType, "\r\n") {
			return fmt.Errorf("%w: content_type is invalid", ErrInvalid)
		}
	default:
		return fmt.Errorf("%w: kind must be link, paste or file", ErrInvalid)
	}
	return nil
}

// ValidTarget reports whether t is an acceptable redirect target.
func ValidTarget(t string) bool {
	if len(t) == 0 || len(t) > 4096 || strings.ContainsAny(t, " \r\n\t") {
		return false
	}
	l := strings.ToLower(t)
	return (strings.HasPrefix(l, "https://") || strings.HasPrefix(l, "http://")) && len(t) > len("https://")
}

// Update changes the editable fields of an item.
type Update struct {
	Visibility *string
	Title      *string
	Target     *string
	ExpiresAt  **time.Time
}

// Edit applies u to the item and returns it.
func (s *Store) Edit(ctx context.Context, name string, u Update, by string) (Item, error) {
	it, err := s.Get(ctx, name)
	if err != nil {
		return it, err
	}
	if u.Visibility != nil {
		if *u.Visibility != Public && *u.Visibility != Protected {
			return it, fmt.Errorf("%w: visibility must be public or protected", ErrInvalid)
		}
		it.Visibility = *u.Visibility
	}
	if u.Title != nil {
		if len(*u.Title) > 200 {
			return it, fmt.Errorf("%w: title too long", ErrInvalid)
		}
		it.Title = *u.Title
	}
	if u.Target != nil {
		if it.Kind != KindLink || !ValidTarget(*u.Target) {
			return it, fmt.Errorf("%w: only a link has a target, an absolute http or https URL", ErrInvalid)
		}
		it.Target = *u.Target
	}
	var expires any
	if u.ExpiresAt != nil {
		it.ExpiresAt = *u.ExpiresAt
	}
	if it.ExpiresAt != nil {
		expires = it.ExpiresAt.UnixMilli()
	}
	_, err = s.db.ExecContext(ctx, "UPDATE items SET visibility=?, title=?, target=?, expires_at=?, updated_at=? WHERE slug=?",
		it.Visibility, it.Title, it.Target, expires, s.Now().UTC().UnixMilli(), it.Slug)
	if err != nil {
		return it, err
	}
	s.audit(ctx, by, "edit", it.Slug, it.Visibility)
	return s.Get(ctx, it.Slug)
}

// Delete removes an item; its blob goes when no other item uses it.
func (s *Store) Delete(ctx context.Context, name, by string) error {
	it, err := s.Get(ctx, name)
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, "DELETE FROM items WHERE slug = ?", it.Slug); err != nil {
		return err
	}
	if it.SHA256 != "" {
		var n int
		if s.db.QueryRowContext(ctx, "SELECT count(*) FROM items WHERE sha256 = ?", it.SHA256).Scan(&n) == nil && n == 0 {
			os.Remove(s.blobPath(it.SHA256))
		}
	}
	s.audit(ctx, by, "delete", it.Slug, it.Kind)
	return nil
}

// Hit counts one served read.
func (s *Store) Hit(ctx context.Context, name string) {
	s.db.ExecContext(ctx, "UPDATE items SET hits = hits + 1 WHERE slug = ?", name)
}

// Open returns the blob of a paste or file.
func (s *Store) OpenBlob(it Item) (*os.File, error) {
	if it.SHA256 == "" {
		return nil, ErrNotFound
	}
	return os.Open(s.blobPath(it.SHA256))
}

func (s *Store) blobPath(sum string) string { return filepath.Join(s.blobs, sum[:2], sum) }

func (s *Store) putBlob(r io.Reader, max int64) (string, int64, error) {
	f, err := os.CreateTemp(s.tmp, "upload-*")
	if err != nil {
		return "", 0, err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(r, max+1))
	if err != nil {
		return "", 0, err
	}
	if n > max {
		return "", 0, ErrTooLarge
	}
	if err := f.Sync(); err != nil {
		return "", 0, err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	dst := s.blobPath(sum)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return "", 0, err
	}
	if _, err := os.Stat(dst); err == nil {
		return sum, n, nil
	}
	if err := os.Rename(f.Name(), dst); err != nil {
		return "", 0, err
	}
	return sum, n, nil
}

func (s *Store) audit(ctx context.Context, principal, action, name, detail string) {
	s.db.ExecContext(ctx, "INSERT INTO events (at, principal, action, slug, detail) VALUES (?,?,?,?,?)",
		s.Now().UTC().UnixMilli(), principal, action, name, detail)
}

// Events returns the newest audit records.
func (s *Store) Events(ctx context.Context, limit int) ([]Event, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, "SELECT id, at, principal, action, slug, detail FROM events ORDER BY id DESC LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var e Event
		var at int64
		if err := rows.Scan(&e.ID, &at, &e.Principal, &e.Action, &e.Slug, &e.Detail); err != nil {
			return nil, err
		}
		e.At = time.UnixMilli(at).UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}

// Snapshot writes a consistent copy of the database and every referenced
// blob into dir (database via VACUUM INTO, blobs copied once since they never
// change), and removes blobs no longer referenced from it.
func (s *Store) Snapshot(ctx context.Context, dir string) error {
	blobDir := filepath.Join(dir, "blobs")
	if err := os.MkdirAll(blobDir, 0o700); err != nil {
		return err
	}
	tmp := filepath.Join(dir, "short.db.tmp")
	os.Remove(tmp)
	if _, err := s.db.ExecContext(ctx, "VACUUM INTO ?", tmp); err != nil {
		return fmt.Errorf("snapshot: %w", err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, "short.db")); err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT DISTINCT sha256 FROM items WHERE sha256 != ''")
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for rows.Next() {
		var sum string
		if err := rows.Scan(&sum); err != nil {
			rows.Close()
			return err
		}
		keep[sum] = true
	}
	rows.Close()
	// Same sharded layout as the live store (blobs/<sha[:2]>/<sha>), so Open
	// on a snapshot directory restores it as is.
	for sum := range keep {
		shard := filepath.Join(blobDir, sum[:2])
		if err := os.MkdirAll(shard, 0o700); err != nil {
			return err
		}
		dst := filepath.Join(shard, sum)
		if _, err := os.Stat(dst); err == nil {
			continue
		}
		if err := copyFile(s.blobPath(sum), dst); err != nil {
			return err
		}
	}
	shards, err := os.ReadDir(blobDir)
	if err != nil {
		return err
	}
	for _, sh := range shards {
		p := filepath.Join(blobDir, sh.Name())
		if !sh.IsDir() {
			os.Remove(p)
			continue
		}
		files, err := os.ReadDir(p)
		if err != nil {
			return err
		}
		for _, f := range files {
			if !keep[f.Name()] {
				os.Remove(filepath.Join(p, f.Name()))
			}
		}
		os.Remove(p) // only succeeds when the shard is now empty
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.CreateTemp(filepath.Dir(dst), ".copy-*")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(out.Name(), dst)
}
