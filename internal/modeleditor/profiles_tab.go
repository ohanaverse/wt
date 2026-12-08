package modeleditor

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/ohanaverse/local-ai-setup/wt/internal/agentcaps"
	"github.com/ohanaverse/local-ai-setup/wt/internal/editorkit"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profileadmin"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
	"github.com/ohanaverse/local-ai-setup/wt/internal/slotedit"
	"github.com/ohanaverse/local-ai-setup/wt/internal/themes"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tuilayout"
)

// The Profiles tab: the automatic profiles of the wt-model home's
// profiles.toml (the host copy every session pulls), as a table with an add
// and edit form, a remove prompt and the enabled switch. Decisions:
//
//   - It reads and writes the host file itself (ProfilesDeps, over
//     internal/profileadmin), never the model server's served copy.
//   - The file's modification time is taken when the tab reads it and is the
//     guard of every save (slotedit.Options.ExpectMTime): a save after
//     another program changed the file is refused, the file is read again
//     and nothing is written. There is no automatic retry.
//   - Every save is judged by profiles.ValidateEntry against the agents'
//     tables (profileadmin.CheckAuto); an edit that leaves a broken entry
//     broken is refused, and the edit form names the entry's problem.
//   - The form covers agent, match and its value, env and args. Each field is
//     written only when it was changed, so config_content, config_defaults
//     and wrapper (which the form does not show) are kept as they are, and a
//     field whose values the one-line syntax cannot hold (a comma, a line
//     break) is shown but locked: edit the file by hand.
//   - A write is not a registry change: no Result.RegistryChanged, no
//     LiteLLM sync.

// profilesPhase is what the Profiles tab is showing.
type profilesPhase int

const (
	profilesList   profilesPhase = iota
	profilesForm                 // add / edit
	profilesRemove               // the remove prompt
)

// The automatic-profile form's fields, top to bottom.
const (
	pfAgent = iota
	pfMatch
	pfValue
	pfEnv
	pfArgs
	pfComment
)

var profileFormLabels = []string{"Agent", "Match", "Value", "Env", "Args", "Comment"}

// The Profiles tab's columns, left to right; MATCH is the flexible one.
const (
	pcAgent = iota
	pcMatch
	pcMech
	pcStatus
)

// profilesTab is the Profiles tab's state. Its rows come from one read run
// in a command (loadProfilesCmd); nothing here reads a file in Update.
type profilesTab struct {
	phase profilesPhase
	table pTable
	// file is the last read: its text and the modification time every save
	// is guarded by.
	file  profileadmin.File
	store profiles.Store
	// problems are each entry's failure of the agents' checks ("" passes).
	problems []string
	// parseErr says why the file does not parse; the table is then empty and
	// every write is refused.
	parseErr string

	asked, loaded bool
	gen           int
	busy, writing bool
	status        string
	loadErr       string
	// keep is the row the cursor goes to after the next read; -1 keeps it
	// where it is.
	keep int

	form    *pform
	formIdx int // the entry the form edits; -1 for an add
	remove  int // the entry the remove prompt is about
}

// profilesLoadedMsg carries one read of profiles.toml.
type profilesLoadedMsg struct {
	gen  int
	file profileadmin.File
	err  error
}

// profileSavedMsg reports a write the tab started.
type profileSavedMsg struct {
	done   string // the status line on success
	backup string
	path   string
	err    error
	from   profilesPhase
	keep   int
}

// pTable is a profile tab's table: a bubbles list whose rows share one
// column layout, with one flexible column cut to the room left.
type pTable struct {
	list      list.Model
	cols      *tuilayout.Columns
	flex      int
	flexWidth int
	flexHead  string
}

// pRow is one row of a pTable; idx is its entry's position in the file.
type pRow struct {
	idx   int
	cells []string
	text  string // the flexible column's whole text
	flex  int
	cols  *tuilayout.Columns
}

func (r pRow) FilterValue() string              { return "" }
func (r pRow) Description() string              { return "" }
func (r pRow) TableColumns() *tuilayout.Columns { return r.cols }

// Title is the row's line, the flexible cell drawn at its column's width of
// the moment.
func (r pRow) Title() string {
	cells := slices.Clone(r.cells)
	w := r.cols.Widths[r.flex]
	cells[r.flex] = tuilayout.PadRunes(endCut(r.text, w), w)
	return r.cols.Line(cells)
}

// pTableMinFlex is the narrowest the flexible column is ever cut to.
const pTableMinFlex = 12

// pTableMin is the height the fuller layouts leave the table.
const pTableMin = 5

