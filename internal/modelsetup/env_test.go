package modelsetup

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/modelmode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/servestate"
)

// TestLaunchctlCommandLeavesTheTerminalsProcessGroup pins that every
// launchctl child runs in its own process group: it matters because the
// reload's signal shield guards only wt-model, and a terminal Ctrl-C sent to
// the foreground group would otherwise kill a launchctl bootout, print or
// bootstrap in the middle of the unloaded window (F2).
func TestLaunchctlCommandLeavesTheTerminalsProcessGroup(t *testing.T) {
	cmd := launchctlCmd(context.Background(), "print", "gui/501/"+AgentLabel)
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setpgid {
		t.Fatalf("SysProcAttr = %+v, want Setpgid", cmd.SysProcAttr)
	}
	if filepath.Base(cmd.Path) != "launchctl" && cmd.Args[0] != "launchctl" {
		t.Errorf("command = %q, want launchctl", cmd.Args)
	}
}

// TestPrintExitMeansNotLoaded pins how a failed `launchctl print` is read:
// an ordinary non-zero exit is "not loaded", but a print a signal killed says
// nothing, so it must be an error the bootout poll keeps polling through
// rather than an "unloaded" that starts the bootstrap too early (F2).
func TestPrintExitMeansNotLoaded(t *testing.T) {
	exitErr := exec.Command("/bin/sh", "-c", "exit 113").Run()
	if exitErr == nil || !printExitMeansNotLoaded(exitErr) {
		t.Errorf("exit 113: %v, want not loaded", exitErr)
	}
	killed := exec.Command("/bin/sh", "-c", "kill -KILL $$").Run()
	if killed == nil || printExitMeansNotLoaded(killed) {
		t.Errorf("killed by a signal: %v, want ambiguous (an error)", killed)
	}
	if printExitMeansNotLoaded(errors.New("exec: not found")) {
		t.Errorf("a start failure read as not loaded")
	}
}

// TestDefaultEnvRefusesLaunchdAndListenerLookupsUnderTest proves the real
// launchctl, lsof and ps seams fail closed in a test binary, so no test can
// load, unload or inspect the developer's real services.
func TestDefaultEnvRefusesLaunchdAndListenerLookupsUnderTest(t *testing.T) {
	env := DefaultEnv()
	ctx := context.Background()
	checks := map[string]error{
		"Bootstrap": env.Launchd.Bootstrap(ctx, "/nonexistent.plist"),
		"Bootout":   env.Launchd.Bootout(ctx, AgentLabel),
		"Kickstart": env.Launchd.Kickstart(ctx, AgentLabel, true),
	}
	_, err := env.Launchd.Print(ctx, AgentLabel)
	checks["Print"] = err
	_, _, err = env.Net.ListenerPID(ctx, 8787)
	checks["ListenerPID"] = err
	_, err = env.Net.ProcessStart(ctx, 1)
	checks["ProcessStart"] = err
	_, err = env.Net.ParentPID(ctx, 1)
	checks["ParentPID"] = err
	for name, err := range checks {
		if err == nil || !strings.Contains(err.Error(), "test binary") {
			t.Errorf("%s: err = %v, want one mentioning \"test binary\"", name, err)
		}
	}
}

// TestRealBackupNamesNeverCollide pins carry-forward 1 on the real file
// system (a temp dir): two backups of the same file within one second get
// distinct names in the backup directory, each a full copy at the source's
// mode, and the first is never overwritten by the second.
func TestRealBackupNamesNeverCollide(t *testing.T) {
	src := t.TempDir()
	dir := filepath.Join(t.TempDir(), "backups")
	p := filepath.Join(src, "local.litellm.proxy.plist")
	if err := os.WriteFile(p, []byte("one"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o640); err != nil {
		t.Fatal(err)
	}
	fsys := realFS{}
	a, _, err := fsys.Backup(p, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("two"), 0o640); err != nil {
		t.Fatal(err)
	}
	b, _, err := fsys.Backup(p, dir)
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatalf("two backups share the name %s", a)
	}
	for path, want := range map[string]string{a: "one", b: "two"} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Errorf("%s = %q (%v), want %q", path, got, err, want)
		}
		if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("%s mode = %v (%v), want 0600 (the source's 0640 without group or other bits)", path, st.Mode().Perm(), err)
		}
		if filepath.Dir(path) != dir || !strings.HasPrefix(filepath.Base(path), "local.litellm.proxy.plist.bak-") {
			t.Errorf("backup %s is not in the backup directory %s", path, dir)
		}
	}
}

