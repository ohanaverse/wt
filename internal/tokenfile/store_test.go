package tokenfile

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func tok(c string) string { return strings.Repeat(c, 40) }

// writeFile writes a file with the mode, whatever the umask.
func writeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// fixture makes a default token file and an empty token directory.
func fixture(t *testing.T) (defFile, dir string) {
	t.Helper()
	root := t.TempDir()
	defFile = filepath.Join(root, "token")
	writeFile(t, defFile, tok("d")+"\n", 0o600)
	dir = filepath.Join(root, "tokens")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return defFile, dir
}

func indexFor(name, token string, header, admin bool) string {
	return fmt.Sprintf("[[token]]\nname = %q\nfp = %q\nheader_mode = %v\nadmin = %v\ncreated = 2026-12-12T10:00:00Z\n", name, Fingerprint(token), header, admin)
}

func writeIndex(t *testing.T, dir string, body string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, IndexName), "version = 1\n"+body, 0o600)
}

func status(t *testing.T, s *Store, name string) EntryStatus {
	t.Helper()
	for _, st := range s.Statuses() {
		if st.Name == name {
			return st
		}
	}
	t.Fatalf("no status for %q in %+v", name, s.Statuses())
	return EntryStatus{}
}

// TestValidName pins the name rule, including the reserved "default", because
// a name becomes a file name and a log field.
func TestValidName(t *testing.T) {
	for n, want := range map[string]bool{
		"a": true, "vm-build": true, "a1": true, strings.Repeat("a", 32): true,
		strings.Repeat("a", 33): false, "": false, "1a": false, "-a": false,
		"A": false, "a_b": false, "a.b": false, "default": false, "a/b": false,
	} {
		if got := ValidName(n); got != want {
			t.Errorf("ValidName(%q) = %v, want %v", n, got, want)
		}
	}
}

// TestLoadStoreLegacyOnly checks a single-token install (no directory, or an
// empty one) is the default alone with full grants, as before named tokens.
func TestLoadStoreLegacyOnly(t *testing.T) {
	defFile, dir := fixture(t)
	for _, d := range []string{dir, filepath.Join(dir, "missing"), ""} {
		s, err := LoadStore(defFile, d)
		if err != nil {
			t.Fatal(err)
		}
		es := s.Entries()
		if len(es) != 1 || es[0].Name != "default" || !es[0].HeaderMode || !es[0].Admin || es[0].Token != tok("d") {
			t.Fatalf("dir %q: entries %+v", d, es)
		}
		if s.Degraded() != "" || len(s.Notes()) != 0 {
			t.Fatalf("dir %q degraded: %q %v", d, s.Degraded(), s.Notes())
		}
	}
}

// TestLoadStoreDefaultFailure checks a bad default file is an error, since a
// server without its default token must not start.
func TestLoadStoreDefaultFailure(t *testing.T) {
	defFile, dir := fixture(t)
	if err := os.Chmod(defFile, 0o644); err != nil {
		t.Fatal(err)
	}
	if s, err := LoadStore(defFile, dir); err == nil || s != nil {
		t.Fatalf("want error, got %v %v", s, err)
	}
}

// TestLoadStoreGrants checks a grant applies only with a matching index entry
// and fingerprint, and that everything else is restrictive.
func TestLoadStoreGrants(t *testing.T) {
	defFile, dir := fixture(t)
	writeFile(t, filepath.Join(dir, "granted"), tok("a"), 0o600)
	writeFile(t, filepath.Join(dir, "bare"), tok("b"), 0o600)
	writeFile(t, filepath.Join(dir, "swapped"), tok("c"), 0o600)
	writeIndex(t, dir, indexFor("granted", tok("a"), true, true)+
		indexFor("swapped", tok("x"), true, true)+ // fp of another token
		indexFor("gone", tok("g"), true, true)) // no file
	s, err := LoadStore(defFile, dir)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string][2]bool{"granted": {true, true}, "bare": {false, false}, "swapped": {false, false}} {
		e, ok := s.Match(map[string]string{"granted": tok("a"), "bare": tok("b"), "swapped": tok("c")}[name])
		if !ok || e.Name != name || e.HeaderMode != want[0] || e.Admin != want[1] {
			t.Errorf("%s: %+v ok=%v", name, e, ok)
		}
	}
	notes := strings.Join(s.Notes(), "\n")
	if !strings.Contains(notes, `"gone" has no token file`) || !strings.Contains(notes, `"swapped" does not match`) {
		t.Errorf("notes: %s", notes)
	}
	if strings.Contains(notes, tok("a")) {
		t.Error("notes leak a token")
	}
}

