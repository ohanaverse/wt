package modeleditor

import (
	"slices"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/ohanaverse/local-ai-setup/wt/internal/editorkit"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modeladmin"
	"github.com/ohanaverse/local-ai-setup/wt/internal/themes"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tuilayout"
)

// The Aliases tab's sync screens (#806): s on an alias row picks another
// alias to sync it from (aliasesSyncPick), and the plan is shown as a diff
// with one question (aliasesSyncDiff). A sync keeps the alias's first group
// and puts the source's targets after it (modeladmin.SyncFrom). The request y
// writes is SyncPlan's: an Edit the writer runs again under the registry lock
// over the fresh source, with Approved set to the list the diff shows and
// ApprovedFrom to the alias's list the diff was made from, so a registry that
// changed since the diff (the source, or the alias itself, even in a tail the
// sync drops) is refused, never written over. No
// ContextWindow is sent: the alias's own window is kept.

// syncScreen is the sync screens' state, about al.targetsID: the sources the
// pick screen offers and its cursor, and, once one is picked, the plan the
// diff screen shows and its window change.
type syncScreen struct {
	sources []string
	cursor  int
	// suggested is SuggestSyncSource's answer ("" for none).
	suggested string
	// src is the source picked; req, diff and wc are SyncPlan's request and
	// diff for it and the window change of the resolved request.
	src  string
	req  modeladmin.AliasRequest
	diff modeladmin.SyncDiff
	wc   modeladmin.WindowChange
	// override is modeladmin.AliasOverrideNote for the resolved request ("" for
	// none): the alias keeps its own window, which may be above a new
	// target's, and the diff says so before y.
	override string
}

// noSyncSource is the status for an alias no other alias can be synced into.
const noSyncSource = "no other alias to sync from"

// openSync opens the pick screen for the alias under the list's cursor, or
// says in the status why not: the targets screen's refusals (a redirect, a
// malformed alias, one without targets), or no source to offer.
func (m *model) openSync() {
	al := &m.aliases
	v, ok := m.selectedAlias()
	if !ok {
		return
	}
	if why := m.targetsRefusal(v.ID, false); why != "" {
		al.status = why
		return
	}
	sources := modeladmin.SyncSources(al.cfg, v.ID)
	if len(sources) == 0 {
		al.status = noSyncSource
		return
	}
	suggested := modeladmin.SuggestSyncSource(v.ID, sources)
	al.sync = syncScreen{sources: sources, suggested: suggested, cursor: max(slices.Index(sources, suggested), 0)}
	al.phase, al.targetsID = aliasesSyncPick, v.ID
}

// leaveForList closes the screens about al.targetsID and shows the list with
// the cursor on that alias and why after whatever the status already says.
func (m *model) leaveForList(why string) {
	al := &m.aliases
	id := al.targetsID
	al.phase, al.targetsID, al.prompt, al.promptErr, al.tg, al.sync = aliasesList, "", nil, "", targetsScreen{}, syncScreen{}
	for i, it := range al.list.Items() {
		if it.(aliasRow).view.ID == id {
			al.list.Select(i)
			break
		}
	}
	switch {
	case why == "":
	case al.status == "":
		al.status = why
	default:
		al.status += "\n" + why
	}
}

// planSync plans the sync of al.targetsID from src over the tab's last read
// and opens the diff, or goes back to the list saying why not: SyncPlan's
// refusal in the tab's words, or that the alias already matches.
func (m *model) planSync(src string) {
	al := &m.aliases
	id := al.targetsID
	req, diff, err := modeladmin.SyncPlan(al.cfg, id, src)
	var resolved modeladmin.AliasRequest
	if err == nil {
		resolved, err = modeladmin.ResolveRequest(al.cfg, req)
	}
	switch {
	case err != nil:
		m.leaveForList(visibleLines(formSaveError(err)))
		return
	case !diff.Changed:
		m.leaveForList("no change: " + visible(id) + " already matches " + visible(src))
		return
	}
	al.sync.src, al.sync.req, al.sync.diff = src, req, diff
	al.sync.wc = modeladmin.AliasWindowChange(al.cfg, resolved)
	// The note is worked out over the resolved request: the Edit request's
	// own Targets are empty.
	al.sync.override = modeladmin.AliasOverrideNote(al.cfg, resolved)
	al.phase = aliasesSyncDiff
}

