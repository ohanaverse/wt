package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/cli"
	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelping"
)

// restartRig is a fresh double and a host wired to it.
func restartRig(t *testing.T) (*serviceFakes, *host) {
	t.Helper()
	f := newServiceFakes(t)
	h := testHost()
	f.use(h)
	return f, h
}

// TestRestartDryRunChangesNothing pins that --dry-run prints the plan and
// issues no launchd change, rewrites no file and asks nothing. It matters
// because the dry run is the safe first command the help tells people to run.
func TestRestartDryRunChangesNothing(t *testing.T) {
	f, h := restartRig(t)
	tokBefore, _ := os.ReadFile(f.tokenFile)
	plistBefore, _ := os.ReadFile(f.plist)

	stdout, _, err := f.exec(t, h, "restart", "--dry-run")
	if err != nil {
		t.Fatalf("restart --dry-run: %v", err)
	}
	if !strings.HasPrefix(stdout, "restart wt-model in 2 steps:") {
		t.Errorf("stdout = %q, want it to start with the plan", stdout)
	}
	if m := f.mutations(); len(m) != 0 {
		t.Errorf("launchd mutations on a dry run: %q", m)
	}
	if len(f.questions) != 0 {
		t.Errorf("a dry run asked %q", f.questions)
	}
	tokAfter, _ := os.ReadFile(f.tokenFile)
	plistAfter, _ := os.ReadFile(f.plist)
	if !bytes.Equal(tokBefore, tokAfter) || !bytes.Equal(plistBefore, plistAfter) {
		t.Error("a dry run changed the token file or the plist")
	}
}

// TestRestartYesSkipsTheQuestion pins that --yes asks nothing and the default
// restart is exactly one kickstart -k with no bootout, ending with the new
// server's pid and address. It matters because the kickstart is what keeps
// the unloaded window out of the default path.
func TestRestartYesSkipsTheQuestion(t *testing.T) {
	f, h := restartRig(t)
	stdout, _, err := f.exec(t, h, "restart", "--yes")
	if err != nil {
		t.Fatalf("restart --yes: %v", err)
	}
	if len(f.questions) != 0 {
		t.Errorf("--yes asked %q", f.questions)
	}
	if got := f.mutations(); len(got) != 1 || got[0] != "Launchd.Kickstart kill=true" {
		t.Errorf("mutations = %q, want one kickstart -k", got)
	}
	if f.has("Launchd.Bootout") {
		t.Error("a default restart booted the agent out")
	}
	if want := "wt-model: restarted: pid 4243, listening 127.0.0.1:8787\n"; !strings.HasSuffix(stdout, want) {
		t.Errorf("stdout = %q, want it to end with %q", stdout, want)
	}
}

// TestRestartAsksThenActs pins that without --yes the one question names the
// live sessions and comes before the kickstart. It matters because a restart
// cuts requests in flight and the person must see that first.
func TestRestartAsksThenActs(t *testing.T) {
	f, h := restartRig(t)
	f.sessions = map[string]int{"omlx/a": 2}
	f.answer = true
	if _, _, err := f.exec(t, h, "restart"); err != nil {
		t.Fatalf("restart: %v", err)
	}
	want := "2 client session(s) use wt-model and requests in flight are cut; restart anyway?"
	if len(f.questions) != 1 || f.questions[0] != want {
		t.Fatalf("questions = %q, want [%q]", f.questions, want)
	}
	ask, kick := -1, -1
	for i, c := range f.calls {
		if strings.HasPrefix(c, "confirmChange") {
			ask = i
		}
		if strings.HasPrefix(c, "Launchd.Kickstart") {
			kick = i
		}
	}
	if ask < 0 || kick < 0 || ask > kick {
		t.Errorf("calls = %q, want the question before the kickstart", f.calls)
	}
}

