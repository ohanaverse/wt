package tokenfile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestLocalSuffixMakesATokenLocalOnly checks the file name alone restricts a
// token, under its name without the suffix, and that the index can grant it
// admin but never the header mode. It matters because later enforcement reads
// only Entry.LocalOnly.
func TestLocalSuffixMakesATokenLocalOnly(t *testing.T) {
	defFile, dir := fixture(t)
	writeFile(t, filepath.Join(dir, "laptop"+LocalSuffix), tok("l")+"\n", 0o600)
	writeIndex(t, dir, indexFor("laptop", tok("l"), true, true))
	s, err := LoadStore(defFile, dir)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := s.Match(tok("l"))
	if !ok || e.Name != "laptop" || !e.LocalOnly || e.HeaderMode || !e.Admin {
		t.Fatalf("entry %+v ok=%v, want local-only laptop with admin and no header mode", e, ok)
	}
	st := status(t, s, "laptop")
	if !st.Valid || !st.LocalOnly || st.HeaderMode || !st.Admin {
		t.Fatalf("status %+v", st)
	}
	if d, _ := s.Match(tok("d")); d.LocalOnly {
		t.Fatalf("default restricted: %+v", d)
	}
	if len(s.Notes()) != 0 {
		t.Fatalf("notes: %v", s.Notes())
	}
	if !strings.Contains(e.String(), "local=true") {
		t.Errorf("String() = %s", e)
	}
}

// TestDamagedIndexKeepsLocalOnly checks no degraded state lifts the
// restriction: a malformed index, the directory grace period, and past it,
// where a default held by a .local copy must stay restricted.
func TestDamagedIndexKeepsLocalOnly(t *testing.T) {
	t.Run("malformed index", func(t *testing.T) {
		defFile, dir := fixture(t)
		writeFile(t, filepath.Join(dir, "laptop"+LocalSuffix), tok("l")+"\n", 0o600)
		writeFile(t, filepath.Join(dir, IndexName), "not toml [", 0o600)
		s, err := LoadStore(defFile, dir)
		if err != nil {
			t.Fatal(err)
		}
		e, ok := s.Match(tok("l"))
		if !ok || !e.LocalOnly || e.HeaderMode || e.Admin || !status(t, s, "laptop").LocalOnly {
			t.Fatalf("entry %+v ok=%v", e, ok)
		}
	})
	breakDir := func(t *testing.T, dir string) {
		t.Helper()
		if err := os.Rename(dir, dir+".moved"); err != nil {
			t.Fatal(err)
		}
		writeFile(t, dir, "x", 0o600)
	}
	t.Run("grace", func(t *testing.T) {
		defFile, dir := fixture(t)
		writeFile(t, filepath.Join(dir, "laptop"+LocalSuffix), tok("l")+"\n", 0o600)
		r, clk, _ := newReloader(t, defFile, dir)
		breakDir(t, dir)
		clk.Advance(time.Second)
		s := r.Current()
		e, ok := s.Match(tok("l"))
		if s.Degraded() == "" || !ok || !e.LocalOnly || e.HeaderMode || !status(t, s, "laptop").LocalOnly {
			t.Fatalf("grace %q: %+v ok=%v", s.Degraded(), e, ok)
		}
	})
	t.Run("restricted default past the grace", func(t *testing.T) {
		defFile, dir := fixture(t)
		writeFile(t, filepath.Join(dir, "laptop"+LocalSuffix), tok("d")+"\n", 0o600)
		r, clk, _ := newReloader(t, defFile, dir)
		breakDir(t, dir)
		for _, d := range []time.Duration{time.Second, DefaultDirErrGrace + time.Second, time.Second} {
			clk.Advance(d)
			s := r.Current()
			e, ok := s.Match(tok("d"))
			if !ok || !e.LocalOnly || e.HeaderMode {
				t.Fatalf("after %v (%q): %+v ok=%v", d, s.Degraded(), e, ok)
			}
			if st := status(t, s, DefaultName); !st.LocalOnly || st.HeaderMode {
				t.Fatalf("after %v: status %+v", d, st)
			}
		}
	})
}

