package modelserver

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/buildinfo"
	"github.com/ohanaverse/local-ai-setup/wt/internal/catalog"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/localmodels"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/scores"
	"github.com/ohanaverse/local-ai-setup/wt/internal/scorestest"
	"github.com/ohanaverse/local-ai-setup/wt/internal/sessionreg"
)

var testNow = time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC)

func testCfg(models ...config.Model) *config.Config {
	return &config.Config{
		Providers: []config.Provider{
			{ID: "openrouter", Location: config.LocationCloud},
			{ID: "omlx", Location: config.LocationLocal},
			{ID: "llamacpp", Location: config.LocationLocal},
		},
		Models: models,
	}
}

func testSessions() *sessionreg.Registry {
	return sessionreg.New(time.Minute, func() time.Time { return testNow })
}

func rowByID(t *testing.T, c modelapi.Catalog, id string) modelapi.Row {
	t.Helper()
	for _, r := range c.Rows {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("no row %q in %+v", id, c.Rows)
	return modelapi.Row{}
}

func omlxEntry(id, name string, running bool) localmodels.Entry {
	return localmodels.Entry{ProviderID: "omlx", Artifact: name, ModelID: id, ModelName: name, Registered: true, Running: running, ArtifactKnown: true}
}

// TestCatalogStatesAndActions pins the state and action the wire row carries
// for a running local model, a stopped one, a cloud model and a local model
// whose provider has no start backend (blocked, with its reason).
func TestCatalogStatesAndActions(t *testing.T) {
	cfg := testCfg(
		config.Model{ID: "omlx/run", Family: "f", ProviderID: "omlx", ModelName: "run", Tags: []string{"moe"}},
		config.Model{ID: "omlx/idle", Family: "f", ProviderID: "omlx", ModelName: "idle"},
		config.Model{ID: "openrouter/c", Family: "f", ProviderID: "openrouter", ModelName: "c"},
		config.Model{ID: "llamacpp/x", Family: "f", ProviderID: "llamacpp", ModelName: "x"},
	)
	snap := localmodels.Snapshot{
		Entries: []localmodels.Entry{
			omlxEntry("omlx/run", "run", true), omlxEntry("omlx/idle", "idle", false),
			{ProviderID: "llamacpp", Artifact: "x", ModelID: "llamacpp/x", ModelName: "x", Registered: true, ArtifactKnown: true},
		},
		Providers: map[string]localmodels.Status{"omlx": localmodels.StatusOK},
	}
	c := BuildCatalog(cfg, snap, nil, testSessions(), nil, testNow, CatalogOptions{})
	for _, w := range []struct{ id, state, action string }{
		{"omlx/run", modelapi.StateRunning, modelapi.ActionLaunch},
		{"omlx/idle", modelapi.StateStopped, modelapi.ActionStart},
		{"openrouter/c", modelapi.StateStopped, modelapi.ActionLaunch},
		{"llamacpp/x", modelapi.StateBlocked, modelapi.ActionBlock},
	} {
		r := rowByID(t, c, w.id)
		if r.State != w.state || r.Action != w.action {
			t.Errorf("%s: state/action = %s/%s, want %s/%s", w.id, r.State, r.Action, w.state, w.action)
		}
		if r.GatewayID != w.id {
			t.Errorf("%s: GatewayID = %q, want the model id", w.id, r.GatewayID)
		}
	}
	if r := rowByID(t, c, "llamacpp/x"); r.BlockReason == "" {
		t.Error("blocked row has no block reason")
	}
	if c.Providers["omlx"] != "ok" || c.Generated != "2026-11-15T10:00:00Z" || c.Schema != modelapi.SchemaVersion {
		t.Errorf("header = %+v", c)
	}
	for i := 1; i < len(c.Rows); i++ {
		if c.Rows[i-1].ID > c.Rows[i].ID {
			t.Errorf("rows not sorted by id: %q before %q", c.Rows[i-1].ID, c.Rows[i].ID)
		}
	}
	for _, r := range c.Rows {
		if r.Tags == nil || r.Protocols == nil {
			t.Errorf("%s: Tags/Protocols nil, would marshal as null", r.ID)
		}
	}
}

// TestCatalogSkipsProfileRows pins that buildRows drops a slot-profile row
// handed to it beside a normal row, so no profile ever reaches the wire.
func TestCatalogSkipsProfileRows(t *testing.T) {
	cfg := testCfg()
	rows := []catalog.Row{
		{Model: config.Model{ID: "slot/profile", ProviderID: "openrouter"}, Location: config.LocationCloud, Profile: &catalog.ProfileRow{}},
		{Model: config.Model{ID: "openrouter/c", ProviderID: "openrouter", ModelName: "c"}, Location: config.LocationCloud},
	}
	got := buildRows(rows, cfg, nil, testSessions(), nil, testNow, CatalogOptions{})
	if len(got) != 1 || got[0].ID != "openrouter/c" {
		t.Errorf("rows = %+v, want only openrouter/c", got)
	}
}

// TestCatalogIncludesDiscoveredLocalModels pins that an inventory entry the
// registry does not know appears as a discovered, unregistered row.
func TestCatalogIncludesDiscoveredLocalModels(t *testing.T) {
	snap := localmodels.Snapshot{Entries: []localmodels.Entry{
		{ProviderID: "omlx", Artifact: "found", ModelID: "omlx/found", ModelName: "found", Running: true},
	}}
	c := BuildCatalog(testCfg(), snap, nil, testSessions(), nil, testNow, CatalogOptions{})
	r := rowByID(t, c, "omlx/found")
	if !r.Discovered || r.Registered || r.State != modelapi.StateRunning {
		t.Errorf("row = %+v, want discovered, unregistered, running", r)
	}
}

// TestCatalogContextIsTheRegistryWindowOnly pins that a row's stated window is
// the registry's context_window and nothing else: a scores entry's context
// ceiling with no registry window gives the 262144 default (source "default"),
// never the ceiling, a registry window is carried as "set" whatever the
// ceiling says, a larger ceiling changes nothing (#470), and a malformed
// registry value (config.MalformedContextTokens) reads as the default, never
// a negative number or the ceiling, on the wire. The score fields still come
// from the scores file beside it.
func TestCatalogContextIsTheRegistryWindowOnly(t *testing.T) {
	entry := func(ceiling int) scores.Entry {
		e := scorestest.Scored("S61", 61)
		e.Label, e.ContextCeiling = "standard", ceiling
		return e
	}
	b := scorestest.ForRows(t,
		scorestest.Row{Provider: "openrouter", Model: "host", Entry: entry(200000)},
		scorestest.Row{Provider: "openrouter", Model: "big", Entry: entry(1000000)},
		scorestest.Row{Provider: "openrouter", Model: "bigless", Entry: entry(1000000)},
		scorestest.Row{Provider: "openrouter", Model: "garbled", Entry: entry(200000)},
	)
	cfg := testCfg(
		config.Model{ID: "openrouter/host", Family: "f", ProviderID: "openrouter", ModelName: "host"},
		config.Model{ID: "openrouter/big", Family: "f", ProviderID: "openrouter", ModelName: "big", ContextWindow: 64000},
		config.Model{ID: "openrouter/bigless", Family: "f", ProviderID: "openrouter", ModelName: "bigless"},
		config.Model{ID: "openrouter/garbled", Family: "f", ProviderID: "openrouter", ModelName: "garbled", ContextWindow: config.MalformedContextTokens},
		config.Model{ID: "openrouter/none", Family: "f", ProviderID: "openrouter", ModelName: "none"},
	)
	c := BuildCatalog(cfg, localmodels.Snapshot{}, scoringOf(b), testSessions(), nil, testNow, CatalogOptions{})
	h, big, n := rowByID(t, c, "openrouter/host"), rowByID(t, c, "openrouter/big"), rowByID(t, c, "openrouter/none")
	if h.Context != 262144 || h.ContextSource != "default" {
		t.Errorf("host row window = %d/%q, want 262144/default (a context ceiling is not a window)", h.Context, h.ContextSource)
	}
	if h.ScoreDisplay != "S61" || h.ScoreSort == nil || *h.ScoreSort != 61 || h.ScoreLabel != "standard" ||
		h.Confidence != "high" || !h.ScoreRated {
		t.Errorf("host row = %+v, want the S61 score fields", h)
	}
	if h.IdentityName != scorestest.IdentityOf("openrouter", "host") {
		t.Errorf("host identity = %q", h.IdentityName)
	}
	if big.Context != 64000 || big.ContextSource != "set" || big.ScoreDisplay != "S61" {
		t.Errorf("registry row = %+v, want the registry's 64000 beside the score", big)
	}
	if got := rowByID(t, c, "openrouter/bigless").Context; got != 262144 {
		t.Errorf("a context ceiling gave context %d, want the 262144 default", got)
	}
	// A malformed registry value reads as the default on the wire too: no
	// negative context, and none borrowed from the ceiling beside it.
	g := rowByID(t, c, "openrouter/garbled")
	if g.Context != 262144 || g.ContextSource != "default" || g.ScoreDisplay != "S61" {
		t.Errorf("malformed-window row = %+v, want the 262144 default (never -1, never the ceiling 200000) and the score kept", g)
	}
	if raw, err := json.Marshal(g); err != nil || !strings.Contains(string(raw), `"context":262144`) || strings.Contains(string(raw), `"context":-1`) {
		t.Errorf("malformed-window row on the wire = %s (err %v), want context 262144 and never -1", raw, err)
	}
	if n.IdentityName != "" || n.IdentityFamily != "" || n.ScoreDisplay != "" || n.ScoreSort != nil || n.Confidence != "" || n.Context != 262144 {
		t.Errorf("unscored row = %+v, want no identity or score field and the default window", n)
	}
}

// TestCatalogSessionsCount pins that Sessions is the registry's live count
// for the model's gateway id.
func TestCatalogSessionsCount(t *testing.T) {
	cfg := testCfg(config.Model{ID: "openrouter/c", Family: "f", ProviderID: "openrouter", ModelName: "c"})
	reg := testSessions()
	for _, id := range []string{"s1", "s2"} {
		if err := reg.Register(id, []string{"openrouter/c"}); err != nil {
			t.Fatal(err)
		}
	}
	c := BuildCatalog(cfg, localmodels.Snapshot{}, nil, reg, nil, testNow, CatalogOptions{})
	if got := rowByID(t, c, "openrouter/c").Sessions; got != 2 {
		t.Errorf("Sessions = %d, want 2", got)
	}
}

// TestCatalogPriceAndProtocols pins that the price comes from the cost table
// and the protocols from the provider's effective list.
func TestCatalogPriceAndProtocols(t *testing.T) {
	in, out := 0.3, 1.2
	cfg := testCfg(config.Model{ID: "openrouter/c", Family: "f", ProviderID: "openrouter", ModelName: "c",
		Cost: config.ModelCost{InputPricePerMillion: &in, OutputPricePerMillion: &out}})
	r := rowByID(t, BuildCatalog(cfg, localmodels.Snapshot{}, nil, testSessions(), nil, testNow, CatalogOptions{}), "openrouter/c")
	if r.Price == nil || r.Price.Input == nil || *r.Price.Input != 0.3 || r.Price.Output == nil || *r.Price.Output != 1.2 || r.Price.Cache != nil {
		t.Errorf("price = %+v", r.Price)
	}
	if len(r.Protocols) != 1 || r.Protocols[0] != string(config.ProtocolOpenAIChat) {
		t.Errorf("protocols = %v, want the default", r.Protocols)
	}
}

// fixtureRows reads the catalog member of the contract fixture
// docs/contracts/model-api.sample.json as raw rows.
func fixtureRows(t *testing.T) []map[string]json.RawMessage {
	t.Helper()
	raw, err := os.ReadFile("../../../docs/contracts/model-api.sample.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx struct {
		Catalog struct {
			Rows []map[string]json.RawMessage `json:"rows"`
		} `json:"catalog"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	if len(fx.Catalog.Rows) == 0 {
		t.Fatal("the fixture has no catalog rows")
	}
	return fx.Catalog.Rows
}

// fixtureScores reads the catalog's scores object of the contract fixture.
func fixtureScores(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	raw, err := os.ReadFile("../../../docs/contracts/model-api.sample.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx struct {
		Catalog struct {
			Scores map[string]json.RawMessage `json:"scores"`
		} `json:"catalog"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	if len(fx.Catalog.Scores) == 0 {
		t.Fatal("the fixture catalog has no scores object")
	}
	return fx.Catalog.Scores
}

// TestCatalogJSONMatchesFixture pins the marshalled rows against the contract
// fixture docs/contracts/model-api.sample.json: the keys the server marshals
// across a catalog that exercises every optional field (identity keys, score
// fields including a local row's score_inherited, price, context, block
// reason, an alias row's kind and targets) are exactly the keys the fixture's
// rows use, so the fixture neither misses a key the server sends nor
// documents one it never sends; no key marshals as null.
func TestCatalogJSONMatchesFixture(t *testing.T) {
	want := map[string]bool{}
	for _, row := range fixtureRows(t) {
		for k := range row {
			want[k] = true
		}
	}
	// A local scored row with identity (score_inherited), a cloud row the
	// scorer lists but does not rate (every score key but score_rated), and
	// an alias over it.
	scored := scorestest.Scored("S61", 61)
	scored.Label, scored.Summary = "standard", "score 61 (2 sources)"
	unrated := scorestest.Scored("9", 9.3)
	unrated.Rated, unrated.Label, unrated.Summary = false, "unrated", "score 9 (2 sources)"
	sb := scorestest.ForRows(t,
		scorestest.Row{Provider: "openrouter", Model: "c", Entry: unrated},
		scorestest.Row{Provider: "omlx", Model: "l", Entry: scored},
	)
	in := 0.3
	cfg := testCfg(
		config.Model{ID: "openrouter/c", Family: "f", ProviderID: "openrouter", ModelName: "c", ContextWindow: 200000,
			Cost: config.ModelCost{InputPricePerMillion: &in}},
		config.Model{ID: "acme/m", Family: "f", ProviderID: "acme", ModelName: "m"},
		config.Model{ID: "nat/m", Family: "f", ProviderID: "nat", ModelName: "m", Native: true},
		config.Model{ID: "omlx/l", Family: "f", ProviderID: "omlx", ModelName: "l"},
	)
	cfg.Providers = append(cfg.Providers, config.Provider{ID: "acme", Location: config.LocationCloud},
		config.Provider{ID: "nat", Location: config.LocationCloud})
	cfg.Models[0].Cost.TimePrices = []config.TimePrice{{Label: "night", Timezone: "UTC"}}
	cfg.Aliases = []config.Alias{
		{ID: "alias/x", Targets: []config.AliasTarget{{Model: "openrouter/c", Order: 1}, {Model: "acme/m", Order: 2}}},
		{ID: "alias/old-x", RedirectTo: "alias/x"},
	}
	snap := localmodels.Snapshot{
		Entries:   []localmodels.Entry{omlxEntry("omlx/l", "l", true)},
		Providers: map[string]localmodels.Status{"omlx": localmodels.StatusOK},
	}
	b, err := json.Marshal(BuildCatalog(cfg, snap, scoringOf(sb), testSessions(), map[string]bool{"acme/m": true}, testNow, CatalogOptions{}))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Rows   []map[string]json.RawMessage `json:"rows"`
		Scores map[string]json.RawMessage   `json:"scores"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.Scores == nil {
		t.Error("the catalog has no scores object")
	}
	for k := range fixtureScores(t) {
		if _, ok := got.Scores[k]; !ok {
			t.Errorf("the fixture documents scores key %q the server never marshals", k)
		}
	}
	// The fixture shows a healthy status, so `problem` is the one scores key
	// it may leave out; every other marshalled key must be documented.
	docScores := fixtureScores(t)
	for k := range got.Scores {
		if _, ok := docScores[k]; !ok && k != "problem" {
			t.Errorf("the server marshals scores key %q the fixture does not document", k)
		}
	}
	have := map[string]bool{}
	for _, row := range got.Rows {
		for k, v := range row {
			have[k] = true
			if string(v) == "null" {
				t.Errorf("key %q marshalled as null", k)
			}
		}
	}
	for k := range want {
		if !have[k] {
			t.Errorf("the fixture documents row key %q the server never marshals", k)
		}
	}
	for k := range have {
		if !want[k] {
			t.Errorf("the server marshals row key %q the fixture does not document", k)
		}
	}
}

// TestFixtureRowsAgreeWithServerRules pins that the fixture's rows obey the
// rules the server applies, so a client built from the fixture does not learn
// a contract the server breaks: gateway_id equals id (empty for a native row), a row is registered xor
// discovered, a blocked row is exactly a block action with a reason, a running
// row launches, and the ping is what the server answers.
func TestFixtureRowsAgreeWithServerRules(t *testing.T) {
	str := func(row map[string]json.RawMessage, k string) string {
		var v string
		_ = json.Unmarshal(row[k], &v)
		return v
	}
	boolean := func(row map[string]json.RawMessage, k string) bool {
		var v bool
		_ = json.Unmarshal(row[k], &v)
		return v
	}
	states := map[string]bool{}
	rows := fixtureRows(t)
	byID := map[string]map[string]json.RawMessage{}
	for _, row := range rows {
		byID[str(row, "id")] = row
	}
	has := func(row map[string]json.RawMessage, k string) bool { _, ok := row[k]; return ok }
	// scoreOf is a row's score as an alias copies it (scoreRank): -Inf for a
	// row with no score_display, -MaxFloat64 for a display with no
	// score_sort, else the sort; and the keys an alias row must repeat.
	scoreOf := func(row map[string]json.RawMessage) float64 {
		if !has(row, "score_display") {
			return math.Inf(-1)
		}
		if !has(row, "score_sort") {
			return -math.MaxFloat64
		}
		var v float64
		_ = json.Unmarshal(row["score_sort"], &v)
		return v
	}
	for _, row := range rows {
		id := str(row, "id")
		states[str(row, "state")] = true
		// Score rules (Contract sections 3 and 4).
		if has(row, "score_sort") && !has(row, "score_display") {
			t.Errorf("%s: score_sort without score_display", id)
		}
		if has(row, "score_rated") && !has(row, "score_display") {
			t.Errorf("%s: score_rated without score_display", id)
		}
		if has(row, "identity_family") && !has(row, "identity_name") {
			t.Errorf("%s: identity_family without identity_name", id)
		}
		if boolean(row, "score_inherited") && (str(row, "location") != "local" || !has(row, "identity_name")) {
			t.Errorf("%s: score_inherited needs a local row with identity", id)
		}
		if str(row, "kind") == modelapi.KindAlias {
			for _, k := range []string{"identity_name", "identity_family", "score_inherited"} {
				if has(row, k) {
					t.Errorf("%s: an alias row carries %q", id, k)
				}
			}
			// The copy rule: the lowest-sort target among the lowest-order ones.
			var targets []struct {
				ID    string `json:"id"`
				Order int    `json:"order"`
			}
			if err := json.Unmarshal(row["targets"], &targets); err != nil || len(targets) == 0 {
				t.Fatalf("%s: targets = %s (%v)", id, row["targets"], err)
			}
			lowest := targets[0].Order
			for _, tg := range targets {
				lowest = min(lowest, tg.Order)
			}
			var pick map[string]json.RawMessage
			for _, tg := range targets {
				if tg.Order != lowest {
					continue
				}
				src, ok := byID[tg.ID]
				if !ok {
					t.Fatalf("%s: target %s is not a fixture row", id, tg.ID)
				}
				if pick == nil || scoreOf(src) < scoreOf(pick) {
					pick = src
				}
			}
			for _, k := range []string{"score_display", "score_sort", "score_label", "score_summary", "score_rated", "confidence"} {
				if has(row, k) != has(pick, k) || string(row[k]) != string(pick[k]) {
					t.Errorf("%s: %s = %s, want the copy of %s's %s", id, k, row[k], str(pick, "id"), pick[k])
				}
			}
		}
		if want := id; boolean(row, "native") {
			want = ""
			if str(row, "gateway_id") != want {
				t.Errorf("%s: a native row has gateway_id %q, want empty", id, str(row, "gateway_id"))
			}
		} else if str(row, "gateway_id") != want {
			t.Errorf("%s: gateway_id %q differs from id", id, str(row, "gateway_id"))
		}
		if boolean(row, "registered") == boolean(row, "discovered") {
			t.Errorf("%s: registered and discovered must differ", id)
		}
		blocked := str(row, "state") == modelapi.StateBlocked
		if blocked != (str(row, "action") == modelapi.ActionBlock) {
			t.Errorf("%s: state %q and action %q disagree about blocking", id, str(row, "state"), str(row, "action"))
		}
		if _, has := row["block_reason"]; has != blocked {
			t.Errorf("%s: block_reason present = %v, want %v", id, has, blocked)
		}
		if str(row, "state") == modelapi.StateRunning && str(row, "action") != modelapi.ActionLaunch {
			t.Errorf("%s: a running row must launch", id)
		}
	}
	for _, s := range []string{modelapi.StateRunning, modelapi.StateLoading, modelapi.StateStopped, modelapi.StateBlocked, modelapi.StateUnknown} {
		if !states[s] {
			t.Errorf("the fixture has no row in state %q", s)
		}
	}
	// The fixture's ping shows the mode on and TLS off on its certificate's
	// dates (both fields are omitted otherwise).
	srv, err := NewServer(Options{Listen: "127.0.0.1:0", Token: "t", IdleGrace: time.Minute, SubscriptionPassthrough: true,
		TLSOff: "certificate expired 2026-11-01",
		Build:  buildinfo.Info{Version: "v0.1.0-5-gabcdef1", Commit: "abcdef1234567890abcdef1234567890abcdef12"}}, (&fakeLife{}).deps(serverCfg()))
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/control/v1/ping", nil)
	req.Header.Set("Authorization", "Bearer t")
	srv.Handler().ServeHTTP(rec, req)
	raw, err := os.ReadFile("../../../docs/contracts/model-api.sample.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx struct {
		Ping modelapi.Ping `json:"ping"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	var got modelapi.Ping
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if fx.Ping.Schema != modelapi.SchemaVersion {
		t.Errorf("fixture ping schema = %d, want %d", fx.Ping.Schema, modelapi.SchemaVersion)
	}
	// The grants are a pointer: compare what they hold, then the rest.
	gg, fg := got.TokenGrants, fx.Ping.TokenGrants
	if gg == nil || fg == nil || *gg != *fg {
		t.Errorf("server ping token_grants = %+v, fixture = %+v", gg, fg)
	}
	got.TokenGrants, fx.Ping.TokenGrants = nil, nil
	if got != fx.Ping {
		t.Errorf("server ping = %+v, fixture ping = %+v", got, fx.Ping)
	}
}

// TestCatalogUnmappedCloudRowIsBlocked pins that a cloud row whose provider
// has no LiteLLM mapping reaches the wire as blocked with a reason saying so,
// since the gateway cannot route it and a client must not offer it as ready.
func TestCatalogUnmappedCloudRowIsBlocked(t *testing.T) {
	cfg := testCfg(config.Model{ID: "acme/m", Family: "f", ProviderID: "acme", ModelName: "m"})
	cfg.Providers = append(cfg.Providers, config.Provider{ID: "acme", Location: config.LocationCloud})
	c := BuildCatalog(cfg, localmodels.Snapshot{}, nil, testSessions(), nil, testNow, CatalogOptions{})
	r := rowByID(t, c, "acme/m")
	if r.State != modelapi.StateBlocked || r.Action != modelapi.ActionBlock {
		t.Fatalf("state/action = %s/%s, want blocked/block", r.State, r.Action)
	}
	if !strings.Contains(r.BlockReason, "no LiteLLM mapping") || strings.Contains(r.BlockReason, "wt litellm off") {
		t.Errorf("block_reason = %q, want it to say the provider has no LiteLLM mapping", r.BlockReason)
	}
}

// TestCatalogNativeRowHasNoGatewayID pins that a native model reaches the
// wire flagged native with an empty gateway_id, since it never goes through
// the gateway, while its id stays set.
func TestCatalogNativeRowHasNoGatewayID(t *testing.T) {
	cfg := testCfg(config.Model{ID: "nat/m", Family: "f", ProviderID: "nat", ModelName: "m", Native: true})
	cfg.Providers = append(cfg.Providers, config.Provider{ID: "nat", Location: config.LocationCloud})
	r := rowByID(t, BuildCatalog(cfg, localmodels.Snapshot{}, nil, testSessions(), nil, testNow, CatalogOptions{}), "nat/m")
	if !r.Native || r.GatewayID != "" || r.ID != "nat/m" {
		t.Errorf("row = %+v, want native, empty gateway id, id nat/m", r)
	}
}

// TestCatalogOrderFollowsRegistry pins that a row's order is its registry
// index though rows sort by id, and a discovered row takes the next index, so
// a client can list models the way the registry does.
func TestCatalogOrderFollowsRegistry(t *testing.T) {
	cfg := testCfg(
		config.Model{ID: "openrouter/z", Family: "f", ProviderID: "openrouter", ModelName: "z"},
		config.Model{ID: "openrouter/a", Family: "f", ProviderID: "openrouter", ModelName: "a"},
	)
	snap := localmodels.Snapshot{Entries: []localmodels.Entry{
		{ProviderID: "omlx", Artifact: "found", ModelID: "omlx/found", ModelName: "found", Running: true},
	}}
	c := BuildCatalog(cfg, snap, nil, testSessions(), nil, testNow, CatalogOptions{})
	for id, want := range map[string]int{"openrouter/z": 0, "openrouter/a": 1, "omlx/found": 2} {
		if got := rowByID(t, c, id).Order; got != want {
			t.Errorf("%s: order = %d, want %d", id, got, want)
		}
	}
	if c.Rows[0].ID != "omlx/found" {
		t.Errorf("rows are not sorted by id: first is %q", c.Rows[0].ID)
	}
}

// TestCatalogRoutedFlag pins that a routed map sets every row's flag: true
// for an id in it, false for one not, and false everywhere for an empty
// non-nil map.
func TestCatalogRoutedFlag(t *testing.T) {
	cfg := testCfg(
		config.Model{ID: "openrouter/a", Family: "f", ProviderID: "openrouter", ModelName: "a"},
		config.Model{ID: "openrouter/b", Family: "f", ProviderID: "openrouter", ModelName: "b"},
	)
	c := BuildCatalog(cfg, localmodels.Snapshot{}, nil, testSessions(), map[string]bool{"openrouter/a": true}, testNow, CatalogOptions{})
	if a, b := rowByID(t, c, "openrouter/a").Routed, rowByID(t, c, "openrouter/b").Routed; a == nil || !*a || b == nil || *b {
		t.Errorf("routed a/b = %v/%v, want true/false", a, b)
	}
	for _, r := range BuildCatalog(cfg, localmodels.Snapshot{}, nil, testSessions(), map[string]bool{}, testNow, CatalogOptions{}).Rows {
		if r.Routed == nil || *r.Routed {
			t.Errorf("%s: routed = %v, want false for an empty map", r.ID, r.Routed)
		}
	}
}

// TestCatalogHandlerEmitsRouted pins that the catalog HANDLER, not only
// BuildCatalog, writes "routed":true for a routed row and "routed":false for
// an unrouted one on the wire when RoutedIDs succeeds.
func TestCatalogHandlerEmitsRouted(t *testing.T) {
	f := &fakeLife{snap: serverSnap("omlx/a", "omlx/b")}
	d := f.deps(serverCfg())
	d.RoutedIDs = func(context.Context) (map[string]bool, error) {
		return map[string]bool{"omlx/a": true}, nil
	}
	s, err := NewServer(Options{Listen: "127.0.0.1:0", Token: testToken, IdleGrace: time.Hour}, d)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	st, b := call(t, ts, "GET", "/control/v1/catalog", "")
	if st != 200 {
		t.Fatalf("catalog = %d %s", st, b)
	}
	var raw struct {
		Rows []map[string]json.RawMessage `json:"rows"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range raw.Rows {
		var id string
		_ = json.Unmarshal(r["id"], &id)
		got[id] = string(r["routed"])
	}
	if got["omlx/a"] != "true" || got["omlx/b"] != "false" {
		t.Errorf("routed on the wire a/b = %q/%q, want true/false", got["omlx/a"], got["omlx/b"])
	}
}

// TestCatalogRoutedUnknownWhenLiteLLMFails pins that when LiteLLM cannot be
// asked every Routed is nil and the JSON has no routed key. During a LiteLLM
// restart the catalog must not say "nothing is routed", or every client would
// start every running model.
func TestCatalogRoutedUnknownWhenLiteLLMFails(t *testing.T) {
	f := &fakeLife{snap: serverSnap("omlx/a")}
	d := f.deps(serverCfg())
	d.RoutedIDs = func(context.Context) (map[string]bool, error) { return nil, errors.New("proxy down") }
	s, err := NewServer(Options{Listen: "127.0.0.1:0", Token: testToken, IdleGrace: time.Hour}, d)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	st, b := call(t, ts, "GET", "/control/v1/catalog", "")
	if st != 200 {
		t.Fatalf("catalog = %d %s", st, b)
	}
	var c modelapi.Catalog
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	for _, r := range c.Rows {
		if r.Routed != nil {
			t.Errorf("%s: routed = %v, want nil", r.ID, *r.Routed)
		}
	}
	if strings.Contains(string(b), `"routed"`) {
		t.Errorf("the JSON carries a routed key: %s", b)
	}
}

// TestResolveCarriesRouted pins R7: resolve answers a running unrouted local
// row with routed:false and omits the key when RoutedIDs errors, so a -M pin
// can tell "add the route" from "could not ask".
func TestResolveCarriesRouted(t *testing.T) {
	var fail atomic.Bool
	f := &fakeLife{snap: serverSnap("omlx/a")}
	d := f.deps(serverCfg())
	d.RoutedIDs = func(context.Context) (map[string]bool, error) {
		if fail.Load() {
			return nil, errors.New("proxy down")
		}
		return map[string]bool{}, nil
	}
	s, err := NewServer(Options{Listen: "127.0.0.1:0", Token: testToken, IdleGrace: time.Hour}, d)
	if err != nil {
		t.Fatal(err)
	}
	s.routedTTL = 0
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	_, b := call(t, ts, "GET", "/control/v1/resolve?model=omlx%2Fa", "")
	if !strings.Contains(string(b), `"routed":false`) {
		t.Errorf("resolve = %s, want routed:false", b)
	}
	fail.Store(true)
	_, b = call(t, ts, "GET", "/control/v1/resolve?model=omlx%2Fa", "")
	if strings.Contains(string(b), `"routed"`) {
		t.Errorf("resolve = %s, want no routed key", b)
	}
}

// TestCatalogAndResolveReadTheScoringSeam pins the handlers' wiring: GET
// catalog and GET resolve each take one read of Deps.Scoring and put its
// score fields on the row, and the catalog carries its scores status. Without
// it the rows would build right in BuildCatalog's tests and still reach a
// session with no score.
func TestCatalogAndResolveReadTheScoringSeam(t *testing.T) {
	b := scorestest.ForRows(t, scorestest.Row{Provider: "omlx", Model: "a", Entry: scorestest.Scored("S42", 42)})
	var reads atomic.Int32
	f := &fakeLife{snap: serverSnap("omlx/a")}
	d := f.deps(serverCfg())
	d.Scoring = func() Scoring {
		reads.Add(1)
		return *scoringOf(b)
	}
	s, err := NewServer(Options{Listen: "127.0.0.1:0", Token: testToken, IdleGrace: time.Hour}, d)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	_, raw := call(t, ts, "GET", "/control/v1/catalog", "")
	var cat modelapi.Catalog
	if err := json.Unmarshal(raw, &cat); err != nil {
		t.Fatal(err)
	}
	if r := rowByID(t, cat, "omlx/a"); r.ScoreDisplay != "S42" || !r.ScoreInherited || r.IdentityName != scorestest.IdentityOf("omlx", "a") {
		t.Errorf("catalog row = %+v, want S42, inherited, with its identity", r)
	}
	if cat.Scores.Scorer != "test" {
		t.Errorf("catalog scores = %+v, want the seam's status", cat.Scores)
	}
	_, raw = call(t, ts, "GET", "/control/v1/resolve?model=omlx%2Fa", "")
	var row modelapi.Row
	if err := json.Unmarshal(raw, &row); err != nil {
		t.Fatal(err)
	}
	if row.ScoreDisplay != "S42" || row.ScoreSort == nil || *row.ScoreSort != 42 {
		t.Errorf("resolve row = %+v, want S42", row)
	}
	if n := reads.Load(); n != 2 {
		t.Errorf("Deps.Scoring read %d times, want once per request (2)", n)
	}
}

// TestRoutedIDsAreCachedBriefly pins that a burst of catalog calls asks
// LiteLLM once per routedTTL, and that a failure is cached too, so a down
// proxy is not hammered by every client poll.
func TestRoutedIDsAreCachedBriefly(t *testing.T) {
	var calls int
	var failNext bool
	clock := testNow
	f := &fakeLife{snap: serverSnap()}
	d := f.deps(serverCfg())
	d.Now = func() time.Time { return clock }
	d.RoutedIDs = func(context.Context) (map[string]bool, error) {
		calls++
		if failNext {
			return nil, errors.New("down")
		}
		return map[string]bool{}, nil
	}
	s, err := NewServer(Options{Listen: "127.0.0.1:0", Token: testToken, IdleGrace: time.Hour}, d)
	if err != nil {
		t.Fatal(err)
	}
	s.routedTTL = 2 * time.Second
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	get := func() { call(t, ts, "GET", "/control/v1/catalog", "") }
	get()
	clock = clock.Add(time.Second)
	get()
	if calls != 1 {
		t.Fatalf("calls inside the ttl = %d, want 1", calls)
	}
	clock = clock.Add(2 * time.Second)
	failNext = true
	get()
	clock = clock.Add(time.Second)
	get()
	if calls != 2 {
		t.Errorf("calls = %d, want 2 (the failure is cached too)", calls)
	}
}

// TestRoutedCacheIsDroppedWhenAJobEnds pins that a start or stop job ends
// with the cached gateway list dropped: the job has just written or removed a
// route, so a catalog read inside routedTTL must ask LiteLLM again, or a model
// that just came up reads as running and unrouted (a client's "needs a
// start").
func TestRoutedCacheIsDroppedWhenAJobEnds(t *testing.T) {
	var calls int
	f := &fakeLife{snap: serverSnap()}
	d := f.deps(serverCfg())
	d.RoutedIDs = func(context.Context) (map[string]bool, error) {
		calls++
		return map[string]bool{}, nil
	}
	s, err := NewServer(Options{Listen: "127.0.0.1:0", Token: testToken, IdleGrace: time.Hour}, d)
	if err != nil {
		t.Fatal(err)
	}
	s.routedTTL = time.Hour
	s.routed(context.Background())
	s.routed(context.Background())
	if calls != 1 {
		t.Fatalf("calls inside the ttl = %d, want 1", calls)
	}
	res := s.invalidatingRouted(func(context.Context, func(string)) modelapi.JobResult {
		return modelapi.JobResult{OK: true}
	})(context.Background(), func(string) {})
	if !res.OK {
		t.Fatalf("the wrapped job's result = %+v, want it passed through", res)
	}
	s.routed(context.Background())
	if calls != 2 {
		t.Errorf("calls after the job = %d, want 2 (the cache dropped)", calls)
	}
}

// TestCatalogUnratedScoreIsKept pins that an unrated-but-scored entry still
// reaches the wire (its display, sort and label say how it compares) with
// score_rated false: a reader must not mistake it for a rated score.
func TestCatalogUnratedScoreIsKept(t *testing.T) {
	e := scorestest.Scored("9", 44)
	e.Rated, e.Label = false, "quick"
	b := scorestest.ForRows(t, scorestest.Row{Provider: "openrouter", Model: "c", Entry: e})
	cfg := testCfg(config.Model{ID: "openrouter/c", Family: "f", ProviderID: "openrouter", ModelName: "c"})
	r := rowByID(t, BuildCatalog(cfg, localmodels.Snapshot{}, scoringOf(b), testSessions(), nil, testNow, CatalogOptions{}), "openrouter/c")
	if r.ScoreDisplay != "9" || r.ScoreSort == nil || *r.ScoreSort != 44 || r.ScoreLabel != "quick" {
		t.Errorf("score fields = %q/%v/%q, want 9/44/quick", r.ScoreDisplay, r.ScoreSort, r.ScoreLabel)
	}
	if r.ScoreRated {
		t.Error("score_rated is true for an unrated entry")
	}
}

// TestCatalogScoreFieldsPerRowKind pins the join rules of Contract section 4
// on each kind of row: a scored local row is marked score_inherited and a
// scored cloud row is not; a "-" entry gives a row its identity keys and no
// score field at all (R-A3, addendum 19); a row the catalog lists with no
// entry gets only its identity keys; an unlisted row gets nothing; and the
// catalog's scores status is the host's wire form of the Result. A wrong rule
// here shows a score a model does not have, or hides where one came from.
func TestCatalogScoreFieldsPerRowKind(t *testing.T) {
	local := scorestest.Scored("S50", 50)
	local.Summary = "score 50 (2 sources)"
	b := scorestest.ForRows(t,
		scorestest.Row{Provider: "omlx", Model: "loc", Entry: local},
		scorestest.Row{Provider: "openrouter", Model: "cl", Entry: scorestest.Scored("D70", 70)},
		scorestest.Row{Provider: "omlx", Model: "dash", Entry: scorestest.Dash()},
		scorestest.Row{Provider: "omlx", Model: "bare", NoEntry: true},
	)
	cfg := testCfg(
		config.Model{ID: "omlx/loc", Family: "f", ProviderID: "omlx", ModelName: "loc"},
		config.Model{ID: "openrouter/cl", Family: "f", ProviderID: "openrouter", ModelName: "cl"},
		config.Model{ID: "omlx/dash", Family: "f", ProviderID: "omlx", ModelName: "dash"},
		config.Model{ID: "omlx/bare", Family: "f", ProviderID: "omlx", ModelName: "bare"},
		config.Model{ID: "omlx/out", Family: "f", ProviderID: "omlx", ModelName: "out"},
	)
	snap := localmodels.Snapshot{
		Entries:   []localmodels.Entry{omlxEntry("omlx/loc", "loc", true), omlxEntry("omlx/dash", "dash", true), omlxEntry("omlx/bare", "bare", true), omlxEntry("omlx/out", "out", true)},
		Providers: map[string]localmodels.Status{"omlx": localmodels.StatusOK},
	}
	c := BuildCatalog(cfg, snap, scoringOf(b), testSessions(), nil, testNow, CatalogOptions{})

	l := rowByID(t, c, "omlx/loc")
	if l.ScoreDisplay != "S50" || l.ScoreSort == nil || *l.ScoreSort != 50 || l.ScoreSummary != "score 50 (2 sources)" || !l.ScoreRated || !l.ScoreInherited {
		t.Errorf("scored local row = %+v, want S50, its summary, rated and inherited", l)
	}
	if l.IdentityName != scorestest.IdentityOf("omlx", "loc") || l.IdentityFamily != "test" {
		t.Errorf("scored local row identity = %q/%q", l.IdentityName, l.IdentityFamily)
	}
	cl := rowByID(t, c, "openrouter/cl")
	if cl.ScoreDisplay != "D70" || !cl.ScoreRated || cl.ScoreInherited {
		t.Errorf("scored cloud row = %+v, want D70, rated, not inherited", cl)
	}
	d := rowByID(t, c, "omlx/dash")
	if d.IdentityName != scorestest.IdentityOf("omlx", "dash") || d.IdentityFamily != "test" {
		t.Errorf("dash row identity = %q/%q, want its identity keys", d.IdentityName, d.IdentityFamily)
	}
	if d.ScoreDisplay != "" || d.ScoreSort != nil || d.ScoreLabel != "" || d.ScoreSummary != "" || d.ScoreRated || d.Confidence != "" || d.ScoreInherited {
		t.Errorf("dash row = %+v, want no score field and not inherited", d)
	}
	bare := rowByID(t, c, "omlx/bare")
	if bare.IdentityName != scorestest.IdentityOf("omlx", "bare") || bare.ScoreDisplay != "" || bare.ScoreSort != nil || bare.Confidence != "" || bare.ScoreInherited {
		t.Errorf("no-entry row = %+v, want its identity keys only", bare)
	}
	out := rowByID(t, c, "omlx/out")
	if out.IdentityName != "" || out.IdentityFamily != "" || out.ScoreDisplay != "" || out.ScoreSort != nil || out.ScoreInherited {
		t.Errorf("unlisted row = %+v, want nothing", out)
	}
	if want := scoresInfoWire(b.Result); c.Scores != want || c.Scores.Scorer != "test" {
		t.Errorf("Scores = %+v, want %+v", c.Scores, want)
	}
}

// TestCatalogClampsScorerStrings pins the host's own clamp (Contract section
// 3): whatever a Joiner hands the catalog, each score string goes on the wire
// as one printable line within its cap, and a confidence outside the four
// known words is dropped. A display that cleans to nothing drops the whole
// score cell (an empty display beside a sort would read as a score with no
// text) while the row keeps its identity. The scores parser refuses such
// entries, so this test hand-builds the Joiner: the host must not trust that.
func TestCatalogClampsScorerStrings(t *testing.T) {
	cfg := testCfg(config.Model{ID: "openrouter/c", Family: "f", ProviderID: "openrouter", ModelName: "c"})
	e := scores.Entry{
		Display: "ABCDEF\x1bGHIJKL", Sort: 12, HasSort: true, Rated: true,
		Label:      strings.Repeat("l", 30),
		Summary:    strings.Repeat("s", 60) + "\n" + strings.Repeat("t", 69),
		Confidence: "bogus",
	}
	if n := len([]rune(e.Display)); n != 13 {
		t.Fatalf("display fixture has %d runes, want 13", n)
	}
	r := rowByID(t, BuildCatalog(cfg, localmodels.Snapshot{}, joinOne("openrouter", "c", "m", "f", e), testSessions(), nil, testNow, CatalogOptions{}), "openrouter/c")
	if r.ScoreDisplay != "ABCDEFGHIJKL" {
		t.Errorf("display = %q, want the 12 printable runes", r.ScoreDisplay)
	}
	if n := len([]rune(r.ScoreLabel)); n != modelapi.MaxScoreLabel {
		t.Errorf("label has %d runes, want %d", n, modelapi.MaxScoreLabel)
	}
	if n := len([]rune(r.ScoreSummary)); n != modelapi.MaxScoreSummary || strings.ContainsAny(r.ScoreSummary, "\n\r") {
		t.Errorf("summary = %q (%d runes), want one line of %d", r.ScoreSummary, n, modelapi.MaxScoreSummary)
	}
	if r.Confidence != "" {
		t.Errorf("confidence = %q, want an unknown word dropped", r.Confidence)
	}
	if r.ScoreSort == nil || *r.ScoreSort != 12 || !r.ScoreRated {
		t.Errorf("sort/rated = %v/%v, want 12/true", r.ScoreSort, r.ScoreRated)
	}

	e.Display = "\x1b\x00\x07"
	r = rowByID(t, BuildCatalog(cfg, localmodels.Snapshot{}, joinOne("openrouter", "c", "m", "f", e), testSessions(), nil, testNow, CatalogOptions{}), "openrouter/c")
	if r.ScoreDisplay != "" || r.ScoreSort != nil || r.ScoreLabel != "" || r.ScoreSummary != "" || r.ScoreRated || r.Confidence != "" || r.ScoreInherited {
		t.Errorf("control-only display row = %+v, want every score field empty", r)
	}
	if r.IdentityName != "m" || r.IdentityFamily != "f" {
		t.Errorf("control-only display row identity = %q/%q, want m/f", r.IdentityName, r.IdentityFamily)
	}
}

// TestCatalogScoreSortNeedsAFiniteSort pins Ruling P2 on the wire: a scored
// entry with no sort keeps its display but sends no score_sort (it sorts
// last), and a non-finite sort a Joiner hands over is never sent either
// (JSON cannot carry it, and the whole catalog would fail to marshal).
func TestCatalogScoreSortNeedsAFiniteSort(t *testing.T) {
	cfg := testCfg(config.Model{ID: "openrouter/c", Family: "f", ProviderID: "openrouter", ModelName: "c"})
	res := scores.Parse([]byte(`schema = 1
scorer = "test"
generated_at = "2026-11-29T12:00:00Z"

[[models]]
identity_name = "`+scorestest.IdentityOf("openrouter", "c")+`"
display = "S?"
`), scorestest.ForRows(t, scorestest.Row{Provider: "openrouter", Model: "c", Entry: scorestest.Scored("S1", 1)}).Catalog)
	j, _ := res.Index.Lookup(scorestest.IdentityOf("openrouter", "c"))
	if j.HasSort || j.Display != "S?" {
		t.Fatalf("parsed entry %+v, want a kept display with no sort", j)
	}
	sc := joinOne("openrouter", "c", "m", "f", j)
	r := rowByID(t, BuildCatalog(cfg, localmodels.Snapshot{}, sc, testSessions(), nil, testNow, CatalogOptions{}), "openrouter/c")
	if r.ScoreDisplay != "S?" || r.ScoreSort != nil {
		t.Errorf("no-sort row = %q/%v, want S? and no sort", r.ScoreDisplay, r.ScoreSort)
	}

	inf := scorestest.Scored("S9", math.Inf(1))
	c := BuildCatalog(cfg, localmodels.Snapshot{}, joinOne("openrouter", "c", "m", "f", inf), testSessions(), nil, testNow, CatalogOptions{})
	if r := rowByID(t, c, "openrouter/c"); r.ScoreDisplay != "S9" || r.ScoreSort != nil {
		t.Errorf("infinite-sort row = %q/%v, want S9 and no sort", r.ScoreDisplay, r.ScoreSort)
	}
	if _, err := json.Marshal(c); err != nil {
		t.Errorf("the catalog does not marshal: %v", err)
	}
}

// TestCatalogNilScoringIsEmpty pins R-A1's nil case: a catalog built with no
// Scoring, or the zero one (Deps.Scoring unset), puts no identity or score
// key on any row and an empty scores status, without a panic.
func TestCatalogNilScoringIsEmpty(t *testing.T) {
	cfg := testCfg(
		config.Model{ID: "openrouter/c", Family: "f", ProviderID: "openrouter", ModelName: "c"},
		config.Model{ID: "omlx/a", Family: "f", ProviderID: "omlx", ModelName: "a"},
	)
	for name, sc := range map[string]*Scoring{"nil": nil, "zero": {}} {
		c := BuildCatalog(cfg, aliasSnap(true), sc, testSessions(), nil, testNow, CatalogOptions{})
		if c.Scores != (modelapi.ScoresInfo{}) {
			t.Errorf("%s: Scores = %+v, want empty", name, c.Scores)
		}
		raw, err := json.Marshal(c.Rows)
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"identity_", "score_", "confidence"} {
			if strings.Contains(string(raw), `"`+key) {
				t.Errorf("%s: rows carry a %q key: %s", name, key, raw)
			}
		}
	}
}

