package modelgateway

import (
	"strings"
	"testing"
)

// TestRewriteLocal checks the pure body filter: what it returns as the model,
// which field it names when it refuses, that disable_fallbacks is always true
// in the output, and that a removed field is gone. The handler trusts these
// results alone, so a wrong model or an unnamed refusal here is a hole or a
// message nobody can act on.
func TestRewriteLocal(t *testing.T) {
	out, model, refused, err := rewriteLocal("/v1/chat/completions", "laptop", []byte(`{"n":1e2,"messages":[],"model":"m/a","stop":"<>"}`))
	if err != nil || refused != "" || model != "m/a" {
		t.Fatalf("model %q refused %q err %v", model, refused, err)
	}
	if got, want := string(out), `{"disable_fallbacks":true,"messages":[],"model":"m/a","n":1e2,"stop":"<>"}`; got != want {
		t.Errorf("out %s, want %s", got, want)
	}
	for body, want := range map[string]string{
		`{"model":"m","fallbacks":[]}`:           `field "fallbacks"`,
		`{"model":"m","tools":[{"type":"mcp"}]}`: `tools[].type "mcp"`,
		`{"model":"m","messages":[{"role":"user","content":[{"type":"file","file":{"file_id":"f"}}]}]}`: `messages[].content[].file.file_id`,
	} {
		if out, _, refused, err := rewriteLocal("/v1/chat/completions", "laptop", []byte(body)); err != nil || out != nil || !strings.Contains(refused, want) {
			t.Errorf("%s: out %s refused %q err %v, want %q", body, out, refused, err, want)
		}
	}
}

// TestRewriteLocalLimitsEcho pins that a refusal quotes at most a short piece
// of what the client sent, so an error can never grow with the request.
func TestRewriteLocalLimitsEcho(t *testing.T) {
	_, _, refused, err := rewriteLocal("/v1/chat/completions", "laptop", []byte(`{"model":"m","`+strings.Repeat("k", 5000)+`":1}`))
	if err != nil || refused == "" || len(refused) > 200 {
		t.Errorf("refused is %d bytes, err %v", len(refused), err)
	}
}

// TestRewriteLocalDeepNesting pins that a very deep document is an error, not
// a stack overflow that takes the server down for every client.
func TestRewriteLocalDeepNesting(t *testing.T) {
	const n = 2 << 20
	if _, _, _, err := rewriteLocal("/v1/chat/completions", "laptop", []byte(`{"model":"m","user":`+strings.Repeat("[", n)+strings.Repeat("]", n)+`}`)); err == nil {
		t.Error("a 2M-deep document was accepted")
	}
}

