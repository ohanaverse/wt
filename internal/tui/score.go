package tui

import (
	"strings"
	"unicode/utf8"

	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
)

// scoreView is a row's score as the picker shows it, read from the model
// server's wire fields only (score_display, score_sort, score_label,
// score_summary, score_rated): the session side never reads the scores file
// or the identity catalog (internal/scores and internal/identity are admin
// packages, internal/depcheck). The host joined the row to its identity and
// the scorer's entry; this is what it sent.
type scoreView struct {
	// display is the TIER cell's text: "" for a row the scorer did not list,
	// "-" for one it listed but did not score.
	display string
	// sort is the number rows order by, valid when hasSort. A scored entry
	// may come without one (the scorer wrote none); it then sorts as unscored.
	sort    float64
	hasSort bool
	// label and summary are the scorer's words for the mode line's ladder.
	label, summary string
	// rated is whether the scorer stands behind the score as a rating; an
	// unrated score is shown and sorted, but not put on the slot line.
	rated bool
}

// scoreOfWire is w's score. A sort is read only for a scored display: the
// sort of a "-" entry means nothing.
func scoreOfWire(w modelapi.Row) scoreView {
	v := scoreView{display: w.ScoreDisplay, label: w.ScoreLabel, summary: w.ScoreSummary, rated: w.ScoreRated}
	if w.ScoreSort != nil && v.scored() {
		v.sort, v.hasSort = *w.ScoreSort, true
	}
	return v
}

// scoreOf is r's own score: its wire row's, and the zero view for a row with
// no wire row and for a slot-profile row (its slots' scores go on its slot
// line, wireSlotTiers).
func scoreOf(r tableRow) scoreView {
	if r.Wire == nil || r.Profile != nil {
		return scoreView{}
	}
	return scoreOfWire(*r.Wire)
}

// scored reports whether the scorer gave the row a score to display.
func (s scoreView) scored() bool { return s.display != "" && s.display != "-" }

// cell is the row's TIER cell: the display right-aligned in width runes, so a
// table's scores line up on the right (" Q9", "  9"), and an unpadded "-" for
// a row with no score, which is what renderTable's all-dash test reads.
func (s scoreView) cell(width int) string {
	if !s.scored() {
		return "-"
	}
	if n := utf8.RuneCountInString(s.display); n < width {
		return strings.Repeat(" ", width-n) + s.display
	}
	return s.display
}

// short is the row's score on a slot line: its display when it is a rating,
// else "" (a bare unrated number after a model name would read as part of
// the name).
func (s scoreView) short() string {
	if s.scored() && s.rated {
		return s.display
	}
	return ""
}

// notes is the mode line's ladder for the row, longest first: "label ·
// summary", then the label alone; the one the scorer wrote when it wrote only
// one; nil when it wrote neither.
func (s scoreView) notes() []string {
	switch {
	case s.label != "" && s.summary != "":
		return []string{s.label + " · " + s.summary, s.label}
	case s.label != "":
		return []string{s.label}
	case s.summary != "":
		return []string{s.summary}
	}
	return nil
}

// scoreWidth is the widest scored display among rows, in runes: the width
// every TIER cell is right-aligned to.
func scoreWidth(rows []tableRow) int {
	w := 0
	for _, r := range rows {
		if v := scoreOf(r); v.scored() {
			w = max(w, utf8.RuneCountInString(v.display))
		}
	}
	return w
}

// scoresNote is the mode line's last rung for a catalog whose scores have a
// problem (no file, an unreadable one, one written against another identity
// catalog): "scores: <problem>", the server's text made one printable line
// and clamped. "" when there is no problem.
func scoresNote(info modelapi.ScoresInfo) string {
	p := modelapi.ClampScore(info.Problem, modelapi.MaxScoreSummary)
	if p == "" {
		return ""
	}
	return "scores: " + p
}
