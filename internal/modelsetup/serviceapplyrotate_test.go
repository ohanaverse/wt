package modelsetup

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/servestate"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tokenfile"
)

// rotateOldToken is a rotate fixture's pre-run token: a sentinel no output of
// the rotate may hold.
const rotateOldToken = "SENTINEL-OLD-abcdefghijklmnopqrstuvwxyz012345"

// rotateExpectedToken is the token newToken makes from a fake whose rand
// starts at start: the test's way to name the new token without the code
// under test handing it out.
func rotateExpectedToken(start byte) string {
	b := make([]byte, tokenBytes)
	for i := range b {
		b[i] = start + byte(i)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// rotateFixture is a managed, loaded agent with a live record (pid 4242),
// the old token in its token file, one client session and a restart that
// starts pid 5000; rand starts at 1.
func rotateFixture(t *testing.T) *fakeEnv {
	t.Helper()
	oldT, oldP := RestartTimeout, RestartPoll
	RestartTimeout, RestartPoll = 5*time.Second, 500*time.Millisecond
	t.Cleanup(func() { RestartTimeout, RestartPoll = oldT, oldP })
	f := svcManaged(t, svcToken)
	f.putFile(svcToken, rotateOldToken+"\n", 0o600)
	f.setRecord(servestate.Record{PID: 4242, Listen: svcListen, TokenFile: svcToken, Started: f.now})
	f.sessionsReply = map[string]int{"omlx/a": 1}
	f.rand = 1
	newServer := func(f *fakeEnv) {
		f.setRecord(servestate.Record{PID: 5000, Listen: svcListen, TokenFile: svcToken, Started: f.now.Add(time.Second)})
	}
	f.onKickstart, f.onBootstrap = newServer, newServer
	return f
}

// rotatePlan observes and plans a rotate on f, failing the test on a refusal.
func rotatePlan(t *testing.T, f *fakeEnv, want ServiceWant) ServicePlan {
	t.Helper()
	st := ObserveService(context.Background(), f.Env(), ServiceObserve{})
	return mustServicePlan(t, st, want)
}

// callIndex is the index of the first call starting with prefix, or -1.
func callIndex(f *fakeEnv, prefix string) int {
	for i, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			return i
		}
	}
	return -1
}

// TestApplyServiceRotateWritesThenRestartsThenVerifies pins the order of a
// rotate: write the file, restart, then ping with the file's new content, all
// inside the setup lock. It matters because a restart before the write would
// bring the server back on the old token, and a ping with the old one would
// report a rotation that did not take.
func TestApplyServiceRotateWritesThenRestartsThenVerifies(t *testing.T) {
	f := rotateFixture(t)
	p := rotatePlan(t, f, rotateWant())
	f.calls = nil
	res := ApplyService(context.Background(), f.Env(), p, nil)
	if res.Err != nil {
		t.Fatalf("Err = %v", res.Err)
	}
	order := []string{"FS.Lock begin", "FS.WriteAtomic " + svcToken + " 0600", "Launchd.Kickstart", "Net.Ping", "FS.Lock end"}
	prev := -1
	for _, want := range order {
		i := callIndex(f, want)
		if i < 0 || i <= prev {
			t.Fatalf("call %q at %d (after %d), want in order; calls %q", want, i, prev, f.calls)
		}
		prev = i
	}
	tok := rotateExpectedToken(1)
	if !res.Changed || res.NewFingerprint != tokenfile.Fingerprint(tok) {
		t.Errorf("Changed = %v, NewFingerprint = %q, want changed and the new token's fingerprint", res.Changed, res.NewFingerprint)
	}
	if string(f.files[svcToken]) != tok+"\n" || f.modes[svcToken] != 0o600 {
		t.Errorf("the token file does not hold the new token with mode 0600")
	}
	if len(f.pingTokens) == 0 {
		t.Fatal("no ping")
	}
	for _, pt := range f.pingTokens {
		if pt != tok {
			t.Errorf("a ping used a token other than the file's new content")
		}
	}
	if res.PID != 5000 || len(res.Done) != 3 {
		t.Errorf("PID = %d, Done = %v, want pid 5000 and write, kickstart, wait", res.PID, res.Done)
	}
}

