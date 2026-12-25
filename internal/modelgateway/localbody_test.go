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
