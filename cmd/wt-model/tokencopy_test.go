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
	// What the resolve and known-host seams were asked: the `ssh -G` argv,
	// and the known_hosts entry with the files to search (nil: the default).
	resolveArgvs [][]string
	knownEntries []string
	knownFiles   [][]string
	// knownOnly, when non-nil, makes "known" depend on the entry: only the
	// entries it lists are known (known is then ignored).
	knownOnly []string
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
	h.sshResolve = func(_ context.Context, argv []string) (sshTarget, error) {
		f.mu.Lock()
		f.resolveArgvs = append(f.resolveArgvs, append([]string(nil), argv...))
		f.mu.Unlock()
		return f.target, nil
	}
	h.sshKnownHost = func(_ context.Context, entry string, files []string) (bool, error) {
		f.mu.Lock()
		f.knownEntries = append(f.knownEntries, entry)
		var rec []string
		if files != nil {
			rec = append([]string{}, files...)
		}
		f.knownFiles = append(f.knownFiles, rec)
		f.mu.Unlock()
		if f.knownOnly != nil {
			return slices.Contains(f.knownOnly, entry), nil
		}
		return f.known, nil
	}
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

// fixedSSHOptions is the option list every copy-to ssh run carries after any
// -F FILE: pinned here once so the with- and without-config tests agree.
var fixedSSHOptions = []string{"-T", "-o", "RequestTTY=no", "-o", "RemoteCommand=none", "-o", "ClearAllForwardings=yes", "-o", "PermitLocalCommand=no", "--"}

// sshConfigFile writes an ssh config file (no secret in it) in a fresh
// directory, sets its mode exactly (chmod, not the umask) and returns its path.
func sshConfigFile(t *testing.T, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ssh_config")
	if err := os.WriteFile(p, []byte("Host vm\n  HostName 192.0.2.5\n  UserKnownHostsFile /vm/known_hosts.vms\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestCopyToWithoutSSHConfigEveryCallIsUnchanged pins the three external calls
// of a run with no --ssh-config: the real ssh argv, the `ssh -G` argv and a
// known-hosts lookup in the files the default config names, and a plan with
// no ssh config line. Why: --ssh-config must be opt-in; a run without it
// has to behave byte for byte as before the flag existed.
func TestCopyToWithoutSSHConfigEveryCallIsUnchanged(t *testing.T) {
	f := &fakeSSH{known: true, target: sshTarget{HostName: "client.example", User: "me", Port: "22", KnownHosts: "/elsewhere/known_hosts"}, script: importsAfterReady(nil, "done")}
	out, _, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), "token", "copy-to", "--yes", "me@client.example")
	if err != nil {
		t.Fatal(err)
	}
	want := append(append([]string{"ssh"}, fixedSSHOptions...), "me@client.example", "wt token import --handshake")
	if len(f.argvs) != 1 || !slices.Equal(f.argvs[0], want) {
		t.Errorf("ssh argv = %q\nwant %q", f.argvs, want)
	}
	if wantG := []string{"ssh", "-G", "--", "me@client.example"}; len(f.resolveArgvs) != 1 || !slices.Equal(f.resolveArgvs[0], wantG) {
		t.Errorf("ssh -G argv = %q\nwant %q", f.resolveArgvs, wantG)
	}
	// The default config's own UserKnownHostsFile is where ssh will look, so
	// it is where "known" is looked up too.
	if len(f.knownFiles) != 1 || !slices.Equal(f.knownFiles[0], []string{"/elsewhere/known_hosts"}) || f.knownEntries[0] != "client.example" {
		t.Errorf("known-hosts lookup = %q in %q, want client.example in /elsewhere/known_hosts", f.knownEntries, f.knownFiles)
	}
	if strings.Contains(out, "ssh config") {
		t.Errorf("the plan names an ssh config no one gave:\n%s", out)
	}
}

// TestCopyToSSHConfigGoesFirstInBothSSHCommands: with --ssh-config FILE the
// real ssh argv and the `ssh -G` argv both start `ssh -F FILE`, the fixed
// options and the one remote command follow unchanged, and the plan names the
// file. Why: the plan must resolve the destination with the same config the
// real run uses, or it shows one host and sends the token to another.
func TestCopyToSSHConfigGoesFirstInBothSSHCommands(t *testing.T) {
	cfg := sshConfigFile(t, 0o600)
	f := &fakeSSH{known: true, target: sshTarget{HostName: "192.0.2.5", User: "admin", Port: "22", KnownHosts: "/vm/known_hosts.vms"}, script: importsAfterReady(nil, "done")}
	out, _, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), "token", "copy-to", "--yes", "--ssh-config", cfg, "--remote-wt", "~/.local/bin/wt", "vm")
	if err != nil {
		t.Fatal(err)
	}
	want := append(append([]string{"ssh", "-F", cfg}, fixedSSHOptions...), "vm", "~/.local/bin/wt token import --handshake")
	if len(f.argvs) != 1 || !slices.Equal(f.argvs[0], want) {
		t.Errorf("ssh argv = %q\nwant %q", f.argvs, want)
	}
	if wantG := []string{"ssh", "-F", cfg, "-G", "--", "vm"}; len(f.resolveArgvs) != 1 || !slices.Equal(f.resolveArgvs[0], wantG) {
		t.Errorf("ssh -G argv = %q\nwant %q", f.resolveArgvs, wantG)
	}
	if !strings.Contains(out, "ssh config   "+cfg) || !strings.Contains(out, "admin@192.0.2.5") {
		t.Errorf("the plan does not name the ssh config and the destination it resolves:\n%s", out)
	}
}