// buildPTable lays rows (one cell per heading, already printable) out under
// heads; flex is the flexible column and drop what a narrow terminal gives
// up, first to go first.
func buildPTable(theme themes.Theme, heads []string, rows [][]string, flex int, drop []int) pTable {
	widths := make([]int, len(heads))
	for i, h := range heads {
		widths[i] = utf8.RuneCountInString(h)
	}
	for _, r := range rows {
		for i, c := range r {
			widths[i] = tuilayout.MaxRunes(widths[i], c)
		}
	}
	padded := make([]string, len(heads))
	for i, h := range heads {
		padded[i] = tuilayout.PadRunes(h, widths[i])
	}
	cols := tuilayout.NewColumns(padded, slices.Clone(widths), 0, drop)
	items := make([]list.Item, len(rows))
	for i, r := range rows {
		cells := make([]string, len(r))
		for j, c := range r {
			if j != flex {
				cells[j] = tuilayout.PadRunes(c, widths[j])
			}
		}
		items[i] = pRow{idx: i, cells: cells, text: r[flex], flex: flex, cols: cols}
	}
	delegate := themes.ListDelegate(theme)
	delegate.ShowDescription = false
	delegate.SetSpacing(0)
	l := list.New(items, delegate, 0, 0)
	l.Title = cols.Header()
	tuilayout.StyleTableTitle(&l, theme.Token(themes.TokenDim))
	l.SetShowStatusBar(false)
	l.SetShowHelp(false)
	l.SetFilteringEnabled(false)
	l.DisableQuitKeybindings()
	labelPages(&l)
	return pTable{list: l, cols: cols, flex: flex, flexWidth: widths[flex], flexHead: heads[flex]}
}

func (pt *pTable) setFlex(w int) {
	pt.cols.Widths[pt.flex] = w
	pt.cols.Heads[pt.flex] = tuilayout.PadRunes(pt.flexHead, w)
}

// fit sizes the table to the room frames leave, as fitAliases does: the
// flexible column is cut to its floor before any column is dropped, then
// takes back the room the shown columns leave, up to its full width.
func (pt *pTable) fit(width, height int, frames []tuilayout.ListFrame) {
	pt.setFlex(min(pt.flexWidth, pTableMinFlex))
	tuilayout.FitTo(&pt.list, width, height, frames...)
	if len(pt.list.Items()) == 0 {
		pt.cols.Fit(pt.list.Width())
	}
	need := max(pt.cols.Width(), utf8.RuneCountInString(pt.cols.Header())+tuilayout.TitleRoom)
	if spare := pt.list.Width() - need; spare > 0 {
		pt.setFlex(min(pt.flexWidth, pt.cols.Widths[pt.flex]+spare))
	}
	pt.list.Title = pt.cols.Header()
}

// selected is the file index of the row under the cursor.
func (pt *pTable) selected() (int, bool) {
	it, ok := pt.list.SelectedItem().(pRow)
	return it.idx, ok
}

// selectIdx moves the cursor to the row of entry idx, or the last row when
// idx is past the end.
func (pt *pTable) selectIdx(idx int) {
	n := len(pt.list.Items())
	if n == 0 || idx < 0 {
		return
	}
	pt.list.Select(min(idx, n-1))
}

// pform is the add / edit form of a profile tab, hand-built on
// bubbles/textinput like the alias form. A locked field shows why it cannot
// be edited here in place of its value.
type pform struct {
	edit    bool
	title   string
	labels  []string
	text    []textinput.Model
	initial []string
	locked  []string
	help    []string
	// note is what is wrong with the entry the form opened on ("" when it
	// passes the checks).
	note   string
	cursor int
	err    string
	saving bool
}

func newPForm(edit bool, title string, labels []string) *pform {
	n := len(labels)
	return &pform{edit: edit, title: title, labels: labels, text: make([]textinput.Model, n), initial: make([]string, n), locked: make([]string, n)}
}

// set pre-fills field i with value (its initial value, for changed) and its
// placeholder.
func (f *pform) set(i int, value, placeholder string) {
	f.initial[i] = value
	f.text[i] = editorkit.NewTextInput(value, placeholder)
	f.text[i].Prompt = ""
}

func (f *pform) editable(i int) bool { return f.locked[i] == "" }

// value is field i's text, trimmed.
func (f *pform) value(i int) string { return strings.TrimSpace(f.text[i].Value()) }

// changed reports whether field i differs from what it opened with.
func (f *pform) changed(i int) bool {
	return f.editable(i) && f.value(i) != strings.TrimSpace(f.initial[i])
}

func (f *pform) focus() {
	for i := range f.text {
		f.text[i].Blur()
	}
	f.text[f.cursor].Focus()
	f.text[f.cursor].CursorEnd()
}

func (f *pform) move(step int) {
	n := len(f.labels)
	for range n {
		f.cursor = (f.cursor + step + n) % n
		if f.editable(f.cursor) {
			break
		}
	}
	f.focus()
}

