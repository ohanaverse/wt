package catalog

import (
	"slices"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/windows"
)

// wireAction maps the server's action to an Action. The wire is honoured as
// written, an unmapped cloud row's block included: the session has no direct
// launch path, so the server's block is authoritative.
func (r Row) wireAction() Action {
	switch r.Wire.Action {
	case modelapi.ActionStart:
		return ActionStart
	case modelapi.ActionBlock:
		return ActionBlock
	}
	return ActionLaunch
}

// ToModel converts a wire row to the model value the session works with.
func ToModel(r modelapi.Row) config.Model {
	m := config.Model{
		ID: r.ID, GatewayID: r.GatewayID, ProviderID: r.ProviderID, ModelName: r.ModelName,
		Family: r.Family, Tags: slices.Clone(r.Tags), Location: config.Location(r.Location), Native: r.Native,
		// A claude launch of it keeps the owner's login (header mode, #597).
		Subscription: UsesSubscription(r),
	}
	if r.Price != nil {
		m.Cost.InputPricePerMillion = r.Price.Input
		m.Cost.CachePricePerMillion = r.Price.Cache
		m.Cost.OutputPricePerMillion = r.Price.Output
	}
	// Every row's window, as the server's windows chain gives it: the model's
	// own registry context_window, whatever its location, else the default
	// 262144 (source "default"); an alias's own context_window, else its
	// minimum over its targets. 0 only for a native model with no window, an
	// alias with a missing or native target, or an older server. Never a
	// scorer's file. The server decides; claude's window rules read it (#626).
	m.HostContext = r.Context
	m.HostContextSource = r.ContextSource
	if r.Kind == modelapi.KindAlias {
		for _, t := range r.Targets {
			if (r.Context <= 0 && t.Context <= 0) ||
				(r.ContextSource == string(windows.SourceDefault) && t.Context == r.Context && t.ContextSource == string(windows.SourceDefault)) {
				m.WindowLimiter = t.ID
				break
			}
		}
	}
	return m
}

// FromWire converts a wire row to a catalog Row that keeps the row it came
// from, so Ready, Action and BlockReason answer as the server decided.
func FromWire(r modelapi.Row) Row {
	row := Row{
		Model:      ToModel(r),
		Location:   config.Location(r.Location),
		Status:     StatusOK,
		Running:    r.State == modelapi.StateRunning || r.State == modelapi.StateLoading,
		Loading:    r.State == modelapi.StateLoading,
		Discovered: r.Discovered,
		Wire:       &r,
	}
	switch {
	case r.State == modelapi.StateUnknown:
		row.Status = StatusUnknown
	case r.Discovered:
		row.Status = StatusNew
	}
	return row
}

// EligibleWire is the set of wire rows an agent can use, filtered by tags and
// family, in Order. Eligibility is derived by providerEligible, not read from
// a list on the agent: a row is offered unless it is the subscription's (claude
// only) or another agent's native row, and agy sees only its own native row.
// The ProviderID == a.Name test relies on the convention that a native
// provider id equals its agent driver name: agy, claude, codex, copilot. No
// protocol filter is applied (R5). An alias row (#596) is eligible when it has
// targets and every target's provider passes the same test (a target is never
// native: it is reached through the gateway), so a group never falls back onto
// a model the agent could not run itself.
func EligibleWire(rows []modelapi.Row, a config.Agent, tags, family string) []modelapi.Row {
	tagSet := config.ParseFilterList(tags)
	familySet := config.ParseFilterList(family)
	var out []modelapi.Row
	for _, r := range rows {
		ok := providerEligible(a, r.ProviderID, r.Native)
		if r.Kind == modelapi.KindAlias {
			ok = len(r.Targets) > 0 && !slices.ContainsFunc(r.Targets, func(t modelapi.AliasTarget) bool {
				return !providerEligible(a, t.ProviderID, false)
			})
		}
		if !ok {
			continue
		}
		if len(tagSet) > 0 && !slices.ContainsFunc(r.Tags, func(t string) bool { return slices.Contains(tagSet, t) }) {
			continue
		}
		if len(familySet) > 0 && !slices.Contains(familySet, r.Family) {
			continue
		}
		out = append(out, r)
	}
	slices.SortStableFunc(out, func(x, y modelapi.Row) int { return x.Order - y.Order })
	return out
}

// providerEligible is EligibleWire's provider test for one provider id: four
// clauses, in this order, and no list on the agent is read.
//
//  1. A claude-subscription row reaches only config.SubscriptionAgents (decision
//     6), so an alias with a subscription target is claude-only too.
//  2. A native-only agent (config.NativeOnlyAgents: agy) takes only its own
//     native row.
//  3. Any other native row reaches only the agent it is named for.
//  4. Every other row reaches every agent.
func providerEligible(a config.Agent, providerID string, native bool) bool {
	if config.IsSubscriptionProvider(providerID) {
		return slices.Contains(config.SubscriptionAgents, a.Name)
	}
	if slices.Contains(config.NativeOnlyAgents, a.Name) {
		return native && providerID == a.Name
	}
	if native {
		return providerID == a.Name
	}
	return true
}

// Launchable keeps the rows that can be launched as they are.
func Launchable(rows []modelapi.Row) []modelapi.Row {
	var out []modelapi.Row
	for _, r := range rows {
		if r.Action == modelapi.ActionLaunch {
			out = append(out, r)
		}
	}
	return out
}

// NonNativeModels is the rows a gateway syncer lists (pi's models.json): every
// row that is not a native model, as models, in the catalog's order. A row
// that uses the subscription (UsesSubscription) is left out: only claude may
// use one, and claude syncs no models file.
func NonNativeModels(rows []modelapi.Row) []config.Model {
	var out []config.Model
	for _, r := range rows {
		if !r.Native && !UsesSubscription(r) {
			out = append(out, ToModel(r))
		}
	}
	return out
}

// UsesSubscription reports whether a row is served on the owner's Claude
// subscription: its provider is config.SubscriptionProvider, or (an alias)
// any of its targets' is. The wire has no marker of its own (decision 6).
func UsesSubscription(r modelapi.Row) bool {
	return config.IsSubscriptionProvider(r.ProviderID) ||
		slices.ContainsFunc(r.Targets, func(t modelapi.AliasTarget) bool { return config.IsSubscriptionProvider(t.ProviderID) })
}

// NeedsStart reports whether the model must be started (or its route added)
// before a launch: the server says start, or a running local model the
// gateway is known not to list. An unknown route reads as false (R7).
func NeedsStart(r modelapi.Row) bool {
	if r.Action == modelapi.ActionStart {
		return true
	}
	return r.Location == string(config.LocationLocal) && r.State == modelapi.StateRunning && r.Routed != nil && !*r.Routed
}
