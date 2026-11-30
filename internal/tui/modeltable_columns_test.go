package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/ohanaverse/local-ai-setup/wt/internal/catalog"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/themes"
	"github.com/ohanaverse/local-ai-setup/wt/internal/usage"
)

// realisticTable is a table with the shapes real rows take: a long cloud model
// id with prices, and usage (and the last-launched marker); a
// running local model in use by two sessions; and a discovered local model
// with no family or cost.
func realisticTable() modelTable {
	rows := []tableRow{
		{
			Row: catalog.Row{
				Model: config.Model{ID: "openrouter/anthropic/claude-sonnet-4.5-thinking", ProviderID: "openrouter", ModelName: "anthropic/claude-sonnet-4.5-thinking", Family: "sonnet",
					HostContext: 1000000, HostContextSource: "set",
					Cost: config.ModelCost{InputPricePerMillion: f64(3), CachePricePerMillion: f64(0.3), OutputPricePerMillion: f64(15)}},
				Location: config.LocationCloud, Status: catalog.StatusOK,
				Wire: &modelapi.Row{ScoreDisplay: "D52", ScoreSort: f64(51.6), ScoreLabel: "deep", ScoreRated: true},
			},
			counts: usage.UsageCounts{OneDay: 3, SevenDay: 12, ThirtyDay: 104},
		},
		{
			Row: catalog.Row{
				Model: config.Model{ID: "omlx/Qwen3.8-27B-Instruct-MLX-6bit", ProviderID: "omlx", ModelName: "Qwen3.8-27B-Instruct-MLX-6bit", Family: "qwen3.8",
					HostContext: 262144, HostContextSource: "default"},
				Location: config.LocationLocal, Status: catalog.StatusOK, Running: true,
			},
			counts: usage.UsageCounts{OneDay: 1, SevenDay: 4, ThirtyDay: 9},
		},
		{
			Row: catalog.Row{
				Model:    config.Model{ID: "ollama/gemma4:9b", ProviderID: "ollama", ModelName: "gemma4:9b"},
				Location: config.LocationLocal, Status: catalog.StatusNew, Discovered: true,
			},
		},
	}
	return renderTable(rows, "claude", map[string]int{"omlx/Qwen3.8-27B-Instruct-MLX-6bit": 2}, "openrouter/anthropic/claude-sonnet-4.5-thinking")
}

// The realistic table as it was rendered before columns could be dropped,
// captured from that code, with the TIER column added after MODEL and the
// CTX cells filled in (a stated 1M, a default 262k marked "*", a discovered
// row's "-"): the header and the three rows' titles.
const (
	goldenHeader = "    FAMILY   MODEL                                            TIER  LOC    STATUS  RUNNING  COST                     CTX    1D  7D  30D"
	goldenRow0   = "  > sonnet   openrouter/anthropic/claude-sonnet-4.5-thinking  D52   cloud  ok      -         3.0000  0.3000 15.0000  1M     3   12  104"
	goldenRow1   = "2   qwen3.8  omlx/Qwen3.8-27B-Instruct-MLX-6bit               -     local  ok      run      -                        262k*  1   4   9"
	goldenRow2   = "    -        ollama/gemma4:9b                                 -     local  new     -        -                        -      0   0   0"
)

// tablePicker is the agent flow's model picker over realisticTable in a
// terminal of the given size, with the cursor on the running local row.
func tablePicker(t *testing.T, width, height int) model {
	t.Helper()
	return pickerOver(t, realisticTable(), width, height)
}

// pickerOver is the agent flow's model picker over tbl in a terminal of the
// given size, with the cursor on the second row.
func pickerOver(t *testing.T, tbl modelTable, width, height int) model {
	t.Helper()
	ml := tableList(tbl, width-2, height-2)
	ml.Select(1)
	m := model{phase: phaseModel, theme: themes.Default, agent: "claude", tag: "code", models: ml}
	return resized(t, m, width, height)
}

