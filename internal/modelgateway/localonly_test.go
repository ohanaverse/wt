package modelgateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ohanaverse/wt/internal/modelapi"
	"github.com/ohanaverse/wt/internal/tokenfile"
)

const (
	localSentinel = "wt-SENTINEL-local"
	localModel    = "omlx/a"
	cloudModel    = "openrouter/x"
	localKey      = "sk-SENTINEL-local-key"
)

// fakePolicy is a LocalPolicy over a fixed list; err answers every call.
type fakePolicy struct {
	models []string
	err    error
}

func (p fakePolicy) Allowed(_ context.Context, id string) (bool, error) {
	return p.err == nil && slices.Contains(p.models, id), p.err
}

func (p fakePolicy) Models(context.Context) ([]string, error) { return p.models, p.err }

// upstreamHit is one request the fake LiteLLM saw.
type upstreamHit struct {
	method, uri string
	header      http.Header
	body        string
	length      int64
}

// localUpstream is a fake LiteLLM recording every hit; answer writes the
// reply (nil: an empty JSON object).
type localUpstream struct {
	srv    *httptest.Server
	answer http.HandlerFunc
	mu     sync.Mutex
	hits   []upstreamHit
}

func newLocalUpstream(t *testing.T, answer http.HandlerFunc) *localUpstream {
	t.Helper()
	u := &localUpstream{answer: answer}
	u.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		u.mu.Lock()
		u.hits = append(u.hits, upstreamHit{r.Method, r.URL.RequestURI(), r.Header.Clone(), string(b), r.ContentLength})
		u.mu.Unlock()
		if u.answer != nil {
			u.answer(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, "{}")
	}))
	t.Cleanup(u.srv.Close)
	return u
}

func (u *localUpstream) seen() []upstreamHit {
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Clone(u.hits)
}

// localConfig is a gateway whose store holds the default token and "laptop",
// a local-only one that also claims header_mode (the gateway must not trust
// that pair).
func localConfig(t *testing.T, up *httptest.Server, p LocalPolicy) Config {
	t.Helper()
	c := subConfig(t, up, true)
	c.Local = p
	c.LocalKey = func() (string, bool) { return localKey, true }
	c.Tokens = tokenfile.StaticSource(tokenfile.NewStaticStore(
		tokenfile.Entry{Name: tokenfile.DefaultName, Token: tokenSentinel, HeaderMode: true, Admin: true},
		tokenfile.Entry{Name: "laptop", Token: localSentinel, HeaderMode: true, LocalOnly: true},
	))
	return c
}

var testPolicy = fakePolicy{models: []string{"ollama/b:4b", localModel}}

// gwRequest is one request of a table; an empty method is POST, an empty
// path /v1/chat/completions.
type gwRequest struct {
	method, target, body string
	header               http.Header
}

