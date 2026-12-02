package modelsetup

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/tokenfile"
)

func rotateWant() ServiceWant { return ServiceWant{Op: OpRotate} }

// mustRefuseRotate is mustRefuseService plus the rotate-specific guarantee
// that a refusal returns the zero plan: it matters because a caller that
// ignored the error must find nothing to apply.
func mustRefuseRotate(t *testing.T, p ServicePlan, err error, wants ...string) {
	t.Helper()
	mustRefuseService(t, p, err, wants...)
	if !reflect.DeepEqual(p, ServicePlan{}) {
		t.Errorf("a refused rotate returned a non-zero plan: %+v", p)
	}
}

func hasNote(p ServicePlan, sub string) bool {
	for _, n := range p.Notes {
		if strings.Contains(n, sub) {
			return true
		}
	}
	return false
}

// TestBuildServicePlanRotateOrdersWriteBeforeRestart pins the rotate plan's
// shape: the token write is step 1 and the restart steps follow, for a
// kickstart and for a reload. It matters because a restart before the write
// would bring the server back on the old token.
func TestBuildServicePlanRotateOrdersWriteBeforeRestart(t *testing.T) {
	st := baseServiceState()
	p := mustServicePlan(t, st, rotateWant())
	if !sameKinds(serviceKinds(p), StepRotateToken, StepKickstart, StepWait) {
		t.Errorf("steps = %v, want rotate-token, kickstart, wait", serviceKinds(p))
	}
	if p.Steps[2].Action != ActionWaitNewServer {
		t.Errorf("wait action = %q, want %q", p.Steps[2].Action, ActionWaitNewServer)
	}
	if p.Steps[0].Action != ActionRotateToken || p.Steps[0].Path != st.Token.Path {
		t.Errorf("step 1 = %+v, want the rotate action on %s", p.Steps[0], st.Token.Path)
	}
	if p.Op != OpRotate || p.TokenFile != st.Token.Path || p.Restart != RestartKickstart {
		t.Errorf("Op = %q, TokenFile = %q, Restart = %q", p.Op, p.TokenFile, p.Restart)
	}
	if p.Listen != DefaultListen || p.PlistPath != plAgentPath || p.Before.PID != 4123 {
		t.Errorf("Listen = %q, PlistPath = %q, Before.PID = %d", p.Listen, p.PlistPath, p.Before.PID)
	}
	if p.LockPath != SetupLockPath(plConfigHome) || p.LastPath != RestartLastPath(plConfigHome) {
		t.Errorf("LockPath = %q, LastPath = %q", p.LockPath, p.LastPath)
	}

	p = mustServicePlan(t, editedPlistState("--listen", "127.0.0.1:9999"), rotateWant())
	if !sameKinds(serviceKinds(p), StepRotateToken, StepBootout, StepBootstrap, StepWait) {
		t.Errorf("reload steps = %v, want rotate-token, bootout, bootstrap, wait", serviceKinds(p))
	}

	st = baseServiceState()
	st.Agent.Job = LaunchdJob{}
	p = mustServicePlan(t, st, rotateWant())
	if !sameKinds(serviceKinds(p), StepRotateToken, StepBootstrap, StepWait) {
		t.Errorf("not loaded: steps = %v, want rotate-token, bootstrap, wait", serviceKinds(p))
	}
}

