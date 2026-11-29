package identity

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// shippedFixture is a small shipped catalog: two identities, one row each.
var shippedFixture = []byte(header +
	entryNamed("qwen3.8-27b", "") + rowBlock("omlx", "Qwen3.8-27B-8bit") +
	entryNamed("glm-5", "") + rowBlock("ollama", "glm-5"))

func writeOverlay(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "identity.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestLoadUnionsOverlayRowsOntoAShippedEntry pins the overlay's main job:
// a user adds a row to a shipped identity, shipped metadata stays, and the
// entry says both files had a hand in it.
func TestLoadUnionsOverlayRowsOntoAShippedEntry(t *testing.T) {
	p := writeOverlay(t, "schema = 1\n"+
		strings.Replace(entryNamed("qwen3.8-27b", ""), `evidence = "read 2026-11-29"`, `evidence = "user note 2026-11-30"`, 1)+
		rowBlock("ollama", "qwen3.8:27b"))
	l := loadFrom(shippedFixture, p)
	if len(l.Notes) != 0 {
		t.Fatalf("notes = %v", l.Notes)
	}
	e, ok := l.Catalog.Resolve("ollama", "qwen3.8:27b")
	if !ok || e.Name != "qwen3.8-27b" {
		t.Fatalf("Resolve new row = %+v, %v", e, ok)
	}
	if _, ok := l.Catalog.Resolve("omlx", "Qwen3.8-27B-8bit"); !ok {
		t.Error("shipped row lost")
	}
	if e.Source != "shipped+overlay" {
		t.Errorf("Source = %q", e.Source)
	}
	if e.Family != "fam" || e.Evidence != "read 2026-11-29" || len(e.Rows) != 2 {
		t.Errorf("shipped metadata not kept: %+v", e)
	}
	if l.OverlayPath != p {
		t.Errorf("OverlayPath = %q", l.OverlayPath)
	}
}

// TestLoadAddsAnOverlayOnlyIdentity checks a new name comes in after the
// shipped entries, marked as the user's own.
func TestLoadAddsAnOverlayOnlyIdentity(t *testing.T) {
	p := writeOverlay(t, "schema = 1\n"+entryNamed("my-model", "")+rowBlock("omlx", "mine"))
	l := loadFrom(shippedFixture, p)
	if len(l.Notes) != 0 {
		t.Fatalf("notes = %v", l.Notes)
	}
	es := l.Catalog.Entries()
	if len(es) != 3 || es[0].Name != "qwen3.8-27b" || es[1].Name != "glm-5" || es[2].Name != "my-model" {
		t.Fatalf("entries = %+v", es)
	}
	if es[2].Source != "overlay" || es[0].Source != "shipped" {
		t.Errorf("sources = %q, %q", es[0].Source, es[2].Source)
	}
	if _, ok := l.Catalog.Resolve("omlx", "mine"); !ok {
		t.Error("overlay row does not resolve")
	}
}

// TestLoadKeepsShippedWhenTheOverlayDisagrees covers the three collisions:
// another family for a shipped name (shipped family kept, one note, the
// rows still added), a row a different shipped identity owns (row dropped,
// entry kept), and a models_dev_key a shipped entry holds. Shipped metadata
// must be untouched each time.
func TestLoadKeepsShippedWhenTheOverlayDisagrees(t *testing.T) {
	other := strings.Replace(entryNamed("glm-5", ""), `identity_family = "fam"`, `identity_family = "other"`, 1)
	p := writeOverlay(t, "schema = 1\n"+
		other+rowBlock("omlx", "glm-5-extra")+
		entryNamed("qwen3.8-27b", "")+rowBlock("ollama", "glm-5")+rowBlock("omlx", "kept-row")+
		entryNamed("third", `models_dev_key = "x/y"`))
	// give the shipped glm-5 a key so "third" collides with it
	shipped := []byte(strings.Replace(string(shippedFixture), entryNamed("glm-5", ""), entryNamed("glm-5", `models_dev_key = "x/y"`), 1))
	l := loadFrom(shipped, p)
	if len(l.Notes) != 3 {
		t.Fatalf("notes = %v", l.Notes)
	}
	for _, n := range l.Notes {
		if !strings.HasPrefix(n, "identity:") {
			t.Errorf("note %q lacks the prefix", n)
		}
	}
	if !strings.Contains(l.Notes[0], `"other"`) || !strings.Contains(l.Notes[0], `"fam"`) {
		t.Errorf("family note should name both: %q", l.Notes[0])
	}
	if e, _ := l.Catalog.ByName("glm-5"); e.Family != "fam" || len(e.Rows) != 2 || e.Source != "shipped+overlay" {
		t.Errorf("glm-5 = %+v, want the shipped family and both rows", e)
	}
	if e, ok := l.Catalog.Resolve("omlx", "glm-5-extra"); !ok || e.Name != "glm-5" || e.Family != "fam" {
		t.Errorf("the row of the family-disagreeing entry = %+v, %v; want glm-5 under fam", e, ok)
	}
	if e, _ := l.Catalog.Resolve("ollama", "glm-5"); e.Name != "glm-5" {
		t.Errorf("stolen row now resolves to %q", e.Name)
	}
	if e, ok := l.Catalog.Resolve("omlx", "kept-row"); !ok || e.Name != "qwen3.8-27b" {
		t.Errorf("the entry's other row should be kept: %+v, %v", e, ok)
	}
	if _, ok := l.Catalog.ByName("third"); ok {
		t.Error("entry with a taken models_dev_key was kept")
	}
}

// TestMergeKeepsTheShippedFamilyAndStillAddsTheRows pins the spec's rule for
// an overlay entry that names a shipped identity under another family (what
// `identity add --name NEW` writes when a later shipped catalog adds NEW
// under a curated family): one note naming both families, the shipped family
// kept, and the overlay's row resolving to the shipped identity, so nothing
// the user recorded is lost.
func TestMergeKeepsTheShippedFamilyAndStillAddsTheRows(t *testing.T) {
	entry := strings.Replace(entryNamed("qwen3.8-27b", ""), `identity_family = "fam"`, `identity_family = "qwen3.8-27b"`, 1)
	l := loadFrom(shippedFixture, writeOverlay(t, "schema = 1\n"+entry+rowBlock("ollama", "qwen3.8:27b")))
	if len(l.Notes) != 1 || !strings.Contains(l.Notes[0], `"qwen3.8-27b"`) || !strings.Contains(l.Notes[0], `"fam"`) {
		t.Fatalf("notes = %v, want one naming both families", l.Notes)
	}
	e, ok := l.Catalog.Resolve("ollama", "qwen3.8:27b")
	if !ok || e.Name != "qwen3.8-27b" || e.Family != "fam" {
		t.Errorf("Resolve = %+v, %v; want the shipped identity and family", e, ok)
	}
}

// TestMergeIgnoresOverlaySupersedesAndKeyOfAShippedEntry pins that an overlay
// entry extending a shipped identity cannot change its supersedes or
// models_dev_key: one note per ignored field, the shipped values stay, and
// the rows are still added.
func TestMergeIgnoresOverlaySupersedesAndKeyOfAShippedEntry(t *testing.T) {
	extra := "supersedes = [\"old-q\"]\nmodels_dev_key = \"x/other\"\n"
	l := loadFrom(shippedFixture, writeOverlay(t, "schema = 1\n"+entryNamed("qwen3.8-27b", extra)+rowBlock("ollama", "qwen3.8:27b")))
	if len(l.Notes) != 2 {
		t.Fatalf("notes = %v, want two", l.Notes)
	}
	all := strings.Join(l.Notes, "\n")
	for _, w := range []string{`overlay supersedes for "qwen3.8-27b" is ignored: the shipped entry decides`, `overlay models_dev_key for "qwen3.8-27b" is ignored: the shipped entry decides`} {
		if !strings.Contains(all, w) {
			t.Errorf("notes lack %q:\n%s", w, all)
		}
	}
	if _, ok := l.Catalog.ByName("old-q"); ok {
		t.Error("the overlay's supersedes took effect")
	}
	e, ok := l.Catalog.Resolve("ollama", "qwen3.8:27b")
	if !ok || e.Name != "qwen3.8-27b" || e.ModelsDevKey != "" || e.Supersedes != nil {
		t.Errorf("Resolve = %+v, %v; want the shipped entry unchanged but for the row", e, ok)
	}

	// The same key in another case is the same key (R6): no note.
	shipped := []byte(strings.Replace(string(shippedFixture), entryNamed("glm-5", ""), entryNamed("glm-5", "models_dev_key = \"x/GLM-5\"\n"), 1))
	l = loadFrom(shipped, writeOverlay(t, "schema = 1\n"+entryNamed("glm-5", "models_dev_key = \"x/glm-5\"\n")))
	if len(l.Notes) != 0 {
		t.Errorf("notes = %v, want none for the same key in another case", l.Notes)
	}
}

// TestLoadReadsAnEmptyOverlayAsNoOverlay pins that a zero-byte or
// whitespace-only overlay file gives no note: an empty file is not broken.
func TestLoadReadsAnEmptyOverlayAsNoOverlay(t *testing.T) {
	for _, body := range []string{"", "\n  \n"} {
		l := loadFrom(shippedFixture, writeOverlay(t, body))
		if len(l.Notes) != 0 || len(l.Catalog.Entries()) != 2 {
			t.Errorf("overlay %q: notes = %v, entries = %d", body, l.Notes, len(l.Catalog.Entries()))
		}
	}
}

// TestLoadNoteNamesAnUnnamedEntryByPosition pins the note's wording for an
// entry with no name: `entry #N`, not `entry ""`.
func TestLoadNoteNamesAnUnnamedEntryByPosition(t *testing.T) {
	unnamed := strings.Replace(entryNamed("x", ""), "identity_name = \"x\"\n", "", 1)
	l := loadFrom(shippedFixture, writeOverlay(t, "schema = 1\n"+unnamed))
	if len(l.Notes) != 1 || !strings.Contains(l.Notes[0], ": entry #1: ") || strings.Contains(l.Notes[0], `entry ""`) {
		t.Errorf("notes = %v, want one naming entry #1", l.Notes)
	}
}

// TestLoadSurvivesABrokenOverlay: whatever is wrong with the overlay file,
// Load never fails, shipped stays whole, and each problem is one note.
func TestLoadSurvivesABrokenOverlay(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name  string
		path  string
		notes int
		want  int // entries after load
	}{
		{"directory", dir, 1, 2},
		{"invalid toml", writeOverlay(t, "schema = ["), 1, 2},
		{"schema 2", writeOverlay(t, "schema = 2\n"), 1, 2},
		{"one bad entry of three", writeOverlay(t, "schema = 1\n"+
			entryNamed("good-a", "")+entryNamed("Bad Name", "")+entryNamed("good-b", "")), 1, 4},
		{"missing file", filepath.Join(dir, "nope.toml"), 0, 2},
		{"empty path", "", 0, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l := loadFrom(shippedFixture, c.path)
			if len(l.Notes) != c.notes {
				t.Errorf("notes = %v, want %d", l.Notes, c.notes)
			}
			if got := len(l.Catalog.Entries()); got != c.want {
				t.Errorf("entries = %d, want %d", got, c.want)
			}
			if _, ok := l.Catalog.Resolve("ollama", "glm-5"); !ok {
				t.Error("shipped row lost")
			}
		})
	}
}

