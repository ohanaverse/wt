package usageview

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
)

// fixtureReport is the usage member of docs/contracts/model-api.sample.json
// (the same report as usage-report.sample.json, which a real build prints): a
// slot alias with a subscription target, an alias with an out-of-chain row, an
// alias with two ambiguous targets and an ambiguous extra row, a redirect
// alias with traffic, and a model table with a (no model group) row.
func fixtureReport(t *testing.T) modelapi.UsageReport {
	t.Helper()
	raw, err := os.ReadFile("../../../docs/contracts/model-api.sample.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx struct {
		Usage modelapi.UsageReport `json:"usage"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	return fx.Usage
}

// checkGolden compares got with testdata/name, writing it first when
// UPDATE_GOLDEN is set.
func checkGolden(t *testing.T, name, got string) {
	t.Helper()
	path := "testdata/" + name
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s differs; got:\n%s", name, got)
	}
}

// TestTokens pins the token humanizer: plain below a thousand, one decimal
// with k, M or B above, and a value that rounds up to 1000 of one unit moves
// to the next, so 999,999 never prints as 1000.0k.
func TestTokens(t *testing.T) {
	for _, c := range []struct {
		n    int64
		want string
	}{
		{0, "0"}, {999, "999"}, {1500, "1.5k"}, {277_875_875, "277.9M"},
		{1_107_080, "1.1M"}, {999_999, "1.0M"}, {2_500_000_000, "2.5B"}, {-5, "0"},
	} {
		if got := Tokens(c.n); got != c.want {
			t.Errorf("Tokens(%d) = %q, want %q", c.n, got, c.want)
		}
	}
}

// TestAge pins the last-seen wording against the report's own as_of, never
// the wall clock: never, under a minute (a time after as_of too), whole
// minutes, hours and days, and ? for a time that does not parse.
func TestAge(t *testing.T) {
	asOf := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) string { return asOf.Add(-d).Format(time.RFC3339) }
	for _, c := range []struct {
		last string
		want string
	}{
		{"", "never"}, {at(30 * time.Second), "<1m"}, {at(-time.Minute), "<1m"},
		{at(4*time.Minute + 59*time.Second), "4m ago"}, {at(2*time.Hour + 5*time.Minute), "2h ago"},
		{at(3*24*time.Hour + time.Hour), "3d ago"}, {"yesterday", "?"},
	} {
		if got := Age(c.last, asOf); got != c.want {
			t.Errorf("Age(%q) = %q, want %q", c.last, got, c.want)
		}
	}
}

// TestMoney pins the spend wording: two decimals, $0.00 for zero and for a
// spend under a cent, and a trailing * on a subscription model's list-price
// estimate.
func TestMoney(t *testing.T) {
	for _, c := range []struct {
		v    float64
		sub  bool
		want string
	}{
		{58.5, false, "$58.50"}, {58.5, true, "$58.50*"}, {0, false, "$0.00"},
		{0.0041, false, "$0.00"}, {0, true, "$0.00*"},
	} {
		if got := Money(c.v, c.sub); got != c.want {
			t.Errorf("Money(%v, %v) = %q, want %q", c.v, c.sub, got, c.want)
		}
	}
}

// TestRenderGolden pins the whole text of the fixture report at 120 columns,
// the one renderer both usage commands print through, so any layout or
// wording change is reviewed. Run with UPDATE_GOLDEN=1 to regenerate.
func TestRenderGolden(t *testing.T) {
	got := Render(fixtureReport(t), 120)
	checkGolden(t, "report.golden", got)
	for _, line := range strings.Split(got, "\n") {
		if n := utf8.RuneCountInString(line); n > 120 {
			t.Errorf("line of %d cells: %q", n, line)
		}
	}
}

// TestRenderNarrow pins the fixture report at 80 columns: no line is wider
// than the terminal, and every model and target id still prints whole (the
// key column is never cut), since a reader copies it into another command.
func TestRenderNarrow(t *testing.T) {
	rep := fixtureReport(t)
	got := Render(rep, 80)
	checkGolden(t, "report.80.golden", got)
	for _, line := range strings.Split(got, "\n") {
		if n := utf8.RuneCountInString(line); n > 80 {
			t.Errorf("line of %d cells: %q", n, line)
		}
	}
	for _, m := range rep.Models {
		name := m.ID
		if name == "" {
			name = m.Model
		}
		if !strings.Contains(got, name) {
			t.Errorf("model %q is not printed whole", name)
		}
	}
	located := 0
	for _, a := range rep.Aliases {
		for _, tg := range a.Targets {
			if tg.ID != "" && !strings.Contains(got, tg.ID) {
				t.Errorf("target %q is not printed whole", tg.ID)
			}
			if tg.Location != "" {
				located++
			}
		}
	}
	// The location column fits at 80 beside a narrowed key column, so it
	// stays: one cloud or local cell per target that has one.
	if n := strings.Count(got, " cloud ") + strings.Count(got, " local "); n != located {
		t.Errorf("%d location cells at 80 columns, want %d:\n%s", n, located, got)
	}
}

// TestRenderWideKeepsProvider checks the provider column, the first to drop
// at a narrow width, prints when nothing limits the width.
func TestRenderWideKeepsProvider(t *testing.T) {
	l := lineWith(t, Render(fixtureReport(t), 0), "#1 claude-sonnet-5-5")
	if !strings.Contains(l, " claude-subscription  cloud ") {
		t.Errorf("provider and location at width 0: %q", l)
	}
}

// TestRenderZeroRequestAliasHasNoShare checks an alias with no traffic in
// the window prints its chain with - for the share (no division by zero, no
// NaN), never as last seen, and that an empty window says so instead of an
// empty model table.
func TestRenderZeroRequestAliasHasNoShare(t *testing.T) {
	rep := modelapi.UsageReport{
		AsOf: "2026-11-28T12:00:00Z", SinceSeconds: 3600, UsageStatus: modelapi.UsageStatusOK,
		Aliases: []modelapi.UsageAlias{{ID: "alias/quiet", Targets: []modelapi.UsageTarget{
			{ID: "omlx/a", Order: 1, ProviderID: "omlx", Location: "local", InChain: true},
			{ID: "ollama/b:cloud", Order: 2, ProviderID: "ollama", Location: "cloud", InChain: true},
		}}},
		Models: []modelapi.UsageModel{},
	}
	got := Render(rep, 0)
	if strings.Contains(got, "%") || strings.Contains(got, "NaN") {
		t.Errorf("a zero-request alias prints a share:\n%s", got)
	}
	for _, id := range []string{"omlx/a", "ollama/b:cloud"} {
		line := lineWith(t, got, id)
		if f := strings.Fields(line); !contains(f, "-") || !contains(f, "never") {
			t.Errorf("target line %q has no - share or no never", line)
		}
	}
	if strings.Contains(got, "MODEL") || !strings.Contains(got, "no requests in the last 1h") {
		t.Errorf("an empty window does not say so:\n%s", got)
	}
}

// TestRenderUnavailableShowsChainsOnly checks a report whose usage could not
// be read prints the chains with no counts (zeros would read as "no
// traffic") and no model table: the configured half is still useful.
func TestRenderUnavailableShowsChainsOnly(t *testing.T) {
	rep := fixtureReport(t)
	rep.UsageStatus, rep.UsageReason = modelapi.UsageUnavailable, "query failed"
	got := Render(rep, 120)
	for _, a := range rep.Aliases {
		if !strings.Contains(got, a.ID) {
			t.Errorf("alias %q missing", a.ID)
		}
	}
	for _, bad := range []string{"MODEL", " req", " err", "$", "ago", "never", "list-price", "(no model group)"} {
		if strings.Contains(got, bad) {
			t.Errorf("unavailable report prints %q:\n%s", bad, got)
		}
	}
	if !strings.Contains(lineWith(t, got, "claude-sonnet-5-5"), "#1") {
		t.Errorf("chain order missing:\n%s", got)
	}
}

// TestRenderHostileIdsAreEscaped checks text from outside (a logged served
// string, a model group in VIA, a model) is spelled out through
// cli.VisibleID: a raw escape would repaint the terminal and a bidi mark
// would reorder the row's numbers.
func TestRenderHostileIdsAreEscaped(t *testing.T) {
	evil := "x\x1b[2J\u202ey"
	rep := modelapi.UsageReport{
		AsOf: "2026-11-28T12:00:00Z", SinceSeconds: 3600, UsageStatus: modelapi.UsageStatusOK,
		Aliases: []modelapi.UsageAlias{{ID: "alias/a", Requests: 1, Targets: []modelapi.UsageTarget{
			{Served: evil, Requests: 1, LastSeen: "2026-11-28T11:59:00Z"},
		}}},
		Models: []modelapi.UsageModel{{Model: evil, Via: []string{"alias/" + evil}, Requests: 1}},
	}
	got := Render(rep, 0)
	if strings.ContainsAny(got, "\x1b\u202e") {
		t.Errorf("raw control or bidi text reached the output: %q", got)
	}
	if n := strings.Count(got, `x\x1b[2J\u202ey`); n != 3 {
		t.Errorf("escaped id printed %d times, want 3:\n%s", n, got)
	}
}

// TestRenderRedirectHeader checks a renamed alias's block is headed with the
// alias it now points at, so its traffic is not read as the new alias's.
func TestRenderRedirectHeader(t *testing.T) {
	rep := modelapi.UsageReport{
		AsOf: "2026-11-28T12:00:00Z", SinceSeconds: 6 * 3600, UsageStatus: modelapi.UsageStatusOK,
		Aliases: []modelapi.UsageAlias{{ID: "alias/old", RedirectTo: "alias/new", Requests: 1, Targets: []modelapi.UsageTarget{
			{ID: "omlx/a", Order: 1, InChain: true, Requests: 1},
		}}},
		Models: []modelapi.UsageModel{},
	}
	first := strings.SplitN(Render(rep, 0), "\n", 2)[0]
	if !strings.HasPrefix(first, "alias/old -> alias/new") || !strings.HasSuffix(first, "since 6h") {
		t.Errorf("redirect header = %q", first)
	}
}

// TestRenderAmbiguousAndNotInChainRows checks the two flags: an ambiguous
// chain target keeps its order, an extra row prints ? for its order, and an
// extra row that is also ambiguous says (ambiguous), not (not in chain).
func TestRenderAmbiguousAndNotInChainRows(t *testing.T) {
	got := Render(fixtureReport(t), 0)
	if l := lineWith(t, got, "omlx/mini"); !strings.Contains(l, "#1 omlx/mini (ambiguous)") {
		t.Errorf("ambiguous chain target: %q", l)
	}
	l := lineWith(t, got, "? openai/mini")
	if !strings.Contains(l, "? openai/mini (ambiguous)") || strings.Contains(l, "not in chain") {
		t.Errorf("ambiguous extra row: %q", l)
	}
	if l := lineWith(t, got, "? openrouter/other/extra-1"); !strings.Contains(l, "(not in chain)") {
		t.Errorf("out-of-chain row: %q", l)
	}
}

// TestRenderFootnotes checks each footnote prints exactly when the row it
// explains is shown: the * note only when a marked spend is printed (a
// subscription target with no traffic prints no spend), the (no model group)
// note only with that row.
func TestRenderFootnotes(t *testing.T) {
	const star = "* list-price estimate for a subscription model, not a bill"
	const group = "(no model group) is mostly /v1/models listing and auth failures"
	base := func() modelapi.UsageReport {
		return modelapi.UsageReport{
			AsOf: "2026-11-28T12:00:00Z", SinceSeconds: 3600, UsageStatus: modelapi.UsageStatusOK,
			Aliases: []modelapi.UsageAlias{{ID: "alias/a", Targets: []modelapi.UsageTarget{
				{ID: "claude-subscription/x", Order: 1, InChain: true, Subscription: true},
			}}},
			Models: []modelapi.UsageModel{{Model: "openai/a", Via: []string{"alias/b"}, Requests: 1}},
		}
	}
	for _, c := range []struct {
		name      string
		edit      func(*modelapi.UsageReport)
		star, grp bool
	}{
		{"neither", func(*modelapi.UsageReport) {}, false, false},
		{"subscription model row", func(r *modelapi.UsageReport) { r.Models[0].Subscription = true }, true, false},
		{"subscription target with traffic", func(r *modelapi.UsageReport) {
			r.Aliases[0].Requests, r.Aliases[0].Targets[0].Requests = 1, 1
		}, true, false},
		{"no model group row", func(r *modelapi.UsageReport) {
			r.Models = append(r.Models, modelapi.UsageModel{Model: "(no model group)", Via: []string{}, Requests: 1, Errors: 1})
		}, false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			rep := base()
			c.edit(&rep)
			got := Render(rep, 0)
			if strings.Contains(got, star) != c.star {
				t.Errorf("* footnote shown = %v, want %v:\n%s", !c.star, c.star, got)
			}
			if strings.Contains(got, group) != c.grp {
				t.Errorf("(no model group) footnote shown = %v, want %v:\n%s", !c.grp, c.grp, got)
			}
		})
	}
}

// TestRenderEmptyServedNamesNone checks an extra row whose served string is
// empty is named (none), never printed as a blank name.
func TestRenderEmptyServedNamesNone(t *testing.T) {
	rep := modelapi.UsageReport{
		AsOf: "2026-11-28T12:00:00Z", SinceSeconds: 3600, UsageStatus: modelapi.UsageStatusOK,
		Aliases: []modelapi.UsageAlias{{ID: "alias/a", Requests: 1, Errors: 1, Targets: []modelapi.UsageTarget{
			{Requests: 1, Errors: 1, LastSeen: "2026-11-28T11:00:00Z"},
		}}},
		Models: []modelapi.UsageModel{},
	}
	if l := lineWith(t, Render(rep, 0), "1 req"); !strings.Contains(l, "? (none) (not in chain)") {
		t.Errorf("empty served row: %q", l)
	}
}

// TestJoinVia pins how a VIA cell is shortened: whole when it fits (or with
// no limit), else whole leading entries and ,+N for the N left out, and an
// entry is cut mid-name only when even the first with its count does not fit.
// VIA is the only text trace of a deleted alias or a mistyped group, so an
// entry must not vanish into an ellipsis while there is room for its name.
func TestJoinVia(t *testing.T) {
	three := []string{"alias/claude-haiku", "alias/open-flash", "ollama/mimo-v2.6-flash:cloud"}
	for _, c := range []struct {
		entries []string
		n       int
		want    string
	}{
		{three, 0, "alias/claude-haiku,alias/open-flash,ollama/mimo-v2.6-flash:cloud"},
		{three, 64, "alias/claude-haiku,alias/open-flash,ollama/mimo-v2.6-flash:cloud"},
		{three, 63, "alias/claude-haiku,alias/open-flash,+1"},
		{three, 38, "alias/claude-haiku,alias/open-flash,+1"},
		{three, 37, "alias/claude-haiku,+2"},
		{three, 21, "alias/claude-haiku,+2"},
		{three, 20, "alias/claude-hai…,+2"},
		{[]string{"openrouter/qwen--qwen3.8-flash"}, 30, "openrouter/qwen--qwen3.8-flash"},
		{[]string{"openrouter/qwen--qwen3.8-flash"}, 28, "openrouter/qwen--qwen3.8-fl…"},
		{[]string{}, 5, ""},
		{three, 3, "al…"},
	} {
		if got := joinVia(c.entries, c.n); got != c.want {
			t.Errorf("joinVia(%d entries, %d) = %q, want %q", len(c.entries), c.n, got, c.want)
		}
	}
}

// realShapedReport is a model table shaped like a real day's (illustrative,
// 2026-11-28): registry ids up to 32 cells, a model reached through two slot
// and pool aliases and by its own id, and a long direct-request group.
func realShapedReport() modelapi.UsageReport {
	m := func(model, id string, req int64, via ...string) modelapi.UsageModel {
		return modelapi.UsageModel{Model: model, ID: id, Via: via, Requests: req, PromptTokens: 553_300_000,
			CompletionTokens: 306_800, Spend: 111.76, LastSeen: "2026-11-28T11:58:00Z"}
	}
	rep := modelapi.UsageReport{
		AsOf: "2026-11-28T12:00:00Z", SinceSeconds: 86400, UsageStatus: modelapi.UsageStatusOK,
		Aliases: []modelapi.UsageAlias{},
		Models: []modelapi.UsageModel{
			m("anthropic/claude-sonnet-5-5", "claude-sonnet-5-5", 2625, "alias/claude-sonnet"),
			m("ollama_chat/mimo-v2.6-flash:cloud", "ollama/mimo-v2.6-flash:cloud", 321,
				"alias/claude-haiku", "alias/open-flash", "ollama/mimo-v2.6-flash:cloud"),
			m("ollama_chat/deepseek-v4.1-flash:cloud", "ollama/deepseek-v4.1-flash:cloud", 59,
				"alias/claude-haiku", "alias/open-flash", "ollama/deepseek-v4.1-flash:cloud"),
			m("openrouter/qwen/qwen3.8-flash", "openrouter/qwen--qwen3.8-flash", 33, "openrouter/qwen--qwen3.8-flash"),
			m("ollama_chat/glm-5.3-flash:cloud", "ollama/glm-5.3-flash:cloud", 26, "alias/claude-haiku", "alias/open-flash"),
		},
	}
	rep.Models[0].Subscription = true
	return rep
}

// TestRenderViaKeepsWholeEntries pins the VIA cell on a real-shaped table at
// 120 and 80 columns: no line is wider than the terminal, every model id
// prints whole, the cell keeps whole entries and counts the rest (,+N), and at
// 120 a three-entry cell keeps two of its entries. Before, VIA's budget was
// measured as if the full key column stayed on the row, so at 80 the cell was
// cut to 16 cells mid-name although the keys had moved onto lines of their own.
func TestRenderViaKeepsWholeEntries(t *testing.T) {
	rep := realShapedReport()
	for _, c := range []struct {
		width     int
		want, not []string
	}{
		{120, []string{"alias/claude-haiku,alias/open-flash,+1", "alias/claude-haiku,alias/open-flash  ", "openrouter/qwen--qwen3.8-flash  "},
			[]string{"…"}},
		// The one entry cut mid-name: a lone group wider than the budget.
		{80, []string{"alias/claude-haiku,+2", "alias/claude-haiku,+1", "alias/claude-sonnet  ", "openrouter/qwen--qwen3.8-fl…"},
			[]string{"alias/claude-h…", "alias/claude-so…"}},
	} {
		got := Render(rep, c.width)
		for _, line := range strings.Split(got, "\n") {
			if n := utf8.RuneCountInString(line); n > c.width {
				t.Errorf("width %d: line of %d cells: %q", c.width, n, line)
			}
		}
		for _, m := range rep.Models {
			if !strings.Contains(got, m.ID+"\n") && !strings.Contains(got, m.ID+" ") {
				t.Errorf("width %d: model id %q is not printed whole:\n%s", c.width, m.ID, got)
			}
		}
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("width %d: no %q in:\n%s", c.width, w, got)
			}
		}
		for _, w := range c.not {
			if strings.Contains(got, w) {
				t.Errorf("width %d: %q printed:\n%s", c.width, w, got)
			}
		}
	}
}

// TestRenderModelNamesTheRegistryID pins the MODEL cell: the registry id when
// the row has one, the name the alias blocks print for the same model, and
// the logged route string otherwise (it stays in --json either way).
func TestRenderModelNamesTheRegistryID(t *testing.T) {
	rep := modelapi.UsageReport{
		AsOf: "2026-11-28T12:00:00Z", SinceSeconds: 3600, UsageStatus: modelapi.UsageStatusOK,
		Aliases: []modelapi.UsageAlias{},
		Models: []modelapi.UsageModel{
			{Model: "ollama_chat/glm-5.3-flash:cloud", ID: "ollama/glm-5.3-flash:cloud", Via: []string{"alias/a"}, Requests: 2},
			{Model: "openai/mini", Via: []string{"alias/fast"}, Requests: 1},
		},
	}
	got := Render(rep, 0)
	if !strings.HasPrefix(lineWith(t, got, "alias/a"), "ollama/glm-5.3-flash:cloud ") || strings.Contains(got, "ollama_chat/") {
		t.Errorf("a row with an id prints its route string:\n%s", got)
	}
	if !strings.HasPrefix(lineWith(t, got, "alias/fast"), "openai/mini ") {
		t.Errorf("a row with no id does not print its logged string:\n%s", got)
	}
}

// TestProblem pins the one error line both usage commands end with: nil for
// an answered report, the caller's detail for not_configured (the report
// carries no reason for it; an empty detail still says what is missing), the
// report's reason for unavailable, and every text spelled out through
// cli.VisibleID so a reason cannot repaint the terminal.
func TestProblem(t *testing.T) {
	rep := func(status, reason string) modelapi.UsageReport {
		return modelapi.UsageReport{UsageStatus: status, UsageReason: reason}
	}
	if err := Problem(rep(modelapi.UsageStatusOK, ""), "x"); err != nil {
		t.Errorf("ok report: %v, want nil", err)
	}
	for _, c := range []struct {
		rep    modelapi.UsageReport
		detail string
		want   string
	}{
		{rep(modelapi.UsageNotConfigured, ""), "config.yaml does not exist (set WT_LITELLM_DATABASE_URL)",
			"usage not configured: config.yaml does not exist (set WT_LITELLM_DATABASE_URL)"},
		{rep(modelapi.UsageNotConfigured, ""), "", "usage not configured: no LiteLLM database is named"},
		{rep(modelapi.UsageUnavailable, "the spend query failed: psql exited 2"), "ignored",
			"usage unavailable: the spend query failed: psql exited 2"},
		{rep(modelapi.UsageUnavailable, "bad\x1b[2J"), "", `usage unavailable: bad\x1b[2J`},
		{rep(modelapi.UsageUnavailable, ""), "", "usage unavailable: no reason given"},
		{rep(modelapi.UsageNotConfigured, ""), "bad\u202e", "usage not configured: bad\\u202e"},
	} {
		err := Problem(c.rep, c.detail)
		if err == nil || err.Error() != c.want {
			t.Errorf("Problem(%q, %q) = %v, want %q", c.rep.UsageStatus, c.detail, err, c.want)
		}
	}
}

// lineWith is the one line of out containing s.
func lineWith(t *testing.T, out, s string) string {
	t.Helper()
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, s) {
			return l
		}
	}
	t.Fatalf("no line contains %q:\n%s", s, out)
	return ""
}

func contains(fields []string, s string) bool {
	for _, f := range fields {
		if f == s {
			return true
		}
	}
	return false
}
