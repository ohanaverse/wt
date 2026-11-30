package tui

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/catalog"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/usage"
)

func f64(v float64) *float64 { return &v }

func rowsTestCfg() *config.Config {
	cfg := &config.Config{
		Providers: []config.Provider{
			{ID: "openrouter", Location: config.LocationCloud},
			{ID: "omlx", Location: config.LocationLocal},
			{ID: "ollama", Location: config.LocationLocal},
			{ID: "mtplx", Location: config.LocationLocal},
		},
		Agents: []config.Agent{{Name: "claude"}},
	}
	return cfg
}

func rowIDs(rows []tableRow) []string {
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.Model.ID
	}
	return ids
}

// TestBuildRowsCountsAreAgentScoped verifies the 1d/7d/30d counts come from
// CountsForAgent when an agent is chosen (only that pair's launches) and from
// the model-level Counts when there is no agent (wt smoke).
func TestBuildRowsCountsAreAgentScoped(t *testing.T) {
	cfg := rowsTestCfg()
	store := usage.NewStoreAt(t.TempDir())
	_ = store.RecordFor("claude", "openrouter/cheap")
	_ = store.RecordFor("codex", "openrouter/cheap")
	models := []config.Model{{ID: "openrouter/cheap", ProviderID: "openrouter"}}

	byAgent := buildRows(tableInput{agent: "claude", rows: rowsOf(cfg, models), usage: store})
	if byAgent[0].counts.ThirtyDay != 1 {
		t.Errorf("claude pair 30d = %d, want 1", byAgent[0].counts.ThirtyDay)
	}
	noAgent := buildRows(tableInput{rows: rowsOf(cfg, models), usage: store})
	if noAgent[0].counts.ThirtyDay != 2 {
		t.Errorf("model-level 30d = %d, want 2", noAgent[0].counts.ThirtyDay)
	}
}

// scoreSort is the sort tests' score: -1 is a row the scorer gave no sort;
// any other value is the wire's score_sort.
func scoreSort(score float64) *float64 {
	if score < 0 {
		return nil
	}
	return f64(score)
}

// withScore is r carrying sort as its wire row's score, as the model server
// sends it: a rated display (S and the rounded sort) and score_sort, or
// neither for a nil sort. A row with no wire row gets one whose state is the
// row's own (catalog.Row.Ready reads the wire state whenever there is one).
func withScore(r tableRow, sort *float64) tableRow {
	if r.Wire == nil {
		state := modelapi.StateStopped
		switch {
		case r.Running && r.Loading:
			state = modelapi.StateLoading
		case r.Running || r.Location != config.LocationLocal:
			state = modelapi.StateRunning
		}
		r.Wire = &modelapi.Row{ID: r.Model.ID, State: state}
	}
	if sort != nil {
		r.Wire.ScoreDisplay, r.Wire.ScoreSort, r.Wire.ScoreRated = fmt.Sprintf("S%.0f", *sort), sort, true
	}
	return r
}

// scoreRow is a cloud row of the given id and family whose wire row carries
// sort as its score (nil: none).
func scoreRow(id, family string, sort *float64) tableRow {
	return withScore(tableRow{Row: catalog.Row{Location: config.LocationCloud, Model: config.Model{ID: id, Family: family}}}, sort)
}

// sortCloud is a cloud row with the given id and score (-1: none).
func sortCloud(id string, score float64) tableRow {
	return scoreRow(id, "", scoreSort(score))
}

// fam tags a row with a model family, for the family-order tests.
func fam(r tableRow, f string) tableRow { r.Model.Family = f; return r }

// sortLocal is a local row, running and/or loading, with the given score.
func sortLocal(id string, running, loading bool, score float64) tableRow {
	return withScore(tableRow{Row: catalog.Row{Location: config.LocationLocal, Running: running, Loading: loading, Model: config.Model{ID: id}}}, scoreSort(score))
}

// sortNative is a native (agent-own) cloud row with the given score.
func sortNative(id string, score float64) tableRow {
	return withScore(tableRow{Row: catalog.Row{Location: config.LocationCloud, Model: config.Model{ID: id, Native: true}}}, scoreSort(score))
}

