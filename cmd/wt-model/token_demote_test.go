package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/cli"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelping"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tokenfile"
)

// hostSentinel is the host token's value in the demotion tests: like
// serviceSentinel (default's value), finding it in any output is a leak.
const hostSentinel = "HOST-SENTINEL-do-not-leak-0123456789abcdef"

// demoteRig is the named rig with a valid host token in the token directory
// and a ping that reports the presented token's grants the way a server of
// this build does (from the directory as LoadStore reads it), so a written
// [default] table shows in the next ping made with default's value. The
// double answers yes to any question.
func demoteRig(t *testing.T) (*serviceFakes, *host, string) {
	t.Helper()
	f, h, dir := namedRig(t, "")
	if _, err := tokenfile.Add(dir, tokenfile.HostName, hostSentinel, tokenfile.HostGrants(), f.now); err != nil {
		t.Fatal(err)
	}
	f.grantsFor = storeGrants(f, dir)
	f.answer = true
	return f, h, dir
}

// storeGrants answers a ping's token_grants from the directory as serve
// loads it: the matched entry's grants, nil for no match.
func storeGrants(f *serviceFakes, dir string) func(string) *modelapi.TokenGrants {
	return func(tok string) *modelapi.TokenGrants {
		s, _ := tokenfile.LoadStore(f.tokenFile, dir)
		if s == nil {
			return nil
		}
		e, ok := s.Match(tok)
		if !ok {
			return nil
		}
		return &modelapi.TokenGrants{HeaderMode: e.HeaderMode, Admin: e.Admin}
	}
}

// indexBytes is index.toml's content, nil when it does not exist, so a test
// can prove a refusal wrote nothing.
func indexBytes(t *testing.T, dir string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, tokenfile.IndexName))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return raw
}

// configBytes is config.toml's content in the isolated config home, nil when
// it does not exist.
func configBytes(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(config.Path())
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return raw
}

// noValue fails the test when a token value reached an output or a question.
func noValue(t *testing.T, f *serviceFakes, outs ...string) {
	t.Helper()
	all := strings.Join(append(outs, f.questions...), "\n")
	for _, v := range []string{serviceSentinel, hostSentinel} {
		if strings.Contains(all, v) {
			t.Fatalf("a token value reached an output or a question")
		}
	}
}

// TestDemoteRefusesWithoutHost pins guard 1's first half: with no host token
// file the demotion is exit 1, names 'token add host', and writes no index.
// It matters because demoting default with no other admin token locks the
// host out of stop, job cancel and its own Claude session.
func TestDemoteRefusesWithoutHost(t *testing.T) {
	f, h, dir := namedRig(t, "")
	f.grantsFor = storeGrants(f, dir)
	stdout, stderr, err := f.exec(t, h, "token", "demote-default", "--yes")
	if exitCodeOf(err) != 1 || !strings.Contains(err.Error(), "token add host") {
		t.Fatalf("exit %d err %v, want 1 naming 'token add host'", exitCodeOf(err), err)
	}
	if indexBytes(t, dir) != nil {
		t.Error("a refused demotion wrote index.toml")
	}
	noValue(t, f, stdout, stderr, err.Error())
}

// TestDemoteRefusesWhenServerNotRunning pins that with no server answering
// the demotion is exit 1 and nothing is written. It matters because a
// demotion nobody can confirm could be recorded against a server that would
// never read it, or read it later when nobody is looking.
func TestDemoteRefusesWhenServerNotRunning(t *testing.T) {
	f, h, dir := demoteRig(t)
	before := indexBytes(t, dir)
	f.pingErr = errors.New("connection refused")
	_, _, err := f.exec(t, h, "token", "demote-default", "--yes")
	if exitCodeOf(err) != 1 || !strings.Contains(err.Error(), "not reachable") {
		t.Fatalf("exit %d err %v, want 1 saying the server is not reachable", exitCodeOf(err), err)
	}
	if string(indexBytes(t, dir)) != string(before) {
		t.Error("a refused demotion changed index.toml")
	}
}