// refreshSync takes a read while a sync screen is open over an alias that is
// still there to sync: the pick screen offers the sources of the new read
// (the cursor kept on the same one when it is still offered), and the diff is
// planned again, so the screen never shows a plan of an older read; either
// gives way to the list when there is nothing left to show.
func (m *model) refreshSync() {
	al := &m.aliases
	switch al.phase {
	case aliasesSyncPick:
		was := ""
		if c := al.sync.cursor; c >= 0 && c < len(al.sync.sources) {
			was = al.sync.sources[c]
		}
		sources := modeladmin.SyncSources(al.cfg, al.targetsID)
		if len(sources) == 0 {
			m.leaveForList(noSyncSource)
			return
		}
		suggested := modeladmin.SuggestSyncSource(al.targetsID, sources)
		cursor := slices.Index(sources, was)
		if cursor < 0 {
			cursor = max(slices.Index(sources, suggested), 0)
		}
		al.sync = syncScreen{sources: sources, suggested: suggested, cursor: cursor}
	case aliasesSyncDiff:
		m.planSync(al.sync.src)
	}
}

// syncPickHints and syncDiffHints are the sync screens' key hints, fullest
// first.
var (
	syncPickHints = []string{"↑/↓ move · enter sync from it · esc back · q quit", "enter · esc back · q quit", "enter · esc · q"}
	syncDiffHints = []string{"y apply · any other key back · ctrl+c quit", "y apply · other key back", "y · other back"}
	// syncDiffTooSmallHints are the diff's hints when y is held for a
	// larger window.
	syncDiffTooSmallHints = []string{"any key but y back · ctrl+c quit", "any key but y back", "all but y back"}
)

// hangLines lays text out at width with mark before its first line and as
// many spaces before the others, broken at its spaces and, for an id longer
// than a line, inside the id, so the whole of it stays on screen. A terminal
// too narrow for the hang wraps the text plainly.
func hangLines(mark, text string, width int) []string {
	room := width - len([]rune(mark))
	if width <= 0 || room < 8 {
		return strings.Split(editorkit.WrapText(mark+text, width), "\n")
	}
	lines := editorkit.Flow(strings.Fields(text), " ", room)
	pad := strings.Repeat(" ", len([]rune(mark)))
	for i := range lines {
		if i == 0 {
			lines[i] = mark + lines[i]
		} else {
			lines[i] = pad + lines[i]
		}
	}
	return lines
}