// sortProfile is a slot-profile row with the given index and name.
func sortProfile(index int, name string) tableRow {
	c := slotCheckFor(index, name, "opus", map[string]string{"opus": "openrouter/a"})
	return tableRow{Row: catalog.Row{Model: config.Model{ID: c.Profile.ID()}, Status: catalog.StatusOK,
		Profile: &catalog.ProfileRow{Check: c, Verdict: catalog.ActionLaunch}}}
}

// sortAlias is an alias row as the server's catalog gives it: wire Kind
// alias, family "alias", at loc, with the given score.
func sortAlias(id string, loc config.Location, running bool, score float64) tableRow {
	// catalog.Row.Ready reads the wire state whenever there is a wire row, so a
	// running alias must say so there, as the server's aliasAction does.
	state := modelapi.StateStopped
	if running {
		state = modelapi.StateRunning
	}
	return withScore(tableRow{
		Row: catalog.Row{
			Location: loc, Running: running,
			Model: config.Model{ID: id, Family: config.AliasProvider},
			Wire:  &modelapi.Row{ID: id, Kind: modelapi.KindAlias, State: state},
		},
	}, scoreSort(score))
}

func assertOrder(t *testing.T, rows []tableRow, want string) {
	t.Helper()
	if got := strings.Join(rowIDs(rows), ","); got != want {
		t.Errorf("order = %s\nwant    %s", got, want)
	}
}

// TestSortRowsBands pins the five bands in one table: native, then slot
// profiles, then aliases, then running local models, then everything else.
// Every band's rows are given a score that would put them in another place if
// the score ordered across bands, so only the band decides who is above whom.
func TestSortRowsBands(t *testing.T) {
	rows := []tableRow{
		sortCloud("cloud-top", 99),
		sortLocal("local-idle", false, false, 98),
		sortLocal("local-run", true, false, 1),
		sortAlias("alias/a", config.LocationCloud, false, 1),
		sortProfile(0, "p"),
		sortNative("native", 0),
	}
	sortRows(rows)
	assertOrder(t, rows, "native,profile/p,alias/a,local-run,cloud-top,local-idle")
}

// TestSortRowsAliasesByScoreThenID pins the order inside the alias band: the
// wire's score_sort, highest first, ties by id, and an alias with
// no score after every scored one. All of them share the family "alias", so
// this also pins that an unscored alias does not borrow the best alias score
// the way an unscored model borrows its family's.
func TestSortRowsAliasesByScoreThenID(t *testing.T) {
	rows := []tableRow{
		sortAlias("alias/low", config.LocationCloud, false, 20),
		sortAlias("alias/none-b", config.LocationCloud, false, -1),
		sortAlias("alias/tie-b", config.LocationCloud, false, 45),
		sortAlias("alias/top", config.LocationCloud, false, 70),
		sortAlias("alias/none-a", config.LocationCloud, false, -1),
		sortAlias("alias/tie-a", config.LocationCloud, false, 45),
	}
	sortRows(rows)
	assertOrder(t, rows, "alias/top,alias/tie-a,alias/tie-b,alias/low,alias/none-a,alias/none-b")
}

// TestSortRowsUnscoredAliasesSortByID pins the no-scores case: every alias is
// unscored, so the band is alphabetical by id.
func TestSortRowsUnscoredAliasesSortByID(t *testing.T) {
	rows := []tableRow{
		sortAlias("alias/b", config.LocationCloud, false, -1),
		sortAlias("alias/a", config.LocationCloud, false, -1),
	}
	sortRows(rows)
	assertOrder(t, rows, "alias/a,alias/b")
}

// TestSortRowsAliasBandIgnoresStateAndOtherScores pins that an alias's place
// is the band and its own score alone: a running local alias is in the alias
// band (below a profile, above a running local model scored far higher), and
// a blocked alias keeps its place by score.
func TestSortRowsAliasBandIgnoresStateAndOtherScores(t *testing.T) {
	blocked := sortAlias("alias/blocked", config.LocationCloud, false, 50)
	blocked.Wire.State, blocked.Wire.Action = modelapi.StateBlocked, modelapi.ActionBlock
	rows := []tableRow{
		sortCloud("c", 98),
		sortLocal("m/run", true, false, 99),
		sortAlias("alias/run", config.LocationLocal, true, 10),
		blocked,
		sortProfile(0, "p"),
	}
	sortRows(rows)
	assertOrder(t, rows, "profile/p,alias/blocked,alias/run,m/run,c")
}

