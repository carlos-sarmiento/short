package store

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readItem(t *testing.T, s *Store, slug string) string {
	t.Helper()
	it, err := s.Get(context.Background(), slug)
	if err != nil {
		t.Fatalf("get %s: %v", slug, err)
	}
	f, err := s.OpenBlob(it)
	if err != nil {
		t.Fatalf("open blob %s: %v", slug, err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A snapshot directory is a complete data dir: Open on it serves the original
// bytes of every paste and file, and blobs deleted since an earlier snapshot
// are pruned from it.
func TestSnapshotRestoresContent(t *testing.T) {
	ctx := context.Background()
	live, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	paste := "#!/bin/sh\necho hello from short\n"
	file := strings.Repeat("\x00\x01binary", 1000)
	for _, n := range []New{
		{Slug: "script", Kind: KindPaste, Visibility: Public, Body: strings.NewReader(paste), MaxBytes: 1 << 20},
		{Slug: "blob.bin", Kind: KindFile, Visibility: Protected, Filename: "blob.bin", ContentType: "application/octet-stream", Body: strings.NewReader(file), MaxBytes: 1 << 20},
		{Slug: "gone", Kind: KindPaste, Visibility: Public, Body: strings.NewReader("deleted later"), MaxBytes: 1 << 20},
	} {
		if _, err := live.Create(ctx, n); err != nil {
			t.Fatalf("create %s: %v", n.Slug, err)
		}
	}
	snap := filepath.Join(t.TempDir(), "snap")
	if err := live.Snapshot(ctx, snap); err != nil {
		t.Fatal(err)
	}
	if err := live.Delete(ctx, "gone", "test"); err != nil {
		t.Fatal(err)
	}
	if err := live.Snapshot(ctx, snap); err != nil {
		t.Fatal(err)
	}

	restored, err := Open(snap)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if got := readItem(t, restored, "script"); got != paste {
		t.Fatalf("paste = %q", got)
	}
	if got := readItem(t, restored, "blob.bin"); got != file {
		t.Fatalf("file content differs (%d bytes)", len(got))
	}
	if _, err := restored.Get(ctx, "gone"); err == nil {
		t.Fatal("deleted item survived the second snapshot")
	}
	var blobs int
	filepath.WalkDir(filepath.Join(snap, "blobs"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			blobs++
		}
		return err
	})
	if blobs != 2 {
		t.Fatalf("snapshot holds %d blobs, want 2", blobs)
	}
}