// TestDemoteRefusesOlderServer pins guard 2: a server whose ping carries no
// token_grants is older than this build and ignores [default], so the
// demotion is exit 1 naming 'wt-model restart', with nothing written. It
// matters because recording it there would report a demotion that does not
// bite.
func TestDemoteRefusesOlderServer(t *testing.T) {
	f, h, dir := demoteRig(t)
	before := indexBytes(t, dir)
	f.grantsFor = nil // pingGrants is nil: no token_grants in any ping
	_, _, err := f.exec(t, h, "token", "demote-default", "--yes")
	if exitCodeOf(err) != 1 || !strings.Contains(err.Error(), "older than this build") || !strings.Contains(err.Error(), "wt-model restart") {
		t.Fatalf("exit %d err %v, want 1 naming an older server and 'wt-model restart'", exitCodeOf(err), err)
	}
	if string(indexBytes(t, dir)) != string(before) {
		t.Error("a refused demotion changed index.toml")
	}
}

// TestDemoteRefusesWhenHostNotAccepted pins guard 1's second half: a server
// that keeps refusing the host token's value (it runs under another home, or
// has not read the directory) is exit 1 after the poll, with nothing written.
// It matters because the host would have no admin token the server takes.
func TestDemoteRefusesWhenHostNotAccepted(t *testing.T) {
	f, h, dir := demoteRig(t)
	before := indexBytes(t, dir)
	inner := f.pingFor
	f.pingFor = func(tok string) (modelping.Kind, error) {
		if tok == hostSentinel {
			return modelping.KindUnauthorized, errors.New("unauthorized")
		}
		return inner(tok)
	}
	stdout, stderr, err := f.exec(t, h, "token", "demote-default", "--yes")
	if exitCodeOf(err) != 1 || !strings.Contains(err.Error(), "does not accept the host token") {
		t.Fatalf("exit %d err %v, want 1 saying the server does not accept host", exitCodeOf(err), err)
	}
	if string(indexBytes(t, dir)) != string(before) {
		t.Error("a refused demotion changed index.toml")
	}
	noValue(t, f, stdout, stderr, err.Error())
}

// TestDemoteRefusesWhileReaderOnDefault pins that a literal WT_MODEL_TOKEN
// equal to default and a WT_MODEL_TOKEN_FILE naming the default file refuse
// the demotion (exit 1, named by variable only, never edited), asking nothing
// and writing nothing. It matters because the host session reading them
// would break on its first stop or subscription launch.
func TestDemoteRefusesWhileReaderOnDefault(t *testing.T) {
	for _, c := range []struct{ name, key string }{
		{"env literal", "WT_MODEL_TOKEN"},
		{"env file", "WT_MODEL_TOKEN_FILE"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, h, dir := demoteRig(t)
			if c.key == "WT_MODEL_TOKEN" {
				f.env[c.key] = serviceSentinel
			} else {
				f.env[c.key] = f.tokenFile
			}
			before := indexBytes(t, dir)
			stdout, stderr, err := f.exec(t, h, "token", "demote-default", "--yes")
			if exitCodeOf(err) != 1 || !strings.Contains(stdout+err.Error(), c.key) {
				t.Fatalf("exit %d err %v stdout %q, want 1 naming %s", exitCodeOf(err), err, stdout, c.key)
			}
			if string(indexBytes(t, dir)) != string(before) {
				t.Error("a refused demotion changed index.toml")
			}
			if len(f.questions) != 0 {
				t.Errorf("a refused demotion asked %q", f.questions)
			}
			noValue(t, f, stdout, stderr, err.Error())
		})
	}
}

