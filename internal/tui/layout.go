package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/lipgloss"
	"github.com/ohanaverse/local-ai-setup/wt/internal/catalog"
	"github.com/ohanaverse/local-ai-setup/wt/internal/themes"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tuilayout"
)

// How a list-backed screen is fitted to the terminal is internal/tuilayout's
// to say (it is shared with `wt config`): a screen describes the lines around
// its list as a listFrame, the same function its View renders with, and fitTo
// measures that frame for the list's size. This file holds the launcher's own
// frames, and the names its code and tests have always used for the shared
// helpers.

// listFrame renders a screen around its list's view (tuilayout.ListFrame).
type listFrame = tuilayout.ListFrame

func clip(s string, width int) string { return tuilayout.Clip(s, width) }

// slotLine is the slots part of the line under the model table while a
// slot-profile row is highlighted (profileModeLine puts the profile's window
// in front of it); it takes the mode line's place and adds no line to the
// frame.
// A blocked row shows its reason, or short (its one-line form,
// modelItem.blockedShort) when the reason is too wide, cut with an ellipsis
// when even that is.
// Any other row lists the slots the profile fills, the slot the session works
// on first and marked "*" (a default that is an alias, such as claude's
// opusplan, leads the line by name, as an entry of its own), the rest in the
// agent's declared order, each with its model's
// provider-side name and, when the scorer rates that model, its score
// (scoreView.short: "opus* glm-5.3:cloud S44"; shorts, by slot). Entries are shown whole or not
// at all, as the mode line's price is (modeLine): the longest run of leading
// entries that fits width is shown and the rest are counted as "+N more".
// For each run the entries are tried with their scores first and then without,
// so the scores go before a slot does. It is "" when not even the count fits.
// A width that is not positive cuts nothing.
func slotLine(p *catalog.ProfileRow, shorts map[string]string, width int, short string) string {
	if p == nil {
		return ""
	}
	if p.Verdict == catalog.ActionBlock {
		// As remoteModeLine: the whole reason while it fits, else its
		// one-line form (#699).
		if short == "" || width <= 0 || lipgloss.Width(p.Reason) <= width {
			return cutLines(p.Reason, width)
		}
		return cutLines(short, width)
	}
	const sep = " · "
	def := p.Check.RestSlot()
	slots := p.Check.FilledOrder()
	// A default that is an alias (claude's opusplan) leads the line, named,
	// ahead of the slot the session works on.
	var plain, rated []string
	if p.Check.Profile.Default != def {
		plain = append(plain, p.Check.Profile.Default)
		rated = append(rated, p.Check.Profile.Default)
	}
	anyRated := false
	for _, s := range slots {
		label := s
		if s == def {
			label += "*"
		}
		entry := label + " " + p.Models[s].ModelName
		plain = append(plain, entry)
		if short := shorts[s]; short != "" {
			entry += " " + short
			anyRated = true
		}
		rated = append(rated, entry)
	}
	variants := [][]string{rated}
	if anyRated {
		variants = append(variants, plain)
	}
	for shown := len(plain); shown >= 0; shown-- {
		for _, entries := range variants {
			parts := append([]string(nil), entries[:shown]...)
			if rest := len(entries) - shown; rest > 0 {
				parts = append(parts, fmt.Sprintf("+%d more", rest))
			}
			line := strings.Join(parts, sep)
			if width <= 0 || lipgloss.Width(line) <= width {
				return line
			}
		}
	}
	return ""
}

// modeSep separates the parts of the line under the table (remoteModeLine,
// profileModeLine).
const modeSep = "   "

// profileModeLine is the line under the table for a highlighted slot-profile
// row: its window (modelItem.window, "ctx 1M (profile override)"), then its
// slots (slotLine) in the room left, so the profile's window is named even
// where the CTX column is not drawn. The whole note is tried first, then the
// short one (modelItem.windowShort, "ctx 1M"); when not even the slots' "+N
// more" fits beside either, the slot line alone. A blocked profile, or one
// with no known window, shows the slot line alone (its reason, for a blocked
// one). Kept outside slotLine so that its signature and callers stay as they
// are.
func profileModeLine(it *modelItem, width int) string {
	alone := slotLine(it.profile, it.slotTiers, width, it.blockedShort)
	if it.window == "" || it.profile.Verdict == catalog.ActionBlock {
		return alone
	}
	if width <= 0 {
		return it.window + modeSep + alone
	}
	for _, w := range []string{it.window, it.windowShort} {
		room := width - lipgloss.Width(w) - lipgloss.Width(modeSep)
		if w == "" || room <= 0 {
			continue
		}
		if slots := slotLine(it.profile, it.slotTiers, room, it.blockedShort); slots != "" {
			return w + modeSep + slots
		}
	}
	return alone
}

