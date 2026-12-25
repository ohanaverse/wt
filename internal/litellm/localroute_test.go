package litellm

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ohanaverse/wt/internal/config"
)

// TestLocalRouteForRefuses pins every registry shape that must not count as a
// local route. A model wrongly called local would let a local-only client
// token reach a paid cloud model.
func TestLocalRouteForRefuses(t *testing.T) {
	provider := func(id, authType, base string) config.Provider {
		return config.Provider{ID: id, Location: config.LocationLocal, Auth: config.AuthConfig{Type: authType, BaseURL: base}}
	}
	model := func(providerID, name string) config.Model {
		return config.Model{ID: providerID + "/" + name, ProviderID: providerID, ModelName: name, Location: config.LocationLocal}
	}
	native := model("mtplx", "n")
	native.Native = true
	cloudLocation := model("mtplx", "c")
	cloudLocation.Location = config.LocationCloud
	badLocation := model("mtplx", "b")
	badLocation.Location = "Local"
	for _, tc := range []struct {
		name string
		p    config.Provider
		m    config.Model
	}{
		{"native model", provider("mtplx", "none", "http://localhost:8003"), native},
		{"cloud policy provider marked local", provider("openrouter", "api_key", "https://openrouter.ai/api/v1"), model("openrouter", "x/y")},
		{"ollama :cloud row marked local", provider("ollama", "none", "http://localhost:11434"), model("ollama", "x:cloud")},
		{"ollama -cloud row marked local", provider("ollama", "none", "http://localhost:11434"), model("ollama", "gpt-oss:120b-cloud")},
		{"ollama cloud tag in capitals", provider("ollama", "none", "http://localhost:11434"), model("ollama", "x:CLOUD")},
		{"native provider auth", provider("mtplx", "native", "http://localhost:8003"), model("mtplx", "q")},
		{"empty api_base on a non-ollama provider", provider("omlx", "none", ""), model("omlx", "q")},
		{"cloud location", provider("mtplx", "none", "http://localhost:8003"), cloudLocation},
		{"invalid location", provider("mtplx", "none", "http://localhost:8003"), badLocation},
		{"unrouted provider", provider("mystery", "none", "http://localhost:1"), model("mystery", "q")},
		{"unknown provider", provider("omlx", "none", "http://localhost:8000"), model("mtplx", "q")},
		{"no model name", provider("mtplx", "none", "http://localhost:8003"), model("mtplx", "")},
	} {
		cfg := &config.Config{Providers: []config.Provider{tc.p}, Models: []config.Model{tc.m}}
		if got, ok := LocalRouteFor(cfg, tc.m); ok {
			t.Errorf("%s: LocalRouteFor = %+v, want refused", tc.name, got)
		}
	}
}

