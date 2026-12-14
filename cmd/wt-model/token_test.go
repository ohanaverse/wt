package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/cli"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tokenfile"
)

// tokenRig is a fresh service double and a host wired to it, the shape every
// token test starts from (stdin is never read: confirmChange is the double's).
func tokenRig(t *testing.T) (*serviceFakes, *host) {
	t.Helper()
	return restartRig(t)
}

// readToken is the token file's current trimmed content, for a test that
// must prove a value never reached an output. It is held in a local only.
func readToken(t *testing.T, f *serviceFakes) string {
	t.Helper()
	raw, err := os.ReadFile(f.tokenFile)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(raw))
}

// TestTokenRotateDryRunChangesNothing pins that --dry-run prints the plan and
// writes nothing, restarts nothing and asks nothing. It matters because the
// dry run is the safe first command the help tells people to run.
func TestTokenRotateDryRunChangesNothing(t *testing.T) {
	f, h := tokenRig(t)
	before, _ := os.ReadFile(f.tokenFile)
	stdout, _, err := f.exec(t, h, "token", "rotate", "--dry-run")
	if err != nil {
		t.Fatalf("token rotate --dry-run: %v", err)
	}
	if !strings.Contains(stdout, "replace the token file") {
		t.Errorf("stdout = %q, want the plan", stdout)
	}
	after, _ := os.ReadFile(f.tokenFile)
	if !bytes.Equal(before, after) {
		t.Error("a dry run changed the token file")
	}
	if m := f.mutations(); len(m) != 0 {
		t.Errorf("launchd mutations on a dry run: %q", m)
	}
	if len(f.questions) != 0 || f.has("confirmChange") {
		t.Errorf("a dry run asked %q", f.questions)
	}
}

// TestTokenRotateYesSkipsTheQuestionAndPrintsTheFingerprint pins the whole
// success path: no question, the file replaced, one kickstart, the new
// fingerprint printed (8 hex), and the stale report naming the file that held
// the old token. It matters because that report is how the person learns
// which copies to fix.
func TestTokenRotateYesSkipsTheQuestionAndPrintsTheFingerprint(t *testing.T) {
	f, h := tokenRig(t)
	pi := filepath.Join(f.home, ".pi", "agent", "models.json")
	f.scan.files[pi] = []byte(`{"apiKey":"` + serviceSentinel + `"}`)

	stdout, _, err := f.exec(t, h, "token", "rotate", "--yes")
	if err != nil {
		t.Fatalf("token rotate --yes: %v", err)
	}
	if len(f.questions) != 0 {
		t.Errorf("--yes asked %q", f.questions)
	}
	if !regexp.MustCompile(`(?m)^wt-model: token rotated: fingerprint [0-9a-f]{8}$`).MatchString(stdout) {
		t.Errorf("stdout = %q, want the rotated line with an 8 hex fingerprint", stdout)
	}
	if got := readToken(t, f); got == serviceSentinel || got == "" {
		t.Error("the token file was not replaced")
	}
	if got := f.mutations(); len(got) != 1 || got[0] != "Launchd.Kickstart kill=true" {
		t.Errorf("mutations = %q, want one kickstart -k", got)
	}
	if want := "files still holding the old token: " + pi + "\n"; !strings.Contains(stdout, want) {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	for _, want := range []string{"running agent sessions hold the old token", "remote clients hold their own copy"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout = %q, want the reminder %q", stdout, want)
		}
	}
}

// TestTokenRotateSaysNoFileHoldsTheOldToken pins the report line for a scan
// that finds nothing. It matters because silence would read as "not scanned".
func TestTokenRotateSaysNoFileHoldsTheOldToken(t *testing.T) {
	f, h := tokenRig(t)
	stdout, _, err := f.exec(t, h, "token", "rotate", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, "no known file holds the old token\n") {
		t.Errorf("stdout = %q", stdout)
	}
}

