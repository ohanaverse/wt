package modelsetup

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/modelping"
	"github.com/ohanaverse/local-ai-setup/wt/internal/servestate"
)

// applyServiceFake is a fake host with the token file in place and the wait
// shrunk to a few fake seconds (restored on cleanup); onKickstart and
// onBootstrap start a "new server" with pid 5000.
func applyServiceFake(t *testing.T) *fakeEnv {
	t.Helper()
	oldT, oldP := RestartTimeout, RestartPoll
	RestartTimeout, RestartPoll = 5*time.Second, 500*time.Millisecond
	t.Cleanup(func() { RestartTimeout, RestartPoll = oldT, oldP })
	f := newFakeEnv(t)
	f.putFile(plLocalTok, "TOKEN-VALUE\n", 0o600)
	f.putFile(plAgentPath, string(RenderAgentPlist(plSpec())), 0o600)
	args := []string{plBinary, "serve", "--listen", DefaultListen, "--token-file", plLocalTok}
	f.jobs[AgentLabel] = LaunchdJob{Loaded: true, Running: true, PID: 4123, Arguments: append([]string(nil), args...)}
	f.setRecord(servestate.Record{PID: 4123, Listen: DefaultListen, TokenFile: plLocalTok,
		Started: time.Date(2026, 11, 17, 11, 0, 0, 0, time.UTC)})
	newServer := func(f *fakeEnv) {
		f.setRecord(servestate.Record{PID: 5000, Listen: DefaultListen, TokenFile: plLocalTok, Started: f.now.Add(time.Second)})
	}
	f.onKickstart, f.onBootstrap = newServer, newServer
	return f
}

func kickstartPlan(t *testing.T) ServicePlan {
	t.Helper()
	st := baseServiceState()
	st.Record.Record.Started = time.Date(2026, 11, 17, 11, 0, 0, 0, time.UTC)
	return mustServicePlan(t, st, restartWant())
}

// TestApplyServiceKickstartIssuesOneKickstartAndNoBootout pins the restart's
// whole call shape: it matters because a bootout would open the unloaded
// window the kickstart path exists to avoid, and Changed must be true so the
// command exits 2, not 1, if anything later fails.
func TestApplyServiceKickstartIssuesOneKickstartAndNoBootout(t *testing.T) {
	f := applyServiceFake(t)
	res := ApplyService(context.Background(), f.Env(), kickstartPlan(t), nil)
	if res.Err != nil {
		t.Fatalf("Err = %v", res.Err)
	}
	n := 0
	for _, c := range f.calls {
		switch {
		case c == "Launchd.Kickstart "+AgentLabel+" kill=true":
			n++
		case strings.HasPrefix(c, "Launchd.Kickstart"), strings.HasPrefix(c, "Launchd.Bootout"), strings.HasPrefix(c, "Launchd.Bootstrap"):
			t.Errorf("unexpected launchd call %q", c)
		}
	}
	if n != 1 {
		t.Errorf("kickstart -k calls = %d, want 1 (calls %q)", n, f.calls)
	}
	if !res.Changed || res.PID != 5000 || res.Listen != DefaultListen || res.Started.IsZero() {
		t.Errorf("result = %+v, want changed with pid 5000", res)
	}
	if len(res.Done) != 2 {
		t.Errorf("Done = %v, want kickstart and wait", res.Done)
	}
}

// TestApplyServiceBootstrapPathStartsTheJob covers a restart of an agent that
// is not loaded: it is one bootstrap of the plist and a wait, never a kickstart.
func TestApplyServiceBootstrapPathStartsTheJob(t *testing.T) {
	f := applyServiceFake(t)
	st := baseServiceState()
	st.Agent.Job = LaunchdJob{}
	p := mustServicePlan(t, st, restartWant())
	delete(f.jobs, AgentLabel)
	res := ApplyService(context.Background(), f.Env(), p, nil)
	if res.Err != nil {
		t.Fatalf("Err = %v", res.Err)
	}
	if !f.called("Launchd.Bootstrap "+plAgentPath) || f.called("Launchd.Kickstart") || f.called("Launchd.Bootout") {
		t.Errorf("calls = %q, want one bootstrap of the plist only", f.calls)
	}
	if !res.Changed || res.PID != 5000 {
		t.Errorf("result = %+v", res)
	}
}

