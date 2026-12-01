package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/identity"
)

// identityShipped is the small shipped catalog the identity tests load: one
// identity with one row and one with none.
const identityShipped = `schema = 1
version = "2026-11-29.0"

[[identity]]
identity_name = "qwen3.8-27b"
identity_family = "qwen3.8"
checked_on = "2026-11-29"
evidence = "model card read 2026-11-29"

[[identity.rows]]
provider_id = "omlx"
model_name = "Qwen3.8-27B-8bit"
build = "8bit"

[[identity]]
identity_name = "glm-5"
identity_family = "glm"
checked_on = "2026-11-29"
evidence = "model card read 2026-11-29"
`

// identityCatalogHost is a testHost whose catalog is identityShipped with the
// overlay at overlayPath ("" for none), re-read on every call as the real
// seam is.
func identityCatalogHost(t *testing.T, overlayPath string) *host {
	t.Helper()
	h := testHost()
	h.identityLoad = func() identity.Loaded {
		c, problems, err := identity.ParseShipped([]byte(identityShipped))
		if err != nil || len(problems) != 0 {
			t.Fatalf("identityShipped: %v %v", err, problems)
		}
		l := identity.Loaded{Catalog: c, OverlayPath: overlayPath}
		if overlayPath == "" {
			return l
		}
		data, err := os.ReadFile(overlayPath)
		if err != nil {
			return l
		}
		overlay, problems, err := identity.ParseOverlay(data)
		if err != nil || len(problems) != 0 {
			t.Fatalf("overlay: %v %v", err, problems)
		}
		l.Catalog, _ = identity.Merge(c, overlay)
		return l
	}
	return h
}

