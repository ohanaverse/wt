package usagereport

import (
	"cmp"
	"slices"
	"strings"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/provider"
	"github.com/ohanaverse/local-ai-setup/wt/internal/spend"
)

// aliasBlocks is one block per registry alias, the slot aliases first in
// SlotAliasIDs' order and the rest in registry order. A redirect gets a block
// only when its group has rows. Rows of a group that is no alias land in no
// block (the model table keeps them), and so do rows with an empty group.
func aliasBlocks(cfg *config.Config, rows []spend.ServedRow) []modelapi.UsageAlias {
	byGroup := map[string][]spend.ServedRow{}
	for _, r := range rows {
		if r.ModelGroup != "" {
			byGroup[r.ModelGroup] = append(byGroup[r.ModelGroup], r)
		}
	}
	out := []modelapi.UsageAlias{}
	for _, a := range orderedAliases(cfg.Aliases) {
		group := byGroup[a.ID]
		if a.RedirectTo != "" && len(group) == 0 {
			continue
		}
		out = append(out, aliasBlock(cfg, a, group))
	}
	return out
}

// orderedAliases is the aliases with the alias/ prefix, slot aliases first.
func orderedAliases(all []config.Alias) []config.Alias {
	var out []config.Alias
	for _, id := range SlotAliasIDs {
		for _, a := range all {
			if a.ID == id {
				out = append(out, a)
			}
		}
	}
	for _, a := range all {
		if strings.HasPrefix(a.ID, config.AliasIDPrefix) && !slices.Contains(SlotAliasIDs, a.ID) {
			out = append(out, a)
		}
	}
	return out
}

// aliasBlock joins one alias's chain with its group's rows. A row lands on
// the one target whose route string it logged; a string two or more targets
// share lands on none of them (they are flagged ambiguous) and goes to one
// extra ambiguous row; a string no target has goes to an extra row of its own.
// Extra rows follow the chain, busiest first. The alias's totals count every
// row of the group.
func aliasBlock(cfg *config.Config, a config.Alias, group []spend.ServedRow) modelapi.UsageAlias {
	block := modelapi.UsageAlias{ID: a.ID, Slot: slices.Contains(SlotAliasIDs, a.ID), RedirectTo: a.RedirectTo}
	chain := chainTargets(cfg, cfg.AliasTargets(a))
	byServed := map[string][]int{}
	for i, t := range chain {
		if t.Served != "" {
			byServed[t.Served] = append(byServed[t.Served], i)
		}
	}
	for _, idx := range byServed {
		if len(idx) > 1 {
			for _, i := range idx {
				chain[i].Ambiguous = true
			}
		}
	}

	matched := make([]tally, len(chain))
	extra := map[string]*tally{}
	for _, r := range group {
		block.Requests += r.Requests
		block.Errors += r.Errors
		if idx := byServed[r.Model]; len(idx) == 1 {
			matched[idx[0]].add(r)
			continue
		}
		name := servedName(r.Model)
		if extra[name] == nil {
			extra[name] = &tally{}
		}
		extra[name].add(r)
	}
	for i := range chain {
		setStats(&chain[i], matched[i])
	}

	extras := make([]modelapi.UsageTarget, 0, len(extra))
	for name, t := range extra {
		row := modelapi.UsageTarget{Served: name, Ambiguous: len(byServed[name]) > 1}
		setStats(&row, *t)
		extras = append(extras, row)
	}
	slices.SortFunc(extras, func(x, y modelapi.UsageTarget) int {
		return cmp.Or(cmp.Compare(y.Requests, x.Requests), cmp.Compare(x.Served, y.Served))
	})
	block.Targets = append(chain, extras...)
	return block
}

// chainTargets is an alias's targets in order (an unset order is the
// target's position, 1 first; equal orders keep registry order), each with
// its registry facts and its route string, the string the proxy logs as the
// served model. A target whose model is not in the registry, or whose
// provider has no route, has no served string and so matches no row.
func chainTargets(cfg *config.Config, targets []config.AliasTarget) []modelapi.UsageTarget {
	out := make([]modelapi.UsageTarget, 0, len(targets))
	for i, t := range targets {
		order := t.Order
		if order == 0 {
			order = i + 1
		}
		ut := modelapi.UsageTarget{ID: t.Model, Order: order, InChain: true}
		if j := config.IndexModelByID(cfg.Models, t.Model); j >= 0 {
			m := cfg.Models[j]
			ut.ProviderID = m.ProviderID
			if loc, err := cfg.ResolveLocation(m); err == nil {
				ut.Location = string(loc)
			}
			ut.Subscription = config.IsSubscriptionProvider(m.ProviderID)
			ut.Served, _ = provider.RouteModelFor(m.ProviderID, m.ModelName)
		}
		out = append(out, ut)
	}
	slices.SortStableFunc(out, func(x, y modelapi.UsageTarget) int { return cmp.Compare(x.Order, y.Order) })
	return out
}

// setStats copies a tally's counts onto a target row.
func setStats(t *modelapi.UsageTarget, s tally) {
	t.Requests, t.Errors = s.requests, s.errors
	t.PromptTokens, t.CompletionTokens = s.prompt, s.completion
	t.Spend = s.spend
	t.LastSeen = s.lastSeenText()
}