// TestRestartNoTerminalIsExit3 pins that no terminal and no --yes is exit 3
// with the shared approval-missing line and no launchd change. It matters
// because a script must never restart the server by accident.
func TestRestartNoTerminalIsExit3(t *testing.T) {
	f, h := restartRig(t)
	f.answerErr = cli.ErrNoTerminal
	_, _, err := f.exec(t, h, "restart")
	if err == nil || exitcode.Of(err) != 3 {
		t.Fatalf("err = %v (exit %d), want exit 3", err, exitcode.Of(err))
	}
	if want := "approval missing: pass --yes (there is no terminal to ask); nothing was changed"; !strings.Contains(err.Error(), want) {
		t.Errorf("err = %q, want it to contain %q", err, want)
	}
	if m := f.mutations(); len(m) != 0 {
		t.Errorf("mutations = %q", m)
	}
}

// TestRestartPromptFailureIsNotNoTerminal pins that a prompt error other than
// cli.ErrNoTerminal (a terminal that opened and then failed to write) is
// returned as it is, exit 1, and not worded as "there is no terminal", with
// no launchd change. It matters because "pass --yes" would be wrong advice
// for a broken terminal, and the change must still not happen.
func TestRestartPromptFailureIsNotNoTerminal(t *testing.T) {
	f, h := restartRig(t)
	f.answerErr = errors.New("tty write failed")
	_, _, err := f.exec(t, h, "restart")
	if err == nil || exitcode.Of(err) != 1 {
		t.Fatalf("err = %v (exit %d), want exit 1", err, exitcode.Of(err))
	}
	if strings.Contains(err.Error(), "no terminal") || !strings.Contains(err.Error(), "tty write failed") {
		t.Errorf("err = %q, want the prompt's own error and not the no-terminal wording", err)
	}
	if m := f.mutations(); len(m) != 0 {
		t.Errorf("mutations = %q", m)
	}
}

// TestRestartDeclinedIsExit3 pins that an answered no is exit 3 with the
// declined line. It matters because it is the same exit as a missing approval
// and scripts branch on it.
func TestRestartDeclinedIsExit3(t *testing.T) {
	f, h := restartRig(t)
	f.answer = false
	_, _, err := f.exec(t, h, "restart")
	if err == nil || exitcode.Of(err) != 3 {
		t.Fatalf("err = %v (exit %d), want exit 3", err, exitcode.Of(err))
	}
	if want := "approval missing: declined; nothing was changed"; err.Error() != want {
		t.Errorf("err = %q, want %q", err, want)
	}
	if m := f.mutations(); len(m) != 0 {
		t.Errorf("mutations = %q", m)
	}
}

// TestRestartExit2WhenNewServerNeverAnswers pins that a kickstart whose new
// server never shows up is exit 2, names the old server still shutting down,
// and prints the by-hand restart as a note before the error. It matters
// because a change was issued and the outcome is unknown.
func TestRestartExit2WhenNewServerNeverAnswers(t *testing.T) {
	f, h := restartRig(t)
	f.onStart = func() {}
	_, stderr, err := f.exec(t, h, "restart", "--yes")
	if err == nil || exitcode.Of(err) != 2 {
		t.Fatalf("err = %v (exit %d), want exit 2", err, exitcode.Of(err))
	}
	if !strings.Contains(err.Error(), "still shutting down") {
		t.Errorf("err = %q, want it to say the old server is still shutting down", err)
	}
	if want := fmt.Sprintf("wt-model: note: to restart it by hand: launchctl kickstart -k gui/%d/local.wt-model.serve", os.Getuid()); !strings.Contains(stderr, want) {
		t.Errorf("stderr = %q, want the by-hand restart note", stderr)
	}
	if strings.Contains(stderr, serviceSentinel) {
		t.Error("stderr holds the token")
	}
}

// TestRestartExit1OnRefusal pins that a plan refusal is exit 1, changes
// nothing and, with the record live, names the command that reproduces the
// running server. It matters because that line is the way out.
func TestRestartExit1OnRefusal(t *testing.T) {
	f, h := restartRig(t)
	if err := os.Remove(f.plist); err != nil {
		t.Fatal(err)
	}
	_, _, err := f.exec(t, h, "restart", "--yes")
	if err == nil || exitcode.Of(err) != 1 {
		t.Fatalf("err = %v (exit %d), want exit 1", err, exitcode.Of(err))
	}
	if !strings.Contains(err.Error(), "wt-model serve --listen") {
		t.Errorf("err = %q, want the by-hand serve command", err)
	}
	if len(f.mutations()) != 0 {
		t.Errorf("a refusal changed something: %q", f.calls)
	}
}

