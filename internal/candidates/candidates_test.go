package candidates

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/scores"
	"github.com/ohanaverse/local-ai-setup/wt/internal/scorestest"
)

func f(v float64) *float64 { return &v }

func model(provider, name string, out *float64) config.Model {
	return config.Model{
		ID: provider + "/" + name, Family: "x", ProviderID: provider, ModelName: name,
		Location: config.LocationCloud, Cost: config.ModelCost{OutputPricePerMillion: out},
	}
}

// rowsOf builds a real identity catalog and scores file holding one identity
// per row (scorestest.ForRows) and returns the joiner Rank reads.
func rowsOf(t *testing.T, rows ...scorestest.Row) scores.Joiner {
	t.Helper()
	return scorestest.ForRows(t, rows...).Join
}

// row is one registry row for rowsOf, written "provider/model" (split at the
// first slash), with the scorer's entry e.
func row(id string, e scores.Entry) scorestest.Row {
	provider, name, _ := strings.Cut(id, "/")
	return scorestest.Row{Provider: provider, Model: name, Entry: e}
}

// scored is a rated entry with a sort, whose open weights and tool call the
// caller states (tool call known).
func scored(display string, sort float64, open, tool bool) scores.Entry {
	e := scorestest.Scored(display, sort)
	e.OpenWeights, e.ToolCall, e.HasToolCall = open, tool, true
	return e
}

// noSortJoin is a real read of the scores file given (scores.Parse) over a
// real identity catalog with one identity per row (placeholder entries), for
// the entries scorestest.Build cannot build: a scored entry with no usable
// sort costs the parser's "no usable sort" note, which Build fails the test
// on. Ruling P2 keeps such an entry: display, no score_sort.
func noSortJoin(t *testing.T, file string, rows ...scorestest.Row) scores.Joiner {
	t.Helper()
	cat := scorestest.ForRows(t, rows...).Catalog
	return scores.NewJoiner(cat, scores.Parse([]byte(file), cat).Index)
}

func ids(cs []Candidate) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.ID)
	}
	return out
}

// TestRankOrdersOpenThenScoreThenPrice pins Rank's whole ordering — open
// weights first, then the raw sort descending (no score last), then output
// price ascending (no price last), then id — because the skill reads the top
// of this list as its proposals. Two entries whose sorts round to the same
// display still order by the raw sort.
func TestRankOrdersOpenThenScoreThenPrice(t *testing.T) {
	none := scorestest.Dash()
	none.OpenWeights, none.ToolCall, none.HasToolCall = true, true, true
	join := rowsOf(t,
		row("openrouter/closed-hi", scored("D60", 60, false, true)),
		row("openrouter/open-lo", scored("Q30", 30, true, true)),
		row("openrouter/open-hi-dear", scored("S50", 50, true, true)),
		row("openrouter/open-hi-cheap", scored("S50", 50, true, true)),
		row("openrouter/open-hi-noprice", scored("S50", 50, true, true)),
		row("openrouter/open-none", none),
		row("openrouter/open-fine-a", scored("S50", 50.2, true, true)),
		row("openrouter/open-fine-b", scored("S50", 50.1, true, true)),
	)
	models := []config.Model{
		model("openrouter", "closed-hi", f(1)), model("openrouter", "open-lo", f(1)),
		model("openrouter", "open-hi-dear", f(5)), model("openrouter", "open-hi-cheap", f(2)),
		model("openrouter", "open-hi-noprice", nil), model("openrouter", "open-none", f(1)),
		model("openrouter", "open-fine-b", f(9)), model("openrouter", "open-fine-a", f(9)),
	}
	got := ids(Rank(models, join, Query{}))
	want := []string{"openrouter/open-fine-a", "openrouter/open-fine-b",
		"openrouter/open-hi-cheap", "openrouter/open-hi-dear", "openrouter/open-hi-noprice",
		"openrouter/open-lo", "openrouter/open-none", "openrouter/closed-hi"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order = %v\nwant    %v", got, want)
	}
	if got := ids(Rank(models, join, Query{OpenOnly: true})); len(got) != 7 {
		t.Errorf("OpenOnly = %v", got)
	}
}

// TestRankExcludesToolCallFalse checks that a model the scores file says
// cannot call tools is left out entirely: an agent slot needs tool calling,
// so proposing it would waste the user's time.
func TestRankExcludesToolCallFalse(t *testing.T) {
	join := rowsOf(t, row("p/no", scored("D50", 50, false, false)), row("p/yes", scored("D50", 50, false, true)))
	got := ids(Rank([]config.Model{model("p", "no", nil), model("p", "yes", nil)}, join, Query{}))
	if !reflect.DeepEqual(got, []string{"p/yes"}) {
		t.Errorf("got %v", got)
	}
}

