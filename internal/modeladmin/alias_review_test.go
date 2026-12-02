package modeladmin

import (
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/identity"
	"github.com/ohanaverse/local-ai-setup/wt/internal/scores"
	"github.com/ohanaverse/local-ai-setup/wt/internal/windows"
)

// TestScoreCell pins the tier cell: the scorer's own Display, verbatim, only
// when the row matched the catalog and the file scored it; a listed-only
// entry ("-") and an unmatched row both read "-". If a matched row without a
// score showed its Display, the screen would claim a tier nobody assigned.
func TestScoreCell(t *testing.T) {
	cases := map[string]struct {
		j    scores.Joined
		want string
	}{
		"matched and scored": {scores.Joined{Matched: true, Scored: true, Entry: scores.Entry{Display: "S44"}}, "S44"},
		"matched, listed":    {scores.Joined{Matched: true, Scored: true, Entry: scores.Entry{Display: "-"}}, "-"},
		"matched, no entry":  {scores.Joined{Matched: true, Entry: scores.Entry{Display: "S44"}}, "-"},
		"unmatched":          {scores.Joined{Scored: true, Entry: scores.Entry{Display: "S44"}}, "-"},
		"zero":               {scores.Joined{}, "-"},
	}
	for name, tc := range cases {
		if got := ScoreCell(tc.j); got != tc.want {
			t.Errorf("%s: ScoreCell = %q, want %q", name, got, tc.want)
		}
	}
}

const reviewRegistry = `
[[providers]]
id = "openrouter"
name = "OpenRouter"
location = "cloud"

[providers.auth]
type = "api_key"
secret_ref = "OPENROUTER_API_KEY"
base_url = "https://openrouter.ai/api/v1"

[[models]]
id = "openrouter/flat"
family = "f"
provider_id = "openrouter"
model_name = "org/flat"
tags = []
context_window = 262144
pricing_updated_at = "2026-11-20T10:00:00Z"

[models.cost]
input_price_per_million = 1.5
cache_price_per_million = 0.15
output_price_per_million = 6

[[models]]
id = "openrouter/timed"
family = "f"
provider_id = "openrouter"
model_name = "org/timed"
tags = []
context_window = 262144

[models.cost]
input_price_per_million = 2
output_price_per_million = 8

[[models.cost.time_prices]]
timezone = "UTC"
output_price_per_million = 4
windows = [{ days = ["sat", "sun"], start = "00:00", end = "24:00" }]

[[models]]
id = "openrouter/nowindow"
family = "f"
provider_id = "openrouter"
model_name = "org/nowindow"
tags = []

[[models]]
id = "openrouter/small"
family = "f"
provider_id = "openrouter"
model_name = "org/small"
tags = []
context_window = 131072

[[models]]
id = "openrouter/monthly"
family = "f"
provider_id = "openrouter"
model_name = "org/monthly"
tags = []
context_window = 262144

[models.cost]
subscription_price = 20
subscription_period = "month"

[[aliases]]
id = "alias/main"
targets = [
    { model = "openrouter/small", order = 3 },
    { model = "openrouter/flat", order = 1 },
    { model = "openrouter/timed", order = 2 },
    { model = "openrouter/nowindow" },
    { model = "openrouter/monthly", order = 5 },
]
context_window = 262144

[[aliases]]
id = "alias/old"
redirect_to = "alias/main"
`

// stubJoiner scores every row "S44"/standard/high, as a loaded scoring file
// would, without reading one.
func stubJoiner(providerID, modelName string) scores.Joined {
	return scores.Joined{Matched: true, Scored: true, Entry: scores.Entry{Display: "S44", Label: "standard", Confidence: "high"}}
}