// TestLocalRouteForMatchesBuildEntry checks the route a deployment is compared
// with is the one BuildEntry writes. A drift would refuse every local model,
// or worse accept a row wt never builds.
func TestLocalRouteForMatchesBuildEntry(t *testing.T) {
	// discoveredCfg has an omlx-6bit model and none on omlx itself.
	omlx := config.Model{ID: "omlx/Q", ProviderID: "omlx", ModelName: "Q", Location: config.LocationLocal}
	cfg := discoveredCfg()
	cfg.Models = append(cfg.Models, omlx)
	noBase := discoveredCfg()
	noBase.Providers[0].Auth.BaseURL = "" // ollama: the default address
	// llamacpp has a fixed model string; rec's key comes from a secret_ref.
	cfg.Providers = append(cfg.Providers,
		config.Provider{ID: "llamacpp", Location: config.LocationLocal, Auth: config.AuthConfig{Type: "none", BaseURL: "http://localhost:8080/v1"}},
		config.Provider{ID: "rec", Location: config.LocationLocal, Auth: config.AuthConfig{Type: "none", BaseURL: "http://localhost:11500/v1", SecretRef: "rec-key"}},
	)
	cfg.Models = append(cfg.Models,
		config.Model{ID: "llamacpp/any", ProviderID: "llamacpp", ModelName: "any", Location: config.LocationLocal},
		config.Model{ID: "rec/flint", ProviderID: "rec", ModelName: "flint", Location: config.LocationLocal},
	)
	seen := map[string]bool{}
	for _, c := range []*config.Config{cfg, noBase} {
		for _, m := range c.Models {
			p := c.ProviderByID(m.ProviderID)
			if p == nil || p.Location != config.LocationLocal || m.Location != config.LocationLocal {
				continue
			}
			seen[p.ID] = true
			node, err := BuildEntry(m, *p)
			if err != nil {
				t.Fatal(err)
			}
			params := decode(t, node)["litellm_params"].(map[string]any)
			got, ok := LocalRouteFor(c, m)
			if !ok || got.Model != params["model"] || got.APIBase != params["api_base"] {
				t.Errorf("%s: LocalRouteFor = %+v %v, BuildEntry params %v", m.ID, got, ok, params)
			}
		}
	}
	for _, p := range cfg.Providers {
		if p.Location == config.LocationLocal && !seen[p.ID] {
			t.Errorf("local provider %q has no model in this test", p.ID)
		}
	}
	// The same rec row with a secret_ref that cannot resolve: BuildEntry
	// fails on it, LocalRouteFor never reads it.
	rec := *cfg.ProviderByID("rec")
	rec.Auth.SecretRef = "exec:false"
	m := config.Model{ID: "rec/flint", ProviderID: "rec", ModelName: "flint", Location: config.LocationLocal}
	if _, err := BuildEntry(m, rec); err == nil {
		t.Fatal("the unresolvable secret_ref resolved")
	}
	if _, ok := LocalRouteFor(&config.Config{Providers: []config.Provider{rec}}, m); !ok {
		t.Error("LocalRouteFor refused a rec model over its secret_ref")
	}
}

// TestOnlyLocalRoutesAcceptsWtRows runs the rows wt writes, to config.yaml and
// to the database, through the gate as LiteLLM lists them. A param added to a
// writer and not to the gate would silently refuse every local model.
func TestOnlyLocalRoutesAcceptsWtRows(t *testing.T) {
	cfg := discoveredCfg()
	// As LiteLLM lists a row: JSON values, no api_key, its false defaults added.
	listed := func(params map[string]any) map[string]any {
		b, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatal(err)
		}
		delete(out, "api_key")
		for _, k := range []string{"allow_client_keepalive_override", "merge_reasoning_content_in_choices", "use_in_pass_through", "use_litellm_proxy", "use_xai_oauth"} {
			out[k] = false
		}
		return out
	}
	added := map[string]bool{}
	for _, m := range []config.Model{
		{ID: "ollama/gemma:9b", ProviderID: "ollama", ModelName: "gemma:9b", Location: config.LocationLocal},
		{
			ID: "mtplx/Youssofal--Q", ProviderID: "mtplx", ModelName: "Youssofal/Q", Location: config.LocationLocal,
			Cost: config.ModelCost{InputPricePerMillion: f64(1), OutputPricePerMillion: f64(2), CachePricePerMillion: f64(0.5)},
		},
		DiscoveredModel("omlx", "stray-model"),
	} {
		row, err := prepareModel(cfg, m)
		if err != nil {
			t.Fatal(err)
		}
		ensureRowParams(row)
		db, err := DBModelFromRow(row)
		if err != nil {
			t.Fatal(err)
		}
		want, ok := LocalRouteFor(cfg, m)
		if !ok {
			t.Fatalf("%s: no local route", m.ID)
		}
		for store, params := range map[string]map[string]any{"file": decode(t, row)["litellm_params"].(map[string]any), "database": db.Params} {
			got := listed(params)
			for k := range got {
				added[k] = true
			}
			if !OnlyLocalRoutes([]Deployment{{ModelName: m.ID, ID: db.ID, Params: got}}, m.ID, []LocalRoute{want}) {
				t.Errorf("%s %s row refused: %v", store, m.ID, got)
			}
		}
	}
	// The params the writers add are really in the rows above.
	for _, k := range []string{"additional_drop_params", "use_chat_completions_api", "input_cost_per_token", "cache_read_input_token_cost"} {
		if !added[k] {
			t.Errorf("no row carried %s", k)
		}
	}
}

