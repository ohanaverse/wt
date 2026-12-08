package modeleditor

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/editorkit"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modeladmin"
	"github.com/ohanaverse/local-ai-setup/wt/internal/themes"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tuilayout"
)

// The Models tab's columns, left to right.
const (
	mcFamily = iota
	mcModel
	mcContext
	mcLoc
	mcStatus
	mcRunning
	mcSize
)

// modelsDropOrder is what a narrow terminal gives up, first to go first.
// MODEL, CTX, STATUS and RUNNING say what a row is and what a session gets
// from it, and are never dropped; the
// detail block under the table still shows the rest for the selected row.
var modelsDropOrder = []int{mcSize, mcLoc, mcFamily}

// modelsMinID is the narrowest the MODEL column is ever cut to: room for a
// provider, an ellipsis and the end of the name.
const modelsMinID = 12

// modelsTableMin is the height the tab's fuller layouts leave the table: its
// header and the blank line under it, three rows, and the two lines bubbles
// keeps for the page dots.
const modelsTableMin = 7

// modelsPhase is what the Models tab is showing.
type modelsPhase int

const (
	modelsList modelsPhase = iota
	modelsRemove
	modelsForm
	modelsConfirm // the shrink question over a form save (#808)
)

// modelsTab is the Models tab's state. Its rows come from one probe run in a
// command (probeCmd); nothing here reads a file or dials a server.
type modelsTab struct {
	phase modelsPhase
	list  list.Model
	// cols is the table's layout, shared by its header and its rows; idWidth
	// is the longest id, the MODEL column's width when nothing is cut.
	cols    *tuilayout.Columns
	idWidth int
	// rows are the last probe's rows, what the table was built from; cfg is
	// the config that probe read, which the form opens from (the provider
	// choices, the families to suggest, a row's own keys). Never nil once
	// loaded.
	rows []modeladmin.Row
	cfg  *config.Config
	// asked is true once the first probe has been dispatched; loaded once
	// its result is in.
	asked  bool
	loaded bool
	// gen numbers the probes: a result that is not the latest's is dropped,
	// so a slow probe cannot overwrite the rows of a later one. built counts
	// the tables built, so a filter result for an older table is dropped.
	gen   int
	built int
	// busy is true while a probe or a registry write is in flight; keys that
	// would start another are ignored. writing is true for the write alone:
	// a quit waits for it (leave), so the caller always learns of the change.
	busy    bool
	writing bool
	// status is what the last action said; the next key on the table clears
	// it. loadErr is why the registry did not load, and stays until a probe
	// reads it again.
	status  string
	loadErr string
	// selectID is the id the cursor goes to when the next rows arrive: the
	// model a form just saved.
	selectID string
	// remove is the row the remove prompt is about.
	remove modeladmin.Row
	// form is the add / register / edit form while it is open.
	form *modelForm
	// ask is the edit the shrink question is about, while it is asked.
	ask *modelShrinkAskMsg
}

// modelsLoadedMsg carries one probe's rows and the config they were built
// from, which is never nil.
type modelsLoadedMsg struct {
	gen  int
	cfg  *config.Config
	rows []modeladmin.Row
	err  error
}

// modelRemovedMsg reports a removal the remove prompt confirmed.
type modelRemovedMsg struct {
	id   string
	note string
	err  error
}

// modelRow adapts a modeladmin.Row to a table row of the tab's list.
type modelRow struct {
	row   modeladmin.Row
	cells []string
	cols  *tuilayout.Columns
}

func (r modelRow) FilterValue() string              { return r.row.ID + " " + r.row.Family }
func (r modelRow) Description() string              { return "" }
func (r modelRow) TableColumns() *tuilayout.Columns { return r.cols }

