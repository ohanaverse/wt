package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ohanaverse/wt/internal/cli"
	"github.com/ohanaverse/wt/internal/exitcode"
	"github.com/ohanaverse/wt/internal/modelapi"
	"github.com/ohanaverse/wt/internal/modelping"
	"github.com/ohanaverse/wt/internal/tokenfile"
)

// namedRig is the token rig with a scratch token directory named in the
// runtime record (as a serve that watches it would write) and a Ping that
// answers like a server reading that directory: a token in it, or the token
// file's own, is accepted; any other is a 401.
func namedRig(t *testing.T, listen string) (*serviceFakes, *host, string) {
	t.Helper()
	f, h := tokenRig(t)
	dir := filepath.Join(t.TempDir(), "tokens")
	rec, _, err := f.store.Read()
	if err != nil {
		t.Fatal(err)
	}
	rec.TokenDir = dir
	if listen != "" {
		rec.Listen = listen
	}
	if err := f.store.Write(rec); err != nil {
		t.Fatal(err)
	}
	f.pingFor = func(tok string) (modelping.Kind, error) {
		if s, err := tokenfile.LoadStore(f.tokenFile, dir); err == nil {
			if _, ok := s.Match(tok); ok {
				return modelping.KindNone, nil
			}
		}
		return modelping.KindUnauthorized, errors.New("unauthorized")
	}
	return f, h, dir
}

// exitCodeOf is the process exit code an error maps to, 0 for nil: the tests
// below judge commands by it, as the spec's exit-code tables do.
func exitCodeOf(err error) int {
	if err == nil {
		return 0
	}
	return exitcode.Of(err)
}

// TestTokenAddWritesTheTokenAndConfirms pins the whole add path: the token and
// index entry land with the asked grants, the server (emulated) accepts the
// new value, and neither stream shows more than the name, fingerprint and
// grants. It matters because add is the command that makes the credential a
// peer will hold, and the value must leave only through copy-to.
func TestTokenAddWritesTheTokenAndConfirms(t *testing.T) {
	f, h, dir := namedRig(t, "")
	stdout, stderr, err := f.exec(t, h, "token", "add", "vm-build", "--header-mode")
	if err != nil {
		t.Fatalf("token add: %v (stderr %q)", err, stderr)
	}
	tok, rerr := tokenfile.ReadNamed(dir, "vm-build")
	if rerr != nil {
		t.Fatal(rerr)
	}
	s, lerr := tokenfile.LoadStore(f.tokenFile, dir)
	if lerr != nil {
		t.Fatal(lerr)
	}
	e, ok := s.Match(tok)
	if !ok || e.Name != "vm-build" || !e.HeaderMode || e.Admin {
		t.Fatalf("stored entry = %+v ok %v, want vm-build header_mode only", e, ok)
	}
	fp := tokenfile.Fingerprint(tok)
	for _, want := range []string{"vm-build", fp, "header_mode=yes admin=no", "accepts it"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout+stderr, tok) {
		t.Error("the new token value reached an output")
	}
	if len(f.questions) != 0 {
		t.Errorf("a loopback add asked %q", f.questions)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("token dir = %v %v, want mode 0700", fi, err)
	}
}

// TestTokenAddDryRunCreatesNothing pins that --dry-run says what it would do
// and creates neither the directory nor a file, asks nothing, and pings
// nothing. It matters because the dry run is the first command people try.
func TestTokenAddDryRunCreatesNothing(t *testing.T) {
	f, h, dir := namedRig(t, "0.0.0.0:8787")
	stdout, _, err := f.exec(t, h, "token", "add", "ci", "--header-mode", "--dry-run")
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if !strings.Contains(stdout, "nothing was created") {
		t.Errorf("stdout = %q", stdout)
	}
	if _, serr := os.Stat(dir); !os.IsNotExist(serr) {
		t.Errorf("a dry run created %s (%v)", dir, serr)
	}
	if len(f.questions) != 0 || len(f.pingTokens) != 0 {
		t.Errorf("dry run asked %q or pinged %d times", f.questions, len(f.pingTokens))
	}
}