// TestApplyServiceRestartRefreshesTheWaitBaselineUnderLock pins a server that
// another restart already moved to pid 5000 after this plan was confirmed. The
// apply must wait for a record newer than the locked observation, not accept
// pid 5000 merely because it is newer than the stale plan's pid 4123; here the
// fake kickstart writes no newer record, so the apply must not report success.
func TestApplyServiceRestartRefreshesTheWaitBaselineUnderLock(t *testing.T) {
	f := applyServiceFake(t)
	p := kickstartPlan(t)
	f.onKickstart = nil
	f.onCall = func(call string) {
		if call != "FS.Lock begin "+p.LockPath {
			return
		}
		f.onCall = nil
		f.setRecord(servestate.Record{PID: 5000, Listen: DefaultListen, TokenFile: plLocalTok, Started: f.now})
	}
	res := ApplyService(context.Background(), f.Env(), p, nil)
	if res.Err == nil || res.PID != 0 {
		t.Errorf("result Err = %v, PID = %d; the apply accepted another restart's server as its own", res.Err, res.PID)
	}
	if !res.Changed {
		t.Error("Changed = false after the kickstart was issued")
	}
}

// TestApplyServiceWaitNamesOldProcessStillShuttingDown covers a kickstart that
// returned while the old process lingered: the user is told nothing was lost
// and what to run, and the apply still counts as a change issued.
func TestApplyServiceWaitNamesOldProcessStillShuttingDown(t *testing.T) {
	f := applyServiceFake(t)
	f.onKickstart = nil // the record never changes
	f.setRecord(servestate.Record{PID: 4123, Listen: DefaultListen, TokenFile: plLocalTok})
	res := ApplyService(context.Background(), f.Env(), kickstartPlan(t), nil)
	if res.Err == nil || !strings.Contains(res.Err.Error(), "still shutting down") || !strings.Contains(res.Err.Error(), "nothing was lost") || !strings.Contains(res.Err.Error(), "wt-model token status") {
		t.Fatalf("Err = %v, want the still-shutting-down text", res.Err)
	}
	if !res.Changed || res.Recovery == "" {
		t.Errorf("Changed = %v Recovery = %q, want changed and a recovery", res.Changed, res.Recovery)
	}
}

// TestApplyServiceWaitNamesANewProcessThatExitedAtOnce covers a new server
// that dies on start: the failure quotes the last err.log line with control
// characters removed, so the user sees why without opening the log.
func TestApplyServiceWaitNamesANewProcessThatExitedAtOnce(t *testing.T) {
	f := applyServiceFake(t)
	f.pidsAlive = map[int]bool{5000: false}
	f.putFile(filepath.Join(f.home, ".wt-model.err.log"), "first\npanic: bad flag \x1b[31m\n\n", 0o644)
	res := ApplyService(context.Background(), f.Env(), kickstartPlan(t), nil)
	if res.Err == nil || !strings.Contains(res.Err.Error(), "exited at once") || !strings.Contains(res.Err.Error(), "panic: bad flag") {
		t.Fatalf("Err = %v, want exited at once with the log line", res.Err)
	}
	if strings.ContainsRune(res.Err.Error(), 0x1b) || strings.Contains(res.Err.Error(), "first") {
		t.Errorf("Err = %q holds a control character or an earlier log line", res.Err)
	}
	// A missing log adds nothing.
	f2 := applyServiceFake(t)
	f2.pidsAlive = map[int]bool{5000: false}
	res = ApplyService(context.Background(), f2.Env(), kickstartPlan(t), nil)
	if res.Err == nil || !strings.HasSuffix(res.Err.Error(), "exited at once") {
		t.Errorf("Err = %v, want a bare exited at once", res.Err)
	}
}

