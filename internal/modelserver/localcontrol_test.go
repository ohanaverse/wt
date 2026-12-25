package modelserver

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ohanaverse/wt/internal/candidates"
	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/lifecycle"
	"github.com/ohanaverse/wt/internal/localmodels"
	"github.com/ohanaverse/wt/internal/modelapi"
	"github.com/ohanaverse/wt/internal/profiles"
	"github.com/ohanaverse/wt/internal/scores"
	"github.com/ohanaverse/wt/internal/tokenfile"
)

const (
	localAuth     = "Bearer laptop-token" // local-only
	localOpsAuth  = "Bearer boss-token"   // local-only with admin
	everyoneToken = "Bearer default-token"
)

// controlCfg is localAliasCfg with a cloud model whose provider-side name is
// realistic (localCfg's "c" is a substring of most words), and without the
// alias that repeats its id, which would make every alias over it faulty.
func controlCfg() *config.Config {
	cfg := localAliasCfg()
	cfg.Aliases = slices.DeleteFunc(cfg.Aliases, func(a config.Alias) bool { return a.ID == "openrouter/c" })
	i := config.IndexModelByID(cfg.Models, "openrouter/c")
	cfg.Models[i].ModelName = "vendor/kimi-k2"
	return cfg
}

// localControlServer serves controlCfg to an unrestricted token and to
// local-only ones without and with admin.
func localControlServer(t *testing.T, mut func(*Deps)) (*Server, *httptest.Server, *fakeLife) {
	t.Helper()
	f := &fakeLife{snap: localSnap()}
	d := f.deps(controlCfg())
	if mut != nil {
		mut(&d)
	}
	s, err := NewServer(Options{
		Listen: "127.0.0.1:0", Token: "unused", IdleGrace: time.Hour,
		Tokens: tokenfile.StaticSource(tokenfile.NewStaticStore(
			tokenfile.Entry{Name: tokenfile.DefaultName, Token: "default-token", HeaderMode: true, Admin: true},
			tokenfile.Entry{Name: "laptop", Token: "laptop-token", LocalOnly: true},
			tokenfile.Entry{Name: "boss", Token: "boss-token", Admin: true, LocalOnly: true},
		)),
	}, d)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return s, ts, f
}

// getAs decodes a 200 answer and returns its body too.
func getAs(t *testing.T, ts *httptest.Server, path, auth string, into any) string {
	t.Helper()
	st, b := callAuth(t, ts, "GET", path, "", auth)
	if st != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, st, b)
	}
	if err := json.Unmarshal(b, into); err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestEveryControlRouteDeclaresLocal pins that each control route says how it
// treats a local-only token, so a route added later cannot forget to.
func TestEveryControlRouteDeclaresLocal(t *testing.T) {
	s, _, _ := localControlServer(t, nil)
	for _, r := range s.controlRoutes() {
		if r.local != localSame && r.local != localFiltered {
			t.Errorf("%s declares no local mode", r.pattern)
		}
	}
}

// TestLocalCatalog pins that a local-only token's catalog holds the allowed
// rows and nothing that tells others were left out: no pricing block, no gap
// in the order. An alias over a cloud model is left out although its row's
// location reads local.
func TestLocalCatalog(t *testing.T) {
	_, ts, _ := localControlServer(t, nil)
	var all, c modelapi.Catalog
	getAs(t, ts, "/control/v1/catalog", everyoneToken, &all)
	if all.Pricing == nil || rowByID(t, all, "alias/x").Location != "local" || rowByID(t, all, "openrouter/c").ID == "" {
		t.Fatal("the unrestricted catalog lacks the rows this test hides")
	}
	body := getAs(t, ts, "/control/v1/catalog", localAuth, &c)

	want := []string{"omlx/a", "omlx/b", "mtplx/x", "mtplx/y", "llamacpp/l", "ollama/q", "ollama/new:latest", "omlx/found", "alias/m", "alias/two", "alias/to-two"}
	got := make([]string, len(c.Rows))
	for _, r := range c.Rows {
		if r.Order < 0 || r.Order >= len(got) || got[r.Order] != "" {
			t.Fatalf("%s has order %d of %d rows, or shares it", r.ID, r.Order, len(got))
		}
		got[r.Order] = r.ID
	}
	if !slices.Equal(got, want) {
		t.Errorf("rows in order = %q\nwant %q", got, want)
	}
	if c.Pricing != nil || strings.Contains(body, "openrouter") || strings.Contains(body, "cloud") || strings.Contains(body, "kimi") {
		t.Errorf("the catalog shows pricing or a cloud name: %s", body)
	}
	two := rowByID(t, c, "alias/two").Targets
	if len(two) != 2 || two[0].ID != "omlx/b" || two[1].ID != "omlx/a" || two[0].ProviderID != "omlx" {
		t.Errorf("alias/two targets = %+v", two)
	}
}