// TestApplyServiceRotateBootstrapsAnUnloadedAgent pins that a rotate on an
// agent launchd does not list writes the token and then bootstraps and waits:
// it matters because the restart engine's other shapes (bootstrap, reload)
// must see the plan without the token step and still verify with the new one.
func TestApplyServiceRotateBootstrapsAnUnloadedAgent(t *testing.T) {
	f := rotateFixture(t)
	f.jobs[AgentLabel] = LaunchdJob{}
	p := rotatePlan(t, f, rotateWant())
	f.calls = nil
	res := ApplyService(context.Background(), f.Env(), p, nil)
	if res.Err != nil || !res.Changed || res.PID != 5000 {
		t.Fatalf("Err = %v, Changed = %v, PID = %d", res.Err, res.Changed, res.PID)
	}
	w, b := callIndex(f, "FS.WriteAtomic "+svcToken), callIndex(f, "Launchd.Bootstrap")
	if w < 0 || b < 0 || w >= b {
		t.Errorf("write at %d, bootstrap at %d, want the write first", w, b)
	}
}

// TestApplyServiceRotateReadsSessionsFirst pins that the sessions are read in
// the observation, before the write: it matters because the server's 401
// after the write would make the read read as "refused" and hide the real
// count from the question.
func TestApplyServiceRotateReadsSessionsFirst(t *testing.T) {
	f := rotateFixture(t)
	p := rotatePlan(t, f, rotateWant())
	res := ApplyService(context.Background(), f.Env(), p, nil)
	if res.Err != nil {
		t.Fatalf("Err = %v", res.Err)
	}
	s, w := callIndex(f, "Sessions"), callIndex(f, "FS.WriteAtomic "+svcToken)
	if s < 0 || w < 0 || s >= w {
		t.Errorf("Sessions at %d, write at %d, want the sessions read first", s, w)
	}
	if f.sessionsCalls != 1 {
		t.Errorf("sessions calls = %d, want 1 (the apply reads none)", f.sessionsCalls)
	}
}

// TestApplyServiceRotateRefusalLeavesOldFileByteForByte pins that every
// refusal comes from the read-only observe and plan, with the old file
// untouched and no write or launchd call made. It matters because "refuses
// before it writes" is the rotate's promise: a half-done rotation locks the
// user out of a running server.
func TestApplyServiceRotateRefusalLeavesOldFileByteForByte(t *testing.T) {
	cases := []struct {
		name  string
		setup func(f *fakeEnv)
	}{
		{"symlink", func(f *fakeEnv) {
			delete(f.files, svcToken)
			f.files["/dotfiles/server.token"] = []byte(rotateOldToken + "\n")
			f.modes["/dotfiles/server.token"] = 0o600
			f.links = map[string]string{svcToken: "/dotfiles/server.token"}
		}},
		{"dangling link", func(f *fakeEnv) {
			delete(f.files, svcToken)
			f.links = map[string]string{svcToken: "/gone/server.token"}
			f.dangling = map[string]bool{svcToken: true}
		}},
		{"directory", func(f *fakeEnv) {
			delete(f.files, svcToken)
			f.dirs = map[string]bool{svcToken: true}
		}},
		{"not owned", func(f *fakeEnv) { f.owners = map[string]int{svcToken: f.uid + 1} }},
		{"no agent", func(f *fakeEnv) { delete(f.files, svcPlist); f.jobs = map[string]LaunchdJob{} }},
		{"record disagrees with the plist", func(f *fakeEnv) {
			f.setRecord(servestate.Record{PID: 7777, Listen: svcListen, TokenFile: "/r/record.token", Started: f.now})
		}},
		{"unreadable file", func(f *fakeEnv) { f.readErr = map[string]error{svcToken: errors.New("permission denied")} }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := rotateFixture(t)
			c.setup(f)
			before := map[string]string{}
			for p, d := range f.files {
				before[p] = string(d)
			}
			f.calls = nil
			st := ObserveService(context.Background(), f.Env(), ServiceObserve{})
			p, err := BuildServicePlan(st, rotateWant())
			var re *RefusalError
			if !errors.As(err, &re) || len(p.Steps) != 0 {
				t.Fatalf("err = %v, steps = %d, want a refusal with no steps", err, len(p.Steps))
			}
			for path, was := range before {
				if string(f.files[path]) != was {
					t.Errorf("%s changed", path)
				}
			}
			for _, prefix := range []string{"FS.WriteAtomic", "FS.Chmod", "FS.Remove", "FS.WriteNew", "FS.Backup", "Launchd.Bootstrap", "Launchd.Bootout", "Launchd.Kickstart"} {
				if f.called(prefix) {
					t.Errorf("a refused rotate made a %s call (calls %q)", prefix, f.calls)
				}
			}
		})
	}
}

