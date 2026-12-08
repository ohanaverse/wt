package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tui"
)

// TestTUIGuardWarnsOnABuildDifferenceForAnyRow proves the TUI guard says the
// version line on its note writer for a plain (non-subscription) row when the
// builds differ, says nothing when they match or the ping fails, and returns
// nil each time. Why: the TUI never runs openModels, so a plain TUI launch
// reaches the ping only through this guard.
func TestTUIGuardWarnsOnABuildDifferenceForAnyRow(t *testing.T) {
	plain := modelapi.Row{ID: "omlx/q", ProviderID: "omlx", ModelName: "q", Registered: true, Action: modelapi.ActionLaunch}
	cases := []struct {
		name    string
		version string
		commit  string
		closed  bool
		want    int
	}{
		{"differs", "v2", serverCommit, false, 1},
		{"matches", "v1", versionCommit, false, 0},
		{"ping fails", "v2", serverCommit, true, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withLocalBuild(t, "v1", versionCommit)
			r := newRemoteRig(t)
			r.f.PingVersion, r.f.PingCommit = tc.version, tc.commit
			r.a.hooks.newClient = fastModelClient
			ms, err := r.a.buildModels(launchStill)
			if err != nil {
				t.Fatal(err)
			}
			scfg, _ := r.a.sessionCfg()
			if tc.closed {
				r.f.Close()
			}
			var notes bytes.Buffer
			ctx := tui.WithGuardLaunch(context.Background(), tui.GuardLaunch{Agent: "claude", Notes: &notes})
			if err := tuiSubscriptionGuard(r.a, ms, scfg)(ctx, []modelapi.Row{plain}); err != nil {
				t.Fatalf("guard = %v, want nil", err)
			}
			if n := strings.Count(notes.String(), "wt update"); n != tc.want {
				t.Errorf("notes = %q, want %d version line(s)", notes.String(), tc.want)
			}
		})
	}
}

// TestTUIGuardNotesTLSOffForAPlainRow proves the TUI guard says the tls_off
// note on its note writer for a plain (non-subscription) row, once however
// often it runs, and nothing when the ping carries no tls_off. Why: the TUI
// never runs openModels, and the subscription checks (which said the note
// before) return early for a plain row, so a plain TUI launch over a server
// whose TLS is off would otherwise never learn the connection is plain http.
func TestTUIGuardNotesTLSOffForAPlainRow(t *testing.T) {
	const note = "wt: note: the model server's TLS is off (certificate expired 2026-11-01); this connection is plain http\n"
	plain := modelapi.Row{ID: "omlx/q", ProviderID: "omlx", ModelName: "q", Registered: true, Action: modelapi.ActionLaunch}
	for _, tlsOff := range []string{"certificate expired 2026-11-01", ""} {
		r := newRemoteRig(t)
		r.f.TLSOff = tlsOff
		r.a.hooks.newClient = fastModelClient
		ms, err := r.a.buildModels(launchStill)
		if err != nil {
			t.Fatal(err)
		}
		scfg, _ := r.a.sessionCfg()
		var notes bytes.Buffer
		ctx := tui.WithGuardLaunch(context.Background(), tui.GuardLaunch{Agent: "claude", Notes: &notes})
		for range 2 {
			if err := tuiSubscriptionGuard(r.a, ms, scfg)(ctx, []modelapi.Row{plain}); err != nil {
				t.Fatalf("guard = %v, want nil", err)
			}
		}
		want := 0
		if tlsOff != "" {
			want = 1
		}
		if n := strings.Count(notes.String(), note); n != want || strings.Count(notes.String(), "TLS is off") != want {
			t.Errorf("tls_off %q: notes = %q, want the note %d time(s)", tlsOff, notes.String(), want)
		}
	}
}

const serverCommit = "bbbbbbbbbbbb2222222222222222222222222222"

// warnSession builds a modelSession against a fresh app, for calling
// noteVersion directly.
func warnSession(t *testing.T) *modelSession {
	t.Helper()
	r := newRemoteRig(t)
	ms, err := r.a.buildModels(launchStill)
	if err != nil {
		t.Fatal(err)
	}
	return ms
}

