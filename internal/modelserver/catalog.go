// Package modelserver is the wt-model server: it assembles the model catalog
// from wt's own rows and serves the start/stop control API over it.
package modelserver

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/ohanaverse/wt/internal/catalog"
	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/localmodels"
	"github.com/ohanaverse/wt/internal/modelapi"
	"github.com/ohanaverse/wt/internal/scores"
	"github.com/ohanaverse/wt/internal/sessionreg"
	"github.com/ohanaverse/wt/internal/windows"
)

// BuildCatalog turns the registry, the live inventory snapshot, one read of
// the scores (sc) and the live session registry into the wire catalog. It
// does no I/O: every input is a value, so a test hand-builds them. Rows are
// sorted by ID and carry no slot-profile rows; Generated is now in UTC. sc
// nil, or one with no Joiner, means no scores: no row gets an identity or
// score field and Scores stays empty; otherwise Scores is the wire form of
// sc.Result. routed is the set of ids the gateway lists: nil means LiteLLM
// could not be asked and leaves every Row.Routed nil, a non-nil map (even
// empty) sets every row's. opts carries the host switches the catalog
// enforces (decision 6).
func BuildCatalog(cfg *config.Config, snap localmodels.Snapshot, sc *Scoring, sessions *sessionreg.Registry, routed map[string]bool, now time.Time, opts CatalogOptions) modelapi.Catalog {
	rows := localmodels.CatalogRows(localmodels.CatalogInput{Config: cfg, Models: cfg.Models, Inventory: &snap})
	out := modelapi.Catalog{
		Schema:    modelapi.SchemaVersion,
		Generated: now.UTC().Format(time.RFC3339),
		Providers: make(map[string]string, len(snap.Providers)),
	}
	for family, st := range snap.Providers {
		out.Providers[family] = string(st)
	}
	var join scores.Joiner
	if sc != nil && sc.Join != nil {
		join = sc.Join
		out.Scores = scoresInfoWire(sc.Result)
	}
	out.Rows = buildRows(rows, cfg, join, sessions, routed, now, opts)
	if sessions != nil {
		out.SessionTokens = sessions.TokenCounts()
	}
	if opts.Allowed != nil {
		out.Rows = allowedRows(out.Rows, opts.Allowed)
	} else if cfg.OpenRouterPricedModel() {
		out.Pricing = &modelapi.Pricing{}
		if at, ok := cfg.LastPriceRefresh(now); ok {
			out.Pricing.Updated = at.UTC().Format(time.RFC3339)
		}
	}
	return out
}

// buildRows converts already-built catalog rows to wire rows, skipping
// slot-profile rows, sorted by ID; join may be nil (no scores).
func buildRows(rows []catalog.Row, cfg *config.Config, join scores.Joiner, sessions *sessionreg.Registry, routed map[string]bool, now time.Time, opts CatalogOptions) []modelapi.Row {
	var ids []string
	for _, r := range rows {
		if !r.IsProfile() {
			ids = append(ids, r.Model.ID)
		}
	}
	counts := sessions.Counts(ids)
	order := make(map[string]int, len(cfg.Models))
	for i, m := range cfg.Models {
		order[m.ID] = i
	}
	var extra []string
	for _, id := range ids {
		if _, ok := order[id]; !ok {
			extra = append(extra, id)
		}
	}
	slices.Sort(extra)
	for i, id := range extra {
		order[id] = len(cfg.Models) + i
	}
	out := make([]modelapi.Row, 0, len(ids))
	for _, r := range rows {
		if r.IsProfile() {
			continue
		}
		w := wireRow(cfg, r, join, counts[r.Model.ID], now, opts)
		w.Order = order[r.Model.ID]
		if routed != nil {
			v := routed[r.Model.ID]
			w.Routed = &v
		}
		out = append(out, w)
	}
	out = append(out, aliasRows(cfg, out, sessions, routed, len(order))...)
	slices.SortFunc(out, func(a, b modelapi.Row) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// CatalogOptions are the host switches BuildCatalog enforces on the rows.
type CatalogOptions struct {
	// SubscriptionOn is Options.SubscriptionPassthrough: while it is false a
	// claude-subscription row is blocked with subscriptionOffReason, and an
	// alias over one degrades to its other targets (aliasAction).
	SubscriptionOn bool
	// Allowed, when set, limits the catalog to the ids it reports, for a
	// local-only token: no other row, no gap in Order where one was, and no
	// Pricing, which describes cloud models. nil is everything.
	Allowed func(id string) bool
}

// allowedRows is the rows with an allowed id, numbered from 0 in the order
// they had: models before aliases. It runs on the finished rows because an
// alias row is built from its targets' rows, and never reads an alias row's
// Location, which describes its first choice only.
func allowedRows(rows []modelapi.Row, allowed func(id string) bool) []modelapi.Row {
	rows = slices.DeleteFunc(rows, func(r modelapi.Row) bool { return !allowed(r.ID) })
	order := make([]int, len(rows))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		x, y := rows[a], rows[b]
		if xa, ya := x.Kind == modelapi.KindAlias, y.Kind == modelapi.KindAlias; xa != ya {
			if ya {
				return -1
			}
			return 1
		}
		return cmp.Compare(x.Order, y.Order)
	})
	for n, i := range order {
		rows[i].Order = n
	}
	return rows
}

