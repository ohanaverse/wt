package scores

import (
	"fmt"
	"strings"
	"testing"
)

// TestParseRefusesDeeplyNestedValues pins that a hostile nesting depth is a
// syntax problem, never a stack overflow: BurntSushi/toml has no depth limit
// and a Go stack overflow cannot be recovered, so it would end the process
// that reads the file. 300000 brackets crash the test binary without the scan.
func TestParseRefusesDeeplyNestedValues(t *testing.T) {
	const n = 300000
	cases := map[string]string{
		"arrays":        "x = " + strings.Repeat("[", n) + strings.Repeat("]", n) + "\n",
		"unclosed":      "x = " + strings.Repeat("[", n) + "\n",
		"inline tables": "x = " + strings.Repeat("{a=", n) + "1" + strings.Repeat("}", n) + "\n",
		"table header":  strings.Repeat("[", n) + "a" + strings.Repeat("]", n) + "\n",
		"dotted header": "[" + strings.Repeat("a.", 2000) + "a]\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			r := Parse([]byte(hdr+body), nil)
			if r.Usable || r.Info.Problem != problemSyntax || r.Index.Len() != 0 {
				t.Errorf("Usable = %v, Problem = %q", r.Usable, r.Info.Problem)
			}
		})
	}
}

// TestNestingScanLimits pins the scan's boundary and what it skips: strings
// of every kind and comments never count, headers and arrays that balance do
// not accumulate.
func TestNestingScanLimits(t *testing.T) {
	nest := func(n int) string { return "x = " + strings.Repeat("[", n) + strings.Repeat("]", n) + "\n" }
	cases := []struct {
		name string
		data string
		want bool
	}{
		{"depth at the limit", nest(maxNesting), false},
		{"depth over the limit", nest(maxNesting + 1), true},
		{"brackets in a basic string", `x = "` + strings.Repeat("[", 500) + "\"\n", false},
		{"escaped quote in a basic string", `x = "a\"` + strings.Repeat("[", 500) + "\"\n", false},
		{"brackets in a literal string", `x = '` + strings.Repeat("{", 500) + "'\n", false},
		{"brackets in a multi-line basic string", "x = \"\"\"\n" + strings.Repeat("[", 500) + "\n\"\"\"\n", false},
		{"brackets in a multi-line literal string", "x = '''\n" + strings.Repeat("[", 500) + "\n'''\n", false},
		{"quote before the closing of a multi-line string", "x = \"\"\"a\"\"\"\"\ny = " + nest(1), false},
		{"brackets after a multi-line string", "x = \"\"\"a\"\"\"\ny = " + nest(maxNesting+1), true},
		{"brackets in a comment", "# " + strings.Repeat("[", 500) + "\nx = 1\n", false},
		{"brackets after a comment line", "# c\n" + nest(maxNesting+1), true},
		{"brackets in a quoted key", `["a` + strings.Repeat("]", 500) + "\"]\nx = 1\n", false},
		{"many balanced headers", strings.Repeat("[[m]]\n[m.a]\nx = [1, [2], {a = 3}]\n", 1000), false},
		{"dots in a string", `x = "` + strings.Repeat(".", 5000) + "\"\n", false},
		{"floats on separate lines", strings.Repeat("x = 1.5\n", 5000), false},
		{"dotted key over the limit", "[" + strings.Repeat("a.", maxKeyDots+1) + "a]\n", true},
		{"dotted key at the limit", "[" + strings.Repeat("a.", maxKeyDots) + "a]\n", false},
		{"dotted value key over the limit", strings.Repeat("a.", maxKeyDots+1) + "a = 1\n", true},
		{"many keys at the limit on one line", "x = {" + strings.Repeat(strings.Repeat("a.", maxKeyDots)+"a = 1, ", 500) + "b = 1}\n", false},
		{"600 floats on one line", "x = [" + strings.Repeat("1.5, ", 600) + "]\n", false},
		{"600 floats in a details array", hdr + "[models.details]\nrows = [" + strings.Repeat("0.25,\n", 600) + "]\n", false},
		{"table headers at the limit", strings.Repeat("[[models]]\n", maxTableHeaders), false},
		{"table headers over the limit", strings.Repeat("[[models]]\n", maxTableHeaders+1), true},
		{"indented table headers over the limit", strings.Repeat("  \t[[models]]\n", maxTableHeaders+1), true},
		{"double brackets mid-line are not headers", strings.Repeat("x = [[1], [2]]\n", maxTableHeaders+1), false},
		{"dots in a version value", "v = 1.2.3\nw = 2026-11-29T12:00:00.123Z\n", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := nestingTooDeep([]byte(c.data)); got != c.want {
				t.Errorf("nestingTooDeep = %v, want %v", got, c.want)
			}
		})
	}
}

