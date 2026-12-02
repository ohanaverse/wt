package modeleditor

import (
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/ohanaverse/local-ai-setup/wt/internal/editorkit"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modeladmin"
	"github.com/ohanaverse/local-ai-setup/wt/internal/themes"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tuilayout"
)

// The Aliases tab's targets screen (#806): one alias's targets (al.targetsID)
// as a table, with the tier, the prices and the window an operator weighs
// when ordering or replacing a target, and its per-target edits: a adds a
// target and m moves one to another order, each through a one-line prompt
// (aliasesPrompt); x removes the selected target with no prompt. Each edit is
// an AliasRequest.Edit, so the writer applies it to the targets it finds
// under the registry lock, never to this screen's read.

// The targets screen's columns, left to right.
const (
	tcOrd = iota
	tcModel
	tcTier
	tcConf
	tcPrice
	tcPriced
	tcWindow
)

// targetsDropOrder is what a narrow terminal gives up, first to go first.
// ORD, MODEL and TIER are never dropped; the detail block under the table
// carries what the others held for the selected target.
var targetsDropOrder = []int{tcPriced, tcConf, tcPrice, tcWindow}

// targetsMinModel is the narrowest the MODEL column is ever cut to.
const targetsMinModel = 12

// targetsScreen is the targets screen's table, built from the last read by
// buildTargets.
type targetsScreen struct {
	list list.Model
	// cols is nil until a table is built.
	cols *tuilayout.Columns
	// modelWidth is the longest model id, the MODEL column's width when
	// nothing is cut.
	modelWidth int
}

// targetRow adapts a target review to a table row.
type targetRow struct {
	review modeladmin.TargetReview
	// model is the id as drawn (visible).
	model string
	cells []string
	cols  *tuilayout.Columns
}

func (r targetRow) FilterValue() string              { return r.review.Model }
func (r targetRow) Description() string              { return "" }
func (r targetRow) TableColumns() *tuilayout.Columns { return r.cols }

// Title is the row's line; the MODEL cell is drawn at the column's width of
// the moment, so a resize rebuilds nothing.
func (r targetRow) Title() string {
	cells := slices.Clone(r.cells)
	w := r.cols.Widths[tcModel]
	cells[tcModel] = tuilayout.PadRunes(middleCut(r.model, w), w)
	return r.cols.Line(cells)
}

// money is a price to two decimals.
func money(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }

// moneyOr is a price to two decimals, or "-" when it is absent.
func moneyOr(p *float64) string {
	if p == nil {
		return "-"
	}
	return money(*p)
}

// periodSuffix is the cell's short form of a subscription period: "/mo" or
// "/yr", nothing for a period the registry does not state (or one this build
// does not know), so the price alone still shows.
func periodSuffix(period string) string {
	switch period {
	case "month":
		return "/mo"
	case "year":
		return "/yr"
	}
	return ""
}

// periodWords is the detail's form of a subscription period: " per month" or
// " per year", nothing for an unstated or unknown one.
func periodWords(period string) string {
	switch period {
	case "month", "year":
		return " per " + period
	}
	return ""
}

// priceCell is the IN/OUT cell: the input and output prices per million to
// two decimals ("-" for an absent one), "*" after them when a time_prices row
// also applies at some hours; a subscription model's subscription price
// instead.
func priceCell(r modeladmin.TargetReview) string {
	if r.Subscription != nil {
		return "sub " + money(*r.Subscription) + periodSuffix(r.SubscriptionPeriod)
	}
	s := moneyOr(r.Input) + "/" + moneyOr(r.Output)
	if r.TimePriced {
		s += "*"
	}
	return s
}

// pricedCell is the PRICED cell: how long before now the prices were stamped
// (pricing_updated_at), in whole days, or in whole hours under a day; "-"
// when the registry has no stamp. A stamp after now reads 0h.
func pricedCell(r modeladmin.TargetReview, now time.Time) string {
	if !r.HasPricedAt {
		return "-"
	}
	age := max(now.Sub(r.PricedAt), 0)
	if age >= 24*time.Hour {
		return strconv.Itoa(int(age/(24*time.Hour))) + "d"
	}
	return strconv.Itoa(int(age/time.Hour)) + "h"
}

