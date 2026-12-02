package main

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/identity"
	"github.com/ohanaverse/local-ai-setup/wt/internal/scores"
	"github.com/ohanaverse/local-ai-setup/wt/internal/scorestest"
)

// aliasShowFixture is `wt-model alias show --json`'s contract fixture at the
// monorepo root (style guide J3).
const aliasShowFixture = "../../../docs/contracts/alias-show.sample.json"

// aliasShowRegistry is aliasRegistry plus a priced, stamped model and alias
// alias/main over three targets: the priced model (scored), openrouter/small
// (stated window below the alias's own 200000 override) and openrouter/unknown
// (no window stated: the default), with alias/old redirecting to it.
const aliasShowRegistry = aliasRegistry + `
[[models]]
id = "openrouter/priced"
family = "f"
provider_id = "openrouter"
model_name = "org/priced"
tags = []
context_window = 262144
pricing_updated_at = "2026-11-20T10:00:00Z"

[models.cost]
input_price_per_million = 1.5
cache_price_per_million = 0.15
output_price_per_million = 6

[[aliases]]
id = "alias/main"
targets = [
    { model = "openrouter/priced", order = 1 },
    { model = "openrouter/small", order = 2 },
    { model = "openrouter/unknown", order = 2 },
]
context_window = 200000

[[aliases]]
id = "alias/old"
redirect_to = "alias/main"
`

// showScores makes h's scores seams answer a catalog that knows
// openrouter/priced (scored S44, standard, high) and openrouter/small
// (listed, not scored), and nothing else.
func showScores(t *testing.T, h *host) {
	t.Helper()
	e := scorestest.Scored("S44", 44)
	e.IdentityName, e.Label = "priced-1", "standard"
	built := scorestest.Build(t, []identity.Entry{
		scorestest.Ident("priced-1", "priced", "openrouter/org/priced"),
		scorestest.Ident("small-1", "small", "openrouter/org/small"),
	}, e)
	h.identityLoad = func() identity.Loaded { return identity.Loaded{Catalog: *built.Catalog} }
	h.scoresLoad = func(*identity.Catalog) scores.Result { return built.Result }
}

// TestAliasShowJSONMatchesFixture pins `wt-model alias show --json` (#806) to
// its fixture byte for byte: version, the alias (id, redirect_to, context and
// context_source: set, derived or default) and per target its order, model,
// known, identity keys, score_display, score_label, confidence, price
// (input, cache, output, time_priced), subscription, pricing_updated_at, its
// own context and context_source and below_alias; then warnings, always
// present. A key added or renamed fails here until the fixture moves in the
// same change, and session-side readers rely on it. The fixture holds no
// litellm_params.
func TestAliasShowJSONMatchesFixture(t *testing.T) {
	h, _, _ := aliasEnv(t, aliasShowRegistry)
	showScores(t, h)
	out, errOut, err := execAlias(t, h, "alias", "show", "alias/main", "--json")
	if err != nil || errOut != "" {
		t.Fatalf("err %v stderr %q", err, errOut)
	}
	want, err := os.ReadFile(aliasShowFixture)
	if err != nil {
		t.Fatal(err)
	}
	if out != string(want) {
		t.Fatalf("alias show --json =\n%s\nwant the fixture\n%s", out, want)
	}
	if keys := jsonKeySet(t, want); !reflect.DeepEqual(keys, []string{"alias", "version", "warnings"}) {
		t.Errorf("top-level keys %v", keys)
	}
	if strings.Contains(out, "litellm_params") || strings.Contains(out, aliasKeySentinel) {
		t.Error("the document carries a route's parameters")
	}
}

// TestAliasShowText pins the text view: a header naming the alias and where
// its window comes from, one row per target lowest order first with the
// identity, tier, confidence, prices, the pricing date and the target's own
// window, a < after a window below the alias's, and the legend lines for the
// marks used. A redirect shows the targets of the alias it redirects to and
// says so.
func TestAliasShowText(t *testing.T) {
	h, _, _ := aliasEnv(t, aliasShowRegistry)
	showScores(t, h)
	out, errOut, err := execAlias(t, h, "alias", "show", "alias/main")
	if err != nil || errOut != "" {
		t.Fatalf("err %v stderr %q", err, errOut)
	}
	for _, want := range []string{
		"alias/main  context 200000 (set)\n",
		"ORDER", "IDENTITY", "TIER", "CONF", "IN", "CACHE", "OUT", "PRICED", "CONTEXT",
		"openrouter/priced", "priced-1", "S44", "high", "1.50", "0.15", "6.00", "2026-11-20", "262144",
		"131072 <",
		"262144*",
		"<: below the alias's window of 200000\n",
		"*: the target states no window; 262144 is the default\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("show lacks %q:\n%s", want, out)
		}
	}
	out, _, err = execAlias(t, h, "alias", "show", "alias/old")
	if err != nil || !strings.HasPrefix(out, "alias/old  redirect to alias/main  context 200000 (set)\n") || !strings.Contains(out, "openrouter/priced") {
		t.Fatalf("redirect: err %v\n%s", err, out)
	}
}

