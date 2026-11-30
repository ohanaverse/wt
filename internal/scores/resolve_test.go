package scores

import (
	"fmt"
	"strings"
	"testing"
)

// named is an entry with a display and sort of its own.
func named(name string, sort int, lines ...string) string {
	return fmt.Sprintf("[[models]]\nidentity_name = %q\ndisplay = \"S%d\"\nsort = %d\n%s\n", name, sort, sort, strings.Join(lines, "\n"))
}

func countNotes(r Result, sub string) int {
	n := 0
	for _, note := range r.Notes {
		if strings.Contains(note, sub) {
			n++
		}
	}
	return n
}

// TestSupersedesMapsAnOldNameToTheCurrentOne pins that a file written under a
// superseded name is read under the catalog's current one, silently: the old
// name stops being a key and nothing is noted.
func TestSupersedesMapsAnOldNameToTheCurrentOne(t *testing.T) {
	r := Parse(models(entry("qwen3.8-27b-old")), testCatalog(t))
	e, ok := r.Index.Lookup("qwen3.8-27b")
	if !ok || e.IdentityName != "qwen3.8-27b" {
		t.Fatalf("Lookup(current) = %+v, %v", e, ok)
	}
	if _, ok := r.Index.Lookup("qwen3.8-27b-old"); ok {
		t.Errorf("the old name is still a key")
	}
	if len(r.Notes) != 0 {
		t.Errorf("Notes = %q", r.Notes)
	}
}

// TestDuplicateFirstInFileOrderWins pins that two entries for one identity
// (an old and a new name, or plain repeats) keep the first in file order and
// warn once per name.
func TestDuplicateFirstInFileOrderWins(t *testing.T) {
	cat := testCatalog(t)
	r := Parse(models(named("qwen3.8-27b-old", 10), named("qwen3.8-27b", 20)), cat)
	if e, _ := r.Index.Lookup("qwen3.8-27b"); e.Sort != 10 {
		t.Errorf("old first: Sort = %v, want 10", e.Sort)
	}
	if n := countNotes(r, `repeats identity "qwen3.8-27b"`); n != 1 || len(r.Notes) != 1 {
		t.Fatalf("Notes = %q", r.Notes)
	}
	if want := `scores: entry #2 repeats identity "qwen3.8-27b"; the first entry is used`; r.Notes[0] != want {
		t.Errorf("note = %q, want %q", r.Notes[0], want)
	}

	r = Parse(models(named("qwen3.8-27b", 20), named("qwen3.8-27b-old", 10)), cat)
	if e, _ := r.Index.Lookup("qwen3.8-27b"); e.Sort != 20 {
		t.Errorf("new first: Sort = %v, want 20", e.Sort)
	}

	r = Parse(models(named("glm-5.3", 1), named("glm-5.3", 2), named("glm-5.3", 3)), cat)
	if e, _ := r.Index.Lookup("glm-5.3"); e.Sort != 1 {
		t.Errorf("repeats: Sort = %v, want 1", e.Sort)
	}
	if n := countNotes(r, "repeats identity"); n != 1 {
		t.Errorf("three repeats gave %d notes: %q", n, r.Notes)
	}

	// Without a catalog the same rule holds for a plain repeated name.
	r = Parse(models(named("zzz", 1), named("zzz", 2)), nil)
	if e, _ := r.Index.Lookup("zzz"); e.Sort != 1 || countNotes(r, `repeats identity "zzz"`) != 1 {
		t.Errorf("nil catalog: entry = %+v, Notes = %q", e, r.Notes)
	}
}

// TestDroppedDuplicateLeavesNoSortNote pins that a duplicate that is dropped
// leaves no "no usable sort" note behind: the note belongs to an entry that
// is kept.
func TestDroppedDuplicateLeavesNoSortNote(t *testing.T) {
	dupNoSort := "[[models]]\nidentity_name = \"glm-5.3\"\ndisplay = \"S2\"\n"
	r := Parse(models(named("glm-5.3", 1), dupNoSort), testCatalog(t))
	if countNotes(r, "no usable sort") != 0 || countNotes(r, "repeats identity") != 1 {
		t.Errorf("Notes = %q", r.Notes)
	}
	// The kept entry's own missing sort is still noted, once, under its position.
	r = Parse(models(dupNoSort, named("glm-5.3", 1)), testCatalog(t))
	if len(r.Notes) != 2 || r.Notes[0] != "scores: entry #1 has no usable sort; it sorts last" {
		t.Errorf("Notes = %q", r.Notes)
	}
}

// TestFamilyMismatchWarnsAndKeeps pins that a family that differs from the
// catalog's is a warning only: the entry is kept, family as written.
func TestFamilyMismatchWarnsAndKeeps(t *testing.T) {
	cat := testCatalog(t)
	r := Parse(models(entry("qwen3.8-27b", `identity_family = "qwen3.9"`)), cat)
	e, ok := r.Index.Lookup("qwen3.8-27b")
	if !ok || e.IdentityFamily != "qwen3.9" {
		t.Fatalf("entry = %+v, %v", e, ok)
	}
	want := `scores: identity_family "qwen3.9" for "qwen3.8-27b" differs from the catalog's "qwen3.8" (the entry is still used)`
	if len(r.Notes) != 1 || r.Notes[0] != want {
		t.Errorf("Notes = %q, want [%q]", r.Notes, want)
	}
	for name, line := range map[string]string{"equal": `identity_family = "qwen3.8"`, "empty": ""} {
		r = Parse(models(entry("qwen3.8-27b", line)), cat)
		if len(r.Notes) != 0 {
			t.Errorf("%s family: Notes = %q", name, r.Notes)
		}
	}
}

