package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/catalog"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/usage"
)

func tableTestRows() []tableRow {
	return []tableRow{
		{Row: catalog.Row{Model: config.Model{ID: "openrouter/cheap", Family: "kimi", Cost: config.ModelCost{InputPricePerMillion: f64(0.5), OutputPricePerMillion: f64(2)}},
			Location: config.LocationCloud, Status: catalog.StatusOK}, counts: usage.UsageCounts{OneDay: 1, SevenDay: 12, ThirtyDay: 340}},
		{Row: catalog.Row{Model: config.Model{ID: "omlx/Qwen3.8-27B-4bit", Family: "qwen"}, Location: config.LocationLocal, Status: catalog.StatusOK, Running: true}},
		{Row: catalog.Row{Model: config.Model{ID: "omlx/disc", ProviderID: "omlx"}, Location: config.LocationLocal, Status: catalog.StatusNew, Discovered: true}},
		{Row: catalog.Row{Model: config.Model{ID: "mlx_lm_server/pair", ProviderID: "mlx_lm_server", Family: "qwen",
			Fetch: config.ModelArtifact{Repo: "org/T"}, Draft: config.ModelArtifact{LocalPath: "~/d/D"}}, Location: config.LocationLocal, Status: catalog.StatusUnknown}},
	}
}

// TestRenderTableHeaderAndCells verifies the header carries every column
// name in order and each row renders the specified ASCII cells: LOC
// cloud/local, STATUS ok/new/unknown, RUNNING run/-, discovered
// rows with family "-" and cost "-". The header must not carry the EXPOSED
// column removed by #179 (configured is exposed — there is no flag to show).
func TestRenderTableHeaderAndCells(t *testing.T) {
	tbl := renderTable(tableTestRows(), "", nil, "")
	last := -1
	for _, h := range []string{"FAMILY", "MODEL", "LOC", "STATUS", "RUNNING", "COST", "1D", "7D", "30D"} {
		i := strings.Index(tbl.header, h)
		if i <= last {
			t.Fatalf("header %q: column %q out of order or missing", tbl.header, h)
		}
		last = i
	}
	// #179: no exposed flag is left to show, so the EXPOSED column is gone.
	if strings.Contains(tbl.header, "EXPOSED") {
		t.Errorf("header %q still carries the removed EXPOSED column", tbl.header)
	}
	cloud, run, disc, unknown := tbl.items[0].line, tbl.items[1].line, tbl.items[2].line, tbl.items[3].line
	for _, want := range []string{"kimi", "openrouter/cheap", "cloud", "ok", "0.5000", "12", "340"} {
		if !strings.Contains(cloud, want) {
			t.Errorf("cloud line %q missing %q", cloud, want)
		}
	}
	if !strings.Contains(run, "local") || !strings.Contains(run, "run") {
		t.Errorf("running line = %q", run)
	}
	if !strings.HasPrefix(disc, "-") || !strings.Contains(disc, "new") {
		t.Errorf("discovered line = %q (want family '-' and status new)", disc)
	}
	if !strings.Contains(unknown, "unknown") {
		t.Errorf("unknown line = %q", unknown)
	}
}

// TestRenderTableColumnsAlign verifies the header and every row share column
// offsets: each heading starts at the same rune offset as the value beneath
// it. This is what makes the header trustworthy — a drift would mislabel
// every column.
func TestRenderTableColumnsAlign(t *testing.T) {
	tbl := renderTable(tableTestRows(), "", nil, "")
	runes := func(s string) []rune { return []rune(s) }
	// header includes the 4-rune prefix (ref column + marker) that Title() adds to rows
	col := func(name string) int { return len(runes(tbl.header[:strings.Index(tbl.header, name)])) }
	line := func(i int) []rune { return runes(strings.Repeat(" ", 4) + tbl.items[i].line) }
	if got := string(line(0)[col("LOC") : col("LOC")+5]); got != "cloud" {
		t.Errorf("LOC cell = %q", got)
	}
	if got := string(line(1)[col("RUNNING") : col("RUNNING")+3]); got != "run" {
		t.Errorf("RUNNING cell = %q", got)
	}
	if got := string(line(3)[col("STATUS") : col("STATUS")+7]); got != "unknown" {
		t.Errorf("STATUS cell = %q", got)
	}
}

