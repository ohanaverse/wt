package modeleditor

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/paginator"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/editorkit"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modeladmin"
	"github.com/ohanaverse/local-ai-setup/wt/internal/scores"
	"github.com/ohanaverse/local-ai-setup/wt/internal/themes"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tuilayout"
)

// The Aliases tab (#688): the registry's aliases as a table, with an add and
// edit form and a remove prompt over the same checks `wt-model alias set|rm`
// run. Decisions, recorded here because the issue left them open:
//
//   - It is a tab of its own, not a mode of the Models table (models_tab.go is
//     untouched).
//   - The form takes the targets as free text in the command's own syntax
//     ("model[:order], model[:order]"), validated by the real checks
//     (modeladmin.ParseAliasTargetsText, CheckAlias), not a picker.
//   - A save that makes the window smaller asks first, in the
//     command's own sentence (modeladmin.WindowChange.ShrinkSentence); only y
//     writes, and the write re-checks the window under the registry lock
//     (modeladmin.ShrinkGuard, set by startAliasWrite on every tab write).
//   - A remove is refused, with no prompt, while a client session uses the
//     alias or the sessions cannot be read. There is no override here:
//     `wt-model alias rm --force-in-use` is the way.
//   - Like the Models tab it only writes registry.toml; the one route sync is
//     the caller's, on quit (Result.RegistryChanged).

// The Aliases tab's columns, left to right.
const (
	acAlias = iota
	acContext
	acTargets
	acRouted
	acSessions
)

// aliasesDropOrder is what a narrow terminal gives up, first to go first.
// ALIAS, CTX and TARGETS are never dropped; the detail block shows the
// rest of the selected row.
var aliasesDropOrder = []int{acSessions, acRouted}

// aliasesMinTargets is the narrowest the TARGETS column is ever cut to.
const aliasesMinTargets = 12

// aliasesTableMin is the height the fuller layouts leave the table.
const aliasesTableMin = 5

// aliasesPhase is what the Aliases tab is showing.
type aliasesPhase int

const (
	aliasesList    aliasesPhase = iota
	aliasesForm                 // add / edit
	aliasesConfirm              // the shrink question over a save
	aliasesRemove               // the remove prompt
	// The screens about one alias (al.targetsID): the targets screen and its
	// prompt (aliases_targets.go), and the sync screens (aliases_sync.go).
	aliasesTargets  // its targets, reviewed
	aliasesPrompt   // one line of input over the targets screen (add, move)
	aliasesSyncPick // the alias to sync it from
	aliasesSyncDiff // the sync's diff and its question
)

// aliasesTab is the Aliases tab's state. Its rows come from one read run in a
// command (loadAliasesCmd); nothing here reads a file or dials a server in
// Update.
type aliasesTab struct {
	phase aliasesPhase
	list  list.Model
	cols  *tuilayout.Columns
	// tgtWidth is the longest targets text, the TARGETS column's width when
	// nothing is cut.
	tgtWidth int
	// cfg is what the last read loaded; the form validates against it
	// (the write checks again under the registry lock). Never nil once
	// loaded.
	cfg   *config.Config
	views []modeladmin.AliasView
	// routed is nil when the database was not read; routeWarn says why
	// (aliasesRoutesUnknown when the Routed dep gave no reason).
	routed    map[string]bool
	routeWarn string
	// sessions is the running server's per-alias count: nil with no server,
	// and sessErr set when a server runs whose sessions could not be read.
	sessions map[string]int
	sessErr  error
	// joiner scores a review's rows (nil: nothing is scored); scoresNote says
	// why scores or the catalog are unavailable ("" when fine, never starting
	// "scores: "); now is the clock. All three come from the last read.
	joiner     scores.Joiner
	scoresNote string
	now        func() time.Time

	asked, loaded bool
	gen, built    int
	busy, writing bool
	status        string
	loadErr       string
	selectID      string

	form *aliasForm
	// pending is the save the shrink question is about; wc its window change.
	pending modeladmin.AliasRequest
	wc      modeladmin.WindowChange
	// remove is the alias the remove prompt is about.
	remove string
	// targetsID is the alias the targets, prompt and sync screens are about;
	// tg is the targets screen's table of it.
	targetsID string
	tg        targetsScreen
	// confirmBack is the screen the shrink question goes back to on any key,
	// and the one a y writes from. aliasesList is its zero value, so every
	// path into aliasesConfirm sets it.
	confirmBack aliasesPhase
	// promptErr is the prompt's error line: a refusal of the write the
	// prompt started is shown there, the prompt still open.
	promptErr string
	// prompt is the add or move prompt over the targets screen; nil until a
	// or m opens one.
	prompt *targetPrompt
	// sync is the sync screens' state, about al.targetsID.
	sync syncScreen
}

