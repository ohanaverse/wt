package modeleditor

import (
	"fmt"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/ohanaverse/wt/internal/editorkit"
	"github.com/ohanaverse/wt/internal/modelmode"
	"github.com/ohanaverse/wt/internal/modelsetup"
	"github.com/ohanaverse/wt/internal/themes"
	"github.com/ohanaverse/wt/internal/tuilayout"
)

// litellmSetupPage is the LiteLLM setup page the menu's reasons point at.
const litellmSetupPage = "https://github.com/ohanaverse/wt/blob/main/docs/litellm-setup.md"

// menuOption is one choice of the LiteLLM key menu.
type menuOption struct {
	action modelsetup.LiteLLMAction
	label  string
}

// plistLoose is true for a LiteLLM plist that exists and is readable by
// group or others.
func plistLoose(p modelsetup.LiteLLMPlistState) bool {
	return p.Present && p.Mode.Perm()&0o077 != 0
}

// setupLiteLLMMenu is what the k menu offers for a state, and the reasons
// for what it does not (each a line of its own). probeSkipped says the
// observation skipped the LiteLLM probe, so its binary and port are unknown,
// not absent. It reads State only: the
// rules mirror modelsetup.BuildPlan's refusals so the menu never offers an
// action the plan would refuse for a reason the observation already shows;
// a refusal for anything else still arrives as the plan's own text.
func setupLiteLLMMenu(s modelsetup.State, probeSkipped bool) (opts []menuOption, reasons []string) {
	p, inst := s.LiteLLMPlist, s.LiteLLMInstall
	where := p.Path
	if where == "" {
		where = "the LiteLLM plist"
	}
	if p.Present && p.HasMasterKey {
		opts = append(opts, menuOption{modelsetup.LiteLLMUseExistingKey, "use the plist's key"})
	}
	switch {
	case !p.Present:
	case p.Binary:
		reasons = append(reasons, "a new key is not offered: "+where+" is a binary property list; run `plutil -convert xml1 "+where+"`, then press r ("+litellmSetupPage+")")
	case p.Err != "":
		reasons = append(reasons, "a new key is not offered: "+where+" cannot be read as an XML plist ("+litellmSetupPage+")")
	case !p.HasMasterKey:
		reasons = append(reasons, "a new key is not offered: "+where+" has no LITELLM_MASTER_KEY to replace ("+litellmSetupPage+")")
	case p.HasDatabaseURL && !p.HasSaltKey:
		reasons = append(reasons, "a new key is not offered: "+where+" sets DATABASE_URL but no LITELLM_SALT_KEY, so a new master key could make LiteLLM's stored credentials unreadable; first set LITELLM_SALT_KEY to the current master key ("+litellmSetupPage+")")
	default:
		opts = append(opts, menuOption{modelsetup.LiteLLMRotateKey, "generate a new key"})
	}
	if p.Present && p.NoHost && !p.ShellWrapped && !p.Binary && p.Err == "" {
		opts = append(opts, menuOption{modelsetup.LiteLLMBindLoopback, "bind LiteLLM to 127.0.0.1 (add --host)"})
	}
	if p.Present {
		return opts, reasons
	}
	var why []string
	switch {
	case probeSkipped:
		// The read shown never looked for the binary or at the port.
		why = append(why, "the LiteLLM probe was not run; press r, then k again")
	case inst.Binary == "":
		why = append(why, "no litellm binary was found, and wt never installs LiteLLM")
	}
	if !inst.ConfigExists {
		why = append(why, "LiteLLM's config.yaml "+orNoneWord(inst.ConfigPath)+" does not exist, and wt never writes a first one")
	}
	port := inst.Port
	if port == 0 {
		port = modelsetup.DefaultLiteLLMPort
	}
	switch {
	case probeSkipped:
	case !inst.ListenerChecked:
		why = append(why, "port "+strconv.Itoa(port)+" was not checked; press r, then k again")
	case inst.ListenerPID != 0:
		why = append(why, fmt.Sprintf("port %d is in use by pid %d, so a new agent could not listen there", port, inst.ListenerPID))
	}
	if len(why) == 0 {
		return append(opts, menuOption{modelsetup.LiteLLMCreate, "create the LiteLLM agent"}), reasons
	}
	return opts, append(reasons, "create is not offered: "+strings.Join(why, "; ")+" ("+litellmSetupPage+")")
}

func orNoneWord(s string) string {
	if s == "" {
		return "(no path)"
	}
	return s
}

// setupLiteLLMBlocked is why k and t do nothing now, or "": a write is
// blocked, or the choice is not local.
func (m *model) setupLiteLLMBlocked() string {
	if why := m.setupWriteBlocked(); why != "" {
		return why
	}
	st := &m.setup
	switch {
	case st.want.Mode != modelmode.ModeLocal:
		return "k and t change the LiteLLM setup of local mode: choose local first; nothing was changed"
	case !st.state.Platform.OK:
		return "the local model server cannot run here, so k and t do nothing; nothing was changed"
	}
	return ""
}

// setupTightenBlocked is why t does nothing now, or "".
func (m *model) setupTightenBlocked() string {
	if why := m.setupLiteLLMBlocked(); why != "" {
		return why
	}
	if !plistLoose(m.setup.state.LiteLLMPlist) {
		return "the LiteLLM plist is not looser than 0600, or there is none; nothing was changed"
	}
	return ""
}