// TestCatalogTimePricedFlag pins that a model with time-windowed prices says
// so on its price, so a client shows the figure as the one in force now.
func TestCatalogTimePricedFlag(t *testing.T) {
	in := 1.0
	cfg := testCfg(config.Model{ID: "openrouter/c", Family: "f", ProviderID: "openrouter", ModelName: "c",
		Cost: config.ModelCost{InputPricePerMillion: &in, TimePrices: []config.TimePrice{{Label: "night", Timezone: "UTC"}}}})
	r := rowByID(t, BuildCatalog(cfg, localmodels.Snapshot{}, nil, testSessions(), nil, testNow, CatalogOptions{}), "openrouter/c")
	if r.Price == nil || !r.Price.TimePriced {
		t.Errorf("price = %+v, want time_priced", r.Price)
	}
}

// TestCatalogPricingStamp pins the catalog's pricing object: present exactly
// when a model is OpenRouter-priced, carrying the newest stamp, and without
// an updated time when the prices were never refreshed.
func TestCatalogPricingStamp(t *testing.T) {
	stamp := testNow.Add(-72 * time.Hour)
	stamped := config.Model{ID: "openrouter/c", Family: "f", ProviderID: "openrouter", ModelName: "c", PricingUpdatedAt: stamp}
	c := BuildCatalog(testCfg(stamped), localmodels.Snapshot{}, nil, testSessions(), nil, testNow, CatalogOptions{})
	if c.Pricing == nil || c.Pricing.Updated != stamp.Format(time.RFC3339) {
		t.Errorf("pricing = %+v, want updated %s", c.Pricing, stamp.Format(time.RFC3339))
	}
	other := config.Model{ID: "omlx/x", Family: "f", ProviderID: "omlx", ModelName: "x"}
	if c := BuildCatalog(testCfg(other), localmodels.Snapshot{}, nil, testSessions(), nil, testNow, CatalogOptions{}); c.Pricing != nil {
		t.Errorf("pricing = %+v, want nil with no OpenRouter model", c.Pricing)
	}
	unstamped := config.Model{ID: "openrouter/c", Family: "f", ProviderID: "openrouter", ModelName: "c"}
	if c := BuildCatalog(testCfg(unstamped), localmodels.Snapshot{}, nil, testSessions(), nil, testNow, CatalogOptions{}); c.Pricing == nil || c.Pricing.Updated != "" {
		t.Errorf("pricing = %+v, want an empty object", c.Pricing)
	}
}

