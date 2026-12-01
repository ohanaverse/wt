package litellm

import (
	"testing"

	"gopkg.in/yaml.v3"
)

// TestDBModelFromRowOllama pins that a built ollama row becomes a database
// payload with its params intact, wt_managed forced true, and the stable
// "wt:" id carried in DBModel.ID (Add writes it into model_info.id), not
// duplicated inside Info.
func TestDBModelFromRowOllama(t *testing.T) {
	cfg := testConfig()
	row, err := BuildEntry(cfg.Models[0], cfg.Providers[0])
	if err != nil {
		t.Fatal(err)
	}
	db, err := DBModelFromRow(row)
	if err != nil {
		t.Fatal(err)
	}
	if db.ModelName != "ollama/gemma:9b" || db.ID != "wt:ollama/gemma:9b" {
		t.Fatalf("name/id = %q/%q", db.ModelName, db.ID)
	}
	if db.Params["model"] != "ollama_chat/gemma:9b" || db.Params["api_base"] != "http://localhost:11434" {
		t.Fatalf("params = %v", db.Params)
	}
	if db.Info["wt_managed"] != true {
		t.Fatalf("info = %v, want wt_managed true", db.Info)
	}
	if _, has := db.Info["id"]; has {
		t.Fatalf("info = %v, must not carry id (DBModel.ID does)", db.Info)
	}
}

// TestDBModelFromRowKeepsOsEnvReferences pins that an os.environ/X api_key
// stays the literal reference and that a row's own model_info is merged
// while wt_managed is forced true even over a false in the row.
func TestDBModelFromRowKeepsOsEnvReferences(t *testing.T) {
	var row yaml.Node
	src := `
model_name: openrouter/x/y
litellm_params:
  model: openrouter/x/y
  api_key: os.environ/OPENROUTER_API_KEY
  extra_field: 7
model_info:
  supports_vision: true
  wt_managed: false
  id: other
`
	if err := yaml.Unmarshal([]byte(src), &row); err != nil {
		t.Fatal(err)
	}
	db, err := DBModelFromRow(row.Content[0])
	if err != nil {
		t.Fatal(err)
	}
	if db.Params["api_key"] != "os.environ/OPENROUTER_API_KEY" || db.Params["extra_field"] != 7 {
		t.Fatalf("params = %v", db.Params)
	}
	if db.Info["supports_vision"] != true || db.Info["wt_managed"] != true {
		t.Fatalf("info = %v", db.Info)
	}
	if _, has := db.Info["id"]; has || db.ID != "wt:openrouter/x/y" {
		t.Fatalf("id = %q info = %v", db.ID, db.Info)
	}
}

// TestDBModelFromRowRejectsMissingName pins that a row without a model_name
// is an error rather than a payload with an id of just "wt:".
func TestDBModelFromRowRejectsMissingName(t *testing.T) {
	var row yaml.Node
	if err := yaml.Unmarshal([]byte("litellm_params: {model: x}\n"), &row); err != nil {
		t.Fatal(err)
	}
	if _, err := DBModelFromRow(row.Content[0]); err == nil {
		t.Fatal("want an error for a row with no model_name")
	}
}

// TestDBIDIsStable pins the id format, which the database rows are matched
// by on every later sync.
func TestDBIDIsStable(t *testing.T) {
	if got := DBID("ollama/gemma:9b"); got != "wt:ollama/gemma:9b" {
		t.Fatalf("DBID = %q", got)
	}
}

// TestDBModelFromRowPricesThroughLiteLLMParams pins that a priced row's token
// prices travel in litellm_params, not model_info. LiteLLM's /model/new
// (checked on 1.109.1) drops input_cost_per_token, output_cost_per_token and
// the two cache keys from model_info, so a route priced there logged $0.00
// for every request whose model the built-in cost map does not know (every
// ollama cloud and OpenRouter route). The registry's own model_info override
// (0.25 here) still wins over the derived price, and non-pricing keys stay
// in model_info.
func TestDBModelFromRowPricesThroughLiteLLMParams(t *testing.T) {
	cfg := testConfig()
	row, err := BuildEntry(cfg.Models[2], cfg.Providers[2])
	if err != nil {
		t.Fatal(err)
	}
	db, err := DBModelFromRow(row)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]float64{
		"input_cost_per_token":            0.25,
		"output_cost_per_token":           2.0 / 1e6,
		"cache_creation_input_token_cost": 0.5 / 1e6,
		"cache_read_input_token_cost":     0.5 / 1e6,
	}
	for k, v := range want {
		if got, ok := db.Params[k].(float64); !ok || got != v {
			t.Errorf("params[%s] = %v (%T), want %v", k, db.Params[k], db.Params[k], v)
		}
		if _, has := db.Info[k]; has {
			t.Errorf("info still carries %s = %v; LiteLLM would drop it", k, db.Info[k])
		}
	}
	if db.Info["supports_vision"] != true {
		t.Errorf("info = %v, want supports_vision kept", db.Info)
	}
}