// TestDemoteOffersConfigRepoint pins the owner's decision: a config token_file
// naming the default file is offered a repoint to <dir>/host, shown with both
// paths. --yes rewrites only that key and the demotion goes on; a declined
// question is exit 1 with config untouched (the host session would break); no
// terminal and no --yes is exit 3; --dry-run prints it and writes nothing. It
// matters because this is the one config the command edits for the owner.
func TestDemoteOffersConfigRepoint(t *testing.T) {
	t.Run("yes", func(t *testing.T) {
		f, h, dir := demoteRig(t)
		writeModelServerConfig(t, f.tokenFile)
		before := config.ReadModelServerFile().Table
		stdout, stderr, err := f.exec(t, h, "token", "demote-default", "--yes")
		if err != nil {
			t.Fatalf("demote --yes: %v\n%s", err, stdout)
		}
		newPath := filepath.Join(dir, tokenfile.HostName)
		if !strings.Contains(stdout, f.tokenFile) || !strings.Contains(stdout, newPath) {
			t.Errorf("stdout does not show the old and new path:\n%s", stdout)
		}
		after := config.ReadModelServerFile().Table
		if after == nil || after.TokenFile != newPath {
			t.Fatalf("token_file = %+v, want %s", after, newPath)
		}
		want := *before
		want.TokenFile = newPath
		if *after != want {
			t.Errorf("[model-server] = %+v, want only token_file changed from %+v", *after, *before)
		}
		if g, present, _ := tokenfile.ReadDefaultGrants(dir); !present || g.HeaderMode || g.Admin {
			t.Errorf("default grants = %+v present %v, want demoted", g, present)
		}
		noValue(t, f, stdout, stderr)
	})
	t.Run("declined", func(t *testing.T) {
		f, h, dir := demoteRig(t)
		writeModelServerConfig(t, f.tokenFile)
		cfgBefore, idxBefore := configBytes(t), indexBytes(t, dir)
		f.answer = false
		_, _, err := f.exec(t, h, "token", "demote-default")
		if exitCodeOf(err) != 1 || len(f.questions) != 1 || !strings.Contains(f.questions[0], filepath.Join(dir, tokenfile.HostName)) {
			t.Fatalf("exit %d err %v questions %q, want exit 1 after the repoint question", exitCodeOf(err), err, f.questions)
		}
		if string(configBytes(t)) != string(cfgBefore) || string(indexBytes(t, dir)) != string(idxBefore) {
			t.Error("a declined repoint changed config.toml or index.toml")
		}
	})
	t.Run("no terminal", func(t *testing.T) {
		f, h, dir := demoteRig(t)
		writeModelServerConfig(t, f.tokenFile)
		cfgBefore, idxBefore := configBytes(t), indexBytes(t, dir)
		f.answerErr = cli.ErrNoTerminal
		_, _, err := f.exec(t, h, "token", "demote-default")
		if exitCodeOf(err) != cli.ExitApprovalMissing {
			t.Fatalf("exit %d err %v, want 3", exitCodeOf(err), err)
		}
		if string(configBytes(t)) != string(cfgBefore) || string(indexBytes(t, dir)) != string(idxBefore) {
			t.Error("a missing approval changed config.toml or index.toml")
		}
	})
	t.Run("dry run", func(t *testing.T) {
		f, h, dir := demoteRig(t)
		writeModelServerConfig(t, f.tokenFile)
		cfgBefore, idxBefore := configBytes(t), indexBytes(t, dir)
		stdout, _, err := f.exec(t, h, "token", "demote-default", "--dry-run")
		if err != nil {
			t.Fatalf("dry run: %v", err)
		}
		if !strings.Contains(stdout, filepath.Join(dir, tokenfile.HostName)) || !strings.Contains(stdout, "nothing was changed") {
			t.Errorf("dry run stdout lacks the repoint or the no-change line:\n%s", stdout)
		}
		if string(configBytes(t)) != string(cfgBefore) || string(indexBytes(t, dir)) != string(idxBefore) {
			t.Error("a dry run changed config.toml or index.toml")
		}
		if len(f.questions) != 0 {
			t.Errorf("a dry run asked %q", f.questions)
		}
	})
}