// Title is the row's line. The MODEL cell is drawn at the column's width of
// the moment (fitModels narrows it when even the columns that are never
// dropped do not fit), so nothing is rebuilt when the terminal is resized.
// The id is drawn printable (visible), which keeps its width in runes.
func (r modelRow) Title() string {
	cells := slices.Clone(r.cells)
	w := r.cols.Widths[mcModel]
	cells[mcModel] = tuilayout.PadRunes(middleCut(visible(r.row.ID), w), w)
	return r.cols.Line(cells)
}

// middleCut shortens s to w runes by taking out its middle: an id keeps its
// provider and the end of its name, which is where two variants of one model
// differ (…-4bit, …-6bit). A string that fits is returned as it is.
func middleCut(s string, w int) string {
	runes := []rune(s)
	if len(runes) <= w {
		return s
	}
	if w < 3 {
		return string(runes[:max(w, 0)])
	}
	tail := (w - 1) / 3
	return string(runes[:w-1-tail]) + "…" + string(runes[len(runes)-tail:])
}

// weightsLines is modeladmin.WeightsNote for the tab: the same words, with
// the path abbreviated and on a line of its own, so that wrapping never
// breaks it in the middle. Nil for a row with nothing on this machine.
func weightsLines(r modeladmin.Row, home string) []string {
	r.Path = editorkit.TildePath(r.Path, home)
	note := modeladmin.WeightsNote(r)
	switch {
	case note == "":
		return nil
	case r.Path != "" && strings.HasSuffix(note, " "+r.Path):
		return []string{strings.TrimSuffix(note, " "+r.Path), r.Path}
	}
	return []string{note}
}

// probeCmd reads the config and probes the providers once, off the update
// loop, and returns the rows.
func (m *model) probeCmd() tea.Cmd {
	m.models.gen++
	m.models.asked, m.models.busy = true, true
	gen, deps := m.models.gen, m.opts.Models
	return func() tea.Msg {
		cfg, err := deps.Load()
		if cfg == nil {
			cfg = &config.Config{}
		}
		return modelsLoadedMsg{gen: gen, cfg: cfg, err: err, rows: modeladmin.Rows(cfg, deps.Probe(cfg))}
	}
}