// labelWidth is the widest label.
func (f *pform) labelWidth() int {
	w := 0
	for _, l := range f.labels {
		w = max(w, utf8.RuneCountInString(l))
	}
	return w
}

// room is how many columns a value has beside its label.
func (f *pform) room(width int) int { return max(width-f.labelWidth()-4, 4) }

func (f *pform) resize(width int) {
	if f == nil {
		return
	}
	for i := range f.text {
		f.text[i].Width = max(f.room(width)-1, 3)
	}
}

// fail shows msg on the form's error line and moves to field, when that one
// can be edited.
func (f *pform) fail(field int, msg string) tea.Cmd {
	f.err = visibleLines(msg)
	if field >= 0 && f.editable(field) {
		f.cursor = field
		f.focus()
	}
	return nil
}

// pformHints are a profile form's key hints, fullest first.
var pformHints = []string{
	"ctrl+s save · tab next field · esc cancel",
	"ctrl+s · tab · esc",
}

// pformRender draws f on tab and says whether its error is so long that it
// has the screen to itself (the next key then only brings the fields back).
func (m *model) pformRender(tab Tab, f *pform) (view string, errAlone bool) {
	width := max(m.width, 1)
	dim := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenDim))
	title := f.title
	switch {
	case f.saving && m.quitPending:
		title += "  (saving, then quitting...)"
	case f.saving:
		title += "  (saving...)"
	}
	lw := f.labelWidth()
	var fields []editorkit.FormField
	for i := range f.labels {
		var value string
		switch {
		case !f.editable(i):
			value = dim.Render(endCut(f.locked[i], f.room(width)))
		case i == f.cursor:
			value = f.text[i].View()
		default:
			value = endCut(f.text[i].Value(), f.room(width))
		}
		fields = append(fields, editorkit.FormField{Label: tuilayout.PadRunes(f.labels[i], lw), Value: value, Focus: i == f.cursor})
	}
	rows := tuilayout.Clip(strings.TrimRight(editorkit.RenderFormFields(m.theme, fields), "\n"), width)
	hints := dim.Render(editorkit.FitHints(m.width, pformHints))
	head := m.tabBar(tab) + "\n" + editorkit.WrapText(title, width) + "\n"
	noteBlock := ""
	if f.note != "" {
		noteBlock = dim.Render(editorkit.WrapText("problem: "+f.note, width)) + "\n"
	}
	errBlock := ""
	if f.err != "" {
		errBlock = themes.ErrorStyle(m.theme).Render(editorkit.WrapText(f.err, width)) + "\n"
	}
	var help string
	for _, h := range f.help {
		help += dim.Render(tuilayout.Clip(h, width)) + "\n"
	}
	build := func(gap, help, note string) string {
		return head + gap + rows + "\n" + help + note + errBlock + gap + hints
	}
	for _, v := range []string{build("\n", help, noteBlock), build("", help, noteBlock), build("", "", noteBlock), build("", "", "")} {
		if m.height <= 0 || lipgloss.Height(v) <= m.height {
			return v, false
		}
	}
	if f.err != "" {
		return tuilayout.MessageAlone(m.tabBar(tab), editorkit.WrapText(f.err, width), aliasFormErrorHint, width, m.height, dim), true
	}
	return build("", "", ""), false
}

// updatePForm handles a key while f is showing: save starts the write (or
// shows why not), cancel closes the form.
func (m *model) updatePForm(tab Tab, f *pform, msg tea.Msg, save func() tea.Cmd, cancel func()) (tea.Model, tea.Cmd) {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	if f.saving {
		if k.Type == tea.KeyCtrlC {
			return m.quit()
		}
		return m, nil
	}
	if _, alone := m.pformRender(tab, f); alone && k.Type != tea.KeyCtrlC {
		f.err = ""
		return m, nil
	}
	switch k.Type {
	case tea.KeyCtrlC:
		return m.quit()
	case tea.KeyEsc:
		cancel()
		return m, nil
	case tea.KeyCtrlS:
		return m, save()
	case tea.KeyEnter:
		if !f.edit && f.cursor == 0 {
			f.move(1)
			return m, nil
		}
		return m, save()
	case tea.KeyTab, tea.KeyDown:
		f.move(1)
		return m, nil
	case tea.KeyShiftTab, tea.KeyUp:
		f.move(-1)
		return m, nil
	}
	var cmd tea.Cmd
	f.text[f.cursor], cmd = f.text[f.cursor].Update(k)
	return m, cmd
}

// pPromptHints are the key hints under a y/N question.
var pPromptHints = []string{"y yes · any other key no", "y · n"}

// pPromptView is a question with the screen to itself.
func (m *model) pPromptView(tab Tab, question string) string {
	dim := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenDim))
	return tuilayout.MessageAlone(m.tabBar(tab), editorkit.WrapText(question, m.width), editorkit.FitHints(m.width, pPromptHints), m.width, m.height, dim)
}