// TestLocalCatalogOrderIgnoresDuplicates pins that the order does not depend on
// a hidden row: a cloud row repeating an id makes the full catalog's numbers
// overlap, which could move an alias before a discovered model.
func TestLocalCatalogOrderIgnoresDuplicates(t *testing.T) {
	cfg := controlCfg()
	order := func() (ids []string) {
		c := BuildCatalog(cfg, localSnap(), nil, testSessions(), nil, testNow, CatalogOptions{Allowed: newLocalSet(cfg, localSnap()).Allowed})
		rows := slices.Clone(c.Rows)
		slices.SortFunc(rows, func(a, b modelapi.Row) int { return a.Order - b.Order })
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		return ids
	}
	before := order()
	for range 3 {
		cfg.Models = append(cfg.Models, config.Model{ID: "openrouter/dup", ProviderID: "openrouter", ModelName: "dup"})
	}
	if after := order(); !slices.Equal(after, before) {
		t.Errorf("order with a hidden duplicate = %q\nwant %q", after, before)
	}
}

// TestLocalResolve pins that a model the token may not use answers exactly as
// one that does not exist, while an allowed one keeps its reason.
func TestLocalResolve(t *testing.T) {
	_, ts, f := localControlServer(t, nil)
	snap := localSnap()
	snap.Entries[1].Artifact = "" // omlx/b, allowed
	hidden := entry("ollama", "big:cloud", false)
	hidden.Artifact = "" // has a MissingReason of its own
	snap.Entries = append(snap.Entries, hidden)
	f.setSnap(snap)
	for _, id := range []string{"openrouter/c", "openrouter/none", "ollama/big:cloud", "alias/x", "alias/none", "claude-subscription/opus", "omlx/none"} {
		st, b := callAuth(t, ts, "GET", "/control/v1/resolve?model="+url.QueryEscape(id), "", localAuth)
		if e := wantAPIError(t, st, b, http.StatusNotFound, modelapi.CodeUnknownModel); e.Error.Message != `unknown model "`+id+`"` {
			t.Errorf("resolve %s = %q", id, e.Error.Message)
		}
	}
	var row modelapi.Row
	if getAs(t, ts, "/control/v1/resolve?model=omlx/a", localAuth, &row); row.ID != "omlx/a" {
		t.Errorf("resolve omlx/a = %+v", row)
	}
	st, b := callAuth(t, ts, "GET", "/control/v1/resolve?model=omlx/b", "", localAuth)
	if e := wantAPIError(t, st, b, http.StatusNotFound, modelapi.CodeUnknownModel); !strings.Contains(e.Error.Message, "not on disk") {
		t.Errorf("resolve omlx/b = %q, want its reason", e.Error.Message)
	}
}

// TestLocalCandidates pins that the ranking is over allowed models only, not
// cut down afterwards: a hidden model near the reference would otherwise use up
// a place, and naming one as the reference would show it exists.
func TestLocalCandidates(t *testing.T) {
	_, ts, _ := localControlServer(t, func(d *Deps) {
		// omlx/a and its hidden neighbour are closest; both are of one provider.
		cfg := controlCfg()
		cfg.Models = append(cfg.Models, config.Model{ID: "omlx/near", ProviderID: "omlx", ModelName: "near", Location: config.LocationCloud})
		d.Config = func() *config.Config { return cfg }
		sort := map[string]float64{"a": 50, "near": 50.1, "b": 40, "vendor/kimi-k2": 50}
		join := func(_, name string) scores.Joined {
			v, ok := sort[name]
			return scores.Joined{Scored: ok, Entry: scores.Entry{Display: "S", Sort: v, HasSort: ok, Rated: ok}}
		}
		d.Scoring = func() Scoring { return Scoring{Join: join} }
		d.Rank = func(cfg *config.Config, join scores.Joiner, q candidates.Query) []candidates.Candidate {
			return candidates.Rank(cfg.Models, join, q)
		}
	})
	ids := func(query, auth string) (out []string) {
		var l modelapi.CandidateList
		getAs(t, ts, "/control/v1/candidates"+query, auth, &l)
		for _, c := range l.Candidates {
			out = append(out, c.ID)
		}
		slices.Sort(out)
		return out
	}
	if got, want := ids("", localAuth), []string{"llamacpp/l", "mtplx/x", "mtplx/y", "ollama/q", "omlx/a", "omlx/b"}; !slices.Equal(got, want) {
		t.Errorf("candidates = %q, want %q", got, want)
	}
	near := "?per_provider=1&near=omlx/a"
	if got := ids(near, everyoneToken); !slices.Equal(got, []string{"omlx/near", "openrouter/c"}) {
		t.Fatalf("unrestricted near = %q", got)
	}
	if got := ids(near, localAuth); !slices.Equal(got, []string{"omlx/b"}) {
		t.Errorf("near = %q, want omlx/b", got)
	}
	for _, id := range []string{"openrouter/c", "omlx/near", "openrouter/none"} {
		if got := ids("?near="+id, localAuth); len(got) != 0 {
			t.Errorf("near %s = %q, want nothing", id, got)
		}
	}
}

