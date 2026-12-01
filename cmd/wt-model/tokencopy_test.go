package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/cli"
	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelmode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/servestate"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tokenfile"
)

// These tests run `wt-model token copy-to` over a fake ssh seam: the token is
// written only after the ready line, never reaches argv, env or any output,
// and every other refusal sends nothing. Why: the token goes to a program on
// another machine; sending it early, to the wrong program or into a log is the
// failure #790 exists to prevent.

const copyTok = "COPYTOKEN-0123456789-abcdefghijklmnopqrstuv" // 43 chars

// recordedStdin is what the fake remote's stdin received.
type recordedStdin struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	closed chan struct{}
	once   sync.Once
}

func newRecordedStdin() *recordedStdin { return &recordedStdin{closed: make(chan struct{})} }
func (r *recordedStdin) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.Write(p)
}
func (r *recordedStdin) Close() error { r.once.Do(func() { close(r.closed) }); return nil }
func (r *recordedStdin) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.String()
}

// remoteScript plays the remote end: out is what ssh's stdout yields, in what
// its stdin received.
type remoteScript func(out io.Writer, in *recordedStdin)

// importsAfterReady prints banner lines, the ready line, waits for stdin to
// close, then prints result lines and exits.
func importsAfterReady(banner []string, result ...string) remoteScript {
	return func(out io.Writer, in *recordedStdin) {
		for _, b := range banner {
			fmt.Fprintln(out, b)
		}
		fmt.Fprintln(out, modelmode.ImportHandshakeLine)
		<-in.closed
		for _, r := range result {
			fmt.Fprintln(out, r)
		}
	}
}

type fakeSSH struct {
	mu      sync.Mutex
	argvs   [][]string
	envs    [][]string
	in      *recordedStdin
	killed  bool
	script  remoteScript
	waitErr error
	target  sshTarget
	known   bool
	tls     bool
	started int
}

type fakeSession struct {
	f    *fakeSSH
	out  *io.PipeReader
	done chan struct{}
}

func (s *fakeSession) Stdin() io.WriteCloser { return s.f.in }
func (s *fakeSession) Stdout() io.Reader     { return s.out }
func (s *fakeSession) Kill() {
	s.f.mu.Lock()
	s.f.killed = true
	s.f.mu.Unlock()
	s.out.Close()
	s.f.in.Close()
}
func (s *fakeSession) Wait() error { <-s.done; return s.f.waitErr }

// copyHost is a host wired to a fake ssh and a token file holding copyTok.
func copyHost(t *testing.T, f *fakeSSH, listen string) *host {
	t.Helper()
	h := testHost()
	tokPath := filepath.Join(t.TempDir(), "server.token")
	if err := os.WriteFile(tokPath, []byte(copyTok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.in = newRecordedStdin()
	if f.target == (sshTarget{}) {
		f.target = sshTarget{HostName: "client.example", User: "me", Port: "22"}
	}
	h.serverToken = func(context.Context, servestate.Store) (serverTokenInfo, error) {
		return serverTokenInfo{Path: tokPath, Listen: listen, TLS: f.tls}, nil
	}
	h.sshResolve = func(context.Context, string) (sshTarget, error) { return f.target, nil }
	h.sshKnownHost = func(context.Context, string) (bool, error) { return f.known, nil }
	h.sshHandshakeTimeout = 2 * time.Second
	h.sshStart = func(_ context.Context, argv, env []string) (sshSession, error) {
		f.mu.Lock()
		f.argvs = append(f.argvs, append([]string(nil), argv...))
		f.envs = append(f.envs, append([]string(nil), env...))
		f.started++
		f.mu.Unlock()
		pr, pw := io.Pipe()
		s := &fakeSession{f: f, out: pr, done: make(chan struct{})}
		go func() { f.script(pw, f.in); pw.Close(); close(s.done) }()
		return s, nil
	}
	h.confirmChange = func(string) (bool, error) { return true, nil }
	h.openTTY = func() (*os.File, error) { return os.Open(os.DevNull) }
	return h
}

// TestCopyToWritesTheTokenOnlyAfterTheReadyLine pins the success path: banner
// lines are skipped, the ready line is waited for, and only then the token and
// a newline reach the remote's stdin; the fingerprint and the remote's result
// are shown. Why: a remote shell that has not announced itself must never get
// the secret.
func TestCopyToWritesTheTokenOnlyAfterTheReadyLine(t *testing.T) {
	f := &fakeSSH{known: true, script: importsAfterReady([]string{"Last login: Mon", "Warning: banner"}, "wt: token imported: fingerprint 11111111")}
	out, errOut, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), "token", "copy-to", "--yes", "me@client.example")
	if err != nil {
		t.Fatalf("err = %v\n%s%s", err, out, errOut)
	}
	if got := f.in.String(); got != copyTok+"\n" {
		t.Errorf("the remote's stdin did not receive exactly the token and a newline")
	}
	if !strings.Contains(out, tokenfile.Fingerprint(copyTok)) || !strings.Contains(out, "wt: token imported") {
		t.Errorf("stdout lacks the fingerprint or the remote's result:\n%s", out)
	}
}

