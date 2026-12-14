package tokenfile

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestHostPathPrefersHostFile checks a 0600 host file in the directory wins
// over the default file, because the host token is the one the host uses.
func TestHostPathPrefersHostFile(t *testing.T) {
	def, dir := fixture(t)
	writeFile(t, filepath.Join(dir, HostName), tok("h")+"\n", 0o600)
	if got, want := HostPath(def, dir), filepath.Join(dir, HostName); got != want {
		t.Fatalf("HostPath = %q, want %q", got, want)
	}
}

// TestHostPathFallsBackWhenAbsent checks the default file is returned when
// there is no host file or no directory, so an older setup keeps working.
func TestHostPathFallsBackWhenAbsent(t *testing.T) {
	def, dir := fixture(t)
	if got := HostPath(def, dir); got != def {
		t.Fatalf("empty dir: HostPath = %q, want %q", got, def)
	}
	if got := HostPath(def, ""); got != def {
		t.Fatalf("no dir: HostPath = %q, want %q", got, def)
	}
}

// TestHostPathReturnsBrokenHostFile checks a host path that exists in any
// broken form (symlink, directory, loose mode) is still returned and fails
// Load, so a damaged host token is reported and never replaced by the default.
func TestHostPathReturnsBrokenHostFile(t *testing.T) {
	for name, mk := range map[string]func(t *testing.T, p string){
		"symlink": func(t *testing.T, p string) {
			// dangling: Load follows a symlink to a good file, as it does for the default
			target := filepath.Join(filepath.Dir(p), "missing")
			if err := os.Symlink(target, p); err != nil {
				t.Fatal(err)
			}
		},
		"directory": func(t *testing.T, p string) {
			if err := os.Mkdir(p, 0o700); err != nil {
				t.Fatal(err)
			}
		},
		"mode 0644": func(t *testing.T, p string) { writeFile(t, p, tok("h")+"\n", 0o644) },
	} {
		t.Run(name, func(t *testing.T) {
			def, dir := fixture(t)
			p := filepath.Join(dir, HostName)
			mk(t, p)
			if got := HostPath(def, dir); got != p {
				t.Fatalf("HostPath = %q, want %q", got, p)
			}
			if _, err := Load(p); err == nil {
				t.Fatal("Load of a broken host file succeeded")
			}
		})
	}
}

// TestStorePinsHostGrants checks the host token has header mode and admin
// whatever the index says, and under a malformed index, while another named
// token stays restrictive, because the host's grants come from the file alone.
func TestStorePinsHostGrants(t *testing.T) {
	check := func(t *testing.T, s *Store, wantPeerRestrictive bool) {
		t.Helper()
		e, ok := s.Match(tok("h"))
		if !ok || e.Name != HostName || !e.HeaderMode || !e.Admin {
			t.Fatalf("host entry = %v ok=%v, want pinned grants", e, ok)
		}
		if st := status(t, s, HostName); !st.HeaderMode || !st.Admin {
			t.Fatalf("host status = %+v, want both grants", st)
		}
		if wantPeerRestrictive {
			p, ok := s.Match(tok("p"))
			if !ok || p.HeaderMode || p.Admin {
				t.Fatalf("peer = %v ok=%v, want restrictive", p, ok)
			}
		}
	}
	t.Run("index row with false grants", func(t *testing.T) {
		def, dir := fixture(t)
		writeFile(t, filepath.Join(dir, HostName), tok("h")+"\n", 0o600)
		writeIndex(t, dir, indexFor(HostName, tok("h"), false, false))
		s, err := LoadStore(def, dir)
		if err != nil {
			t.Fatal(err)
		}
		check(t, s, false)
		for _, n := range s.Notes() {
			if n != "" && containsHost(n) {
				t.Fatalf("unexpected note about host: %q", n)
			}
		}
	})
	t.Run("malformed index", func(t *testing.T) {
		def, dir := fixture(t)
		writeFile(t, filepath.Join(dir, HostName), tok("h")+"\n", 0o600)
		writeFile(t, filepath.Join(dir, "peer"), tok("p")+"\n", 0o600)
		writeFile(t, filepath.Join(dir, IndexName), "this is not toml [[[\n", 0o600)
		s, err := LoadStore(def, dir)
		if err != nil {
			t.Fatal(err)
		}
		if s.Degraded() == "" {
			t.Fatal("store not degraded under a malformed index")
		}
		check(t, s, true)
	})
	t.Run("restricted copy", func(t *testing.T) {
		def, dir := fixture(t)
		writeFile(t, filepath.Join(dir, HostName), tok("h")+"\n", 0o600)
		s, err := LoadStore(def, dir)
		if err != nil {
			t.Fatal(err)
		}
		check(t, s.restricted("x"), false)
	})
}

func containsHost(n string) bool {
	for i := 0; i+len(HostName) <= len(n); i++ {
		if n[i:i+len(HostName)] == HostName {
			return true
		}
	}
	return false
}

// TestAddForcesHostGrants checks Add writes the host token with both grants
// even when the caller asks for none, as defence in depth for the pin.
func TestAddForcesHostGrants(t *testing.T) {
	_, dir := fixture(t)
	if _, err := Add(dir, HostName, tok("h"), Grants{}, time.Now()); err != nil {
		t.Fatal(err)
	}
	idx, err := readIndex(filepath.Join(dir, IndexName))
	if err != nil {
		t.Fatal(err)
	}
	if e := idx[HostName]; !e.HeaderMode || !e.Admin {
		t.Fatalf("index row = %+v, want both grants", e)
	}
}

// TestHostPathFSUsesTheGivenLstat checks that HostPathFS asks only the Lstat
// it is given (a caller's FS seam, so a fake disk decides) and applies
// HostPath's rule: <dir>/host when the seam says it exists, else the default,
// and the default for an empty dir without asking at all.
func TestHostPathFSUsesTheGivenLstat(t *testing.T) {
	var asked []string
	present := func(p string) (fs.FileInfo, error) { asked = append(asked, p); return nil, nil }
	absent := func(p string) (fs.FileInfo, error) { asked = append(asked, p); return nil, fs.ErrNotExist }
	if got := HostPathFS("/def", "/dir", present); got != filepath.Join("/dir", HostName) {
		t.Fatalf("present: got %q, want /dir/host", got)
	}
	if got := HostPathFS("/def", "/dir", absent); got != "/def" {
		t.Fatalf("absent: got %q, want /def", got)
	}
	n := len(asked)
	if got := HostPathFS("/def", "", present); got != "/def" || len(asked) != n {
		t.Fatalf("empty dir: got %q after %d asks, want /def and no ask", got, len(asked)-n)
	}
}