// targetWindowCell is the WINDOW cell: the model's window abbreviated as
// every admin table draws one (modeladmin.WindowCell: 262k, 1M, the default's
// "*", "-" when unknown), then "!" when it is below the alias's window; "-"
// for a target the registry has no model for. The detail's sentence keeps
// the exact number.
func targetWindowCell(r modeladmin.TargetReview) string {
	if !r.Known {
		return "-"
	}
	s := modeladmin.WindowCell(r.Window.Tokens, r.Window.Source)
	if r.BelowAlias {
		s += "!"
	}
	return s
}

func buildTargetsList(theme themes.Theme, reviews []modeladmin.TargetReview, now time.Time) (list.Model, *tuilayout.Columns, int) {
	heads := []string{"ORD", "MODEL", "TIER", "CONF", "IN/OUT", "PRICED", "WINDOW"}
	widths := make([]int, len(heads))
	for i, h := range heads {
		widths[i] = len(h)
	}
	rows := make([][]string, len(reviews))
	models := make([]string, len(reviews))
	for i, r := range reviews {
		models[i] = visible(r.Model)
		rows[i] = []string{strconv.Itoa(r.Order), "", visible(r.Score), visible(dash(r.Confidence)), priceCell(r), pricedCell(r, now), targetWindowCell(r)}
		for c, cell := range rows[i] {
			widths[c] = tuilayout.MaxRunes(widths[c], cell)
		}
		widths[tcModel] = tuilayout.MaxRunes(widths[tcModel], models[i])
	}
	padded := make([]string, len(heads))
	for i, h := range heads {
		padded[i] = tuilayout.PadRunes(h, widths[i])
	}
	padded[tcWindow] = heads[tcWindow]
	cols := tuilayout.NewColumns(padded, widths, 0, targetsDropOrder)
	items := make([]list.Item, len(reviews))
	for i, r := range reviews {
		cells := make([]string, len(heads))
		for c, cell := range rows[i] {
			if c == tcWindow {
				cells[c] = cell
				continue
			}
			cells[c] = tuilayout.PadRunes(cell, widths[c])
		}
		items[i] = targetRow{review: r, model: models[i], cells: cells, cols: cols}
	}
	delegate := themes.ListDelegate(theme)
	delegate.ShowDescription = false
	delegate.SetSpacing(0)
	l := list.New(items, delegate, 0, 0)
	l.Title = cols.Header()
	tuilayout.StyleTableTitle(&l, theme.Token(themes.TokenDim))
	l.SetShowStatusBar(false)
	l.SetShowHelp(false)
	// No filter: an alias holds a handful of targets.
	l.SetFilteringEnabled(false)
	l.DisableQuitKeybindings()
	labelPages(&l)
	return l, cols, widths[tcModel]
}

// aliasesNow is the tab's clock: the one the last read carried.
func (m *model) aliasesNow() time.Time {
	if m.aliases.now == nil {
		return time.Now()
	}
	return m.aliases.now()
}

// selectedTarget is the target under the targets screen's cursor.
func (m *model) selectedTarget() (modeladmin.TargetReview, bool) {
	if m.aliases.tg.cols == nil {
		return modeladmin.TargetReview{}, false
	}
	it, ok := m.aliases.tg.list.SelectedItem().(targetRow)
	return it.review, ok
}

// buildTargets builds the targets table of al.targetsID from the last read,
// keeping the cursor on the same model when it is still a target; when it is
// gone (x removed it), on the first of the rows that followed it that is still
// there, else on the last row.
func (m *model) buildTargets() {
	al := &m.aliases
	keep, after := "", []string(nil)
	if r, ok := m.selectedTarget(); ok {
		keep = r.Model
		for _, it := range al.tg.list.Items()[al.tg.list.Index()+1:] {
			after = append(after, it.(targetRow).review.Model)
		}
	}
	reviews := modeladmin.TargetReviews(al.cfg, al.targetsID, al.joiner)
	al.tg.list, al.tg.cols, al.tg.modelWidth = buildTargetsList(m.theme, reviews, m.aliasesNow())
	items := al.tg.list.Items()
	at := func(model string) int {
		return slices.IndexFunc(items, func(it list.Item) bool { return it.(targetRow).review.Model == model })
	}
	if keep == "" || len(items) == 0 {
		return
	}
	i := at(keep)
	for _, next := range after {
		if i >= 0 {
			break
		}
		i = at(next)
	}
	if i < 0 {
		i = len(items) - 1
	}
	al.tg.list.Select(i)
}