// aliasesLoadedMsg carries one read of everything the tab shows.
type aliasesLoadedMsg struct {
	gen       int
	cfg       *config.Config
	err       error
	routed    map[string]bool
	routeWarn string
	sessions  map[string]int
	sessErr   error
	joiner    scores.Joiner
	// scoresNote is AliasDeps.Scores' line; now is AliasDeps.Now.
	scoresNote string
	now        func() time.Time
}

// aliasSavedMsg reports a SetAlias a screen of the tab started.
type aliasSavedMsg struct {
	id      string
	changed bool
	err     error
	// note is modeladmin.AliasOverrideNote for the resolved request: advice
	// shown with the "set" status, never a refusal.
	note string
	// from is the screen the write started from; applyAliasSaved routes the
	// outcome by it.
	from aliasesPhase
}

// aliasRemovedMsg reports a RemoveAliases the remove prompt confirmed.
type aliasRemovedMsg struct {
	id  string
	err error
}

// aliasRow adapts an alias view to a table row.
type aliasRow struct {
	view    modeladmin.AliasView
	targets string
	cells   []string
	cols    *tuilayout.Columns
}

func (r aliasRow) FilterValue() string              { return r.view.ID }
func (r aliasRow) Description() string              { return "" }
func (r aliasRow) TableColumns() *tuilayout.Columns { return r.cols }

// Title is the row's line; the TARGETS cell is drawn at the column's width
// of the moment, so a resize rebuilds nothing.
func (r aliasRow) Title() string {
	cells := slices.Clone(r.cells)
	w := r.cols.Widths[acTargets]
	cells[acTargets] = tuilayout.PadRunes(endCut(r.targets, w), w)
	return r.cols.Line(cells)
}

// visible is registry text with every control character replaced, so that
// no sequence in an id reaches the terminal.
func visible(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '?'
		}
		return r
	}, s)
}

// visibleLines is visible over each line of s: a multi-line text (an
// errors.Join of the registry's faults) keeps its line breaks, and nothing
// else that is a control character reaches the terminal.
func visibleLines(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = visible(l)
	}
	return strings.Join(lines, "\n")
}

// targetsText is a view's targets as the column shows them.
func targetsText(v modeladmin.AliasView) string {
	parts := make([]string, 0, len(v.Targets))
	for _, t := range v.Targets {
		parts = append(parts, strconv.Itoa(t.Order)+":"+t.Model)
	}
	return visible(strings.Join(parts, ","))
}

// loadAliasesCmd reads the config, LiteLLM's routes and the
// server's sessions once, off the update loop.
func (m *model) loadAliasesCmd() tea.Cmd {
	al := &m.aliases
	al.gen++
	al.asked, al.busy = true, true
	gen := al.gen
	deps, load := m.opts.Aliases.withDefaults(), m.opts.Models.withDefaults().Load
	return func() tea.Msg {
		ctx := context.Background()
		cfg, err := load()
		unloaded := cfg == nil
		if unloaded {
			cfg = &config.Config{}
		}
		msg := aliasesLoadedMsg{gen: gen, cfg: cfg, err: err}
		if unloaded {
			// No config came back, so whether a proxy pair is set is unknown:
			// the dep would read an empty config and say none is set.
			msg.routeWarn = aliasesRoutesConfigUnread
		} else {
			msg.routed, msg.routeWarn = deps.Routed(ctx, cfg)
		}
		msg.sessions, msg.sessErr = deps.Sessions(ctx)
		msg.joiner, msg.scoresNote = deps.Scores(ctx)
		msg.now = deps.Now
		return msg
	}
}