// buildModelsList lays rows out as a table: one shared column layout, one
// item per row, the header as the list's title. It returns the layout and
// the longest id's width with it.
func buildModelsList(theme themes.Theme, rows []modeladmin.Row) (list.Model, *tuilayout.Columns, int) {
	famW, idW, ctxW, stW := len("FAMILY"), len("MODEL"), len("CTX"), len("STATUS")
	sizes, ctxs := make([]string, len(rows)), make([]string, len(rows))
	for i, r := range rows {
		sizes[i] = tuilayout.FormatSize(r.Size)
		ctxs[i] = modeladmin.WindowCell(r.Context.Tokens, r.Context.Source)
		ctxW = tuilayout.MaxRunes(ctxW, ctxs[i])
		famW = tuilayout.MaxRunes(famW, dash(r.Family))
		idW = tuilayout.MaxRunes(idW, r.ID)
		stW = tuilayout.MaxRunes(stW, string(r.Status))
	}
	const locW, runW, sizeW = 5, 7, 8
	cols := tuilayout.NewColumns(
		[]string{
			tuilayout.PadRunes("FAMILY", famW), tuilayout.PadRunes("MODEL", idW), tuilayout.PadRunes("CTX", ctxW), tuilayout.PadRunes("LOC", locW),
			tuilayout.PadRunes("STATUS", stW), tuilayout.PadRunes("RUNNING", runW), "SIZE",
		},
		[]int{famW, idW, ctxW, locW, stW, runW, sizeW},
		0, modelsDropOrder,
	)
	items := make([]list.Item, len(rows))
	for i, r := range rows {
		// The MODEL cell is drawn by modelRow.Title, at the column's width.
		// Registry text is drawn printable (visible); the widths above are
		// the same in runes.
		items[i] = modelRow{row: r, cols: cols, cells: []string{
			tuilayout.PadRunes(visible(dash(r.Family)), famW), "", tuilayout.PadRunes(ctxs[i], ctxW), tuilayout.PadRunes(visible(dash(r.Location)), locW),
			tuilayout.PadRunes(string(r.Status), stW), tuilayout.PadRunes(r.Running, runW), sizes[i],
		}}
	}
	delegate := themes.ListDelegate(theme)
	delegate.ShowDescription = false
	delegate.SetSpacing(0)
	// No mark on a filter's matches: bubbles marks the runes it matched in
	// FilterValue (the id and the family), which are not where they are in
	// the row's line.
	delegate.Styles.FilterMatch = lipgloss.NewStyle()
	l := list.New(items, delegate, 0, 0)
	l.Title = cols.Header()
	tuilayout.StyleTableTitle(&l, theme.Token(themes.TokenDim))
	l.SetShowStatusBar(false)
	// The tab prints its own key hints: the list's help line does not know
	// the tab's keys and costs a row.
	l.SetShowHelp(false)
	// q and esc are the list's own quit keys, and its quit goes round the
	// editor's (the unsaved-changes prompt, a write in flight). q is handled
	// by updateModels; esc only clears a filter.
	l.DisableQuitKeybindings()
	return l, cols, idW
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// setModelColumn gives the MODEL column a width.
func setModelColumn(cols *tuilayout.Columns, w int) {
	cols.Widths[mcModel] = w
	cols.Heads[mcModel] = tuilayout.PadRunes("MODEL", w)
}

// selectedModel is the row under the cursor.
func (m *model) selectedModel() (modeladmin.Row, bool) {
	if !m.models.loaded {
		return modeladmin.Row{}, false
	}
	it, ok := m.models.list.SelectedItem().(modelRow)
	return it.row, ok
}

// modelsProbing is the status while a refresh the user asked for is out.
// The table stays on screen meanwhile, and n, enter, r and d wait for the
// answer; this line is the only sign of it. applyModels takes it down.
const modelsProbing = "probing providers..."

// noteProbeOut says why a key that needs the table did nothing: every save
// and removal is followed by a probe, so n, enter, d or r typed straight
// after one arrives while it is out. The line goes under what the status
// already says ("added ...") and is not added twice; a write in flight has
// its own line ("removing ...").
func (m *model) noteProbeOut() {
	mt := &m.models
	switch {
	case mt.writing || strings.HasSuffix(mt.status, modelsProbing):
	case mt.status == "":
		mt.status = modelsProbing
	default:
		mt.status += "\n" + modelsProbing
	}
}

// routesPending is the note the tab shows once it has written the registry.
const routesPending = "LiteLLM routes pending (sync on quit)"

// modelsStatus is the tab's status block: why the config did not load or
// validate, what the last action said, and a note that the LiteLLM routes are
// owed a sync once the registry has been written. It is wrapped, not cut: a
// removal's status ends with the path of the weights left behind.
//
// The load banner (m.status, the host's load or validation error) is drawn
// only while the probe reports no load error of its own: the probe's
// config.Load does not validate, so a registry that loads but fails
// validation (#209) is told only by the banner, while a file that does not
// load fails the probe too, and its reason, refreshed by every probe, is the
// one shown.
func (m *model) modelsStatus() string {
	banner := m.status
	if m.models.loadErr != "" {
		banner = ""
	}
	var parts []string
	for _, s := range []string{banner, m.models.loadErr, m.models.status} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	switch {
	case m.quitPending && m.models.writing:
		parts = append(parts, "quitting when the registry write is done...")
	case m.registryChanged:
		parts = append(parts, routesPending)
	}
	return editorkit.WrapText(strings.Join(parts, "\n"), m.width)
}

// malformedLine says what the loader tolerated in a row: a malformed fetch or
// draft, or a cost.time_prices row the registry's validator refuses, which
// the model picker does not apply. It is in config.Model.Malformed's own
// phrases — "fetch is not a table; read as absent" — or "" for a row with
// nothing malformed. `wt-model model list` prints the same phrases on stderr, with
// the file to fix.
func malformedLine(r modeladmin.Row) string {
	if len(r.Malformed) == 0 {
		return ""
	}
	var absent []string
	for _, p := range r.Malformed {
		if !slices.Contains(r.ServeArgsRefused, p) {
			absent = append(absent, p)
		}
	}
	var parts []string
	if len(absent) > 0 {
		parts = append(parts, strings.Join(absent, ", ")+"; read as absent")
	}
	if len(r.ServeArgsRefused) > 0 {
		// Kept, not read as absent: a start refuses the model.
		parts = append(parts, strings.Join(r.ServeArgsRefused, ", ")+"; a start is refused until fixed")
	}
	return strings.Join(parts, "; ")
}

// modelsDetail is the block under the table, in two parts: the selected
// row's id, whole, with its status and running state (the table may have cut
// the id, and has no column for the rest), its tags and, for a pairing, its
// target and draft, then a line for a malformed fetch or draft, which is why
// such a row has no path or reads "missing"; and the path of its weights, on
// lines of its own.
func (m *model) modelsDetail() (id, path []string) {
	return m.modelsDetailLines(true)
}

// modelsDetailLines is modelsDetail, with a pairing's target and draft left
// out of the id part when sides is false: the two are the longest text the
// tab shows (a repo id and a directory), and a short terminal gives them up
// before it gives up the id (modelsFrames).
func (m *model) modelsDetailLines(sides bool) (id, path []string) {
	r, ok := m.selectedModel()
	if !ok {
		return nil, nil
	}
	parts := []string{r.ID, string(r.Status)}
	if running := map[string]string{modeladmin.RunningRun: "running", modeladmin.RunningLoad: "loading", modeladmin.RunningUnknown: "running?"}[r.Running]; running != "" {
		parts = append(parts, running)
	}
	if !strings.HasPrefix(r.ID, r.ProviderID+"/") {
		// Only when the id does not already say it (an omlx-6bit row's id
		// starts omlx/; --id can be anything).
		parts = append(parts, "provider "+r.ProviderID)
	}
	if len(r.Tags) > 0 {
		parts = append(parts, "tags "+strings.Join(r.Tags, ","))
	}
	if r.Pairing() && sides {
		parts = append(parts, "target "+dash(r.Target), "draft "+dash(r.Draft))
	}
	id = editorkit.Flow(parts, " · ", m.width)
	if line := malformedLine(r); line != "" {
		// Wrapped between words, like the rest of the block.
		id = append(id, editorkit.Flow(strings.Fields(line), " ", m.width)...)
	}
	if r.Path != "" && !r.Pairing() {
		path = editorkit.Flow([]string{editorkit.TildePath(r.Path, m.home)}, "", m.width)
	}
	// Every line is registry or probe text (an id, tags, a path): drawn
	// printable, rune for rune, so the wrapping above still holds.
	for _, lines := range [][]string{id, path} {
		for i, l := range lines {
			lines[i] = visible(l)
		}
	}
	return id, path
}

// modelsHints are the tab's key hints, fullest first.
var modelsHints = []string{
	"enter edit · n add · d remove · r refresh · / filter · q quit",
	"enter · n · d · r · / · q quit",
}

// modelsFrames are the tab's layouts, fullest first: the tab bar, the status,
// the table, the selected row's detail block and the key hints.
//
// The first three are used only where they leave the table modelsTableMin
// lines: blank lines round the status, and the path, are not worth a table
// of one row. What a short terminal gives up, in order: the blank lines, the
// path, table rows down to one, a pairing's target and draft (two long
// values that can take four lines of a 40-column terminal by themselves, and
// more than the hints are worth), the hints, and last the id line with the
// malformed line under it. The tab bar, the status and the table are never
// given up by choice; a status too long to leave the table a row is drawn
// without the table (modelsView).
func (m *model) modelsFrames() []tuilayout.ListFrame {
	id, path := m.modelsDetail()
	status := m.modelsStatus()
	dim := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenDim))
	build := func(spaced bool, detail []string, withHints bool) tuilayout.ListFrame {
		return func(listView string) string {
			gap := "\n"
			if spaced {
				gap = "\n\n"
			}
			out := m.tabBar(TabModels) + gap
			if status != "" {
				out += status + gap
			}
			out += listView
			if len(detail) > 0 {
				out += "\n" + dim.Render(strings.Join(detail, "\n"))
			}
			if withHints {
				out += "\n" + dim.Render(editorkit.FitHints(m.width, modelsHints))
			}
			return out
		}
	}
	whole := slices.Concat(id, path)
	var frames []tuilayout.ListFrame
	for _, f := range []tuilayout.ListFrame{build(true, whole, true), build(false, whole, true)} {
		// An empty list view still occupies one line, hence the -1.
		if m.height <= 0 || m.height-(lipgloss.Height(f(""))-1) >= modelsTableMin {
			frames = append(frames, f)
		}
	}
	frames = append(frames, build(false, id, true))
	if r, ok := m.selectedModel(); ok && r.Pairing() {
		short, _ := m.modelsDetailLines(false)
		return append(frames, build(false, short, true), build(false, short, false), build(false, nil, false))
	}
	return append(frames, build(false, id, false), build(false, nil, false))
}

