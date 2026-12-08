package modeleditor

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modeladmin"
	"github.com/ohanaverse/local-ai-setup/wt/internal/scores"
	"github.com/ohanaverse/local-ai-setup/wt/internal/windows"
)

// reviewNow is the review machine's clock; openrouter/big was priced five
// days before it.
var reviewNow = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// aliasReviewRegistry is aliasTabRegistry plus prices and a subscription
// model, for the targets screen's display tests: openrouter/big priced flat
// 0.60/2.20 five days before reviewNow, openrouter/small flat 0.10/0.40 and a
// time_prices row, a claude-subscription model with a subscription price,
// openrouter/spare in no alias, alias/review (big:1, small:2, unknown:3, its
// own window 262144, so small's 131072 is below it) and alias/sub (the
// subscription model).
var aliasReviewRegistry = func() string {
	reg := aliasTabRegistry
	replace := func(old, new string) {
		next := strings.Replace(reg, old, new, 1)
		if next == reg {
			panic("aliasReviewRegistry: fixture text not found: " + old)
		}
		reg = next
	}
	replace("model_name = \"org/big\"\ntags = []\ncontext_window = 262144\n",
		"model_name = \"org/big\"\ntags = []\ncontext_window = 262144\npricing_updated_at = \"2026-11-26T09:00:00Z\"\n\n[models.cost]\ninput_price_per_million = 0.6\noutput_price_per_million = 2.2\n")
	replace("model_name = \"org/small\"\ntags = []\ncontext_window = 131072\n",
		"model_name = \"org/small\"\ntags = []\ncontext_window = 131072\n\n[models.cost]\ninput_price_per_million = 0.1\noutput_price_per_million = 0.4\n\n[[models.cost.time_prices]]\ntimezone = \"UTC\"\noutput_price_per_million = 0.2\nwindows = [{ days = [\"sat\", \"sun\"], start = \"00:00\", end = \"24:00\" }]\n")
	return reg + `
[[providers]]
id = "claude-subscription"
name = "Claude subscription"
location = "cloud"
protocols = ["anthropic"]

[providers.auth]
type = "client-login"

[[models]]
id = "claude-opus-5-5"
family = "claude"
provider_id = "claude-subscription"
model_name = "claude-opus-5-5"
tags = []
context_window = 1000000

[models.cost]
subscription_price = 20
subscription_period = "month"

[[models]]
id = "openrouter/spare"
family = "f"
provider_id = "openrouter"
model_name = "org/spare"
tags = []

[[aliases]]
id = "alias/review"
targets = [
    { model = "openrouter/big", order = 1 },
    { model = "openrouter/small", order = 2 },
    { model = "openrouter/unknown", order = 3 },
]
context_window = 262144

[[aliases]]
id = "alias/sub"
targets = [
    { model = "claude-opus-5-5", order = 1 },
]
`
}()

// reviewJoiner scores openrouter/big only, S44/standard/high, as a loaded
// scoring file would, without reading one.
func reviewJoiner(providerID, modelName string) scores.Joined {
	if modelName == "org/big" {
		return scores.Joined{Matched: true, Scored: true, Entry: scores.Entry{Display: "S44", Label: "standard", Confidence: "high"}}
	}
	return scores.Joined{}
}

func reviewMachine() *aliasMachine {
	am := defaultAliasMachine()
	am.joiner, am.now = reviewJoiner, reviewNow
	return am
}

// openTargets selects id on the list and opens its targets screen with t.
func openTargets(t *testing.T, m *model, id string) *model {
	t.Helper()
	m = selectAlias(t, m, id)
	m = press(t, m, "t")
	if m.aliases.phase != aliasesTargets || m.aliases.targetsID != id {
		t.Fatalf("t on %s should open its targets screen: phase = %d, targetsID = %q\n%s", id, m.aliases.phase, m.aliases.targetsID, m.View())
	}
	return m
}

// targetCells cuts every table row of view at the header words' offsets:
// model id (trimmed, as drawn) -> header word -> the cell, trimmed. The
// header is the line that holds ORD, MODEL and TIER.
func targetCells(t *testing.T, view string) map[string]map[string]string {
	t.Helper()
	lines := strings.Split(ansi.Strip(view), "\n")
	head := -1
	for i, l := range lines {
		if strings.HasPrefix(l, "ORD") && strings.Contains(l, "MODEL") && strings.Contains(l, "TIER") {
			head = i
			break
		}
	}
	if head < 0 {
		t.Fatalf("no table header in the view:\n%s", view)
	}
	header := []rune(lines[head])
	type col struct {
		word  string
		start int
	}
	var cols []col
	for _, w := range strings.Fields(string(header)) {
		cols = append(cols, col{w, strings.Index(string(header), w)})
	}
	// Byte offsets into an ASCII header are rune offsets.
	out := map[string]map[string]string{}
	for _, l := range lines[head+1:] {
		row := []rune(l)
		if len(row) == 0 || row[0] < '0' || row[0] > '9' {
			continue
		}
		cells := map[string]string{}
		for i, c := range cols {
			end := len(row)
			if i+1 < len(cols) {
				end = min(cols[i+1].start, len(row))
			}
			if c.start < len(row) {
				cells[c.word] = strings.TrimSpace(string(row[c.start:end]))
			}
		}
		out[cells["MODEL"]] = cells
	}
	return out
}

// TestTargetsScreenShowsTheReviewColumns pins the targets screen's table at
// 120x24, read cell by cell under its header: the tier from the scores, the
// flat prices (a * for a time-priced model), how long ago the prices were
// stamped, the window abbreviated as every admin table draws it (WindowCell:
// 262k, * for a default, ! below the alias), "-" for whatever a row does not
// have, and a subscription model's price in place of the per-million pair.
// These are what an operator weighs when ordering or replacing a target.
func TestTargetsScreenShowsTheReviewColumns(t *testing.T) {
	tm := newTabMachine(t, aliasReviewRegistry)
	m := aliasEditor(t, tm, reviewMachine(), 120, 24)
	if m.aliases.loadErr != "" {
		t.Fatalf("fixture: %s", m.aliases.loadErr)
	}
	m = openTargets(t, m, "alias/review")
	view := ansi.Strip(m.View())
	headers := 0
	for _, line := range strings.Split(view, "\n") {
		if strings.HasPrefix(line, "ORD") {
			headers++
			if got := strings.Join(strings.Fields(line), " "); got != "ORD MODEL TIER CONF IN/OUT PRICED WINDOW" {
				t.Errorf("header words = %q", got)
			}
		}
	}
	if headers != 1 {
		t.Fatalf("want one header line, got %d:\n%s", headers, view)
	}
	cells := targetCells(t, view)
	want := map[string]map[string]string{
		"openrouter/big":     {"ORD": "1", "TIER": "S44", "CONF": "high", "IN/OUT": "0.60/2.20", "PRICED": "5d", "WINDOW": "262k"},
		"openrouter/small":   {"ORD": "2", "TIER": "-", "CONF": "-", "IN/OUT": "0.10/0.40*", "PRICED": "-", "WINDOW": "131k!"},
		"openrouter/unknown": {"ORD": "3", "TIER": "-", "CONF": "-", "IN/OUT": "-/-", "PRICED": "-", "WINDOW": "262k*"},
	}
	for id, cols := range want {
		row, ok := cells[id]
		if !ok {
			t.Errorf("no row for %s:\n%s", id, view)
			continue
		}
		for col, w := range cols {
			if row[col] != w {
				t.Errorf("%s %s = %q, want %q", id, col, row[col], w)
			}
		}
	}
	// The subscription model's IN/OUT is its subscription price.
	m = press(t, m, "esc")
	m = openTargets(t, m, "alias/sub")
	view = ansi.Strip(m.View())
	if got := targetCells(t, view)["claude-opus-5-5"]["IN/OUT"]; got != "sub 20.00/mo" {
		t.Errorf("subscription IN/OUT = %q, want %q:\n%s", got, "sub 20.00/mo", view)
	}
	if v := flatView(m.View()); !strings.Contains(v, "subscription 20.00 per month") {
		t.Errorf("the detail should carry the subscription price and its period:\n%s", m.View())
	}
}