// syncPickView renders the pick screen: the tab bar, the title, a line on
// what a sync does, the status, the sources (the one under the cursor marked
// "> ", the suggested one said so) and the hints. A short terminal gives up
// the blank line, then the line on what a sync does, then shows only the
// sources around the cursor; a status taller than the screen has it to
// itself.
func (m *model) syncPickView() string {
	al := &m.aliases
	if m.width <= 0 || m.height <= 0 {
		return tabBar(m.theme, TabAliases)
	}
	w := m.width
	dim := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenDim))
	hints := editorkit.FitHints(w, syncPickHints)
	title := editorkit.WrapText("Sync "+visible(al.targetsID)+" from:", w)
	about := dim.Render(editorkit.WrapText("keeps its first group and puts the chosen alias's targets after it", w))
	status := ""
	if al.status != "" {
		status = editorkit.WrapText(al.status, w)
	}
	blocks := make([][]string, len(al.sync.sources))
	total := 0
	for i, src := range al.sync.sources {
		mark := "  "
		if i == al.sync.cursor {
			mark = "> "
		}
		text := visible(src)
		if src == al.sync.suggested {
			text += " (suggested)"
		}
		blocks[i] = hangLines(mark, text, w)
		total += len(blocks[i])
	}
	head := func(spaced, withAbout bool) string {
		out := tabBar(m.theme, TabAliases) + "\n"
		if spaced {
			out += "\n"
		}
		out += title + "\n"
		if withAbout {
			out += about + "\n"
		}
		if status != "" {
			out += status + "\n"
		}
		return out
	}
	var top string
	room := 0
	for _, v := range [][2]bool{{true, true}, {false, true}, {false, false}} {
		top = head(v[0], v[1])
		room = m.height - (lipgloss.Height(top) - 1) - 1
		if room >= total {
			break
		}
	}
	if room < 1 {
		return tuilayout.MessageAlone(tabBar(m.theme, TabAliases), status, hints, w, m.height, dim)
	}
	// The window of sources: from the first one that leaves the cursor's
	// in view, as many as fit.
	cur := min(al.sync.cursor, len(blocks)-1)
	start, used := 0, 0
	for i := 0; i <= cur; i++ {
		used += len(blocks[i])
	}
	for used > room && start < cur {
		used -= len(blocks[start])
		start++
	}
	var lines []string
	for i := start; i < len(blocks) && len(lines) < room; i++ {
		lines = append(lines, blocks[i]...)
	}
	if len(lines) > room {
		lines = lines[:room]
	}
	return top + strings.Join(lines, "\n") + "\n" + dim.Render(hints)
}

// syncDiffLine is one line of the diff as drawn: "=" for a kept target (with
// "(kept)") or one at the same order, "~" for one moved (with its old
// order), "+" for one added and "-" for one removed, each as order:model.
func syncDiffLine(l modeladmin.SyncLine) (mark, text string) {
	text = strconv.Itoa(l.Order) + ":" + visible(l.Model)
	switch l.Kind {
	case modeladmin.SyncKept:
		return "= ", text + " (kept)"
	case modeladmin.SyncSame:
		return "= ", text
	case modeladmin.SyncMoved:
		return "~ ", text + " (was " + strconv.Itoa(l.WasOrder) + ")"
	case modeladmin.SyncAdded:
		return "+ ", text
	}
	return "- ", text
}

// syncDiffTooSmall is the line that stands in for the question when the
// diff's changed lines, notes, shrink sentence and question cannot all be
// drawn: rows is the terminal height that would show them.
func syncDiffTooSmall(rows int) string {
	return "This diff does not fit this window: enlarge it to review and approve (needs " + strconv.Itoa(rows) + " rows)."
}

// syncDiffTooSmallShort is syncDiffTooSmall's short form, for a terminal too
// short for it.
func syncDiffTooSmallShort(rows int) string {
	return "Enlarge to review (needs " + strconv.Itoa(rows) + " rows)."
}

// syncCutMarker is the line that stands for one run of adjacent parts the cut
// took: n "=" lines of the diff (entries, not the rows they wrap to), and the
// title when withTitle.
func syncCutMarker(n int, withTitle bool, width int) string {
	text := strconv.Itoa(n) + " unchanged lines not shown"
	switch {
	case n == 1:
		text = "1 unchanged line not shown"
	case n == 0:
		text = "title not shown"
	}
	if withTitle && n > 0 {
		text = "title + " + text
	}
	return lipgloss.NewStyle().Bold(true).Render(tuilayout.Clip("… "+text+" …", width))
}

