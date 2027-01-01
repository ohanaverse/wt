package tui

import (
	"fmt"
	"strconv"

	"github.com/ohanaverse/wt/internal/catalog"
	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/tuilayout"
	"github.com/ohanaverse/wt/internal/windows"
)

// modelTable is the rendered selector: a header line (shown as the list's
// title) and one item per sorted row. header is the full table's; the items
// share one tuilayout.Columns, which decides how much of the table is drawn
// at the width the list is given (tuilayout.FitTo).
type modelTable struct {
	header string
	items  []*modelItem
}

// The table's columns, left to right.
const (
	colFamily = iota
	colModel
	colTier
	colLoc
	colStatus
	colRunning
	colCost
	colCtx
	col1D
	col7D
	col30D
)

// colDropOrder is the order in which columns are given up when the table is
// wider than its list (tuilayout.Columns.DropOrder): usage from the longest
// window to the shortest first, then cost, the score (TIER), location, family
// and last the context window (CTX). The score outlasts usage and cost because
// it is the guidance for choosing a model and costs a few columns; the mode
// line still names a highlighted row's price and score when their columns are
// gone. CTX outlasts them all: it is one short cell and says whether a session
// fits the model at all (a "*" marks a window that is the server's default,
// ctxCell).
// MODEL, STATUS and RUNNING are not in it: they say what a row is and whether
// Enter launches or starts it, so they are never dropped.
var colDropOrder = []int{col30D, col7D, col1D, colCost, colTier, colLoc, colFamily, colCtx}

// unratedDropOrder is colDropOrder for a table in which no row has a score to
// display (no scores on the model server, or none for its models): TIER is a
// column of dashes there, so it goes first and never costs a column that says
// something.
var unratedDropOrder = []int{colTier, col30D, col7D, col1D, colCost, colLoc, colFamily, colCtx}

const rowPrefixWidth = 4 // ref column (2) + last-picked marker (2), composed by modelItem.Title()

// timePricedMark follows the COST cell of a model that has cost.time_prices
// rows: the prices shown are the ones in force when the table was built, and
// they change with the time. costLegend is the COST heading of a table that
// has such a row; it says what the mark means. It is used only when the
// column is already that wide (a marked cell with three prices is one column
// wider), so it never widens a row. The table is still not as narrow as one
// with no marked row: the mark's one column can cost a usage column (1D, 7D,
// 30D) at the one list width where that column only just fitted,
// and where COST is the last column drawn the long heading must also clear
// the list's title bar (tuilayout.TitleRoom), so COST itself is given up at
// three widths where a plain table shows it. The mode line names the
// highlighted row's price whether or not the column is drawn (modeLine).
const (
	timePricedMark = "~"
	costLegend     = "COST (~ varies by time)"
)

// costNote is a row's price in force as the launcher's mode line names it
// when the row is highlighted: `cost 0.66/0.022/1.98`, input, cached input
// and output per million tokens, a missing one as a dash. When the model's
// price depends on the time the word is `cost~`: the mark comes before the
// numbers, so nothing that shortens the line can leave the numbers without
// it. It is "" for a row that shows no price (a discovered row) or has none
// in force. The numbers are written short (six significant digits, no
// padding) so that the note fits a 40-column terminal (modeLine); the COST
// column keeps its fixed width.
func costNote(r tableRow) string {
	p := r.price()
	if r.Discovered || p.Input == nil && p.Cache == nil && p.Output == nil {
		return ""
	}
	short := func(v *float64) string {
		if v == nil {
			return "-"
		}
		return strconv.FormatFloat(*v, 'g', 6, 64)
	}
	word := "cost"
	if r.timePriced() {
		word += timePricedMark
	}
	return word + " " + short(p.Input) + "/" + short(p.Cache) + "/" + short(p.Output)
}

