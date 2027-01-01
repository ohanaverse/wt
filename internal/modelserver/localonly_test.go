package modelserver

import (
	"slices"
	"testing"

	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/litellm"
	"github.com/ohanaverse/wt/internal/localmodels"
)

// localCfg is serverCfg with base URLs on the local providers (a route needs
// one) plus ollama and native rows.
func localCfg() *config.Config {
	return withLocalRows(serverCfg())
}

// withLocalRows adds localCfg's rows and addresses to cfg.
func withLocalRows(cfg *config.Config) *config.Config {
	base := map[string]string{"omlx": "http://localhost:8000", "mtplx": "http://localhost:8003", "openrouter": "https://openrouter.ai/api/v1"}
	for i := range cfg.Providers {
		cfg.Providers[i].Auth.BaseURL = base[cfg.Providers[i].ID]
	}
	cfg.Providers = append(cfg.Providers,
		config.Provider{ID: "ollama", Location: config.LocationLocal},
		config.Provider{ID: "claude-subscription", Location: config.LocationCloud, Auth: config.AuthConfig{Type: "native"}},
	)
	cfg.Models = append(cfg.Models,
		config.Model{ID: "ollama/q", ProviderID: "ollama", ModelName: "q"},
		config.Model{ID: "ollama/big:cloud", ProviderID: "ollama", ModelName: "big:cloud", Location: config.LocationLocal},
		config.Model{ID: "ollama/big-cloud", ProviderID: "ollama", ModelName: "gpt:120b-CLOUD", Location: config.LocationLocal},
		config.Model{ID: "claude-subscription/opus", ProviderID: "claude-subscription", ModelName: "opus", Native: true},
		config.Model{ID: "omlx/native", ProviderID: "omlx", ModelName: "native", Native: true},
		config.Model{ID: "openrouter/marked", ProviderID: "openrouter", ModelName: "marked", Location: config.LocationLocal},
		config.Model{ID: "omlx/a,openrouter/c", ProviderID: "omlx", ModelName: "a,c"},
	)
	return cfg
}

// discovered is an inventory entry with no registry row.
func discovered(providerID, name string) localmodels.Entry {
	e := entry(providerID, name, false)
	e.Registered = false
	return e
}

// localSnap is serverSnap plus a pulled ollama/q and three discovered entries.
func localSnap() localmodels.Snapshot {
	snap := serverSnap()
	snap.Entries = append(snap.Entries, entry("ollama", "q", false),
		discovered("omlx", "found"), discovered("ollama", "new:latest"), discovered("ollama", "far:cloud"))
	return snap
}

// TestLocalSetModels pins which models a local-only token may name: a false
// yes sends the restricted client to a cloud model or reveals one.
func TestLocalSetModels(t *testing.T) {
	cfg := localCfg()
	set := newLocalSet(cfg, localSnap())
	for id, want := range map[string]bool{
		"omlx/a": true, "mtplx/x": true, "ollama/q": true,
		"omlx/found": true, "ollama/new:latest": true,
		"openrouter/c": false, "openrouter/marked": false, "ollama/big:cloud": false, "ollama/big-cloud": false,
		"ollama/far:cloud": false, "claude-subscription/opus": false, "omlx/native": false,
		"omlx/a,openrouter/c": false, "omlx/none": false, "none": false, "": false,
	} {
		if got := set.Allowed(id); got != want {
			t.Errorf("Allowed(%q) = %v, want %v", id, got, want)
		}
		// mtplx is local, and still no backend of a local-only request.
		want = want && id != "mtplx/x"
		routes, ok := set.Routes(id)
		if ok != want || (ok && len(routes) != 1) || (!ok && routes != nil) {
			t.Errorf("Routes(%q) = %+v, %v; want ok %v", id, routes, ok, want)
		}
	}
	if got, _ := set.Routes("omlx/a"); !slices.Equal(got, []litellm.LocalRoute{{Model: "openai/a", APIBase: "http://localhost:8000/v1"}}) {
		t.Errorf("Routes(omlx/a) = %+v", got)
	}

	// A registry row wins over a discovered entry spelling the same id.
	snap := localSnap()
	snap.Entries = append(snap.Entries, discovered("openrouter", "c"))
	if newLocalSet(cfg, snap).Allowed("openrouter/c") {
		t.Error("a discovered entry overrode the registry's cloud row")
	}

	// A duplicated id is allowed only if every row is local.
	cfg.Models = append(cfg.Models, config.Model{ID: "omlx/a", ProviderID: "openrouter", ModelName: "a"})
	cfg.Providers = append(cfg.Providers, config.Provider{ID: "omlx-6bit", Location: config.LocationLocal, Auth: config.AuthConfig{BaseURL: "http://localhost:8001"}})
	cfg.Models = append(cfg.Models, config.Model{ID: "omlx/b", ProviderID: "omlx-6bit", ModelName: "b"})
	set = newLocalSet(cfg, localSnap())
	if set.Allowed("omlx/a") {
		t.Error("an id with a cloud row is allowed")
	}
	if routes, ok := set.Routes("omlx/b"); !set.Allowed("omlx/b") || !ok || len(routes) != 2 {
		t.Errorf("an id with two local rows: Routes = %+v, %v", routes, ok)
	}
}