// TestBackupNameAddsASuffixOnlyOnACollision pins the naming rule both FS
// implementations share: the dated name when free, else -2, -3, ...
func TestBackupNameAddsASuffixOnlyOnACollision(t *testing.T) {
	at := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	taken := map[string]bool{}
	exists := func(c string) bool { return taken[c] }
	want := []string{"/p.bak-20261117-120000", "/p.bak-20261117-120000-2", "/p.bak-20261117-120000-3"}
	for _, w := range want {
		got := backupName("/p", at, exists)
		if got != w {
			t.Errorf("backupName = %q, want %q", got, w)
		}
		taken[got] = true
	}
}

// TestDefaultEnvFindsNoLiteLLMBinaryUnderTest pins that the real binary
// lookup never looks at the developer's machine from a test binary.
func TestDefaultEnvFindsNoLiteLLMBinaryUnderTest(t *testing.T) {
	if p, ok := DefaultEnv().LiteLLM.Binary(); ok || p != "" {
		t.Errorf("Binary() = %q, %t under test", p, ok)
	}
}

// TestRealBackupIsNeverLooserThanTheSource pins Important 1 on the real file
// system: the backup holds the plist's secrets, so it drops group and other
// bits (0644 -> 0600) and never loosens a stricter file (0400 stays 0400).
func TestRealBackupIsNeverLooserThanTheSource(t *testing.T) {
	for _, c := range []struct{ from, want os.FileMode }{{0o644, 0o600}, {0o400, 0o400}} {
		p := filepath.Join(t.TempDir(), "p.plist")
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, c.from); err != nil {
			t.Fatal(err)
		}
		dst, _, err := realFS{}.Backup(p, filepath.Join(t.TempDir(), "backups"))
		if err != nil {
			t.Fatal(err)
		}
		if st, err := os.Stat(dst); err != nil || st.Mode().Perm() != c.want {
			t.Errorf("%04o: backup mode %v (%v), want %04o", c.from, st.Mode().Perm(), err, c.want)
		}
	}
}

