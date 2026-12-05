package modeleditor

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/ohanaverse/local-ai-setup/wt/internal/editorkit"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelmode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelsetup"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modeview"
	"github.com/ohanaverse/local-ai-setup/wt/internal/themes"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tuilayout"
	"github.com/ohanaverse/local-ai-setup/wt/internal/urlrule"
)

// setupHints are the Setup tab's key hints for the phase showing,
// fullest first. Only keys that act are named (T5), read from the same
// predicates the handlers use: the mode keys once an observation is in and
// nothing is out (the form is inert while busy), down where the chosen mode
// has fields, a and g while a write may run
// (setupWriteBlocked), T while a token rotation may run (setupRotateBlocked),
// s/x/R for local (setupControlBlocked). c and r both
// read the machine again, c to check after a change elsewhere, r to read a
// config.toml repaired by hand.
func (m *model) setupHints() []string {
	st := &m.setup
	switch st.phase {
	case setupEdit:
		return []string{"up/down field · enter next · esc done · ctrl+c quit", "up/down · enter · esc · ctrl+c quit"}
	case setupApplying:
		return []string{"tab next · q quit (after this finishes)", "tab · q quit"}
	case setupMenu:
		return m.setupMenuHints()
	case setupConfirm:
		if st.prompt == promptGateway {
			return []string{"y write · n/esc cancel · ctrl+c quit", "y · n/esc · ctrl+c quit"}
		}
		if st.prompt == promptRotate {
			return []string{"y rotate · n/esc cancel · ctrl+c quit", "y · n/esc · ctrl+c quit"}
		}
		if st.prompt == promptRunUnused {
			return []string{"y run · n/esc cancel · ctrl+c quit", "y · n/esc · ctrl+c quit"}
		}
		if st.prompt == promptReplaceRemote {
			return []string{"y continue · n/esc cancel · ctrl+c quit", "y · n/esc · ctrl+c quit"}
		}
		if st.prompt == promptRemoveAgent {
			return []string{"y remove · n keep · esc cancel · ctrl+c quit", "y · n · esc · ctrl+c quit"}
		}
		return []string{"y apply · n/esc cancel · ctrl+c quit", "y · n/esc · ctrl+c quit"}
	}
	type hint struct{ key, label string }
	var mode, keys, least []hint
	// add names a key in every tier; g is appended to keys alone, so the
	// narrowest tier (a 40-column terminal) leaves it out.
	add := func(h hint) { keys, least = append(keys, h), append(least, h) }
	if st.loaded && !st.busy {
		mode = append(mode, hint{"left/right", "mode"})
		if len(st.visibleFields()) > 0 {
			mode = append(mode, hint{"down", "fields"})
		}
	}
	if m.setupWriteBlocked() == "" {
		add(hint{"a", "apply"})
		// g, the subscription switch (#693), is a write like a.
		keys = append(keys, hint{"g", "gateway"})
	}
	if m.setupRotateBlocked() == "" {
		// T rotates the token the way g is a write: in the first two tiers
		// only, and never while the rotation is blocked.
		keys = append(keys, hint{"T", "rotate token"})
	}
	if m.setupLiteLLMBlocked() == "" {
		add(hint{"k", "key"})
	}
	if m.setupTightenBlocked() == "" {
		add(hint{"t", "tighten"})
	}
	add(hint{"c", "check"})
	add(hint{"r", "re-read"})
	if m.setupControlBlocked() == "" {
		add(hint{"s/x/R", "server"})
	}
	add(hint{"tab", "next"})
	join := func(hs []hint, labels bool) []string {
		var out []string
		for _, h := range hs {
			if labels {
				out = append(out, h.key+" "+h.label)
			} else {
				out = append(out, h.key)
			}
		}
		return out
	}
	full := append(join(mode, true), join(keys, true)...)
	short := append(join(mode, false), join(keys, false)...)
	leastJ := join(least, false)
	return []string{
		strings.Join(append(full, "q quit"), " · "),
		strings.Join(append(short, "q quit"), " · "),
		strings.Join(append(leastJ, "q quit"), " · "),
	}
}

func pairLine(p modelsetup.PairState) editorkit.Line {
	if p.Err != "" {
		return editorkit.Line{Label: "pair", Text: "unreadable: " + editorkit.Scrub(p.Err), Tone: editorkit.ToneBad}
	}
	url := p.URL
	switch {
	case url == "":
		url = "url unset"
	case urlrule.HasUserinfo(url):
		// Observe hands over the placeholder already; a url with an '@'
		// from anywhere else is hidden whole too, since scrub only finds
		// one after "://" (#640).
		url = urlrule.Hidden
	}
	key := "key unset"
	if p.KeySet {
		key = "key set"
	}
	l := editorkit.Line{Label: "pair", Text: "LiteLLM " + editorkit.Scrub(url) + ", " + key, Tone: editorkit.ToneNone}
	if p.URL == "" || !p.KeySet {
		l.Tone = editorkit.ToneWarn
	}
	return l
}