// profileServer serves the given files and problems.
func profileServer(t *testing.T, auto, slots string, problems ...string) *httptest.Server {
	t.Helper()
	_, ts, _ := localControlServer(t, func(d *Deps) {
		d.Profiles = func() modelapi.ProfileDoc {
			return modelapi.ProfileDoc{Automatic: modelapi.ProfileFile{Text: auto}, Slots: modelapi.ProfileFile{Text: slots}, Problems: problems}
		}
	})
	return ts
}

// TestLocalProfiles pins that a local-only token gets the profiles that are
// wholly local, whole, and nothing else of either file: both are written by
// hand, so a comment, an unknown key, a value or a parse error can name a cloud
// model as well as a slot can. An unrestricted token still gets the raw files.
func TestLocalProfiles(t *testing.T) {
	const slots = `# kimi is best
[[profile]]
name = "local"
agent = "claude"
default = "opus"
note = "not kimi"
context = 32000
args = ["--x"]
[profile.slots]
opus = "omlx/a" # was openrouter/c
haiku = "alias/two"
sonnet = "omlx/found"
[profile.env]
ANTHROPIC_DEFAULT_OPUS_MODEL_NAME = "Local A"
[profile.config_content]
list = [1, "two", {three = 3.5}]
when = 2026-12-24T10:00:00Z
[profile.config_content.permissions]
defaultMode = "plan"
[profile.wrapper]
binary = "run"
args_template = ["-q", "{{args}}"]

[[profile]]
name = "mixed"
agent = "claude"
default = "opus"
slots = {opus = "omlx/a", haiku = "openrouter/c"}

[[profile]]
name = "mixed-alias"
agent = "claude"
default = "opus"
slots = {opus = "alias/x"}

[[profile]]
name = "names-one"
agent = "claude"
default = "opus"
slots = {opus = "omlx/a"}
env = {SMALL = "openrouter/c"}
`
	const auto = `# kimi again
enabled = false
[[profiles]]
agent = "claude"
match = "model"
model = "omlx/a"
provider = "openrouter" # no effect, and says openrouter exists
[profiles.env]
KEEP = "1"
[profiles.config_defaults]
a = {b = true}

[[profiles]]
agent = "codex"
match = "location"
location = "local"
args = ["-c", "x={{model_name}}"]

[[profiles]]
agent = "pi"
match = "provider"
provider = "omlx"
env = {P = "1"}

[[profiles]]
agent = "pi"
match = "provider"
provider = "alias"
env = {Q = "1"}

[[profiles]]
agent = "claude"
match = "model"
model = "openrouter/c"
[[profiles]]
agent = "claude"
match = "model"
model = "openrouter/nothing"
[[profiles]]
agent = "claude"
match = "provider"
provider = "openrouter"
[[profiles]]
agent = "claude"
match = "provider"
provider = "claude-subscription"
[[profiles]]
agent = "claude"
match = "location"
location = "cloud"
[[profiles]]
agent = "claude"
match = "typo"
model = "omlx/a"
[[profiles]]
agent = "claude"
match = "model"
model = "omlx/a"
env = {SMALL = "x:Vendor/Kimi-K2"}
`
	ts := profileServer(t, auto, slots)
	var raw, doc modelapi.ProfileDoc
	getAs(t, ts, "/control/v1/profiles", everyoneToken, &raw)
	if raw.Automatic.Text != auto || raw.Slots.Text != slots {
		t.Error("an unrestricted token did not get the files as written")
	}
	getAs(t, ts, "/control/v1/profiles", localAuth, &doc)
	for _, s := range []string{"#", "kimi", "Kimi", "openrouter", "cloud", "note", "mixed", "names-one", "alias/x", "nothing", "typo"} {
		if strings.Contains(doc.Automatic.Text+doc.Slots.Text, s) {
			t.Errorf("%q survives in\n%s\n%s", s, doc.Automatic.Text, doc.Slots.Text)
		}
	}
	if doc.ProfilesVersion != modelapi.ProfilesVersion || len(doc.Problems) != 0 {
		t.Errorf("version %d, problems %q", doc.ProfilesVersion, doc.Problems)
	}
	wantSlots, _ := profiles.ParseSlots([]byte(slots))
	if got, err := profiles.ParseSlots([]byte(doc.Slots.Text)); err != nil || !reflect.DeepEqual(got.Profiles, wantSlots.Profiles[:1]) {
		t.Errorf("slot profiles = %+v, %v\nwant %+v", got.Profiles, err, wantSlots.Profiles[:1])
	}
	wantAuto, _ := profiles.ParseStore([]byte(auto))
	wantAuto.Profiles = wantAuto.Profiles[:4]
	wantAuto.Profiles[0].Provider = ""
	if got, err := profiles.ParseStore([]byte(doc.Automatic.Text)); err != nil || !reflect.DeepEqual(got, wantAuto) {
		t.Errorf("automatic profiles = %+v, %v\nwant %+v", got, err, wantAuto)
	}
}