// TestApplyServiceRotateWriteFailureIsNotChanged pins that a failed write is
// not a confirmed change: Changed stays false (exit 1, not 2), nothing restarts and the
// old bytes stay. It matters because exit 2 tells a script a restart may have
// been issued, and none was. The recovery must not claim the file is
// certainly untouched, though: WriteFileDurable renames before it fsyncs the
// directory, so a late failure can already have replaced it.
func TestApplyServiceRotateWriteFailureIsNotChanged(t *testing.T) {
	f := rotateFixture(t)
	p := rotatePlan(t, f, rotateWant())
	f.writeErr[svcToken] = errors.New("disk full")
	f.calls = nil
	res := ApplyService(context.Background(), f.Env(), p, nil)
	if res.Changed || !res.Uncertain || res.Failed == nil || res.Failed.Kind != StepRotateToken {
		t.Errorf("Changed = %v, Uncertain = %v, Failed = %v, want no confirmed change, an uncertain write and the token step failed", res.Changed, res.Uncertain, res.Failed)
	}
	if res.Err == nil || !strings.Contains(res.Err.Error(), "disk full") {
		t.Errorf("Err = %v, want the disk full text", res.Err)
	}
	for _, prefix := range []string{"Launchd.Kickstart", "Launchd.Bootout", "Launchd.Bootstrap"} {
		if f.called(prefix) {
			t.Errorf("a launchd change followed a failed write: %q", f.calls)
		}
	}
	if string(f.files[svcToken]) != rotateOldToken+"\n" {
		t.Error("the old token file changed")
	}
	if res.NewFingerprint != "" {
		t.Errorf("NewFingerprint = %q on a failed write", res.NewFingerprint)
	}
	if strings.Contains(res.Recovery, "the token file is as it was") || !strings.Contains(res.Recovery, "wt-model token status") {
		t.Errorf("Recovery = %q, want the unconfirmed-content check, not a claim the file is untouched", res.Recovery)
	}
}