// TestRenderTableBlockedAndMarkers verifies a non-running omlx row is a
// start row, a provider wt cannot start is blocked with the command that
// starts it, only the last-launched row is marked, and the in-use ref count is
// picked up.
func TestRenderTableBlockedAndMarkers(t *testing.T) {
	tbl := renderTable(tableTestRows(), "", map[string]int{"openrouter/cheap": 2}, "omlx/Qwen3.8-27B-4bit")
	if tbl.items[0].blocked != "" || tbl.items[1].blocked != "" {
		t.Error("cloud and running rows must not be blocked")
	}
	if tbl.items[2].blocked != "" || !tbl.items[2].start {
		t.Errorf("discovered non-running omlx row: start = %v blocked = %q, want a start row with no hint", tbl.items[2].start, tbl.items[2].blocked)
	}
	if tbl.items[3].blocked == "" || tbl.items[3].start {
		t.Errorf("mlx_lm_server row: start = %v blocked = %q, want blocked and not startable", tbl.items[3].start, tbl.items[3].blocked)
	}
	// With the row's own two sides: the picker's hint is a command to paste,
	// and one that named placeholders would start nothing.
	if !strings.Contains(tbl.items[3].blocked, "llmbench provider isolate --solo mlx_lm_server org/T --draft ~/d/D") {
		t.Errorf("mlx_lm_server row blocked = %q, want the llmbench command with the row's target and draft", tbl.items[3].blocked)
	}
	if !tbl.items[1].marked || tbl.items[0].marked {
		t.Error("only the last-launched row is marked")
	}
	if tbl.items[0].ref != 2 {
		t.Errorf("ref = %d, want 2", tbl.items[0].ref)
	}
}

// TestRenderTableUnknownStatusAligns verifies a 7-rune "unknown" cell widens
// the STATUS column for the whole table rather than pushing every later column
// out of line — the header and the rows must agree, or RUNNING and COST start
// rendering under the wrong headings.
//
// The asserted row is deliberately BOTH the widest-status row and one whose
// later cells are non-empty. padRunes pads but never truncates, so a hardcoded
// narrow STATUS width leaves the row's cell at 7 runes while the header's stays
// at 6: the header is the narrow side and every row drifts one rune right. Only
// a row carrying the widest status AND something in the following column can
// expose that drift. An earlier version of this test asserted on the running
// row while marking a *different* row unknown — it passed with the width
// computation fully reverted, so it did not catch the regression it was named
// for. Keep the two concerns on one row.
func TestRenderTableUnknownStatusAligns(t *testing.T) {
	rows := tableTestRows()
	rows[1].Status = catalog.StatusUnknown // running omlx row: widest status, non-empty RUNNING
	tbl := renderTable(rows, "", nil, "")
	col := func(name string) int { return len([]rune(tbl.header[:strings.Index(tbl.header, name)])) }
	line := func(i int) []rune { return []rune(strings.Repeat(" ", 4) + tbl.items[i].line) }
	if got := string(line(1)[col("STATUS") : col("STATUS")+7]); got != "unknown" {
		t.Errorf("STATUS cell = %q, want unknown", got)
	}
	if got := string(line(1)[col("RUNNING") : col("RUNNING")+3]); got != "run" {
		t.Errorf("RUNNING cell = %q (column drift after a widened STATUS)", got)
	}
}

// TestRenderTableShowsALoadingModelAsLoad pins #259 in the picker. A model
// omlx is still loading used to render as "run" and launch on Enter, handing
// the agent a model that could not answer. Its RUNNING cell now reads "load"
// and Enter starts it, which joins the load and waits. "load" fits the
// column's fixed width, so the header and the other rows do not move, and
// the loading row's own later columns stay under their headers: its line is
// the running row's with the one cell changed.
func TestRenderTableShowsALoadingModelAsLoad(t *testing.T) {
	rows := tableTestRows()
	// omlx/Qwen3.8-27B-4bit: Running and Loading. The shared rows leave its
	// provider empty, which a launch row never needs and a start row does.
	rows[1].Loading, rows[1].Model.ProviderID = true, "omlx"
	tbl := renderTable(rows, "", nil, "")
	it := tbl.items[1]
	fields := strings.Fields(it.line)
	if !slices.Contains(fields, "load") || slices.Contains(fields, "run") {
		t.Errorf("loading line = %q, want a RUNNING cell of load", it.line)
	}
	if !it.start || it.blocked != "" {
		t.Errorf("loading row: start = %v blocked = %q, want a start row", it.start, it.blocked)
	}
	plain := renderTable(tableTestRows(), "", nil, "")
	if plain.header != tbl.header {
		t.Errorf("a loading row changed the header:\n%q\n%q", plain.header, tbl.header)
	}
	for i := range plain.items {
		want := plain.items[i].line
		if i == 1 {
			// Same width, so every column after RUNNING keeps its place.
			want = strings.Replace(want, " run ", " load", 1)
		}
		if tbl.items[i].line != want {
			t.Errorf("row %d moved or changed beside a loading row:\n got %q\nwant %q", i, tbl.items[i].line, want)
		}
	}
}

