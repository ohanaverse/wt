package scores

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"unicode"
)

const hdr = "schema = 1\nscorer = \"t\"\ngenerated_at = \"2026-11-29T12:00:00Z\"\n"

// models is hdr followed by the given text.
func models(extra ...string) []byte {
	return []byte(hdr + strings.Join(extra, ""))
}

// entry is one [[models]] entry with the given name and extra lines.
func entry(name string, lines ...string) string {
	return "[[models]]\nidentity_name = \"" + name + "\"\ndisplay = \"S1\"\nsort = 1\n" + strings.Join(lines, "\n") + "\n"
}

func noteWith(t *testing.T, r Result, want string) {
	t.Helper()
	for _, n := range r.Notes {
		if strings.Contains(n, want) {
			return
		}
	}
	t.Errorf("no note contains %q; notes = %q", want, r.Notes)
}

// TestParseHeader pins the header: scorer, versions, generated_at (a TOML
// datetime or an RFC 3339 string, normalized to UTC), and the sources that are
// not "ok", sorted and never nil. A bad scorer or generated_at is not fatal:
// the scores stay usable and a note says what was ignored.
func TestParseHeader(t *testing.T) {
	data := []byte(`schema = 1
scorer = "modeltiers"
scorer_version = "0.9.0"
generated_at = 2026-11-29T13:00:00+01:00
catalog_version = "2026-11-29.3"

[sources.arena]
status = "ok"
[sources.epoch]
status = "stale"
[sources.odd]
status = 3
` + entry("a"))
	r := Parse(data, nil)
	want := Info{Scorer: "modeltiers", ScorerVersion: "0.9.0", GeneratedAt: "2026-11-29T12:00:00Z",
		CatalogVersion: "2026-11-29.3", StaleSources: []string{"epoch", "odd"}}
	if !reflect.DeepEqual(r.Info, want) {
		t.Errorf("Info = %+v, want %+v", r.Info, want)
	}
	if !r.Usable || r.Info.Problem != "" {
		t.Errorf("Usable = %v, Problem = %q", r.Usable, r.Info.Problem)
	}

	ok := Parse(models(entry("a")), nil)
	if !reflect.DeepEqual(ok.Info.StaleSources, []string{}) {
		t.Errorf("StaleSources = %#v, want a non-nil empty slice", ok.Info.StaleSources)
	}

	bad := Parse([]byte("schema = 1\nscorer = \"t\"\ngenerated_at = \"yesterday\"\n"+entry("a")), nil)
	if !bad.Usable || bad.Info.GeneratedAt != "" {
		t.Errorf("bad generated_at: Usable = %v, GeneratedAt = %q", bad.Usable, bad.Info.GeneratedAt)
	}
	noteWith(t, bad, "generated_at is not an RFC 3339 time")

	name := Parse([]byte("schema = 1\nscorer = \"Bad Name\"\ngenerated_at = \"2026-11-29T12:00:00Z\"\n"+entry("a")), nil)
	if !name.Usable || name.Info.Scorer != "" {
		t.Errorf("bad scorer: Usable = %v, Scorer = %q", name.Usable, name.Info.Scorer)
	}
	noteWith(t, name, "scorer is not a valid label")

	// An absent key is "missing", never blamed as a bad value.
	absent := Parse([]byte("schema = 1\n"+entry("a")), nil)
	if !absent.Usable {
		t.Errorf("absent header keys: Usable = false")
	}
	noteWith(t, absent, "scorer is missing")
	noteWith(t, absent, "generated_at is missing")
	for _, n := range absent.Notes {
		if strings.Contains(n, "not a valid label") || strings.Contains(n, "not an RFC 3339") {
			t.Errorf("absent key blamed as a bad value: %q", n)
		}
	}
}