func agentLines(st modelsetup.State) []editorkit.Line {
	a := st.Agent
	var facts []string
	if !a.Present {
		facts = append(facts, "no plist")
	} else {
		facts = append(facts, "present")
		if a.Managed {
			facts = append(facts, "managed by wt")
		} else {
			facts = append(facts, "not managed by wt")
		}
		if a.Job.Loaded {
			facts = append(facts, "loaded")
		} else {
			facts = append(facts, "not loaded")
		}
		if a.Job.Running {
			facts = append(facts, fmt.Sprintf("running (pid %d)", a.Job.PID))
		} else {
			facts = append(facts, "not running")
		}
	}
	label := a.ServeLabel()
	if a.LabelRefused {
		// The refused label falls back to nothing: the row must not name the
		// real agent as the one in use (#796).
		label, facts = "("+modelsetup.LabelEnv+" refused)", []string{"nothing read or touched"}
	}
	lines := []editorkit.Line{{Label: "agent", Text: label + ": " + strings.Join(facts, ", "), Tone: editorkit.ToneNone}}
	if a.Err != "" {
		lines = append(lines, editorkit.Line{Label: "", Text: "problem: " + editorkit.Scrub(a.Err), Tone: editorkit.ToneBad})
	}
	if a.Redirect != "" {
		// Start, stop and restart here act on the real agent too (#796).
		lines = append(lines, editorkit.Line{Label: "", Text: editorkit.Scrub(a.Redirect) + ", but this is the real agent: set " +
			modelsetup.LabelEnv + " for a scratch one", Tone: editorkit.ToneWarn})
	}
	if l := st.Listener; l.PID != 0 && !l.Ours {
		lines = append(lines, editorkit.Line{Label: "", Text: fmt.Sprintf("port %d is held by pid %d, not the agent", l.Port, l.PID), Tone: editorkit.ToneWarn})
	}
	return lines
}

// checkWord is a LiteLLM check's status as a word, and its tone.
func checkWord(c modelsetup.Check) (string, editorkit.Tone) {
	switch c.Status {
	case modelsetup.CheckOK:
		return "ok", editorkit.ToneNone
	case modelsetup.CheckWarn:
		return "warning", editorkit.ToneWarn
	case modelsetup.CheckFail:
		return "problem", editorkit.ToneBad
	}
	return "skipped", editorkit.ToneDim
}

func litellmLines(st modelsetup.State) []editorkit.Line {
	l := st.LiteLLM
	if !l.Checked {
		if st.Resolution.Mode != modelmode.ModeLocal {
			return []editorkit.Line{{Label: "litellm", Text: "checked in local mode only", Tone: editorkit.ToneDim}}
		}
		return []editorkit.Line{{Label: "litellm", Text: "not checked", Tone: editorkit.ToneDim}}
	}
	checks := []struct {
		name string
		c    modelsetup.Check
	}{
		{"reachable", l.Reachable}, {"database", l.Database}, {"key", l.KeyAccepted},
		{"routes", l.RoutesInSync}, {"restart", l.RestartOwed}, {"port", l.PortMatches}, {"plist mode", l.PlistMode},
	}
	var lines []editorkit.Line
	for i, ch := range checks {
		word, tn := checkWord(ch.c)
		text := ch.name + " " + word
		if ch.c.Detail != "" {
			text += ": " + editorkit.Scrub(ch.c.Detail)
		}
		label := ""
		if i == 0 {
			label = "litellm"
		}
		lines = append(lines, editorkit.Line{Label: label, Text: text, Tone: tn})
	}
	// What the checks cannot see, said rather than guessed (the spec's
	// "LiteLLM: scope and guide").
	return append(lines, editorkit.Line{Label: "", Text: "the salt key and provider keys are not checked", Tone: editorkit.ToneDim})
}

// gatewayRestartAfter is the restart advice in the gateway row: R only in
// local mode, where that key works.
func gatewayRestartAfter(mode modelmode.Mode) string {
	if mode == modelmode.ModeLocal {
		return "restart serve after (R, or wt-model restart)"
	}
	return "restart serve after (wt-model restart on the host)"
}

