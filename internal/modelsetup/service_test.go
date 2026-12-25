package modelsetup

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/wt/internal/modelping"
	"github.com/ohanaverse/wt/internal/servestate"
	"github.com/ohanaverse/wt/internal/tokenfile"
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

// TestReadTokenFileReportsSymlinkDirDanglingAndOwner pins the facts about the
// token file's path that rotate refuses on and status shows: a symlink and
// its target, a directory, a dangling link and a foreign owner. It matters
// because a token written through a dotfiles symlink lands in a repository
// working tree, and a file this user does not own cannot be replaced safely.
func TestReadTokenFileReportsSymlinkDirDanglingAndOwner(t *testing.T) {
	const target = "/Users/user_name/dotfiles/server.token"
	t.Run("symlink to a real file", func(t *testing.T) {
		f := newFakeEnv(t)
		f.putFile(target, "tok-for-the-test-xxxxxxxxxxxxxxxxxxxxxxxxx\n", 0o600)
		f.links[svcToken] = target
		ts := readTokenFile(f.Env(), svcToken)
		if !ts.Symlink || ts.LinkTarget != target || ts.Dangling || !ts.Exists || ts.Problem != "" {
			t.Errorf("state = %+v, want a good symlink to %s", ts, target)
		}
		if ts.Perm != 0o600 {
			t.Errorf("Perm = %v, want the followed file's 0600", ts.Perm)
		}
	})
	t.Run("relative symlink", func(t *testing.T) {
		// A stow-style link: its text is relative to the link's directory.
		// The refusal's way out names this target as the token file to set,
		// so it must be the resolved absolute path, never the raw link text.
		f := newFakeEnv(t)
		f.putFile(target, "tok-for-the-test-xxxxxxxxxxxxxxxxxxxxxxxxx\n", 0o600)
		f.links[svcToken] = "../../dotfiles/server.token"
		ts := readTokenFile(f.Env(), svcToken)
		if !ts.Symlink || ts.LinkTarget != target || ts.Problem != "" {
			t.Errorf("state = %+v, want the resolved target %s", ts, target)
		}
	})
	t.Run("relative dangling symlink", func(t *testing.T) {
		f := newFakeEnv(t)
		f.links[svcToken] = "../../dotfiles/server.token"
		f.dangling[svcToken] = true
		ts := readTokenFile(f.Env(), svcToken)
		if !ts.Dangling || !strings.Contains(ts.Problem, target) {
			t.Errorf("state = %+v, want the dangling problem to name %s", ts, target)
		}
	})
	t.Run("dangling symlink", func(t *testing.T) {
		f := newFakeEnv(t)
		f.dangling[svcToken] = true
		ts := readTokenFile(f.Env(), svcToken)
		if !ts.Symlink || !ts.Dangling || !ts.Exists || ts.Problem == "" {
			t.Errorf("state = %+v, want a dangling symlink that exists and has a problem", ts)
		}
	})
	// #798: a link to a link names the end of the chain, the file a token
	// written through it would land in, so the way out "set the token file to
	// <target>" names a file that is no link and is not refused again.
	t.Run("two-hop chain", func(t *testing.T) {
		const mid = "/Users/user_name/.dotfiles-current/server.token"
		f := newFakeEnv(t)
		f.putFile(target, "tok-for-the-test-xxxxxxxxxxxxxxxxxxxxxxxxx\n", 0o600)
		f.links[svcToken] = mid
		f.links[mid] = target
		ts := readTokenFile(f.Env(), svcToken)
		if !ts.Symlink || ts.LinkTarget != target || ts.Dangling || ts.LinkLoop || ts.Problem != "" {
			t.Errorf("state = %+v, want a good chain ending at %s", ts, target)
		}
	})
	t.Run("relative chain", func(t *testing.T) {
		// Each hop is relative to its own link's directory, not the first's.
		const mid = "/Users/user_name/stow/wt/server.token"
		f := newFakeEnv(t)
		f.putFile(target, "tok-for-the-test-xxxxxxxxxxxxxxxxxxxxxxxxx\n", 0o600)
		f.links[svcToken] = "../../stow/wt/server.token"
		f.links[mid] = "../../dotfiles/server.token"
		ts := readTokenFile(f.Env(), svcToken)
		if !ts.Symlink || ts.LinkTarget != target || ts.Problem != "" {
			t.Errorf("state = %+v, want the chain resolved to %s", ts, target)
		}
	})
	t.Run("chain that dangles", func(t *testing.T) {
		const mid, gone = "/Users/user_name/.dotfiles-current/server.token", "/Users/user_name/gone/server.token"
		f := newFakeEnv(t)
		f.links[svcToken] = mid
		f.links[mid] = gone
		ts := readTokenFile(f.Env(), svcToken)
		want := "token file " + svcToken + " is a symlink to " + gone + ", which does not exist; run wt-model setup"
		if !ts.Dangling || ts.LinkTarget != gone || ts.Problem != want {
			t.Errorf("state = %+v, want dangling at %s with problem %q", ts, gone, want)
		}
	})
	t.Run("cycle", func(t *testing.T) {
		const a, b = "/Users/user_name/a.token", "/Users/user_name/b.token"
		f := newFakeEnv(t)
		f.links[svcToken] = a
		f.links[a] = b
		f.links[b] = a
		ts := readTokenFile(f.Env(), svcToken)
		want := "token file " + svcToken + " is a chain of symlinks that never reaches a file (it loops at " + a + "); run wt-model setup"
		if !ts.Symlink || !ts.LinkLoop || ts.Dangling || ts.Problem != want {
			t.Errorf("state = %+v, want a loop with problem %q", ts, want)
		}
	})
	t.Run("directory", func(t *testing.T) {
		f := newFakeEnv(t)
		f.dirs[svcToken] = true
		ts := readTokenFile(f.Env(), svcToken)
		if !ts.IsDir || ts.Symlink || ts.Problem == "" {
			t.Errorf("state = %+v, want IsDir with a problem", ts)
		}
	})
	t.Run("owner", func(t *testing.T) {
		f := newFakeEnv(t)
		f.putFile(svcToken, "tok\n", 0o600)
		if ts := readTokenFile(f.Env(), svcToken); ts.NotOwned {
			t.Errorf("an unknown owner reads as NotOwned: %+v", ts)
		}
		f.owners[svcToken] = 501
		if ts := readTokenFile(f.Env(), svcToken); ts.NotOwned {
			t.Errorf("the host's own uid reads as NotOwned: %+v", ts)
		}
		f.owners[svcToken] = 502
		if ts := readTokenFile(f.Env(), svcToken); !ts.NotOwned {
			t.Errorf("uid 502 under host uid 501 is not NotOwned: %+v", ts)
		}
	})
}