// TestApplyServiceWaitClassifiesUnauthorizedTLSAndDown pins the three
// different failure texts of a new server that is alive but does not answer:
// each has a different fix, so the texts must differ.
func TestApplyServiceWaitClassifiesUnauthorizedTLSAndDown(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"unauthorized", &modelping.UnauthorizedError{Addr: DefaultListen}, "refuses the token"},
		{"tls", &modelping.TLSTrustError{Addr: DefaultListen, Hint: "hint", Err: x509.UnknownAuthorityError{}}, "certificate is not trusted"},
		{"down", errors.New("dial tcp 127.0.0.1:8787: connect: connection refused"), "has not answered"},
	}
	seen := map[string]string{}
	for _, c := range cases {
		f := applyServiceFake(t)
		f.pingErr = c.err
		res := ApplyService(context.Background(), f.Env(), kickstartPlan(t), nil)
		if res.Err == nil || !strings.Contains(res.Err.Error(), c.want) {
			t.Errorf("%s: Err = %v, want %q", c.name, res.Err, c.want)
			continue
		}
		if !res.Changed || res.Recovery == "" {
			t.Errorf("%s: Changed = %v Recovery = %q", c.name, res.Changed, res.Recovery)
		}
		for other, text := range seen {
			if text == res.Err.Error() {
				t.Errorf("%s and %s fail with the same text %q", c.name, other, text)
			}
		}
		seen[c.name] = res.Err.Error()
	}
	if !strings.Contains(seen["unauthorized"], plLocalTok) {
		t.Errorf("unauthorized text %q does not name the token file", seen["unauthorized"])
	}
}

// TestApplyServicePingUsesTheFilesCurrentToken is the apply half of the
// token-never-printed invariant: the ping seam receives the file's current
// content, and nothing else the apply produced holds it, on success or failure.
func TestApplyServicePingUsesTheFilesCurrentToken(t *testing.T) {
	for _, pingErr := range []error{nil, &modelping.UnauthorizedError{Addr: DefaultListen}} {
		f := applyServiceFake(t)
		f.putFile(plLocalTok, svcSentinel+"\n", 0o600)
		f.pingErr = pingErr
		var lines []string
		res := ApplyService(context.Background(), f.Env(), kickstartPlan(t), func(s string) { lines = append(lines, s) })
		if len(f.pingTokens) == 0 || f.pingTokens[0] != svcSentinel {
			t.Fatalf("ping tokens = %d, want the sentinel first", len(f.pingTokens))
		}
		out := fmt.Sprintf("%+v|%v|%v|%q|%q|%q|%q", res, res.Err, res.Notes, res.Warnings, res.Recovery, lines, f.calls)
		if strings.Contains(out, svcSentinel) {
			t.Errorf("pingErr=%v: the sentinel token appears in the apply's output", pingErr)
		}
	}
}

// TestApplyServiceNeverReadsSessions pins that the client sessions are read
// once, in ObserveService: an apply that asked again could fail on a server it
// is in the middle of restarting.
func TestApplyServiceNeverReadsSessions(t *testing.T) {
	f := applyServiceFake(t)
	res := ApplyService(context.Background(), f.Env(), kickstartPlan(t), nil)
	if res.Err != nil {
		t.Fatalf("Err = %v", res.Err)
	}
	if f.sessionsCalls != 0 {
		t.Errorf("sessions calls = %d, want 0", f.sessionsCalls)
	}
}

// TestApplyServiceRedactsATokenAFailureQuotes pins that a ping error which
// quotes the token it was given (a seam's or a proxy's wording is not ours to
// vouch for) reaches the result without it: the invariant is that no message
// holds the token, whatever the cause says.
func TestApplyServiceRedactsATokenAFailureQuotes(t *testing.T) {
	f := applyServiceFake(t)
	f.putFile(plLocalTok, svcSentinel+"\n", 0o600)
	f.pingErr = fmt.Errorf("bad gateway for Bearer %s", svcSentinel)
	res := ApplyService(context.Background(), f.Env(), kickstartPlan(t), nil)
	if res.Err == nil || !strings.Contains(res.Err.Error(), "has not answered") {
		t.Fatalf("Err = %v, want the has-not-answered text", res.Err)
	}
	if out := fmt.Sprintf("%+v|%v|%q", res, res.Err, res.Recovery); strings.Contains(out, svcSentinel) {
		t.Errorf("the quoted token reached the result: %s", out)
	}
}