// TestApplyServiceRevalidatesTheConfirmedPlanUnderLock changes the managed
// plist and runtime record after confirmation but inside the apply lock. Both
// a rotate and a restart must refuse the stale identity before a write or
// launchd call; otherwise a rotate writes file A and kickstarts a job that now
// reads file B. A fresh refusal (the agent was removed) is equally pre-write.
func TestApplyServiceRevalidatesTheConfirmedPlanUnderLock(t *testing.T) {
	other := svcHome + "/.config/wt-model/other.token"
	moveToOther := func(f *fakeEnv) {
		f.putFile(svcPlist, string(RenderAgentPlist(AgentSpec{
			Binary: svcHome + "/.local/bin/wt-model", Listen: svcListen, TokenFile: other,
			Path: "/usr/bin", Home: svcHome,
		})), 0o600)
		f.putFile(other, rotateOldToken+"\n", 0o600)
		f.setRecord(servestate.Record{PID: 4242, Listen: svcListen, TokenFile: other, Started: f.now})
	}
	cases := []struct {
		name    string
		want    ServiceWant
		mutate  func(f *fakeEnv)
		wantErr string
	}{
		{"rotate target changed", rotateWant(), moveToOther, "token file"},
		{"restart target changed", restartWant(), moveToOther, "token file"},
		{"agent removed", rotateWant(), func(f *fakeEnv) {
			delete(f.files, svcPlist)
			delete(f.jobs, AgentLabel)
		}, "no wt-model LaunchAgent plist"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := rotateFixture(t)
			p := mustServicePlan(t, ObserveService(context.Background(), f.Env(), ServiceObserve{}), c.want)
			f.calls = nil
			f.onCall = func(call string) {
				if call != "FS.Lock begin "+p.LockPath {
					return
				}
				// Change the machine once, at the exact point the apply owns the
				// lock; the revalidation itself must not trip this hook again.
				f.onCall = nil
				c.mutate(f)
			}
			res := ApplyService(context.Background(), f.Env(), p, nil)
			if res.Err == nil || !strings.Contains(res.Err.Error(), "after this plan was confirmed") ||
				!strings.Contains(res.Err.Error(), c.wantErr) || !strings.Contains(res.Err.Error(), "nothing was changed") {
				t.Errorf("Err = %v, want a stale-plan refusal naming %q and nothing changed", res.Err, c.wantErr)
			}
			if res.Changed || res.Uncertain || res.NewFingerprint != "" {
				t.Errorf("result = Changed %v, Uncertain %v, fingerprint present %v; want a certain pre-write refusal", res.Changed, res.Uncertain, res.NewFingerprint != "")
			}
			for _, prefix := range []string{"FS.WriteAtomic", "Launchd.Kickstart", "Launchd.Bootout", "Launchd.Bootstrap"} {
				if f.called(prefix) {
					t.Errorf("stale apply made %s call: %q", prefix, f.calls)
				}
			}
			if string(f.files[svcToken]) != rotateOldToken+"\n" || (c.wantErr == "token file" && string(f.files[other]) != rotateOldToken+"\n") {
				t.Error("a stale apply replaced a token file")
			}
			if !f.called("FS.Lock end") || f.sessionsCalls != 1 {
				t.Errorf("lock or session calls wrong: calls %q, sessions %d; want the lock released and no apply-time session read", f.calls, f.sessionsCalls)
			}
		})
	}
}

// TestApplyServiceRechecksAnAutomaticReloadWithoutForcingIt pins the
// difference between an explicit --reload and a reload chosen because launchd's
// arguments differed when the plan was confirmed. If another writer reloads the
// matching plist while the question is open, the fresh plan is a kickstart:
// revalidation must refuse the stale reload, not pass Reload=true merely because
// the old plan's Restart kind was reload and then boot out the job anyway.
func TestApplyServiceRechecksAnAutomaticReloadWithoutForcingIt(t *testing.T) {
	f := rotateFixture(t)
	f.jobArgs = map[string][]string{AgentLabel: {"/old/wt-model", "serve"}}
	p := mustServicePlan(t, ObserveService(context.Background(), f.Env(), ServiceObserve{}), rotateWant())
	if p.Restart != RestartReload {
		t.Fatalf("Restart = %q, want the fixture to plan an automatic reload", p.Restart)
	}
	f.calls = nil
	f.onCall = func(call string) {
		if call != "FS.Lock begin "+p.LockPath {
			return
		}
		f.onCall = nil
		// Another writer has loaded the plist's exact arguments. This plans a
		// kickstart unless the old automatic reload is mistaken for --reload.
		f.jobArgs[AgentLabel] = []string{
			svcHome + "/.local/bin/wt-model", "serve", "--listen", svcListen, "--token-file", svcToken,
		}
	}
	res := ApplyService(context.Background(), f.Env(), p, nil)
	if res.Err == nil || !strings.Contains(res.Err.Error(), "the restart was") || !strings.Contains(res.Err.Error(), "nothing was changed") {
		t.Errorf("Err = %v, want the automatic reload to be refused as stale", res.Err)
	}
	for _, prefix := range []string{"FS.WriteAtomic", "Launchd.Bootout", "Launchd.Bootstrap", "Launchd.Kickstart"} {
		if f.called(prefix) {
			t.Errorf("stale automatic reload issued %s: %q", prefix, f.calls)
		}
	}
	if string(f.files[svcToken]) != rotateOldToken+"\n" {
		t.Error("the stale automatic reload replaced the token")
	}
}