func (q gwRequest) send(h http.Handler, token string) *httptest.ResponseRecorder {
	method, target := q.method, q.target
	if method == "" {
		method = "POST"
	}
	if target == "" {
		target = "/v1/chat/completions"
	}
	r := httptest.NewRequest(method, "http://gw.test"+target, strings.NewReader(q.body))
	r.RemoteAddr = loopbackPeer
	r.Header = q.header.Clone()
	if r.Header == nil {
		r.Header = http.Header{"Content-Type": {"application/json"}}
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var e modelapi.GatewayError
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	return e.Error.Code
}

// chatWith and friends build a valid body for localModel plus extra members.
func chatWith(extra string) string {
	return `{"model":"omlx/a","messages":[{"role":"user","content":"hi"}]` + extra + `}`
}

func messagesWith(extra string) string {
	return `{"model":"omlx/a","max_tokens":9,"messages":[{"role":"user","content":"hi"}]` + extra + `}`
}

func responsesInput(input string) string { return `{"model":"omlx/a","input":` + input + `}` }

type refusal struct {
	name string
	gwRequest
	status int
	code   string
}

// requestRefusals is every refusal of TestLocalOnlyRefusals that an ordinary
// token may still send.
func requestRefusals() []refusal {
	const (
		msgs  = "/v1/messages"
		resp  = "/v1/responses"
		no    = http.StatusForbidden
		local = modelapi.CodeLocalOnlyRefused
	)
	jsonCT := func(kv ...string) http.Header {
		h := hdrs(kv...)
		h.Set("Content-Type", "application/json")
		return h
	}
	smuggle := `{"model":"omlx/a","messages":[{"role":"user","content":"x&model=openrouter/x&y="}]}`
	out := []refusal{
		{"GET messages", gwRequest{method: "GET", target: msgs, body: messagesWith("")}, 404, modelapi.CodeNotFound},
		{"DELETE chat", gwRequest{method: "DELETE", body: chatWith("")}, 404, modelapi.CodeNotFound},
		{"POST models", gwRequest{method: "POST", target: "/v1/models", body: "{}"}, 404, modelapi.CodeNotFound},
		{"completions", gwRequest{target: "/v1/completions", body: `{"model":"omlx/a","prompt":"x"}`}, 404, modelapi.CodeNotFound},
		{"embeddings", gwRequest{target: "/v1/embeddings", body: `{"model":"omlx/a","input":"x"}`}, 404, modelapi.CodeNotFound},
		{"a response by id", gwRequest{method: "GET", target: "/v1/responses/abc"}, 404, modelapi.CodeNotFound},
		{"query model on chat", gwRequest{target: "/v1/chat/completions?model=cloud", body: chatWith("")}, no, local},
		{"query model on messages", gwRequest{target: msgs + "?model=cloud", body: messagesWith("")}, no, local},
		{"query model after beta", gwRequest{target: msgs + "?beta=true&model=cloud", body: messagesWith("")}, no, local},
		{"beta query on chat", gwRequest{target: "/v1/chat/completions?beta=true", body: chatWith("")}, no, local},
		{"websocket upgrade", gwRequest{body: chatWith(""), header: jsonCT("Connection", "Upgrade", "Upgrade", "websocket")}, no, local},
		{"gzip body", gwRequest{body: chatWith(""), header: jsonCT("Content-Encoding", "gzip")}, no, local},
		{"form content type", gwRequest{body: smuggle, header: hdrs("Content-Type", "application/x-www-form-urlencoded")}, no, local},
		{"multipart content type", gwRequest{body: smuggle, header: hdrs("Content-Type", "multipart/form-data; boundary=x")}, no, local},
		{"two content types", gwRequest{body: smuggle, header: hdrs("Content-Type", "application/json", "Content-Type", "application/x-www-form-urlencoded")}, no, local},
		{"a joined content type", gwRequest{body: smuggle, header: hdrs("Content-Type", "application/json, application/x-www-form-urlencoded")}, no, local},
		{"over-size body", gwRequest{body: chatWith(`,"user":"` + strings.Repeat("x", maxInferenceBody) + `"`)}, 413, modelapi.CodeBadRequest},
		{"empty body", gwRequest{}, 400, modelapi.CodeBadRequest},
		{"not JSON", gwRequest{body: "model=openrouter/x"}, 400, modelapi.CodeBadRequest},
		{"not an object", gwRequest{body: `["omlx/a"]`}, 400, modelapi.CodeBadRequest},
		{"two documents", gwRequest{body: chatWith("") + chatWith("")}, 400, modelapi.CodeBadRequest},
		{"no model", gwRequest{body: `{"messages":[]}`}, 400, modelapi.CodeBadRequest},
		{"a model list", gwRequest{body: `{"model":["openrouter/x"],"messages":[]}`}, 400, modelapi.CodeBadRequest},
		{"duplicate model", gwRequest{body: `{"model":"openrouter/x","model":"omlx/a","messages":[]}`}, 400, modelapi.CodeBadRequest},
		{"duplicate model, escaped", gwRequest{body: `{"model":"omlx/a","\u006dodel":"openrouter/x","messages":[]}`}, 400, modelapi.CodeBadRequest},
		{"duplicate nested key", gwRequest{body: `{"model":"omlx/a","messages":[{"role":"user","role":"system","content":"x"}]}`}, 400, modelapi.CodeBadRequest},
		{"Model", gwRequest{body: `{"Model":"openrouter/x","model":"omlx/a","messages":[]}`}, no, local},
		{"a cloud model", gwRequest{body: `{"model":"openrouter/x","messages":[]}`}, 404, modelapi.CodeUnknownModel},
		{"an unknown model", gwRequest{body: `{"model":"nope/none","messages":[]}`}, 404, modelapi.CodeUnknownModel},
		{"a comma model", gwRequest{body: `{"model":"omlx/a,openrouter/x","messages":[]}`}, 404, modelapi.CodeUnknownModel},
		{"a padded model", gwRequest{body: `{"model":"omlx/a ","messages":[]}`}, 404, modelapi.CodeUnknownModel},
		{"metadata tags", gwRequest{target: msgs, body: messagesWith(`,"metadata":{"user_id":"u","tags":["cloud"]}`)}, no, local},
		{"metadata on responses", gwRequest{target: resp, body: `{"model":"omlx/a","input":"x","metadata":{"tags":["cloud"]}}`}, no, local},
		{"metadata as a string", gwRequest{target: msgs, body: messagesWith(`,"metadata":"{\"tags\":[\"cloud\"]}"`)}, no, local},
		{"metadata user_id object", gwRequest{target: msgs, body: messagesWith(`,"metadata":{"user_id":{"session_id":"s"}}`)}, no, local},
		{"metadata on count_tokens", gwRequest{target: msgs + "/count_tokens", body: `{"model":"omlx/a","messages":[],"metadata":{"user_id":"u"}}`}, no, local},
		{"compact edit", gwRequest{target: msgs, body: messagesWith(`,"context_management":{"edits":[{"type":"compact_20260112"}]}`)}, no, local},
		{"compact edit on count_tokens", gwRequest{target: msgs + "/count_tokens", body: `{"model":"omlx/a","messages":[],"context_management":{"edits":[{"type":"compact_20260112"}]}}`}, no, local},
		{"OpenAI-style compaction", gwRequest{target: msgs, body: messagesWith(`,"context_management":[{"type":"compaction","compact_threshold":1}]`)}, no, local},
		{"instructions as items", gwRequest{target: resp, body: `{"model":"omlx/a","input":"x","instructions":[{"type":"additional_tools"}]}`}, no, local},
		{"tools as an object", gwRequest{body: chatWith(`,"tools":{"type":"mcp"}`)}, no, local},
		{"tool_choice mcp", gwRequest{target: resp, body: `{"model":"omlx/a","input":"x","tool_choice":{"type":"mcp","server_label":"l"}}`}, no, local},
		{"tool_choice allowed_tools", gwRequest{body: chatWith(`,"tool_choice":{"type":"allowed_tools","allowed_tools":{"tools":[{"type":"mcp"}]}}`)}, no, local},
	}
	for _, f := range []string{
		`"fallbacks":["openrouter/x"]`, `"api_base":"http://evil"`, `"api_key":"k"`, `"base_url":"http://evil"`, `"extra_body":{"model":"openrouter/x"}`,
		`"previous_response_id":"resp_1"`, `"disable_fallbacks":false`, `"mcp_servers":[]`, `"container":{}`, `"models":["openrouter/x"]`,
		`"router_settings_override":{}`, `"litellm_metadata":{}`, `"tags":["x"]`, `"web_search_options":{}`, `"custom_llm_provider":"openai"`,
	} {
		name, _, _ := strings.Cut(f, ":")
		out = append(out,
			refusal{"chat field " + name, gwRequest{body: chatWith("," + f)}, no, local},
			refusal{"messages field " + name, gwRequest{target: msgs, body: messagesWith("," + f)}, no, local},
			refusal{"count_tokens field " + name, gwRequest{target: msgs + "/count_tokens", body: `{"model":"omlx/a","messages":[],` + f + `}`}, no, local},
			refusal{"responses field " + name, gwRequest{target: resp, body: `{"model":"omlx/a","input":"x",` + f + `}`}, no, local},
		)
	}
	mcp := `{"type":"mcp","server_label":"l","server_url":"litellm_proxy"}`
	for name, tool := range map[string]string{
		"advisor": `{"type":"advisor_20260301","name":"advisor","model":"openrouter/x"}`, "mcp": mcp,
		"image_generation": `{"type":"image_generation"}`, "unknown": `{"type":"brand_new"}`, "null type": `{"type":null,"name":"x"}`,
		"a string": `"mcp"`, "namespace holding mcp": `{"type":"namespace","name":"n","tools":[` + mcp + `]}`,
		"function holding mcp":        `{"type":"function","function":{"name":"f"},"tools":[` + mcp + `]}`,
		"namespace holding namespace": `{"type":"namespace","name":"n","tools":[{"type":"namespace","tools":[` + mcp + `]}]}`,
	} {
		tools := `,"tools":[` + tool + `]`
		out = append(out,
			refusal{"chat tool " + name, gwRequest{body: chatWith(tools)}, no, local},
			refusal{"messages tool " + name, gwRequest{target: msgs, body: messagesWith(tools)}, no, local},
			refusal{"responses tool " + name, gwRequest{target: resp, body: `{"model":"omlx/a","input":"x"` + tools + `}`}, no, local},
		)
	}
	// Input items: every one LiteLLM acts on, an unknown one, and a listed one
	// carrying a member that is not its own.
	for name, item := range map[string]string{
		"additional_tools": `{"type":"additional_tools","tools":[` + mcp + `]}`,
		"tool_search":      `{"type":"tool_search_output","call_id":"c","tools":[` + mcp + `]}`,
		"item_reference":   `{"type":"item_reference","id":"msg_1"}`,
		"compaction":       `{"type":"compaction","encrypted_content":"x"}`, "trigger": `{"type":"compaction_trigger"}`,
		"mcp_call": `{"type":"mcp_call","server_label":"l"}`, "unknown": `{"type":"brand_new"}`, "null type": `{"type":null,"role":"user","content":"x"}`,
		"tools on a message": `{"type":"message","role":"user","content":"x","tools":[` + mcp + `]}`,
		"no type, no role":   `{"id":"msg_1"}`, "a string": `"x"`,
		"output object": `{"type":"function_call_output","call_id":"c","output":{"type":"input_file","file_id":"f"}}`,
	} {
		out = append(out, refusal{"input item " + name, gwRequest{target: resp, body: responsesInput("[" + item + "]")}, no, local})
	}
	// Content, on every wire and inside tool results.
	chatParts := map[string]string{
		"unknown": `{"type":"brand_new"}`, "no type": `{"text":"x"}`, "a string": `"x"`, "video_url": `{"type":"video_url","video_url":{"url":"http://evil/x"}}`,
		"image http":               `{"type":"image_url","image_url":{"url":"http://evil/x.png"}}`,
		"image string http":        `{"type":"image_url","image_url":"https://evil/x.png"}`,
		"image upper case":         `{"type":"image_url","image_url":{"url":"HTTP://evil/x.png"}}`,
		"image file":               `{"type":"image_url","image_url":{"url":"file:///etc/passwd"}}`,
		"image s3":                 `{"type":"image_url","image_url":{"url":"s3://b/k"}}`,
		"image data url in base64": `{"type":"image_url","image_url":{"url":"data:image/png;base64,http://evil/x"}}`,
		"image url as media type":  `{"type":"image_url","image_url":{"url":"data:x,http://evil/x;base64,AA=="}}`,
		"image extra key":          `{"type":"image_url","image_url":{"url":"data:image/png;base64,AA==","file_id":"f"}}`,
		"file id":                  `{"type":"file","file":{"file_id":"file-1"}}`,
		"file url":                 `{"type":"file","file":{"file_data":"http://evil/x"}}`,
		"file flat id":             `{"type":"file","file_id":"file-1"}`,
		"audio url":                `{"type":"input_audio","input_audio":{"data":"http://evil/x","format":"wav"}}`,
	}
	for name, p := range chatParts {
		for _, role := range []string{"user", "tool", "assistant", "system"} {
			out = append(out, refusal{"chat part " + role + " " + name, gwRequest{body: `{"model":"omlx/a","messages":[{"role":"` + role + `","content":[` + p + `]}]}`}, no, local})
		}
	}
	for _, k := range []string{`"images":["http://evil/x"]`, `"audio":{"id":"a"}`, `"provider_specific_fields":{}`, `"tool_calls":[{"type":"mcp"}]`} {
		out = append(out, refusal{"chat message " + k, gwRequest{body: `{"model":"omlx/a","messages":[{"role":"assistant","content":"x",` + k + `}]}`}, no, local})
	}
	for name, b := range map[string]string{
		"unknown": `{"type":"brand_new"}`, "no type": `{"text":"x"}`,
		"container_upload": `{"type":"container_upload","file_id":"f"}`, "compaction": `{"type":"compaction","content":"x"}`,
		"image url":         `{"type":"image","source":{"type":"url","url":"http://evil/x"}}`,
		"image file":        `{"type":"image","source":{"type":"file","file_id":"f"}}`,
		"image base64 url":  `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"http://evil/x"}}`,
		"image media type":  `{"type":"image","source":{"type":"base64","media_type":"x,http://evil","data":"AA=="}}`,
		"image extra key":   `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AA==","url":"http://evil/x"}}`,
		"document url":      `{"type":"document","source":{"type":"url","url":"http://evil/x"}}`,
		"document file":     `{"type":"document","source":{"type":"file","file_id":"f"}}`,
		"document content":  `{"type":"document","source":{"type":"content","content":[{"type":"image","source":{"type":"url","url":"http://evil/x"}}]}}`,
		"document flat url": `{"type":"document","source":{"type":"text","media_type":"text/plain","data":"x"},"url":"http://evil/x"}`,
	} {
		out = append(out,
			refusal{"messages block " + name, gwRequest{target: msgs, body: `{"model":"omlx/a","messages":[{"role":"user","content":[` + b + `]}]}`}, no, local},
			refusal{"tool_result block " + name, gwRequest{target: msgs, body: `{"model":"omlx/a","messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":[` + b + `]}]}]}`}, no, local},
			refusal{"count_tokens block " + name, gwRequest{target: msgs + "/count_tokens", body: `{"model":"omlx/a","messages":[{"role":"user","content":[` + b + `]}]}`}, no, local},
			refusal{"system block " + name, gwRequest{target: msgs, body: messagesWith(`,"system":[` + b + `]`)}, no, local},
		)
	}
	out = append(out,
		refusal{"advisor server_tool_use", gwRequest{target: msgs, body: `{"model":"omlx/a","messages":[{"role":"assistant","content":[{"type":"server_tool_use","id":"s","name":"advisor","input":{}}]}]}`}, no, local},
		refusal{"unknown web search result", gwRequest{target: msgs, body: `{"model":"omlx/a","messages":[{"role":"assistant","content":[{"type":"web_search_tool_result","tool_use_id":"s","content":[{"type":"brand_new"}]}]}]}`}, no, local},
	)
	for name, p := range map[string]string{
		"unknown": `{"type":"brand_new"}`, "no type": `{"text":"x"}`,
		"image http":        `{"type":"input_image","image_url":"http://evil/x"}`,
		"image url key":     `{"type":"input_image","url":"http://evil/x"}`,
		"image object":      `{"type":"input_image","image_url":{"url":"http://evil/x"}}`,
		"image file id":     `{"type":"input_image","file_id":"f"}`,
		"file url":          `{"type":"input_file","file_url":"http://evil/x"}`,
		"file id":           `{"type":"input_file","file_id":"f"}`,
		"file data url":     `{"type":"input_file","filename":"x","file_data":"http://evil/x"}`,
		"file nested":       `{"type":"input_file","file":{"file_id":"f"}}`,
		"computer shot":     `{"type":"computer_screenshot","image_url":"http://evil/x"}`,
		"encrypted_content": `{"type":"encrypted_content","encrypted_content":"x"}`,
	} {
		for where, item := range map[string]string{
			"message": `{"type":"message","role":"user","content":[` + p + `]}`, "untyped message": `{"role":"user","content":[` + p + `]}`,
			"function output": `{"type":"function_call_output","call_id":"c","output":[` + p + `]}`,
			"custom output":   `{"type":"custom_tool_call_output","call_id":"c","output":[` + p + `]}`,
			"shell output":    `{"type":"local_shell_call_output","id":"c","output":[` + p + `]}`,
			"reasoning":       `{"type":"reasoning","summary":[],"content":[` + p + `]}`,
			"summary":         `{"type":"reasoning","summary":[` + p + `]}`,
			"search content":  `{"type":"web_search_call","content":[` + p + `]}`,
		} {
			out = append(out, refusal{"responses part " + where + " " + name, gwRequest{target: resp, body: responsesInput("[" + item + "]")}, no, local})
		}
	}
	return out
}

// TestLocalOnlyRefusals drives every request a local-only token must not get
// served and checks the status, the code, and that nothing reached LiteLLM. It
// matters because the gateway holds the host's one LiteLLM key: whatever gets
// past this table runs with every model that key can call.
func TestLocalOnlyRefusals(t *testing.T) {
	up := newLocalUpstream(t, nil)
	h := New(localConfig(t, up.srv, testPolicy))
	for _, c := range requestRefusals() {
		rec := c.send(h, localSentinel)
		if rec.Code != c.status || errorCode(t, rec) != c.code {
			t.Errorf("%s: %d %s, want %d %s", c.name, rec.Code, rec.Body.String(), c.status, c.code)
		}
		for _, hit := range up.seen() {
			t.Fatalf("%s: reached upstream: %s %s %.200s", c.name, hit.method, hit.uri, hit.body)
		}
	}
}

// TestLocalOnlyHeaderModeRefused pins that a local-only token never gets the
// subscription mode, even from a store entry that also claims header_mode:
// that branch forwards the body unread, so it would skip every other check.
func TestLocalOnlyHeaderModeRefused(t *testing.T) {
	up := newLocalUpstream(t, nil)
	h := New(localConfig(t, up.srv, testPolicy))
	hdr := hdrs(TokenHeader, localSentinel, "Authorization", "Bearer "+loginSentinel)
	wantGatewayError(t, "local-only in header mode", serveDirect(h, "/v1/messages", loopbackPeer, hdr, false), 403, errSubScope)
	if n := len(up.seen()); n != 0 {
		t.Errorf("upstream calls %d, want 0", n)
	}
}

// TestLocalOnlyNeedsAPolicy pins that without a policy, or with one that
// cannot check, every local-only request is a 503 with Retry-After and nothing
// is forwarded: an unchecked model must never be treated as allowed.
func TestLocalOnlyNeedsAPolicy(t *testing.T) {
	up := newLocalUpstream(t, nil)
	for name, p := range map[string]LocalPolicy{"nil": nil, "failing": fakePolicy{models: []string{localModel}, err: errors.New("cannot read openrouter/x")}} {
		h := New(localConfig(t, up.srv, p))
		for _, q := range []gwRequest{{body: chatWith("")}, {method: "GET", target: "/v1/models"}, {method: "GET", target: "/v1/models/omlx/a"}} {
			rec := q.send(h, localSentinel)
			if rec.Code != 503 || errorCode(t, rec) != modelapi.CodeProxyUnavailable || rec.Header().Get("Retry-After") != "5" {
				t.Errorf("%s %s: %d %s Retry-After %q", name, q.target, rec.Code, rec.Body.String(), rec.Header().Get("Retry-After"))
			}
			if strings.Contains(rec.Body.String(), cloudModel) {
				t.Errorf("%s: the policy's error text reached the client: %s", name, rec.Body.String())
			}
		}
	}
	if n := len(up.seen()); n != 0 {
		t.Errorf("upstream calls %d, want 0", n)
	}
}

// anyPolicy allows every id: a policy that got a name wrong.
type anyPolicy struct{ fakePolicy }

func (anyPolicy) Allowed(context.Context, string) (bool, error) { return true, nil }

// TestLocalOnlyCommaModelRefusedByTheGateway pins that a model name with a
// comma is refused before the policy is asked: LiteLLM splits it and calls
// each part, so no answer about the whole name can be right.
func TestLocalOnlyCommaModelRefusedByTheGateway(t *testing.T) {
	up := newLocalUpstream(t, nil)
	h := New(localConfig(t, up.srv, anyPolicy{}))
	rec := gwRequest{body: `{"model":"omlx/a,openrouter/x","messages":[]}`}.send(h, localSentinel)
	if rec.Code != 404 || errorCode(t, rec) != modelapi.CodeUnknownModel || len(up.seen()) != 0 {
		t.Errorf("%d %s, %d upstream calls", rec.Code, rec.Body.String(), len(up.seen()))
	}
}

// TestLocalOnlyForwards pins what LiteLLM receives for an accepted request:
// the checked model, numbers and text unchanged, fallbacks off, the host key,
// one JSON content type, no query, and only listed headers. LiteLLM reads
// routing and session choices from headers and fields, so what is dropped here
// matters as much as what is kept.
func TestLocalOnlyForwards(t *testing.T) {
	up := newLocalUpstream(t, nil)
	h := New(localConfig(t, up.srv, testPolicy))
	hdr := hdrs(
		"Content-Type", "application/json; charset=utf-8", "User-Agent", "agent-test/1", "Accept", "text/event-stream",
		"Anthropic-Beta", "a", "Anthropic-Beta", "b", "Anthropic-Version", "2023-06-01", "X-Stainless-Lang", "js",
		"X-Codex-Window-Id", "w", "X-Initiator", "agent", "Openai-Beta", "x", "X-Client-Request-Id", "r",
		// Rewritten: ids. Dropped: credentials, LiteLLM controls, anything unknown.
		"X-Api-Key", "k", "X-Litellm-Api-Key", "k", "Api-Key", "k", "X-Litellm-Timeout", "1", "X-Litellm-Tags", "cloud",
		"X-Litellm-Session-Id", "session-0001", "X-Claude-Code-Session-Id", "session-0001", "X-Claude-Code-Agent-Id", "agent-00001",
		"X-Session-Id", "session-0001", "Session-Id", "session-0001", "Session_id", "session-0001", "Thread-Id", "session-0001",
		"X-Parent-Session-Id", "session-0001", "X-Codex-Session-Id", "session-0001", "X-Interaction-Session-Id", "session-0001",
		"X-Stainless-Session-Id", "session-0001", "Traceparent", "t", "Baggage", "session.id=session-0001",
		"Cookie", "c", "X-Forwarded-For", "10.0.0.1", "X-Unknown", "u", "Accept-Encoding", "gzip", "Cache-Control", "no-store",
		"Custom-Llm-Provider", "openai", "Openai-Organization", "o", "Te", "trailers", "Expect", "x", "Trailer", "X-Api-Key",
	)
	body := `{"model":"omlx/a","max_tokens":12345678901234567890,"temperature":0.10,"metadata":{"user_id":"user_a_session_shared-session"},` +
		`"safeguards":[{"type":"dangerous_tool_use"}],"messages":[{"role":"user","content":"a <b> & \u00e9"}]}`
	rec := gwRequest{target: "/v1/messages?beta=true", body: body, header: hdr}.send(h, localSentinel)
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	hits := up.seen()
	if len(hits) != 1 {
		t.Fatalf("hits %d, want 1", len(hits))
	}
	got := hits[0]
	if got.uri != "/v1/messages" {
		t.Errorf("uri %q, want no query", got.uri)
	}
	for _, want := range []string{`"model":"omlx/a"`, `"max_tokens":12345678901234567890`, `"temperature":0.10`, `a <b> & é`, `"disable_fallbacks":true`} {
		if !strings.Contains(got.body, want) {
			t.Errorf("body lacks %s: %s", want, got.body)
		}
	}
	for _, bad := range []string{"safeguards", "metadata", "shared-session"} {
		if strings.Contains(got.body, bad) {
			t.Errorf("body holds %s: %s", bad, got.body)
		}
	}
	if got.length != int64(len(got.body)) {
		t.Errorf("Content-Length %d for %d bytes", got.length, len(got.body))
	}
	want := http.Header{
		"Authorization": {"Bearer " + localKey}, "Content-Type": {"application/json"}, "User-Agent": {"agent-test/1"},
		"Accept": {"text/event-stream"}, "Accept-Encoding": {"identity"}, "Anthropic-Beta": {"a", "b"}, "Anthropic-Version": {"2023-06-01"},
		"X-Stainless-Lang": {"js"}, "X-Codex-Window-Id": {scopedID("laptop", "w")}, "X-Initiator": {"agent"}, "Openai-Beta": {"x"}, "X-Client-Request-Id": {scopedID("laptop", "r")},
	}
	for _, name := range []string{"X-Litellm-Session-Id", "X-Claude-Code-Session-Id", "X-Session-Id", "Session-Id", "Thread-Id", "X-Parent-Session-Id", "X-Codex-Session-Id", "X-Interaction-Session-Id", "X-Stainless-Session-Id"} {
		want[name] = []string{scopedID("laptop", "session-0001")}
	}
	got.header.Del("Content-Length")
	if !maps.EqualFunc(got.header, want, slices.Equal[[]string]) {
		t.Errorf("upstream headers\n got %v\nwant %v", got.header, want)
	}
}

// TestLocalOnlyAcceptsHistory pins that content which is plain data still
// passes: a web search's result URLs replayed in the history, inline images
// and documents on every wire, and each listed input item. The nested checks
// refuse anything LiteLLM or a backend would fetch, and must not take the
// agents' own transcripts with it.
func TestLocalOnlyAcceptsHistory(t *testing.T) {
	up := newLocalUpstream(t, nil)
	h := New(localConfig(t, up.srv, testPolicy))
	const png = "data:image/png;base64,AAAA"
	for name, q := range map[string]gwRequest{
		"claude web search": {target: "/v1/messages", body: `{"model":"omlx/a","messages":[{"role":"assistant","content":[
			{"type":"server_tool_use","id":"s","name":"web_search","input":{"query":"x"}},
			{"type":"web_search_tool_result","tool_use_id":"s","content":[{"type":"web_search_result","url":"https://example.com/a","title":"A","encrypted_content":"x","page_age":null}]},
			{"type":"text","text":"see https://example.com","citations":[{"type":"web_search_result_location","url":"https://example.com/a","title":"A"}]}]}]}`},
		"claude web search error": {target: "/v1/messages", body: `{"model":"omlx/a","messages":[{"role":"assistant","content":[{"type":"web_search_tool_result","tool_use_id":"s","content":{"type":"web_search_tool_result_error","error_code":"max_uses_exceeded"}}]}]}`},
		"claude blocks": {target: "/v1/messages", body: `{"model":"omlx/a","system":"s","messages":[
			{"role":"assistant","content":[{"type":"thinking","thinking":"t","signature":"s"},{"type":"redacted_thinking","data":"d"},{"type":"tool_use","id":"t","name":"WebFetch","input":{"url":"https://example.com","type":"url","file_id":"f"}}]},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":"https://example.com"},{"type":"tool_result","tool_use_id":"u","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AAAA"}},{"type":"tool_reference","tool_name":"x"}]},
			{"type":"document","title":"d","source":{"type":"base64","media_type":"application/pdf","data":"AAAA"}},{"type":"document","source":{"type":"text","media_type":"text/plain","data":"https://example.com"}}]}]}`},
		"chat": {body: `{"model":"omlx/a","tool_choice":{"type":"function","function":{"name":"f"}},"messages":[{"role":"user","content":[{"type":"text","text":"https://example.com"},{"type":"image_url","image_url":{"url":"` + png + `","detail":"auto"}},{"type":"image_url","image_url":"` + png + `"},{"type":"file","file":{"filename":"a.pdf","file_data":"data:application/pdf;base64,AAAA"}},{"type":"input_audio","input_audio":{"data":"AAAA","format":"wav"}}]},
			{"role":"assistant","content":null,"reasoning_content":"r","tool_calls":[{"id":"c","type":"function","function":{"name":"f","arguments":"{\"url\":\"https://example.com\"}"}}]},{"role":"tool","tool_call_id":"c","content":"https://example.com"}]}`},
		"responses": {target: "/v1/responses", body: responsesInput(`[{"role":"user","content":"x"},{"type":"message","role":"user","content":[{"type":"input_text","text":"https://example.com"},{"type":"input_image","detail":"auto","image_url":"` + png + `"},{"type":"input_file","filename":"a.pdf","file_data":"data:application/pdf;base64,AAAA"}]},
			{"type":"message","role":"assistant","content":[{"type":"output_text","text":"x","annotations":[{"type":"url_citation","url":"https://example.com"}]},{"type":"refusal","refusal":"no"}]},
			{"type":"function_call","call_id":"c","name":"f","namespace":"n","arguments":"{}"},{"type":"function_call_output","call_id":"c","output":[{"type":"input_text","text":"x"},{"type":"input_image","image_url":"` + png + `"}]},
			{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"s"}],"content":[{"type":"reasoning_text","text":"r"}],"encrypted_content":"x"},
			{"type":"custom_tool_call","call_id":"d","name":"apply_patch","input":"p"},{"type":"custom_tool_call_output","call_id":"d","output":"ok"},
			{"type":"local_shell_call","call_id":"e","status":"completed","action":{"type":"exec","command":["ls"]}},{"type":"local_shell_call_output","id":"e","output":"ok"},
			{"type":"web_search_call","id":"ws_1","status":"completed","action":{"type":"open_page","url":"https://example.com"}}]`)},
	} {
		if rec := q.send(h, localSentinel); rec.Code != 200 {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	if n := len(up.seen()); n != 5 {
		t.Errorf("upstream calls %d, want 5", n)
	}
}

// TestLocalOnlyModelsList pins that the gateway answers the model list itself
// from the policy: exactly the allowed ids, one by id (ids hold a slash), an
// unknown-model 404 that does not tell a cloud model from a missing one, and
// no call to LiteLLM, whose own list names every model.
func TestLocalOnlyModelsList(t *testing.T) {
	up := newLocalUpstream(t, nil)
	h := New(localConfig(t, up.srv, testPolicy))
	for _, target := range []string{"/v1/models", "/v1/models?beta=true", "/v1/models?limit=1000", "/v1/models?client_version=0.169.0"} {
		rec := gwRequest{method: "GET", target: target}.send(h, localSentinel)
		var list struct {
			Object string `json:"object"`
			Data   []struct{ ID, Object string }
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || rec.Code != 200 {
			t.Fatalf("%s: %d %s %v", target, rec.Code, rec.Body.String(), err)
		}
		var ids []string
		for _, m := range list.Data {
			ids = append(ids, m.ID)
			if m.Object != "model" {
				t.Errorf("%s: object %q", target, m.Object)
			}
		}
		if list.Object != "list" || !slices.Equal(ids, testPolicy.models) {
			t.Errorf("%s: %s", target, rec.Body.String())
		}
	}
	if rec := (gwRequest{method: "GET", target: "/v1/models"}).send(New(localConfig(t, up.srv, fakePolicy{})), localSentinel); !strings.Contains(rec.Body.String(), `"data":[]`) {
		t.Errorf("no models: %s, want an empty list, not null", rec.Body.String())
	}
	rec := gwRequest{method: "GET", target: "/v1/models/omlx/a"}.send(h, localSentinel)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"id":"omlx/a"`) {
		t.Errorf("one model: %d %s", rec.Code, rec.Body.String())
	}
	cloud := gwRequest{method: "GET", target: "/v1/models/" + cloudModel}.send(h, localSentinel)
	none := gwRequest{method: "GET", target: "/v1/models/openrouter/y"}.send(h, localSentinel)
	if cloud.Code != 404 || errorCode(t, cloud) != modelapi.CodeUnknownModel || none.Code != 404 {
		t.Errorf("cloud %d %s, none %d", cloud.Code, cloud.Body.String(), none.Code)
	}
	if strings.ReplaceAll(cloud.Body.String(), cloudModel, "M") != strings.ReplaceAll(none.Body.String(), "openrouter/y", "M") {
		t.Errorf("a cloud model answers differently from a missing one: %s / %s", cloud.Body.String(), none.Body.String())
	}
	for _, target := range []string{"/v1/models?limit=1&x=y", "/v1/models?limit=x", "/v1/models?model=a", "/v1/models/omlx/a?x=y"} {
		if rec := (gwRequest{method: "GET", target: target}).send(h, localSentinel); rec.Code != 403 {
			t.Errorf("%s: %d, want 403", target, rec.Code)
		}
	}
	if n := len(up.seen()); n != 0 {
		t.Errorf("upstream calls %d, want 0", n)
	}
}

const leak = `No deployments available. cooldown_list=['wt:openrouter/x'] Fallbacks=[{"omlx/a":["openrouter/x"]}]`

// TestLocalOnlyResponses pins that LiteLLM's own words never reach a
// local-only client: its errors list other deployments and its headers the
// host key's spend. Every status of 400 or above and every error event in a
// stream gets the gateway's text in the wire's own shape, keeping the status
// and Retry-After, and a normal stream passes byte for byte.
func TestLocalOnlyResponses(t *testing.T) {
	errBody, _ := json.Marshal(map[string]any{"error": map[string]any{"message": leak, "code": "429"}})
	paths := map[string]string{"/v1/messages": messagesWith(`,"stream":true`), "/v1/chat/completions": chatWith(`,"stream":true`), "/v1/responses": `{"model":"omlx/a","input":"x","stream":true}`}
	serve := func(t *testing.T, path string, answer http.HandlerFunc) *httptest.ResponseRecorder {
		t.Helper()
		up := newLocalUpstream(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("x-litellm-key-spend", "12.5")
			w.Header().Set("llm_provider-x", cloudModel)
			w.Header().Set("X-Ratelimit-Remaining", "3")
			answer(w, r)
		})
		rec := gwRequest{target: path, body: paths[path]}.send(New(localConfig(t, up.srv, testPolicy)), localSentinel)
		all := rec.Body.String()
		for k, vs := range rec.Header() {
			all += k + strings.Join(vs, "")
			if !slices.Contains([]string{"Content-Type", "Content-Length", "Date", "Cache-Control", "Retry-After"}, k) {
				t.Errorf("%s: response header %s", path, k)
			}
		}
		if strings.Contains(all, "openrouter") || strings.Contains(all, "cooldown") {
			t.Errorf("%s: LiteLLM's text reached the client: %s", path, all)
		}
		return rec
	}
	for path := range paths {
		rec := serve(t, path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(429)
			w.Write(errBody)
		})
		var e struct {
			Type  string
			Error struct{ Type, Message, Code string }
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || rec.Code != 429 || rec.Header().Get("Retry-After") != "7" || e.Error.Message == "" {
			t.Errorf("%s: %d %s %v", path, rec.Code, rec.Body.String(), err)
		}
		if path == "/v1/messages" && (e.Type != "error" || e.Error.Type != "rate_limit_error") {
			t.Errorf("messages error is not Anthropic-shaped: %s", rec.Body.String())
		}
		for _, status := range []int{400, 500} {
			rec = serve(t, path, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", "soon openrouter/x")
				w.WriteHeader(status)
				io.WriteString(w, `{"error":{"message":"litellm.ContextWindowExceededError: This model's maximum context length is 5. openrouter/x"}}`)
			})
			if rec.Code != status || !strings.Contains(rec.Body.String(), "prompt is too long") || !strings.Contains(rec.Body.String(), "context_length_exceeded") || rec.Header().Get("Retry-After") != "" {
				t.Errorf("%s: overflow %d %s", path, rec.Code, rec.Body.String())
			}
		}
		// Anything that is neither JSON nor a stream, a redirect, and an error
		// wearing a 200 are upstream failures.
		for name, answer := range map[string]http.HandlerFunc{
			"html": func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				io.WriteString(w, leak)
			},
			"redirect": func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Location", "/openrouter")
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(307)
				io.WriteString(w, "{}")
			},
			"error 200": func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Write(errBody)
			},
			"failed 200": func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"object":"response","status":"failed","error":{"code":"x","message":"openrouter/x"}}`)
			},
			"gzip": func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Content-Encoding", "gzip")
				io.WriteString(w, "{}")
			},
		} {
			if rec := serve(t, path, answer); rec.Code != 502 {
				t.Errorf("%s %s: %d %s, want 502", path, name, rec.Code, rec.Body.String())
			}
		}
		if rec := serve(t, path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"id":"x","error":null, "n":1.0}`)
		}); rec.Code != 200 || rec.Body.String() != `{"id":"x","error":null, "n":1.0}` {
			t.Errorf("%s: plain reply changed: %d %s", path, rec.Code, rec.Body.String())
		}
	}

	good := map[string]string{
		"/v1/messages":         "event: message_start\ndata: {\"type\":\"message_start\"}\n\n: keepalive\n\nevent: ping\ndata: {\"type\": \"ping\"}\n\n",
		"/v1/chat/completions": "data: {\"choices\":[{\"delta\":{\"content\":\"error: <b>\"}}]}\n\ndata: {\"choices\":[],\"error\":null}\r\n\r\n",
		"/v1/responses":        "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"status\":\"in_progress\",\"error\":null}}\n\n",
	}
	bad := map[string][]string{
		"/v1/messages":         {"event: error\ndata: {\"type\":\"error\",\"error\":" + jsonString(leak) + "}\n\n", "data: " + string(errBody) + "\n\n"},
		"/v1/chat/completions": {"data: " + string(errBody) + "\n\n", "data: " + leak + "\n\n", string(errBody) + "\n\n", "data: " + string(errBody)},
		"/v1/responses": {
			"event: error\ndata: {\"type\":\"error\",\"message\":" + jsonString(leak) + "}\n\n", "data: " + string(errBody) + "\n\n",
			"event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"id\":\"openrouter\",\"status\":\"failed\",\"error\":{\"message\":" + jsonString(leak) + "}}}\n\n",
		},
	}
	for path := range paths {
		stream := func(s string) *httptest.ResponseRecorder {
			return serve(t, path, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
				io.WriteString(w, s)
			})
		}
		if rec := stream(good[path] + "data: [DONE]\n\n"); rec.Code != 200 || rec.Body.String() != good[path]+"data: [DONE]\n\n" {
			t.Errorf("%s: normal stream changed:\n%q", path, rec.Body.String())
		}
		for _, ev := range bad[path] {
			rec := stream(good[path] + ev)
			rest, ok := strings.CutPrefix(rec.Body.String(), good[path])
			if !ok || !strings.HasSuffix(rest, "\n\n") || !strings.Contains(rest, `"message":`) {
				t.Errorf("%s: event %q became %q", path, ev, rest)
			}
		}
	}
	rec := serve(t, "/v1/responses", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"type\":\"response.failed\",\"response\":{\"error\":{\"code\":\"context_length_exceeded\",\"message\":\"openrouter/x\"}}}\n\n")
	})
	if s := rec.Body.String(); !strings.HasPrefix(s, "event: response.failed\n") || !strings.Contains(s, `"code":"context_length_exceeded"`) {
		t.Errorf("a failed response lost its type or code: %s", s)
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// TestLocalOnlyStreamsWithoutBuffering pins that each event reaches a
// local-only client while LiteLLM still holds the stream open: the filter
// works per event, so an agent sees tokens as they come.
func TestLocalOnlyStreamsWithoutBuffering(t *testing.T) {
	release := make(chan struct{})
	up := newLocalUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"n\":1}\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	gw := httptest.NewServer(New(localConfig(t, up.srv, testPolicy)))
	defer gw.Close()
	req, _ := http.NewRequest("POST", gw.URL+"/v1/chat/completions", strings.NewReader(chatWith("")))
	req.Header.Set("Authorization", "Bearer "+localSentinel)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	line := make(chan string, 1)
	go func() { s, _ := bufio.NewReader(resp.Body).ReadString('\n'); line <- s }()
	select {
	case s := <-line:
		if s != "data: {\"n\":1}\n" {
			t.Errorf("first line %q", s)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first event not delivered while upstream still open")
	}
}

// TestAgentShapesPass rebuilds every request the agents were recorded sending
// (testdata/agent-shapes) with placeholder values and checks it is served. It
// matters because the lists are allowlists: a field, header, tool or block an
// agent sends and the lists lack would lock that agent out.
func TestAgentShapesPass(t *testing.T) {
	up := newLocalUpstream(t, nil)
	h := New(localConfig(t, up.srv, testPolicy))
	files, err := filepath.Glob("testdata/agent-shapes/*.json")
	if err != nil || len(files) != 5 {
		t.Fatalf("shape files %v %v, want 5", files, err)
	}
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Requests []struct {
				Method, Path    string
				Query, Headers  []string
				Fields          []string
				ToolTypes       []string `json:"tool_types"`
				InputTypes      []string `json:"input_types"`
				ContentEncoding string   `json:"content_encoding"`
				Nested          []string
			}
		}
		if err := json.Unmarshal(raw, &doc); err != nil || len(doc.Requests) == 0 {
			t.Fatalf("%s: %v", file, err)
		}
		for _, r := range doc.Requests {
			body := shapeBody(t, r.Path, r.Nested, slices.Contains(r.ToolTypes, ""))
			for _, f := range r.Fields {
				if _, ok := body[f]; !ok {
					t.Fatalf("%s: the rebuilt body lacks %s", file, f)
				}
			}
			b, _ := json.Marshal(body)
			for _, typ := range append(slices.Clone(r.InputTypes), r.ToolTypes...) {
				if typ != "" && !bytes.Contains(b, []byte(`"type":"`+typ+`"`)) {
					t.Fatalf("%s: the rebuilt body lacks type %s", file, typ)
				}
			}
			hdr := http.Header{}
			for _, name := range r.Headers {
				hdr.Set(name, "placeholder")
			}
			hdr.Del("Content-Length")
			hdr.Set("Content-Type", "application/json")
			hdr.Set("Connection", "keep-alive")
			if r.ContentEncoding != "" {
				hdr.Set("Content-Encoding", r.ContentEncoding)
			}
			target := r.Path
			if len(r.Query) > 0 {
				target += "?" + strings.Join(r.Query, "&")
			}
			before := len(up.seen())
			rec := gwRequest{method: r.Method, target: target, body: string(b), header: hdr}.send(h, localSentinel)
			if rec.Code != 200 || len(up.seen()) != before+1 {
				t.Errorf("%s %s: %d %s", file, r.Path, rec.Code, rec.Body.String())
			}
		}
	}
}

// shapeMembers says which recorded members belong to which type, for the lists
// whose elements have several types: the recordings hold only their union.
var shapeMembers = map[string]map[string]string{
	"messages .messages[].content[]":           {"text": "text cache_control", "tool_use": "id name input cache_control", "tool_result": "tool_use_id content is_error cache_control"},
	"messages .messages[].content[].content[]": {"text": "text", "tool_reference": "tool_name"},
	"messages .tools[]":                        {"": "name description input_schema defer_loading", "web_search_20250305": "name max_uses"},
	"responses .tools[]":                       {"function": "name description parameters strict", "namespace": "name description tools", "web_search": "external_web_access"},
	"responses .input[]":                       {"message": "id role status content", "function_call": "id call_id name namespace arguments status", "function_call_output": "id call_id status output"},
	"responses .input[].content[]":             {"input_text": "text", "output_text": "text annotations"},
}

// shapeBody builds a body from recorded key paths ("a.b[].c", and
// "a.type=value" for each seen type). A list of typed objects gets one element
// per type with that type's recorded members (shapeMembers, else all of them);
// a recorded member no type claims fails the test. untyped adds a tool with no
// type.
func shapeBody(t *testing.T, path string, paths []string, untyped bool) map[string]any {
	t.Helper()
	type node struct {
		list  bool
		types []string
		kids  map[string]*node
	}
	wire := strings.TrimSuffix(strings.TrimPrefix(path, "/v1/"), "/count_tokens")
	root := &node{kids: map[string]*node{}}
	for _, p := range paths {
		p, typ, typed := strings.Cut(p, "=")
		n := root
		for _, k := range strings.Split(p, ".") {
			k, list := strings.CutSuffix(k, "[]")
			if n.kids[k] == nil {
				n.kids[k] = &node{kids: map[string]*node{}}
			}
			parent := n
			n = n.kids[k]
			n.list = n.list || list
			if typed && k == "type" {
				parent.types = append(parent.types, typ)
			}
		}
	}
	leaf := func(at string) any {
		switch at[strings.LastIndex(at, ".")+1:] {
		case "model":
			return localModel
		case "tool_choice":
			return "auto"
		case "input_schema", "parameters", "schema":
			return map[string]any{"type": "object"}
		case "include":
			return []any{"placeholder"}
		case "annotations":
			return []any{}
		}
		return "placeholder"
	}
	var build func(at string, n *node) any
	object := func(at string, n *node, typ string) map[string]any {
		o := map[string]any{}
		byType := shapeMembers[wire+" "+at]
		for k, kid := range n.kids {
			if k == "type" {
				continue
			}
			if byType != nil {
				claimed := false
				for _, names := range byType {
					claimed = claimed || slices.Contains(strings.Fields(names), k)
				}
				if !claimed {
					t.Errorf("%s: no type claims the recorded %s.%s", path, at, k)
				}
				if !slices.Contains(strings.Fields(byType[typ]), k) {
					continue
				}
			}
			o[k] = build(at+"."+k, kid)
		}
		if typ != "" {
			o["type"] = typ
		}
		return o
	}
	build = func(at string, n *node) any {
		if len(n.kids) == 0 {
			return leaf(at)
		}
		types := n.types
		if len(types) == 0 || (at == ".tools" && untyped) {
			types = append([]string{""}, types...)
		}
		if !n.list {
			return object(at, n, types[0])
		}
		var out []any
		for _, typ := range types {
			out = append(out, object(at+"[]", n, typ))
		}
		return out
	}
	return object("", root, "")
}

// TestUnrestrictedUntouched sends every request the local-only path refuses
// with an ordinary token and checks LiteLLM gets the same method, URI and
// bytes: today's clients must not notice the filter exists.
func TestUnrestrictedUntouched(t *testing.T) {
	up := newLocalUpstream(t, nil)
	h := New(localConfig(t, up.srv, testPolicy))
	for _, c := range append(requestRefusals(), memberRefusals()...) {
		if c.header.Get("Upgrade") != "" {
			continue // a real upgrade needs a hijackable connection
		}
		before := len(up.seen())
		c.send(h, tokenSentinel)
		hits := up.seen()
		if len(hits) != before+1 {
			t.Errorf("%s: %d calls, want 1", c.name, len(hits)-before)
			continue
		}
		method, target := c.method, c.target
		if method == "" {
			method = "POST"
		}
		if target == "" {
			target = "/v1/chat/completions"
		}
		got := hits[len(hits)-1]
		if got.method != method || got.uri != target || got.body != c.body {
			t.Errorf("%s: upstream saw %s %s %.100q", c.name, got.method, got.uri, got.body)
		}
		if ct := got.header.Values("Content-Type"); c.header != nil && !slices.Equal(ct, c.header.Values("Content-Type")) {
			t.Errorf("%s: Content-Type %q", c.name, ct)
		}
	}
}

// TestLocalOnlyUsesLocalKey pins that a local-only request reaches LiteLLM
// with the local key and never with the main one: LiteLLM stores the prompts
// of the main key.
func TestLocalOnlyUsesLocalKey(t *testing.T) {
	up := newLocalUpstream(t, nil)
	h := New(localConfig(t, up.srv, testPolicy))
	for _, q := range []gwRequest{
		{body: chatWith("")},
		{target: "/v1/messages", body: messagesWith("")},
		{target: "/v1/messages/count_tokens", body: `{"model":"omlx/a","messages":[{"role":"user","content":"hi"}]}`},
		{target: "/v1/responses", body: responsesInput(`"hi"`)},
	} {
		if rec := q.send(h, localSentinel); rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", q.target, rec.Code, rec.Body.String())
		}
	}
	hits := up.seen()
	if len(hits) != 4 {
		t.Fatalf("upstream saw %d requests", len(hits))
	}
	for _, hit := range hits {
		if got := hit.header.Values("Authorization"); !slices.Equal(got, []string{"Bearer " + localKey}) {
			t.Errorf("%s: Authorization %q", hit.uri, got)
		}
		for name, vs := range hit.header {
			if strings.Contains(strings.Join(vs, " "), testKey) {
				t.Errorf("%s: header %s carries the main key", hit.uri, name)
			}
		}
	}
}

// TestLocalOnlyWithoutLocalKeyRefused pins that without a checked local key a
// local-only request is a 503 that reaches nothing, whatever is missing: the
// main key must never stand in.
func TestLocalOnlyWithoutLocalKeyRefused(t *testing.T) {
	for name, get := range map[string]func() (string, bool){
		"no source":    nil,
		"not ok":       func() (string, bool) { return localKey, false },
		"empty":        func() (string, bool) { return "", true },
		"the main key": func() (string, bool) { return testKey, true },
	} {
		t.Run(name, func(t *testing.T) {
			up := newLocalUpstream(t, nil)
			c := localConfig(t, up.srv, testPolicy)
			c.LocalKey = get
			body := &countingBody{r: strings.NewReader(chatWith(""))}
			r := httptest.NewRequest("POST", "http://gw.test/v1/chat/completions", body)
			r.Header.Set("Authorization", "Bearer "+localSentinel)
			rec := httptest.NewRecorder()
			New(c).ServeHTTP(rec, r)
			wantGatewayError(t, name, rec, http.StatusServiceUnavailable, modelapi.GatewayErrorObject{
				Message: modelapi.MsgLocalKeyUnavailable, Type: modelapi.TypeAPI, Code: modelapi.CodeLocalKeyUnavailable,
			})
			if got := rec.Header().Get("Retry-After"); got != "5" {
				t.Errorf("Retry-After %q", got)
			}
			if body.reads != 0 {
				t.Errorf("the body was read %d times before the refusal", body.reads)
			}
			if n := len(up.seen()); n != 0 {
				t.Errorf("upstream saw %d requests", n)
			}
		})
	}
}

// countingBody counts the reads of a request body.
type countingBody struct {
	r     io.Reader
	reads int
}

func (b *countingBody) Read(p []byte) (int, error) { b.reads++; return b.r.Read(p) }

// TestLocalOnlyKeyLostWhileReceiving pins that a key that stops passing while
// the body arrives refuses the request.
func TestLocalOnlyKeyLostWhileReceiving(t *testing.T) {
	up := newLocalUpstream(t, nil)
	c := localConfig(t, up.srv, testPolicy)
	asked := 0
	c.LocalKey = func() (string, bool) { asked++; return localKey, asked == 1 }
	rec := gwRequest{body: chatWith("")}.send(New(c), localSentinel)
	if rec.Code != http.StatusServiceUnavailable || errorCode(t, rec) != modelapi.CodeLocalKeyUnavailable || len(up.seen()) != 0 {
		t.Errorf("%d %s (%d upstream)", rec.Code, rec.Body.String(), len(up.seen()))
	}
}

// TestLocalOnlyModelsListWorksWithoutKey pins that the model list, which sends
// no prompt, is served without the local key.
func TestLocalOnlyModelsListWorksWithoutKey(t *testing.T) {
	up := newLocalUpstream(t, nil)
	c := localConfig(t, up.srv, testPolicy)
	c.LocalKey = nil
	for _, target := range []string{"/v1/models", "/v1/models/" + localModel} {
		rec := gwRequest{method: "GET", target: target}.send(New(c), localSentinel)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), localModel) {
			t.Errorf("%s: %d %s", target, rec.Code, rec.Body.String())
		}
	}
}

// TestOrdinaryTokenStillUsesMainKey pins that the local key is for local-only
// tokens alone.
func TestOrdinaryTokenStillUsesMainKey(t *testing.T) {
	up := newLocalUpstream(t, nil)
	if rec := (gwRequest{body: chatWith("")}).send(New(localConfig(t, up.srv, testPolicy)), tokenSentinel); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	hits := up.seen()
	if len(hits) != 1 || hits[0].header.Get("Authorization") != "Bearer "+testKey {
		t.Fatalf("hits %+v", hits)
	}
}