// openTargets opens the targets screen of the alias under the list's cursor,
// or says in the status why it cannot: a redirect has no targets of its own,
// and a malformed alias is repaired on the form first.
func (m *model) openTargets() {
	al := &m.aliases
	v, ok := m.selectedAlias()
	if !ok {
		return
	}
	if why := m.targetsRefusal(v.ID, false); why != "" {
		al.status = why
		return
	}
	al.tg = targetsScreen{}
	al.phase, al.targetsID, al.promptErr = aliasesTargets, v.ID, ""
	m.buildTargets()
}

// targetsRefusal is why the targets screen cannot show id ("" when it can).
// reread words it for a screen that was open when a read found the alias
// changed.
func (m *model) targetsRefusal(id string, reread bool) string {
	al := &m.aliases
	a, ok := al.cfg.AliasByID(id)
	name := visible(id)
	switch {
	case !ok && al.loadErr != "":
		return name + " could not be read"
	case !ok:
		return name + " was removed"
	case a.RedirectTo != "" && reread:
		return name + " is now a redirect to " + visible(a.RedirectTo)
	case a.RedirectTo != "":
		return name + " is a redirect to " + visible(a.RedirectTo) + ": open that one"
	case a.Malformed != "":
		return name + " is malformed (" + visible(a.Malformed) + "): open it with enter to repair it"
	case len(al.cfg.AliasTargets(a)) == 0:
		return name + " has no targets"
	}
	return ""
}

// overTargets is true for the screens about al.targetsID: the targets screen
// and the prompt and sync screens drawn from it.
func overTargets(p aliasesPhase) bool {
	switch p {
	case aliasesTargets, aliasesPrompt, aliasesSyncPick, aliasesSyncDiff:
		return true
	}
	return false
}

// refreshesTargets is true when a read must refresh the screens about
// al.targetsID: one of them shows (overTargets), or the shrink question asked
// from the targets screen does, which goes back to that screen's table.
func (al *aliasesTab) refreshesTargets() bool {
	return overTargets(al.phase) || al.phase == aliasesConfirm && al.confirmBack == aliasesTargets
}

// refreshTargets takes a read while a screen about al.targetsID is open: the
// table is built again (the sync screens are read again: refreshSync), or,
// when the alias is gone, now a redirect, malformed or without targets, the
// tab goes back to the list with the cursor on it and the reason in the
// status (after whatever the status already said, such as the write's
// refusal that found it gone). A refusal on the prompt's error line goes to
// the status with it, ahead of the reason (#811): the prompt closes, and the
// operator still reads what became of the edit and then why the screen went.
func (m *model) refreshTargets() {
	al := &m.aliases
	why := m.targetsRefusal(al.targetsID, true)
	switch {
	case why != "":
		if al.phase == aliasesPrompt && al.promptErr != "" {
			why = al.promptErr + "\n" + why
		}
		m.leaveForList(why)
	case al.phase == aliasesSyncPick || al.phase == aliasesSyncDiff:
		m.refreshSync()
	default:
		m.buildTargets()
	}
}

// targetsHints are the targets screen's key hints, fullest first.
var targetsHints = []string{
	"a add · x remove · m move · r refresh · esc back · q quit",
	"a · x · m · r · esc back · q quit",
}

// targetsHintsTiny is the shortest of the hints, after an alias id cut to
// leave it whole.
const targetsHintsTiny = "a · x · m · r · esc · q"

// targetsHintLine is the targets screen's key hints, led by the alias's id
// when the detail drawn does not name it (named false): a short terminal
// gives up the detail's alias line first, and nothing else on the screen said
// which alias it reviews (#811). An id too long for any of the lines is cut
// in the middle, so the keys stay whole.
func (m *model) targetsHintLine(named bool) string {
	if named {
		return editorkit.FitHints(m.width, targetsHints)
	}
	id := visible(m.aliases.targetsID)
	hints := make([]string, 0, len(targetsHints)+1)
	for _, h := range targetsHints {
		hints = append(hints, id+" · "+h)
	}
	keys := " · " + targetsHintsTiny
	hints = append(hints, middleCut(id, max(m.width-utf8.RuneCountInString(keys), 1))+keys)
	return editorkit.FitHints(m.width, hints)
}