// TestApplyServiceRotateWrittenButNeverAnswersIsChanged pins a rotate whose
// new server never answers: the file is written, so Changed is true (exit 2),
// and the recovery names the fingerprint and the commands. It matters because
// the user must learn the new token is on disk and the server may hold the old.
func TestApplyServiceRotateWrittenButNeverAnswersIsChanged(t *testing.T) {
	f := rotateFixture(t)
	p := rotatePlan(t, f, rotateWant())
	f.pingErr = errors.New("connection refused")
	res := ApplyService(context.Background(), f.Env(), p, nil)
	if !res.Changed || res.Err == nil {
		t.Fatalf("Changed = %v, Err = %v, want changed with an error", res.Changed, res.Err)
	}
	if res.NewFingerprint == "" || !strings.Contains(res.Recovery, "wt-model restart") ||
		!strings.Contains(res.Recovery, res.NewFingerprint) || !strings.Contains(res.Recovery, svcToken) {
		t.Errorf("Recovery = %q, NewFingerprint = %q", res.Recovery, res.NewFingerprint)
	}
}

// TestApplyServiceRotateWritesNoBackup pins that a rotate keeps no copy of the
// old token: it matters because a backup file is a second place the secret
// lives, and the spec says rotating means the old one is gone.
func TestApplyServiceRotateWritesNoBackup(t *testing.T) {
	f := rotateFixture(t)
	p := rotatePlan(t, f, rotateWant())
	before := f.fileNames()
	res := ApplyService(context.Background(), f.Env(), p, nil)
	if res.Err != nil {
		t.Fatalf("Err = %v", res.Err)
	}
	if f.called("FS.Backup") {
		t.Errorf("a backup was asked for: %q", f.calls)
	}
	if got := f.fileNames(); strings.Join(got, "|") != strings.Join(before, "|") {
		t.Errorf("files before %q, after %q", before, got)
	}
	for path, d := range f.files {
		if strings.Contains(string(d), rotateOldToken) {
			t.Errorf("%s still holds the old token", path)
		}
	}
}

// TestApplyServiceRotateNoRestartWritesOnly pins --no-restart: the file is
// replaced, no launchd mutation is issued and the result says the server keeps
// the old token. Revalidation may still read launchd's state. It matters
// because a rotate that restarted anyway would defeat the flag's purpose
// (staging the file).
func TestApplyServiceRotateNoRestartWritesOnly(t *testing.T) {
	f := rotateFixture(t)
	p := rotatePlan(t, f, ServiceWant{Op: OpRotate, NoRestart: true})
	f.calls = nil
	res := ApplyService(context.Background(), f.Env(), p, nil)
	if res.Err != nil || !res.Changed || res.NewFingerprint == "" {
		t.Fatalf("Err = %v, Changed = %v, NewFingerprint = %q", res.Err, res.Changed, res.NewFingerprint)
	}
	for _, prefix := range []string{"Launchd.Kickstart", "Launchd.Bootout", "Launchd.Bootstrap"} {
		if f.called(prefix) {
			t.Errorf("a no-restart rotate issued %s: %q", prefix, f.calls)
		}
	}
	if f.called("Net.Ping") {
		t.Errorf("a no-restart rotate pinged: %q", f.calls)
	}
	if !strings.Contains(strings.Join(res.Notes, "\n"), "wt-model restart") {
		t.Errorf("Notes = %q, want the restart note", res.Notes)
	}
}