// keptProfiles serves one slot and one automatic profile to a local-only token
// and reports which it gets.
func keptProfiles(t *testing.T, cfg *config.Config, slot profiles.SlotProfile, auto profiles.Profile) (keptSlot, keptAuto bool) {
	t.Helper()
	slotText, err := profiles.EncodeSlots([]profiles.SlotProfile{slot})
	if err != nil {
		t.Fatal(err)
	}
	autoText, err := profiles.EncodeStore(profiles.Store{Enabled: true, Profiles: []profiles.Profile{auto}})
	if err != nil {
		t.Fatal(err)
	}
	_, ts, _ := localControlServer(t, func(d *Deps) {
		d.Config = func() *config.Config { return cfg }
		d.Profiles = func() modelapi.ProfileDoc {
			return modelapi.ProfileDoc{Automatic: modelapi.ProfileFile{Text: autoText}, Slots: modelapi.ProfileFile{Text: slotText}}
		}
	})
	var doc modelapi.ProfileDoc
	getAs(t, ts, "/control/v1/profiles", localAuth, &doc)
	if len(doc.Problems) != 0 {
		t.Fatalf("problems %q", doc.Problems)
	}
	return doc.Slots.Text != "", doc.Automatic.Text != ""
}

// TestLocalProfileValues pins every place a profile can name a model it does
// not assign, by id or by the provider's name for it, and that only a whole
// name counts: a word holding one, or a name an allowed model shares, is no
// reason to take a local profile away.
func TestLocalProfileValues(t *testing.T) {
	cfg := controlCfg()
	cfg.Models = append(cfg.Models,
		config.Model{ID: "openrouter/shared", ProviderID: "openrouter", ModelName: "org/shared"},
		config.Model{ID: "omlx/shared", ProviderID: "omlx", ModelName: "org/shared"},
		config.Model{ID: "openrouter/oss", ProviderID: "openrouter", ModelName: "oss"},
		config.Model{ID: "omlx/oss:20b", ProviderID: "omlx", ModelName: "oss:20b"},
		config.Model{ID: "openrouter/plan", ProviderID: "openrouter", ModelName: "plan"},
	)
	type fields struct {
		env     map[string]string
		args    []string
		content map[string]any
		wrapper *profiles.WrapperSpec
	}
	env := func(v string) fields { return fields{env: map[string]string{"M": v}} }
	content := func(v any) fields { return fields{content: map[string]any{"a": v}} }
	for name, tc := range map[string]struct {
		f    fields
		want bool
	}{
		"nothing": {fields{}, true},

		"id":                          {env("openrouter/c"), false},
		"id after a colon":            {env("x-model:openrouter/c"), false},
		"id ending a sentence":        {env("openrouter/c."), false},
		"id ending the first one":     {env("use openrouter/c. Then rest"), false},
		"id after a longer word":      {env("openrouter/cc openrouter/c"), false},
		"provider name":               {env("vendor/kimi-k2"), false},
		"provider name, tag and lead": {env("openai/vendor/kimi-k2:free"), false},
		"other case":                  {env("Vendor/Kimi-K2"), false},
		"beside other letters":        {env("é" + "openrouter/c" + "é"), false},
		"alias":                       {env("alias/x"), false},
		"allowed and hidden":          {env("omlx/oss:20b,oss"), false},
		"allowed name, longer":        {env("omlx/oss:20b-cloud"), false}, // not omlx/oss:20b, so "oss" counts

		"id in a longer word":        {env("openrouter/c-large"), true},
		"id in a dotted word":        {env("openrouter/c.5"), true},
		"id after a word":            {env("my-openrouter/c"), true},
		"provider name in a word":    {env("vendor/kimi-k2.5"), true},
		"alias in a word":            {env("alias/x-local"), true},
		"name an allowed one shares": {env("org/shared"), true},
		"inside an allowed id":       {env("omlx/oss:20b"), true},
		"inside an allowed name":     {env("-m oss:20b."), true},
		"native name":                {env("opus"), true},
		"native id":                  {env("claude-subscription/opus"), false},
		"allowed":                    {env("omlx/b alias/two"), true},

		"env key, id":           {fields{env: map[string]string{"openrouter/c": "1"}}, false},
		"env key, name":         {fields{env: map[string]string{"vendor/kimi-k2": "1"}}, false},
		"env key like a name":   {fields{env: map[string]string{"ANTHROPIC_DEFAULT_OPUS_MODEL": "1"}}, true},
		"args":                  {fields{args: []string{"--model", "openrouter/c"}}, false},
		"wrapper binary":        {fields{wrapper: &profiles.WrapperSpec{Binary: "/opt/openrouter/c"}}, false},
		"wrapper args":          {fields{wrapper: &profiles.WrapperSpec{ArgsTemplate: []string{"-m=openrouter/c", "{{args}}"}}}, false},
		"content, nested":       {content(map[string]any{"b": []any{int64(1), "openrouter/c"}}), false},
		"content, table array":  {content([]map[string]any{{"b": "openrouter/c"}}), false},
		"content, id as key":    {content(map[string]any{"openrouter/c": true}), false},
		"content, id in a key":  {content(map[string]any{"model:openrouter/c": true}), false},
		"content, name as key":  {content(map[string]any{"vendor/kimi-k2": true}), false},
		"content, shared name":  {content(map[string]any{"org/shared": true}), true},
		"content, name in key":  {content(map[string]any{"plan:x": true}), true}, // a name must be the whole key
		"content, name as word": {content("plan"), false},
	} {
		slot := profiles.SlotProfile{Name: "p", Agent: "claude", Default: "opus", Slots: map[string]string{"opus": "omlx/a"}, Env: tc.f.env, Args: tc.f.args, ConfigContent: tc.f.content, Wrapper: tc.f.wrapper}
		auto := profiles.Profile{Agent: "claude", Match: "model", Model: "omlx/a", Env: tc.f.env, Args: tc.f.args, ConfigContent: tc.f.content, Wrapper: tc.f.wrapper}
		if gotSlot, gotAuto := keptProfiles(t, cfg, slot, auto); gotSlot != tc.want || gotAuto != tc.want {
			t.Errorf("%s: slot profile kept %v, automatic %v; want %v", name, gotSlot, gotAuto, tc.want)
		}
		auto.ConfigContent, auto.ConfigDefaults = nil, tc.f.content
		if _, got := keptProfiles(t, cfg, slot, auto); got != tc.want {
			t.Errorf("%s: kept with it in config_defaults = %v, want %v", name, got, tc.want)
		}
	}
	good := profiles.Profile{Agent: "claude", Match: "model", Model: "omlx/a"}
	for name, p := range map[string]profiles.SlotProfile{
		"name": {Name: "openrouter/c"}, "agent": {Agent: "openrouter/c"}, "default": {Default: "openrouter/c"},
		"slot": {Slots: map[string]string{"openrouter/c": "omlx/a"}},
	} {
		if p.Slots == nil {
			p.Slots = map[string]string{"opus": "omlx/a"}
		}
		if got, _ := keptProfiles(t, cfg, p, good); got {
			t.Errorf("a slot profile with a cloud id as its %s is kept", name)
		}
	}
	if got, _ := keptProfiles(t, cfg, profiles.SlotProfile{Name: "empty"}, good); got {
		t.Error("a slot profile with no slots is kept")
	}
	if _, got := keptProfiles(t, cfg, profiles.SlotProfile{}, profiles.Profile{Agent: "openrouter/c", Match: "model", Model: "omlx/a"}); got {
		t.Error("an automatic profile with a cloud id as its agent is kept")
	}
}