// jsonEqual compares two decoded JSON objects by their encodings.
func jsonEqual(a, b map[string]any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// TestIdentityListPrintsOneLinePerIdentity pins the listing's columns (NAME,
// FAMILY, ROWS, SOURCE) and that --json is the schema-1 document, so a reader
// of either sees every identity the catalog holds.
func TestIdentityListPrintsOneLinePerIdentity(t *testing.T) {
	h := identityCatalogHost(t, "")
	out, errOut, err := execWTModel(t, h, "identity", "list")
	if err != nil || errOut != "" {
		t.Fatalf("err %v stderr %q", err, errOut)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("want a header and two identities, got:\n%s", out)
	}
	for _, col := range []string{"NAME", "FAMILY", "ROWS", "SOURCE"} {
		if !strings.Contains(lines[0], col) {
			t.Errorf("header %q lacks %s", lines[0], col)
		}
	}
	if got := strings.Join(strings.Fields(lines[1]), " "); got != "qwen3.8-27b qwen3.8 1 shipped" {
		t.Errorf("first row = %q", got)
	}
	if got := strings.Join(strings.Fields(lines[2]), " "); got != "glm-5 glm 0 shipped" {
		t.Errorf("second row = %q", got)
	}

	out, _, err = execWTModel(t, h, "identity", "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc identityListJSON
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Schema != 1 || doc.CatalogVersion != "2026-11-29.0" || len(doc.Identities) != 2 {
		t.Errorf("document = %+v", doc)
	}
	if strings.Contains(out, "null") {
		t.Errorf("--json holds a null:\n%s", out)
	}
}

// TestIdentityListPutsCatalogNotesOnStderr pins that a problem the catalog
// loaded with is a stderr line and not an error: the listing still prints.
func TestIdentityListPutsCatalogNotesOnStderr(t *testing.T) {
	h := identityCatalogHost(t, "")
	load := h.identityLoad
	h.identityLoad = func() identity.Loaded {
		l := load()
		l.Notes = []string{"identity: overlay /x: bad entry", "identity: second"}
		return l
	}
	out, errOut, err := execWTModel(t, h, "identity", "list")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "qwen3.8-27b") {
		t.Errorf("stdout lacks the identities:\n%s", out)
	}
	if errOut != "wt-model: note: identity: overlay /x: bad entry\nwt-model: note: identity: second\n" {
		t.Errorf("stderr = %q, want one line per note", errOut)
	}
}

// TestIdentityResolveSplitsOnTheFirstSlash pins the argument form: a
// provider id never holds a slash but a model name may, so only the first
// slash divides them. A hit prints the identity and exits 0; a miss is exit 1
// with one error line; --json says matched either way.
func TestIdentityResolveSplitsOnTheFirstSlash(t *testing.T) {
	h := testHost()
	h.identityLoad = func() identity.Loaded {
		c, problems, err := identity.ParseShipped([]byte(identityShipped + `
[[identity.rows]]
provider_id = "openrouter"
model_name = "anthropic/claude-sonnet-5.5"
`))
		if err != nil || len(problems) != 0 {
			t.Fatalf("catalog: %v %v", err, problems)
		}
		return identity.Loaded{Catalog: c}
	}
	// The appended rows block belongs to the last identity, glm-5.
	out, _, err := execWTModel(t, h, "identity", "resolve", "openrouter/anthropic/claude-sonnet-5.5")
	if err != nil || out != "glm-5  glm\n" {
		t.Fatalf("hit = %q, %v", out, err)
	}
	out, _, err = execWTModel(t, h, "identity", "resolve", "omlx/Qwen3.8-27B-8bit")
	if err != nil || out != "qwen3.8-27b  qwen3.8\n" {
		t.Fatalf("hit = %q, %v", out, err)
	}

	out, _, err = execWTModel(t, h, "identity", "resolve", "omlx/nope")
	if code, ok := exitcode.Code(err); !ok || code != 1 || out != "" {
		t.Fatalf("miss = %q, %v; want exit 1 and no stdout", out, err)
	}
	if strings.Contains(err.Error(), "\n") || !strings.Contains(err.Error(), "omlx/nope") {
		t.Errorf("miss error = %q, want one line naming the row", err)
	}

	out, _, err = execWTModel(t, h, "identity", "resolve", "--json", "omlx/Qwen3.8-27B-8bit")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"provider_id": "omlx", "model_name": "Qwen3.8-27B-8bit", "matched": true, "identity_name": "qwen3.8-27b", "identity_family": "qwen3.8"}
	if !jsonEqual(got, want) {
		t.Errorf("hit json = %v, want %v", got, want)
	}
	out, _, err = execWTModel(t, h, "identity", "resolve", "--json", "omlx/nope")
	if code, _ := exitcode.Code(err); code != 1 {
		t.Fatalf("json miss err = %v, want exit 1", err)
	}
	got = nil
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("a miss with --json prints the document too: %q: %v", out, err)
	}
	want = map[string]any{"provider_id": "omlx", "model_name": "nope", "matched": false, "identity_name": "", "identity_family": ""}
	if !jsonEqual(got, want) {
		t.Errorf("miss json = %v, want %v", got, want)
	}
}

// TestIdentityResolveNeedsAProviderAndAModel pins the usage errors: no slash,
// or an empty side, is refused naming the form, and so is a missing argument.
func TestIdentityResolveNeedsAProviderAndAModel(t *testing.T) {
	h := identityCatalogHost(t, "")
	for _, arg := range []string{"nopair", "/model", "provider/"} {
		_, _, err := execWTModel(t, h, "identity", "resolve", arg)
		if err == nil || !strings.Contains(err.Error(), "<provider_id>/<model_name>") {
			t.Errorf("resolve %q = %v, want a usage error naming the form", arg, err)
		}
	}
	if _, _, err := execWTModel(t, h, "identity", "resolve"); err == nil {
		t.Error("resolve with no argument succeeded")
	}
}