// shownColumns lists the headings in a header line.
func shownColumns(header string) string {
	return strings.Join(strings.Fields(header), " ")
}

// TestModelTableDropsWholeColumnsInOrder pins what a model table shows when it
// is wider than its list: whole columns go, from the right-hand end of the
// drop order (30D, 7D, 1D, cost, tier, location, family, CTX), and MODEL,
// STATUS and RUNNING always stay. Before this the terminal cut the row wherever its
// edge fell, so on an 80-column terminal a long model id pushed STATUS and
// RUNNING — whether Enter launches or starts — off the screen. Each width also
// checks that every line fits the terminal, that the three kept columns are
// whole in the header and in every row, and that the header and the rows start
// each shown column at the same place.
func TestModelTableDropsWholeColumnsInOrder(t *testing.T) {
	const all = "FAMILY MODEL TIER LOC STATUS RUNNING COST CTX 1D 7D 30D"
	for _, tc := range []struct {
		width int
		want  string
	}{
		{200, all},
		{120, "FAMILY MODEL TIER LOC STATUS RUNNING CTX"},
		{100, "FAMILY MODEL LOC STATUS RUNNING CTX"},
		{80, "MODEL STATUS RUNNING CTX"},
		{60, "MODEL STATUS RUNNING"},
		{40, "MODEL STATUS RUNNING"},
	} {
		m := tablePicker(t, tc.width, 24)
		header := m.models.Title
		if got := shownColumns(header); got != tc.want {
			t.Errorf("width %d: columns = %q, want %q", tc.width, got, tc.want)
			continue
		}
		view := m.View()
		assertFits(t, "model table", view, tc.width, 24)

		// MODEL, STATUS and RUNNING are whole in the header and in every row
		// from 75 columns up for this table: 47 + 6 + 7, two separators and
		// the 4-column prefix make a 68-column header, the list's title bar
		// needs 3 more to draw it whole, and the picker pads 4. (The rows need
		// less — no title-bar room, and their last cell is trimmed — so they
		// are whole a few columns before the header is.) Below that the list
		// cuts the line. TestModelTableColumnBoundaries pins the exact widths.
		fits := tc.width >= 75
		ids := []string{"openrouter/anthropic/claude-sonnet-4.5-thinking", "omlx/Qwen3.8-27B-Instruct-MLX-6bit", "ollama/gemma4:9b"}
		cells := [][]string{{"ok", "-"}, {"ok", "run"}, {"new", "-"}}
		if fits {
			for _, h := range []string{"MODEL", "STATUS", "RUNNING"} {
				if !strings.Contains(view, h) {
					t.Errorf("width %d: view lacks the %s heading", tc.width, h)
				}
			}
		}
		for i, it := range m.models.Items() {
			title := it.(*modelItem).Title()
			if fits && !strings.Contains(view, strings.TrimRight(title, " ")) {
				t.Errorf("width %d: row %d is not whole in the view: %q", tc.width, i, title)
			}
			// Column starts: each shown heading sits over its cell.
			for _, col := range []struct{ head, cell string }{
				{"MODEL", ids[i] + " "}, {"STATUS", cells[i][0] + " "}, {"RUNNING", cells[i][1]},
			} {
				// The header and a row's title carry the same 4-column prefix,
				// and everything before these columns is ASCII, so byte
				// offsets are column offsets.
				at := strings.Index(header, col.head)
				if at < 0 || at > len(title) || !strings.HasPrefix(title[at:], col.cell) {
					t.Errorf("width %d: row %d has no %q under the %s heading at byte %d: %q / %q", tc.width, i, col.cell, col.head, at, header, title)
				}
			}
		}
	}
}

