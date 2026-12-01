package modelsetup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/modelping"
	"github.com/ohanaverse/local-ai-setup/wt/internal/servestate"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tokenfile"
)

const (
	svcHome     = "/Users/user_name"
	svcPlist    = svcHome + "/Library/LaunchAgents/local.wt-model.serve.plist"
	svcToken    = svcHome + "/.config/wt-model/server.token"
	svcListen   = "127.0.0.1:8787"
	svcSentinel = "SENTINEL-token-value-9f3a"
)

// svcManaged places a wt-managed plist naming tokenFile and a loaded job, and
// returns the fake for further setup.
func svcManaged(t *testing.T, tokenFile string) *fakeEnv {
	t.Helper()
	f := newFakeEnv(t)
	f.putFile(svcPlist, string(RenderAgentPlist(AgentSpec{
		Binary: "/Users/user_name/.local/bin/wt-model", Listen: svcListen, TokenFile: tokenFile,
		Path: "/usr/bin", Home: svcHome,
	})), 0o644)
	f.jobs[AgentLabel] = LaunchdJob{Loaded: true, Running: true, PID: 4242}
	return f
}

// TestServiceSessionsReadBeforeAnyChange pins that ObserveService counts the
// client sessions through the sessions seam and changes nothing on the
// machine: it matters because the plan decides whether to ask a question from
// this one read, and an observation that restarted or wrote anything would
// make that read part of the change.
func TestServiceSessionsReadBeforeAnyChange(t *testing.T) {
	f := svcManaged(t, svcToken)
	f.putFile(svcToken, "tok\n", 0o600)
	f.setRecord(servestate.Record{PID: 4242, Listen: svcListen, TokenFile: svcToken, Started: f.now})
	f.sessionsReply = map[string]int{"omlx/a": 2}

	st := ObserveService(context.Background(), f.Env(), ServiceObserve{})
	if st.Sessions.Outcome != SessionsCounted || st.Sessions.Total != 2 || st.Sessions.Models["omlx/a"] != 2 {
		t.Fatalf("Sessions = %+v, want counted, total 2, omlx/a 2", st.Sessions)
	}
	if !st.Record.Seen || !st.Record.Alive {
		t.Errorf("Record = %+v, want seen and alive", st.Record)
	}
	if f.sessionsCalls != 1 {
		t.Errorf("sessions read %d times, want once", f.sessionsCalls)
	}
	for _, p := range []string{"Launchd.Bootout", "Launchd.Kickstart", "Launchd.Bootstrap", "FS.WriteAtomic", "FS.WriteNew", "FS.Remove", "FS.Chmod"} {
		if f.called(p) {
			t.Errorf("observation made a %s call; it must be read-only (calls: %q)", p, f.calls)
		}
	}
}

