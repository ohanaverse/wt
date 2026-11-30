package windows

import (
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
)

// TestRegistryWindowCountsWhateverTheLocation pins that the registry window
// counts for any location and needs none to resolve: a model whose provider is
// unknown still reads its window, and a local model reads only its own value.
func TestRegistryWindowCountsWhateverTheLocation(t *testing.T) {
	nope := config.Model{ID: "nope/a", ProviderID: "nope", ModelName: "a", ContextWindow: 5000}
	if got := Model(nope); got != 5000 {
		t.Errorf("a model whose location does not resolve read %d, want its registry 5000", got)
	}
	m := config.Model{ID: "ollama/a", ProviderID: "ollama", ModelName: "a"}
	if got := Model(m); got != 0 {
		t.Errorf("Model = %d, want 0 for a local model without a registry value", got)
	}
	m.ContextWindow = 32768
	if got := Model(m); got != 32768 {
		t.Errorf("Model = %d, want the registry's 32768", got)
	}
}

// TestMalformedRegistryWindowReadsUnknown pins that the loader's malformed
// marker (config.MalformedContextTokens, -1) is not a window: a bad registry
// value reads unknown, never a guess.
func TestMalformedRegistryWindowReadsUnknown(t *testing.T) {
	m := config.Model{ID: "openrouter/a", ProviderID: "openrouter", ModelName: "a", ContextWindow: config.MalformedContextTokens}
	if got := Model(m); got != 0 {
		t.Errorf("Model = %d, want 0 for a malformed registry window", got)
	}
}

// aliasCfg has a cloud model with a registry window, a cloud model with none
// and a local model with none.
func aliasCfg() *config.Config {
	return &config.Config{
		Providers: []config.Provider{{ID: "openrouter", Location: config.LocationCloud}, {ID: "ollama", Location: config.LocationLocal}},
		Models: []config.Model{
			{ID: "openrouter/a", ProviderID: "openrouter", ModelName: "a", ContextWindow: 200000},
			{ID: "openrouter/t", ProviderID: "openrouter", ModelName: "t"},
			{ID: "ollama/b", ProviderID: "ollama", ModelName: "b"},
		},
	}
}

// TestEffective pins the per-model step of the chain: a stated registry window
// is "set", an absent or malformed one falls to the default floor, and a native
// model, whose window its agent owns, has none at all unless one is stated.
func TestEffective(t *testing.T) {
	cases := []struct {
		name string
		m    config.Model
		want Window
	}{
		{"stated", config.Model{ContextWindow: 131072}, Window{131072, SourceSet}},
		{"cloud, none", config.Model{ID: "openrouter/a", ProviderID: "openrouter"}, Window{DefaultFloor, SourceDefault}},
		{"local, none", config.Model{ID: "ollama/b", ProviderID: "ollama"}, Window{DefaultFloor, SourceDefault}},
		{"malformed", config.Model{ContextWindow: config.MalformedContextTokens}, Window{DefaultFloor, SourceDefault}},
		{"native, none", config.Model{Native: true}, Window{}},
		{"native, stated", config.Model{Native: true, ContextWindow: 1000000}, Window{1000000, SourceSet}},
	}
	for _, c := range cases {
		if got := Effective(c.m); got != c.want {
			t.Errorf("%s: Effective = %+v, want %+v", c.name, got, c.want)
		}
	}
}

// TestSmallest pins how a group of windows collapses to one and where its
// provenance comes from: the minimum, "default" when a default member sits at
// the minimum (the answer then rests on a guess), "derived" otherwise, and no
// window at all for no members or any unknown one (a minimum over the known
// members alone would over-state what a session can hold). A member with an
// empty Source counts as stated.
func TestSmallest(t *testing.T) {
	cases := []struct {
		name string
		in   []Window
		want Window
	}{
		{"tie prefers default", []Window{{262144, SourceSet}, {262144, SourceDefault}}, Window{262144, SourceDefault}},
		{"stated minimum", []Window{{1000000, SourceSet}, {262144, SourceSet}}, Window{262144, SourceDerived}},
		{"default at the minimum", []Window{{262144, SourceDefault}, {1000000, SourceSet}}, Window{262144, SourceDefault}},
		{"default above the minimum", []Window{{1000000, SourceDefault}, {262144, SourceSet}}, Window{262144, SourceDerived}},
		{"empty source is stated", []Window{{262144, ""}, {1000000, SourceDefault}}, Window{262144, SourceDerived}},
		{"none", nil, Window{}},
		{"a zero member", []Window{{262144, SourceSet}, {}}, Window{}},
	}
	for _, c := range cases {
		if got := Smallest(c.in...); got != c.want {
			t.Errorf("%s: Smallest = %+v, want %+v", c.name, got, c.want)
		}
	}
}