// TestApplyServiceFallsBackToPlainHTTPWhenTheRecordGivesNoEndpoint pins the
// brief's fallback: a record whose certificate cannot be read gives no
// endpoint, so the wait pings the plan's listen address over plain http
// instead of failing on the record.
func TestApplyServiceFallsBackToPlainHTTPWhenTheRecordGivesNoEndpoint(t *testing.T) {
	f := applyServiceFake(t)
	f.onKickstart = func(f *fakeEnv) {
		f.setRecord(servestate.Record{PID: 5000, Listen: DefaultListen, TokenFile: plLocalTok, Started: f.now.Add(time.Second), TLSCert: "/no/such/cert.pem"})
	}
	res := ApplyService(context.Background(), f.Env(), kickstartPlan(t), nil)
	if res.Err != nil {
		t.Fatalf("Err = %v", res.Err)
	}
	if !f.called("Net.Ping http://" + servestate.DialAddr(DefaultListen)) {
		t.Errorf("calls = %q, want a plain-http ping of the plan's listen address", f.calls)
	}
}

// reloadPlan is a reload restart plan (bootout, bootstrap, wait) over the
// healthy base state.
func reloadPlan(t *testing.T) ServicePlan {
	t.Helper()
	st := baseServiceState()
	st.Record.Record.Started = time.Date(2026, 11, 17, 11, 0, 0, 0, time.UTC)
	p := mustServicePlan(t, st, ServiceWant{Op: OpRestart, Reload: true})
	if p.Restart != RestartReload {
		t.Fatalf("plan restart = %q, want reload", p.Restart)
	}
	return p
}

// indexOfCall is the position of the first recorded call with the prefix at or
// after from, or -1.
func indexOfCall(calls []string, prefix string, from int) int {
	for i := from; i < len(calls); i++ {
		if strings.HasPrefix(calls[i], prefix) {
			return i
		}
	}
	return -1
}

// shrinkBootstrapWindow shrinks the reload's retry tunables to a few fake
// seconds and restores them on cleanup.
func shrinkBootstrapWindow(t *testing.T) {
	t.Helper()
	oldW, oldE := BootstrapRetryWindow, BootstrapRetryEvery
	BootstrapRetryWindow, BootstrapRetryEvery = 3*time.Second, time.Second
	t.Cleanup(func() { BootstrapRetryWindow, BootstrapRetryEvery = oldW, oldE })
}

// TestApplyServiceReloadFinishesWhenContextCancelled pins that a cancel (a
// Ctrl-C) after the bootout was issued cannot cut the reload short: the poll
// for the label to go, the bootstrap and the wait all finish, so the server is
// never stranded unloaded. A cancel before anything changed refuses and
// changes nothing. It matters because the reload may stop the session that
// issued it.
func TestApplyServiceReloadFinishesWhenContextCancelled(t *testing.T) {
	f := applyServiceFake(t)
	f.loadedAfterBootout = 2
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.onCall = func(call string) {
		if call == "Launchd.Bootout "+AgentLabel {
			cancel()
		}
	}
	res := ApplyService(ctx, f.Env(), reloadPlan(t), nil)
	if res.Err != nil {
		t.Fatalf("Err = %v", res.Err)
	}
	out := indexOfCall(f.calls, "Launchd.Bootout", 0)
	sleep := indexOfCall(f.calls, "Host.Sleep", out)
	boot := indexOfCall(f.calls, "Launchd.Bootstrap", out)
	if out < 0 || sleep < 0 || boot < 0 || !(out < sleep && sleep < boot) {
		t.Errorf("calls = %q, want bootout, then a poll sleep, then bootstrap", f.calls)
	}
	if !res.Changed || res.PID != 5000 {
		t.Errorf("result = %+v, want changed with the new server", res)
	}

	// Cancelled before ApplyService: nothing changes.
	f = applyServiceFake(t)
	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	res = ApplyService(ctx, f.Env(), reloadPlan(t), nil)
	if !errors.Is(res.Err, context.Canceled) {
		t.Errorf("Err = %v, want the context error", res.Err)
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "Launchd.Bootout") || strings.HasPrefix(c, "Launchd.Bootstrap") || strings.HasPrefix(c, "Launchd.Kickstart") {
			t.Errorf("a cancelled apply issued %q", c)
		}
	}
	if res.Changed || f.shieldCalls != f.releaseCalls {
		t.Errorf("Changed = %v shield %d release %d, want unchanged and balanced", res.Changed, f.shieldCalls, f.releaseCalls)
	}
}

