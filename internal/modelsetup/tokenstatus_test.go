package modelsetup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/wt/internal/modelmode"
	"github.com/ohanaverse/wt/internal/modelping"
	"github.com/ohanaverse/wt/internal/servestate"
	"github.com/ohanaverse/wt/internal/tokenfile"
)

// statusToken is a status fixture's token: 36 characters, so not short.
const statusToken = "status-fixture-token-0123456789abcdef"

// statusStarted is when the fixture's server started.
var statusStarted = time.Date(2026, 11, 30, 18, 38, 0, 0, time.UTC)

// statusFixture is a managed, loaded agent with a live record (pid 4242,
// 127.0.0.1:8787, started statusStarted) and a token file written before the
// server started, so a server that accepts it "holds" it.
func statusFixture(t *testing.T) *fakeEnv {
	t.Helper()
	f := svcManaged(t, svcToken)
	f.putFile(svcToken, statusToken+"\n", 0o600)
	f.modTimes[svcToken] = time.Date(2026, 11, 20, 10, 9, 22, 0, time.UTC)
	f.setRecord(servestate.Record{PID: 4242, Listen: svcListen, TokenFile: svcToken, Started: statusStarted})
	return f
}

// observeTokenStatus is the status `wt-model token status` reads: one
// observation of the service, sessions included, then TokenStatusOf over it.
func observeTokenStatus(f *fakeEnv, w TokenStatusWant) TokenStatus {
	ctx, env := context.Background(), f.Env()
	return TokenStatusOf(ctx, env, ObserveService(ctx, env, ServiceObserve{}), w)
}

func remoteCopyPath() string {
	return modelmode.RemoteTokenPath(svcHome + "/.config")
}

func unauthorized() error { return &modelping.UnauthorizedError{} }

// TestTokenStatusHoldsYesWhenThePingAccepts pins that a server that answers
// the ping made with the file's token holds it: it matters because that
// answer, not a guess from times, is what "restart needed" is judged on.
func TestTokenStatusHoldsYesWhenThePingAccepts(t *testing.T) {
	f := statusFixture(t)
	s := observeTokenStatus(f, TokenStatusWant{})
	if s.Holds != HoldsYes || s.HoldsReason != "" {
		t.Errorf("Holds = %v %q, want yes", s.Holds, s.HoldsReason)
	}
	if !s.Record.Seen || s.File.Fingerprint != tokenfile.Fingerprint(statusToken) {
		t.Errorf("record seen %v, fingerprint %q", s.Record.Seen, s.File.Fingerprint)
	}
}

// TestTokenStatusHoldsNoStartedBeforeTheFileChanged pins the reason a 401
// gets when the file is newer than the server: it matters because that is
// the hand-rotation state and its way out is a restart.
func TestTokenStatusHoldsNoStartedBeforeTheFileChanged(t *testing.T) {
	f := statusFixture(t)
	f.modTimes[svcToken] = statusStarted.Add(time.Minute)
	f.pingErr = unauthorized()
	s := observeTokenStatus(f, TokenStatusWant{})
	if s.Holds != HoldsNo || s.HoldsReason != "started before the file changed; run `wt-model restart`" {
		t.Errorf("Holds = %v %q", s.Holds, s.HoldsReason)
	}
}

// TestTokenStatusHoldsNoDifferentTokenWhenFileIsOlder pins the other 401
// wording: a file older than the server cannot be what changed, so the
// server holds some other token: it matters because the first wording would
// be a false story.
func TestTokenStatusHoldsNoDifferentTokenWhenFileIsOlder(t *testing.T) {
	f := statusFixture(t)
	f.pingErr = unauthorized()
	s := observeTokenStatus(f, TokenStatusWant{})
	if s.Holds != HoldsNo || s.HoldsReason != "the server holds a different token; run `wt-model restart`" {
		t.Errorf("Holds = %v %q", s.Holds, s.HoldsReason)
	}
}

// TestTokenStatusHoldsUnreachableWithTheReason pins that a ping with no
// answer is not "no": it matters because an unreachable server says nothing
// about which token it holds.
func TestTokenStatusHoldsUnreachableWithTheReason(t *testing.T) {
	f := statusFixture(t)
	f.pingErr = errors.New("connection refused")
	s := observeTokenStatus(f, TokenStatusWant{})
	if s.Holds != HoldsUnreachable || s.HoldsReason != "connection refused" {
		t.Errorf("Holds = %v %q", s.Holds, s.HoldsReason)
	}
}

// TestTokenStatusPingsWithTheFilesToken pins that the one ping carries the
// file's token: it matters because the answer is about that token and no
// other.
func TestTokenStatusPingsWithTheFilesToken(t *testing.T) {
	f := statusFixture(t)
	observeTokenStatus(f, TokenStatusWant{})
	if len(f.pingTokens) != 1 || f.pingTokens[0] != statusToken {
		t.Errorf("pingTokens = %d entries, want one holding the file's token", len(f.pingTokens))
	}
}