// TestBuildServicePlanRotateRefuses pins every refusal of the rotate plan: it
// matters because each one must come before the write, so the old token file
// is untouched, and must name the fact and a way out.
func TestBuildServicePlanRotateRefuses(t *testing.T) {
	linux := Platform{Reason: "the local model server runs as a macOS LaunchAgent; this is linux"}
	cases := []struct {
		name  string
		edit  func(*ServiceState)
		want  ServiceWant
		wants []string
	}{
		{"symlink", func(st *ServiceState) {
			st.Token = TokenFileState{Path: plLocalTok, Exists: true, Symlink: true, LinkTarget: "/dotfiles/wt/server.token"}
		}, rotateWant(), []string{"is a symlink to /dotfiles/wt/server.token", "set the token file to /dotfiles/wt/server.token", "replace the link with a file", "nothing was changed"}},
		{"symlink with no restart", func(st *ServiceState) {
			st.Token = TokenFileState{Path: plLocalTok, Exists: true, Symlink: true, LinkTarget: "/dotfiles/wt/server.token"}
		}, ServiceWant{Op: OpRotate, NoRestart: true}, []string{"/dotfiles/wt/server.token"}},
		{"directory", func(st *ServiceState) {
			st.Token = TokenFileState{Path: plLocalTok, Exists: true, IsDir: true, Kind: tokenfile.KindRead, HasKind: true, Problem: "token file is a directory; run wt-model setup"}
		}, rotateWant(), []string{plLocalTok + " is a directory", "point the token file at a file"}},
		{"dangling link", func(st *ServiceState) {
			st.Token = TokenFileState{Path: plLocalTok, Exists: true, Symlink: true, Dangling: true, LinkTarget: "/gone/server.token"}
		}, rotateWant(), []string{"a symlink to /gone/server.token, which does not exist"}},
		{"looping link chain", func(st *ServiceState) {
			st.Token = TokenFileState{Path: plLocalTok, Exists: true, Symlink: true, LinkLoop: true, LinkTarget: "/dotfiles/a.token",
				Kind: tokenfile.KindStat, HasKind: true, Problem: "token file " + plLocalTok + " is a chain of symlinks that never reaches a file (it loops at /dotfiles/a.token); run wt-model setup"}
		}, rotateWant(), []string{"chain of symlinks that never reaches a file", "/dotfiles/a.token", "set the token file to a real path or replace the link with a file"}},
		{"not owned", func(st *ServiceState) {
			st.Token = TokenFileState{Path: plLocalTok, Exists: true, NotOwned: true}
		}, rotateWant(), []string{"owned by another user", "take ownership"}},
		{"record vs plist", func(st *ServiceState) {
			st.Record.Record.PID = 7777
			st.Record.Record.TokenFile = "/r/record.token"
			st.Record.Record.Listen = "0.0.0.0:9000"
		}, rotateWant(), []string{"was not started by the LaunchAgent", "/r/record.token", plLocalTok, "0.0.0.0:9000", DefaultListen}},
		{"record vs plist with no restart", func(st *ServiceState) {
			st.Record.Record.PID = 7777
			st.Record.Record.TokenFile = "/r/record.token"
		}, ServiceWant{Op: OpRotate, NoRestart: true}, []string{"/r/record.token", plLocalTok}},
		{"not darwin", func(st *ServiceState) { st.Platform = linux }, rotateWant(),
			[]string{"linux", "wt-model setup", "--no-restart"}},
		{"no plist", func(st *ServiceState) { st.Agent = AgentState{PlistPath: plAgentPath} }, rotateWant(),
			[]string{"no wt-model LaunchAgent plist at " + plAgentPath, "--no-restart to write the file only and restart by hand"}},
		{"plist unreadable", func(st *ServiceState) { st.Agent.Err = "binary plist is not supported" }, rotateWant(),
			[]string{"binary plist is not supported", "--no-restart"}},
		{"unreadable file", func(st *ServiceState) {
			st.Token = TokenFileState{Path: plLocalTok, Exists: true, Kind: tokenfile.KindRead, HasKind: true,
				Problem: "token file " + plLocalTok + " cannot be read (permission denied); run wt-model setup"}
		}, rotateWant(), []string{"permission denied", "run wt-model setup"}},
		{"unstatable file", func(st *ServiceState) {
			st.Token = TokenFileState{Path: plLocalTok, Exists: true, Kind: tokenfile.KindStat, HasKind: true,
				Problem: "token file " + plLocalTok + " cannot be examined (permission denied); run wt-model setup"}
		}, rotateWant(), []string{"cannot be examined"}},
		{"bad TLS pair", func(st *ServiceState) { st.TLSPair = "tls_key is not the certificate's key" }, rotateWant(),
			[]string{"tls_key is not the certificate's key", "[gateway]"}},
		{"hand-written plist not loaded", func(st *ServiceState) {
			st.Agent.Managed = false
			st.Agent.Job = LaunchdJob{}
		}, rotateWant(), []string{"is not marked \"managed by wt\" and is not loaded"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := baseServiceState()
			c.edit(&st)
			p, err := BuildServicePlan(st, c.want)
			mustRefuseRotate(t, p, err, c.wants...)
		})
	}
}