// pTabFrames are a profile tab's layouts, fullest first: the tab bar, the
// status, the head lines (the file and its switch), the table, the selected
// row's detail and the key hints. What a short terminal gives up, in order:
// the blank lines, all but the detail's first line, the detail, the hints.
func (m *model) pTabFrames(tab Tab, status string, head, detail, short []string, hints []string) []tuilayout.ListFrame {
	dim := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenDim))
	headText := strings.Join(head, "\n")
	build := func(spaced bool, detail []string, withHints bool) tuilayout.ListFrame {
		return func(listView string) string {
			gap := "\n"
			if spaced {
				gap = "\n\n"
			}
			out := m.tabBar(tab) + gap
			if status != "" {
				out += status + gap
			}
			if headText != "" {
				out += headText + "\n"
			}
			out += listView
			if len(detail) > 0 {
				out += "\n" + dim.Render(strings.Join(detail, "\n"))
			}
			if withHints {
				out += "\n" + dim.Render(editorkit.FitHints(m.width, hints))
			}
			return out
		}
	}
	var frames []tuilayout.ListFrame
	for _, f := range []tuilayout.ListFrame{build(true, detail, true), build(false, detail, true)} {
		if m.height <= 0 || m.height-(lipgloss.Height(f(""))-1) >= pTableMin {
			frames = append(frames, f)
		}
	}
	return append(frames, build(false, short, true), build(false, nil, true), build(false, nil, false))
}

// pTabView draws a profile tab's table screen.
func (m *model) pTabView(tab Tab, loaded bool, pt *pTable, frames []tuilayout.ListFrame, status string, hints []string, reading string) string {
	if m.width <= 0 || m.height <= 0 {
		return m.tabBar(tab)
	}
	if !loaded {
		return m.tabBar(tab) + "\n\n" + reading
	}
	view := tuilayout.DrawnFrame(&pt.list, m.height, frames...)(pt.list.View())
	if status == "" || lipgloss.Height(view) <= m.height {
		return view
	}
	dim := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenDim))
	return tuilayout.MessageAlone(m.tabBar(tab), status, editorkit.FitHints(m.width, hints), m.width, m.height, dim)
}

// pStatus is a profile tab's status block.
func (m *model) pStatus(loadErr, status string, writing bool) string {
	var parts []string
	for _, s := range []string{loadErr, status} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	if m.quitPending && writing {
		parts = append(parts, "quitting when the write is done...")
	}
	return editorkit.WrapText(strings.Join(parts, "\n"), m.width)
}

// savedLine is the status of a write that landed: what it did, then where
// the old file went.
func (m *model) savedLine(done, backup, path string) string {
	if backup == "" {
		return done + "\ncreated " + visible(editorkit.TildePath(path, m.home))
	}
	return done + "\nbackup: " + visible(editorkit.TildePath(backup, m.home))
}

// changedRefusal is the status of a save refused because the file changed
// since the tab read it.
func (m *model) changedRefusal(path string) string {
	return "not saved: " + visible(editorkit.TildePath(path, m.home)) +
		" changed since this tab read it (another edit, or `wt-model profile`); it was read again and nothing was written: make the change again"
}

// noteBusy says why a key that needs the table did nothing.
func noteBusy(status *string, writing bool, reading string) {
	switch {
	case writing || strings.HasSuffix(*status, reading):
	case *status == "":
		*status = reading
	default:
		*status += "\n" + reading
	}
}

// pairsText writes a string map as the form's "KEY=VALUE, KEY=VALUE" text,
// keys sorted, and says why it cannot when a key or value would not read
// back from it.
func pairsText(m map[string]string) (string, string) {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		v := m[k]
		if !oneLineSafe(k) || !oneLineSafe(v) || strings.Contains(k, "=") {
			return "", "(a value holds a comma or a line break: edit the file by hand)"
		}
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, ", "), ""
}

// oneLineSafe reports whether s reads back unchanged from a comma-separated
// one-line field.
func oneLineSafe(s string) bool {
	return !strings.ContainsRune(s, ',') && s == strings.TrimSpace(s) && visible(s) == s
}

// parsePairs reads the form's "KEY=VALUE, KEY=VALUE" text; field names the
// field in a refusal.
func parsePairs(field, s string) (map[string]string, error) {
	out := map[string]string{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok || k == "" {
			return nil, fmt.Errorf("%s %q: want KEY=VALUE, KEY=VALUE", field, part)
		}
		if _, dup := out[k]; dup {
			return nil, fmt.Errorf("%s %s given twice", field, k)
		}
		out[k] = v
	}
	return out, nil
}