// TestRestartWarnsInsideASession pins the warning for a command run inside a
// session of the server: once, labeled, in the plan on stdout and not again on
// stderr (#820), and that a warning never refuses (even a dry run returns
// nil). It matters because the restart cuts that session's own model.
func TestRestartWarnsInsideASession(t *testing.T) {
	f, h := restartRig(t)
	f.env["WT_MODEL_URL"] = "http://127.0.0.1:8787"
	stdout, stderr, err := f.exec(t, h, "restart", "--dry-run")
	if err != nil {
		t.Fatalf("restart --dry-run: %v", err)
	}
	if want := "  - warning: this command is running inside a session that uses this server"; !strings.Contains(stdout, want) {
		t.Errorf("stdout = %q, want it to contain %q", stdout, want)
	}
	assertAdviceOnce(t, stdout, stderr, "this command is running inside a session that uses this server")
}

// assertAdviceOnce fails unless text appears exactly once across stdout and
// stderr together, on stdout. It holds #820: a plan's advice is read in the
// plan, not a second time as a stderr line.
func assertAdviceOnce(t *testing.T, stdout, stderr, text string) {
	t.Helper()
	if n := strings.Count(stdout, text) + strings.Count(stderr, text); n != 1 {
		t.Errorf("%q printed %d times, want once:\nstdout:\n%s\nstderr:\n%s", text, n, stdout, stderr)
	}
	if !strings.Contains(stdout, text) {
		t.Errorf("%q is not in the plan on stdout:\n%s", text, stdout)
	}
}

// TestRestartRefusedTokenIsANoteNotAnError pins that a running server that
// refuses the token file's content (started before the file changed) is a
// note in the plan, printed once (#820), and the restart goes on. It matters
// because restarting is the cure.
func TestRestartRefusedTokenIsANoteNotAnError(t *testing.T) {
	f, h := restartRig(t)
	f.sessionsErr = &modelping.UnauthorizedError{Addr: "127.0.0.1:8787"}
	stdout, stderr, err := f.exec(t, h, "restart", "--yes")
	if err != nil {
		t.Fatalf("restart --yes: %v", err)
	}
	want := "  - the running server refuses the token in " + f.tokenFile +
		" - it was started before the file changed; restarting makes it read the new one\n"
	if !strings.Contains(stdout, want) {
		t.Errorf("stdout = %q, want it to contain %q", stdout, want)
	}
	assertAdviceOnce(t, stdout, stderr, "the running server refuses the token in "+f.tokenFile)
}

// TestRestartStopsAtAClosedStderr pins that a stderr whose every write fails
// does not stop the restart. It matters because the command may run under a
// pipe that closes (a terminal that goes away) after the kickstart began.
func TestRestartStopsAtAClosedStderr(t *testing.T) {
	f, h := restartRig(t)
	pr, pw := io.Pipe()
	pr.Close()
	_, err := f.execStderr(t, h, pw, "restart", "--yes")
	if err != nil {
		t.Fatalf("restart --yes with a closed stderr: %v", err)
	}
	if !f.has("Launchd.Kickstart") {
		t.Errorf("calls = %q, want the kickstart", f.calls)
	}
}

