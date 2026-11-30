package scores

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// write puts body in path, failing the test on an error.
func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestLoadNeverFails pins every way a file gives no scores: each is a Result
// that is not Usable, with the exact one-line problem PR2 prints, the path the
// caller asked for, and nothing to look up. Load must hand a caller a Result
// for any input, never an error or a panic, because the model server builds
// its catalog from it on every request.
func TestLoadNeverFails(t *testing.T) {
	dir := t.TempDir()
	file := func(name, body string) string {
		p := filepath.Join(dir, name)
		write(t, p, body)
		return p
	}
	unreadable := file("unreadable.toml", string(models(entry("qwen3.8-27b"))))
	if err := os.Chmod(unreadable, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(unreadable, 0o644) })

	cases := []struct {
		name, path, problem string
		skip                bool
	}{
		{"absent", filepath.Join(dir, "absent.toml"), "no scores file", false},
		{"empty path", "", "no scores file", false},
		{"directory", dir, "scores file is not a regular file", false},
		{"bad toml", file("bad.toml", "[[models]\n"), "scores file is not valid TOML", false},
		{"bad schema", file("schema.toml", "schema = 9\n"), "scores file schema 9 is not supported (wt reads schema 1)", false},
		{"header only", file("header.toml", hdr), "scores file has no usable entries", false},
		{"unreadable", unreadable, "scores file cannot be read", os.Geteuid() == 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.skip {
				t.Skip("running as root: a mode 0 file is readable")
			}
			r := newLoader().load(c.path, nil)
			if r.Usable {
				t.Errorf("Usable = true, want false")
			}
			if r.Info.Problem != c.problem {
				t.Errorf("Problem = %q, want %q", r.Info.Problem, c.problem)
			}
			if r.Path != c.path {
				t.Errorf("Path = %q, want %q", r.Path, c.path)
			}
			if r.Info.StaleSources == nil {
				t.Error("StaleSources is nil, want a non-nil empty slice")
			}
			if _, ok := r.Index.Lookup("qwen3.8-27b"); ok || r.Index.Len() != 0 {
				t.Errorf("a failed load found an entry (Len %d)", r.Index.Len())
			}
			if strings.Contains(r.Info.Problem, dir) {
				t.Errorf("Problem names the path: %q", r.Info.Problem)
			}
			for _, n := range r.Notes {
				if strings.Contains(n, dir) {
					t.Errorf("a note names the path: %q", n)
				}
			}
		})
	}
}

// TestProblemsNeverNameThePath holds the wire rule: the Problem line goes to
// sessions in PR2 and the host's path must never go with it, whatever the
// file's directory is called.
func TestProblemsNeverNameThePath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "secret-dir-name")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(dir, "bad.toml")
	write(t, bad, "[[models]\n")
	for _, p := range []string{bad, filepath.Join(dir, "gone.toml"), dir} {
		if got := newLoader().load(p, nil).Info.Problem; got == "" || strings.Contains(got, "secret-dir-name") {
			t.Errorf("Problem for %s = %q", filepath.Base(p), got)
		}
	}
}

// sparse makes a file of exactly size bytes (a hole, so no disk is used).
func sparse(t *testing.T, path string, size int64) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
}

// TestLoadOversizedIsNotRead pins the cap and its boundary: one byte over
// MaxFileSize is refused from the stat, with no read, so a hostile huge file
// costs no memory; exactly MaxFileSize is read (and fails on its NUL bytes as
// syntax, not as oversized).
func TestLoadOversizedIsNotRead(t *testing.T) {
	dir := t.TempDir()
	over := filepath.Join(dir, "over.toml")
	sparse(t, over, MaxFileSize+1)
	l := newLoader()
	if r := l.load(over, nil); r.Usable || r.Info.Problem != problemOversized || l.reads != 0 {
		t.Errorf("over the cap: Usable %v, Problem %q, reads %d", r.Usable, r.Info.Problem, l.reads)
	}
	if problemOversized != "scores file is over 16 MiB" {
		t.Errorf("problemOversized = %q", problemOversized)
	}

	exact := filepath.Join(dir, "exact.toml")
	sparse(t, exact, MaxFileSize)
	l = newLoader()
	if r := l.load(exact, nil); r.Usable || r.Info.Problem != problemSyntax || l.reads != 1 {
		t.Errorf("at the cap: Usable %v, Problem %q, reads %d", r.Usable, r.Info.Problem, l.reads)
	}
}

