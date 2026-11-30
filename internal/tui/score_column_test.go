// Tests for the TIER column, the score's note on the mode line, the scores
// problem after it and the scores on a slot profile's slot line: the advisory
// scores the model server sends in each catalog row's score_* fields, shown
// in the picker as guidance for choosing a model.
package tui

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
	"github.com/ohanaverse/local-ai-setup/wt/internal/themes"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tuilayout"
)

// wireScore is the score fields catalogFor puts on one model's row.
type wireScore struct {
	display        string
	sort           float64
	hasSort        bool
	label, summary string
	rated          bool
}

// testScores is the scores catalogFor puts on its rows, keyed
// provider_id/model_name; nil (the default) is a catalog with no scores.
var testScores map[string]wireScore

// withScores makes catalogFor's rows carry m's scores for the test.
func withScores(t *testing.T, m map[string]wireScore) {
	t.Helper()
	old := testScores
	testScores = m
	t.Cleanup(func() { testScores = old })
}

// scoreFixture scores the slot fixture's models: openrouter/a standard with
// three sources and high confidence, omlx/qwen3.8 quick with one source and
// low confidence, openrouter/b unrated with a score of 9.3. claude/opus has
// no entry.
func scoreFixture(t *testing.T) {
	t.Helper()
	withScores(t, map[string]wireScore{
		"openrouter/a": {display: "S44", sort: 44.3, hasSort: true, label: "standard", summary: "score 44 (3 sources) · high confidence", rated: true},
		"omlx/qwen3.8": {display: "Q31", sort: 31.2, hasSort: true, label: "quick", summary: "score 31 (1 source) · low confidence", rated: true},
		"openrouter/b": {display: "9", sort: 9.3, hasSort: true, label: "unrated", summary: "score 9 (2 sources)"},
	})
}

// oneTooNarrow is the layout of tbl fitted one column narrower than its full
// width, so exactly the first column of its drop order is given up.
func oneTooNarrow(tbl modelTable) *tuilayout.Columns {
	cols := tbl.items[0].cols
	cols.Fit(1 << 20)
	full := max(cols.Width(), utf8.RuneCountInString(cols.Header())+tuilayout.TitleRoom)
	cols.Fit(full - 1)
	return cols
}

// TestScoreColumnShowsTheDisplayCells pins the TIER cell of every kind of
// row: the scorer's display, right-aligned to the table's widest; an unrated
// model's score ("  9"); "-" for a model the scorer has no entry for and for
// a slot-profile row, whose slots' scores go on its slot line instead (rated
// ones only).
func TestScoreColumnShowsTheDisplayCells(t *testing.T) {
	scoreFixture(t)
	tbl := slotTable(t, slotTestConfig(), slotRowChecks())
	if !strings.Contains(tbl.header, "TIER") {
		t.Fatalf("header %q has no TIER column", tbl.header)
	}
	for id, want := range map[string]string{
		"openrouter/a":  "S44",
		"omlx/qwen3.8":  "Q31",
		"openrouter/b":  "  9",
		"claude/opus":   "-",
		"profile/cloud": "-",
		"profile/mixed": "-",
	} {
		if got := strings.TrimRight(tableItem(t, tbl, id).cells[colTier], " "); got != want {
			t.Errorf("%s: TIER = %q, want %q", id, got, want)
		}
	}
	if got := tableItem(t, tbl, "profile/mixed").slotTiers; got["sonnet"] != "S44" || got["haiku"] != "Q31" {
		t.Errorf("profile/mixed: slot scores = %v, want sonnet S44 and haiku Q31", got)
	}
	// Unfilled slots hold the default's model (catalog.ProfileRow.Models) and
	// are scored with it; slotLine lists only the filled ones.
	if got := tableItem(t, tbl, "profile/cloud").slotTiers; got["opus"] != "S44" || got["haiku"] != "" {
		t.Errorf("profile/cloud: slot scores = %v, want opus S44 and none for haiku (its model is unrated)", got)
	}
}

// TestScoreColumnWithoutScores pins that a catalog with no scores changes
// nothing but the TIER cells, which are all "-": the picker opens, and no
// mode line carries a score note and no slot line a score.
func TestScoreColumnWithoutScores(t *testing.T) {
	tbl := slotTable(t, slotTestConfig(), slotRowChecks())
	for _, it := range tbl.items {
		if got := strings.TrimSpace(it.cells[colTier]); got != "-" {
			t.Errorf("%s: TIER = %q with no scores, want -", it.model.ID, got)
		}
		if it.tier != nil || it.slotTiers != nil {
			t.Errorf("%s: score note %q / slot scores %v with no scores", it.model.ID, it.tier, it.slotTiers)
		}
	}
}