// TestOnlyLocalRoutes is the gate itself: every deployment under the name must
// be one of the wanted local routes and carry nothing that could select another
// model, endpoint or credential. Every doubt answers false.
func TestOnlyLocalRoutes(t *testing.T) {
	const name = "mtplx/q"
	want := []LocalRoute{{Model: "openai/q", APIBase: "http://localhost:8003/v1"}}
	params := func(extra map[string]any) map[string]any {
		p := map[string]any{"model": "openai/q", "api_base": "http://localhost:8003/v1"}
		maps.Copy(p, extra)
		return p
	}
	row := func(extra map[string]any) Deployment {
		return Deployment{ModelName: name, ID: "wt:" + name, Params: params(extra)}
	}
	good := row(nil)
	other := Deployment{ModelName: "cloud", ID: "c", Params: map[string]any{"model": "openrouter/x"}}
	type tc struct {
		name string
		deps []Deployment
		want bool
	}
	cases := []tc{
		{"the wt row alone", []Deployment{good}, true},
		{"the wt row beside other names", []Deployment{good, other}, true},
		{"tuning params and LiteLLM's defaults", []Deployment{row(map[string]any{
			"order": 1.0, "additional_drop_params": []any{"x"}, "use_chat_completions_api": true,
			"input_cost_per_token": 0.0, "output_cost_per_token": 0.0,
			"cache_creation_input_token_cost": 0.0, "cache_read_input_token_cost": 0.0,
			"allow_client_keepalive_override": false, "merge_reasoning_content_in_choices": false,
			"use_in_pass_through": false, "use_litellm_proxy": false, "use_xai_oauth": false,
			"timeout": 3.0, "stream_timeout": 4.0, "max_retries": 1.0, "rpm": 2.0, "tpm": 3.0, "weight": 1.0, "max_tokens": 5.0,
		})}, true},
		{"no rows at all", nil, false},
		{"no row under the name", []Deployment{other}, false},
		{"name in another case", []Deployment{{ModelName: "MTPLX/q", Params: params(nil)}}, false},
		{"second row with a cloud model", []Deployment{good, row(map[string]any{"model": "openrouter/x"})}, false},
		{"same model at another api_base", []Deployment{row(map[string]any{"api_base": "https://api.openai.com/v1"})}, false},
		{"no api_base", []Deployment{{ModelName: name, Params: map[string]any{"model": "openai/q"}}}, false},
		{"model is not a string", []Deployment{row(map[string]any{"model": 1.0})}, false},
		{"no params", []Deployment{{ModelName: name}}, false},
		{"another row whose id is the name", []Deployment{good, {ModelName: "cloud", ID: name, Params: other.Params}}, false},
	}
	for _, key := range []string{"custom_llm_provider", "base_url", "litellm_credential_name", "extra_body", "fallbacks", "mock_response", "api_key", "something_new"} {
		cases = append(cases, tc{"carries " + key, []Deployment{row(map[string]any{key: "x"})}, false})
	}
	for _, key := range []string{"allow_client_keepalive_override", "merge_reasoning_content_in_choices", "use_in_pass_through", "use_litellm_proxy", "use_xai_oauth"} {
		cases = append(cases,
			tc{key + " on", []Deployment{row(map[string]any{key: true})}, false},
			tc{key + " not a bool", []Deployment{row(map[string]any{key: "false"})}, false})
	}
	for _, c := range cases {
		if got := OnlyLocalRoutes(c.deps, name, want); got != c.want {
			t.Errorf("%s: OnlyLocalRoutes = %v, want %v", c.name, got, c.want)
		}
	}
	// A perfect match under a comma name: LiteLLM would call each part instead.
	comma := good
	comma.ModelName = name + ",cloud"
	if OnlyLocalRoutes([]Deployment{comma, other}, comma.ModelName, want) {
		t.Error("a name with a comma must refuse")
	}
	if OnlyLocalRoutes([]Deployment{good}, name, nil) {
		t.Error("no wanted route must refuse")
	}
}

