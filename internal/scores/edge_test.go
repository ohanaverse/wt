package scores

import (
	"os"
	"reflect"
	"testing"
)

// edgeFile holds the hand-made cases the contract sample (a writer's output)
// does not carry: an integer sort, an entry with no attributes table, an
// unrated but scored entry, a keyed but unscored one and an unknown tool_call.
const edgeFile = "testdata/edge.toml"

func readEdge(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(edgeFile)
	if err != nil {
		t.Fatalf("read %s: %v", edgeFile, err)
	}
	return data
}

// TestEdgeFileParses pins the edge file's head and that all six entries are
// kept with no note.
func TestEdgeFileParses(t *testing.T) {
	r := Parse(readEdge(t), nil)
	if !r.Usable || r.Info.Problem != "" || len(r.Notes) != 0 {
		t.Fatalf("Usable = %v, Problem = %q, Notes = %q", r.Usable, r.Info.Problem, r.Notes)
	}
	if r.Index.Len() != 6 {
		t.Errorf("Index.Len() = %d, want 6", r.Index.Len())
	}
	want := Info{Scorer: "modeltiers", ScorerVersion: "0.9.0", GeneratedAt: "2026-11-29T12:00:00Z",
		CatalogVersion: "2026-11-29.3", StaleSources: []string{}}
	if !reflect.DeepEqual(r.Info, want) {
		t.Errorf("Info = %+v, want %+v", r.Info, want)
	}
}

// TestEdgeFileEntries pins every field of every edge entry: the integer sort,
// the absent attributes table, the unknown tool_call and the keyed but
// unscored entry each read as the file says, never as a default.
func TestEdgeFileEntries(t *testing.T) {
	r := Parse(readEdge(t), nil)
	want := []Entry{
		{IdentityName: "qwen3.8-27b", IdentityFamily: "qwen3.8", Display: "S39", Sort: 39.4, HasSort: true,
			Rated: true, Label: "standard", Summary: "score 39 (3 sources) · high confidence", Confidence: "high",
			MeasuredAt: "2026-11-29T12:00:00Z", OpenWeights: true, ToolCall: true, HasToolCall: true, ContextCeiling: 262144},
		{IdentityName: "glm-5.3", IdentityFamily: "glm-5.3", Display: "S44", Sort: 44.2, HasSort: true,
			Rated: true, Label: "standard", Summary: "score 44 (3 sources) · high confidence", Confidence: "high",
			OpenWeights: true, ToolCall: true, HasToolCall: true, ContextCeiling: 1048576},
		{IdentityName: "minimax-m3", IdentityFamily: "minimax-m3", Display: "Q35", Sort: 34.6, HasSort: true,
			Rated: true, Label: "quick", Summary: "score 35 (2 sources) · medium confidence", Confidence: "medium",
			OpenWeights: true},
		{IdentityName: "gemma4-31b", IdentityFamily: "gemma4", Display: "9", Sort: 9.3, HasSort: true,
			Rated: false, Label: "unrated", Summary: "unrated · score 9 (1 source)", Confidence: "low",
			OpenWeights: true, ToolCall: true, HasToolCall: true},
		{IdentityName: "nomic-embed-text", IdentityFamily: "nomic-embed-text", Display: "-",
			Label: "not applicable", Confidence: "none", OpenWeights: true},
		{IdentityName: "mistral-large-3", IdentityFamily: "mistral-large-3", Display: "D61", Sort: 61, HasSort: true,
			Rated: true, Label: "deep", Confidence: "medium"},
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

// TestEdgeFileAgainstACatalog pins that a catalog_version equal to the
// catalog's and families that agree with it are silent: the only note is the
// count of identities the catalog does not list.
func TestEdgeFileAgainstACatalog(t *testing.T) {
	r := Parse(readEdge(t), testCatalog(t))
	if !r.Usable || r.Info.Problem != "" {
		t.Fatalf("Usable = %v, Problem = %q", r.Usable, r.Info.Problem)
	}
	want := []string{"scores: 4 identities in the file are not in the catalog (they are never joined)"}
	if !reflect.DeepEqual(r.Notes, want) {
		t.Errorf("Notes = %q, want %q", r.Notes, want)
	}
}