// TestBuildServicePlanRotateNoRestartIsLegalWithoutAnAgent pins that
// --no-restart plans on a host with no restartable agent: it matters because
// it is the documented way out of every no-agent refusal, and the note must
// give the serve command to restart by hand.
func TestBuildServicePlanRotateNoRestartIsLegalWithoutAnAgent(t *testing.T) {
	for name, edit := range map[string]func(*ServiceState){
		"no plist":         func(st *ServiceState) { st.Agent = AgentState{PlistPath: plAgentPath} },
		"not darwin":       func(st *ServiceState) { st.Agent = AgentState{}; st.Platform = Platform{Reason: "linux"} },
		"plist unreadable": func(st *ServiceState) { st.Agent.Err = "binary plist is not supported" },
	} {
		t.Run(name, func(t *testing.T) {
			st := baseServiceState()
			edit(&st)
			st.Record.Record.Listen = "127.0.0.1:8787"
			p := mustServicePlan(t, st, ServiceWant{Op: OpRotate, NoRestart: true})
			if !sameKinds(serviceKinds(p), StepRotateToken) || p.Restart != RestartNone {
				t.Errorf("steps = %v, Restart = %q, want only rotate-token and no restart", serviceKinds(p), p.Restart)
			}
			if !hasNote(p, "or by hand: "+ServeCommand("127.0.0.1:8787", st.Token.Path)) {
				t.Errorf("Notes = %q, want the serve command", p.Notes)
			}
			if !hasNote(p, "the server keeps the old token until it restarts: run wt-model restart") {
				t.Errorf("Notes = %q, want the old-token note", p.Notes)
			}
			if p.Question != "replace the wt-model token (the server is not restarted)" {
				t.Errorf("Question = %q", p.Question)
			}
		})
	}

	// With neither a plist nor a record there is no listen to name.
	st := baseServiceState()
	st.Agent, st.Record = AgentState{}, RecordState{}
	p := mustServicePlan(t, st, ServiceWant{Op: OpRotate, NoRestart: true})
	if hasNote(p, "or by hand") {
		t.Errorf("Notes = %q, want no by-hand line without a known listen", p.Notes)
	}
}

// TestBuildServicePlanRotateCreatesWhenMissing pins that rotate is also the
// creation command: it matters because with no agent and no record the target
// is the default path and the plan must say it creates the file.
func TestBuildServicePlanRotateCreatesWhenMissing(t *testing.T) {
	st := baseServiceState()
	st.Agent, st.Record = AgentState{}, RecordState{}
	st.Token = TokenFileState{Path: DefaultLocalTokenPath(st.ConfigHome), Kind: tokenfile.KindStat, HasKind: true,
		Problem: "token file does not exist; run wt-model setup"}
	p := mustServicePlan(t, st, ServiceWant{Op: OpRotate, NoRestart: true})
	if p.TokenFile != DefaultLocalTokenPath(st.ConfigHome) || p.Steps[0].Path != p.TokenFile {
		t.Errorf("TokenFile = %q, step path = %q", p.TokenFile, p.Steps[0].Path)
	}
	if !hasNote(p, "the token file does not exist; this creates it") {
		t.Errorf("Notes = %q, want the creates note", p.Notes)
	}
}

// loose, empty and missing token files are what restart refuses before any
// step and rotate repairs.
func repairableTokenFiles() map[string]TokenFileState {
	return map[string]TokenFileState{
		"loose": {Path: plLocalTok, Exists: true, Perm: 0o644, Kind: tokenfile.KindLoose, HasKind: true,
			Problem: "token file " + plLocalTok + " is accessible by group or other (mode 0644); run 'chmod 600 " + plLocalTok + "'"},
		"empty": {Path: plLocalTok, Exists: true, Perm: 0o600, Kind: tokenfile.KindEmpty, HasKind: true,
			Problem: "token file " + plLocalTok + " is empty; run wt-model setup"},
		"missing": {Path: plLocalTok, Kind: tokenfile.KindStat, HasKind: true,
			Problem: "token file " + plLocalTok + " does not exist; run wt-model setup"},
	}
}

// TestBuildServicePlanRotateLooseIsTightenedNotRefused pins that a loose token
// file is a note for rotate and still a refusal for restart: it matters
// because the write replaces the file at 0600, and planRestartShape must skip
// its token-file check for rotate only.
func TestBuildServicePlanRotateLooseIsTightenedNotRefused(t *testing.T) {
	st := baseServiceState()
	st.Token = repairableTokenFiles()["loose"]
	p := mustServicePlan(t, st, rotateWant())
	if !hasNote(p, "the token file is mode 0644; the write tightens it to 0600") {
		t.Errorf("Notes = %q", p.Notes)
	}
	rp, err := BuildServicePlan(st, restartWant())
	mustRefuseService(t, rp, err, "chmod 600")
}

// TestBuildServicePlanRotateEmptyFileIsReplaced is the empty-file case of the
// same rule: rotate notes it, restart refuses it.
func TestBuildServicePlanRotateEmptyFileIsReplaced(t *testing.T) {
	st := baseServiceState()
	st.Token = repairableTokenFiles()["empty"]
	p := mustServicePlan(t, st, rotateWant())
	if !hasNote(p, "the token file is empty; the write replaces it") {
		t.Errorf("Notes = %q", p.Notes)
	}
	rp, err := BuildServicePlan(st, restartWant())
	mustRefuseService(t, rp, err, "is empty")
}