// TestBothFormsRejected checks a name with a plain and a .local file is no
// token at all: picking either one could authenticate a restricted value as
// unrestricted.
func TestBothFormsRejected(t *testing.T) {
	defFile, dir := fixture(t)
	writeFile(t, filepath.Join(dir, "laptop"), tok("p")+"\n", 0o600)
	writeFile(t, filepath.Join(dir, "laptop"+LocalSuffix), tok("l")+"\n", 0o600)
	writeIndex(t, dir, indexFor("laptop", tok("p"), true, true))
	s, err := LoadStore(defFile, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{tok("p"), tok("l")} {
		if e, ok := s.Match(v); ok {
			t.Fatalf("authenticated as %+v", e)
		}
	}
	var n int
	for _, st := range s.Statuses() {
		if st.Name == "laptop" {
			n++
			if st.Valid || st.HeaderMode || st.Admin || st.Reason == "" {
				t.Fatalf("status %+v", st)
			}
		}
	}
	if n != 1 || len(s.Entries()) != 1 {
		t.Fatalf("%d laptop statuses, entries %v", n, s.Entries())
	}
}

// TestSameValueNeverUnrestricted checks a value that any .local file holds
// never authenticates as unrestricted, whoever else holds it. It matters
// because the ordinary duplicate rule (first name wins) would hand a
// restricted token the other holder's grants.
func TestSameValueNeverUnrestricted(t *testing.T) {
	load := func(t *testing.T, defFile, dir string) *Store {
		t.Helper()
		s, err := LoadStore(defFile, dir)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	t.Run("named", func(t *testing.T) {
		defFile, dir := fixture(t)
		writeFile(t, filepath.Join(dir, "aaa"), tok("s")+"\n", 0o600)
		writeFile(t, filepath.Join(dir, "zed"+LocalSuffix), tok("s")+"\n", 0o600)
		s := load(t, defFile, dir)
		if e, ok := s.Match(tok("s")); ok {
			t.Fatalf("authenticated as %+v", e)
		}
		if status(t, s, "aaa").Valid || status(t, s, "zed").Valid {
			t.Fatalf("statuses %+v", s.Statuses())
		}
	})
	t.Run("host", func(t *testing.T) {
		defFile, dir := fixture(t)
		writeFile(t, filepath.Join(dir, HostName), tok("s")+"\n", 0o600)
		writeFile(t, filepath.Join(dir, "zed"+LocalSuffix), tok("s")+"\n", 0o600)
		if e, ok := load(t, defFile, dir).Match(tok("s")); ok {
			t.Fatalf("authenticated as %+v", e)
		}
	})
	t.Run("two restricted", func(t *testing.T) {
		defFile, dir := fixture(t)
		writeFile(t, filepath.Join(dir, "aaa"+LocalSuffix), tok("s")+"\n", 0o600)
		writeFile(t, filepath.Join(dir, "zed"+LocalSuffix), tok("s")+"\n", 0o600)
		if e, ok := load(t, defFile, dir).Match(tok("s")); !ok || e.Name != "aaa" || !e.LocalOnly {
			t.Fatalf("%+v ok=%v", e, ok)
		}
	})
	// Every way a .local file can hold default's value, rejected names
	// included, restricts default.
	for name, files := range map[string][]string{
		"default copy":     {"laptop.local"},
		"both forms":       {"laptop", "laptop.local"},
		"reserved default": {"default.local"},
		"reserved host":    {"host.local"},
		"invalid name":     {"Lap_top.local"},
	} {
		t.Run(name, func(t *testing.T) {
			defFile, dir := fixture(t)
			for _, f := range files {
				v := tok("d")
				if !strings.HasSuffix(f, LocalSuffix) {
					v = tok("p")
				}
				writeFile(t, filepath.Join(dir, f), v+"\n", 0o600)
			}
			s := load(t, defFile, dir)
			e, ok := s.Match(tok("d"))
			if !ok || e.Name != DefaultName || !e.LocalOnly || e.HeaderMode || !e.Admin {
				t.Fatalf("default %+v ok=%v, want local-only, no header mode, admin kept", e, ok)
			}
			if st := status(t, s, DefaultName); !st.LocalOnly || st.HeaderMode {
				t.Fatalf("status %+v", st)
			}
			if len(s.Entries()) != 1 {
				t.Fatalf("entries %v", s.Entries())
			}
			notes := strings.Join(s.Notes(), "\n")
			if !strings.Contains(notes, "wt-model token rotate") || !strings.Contains(notes, "remove") || strings.Contains(notes, tok("d")) {
				t.Fatalf("notes %q", notes)
			}
		})
	}
}

// TestReservedNamesWithSuffixRejected checks host.local and default.local are
// no tokens: host's grants are pinned by name, so a host.local would be an
// all-grant restricted token. The real host file stays valid.
func TestReservedNamesWithSuffixRejected(t *testing.T) {
	defFile, dir := fixture(t)
	writeFile(t, filepath.Join(dir, HostName), tok("h")+"\n", 0o600)
	writeFile(t, filepath.Join(dir, HostName+LocalSuffix), tok("x")+"\n", 0o600)
	writeFile(t, filepath.Join(dir, DefaultName+LocalSuffix), tok("y")+"\n", 0o600)
	s, err := LoadStore(defFile, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{tok("x"), tok("y")} {
		if e, ok := s.Match(v); ok {
			t.Fatalf("authenticated as %+v", e)
		}
	}
	for _, n := range []string{"host.local", "default.local"} {
		if st := status(t, s, n); st.Valid || st.HeaderMode || st.Admin || !strings.Contains(st.Reason, "local-only") {
			t.Fatalf("status %+v", st)
		}
	}
	if e, ok := s.Match(tok("h")); !ok || e.Name != HostName || e.LocalOnly || !e.Admin || !e.HeaderMode {
		t.Fatalf("host %+v ok=%v", e, ok)
	}
}

// TestWriterKeepsTheSuffix checks every write keeps a token's restriction:
// a rotate that wrote the plain name would create an unrestricted twin, and a
// revoke that left one form would leave a token.
func TestWriterKeepsTheSuffix(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	exists := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	local := Grants{LocalOnly: true, Admin: true}

	_, dir := fixture(t)
	plain, suffixed := filepath.Join(dir, "laptop"), filepath.Join(dir, "laptop"+LocalSuffix)
	if _, _, err := NamedPath(dir, "laptop"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("NamedPath of nothing: %v", err)
	}
	res, err := Add(dir, "laptop", tok("a"), local, now)
	if err != nil || res.TokenPath != suffixed || !exists(suffixed) || exists(plain) {
		t.Fatalf("add: %+v %v", res, err)
	}
	if p, lo, err := NamedPath(dir, "laptop"); err != nil || p != suffixed || !lo {
		t.Fatalf("NamedPath: %q %t %v", p, lo, err)
	}
	if v, err := ReadNamed(dir, "laptop"); err != nil || v != tok("a") {
		t.Fatalf("ReadNamed: %v", err)
	}
	for _, g := range []Grants{{}, local} {
		if _, err := Add(dir, "laptop", tok("b"), g, now); !errors.Is(err, ErrExists) {
			t.Fatalf("add %+v over .local: %v", g, err)
		}
	}
	if err := CheckAdd(dir, "laptop"); !errors.Is(err, ErrExists) {
		t.Fatalf("CheckAdd over .local: %v", err)
	}
	if _, err := Add(dir, "vm", tok("v"), Grants{}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := Add(dir, "vm", tok("w"), local, now); !errors.Is(err, ErrExists) {
		t.Fatalf("add .local over plain: %v", err)
	}
	if _, err := Add(dir, HostName, tok("h"), Grants{LocalOnly: true}, now); err == nil {
		t.Fatal("local-only host added")
	}
	if _, err := Add(dir, "other", tok("o"), Grants{LocalOnly: true, HeaderMode: true}, now); err == nil {
		t.Fatal("local-only header-mode token added")
	}
	for _, p := range []string{HostName, HostName + LocalSuffix, "other", "other" + LocalSuffix} {
		if exists(filepath.Join(dir, p)) {
			t.Fatalf("a refused add wrote %s", p)
		}
	}

	// With the index entry, then without it: the file name decides.
	want := Grants{LocalOnly: true, Admin: true}
	for i, value := range []string{tok("b"), tok("c")} {
		if i == 1 {
			writeIndex(t, dir, "")
			want = Grants{LocalOnly: true}
		}
		if chk, err := CheckRotate(dir, "laptop"); err != nil || chk.Grants != want {
			t.Fatalf("CheckRotate %d: %+v %v", i, chk, err)
		}
		rot, err := Rotate(dir, "laptop", value, now)
		if err != nil || rot.Grants != want {
			t.Fatalf("Rotate %d: %+v %v", i, rot, err)
		}
		if v, _ := ReadNamed(dir, "laptop"); v != value || exists(plain) || !exists(suffixed) {
			t.Fatalf("rotate %d: plain=%t suffixed=%t", i, exists(plain), exists(suffixed))
		}
	}

	writeFile(t, plain, tok("p")+"\n", 0o600)
	if _, _, err := NamedPath(dir, "laptop"); !errors.Is(err, ErrAmbiguous) {
		t.Fatalf("NamedPath of both: %v", err)
	}
	if _, err := Rotate(dir, "laptop", tok("e"), now); !errors.Is(err, ErrAmbiguous) {
		t.Fatalf("Rotate of both: %v", err)
	}
	rev, err := Revoke(dir, "laptop")
	if err != nil || !rev.FileRemoved || exists(plain) || exists(suffixed) {
		t.Fatalf("revoke of both: %+v %v plain=%t suffixed=%t", rev, err, exists(plain), exists(suffixed))
	}
	if _, err := Revoke(dir, "laptop"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second revoke: %v", err)
	}
}

// TestUnacceptableLocalFileStillRestricts checks a .local file the store would
// never accept as a token still restricts its value. It matters because the
// checks that decide whether a file may grant access must not decide whether
// it may restrict: that fails open.
func TestUnacceptableLocalFileStillRestricts(t *testing.T) {
	defaultIsLocal := func(t *testing.T, defFile, dir, value string) {
		t.Helper()
		s, _ := LoadStore(defFile, dir)
		if s == nil {
			t.Fatal("no store")
		}
		e, ok := s.Match(value)
		if !ok || e.Name != DefaultName || !e.LocalOnly || e.HeaderMode {
			t.Fatalf("default %+v ok=%v, want local-only without header mode", e, ok)
		}
		if st := status(t, s, DefaultName); !st.LocalOnly || st.HeaderMode {
			t.Fatalf("status %+v", st)
		}
		notes := strings.Join(s.Notes(), "\n")
		if !strings.Contains(notes, "wt-model token rotate") || strings.Contains(notes, value) {
			t.Fatalf("notes %q", notes)
		}
	}
	t.Run("loose mode", func(t *testing.T) {
		defFile, dir := fixture(t)
		writeFile(t, filepath.Join(dir, "laptop"+LocalSuffix), tok("d")+"\n", 0o644)
		defaultIsLocal(t, defFile, dir, tok("d"))
	})
	t.Run("symlink to the default file", func(t *testing.T) {
		defFile, dir := fixture(t)
		if err := os.Symlink(defFile, filepath.Join(dir, "laptop"+LocalSuffix)); err != nil {
			t.Fatal(err)
		}
		defaultIsLocal(t, defFile, dir, tok("d"))
	})
	t.Run("short default", func(t *testing.T) {
		defFile, dir := fixture(t)
		writeFile(t, defFile, "qzjxv\n", 0o600)
		writeFile(t, filepath.Join(dir, "laptop"+LocalSuffix), "qzjxv\n", 0o600)
		defaultIsLocal(t, defFile, dir, "qzjxv")
	})
	t.Run("upper-case suffix", func(t *testing.T) {
		defFile, dir := fixture(t)
		writeFile(t, filepath.Join(dir, "laptop.LOCAL"), tok("d")+"\n", 0o600)
		defaultIsLocal(t, defFile, dir, tok("d"))
	})
	t.Run("unsafe directory at load", func(t *testing.T) {
		defFile, dir := fixture(t)
		writeFile(t, filepath.Join(dir, "laptop"+LocalSuffix), tok("d")+"\n", 0o600)
		if err := os.Chmod(dir, 0o775); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadStore(defFile, dir); err == nil {
			t.Fatal("setup: directory accepted")
		}
		defaultIsLocal(t, defFile, dir, tok("d"))
		r, _, _ := newReloader(t, defFile, dir)
		if e, ok := r.Current().Match(tok("d")); !ok || !e.LocalOnly {
			t.Fatalf("reloader: %+v ok=%v", e, ok)
		}
	})
	// A running server must answer as a restarted one would, during the grace
	// and after it, though the .local file appeared with the fault.
	t.Run("directory turns unsafe under a running server", func(t *testing.T) {
		defFile, dir := fixture(t)
		r, clk, _ := newReloader(t, defFile, dir)
		writeFile(t, filepath.Join(dir, "laptop"+LocalSuffix), tok("d")+"\n", 0o600)
		if err := os.Chmod(dir, 0o775); err != nil {
			t.Fatal(err)
		}
		for _, d := range []time.Duration{time.Second, DefaultDirErrGrace + time.Second, time.Second} {
			clk.Advance(d)
			if e, ok := r.Current().Match(tok("d")); !ok || !e.LocalOnly || e.HeaderMode {
				t.Fatalf("after %s: %+v ok=%v, want local-only without header mode", d, e, ok)
			}
		}
	})
	t.Run("loose .local sharing a plain value", func(t *testing.T) {
		defFile, dir := fixture(t)
		writeFile(t, filepath.Join(dir, "aaa"), tok("s")+"\n", 0o600)
		writeFile(t, filepath.Join(dir, "zed"+LocalSuffix), tok("s")+"\n", 0o644)
		s, err := LoadStore(defFile, dir)
		if err != nil {
			t.Fatal(err)
		}
		if e, ok := s.Match(tok("s")); ok {
			t.Fatalf("authenticated as %+v", e)
		}
	})
}

// TestKeptPeerIsRestrictedWhileStoreCannotReload checks that a named token
// kept from the last good read becomes local-only as soon as a .local file
// holds its value, while the directory or the token file cannot be reloaded.
// It matters because the kept set would otherwise go on giving cloud models to
// a value a restarted server restricts.
func TestKeptPeerIsRestrictedWhileStoreCannotReload(t *testing.T) {
	for name, breakIt := range map[string]func(defFile, dir string) error{
		"unsafe directory":      func(_, dir string) error { return os.Chmod(dir, 0o775) },
		"unloadable token file": func(defFile, _ string) error { return os.Chmod(defFile, 0o644) },
	} {
		t.Run(name, func(t *testing.T) {
			defFile, dir := fixture(t)
			writeFile(t, filepath.Join(dir, "ci"), tok("c")+"\n", 0o600)
			r, clk, _ := newReloader(t, defFile, dir)
			if e, ok := r.Current().Match(tok("c")); !ok || e.LocalOnly {
				t.Fatalf("setup: %+v ok=%v", e, ok)
			}
			if err := breakIt(defFile, dir); err != nil {
				t.Fatal(err)
			}
			clk.Advance(time.Second)
			r.Current()
			writeFile(t, filepath.Join(dir, "other"+LocalSuffix), tok("c")+"\n", 0o600)
			clk.Advance(time.Second)
			if e, ok := r.Current().Match(tok("c")); !ok || !e.LocalOnly || e.HeaderMode {
				t.Fatalf("%+v ok=%v, want local-only without header mode", e, ok)
			}
		})
	}
}

// TestHostLocalIsNotAFormOfHost checks the writer agrees with the store that
// host.local is no form of host. Otherwise a stray file makes the working host
// token ambiguous, or a rotate writes a value the server never accepts.
func TestHostLocalIsNotAFormOfHost(t *testing.T) {
	_, dir := fixture(t)
	plain, stray := filepath.Join(dir, HostName), filepath.Join(dir, HostName+LocalSuffix)
	writeFile(t, stray, tok("x")+"\n", 0o600)
	if _, _, err := NamedPath(dir, HostName); !errors.Is(err, ErrNotFound) {
		t.Fatalf("NamedPath with only host.local: %v", err)
	}
	if _, err := Rotate(dir, HostName, tok("n"), time.Now()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Rotate with only host.local: %v", err)
	}
	writeFile(t, plain, tok("h")+"\n", 0o600)
	if p, lo, err := NamedPath(dir, HostName); err != nil || p != plain || lo {
		t.Fatalf("NamedPath with both: %q %t %v", p, lo, err)
	}
	if v, err := ReadNamed(dir, HostName); err != nil || v != tok("h") {
		t.Fatalf("ReadNamed: %v", err)
	}
	if chk, err := CheckRotate(dir, HostName); err != nil || chk.Grants.LocalOnly {
		t.Fatalf("CheckRotate: %+v %v", chk, err)
	}
	if _, err := Revoke(dir, HostName); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{plain, stray} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("revoke left %s: %v", p, err)
		}
	}
}