// TestParseFatalProblems pins every reason a file gives no scores at all, with
// the exact problem line PR2 prints. The header's Info survives only when the
// header itself was readable (schema 1).
func TestParseFatalProblems(t *testing.T) {
	cases := []struct {
		name    string
		data    string
		problem string
		scorer  string
	}{
		{"empty file", "", "scores file has no integer schema (wt reads schema 1)", ""},
		{"schema 2", "schema = 2\n", "scores file schema 2 is not supported (wt reads schema 1)", ""},
		{"schema as string", "schema = \"1\"\n", "scores file has no integer schema (wt reads schema 1)", ""},
		{"syntax", "[[models]\n", "scores file is not valid TOML", ""},
		{"header only", hdr, "scores file has no usable entries", "t"},
		{"models not an array", hdr + "models = 3\n", "scores file has no usable entries", "t"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := Parse([]byte(c.data), nil)
			if r.Usable {
				t.Errorf("Usable")
			}
			if r.Info.Problem != c.problem {
				t.Errorf("Problem = %q, want %q", r.Info.Problem, c.problem)
			}
			if r.Info.Scorer != c.scorer {
				t.Errorf("Scorer = %q, want %q", r.Info.Scorer, c.scorer)
			}
			if r.Index.Len() != 0 {
				t.Errorf("Len = %d", r.Index.Len())
			}
			if _, ok := r.Index.Lookup("a"); ok {
				t.Errorf("Lookup found an entry")
			}
		})
	}
}

// TestParseKeepsAScoredEntryWithNoSort pins Ruling P2 for the simplest case:
// a scorer that forgets a sort must not unrate the file.
func TestParseKeepsAScoredEntryWithNoSort(t *testing.T) {
	r := Parse(models("[[models]]\nidentity_name = \"a\"\ndisplay = \"S1\"\n"), nil)
	if !r.Usable || r.Info.Problem != "" || r.Info.Scorer != "t" {
		t.Fatalf("Usable = %v, Info = %+v", r.Usable, r.Info)
	}
	e, ok := r.Index.Lookup("a")
	if !ok || e.Display != "S1" || e.HasSort {
		t.Errorf("entry = %+v, ok = %v", e, ok)
	}
	if len(r.Notes) != 1 || r.Notes[0] != "scores: entry #1 has no usable sort; it sorts last" {
		t.Errorf("Notes = %q", r.Notes)
	}
}

// TestParseEntryFields pins every field an entry carries, and that unknown
// keys and tables are ignored at every level.
func TestParseEntryFields(t *testing.T) {
	data := models(`future_key = 1

[[future_table]]
x = 1

[[models]]
identity_name = "qwen3.8-27b"
identity_family = "qwen3.8"
display = "S39"
sort = 39.4
unknown_key = true

[models.attributes]
open_weights = true
tool_call = true
context_ceiling = 262144
unknown_attr = 1

[models.assessment]
rated = true
label = "standard"
summary = "score 39 (3 sources) · high confidence"
confidence = "high"
measured_at = "2026-11-29T12:00:00Z"

[models.details]
models_dev_key = "alibaba/qwen3.8-27b"
rows = ["ollama/qwen3.8:27b-mlx"]

[models.future]
y = 2
`)
	r := Parse(data, nil)
	want := Entry{IdentityName: "qwen3.8-27b", IdentityFamily: "qwen3.8", Display: "S39", Sort: 39.4, HasSort: true,
		Rated: true, Label: "standard", Summary: "score 39 (3 sources) · high confidence", Confidence: "high",
		MeasuredAt: "2026-11-29T12:00:00Z", OpenWeights: true, ToolCall: true, HasToolCall: true, ContextCeiling: 262144}
	got, ok := r.Index.Lookup("qwen3.8-27b")
	if !ok || got != want {
		t.Errorf("entry = %+v (ok %v), want %+v", got, ok, want)
	}
	if !got.Scored() {
		t.Errorf("not Scored")
	}
	if len(r.Notes) != 0 {
		t.Errorf("Notes = %q", r.Notes)
	}
}

