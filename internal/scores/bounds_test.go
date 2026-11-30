package scores

import (
	"fmt"
	"strings"
	"testing"
)

// minimal builds n minimal entries named m0 to m(n-1).
func minimal(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "[[models]]\nidentity_name = \"m%d\"\ndisplay = \"S1\"\nsort = 1\n", i)
	}
	return b.String()
}

// sources builds one [sources.<prefix>NNN] table per status, named in order.
func sources(prefix, status string, n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "[sources.%s%03d]\nstatus = %q\n", prefix, i, status)
	}
	return b.String()
}

// TestParseCapsTheEntries pins the entry bound at its edge: 5000 entries are
// all kept without a note, the 5001st is dropped and one note, naming no
// value, says so. The index (and the work of every Load) stays bounded
// whatever a file holds.
func TestParseCapsTheEntries(t *testing.T) {
	at := Parse(models(minimal(maxEntries)), nil)
	if at.Index.Len() != maxEntries || len(at.Notes) != 0 {
		t.Errorf("at the cap: Len = %d, Notes = %q", at.Index.Len(), at.Notes)
	}
	over := Parse(models(minimal(maxEntries+1)), nil)
	if over.Index.Len() != maxEntries {
		t.Errorf("over the cap: Len = %d", over.Index.Len())
	}
	if _, ok := over.Index.Lookup(fmt.Sprintf("m%d", maxEntries)); ok {
		t.Errorf("the 5001st entry was kept")
	}
	if _, ok := over.Index.Lookup(fmt.Sprintf("m%d", maxEntries-1)); !ok {
		t.Errorf("the 5000th entry was dropped")
	}
	if want := []string{"scores: 1 entries beyond the first 5000 are ignored"}; len(over.Notes) != 1 || over.Notes[0] != want[0] {
		t.Errorf("Notes = %q, want %q", over.Notes, want)
	}
	if !over.Usable {
		t.Errorf("not Usable")
	}
}

// TestParseCapsTheStaleSources pins the stale-source bound: 64 are listed (the
// first 64 by name) with no note, the 65th is left out and one note counts it,
// and a source that is ok never counts toward the cap.
func TestParseCapsTheStaleSources(t *testing.T) {
	entryText := entry("a")
	at := Parse(models(sources("a", "ok", 100), sources("s", "stale", maxStale), entryText), nil)
	if len(at.Info.StaleSources) != maxStale || len(at.Notes) != 0 {
		t.Errorf("at the cap: %d stale, Notes = %q", len(at.Info.StaleSources), at.Notes)
	}
	over := Parse(models(sources("s", "stale", maxStale+1), entryText), nil)
	got := over.Info.StaleSources
	if len(got) != maxStale || got[0] != "s000" || got[maxStale-1] != fmt.Sprintf("s%03d", maxStale-1) {
		t.Errorf("over the cap: %d stale, first %q", len(got), got)
	}
	if len(over.Notes) != 1 || over.Notes[0] != "scores: 1 more stale sources than the 64 listed are ignored" {
		t.Errorf("Notes = %q", over.Notes)
	}
	if !over.Usable {
		t.Errorf("not Usable")
	}
}

// TestParseSkipsAnEmptySourceName pins that a source with no name is skipped
// with a note, like one with an over-long name, never listed as stale.
func TestParseSkipsAnEmptySourceName(t *testing.T) {
	r := Parse(models("[sources.\"\"]\nstatus = \"stale\"\n", entry("a")), nil)
	if len(r.Info.StaleSources) != 0 {
		t.Errorf("StaleSources = %q", r.Info.StaleSources)
	}
	if len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "source \"\" skipped") {
		t.Errorf("Notes = %q", r.Notes)
	}
}

// TestParseTimesNeedAnOffset pins what counts as a time in generated_at and
// measured_at: an instant, written with an offset (or Z) as a TOML datetime or
// an RFC 3339 string, normalized to UTC and no later than year 9999. A local
// datetime, a bare date and a bare time have no instant (the decoder would
// read them in the host's zone, so the answer would change from host to
// host): none of them is a time, on any host.
func TestParseTimesNeedAnOffset(t *testing.T) {
	cases := []struct {
		name, value, want string
	}{
		{"offset datetime", "2026-11-29T13:00:00+01:00", "2026-11-29T12:00:00Z"},
		{"zulu datetime", "2026-11-29T12:00:00Z", "2026-11-29T12:00:00Z"},
		{"string with offset", `"2026-11-29T13:00:00+01:00"`, "2026-11-29T12:00:00Z"},
		{"last year", "9999-12-31T23:59:59Z", "9999-12-31T23:59:59Z"},
		{"local datetime", "2026-11-29T12:00:00", ""},
		{"local date", "2026-11-29", ""},
		{"local time", "12:00:00", ""},
		{"string without offset", `"2026-11-29T12:00:00"`, ""},
		{"year 10000 in UTC", "9999-12-31T23:59:59-12:00", ""},
		{"year 10000 in UTC as a string", `"9999-12-31T23:59:59-12:00"`, ""},
		{"a number", "5", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			head := "schema = 1\nscorer = \"t\"\ngenerated_at = " + c.value + "\n"
			r := Parse([]byte(head+entry("a", "[models.assessment]", "measured_at = "+c.value)), nil)
			if r.Info.GeneratedAt != c.want {
				t.Errorf("GeneratedAt = %q, want %q", r.Info.GeneratedAt, c.want)
			}
			if e, _ := r.Index.Lookup("a"); e.MeasuredAt != c.want {
				t.Errorf("MeasuredAt = %q, want %q", e.MeasuredAt, c.want)
			}
			wantNotes := 0
			if c.want == "" {
				wantNotes = 1 // generated_at has a note, measured_at reads as absent without one
			}
			if len(r.Notes) != wantNotes {
				t.Errorf("Notes = %q", r.Notes)
			}
			if !r.Usable {
				t.Errorf("not Usable")
			}
		})
	}
}

