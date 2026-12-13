package tokenfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

var wnow = time.Date(2026, 12, 13, 9, 30, 0, 0, time.UTC)

// listing returns the sorted directory names, without the writer's lock file.
func listing(t *testing.T, dir string) []string {
	t.Helper()
	des, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, de := range des {
		if de.Name() != ".lock" {
			out = append(out, de.Name())
		}
	}
	return out
}

func mustAdd(t *testing.T, dir, name, token string, g Grants) AddResult {
	t.Helper()
	r, err := Add(dir, name, token, g, wnow)
	if err != nil {
		t.Fatalf("Add %s: %v", name, err)
	}
	return r
}

func noTemps(t *testing.T, dir string) {
	t.Helper()
	for _, n := range listing(t, dir) {
		if strings.HasPrefix(n, ".tmp") {
			t.Errorf("temp file left behind: %s", n)
		}
	}
}

// TestAddThenLoadStore checks the reader sees what Add wrote, with the grants
// and fingerprint, and that the files are 0600 and the directory 0700; the
// reader is the only judge of whether the writer's output is usable.
func TestAddThenLoadStore(t *testing.T) {
	defFile, _ := fixture(t)
	dir := filepath.Join(t.TempDir(), "a", "tokens")
	r := mustAdd(t, dir, "vm-build", tok("x"), Grants{HeaderMode: true})
	mustAdd(t, dir, "peer", tok("y"), Grants{Admin: true})
	if r.Fingerprint != Fingerprint(tok("x")) || r.TokenPath != filepath.Join(dir, "vm-build") || r.IndexPath != filepath.Join(dir, IndexName) {
		t.Fatalf("result %+v", r)
	}
	s, err := LoadStore(defFile, dir)
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := s.Match(tok("x")); !ok || e.Name != "vm-build" || !e.HeaderMode || e.Admin {
		t.Fatalf("vm-build: %v %v", e, ok)
	}
	if e, ok := s.Match(tok("y")); !ok || e.Name != "peer" || e.HeaderMode || !e.Admin {
		t.Fatalf("peer: %v %v", e, ok)
	}
	if s.Degraded() != "" || len(s.Notes()) != 0 {
		t.Fatalf("degraded %q notes %v", s.Degraded(), s.Notes())
	}
	if di, _ := os.Stat(dir); di.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", di.Mode().Perm())
	}
	for _, n := range []string{"vm-build", IndexName, ".lock"} {
		if fi, _ := os.Stat(filepath.Join(dir, n)); fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode %v", n, fi.Mode().Perm())
		}
	}
	noTemps(t, dir)
	if got, err := ReadNamed(dir, "peer"); err != nil || got != tok("y") {
		t.Fatalf("ReadNamed: %v", err)
	}
}

// TestAddRefusals checks every refusal leaves the directory as it was, so a
// bad request never half-creates a token.
func TestAddRefusals(t *testing.T) {
	cases := []struct {
		name, tname, token string
		setup              func(t *testing.T, dir string)
		wantErr            error
		wantText           string
	}{
		{name: "default", tname: "default", token: tok("a"), wantText: "reserved"},
		{name: "upper", tname: "Bad", token: tok("a"), wantText: "invalid token name"},
		{name: "dot", tname: ".x", token: tok("a"), wantText: "invalid token name"},
		{name: "slash", tname: "a/b", token: tok("a"), wantText: "invalid token name"},
		{name: "long", tname: strings.Repeat("a", 33), token: tok("a"), wantText: "invalid token name"},
		{name: "short token", tname: "ok", token: "short", wantText: "shorter"},
		{name: "exists", tname: "ok", token: tok("a"), wantErr: ErrExists,
			setup: func(t *testing.T, dir string) { writeFile(t, filepath.Join(dir, "ok"), tok("b")+"\n", 0o600) }},
		{name: "malformed index", tname: "ok", token: tok("a"), wantErr: ErrIndexMalformed,
			setup: func(t *testing.T, dir string) { writeFile(t, filepath.Join(dir, IndexName), "version = [", 0o600) }},
		{name: "group writable dir", tname: "ok", token: tok("a"), wantText: "writable by group",
			setup: func(t *testing.T, dir string) {
				if err := os.Chmod(dir, 0o770); err != nil {
					t.Fatal(err)
				}
			}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, dir := fixture(t)
			if c.setup != nil {
				c.setup(t, dir)
			}
			before := listing(t, dir)
			_, err := Add(dir, c.tname, c.token, Grants{}, wnow)
			if err == nil {
				t.Fatal("expected a refusal")
			}
			if c.wantErr != nil && !errors.Is(err, c.wantErr) {
				t.Fatalf("error %v, want %v", err, c.wantErr)
			}
			if c.wantText != "" && !strings.Contains(err.Error(), c.wantText) {
				t.Fatalf("error %q lacks %q", err, c.wantText)
			}
			if strings.Contains(err.Error(), tok("a")) {
				t.Fatal("error holds the token")
			}
			if after := listing(t, dir); !reflect.DeepEqual(before, after) {
				t.Fatalf("directory changed: %v -> %v", before, after)
			}
		})
	}
}

