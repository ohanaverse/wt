package tui

import (
	"sort"
	"time"

	"github.com/ohanaverse/wt/internal/catalog"
	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/modelapi"
	"github.com/ohanaverse/wt/internal/usage"
)

// pickerNow is the clock a model table reads its prices at. It is read once
// for each table that is built (buildRows), never while one is drawn. A test
// replaces it to draw the picker at a chosen instant.
var pickerNow = time.Now

// tableRow is one line of the selector table: the shared catalog rules
// (presence status, action, block reason) plus the picker-only decorations
// (agent-scoped usage counts).
type tableRow struct {
	catalog.Row
	counts usage.UsageCounts
	// at is the instant the row's price was read at: the one its table was
	// built at, the same for every row of the table. The zero time is a row
	// with no clock (one a test built by hand), which is priced flat.
	at time.Time
	// in and timed are the row's price in force at that instant and whether
	// its model's price depends on the time, as the model server stated them
	// in the row's wire price (wireTableRows): the server resolved the price
	// at its own clock, so nothing in the picker resolves one. Neither is set
	// for a row with no clock.
	in    config.PriceInForce
	timed bool
	// slotTiers is a slot-profile row's: each slot's model's score as the
	// slot line shows it (scoreView.short), by slot, for the slots whose
	// model is rated (wireSlotTiers). A model row's own score is read from
	// its wire row (scoreOf), never stored here.
	slotTiers map[string]string
	// shortBlock is the mode line's one-line form of a blocked row's reason,
	// used only when the full reason does not fit there (a blocked Claude
	// subscription row's decision 2 message is cut before its fix at 80
	// columns, #699). "" keeps the full reason.
	shortBlock string
}

// costModel is the model a row is priced as: its own, or for a slot-profile
// row the model of the slot the session rests on (the default slot, or the
// sonnet slot of an opusplan profile). A profile row whose default slot did not
// resolve (a blocked row) has the zero Model, which has no price.
func (r tableRow) costModel() config.Model {
	if r.Profile == nil {
		return r.Model
	}
	return r.Profile.Models[r.Profile.Check.RestSlot()]
}

// price is the row's three prices in force at the instant its table was
// built, as the model server stated them (wireTableRows). It is what the
// COST column shows. A row with no clock has its model's flat prices.
func (r tableRow) price() config.PriceInForce {
	if r.at.IsZero() {
		return r.costModel().Cost.Flat()
	}
	return r.in
}

// timePriced reports whether the row's price depends on the time (its model
// has a cost.time_prices row), as the model server stated it. It is what
// marks the row's price with "~". A row with no clock asks its model.
func (r tableRow) timePriced() bool {
	if r.at.IsZero() {
		return r.costModel().Cost.TimePriced()
	}
	return r.timed
}

// tableInput gathers everything buildRows needs. rows are the model
// server's catalog rows the standalone picker shows, as the server stated
// them (state, action, price and score included).
type tableInput struct {
	agent string
	rows  []modelapi.Row
	usage usage.Store
	// now is the instant the rows are priced at. The zero time means the
	// picker's clock (pickerNow), which is what both pickers leave it at.
	now time.Time
}

// buildRows builds the table's rows from the model server's rows
// (wireTableRows: what each row does, its price and its score are the
// server's) and decorates them with the picker's usage counts, per agent
// when one is chosen, per model otherwise (wt smoke, wt start).
func buildRows(in tableInput) []tableRow {
	// One reading of the clock for the whole table: every row carries the
	// same instant, so the COST cells agree.
	now := in.now
	if now.IsZero() {
		now = pickerNow()
	}
	out := wireTableRows(in.rows, now)
	fillCounts(out, in.usage, in.agent)
	return out
}

// fillCounts decorates rows with the picker's usage counts from store, per
// agent when one is named, per model otherwise. A nil store counts nothing.
func fillCounts(rows []tableRow, store usage.Store, agent string) {
	if store == nil {
		return
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.Model.ID
	}
	var counts map[string]usage.UsageCounts
	if agent != "" {
		counts = store.CountsForAgent(agent, ids)
	} else {
		counts = store.Counts(ids)
	}
	for i := range rows {
		rows[i].counts = counts[rows[i].Model.ID]
	}
}

// isAlias reports whether the row is an alias row (#596), by the Kind the
// model server gave it. A row with no wire row (one built from the registry)
// is never an alias.
func isAlias(r tableRow) bool {
	return r.Wire != nil && r.Wire.Kind == modelapi.KindAlias
}