func listExtent(l list.Model, avail int) (width, floor int) { return tuilayout.ListExtent(l, avail) }

func fitList(height, minList int, frames ...listFrame) (listFrame, int) {
	return tuilayout.FitList(height, minList, frames...)
}

func frameSides(frame listFrame) int { return tuilayout.FrameSides(frame) }

func fitTo(l *list.Model, termWidth, termHeight int, frames ...listFrame) {
	tuilayout.FitTo(l, termWidth, termHeight, frames...)
}

func drawnFrame(l *list.Model, termHeight int, frames ...listFrame) listFrame {
	return tuilayout.DrawnFrame(l, termHeight, frames...)
}

// pickerPadX is the model picker's horizontal padding on each side. It is
// what frameSides measures beside the table and what modelFrames clips its own
// text to, so the two must be the same number: a frame wider than the columns
// its text was clipped to pushes the list's last columns off the edge.
const pickerPadX = 2

// modelFrames are the model picker's layouts: the agent/tag header above the
// table, the mode line and key hints below it, a status line on top when one
// is set, and a one-line margin above and below.
//
// A terminal too short for all of it loses, in this order: the top and bottom
// margin (blank lines, so nothing is lost); then the agent/tag header; then
// the mode line and key hints under the table. The header goes before the
// status line because it repeats a choice the user just made, while a status
// is news — a failed start, a route warning — that exists nowhere else on
// screen. The footer goes last of the three, and in practice only when the
// list's full help (`?`) is open on a short terminal — the expanded help
// needs about twelve lines by itself and shows the keys anyway — or on a
// terminal of fewer than nine lines. The table and the status line are never
// given up by choice; see tuilayout.FitList for what happens when even that is
// too much.
func (m *model) modelFrames() []listFrame {
	// The columns left between the picker's side padding: its own text is
	// clipped to them, and the table is sized to them (frameSides measures
	// this padding back off the frame). Derived from pickerPadX, never a
	// literal, so the two cannot drift apart.
	inner := m.width - 2*pickerPadX
	build := func(margin, withHeader, withFooter bool) listFrame {
		return func(listView string) string {
			pad := lipgloss.NewStyle().Padding(0, pickerPadX)
			if margin {
				pad = lipgloss.NewStyle().Padding(1, pickerPadX)
			}
			headerStyle := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenHeader))
			dimStyle := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenDim))
			header := ""
			if withHeader {
				header = clip(headerStyle.Render(fmt.Sprintf("agent : %s\ntag   : %s", m.agent, m.tag)), inner) + "\n"
			}
			// The line under the table is the highlighted row's: a slot
			// profile's window and slots, or its block reason
			// (profileModeLine), else why the row is
			// blocked or its client sessions, price and score (remoteModeLine):
			// the COST column is given up on a narrow terminal (a table with
			// an OpenRouter id gives it up at 80 columns), and this line is
			// not. There is no LiteLLM mode to name: the model server routes.
			mode := ""
			if it, ok := m.models.SelectedItem().(*modelItem); ok {
				if it.profile != nil {
					mode = profileModeLine(it, inner)
				} else {
					mode = remoteModeLine(it, inner)
				}
			}
			// Enter's effect depends on the highlighted row — launch for a cloud or
			// already-running row, start through the lifecycle engine for a
			// non-running local one — so the hint names both rather than claiming
			// Enter always launches.
			footer := ""
			if withFooter {
				footer = "\n" + clip(dimStyle.Render(fmt.Sprintf("%s\n[↑/↓] navigate   [enter] launch or start   [q] quit", mode)), inner)
			}
			body := header + listView + footer
			// A launch/config/ollama error set on the model phase must be
			// visible; phaseModelView previously dropped m.status, making a failed
			// launch look like "nothing happens" when Enter was pressed.
			//
			// It is wrapped to the columns the picker has, never cut at the
			// edge: a status is a sentence that ends in its reason — why a
			// route was not written, whether wt saw an eviction coming — and
			// the engine's lines after a start are wider than 80 columns
			// (#275; #209 was the same cut, on the agent picker). The lines
			// it takes are taken from the margin, the header and the footer
			// in that order, like any status; one too tall even for the
			// sparest layout has the screen to itself (statusAlone).
			if m.status != "" {
				body = clip(themes.ErrorStyle(m.theme).Render(tuilayout.WrapText(m.status, inner)), inner) + "\n\n" + body
			}
			return pad.Render(body)
		}
	}
	return []listFrame{build(true, true, true), build(false, true, true), build(false, false, true), build(false, false, false)}
}

