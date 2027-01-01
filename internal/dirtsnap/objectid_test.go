package dirtsnap

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestObjectIDMatchesGitHashObject pins the in-process id to git's own
// `hash-object --no-filters` for blobs of every awkward content and for a
// tree. Why: the dirt check compares these ids with a rescue record's, and the
// answer decides whether uncommitted work may be removed.
func TestObjectIDMatchesGitHashObject(t *testing.T) {
	dir := newRepo(t)
	for name, body := range map[string][]byte{
		"empty":   {},
		"text":    []byte("hello\n"),
		"crlf":    []byte("a\r\nb\r\n"),
		"binary":  {0, 1, 2, 0xff, 0},
		"no-eol":  []byte("x"),
		"1 MiB":   bytes.Repeat([]byte("abcdefgh"), 1<<17),
		"utf8":    []byte("é ü 漢\n"),
		"keyword": []byte("$Id$\n"),
	} {
		got, err := runIn(dir)(body, "hash-object", "--no-filters", "-t", "blob", "--stdin")
		if err != nil {
			t.Fatal(err)
		}
		if want := string(bytes.TrimSpace(got)); objectID("blob", body) != want {
			t.Errorf("%s: objectID = %s, git = %s", name, objectID("blob", body), want)
		}
	}
	entries, err := runIn(dir)(nil, "cat-file", "tree", "HEAD^{tree}")
	if err != nil {
		t.Fatal(err)
	}
	if want := gitT(t, dir, nil, "rev-parse", "HEAD^{tree}"); objectID("tree", entries) != want {
		t.Errorf("tree: objectID = %s, git = %s", objectID("tree", entries), want)
	}
}

// TestBuildWriteFalseHashesInProcessLikeGit pins that write=false runs no
// hash-object and still names the tree git's storing path names, with
// autocrlf, a clean filter, a symlink, an executable and an emptied
// directory in play. Why: the storing path (`hash-object -w --no-filters`)
// wrote the record the read-only answer is compared with, so a filter applied
// or skipped on one side only would change what reads as safe to remove.
func TestBuildWriteFalseHashesInProcessLikeGit(t *testing.T) {
	dir := newRepo(t)
	gitT(t, dir, nil, "config", "core.autocrlf", "true")
	gitT(t, dir, nil, "config", "filter.up.clean", "tr a-z A-Z")
	writeFile(t, filepath.Join(dir, ".gitattributes"), "*.up filter=up\n", 0o644)
	writeFile(t, filepath.Join(dir, "f.up"), "filtered\n", 0o644)
	writeFile(t, filepath.Join(dir, "a.txt"), "a\r\nb\r\n", 0o644)
	writeFile(t, filepath.Join(dir, "n", "m", "tool"), "#!/bin/sh\n", 0o755)
	writeFile(t, filepath.Join(dir, "empty"), "", 0o644)
	if err := os.Symlink("a.txt", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	rm(t, filepath.Join(dir, "x", "y.txt"))

	var calls []string
	read, err := Build(dir, recordingRunner(dir, &calls), false, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range calls {
		if c == "hash-object" {
			t.Fatalf("write=false ran hash-object: %v", calls)
		}
	}
	stored, err := Build(dir, runIn(dir), true, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if read != stored {
		t.Fatalf("write=false = %s, write=true = %s", read, stored)
	}
}

// TestBuildWriteFalseNamesATreeGitRefusesToStore pins that a working tree
// whose root hash-object may refuse as malformed (a symlink named .gitignore)
// still gets the id git's own index gives it. Why: the id is compared with a
// rescue record's, so it must be the true one, never a made-up name.
func TestBuildWriteFalseNamesATreeGitRefusesToStore(t *testing.T) {
	dir := newRepo(t)
	if err := os.Symlink("a.txt", filepath.Join(dir, ".gitignore")); err != nil {
		t.Fatal(err)
	}
	got, err := Build(dir, runIn(dir), false, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	gitT(t, dir, nil, "add", "-A")
	if want := gitT(t, dir, nil, "write-tree"); got != want {
		t.Errorf("Build = %s, git write-tree = %s", got, want)
	}
}