// openSetupMenu is k.
func (m *model) openSetupMenu() {
	st := &m.setup
	if why := m.setupLiteLLMBlocked(); why != "" {
		st.status = why
		return
	}
	st.phase, st.menuAt = setupMenu, 0
}

// updateSetupMenu takes keys while the menu shows: up and down move, enter
// chooses (through the same read, plan and confirm as a), esc closes it.
func (m *model) updateSetupMenu(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	st := &m.setup
	opts, _ := setupLiteLLMMenu(st.state, st.probeSkipped)
	switch key.String() {
	case "ctrl+c":
		return m.quit()
	case "esc":
		st.phase, st.status = setupView, "no LiteLLM change chosen; nothing was changed"
	case "up":
		if st.menuAt > 0 {
			st.menuAt--
		}
	case "down":
		if st.menuAt < len(opts)-1 {
			st.menuAt++
		}
	case "enter":
		if st.menuAt >= len(opts) {
			return m, nil
		}
		st.phase = setupView
		return m, m.startSetupPlanWith(opts[st.menuAt].action)
	}
	return m, nil
}

// setupMenuHints are the menu's hints: only keys that act.
func (m *model) setupMenuHints() []string {
	opts, _ := setupLiteLLMMenu(m.setup.state, m.setup.probeSkipped)
	if len(opts) == 0 {
		return []string{"esc back · ctrl+c quit", "esc · ctrl+c quit"}
	}
	return []string{"up/down choose · enter select · esc back · ctrl+c quit", "up/down · enter · esc · ctrl+c quit"}
}

// setupMenuView draws the menu: the title and the options always, then the
// reasons as dim lines as far as they fit, behind a marker for the rest.
func (m *model) setupMenuView(bar string, dim lipgloss.Style) string {
	opts, reasons := setupLiteLLMMenu(m.setup.state, m.setup.probeSkipped)
	lines := []string{"", "LiteLLM master key"}
	if len(opts) == 0 {
		lines = append(lines, "nothing can be done here:")
	}
	for i, o := range opts {
		mark := "  "
		if i == m.setup.menuAt {
			mark = "> "
		}
		lines = append(lines, mark+o.label)
	}
	var rl []string
	for _, r := range reasons {
		for _, l := range strings.Split(editorkit.WrapText(editorkit.Scrub(r), m.width), "\n") {
			rl = append(rl, dim.Render(l))
		}
	}
	room := m.height - lipgloss.Height(bar) - 1
	if free := room - len(lines); len(rl) > free {
		keep := max(free-1, 0)
		rl = append(rl[:keep], dim.Render(fmt.Sprintf("... %d lines not shown ...", len(rl)-keep)))
		if free < 1 {
			rl = nil
		}
	}
	return tuilayout.MessageAlone(bar, strings.Join(append(lines, rl...), "\n"), editorkit.FitHints(m.width, m.setupMenuHints()), m.width, m.height, dim)
}

// plistModeLines is the status block's warning for a LiteLLM plist that is
// readable by others: the word warning, the mode, and the fix.
func plistModeLines(st modelsetup.State, home string) []editorkit.Line {
	p := st.LiteLLMPlist
	if !plistLoose(p) {
		return nil
	}
	return []editorkit.Line{{Label: "", Text: fmt.Sprintf("warning: plist mode %04o is readable by others: tighten to 0600 (chmod 600 %s)",
		p.Mode.Perm(), editorkit.HomePath(p.Path, st.Host.Home, home)), Tone: editorkit.ToneWarn}}
}

// plistHostLines is the status block's warning for a wt LiteLLM plist with no
// --host: LiteLLM then listens on every interface. The fix is the k menu.
func plistHostLines(st modelsetup.State, home string) []editorkit.Line {
	p := st.LiteLLMPlist
	if !p.Present || !p.NoHost {
		return nil
	}
	return []editorkit.Line{{Label: "", Text: fmt.Sprintf("warning: %s has no --host, so LiteLLM listens on every network interface: press k and choose \"bind LiteLLM to 127.0.0.1\"",
		editorkit.HomePath(p.Path, st.Host.Home, home)), Tone: editorkit.ToneWarn}}
}

// updateSetupResult takes keys while the result screen shows: up and down
// scroll, esc and enter leave it; q, ctrl+c and tab work as ever. Every other
// key is eaten, c and r included: a check or re-read would replace the
// status, and the Recovery commands and notes of a failed apply could not be
// shown again. Reports whether the key was handled here.
func (m *model) updateSetupResult(key string) bool {
	st := &m.setup
	dim := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenDim))
	warn := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenWarning))
	handled, done := st.result.Key(key, m.width, m.height, lipgloss.Height(m.tabBar(TabSetup)), warn, dim)
	if done {
		st.result = nil
	}
	return handled
}

// setupResultView draws the result screen.
func (m *model) setupResultView(bar string, dim lipgloss.Style) string {
	warn := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenWarning))
	return m.setup.result.View(bar, m.setupResultHints, m.width, m.height, warn, dim)
}

// setupResultHints are the result screen's hints.
func (m *model) setupResultHints(scrolls bool) []string {
	scroll, short := "", ""
	if scrolls {
		scroll, short = "up/down scroll · ", "up/down · "
	}
	return []string{scroll + "esc/enter done · tab next · q quit", short + "esc/enter · tab · q quit", "esc · q quit"}
}