// TestSortRowsNativeAlphabetical pins that native rows sort by id, whatever
// their score or order of arrival, and stay ahead of every other row.
func TestSortRowsNativeAlphabetical(t *testing.T) {
	rows := []tableRow{
		sortCloud("a-cloud", 90),
		sortNative("claude/zeta", 80),
		sortNative("claude/alpha", -1),
		sortNative("claude/mid", 10),
	}
	sortRows(rows)
	assertOrder(t, rows, "claude/alpha,claude/mid,claude/zeta,a-cloud")
}

// TestSortRowsProfilesAlphabeticalNotFileOrder pins that profile rows sort by
// their id (profile/<name>) and not by their position in slot-profiles.toml:
// the file order here (zeta, alpha, mid) is the reverse of the alphabet.
func TestSortRowsProfilesAlphabeticalNotFileOrder(t *testing.T) {
	rows := []tableRow{sortProfile(0, "zeta"), sortProfile(1, "alpha"), sortProfile(2, "mid"), sortCloud("m", 50)}
	sortRows(rows)
	assertOrder(t, rows, "profile/alpha,profile/mid,profile/zeta,m")
}

// TestSortRowsRunningLocalFollowsProfiles pins the user's rule: a local model
// that is running sits right after the slot profiles and above the rest, even
// above cloud and idle local models with a higher score. Several running
// local models order among themselves by score.
func TestSortRowsRunningLocalFollowsProfiles(t *testing.T) {
	rows := []tableRow{
		sortCloud("cloud-best", 90),
		sortLocal("local-idle", false, false, 80),
		sortLocal("run-low", true, false, 10),
		sortProfile(0, "p"),
		sortLocal("run-high", true, false, 40),
		sortLocal("run-unscored", true, false, -1),
	}
	sortRows(rows)
	assertOrder(t, rows, "profile/p,run-high,run-low,run-unscored,cloud-best,local-idle")
}

// TestSortRowsByScoreThenID pins the order inside a band: score_sort
// descending, compared as the raw number; equal sorts tie and fall to id; a
// row with no sort sorts after every scored row, a sort of 0 included, and
// alphabetically among the unscored.
func TestSortRowsByScoreThenID(t *testing.T) {
	rows := []tableRow{
		sortCloud("unscored-b", -1),
		sortCloud("zero", 0),
		sortCloud("tie-z", 45.2),
		sortCloud("low", 3),
		sortCloud("tie-a", 45.2),
		sortCloud("unscored-a", -1),
		sortCloud("top", 70),
		sortCloud("near-zero", 0.4), // above zero: the raw sort, not the rounded display
	}
	sortRows(rows)
	assertOrder(t, rows, "top,tie-a,tie-z,low,near-zero,zero,unscored-a,unscored-b")
}

// TestSortRowsSplitsTheOldRoundedTies pins that rows are ordered by the raw
// score_sort, not by the rounded number a display shows: 44.3 and 43.6 both
// show 44, and the higher sort is first even though the id tie-break would
// put the other first (the order the rounded tiers score gave).
func TestSortRowsSplitsTheOldRoundedTies(t *testing.T) {
	rows := []tableRow{sortCloud("a", 43.6), sortCloud("z", 44.3)}
	sortRows(rows)
	assertOrder(t, rows, "z,a")
}

// TestSortRowsFamilyBorrowUsesTheRawBest pins the family fallback on raw
// sorts: an unscored row borrows its family's highest score_sort (44.3, not
// a rounded 44) and so sorts right after the row it borrowed from and above
// the family's lower-scored row.
func TestSortRowsFamilyBorrowUsesTheRawBest(t *testing.T) {
	rows := []tableRow{
		scoreRow("fam/y", "fam", f64(30.1)),
		scoreRow("fam/z", "fam", nil),
		scoreRow("fam/x", "fam", f64(44.3)),
	}
	sortRows(rows)
	assertOrder(t, rows, "fam/x,fam/z,fam/y")
}