// TestLoadStoreStaleIndexThenNewFile checks a stale entry's grants are not
// inherited by a later file of the same name holding another token.
func TestLoadStoreStaleIndexThenNewFile(t *testing.T) {
	defFile, dir := fixture(t)
	writeIndex(t, dir, indexFor("vm", tok("a"), true, true))
	s, _ := LoadStore(defFile, dir)
	if len(s.Entries()) != 1 {
		t.Fatal("stale entry must not create a token")
	}
	writeFile(t, filepath.Join(dir, "vm"), tok("z"), 0o600)
	s, _ = LoadStore(defFile, dir)
	e, ok := s.Match(tok("z"))
	if !ok || e.HeaderMode || e.Admin {
		t.Fatalf("new file inherited grants: %+v", e)
	}
}

// TestLoadStoreRejects checks each invalid entry is skipped by name with a
// reason while the others stay valid.
func TestLoadStoreRejects(t *testing.T) {
	defFile, dir := fixture(t)
	writeFile(t, filepath.Join(dir, "good"), tok("g"), 0o600)
	writeFile(t, filepath.Join(dir, "loose"), tok("l"), 0o644)
	writeFile(t, filepath.Join(dir, "short"), "tooshort", 0o600)
	writeFile(t, filepath.Join(dir, "empty"), "  \n", 0o600)
	writeFile(t, filepath.Join(dir, "Bad_Name"), tok("n"), 0o600)
	writeFile(t, filepath.Join(dir, "default"), tok("q"), 0o600)
	writeFile(t, filepath.Join(dir, ".tmp-xyz"), tok("t"), 0o600)
	if err := os.Mkdir(filepath.Join(dir, "adir"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "target-file"), tok("s"), 0o600)
	if err := os.Symlink(filepath.Join(dir, "target-file"), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	s, err := LoadStore(defFile, dir)
	if err != nil {
		t.Fatal(err)
	}
	valid := map[string]bool{}
	for _, e := range s.Entries() {
		valid[e.Name] = true
	}
	if len(valid) != 3 || !valid["default"] || !valid["good"] || !valid["target-file"] {
		t.Fatalf("valid: %v", valid)
	}
	for _, n := range []string{"loose", "short", "empty", "Bad_Name", "default", "adir", "link"} {
		st := status(t, s, n)
		if n == "default" {
			if !st.Default {
				t.Error("default row must stay the real one")
			}
			continue
		}
		if st.Valid || st.Reason == "" {
			t.Errorf("%s: %+v", n, st)
		}
	}
	if !strings.Contains(status(t, s, "link").Reason, "symlink") {
		t.Errorf("link reason: %s", status(t, s, "link").Reason)
	}
	for _, st := range s.Statuses() {
		if st.Name == ".tmp-xyz" {
			t.Error("temp file listed")
		}
	}
	if _, ok := s.Match(tok("s")); !ok {
		t.Error("the symlink's target is a good file of its own")
	}
	if _, ok := s.Match(tok("l")); ok {
		t.Error("loose file accepted")
	}
}

// TestLoadStoreDuplicates checks the winner rule: default first, then the
// lexicographically first name; the loser is invalid and says why.
func TestLoadStoreDuplicates(t *testing.T) {
	defFile, dir := fixture(t)
	writeFile(t, filepath.Join(dir, "zed"), tok("a"), 0o600)
	writeFile(t, filepath.Join(dir, "abe"), tok("a"), 0o600)
	writeFile(t, filepath.Join(dir, "same-as-default"), tok("d"), 0o600)
	s, _ := LoadStore(defFile, dir)
	if e, ok := s.Match(tok("a")); !ok || e.Name != "abe" {
		t.Fatalf("winner: %+v", e)
	}
	if e, _ := s.Match(tok("d")); e.Name != "default" {
		t.Fatalf("default lost: %+v", e)
	}
	if st := status(t, s, "zed"); st.Valid || !strings.Contains(st.Reason, "abe") {
		t.Errorf("zed: %+v", st)
	}
	if st := status(t, s, "same-as-default"); st.Valid || !strings.Contains(st.Reason, "default") {
		t.Errorf("same-as-default: %+v", st)
	}
}

// TestLoadStoreMalformedIndex checks a corrupt index keeps tokens valid by
// file and every named grant restrictive, and says so.
func TestLoadStoreMalformedIndex(t *testing.T) {
	for name, body := range map[string]string{
		"toml":    "version = 1\n[[token\n",
		"version": "version = 9\n",
		"dup":     "version = 1\n" + indexFor("a", tok("a"), true, true) + indexFor("a", tok("a"), true, true),
	} {
		defFile, dir := fixture(t)
		writeFile(t, filepath.Join(dir, "a"), tok("a"), 0o600)
		writeFile(t, filepath.Join(dir, IndexName), body, 0o600)
		s, err := LoadStore(defFile, dir)
		if err != nil {
			t.Fatal(err)
		}
		e, ok := s.Match(tok("a"))
		if !ok || e.HeaderMode || e.Admin {
			t.Errorf("%s: %+v ok=%v", name, e, ok)
		}
		if s.Degraded() == "" {
			t.Errorf("%s: not degraded", name)
		}
		if d, _ := s.Match(tok("d")); !d.Admin {
			t.Errorf("%s: default lost its grants", name)
		}
	}
	// A loose index is as bad as a corrupt one.
	defFile, dir := fixture(t)
	writeFile(t, filepath.Join(dir, "a"), tok("a"), 0o600)
	writeFile(t, filepath.Join(dir, IndexName), "version = 1\n"+indexFor("a", tok("a"), true, true), 0o644)
	s, _ := LoadStore(defFile, dir)
	if e, _ := s.Match(tok("a")); e.HeaderMode || s.Degraded() == "" {
		t.Errorf("loose index honoured: %+v", e)
	}
}

// TestLoadStoreDirectoryNotADirectory checks a directory-level error gives a
// default-only degraded store together with the error.
func TestLoadStoreDirectoryNotADirectory(t *testing.T) {
	defFile, dir := fixture(t)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "x", 0o600)
	s, err := LoadStore(defFile, dir)
	if err == nil || s == nil || len(s.Entries()) != 1 || s.Degraded() == "" {
		t.Fatalf("got %v %v", s, err)
	}
}