// TestLoadWithBrokenShippedDataStillReturns guards the never-fails rule for
// the embedded half: unusable shipped bytes give one note and an empty
// catalog, and a good overlay still loads.
func TestLoadWithBrokenShippedDataStillReturns(t *testing.T) {
	p := writeOverlay(t, "schema = 1\n"+entryNamed("mine", ""))
	l := loadFrom([]byte("schema = 9\n"), p)
	if len(l.Notes) != 1 || !strings.HasPrefix(l.Notes[0], "identity:") {
		t.Fatalf("notes = %v", l.Notes)
	}
	if _, ok := l.Catalog.ByName("mine"); !ok {
		t.Error("overlay entry lost")
	}
}

// TestMergeIsIdempotent: AddRow merges an overlay into a catalog that may
// already hold it, so merging the same overlay twice must change nothing.
func TestMergeIsIdempotent(t *testing.T) {
	shipped, _, err := ParseShipped(shippedFixture)
	if err != nil {
		t.Fatal(err)
	}
	overlay, _, err := ParseOverlay([]byte("schema = 1\n" + entryNamed("qwen3.8-27b", "") + rowBlock("ollama", "q") +
		entryNamed("mine", "") + rowBlock("omlx", "m")))
	if err != nil {
		t.Fatal(err)
	}
	once, p1 := Merge(shipped, overlay)
	twice, p2 := Merge(once, overlay)
	if len(p1)+len(p2) != 0 {
		t.Fatalf("problems = %v %v", p1, p2)
	}
	if len(once.Entries()) != 3 || len(twice.Entries()) != 3 {
		t.Fatalf("entries = %d, %d", len(once.Entries()), len(twice.Entries()))
	}
	e, _ := twice.ByName("qwen3.8-27b")
	if len(e.Rows) != 2 || e.Source != "shipped+overlay" {
		t.Errorf("entry = %+v", e)
	}
	if m, _ := twice.ByName("mine"); m.Source != "overlay" {
		t.Errorf("Source = %q", m.Source)
	}
	if len(shipped.Entries()) != 2 || len(shipped.Entries()[0].Rows) != 1 {
		t.Error("Merge changed its shipped argument")
	}
}