// TestTargetCells pins the two cell functions directly: no flat price reads
// "-/-", a time-priced model appends "*", a subscription price stands in for
// the pair, and a model with no pricing stamp reads "-" (else days, or hours
// under a day); the WINDOW cell is abbreviated (262k*, 1M, 131k!) like the
// other tabs' window columns, and "-" for a target with no model. A wrong cell
// would show a price, an age or a window nobody recorded.
func TestTargetCells(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	for name, c := range map[string]struct {
		r    modeladmin.TargetReview
		want string
	}{
		"no prices":        {modeladmin.TargetReview{}, "-/-"},
		"both":             {modeladmin.TargetReview{Input: f(0.6), Output: f(2.2)}, "0.60/2.20"},
		"input only":       {modeladmin.TargetReview{Input: f(1)}, "1.00/-"},
		"time priced":      {modeladmin.TargetReview{Input: f(0.1), Output: f(0.4), TimePriced: true}, "0.10/0.40*"},
		"subscription":     {modeladmin.TargetReview{Subscription: f(20), Input: f(1), Output: f(2)}, "sub 20.00"},
		"monthly":          {modeladmin.TargetReview{Subscription: f(20), SubscriptionPeriod: "month"}, "sub 20.00/mo"},
		"yearly":           {modeladmin.TargetReview{Subscription: f(200), SubscriptionPeriod: "year"}, "sub 200.00/yr"},
		"time priced only": {modeladmin.TargetReview{TimePriced: true}, "-/-*"},
	} {
		if got := priceCell(c.r); got != c.want {
			t.Errorf("priceCell %s = %q, want %q", name, got, c.want)
		}
	}
	now := reviewNow
	for name, c := range map[string]struct {
		r    modeladmin.TargetReview
		want string
	}{
		"no stamp":    {modeladmin.TargetReview{PricedAt: now.Add(-48 * time.Hour)}, "-"},
		"five days":   {modeladmin.TargetReview{PricedAt: now.Add(-5*24*time.Hour - time.Hour), HasPricedAt: true}, "5d"},
		"three hours": {modeladmin.TargetReview{PricedAt: now.Add(-3*time.Hour - time.Minute), HasPricedAt: true}, "3h"},
		"future":      {modeladmin.TargetReview{PricedAt: now.Add(time.Hour), HasPricedAt: true}, "0h"},
	} {
		if got := pricedCell(c.r, now); got != c.want {
			t.Errorf("pricedCell %s = %q, want %q", name, got, c.want)
		}
	}
	for name, c := range map[string]struct {
		r    modeladmin.TargetReview
		want string
	}{
		"monthly":   {modeladmin.TargetReview{Subscription: f(20), SubscriptionPeriod: "month"}, "subscription 20.00 per month"},
		"yearly":    {modeladmin.TargetReview{Subscription: f(200), SubscriptionPeriod: "year"}, "subscription 200.00 per year"},
		"no period": {modeladmin.TargetReview{Subscription: f(20)}, "subscription 20.00"},
	} {
		if got := strings.Join(priceDetail(c.r), " "); got != c.want {
			t.Errorf("priceDetail %s = %q, want %q", name, got, c.want)
		}
	}
	if got := targetWindowCell(modeladmin.TargetReview{Known: true, Window: windows.Window{Tokens: 262144, Source: windows.SourceDefault}}); got != "262k*" {
		t.Errorf("default window cell = %q", got)
	}
	if got := targetWindowCell(modeladmin.TargetReview{Known: true, Window: windows.Window{Tokens: 1048576, Source: windows.SourceSet}}); got != "1M" {
		t.Errorf("a million-token window cell = %q, want 1M", got)
	}
	if got := targetWindowCell(modeladmin.TargetReview{Known: true, Window: windows.Window{Tokens: 131072, Source: windows.SourceSet}, BelowAlias: true}); got != "131k!" {
		t.Errorf("below window cell = %q", got)
	}
	if got := targetWindowCell(modeladmin.TargetReview{}); got != "-" {
		t.Errorf("unknown model's window cell = %q", got)
	}
}

// TestTargetsScreenFlagsATargetBelowTheAliasWindow pins the "!" on a target
// whose window is smaller than the alias's, and the detail that says so in
// words when it is selected, where the sentence keeps the exact number (the
// cell is abbreviated): a session launched on the alias can be routed to a
// target that cannot hold its whole window.
func TestTargetsScreenFlagsATargetBelowTheAliasWindow(t *testing.T) {
	tm := newTabMachine(t, aliasReviewRegistry)
	m := aliasEditor(t, tm, reviewMachine(), 120, 24)
	m = openTargets(t, m, "alias/review")
	cells := targetCells(t, m.View())
	if got := cells["openrouter/small"]["WINDOW"]; got != "131k!" {
		t.Errorf("small's WINDOW = %q, want 131k!", got)
	}
	if got := cells["openrouter/big"]["WINDOW"]; strings.Contains(got, "!") {
		t.Errorf("big is not below the alias window: %q", got)
	}
	if v := flatView(m.View()); strings.Contains(v, "below the alias window") {
		t.Errorf("big is selected: no below-window detail:\n%s", m.View())
	}
	m = press(t, m, "down")
	v := flatView(m.View())
	if !strings.Contains(v, "below the alias window") || !strings.Contains(v, "window 131072") {
		t.Errorf("with small selected the detail should say it is below the alias window:\n%s", m.View())
	}
	if !strings.Contains(v, "alias/review · window 262144 (set)") {
		t.Errorf("the detail should name the alias and its window with its source:\n%s", m.View())
	}
}

// TestTargetsScreenOpensWithoutScores pins the screen with no scores: a nil
// joiner and a note say why, the screen still opens, every TIER cell is "-"
// and the note is one dim line with the "scores: " prefix added once. A
// missing scoring file must not stop the operator reviewing prices and
// windows.
func TestTargetsScreenOpensWithoutScores(t *testing.T) {
	tm := newTabMachine(t, aliasReviewRegistry)
	am := defaultAliasMachine()
	am.now, am.scoresNote = reviewNow, "file missing"
	m := aliasEditor(t, tm, am, 120, 24)
	m = openTargets(t, m, "alias/review")
	cells := targetCells(t, m.View())
	if len(cells) != 3 {
		t.Fatalf("want three rows, got %v:\n%s", cells, m.View())
	}
	for id, row := range cells {
		if row["TIER"] != "-" {
			t.Errorf("%s TIER = %q with no scores", id, row["TIER"])
		}
	}
	view := ansi.Strip(m.View())
	if n := strings.Count(view, "scores: file missing"); n != 1 || strings.Contains(view, "scores: scores:") {
		t.Errorf("want one line `scores: file missing` (got %d):\n%s", n, view)
	}
}

// TestTargetsScreenRefusesARedirectAndAMalformedAlias pins t on an alias whose
// targets cannot be reviewed there: a redirect names the alias to open
// instead, a malformed alias says why and how to repair it. Neither opens
// the screen.
func TestTargetsScreenRefusesARedirectAndAMalformedAlias(t *testing.T) {
	reg := aliasReviewRegistry + `
[[aliases]]
id = "alias/old"
redirect_to = "alias/review"

[[aliases]]
id = "alias/badtarget"
targets = [{ model = "openrouter/big", weight = 2 }]
`
	tm := newTabMachine(t, reg)
	m := aliasEditor(t, tm, reviewMachine(), 140, 24)
	m = selectAlias(t, m, "alias/old")
	m = press(t, m, "t")
	if m.aliases.phase != aliasesList || m.aliases.targetsID != "" {
		t.Errorf("t on a redirect must not open the screen: phase = %d", m.aliases.phase)
	}
	if v := flatView(m.View()); !strings.Contains(v, "alias/old is a redirect to alias/review: open that one") {
		t.Errorf("redirect refusal:\n%s", m.View())
	}
	m = selectAlias(t, m, "alias/badtarget")
	m = press(t, m, "t")
	if m.aliases.phase != aliasesList || m.aliases.targetsID != "" {
		t.Errorf("t on a malformed alias must not open the screen: phase = %d", m.aliases.phase)
	}
	v := flatView(m.View())
	if !strings.Contains(v, "alias/badtarget is malformed (") || !strings.Contains(v, "): open it with enter to repair it") {
		t.Errorf("malformed refusal:\n%s", m.View())
	}
}