// TestCopyToSSHConfigRefusedBeforeSSH: a --ssh-config that is missing, empty,
// a symlink, a directory, or group- or world-writable is refused with exit 1
// before ssh, `ssh -G` or the known-hosts lookup runs. Why: the file decides
// where the token goes and which keys are trusted; one another account can
// write, or that a link can swap, would hand them that decision.
func TestCopyToSSHConfigRefusedBeforeSSH(t *testing.T) {
	good := sshConfigFile(t, 0o600)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"missing":        filepath.Join(t.TempDir(), "absent"),
		"empty":          "",
		"symlink":        link,
		"directory":      t.TempDir(),
		"group-writable": sshConfigFile(t, 0o620),
		"world-writable": sshConfigFile(t, 0o602),
	}
	for name, path := range cases {
		t.Run(name, func(t *testing.T) {
			f := &fakeSSH{known: true, script: importsAfterReady(nil, "done")}
			out, errOut, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), "token", "copy-to", "--yes", "--ssh-config", path, "vm")
			if err == nil || exitcode.Of(err) != 1 || !strings.Contains(err.Error(), "--ssh-config") {
				t.Fatalf("err = %v, want exit 1 naming --ssh-config", err)
			}
			if f.started != 0 || len(f.resolveArgvs) != 0 || len(f.knownEntries) != 0 {
				t.Errorf("ssh started %d, ssh -G ran %d, known-hosts lookups %d; want none", f.started, len(f.resolveArgvs), len(f.knownEntries))
			}
			if strings.Contains(out+errOut+err.Error(), copyTok) {
				t.Errorf("the refusal shows the token")
			}
		})
	}
}

// TestCheckSSHConfigOwnerAndModes pins checkSSHConfig directly: a file owned
// by another uid is refused, and the user's own 0600, 0644 and 0400 files pass
// (readable by others is fine, writable is not). Why: a test cannot chown a
// file to another user, so the owner rule is checked through the uid argument
// the command passes as os.Getuid().
func TestCheckSSHConfigOwnerAndModes(t *testing.T) {
	p := sshConfigFile(t, 0o600)
	if err := checkSSHConfig(p, os.Getuid()+1); err == nil || !strings.Contains(err.Error(), "owned") {
		t.Errorf("another owner: err = %v, want a refusal naming the owner", err)
	}
	for _, mode := range []os.FileMode{0o600, 0o644, 0o400} {
		if err := checkSSHConfig(sshConfigFile(t, mode), os.Getuid()); err != nil {
			t.Errorf("mode %o: %v", mode, err)
		}
	}
}

