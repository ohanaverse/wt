package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ohanaverse/wt/internal/cli"
	"github.com/ohanaverse/wt/internal/exitcode"
	"github.com/ohanaverse/wt/internal/profileadmin"
	"github.com/ohanaverse/wt/internal/profilehome"
	"github.com/ohanaverse/wt/internal/slotedit"
)

// importSlots is a valid session-side slot-profiles.toml with a comment
// that an import must carry over byte for byte.
const importSlots = `# my slot profiles
[[profile]]
name    = "alpha"
agent   = "claude"
default = "sonnet"

[profile.slots]
sonnet = "ollama/gemma4:9b"
`

// importAuto is a valid session-side profiles.toml.
const importAuto = `# automatic profiles
enabled = true

[[profiles]]
agent = "codex"
match = "location"
location = "local"
args = ["-c", "x=1"]
`

// profileHost is a test host over a throwaway home: HOME and
// XDG_CONFIG_HOME point into a temp dir, the registry (writeRegistry: the
// models ollama/gemma4:9b and openrouter/a--b) is WT_REGISTRY and
// WT_LITELLM_CONFIG names a scratch config.yaml, so nothing reaches the
// developer's config home. It returns the host and the session-side profile
// directory (config.Dir(), agent-wt).
func profileHost(t *testing.T) (*host, string) {
	t.Helper()
	registry := modelHome(t, writeRegistry)
	t.Setenv("WT_REGISTRY", registry)
	t.Setenv("WT_LITELLM_CONFIG", filepath.Join(filepath.Dir(registry), "config.yaml"))
	home := os.Getenv("XDG_CONFIG_HOME")
	return testHost(), filepath.Join(home, "agent-wt")
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s exists (err %v); want nothing written", path, err)
	}
}

// TestImportRefusesExistingTarget checks that import never overwrites a host
// file without --force: the host copy is the one every session reads, so a
// second import from another machine must not silently replace it (exit 1,
// the host file unchanged, no backup made, --force named).
func TestImportRefusesExistingTarget(t *testing.T) {
	h, src := profileHost(t)
	writeFile(t, filepath.Join(src, "slot-profiles.toml"), importSlots)
	writeFile(t, profilehome.SlotPath(), "# host copy\n")
	_, _, err := execWTModel(t, h, "profile", "import", "--yes")
	if err == nil || exitcode.Of(err) != 1 {
		t.Fatalf("err = %v (code %d), want a refusal with exit 1", err, exitcode.Of(err))
	}
	if !strings.Contains(err.Error(), "--force") || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("err = %v, want it to say the target exists and name --force", err)
	}
	if got := mustRead(t, profilehome.SlotPath()); got != "# host copy\n" {
		t.Errorf("host file = %q, want it unchanged", got)
	}
	assertMissing(t, filepath.Join(filepath.Dir(profilehome.SlotPath()), "backups"))
}

// TestImportForceBacksUp checks that --force replaces an existing host file
// only after copying it into the home's backups, and that the source is left
// in place: an import is reversible and never deletes the session's copy.
func TestImportForceBacksUp(t *testing.T) {
	h, src := profileHost(t)
	writeFile(t, filepath.Join(src, "slot-profiles.toml"), importSlots)
	writeFile(t, profilehome.SlotPath(), "# host copy\n")
	out, _, err := execWTModel(t, h, "profile", "import", "--yes", "--force")
	if err != nil {
		t.Fatalf("import: %v\n%s", err, out)
	}
	if got := mustRead(t, profilehome.SlotPath()); got != importSlots {
		t.Errorf("host file = %q, want the source bytes", got)
	}
	baks, _ := filepath.Glob(filepath.Join(filepath.Dir(profilehome.SlotPath()), "backups", "slot-profiles.toml.bak-*"))
	if len(baks) != 1 {
		t.Fatalf("backups = %v, want one", baks)
	}
	if got := mustRead(t, baks[0]); got != "# host copy\n" {
		t.Errorf("backup = %q, want the old host file", got)
	}
	if !strings.Contains(out, "backup: ") {
		t.Errorf("output does not name the backup:\n%s", out)
	}
	if got := mustRead(t, filepath.Join(src, "slot-profiles.toml")); got != importSlots {
		t.Errorf("source changed: %q", got)
	}
}