func buildAliasesList(theme themes.Theme, views []modeladmin.AliasView, cells [][]string, targets []string) (list.Model, *tuilayout.Columns, int) {
	aW, tW, cW, rW, sW := len("ALIAS"), len("TARGETS"), len("CTX"), len("ROUTED"), len("SESSIONS")
	for i := range views {
		aW = tuilayout.MaxRunes(aW, cells[i][acAlias])
		tW = tuilayout.MaxRunes(tW, targets[i])
		cW = tuilayout.MaxRunes(cW, cells[i][acContext])
	}
	cols := tuilayout.NewColumns(
		[]string{tuilayout.PadRunes("ALIAS", aW), tuilayout.PadRunes("CTX", cW), tuilayout.PadRunes("TARGETS", tW), tuilayout.PadRunes("ROUTED", rW), "SESSIONS"},
		[]int{aW, cW, tW, rW, sW}, 0, aliasesDropOrder,
	)
	items := make([]list.Item, len(views))
	for i, v := range views {
		c := cells[i]
		items[i] = aliasRow{view: v, targets: targets[i], cols: cols, cells: []string{
			tuilayout.PadRunes(c[acAlias], aW), tuilayout.PadRunes(c[acContext], cW), "", tuilayout.PadRunes(c[acRouted], rW), c[acSessions],
		}}
	}
	delegate := themes.ListDelegate(theme)
	delegate.ShowDescription = false
	delegate.SetSpacing(0)
	l := list.New(items, delegate, 0, 0)
	l.Title = cols.Header()
	tuilayout.StyleTableTitle(&l, theme.Token(themes.TokenDim))
	l.SetShowStatusBar(false)
	l.SetShowHelp(false)
	// No filter: a registry holds a handful of aliases, and the hints are
	// short enough at 40 columns without it.
	l.SetFilteringEnabled(false)
	l.DisableQuitKeybindings()
	labelPages(&l)
	return l, cols, tW
}

// labelPages makes l's pager say "page N of M" in place of bubbles' dots, an
// unlabeled "••" whose current page shows only in colour (#811). A list on
// one page draws no pager either way.
func labelPages(l *list.Model) {
	l.Paginator.Type = paginator.Arabic
	l.Paginator.ArabicFormat = "page %d of %d"
}

// selectedAlias is the row under the cursor.
func (m *model) selectedAlias() (modeladmin.AliasView, bool) {
	if !m.aliases.loaded {
		return modeladmin.AliasView{}, false
	}
	it, ok := m.aliases.list.SelectedItem().(aliasRow)
	return it.view, ok
}

const aliasesReading = "reading aliases..."

// aliasesRoutesUnknown is the footer when the routes came back unknown and
// the Routed dep gave no reason (#811), so a ROUTED column of "?" always has
// a line saying why.
const aliasesRoutesUnknown = "routes not read from LiteLLM's database; ROUTED shows ?"

// aliasesRoutesConfigUnread is the footer when the config did not load at all
// (the status above has its error), so the proxy pair was never looked for.
const aliasesRoutesConfigUnread = "routes not read: the config did not load, so the LiteLLM proxy pair is unknown; ROUTED shows ?"