// autoMatchValue is an automatic profile's match condition as the table
// shows it (`wt-model profile list`'s words).
func autoMatchValue(p profiles.Profile) string {
	switch p.Match {
	case "location":
		return "location=" + p.Location
	case "provider":
		return "provider=" + p.Provider
	case "model":
		return "model=" + p.Model
	}
	return fmt.Sprintf("match=%q (invalid)", p.Match)
}

// matchField is the value of p's own match tier.
func matchField(p profiles.Profile) string {
	switch p.Match {
	case "location":
		return p.Location
	case "provider":
		return p.Provider
	case "model":
		return p.Model
	}
	return ""
}

// mechanisms names the mechanisms p uses, in short.
func mechanisms(p profiles.Profile) string {
	var out []string
	if len(p.Env) > 0 {
		out = append(out, "env")
	}
	if len(p.Args) > 0 {
		out = append(out, "args")
	}
	if len(p.ConfigContent) > 0 {
		out = append(out, "config")
	}
	if len(p.ConfigDefaults) > 0 {
		out = append(out, "defaults")
	}
	if p.Wrapper != nil {
		out = append(out, "wrapper")
	}
	if len(out) == 0 {
		return "-"
	}
	return strings.Join(out, " ")
}

// sortedMapKeys lists a map's keys, sorted.
func sortedMapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// loadProfilesCmd reads profiles.toml once, off the update loop.
func (m *model) loadProfilesCmd() tea.Cmd {
	pr := &m.profiles
	pr.gen++
	pr.asked, pr.busy = true, true
	gen, load := pr.gen, m.opts.Profiles.withDefaults().Load
	return func() tea.Msg {
		f, err := load()
		return profilesLoadedMsg{gen: gen, file: f, err: err}
	}
}

const profilesReading = "reading profiles.toml..."

// applyProfiles takes a read: the rows replace the table, the cursor kept on
// the same row (or moved to the one a write named).
func (m *model) applyProfiles(msg profilesLoadedMsg) {
	pr := &m.profiles
	if msg.gen != pr.gen {
		return
	}
	at := pr.keep
	if at < 0 {
		at, _ = pr.table.selected()
	}
	pr.loaded, pr.busy, pr.keep = true, pr.writing, -1
	pr.status = strings.TrimSuffix(strings.TrimSuffix(pr.status, profilesReading), "\n")
	pr.file, pr.loadErr, pr.parseErr = msg.file, "", ""
	pr.store, pr.problems = profiles.Store{Enabled: true}, nil
	if msg.err != nil {
		pr.loadErr = visibleLines("profiles.toml not read: " + msg.err.Error())
	} else if st, err := profiles.ParseStore([]byte(msg.file.Text)); err != nil {
		pr.parseErr = visibleLines(err.Error())
	} else {
		pr.store = st
	}
	rows := make([][]string, len(pr.store.Profiles))
	pr.problems = make([]string, len(pr.store.Profiles))
	for i, p := range pr.store.Profiles {
		status := "ok"
		if err := profileadmin.CheckAuto(i, p); err != nil {
			status, pr.problems[i] = "error", visibleLines(err.Error())
		}
		rows[i] = []string{visible(p.Agent), visible(autoMatchValue(p)), mechanisms(p), status}
	}
	pr.table = buildPTable(m.theme, []string{"AGENT", "MATCH", "MECHANISMS", "STATUS"}, rows, pcMatch, []int{pcMech})
	pr.table.selectIdx(at)
}

// profilesHead is the line over the table: the enabled switch and the file.
func (m *model) profilesHead() []string {
	pr := &m.profiles
	if pr.parseErr != "" {
		return []string{editorkit.WrapText("profiles.toml does not parse, so it is shown with no rows and every change is refused: "+pr.parseErr+"; fix it by hand, then r", m.width)}
	}
	state := map[bool]string{true: "on", false: "off"}[pr.store.Enabled]
	return m.headWithPath("automatic profiles: "+state, pr.file.Path)
}

// headWithPath is lead and the file's path on one line when they fit, else
// lead and then the path broken after its slashes.
func (m *model) headWithPath(lead, path string) []string {
	if path == "" {
		return []string{lead}
	}
	p := visible(editorkit.TildePath(path, m.home))
	if one := lead + " · " + p; m.width <= 0 || utf8.RuneCountInString(one) <= m.width {
		return []string{one}
	}
	return append([]string{lead}, editorkit.BreakPath(p, m.width)...)
}