// TestReadTokenFileProblemLinesAreOneCleanLineWithoutAToken pins the exact
// text of the directory and dangling-link problems and the owner a symlinked
// file reports. It matters because status and the plan print Problem as one
// line, a directory error has no OS error behind it (tokenProblem must not
// depend on one), a path or link target can carry control characters, and
// rotate refuses a symlink before it looks at the owner, so NotOwned only
// has to be right for a path that is not a link.
func TestReadTokenFileProblemLinesAreOneCleanLineWithoutAToken(t *testing.T) {
	const secret = "tok-for-the-test-xxxxxxxxxxxxxxxxxxxxxxxxx"
	oneLine := func(t *testing.T, got string) {
		t.Helper()
		if strings.ContainsAny(got, "\n\r\t\x1b") || strings.Contains(got, secret) {
			t.Errorf("problem %q is not one clean line without the token", got)
		}
	}
	t.Run("directory", func(t *testing.T) {
		f := newFakeEnv(t)
		f.putFile(svcToken, secret+"\n", 0o600)
		f.dirs[svcToken] = true
		ts := readTokenFile(f.Env(), svcToken)
		want := "token file " + svcToken + ": is a directory; run wt-model setup"
		if ts.Problem != want || ts.Kind != tokenfile.KindRead || !ts.HasKind {
			t.Errorf("state = %+v, want problem %q with KindRead", ts, want)
		}
		oneLine(t, ts.Problem)
	})
	t.Run("dangling link with a control character in its target", func(t *testing.T) {
		f := newFakeEnv(t)
		f.dangling[svcToken] = true
		f.links[svcToken] = "/Users/user_name/dot\nfiles/server.token"
		ts := readTokenFile(f.Env(), svcToken)
		want := "token file " + svcToken + " is a symlink to /Users/user_name/dot files/server.token, which does not exist; run wt-model setup"
		if ts.Problem != want {
			t.Errorf("Problem = %q, want %q", ts.Problem, want)
		}
		oneLine(t, ts.Problem)
	})
	t.Run("owner is the followed file's", func(t *testing.T) {
		const target = "/Users/user_name/dotfiles/server.token"
		f := newFakeEnv(t)
		f.putFile(target, secret+"\n", 0o600)
		f.links[svcToken] = target
		f.owners[target] = 502
		ts := readTokenFile(f.Env(), svcToken)
		if !ts.Symlink || !ts.NotOwned {
			t.Errorf("state = %+v, want a symlink whose followed target is not owned", ts)
		}
	})
}