// TestImportDryRunWritesNothing checks that --dry-run prints the plan (both
// files, with their targets) and writes nothing, with no --yes needed: the
// dry run is what a user reads before approving.
func TestImportDryRunWritesNothing(t *testing.T) {
	h, src := profileHost(t)
	writeFile(t, filepath.Join(src, "slot-profiles.toml"), importSlots)
	writeFile(t, filepath.Join(src, "profiles.toml"), importAuto)
	out, _, err := execWTModel(t, h, "profile", "import", "--dry-run")
	if err != nil {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	for _, want := range []string{profilehome.SlotPath(), profilehome.AutoPath(), "dry run: nothing was changed"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	assertMissing(t, profilehome.SlotPath())
	assertMissing(t, profilehome.AutoPath())
	// Nothing at all: not the home, no backups directory, no lock file.
	homeDir := filepath.Dir(profilehome.SlotPath())
	assertMissing(t, homeDir)
	assertMissing(t, filepath.Join(homeDir, "backups"))
	assertMissing(t, profilehome.SlotPath()+".lock")
	assertMissing(t, profilehome.AutoPath()+".lock")
}

// TestImportWritesMode0600 checks that an import writes the host file 0600
// whatever the source's mode: profile env can carry tokens, and a 0666
// source must not leave the one copy every session launches from writable by
// group or world (later edits keep the file's mode).
func TestImportWritesMode0600(t *testing.T) {
	h, _ := profileHost(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "profiles.toml")
	writeFile(t, src, importAuto)
	if err := os.Chmod(src, 0o666); err != nil {
		t.Fatal(err)
	}
	if out, _, err := execWTModel(t, h, "profile", "import", "--from", dir, "--yes"); err != nil {
		t.Fatalf("import: %v\n%s", err, out)
	}
	st, err := os.Stat(profilehome.AutoPath())
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Mode().Perm(); got != 0o600 {
		t.Errorf("host file mode = %o, want 600", got)
	}
}

// TestImportRefusesNonRegularSource checks that a source that is not a
// regular file (here a FIFO named profiles.toml) is refused with exit 1
// before it is read: reading a FIFO blocks the import forever.
func TestImportRefusesNonRegularSource(t *testing.T) {
	h, _ := profileHost(t)
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "profiles.toml"), 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	_, _, err := execWTModel(t, h, "profile", "import", "--from", dir, "--yes")
	if err == nil || exitcode.Of(err) != 1 {
		t.Fatalf("err = %v (code %d), want exit 1", err, exitcode.Of(err))
	}
	if !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("err = %v, want it to say the source is not a regular file", err)
	}
	assertMissing(t, profilehome.AutoPath())
}

// TestImportReadsThroughASymlink checks that a source that is a symlink to a
// regular file is still read (only the source's kind is judged, through the
// link), and the host file is a regular file holding its bytes.
func TestImportReadsThroughASymlink(t *testing.T) {
	h, _ := profileHost(t)
	dir := t.TempDir()
	real := filepath.Join(t.TempDir(), "real.toml")
	writeFile(t, real, importAuto)
	if err := os.Symlink(real, filepath.Join(dir, "profiles.toml")); err != nil {
		t.Fatal(err)
	}
	if out, _, err := execWTModel(t, h, "profile", "import", "--from", dir, "--yes"); err != nil {
		t.Fatalf("import: %v\n%s", err, out)
	}
	if got := mustRead(t, profilehome.AutoPath()); got != importAuto {
		t.Errorf("host file = %q, want the linked file's bytes", got)
	}
}

// TestImportWithoutYesExits3 checks that an import with no --yes and no
// terminal to ask on is exit 3 (approval missing, style guide C9) and writes
// nothing, so a script cannot import by accident.
func TestImportWithoutYesExits3(t *testing.T) {
	h, src := profileHost(t)
	h.confirmProfileImport = func(string) (bool, error) { return false, cli.ErrNoTerminal }
	writeFile(t, filepath.Join(src, "profiles.toml"), importAuto)
	_, _, err := execWTModel(t, h, "profile", "import")
	if exitcode.Of(err) != cli.ExitApprovalMissing {
		t.Fatalf("err = %v (code %d), want exit 3", err, exitcode.Of(err))
	}
	if !strings.Contains(err.Error(), "--yes") {
		t.Errorf("err = %v, want it to name --yes", err)
	}
	assertMissing(t, profilehome.AutoPath())
}

