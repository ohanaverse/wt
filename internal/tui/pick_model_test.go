package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/themes"
)

// TestPickModelEnterSelectsHighlightedModel asserts that Enter on the
// standalone model picker (used by callers like wt smoke that don't run the
// full worktree->agent->model TUI state machine) selects the currently
// highlighted row and signals completion via tea.Quit. wt smoke needs this
// exact selection semantics so the model a user sees highlighted is the one
// that gets smoke-tested.
func TestPickModelEnterSelectsHighlightedModel(t *testing.T) {
	stubUsageStore(t)
	models := []config.Model{
		{ID: "ollama/gemma4:9b", ModelName: "gemma4:9b", ProviderID: "ollama", Family: "gemma4"},
		{ID: "ollama/qwen3.8:27b", ModelName: "qwen3.8:27b", ProviderID: "ollama", Family: "qwen3.8"},
	}
	m := newPickModel(rowsOf(nil, models), modelapi.ScoresInfo{}, themes.Default)

	got, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	gm := got.(pickModel)

	if cmd == nil {
		t.Fatalf("cmd = nil, want tea.Quit")
	}
	if gm.canceled {
		t.Errorf("canceled = true, want false")
	}
	want := gm.list.Items()[0].(*modelItem).model.ID
	if gm.selected.ID != want {
		t.Errorf("selected = %q, want %q (the highlighted row)", gm.selected.ID, want)
	}
}

// TestPickStartModelDefaultsToNativeRow pins the disclosed consequence of
// #172 on the standalone pickers (wt smoke, wt start): newPickModel never
// calls Select, so the highlighted row is index 0 — the first sorted row —
// and native-first therefore makes a native model what a bare Enter picks.
// The cursor has no other default, so a sort change moves this silently: the
// test is what makes the behavior deliberate rather than incidental.
func TestPickStartModelDefaultsToNativeRow(t *testing.T) {
	stubUsageStore(t)
	models := []config.Model{
		{ID: "openrouter/cheap", ModelName: "cheap", ProviderID: "openrouter", Family: "cheap", Cost: config.ModelCost{InputPricePerMillion: f64(0.1), OutputPricePerMillion: f64(0.1)}},
		{ID: "claude/native", ModelName: "native", ProviderID: "claude", Family: "claude", Native: true},
	}
	m := newPickModel(rowsOf(nil, models), modelapi.ScoresInfo{}, themes.Default)

	if got := m.list.Index(); got != 0 {
		t.Fatalf("initial cursor = %d, want 0 (no explicit default is set)", got)
	}
	it, ok := m.list.Items()[0].(*modelItem)
	if !ok {
		t.Fatalf("item 0 is %T, want *modelItem", m.list.Items()[0])
	}
	if it.model.ID != "claude/native" {
		t.Errorf("highlighted row = %q, want claude/native — the native row must open highlighted", it.model.ID)
	}

	got, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if gm := got.(pickModel); gm.selected.ID != "claude/native" {
		t.Errorf("bare Enter selected %q, want claude/native", gm.selected.ID)
	}
}

// TestPickStartModelShowsScoresFromTheRows pins that the standalone pickers
// (wt start, wt smoke) show the score the model server sent in each row: the
// scorer's display, right-aligned, an unrated model's bare score included.
// While they took config.Models they had no score to show and every TIER
// cell was "-".
func TestPickStartModelShowsScoresFromTheRows(t *testing.T) {
	stubUsageStore(t)
	scoreFixture(t)
	models := []config.Model{
		{ID: "openrouter/a", ProviderID: "openrouter", ModelName: "a", Family: "a"},
		{ID: "omlx/qwen3.8", ProviderID: "omlx", ModelName: "qwen3.8", Family: "qwen3.8"},
		{ID: "openrouter/b", ProviderID: "openrouter", ModelName: "b", Family: "b"},
	}
	m := newPickModel(rowsOf(nil, models), modelapi.ScoresInfo{}, themes.Default)
	want := []string{"S44", "Q31", "  9"}
	items := m.list.Items()
	if len(items) != len(want) {
		t.Fatalf("%d rows, want %d", len(items), len(want))
	}
	for i, w := range want {
		it := items[i].(*modelItem)
		if got := strings.TrimRight(it.cells[colTier], " "); got != w {
			t.Errorf("row %d (%s): TIER = %q, want %q", i, it.model.ID, got, w)
		}
	}
}