// TestRankFlagsUnknownToolCall checks that a model with no tool_call key is
// listed with a flag rather than hidden: "unknown" must stay visible so the
// skill can name it and offer research or a smoke test. A low confidence is
// flagged too, first.
func TestRankFlagsUnknownToolCall(t *testing.T) {
	e := scorestest.Scored("D50", 50)
	e.Confidence = "low"
	got := Rank([]config.Model{model("p", "m", nil)}, rowsOf(t, row("p/m", e)), Query{})
	want := []string{"low-confidence", "tool_call unknown"}
	if len(got) != 1 || !reflect.DeepEqual(got[0].Flags, want) {
		t.Errorf("got %+v", got)
	}
}

// TestRankDashEntryCarriesNoConfidence checks that a listed-but-unscored "-"
// entry gives no confidence and so no low-confidence flag: the flag belongs to
// a displayed score, as on the model list.
func TestRankDashEntryCarriesNoConfidence(t *testing.T) {
	e := scorestest.Dash()
	e.Confidence = "low"
	got := Rank([]config.Model{model("p", "m", nil)}, rowsOf(t, row("p/m", e)), Query{})
	if len(got) != 1 || got[0].Confidence != "" || got[0].ScoreDisplay != "" {
		t.Fatalf("got %+v", got)
	}
	for _, f := range got[0].Flags {
		if f == "low-confidence" {
			t.Errorf("flags %v hold low-confidence on a dash entry", got[0].Flags)
		}
	}
}

// TestRankMissingScoresLeavesAllUnratedWithFlag checks the no-scores path (a
// nil Joiner): every real model is still listed, flagged unrated, with
// profile/ and claude/ pseudo-ids and embeddings with no entry skipped — a
// missing file degrades the ranking, never the command.
func TestRankMissingScoresLeavesAllUnratedWithFlag(t *testing.T) {
	models := []config.Model{model("p", "b", nil), model("p", "a", nil),
		{ID: "profile/x"}, {ID: "claude/y"}, {ID: "p/text-embed-1", ProviderID: "p", ModelName: "text-embed-1"}}
	got := Rank(models, nil, Query{})
	if !reflect.DeepEqual(ids(got), []string{"p/a", "p/b"}) {
		t.Fatalf("got %v", ids(got))
	}
	for _, c := range got {
		if c.Rated || c.HasScore || c.Flags[0] != "unrated" {
			t.Errorf("%+v", c)
		}
	}
}

// TestRankSubscriptionFlag checks that a subscription-priced model keeps
// both its per-token price and its subscription flag, so the skill can say
// the two are not comparable instead of comparing them.
func TestRankSubscriptionFlag(t *testing.T) {
	m := model("p", "sub", f(3))
	m.Cost.SubscriptionPrice = f(20)
	m.Cost.SubscriptionPeriod = "month"
	got := Rank([]config.Model{m}, rowsOf(t, row("p/sub", scored("D50", 50, false, true))), Query{})
	if len(got) != 1 || !reflect.DeepEqual(got[0].Flags, []string{"subscription"}) ||
		got[0].Subscription == nil || *got[0].Subscription != 20 || got[0].SubscriptionPeriod != "month" ||
		got[0].OutputPerMillion == nil || *got[0].OutputPerMillion != 3 {
		t.Errorf("got %+v", got)
	}
}

// TestRankProvidersFilter checks that --provider narrows the ranking by
// provider id, which is how the skill scopes a twin pair to two providers.
func TestRankProvidersFilter(t *testing.T) {
	join := rowsOf(t, row("a/m", scored("D50", 50, false, true)), row("b/m", scored("D50", 50, false, true)))
	got := ids(Rank([]config.Model{model("a", "m", nil), model("b", "m", nil)}, join, Query{Providers: []string{"b"}}))
	if !reflect.DeepEqual(got, []string{"b/m"}) {
		t.Errorf("got %v", got)
	}
}