// TestLoadReadsAtMostLimitPlusOne covers a file that grows between the stat
// and the read: the read stops one byte past the limit, so a file that is
// being appended to cannot be read without bound.
func TestLoadReadsAtMostLimitPlusOne(t *testing.T) {
	p := filepath.Join(t.TempDir(), "grow.toml")
	write(t, p, strings.Repeat("#", 40))
	l := newLoader()
	l.limit = 64
	l.afterOpen = func() {
		f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Error(err)
			return
		}
		defer f.Close()
		f.WriteString(strings.Repeat("#", 100))
	}
	r := l.load(p, nil)
	if r.Usable || r.Info.Problem != problemOversized {
		t.Errorf("Usable %v, Problem %q", r.Usable, r.Info.Problem)
	}
	if l.lastRead != 65 {
		t.Errorf("lastRead = %d, want 65", l.lastRead)
	}
	if l.have {
		t.Error("a file that grew past the limit was cached")
	}
}

// TestLoadCacheHit pins the point of the cache: a second load of an unchanged
// file neither reads nor parses it again.
func TestLoadCacheHit(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.toml")
	write(t, p, string(models(entry("qwen3.8-27b"), entry("glm-5.3"))))
	l := newLoader()
	a, b := l.load(p, nil), l.load(p, nil)
	if l.parses != 1 || l.reads != 1 {
		t.Errorf("parses = %d, reads = %d, want 1 and 1", l.parses, l.reads)
	}
	if !a.Usable || !b.Usable || a.Index.Len() != 2 || b.Index.Len() != 2 {
		t.Errorf("results differ: %+v / %+v", a, b)
	}
	if !equalInfo(a.Info, b.Info) {
		t.Errorf("Info differs: %+v vs %+v", a.Info, b.Info)
	}
}

func equalInfo(a, b Info) bool {
	return a.Scorer == b.Scorer && a.ScorerVersion == b.ScorerVersion && a.CatalogVersion == b.CatalogVersion &&
		a.GeneratedAt == b.GeneratedAt && a.Problem == b.Problem && slices.Equal(a.StaleSources, b.StaleSources)
}

