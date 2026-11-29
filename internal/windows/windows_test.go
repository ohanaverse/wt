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

// TestAliasWindowWithheldWhenATargetIsUnknown pins Review Focus 4: an alias
// declares no window (0) when any one target's window is unknown, or a
// target names no model, and `limiting` names that target. A min over the
// known targets alone would over-declare, and Claude would compact too late
// on the target with the smaller window.
func TestAliasWindowWithheldWhenATargetIsUnknown(t *testing.T) {
	cfg := aliasCfg()
	a := config.Alias{ID: "alias/x", Targets: []config.AliasTarget{{Model: "openrouter/a", Order: 1}, {Model: "ollama/b", Order: 2}}}
	if got, lim := Alias(cfg, a); got != 0 || lim != "ollama/b" {
		t.Errorf("Alias = (%d, %q), want (0, ollama/b): the local target's window is unknown", got, lim)
	}
	a.Targets[1].Model = "ollama/ghost"
	if got, lim := Alias(cfg, a); got != 0 || lim != "ollama/ghost" {
		t.Errorf("Alias = (%d, %q), want (0, ollama/ghost): a missing target", got, lim)
	}
	if got, _ := Alias(cfg, config.Alias{ID: "alias/empty"}); got != 0 {
		t.Errorf("an alias with no targets read %d, want 0", got)
	}
}

// TestAliasWindowIsTheMinimum pins Review Focus 4 from the other side: with
// every target's registry window known, the alias declares the smallest and
// names the target that sets it.
func TestAliasWindowIsTheMinimum(t *testing.T) {
	cfg := aliasCfg()
	cfg.Models[1].ContextWindow = 128000
	cfg.Models[2].ContextWindow = 32768
	a := config.Alias{ID: "alias/x", Targets: []config.AliasTarget{
		{Model: "openrouter/a", Order: 1}, {Model: "openrouter/t", Order: 2}, {Model: "ollama/b", Order: 3}}}
	if got, lim := Alias(cfg, a); got != 32768 || lim != "ollama/b" {
		t.Errorf("Alias = (%d, %q), want (32768, ollama/b)", got, lim)
	}
	a.Targets = a.Targets[:2]
	if got, lim := Alias(cfg, a); got != 128000 || lim != "openrouter/t" {
		t.Errorf("Alias = (%d, %q), want (128000, openrouter/t)", got, lim)
	}
}

// TestAliasWindowWithheldWhenACloudTargetHasNoRegistryWindow pins that a cloud
// target needs its own registry window to complete an alias: with none on
// openrouter/t the alias is withheld and names it, and giving it one
// declares the minimum.
func TestAliasWindowWithheldWhenACloudTargetHasNoRegistryWindow(t *testing.T) {
	cfg := aliasCfg()
	a := config.Alias{ID: "alias/x", Targets: []config.AliasTarget{{Model: "openrouter/a", Order: 1}, {Model: "openrouter/t", Order: 2}}}
	if got, lim := Alias(cfg, a); got != 0 || lim != "openrouter/t" {
		t.Errorf("Alias = (%d, %q), want (0, openrouter/t): no registry window", got, lim)
	}
	cfg.Models[1].ContextWindow = 100000
	if got, lim := Alias(cfg, a); got != 100000 || lim != "openrouter/t" {
		t.Errorf("Alias = (%d, %q), want (100000, openrouter/t)", got, lim)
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

// TestMin pins the minimum used for a profile row and an alias: one unknown
// value (0) makes the whole answer unknown (0), because a window declared for
// some of the models says nothing about the others, which may be smaller.
func TestMin(t *testing.T) {
	if Min() != 0 || Min(5, 0) != 0 || Min(0, 5) != 0 || Min(7, 3, 9) != 3 {
		t.Error("Min must be 0 for none or any unknown, else the smallest")
	}
}
