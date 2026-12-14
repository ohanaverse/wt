package modelsetup

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/litellm"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelclient"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelmode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelping"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tokenfile"
)

const (
	obsTokenPath = "/Users/user_name/.config/wt-model/token"
	obsFakeToken = "tok-SECRET-0123456789"
	obsFakeKey   = "sk-PAIRKEY-9876543210"
	obsAgentPath = "/Users/user_name/Library/LaunchAgents/local.wt-model.serve.plist"
)

// obsConfigured returns a fake with a local-mode config, a 0600 token file and
// nothing else, the baseline the Observe tests vary.
func obsConfigured(t *testing.T) *fakeEnv {
	f := newFakeEnv(t)
	f.configFile = config.ModelServerFile{
		Path: "/Users/user_name/.config/agent-wt/config.toml", Exists: true,
		Table: &config.ModelServerState{Mode: "local", URL: "http://127.0.0.1:8787", TokenFile: obsTokenPath},
	}
	f.files[obsTokenPath] = []byte(obsFakeToken + "\n")
	f.modes[obsTokenPath] = 0o600
	return f
}

// TestObserveReportsAParseErrorAndStillFillsTheRest pins that a config.toml
// syntax error is carried as text while the token, agent and server parts are
// still observed from what is known.
func TestObserveReportsAParseErrorAndStillFillsTheRest(t *testing.T) {
	f := obsConfigured(t)
	f.configFile.ParseErr = errors.New("toml: line 3: bad")
	f.env["WT_MODEL_URL"] = "http://127.0.0.1:8787"
	f.env["WT_MODEL_TOKEN_FILE"] = obsTokenPath
	f.files[obsAgentPath] = RenderAgentPlist(AgentSpec{Binary: "/b/wt-model", Listen: DefaultListen, TokenFile: obsTokenPath, Path: "/bin", Home: "/h"})
	f.jobs[AgentLabel] = LaunchdJob{Loaded: true, Running: true, PID: 7}
	f.ping = modelapi.Ping{APIMajor: 1, Schema: 1, Server: "wt-model"}
	st := Observe(context.Background(), f.Env(), ObserveOptions{})
	if !strings.Contains(st.Config.ParseErr, "line 3") {
		t.Errorf("ParseErr = %q", st.Config.ParseErr)
	}
	if !st.Token.Exists || st.Token.Path != obsTokenPath {
		t.Errorf("Token = %+v", st.Token)
	}
	if !st.Agent.Present || !st.Agent.Managed || !st.Agent.Job.Running {
		t.Errorf("Agent = %+v", st.Agent)
	}
	if !st.Server.Checked || !st.Server.OK {
		t.Errorf("Server = %+v", st.Server)
	}
}

// TestObserveRecognisesAManagedAndAnUnmanagedPlist pins that the agent plist
// is Managed only when wt wrote it, and that its fields are reported.
func TestObserveRecognisesAManagedAndAnUnmanagedPlist(t *testing.T) {
	f := obsConfigured(t)
	spec := AgentSpec{Binary: "/b/wt-model", Listen: "127.0.0.1:9000", TokenFile: obsTokenPath, Path: "/bin", Home: "/h"}
	f.files[obsAgentPath] = RenderAgentPlist(spec)
	st := Observe(context.Background(), f.Env(), ObserveOptions{})
	if !st.Agent.Present || !st.Agent.Managed || st.Agent.Listen != "127.0.0.1:9000" || st.Agent.Binary != "/b/wt-model" || st.Agent.TokenFile != obsTokenPath {
		t.Errorf("managed Agent = %+v", st.Agent)
	}
	f.files[obsAgentPath] = []byte(strings.Replace(string(RenderAgentPlist(spec)), "<!-- managed by wt -->\n", "", 1))
	st = Observe(context.Background(), f.Env(), ObserveOptions{})
	if !st.Agent.Present || st.Agent.Managed {
		t.Errorf("unmanaged Agent = %+v", st.Agent)
	}
	f.files[obsAgentPath] = []byte("not a plist")
	if st = Observe(context.Background(), f.Env(), ObserveOptions{}); st.Agent.Err == "" {
		t.Errorf("garbage plist gave no Err: %+v", st.Agent)
	}
}

// TestObserveServedTokenIgnoresSessionTokenOverrides pins the distinction
// between the token a session would send and the server file T would rotate:
// a literal WT_MODEL_TOKEN or a missing WT_MODEL_TOKEN_FILE/stored client copy
// can win the session choice while the managed agent's sound file remains the
// served target. The Setup key must see that target, not the session's choice.
func TestObserveServedTokenIgnoresSessionTokenOverrides(t *testing.T) {
	served := svcHome + "/.config/wt-model/server.token"
	missing := svcHome + "/.config/agent-wt/missing-client.token"
	cases := []struct {
		name        string
		setup       func(f *fakeEnv)
		sessionPath string
	}{
		{"environment file", func(f *fakeEnv) { f.env["WT_MODEL_TOKEN_FILE"] = missing }, missing},
		{"literal environment token", func(f *fakeEnv) { f.env["WT_MODEL_TOKEN"] = obsFakeToken }, ""},
		{"stored client file", func(f *fakeEnv) { f.configFile.Table.TokenFile = missing }, missing},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := obsConfigured(t)
			f.putFile(served, obsFakeToken+"\n", 0o600)
			f.putFile(obsAgentPath, string(RenderAgentPlist(AgentSpec{Binary: "/b/wt-model", Listen: DefaultListen, TokenFile: served, Path: "/bin", Home: svcHome})), 0o600)
			c.setup(f)
			st := Observe(context.Background(), f.Env(), ObserveOptions{SkipLiteLLMProbe: true})
			if st.Token.Path != c.sessionPath {
				t.Errorf("session Token.Path = %q, want %q", st.Token.Path, c.sessionPath)
			}
			if st.ServedToken.Path != served || !st.ServedToken.Exists || st.ServedToken.Problem != "" {
				t.Errorf("ServedToken = %+v, want the sound agent file %s", st.ServedToken, served)
			}
		})
	}
}