// syncDiffLayout lays the diff screen's message out for the terminal, between
// the tab bar and the hint line, and says whether y may write it. In order:
//
//   - everything, with blank lines between the parts;
//   - everything, without them;
//   - the "=" lines (same, then kept, from the last) and, if that is not
//     enough, the title are cut; each run of adjacent cut parts gives way to
//     one marker, where the run was, that counts its "=" lines and names the
//     title when the run holds it (syncCutMarker); whatever fits again after
//     that is put back. The "+", "-" and "~" lines, the notes (the override
//     note among them), the shrink sentence, the status and the question are
//     never cut;
//   - when even those cannot fit with everything else cut, syncDiffTooSmall
//     in place of the question, after the title when both fit (else its short
//     form after the title, else either alone; the frame is never cut in its
//     middle), and approvable is false: y writes nothing, since the person
//     would approve lines they could not see.
func (m *model) syncDiffLayout() (msg string, approvable bool) {
	al := &m.aliases
	w := m.width
	dim := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenDim))
	wrap := func(s string) []string { return strings.Split(editorkit.WrapText(s, w), "\n") }
	title := wrap("Sync " + visible(al.targetsID) + " from " + visible(al.sync.src))
	// blocks are the diff's targets as drawn; cut marks a "=" line the cut
	// took.
	type block struct {
		lines []string
		cut   bool
	}
	blocks := make([]block, len(al.sync.diff.Lines))
	for i, l := range al.sync.diff.Lines {
		mark, text := syncDiffLine(l)
		blocks[i] = block{lines: hangLines(mark, text, w)}
	}
	var notes []string
	for _, n := range append(slices.Clone(al.sync.diff.Notes), al.sync.override) {
		if n == "" {
			continue
		}
		for _, line := range wrap(visible(n)) {
			notes = append(notes, dim.Render(line))
		}
	}
	var tail []string
	if al.sync.wc.Shrinks {
		count := -1
		if al.sessErr == nil && al.sessions != nil {
			count = al.sessions[al.targetsID]
		}
		tail = append(tail, wrap(al.sync.wc.ShrinkSentence(visible(al.targetsID), count)+".")...)
	}
	if al.status != "" {
		tail = append(tail, wrap(al.status)...)
	}
	question := "Apply? [y/N]"
	switch {
	case al.writing && m.quitPending:
		question += "  (saving, then quitting...)"
	case al.writing:
		question += "  (saving...)"
	}
	asked := wrap(question)
	// room is the lines between the tab bar and the hint line.
	bar := lipgloss.Height(tabBar(m.theme, TabAliases))
	room := m.height - bar - 1
	titleCut := false
	// build draws the message with the cut as it stands. Blank lines are only
	// drawn when nothing is cut.
	build := func(spaced bool) []string {
		var out []string
		// n counts the "=" lines of the open run of cut parts; open says
		// there is one, titled that it holds the title.
		n, open, titled := 0, titleCut, titleCut
		flush := func() {
			if open {
				out = append(out, syncCutMarker(n, titled, w))
			}
			n, open, titled = 0, false, false
		}
		if !titleCut {
			out = append(out, title...)
		}
		if spaced {
			out = append(out, "")
		}
		for _, b := range blocks {
			if b.cut {
				n, open = n+1, true
				continue
			}
			flush()
			out = append(out, b.lines...)
		}
		flush()
		out = append(out, notes...)
		if spaced && len(tail) > 0 {
			out = append(out, "")
		}
		out = append(out, tail...)
		if spaced {
			out = append(out, "")
		}
		return append(out, asked...)
	}
	for _, spaced := range []bool{true, false} {
		if out := build(spaced); len(out) <= room {
			return strings.Join(out, "\n"), true
		}
	}
	// The cut. Each candidate is a "=" block (same before kept, the last
	// first) or the title (-1).
	var order []int
	for _, kind := range []modeladmin.SyncKind{modeladmin.SyncSame, modeladmin.SyncKept} {
		for i := len(blocks) - 1; i >= 0; i-- {
			if al.sync.diff.Lines[i].Kind == kind {
				order = append(order, i)
			}
		}
	}
	order = append(order, -1)
	setCut := func(c int, cut bool) {
		if c < 0 {
			titleCut = cut
		} else {
			blocks[c].cut = cut
		}
	}
	fits := func() bool { return len(build(false)) <= room }
	done := 0
	for ; done < len(order) && !fits(); done++ {
		setCut(order[done], true)
	}
	if !fits() {
		// Everything the cut may take is cut: this is the fewest lines the
		// diff can be drawn in, so rows is the height at which it is asked.
		rows := bar + 1 + len(build(false))
		full, short := wrap(syncDiffTooSmall(rows)), wrap(syncDiffTooSmallShort(rows))
		out := short
		for _, try := range [][]string{append(slices.Clone(title), full...), append(slices.Clone(title), short...), full} {
			if len(try) <= room {
				out = try
				break
			}
		}
		return strings.Join(out, "\n"), false
	}
	// Put back what fits again, the last cut first: the title, then the
	// lines kept, then the others. A part whose cut saved nothing (a lone
	// "=" line gives way to a marker as tall) comes back too.
	for i := done - 1; i >= 0; i-- {
		setCut(order[i], false)
		if !fits() {
			setCut(order[i], true)
		}
	}
	return strings.Join(build(false), "\n"), true
}