// TestRankNearPerProvider checks --near: the rated models nearest in score
// to the reference, per provider (nearest first, capped at PerProvider),
// with the reference itself, unscored and unrated models left out — and an
// unknown or unscored reference yields an empty list, not an error. The
// reference itself may be unrated as long as it has a score: the question is
// "what scores like this", not "is this rated".
func TestRankNearPerProvider(t *testing.T) {
	nearRated := scored("S45", 44.8, false, true)
	nearUnrated := scorestest.Scored("q9", 44.8)
	nearUnrated.Rated = false
	unratedNeighbour := scorestest.Scored("q9", 44.9)
	unratedNeighbour.Rated = false
	build := func(near scores.Entry) ([]config.Model, scores.Joiner) {
		rows := []scorestest.Row{row("ollama/near", near), row("ollama/u", unratedNeighbour), row("ollama/dash", scorestest.Dash())}
		models := []config.Model{model("ollama", "near", nil), model("ollama", "u", nil), model("ollama", "dash", nil)}
		sorts := map[string]float64{"a": 40, "b": 45, "c": 50, "d": 44, "e": 60}
		for _, p := range []string{"ollama", "openrouter"} {
			for _, n := range []string{"a", "b", "c", "d", "e"} {
				rows = append(rows, row(p+"/"+n, scored("S", sorts[n], false, true)))
				models = append(models, model(p, n, nil))
			}
		}
		// unscored model must never appear
		models = append(models, model("ollama", "zz", nil))
		return models, rowsOf(t, rows...)
	}
	want := []string{"ollama/b", "ollama/d", "ollama/a", "openrouter/b", "openrouter/d", "openrouter/a"}
	for name, near := range map[string]scores.Entry{"rated": nearRated, "unrated but scored": nearUnrated} {
		models, join := build(near)
		if got := ids(Rank(models, join, Query{Near: "ollama/near"})); !reflect.DeepEqual(got, want) {
			t.Errorf("%s reference: got %v\nwant %v", name, got, want)
		}
	}
	models, join := build(nearRated)
	for _, ref := range []string{"ollama/zz", "ollama/dash", "nope/x"} {
		if got := Rank(models, join, Query{Near: ref}); len(got) != 0 {
			t.Errorf("near %s: %v", ref, ids(got))
		}
	}
}

// TestRankContextIsTheRegistryWindowNotTheCeiling pins that a candidate's
// context is the window the registry says the model serves, never the
// scorer's context_ceiling hint: proposing a model for a slot by a window it
// does not serve would make the agent overrun it.
func TestRankContextIsTheRegistryWindowNotTheCeiling(t *testing.T) {
	e := scored("S50", 50, false, true)
	e.ContextCeiling = 1_000_000
	withWindow := model("p", "w", nil)
	withWindow.ContextWindow = 64000
	got := Rank([]config.Model{withWindow, model("p", "none", nil)}, rowsOf(t, row("p/w", e), row("p/none", e)), Query{})
	ctx := map[string]int{}
	for _, c := range got {
		ctx[c.ID] = c.Context
	}
	if ctx["p/w"] != 64000 || ctx["p/none"] != 0 || len(got) != 2 {
		t.Errorf("contexts = %v, want p/w 64000 and p/none 0", ctx)
	}
}

// TestRankCarriesLabelDisplayAndRawScore pins the three score fields a
// candidate carries: the scorer's label, its display text, and the raw sort
// (not the rounded display), since a client prints the first two and orders
// by the third.
func TestRankCarriesLabelDisplayAndRawScore(t *testing.T) {
	e := scorestest.Scored("S39", 39.4)
	e.Label = "standard"
	got := Rank([]config.Model{model("p", "m", nil)}, rowsOf(t, row("p/m", e)), Query{})
	if len(got) != 1 {
		t.Fatalf("got %+v", got)
	}
	c := got[0]
	if c.Label != "standard" || c.ScoreDisplay != "S39" || c.Score != 39.4 || !c.HasScore || !c.Rated {
		t.Errorf("got %+v", c)
	}
}

// TestRankDashEntryIsListedUnscored pins that a "-" entry (the scorer lists
// the model but gives no score) keeps the model listed — even one whose name
// looks like an embedding, since the scorer has an entry for it — with no
// score, no label or display, and the unrated flag.
func TestRankDashEntryIsListedUnscored(t *testing.T) {
	e := scorestest.Dash()
	e.Label = "embedding"
	got := Rank([]config.Model{model("p", "text-embed-1", nil)}, rowsOf(t, row("p/text-embed-1", e)), Query{})
	if len(got) != 1 {
		t.Fatalf("got %v, want p/text-embed-1 listed", ids(got))
	}
	c := got[0]
	if c.HasScore || c.Rated || !slices.Contains(c.Flags, "unrated") || c.Label != "" || c.ScoreDisplay != "" {
		t.Errorf("got %+v", c)
	}
}

