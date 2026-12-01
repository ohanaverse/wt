package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/identity"
	"github.com/ohanaverse/local-ai-setup/wt/internal/localmodels"
)

// identityShippedForList is a one-identity catalog: the omlx 6-bit row of
// modelListConfig is the qwen3.8-27b identity, nothing else is listed.
const identityShippedForList = `schema = 1
version = "2026-11-29.0"

[[identity]]
identity_name = "qwen3.8-27b"
identity_family = "qwen3.8"
checked_on = "2026-11-29"
evidence = "model card read 2026-11-29"

[[identity.rows]]
provider_id = "omlx"
model_name = "Qwen3.8-27B-Instruct-MLX-6bit"
`

// listIdentityLoaded is identityShippedForList as the host seam returns it.
func listIdentityLoaded(t *testing.T) identity.Loaded {
	t.Helper()
	c, problems, err := identity.ParseShipped([]byte(identityShippedForList))
	if err != nil || len(problems) != 0 {
		t.Fatalf("identityShippedForList: %v %v", err, problems)
	}
	return identity.Loaded{Catalog: c}
}

// twoModelConfig is a registry of two cloud models, for the identity-note
// tests.
func twoModelConfig() *config.Config {
	return &config.Config{
		Providers: []config.Provider{{ID: "openrouter", Location: config.LocationCloud, Auth: config.AuthConfig{Type: "api_key"}}},
		Models: []config.Model{
			{ID: "openrouter/a", Family: "a", ProviderID: "openrouter", ModelName: "vendor/a"},
			{ID: "openrouter/b", Family: "b", ProviderID: "openrouter", ModelName: "vendor/b"},
		},
	}
}