// TestTokenStatusWithoutARecordNeverClaimsStartedBeforeTheFileChanged pins
// that with no runtime record (so no start time) a 401 reads as a different
// token, and the ping goes to the plist's --listen: it matters because the
// "started before" claim needs a start time to be true.
func TestTokenStatusWithoutARecordNeverClaimsStartedBeforeTheFileChanged(t *testing.T) {
	f := svcManaged(t, svcToken)
	f.putFile(svcToken, statusToken+"\n", 0o600)
	f.pingErr = unauthorized()
	s := observeTokenStatus(f, TokenStatusWant{})
	if s.Holds != HoldsNo || !strings.Contains(s.HoldsReason, "different token") {
		t.Errorf("Holds = %v %q, want the different-token wording", s.Holds, s.HoldsReason)
	}
	if !f.called("Net.Ping http://" + svcListen) {
		t.Errorf("no ping at the plist's listen address; calls %q", f.calls)
	}
}

// TestTokenStatusWithoutARecordFollowsTheGatewayTLSSetting pins that with no
// runtime record the ping goes to the plist's --listen over https with the
// home's certificate when [gateway] says serve speaks TLS, stays plain http
// when it does not, and is not made at all (no silent http://) when the
// settings cannot be used: it matters because the spec says this case honours
// [gateway], and a TLS server pinged in the clear would read as not reachable.
func TestTokenStatusWithoutARecordFollowsTheGatewayTLSSetting(t *testing.T) {
	noRecord := func(tls modelmode.LocalTLS) *fakeEnv {
		f := svcManaged(t, svcToken)
		f.putFile(svcToken, statusToken+"\n", 0o600)
		f.localTLS = &tls
		return f
	}
	t.Run("on", func(t *testing.T) {
		f := noRecord(modelmode.LocalTLS{Cert: "/scratch/cert.pem", On: true, DialName: "localhost"})
		s := observeTokenStatus(f, TokenStatusWant{})
		if s.Holds != HoldsYes || len(f.pingEps) != 1 {
			t.Fatalf("Holds = %v after %d pings", s.Holds, len(f.pingEps))
		}
		ep := f.pingEps[0]
		if ep.Origin() != "https://"+svcListen || ep.CAFile != "/scratch/cert.pem" || ep.ServerName != "localhost" || ep.VerifyAt.IsZero() {
			t.Errorf("endpoint = %q ca %q name %q verify-at zero %v", ep.Origin(), ep.CAFile, ep.ServerName, ep.VerifyAt.IsZero())
		}
	})
	t.Run("off", func(t *testing.T) {
		f := noRecord(modelmode.LocalTLS{})
		observeTokenStatus(f, TokenStatusWant{})
		if len(f.pingEps) != 1 || f.pingEps[0].Origin() != "http://"+svcListen || f.pingEps[0].CAFile != "" {
			t.Errorf("want one plain http ping; calls %q", f.calls)
		}
	})
	t.Run("unusable", func(t *testing.T) {
		f := noRecord(modelmode.LocalTLS{Err: "[gateway] tls_cert: no such file"})
		s := observeTokenStatus(f, TokenStatusWant{})
		if f.called("Net.Ping") {
			t.Errorf("a ping was made; calls %q", f.calls)
		}
		if s.Holds != HoldsUnreachable || s.HoldsReason != "wt-model's TLS settings cannot be used ([gateway] tls_cert: no such file)" {
			t.Errorf("Holds = %v %q", s.Holds, s.HoldsReason)
		}
	})
}

// TestTokenStatusWritesNothing pins the read-only promise: no file, launchd
// job or process changes, and the sessions are asked for only once, by the
// observation the status is given: it matters because status is what a person
// runs to look, never to act, and its parts must describe one reading.
func TestTokenStatusWritesNothing(t *testing.T) {
	f := statusFixture(t)
	f.putFile(remoteCopyPath(), "other\n", 0o600)
	observeTokenStatus(f, TokenStatusWant{ScanTranscripts: true})
	for _, p := range []string{"FS.WriteAtomic", "FS.Chmod", "FS.Remove", "FS.WriteNew", "FS.Backup",
		"Launchd.Bootstrap", "Launchd.Bootout", "Launchd.Kickstart", "Config.Update", "Config.SetPair"} {
		if f.called(p) {
			t.Errorf("status made a %s call; calls %q", p, f.calls)
		}
	}
	asked := 0
	for _, c := range f.calls {
		if c == "Sessions" {
			asked++
		}
	}
	if asked != 1 {
		t.Errorf("the sessions were asked for %d times, want once; calls %q", asked, f.calls)
	}
}