// TestReadTokenFileFingerprintsAGoodFileAndNeverStoresTheToken pins that a
// readable token file gets its fingerprint and short flag and nothing else of
// the value. It matters because status compares copies by fingerprint, and
// the state is printed, logged and put in errors.
func TestReadTokenFileFingerprintsAGoodFileAndNeverStoresTheToken(t *testing.T) {
	const good = "tok-for-the-test-xxxxxxxxxxxxxxxxxxxxxxxxx"
	t.Run("good", func(t *testing.T) {
		f := newFakeEnv(t)
		f.putFile(svcToken, good+"\n", 0o600)
		ts := readTokenFile(f.Env(), svcToken)
		if ts.Fingerprint != tokenfile.Fingerprint(good) || ts.Short {
			t.Errorf("Fingerprint = %q, Short = %t, want %q and false", ts.Fingerprint, ts.Short, tokenfile.Fingerprint(good))
		}
		if got := fmt.Sprintf("%+v", ts); strings.Contains(got, good) {
			t.Errorf("the state prints the token: %s", got)
		}
	})
	t.Run("short", func(t *testing.T) {
		f := newFakeEnv(t)
		f.putFile(svcToken, "abcde\n", 0o600)
		ts := readTokenFile(f.Env(), svcToken)
		if !ts.Short || ts.Fingerprint != tokenfile.Fingerprint("abcde") {
			t.Errorf("state = %+v, want Short and the fingerprint of the 5-character token", ts)
		}
		if got := fmt.Sprintf("%+v", ts); strings.Contains(got, "abcde") {
			t.Errorf("the state prints the token: %s", got)
		}
	})
	t.Run("loose is not read", func(t *testing.T) {
		f := newFakeEnv(t)
		f.putFile(svcToken, good+"\n", 0o644)
		ts := readTokenFile(f.Env(), svcToken)
		if !ts.HasKind || ts.Kind != tokenfile.KindLoose || ts.Fingerprint != "" || ts.Short {
			t.Errorf("state = %+v, want KindLoose with no fingerprint", ts)
		}
		if f.called("FS.ReadFile " + svcToken) {
			t.Errorf("a loose token file was read (calls: %q)", f.calls)
		}
	})
	t.Run("empty", func(t *testing.T) {
		f := newFakeEnv(t)
		f.putFile(svcToken, " \n", 0o600)
		ts := readTokenFile(f.Env(), svcToken)
		if ts.Fingerprint != "" || ts.Short || ts.Kind != tokenfile.KindEmpty {
			t.Errorf("state = %+v, want KindEmpty with no fingerprint", ts)
		}
	})
}

// TestRealFSReadlinkReadsASymlinkUnderTempDir pins the real Readlink seam: it
// returns a link's target and fails on a regular file. It matters because
// rotate names the resolved target of a symlinked token file in its refusal.
func TestRealFSReadlinkReadsASymlinkUnderTempDir(t *testing.T) {
	dir := t.TempDir()
	target, link, plain := filepath.Join(dir, "target"), filepath.Join(dir, "link"), filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	got, err := realFS{}.Readlink(link)
	if err != nil || got != target {
		t.Errorf("Readlink(link) = %q, %v, want %q", got, err, target)
	}
	if _, err := (realFS{}).Readlink(plain); err == nil {
		t.Error("Readlink of a regular file returned no error")
	}
}