// TestPickStartModelSortsAnAliasIntoItsBand pins a consequence of the
// standalone pickers taking the model server's rows: an alias row carries
// its Kind, so it sorts in the alias band, after the native rows and before
// every model whatever their scores, as in the launcher's picker. While the
// pickers took config.Models (no Kind) an alias sorted among the models.
func TestPickStartModelSortsAnAliasIntoItsBand(t *testing.T) {
	stubUsageStore(t)
	rows := []modelapi.Row{
		{ID: "openrouter/b", ProviderID: "openrouter", ModelName: "b", Family: "b", Location: "cloud",
			State: modelapi.StateRunning, Action: modelapi.ActionLaunch, ScoreDisplay: "S95", ScoreSort: f64(95), ScoreRated: true},
		{ID: "omlx/a", ProviderID: "omlx", ModelName: "a", Family: "a", Location: "local",
			State: modelapi.StateRunning, Action: modelapi.ActionLaunch, ScoreDisplay: "S90", ScoreSort: f64(90), ScoreRated: true},
		{ID: "alias/coder", ProviderID: "alias", ModelName: "coder", Family: "alias", Location: "cloud", Kind: modelapi.KindAlias,
			State: modelapi.StateRunning, Action: modelapi.ActionLaunch, ScoreDisplay: "S40", ScoreSort: f64(40), ScoreRated: true},
		{ID: "claude/native", ProviderID: "claude", ModelName: "native", Family: "claude", Location: "cloud", Native: true,
			State: modelapi.StateRunning, Action: modelapi.ActionLaunch},
	}
	m := newPickModel(rows, modelapi.ScoresInfo{}, themes.Default)
	var got []string
	for _, item := range m.list.Items() {
		got = append(got, item.(*modelItem).model.ID)
	}
	if want := "claude/native,alias/coder,omlx/a,openrouter/b"; strings.Join(got, ",") != want {
		t.Errorf("order = %s, want %s", strings.Join(got, ","), want)
	}
}

// TestPickStartModelHonorsTheServersState pins that the standalone pickers
// read what a row does from the model server's row, not from a rule of their
// own: a running local model reads RUNNING "run" (they used to show every
// local model as stopped and startable), and a row the server blocks keeps
// Enter from selecting it and shows the server's reason.
func TestPickStartModelHonorsTheServersState(t *testing.T) {
	stubUsageStore(t)
	rows := []modelapi.Row{
		{ID: "omlx/a", ProviderID: "omlx", ModelName: "a", Family: "a", Location: "local",
			State: modelapi.StateRunning, Action: modelapi.ActionLaunch},
		{ID: "omlx/z", ProviderID: "omlx", ModelName: "z", Family: "z", Location: "local",
			State: modelapi.StateStopped, Action: modelapi.ActionBlock, BlockReason: "x"},
	}
	m := newPickModel(rows, modelapi.ScoresInfo{}, themes.Default)
	blocked := -1
	for i, item := range m.list.Items() {
		it := item.(*modelItem)
		switch it.model.ID {
		case "omlx/a":
			if got := strings.TrimSpace(it.cells[colRunning]); got != "run" || it.start || it.blocked != "" {
				t.Errorf("omlx/a: RUNNING = %q start %v blocked %q, want run, a launch row", got, it.start, it.blocked)
			}
		case "omlx/z":
			blocked = i
		}
	}
	if blocked < 0 {
		t.Fatal("no omlx/z row")
	}
	m.list.Select(blocked)
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if pm := next.(pickModel); cmd != nil || pm.selected.ID != "" || pm.notice != "x" {
		t.Errorf("Enter on the blocked row: selected %q notice %q cmd %v, want no selection and the notice x", pm.selected.ID, pm.notice, cmd)
	}
}

