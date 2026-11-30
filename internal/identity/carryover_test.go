package identity

import (
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

// carryOverFixture is the captured record of the modeltiers inventory pairs
// (aliases.toml's inventory half, as of 2026-11-29), relative to this
// package's directory. It is a copy, not a read of modeltiers' files: no Go
// test reads them, and the stage-3 split of aliases.toml deletes that half.
const carryOverFixture = "testdata/modeltiers-inventory.toml"

type carryPair struct {
	ProviderID string `toml:"provider_id"`
	ModelName  string `toml:"model_name"`
}

type carryAlias struct {
	Canonical string      `toml:"canonical"`
	Note      string      `toml:"note"`
	Inventory []carryPair `toml:"inventory"`
}

type carryIgnore struct {
	Reason    string    `toml:"reason"`
	Inventory carryPair `toml:"inventory"`
}

type carryFixture struct {
	Alias  []carryAlias  `toml:"alias"`
	Ignore []carryIgnore `toml:"ignore"`
}

func loadCarryFixture(t *testing.T) carryFixture {
	t.Helper()
	var f carryFixture
	if _, err := toml.DecodeFile(carryOverFixture, &f); err != nil {
		t.Fatalf("decode %s: %v", carryOverFixture, err)
	}
	return f
}

// TestCarryOverFixtureIsWhole pins the captured fixture's size: 12 alias
// pairs and 4 ignore pairs. It guards an empty or half-captured file and a
// stray source-level ignore (the Epoch "Mistral Large" one stays in
// aliases.toml and has no inventory pair).
func TestCarryOverFixtureIsWhole(t *testing.T) {
	f := loadCarryFixture(t)
	pairs := 0
	for _, a := range f.Alias {
		pairs += len(a.Inventory)
	}
	if pairs != 12 {
		t.Errorf("alias pairs = %d, want 12", pairs)
	}
	if len(f.Ignore) != 4 {
		t.Errorf("ignore pairs = %d, want 4", len(f.Ignore))
	}
}

// TestEveryModeltiersAliasPairResolvesToItsKey proves that each inventory
// pair modeltiers aliased resolves in the shipped catalog to an identity
// with the same models.dev key (ignoring case) and the note moved
// unchanged, so PR3 can drop that half of aliases.toml without losing an
// answer.
func TestEveryModeltiersAliasPairResolvesToItsKey(t *testing.T) {
	c := Load("").Catalog
	for _, a := range loadCarryFixture(t).Alias {
		for _, p := range a.Inventory {
			pair := p.ProviderID + "/" + p.ModelName
			e, ok := c.Resolve(p.ProviderID, p.ModelName)
			if !ok {
				t.Errorf("%s does not resolve in the shipped catalog", pair)
				continue
			}
			if !strings.EqualFold(e.ModelsDevKey, a.Canonical) {
				t.Errorf("%s resolves to %s with key %q, want %q", pair, e.Name, e.ModelsDevKey, a.Canonical)
			}
			if !strings.Contains(e.Evidence, a.Note) {
				t.Errorf("%s: evidence of %s does not carry the modeltiers note verbatim", pair, e.Name)
			}
		}
	}
}

// TestEveryModeltiersIgnorePairIsAKeylessIdentity proves that each pair
// modeltiers ignored is a key-less identity carrying the reason verbatim: a
// key would make PR3 write an entry for a non-model (an embedding row, a
// fine-tune).
func TestEveryModeltiersIgnorePairIsAKeylessIdentity(t *testing.T) {
	c := Load("").Catalog
	for _, ig := range loadCarryFixture(t).Ignore {
		pair := ig.Inventory.ProviderID + "/" + ig.Inventory.ModelName
		e, ok := c.Resolve(ig.Inventory.ProviderID, ig.Inventory.ModelName)
		if !ok {
			t.Errorf("%s does not resolve in the shipped catalog", pair)
			continue
		}
		if e.ModelsDevKey != "" {
			t.Errorf("%s resolves to %s with key %q, want none", pair, e.Name, e.ModelsDevKey)
		}
		if !strings.Contains(e.Evidence, ig.Reason) {
			t.Errorf("%s: evidence of %s does not carry the modeltiers reason verbatim", pair, e.Name)
		}
	}
}

// TestCarryOverIdentities pins the six identities this seed added (name,
// family, key, vendor) and the FP16 row of qwen3.8-27b, so a rename, a lost
// key or a dropped entry shows here and not in a later stage.
func TestCarryOverIdentities(t *testing.T) {
	c := Load("").Catalog
	for _, w := range []struct{ name, family, key, vendor string }{
		{"mistral-large-3", "mistral-large-3", "mistral/mistral-large-2512", "mistral"},
		{"nemotron-3.5-lightning", "nemotron-3.5", "nvidia/nemotron-3.5-lightning", "nvidia"},
		{"ornith-1.5-35b", "ornith-1.5", "deepreinforce/ornith-1.5-35b-a3b", "deepreinforce"},
		{"nomic-embed-text", "nomic-embed-text", "", ""},
		{"medgemma-27b", "medgemma", "", ""},
		{"ornith-1.5-9b", "ornith-1.5", "", ""},
	} {
		e, ok := c.ByName(w.name)
		if !ok {
			t.Errorf("identity %s is not in the shipped catalog", w.name)
			continue
		}
		if e.Family != w.family || e.ModelsDevKey != w.key || e.Vendor != w.vendor {
			t.Errorf("%s = family %q key %q vendor %q, want %q %q %q",
				w.name, e.Family, e.ModelsDevKey, e.Vendor, w.family, w.key, w.vendor)
		}
	}

	const fp16 = "Youssofal/Qwen3.8-27B-MTPLX-Optimized-Quality-FP16"
	e, ok := c.Resolve("mtplx", fp16)
	if !ok || e.Name != "qwen3.8-27b" {
		t.Fatalf("mtplx/%s resolves to %q (found %v), want qwen3.8-27b", fp16, e.Name, ok)
	}
	for _, r := range e.Rows {
		if r.ProviderID == "mtplx" && r.ModelName == fp16 {
			if r.Build != "8bit+mtp+fp16" {
				t.Errorf("FP16 row build = %q, want 8bit+mtp+fp16", r.Build)
			}
			return
		}
	}
	t.Errorf("qwen3.8-27b has no mtplx/%s row", fp16)
}

// TestShippedVersionWasBumped pins the shipped catalog's version. Change it
// with every bump of data/identity.toml (its header requires one): scoring
// files carry the version they were written against.
func TestShippedVersionWasBumped(t *testing.T) {
	if got := Load("").Catalog.Version; got != "2026-11-29.3" {
		t.Errorf("shipped version = %q, want 2026-11-29.3", got)
	}
}
