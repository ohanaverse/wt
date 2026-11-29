package identity

import (
	"strings"
	"testing"
)

// validEntry is one well-formed [[identity]] block; the tests below break it
// one way at a time.
const validEntry = `
[[identity]]
identity_name = "qwen3.8-27b"
identity_family = "qwen3.8"
models_dev_key = "alibaba/qwen3.8-27b"
checked_on = "2026-11-29"
evidence = "ollama tag shares the base; read 2026-11-29"

[[identity.rows]]
provider_id = "omlx"
model_name = "Qwen3.8-27B-8bit"
build = "8bit"
`

const header = "schema = 1\nversion = \"2026-11-29\"\n"

// entryNamed builds a minimal valid entry with the given name and extra
// lines, so a collision test can vary only the field it is about. Extra
// key lines must come before any rows block.
func entryNamed(name, extra string) string {
	return `
[[identity]]
identity_name = "` + name + `"
identity_family = "fam"
checked_on = "2026-11-29"
evidence = "read 2026-11-29"
` + extra
}

func rowBlock(provider, model string) string {
	return "\n[[identity.rows]]\nprovider_id = \"" + provider + "\"\nmodel_name = \"" + model + "\"\n"
}

// TestParseAcceptsAValidCatalog checks the happy path end to end: a
// well-formed entry resolves by its row, is found by name with its build
// kept, and produces no problem and a version.
func TestParseAcceptsAValidCatalog(t *testing.T) {
	c, problems, err := ParseShipped([]byte(header + validEntry))
	if err != nil {
		t.Fatalf("ParseShipped: %v", err)
	}
	if len(problems) != 0 {
		t.Fatalf("problems = %v, want none", problems)
	}
	if c.Version != "2026-11-29" {
		t.Errorf("Version = %q", c.Version)
	}
	e, ok := c.Resolve("omlx", "Qwen3.8-27B-8bit")
	if !ok || e.Name != "qwen3.8-27b" || e.Family != "qwen3.8" {
		t.Fatalf("Resolve = %+v, %v", e, ok)
	}
	if e.Source != "shipped" {
		t.Errorf("Source = %q, want shipped", e.Source)
	}
	byName, ok := c.ByName("qwen3.8-27b")
	if !ok || byName.Rows[0].Build != "8bit" {
		t.Fatalf("ByName = %+v, %v", byName, ok)
	}
	if got := len(c.Entries()); got != 1 {
		t.Errorf("Entries = %d, want 1", got)
	}
}

// TestParseOverlaySourceIsOverlay pins the Source tag the two parsers set,
// which Merge and the listing rely on to say where an entry came from.
func TestParseOverlaySourceIsOverlay(t *testing.T) {
	c, problems, err := ParseOverlay([]byte("schema = 1\n" + validEntry))
	if err != nil || len(problems) != 0 {
		t.Fatalf("err = %v, problems = %v", err, problems)
	}
	if e, _ := c.ByName("qwen3.8-27b"); e.Source != "overlay" {
		t.Errorf("Source = %q, want overlay", e.Source)
	}
}