// profileDetail is the block under the table: the selected entry, its env
// keys and args, and its problem. short keeps the first line.
func (m *model) profileDetail(short bool) []string {
	pr := &m.profiles
	i, ok := pr.table.selected()
	if !ok || i >= len(pr.store.Profiles) {
		if pr.loaded && pr.parseErr == "" && pr.loadErr == "" && len(pr.store.Profiles) == 0 {
			return []string{"no automatic profiles: n adds one"}
		}
		return nil
	}
	p := pr.store.Profiles[i]
	lines := editorkit.Flow([]string{"profiles.toml[" + strconv.Itoa(i) + "]", "agent " + visible(p.Agent), visible(autoMatchValue(p))}, " · ", m.width)
	if short {
		return lines[:1]
	}
	if len(p.Env) > 0 {
		lines = append(lines, editorkit.Flow(append([]string{"env"}, visibleAll(sortedMapKeys(p.Env))...), " ", m.width)...)
	}
	if len(p.Args) > 0 {
		lines = append(lines, editorkit.Flow(append([]string{"args"}, visibleAll(p.Args)...), " ", m.width)...)
	}
	if p.Wrapper != nil {
		lines = append(lines, editorkit.Flow([]string{"wrapper", visible(p.Wrapper.Binary)}, " ", m.width)...)
	}
	if pr.problems[i] != "" {
		lines = append(lines, editorkit.Flow(strings.Fields("problem: "+pr.problems[i]), " ", m.width)...)
	}
	return lines
}

func visibleAll(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = visible(s)
	}
	return out
}

// profilesHints are the tab's key hints, fullest first.
var profilesHints = []string{
	"enter edit · n add · d remove · e on/off · r refresh · tab · q quit",
	"enter · n · d · e on/off · r · tab · q quit",
	"enter · n · d · e · r · tab · q",
}

func (m *model) profilesFrames() []tuilayout.ListFrame {
	pr := &m.profiles
	return m.pTabFrames(TabProfiles, m.pStatus(pr.loadErr, pr.status, pr.writing), m.profilesHead(), m.profileDetail(false), m.profileDetail(true), profilesHints)
}

// fitProfiles sizes the table while it is what is showing.
func (m *model) fitProfiles() {
	pr := &m.profiles
	if m.tab != TabProfiles || pr.phase != profilesList || m.width <= 0 || m.height <= 0 || !pr.loaded {
		return
	}
	pr.table.fit(m.width, m.height, m.profilesFrames())
}

// profilesView renders the Profiles tab.
func (m *model) profilesView() string {
	pr := &m.profiles
	switch pr.phase {
	case profilesRemove:
		q := "Remove profiles.toml[" + strconv.Itoa(pr.remove) + "]"
		if pr.remove < len(pr.store.Profiles) {
			p := pr.store.Profiles[pr.remove]
			q += " (agent " + visible(p.Agent) + ", " + visible(autoMatchValue(p)) + ")"
		}
		return m.pPromptView(TabProfiles, q+" from the wt-model home's profiles.toml? Every session stops applying it. [y/N]")
	case profilesForm:
		v, _ := m.pformRender(TabProfiles, pr.form)
		return v
	}
	return m.pTabView(TabProfiles, pr.loaded, &pr.table, m.profilesFrames(), m.pStatus(pr.loadErr, pr.status, pr.writing), profilesHints, "Reading profiles.toml...")
}

// profilesRefusal is why a write key does nothing, "" when it may write.
func (m *model) profilesRefusal() string {
	pr := &m.profiles
	switch {
	case pr.loadErr != "":
		return "nothing can be changed: profiles.toml was not read; r reads it again"
	case pr.parseErr != "":
		return "nothing can be changed: profiles.toml does not parse; fix it by hand, then r"
	}
	return ""
}

// updateProfiles handles a message while the Profiles tab is showing.
func (m *model) updateProfiles(msg tea.Msg) (tea.Model, tea.Cmd) {
	pr := &m.profiles
	switch pr.phase {
	case profilesForm:
		return m.updatePForm(TabProfiles, pr.form, msg, m.saveProfileForm, func() { pr.phase, pr.form = profilesList, nil })
	case profilesRemove:
		return m.updateProfileRemove(msg)
	}
	key, isKey := msg.(tea.KeyMsg)
	if !isKey {
		return m, nil
	}
	switch key.String() {
	case "q", "ctrl+c":
		return m.quit()
	case "tab":
		return m, m.switchTab()
	}
	if !pr.loaded {
		return m, nil
	}
	if !pr.busy {
		pr.status = ""
	}
	switch key.String() {
	case "r", "n", "enter", "d", "e":
		if pr.busy {
			noteBusy(&pr.status, pr.writing, profilesReading)
			return m, nil
		}
		if key.String() == "r" {
			pr.status = profilesReading
			return m, m.loadProfilesCmd()
		}
		if why := m.profilesRefusal(); why != "" {
			pr.status = why
			return m, nil
		}
	}
	switch key.String() {
	case "n":
		m.openProfileForm(-1)
		return m, nil
	case "enter":
		if i, ok := pr.table.selected(); ok {
			m.openProfileForm(i)
		}
		return m, nil
	case "d":
		if i, ok := pr.table.selected(); ok {
			pr.phase, pr.remove = profilesRemove, i
		}
		return m, nil
	case "e":
		on := !pr.store.Enabled
		state := map[bool]string{true: "on", false: "off"}[on]
		cur, _ := pr.table.selected()
		return m, m.startProfilesWrite("switching automatic profiles "+state+"...", "automatic profiles: "+state, func(src []byte) ([]byte, error) {
			return slotedit.SetEnabled(src, on)
		}, profilesList, cur)
	}
	var cmd tea.Cmd
	pr.table.list, cmd = pr.table.list.Update(msg)
	return m, cmd
}