// TestCopyToSSHConfigKnownHostsComeFromTheConfig: with --ssh-config the
// known-hosts lookup searches the files `ssh -G` names as UserKnownHostsFile;
// a host not found there needs a terminal for ssh's own prompt, --yes never
// overrides that, and with a terminal it proceeds. A config that names no
// file is refused. Why: a VM's key lives in its own known-hosts file, not
// ~/.ssh/known_hosts, so checking the default would refuse a known VM or
// accept a host ssh itself does not know.
func TestCopyToSSHConfigKnownHostsComeFromTheConfig(t *testing.T) {
	cfg := sshConfigFile(t, 0o600)
	target := sshTarget{HostName: "192.0.2.5", User: "admin", Port: "2222", KnownHosts: "/vm/known_hosts.vms /vm/known_hosts2"}

	f := &fakeSSH{known: true, target: target, script: importsAfterReady(nil, "done")}
	if _, _, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), "token", "copy-to", "--yes", "--ssh-config", cfg, "vm"); err != nil {
		t.Fatal(err)
	}
	if len(f.knownFiles) != 1 || !slices.Equal(f.knownFiles[0], []string{"/vm/known_hosts.vms", "/vm/known_hosts2"}) || f.knownEntries[0] != "[192.0.2.5]:2222" {
		t.Errorf("known-hosts lookup = %q in %q", f.knownEntries, f.knownFiles)
	}

	f = &fakeSSH{known: false, target: target, script: importsAfterReady(nil, "done")}
	h := copyHost(t, f, "0.0.0.0:8787")
	h.openTTY = func() (*os.File, error) { return nil, errors.New("no tty") }
	_, _, err := execWTModel(t, h, "token", "copy-to", "--yes", "--ssh-config", cfg, "vm")
	if err == nil || exitcode.Of(err) != 1 || f.started != 0 || !strings.Contains(err.Error(), "known-hosts files") {
		t.Errorf("unknown host, no terminal: err = %v, started = %d", err, f.started)
	}

	f = &fakeSSH{known: false, target: target, script: importsAfterReady(nil, "done")}
	if _, _, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), "token", "copy-to", "--yes", "--ssh-config", cfg, "vm"); err != nil || f.started != 1 {
		t.Errorf("unknown host with a terminal: err = %v, started = %d", err, f.started)
	}

	f = &fakeSSH{known: true, target: sshTarget{HostName: "192.0.2.5", Port: "22"}, script: importsAfterReady(nil, "done")}
	_, _, err = execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), "token", "copy-to", "--yes", "--ssh-config", cfg, "vm")
	if err == nil || exitcode.Of(err) != 1 || f.started != 0 || len(f.knownEntries) != 0 {
		t.Errorf("no UserKnownHostsFile: err = %v, started = %d, lookups = %d", err, f.started, len(f.knownEntries))
	}
}

// TestCopyToSSHConfigRerunKeepsTheConfig: a remote with no stored url fails
// the import, and the rerun copy-to names carries --ssh-config FILE. Why: a
// rerun without it would resolve HOST through the default config and miss
// the host the first run reached.
func TestCopyToSSHConfigRerunKeepsTheConfig(t *testing.T) {
	cfg := sshConfigFile(t, 0o600)
	f := &fakeSSH{known: true, target: sshTarget{HostName: "192.0.2.5", Port: "22", KnownHosts: "/vm/known_hosts.vms"}, waitErr: errors.New("exit status 1"), script: importsAfterReady(nil, "wt: no model server url is stored here")}
	_, _, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), "token", "copy-to", "--yes", "--ssh-config", cfg, "vm")
	if want := "wt-model token copy-to --ssh-config " + cfg + " --url http://THIS-HOST:8787 vm"; err == nil || exitcode.Of(err) != 2 || !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v\nwant it to contain %q", err, want)
	}
}