// TestDemoteListsClientFilesAndSessions pins that a client file holding
// default's value and live sessions registered under default are listed and
// asked about (not refused): a no or a missing terminal is exit 3 with nothing
// written, --yes answers and the demotion goes on. It matters because those
// holders are cut off by the demotion, and the owner decides whether that is
// fine.
func TestDemoteListsClientFilesAndSessions(t *testing.T) {
	f, h, dir := demoteRig(t)
	pi := filepath.Join(f.home, ".pi", "agent", "models.json")
	f.scan.files[pi] = []byte(`{"apiKey":"` + serviceSentinel + `"}`)
	f.sessions = map[string]int{"m": 2}
	f.sessionTokens = map[string]int{"default": 2}
	before := indexBytes(t, dir)

	f.answer = false
	stdout, stderr, err := f.exec(t, h, "token", "demote-default")
	if exitCodeOf(err) != cli.ExitApprovalMissing || len(f.questions) != 1 {
		t.Fatalf("declined: exit %d questions %q, want 3 after one question", exitCodeOf(err), f.questions)
	}
	for _, want := range []string{pi, "2 live session"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, stdout)
		}
	}
	noValue(t, f, stdout, stderr, err.Error())
	f.questions, f.answerErr = nil, cli.ErrNoTerminal
	if _, _, err := f.exec(t, h, "token", "demote-default"); exitCodeOf(err) != cli.ExitApprovalMissing {
		t.Fatalf("no terminal: exit %d, want 3", exitCodeOf(err))
	}
	if string(indexBytes(t, dir)) != string(before) {
		t.Fatal("a refused demotion changed index.toml")
	}

	f.questions, f.answerErr = nil, nil
	if _, _, err := f.exec(t, h, "token", "demote-default", "--yes"); err != nil {
		t.Fatalf("--yes: %v", err)
	}
	if len(f.questions) != 0 {
		t.Errorf("--yes asked %q", f.questions)
	}
	if _, present, _ := tokenfile.ReadDefaultGrants(dir); !present {
		t.Error("--yes did not write the [default] table")
	}
}

// TestDemoteWritesTableAndConfirms pins the write and its confirmation: the
// [default] table lands with both grants removed, the poll pings with
// default's own value until the server reports those grants, no value is
// printed; and a server that keeps reporting the old grants is exit 2 naming
// 'wt-model token status', the table left written. It matters because the
// demotion is only real once the server enforces it.
func TestDemoteWritesTableAndConfirms(t *testing.T) {
	f, h, dir := demoteRig(t)
	stdout, stderr, err := f.exec(t, h, "token", "demote-default", "--yes")
	if err != nil {
		t.Fatalf("demote: %v\n%s", err, stdout)
	}
	g, present, rerr := tokenfile.ReadDefaultGrants(dir)
	if rerr != nil || !present || g.HeaderMode || g.Admin {
		t.Fatalf("default grants = %+v present %v err %v, want both removed", g, present, rerr)
	}
	if !strings.Contains(stdout, "reports header_mode=no admin=no") {
		t.Errorf("stdout lacks the confirmation:\n%s", stdout)
	}
	if n := len(f.pingTokens); n == 0 || f.pingTokens[n-1] != serviceSentinel {
		t.Error("the confirmation did not ping with default's value")
	}
	if tok, _ := tokenfile.ReadNamed(dir, tokenfile.HostName); tok != hostSentinel {
		t.Error("the demotion disturbed the host token")
	}
	noValue(t, f, stdout, stderr)

	t.Run("never confirmed", func(t *testing.T) {
		f, h, dir := demoteRig(t)
		inner := f.grantsFor
		f.grantsFor = func(tok string) *modelapi.TokenGrants {
			if tok == serviceSentinel {
				return &modelapi.TokenGrants{HeaderMode: true, Admin: true} // never reloads
			}
			return inner(tok)
		}
		before := f.now
		_, _, err := f.exec(t, h, "token", "demote-default", "--yes")
		if exitCodeOf(err) != 2 || !strings.Contains(err.Error(), "wt-model token status") {
			t.Fatalf("exit %d err %v, want 2 naming 'wt-model token status'", exitCodeOf(err), err)
		}
		if f.now.Sub(before) < tokenPollDeadline {
			t.Errorf("gave up after %s, want at least %s", f.now.Sub(before), tokenPollDeadline)
		}
		if _, present, _ := tokenfile.ReadDefaultGrants(dir); !present {
			t.Error("the written table was removed after the failed confirmation")
		}
	})
}