// TestParseDropsEachInvalidEntryWithOneProblem checks that every validation
// rule drops just the broken entry, with exactly one problem naming it, so a
// bad entry never takes the catalog down or reports twice.
func TestParseDropsEachInvalidEntryWithOneProblem(t *testing.T) {
	cases := []struct {
		name  string
		entry string
		want  string // identity_name of the broken entry
	}{
		{"uppercase name", strings.Replace(validEntry, `"qwen3.8-27b"`, `"Qwen3.8-27B"`, 1), "Qwen3.8-27B"},
		{"empty family", strings.Replace(validEntry, `identity_family = "qwen3.8"`, `identity_family = ""`, 1), "qwen3.8-27b"},
		{"empty evidence", strings.Replace(validEntry, `"ollama tag shares the base; read 2026-11-29"`, `""`, 1), "qwen3.8-27b"},
		{"evidence without a date", strings.Replace(validEntry, `read 2026-11-29`, `read today`, 1), "qwen3.8-27b"},
		{"checked_on wrong form", strings.Replace(validEntry, `checked_on = "2026-11-29"`, `checked_on = "29/11/2026"`, 1), "qwen3.8-27b"},
		{"checked_on not a calendar date", strings.Replace(validEntry, `checked_on = "2026-11-29"`, `checked_on = "2026-13-45"`, 1), "qwen3.8-27b"},
		{"build with a control character", strings.Replace(validEntry, `"8bit"`, `"8\u0007bit"`, 1), "qwen3.8-27b"},
		{"build too long", strings.Replace(validEntry, `"8bit"`, `"`+strings.Repeat("x", 41)+`"`, 1), "qwen3.8-27b"},
		{"empty provider_id", strings.Replace(validEntry, `provider_id = "omlx"`, `provider_id = ""`, 1), "qwen3.8-27b"},
		{"empty model_name", strings.Replace(validEntry, `model_name = "Qwen3.8-27B-8bit"`, `model_name = ""`, 1), "qwen3.8-27b"},
		{"provider_id with a control character", strings.Replace(validEntry, `provider_id = "omlx"`, `provider_id = "om\u0007lx"`, 1), "qwen3.8-27b"},
		{"model_name with a control character", strings.Replace(validEntry, `model_name = "Qwen3.8-27B-8bit"`, `model_name = "Qwen3.8\n27B"`, 1), "qwen3.8-27b"},
		{"vendor with a control character", strings.Replace(validEntry, `models_dev_key =`, "vendor = \"ali\\u001bbaba\"\nmodels_dev_key =", 1), "qwen3.8-27b"},
		{"models_dev_key with a control character", strings.Replace(validEntry, `"alibaba/qwen3.8-27b"`, `"alibaba/qwen3.8\t27b"`, 1), "qwen3.8-27b"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, problems, err := ParseShipped([]byte(header + tc.entry))
			if err != nil {
				t.Fatalf("ParseShipped: %v", err)
			}
			if len(problems) != 1 {
				t.Fatalf("problems = %v, want exactly one", problems)
			}
			if problems[0].Entry != tc.want {
				t.Errorf("problem entry = %q, want %q", problems[0].Entry, tc.want)
			}
			if _, ok := c.ByName(tc.want); ok {
				t.Errorf("invalid entry %q was kept", tc.want)
			}
			if got := len(c.Entries()); got != 0 {
				t.Errorf("Entries = %d, want 0", got)
			}
		})
	}
}

// TestParseKeepsTheFirstOfAClaimedName checks that when a later entry claims
// a name, key, row pair or superseded name an earlier kept entry already
// holds (or the other way round), the later one is dropped with one problem
// and the first stays resolvable, so file order decides.
func TestParseKeepsTheFirstOfAClaimedName(t *testing.T) {
	cases := []struct {
		name   string
		second string
	}{
		{"duplicate identity_name", entryNamed("alpha", rowBlock("p2", "m2"))},
		{"duplicate models_dev_key", entryNamed("beta", "models_dev_key = \"v/alpha\"\n")},
		{"duplicate row pair", entryNamed("beta", rowBlock("p1", "m1"))},
		{"supersedes another entry's name", entryNamed("beta", "supersedes = [\"alpha\"]\n")},
		{"name another entry supersedes", entryNamed("old-alpha", "")},
		{"supersedes a name another entry supersedes", entryNamed("beta", "supersedes = [\"old-alpha\"]\n")},
	}
	first := entryNamed("alpha", "models_dev_key = \"v/alpha\"\nsupersedes = [\"old-alpha\"]\n"+rowBlock("p1", "m1"))
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, problems, err := ParseShipped([]byte(header + first + tc.second))
			if err != nil {
				t.Fatalf("ParseShipped: %v", err)
			}
			if len(problems) != 1 {
				t.Fatalf("problems = %v, want exactly one", problems)
			}
			if got := len(c.Entries()); got != 1 {
				t.Fatalf("Entries = %d, want 1", got)
			}
			if e, ok := c.ByName("alpha"); !ok || e.Name != "alpha" {
				t.Errorf("first entry lost: %+v, %v", e, ok)
			}
			if e, ok := c.Resolve("p1", "m1"); !ok || e.Name != "alpha" {
				t.Errorf("first entry's row lost: %+v, %v", e, ok)
			}
		})
	}
}