// TestEmbeddedCatalogParsesWithoutProblems: the shipped file in the binary
// must be loadable, or every wt-model start would print a note.
func TestEmbeddedCatalogParsesWithoutProblems(t *testing.T) {
	l := Load("")
	if len(l.Notes) != 0 {
		t.Fatalf("notes = %v", l.Notes)
	}
	if l.Catalog.Version == "" {
		t.Error("Version is empty")
	}
}

// TestContractMirrorEqualsTheEmbeddedData pins docs/contracts' copy to the
// embedded file, so readers of the contract see what the binary ships.
func TestContractMirrorEqualsTheEmbeddedData(t *testing.T) {
	mirror, err := os.ReadFile("../../../docs/contracts/identity-catalog.toml")
	if err != nil {
		t.Fatal(err)
	}
	if string(mirror) != string(shippedData) {
		t.Error("docs/contracts/identity-catalog.toml differs from wt/internal/identity/data/identity.toml; copy one over the other")
	}
}

// TestNoIdentityRows pins the rows that are never models: the native
// pass-through of every provider and claude's opusplan alias.
func TestNoIdentityRows(t *testing.T) {
	for _, r := range [][2]string{{"claude", "native"}, {"agy", "native"}, {"claude", "opusplan"}} {
		if !NoIdentity(r[0], r[1]) {
			t.Errorf("NoIdentity(%q, %q) = false", r[0], r[1])
		}
	}
	for _, r := range [][2]string{{"omlx", "Qwen3.8-27B-8bit"}, {"omlx", "opusplan"}, {"claude", "sonnet"}} {
		if NoIdentity(r[0], r[1]) {
			t.Errorf("NoIdentity(%q, %q) = true", r[0], r[1])
		}
	}
}

// TestDefaultOverlayPathIsInTheModelHome checks the one file name and that
// no home means no overlay.
func TestDefaultOverlayPathIsInTheModelHome(t *testing.T) {
	x := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", x)
	if got, want := DefaultOverlayPath(), filepath.Join(x, "wt-model", "identity.toml"); got != want {
		t.Errorf("DefaultOverlayPath = %q, want %q", got, want)
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	if got := DefaultOverlayPath(); got != "" {
		t.Errorf("without a home DefaultOverlayPath = %q", got)
	}
}