// TestBuildServicePlanRotateMissingFileIsCreatedUnderAManagedAgent is the
// missing-file case of the same rule, under a managed, loaded agent: rotate
// creates the file, restart refuses.
func TestBuildServicePlanRotateMissingFileIsCreatedUnderAManagedAgent(t *testing.T) {
	st := baseServiceState()
	st.Token = repairableTokenFiles()["missing"]
	p := mustServicePlan(t, st, rotateWant())
	if !hasNote(p, "the token file does not exist; this creates it") {
		t.Errorf("Notes = %q", p.Notes)
	}
	if !sameKinds(serviceKinds(p), StepRotateToken, StepKickstart, StepWait) {
		t.Errorf("steps = %v", serviceKinds(p))
	}
	rp, err := BuildServicePlan(st, restartWant())
	mustRefuseService(t, rp, err, "does not exist")
}

// TestBuildServicePlanRotateCarriesTheRestartAdvice pins that rotate shows the
// advice a restart of the same state shows, and a question that differs only
// in its verb: it matters because the in-session warning and the sessions
// count are what the user answers before the server is cut.
func TestBuildServicePlanRotateCarriesTheRestartAdvice(t *testing.T) {
	cases := map[string]func(*ServiceState){
		"refused": func(st *ServiceState) { st.Sessions = SessionsState{Outcome: SessionsRefused} },
		"unread": func(st *ServiceState) {
			st.Sessions = SessionsState{Outcome: SessionsUnread, Reason: "connection refused"}
		},
		"in session": func(st *ServiceState) { st.InSession = true },
		"reload":     func(st *ServiceState) { *st = editedPlistState("--listen", "127.0.0.1:9999") },
		"none":       func(st *ServiceState) { st.Sessions = SessionsState{Outcome: SessionsCounted} },
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			st := baseServiceState()
			edit(&st)
			rot := mustServicePlan(t, st, rotateWant())
			res := mustServicePlan(t, st, restartWant())
			if !reflect.DeepEqual(rot.Advice, res.Advice) {
				t.Errorf("Advice = %+v, restart's = %+v", rot.Advice, res.Advice)
			}
			clause, ok := strings.CutSuffix(res.Question, "; restart anyway?")
			if !ok {
				t.Fatalf("restart Question = %q has no restart tail", res.Question)
			}
			if want := serviceQuestion(clause, "replace the token and restart"); rot.Question != want {
				t.Errorf("Question = %q, want %q", rot.Question, want)
			}
		})
	}

	// A short current token adds one note, not a warning.
	st := baseServiceState()
	st.Token.Short = true
	p := mustServicePlan(t, st, rotateWant())
	const short = "the current token is shorter than 32 characters; rotate replaces it with a generated one"
	if n := len(p.Advice); n != 1 || p.Advice[0].Warning || p.Advice[0].Text != short {
		t.Errorf("Advice = %+v, want one note %q", p.Advice, short)
	}
}

// TestBuildServicePlanRotateCarriesWhatApplyNeeds pins the plan fields the
// apply reads, since ApplyService takes only the plan: the home and config
// home and token file for the stale-copy scan, and whether to scan
// transcripts.
func TestBuildServicePlanRotateCarriesWhatApplyNeeds(t *testing.T) {
	p := mustServicePlan(t, baseServiceState(), ServiceWant{Op: OpRotate, ScanTranscripts: true})
	if p.Home != plHome || p.ConfigHome != plConfigHome || p.TokenFile != plLocalTok || !p.ScanTranscripts {
		t.Errorf("Home = %q, ConfigHome = %q, TokenFile = %q, ScanTranscripts = %v", p.Home, p.ConfigHome, p.TokenFile, p.ScanTranscripts)
	}
	if p := mustServicePlan(t, baseServiceState(), rotateWant()); p.ScanTranscripts {
		t.Errorf("ScanTranscripts set without the ask")
	}
}

// TestBuildServicePlanRotateHoldsNoSecret pins that nothing of the token
// reaches the plan: it matters because the plan is printed and logged. The
// state holds only the current token's fingerprint, and neither it nor the
// fingerprint of a sentinel token may appear in the plan's fields or text.
func TestBuildServicePlanRotateHoldsNoSecret(t *testing.T) {
	const sentinel = "SENTINEL-old-token-value-0123456789abcdef"
	fp := tokenfile.Fingerprint(sentinel)
	st := baseServiceState()
	st.Token.Fingerprint, st.Token.Short = fp, true
	for _, want := range []ServiceWant{rotateWant(), {Op: OpRotate, NoRestart: true}} {
		p := mustServicePlan(t, st, want)
		for _, text := range []string{fmt.Sprintf("%+v %#v", p, p), p.Format()} {
			if strings.Contains(text, sentinel) || strings.Contains(text, fp) {
				t.Errorf("the plan holds the sentinel or its fingerprint:\n%s", text)
			}
		}
	}
}
