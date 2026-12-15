package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelping"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelsetup"
	"github.com/ohanaverse/local-ai-setup/wt/internal/servestate"
)

// serviceSentinel is the token the fakes write: a test that finds it in any
// output, error, call or question has found a leak.
const serviceSentinel = "SENTINEL-TOKEN-do-not-leak-0123456789abcdef"

// serviceFakes is the cmd-level double of the service engine's machine, for
// the commands that plan and apply through runServicePlan (restart now,
// rotate and copy-to later). What: a managed plist, a token file (mode 0600)
// and a live serve.json are REAL files under one t.TempDir(), read through
// modelsetup's real FS (whose mutating calls refuse outside os.TempDir(), a
// guard this home is inside); launchd, the ping, the host clock and the
// sessions, pid and shield seams are fakes that record into calls. Why: the
// modelsetup package's own fakeEnv is unexported test code, and rootCmdWith
// passes the zero runtime whose empty record store reads and writes nothing;
// a cmd test needs the whole path from the cobra flags to the exit code.
type serviceFakes struct {
	t    *testing.T
	home string
	now  time.Time

	tokenFile string
	plist     string
	store     servestate.Store

	// calls is every launchd mutation, ping-free seam use and question, in
	// order; never a token.
	calls []string
	// pingTokens is every token the Ping seam received.
	pingTokens []string
	pingErr    error
	// pingFor, when set, answers each ping by the token it carried: a nil
	// error accepts it, any other error is returned with the Kind it names
	// (named-token tests emulate a server that reads the token directory).
	pingFor func(token string) (modelping.Kind, error)
	// pingGrants, when set, is the token_grants a clean ping carries.
	pingGrants *modelapi.TokenGrants
	// grantsFor, when set, is the token_grants a clean ping carries for the
	// token it carried (pingGrants is then unused): a nil answer is a ping
	// without the field, as an older server sends.
	grantsFor func(token string) *modelapi.TokenGrants

	env         map[string]string
	sessions    map[string]int
	sessionsErr error
	// sessionTokens is the Tokens half of the Sessions answer: nil means the
	// server does not report token names.
	sessionTokens map[string]int
	pidsAlive     map[int]bool

	shieldCalls, releaseCalls int

	// onStart runs after a successful Kickstart or Bootstrap: by default it
	// writes the new server's record.
	onStart func()

	questions []string
	answer    bool
	answerErr error

	// scan is the stale-copy scan's file access; Env installs it.
	scan *fakeScan
}