// localAliasCfg is aliasServerCfg with localCfg's rows and the aliases that
// could slip past a careless check.
func localAliasCfg() *config.Config {
	cfg := withLocalRows(aliasServerCfg())
	target := func(ids ...string) (out []config.AliasTarget) {
		for i, id := range ids {
			out = append(out, config.AliasTarget{Model: id, Order: i + 1})
		}
		return out
	}
	cfg.Aliases = append(cfg.Aliases,
		config.Alias{ID: "alias/to-two", RedirectTo: "alias/two"},
		config.Alias{ID: "alias/to-x", RedirectTo: "alias/x"},
		config.Alias{ID: "alias/broken", RedirectTo: "alias/gone"},
		config.Alias{ID: "alias/to-m", RedirectTo: "alias/m"},
		config.Alias{ID: "alias/hop", RedirectTo: "alias/to-m"},
		config.Alias{ID: "alias/empty"},
		config.Alias{ID: "alias/malformed", Targets: target("omlx/a"), Malformed: "targets[1] is not a table"},
		// The redirect is sound but its target dropped a row on reading.
		config.Alias{ID: "alias/to-malformed", RedirectTo: "alias/malformed"},
		config.Alias{ID: "alias/missing", Targets: target("omlx/a", "omlx/gone")},
		config.Alias{ID: "alias/a,b", Targets: target("omlx/a")},
		// A duplicated id: load does not refuse it, and each copy's targets count.
		config.Alias{ID: "alias/d", Targets: target("omlx/a")},
		config.Alias{ID: "alias/d", Targets: target("openrouter/c")},
		config.Alias{ID: "alias/to-d", RedirectTo: "alias/d"},
		// Not under alias/: never an alias on the server.
		config.Alias{ID: "openrouter/c", Targets: target("omlx/a")},
	)
	return cfg
}

var localAliasCases = map[string]bool{
	"alias/two": true, "alias/m": true, "alias/to-two": true,
	"alias/x": false, "alias/to-x": false, "alias/cloud": false, "alias/broken": false, "alias/hop": false,
	"alias/empty": false, "alias/malformed": false, "alias/to-malformed": false, "alias/missing": false,
	"alias/a,b": false, "alias/gone": false, "openrouter/c": false,
	"alias/d": false, "alias/to-d": false,
}

// TestLocalSetAliases pins that an alias is allowed only when every target of
// it is local and the alias is sound: LiteLLM may send a request to any target.
func TestLocalSetAliases(t *testing.T) {
	set := newLocalSet(localAliasCfg(), localSnap())
	for id, want := range localAliasCases {
		if got := set.Allowed(id); got != want {
			t.Errorf("Allowed(%q) = %v, want %v", id, got, want)
		}
		// alias/m has an mtplx target, which no local-only request is sent to.
		want = want && id != "alias/m"
		if routes, ok := set.Routes(id); ok != want || (!ok && routes != nil) {
			t.Errorf("Routes(%q) = %+v, %v; want ok %v", id, routes, ok, want)
		}
	}
	if routes, _ := set.Routes("alias/to-two"); len(routes) != 2 {
		t.Errorf("Routes(alias/to-two) = %+v, want one per target", routes)
	}
}

// TestLocalSetOllamaNeedsArtifact pins that a registry ollama row gets no
// route unless the probe saw it on disk: the probe skips cloud models, so an
// absent one may be an `ollama cp` of a cloud model under a local-looking name.
func TestLocalSetOllamaNeedsArtifact(t *testing.T) {
	cfg := localCfg()
	cfg.Aliases = []config.Alias{{ID: "alias/o", Targets: []config.AliasTarget{{Model: "omlx/a"}, {Model: "ollama/q"}}}}
	absent := entry("ollama", "q", false)
	absent.Artifact = ""
	other := entry("ollama", "q", false)
	other.ProviderID = "omlx"
	for name, e := range map[string][]localmodels.Entry{"no artifact": {absent}, "no entry": nil, "another provider's entry": {other}} {
		set := newLocalSet(cfg, localmodels.Snapshot{Entries: e})
		for _, id := range []string{"ollama/q", "alias/o"} {
			if routes, ok := set.Routes(id); ok {
				t.Errorf("%s: Routes(%s) = %+v, want none", name, id, routes)
			}
		}
		// The name is still judged from the registry, as for any model not on disk.
		if !set.Allowed("ollama/q") {
			t.Errorf("%s: Allowed(ollama/q) = false", name)
		}
	}
	if _, ok := newLocalSet(cfg, localSnap()).Routes("alias/o"); !ok {
		t.Error("a pulled ollama target has no route")
	}
}