// TestTokenAddHeaderModeBeyondLoopbackAsks pins the question of spec 11: with
// the server on a non-loopback address a --header-mode add asks first, --yes
// answers, a no or a missing terminal is exit 3 with nothing written, and an
// add without --header-mode never asks. It matters because header mode lets a
// peer send a Claude login through the gateway.
func TestTokenAddHeaderModeBeyondLoopbackAsks(t *testing.T) {
	f, h, dir := namedRig(t, "0.0.0.0:8787")

	f.answer = false
	_, _, err := f.exec(t, h, "token", "add", "ci", "--header-mode")
	if exitCodeOf(err) != cli.ExitApprovalMissing || len(f.questions) != 1 {
		t.Fatalf("declined: exit %d, questions %q; want exit 3 after one question", exitCodeOf(err), f.questions)
	}
	f.answerErr = cli.ErrNoTerminal
	_, _, err = f.exec(t, h, "token", "add", "ci", "--header-mode")
	if exitCodeOf(err) != cli.ExitApprovalMissing {
		t.Fatalf("no terminal: exit %d, want 3", exitCodeOf(err))
	}
	if _, serr := os.Stat(dir); !os.IsNotExist(serr) {
		t.Fatalf("a refused add created %s", dir)
	}

	f.questions, f.answerErr = nil, nil
	if _, _, err := f.exec(t, h, "token", "add", "ci", "--header-mode", "--yes"); err != nil {
		t.Fatalf("--yes: %v", err)
	}
	if _, _, err := f.exec(t, h, "token", "add", "plain"); err != nil || len(f.questions) != 0 {
		t.Fatalf("add without --header-mode: err %v, questions %q; want none", err, f.questions)
	}
}