// TestAddRefusesSymlinkDir checks a symlinked token directory is refused and
// its target is not written into.
func TestAddRefusesSymlinkDir(t *testing.T) {
	_, real := fixture(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Add(link, "ok", tok("a"), Grants{}, wnow); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("error %v", err)
	}
	if got := listing(t, real); len(got) != 0 {
		t.Fatalf("target written: %v", got)
	}
}

// TestAddIndexRoundTrip checks a rewrite keeps the other entries (grants,
// created), replaces an entry of the same name left by an earlier file, and
// stays sorted, so no add can silently change another token's grants.
func TestAddIndexRoundTrip(t *testing.T) {
	_, dir := fixture(t)
	mustAdd(t, dir, "zeta", tok("z"), Grants{Admin: true})
	mustAdd(t, dir, "alpha", tok("a"), Grants{HeaderMode: true})
	// A stale entry for "mid" (no file): add replaces it.
	idx, _ := readIndex(filepath.Join(dir, IndexName))
	idx["mid"] = indexEntry{Name: "mid", FP: "deadbeef", HeaderMode: true, Admin: true, Created: wnow}
	if err := rewriteIndex(dir, idx); err != nil {
		t.Fatal(err)
	}
	later := wnow.Add(time.Hour)
	if _, err := Add(dir, "mid", tok("m"), Grants{}, later); err != nil {
		t.Fatal(err)
	}
	idx, err := readIndex(filepath.Join(dir, IndexName))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]indexEntry{
		"zeta":  {Name: "zeta", FP: Fingerprint(tok("z")), Admin: true, Created: wnow},
		"alpha": {Name: "alpha", FP: Fingerprint(tok("a")), HeaderMode: true, Created: wnow},
		"mid":   {Name: "mid", FP: Fingerprint(tok("m")), Created: later},
	}
	if len(idx) != 3 {
		t.Fatalf("index %+v", idx)
	}
	for n, w := range want {
		g := idx[n]
		if g.FP != w.FP || g.HeaderMode != w.HeaderMode || g.Admin != w.Admin || !g.Created.Equal(w.Created) {
			t.Errorf("%s: got %+v want %+v", n, g, w)
		}
	}
	raw, _ := os.ReadFile(filepath.Join(dir, IndexName))
	if !strings.HasPrefix(string(raw), "version = 1\n") || strings.Index(string(raw), `"alpha"`) > strings.Index(string(raw), `"mid"`) || strings.Index(string(raw), `"mid"`) > strings.Index(string(raw), `"zeta"`) {
		t.Fatalf("index not sorted:\n%s", raw)
	}
	noTemps(t, dir)
}