// TestApplyServiceReloadFinishesWhenShieldedStdoutClosed pins that a progress
// sink whose writes fail (a closed stdout) changes nothing: the bootstrap
// still happens, the shield is taken and lifted once each, and the lift comes
// after the bootstrap. A nil Env.Shield works too (the no-op shield).
func TestApplyServiceReloadFinishesWhenShieldedStdoutClosed(t *testing.T) {
	f := applyServiceFake(t)
	pr, pw := io.Pipe()
	pr.Close()
	res := ApplyService(context.Background(), f.Env(), reloadPlan(t), func(s string) { _, _ = pw.Write([]byte(s + "\n")) })
	if res.Err != nil {
		t.Fatalf("Err = %v", res.Err)
	}
	if f.shieldCalls != 1 || f.releaseCalls != 1 {
		t.Errorf("shield %d release %d, want 1 and 1", f.shieldCalls, f.releaseCalls)
	}
	boot := indexOfCall(f.calls, "Launchd.Bootstrap", 0)
	rel := indexOfCall(f.calls, "Shield.release", 0)
	if boot < 0 || rel < boot {
		t.Errorf("calls = %q, want the shield lifted after the bootstrap", f.calls)
	}

	f = applyServiceFake(t)
	env := f.Env()
	env.Shield = nil
	if res := ApplyService(context.Background(), env, reloadPlan(t), nil); res.Err != nil {
		t.Errorf("nil Shield: Err = %v", res.Err)
	}
}

// TestApplyServiceReloadRetriesBootstrapThenWritesRestartLast pins the
// bootstrap retry window and its failure ending: launchd can list the label a
// moment after the bootout, so a refused bootstrap is retried; when the window
// ends the by-hand recovery is printed before the shield drops and written to
// restart-last.txt (0600, no token); a bootout that fails changes nothing.
func TestApplyServiceReloadRetriesBootstrapThenWritesRestartLast(t *testing.T) {
	t.Run("retries then succeeds", func(t *testing.T) {
		shrinkBootstrapWindow(t)
		f := applyServiceFake(t)
		f.bootstrapFailFirst = 3
		res := ApplyService(context.Background(), f.Env(), reloadPlan(t), nil)
		if res.Err != nil {
			t.Fatalf("Err = %v", res.Err)
		}
		if f.bootstrapCalls != 4 {
			t.Errorf("bootstrap calls = %d, want 4", f.bootstrapCalls)
		}
	})
	t.Run("window ends", func(t *testing.T) {
		shrinkBootstrapWindow(t)
		f := applyServiceFake(t)
		f.putFile(plLocalTok, svcSentinel+"\n", 0o600)
		f.bootstrapErr = errors.New("launchctl bootstrap: Input/output error")
		res := ApplyService(context.Background(), f.Env(), reloadPlan(t), func(s string) { f.rec("progress %s", s) })
		if res.Err == nil || !res.Changed || !strings.Contains(res.Recovery, "launchctl bootstrap") {
			t.Fatalf("result = %+v, want an error, changed and a bootstrap recovery", res)
		}
		last := RestartLastPath(plConfigHome)
		if f.modes[last] != 0o600 {
			t.Errorf("%s mode = %04o, want 0600", last, f.modes[last])
		}
		body := string(f.files[last])
		if !strings.Contains(body, "launchctl bootstrap") || strings.Contains(body, svcSentinel) || strings.Contains(body, "Authorization") {
			t.Errorf("restart-last = %q, want the recovery and no token or header", body)
		}
		line := -1
		for i, c := range f.calls {
			if strings.HasPrefix(c, "progress ") && strings.Contains(c, "launchctl bootstrap") {
				line = i
			}
		}
		rel := indexOfCall(f.calls, "Shield.release", 0)
		if line < 0 || rel < line {
			t.Errorf("calls = %q, want the recovery line before the shield release", f.calls)
		}
		if f.releaseCalls != 1 {
			t.Errorf("release calls = %d, want 1", f.releaseCalls)
		}
	})
	t.Run("bootout fails", func(t *testing.T) {
		f := applyServiceFake(t)
		f.jobs[AgentLabel] = LaunchdJob{Loaded: true, Running: true, PID: 4123}
		f.bootoutErr = errors.New("Boot-out failed: 5: Input/output error")
		res := ApplyService(context.Background(), f.Env(), reloadPlan(t), nil)
		if res.Err == nil || res.Changed {
			t.Fatalf("result = %+v, want an error and Changed false", res)
		}
		if f.called("Launchd.Bootstrap") {
			t.Errorf("calls = %q, want no bootstrap after a failed bootout", f.calls)
		}
		if !strings.Contains(res.Recovery, "launchctl print") || len(f.files[RestartLastPath(plConfigHome)]) == 0 {
			t.Errorf("Recovery = %q, restart-last written = %t", res.Recovery, len(f.files[RestartLastPath(plConfigHome)]) > 0)
		}
		if f.shieldCalls != 1 || f.releaseCalls != 1 {
			t.Errorf("shield %d release %d, want 1 and 1", f.shieldCalls, f.releaseCalls)
		}
	})
}