// TestLocalProfilesDoNotProbe pins that the profiles answer never waits for the
// inventory. A client gives it two seconds and keeps the copy it gets, so a
// slow local server would cost it its profiles, and a failed probe would leave
// it a copy without those that name an unregistered model.
func TestLocalProfilesDoNotProbe(t *testing.T) {
	const slots = "[[profile]]\nname = \"p\"\nagent = \"claude\"\ndefault = \"opus\"\nslots = {opus = \"omlx/not-seen\"}\n"
	const auto = "[[profiles]]\nagent = \"claude\"\nmatch = \"model\"\nmodel = \"mtplx/org/not-seen\"\nenv = {A = \"1\"}\n"
	var probes atomic.Int32
	_, ts, _ := localControlServer(t, func(d *Deps) {
		d.Inventory = func(*config.Config) localmodels.Snapshot { probes.Add(1); return localmodels.Snapshot{} }
		d.Profiles = func() modelapi.ProfileDoc {
			return modelapi.ProfileDoc{Automatic: modelapi.ProfileFile{Text: auto}, Slots: modelapi.ProfileFile{Text: slots}}
		}
	})
	var doc modelapi.ProfileDoc
	getAs(t, ts, "/control/v1/profiles", localAuth, &doc)
	if !strings.Contains(doc.Slots.Text, "omlx/not-seen") || !strings.Contains(doc.Automatic.Text, "mtplx/org/not-seen") {
		t.Errorf("a profile naming an unregistered local model was dropped: %+v", doc)
	}
	if n := probes.Load(); n != 0 {
		t.Errorf("the inventory was probed %d times", n)
	}
}