// TestRevoke checks both halves go, in the finishable cases too: only the
// file left, only the index entry left, and a second revoke is not found.
func TestRevoke(t *testing.T) {
	t.Run("both", func(t *testing.T) {
		_, dir := fixture(t)
		mustAdd(t, dir, "a", tok("a"), Grants{})
		mustAdd(t, dir, "b", tok("b"), Grants{Admin: true})
		r, err := Revoke(dir, "a")
		if err != nil || !r.IndexEntryRemoved || !r.FileRemoved || r.IndexSkipped || r.Fingerprint != Fingerprint(tok("a")) {
			t.Fatalf("%+v %v", r, err)
		}
		if has, _ := HasEntry(dir, "a"); has {
			t.Fatal("entry remains")
		}
		if has, _ := HasEntry(dir, "b"); !has {
			t.Fatal("other entry lost")
		}
		if _, err := Revoke(dir, "a"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("second revoke: %v", err)
		}
		noTemps(t, dir)
	})
	t.Run("only file", func(t *testing.T) {
		_, dir := fixture(t)
		writeFile(t, filepath.Join(dir, "a"), tok("a")+"\n", 0o600)
		r, err := Revoke(dir, "a")
		if err != nil || r.IndexEntryRemoved || !r.FileRemoved {
			t.Fatalf("%+v %v", r, err)
		}
	})
	t.Run("only index entry", func(t *testing.T) {
		_, dir := fixture(t)
		mustAdd(t, dir, "a", tok("a"), Grants{})
		if err := os.Remove(filepath.Join(dir, "a")); err != nil {
			t.Fatal(err)
		}
		r, err := Revoke(dir, "a")
		if err != nil || !r.IndexEntryRemoved || r.FileRemoved || r.Fingerprint != "" {
			t.Fatalf("%+v %v", r, err)
		}
	})
	t.Run("malformed index still removes file", func(t *testing.T) {
		_, dir := fixture(t)
		writeFile(t, filepath.Join(dir, "a"), tok("a")+"\n", 0o600)
		writeFile(t, filepath.Join(dir, IndexName), "version = [", 0o600)
		r, err := Revoke(dir, "a")
		if err != nil || !r.IndexSkipped || !r.FileRemoved || r.IndexEntryRemoved {
			t.Fatalf("%+v %v", r, err)
		}
		if raw, _ := os.ReadFile(filepath.Join(dir, IndexName)); string(raw) != "version = [" {
			t.Fatal("malformed index was rewritten")
		}
		if _, err := HasEntry(dir, "a"); !errors.Is(err, ErrIndexMalformed) {
			t.Fatalf("HasEntry: %v", err)
		}
	})
	t.Run("refusals", func(t *testing.T) {
		_, dir := fixture(t)
		if _, err := Revoke(dir, "default"); err == nil || !strings.Contains(err.Error(), "rotate") {
			t.Fatalf("default: %v", err)
		}
		if _, err := Revoke(dir, "Bad"); err == nil {
			t.Fatal("invalid name accepted")
		}
		if _, err := Revoke(dir, "nope"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("unknown: %v", err)
		}
		if _, err := Revoke(filepath.Join(dir, "absent"), "nope"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("absent dir: %v", err)
		}
	})
}

// TestReadNamedAndHasEntry checks ReadNamed applies the reader's checks (a
// loose file is refused, an absent one is ErrNotFound) and HasEntry is false
// on an absent index, because the CLI branches on both.
func TestReadNamedAndHasEntry(t *testing.T) {
	_, dir := fixture(t)
	if _, err := ReadNamed(dir, "a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("absent: %v", err)
	}
	if has, err := HasEntry(dir, "a"); has || err != nil {
		t.Fatalf("no index: %v %v", has, err)
	}
	writeFile(t, filepath.Join(dir, "a"), tok("a")+"\n", 0o644)
	if _, err := ReadNamed(dir, "a"); err == nil || errors.Is(err, ErrNotFound) || strings.Contains(err.Error(), tok("a")) {
		t.Fatalf("loose: %v", err)
	}
	if _, err := ReadNamed(dir, "default"); err == nil {
		t.Fatal("default accepted")
	}
}