// TestMatch checks hit, miss and many entries, and with a counter that every
// match compares against every entry whether or not it hits, the first
// entry included.
func TestMatch(t *testing.T) {
	defFile, dir := fixture(t)
	for i := 0; i < 20; i++ {
		writeFile(t, filepath.Join(dir, fmt.Sprintf("t%02d", i)), strings.Repeat(string(rune('a'+i)), 40), 0o600)
	}
	s, _ := LoadStore(defFile, dir)
	n := len(s.Entries())
	if n != 20 { // t03 repeats the default token and loses
		t.Fatalf("entries %d", n)
	}
	for _, p := range []string{tok("d"), strings.Repeat("a", 40), strings.Repeat("t", 40), "nope", ""} {
		e, ok, count := s.matchN(p)
		if count != n {
			t.Errorf("%q: %d comparisons, want %d", p[:min(len(p), 3)], count, n)
		}
		_ = e
		_ = ok
	}
	if e, ok := s.Match(strings.Repeat("d", 40)); !ok || e.Name != "default" {
		t.Errorf("default token: %+v", e)
	}
	if e, ok := s.Match(strings.Repeat("t", 40)); !ok || e.Name != "t19" {
		t.Errorf("last entry: %+v %v", e, ok)
	}
	if _, ok := s.Match("nope"); ok {
		t.Error("miss matched")
	}
	if _, ok := s.Match(""); ok {
		t.Error("empty matched")
	}
}

// TestForeignOwner would need a file owned by another user; chown needs root.
func TestForeignOwner(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("cannot arrange a foreign owner without root")
	}
	defFile, dir := fixture(t)
	p := filepath.Join(dir, "other")
	writeFile(t, p, tok("o"), 0o600)
	if err := os.Chown(p, 12345, -1); err != nil {
		t.Skip(err)
	}
	s, _ := LoadStore(defFile, dir)
	if st := status(t, s, "other"); st.Valid || !strings.Contains(st.Reason, "owned by another") {
		t.Errorf("%+v", st)
	}
}

// TestForeignOwnerRule checks the uid comparison without needing root.
func TestForeignOwnerRule(t *testing.T) {
	if !foreignOwner(1, 2) || foreignOwner(5, 5) {
		t.Error("foreignOwner wrong")
	}
}

// TestEntryFormatHidesToken checks no verb prints the secret.
func TestEntryFormatHidesToken(t *testing.T) {
	e := Entry{Name: "a", Token: tok("secret"), Admin: true}
	for _, f := range []string{"%v", "%+v", "%#v", "%s"} {
		if out := fmt.Sprintf(f, e) + fmt.Sprintf(f, []Entry{e}); strings.Contains(out, e.Token) {
			t.Errorf("%s leaks the token: %s", f, out)
		}
	}
}