// TestLocalProfileProblems pins that a file that does not parse, or that the
// host cannot read, is served empty with a problem of fixed wording. The
// problem must start with the file's name, or a client would cache the empty
// text as good; the host's own wording quotes the file.
func TestLocalProfileProblems(t *testing.T) {
	const good = "[[profile]]\nname = \"p\"\nagent = \"claude\"\ndefault = \"opus\"\nslots = {opus = \"omlx/a\"}\n"
	const autoBad, slotsBad = "profiles.toml: could not be read", "slot-profiles.toml: could not be read"
	for name, tc := range map[string]struct {
		auto, slots string
		problems    []string
		want        []string
	}{
		"both broken":     {"x = kimi", "[[profile]]\nname = 3\n", []string{"profiles.toml: not valid TOML: kimi"}, []string{autoBad, slotsBad}},
		"slots broken":    {"", "profile = kimi", []string{"slot-profiles.toml: not valid TOML: kimi"}, []string{slotsBad}},
		"slots unread":    {"", "", []string{"slot-profiles.toml: open /kimi: denied"}, []string{slotsBad}},
		"last good":       {"", good, []string{"serving the last good copy: slot-profiles.toml: kimi"}, []string{"serving the last good copy: a profile file could not be read"}},
		"unknown problem": {"", good, []string{"kimi"}, []string{}},
	} {
		var doc modelapi.ProfileDoc
		body := getAs(t, profileServer(t, tc.auto, tc.slots, tc.problems...), "/control/v1/profiles", localAuth, &doc)
		if !slices.Equal(doc.Problems, tc.want) || strings.Contains(body, "kimi") || doc.Problems == nil {
			t.Errorf("%s: problems = %q, want %q (%s)", name, doc.Problems, tc.want, body)
		}
		if doc.Automatic.Text != "" || (doc.Slots.Text != "") != (tc.slots == good) {
			t.Errorf("%s: texts = %q, %q", name, doc.Automatic.Text, doc.Slots.Text)
		}
	}
}

// TestLocalStartStop pins that a start or stop naming a model the token may not
// use is refused at once, as one that does not exist is, with no job: a job
// would say "is a cloud model" and be listed for others.
func TestLocalStartStop(t *testing.T) {
	var probes atomic.Int32 // jobs probe too
	s, ts, _ := localControlServer(t, func(d *Deps) {
		inv := d.Inventory
		d.Inventory = func(c *config.Config) localmodels.Snapshot { probes.Add(1); return inv(c) }
	})
	refused := func(path, body, id string) {
		t.Helper()
		st, b := callAuth(t, ts, "POST", path, body, localOpsAuth)
		if e := wantAPIError(t, st, b, http.StatusNotFound, modelapi.CodeUnknownModel); e.Error.Message != `unknown model "`+id+`"` {
			t.Errorf("%s %s = %q", path, body, e.Error.Message)
		}
	}
	// Whether the inventory is probed first must follow from the spelling, or
	// the time taken tells a cloud model from an unknown name.
	for id, probed := range map[string]int32{
		"openrouter/c": 0, "openrouter/none": 0, "ollama/big:cloud": 0, "ollama/none:cloud": 0, "claude-subscription/opus": 0,
		"alias/x": 1, "alias/none": 1, "ollama/big-cloud": 0, "omlx/native": 1, "omlx/none": 1,
	} {
		for _, path := range []string{"/control/v1/start", "/control/v1/stop"} {
			probes.Store(0)
			refused(path, `{"model":"`+id+`"}`, id)
			if n := probes.Load(); n != probed {
				t.Errorf("%s %s probed %d times, want %d", path, id, n, probed)
			}
		}
		if !spelledLocal(id) { // else TestLocalOthersStop
			refused("/control/v1/start", `{"model":"omlx/a","others":{"stop":["omlx/b","`+id+`"]}}`, id)
		}
	}
	if jobs := s.jobs.Active(""); len(jobs) != 0 {
		t.Fatalf("a refused request queued %+v", jobs)
	}

	for _, c := range []struct{ path, body, auth string }{
		{"/control/v1/start", `{"model":"omlx/a"}`, localAuth},
		{"/control/v1/start", `{"model":"omlx/found"}`, localAuth},
		{"/control/v1/start", `{"model":"alias/two","others":{"stop":["mtplx/x"]}}`, localOpsAuth},
		{"/control/v1/stop", `{"model":"omlx/a"}`, localOpsAuth},
	} {
		if st, b := callAuth(t, ts, "POST", c.path, c.body, c.auth); st != http.StatusAccepted {
			t.Errorf("%s %s = %d %s, want 202", c.path, c.body, st, b)
		}
	}
	// The admin grant is still needed, and is asked for before any name is judged.
	for _, id := range []string{"omlx/a", "openrouter/c"} {
		st, b := callAuth(t, ts, "POST", "/control/v1/stop", `{"model":"`+id+`"}`, localAuth)
		wantAPIError(t, st, b, http.StatusForbidden, modelapi.CodeForbiddenScope)
	}
	if st, b := callAuth(t, ts, "POST", "/control/v1/start", `{"model":"openrouter/c"}`, everyoneToken); st != http.StatusAccepted {
		t.Errorf("unrestricted start of a cloud model = %d %s, want the job as before", st, b)
	}
}