// TestTokenRotateNoTerminalIsExit3 pins that no terminal and no --yes is exit
// 3 with the shared approval-missing line and the old file untouched. It
// matters because a script must never rotate the token by accident.
func TestTokenRotateNoTerminalIsExit3(t *testing.T) {
	f, h := tokenRig(t)
	f.answerErr = cli.ErrNoTerminal
	before, _ := os.ReadFile(f.tokenFile)
	_, _, err := f.exec(t, h, "token", "rotate")
	if err == nil || exitcode.Of(err) != 3 {
		t.Fatalf("err = %v (exit %d), want exit 3", err, exitcode.Of(err))
	}
	if !strings.Contains(err.Error(), "approval missing: pass --yes") {
		t.Errorf("err = %q", err)
	}
	after, _ := os.ReadFile(f.tokenFile)
	if !bytes.Equal(before, after) || len(f.mutations()) != 0 {
		t.Error("an unapproved rotate changed something")
	}
}

// TestTokenRotateDeclinedIsExit3 pins that an answered no is exit 3 and the
// file is byte-for-byte intact. It matters because a decline must be as safe
// as no run.
func TestTokenRotateDeclinedIsExit3(t *testing.T) {
	f, h := tokenRig(t)
	f.answer = false
	before, _ := os.ReadFile(f.tokenFile)
	_, _, err := f.exec(t, h, "token", "rotate")
	if err == nil || exitcode.Of(err) != 3 {
		t.Fatalf("err = %v (exit %d), want exit 3", err, exitcode.Of(err))
	}
	after, _ := os.ReadFile(f.tokenFile)
	if !bytes.Equal(before, after) || len(f.mutations()) != 0 {
		t.Error("a declined rotate changed something")
	}
}

// TestTokenRotateRefusalIsExit1 pins that a symlinked token file is refused
// before any write, naming the link target. It matters because a token
// written through a dotfiles link would land in a repository working tree.
func TestTokenRotateRefusalIsExit1(t *testing.T) {
	f, h := tokenRig(t)
	target := filepath.Join(f.home, "dotfiles", "server.token")
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(f.tokenFile, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, f.tokenFile); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(target)
	_, _, err := f.exec(t, h, "token", "rotate", "--yes")
	if err == nil || exitcode.Of(err) != 1 {
		t.Fatalf("err = %v (exit %d), want exit 1", err, exitcode.Of(err))
	}
	if !strings.Contains(err.Error(), target) {
		t.Errorf("err = %q, want it to name the link target %s", err, target)
	}
	after, _ := os.ReadFile(target)
	if !bytes.Equal(before, after) || len(f.mutations()) != 0 {
		t.Error("a refusal changed something")
	}
}

// TestTokenRotateExit2WhenTheNewServerNeverAnswers pins that a written token
// whose restart never confirms is exit 2 and the recovery names the new
// fingerprint, `wt-model restart` and `wt-model token status`. It matters
// because the file and the server now disagree and the person must be told
// how to close the gap.
func TestTokenRotateExit2WhenTheNewServerNeverAnswers(t *testing.T) {
	f, h := tokenRig(t)
	f.onStart = func() {}
	_, stderr, err := f.exec(t, h, "token", "rotate", "--yes")
	if err == nil || exitcode.Of(err) != 2 {
		t.Fatalf("err = %v (exit %d), want exit 2", err, exitcode.Of(err))
	}
	for _, want := range []string{"wt-model restart", "wt-model token status"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr = %q, want it to name %s", stderr, want)
		}
	}
	if !regexp.MustCompile(`fingerprint [0-9a-f]{8}`).MatchString(stderr) {
		t.Errorf("stderr = %q, want the new fingerprint in the recovery", stderr)
	}
	if got := readToken(t, f); got == serviceSentinel {
		t.Error("the new token was not written")
	}
}