// resolvedAt is r with its clock set to at, its price in force then
// (config.ModelCost.PriceAt over the model's cost.time_prices rows, as the
// model server resolves a catalog row's price) and whether that price varies
// (ModelCost.TimePriced) set on the fields wireTableRows fills from the wire.
// These rendering tests resolve it here so the cells can be checked against
// real schedules; the picker itself resolves no price. The zero time is a row
// with no clock.
func (r tableRow) resolvedAt(at time.Time) tableRow {
	r.at, r.in, r.timed = at, config.PriceInForce{}, false
	if !at.IsZero() {
		cost := r.costModel().Cost
		r.in, r.timed = cost.PriceAt(at), cost.TimePriced()
	}
	return r
}

// timedTableRows is a picker holding the two kinds of time-priced model wt
// knows, with the rows `wt-model cloud-sync` stores for each, and one model with a
// single price: an openrouter model whose flat price is its dear level and
// whose row is the cheap one (deepseek's real schedule: dear on weekdays
// 01:00-04:00 and 06:00-10:00 UTC), and an ollama cloud model with ollama's
// off-peak row (cheap outside 12:00-18:00 UTC on weekdays).
func timedTableRows(at time.Time) []tableRow {
	weekdays := []string{"mon", "tue", "wed", "thu", "fri"}
	openrouter := config.TimePrice{Label: "openrouter", Timezone: "UTC",
		InputPricePerMillion: f64(0.66), CachePricePerMillion: f64(0.022), OutputPricePerMillion: f64(1.98),
		Windows: []config.CostWindow{
			{Days: weekdays, Start: "00:00", End: "01:00"}, {Days: weekdays, Start: "04:00", End: "06:00"},
			{Days: weekdays, Start: "10:00", End: "24:00"}, {Days: []string{"sat", "sun"}, Start: "00:00", End: "24:00"},
		}}
	offpeak := config.TimePrice{Label: "off-peak", Timezone: "UTC",
		InputPricePerMillion: f64(0.25), CachePricePerMillion: f64(0.025), OutputPricePerMillion: f64(1),
		Windows: []config.CostWindow{
			{Days: weekdays, Start: "00:00", End: "12:00"}, {Days: weekdays, Start: "18:00", End: "24:00"},
			{Days: []string{"sat", "sun"}, Start: "00:00", End: "24:00"},
		}}
	return []tableRow{
		tableRow{Row: catalog.Row{Model: config.Model{ID: "openrouter/deepseek--deepseek-v4-pro-0813", Family: "deepseek", Cost: config.ModelCost{
			InputPricePerMillion: f64(1.32), CachePricePerMillion: f64(0.044), OutputPricePerMillion: f64(3.96), TimePrices: []config.TimePrice{openrouter}}},
			Location: config.LocationCloud, Status: catalog.StatusOK}}.resolvedAt(at),
		tableRow{Row: catalog.Row{Model: config.Model{ID: "ollama/glm-5.3:cloud", Family: "glm", Cost: config.ModelCost{
			InputPricePerMillion: f64(0.5), CachePricePerMillion: f64(0.05), OutputPricePerMillion: f64(2), TimePrices: []config.TimePrice{offpeak}}},
			Location: config.LocationCloud, Status: catalog.StatusOK}}.resolvedAt(at),
		tableRow{Row: catalog.Row{Model: config.Model{ID: "openrouter/z-ai--glm-5.2", Family: "glm", Cost: config.ModelCost{
			InputPricePerMillion: f64(0.06), CachePricePerMillion: f64(0.059), OutputPricePerMillion: f64(6)}},
			Location: config.LocationCloud, Status: catalog.StatusOK}}.resolvedAt(at),
	}
}

// The instants the time-priced tables are drawn at, all on Monday 2026-10-12
// UTC: 02:45 is in deepseek's dear window and in ollama's off-peak; 13:00 is
// in deepseek's cheap window and in ollama's peak.
var (
	deepseekDear = time.Date(2026, 10, 12, 2, 45, 0, 0, time.UTC)
	ollamaPeak   = time.Date(2026, 10, 12, 13, 0, 0, 0, time.UTC)
)