// TestObserveListenerOursVersusForeign pins that a listener is Ours only when
// its pid is the LaunchAgent job's pid.
func TestObserveListenerOursVersusForeign(t *testing.T) {
	f := obsConfigured(t)
	f.jobs[AgentLabel] = LaunchdJob{Loaded: true, Running: true, PID: 4242}
	f.listenerOK, f.listenerPID = true, 4242
	st := Observe(context.Background(), f.Env(), ObserveOptions{ListenPort: 8787})
	if st.Listener.Port != 8787 || st.Listener.PID != 4242 || !st.Listener.Ours {
		t.Errorf("ours: %+v", st.Listener)
	}
	f.listenerPID = 99
	if st = Observe(context.Background(), f.Env(), ObserveOptions{ListenPort: 8787}); st.Listener.PID != 99 || st.Listener.Ours {
		t.Errorf("foreign: %+v", st.Listener)
	}
	f.listenerOK = false
	if st = Observe(context.Background(), f.Env(), ObserveOptions{ListenPort: 8787}); st.Listener.PID != 0 || st.Listener.Ours {
		t.Errorf("nothing listening: %+v", st.Listener)
	}
}

// TestObserveOffMacOSDisablesLocal pins that Platform.OK needs darwin and an
// available launchd, and that launchctl is not asked otherwise.
func TestObserveOffMacOSDisablesLocal(t *testing.T) {
	f := obsConfigured(t)
	if st := Observe(context.Background(), f.Env(), ObserveOptions{}); !st.Platform.OK {
		t.Errorf("darwin: %+v", st.Platform)
	}
	f.goos = "linux"
	st := Observe(context.Background(), f.Env(), ObserveOptions{})
	if st.Platform.OK || st.Platform.Reason == "" {
		t.Errorf("linux: %+v", st.Platform)
	}
	f = obsConfigured(t)
	f.launchdUnavailable = true
	f.calls = nil
	st = Observe(context.Background(), f.Env(), ObserveOptions{})
	if st.Platform.OK || st.Platform.Reason == "" || f.called("Launchd.Print") {
		t.Errorf("no launchd: %+v calls %q", st.Platform, f.calls)
	}
}

// TestObserveNeverPrintsASecret pins that no part of State holds the token or
// the pair's API key, and that Observe makes no write call.
func TestObserveNeverPrintsASecret(t *testing.T) {
	f := obsConfigured(t)
	f.pair = config.ProxyPair{URL: "http://127.0.0.1:4000", APIKey: obsFakeKey}
	f.env["WT_MODEL_TOKEN"] = obsFakeToken
	f.plistInfo.EnvNames = []string{"LITELLM_MASTER_KEY"}
	f.plistVars["LITELLM_MASTER_KEY"] = obsFakeKey
	f.pingErr = &modelclient.UnauthorizedError{Addr: "http://127.0.0.1:8787"}
	st := Observe(context.Background(), f.Env(), ObserveOptions{})
	dump := fmt.Sprintf("%+v", st)
	for _, secret := range []string{obsFakeToken, obsFakeKey} {
		if strings.Contains(dump, secret) {
			t.Errorf("State leaks %q: %s", secret, dump)
		}
	}
	if !st.Pair.KeySet || !st.LiteLLMPlist.HasMasterKey {
		t.Errorf("presence flags: %+v %+v", st.Pair, st.LiteLLMPlist)
	}
	for _, c := range f.calls {
		for _, w := range []string{"FS.WriteAtomic", "FS.Chmod", "FS.Remove", "FS.Backup", "Launchd.Bootstrap", "Launchd.Bootout", "Launchd.Kickstart", "Config.SetPair", "Config.Update", "Host.RandRead"} {
			if strings.HasPrefix(c, w) {
				t.Errorf("Observe wrote: %s", c)
			}
		}
	}
}