// TestObserveServiceSessionsOutcomes pins how each answer of the sessions read
// maps to an outcome: it matters because a refused token (a hand rotation) or
// an unreadable server must never read as "no sessions", and a dead record
// must never be asked.
func TestObserveServiceSessionsOutcomes(t *testing.T) {
	rec := servestate.Record{PID: 4242, Listen: svcListen, TokenFile: svcToken}
	cases := []struct {
		name      string
		record    bool
		dead      bool
		err       error
		want      SessionsOutcome
		wantCalls int
	}{
		{"no record", false, false, nil, SessionsNoServer, 0},
		{"dead pid", true, true, nil, SessionsStale, 0},
		{"stale error from the seam", true, false, &servestate.StaleError{PID: 4242}, SessionsStale, 1},
		{"401", true, false, &modelping.UnauthorizedError{Addr: "x"}, SessionsRefused, 1},
		{"wrapped 401", true, false, fmt.Errorf("catalog: %w", &modelping.UnauthorizedError{Addr: "x"}), SessionsRefused, 1},
		{"dial error", true, false, errors.New("dial tcp 127.0.0.1:8787: connect: connection refused\nsecond line\x1b[0m"), SessionsUnread, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := svcManaged(t, svcToken)
			f.putFile(svcToken, "tok\n", 0o600)
			if c.record {
				f.setRecord(rec)
			}
			if c.dead {
				f.pidsAlive = map[int]bool{4242: false}
			}
			f.sessionsErr = c.err
			st := ObserveService(context.Background(), f.Env(), ServiceObserve{})
			if st.Sessions.Outcome != c.want {
				t.Fatalf("outcome = %v, want %v", st.Sessions.Outcome, c.want)
			}
			if f.sessionsCalls != c.wantCalls {
				t.Errorf("sessions calls = %d, want %d", f.sessionsCalls, c.wantCalls)
			}
			if c.want == SessionsUnread {
				r := st.Sessions.Reason
				if r == "" || strings.ContainsAny(r, "\n\r\t\x1b") {
					t.Errorf("Reason = %q, want one clean non-empty line", r)
				}
			} else if st.Sessions.Reason != "" {
				t.Errorf("Reason = %q, want empty", st.Sessions.Reason)
			}
			if c.dead && st.Record.Alive {
				t.Error("Record.Alive is true for a dead pid")
			}
		})
	}
}

// TestObserveServiceTokenFileProblems pins the token file facts and the
// one-line problem text: it matters because the plan refuses on a file serve
// would not load (a crash loop under KeepAlive), and a loose file must never
// be read.
func TestObserveServiceTokenFileProblems(t *testing.T) {
	t.Run("good", func(t *testing.T) {
		f := svcManaged(t, svcToken)
		f.putFile(svcToken, "tok\n", 0o600)
		st := ObserveService(context.Background(), f.Env(), ServiceObserve{})
		if st.Token.Problem != "" || !st.Token.Exists || st.Token.HasKind || st.Token.Perm != 0o600 || !st.Token.ModTime.Equal(f.now) {
			t.Errorf("Token = %+v, want a clean 0600 file", st.Token)
		}
	})
	t.Run("loose", func(t *testing.T) {
		f := svcManaged(t, svcToken)
		f.putFile(svcToken, "tok\n", 0o644)
		st := ObserveService(context.Background(), f.Env(), ServiceObserve{})
		if !strings.Contains(st.Token.Problem, "chmod 600") || !strings.Contains(st.Token.Problem, svcToken) {
			t.Errorf("Problem = %q, want the path and chmod 600", st.Token.Problem)
		}
		if !st.Token.HasKind || st.Token.Kind != tokenfile.KindLoose || st.Token.Perm != 0o644 {
			t.Errorf("Token = %+v, want KindLoose, perm 0644", st.Token)
		}
		if f.called("FS.ReadFile " + svcToken) {
			t.Errorf("a loose token file was read (calls: %q)", f.calls)
		}
	})
	t.Run("missing", func(t *testing.T) {
		f := svcManaged(t, svcToken)
		st := ObserveService(context.Background(), f.Env(), ServiceObserve{})
		want := "token file " + svcToken + " does not exist; run wt-model setup"
		if st.Token.Exists || st.Token.Problem != want || !st.Token.HasKind || st.Token.Kind != tokenfile.KindStat {
			t.Errorf("Token = %+v, want missing with %q", st.Token, want)
		}
	})
	t.Run("empty", func(t *testing.T) {
		f := svcManaged(t, svcToken)
		f.putFile(svcToken, " \n", 0o600)
		st := ObserveService(context.Background(), f.Env(), ServiceObserve{})
		want := "token file " + svcToken + " is empty; run wt-model setup"
		if !st.Token.Exists || st.Token.Problem != want || st.Token.Kind != tokenfile.KindEmpty || !st.Token.HasKind {
			t.Errorf("Token = %+v, want empty with %q", st.Token, want)
		}
	})
}

