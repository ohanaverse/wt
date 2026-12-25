package litellm

import (
	"fmt"
	"slices"
	"sort"

	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/provider"
	"gopkg.in/yaml.v3"
)

const tokensPerMillion = 1_000_000

// kv is one ordered mapping entry; val is a plain Go value or a *yaml.Node.
type kv struct {
	key string
	val any
}

// mapping builds an ordered YAML mapping node.
func mapping(pairs []kv) (*yaml.Node, error) {
	n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for _, p := range pairs {
		val, err := toNode(p.val)
		if err != nil {
			return nil, fmt.Errorf("key %q: %w", p.key, err)
		}
		n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: p.key}, val)
	}
	return n, nil
}

// toNode encodes v as a YAML node. Registry values are TOML scalars/arrays/
// tables and always encode, but a hand-edited registry.toml can decode into a
// shape yaml.Node.Encode rejects — that must surface as a per-model error
// (BuildEntry already returns one), never a process-crashing panic.
//
// yaml.v3's Node.Encode only returns an error for failures it wraps as its
// internal yamlError (e.g. a Marshaler/TextMarshaler returning one); for a
// Go kind it has no encoding for at all (chan, func, complex, ...) it does a
// bare panic("cannot marshal type: ...") that its own recover deliberately
// re-panics (gopkg.in/yaml.v3@v3.0.1 yaml.go's handleErr only converts
// yamlError panics to a returned err). So toNode needs its own recover to
// turn that panic into an error too, not just check Encode's return value.
func toNode(v any) (n *yaml.Node, err error) {
	if node, ok := v.(*yaml.Node); ok {
		return node, nil
	}
	defer func() {
		if r := recover(); r != nil {
			n, err = nil, fmt.Errorf("cannot encode %T: %v", v, r)
		}
	}()
	n = &yaml.Node{}
	if encErr := n.Encode(v); encErr != nil {
		return nil, fmt.Errorf("cannot encode %T: %w", v, encErr)
	}
	return n, nil
}

// pricingInfo derives model_info pricing keys from a registry cost: per-token
// prices from per-million, cache price on both cache keys, and explicit zeros
// when a price is absent so LiteLLM bypasses budget checks.
func pricingInfo(c config.ModelCost) []kv {
	perToken := func(p *float64) any {
		if p == nil {
			return 0
		}
		return *p / tokensPerMillion
	}
	info := []kv{
		{"input_cost_per_token", perToken(c.InputPricePerMillion)},
		{"output_cost_per_token", perToken(c.OutputPricePerMillion)},
	}
	if c.CachePricePerMillion != nil {
		v := *c.CachePricePerMillion / tokensPerMillion
		info = append(info, kv{"cache_creation_input_token_cost", v}, kv{"cache_read_input_token_cost", v})
	}
	return info
}

// providerAPIKey resolves a SecretRef provider's api_key. An env-name ref
// resolves to "" without error when the variable is unset in this shell;
// sync rebuilds every cloud row, so writing that "" would replace every
// working key — it is an error instead, and the existing row is kept.
func providerAPIKey(p config.Provider) (string, error) {
	key, err := config.ResolveSecret(p.Auth.SecretRef)
	if err != nil {
		return "", fmt.Errorf("resolving credentials for provider %q: %w", p.ID, err)
	}
	if key == "" && p.Auth.SecretRef != "" {
		return "", fmt.Errorf("secret_ref %q for provider %q resolved empty (variable unset in this shell?)", p.Auth.SecretRef, p.ID)
	}
	return key, nil
}

// apiBase is the api_base of p's rows, "" to leave the key out. BuildEntry and
// LocalRouteFor share it.
func apiBase(pol Policy, p config.Provider) string {
	base := p.Auth.BaseURL
	if base == "" && p.ID == "ollama" {
		// An ollama row with no api_base makes LiteLLM start its own `ollama
		// serve` (#202); OllamaAPIBase gives the repair this same default.
		base = config.OllamaBaseURL
	}
	if base != "" && pol.V1Base {
		// Provider.Origin, as wt's own probes read the address: the proxy
		// has to dial the server wt started (#348).
		base = p.Origin() + "/v1"
	}
	return base
}

// BuildEntry builds the LiteLLM `model_list` row for a registry model:
// model_name is the registry id, litellm_params come from the provider
// policy, and model_info is derived pricing overridden by the model's own
// model_info keys (existing keys keep their position, new ones append in
// sorted order for stable output).
func BuildEntry(m config.Model, p config.Provider) (*yaml.Node, error) {
	pol, ok := PolicyFor(p.ID)
	if !ok {
		return nil, fmt.Errorf("provider %q has no LiteLLM mapping", p.ID)
	}
	model := provider.RouteModel(pol, m.ModelName)
	params := []kv{{"model", model}}
	if base := apiBase(pol, p); base != "" {
		params = append(params, kv{"api_base", base})
	}
	switch {
	case pol.SecretRef && pol.APIKey != "" && p.Auth.SecretRef == "":
		// A row with no secret_ref falls back to the policy placeholder
		// rather than an empty key LiteLLM would replace from OPENAI_API_KEY.
		params = append(params, kv{"api_key", pol.APIKey})
	case pol.SecretRef:
		key, err := providerAPIKey(p)
		if err != nil {
			return nil, fmt.Errorf("model %q: %w", m.ID, err)
		}
		params = append(params, kv{"api_key", key})
	case pol.APIKey != "":
		params = append(params, kv{"api_key", pol.APIKey})
	}

	info := pricingInfo(m.Cost)
	// The registry's off-peak hours, where LiteLLM can hold them (a skipped
	// model is named by the sync's warnings, offPeakSkipWarning); a model's own
	// model_info.off_peak_pricing replaces it below like any derived key.
	if block, _ := OffPeakPricing(m.Cost); block != nil {
		info = append(info, kv{OffPeakKey, block})
	}
	extra := make([]string, 0, len(m.ModelInfo))
	for k := range m.ModelInfo {
		extra = append(extra, k)
	}
	sort.Strings(extra)
	for _, k := range extra {
		replaced := false
		for i := range info {
			if info[i].key == k {
				info[i].val, replaced = m.ModelInfo[k], true
				break
			}
		}
		if !replaced {
			info = append(info, kv{k, m.ModelInfo[k]})
		}
	}

	// The ownership marker (#179) is set last so a registry model_info can
	// never disown a wt row.
	info = slices.DeleteFunc(info, func(e kv) bool { return e.key == ManagedKey })
	info = append(info, kv{ManagedKey, true})

	paramsNode, err := mapping(params)
	if err != nil {
		return nil, fmt.Errorf("model %q: %w", m.ID, err)
	}
	infoNode, err := mapping(info)
	if err != nil {
		return nil, fmt.Errorf("model %q: %w", m.ID, err)
	}
	return mapping([]kv{
		{"model_name", m.ID},
		{"litellm_params", paramsNode},
		{"model_info", infoNode},
	})
}