// agentFrames are the agent+command picker's layouts: the worktree path and
// any status above the list, the key hints below.
//
// The status is wrapped to the terminal's width, not clipped. This is the
// screen a refused -M pin comes back to, and its reason ends in what to do —
// for an mlx_lm_server pairing, the llmbench command with the pairing's own
// target and draft, which no terminal width reaches on one line — so a
// status cut at the right edge shows the complaint and not the fix (#209).
//
// A terminal too short for all of it loses the path line first, for the
// reason modelFrames gives: it repeats the user's last choice, the status
// does not. Only one too short for the wrapped status and the list together
// gets the status unwrapped, each line cut at the edge with an ellipsis to
// say so.
func (m *model) agentFrames() []listFrame {
	build := func(withPath, wrapped bool) listFrame {
		return func(listView string) string {
			header := ""
			if withPath {
				header = clip("directory: "+m.selectedPath, m.width) + "\n\n"
			}
			if m.status != "" {
				status := "status: " + m.status
				if wrapped {
					header += clip(tuilayout.WrapText(status, m.width), m.width) + "\n\n"
				} else {
					header += cutLines(status, m.width) + "\n\n"
				}
			}
			footer := "\n" + clip("[↑/↓] navigate   [enter] continue   [esc] back", m.width)
			return header + listView + footer
		}
	}
	return []listFrame{build(true, true), build(false, true), build(true, false), build(false, false)}
}

// cutLines is clip that says when it cut: a line of s wider than width loses
// its end to an ellipsis, where clip ends it at the edge with no sign that
// anything is missing. A width that is not positive cuts nothing.
func cutLines(s string, width int) string {
	if width <= 0 {
		return s
	}
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		switch {
		case lipgloss.Width(line) <= width:
		case width == 1:
			lines[i] = "…"
		default:
			lines[i] = clip(line, width-1) + "…"
		}
	}
	return strings.Join(lines, "\n")
}

// worktreeFrame is the worktree list's layout: a reload error or a status
// above the list, when there is one.
func (m *model) worktreeFrame() listFrame {
	return func(listView string) string {
		if m.listError != "" {
			return clip(themes.ErrorStyle(m.theme).Render("error: "+m.listError), m.width) + "\n" + listView
		}
		// A pinned --agent that errors (config error, empty model catalog) sets
		// m.status while staying on the worktree list; render it so the failure
		// is visible instead of silently swallowed by the list view.
		if m.status != "" {
			return clip(themes.ErrorStyle(m.theme).Render(m.status), m.width) + "\n" + listView
		}
		return listView
	}
}

// choiceFrame is the layout of a plain choice prompt (the ollama availability
// warning, the replace confirmation): its choices and the key hints below.
func (m *model) choiceFrame() listFrame {
	return func(listView string) string {
		return listView + "\n" + clip("[enter] choose   [esc] back", m.width)
	}
}

// replaceFrames are the replace confirmation's layouts: its question above
// the choices, wrapped rather than clipped, since an occupant's session count
// ends its line (#412), then the choice prompt's key hints. A terminal too
// short for all of it loses the key hints before any line of the question:
// the list's own help still names the keys, and the question is what the
// choice is about.
func (m *model) replaceFrames() []listFrame {
	// Built once per call, not once per frame. A wrapped line keeps its own
	// indent (an occupant's), which WrapText's word flow would drop.
	var lines []string
	for _, src := range strings.Split(m.replace.header, "\n") {
		body := strings.TrimLeft(src, " ")
		indent := src[:len(src)-len(body)]
		for _, line := range strings.Split(tuilayout.WrapText(body, m.width-2-len(indent)), "\n") {
			lines = append(lines, "  "+indent+line)
		}
	}
	header := clip(strings.Join(lines, "\n"), m.width)
	frames := []listFrame{
		func(listView string) string { return header + "\n" + m.choiceFrame()(listView) },
		func(listView string) string { return header + "\n" + listView },
	}
	// A question too tall to share the terminal with its choices (other
	// providers' models, #412, on a short terminal) keeps its first lines
	// and says that more follow, rather than pushing its top, and with it
	// what the dialog is about, off the screen: the choices are what the
	// screen cannot do without. Its first line, the question itself, always
	// stays. A cut question withholds the stop choice (syncStopChoice), so
	// in a dialog that has one the cut line says why.
	more := "  …"
	if len(m.replace.stop) > 0 {
		more = "  … " + enlargeToStop
	}
	for k := len(lines) - 1; k >= 1; k-- {
		cut := clip(strings.Join(append(lines[:k:k], more), "\n"), m.width)
		frames = append(frames, func(listView string) string { return cut + "\n" + listView })
	}
	return frames
}