// targetsPart is one block of the detail under the targets table; drop is
// its place in what a short terminal gives up, lowest first.
type targetsPart struct {
	drop  int
	lines []string
}

// targetsDetail is the block under the table, in the order drawn: the alias
// and its window with its source; the selected target's whole id, its tier's
// label and confidence; its window (with the default's "*") and whether it is
// below the alias's; its price; its pricing stamp; and the line saying why
// scores are unavailable. Each carries what a dropped column held. A short
// terminal gives up the alias line first, then the scores line, the stamp,
// the price, the window, and the id last.
func (m *model) targetsDetail(now time.Time) []targetsPart {
	al := &m.aliases
	w := m.width
	var parts []targetsPart
	if i := slices.IndexFunc(al.views, func(v modeladmin.AliasView) bool { return v.ID == al.targetsID }); i >= 0 {
		v := al.views[i]
		window := "window unknown"
		if v.Context > 0 {
			window = "window " + modeladmin.WindowText(v.Context) + " (" + string(v.ContextSource) + ")"
		}
		parts = append(parts, targetsPart{0, editorkit.Flow([]string{visible(v.ID), window}, " · ", w)})
	}
	if r, ok := m.selectedTarget(); ok {
		head := []string{visible(r.Model)}
		if r.Label != "" {
			head = append(head, visible(r.Label))
		}
		if r.Confidence != "" {
			head = append(head, visible(r.Confidence)+" confidence")
		}
		parts = append(parts, targetsPart{5, editorkit.Flow(head, " · ", w)})
		if !r.Known {
			parts = append(parts, targetsPart{4, editorkit.Flow([]string{"names no registry model"}, " ", w)})
		} else {
			win := []string{"window " + modeladmin.WindowMarked(r.Window.Tokens, r.Window.Source)}
			if r.BelowAlias {
				win = append(win, "below the alias window")
			}
			parts = append(parts,
				targetsPart{4, editorkit.Flow(win, " · ", w)},
				targetsPart{3, editorkit.Flow(priceDetail(r), " · ", w)},
				targetsPart{2, editorkit.Flow(pricedDetail(r, now), " ", w)},
			)
		}
	}
	if al.scoresNote != "" {
		parts = append(parts, targetsPart{1, strings.Split(editorkit.WrapText("scores: "+visible(al.scoresNote), w), "\n")})
	}
	return parts
}

// priceDetail is the detail's price line, as units for Flow: the
// subscription price, or the per-million figures the registry states, and
// whether a time_prices row also applies.
func priceDetail(r modeladmin.TargetReview) []string {
	if r.Subscription != nil {
		return []string{"subscription " + money(*r.Subscription) + periodWords(r.SubscriptionPeriod)}
	}
	var units []string
	if r.Input == nil && r.Cache == nil && r.Output == nil {
		units = append(units, "no flat price")
	} else {
		units = append(units, "per million: in "+moneyOr(r.Input))
		if r.Cache != nil {
			units = append(units, "cache "+money(*r.Cache))
		}
		units = append(units, "out "+moneyOr(r.Output))
	}
	if r.TimePriced {
		units = append(units, "time-priced at some hours")
	}
	return units
}

// pricedDetail is the detail's pricing stamp line, as units for Flow.
func pricedDetail(r modeladmin.TargetReview, now time.Time) []string {
	if !r.HasPricedAt {
		return []string{"pricing_updated_at", "none"}
	}
	return []string{"pricing_updated_at", r.PricedAt.UTC().Format("2006-01-02 15:04"), "(" + pricedCell(r, now) + " ago)"}
}