// fitModels sizes the table to the room its frame leaves. Update calls it
// after every message. It measures the list
// (up to sixteen probe renders), so it runs only while the table is what is
// showing — the tab is the one on screen, and neither the form nor the remove
// prompt is over it: only modelsView's table draws this list, and the message
// that brings the table back is fitted on its way out of Update.
//
// The columns that fit are chosen with MODEL at its full width, the longest
// id (tuilayout.FitTo). When MODEL, CTX, STATUS and RUNNING — the four that
// are never dropped — are still wider than the list, MODEL is cut to what is
// left, and the ids longer than that lose their middle (middleCut); the
// detail block shows the selected one whole. One long id must not push
// STATUS and RUNNING off every row.
func (m *model) fitModels() {
	mt := &m.models
	if m.tab != TabModels || mt.phase != modelsList || m.width <= 0 || m.height <= 0 || !mt.loaded {
		return
	}
	setModelColumn(mt.cols, mt.idWidth)
	tuilayout.FitTo(&mt.list, m.width, m.height, m.modelsFrames()...)
	need := max(mt.cols.Width(), utf8.RuneCountInString(mt.cols.Header())+tuilayout.TitleRoom)
	if over := need - mt.list.Width(); over > 0 {
		setModelColumn(mt.cols, max(mt.idWidth-over, modelsMinID))
	}
	mt.list.Title = mt.cols.Header()
}