// TestCopyToSendsNothingUnlessTheRemoteSaysReady: a remote that never prints
// the line, prints another one, closes at once, or only echoes what it is sent
// gets nothing, ssh is killed, and the exit is 2 naming what was seen.
func TestCopyToSendsNothingUnlessTheRemoteSaysReady(t *testing.T) {
	scripts := map[string]remoteScript{
		"silent": func(out io.Writer, in *recordedStdin) { <-in.closed },
		"another line": func(out io.Writer, in *recordedStdin) {
			fmt.Fprintln(out, "bash: wt: command not found")
			<-in.closed
		},
		"exits at once": func(io.Writer, *recordedStdin) {},
		"echoes stdin":  func(out io.Writer, in *recordedStdin) { <-in.closed; fmt.Fprintln(out, in.String()) },
	}
	for name, s := range scripts {
		f := &fakeSSH{known: true, script: s}
		h := copyHost(t, f, "0.0.0.0:8787")
		h.sshHandshakeTimeout = 100 * time.Millisecond
		out, errOut, err := execWTModel(t, h, "token", "copy-to", "--yes", "client.example")
		if got := f.in.String(); got != "" {
			t.Errorf("%s: %d bytes were sent before the ready line", name, len(got))
		}
		if err == nil || exitcode.Of(err) != 2 {
			t.Errorf("%s: err = %v, want exit 2", name, err)
			continue // the checks below read err.Error()
		}
		if !f.killed && name != "exits at once" {
			t.Errorf("%s: ssh was not killed", name)
		}
		if name == "another line" && !strings.Contains(err.Error()+out+errOut, "command not found") {
			t.Errorf("what the remote said was not relayed")
		}
		if !strings.Contains(err.Error(), "--remote-wt") {
			t.Errorf("%s: no hint to pass --remote-wt", name)
		}
	}
}

// TestCopyToHostAllowlist: hosts outside the allowlist, a leading dash, and
// bad --remote-wt/--url characters are refused (exit 1) before ssh is started.
func TestCopyToHostAllowlist(t *testing.T) {
	bad := [][]string{
		{"-oProxyCommand=x"}, {"me@-evil"}, {"host name"}, {"host;rm"}, {"host$(x)"}, {"a@b@c"}, {"[::1"}, {"host\nx"},
		{"--", "-oProxyCommand=x"}, {"--", "-evil@host"}, // past cobra's flag parsing: only validHost can refuse these
		{"--remote-wt", "wt; rm", "host"}, {"--remote-wt", "w t", "host"}, {"--url", "http://u:p@h:1", "host"}, {"--url", "http://h:1/$(x)", "host"},
	}
	for _, a := range bad {
		f := &fakeSSH{known: true, script: importsAfterReady(nil)}
		_, _, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), append([]string{"token", "copy-to", "--yes"}, a...)...)
		if err == nil || exitcode.Of(err) != 1 || f.started != 0 {
			t.Errorf("%q: err = %v, started = %d, want exit 1 and no ssh", a, err, f.started)
		}
	}
	for _, ok := range []string{"host", "me@host.example", "10.0.0.5", "me@[fe80::1]"} {
		f := &fakeSSH{known: true, script: importsAfterReady(nil, "done")}
		if _, _, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), "token", "copy-to", "--yes", ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
}