// TestApplyServiceRotateReportsStaleCopiesByName pins that the old token found
// in a scanned file is reported by path, with the reminders for the holders no
// scan reaches. It matters because a stale copy is a client that stops working.
func TestApplyServiceRotateReportsStaleCopiesByName(t *testing.T) {
	f := rotateFixture(t)
	models := svcHome + "/.pi/agent/models.json"
	f.putScan(models, `{"apiKey": "`+rotateOldToken+`"}`, ScanRead)
	f.putScan(svcHome+"/.config/agent-wt/config.toml", "nothing here", ScanRead)
	p := rotatePlan(t, f, rotateWant())
	res := ApplyService(context.Background(), f.Env(), p, nil)
	if res.Err != nil {
		t.Fatalf("Err = %v", res.Err)
	}
	if len(res.Stale.Holding) != 1 || res.Stale.Holding[0] != models {
		t.Errorf("Holding = %q, want [%s]", res.Stale.Holding, models)
	}
	if len(res.Stale.Reminders) == 0 {
		t.Error("no reminders")
	}
}

// TestApplyServiceRotateCancelledDuringTheWaitStillScans pins that a Ctrl-C
// during the restart wait ends a rotate with a changed, unconfirmed result
// (the new token is written) and that the stale scan still runs to the end:
// the fixed-list files and the transcripts are reported by name even though
// the caller's context is cancelled. It matters because this report is the
// only record of which files hold the old token — no backup is kept and a
// later `token status` scans for the new value — so the cancel must not throw
// it away.
func TestApplyServiceRotateCancelledDuringTheWaitStillScans(t *testing.T) {
	f := rotateFixture(t)
	f.onKickstart, f.onBootstrap = nil, nil
	models := svcHome + "/.pi/agent/models.json"
	transcript := svcHome + "/.claude/projects/p/a.jsonl"
	f.putScan(models, `{"apiKey": "`+rotateOldToken+`"}`, ScanRead)
	f.putScan(transcript, "the token was "+rotateOldToken, ScanRead)
	p := rotatePlan(t, f, rotateWant())
	p.ScanTranscripts = true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.onCall = func(call string) {
		if strings.HasPrefix(call, "Launchd.Kickstart") {
			cancel()
		}
	}
	res := ApplyService(ctx, f.Env(), p, nil)
	if !res.Changed || res.Err == nil || res.NewFingerprint == "" {
		t.Fatalf("result = %+v, want changed with an unconfirmed outcome", res)
	}
	if !strings.Contains(res.Recovery, "wt-model restart") || !strings.Contains(res.Recovery, "wt-model token status") {
		t.Errorf("Recovery = %q, want both the restart and the status commands", res.Recovery)
	}
	if !contains(res.Stale.Holding, models) || !contains(res.Stale.Holding, transcript) {
		t.Errorf("Holding = %q, want both %s and %s", res.Stale.Holding, models, transcript)
	}
	for _, s := range res.Stale.Skipped {
		if strings.HasSuffix(s, "the run was cancelled") {
			t.Errorf("Skipped = %q, want the scan to have outlived the cancel", res.Stale.Skipped)
		}
	}
	if !f.called("Scan.List") {
		t.Error("the transcript roots were not walked after the cancel")
	}
}

