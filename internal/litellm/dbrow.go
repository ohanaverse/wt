package litellm

import (
	"errors"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// DBID is the model_info.id wt gives the database row of a registry model.
func DBID(registryID string) string { return DBIDPrefix + registryID }

// DBIDPrefix starts every database row id wt writes; ApplyDB never deletes
// or replaces a row whose id lacks it.
const DBIDPrefix = "wt:"

// paramPricingKeys are the per-token price keys wt derives from a registry
// cost (pricingInfo) and that a database row must carry in litellm_params:
// LiteLLM 1.109.1 stores litellm_params pricing and drops the same keys from
// model_info on /model/new (measured with a probe row, 2026-12-01).
var paramPricingKeys = map[string]bool{
	"input_cost_per_token":            true,
	"output_cost_per_token":           true,
	"cache_creation_input_token_cost": true,
	"cache_read_input_token_cost":     true,
}

func isParamPricingKey(k string) bool { return paramPricingKeys[k] }

// isZeroPrice reports whether v is the explicit 0 pricingInfo writes for a
// price the registry does not give.
func isZeroPrice(v any) bool {
	switch n := v.(type) {
	case int:
		return n == 0
	case int64:
		return n == 0
	case float64:
		return n == 0
	}
	return false
}

// listPriced reports whether the row's model is one LiteLLM prices from its
// own cost map and wt must not price free: the keyless anthropic/ route of a
// Claude subscription model (the only provider with that prefix).
func listPriced(params map[string]any) bool {
	m, _ := params["model"].(string)
	return strings.HasPrefix(m, "anthropic/")
}

// DBModelFromRow converts a model_list row (as BuildEntry builds it) into a
// database payload: litellm_params are copied whole (os.environ/X references
// stay literal), the row's model_info is kept with wt_managed forced true,
// and the id is DBID(model_name), held in DBModel.ID rather than Info.
func DBModelFromRow(row *yaml.Node) (DBModel, error) {
	var r struct {
		ModelName string         `yaml:"model_name"`
		Params    map[string]any `yaml:"litellm_params"`
		Info      map[string]any `yaml:"model_info"`
	}
	if row == nil {
		return DBModel{}, errors.New("litellm: nil row")
	}
	if err := row.Decode(&r); err != nil {
		return DBModel{}, fmt.Errorf("litellm: decode row: %w", err)
	}
	if r.ModelName == "" {
		return DBModel{}, errors.New("litellm: row has no model_name")
	}
	if r.Params == nil {
		r.Params = map[string]any{}
	}
	info := make(map[string]any, len(r.Info)+1)
	for k, v := range r.Info {
		switch {
		case k == "id":
		case isParamPricingKey(k):
			// LiteLLM's /model/new drops these from model_info, so the route
			// would log $0.00 for any model its cost map does not know. In
			// litellm_params they are kept and used; a value the row already
			// has there is not replaced.
			if isZeroPrice(v) && listPriced(r.Params) {
				// A Claude subscription row has no registry price, so BuildEntry
				// wrote an explicit 0; in litellm_params that 0 would override
				// LiteLLM's list price for the model and log $0.00 where the
				// usage report promises the tokens' list price. Leave it out.
				continue
			}
			if _, set := r.Params[k]; !set {
				r.Params[k] = v
			}
		default:
			info[k] = v
		}
	}
	info[ManagedKey] = true
	return DBModel{ID: DBID(r.ModelName), ModelName: r.ModelName, Params: r.Params, Info: info}, nil
}
