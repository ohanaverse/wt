package main

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelmode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tokenfile"
)

// These tests run `wt token import` in-process over a scratch HOME/XDG and the
// fake model server. They pin the framing, the check order, what a refusal
// leaves behind and that the token value reaches no output. Why: a leak here
// prints a secret into an agent's captured terminal (#790's anti-goal).

const impTok = "import-token-0123456789-abcdefghijklmnop" // 40 chars, a valid token

// importRig makes a remote-mode client: config.toml names a fake server that
// accepts serverTok and the token file holds an old token. It returns the
// fake, the token file's path and config.toml's path.
func importRig(t *testing.T, serverTok string) (*fakeModelServer, string, string) {
	t.Helper()
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("HOME", xdg)
	for _, name := range []string{"WT_MODEL_MODE", "WT_MODEL_URL", "WT_MODEL_TOKEN_FILE", "WT_MODEL_TOKEN", "WT_MODEL_CA_FILE"} {
		t.Setenv(name, "")
	}
	f := newFakeModelServer(t)
	f.Token = serverTok
	tokPath := filepath.Join(xdg, "agent-wt", "remote-model-server.token")
	cfgPath := filepath.Join(xdg, "agent-wt", "config.toml")
	if err := os.MkdirAll(filepath.Dir(tokPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tokPath, []byte("old-token-0123456789-abcdefghijklmnopqrs\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf("[model-server]\nmode = \"remote\"\nurl = %q\ntoken_file = %q\n", f.URL, tokPath)
	if err := os.WriteFile(cfgPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return f, tokPath, cfgPath
}

// runImport runs `wt token import args...` with the given stdin and no terminal.
func runImport(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	stubStdinTTY(t, false)
	var buf bytes.Buffer
	root := rootCmdWith(testHooks())
	root.SetIn(strings.NewReader(stdin))
	root.SetOut(&buf)
	root.SetErr(&buf)
	root.SetArgs(append([]string{"token", "import"}, args...))
	err := root.Execute()
	return buf.String(), err
}

// TestTokenImportWritesAnAcceptedToken: the server accepts the piped token;
// the file holds it at 0600, config.toml stays remote with the same url, and
// the output shows the fingerprint, never the token.
func TestTokenImportWritesAnAcceptedToken(t *testing.T) {
	f, tokPath, cfgPath := importRig(t, impTok)
	out, err := runImport(t, impTok+"\n")
	if err != nil {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if mustRead(t, tokPath) != impTok+"\n" {
		t.Errorf("the token file does not hold the imported token")
	}
	if fi, _ := os.Stat(tokPath); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", fi.Mode().Perm())
	}
	if cfg := mustRead(t, cfgPath); !strings.Contains(cfg, `mode = "remote"`) || !strings.Contains(cfg, f.URL) {
		t.Errorf("config.toml lost its mode or url")
	}
	if !strings.Contains(out, tokenfile.Fingerprint(impTok)) || strings.Contains(out, impTok) {
		t.Errorf("the output must show the fingerprint and not the token:\n%s", out)
	}
	if f.count("GET /control/v1/ping") == 0 {
		t.Errorf("the server was never asked")
	}
}

// TestTokenImportRefusalsChangeNothing: each refusal exits 1, names its way
// out, and leaves the token file and config.toml byte for byte as they were.
// Each case is a subtest so the environment a case sets (WT_MODEL_MODE) cannot
// leak into the next case (t.Setenv restores at the subtest's end).
func TestTokenImportRefusalsChangeNothing(t *testing.T) {
	const wrong = "wrong-token-0123456789-abcdefghijklmnopqr"
	cases := []struct {
		name  string
		stdin string
		setup func(f *fakeModelServer)
		env   map[string]string
		want  []string
	}{
		{"refused token", wrong + "\n", nil, nil,
			[]string{"refused this token", tokenfile.Fingerprint(wrong), "nothing was changed", "wt-model token status"}},
		{"unreachable server", impTok + "\n", func(f *fakeModelServer) { f.Close() }, nil,
			[]string{"did not answer", "--no-check", "nothing was changed"}},
		{"truncated input", impTok, nil, nil, []string{modelmode.ImportRuleNoNewline, "nothing was changed"}},
		{"two lines", impTok + "\n" + impTok + "\n", nil, nil, []string{modelmode.ImportRuleOneLine, "nothing was changed"}},
		{"WT_MODEL_MODE local", impTok + "\n", nil, map[string]string{"WT_MODEL_MODE": "local"}, []string{"local", "wt-model token rotate", "nothing was changed"}},
		{"API skew", impTok + "\n", func(f *fakeModelServer) { f.APIMajor++ }, nil, []string{"the check of", "nothing was changed"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, tokPath, cfgPath := importRig(t, impTok)
			for k, v := range c.env {
				t.Setenv(k, v)
			}
			if c.setup != nil {
				c.setup(f)
			}
			tokBefore, cfgBefore := mustRead(t, tokPath), mustRead(t, cfgPath)
			out, err := runImport(t, c.stdin)
			if err == nil || exitcode.Of(err) != 1 {
				t.Errorf("%s: err = %v, want exit 1", c.name, err)
				return
			}
			for _, w := range c.want {
				if !strings.Contains(out+err.Error(), w) {
					t.Errorf("%s: output lacks %q:\n%s%v", c.name, w, out, err)
				}
			}
			if c.name == "API skew" && strings.Contains(out+err.Error(), "--no-check") {
				t.Errorf("%s: a server that is not this one is offered --no-check:\n%s%v", c.name, out, err)
			}
			if mustRead(t, tokPath) != tokBefore || mustRead(t, cfgPath) != cfgBefore {
				t.Errorf("%s: a refusal changed a file", c.name)
			}
		})
	}
}

// TestTokenImportRefusesStoredLocalDespiteEnvOverrides pins the stored-local
// refusal against WT_MODEL_MODE and endpoint overrides. Why: an override must
// not turn an import into a write to the machine that runs the server.
func TestTokenImportRefusesStoredLocalDespiteEnvOverrides(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
	}{
		{"no override", nil},
		{"remote mode", map[string]string{"WT_MODEL_MODE": "remote"}},
		{"native mode", map[string]string{"WT_MODEL_MODE": "native"}},
		{"endpoint", map[string]string{"WT_MODEL_URL": "http://127.0.0.1:1", "WT_MODEL_TOKEN_FILE": "/nonexistent"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, tokPath, cfgPath := importRig(t, impTok)
			body := strings.Replace(mustRead(t, cfgPath), `mode = "remote"`, `mode = "local"`, 1)
			if err := os.WriteFile(cfgPath, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			for name, value := range tc.env {
				t.Setenv(name, value)
			}
			tokBefore, cfgBefore := mustRead(t, tokPath), mustRead(t, cfgPath)
			out, err := runImport(t, impTok+"\n")
			if err == nil || exitcode.Of(err) != 1 || !strings.Contains(out+err.Error(), "stored mode is local") ||
				!strings.Contains(out+err.Error(), "wt-model token rotate") {
				t.Fatalf("err = %v\n%s", err, out)
			}
			if mustRead(t, tokPath) != tokBefore || mustRead(t, cfgPath) != cfgBefore {
				t.Fatal("the stored-local refusal changed a file")
			}
		})
	}
}

// TestTokenImportRefusesATerminalStdin pins both spellings of stdin: no flag
// and --from-file -. Why: either would let a typed token echo into scrollback
// or an agent transcript, and the failReader proves neither is read.
func TestTokenImportRefusesATerminalStdin(t *testing.T) {
	for _, args := range [][]string{nil, {"--from-file", "-"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			_, tokPath, _ := importRig(t, impTok)
			before := mustRead(t, tokPath)
			stubStdinTTY(t, true)
			root := rootCmdWith(testHooks())
			root.SetIn(failReader{t})
			root.SetOut(io.Discard)
			root.SetErr(io.Discard)
			root.SetArgs(append([]string{"token", "import"}, args...))
			err := root.Execute()
			if err == nil || exitcode.Of(err) != 1 || !strings.Contains(err.Error(), "--from-file") || mustRead(t, tokPath) != before {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

// TestTokenImportNoCheck: --no-check saves a token whose server cannot answer
// and says so; the same run without it is refused (above).
func TestTokenImportNoCheck(t *testing.T) {
	f, tokPath, _ := importRig(t, impTok)
	f.Close()
	out, err := runImport(t, impTok+"\n", "--no-check")
	if err != nil || mustRead(t, tokPath) != impTok+"\n" ||
		!strings.Contains(out, "did not answer") || !strings.Contains(out, "unverified") {
		t.Fatalf("err = %v\n%s", err, out)
	}
}

// TestTokenImportNoCheckStillRefusesAReachableUnauthorized pins that
// --no-check relaxes only an unreachable server, never a server's 401. Why:
// otherwise a stale replacement silently destroys a working token file.
func TestTokenImportNoCheckStillRefusesAReachableUnauthorized(t *testing.T) {
	const wrong = "wrong-token-0123456789-abcdefghijklmnopqr"
	_, tokPath, cfgPath := importRig(t, impTok)
	tokBefore, cfgBefore := mustRead(t, tokPath), mustRead(t, cfgPath)
	out, err := runImport(t, wrong+"\n", "--no-check")
	if err == nil || exitcode.Of(err) != 1 || !strings.Contains(out+err.Error(), "refused this token") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if mustRead(t, tokPath) != tokBefore || mustRead(t, cfgPath) != cfgBefore {
		t.Fatal("a reachable 401 under --no-check changed a file")
	}
}

// TestTokenImportNoCheckAcceptedTokenIsNotCalledUnverified pins the successful
// --no-check case: the candidate is still offered to the reachable server and
// no unverified note is printed. Why: the flag must not skip a check that can
// prove the token good or bad.
func TestTokenImportNoCheckAcceptedTokenIsNotCalledUnverified(t *testing.T) {
	f, tokPath, _ := importRig(t, impTok)
	pingsBefore := f.count("GET /control/v1/ping")
	out, err := runImport(t, impTok+"\n", "--no-check")
	if err != nil || mustRead(t, tokPath) != impTok+"\n" {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if f.count("GET /control/v1/ping") <= pingsBefore {
		t.Fatal("--no-check did not offer the candidate token to the server")
	}
	if strings.Contains(out, "unverified") || strings.Contains(out, "not checked") {
		t.Fatalf("an accepted token was called unverified:\n%s", out)
	}
}

// TestTokenImportApplyFailureReportsPossiblePartialWrite forces the config
// lock open to fail after the token step. Why: exit 1 must not claim nothing
// changed when the token is already replaced and config.toml kept the old URL.
func TestTokenImportApplyFailureReportsPossiblePartialWrite(t *testing.T) {
	f, tokPath, cfgPath := importRig(t, impTok)
	body := strings.Replace(mustRead(t, cfgPath), f.URL, "http://127.0.0.1:1", 1)
	if err := os.WriteFile(cfgPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	lockDir, err := os.MkdirTemp("", "wt-import-lock-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(lockDir) })
	ln, err := net.Listen("unix", filepath.Join(lockDir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	if err := os.Symlink(ln.Addr().String(), cfgPath+".lock"); err != nil {
		t.Fatal(err)
	}
	cfgBefore := mustRead(t, cfgPath)
	out, err := runImport(t, impTok+"\n", "--url", f.URL)
	if err == nil || exitcode.Of(err) != 1 {
		t.Fatalf("err = %v\n%s", err, out)
	}
	for _, want := range []string{"token file may already hold the new token", "[model-server] is unchanged", "run the import again"} {
		if !strings.Contains(out+err.Error(), want) {
			t.Errorf("output lacks %q:\n%s%v", want, out, err)
		}
	}
	if mustRead(t, tokPath) != impTok+"\n" {
		t.Fatal("the fixture did not reach the token-written partial state")
	}
	if mustRead(t, cfgPath) != cfgBefore {
		t.Fatal("the fixture did not leave config.toml unchanged")
	}
}

// TestTokenImportIsIdempotent: the same token twice leaves both files as the
// first run left them and exits 0 both times.
func TestTokenImportIsIdempotent(t *testing.T) {
	_, tokPath, cfgPath := importRig(t, impTok)
	if _, err := runImport(t, impTok+"\n"); err != nil {
		t.Fatal(err)
	}
	tok1, cfg1 := mustRead(t, tokPath), mustRead(t, cfgPath)
	if _, err := runImport(t, impTok+"\n"); err != nil || mustRead(t, tokPath) != tok1 || mustRead(t, cfgPath) != cfg1 {
		t.Fatalf("the second import changed something (err %v)", err)
	}
}

// TestTokenImportNotesAnEnvOverride: WT_MODEL_TOKEN_FILE or WT_MODEL_TOKEN set
// in this shell wins over the stored file, so the import will not take effect
// here; one `wt: note:` line says so.
func TestTokenImportNotesAnEnvOverride(t *testing.T) {
	for _, name := range []string{"WT_MODEL_TOKEN_FILE", "WT_MODEL_TOKEN"} {
		importRig(t, impTok)
		t.Setenv(name, "x")
		out, err := runImport(t, impTok+"\n")
		if err != nil || !strings.Contains(out, "wt: note: "+name+" is set") {
			t.Errorf("%s: err = %v\n%s", name, err, out)
		}
		t.Setenv(name, "")
	}
}

// TestTokenImportNeedsAUrlBeforeWriting: no stored url and no --url refuses
// before any file exists; with --url it writes a remote-mode config.
func TestTokenImportNeedsAUrlBeforeWriting(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("HOME", xdg)
	for _, name := range []string{"WT_MODEL_MODE", "WT_MODEL_URL", "WT_MODEL_TOKEN_FILE", "WT_MODEL_TOKEN", "WT_MODEL_CA_FILE"} {
		t.Setenv(name, "")
	}
	f := newFakeModelServer(t)
	f.Token = impTok
	out, err := runImport(t, impTok+"\n")
	if err == nil || exitcode.Of(err) != 1 || !strings.Contains(out+err.Error(), "no model server url is stored here; pass --url") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if _, serr := os.Stat(filepath.Join(xdg, "agent-wt")); serr == nil {
		t.Errorf("a refusal created the config directory")
	}
	out, err = runImport(t, impTok+"\n", "--url", f.URL)
	if err != nil || !strings.Contains(mustRead(t, filepath.Join(xdg, "agent-wt", "config.toml")), `mode = "remote"`) {
		t.Fatalf("err = %v\n%s", err, out)
	}
}

// TestTokenImportRefusesAnUncheckedServer pins a server observation that could
// not make its request (a relative configured ca_file). Why: without --no-check
// an unchecked import must not replace a working token and call it verified.
func TestTokenImportRefusesAnUncheckedServer(t *testing.T) {
	f, tokPath, cfgPath := importRig(t, impTok)
	body := strings.Replace(mustRead(t, cfgPath), f.URL, "https://gpu.example:8787", 1)
	body += "ca_file = \"certs/ca.pem\"\n"
	if err := os.WriteFile(cfgPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	tokBefore, cfgBefore := mustRead(t, tokPath), mustRead(t, cfgPath)
	pingsBefore := f.count("GET /control/v1/ping")
	out, err := runImport(t, impTok+"\n")
	if err == nil || exitcode.Of(err) != 1 {
		t.Fatalf("err = %v\n%s", err, out)
	}
	for _, want := range []string{"was not checked", "ca_file", "--no-check", "nothing was changed"} {
		if !strings.Contains(out+err.Error(), want) {
			t.Errorf("output lacks %q:\n%s%v", want, out, err)
		}
	}
	if f.count("GET /control/v1/ping") != pingsBefore {
		t.Fatal("a request was made despite the unchecked observation")
	}
	if mustRead(t, tokPath) != tokBefore || mustRead(t, cfgPath) != cfgBefore {
		t.Fatal("the unchecked-server refusal changed a file")
	}
}

// TestTokenImportRefusesAnInlineTokenBeforeHandshake pins the legacy inline
// token refusal before the ready line and before stdin is read. Why: importing
// while that key survives would report success but leave every session refused,
// and copy-to must not send a secret to an importer that cannot take effect.
func TestTokenImportRefusesAnInlineTokenBeforeHandshake(t *testing.T) {
	const legacy = "SENTINEL-legacy-inline-token-0123456789"
	_, tokPath, cfgPath := importRig(t, impTok)
	body := mustRead(t, cfgPath) + "token = \"" + legacy + "\"\n"
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	tokBefore, cfgBefore := mustRead(t, tokPath), mustRead(t, cfgPath)
	stubStdinTTY(t, false)
	var out bytes.Buffer
	root := rootCmdWith(testHooks())
	root.SetIn(failReader{t})
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"token", "import", "--handshake"})
	err := root.Execute()
	if err == nil || exitcode.Of(err) != 1 || !strings.Contains(err.Error(), "inline token") {
		t.Fatalf("err = %v\n%s", err, out.String())
	}
	text := out.String() + err.Error()
	if strings.Contains(text, legacy) || strings.Contains(text, "token imported") || strings.Contains(text, modelmode.ImportHandshakeLine) {
		t.Fatalf("the refusal leaked, announced readiness, or claimed success:\n%s", text)
	}
	if mustRead(t, tokPath) != tokBefore || mustRead(t, cfgPath) != cfgBefore {
		t.Fatal("the inline-token refusal changed a file")
	}
}

// TestTokenImportHandshakePrintsTheLineFirst: --handshake prints the ready
// line before reading stdin, so it is the first stdout line even when the
// input is then refused.
func TestTokenImportHandshakePrintsTheLineFirst(t *testing.T) {
	importRig(t, impTok)
	for _, in := range []string{impTok + "\n", "truncated"} {
		out, _ := runImport(t, in, "--handshake")
		if !strings.HasPrefix(out, modelmode.ImportHandshakeLine+"\n") {
			t.Errorf("input of %d bytes: output starts %q", len(in), strings.SplitN(out, "\n", 2)[0])
		}
	}
}

// TestTokenImportRewritesACustomTokenFile: a config whose token_file names
// another path is re-pointed at the remote token path, the old file is left
// alone, and a note says so.
func TestTokenImportRewritesACustomTokenFile(t *testing.T) {
	_, tokPath, cfgPath := importRig(t, impTok)
	other := filepath.Join(filepath.Dir(tokPath), "elsewhere.token")
	if err := os.WriteFile(other, []byte("custom-token-0123456789-abcdefghijklmnop\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	body := strings.Replace(mustRead(t, cfgPath), tokPath, other, 1)
	if err := os.WriteFile(cfgPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	otherBefore := mustRead(t, other)
	out, err := runImport(t, impTok+"\n")
	if err != nil || mustRead(t, other) != otherBefore || !strings.Contains(mustRead(t, cfgPath), tokPath) ||
		!strings.Contains(out, "wt: note: token_file under [model-server] now names") {
		t.Fatalf("err = %v\n%s", err, out)
	}
}

// TestTokenImportReadsAFile: --from-file PATH reads that file.
func TestTokenImportReadsAFile(t *testing.T) {
	_, tokPath, _ := importRig(t, impTok)
	src := filepath.Join(t.TempDir(), "in")
	if err := os.WriteFile(src, []byte(impTok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runImport(t, "", "--from-file", src); err != nil || mustRead(t, tokPath) != impTok+"\n" {
		t.Fatalf("err = %v", err)
	}
}

// TestTokenImportNeverPrintsTheToken: across success, a refused token, an
// unreachable server, a short token (which warns), a framing error and an
// unreadable --from-file, no output or error holds the sentinel token or an
// input byte. Why: #790's anti-goal; an agent captures this terminal.
func TestTokenImportNeverPrintsTheToken(t *testing.T) {
	const sent = "SENTINEL-0123456789-abcdefghijklmnopqrstuvw"
	const short = "SENTINELshort"
	runs := []struct {
		name, stdin, serverTok string
		down                   bool
		args                   []string
	}{
		{"accepted", sent + "\n", sent, false, nil},
		{"refused", sent + "\n", "other-0123456789-abcdefghijklmnopqrstuv", false, nil},
		{"unreachable", sent + "\n", sent, true, nil},
		{"short but accepted", short + "\n", short, false, nil},
		{"truncated", sent, sent, false, nil},
		{"space", "SENTINEL bad\n", sent, false, nil},
		{"unreadable from-file", "", sent, false, []string{"--from-file", filepath.Join(t.TempDir(), "SENTINEL-nofile")}},
		{"positional token", "", sent, false, []string{sent}},
		{"positional token after separator", "", sent, false, []string{"--", sent}},
	}
	for _, r := range runs {
		f, _, _ := importRig(t, r.serverTok)
		if r.down {
			f.Close()
		}
		out, err := runImport(t, r.stdin, r.args...)
		text := out
		if err != nil {
			text += err.Error()
		}
		if strings.Contains(text, "SENTINEL") {
			t.Errorf("%s: a token, input byte or input path appears in the output", r.name)
		}
		if r.name == "short but accepted" && !strings.Contains(text, "shorter than") {
			t.Errorf("a short token drew no warning:\n%s", text)
		}
	}
}

// TestTokenImportPinsThe4KiBEdgeAndTheReadRule runs the CLI at the 4 KiB
// edges and on a --from-file path that opens but cannot be read (a
// directory): 4095 printable bytes plus a newline is imported; 4096 plus a
// newline and the directory are refused with exit 1, the CLI's exact words
// (the read rule, not the reader's text, which would name the path) and an
// untouched token file. Why: #799 - an off-by-one at the limit, or a reader's
// error passed through, would cut a token short or print what a path holds.
func TestTokenImportPinsThe4KiBEdgeAndTheReadRule(t *testing.T) {
	long := strings.Repeat("A", 4095)
	_, tokPath, _ := importRig(t, long)
	if out, err := runImport(t, long+"\n"); err != nil || mustRead(t, tokPath) != long+"\n" {
		t.Fatalf("4096 bytes with the newline: err = %v\n%s", err, out)
	}

	dir := filepath.Join(t.TempDir(), "SENTINEL-dir")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, stdin, want string
		args              []string
	}{
		{"4096 printable plus a newline", strings.Repeat("A", 4096) + "\n",
			"the token input was refused: the input is longer than 4096 bytes; nothing was changed", nil},
		{"a directory as --from-file", "",
			"the token input was refused: the input could not be read; nothing was changed", []string{"--from-file", dir}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, tokPath, _ := importRig(t, impTok)
			before := mustRead(t, tokPath)
			out, err := runImport(t, c.stdin, c.args...)
			if err == nil || exitcode.Of(err) != 1 || err.Error() != c.want {
				t.Fatalf("err = %v, want exit 1 and %q\n%s", err, c.want, out)
			}
			if strings.Contains(out+err.Error(), "SENTINEL") || mustRead(t, tokPath) != before {
				t.Errorf("the path reached the output or the token file changed")
			}
		})
	}
}