// TestApplyServiceReloadWritesRestartLastOnSuccessToo pins that the outcome
// file is not only for failures: the user can read where the last reload ended.
func TestApplyServiceReloadWritesRestartLastOnSuccessToo(t *testing.T) {
	f := applyServiceFake(t)
	res := ApplyService(context.Background(), f.Env(), reloadPlan(t), nil)
	if res.Err != nil {
		t.Fatalf("Err = %v", res.Err)
	}
	last := RestartLastPath(plConfigHome)
	body, ok := f.files[last]
	if !ok || f.modes[last] != 0o600 || !strings.Contains(string(body), "state:") {
		t.Errorf("restart-last = %q mode %04o present %t, want a 0600 state file", body, f.modes[last], ok)
	}
}

// slowShutdownFake is a reload fake whose agent job runs pid 4123 before the
// bootout and, once the bootout was issued, stays listed with that pid for
// polls Print calls (serve's graceful shutdown) before launchd drops it.
func slowShutdownFake(t *testing.T, polls int) *fakeEnv {
	t.Helper()
	f := applyServiceFake(t)
	f.jobs[AgentLabel] = LaunchdJob{Loaded: true, Running: true, PID: 4123}
	f.loadedAfterBootout, f.lingerPID = polls, 4123
	return f
}

// TestApplyServiceReloadWaitsOutASlowShutdown pins that an accepted bootout
// whose old server takes longer than BootoutTimeout to exit still ends in a
// bootstrap: it matters because serve's graceful shutdown (10 s of HTTP grace
// plus up to 30 s for jobs) outlasts the Setup path's 10 s poll, and giving up
// there left the server unloaded for good while the command said it was not
// stopped (F1, F8, F13).
func TestApplyServiceReloadWaitsOutASlowShutdown(t *testing.T) {
	f := slowShutdownFake(t, 100) // 100 polls of 250ms: 25 s, past BootoutTimeout
	start := f.now
	res := ApplyService(context.Background(), f.Env(), reloadPlan(t), nil)
	if res.Err != nil {
		t.Fatalf("Err = %v", res.Err)
	}
	if f.now.Sub(start) <= BootoutTimeout {
		t.Fatalf("the fake shutdown took %s; it must outlast BootoutTimeout for this test to mean anything", f.now.Sub(start))
	}
	if !f.called("Launchd.Bootstrap "+plAgentPath) || !res.Changed || res.PID != 5000 {
		t.Errorf("result = %+v calls %q, want a bootstrap, changed, the new server", res, f.calls)
	}
}