// costCellOf is the COST cell of the row with this id, as drawn.
func costCellOf(t *testing.T, tbl modelTable, id string) string {
	t.Helper()
	for _, it := range tbl.items {
		if it.model.ID == id {
			return it.cells[colCost]
		}
	}
	t.Fatalf("no row %s in the table", id)
	return ""
}

// TestRenderTableShowsThePriceInForce pins what the COST column shows for a
// model with cost.time_prices rows: the three prices in force at the instant
// the table was built, followed by "~", the mark that the price depends on
// the time. The owner picks a model by this column; before #322 it showed
// the flat price all week, which for a model OpenRouter prices by time of
// day is its dearest level (double what deepseek costs for 79% of the week)
// and for an ollama cloud model is the peak price, wrong for every hour
// outside 12:00-18:00 UTC. A model with one price has no mark, and when the
// table has a marked row its COST heading says what the mark means.
func TestRenderTableShowsThePriceInForce(t *testing.T) {
	const deepseek, ollama, plain = "openrouter/deepseek--deepseek-v4-pro-0813", "ollama/glm-5.3:cloud", "openrouter/z-ai--glm-5.2"
	for _, c := range []struct {
		name               string
		at                 time.Time
		deepseek, ollamaAt string
	}{
		{"deepseek dear, ollama off-peak", deepseekDear, " 1.3200  0.0440  3.9600~", " 0.2500  0.0250  1.0000~"},
		{"deepseek cheap, ollama peak", ollamaPeak, " 0.6600  0.0220  1.9800~", " 0.5000  0.0500  2.0000~"},
		// A row built by hand has no clock: the flat prices, still marked,
		// because the mark says what the model is, not what hour it is.
		{"no clock", time.Time{}, " 1.3200  0.0440  3.9600~", " 0.5000  0.0500  2.0000~"},
	} {
		tbl := renderTable(timedTableRows(c.at), "", nil, "")
		if got := costCellOf(t, tbl, deepseek); got != c.deepseek {
			t.Errorf("%s: deepseek's COST = %q, want %q", c.name, got, c.deepseek)
		}
		if got := costCellOf(t, tbl, ollama); got != c.ollamaAt {
			t.Errorf("%s: the ollama cloud model's COST = %q, want %q", c.name, got, c.ollamaAt)
		}
		// One price all week: no mark, padded to the column like the rest.
		if got := costCellOf(t, tbl, plain); got != " 0.0600  0.0590  6.0000 " {
			t.Errorf("%s: the one-price model's COST = %q, want it unmarked", c.name, got)
		}
		if !strings.Contains(tbl.header, "  COST (~ varies by time)   CTX") {
			t.Errorf("%s: header = %q, want the COST heading to explain the mark", c.name, tbl.header)
		}
		// The heading is no wider than the column it heads, and every cell
		// is padded to that column, so the columns after it still line up
		// under their own headings.
		if got := strings.Index(tbl.header, "CTX") - strings.Index(tbl.header, "COST"); got != 24+2 {
			t.Errorf("%s: the CTX heading starts %d columns after COST, want 26 (a 24-column cell and the separator)", c.name, got)
		}
		for _, it := range tbl.items {
			if got := len(it.cells[colCost]); got != 24 {
				t.Errorf("%s: %s: the COST cell %q is %d columns, want 24", c.name, it.model.ID, it.cells[colCost], got)
			}
		}
	}

	// A table with no time-priced model is drawn as it always was.
	if tbl := renderTable(tableTestRows(), "", nil, ""); strings.Contains(tbl.header, "~") || !strings.Contains(tbl.header, "  COST  ") {
		t.Errorf("header of a table with no time-priced model = %q, want a plain COST heading", tbl.header)
	}
	// A discovered row shows no price, and so no mark, whatever its cost
	// table holds.
	rows := timedTableRows(ollamaPeak)
	rows[0].Discovered = true
	if got := costCellOf(t, renderTable(rows, "", nil, ""), deepseek); strings.TrimSpace(got) != "-" {
		t.Errorf("a discovered row's COST = %q, want -", got)
	}
	// A time-priced model with no price in force (rows only, outside their
	// windows) is "-~": too narrow a column for the legend, so the heading
	// stays COST and the column stays as wide as its cells.
	bare := timedTableRows(deepseekDear)[:1]
	bare[0].Model.Cost.InputPricePerMillion, bare[0].Model.Cost.CachePricePerMillion, bare[0].Model.Cost.OutputPricePerMillion = nil, nil, nil
	bare[0] = bare[0].resolvedAt(deepseekDear)
	tbl := renderTable(bare, "", nil, "")
	if got := costCellOf(t, tbl, deepseek); got != "-~  " || strings.Contains(tbl.header, "varies") {
		t.Errorf("rows only, outside their windows: COST = %q, header %q; want \"-~\" under a plain COST heading", got, tbl.header)
	}
	// A model whose only row breaks a rule (a time written "9:00", which is
	// not "HH:MM") has one price: its flat one, with no mark, under a plain
	// COST heading. A mark there would promise a change that never comes;
	// `wt-model model list` is where the row is named.
	odd := timedTableRows(deepseekDear)[:1]
	odd[0].Model.Cost.TimePrices[0].Windows = []config.CostWindow{{Days: []string{"mon"}, Start: "9:00", End: "17:00"}}
	odd[0] = odd[0].resolvedAt(deepseekDear)
	tbl = renderTable(odd, "", nil, "")
	if got := costCellOf(t, tbl, deepseek); got != " 1.3200  0.0440  3.9600" || strings.Contains(tbl.header, "~") {
		t.Errorf("a row that is not applied: COST = %q, header %q; want the flat price unmarked under a plain COST heading", got, tbl.header)
	}
	// A row written by hand with a window that runs past midnight is a row
	// like any other (#322): "22:00" to "06:00" on Sunday holds Monday 02:45
	// UTC, so the cell is the night price, marked; at Monday 13:00 it is
	// the flat price, marked all the same.
	night := timedTableRows(deepseekDear)[:1]
	night[0].Model.Cost.TimePrices = []config.TimePrice{{Label: "night", Timezone: "UTC", OutputPricePerMillion: f64(1.5),
		Windows: []config.CostWindow{{Days: []string{"sun"}, Start: "22:00", End: "06:00"}}}}
	night[0] = night[0].resolvedAt(deepseekDear)
	if got := costCellOf(t, renderTable(night, "", nil, ""), deepseek); got != " 1.3200  0.0440  1.5000~" {
		t.Errorf("a window past midnight, the morning after its day: COST = %q, want the night price, marked", got)
	}
	night[0] = night[0].resolvedAt(ollamaPeak)
	if got := costCellOf(t, renderTable(night, "", nil, ""), deepseek); got != " 1.3200  0.0440  3.9600~" {
		t.Errorf("a window past midnight, outside it: COST = %q, want the flat price, marked", got)
	}
}