// TestParseSSHG reads `ssh -G` output: hostname, user, port and the raw
// userknownhostsfile value; output with no hostname is an error. Why: the
// real resolve refuses to run in a test binary, so its parsing is pinned here.
func TestParseSSHG(t *testing.T) {
	out := "user admin\nhostname 192.0.2.5\nport 2222\nhashknownhosts no\nglobalknownhostsfile /etc/ssh/ssh_known_hosts\nuserknownhostsfile /vm/known_hosts.vms /vm/kh2\n"
	got, err := parseSSHG(out)
	want := sshTarget{HostName: "192.0.2.5", User: "admin", Port: "2222", KnownHosts: "/vm/known_hosts.vms /vm/kh2", GlobalKnownHosts: "/etc/ssh/ssh_known_hosts"}
	if err != nil || got != want {
		t.Errorf("parseSSHG = %+v, %v; want %+v", got, err, want)
	}
	if _, err := parseSSHG("user admin\nport 22\n"); err == nil {
		t.Error("output with no hostname was accepted")
	}
	got, err = parseSSHG(out + "hostkeyalias myvm\n")
	want.HostKeyAlias = "myvm"
	if err != nil || got != want {
		t.Errorf("with hostkeyalias: parseSSHG = %+v, %v; want %+v", got, err, want)
	}
}

// TestCopyToHostKeyAliasIsTheKnownHostsEntry: when `ssh -G` reports a
// HostKeyAlias, the known-hosts lookup uses that alias verbatim (as ssh does,
// no [host]:port form), with and without --ssh-config: a known HostName but an
// unknown alias is an unknown host (refused with no terminal, even with --yes),
// a known alias proceeds, and with no alias the entry is the old one. Why: ssh
// verifies the key under the alias; checking the HostName instead let a
// config with HostKeyAlias and StrictHostKeyChecking accept-new pass the check
// while ssh silently accepted an unverified key (fail-open).
func TestCopyToHostKeyAliasIsTheKnownHostsEntry(t *testing.T) {
	cfg := sshConfigFile(t, 0o600)
	withAlias := sshTarget{HostName: "192.0.2.5", User: "admin", Port: "2222", KnownHosts: "/vm/known_hosts.vms", HostKeyAlias: "myvm"}
	for mode, flags := range map[string][]string{"default config": nil, "--ssh-config": {"--ssh-config", cfg}} {
		t.Run(mode, func(t *testing.T) {
			args := func() []string {
				return append(append([]string{"token", "copy-to", "--yes"}, flags...), "vm")
			}
			f := &fakeSSH{target: withAlias, knownOnly: []string{"[192.0.2.5]:2222", "192.0.2.5"}, script: importsAfterReady(nil, "done")}
			h := copyHost(t, f, "0.0.0.0:8787")
			h.openTTY = func() (*os.File, error) { return nil, errors.New("no tty") }
			_, _, err := execWTModel(t, h, args()...)
			if err == nil || exitcode.Of(err) != 1 || f.started != 0 || !slices.Equal(f.knownEntries, []string{"myvm"}) {
				t.Errorf("alias unknown, HostName known, no terminal: err = %v, started = %d, entries = %q", err, f.started, f.knownEntries)
			}

			f = &fakeSSH{target: withAlias, knownOnly: []string{"myvm"}, script: importsAfterReady(nil, "done")}
			if _, _, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), args()...); err != nil || f.started != 1 {
				t.Errorf("alias known: err = %v, started = %d", err, f.started)
			}

			noAlias := withAlias
			noAlias.HostKeyAlias = ""
			f = &fakeSSH{target: noAlias, knownOnly: []string{"[192.0.2.5]:2222"}, script: importsAfterReady(nil, "done")}
			if _, _, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), args()...); err != nil || f.started != 1 || !slices.Equal(f.knownEntries, []string{"[192.0.2.5]:2222"}) {
				t.Errorf("no alias: err = %v, started = %d, entries = %q", err, f.started, f.knownEntries)
			}
		})
	}
}