// TestTargetsScreenKeysMoveEscAndQuit pins the screen's keys: up and down
// (and j/k) move the selected target, esc goes back to the list on the same
// alias, q quits, tab switches tab, and while a write is out only q and
// ctrl+c act (the quit is held until it reports). a, x and m have tests of
// their own (TestTarget*).
func TestTargetsScreenKeysMoveEscAndQuit(t *testing.T) {
	tm := newTabMachine(t, aliasReviewRegistry)
	m := aliasEditor(t, tm, reviewMachine(), 120, 24)
	m = openTargets(t, m, "alias/review")
	sel := func() string {
		r, _ := m.selectedTarget()
		return r.Model
	}
	if sel() != "openrouter/big" {
		t.Fatalf("the screen opens on the first target, got %q", sel())
	}
	if v := ansi.Strip(m.View()); !strings.Contains(v, "a add · x remove · m move · r refresh · esc back · q quit") {
		t.Errorf("hints:\n%s", v)
	}
	m = press(t, m, "down")
	if sel() != "openrouter/small" {
		t.Errorf("down: %q", sel())
	}
	m = press(t, m, "j")
	if sel() != "openrouter/unknown" {
		t.Errorf("j: %q", sel())
	}
	m = press(t, m, "k", "up")
	if sel() != "openrouter/big" {
		t.Errorf("k, up: %q", sel())
	}
	m = press(t, m, "esc")
	if m.aliases.phase != aliasesList || m.aliases.targetsID != "" {
		t.Errorf("esc should go back to the list: phase = %d", m.aliases.phase)
	}
	if v, ok := m.selectedAlias(); !ok || v.ID != "alias/review" {
		t.Errorf("the list cursor should stay on alias/review, got %q", v.ID)
	}
	m = press(t, m, "t")
	next, cmd := m.Update(keyMsg("q"))
	m = next.(*model)
	if !isQuit(cmd) {
		t.Error("q should quit from the targets screen")
	}
	// tab switches tab; the screen is still there on the way back.
	m = aliasEditor(t, tm, reviewMachine(), 120, 24)
	m = openTargets(t, m, "alias/review")
	next, _ = m.Update(keyMsg("tab"))
	m = next.(*model)
	if m.tab != TabProfiles {
		t.Errorf("tab should switch to the next tab (Profiles), tab = %d", m.tab)
	}
	m.tab = TabAliases
	if m.aliases.phase != aliasesTargets || !strings.Contains(ansi.Strip(m.View()), "ORD") {
		t.Errorf("back on the tab, the targets screen should still show:\n%s", m.View())
	}
	// While a write is out: every key but q and ctrl+c is ignored, and q is
	// held, with the notice on the screen.
	m.aliases.busy, m.aliases.writing = true, true
	m = press(t, m, "down", "esc", "r")
	if m.aliases.phase != aliasesTargets || sel() != "openrouter/big" {
		t.Errorf("keys while writing must be ignored: phase = %d, selected %q", m.aliases.phase, sel())
	}
	next, cmd = m.Update(keyMsg("q"))
	m = next.(*model)
	if cmd != nil || !m.quitPending || !strings.Contains(m.View(), "quitting when the registry write is done") {
		t.Errorf("q while writing should be held:\n%s", m.View())
	}
	// While a read is out: r, a, x and m say the tab is busy.
	m.aliases.writing, m.quitPending, m.aliases.status = false, false, ""
	for _, k := range []string{"r", "a", "x", "m"} {
		m.aliases.status = ""
		next, _ = m.Update(keyMsg(k))
		m = next.(*model)
		if m.aliases.status != aliasesReading {
			t.Errorf("%s while busy: status = %q, want %q", k, m.aliases.status, aliasesReading)
		}
	}
}

// TestTargetsScreenFallsBackWhenTheAliasVanishes pins the re-read while the
// screen is open: the table is built again from al.targetsID, and when
// another program has removed the alias, made it a redirect or malformed it,
// or the re-read could not load the registry at all, the screen goes back to
// the list and says why, instead of reviewing targets that are no longer
// there (or that nobody could read).
func TestTargetsScreenFallsBackWhenTheAliasVanishes(t *testing.T) {
	reviewBlock := "[[aliases]]\nid = \"alias/review\"\ntargets = [\n    { model = \"openrouter/big\", order = 1 },\n"
	for name, c := range map[string]struct{ old, new, want string }{
		"removed":           {`id = "alias/review"`, `id = "alias/elsewhere"`, "alias/review was removed"},
		"malformed":         {reviewBlock, strings.Replace(reviewBlock, "order = 1 }", "weight = 1 }", 1), "alias/review is malformed ("},
		"could not be read": {reviewBlock, "this is not = = toml\n" + reviewBlock, "alias/review could not be read"},
		"a redirect":        {"[[aliases]]\nid = \"alias/review\"\ntargets = [\n    { model = \"openrouter/big\", order = 1 },\n    { model = \"openrouter/small\", order = 2 },\n    { model = \"openrouter/unknown\", order = 3 },\n]\ncontext_window = 262144\n", "[[aliases]]\nid = \"alias/review\"\nredirect_to = \"alias/main\"\n", "alias/review is now a redirect"},
	} {
		tm := newTabMachine(t, aliasReviewRegistry)
		m := aliasEditor(t, tm, reviewMachine(), 120, 24)
		m = openTargets(t, m, "alias/review")
		changed := strings.Replace(aliasReviewRegistry, c.old, c.new, 1)
		if changed == aliasReviewRegistry {
			t.Fatalf("%s: fixture text not found", name)
		}
		writeFileT(t, tm.registry, changed)
		m = press(t, m, "r")
		if m.aliases.phase != aliasesList || m.aliases.targetsID != "" {
			t.Errorf("%s: want the list, phase = %d, targetsID = %q", name, m.aliases.phase, m.aliases.targetsID)
		}
		if v := flatView(m.View()); !strings.Contains(v, c.want) || !strings.Contains(v, "ALIAS") {
			t.Errorf("%s: want the list with %q:\n%s", name, c.want, m.View())
		}
	}
	// A re-read that finds the alias keeps the screen, on the same target.
	tm := newTabMachine(t, aliasReviewRegistry)
	m := aliasEditor(t, tm, reviewMachine(), 120, 24)
	m = openTargets(t, m, "alias/review")
	m = press(t, m, "down", "r")
	if r, _ := m.selectedTarget(); m.aliases.phase != aliasesTargets || r.Model != "openrouter/small" {
		t.Errorf("r should keep the screen on openrouter/small: phase = %d, selected %q", m.aliases.phase, r.Model)
	}
}

// longTargetID is a 90-character model id, longer than a 40-column terminal.
var longTargetID = "openrouter/" + strings.Repeat("l", 79)

// fitReviewRegistry is aliasReviewRegistry plus the 90-character model, a
// model whose id carries a terminal escape, and alias/long over them and
// openrouter/small with its own window 262144.
var fitReviewRegistry = aliasReviewRegistry + `
[[models]]
id = "` + longTargetID + `"
family = "f"
provider_id = "openrouter"
model_name = "org/long"
tags = []
context_window = 262144

[[models]]
id = "openrouter/evil\u001b[31m"
family = "f"
provider_id = "openrouter"
model_name = "org/evil"
tags = []
context_window = 262144

[[aliases]]
id = "alias/long"
targets = [
    { model = "` + longTargetID + `", order = 1 },
    { model = "openrouter/small", order = 2 },
    { model = "openrouter/evil\u001b[31m", order = 3 },
]
context_window = 262144
`

// TestTargetsScreenFitsTheTerminal measures the screen at 40/80/120 columns
// by 12/24/50 rows: never taller or wider than the terminal, ORD, MODEL and
// TIER always there, a 90-character id cut in its row (its TIER cell still
// shown) and whole in the detail, the below-window detail kept whatever
// columns are dropped, and an escape sequence in an id never drawn.
func TestTargetsScreenFitsTheTerminal(t *testing.T) {
	tm := newTabMachine(t, fitReviewRegistry)
	for _, sz := range tabSizes {
		w, h := sz[0], sz[1]
		am := reviewMachine()
		am.scoresNote = "catalog unreadable"
		am.joiner = func(providerID, modelName string) scores.Joined {
			if modelName == "org/long" {
				return scores.Joined{Matched: true, Scored: true, Entry: scores.Entry{Display: "S12", Label: "standard", Confidence: "high"}}
			}
			return reviewJoiner(providerID, modelName)
		}
		m := aliasEditor(t, tm, am, w, h)
		m = openTargets(t, m, "alias/review")
		assertFits(t, "alias/review", m.View(), w, h)
		m = press(t, m, "esc")
		m = openTargets(t, m, "alias/long")
		name := "alias/long"
		assertFits(t, name, m.View(), w, h)
		view := ansi.Strip(m.View())
		header := ""
		for _, l := range strings.Split(view, "\n") {
			if strings.HasPrefix(l, "ORD") {
				header = l
			}
		}
		for _, col := range []string{"ORD", "MODEL", "TIER"} {
			if !strings.Contains(header, col) {
				t.Errorf("%dx%d: %s is never dropped: %q\n%s", w, h, col, header, view)
			}
		}
		if got := targetCells(t, view); len(got) == 0 || func() bool {
			for _, row := range got {
				if row["ORD"] == "1" {
					return row["TIER"] != "S12"
				}
			}
			return true
		}() {
			t.Errorf("%dx%d: the long id's row should show its TIER cell S12: %v\n%s", w, h, got, view)
		}
		if !strings.Contains(flat(view), longTargetID) {
			t.Errorf("%dx%d: the detail should show the whole id:\n%s", w, h, view)
		}
		if w == 40 && strings.Contains(header, "PRICED") {
			t.Errorf("40 columns should drop PRICED, the first to go: %q", header)
		}
		m = press(t, m, "down")
		assertFits(t, name+", small selected", m.View(), w, h)
		if v := flatView(m.View()); !strings.Contains(v, "below the alias window") {
			t.Errorf("%dx%d: the below-window detail should survive:\n%s", w, h, m.View())
		}
		m = press(t, m, "down")
		assertFits(t, name+", evil selected", m.View(), w, h)
		if strings.Contains(m.View(), "\x1b[31m") {
			t.Errorf("%dx%d: an escape in an id reached the view: %q", w, h, m.View())
		}
		// A status taller than the screen still fits.
		m.aliases.status = strings.Repeat("not saved: a long refusal ", 30)
		m = send(t, m, tea.WindowSizeMsg{Width: w, Height: h})
		assertFits(t, name+", long status", m.View(), w, h)
	}
}