// TestCatalogVersionMismatchSetsProblemButKeepsUsable pins that a file written
// against another catalog version is still read, with Info.Problem saying so
// once (not also as a note), and that a fatal problem is never replaced by it.
func TestCatalogVersionMismatchSetsProblemButKeepsUsable(t *testing.T) {
	cat := testCatalog(t)
	body := entry("glm-5.3")
	r := Parse([]byte(hdr+"catalog_version = \"2026-11-29.1\"\n"+body), cat)
	want := `scores file was written against identity catalog "2026-11-29.1", this one is "2026-11-29.3"`
	if !r.Usable || r.Info.Problem != want {
		t.Errorf("Usable = %v, Problem = %q", r.Usable, r.Info.Problem)
	}
	if _, ok := r.Index.Lookup("glm-5.3"); !ok {
		t.Errorf("entry lost")
	}
	for _, n := range r.Notes {
		if n == want || n == notePrefix+want {
			t.Errorf("the mismatch is also a note: %q", n)
		}
	}

	same := Parse([]byte(hdr+"catalog_version = \"2026-11-29.3\"\n"+body), cat)
	none := Parse([]byte(hdr+body), cat)
	nilCat := Parse([]byte(hdr+"catalog_version = \"2026-11-29.1\"\n"+body), nil)
	for name, res := range map[string]Result{"equal": same, "absent": none, "nil catalog": nilCat} {
		if !res.Usable || res.Info.Problem != "" {
			t.Errorf("%s: Usable = %v, Problem = %q", name, res.Usable, res.Info.Problem)
		}
	}

	empty := Parse([]byte(hdr+"catalog_version = \"2026-11-29.1\"\n"), cat)
	if empty.Usable || empty.Info.Problem != problemEmpty {
		t.Errorf("no entries: Usable = %v, Problem = %q", empty.Usable, empty.Info.Problem)
	}
}

// TestUnknownIdentitiesAreCountedNotDropped pins that an identity the catalog
// lacks stays in the Index (a later catalog joins it with no rewrite of the
// file) and costs one counting note, and that with no catalog nothing is
// counted or superseded.
func TestUnknownIdentitiesAreCountedNotDropped(t *testing.T) {
	file := models(entry("u1"), entry("u2"), entry("u3"), entry("glm-5.3"))
	r := Parse(file, testCatalog(t))
	if r.Index.Len() != 4 {
		t.Errorf("Len = %d, want 4", r.Index.Len())
	}
	want := "scores: 3 identities in the file are not in the catalog (they are never joined)"
	if len(r.Notes) != 1 || r.Notes[0] != want {
		t.Errorf("Notes = %q, want [%q]", r.Notes, want)
	}

	r = Parse(models(entry("u1"), entry("qwen3.8-27b-old")), nil)
	if len(r.Notes) != 0 {
		t.Errorf("nil catalog: Notes = %q", r.Notes)
	}
	if _, ok := r.Index.Lookup("qwen3.8-27b-old"); !ok {
		t.Errorf("nil catalog: the old name was superseded")
	}
}

// TestResultNeverAliasesTheRawDocument pins that resolve copies what it
// returns: changing one Result's slices cannot change another resolved from
// the same parsed file.
func TestResultNeverAliasesTheRawDocument(t *testing.T) {
	data := []byte(hdr + "[sources.epoch]\nstatus = \"stale\"\n" + entry("u1") + "[[models]]\nidentity_name = \"u2\"\ndisplay = \"S1\"\n")
	raw := parseFile(data)
	cat := testCatalog(t)
	a, b := resolve(raw, cat), resolve(raw, cat)
	if len(a.Info.StaleSources) != 1 || len(a.Notes) == 0 {
		t.Fatalf("fixture: StaleSources = %q, Notes = %q", a.Info.StaleSources, a.Notes)
	}
	a.Info.StaleSources[0] = "mutated"
	a.Notes[0] = "mutated"
	if b.Info.StaleSources[0] != "epoch" || b.Notes[0] == "mutated" {
		t.Errorf("second Result changed: %q, %q", b.Info.StaleSources, b.Notes)
	}
	if again := resolve(raw, cat); again.Info.StaleSources[0] != "epoch" || again.Notes[0] == "mutated" {
		t.Errorf("raw document changed: %q, %q", again.Info.StaleSources, again.Notes)
	}
}

// TestCatalogNotesAreBounded pins that the catalog rules go through the capped
// note list: a file of many repeated names still prints at most 20 notes and
// one counting line.
func TestCatalogNotesAreBounded(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 100; i++ {
		name := fmt.Sprintf("m%d", i)
		b.WriteString(named(name, 1) + named(name, 2))
	}
	r := Parse(models(b.String()), testCatalog(t))
	if len(r.Notes) != 21 || !strings.HasSuffix(r.Notes[20], "more notes not shown") {
		t.Errorf("len(Notes) = %d, last = %q", len(r.Notes), r.Notes[len(r.Notes)-1])
	}
}