// TestCopyToSSHConfigRefusesARelativeKnownHostsPath: `ssh -G` prints
// userknownhostsfile unquoted, so "/tmp/a b/kh" arrives as "/tmp/a" and the
// relative "b/kh"; any field other than `none` that is not absolute (or ~/)
// is refused with exit 1 before any lookup or ssh. Why: a relative piece
// resolves against the cwd, and a split path could be read as other files,
// either of which might wrongly make the host known.
func TestCopyToSSHConfigRefusesARelativeKnownHostsPath(t *testing.T) {
	cfg := sshConfigFile(t, 0o600)
	for _, kh := range []string{"/tmp/a b/kh", "known_hosts", "/vm/kh none ./kh"} {
		f := &fakeSSH{known: true, target: sshTarget{HostName: "192.0.2.5", Port: "22", KnownHosts: kh}, script: importsAfterReady(nil, "done")}
		_, _, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), "token", "copy-to", "--yes", "--ssh-config", cfg, "vm")
		if err == nil || exitcode.Of(err) != 1 || f.started != 0 || len(f.knownEntries) != 0 || !strings.Contains(err.Error(), "known-hosts file list") {
			t.Errorf("%q: err = %v, started = %d, lookups = %d", kh, err, f.started, len(f.knownEntries))
		}
	}
	f := &fakeSSH{known: true, target: sshTarget{HostName: "192.0.2.5", Port: "22", KnownHosts: "/vm/kh none ~/kh"}, script: importsAfterReady(nil, "done")}
	if _, _, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), "token", "copy-to", "--yes", "--ssh-config", cfg, "vm"); err != nil || f.started != 1 {
		t.Errorf("absolute, none and ~/ fields: err = %v, started = %d", err, f.started)
	}
}

// TestKnownHostsChecks pins the ssh-keygen calls a known-hosts lookup makes:
// no files named is the one plain `ssh-keygen -F ENTRY` of old; named files
// are searched one `-f FILE` each, a leading ~/ expanded, a missing file (or
// `none`) skipped (ssh-keygen exits 255 on one, which would read as an
// error), and a stat error is an error. Why: the real lookup refuses to run
// in a test binary.
func TestKnownHostsChecks(t *testing.T) {
	exists := func(p string) (bool, error) {
		switch p {
		case "/home/u/kh", "/vm/known_hosts.vms", "none": // a file named none in the cwd must not count
			return true, nil
		case "/broken":
			return false, errors.New("permission denied")
		}
		return false, nil
	}
	got, err := knownHostsChecks("[192.0.2.5]:2222", nil, "/home/u", exists)
	if want := [][]string{{"ssh-keygen", "-F", "[192.0.2.5]:2222"}}; err != nil || !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("no files: %q, %v", got, err)
	}
	got, err = knownHostsChecks("vm.example", []string{"~/kh", "/vm/missing", "/vm/known_hosts.vms"}, "/home/u", exists)
	want := [][]string{{"ssh-keygen", "-F", "vm.example", "-f", "/home/u/kh"}, {"ssh-keygen", "-F", "vm.example", "-f", "/vm/known_hosts.vms"}}
	if err != nil || !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("files: %q, %v\nwant %q", got, err, want)
	}
	if got, err := knownHostsChecks("vm.example", []string{"/vm/missing", "none"}, "/home/u", exists); err != nil || len(got) != 0 {
		t.Errorf("only missing files: %q, %v; want no lookup (unknown host)", got, err)
	}
	if _, err := knownHostsChecks("vm.example", []string{"/broken"}, "/home/u", exists); err == nil {
		t.Error("a stat error was not an error")
	}
	// Two neighbours whose join exists may be one path with a space: refused.
	if got, err := knownHostsChecks("vm.example", []string{"/tmp/a", "/b/kh"}, "", func(p string) (bool, error) { return p == "/tmp/a /b/kh", nil }); err == nil {
		t.Errorf("an ambiguous split was accepted: %q", got)
	}
	// A relative field (a split "/tmp/a b/kh", or ~/ with no home) is an
	// error, never a lookup against the cwd.
	for _, files := range [][]string{{"/vm/known_hosts.vms", "b/kh"}, {"~/kh"}} {
		if got, err := knownHostsChecks("vm.example", files, "", func(string) (bool, error) { return true, nil }); err == nil {
			t.Errorf("%q: relative path accepted: %q", files, got)
		}
	}
}