// applyAliases takes a read's result: the rows replace the table with the
// cursor kept on the same alias (or moved to the one a save just wrote).
func (m *model) applyAliases(msg aliasesLoadedMsg) {
	al := &m.aliases
	if msg.gen != al.gen {
		return // a later read is on its way
	}
	keep := ""
	if v, ok := m.selectedAlias(); ok {
		keep = v.ID
	}
	if al.selectID != "" {
		keep = al.selectID
	}
	al.cfg, al.routed, al.routeWarn, al.sessions, al.sessErr = msg.cfg, msg.routed, msg.routeWarn, msg.sessions, msg.sessErr
	if al.routed == nil && al.routeWarn == "" {
		// Every ROUTED cell is "?": never leave it without a line saying why.
		al.routeWarn = aliasesRoutesUnknown
	}
	// The line can quote a path or a server's error: no control character
	// reaches the terminal (as for loadErr below).
	al.routeWarn = visibleLines(al.routeWarn)
	al.joiner, al.scoresNote, al.now = msg.joiner, msg.scoresNote, msg.now
	// A write still out keeps the tab busy: only its result frees it.
	al.loaded, al.busy, al.selectID = true, al.writing, ""
	al.status = strings.TrimSuffix(strings.TrimSuffix(al.status, aliasesReading), "\n")
	al.views = modeladmin.AliasViews(al.cfg)
	cells := make([][]string, len(al.views))
	targets := make([]string, len(al.views))
	for i, v := range al.views {
		window, sess, route := modeladmin.WindowCell(v.Context, v.ContextSource), "-", "?"
		switch {
		case al.sessErr != nil:
			sess = "?"
		case al.sessions != nil:
			sess = strconv.Itoa(al.sessions[v.ID])
		}
		if al.routed != nil {
			route = "no"
			if al.routed[v.ID] {
				route = "yes"
			}
		}
		cells[i] = []string{visible(v.ID), window, "", route, sess}
		targets[i] = targetsText(v)
	}
	al.list, al.cols, al.tgtWidth = buildAliasesList(m.theme, al.views, cells, targets)
	al.built++
	for i, it := range al.list.Items() {
		if it.(aliasRow).view.ID == keep {
			al.list.Select(i)
			break
		}
	}
	al.loadErr = ""
	if msg.err != nil {
		// The error and its hint can quote registry text, so the line is
		// made printable here, once.
		al.loadErr = "config load error: " + msg.err.Error()
		if hint := config.RegistryFixHint(msg.err); hint != "" {
			al.loadErr += " (" + hint + ")"
		}
		al.loadErr = visibleLines(al.loadErr)
	}
	if al.refreshesTargets() {
		// The screens about one alias (and the shrink question asked from
		// the targets screen) are rebuilt from the same read, or give way to
		// the list when the alias is no longer reviewable.
		m.refreshTargets()
	}
}

// aliasesStatus is the tab's status block: the host's load banner (unless
// the read has an error of its own), what the last action said, and the note
// that the LiteLLM routes are owed a sync once the registry was written.
func (m *model) aliasesStatus() string {
	al := &m.aliases
	banner := m.status
	if al.loadErr != "" {
		banner = ""
	}
	var parts []string
	for _, s := range []string{banner, al.loadErr, al.status} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	switch {
	case m.quitPending && al.writing:
		parts = append(parts, "quitting when the registry write is done...")
	case m.registryChanged:
		parts = append(parts, routesPending)
	}
	return editorkit.WrapText(strings.Join(parts, "\n"), m.width)
}

// aliasDetail is the block under the table: the selected alias's id, whole,
// the redirect it is, its targets whole, why the registry cannot use it, and
// what the columns could not say (sessions unreadable, window unknown). short
// keeps the first line only.
func (m *model) aliasDetail(short bool) []string {
	al := &m.aliases
	v, ok := m.selectedAlias()
	if !ok {
		if al.loaded && len(al.views) == 0 {
			return []string{"no aliases: n adds one"}
		}
		return nil
	}
	head := []string{visible(v.ID)}
	if v.RedirectTo != "" {
		head = append(head, "redirects to "+visible(v.RedirectTo))
	}
	if al.sessErr != nil {
		head = append(head, "sessions unreadable")
	}
	lines := editorkit.Flow(head, " · ", m.width)
	if short {
		return lines[:1]
	}
	if v.Context <= 0 && v.Limiting != "" {
		lines = append(lines, editorkit.Flow([]string{"window unknown:", visible(v.Limiting)}, " ", m.width)...)
	}
	parts := make([]string, 0, len(v.Targets))
	for _, t := range v.Targets {
		parts = append(parts, strconv.Itoa(t.Order)+":"+visible(t.Model))
	}
	if len(parts) > 0 {
		lines = append(lines, editorkit.Flow(slices.Concat([]string{"targets"}, parts), " ", m.width)...)
	}
	if a, found := al.cfg.AliasByID(v.ID); found {
		if err := config.AliasFault(al.cfg, a); err != nil {
			lines = append(lines, editorkit.Flow(strings.Fields("unusable: "+visible(err.Error())), " ", m.width)...)
		}
	}
	return lines
}