// TestObserveFillsTokenCheckInLocalMode pins the Setup tab's token check:
// in local mode with a sound token file and a ping made, the check carries the
// file's fingerprint and what the one ping Observe made said (accepted,
// refused with 401, or no answer); a loose or missing file, and the remote and
// native modes, leave it zero. It matters because the row says whether the
// server holds the file's token, and must claim that only on evidence; no
// token may reach the State.
func TestObserveFillsTokenCheckInLocalMode(t *testing.T) {
	fp := tokenfile.Fingerprint(obsFakeToken)
	good := modelapi.Ping{APIMajor: 1, Schema: 1, Server: "wt-model"}
	cases := []struct {
		name  string
		setup func(f *fakeEnv)
		want  TokenCheck
	}{
		{"accepted", func(f *fakeEnv) { f.ping = good }, TokenCheck{Checked: true, Fingerprint: fp, Holds: HoldsYes}},
		{"refused", func(f *fakeEnv) { f.pingErr = &modelping.UnauthorizedError{Addr: "http://127.0.0.1:8787"} }, TokenCheck{Checked: true, Fingerprint: fp, Holds: HoldsNo}},
		{"no answer", func(f *fakeEnv) { f.pingErr = errors.New("connection refused") }, TokenCheck{Checked: true, Fingerprint: fp, Holds: HoldsUnreachable}},
		{"loose file", func(f *fakeEnv) { f.ping = good; f.modes[obsTokenPath] = 0o644 }, TokenCheck{}},
		{"missing file", func(f *fakeEnv) { f.ping = good; delete(f.files, obsTokenPath) }, TokenCheck{}},
		{"remote", func(f *fakeEnv) { f.ping = good; f.configFile.Table.Mode = "remote" }, TokenCheck{}},
		{"native", func(f *fakeEnv) { f.ping = good; f.configFile.Table.Mode = "native" }, TokenCheck{}},
	}
	for _, c := range cases {
		f := obsConfigured(t)
		c.setup(f)
		st := Observe(context.Background(), f.Env(), ObserveOptions{})
		if st.TokenCheck != c.want {
			t.Errorf("%s: TokenCheck = %+v, want %+v", c.name, st.TokenCheck, c.want)
		}
		if strings.Contains(fmt.Sprintf("%+v", st.TokenCheck), obsFakeToken) {
			t.Errorf("%s: TokenCheck holds the token", c.name)
		}
	}
}

// TestObserveLeavesTokenCheckUncheckedWhenAnEnvOverrideChangedThePing pins
// that WT_MODEL_TOKEN (a literal beats the file) and WT_MODEL_URL (it points
// the ping elsewhere) leave the check unchecked: the ping did not use the
// file's token against the local server, so the row must not say what the
// file holds.
func TestObserveLeavesTokenCheckUncheckedWhenAnEnvOverrideChangedThePing(t *testing.T) {
	for name, set := range map[string]func(f *fakeEnv){
		"WT_MODEL_TOKEN": func(f *fakeEnv) { f.env["WT_MODEL_TOKEN"] = "tok-OTHER-0123456789" },
		"WT_MODEL_URL":   func(f *fakeEnv) { f.env["WT_MODEL_URL"] = "http://127.0.0.1:9999" },
	} {
		f := obsConfigured(t)
		f.ping = modelapi.Ping{APIMajor: 1, Schema: 1, Server: "wt-model"}
		set(f)
		st := Observe(context.Background(), f.Env(), ObserveOptions{})
		if !st.Server.Checked {
			t.Errorf("%s: the ping was not made, so the case proves nothing: %+v", name, st.Server)
		}
		if st.TokenCheck != (TokenCheck{}) {
			t.Errorf("%s: TokenCheck = %+v, want unchecked", name, st.TokenCheck)
		}
	}
}

// TestObserveLeavesTokenCheckUncheckedWhenTheCheckedFileIsNotTheServedOne pins
// that the Setup tab's token check claims nothing when the file the ping used
// (a stored [model-server] token_file, or WT_MODEL_TOKEN_FILE) is another path
// than the LaunchAgent's --token-file, while the same file named through the
// environment still checks. It matters because a stale *copy* gets a 401 too:
// reporting "restart needed (press R)" there would have the user restart the
// server — cutting every client session — without changing what the copy
// holds, and `token status` judges the served file, not the copy.
func TestObserveLeavesTokenCheckUncheckedWhenTheCheckedFileIsNotTheServedOne(t *testing.T) {
	const copyPath = "/Users/user_name/.config/agent-wt/copy.token"
	setup := func(t *testing.T) *fakeEnv {
		f := obsConfigured(t)
		f.files[obsAgentPath] = RenderAgentPlist(AgentSpec{Binary: "/b/wt-model", Listen: DefaultListen, TokenFile: obsTokenPath, Path: "/bin", Home: "/h"})
		f.ping = modelapi.Ping{APIMajor: 1, Schema: 1, Server: "wt-model"}
		f.files[copyPath] = []byte(obsFakeToken + "\n")
		f.modes[copyPath] = 0o600
		return f
	}

	f := setup(t)
	f.configFile.Table.TokenFile = copyPath
	st := Observe(context.Background(), f.Env(), ObserveOptions{})
	if st.Token.Path != copyPath || !st.Server.Checked {
		t.Fatalf("the case did not ping with the copy: Token = %+v, Server = %+v", st.Token, st.Server)
	}
	if st.TokenCheck != (TokenCheck{}) {
		t.Errorf("a stored token_file naming a copy: TokenCheck = %+v, want unchecked", st.TokenCheck)
	}

	f = setup(t)
	f.env["WT_MODEL_TOKEN_FILE"] = copyPath
	st = Observe(context.Background(), f.Env(), ObserveOptions{})
	if st.Token.Path != copyPath || st.TokenCheck != (TokenCheck{}) {
		t.Errorf("WT_MODEL_TOKEN_FILE naming a copy: Token = %+v, TokenCheck = %+v, want unchecked", st.Token, st.TokenCheck)
	}

	// The same served file named through the environment is still a real
	// check: only a *different* file silences the row.
	f = setup(t)
	f.env["WT_MODEL_TOKEN_FILE"] = obsTokenPath
	st = Observe(context.Background(), f.Env(), ObserveOptions{})
	if want := (TokenCheck{Checked: true, Fingerprint: tokenfile.Fingerprint(obsFakeToken), Holds: HoldsYes}); st.TokenCheck != want {
		t.Errorf("the served file itself through WT_MODEL_TOKEN_FILE: TokenCheck = %+v, want %+v", st.TokenCheck, want)
	}
}