// TestNoteVersionDiffersWarnsOnceOnStderr proves differing commits print one
// line naming `wt update`, and a second call prints nothing. Why: the warning
// is once per session, whichever route reads the ping first.
func TestNoteVersionDiffersWarnsOnceOnStderr(t *testing.T) {
	withLocalBuild(t, "v1", versionCommit)
	ms := warnSession(t)
	var w bytes.Buffer
	p := modelapi.Ping{Version: "v2", Commit: serverCommit}
	ms.noteVersion(&w, p)
	ms.noteVersion(&w, p)
	got := w.String()
	if strings.Count(got, "\n") != 1 || !strings.Contains(got, "wt update") {
		t.Errorf("output = %q, want exactly one line naming wt update", got)
	}
}

// TestNoteVersionEpochSaysTheStrongerLine proves an epoch the client lacks
// prints the epoch line. Why: it is the incompatible case, worded apart.
func TestNoteVersionEpochSaysTheStrongerLine(t *testing.T) {
	withLocalBuild(t, "v1", versionCommit)
	ms := warnSession(t)
	var w bytes.Buffer
	ms.noteVersion(&w, modelapi.Ping{Version: "v2", Commit: serverCommit, Epoch: modelapi.ClientServerEpoch + 1})
	if strings.Count(w.String(), "\n") != 1 || !strings.Contains(strings.ToLower(w.String()), "epoch") {
		t.Errorf("output = %q, want one epoch line", w.String())
	}
}

// TestNoteVersionQuietCases proves a match, a server that reports no version,
// an unstamped client and WT_NO_VERSION_WARN all print nothing. Why: only a
// real, unsilenced difference is worth a line at launch.
func TestNoteVersionQuietCases(t *testing.T) {
	cases := []struct {
		name  string
		local string
		env   string
		p     modelapi.Ping
	}{
		{"match", versionCommit, "", modelapi.Ping{Version: "v1", Commit: versionCommit}},
		{"not reported", versionCommit, "", modelapi.Ping{}},
		{"unknown", "", "", modelapi.Ping{Version: "v2", Commit: serverCommit}},
		{"silenced", versionCommit, "1", modelapi.Ping{Version: "v2", Commit: serverCommit}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withLocalBuild(t, "v1", tc.local)
			t.Setenv("WT_NO_VERSION_WARN", tc.env)
			ms := warnSession(t)
			var w bytes.Buffer
			ms.noteVersion(&w, tc.p)
			if w.Len() != 0 {
				t.Errorf("output = %q, want nothing", w.String())
			}
		})
	}
}

// TestVersionWarnKeepsJSONStdoutValid proves a --json server command whose
// build differs prints the warning once on stderr and leaves stdout one valid
// JSON document. Why: scripts parse stdout; the note must never touch it.
func TestVersionWarnKeepsJSONStdoutValid(t *testing.T) {
	withLocalBuild(t, "v1", versionCommit)
	r := newJobRig(t, jobStatus("job-1", "running", "starting"))
	r.f.PingVersion, r.f.PingCommit = "v2", serverCommit
	out, err := r.run(t, "job-1", "--json")
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	var doc map[string]any
	if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", jerr, out)
	}
	if n := strings.Count(r.stderr.String(), "wt update"); n != 1 {
		t.Errorf("stderr = %q, want the warning once", r.stderr.String())
	}
}

// TestVersionWarnFailedPingSaysNothingMore proves a failed ping prints no
// version line and makes no request beyond the ping. Why: the warning reuses
// the cached ping and must not add traffic or noise to a failure.
func TestVersionWarnFailedPingSaysNothingMore(t *testing.T) {
	withLocalBuild(t, "v1", versionCommit)
	r := newRemoteRig(t)
	r.f.PingVersion, r.f.PingCommit = "v2", serverCommit
	r.a.hooks.newClient = fastModelClient
	r.f.Close()
	if _, err := r.a.openModels(context.Background(), launchStill); err == nil {
		t.Fatal("openModels succeeded against a closed server")
	}
	if strings.Contains(r.stderr.String(), "wt update") {
		t.Errorf("stderr = %q, want no version line", r.stderr.String())
	}
	for _, q := range r.f.reqs() {
		if !strings.Contains(q, "ping") {
			t.Errorf("extra request %q", q)
		}
	}
}
