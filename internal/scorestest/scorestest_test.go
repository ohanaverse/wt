package scorestest

import (
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/identity"
	"github.com/ohanaverse/local-ai-setup/wt/internal/scores"
)

func withName(e scores.Entry, name string) scores.Entry {
	e.IdentityName = name
	return e
}

// TestBuildJoinsEveryRowToItsEntry pins the helper's main promise: the rows an
// identity lists all join to the scorer's entry for it, through the real
// parsers, and a row nobody lists joins to nothing. A PR2 test builds its
// catalog this way, so a wrong join here would be hidden in every one of them.
func TestBuildJoinsEveryRowToItsEntry(t *testing.T) {
	b := Build(t,
		[]identity.Entry{Ident("qwen3.8-27b", "qwen3.8", "omlx/Q-8bit", "ollama/q:27b")},
		withName(Scored("S39", 39.4), "qwen3.8-27b"))

	for _, row := range [][2]string{{"omlx", "Q-8bit"}, {"ollama", "q:27b"}} {
		j := b.Join(row[0], row[1])
		if !j.Matched || !j.Scored {
			t.Fatalf("%v: Matched=%v Scored=%v, want both true", row, j.Matched, j.Scored)
		}
		if j.Identity.Name != "qwen3.8-27b" {
			t.Errorf("%v: identity %q", row, j.Identity.Name)
		}
		e := j.Entry
		if e.Display != "S39" || e.Sort != 39.4 || !e.HasSort || !e.Rated || e.Confidence != "high" {
			t.Errorf("%v: entry %+v", row, e)
		}
	}
	if j := b.Join("omlx", "other"); j.Matched || j.Scored {
		t.Errorf("an unlisted row joined: %+v", j)
	}
	if !b.Result.Usable || b.Result.Info.Scorer != "test" || b.Result.Info.GeneratedAt != "2026-11-29T12:00:00Z" {
		t.Errorf("result %+v", b.Result.Info)
	}
	if b.Catalog.Version != "test" {
		t.Errorf("catalog version %q", b.Catalog.Version)
	}
}

// TestBuildRoundTripsEveryEntryField makes sure the writer carries every field
// of scores.Entry through the real parser unchanged, so a test that sets a
// field (a label, a tool_call, a ceiling) sees exactly that field downstream.
func TestBuildRoundTripsEveryEntryField(t *testing.T) {
	in := scores.Entry{
		IdentityName:   "qwen3.8-27b",
		Display:        "S39",
		Sort:           39.4,
		HasSort:        true,
		Rated:          false,
		Label:          "standard",
		Summary:        "score 39 (3 sources) · high confidence",
		Confidence:     "low",
		MeasuredAt:     "2026-11-29T12:00:00Z",
		OpenWeights:    true,
		ToolCall:       true,
		HasToolCall:    true,
		ContextCeiling: 262144,
	}
	b := Build(t, []identity.Entry{Ident("qwen3.8-27b", "qwen3.8", "omlx/Q")}, in)

	want := in
	want.IdentityFamily = "qwen3.8"
	got, ok := b.Result.Index.Lookup("qwen3.8-27b")
	if !ok {
		t.Fatal("entry not in the index")
	}
	if got != want {
		t.Errorf("round trip:\n got %+v\nwant %+v", got, want)
	}
}

// TestBuildRoundTripsAnAbsentToolCall covers a field written only when set:
// an entry with no tool_call reads back as unknown, not false, which the
// candidates ranking treats differently ("tool_call unknown" is a flag, false
// is an exclusion).
func TestBuildRoundTripsAnAbsentToolCall(t *testing.T) {
	e := withName(Scored("S1", 1), "m")
	e.Label = "x"
	b := Build(t, []identity.Entry{Ident("m", "f", "p/m")}, e)
	got, _ := b.Result.Index.Lookup("m")
	if got.HasToolCall || got.ToolCall {
		t.Errorf("tool_call should be unknown: %+v", got)
	}
}

// TestDashEntryIsListedNotScored pins the dash form: the identity has an entry
// (so the join says Scored) whose Display is "-", which is not a score.
func TestDashEntryIsListedNotScored(t *testing.T) {
	d := Dash()
	d.IdentityName = "m"
	b := Build(t, []identity.Entry{Ident("m", "f", "p/m")}, d)
	j := b.Join("p", "m")
	if !j.Scored {
		t.Fatal("a dash entry is listed, so Scored must be true")
	}
	if j.Entry.Scored() || j.Entry.HasSort || j.Entry.Rated || j.Entry.Display != "-" {
		t.Errorf("dash entry %+v", j.Entry)
	}
}

// TestForRowsMakesOneIdentityPerRow covers the registry-row shortcut: a scored
// row, a row only the catalog lists, and a row left out of the call.
func TestForRowsMakesOneIdentityPerRow(t *testing.T) {
	b := ForRows(t,
		Row{Provider: "ollama", Model: "qwen3.8:27b-mlx", Entry: Scored("S39", 39.4)},
		Row{Provider: "omlx", Model: "Q-8bit", NoEntry: true})

	first := b.Join("ollama", "qwen3.8:27b-mlx")
	if !first.Matched || !first.Scored || first.Entry.Display != "S39" || first.Identity.Name != "ollama-qwen3.8-27b-mlx" || first.Identity.Family != "test" {
		t.Errorf("first row: %+v", first)
	}
	second := b.Join("omlx", "Q-8bit")
	if !second.Matched || second.Scored || second.Identity.Name != "omlx-q-8bit" {
		t.Errorf("second row: %+v", second)
	}
	if third := b.Join("mtplx", "never-listed"); third.Matched {
		t.Errorf("third row: %+v", third)
	}
	if got := IdentityOf("ollama", "qwen3.8:27b-mlx"); got != "ollama-qwen3.8-27b-mlx" {
		t.Errorf("IdentityOf = %q", got)
	}
	if got := IdentityOf("OpenRouter", "Org/Model_X"); got != "openrouter-org-model-x" {
		t.Errorf("IdentityOf upper case and punctuation = %q", got)
	}
}
