package modelsetup

import (
	"fmt"

	"github.com/ohanaverse/local-ai-setup/wt/internal/tokenfile"
)

// rotateNoAgentWayOut is the way out of a host with no restartable agent: the
// setup, or the write alone.
const rotateNoAgentWayOut = "run `wt-model setup`, or pass --no-restart to write the file only and restart by hand"

// buildRotatePlan decides the steps that replace the server's token file with
// a generated token and restart the server onto it (or, with NoRestart,
// only write the file). Every refusal comes before any step exists, so
// nothing has been written when one is returned; the plan holds the file's
// path and the steps, never a token or its fingerprint.
//
// The order is the spec's section 3: the record against the plist (also with
// NoRestart), a restartable agent unless NoRestart, the target file's own
// facts, then the restart rules the restart plan shares.
func buildRotatePlan(st ServiceState, want ServiceWant) (ServicePlan, error) {
	refuse := func(fact, wayOut string) (ServicePlan, error) {
		return ServicePlan{}, &RefusalError{Reasons: []string{reason(fact, wayOut)}}
	}
	if fact, disagree := checkRecordMatchesPlist(st); disagree {
		return refuse(fact, "stop that server, or run wt-model setup to make the plist match it")
	}
	if !want.NoRestart {
		if fact, _ := unusableAgent(st); fact != "" {
			return refuse(fact, rotateNoAgentWayOut)
		}
	}

	notes, fact, wayOut := checkRotateTarget(st.Token)
	if fact != "" {
		return refuse(fact, wayOut)
	}

	var sh restartShape
	if !want.NoRestart {
		var err error
		if sh, err = planRestartShape(st, want); err != nil {
			return ServicePlan{}, err
		}
	}

	tokenFile := st.Token.Path
	p := ServicePlan{
		Op:              OpRotate,
		TokenFile:       tokenFile,
		Listen:          sh.Listen,
		LockPath:        SetupLockPath(st.ConfigHome),
		LastPath:        RestartLastPath(st.ConfigHome),
		Home:            st.Home,
		ConfigHome:      st.ConfigHome,
		ScanTranscripts: want.ScanTranscripts,
		Restart:         sh.Kind,
		reload:          want.Reload,
		Advice:          sh.Advice,
	}
	if st.Agent.Present {
		p.PlistPath = st.Agent.PlistPath
	}
	if st.Record.Seen {
		p.Before.PID, p.Before.Started = st.Record.Record.PID, st.Record.Record.Started
	}
	p.Steps = append([]Step{{
		Kind: StepRotateToken, Action: ActionRotateToken, Path: tokenFile,
		Detail: "replace the token file " + tokenFile + " with a generated token (mode 0600, no backup)",
	}}, sh.Steps...)
	p.Notes = append(notes, sh.Notes...)

	if want.NoRestart {
		// No server is cut, so there is no clause and no restart advice.
		p.Question = "replace the wt-model token (the server is not restarted)"
		p.Notes = append(p.Notes, "the server keeps the old token until it restarts: run wt-model restart")
		listen := st.Agent.Listen
		if listen == "" && st.Record.Seen {
			listen = st.Record.Record.Listen
		}
		if listen != "" {
			p.Listen = listen
			p.Notes = append(p.Notes, "or by hand: "+ServeCommand(listen, tokenFile))
		}
	} else {
		p.Question = serviceQuestion(sh.Clause, "replace the token and restart")
	}
	p.Notes = append(p.Notes,
		"the old token is not kept: no backup is written",
		"running agent sessions hold the old token: relaunch them after the restart",
		"remote clients hold the old token: send the new one with wt-model token copy-to HOST",
	)
	if st.Token.Short {
		p.Advice = append(p.Advice, Advice{Text: "the current token is shorter than 32 characters; rotate replaces it with a generated one"})
	}
	return p, nil
}

// checkRotateTarget judges the token file as a rotate target: what the write
// cannot safely replace is a refusal (fact and way out, "" fact when none);
// what it fixes (a loose, empty or missing file) is a note.
func checkRotateTarget(t TokenFileState) (notes []string, fact, wayOut string) {
	switch {
	case t.Symlink && t.Dangling:
		return nil, fmt.Sprintf("token file %s is a symlink to %s, which does not exist", t.Path, t.LinkTarget),
			"set the token file to a real path or replace the link with a file"
	case t.Symlink && t.LinkLoop:
		return nil, fmt.Sprintf("token file %s is a chain of symlinks that never reaches a file (it loops at %s)", t.Path, t.LinkTarget),
			"set the token file to a real path or replace the link with a file"
	case t.Symlink:
		to := "another path"
		if t.LinkTarget != "" {
			to = t.LinkTarget
		}
		return nil, fmt.Sprintf("token file %s is a symlink to %s; a token written through it lands where the link points", t.Path, to),
			"set the token file to " + to + " or replace the link with a file"
	case t.IsDir:
		return nil, fmt.Sprintf("token file %s is a directory", t.Path), "point the token file at a file"
	case t.NotOwned:
		return nil, fmt.Sprintf("token file %s is owned by another user", t.Path), "take ownership of it or point the token file at another path"
	case t.Exists && t.HasKind && (t.Kind == tokenfile.KindRead || t.Kind == tokenfile.KindStat) && t.Problem != "":
		fact, wayOut = splitProblem(t.Problem)
		return nil, fact, wayOut
	}
	switch {
	case !t.Exists:
		notes = append(notes, "the token file does not exist; this creates it")
	case t.HasKind && t.Kind == tokenfile.KindLoose:
		notes = append(notes, fmt.Sprintf("the token file is mode %04o; the write tightens it to 0600", t.Perm&0o777))
	case t.HasKind && t.Kind == tokenfile.KindEmpty:
		notes = append(notes, "the token file is empty; the write replaces it")
	}
	return notes, "", ""
}