// TestLocalOthersStop pins which others.stop ids a local-only start accepts:
// every stoppable one the server itself offered, one the inventory does not
// show included (an mtplx server still loading is known only by its pidfile),
// or the client could never answer the question. A hidden model spelled as a
// local one is accepted as a name that does not exist is, and never reaches the
// engine, whose refusal would say that it is loaded.
func TestLocalOthersStop(t *testing.T) {
	cfg := controlCfg()
	cfg.Models = append(cfg.Models, config.Model{ID: "mtplx/secret", ProviderID: "mtplx", ModelName: "secret", Location: config.LocationCloud})
	stoppable := func(en localmodels.Entry) lifecycle.Resident { return lifecycle.Resident{Entry: en, Stoppable: true} }
	residents := []lifecycle.Resident{
		stoppable(discovered("mtplx", "Org/loading")), stoppable(entry("omlx", "b", true)), stoppable(discovered("ollama", "new:latest")),
		stoppable(discovered("mtplx", "secret")), stoppable(entry("ollama", "big:cloud", true)),
	}
	_, ts, f := localControlServer(t, func(d *Deps) { d.Config = func() *config.Config { return cfg } })
	f.startErr = &lifecycle.OccupiedError{Others: residents}
	js, _ := finished(t, ts, postJob(t, ts, `{"model":"omlx/a"}`, localOpsAuth), localOpsAuth)
	var offered []string
	for _, r := range js.Result.Error.Others {
		if r.Stoppable {
			offered = append(offered, r.ID)
		}
	}
	if want := []string{"mtplx/Org/loading", "omlx/b", "ollama/new:latest"}; !slices.Equal(offered, want) {
		t.Fatalf("offered = %q, want %q", offered, want)
	}

	f.startErr = nil
	stop := func(ids ...string) []string {
		t.Helper()
		body, _ := json.Marshal(modelapi.StartRequest{Model: "omlx/a", Others: &modelapi.OthersAnswer{Stop: ids}})
		js, raw := finished(t, ts, postJob(t, ts, string(body), localOpsAuth), localOpsAuth)
		if !js.Result.OK {
			t.Errorf("stop %q: %s", ids, raw)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.opts[len(f.opts)-1].Others.Stop
	}
	if got := stop(offered...); !slices.Equal(got, offered) {
		t.Errorf("the engine was told to stop %q, want %q", got, offered)
	}
	// One place each in the engine's list, so the start does the same work.
	if got := stop("mtplx/secret", "omlx/b"); len(got) != 2 || slices.Contains(got, "mtplx/secret") {
		t.Errorf("a hidden model: the engine got %q", got)
	}
	if got := stop("mtplx/none", "omlx/b"); len(got) != 2 {
		t.Errorf("an unknown model: the engine got %q", got)
	}
}

// TestLocalStartDisplacesOnlyLocalModels pins that a local-only start with
// allow_replace cannot take away a model the token may not use. Naming one is
// refused before the job, but the victim of a replace is only known inside it.
// The refusal must not say which model, or that a replace could be confirmed.
func TestLocalStartDisplacesOnlyLocalModels(t *testing.T) {
	cfg := controlCfg()
	cfg.Aliases = nil
	cfg.Models[config.IndexModelByID(cfg.Models, "mtplx/y")].Location = config.LocationCloud
	cfg.Models = append(cfg.Models, config.Model{ID: "mtplx/secret", ProviderID: "mtplx", ModelName: "Org/S", Location: config.LocationCloud})
	// The inventory knows a cloud row's model only as a discovered one.
	for name, tc := range map[string]struct {
		victim localmodels.Entry
		auth   string
		want   bool
	}{
		"cloud":                       {discovered("mtplx", "y"), localOpsAuth, false},
		"cloud, under another id":     {discovered("mtplx", "Org/S"), localOpsAuth, false},
		"known only by a bare name":   {localmodels.Entry{ProviderID: "mtplx", ModelID: "z", ModelName: "z"}, localOpsAuth, false},
		"served under its bare name":  {localmodels.Entry{ProviderID: "mtplx", ModelID: "y", ModelName: "y"}, localOpsAuth, false},
		"local":                       {entry("mtplx", "z", true), localOpsAuth, true},
		"cloud, unrestricted request": {discovered("mtplx", "y"), everyoneToken, true},
	} {
		var displaced atomic.Bool
		_, ts, _ := localControlServer(t, func(d *Deps) {
			d.Config = func() *config.Config { return cfg }
			// The engine's part: it asks before it stops the occupant.
			d.Start = func(_ context.Context, _ *config.Config, _ lifecycle.Target, o lifecycle.Options) error {
				if o.MayDisplace != nil && !o.MayDisplace(tc.victim) {
					return lifecycle.ErrMayNotDisplace
				}
				displaced.Store(true)
				return nil
			}
		})
		st, b := callAuth(t, ts, "POST", "/control/v1/start", `{"model":"mtplx/x","allow_replace":true}`, tc.auth)
		var ref modelapi.JobRef
		if err := json.Unmarshal(b, &ref); err != nil || st != http.StatusAccepted {
			t.Fatalf("%s: start = %d %s", name, st, b)
		}
		var js modelapi.JobStatus
		for deadline := time.Now().Add(5 * time.Second); js.Result == nil && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			getAs(t, ts, "/control/v1/jobs/"+ref.ID, everyoneToken, &js)
		}
		if js.Result == nil || js.Result.OK != tc.want || displaced.Load() != tc.want {
			t.Errorf("%s: job = %+v, displaced = %v; want %v", name, js.Result, displaced.Load(), tc.want)
			continue
		}
		if tc.want {
			continue
		}
		if p := js.Result.Error; p.Code != modelapi.CodeBlocked || p.Message != msgMayNotReplace || len(p.Occupants)+len(p.Others)+len(p.OthersUnknown) != 0 {
			t.Errorf("%s: problem = %+v", name, p)
		}
	}
}