// identityKeysOf decodes a --json listing into id -> {identity_name,
// identity_family}, failing when a row lacks either key.
func identityKeysOf(t *testing.T, out []byte) map[string][2]string {
	t.Helper()
	var doc struct {
		Models []map[string]json.RawMessage `json:"models"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	got := map[string][2]string{}
	for _, row := range doc.Models {
		var id, name, fam string
		_ = json.Unmarshal(row["id"], &id)
		rawName, okName := row["identity_name"]
		rawFam, okFam := row["identity_family"]
		if !okName || !okFam {
			t.Errorf("row %s lacks an identity key: %v", id, row)
			continue
		}
		_ = json.Unmarshal(rawName, &name)
		_ = json.Unmarshal(rawFam, &fam)
		got[id] = [2]string{name, fam}
	}
	return got
}

// TestModelListJSONCarriesIdentityKeys pins that every --json row has both
// identity keys: the catalog's strings for a row it lists and "" for the
// rest (and for every row when the caller has no catalog), so a reader never
// tests for an absent key. The registry's own free-form family keeps its key
// and its meaning.
func TestModelListJSONCarriesIdentityKeys(t *testing.T) {
	var out, errOut bytes.Buffer
	probe := probeOf(modelListSnapshot())
	ids := identityLookup(listIdentityLoaded(t))
	if err := runModelListWith(&out, &errOut, probe, modelListConfig(), true, 0, ids); err != nil {
		t.Fatal(err)
	}
	got := identityKeysOf(t, out.Bytes())
	if len(got) < 2 {
		t.Fatalf("want several rows, got %v", got)
	}
	for id, keys := range got {
		want := [2]string{}
		if id == "omlx/Qwen3.8-27B-Instruct-MLX-6bit" {
			want = [2]string{"qwen3.8-27b", "qwen3.8"}
		}
		if keys != want {
			t.Errorf("row %s identity = %v, want %v", id, keys, want)
		}
	}

	out.Reset()
	if err := runModelList(&out, &errOut, probe, modelListConfig(), true, 0); err != nil {
		t.Fatal(err)
	}
	for id, keys := range identityKeysOf(t, out.Bytes()) {
		if keys != [2]string{} {
			t.Errorf("no catalog: row %s identity = %v, want both empty", id, keys)
		}
	}
}

// TestModelListNotesRowsWithoutIdentity pins the one stderr line a text
// listing prints for rows the catalog does not know (and where to find
// them), its singular form, and when it stays silent: a registry whose only
// row has no identity by design (claude/native), --json, and a caller with no
// catalog, so existing callers' stderr does not change.
func TestModelListNotesRowsWithoutIdentity(t *testing.T) {
	onlyA := func(_, m string) (string, string) {
		if m == "vendor/a" {
			return "a-1", "a"
		}
		return "", ""
	}
	none := func(string, string) (string, string) { return "", "" }
	run := func(cfg *config.Config, asJSON bool, ids func(string, string) (string, string)) string {
		t.Helper()
		var out, errOut bytes.Buffer
		if err := runModelListWith(&out, &errOut, probeOf(localmodels.Snapshot{}), cfg, asJSON, 0, ids); err != nil {
			t.Fatal(err)
		}
		return errOut.String()
	}
	if got, want := run(twoModelConfig(), false, onlyA), "wt-model: note: 1 model has no identity (wt-model identity suggest lists them)\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
	if got, want := run(twoModelConfig(), false, none), "wt-model: note: 2 models have no identity (wt-model identity suggest lists them)\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
	native := &config.Config{
		Providers: []config.Provider{{ID: "claude", Location: config.LocationCloud, Auth: config.AuthConfig{Type: "none"}}},
		Models:    []config.Model{{ID: "claude/native", Family: "claude", ProviderID: "claude", ModelName: "native"}},
	}
	if got := run(native, false, none); got != "" {
		t.Errorf("a registry of only claude/native: stderr = %q, want nothing", got)
	}
	if got := run(twoModelConfig(), true, onlyA); got != "" {
		t.Errorf("--json: stderr = %q, want nothing", got)
	}
	if got := run(twoModelConfig(), false, nil); got != "" {
		t.Errorf("no catalog: stderr = %q, want nothing", got)
	}
}

// TestModelListCommandReadsTheHostCatalog runs the real command over a
// registry on a host whose catalog lists its one row: the --json row carries
// the catalog's identity and the text listing has no note, so the command
// wires the host's identityLoad seam into the listing.
func TestModelListCommandReadsTheHostCatalog(t *testing.T) {
	modelHome(t, `
[[providers]]
id = "omlx"
location = "local"
[providers.auth]
type = "none"

[[models]]
id = "omlx/Qwen3.8-27B-Instruct-MLX-6bit"
family = "qwen"
provider_id = "omlx"
model_name = "Qwen3.8-27B-Instruct-MLX-6bit"
`)
	h := testHost()
	h.probeInventory = probeOf(localmodels.Snapshot{})
	h.identityLoad = func() identity.Loaded { return listIdentityLoaded(t) }
	out, errOut, err := execWTModel(t, h, "model", "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][2]string{"omlx/Qwen3.8-27B-Instruct-MLX-6bit": {"qwen3.8-27b", "qwen3.8"}}
	if got := identityKeysOf(t, []byte(out)); len(got) != 1 || got["omlx/Qwen3.8-27B-Instruct-MLX-6bit"] != want["omlx/Qwen3.8-27B-Instruct-MLX-6bit"] {
		t.Errorf("identity keys = %v, want %v", got, want)
	}
	text, errOut, err := execWTModel(t, h, "model", "list")
	if err != nil || strings.Contains(errOut, "no identity") || !strings.Contains(text, "omlx/Qwen3.8-27B-Instruct-MLX-6bit") {
		t.Errorf("text listing: err = %v, stderr = %q, stdout = %q", err, errOut, text)
	}
}

// TestModelListCommandPrintsTheCatalogNotes pins ruling R8 and the positive
// wiring of the no-identity line through the real command: a catalog that
// lists none of the registry's rows makes the text listing say how many
// have none, and a note the catalog loaded with (a broken overlay entry,
// from the real loader) is a stderr line in text and --json alike, with
// stdout still the document alone.
func TestModelListCommandPrintsTheCatalogNotes(t *testing.T) {
	modelHome(t, `
[[providers]]
id = "omlx"
location = "local"
[providers.auth]
type = "none"

[[models]]
id = "omlx/unlisted-a"
family = "x"
provider_id = "omlx"
model_name = "unlisted-a"

[[models]]
id = "omlx/unlisted-b"
family = "x"
provider_id = "omlx"
model_name = "unlisted-b"
`)
	h, _ := brokenOverlayHost(t)
	h.probeInventory = probeOf(localmodels.Snapshot{})
	wantNote := `entry "Bad Name"`

	_, errOut, err := execWTModel(t, h, "model", "list")
	if err != nil || !strings.Contains(errOut, "wt-model: note: 2 models have no identity (wt-model identity suggest lists them)\n") || !strings.Contains(errOut, wantNote) {
		t.Errorf("text: err = %v, stderr = %q; want the no-identity line and the note", err, errOut)
	}

	out, errOut, err := execWTModel(t, h, "model", "list", "--json")
	if err != nil || !strings.Contains(errOut, wantNote) {
		t.Errorf("--json: err = %v, stderr = %q; want the note", err, errOut)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Errorf("--json stdout is not one document: %v\n%s", err, out)
	}
}