// TestTargetReviewsFillsScoresPricesAndWindows pins the review row: the
// alias's targets lowest order first (a target without an order takes its
// position), the tier from the joiner, the flat prices and the pricing stamp,
// a time_prices model marked TimePriced, a subscription model's price, the
// default window marked as a default, and BelowAlias for a target whose window
// is under the alias's. If a field came from the wrong place the review would
// show a price or window the operator cannot trust when deciding on a target.
func TestTargetReviewsFillsScoresPricesAndWindows(t *testing.T) {
	scratchRegistry(t, reviewRegistry)
	cfg := loadCfg(t)
	rows := TargetReviews(cfg, "alias/main", stubJoiner)
	var got []string
	for _, r := range rows {
		got = append(got, r.Model)
	}
	want := []string{"openrouter/flat", "openrouter/timed", "openrouter/small", "openrouter/nowindow", "openrouter/monthly"}
	if len(got) != len(want) {
		t.Fatalf("models = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("models = %v, want %v", got, want)
		}
	}
	by := map[string]TargetReview{}
	for _, r := range rows {
		by[r.Model] = r
	}

	flat := by["openrouter/flat"]
	if !flat.Known || flat.Order != 1 || flat.Score != "S44" || flat.Label != "standard" || flat.Confidence != "high" {
		t.Errorf("flat = %+v", flat)
	}
	if flat.Input == nil || *flat.Input != 1.5 || flat.Cache == nil || *flat.Cache != 0.15 || flat.Output == nil || *flat.Output != 6 || flat.Subscription != nil {
		t.Errorf("flat prices = %+v", flat)
	}
	if !flat.HasPricedAt || !flat.PricedAt.Equal(time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)) || flat.TimePriced {
		t.Errorf("flat stamp = %v %v timePriced %v", flat.PricedAt, flat.HasPricedAt, flat.TimePriced)
	}
	if flat.Window.Tokens != 262144 || flat.Window.Source != windows.SourceSet || flat.BelowAlias {
		t.Errorf("flat window = %+v below %v", flat.Window, flat.BelowAlias)
	}

	timed := by["openrouter/timed"]
	if !timed.TimePriced || timed.Order != 2 || timed.Input == nil || *timed.Input != 2 || timed.Cache != nil || timed.HasPricedAt {
		t.Errorf("timed = %+v", timed)
	}

	small := by["openrouter/small"]
	if small.Window.Tokens != 131072 || !small.BelowAlias || small.Order != 3 {
		t.Errorf("small = %+v", small)
	}

	nw := by["openrouter/nowindow"]
	if nw.Window.Source != windows.SourceDefault || nw.Window.Tokens != windows.DefaultFloor || nw.Order != 4 || nw.BelowAlias {
		t.Errorf("nowindow = %+v", nw)
	}
	if nw.Input != nil || nw.Output != nil || nw.Subscription != nil {
		t.Errorf("nowindow stated a price: %+v", nw)
	}

	monthly := by["openrouter/monthly"]
	if monthly.Subscription == nil || *monthly.Subscription != 20 || monthly.SubscriptionPeriod != "month" || monthly.Order != 5 {
		t.Errorf("monthly = %+v", monthly)
	}
	if flat.SubscriptionPeriod != "" {
		t.Errorf("a flat-priced model carries a subscription period: %+v", flat)
	}
}

// TestTargetReviewsGivesNoAssessmentToAListedOnlyEntry pins that a scores
// entry that is only listed (display "-") shows no label and no confidence:
// the TIER cell reads "-", and the scorer's "unrated"/"none" assessment
// parses with such an entry, so copying it would put a confidence next to a
// tier that says the model is not scored (the catalog's wireScore withholds it
// the same way).
func TestTargetReviewsGivesNoAssessmentToAListedOnlyEntry(t *testing.T) {
	scratchRegistry(t, reviewRegistry)
	cfg := loadCfg(t)
	listed := func(providerID, modelName string) scores.Joined {
		return scores.Joined{Matched: true, Scored: true, Entry: scores.Entry{Display: "-", Label: "unrated", Confidence: "none"}}
	}
	for _, r := range TargetReviews(cfg, "alias/main", listed) {
		if r.Score != "-" || r.Label != "" || r.Confidence != "" {
			t.Errorf("%s: score %q label %q confidence %q, want a bare \"-\"", r.Model, r.Score, r.Label, r.Confidence)
		}
	}
}

// TestTargetReviewsToleratesMissingEverything pins the read-only layer's
// tolerance: a nil joiner scores nothing, a target the registry has no model
// for is Known false with nothing else but the "-" tier, a model with no price
// states none, and an alias that does not exist has no rows. None may panic,
// because the screen draws this on every frame of a registry the operator is
// still repairing.
func TestTargetReviewsToleratesMissingEverything(t *testing.T) {
	scratchRegistry(t, reviewRegistry+`
[[aliases]]
id = "alias/ghost"
targets = [
    { model = "openrouter/gone", order = 1 },
    { model = "openrouter/nowindow", order = 2 },
]
`)
	cfg := loadCfg(t)
	rows := TargetReviews(cfg, "alias/ghost", nil)
	if len(rows) != 2 {
		t.Fatalf("rows = %+v", rows)
	}
	if want := (TargetReview{Order: 1, Model: "openrouter/gone", Score: "-"}); rows[0] != want {
		t.Errorf("unknown = %+v, want %+v", rows[0], want)
	}
	if r := rows[1]; !r.Known || r.Score != "-" || r.Label != "" || r.Confidence != "" || r.Input != nil || r.Output != nil {
		t.Errorf("known, unscored = %+v", r)
	}
	if rows := TargetReviews(cfg, "alias/none", stubJoiner); len(rows) != 0 {
		t.Errorf("a missing alias gave rows: %+v", rows)
	}
}