// TestRankKeptDisplayWithoutSortIsListedUnsorted pins Ruling P2 on the
// ranking: an entry with a display but no usable sort keeps its model listed
// — rated, with its label and display on the candidate, but HasScore false —
// so it sorts after every scored row instead of by a sort it has not got, and
// the skill still sees it rather than the row vanishing from the proposals.
func TestRankKeptDisplayWithoutSortIsListedUnsorted(t *testing.T) {
	join := noSortJoin(t, `schema = 1
scorer = "test"
generated_at = "2026-11-29T12:00:00Z"

[[models]]
identity_name = "p-scored"
display = "S50"
sort = 50

[[models]]
identity_name = "p-nosort"
display = "S44"

[models.assessment]
label = "quick"
`, row("p/scored", scorestest.Scored("S1", 1)), row("p/nosort", scorestest.Scored("S1", 1)))
	got := Rank([]config.Model{model("p", "nosort", nil), model("p", "scored", nil)}, join, Query{})
	if !reflect.DeepEqual(ids(got), []string{"p/scored", "p/nosort"}) {
		t.Fatalf("order = %v, want the scored row first and the kept no-sort row after it", ids(got))
	}
	if !got[0].HasScore {
		t.Errorf("scored candidate = %+v, want HasScore", got[0])
	}
	ns := got[1]
	if ns.HasScore || !ns.Rated || ns.ScoreDisplay != "S44" || ns.Label != "quick" {
		t.Errorf("no-sort candidate = %+v, want it kept, rated, with its label and display and no score", ns)
	}
}

// TestRankNearRefNeedsAUsableSort pins --near against a reference the scorer
// kept without a sort: nearest() needs ref.HasScore, so the answer is the
// empty one an unscored reference gives, never a ranking by a sort the
// reference has not got. The kept row is never a neighbour either: every
// neighbour needs HasScore and Rated, not the display alone.
func TestRankNearRefNeedsAUsableSort(t *testing.T) {
	join := noSortJoin(t, `schema = 1
scorer = "test"
generated_at = "2026-11-29T12:00:00Z"

[[models]]
identity_name = "p-ref"
display = "S50"
sort = 50

[[models]]
identity_name = "p-close"
display = "S45"
sort = 45

[[models]]
identity_name = "p-nosort"
display = "S44"
`,
		row("p/ref", scorestest.Scored("S1", 1)),
		row("p/close", scorestest.Scored("S1", 1)),
		row("p/nosort", scorestest.Scored("S1", 1)))
	models := []config.Model{model("p", "ref", nil), model("p", "close", nil), model("p", "nosort", nil)}
	if got := Rank(models, join, Query{Near: "p/nosort"}); len(got) != 0 {
		t.Errorf("near the kept no-sort row = %v, want empty", ids(got))
	}
	if got := Rank(models, join, Query{Near: "p/ref"}); !reflect.DeepEqual(ids(got), []string{"p/close"}) {
		t.Errorf("near the scored row = %v, want only the other scored rated row", ids(got))
	}
}

// TestRankMatchedButUnscoredEmbeddingIsDropped pins that the embedding drop
// is about the scores file, not the catalog: a row the catalog knows but the
// scorer has no entry for is dropped when it looks like an embedding, and
// listed unrated with tool_call unknown otherwise.
func TestRankMatchedButUnscoredEmbeddingIsDropped(t *testing.T) {
	join := rowsOf(t,
		scorestest.Row{Provider: "p", Model: "text-embed-1", NoEntry: true},
		scorestest.Row{Provider: "p", Model: "plain", NoEntry: true},
		row("p/other", scorestest.Scored("S50", 50)),
	)
	got := Rank([]config.Model{model("p", "text-embed-1", nil), model("p", "plain", nil)}, join, Query{})
	if len(got) != 1 || got[0].ID != "p/plain" {
		t.Fatalf("got %v, want only p/plain", ids(got))
	}
	if want := []string{"unrated", "tool_call unknown"}; !reflect.DeepEqual(got[0].Flags, want) {
		t.Errorf("flags = %v, want %v", got[0].Flags, want)
	}
}

// TestRankOpenOnlyNeedsAnEntryThatSaysOpen pins that --open-only keeps only
// a model whose scores entry says open weights: a row with no entry (whose
// weights nobody has stated) and an entry saying closed are both left out.
func TestRankOpenOnlyNeedsAnEntryThatSaysOpen(t *testing.T) {
	join := rowsOf(t,
		scorestest.Row{Provider: "p", Model: "noentry", NoEntry: true},
		row("p/closed", scored("S50", 50, false, true)),
		row("p/open", scored("S50", 50, true, true)),
	)
	models := []config.Model{model("p", "noentry", nil), model("p", "closed", nil), model("p", "open", nil), model("p", "unmatched", nil)}
	if got := ids(Rank(models, join, Query{OpenOnly: true})); !reflect.DeepEqual(got, []string{"p/open"}) {
		t.Errorf("OpenOnly = %v, want [p/open]", got)
	}
}