// TestApplyServiceRotateWithoutAnOldTokenSaysNoScanWasMade pins that a rotate
// whose old token could not be read (here: no file) reports NoToken instead of
// a clean "no known file holds the old token", and reads no file looking for
// it. It matters because an empty old token matches nothing, so a scan would
// print a reassurance it has no basis for.
func TestApplyServiceRotateWithoutAnOldTokenSaysNoScanWasMade(t *testing.T) {
	f := rotateFixture(t)
	delete(f.files, svcToken)
	f.putScan(svcHome+"/.pi/agent/models.json", rotateOldToken, ScanRead)
	p := rotatePlan(t, f, rotateWant())
	f.calls = nil
	res := ApplyService(context.Background(), f.Env(), p, nil)
	if res.Err != nil {
		t.Fatalf("Err = %v", res.Err)
	}
	if !res.Stale.NoToken {
		t.Errorf("Stale = %+v, want NoToken", res.Stale)
	}
	if len(res.Stale.Holding) != 0 || f.called("Scan.ReadCapped") {
		t.Errorf("Holding = %q, calls %q, want no scan without an old token", res.Stale.Holding, f.calls)
	}
	if len(res.Stale.Reminders) != 2 {
		t.Errorf("Reminders = %q, want both (sessions and remote clients still hold it)", res.Stale.Reminders)
	}
}

// TestApplyServiceRotateScanTimeBoundStillReports pins that a transcript walk
// stopped by its time bound does not cost the rest of the report: the
// fixed-list holder is still named, both roots say their listing stopped at
// its share of the time bound, and a restart that never confirmed still yields its recovery. It
// matters because the detached scan after a Ctrl-C must end at its bound with
// the holder list and the way out intact, not hold the command hostage. The
// walk seam answers that the deadline passed, so the test needs no clock, no
// sleep and no shared budget variable (#821).
func TestApplyServiceRotateScanTimeBoundStillReports(t *testing.T) {
	f := rotateFixture(t)
	f.onKickstart, f.onBootstrap = nil, nil
	f.pingErr = errors.New("connection refused")
	models := svcHome + "/.pi/agent/models.json"
	f.putScan(models, `{"apiKey": "`+rotateOldToken+`"}`, ScanRead)
	p := rotatePlan(t, f, rotateWant())
	p.ScanTranscripts = true
	env := f.Env()
	env.Scan = listScan{fakeScan{f}, func(context.Context, string, map[string]bool) ([]ScanFile, error) {
		return nil, context.DeadlineExceeded
	}}
	res := ApplyService(context.Background(), env, p, nil)
	if !res.Changed || res.Err == nil {
		t.Fatalf("result = %+v, want changed with an unconfirmed restart", res)
	}
	if !contains(res.Stale.Holding, models) {
		t.Errorf("Holding = %q, want %s", res.Stale.Holding, models)
	}
	for _, root := range []string{svcHome + "/.claude/projects", svcHome + "/.pi/agent/sessions"} {
		if !contains(res.Stale.Skipped, root+": listing stopped at its share of the 20s time bound before any file was listed: none was read") {
			t.Errorf("Skipped = %q, want the time-bound line for %s", res.Stale.Skipped, root)
		}
	}
	if !strings.Contains(res.Recovery, "wt-model restart") || !strings.Contains(res.Recovery, "wt-model token status") {
		t.Errorf("Recovery = %q, want both commands", res.Recovery)
	}
	if len(res.Stale.Reminders) != 2 {
		t.Errorf("Reminders = %q, want both", res.Stale.Reminders)
	}
}