// TestIdentityAddWritesTheOverlay pins the add flow against a real overlay
// path: it prints the path and what happened, --dry-run says the same and
// writes nothing, an add that changes nothing says so, a missing --evidence
// is refused, and a pair another identity owns is exit 1.
func TestIdentityAddWritesTheOverlay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "home", "identity.toml")
	h := identityCatalogHost(t, path)
	args := []string{"identity", "add", "ollama/qwen3.8:27b", "--name", "qwen3.8-27b", "--evidence", "same weights as the omlx row"}

	out, _, err := execWTModel(t, h, append(args, "--dry-run")...)
	if err != nil || !strings.Contains(out, path) || !strings.Contains(out, "would") {
		t.Fatalf("dry run = %q, %v", out, err)
	}
	if _, err := os.Stat(filepath.Dir(path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a dry run touched the home: %v", err)
	}

	out, _, err = execWTModel(t, h, args...)
	if err != nil || !strings.Contains(out, path) || strings.Count(out, "\n") != 1 {
		t.Fatalf("add = %q, %v; want one line naming the overlay", out, err)
	}
	if !strings.Contains(out, "added") || !strings.Contains(out, "ollama/qwen3.8:27b") {
		t.Errorf("add line = %q", out)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "qwen3.8:27b") || !strings.Contains(string(data), "2026-11-29") {
		t.Fatalf("overlay = %q, %v", data, err)
	}

	out, _, err = execWTModel(t, h, args...)
	if err != nil || out != "already qwen3.8-27b\n" {
		t.Errorf("repeat = %q, %v; want %q", out, err, "already qwen3.8-27b\n")
	}

	// A new identity says it was created.
	out, _, err = execWTModel(t, h, "identity", "add", "ollama/clef:7b", "--name", "clef", "--family", "clef", "--evidence", "model card")
	if err != nil || !strings.Contains(out, "created identity clef") {
		t.Errorf("new identity = %q, %v", out, err)
	}

	_, _, err = execWTModel(t, h, "identity", "add", "ollama/gemma4:9b", "--name", "glm-5")
	if err == nil || !strings.Contains(err.Error(), "evidence") {
		t.Errorf("add without --evidence = %v, want a required-flag error", err)
	}

	_, _, err = execWTModel(t, h, "identity", "add", "omlx/Qwen3.8-27B-8bit", "--name", "glm-5", "--evidence", "wrong")
	if code, ok := exitcode.Code(err); !ok || code != 1 || !strings.Contains(err.Error(), "already belongs") {
		t.Errorf("owned pair = %v, want exit 1 naming the owner", err)
	}
}

// TestIdentityAddRefusesWithoutAHome pins that a host with no config home
// still lists but cannot add: the refusal is AddRow's own, exit 1.
func TestIdentityAddRefusesWithoutAHome(t *testing.T) {
	h := identityCatalogHost(t, "")
	_, _, err := execWTModel(t, h, "identity", "add", "ollama/x", "--name", "x", "--evidence", "card")
	if code, ok := exitcode.Code(err); !ok || code != 1 || !strings.Contains(err.Error(), "no config home") {
		t.Errorf("add without a home = %v, want exit 1 naming the missing home", err)
	}
}

// TestIdentityAddNeedsAProviderAndAModel pins the same argument form as
// resolve for add.
func TestIdentityAddNeedsAProviderAndAModel(t *testing.T) {
	h := identityCatalogHost(t, filepath.Join(t.TempDir(), "identity.toml"))
	_, _, err := execWTModel(t, h, "identity", "add", "nopair", "--name", "x", "--evidence", "card")
	if err == nil || !strings.Contains(err.Error(), "<provider_id>/<model_name>") {
		t.Errorf("add nopair = %v, want a usage error naming the form", err)
	}
}

// identitySuggestRegistry has a row the catalog lists (omlx/Qwen3.8-27B-8bit),
// one that matches by tokens, one that matches nothing and a native row.
const identitySuggestRegistry = `[[providers]]
id = "ollama"
name = "Ollama"
location = "local"

[providers.auth]
type = "none"
base_url = "http://localhost:11434"

[[providers]]
id = "omlx"
name = "oMLX"
location = "local"

[providers.auth]
type = "none"
base_url = "http://localhost:8000"

[[models]]
id = "omlx/Qwen3.8-27B-8bit"
family = "qwen3.8"
provider_id = "omlx"
model_name = "Qwen3.8-27B-8bit"
tags = []

[[models]]
id = "ollama/qwen3.8:27b"
family = "qwen3.8"
provider_id = "ollama"
model_name = "qwen3.8:27b"
tags = []

[[models]]
id = "ollama/gemma4:9b"
family = "gemma4"
provider_id = "ollama"
model_name = "gemma4:9b"
tags = []

[[models]]
id = "ollama/native"
family = "x"
provider_id = "ollama"
model_name = "native"
tags = []
`