// TestRerunPathQuotesWhatTheShellWouldSplit: a safe path is printed as is; one
// with a space or a quote is one single-quoted shell word. Why: the rerun is
// meant to be pasted, and Clean alone would collapse the spaces of the path.
func TestRerunPathQuotesWhatTheShellWouldSplit(t *testing.T) {
	for in, want := range map[string]string{
		"/home/me/vm/ssh_config":     "/home/me/vm/ssh_config",
		"/home/me/my vm/ssh_config":  "'/home/me/my vm/ssh_config'",
		"/home/me/it's/ssh_config":   `'/home/me/it'\''s/ssh_config'`,
		"/home/me/a  b/ssh\x1b_conf": "'/home/me/a  b/ssh_conf'",
	} {
		if got := rerunPath(in); got != want {
			t.Errorf("rerunPath(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestCopyToLooksUpDefaultAndGlobalKnownHostsFiles: a run with no --ssh-config
// searches the files the default config names (not just ~/.ssh/known_hosts),
// and both modes add GlobalKnownHostsFile, which ssh also consults. Why: a
// host known only in a file ssh does not read, or unknown in the file it does,
// must not decide whether --yes may send the token.
func TestCopyToLooksUpDefaultAndGlobalKnownHostsFiles(t *testing.T) {
	cfg := sshConfigFile(t, 0o600)
	target := sshTarget{HostName: "192.0.2.5", Port: "22", KnownHosts: "/vm/kh", GlobalKnownHosts: "/etc/ssh/ssh_known_hosts /etc/ssh/ssh_known_hosts2"}
	want := []string{"/vm/kh", "/etc/ssh/ssh_known_hosts", "/etc/ssh/ssh_known_hosts2"}
	for _, args := range [][]string{{"--yes", "vm"}, {"--yes", "--ssh-config", cfg, "vm"}} {
		f := &fakeSSH{known: true, target: target, script: importsAfterReady(nil, "done")}
		if _, _, err := execWTModel(t, copyHost(t, f, "0.0.0.0:8787"), append([]string{"token", "copy-to"}, args...)...); err != nil {
			t.Fatal(err)
		}
		if len(f.knownFiles) != 1 || !slices.Equal(f.knownFiles[0], want) {
			t.Errorf("%q: known-hosts files = %q, want %q", args, f.knownFiles, want)
		}
	}
}

// TestCheckSSHConfigRefusesInclude: a config with an Include line (any case,
// with a space, tab or = after the keyword) is refused. Why: the included file
// and its directory are not checked, and whoever can write them controls
// ProxyCommand, Match exec and HostName, so where the token goes.
func TestCheckSSHConfigRefusesInclude(t *testing.T) {
	for _, line := range []string{"Include /tmp/x.conf", "  include\t/tmp/x.conf", "INCLUDE=/tmp/x.conf"} {
		p := filepath.Join(t.TempDir(), "ssh_config")
		if err := os.WriteFile(p, []byte("Host vm\n"+line+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := checkSSHConfig(p, os.Getuid()); err == nil || !strings.Contains(err.Error(), "Include") {
			t.Errorf("%q: err = %v, want a refusal naming Include", line, err)
		}
	}
}