// modelsView renders the Models tab.
func (m *model) modelsView() string {
	switch m.models.phase {
	case modelsRemove:
		return m.modelsRemoveView()
	case modelsForm:
		return m.modelFormView()
	case modelsConfirm:
		return m.modelShrinkView()
	}
	if m.width <= 0 || m.height <= 0 {
		// No size yet: the first WindowSizeMsg is still on its way, and
		// fitModels has sized nothing. A frame measured against no width
		// draws the selected row's detail one rune to a line (flow), and
		// nothing is measured until there is a terminal to measure — which,
		// for a stdout that is not one, is never. Bubble Tea draws again
		// when a size arrives.
		return m.tabBar(TabModels)
	}
	if !m.models.loaded {
		return m.tabBar(TabModels) + "\n\n" + "Probing providers..."
	}
	view := tuilayout.DrawnFrame(&m.models.list, m.height, m.modelsFrames()...)(m.models.list.View())
	status := m.modelsStatus()
	if status == "" || m.height <= 0 || lipgloss.Height(view) <= m.height {
		return view
	}
	// The status is so long that even the sparest frame is taller than the
	// terminal (a refusal that ends with the registry's path, at 40x12).
	// Bubble Tea would drop the view's top lines: the tab bar and the start
	// of the very status that has to be read. So the status has the screen
	// to itself, under the tab bar and over the hints, until the next key
	// takes it down. A status too tall even for that loses lines from its
	// middle, behind a marker that counts them, never the hints or its end:
	// the end is the path of the file to fix (tuilayout.MessageAlone).
	dim := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenDim))
	return tuilayout.MessageAlone(m.tabBar(TabModels), status, editorkit.FitHints(m.width, modelsHints), m.width, m.height, dim)
}