// TestImportRejectsUnparseableTOML checks that a source file that is not
// valid TOML stops the whole import (exit 1) before anything is written,
// the valid file beside it included: a half import would leave the host
// with one kind of profile from one machine. It reads from --from DIR.
func TestImportRejectsUnparseableTOML(t *testing.T) {
	h, _ := profileHost(t)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "slot-profiles.toml"), importSlots)
	writeFile(t, filepath.Join(dir, "profiles.toml"), "enabled = [not toml\n")
	_, _, err := execWTModel(t, h, "profile", "import", "--from", dir, "--yes")
	if err == nil || exitcode.Of(err) != 1 {
		t.Fatalf("err = %v (code %d), want exit 1", err, exitcode.Of(err))
	}
	if !strings.Contains(err.Error(), "profiles.toml") || !strings.Contains(err.Error(), "not valid TOML") {
		t.Errorf("err = %v, want it to name the file and say it is not valid TOML", err)
	}
	assertMissing(t, profilehome.SlotPath())
	assertMissing(t, profilehome.AutoPath())
}

// TestSlotsAddValidatesModelIDsAgainstHostRegistry checks that `wt-model
// profile slots add` accepts a slot id the host registry holds and refuses
// one it does not, naming the registry (not the model server): the host has
// no server to ask, and a typo must never reach the one copy every session
// launches from. The session-side file is never written.
func TestSlotsAddValidatesModelIDsAgainstHostRegistry(t *testing.T) {
	h, src := profileHost(t)
	_, _, err := execWTModel(t, h, "profile", "slots", "add", "bad", "--slot", "sonnet=ollama/nope")
	if err == nil || exitcode.Of(err) != 1 {
		t.Fatalf("err = %v, want a refusal", err)
	}
	if !strings.Contains(err.Error(), `"ollama/nope"`) || !strings.Contains(err.Error(), "registry") {
		t.Errorf("err = %v, want it to name the id and the registry", err)
	}
	assertMissing(t, profilehome.SlotPath())

	out, _, err := execWTModel(t, h, "profile", "slots", "add", "good", "--slot", "sonnet=ollama/gemma4:9b")
	if err != nil {
		t.Fatalf("add: %v\n%s", err, out)
	}
	if got := mustRead(t, profilehome.SlotPath()); !strings.Contains(got, `name    = "good"`) && !strings.Contains(got, `"good"`) {
		t.Errorf("host file lacks the profile:\n%s", got)
	}
	if !strings.Contains(out, "created ") || !strings.Contains(out, "profile/good") {
		t.Errorf("output = %q, want the created line and the slot list", out)
	}
	assertMissing(t, filepath.Join(src, "slot-profiles.toml"))
}

// TestSlotsAddWritesBackupAndKeepsComments checks that an add to an existing
// host file keeps every byte of it (comments included), backs the old file
// up into the home's backups and prints the backup path: the host file is
// hand-edited too, and each write must be undoable.
func TestSlotsAddWritesBackupAndKeepsComments(t *testing.T) {
	h, _ := profileHost(t)
	writeFile(t, profilehome.SlotPath(), importSlots)
	out, _, err := execWTModel(t, h, "profile", "slots", "add", "beta", "--slot", "sonnet=openrouter/a--b", "--comment", "second one")
	if err != nil {
		t.Fatalf("add: %v\n%s", err, out)
	}
	got := mustRead(t, profilehome.SlotPath())
	if !strings.HasPrefix(got, importSlots) {
		t.Errorf("old content not kept verbatim:\n%s", got)
	}
	if !strings.Contains(got, "# second one") || !strings.Contains(got, `"beta"`) {
		t.Errorf("new entry missing:\n%s", got)
	}
	baks, _ := filepath.Glob(filepath.Join(filepath.Dir(profilehome.SlotPath()), "backups", "slot-profiles.toml.bak-*"))
	if len(baks) != 1 || mustRead(t, baks[0]) != importSlots {
		t.Fatalf("backups = %v, want one holding the old file", baks)
	}
	if !strings.Contains(out, "backup: "+baks[0]) {
		t.Errorf("output does not name the backup %s:\n%s", baks[0], out)
	}
}