// TestLoadCacheKey pins what the key is: path, size and modification time. A
// rewrite that changes the size or the time is read again; one that keeps both
// is not, which documents that size plus mtime is the whole key.
func TestLoadCacheKey(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.toml")
	write(t, p, string(models(entry("qwen3.8-27b"))))
	l := newLoader()
	l.load(p, nil)

	write(t, p, string(models(entry("qwen3.8-27b"), entry("glm-5.3"))))
	if r := l.load(p, nil); l.parses != 2 || r.Index.Len() != 2 {
		t.Errorf("after a size change: parses = %d, Len = %d", l.parses, r.Index.Len())
	}

	held := time.Unix(0, l.key.mtimeNano)
	write(t, p, string(models(entry("qwen3.8-27c"), entry("glm-5.3"))))
	if err := os.Chtimes(p, held.Add(2*time.Second), held.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if r := l.load(p, nil); l.parses != 3 {
		t.Errorf("after an mtime change: parses = %d, want 3 (Len %d)", l.parses, r.Index.Len())
	}

	held = time.Unix(0, l.key.mtimeNano)
	write(t, p, string(models(entry("qwen3.8-27d"), entry("glm-5.3"))))
	if err := os.Chtimes(p, held, held); err != nil {
		t.Fatal(err)
	}
	r := l.load(p, nil)
	if l.parses != 3 {
		t.Errorf("same size and mtime: parses = %d, want 3", l.parses)
	}
	if _, ok := r.Index.Lookup("qwen3.8-27c"); !ok {
		t.Error("the cached parse was not served for an unchanged key")
	}
}

// TestLoadCacheIsCatalogIndependent pins the carry-over PR2 relies on: the
// cache holds what the file says, not what a catalog made of it, so the same
// cached file read under another catalog (the host builds one per request, and
// an overlay edit changes it) is resolved again: a superseded name becomes
// the current one without the file being read or parsed a second time.
func TestLoadCacheIsCatalogIndependent(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.toml")
	write(t, p, string(models(entry("qwen3.8-27b-old"))))
	l := newLoader()
	plain := l.load(p, nil)
	cat := l.load(p, testCatalog(t))
	if l.parses != 1 {
		t.Errorf("parses = %d, want 1", l.parses)
	}
	if _, ok := plain.Index.Lookup("qwen3.8-27b-old"); !ok {
		t.Error("without a catalog the written name should be the key")
	}
	if _, ok := cat.Index.Lookup("qwen3.8-27b"); !ok {
		t.Error("with the catalog the superseded name should read under the current one")
	}
	if _, ok := cat.Index.Lookup("qwen3.8-27b-old"); ok {
		t.Error("the catalog result still holds the superseded name")
	}
	again := l.load(p, nil)
	if _, ok := again.Index.Lookup("qwen3.8-27b-old"); !ok {
		t.Error("a nil-catalog load after a catalog one was served the catalog's result")
	}
}

// TestLoadResultIsACopy pins that a Result never aliases the cache: a caller
// that sorts StaleSources, trims Notes or edits an entry must not change what
// the next load returns. The file has a stale source, a note and two names so
// every copied slice has something to poison.
func TestLoadResultIsACopy(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.toml")
	// Both notes are parse-time ones, the kind the cache holds, and resolve
	// adds none: an added note would append to a fresh array and hide a
	// Notes slice that shared the cache's.
	body := hdr + "[sources.arena]\nstatus = \"stale\"\n[sources.zed]\nstatus = \"error\"\n" +
		"[[models]]\nidentity_name = \"dropped-a\"\ndisplay = \"\"\n" +
		"[[models]]\nidentity_name = \"dropped-b\"\ndisplay = \"\"\n" +
		"[[models]]\nidentity_name = \"qwen3.8-27b\"\ndisplay = \"S1\"\nsort = 1\n"
	write(t, p, body)
	l := newLoader()
	first := l.load(p, nil)
	if len(first.Info.StaleSources) != 2 || len(first.Notes) != 2 {
		t.Fatalf("fixture gives StaleSources %q, Notes %q", first.Info.StaleSources, first.Notes)
	}
	wantStale := slices.Clone(first.Info.StaleSources)
	wantNote := first.Notes[0]

	first.Info.StaleSources[0] = "poisoned"
	first.Notes[0] = "poisoned"
	first.Notes = first.Notes[:0]
	first.Info.StaleSources = first.Info.StaleSources[:0]

	second := l.load(p, nil)
	if l.parses != 1 {
		t.Fatalf("parses = %d: the second load was not from the cache", l.parses)
	}
	if !slices.Equal(second.Info.StaleSources, wantStale) {
		t.Errorf("StaleSources = %q, want %q", second.Info.StaleSources, wantStale)
	}
	if len(second.Notes) == 0 || second.Notes[0] != wantNote {
		t.Errorf("Notes = %q, want first %q", second.Notes, wantNote)
	}
}

// TestLoadDoesNotCacheFailures pins that a missing file is asked about again
// each time: a scorer that writes the file after wt started must be seen.
func TestLoadDoesNotCacheFailures(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.toml")
	l := newLoader()
	if r := l.load(p, nil); r.Info.Problem != problemMissing {
		t.Fatalf("Problem = %q", r.Info.Problem)
	}
	write(t, p, string(models(entry("qwen3.8-27b"))))
	if r := l.load(p, nil); !r.Usable || l.parses != 1 {
		t.Errorf("Usable %v, parses %d, Problem %q", r.Usable, l.parses, r.Info.Problem)
	}
}

// TestLoadFollowsASymlink pins that a scorer may keep the file elsewhere and
// link it in (dotfiles), and that a dangling link reads as a missing file, not
// as an error.
func TestLoadFollowsASymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.toml")
	write(t, target, string(models(entry("qwen3.8-27b"))))
	link := filepath.Join(dir, "link.toml")
	if err := os.Symlink(target, link); err != nil {
		t.Skip("no symlinks here:", err)
	}
	if r := newLoader().load(link, nil); !r.Usable || r.Index.Len() != 1 {
		t.Errorf("link to a file: Usable %v, Problem %q", r.Usable, r.Info.Problem)
	}
	dangling := filepath.Join(dir, "dangling.toml")
	if err := os.Symlink(filepath.Join(dir, "nothing.toml"), dangling); err != nil {
		t.Fatal(err)
	}
	if r := newLoader().load(dangling, nil); r.Usable || r.Info.Problem != problemMissing {
		t.Errorf("dangling link: Usable %v, Problem %q", r.Usable, r.Info.Problem)
	}
}

// TestPackageLoadUsesTheProcessCache checks the exported entry point reads a
// file and answers the same twice (it goes through the one process cache).
func TestPackageLoadUsesTheProcessCache(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.toml")
	write(t, p, string(models(entry("qwen3.8-27b"))))
	a, b := Load(p, nil), Load(p, nil)
	if !a.Usable || !equalInfo(a.Info, b.Info) || a.Path != p || b.Path != p {
		t.Errorf("Load results differ: %+v / %+v", a, b)
	}
}