// TestDemoteKeepFlags pins --header-mode and --admin: each keeps its own grant
// and removes the other, and both together are refused (nothing to demote)
// with nothing written. It matters because demoting only the admin grant is a
// supported half-step.
func TestDemoteKeepFlags(t *testing.T) {
	for _, c := range []struct {
		flag string
		want tokenfile.Grants
	}{
		{"--header-mode", tokenfile.Grants{HeaderMode: true}},
		{"--admin", tokenfile.Grants{Admin: true}},
	} {
		t.Run(c.flag, func(t *testing.T) {
			f, h, dir := demoteRig(t)
			stdout, _, err := f.exec(t, h, "token", "demote-default", c.flag, "--yes")
			if err != nil {
				t.Fatalf("demote %s: %v\n%s", c.flag, err, stdout)
			}
			if g, present, _ := tokenfile.ReadDefaultGrants(dir); !present || g != c.want {
				t.Errorf("default grants = %+v, want %+v", g, c.want)
			}
			if !strings.Contains(stdout, grantsText(c.want)) {
				t.Errorf("stdout lacks %q:\n%s", grantsText(c.want), stdout)
			}
		})
	}
	f, h, dir := demoteRig(t)
	before := indexBytes(t, dir)
	if _, _, err := f.exec(t, h, "token", "demote-default", "--header-mode", "--admin", "--yes"); exitCodeOf(err) != 1 {
		t.Errorf("both kept: exit %d, want 1", exitCodeOf(err))
	}
	if string(indexBytes(t, dir)) != string(before) {
		t.Error("a refused demotion changed index.toml")
	}
}

// TestRestoreDefaultRemovesTableWithoutHost pins that restore-default needs no
// host token: it removes the [default] table and confirms the server reports
// both grants again for default's value; --dry-run changes nothing; a no is
// exit 3. It matters because a lost or damaged host token must stay
// recoverable.
func TestRestoreDefaultRemovesTableWithoutHost(t *testing.T) {
	f, h, dir := namedRig(t, "")
	f.grantsFor = storeGrants(f, dir)
	if err := tokenfile.WriteDefaultGrants(dir, &tokenfile.Grants{}); err != nil {
		t.Fatal(err)
	}
	before := indexBytes(t, dir)
	stdout, _, err := f.exec(t, h, "token", "restore-default", "--dry-run")
	if err != nil || !strings.Contains(stdout, "nothing was changed") || string(indexBytes(t, dir)) != string(before) {
		t.Fatalf("dry run: err %v, changed %v\n%s", err, string(indexBytes(t, dir)) != string(before), stdout)
	}
	f.answer = false
	if _, _, err := f.exec(t, h, "token", "restore-default"); exitCodeOf(err) != cli.ExitApprovalMissing {
		t.Fatalf("declined: exit %d, want 3", exitCodeOf(err))
	}
	if string(indexBytes(t, dir)) != string(before) {
		t.Fatal("a declined restore changed index.toml")
	}
	stdout, stderr, err := f.exec(t, h, "token", "restore-default", "--yes")
	if err != nil {
		t.Fatalf("restore: %v\n%s", err, stdout)
	}
	if _, present, _ := tokenfile.ReadDefaultGrants(dir); present {
		t.Error("the [default] table is still there")
	}
	if !strings.Contains(stdout, "reports header_mode=yes admin=yes") {
		t.Errorf("stdout lacks the confirmation:\n%s", stdout)
	}
	noValue(t, f, stdout, stderr)
}

// TestRestoreDoesNotMoveTokenFile pins that restore-default leaves a
// repointed config token_file on the host token and says the host token still
// works there. It matters because moving it back silently would undo a
// choice the owner made and gain nothing.
func TestRestoreDoesNotMoveTokenFile(t *testing.T) {
	f, h, dir := demoteRig(t)
	hostPath := filepath.Join(dir, tokenfile.HostName)
	writeModelServerConfig(t, hostPath)
	if err := tokenfile.WriteDefaultGrants(dir, &tokenfile.Grants{}); err != nil {
		t.Fatal(err)
	}
	cfgBefore := configBytes(t)
	stdout, _, err := f.exec(t, h, "token", "restore-default", "--yes")
	if err != nil {
		t.Fatalf("restore: %v\n%s", err, stdout)
	}
	if string(configBytes(t)) != string(cfgBefore) {
		t.Error("restore-default changed config.toml")
	}
	if !strings.Contains(stdout, "host token still works") {
		t.Errorf("stdout does not say the host token still works:\n%s", stdout)
	}
}

