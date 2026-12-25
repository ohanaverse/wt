package tokenfile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func demoted() string { return "[default]\nheader_mode = false\nadmin = false\n" }

func loadDefault(t *testing.T, defFile, dir string) (Entry, EntryStatus, *Store) {
	t.Helper()
	s, err := LoadStore(defFile, dir)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := s.Match(tok("d"))
	if !ok {
		t.Fatal("default does not match")
	}
	return e, status(t, s, DefaultName), s
}

// TestDefaultGrantsAbsentIsAll checks an index with no [default] table (and
// no index at all) leaves default with both grants, so today's files behave
// as before.
func TestDefaultGrantsAbsentIsAll(t *testing.T) {
	defFile, dir := fixture(t)
	if e, _, _ := loadDefault(t, defFile, dir); !e.HeaderMode || !e.Admin {
		t.Fatalf("no index: %+v", e)
	}
	writeIndex(t, dir, "")
	if e, st, _ := loadDefault(t, defFile, dir); !e.HeaderMode || !e.Admin || !st.HeaderMode || !st.Admin {
		t.Fatalf("no table: %+v %+v", e, st)
	}
}

// TestDefaultGrantsDemoted checks [default] with both keys false removes both
// grants from the default entry and its status row, which is the point of
// demoting the default token.
func TestDefaultGrantsDemoted(t *testing.T) {
	defFile, dir := fixture(t)
	writeIndex(t, dir, demoted())
	e, st, s := loadDefault(t, defFile, dir)
	if e.HeaderMode || e.Admin || st.HeaderMode || st.Admin {
		t.Fatalf("not demoted: %+v %+v", e, st)
	}
	if s.Degraded() != "" {
		t.Fatalf("degraded: %s", s.Degraded())
	}
}

// TestDefaultGrantsPartial checks an absent key stays true, so a table that
// names only header_mode demotes only that.
func TestDefaultGrantsPartial(t *testing.T) {
	defFile, dir := fixture(t)
	writeIndex(t, dir, "[default]\nheader_mode = false\n")
	if e, _, _ := loadDefault(t, defFile, dir); e.HeaderMode || !e.Admin {
		t.Fatalf("%+v", e)
	}
}

// TestDefaultGrantsBadKeyIsMalformed checks an unknown key or a non-bool
// value inside [default] makes the index malformed, with named grants
// restrictive, because a typo must not silently leave default admin.
func TestDefaultGrantsBadKeyIsMalformed(t *testing.T) {
	for name, tbl := range map[string]string{
		"unknown key": "[default]\nadmim = false\n",
		"non-bool":    "[default]\nadmin = \"no\"\n",
		"typo table":  "[defualt]\nadmin = false\n",
	} {
		defFile, dir := fixture(t)
		writeFile(t, filepath.Join(dir, "a"), tok("a"), 0o600)
		writeIndex(t, dir, tbl+indexFor("a", tok("a"), true, true))
		s, err := LoadStore(defFile, dir)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(s.Degraded(), IndexName) {
			t.Errorf("%s: Degraded() = %q", name, s.Degraded())
		}
		if e, _ := s.Match(tok("a")); e.HeaderMode || e.Admin {
			t.Errorf("%s: named not restrictive: %+v", name, e)
		}
	}
}

// TestMalformedIndexWithHostRestrictsDefault checks that with a valid host
// file a malformed index also strips default (a demotion may be unreadable)
// while host keeps both grants.
func TestMalformedIndexWithHostRestrictsDefault(t *testing.T) {
	defFile, dir := fixture(t)
	writeFile(t, filepath.Join(dir, HostName), tok("h")+"\n", 0o600)
	writeFile(t, filepath.Join(dir, IndexName), "version = 1\n[[token\n", 0o600)
	e, st, _ := loadDefault(t, defFile, dir)
	if e.HeaderMode || e.Admin || st.HeaderMode || st.Admin {
		t.Fatalf("default not restricted: %+v %+v", e, st)
	}
	s, _ := LoadStore(defFile, dir)
	if h, _ := s.Match(tok("h")); !h.HeaderMode || !h.Admin {
		t.Fatalf("host lost grants: %+v", h)
	}
}

// TestMalformedIndexWithoutHostKeepsDefault checks a single-token install
// keeps an admin default when the index is malformed, so it cannot lock
// itself out.
func TestMalformedIndexWithoutHostKeepsDefault(t *testing.T) {
	defFile, dir := fixture(t)
	writeFile(t, filepath.Join(dir, IndexName), "version = 1\n[[token\n", 0o600)
	if e, st, _ := loadDefault(t, defFile, dir); !e.Admin || !e.HeaderMode || !st.Admin {
		t.Fatalf("%+v %+v", e, st)
	}
}