// TestTokenRotateExit2StillPrintsTheStaleReport pins that a rotate which wrote
// the new token and then could not confirm the restart still prints the stale
// report on stdout: the file holding the old token, both reminders, and no
// "token rotated" line. It matters because the old token is kept nowhere and
// `token status` scans for the new value, so this output is the only place the
// leaked copies are ever named — above all on the path whose outcome is least
// certain.
func TestTokenRotateExit2StillPrintsTheStaleReport(t *testing.T) {
	f, h := tokenRig(t)
	f.onStart = func() {}
	pi := filepath.Join(f.home, ".pi", "agent", "models.json")
	f.scan.files[pi] = []byte(`{"apiKey":"` + serviceSentinel + `"}`)

	stdout, stderr, err := f.exec(t, h, "token", "rotate", "--yes")
	if err == nil || exitcode.Of(err) != 2 {
		t.Fatalf("err = %v (exit %d), want exit 2", err, exitcode.Of(err))
	}
	if want := "files still holding the old token: " + pi + "\n"; !strings.Contains(stdout, want) {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	for _, want := range []string{"running agent sessions hold the old token", "remote clients hold their own copy"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout = %q, want the reminder %q", stdout, want)
		}
	}
	if strings.Contains(stdout, "token rotated") || strings.Contains(stdout, "no known file holds the old token") {
		t.Errorf("stdout = %q, want no success line and no false all-clear", stdout)
	}
	// The report goes out before the recovery note and the returned error.
	if !strings.Contains(stderr, "wt-model: note: the new token is in ") {
		t.Errorf("stderr = %q, want the recovery note", stderr)
	}
	for _, tok := range []string{serviceSentinel, readToken(t, f)} {
		if strings.Contains(stdout+stderr+err.Error(), tok) {
			t.Error("a token value reached the output of a failed rotate")
		}
	}
}

// TestTokenRotateFailureBeforeTheWritePrintsNoStaleReport pins that a rotate
// that failed before writing anything (exit 1) prints no stale report at all:
// the old token is still the current one, so "no known file holds the old
// token" would be a false statement about a scan that never ran.
func TestTokenRotateFailureBeforeTheWritePrintsNoStaleReport(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("a read-only directory does not stop root")
	}
	f, h := tokenRig(t)
	dir := filepath.Dir(f.tokenFile)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	stdout, _, err := f.exec(t, h, "token", "rotate", "--yes")
	if err == nil || exitcode.Of(err) != 1 {
		t.Fatalf("err = %v (exit %d), want exit 1", err, exitcode.Of(err))
	}
	for _, unwanted := range []string{"no known file holds the old token", "files still holding the old token", "remote clients hold their own copy"} {
		if strings.Contains(stdout, unwanted) {
			t.Errorf("stdout = %q, want no stale report (%q)", stdout, unwanted)
		}
	}
	if got := readToken(t, f); got != serviceSentinel {
		t.Error("the token file changed on a failed write")
	}
}

// TestTokenRotateWithoutAnOldTokenSaysNoScanWasMade pins the report for an
// empty old token file: the rotate still writes a new token, but instead of
// the all-clear it says no scan for the old token's copies was made. It
// matters because an unreadable old token must never read as "no copies".
func TestTokenRotateWithoutAnOldTokenSaysNoScanWasMade(t *testing.T) {
	f, h := tokenRig(t)
	if err := os.WriteFile(f.tokenFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	pi := filepath.Join(f.home, ".pi", "agent", "models.json")
	f.scan.files[pi] = []byte(serviceSentinel)
	stdout, _, err := f.exec(t, h, "token", "rotate", "--yes")
	if err != nil {
		t.Fatalf("token rotate --yes: %v", err)
	}
	if !strings.Contains(stdout, "the old token could not be read: no scan for its copies was made\n") {
		t.Errorf("stdout = %q, want the no-scan line", stdout)
	}
	if strings.Contains(stdout, "no known file holds the old token") {
		t.Errorf("stdout = %q, want no all-clear when nothing was scanned", stdout)
	}
	if len(f.scan.asked) != 0 {
		t.Errorf("the scan read %q with no old token to look for", f.scan.asked)
	}
}

// TestTokenRotateRefusalNamesTheResolvedTargetOfARelativeLink pins that a
// stow-style relative symlink is refused with the resolved absolute target in
// both the fact and the way out. It matters because the way out is "set the
// token file to <target>", and a relative path there would be resolved by
// launchd against its own working directory, not the link's.
func TestTokenRotateRefusalNamesTheResolvedTargetOfARelativeLink(t *testing.T) {
	f, h := tokenRig(t)
	target := filepath.Join(f.home, "dotfiles", "server.token")
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(f.tokenFile, target); err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(filepath.Dir(f.tokenFile), target)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.IsAbs(rel) {
		t.Fatalf("the test link is not relative: %q", rel)
	}
	if err := os.Symlink(rel, f.tokenFile); err != nil {
		t.Fatal(err)
	}
	_, _, err = f.exec(t, h, "token", "rotate", "--yes")
	if err == nil || exitcode.Of(err) != 1 {
		t.Fatalf("err = %v (exit %d), want exit 1", err, exitcode.Of(err))
	}
	for _, want := range []string{"is a symlink to " + target, "set the token file to " + target} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "set the token file to "+rel) {
		t.Errorf("err = %q, want no relative path in the way out", err)
	}
}