// TestRestoreNamesManualFixOnMalformedIndex pins that a [default] table the
// writer cannot read (a typo in a key) is exit 1 with a message naming the
// manual fix: edit or delete the [default] table in <dir>/index.toml. It
// matters because the writer refuses a malformed index, so the command must
// say how to get out.
func TestRestoreNamesManualFixOnMalformedIndex(t *testing.T) {
	f, h, dir := namedRig(t, "")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	idx := filepath.Join(dir, tokenfile.IndexName)
	body := "version = 1\n\n[default]\nheader_mode = false\nadmni = false\n"
	if err := os.WriteFile(idx, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err := f.exec(t, h, "token", "restore-default", "--yes")
	if exitCodeOf(err) != 1 {
		t.Fatalf("exit %d err %v, want 1", exitCodeOf(err), err)
	}
	for _, want := range []string{"edit or delete the [default] table", idx} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message %q lacks %q", err, want)
		}
	}
	if raw, _ := os.ReadFile(idx); string(raw) != body {
		t.Error("a refused restore changed index.toml")
	}
}

// TestRevokeHostRefusedWhileDemoted pins that revoking host while default is
// demoted is exit 1 pointing at restore-default, with the host token kept, and
// that it works again once default is restored. It matters because that revoke
// would leave no admin token at all.
func TestRevokeHostRefusedWhileDemoted(t *testing.T) {
	f, h, dir := demoteRig(t)
	if err := tokenfile.WriteDefaultGrants(dir, &tokenfile.Grants{Admin: true}); err != nil {
		t.Fatal(err)
	}
	_, _, err := f.exec(t, h, "token", "revoke", tokenfile.HostName, "--yes")
	if exitCodeOf(err) != 1 || !strings.Contains(err.Error(), "wt-model token restore-default") {
		t.Fatalf("exit %d err %v, want 1 naming restore-default", exitCodeOf(err), err)
	}
	if tok, rerr := tokenfile.ReadNamed(dir, tokenfile.HostName); rerr != nil || tok != hostSentinel {
		t.Fatalf("the refused revoke disturbed host: %v", rerr)
	}
	if err := tokenfile.WriteDefaultGrants(dir, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.exec(t, h, "token", "revoke", tokenfile.HostName, "--yes"); err != nil {
		t.Fatalf("revoke host after restore: %v", err)
	}
}

// TestStatusSaysOlderServerIgnoresDefaultTable pins the explicit line in token
// status when [default] demotes default and the server's ping carries no
// token_grants, and its absence when the server reports grants or nothing is
// demoted. It matters because otherwise status shows a demotion an older
// server does not enforce.
func TestStatusSaysOlderServerIgnoresDefaultTable(t *testing.T) {
	const line = "server is older than this build: it ignores the [default] table"
	f, h, dir := namedRig(t, "")
	stdout, _, err := f.exec(t, h, "token", "status")
	if err != nil || strings.Contains(stdout, line) {
		t.Fatalf("not demoted: err %v, stdout:\n%s", err, stdout)
	}
	if err := tokenfile.WriteDefaultGrants(dir, &tokenfile.Grants{}); err != nil {
		t.Fatal(err)
	}
	stdout, _, err = f.exec(t, h, "token", "status")
	if err != nil || !strings.Contains(stdout, line) {
		t.Fatalf("older server: err %v, stdout lacks %q:\n%s", err, line, stdout)
	}
	f.grantsFor = storeGrants(f, dir)
	stdout, _, err = f.exec(t, h, "token", "status")
	if err != nil || strings.Contains(stdout, line) {
		t.Fatalf("current server: err %v, stdout:\n%s", err, stdout)
	}
}

// TestDemoteRefusesHostThatIsNotItsOwnToken pins guard 2's stricter half: a
// host file holding default's value (made by copying the token file), or the
// value of a named token sorting before it that has both grants, is a
// duplicate the server rejects as host; its ping matches the other token,
// whose grants would pass a looser check. A host the server reports without
// both grants is refused as well. Each is exit 1 with nothing written and no
// value shown. It matters because the demotion would leave the host's own
// readers with no admin token at all.
func TestDemoteRefusesHostThatIsNotItsOwnToken(t *testing.T) {
	const peerValue = "PEER-SENTINEL-do-not-leak-0123456789abcdef"
	for _, c := range []struct {
		name string
		rig  func(t *testing.T) (*serviceFakes, *host, string)
		want string
	}{
		{"copy of default", func(t *testing.T) (*serviceFakes, *host, string) {
			f, h, dir := namedRig(t, "")
			if _, err := tokenfile.Add(dir, tokenfile.HostName, serviceSentinel, tokenfile.HostGrants(), f.now); err != nil {
				t.Fatal(err)
			}
			f.grantsFor = storeGrants(f, dir)
			f.answer = true
			return f, h, dir
		}, "same value as the token file"},
		{"copy of an earlier name", func(t *testing.T) (*serviceFakes, *host, string) {
			f, h, dir := namedRig(t, "")
			if _, err := tokenfile.Add(dir, "a-peer", peerValue, tokenfile.Grants{HeaderMode: true, Admin: true}, f.now); err != nil {
				t.Fatal(err)
			}
			if _, err := tokenfile.Add(dir, tokenfile.HostName, peerValue, tokenfile.HostGrants(), f.now); err != nil {
				t.Fatal(err)
			}
			f.grantsFor = storeGrants(f, dir)
			f.answer = true
			return f, h, dir
		}, "same token as a-peer"},
		{"reported without admin", func(t *testing.T) (*serviceFakes, *host, string) {
			f, h, dir := demoteRig(t)
			inner := f.grantsFor
			f.grantsFor = func(tok string) *modelapi.TokenGrants {
				if tok == hostSentinel {
					return &modelapi.TokenGrants{HeaderMode: true}
				}
				return inner(tok)
			}
			return f, h, dir
		}, "does not report both grants"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, h, dir := c.rig(t)
			before := indexBytes(t, dir)
			stdout, stderr, err := f.exec(t, h, "token", "demote-default", "--yes")
			if exitCodeOf(err) != 1 || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("exit %d err %v, want 1 saying %q", exitCodeOf(err), err, c.want)
			}
			if string(indexBytes(t, dir)) != string(before) {
				t.Error("a refused demotion changed index.toml")
			}
			noValue(t, f, stdout, stderr, err.Error())
			if strings.Contains(stdout+stderr+err.Error(), peerValue) {
				t.Fatal("the peer's value reached an output")
			}
		})
	}
}

