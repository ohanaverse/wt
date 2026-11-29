package identity

import (
	"reflect"
	"strings"
	"testing"
)

// TestTokensMatchTheModeltiersFunction pins Tokens to modeltiers' tokens.py:
// the table is copied from modeltiers/tests/test_tokens.py, so the suggester
// proposes exactly the matches modeltiers would make on the same names. A
// drift here would make the two tools disagree about what a model is called.
func TestTokensMatchTheModeltiersFunction(t *testing.T) {
	tests := []struct {
		name string
		want []string
	}{
		{"Qwen3.8-27B-4bit", []string{"qwen", "3", "8", "27b"}},
		{"qwen3.8:27b-mlx", []string{"qwen", "3", "8", "27b"}},
		{"alibaba/qwen3.8-27b", []string{"qwen", "3", "8", "27b"}},
		{"Claude Opus 5.5", []string{"claude", "opus", "5", "5"}},
		{"anthropic/claude-opus-5-5", []string{"claude", "opus", "5", "5"}},
		{"qwen3-8b", []string{"qwen", "3", "8b"}},
		{"gpt-oss:120b-cloud", []string{"gpt", "oss", "120b"}},
		{"z-ai/glm-5.3", []string{"glm", "5", "3"}},
		{"zhipuai/glm-5.3", []string{"glm", "5", "3"}},
		{"mlx-community/Qwen3.8-27B-4bit", []string{"qwen", "3", "8", "27b"}},
		{"GLM-5.3", []string{"glm", "5", "3"}},
		{"a/b/c", []string{"b", "c"}},
		{"DeepSeek V4 Pro (0813)", []string{"deepseek", "v", "4", "pro", "0813"}},
		{"deepseek/deepseek-v4-pro-0813", []string{"deepseek", "v", "4", "pro", "0813"}},
		{"Qwen3.8 Max", []string{"qwen", "3", "8", "max"}},
		{"Gemma 4 31B IT", []string{"gemma", "4", "31b"}},
		{"google/gemma-4-31b-it", []string{"gemma", "4", "31b"}},
		{"gemma4:31b-mlx", []string{"gemma", "4", "31b"}},
		{"Qwen3.8-27B-nvfp4", []string{"qwen", "3", "8", "27b"}},
		{"qwen3.8-27b-bf16", []string{"qwen", "3", "8", "27b"}},
		{"model_fp8", []string{"model"}},
		{"minimax/MiniMax-M3", []string{"minimax", "m", "3"}},
		{"Minimax M3", []string{"minimax", "m", "3"}},
		{"Qwen-1_8B", []string{"qwen", "1", "8b"}},
		{"v1.x", []string{"v", "1.x"}},
		{"lfm-2.5-2.6b", []string{"lfm", "2", "5", "2", "6b"}},
		{"qwen3.8", []string{"qwen", "3", "8"}},
		{"", nil},
		{"vendor/", nil},
		{"mlx-4bit:latest", nil},
	}
	for _, tt := range tests {
		got := Tokens(tt.name)
		if len(got) == 0 && len(tt.want) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("Tokens(%q) = %q, want %q", tt.name, got, tt.want)
		}
	}
}

// TestTokensKeepQwen3_8DistinctFromQwen3_8b guards the rule that a digit
// followed by letters stays whole: qwen3.8 and qwen3-8b are different models
// and must never share a token sequence.
func TestTokensKeepQwen3_8DistinctFromQwen3_8b(t *testing.T) {
	if reflect.DeepEqual(Tokens("qwen3-8b"), Tokens("qwen3.8")) {
		t.Fatalf("qwen3-8b and qwen3.8 share tokens %q", Tokens("qwen3.8"))
	}
}

func suggestCatalog(t *testing.T, names ...string) *Catalog {
	t.Helper()
	var b strings.Builder
	b.WriteString(header)
	for _, n := range names {
		b.WriteString(entryNamed(n, ""))
	}
	c, problems, err := ParseShipped([]byte(b.String()))
	if err != nil || len(problems) != 0 {
		t.Fatalf("catalog: err=%v problems=%v", err, problems)
	}
	return &c
}

// TestSuggestProposesOnlyAUniqueTokenMatch checks that a row gets a
// suggestion only when exactly one catalog identity_name has its token
// sequence, and that a row matching nothing, or with no tokens at all, gets
// none: the suggester must never guess, since a wrong identity feeds scoring.
func TestSuggestProposesOnlyAUniqueTokenMatch(t *testing.T) {
	c := suggestCatalog(t, "qwen3.8-27b", "gemma4-31b")
	rows := []Row{
		{ProviderID: "omlx", ModelName: "mlx-community/Qwen3.8-27B-4bit"},
		{ProviderID: "ollama", ModelName: "gemma4:cloud"},
		{ProviderID: "ollama", ModelName: "mlx-4bit:latest"},
		{ProviderID: "ollama", ModelName: "gemma4:31b-mlx"},
	}
	got := Suggest(c, rows)
	want := []Suggestion{
		{ProviderID: "omlx", ModelName: "mlx-community/Qwen3.8-27B-4bit", IdentityName: "qwen3.8-27b"},
		{ProviderID: "ollama", ModelName: "gemma4:31b-mlx", IdentityName: "gemma4-31b"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Suggest = %+v, want %+v", got, want)
	}
}

// TestSuggestStaysSilentOnAmbiguousCatalogNames covers the one case where a
// token sequence names two catalog identities (qwen3.8-27b and qwen3-8-27b
// both read qwen 3 8 27b): the suggester must offer neither.
func TestSuggestStaysSilentOnAmbiguousCatalogNames(t *testing.T) {
	c := suggestCatalog(t, "qwen3.8-27b", "qwen3-8-27b")
	got := Suggest(c, []Row{{ProviderID: "omlx", ModelName: "Qwen3.8-27B"}})
	if len(got) != 0 {
		t.Fatalf("Suggest = %+v, want none", got)
	}
}

// TestSuggestHandlesAnEmptyCatalogAndNoRows pins that the suggester never
// fails or panics on the zero Catalog or an empty row list.
func TestSuggestHandlesAnEmptyCatalogAndNoRows(t *testing.T) {
	if got := Suggest(&Catalog{}, []Row{{ProviderID: "p", ModelName: "m"}}); len(got) != 0 {
		t.Errorf("empty catalog: Suggest = %+v", got)
	}
	c := suggestCatalog(t, "qwen3.8-27b")
	if got := Suggest(c, nil); len(got) != 0 {
		t.Errorf("no rows: Suggest = %+v", got)
	}
}