// TestLocalSetOllamaSharedArtifact pins that two registry rows naming one
// pulled artifact ("q" and "q:latest") both get a route, as wt routes both,
// although the inventory gives the artifact to only one of them; a row no
// artifact matches (an `ollama cp` of a cloud model) still gets none.
func TestLocalSetOllamaSharedArtifact(t *testing.T) {
	cfg := localCfg()
	cfg.Models = append(cfg.Models,
		config.Model{ID: "ollama/q-latest", ProviderID: "ollama", ModelName: "q:latest"},
		config.Model{ID: "ollama/mine", ProviderID: "ollama", ModelName: "mine"})
	pulled := entry("ollama", "q", false)
	pulled.Artifact = "q:latest"
	set := newLocalSet(cfg, localmodels.Snapshot{Entries: []localmodels.Entry{pulled}})
	for id, want := range map[string]bool{"ollama/q": true, "ollama/q-latest": true, "ollama/mine": false} {
		if routes, ok := set.Routes(id); ok != want {
			t.Errorf("Routes(%s) = %+v, %v; want ok %v", id, routes, ok, want)
		}
	}
}

// TestLocalSetCloudTwin pins that a discovered model is refused when a registry
// row of its family that is not local names the same model: the row's owner
// said it is not local, and the discovered name ("m:latest" for "m") must not
// be a way around that.
func TestLocalSetCloudTwin(t *testing.T) {
	cfg := localCfg()
	cfg.Models = append(cfg.Models,
		config.Model{ID: "ollama/marked", ProviderID: "ollama", ModelName: "marked", Location: config.LocationCloud},
		config.Model{ID: "mtplx/secret", ProviderID: "mtplx", ModelName: "Org/S", Location: config.LocationCloud})
	snap := localSnap()
	snap.Entries = append(snap.Entries, discovered("ollama", "marked:latest"), discovered("ollama", "marked:8b"),
		discovered("mtplx", "S"), discovered("omlx", "S"))
	set := newLocalSet(cfg, snap)
	for id, want := range map[string]bool{
		"ollama/marked:latest": false, "mtplx/S": false, "ollama/marked": false,
		"ollama/marked:8b": true, "omlx/S": true, "ollama/new:latest": true,
	} {
		if _, ok := set.Routes(id); set.Allowed(id) != want || ok != want {
			t.Errorf("%s: Allowed = %v, Routes ok = %v; want %v", id, set.Allowed(id), ok, want)
		}
		if got := mayBeLocal(cfg, id); got != want {
			t.Errorf("mayBeLocal(%s) = %v, want %v", id, got, want)
		}
	}
	if set.Served("ollama_chat/marked:latest") {
		t.Error("a usage row of the hidden model is shown")
	}
}

// TestLocalSetServed pins which served model strings usage rows may show a
// local-only token: another one names a model it cannot see.
func TestLocalSetServed(t *testing.T) {
	set := newLocalSet(localCfg(), localSnap())
	for served, want := range map[string]bool{
		"openai/a": true, "openai/found": true, "ollama_chat/q": true,
		"openrouter/c": false, "openrouter/marked": false, "ollama_chat/big:cloud": false,
		"ollama_chat/far:cloud": false, "openai/a,c": false, "openai/gone": false, "a": false, "": false,
	} {
		if got := set.Served(served); got != want {
			t.Errorf("Served(%q) = %v, want %v", served, got, want)
		}
	}
}

// TestMayBeLocal pins the probe-free judgement used for session registrations
// and jobs, where a stopped discovered model must still count.
func TestMayBeLocal(t *testing.T) {
	cfg := localAliasCfg()
	cases := map[string]bool{
		"omlx/a": true, "llamacpp/l": true, "ollama/q": true,
		"openrouter/c": false, "openrouter/marked": false, "ollama/big:cloud": false, "claude-subscription/opus": false,
		"ollama/x": true, "ollama/x:cloud": false, "ollama/x-cloud": false, "ollama/x:CLOUD": false, "mtplx/org/name": true,
		"mystery/x": false, "openrouter/x": false, "ollama/": false, "ollama": false, "ollama/x,openrouter/c": false,
	}
	for id, want := range localAliasCases {
		cases[id] = want
	}
	for id, want := range cases {
		if got := mayBeLocal(cfg, id); got != want {
			t.Errorf("mayBeLocal(%q) = %v, want %v", id, got, want)
		}
	}
}