// TestCatalogRowCarriesEffectiveWindow pins the window chain on a model row:
// a stated registry window is the row's context with source "set", a model
// stating none (or a malformed one) reads the 262144 default with source
// "default", and a native model with no window keeps both absent (its window
// belongs to its agent). Clients show the source, so it must ride with the
// number.
func TestCatalogRowCarriesEffectiveWindow(t *testing.T) {
	cfg := testCfg(
		config.Model{ID: "openrouter/set", Family: "f", ProviderID: "openrouter", ModelName: "set", ContextWindow: 131072},
		config.Model{ID: "omlx/none", Family: "f", ProviderID: "omlx", ModelName: "none"},
		config.Model{ID: "openrouter/bad", Family: "f", ProviderID: "openrouter", ModelName: "bad", ContextWindow: config.MalformedContextTokens},
		config.Model{ID: "nat/m", Family: "f", ProviderID: "nat", ModelName: "m", Native: true},
	)
	cfg.Providers = append(cfg.Providers, config.Provider{ID: "nat", Location: config.LocationCloud})
	snap := localmodels.Snapshot{Entries: []localmodels.Entry{omlxEntry("omlx/none", "none", false)}, Providers: map[string]localmodels.Status{"omlx": localmodels.StatusOK}}
	c := BuildCatalog(cfg, snap, nil, testSessions(), nil, testNow, CatalogOptions{})
	for id, want := range map[string]struct {
		tokens int
		source string
	}{
		"openrouter/set": {131072, "set"},
		"omlx/none":      {262144, "default"},
		"openrouter/bad": {262144, "default"},
		"nat/m":          {0, ""},
	} {
		if r := rowByID(t, c, id); r.Context != want.tokens || r.ContextSource != want.source {
			t.Errorf("%s: window = %d/%q, want %d/%q", id, r.Context, r.ContextSource, want.tokens, want.source)
		}
	}
}