// storedTargets is alias id's targets as the registry file holds them now,
// read fresh: "model:order" pairs in file order, an omitted order read as the
// target's position, the "openrouter/" prefix left out.
func storedTargets(t *testing.T, tm *tabMachine, id string) string {
	t.Helper()
	cfg, err := tm.deps().Load()
	if cfg == nil {
		t.Fatalf("load: %v", err)
	}
	a, ok := cfg.AliasByID(id)
	if !ok {
		return "<no alias>"
	}
	parts := make([]string, 0, len(a.Targets))
	for i, tg := range a.Targets {
		order := tg.Order
		if order < 1 {
			order = i + 1
		}
		parts = append(parts, strings.TrimPrefix(tg.Model, "openrouter/")+":"+strconv.Itoa(order))
	}
	return strings.Join(parts, ", ")
}

// selectTarget moves the targets screen's cursor onto model.
func selectTarget(t *testing.T, m *model, model string) *model {
	t.Helper()
	for i := 0; i < 10; i++ {
		if r, ok := m.selectedTarget(); ok && r.Model == model {
			return m
		}
		m = press(t, m, "down")
	}
	t.Fatalf("target %s not on the screen:\n%s", model, m.View())
	return m
}

// promptAndEnter opens the prompt with key (a or m), types text and presses
// enter, running whatever the enter starts.
func promptAndEnter(t *testing.T, m *model, key, text string) *model {
	t.Helper()
	m = press(t, m, key)
	if m.aliases.phase != aliasesPrompt {
		t.Fatalf("%s should open the prompt: phase = %d\n%s", key, m.aliases.phase, m.View())
	}
	m = typeAlias(t, m, text)
	return press(t, m, "enter")
}

// TestTargetAddJoinsTheLastGroupAndWrites pins a on the targets screen: the
// prompt names the alias and the syntax, a model with no order joins the
// highest order the alias holds, the write lands in the registry with the
// change recorded for the caller's route sync, and the screen stays open.
// That is the per-target add the tab exists for.
func TestTargetAddJoinsTheLastGroupAndWrites(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = openTargets(t, m, "alias/pair")
	m = press(t, m, "a")
	if m.aliases.phase != aliasesPrompt {
		t.Fatalf("a should open the prompt: phase = %d", m.aliases.phase)
	}
	v := ansi.Strip(m.View())
	for _, want := range []string{"Add a target to alias/pair", "model[:order]; no order joins the last group"} {
		if !strings.Contains(v, want) {
			t.Errorf("the prompt lacks %q:\n%s", want, v)
		}
	}
	m = typeAlias(t, m, "openrouter/unknown")
	m = press(t, m, "enter")
	if m.aliases.phase != aliasesTargets || !strings.Contains(m.aliases.status, "set alias/pair") || !m.registryChanged {
		t.Fatalf("phase = %d, status = %q, registryChanged = %v; want the targets screen and set alias/pair", m.aliases.phase, m.aliases.status, m.registryChanged)
	}
	if got := storedTargets(t, tm, "alias/pair"); got != "big:1, small:2, unknown:2" {
		t.Errorf("stored = %q, want big:1, small:2, unknown:2", got)
	}
	if cells := targetCells(t, m.View()); cells["openrouter/unknown"]["ORD"] != "2" {
		t.Errorf("the screen should show the new target in order 2: %v\n%s", cells, m.View())
	}
}

// TestTargetAddWithOrderAndRefusals pins the add prompt's other paths: an
// order puts the target in that group; q is text, not a quit; a model the
// alias holds, one the registry lacks and a native model are each refused on
// the prompt's own line in the writer's words (never --target), the prompt
// still open and nothing written; esc goes back to the screen.
func TestTargetAddWithOrderAndRefusals(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = openTargets(t, m, "alias/pair")
	m = promptAndEnter(t, m, "a", "openrouter/unknown:1")
	if got := storedTargets(t, tm, "alias/pair"); got != "big:1, unknown:1, small:2" {
		t.Errorf("stored = %q, want big:1, unknown:1, small:2", got)
	}
	m = press(t, m, "a")
	m = typeAlias(t, m, "q")
	if m.aliases.phase != aliasesPrompt || m.aliases.prompt.input.Value() != "q" {
		t.Fatalf("q in the prompt is text: phase = %d", m.aliases.phase)
	}
	m = press(t, m, "esc")
	if m.aliases.phase != aliasesTargets {
		t.Fatalf("esc should cancel back to the targets screen: phase = %d", m.aliases.phase)
	}
	before := tm.text(t)
	for spec, want := range map[string]string{
		"openrouter/big":    "target openrouter/big is already in alias/pair",
		"openrouter/nope":   "names no model",
		"claude/native-one": "is a native model",
	} {
		m = promptAndEnter(t, m, "a", spec)
		if m.aliases.phase != aliasesPrompt {
			t.Errorf("%s: the prompt should stay open, phase = %d", spec, m.aliases.phase)
		}
		if e := m.aliases.promptErr; !strings.Contains(e, want) || strings.Contains(e, "--target") {
			t.Errorf("%s: prompt error = %q, want %q and no flag", spec, e, want)
		}
		if v := flatView(m.View()); !strings.Contains(v, flatView(want)) || strings.Contains(v, "--target") {
			t.Errorf("%s: the refusal should be on the prompt:\n%s", spec, m.View())
		}
		m = press(t, m, "esc")
	}
	if tm.text(t) != before {
		t.Error("the refusals should have written nothing")
	}
}

// TestTargetRemoveWritesWithoutAPrompt pins x: the selected target goes at
// once, no question, the screen stays open with the cursor on the next row.
func TestTargetRemoveWritesWithoutAPrompt(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = openTargets(t, m, "alias/pair")
	m = promptAndEnter(t, m, "a", "openrouter/unknown:3")
	m = selectTarget(t, m, "openrouter/small")
	m = press(t, m, "x")
	if m.aliases.phase != aliasesTargets || !strings.Contains(m.aliases.status, "set alias/pair") {
		t.Fatalf("x should write at once and stay: phase = %d, status = %q", m.aliases.phase, m.aliases.status)
	}
	if got := storedTargets(t, tm, "alias/pair"); got != "big:1, unknown:3" {
		t.Errorf("stored = %q, want big:1, unknown:3", got)
	}
	if r, _ := m.selectedTarget(); r.Model != "openrouter/unknown" {
		t.Errorf("after x the cursor should be on the next row, got %q", r.Model)
	}
	// The last row removed: the cursor is on the row now last.
	m = press(t, m, "x")
	if r, _ := m.selectedTarget(); r.Model != "openrouter/big" || storedTargets(t, tm, "alias/pair") != "big:1" {
		t.Errorf("cursor %q, stored %q; want big, big:1", r.Model, storedTargets(t, tm, "alias/pair"))
	}
}

// TestTargetRemoveTheLastTargetIsRefused pins x on an alias's only target:
// the writer's own words (an alias needs at least one target) on the targets
// screen, the registry unchanged. The tab must not write an alias with no
// targets.
func TestTargetRemoveTheLastTargetIsRefused(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = openTargets(t, m, "alias/main")
	m = press(t, m, "x")
	if m.aliases.phase != aliasesTargets || !strings.Contains(m.aliases.status, "at least one target") {
		t.Errorf("phase = %d, status = %q; want the refusal on the targets screen", m.aliases.phase, m.aliases.status)
	}
	if !strings.Contains(flatView(m.View()), flatView("at least one target")) {
		t.Errorf("the refusal should be on screen:\n%s", m.View())
	}
	if tm.text(t) != aliasTabRegistry || m.registryChanged {
		t.Error("nothing should be written")
	}
}

