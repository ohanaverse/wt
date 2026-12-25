package litellm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/provider"
	"gopkg.in/yaml.v3"
)

// This file answers one question for the model server's local-only client
// tokens: is every deployment LiteLLM holds under a model name a local route?
// A wrong yes sends a restricted client to a paid cloud model, so every doubt
// answers no.

// Deployment is one deployment the proxy lists: its route name, its
// model_info.id and its litellm_params as listed (LiteLLM leaves the keys it
// holds as credentials out and masks other sensitive values).
type Deployment struct {
	ModelName, ID string
	Params        map[string]any
}

// Deployments lists every deployment the proxy serves, any owner's. No error
// quotes the answer.
func (c *AdminClient) Deployments(ctx context.Context) ([]Deployment, error) {
	var resp struct {
		Data *[]modelInfoRow `json:"data"`
	}
	if err := c.readAnswer(ctx, "/model/info", &resp); err != nil {
		return nil, err
	}
	if resp.Data == nil {
		return nil, errors.New("litellm: read /model/info: the answer has no data")
	}
	deps := make([]Deployment, len(*resp.Data))
	for i, r := range *resp.Data {
		id, _ := r.Info["id"].(string)
		deps[i] = Deployment{ModelName: r.ModelName, ID: id, Params: r.Params}
	}
	return deps, nil
}

// LocalRoute is the model and api_base of a route wt builds for a local model.
type LocalRoute struct{ Model, APIBase string }

// LocalModel reports whether the registry says m runs locally. Its provider
// must be a routed, non-cloud, non-native one, and an ollama cloud tag is
// cloud whatever the location says.
func LocalModel(cfg *config.Config, m config.Model) bool {
	p := cfg.ProviderByID(m.ProviderID)
	if p == nil || m.Native || p.Auth.Type == "native" {
		return false
	}
	if loc, err := cfg.ResolveLocation(m); err != nil || loc != config.LocationLocal {
		return false
	}
	pol, ok := PolicyFor(p.ID)
	if !ok || pol.Cloud {
		return false
	}
	// An ollama cloud model has a local model's address; only its tag tells.
	return p.ID != provider.IDOllama || !provider.IsCloudTag(strings.ToLower(m.ModelName))
}

// LocalRouteFor is the route BuildEntry writes for m when m is a LocalModel;
// false for anything else. It resolves no secret.
func LocalRouteFor(cfg *config.Config, m config.Model) (LocalRoute, bool) {
	if !LocalModel(cfg, m) {
		return LocalRoute{}, false
	}
	p := cfg.ProviderByID(m.ProviderID)
	pol, _ := PolicyFor(p.ID)
	model, ok := provider.RouteModelFor(p.ID, m.ModelName)
	base := apiBase(pol, *p)
	// With no api_base LiteLLM would dial the vendor's own cloud.
	if !ok || base == "" {
		return LocalRoute{}, false
	}
	return LocalRoute{Model: model, APIBase: base}, true
}

// localParams are the litellm_params, besides model and api_base, a local
// deployment may carry with any value: none selects a model, an endpoint or a
// credential. Anything not listed here or in offParams refuses.
var localParams = []string{
	"order", "additional_drop_params", "use_chat_completions_api",
	"input_cost_per_token", "output_cost_per_token",
	"cache_creation_input_token_cost", "cache_read_input_token_cost",
	"timeout", "stream_timeout", "max_retries", "rpm", "tpm", "weight", "max_tokens",
}

// offParams are the flags LiteLLM adds to every listed row with a false default
// (GenericLiteLLMParams in litellm/types/router.py, 1.113.3). Only false is
// allowed: use_litellm_proxy, for one, sends the request to another proxy.
var offParams = []string{
	"allow_client_keepalive_override", "merge_reasoning_content_in_choices",
	"use_in_pass_through", "use_litellm_proxy", "use_xai_oauth",
}