// tableCut describes what the list cut off the table in m's view, or "" when
// the header and every row are drawn whole: the header line holds the whole
// header with no ellipsis after it, and each row's line holds the whole row
// (its exception note included) with none either. bubbles marks whatever it
// cuts with "…", and nothing in a header or in these fixtures' rows contains
// one.
func tableCut(m model) string {
	lines := strings.Split(m.View(), "\n")
	whole := func(text string) bool {
		for _, line := range lines {
			if strings.Contains(line, text) {
				return !strings.Contains(line, "…")
			}
		}
		return false
	}
	if !whole(m.models.Title) {
		return "the header"
	}
	for i, it := range m.models.Items() {
		if !whole(it.(*modelItem).Title()) {
			return fmt.Sprintf("row %d", i)
		}
	}
	return ""
}

// columnBoundary is one terminal width at which a table gains a column, and
// the columns it shows from there up to the next one.
type columnBoundary struct {
	width int
	want  string
}

// assertColumnBoundaries checks each boundary at its exact width and one
// column either side: the columns shown (one column narrower still shows the
// previous boundary's), and that at all three widths the header and every row
// are drawn whole. The first boundary is the narrowest terminal that holds
// the three columns that always stay.
func assertColumnBoundaries(t *testing.T, tbl func() modelTable, boundaries []columnBoundary) {
	t.Helper()
	for i, b := range boundaries {
		for _, width := range []int{b.width - 1, b.width, b.width + 1} {
			want := b.want
			if width < b.width {
				if i == 0 {
					continue // narrower than the kept columns: something is cut
				}
				want = boundaries[i-1].want
			}
			m := pickerOver(t, tbl(), width, 24)
			if got := shownColumns(m.models.Title); got != want {
				t.Errorf("width %d: columns = %q, want %q", width, got, want)
			}
			if cut := tableCut(m); cut != "" {
				t.Errorf("width %d: %s is cut or followed by an ellipsis:\n%s", width, cut, m.View())
			}
		}
	}
}

// TestModelTableColumnBoundaries pins the exact terminal width at which each
// column of the realistic table appears, and that one column narrower it is
// still hidden — with the header and every row whole on both sides. The fit
// has to leave the list's title bar three columns beyond the header (two
// spaces it appends, one it reserves for a spinner); a fit that counted less
// kept a column one to three columns too long, and the header then read
// "RUNNIN…" or grew a stray "…" after its last heading while the rows under
// it were fine. Below the first width the three kept columns do not fit and
// the header is the first thing cut.
func TestModelTableColumnBoundaries(t *testing.T) {
	assertColumnBoundaries(t, realisticTable, []columnBoundary{
		// 68 columns of header (prefix 4, 47 + 6 + 7, two separators), the
		// title bar's 3, the picker's 4.
		{75, "MODEL STATUS RUNNING"},
		// CTX is the last column given up, so the first one gained: as the
		// header's last heading it costs "CTX" and its separator.
		{80, "MODEL STATUS RUNNING CTX"},
		{89, "FAMILY MODEL STATUS RUNNING CTX"},
		{96, "FAMILY MODEL LOC STATUS RUNNING CTX"},
		// TIER is 4 columns and its separator 2.
		{102, "FAMILY MODEL TIER LOC STATUS RUNNING CTX"},
		{127, "FAMILY MODEL TIER LOC STATUS RUNNING COST CTX"},
		// From here CTX is no longer the last heading: it is padded to its
		// widest cell ("262k*", 5 columns) before 1D.
		{133, "FAMILY MODEL TIER LOC STATUS RUNNING COST CTX 1D"},
		{137, "FAMILY MODEL TIER LOC STATUS RUNNING COST CTX 1D 7D"},
		{142, "FAMILY MODEL TIER LOC STATUS RUNNING COST CTX 1D 7D 30D"},
		{157, "FAMILY MODEL TIER LOC STATUS RUNNING COST CTX 1D 7D 30D"},
	})
	// One column short of the first boundary the rows still fit — they need no
	// title-bar room — and the header is what is cut.
	if cut := tableCut(tablePicker(t, 74, 24)); cut != "the header" {
		t.Errorf("width 74: cut = %q, want the header cut and the rows whole", cut)
	}
}