// TestDeploymentsKeepsIDAndAllParams pins that the listing hands the gate every
// param and the deployment id, of config.yaml and database rows alike: a
// dropped key or row would hide a cloud route from the check.
func TestDeploymentsKeepsIDAndAllParams(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"data":[{"model_name":"a","litellm_params":{"model":"m","order":1,"extra_body":{}},"model_info":{"id":"i1","db_model":false}},{"model_name":"b","litellm_params":{"model":"n"},"model_info":{}}]}`))
	}))
	defer srv.Close()
	got, err := (&AdminClient{BaseURL: srv.URL, Key: testMasterKey}).Deployments(context.Background())
	want := []Deployment{
		{ModelName: "a", ID: "i1", Params: map[string]any{"model": "m", "order": 1.0, "extra_body": map[string]any{}}},
		{ModelName: "b", Params: map[string]any{"model": "n"}},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Deployments = %+v, %v", got, err)
	}
}

// settingsProxy answers LiteLLM's two settings endpoints with the given
// bodies; a body that is a number is that status, with the key echoed.
func settingsProxy(t *testing.T, settings, callbacks string) *AdminClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+testMasterKey {
			t.Errorf("%s %s auth %q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		body, ok := map[string]string{"/router/settings": settings, "/get/config/callbacks": callbacks}[r.URL.Path]
		if status, err := strconv.Atoi(body); err == nil || !ok {
			w.WriteHeader(max(status, 404))
			body = "refused " + testMasterKey + " SLACK_SECRET"
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &AdminClient{BaseURL: srv.URL, Key: testMasterKey}
}

// The answers LiteLLM 1.113.3 gives with nothing configured, cut to the fields
// read here (captured in process from its own app).
const (
	liveDefaults    = `{"timeout":null,"max_retries":0,"metadata":{"caching_groups":null}}`
	plainSettings   = `{"fields":[],"current_values":{"model_group_alias":{},"default_litellm_params":` + liveDefaults + `},"source":{"model_group_alias":"default","default_litellm_params":"default"}}`
	plainCallbacks  = `{"status":"success","callbacks":[{"name":"x","variables":{"K":"SLACK_SECRET"}}],"router_settings":{"num_retries":2,"model_group_alias":{}}}`
	aliasedSettings = `{"current_values":{"model_group_alias":{"file":"cloud"},"default_litellm_params":` + liveDefaults + `},"source":{"model_group_alias":"config","default_litellm_params":"default"}}`
)

// TestGroupAliases pins that every alias in effect is reported: the configured
// ones, the hidden ones, and those the running router still has after the
// configuration changed, which /router/settings no longer shows. A missed one
// would send a local name to the cloud model it stands for.
func TestGroupAliases(t *testing.T) {
	live := `{"router_settings":{"model_group_alias":{"old":"cloud","hid":{"model":"cloud","hidden":true}}}}`
	for _, tc := range []struct {
		name, settings, callbacks string
		want                      map[string]bool
	}{
		{"none", plainSettings, plainCallbacks, map[string]bool{}},
		{"configured and live", aliasedSettings, live, map[string]bool{"file": true, "old": true, "hid": true}},
		{"a null map", strings.Replace(plainSettings, `"model_group_alias":{}`, `"model_group_alias":null`, 1), live, map[string]bool{"old": true, "hid": true}},
	} {
		got, err := settingsProxy(t, tc.settings, tc.callbacks).GroupAliases(context.Background())
		if err != nil || !maps.Equal(got, tc.want) {
			t.Errorf("%s: GroupAliases = %v, %v; want %v", tc.name, got, err, tc.want)
		}
	}
}

// TestGroupAliasesUnreadable pins that an answer LiteLLM did not give, or gave
// in another shape, is an error and not "no aliases", and that the error
// quotes nothing of the answer: /get/config/callbacks carries secrets.
func TestGroupAliasesUnreadable(t *testing.T) {
	noAlias := `{"current_values":{"default_litellm_params":` + liveDefaults + `},"source":{"default_litellm_params":"default"}}`
	noDefaults := `{"current_values":{"model_group_alias":{}},"source":{}}`
	for name, bodies := range map[string][2]string{
		"settings refused":        {"403", plainCallbacks},
		"settings not JSON":       {"<html>SLACK_SECRET", plainCallbacks},
		"settings empty":          {"{}", plainCallbacks},
		"settings without alias":  {noAlias, plainCallbacks},
		"settings without params": {noDefaults, plainCallbacks},
		"settings alias a list":   {strings.Replace(plainSettings, `"model_group_alias":{}`, `"model_group_alias":["SLACK_SECRET"]`, 1), plainCallbacks},
		"callbacks refused":       {plainSettings, "500"},
		"callbacks not JSON":      {plainSettings, "SLACK_SECRET"},
		"callbacks no router":     {plainSettings, `{"router_settings":{}}`},
	} {
		got, err := settingsProxy(t, bodies[0], bodies[1]).GroupAliases(context.Background())
		if err == nil || got != nil {
			t.Errorf("%s: GroupAliases = %v, %v; want an error", name, got, err)
			continue
		}
		if s := err.Error(); strings.Contains(s, "SLACK_SECRET") || strings.Contains(s, testMasterKey) {
			t.Errorf("%s: the error quotes the answer: %s", name, s)
		}
	}
}

// TestGroupAliasesRefusesDefaultParams pins that router-wide default params
// that could redirect a call are an error: LiteLLM fills them into every
// request, over a matching local deployment, and no listing shows it.
func TestGroupAliasesRefusesDefaultParams(t *testing.T) {
	read := func(params, source string) error {
		body := `{"current_values":{"model_group_alias":{},"default_litellm_params":` + params + `},"source":{"default_litellm_params":"` + source + `"}}`
		_, err := settingsProxy(t, body, plainCallbacks).GroupAliases(context.Background())
		return err
	}
	for _, params := range []string{liveDefaults, `{"timeout":5,"max_tokens":10,"model":null}`} {
		if err := read(params, "default"); err != nil {
			t.Errorf("harmless params %s refused: %v", params, err)
		}
	}
	for _, key := range []string{
		"model", "api_base", "base_url", "custom_llm_provider", "api_key", "litellm_credential_name", "extra_body",
		"extra_headers", "fallbacks", "context_window_fallbacks", "content_policy_fallbacks", "default_fallbacks",
		"use_litellm_proxy", "tools", "headers", "mock_response", "something_new",
	} {
		err := read(`{"timeout":5,"`+key+`":"SECRET"}`, "default")
		if err == nil || !strings.Contains(err.Error(), key) || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("default param %s: err = %v, want an error naming the key only", key, err)
		}
	}
	if read(`{"metadata":{"caching_groups":[["omlx/a","cloud"]]}}`, "default") == nil {
		t.Error("caching groups, which can answer from a cloud model's cache, are accepted")
	}
	// A configured value hides the one the running router still uses, so even
	// a harmless one proves nothing.
	for _, source := range []string{"config", "db", "env", "unset", ""} {
		if read(`{"timeout":5}`, source) == nil {
			t.Errorf("default params from source %q are accepted", source)
		}
	}
	if read(`null`, "default") == nil || read(`"x"`, "default") == nil {
		t.Error("default params that are not an object are accepted")
	}
}

// TestCheckProxyConfig pins that a config.yaml that renames requested models,
// or that wt cannot read the way LiteLLM does, is refused: no answer of the
// proxy shows model_alias_map or completion_model, so a local name could be
// served by a cloud model.
func TestCheckProxyConfig(t *testing.T) {
	none := ProxyEnvOf("test", nil)
	check := func(body string, env ProxyEnv) error {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return CheckProxyConfig(path, env)
	}
	for name, body := range map[string]string{
		"neither setting":  "model_list:\n  - model_name: omlx/a\n    litellm_params: {model: openai/a}\nlitellm_settings: {drop_params: true}\ngeneral_settings: {master_key: SECRET}\n",
		"empty settings":   "litellm_settings: {model_alias_map: {}}\ngeneral_settings: {completion_model: null}\n",
		"null alias map":   "litellm_settings:\n  model_alias_map:\n",
		"null sections":    "litellm_settings:\ngeneral_settings:\nmodel_list:\n",
		"unrelated places": "model_list: []\nother: {completion_model: x, model_alias_map: {a: b}}\n",
	} {
		if err := check(body, none); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, body := range map[string]string{
		"alias map":        "litellm_settings: {model_alias_map: {omlx/a: SECRET}}\n",
		"alias map a list": "litellm_settings: {model_alias_map: [SECRET]}\n",
		"completion model": "general_settings: {completion_model: SECRET}\n",
		"wildcard route":   "model_list:\n  - model_name: '*'\n    litellm_params: {model: SECRET}\n",
		"not YAML":         "SECRET: [\n",
		"not a mapping":    "- SECRET\n",
		"empty file":       "",
		"duplicate key":    "general_settings: {}\ngeneral_settings: {completion_model: SECRET}\n",
		"anchor":           "x: &x {completion_model: SECRET}\ngeneral_settings: *x\n",
		"merge key":        "general_settings: {<<: {completion_model: SECRET}}\n",
		"include":          "include: [SECRET.yaml]\n",
	} {
		if err := check(body, none); err == nil || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: err = %v, want one that quotes no value", name, err)
		}
	}
	for _, name := range []string{"LITELLM_CONFIG_BUCKET_NAME", "CONFIG_FILE_PATH"} {
		if check("model_list: []\n", ProxyEnvOf("test", map[string]string{name: "x"})) == nil {
			t.Errorf("%s names another config, and config.yaml is trusted", name)
		}
	}
	if CheckProxyConfig("", none) == nil {
		t.Error("an unidentified config.yaml is accepted")
	}
	if CheckProxyConfig(t.TempDir(), none) == nil {
		t.Error("a config.yaml that cannot be read is accepted")
	}
	// The proxy runs on some file: one that is not here is another one.
	if CheckProxyConfig(filepath.Join(t.TempDir(), "none.yaml"), none) == nil {
		t.Error("a missing config.yaml is accepted")
	}
}

// TestCheckProxyConfigOtherConfig pins that a config.yaml is not trusted when
// the proxy's LaunchAgent starts LiteLLM with another one: a rename in the file
// the proxy does read would go unseen. A plist that names none, or that cannot
// be read, does not say so.
func TestCheckProxyConfigOtherConfig(t *testing.T) {
	dir := t.TempDir()
	path, other, link := filepath.Join(dir, "config.yaml"), filepath.Join(dir, "SECRET.yaml"), filepath.Join(dir, "link.yaml")
	for _, p := range []string{path, other} {
		if err := os.WriteFile(p, []byte("model_list: []\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		args []string
		ok   bool
	}{
		"the same file":               {[]string{"/bin/litellm", "--config", path}, true},
		"the same file, unclean":      {[]string{"/bin/litellm", "--config", dir + "/./config.yaml"}, true},
		"a link to it":                {[]string{"/bin/litellm", "--config", link}, true},
		"another file":                {[]string{"/bin/litellm", "--config", other}, false},
		"another file, joined":        {[]string{"/bin/litellm", "--config=" + other}, false},
		"another file, short":         {[]string{"/bin/litellm", "-c", other}, false},
		"another file, by uvx":        {[]string{"/bin/uvx", "litellm", "-c", other}, false},
		"another file, by python":     {[]string{"/bin/python3", "-m", "litellm", "-c", other}, false},
		"the last one counts":         {[]string{"/bin/litellm", "--config", path, "--config", other}, false},
		"a relative path":             {[]string{"/bin/litellm", "--config", "config.yaml"}, false},
		"a file that is not there":    {[]string{"/bin/litellm", "--config", dir + "/none.yaml"}, false},
		"none named":                  {[]string{"/bin/litellm", "--port", "4000"}, true},
		"a shell's -c, not litellm's": {[]string{"/bin/sh", "-c", "exec litellm"}, true},
	} {
		body := "<plist><dict><key>ProgramArguments</key><array>"
		for _, a := range tc.args {
			body += "<string>" + a + "</string>"
		}
		writePlist(t, body+"</array></dict></plist>")
		if err := CheckProxyConfig(path, realLoadProxyEnv()); (err == nil) != tc.ok || (err != nil && strings.Contains(err.Error(), "SECRET")) {
			t.Errorf("%s: err = %v, want ok %v and no path", name, err, tc.ok)
		}
	}
	writePlist(t, "")
	if err := CheckProxyConfig(path, realLoadProxyEnv()); err != nil {
		t.Errorf("no plist: %v", err)
	}
}

// TestHasWildcard pins which listings show a wildcard deployment, which takes
// any name whose own route is gone. The shapes are what LiteLLM 1.113.3
// answered in process: as written when it knows no model for it, else one row
// per known model, all with the deployment's id.
func TestHasWildcard(t *testing.T) {
	dep := func(name, id, model string) Deployment {
		return Deployment{ModelName: name, ID: id, Params: map[string]any{"model": model}}
	}
	own := []Deployment{
		dep("omlx/a", "h1", "openai/a"), dep("ollama/q", "wt:ollama/q", "ollama_chat/q"),
		dep("alias/two", "wta:alias/two/1/omlx/a", "openai/a"), dep("alias/two", "wta:alias/two/2/omlx/b", "openai/b"),
	}
	for _, tc := range []struct {
		name    string
		extra   []Deployment
		aliases map[string]bool
		want    bool
	}{
		{"wt's rows", nil, nil, false},
		{"a catch-all as written", []Deployment{dep("*", "w", "openai/gpt-4o")}, nil, true},
		{"a prefix as written", []Deployment{dep("mtplx/*", "w", "custom/*")}, nil, true},
		{"a wildcard model only", []Deployment{dep("any", "w", "openrouter/*")}, nil, true},
		{"expanded", []Deployment{dep("omlx/gpt-6-luna", "w", "openai/gpt-4o"), dep("omlx/gpt-6-astra", "w", "openai/gpt-4o")}, nil, true},
		// model_group_alias lists the target's deployment again under the alias.
		{"a group alias", []Deployment{dep("vis", "h1", "openai/a")}, map[string]bool{"vis": true}, false},
		{"one id twice under one name", []Deployment{dep("omlx/a", "h1", "openai/a")}, nil, false},
	} {
		if got := HasWildcard(append(slices.Clone(own), tc.extra...), tc.aliases); got != tc.want {
			t.Errorf("%s: HasWildcard = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestHasWildcardIgnoresWtRows runs the ids wt really writes, for two models
// and an alias over both, through the wildcard check: a shared id would refuse
// every local-only request.
func TestHasWildcardIgnoresWtRows(t *testing.T) {
	cfg := discoveredCfg()
	var deps []Deployment
	var targets []config.AliasTarget
	for i, m := range cfg.Models {
		if !LocalModel(cfg, m) {
			continue
		}
		row, err := prepareModel(cfg, m)
		if err != nil {
			t.Fatal(err)
		}
		ensureRowParams(row)
		db, err := DBModelFromRow(row)
		if err != nil {
			t.Fatal(err)
		}
		deps = append(deps, Deployment{ModelName: db.ModelName, ID: db.ID, Params: db.Params})
		targets = append(targets, config.AliasTarget{Model: m.ID, Order: i + 1})
	}
	if len(targets) < 2 {
		t.Fatalf("%d local models, want at least 2", len(targets))
	}
	for _, id := range []string{"alias/one", "alias/two"} {
		rows, skips := DBModelsFromAlias(cfg, config.Alias{ID: id, Targets: targets}, allLive, testMasterKey)
		if len(rows) != len(targets) {
			t.Fatalf("%s: %d rows for %d targets, skipped %+v", id, len(rows), len(targets), skips)
		}
		for _, r := range rows {
			deps = append(deps, Deployment{ModelName: r.ModelName, ID: r.ID, Params: r.Params})
		}
	}
	if HasWildcard(deps, nil) {
		t.Errorf("wt's own rows count as a wildcard: %+v", deps)
	}
}

// TestDeploymentsUnreadable pins that a listing without its data is an error,
// not an empty proxy, and that no error quotes LiteLLM's answer, since these
// errors are logged.
func TestDeploymentsUnreadable(t *testing.T) {
	for name, body := range map[string]string{
		"no data": `{}`, "null data": `{"data":null}`, "data an object": `{"data":{"model_name":"SECRET"}}`,
		"not JSON": `SECRET`, "an error": "",
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if body == "" {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":"SECRET ` + testMasterKey + `"}`))
				return
			}
			_, _ = w.Write([]byte(body))
		}))
		got, err := (&AdminClient{BaseURL: srv.URL, Key: testMasterKey}).Deployments(context.Background())
		srv.Close()
		if err == nil || got != nil || strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), testMasterKey) {
			t.Errorf("%s: Deployments = %v, %v; want an error that quotes nothing", name, got, err)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"data":[]}`)) }))
	defer srv.Close()
	if got, err := (&AdminClient{BaseURL: srv.URL, Key: testMasterKey}).Deployments(context.Background()); err != nil || len(got) != 0 {
		t.Errorf("an empty listing = %v, %v", got, err)
	}
}
