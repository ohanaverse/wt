package identity

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var addDay = time.Date(2026, 11, 29, 9, 30, 0, 0, time.UTC)

// currentCatalog is the merged catalog AddRow receives: the shipped fixture
// (qwen3.8-27b and glm-5, one row each) and no overlay.
func currentCatalog(t *testing.T) *Catalog {
	t.Helper()
	c, problems, err := ParseShipped(shippedFixture)
	if err != nil || len(problems) != 0 {
		t.Fatalf("fixture: %v %v", err, problems)
	}
	return &c
}

func overlayIn(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "identity.toml")
}

func readOverlay(t *testing.T, path string) *Catalog {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	c, problems, err := ParseOverlay(data)
	if err != nil || len(problems) != 0 {
		t.Fatalf("written overlay does not parse cleanly: %v %v\n%s", err, problems, data)
	}
	return &c
}

// TestAddRowCreatesAnOverlayIdentity pins the first-write path: a name the
// catalog does not know becomes a new overlay identity whose family defaults
// to its name, with the date stamped into both checked_on and the evidence,
// and no backup since there was no file to copy.
func TestAddRowCreatesAnOverlayIdentity(t *testing.T) {
	path := overlayIn(t)
	res, err := AddRow(path, currentCatalog(t), AddInput{
		Name: "clef", Evidence: "model card", Now: addDay,
		Row: Row{ProviderID: "ollama", ModelName: "clef:7b"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || !res.Created || res.Backup != "" || res.Path != path {
		t.Errorf("result = %+v, want Changed, Created, no backup, path %q", res, path)
	}
	e, ok := readOverlay(t, path).ByName("clef")
	if !ok || e.Family != "clef" || e.CheckedOn != "2026-11-29" || !strings.HasSuffix(e.Evidence, "(added 2026-11-29)") || !strings.HasPrefix(e.Evidence, "model card") {
		t.Errorf("entry = %+v", e)
	}
	if len(e.Rows) != 1 || e.Rows[0] != (Row{ProviderID: "ollama", ModelName: "clef:7b"}) {
		t.Errorf("rows = %+v", e.Rows)
	}
	data, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(data), "#") || !strings.Contains(string(data), "wt-model identity add") || !strings.Contains(string(data), "schema = 1") {
		t.Errorf("file lacks the hand-edit header or schema:\n%s", data)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o644 {
		t.Errorf("mode = %v, want 0644", st.Mode().Perm())
	}
}

// TestAddRowExtendsAnIdentityTheCatalogKnows pins that a row added to a
// shipped identity carries that identity's own family (never a copy of its
// other metadata), and that naming a different family is refused rather
// than quietly overridden.
func TestAddRowExtendsAnIdentityTheCatalogKnows(t *testing.T) {
	path := overlayIn(t)
	cur := currentCatalog(t)
	res, err := AddRow(path, cur, AddInput{
		Name: "qwen3.8-27b", Evidence: "same weights", Now: addDay,
		Row: Row{ProviderID: "ollama", ModelName: "qwen3.8:27b", Build: "q4"},
	})
	if err != nil || !res.Changed || res.Created {
		t.Fatalf("AddRow = %+v, %v; want Changed and not Created", res, err)
	}
	e, _ := readOverlay(t, path).ByName("qwen3.8-27b")
	if e.Family != "fam" || e.Supersedes != nil || e.ModelsDevKey != "" || len(e.Rows) != 1 || e.Rows[0].Build != "q4" {
		t.Errorf("entry = %+v", e)
	}

	before, _ := os.ReadFile(path)
	_, err = AddRow(path, cur, AddInput{
		Name: "glm-5", Family: "other", Evidence: "x", Now: addDay,
		Row: Row{ProviderID: "omlx", ModelName: "GLM-5"},
	})
	if err == nil || !strings.Contains(err.Error(), "family") {
		t.Errorf("a different family: err = %v, want a family refusal", err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Error("a refused add changed the file")
	}
}

// TestAddRowKeepsTheOverlayVersion pins that a rewrite keeps a `version` a
// hand-written overlay carries: the parser knows the key, so a write that
// dropped it would silently lose what the user wrote.
func TestAddRowKeepsTheOverlayVersion(t *testing.T) {
	path := writeOverlay(t, "schema = 1\nversion = \"2026-11-29.0\"\n"+entryNamed("mine", ""))
	if _, err := AddRow(path, currentCatalog(t), AddInput{
		Name: "clef", Evidence: "card", Now: addDay,
		Row: Row{ProviderID: "ollama", ModelName: "clef:7b"},
	}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "version = \"2026-11-29.0\"") {
		t.Errorf("the rewrite dropped the overlay's version:\n%s", data)
	}
}

// TestAddRowIsIdempotentAndBacksUpOnChange pins the lock-time recheck: the
// same input twice writes once (the second reads the first's overlay through
// the merge without duplicating the row), and a later real change copies the
// previous file into the backups with mode 0600.
func TestAddRowIsIdempotentAndBacksUpOnChange(t *testing.T) {
	path := overlayIn(t)
	cur := currentCatalog(t)
	in := AddInput{Name: "clef", Evidence: "card", Now: addDay, Row: Row{ProviderID: "ollama", ModelName: "clef:7b"}}
	if _, err := AddRow(path, cur, in); err != nil {
		t.Fatal(err)
	}
	first, _ := os.ReadFile(path)

	merged, _ := Merge(*cur, *readOverlay(t, path))
	res, err := AddRow(path, &merged, in)
	if err != nil || res.Changed || res.Backup != "" {
		t.Fatalf("repeat = %+v, %v; want no change and no backup", res, err)
	}
	// A caller holding the stale catalog (before the first add) must also see
	// the pair as already added once the lock re-reads the overlay.
	if res, err = AddRow(path, cur, in); err != nil || res.Changed {
		t.Fatalf("repeat with a stale catalog = %+v, %v; want no change", res, err)
	}
	if again, _ := os.ReadFile(path); string(again) != string(first) {
		t.Error("an idempotent add rewrote the file")
	}

	in.Row = Row{ProviderID: "omlx", ModelName: "clef-4bit"}
	res, err = AddRow(path, &merged, in)
	if err != nil || !res.Changed || res.Created {
		t.Fatalf("second row = %+v, %v", res, err)
	}
	if res.Backup == "" {
		t.Fatal("no backup of the file that was replaced")
	}
	if got, _ := os.ReadFile(res.Backup); string(got) != string(first) {
		t.Errorf("backup holds %q, want the file as it was", got)
	}
	if st, _ := os.Stat(res.Backup); st.Mode().Perm() != 0o600 {
		t.Errorf("backup mode = %v, want 0600", st.Mode().Perm())
	}
	e, _ := readOverlay(t, path).ByName("clef")
	if len(e.Rows) != 2 {
		t.Errorf("rows = %+v, want both", e.Rows)
	}
}

// TestAddRowRefusesAPairAnotherIdentityOwns pins that a row already claimed
// by a different identity is an error naming the owner, so a wrong add never
// silently moves a model between identities.
func TestAddRowRefusesAPairAnotherIdentityOwns(t *testing.T) {
	path := overlayIn(t)
	_, err := AddRow(path, currentCatalog(t), AddInput{
		Name: "clef", Evidence: "card", Now: addDay,
		Row: Row{ProviderID: "omlx", ModelName: "Qwen3.8-27B-8bit"},
	})
	if err == nil || !strings.Contains(err.Error(), `already belongs to identity "qwen3.8-27b"`) {
		t.Fatalf("err = %v", err)
	}
	if _, statErr := os.Stat(path); statErr == nil {
		t.Error("a refused add wrote the overlay")
	}

	// The same pair under its own owner is a no-op, not an error.
	res, err := AddRow(path, currentCatalog(t), AddInput{
		Name: "qwen3.8-27b", Evidence: "card", Now: addDay,
		Row: Row{ProviderID: "omlx", ModelName: "Qwen3.8-27B-8bit"},
	})
	if err != nil || res.Changed {
		t.Errorf("own pair: %+v, %v; want no change", res, err)
	}
	if _, statErr := os.Stat(path); statErr == nil {
		t.Error("a no-op add wrote the overlay")
	}
}

// TestAddRowRefusesWithoutAHomeOrEvidence pins the inputs that make an add
// meaningless: no overlay path (no config home), no evidence, or a name or
// row the parsers would reject. Nothing is written for any of them.
func TestAddRowRefusesWithoutAHomeOrEvidence(t *testing.T) {
	good := AddInput{Name: "clef", Evidence: "card", Now: addDay, Row: Row{ProviderID: "ollama", ModelName: "clef:7b"}}
	noEvidence := good
	noEvidence.Evidence = ""
	badName := good
	badName.Name = "Clef Two"
	badRow := good
	badRow.Row.Build = strings.Repeat("x", 41)
	emptyModel := good
	emptyModel.Row.ModelName = ""

	if _, err := AddRow("", currentCatalog(t), good); err == nil || !strings.Contains(err.Error(), "no config home") {
		t.Errorf("empty path: err = %v, want a no-config-home error", err)
	}
	for name, in := range map[string]AddInput{"no evidence": noEvidence, "bad name": badName, "long build": badRow, "empty model": emptyModel} {
		dir := t.TempDir()
		path := filepath.Join(dir, "identity.toml")
		if _, err := AddRow(path, currentCatalog(t), in); err == nil {
			t.Errorf("%s: no error", name)
		}
		if ents, _ := os.ReadDir(dir); len(ents) != 0 {
			t.Errorf("%s: wrote %d file(s)", name, len(ents))
		}
	}
}

// TestAddRowKeepsAnOverlayItCannotReadWhole pins that an overlay with a
// dropped entry or unparseable text is refused, never rewritten: re-encoding
// would delete what the user wrote by hand.
func TestAddRowKeepsAnOverlayItCannotReadWhole(t *testing.T) {
	body := "schema = 1\n" + entryNamed("Bad Name", "")
	path := writeOverlay(t, body)
	_, err := AddRow(path, currentCatalog(t), AddInput{
		Name: "clef", Evidence: "card", Now: addDay,
		Row: Row{ProviderID: "ollama", ModelName: "clef:7b"},
	})
	if err == nil {
		t.Fatal("an overlay with a bad entry was rewritten")
	}
	if got, _ := os.ReadFile(path); string(got) != body {
		t.Errorf("the overlay changed:\n%s", got)
	}
}

// TestAddRowRefusesAnOverlayWithAnyParseProblem pins ruling R7: a rewrite
// re-encodes the file, so it would delete whatever the parser skipped. An
// unknown key or a type error (not only a dropped entry) refuses the add,
// names the first problem and leaves the file byte for byte as it was.
func TestAddRowRefusesAnOverlayWithAnyParseProblem(t *testing.T) {
	cases := map[string]string{
		"unknown entry key": "schema = 1\n" + entryNamed("mine", "") + rowBlock("omlx", "m") + "bild = \"4bit\"\n",
		"unknown file key":  "schema = 1\nversoin = \"x\"\n" + entryNamed("mine", ""),
		"type error":        "schema = 1\n" + strings.Replace(entryNamed("mine", ""), `checked_on = "2026-11-29"`, `checked_on = 2026-11-29`, 1),
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			path := writeOverlay(t, body)
			for _, dry := range []bool{true, false} {
				_, err := AddRow(path, currentCatalog(t), AddInput{
					Name: "clef", Evidence: "card", Now: addDay, DryRun: dry,
					Row: Row{ProviderID: "ollama", ModelName: "clef:7b"},
				})
				if err == nil || !strings.Contains(err.Error(), "fix it by hand first") {
					t.Errorf("dry run %v: err = %v, want a refusal naming the problem", dry, err)
				}
			}
			if got, _ := os.ReadFile(path); string(got) != body {
				t.Errorf("the overlay changed:\n%s", got)
			}
		})
	}
}

// TestAddRowRefusesWhenTheRowWouldNotResolve pins that AddRow checks the
// result, not only the file: an overlay identity the merge drops whole (one
// of its rows is a shipped identity's) would take the new row down with it,
// so the add is refused, in a dry run too, and nothing is written. Before
// this check the command printed "added" and the row never resolved.
func TestAddRowRefusesWhenTheRowWouldNotResolve(t *testing.T) {
	body := "schema = 1\n" + entryNamed("mine", "") + rowBlock("omlx", "Qwen3.8-27B-8bit")
	path := writeOverlay(t, body)
	for _, dry := range []bool{true, false} {
		_, err := AddRow(path, currentCatalog(t), AddInput{
			Name: "mine", Evidence: "card", Now: addDay, DryRun: dry,
			Row: Row{ProviderID: "ollama", ModelName: "mine:7b"},
		})
		if err == nil || !strings.Contains(err.Error(), "would not resolve") || !strings.Contains(err.Error(), "Qwen3.8-27B-8bit") {
			t.Errorf("dry run %v: err = %v, want a refusal naming why", dry, err)
		}
	}
	if got, _ := os.ReadFile(path); string(got) != body {
		t.Errorf("the overlay changed:\n%s", got)
	}
}

// TestAddRowExtendsAnOverlayEntryWhoseFamilyDisagrees pins the other half of
// the I2 fix: an overlay identity the shipped catalog later defines under
// another family keeps its rows, so a further add to it succeeds and the new
// row resolves to the shipped identity.
func TestAddRowExtendsAnOverlayEntryWhoseFamilyDisagrees(t *testing.T) {
	entry := strings.Replace(entryNamed("qwen3.8-27b", ""), `identity_family = "fam"`, `identity_family = "qwen3.8-27b"`, 1)
	path := writeOverlay(t, "schema = 1\n"+entry+rowBlock("ollama", "qwen3.8:27b"))
	l := loadFrom(shippedFixture, path)
	res, err := AddRow(path, &l.Catalog, AddInput{
		Name: "qwen3.8-27b", Evidence: "card", Now: addDay,
		Row: Row{ProviderID: "ollama", ModelName: "qwen3.8:27b-q8"},
	})
	if err != nil || !res.Changed {
		t.Fatalf("AddRow = %+v, %v", res, err)
	}
	after := loadFrom(shippedFixture, path)
	if e, ok := after.Catalog.Resolve("ollama", "qwen3.8:27b-q8"); !ok || e.Name != "qwen3.8-27b" || e.Family != "fam" {
		t.Errorf("the new row = %+v, %v; want the shipped identity", e, ok)
	}
}

// TestAddRowWritesOverAnEmptyOverlay pins that a zero-byte overlay is an
// empty one: the add goes ahead (the empty file is backed up like any other).
func TestAddRowWritesOverAnEmptyOverlay(t *testing.T) {
	path := writeOverlay(t, "")
	res, err := AddRow(path, currentCatalog(t), AddInput{
		Name: "clef", Evidence: "card", Now: addDay,
		Row: Row{ProviderID: "ollama", ModelName: "clef:7b"},
	})
	if err != nil || !res.Changed || !res.Created {
		t.Fatalf("AddRow = %+v, %v", res, err)
	}
	if _, ok := readOverlay(t, path).Resolve("ollama", "clef:7b"); !ok {
		t.Error("the row was not written")
	}
}

// TestAddRowDryRunReportsAndWritesNothing pins that a dry run judges the claim
// like a real call (Changed and Created set, a refusal still an error) while
// leaving the directory untouched: no overlay, no lock file, no backup.
func TestAddRowDryRunReportsAndWritesNothing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "home", "identity.toml")
	in := AddInput{Name: "clef", Evidence: "card", Now: addDay, DryRun: true, Row: Row{ProviderID: "ollama", ModelName: "clef:7b"}}
	res, err := AddRow(path, currentCatalog(t), in)
	if err != nil || !res.Changed || !res.Created || res.Backup != "" {
		t.Fatalf("dry run = %+v, %v; want Changed and Created", res, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("dry run left %v behind", entries)
	}

	in.Name, in.Row = "glm-5", Row{ProviderID: "omlx", ModelName: "Qwen3.8-27B-8bit"}
	if _, err := AddRow(path, currentCatalog(t), in); err == nil || !strings.Contains(err.Error(), "already belongs") {
		t.Errorf("dry run of a pair another identity owns = %v, want the refusal", err)
	}
}