// costCell is a row's COST cell: the three prices in force for it
// (tableRow.price), marked when the model's price depends on the time.
func costCell(r tableRow) string {
	p := r.price()
	text := formatPerToken(config.ModelCost{InputPricePerMillion: p.Input, CachePricePerMillion: p.Cache, OutputPricePerMillion: p.Output})
	if r.timePriced() {
		text += timePricedMark
	}
	return text
}

// windowOf is a row's context window and where it came from, the zero
// Window when unknown: a model's HostContext with the server's source (an
// empty source, from an older server, reads as stated), and for a
// slot-profile row its effective window (ProfileRow.Window: its own `context`
// key, else the smallest over its slot models, unknown when any slot's is).
func windowOf(r tableRow) windows.Window {
	if r.Profile != nil {
		return r.Profile.Window()
	}
	src := windows.Source(r.Model.HostContextSource)
	if src == "" {
		src = windows.SourceSet
	}
	return windows.Window{Tokens: r.Model.HostContext, Source: src}
}

// defaultMark follows a CTX cell whose window is the server's default (a
// guess, not a stated value). It is not COST's timePricedMark ("~").
const defaultMark = "*"

// ctxCell is a row's CTX cell: its window written short ("262k", "1M"; "-"
// when unknown), marked when it is a default ("262k*").
func ctxCell(r tableRow) string {
	w := windowOf(r)
	if w.Tokens > 0 && w.Source == windows.SourceDefault {
		return windows.Short(w.Tokens) + defaultMark
	}
	return windows.Short(w.Tokens)
}

// windowNote is the mode line's name of a row's window with its source in
// words: "ctx 262k (default)", "ctx 262k (set)", "ctx 262k (derived)" (an
// alias's or a profile's minimum), "ctx 262k (default, set by <target>)" for
// an alias resting on a default target (Model.WindowLimiter, the one to fix
// with `wt-model model edit --context-window`), "ctx 1M (profile override)"
// for a profile's own `context` key. "" when the window is unknown.
func windowNote(r tableRow) string {
	w := windowOf(r)
	if w.Tokens <= 0 {
		return ""
	}
	why := string(w.Source)
	switch {
	case r.Profile != nil && r.Profile.Check.Profile.Context > 0:
		why = "profile override"
	case r.Profile == nil && w.Source == windows.SourceDefault && r.Model.WindowLimiter != "":
		why += ", set by " + r.Model.WindowLimiter
	}
	return "ctx " + windows.Short(w.Tokens) + " (" + why + ")"
}

// windowShortNote is windowNote's short form, the CTX cell after "ctx "
// ("ctx 262k*", "ctx 1M"): what the mode line shows when the whole note does
// not fit. "" when the window is unknown.
func windowShortNote(r tableRow) string {
	if windowOf(r).Tokens <= 0 {
		return ""
	}
	return "ctx " + ctxCell(r)
}

func padRunes(s string, w int) string { return tuilayout.PadRunes(s, w) }

func maxRunes(min int, ss ...string) int { return tuilayout.MaxRunes(min, ss...) }

// runningText is a row's RUNNING cell: "run" for a model that is serving,
// "load" for one omlx is still loading (#259; Enter starts it, which waits for
// the load), "-" otherwise. Both words fit the column's fixed width of 7.
func runningText(r catalog.Row) string {
	switch {
	case r.Running && r.Loading:
		return "load"
	case r.Running:
		return "run"
	}
	return "-"
}

// buildTable builds rows, sorts them and renders them, for the standalone
// picker (PickStartModel), which has no in-use counts.
func buildTable(in tableInput, lastID string) modelTable {
	rows := buildRows(in)
	sortRows(rows)
	return renderTable(rows, in.agent, nil, lastID)
}

// setScoresNote puts the catalog's scores problem on every item, as its mode
// line's last rung; "" sets nothing.
func (t modelTable) setScoresNote(note string) {
	for _, it := range t.items {
		it.scoresNote = note
	}
}