// enlargeToStop ends the cut line of a dialog whose stop choice the cut
// withheld.
const enlargeToStop = "enlarge the terminal to stop them"

// replaceHeaderWhole reports whether the replace dialog, at its list's
// height, is drawn in one of the two frames that show the question in full
// (replaceFrames' first two; every later one is cut). FitTo gave the list
// the room of the first frame that fits, so a full frame fits exactly when
// it leaves the list that room.
func (m *model) replaceHeaderWhole(frames []listFrame) bool {
	return m.height-(lipgloss.Height(frames[1](""))-1) >= m.replace.choices.Height()
}

// fitLists sizes the list of the screen that is showing to the room its frame
// leaves. Update calls it after every message rather than at each place a
// size could change, because those places are many and easy to miss: a window
// resize, a status line appearing or being cleared (two lines each way), a
// rebuilt table, the help being expanded, a phase entered from a phase that
// was sized differently. A list sized one message late is a header pushed off
// the screen.
func (m *model) fitLists() {
	if m.width <= 0 || m.height <= 0 {
		return
	}
	switch m.phase {
	case phaseModel:
		m.fitTo(&m.models, m.modelFrames()...)
	case phaseList:
		if m.ready {
			// The row list draws its own frame inside the room the worktree
			// frame (a reload error or a status line) leaves.
			m.rows.width = m.width
			m.rows.height = max(1, m.height-(lipgloss.Height(m.worktreeFrame()(""))-1))
		}
	case phaseReplaceConfirm:
		frames := m.replaceFrames()
		m.fitTo(&m.replace.choices, frames...)
		if m.replace.syncStopChoice(m.replaceHeaderWhole(frames)) {
			// The list holds another number of choices: size it again.
			m.fitTo(&m.replace.choices, frames...)
		}
	case phaseAgent:
		m.fitTo(&m.agentList, m.agentFrames()...)
	case phaseAsk:
		if m.ask != nil {
			m.fitTo(&m.ask.choices, m.askFrames()...)
		}
	}
}

// fitTo sizes l to the room its frames leave in this model's window.
func (m *model) fitTo(l *list.Model, frames ...listFrame) {
	fitTo(l, m.width, m.height, frames...)
}

// remoteModeLine is the line under the table for the highlighted row: why it
// is blocked, else how many client sessions use it and
// its price, then its score's longest note that fits (scoreView.notes), then
// the catalog's scores problem (modelItem.scoresNote) when it fits after
// them. A blocked row's line stops at the reason and deliberately carries no
// scores note (R11): the block matters more, and the note is the same for
// every row (the problem still shows on every unblocked row). There is no
// LiteLLM mode to name (the server routes), and every part
// is shown whole or not at all: the score's note keeps its room before the
// problem is given any.
func remoteModeLine(it *modelItem, width int) string {
	if it.blocked != "" {
		// The whole reason while it fits; else its one-line form, which says
		// the condition where the whole one would be cut before it (a blocked
		// subscription row at 80 columns, #699). Enter sets the whole one.
		if full := "blocked: " + it.blocked; it.blockedShort == "" || width <= 0 || lipgloss.Width(full) <= width {
			return cutLines(full, width)
		}
		return cutLines("blocked: "+it.blockedShort, width)
	}
	join := func(parts ...string) string {
		var out []string
		for _, p := range parts {
			if p != "" {
				out = append(out, p)
			}
		}
		return strings.Join(out, modeSep)
	}
	sess := ""
	if it.ref > 0 {
		sess = fmt.Sprintf("%d client session(s)", it.ref)
	}
	line := ""
	for _, cand := range []string{join(sess, it.cost), it.cost, sess} {
		if lipgloss.Width(cand) <= width {
			line = cand
			break
		}
	}
	// The window's whole note ("ctx 262k (default, set by <target>)"), else
	// its short form ("ctx 262k*"), so a long note never costs the window.
	for _, w := range []string{it.window, it.windowShort} {
		if w == "" {
			continue
		}
		if cand := join(line, w); lipgloss.Width(cand) <= width {
			line = cand
			break
		}
	}
	for _, n := range it.tier {
		if cand := join(line, n); lipgloss.Width(cand) <= width {
			line = cand
			break
		}
	}
	if it.scoresNote != "" {
		if cand := join(line, it.scoresNote); lipgloss.Width(cand) <= width {
			line = cand
		}
	}
	return line
}