// targetsFrames are the targets screen's layouts, fullest first: the tab bar,
// the status, the table, the detail and the key hints. What a short terminal
// gives up, in order: the blank lines, the detail's parts (targetsDetail
// says in which order), the hints. The tab bar, the status, the header and
// the table are never given up by choice. Once the detail's alias line is
// given up, the hints name the alias (targetsHintLine).
func (m *model) targetsFrames() []tuilayout.ListFrame {
	status := m.aliasesStatus()
	dim := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenDim))
	parts := m.targetsDetail(m.aliasesNow())
	// detail is the parts kept at cut, and whether the alias line (the one
	// part of drop 0) is among them.
	detail := func(cut int) (lines []string, named bool) {
		for _, p := range parts {
			if p.drop >= cut {
				lines = append(lines, p.lines...)
				named = named || p.drop == 0
			}
		}
		return lines, named
	}
	build := func(spaced bool, detail []string, named, withHints bool) tuilayout.ListFrame {
		return func(listView string) string {
			gap := "\n"
			if spaced {
				gap = "\n\n"
			}
			out := tabBar(m.theme, TabAliases) + gap
			if status != "" {
				out += status + gap
			}
			out += listView
			if len(detail) > 0 {
				out += "\n" + dim.Render(strings.Join(detail, "\n"))
			}
			if withHints {
				out += "\n" + dim.Render(m.targetsHintLine(named))
			}
			return out
		}
	}
	all, named := detail(0)
	var frames []tuilayout.ListFrame
	for _, f := range []tuilayout.ListFrame{build(true, all, named, true), build(false, all, named, true)} {
		if m.height <= 0 || m.height-(lipgloss.Height(f(""))-1) >= aliasesTableMin {
			frames = append(frames, f)
		}
	}
	// One part fewer at a time; the last of these has no detail at all.
	maxDrop := 0
	for _, p := range parts {
		maxDrop = max(maxDrop, p.drop)
	}
	for cut := 0; cut <= maxDrop+1; cut++ {
		lines, named := detail(cut)
		frames = append(frames, build(false, lines, named, true))
	}
	return append(frames, build(false, nil, false, false))
}

func setTargetModelColumn(cols *tuilayout.Columns, w int) {
	cols.Widths[tcModel] = w
	cols.Heads[tcModel] = tuilayout.PadRunes("MODEL", w)
}

// fitTargets sizes the targets table to the room its frame leaves, as
// fitAliases does the list: MODEL is cut to its floor (targetsMinModel)
// before any column is dropped (#811), the columns that fit are chosen at
// that width, and MODEL then takes back the room they leave, up to its full
// width. A long id costs the other columns nothing while it can still be cut;
// the detail shows it whole.
func (m *model) fitTargets() {
	al := &m.aliases
	if m.tab != TabAliases || al.phase != aliasesTargets || m.width <= 0 || m.height <= 0 || !al.loaded || al.tg.cols == nil {
		return
	}
	cols := al.tg.cols
	setTargetModelColumn(cols, min(al.tg.modelWidth, targetsMinModel))
	tuilayout.FitTo(&al.tg.list, m.width, m.height, m.targetsFrames()...)
	if len(al.tg.list.Items()) == 0 {
		cols.Fit(al.tg.list.Width())
	}
	need := max(cols.Width(), utf8.RuneCountInString(cols.Header())+tuilayout.TitleRoom)
	if spare := al.tg.list.Width() - need; spare > 0 {
		setTargetModelColumn(cols, min(al.tg.modelWidth, cols.Widths[tcModel]+spare))
	}
	al.tg.list.Title = cols.Header()
}

// targetsView renders the targets screen.
func (m *model) targetsView() string {
	al := &m.aliases
	if m.width <= 0 || m.height <= 0 || al.tg.cols == nil {
		return tabBar(m.theme, TabAliases)
	}
	view := tuilayout.DrawnFrame(&al.tg.list, m.height, m.targetsFrames()...)(al.tg.list.View())
	status := m.aliasesStatus()
	if status == "" || lipgloss.Height(view) <= m.height {
		return view
	}
	// A status taller than the screen has it to itself, as on the list.
	dim := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenDim))
	return tuilayout.MessageAlone(tabBar(m.theme, TabAliases), status, editorkit.FitHints(m.width, targetsHints), m.width, m.height, dim)
}

