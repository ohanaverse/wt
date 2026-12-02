package modeleditor

import (
	"strings"
	"testing"
)

// tabContextRegistry is tabRegistry with a stated window on the omlx model
// that is on disk and a claude native model that states none; the sonnet and
// Gone-4bit rows state none either, and the probe always finds one more
// model (ollama/qwen3:8b) the registry does not hold.
var tabContextRegistry = strings.Replace(tabRegistry, `model_name = "Qwen3.8-27B-Instruct-MLX-6bit"
tags = []
`, `model_name = "Qwen3.8-27B-Instruct-MLX-6bit"
tags = []
context_window = 131072
`, 1) + `
[[providers]]
id = "claude"
name = "Claude"
location = "cloud"
auth = { type = "native" }

[[models]]
id = "claude/native"
family = "claude"
provider_id = "claude"
model_name = "native"
location = "cloud"
tags = []
`

// contextLine is the table line of the model with id in view.
func contextLine(t *testing.T, view, id string) string {
	t.Helper()
	for _, l := range strings.Split(view, "\n") {
		if strings.Contains(l, id) {
			return l
		}
	}
	t.Fatalf("no line for %q in:\n%s", id, view)
	return ""
}

// TestModelsTabShowsContext verifies the Models tab's CTX column sits
// between MODEL and LOC and shows each model's window as a session would get
// it, abbreviated: a stated one plain, a default with a *, a native model's
// as -, and a model found on disk but not yet registered as the default it
// will have. A digit string would break the column's width and a missing *
// would present a guess as a stated window.
func TestModelsTabShowsContext(t *testing.T) {
	tm := newTabMachine(t, tabContextRegistry)
	view := modelsEditor(t, tm, 140, 24).View()
	header := contextLine(t, view, "CTX")
	if !(strings.Index(header, "MODEL") < strings.Index(header, "CTX") && strings.Index(header, "CTX") < strings.Index(header, "LOC")) {
		t.Errorf("CTX should sit between MODEL and LOC:\n%s", view)
	}
	for _, c := range []struct{ id, want string }{
		{"omlx/Qwen3.8-27B-Instruct-MLX-6bit", "131k"},
		{"omlx/Gone-4bit", "262k*"},
		{"openrouter/anthropic--claude-sonnet-4.5-thinking", "262k*"},
		{"claude/native", " -  "},
		{"ollama/qwen3:8b", "262k*"},
	} {
		if line := contextLine(t, view, c.id); !strings.Contains(line, c.want) {
			t.Errorf("%s: want %q in its line:\n%s", c.id, c.want, line)
		}
	}
	if strings.Contains(view, "262144") || strings.Contains(view, "131072") {
		t.Errorf("a table cell should be abbreviated, never the digits:\n%s", view)
	}
}

// TestModelsTabKeepsContextWhenNarrow verifies a narrow terminal gives up
// SIZE, then LOC, then FAMILY and never CTX; the window is what this
// change is for, and a column lost at 80 columns would hide it on the most
// common terminal.
func TestModelsTabKeepsContextWhenNarrow(t *testing.T) {
	tm := newTabMachine(t, tabContextRegistry)
	for _, c := range []struct {
		width     int
		want, not []string
	}{
		{140, []string{"FAMILY", "CTX", "LOC", "SIZE"}, nil},
		{92, []string{"FAMILY", "CTX", "LOC"}, []string{"SIZE"}},
		{88, []string{"FAMILY", "CTX"}, []string{"SIZE", "LOC"}},
		{80, []string{"CTX", "STATUS", "RUNNING"}, []string{"SIZE", "LOC", "FAMILY"}},
		{40, []string{"CTX", "STATUS", "RUNNING"}, []string{"SIZE", "LOC", "FAMILY"}},
	} {
		view := modelsEditor(t, tm, c.width, 24).View()
		header := contextLine(t, view, "MODEL")
		for _, w := range c.want {
			if !strings.Contains(header, w) {
				t.Errorf("at %d columns want %s in the header:\n%s", c.width, w, view)
			}
		}
		for _, w := range c.not {
			if strings.Contains(header, w) {
				t.Errorf("at %d columns %s should be gone from the header:\n%s", c.width, w, view)
			}
		}
	}
}