// TestRestartNeverPrintsTheToken pins that the token file's content reaches
// only the ping seam: not stdout, stderr, an error, a launchd call or the
// question, on a success, a refusal, an exit 2 and a dry run. It matters
// because an agent's captured output must never hold the secret.
func TestRestartNeverPrintsTheToken(t *testing.T) {
	scenarios := []struct {
		name  string
		setup func(f *serviceFakes)
		args  []string
	}{
		{"success", func(f *serviceFakes) {}, []string{"restart", "--yes"}},
		{"asked", func(f *serviceFakes) { f.answer = true; f.sessions = map[string]int{"m": 1} }, []string{"restart"}},
		{"refused", func(f *serviceFakes) { _ = os.Remove(f.plist) }, []string{"restart", "--yes"}},
		{"exit2", func(f *serviceFakes) { f.onStart = func() {} }, []string{"restart", "--yes"}},
		{"dry-run", func(f *serviceFakes) {}, []string{"restart", "--dry-run"}},
	}
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			f, h := restartRig(t)
			sc.setup(f)
			stdout, stderr, err := f.exec(t, h, sc.args...)
			all := []string{stdout, stderr}
			if err != nil {
				all = append(all, err.Error())
			}
			all = append(all, f.calls...)
			all = append(all, f.questions...)
			for _, s := range all {
				if strings.Contains(s, serviceSentinel) {
					t.Fatalf("the token reached %q", s)
				}
			}
			for _, tok := range f.pingTokens {
				if tok != serviceSentinel {
					t.Errorf("the ping got an unexpected token of length %d", len(tok))
				}
			}
			if sc.name == "success" && len(f.pingTokens) == 0 {
				t.Error("the wait never pinged with the token file's content")
			}
		})
	}
}

// TestRestartErrorsReportAsOneLine pins that a refusal and an exit 2 each
// print as one "wt-model: " line through exitcode.Report, with no cobra
// "Error:" or usage block. It matters because main prints exactly that and
// scripts match on it.
func TestRestartErrorsReportAsOneLine(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(f *serviceFakes)
		code  int
	}{
		{"refused", func(f *serviceFakes) { _ = os.Remove(f.plist) }, 1},
		{"exit2", func(f *serviceFakes) { f.onStart = func() {} }, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, h := restartRig(t)
			tc.setup(f)
			stdout, stderr, err := f.exec(t, h, "restart", "--yes")
			if strings.Contains(stdout+stderr, "Usage:") || strings.Contains(stdout+stderr, "Error:") {
				t.Errorf("cobra printed usage or Error:\nstdout=%q\nstderr=%q", stdout, stderr)
			}
			var buf bytes.Buffer
			if code := exitcode.Report("wt-model", err, &buf); code != tc.code {
				t.Errorf("exit = %d, want %d", code, tc.code)
			}
			line := buf.String()
			if !strings.HasPrefix(line, "wt-model: ") || strings.Count(strings.TrimSuffix(line, "\n"), "\n") != 0 {
				t.Errorf("report = %q, want exactly one wt-model: line", line)
			}
		})
	}
}

// shieldChildEnv names the mode a re-exec'd test binary runs the shield
// helper in: "shielded" (realShield held) or "bare" (no shield at all).
const shieldChildEnv = "WT_MODEL_TEST_SHIELD_CHILD"

// TestShieldChildProcess is not a test of its own: it is the body the shield
// test below re-execs this binary into, so a signal is sent to a process with
// no other listener than the one under test. In a normal run it skips.
func TestShieldChildProcess(t *testing.T) {
	mode := os.Getenv(shieldChildEnv)
	if mode == "" {
		t.Skip("helper process of TestRealShieldSwallowsHupAndPipeUntilReleased")
	}
	if signal.Ignored(syscall.SIGHUP) {
		os.Stdout.WriteString("ignored\n")
		os.Exit(0)
	}
	release := func() {}
	if mode == "shielded" {
		release = realShield()
	}
	for _, sig := range []syscall.Signal{syscall.SIGHUP, syscall.SIGPIPE} {
		if err := syscall.Kill(os.Getpid(), sig); err != nil {
			os.Stdout.WriteString("kill failed\n")
			os.Exit(2)
		}
		time.Sleep(300 * time.Millisecond)
	}
	os.Stdout.WriteString("survived\n")
	release()
	release() // once-safe
	if mode == "shielded" {
		// Released: the default action is back, so a SIGHUP now ends the
		// process by the signal and the last line is never written.
		time.Sleep(100 * time.Millisecond)
		_ = syscall.Kill(os.Getpid(), syscall.SIGHUP)
		time.Sleep(2 * time.Second)
		os.Stdout.WriteString("released but still alive\n")
	}
	os.Exit(0)
}