// updateProfileRemove handles the remove prompt: y removes, anything else
// goes back.
func (m *model) updateProfileRemove(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	pr := &m.profiles
	switch key.String() {
	case "y", "Y":
		idx := pr.remove
		pr.phase = profilesList
		return m, m.startProfilesWrite("removing profiles.toml["+strconv.Itoa(idx)+"]...", "removed profiles.toml["+strconv.Itoa(idx)+"]", func(src []byte) ([]byte, error) {
			return slotedit.RemoveAuto(src, idx)
		}, profilesList, idx)
	case "ctrl+c":
		return m.quit()
	}
	pr.phase = profilesList
	return m, nil
}

// startProfilesWrite runs edit over the file in a command, guarded by the
// modification time of the tab's last read. from is the screen it starts
// from and stays on meanwhile; keep is the row to select after the re-read.
func (m *model) startProfilesWrite(doing, done string, edit func([]byte) ([]byte, error), from profilesPhase, keep int) tea.Cmd {
	pr := &m.profiles
	if from == profilesForm && pr.form != nil {
		pr.form.saving, pr.form.err = true, ""
	} else {
		pr.status = doing
	}
	pr.busy, pr.writing = true, true
	mtime, path, save := pr.file.MTime, pr.file.Path, m.opts.Profiles.withDefaults().Save
	return func() tea.Msg {
		backup, err := save(mtime, edit)
		return profileSavedMsg{done: done, backup: backup, path: path, err: err, from: from, keep: keep}
	}
}

// applyProfileSaved takes a write's outcome:
//
//   - the file changed since the tab read it: the refusal goes to the status,
//     the form (if any) closes (its entry index may name another entry now)
//     and the file is read again; nothing was written.
//   - any other refusal: the form keeps it on its error line (the list in
//     its status) and nothing is read again, so the guard still holds.
//   - a success: back to the list, what was done and the backup in the
//     status, the file read again.
//
// A quit held for the write is issued on success and called off on a
// refusal, which has to be read.
func (m *model) applyProfileSaved(msg profileSavedMsg) tea.Cmd {
	pr := &m.profiles
	pr.busy, pr.writing = false, false
	if msg.err != nil {
		m.refuseHeldQuit()
		if errors.Is(msg.err, slotedit.ErrChanged) {
			pr.phase, pr.form, pr.status, pr.keep = profilesList, nil, m.changedRefusal(msg.path), -1
			return m.loadProfilesCmd()
		}
		text := "not saved: " + visibleLines(msg.err.Error())
		if msg.from == profilesForm && pr.form != nil {
			pr.phase, pr.form.saving, pr.form.err = profilesForm, false, text
		} else {
			pr.phase, pr.status = profilesList, text
		}
		return nil
	}
	pr.phase, pr.form, pr.keep = profilesList, nil, msg.keep
	pr.status = m.savedLine(msg.done, msg.backup, msg.path)
	if m.quitPending {
		m.quitPending = false
		_, cmd := m.quit()
		return cmd
	}
	return m.loadProfilesCmd()
}

// focusProfileField focuses the Profiles form's current field.
func (m *model) focusProfileField() { m.profiles.form.focus() }