// TestTargetReviewsResolvesARedirect pins that a redirect alias reviews its
// target alias's targets, as AliasViews does, and compares each window with
// the window the redirect carries. If it read the redirect's own (empty)
// target list the screen would show nothing for an alias still in use.
func TestTargetReviewsResolvesARedirect(t *testing.T) {
	scratchRegistry(t, reviewRegistry)
	cfg := loadCfg(t)
	via, direct := TargetReviews(cfg, "alias/old", stubJoiner), TargetReviews(cfg, "alias/main", stubJoiner)
	if len(via) != 5 || len(via) != len(direct) {
		t.Fatalf("redirect rows = %d, direct %d", len(via), len(direct))
	}
	for i := range via {
		if via[i].Model != direct[i].Model || via[i].BelowAlias != direct[i].BelowAlias || via[i].Order != direct[i].Order {
			t.Errorf("row %d: via %+v, direct %+v", i, via[i], direct[i])
		}
	}
}

// TestTargetReviewsGatesTheAssessmentOnAMatchedScoredRow pins the other two
// halves of the Label/Confidence gate (the listed-only entry is the third):
// a row the catalog did not match and a matched row the file did not score
// carry no label and no confidence even when the joiner hands back an entry
// that has them, so the review never puts an assessment beside a "-" tier.
func TestTargetReviewsGatesTheAssessmentOnAMatchedScoredRow(t *testing.T) {
	scratchRegistry(t, reviewRegistry)
	cfg := loadCfg(t)
	entry := scores.Entry{Display: "S44", Label: "standard", Confidence: "high"}
	for name, joined := range map[string]scores.Joined{
		"unmatched":           {Scored: true, Entry: entry},
		"matched, not scored": {Matched: true, Entry: entry},
	} {
		j := func(string, string) scores.Joined { return joined }
		rows := TargetReviews(cfg, "alias/main", j)
		if len(rows) == 0 {
			t.Fatalf("%s: no rows", name)
		}
		for _, r := range rows {
			if r.Score != "-" || r.Label != "" || r.Confidence != "" {
				t.Errorf("%s: %s: score %q label %q confidence %q, want a bare \"-\"", name, r.Model, r.Score, r.Label, r.Confidence)
			}
		}
	}
}

// TestTargetReviewsOfARedirectToAMissingAlias pins that a redirect whose
// target alias is gone gives no rows and does not panic: the screen draws
// this on every frame of a registry the operator may be repairing, and there
// are no targets to review.
func TestTargetReviewsOfARedirectToAMissingAlias(t *testing.T) {
	scratchRegistry(t, reviewRegistry+`
[[aliases]]
id = "alias/dangling"
redirect_to = "alias/gone"
`)
	cfg := loadCfg(t)
	if _, ok := cfg.AliasByID("alias/dangling"); !ok {
		t.Fatal("the registry did not load alias/dangling; the case proves nothing")
	}
	if rows := TargetReviews(cfg, "alias/dangling", stubJoiner); len(rows) != 0 {
		t.Errorf("rows = %+v, want none", rows)
	}
}

// TestTargetReviewsCarriesTheIdentity pins the identity keys `alias show`
// prints (#806): a row the catalog matches carries its identity_name and
// identity_family whether or not the scores file scored it, and an unmatched
// row carries neither. The registry's own family is never used: it is not
// the identity's.
func TestTargetReviewsCarriesTheIdentity(t *testing.T) {
	scratchRegistry(t, reviewRegistry)
	cfg := loadCfg(t)
	join := func(providerID, modelName string) scores.Joined {
		switch modelName {
		case "org/flat":
			return scores.Joined{Matched: true, Identity: identity.Entry{Name: "flat-1", Family: "flat"}, Scored: true, Entry: scores.Entry{Display: "S44"}}
		case "org/timed":
			return scores.Joined{Matched: true, Identity: identity.Entry{Name: "timed-1", Family: "timed"}}
		}
		return scores.Joined{}
	}
	by := map[string]TargetReview{}
	for _, r := range TargetReviews(cfg, "alias/main", join) {
		by[r.Model] = r
	}
	if r := by["openrouter/flat"]; r.IdentityName != "flat-1" || r.IdentityFamily != "flat" {
		t.Errorf("flat = %q %q", r.IdentityName, r.IdentityFamily)
	}
	if r := by["openrouter/timed"]; r.IdentityName != "timed-1" || r.IdentityFamily != "timed" || r.Score != "-" {
		t.Errorf("timed = %q %q %q", r.IdentityName, r.IdentityFamily, r.Score)
	}
	if r := by["openrouter/small"]; r.IdentityName != "" || r.IdentityFamily != "" {
		t.Errorf("unmatched small = %q %q", r.IdentityName, r.IdentityFamily)
	}
}