// TestTargetMoveReGroupsAndAllowsAGap pins m: the prompt names the target and
// asks for a whole number; small to 3 leaves a gap after 1, small to 1 joins
// big's group, the cursor stays on small; the same order again is no change;
// a word is refused in MoveTarget's words on the prompt.
func TestTargetMoveReGroupsAndAllowsAGap(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = openTargets(t, m, "alias/pair")
	m = selectTarget(t, m, "openrouter/small")
	m = press(t, m, "m")
	v := ansi.Strip(m.View())
	for _, want := range []string{"Move openrouter/small to order", "a whole number from 1"} {
		if !strings.Contains(v, want) {
			t.Errorf("the move prompt lacks %q:\n%s", want, v)
		}
	}
	m = typeAlias(t, m, "3")
	m = press(t, m, "enter")
	if got := storedTargets(t, tm, "alias/pair"); got != "big:1, small:3" {
		t.Errorf("stored = %q, want big:1, small:3", got)
	}
	if r, _ := m.selectedTarget(); m.aliases.phase != aliasesTargets || r.Model != "openrouter/small" {
		t.Errorf("phase = %d, cursor on %q; want the screen on small", m.aliases.phase, r.Model)
	}
	m = promptAndEnter(t, m, "m", "1")
	if got := storedTargets(t, tm, "alias/pair"); got != "big:1, small:1" {
		t.Errorf("stored = %q, want big:1, small:1", got)
	}
	before := tm.text(t)
	m = promptAndEnter(t, m, "m", "1")
	if m.aliases.phase != aliasesTargets || m.aliases.status != "no change: alias/pair" || tm.text(t) != before {
		t.Errorf("the same order: phase = %d, status = %q; want no change", m.aliases.phase, m.aliases.status)
	}
	m = promptAndEnter(t, m, "m", "two")
	if m.aliases.phase != aliasesPrompt || !strings.Contains(m.aliases.promptErr, "an order must be a whole number from 1") || tm.text(t) != before {
		t.Errorf("a word: phase = %d, promptErr = %q", m.aliases.phase, m.aliases.promptErr)
	}
}

// TestTargetAddAsksTheShrinkQuestionAndNReturnsToTheScreen pins the shrink
// question over an add: alias/main at 262144 given openrouter/small (131072)
// asks first in the command's sentence; n goes back to the targets screen with
// nothing written; y writes both targets. Without it a per-target add could
// shrink a live alias's window unasked.
func TestTargetAddAsksTheShrinkQuestionAndNReturnsToTheScreen(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = openTargets(t, m, "alias/main")
	m = promptAndEnter(t, m, "a", "openrouter/small")
	if m.aliases.phase != aliasesConfirm || m.aliases.confirmBack != aliasesTargets {
		t.Fatalf("want the shrink question from the targets screen: phase = %d, confirmBack = %d", m.aliases.phase, m.aliases.confirmBack)
	}
	if v := flatView(m.View()); !strings.Contains(v, flatView("would go from 262,144 to 131,072 tokens")) || !strings.Contains(v, "Set it anyway? [y/N]") {
		t.Errorf("the question:\n%s", m.View())
	}
	m = press(t, m, "n")
	if m.aliases.phase != aliasesTargets || tm.text(t) != aliasTabRegistry || m.registryChanged {
		t.Fatalf("n should go back to the targets screen with nothing written: phase = %d", m.aliases.phase)
	}
	m = promptAndEnter(t, m, "a", "openrouter/small")
	m = press(t, m, "y")
	if m.aliases.phase != aliasesTargets || !m.registryChanged {
		t.Fatalf("y should write and stay on the targets screen: phase = %d", m.aliases.phase)
	}
	if got := storedTargets(t, tm, "alias/main"); got != "big:1, small:1" {
		t.Errorf("stored = %q, want big:1, small:1", got)
	}
}

// TestTargetRemoveAndMoveNeverAskTheShrinkQuestion pins that x and m write at
// once: removing a target or changing its order can never make the window
// smaller, so a question there would only be noise.
func TestTargetRemoveAndMoveNeverAskTheShrinkQuestion(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = openTargets(t, m, "alias/pair")
	m = press(t, m, "x")
	if m.aliases.phase != aliasesTargets || storedTargets(t, tm, "alias/pair") != "small:2" {
		t.Errorf("x on big: phase = %d, stored %q", m.aliases.phase, storedTargets(t, tm, "alias/pair"))
	}
	m = promptAndEnter(t, m, "m", "1")
	if m.aliases.phase != aliasesTargets || storedTargets(t, tm, "alias/pair") != "small:1" {
		t.Errorf("m of small: phase = %d, stored %q", m.aliases.phase, storedTargets(t, tm, "alias/pair"))
	}
}

// TestTargetEditAppliesToTheFreshListNotTheCachedOne pins the Edit request:
// another program adds openrouter/unknown to alias/pair after the tab's read,
// and x on small must remove small from the list the writer finds under the
// lock, keeping the other program's addition. A write of the cached list
// would silently undo it.
func TestTargetEditAppliesToTheFreshListNotTheCachedOne(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = openTargets(t, m, "alias/pair")
	changed := strings.Replace(aliasTabRegistry, "    { model = \"openrouter/small\", order = 2 },\n]",
		"    { model = \"openrouter/small\", order = 2 },\n    { model = \"openrouter/unknown\", order = 3 },\n]", 1)
	if changed == aliasTabRegistry {
		t.Fatal("fixture: alias/pair's targets not found")
	}
	writeFileT(t, tm.registry, changed)
	m = selectTarget(t, m, "openrouter/small")
	m = press(t, m, "x")
	if got := storedTargets(t, tm, "alias/pair"); got != "big:1, unknown:3" {
		t.Errorf("stored = %q, want big:1, unknown:3 (the other program's addition kept)", got)
	}
	if !m.registryChanged || m.aliases.phase != aliasesTargets {
		t.Errorf("registryChanged = %v, phase = %d", m.registryChanged, m.aliases.phase)
	}
}

// TestTargetEditOnAMalformedAliasIsRefused pins the refusal of a per-target
// edit to an alias that is malformed, in the tab's words: the writer's
// remedy names --target, which the tab has not got, so the text must say how
// to repair it here. Both ways it happens: the alias went malformed in the
// file after the read (the writer refuses under the lock), and the tab's own
// read already shows it malformed (the client-side check refuses, for x on
// the status and for a and m on the prompt).
func TestTargetEditOnAMalformedAliasIsRefused(t *testing.T) {
	const fault = "targets = [{ model = \"openrouter/big\", weight = 2 }]\n"
	pairTargets := "targets = [\n    { model = \"openrouter/big\", order = 1 },\n    { model = \"openrouter/small\", order = 2 },\n]\n"
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 140, 24)
	m = openTargets(t, m, "alias/pair")
	broken := strings.Replace(aliasTabRegistry, "id = \"alias/pair\"\n"+pairTargets, "id = \"alias/pair\"\n"+fault, 1)
	if broken == aliasTabRegistry {
		t.Fatal("fixture: alias/pair not found")
	}
	writeFileT(t, tm.registry, broken)
	m = press(t, m, "x")
	if st := m.aliases.status; !strings.Contains(st, "open it with enter to repair it") || strings.Contains(st, "--target") {
		t.Errorf("lock-time refusal: status = %q, want the tab's words", st)
	}
	if tm.text(t) != broken || m.registryChanged {
		t.Error("lock-time refusal: nothing should be written")
	}

	// The tab's read already holds the malformed alias.
	tm = newTabMachine(t, broken)
	m = aliasEditor(t, tm, defaultAliasMachine(), 140, 24)
	al := &m.aliases
	al.phase, al.targetsID = aliasesTargets, "alias/pair"
	m.buildTargets()
	m = send(t, m, tea.WindowSizeMsg{Width: 140, Height: 24})
	m = press(t, m, "x")
	if st := m.aliases.status; !strings.Contains(st, "open it with enter to repair it") || strings.Contains(st, "--target") {
		t.Errorf("x: status = %q, want the tab's words", st)
	}
	if strings.Contains(m.View(), "--target") {
		t.Errorf("x: the view names --target:\n%s", m.View())
	}
	for _, c := range []struct{ key, text string }{{"a", "openrouter/small"}, {"m", "2"}} {
		m = promptAndEnter(t, m, c.key, c.text)
		if e := m.aliases.promptErr; m.aliases.phase != aliasesPrompt || !strings.Contains(e, "open it with enter to repair it") || strings.Contains(e, "--target") {
			t.Errorf("%s: phase = %d, promptErr = %q; want the tab's words on the prompt", c.key, m.aliases.phase, e)
		}
		if strings.Contains(m.View(), "--target") {
			t.Errorf("%s: the view names --target:\n%s", c.key, m.View())
		}
		m = press(t, m, "esc")
	}
	if tm.text(t) != broken || m.registryChanged {
		t.Error("client-side refusals: nothing should be written")
	}
}