// TestAddConcurrent checks writers are serialized: many Adds of different
// names at once all land, with a readable index holding every one, because an
// unlocked read-modify-write of index.toml would lose entries.
func TestAddConcurrent(t *testing.T) {
	defFile, dir := fixture(t)
	const n = 12
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := Add(dir, fmt.Sprintf("t%02d", i), strings.Repeat(string(rune('e'+i)), 40), Grants{Admin: i%2 == 0}, wnow)
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	s, err := LoadStore(defFile, dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		e, ok := s.Match(strings.Repeat(string(rune('e'+i)), 40))
		if !ok || e.Admin != (i%2 == 0) {
			t.Errorf("t%02d: %v %v", i, e, ok)
		}
	}
	if len(s.Notes()) != 0 {
		t.Fatalf("notes %v", s.Notes())
	}
	noTemps(t, dir)
}

// TestReloaderSeesWriter checks a running Reloader picks up an Add and a
// Revoke made by the writer within one rate-limit tick, with the grant, so
// the CLI's "no restart needed" promise holds against the real reader.
func TestReloaderSeesWriter(t *testing.T) {
	defFile, dir := fixture(t)
	r, clk, _ := newReloader(t, defFile, dir)
	mustAdd(t, dir, "peer", tok("p"), Grants{HeaderMode: true})
	clk.Advance(time.Second)
	e, ok := r.Current().Match(tok("p"))
	if !ok || !e.HeaderMode || e.Admin {
		t.Fatalf("after add: %v %v", e, ok)
	}
	if _, err := Revoke(dir, "peer"); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Second)
	if _, ok := r.Current().Match(tok("p")); ok {
		t.Fatal("revoked token still accepted")
	}
}