// applyModels takes a probe's result: the rows replace the table, with the
// cursor kept on the row it was on — or moved to the model a form just saved
// (selectID) — and an applied filter kept. A row the new rows no longer hold
// leaves the cursor at their top, which is where a table a removal shrank
// starts.
func (m *model) applyModels(msg modelsLoadedMsg) {
	mt := &m.models
	if msg.gen != mt.gen {
		return // a later probe is on its way
	}
	// keep is the id the cursor was on, and was where it stood: two rows can
	// share an id (a registry Validate refuses, which the tab lists so that
	// it can be repaired), and then the id alone does not say which of them
	// the cursor was on.
	keep, was := "", -1
	if r, ok := m.selectedModel(); ok {
		keep, was = r.ID, mt.list.Index()
	}
	if mt.selectID != "" {
		// A saved add is a row that was not there, so there is no "where the
		// cursor stood": the first row with the id.
		keep, was = mt.selectID, -1
	}
	filter := ""
	if mt.loaded && mt.list.FilterState() == list.FilterApplied {
		filter = mt.list.FilterValue()
	}
	mt.cfg, mt.rows, mt.loaded, mt.busy, mt.selectID = msg.cfg, msg.rows, true, false, ""
	if mt.cfg == nil {
		mt.cfg = &config.Config{}
	}
	// The probe has answered: its line goes, and what a save or a removal
	// said above it stays.
	mt.status = strings.TrimSuffix(strings.TrimSuffix(mt.status, modelsProbing), "\n")
	mt.list, mt.cols, mt.idWidth = buildModelsList(m.theme, msg.rows)
	mt.built++
	if filter != "" {
		mt.list.SetFilterText(filter)
	}
	sel := -1
	for i, it := range mt.list.VisibleItems() {
		// The first row with the id, unless the row where the cursor stood
		// has it too.
		if it.(modelRow).row.ID == keep && (sel < 0 || i == was) {
			sel = i
		}
	}
	if sel >= 0 {
		mt.list.Select(sel)
	}
	mt.loadErr = ""
	if msg.err != nil {
		// Not "registry: ": the probe loads the whole config, and a
		// config.toml that does not parse fails it too. The error names what
		// failed, and the hint is there only when the repair is the registry's.
		mt.loadErr = "config load error: " + msg.err.Error()
		// The repair, worded by the one function that words it (as on the
		// load banner's status): a file this tab cannot read is not one it
		// can fix.
		if hint := config.RegistryFixHint(msg.err); hint != "" {
			mt.loadErr += " (" + hint + ")"
		}
		// The error can quote registry text (an id): made printable here,
		// once, keeping the line breaks of an errors.Join.
		mt.loadErr = visibleLines(mt.loadErr)
	}
}

// filterMatchesMsg is a bubbles list's filter result with the table it is
// for. The list ranks its items in a command and takes the result as a
// message; that message says nothing of which table it was ranked over.
// built names that table, so that a result is never applied to a table that
// has been rebuilt since.
type filterMatchesMsg struct {
	built   int
	matches list.FilterMatchesMsg
}