// TestTokenStatusCarriesAConfigParseError pins that an unreadable config.toml
// is carried, cleaned, and said by Format: it matters because the command
// turns it into exit 1 and the reader must see why.
func TestTokenStatusCarriesAConfigParseError(t *testing.T) {
	f := statusFixture(t)
	f.configFile.ParseErr = errors.New("line 3:\tbad\nkey")
	s := observeTokenStatus(f, TokenStatusWant{})
	if s.ConfigErr != "line 3: bad key" {
		t.Errorf("ConfigErr = %q", s.ConfigErr)
	}
	if !strings.Contains(s.Format(), "config       cannot be read: line 3: bad key\n") {
		t.Errorf("Format lacks the config line:\n%s", s.Format())
	}
}

// TestTokenStatusUnreadableFilesNeverPing pins that a missing, empty,
// unreadable or loose token file is not pinged and reads as not reachable:
// it matters because there is no token to ask with (or serve would refuse to
// load it), and a ping with an empty token would answer 401 for the wrong
// reason.
func TestTokenStatusUnreadableFilesNeverPing(t *testing.T) {
	cases := map[string]func(f *fakeEnv){
		"missing": func(f *fakeEnv) { delete(f.files, svcToken); delete(f.modes, svcToken) },
		"empty":   func(f *fakeEnv) { f.putFile(svcToken, "\n", 0o600) },
		"unreadable": func(f *fakeEnv) {
			f.readErr = map[string]error{svcToken: errors.New("input/output error")}
		},
		"loose": func(f *fakeEnv) { f.putFile(svcToken, statusToken+"\n", 0o644) },
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f := statusFixture(t)
			setup(f)
			s := observeTokenStatus(f, TokenStatusWant{})
			if f.called("Net.Ping") {
				t.Errorf("a ping was made; calls %q", f.calls)
			}
			if s.Holds != HoldsUnreachable {
				t.Errorf("Holds = %v, want unreachable", s.Holds)
			}
			want := "no token to check"
			if name == "loose" {
				want = "the token file is loose; run `chmod 600 " + svcToken + "`"
			}
			if s.HoldsReason != want {
				t.Errorf("reason = %q, want %q", s.HoldsReason, want)
			}
			if name == "loose" {
				out := s.Format()
				if !strings.Contains(out, "fingerprint  not read (the file is loose)\n") || strings.Contains(out, tokenfile.Fingerprint(statusToken)) {
					t.Errorf("a loose file's fingerprint line is wrong:\n%s", out)
				}
			}
		})
	}
}

// TestTokenStatusCopiesSameDiffersAbsent pins the three states of the remote
// client copy, compared in memory: it matters because "same" is what tells a
// person the client already holds the current token.
func TestTokenStatusCopiesSameDiffersAbsent(t *testing.T) {
	for want, content := range map[CopyState]string{CopySame: statusToken + "\n", CopyDiffers: "another-token\n", CopyAbsent: ""} {
		f := statusFixture(t)
		if content != "" {
			f.putFile(remoteCopyPath(), content, 0o600)
		}
		s := observeTokenStatus(f, TokenStatusWant{})
		if len(s.Copies) != 1 || s.Copies[0].Path != remoteCopyPath() || s.Copies[0].State != want {
			t.Errorf("%s: Copies = %+v", want, s.Copies)
		}
	}
}

// TestTokenStatusShortTokenWarnsAndFormatNeverShowsIt pins the short-token
// warning and that the token itself is not printed: it matters because a
// short token's fingerprint is guessable and the text must say what to do.
func TestTokenStatusShortTokenWarnsAndFormatNeverShowsIt(t *testing.T) {
	f := statusFixture(t)
	f.putFile(svcToken, "abcde\n", 0o600)
	out := observeTokenStatus(f, TokenStatusWant{}).Format()
	if !strings.Contains(out, "warning     the token is shorter than 32 characters; wt-model token rotate replaces it with a generated one\n") {
		t.Errorf("no short-token warning:\n%s", out)
	}
	if strings.Contains(out, "abcde") {
		t.Errorf("the token is in the output:\n%s", out)
	}
}