// TestParseDashAndUnratedEntries pins "-" (listed, not scored: never rated,
// never sorted) and the Rated defaults for a scored entry.
func TestParseDashAndUnratedEntries(t *testing.T) {
	r := Parse(models(
		"[[models]]\nidentity_name = \"dash\"\ndisplay = \"-\"\n[models.assessment]\nrated = true\n",
		"[[models]]\nidentity_name = \"dashsort\"\ndisplay = \"-\"\nsort = 5\n",
		"[[models]]\nidentity_name = \"norate\"\ndisplay = \"9\"\nsort = 9.3\n[models.assessment]\nrated = false\n",
		"[[models]]\nidentity_name = \"plain\"\ndisplay = \"Q12\"\nsort = 12\n",
	), nil)
	get := func(n string) Entry {
		e, ok := r.Index.Lookup(n)
		if !ok {
			t.Fatalf("%s missing", n)
		}
		return e
	}
	if e := get("dash"); e.Scored() || e.HasSort || e.Rated {
		t.Errorf("dash = %+v", e)
	}
	if e := get("dashsort"); e.HasSort || e.Sort != 0 {
		t.Errorf("dashsort = %+v", e)
	}
	if e := get("norate"); !e.Scored() || !e.HasSort || e.Rated || e.Sort != 9.3 {
		t.Errorf("norate = %+v", e)
	}
	if e := get("plain"); e.Sort != 12 || !e.HasSort || !e.Rated {
		t.Errorf("plain = %+v", e)
	}
	if len(r.Notes) != 0 {
		t.Errorf("Notes = %q", r.Notes)
	}
}

// TestParseKeepsAnEntryWithoutAUsableSort pins Ruling P2: a scorer's bad sort
// (not a number, not finite, absent) never silently unrates a model; the entry
// is kept, shows its display, sorts last and costs one note.
func TestParseKeepsAnEntryWithoutAUsableSort(t *testing.T) {
	for _, sortLine := range []string{"sort = nan", "sort = inf", "sort = -inf", `sort = "39"`, ""} {
		t.Run(sortLine, func(t *testing.T) {
			r := Parse(models("[[models]]\nidentity_name = \"a\"\ndisplay = \"S39\"\n"+sortLine+"\n"), nil)
			e, ok := r.Index.Lookup("a")
			if !ok || e.Display != "S39" || e.HasSort || !e.Scored() {
				t.Fatalf("entry = %+v, ok = %v", e, ok)
			}
			if len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "no usable sort") {
				t.Errorf("Notes = %q", r.Notes)
			}
			if !r.Usable {
				t.Errorf("not Usable")
			}
		})
	}
}

// TestParseBareTierCodeWithNoSortCostsNoNote pins the reader's half of Ruling
// P2: a scorer that rated a model but has no score writes the tier code alone
// (`S`) and no `sort` key on purpose, so wt keeps the entry, sorts it last and
// says nothing. A display with a number, or a sort key that is present and
// unusable, is still noted: those are a scorer's mistake.
func TestParseBareTierCodeWithNoSortCostsNoNote(t *testing.T) {
	cases := []struct {
		name, body string
		noted      bool
	}{
		{"bare code, no key", "display = \"S\"\n", false},
		{"bare code, sort nan", "display = \"S\"\nsort = nan\n", true},
		{"bare code, sort string", "display = \"S\"\nsort = \"x\"\n", true},
		{"numbered code, no key", "display = \"S39\"\n", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := Parse(models("[[models]]\nidentity_name = \"a\"\n"+c.body), nil)
			e, ok := r.Index.Lookup("a")
			if !ok || e.HasSort || !e.Scored() {
				t.Fatalf("entry = %+v, ok = %v, want kept, scored, no sort", e, ok)
			}
			if got := len(r.Notes) == 1 && strings.Contains(r.Notes[0], "no usable sort"); got != c.noted {
				t.Errorf("Notes = %q, want a no-usable-sort note: %v", r.Notes, c.noted)
			}
		})
	}
}

