package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/wt/internal/modelmode"
	"github.com/ohanaverse/wt/internal/modelping"
	"github.com/ohanaverse/wt/internal/tokenfile"
)

// TestTokenSentinelNeverLeaksAcrossAllTokenCommands runs every wt-model token
// command, in success and failure shapes, with one recognisable token and
// asserts that value is in no stdout, stderr, error, or recorded ssh argv
// (the real run's and `ssh -G`'s, with and without --ssh-config) or
// environment; it is found only on the fake remote's stdin. Why: this is the
// central invariant of #790 (only a fingerprint is ever shown); each command
// has its own test, this one catches a command that starts echoing a value.
// The wt side (`wt token import`) is pinned in cmd/wt-session
// (TestTokenImportNeverPrintsTheToken).
func TestTokenSentinelNeverLeaksAcrossAllTokenCommands(t *testing.T) {
	type run struct {
		name   string
		script remoteScript
		args   []string
		wait   error
	}
	echo := func(out io.Writer, in *recordedStdin) {
		fmt.Fprintln(out, modelmode.ImportHandshakeLine)
		<-in.closed
		fmt.Fprintln(out, "got "+in.String())
	}
	runs := []run{
		{"copy-to ok", importsAfterReady(nil, "wt: token imported: fingerprint 1"), []string{"--yes"}, nil},
		{"copy-to remote echoes the token", echo, []string{"--yes"}, errors.New("exit status 1")},
		{"copy-to remote prints the token in a banner", importsAfterReady([]string{"banner " + copyTok}, "done"), []string{"--yes"}, nil},
		{"copy-to dry run", importsAfterReady(nil), []string{"--dry-run"}, nil},
		{"copy-to never ready, token in what it said", func(out io.Writer, in *recordedStdin) { fmt.Fprintln(out, "no "+copyTok); <-in.closed }, []string{"--yes"}, nil},
		{"copy-to --ssh-config ok", importsAfterReady(nil, "done"), []string{"--yes", "--ssh-config", sshConfigFile(t, 0o600)}, nil},
		{"copy-to --ssh-config dry run", importsAfterReady(nil), []string{"--dry-run", "--ssh-config", sshConfigFile(t, 0o600)}, nil},
		{"copy-to --ssh-config remote fails", echo, []string{"--yes", "--ssh-config", sshConfigFile(t, 0o600)}, errors.New("exit status 1")},
		{"copy-to --ssh-config refused", importsAfterReady(nil), []string{"--yes", "--ssh-config", sshConfigFile(t, 0o622)}, nil},
	}
	for _, r := range runs {
		f := &fakeSSH{known: true, script: r.script, waitErr: r.wait, target: sshTarget{HostName: "client.example", User: "me", Port: "22", KnownHosts: "/vm/known_hosts"}}
		h := copyHost(t, f, "127.0.0.1:8787")
		h.sshHandshakeTimeout = 100 * time.Millisecond
		out, errOut, err := execWTModel(t, h, append([]string{"token", "copy-to"}, append(r.args, "client.example")...)...)
		text := out + errOut
		if err != nil {
			text += err.Error()
		}
		for _, a := range append(f.argvs, f.resolveArgvs...) {
			text += strings.Join(a, " ")
		}
		for _, env := range f.envs {
			text += strings.Join(env, "\n")
		}
		if strings.Contains(text, copyTok) {
			t.Errorf("%s: the token appears in stdout, stderr, the error, ssh's argv or the environment", r.name)
		}
	}
}