// TestCopyToUnknownHostWithYesIsRefused: an unknown host needs a terminal for
// ssh's own prompt; --yes never overrides that. With a terminal it proceeds.
func TestCopyToUnknownHostWithYesIsRefused(t *testing.T) {
	f := &fakeSSH{known: false, script: importsAfterReady(nil, "done")}
	h := copyHost(t, f, "0.0.0.0:8787")
	h.openTTY = func() (*os.File, error) { return nil, errors.New("no tty") }
	_, _, err := execWTModel(t, h, "token", "copy-to", "--yes", "newhost")
	if err == nil || exitcode.Of(err) != 1 || f.started != 0 || !strings.Contains(err.Error(), "known_hosts") {
		t.Fatalf("err = %v, started = %d", err, f.started)
	}
	f2 := &fakeSSH{known: false, script: importsAfterReady(nil, "done")}
	if _, _, err := execWTModel(t, copyHost(t, f2, "0.0.0.0:8787"), "token", "copy-to", "--yes", "newhost"); err != nil {
		t.Errorf("with a terminal: %v", err)
	}
}

// TestCopyToFixedOptionList pins the whole argv, including a shell-quoted URL.
// Why: a remote command is interpreted by the login shell, and an unquoted
// bracketed IPv6 URL is a zsh glob that aborts before the importer starts.
func TestCopyToFixedOptionList(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"dns and remote wt", []string{"--remote-wt", "~/.local/bin/wt", "--url", "http://server.example:8787", "me@client.example"},
			"~/.local/bin/wt token import --handshake --url 'http://server.example:8787'"},
		{"IPv6 URL", []string{"--url", "http://[2001:db8::10]:8787", "me@client.example"},
			"wt token import --handshake --url 'http://[2001:db8::10]:8787'"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeSSH{known: true, script: importsAfterReady(nil, "done")}
			_, _, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), append([]string{"token", "copy-to", "--yes"}, tc.args...)...)
			want := []string{"ssh", "-T", "-o", "RequestTTY=no", "-o", "RemoteCommand=none", "-o", "ClearAllForwardings=yes", "-o", "PermitLocalCommand=no", "--",
				"me@client.example", tc.want}
			if err != nil || len(f.argvs) != 1 || !slices.Equal(f.argvs[0], want) {
				t.Fatalf("err = %v\nargv = %q\nwant %q", err, f.argvs, want)
			}
		})
	}
}

// TestCopyToRedactsRemoteOutput: a remote that echoes the token, in a line of
// its own or inside a longer one, and a long or control-laden line, is relayed
// with the token as [redacted], one flattened line each, at most 4 lines.
func TestCopyToRedactsRemoteOutput(t *testing.T) {
	f := &fakeSSH{known: true, waitErr: errors.New("exit status 1"), script: func(out io.Writer, in *recordedStdin) {
		fmt.Fprintln(out, modelmode.ImportHandshakeLine)
		<-in.closed
		fmt.Fprintln(out, "bad: "+in.String())
		fmt.Fprintln(out, "\x1b[31mred\x1b[0m "+strings.Repeat("x", 500))
		for i := 0; i < 8; i++ {
			fmt.Fprintf(out, "line %d\n", i)
		}
	}}
	out, errOut, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), "token", "copy-to", "--yes", "client.example")
	text := out + errOut
	if err != nil {
		text += err.Error()
	}
	if err == nil || exitcode.Of(err) != 2 || strings.Contains(text, copyTok) || strings.Contains(text, "\x1b") || !strings.Contains(text, "[redacted]") {
		t.Fatalf("err = %v\n%s", err, text)
	}
	if strings.Contains(text, "line 7") || strings.Contains(text, strings.Repeat("x", 300)) {
		t.Errorf("the relay is not bounded:\n%s", text)
	}
}

// TestCopyToNeverPutsTheTokenInArgvOrEnv plants the token in two inherited
// values and inspects the exact child environment recorded by the ssh seam.
// Why: ssh SendEnv can forward a token-bearing value before the handshake;
// filtering only argv or scanning an environment without the token proves nothing.
func TestCopyToNeverPutsTheTokenInArgvOrEnv(t *testing.T) {
	t.Setenv("ANTHROPIC_AUTH_TOKEN", copyTok)
	t.Setenv("ANTHROPIC_CUSTOM_HEADERS", "x-wt-model-token: "+copyTok)
	t.Setenv("COPY_TO_KEEP", "ordinary-value")
	f := &fakeSSH{known: true, script: importsAfterReady(nil, "done")}
	if _, _, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), "token", "copy-to", "--yes", "client.example"); err != nil {
		t.Fatal(err)
	}
	if len(f.envs) != 1 {
		t.Fatalf("recorded %d child environments, want 1", len(f.envs))
	}
	kept := false
	for _, a := range f.argvs {
		for _, s := range a {
			if strings.Contains(s, copyTok) {
				t.Errorf("the token is in ssh's argv")
			}
		}
	}
	for _, e := range f.envs[0] {
		if strings.Contains(e, copyTok) {
			t.Errorf("the token is in ssh's child environment")
		}
		if e == "COPY_TO_KEEP=ordinary-value" {
			kept = true
		}
	}
	if !kept {
		t.Error("sanitizing the child environment dropped an unrelated variable")
	}
}