// TestSortRowsZeroScoreBeatsUnscored pins that a score_sort of 0 is a score:
// the pointer, not the value, says whether a row has one, so a 0 row ranks
// above a row with no sort and no family to borrow from.
func TestSortRowsZeroScoreBeatsUnscored(t *testing.T) {
	rows := []tableRow{scoreRow("a-none", "", nil), scoreRow("z-zero", "", f64(0))}
	sortRows(rows)
	assertOrder(t, rows, "z-zero,a-none")
}

// TestSortRowsUnratedButScoredStillSorts pins that an unrated entry the
// scorer still scored (display "9", no tier) orders by its score_sort like any
// other: below a higher-scored rated row, above a row with no score.
func TestSortRowsUnratedButScoredStillSorts(t *testing.T) {
	unrated := scoreRow("b-unrated", "", nil)
	unrated.Wire.ScoreDisplay, unrated.Wire.ScoreSort = "9", f64(9.3)
	rows := []tableRow{scoreRow("a-none", "", nil), unrated, scoreRow("c-quick", "", f64(31.2))}
	sortRows(rows)
	assertOrder(t, rows, "c-quick,b-unrated,a-none")
}

// TestSortRowsTiedScoresGroupByFamily pins that rows tied on score sit with
// their family, not split by the provider prefix of their id (the S34 qwen3.8
// rows were interleaved with a mistral row), that a row with no family follows
// the named ones, and that a higher score still outranks a family's grouping.
func TestSortRowsTiedScoresGroupByFamily(t *testing.T) {
	rows := []tableRow{
		fam(sortCloud("omlx/qwen", 34), "qwen3.8"),
		fam(sortCloud("ollama/mistral", 34), "mistral-large-4"),
		fam(sortCloud("mtplx/qwen", 34), "qwen3.8"),
		sortCloud("a-nofamily", 34),
		fam(sortCloud("ollama/qwen", 34), "qwen3.8"),
		fam(sortCloud("zz/qwen-top", 50), "qwen3.8"),
	}
	sortRows(rows)
	assertOrder(t, rows, "zz/qwen-top,ollama/mistral,mtplx/qwen,ollama/qwen,omlx/qwen,a-nofamily")
}

// TestSortRowsUnscoredFollowsItsFamily pins the family fallback: a row with no
// score takes its family's best score for its place only (its TIER cell stays
// "-"), lands right after the scored sibling it borrowed from and stays above
// the family's lower-scored rows, and a family with no scored row, or a row
// with no family, still sorts after every placed row.
func TestSortRowsUnscoredFollowsItsFamily(t *testing.T) {
	rows := []tableRow{
		fam(sortCloud("openrouter/mm", -1), "mm"),
		sortCloud("other", 40),
		fam(sortCloud("ollama/mm", 60), "mm"),
		fam(sortCloud("omlx/mm", 50), "mm"),
		fam(sortCloud("a/lonely", -1), "lonely"),
		sortCloud("a-nofamily", -1),
	}
	sortRows(rows)
	assertOrder(t, rows, "ollama/mm,openrouter/mm,omlx/mm,other,a/lonely,a-nofamily")
	for _, r := range rows {
		if r.Model.ID == "openrouter/mm" && scoreOf(r).scored() {
			t.Errorf("borrowing a family score for position must not rate the row")
		}
	}
}

// TestSortRowsSortLessDisplayBorrowsItsFamily pins Ruling P2 in the picker: a
// row the scorer scored but gave no sort (a display, no score_sort) is
// treated as unscored for ordering — it borrows its family's best score for
// its place, landing right after the family's top scored row and above its
// lower-scored one, beside an unscored sibling that borrows the same way —
// while its TIER cell still shows the scorer's display.
func TestSortRowsSortLessDisplayBorrowsItsFamily(t *testing.T) {
	noSort := scoreRow("openrouter/mm", "mm", nil)
	noSort.Wire.ScoreDisplay, noSort.Wire.ScoreRated = "S44", true
	rows := []tableRow{
		fam(sortCloud("ollama/mm", 60), "mm"),
		noSort,
		fam(scoreRow("a/mm-plain", "mm", nil), "mm"),
		fam(sortCloud("omlx/mm", 50), "mm"),
		sortCloud("other", 40),
	}
	sortRows(rows)
	assertOrder(t, rows, "ollama/mm,a/mm-plain,openrouter/mm,omlx/mm,other")
	if v := scoreOf(noSort); !v.scored() || v.hasSort {
		t.Errorf("view = %+v, want the display shown and no sort of its own", v)
	}
}