// gatewayRestartPrompt is the parenthesis of the g prompt.
func gatewayRestartPrompt(mode modelmode.Mode) string {
	if mode == modelmode.ModeLocal {
		return "R here, or wt-model restart"
	}
	return "wt-model restart on the host; R works only in local mode"
}

// gatewayLine is the status row of the home's [gateway] subscription switch
// (#693): what the next serve start will use, and the command that changes it.
func gatewayLine(g modelsetup.GatewayState, mode modelmode.Mode) editorkit.Line {
	onoff := "off"
	if g.SubscriptionPassthrough {
		onoff = "on"
	}
	if g.Err != "" {
		return editorkit.Line{Label: "gateway", Text: "subscription passthrough read as " + onoff + ": " + editorkit.Scrub(g.Err), Tone: editorkit.ToneWarn}
	}
	return editorkit.Line{Label: "gateway", Text: "subscription passthrough " + onoff + " in config.toml; press g to turn it on or off (or `wt-model gateway subscription on|off`); " + gatewayRestartAfter(mode), Tone: editorkit.ToneNone}
}

// setupStatusLines is the status block: the effective mode and where it
// came from (with remoteElsewhere under it when that is remote), the url,
// the token file, the pair, the agent, the server check, the LiteLLM checks,
// the env-override line and the problems. restartKey is whether R acts now
// (the token row says "press R" only then).
func setupStatusLines(st modelsetup.State, home string, restartKey bool) []editorkit.Line {
	lines := []editorkit.Line{modeview.ModeLine(st.State)}
	if st.Resolution.Mode == modelmode.ModeRemote {
		lines = append(lines, editorkit.Line{Label: "", Text: remoteElsewhere, Tone: editorkit.ToneDim})
	}
	lines = append(lines, modeview.URLLine(st.State))
	pair := pairLine(st.Pair)
	if st.Config.ParseErr != "" {
		pair = editorkit.Line{Label: "pair", Text: "not read", Tone: editorkit.ToneDim}
	}
	lines = append(lines, modeview.TokenLine(st.State, home))
	if l, ok := tokenCheckLine(st.TokenCheck, restartKey); ok {
		lines = append(lines, l)
	}
	lines = append(lines, pair)
	lines = append(lines, agentLines(st)...)
	lines = append(lines, modeview.ServerCheckLine(st.State))
	lines = append(lines, litellmLines(st)...)
	lines = append(lines, gatewayLine(st.Gateway, st.Resolution.Mode))
	lines = append(lines, plistModeLines(st, home)...)
	if env, ok := modeview.EnvLine(st.State); ok {
		lines = append(lines, env)
	}
	return append(lines, modeview.ProblemLines(st.State)...)
}

// tokenCheckLine continues the token group with whether the server holds the
// token file's token: nothing when the check was not made or the server did
// not answer (the server-check row says why). Only the fingerprint shows.
func tokenCheckLine(tc modelsetup.TokenCheck, restartKey bool) (editorkit.Line, bool) {
	if !tc.Checked {
		return editorkit.Line{}, false
	}
	head := "ok (" + tc.Fingerprint + "); "
	switch tc.Holds {
	case modelsetup.HoldsYes:
		return editorkit.Line{Text: head + "server holds it", Tone: editorkit.ToneNone}, true
	case modelsetup.HoldsNo:
		if restartKey {
			return editorkit.Line{Text: head + "restart needed (press R)", Tone: editorkit.ToneWarn}, true
		}
		return editorkit.Line{Text: head + "server does not hold it", Tone: editorkit.ToneWarn}, true
	}
	return editorkit.Line{}, false
}

// remotePointerNote is the mirror of the Mode tab's local pointer note
// (sessioneditor.localPointerNote): remote is not one of the modes set up
// here, so the choice names where it is chosen.
const remotePointerNote = "run `wt config` (Mode tab) to use a server elsewhere (remote)"