// TestObserveJudgesTheTokenCheckAgainstTheRecordsFileWithNoPlist pins that on
// a host whose server is known only through its runtime record (no plist
// naming --token-file), the token check compares the session's file with the
// record's token_file, the file serviceTokenPath resolves for rotate too: a
// copy's 401 is unchecked, while the record's own file refused is "restart
// needed". It matters because without the comparison a stale copy's 401 read
// as "restart needed (press R)", and a restart cannot change what a copy holds
// (#797).
func TestObserveJudgesTheTokenCheckAgainstTheRecordsFileWithNoPlist(t *testing.T) {
	const served = "/Users/user_name/srv/serve.token"
	setup := func(t *testing.T, session string) *fakeEnv {
		f := obsConfigured(t)
		f.files[plConfigHome+"/wt-model/serve.json"] = []byte(`{"version":1,"pid":4123,"listen":"127.0.0.1:8787","token_file":"` + served + `","started":"2026-11-17T10:00:00Z"}`)
		f.files[served] = []byte(obsFakeToken + "\n")
		f.modes[served] = 0o600
		f.configFile.Table.TokenFile = session
		f.pingErr = &modelping.UnauthorizedError{Addr: "http://127.0.0.1:8787"}
		return f
	}

	// The session pings with the default file, a copy of what the record's
	// server once held.
	f := setup(t, obsTokenPath)
	st := Observe(context.Background(), f.Env(), ObserveOptions{})
	if st.Token.Path != obsTokenPath || !st.Server.Checked || st.Serve.TokenFile != served {
		t.Fatalf("the case did not ping with the copy beside a record: Token = %+v, Server = %+v, Serve = %+v", st.Token, st.Server, st.Serve)
	}
	if st.TokenCheck != (TokenCheck{}) {
		t.Errorf("a copy's 401 beside a record naming another file: TokenCheck = %+v, want unchecked", st.TokenCheck)
	}

	// The record's own file refused is a real check.
	f = setup(t, served)
	st = Observe(context.Background(), f.Env(), ObserveOptions{})
	if want := (TokenCheck{Checked: true, Fingerprint: tokenfile.Fingerprint(obsFakeToken), Holds: HoldsNo}); st.TokenCheck != want {
		t.Errorf("the record's file refused: TokenCheck = %+v, want %+v", st.TokenCheck, want)
	}
}

// TestObserveLeavesTokenCheckUncheckedWhenThePingWentToAnotherServer pins that
// a local mode whose stored url is not the local server's (a different host),
// or whose caller asked for a check url (CheckURL), leaves the token check
// unchecked, while the stored url that is the local one still checks. It
// matters because the ping used the file's token against whatever url won, and
// the row must not say what the local server holds from another server's answer.
func TestObserveLeavesTokenCheckUncheckedWhenThePingWentToAnotherServer(t *testing.T) {
	good := modelapi.Ping{APIMajor: 1, Schema: 1, Server: "wt-model"}
	fp := tokenfile.Fingerprint(obsFakeToken)
	cases := []struct {
		name string
		url  string
		opts ObserveOptions
		want TokenCheck
	}{
		{"stored url is the local one", "http://127.0.0.1:8787", ObserveOptions{}, TokenCheck{Checked: true, Fingerprint: fp, Holds: HoldsYes}},
		{"no stored url", "", ObserveOptions{}, TokenCheck{Checked: true, Fingerprint: fp, Holds: HoldsYes}},
		{"stored url is another host", "http://gpu.example:8787", ObserveOptions{}, TokenCheck{}},
		{"check url", "", ObserveOptions{ObserveOptions: modelmode.ObserveOptions{CheckURL: "http://127.0.0.1:9999", CheckToken: modelmode.Secret("tok-OTHER-0123456789")}}, TokenCheck{}},
	}
	for _, c := range cases {
		f := obsConfigured(t)
		f.ping = good
		f.configFile.Table.URL = c.url
		st := Observe(context.Background(), f.Env(), c.opts)
		if !st.Server.Checked {
			t.Errorf("%s: the ping was not made, so the case proves nothing: %+v", c.name, st.Server)
		}
		if st.TokenCheck != c.want {
			t.Errorf("%s: TokenCheck = %+v, want %+v", c.name, st.TokenCheck, c.want)
		}
	}
}