// TestLocalSessionsKeepLocalModels pins which models a local-only session may
// register. A cloud name is dropped without a word; a discovered model that is
// not in the inventory now must be kept, or auto-stop could stop it in use, and
// a beat must cost no probe.
func TestLocalSessionsKeepLocalModels(t *testing.T) {
	probes := 0
	s, ts, _ := localControlServer(t, func(d *Deps) {
		d.Inventory = func(*config.Config) localmodels.Snapshot { probes++; return localmodels.Snapshot{} }
	})
	post := func(path, body, auth string) {
		t.Helper()
		if st, b := callAuth(t, ts, "POST", path, body, auth); st != http.StatusNoContent {
			t.Fatalf("POST %s = %d %s, want 204", path, st, b)
		}
	}
	post("/control/v1/sessions", `{"id":"s1","models":["omlx/a","openrouter/c","alias/x","ollama/big:cloud","ollama/stopped"]}`, localAuth)
	want := []string{"ollama/stopped", "omlx/a"}
	if got := slices.Sorted(maps.Keys(s.sessions.Live())); !slices.Equal(got, want) {
		t.Errorf("registered = %q, want %q", got, want)
	}
	post("/control/v1/sessions/s1/heartbeat", `{"models":["alias/m","openrouter/c","omlx/also-stopped"]}`, localAuth)
	want = []string{"alias/m", "mtplx/y", "ollama/stopped", "omlx/a", "omlx/also-stopped"} // mtplx/y through alias/m
	if got := slices.Sorted(maps.Keys(s.sessions.Live())); !slices.Equal(got, want) {
		t.Errorf("after a beat = %q, want %q", got, want)
	}
	if probes != 0 {
		t.Errorf("the inventory was probed %d times", probes)
	}
	post("/control/v1/sessions", `{"id":"s2","models":["openrouter/c"]}`, everyoneToken)
	if s.sessions.Live()["openrouter/c"] != 1 {
		t.Error("an unrestricted session lost its cloud model")
	}
}