// TestParseAcceptsALegitimateFileWithBrackets pins that the nesting scan never
// refuses a file a scorer would write: array headers, sub-tables, inline
// arrays and multi-line strings with brackets in them.
func TestParseAcceptsALegitimateFileWithBrackets(t *testing.T) {
	data := models(`# [[not a header]] {
[[models]]
identity_name = "a"
display = "S1"
sort = 1.5

[models.attributes]
open_weights = true

[models.assessment]
summary = "score [1] {2}"

[models.details]
rows = ["ollama/q:27b", "omlx/Q[8]", ["nested", ["deeper"]]]
note = """
[[x]] {{ ]]
"""
lit = '''
[[y]]
'''
inline = { a = [1, 2], b = { c = "]" } }
`)
	r := Parse(data, nil)
	if !r.Usable || r.Index.Len() != 1 || len(r.Notes) != 0 {
		t.Errorf("Usable = %v, Len = %d, Problem = %q, Notes = %q", r.Usable, r.Index.Len(), r.Info.Problem, r.Notes)
	}
	if e, _ := r.Index.Lookup("a"); e.Summary != "score [1] {2}" {
		t.Errorf("Summary = %q", e.Summary)
	}
}

// TestParseGiantSourceNameMakesAShortNote pins that a note never carries a
// whole hostile string: a source name can be as long as the file, and %q can
// expand a control character four-fold.
func TestParseGiantSourceNameMakesAShortNote(t *testing.T) {
	for name, key := range map[string]string{
		"printable": strings.Repeat("x", 1<<20),
		"control":   strings.Repeat(`\u001b`, 200000),
	} {
		t.Run(name, func(t *testing.T) {
			r := Parse(models(entry("a"), "[sources.\""+key+"\"]\nstatus = \"stale\"\n"), nil)
			if len(r.Notes) != 1 {
				t.Fatalf("Notes = %d", len(r.Notes))
			}
			if len(r.Notes[0]) > 300 {
				t.Errorf("note is %d bytes", len(r.Notes[0]))
			}
			if len(r.Info.StaleSources) != 0 {
				t.Errorf("StaleSources = %d", len(r.Info.StaleSources))
			}
		})
	}
}

// TestParseCapsIdentityNameAndFamily pins the 80-rune cap on the two identity
// keys, counted in runes, and that the note names the position and the
// reason, never the value.
func TestParseCapsIdentityNameAndFamily(t *testing.T) {
	cjk := func(n int) string { return strings.Repeat("得", n) }
	type tc struct {
		name, ident, family string
		kept                bool
		reason              string
	}
	cases := []tc{
		{"name 80", strings.Repeat("n", 80), "", true, ""},
		{"name 81", strings.Repeat("n", 81), "", false, "identity_name must be at most 80 printable characters"},
		{"name 80 CJK", cjk(80), "", true, ""},
		{"name 81 CJK", cjk(81), "", false, "identity_name must be at most 80 printable characters"},
		{"family 80", "a", strings.Repeat("f", 80), true, ""},
		{"family 81", "a", strings.Repeat("f", 81), false, "identity_family must be at most 80 printable characters"},
		{"family 80 CJK", "a", cjk(80), true, ""},
		{"family 81 CJK", "a", cjk(81), false, "identity_family must be at most 80 printable characters"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := Parse(models(entry("keep"), "[[models]]\nidentity_name = \""+c.ident+"\"\nidentity_family = \""+c.family+"\"\ndisplay = \"S1\"\nsort = 1\n"), nil)
			_, ok := r.Index.Lookup(c.ident)
			if ok != c.kept {
				t.Fatalf("kept = %v, want %v; notes = %q", ok, c.kept, r.Notes)
			}
			if c.kept {
				if len(r.Notes) != 0 {
					t.Errorf("Notes = %q", r.Notes)
				}
				return
			}
			if len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "entry #2 dropped: "+c.reason) || len(r.Notes[0]) > 120 {
				t.Errorf("Notes = %q", r.Notes)
			}
		})
	}
}

// TestParseStopsBuildingNotesPastTheCap pins that a file of many bad entries
// does not build a string per entry: the raw list holds at most maxNotes+1
// lines, the rest are only counted, and the Result shows the cap and the
// right count.
func TestParseStopsBuildingNotesPastTheCap(t *testing.T) {
	const bad = 5000
	var b strings.Builder
	for i := 0; i < bad; i++ {
		fmt.Fprintf(&b, "[[models]]\nidentity_name = \"m%d\"\ndisplay = \"\"\n", i)
	}
	data := models(b.String())
	raw := parseFile(data)
	if len(raw.notes) != maxNotes+1 || len(raw.notes)+raw.extra != bad {
		t.Errorf("raw holds %d notes plus %d counted, want %d plus the rest of %d", len(raw.notes), raw.extra, maxNotes+1, bad)
	}
	r := Parse(data, nil)
	if len(r.Notes) != maxNotes+1 || r.Notes[maxNotes] != fmt.Sprintf("scores: %d more notes not shown", bad-maxNotes) {
		t.Errorf("len(Notes) = %d, last = %q", len(r.Notes), r.Notes[len(r.Notes)-1])
	}
	if r.Notes[0] != "scores: entry #1 dropped: display must be 1 to 12 printable characters" {
		t.Errorf("first note = %q", r.Notes[0])
	}
}