// OnlyLocalRoutes reports whether there is at least one deployment under name
// and every one of them is one of the want routes, with no param that could
// send a request elsewhere. A deployment under another name whose id is name
// also refuses, since LiteLLM can select a deployment by its id.
//
// It reads deployments only. Settings can still send the request elsewhere, and
// checking them is the caller's job: GroupAliases for model_group_alias and
// default_litellm_params, HasWildcard for wildcard deployments,
// CheckProxyConfig for what only config.yaml shows, disable_fallbacks in the
// request for the fallbacks. Nothing checks these, which the host is trusted
// with: a config.yaml other than the one checked, when the proxy's LaunchAgent
// does not say which it uses; a model the proxy was started with (--model), a
// model_alias_map or completion_model set only in the database or edited out of
// config.yaml without a restart, router_settings on the host's own key or its
// team, and guardrails or callbacks that change the model.
func OnlyLocalRoutes(deps []Deployment, name string, want []LocalRoute) bool {
	// LiteLLM splits a model on commas before looking any name up
	// (proxy/route_llm_request.py) and calls each part, so the rows under the
	// whole name say nothing about what would be called.
	if strings.Contains(name, ",") {
		return false
	}
	found := false
	for _, d := range deps {
		if d.ModelName != name {
			if d.ID == name {
				return false
			}
			continue
		}
		if !isLocalDeployment(d, want) {
			return false
		}
		found = true
	}
	return found
}

// isLocalDeployment reports whether d is one of the want routes and nothing
// more than the allowed params.
func isLocalDeployment(d Deployment, want []LocalRoute) bool {
	model, _ := d.Params["model"].(string)
	base, _ := d.Params["api_base"].(string)
	if model == "" || base == "" || !slices.Contains(want, LocalRoute{Model: model, APIBase: base}) {
		return false
	}
	for k, v := range d.Params {
		switch {
		case k == "model" || k == "api_base" || slices.Contains(localParams, k):
		case slices.Contains(offParams, k) && v == false:
		default:
			return false
		}
	}
	return true
}

// GroupAliases is every name router_settings.model_group_alias renames, hidden
// ones included, from config.yaml and the database alike. It is an error, and
// so refuses every name, when the router's default_litellm_params could redirect
// a call: LiteLLM fills them into every request, over the deployment it picked.
//
// It takes two reads (LiteLLM 1.113.3). /router/settings lays the configured
// values over the running router's, so a changed file or database row hides
// what the router still does: until the next config poll for an alias, until a
// restart for the default params. /get/config/callbacks has the running
// router's aliases, but no default params, so those count only when nothing is
// configured over them (source "default").
//
// No error quotes an answer: /get/config/callbacks carries secrets.
func (c *AdminClient) GroupAliases(ctx context.Context) (map[string]bool, error) {
	var settings struct {
		Values map[string]json.RawMessage `json:"current_values"`
		Source map[string]string          `json:"source"`
	}
	if err := c.readAnswer(ctx, "/router/settings", &settings); err != nil {
		return nil, err
	}
	var running struct {
		Values map[string]json.RawMessage `json:"router_settings"`
	}
	if err := c.readAnswer(ctx, "/get/config/callbacks", &running); err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, values := range []map[string]json.RawMessage{settings.Values, running.Values} {
		var aliases map[string]json.RawMessage
		if json.Unmarshal(values["model_group_alias"], &aliases) != nil {
			return nil, errors.New("litellm: the proxy did not say which model_group_alias entries it uses")
		}
		for name := range aliases {
			names[name] = true
		}
	}
	const defaults = "default_litellm_params"
	if settings.Source[defaults] != "default" {
		return nil, errors.New("litellm: router_settings.default_litellm_params is configured, so the values the running proxy uses cannot be read")
	}
	var params map[string]any
	if json.Unmarshal(settings.Values[defaults], &params) != nil || params == nil {
		return nil, errors.New("litellm: the proxy did not say which default_litellm_params it uses")
	}
	for k, v := range params {
		if !harmlessDefault(k, v) {
			return nil, fmt.Errorf("litellm: router_settings.default_litellm_params sets %s, which could redirect a call", oneLineString(k))
		}
	}
	return names, nil
}

// harmlessDefault reports whether a default param cannot redirect a call.
// LiteLLM skips null values, and always adds metadata with its caching groups,
// which when set can answer one model's request from another's cache.
func harmlessDefault(key string, value any) bool {
	if value == nil || slices.Contains(localParams, key) {
		return true
	}
	metadata, ok := value.(map[string]any)
	if key != "metadata" || !ok {
		return false
	}
	for _, v := range metadata {
		if v != nil {
			return false
		}
	}
	return true
}

// HasWildcard reports whether the listing shows a wildcard deployment. One
// takes every name that matches it and has no route of its own, so a local
// model's requests would go to it once that model's route is gone. LiteLLM
// lists one as written when it knows no model for it, else as one row per known
// model, all with the deployment's id (expand_wildcard_deployments_for_model_info
// in proxy/auth/model_checks.py, 1.113.3), so the pattern is lost and any
// wildcard counts. A model_group_alias is listed with its target's id too:
// aliases, from GroupAliases, tells those rows apart. A database wildcard that
// expands to a single model cannot be told from an ordinary row.
func HasWildcard(deps []Deployment, aliases map[string]bool) bool {
	names := map[string]string{}
	for _, d := range deps {
		model, _ := d.Params["model"].(string)
		if strings.Contains(d.ModelName, "*") || strings.Contains(model, "*") {
			return true
		}
		if aliases[d.ModelName] {
			continue
		}
		if name, seen := names[d.ID]; seen && name != d.ModelName {
			return true
		}
		names[d.ID] = d.ModelName
	}
	return false
}