// TestWriteOrderLeavesASafeStateWhenInterrupted pins the crash-safety order of
// spec 4.1 by stopping each write after its first step. Add: the token file
// has landed and the index has no entry, so the token is valid with no grants
// (never a grant with no token). Revoke: the index entry is gone and the file
// still there, so the token is still valid but restrictive, and running revoke
// again finishes it. It matters because swapping either order would leave a
// grant for a token that does not exist, or a revoked token that keeps its
// grants for a later file of the same name, and no end-state test would notice.
func TestWriteOrderLeavesASafeStateWhenInterrupted(t *testing.T) {
	stop := errors.New("interrupted")
	def := filepath.Join(t.TempDir(), "default.token")
	if err := os.WriteFile(def, []byte(strings.Repeat("d", 40)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "tokens")
	tok := strings.Repeat("a", 40)

	if _, err := add(dir, "peer", tok, Grants{HeaderMode: true, Admin: true}, wnow, writeHooks{afterFirst: func() error { return stop }}); !errors.Is(err, stop) {
		t.Fatalf("add stopped after its first step: %v", err)
	}
	s, _ := LoadStore(def, dir)
	e, ok := s.Match(tok)
	if !ok || e.HeaderMode || e.Admin {
		t.Fatalf("after an interrupted add the token is %+v ok %v, want valid with no grants", e, ok)
	}
	if has, _ := HasEntry(dir, "peer"); has {
		t.Fatal("an interrupted add left an index entry before the token file was complete")
	}

	// A finished add, then a revoke stopped after its index step.
	if err := os.Remove(filepath.Join(dir, "peer")); err != nil {
		t.Fatal(err)
	}
	mustAdd(t, dir, "peer", tok, Grants{HeaderMode: true, Admin: true})
	if _, err := revoke(dir, "peer", writeHooks{afterFirst: func() error { return stop }}); !errors.Is(err, stop) {
		t.Fatalf("revoke stopped after its first step: %v", err)
	}
	if has, _ := HasEntry(dir, "peer"); has {
		t.Fatal("the index entry survived the first step of revoke")
	}
	s, _ = LoadStore(def, dir)
	if e, ok := s.Match(tok); !ok || e.HeaderMode || e.Admin {
		t.Fatalf("after an interrupted revoke the token is %+v ok %v, want valid and restrictive", e, ok)
	}
	res, err := Revoke(dir, "peer")
	if err != nil || !res.FileRemoved || res.IndexEntryRemoved {
		t.Fatalf("finishing the revoke: %+v, %v; want only the file removed", res, err)
	}
	s, _ = LoadStore(def, dir)
	if _, ok := s.Match(tok); ok {
		t.Fatal("the token is still valid after the revoke was finished")
	}
}

// TestAddRefusesPaddedTokens pins that a token with leading or trailing space
// is refused: the reader trims the file, so its fingerprint would not match the
// index entry and the grants would silently never apply.
func TestAddRefusesPaddedTokens(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tokens")
	for _, tok := range []string{" " + strings.Repeat("a", 40), strings.Repeat("a", 40) + " ", strings.Repeat("a", 31) + " "} {
		if _, err := Add(dir, "pad", tok, Grants{}, wnow); err == nil {
			t.Errorf("Add accepted %q", tok)
		}
	}
}

// TestCheckAddMatchesAddRefusals pins that CheckAdd, the dry run's check,
// refuses what Add refuses before it writes (a taken name, a reserved name, a
// malformed index) and writes nothing itself, not even the missing directory.
// It matters because a dry run that says "nothing was created" for a command
// the real run refuses misleads the first thing people try.
func TestCheckAddMatchesAddRefusals(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "tokens")
	if err := CheckAdd(dir, "peer"); err != nil {
		t.Fatalf("absent directory: %v", err)
	}
	if _, err := os.Lstat(dir); err == nil {
		t.Fatal("CheckAdd created the directory")
	}
	mustAdd(t, dir, "peer", strings.Repeat("a", 40), Grants{})
	if err := CheckAdd(dir, "peer"); !errors.Is(err, ErrExists) {
		t.Errorf("taken name: %v, want ErrExists", err)
	}
	if err := CheckAdd(dir, "default"); err == nil {
		t.Error("reserved name accepted")
	}
	if err := CheckAdd(dir, "other"); err != nil {
		t.Errorf("free name: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, IndexName), []byte("not toml ["), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckAdd(dir, "other"); !errors.Is(err, ErrIndexMalformed) {
		t.Errorf("malformed index: %v, want ErrIndexMalformed", err)
	}
}

// TestWritersSweepStaleTempFiles pins that Add and Revoke remove the dot-named
// temp files a killed writer left behind. Why it matters: such a file holds a
// token value the reader skips and nothing else would ever delete.
func TestWritersSweepStaleTempFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tokens")
	mustAdd(t, dir, "peer", strings.Repeat("a", MinLength), Grants{})
	stale := filepath.Join(dir, ".tmp-peer-123")
	if err := os.WriteFile(stale, []byte("leftover-token-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustAdd(t, dir, "other", strings.Repeat("b", MinLength), Grants{})
	if _, err := os.Lstat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Add left the stale temp file: %v", err)
	}
	if err := os.WriteFile(stale, []byte("leftover-token-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Revoke(dir, "peer"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Revoke left the stale temp file: %v", err)
	}
}

// snapshot returns every file in dir (but the lock file) with its content, so
// a refusal test can prove nothing changed.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, n := range listing(t, dir) {
		b, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			t.Fatal(err)
		}
		out[n] = string(b)
	}
	return out
}