// TestParseDropsADisplayWithEdgeSpace pins that a display with a leading or
// trailing space (printable, so only this rule sees it) is dropped with the
// same note as any bad display: a cell of padding or " -" would otherwise
// look scored or unscored by the eye and by the code differently.
func TestParseDropsADisplayWithEdgeSpace(t *testing.T) {
	for _, display := range []string{"   ", " -", "- ", "S39 ", " S39"} {
		t.Run(fmt.Sprintf("%q", display), func(t *testing.T) {
			r := Parse(models(entry("a"), "[[models]]\nidentity_name = \"b\"\ndisplay = \""+display+"\"\nsort = 1\n"), nil)
			if _, ok := r.Index.Lookup("b"); ok || r.Index.Len() != 1 {
				t.Errorf("kept: Len = %d", r.Index.Len())
			}
			want := "scores: entry #2 dropped: display must be 1 to 12 printable characters"
			if len(r.Notes) != 1 || r.Notes[0] != want {
				t.Errorf("Notes = %q", r.Notes)
			}
		})
	}
	// An inner space is part of a cell.
	r := Parse(models("[[models]]\nidentity_name = \"b\"\ndisplay = \"S 39\"\nsort = 1\n"), nil)
	if e, ok := r.Index.Lookup("b"); !ok || e.Display != "S 39" {
		t.Errorf("an inner space dropped the entry")
	}
}

// TestResultNotesAreNeverNil pins the contract that Notes is an empty slice,
// not nil, however the Result was made: callers range, marshal and compare it.
func TestResultNotesAreNeverNil(t *testing.T) {
	results := map[string]Result{
		"clean":     Parse(models(entry("a")), nil),
		"fatal":     Parse(nil, nil),
		"syntax":    Parse([]byte("[[models]\n"), nil),
		"oversized": Parse(make([]byte, MaxFileSize+1), nil),
		"load":      newLoader().load("", nil),
	}
	for name, r := range results {
		if r.Notes == nil {
			t.Errorf("%s: Notes is nil", name)
		}
		if r.Info.StaleSources == nil {
			t.Errorf("%s: StaleSources is nil", name)
		}
	}
}

// TestParseRefusesOversizedText pins that Parse bounds its own input as Load
// does (it must not rely on its caller): MaxFileSize bytes is read, one more
// is refused with the problem line Load gives for a file that size.
func TestParseRefusesOversizedText(t *testing.T) {
	r := Parse(make([]byte, MaxFileSize+1), nil)
	if r.Usable || r.Info.Problem != "scores file is over 16 MiB" || r.Index.Len() != 0 {
		t.Errorf("over: Usable = %v, Problem = %q", r.Usable, r.Info.Problem)
	}
	if r := Parse(make([]byte, MaxFileSize), nil); r.Info.Problem != "scores file is not valid TOML" {
		t.Errorf("at the cap: Problem = %q", r.Info.Problem)
	}
}

// TestProblemLinesArePinned pins all nine problem lines as the literal text:
// PR2 puts them on the wire and the page quotes them, so a reworded constant
// must fail here and not be compared with itself.
func TestProblemLinesArePinned(t *testing.T) {
	cases := []struct{ got, want string }{
		{problemMissing, "no scores file"},
		{problemUnreadable, "scores file cannot be read"},
		{problemNotRegular, "scores file is not a regular file"},
		{problemOversized, "scores file is over 16 MiB"},
		{problemSyntax, "scores file is not valid TOML"},
		{problemNoSchema, "scores file has no integer schema (wt reads schema 1)"},
		{fmt.Sprintf(problemSchema, 7), "scores file schema 7 is not supported (wt reads schema 1)"},
		{problemEmpty, "scores file has no usable entries"},
		{fmt.Sprintf(problemCatalog, "A", "B"), `scores file was written against identity catalog "A", this one is "B"`},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("problem line = %q, want %q", c.got, c.want)
		}
	}
}