// TestParseRefusesTheFile checks the whole-file refusals: unparseable TOML,
// a missing or unsupported schema, and (shipped only) an empty version.
func TestParseRefusesTheFile(t *testing.T) {
	bad := map[string]string{
		"invalid toml":   "schema = [",
		"schema two":     "schema = 2\nversion = \"v\"\n",
		"schema missing": "version = \"v\"\n",
	}
	for name, data := range bad {
		t.Run(name, func(t *testing.T) {
			if _, _, err := ParseShipped([]byte(data)); err == nil {
				t.Error("ParseShipped: want an error")
			}
			if _, _, err := ParseOverlay([]byte(data)); err == nil {
				t.Error("ParseOverlay: want an error")
			}
		})
	}
	if _, _, err := ParseShipped([]byte("schema = 1\n")); err == nil {
		t.Error("ParseShipped with no version: want an error")
	}
	if _, _, err := ParseOverlay([]byte("schema = 1\n")); err != nil {
		t.Errorf("ParseOverlay with no version: %v", err)
	}
}

// TestResolveIsExact checks that a row match folds no case and trims no
// space: a near miss must read as unmatched, never as the entry.
func TestResolveIsExact(t *testing.T) {
	c, _, err := ParseShipped([]byte(header + validEntry))
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{
		{"OMLX", "Qwen3.8-27B-8bit"},
		{"omlx", "Qwen3.8-27B-8bit "},
		{"omlx", "qwen3.8-27b-8bit"},
	} {
		if e, ok := c.Resolve(pair[0], pair[1]); ok {
			t.Errorf("Resolve(%q, %q) = %+v, want no match", pair[0], pair[1], e)
		}
	}
}

// TestParseKeepsTheOtherEntriesWhenOneHasATypeError pins that a TOML type
// error (here an unquoted date, which TOML reads as a date, not a string)
// costs only the entry it is in: the other entry still loads, and the one
// problem names the bad entry and says how to write checked_on.
func TestParseKeepsTheOtherEntriesWhenOneHasATypeError(t *testing.T) {
	bad := strings.Replace(entryNamed("bad-date", ""), `checked_on = "2026-11-29"`, `checked_on = 2026-11-29`, 1)
	c, problems, err := ParseOverlay([]byte("schema = 1\n" + entryNamed("good", rowBlock("p", "m")) + bad))
	if err != nil {
		t.Fatalf("ParseOverlay: %v", err)
	}
	if len(problems) != 1 {
		t.Fatalf("problems = %v, want exactly one", problems)
	}
	if problems[0].Entry != "bad-date" || !strings.Contains(problems[0].Msg, `quoted "YYYY-MM-DD"`) {
		t.Errorf("problem = %+v, want it to name bad-date and the quoted form", problems[0])
	}
	if e, ok := c.Resolve("p", "m"); !ok || e.Name != "good" {
		t.Errorf("the valid entry was lost: %+v, %v", e, ok)
	}
	if _, ok := c.ByName("bad-date"); ok {
		t.Error("the entry with the type error was kept")
	}

	// A type error in identity_name itself leaves no name to report: the
	// entry is named by its position.
	c, problems, err = ParseOverlay([]byte("schema = 1\n" + entryNamed("good", "") + strings.Replace(entryNamed("x", ""), `identity_name = "x"`, `identity_name = 3`, 1)))
	if err != nil || len(problems) != 1 || problems[0].Entry != "entry #2" {
		t.Fatalf("err = %v, problems = %v, want one problem for entry #2", err, problems)
	}
	if _, ok := c.ByName("good"); !ok {
		t.Error("the valid entry was lost")
	}
}

// TestParseNamesAnUnnamedEntryByItsPosition pins that an entry with no
// identity_name is reported as `entry #N`, never as "", which is what a
// problem of the file itself carries.
func TestParseNamesAnUnnamedEntryByItsPosition(t *testing.T) {
	unnamed := strings.Replace(entryNamed("x", ""), "identity_name = \"x\"\n", "", 1)
	_, problems, err := ParseOverlay([]byte("schema = 1\n" + entryNamed("good", "") + unnamed))
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 1 || problems[0].Entry != "entry #2" {
		t.Fatalf("problems = %v, want one for entry #2", problems)
	}
}