// TestRealBackupDirectoryIsMadeAndKept0700 pins the backup directory on the
// real file system: created 0700 when absent (and not reported tightened),
// set to 0700 when it was looser (and reported, so the Result can say so),
// and a symlink in its place is refused with nothing copied.
func TestRealBackupDirectoryIsMadeAndKept0700(t *testing.T) {
	p := filepath.Join(t.TempDir(), "local.litellm.proxy.plist")
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "wt-model", "backups")
	if _, tightened, err := (realFS{}).Backup(p, dir); err != nil || tightened {
		t.Fatalf("Backup into a new dir: tightened %t, err %v", tightened, err)
	}
	if st, err := os.Stat(dir); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("new backup dir mode %v (%v), want 0700", st.Mode().Perm(), err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, tightened, err := (realFS{}).Backup(p, dir); err != nil || !tightened {
		t.Errorf("Backup into a 0755 dir: tightened %t, err %v", tightened, err)
	}
	if st, err := os.Stat(dir); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("loose backup dir mode %v (%v), want 0700", st.Mode().Perm(), err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	if dst, _, err := (realFS{}).Backup(p, link); err == nil {
		t.Errorf("Backup through a symlinked dir made %s", dst)
	}
}

// backupName is the first candidate exists reports free, so a second backup
// in the same second never lands on the first (the fake FS uses it; the real
// one asks the file system with O_EXCL instead, which is also race-free).
func backupName(p string, t time.Time, exists func(string) bool) string {
	for n := 1; ; n++ {
		if c := backupCandidate(p, t, n); !exists(c) || n >= maxBackupTries {
			return c
		}
	}
}

// outsideProbe is a path outside os.TempDir() that nothing can create: its
// parent is /dev/null, a character device, so even a write the guard let
// through would fail at the MkdirAll and leave the machine unchanged.
const outsideProbe = "/dev/null/wt-modelsetup-guard-probe"

// TestRealFileSeamsGuardASymlinkedParent pins the test guard on a path
// whose parent directory (not the file) is a symlink leaving the temp
// directory: WriteAtomic, Remove and Backup each resolve the nearest existing
// ancestor and refuse with errOutsideTempUnderTest, so a test can never
// write, remove or back up through a linked directory into the developer's
// files. The resolver is stubbed to send that one directory to outsideProbe,
// so no link ever leaves the temp directory and nothing outside is touched.
func TestRealFileSeamsGuardASymlinkedParent(t *testing.T) {
	dir := t.TempDir()
	linkdir := filepath.Join(dir, "linkdir")
	if err := os.Mkdir(linkdir, 0o700); err != nil {
		t.Fatal(err)
	}
	existing, src := filepath.Join(linkdir, "file"), filepath.Join(dir, "src")
	for _, f := range []string{existing, src} {
		if err := os.WriteFile(f, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fsys := realFS{modelmode.RealFS{Resolve: func(p string) (string, error) {
		if filepath.Clean(p) == linkdir {
			return outsideProbe, nil
		}
		return filepath.EvalSymlinks(p)
	}}}
	for name, err := range map[string]error{
		"WriteAtomic, file absent":   fsys.WriteAtomic(filepath.Join(linkdir, "new"), []byte("x"), 0o600),
		"WriteAtomic, file present":  fsys.WriteAtomic(existing, []byte("x"), 0o600),
		"Remove":                     fsys.Remove(existing),
		"Backup":                     func() error { _, _, err := fsys.Backup(src, linkdir); return err }(),
		"Backup, dir under the link": func() error { _, _, err := fsys.Backup(src, filepath.Join(linkdir, "a", "b")); return err }(),
	} {
		if !errors.Is(err, modelmode.ErrOutsideTempUnderTest) {
			t.Errorf("%s: err = %v, want errOutsideTempUnderTest", name, err)
		}
	}
	if b, err := os.ReadFile(existing); err != nil || string(b) != "old" {
		t.Errorf("the file under the link changed: %q %v", b, err)
	}
	if ents, _ := os.ReadDir(linkdir); len(ents) != 1 {
		t.Errorf("linkdir holds %d entries, want only the original file", len(ents))
	}
}

// TestEnvModeIsTheNarrowView pins Env.Mode(): the modelmode view carries
// exactly this Env's four seam values, nothing more (the wider seams stay on
// this side of the boundary).
func TestEnvModeIsTheNarrowView(t *testing.T) {
	e := newFakeEnv(t).Env()
	m := e.Mode()
	if m.FS != e.FS || m.Config != e.Config || m.Net != e.Net || m.Host != e.Host {
		t.Errorf("Mode() = %+v, want the same four seam values as Env", m)
	}
}

// TestRealWriteNewNeverReplacesAFile pins #642 on the real file system: the
// write creates a missing file at the given mode with its content, leaves no
// temp file behind, and refuses an existing file — a dangling symlink
// included — with fs.ErrExist, content untouched.
func TestRealWriteNewNeverReplacesAFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "local.litellm.proxy.plist")
	fsys := realFS{}

	if err := fsys.WriteNew(p, []byte("first"), 0o600); err != nil {
		t.Fatalf("a missing file: %v", err)
	}
	if got, _ := os.ReadFile(p); string(got) != "first" {
		t.Errorf("content = %q", got)
	}
	if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, err %v; want 0600", fi.Mode(), err)
	}

	err := fsys.WriteNew(p, []byte("second"), 0o600)
	if !errors.Is(err, fs.ErrExist) {
		t.Fatalf("an existing file: err = %v, want fs.ErrExist", err)
	}
	if got, _ := os.ReadFile(p); string(got) != "first" {
		t.Errorf("the existing file was replaced: %q", got)
	}

	link := filepath.Join(dir, "dangling.plist")
	if err := os.Symlink(filepath.Join(dir, "nowhere"), link); err != nil {
		t.Fatal(err)
	}
	if err := fsys.WriteNew(link, []byte("x"), 0o600); !errors.Is(err, fs.ErrExist) {
		t.Errorf("a dangling symlink: err = %v, want fs.ErrExist", err)
	}

	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if strings.Contains(e.Name(), ".new-") {
			t.Errorf("temp file %q was left behind", e.Name())
		}
	}
}

// TestRealWithLockExcludes pins #642's lock on the real file system: while
// one holder is inside, a second caller waits and runs only after the first
// returns, and the lock file stays.
func TestRealWithLockExcludes(t *testing.T) {
	lock := filepath.Join(t.TempDir(), "wt-model", "setup.lock")
	fsys := realFS{}

	inside := make(chan struct{})
	release := make(chan struct{})
	first := make(chan error, 1)
	go func() {
		first <- fsys.WithLock(lock, func() error { close(inside); <-release; return nil })
	}()
	<-inside

	entered := make(chan struct{})
	second := make(chan error, 1)
	go func() {
		second <- fsys.WithLock(lock, func() error { close(entered); return nil })
	}()
	select {
	case <-entered:
		t.Fatal("a second holder ran while the first held the lock")
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the second holder never ran after the first returned")
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lock); err != nil {
		t.Errorf("the lock file is gone: %v", err)
	}
}