// TestDefaultDemotionLapsesOnDirectoryProblem pins the anti-lockout ruling:
// when the directory is untrusted the fallback does not load host, so default
// keeps full grants even with a demotion recorded.
func TestDefaultDemotionLapsesOnDirectoryProblem(t *testing.T) {
	defFile, dir := fixture(t)
	writeFile(t, filepath.Join(dir, HostName), tok("h")+"\n", 0o600)
	writeIndex(t, dir, demoted())
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	s, err := LoadStore(defFile, dir)
	if err == nil {
		t.Fatal("expected a directory error")
	}
	if e, ok := s.Match(tok("d")); !ok || !e.Admin || !e.HeaderMode {
		t.Fatalf("default lost grants in the fallback: %+v", e)
	}
}

// TestWriterKeepsDefaultTable checks Add, Rotate and Revoke each rewrite the
// index without dropping [default], since losing it would silently re-grant.
func TestWriterKeepsDefaultTable(t *testing.T) {
	_, dir := fixture(t)
	if err := WriteDefaultGrants(dir, &Grants{}); err != nil {
		t.Fatal(err)
	}
	check := func(step string) {
		t.Helper()
		g, ok, err := ReadDefaultGrants(dir)
		if err != nil || !ok || g.HeaderMode || g.Admin {
			t.Fatalf("%s: %+v ok=%v err=%v", step, g, ok, err)
		}
	}
	now := time.Now()
	if _, err := Add(dir, "a", tok("a"), Grants{HeaderMode: true, Admin: true}, now); err != nil {
		t.Fatal(err)
	}
	check("add")
	if _, err := Rotate(dir, "a", tok("b"), now); err != nil {
		t.Fatal(err)
	}
	check("rotate")
	if _, err := Revoke(dir, "a"); err != nil {
		t.Fatal(err)
	}
	check("revoke")
}

// TestWriteDefaultGrantsRoundTrip checks write, read, and removal with nil,
// including creating the directory and index and keeping token entries.
func TestWriteDefaultGrantsRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tokens")
	if g, ok, err := ReadDefaultGrants(dir); err != nil || ok || !g.Admin || !g.HeaderMode {
		t.Fatalf("absent: %+v %v %v", g, ok, err)
	}
	want := Grants{HeaderMode: true, Admin: false}
	if err := WriteDefaultGrants(dir, &want); err != nil {
		t.Fatal(err)
	}
	if g, ok, err := ReadDefaultGrants(dir); err != nil || !ok || g != want {
		t.Fatalf("read %+v %v %v", g, ok, err)
	}
	if _, err := Add(dir, "a", tok("a"), Grants{HeaderMode: true}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := WriteDefaultGrants(dir, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := ReadDefaultGrants(dir); err != nil || ok {
		t.Fatalf("after nil: %v %v", ok, err)
	}
	if has, err := HasEntry(dir, "a"); err != nil || !has {
		t.Fatalf("token entry lost: %v %v", has, err)
	}
}

// TestWriterRefusesWhenIndexUnreadableAtRewrite makes index.toml unreadable
// (group-readable, which the reader refuses) between each writer's own read
// and its rewrite. Add, Revoke and Rotate must each fail and leave the file,
// and so its [default] table, as it was: a rewrite that went on without the
// table would silently give a demoted default its grants back.
func TestWriterRefusesWhenIndexUnreadableAtRewrite(t *testing.T) {
	now := time.Now()
	for _, op := range []string{"add", "revoke", "rotate"} {
		t.Run(op, func(t *testing.T) {
			_, dir := fixture(t)
			if _, err := Add(dir, "peer", tok("p"), Grants{}, now); err != nil {
				t.Fatal(err)
			}
			if err := WriteDefaultGrants(dir, &Grants{}); err != nil {
				t.Fatal(err)
			}
			idxPath := filepath.Join(dir, IndexName)
			before, err := os.ReadFile(idxPath)
			if err != nil {
				t.Fatal(err)
			}
			hk := writeHooks{beforeIndex: func() {
				if err := os.Chmod(idxPath, 0o644); err != nil {
					t.Fatal(err)
				}
			}}
			switch op {
			case "add":
				_, err = add(dir, "other", tok("o"), Grants{}, now, hk)
			case "revoke":
				_, err = revoke(dir, "peer", hk)
			case "rotate":
				_, err = rotate(dir, "peer", tok("r"), now, hk)
			}
			if err == nil {
				t.Fatalf("%s went on with an index it could not re-read", op)
			}
			if strings.Contains(err.Error(), tok("o")) || strings.Contains(err.Error(), tok("r")) || strings.Contains(err.Error(), tok("p")) {
				t.Fatalf("error holds a token value")
			}
			after, rerr := os.ReadFile(idxPath)
			if rerr != nil {
				t.Fatal(rerr)
			}
			if string(after) != string(before) {
				t.Fatalf("%s rewrote the index:\n%s\nwant\n%s", op, after, before)
			}
			if err := os.Chmod(idxPath, 0o600); err != nil {
				t.Fatal(err)
			}
			if g, ok, err := ReadDefaultGrants(dir); err != nil || !ok || g.HeaderMode || g.Admin {
				t.Fatalf("default after %s: %+v ok=%v err=%v", op, g, ok, err)
			}
		})
	}
}