// TestApplyServiceReloadBootoutInProgressIsIssued pins that a bootout launchd
// answers with an error while it still lists the job (EINPROGRESS for a job
// that exits slowly, or a launchctl a signal killed after launchd took the
// request) is treated as issued: the poll goes on and the bootstrap follows,
// instead of reporting "not stopped" while launchd unloads the job (F1, F2).
func TestApplyServiceReloadBootoutInProgressIsIssued(t *testing.T) {
	for _, berr := range []error{
		errors.New("launchctl bootout: exit status 36: Boot-out failed: 36: Operation now in progress"),
		errors.New("launchctl bootout: signal: interrupt: "),
	} {
		f := applyServiceFake(t)
		f.jobs[AgentLabel] = LaunchdJob{Loaded: true, Running: true, PID: 4123}
		f.bootoutErr = berr
		f.onCall = func(call string) {
			if call == "Launchd.Bootout "+AgentLabel {
				delete(f.jobs, AgentLabel)
				f.lingering[AgentLabel], f.lingerPID = 60, 4123 // 15 s
			}
		}
		res := ApplyService(context.Background(), f.Env(), reloadPlan(t), nil)
		if res.Err != nil {
			t.Fatalf("%v: Err = %v", berr, res.Err)
		}
		if !f.called("Launchd.Bootstrap") || !res.Changed {
			t.Errorf("%v: result = %+v, want a bootstrap and changed", berr, res)
		}
	}
}

// TestApplyServiceReloadSamePidAfterTheWindowIsNotStopped pins the only
// "not stopped" ending of an issued bootout: the same old pid still listed
// once ReloadBootoutTimeout has passed. An accepted bootout then exits 2
// (Changed, a later step failed); an ambiguous one whose job never moved
// exits 1 (nothing changed). Neither bootstraps over a running job.
func TestApplyServiceReloadSamePidAfterTheWindowIsNotStopped(t *testing.T) {
	f := slowShutdownFake(t, 1_000_000)
	res := ApplyService(context.Background(), f.Env(), reloadPlan(t), nil)
	if res.Err == nil || !errors.Is(res.Err, errStillListed) || !res.Changed {
		t.Fatalf("accepted: result = %+v, want a still-listed error and changed", res)
	}
	if f.called("Launchd.Bootstrap") {
		t.Errorf("accepted: bootstrapped over a running job: %q", f.calls)
	}
	if res.Failed == nil || res.Failed.Kind != StepBootout || !strings.Contains(res.Recovery, "launchctl print") {
		t.Errorf("accepted: Failed = %+v Recovery = %q", res.Failed, res.Recovery)
	}

	f = applyServiceFake(t)
	f.jobs[AgentLabel] = LaunchdJob{Loaded: true, Running: true, PID: 4123}
	f.bootoutErr = errors.New("launchctl bootout: exit status 36: Boot-out failed: 36: Operation now in progress")
	res = ApplyService(context.Background(), f.Env(), reloadPlan(t), nil)
	if res.Err == nil || res.Changed || f.called("Launchd.Bootstrap") {
		t.Errorf("ambiguous, never moved: result = %+v calls %q, want an error, unchanged, no bootstrap", res, f.calls)
	}
}

// TestApplyServiceReloadBootstrapErrorWhileLoadedWaits pins that a bootstrap
// whose launchctl failed although launchd loaded the job (a launchctl killed
// after launchd took the request) is not reported as "the server is
// unloaded": the wait decides, so a running server is never misreported.
func TestApplyServiceReloadBootstrapErrorWhileLoadedWaits(t *testing.T) {
	shrinkBootstrapWindow(t)
	f := applyServiceFake(t)
	f.bootstrapErr = errors.New("launchctl bootstrap: signal: interrupt: ")
	f.onCall = func(call string) {
		if strings.HasPrefix(call, "Launchd.Bootstrap") && f.jobs[AgentLabel].PID == 0 {
			f.jobs[AgentLabel] = LaunchdJob{Loaded: true, Running: true, PID: 5000}
			f.setRecord(servestate.Record{PID: 5000, Listen: DefaultListen, TokenFile: plLocalTok, Started: f.now.Add(time.Second)})
		}
	}
	res := ApplyService(context.Background(), f.Env(), reloadPlan(t), nil)
	if res.Err != nil || res.PID != 5000 {
		t.Fatalf("result = %+v, want the new server", res)
	}
	if !strings.Contains(strings.Join(res.Warnings, "\n"), "launchd lists the job") {
		t.Errorf("Warnings = %q, want one saying the bootstrap errored but the job is loaded", res.Warnings)
	}
}