// tagFilter wraps a command a list returned, so that a filter result in what
// it produces comes back as a filterMatchesMsg.
func tagFilter(cmd tea.Cmd, built int) tea.Cmd {
	if cmd == nil {
		return nil
	}
	return func() tea.Msg {
		switch msg := cmd().(type) {
		case list.FilterMatchesMsg:
			return filterMatchesMsg{built: built, matches: msg}
		case tea.BatchMsg:
			for i := range msg {
				msg[i] = tagFilter(msg[i], built)
			}
			return msg
		default:
			return msg
		}
	}
}

// applyFilterMatches hands a filter result to the table it was ranked for.
func (m *model) applyFilterMatches(msg filterMatchesMsg) tea.Cmd {
	var cmd tea.Cmd
	if m.models.loaded && msg.built == m.models.built {
		m.models.list, cmd = m.models.list.Update(msg.matches)
	}
	return cmd
}

// updateModels handles a message while the Models tab is showing.
func (m *model) updateModels(msg tea.Msg) (tea.Model, tea.Cmd) {
	mt := &m.models
	switch mt.phase {
	case modelsRemove:
		return m.updateModelsRemove(msg)
	case modelsForm:
		return m.updateModelForm(msg)
	case modelsConfirm:
		return m.updateModelShrink(msg)
	}
	key, isKey := msg.(tea.KeyMsg)
	if !isKey {
		return m, nil
	}
	if !mt.loaded {
		// The first probe is on its way and there is no table to act on,
		// but the user is not held on this screen until a slow provider
		// answers.
		switch key.String() {
		case "q", "ctrl+c":
			return m.quit()
		case "tab":
			return m, m.switchTab()
		}
		return m, nil
	}
	if mt.list.FilterState() == list.Filtering {
		// Every key is text for the filter, q included, but ctrl+c: the list
		// has its own quit keys turned off (buildModelsList), its force-quit
		// with them, and ctrl+c leaves the editor from every screen.
		if key.String() == "ctrl+c" {
			return m.quit()
		}
		var cmd tea.Cmd
		mt.list, cmd = mt.list.Update(msg)
		return m, tagFilter(cmd, mt.built)
	}
	// What the last action said has been read: the next key clears it, and
	// gives its lines back to the table. Not while a probe or a write is
	// out: "removing ..." and "probing ..." are why r and d do nothing yet.
	if !mt.busy {
		mt.status = ""
	}
	switch key.String() {
	case "q", "ctrl+c":
		return m.quit()
	case "tab":
		// The first visit to the Setup tab reads the machine; later ones
		// show what is there (r reads again).
		return m, m.switchTab()
	case "r":
		if mt.busy {
			m.noteProbeOut()
			return m, nil
		}
		mt.status = modelsProbing
		return m, m.probeCmd()
	case "n":
		// Not over rows that are about to be replaced.
		if mt.busy {
			m.noteProbeOut()
			return m, nil
		}
		m.openModelForm(nil)
		return m, nil
	case "enter":
		// Edit a registry row; register a discovered one.
		if mt.busy {
			m.noteProbeOut()
			return m, nil
		}
		if r, ok := m.selectedModel(); ok {
			m.openModelForm(&r)
		}
		return m, nil
	case "d":
		r, ok := m.selectedModel()
		switch {
		case mt.busy:
			m.noteProbeOut()
		case !ok:
		case !r.Registered:
			mt.status = visible(r.ID) + " is not in the registry: there is nothing to remove"
		case m.cfg != nil && len(m.cfg.AliasesTargeting(r.ID)) > 0:
			// Decision 11 (#596): no prompt for a removal the writer refuses;
			// the status says what the writer would (a removal since the
			// load still meets the same refusal from the write).
			mt.status = "not removed: " + visibleLines(config.ModelInUseError(r.ID, m.cfg.AliasesTargeting(r.ID)).Error())
		default:
			mt.phase, mt.remove = modelsRemove, r
		}
		return m, nil
	}
	var cmd tea.Cmd
	mt.list, cmd = mt.list.Update(msg)
	return m, tagFilter(cmd, mt.built)
}