// syncDiffView renders the diff screen: the title, the plan's lines, its
// notes (dim), the window sentence when the sync shrinks the window, the
// status (a busy note) and the question, with the screen to itself, laid out
// by syncDiffLayout: a short terminal gives up the blank lines, then the
// unchanged lines and the title, and a terminal too short for the rest says
// to enlarge it in place of the question.
func (m *model) syncDiffView() string {
	if m.width <= 0 || m.height <= 0 {
		return tabBar(m.theme, TabAliases)
	}
	dim := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenDim))
	msg, approvable := m.syncDiffLayout()
	hints := syncDiffHints
	if !approvable {
		hints = syncDiffTooSmallHints
	}
	return tuilayout.MessageAlone(tabBar(m.theme, TabAliases), msg, editorkit.FitHints(m.width, hints), m.width, m.height, dim)
}

// updateSyncPick handles a message while the pick screen shows: up and down
// (and k and j) move, enter plans the sync from the source under the cursor,
// esc goes back to the list, q and ctrl+c quit. enter waits for a read.
func (m *model) updateSyncPick(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	al := &m.aliases
	switch key.String() {
	case "q", "ctrl+c":
		return m.quit()
	}
	if !al.busy {
		al.status = ""
	}
	switch key.String() {
	case "esc":
		m.leaveForList("")
	case "up", "k":
		al.sync.cursor = max(al.sync.cursor-1, 0)
	case "down", "j":
		al.sync.cursor = max(min(al.sync.cursor+1, len(al.sync.sources)-1), 0)
	case "enter":
		if al.busy {
			m.noteAliasesBusy()
			return m, nil
		}
		if c := al.sync.cursor; c >= 0 && c < len(al.sync.sources) {
			m.planSync(al.sync.sources[c])
		}
	}
	return m, nil
}

// updateSyncDiff handles a message while the diff shows: y writes the plan
// (nothing while a read is out, and nothing while the screen says to enlarge
// the window: syncDiffLayout, the same layout the view draws), ctrl+c quits, and every other key, q
// included, goes back to the pick screen. While the write is out only ctrl+c
// acts (the quit is held for the write).
func (m *model) updateSyncDiff(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	al := &m.aliases
	if key.String() == "ctrl+c" {
		return m.quit()
	}
	if al.writing {
		return m, nil
	}
	switch key.String() {
	case "y", "Y":
		if al.busy {
			m.noteAliasesBusy()
			return m, nil
		}
		if _, approvable := m.syncDiffLayout(); !approvable {
			// The screen says to enlarge the window: nothing the person
			// could not see is written.
			return m, nil
		}
		return m, m.startAliasWrite(al.sync.req, al.sync.wc, aliasesSyncDiff)
	}
	if !al.busy {
		al.status = ""
	}
	al.phase = aliasesSyncPick
	return m, nil
}