// TestSortRowsIgnoresCostAndUsage pins that price and 7-day usage no longer
// order anything: a dear heavily used model with the higher score is above a
// free unused one.
func TestSortRowsIgnoresCostAndUsage(t *testing.T) {
	dear := sortCloud("dear", 60)
	dear.Model.Cost = config.ModelCost{InputPricePerMillion: f64(30), OutputPricePerMillion: f64(150)}
	dear.counts = usage.UsageCounts{SevenDay: 500}
	free := sortCloud("free", 20)
	free.Model.Cost = config.ModelCost{SubscriptionPrice: f64(0)}
	rows := []tableRow{free, dear}
	sortRows(rows)
	assertOrder(t, rows, "dear,free")
}

// TestSortRowsLoadingLocalIsNotInTheRunningBand pins #259 under the new
// bands: a local model omlx is still loading (Running and Loading) cannot
// answer, so it sorts with the rest by score and not after the profiles. It
// must never be a default pick ahead of a model that can answer.
func TestSortRowsLoadingLocalIsNotInTheRunningBand(t *testing.T) {
	rows := []tableRow{
		sortCloud("cloud", 30),
		sortLocal("m-loading", true, true, 95),
		sortLocal("run", true, false, 5),
	}
	sortRows(rows)
	assertOrder(t, rows, "run,m-loading,cloud")
}

// TestSortRowsStable pins that the order depends only on the rows, not on the
// order they arrive in: two differently shuffled copies sort identically.
func TestSortRowsStable(t *testing.T) {
	mk := func() []tableRow {
		return []tableRow{sortCloud("b", 5), sortCloud("a", 5), sortLocal("r", true, false, 1), sortProfile(0, "p"), sortNative("n", 1)}
	}
	x, y := mk(), mk()
	rand.New(rand.NewSource(1)).Shuffle(len(x), func(i, j int) { x[i], x[j] = x[j], x[i] })
	rand.New(rand.NewSource(2)).Shuffle(len(y), func(i, j int) { y[i], y[j] = y[j], y[i] })
	sortRows(x)
	sortRows(y)
	assertOrder(t, x, strings.Join(rowIDs(y), ","))
}

// timedRows are two cloud rows for the price tests, as the model server
// states them at the weekend: "timed" is priced by time of day and its cheap
// weekend price (1.98 out) is in force; "steady" costs 3 out all week.
func timedRows() []modelapi.Row {
	timed := modelapi.Row{ID: "openrouter/timed", ProviderID: "openrouter", ModelName: "timed", Location: "cloud",
		State: modelapi.StateRunning, Action: modelapi.ActionLaunch,
		Price: &modelapi.Price{Input: f64(0.66), Cache: f64(0.022), Output: f64(1.98), TimePriced: true}}
	steady := modelapi.Row{ID: "openrouter/steady", ProviderID: "openrouter", ModelName: "steady", Location: "cloud",
		State: modelapi.StateRunning, Action: modelapi.ActionLaunch,
		Price: &modelapi.Price{Input: f64(1), Output: f64(3)}}
	return []modelapi.Row{timed, steady}
}

var (
	pickerMonday   = time.Date(2026, 10, 12, 12, 0, 0, 0, time.UTC)
	pickerSaturday = time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC)
)

