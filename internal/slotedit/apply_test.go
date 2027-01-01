package slotedit

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/wt/internal/agents"
	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/profilehome"
)

const applyBase = `# keep me
[[profile]]
name    = "alpha"
agent   = "claude"
default = "sonnet"

[profile.slots]
opus   = "m/b"
sonnet = "m/c"
`

func applyOpts(target string) Options {
	return Options{
		Drivers:  agents.SlotDrivers(),
		ModelIDs: []string{"m/a", "m/b", "m/c"},
		Target:   target,
	}
}

// setup writes content (nothing when "") as slot-profiles.toml in a scratch
// wt-model home, where Apply's callers keep their files.
func setup(t *testing.T, content string) string {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p := profilehome.SlotPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if content != "" {
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

// backups lists the backups of p in the scratch wt-model home and beside p.
func backups(p string) []string {
	m, _ := filepath.Glob(filepath.Join(config.ModelHome(), "backups", filepath.Base(p)+".bak-*"))
	beside, _ := filepath.Glob(p + ".bak-*")
	return append(m, beside...)
}

// backupPrefix is how a backup of the file named name starts.
func backupPrefix(name string) string {
	return filepath.Join(config.ModelHome(), "backups", name+".bak-")
}

func replace(old, new string) func([]byte) ([]byte, error) {
	return func(b []byte) ([]byte, error) {
		return []byte(strings.Replace(string(b), old, new, 1)), nil
	}
}

func assertUntouched(t *testing.T, p, want string) {
	t.Helper()
	got, _ := os.ReadFile(p)
	if string(got) != want {
		t.Errorf("file changed:\n%s", got)
	}
	if m := backups(p); len(m) != 0 {
		t.Errorf("backup left behind: %v", m)
	}
}

// TestApplyWritesBackupAndFile checks the happy path end to end: a valid
// edit replaces the file, and the old bytes land in a .bak-<stamp> in the
// home's backups directory — the backup is the user's undo for every write the CLI makes.
func TestApplyWritesBackupAndFile(t *testing.T) {
	p := setup(t, applyBase)
	bak, err := Apply(p, replace(`opus   = "m/b"`, `opus   = "m/a"`), applyOpts("alpha"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(bak, backupPrefix("slot-profiles.toml")) {
		t.Errorf("backup = %q", bak)
	}
	if b, _ := os.ReadFile(bak); string(b) != applyBase {
		t.Errorf("backup content differs")
	}
	if b, _ := os.ReadFile(p); !strings.Contains(string(b), `"m/a"`) || !strings.Contains(string(b), "# keep me") {
		t.Errorf("file = %s", b)
	}
}

// TestApplyRefusesUnknownModelID checks that a slot naming an id the
// model server's catalog does not list is refused before any write: the file and its
// backups stay untouched, so a typo can never break a launchable profile.
// The refusal says "model or alias": ModelIDs are the model server's
// catalog rows, alias ids among them (#596).
func TestApplyRefusesUnknownModelID(t *testing.T) {
	p := setup(t, applyBase)
	_, err := Apply(p, replace(`"m/b"`, `"m/zzz"`), applyOpts("alpha"))
	if err == nil || !strings.Contains(err.Error(), `names "m/zzz", which is not a model or alias on the model server`) {
		t.Fatalf("err = %v", err)
	}
	assertUntouched(t, p, applyBase)
}

// TestApplyRefusesDefaultOnUnfilledSlot checks that a target profile whose
// default names a slot it does not fill is refused: the edit's whole point
// is that what lands on disk still validates.
func TestApplyRefusesDefaultOnUnfilledSlot(t *testing.T) {
	p := setup(t, applyBase)
	_, err := Apply(p, replace(`default = "sonnet"`, `default = "haiku"`), applyOpts("alpha"))
	if err == nil || !strings.Contains(err.Error(), "alpha") || !strings.Contains(err.Error(), "haiku") {
		t.Fatalf("err = %v", err)
	}
	assertUntouched(t, p, applyBase)
}

// TestApplyRefusesBreakingAnotherProfile checks that an edit which keeps its
// target usable but breaks a different profile is refused: a surgical edit
// must not damage entries it never names.
func TestApplyRefusesBreakingAnotherProfile(t *testing.T) {
	two := applyBase + "\n[[profile]]\nname = \"beta\"\nagent = \"claude\"\ndefault = \"sonnet\"\n[profile.slots]\nsonnet = \"m/c\"\n"
	p := setup(t, two)
	// Target alpha stays fine; beta's default is broken.
	_, err := Apply(p, replace("default = \"sonnet\"\n[profile.slots]\nsonnet = \"m/c\"\n", "default = \"haiku\"\n[profile.slots]\nsonnet = \"m/c\"\n"), applyOpts("alpha"))
	if err == nil || !strings.Contains(err.Error(), "beta") {
		t.Fatalf("err = %v", err)
	}
	assertUntouched(t, p, two)
}

// TestApplyRemoveDoesNotFailOnOwnAbsence checks that a removal succeeds even
// though the removed profile is gone from the after-file: Target is "" for
// a removal, so its own absence must not read as "target not found".
func TestApplyRemoveDoesNotFailOnOwnAbsence(t *testing.T) {
	p := setup(t, applyBase)
	bak, err := Apply(p, func(b []byte) ([]byte, error) { return Remove(b, "alpha") }, applyOpts(""))
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); strings.Contains(string(b), "alpha") {
		t.Errorf("alpha still present: %s", b)
	}
	if b, _ := os.ReadFile(bak); string(b) != applyBase {
		t.Errorf("backup missing or wrong: %q", bak)
	}
}

// TestApplyRefusesParseError checks that text that is no longer valid TOML
// is refused before the file or a backup is touched — the write is the last
// step, never the test of the edit.
func TestApplyRefusesParseError(t *testing.T) {
	p := setup(t, applyBase)
	if _, err := Apply(p, replace("[profile.slots]", "[profile.slots"), applyOpts("alpha")); err == nil {
		t.Fatal("want refusal")
	}
	assertUntouched(t, p, applyBase)
}

// TestApplyMissingFileCreatesWithoutBackup checks the first-write case:
// `wt-model profile slots add` in a home with no slot-profiles.toml creates
// the file and writes no backup, since there is nothing to back up.
func TestApplyMissingFileCreatesWithoutBackup(t *testing.T) {
	p := setup(t, "")
	bak, err := Apply(p, func([]byte) ([]byte, error) { return []byte(applyBase), nil }, applyOpts("alpha"))
	if err != nil {
		t.Fatal(err)
	}
	if bak != "" {
		t.Errorf("backup = %q", bak)
	}
	if b, _ := os.ReadFile(p); string(b) != applyBase {
		t.Errorf("file = %s", b)
	}
	if m := backups(p); len(m) != 0 {
		t.Errorf("backups: %v", m)
	}
}

// TestApplyKeepsFileModeAndBackupMode checks that the file keeps whatever
// mode it has and its backup is 0600: a hand-managed mode must survive wt's
// writes, and a backup of env that can carry tokens must stay private.
func TestApplyKeepsFileModeAndBackupMode(t *testing.T) {
	p := setup(t, applyBase)
	if err := os.Chmod(p, 0o640); err != nil {
		t.Fatal(err)
	}
	bak, err := Apply(p, replace(`"m/b"`, `"m/a"`), applyOpts("alpha"))
	if err != nil {
		t.Fatal(err)
	}
	for f, want := range map[string]os.FileMode{p: 0o640, bak: 0o600} {
		st, err := os.Stat(f)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != want {
			t.Errorf("%s mode = %v, want %v", f, st.Mode().Perm(), want)
		}
	}
}

// TestApplyWritesThroughSymlink checks that a symlinked slot-profiles.toml
// stays a link and the entry behind it is edited: an atomic rename would
// otherwise replace the link with a plain file and silently fork the user's
// setup.
func TestApplyWritesThroughSymlink(t *testing.T) {
	real, _ := filepath.EvalSymlinks(setup(t, applyBase))
	link := filepath.Join(t.TempDir(), "link.toml")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	bak, err := Apply(link, replace(`"m/b"`, `"m/a"`), applyOpts("alpha"))
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Lstat(link); st.Mode()&os.ModeSymlink == 0 {
		t.Error("link replaced by a regular file")
	}
	if b, _ := os.ReadFile(real); !strings.Contains(string(b), `"m/a"`) {
		t.Errorf("target not edited: %s", b)
	}
	if !strings.HasPrefix(bak, backupPrefix("link.toml")) {
		t.Errorf("backup = %q, want one named after the link in the home's backups", bak)
	}
}

// TestApplyRefusesNewUnknownKey checks that an edit may not introduce a key
// the schema does not name: wt warns about unknown keys at load, so a write
// must never add one.
func TestApplyRefusesNewUnknownKey(t *testing.T) {
	p := setup(t, applyBase)
	_, err := Apply(p, replace("[profile.slots]", "[profile.slotz]"), applyOpts("alpha"))
	if err == nil {
		t.Fatal("want refusal")
	}
	assertUntouched(t, p, applyBase)
}

// TestApplyKeepsExistingUnknownKey checks the other side of the unknown-key
// rule: a key that was already there never blocks an otherwise-fine edit —
// the file belongs to the user, and wt only refuses to make it worse.
func TestApplyKeepsExistingUnknownKey(t *testing.T) {
	src := "[[profiles]]\nname = \"x\"\n\n" + applyBase
	p := setup(t, src)
	if _, err := Apply(p, replace(`"m/b"`, `"m/a"`), applyOpts("alpha")); err != nil {
		t.Fatalf("a pre-existing unknown key must not block an edit: %v", err)
	}
}

// TestApplyWhenExistingFileDoesNotParseTreatsBeforeAsEmpty checks that a
// repair of an already-broken file is allowed: with nothing usable to
// compare against, only the result is judged.
func TestApplyWhenExistingFileDoesNotParseTreatsBeforeAsEmpty(t *testing.T) {
	broken := "[profile.slots\n"
	p := setup(t, broken)
	bak, err := Apply(p, func([]byte) ([]byte, error) { return []byte(applyBase), nil }, applyOpts("alpha"))
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(bak); string(b) != broken {
		t.Errorf("backup = %q", b)
	}
}

// TestApplyRefusesDanglingSymlink checks that a link whose target is gone
// is reported, not silently replaced by a fresh file that would strand
// whatever the link was meant to become.
func TestApplyRefusesDanglingSymlink(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	link := filepath.Join(dir, "slot-profiles.toml")
	if err := os.Symlink(filepath.Join(dir, "missing.toml"), link); err != nil {
		t.Fatal(err)
	}
	_, err := Apply(link, replace("x", "y"), applyOpts(""))
	if err == nil || !strings.Contains(err.Error(), "dangling") {
		t.Fatalf("err = %v", err)
	}
	if st, serr := os.Lstat(link); serr != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Errorf("link replaced: %v %v", st, serr)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Errorf("dir has %d entries, want only the link", len(ents))
	}
}

// TestApplyRefusesWhenMTimeChanged checks the editor's stale-form guard: a
// caller that read the file at one mtime and finds it changed under the lock
// (another writer, or a hand edit) gets ErrChanged and nothing is written,
// no backup either, so a form never overwrites an edit it did not see. The
// matching mtime goes through, and a zero ExpectMTime skips the check.
func TestApplyRefusesWhenMTimeChanged(t *testing.T) {
	p := setup(t, applyBase)
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	loaded := st.ModTime()
	later := loaded.Add(2 * time.Second)
	if err := os.Chtimes(p, later, later); err != nil {
		t.Fatal(err)
	}
	o := applyOpts("alpha")
	o.ExpectMTime = loaded
	_, err = Apply(p, replace(`"m/b"`, `"m/a"`), o)
	if !errors.Is(err, ErrChanged) {
		t.Fatalf("err = %v, want ErrChanged", err)
	}
	assertUntouched(t, p, applyBase)

	o.ExpectMTime = later
	if _, err := Apply(p, replace(`"m/b"`, `"m/a"`), o); err != nil {
		t.Fatalf("matching mtime: %v", err)
	}
	o.ExpectMTime = time.Time{}
	if _, err := Apply(p, replace(`"m/a"`, `"m/b"`), o); err != nil {
		t.Fatalf("zero mtime skips the check: %v", err)
	}

	// A file that is gone since the form read it has changed too.
	gone := setup(t, "")
	o.ExpectMTime = loaded
	if _, err := Apply(gone, func([]byte) ([]byte, error) { return []byte(applyBase), nil }, o); !errors.Is(err, ErrChanged) {
		t.Fatalf("missing file: err = %v, want ErrChanged", err)
	}
	if _, err := os.Stat(gone); !os.IsNotExist(err) {
		t.Errorf("missing file was created: %v", err)
	}
}

// TestApplyCreatesHomeFilePrivate verifies a profile file Apply creates is
// mode 0600: its env can carry tokens.
func TestApplyCreatesHomeFilePrivate(t *testing.T) {
	p := setup(t, "")
	edit := func([]byte) ([]byte, error) { return []byte("enabled = true\n"), nil }
	if _, err := Apply(p, edit, Options{Auto: true}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Mode().Perm(); got != 0o600 {
		t.Errorf("mode = %o, want 600", got)
	}
}