// TestParseNotesUnknownKeysWithoutDroppingTheEntry pins that a key the
// format does not have (a typo, or a key from a newer build) is one problem
// each, at file, entry and row level, and the entry still loads: the user
// is told, and nothing they meant is lost from the catalog.
func TestParseNotesUnknownKeysWithoutDroppingTheEntry(t *testing.T) {
	body := "schema = 1\nbogus = 1\n" + entryNamed("good", "typo = \"x\"\n"+rowBlock("p", "m")+"bild = \"4bit\"\n")
	c, problems, err := ParseOverlay([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	got := map[Problem]bool{}
	for _, p := range problems {
		got[p] = true
	}
	for _, w := range []Problem{
		{Entry: "", Msg: `unknown key "bogus" (ignored)`},
		{Entry: "good", Msg: `unknown key "typo" (ignored)`},
		{Entry: "good", Msg: `unknown key "rows.bild" (ignored)`},
	} {
		if !got[w] {
			t.Errorf("problems lack %+v: %v", w, problems)
		}
	}
	if len(problems) != 3 {
		t.Errorf("problems = %v, want three", problems)
	}
	if e, ok := c.Resolve("p", "m"); !ok || e.Name != "good" {
		t.Errorf("the entry with an unknown key was dropped: %+v, %v", e, ok)
	}
}

// TestParseRefusesModelsDevKeysThatDifferOnlyByCase pins ruling R6:
// modeltiers compares keys in lower case, so two entries whose keys differ
// only by case would be one model to it; the second is dropped and the
// first keeps its stored spelling.
func TestParseRefusesModelsDevKeysThatDifferOnlyByCase(t *testing.T) {
	c, problems, err := ParseShipped([]byte(header +
		entryNamed("alpha", "models_dev_key = \"minimax/MiniMax-M3\"\n") +
		entryNamed("beta", "models_dev_key = \"minimax/minimax-m3\"\n")))
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) != 1 || problems[0].Entry != "beta" {
		t.Fatalf("problems = %v, want one for beta", problems)
	}
	if e, ok := c.ByName("alpha"); !ok || e.ModelsDevKey != "minimax/MiniMax-M3" {
		t.Errorf("alpha = %+v, %v; want its key as written", e, ok)
	}

	// Merge applies the same rule to a new overlay identity.
	overlay, problems, err := ParseOverlay([]byte("schema = 1\n" + entryNamed("gamma", "models_dev_key = \"MINIMAX/minimax-m3\"\n")))
	if err != nil || len(problems) != 0 {
		t.Fatalf("overlay: %v %v", err, problems)
	}
	merged, problems := Merge(c, overlay)
	if len(problems) != 1 || problems[0].Entry != "gamma" {
		t.Errorf("merge problems = %v, want one for gamma", problems)
	}
	if _, ok := merged.ByName("gamma"); ok {
		t.Error("gamma was kept with a key alpha holds in another case")
	}
}

// TestParseOverlayReadsAnEmptyFileAsEmpty pins that a zero-byte or
// whitespace-only overlay (an editor's fresh file, a truncated one) is an
// empty overlay with no problem, while a file with any content still needs
// its schema.
func TestParseOverlayReadsAnEmptyFileAsEmpty(t *testing.T) {
	for _, body := range []string{"", " \n\t\n"} {
		c, problems, err := ParseOverlay([]byte(body))
		if err != nil || len(problems) != 0 || len(c.Entries()) != 0 {
			t.Errorf("ParseOverlay(%q) = %d entries, %v, %v; want empty and no problem", body, len(c.Entries()), problems, err)
		}
	}
	if _, _, err := ParseOverlay([]byte("# just a comment\n")); err == nil {
		t.Error("a file with content but no schema: want an error")
	}
	if _, _, err := ParseShipped([]byte("")); err == nil {
		t.Error("an empty shipped catalog: want an error")
	}
}

// TestByNameFollowsSupersedes checks that a retired name still finds the
// entry that replaced it, so old references keep resolving.
func TestByNameFollowsSupersedes(t *testing.T) {
	c, problems, err := ParseShipped([]byte(header + entryNamed("glm-5.3", "supersedes = [\"zai-glm-5.3\"]\n")))
	if err != nil || len(problems) != 0 {
		t.Fatalf("err = %v, problems = %v", err, problems)
	}
	e, ok := c.ByName("zai-glm-5.3")
	if !ok || e.Name != "glm-5.3" {
		t.Fatalf("ByName(superseded) = %+v, %v", e, ok)
	}
}