// aliasesHints are the tab's key hints, fullest first.
var aliasesHints = []string{
	"n add · enter edit · t targets · s sync · d remove · r refresh · tab · q quit",
	"n · enter · t · s · d · r · tab · q quit",
}

// aliasesFrames are the tab's layouts, fullest first: the tab bar, the
// status, the table, the selected row's detail, the routes warning and the
// key hints. What a short terminal gives up, in order: the blank lines, the
// routes warning, all but the detail's first line, the detail, the hints. The
// tab bar, the status and the table are never given up by choice.
func (m *model) aliasesFrames() []tuilayout.ListFrame {
	status := m.aliasesStatus()
	dim := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenDim))
	warn := ""
	if m.aliases.routeWarn != "" {
		warn = editorkit.WrapText(m.aliases.routeWarn, m.width)
	}
	build := func(spaced bool, detail []string, warn string, withHints bool) tuilayout.ListFrame {
		return func(listView string) string {
			gap := "\n"
			if spaced {
				gap = "\n\n"
			}
			out := m.tabBar(TabAliases) + gap
			if status != "" {
				out += status + gap
			}
			out += listView
			if len(detail) > 0 {
				out += "\n" + dim.Render(strings.Join(detail, "\n"))
			}
			if warn != "" {
				out += "\n" + dim.Render(warn)
			}
			if withHints {
				out += "\n" + dim.Render(editorkit.FitHints(m.width, aliasesHints))
			}
			return out
		}
	}
	all, one := m.aliasDetail(false), m.aliasDetail(true)
	var frames []tuilayout.ListFrame
	for _, f := range []tuilayout.ListFrame{build(true, all, warn, true), build(false, all, warn, true)} {
		if m.height <= 0 || m.height-(lipgloss.Height(f(""))-1) >= aliasesTableMin {
			frames = append(frames, f)
		}
	}
	return append(frames,
		build(false, all, "", true),
		build(false, one, "", true),
		build(false, nil, "", true),
		build(false, nil, "", false),
	)
}

func setTargetsColumn(cols *tuilayout.Columns, w int) {
	cols.Widths[acTargets] = w
	cols.Heads[acTargets] = tuilayout.PadRunes("TARGETS", w)
}

// fitAliases sizes the table to the room its frame leaves; Update calls it
// after every message, and it measures the list, so it runs only while the
// table is what is showing. TARGETS is cut to its floor (aliasesMinTargets)
// before any column is dropped (#811), the columns that fit are chosen at
// that width, and TARGETS then takes back the room they leave, up to its full
// width (the detail block shows the whole text). Choosing the columns with
// TARGETS at its full width let one long targets text drop ROUTED and
// SESSIONS at any width.
func (m *model) fitAliases() {
	al := &m.aliases
	if m.tab != TabAliases || al.phase != aliasesList || m.width <= 0 || m.height <= 0 || !al.loaded {
		return
	}
	setTargetsColumn(al.cols, min(al.tgtWidth, aliasesMinTargets))
	tuilayout.FitTo(&al.list, m.width, m.height, m.aliasesFrames()...)
	if len(al.list.Items()) == 0 {
		// FitTo fits the columns through the rows; with none the header
		// still has to fit.
		al.cols.Fit(al.list.Width())
	}
	need := max(al.cols.Width(), utf8.RuneCountInString(al.cols.Header())+tuilayout.TitleRoom)
	if spare := al.list.Width() - need; spare > 0 {
		setTargetsColumn(al.cols, min(al.tgtWidth, al.cols.Widths[acTargets]+spare))
	}
	al.list.Title = al.cols.Header()
}

