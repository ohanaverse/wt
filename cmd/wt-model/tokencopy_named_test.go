package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/cli"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tokenfile"
)

// namedCopyTok is the value of the named token the copy-to tests send; at
// least tokenfile.MinLength characters.
const namedCopyTok = "named-copy-token-0123456789-abcdefghij"

// namedCopyRig seeds a scratch wt-model home holding one named token ("peer")
// in its default token directory, where a copy-to run with no server record
// looks.
func namedCopyRig(t *testing.T) {
	t.Helper()
	seedConfig(t, false)
	dir := filepath.Join(config.ModelHome(), "tokens")
	if _, err := tokenfile.Add(dir, "peer", namedCopyTok, tokenfile.Grants{}, time.Now()); err != nil {
		t.Fatal(err)
	}
}

// TestCopyToNameSendsTheNamedValue pins that --name sends the named token's
// value, not the token file's, with the named fingerprint in the plan and the
// token label, and that neither the sent value nor the default appears in an
// output. It matters because the point of a named token is that the peer holds
// it and not the shared one.
func TestCopyToNameSendsTheNamedValue(t *testing.T) {
	namedCopyRig(t)
	f := &fakeSSH{known: true, script: importsAfterReady(nil, "wt: token imported: fingerprint 22222222")}
	out, errOut, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), "token", "copy-to", "--yes", "--name", "peer", "client.example")
	if err != nil {
		t.Fatalf("err = %v\n%s%s", err, out, errOut)
	}
	if got := f.in.String(); got != namedCopyTok+"\n" {
		t.Errorf("the remote's stdin did not receive exactly the named token and a newline")
	}
	for _, want := range []string{"token        peer", tokenfile.Fingerprint(namedCopyTok), filepath.Join("tokens", "peer")} {
		if !strings.Contains(out, want) {
			t.Errorf("plan lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out+errOut, namedCopyTok) || strings.Contains(out+errOut, copyTok) {
		t.Error("a token value reached an output")
	}
	if strings.Contains(out, "warning      this is the token file's token") {
		t.Error("an explicit --name drew the default-token warning")
	}
}

// TestCopyToNameRefusals pins that --name default (send it without --name), an
// invalid name, an unknown name and an empty --name are exit 1 with nothing
// sent. It matters because a wrong name must never fall back to the shared
// token.
func TestCopyToNameRefusals(t *testing.T) {
	namedCopyRig(t)
	for _, name := range []string{"default", "Bad_Name", "nobody", ""} {
		f := &fakeSSH{known: true, script: importsAfterReady(nil, "done")}
		_, _, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), "token", "copy-to", "--yes", "--name", name, "client.example")
		if exitcode.Of(err) != 1 || f.started != 0 || f.in.String() != "" {
			t.Errorf("--name %q: exit %d, started %d, sent %d bytes; want exit 1 and nothing sent", name, exitcode.Of(err), f.started, len(f.in.String()))
		}
	}
}

// TestCopyToWithoutNameWarnsWhileNamedTokensExist pins the warning of spec 4.3:
// with no --name and named tokens present, the plan says the token file's token
// is header-mode and admin and the question names the shared default; --yes
// skips the question, a no or no terminal is exit 3 with nothing sent, and with
// no named token there is no warning at all. It matters because handing a peer
// the shared token is the exposure named tokens exist to remove.
func TestCopyToWithoutNameWarnsWhileNamedTokensExist(t *testing.T) {
	namedCopyRig(t)
	f := &fakeSSH{known: true, script: importsAfterReady(nil, "done")}
	h := copyHost(t, f, "0.0.0.0:8787")
	var asked []string
	h.confirmChange = func(q string) (bool, error) { asked = append(asked, q); return false, nil }
	out, _, err := execWTModel(t, h, "token", "copy-to", "client.example")
	if exitcode.Of(err) != cli.ExitApprovalMissing || f.started != 0 {
		t.Fatalf("declined: exit %d, started %d; want 3 and nothing sent", exitcode.Of(err), f.started)
	}
	if !strings.Contains(out, "header-mode and admin") || len(asked) != 1 || !strings.Contains(asked[0], "shared default token") {
		t.Errorf("warning or question missing: asked %q\n%s", asked, out)
	}
	h.confirmChange = func(string) (bool, error) { return false, cli.ErrNoTerminal }
	if _, _, err := execWTModel(t, h, "token", "copy-to", "client.example"); exitcode.Of(err) != cli.ExitApprovalMissing {
		t.Errorf("no terminal: exit %d, want 3", exitcode.Of(err))
	}
	asked = nil
	if _, _, err := execWTModel(t, h, "token", "copy-to", "--yes", "client.example"); err != nil || len(asked) != 0 {
		t.Errorf("--yes: err %v, asked %q; want it sent without a question", err, asked)
	}
	if f.in.String() != copyTok+"\n" {
		t.Error("--yes did not send the token file's token")
	}

	// No named token: no warning, the ordinary question.
	seedConfig(t, false)
	f2 := &fakeSSH{known: true, script: importsAfterReady(nil, "done")}
	h2 := copyHost(t, f2, "0.0.0.0:8787")
	var q2 []string
	h2.confirmChange = func(q string) (bool, error) { q2 = append(q2, q); return true, nil }
	out, _, err = execWTModel(t, h2, "token", "copy-to", "client.example")
	if err != nil || strings.Contains(out, "header-mode and admin") || len(q2) != 1 || strings.Contains(q2[0], "shared default token") {
		t.Errorf("no named tokens: err %v, question %q, out:\n%s", err, q2, out)
	}
}

