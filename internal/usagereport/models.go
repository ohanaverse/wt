package usagereport

import (
	"cmp"
	"maps"
	"slices"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/provider"
	"github.com/ohanaverse/local-ai-setup/wt/internal/spend"
)

// modelAcc is one model-table row being summed: its counts and the groups
// that reached it.
type modelAcc struct {
	tally
	via map[string]struct{}
}

// modelRows regroups the rows by served model across every group, alias or
// not: one row per served string, busiest first (ties by name), with the
// groups that reached it in Via. A row names its registry model when exactly
// one registry model has that route string. Every row with an empty group
// collapses into one noGroup row, last, whatever its size.
func modelRows(cfg *config.Config, rows []spend.ServedRow) []modelapi.UsageModel {
	byRoute := modelsByRoute(cfg.Models)
	byName := map[string]*modelAcc{}
	var ungrouped tally
	anyUngrouped := false
	for _, r := range rows {
		if r.ModelGroup == "" {
			ungrouped.add(r)
			anyUngrouped = true
			continue
		}
		name := servedName(r.Model)
		acc := byName[name]
		if acc == nil {
			acc = &modelAcc{via: map[string]struct{}{}}
			byName[name] = acc
		}
		acc.add(r)
		acc.via[r.ModelGroup] = struct{}{}
	}

	out := make([]modelapi.UsageModel, 0, len(byName)+1)
	for name, acc := range byName {
		row := modelRow(name, acc.tally, slices.Sorted(maps.Keys(acc.via)))
		if idx := byRoute[name]; name != noModel && len(idx) == 1 {
			m := cfg.Models[idx[0]]
			row.ID = m.ID
			row.Subscription = config.IsSubscriptionProvider(m.ProviderID)
		}
		out = append(out, row)
	}
	slices.SortFunc(out, func(x, y modelapi.UsageModel) int {
		return cmp.Or(cmp.Compare(y.Requests, x.Requests), cmp.Compare(x.Model, y.Model))
	})
	if anyUngrouped {
		out = append(out, modelRow(noGroup, ungrouped, []string{}))
	}
	return out
}

// modelsByRoute indexes the registry's models (their positions) by route
// string; a string with two or more entries names no single model.
func modelsByRoute(models []config.Model) map[string][]int {
	idx := map[string][]int{}
	for i, m := range models {
		if s, ok := provider.RouteModelFor(m.ProviderID, m.ModelName); ok {
			idx[s] = append(idx[s], i)
		}
	}
	return idx
}

func modelRow(name string, s tally, via []string) modelapi.UsageModel {
	return modelapi.UsageModel{
		Model:            name,
		Via:              via,
		Requests:         s.requests,
		Errors:           s.errors,
		PromptTokens:     s.prompt,
		CompletionTokens: s.completion,
		Spend:            s.spend,
		LastSeen:         s.lastSeenText(),
	}
}
