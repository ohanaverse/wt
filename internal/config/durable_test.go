package config

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestWriteFileDurableWritesContentAndMode pins what a caller gets back from
// WriteFileDurable: the bytes it passed, at exactly the mode it asked for,
// replacing an earlier file whatever that file's mode was. The token and plist
// writer relies on this: a token left at a looser mode, or a stale body,
// would be a rotation that did not take.
func TestWriteFileDurableWritesContentAndMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file")

	if err := WriteFileDurable(path, []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "v1\n" {
		t.Errorf("content = %q, want v1", got)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", fi.Mode().Perm())
	}

	if err := WriteFileDurable(path, []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(path)
	if string(got) != "v2\n" {
		t.Errorf("content after rewrite = %q, want v2", got)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o644 {
		t.Errorf("mode after rewrite = %v, want 0644", fi.Mode().Perm())
	}

	loose := filepath.Join(dir, "loose")
	if err := os.WriteFile(loose, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(loose, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileDurable(loose, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(loose); fi.Mode().Perm() != 0o600 {
		t.Errorf("a 0644 file written with 0600 ended at %v", fi.Mode().Perm())
	}
}

// TestWriteFileDurableLeavesNoTempFile pins that the writer's temp file (which
// holds the new, possibly secret, bytes) is gone after a success and after a
// failure alike. The failure is a rename of a file over a non-empty directory,
// which fails on every platform after the temp file is written.
func TestWriteFileDurableLeavesNoTempFile(t *testing.T) {
	dir := t.TempDir()
	ok := filepath.Join(dir, "ok")
	if err := WriteFileDurable(ok, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if names := durableDirNames(t, dir); len(names) != 1 || names[0] != "ok" {
		t.Errorf("after a success the directory holds %v, want only ok", names)
	}

	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "inner"), []byte("i"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := durableDirNames(t, dir)
	if err := WriteFileDurable(target, []byte("secret"), 0o600); err == nil {
		t.Fatal("writing over a non-empty directory succeeded")
	}
	after := durableDirNames(t, dir)
	if len(before) != len(after) {
		t.Fatalf("directory held %v before a failed write and %v after", before, after)
	}
	for i := range before {
		if before[i] != after[i] {
			t.Fatalf("directory held %v before a failed write and %v after", before, after)
		}
	}
}

// TestWriteFileDurableMatchesWriteFileAtomicOnTheSameInput pins that the swap
// in modelmode.RealFS.WriteAtomic changes durability only: the same bytes,
// mode and a missing parent end identical through both writers.
func TestWriteFileDurableMatchesWriteFileAtomicOnTheSameInput(t *testing.T) {
	dir := t.TempDir()
	data := []byte("same bytes\n")
	a := filepath.Join(dir, "atomic", "a", "b", "file")
	d := filepath.Join(dir, "durable", "a", "b", "file")
	if err := WriteFileAtomic(a, data, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileDurable(d, data, 0o640); err != nil {
		t.Fatal(err)
	}
	ga, _ := os.ReadFile(a)
	gd, _ := os.ReadFile(d)
	if !bytes.Equal(ga, gd) {
		t.Errorf("content differs: atomic %q, durable %q", ga, gd)
	}
	fa, err := os.Stat(a)
	if err != nil {
		t.Fatal(err)
	}
	fd, err := os.Stat(d)
	if err != nil {
		t.Fatal(err)
	}
	if fa.Mode().Perm() != fd.Mode().Perm() {
		t.Errorf("mode differs: atomic %v, durable %v", fa.Mode().Perm(), fd.Mode().Perm())
	}
	if _, err := os.Stat(filepath.Dir(d)); err != nil {
		t.Errorf("durable did not create the missing parent: %v", err)
	}
}

func durableDirNames(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	return names
}