// TestObserveServiceTokenPathPrecedence pins which token file is checked: it
// matters because the plist's --token-file is what the next start loads, so
// it must win over the record's (the running server's) and the default.
func TestObserveServiceTokenPathPrecedence(t *testing.T) {
	const plistTok, recTok = "/p/plist.token", "/r/record.token"
	def := svcHome + "/.config/wt-model/server.token"

	f := svcManaged(t, plistTok)
	f.setRecord(servestate.Record{PID: 4242, Listen: svcListen, TokenFile: recTok})
	if got := ObserveService(context.Background(), f.Env(), ServiceObserve{}).Token.Path; got != plistTok {
		t.Errorf("plist and record: path = %q, want the plist's %q", got, plistTok)
	}

	// An unmanaged plist still names the file the next start loads.
	f = newFakeEnv(t)
	f.putFile(svcPlist, "<plist><dict><key>ProgramArguments</key><array><string>/b</string><string>serve</string><string>--token-file</string><string>"+plistTok+"</string></array></dict></plist>", 0o644)
	if got := ObserveService(context.Background(), f.Env(), ServiceObserve{}).Token.Path; got != plistTok {
		t.Errorf("unmanaged plist: path = %q, want %q", got, plistTok)
	}

	f = newFakeEnv(t)
	f.setRecord(servestate.Record{PID: 4242, Listen: svcListen, TokenFile: recTok})
	if got := ObserveService(context.Background(), f.Env(), ServiceObserve{}).Token.Path; got != recTok {
		t.Errorf("record only: path = %q, want %q", got, recTok)
	}

	f = newFakeEnv(t)
	st := ObserveService(context.Background(), f.Env(), ServiceObserve{})
	if st.Token.Path != def || st.ConfigHome != svcHome+"/.config" || st.Home != svcHome {
		t.Errorf("nothing: path = %q config home %q home %q, want %q", st.Token.Path, st.ConfigHome, st.Home, def)
	}
}

// TestObserveServiceChecksTheLoadedJobsTokenFileForAHandWrittenPlist pins
// that a hand-written plist's loaded job is checked on the token file its
// own arguments name (either flag form): it matters because a kickstart
// re-runs the loaded arguments, not the plist's, so the job's file is the one
// the new server loads (F5).
func TestObserveServiceChecksTheLoadedJobsTokenFileForAHandWrittenPlist(t *testing.T) {
	const plistTok = "/p/plist.token"
	for _, args := range [][]string{
		{"/b", "serve", "--token-file", "/job/tok"},
		{"/b", "serve", "--token-file=/job/tok"},
	} {
		f := newFakeEnv(t)
		f.putFile(svcPlist, "<plist><dict><key>ProgramArguments</key><array><string>/b</string><string>serve</string><string>--token-file</string><string>"+plistTok+"</string></array></dict></plist>", 0o644)
		f.jobs[AgentLabel] = LaunchdJob{Loaded: true, Running: true, PID: 4242}
		f.jobArgs = map[string][]string{AgentLabel: args}
		if got := ObserveService(context.Background(), f.Env(), ServiceObserve{}).Token.Path; got != "/job/tok" {
			t.Errorf("args %q: path = %q, want the loaded job's /job/tok", args, got)
		}
	}
}

// TestObserveServiceReadsTheTLSPair pins that the restart state carries
// serve's own [gateway] key pair verdict: it matters because the plan refuses
// on it before any launchd call (F4), and a nil seam must read as no problem.
func TestObserveServiceReadsTheTLSPair(t *testing.T) {
	f := svcManaged(t, svcToken)
	env := f.Env()
	env.TLSPair = func(time.Time) string { return "tls_key /k is accessible by group or other" }
	if got := ObserveService(context.Background(), env, ServiceObserve{}).TLSPair; got != "tls_key /k is accessible by group or other" {
		t.Errorf("TLSPair = %q", got)
	}
	env.TLSPair = nil
	if got := ObserveService(context.Background(), env, ServiceObserve{}).TLSPair; got != "" {
		t.Errorf("nil seam: TLSPair = %q, want empty", got)
	}
}