// modeChoice is the mode choice: (x) on the chosen one, (-) on local where
// it cannot be set up, and under it the note that remote is `wt config`'s.
func (m *model) modeChoice() (radios []string, notes [][]string) {
	st := &m.setup
	var opts []string
	for _, mode := range setupModes {
		mark := "( )"
		switch {
		case !st.modeAllowed(mode):
			mark = "(-)"
		case mode == st.want.Mode:
			mark = "(x)"
		}
		opts = append(opts, mark+" "+string(mode))
	}
	lines := editorkit.ChoiceLines("choose", opts, m.width)
	notes = append(notes, editorkit.RenderLine(editorkit.Line{Text: remotePointerNote}, m.width))
	if modelmode.ConfigMode(st.state.State) == modelmode.ModeRemote && st.want.Mode != "" {
		// NA: applying either choice here replaces remote's stored url and token.
		notes = append(notes, editorkit.RenderLine(editorkit.Line{Text: fmt.Sprintf("config.toml says remote: applying %s replaces its url and token", st.want.Mode)}, m.width))
	}
	if mode := modelmode.ConfigMode(st.state.State); (mode == modelmode.ModeRemote || mode == modelmode.ModeNative) &&
		(st.state.Agent.Job.Running || st.state.Agent.Job.Loaded) {
		// NB: the local server runs but no session uses it; x stops it.
		notes = append(notes, editorkit.RenderLine(editorkit.Line{Text: fmt.Sprintf("the local server runs but %s is in effect: nothing uses it. next: press x to stop it (choose local first), or apply native here to remove it", mode)}, m.width))
	}
	if !st.state.Platform.OK {
		why := "local needs launchd (macOS)"
		if st.state.Platform.Reason != "" {
			why += ": " + st.state.Platform.Reason
		}
		notes = append(notes, editorkit.RenderLine(editorkit.Line{Text: why}, m.width))
		if st.want.Mode == modelmode.ModeLocal {
			// No option is marked: say why rather than leave the choice blank.
			notes = append(notes, editorkit.RenderLine(editorkit.Line{Text: "local is set but cannot run here; choose native"}, m.width))
		}
	}
	return lines, notes
}

// setupFieldLines are the chosen mode's fields, one line each: the label
// (marked "> " while being edited) and the input. The master key is drawn
// by its input masked.
func (m *model) setupFieldLines() []string {
	st := &m.setup
	var lines []string
	for _, f := range st.visibleFields() {
		label := setupFieldLabels[f]
		if st.phase == setupEdit && st.field == f {
			label = "> " + label
		}
		view := st.fields[f].View()
		lines = append(lines, tuilayout.PadRunes(label, editorkit.LabelW)+view)
	}
	return lines
}

// statusDropOrder is the order a terminal too short gives up status rows:
// first entry first. The mode and the server are the last to go.
var statusDropOrder = []string{"gateway", "litellm", "agent", "env", "pair", "token", "url", "problems", "server", "mode"}

// setupBody is the tab's body under the tab bar, in at most room lines: a
// status line, the parse error, the status block and the mode choice, styled.
// The mode choice (with the fields) and the status text are kept whole; when
// the rest does not fit, status rows go whole, lowest priority first
// (statusDropOrder), and one marker at the end of the block counts them.
// If that is still too tall the blank lines go, then the middle of the
// banner and status text.
func (m *model) setupBody(room int) string {
	styles := editorkit.Styles(m.theme)
	var head []string
	if s := m.setup.status; s != "" {
		head = append(head, strings.Split(editorkit.WrapText(s, m.width), "\n")...)
	}
	if m.quitPending && m.setup.writing {
		head = append(head, strings.Split(editorkit.WrapText("wt-model quits once this has finished", m.width), "\n")...)
	}
	if !m.setup.loaded {
		return strings.Join(append(head, "", editorkit.WrapText("reading the model server's state", m.width)), "\n")
	}
	st := m.setup.state
	if st.Config.ParseErr != "" {
		// The path breaks only after a slash, so wrapping never splits a name.
		lines := []string{"config.toml does not parse:"}
		lines = append(lines, editorkit.BreakPath(editorkit.HomePath(st.Config.Path, st.Host.Home, m.home), m.width)...)
		lines = append(lines, strings.Split(editorkit.WrapText(editorkit.Scrub(st.Config.ParseErr), m.width), "\n")...)
		lines = append(lines, "fix the file, then press r")
		for _, l := range lines {
			head = append(head, styles[editorkit.ToneBad].Render(l))
		}
	}
	groups := editorkit.Groups(setupStatusLines(st, m.home, m.setupControlBlocked() == ""), m.width, styles)
	radios, notes := m.modeChoice()
	var fieldLines []string
	if fields := m.setupFieldLines(); len(fields) > 0 {
		fieldLines = append([]string{""}, fields...)
	}
	dim := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenDim))

	b := editorkit.Body{Head: head, Groups: groups, Choice: radios, Notes: notes, Fields: fieldLines}
	return strings.Join(editorkit.FitBody(b, room, statusDropOrder, dim), "\n")
}