// TestParseDropsInvalidEntries pins each entry rule: the broken entry is
// dropped with one note naming its position and the reason, and the valid
// entry beside it stays.
func TestParseDropsInvalidEntries(t *testing.T) {
	long := func(n int) string { return strings.Repeat("x", n) }
	cases := []struct {
		name   string
		broken string
		reason string
	}{
		{"empty name", "identity_name = \"\"\ndisplay = \"S1\"\nsort = 1", "identity_name is missing or not printable text"},
		{"non-string name", "identity_name = 3\ndisplay = \"S1\"\nsort = 1", "identity_name is missing or not printable text"},
		{"empty display", "identity_name = \"b\"\ndisplay = \"\"", "display must be 1 to 12 printable characters"},
		{"13-rune display", "identity_name = \"b\"\ndisplay = \"ABCDEFGHIJKLM\"", "display must be 1 to 12 printable characters"},
		{"escape in display", "identity_name = \"b\"\ndisplay = \"S\\u001b[31m9\"", "display must be 1 to 12 printable characters"},
		{"blank display", "identity_name = \"b\"\ndisplay = \"   \"", "display must be 1 to 12 printable characters"},
		{"leading space in display", "identity_name = \"b\"\ndisplay = \" -\"", "display must be 1 to 12 printable characters"},
		{"trailing space in display", "identity_name = \"b\"\ndisplay = \"S39 \"", "display must be 1 to 12 printable characters"},
		{"tab in display", "identity_name = \"b\"\ndisplay = \"S\\t9\"", "display must be 1 to 12 printable characters"},
		{"25-rune label", "identity_name = \"b\"\ndisplay = \"S1\"\nsort = 1\n[models.assessment]\nlabel = \"" + long(25) + "\"", "label must be at most 24 printable characters"},
		{"121-rune summary", "identity_name = \"b\"\ndisplay = \"S1\"\nsort = 1\n[models.assessment]\nsummary = \"" + long(121) + "\"", "summary must be at most 120 printable characters"},
		{"newline in summary", "identity_name = \"b\"\ndisplay = \"S1\"\nsort = 1\n[models.assessment]\nsummary = \"a\\nb\"", "summary must be at most 120 printable characters"},
		{"bell in family", "identity_name = \"b\"\nidentity_family = \"f\\u0007\"\ndisplay = \"S1\"\nsort = 1", "identity_family is not printable text"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := Parse(models(entry("a"), "[[models]]\n"+c.broken+"\n"), nil)
			if _, ok := r.Index.Lookup("a"); !ok {
				t.Errorf("entry #1 missing")
			}
			if _, ok := r.Index.Lookup("b"); ok {
				t.Errorf("entry #2 kept")
			}
			if r.Index.Len() != 1 {
				t.Errorf("Len = %d", r.Index.Len())
			}
			if len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "entry #2") || !strings.Contains(r.Notes[0], c.reason) {
				t.Errorf("Notes = %q, want one naming entry #2 and %q", r.Notes, c.reason)
			}
		})
	}

	kept := []struct{ name, display, label, summary string }{
		{"12 runes", "ABCDEFGHIJKL", "", ""},
		{"12 CJK runes", strings.Repeat("得", 12), "", ""},
		{"24-rune label", "S1", strings.Repeat("l", 24), ""},
		{"120-rune summary", "S1", "", strings.Repeat("s", 120)},
		{"24 CJK runes", "S1", strings.Repeat("标", 24), ""},
	}
	for _, c := range kept {
		t.Run("keeps "+c.name, func(t *testing.T) {
			r := Parse(models("[[models]]\nidentity_name = \"a\"\ndisplay = \""+c.display+"\"\nsort = 1\n[models.assessment]\nlabel = \""+c.label+"\"\nsummary = \""+c.summary+"\"\n"), nil)
			e, ok := r.Index.Lookup("a")
			if !ok || e.Display != c.display || e.Label != c.label || e.Summary != c.summary || len(r.Notes) != 0 {
				t.Errorf("entry = %+v, ok = %v, notes = %q", e, ok, r.Notes)
			}
		})
	}
}

// TestParseDropsANonTableEntry pins that a models element that is not a table
// is dropped with a note and the position still counts.
func TestParseDropsANonTableEntry(t *testing.T) {
	r := Parse(models("models = [3, { identity_name = \"a\", display = \"S1\", sort = 1 }]\n"), nil)
	if _, ok := r.Index.Lookup("a"); !ok || r.Index.Len() != 1 {
		t.Errorf("Len = %d", r.Index.Len())
	}
	if len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "entry #1 dropped") {
		t.Errorf("Notes = %q", r.Notes)
	}
}

// TestParseWrongTypedOptionalKeysReadAsAbsent pins tiers' rule: one odd
// optional key must not unrate a model, and costs no note.
func TestParseWrongTypedOptionalKeysReadAsAbsent(t *testing.T) {
	ceilings := []string{"-5", "1.5", `"x"`, "3000000000"}
	for _, c := range ceilings {
		t.Run("context_ceiling="+c, func(t *testing.T) {
			r := Parse(models(entry("a",
				"[models.attributes]", `open_weights = "yes"`, "tool_call = 1", "context_ceiling = "+c,
				"[models.assessment]", `confidence = "certain"`, `measured_at = "soon"`, `rated = "no"`, "label = 7")), nil)
			e, ok := r.Index.Lookup("a")
			if !ok {
				t.Fatalf("entry dropped; notes = %q", r.Notes)
			}
			if e.OpenWeights || e.HasToolCall || e.ToolCall || e.ContextCeiling != 0 || e.Confidence != "" ||
				e.MeasuredAt != "" || !e.Rated || e.Label != "" {
				t.Errorf("entry = %+v", e)
			}
			if len(r.Notes) != 0 {
				t.Errorf("Notes = %q", r.Notes)
			}
		})
	}
}

