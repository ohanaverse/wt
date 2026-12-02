package modeladmin

import (
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/windows"
)

// TestWindowCell verifies the table cell for a window: abbreviated through
// windows.Short, a * after one resting on the default, - when unknown. Both
// admin tabs draw their CONTEXT column with it, so a digit string or a lost
// marker here shows in every list.
func TestWindowCell(t *testing.T) {
	for _, c := range []struct {
		w    int
		src  windows.Source
		want string
	}{
		{262144, windows.SourceDefault, "262k*"},
		{262144, windows.SourceSet, "262k"},
		{1048576, windows.SourceSet, "1M"},
		{131072, windows.SourceDerived, "131k"},
		{0, "", "-"},
	} {
		if got := WindowCell(c.w, c.src); got != c.want {
			t.Errorf("WindowCell(%d, %q) = %q, want %q", c.w, c.src, got, c.want)
		}
	}
}

// TestRowsCarryTheEffectiveWindow verifies each row holds the window a
// session would get (windows.Effective): a stated one as set, an unstated one
// as the default, a native model's none as the zero Window with Native on,
// and a discovered model as the default it will have once registered. The
// Models tab's CONTEXT column and its form read nothing else.
func TestRowsCarryTheEffectiveWindow(t *testing.T) {
	cfg := rowsConfig()
	for i := range cfg.Models {
		switch cfg.Models[i].ID {
		case "omlx/Qwen-4bit":
			cfg.Models[i].ContextWindow = config.ContextTokens(131072)
		case "ollama/gemma4:9b":
			cfg.Models[i].Native = true
		}
	}
	rows := Rows(cfg, rowsSnapshot())
	for _, c := range []struct {
		id     string
		want   windows.Window
		native bool
	}{
		{"omlx/Qwen-4bit", windows.Window{Tokens: 131072, Source: windows.SourceSet}, false},
		{"omlx/Gone-4bit", windows.Window{Tokens: 262144, Source: windows.SourceDefault}, false},
		{"ollama/gemma4:9b", windows.Window{}, true},
		{"omlx/Found-8bit", windows.Window{Tokens: 262144, Source: windows.SourceDefault}, false},
	} {
		r := rowByID(t, rows, c.id)
		if r.Context != c.want || r.Native != c.native {
			t.Errorf("%s: Context = %+v, Native = %v; want %+v, %v", c.id, r.Context, r.Native, c.want, c.native)
		}
	}
}