// sortRows orders rows in place, in five bands (this order is also the
// pickers' default selection, see below):
//
//  1. native models, alphabetical by id (#172: a native model carries no
//     per-token price and is the agent's own subscription model);
//  2. slot-profile rows, alphabetical by their id (profile/<name>);
//  3. alias rows, by their own score, highest first, a row with no score
//     after the scored ones, ties by id; whatever their state (running,
//     blocked, local or cloud) they stay in this band;
//  4. local models that are ready to answer (running, not still loading),
//     by score, highest first;
//  5. every other model, by score, highest first.
//
// A row's score is its wire row's score_sort (scoreOf), compared as the raw
// number: two rows whose displays show the same rounded score still order by
// it. A row with no score_sort is unscored, whatever its display says (a
// scored entry whose scorer wrote no sort sorts with the unscored rows).
//
// In bands 4 and 5 a model with no score takes the best score of its family's
// scored rows for its place only (its TIER cell still shows "-"), and sorts
// right after the scored row it borrowed from, so a model added since the
// last scorer run sits with its family instead of at the end of the list.
// An alias borrows nothing: every alias has the family "alias", so the rule
// would hand an unscored one the best alias score.
//
// Within bands 4 and 5 a model with a tied score, or with no score, sorts by
// family (alphabetical, a model with no family after the named ones) and then
// by id, so a family's models sit together instead of being split by provider
// prefix; a model whose family has no scored row still sorts after every
// placed one. Cost and usage no longer order anything.
//
// This order is also the pickers' default selection when nothing usable was
// remembered: newPickModel never calls Select, so its highlighted row is index
// 0 (the first sorted row), and the client picker (fetchCatalogCmd's usableRowID,
// then newModelList) without a -M pin starts on the row the last launch
// picked when the table shows it and it is not blocked,
// else on the first row that is not blocked (a stopped alias or model that
// needs a start counts). A native model in the list therefore becomes what a
// bare Enter launches on the first-ever launch, or when the remembered row is
// gone, blocked or not offered to this agent.
func sortRows(rows []tableRow) {
	// Ready, not Running: a model omlx is still loading is a start row (#259)
	// and sorts with the other models, so it is never placed above them while
	// it cannot answer.
	band := func(r tableRow) int {
		switch {
		case r.Profile != nil:
			return 1
		case r.Model.Native:
			return 0
		case isAlias(r):
			return 2
		case r.Location == config.LocationLocal && r.Ready():
			return 3
		}
		return 4
	}
	// own is the score a row's own wire row gives it to sort by (score_sort,
	// the raw number), and whether it has one.
	own := func(r tableRow) (float64, bool) {
		v := scoreOf(r)
		return v.sort, v.hasSort
	}
	// familyBest is the highest score among each family's scored rows, keyed
	// by non-empty family only, so a row with no family never borrows.
	familyBest := map[string]float64{}
	for _, r := range rows {
		if sc, ok := own(r); ok && r.Model.Family != "" {
			if best, seen := familyBest[r.Model.Family]; !seen || sc > best {
				familyBest[r.Model.Family] = sc
			}
		}
	}
	// place is the score a row sorts by, and whether the row's own score gave
	// it (false for a score borrowed from its family).
	place := func(r tableRow) (score float64, ok, isOwn bool) {
		if sc, has := own(r); has {
			return sc, true, true
		}
		sc, ok := familyBest[r.Model.Family]
		return sc, ok, false
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if ba, bb := band(a), band(b); ba != bb {
			return ba < bb
		}
		if band(a) == 2 {
			// Aliases: own score only, scored before unscored, then id.
			sa, oka := own(a)
			sb, okb := own(b)
			if oka != okb {
				return oka
			}
			if oka && sa != sb {
				return sa > sb
			}
		}
		if band(a) >= 3 {
			sa, oka, owna := place(a)
			sb, okb, ownb := place(b)
			if oka != okb {
				return oka
			}
			if oka && sa != sb {
				return sa > sb
			}
			if fa, fb := a.Model.Family, b.Model.Family; fa != fb {
				if fa == "" || fb == "" {
					return fb == ""
				}
				return fa < fb
			}
			if owna != ownb {
				return owna
			}
		}
		return a.Model.ID < b.Model.ID
	})
}