// TestPickStartModelExplainsMissingScores pins Ruling P5 on the standalone
// pickers: handed a catalog whose scores have a problem, the highlighted
// row's mode line ends with it ("scores: no scores file") and the picker
// shows it under the table, within the terminal; handed a catalog with no
// problem, nothing is added. Without it a wt start or wt smoke user sees a
// column of dashes and no reason anywhere.
func TestPickStartModelExplainsMissingScores(t *testing.T) {
	stubUsageStore(t)
	models := []config.Model{
		{ID: "openrouter/a", ProviderID: "openrouter", ModelName: "a", Family: "a"},
		{ID: "openrouter/b", ProviderID: "openrouter", ModelName: "b", Family: "b"},
	}
	const note = "scores: no scores file"
	for _, c := range []struct {
		name   string
		scores modelapi.ScoresInfo
		want   bool
	}{
		{"no scores file", modelapi.ScoresInfo{Problem: "no scores file"}, true},
		{"scores fine", modelapi.ScoresInfo{}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := newPickModel(rowsOf(nil, models), c.scores, themes.Default)
			it := m.list.SelectedItem().(*modelItem)
			line := remoteModeLine(it, 200)
			if got := strings.HasSuffix(line, note); got != c.want {
				t.Errorf("mode line = %q, ends with %q: %v, want %v", line, note, got, c.want)
			}
			if !c.want && strings.Contains(line, "scores:") {
				t.Errorf("mode line = %q, want no scores note", line)
			}
			next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
			view := next.View()
			if got := strings.Contains(view, note); got != c.want {
				t.Errorf("view shows %q: %v, want %v:\n%s", note, got, c.want, view)
			}
			if got := lipgloss.Height(view); got != 24 {
				t.Errorf("view is %d lines, want the terminal's 24", got)
			}
		})
	}
}

// TestPickModelCancelKeys asserts each cancel key quits the standalone picker
// without a selection.
func TestPickModelCancelKeys(t *testing.T) {
	cases := []struct {
		name string
		key  tea.KeyMsg
	}{
		// Esc cancels without a selection, so a caller can distinguish "user
		// picked nothing" from "user picked the first model" and must not
		// silently launch a default.
		{"esc", tea.KeyMsg{Type: tea.KeyEsc}},
		// Mirrors the whole-TUI convention (app_test.go's TestUpdateQuitKeys)
		// that Ctrl+C always quits immediately, even though this picker is a
		// separate, standalone Bubble Tea program from the main app.
		{"ctrl+c", tea.KeyMsg{Type: tea.KeyCtrlC}},
		// 'q' cancels the picker outside filter mode, matching the main TUI's
		// universal quit-key convention.
		{"q when idle", tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stubUsageStore(t)
			models := []config.Model{{ID: "ollama/gemma4:9b", Family: "gemma4"}}
			m := newPickModel(rowsOf(nil, models), modelapi.ScoresInfo{}, themes.Default)

			got, cmd := m.Update(tc.key)
			gm := got.(pickModel)

			if cmd == nil {
				t.Fatalf("cmd = nil, want tea.Quit")
			}
			if !gm.canceled {
				t.Errorf("canceled = false, want true")
			}
		})
	}
}

// TestPickModelQTypesIntoFilterInsteadOfQuitting asserts that 'q' while the
// list's incremental filter is open types into the query instead of
// canceling the picker — the same filter-key mishandling class of bug fixed
// for the main TUI's model phase (TestQDoesNotQuitWhileFilteringModelList)
// must not reappear in this standalone picker.
func TestPickModelQTypesIntoFilterInsteadOfQuitting(t *testing.T) {
	stubUsageStore(t)
	models := []config.Model{
		{ID: "ollama/qwen3.8:27b", ModelName: "qwen3.8:27b", ProviderID: "ollama", Family: "qwen3.8"},
		{ID: "ollama/other", ModelName: "other", ProviderID: "ollama"},
	}
	m := newPickModel(rowsOf(nil, models), modelapi.ScoresInfo{}, themes.Default)
	m.list, _ = m.list.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	if m.list.FilterState() != list.Filtering {
		t.Fatalf("filter state = %v, want Filtering", m.list.FilterState())
	}

	got, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	gm := got.(pickModel)

	if gm.canceled {
		t.Errorf("canceled = true, want false (quit hijacked the filter keystroke)")
	}
	if !strings.Contains(gm.list.FilterInput.Value(), "q") {
		t.Errorf("filter input = %q, want to contain q", gm.list.FilterInput.Value())
	}
}

