package modeleditor

import (
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/editorkit"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelmode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelsetup"
)

// TestSetupAgentLinesNameTheActiveLabel pins the Setup tab's agent rows under
// #796's label seam: the row names the label the run acts on (a
// WT_MODEL_LABEL scratch label, else the default), and a redirected HOME with
// the default label adds one warning row naming WT_MODEL_LABEL. It matters
// because the tab's start, stop and restart keys act on that label with no
// plan to read first. Under a refused WT_MODEL_LABEL the row says so in place
// of a label: naming the default there would present the real agent as the
// one in use.
func TestSetupAgentLinesNameTheActiveLabel(t *testing.T) {
	text := func(ls []editorkit.Line) string {
		var b strings.Builder
		for _, l := range ls {
			b.WriteString(l.Text + "\n")
		}
		return b.String()
	}
	st := modelsetup.State{Agent: modelsetup.AgentState{Present: true}}
	if got := text(agentLines(st)); !strings.HasPrefix(got, modelsetup.AgentLabel+": ") || strings.Contains(got, modelsetup.LabelEnv) {
		t.Errorf("default label rows:\n%s", got)
	}
	st.Agent.Label = "local.wt-model.scratch"
	if got := text(agentLines(st)); !strings.HasPrefix(got, "local.wt-model.scratch: ") {
		t.Errorf("scratch label rows:\n%s", got)
	}
	st.Agent.Label = ""
	st.Agent.Redirect = "HOME is /tmp/scratch, not this user's home /Users/dev"
	ls := agentLines(st)
	last := ls[len(ls)-1]
	if last.Tone != editorkit.ToneWarn || !strings.Contains(last.Text, "HOME is /tmp/scratch") || !strings.Contains(last.Text, modelsetup.LabelEnv) {
		t.Errorf("redirect row = %+v, want a warning naming HOME and %s", last, modelsetup.LabelEnv)
	}

	// A refused label: the row names the refusal, never the real label.
	st = modelsetup.State{Agent: modelsetup.AgentState{LabelRefused: true, Err: "WT_MODEL_LABEL=\"x\" is refused: it is empty"}}
	ls = agentLines(st)
	if got := ls[0].Text; !strings.HasPrefix(got, "("+modelsetup.LabelEnv+" refused)") || strings.Contains(got, modelsetup.AgentLabel) {
		t.Errorf("refused label row = %q, want it to say %s was refused and not name %s", got, modelsetup.LabelEnv, modelsetup.AgentLabel)
	}
	if len(ls) < 2 || ls[1].Tone != editorkit.ToneBad || !strings.Contains(ls[1].Text, "is refused") {
		t.Errorf("refused label rows = %+v, want the problem row kept", ls)
	}
}

// TestSetupTabControlKeysSayWhyUnderARefusedLabel pins that s, x, R and T, under
// a WT_MODEL_LABEL the engine refused, show the refusal's own text (the
// platform row's reason, which names the variable and the way out) in the
// status line, whatever the chosen mode, and call nothing: not the generic
// "cannot run here" or "choose local first" line, which would hide why. It
// matters because with no plan to read first, the key's answer is the user's
// only explanation.
func TestSetupTabControlKeysSayWhyUnderARefusedLabel(t *testing.T) {
	const reason = `WT_MODEL_LABEL="" is refused: it is empty; unset it, or name a scratch label such as local.wt-model.scratch`
	for _, native := range []bool{false, true} {
		st := fullState()
		st.Platform = modelsetup.Platform{Reason: reason}
		st.Agent = modelsetup.AgentState{LabelRefused: true, Err: reason}
		sm := &setupMachine{states: []modelsetup.State{st}}
		for _, k := range []string{"s", "x", "R", "T"} {
			m := setupEditor(t, sm, 140, 40)
			if native {
				m.setup.want.Mode = modelmode.ModeNative
			}
			m = keys(t, m, k)
			if got := m.setup.status; !strings.Contains(got, reason) || strings.Contains(got, "cannot run here") || strings.Contains(got, "choose local first") {
				t.Errorf("native=%t key %s: status %q, want the refusal text alone", native, k, got)
			}
			if m.setup.phase != setupView || m.setup.busy {
				t.Errorf("native=%t key %s: phase %v busy %t, want nothing started", native, k, m.setup.phase, m.setup.busy)
			}
		}
	}
}