func newServiceFakes(t *testing.T) *serviceFakes {
	t.Helper()
	f := &serviceFakes{
		t:         t,
		home:      t.TempDir(),
		now:       time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC),
		env:       map[string]string{},
		pidsAlive: map[int]bool{},
		scan:      &fakeScan{files: map[string][]byte{}},
	}
	cfgDir := filepath.Join(f.home, ".config", "wt-model")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	f.tokenFile = filepath.Join(cfgDir, "server.token")
	if err := os.WriteFile(f.tokenFile, []byte(serviceSentinel+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	agents := filepath.Join(f.home, "Library", "LaunchAgents")
	if err := os.MkdirAll(agents, 0o755); err != nil {
		t.Fatal(err)
	}
	f.plist = filepath.Join(agents, modelsetup.AgentLabel+".plist")
	body := modelsetup.RenderAgentPlist(modelsetup.AgentSpec{
		Binary: f.home + "/bin/wt-model", Listen: modelsetup.DefaultListen,
		TokenFile: f.tokenFile, Path: "/usr/bin", Home: f.home,
	})
	if err := os.WriteFile(f.plist, body, 0o644); err != nil {
		t.Fatal(err)
	}
	f.store = servestate.Store{Path: filepath.Join(cfgDir, "serve.json")}
	if err := f.store.Write(servestate.Record{
		PID: 4242, Listen: modelsetup.DefaultListen, TokenFile: f.tokenFile, Started: f.now,
	}); err != nil {
		t.Fatal(err)
	}
	f.onStart = func() {
		if err := f.store.Write(servestate.Record{
			PID: 4243, Listen: modelsetup.DefaultListen, TokenFile: f.tokenFile, Started: f.now.Add(time.Second),
		}); err != nil {
			t.Fatal(err)
		}
	}
	// The restart's tunables shrunk: the fake clock makes them instant, and
	// a test that waits for the timeout does it in a few polls.
	restoreDur := func(p *time.Duration, v time.Duration) {
		old := *p
		*p = v
		t.Cleanup(func() { *p = old })
	}
	restoreDur(&modelsetup.RestartTimeout, 3*time.Second)
	restoreDur(&modelsetup.RestartPoll, time.Second)
	restoreDur(&modelsetup.BootstrapRetryWindow, 3*time.Second)
	restoreDur(&modelsetup.BootstrapRetryEvery, time.Second)
	return f
}

func (f *serviceFakes) rec(format string, a ...any) {
	f.calls = append(f.calls, fmt.Sprintf(format, a...))
}

// has reports whether calls holds an entry with the prefix.
func (f *serviceFakes) has(prefix string) bool {
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

// mutations lists the launchd changes issued.
func (f *serviceFakes) mutations() []string {
	var out []string
	for _, c := range f.calls {
		if strings.HasPrefix(c, "Launchd.Kickstart") || strings.HasPrefix(c, "Launchd.Bootstrap") || strings.HasPrefix(c, "Launchd.Bootout") {
			out = append(out, c)
		}
	}
	return out
}

func (f *serviceFakes) currentPID() int {
	r, ok, _ := f.store.Read()
	if !ok {
		return 0
	}
	return r.PID
}

// fakeScan is the double's ScanFS: a map of path to content, never the real
// home. What: it records every path the scan asks for in asked. Why: the real
// scan seam refuses under testing.Testing(), so an uninstalled fake would
// make every stale-copy scan skip its locations instead of reading them.
type fakeScan struct {
	files map[string][]byte
	asked []string
}

func (s *fakeScan) ReadCapped(path string, _ int64) ([]byte, modelsetup.ScanStatus, error) {
	s.asked = append(s.asked, path)
	data, ok := s.files[path]
	if !ok {
		return nil, modelsetup.ScanAbsent, os.ErrNotExist
	}
	return data, modelsetup.ScanRead, nil
}

// List lists every file under root and finishes, so it never needs to record
// or honour the finished directories (done is left alone, as ScanFS allows).
func (s *fakeScan) List(_ context.Context, root string, _ map[string]bool) ([]modelsetup.ScanFile, error) {
	s.asked = append(s.asked, root)
	var out []modelsetup.ScanFile
	for p := range s.files {
		if strings.HasPrefix(p, root+string(filepath.Separator)) {
			out = append(out, modelsetup.ScanFile{Path: p})
		}
	}
	return out, nil
}

// askedUnder reports whether the scan was asked for root or anything under it.
func (s *fakeScan) askedUnder(root string) bool {
	for _, p := range s.asked {
		if p == root || strings.HasPrefix(p, root+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

type fakeServiceLaunchd struct {
	modelsetup.Launchd
	f *serviceFakes
}

func (x fakeServiceLaunchd) Available() bool { return true }

func (x fakeServiceLaunchd) Print(context.Context, string) (modelsetup.LaunchdJob, error) {
	var args []string
	if data, err := os.ReadFile(x.f.plist); err == nil {
		if p, perr := modelsetup.ParseAgentPlist(data, modelsetup.AgentLabel); perr == nil {
			args = p.Args
		}
	}
	return modelsetup.LaunchdJob{Loaded: true, Running: true, PID: x.f.currentPID(), Arguments: args}, nil
}

func (x fakeServiceLaunchd) Kickstart(_ context.Context, _ string, kill bool) error {
	x.f.rec("Launchd.Kickstart kill=%t", kill)
	x.f.onStart()
	return nil
}

func (x fakeServiceLaunchd) Bootstrap(_ context.Context, plistPath string) error {
	x.f.rec("Launchd.Bootstrap %s", plistPath)
	x.f.onStart()
	return nil
}

func (x fakeServiceLaunchd) Bootout(context.Context, string) error {
	x.f.rec("Launchd.Bootout")
	return nil
}

type fakeServiceNet struct {
	modelsetup.Net
	f *serviceFakes
}

func (x fakeServiceNet) Ping(_ context.Context, ep modelping.Endpoint) (modelapi.Ping, modelping.Kind, string, error) {
	x.f.pingTokens = append(x.f.pingTokens, ep.Token)
	if x.f.pingErr != nil {
		return modelapi.Ping{}, modelping.KindUnreachable, x.f.pingErr.Error(), x.f.pingErr
	}
	if x.f.pingFor != nil {
		if kind, err := x.f.pingFor(ep.Token); err != nil {
			return modelapi.Ping{}, kind, err.Error(), err
		}
	}
	grants := x.f.pingGrants
	if x.f.grantsFor != nil {
		grants = x.f.grantsFor(ep.Token)
	}
	return modelapi.Ping{APIMajor: modelapi.APIMajor, Schema: modelapi.SchemaVersion, Server: "wt-model", TokenGrants: grants}, modelping.KindNone, "", nil
}

type fakeServiceHost struct {
	modelsetup.Host
	f *serviceFakes
}

func (x fakeServiceHost) Home() (string, error)  { return x.f.home, nil }
func (x fakeServiceHost) Getenv(k string) string { return x.f.env[k] }
func (x fakeServiceHost) GOOS() string           { return "darwin" }

// UID is the running user's, not a fixed 501: the token tests write real
// files, and a token file is trusted only when its owner is the host's UID,
// so a fixed value fails on every machine whose user is not 501 (a CI guest
// account, for one).
func (x fakeServiceHost) UID() int       { return os.Getuid() }
func (x fakeServiceHost) Now() time.Time { return x.f.now }
func (x fakeServiceHost) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	x.f.now = x.f.now.Add(d)
	return nil
}

// Env is the double's machine: real FS and files, fake launchd, ping, host
// and sessions, pid and shield seams.
func (f *serviceFakes) Env() modelsetup.Env {
	base := modelsetup.DefaultEnv()
	base.Launchd = fakeServiceLaunchd{Launchd: base.Launchd, f: f}
	base.Net = fakeServiceNet{Net: base.Net, f: f}
	base.Host = fakeServiceHost{Host: base.Host, f: f}
	base.Record = f.store
	base.Scan = f.scan
	base.Sessions = func(context.Context, servestate.Record) (servestate.SessionSummary, error) {
		if f.sessionsErr != nil {
			return servestate.SessionSummary{}, f.sessionsErr
		}
		return servestate.SessionSummary{Models: f.sessions, Tokens: f.sessionTokens}, nil
	}
	base.PidAlive = func(pid int) bool {
		alive, ok := f.pidsAlive[pid]
		return !ok || alive
	}
	base.Shield = func() func() {
		f.shieldCalls++
		f.rec("Shield")
		return func() {
			f.releaseCalls++
			f.rec("Shield.release")
		}
	}
	return base
}

// use points h's service seams at the double: its Env, and a confirmation
// that records the question (into questions and calls) and answers from
// answer and answerErr.
func (f *serviceFakes) use(h *host) {
	h.serviceEnv = f.Env
	h.confirmChange = func(q string) (bool, error) {
		f.questions = append(f.questions, q)
		f.rec("confirmChange %s", q)
		return f.answer, f.answerErr
	}
}

// exec runs `wt-model <args>` over the real tree with the double's record
// store, like execWTModel, and returns the two streams and the error.
func (f *serviceFakes) exec(t *testing.T, h *host, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	var errOut bytes.Buffer
	stdout, err = f.execStderr(t, h, &errOut, args...)
	return stdout, errOut.String(), err
}

// execStderr is exec with the caller's stderr writer; it returns stdout.
func (f *serviceFakes) execStderr(t *testing.T, h *host, errOut io.Writer, args ...string) (stdout string, err error) {
	t.Helper()
	asWTModel(t)
	cmd := rootCmdOver(fakeDeps, h, serveRuntime{Record: f.store})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(errOut)
	cmd.SetArgs(args)
	err = cmd.ExecuteContext(t.Context())
	return out.String(), err
}