// TestHostSlotWritesRefuseBeforeTouchingTheFile carries over the refusals the
// session's retired `wt profile slots add|set|rm` pinned, now the host's: a
// bad profile name, an undeclared slot, a negative --context, a set with
// nothing to change, an unknown profile name and an id the registry does not
// hold each fail with exit 1 and leave the host file byte for byte as it was,
// with no backup. A refused write that still touched the one copy every
// session reads would be worse than a session-side slip.
func TestHostSlotWritesRefuseBeforeTouchingTheFile(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"bad name", []string{"add", "Bad_Name", "--slot", "sonnet=ollama/gemma4:9b"}, "profile name"},
		{"undeclared slot", []string{"add", "mine", "--slot", "nope=ollama/gemma4:9b"}, "nope"},
		{"slot given twice", []string{"add", "mine", "--slot", "sonnet=ollama/gemma4:9b", "--slot", "sonnet=openrouter/a--b"}, "sonnet"},
		{"negative context on add", []string{"add", "mine", "--slot", "sonnet=ollama/gemma4:9b", "--context", "-5"}, "--context"},
		{"negative context on set", []string{"set", "alpha", "--context", "-5"}, "context"},
		{"nothing to change", []string{"set", "alpha"}, "nothing to change"},
		{"unknown profile on set", []string{"set", "nope", "--default", "haiku"}, "nope"},
		{"unknown profile on rm", []string{"rm", "nope"}, "nope"},
		{"unknown model on set", []string{"set", "alpha", "--slot", "haiku=nope/x"}, "nope/x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := profileHost(t)
			writeFile(t, profilehome.SlotPath(), importSlots)
			_, _, err := execWTModel(t, h, append([]string{"profile", "slots"}, tc.args...)...)
			if err == nil || exitcode.Of(err) != 1 || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v (code %d), want exit 1 naming %q", err, exitcode.Of(err), tc.want)
			}
			if got := mustRead(t, profilehome.SlotPath()); got != importSlots {
				t.Errorf("host file changed:\n%s", got)
			}
			assertMissing(t, filepath.Join(filepath.Dir(profilehome.SlotPath()), "backups"))
		})
	}
}

// repointRegistry is aliasRegistry plus a rename's aliases: alias/new with a
// target, alias/old a redirect to it, and alias/chain another redirect.
const repointRegistry = aliasRegistry + `
[[aliases]]
id = "alias/new"
targets = [{ model = "openrouter/big" }]

[[aliases]]
id = "alias/old"
redirect_to = "alias/new"

[[aliases]]
id = "alias/chain"
redirect_to = "alias/new"
`

// repointSlots has one profile on alias/old and one on a plain model.
const repointSlots = `[[profile]]
name = "base"
agent = "claude"
default = "sonnet"

[profile.slots]
sonnet = "alias/old"
haiku = "openrouter/small"

[[profile]]
name = "other"
agent = "claude"
default = "sonnet"

[profile.slots]
sonnet = "openrouter/big"
`

// TestHostRepointMovesProfilesAndIsIdempotent carries over #687 decision 4
// from the session's retired `wt profile slots repoint`: the dry run names the
// profiles and writes nothing; the real run rewrites only the matching slot
// line in one backed-up write and names the profiles changed; a second run
// says `no change` and writes no second backup.
func TestHostRepointMovesProfilesAndIsIdempotent(t *testing.T) {
	h, _, _ := aliasEnv(t, repointRegistry)
	writeFile(t, profilehome.SlotPath(), repointSlots)
	backups := func() []string {
		m, _ := filepath.Glob(filepath.Join(filepath.Dir(profilehome.SlotPath()), "backups", "slot-profiles.toml.bak-*"))
		return m
	}
	out, _, err := execAlias(t, h, "profile", "slots", "repoint", "alias/old", "alias/new", "--dry-run")
	if err != nil || !strings.Contains(out, "would repoint alias/old -> alias/new in: base") || mustRead(t, profilehome.SlotPath()) != repointSlots || len(backups()) != 0 {
		t.Fatalf("dry run: err %v out %q backups %v", err, out, backups())
	}
	out, _, err = execAlias(t, h, "profile", "slots", "repoint", "alias/old", "alias/new")
	if err != nil {
		t.Fatalf("repoint: %v\n%s", err, out)
	}
	want := strings.Replace(repointSlots, `sonnet = "alias/old"`, `sonnet = "alias/new"`, 1)
	if got := mustRead(t, profilehome.SlotPath()); got != want || !strings.Contains(out, "repointed alias/old -> alias/new in: base") || len(backups()) != 1 {
		t.Fatalf("file:\n%s\nout %q backups %v", got, out, backups())
	}
	out, _, err = execAlias(t, h, "profile", "slots", "repoint", "alias/old", "alias/new")
	if err != nil || !strings.HasPrefix(out, "no change: no slot profile uses alias/old") || len(backups()) != 1 {
		t.Fatalf("second run: err %v out %q backups %v", err, out, backups())
	}
}

