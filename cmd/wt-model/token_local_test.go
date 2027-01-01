package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/wt/internal/cli"
	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/modelapi"
	"github.com/ohanaverse/wt/internal/modelping"
	"github.com/ohanaverse/wt/internal/tokenfile"
)

// addLocal runs `token add NAME --local-only` and returns its value and stdout.
func addLocal(t *testing.T, f *serviceFakes, h *host, dir, name string) (string, string) {
	t.Helper()
	stdout, stderr, err := f.exec(t, h, "token", "add", name, "--local-only")
	if err != nil {
		t.Fatalf("add --local-only: %v\n%s%s", err, stdout, stderr)
	}
	tok, err := tokenfile.ReadNamed(dir, name)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stdout+stderr, tok) {
		t.Fatal("the token value reached an output")
	}
	return tok, stdout
}

// localGrants is storeGrants with the local-only field a current server sends.
func localGrants(f *serviceFakes, dir string) func(string) *modelapi.TokenGrants {
	return func(tok string) *modelapi.TokenGrants {
		s, _ := tokenfile.LoadStore(f.tokenFile, dir)
		if s == nil {
			return nil
		}
		e, ok := s.Match(tok)
		if !ok {
			return nil
		}
		return &modelapi.TokenGrants{HeaderMode: e.HeaderMode, Admin: e.Admin, LocalOnly: e.LocalOnly}
	}
}

// TestTokenAddLocalOnly pins that --local-only writes NAME.local and no plain
// NAME, says local_only=yes and never the value. It matters because the file
// name alone carries the restriction: a plain file would be unrestricted.
func TestTokenAddLocalOnly(t *testing.T) {
	f, h, dir := namedRig(t, "")
	tok, stdout := addLocal(t, f, h, dir, "box")
	if _, err := os.Stat(filepath.Join(dir, "box"+tokenfile.LocalSuffix)); err != nil {
		t.Fatalf("no .local file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "box")); !os.IsNotExist(err) {
		t.Errorf("a plain file exists too (%v)", err)
	}
	for _, want := range []string{"local_only=yes", tokenfile.Fingerprint(tok), "accepts it", "wt-model litellm local-key create"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, stdout)
		}
	}
	out, _, err := f.exec(t, h, "token", "add", "plain")
	if err != nil || strings.Contains(out, "local_only") || strings.Contains(out, "local-key") {
		t.Errorf("an ordinary add mentions local_only (%v):\n%s", err, out)
	}
}

// TestTokenAddLocalOnlyRefusals pins that --local-only with --header-mode or
// the name host is exit 1 with nothing written, on a dry run too, and that a
// name already held in the other form is refused saying which form exists. It
// matters because a silently dropped flag, or a second file beside the first,
// would leave the owner believing a token is restricted when it is not.
func TestTokenAddLocalOnlyRefusals(t *testing.T) {
	f, h, dir := namedRig(t, "0.0.0.0:8787")
	for _, args := range [][]string{
		{"token", "add", "box", "--local-only", "--header-mode"},
		{"token", "add", "box", "--local-only", "--header-mode", "--dry-run"},
		{"token", "add", "host", "--local-only"},
		{"token", "add", "host", "--local-only", "--dry-run"},
	} {
		if _, _, err := f.exec(t, h, args...); exitCodeOf(err) != 1 {
			t.Errorf("%v: exit %d, want 1", args, exitCodeOf(err))
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("a refused add created %s (%v)", dir, err)
	}
	if len(f.questions) != 0 {
		t.Errorf("a refused add asked %q", f.questions)
	}

	addLocal(t, f, h, dir, "box")
	if _, _, err := f.exec(t, h, "token", "add", "open"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"token", "add", "box"}, "local-only form"},
		{[]string{"token", "add", "box", "--dry-run"}, "local-only form"},
		{[]string{"token", "add", "open", "--local-only"}, "plain form"},
		{[]string{"token", "add", "open", "--local-only", "--dry-run"}, "plain form"},
	} {
		_, _, err := f.exec(t, h, c.args...)
		if exitCodeOf(err) != 1 || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: err %v, want exit 1 naming the %s", c.args, err, c.want)
		}
	}
	if _, _, err := tokenfile.NamedPath(dir, "box"); err != nil {
		t.Errorf("box: %v", err)
	}
	if _, _, err := tokenfile.NamedPath(dir, "open"); err != nil {
		t.Errorf("open: %v", err)
	}
}

