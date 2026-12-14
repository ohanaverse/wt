package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelmode"
)

const peerToken = "peer-token-0123456789abcdef-0123456789" // at least tokenfile.MinLength

// writeTokenDir makes a 0700 token directory holding one 0600 token file.
func writeTokenDir(t *testing.T, dir, name, token string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
}

// pingStatus answers the status of an authenticated ping with the bearer.
func pingStatus(t *testing.T, addr, bearer string) int {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), "GET", "http://"+addr+"/control/v1/ping", nil)
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// TestResolveTokenDir pins the directory rule of spec 4.2: a given flag wins
// (absolute, even when it does not exist), an empty given flag is off, and an
// unset flag is "tokens" under the wt-model home, never next to the token file.
// It matters because a wrong directory would let a stray folder next to a
// custom token file become a source of valid tokens.
func TestResolveTokenDir(t *testing.T) {
	seedConfig(t, true)
	home := config.ModelHome()
	if home == "" {
		t.Fatal("no wt-model home under the scratch config home")
	}
	if got, want := resolveTokenDir("", false), filepath.Join(home, "tokens"); got != want {
		t.Errorf("unset flag = %q, want %q", got, want)
	}
	if got := resolveTokenDir("", true); got != "" {
		t.Errorf(`--token-dir "" = %q, want off ("")`, got)
	}
	d := filepath.Join(t.TempDir(), "elsewhere")
	if got := resolveTokenDir(d, true); got != d {
		t.Errorf("flag = %q, want %q", got, d)
	}
	if got := resolveTokenDir("rel/tokens", true); !filepath.IsAbs(got) || !strings.HasSuffix(got, "rel/tokens") {
		t.Errorf("relative flag = %q, want an absolute path ending rel/tokens", got)
	}
}