// TestParseContextCeilingForms pins the accepted forms: an integer or a whole
// float in 1..MaxInt32.
func TestParseContextCeilingForms(t *testing.T) {
	for in, want := range map[string]int{"131072": 131072, "131072.0": 131072, "2147483647": 2147483647, "1": 1, "0": 0} {
		r := Parse(models(entry("a", "[models.attributes]", "context_ceiling = "+in)), nil)
		if e, _ := r.Index.Lookup("a"); e.ContextCeiling != want {
			t.Errorf("context_ceiling = %s: got %d, want %d", in, e.ContextCeiling, want)
		}
	}
}

// TestParseNotesAndInfoHaveNoControlCharacters pins that nothing a hostile
// file puts in a string reaches a note or an Info field as a control
// character: the notes are printed to a terminal.
func TestParseNotesAndInfoHaveNoControlCharacters(t *testing.T) {
	data := []byte("schema = 1\n" +
		"scorer = \"a\\u001b[31m\\nb\"\n" +
		"scorer_version = \"1\\u001b[0m\\n\"\n" +
		"catalog_version = \"c\\u0007\"\n" +
		"generated_at = \"2026-11-29T12:00:00Z\"\n" +
		"[sources.\"x\\u001b[1m\\ny\"]\nstatus = \"stale\"\n" +
		"[[models]]\nidentity_name = \"n\\u001b[31m\\nm\"\ndisplay = \"S1\"\nsort = 1\n" +
		"[[models]]\nidentity_name = \"ok\"\ndisplay = \"S\\u001b9\"\n" +
		"[[models]]\nidentity_name = \"ok2\"\ndisplay = \"S1\"\nsort = 1\n[models.assessment]\nlabel = \"l\\nl\"\n")
	r := Parse(data, nil)
	if len(r.Notes) == 0 {
		t.Fatalf("no notes")
	}
	strs := append([]string{}, r.Notes...)
	strs = append(strs, r.Info.Scorer, r.Info.ScorerVersion, r.Info.CatalogVersion, r.Info.GeneratedAt, r.Info.Problem)
	strs = append(strs, r.Info.StaleSources...)
	for _, n := range r.Notes {
		if !strings.HasPrefix(n, "scores: ") {
			t.Errorf("note %q has no prefix", n)
		}
	}
	for _, s := range strs {
		for _, c := range s {
			if unicode.IsControl(c) {
				t.Errorf("control character %U in %q", c, s)
			}
		}
	}
}

// TestParseCapsTheNotes pins the bound on what a hostile file can print: 20
// notes and one line counting the rest.
func TestParseCapsTheNotes(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&b, "[[models]]\nidentity_name = \"m%d\"\ndisplay = \"\"\n", i)
	}
	r := Parse(models(b.String()), nil)
	if len(r.Notes) != 21 || r.Notes[20] != "scores: 80 more notes not shown" {
		t.Errorf("len(Notes) = %d, last = %q", len(r.Notes), r.Notes[len(r.Notes)-1])
	}
	if r.Usable || r.Info.Problem != problemEmpty {
		t.Errorf("Usable = %v, Problem = %q", r.Usable, r.Info.Problem)
	}
}

// TestParseFirstDuplicateWins pins that two entries naming one identity keep
// the first, with no catalog (resolve_test.go pins the warning).
func TestParseFirstDuplicateWins(t *testing.T) {
	r := Parse(models("[[models]]\nidentity_name = \"a\"\ndisplay = \"S1\"\nsort = 1\n[[models]]\nidentity_name = \"a\"\ndisplay = \"Q2\"\nsort = 2\n"), nil)
	if e, _ := r.Index.Lookup("a"); e.Display != "S1" || r.Index.Len() != 1 {
		t.Errorf("entry = %+v, Len = %d", e, r.Index.Len())
	}
}