// TestObserveHonoursACancelledContext pins that a cancelled context stops the
// network steps instead of running them.
func TestObserveHonoursACancelledContext(t *testing.T) {
	f := obsConfigured(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	st := Observe(ctx, f.Env(), ObserveOptions{})
	if f.called("Net.") {
		t.Errorf("network touched on a cancelled context: %q", f.calls)
	}
	if st.Server.Message == "" {
		t.Errorf("no message: %+v", st.Server)
	}
}

// TestObserveFindsTheModelBinaryBesideWtThenOnPath pins the Tools lookup
// order and that the path is reported as found (Binary, PATH and uid are the
// admin half — ToolsState; Home stays in the session half, modelmode's
// HostState).
func TestObserveFindsTheModelBinaryBesideWtThenOnPath(t *testing.T) {
	f := newFakeEnv(t)
	f.env["PATH"] = "/usr/bin"
	f.paths["wt-model"] = "/opt/bin/wt-model"
	st := Observe(context.Background(), f.Env(), ObserveOptions{})
	if st.Tools.Binary != "/opt/bin/wt-model" || st.Tools.Path != "/usr/bin" || st.Tools.UID != 501 {
		t.Errorf("PATH fallback: %+v", st.Tools)
	}
	if st.State.Host.Home != f.home {
		t.Errorf("Home = %q, want %q", st.State.Host.Home, f.home)
	}
	f.files["/Users/user_name/.local/bin/wt-model"] = []byte("x")
	if st = Observe(context.Background(), f.Env(), ObserveOptions{}); st.Tools.Binary != "/Users/user_name/.local/bin/wt-model" {
		t.Errorf("beside: %+v", st.Tools)
	}
	delete(f.paths, "wt-model")
	delete(f.files, "/Users/user_name/.local/bin/wt-model")
	if st = Observe(context.Background(), f.Env(), ObserveOptions{}); st.Tools.Binary != "" || st.Tools.BinaryErr == "" {
		t.Errorf("missing: %+v", st.Tools)
	}
}

// TestObserveDescribesTheTokenFilesAPlanMayChoose pins the additions BuildPlan
// reads instead of the disk: the config home, the default local and fixed
// remote token files plus any asked-for path (each once), an empty file
// flagged Empty, and the agent plist's bytes.
func TestObserveDescribesTheTokenFilesAPlanMayChoose(t *testing.T) {
	f := obsConfigured(t)
	f.env["XDG_CONFIG_HOME"] = "~/xdg"
	f.files["/Users/user_name/xdg/wt-model/server.token"] = []byte(" \n")
	f.modes["/Users/user_name/xdg/wt-model/server.token"] = 0o600
	f.files["/srv/tok"] = []byte(obsFakeToken)
	f.modes["/srv/tok"] = 0o644
	plist := RenderAgentPlist(AgentSpec{Binary: "/b/wt-model", Listen: DefaultListen, TokenFile: obsTokenPath, Path: "/bin", Home: "/h"})
	f.files[obsAgentPath] = plist
	st := Observe(context.Background(), f.Env(), ObserveOptions{ObserveOptions: modelmode.ObserveOptions{TokenPaths: []string{"/srv/tok", obsTokenPath}}})
	if st.Host.ConfigHome != "/Users/user_name/xdg" {
		t.Errorf("ConfigHome = %q", st.Host.ConfigHome)
	}
	want := []TokenState{
		{Path: "/Users/user_name/xdg/wt-model/server.token", Exists: true, Empty: true, Err: "token file is empty"},
		{Path: "/Users/user_name/xdg/agent-wt/remote-model-server.token"},
		{Path: "/srv/tok", Exists: true, Loose: true},
	}
	if fmt.Sprint(st.TokenFiles) != fmt.Sprint(want) {
		t.Errorf("TokenFiles = %+v, want %+v", st.TokenFiles, want)
	}
	if string(st.Agent.Content) != string(plist) {
		t.Errorf("Agent.Content not kept")
	}
	if strings.Contains(fmt.Sprintf("%+v", st), obsFakeToken) {
		t.Errorf("State holds a token")
	}
}

// TestObserveDescribesTheLiteLLMInstallAndHidesParserText pins what a create
// or rotate plan reads: the litellm binary through its seam, whether
// config.yaml exists through FS, a binary plist as Binary, and a parser
// error reduced to fixed words (it can quote the document).
func TestObserveDescribesTheLiteLLMInstallAndHidesParserText(t *testing.T) {
	f := newFakeEnv(t)
	f.litellmBin = "/Users/user_name/.local/bin/litellm"
	f.files[f.configPath] = []byte("model_list: []\n")
	f.plistErr = fmt.Errorf("%s: %w", f.plistPath, &xml.SyntaxError{Msg: "invalid character entity &sk-LEAK-2;", Line: 9})
	st := Observe(context.Background(), f.Env(), ObserveOptions{})
	want := LiteLLMInstallState{Binary: f.litellmBin, ConfigPath: f.configPath, ConfigExists: true}
	if st.LiteLLMInstall != want {
		t.Errorf("LiteLLMInstall = %+v, want %+v", st.LiteLLMInstall, want)
	}
	if !st.LiteLLMPlist.Present || st.LiteLLMPlist.Binary || strings.Contains(st.LiteLLMPlist.Err, "sk-LEAK-2") || st.LiteLLMPlist.Err == "" {
		t.Errorf("LiteLLMPlist = %+v", st.LiteLLMPlist)
	}

	// No plist: the LiteLLM port is checked for a listener (create needs it).
	f = newFakeEnv(t)
	f.plistErr = &fs.PathError{Op: "open", Path: f.plistPath, Err: fs.ErrNotExist}
	f.listeners = map[int]int{4000: 4242}
	st = Observe(context.Background(), f.Env(), ObserveOptions{})
	if got := st.LiteLLMInstall; got.Port != 4000 || got.ListenerPID != 4242 || !got.ListenerChecked {
		t.Errorf("no plist: LiteLLMInstall = %+v", got)
	}
	// A plist: its env names say whether a salt key and DATABASE_URL are set,
	// and the port is not checked.
	f = newFakeEnv(t)
	f.listeners = map[int]int{4000: 4242}
	f.plistInfo = litellm.ProxyPlistInfo{Port: 4000, EnvNames: []string{"DATABASE_URL", "LITELLM_MASTER_KEY", "LITELLM_SALT_KEY"}}
	st = Observe(context.Background(), f.Env(), ObserveOptions{})
	if lp := st.LiteLLMPlist; !lp.HasSaltKey || !lp.HasDatabaseURL || !lp.HasMasterKey || st.LiteLLMInstall.ListenerChecked {
		t.Errorf("plist names: %+v %+v", lp, st.LiteLLMInstall)
	}

	f = newFakeEnv(t)
	f.plistErr = fmt.Errorf("%s is a %w; convert it", f.plistPath, litellm.ErrBinaryPlist)
	st = Observe(context.Background(), f.Env(), ObserveOptions{})
	if !st.LiteLLMPlist.Binary || st.LiteLLMInstall.ConfigExists || st.LiteLLMInstall.Binary != "" {
		t.Errorf("binary plist: %+v %+v", st.LiteLLMPlist, st.LiteLLMInstall)
	}
}

// TestObserveLiteLLMJobAndProbeGate pins that a present LiteLLM plist has its
// job's loaded state read (JobChecked, JobLoaded), and that SkipLiteLLMProbe
// leaves out the binary search and the port lookup a create plan alone uses
// (the fake has a litellm binary and a listener, so an ignored skip shows).
func TestObserveLiteLLMJobAndProbeGate(t *testing.T) {
	f := newFakeEnv(t)
	f.plistInfo = litellm.ProxyPlistInfo{Port: 4000, EnvNames: []string{"LITELLM_MASTER_KEY"}}
	st := Observe(context.Background(), f.Env(), ObserveOptions{})
	if lp := st.LiteLLMPlist; !lp.JobChecked || lp.JobLoaded {
		t.Errorf("unloaded job: %+v, want checked and not loaded", lp)
	}
	f.jobs[litellm.ProxyLabel] = LaunchdJob{Loaded: true}
	if lp := Observe(context.Background(), f.Env(), ObserveOptions{}).LiteLLMPlist; !lp.JobLoaded {
		t.Errorf("loaded job: %+v", lp)
	}

	f = newFakeEnv(t)
	f.plistErr = &fs.PathError{Op: "open", Path: f.plistPath, Err: fs.ErrNotExist}
	f.listeners = map[int]int{4000: 4242}
	f.litellmBin = plLiteLLMBin
	st = Observe(context.Background(), f.Env(), ObserveOptions{SkipLiteLLMProbe: true})
	if got := st.LiteLLMInstall; got.Binary != "" || got.ListenerChecked || got.ListenerPID != 0 {
		t.Errorf("skipped probe: %+v", got)
	}
	if f.called("LiteLLM.Binary") || f.called("Net.ListenerPID 4000") {
		t.Errorf("skipped probe still searched: %q", f.calls)
	}
	// Without the skip the same fake is probed, so the checks above can fail.
	st = Observe(context.Background(), f.Env(), ObserveOptions{})
	if got := st.LiteLLMInstall; got.Binary != plLiteLLMBin || !got.ListenerChecked || got.ListenerPID != 4242 {
		t.Errorf("probe: %+v", got)
	}
}

// TestObserveProbesLiteLLMWhenTheResolvedModeIsLocal pins
// ProbeLiteLLMWhenLocal: with SkipLiteLLMProbe also set, the binary search
// and the port lookup still run when the mode Observe resolves is local, and
// are left out for any other mode. The configuration editor's first read is
// made before it knows the mode; without this, a config that stores local
// showed a menu that said no litellm binary was found when nobody looked.
// LiteLLMProbeSkipped answers the same rule for the caller.
func TestObserveProbesLiteLLMWhenTheResolvedModeIsLocal(t *testing.T) {
	opts := ObserveOptions{SkipLiteLLMProbe: true, ProbeLiteLLMWhenLocal: true}
	for _, c := range []struct {
		mode  string
		probe bool
	}{{"local", true}, {"remote", false}, {"native", false}} {
		f := obsConfigured(t)
		f.configFile.Table.Mode = c.mode
		f.plistErr = &fs.PathError{Op: "open", Path: f.plistPath, Err: fs.ErrNotExist}
		f.listeners = map[int]int{4000: 4242}
		f.litellmBin = plLiteLLMBin
		st := Observe(context.Background(), f.Env(), opts)
		got := st.LiteLLMInstall
		if probed := got.Binary == plLiteLLMBin && got.ListenerChecked && got.ListenerPID == 4242; probed != c.probe {
			t.Errorf("%s: install %+v, want probed %v", c.mode, got, c.probe)
		}
		if f.called("LiteLLM.Binary") != c.probe || f.called("Net.ListenerPID 4000") != c.probe {
			t.Errorf("%s: calls %q, want the probe %v", c.mode, f.calls, c.probe)
		}
		if skipped := opts.LiteLLMProbeSkipped(st.Resolution.Mode); skipped == c.probe {
			t.Errorf("%s: LiteLLMProbeSkipped = %v, want %v", c.mode, skipped, !c.probe)
		}
	}
	// Without ProbeLiteLLMWhenLocal the skip holds for local too.
	f := obsConfigured(t)
	f.litellmBin = plLiteLLMBin
	st := Observe(context.Background(), f.Env(), ObserveOptions{SkipLiteLLMProbe: true})
	if st.Resolution.Mode != "local" || st.LiteLLMInstall.Binary != "" || f.called("LiteLLM.Binary") {
		t.Errorf("skip alone, local: mode %q install %+v", st.Resolution.Mode, st.LiteLLMInstall)
	}
	if !(ObserveOptions{SkipLiteLLMProbe: true}).LiteLLMProbeSkipped(st.Resolution.Mode) || (ObserveOptions{}).LiteLLMProbeSkipped("") {
		t.Errorf("LiteLLMProbeSkipped ignores SkipLiteLLMProbe")
	}
}

// TestObserveCountsDanglingAgentPlistAndTokenLinksAsPresent pins that a
// symlink that does not resolve at wt's LaunchAgent plist or at the local
// token file reads as present with an error naming it, not absent, so the
// plan refuses it up front (naming the link) instead of planning a new plist
// or token that the write would then refuse at apply time.
func TestObserveCountsDanglingAgentPlistAndTokenLinksAsPresent(t *testing.T) {
	f := obsConfigured(t)
	delete(f.files, obsTokenPath)
	f.dangling = map[string]bool{obsAgentPath: true, obsTokenPath: true}
	st := Observe(context.Background(), f.Env(), ObserveOptions{})
	if a := st.Agent; !a.Present || a.Managed || !strings.Contains(a.Err, obsAgentPath+" is a symlink that does not resolve") {
		t.Errorf("dangling agent plist link: %+v", a)
	}
	if tk := st.Token; tk.Path != obsTokenPath || !tk.Exists || !strings.Contains(tk.Err, obsTokenPath+" is a symlink that does not resolve") {
		t.Errorf("dangling token link: %+v", tk)
	}
	st.Host.ConfigHome = "/Users/user_name/.config"
	p, err := BuildPlan(st, Desired{Desired: modelmode.Desired{Mode: modelclient.ModeLocal, TokenFile: obsTokenPath}})
	if err == nil || !strings.Contains(err.Error(), obsAgentPath) || !strings.Contains(err.Error(), obsTokenPath) || len(p.Steps) != 0 {
		t.Errorf("plan over dangling links: err %v, steps %d", err, len(p.Steps))
	}
}

// TestObserveCountsADanglingLiteLLMPlistLinkAsPresent pins that a LiteLLM
// plist path holding a symlink that does not resolve reads as present (with
// an error naming it), not absent, so a create plan refuses it instead of
// offering to write a new plist over the link.
func TestObserveCountsADanglingLiteLLMPlistLinkAsPresent(t *testing.T) {
	f := newFakeEnv(t)
	f.litellmBin = plLiteLLMBin
	f.files[f.configPath] = []byte("model_list: []\n")
	f.plistErr = &fs.PathError{Op: "open", Path: f.plistPath, Err: fs.ErrNotExist}
	f.dangling = map[string]bool{f.plistPath: true}
	st := Observe(context.Background(), f.Env(), ObserveOptions{})
	lp := st.LiteLLMPlist
	if !lp.Present || !strings.Contains(lp.Err, f.plistPath+" is a symlink that does not resolve") {
		t.Fatalf("dangling plist link: %+v", lp)
	}
	st.Host.ConfigHome = "/Users/user_name/.config"
	p, err := BuildPlan(st, Desired{Desired: modelmode.Desired{Mode: modelclient.ModeLocal}, AdminWant: AdminWant{LiteLLM: LiteLLMCreate}})
	if err == nil || !strings.Contains(err.Error(), "already exists") || len(p.Steps) != 0 {
		t.Errorf("create over a dangling link: err %v, steps %d", err, len(p.Steps))
	}
}

// TestObservePassesTheAgentAsTheLocalFallback pins the handoff: modelsetup
// reads the agent plist and hands its token file and listen address to
// modelmode.Observe as the local fallback, so a local-mode read with nothing
// stored pings the agent's listen with the agent's token.
func TestObservePassesTheAgentAsTheLocalFallback(t *testing.T) {
	f := obsConfigured(t)
	f.configFile.Table.URL = ""
	f.configFile.Table.TokenFile = ""
	f.files[obsAgentPath] = RenderAgentPlist(AgentSpec{Binary: "/b/wt-model", Listen: "127.0.0.1:9911", TokenFile: "/a/tok", Path: "/bin", Home: "/h"})
	f.files["/a/tok"] = []byte("tok-AGENT\n")
	f.modes["/a/tok"] = 0o600
	st := Observe(context.Background(), f.Env(), ObserveOptions{})
	if !f.called("Net.Ping http://127.0.0.1:9911") {
		t.Errorf("calls = %q, want the agent's listen pinged", f.calls)
	}
	if len(f.pingTokens) != 1 || f.pingTokens[0] != "tok-AGENT" {
		t.Errorf("ping tokens = %q, want the agent's token", f.pingTokens)
	}
	if st.Agent.Listen != "127.0.0.1:9911" {
		t.Errorf("Agent.Listen = %q", st.Agent.Listen)
	}
}

// TestObserveReadsTheGatewaySwitch pins that Observe fills State.Gateway from
// the Env seam, and leaves it zero when the seam is nil.
func TestObserveReadsTheGatewaySwitch(t *testing.T) {
	f := obsConfigured(t)
	env := f.Env()
	env.Gateway = func() GatewayState { return GatewayState{SubscriptionPassthrough: true} }
	if st := Observe(context.Background(), env, ObserveOptions{}); !st.Gateway.SubscriptionPassthrough {
		t.Errorf("Gateway = %+v, want the switch on", st.Gateway)
	}
	env.Gateway = nil
	if st := Observe(context.Background(), env, ObserveOptions{}); st.Gateway != (GatewayState{}) {
		t.Errorf("Gateway = %+v with no seam, want zero", st.Gateway)
	}
}

// TestObservePlatformAndAgentMatchObserve pins that the two extracted reads
// give exactly what Observe reports for the platform and the agent, in a
// supported host, an unsupported one and one with no plist. ObserveService
// calls the same two functions, so this is what keeps it and Observe from
// drifting apart.
func TestObservePlatformAndAgentMatchObserve(t *testing.T) {
	managed := string(RenderAgentPlist(AgentSpec{Binary: "/b/wt-model", Listen: DefaultListen, TokenFile: obsTokenPath, Path: "/bin", Home: "/h"}))
	cases := map[string]func(f *fakeEnv){
		"darwin with a managed plist and a loaded job": func(f *fakeEnv) {
			f.putFile(obsAgentPath, managed, 0o644)
			f.jobs[AgentLabel] = LaunchdJob{Loaded: true, Running: true, PID: 7}
			f.jobArgs = map[string][]string{AgentLabel: {"/b/wt-model", "serve"}}
		},
		"not darwin": func(f *fakeEnv) {
			f.goos = "linux"
			f.putFile(obsAgentPath, managed, 0o644)
		},
		"darwin with no plist": func(f *fakeEnv) {},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f := obsConfigured(t)
			setup(f)
			ctx := context.Background()
			want := Observe(ctx, f.Env(), ObserveOptions{})
			platform := observePlatform(f.Env())
			if !reflect.DeepEqual(platform, want.Platform) {
				t.Errorf("observePlatform = %+v, Observe says %+v", platform, want.Platform)
			}
			if agent := observeAgent(ctx, f.Env(), platform); !reflect.DeepEqual(agent, want.Agent) {
				t.Errorf("observeAgent = %+v, Observe says %+v", agent, want.Agent)
			}
		})
	}
}