// openProfileForm opens the form for a new entry (idx < 0) or entry idx.
func (m *model) openProfileForm(idx int) {
	pr := &m.profiles
	var p profiles.Profile
	title := "Add an automatic profile"
	if idx >= 0 {
		p = pr.store.Profiles[idx]
		title = "Edit profiles.toml[" + strconv.Itoa(idx) + "]"
	}
	f := newPForm(idx >= 0, title, profileFormLabels)
	f.set(pfAgent, p.Agent, strings.Join(agentcaps.Names(), ", "))
	f.set(pfMatch, p.Match, "location, provider or model")
	f.set(pfValue, matchField(p), "the location, provider or model id it matches")
	env, envLock := pairsText(p.Env)
	f.set(pfEnv, env, "KEY=VALUE, KEY=VALUE")
	f.locked[pfEnv] = envLock
	args := strings.Join(p.Args, " ")
	f.set(pfArgs, args, "arguments, separated by spaces")
	for _, a := range p.Args {
		if a == "" || strings.ContainsFunc(a, unicode.IsSpace) || visible(a) != a {
			f.locked[pfArgs] = "(an argument holds a space: edit the file by hand)"
		}
	}
	f.set(pfComment, "", "a line written above the entry")
	if idx >= 0 {
		f.locked[pfComment] = "(comments are edited in the file)"
		if pr.problems[idx] != "" {
			f.note = pr.problems[idx]
		}
		for _, field := range []int{pfAgent, pfMatch, pfValue} {
			if visible(f.initial[field]) != f.initial[field] {
				f.locked[field] = "(holds a control character: edit the file by hand)"
			}
		}
	}
	f.help = []string{
		"match: location, provider or model; value: what it matches",
		"kept as they are: config_content, config_defaults, wrapper",
	}
	f.cursor = pfAgent
	if f.edit {
		f.cursor = pfValue
	}
	if !f.editable(f.cursor) {
		f.move(1)
	}
	pr.form, pr.formIdx, pr.phase = f, idx, profilesForm
	f.focus()
	f.resize(m.width)
}

// checkMatch refuses a match that is not one of the three tiers.
func checkMatch(match string) error {
	switch match {
	case "location", "provider", "model":
		return nil
	}
	return fmt.Errorf("match %q: use location, provider or model", match)
}

// saveProfileForm checks the form and starts the write, or shows why not.
// Only the fields that changed are written; the write itself judges the
// entry with the agents' checks under the file's lock.
func (m *model) saveProfileForm() tea.Cmd {
	pr := &m.profiles
	f := pr.form
	agent, match, value := f.value(pfAgent), f.value(pfMatch), f.value(pfValue)
	if f.changed(pfAgent) || !f.edit {
		if !agentcaps.Known(agent) {
			return f.fail(pfAgent, fmt.Sprintf("agent %q: use one of %s", agent, strings.Join(agentcaps.Names(), ", ")))
		}
	}
	if f.changed(pfMatch) || !f.edit {
		if err := checkMatch(match); err != nil {
			return f.fail(pfMatch, err.Error())
		}
	}
	if (f.changed(pfValue) || !f.edit) && value == "" {
		return f.fail(pfValue, "the value is empty: a profile with no value would match every launch")
	}
	var env map[string]string
	if f.changed(pfEnv) || !f.edit {
		var err error
		if env, err = parsePairs("env", f.value(pfEnv)); err != nil {
			return f.fail(pfEnv, err.Error())
		}
	}
	args := strings.Fields(f.value(pfArgs))
	if !f.edit {
		p := profiles.Profile{Agent: agent, Match: match}
		setMatch(&p, match, value)
		if len(env) > 0 {
			p.Env = env
		}
		if len(args) > 0 {
			p.Args = args
		}
		ap := slotedit.AutoProfile{Profile: p, Comment: f.value(pfComment)}
		keep := len(pr.store.Profiles)
		return m.startProfilesWrite("", "added an automatic profile for "+visible(agent), func(src []byte) ([]byte, error) {
			return slotedit.AddAuto(src, ap)
		}, profilesForm, keep)
	}
	var patch slotedit.AutoPatch
	changed := false
	if f.changed(pfAgent) {
		patch.Agent, changed = &agent, true
	}
	if f.changed(pfMatch) || f.changed(pfValue) {
		cur := pr.store.Profiles[pr.formIdx].Match
		if f.changed(pfMatch) {
			patch.Match, cur = &match, match
			if err := checkMatch(cur); err != nil {
				return f.fail(pfMatch, err.Error())
			}
			empty := ""
			patch.Location, patch.Provider, patch.Model = &empty, &empty, &empty
		}
		if err := checkMatch(cur); err != nil {
			return f.fail(pfMatch, err.Error()+": set the match first")
		}
		v := value
		switch cur {
		case "location":
			patch.Location = &v
		case "provider":
			patch.Provider = &v
		case "model":
			patch.Model = &v
		}
		changed = true
	}
	if f.changed(pfEnv) {
		patch.Env, changed = &env, true
	}
	if f.changed(pfArgs) {
		patch.Args, changed = &args, true
	}
	idx := pr.formIdx
	if !changed {
		pr.phase, pr.form, pr.status = profilesList, nil, "no change: profiles.toml["+strconv.Itoa(idx)+"]"
		return nil
	}
	return m.startProfilesWrite("", "saved profiles.toml["+strconv.Itoa(idx)+"]", func(src []byte) ([]byte, error) {
		return slotedit.SetAuto(src, idx, patch)
	}, profilesForm, idx)
}

// setMatch puts value in p's field for match.
func setMatch(p *profiles.Profile, match, value string) {
	switch match {
	case "location":
		p.Location = value
	case "provider":
		p.Provider = value
	case "model":
		p.Model = value
	}
}