// TestRotateKeepsGrantsAndCreated checks the happy path against the real
// reader: the old value stops working, the new one carries the same grants,
// the fingerprint changes, Created is kept and another token is untouched. It
// matters because rotate promises a client keeps its scopes with no restart.
func TestRotateKeepsGrantsAndCreated(t *testing.T) {
	defFile, dir := fixture(t)
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, err := Add(dir, "peer", tok("a"), Grants{HeaderMode: true, Admin: true}, created); err != nil {
		t.Fatal(err)
	}
	mustAdd(t, dir, "other", tok("o"), Grants{})
	res, err := Rotate(dir, "peer", tok("b"), wnow)
	if err != nil {
		t.Fatal(err)
	}
	want := RotateResult{OldFingerprint: Fingerprint(tok("a")), Fingerprint: Fingerprint(tok("b")), HadEntry: true, GrantsKept: true, Grants: Grants{HeaderMode: true, Admin: true}}
	if res != want {
		t.Fatalf("result %+v want %+v", res, want)
	}
	s, err := LoadStore(defFile, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Match(tok("a")); ok {
		t.Fatal("old value still valid")
	}
	if e, ok := s.Match(tok("b")); !ok || e.Name != "peer" || !e.HeaderMode || !e.Admin {
		t.Fatalf("new value: %+v %v", e, ok)
	}
	if _, ok := s.Match(tok("o")); !ok {
		t.Fatal("other token lost")
	}
	idx, err := readIdx(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !idx["peer"].Created.Equal(created) || idx["peer"].FP != Fingerprint(tok("b")) {
		t.Fatalf("entry %+v", idx["peer"])
	}
	if fi, _ := os.Stat(filepath.Join(dir, "peer")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode().Perm())
	}
	noTemps(t, dir)
}

// TestRotateRefusalsChangeNothing runs every refusal and requires the
// directory (names and contents) to be byte-identical afterwards and the error
// to hold no token value. It matters because a refused rotate must never
// leave the client with a half-replaced token.
func TestRotateRefusalsChangeNothing(t *testing.T) {
	setup := func(t *testing.T) string {
		_, dir := fixture(t)
		mustAdd(t, dir, "peer", tok("a"), Grants{Admin: true})
		return dir
	}
	cases := []struct {
		label, name, val string
		prep             func(t *testing.T, dir string)
		is               error
	}{
		{"default", "default", tok("b"), nil, nil},
		{"invalid name", "Bad_Name", tok("b"), nil, nil},
		{"identical", "peer", tok("a"), nil, nil},
		{"short", "peer", "short", nil, nil},
		{"padded", "peer", " " + tok("b"), nil, nil},
		{"line break", "peer", tok("b") + "\n", nil, nil},
		{"no file", "ghost", tok("b"), nil, ErrNotFound},
		{"entry only", "ghost", tok("b"), func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, IndexName), []byte("version = 1\n"+indexFor("ghost", tok("g"), true, true)), 0o600); err != nil {
				t.Fatal(err)
			}
		}, ErrNotFound},
		{"malformed index", "peer", tok("b"), func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, IndexName), []byte("[[token\nbroken"), 0o600); err != nil {
				t.Fatal(err)
			}
		}, ErrIndexMalformed},
		{"loose file", "peer", tok("b"), func(t *testing.T, dir string) {
			if err := os.Chmod(filepath.Join(dir, "peer"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, nil},
		{"symlink file", "peer", tok("b"), func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, "peer")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(dir, IndexName), filepath.Join(dir, "peer")); err != nil {
				t.Fatal(err)
			}
		}, nil},
	}
	for _, c := range cases {
		t.Run(c.label, func(t *testing.T) {
			dir := setup(t)
			if c.prep != nil {
				c.prep(t, dir)
			}
			before := snapshot(t, dir)
			for _, run := range []func() error{
				func() error { _, err := Rotate(dir, c.name, c.val, wnow); return err },
				func() error {
					if c.label == "identical" || c.label == "short" || c.label == "padded" || c.label == "line break" {
						return errors.New("value-dependent: not checked by CheckRotate")
					}
					_, err := CheckRotate(dir, c.name)
					return err
				},
			} {
				err := run()
				if err == nil {
					t.Fatal("want a refusal")
				}
				if c.is != nil && !errors.Is(err, c.is) {
					t.Fatalf("error %v, want %v", err, c.is)
				}
				for _, v := range []string{tok("a"), tok("b")} {
					if strings.Contains(err.Error(), v) {
						t.Fatalf("error holds a token value: %v", err)
					}
				}
				if after := snapshot(t, dir); !reflect.DeepEqual(before, after) {
					t.Fatalf("directory changed: %v -> %v", before, after)
				}
			}
		})
	}
}

// TestRotateEntryOnlyNamesRevoke checks the error for an index entry with no
// file points at revoke, since that state is a half-finished revoke.
func TestRotateEntryOnlyNamesRevoke(t *testing.T) {
	_, dir := fixture(t)
	if err := os.WriteFile(filepath.Join(dir, IndexName), []byte("version = 1\n"+indexFor("ghost", tok("g"), true, true)), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Rotate(dir, "ghost", tok("b"), wnow)
	if err == nil || !strings.Contains(err.Error(), "revoke") {
		t.Fatalf("error %v", err)
	}
}

// TestRotateMissingDirectory checks a missing directory wraps ErrNotFound for
// both Rotate and CheckRotate and that neither creates it.
func TestRotateMissingDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nope")
	if _, err := Rotate(dir, "peer", tok("b"), wnow); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Rotate: %v", err)
	}
	if _, err := CheckRotate(dir, "peer"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("CheckRotate: %v", err)
	}
	if _, err := os.Lstat(dir); err == nil {
		t.Fatal("directory was created")
	}
}