// TestCtxIsTheLastColumnDropped pins where CTX sits in both drop orders: the
// last column given up, after usage, cost, the score, location and family,
// because the window is what decides whether a session fits and costs one
// short cell. A width that used to drop CTX (120 columns, which showed COST
// but not CTX) now keeps it, and a 40-column table still keeps MODEL, STATUS
// and RUNNING, which are in neither order.
func TestCtxIsTheLastColumnDropped(t *testing.T) {
	want := []int{col30D, col7D, col1D, colCost, colTier, colLoc, colFamily, colCtx}
	if !slices.Equal(colDropOrder, want) {
		t.Errorf("colDropOrder = %v, want %v", colDropOrder, want)
	}
	unrated := append([]int{colTier}, slices.DeleteFunc(slices.Clone(want), func(c int) bool { return c == colTier })...)
	if !slices.Equal(unratedDropOrder, unrated) {
		t.Errorf("unratedDropOrder = %v, want %v", unratedDropOrder, unrated)
	}
	if header := tablePicker(t, 120, 24).models.Title; !strings.Contains(header, "CTX") {
		t.Errorf("width 120: header %q lacks CTX", header)
	}
	got := shownColumns(tablePicker(t, 40, 24).models.Title)
	for _, h := range []string{"MODEL", "STATUS", "RUNNING"} {
		if !strings.Contains(got, h) {
			t.Errorf("width 40: columns %q lack %s", got, h)
		}
	}
}

// TestModelTableUnchangedWhenItFits pins that at a width with room for
// everything the table is byte for byte what it was before columns could be
// dropped: the same columns, order and padding, the marker and ref prefixes,
// and trailing spaces trimmed on a row with no trailing cell. The expected
// strings were captured from the code as it was.
func TestModelTableUnchangedWhenItFits(t *testing.T) {
	m := tablePicker(t, 200, 24)
	if m.models.Title != goldenHeader {
		t.Errorf("header = %q, want %q", m.models.Title, goldenHeader)
	}
	for i, want := range []string{goldenRow0, goldenRow1, goldenRow2} {
		it := m.models.Items()[i].(*modelItem)
		if got := it.Title(); got != want {
			t.Errorf("row %d = %q, want %q", i, got, want)
		}
		if it.FilterValue() != want[rowPrefixWidth:] {
			t.Errorf("row %d filter value = %q, want the row without its prefix", i, it.FilterValue())
		}
	}
	// A freshly built table, before any list has sized it, is the full one too.
	tbl := realisticTable()
	if tbl.header != goldenHeader || tbl.items[0].Title() != goldenRow0 {
		t.Errorf("unsized table = %q / %q, want the full table", tbl.header, tbl.items[0].Title())
	}
}

// TestModelTableResizeKeepsCursorMarkAndFilter pins that narrowing the
// terminal and widening it again only changes which columns are drawn: the
// full table comes back, and the selected row, the last-launched marker, the
// in-use digit and an applied filter are all as they were. The table is not
// rebuilt on a resize — rebuilding would mean probing the inventory again and
// risk moving the cursor to another model.
func TestModelTableResizeKeepsCursorMarkAndFilter(t *testing.T) {
	m := tablePicker(t, 200, 24)
	m.models.SetFilterText("o") // matches all three rows; stays applied
	m = resized(t, m, 200, 24)
	visible := len(m.models.VisibleItems())
	if m.models.FilterState() != list.FilterApplied || visible == 0 {
		t.Fatalf("filter state = %v with %d rows, want an applied filter with rows", m.models.FilterState(), visible)
	}
	m.models.Select(1)
	selected := selectedModelID(m)

	narrow := resized(t, m, 60, 24)
	if got := shownColumns(narrow.models.Title); got != "MODEL STATUS RUNNING" {
		t.Fatalf("narrow columns = %q, want only the three that always stay", got)
	}
	wide := resized(t, narrow, 200, 24)

	for name, got := range map[string]model{"narrow": narrow, "wide again": wide} {
		if selectedModelID(got) != selected {
			t.Errorf("%s: cursor on %q, want %q", name, selectedModelID(got), selected)
		}
		if got.models.FilterState() != list.FilterApplied || got.models.FilterValue() != "o" || len(got.models.VisibleItems()) != visible {
			t.Errorf("%s: filter = %v %q with %d rows, want the applied \"o\" with %d", name, got.models.FilterState(), got.models.FilterValue(), len(got.models.VisibleItems()), visible)
		}
		first := got.models.Items()[0].(*modelItem).Title()
		second := got.models.Items()[1].(*modelItem).Title()
		if !strings.HasPrefix(first, "  > ") || !strings.HasPrefix(second, "2   ") {
			t.Errorf("%s: prefixes = %q / %q, want the marker and the in-use digit kept", name, first[:4], second[:4])
		}
	}
	if wide.models.Title != goldenHeader || wide.models.Items()[0].(*modelItem).Title() != goldenRow0 {
		t.Errorf("after widening: header = %q, want the full table back", wide.models.Title)
	}
}