// TestPriceInForceForTimedModels pins that a model priced by time of day
// shows the price the model server stated in its row (the server resolved
// the price in force at its clock; the picker resolves none): the COST cell
// ends in "~" and the row reads as time-priced, while a one-price row has no
// mark. A row with no clock (one built by hand) is priced flat from its
// model, which catalog.ToModel gave the wire price, and so carries no mark.
// Sorting does not read the price, so it must not reorder these rows.
func TestPriceInForceForTimedModels(t *testing.T) {
	rows := buildRows(tableInput{rows: timedRows(), now: pickerSaturday})
	timed, steady := rows[0], rows[1]
	if p := timed.price(); p.Output == nil || *p.Output != 1.98 || p.Input == nil || *p.Input != 0.66 {
		t.Errorf("timed: price = %+v, want the stated 0.66 in, 1.98 out", p)
	}
	if !timed.timePriced() {
		t.Error("timed: timePriced() = false, want true (the server said the price varies)")
	}
	if got := costCell(timed); !strings.HasSuffix(got, "~") {
		t.Errorf("timed: COST cell = %q, want it to end in ~", got)
	}
	if got := steady.price(); got.Output == nil || *got.Output != 3 || steady.timePriced() {
		t.Errorf("steady: price = %+v, timePriced %v; want 3 out, unmarked", got, steady.timePriced())
	}
	if got := costCell(steady); strings.HasSuffix(strings.TrimSpace(got), "~") {
		t.Errorf("steady: COST cell = %q, want no mark", got)
	}
	sortRows(rows)
	assertOrder(t, rows, "openrouter/steady,openrouter/timed") // unscored, so by id

	noClock := tableRow{Row: catalog.FromWire(timedRows()[0])}
	if p := noClock.price(); p.Output == nil || *p.Output != 1.98 || noClock.timePriced() {
		t.Errorf("no clock: price = %+v, timePriced %v; want the model's flat 1.98 out, unmarked", p, noClock.timePriced())
	}
}

// TestBuildRowsReadsThePickersClock pins where the instant comes from: the
// table is given one (tableInput.now), and one left out is the picker's own
// clock, read once for the whole table. Every row carries that one instant,
// so the rows of one table never disagree about when they were priced.
func TestBuildRowsReadsThePickersClock(t *testing.T) {
	cfg := rowsTestCfg()
	models := []config.Model{{ID: "openrouter/a", ProviderID: "openrouter"}, {ID: "openrouter/b", ProviderID: "openrouter"}}
	rows := buildRows(tableInput{rows: rowsOf(cfg, models), now: pickerSaturday})
	if len(rows) != 2 || !rows[0].at.Equal(pickerSaturday) || !rows[1].at.Equal(pickerSaturday) {
		t.Fatalf("rows built with a clock: %d rows, at %v", len(rows), rows)
	}
	calls := 0
	old := pickerNow
	pickerNow = func() time.Time { calls++; return pickerMonday }
	t.Cleanup(func() { pickerNow = old })
	rows = buildRows(tableInput{rows: rowsOf(cfg, models)})
	if calls != 1 || !rows[0].at.Equal(pickerMonday) || !rows[1].at.Equal(pickerMonday) {
		t.Errorf("rows built without a clock: the picker's clock was read %d time(s), rows at %v and %v; want one reading for both", calls, rows[0].at, rows[1].at)
	}
}

// TestBuildRowsSortByWireScore pins that the standalone picker's rows sort by
// the score the model server sent in each row (score_sort), as the
// launcher's do: the scored rows first by the raw number (openrouter/a at
// 44.3), an unrated row that has a score (openrouter/b at 9.3) after it, and
// the rows the scorer did not score last, by id. Before the pickers took wire
// rows they had no score to sort by.
func TestBuildRowsSortByWireScore(t *testing.T) {
	scoreFixture(t)
	models := []config.Model{
		{ID: "openrouter/zzz", ProviderID: "openrouter", ModelName: "zzz"},
		{ID: "openrouter/b", ProviderID: "openrouter", ModelName: "b"},
		{ID: "openrouter/a", ProviderID: "openrouter", ModelName: "a"},
		{ID: "ollama/q", ProviderID: "ollama", ModelName: "q"},
	}
	rows := buildRows(tableInput{rows: rowsOf(nil, models)})
	sortRows(rows)
	assertOrder(t, rows, "openrouter/a,openrouter/b,ollama/q,openrouter/zzz")
}