// TestStoreFormatsHideTokens checks that printing a Store with %v, %+v or %#v
// never shows a token value. Why it matters: Store's fields are unexported,
// so fmt cannot call Entry.String on them and would print the raw secret.
func TestStoreFormatsHideTokens(t *testing.T) {
	const tok = "SECRETSECRETSECRETSECRETSECRET12"
	s := defaultOnly(tok, "")
	for _, f := range []string{"%v", "%+v", "%#v"} {
		if out := fmt.Sprintf(f, s); strings.Contains(out, tok) {
			t.Errorf("%s printed the token: %s", f, out)
		}
	}
}

// TestNamedTokenFileOverSizeRejected checks that a token file larger than
// maxTokenFileBytes is rejected, not truncated into a different token. Why it
// matters: a silently cut file would be accepted with a value its owner never
// wrote.
func TestNamedTokenFileOverSizeRejected(t *testing.T) {
	p := filepath.Join(t.TempDir(), "big")
	if err := os.WriteFile(p, []byte(strings.Repeat("a", maxTokenFileBytes+10)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readNamedToken(p); err == nil {
		t.Fatal("an oversize token file was accepted")
	}
}

// TestDirectoryUnsafeRefused checks a token directory that others can write,
// or that is a symlink, gives a default-only degraded store with a reason,
// and that 0750 (no write for others) is still accepted.
func TestDirectoryUnsafeRefused(t *testing.T) {
	defFile, dir := fixture(t)
	writeFile(t, filepath.Join(dir, "a"), tok("a"), 0o600)
	writeIndex(t, dir, indexFor("a", tok("a"), false, false))

	if err := os.Chmod(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if s, err := LoadStore(defFile, dir); err != nil {
		t.Fatalf("0750 refused: %v", err)
	} else if _, ok := has(s, tok("a")); !ok {
		t.Error("0750 directory: token not served")
	}

	for _, mode := range []os.FileMode{0o770, 0o707, 0o777} {
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		s, err := LoadStore(defFile, dir)
		if err == nil || !strings.Contains(err.Error(), "writable by group or others") {
			t.Errorf("mode %o: err %v", mode, err)
		}
		if s == nil || len(s.Entries()) != 1 {
			t.Fatalf("mode %o: want default-only store, got %v", mode, s)
		}
		if _, ok := has(s, tok("a")); ok {
			t.Errorf("mode %o: named token served from unsafe directory", mode)
		}
	}

	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(filepath.Dir(dir), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadStore(defFile, link); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("symlinked directory: err %v", err)
	}
}

// TestHostWithDuplicateValueIsRejectedWithoutGrants pins that a host file
// holding default's value, or the value of a named token that sorts before
// it, is rejected as a duplicate with no grants, while the value still matches
// the earlier holder. It matters because a host made by copying the token
// file then gives nothing of its own: the pinned host grants must never reach
// a value the server reads as another token.
func TestHostWithDuplicateValueIsRejectedWithoutGrants(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		defFile, dir := fixture(t)
		writeFile(t, filepath.Join(dir, HostName), tok("d")+"\n", 0o600)
		s, err := LoadStore(defFile, dir)
		if err != nil {
			t.Fatal(err)
		}
		st := status(t, s, HostName)
		if st.Valid || st.HeaderMode || st.Admin || st.Reason != "same token as default" {
			t.Fatalf("host status %+v, want rejected as same token as default with no grants", st)
		}
		if e, ok := s.Match(tok("d")); !ok || e.Name != DefaultName {
			t.Fatalf("the value matches %+v ok=%v, want default", e, ok)
		}
	})
	t.Run("earlier name", func(t *testing.T) {
		defFile, dir := fixture(t)
		writeFile(t, filepath.Join(dir, "a-peer"), tok("p")+"\n", 0o600)
		writeFile(t, filepath.Join(dir, HostName), tok("p")+"\n", 0o600)
		writeIndex(t, dir, indexFor("a-peer", tok("p"), false, false))
		s, err := LoadStore(defFile, dir)
		if err != nil {
			t.Fatal(err)
		}
		st := status(t, s, HostName)
		if st.Valid || st.HeaderMode || st.Admin || st.Reason != "same token as a-peer" {
			t.Fatalf("host status %+v, want rejected as same token as a-peer with no grants", st)
		}
		if e, ok := s.Match(tok("p")); !ok || e.Name != "a-peer" || e.HeaderMode || e.Admin {
			t.Fatalf("the value matches %+v ok=%v, want a-peer with its own (no) grants", e, ok)
		}
	})
}