// TestRenderTableShowsTheWindow pins #689: the CTX column shows a model's
// window compactly ("-" unknown), a profile row shows the smallest over its
// slot models ("-" when any is unknown), and the mode line names the
// highlighted model's window.
func TestRenderTableShowsTheWindow(t *testing.T) {
	mk := func(id string, w int) tableRow {
		return tableRow{Row: catalog.Row{Model: config.Model{ID: id, HostContext: w}, Location: config.LocationCloud, Status: catalog.StatusOK}}
	}
	prof := func(id string, ws ...int) tableRow {
		p := &catalog.ProfileRow{Models: map[string]config.Model{}}
		for i, w := range ws {
			p.Models[fmt.Sprint("s", i)] = config.Model{ID: fmt.Sprint(id, i), HostContext: w}
		}
		return tableRow{Row: catalog.Row{Model: config.Model{ID: id}, Profile: p}}
	}
	tbl := renderTable([]tableRow{mk("a/one", 262144), mk("a/two", 1000000), mk("a/three", 0), prof("profile/min", 200000, 131072), prof("profile/unk", 200000, 0)}, "claude", nil, "")
	want := []string{"262k", "1M", "-", "131k", "-"}
	for i, it := range tbl.items {
		if got := strings.TrimSpace(it.cells[colCtx]); got != want[i] {
			t.Errorf("row %d CTX = %q, want %q", i, got, want[i])
		}
	}
	if !strings.Contains(tbl.header, "CTX") {
		t.Errorf("header %q lacks CTX", tbl.header)
	}
	if got := remoteModeLine(tbl.items[0], 80); !strings.Contains(got, "ctx 262k") {
		t.Errorf("mode line = %q, want the window", got)
	}
	if got := remoteModeLine(tbl.items[2], 80); strings.Contains(got, "ctx") {
		t.Errorf("mode line = %q, want no window for an unknown one", got)
	}
}