// TestTokenRotateNoRestartPrintsTheServeCommandAndRestartsNothing pins
// --no-restart: the file is replaced, launchd is not touched, the outcome line
// says the server was not restarted and the plan carries the by-hand serve
// command. It matters because the server then still holds the old token.
func TestTokenRotateNoRestartPrintsTheServeCommandAndRestartsNothing(t *testing.T) {
	f, h := tokenRig(t)
	stdout, _, err := f.exec(t, h, "token", "rotate", "--yes", "--no-restart")
	if err != nil {
		t.Fatalf("token rotate --no-restart: %v", err)
	}
	if !regexp.MustCompile(`(?m)^wt-model: token written: fingerprint [0-9a-f]{8} \(server not restarted\)$`).MatchString(stdout) {
		t.Errorf("stdout = %q", stdout)
	}
	if !strings.Contains(stdout, "wt-model serve --listen") {
		t.Errorf("stdout = %q, want the serve command", stdout)
	}
	if m := f.mutations(); len(m) != 0 {
		t.Errorf("--no-restart issued %q", m)
	}
	if got := readToken(t, f); got == serviceSentinel {
		t.Error("the token file was not replaced")
	}
}

// TestTokenRotateWarnsInsideASession pins the warning for a rotate run inside
// a session of the server: once, labeled, in the plan on stdout (#820, as
// restart), and that it never refuses. It matters because the restart cuts
// that session's own model.
func TestTokenRotateWarnsInsideASession(t *testing.T) {
	f, h := tokenRig(t)
	f.env["WT_MODEL_URL"] = "http://127.0.0.1:8787"
	stdout, stderr, err := f.exec(t, h, "token", "rotate", "--dry-run")
	if err != nil {
		t.Fatalf("token rotate --dry-run: %v", err)
	}
	if want := "  - warning: this command is running inside a session that uses this server"; !strings.Contains(stdout, want) {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	assertAdviceOnce(t, stdout, stderr, "this command is running inside a session that uses this server")
}

// TestTokenRotateShortTokenNoteOnce pins that rotate's short-token note is in
// the plan once and not repeated on stderr (#820). It matters because a
// doubled line reads as two problems when both streams reach a terminal.
func TestTokenRotateShortTokenNoteOnce(t *testing.T) {
	f, h := tokenRig(t)
	if err := os.WriteFile(f.tokenFile, []byte("short\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err := f.exec(t, h, "token", "rotate", "--dry-run")
	if err != nil {
		t.Fatalf("token rotate --dry-run: %v", err)
	}
	assertAdviceOnce(t, stdout, stderr, "the current token is shorter than 32 characters")
}

// TestTokenRotateScanTranscriptsFlagReachesTheScan pins that the transcript
// roots are asked for only with --scan-transcripts. It matters because those
// directories can be huge and the scan is opt-in.
func TestTokenRotateScanTranscriptsFlagReachesTheScan(t *testing.T) {
	root := func(f *serviceFakes) string { return filepath.Join(f.home, ".claude", "projects") }

	f, h := tokenRig(t)
	if _, _, err := f.exec(t, h, "token", "rotate", "--yes"); err != nil {
		t.Fatal(err)
	}
	if f.scan.askedUnder(root(f)) {
		t.Errorf("a rotate without the flag scanned the transcripts: %q", f.scan.asked)
	}

	f, h = tokenRig(t)
	if _, _, err := f.exec(t, h, "token", "rotate", "--yes", "--scan-transcripts"); err != nil {
		t.Fatal(err)
	}
	if !f.scan.askedUnder(root(f)) {
		t.Errorf("--scan-transcripts never asked for %s: %q", root(f), f.scan.asked)
	}
}

// TestTokenCommandsRejectArguments pins that status and rotate take no
// argument: it is a usage error, exit 1, and nothing is changed. It matters
// because a stray word must not be read as consent or a target.
func TestTokenCommandsRejectArguments(t *testing.T) {
	for _, sub := range []string{"status", "rotate"} {
		t.Run(sub, func(t *testing.T) {
			f, h := tokenRig(t)
			before, _ := os.ReadFile(f.tokenFile)
			_, _, err := f.exec(t, h, "token", sub, "extra")
			if err == nil {
				t.Fatal("an argument was accepted")
			}
			var buf bytes.Buffer
			if code := exitcode.Report("wt-model", err, &buf); code != 1 {
				t.Errorf("exit = %d, want 1", code)
			}
			after, _ := os.ReadFile(f.tokenFile)
			if !bytes.Equal(before, after) || len(f.mutations()) != 0 || len(f.questions) != 0 {
				t.Error("a usage error changed something")
			}
		})
	}
}

// TestTokenStatusPrintsTheBlockAndExits0 pins the happy status: the block on
// stdout with the path, the fingerprint and "server holds this token yes".
// It matters because that is the answer people run the command for.
func TestTokenStatusPrintsTheBlockAndExits0(t *testing.T) {
	f, h := tokenRig(t)
	stdout, stderr, err := f.exec(t, h, "token", "status")
	if err != nil {
		t.Fatalf("token status: %v", err)
	}
	for _, want := range []string{
		"token file   " + f.tokenFile + "\n",
		"fingerprint  " + tokenfile.Fingerprint(serviceSentinel) + "\n",
		"server holds this token   yes\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, stdout)
		}
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want none for a sound file", stderr)
	}
	if len(f.mutations()) != 0 {
		t.Errorf("status changed launchd: %q", f.mutations())
	}
}

// TestTokenStatusExit1WhenThereIsNoTokenFile pins exit 1 with the block
// printed first and the error naming the path and the way out. It matters
// because "could not" must differ from "printed a bad state".
func TestTokenStatusExit1WhenThereIsNoTokenFile(t *testing.T) {
	f, h := tokenRig(t)
	if err := os.Remove(f.tokenFile); err != nil {
		t.Fatal(err)
	}
	stdout, _, err := f.exec(t, h, "token", "status")
	if err == nil || exitcode.Of(err) != 1 {
		t.Fatalf("err = %v (exit %d), want exit 1", err, exitcode.Of(err))
	}
	if want := "no readable token file at " + f.tokenFile + ": "; !strings.HasPrefix(err.Error(), want) {
		t.Errorf("err = %q, want prefix %q", err, want)
	}
	if !strings.Contains(err.Error(), "wt-model setup") {
		t.Errorf("err = %q, want a way out", err)
	}
	if !strings.Contains(stdout, "token file   "+f.tokenFile) {
		t.Errorf("stdout = %q, want the block printed before the error", stdout)
	}
}

// TestTokenStatusExit1ForADanglingLinkOrADirectory pins exit 1 with the
// block printed first when the token file is a link to nothing or a
// directory, the two unreadable shapes the docs name besides a missing file.
// It matters because the docs promise exit 1 for them and a reader scripts
// on it.
func TestTokenStatusExit1ForADanglingLinkOrADirectory(t *testing.T) {
	for _, shape := range []string{"dangling link", "directory"} {
		t.Run(shape, func(t *testing.T) {
			f, h := tokenRig(t)
			if err := os.Remove(f.tokenFile); err != nil {
				t.Fatal(err)
			}
			if shape == "directory" {
				if err := os.Mkdir(f.tokenFile, 0o700); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Symlink(filepath.Join(f.home, "gone", "server.token"), f.tokenFile); err != nil {
				t.Fatal(err)
			}
			stdout, _, err := f.exec(t, h, "token", "status")
			if err == nil || exitcode.Of(err) != 1 {
				t.Fatalf("err = %v (exit %d), want exit 1", err, exitcode.Of(err))
			}
			if want := "no readable token file at " + f.tokenFile + ": "; !strings.HasPrefix(err.Error(), want) {
				t.Errorf("err = %q, want prefix %q", err, want)
			}
			if !strings.Contains(stdout, "token file   "+f.tokenFile) {
				t.Errorf("stdout = %q, want the block printed before the error", stdout)
			}
		})
	}
}

// TestTokenStatusExit1WhenConfigCannotBeRead pins exit 1 for an unparseable
// config.toml. It matters because the answer may be wrong when the settings
// it reads (TLS) cannot be, and the person must see why.
func TestTokenStatusExit1WhenConfigCannotBeRead(t *testing.T) {
	f, h := tokenRig(t)
	if err := os.MkdirAll(config.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	path := config.Path()
	if err := os.WriteFile(path, []byte("this is = = not toml\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(path) })

	stdout, _, err := f.exec(t, h, "token", "status")
	if err == nil || exitcode.Of(err) != 1 {
		t.Fatalf("err = %v (exit %d), want exit 1", err, exitcode.Of(err))
	}
	if !strings.HasPrefix(err.Error(), "config.toml cannot be read: ") {
		t.Errorf("err = %q", err)
	}
	if !strings.Contains(stdout, "token file   ") {
		t.Errorf("stdout = %q, want the block printed first", stdout)
	}
}

// TestTokenStatusLooseFileIsExit0WithFingerprintNotRead pins that a loose
// file prints, exits 0, shows no fingerprint and is never pinged. It matters
// because serve would refuse the file and the person must be told, not failed.
func TestTokenStatusLooseFileIsExit0WithFingerprintNotRead(t *testing.T) {
	f, h := tokenRig(t)
	if err := os.Chmod(f.tokenFile, 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, _, err := f.exec(t, h, "token", "status")
	if err != nil {
		t.Fatalf("token status on a loose file: %v", err)
	}
	if !strings.Contains(stdout, "fingerprint  not read (the file is loose)\n") || strings.Contains(stdout, tokenfile.Fingerprint(serviceSentinel)) {
		t.Errorf("stdout = %q", stdout)
	}
	if len(f.pingTokens) != 0 {
		t.Error("a loose file was pinged")
	}
}

// TestTokenStatusShortTokenWarnsOnce pins the short-token warning: one
// "warning" row in the block on stdout, and nothing on stderr (#820: the
// block is the one place it is read, as a plan's advice is). It matters
// because rotate is the way out and a doubled line reads as two problems.
func TestTokenStatusShortTokenWarnsOnce(t *testing.T) {
	f, h := tokenRig(t)
	if err := os.WriteFile(f.tokenFile, []byte("short\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err := f.exec(t, h, "token", "status")
	if err != nil {
		t.Fatal(err)
	}
	want := "warning     the token is shorter than 32 characters; wt-model token rotate replaces it with a generated one\n"
	if !strings.Contains(stdout, want) {
		t.Errorf("stdout = %q, want it to contain %q", stdout, want)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing", stderr)
	}
	assertAdviceOnce(t, stdout, stderr, "the token is shorter than 32 characters")
}

// recordTokenDir points the rig's runtime record at a token directory in the
// rig's own home, so a scenario that writes there (add host) never touches
// the package's shared wt-model home.
func recordTokenDir(f *serviceFakes) {
	rec, _, err := f.store.Read()
	if err != nil {
		f.t.Fatal(err)
	}
	rec.TokenDir = filepath.Join(f.home, "tokens")
	if err := f.store.Write(rec); err != nil {
		f.t.Fatal(err)
	}
}

// TestTokenCommandsNeverPrintTheToken runs status and rotate (success, dry
// run, refusal, exit 2), add host, demote-default (refused, dry run) and
// restore-default with a sentinel token and proves neither the old nor the
// new value reaches stdout, stderr or the returned error. It matters because
// an agent's captured output must never hold the secret.
func TestTokenCommandsNeverPrintTheToken(t *testing.T) {
	scenarios := []struct {
		name  string
		setup func(f *serviceFakes)
		args  []string
	}{
		{"status", func(f *serviceFakes) {}, []string{"token", "status"}},
		{"rotate", func(f *serviceFakes) {}, []string{"token", "rotate", "--yes"}},
		{"rotate-dry-run", func(f *serviceFakes) {}, []string{"token", "rotate", "--dry-run"}},
		{"rotate-no-restart", func(f *serviceFakes) {}, []string{"token", "rotate", "--yes", "--no-restart"}},
		{"rotate-refused", func(f *serviceFakes) { _ = os.Remove(f.plist) }, []string{"token", "rotate", "--yes"}},
		{"rotate-exit2", func(f *serviceFakes) { f.onStart = func() {} }, []string{"token", "rotate", "--yes"}},
		{"add-host", recordTokenDir, []string{"token", "add", "host", "--yes"}},
		{"demote-default-refused", recordTokenDir, []string{"token", "demote-default", "--yes"}},
		{"demote-default-dry-run", recordTokenDir, []string{"token", "demote-default", "--dry-run"}},
		{"restore-default", recordTokenDir, []string{"token", "restore-default", "--yes"}},
	}
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			f, h := tokenRig(t)
			f.scan.files[filepath.Join(f.home, ".pi", "agent", "models.json")] = []byte(serviceSentinel)
			sc.setup(f)
			stdout, stderr, err := f.exec(t, h, sc.args...)
			all := []string{stdout, stderr}
			if err != nil {
				all = append(all, err.Error())
			}
			all = append(all, f.calls...)
			all = append(all, f.questions...)
			newTok := readToken(t, f)
			for _, s := range all {
				if strings.Contains(s, serviceSentinel) {
					t.Fatalf("the old token reached %q", s)
				}
				if newTok != serviceSentinel && newTok != "" && strings.Contains(s, newTok) {
					t.Fatalf("the new token reached %q", s)
				}
			}
		})
	}
}

// TestTokenHelpIsComplete pins the help of status, rotate, demote-default and
// restore-default: an exit-code table naming 0 to 3 and examples with
// --dry-run before --yes, and demote-default's exit-3 row saying a declined
// repoint is exit 1. It matters because the help is where the exit codes are
// written for a person.
func TestTokenHelpIsComplete(t *testing.T) {
	h := testHost()
	asWTModel(t)
	root := rootCmdWith(fakeDeps, h)
	for _, name := range []string{"status", "rotate", "demote-default", "restore-default"} {
		c, _, err := root.Find([]string{"token", name})
		if err != nil || c == nil || c.Name() != name {
			t.Fatalf("token %s not found: %v", name, err)
		}
		if c.Short == "" || !strings.Contains(c.Long, "Exit codes") {
			t.Errorf("%s: Short/Long incomplete:\n%s", name, c.Long)
		}
		table := c.Long[strings.Index(c.Long, "Exit codes"):]
		for _, code := range []string{"  0  ", "  1  ", "  2  ", "  3  "} {
			if !strings.Contains(table, code) {
				t.Errorf("%s: exit-code table lacks %q", name, code)
			}
		}
	}
	rot, _, _ := root.Find([]string{"token", "rotate"})
	dry, yes := strings.Index(rot.Example, "--dry-run"), strings.Index(rot.Example, "--yes")
	if dry < 0 || yes < 0 || dry > yes {
		t.Errorf("rotate Example = %q, want --dry-run before --yes", rot.Example)
	}
	stat, _, _ := root.Find([]string{"token", "status"})
	if !strings.Contains(stat.Example, "token status") {
		t.Errorf("status Example = %q", stat.Example)
	}
	// A declined config repoint refuses (exit 1); the exit-3 row must not
	// claim every declined question.
	dem, _, _ := root.Find([]string{"token", "demote-default"})
	if row := exitRow(dem.Long, "3"); !strings.Contains(row, "repoint") || !strings.Contains(row, "exit 1") {
		t.Errorf("demote-default exit-3 row = %q, want it to say a declined repoint is exit 1", row)
	}
	for _, name := range []string{"demote-default", "restore-default"} {
		c, _, _ := root.Find([]string{"token", name})
		dry, yes := strings.Index(c.Example, "--dry-run"), strings.Index(c.Example, "--yes")
		if dry < 0 || yes < 0 || dry > yes {
			t.Errorf("%s Example = %q, want --dry-run before --yes", name, c.Example)
		}
	}
}

// exitRow is the text of one exit code's row (with its continuation lines) in
// a help's "Exit codes" table, empty when the code has none.
func exitRow(long, code string) string {
	i := strings.Index(long, "Exit codes")
	if i < 0 {
		return ""
	}
	lines := strings.Split(long[i:], "\n")
	var row []string
	for _, l := range lines {
		switch {
		case strings.HasPrefix(l, "  "+code+"  "):
			row = append(row, l)
		case len(row) > 0 && strings.HasPrefix(l, "     "):
			row = append(row, l)
		case len(row) > 0:
			return strings.Join(row, " ")
		}
	}
	return strings.Join(row, " ")
}