// TestAnAllDashTierColumnIsDroppedFirst pins which column a table one
// column too wide for its list gives up: with scores, the 30D usage
// column, so TIER outlasts the usage columns and COST; with no row scored
// (no scores on the model server, the case of a user who never ran a
// scorer), TIER, a column of dashes. Without this, that user's picker drops
// COST at a width where it fits beside everything but the dashes.
func TestAnAllDashTierColumnIsDroppedFirst(t *testing.T) {
	t.Run("scored", func(t *testing.T) {
		scoreFixture(t)
		cols := oneTooNarrow(slotTable(t, slotTestConfig(), slotRowChecks()))
		if cols.Shown(col30D) || !cols.Shown(colTier) || !cols.Shown(col7D) {
			t.Errorf("scored table: 30D shown %v, 7D shown %v, TIER shown %v; want 30D dropped and 7D and TIER kept", cols.Shown(col30D), cols.Shown(col7D), cols.Shown(colTier))
		}
	})
	t.Run("no scores", func(t *testing.T) {
		cols := oneTooNarrow(slotTable(t, slotTestConfig(), slotRowChecks()))
		if cols.Shown(colTier) || !cols.Shown(col30D) || !cols.Shown(colCost) {
			t.Errorf("unscored table: TIER shown %v, 30D shown %v, COST shown %v; want only TIER dropped", cols.Shown(colTier), cols.Shown(col30D), cols.Shown(colCost))
		}
	})
}

// TestUnratedButScoredOnlyTableKeepsTheScoreColumn pins that a score the
// scorer does not stand behind as a rating still says something: a table
// whose only score is an unrated "9" draws it, and its TIER column is not the
// first one given up (the all-dash test reads the cells, not the rating).
func TestUnratedButScoredOnlyTableKeepsTheScoreColumn(t *testing.T) {
	withScores(t, map[string]wireScore{"openrouter/b": {display: "9", sort: 9.3, hasSort: true, label: "unrated"}})
	tbl := slotTable(t, slotTestConfig(), slotRowChecks())
	if got := strings.TrimRight(tableItem(t, tbl, "openrouter/b").cells[colTier], " "); got != "9" {
		t.Errorf("openrouter/b: TIER = %q, want 9", got)
	}
	cols := oneTooNarrow(tbl)
	if !cols.Shown(colTier) || cols.Shown(col30D) {
		t.Errorf("TIER shown %v, 30D shown %v; want 30D dropped first and TIER kept", cols.Shown(colTier), cols.Shown(col30D))
	}
}

// TestWireSlotShortsSkipUnratedScores pins that a slot line names rated
// models' scores only: a slot whose model's score is unrated gets no entry
// (a bare number after a model name would read as part of it), while the
// profile's rated slot still has its score.
func TestWireSlotShortsSkipUnratedScores(t *testing.T) {
	scoreFixture(t)
	checks := []profiles.SlotCheck{slotCheckFor(1, "mixed", "sonnet", map[string]string{"sonnet": "openrouter/b", "haiku": "omlx/qwen3.8"})}
	tbl := slotTable(t, slotTestConfig(), checks)
	got := tableItem(t, tbl, "profile/mixed").slotTiers
	if _, ok := got["sonnet"]; ok {
		t.Errorf("profile/mixed: slot scores = %v, want no entry for sonnet (openrouter/b is unrated)", got)
	}
	if got["haiku"] != "Q31" {
		t.Errorf("profile/mixed: slot scores = %v, want haiku Q31", got)
	}
}

// TestSlotLineScores pins the slot line with scores: each rated slot model's
// display after its name, and on a narrow line the scores given up before
// any slot is.
func TestSlotLineScores(t *testing.T) {
	shorts := map[string]string{"opus": "S44", "haiku": "Q34"}
	full := "opus* glm-5.2:cloud S44 · fable kimi-k3:cloud · sonnet glm-5.3-flash:cloud · haiku qwen3.8 Q34"
	plain := "opus* glm-5.2:cloud · fable kimi-k3:cloud · sonnet glm-5.3-flash:cloud · haiku qwen3.8"
	for _, c := range []struct {
		width int
		want  string
	}{
		{0, full},
		{120, full},
		{lipgloss.Width(full), full},
		{lipgloss.Width(full) - 1, plain},
		{86, plain},
		{85, "opus* glm-5.2:cloud S44 · fable kimi-k3:cloud · sonnet glm-5.3-flash:cloud · +1 more"},
		{80, "opus* glm-5.2:cloud · fable kimi-k3:cloud · sonnet glm-5.3-flash:cloud · +1 more"},
	} {
		if got := slotLine(slotLineRow(), shorts, c.width, ""); got != c.want {
			t.Errorf("width %d: %q, want %q", c.width, got, c.want)
		}
	}
}