// setupTabView renders the Setup tab: the tab bar, a blank line, the
// body and the hint line on the terminal's last line (L3). A body too tall
// for the terminal gives up status rows, whole and lowest priority first,
// behind a marker at the end of the block that counts them (see setupBody);
// the mode choice and the hints always stay. Before the first WindowSizeMsg it
// is the tab bar alone.
func (m *model) setupTabView() string {
	bar := tabBar(m.theme, TabSetup)
	if m.width <= 0 || m.height <= 0 {
		return bar
	}
	dim := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenDim))
	switch {
	case m.setup.phase == setupConfirm:
		return m.setupPromptView(bar, dim)
	case m.setup.phase == setupMenu:
		return m.setupMenuView(bar, dim)
	case m.setup.result != nil && m.setup.phase == setupView:
		return m.setupResultView(bar, dim)
	}
	// The bar, the blank line under it and the hint line are not the body's.
	body := "\n" + m.setupBody(m.height-lipgloss.Height(bar)-2)
	// Blank filler pins the hints to the last line when the body fits.
	if fill := m.height - lipgloss.Height(bar) - lipgloss.Height(body) - 1; fill > 0 {
		body += strings.Repeat("\n", fill)
	}
	return tuilayout.MessageAlone(bar, body, editorkit.FitHints(m.width, m.setupHints()), m.width, m.height, dim)
}

// setupPromptView is the confirm phase: what the question is about, then
// the question on the line above the hints. A text too tall for the terminal
// loses lines from its middle (L4); the question is last, so it stays.
func (m *model) setupPromptView(bar string, dim lipgloss.Style) string {
	st := &m.setup
	var text, question string
	switch st.prompt {
	case promptRunUnused:
		q := "Start it anyway? [y/N]"
		if st.control == modelsetup.ControlRestart {
			q = "Restart it anyway? [y/N]"
		}
		text = fmt.Sprintf("the mode is %s: no session uses the local server. next: stop it with x when done, or make the mode local on `wt config`'s Mode tab.", modelmode.ConfigMode(st.state.State))
		return editorkit.PromptView(bar, text, q, m.setupHints(), m.width, m.height, dim)
	case promptGateway:
		word := "on"
		if !st.gatewayOn {
			word = "off"
		}
		text = "this writes [gateway] subscription_passthrough in the wt-model home's config.toml (a backup is made). serve reads it once, at start: restart it afterwards (" + gatewayRestartPrompt(st.want.Mode) + ")."
		return editorkit.PromptView(bar, text, "Turn subscription passthrough "+word+"? [y/N]", m.setupHints(), m.width, m.height, dim)
	case promptRotate:
		return editorkit.PlanPromptView(bar, st.rotateText, st.rotate.Question+" [y/N]", m.setupHints(), m.width, m.height, dim)
	case promptReplaceRemote:
		text = fmt.Sprintf("config.toml says remote: applying %s replaces its url and token. next: to use that server again, set remote on `wt config`'s Mode tab.", st.planWant.Mode)
		question = "Continue? [y/N]"
		return editorkit.PromptView(bar, text, question, m.setupHints(), m.width, m.height, dim)
	case promptRemoveAgent:
		a := st.state.Agent
		where := a.PlistPath
		if a.Job.Running {
			where += " (running)"
		}
		text = "Leaving local: wt's LaunchAgent " + where + " is installed. n keeps it installed; the token file and the LiteLLM pair are kept either way."
		question = "Remove the LaunchAgent? [y/N]"
	default:
		top, rest := pinPlanWarnings(bar, st.planText, len(st.plan.Warnings), m.width)
		return editorkit.PlanPromptView(top, rest, "Apply this plan? [y/N]", m.setupHints(), m.width, m.height, dim)
	}
	return editorkit.PromptView(bar, text, question, m.setupHints(), m.width, m.height, dim)
}

// pinPlanWarnings moves a plan's leading "warning: " lines (n of them, the
// plan's Warnings, which modelsetup.Plan.Format puts first) out of the text
// and under the tab bar, wrapped: a plan too tall for the terminal loses
// lines from its middle (L4) and could cut a warning at its head, while the
// bar's block is kept whole down to a terminal too short for it and the
// question both (about 16 rows at 80 columns for the non-loopback warning).
// A text whose first n lines are not all warnings is left as it is.
func pinPlanWarnings(bar, planText string, n, width int) (top, rest string) {
	if n == 0 {
		return bar, planText
	}
	lines := strings.SplitN(planText, "\n", n+1)
	if len(lines) != n+1 {
		return bar, planText
	}
	for _, l := range lines[:n] {
		if !strings.HasPrefix(l, "warning: ") {
			return bar, planText
		}
	}
	return bar + "\n\n" + editorkit.WrapText(strings.Join(lines[:n], "\n"), width), lines[n]
}