// CheckProxyConfig is an error when the proxy's config.yaml renames requested
// models (litellm_settings.model_alias_map, general_settings.completion_model)
// or has a wildcard route, or when wt cannot tell: no answer of the proxy shows
// the first two. It reads the file as SubscriptionHazards does. cfgPath ""
// (PairedConfigPath: which file the proxy runs on is not known), a file that
// is missing or cannot be read, YAML wt does not evaluate as LiteLLM does and an
// env that names another config are errors, and so is a LaunchAgent that starts
// the proxy with another one. When its plist cannot be read, or names no
// config, the file is taken to be the right one: the host is trusted with that.
// No error quotes a value.
func CheckProxyConfig(cfgPath string, env ProxyEnv) error {
	if cfgPath == "" {
		return errors.New("litellm: " + ConfigNotIdentifiedHazard)
	}
	for _, name := range []string{"LITELLM_CONFIG_BUCKET_NAME", "CONFIG_FILE_PATH"} {
		if env.IsSet(name) {
			return fmt.Errorf("litellm: %s is set in the proxy's environment, so it does not load the config.yaml wt checks", name)
		}
	}
	if env.config != "" && !samePath(env.config, cfgPath) {
		return errors.New("litellm: the proxy's LaunchAgent starts it with another --config than the config.yaml wt checks (set WT_LITELLM_CONFIG in serve's own environment, its LaunchAgent plist, to that file)")
	}
	f, err := Open(cfgPath)
	if errors.Is(err, ErrMissing) {
		return errors.New("litellm: the config.yaml wt checks does not exist, so what the proxy runs on cannot be checked (set WT_LITELLM_CONFIG in serve's own environment, its LaunchAgent plist, to its config.yaml)")
	}
	if err != nil {
		return errors.New("litellm: config.yaml could not be read to check the proxy's settings")
	}
	root := f.root()
	if len(duplicateKeys(root)) > 0 || nestsDeeperThan(root, maxYAMLDepth) || len(yamlConstructs(root)) > 0 {
		return errors.New("litellm: config.yaml has a duplicate key, an anchor, alias, merge key, include or tag, or nests too deep, so wt cannot check it as LiteLLM reads it")
	}
	if v := mapGet(mapGet(root, "litellm_settings"), "model_alias_map"); v != nil && !isNull(v) && (v.Kind != yaml.MappingNode || len(v.Content) > 0) {
		return errors.New("litellm: config.yaml sets litellm_settings.model_alias_map, which renames requested models")
	}
	if v := mapGet(mapGet(root, "general_settings"), "completion_model"); v != nil && !isNull(v) {
		return errors.New("litellm: config.yaml sets general_settings.completion_model, which replaces the requested model")
	}
	if list := mapGet(root, "model_list"); list != nil {
		for _, row := range list.Content {
			if name := mapGet(row, "model_name"); name != nil && strings.Contains(name.Value, "*") {
				return errors.New("litellm: config.yaml has a wildcard route, which could take a local model's requests")
			}
		}
	}
	return nil
}

// samePath reports whether named, a path in the proxy's command, is the file at
// path. A relative one is not: it depends on where the proxy was started.
func samePath(named, path string) bool {
	if !filepath.IsAbs(named) {
		return false
	}
	if filepath.Clean(named) == filepath.Clean(path) {
		return true
	}
	a, aerr := os.Stat(named)
	b, berr := os.Stat(path)
	return aerr == nil && berr == nil && os.SameFile(a, b)
}

// readAnswer decodes the answer of one of the proxy's admin endpoints. Its
// errors quote nothing of it.
func (c *AdminClient) readAnswer(ctx context.Context, path string, into any) error {
	status, body, err := c.do(ctx, http.MethodGet, path, nil, listBodyLimit)
	if err != nil {
		return fmt.Errorf("litellm: read %s: %w", path, err)
	}
	if status != http.StatusOK {
		return fmt.Errorf("litellm: read %s: HTTP %d", path, status)
	}
	if json.Unmarshal(body, into) != nil {
		return fmt.Errorf("litellm: read %s: bad response", path)
	}
	return nil
}