// TestCopyToRerunHintKeepsTheName pins that the rerun the remote-failure message
// prints carries --name, so following it sends the same token and never falls
// back to the token file's. It matters because the fallback would hand a peer
// the shared token.
func TestCopyToRerunHintKeepsTheName(t *testing.T) {
	got := remoteURLRerun(serverTokenInfo{Listen: "0.0.0.0:8787"}, "", "client.example", "peer")
	if want := "wt-model token copy-to --name peer --url http://THIS-HOST:8787 client.example"; got != want {
		t.Errorf("rerun = %q, want %q", got, want)
	}
	if got := remoteURLRerun(serverTokenInfo{Listen: "0.0.0.0:8787"}, "", "client.example", ""); strings.Contains(got, "--name") {
		t.Errorf("an unnamed rerun names a token: %q", got)
	}
}

// TestCopyToNameKeepsTheDefaultTokenOutOfSshsEnvironment pins that sending a
// named token strips BOTH values from ssh's inherited environment: a host agent
// that holds the shared token in a variable a SendEnv line forwards must not
// leak it ahead of the handshake to a peer that was only meant to get its own.
func TestCopyToNameKeepsTheDefaultTokenOutOfSshsEnvironment(t *testing.T) {
	namedCopyRig(t)
	t.Setenv("ANTHROPIC_AUTH_TOKEN", copyTok)
	t.Setenv("WT_NAMED_COPY", "x-"+namedCopyTok)
	f := &fakeSSH{known: true, script: importsAfterReady(nil, "done")}
	if _, _, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), "token", "copy-to", "--yes", "--name", "peer", "client.example"); err != nil {
		t.Fatal(err)
	}
	for _, env := range f.envs {
		for _, e := range env {
			if strings.Contains(e, copyTok) || strings.Contains(e, namedCopyTok) {
				t.Fatalf("ssh inherited an environment entry holding a token: %s", strings.SplitN(e, "=", 2)[0])
			}
		}
	}
}

// TestCopyToNameRefusesATokenTheServerWouldReject pins that --name checks what
// the server would: a token directory group or other can write, and a file whose
// value equals the token file's, are refused with the reason and nothing sent.
// It matters because the peer would otherwise get a token that answers 401 with
// no hint at copy time.
func TestCopyToNameRefusesATokenTheServerWouldReject(t *testing.T) {
	namedCopyRig(t)
	dir := filepath.Join(config.ModelHome(), "tokens")
	f := &fakeSSH{known: true, script: importsAfterReady(nil, "done")}
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	_, _, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), "token", "copy-to", "--yes", "--name", "peer", "client.example")
	if exitcode.Of(err) != 1 || f.started != 0 || !strings.Contains(err.Error(), "not trusted") {
		t.Errorf("untrusted directory: err %v, started %d; want exit 1 naming the directory", err, f.started)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// A named file holding the token file's own value is the server's duplicate loser.
	h := copyHost(t, f, "0.0.0.0:8787")
	if err := os.WriteFile(filepath.Join(dir, "dup"), []byte(copyTok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err = execWTModel(t, h, "token", "copy-to", "--yes", "--name", "dup", "client.example")
	if exitcode.Of(err) != 1 || f.started != 0 {
		t.Errorf("duplicate of the token file: err %v, started %d; want exit 1 and nothing sent", err, f.started)
	}
}

// TestCopyToNameRerunNamesTheTokenAtTheCallSite pins the remote-failure message
// itself: with --name and no stored url on the client, the printed rerun carries
// --name, so following it sends the same token. It matters because the fallback
// would hand a peer the shared token.
func TestCopyToNameRerunNamesTheTokenAtTheCallSite(t *testing.T) {
	namedCopyRig(t)
	f := &fakeSSH{known: true, waitErr: errors.New("exit status 1"), script: importsAfterReady(nil, "wt: no model server url is stored here; pass --url URL; nothing was changed")}
	_, _, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), "token", "copy-to", "--yes", "--name", "peer", "client.example")
	if err == nil || exitcode.Of(err) != 2 || !strings.Contains(err.Error(), "copy-to --name peer --url") {
		t.Fatalf("err = %v, want a rerun that names --name peer", err)
	}
}

