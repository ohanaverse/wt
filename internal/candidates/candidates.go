// Package candidates ranks registry models by their advisory score (the
// scores file, joined to each row through the identity catalog) and price, to
// suggest models for an agent slot. It reads a scores.Joiner and registry
// models only; nothing is routed on the result.
package candidates

import (
	"math"
	"slices"
	"sort"
	"strings"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/scores"
	"github.com/ohanaverse/local-ai-setup/wt/internal/windows"
)

// Query narrows and shapes a ranking.
type Query struct {
	OpenOnly  bool
	Providers []string // empty: every provider
	// Near is a registry model id. When set, the result is, per provider, the
	// PerProvider rated models nearest in score to that model (itself
	// excluded), nearest first. Empty when the model is unknown or unscored.
	Near        string
	PerProvider int // default 3
}

// Candidate is one ranked model.
type Candidate struct {
	// Label and ScoreDisplay are the scorer's label and cell text, set only
	// when the scorer scored the model; Score is the raw sort (HasScore says
	// whether there is one).
	ID, Provider, Location, Label, ScoreDisplay, Confidence string
	Score                                                   float64
	HasScore, Rated, OpenWeights                            bool
	// Context is the window the registry says the model serves
	// (windows.Model), 0 when unknown; never the scorer's ceiling hint.
	Context            int
	OutputPerMillion   *float64
	Subscription       *float64
	SubscriptionPeriod string
	Flags              []string
}

// Rank filters models (tool_call=false, non-model rows, embeddings the
// scorer has no entry for, provider and open-weights filters), maps them to
// Candidates and orders them: open weights first, raw score descending (none
// last), output price ascending (none last), then ID. join joins each row to
// its scores entry; nil joins nothing (no row is scored). With q.Near set see
// Query.
func Rank(models []config.Model, join scores.Joiner, q Query) []Candidate {
	var all []Candidate
	for _, m := range models {
		if c, ok := build(m, join, q); ok {
			all = append(all, c)
		}
	}
	if q.Near == "" {
		sortCandidates(all)
		return all
	}
	// The near model is found among every model, not only those q lets through.
	var ref *Candidate
	for _, m := range models {
		if m.ID == q.Near {
			if c, ok := build(m, join, Query{}); ok {
				ref = &c
			}
		}
	}
	return nearest(all, ref, q)
}

// joined is join's answer for m, the zero Joined (no identity, no entry) when
// join is nil.
func joined(join scores.Joiner, m config.Model) scores.Joined {
	if join == nil {
		return scores.Joined{}
	}
	return join(m.ProviderID, m.ModelName)
}

func build(m config.Model, join scores.Joiner, q Query) (Candidate, bool) {
	if strings.HasPrefix(m.ID, "profile/") || strings.HasPrefix(m.ID, "claude/") {
		return Candidate{}, false
	}
	if len(q.Providers) > 0 && !slices.Contains(q.Providers, m.ProviderID) {
		return Candidate{}, false
	}
	j := joined(join, m)
	e := j.Entry
	if !j.Scored && isEmbedding(m) {
		return Candidate{}, false
	}
	if j.Scored && e.HasToolCall && !e.ToolCall {
		return Candidate{}, false
	}
	if q.OpenOnly && !(j.Scored && e.OpenWeights) {
		return Candidate{}, false
	}
	// cell: the scorer gave the model a score (not a "-" entry).
	cell := j.Scored && e.Scored()
	c := Candidate{
		ID: m.ID, Provider: m.ProviderID, Location: string(m.Location),
		Rated: cell && e.Rated, HasScore: cell && e.HasSort, Score: e.Sort,
		OpenWeights: j.Scored && e.OpenWeights, Context: windows.Model(m),
		OutputPerMillion: m.Cost.OutputPricePerMillion, Subscription: m.Cost.SubscriptionPrice,
		SubscriptionPeriod: m.Cost.SubscriptionPeriod,
	}
	if cell {
		// Confidence goes with the displayed score, as on the model list
		// (wireScore): a "-" entry gives neither a score nor a flag.
		c.Label, c.ScoreDisplay, c.Confidence = e.Label, e.Display, e.Confidence
	}
	if !c.Rated {
		c.Flags = append(c.Flags, "unrated")
	}
	if c.Confidence == "low" {
		c.Flags = append(c.Flags, "low-confidence")
	}
	if !(j.Scored && e.HasToolCall) {
		c.Flags = append(c.Flags, "tool_call unknown")
	}
	if c.Subscription != nil {
		c.Flags = append(c.Flags, "subscription")
	}
	return c, true
}

func isEmbedding(m config.Model) bool {
	if strings.Contains(strings.ToLower(m.ModelName), "embed") {
		return true
	}
	for _, t := range m.Tags {
		if strings.EqualFold(t, "embedding") || strings.EqualFold(t, "embeddings") {
			return true
		}
	}
	return false
}

func sortCandidates(cs []Candidate) {
	sort.SliceStable(cs, func(i, j int) bool {
		a, b := cs[i], cs[j]
		if a.OpenWeights != b.OpenWeights {
			return a.OpenWeights
		}
		if a.HasScore != b.HasScore {
			return a.HasScore
		}
		if a.HasScore && a.Score != b.Score {
			return a.Score > b.Score
		}
		if (a.OutputPerMillion == nil) != (b.OutputPerMillion == nil) {
			return a.OutputPerMillion != nil
		}
		if a.OutputPerMillion != nil && *a.OutputPerMillion != *b.OutputPerMillion {
			return *a.OutputPerMillion < *b.OutputPerMillion
		}
		return a.ID < b.ID
	})
}

// nearest groups scored candidates by provider (sorted by name) and keeps the
// closest PerProvider to the near model in each, nearest first.
func nearest(all []Candidate, ref *Candidate, q Query) []Candidate {
	if ref == nil || !ref.HasScore {
		return nil
	}
	n := q.PerProvider
	if n <= 0 {
		n = 3
	}
	by := map[string][]Candidate{}
	for _, c := range all {
		if c.ID != ref.ID && c.HasScore && c.Rated {
			by[c.Provider] = append(by[c.Provider], c)
		}
	}
	provs := make([]string, 0, len(by))
	for p := range by {
		provs = append(provs, p)
	}
	sort.Strings(provs)
	var out []Candidate
	for _, p := range provs {
		cs := by[p]
		sort.SliceStable(cs, func(i, j int) bool {
			di, dj := math.Abs(cs[i].Score-ref.Score), math.Abs(cs[j].Score-ref.Score)
			if di != dj {
				return di < dj
			}
			return cs[i].ID < cs[j].ID
		})
		if len(cs) > n {
			cs = cs[:n]
		}
		out = append(out, cs...)
	}
	return out
}