// TestAliasShowRefusesAMissingAlias pins exit 1 for an id that is not an
// alias, in text and JSON alike; the JSON form is still one document with
// the error object (J4), so a script reading stdout gets a document.
func TestAliasShowRefusesAMissingAlias(t *testing.T) {
	h, _, _ := aliasEnv(t, aliasShowRegistry)
	_, _, err := execAlias(t, h, "alias", "show", "alias/none")
	if err == nil || !strings.Contains(err.Error(), `alias not found: "alias/none"`) || exitcode.Of(err) != 1 {
		t.Fatalf("text: err %v (exit %d)", err, exitcode.Of(err))
	}
	out, _, err := execAlias(t, h, "alias", "show", "alias/none", "--json")
	if err == nil || exitcode.Of(err) != 1 {
		t.Fatalf("json: err %v (exit %d)", err, exitcode.Of(err))
	}
	var doc struct {
		Alias *json.RawMessage `json:"alias"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil || doc.Alias != nil || doc.Error == nil || !strings.Contains(doc.Error.Message, "alias/none") {
		t.Fatalf("json document %q: %v", out, err)
	}
}

// TestAliasShowTrimsTheID pins that `alias show` trims its argument before the
// lookup, as `alias target` and `alias set --from` do: a padded id (quoted or
// pasted) shows the alias, not "alias not found".
func TestAliasShowTrimsTheID(t *testing.T) {
	h, _, _ := aliasEnv(t, aliasShowRegistry)
	showScores(t, h)
	want, _, err := execAlias(t, h, "alias", "show", "alias/main")
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := execAlias(t, h, "alias", "show", "  alias/main ")
	if err != nil || got != want {
		t.Fatalf("padded id: err %v\n%s\nwant\n%s", err, got, want)
	}
}

// TestAliasShowEscapesRegistryText pins that registry text reaching the
// terminal carries no control sequence: a target id with an escape byte is
// shown escaped in the table and in the warning that names it.
func TestAliasShowEscapesRegistryText(t *testing.T) {
	h, _, _ := aliasEnv(t, aliasRegistry+`
[[aliases]]
id = "alias/evil"
targets = [{ model = "openrouter/big" }, { model = "openrouter/\u001b[2Jgone" }]
`)
	out, errOut, err := execAlias(t, h, "alias", "show", "alias/evil")
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(out+errOut, 0x1b) || !strings.Contains(out, `\x1b`) {
		t.Fatalf("raw escape or none shown:\nstdout %q\nstderr %q", out, errOut)
	}
}

// TestAliasShowJSONUnknownTarget pins the document for a target the registry
// has no model for: known false with every value null (below_alias false),
// the alias's context null (a missing target leaves it unknown) and one
// warning naming the fault, so a reader never mistakes a gap for a price or
// a window.
func TestAliasShowJSONUnknownTarget(t *testing.T) {
	h, _, _ := aliasEnv(t, aliasRegistry+`
[[aliases]]
id = "alias/gap"
targets = [{ model = "openrouter/big" }, { model = "openrouter/gone", order = 2 }]
`)
	out, _, err := execAlias(t, h, "alias", "show", "alias/gap", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Alias struct {
			Context *int             `json:"context"`
			Targets []map[string]any `json:"targets"`
		} `json:"alias"`
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Alias.Context != nil || len(doc.Warnings) != 1 || !strings.Contains(doc.Warnings[0], "openrouter/gone") {
		t.Fatalf("context %v warnings %q", doc.Alias.Context, doc.Warnings)
	}
	gone := doc.Alias.Targets[1]
	if gone["model"] != "openrouter/gone" || gone["known"] != false || gone["below_alias"] != false {
		t.Fatalf("unknown target %v", gone)
	}
	for _, k := range []string{"identity_name", "score_display", "price", "subscription", "pricing_updated_at", "context"} {
		if v, ok := gone[k]; !ok || v != nil {
			t.Errorf("%s = %v (present %v), want null", k, v, ok)
		}
	}
}