// TestObserveTokenCheckAcceptsTheHostToken pins that the Setup tab's "server
// holds this token" check is made when the session's token_file is the
// host-only token the server reads (<token dir>/host), carrying the host
// file's fingerprint, and that Observe hands modelmode the token directory it
// resolved so the local plan finds the same file. It matters because once a
// local session uses the host token the row must still say whether the server
// accepts the credential the session sends (#853).
func TestObserveTokenCheckAcceptsTheHostToken(t *testing.T) {
	const hostPath = "/Users/user_name/.config/wt-model/tokens/host"
	const hostTok = "host-SECRET-abcdef0123456789"
	setup := func(t *testing.T) *fakeEnv {
		f := obsConfigured(t)
		f.files[obsAgentPath] = RenderAgentPlist(AgentSpec{Binary: "/b/wt-model", Listen: DefaultListen, TokenFile: obsTokenPath, Path: "/bin", Home: "/h"})
		f.ping = modelapi.Ping{APIMajor: 1, Schema: 1, Server: "wt-model"}
		f.configFile.Table.TokenFile = hostPath
		return f
	}

	f := setup(t)
	f.files[hostPath] = []byte(hostTok + "\n")
	f.modes[hostPath] = 0o600
	st := Observe(context.Background(), f.Env(), ObserveOptions{})
	if st.HostToken != hostPath {
		t.Fatalf("HostToken = %q, want %q", st.HostToken, hostPath)
	}
	if want := (TokenCheck{Checked: true, Fingerprint: tokenfile.Fingerprint(hostTok), Holds: HoldsYes}); st.TokenCheck != want {
		t.Errorf("host token stored: TokenCheck = %+v, want %+v", st.TokenCheck, want)
	}
	if strings.Contains(fmt.Sprintf("%+v", st), hostTok) {
		t.Errorf("the State holds the host token's value")
	}

	// A live hand-started server (no plist) whose record names no token
	// directory reads no host token: the stored path is then neither served
	// nor the host's.
	f = setup(t)
	delete(f.files, obsAgentPath)
	f.files[hostPath] = []byte(hostTok + "\n")
	f.modes[hostPath] = 0o600
	f.files["/Users/user_name/.config/wt-model/serve.json"] = []byte(`{"pid": 7, "listen": "127.0.0.1:8787", "token_file": "` + obsTokenPath + `"}`)
	st = Observe(context.Background(), f.Env(), ObserveOptions{})
	if st.HostToken != "" || st.TokenCheck != (TokenCheck{}) {
		t.Errorf("record without token_dir: HostToken = %q, TokenCheck = %+v, want none and unchecked", st.HostToken, st.TokenCheck)
	}

	// With a plist the restart runs it, so the directory is the plist's
	// (here the default), whatever the live record says.
	f = setup(t)
	f.files[hostPath] = []byte(hostTok + "\n")
	f.modes[hostPath] = 0o600
	f.files["/Users/user_name/.config/wt-model/serve.json"] = []byte(`{"pid": 7, "listen": "127.0.0.1:8787", "token_file": "` + obsTokenPath + `"}`)
	st = Observe(context.Background(), f.Env(), ObserveOptions{})
	if st.HostToken != hostPath {
		t.Errorf("plist and a record without token_dir: HostToken = %q, want the plist's directory's %q", st.HostToken, hostPath)
	}

	// No host file: the stored path is a stray file, and nothing is claimed.
	f = setup(t)
	f.files[hostPath+".x"] = []byte(hostTok + "\n")
	st = Observe(context.Background(), f.Env(), ObserveOptions{})
	if st.HostToken != "" || st.TokenCheck != (TokenCheck{}) {
		t.Errorf("no host file: HostToken = %q, TokenCheck = %+v, want none and unchecked", st.HostToken, st.TokenCheck)
	}
}