// TestRevokeHostRefusedOnMalformedIndex pins that revoke host with an
// index.toml that cannot be read is exit 1 naming the malformed index and the
// manual fix, with the host token kept. It matters because the command cannot
// prove default is not demoted then, and a demoted default with no host left
// is a host with no admin token at all.
func TestRevokeHostRefusedOnMalformedIndex(t *testing.T) {
	f, h, dir := demoteRig(t)
	idx := filepath.Join(dir, tokenfile.IndexName)
	body := "version = 1\n\n[default]\nheader_mode = false\nadmni = false\n"
	if err := os.WriteFile(idx, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err := f.exec(t, h, "token", "revoke", tokenfile.HostName, "--yes")
	if exitCodeOf(err) != 1 {
		t.Fatalf("exit %d err %v, want 1", exitCodeOf(err), err)
	}
	for _, want := range []string{"malformed", idx, "edit or delete the [default] table"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message %q lacks %q", err, want)
		}
	}
	if tok, rerr := tokenfile.ReadNamed(dir, tokenfile.HostName); rerr != nil || tok != hostSentinel {
		t.Fatalf("the refused revoke disturbed host: %v", rerr)
	}
	if raw, _ := os.ReadFile(idx); string(raw) != body {
		t.Error("a refused revoke changed index.toml")
	}
	noValue(t, f, stdout, stderr, err.Error())
}