// TestCopyToPlanApprovalAndDryRun: --dry-run prints the plan (destination
// resolved by ssh -G, remote program, fingerprint, url) and starts no ssh; a
// no-terminal run without --yes is exit 3; a declined question is exit 3; a
// loopback-only listen draws a warning before anything is sent.
func TestCopyToPlanApprovalAndDryRun(t *testing.T) {
	f := &fakeSSH{known: true, script: importsAfterReady(nil, "done")}
	out, _, err := execWTModel(t, copyHost(t, f, "127.0.0.1:8787"), "token", "copy-to", "--dry-run", "alias-host")
	for _, w := range []string{"me@client.example", "wt token import --handshake", tokenfile.Fingerprint(copyTok)} {
		if err != nil || !strings.Contains(out, w) {
			t.Errorf("dry run: err = %v, output lacks %q:\n%s", err, w, out)
		}
	}
	if f.started != 0 || strings.Contains(out, copyTok) {
		t.Errorf("a dry run started ssh or printed the token")
	}
	h := copyHost(t, f, "127.0.0.1:8787")
	h.confirmChange = func(string) (bool, error) { return false, cli.ErrNoTerminal }
	_, errOut, err := execWTModel(t, h, "token", "copy-to", "alias-host")
	if exitcode.Of(err) != 3 || f.started != 0 || !strings.Contains(errOut, "wt-model: warning:") {
		t.Errorf("no terminal: err = %v, started = %d, stderr = %q", err, f.started, errOut)
	}
	h.confirmChange = func(string) (bool, error) { return false, nil }
	if _, _, err := execWTModel(t, h, "token", "copy-to", "alias-host"); exitcode.Of(err) != 3 || f.started != 0 {
		t.Errorf("declined: err = %v, started = %d", err, f.started)
	}
}

// TestCopyToLoopbackWarning: a server that listens on loopback only draws the
// warning (a client on another machine cannot reach it), and one that listens
// on a wildcard or a LAN address draws none. A dry run keeps ssh out of it.
func TestCopyToLoopbackWarning(t *testing.T) {
	for listen, warn := range map[string]bool{
		"127.0.0.1:8787": true, "localhost:8787": true, "[::1]:8787": true,
		"0.0.0.0:8787": false, "[::]:8787": false, "192.0.2.7:8787": false,
	} {
		f := &fakeSSH{known: true, script: importsAfterReady(nil)}
		_, errOut, err := execWTModel(t, copyHost(t, f, listen), "token", "copy-to", "--dry-run", "client.example")
		got := strings.Contains(errOut, "wt-model: warning:")
		if err != nil || got != warn {
			t.Errorf("listen %s: err = %v, warning = %v, want %v\n%s", listen, err, got, warn, errOut)
		}
	}
}

// TestCopyToRemoteFailureWithoutUrlNamesTheRerun pins the rerun scheme and TLS
// trust step. Why: advising http:// against a TLS listener sends the bearer
// token unencrypted on the next attempt instead of fixing onboarding.
func TestCopyToRemoteFailureWithoutUrlNamesTheRerun(t *testing.T) {
	for _, tc := range []struct {
		name string
		tls  bool
		want string
	}{
		{"plain", false, "wt-model token copy-to --url http://THIS-HOST:8787 client.example"},
		{"TLS", true, "wt-model token copy-to --url https://THIS-HOST:8787 client.example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeSSH{known: true, tls: tc.tls, waitErr: errors.New("exit status 1"), script: importsAfterReady(nil, "wt: no model server url is stored here; pass --url URL; nothing was changed")}
			_, _, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), "token", "copy-to", "--yes", "client.example")
			if err == nil || exitcode.Of(err) != 2 || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v", err)
			}
			if tc.tls && (!strings.Contains(err.Error(), "ca_file") || strings.Contains(err.Error(), "http://")) {
				t.Fatalf("TLS rerun lacks CA guidance or downgrades to http: %v", err)
			}
		})
	}
}