// TestTokenStatusShowsLocalOnly pins that status marks a local-only token, and
// that a rejected .local file says its value is still restricted. It matters
// because "rejected" alone reads as "this file has no effect".
func TestTokenStatusShowsLocalOnly(t *testing.T) {
	f, h, dir := namedRig(t, "")
	f.grantsFor = localGrants(f, dir)
	addLocal(t, f, h, dir, "box")
	if err := os.WriteFile(filepath.Join(dir, "short"+tokenfile.LocalSuffix), []byte("tiny\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, _, err := f.exec(t, h, "token", "status")
	if err != nil {
		t.Fatal(err)
	}
	var box, short string
	for _, l := range strings.Split(stdout, "\n") {
		switch {
		case strings.HasPrefix(l, "  box "):
			box = l
		case strings.HasPrefix(l, "  short "):
			short = l
		}
	}
	if !strings.Contains(box, "local_only=yes") || !strings.Contains(box, "accepts it") {
		t.Errorf("box row = %q", box)
	}
	if !strings.Contains(short, "rejected") || !strings.Contains(short, "if it can be read") {
		t.Errorf("short row = %q", short)
	}
}

// TestTokenStatusLocalOnlyDefault pins that a .local copy of default's value
// shows default as local_only with the reason, not as demoted, and reports no
// false mismatch with a server that enforces it. It matters because the owner
// must learn why the shared token lost cloud models and how to undo it.
func TestTokenStatusLocalOnlyDefault(t *testing.T) {
	f, h, dir := namedRig(t, "")
	if _, err := tokenfile.Add(dir, "mirror", serviceSentinel, tokenfile.Grants{LocalOnly: true}, time.Now()); err != nil {
		t.Fatal(err)
	}
	f.grantsFor = localGrants(f, dir)
	stdout, _, err := f.exec(t, h, "token", "status")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"header_mode=no admin=yes local_only=yes", `"mirror.local" holds the default token's value`} {
		if !strings.Contains(stdout, want) {
			t.Errorf("status lacks %q:\n%s", want, stdout)
		}
	}
	for _, not := range []string{"server reports", "demoted", "always header-mode"} {
		if strings.Contains(stdout, not) {
			t.Errorf("status says %q:\n%s", not, stdout)
		}
	}
	noValue(t, f, stdout)
}

// TestDemoteAndRestoreWithLocalOnlyDefault pins that both commands confirm
// against a server that reports a local-only default, print what the server
// holds, and say why. It matters because comparing the whole grant struct
// would time out with exit 2 on a change that took.
func TestDemoteAndRestoreWithLocalOnlyDefault(t *testing.T) {
	for _, flag := range []string{"", "--header-mode", "--admin"} {
		t.Run("demote "+flag, func(t *testing.T) {
			f, h, dir := demoteRig(t)
			if _, err := tokenfile.Add(dir, "mirror", serviceSentinel, tokenfile.Grants{LocalOnly: true}, f.now); err != nil {
				t.Fatal(err)
			}
			f.grantsFor = localGrants(f, dir)
			args := []string{"token", "demote-default", "--yes"}
			if flag != "" {
				args = append(args, flag)
			}
			stdout, stderr, err := f.exec(t, h, args...)
			if err != nil {
				t.Fatalf("demote: %v\n%s", err, stdout)
			}
			if !strings.Contains(stdout, "local_only=yes") || !strings.Contains(stdout, "holds the default token's value") || !strings.Contains(stdout, "header_mode=no") {
				t.Errorf("stdout does not say default is local-only:\n%s", stdout)
			}
			noValue(t, f, stdout, stderr)
			stdout, stderr, err = f.exec(t, h, "token", "restore-default", "--yes")
			if err != nil {
				t.Fatalf("restore: %v\n%s", err, stdout)
			}
			if !strings.Contains(stdout, "reports header_mode=no admin=yes local_only=yes") {
				t.Errorf("restore does not print what the server holds:\n%s", stdout)
			}
			noValue(t, f, stdout, stderr)
			stdout, _, err = f.exec(t, h, "token", "restore-default")
			if err != nil || !strings.Contains(stdout, "header_mode=no admin=yes local_only=yes") {
				t.Errorf("nothing-to-restore line (%v):\n%s", err, stdout)
			}
		})
	}
}

// TestTokenRotateLocalOnly pins that rotate keeps the .local form, prints
// local_only=yes whatever the index entry's state, and does not report the
// token's own file as a stale copy. It matters because a rotate that wrote the
// plain form would lift the restriction.
func TestTokenRotateLocalOnly(t *testing.T) {
	for _, state := range []string{"entry", "no entry", "drifted entry"} {
		t.Run(state, func(t *testing.T) {
			f, h, dir := namedRig(t, "")
			old, _ := addLocal(t, f, h, dir, "box")
			own := filepath.Join(dir, "box"+tokenfile.LocalSuffix)
			switch state {
			case "no entry":
				if err := os.Remove(filepath.Join(dir, tokenfile.IndexName)); err != nil {
					t.Fatal(err)
				}
			case "drifted entry":
				old = strings.Repeat("d", 40)
				if err := os.WriteFile(own, []byte(old+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			// [model-server] token_file puts the token's own file on the
			// scan's fixed list, where only the right Token.Path keeps it
			// from being read and reported.
			writeModelServerConfig(t, own)
			f.scan.files[own] = []byte(old + "\n")
			f.answer = true
			stdout, stderr, err := f.exec(t, h, "token", "rotate", "--name", "box")
			if err != nil {
				t.Fatalf("rotate: %v\n%s%s", err, stdout, stderr)
			}
			if !strings.Contains(stdout, "local_only=yes") {
				t.Errorf("stdout lacks local_only=yes:\n%s", stdout)
			}
			if strings.Contains(stdout, own) {
				t.Errorf("the token's own file was reported stale:\n%s", stdout)
			}
			path, local, err := tokenfile.NamedPath(dir, "box")
			if err != nil || !local || path != own {
				t.Fatalf("after rotate: %s %v %v", path, local, err)
			}
			cur, _ := tokenfile.ReadNamed(dir, "box")
			if cur == old || strings.Contains(stdout+stderr, cur) || strings.Contains(stdout+stderr, old) {
				t.Error("unchanged value, or a value reached an output")
			}
		})
	}
}

// TestTokenCopyToLocalOnly pins that copy-to --name sends the .local file's
// value and names that file in the plan. It matters because the plan's "token
// file" line is what the owner checks.
func TestTokenCopyToLocalOnly(t *testing.T) {
	seedConfig(t, false)
	dir := filepath.Join(config.ModelHome(), "tokens")
	if _, err := tokenfile.Add(dir, "peer", namedCopyTok, tokenfile.Grants{LocalOnly: true}, time.Now()); err != nil {
		t.Fatal(err)
	}
	f := &fakeSSH{known: true, script: importsAfterReady(nil, "done")}
	h := copyHost(t, f, "0.0.0.0:8787")
	out, errOut, err := execWTModel(t, h, "token", "copy-to", "--yes", "--name", "peer", "client.example")
	if err != nil {
		t.Fatalf("copy-to: %v\n%s%s", err, out, errOut)
	}
	if f.in.String() != namedCopyTok+"\n" {
		t.Error("the .local value was not sent")
	}
	if !strings.Contains(out, filepath.Join(dir, "peer"+tokenfile.LocalSuffix)+"\n") {
		t.Errorf("the plan does not name the .local file:\n%s", out)
	}
	if strings.Contains(out+errOut, namedCopyTok) {
		t.Error("the value reached an output")
	}
}

// liftCase is a token directory where removing a .local file would free its
// value: holder is who regains cloud models, header whether header mode too.
type liftCase struct {
	name, local, holder string
	header              bool
}

// liftRig builds a liftCase and returns the shared value: "default" shares
// default's value with mirror.local; "peer" shares plain open's with x.local;
// "both forms" has two and two.local, the latter holding open's value.
func liftRig(t *testing.T, kind string) (*serviceFakes, *host, string, liftCase, string) {
	t.Helper()
	f, h, dir := namedRig(t, "")
	write := func(file, v string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), []byte(v+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if kind == "default" {
		if _, err := tokenfile.Add(dir, "mirror", serviceSentinel, tokenfile.Grants{LocalOnly: true}, f.now); err != nil {
			t.Fatal(err)
		}
		return f, h, dir, liftCase{"mirror", "mirror.local", "default", true}, serviceSentinel
	}
	shared := strings.Repeat("s", 40)
	if _, err := tokenfile.Add(dir, "open", shared, tokenfile.Grants{}, f.now); err != nil {
		t.Fatal(err)
	}
	if kind == "peer" {
		write("x.local", shared)
		return f, h, dir, liftCase{"x", "x.local", "token open", false}, shared
	}
	write("two", strings.Repeat("p", 40))
	write("two.local", shared)
	return f, h, dir, liftCase{"two", "two.local", "token open", false}, shared
}

// TestTokenRotateRefusesToLiftARestriction pins that rotating a .local token
// whose value default or an unrestricted name also holds is refused, on a dry
// run too, with nothing written or asked. It matters because replacing the
// file would leave the old value, which its holders keep, unrestricted while
// the output says local_only=yes is kept.
func TestTokenRotateRefusesToLiftARestriction(t *testing.T) {
	for _, kind := range []string{"default", "peer"} {
		t.Run(kind, func(t *testing.T) {
			f, h, dir, c, v := liftRig(t, kind)
			f.answer = true
			for _, extra := range [][]string{{"--dry-run"}, {"--yes"}, nil} {
				args := append([]string{"token", "rotate", "--name", c.name}, extra...)
				stdout, stderr, err := f.exec(t, h, args...)
				if exitCodeOf(err) != 1 || !strings.Contains(err.Error(), "revoke "+c.name) || !strings.Contains(err.Error(), strings.TrimPrefix(c.holder, "token ")) {
					t.Fatalf("%v: exit %d err %v, want 1 naming the holder and revoke", extra, exitCodeOf(err), err)
				}
				if stdout != "" || strings.Contains(stderr+err.Error(), v) {
					t.Errorf("%v: a plan was printed or a value shown:\n%s", extra, stdout)
				}
			}
			raw, err := os.ReadFile(filepath.Join(dir, c.local))
			if err != nil || strings.TrimSpace(string(raw)) != v || len(f.questions) != 0 {
				t.Errorf("the file changed or a question was asked (%v, %q)", err, f.questions)
			}
		})
	}
}

// TestTokenRevokeSaysWhatRegainsCloud pins that a revoke which lifts a
// restriction says in the plan and the question who regains cloud models (and
// header mode), does not claim holders get 401, and exits 0 saying the value
// is still accepted. It matters because the old wording told the owner the
// opposite of what happens.
func TestTokenRevokeSaysWhatRegainsCloud(t *testing.T) {
	for _, kind := range []string{"default", "peer", "both forms"} {
		t.Run(kind, func(t *testing.T) {
			f, h, dir, c, v := liftRig(t, kind)
			f.answer = false
			stdout, _, err := f.exec(t, h, "token", "revoke", c.name)
			if exitCodeOf(err) != cli.ExitApprovalMissing || len(f.questions) != 1 {
				t.Fatalf("declined: exit %d, questions %q", exitCodeOf(err), f.questions)
			}
			for _, text := range []string{stdout, f.questions[0]} {
				if !strings.Contains(text, c.holder+" regains cloud models") || strings.Contains(text, "header mode") != c.header {
					t.Errorf("text = %q, want %s regaining cloud models, header mode %v", text, c.holder, c.header)
				}
				if strings.Contains(text, "get 401") || strings.Contains(text, "gets 401") {
					t.Errorf("text claims a 401: %q", text)
				}
			}
			f.answer = true
			stdout, stderr, err := f.exec(t, h, "token", "revoke", c.name)
			if err != nil {
				t.Fatalf("revoke: %v\n%s", err, stdout)
			}
			if !strings.Contains(stdout, "still accepts that value, as "+c.holder) || strings.Contains(stdout, "refuses it") {
				t.Errorf("stdout does not say the value is still accepted:\n%s", stdout)
			}
			if _, err := os.Lstat(filepath.Join(dir, c.local)); !os.IsNotExist(err) {
				t.Errorf("%s remains", c.local)
			}
			if strings.Contains(stdout+stderr+strings.Join(f.questions, " "), v) {
				t.Error("a value reached an output or a question")
			}
		})
	}
	t.Run("no server", func(t *testing.T) {
		f, h, _, c, _ := liftRig(t, "peer")
		f.answer = true
		f.pingFor = func(string) (modelping.Kind, error) {
			return modelping.KindUnreachable, errors.New("connection refused")
		}
		stdout, _, err := f.exec(t, h, "token", "revoke", c.name)
		if err != nil || !strings.Contains(stdout, "not reachable") || strings.Contains(stdout, "still accepts that value") {
			t.Errorf("err %v; want exit 0 and no claim about a server that is not running:\n%s", err, stdout)
		}
	})
	t.Run("another .local still holds it", func(t *testing.T) {
		f, h, dir, c, _ := liftRig(t, "default")
		if err := os.WriteFile(filepath.Join(dir, "other.local"), []byte(serviceSentinel+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		f.answer = true
		stdout, _, err := f.exec(t, h, "token", "revoke", c.name)
		if err != nil || strings.Contains(stdout+f.questions[0], "regains") {
			t.Errorf("err %v, out %q, question %q", err, stdout, f.questions[0])
		}
	})
}

// TestTokenRevokeOfASharedPlainValue pins that revoking a name whose value
// default or another plain name also holds, with no restriction in play, still
// polls and exits 2, naming the other holder. It matters because the peer keeps
// its access: exit 0 would tell a script that it ended.
func TestTokenRevokeOfASharedPlainValue(t *testing.T) {
	for _, holder := range []string{"default", "open"} {
		t.Run(holder, func(t *testing.T) {
			f, h, dir := namedRig(t, "")
			shared := serviceSentinel
			if holder == "open" {
				shared = strings.Repeat("s", 40)
				if _, err := tokenfile.Add(dir, "open", shared, tokenfile.Grants{}, f.now); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "x"), []byte(shared+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			f.answer = true
			stdout, stderr, err := f.exec(t, h, "token", "revoke", "x")
			if exitCodeOf(err) != 2 || !strings.Contains(err.Error(), holder) {
				t.Fatalf("exit %d, err %v; want 2 naming %s\n%s", exitCodeOf(err), err, holder, stdout)
			}
			if len(f.pingTokens) == 0 || f.pingTokens[len(f.pingTokens)-1] != shared {
				t.Error("the server was not asked with the old value")
			}
			if q := f.questions[0]; !strings.Contains(q, "stays accepted, as "+holderText(holder)) || strings.Contains(q, "401") {
				t.Errorf("question = %q", q)
			}
			if strings.Contains(stdout+stderr+err.Error()+f.questions[0], shared) {
				t.Error("a value reached an output or a question")
			}
			if _, err := os.Lstat(filepath.Join(dir, "x")); !os.IsNotExist(err) {
				t.Errorf("x remains (%v)", err)
			}
		})
	}
}

// TestTokenAddLocalOnlyWithAdmin pins that --admin goes with --local-only. It
// matters because the two are independent and admin must not be dropped.
func TestTokenAddLocalOnlyWithAdmin(t *testing.T) {
	f, h, dir := namedRig(t, "")
	stdout, _, err := f.exec(t, h, "token", "add", "ops", "--local-only", "--admin")
	if err != nil || !strings.Contains(stdout, "header_mode=no admin=yes local_only=yes") {
		t.Fatalf("add: %v\n%s", err, stdout)
	}
	tok, _ := tokenfile.ReadNamed(dir, "ops")
	s, _ := tokenfile.LoadStore(f.tokenFile, dir)
	if e, ok := s.Match(tok); !ok || !e.Admin || !e.LocalOnly || e.HeaderMode {
		t.Errorf("entry = %+v ok %v", e, ok)
	}
}

// TestCopyToWarnsForALocalOnlyDefault pins that sending the token file's token
// while default is local-only does not call it header-mode. It matters because
// the warning is what the owner weighs before sending it.
func TestCopyToWarnsForALocalOnlyDefault(t *testing.T) {
	namedCopyRig(t)
	dir := filepath.Join(config.ModelHome(), "tokens")
	if _, err := tokenfile.Add(dir, "mirror", copyTok, tokenfile.Grants{LocalOnly: true}, time.Now()); err != nil {
		t.Fatal(err)
	}
	f := &fakeSSH{known: true, script: importsAfterReady(nil, "done")}
	h := copyHost(t, f, "0.0.0.0:8787")
	var asked []string
	h.confirmChange = func(q string) (bool, error) { asked = append(asked, q); return false, nil }
	out, _, _ := execWTModel(t, h, "token", "copy-to", "client.example")
	for _, text := range append(asked, out) {
		if !strings.Contains(text, "admin, local models only") || strings.Contains(text, "header-mode") {
			t.Errorf("text = %q", text)
		}
	}
	if len(asked) != 1 {
		t.Errorf("questions = %q", asked)
	}
}

// TestDemoteAndRestoreShowEffectiveGrants pins that with a local-only default
// the plans and questions never promise a header mode default cannot have, and
// that a server which does not report the restriction is warned about. It
// matters because an older server lets that token reach cloud models.
func TestDemoteAndRestoreShowEffectiveGrants(t *testing.T) {
	f, h, dir := demoteRig(t)
	if _, err := tokenfile.Add(dir, "mirror", serviceSentinel, tokenfile.Grants{LocalOnly: true}, f.now); err != nil {
		t.Fatal(err)
	}
	f.grantsFor = localGrants(f, dir)
	stdout, _, err := f.exec(t, h, "token", "demote-default", "--header-mode", "--dry-run")
	if err != nil || !strings.Contains(stdout, "grants       header_mode=no admin=no local_only=yes") || !strings.Contains(stdout, "\n  local_only   yes: ") {
		t.Errorf("demote dry run (%v):\n%s", err, stdout)
	}
	if strings.Contains(stdout, "does not enforce") {
		t.Errorf("warned against a server that enforces it:\n%s", stdout)
	}
	if err := tokenfile.WriteDefaultGrants(dir, &tokenfile.Grants{}); err != nil {
		t.Fatal(err)
	}
	f.answer = false
	stdout, _, _ = f.exec(t, h, "token", "restore-default")
	if !strings.Contains(stdout, "header_mode=no admin=no local_only=yes -> header_mode=no admin=yes local_only=yes") {
		t.Errorf("restore plan:\n%s", stdout)
	}
	if q := strings.Join(f.questions, "\n"); !strings.Contains(q, "admin again") || strings.Contains(q, "the header mode and admin") {
		t.Errorf("restore question = %q", q)
	}

	f, h, dir = demoteRig(t)
	if _, err := tokenfile.Add(dir, "mirror", serviceSentinel, tokenfile.Grants{LocalOnly: true}, f.now); err != nil {
		t.Fatal(err)
	}
	f.grantsFor = storeGrants(f, dir) // no local_only in the reply
	stdout, stderr, err := f.exec(t, h, "token", "demote-default", "--dry-run")
	if err != nil || !strings.Contains(stdout, "does not enforce") || !strings.Contains(stdout, "wt-model restart") {
		t.Errorf("older server (%v):\n%s", err, stdout)
	}
	noValue(t, f, stdout, stderr)
}

// TestTokenRevokeLocalOnly pins that revoke removes a .local token and confirms
// it, and that with both forms present it removes both and says so. It matters
// because "could not be read" alone leaves the owner unsure a file remains.
func TestTokenRevokeLocalOnly(t *testing.T) {
	f, h, dir := namedRig(t, "")
	addLocal(t, f, h, dir, "box")
	f.answer = true
	stdout, _, err := f.exec(t, h, "token", "revoke", "box")
	if err != nil || !strings.Contains(stdout, "refuses it") {
		t.Fatalf("revoke: %v\n%s", err, stdout)
	}
	if _, _, err := tokenfile.NamedPath(dir, "box"); err == nil {
		t.Fatal("the token file is still there")
	}

	tok, _ := addLocal(t, f, h, dir, "two")
	plain := strings.Repeat("p", 40)
	if err := os.WriteFile(filepath.Join(dir, "two"), []byte(plain+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err := f.exec(t, h, "token", "revoke", "two")
	if err != nil {
		t.Fatalf("revoke both: %v\n%s", err, stdout)
	}
	if !strings.Contains(stdout, "both two and two.local were removed") || strings.Contains(stdout, "could not be read") {
		t.Errorf("stdout does not say both forms went:\n%s", stdout)
	}
	for _, p := range []string{"two", "two.local"} {
		if _, err := os.Lstat(filepath.Join(dir, p)); !os.IsNotExist(err) {
			t.Errorf("%s remains (%v)", p, err)
		}
	}
	if strings.Contains(stdout+stderr, tok) || strings.Contains(stdout+stderr, plain) {
		t.Error("a value reached an output")
	}
}

// TestTokenAddHelpNamesTheLocalKey pins that the help of --local-only says the
// local key is needed too: without it every request of the token is refused.
func TestTokenAddHelpNamesTheLocalKey(t *testing.T) {
	f, h, _ := namedRig(t, "")
	out, _, err := f.exec(t, h, "token", "add", "--help")
	if err != nil || !strings.Contains(out, "wt-model litellm local-key create") {
		t.Errorf("help (%v) does not name the local key:\n%s", err, out)
	}
}