// TestDerivedAndAlias pins the alias step: Derived is the smallest effective
// window over every target and names the target that sets it (the first on a
// tie), a target that is missing or fails the row check gives no window and is
// named, and Alias returns the alias's own override first while still naming
// Derived's limiting target.
func TestDerivedAndAlias(t *testing.T) {
	cfg := aliasCfg()
	cfg.Models[0].ContextWindow = 1000000
	a := config.Alias{ID: "alias/x", Targets: []config.AliasTarget{{Model: "openrouter/a", Order: 1}, {Model: "openrouter/t", Order: 2}}}
	if got, lim := Derived(cfg, a); got != (Window{DefaultFloor, SourceDefault}) || lim != "openrouter/t" {
		t.Errorf("Derived = (%+v, %q), want ({262144 default}, openrouter/t)", got, lim)
	}
	if got, lim := Alias(cfg, a); got != (Window{DefaultFloor, SourceDefault}) || lim != "openrouter/t" {
		t.Errorf("Alias without an override = (%+v, %q), want Derived's", got, lim)
	}

	tie := config.Alias{ID: "alias/t", Targets: []config.AliasTarget{{Model: "openrouter/t", Order: 1}, {Model: "ollama/b", Order: 2}}}
	if got, lim := Derived(cfg, tie); got != (Window{DefaultFloor, SourceDefault}) || lim != "openrouter/t" {
		t.Errorf("tie: Derived = (%+v, %q), want the first target", got, lim)
	}

	// A tie between a stated and a default window names the default target,
	// the one that makes the result "default".
	cfg.Models[1].ContextWindow = DefaultFloor
	mixed := config.Alias{ID: "alias/mixed", Targets: []config.AliasTarget{{Model: "openrouter/t", Order: 1}, {Model: "ollama/b", Order: 2}}}
	if got, lim := Derived(cfg, mixed); got != (Window{DefaultFloor, SourceDefault}) || lim != "ollama/b" {
		t.Errorf("stated/default tie: Derived = (%+v, %q), want ({262144 default}, ollama/b)", got, lim)
	}
	cfg.Models[1].ContextWindow = 0

	// Every window stated: the smallest sets it, and is named.
	cfg.Models[1].ContextWindow = 200000
	cfg.Models = append(cfg.Models, config.Model{ID: "openrouter/c", ProviderID: "openrouter", ModelName: "c", ContextWindow: 1000000})
	stated := config.Alias{ID: "alias/s", Targets: []config.AliasTarget{{Model: "openrouter/a", Order: 1}, {Model: "openrouter/t", Order: 2}, {Model: "openrouter/c", Order: 3}}}
	if got, lim := Derived(cfg, stated); got != (Window{200000, SourceDerived}) || lim != "openrouter/t" {
		t.Errorf("stated minimum: Derived = (%+v, %q), want ({200000 derived}, openrouter/t)", got, lim)
	}
	cfg.Models[1].ContextWindow = 0

	// A native target with no window gives none, and is named.
	cfg.Models = append(cfg.Models, config.Model{ID: "claude/n", ProviderID: "claude", ModelName: "n", Native: true})
	native := config.Alias{ID: "alias/n", Targets: []config.AliasTarget{{Model: "openrouter/a", Order: 1}, {Model: "claude/n", Order: 2}}}
	if got, lim := Derived(cfg, native); got != (Window{}) || lim != "claude/n" {
		t.Errorf("native target: Derived = (%+v, %q), want (zero, claude/n)", got, lim)
	}

	// A target id on two rows fails CheckModelRow: no window, the target named.
	cfg.Models = append(cfg.Models, config.Model{ID: "openrouter/a", ProviderID: "ollama", ModelName: "a"})
	dup := config.Alias{ID: "alias/d", Targets: []config.AliasTarget{{Model: "ollama/b", Order: 1}, {Model: "openrouter/a", Order: 2}}}
	if got, lim := Derived(cfg, dup); got != (Window{}) || lim != "openrouter/a" {
		t.Errorf("duplicate row: Derived = (%+v, %q), want (zero, openrouter/a)", got, lim)
	}
	cfg.Models = cfg.Models[:len(cfg.Models)-1]

	// A redirect reads its target alias (one hop, as Config.AliasTargets):
	// with no override there it derives over that alias's targets.
	cfg.Aliases = []config.Alias{a, {ID: "alias/old", RedirectTo: "alias/x"}}
	redirect := cfg.Aliases[1]
	if got, lim := Alias(cfg, redirect); got != (Window{DefaultFloor, SourceDefault}) || lim != "openrouter/t" {
		t.Errorf("redirect, no override = (%+v, %q), want ({262144 default}, openrouter/t)", got, lim)
	}

	a.ContextWindow = 500000
	if got, lim := Alias(cfg, a); got != (Window{500000, SourceSet}) || lim != "openrouter/t" {
		t.Errorf("Alias with an override = (%+v, %q), want ({500000 set}, openrouter/t)", got, lim)
	}
	// The redirect carries the override of the alias it points at: a session
	// still on the old name declares the owner's cap, not a larger window.
	cfg.Aliases[0] = a
	if got, lim := Alias(cfg, redirect); got != (Window{500000, SourceSet}) || lim != "openrouter/t" {
		t.Errorf("redirect to an alias with an override = (%+v, %q), want ({500000 set}, openrouter/t)", got, lim)
	}

	missing := config.Alias{ID: "alias/m", Targets: []config.AliasTarget{{Model: "openrouter/a", Order: 1}, {Model: "ollama/ghost", Order: 2}}}
	if got, lim := Derived(cfg, missing); got != (Window{}) || lim != "ollama/ghost" {
		t.Errorf("missing target: Derived = (%+v, %q), want (zero, ollama/ghost)", got, lim)
	}
	if got, lim := Derived(cfg, config.Alias{ID: "alias/empty"}); got != (Window{}) || lim != "" {
		t.Errorf("no targets: Derived = (%+v, %q), want (zero, \"\")", got, lim)
	}
}

// TestShort pins the picker's CTX cell: unknown (zero or negative) is "-",
// values under 1000 stay whole, thousands round to "k" and millions to "M"
// with the rounding boundary at 999500, so the narrow column never shows
// "1000k".
func TestShort(t *testing.T) {
	for n, want := range map[int]string{-1: "-", 0: "-", 512: "512", 999: "999", 1000: "1k", 8192: "8k", 131072: "131k", 200000: "200k",
		262144: "262k", 999499: "999k", 999500: "1M", 1000000: "1M", 1048576: "1M", 1500000: "1.5M", 2097152: "2.1M"} {
		if got := Short(n); got != want {
			t.Errorf("Short(%d) = %q, want %q", n, got, want)
		}
	}
}