// TestTargetEditQuitWaitsForTheWrite pins the held quit for a per-target
// write: q after x (and ctrl+c from the prompt) waits for the write to
// report, says so, and then quits with the change recorded. A quit before the
// report would skip the caller's route sync for a registry that changed.
func TestTargetEditQuitWaitsForTheWrite(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, &aliasMachine{}, 80, 24)
	m = openTargets(t, m, "alias/pair")
	next, write := m.Update(keyMsg("x"))
	m = next.(*model)
	if write == nil || !m.aliases.writing {
		t.Fatal("x should start the write")
	}
	next, cmd := m.Update(keyMsg("q"))
	m = next.(*model)
	if cmd != nil || !m.quitPending || !strings.Contains(flatView(m.View()), flatView("quitting when the registry write is done")) {
		t.Fatalf("the quit should be held:\n%s", m.View())
	}
	next, cmd = m.Update(write())
	m = next.(*model)
	if !isQuit(cmd) || !m.registryChanged {
		t.Errorf("the held quit should be issued once the write reported (registryChanged = %v)", m.registryChanged)
	}

	// ctrl+c from the prompt; esc while the write is out is ignored.
	tm = newTabMachine(t, aliasTabRegistry)
	m = aliasEditor(t, tm, &aliasMachine{}, 80, 24)
	m = openTargets(t, m, "alias/pair")
	m = press(t, m, "a")
	m = typeAlias(t, m, "openrouter/unknown")
	next, write = m.Update(keyMsg("enter"))
	m = next.(*model)
	if write == nil || !m.aliases.writing || m.aliases.phase != aliasesPrompt {
		t.Fatalf("enter should start the write from the prompt: phase = %d", m.aliases.phase)
	}
	next, _ = m.Update(keyMsg("esc"))
	m = next.(*model)
	if m.aliases.phase != aliasesPrompt {
		t.Errorf("esc while writing should be ignored, phase = %d", m.aliases.phase)
	}
	next, cmd = m.Update(keyMsg("ctrl+c"))
	m = next.(*model)
	if cmd != nil || !m.quitPending || !strings.Contains(flatView(m.View()), flatView("saving, then quitting")) {
		t.Fatalf("ctrl+c should be held:\n%s", m.View())
	}
	next, cmd = m.Update(write())
	m = next.(*model)
	if !isQuit(cmd) || !m.registryChanged {
		t.Error("the held quit should be issued after the write")
	}
}

// TestTargetKeysWhileAWriteIsInFlightWriteNothing pins that the screen's keys
// start no second write while one is out: x, then j, x, a and m before the
// first write reports write nothing more, and the screen says a write is
// under way. Two writes racing from one stale read would remove a target the
// operator never chose.
func TestTargetKeysWhileAWriteIsInFlightWriteNothing(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = openTargets(t, m, "alias/pair")
	m = press(t, m, "a")
	m = typeAlias(t, m, "openrouter/unknown:3")
	m = press(t, m, "enter")
	m = selectTarget(t, m, "openrouter/big")
	next, write := m.Update(keyMsg("x"))
	m = next.(*model)
	if write == nil {
		t.Fatal("x should start a write")
	}
	for _, k := range []string{"j", "x", "a", "m"} {
		next, cmd := m.Update(keyMsg(k))
		m = next.(*model)
		if cmd != nil {
			t.Errorf("%s while writing started a command", k)
		}
	}
	if m.aliases.phase != aliasesTargets {
		t.Errorf("a and m while writing must not open the prompt: phase = %d", m.aliases.phase)
	}
	if v := flatView(m.View()); !strings.Contains(v, flatView("saving alias/pair...")) {
		t.Errorf("the screen should say the write is under way:\n%s", m.View())
	}
	m = send(t, m, write())
	if got := storedTargets(t, tm, "alias/pair"); got != "small:2, unknown:3" {
		t.Errorf("stored = %q, want only the first removal (small:2, unknown:3)", got)
	}
}

// TestTargetPromptFitsTheTerminal measures the prompt at 40/80/120 columns by
// 12/24/50 rows: the add prompt empty, with long text typed and with a
// refusal; the move prompt for a 90-character id and for an id carrying a
// terminal escape, which is never drawn. A prompt taller or wider than the
// terminal loses its title or its input line.
func TestTargetPromptFitsTheTerminal(t *testing.T) {
	tm := newTabMachine(t, fitReviewRegistry)
	for _, sz := range tabSizes {
		w, h := sz[0], sz[1]
		m := aliasEditor(t, tm, reviewMachine(), w, h)
		m = openTargets(t, m, "alias/long")
		m = press(t, m, "a")
		assertFits(t, "add prompt", m.View(), w, h)
		m = typeAlias(t, m, strings.Repeat("openrouter/nope", 8))
		assertFits(t, "add prompt, long text", m.View(), w, h)
		m = press(t, m, "enter")
		if m.aliases.promptErr == "" {
			t.Errorf("%dx%d: want a refusal on the prompt", w, h)
		}
		assertFits(t, "add prompt, refusal", m.View(), w, h)
		if !strings.Contains(flatView(m.View()), "namesnomodel") && !strings.Contains(flatView(m.View()), "names no model") {
			t.Errorf("%dx%d: the refusal should be on screen:\n%s", w, h, m.View())
		}
		m = press(t, m, "esc")
		if m.aliases.phase == aliasesPrompt {
			// A refusal with the screen to itself: the key brought the prompt
			// back, and esc now cancels it.
			m = press(t, m, "esc")
		}
		m = selectTarget(t, m, longTargetID)
		m = press(t, m, "m")
		assertFits(t, "move prompt, long id", m.View(), w, h)
		if !strings.Contains(flat(ansi.Strip(m.View())), longTargetID) {
			t.Errorf("%dx%d: the move prompt should name the whole id:\n%s", w, h, m.View())
		}
		m = press(t, m, "esc")
		m = selectTarget(t, m, "openrouter/evil\x1b[31m")
		m = press(t, m, "m")
		assertFits(t, "move prompt, escape id", m.View(), w, h)
		if strings.Contains(m.View(), "\x1b[31m") {
			t.Errorf("%dx%d: an escape in an id reached the view: %q", w, h, m.View())
		}
		m = typeAlias(t, m, "x")
		m = press(t, m, "enter")
		assertFits(t, "move prompt, refusal", m.View(), w, h)
		if strings.Contains(m.View(), "\x1b[31m") {
			t.Errorf("%dx%d: an escape in an id reached the view: %q", w, h, m.View())
		}
	}
}

// evilTarget is fitReviewRegistry's model whose id carries a terminal escape.
const evilTarget = "openrouter/evil\x1b[31m"

// TestLockTimeRefusalsNeverDrawAnEscape pins that a refusal the writer gives
// under the lock is made printable before any screen draws it: another
// program removes the target whose id carries an escape, and x (the targets
// screen's status) or m (the prompt's error line) is refused in words that
// name it. Every screen a write can start from is checked too, with the
// refusal delivered directly. Registry text reaching the terminal raw could
// recolour or rewrite the operator's screen.
func TestLockTimeRefusalsNeverDrawAnEscape(t *testing.T) {
	evilRow := "    { model = \"openrouter/evil\\u001b[31m\", order = 3 },\n"
	gone := strings.Replace(fitReviewRegistry, evilRow, "", 1)
	if gone == fitReviewRegistry {
		t.Fatal("fixture: alias/long's evil target not found")
	}
	for _, sz := range [][2]int{{80, 24}, {40, 12}, {120, 50}} {
		w, h := sz[0], sz[1]
		for _, key := range []string{"x", "m"} {
			tm := newTabMachine(t, fitReviewRegistry)
			m := aliasEditor(t, tm, reviewMachine(), w, h)
			m = openTargets(t, m, "alias/long")
			m = selectTarget(t, m, evilTarget)
			if key == "m" {
				m = press(t, m, "m")
				m = typeAlias(t, m, "1")
			}
			writeFileT(t, tm.registry, gone)
			if key == "m" {
				m = press(t, m, "enter")
			} else {
				m = press(t, m, "x")
			}
			refusal := m.aliases.status
			if key == "m" {
				refusal = m.aliases.promptErr
			}
			if !strings.Contains(refusal, "not saved: ") || !strings.Contains(refusal, "is not in alias/long") {
				t.Errorf("%s at %dx%d: want the writer's refusal, got %q", key, w, h, refusal)
			}
			if strings.Contains(refusal, "\x1b") || strings.Contains(m.View(), "\x1b[31m") {
				t.Errorf("%s at %dx%d: an escape reached the screen: %q", key, w, h, refusal)
			}
			assertFits(t, key+" refused", m.View(), w, h)
		}
	}
	// Every screen a write starts from, the form and the sync diff included.
	for _, from := range []aliasesPhase{aliasesForm, aliasesPrompt, aliasesTargets, aliasesSyncDiff} {
		tm := newTabMachine(t, aliasTabRegistry)
		m := aliasEditor(t, tm, defaultAliasMachine(), 80, 24)
		m = selectAlias(t, m, "alias/pair")
		al := &m.aliases
		switch from {
		case aliasesForm:
			v, _ := m.selectedAlias()
			m.openAliasForm(&v)
		case aliasesPrompt, aliasesTargets:
			m = press(t, m, "t")
			if from == aliasesPrompt {
				m = press(t, m, "a")
			}
		}
		al.phase, al.busy, al.writing = from, true, true
		m = send(t, m, aliasSavedMsg{id: "alias/pair", from: from, err: errors.New("target " + evilTarget + " is not in alias/pair")})
		shown := m.aliases.status + m.aliases.promptErr
		if m.aliases.form != nil {
			shown += m.aliases.form.err
		}
		if !strings.Contains(shown, "not saved: ") || strings.Contains(shown, "\x1b") || strings.Contains(m.View(), "\x1b[31m") {
			t.Errorf("from %d: the refusal %q must be shown without its escape:\n%q", from, shown, m.View())
		}
	}
	// The set and no-change statuses name the id the same way.
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 80, 24)
	for _, changed := range []bool{true, false} {
		m.aliases.busy, m.aliases.writing = true, true
		m.applyAliasSaved(aliasSavedMsg{id: "alias/x\x1b[31m", from: aliasesTargets, changed: changed})
		if strings.Contains(m.aliases.status, "\x1b") {
			t.Errorf("changed = %v: status %q holds an escape", changed, m.aliases.status)
		}
	}
}