// TestObserveServiceExposesBothTokenFilesForTheRefusal pins that, when the
// plist and the record name different token files, the state carries both
// paths (Token.Path the plist's, Record.Record.TokenFile the record's) and
// the sessions reader is still called once with the record: it matters
// because the plan's refusal for that disagreement (Task 1.6 rule 3) is what
// makes the reader's file and the plist's file the same file before any
// question, and it can only compare what observation reports.
func TestObserveServiceExposesBothTokenFilesForTheRefusal(t *testing.T) {
	const plistTok, recTok = "/p/plist.token", "/r/record.token"
	f := svcManaged(t, plistTok)
	f.setRecord(servestate.Record{PID: 4242, Listen: svcListen, TokenFile: recTok})
	f.sessionsReply = map[string]int{"omlx/a": 1}
	st := ObserveService(context.Background(), f.Env(), ServiceObserve{})
	if st.Token.Path != plistTok || st.Record.Record.TokenFile != recTok || !st.Record.Alive {
		t.Errorf("Token.Path = %q, Record.TokenFile = %q, Alive = %v, want %q, %q, true",
			st.Token.Path, st.Record.Record.TokenFile, st.Record.Alive, plistTok, recTok)
	}
	if f.sessionsCalls != 1 || st.Sessions.Outcome != SessionsCounted {
		t.Errorf("sessions calls = %d, outcome = %v, want one counted read", f.sessionsCalls, st.Sessions.Outcome)
	}
}

