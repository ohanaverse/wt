package main

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/ohanaverse/wt/internal/identity"
	"github.com/ohanaverse/wt/internal/jsonshape"
)

// identityListFixture is `wt-model identity list --json`'s contract fixture
// in docs/contracts (style guide J3): one document in the shape the
// command prints, with a shipped identity carrying a supersedes name and a
// build, one the overlay extended (shipped+overlay), and one note.
const identityListFixture = "../../docs/contracts/identity-list.sample.json"

// identityFixtureShipped and identityFixtureOverlay build the fixture's
// catalog: qwen3.8-27b ships with one row (an 8bit build) and a superseded
// name, glm-5 ships with one row, and the overlay adds an ollama row to
// qwen3.8-27b.
const identityFixtureShipped = `schema = 1
version = "2026-11-29.0"

[[identity]]
identity_name = "qwen3.8-27b"
identity_family = "qwen3.8"
vendor = "alibaba"
models_dev_key = "alibaba/qwen3.8-27b"
supersedes = ["qwen3.8-27b-instruct"]
checked_on = "2026-11-29"
evidence = "model card names the omlx build, read 2026-11-29"

[[identity.rows]]
provider_id = "omlx"
model_name = "Qwen3.8-27B-8bit"
build = "8bit"

[[identity]]
identity_name = "glm-5"
identity_family = "glm"
vendor = "zai"
models_dev_key = "zai/glm-5"
checked_on = "2026-11-29"
evidence = "ollama library page read 2026-11-29"

[[identity.rows]]
provider_id = "ollama"
model_name = "glm-5"
`

const identityFixtureOverlay = `schema = 1

[[identity]]
identity_name = "qwen3.8-27b"
identity_family = "qwen3.8"
checked_on = "2026-11-29"
evidence = "same weights as the omlx row (added 2026-11-29)"

[[identity.rows]]
provider_id = "ollama"
model_name = "qwen3.8:27b"
`

// TestIdentityListJSONMatchesFixture pins `wt-model identity list --json` to
// its fixture byte for byte: the same catalog gives exactly the fixture's
// document (every key always written, arrays never null, two-space indent),
// and the fixture holds exactly the keys the Go type writes. A key added or
// renamed fails here until the fixture changes in the same change.
func TestIdentityListJSONMatchesFixture(t *testing.T) {
	shipped, problems, err := identity.ParseShipped([]byte(identityFixtureShipped))
	if err != nil || len(problems) != 0 {
		t.Fatalf("shipped: %v %v", err, problems)
	}
	overlay, problems, err := identity.ParseOverlay([]byte(identityFixtureOverlay))
	if err != nil || len(problems) != 0 {
		t.Fatalf("overlay: %v %v", err, problems)
	}
	merged, problems := identity.Merge(shipped, overlay)
	if len(problems) != 0 {
		t.Fatalf("merge: %v", problems)
	}
	h := testHost()
	h.identityLoad = func() identity.Loaded {
		return identity.Loaded{
			Catalog:     merged,
			OverlayPath: "/Users/user_name/.config/wt-model/identity.toml",
			Notes:       []string{`identity: overlay /Users/user_name/.config/wt-model/identity.toml: entry "clef": evidence needs a date`},
		}
	}
	out, errOut, err := execWTModel(t, h, "identity", "list", "--json")
	if err != nil || errOut != "" {
		t.Fatalf("err %v stderr %q", err, errOut)
	}
	want, err := os.ReadFile(identityListFixture)
	if err != nil {
		t.Fatal(err)
	}
	if out != string(want) {
		t.Fatalf("identity list --json =\n%s\nwant the fixture\n%s", out, want)
	}
	jsonshape.Check(t, "identity-list", want, reflect.TypeFor[identityListJSON]())
	if keys := jsonKeySet(t, want); !reflect.DeepEqual(keys, []string{"catalog_version", "identities", "notes", "overlay", "schema"}) {
		t.Errorf("top-level keys %v", keys)
	}
	var doc identityListJSON
	if err := json.Unmarshal(want, &doc); err != nil {
		t.Fatal(err)
	}
	sources := map[string]string{}
	for _, e := range doc.Identities {
		sources[e.IdentityName] = e.Source
	}
	if sources["qwen3.8-27b"] != "shipped+overlay" || sources["glm-5"] != "shipped" {
		t.Errorf("fixture sources = %v, want one shipped and one shipped+overlay", sources)
	}
}

// identitySuggestFixture is `wt-model identity suggest --json`'s contract
// fixture: a suggestion with a proposal, one without (identity_name "") and
// one note.
const identitySuggestFixture = "../../docs/contracts/identity-suggest.sample.json"

// TestIdentitySuggestJSONMatchesFixture pins `wt-model identity suggest
// --json` to its fixture byte for byte (schema, suggestions always an array,
// notes always an array, two-space indent) and the fixture to the keys the Go
// type writes, so a renamed key fails until the fixture changes with it.
func TestIdentitySuggestJSONMatchesFixture(t *testing.T) {
	modelHome(t, identitySuggestRegistry)
	h := identityCatalogHost(t, "/Users/user_name/.config/wt-model/identity.toml")
	load := h.identityLoad
	h.identityLoad = func() identity.Loaded {
		l := load()
		l.Notes = []string{`identity: overlay /Users/user_name/.config/wt-model/identity.toml: entry "clef": evidence needs a date`}
		return l
	}
	out, errOut, err := execWTModel(t, h, "identity", "suggest", "--json")
	if err != nil || errOut != "" {
		t.Fatalf("err %v stderr %q", err, errOut)
	}
	want, err := os.ReadFile(identitySuggestFixture)
	if err != nil {
		t.Fatal(err)
	}
	if out != string(want) {
		t.Fatalf("identity suggest --json =\n%s\nwant the fixture\n%s", out, want)
	}
	jsonshape.Check(t, "identity-suggest", want, reflect.TypeFor[identitySuggestJSON]())
	if keys := jsonKeySet(t, want); !reflect.DeepEqual(keys, []string{"notes", "schema", "suggestions"}) {
		t.Errorf("top-level keys %v", keys)
	}
}
