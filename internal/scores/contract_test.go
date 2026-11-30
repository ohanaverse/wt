package scores

import (
	"os"
	"reflect"
	"testing"

	"github.com/BurntSushi/toml"
)

// scoresFixture is the scores file's contract at the monorepo root: the file
// modeltiers' writer must reproduce from its test fixtures (the writer, which
// the stack's last PR flips, checks its output against it in its own tests).
// wt reads the same file here, so a renamed or retyped key in what a scorer
// writes fails wt's tests in the change that makes it, not the first picker
// opened after a real run.
const scoresFixture = "../../../docs/contracts/scores.sample.toml"

func readFixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(scoresFixture)
	if err != nil {
		t.Fatalf("read the contract fixture: %v", err)
	}
	return data
}

// TestContractFixtureParses pins that wt reads the whole fixture: usable, no
// problem, no note, the head it carries, and one index entry per [[models]]
// table. The table count comes from decoding the same bytes generically, so a
// hand-added entry the parser drops cannot be missed by both sides.
func TestContractFixtureParses(t *testing.T) {
	data := readFixture(t)
	r := Parse(data, nil)
	if !r.Usable || r.Info.Problem != "" || len(r.Notes) != 0 {
		t.Fatalf("Usable = %v, Problem = %q, Notes = %q", r.Usable, r.Info.Problem, r.Notes)
	}
	want := Info{Scorer: "modeltiers", CatalogVersion: "fixture-1", GeneratedAt: "2026-10-12T15:58:00Z", StaleSources: []string{}}
	if !reflect.DeepEqual(r.Info, want) {
		t.Errorf("Info = %+v, want %+v", r.Info, want)
	}
	var doc map[string]any
	if _, err := toml.Decode(string(data), &doc); err != nil {
		t.Fatalf("decode the fixture: %v", err)
	}
	tables, ok := doc["models"].([]map[string]any)
	if !ok {
		t.Fatalf("models is %T, want an array of tables", doc["models"])
	}
	if r.Index.Len() != len(tables) {
		t.Errorf("Index.Len() = %d, the fixture has %d [[models]] tables", r.Index.Len(), len(tables))
	}
}

// TestContractFixtureEntries pins every field of the five golden entries the
// scorer's test fixtures produce, so a changed rounding, label or attribute in
// the writer or the sample shows up here.
func TestContractFixtureEntries(t *testing.T) {
	r := Parse(readFixture(t), nil)
	want := []Entry{
		{IdentityName: "glm-5.3", IdentityFamily: "glm-5.3", Display: "S44", Sort: 44.3, HasSort: true, Rated: true,
			Label: "standard", Summary: "score 44 (3 sources) · high confidence", Confidence: "high",
			OpenWeights: true, ToolCall: true, HasToolCall: true, ContextCeiling: 1048576},
		{IdentityName: "deepseek-v4-pro-0813", IdentityFamily: "deepseek-v4", Display: "S44", Sort: 43.5, HasSort: true, Rated: true,
			Label: "standard", Summary: "score 44 (2 sources) · high confidence", Confidence: "high",
			OpenWeights: true, ToolCall: true, HasToolCall: true, ContextCeiling: 1048576},
		{IdentityName: "qwen3.8-27b", IdentityFamily: "qwen3.8", Display: "S34", Sort: 33.7, HasSort: true, Rated: true,
			Label: "standard", Summary: "score 34 (1 source) · low confidence", Confidence: "low",
			OpenWeights: true, ToolCall: true, HasToolCall: true, ContextCeiling: 262144},
		{IdentityName: "medgemma-27b", IdentityFamily: "medgemma", Display: "-", Label: "unrated", Confidence: "none"},
		{IdentityName: "minimax-m3", IdentityFamily: "minimax-m3", Display: "Q35", Sort: 34.7, HasSort: true, Rated: true,
			Label: "quick", Summary: "score 35 (2 sources) · high confidence", Confidence: "high",
			OpenWeights: true, ToolCall: true, HasToolCall: true, ContextCeiling: 1048576},
	}
	for _, w := range want {
		got, ok := r.Index.Lookup(w.IdentityName)
		if !ok {
			t.Errorf("%s: no entry", w.IdentityName)
			continue
		}
		if !reflect.DeepEqual(got, w) {
			t.Errorf("%s:\n got %+v\nwant %+v", w.IdentityName, got, w)
		}
	}
}

// TestContractFixtureAgainstACatalog pins that a scorer written against another
// catalog version keeps its scores (Usable) and says so in Problem, that the
// identities the catalog lacks are counted in one note, and that families the
// catalog agrees with are silent.
func TestContractFixtureAgainstACatalog(t *testing.T) {
	r := Parse(readFixture(t), testCatalog(t))
	if !r.Usable {
		t.Fatalf("not Usable: %q", r.Info.Problem)
	}
	const problem = `scores file was written against identity catalog "fixture-1", this one is "2026-11-29.3"`
	if r.Info.Problem != problem {
		t.Errorf("Problem = %q, want %q", r.Info.Problem, problem)
	}
	want := []string{"scores: 3 identities in the file are not in the catalog (they are never joined)"}
	if !reflect.DeepEqual(r.Notes, want) {
		t.Errorf("Notes = %q, want %q", r.Notes, want)
	}
}