// updateModelsRemove handles the remove prompt: y removes, anything that
// means no goes back.
func (m *model) updateModelsRemove(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	mt := &m.models
	switch key.String() {
	case "y", "Y":
		row, home := mt.remove, m.home
		mt.phase, mt.busy, mt.writing, mt.status = modelsList, true, true, "removing "+visible(row.ID)+"..."
		return m, func() tea.Msg {
			// A registry write takes a file lock, so it is not for Update.
			return modelRemovedMsg{id: row.ID, note: strings.Join(weightsLines(row, home), "\n"), err: modeladmin.Remove([]string{row.ID})}
		}
	case "n", "N", "esc", "q":
		mt.phase = modelsList
	case "ctrl+c":
		return m.quit()
	}
	return m, nil
}

// modelsRemoveView is the remove prompt. It says where the weights are before
// the row is gone, because wt deletes none.
//
// A long id and a long path wrap to more lines than a short terminal has (a
// 72-column id and its omlx directory are 13 lines at 40 columns). What the
// prompt gives up, in order: its two blank lines, then the closing sentence —
// the question and the path are what y is answered on. Only a prompt still
// too tall after that is cut from its middle, behind a marker that counts the
// removed lines, keeping the path's end (the weights location) visible.
func (m *model) modelsRemoveView() string {
	r := m.models.remove
	question := "Remove " + visible(r.ID) + " from the registry? [y/N]"
	weights := visibleLines(strings.Join(weightsLines(r, m.home), "\n"))
	const closing = "wt removes the registry entry only; it never deletes weights."

	// Build the core message: question and weights (the path end must be at
	// the end so MessageAlone preserves it when cutting from the middle).
	buildCore := func(gap string) string {
		parts := []string{question}
		if weights != "" {
			parts = append(parts, weights)
		}
		return editorkit.WrapText(strings.Join(parts, gap), m.width)
	}
	core := buildCore("\n\n")
	// Try with less spacing if it still doesn't fit.
	for _, spare := range []string{buildCore("\n"), buildCore("")} {
		if m.height <= 0 || lipgloss.Height(m.tabBar(TabModels)+"\n\n"+spare) <= m.height {
			core = spare
			break
		}
	}

	dim := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenDim))
	hints := editorkit.FitHints(m.width, modelsHints)

	// If the core message fits with room for the closing sentence and hints,
	// append the closing sentence to the message.
	coreHeight := lipgloss.Height(core)
	topHeight := lipgloss.Height(m.tabBar(TabModels)) + 1 // tab bar + gap
	hintHeight := 1
	room := m.height - topHeight - coreHeight - hintHeight
	if room >= 1 {
		// There's room for the closing sentence between core and hint.
		core += "\n" + editorkit.WrapText(closing, m.width)
	}
	return tuilayout.MessageAlone(m.tabBar(TabModels), core, hints, m.width, m.height, dim)
}

// applyModelRemoved takes a removal's outcome and re-probes: the rows are
// rebuilt from the registry as it now is. A quit that was waiting for the
// write happens now, with the change recorded for the caller. After a
// refusal the quit does not happen, because the refusal has to be read. A
// refusal re-probes too: the usual reason is that another program took the
// row first, and the table would go on showing it.
func (m *model) applyModelRemoved(msg modelRemovedMsg) tea.Cmd {
	mt := &m.models
	mt.busy, mt.writing = false, false
	if msg.err != nil {
		mt.status = "not removed: " + visibleLines(msg.err.Error())
		m.refuseHeldQuit()
		return m.probeCmd()
	}
	m.registryChanged = true
	m.aliases.asked = false // its snapshot still lists the model
	m.slots.asked = false   // its next visit reads the registry and the file again
	mt.status = "removed " + visible(msg.id)
	if msg.note != "" {
		// The path again: the prompt that showed it is gone.
		mt.status += "; " + visibleLines(msg.note)
	}
	if m.quitPending {
		m.quitPending = false
		_, cmd := m.quit()
		return cmd
	}
	return m.probeCmd()
}