// TestIdentitySuggestListsUnmatchedRowsWithAProposal pins what suggest
// reports and that it applies nothing: a row that resolves or is a native row
// is left out, a token match names its identity, any other row says no
// proposal, and the overlay is absent afterwards.
func TestIdentitySuggestListsUnmatchedRowsWithAProposal(t *testing.T) {
	modelHome(t, identitySuggestRegistry)
	overlay := filepath.Join(t.TempDir(), "identity.toml")
	h := identityCatalogHost(t, overlay)
	out, errOut, err := execWTModel(t, h, "identity", "suggest")
	if err != nil || errOut != "" {
		t.Fatalf("err %v stderr %q", err, errOut)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("suggest =\n%s\nwant two rows", out)
	}
	for _, want := range []string{"ollama/gemma4:9b  no proposal", "ollama/qwen3.8:27b  -> qwen3.8-27b"} {
		found := false
		for _, l := range lines {
			found = found || l == want
		}
		if !found {
			t.Errorf("suggest lacks %q:\n%s", want, out)
		}
	}
	for _, never := range []string{"native", "Qwen3.8-27B-8bit"} {
		if strings.Contains(out, never) {
			t.Errorf("suggest names %q:\n%s", never, out)
		}
	}
	for _, p := range []string{overlay, overlay + ".lock"} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("suggest left %s: %v", p, err)
		}
	}

	out, _, err = execWTModel(t, h, "identity", "suggest", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc identitySuggestJSON
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Schema != 1 || len(doc.Suggestions) != 2 {
		t.Fatalf("document = %+v", doc)
	}
	got := map[string]string{}
	for _, s := range doc.Suggestions {
		got[s.ProviderID+"/"+s.ModelName] = s.IdentityName
	}
	if got["ollama/qwen3.8:27b"] != "qwen3.8-27b" || got["ollama/gemma4:9b"] != "" {
		t.Errorf("suggestions = %v", got)
	}
}

// brokenOverlayHost is identityCatalogHost's shipped catalog under the real
// loader with an overlay holding one valid and one broken entry, so the
// catalog loads with exactly one note; the overlay's valid row is
// ollama/mine:7b.
func brokenOverlayHost(t *testing.T) (*host, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "identity.toml")
	body := "schema = 1\n\n[[identity]]\nidentity_name = \"mine\"\nidentity_family = \"mine\"\nchecked_on = \"2026-11-29\"\nevidence = \"card 2026-11-29\"\n\n" +
		"[[identity.rows]]\nprovider_id = \"ollama\"\nmodel_name = \"mine:7b\"\n\n" +
		"[[identity]]\nidentity_name = \"Bad Name\"\nidentity_family = \"x\"\nchecked_on = \"2026-11-29\"\nevidence = \"card 2026-11-29\"\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	h := testHost()
	h.identityLoad = func() identity.Loaded { return identity.Load(path) }
	return h, path
}