// TestDBModelFromRowKeepsExplicitZeroPrices pins that a local model's
// explicit zero prices move to litellm_params too: LiteLLM treats a present
// zero as "priced free", and an absent key as "look it up", which is what
// lets the budget checks pass for a local model.
func TestDBModelFromRowKeepsExplicitZeroPrices(t *testing.T) {
	cfg := testConfig()
	row, err := BuildEntry(cfg.Models[0], cfg.Providers[0])
	if err != nil {
		t.Fatal(err)
	}
	db, err := DBModelFromRow(row)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"input_cost_per_token", "output_cost_per_token"} {
		if v, ok := db.Params[k]; !ok || v != 0 {
			t.Errorf("params[%s] = %v (present %v), want an explicit 0", k, v, ok)
		}
	}
}

// TestPlanDBUpdatesARowWhoseOnlyChangeIsItsPrice pins the path a refreshed
// price takes to the proxy: the price is in litellm_params, so routeHash
// changes with it and the next sync replaces the stored row. With the price
// in model_info (the old shape) the hash never moved and a registry price
// change reached no route.
func TestPlanDBUpdatesARowWhoseOnlyChangeIsItsPrice(t *testing.T) {
	build := func(inputPerMillion float64) DBModel {
		cfg := testConfig()
		cfg.Models[2].Cost.InputPricePerMillion = &inputPerMillion
		cfg.Models[2].ModelInfo = nil
		row, err := BuildEntry(cfg.Models[2], cfg.Providers[2])
		if err != nil {
			t.Fatal(err)
		}
		m, err := DBModelFromRow(row)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	const key = "master"
	old, repriced := build(1), build(3)
	stored := old
	stored.Info = map[string]any{ManagedKey: true, ParamsHashKey: routeHash(old, key)}
	if !PlanDB([]DBModel{old}, []DBModel{stored}, key).Empty() {
		t.Fatal("an unchanged price must plan nothing")
	}
	p := PlanDB([]DBModel{repriced}, []DBModel{stored}, key)
	if len(p.Update) != 1 || p.Update[0].ID != repriced.ID {
		t.Fatalf("plan = %+v, want the repriced row updated", p)
	}
}

// TestDBModelFromRowLeavesSubscriptionListPriced pins that a Claude
// subscription row (keyless anthropic/, no registry price, so BuildEntry's
// explicit 0) does not carry that 0 in litellm_params: it would override
// LiteLLM's own list price and log $0.00 for a model the usage report prices
// at list. A priced anthropic/ row keeps its price.
func TestDBModelFromRowLeavesSubscriptionListPriced(t *testing.T) {
	parse := func(src string) DBModel {
		var row yaml.Node
		if err := yaml.Unmarshal([]byte(src), &row); err != nil {
			t.Fatal(err)
		}
		db, err := DBModelFromRow(row.Content[0])
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	free := parse(`
model_name: claude-opus-5-5
litellm_params:
  model: anthropic/claude-opus-5-5
model_info:
  input_cost_per_token: 0
  output_cost_per_token: 0
`)
	for _, k := range []string{"input_cost_per_token", "output_cost_per_token"} {
		if _, has := free.Params[k]; has {
			t.Errorf("params carry %s = %v; LiteLLM's list price must apply", k, free.Params[k])
		}
	}
	priced := parse(`
model_name: claude-opus-5-5
litellm_params:
  model: anthropic/claude-opus-5-5
model_info:
  input_cost_per_token: 0.000005
`)
	if priced.Params["input_cost_per_token"] != 0.000005 {
		t.Errorf("params = %v, want the explicit price kept", priced.Params)
	}
}

// TestDBModelFromRowKeepsPriceAlreadyInParams pins that a row carrying a
// price in both litellm_params and model_info keeps the litellm_params value:
// the move from model_info never replaces what the row already has there.
func TestDBModelFromRowKeepsPriceAlreadyInParams(t *testing.T) {
	var row yaml.Node
	src := `
model_name: openrouter/x/y
litellm_params:
  model: openrouter/x/y
  input_cost_per_token: 0.000002
model_info:
  input_cost_per_token: 0.000009
  output_cost_per_token: 0.000003
`
	if err := yaml.Unmarshal([]byte(src), &row); err != nil {
		t.Fatal(err)
	}
	db, err := DBModelFromRow(row.Content[0])
	if err != nil {
		t.Fatal(err)
	}
	if db.Params["input_cost_per_token"] != 0.000002 {
		t.Errorf("params = %v, want the litellm_params input price kept", db.Params)
	}
	if db.Params["output_cost_per_token"] != 0.000003 {
		t.Errorf("params = %v, want the model_info output price moved", db.Params)
	}
	if _, has := db.Info["input_cost_per_token"]; has {
		t.Errorf("info = %v, must not keep a price", db.Info)
	}
}