// TestApplyServiceReloadWaitSurvivesACancelInTheShieldedWindow pins that a
// Ctrl-C the shield swallowed during the bootout-to-bootstrap window does
// not abandon the wait once the bootstrap was accepted: it matters because
// main's signal context is cancelled by that same Ctrl-C, and a wait that
// returned at once would report a failed restart of a server that is
// starting.
func TestApplyServiceReloadWaitSurvivesACancelInTheShieldedWindow(t *testing.T) {
	f := applyServiceFake(t)
	f.onBootstrap = nil
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.onCall = func(call string) {
		switch {
		case call == "Launchd.Bootout "+AgentLabel:
			cancel()
		case call == "Host.Sleep "+RestartPoll.String() && f.called("Launchd.Bootstrap") && f.record.PID == 4123:
			f.setRecord(servestate.Record{PID: 5000, Listen: DefaultListen, TokenFile: plLocalTok, Started: f.now.Add(time.Second)})
		}
	}
	res := ApplyService(ctx, f.Env(), reloadPlan(t), nil)
	if res.Err != nil || res.PID != 5000 {
		t.Fatalf("result = %+v, want the wait to see the new server", res)
	}
}

// TestApplyServiceTimeoutQuotesTheErrLogWhenNoRecordAppears pins the
// diagnosis of a new serve that fails before it listens (a bad [gateway]
// pair, a held port): it never writes a runtime record, so the timeout text
// quotes the err.log's last line when the log changed during the restart, and
// names only commands this build has. An older log is not quoted, and a token
// in the log is redacted (F9).
func TestApplyServiceTimeoutQuotesTheErrLogWhenNoRecordAppears(t *testing.T) {
	errLog := filepath.Join("/Users/user_name", ".wt-model.err.log")
	f := applyServiceFake(t)
	f.putFile(plLocalTok, svcSentinel+"\n", 0o600)
	f.onKickstart = func(f *fakeEnv) {
		f.clearRecord()
		f.putFile(errLog, "old\nwt-model: [gateway] tls_key /k is accessible by group or other "+svcSentinel+"\n", 0o644)
	}
	res := ApplyService(context.Background(), f.Env(), kickstartPlan(t), nil)
	if res.Err == nil || !res.Changed {
		t.Fatalf("result = %+v, want a timeout after a change", res)
	}
	msg := res.Err.Error()
	for _, w := range []string{"no new wt-model started", "last line of ~/.wt-model.err.log: wt-model: [gateway] tls_key /k is accessible", "launchctl print gui/501/" + AgentLabel} {
		if !strings.Contains(msg, w) {
			t.Errorf("Err = %q, want %q", msg, w)
		}
	}
	if strings.Contains(msg, svcSentinel) {
		t.Errorf("Err = %q holds the token", msg)
	}
	if !strings.Contains(msg, "wt-model token status") {
		t.Errorf("Err = %q, want it to point at wt-model token status", msg)
	}

	f = applyServiceFake(t)
	f.onKickstart = nil
	f.putFile(errLog, "from yesterday\n", 0o644)
	f.modTimes[errLog] = f.now.Add(-24 * time.Hour)
	res = ApplyService(context.Background(), f.Env(), kickstartPlan(t), nil)
	if res.Err == nil || strings.Contains(res.Err.Error(), "from yesterday") {
		t.Errorf("Err = %v, want no quote of a log older than the restart", res.Err)
	}
}