// TestCopyToWithoutNameSendsDefaultWhileAHostTokenExists pins that copy-to
// with no --name still sends the token file's (default) value when the
// host-only token exists in the token directory, never the host's: the host
// token is this machine's own credential and must not leave it through the
// default path (#853).
func TestCopyToWithoutNameSendsDefaultWhileAHostTokenExists(t *testing.T) {
	const hostTok = "host-only-token-0123456789-abcdefghijk"
	seedConfig(t, false)
	dir := filepath.Join(config.ModelHome(), "tokens")
	if _, err := tokenfile.Add(dir, tokenfile.HostName, hostTok, tokenfile.HostGrants(), time.Now()); err != nil {
		t.Fatal(err)
	}
	f := &fakeSSH{known: true, script: importsAfterReady(nil, "done")}
	out, errOut, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), "token", "copy-to", "--yes", "client.example")
	if err != nil {
		t.Fatalf("err = %v\n%s%s", err, out, errOut)
	}
	if f.in.String() != copyTok+"\n" {
		t.Errorf("the remote's stdin did not receive exactly the token file's token")
	}
	if strings.Contains(f.in.String(), hostTok) || strings.Contains(out+errOut, hostTok) {
		t.Error("the host token was sent or printed")
	}
}

// TestCopyToWithoutNameAsksNoSharedTokenQuestionForTheHostTokenAlone pins that
// a host token is not a peer token: with only it in the directory, copy-to
// with no --name asks the ordinary question, not the shared-default one. It
// matters because no peer token exists to send instead, so the warning would
// only mislead.
func TestCopyToWithoutNameAsksNoSharedTokenQuestionForTheHostTokenAlone(t *testing.T) {
	seedConfig(t, false)
	dir := filepath.Join(config.ModelHome(), "tokens")
	if _, err := tokenfile.Add(dir, tokenfile.HostName, "host-only-token-0123456789-abcdefghijk", tokenfile.HostGrants(), time.Now()); err != nil {
		t.Fatal(err)
	}
	f := &fakeSSH{known: true, script: importsAfterReady(nil, "done")}
	h := copyHost(t, f, "0.0.0.0:8787")
	var asked []string
	h.confirmChange = func(q string) (bool, error) { asked = append(asked, q); return true, nil }
	out, _, err := execWTModel(t, h, "token", "copy-to", "client.example")
	if err != nil || len(asked) != 1 || strings.Contains(asked[0], "shared default token") || strings.Contains(out, "header-mode and admin") {
		t.Errorf("err %v, questions %q, out:\n%s; want the ordinary question and no warning", err, asked, out)
	}
}

// TestCopyToNameHostIsRefused pins that copy-to --name host is exit 1 saying
// the host token never leaves this host, with nothing started or sent and no
// value shown. It matters because the host token holds every grant for this
// machine's own clients; a peer gets a named token of its own.
func TestCopyToNameHostIsRefused(t *testing.T) {
	const hostTok = "host-only-token-0123456789-abcdefghijk"
	namedCopyRig(t)
	dir := filepath.Join(config.ModelHome(), "tokens")
	if _, err := tokenfile.Add(dir, tokenfile.HostName, hostTok, tokenfile.HostGrants(), time.Now()); err != nil {
		t.Fatal(err)
	}
	f := &fakeSSH{known: true, script: importsAfterReady(nil, "done")}
	out, errOut, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), "token", "copy-to", "--yes", "--name", tokenfile.HostName, "client.example")
	if exitcode.Of(err) != 1 || f.started != 0 || f.in.String() != "" || err == nil || !strings.Contains(err.Error(), "never leaves this host") {
		t.Fatalf("exit %d err %v started %d; want exit 1 saying the host token never leaves this host, nothing sent", exitcode.Of(err), err, f.started)
	}
	if strings.Contains(out+errOut+err.Error(), hostTok) {
		t.Error("the host token's value reached an output")
	}
}

// TestCopyToKeepsTheHostTokenOutOfSshsEnvironment pins that the host token's
// value (found the way the host's own clients find it) is stripped from ssh's
// inherited environment on both paths, sending default and sending a named
// token. It matters because a host session started on the host token holds it
// in a variable a SendEnv line could forward ahead of the handshake.
func TestCopyToKeepsTheHostTokenOutOfSshsEnvironment(t *testing.T) {
	const hostTok = "host-only-token-0123456789-abcdefghijk"
	for _, args := range [][]string{
		{"token", "copy-to", "--yes", "client.example"},
		{"token", "copy-to", "--yes", "--name", "peer", "client.example"},
	} {
		t.Run(strings.Join(args[2:len(args)-1], " "), func(t *testing.T) {
			namedCopyRig(t)
			dir := filepath.Join(config.ModelHome(), "tokens")
			if _, err := tokenfile.Add(dir, tokenfile.HostName, hostTok, tokenfile.HostGrants(), time.Now()); err != nil {
				t.Fatal(err)
			}
			t.Setenv("ANTHROPIC_CUSTOM_HEADERS", "x-wt-token: "+hostTok)
			f := &fakeSSH{known: true, script: importsAfterReady(nil, "done")}
			if _, _, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), args...); err != nil {
				t.Fatal(err)
			}
			if f.started == 0 {
				t.Fatal("ssh never started")
			}
			for _, env := range f.envs {
				for _, e := range env {
					if strings.Contains(e, hostTok) {
						t.Fatalf("ssh inherited an environment entry holding the host token: %s", strings.SplitN(e, "=", 2)[0])
					}
				}
			}
		})
	}
}