// renderTable formats already-sorted rows. Columns are separated by two
// spaces and padded to the widest cell (headings included) so the header and
// every row line up; measured in runes so multi-byte names don't shift them.
// refs is each row's count of the model server's client sessions (the
// in-use column).
func renderTable(rows []tableRow, agent string, refs map[string]int, lastID string) modelTable {
	// Every TIER cell right-aligns its display to the widest display in the
	// table, so the scores line up on the right.
	scoreW := scoreWidth(rows)
	cellsOf := func(r tableRow) []string {
		fam, loc := r.Model.Family, string(r.Location)
		if r.Profile != nil {
			fam, loc = "profile", r.Profile.Loc
		}
		if fam == "" {
			fam = "-"
		}
		if loc == "" {
			loc = "-"
		}
		cost := "-"
		if !r.Discovered {
			cost = costCell(r)
		}
		return []string{
			colFamily: fam, colModel: r.Model.ID,
			// A slot-profile row's cell is "-": its slots' scores are on its
			// slot line (slotLine). An unrated but scored row shows its display
			// ("  9"), so the column is kept for it.
			colTier: scoreOf(r).cell(scoreW), colLoc: loc, colStatus: string(r.Status),
			colRunning: runningText(r.Row), colCost: cost, colCtx: ctxCell(r),
			col1D: fmt.Sprint(r.counts.OneDay), col7D: fmt.Sprint(r.counts.SevenDay), col30D: fmt.Sprint(r.counts.ThirtyDay),
		}
	}
	headings := []string{
		colFamily: "FAMILY", colModel: "MODEL", colTier: "TIER", colLoc: "LOC", colStatus: "STATUS",
		colRunning: "RUNNING", colCost: "COST", colCtx: "CTX", col1D: "1D", col7D: "7D", col30D: "30D",
	}
	widths := make([]int, len(headings))
	for c, h := range headings {
		widths[c] = len(h)
	}
	// LOC and RUNNING hold their longest value whatever the rows say.
	widths[colLoc], widths[colRunning] = 5, 7
	timePriced, rated := false, false
	raw := make([][]string, len(rows))
	for i, r := range rows {
		raw[i] = cellsOf(r)
		timePriced = timePriced || !r.Discovered && r.timePriced()
		rated = rated || raw[i][colTier] != "-"
		for c, cell := range raw[i] {
			widths[c] = maxRunes(widths[c], cell)
		}
	}
	if timePriced && len(costLegend) <= widths[colCost] {
		headings[colCost] = costLegend
	}
	dropOrder := colDropOrder
	if !rated {
		dropOrder = unratedDropOrder
	}
	// One layout for the header and every row. It starts with every column
	// shown; whoever sizes the list narrows it (tuilayout.FitTo).
	pad := func(cells []string) []string {
		out := make([]string, len(cells))
		for c, cell := range cells {
			out[c] = padRunes(cell, widths[c])
		}
		return out
	}
	cols := tuilayout.NewColumns(pad(headings), widths, rowPrefixWidth, dropOrder)
	header := cols.Header()

	items := make([]*modelItem, 0, len(rows))
	for i, r := range rows {
		// The last padded column would leave trailing spaces; Columns.Line
		// trims them.
		cells := pad(raw[i])
		it := &modelItem{model: r.Model, line: cols.Line(cells), cells: cells, cols: cols, marked: lastID != "" && r.Model.ID == lastID, ref: refs[r.Model.ID], cost: costNote(r), window: windowNote(r), windowShort: windowShortNote(r), tier: scoreOf(r).notes()}
		switch r.Action() {
		case catalog.ActionBlock:
			it.blocked, it.blockedShort = r.BlockReason(), r.shortBlock
		case catalog.ActionStart:
			it.start = true
		}
		if r.Profile != nil {
			// The slot line takes the mode line's place for this row, after
			// the window (profileModeLine), so the item carries the profile
			// and its slots' scores, and no price or score note.
			it.profile, it.cost, it.tier, it.slotTiers = r.Profile, "", nil, r.slotTiers
		}
		items = append(items, it)
	}
	return modelTable{header: header, items: items}
}