// statusStates are the three states whose text a golden pins.
func statusStates(t *testing.T) map[string]TokenStatus {
	t.Helper()
	holds := statusFixture(t)
	holds.putFile(remoteCopyPath(), statusToken+"\n", 0o600)
	holds.putScan(svcHome+"/.pi/agent/models.json", `{"k":"`+statusToken+`"}`, ScanRead)

	stale := statusFixture(t)
	stale.modTimes[svcToken] = statusStarted.Add(time.Minute)
	stale.pingErr = unauthorized()
	stale.putFile(remoteCopyPath(), "another-token\n", 0o600)

	down := statusFixture(t)
	down.pingErr = errors.New("connection refused")
	down.files[svcHome+"/.config/agent-wt/model-server.token"] = []byte("old\n")
	down.modes[svcHome+"/.config/agent-wt/model-server.token"] = 0o600
	obs := func(f *fakeEnv) TokenStatus {
		return observeTokenStatus(f, TokenStatusWant{})
	}
	return map[string]TokenStatus{
		"token_status_holds.golden":       obs(holds),
		"token_status_stale.golden":       obs(stale),
		"token_status_unreachable.golden": obs(down),
	}
}

// TestTokenStatusFormatMatchesTheGoldens pins the exact text of a server that
// holds the token, one that started before the file changed, and one that
// does not answer, so any wording change is reviewed. Run with UPDATE_GOLDEN=1
// to regenerate.
func TestTokenStatusFormatMatchesTheGoldens(t *testing.T) {
	for name, s := range statusStates(t) {
		got := s.Format()
		path := "testdata/" + name
		if os.Getenv("UPDATE_GOLDEN") != "" {
			if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if got != string(want) {
			t.Errorf("%s differs:\n%s", name, got)
		}
	}
	b, err := os.ReadFile("testdata/token_status_stale.golden")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "server holds this token   no — started before the file changed; run `wt-model restart`\n") {
		t.Errorf("the stale golden lacks the spec's line:\n%s", b)
	}
}

// TestTokenStatusFormatIsDeterministic pins that the same status formats
// byte-identically every time and carries no trailing space: it matters
// because the text is compared by eye and by golden.
func TestTokenStatusFormatIsDeterministic(t *testing.T) {
	for name, s := range statusStates(t) {
		want := s.Format()
		for i := 0; i < 20; i++ {
			if got := s.Format(); got != want {
				t.Fatalf("%s: format %d differs", name, i)
			}
		}
		for _, line := range strings.Split(want, "\n") {
			if strings.HasSuffix(line, " ") {
				t.Errorf("%s: trailing space in %q", name, line)
			}
		}
	}
}

// TestTokenStatusNeverPrintsTheToken pins that a sentinel token is in no
// output, no formatted status and no recorded call, and reaches only the
// ping: it matters because a status is pasted into chats and logs. The error
// the ping seam returns here quotes the token, as a careless seam might.
func TestTokenStatusNeverPrintsTheToken(t *testing.T) {
	const sentinel = "SENTINEL-STATUS-abcdefghijklmnopqrstuvwxyz0123456789"
	f := statusFixture(t)
	f.putFile(svcToken, sentinel+"\n", 0o600)
	f.putFile(remoteCopyPath(), sentinel+"\n", 0o600)
	f.pingErr = fmt.Errorf("dial failed for bearer %s", sentinel)
	s := observeTokenStatus(f, TokenStatusWant{})
	for name, text := range map[string]string{
		"Format": s.Format(), "%+v": fmt.Sprintf("%+v", s), "calls": strings.Join(f.calls, "\n"),
	} {
		if strings.Contains(text, sentinel) {
			t.Errorf("the token is in %s", name)
		}
	}
	if len(f.pingTokens) != 1 || f.pingTokens[0] != sentinel {
		t.Errorf("the ping did not carry the token")
	}
}

// TestTokenStatusJudgesTheTokenFileWhileAHostTokenExists pins that `token
// status` keeps describing and pinging with the token file (the one serve
// reads as `default`, the one rotate replaces) when a host-only token exists:
// the "server holds this token" line sits under that file's fingerprint and
// its "restart" advice is about that file, so pinging with the host token
// there would report on a file the block does not show (#853).
func TestTokenStatusJudgesTheTokenFileWhileAHostTokenExists(t *testing.T) {
	const hostTok = "host-fixture-token-0123456789abcdefgh"
	f := statusFixture(t)
	f.setRecord(servestate.Record{PID: 4242, Listen: svcListen, TokenFile: svcToken, TokenDir: "/tokdir", Started: statusStarted})
	f.putFile("/tokdir/host", hostTok+"\n", 0o600)
	s := observeTokenStatus(f, TokenStatusWant{})
	if s.File.Path != svcToken || s.File.Fingerprint != tokenfile.Fingerprint(statusToken) {
		t.Errorf("File = %q %q, want the token file and its fingerprint", s.File.Path, s.File.Fingerprint)
	}
	if len(f.pingTokens) != 1 || f.pingTokens[0] != statusToken {
		t.Errorf("pinged %d times, with the token file's token: %v; want once with it", len(f.pingTokens), len(f.pingTokens) == 1 && f.pingTokens[0] == statusToken)
	}
}
