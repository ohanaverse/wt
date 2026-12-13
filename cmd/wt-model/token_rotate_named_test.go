package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/cli"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelping"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tokenfile"
)

// TestTokenRotateNameReplacesTheValueAndKeepsGrants pins the whole
// `rotate --name` path: the value changes, the grants stay, the server (the
// emulated one) accepts the new value and refuses the old, no launchd step
// runs, the stale-copy report names the right resend command, and neither
// value reaches an output or a question. It matters because this is how one
// peer's credential is replaced without touching any other client or restarting
// the server.
func TestTokenRotateNameReplacesTheValueAndKeepsGrants(t *testing.T) {
	f, h, dir := namedRig(t, "")
	if _, _, err := f.exec(t, h, "token", "add", "peer", "--admin"); err != nil {
		t.Fatal(err)
	}
	old, _ := tokenfile.ReadNamed(dir, "peer")
	f.answer, f.questions = true, nil

	stdout, stderr, err := f.exec(t, h, "token", "rotate", "--name", "peer")
	if err != nil {
		t.Fatalf("rotate --name: %v\n%s%s", err, stdout, stderr)
	}
	cur, _ := tokenfile.ReadNamed(dir, "peer")
	if cur == "" || cur == old {
		t.Fatal("the token file did not change")
	}
	s, _ := tokenfile.LoadStore(f.tokenFile, dir)
	if e, ok := s.Match(cur); !ok || !e.Admin || e.HeaderMode {
		t.Errorf("new value entry = %+v ok %v, want admin kept", e, ok)
	}
	if _, ok := s.Match(old); ok {
		t.Error("the old value is still valid")
	}
	for _, want := range []string{"rotate token peer", tokenfile.Fingerprint(cur), "accepts the new value", "refuses the old value", "kept", "copy-to HOST --name peer"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout+stderr+strings.Join(f.questions, " "), old) || strings.Contains(stdout+stderr, cur) {
		t.Error("a token value reached an output or a question")
	}
	if m := f.mutations(); len(m) != 0 {
		t.Errorf("a named rotate issued launchd changes: %q", m)
	}
	if len(f.questions) != 1 {
		t.Errorf("questions = %q, want one", f.questions)
	}
}

// TestTokenRotateNameDryRunAndApproval pins that --dry-run shows the plan and
// changes nothing, and that a no, or no terminal without --yes, is exit 3 with
// the value untouched. It matters because rotation ends the old value at once
// for every client holding it.
func TestTokenRotateNameDryRunAndApproval(t *testing.T) {
	f, h, dir := namedRig(t, "")
	if _, _, err := f.exec(t, h, "token", "add", "peer"); err != nil {
		t.Fatal(err)
	}
	before, _ := tokenfile.ReadNamed(dir, "peer")
	f.pingTokens = nil
	stdout, _, err := f.exec(t, h, "token", "rotate", "--name", "peer", "--dry-run")
	if err != nil || !strings.Contains(stdout, "nothing was changed") {
		t.Fatalf("dry run: %v\n%s", err, stdout)
	}
	f.answer = false
	if _, _, err := f.exec(t, h, "token", "rotate", "--name", "peer"); exitCodeOf(err) != cli.ExitApprovalMissing {
		t.Errorf("declined: exit %d, want 3", exitCodeOf(err))
	}
	f.answerErr = cli.ErrNoTerminal
	if _, _, err := f.exec(t, h, "token", "rotate", "--name", "peer"); exitCodeOf(err) != cli.ExitApprovalMissing {
		t.Errorf("no terminal: exit %d, want 3", exitCodeOf(err))
	}
	if after, _ := tokenfile.ReadNamed(dir, "peer"); after != before {
		t.Error("a dry run or a refused rotate changed the value")
	}
	if len(f.pingTokens) != 0 {
		t.Errorf("the server was asked %d times before any change", len(f.pingTokens))
	}
}