// TestObserveServiceInSessionAndRecordError pins InSession and a record read
// error as ObserveService reports them: it matters because the plan warns
// before restarting the server a session runs on, and an unreadable record
// must say why instead of reading as "no server".
func TestObserveServiceInSessionAndRecordError(t *testing.T) {
	f := svcManaged(t, svcToken)
	f.env["ANTHROPIC_BASE_URL"] = "http://localhost:8787/v1"
	if st := ObserveService(context.Background(), f.Env(), ServiceObserve{}); !st.InSession {
		t.Error("InSession = false with ANTHROPIC_BASE_URL naming the server")
	}
	f.env["ANTHROPIC_BASE_URL"] = "http://localhost:9999"
	if st := ObserveService(context.Background(), f.Env(), ServiceObserve{}); st.InSession {
		t.Error("InSession = true for another port")
	}

	g := newFakeEnv(t)
	env := g.Env()
	if err := os.WriteFile(env.Record.Path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	st := ObserveService(context.Background(), env, ServiceObserve{})
	if st.Record.Seen || st.Record.Err == "" || st.Sessions.Outcome != SessionsNoServer {
		t.Errorf("Record = %+v, Sessions = %+v, want an error text, unseen and no server", st.Record, st.Sessions)
	}
}

// TestInsideServerSession pins the address match behind InSession: it matters
// because only a session that reaches this very server should be warned, and
// 0.0.0.0, localhost and the literal listen are all ways to name it.
func TestInsideServerSession(t *testing.T) {
	vars := []string{"WT_MODEL_URL", "ANTHROPIC_BASE_URL", "OPENAI_BASE_URL", "OPENAI_API_BASE"}
	cases := []struct {
		listen, value string
		want          bool
	}{
		{"127.0.0.1:8787", "http://127.0.0.1:8787", true},
		{"127.0.0.1:8787", "http://localhost:8787/v1", true},
		{"127.0.0.1:8787", "http://0.0.0.0:8787", true},
		{"127.0.0.1:8787", "http://127.0.0.1:8788", false},
		{"127.0.0.1:8787", "http://example.com:8787", false},
		{"127.0.0.1:8787", "", false},
		{"0.0.0.0:8787", "http://127.0.0.1:8787", true},
		{"0.0.0.0:8787", "http://0.0.0.0:8787/", true},
		{"0.0.0.0:8787", "http://127.0.0.1:9", false},
		{"[::]:8787", "http://127.0.0.1:8787", true},
		{"[::]:8787", "http://localhost:8787/v1", true},
		{"[::]:8787", "http://localhost:80", false},
		{"192.168.1.5:8787", "http://192.168.1.5:8787", true},
		{"192.168.1.5:8787", "http://127.0.0.1:8787", false},
	}
	for _, v := range vars {
		for _, c := range cases {
			t.Run(v+" "+c.listen+" "+c.value, func(t *testing.T) {
				getenv := func(k string) string {
					if k == v {
						return c.value
					}
					return ""
				}
				if got := insideServerSession(getenv, c.listen); got != c.want {
					t.Errorf("insideServerSession(%s=%q, %q) = %v, want %v", v, c.value, c.listen, got, c.want)
				}
			})
		}
	}
	if insideServerSession(func(string) string { return "" }, "127.0.0.1:8787") {
		t.Error("an empty environment counts as inside a session")
	}
}

// TestServiceNeverPrintsTheToken pins that the observed state and the call
// record never hold the token value: it matters because the state is printed,
// logged and passed to plans, and the token must reach only the file store.
func TestServiceNeverPrintsTheToken(t *testing.T) {
	f := svcManaged(t, svcToken)
	f.putFile(svcToken, svcSentinel+"\n", 0o600)
	f.setRecord(servestate.Record{PID: 4242, Listen: svcListen, TokenFile: svcToken})
	f.sessionsReply = map[string]int{"omlx/a": 1}
	st := ObserveService(context.Background(), f.Env(), ServiceObserve{})

	if out := fmt.Sprintf("%+v %#v", st, st); strings.Contains(out, svcSentinel) {
		t.Errorf("the state holds the token: %s", out)
	}
	for _, c := range f.calls {
		if strings.Contains(c, svcSentinel) {
			t.Errorf("a recorded call holds the token: %q", c)
		}
	}
	if len(f.pingTokens) != 0 {
		t.Errorf("ObserveService pinged with %d token(s), want no ping", len(f.pingTokens))
	}
	if st.Token.Problem != "" {
		t.Errorf("Problem = %q for a good file", st.Token.Problem)
	}

	// A failure path that has seen the file's mode must not quote its content either.
	f.putFile(svcToken, svcSentinel+"\n", 0o644)
	st = ObserveService(context.Background(), f.Env(), ServiceObserve{})
	if out := fmt.Sprintf("%+v %#v", st, st); strings.Contains(out, svcSentinel) {
		t.Errorf("the state of a loose file holds the token: %s", out)
	}

	// The restart plan and its refusals hold no token either.
	f.putFile(svcToken, svcSentinel+"\n", 0o600)
	st = ObserveService(context.Background(), f.Env(), ServiceObserve{})
	checkPlan := func(what string, p ServicePlan, err error) {
		t.Helper()
		all := []string{p.Format(), p.Question, fmt.Sprintf("%+v %#v", p, p)}
		for _, s := range p.Steps {
			all = append(all, s.Detail, s.Path, s.Value)
		}
		all = append(all, p.Notes...)
		for _, a := range p.Advice {
			all = append(all, a.Text)
		}
		if err != nil {
			all = append(all, err.Error())
		}
		for _, s := range all {
			if strings.Contains(s, svcSentinel) {
				t.Errorf("%s holds the token: %q", what, s)
			}
		}
	}
	p, err := BuildServicePlan(st, ServiceWant{Op: OpRestart})
	if err != nil {
		t.Fatalf("restart plan: %v", err)
	}
	checkPlan("restart plan", p, nil)
	f.putFile(svcToken, svcSentinel+"\n", 0o644)
	st = ObserveService(context.Background(), f.Env(), ServiceObserve{})
	p, err = BuildServicePlan(st, ServiceWant{Op: OpRestart})
	if err == nil {
		t.Error("a loose token file did not refuse the restart plan")
	}
	checkPlan("restart refusal", p, err)
}
