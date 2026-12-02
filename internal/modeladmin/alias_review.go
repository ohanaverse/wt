package modeladmin

import (
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/scores"
	"github.com/ohanaverse/local-ai-setup/wt/internal/windows"
)

// The read-only half of the Aliases tab's review screen: one row per target
// of an alias with the tier, the prices and the window the operator weighs
// when ordering or replacing a target. Pure over the loaded registry and the
// joiner the caller supplies: nothing here reads a file or dials a server.

// ScoreCell is the tier cell for one joined row: the scorer's own Display,
// verbatim, when the identity catalog knows the row and the scoring file
// scored it, else "-".
func ScoreCell(j scores.Joined) string {
	if j.Matched && j.Scored {
		return j.Entry.Display
	}
	return "-"
}

// TargetReview is one target of an alias as the review screen shows it. Text
// from the registry is raw: whoever draws it passes it through visible().
type TargetReview struct {
	// Order is the target's order, its 1-based position when the registry
	// states none.
	Order int
	Model string
	// Known is false for a target the registry has no model for; every other
	// field but Score ("-") is then zero.
	Known bool
	// IdentityName and IdentityFamily are the identity catalog's entry for
	// the row (the joiner's), "" when the catalog does not match it.
	IdentityName, IdentityFamily string
	// Score is ScoreCell; Label and Confidence are set only when the row
	// matched and its entry is scored (not a listed-only "-" entry, which
	// parses with an "unrated"/"none" assessment the TIER cell contradicts).
	Score, Label, Confidence string
	// Input, Cache, Output and Subscription are the model's own flat prices
	// (per million tokens; the subscription price per its period), nil when
	// the registry states none. TimePriced says a time_prices row also
	// applies at some hours.
	Input, Cache, Output, Subscription *float64
	TimePriced                         bool
	// SubscriptionPeriod is the registry's subscription_period ("month" or
	// "year"), "" when the model states none.
	SubscriptionPeriod string
	// PricedAt is the registry's pricing_updated_at, when HasPricedAt.
	PricedAt    time.Time
	HasPricedAt bool
	// Window is the model's window (SourceDefault when it states none);
	// BelowAlias is true when it is smaller than the alias's window.
	Window     windows.Window
	BelowAlias bool
}

// TargetReviews is the review rows of the alias's resolved targets, lowest
// order first (a redirect reviews its target alias's targets, as AliasViews
// reads them), with a missing order filled by position. A nil joiner scores
// nothing, and an alias the registry does not have gives no rows.
func TargetReviews(cfg *config.Config, aliasID string, j scores.Joiner) []TargetReview {
	a, ok := cfg.AliasByID(aliasID)
	if !ok {
		return nil
	}
	targets := byOrder(filledOrders(cfg.AliasTargets(a)))
	aliasWindow, _ := windows.Alias(cfg, a)

	out := make([]TargetReview, 0, len(targets))
	for _, t := range targets {
		r := TargetReview{Order: t.Order, Model: t.Model, Score: "-"}
		i := config.IndexModelByID(cfg.Models, t.Model)
		if i < 0 {
			out = append(out, r)
			continue
		}
		m := cfg.Models[i]
		r.Known = true
		if j != nil {
			joined := j(m.ProviderID, m.ModelName)
			if joined.Matched {
				r.IdentityName, r.IdentityFamily = joined.Identity.Name, joined.Identity.Family
			}
			r.Score = ScoreCell(joined)
			if joined.Matched && joined.Scored && joined.Entry.Scored() {
				r.Label, r.Confidence = joined.Entry.Label, joined.Entry.Confidence
			}
		}
		flat := m.Cost.Flat()
		r.Input, r.Cache, r.Output = flat.Input, flat.Cache, flat.Output
		r.Subscription = m.Cost.SubscriptionPrice
		r.SubscriptionPeriod = m.Cost.SubscriptionPeriod
		r.TimePriced = m.Cost.TimePriced()
		r.PricedAt, r.HasPricedAt = m.PricingUpdated()
		r.Window = windows.Effective(m)
		r.BelowAlias = r.Window.Tokens > 0 && aliasWindow.Tokens > 0 && r.Window.Tokens < aliasWindow.Tokens
		out = append(out, r)
	}
	return out
}