// TestPickModelViewHeaderAlignsWithRows renders the standalone picker's real
// list view and checks the header's FAMILY and MODEL columns start at the same
// rune offset as the first row's cells. Both the title style and the list's
// TitleBar padding must be cleared (shared styleTableTitle helper), otherwise
// the header shifts relative to the rows in wt smoke's picker.
func TestPickModelViewHeaderAlignsWithRows(t *testing.T) {
	stubUsageStore(t)
	models := []config.Model{{ID: "ollama/gemma4:9b", ModelName: "gemma4:9b", ProviderID: "ollama", Family: "gemma4"}}
	pm := newPickModel(rowsOf(nil, models), modelapi.ScoresInfo{}, themes.Default)

	assertHeaderAlignsWithRow(t, pm.View(), "ollama/gemma4:9b", "gemma4")
}

// TestPickModelEnterOnBlockedRowDoesNotSelect verifies pressing Enter on a
// blocked row (e.g. a model missing from disk) keeps the picker open and shows
// the reason, while Enter on a normal row selects it. `wt start` lists blocked
// rows for visibility; letting Enter pick one would start a doomed model.
func TestPickModelEnterOnBlockedRowDoesNotSelect(t *testing.T) {
	items := []list.Item{
		&modelItem{model: config.Model{ID: "ollama/gone"}, blocked: "ollama/gone is not on disk — pull or download it first"},
		&modelItem{model: config.Model{ID: "ollama/ok"}},
	}
	m := pickModel{list: list.New(items, list.NewDefaultDelegate(), 80, 24)}

	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	pm := next.(pickModel)
	if cmd != nil || pm.selected.ID != "" || !strings.Contains(pm.notice, "not on disk") {
		t.Fatalf("blocked Enter: selected=%q notice=%q cmd=%v, want no selection and a notice", pm.selected.ID, pm.notice, cmd)
	}
	pm.list.CursorDown()
	next, _ = pm.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if got := next.(pickModel).selected.ID; got != "ollama/ok" {
		t.Fatalf("selected = %q, want ollama/ok", got)
	}
}

// rowsPickModel is the standalone picker with the given number of rows, before
// the terminal has reported a size.
func rowsPickModel(t *testing.T, rows int) pickModel {
	t.Helper()
	stubUsageStore(t)
	stubRunning(t, "omlx/qwen3.8")
	cfg := rowsConfig(rows)
	pm := newPickModel(rowsOf(nil, cfg.Models), modelapi.ScoresInfo{}, themes.Default)
	if got := len(pm.list.Items()); got != rows {
		t.Fatalf("standalone picker has %d rows, want %d", got, rows)
	}
	return pm
}

// TestStandalonePickerFitsWithHelpOpenAndANotice pins that the picker
// `wt start` and `wt smoke` use stays within the terminal when `?` opens the
// full help and Enter on a blocked row then adds its one-line notice — for
// every row count and height, and with the window size reported again while
// the help is open. The expanded help can tip the list onto a second page,
// which adds a pagination line, and the notice takes a line of its own; the
// list is fitted to its frame after each of those messages (pickModel.fit). A
// view one line over loses the table's header line off the top.
//
// A terminal too short for the expanded help plus the notice is not counted:
// the list keeps its least height there, as in the agent flow's picker.
func TestStandalonePickerFitsWithHelpOpenAndANotice(t *testing.T) {
	var helpOnly, withNotice, resizedOpen tooTall
	for rows := 2; rows <= 49; rows++ {
		base := rowsPickModel(t, rows)
		// Enter on the highlighted row must show a notice, not select it.
		base.list.SelectedItem().(*modelItem).blocked = "claude/opus cannot be started here"
		for height := 12; height <= 60; height++ {
			name := fmt.Sprintf("%d rows, height %d", rows, height)
			size := tea.WindowSizeMsg{Width: 80, Height: height}
			next, _ := base.Update(size)
			next, _ = next.Update(helpKey)
			open := next.(pickModel)
			if !open.list.Help.ShowAll {
				t.Fatalf("%s: the full help did not open", name)
			}
			if _, floor := listExtent(open.list, 80); floor > height-1 {
				continue
			}
			helpOnly.check(name, open.View(), height)

			enter := tea.KeyMsg{Type: tea.KeyEnter}
			next, cmd := open.Update(enter)
			noticed := next.(pickModel)
			if cmd != nil || noticed.notice == "" {
				t.Fatalf("%s: Enter on the blocked row: notice = %q cmd = %v, want a notice and no selection", name, noticed.notice, cmd)
			}
			withNotice.check(name, noticed.View(), height)

			next, _ = open.Update(size)
			next, _ = next.Update(enter)
			resizedOpen.check(name, next.View(), height)
		}
	}
	helpOnly.report(t, "standalone picker, help open")
	withNotice.report(t, "standalone picker, help open and a notice showing")
	resizedOpen.report(t, "standalone picker, help open, size reported again, and a notice showing")
}