// TestServeNamedTokensThroughTokenDir pins the serve wiring end to end:
// with --token-dir a named token authenticates beside the default, an unknown
// value is still 401, the startup line and serve.json name the directory, and
// a directory that appears after the start is picked up without a restart. It
// matters because this is where the reloader meets the real server.
func TestServeNamedTokensThroughTokenDir(t *testing.T) {
	seedConfig(t, true)
	dir := filepath.Join(t.TempDir(), "tokens")
	rt := testRuntime(t)
	readErr, _, stop := serveUntilListeningArgs(t, testHost(), rt, writeToken(t, 0o600), "--token-dir", dir)
	addr := listeningAddr(t, readErr())

	if got := pingStatus(t, addr, "tok-abc"); got != 200 {
		t.Errorf("default token = %d, want 200", got)
	}
	if got := pingStatus(t, addr, peerToken); got != 401 {
		t.Errorf("named token before its directory exists = %d, want 401", got)
	}
	writeTokenDir(t, dir, "peer", peerToken)
	deadline := time.Now().Add(10 * time.Second)
	for pingStatus(t, addr, peerToken) != 200 {
		if time.Now().After(deadline) {
			t.Fatal("named token never accepted after the directory appeared")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if got := pingStatus(t, addr, "nope-nope-nope"); got != 401 {
		t.Errorf("unknown token = %d, want 401", got)
	}
	rec, ok, err := rt.Record.Read()
	if err != nil || !ok || rec.TokenDir != dir {
		t.Errorf("record = %+v (ok %v, err %v), want TokenDir %q", rec, ok, err, dir)
	}
	if !strings.Contains(readErr(), "named client tokens are read from "+dir) {
		t.Errorf("no startup line naming %s in %q", dir, readErr())
	}
	if strings.Contains(readErr(), peerToken) {
		t.Error("stderr holds a token value")
	}
	if err := stop(); err != nil {
		t.Fatalf("serve returned %v", err)
	}
}

// TestServeTokenDirEmptyTurnsNamedTokensOff pins that --token-dir "" leaves
// the token file the only token even when the default directory holds a valid
// named token, says so on stderr, and leaves token_dir out of the record. It
// matters because it is the documented way back to the single-token server.
func TestServeTokenDirEmptyTurnsNamedTokensOff(t *testing.T) {
	seedConfig(t, true)
	writeTokenDir(t, filepath.Join(config.ModelHome(), "tokens"), "peer", peerToken)
	rt := testRuntime(t)
	readErr, _, stop := serveUntilListeningArgs(t, testHost(), rt, writeToken(t, 0o600), "--token-dir", "")
	addr := listeningAddr(t, readErr())
	if got := pingStatus(t, addr, peerToken); got != 401 {
		t.Errorf("named token with named tokens off = %d, want 401", got)
	}
	if got := pingStatus(t, addr, "tok-abc"); got != 200 {
		t.Errorf("default token = %d, want 200", got)
	}
	rec, ok, err := rt.Record.Read()
	if err != nil || !ok || rec.TokenDir != "" {
		t.Errorf("record = %+v (ok %v, err %v), want no TokenDir", rec, ok, err)
	}
	if !strings.Contains(readErr(), "named client tokens are off") {
		t.Errorf("no off line in %q", readErr())
	}
	if err := stop(); err != nil {
		t.Fatalf("serve returned %v", err)
	}
}

// TestServeDefaultTokenDirIsUnderTheModelHome pins that with no flag the
// server watches <wt-model home>/tokens (so an old plist with only --token-file
// gains named tokens), whatever directory the token file sits in. Without it
// an upgrade would leave every existing install with named tokens silently off.
func TestServeDefaultTokenDirIsUnderTheModelHome(t *testing.T) {
	seedConfig(t, true)
	want := filepath.Join(config.ModelHome(), "tokens")
	writeTokenDir(t, want, "peer", peerToken)
	rt := testRuntime(t)
	readErr, _, stop := serveUntilListeningArgs(t, testHost(), rt, writeToken(t, 0o600))
	addr := listeningAddr(t, readErr())
	if got := pingStatus(t, addr, peerToken); got != 200 {
		t.Errorf("named token from the default directory = %d, want 200", got)
	}
	rec, _, _ := rt.Record.Read()
	if rec.TokenDir != want {
		t.Errorf("record TokenDir = %q, want %q", rec.TokenDir, want)
	}
	if err := stop(); err != nil {
		t.Fatalf("serve returned %v", err)
	}
}

// TestTokenDirLine pins when the startup line appears: always for an explicit
// flag (a path or the off notice), and for the default only once the directory
// exists. It matters because a single-token install's startup output must stay
// as it was.
func TestTokenDirLine(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "tokens")
	if got := tokenDirLine(missing, false); got != "" {
		t.Errorf("default, absent = %q, want no line", got)
	}
	if got := tokenDirLine("", false); got != "" {
		t.Errorf("no home = %q, want no line", got)
	}
	if got := tokenDirLine(missing, true); !strings.HasSuffix(got, missing) {
		t.Errorf("flag, absent = %q, want a line naming %s", got, missing)
	}
	if got := tokenDirLine("", true); !strings.Contains(got, "off") {
		t.Errorf("flag empty = %q, want the off line", got)
	}
	if err := os.MkdirAll(missing, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := tokenDirLine(missing, false); !strings.HasSuffix(got, missing) {
		t.Errorf("default, present = %q, want a line naming %s", got, missing)
	}
}

// TestServeTokenDirNotesFollowTheAnnounceLine pins that what the reloader says
// about its first snapshot (here a file whose name is not a valid token name)
// is printed after the announce line, which stays first (S1). The reloader is
// built before the listener exists, so without the hold its note would lead.
func TestServeTokenDirNotesFollowTheAnnounceLine(t *testing.T) {
	seedConfig(t, true)
	dir := filepath.Join(t.TempDir(), "tokens")
	writeTokenDir(t, dir, "peer", peerToken)
	writeTokenDir(t, dir, "BAD_NAME", peerToken)
	readErr, _, stop := serveUntilListeningArgs(t, testHost(), testRuntime(t), writeToken(t, 0o600), "--token-dir", dir)
	addr := listeningAddr(t, readErr())
	out := readErr()
	announce := strings.Index(out, "wt-model: listening on "+addr)
	note := strings.Index(out, "BAD_NAME")
	if announce < 0 || note < 0 || note < announce {
		t.Errorf("want the announce line, then the rejected file's note (announce at %d, note at %d):\n%s", announce, note, out)
	}
	if err := stop(); err != nil {
		t.Fatalf("serve returned %v", err)
	}
}

// TestDefaultTokenDirMatchesServe pins that the default directory the host
// readers look in for the host-only token (modelmode.DefaultTokenDir under the
// config home modelsetup reads) is the one serve watches when started without
// --token-dir (resolveTokenDir("", false)). It matters because a reader that
// looked elsewhere would miss the host token, or find one the server never
// reads and be refused (#853).
func TestDefaultTokenDirMatchesServe(t *testing.T) {
	seedConfig(t, true)
	home, herr := os.UserHomeDir()
	ch := modelmode.ConfigHome(os.Getenv("XDG_CONFIG_HOME"), home, herr)
	if ch == "" {
		t.Fatal("no config home under the scratch environment")
	}
	if got, want := modelmode.DefaultTokenDir(ch), resolveTokenDir("", false); got != want {
		t.Errorf("modelmode.DefaultTokenDir = %q, serve's default = %q; want the same", got, want)
	}
}