// aliasesView renders the Aliases tab.
func (m *model) aliasesView() string {
	al := &m.aliases
	switch al.phase {
	case aliasesRemove:
		return m.aliasPromptView("Remove "+visible(al.remove)+" from the registry? Its LiteLLM routes go with it. [y/N]", aliasesPromptHints)
	case aliasesConfirm:
		return m.aliasPromptView(m.aliasShrinkQuestion(), aliasesPromptHints)
	case aliasesForm:
		return m.aliasFormView()
	case aliasesTargets:
		return m.targetsView()
	case aliasesPrompt:
		return m.targetPromptView()
	case aliasesSyncPick:
		return m.syncPickView()
	case aliasesSyncDiff:
		return m.syncDiffView()
	}
	if m.width <= 0 || m.height <= 0 {
		return m.tabBar(TabAliases)
	}
	if !al.loaded {
		return m.tabBar(TabAliases) + "\n\n" + "Reading aliases..."
	}
	view := tuilayout.DrawnFrame(&al.list, m.height, m.aliasesFrames()...)(al.list.View())
	status := m.aliasesStatus()
	if status == "" || lipgloss.Height(view) <= m.height {
		return view
	}
	// A status taller than the screen has it to itself, as on the Models tab.
	dim := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenDim))
	return tuilayout.MessageAlone(m.tabBar(TabAliases), status, editorkit.FitHints(m.width, aliasesHints), m.width, m.height, dim)
}

// aliasesPromptHints are the key hints under a y/N question.
var aliasesPromptHints = []string{"y yes · any other key no", "y · n"}

// aliasPromptView is a question with the screen to itself.
func (m *model) aliasPromptView(question string, hints []string) string {
	dim := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenDim))
	return tuilayout.MessageAlone(m.tabBar(TabAliases), editorkit.WrapText(question, m.width), editorkit.FitHints(m.width, hints), m.width, m.height, dim)
}

// aliasShrinkQuestion is the question over a save that makes the window
// smaller: the command's own sentence, then the ask. The note is worked out
// over the resolved request: an Edit request's own Targets are never read.
func (m *model) aliasShrinkQuestion() string {
	al := &m.aliases
	count := -1
	if al.sessErr == nil && al.sessions != nil {
		count = al.sessions[al.pending.ID]
	}
	q := al.wc.ShrinkSentence(visible(al.pending.ID), count) + ". "
	if resolved, err := modeladmin.ResolveRequest(al.cfg, al.pending); err == nil {
		if note := modeladmin.AliasOverrideNote(al.cfg, resolved); note != "" {
			q += visible(note) + ". "
		}
	}
	return q + "Set it anyway? [y/N]"
}

// noteAliasesBusy says why a key that needs the table did nothing: a read or a
// write is out.
func (m *model) noteAliasesBusy() {
	al := &m.aliases
	switch {
	case al.writing || strings.HasSuffix(al.status, aliasesReading):
	case al.status == "":
		al.status = aliasesReading
	default:
		al.status += "\n" + aliasesReading
	}
}

