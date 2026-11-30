// Tests for scoreView, the picker's reading of a row's score from the model
// server's wire fields (score_display, score_sort, score_label, score_summary,
// score_rated) and of the catalog's scores status: the TIER cell, the slot
// line's short form, the mode line's ladder and its scores note.
package tui

import (
	"reflect"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/ohanaverse/local-ai-setup/wt/internal/catalog"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
)

// displayRow is a model row whose wire row carries display as its score cell
// ("" is a row the scorer did not list).
func displayRow(display string) tableRow {
	return tableRow{Row: catalog.Row{Model: config.Model{ID: "p/" + display}, Wire: &modelapi.Row{ScoreDisplay: display}}}
}

// TestScoreCellsRightAlignByRuneWidth pins the TIER cell: the scorer's
// display right-aligned to the widest scored display in the table, measured in
// runes (a multi-byte glyph is one column, not three), and "-" left alone for
// a row listed but not scored and for a row the scorer did not list, so the
// all-dash test that drops the column keeps reading "-".
func TestScoreCellsRightAlignByRuneWidth(t *testing.T) {
	rows := []tableRow{displayRow("S44"), displayRow("Q9"), displayRow("9"), displayRow("-"), displayRow(""), displayRow("★4")}
	w := scoreWidth(rows)
	if w != 3 {
		t.Fatalf("scoreWidth = %d, want 3", w)
	}
	want := []string{"S44", " Q9", "  9", "-", "-", " ★4"}
	for i, r := range rows {
		if got := scoreOf(r).cell(w); got != want[i] {
			t.Errorf("row %d (%q): cell = %q, want %q", i, r.Wire.ScoreDisplay, got, want[i])
		}
	}
	if got := (scoreView{}).cell(w); got != "-" {
		t.Errorf("zero view: cell = %q, want -", got)
	}
}

// TestScoreShortOnlyForRatedScores pins the slot line's form: a rated score's
// display, and nothing for an unrated score (a bare number after a model name
// would read as part of it), a "-" entry or no entry.
func TestScoreShortOnlyForRatedScores(t *testing.T) {
	for _, c := range []struct {
		name string
		v    scoreView
		want string
	}{
		{"rated", scoreView{display: "S44", rated: true}, "S44"},
		{"unrated", scoreView{display: "9"}, ""},
		{"listed, not scored", scoreView{display: "-"}, ""},
		{"no entry", scoreView{}, ""},
	} {
		if got := c.v.short(); got != c.want {
			t.Errorf("%s: short = %q, want %q", c.name, got, c.want)
		}
	}
}

// TestScoreNotesLadder pins the mode line's ladder, longest first: the label
// and the summary, then the label alone; one of them alone when the scorer
// wrote only that; nothing when it wrote neither.
func TestScoreNotesLadder(t *testing.T) {
	const sum = "score 44 (3 sources) · high confidence"
	for _, c := range []struct {
		name string
		v    scoreView
		want []string
	}{
		{"label and summary", scoreView{label: "standard", summary: sum}, []string{"standard · " + sum, "standard"}},
		{"label only", scoreView{label: "standard"}, []string{"standard"}},
		{"summary only", scoreView{summary: sum}, []string{sum}},
		{"neither", scoreView{display: "S44"}, nil},
		{"unrated", scoreView{label: "unrated", summary: "score 9"}, []string{"unrated · score 9", "unrated"}},
	} {
		if got := c.v.notes(); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: notes = %q, want %q", c.name, got, c.want)
		}
	}
}

// TestScoreOfWireReadsOnlyWireFields pins where a row's score comes from: its
// wire row's score fields alone. A sort of 0 is a score (the pointer, not the
// value, says whether there is one); a row with no wire row and a slot-profile
// row have no score of their own.
func TestScoreOfWireReadsOnlyWireFields(t *testing.T) {
	zero := 0.0
	v := scoreOfWire(modelapi.Row{ScoreDisplay: "S0", ScoreSort: &zero, ScoreLabel: "standard", ScoreSummary: "score 0", ScoreRated: true})
	if !v.hasSort || v.sort != 0 || v.display != "S0" || v.label != "standard" || v.summary != "score 0" || !v.rated {
		t.Errorf("sort 0: view = %+v, want every field and hasSort true", v)
	}
	if v := scoreOfWire(modelapi.Row{ScoreDisplay: "S44"}); v.hasSort {
		t.Errorf("no sort: view = %+v, want hasSort false", v)
	}
	if v := scoreOf(tableRow{Row: catalog.Row{Model: config.Model{ID: "x"}}}); v != (scoreView{}) {
		t.Errorf("no wire row: view = %+v, want the zero view", v)
	}
	profile := sortProfile(0, "p")
	profile.Wire = &modelapi.Row{ScoreDisplay: "S44", ScoreSort: &zero, ScoreRated: true}
	if v := scoreOf(profile); v != (scoreView{}) {
		t.Errorf("profile row: view = %+v, want the zero view", v)
	}
}

// TestScoresNoteSaysTheProblem pins the mode line's scores note: nothing when
// the catalog's scores are fine, "scores: <problem>" otherwise, the problem
// made one printable line and clamped, since it is the server's text.
func TestScoresNoteSaysTheProblem(t *testing.T) {
	if got := scoresNote(modelapi.ScoresInfo{Scorer: "modeltiers"}); got != "" {
		t.Errorf("no problem: note = %q, want none", got)
	}
	if got := scoresNote(modelapi.ScoresInfo{Problem: "no scores file"}); got != "scores: no scores file" {
		t.Errorf("note = %q, want %q", got, "scores: no scores file")
	}
	got := scoresNote(modelapi.ScoresInfo{Problem: "bad\x1b[2J" + strings.Repeat("x", 300)})
	if strings.IndexFunc(got, unicode.IsControl) >= 0 {
		t.Errorf("note = %q, want no control character", got)
	}
	if n, most := utf8.RuneCountInString(got), len("scores: ")+modelapi.MaxScoreSummary; n > most {
		t.Errorf("note has %d runes, want at most %d", n, most)
	}
}