// TestStandalonePickerFitsItsListToTheNotice pins that the picker's list is
// sized from the frame its View renders, not from a number kept beside it. The
// picker used to size its list to the window minus a literal two and add the
// notice in View, so any line added to View was a line nobody counted — the
// view grew past the terminal and Bubble Tea dropped the table's header off
// the top. Now the notice is part of the frame: without one the view is
// exactly the terminal's height, with nothing held back for it; raising it
// takes its line from the list; and the next key gives the line back.
func TestStandalonePickerFitsItsListToTheNotice(t *testing.T) {
	const width, height = 80, 24
	base := rowsPickModel(t, 40) // more rows than fit: the list fills its height
	base.list.SelectedItem().(*modelItem).blocked = "claude/opus cannot be started here"

	next, _ := base.Update(tea.WindowSizeMsg{Width: width, Height: height})
	sized := next.(pickModel)
	if got := lipgloss.Height(sized.View()); got != height {
		t.Fatalf("no notice: view is %d lines, want all %d of the terminal's", got, height)
	}

	next, _ = sized.Update(tea.KeyMsg{Type: tea.KeyEnter})
	noticed := next.(pickModel)
	view := noticed.View()
	if !strings.Contains(view, "claude/opus cannot be started here") {
		t.Fatalf("Enter on the blocked row: view does not show the notice:\n%s", view)
	}
	if got := lipgloss.Height(view); got != height {
		t.Fatalf("notice showing: view is %d lines, want %d: the notice's line comes out of the list", got, height)
	}
	if got, want := noticed.list.Height(), sized.list.Height()-1; got != want {
		t.Fatalf("notice showing: list height = %d, want %d (one line given to the notice)", got, want)
	}

	next, _ = noticed.Update(tea.KeyMsg{Type: tea.KeyDown})
	cleared := next.(pickModel)
	if cleared.notice != "" || cleared.list.Height() != sized.list.Height() {
		t.Fatalf("after the next key: notice = %q list height = %d, want the notice gone and the list back at %d",
			cleared.notice, cleared.list.Height(), sized.list.Height())
	}
	if got := lipgloss.Height(cleared.View()); got != height {
		t.Fatalf("notice cleared: view is %d lines, want %d", got, height)
	}
}

// TestStandalonePickerNeverSizesItsListToNothing pins that a terminal
// reporting no columns or no lines (some do, briefly, while a window is being
// created) does not hand bubbles a width of zero: the agent flow's picker
// floors the width at one for the same reason, and the two pickers size the
// same table. The view must still render.
func TestStandalonePickerNeverSizesItsListToNothing(t *testing.T) {
	for _, size := range [][2]int{{0, 0}, {0, 24}, {80, 0}} {
		next, _ := rowsPickModel(t, 3).Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		pm := next.(pickModel)
		if pm.list.Width() < 1 {
			t.Errorf("terminal %dx%d: list width = %d, want at least 1", size[0], size[1], pm.list.Width())
		}
		_ = pm.View() // must not panic
	}
}