// TestTargetsModelCutKeepsTheVariantEnd pins how a MODEL cell too narrow for
// its id is cut: from the middle (middleCut, as the Models tab cuts), so two
// variants of one model, which differ only at the end (-4bit, -6bit), stay
// told apart in their rows; an end cut drew both as the same prefix. The
// detail line still shows the selected id whole.
func TestTargetsModelCutKeepsTheVariantEnd(t *testing.T) {
	base := "openrouter/" + strings.Repeat("v", 60)
	reg := aliasReviewRegistry + `
[[models]]
id = "` + base + `-4bit"
family = "f"
provider_id = "openrouter"
model_name = "org/v4"
tags = []

[[models]]
id = "` + base + `-6bit"
family = "f"
provider_id = "openrouter"
model_name = "org/v6"
tags = []

[[aliases]]
id = "alias/variants"
targets = [
    { model = "` + base + `-4bit", order = 1 },
    { model = "` + base + `-6bit", order = 2 },
]
`
	tm := newTabMachine(t, reg)
	m := aliasEditor(t, tm, reviewMachine(), 40, 24)
	m = openTargets(t, m, "alias/variants")
	assertFits(t, "variants", m.View(), 40, 24)
	items := m.aliases.tg.list.Items()
	if len(items) != 2 {
		t.Fatalf("want two rows, got %d", len(items))
	}
	for i, suffix := range []string{"-4bit", "-6bit"} {
		row := ansi.Strip(items[i].(targetRow).Title())
		if !strings.Contains(row, "…") || !strings.Contains(row, suffix) || !strings.Contains(row, "openrouter/") {
			t.Errorf("row %d should keep the provider and the %s end around a cut middle: %q", i, suffix, row)
		}
	}
	if !strings.Contains(flat(ansi.Strip(m.View())), base+"-4bit") {
		t.Errorf("the detail should show the selected id whole:\n%s", m.View())
	}
}

// targetModels is the targets table's model ids, in row order.
func targetModels(m *model) []string {
	var out []string
	for _, it := range m.aliases.tg.list.Items() {
		out = append(out, it.(targetRow).review.Model)
	}
	return out
}

// TestTargetPromptEnterWaitsForTheRead pins the busy rule on the prompt: a
// write the lock refused leaves the refusal on the prompt and a read out;
// enter again before that read lands starts no write (the note says why), and
// the read, finding the alias removed meanwhile, closes the prompt and names
// the alias in the status. Before, the second enter wrote while the read was
// out, the read freed the list mid-write, and the tab ended on a prompt with
// an empty id and the status " was removed".
func TestTargetPromptEnterWaitsForTheRead(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = openTargets(t, m, "alias/pair")
	m = press(t, m, "a")
	m = typeAlias(t, m, "openrouter/unknown")
	gone := strings.Replace(aliasTabRegistry, `id = "alias/pair"`, `id = "alias/elsewhere"`, 1)
	writeFileT(t, tm.registry, gone)
	next, write := m.Update(keyMsg("enter"))
	m = next.(*model)
	if write == nil {
		t.Fatal("enter should start the write")
	}
	next, read := m.Update(write())
	m = next.(*model)
	if read == nil || m.aliases.phase != aliasesPrompt || !strings.Contains(m.aliases.promptErr, "does not exist") {
		t.Fatalf("the lock's refusal: phase = %d, promptErr = %q, read = %v", m.aliases.phase, m.aliases.promptErr, read != nil)
	}
	next, again := m.Update(keyMsg("enter"))
	m = next.(*model)
	if again != nil || m.aliases.writing {
		t.Errorf("enter while the read is out started a write: cmd = %v, writing = %v", again != nil, m.aliases.writing)
	}
	m = send(t, m, read())
	if m.aliases.phase != aliasesList || m.aliases.prompt != nil || m.aliases.targetsID != "" {
		t.Errorf("the read should close the prompt: phase = %d, prompt = %v, targetsID = %q", m.aliases.phase, m.aliases.prompt != nil, m.aliases.targetsID)
	}
	if st := m.aliases.status; !strings.Contains(st, "alias/pair was removed") {
		t.Errorf("status = %q, want the alias named as removed", st)
	}
	if tm.text(t) != gone || m.registryChanged {
		t.Error("nothing may be written over the other program's registry")
	}
}

// TestAliasesReadDuringAWriteKeepsTheTabBusy pins that a read landing while a
// write is out leaves the tab busy: only the write's result frees it. A read
// that freed it let the list and the prompt take keys mid-write.
func TestAliasesReadDuringAWriteKeepsTheTabBusy(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	read := m.loadAliasesCmd()
	m.aliases.writing = true
	m = send(t, m, read())
	if !m.aliases.busy {
		t.Error("a read during a write freed the tab")
	}
	m.aliases.writing = false
	m = runCmd(t, m, m.loadAliasesCmd())
	if m.aliases.busy {
		t.Error("a read with no write out should free the tab")
	}
}

// TestTargetsShrinkQuestionFollowsARead pins that a read landing while the
// shrink question asked from the targets screen is open rebuilds that
// screen's table, so n goes back to the alias as it now is, not to a table of
// an older read.
func TestTargetsShrinkQuestionFollowsARead(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = openTargets(t, m, "alias/main")
	m = press(t, m, "a")
	m = typeAlias(t, m, "openrouter/small")
	m = press(t, m, "enter")
	if m.aliases.phase != aliasesConfirm || m.aliases.confirmBack != aliasesTargets {
		t.Fatalf("adding small to main should ask the shrink question: phase = %d, status = %q", m.aliases.phase, m.aliases.status)
	}
	changed := strings.Replace(aliasTabRegistry, "id = \"alias/main\"\ntargets = [\n    { model = \"openrouter/big\", order = 1 },\n]\n", "id = \"alias/main\"\ntargets = [\n    { model = \"openrouter/big\", order = 1 },\n    { model = \"openrouter/unknown\", order = 3 },\n]\n", 1)
	if changed == aliasTabRegistry {
		t.Fatal("fixture: alias/main not found")
	}
	writeFileT(t, tm.registry, changed)
	m = runCmd(t, m, m.loadAliasesCmd())
	m = press(t, m, "n")
	if got := targetModels(m); m.aliases.phase != aliasesTargets || len(got) != 2 || got[1] != "openrouter/unknown" {
		t.Errorf("n after a read: phase = %d, rows %v; want big and unknown", m.aliases.phase, got)
	}
	if tm.text(t) != changed {
		t.Error("n must write nothing")
	}
}

// TestTargetsRefusalOfAnAliasWithNoTargets pins the last of targetsRefusal's
// reasons, on both of its paths: t on an alias with no targets does not open
// the screen, and a re-read that finds the open alias without targets goes
// back to the list, each saying "<id> has no targets". The registry reader
// marks an empty targets list malformed, so the tab's read is replaced by an
// in-memory one here; the check stays so that an empty table is never drawn
// as a review.
func TestTargetsRefusalOfAnAliasWithNoTargets(t *testing.T) {
	tm := newTabMachine(t, aliasReviewRegistry)
	m := aliasEditor(t, tm, reviewMachine(), 120, 24)
	m = openTargets(t, m, "alias/review")
	empty := &config.Config{Aliases: []config.Alias{{ID: "alias/review"}}}
	saved := m.aliases.cfg
	m.aliases.cfg = empty
	if got := m.targetsRefusal("alias/review", false); got != "alias/review has no targets" {
		t.Errorf("targetsRefusal = %q, want %q", got, "alias/review has no targets")
	}
	m.refreshTargets()
	if m.aliases.phase != aliasesList || m.aliases.targetsID != "" || m.aliases.status != "alias/review has no targets" {
		t.Errorf("re-read: phase = %d, targetsID = %q, status = %q; want the list saying it has no targets", m.aliases.phase, m.aliases.targetsID, m.aliases.status)
	}
	// t from the list: the same refusal, and the screen stays shut.
	m.aliases.cfg, m.aliases.status = saved, ""
	m = selectAlias(t, m, "alias/review")
	m.aliases.cfg = empty
	m = press(t, m, "t")
	if m.aliases.phase != aliasesList || m.aliases.status != "alias/review has no targets" {
		t.Errorf("t: phase = %d, status = %q", m.aliases.phase, m.aliases.status)
	}
}