// TestRewriteLocalDropsSearchTools pins that no request to search is forwarded:
// a local backend (omlx) and LiteLLM's search callback run one themselves, which
// sends the conversation off the Mac. A client's own tools stay, whatever their
// name, since the client runs them and it has no network.
func TestRewriteLocalDropsSearchTools(t *testing.T) {
	const msgs, count, chat, resp = "/v1/messages", "/v1/messages/count_tokens", "/v1/chat/completions", "/v1/responses"
	const search = `{"type":"web_search_20250305","name":"web_search","max_uses":8}`
	const client = `{"name":"f"}`
	const webFn = `{"type":"function","name":"web_search"}`
	const webFnF, webFnFOut = `{"type":"function","name":"f"}`, `{"name":"f","type":"function"}`
	for name, c := range map[string]struct{ path, in, want string }{
		"messages":                           {msgs, `"tools":[` + search + `,` + client + `]`, `"tools":[` + client + `]`},
		"count_tokens":                       {count, `"tools":[` + search + `,` + client + `]`, `"tools":[` + client + `]`},
		"only search, no tools left":         {msgs, `"tools":[` + search + `],"tool_choice":{"type":"auto"}`, ``},
		"tool_choice names the removed tool": {msgs, `"tools":[` + search + `,` + client + `],"tool_choice":{"type":"tool","name":"web_search"}`, `"tools":[` + client + `]`},
		"tool_choice names a kept tool":      {msgs, `"tools":[` + search + `,` + client + `],"tool_choice":{"name":"f","type":"tool"}`, `"tool_choice":{"name":"f","type":"tool"},"tools":[` + client + `]`},
		"responses":                          {resp, `"tools":[{"type":"web_search"}],"tool_choice":{"type":"web_search"}`, ``},
		"preview":                            {resp, `"tools":[{"type":"web_search_preview"},` + webFn + `],"tool_choice":{"type":"web_search_preview"}`, `"tools":[{"name":"web_search","type":"function"}]`},
		"tool_choice alone":                  {chat, `"tool_choice":{"type":"web_search"}`, ``},
		"a function named web_search":        {resp, `"tools":[` + webFn + `],"tool_choice":{"name":"web_search","type":"function"}`, `"tool_choice":{"name":"web_search","type":"function"},"tools":[{"name":"web_search","type":"function"}]`},
		"a chat function named web_search":   {chat, `"tools":[{"function":{"name":"web_search"},"type":"function"}]`, `"tools":[{"function":{"name":"web_search"},"type":"function"}]`},
		// LiteLLM takes these for a search of its own.
		"an untyped web_search":                       {msgs, `"tools":[{"name":"web_search"},` + client + `]`, `"tools":[` + client + `]`},
		"an untyped web_search with a schema":         {msgs, `"tools":[{"name":"web_search","input_schema":{}}],"tool_choice":{"type":"tool","name":"web_search"}`, ``},
		"count_tokens untyped web_search":             {count, `"tools":[{"name":"web_search","input_schema":{}},` + client + `]`, `"tools":[` + client + `]`},
		"a custom tool named web_search":              {msgs, `"tools":[{"type":"custom","name":"web_search","input_schema":{}}]`, ``},
		"WebSearch without a schema":                  {msgs, `"tools":[{"name":"WebSearch"},` + client + `]`, `"tools":[` + client + `]`},
		"the client's own WebSearch is kept":          {msgs, `"tools":[{"input_schema":{},"name":"WebSearch"}]`, `"tools":[{"input_schema":{},"name":"WebSearch"}]`},
		"tool_choice names it under custom":           {resp, `"tools":[{"type":"custom","name":"web_search"},` + webFnF + `],"tool_choice":{"type":"custom","custom":{"name":"web_search"}}`, `"tools":[` + webFnFOut + `]`},
		"tool_choice names it under function":         {resp, `"tools":[{"type":"custom","name":"web_search"},` + webFnF + `],"tool_choice":{"type":"function","function":{"name":"web_search"}}`, `"tools":[` + webFnFOut + `]`},
		"parallel_tool_calls goes with the last tool": {resp, `"parallel_tool_calls":true,"tools":[{"type":"web_search"}]`, ``},
		"parallel_tool_calls stays with a tool":       {resp, `"parallel_tool_calls":true,"tools":[{"type":"web_search"},` + webFn + `]`, `"parallel_tool_calls":true,"tools":[{"name":"web_search","type":"function"}]`},
		"an empty list is left alone":                 {msgs, `"tools":[]`, `"tools":[]`},
	} {
		out, _, refused, err := rewriteLocal(c.path, "laptop", []byte(`{"model":"m",`+c.in+`}`))
		want := `{"disable_fallbacks":true,"model":"m"}`
		if c.want != "" {
			want = `{"disable_fallbacks":true,"model":"m",` + c.want + `}`
		}
		if err != nil || refused != "" || string(out) != want {
			t.Errorf("%s: out %s refused %q err %v, want %s", name, out, refused, err, want)
		}
	}
	// A search asked for inside a namespace stays refused.
	if _, _, refused, _ := rewriteLocal(resp, "laptop", []byte(`{"model":"m","tools":[{"type":"namespace","name":"n","tools":[{"type":"web_search"}]}]}`)); refused == "" {
		t.Error("a namespace holding web_search was accepted")
	}
}

// TestLocalBodyNamespaceTools pins what a responses namespace may nest: no
// search type at all, and a custom tool named web_search stays, unlike at the
// top level.
func TestLocalBodyNamespaceTools(t *testing.T) {
	body := func(nested string) []byte {
		return []byte(`{"model":"omlx/a","input":"hi","tools":[{"type":"namespace","name":"n","tools":[` + nested + `]}]}`)
	}
	for _, nested := range []string{`{"type":"web_search"}`, `{"type":"web_search_preview"}`} {
		if _, _, refused, err := rewriteLocal("/v1/responses", "t", body(nested)); err != nil || !strings.Contains(refused, "type") {
			t.Errorf("%s: refused = %q, err = %v, want a refusal of the type", nested, refused, err)
		}
	}
	out, _, refused, err := rewriteLocal("/v1/responses", "t", body(`{"type":"custom","name":"web_search"}`))
	if err != nil || refused != "" || !strings.Contains(string(out), `"web_search"`) {
		t.Errorf("nested custom tool: %s, refused = %q, err = %v", out, refused, err)
	}
}