// updateTargets handles a message while the targets screen shows. While a
// write is out only q and ctrl+c act (the quit is held for the write); r, a,
// x and m wait for a read or write to finish.
func (m *model) updateTargets(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	al := &m.aliases
	switch key.String() {
	case "q", "ctrl+c":
		return m.quit()
	}
	if al.writing {
		return m, nil
	}
	if !al.busy {
		al.status = ""
	}
	switch key.String() {
	case "tab":
		return m, m.switchTab()
	case "esc":
		al.phase, al.targetsID, al.tg = aliasesList, "", targetsScreen{}
		return m, nil
	case "r":
		if al.busy {
			m.noteAliasesBusy()
			return m, nil
		}
		al.status = aliasesReading
		return m, m.loadAliasesCmd()
	case "a", "x", "m":
		if al.busy {
			m.noteAliasesBusy()
			return m, nil
		}
		r, ok := m.selectedTarget()
		switch {
		case key.String() == "a":
			m.openTargetPrompt(false, "")
		case !ok:
		case key.String() == "m":
			m.openTargetPrompt(true, r.Model)
		default:
			return m, m.editTarget(modeladmin.RemoveTarget(r.Model), aliasesTargets)
		}
		return m, nil
	}
	var cmd tea.Cmd
	al.tg.list, cmd = al.tg.list.Update(msg)
	return m, cmd
}

// editTarget checks one per-target edit of al.targetsID over the tab's last
// read and starts its write, or says why not, or asks the shrink question.
// from is the screen it was asked from: aliasesPrompt (a, m), whose error line
// takes a refusal, or aliasesTargets (x), whose status does. Every check runs
// on ResolveRequest's result (the request's own Targets are never read); the
// write gets the unresolved request, so the writer applies the edit again to
// what it finds under the lock. A refusal is worded for the tab
// (formSaveError), never naming a flag.
func (m *model) editTarget(edit modeladmin.AliasEdit, from aliasesPhase) tea.Cmd {
	al := &m.aliases
	id := al.targetsID
	req := modeladmin.AliasRequest{ID: id, Edit: edit}
	refuse := func(err error) tea.Cmd {
		text := visibleLines(formSaveError(err))
		if from == aliasesPrompt {
			al.promptErr = text
		} else {
			al.status = text
		}
		return nil
	}
	resolved, err := modeladmin.ResolveRequest(al.cfg, req)
	if err != nil {
		return refuse(err)
	}
	if err := modeladmin.CheckAlias(al.cfg, resolved); err != nil {
		return refuse(err)
	}
	if modeladmin.AliasTargetsEqual(al.cfg, id, resolved.Targets) {
		al.phase, al.prompt, al.promptErr = aliasesTargets, nil, ""
		al.status = "no change: " + visible(id)
		return nil
	}
	wc := modeladmin.AliasWindowChange(al.cfg, resolved)
	if wc.Shrinks {
		al.pending, al.wc, al.confirmBack, al.phase = req, wc, aliasesTargets, aliasesConfirm
		al.prompt, al.promptErr = nil, ""
		return nil
	}
	return m.startAliasWrite(req, wc, from)
}

// targetPrompt is the one-line prompt over the targets screen: a target to
// add (model[:order]), or the order to move model to.
type targetPrompt struct {
	move  bool
	model string
	input textinput.Model
}

// openTargetPrompt opens the add prompt, or, with move, the move prompt for
// model.
func (m *model) openTargetPrompt(move bool, model string) {
	al := &m.aliases
	placeholder := "model[:order]"
	if move {
		placeholder = "order"
	}
	p := &targetPrompt{move: move, model: model, input: editorkit.NewTextInput("", placeholder)}
	p.input.Focus()
	al.prompt, al.promptErr, al.phase = p, "", aliasesPrompt
	m.resizeTargetPrompt()
}

func (m *model) resizeTargetPrompt() {
	if p := m.aliases.prompt; p != nil {
		// The prompt's "> " and the cursor's column beside the text.
		p.input.Width = max(m.width-lipgloss.Width(p.input.Prompt)-1, 3)
	}
}

// submitTargetPrompt runs the prompt's edit. An order that is not a whole
// number goes to MoveTarget as 0, so its refusal is the one wording.
func (m *model) submitTargetPrompt() tea.Cmd {
	al := &m.aliases
	p := al.prompt
	al.promptErr = ""
	text := strings.TrimSpace(p.input.Value())
	if p.move {
		n, err := strconv.Atoi(text)
		if err != nil {
			n = 0
		}
		return m.editTarget(modeladmin.MoveTarget(p.model, n), aliasesPrompt)
	}
	return m.editTarget(modeladmin.AddTarget(text), aliasesPrompt)
}