// updateAliases handles a message while the Aliases tab is showing.
func (m *model) updateAliases(msg tea.Msg) (tea.Model, tea.Cmd) {
	al := &m.aliases
	switch al.phase {
	case aliasesForm:
		return m.updateAliasForm(msg)
	case aliasesConfirm:
		return m.updateAliasConfirm(msg)
	case aliasesRemove:
		return m.updateAliasRemove(msg)
	case aliasesTargets:
		return m.updateTargets(msg)
	case aliasesPrompt:
		return m.updateTargetPrompt(msg)
	case aliasesSyncPick:
		return m.updateSyncPick(msg)
	case aliasesSyncDiff:
		return m.updateSyncDiff(msg)
	}
	key, isKey := msg.(tea.KeyMsg)
	if !isKey {
		return m, nil
	}
	if !al.loaded {
		switch key.String() {
		case "q", "ctrl+c":
			return m.quit()
		case "tab":
			return m, m.switchTab()
		}
		return m, nil
	}
	if !al.busy {
		al.status = ""
	}
	switch key.String() {
	case "q", "ctrl+c":
		return m.quit()
	case "tab":
		return m, m.switchTab()
	case "r":
		if al.busy {
			m.noteAliasesBusy()
			return m, nil
		}
		al.status = aliasesReading
		return m, m.loadAliasesCmd()
	case "n":
		if al.busy {
			m.noteAliasesBusy()
			return m, nil
		}
		m.openAliasForm(nil)
		return m, nil
	case "enter":
		if al.busy {
			m.noteAliasesBusy()
			return m, nil
		}
		if v, ok := m.selectedAlias(); ok {
			if v.RedirectTo != "" {
				// The writer's own refusal, before a form that could not save.
				al.status = visibleLines(modeladmin.CheckAlias(al.cfg, modeladmin.AliasRequest{ID: v.ID, Targets: v.Targets}).Error())
				return m, nil
			}
			m.openAliasForm(&v)
		}
		return m, nil
	case "t":
		if al.busy {
			m.noteAliasesBusy()
			return m, nil
		}
		m.openTargets()
		return m, nil
	case "s":
		if al.busy {
			m.noteAliasesBusy()
			return m, nil
		}
		m.openSync()
		return m, nil
	case "d":
		v, ok := m.selectedAlias()
		switch {
		case al.busy:
			m.noteAliasesBusy()
		case !ok:
		case al.sessErr != nil:
			al.status = "not removed: the running model server's client sessions could not be read, so " + visible(v.ID) + " may be in use; `wt-model alias rm --force-in-use` overrides"
		case al.sessions[v.ID] > 0:
			al.status = "not removed: " + visible(v.ID) + " is used by " + strconv.Itoa(al.sessions[v.ID]) + " client session(s); `wt-model alias rm --force-in-use` overrides"
		default:
			al.phase, al.remove = aliasesRemove, v.ID
		}
		return m, nil
	}
	var cmd tea.Cmd
	al.list, cmd = al.list.Update(msg)
	return m, cmd
}

// updateAliasRemove handles the remove prompt: y removes, anything else goes
// back.
func (m *model) updateAliasRemove(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	al := &m.aliases
	switch key.String() {
	case "y", "Y":
		id := al.remove
		al.phase, al.busy, al.writing, al.status = aliasesList, true, true, "removing "+visible(id)+"..."
		return m, func() tea.Msg {
			// A registry write takes a file lock, so it is not for Update.
			_, err := modeladmin.RemoveAliases([]string{id})
			return aliasRemovedMsg{id: id, err: err}
		}
	case "ctrl+c":
		return m.quit()
	}
	al.phase = aliasesList
	return m, nil
}

// updateAliasConfirm handles the shrink question over a save: only y writes;
// every key goes back to the screen that asked it (al.confirmBack).
func (m *model) updateAliasConfirm(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	al := &m.aliases
	switch key.String() {
	case "y", "Y":
		al.phase = al.confirmBack
		return m, m.startAliasWrite(al.pending, al.wc, al.confirmBack)
	case "ctrl+c":
		return m.quit()
	}
	al.phase = al.confirmBack
	return m, nil
}