// tokenServiceHost adapts PR 2's tokenRig (serviceFakes + host over a managed
// plist, a real token file and fake seams) to this test: it rewrites the
// rig's token file to hold token and returns the host execWTModel runs against
// and the file's path. Why its own helper: tokenRig is the shape every status
// and rotate test already starts from, and this test must not change it.
func tokenServiceHost(t *testing.T, token string) (*host, string) {
	t.Helper()
	f, h := tokenRig(t)
	if err := os.WriteFile(f.tokenFile, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return h, f.tokenFile
}

// TestTokenSentinelStatusAndRotateShowOnlyAFingerprint is the other half: PR 2's
// `token status` and `token rotate --dry-run` over a token file that holds
// copyTok print the fingerprint and never the token.
func TestTokenSentinelStatusAndRotateShowOnlyAFingerprint(t *testing.T) {
	for _, args := range [][]string{
		{"token", "status"},
		{"token", "status", "--scan-transcripts"},
		{"token", "rotate", "--dry-run"},
	} {
		h, tokPath := tokenServiceHost(t, copyTok)
		out, errOut, err := execWTModel(t, h, args...)
		text := out + errOut
		if err != nil {
			text += err.Error()
		}
		if strings.Contains(text, copyTok) {
			t.Errorf("%v: the token appears in the output", args)
		}
		if args[1] == "status" && !strings.Contains(text, tokenfile.Fingerprint(copyTok)) {
			t.Errorf("%v: no fingerprint:\n%s", args, text)
		}
		if got, _ := os.ReadFile(tokPath); string(got) != copyTok+"\n" {
			t.Errorf("%v: the token file changed (a dry run and a status write nothing)", args)
		}
	}
}

// TestTokenSentinelNamedTokenCommandsShowOnlyFingerprints runs add (accepted,
// never accepted, refused), status, rotate --name (dry run, done, refused) and revoke (declined, done, still accepted)
// on a named token, and add host, demote-default (dry run, done), revoke host
// (refused while demoted), copy-to --name host (refused) and restore-default
// (dry run, done), and asserts neither the default's sentinel value, the
// generated named values nor the host value appears in any stdout, stderr,
// error or question. Why:
// the central invariant of #790 extends to every name: only a fingerprint is
// ever shown, and a named value leaves the host only through copy-to --name.
func TestTokenSentinelNamedTokenCommandsShowOnlyFingerprints(t *testing.T) {
	f, h, dir := namedRig(t, "0.0.0.0:8787")
	var texts []string
	run := func(args ...string) {
		out, errOut, err := f.exec(t, h, args...)
		s := out + errOut + strings.Join(f.questions, "\n")
		if err != nil {
			s += err.Error()
		}
		texts = append(texts, s)
	}
	f.answer = true
	run("token", "add", "peer", "--header-mode")
	named, err := tokenfile.ReadNamed(dir, "peer")
	if err != nil {
		t.Fatal(err)
	}
	run("token", "status")
	run("token", "rotate", "--name", "peer", "--dry-run")
	run("token", "rotate", "--name", "peer")
	rotated, _ := tokenfile.ReadNamed(dir, "peer")
	run("token", "rotate", "--name", "default")
	run("token", "add", "fenced", "--local-only")
	fenced, err := tokenfile.ReadNamed(dir, "fenced")
	if err != nil {
		t.Fatal(err)
	}
	run("token", "add", "fenced")
	run("token", "rotate", "--name", "fenced")
	fencedNew, _ := tokenfile.ReadNamed(dir, "fenced")
	run("token", "status")
	run("token", "revoke", "fenced")
	f.pingFor = func(string) (modelping.Kind, error) { return modelping.KindUnauthorized, errors.New("unauthorized") }
	run("token", "add", "stuck")
	stuck, _ := tokenfile.ReadNamed(dir, "stuck")
	run("token", "add", "stuck")
	run("token", "add", "default")
	f.answer = false
	run("token", "revoke", "peer")
	f.answer = true
	f.pingFor = func(string) (modelping.Kind, error) { return modelping.KindNone, nil }
	run("token", "revoke", "peer")

	// The host token and the demotion of default.
	f.pingFor = func(tok string) (modelping.Kind, error) {
		if s, err := tokenfile.LoadStore(f.tokenFile, dir); err == nil {
			if _, ok := s.Match(tok); ok {
				return modelping.KindNone, nil
			}
		}
		return modelping.KindUnauthorized, errors.New("unauthorized")
	}
	f.grantsFor = storeGrants(f, dir)
	run("token", "add", "host")
	hostVal, err := tokenfile.ReadNamed(dir, tokenfile.HostName)
	if err != nil {
		t.Fatal(err)
	}
	run("token", "status")
	run("token", "demote-default", "--dry-run")
	run("token", "demote-default", "--yes")
	if _, present, _ := tokenfile.ReadDefaultGrants(dir); !present {
		t.Fatalf("demote-default did not write the [default] table:\n%s", texts[len(texts)-1])
	}
	run("token", "status")
	run("token", "revoke", "host", "--yes")
	run("token", "copy-to", "--yes", "--name", "host", "client.example")
	run("token", "restore-default", "--dry-run")
	run("token", "restore-default", "--yes")
	for i, s := range texts {
		for _, secret := range []string{serviceSentinel, named, stuck, rotated, hostVal, fenced, fencedNew} {
			if secret != "" && strings.Contains(s, secret) {
				t.Errorf("run %d printed a token value:\n%s", i, s)
			}
		}
	}
}