// TestIdentityResolveAndAddPrintCatalogNotesOnStderr pins ruling R8 for the
// two row commands: a note the catalog loaded with (here a broken overlay
// entry) is a stderr line on resolve, in text and --json (stdout stays the
// document alone), and on add, even when the add itself is then refused.
func TestIdentityResolveAndAddPrintCatalogNotesOnStderr(t *testing.T) {
	h, _ := brokenOverlayHost(t)
	wantNote := `entry "Bad Name"`

	out, errOut, err := execWTModel(t, h, "identity", "resolve", "ollama/mine:7b")
	if err != nil || out != "mine  mine\n" || strings.Count(errOut, "\n") != 1 || !strings.Contains(errOut, wantNote) {
		t.Errorf("resolve: out %q, stderr %q, err %v; want the hit and one note", out, errOut, err)
	}
	out, errOut, err = execWTModel(t, h, "identity", "resolve", "--json", "ollama/mine:7b")
	var doc map[string]any
	if err != nil || json.Unmarshal([]byte(out), &doc) != nil || !strings.Contains(errOut, wantNote) {
		t.Errorf("resolve --json: out %q, stderr %q, err %v; want the document on stdout and the note on stderr", out, errOut, err)
	}

	// The overlay has a dropped entry, so add refuses (R7) — and still says why
	// the catalog looks as it does.
	_, errOut, err = execWTModel(t, h, "identity", "add", "ollama/other:1b", "--name", "mine", "--evidence", "card")
	if err == nil || !strings.Contains(errOut, wantNote) {
		t.Errorf("add: stderr %q, err %v; want the refusal and the note", errOut, err)
	}

	// A successful add prints the notes too, on stderr, and one line on stdout.
	ok := identityCatalogHost(t, filepath.Join(t.TempDir(), "identity.toml"))
	load := ok.identityLoad
	ok.identityLoad = func() identity.Loaded {
		l := load()
		l.Notes = []string{"identity: a note"}
		return l
	}
	out, errOut, err = execWTModel(t, ok, "identity", "add", "ollama/new:1b", "--name", "brand-new", "--evidence", "card")
	if err != nil || strings.Count(out, "\n") != 1 || errOut != "wt-model: note: identity: a note\n" {
		t.Errorf("add: out %q, stderr %q, err %v; want one stdout line and the note on stderr", out, errOut, err)
	}
}

// TestIdentityStderrLinesCarryTheBinaryPrefix pins style guide N1 and M4 for
// every command that prints the catalog's notes (#770): with a broken overlay,
// every stderr line of `identity list|resolve|add|suggest` and of
// `model list` starts with "wt-model: note: " (the "identity:" package label
// follows), so a script that filters wt-model diagnostics on the prefix does
// not drop a dropped-entry note.
func TestIdentityStderrLinesCarryTheBinaryPrefix(t *testing.T) {
	h, _ := brokenOverlayHost(t)
	// A registry with a malformed fetch, so `model list` also prints
	// noteMalformed's lines beside the overlay note.
	modelHome(t, malformedRegistry(true))
	cases := [][]string{
		{"identity", "list"},
		{"identity", "list", "--json"},
		{"identity", "resolve", "ollama/mine:7b"},
		{"identity", "resolve", "--json", "ollama/mine:7b"},
		{"identity", "add", "ollama/other:1b", "--name", "mine", "--evidence", "card"},
		{"identity", "suggest"},
		{"identity", "suggest", "--json"},
		{"model", "list"},
		{"model", "list", "--json"},
	}
	// The text commands print the note on stderr; --json carries it in the
	// document (list, suggest) or on stderr (resolve, model list).
	sawNote := 0
	for _, args := range cases {
		_, errOut, _ := execWTModel(t, h, args...)
		if strings.Contains(errOut, "identity: ") && !strings.Contains(errOut, "wt-model: note: identity: ") {
			t.Errorf("%v: an identity note on stderr lacks the prefix: %q", args, errOut)
		}
		for _, line := range strings.Split(strings.TrimRight(errOut, "\n"), "\n") {
			if line == "" {
				continue
			}
			if !strings.HasPrefix(line, "wt-model: note: ") {
				t.Errorf("%v: stderr line %q does not start with \"wt-model: note: \"", args, line)
			}
			sawNote++
		}
	}
	if sawNote == 0 {
		t.Fatal("no command printed the overlay note: the test checks nothing")
	}
}

// TestIdentityGroupPrintsHelp pins that bare `identity` is a help page, not an
// error, like `alias`.
func TestIdentityGroupPrintsHelp(t *testing.T) {
	out, _, err := execWTModel(t, testHost(), "identity")
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"list", "resolve", "add", "suggest"} {
		if !strings.Contains(out, sub) {
			t.Errorf("help lacks %s:\n%s", sub, out)
		}
	}
}