// TestTokenRotateNameRefusals pins what is refused with nothing written:
// default (rotated without --name), an invalid or unknown name, --no-restart
// (which does not apply), and a malformed index.toml. It matters because a
// refusal must never leave a half-replaced credential.
func TestTokenRotateNameRefusals(t *testing.T) {
	f, h, dir := namedRig(t, "")
	if _, _, err := f.exec(t, h, "token", "add", "peer"); err != nil {
		t.Fatal(err)
	}
	f.answer = true
	before, _ := tokenfile.ReadNamed(dir, "peer")
	for _, args := range [][]string{
		{"--name", "default"}, {"--name", "Bad_Name"}, {"--name", "nobody"},
		{"--name", "peer", "--no-restart"},
	} {
		if _, _, err := f.exec(t, h, append([]string{"token", "rotate"}, args...)...); exitCodeOf(err) != 1 {
			t.Errorf("rotate %v: exit %d, want 1", args, exitCodeOf(err))
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "index.toml"), []byte("not = [valid"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.exec(t, h, "token", "rotate", "--name", "peer"); exitCodeOf(err) != 1 {
		t.Errorf("malformed index: exit %d, want 1", exitCodeOf(err))
	}
	if after, _ := tokenfile.ReadNamed(dir, "peer"); after != before {
		t.Error("a refused rotate changed the value")
	}
}

// TestTokenRotateNamePollOutcomes pins the confirmations: a server that never
// takes the new value, or keeps taking the old one, is exit 2 (the new value is
// in place either way, and the stale report was already printed), and a server
// that is down is exit 0 with a note. It matters because an unconfirmed
// rotation must say so instead of reporting success.
func TestTokenRotateNamePollOutcomes(t *testing.T) {
	f, h, dir := namedRig(t, "")
	if _, _, err := f.exec(t, h, "token", "add", "peer"); err != nil {
		t.Fatal(err)
	}
	f.answer = true
	old, _ := tokenfile.ReadNamed(dir, "peer")

	f.pingFor = func(string) (modelping.Kind, error) { return modelping.KindUnauthorized, errors.New("unauthorized") }
	stdout, _, err := f.exec(t, h, "token", "rotate", "--name", "peer")
	if exitCodeOf(err) != 2 || !strings.Contains(stdout, "no known file holds the old token") || !strings.Contains(err.Error(), "did not accept the new value") {
		t.Fatalf("never accepted: exit %d, err %v, stdout:\n%s", exitCodeOf(err), err, stdout)
	}

	cur, _ := tokenfile.ReadNamed(dir, "peer")
	f.pingFor = func(tok string) (modelping.Kind, error) {
		if tok == cur || tok == old {
			return modelping.KindNone, nil // the server accepts both: it has not dropped the old one
		}
		return modelping.KindUnauthorized, errors.New("unauthorized")
	}
	if _, _, err := f.exec(t, h, "token", "rotate", "--name", "peer"); exitCodeOf(err) != 2 {
		t.Errorf("old value still accepted: exit %d, want 2", exitCodeOf(err))
	}

	f.pingFor = func(string) (modelping.Kind, error) {
		return modelping.KindUnreachable, errors.New("connection refused")
	}
	stdout, _, err = f.exec(t, h, "token", "rotate", "--name", "peer")
	if err != nil || !strings.Contains(stdout, "not reachable") {
		t.Errorf("server down: err %v\n%s", err, stdout)
	}
}

// TestTokenRotateNameFindsAStaleCopy pins that the per-name stale scan looks for
// the old value in the files the scan covers: a copy the host's client file
// holds is named, and the new file is never reported as a holder. It matters
// because the report is what tells the owner where the old value still sits.
func TestTokenRotateNameFindsAStaleCopy(t *testing.T) {
	f, h, dir := namedRig(t, "")
	if _, _, err := f.exec(t, h, "token", "add", "peer"); err != nil {
		t.Fatal(err)
	}
	old, _ := tokenfile.ReadNamed(dir, "peer")
	remote := filepath.Join(f.home, ".config", "agent-wt", "remote-model-server.token")
	if err := os.MkdirAll(filepath.Dir(remote), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(remote, []byte(old+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.scan.files[remote] = []byte(old + "\n")
	f.answer = true
	stdout, _, err := f.exec(t, h, "token", "rotate", "--name", "peer")
	if err != nil {
		t.Fatalf("rotate: %v\n%s", err, stdout)
	}
	if !strings.Contains(stdout, "files still holding the old token") || !strings.Contains(stdout, "remote-model-server.token") {
		t.Errorf("the stale copy was not named:\n%s", stdout)
	}
	if strings.Contains(stdout, old) {
		t.Error("the old value was printed")
	}
}

// TestTokenRotateNameSaysWhenTheServerVanishesBeforeTheOldValueIsChecked pins
// that a server which accepts the new value and then stops answering gets a
// line saying the old value's refusal was not confirmed, with exit 0 (nothing is
// wrong with the write). It matters because the second poll's silence would
// otherwise read as a confirmed revocation.
func TestTokenRotateNameSaysWhenTheServerVanishesBeforeTheOldValueIsChecked(t *testing.T) {
	f, h, _ := namedRig(t, "")
	if _, _, err := f.exec(t, h, "token", "add", "peer"); err != nil {
		t.Fatal(err)
	}
	f.answer = true
	pings := 0
	f.pingFor = func(string) (modelping.Kind, error) {
		pings++
		if pings == 1 {
			return modelping.KindNone, nil
		}
		return modelping.KindUnreachable, errors.New("connection refused")
	}
	stdout, _, err := f.exec(t, h, "token", "rotate", "--name", "peer")
	if err != nil || !strings.Contains(stdout, "went away") || strings.Contains(stdout, "refuses the old value") {
		t.Errorf("err %v, stdout:\n%s", err, stdout)
	}
}