// subscriptionOffReason is a subscription row's block reason while the
// host's passthrough is off: it names the key that turns it on (decision 6).
// It goes over the wire to remote clients, so it names the conventional path,
// not the host's resolved one (which would show the host's home directory).
func subscriptionOffReason() string {
	return "subscription passthrough is off on the model server ([gateway] subscription_passthrough in ~/.config/wt-model/config.toml)"
}

// wireRow converts one catalog row. A subscription row is blocked while
// opts.SubscriptionOn is false, after every other rule, so an unmapped or
// otherwise blocked row keeps its own reason. join (nil: no scores) gives the
// row its identity keys and score fields (wireScore).
func wireRow(cfg *config.Config, r catalog.Row, join scores.Joiner, sessions int, now time.Time, opts CatalogOptions) modelapi.Row {
	m := r.Model
	row := modelapi.Row{
		ID: m.ID, GatewayID: m.ID, Native: m.Native, Family: m.Family, ProviderID: m.ProviderID, ModelName: m.ModelName,
		Location:   string(r.Location),
		Tags:       append([]string{}, m.Tags...),
		Registered: !r.Discovered,
		Discovered: r.Discovered,
		State:      rowState(r),
		Action:     rowAction(r),
		Protocols:  []string{},
		Sessions:   sessions,
	}
	if m.Native {
		row.GatewayID = ""
	}
	switch {
	case r.Unmapped:
		row.BlockReason = fmt.Sprintf("provider %q has no LiteLLM mapping, so the gateway cannot route %s", m.ProviderID, m.ID)
	case row.Action == modelapi.ActionBlock:
		row.BlockReason = r.BlockReason()
	case config.IsSubscriptionProvider(m.ProviderID) && !opts.SubscriptionOn:
		row.State, row.Action, row.BlockReason = modelapi.StateBlocked, modelapi.ActionBlock, subscriptionOffReason()
	}
	if p := cfg.ProviderByID(m.ProviderID); p != nil {
		for _, proto := range p.EffectiveProtocols() {
			row.Protocols = append(row.Protocols, string(proto))
		}
	}
	if join != nil {
		wireScore(&row, join(m.ProviderID, m.ModelName), r.Location == config.LocationLocal)
	}
	// The window is the chain's (windows.Effective): the registry's
	// context_window for any location, else the default floor, each with its
	// source; a native model with none has neither (a scores entry's context
	// ceiling is a hint, never a window).
	w := windows.Effective(m)
	row.Context, row.ContextSource = w.Tokens, string(w.Source)
	if p := m.Cost.PriceAt(now); p.Input != nil || p.Cache != nil || p.Output != nil {
		row.Price = &modelapi.Price{Input: p.Input, Cache: p.Cache, Output: p.Output, TimePriced: len(m.Cost.TimePrices) > 0}
	}
	return row
}

// wireScore fills a model row's identity keys and score fields from its join
// (Contract section 4). A matched row gets its identity keys. A scored entry
// whose display is not "-" gives the score fields, each string through
// wireText; a "-" entry gives none (R-A3), nor does a display that cleans to
// nothing (the cell would read as a score with no text). score_sort goes only
// with a finite sort (Ruling P2: an entry with no sort sorts last, and JSON
// cannot carry a non-finite number), score_rated is Entry.Rated, confidence
// only one of the four known words, and score_inherited marks a local row.
func wireScore(row *modelapi.Row, j scores.Joined, local bool) {
	if j.Matched {
		row.IdentityName, row.IdentityFamily = j.Identity.Name, j.Identity.Family
	}
	if !j.Scored || !j.Entry.Scored() {
		return
	}
	e := j.Entry
	display := wireText(e.Display, modelapi.MaxScoreDisplay)
	if display == "" {
		return
	}
	row.ScoreDisplay = display
	if e.HasSort && !math.IsNaN(e.Sort) && !math.IsInf(e.Sort, 0) {
		v := e.Sort
		row.ScoreSort = &v
	}
	row.ScoreLabel = wireText(e.Label, modelapi.MaxScoreLabel)
	row.ScoreSummary = wireText(e.Summary, modelapi.MaxScoreSummary)
	row.ScoreRated = e.Rated
	switch e.Confidence {
	case "high", "medium", "low", "none":
		row.Confidence = e.Confidence
	}
	row.ScoreInherited = local
}

// rowState maps a catalog row to its wire state.
func rowState(r catalog.Row) string {
	switch {
	case r.Unmapped:
		return modelapi.StateBlocked
	case r.Ready():
		return modelapi.StateRunning
	case r.Loading:
		return modelapi.StateLoading
	case r.Action() == catalog.ActionBlock:
		return modelapi.StateBlocked
	case r.Status == catalog.StatusUnknown:
		return modelapi.StateUnknown
	}
	return modelapi.StateStopped
}

// rowAction maps a catalog row to its wire action.
func rowAction(r catalog.Row) string {
	if r.Unmapped {
		return modelapi.ActionBlock
	}
	switch r.Action() {
	case catalog.ActionStart:
		return modelapi.ActionStart
	case catalog.ActionBlock:
		return modelapi.ActionBlock
	}
	return modelapi.ActionLaunch
}