// startAliasWrite writes req in a command: SetAlias resolves and checks it
// again under the registry lock, and its Guard re-checks the window there
// (modeladmin.ShrinkGuard), so a shrink other than the one wc says was asked
// about (or any shrink, when none was) is refused, not written. from is the
// screen the write starts from and stays on meanwhile, so a refusal is read
// there (applyAliasSaved); the form is marked saving (the prompt reads
// al.writing) and the targets screen says so in its status. The override
// note is worked out over the resolved request (an Edit request's own Targets
// are never read); a request that cannot be resolved is refused at once, the
// same way, with nothing written.
func (m *model) startAliasWrite(req modeladmin.AliasRequest, wc modeladmin.WindowChange, from aliasesPhase) tea.Cmd {
	al := &m.aliases
	req.Guard = modeladmin.ShrinkGuard(req, false, wc.Shrinks, wc.Old, wc.New)
	resolved, err := modeladmin.ResolveRequest(al.cfg, req)
	if err != nil {
		return m.applyAliasSaved(aliasSavedMsg{id: req.ID, err: err, from: from})
	}
	note := modeladmin.AliasOverrideNote(al.cfg, resolved)
	switch {
	case from == aliasesForm && al.form != nil:
		al.form.saving, al.form.err = true, ""
	case from == aliasesTargets:
		al.status = "saving " + visible(req.ID) + "..."
	}
	al.busy, al.writing = true, true
	return func() tea.Msg {
		changed, err := modeladmin.SetAlias(req)
		return aliasSavedMsg{id: req.ID, changed: changed, err: err, note: note, from: from}
	}
}

// applyAliasSaved takes a save's outcome and re-reads, a refusal too (the
// usual reason is another program changing the registry since the read, and
// the next try must be judged on what is there). Where it lands depends on
// the screen the write started from (msg.from):
//
//   - a refusal, worded for the tab (formSaveError) and made printable
//     (visibleLines, so a multi-line refusal keeps its breaks) after
//     "not saved: ": the form keeps it on its error line, the
//     prompt on its own, the targets screen in the status; the sync diff goes
//     back to the list with it in
//     the status. A quit held for the write is called off: the refusal has to
//     be read.
//   - a success: the form and the sync diff go back to the list with the
//     cursor on the alias; the prompt and the targets screen go back to the
//     targets screen, still open. A held quit is issued.
func (m *model) applyAliasSaved(msg aliasSavedMsg) tea.Cmd {
	al := &m.aliases
	al.busy, al.writing = false, false
	if msg.err != nil {
		// The refusal names registry text (ids another program wrote), so it
		// is made printable here, once, for every screen that draws it.
		text := "not saved: " + visibleLines(formSaveError(msg.err))
		switch {
		case msg.from == aliasesForm && al.form != nil:
			al.phase = aliasesForm
			al.form.saving, al.form.err = false, text
		case msg.from == aliasesPrompt:
			al.phase, al.promptErr = aliasesPrompt, text
		case msg.from == aliasesTargets:
			al.phase, al.status = aliasesTargets, text
		default:
			al.phase, al.form, al.targetsID, al.status = aliasesList, nil, "", text
		}
		m.refuseHeldQuit()
		return m.loadAliasesCmd()
	}
	al.selectID, al.promptErr = msg.id, ""
	switch msg.from {
	case aliasesPrompt, aliasesTargets:
		al.phase = aliasesTargets
	default:
		al.phase, al.form, al.targetsID = aliasesList, nil, ""
	}
	if msg.changed {
		m.registryChanged = true
		al.status = "set " + visible(msg.id)
		if msg.note != "" {
			al.status += "\n" + visible(msg.note)
		}
		// The Models tab's rows are stale now (a model's alias guard): its
		// next visit reads again.
		m.models.asked = false
		m.slots.asked = false
	} else {
		al.status = "no change: " + visible(msg.id)
	}
	if m.quitPending {
		m.quitPending = false
		_, cmd := m.quit()
		return cmd
	}
	return m.loadAliasesCmd()
}

// applyAliasRemoved takes a removal's outcome and re-reads, a refusal too: the
// usual reason is that another program took the alias first, and the table
// would go on showing it.
func (m *model) applyAliasRemoved(msg aliasRemovedMsg) tea.Cmd {
	al := &m.aliases
	al.busy, al.writing = false, false
	if msg.err != nil {
		al.status = "not removed: " + visibleLines(msg.err.Error())
		m.refuseHeldQuit()
		return m.loadAliasesCmd()
	}
	m.registryChanged = true
	m.models.asked = false
	m.slots.asked = false
	al.status = "removed " + visible(msg.id)
	if m.quitPending {
		m.quitPending = false
		_, cmd := m.quit()
		return cmd
	}
	return m.loadAliasesCmd()
}