// TestRotateWithoutEntryStaysEntryless checks a token file with no index
// entry keeps working with no grants and no entry is invented, because a
// rotate must never widen what a token may do.
func TestRotateWithoutEntryStaysEntryless(t *testing.T) {
	defFile, dir := fixture(t)
	writeFile(t, filepath.Join(dir, "peer"), tok("a")+"\n", 0o600)
	res, err := Rotate(dir, "peer", tok("b"), wnow)
	if err != nil {
		t.Fatal(err)
	}
	if res.HadEntry || res.GrantsKept || res.Grants != (Grants{}) || res.Fingerprint != Fingerprint(tok("b")) {
		t.Fatalf("result %+v", res)
	}
	if has, _ := HasEntry(dir, "peer"); has {
		t.Fatal("an entry was invented")
	}
	if _, err := os.Lstat(filepath.Join(dir, IndexName)); err == nil {
		t.Fatal("an index was created")
	}
	s, _ := LoadStore(defFile, dir)
	if e, ok := s.Match(tok("b")); !ok || e.HeaderMode || e.Admin {
		t.Fatalf("new value %+v %v", e, ok)
	}
}

// TestRotateDriftedFingerprintStaysRestrictive checks an entry whose fp did
// not match the file (grants were not applying) is rewritten with no grants
// and GrantsKept=false, never re-granted by a rotate.
func TestRotateDriftedFingerprintStaysRestrictive(t *testing.T) {
	defFile, dir := fixture(t)
	writeFile(t, filepath.Join(dir, "peer"), tok("a")+"\n", 0o600)
	writeFile(t, filepath.Join(dir, IndexName), "version = 1\n"+indexFor("peer", tok("z"), true, true), 0o600)
	res, err := Rotate(dir, "peer", tok("b"), wnow)
	if err != nil {
		t.Fatal(err)
	}
	if !res.HadEntry || res.GrantsKept || res.Grants != (Grants{}) {
		t.Fatalf("result %+v", res)
	}
	idx, _ := readIdx(dir)
	if e := idx["peer"]; e.HeaderMode || e.Admin || e.FP != Fingerprint(tok("b")) {
		t.Fatalf("entry %+v", e)
	}
	s, _ := LoadStore(defFile, dir)
	if e, ok := s.Match(tok("b")); !ok || e.HeaderMode || e.Admin {
		t.Fatalf("new value %+v %v", e, ok)
	}
}

// TestCheckRotateReportsWithoutWriting checks the dry run returns the old
// fingerprint and grants it would keep, leaves Fingerprint empty and writes
// nothing (not even the lock file).
func TestCheckRotateReportsWithoutWriting(t *testing.T) {
	_, dir := fixture(t)
	mustAdd(t, dir, "peer", tok("a"), Grants{HeaderMode: true})
	os.Remove(filepath.Join(dir, ".lock"))
	before := snapshot(t, dir)
	res, err := CheckRotate(dir, "peer")
	if err != nil {
		t.Fatal(err)
	}
	want := RotateResult{OldFingerprint: Fingerprint(tok("a")), HadEntry: true, GrantsKept: true, Grants: Grants{HeaderMode: true}}
	if res != want {
		t.Fatalf("result %+v want %+v", res, want)
	}
	if after := snapshot(t, dir); !reflect.DeepEqual(before, after) {
		t.Fatal("directory changed")
	}
	if _, err := os.Lstat(filepath.Join(dir, ".lock")); err == nil {
		t.Fatal("CheckRotate created the lock file")
	}
}