// TestHostRepointRefusals carries over what repoint refuses before writing:
// ids that are not aliases, the same id twice, a new id the registry does not
// hold, and a new id that is itself a redirect (naming where it leads). The
// file stays as it was in each case.
func TestHostRepointRefusals(t *testing.T) {
	h, _, _ := aliasEnv(t, repointRegistry)
	writeFile(t, profilehome.SlotPath(), repointSlots)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"openrouter/big", "alias/new"}, "is not an alias id"},
		{[]string{"alias/old", "openrouter/big"}, "is not an alias id"},
		{[]string{"alias/old", "alias/old"}, "both the old and the new id"},
		{[]string{"alias/old", "alias/ghost"}, "not an alias in the registry"},
		{[]string{"alias/old", "alias/chain"}, "itself a redirect to alias/new"},
	} {
		_, _, err := execAlias(t, h, append([]string{"profile", "slots", "repoint"}, tc.args...)...)
		if err == nil || !strings.Contains(err.Error(), tc.want) || mustRead(t, profilehome.SlotPath()) != repointSlots {
			t.Errorf("%v: err %v, want %q and the file unchanged", tc.args, err, tc.want)
		}
	}
}

// TestHostEditRefusesAChangedFile checks the stale-edit guard: a write whose
// file changed after the command read it (its mtime moved) is refused with
// exit 1, a line saying to run the command again, and nothing written.
func TestHostEditRefusesAChangedFile(t *testing.T) {
	profileHost(t)
	path := profilehome.SlotPath()
	writeFile(t, path, importSlots)
	stale := time.Now().Add(-time.Hour)
	var out strings.Builder
	err := applyHostEdit(&out, path, func() (string, error) {
		return profileadmin.SaveSlots(path, stale, func(b []byte) ([]byte, error) { return append(b, "# x\n"...), nil }, slotedit.Options{})
	})
	if err == nil || !strings.Contains(err.Error(), "run the command again") || exitcode.Of(err) != 1 {
		t.Fatalf("err = %v, want the changed-file refusal", err)
	}
	if got := mustRead(t, path); got != importSlots {
		t.Errorf("file written: %q", got)
	}
}

// TestProfileOnOffWritesHostFile checks `wt-model profile off|on`: the
// enabled line of the host profiles.toml is switched in place, the
// comments kept, and `list` reports both kinds from the host files.
func TestProfileOnOffWritesHostFile(t *testing.T) {
	h, _ := profileHost(t)
	writeFile(t, profilehome.AutoPath(), importAuto)
	writeFile(t, profilehome.SlotPath(), importSlots)
	if out, _, err := execWTModel(t, h, "profile", "off"); err != nil || !strings.Contains(out, "profiles: off") {
		t.Fatalf("off: %v\n%s", err, out)
	}
	got := mustRead(t, profilehome.AutoPath())
	if !strings.Contains(got, "enabled = false") || !strings.HasPrefix(got, "# automatic profiles") {
		t.Errorf("file = %s", got)
	}
	out, _, err := execWTModel(t, h, "profile", "list")
	if err != nil {
		t.Fatalf("list: %v\n%s", err, out)
	}
	for _, want := range []string{"automatic profiles: off", "codex: match=location location=local", "slot profiles:", "profile/alpha ok"} {
		if !strings.Contains(out, want) {
			t.Errorf("list lacks %q:\n%s", want, out)
		}
	}
}