// targetPromptHints are the prompt's key hints, fullest first.
var targetPromptHints = []string{
	"enter save · esc cancel",
	"enter · esc",
}

const targetPromptErrorHint = "press a key to go back to the prompt"

// targetPromptRender draws the prompt: the tab bar, the tab's status (the
// busy note a key pressed here leaves, #811), the title, the input line, its
// help, the error line and the hints. A short terminal gives up the blank
// lines, then the help, then the status; an error too long to share the
// screen has it to itself, and the next key only brings the prompt back
// (alone).
func (m *model) targetPromptRender() (view string, alone bool) {
	al := &m.aliases
	p := al.prompt
	width := max(m.width, 1)
	dim := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenDim))
	title, help := "Add a target to "+visible(al.targetsID), "model[:order]; no order joins the last group"
	if p.move {
		title, help = "Move "+visible(p.model)+" to order", "a whole number from 1"
	}
	switch {
	case al.writing && m.quitPending:
		title += "  (saving, then quitting...)"
	case al.writing:
		title += "  (saving...)"
	}
	statusBlock := ""
	if status := m.aliasesStatus(); status != "" {
		statusBlock = status + "\n"
	}
	head := editorkit.WrapText(title, width) + "\n"
	input := tuilayout.Clip(p.input.View(), width) + "\n"
	errBlock := ""
	if al.promptErr != "" {
		errBlock = themes.ErrorStyle(m.theme).Render(editorkit.WrapText(al.promptErr, width)) + "\n"
	}
	hints := dim.Render(editorkit.FitHints(m.width, targetPromptHints))
	helpLine := dim.Render(editorkit.WrapText(help, width)) + "\n"
	build := func(gap, help, status string) string {
		return tabBar(m.theme, TabAliases) + "\n" + status + head + gap + input + help + errBlock + gap + hints
	}
	for _, v := range []string{build("\n", helpLine, statusBlock), build("", helpLine, statusBlock), build("", "", statusBlock), build("", "", "")} {
		if m.height <= 0 || lipgloss.Height(v) <= m.height {
			return v, false
		}
	}
	if al.promptErr != "" {
		return tuilayout.MessageAlone(tabBar(m.theme, TabAliases), editorkit.WrapText(al.promptErr, width), targetPromptErrorHint, width, m.height, dim), true
	}
	return build("", "", ""), false
}

// targetPromptView renders the prompt; with none open (a phase set without
// one), the targets screen.
func (m *model) targetPromptView() string {
	if m.aliases.prompt == nil || m.width <= 0 || m.height <= 0 {
		return m.targetsView()
	}
	v, _ := m.targetPromptRender()
	return v
}

// updateTargetPrompt handles a message while the prompt shows: enter submits,
// esc cancels back to the targets screen, ctrl+c quits (held while a write is
// out), and every other key is text (q too). enter waits for a read; while a
// write is out only ctrl+c acts.
func (m *model) updateTargetPrompt(msg tea.Msg) (tea.Model, tea.Cmd) {
	al := &m.aliases
	if al.prompt == nil {
		al.phase = aliasesTargets
		return m.updateTargets(msg)
	}
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	if k.Type == tea.KeyCtrlC {
		return m.quit()
	}
	if al.writing {
		return m, nil
	}
	if _, alone := m.targetPromptRender(); alone {
		al.promptErr = ""
		return m, nil
	}
	switch k.Type {
	case tea.KeyEsc:
		al.phase, al.prompt, al.promptErr = aliasesTargets, nil, ""
		return m, nil
	case tea.KeyEnter:
		if al.busy {
			// A read is out (a refused write re-reads): the edit is judged
			// on the read that lands, which may close this prompt.
			m.noteAliasesBusy()
			return m, nil
		}
		return m, m.submitTargetPrompt()
	}
	var cmd tea.Cmd
	al.prompt.input, cmd = al.prompt.input.Update(k)
	return m, cmd
}