// TestParseLaunchdArguments feeds the real launchctl print parser a captured
// fragment, so the loaded argv and the pid are read without launchctl. It
// matters because the restart decision compares this argv with the plist's: a
// block that parses wrong would reload a healthy server, and one that is
// absent must read as unknown (nil), never as a difference.
func TestParseLaunchdArguments(t *testing.T) {
	job := parseLaunchdPrint(launchctlPrint)
	want := []string{"/usr/local/bin/wt-model", "serve", "--listen", "127.0.0.1:8787", "--token-file", "/h/.config/wt-model/server.token"}
	if strings.Join(job.Arguments, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("Arguments = %q, want %q", job.Arguments, want)
	}
	if !job.Loaded || !job.Running || job.PID != 4242 {
		t.Errorf("job = %+v, want loaded and running with pid 4242", job)
	}

	for name, out := range map[string]string{
		"no block":     "local.wt-model.serve = {\n\tstate = waiting\n}\n",
		"unterminated": "x = {\n\targuments = {\n\t\t/bin/wt-model\n\t\tserve\n",
	} {
		if got := parseLaunchdPrint(out); got.Arguments != nil || !got.Loaded {
			t.Errorf("%s: job = %+v, want loaded with nil Arguments", name, got)
		}
	}
}

// TestEnvNilServeSeamsTakeTheirDefaults pins the stated defaults of the
// optional serve seams: a nil PidAlive is servestate.PidAlive, a nil Sessions
// is servestate.Sessions (a record whose pid is not running is a StaleError
// before any token read or dial), a nil Shield is a no-op and a Shield that
// returns a nil release is safe to release. It matters because the engine
// resolves these through Env's methods only; a nil field called directly
// would panic on the real machine's DefaultEnv, which leaves all three nil.
func TestEnvNilServeSeamsTakeTheirDefaults(t *testing.T) {
	var env Env
	if !env.pidAlive(os.Getpid()) || env.pidAlive(0) {
		t.Error("nil PidAlive: want this process alive and pid 0 dead")
	}
	_, err := env.sessions(context.Background(), servestate.Record{PID: 0})
	var stale *servestate.StaleError
	if !errors.As(err, &stale) {
		t.Errorf("nil Sessions: err = %v, want *servestate.StaleError", err)
	}
	env.shield()() // no-op, must not panic

	calls := 0
	env.Shield = func() func() { calls++; return nil }
	env.shield()()
	if calls != 1 {
		t.Errorf("Shield called %d times, want 1", calls)
	}

	released := 0
	env.Shield = func() func() { return func() { released++ } }
	env.shield()()
	env.PidAlive = func(int) bool { return false }
	env.Sessions = func(context.Context, servestate.Record) (map[string]int, error) {
		return map[string]int{"m": 1}, nil
	}
	got, _ := env.sessions(context.Background(), servestate.Record{})
	if released != 1 || env.pidAlive(os.Getpid()) || got["m"] != 1 {
		t.Errorf("set seams not used: released=%d got=%v", released, got)
	}
	// A faked Sessions with no SessionTokens means "not reported": it must not
	// dial the record (a dial error or stale record would also read unknown,
	// so the seam is checked directly, with a record that would be dialled).
	toks, terr := env.sessionTokens(context.Background(), servestate.Record{PID: os.Getpid(), Listen: "127.0.0.1:1"})
	if toks != nil || terr != nil {
		t.Errorf("faked Sessions, nil SessionTokens: got %v, %v; want nil, nil (not reported, no dial)", toks, terr)
	}
	env.SessionTokens = func(context.Context, servestate.Record) (map[string]int, error) {
		return map[string]int{"peer": 1}, nil
	}
	if toks, _ := env.sessionTokens(context.Background(), servestate.Record{}); toks["peer"] != 1 {
		t.Errorf("a set SessionTokens seam was not used: %v", toks)
	}
}

// TestParseLaunchdArgumentsLiveCapture runs the parser over the lines of a
// real launchctl print for a scratch job (captured on macOS 2026-12-01 from a
// throwaway label running /bin/sleep 300: tab indentation, the job's state,
// program and arguments lines, the pid line, and the nested state lines
// launchctl prints further down). It matters because the other parser test
// uses a hand-written fragment: this one pins that the real format is what
// the parser reads.
func TestParseLaunchdArgumentsLiveCapture(t *testing.T) {
	out := "gui/501/local.wt-model.scratch = {\n\tactive count = 1\n\ttype = LaunchAgent\n\tstate = running\n\n\tprogram = /bin/sleep\n\targuments = {\n\t\t/bin/sleep\n\t\t300\n\t}\n\n\tpid = 58500\n\tendpoints = {\n\t}\n\tproperties = {\n\t\tstate = active\n\t}\n}\n"
	job := parseLaunchdPrint(out)
	if strings.Join(job.Arguments, "|") != "/bin/sleep|300" || job.PID != 58500 || !job.Running || !job.Loaded {
		t.Errorf("job = %+v, want args /bin/sleep|300, pid 58500, running", job)
	}
}