// TestModelTableFilterMatchesHiddenColumns pins that the filter still matches
// on the whole row when columns are not drawn: on a narrow terminal the FAMILY
// and LOC columns are hidden, and a user who types a family name or "local"
// must still find the row. The filter value is the full table's line, not the
// line on screen.
func TestModelTableFilterMatchesHiddenColumns(t *testing.T) {
	m := tablePicker(t, 60, 24)
	if strings.Contains(m.View(), "sonnet ") || strings.Contains(m.models.Title, "FAMILY") {
		t.Fatalf("fixture: the FAMILY column is still drawn at 60 columns: %q", m.models.Title)
	}
	for query, want := range map[string]string{
		"sonnet":  "openrouter/anthropic/claude-sonnet-4.5-thinking",
		"qwen3.8": "omlx/Qwen3.8-27B-Instruct-MLX-6bit",
		"15.0000": "openrouter/anthropic/claude-sonnet-4.5-thinking",
	} {
		m.models.SetFilterText(query)
		var got []string
		for _, it := range m.models.VisibleItems() {
			got = append(got, it.(*modelItem).model.ID)
		}
		if len(got) == 0 || got[0] != want {
			t.Errorf("filter %q matched %v, want %s first", query, got, want)
		}
	}
}

// TestStandalonePickerDropsColumnsToo pins that the picker `wt start` and
// `wt smoke` use applies the same rule: it renders the same table, so on a
// narrow terminal it must keep MODEL, STATUS and RUNNING whole as well, and
// give the full table back when widened.
func TestStandalonePickerDropsColumnsToo(t *testing.T) {
	stubUsageStore(t)
	pm := newPickModel(pickRows(), modelapi.ScoresInfo{}, themes.Default)
	full := pm.list.Title

	// 50 is the narrowest terminal that holds the header with FAMILY and CTX
	// (the last column dropped): 47 columns, and the 3 the list's title bar
	// needs beyond it (this picker has no side padding).
	next, _ := pm.Update(tea.WindowSizeMsg{Width: 50, Height: 24})
	narrow := next.(pickModel)
	if got := shownColumns(narrow.list.Title); got != "FAMILY MODEL STATUS RUNNING CTX" {
		t.Errorf("columns at 50 = %q, want survey, usage, cost and location dropped", got)
	}
	assertFits(t, "standalone picker", narrow.View(), 50, 24)
	if view := narrow.View(); !strings.Contains(view, "omlx/qwen3.8") || !strings.Contains(view, "RUNNING") || strings.Contains(view, "RUNNING…") {
		t.Errorf("view at 50 = %q, want the model id and the running column, whole", view)
	}

	next, _ = narrow.Update(tea.WindowSizeMsg{Width: 160, Height: 24})
	if got := next.(pickModel).list.Title; got != full {
		t.Errorf("header after widening = %q, want %q", got, full)
	}
}