// runShieldChild runs TestShieldChildProcess in a fresh process in the given
// mode with stdin /dev/null and returns its stdout and the wait error.
func runShieldChild(t *testing.T, mode string) (string, error) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestShieldChildProcess$", "-test.count=1")
	cmd.Env = append(os.Environ(), shieldChildEnv+"="+mode)
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return out.String(), err
}

// TestRealShieldSwallowsHupAndPipeUntilReleased pins realShield, the shield
// the real env installs: in a re-exec'd child with no other signal listener,
// SIGHUP and SIGPIPE sent to the process do not end it while the shield is
// held, release twice is safe, and after the release SIGHUP takes its default
// action again. A control child with no shield dies of the same SIGHUP, so
// the test fails for a no-op realShield. It matters because the reload may
// stop the very terminal session that issued it. SIGINT and SIGTERM share the
// same Notify call and are not sent: go test and the sharding runner use them
// on the test process.
func TestRealShieldSwallowsHupAndPipeUntilReleased(t *testing.T) {
	bare, err := runShieldChild(t, "bare")
	if strings.Contains(bare, "ignored") {
		t.Skip("SIGHUP is ignored in this environment, so there is no default action to shield")
	}
	if err == nil || strings.Contains(bare, "survived") {
		t.Fatalf("control child with no shield survived SIGHUP (err %v, out %q): the test cannot tell a shield from none", err, bare)
	}

	out, err := runShieldChild(t, "shielded")
	if !strings.Contains(out, "survived") {
		t.Fatalf("shielded child did not survive SIGHUP/SIGPIPE (err %v, out %q)", err, out)
	}
	if err == nil || strings.Contains(out, "released but still alive") {
		t.Errorf("after release SIGHUP should end the child (err %v, out %q): release did not lift the shield", err, out)
	}
}

// TestRestartHelp pins the help text: the three flags, the four exit codes,
// the advice to run a reload from a plain terminal, and that the command
// count the help walk guards includes restart. It matters because the help is
// the only place the exit codes are written for a person at the terminal.
func TestRestartHelp(t *testing.T) {
	h := testHost()
	stdout, _, err := execWTModel(t, h, "restart", "--help")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--dry-run", "--yes", "--reload", "\n  0  ", "\n  1  ", "\n  2  ", "\n  3  ", "plain terminal"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("restart --help lacks %q:\n%s", want, stdout)
		}
	}
	if hits := staleHelpHits(stdout); len(hits) != 0 {
		t.Errorf("restart --help names an old command: %q", hits)
	}
}

// TestRestartRedirectedStdoutStillWarnsBeforeTheQuestion pins the one case
// #820's "advice once, in the plan on stdout" would otherwise lose: with stdout
// a file (not a terminal) the plan, and the warnings in it, go to the file,
// while the y/N question is asked on the terminal. A person at the terminal
// would be asked to restart a server their own session depends on without the
// warning that says so, so a warning is said on stderr then, once, and the
// plan in the file still holds it too. A buffer as stdout (every other test)
// is not a file, so those tests keep exactly one copy.
func TestRestartRedirectedStdoutStillWarnsBeforeTheQuestion(t *testing.T) {
	f, h := restartRig(t)
	f.env["WT_MODEL_URL"] = "http://127.0.0.1:8787"
	f.answer = false
	asWTModel(t)
	cmd := rootCmdOver(fakeDeps, h, serveRuntime{Record: f.store})
	file, err := os.Create(t.TempDir() + "/plan.out")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var errOut bytes.Buffer
	cmd.SetOut(file)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{"restart"})
	_ = cmd.ExecuteContext(t.Context())

	const text = "this command is running inside a session that uses this server"
	if n := strings.Count(errOut.String(), text); n != 1 {
		t.Errorf("stderr has the warning %d times, want once before the question:\n%s", n, errOut.String())
	}
	plan, rerr := os.ReadFile(file.Name())
	if rerr != nil {
		t.Fatal(rerr)
	}
	if !strings.Contains(string(plan), text) {
		t.Errorf("the plan in the redirected stdout lacks the warning:\n%s", plan)
	}
	if len(f.questions) != 1 {
		t.Errorf("questions = %q, want the one question asked", f.questions)
	}
}