// TestReadTokenFileFollowsARealChainOfLinks runs readTokenFile over the real
// file system seam in a temp directory: a two-hop chain names its last file, a
// chain that dangles names the missing end, and a cycle (which the OS reports
// as "too many levels of symbolic links", not as missing) reads as a loop
// (#798). It matters because the fake cannot show what the OS's Stat returns
// for a cycle, and rotate's way out must name a path it would not refuse.
func TestReadTokenFileFollowsARealChainOfLinks(t *testing.T) {
	dir := t.TempDir()
	file, mid, link := filepath.Join(dir, "file"), filepath.Join(dir, "mid"), filepath.Join(dir, "link")
	if err := os.WriteFile(file, []byte("tok-for-the-test-xxxxxxxxxxxxxxxxxxxxxxxxx\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, l := range [][2]string{{file, mid}, {"mid", link}} {
		if err := os.Symlink(l[0], l[1]); err != nil {
			t.Fatal(err)
		}
	}
	f := newFakeEnv(t)
	env := f.Env()
	env.FS = realFS{}
	if ts := readTokenFile(env, link); !ts.Symlink || ts.LinkTarget != file || ts.Dangling || ts.LinkLoop || ts.Problem != "" {
		t.Errorf("chain: state = %+v, want a good chain ending at %s", ts, file)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if ts := readTokenFile(env, link); !ts.Dangling || ts.LinkTarget != file {
		t.Errorf("dangling chain: state = %+v, want dangling at %s", ts, file)
	}
	if err := os.Symlink(link, file); err != nil { // file -> link -> mid -> file
		t.Fatal(err)
	}
	ts := readTokenFile(env, link)
	if !ts.LinkLoop || ts.Dangling || !strings.Contains(ts.Problem, "never reaches a file") {
		t.Errorf("cycle: state = %+v, want a loop", ts)
	}
}

// TestNewTokenIsBase64OfRandReadWithoutNewline pins newToken's shape and that
// applyToken writes exactly it plus a newline at 0600. It matters because
// setup and rotate must make tokens the same way, and serve trims the file.
func TestNewTokenIsBase64OfRandReadWithoutNewline(t *testing.T) {
	f := newFakeEnv(t)
	f.rand = 7
	got, err := newToken(f.Env())
	if err != nil {
		t.Fatal(err)
	}
	ref := newFakeEnv(t)
	ref.rand = 7
	b := make([]byte, tokenBytes)
	if err := ref.Env().Host.RandRead(b); err != nil {
		t.Fatal(err)
	}
	if want := base64.StdEncoding.EncodeToString(b); got != want || strings.Contains(got, "\n") {
		t.Errorf("newToken = %q, want %q without a newline", got, want)
	}

	g := newFakeEnv(t)
	g.rand = 7
	if err := applyToken(g.Env(), Step{Path: svcToken}); err != nil {
		t.Fatal(err)
	}
	if string(g.files[svcToken]) != got+"\n" || g.modes[svcToken] != 0o600 {
		t.Errorf("applyToken wrote mode %04o and a file that is not newToken plus a newline", g.modes[svcToken])
	}
}

// TestObserveServiceSessionsTokenNames pins what the engine reads beside the
// counts, from the same single answer: per-token counts with TokensKnown when
// the server reports them (an empty object included), and unknown, never none,
// when it does not. It matters because "unknown" must not read as "no session
// uses this token", and because both halves come from one request so they
// cannot disagree.
func TestObserveServiceSessionsTokenNames(t *testing.T) {
	for _, c := range []struct {
		name  string
		reply map[string]int
		known bool
	}{
		{"reported", map[string]int{"peer": 2}, true},
		{"reported empty", map[string]int{}, true},
		{"not reported", nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := svcManaged(t, svcToken)
			f.putFile(svcToken, "tok\n", 0o600)
			f.setRecord(servestate.Record{PID: 4242, Listen: svcListen, TokenFile: svcToken})
			f.sessionsReply = map[string]int{"omlx/a": 1}
			f.sessionTokensReply = c.reply
			s := ObserveService(context.Background(), f.Env(), ServiceObserve{}).Sessions
			if s.Outcome != SessionsCounted || s.TokensKnown != c.known || (c.known && s.Tokens["peer"] != c.reply["peer"]) {
				t.Errorf("Sessions = %+v, want counted with TokensKnown %v", s, c.known)
			}
			if f.sessionsCalls != 1 {
				t.Errorf("the server was asked %d times, want once", f.sessionsCalls)
			}
		})
	}
}

// TestObserveServiceSessionsHiddenModels pins that sessions the per-model
// counts leave out are still counted. With a local-only default token the
// server shows no cloud model, so a restart during live cloud sessions would
// otherwise say that nobody uses wt-model.
func TestObserveServiceSessionsHiddenModels(t *testing.T) {
	for _, c := range []struct {
		models, tokens map[string]int
		want           int
		clause         string
	}{
		{map[string]int{}, map[string]int{"peer": 2, "default": 1}, 3, "3 client session(s) use wt-model"},
		{map[string]int{"omlx/a": 1}, map[string]int{"peer": 2}, 2, "2 client session(s) use wt-model"},
		{map[string]int{"omlx/a": 2, "omlx/b": 2}, map[string]int{"peer": 2}, 4, "4 client session(s) use wt-model"},
		{map[string]int{}, map[string]int{}, 0, "no client session uses wt-model"},
		{map[string]int{}, nil, 0, "no client session uses wt-model"},
	} {
		f := svcManaged(t, svcToken)
		f.putFile(svcToken, "tok\n", 0o600)
		f.setRecord(servestate.Record{PID: 4242, Listen: svcListen, TokenFile: svcToken})
		f.sessionsReply, f.sessionTokensReply = c.models, c.tokens
		s := ObserveService(context.Background(), f.Env(), ServiceObserve{}).Sessions
		if got := restartClause(s); s.Total != c.want || !strings.HasPrefix(got, c.clause) {
			t.Errorf("models %v, tokens %v: Total %d, clause %q; want %d, %q", c.models, c.tokens, s.Total, got, c.want, c.clause)
		}
	}
}

// TestObserveServiceTokenDirFromPlist pins where the host token's directory
// comes from when the record cannot say: a dead record defers to the loaded
// job's --token-dir (either flag form), then the plist's, then the default
// <config home>/wt-model/tokens; a live record that names no directory means
// the server reads none, so a host file in the default directory is not used.
// It matters because a directory the server does not read would make every
// host reader send a token the server refuses (#853).
// obsTokenDir is the host-token directory ObserveService's state gives
// hostTokenDir.
func obsTokenDir(f *fakeEnv) string {
	st := ObserveService(context.Background(), f.Env(), ServiceObserve{SkipSessions: true})
	return hostTokenDir(st.Agent, st.Record.Seen && st.Record.Alive, st.Record.Record.TokenDir, st.ConfigHome)
}

func TestObserveServiceTokenDirFromPlist(t *testing.T) {
	const hostVal = "host-token-value-0123456789abcdefgh\n"
	defDir := svcHome + "/.config/wt-model/tokens"
	unmanaged := func(extra string) string {
		return "<plist><dict><key>ProgramArguments</key><array><string>/b</string><string>serve</string><string>--token-file</string><string>" + svcToken + "</string>" + extra + "</array></dict></plist>"
	}

	// Record dead; the loaded hand-written job names the directory.
	for _, args := range [][]string{
		{"/b", "serve", "--token-file", svcToken, "--token-dir", "/jobdir"},
		{"/b", "serve", "--token-file", svcToken, "--token-dir=/jobdir"},
	} {
		f := newFakeEnv(t)
		f.putFile(svcPlist, unmanaged("<string>--token-dir</string><string>/plistdir</string>"), 0o644)
		f.putFile(svcToken, "default-token-value-0123456789abcdef\n", 0o600)
		f.putFile("/jobdir/host", hostVal, 0o600)
		f.putFile("/plistdir/host", hostVal, 0o600)
		f.jobs[AgentLabel] = LaunchdJob{Loaded: true, Running: true, PID: 4242}
		f.jobArgs = map[string][]string{AgentLabel: args}
		f.setRecord(servestate.Record{PID: 99, Listen: svcListen, TokenFile: svcToken, TokenDir: "/recdir"})
		f.pidsAlive = map[int]bool{99: false}
		if got := obsTokenDir(f); got != "/jobdir" {
			t.Errorf("job args %q: tokenDir = %q, want /jobdir", args, got)
		}
	}

	// No record, plist not loaded: the plist's own --token-dir.
	f := newFakeEnv(t)
	f.putFile(svcPlist, unmanaged("<string>--token-dir</string><string>/plistdir</string>"), 0o644)
	f.putFile("/plistdir/host", hostVal, 0o600)
	if got := obsTokenDir(f); got != "/plistdir" {
		t.Errorf("plist: tokenDir = %q, want /plistdir", got)
	}

	// The plist turns named tokens off: no host token, whatever the default holds.
	f = newFakeEnv(t)
	f.putFile(svcPlist, unmanaged("<string>--token-dir</string><string></string>"), 0o644)
	f.putFile(defDir+"/host", hostVal, 0o600)
	if got := obsTokenDir(f); got != "" {
		t.Errorf("plist --token-dir \"\": tokenDir = %q, want none", got)
	}

	// Nothing names a directory: the default under the config home.
	f = newFakeEnv(t)
	f.putFile(defDir+"/host", hostVal, 0o600)
	if got := obsTokenDir(f); got != defDir {
		t.Errorf("default: tokenDir = %q, want %s", got, defDir)
	}

	// A live record naming no directory: that server reads none.
	f = svcManaged(t, svcToken)
	f.putFile(defDir+"/host", hostVal, 0o600)
	f.setRecord(servestate.Record{PID: 4242, Listen: svcListen, TokenFile: svcToken})
	if got := obsTokenDir(f); got != "" {
		t.Errorf("live record without token_dir: tokenDir = %q, want none", got)
	}
}