// TestPickerScreenShowsScores pins the picker on a real screen at 80x24 and
// 160x40, through Update and View: the TIER heading is drawn, the highlighted
// scored row's mode line names its label and summary after the price when
// there is room, and a profile row's slot line carries its slots' scores.
func TestPickerScreenShowsScores(t *testing.T) {
	scoreFixture(t)
	for _, c := range []struct {
		width, height     int
		modelLine, slotLn string
	}{
		{80, 24, "cost 0.4/0.04/1.6   standard · score 44 (3 sources) · high confidence", "sonnet* a S44 · haiku qwen3.8 Q31"},
		{160, 40, "cost 0.4/0.04/1.6   standard · score 44 (3 sources) · high confidence", "sonnet* a S44 · haiku qwen3.8 Q31"},
	} {
		stubRunning(t, "omlx/qwen3.8")
		m := slotPicker(t, slotTestConfig(), slotRowChecks(), c.width, c.height)
		m.models.Select(indexOfID(m, "openrouter/a"))
		m = resized(t, m, c.width, c.height)
		view := m.View()
		assertFits(t, "scores", view, c.width, c.height)
		if !strings.Contains(view, "TIER") || !strings.Contains(view, "S44") {
			t.Errorf("%dx%d: no TIER column with S44:\n%s", c.width, c.height, view)
		}
		if got := footerLine(t, view); got != c.modelLine {
			t.Errorf("%dx%d: mode line = %q, want %q", c.width, c.height, got, c.modelLine)
		}
		m.models.Select(indexOfID(m, "profile/mixed"))
		m = resized(t, m, c.width, c.height)
		if got := footerLine(t, m.View()); got != c.slotLn {
			t.Errorf("%dx%d: slot line = %q, want %q", c.width, c.height, got, c.slotLn)
		}
	}
}

// problemPicker is the model picker for claude over the slot fixture's
// catalog (catalogFor, so testScores' scores) whose scores status carries
// problem, in a terminal of width x height, with openrouter/a highlighted.
func problemPicker(t *testing.T, problem string, width, height int) model {
	t.Helper()
	tempStateDir(t)
	stubUsageStore(t)
	cfg := slotTestConfig()
	cat := catalogFor(t, cfg)
	cat.Scores = modelapi.ScoresInfo{Scorer: "modeltiers", Problem: problem}
	m := model{cfg: cfg, agent: "claude", selectedPath: t.TempDir(), width: width, height: height,
		client: &fakeModels{cat: cat}, theme: themes.Default}
	next, cmd := m.enterModelPhaseForAgent()
	m = resized(t, settle(t, next, cmd), width, height)
	m.models.Select(indexOfID(m, "openrouter/a"))
	return resized(t, m, width, height)
}

// TestModeLineSaysWhyThereAreNoScores pins the scores problem on the mode
// line: a session that reaches the scores only through the model server
// learns there why there are none ("scores: no scores file"); with the scores
// fine no mode line says "scores:"; and a problem that keeps the scores (a
// file written against another identity catalog) follows the row's ladder
// where it fits and is dropped whole where it does not, never the ladder.
func TestModeLineSaysWhyThereAreNoScores(t *testing.T) {
	t.Run("no scores", func(t *testing.T) {
		m := problemPicker(t, "no scores file", 80, 24)
		view := m.View()
		assertFits(t, "no scores", view, 80, 24)
		if got := footerLine(t, view); !strings.Contains(got, "scores: no scores file") {
			t.Errorf("mode line = %q, want it to say scores: no scores file", got)
		}
	})
	t.Run("scores fine", func(t *testing.T) {
		scoreFixture(t)
		m := problemPicker(t, "", 80, 24)
		for _, item := range m.models.Items() {
			it := item.(*modelItem)
			if it.profile != nil {
				continue
			}
			if got := remoteModeLine(it, 200); strings.Contains(got, "scores:") {
				t.Errorf("%s: mode line = %q, want no scores note", it.model.ID, got)
			}
		}
	})
	t.Run("a mismatch that keeps the scores", func(t *testing.T) {
		scoreFixture(t)
		const problem = `scores file was written against identity catalog "2026-11-29.1", this one is "2026-11-29.3"`
		const ladder = "cost 0.4/0.04/1.6   standard · score 44 (3 sources) · high confidence"
		wide := problemPicker(t, problem, 200+2*pickerPadX, 40)
		if got, want := footerLine(t, wide.View()), ladder+"   scores: "+problem; got != want {
			t.Errorf("200 columns: mode line = %q, want %q", got, want)
		}
		narrow := problemPicker(t, problem, 80, 24)
		view := narrow.View()
		assertFits(t, "mismatch", view, 80, 24)
		if got := footerLine(t, view); got != ladder {
			t.Errorf("80 columns: mode line = %q, want the ladder alone %q", got, ladder)
		}
	})
}