// TestRotateInterruptedAfterFileFailsClosed stops a rotate after the token
// file landed. The new value must be valid but restrictive (fp mismatch), the
// old one invalid, and a second Rotate must complete with GrantsKept=false
// (documented: the grants are dropped, never guessed).
func TestRotateInterruptedAfterFileFailsClosed(t *testing.T) {
	stop := errors.New("interrupted")
	defFile, dir := fixture(t)
	mustAdd(t, dir, "peer", tok("a"), Grants{HeaderMode: true, Admin: true})
	if _, err := rotate(dir, "peer", tok("b"), wnow, writeHooks{afterFirst: func() error { return stop }}); !errors.Is(err, stop) {
		t.Fatalf("rotate: %v", err)
	}
	s, _ := LoadStore(defFile, dir)
	if _, ok := s.Match(tok("a")); ok {
		t.Fatal("old value still valid")
	}
	if e, ok := s.Match(tok("b")); !ok || e.HeaderMode || e.Admin {
		t.Fatalf("new value %+v %v, want valid and restrictive", e, ok)
	}
	res, err := Rotate(dir, "peer", tok("c"), wnow)
	if err != nil {
		t.Fatal(err)
	}
	if !res.HadEntry || res.GrantsKept || res.Grants != (Grants{}) {
		t.Fatalf("second rotate %+v", res)
	}
	s, _ = LoadStore(defFile, dir)
	if e, ok := s.Match(tok("c")); !ok || e.HeaderMode || e.Admin {
		t.Fatalf("after repair %+v %v", e, ok)
	}
	if _, ok := s.Match(tok("b")); ok {
		t.Fatal("interim value still valid")
	}
	if len(s.Notes()) != 0 {
		t.Fatalf("notes %v", s.Notes())
	}
}

// TestReloaderSeesRotate checks a running Reloader picks up a Rotate within one
// tick: the old value is refused and the new one accepted with its grant.
func TestReloaderSeesRotate(t *testing.T) {
	defFile, dir := fixture(t)
	mustAdd(t, dir, "peer", tok("p"), Grants{HeaderMode: true})
	r, clk, _ := newReloader(t, defFile, dir)
	if _, err := Rotate(dir, "peer", tok("q"), wnow); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Second)
	if _, ok := r.Current().Match(tok("p")); ok {
		t.Fatal("old value still accepted")
	}
	if e, ok := r.Current().Match(tok("q")); !ok || !e.HeaderMode || e.Admin {
		t.Fatalf("new value %+v %v", e, ok)
	}
}

// TestRotateConcurrentWithAdd runs Rotate and Add of different names at once
// (-race) and requires a consistent end state: every token valid with its
// grants and no temp files. The directory lock is what makes the index's
// read-modify-write safe.
func TestRotateConcurrentWithAdd(t *testing.T) {
	defFile, dir := fixture(t)
	const n = 8
	for i := 0; i < n; i++ {
		mustAdd(t, dir, fmt.Sprintf("r%02d", i), strings.Repeat(string(rune('k'+i)), 40), Grants{Admin: true})
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2*n)
	for i := 0; i < n; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			_, err := Rotate(dir, fmt.Sprintf("r%02d", i), strings.Repeat(string(rune('A'+i)), 40), wnow)
			errs <- err
		}(i)
		go func(i int) {
			defer wg.Done()
			_, err := Add(dir, fmt.Sprintf("n%02d", i), strings.Repeat(string(rune('0'+i)), 40), Grants{HeaderMode: true}, wnow)
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	s, err := LoadStore(defFile, dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		if e, ok := s.Match(strings.Repeat(string(rune('A'+i)), 40)); !ok || !e.Admin || e.HeaderMode {
			t.Errorf("r%02d: %+v %v", i, e, ok)
		}
		if _, ok := s.Match(strings.Repeat(string(rune('k'+i)), 40)); ok {
			t.Errorf("r%02d old value valid", i)
		}
		if e, ok := s.Match(strings.Repeat(string(rune('0'+i)), 40)); !ok || !e.HeaderMode || e.Admin {
			t.Errorf("n%02d: %+v %v", i, e, ok)
		}
	}
	if len(s.Notes()) != 0 {
		t.Fatalf("notes %v", s.Notes())
	}
	noTemps(t, dir)
}