// TestTargetsDetailFirstLineAndAnUnknownTarget pins two lines of the detail
// block under the targets table: the first names the alias and its window
// with where the window came from ("set" for the alias's own override), and a
// selected target the registry has no model for says "names no registry
// model" in place of the window, price and stamp lines, which it has none of.
// The loader accepts such a target (CheckAlias refuses it only on a write), so
// the screen must say why the row is empty.
func TestTargetsDetailFirstLineAndAnUnknownTarget(t *testing.T) {
	reg := strings.Replace(aliasReviewRegistry, `    { model = "openrouter/unknown", order = 3 },
]
context_window = 262144`, `    { model = "openrouter/unknown", order = 3 },
    { model = "openrouter/gone", order = 4 },
]
context_window = 262144`, 1)
	if reg == aliasReviewRegistry {
		t.Fatal("fixture: alias/review's last target not found")
	}
	tm := newTabMachine(t, reg)
	m := aliasEditor(t, tm, reviewMachine(), 120, 30)
	if m.aliases.loadErr != "" {
		t.Fatalf("fixture: %s", m.aliases.loadErr)
	}
	m = openTargets(t, m, "alias/review")
	if v := flatView(m.View()); !strings.Contains(v, "alias/review · window 262144 (set)") {
		t.Errorf("the detail's first line should name the alias and its window with its source:\n%s", m.View())
	}
	m = selectTarget(t, m, "openrouter/gone")
	v := flatView(m.View())
	if !strings.Contains(v, "names no registry model") {
		t.Errorf("an unknown target should say it names no registry model:\n%s", m.View())
	}
	if strings.Contains(v, "no flat price") {
		t.Errorf("an unknown target has no price line to draw:\n%s", m.View())
	}
	m = selectTarget(t, press(t, m, "up", "up", "up", "up"), "openrouter/big")
	if v := flatView(m.View()); strings.Contains(v, "names no registry model") {
		t.Errorf("a known target must not say it names no registry model:\n%s", m.View())
	}
}

// targetsHeader is the targets table's header line in view, "" when none.
func targetsHeader(view string) string {
	for _, l := range strings.Split(ansi.Strip(view), "\n") {
		if strings.HasPrefix(l, "ORD") && strings.Contains(l, "MODEL") {
			return l
		}
	}
	return ""
}

// TestTargetsLongIDIsCutBeforeAColumnIsDropped pins the targets table's width
// rule (#811) at 40/80/120 columns by 12/24/50 rows, scores missing: MODEL is
// cut toward its floor before any column is dropped, so a 90-character id no
// longer costs every row its CONF, IN/OUT, PRICED and WINDOW cells (with no
// scores the table then showed no data at all), and MODEL takes back the room
// the kept columns leave. The drop order stays PRICED, CONF, IN/OUT, WINDOW.
func TestTargetsLongIDIsCutBeforeAColumnIsDropped(t *testing.T) {
	tm := newTabMachine(t, fitReviewRegistry)
	for _, sz := range tabSizes {
		w, h := sz[0], sz[1]
		am := reviewMachine()
		am.joiner, am.scoresNote = nil, "no scores file"
		m := aliasEditor(t, tm, am, w, h)
		m = openTargets(t, m, "alias/long")
		assertFits(t, "alias/long", m.View(), w, h)
		header := targetsHeader(m.View())
		want := []string{"ORD", "MODEL", "TIER", "CONF", "IN/OUT", "PRICED", "WINDOW"}
		gone := []string{}
		if w == 40 {
			want, gone = []string{"ORD", "MODEL", "TIER", "WINDOW"}, []string{"PRICED", "CONF", "IN/OUT"}
		}
		for _, col := range want {
			if !strings.Contains(header, col) {
				t.Errorf("%dx%d: %s should be kept with MODEL cut: %q\n%s", w, h, col, header, m.View())
			}
		}
		for _, col := range gone {
			if strings.Contains(header, col) {
				t.Errorf("%dx%d: %s should be dropped: %q", w, h, col, header)
			}
		}
		// The long id's own row still carries data with no scores.
		for _, row := range targetCells(t, m.View()) {
			if row["ORD"] == "1" && (row["WINDOW"] != "262k" || w >= 80 && row["IN/OUT"] != "-/-") {
				t.Errorf("%dx%d: the long id's row = %v, want WINDOW 262k (and IN/OUT -/- from 80 columns)\n%s", w, h, row, m.View())
			}
		}
		// MODEL takes the room the kept columns leave: the header reaches
		// the list's edge less the title's room.
		if cols := m.aliases.tg.cols; cols.Widths[tcModel] <= targetsMinModel {
			t.Errorf("%dx%d: MODEL is %d wide, want it widened past the floor into the spare room", w, h, cols.Widths[tcModel])
		}
	}
}

// TestTargetsScreenNamesTheAliasAtEverySize pins that the targets screen says
// which alias it reviews at 40/80/120 columns by 12/24/50 rows (#811): a
// short terminal gives up the detail's alias line first, and at 40x12
// nothing on the screen named the alias any more. The hint line then leads
// with the id; an id too long for the line is cut in the middle so the keys
// stay whole.
func TestTargetsScreenNamesTheAliasAtEverySize(t *testing.T) {
	longAlias := "alias/" + strings.Repeat("n", 40) + "-end"
	reg := fitReviewRegistry + `
[[aliases]]
id = "` + longAlias + `"
targets = [
    { model = "openrouter/big", order = 1 },
    { model = "openrouter/small", order = 2 },
]
`
	tm := newTabMachine(t, reg)
	for _, sz := range tabSizes {
		w, h := sz[0], sz[1]
		m := aliasEditor(t, tm, reviewMachine(), w, h)
		m = openTargets(t, m, "alias/long")
		assertFits(t, "alias/long", m.View(), w, h)
		if !strings.Contains(ansi.Strip(m.View()), "alias/long") {
			t.Errorf("%dx%d: nothing names alias/long:\n%s", w, h, m.View())
		}
		m = press(t, m, "esc")
		m = openTargets(t, m, longAlias)
		assertFits(t, "long alias", m.View(), w, h)
		view := ansi.Strip(m.View())
		if !strings.Contains(view, "alias/nnn") || !strings.Contains(view, "-end") {
			t.Errorf("%dx%d: the long alias's id should show, its start and end at least:\n%s", w, h, m.View())
		}
		if !strings.Contains(view, "esc") {
			t.Errorf("%dx%d: the hint line should keep the keys:\n%s", w, h, m.View())
		}
	}
}

// TestTargetPromptShowsTheBusyNoteAndKeepsTheRefusal pins two things about
// the add prompt (#811), at 40/80/120 columns by 12/24/50 rows. Enter while
// a read is out draws the busy note on the prompt itself: the prompt hides
// the targets screen, so the note went to a status line nobody saw and Enter
// looked inert. And when that read finds the alias gone, the list's status
// keeps the refusal the write produced ahead of "alias/x was removed": the
// read used to replace it, so the operator never learnt what became of the
// edit.
func TestTargetPromptShowsTheBusyNoteAndKeepsTheRefusal(t *testing.T) {
	for _, sz := range tabSizes {
		w, h := sz[0], sz[1]
		tm := newTabMachine(t, aliasTabRegistry)
		m := aliasEditor(t, tm, defaultAliasMachine(), w, h)
		m = openTargets(t, m, "alias/pair")
		m = press(t, m, "a")
		m = typeAlias(t, m, "openrouter/unknown")
		gone := strings.Replace(aliasTabRegistry, `id = "alias/pair"`, `id = "alias/elsewhere"`, 1)
		writeFileT(t, tm.registry, gone)
		next, write := m.Update(keyMsg("enter"))
		m = next.(*model)
		if write == nil {
			t.Fatalf("%dx%d: enter should start the write", w, h)
		}
		next, read := m.Update(write())
		m = next.(*model)
		refusal := m.aliases.promptErr
		if read == nil || !strings.Contains(refusal, "does not exist") {
			t.Fatalf("%dx%d: want the lock's refusal and a read: promptErr = %q", w, h, refusal)
		}
		next, _ = m.Update(keyMsg("enter"))
		m = next.(*model)
		assertFits(t, "prompt, busy", m.View(), w, h)
		if v := ansi.Strip(m.View()); !strings.Contains(v, aliasesReading) {
			t.Errorf("%dx%d: the prompt should show the busy note:\n%s", w, h, v)
		}
		m = send(t, m, read())
		if m.aliases.phase != aliasesList {
			t.Fatalf("%dx%d: the read should close the prompt: phase = %d", w, h, m.aliases.phase)
		}
		st := m.aliases.status
		if i, j := strings.Index(st, refusal), strings.Index(st, "alias/pair was removed"); i < 0 || j < i {
			t.Errorf("%dx%d: status = %q, want the refusal %q, then the alias named as removed", w, h, st, refusal)
		}
		assertFits(t, "list after the prompt", m.View(), w, h)
	}
}