// TestRotateNeverPrintsTheToken is the rotate's sentinel: neither the old nor
// the new token appears in the plan text, the progress lines, the result, the
// error, the recovery, the notes, the stale report or any recorded call, on
// success, on a failed write and on a server that never answers. It matters
// because this is the one invariant the spec forbids breaking.
func TestRotateNeverPrintsTheToken(t *testing.T) {
	newTok := rotateExpectedToken(1)
	cases := []struct {
		name  string
		setup func(f *fakeEnv)
	}{
		{"success", func(f *fakeEnv) {}},
		{"write failure", func(f *fakeEnv) { f.writeErr[svcToken] = errors.New("disk full") }},
		{"never answers", func(f *fakeEnv) { f.pingErr = errors.New("connection refused") }},
		{"seam error quotes the tokens", func(f *fakeEnv) {
			f.pingErr = fmt.Errorf("bad gateway for Bearer %s and %s", rotateOldToken, newTok)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := rotateFixture(t)
			f.putScan(svcHome+"/.pi/agent/models.json", rotateOldToken, ScanRead)
			p := rotatePlan(t, f, rotateWant())
			c.setup(f)
			var lines []string
			res := ApplyService(context.Background(), f.Env(), p, func(s string) { lines = append(lines, s) })
			out := strings.Join([]string{
				p.Format(), strings.Join(lines, "\n"),
				fmt.Sprintf("%+v %#v %v", p, res, res.Err),
				res.Recovery, strings.Join(res.Notes, "\n"), strings.Join(res.Warnings, "\n"),
				fmt.Sprintf("%+v", res.Stale), strings.Join(f.calls, "\n"),
			}, "\n")
			for name, tok := range map[string]string{"old": rotateOldToken, "new": newTok} {
				if strings.Contains(out, tok) {
					t.Errorf("the %s token appears in the rotate's output", name)
				}
			}
			// The old token is never used by an apply-time ping.
			for _, pt := range f.pingTokens {
				if pt == rotateOldToken {
					t.Error("an apply-time ping used the old token")
				}
			}
			if c.name == "success" && string(f.files[svcToken]) != newTok+"\n" {
				t.Error("the new token is not in the file")
			}
		})
	}
}

// TestRotateRecoveryProgressLineIsRecognised pins that the recovery a
// rotate's reload prints as a progress line (before its Ctrl-C shield drops)
// is recognised by RepeatsRecovery although the rotate's own Recovery wraps it
// in the "the new token is in ..." sentence, and that no other progress line
// is (#801). It matters because the Setup tab drops that progress line from
// its result text to show the recovery once: a match on the bare line alone
// never fires on a real rotate, and a loose match would drop a step label.
func TestRotateRecoveryProgressLineIsRecognised(t *testing.T) {
	for _, tc := range []struct {
		name string
		fake func(t *testing.T) *fakeEnv
		want string
	}{
		{"bootstrap fails", func(t *testing.T) *fakeEnv {
			shrinkBootstrapWindow(t)
			f := rotateFixture(t)
			f.bootstrapErr = errors.New("launchctl bootstrap: Input/output error")
			return f
		}, "to start it by hand: "},
		{"old server outlasts the bootout", func(t *testing.T) *fakeEnv {
			f := rotateFixture(t)
			f.loadedAfterBootout, f.lingerPID = 1<<20, 4242
			return f
		}, "launchctl print"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := tc.fake(t)
			p := rotatePlan(t, f, ServiceWant{Op: OpRotate, Reload: true})
			if p.Restart != RestartReload {
				t.Fatalf("plan restart = %q, want reload", p.Restart)
			}
			var progress []string
			res := ApplyService(context.Background(), f.Env(), p, func(s string) { progress = append(progress, s) })
			if res.Err == nil || !strings.HasPrefix(res.Recovery, "the new token is in ") || !strings.Contains(res.Recovery, tc.want) {
				t.Fatalf("result = %+v, want a failed rotate whose recovery wraps the reload's", res)
			}
			var repeats []string
			for _, l := range progress {
				if l == res.Recovery {
					t.Errorf("progress line %q equals the whole recovery; the test no longer has the rotate's shape", l)
				}
				if res.RepeatsRecovery(l) {
					repeats = append(repeats, l)
				}
			}
			if len(repeats) != 1 || !strings.Contains(repeats[0], tc.want) {
				t.Errorf("progress %q: lines repeating the recovery = %q, want exactly the reload's recovery line", progress, repeats)
			}
			if res.RepeatsRecovery("") {
				t.Error("an empty line repeats the recovery")
			}
		})
	}
}