// TestTokenAddRefusals pins what add will not do: a bad or reserved name, a
// name that already has a token, and a malformed index.toml (a rewrite would
// drop other tokens' grants). Each is exit 1 with the directory unchanged. It
// matters because a refused add must never leave a half-made credential.
func TestTokenAddRefusals(t *testing.T) {
	f, h, dir := namedRig(t, "")
	for _, name := range []string{"default", "Bad_Name", "1abc", strings.Repeat("a", 33)} {
		if _, _, err := f.exec(t, h, "token", "add", name); exitCodeOf(err) != 1 {
			t.Errorf("add %q: exit %d, want 1", name, exitCodeOf(err))
		}
	}
	if _, _, err := f.exec(t, h, "token", "add", "once"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.exec(t, h, "token", "add", "once"); exitCodeOf(err) != 1 {
		t.Errorf("second add of the same name: exit %d, want 1", exitCodeOf(err))
	}
	if err := os.WriteFile(filepath.Join(dir, "index.toml"), []byte("not = [valid"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.exec(t, h, "token", "add", "twice"); exitCodeOf(err) != 1 {
		t.Errorf("add with a malformed index: exit %d, want 1", exitCodeOf(err))
	}
	if _, rerr := tokenfile.ReadNamed(dir, "twice"); !errors.Is(rerr, tokenfile.ErrNotFound) {
		t.Errorf("a refused add left a token file (%v)", rerr)
	}
}

// TestTokenAddPollOutcomes pins the confirmation: a server that never accepts
// the value is exit 2 after the deadline on the fake clock (the file stays), and
// a server that is not running is exit 0 with a "not reachable" note. It
// matters because a token the server will not take is the one failure the
// write cannot show.
func TestTokenAddPollOutcomes(t *testing.T) {
	f, h, dir := namedRig(t, "")
	f.pingFor = func(string) (modelping.Kind, error) { return modelping.KindUnauthorized, errors.New("unauthorized") }
	before := f.now
	_, _, err := f.exec(t, h, "token", "add", "stuck")
	if exitCodeOf(err) != 2 {
		t.Fatalf("never accepted: exit %d, want 2 (err %v)", exitCodeOf(err), err)
	}
	if waited := f.now.Sub(before); waited < tokenPollDeadline {
		t.Errorf("gave up after %s, want at least %s", waited, tokenPollDeadline)
	}
	if _, rerr := tokenfile.ReadNamed(dir, "stuck"); rerr != nil {
		t.Errorf("the written token was removed after the failed poll: %v", rerr)
	}

	f.pingFor = func(string) (modelping.Kind, error) {
		return modelping.KindUnreachable, errors.New("connection refused")
	}
	stdout, _, err := f.exec(t, h, "token", "add", "offline")
	if err != nil || !strings.Contains(stdout, "not reachable") {
		t.Fatalf("server down: err %v, stdout %q; want exit 0 and a not-reachable note", err, stdout)
	}
}

// TestTokenRevokeRemovesAndConfirms pins revoke end to end: it asks (naming
// the live sessions' state), removes the entry and file, polls with the old
// value until the server refuses it, and leaves other tokens valid; --yes skips
// the question, a no or no terminal is exit 3 with the token intact. It matters
// because revoke is how a peer's access ends.
func TestTokenRevokeRemovesAndConfirms(t *testing.T) {
	f, h, dir := namedRig(t, "")
	for _, n := range []string{"a", "b"} {
		if _, _, err := f.exec(t, h, "token", "add", n); err != nil {
			t.Fatal(err)
		}
	}
	tokA, _ := tokenfile.ReadNamed(dir, "a")
	tokB, _ := tokenfile.ReadNamed(dir, "b")

	f.answer = false
	if _, _, err := f.exec(t, h, "token", "revoke", "a"); exitCodeOf(err) != cli.ExitApprovalMissing {
		t.Fatalf("declined: exit %d, want 3", exitCodeOf(err))
	}
	if _, err := tokenfile.ReadNamed(dir, "a"); err != nil {
		t.Fatalf("a declined revoke removed the token: %v", err)
	}

	f.answer, f.pingTokens, f.questions = true, nil, nil
	stdout, stderr, err := f.exec(t, h, "token", "revoke", "a")
	if err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if len(f.questions) != 1 || !strings.Contains(stdout, "refuses it") {
		t.Errorf("questions %q, stdout %q; want one question and 'refuses it'", f.questions, stdout)
	}
	if strings.Contains(stdout+stderr, tokA) || strings.Contains(strings.Join(f.questions, " "), tokA) {
		t.Error("the revoked value reached an output or a question")
	}
	if len(f.pingTokens) == 0 || f.pingTokens[len(f.pingTokens)-1] != tokA {
		t.Errorf("the poll did not use the revoked value")
	}
	if _, err := tokenfile.ReadNamed(dir, "a"); !errors.Is(err, tokenfile.ErrNotFound) {
		t.Errorf("token a still readable after revoke: %v", err)
	}
	if got, _ := tokenfile.ReadNamed(dir, "b"); got != tokB {
		t.Error("revoking a disturbed b")
	}
	if _, _, err := f.exec(t, h, "token", "revoke", "a", "--yes"); exitCodeOf(err) != 1 {
		t.Errorf("revoking an unknown name: exit %d, want 1", exitCodeOf(err))
	}
}

// TestTokenRevokeRefusalsAndTimeout pins that default is refused with a
// pointer to rotate, no terminal and no --yes is exit 3 with the token intact,
// and a server that keeps accepting the old value is exit 2 at the deadline. It
// matters because an unconfirmed revoke must say so rather than report success.
func TestTokenRevokeRefusalsAndTimeout(t *testing.T) {
	f, h, dir := namedRig(t, "")
	if _, _, err := f.exec(t, h, "token", "add", "keep"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.exec(t, h, "token", "revoke", "default", "--yes"); exitCodeOf(err) != 1 || !strings.Contains(err.Error(), "rotate") {
		t.Errorf("revoke default: %v, want exit 1 pointing at rotate", err)
	}
	f.answerErr = cli.ErrNoTerminal
	if _, _, err := f.exec(t, h, "token", "revoke", "keep"); exitCodeOf(err) != cli.ExitApprovalMissing {
		t.Errorf("no terminal: exit %d, want 3", exitCodeOf(err))
	}
	if _, err := tokenfile.ReadNamed(dir, "keep"); err != nil {
		t.Errorf("a refused revoke removed the token: %v", err)
	}
	f.answerErr = nil
	f.pingFor = func(string) (modelping.Kind, error) { return modelping.KindNone, nil }
	if _, _, err := f.exec(t, h, "token", "revoke", "keep", "--yes"); exitCodeOf(err) != 2 {
		t.Errorf("server still accepting: exit %d, want 2", exitCodeOf(err))
	}
}

// TestTokenRevokeFinishesAnInterruptedRevoke pins that revoke can be run again
// after a half-finished one: with only the index entry left it removes it and
// exits 0 instead of calling the name unknown. It matters because the write
// order (entry first, then file) makes this the state a crash leaves.
func TestTokenRevokeFinishesAnInterruptedRevoke(t *testing.T) {
	f, h, dir := namedRig(t, "")
	if _, _, err := f.exec(t, h, "token", "add", "half"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "half")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.exec(t, h, "token", "revoke", "half", "--yes"); err != nil {
		t.Fatalf("finishing a half revoke: %v", err)
	}
	if has, _ := tokenfile.HasEntry(dir, "half"); has {
		t.Error("the index entry survived the second revoke")
	}
}

// TestTokenStatusListsNamedTokens pins the per-name rows: a valid token shows
// its name, fingerprint, grants and the server's answer for that value; a
// rejected file shows its reason and is not pinged; and a degraded directory is
// the first line. It matters because status is how the owner checks which peers
// hold which grants before rotating the default token.
func TestTokenStatusListsNamedTokens(t *testing.T) {
	f, h, dir := namedRig(t, "")
	if _, _, err := f.exec(t, h, "token", "add", "peer", "--admin"); err != nil {
		t.Fatal(err)
	}
	tok, _ := tokenfile.ReadNamed(dir, "peer")
	loose := filepath.Join(dir, "loose")
	if err := os.WriteFile(loose, []byte(strings.Repeat("x", 40)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(loose, 0o644); err != nil {
		t.Fatal(err)
	}
	f.pingTokens = nil
	stdout, stderr, err := f.exec(t, h, "token", "status")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	for _, want := range []string{"named tokens", "peer", tokenfile.Fingerprint(tok), "header_mode=no admin=yes", "the server accepts it", "loose", "rejected"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("status lacks %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout+stderr, tok) {
		t.Error("status printed a token value")
	}
	for _, p := range f.pingTokens {
		if p == strings.Repeat("x", 40) {
			t.Error("a rejected entry was pinged")
		}
	}

	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	stdout, _, _ = f.exec(t, h, "token", "status")
	if !strings.HasPrefix(stdout, "degraded") {
		t.Errorf("a group-writable directory: first line is not the degraded one:\n%s", stdout)
	}
}

// TestStatusShowsDefaultGrants pins that a demoted default prints its real
// grants and the demoted note instead of "always header-mode and admin", and
// that the server's own report is printed when it differs (an older server or
// a pending reload). It matters because the owner reads status to see whether
// the demotion took.
func TestStatusShowsDefaultGrants(t *testing.T) {
	f, h, dir := namedRig(t, "")
	if err := tokenfile.WriteDefaultGrants(dir, &tokenfile.Grants{}); err != nil {
		t.Fatal(err)
	}
	f.pingGrants = &modelapi.TokenGrants{HeaderMode: true, Admin: true}
	stdout, _, err := f.exec(t, h, "token", "status")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	for _, want := range []string{"header_mode=no admin=no", "the token file (demoted)", "server reports header_mode=yes admin=yes"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("status lacks %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "always header-mode and admin") {
		t.Errorf("a demoted default still says always:\n%s", stdout)
	}
}

// TestTokenStatusWithoutNamedTokensSaysSo pins that with no directory the
// status block gains one line saying there are none. It matters because a
// single-token host should see the feature exists without noise.
func TestTokenStatusWithoutNamedTokensSaysSo(t *testing.T) {
	f, h, _ := namedRig(t, "")
	stdout, _, err := f.exec(t, h, "token", "status")
	if err != nil || !strings.Contains(stdout, "named tokens  none in") {
		t.Fatalf("status: err %v, stdout:\n%s", err, stdout)
	}
}

// TestTokenPollsUntilTheServerCatchesUp pins "poll, do not decide on the first
// ping" (spec 4.3) on both commands, on the fake clock: a server that takes the
// new value (or drops the old one) only after a few pings, as a reloader that
// has not yet run would, is confirmed once it does, after the clock moved by the
// poll interval each time, and never earlier than that. It matters because a
// single ping right after the write would report a healthy add as exit 2.
func TestTokenPollsUntilTheServerCatchesUp(t *testing.T) {
	f, h, dir := namedRig(t, "")
	inner := f.pingFor
	n := 0
	f.pingFor = func(tok string) (modelping.Kind, error) {
		n++
		if n <= 3 {
			return modelping.KindUnauthorized, errors.New("unauthorized") // the reloader has not seen the file yet
		}
		return inner(tok)
	}
	before := f.now
	stdout, _, err := f.exec(t, h, "token", "add", "slow")
	if err != nil || !strings.Contains(stdout, "accepts it") {
		t.Fatalf("add against a slow server: err %v\n%s", err, stdout)
	}
	if got := f.now.Sub(before); got < 3*tokenPollEvery {
		t.Errorf("confirmed after %s, want at least three poll intervals", got)
	}

	// Revoke: the server keeps accepting the old value for three more pings.
	tok, _ := tokenfile.ReadNamed(dir, "slow")
	n = 0
	f.pingFor = func(p string) (modelping.Kind, error) {
		n++
		if n <= 3 && p == tok {
			return modelping.KindNone, nil // still has the old token
		}
		return inner(p)
	}
	f.answer = true
	stdout, _, err = f.exec(t, h, "token", "revoke", "slow")
	if err != nil || !strings.Contains(stdout, "refuses it") {
		t.Fatalf("revoke against a slow server: err %v\n%s", err, stdout)
	}
	if n < 4 {
		t.Errorf("revoke decided after %d pings, want it to keep asking until the server refused", n)
	}
}

// TestRevokeAndRotateNameTheSessionsRegisteredUnderTheToken pins what the plan
// says about live client sessions: with a server that reports token names, the
// count registered under exactly this name (or that nothing needs relaunching),
// with one that does not, the total and that any may be the token's, and with
// no sessions, none. It matters because the old wording sent every operator to
// relaunch every session for any token.
func TestRevokeAndRotateNameTheSessionsRegisteredUnderTheToken(t *testing.T) {
	cases := []struct {
		name     string
		sessions map[string]int
		tokens   map[string]int
		want     string
		not      string
	}{
		{"registered under it", map[string]int{"omlx/a": 3}, map[string]int{"peer": 2, "other": 1}, "2 live client session(s) registered under this token", "any may be"},
		{"none under it", map[string]int{"omlx/a": 1}, map[string]int{"other": 1}, "no live client session is registered under this token", "any may be"},
		{"names not reported", map[string]int{"omlx/a": 3}, nil, "this server does not report which token each used", "registered under"},
		{"no sessions", nil, nil, "no client session is live", "registered under"},
	}
	for _, c := range cases {
		for _, verb := range []string{"revoke", "rotate"} {
			t.Run(c.name+"/"+verb, func(t *testing.T) {
				f, h, _ := namedRig(t, "")
				if _, _, err := f.exec(t, h, "token", "add", "peer"); err != nil {
					t.Fatal(err)
				}
				f.sessions, f.sessionTokens = c.sessions, c.tokens
				f.answer = false
				args := []string{"token", verb, "peer"}
				if verb == "rotate" {
					args = []string{"token", "rotate", "--name", "peer"}
				}
				stdout, _, _ := f.exec(t, h, args...)
				if !strings.Contains(stdout, c.want) || strings.Contains(stdout, c.not) {
					t.Errorf("stdout lacks %q or holds %q:\n%s", c.want, c.not, stdout)
				}
			})
		}
	}
}

// TestTokenAddHostForcesBothGrants pins that adding "host" with no flags stores
// both grants in the index and says so. It matters because host is the
// admin-and-header-mode token, and older readers rely on the index row.
func TestTokenAddHostForcesBothGrants(t *testing.T) {
	f, h, dir := namedRig(t, "")
	stdout, stderr, err := f.exec(t, h, "token", "add", "host")
	if err != nil {
		t.Fatalf("token add host: %v (stderr %q)", err, stderr)
	}
	tok, rerr := tokenfile.ReadNamed(dir, "host")
	if rerr != nil {
		t.Fatal(rerr)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "index.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "host") || !strings.Contains(string(raw), "header_mode = true") || !strings.Contains(string(raw), "admin = true") {
		t.Errorf("index.toml lacks both grants for host:\n%s", raw)
	}
	if !strings.Contains(stdout, "header_mode=yes admin=yes") {
		t.Errorf("stdout lacks both grants:\n%s", stdout)
	}
	if strings.Contains(stdout+stderr, tok) {
		t.Error("the new token value reached an output")
	}
}

// TestTokenAddHostRefusesGrantFlags pins that --admin or --header-mode with
// "host" is refused (exit 1) with a message that host always holds both, and
// nothing is created. It matters because a flag implying a choice would
// mislead: host's grants are fixed.
func TestTokenAddHostRefusesGrantFlags(t *testing.T) {
	f, h, dir := namedRig(t, "")
	for _, flag := range []string{"--admin", "--header-mode"} {
		_, _, err := f.exec(t, h, "token", "add", "host", flag)
		if exitCodeOf(err) != 1 {
			t.Fatalf("add host %s: exit %d, want 1", flag, exitCodeOf(err))
		}
		if err == nil || !strings.Contains(err.Error(), "always holds both") {
			t.Errorf("add host %s: message %v does not say host always holds both grants", flag, err)
		}
	}
	if _, serr := os.Stat(dir); !os.IsNotExist(serr) {
		t.Errorf("a refused add created %s", dir)
	}
}

// TestTokenAddHostAsksBeyondLoopback pins that host, which holds header mode,
// gets the beyond-loopback question: no terminal and no --yes is exit 3 with
// nothing written, and --yes goes through. It matters because the grant is as
// sensitive as --header-mode's.
func TestTokenAddHostAsksBeyondLoopback(t *testing.T) {
	f, h, dir := namedRig(t, "0.0.0.0:8787")
	f.answerErr = cli.ErrNoTerminal
	_, _, err := f.exec(t, h, "token", "add", "host")
	if exitCodeOf(err) != cli.ExitApprovalMissing {
		t.Fatalf("no terminal: exit %d, want 3", exitCodeOf(err))
	}
	if _, serr := os.Stat(dir); !os.IsNotExist(serr) {
		t.Fatalf("a refused add created %s", dir)
	}
	f.answerErr = nil
	if _, _, err := f.exec(t, h, "token", "add", "host", "--yes"); err != nil {
		t.Fatalf("--yes: %v", err)
	}
}

// TestListenIsLoopback checks which listen addresses the token commands take
// for loopback: an address that is not surely loopback (empty, unparseable, or
// a spelling of localhost other than the exact word) must still ask before the
// header mode is granted, so each of those reads as false.
func TestListenIsLoopback(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1:8787": true, "[::1]:8787": true, "[::ffff:127.0.0.1]:8787": true, "localhost:8787": true,
		"LocalHost:8787": false, "0.0.0.0:8787": false, ":8787": false, "gpu.example:8787": false, "127.0.0.1": false, "": false,
	} {
		if got := listenIsLoopback(addr); got != want {
			t.Errorf("listenIsLoopback(%q) = %v; want %v", addr, got, want)
		}
	}
}
