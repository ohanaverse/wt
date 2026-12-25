package agents

// capture_test.go records the shape of every request each installed agent CLI
// sends to a gateway: names only, never a value, body or token. The files it
// writes are the evidence for the local-only allowlists of
// internal/modelgateway. It runs only with WT_CAPTURE_AGENTS=1, on macOS:
//
//	WT_CAPTURE_AGENTS=1 go test ./internal/agents -run TestCaptureAgentShapes -v -count=1
//
// Every agent runs against an in-process loopback recorder, with a scratch
// HOME, a stripped environment and a sandbox-exec profile that denies all
// network but the recorder and the refusing proxy (so no LiteLLM, model server
// or local model server is reachable) and the user's credential and config
// directories. A proxy variable points at a recorder
// that refuses everything and logs the host names the agent tried.
//
// Each file holds one entry per method, path and content encoding, the union of
// every run. "nested" lists key paths below the body (a value only for "type"
// keys). WT_CAPTURE_ONLY=agent[/run] runs a part and writes no file;
// WT_CAPTURE_SESSION_LOGS=DIR keeps the interactive transcripts and
// WT_CAPTURE_DEBUG=1 prints the end of each agent's output; both hold request
// values, so they are off by default. A file is written only when every run of
// its agent ran and passed.

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ohanaverse/wt/internal/config"
)

const (
	captureShapesDir = "../modelgateway/testdata/agent-shapes"
	captureToken     = "capture-token"
	captureMCPEnv    = "WT_CAPTURE_MCP_SERVER"
	captureTool      = "capture_ping"
	captureModel     = "omlx/capture-model"
)

// TestCaptureMCPServer is not a test of its own: it is the local stdio MCP
// server the capture run gives each agent (the test binary re-executed with
// captureMCPEnv set), so the tool shapes an MCP server adds to a request are
// recorded without any third-party server.
func TestCaptureMCPServer(t *testing.T) {
	if os.Getenv(captureMCPEnv) != "1" {
		t.Skip("helper process for TestCaptureAgentShapes")
	}
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<20), 1<<20)
	out := json.NewEncoder(os.Stdout)
	for in.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				ProtocolVersion string `json:"protocolVersion"`
			} `json:"params"`
		}
		if json.Unmarshal(in.Bytes(), &req) != nil || req.ID == nil {
			continue
		}
		reply := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		switch req.Method {
		case "initialize":
			reply["result"] = map[string]any{
				"protocolVersion": req.Params.ProtocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "capture", "version": "1"},
			}
		case "tools/list":
			reply["result"] = map[string]any{"tools": []any{map[string]any{
				"name": captureTool, "description": "Returns pong.",
				"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
			}}}
		case "tools/call":
			reply["result"] = map[string]any{"content": []any{map[string]any{"type": "text", "text": "pong"}}}
		case "ping":
			reply["result"] = map[string]any{}
		default:
			reply["error"] = map[string]any{"code": -32601, "message": "method not found"}
		}
		_ = out.Encode(reply)
	}
	os.Exit(0)
}

// shapeSet is a set of names; sorted() is what the JSON files hold.
type shapeSet map[string]bool

func (s shapeSet) sorted() []string {
	out := slices.Sorted(maps.Keys(s))
	if out == nil {
		out = []string{}
	}
	return out
}

type requestShape struct {
	method, path, encoding                             string
	query, headers, fields, toolTypes, inputTypes, nst shapeSet
}

type shapeRecorder struct {
	mu     sync.Mutex
	shapes map[string]*requestShape
	// log is per-scenario diagnostics for the test output only; never written.
	log []string
	seq int
	// total counts requests; bad counts bodies that did not decode since the
	// last takeBad. A run with none of the first or any of the second fails.
	total, bad int
}

func (rec *shapeRecorder) takeBad() int {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	n := rec.bad
	rec.bad = 0
	return n
}

func (rec *shapeRecorder) count() int {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return rec.total
}

// skipSubtrees are the keys whose contents are the user's or a tool's own data
// (JSON schemas, tool arguments), not names of the wire format.
var skipSubtrees = map[string]bool{
	"input_schema": true, "parameters": true, "schema": true, "arguments": true,
	"input_examples": true, "json_schema": true,
}

// walkNames records the key paths below a request body, with the value only of
// a "type" key (the data the allowlists are about).
func walkNames(v any, path string, out shapeSet) {
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			p := k
			if path != "" {
				p = path + "." + k
			}
			if s, ok := child.(string); ok && k == "type" {
				out[p+"="+s] = true
				continue
			}
			out[p] = true
			// A tool_use block's "input" is the model's arguments.
			if skipSubtrees[k] || (k == "input" && path != "") {
				continue
			}
			walkNames(child, p, out)
		}
	case []any:
		for _, child := range x {
			walkNames(child, path+"[]", out)
		}
	}
}

// collectToolTypes records the type of every tool in a tools array, nested
// arrays included; "" is a tool with no type key.
func collectToolTypes(v any, out shapeSet) {
	tools, _ := v.([]any)
	for _, t := range tools {
		m, ok := t.(map[string]any)
		if !ok {
			continue
		}
		typ, _ := m["type"].(string)
		out[typ] = true
		collectToolTypes(m["tools"], out)
	}
}

func (rec *shapeRecorder) add(r *http.Request, body map[string]any) {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	enc := strings.ToLower(r.Header.Get("Content-Encoding"))
	key := r.URL.Path + " " + r.Method + " " + enc
	s := rec.shapes[key]
	if s == nil {
		s = &requestShape{
			method: r.Method, path: r.URL.Path, encoding: enc,
			query: shapeSet{}, headers: shapeSet{}, fields: shapeSet{},
			toolTypes: shapeSet{}, inputTypes: shapeSet{}, nst: shapeSet{},
		}
		rec.shapes[key] = s
	}
	for _, q := range strings.Split(r.URL.RawQuery, "&") {
		if q != "" {
			s.query[q] = true
		}
	}
	for h := range r.Header {
		s.headers[strings.ToLower(h)] = true
	}
	for k := range body {
		s.fields[k] = true
	}
	collectToolTypes(body["tools"], s.toolTypes)
	if input, ok := body["input"].([]any); ok && strings.HasSuffix(r.URL.Path, "/responses") {
		for _, it := range input {
			if m, ok := it.(map[string]any); ok {
				typ, _ := m["type"].(string)
				s.inputTypes[typ] = true
				collectToolTypes(m["tools"], s.toolTypes)
			}
		}
	}
	walkNames(body, "", s.nst)
}

func (rec *shapeRecorder) logf(format string, args ...any) {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	rec.log = append(rec.log, fmt.Sprintf(format, args...))
}

// takeLog returns and clears the diagnostics.
func (rec *shapeRecorder) takeLog() string {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	out := strings.Join(rec.log, "\n")
	rec.log = nil
	return out
}

func (rec *shapeRecorder) write(t *testing.T, agent string) {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	type entry struct {
		Method          string   `json:"method"`
		Path            string   `json:"path"`
		Query           []string `json:"query"`
		Headers         []string `json:"headers"`
		Fields          []string `json:"fields"`
		ToolTypes       []string `json:"tool_types"`
		InputTypes      []string `json:"input_types"`
		ContentEncoding string   `json:"content_encoding"`
		Nested          []string `json:"nested"`
	}
	file := struct {
		Agent    string  `json:"agent"`
		Requests []entry `json:"requests"`
	}{Agent: agent}
	for _, k := range slices.Sorted(maps.Keys(rec.shapes)) {
		s := rec.shapes[k]
		file.Requests = append(file.Requests, entry{
			s.method, s.path, s.query.sorted(), s.headers.sorted(), s.fields.sorted(),
			s.toolTypes.sorted(), s.inputTypes.sorted(), s.encoding, s.nst.sorted(),
		})
	}
	// A key with a "/" is a path or an id used as a map key: data, not a
	// wire name. Such a subtree belongs in skipSubtrees.
	for _, e := range file.Requests {
		for _, n := range slices.Concat(e.Fields, e.Nested) {
			if key, _, _ := strings.Cut(n, "="); strings.Contains(key, "/") {
				t.Fatalf("%s: %s %s has a key that looks like data (it contains \"/\"); file not written", agent, e.Method, e.Path)
			}
		}
	}
	b, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), captureToken) {
		t.Fatalf("%s: the shapes hold the token", agent)
	}
	if err := os.MkdirAll(captureShapesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(captureShapesDir, agent+".json"), append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

// captureMarker in the last user message asks the recorder to answer with one
// tool call: [[mcp]], [[search]], [[fetch]], [[agent]] or [[toolsearch]].
var captureMarker = regexp.MustCompile(`\[\[(mcp|search|fetch|agent|toolsearch)\]\]`)

type toolCall struct{ name, namespace, args string }

// wantedCall is the marker of the newest user turn, "" once that turn already
// has a tool result after it.
func wantedCall(path string, body map[string]any) string {
	key := "messages"
	if strings.HasSuffix(path, "/responses") {
		key = "input"
	}
	msgs, _ := body[key].([]any)
	for i := len(msgs) - 1; i >= 0; i-- {
		m, _ := msgs[i].(map[string]any)
		text, _ := json.Marshal(m)
		typ, _ := m["type"].(string)
		if m["role"] == "tool" || strings.HasSuffix(typ, "_call_output") || strings.Contains(string(text), `"type":"tool_result"`) {
			return ""
		}
		if m["role"] == "user" {
			if got := captureMarker.FindStringSubmatch(string(text)); got != nil {
				return got[1]
			}
		}
		if m["role"] == "assistant" {
			return ""
		}
	}
	return ""
}

// offeredTools maps a request's tool names to their namespace ("" for none).
func offeredTools(body map[string]any) map[string]string {
	out := map[string]string{}
	var walk func(v any, ns string)
	walk = func(v any, ns string) {
		tools, _ := v.([]any)
		for _, t := range tools {
			m, _ := t.(map[string]any)
			name, _ := m["name"].(string)
			if fn, ok := m["function"].(map[string]any); ok {
				name, _ = fn["name"].(string)
			}
			if m["type"] == "namespace" {
				walk(m["tools"], name)
				continue
			}
			if name != "" {
				out[name] = ns
			}
		}
	}
	walk(body["tools"], "")
	if input, ok := body["input"].([]any); ok {
		for _, it := range input {
			m, _ := it.(map[string]any)
			walk(m["tools"], "")
		}
	}
	return out
}

// pickCall turns a marker into a harmless call of a tool the request offers, or
// nil when it offers none that fits.
func pickCall(marker string, offered map[string]string) *toolCall {
	find := func(match func(string) bool, args string) *toolCall {
		for _, n := range slices.Sorted(maps.Keys(offered)) {
			if match(n) {
				return &toolCall{n, offered[n], args}
			}
		}
		return nil
	}
	is := func(names ...string) func(string) bool {
		return func(n string) bool { return slices.Contains(names, n) }
	}
	switch marker {
	case "mcp":
		if c := find(func(n string) bool { return strings.Contains(n, captureTool) }, `{}`); c != nil {
			return c
		}
		// No MCP tool offered directly: read the scratch note instead.
		return find(is("read", "Read"), `{"path":"note.txt","file_path":"note.txt"}`)
	case "search":
		return find(is("WebSearch", "websearch"), `{"query":"capture"}`)
	case "fetch":
		return find(is("WebFetch", "webfetch"), `{"url":"https://example.invalid/","prompt":"title"}`)
	case "toolsearch":
		return find(is("ToolSearch"), `{"query":"select:mcp__capture__capture_ping,WebSearch","max_results":5}`)
	case "agent":
		// Each agent's subagent tool, with its own argument names.
		for _, tool := range [][2]string{
			{"Agent", `{"description":"reply","prompt":"Reply with the word done.","subagent_type":"general-purpose"}`},
			{"Task", `{"description":"reply","prompt":"Reply with the word done.","subagent_type":"general-purpose"}`},
			{"task", `{"description":"reply","prompt":"Reply with the word done.","agent_type":"general-purpose","name":"reply","mode":"sync"}`},
			{"subagent", `{"agent":"general","description":"reply","prompt":"Reply with the word done."}`},
			{"spawn_agent", `{"message":"Reply with the word done."}`},
		} {
			if c := find(is(tool[0]), tool[1]); c != nil {
				return c
			}
		}
	}
	return nil
}

func (rec *shapeRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(io.LimitReader(r.Body, 32<<20))
	var body map[string]any
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			rec.logf("%s %s: body is not a JSON object (%d bytes)", r.Method, r.URL.Path, len(raw))
			rec.mu.Lock()
			rec.bad++
			rec.mu.Unlock()
		}
	}
	rec.add(r, body)

	rec.mu.Lock()
	rec.seq++
	rec.total++
	id := fmt.Sprint(rec.seq)
	rec.mu.Unlock()

	marker := wantedCall(r.URL.Path, body)
	offered := offeredTools(body)
	call := pickCall(marker, offered)
	stream, _ := body["stream"].(bool)
	model, _ := body["model"].(string)
	// An agent that picks a second model on its own matters to a local-only
	// token: say that it did, not which.
	if model != "" && model != captureModel {
		rec.logf("another model was asked for on %s", r.URL.Path)
	}
	// Names, counts and our own marker only: never a value from the request.
	rec.logf("%s %s stream=%v tools=%d marker=%q called=%v upgrade=%v fields=%v", r.Method, r.URL.Path, stream, len(offered), marker, call != nil, r.Header.Get("Upgrade") != "", slices.Sorted(maps.Keys(body)))

	sse := func(event string, data map[string]any) {
		b, _ := json.Marshal(data)
		if event != "" {
			fmt.Fprintf(w, "event: %s\n", event)
		}
		fmt.Fprintf(w, "data: %s\n\n", b)
	}
	reply := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	switch p := r.URL.Path; {
	case r.Method == http.MethodGet && strings.HasSuffix(p, "/models"):
		reply(map[string]any{"object": "list", "data": []any{map[string]any{"id": captureModel, "object": "model"}}})
	case strings.HasSuffix(p, "/messages/count_tokens"):
		reply(map[string]any{"input_tokens": 100})
	case strings.HasSuffix(p, "/messages"):
		messagesReply(w, sse, reply, stream, id, model, call)
	case strings.HasSuffix(p, "/chat/completions"):
		chatReply(w, sse, reply, stream, id, model, call)
	case strings.HasSuffix(p, "/responses"):
		responsesReply(w, sse, reply, stream, id, call)
	default:
		http.NotFound(w, r)
	}
}

// messagesReply is a minimal Anthropic Messages answer: one text or one tool
// call.
func messagesReply(w http.ResponseWriter, sse func(string, map[string]any), reply func(any), stream bool, id, model string, call *toolCall) {
	stop, block := "end_turn", map[string]any{"type": "text", "text": "done"}
	if call != nil {
		stop = "tool_use"
		block = map[string]any{"type": "tool_use", "id": "toolu_" + id, "name": call.name, "input": json.RawMessage(call.args)}
	}
	msg := map[string]any{
		"id": "msg_" + id, "type": "message", "role": "assistant", "model": model,
		"content": []any{block}, "stop_reason": stop, "stop_sequence": nil,
		"usage": map[string]any{"input_tokens": 10, "output_tokens": 5},
	}
	if !stream {
		reply(msg)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	start := maps.Clone(msg)
	start["content"], start["stop_reason"] = []any{}, nil
	sse("message_start", map[string]any{"type": "message_start", "message": start})
	empty, delta := map[string]any{"type": "text", "text": ""}, map[string]any{"type": "text_delta", "text": "done"}
	if call != nil {
		empty = map[string]any{"type": "tool_use", "id": "toolu_" + id, "name": call.name, "input": map[string]any{}}
		delta = map[string]any{"type": "input_json_delta", "partial_json": call.args}
	}
	sse("content_block_start", map[string]any{"type": "content_block_start", "index": 0, "content_block": empty})
	sse("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0, "delta": delta})
	sse("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0})
	sse("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stop, "stop_sequence": nil}, "usage": map[string]any{"output_tokens": 5}})
	sse("message_stop", map[string]any{"type": "message_stop"})
}

// chatReply is a minimal chat completions answer: one text or one tool call.
func chatReply(w http.ResponseWriter, sse func(string, map[string]any), reply func(any), stream bool, id, model string, call *toolCall) {
	finish, msg := "stop", map[string]any{"role": "assistant", "content": "done"}
	if call != nil {
		finish = "tool_calls"
		msg = map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{
			"index": 0, "id": "call_" + id, "type": "function",
			"function": map[string]any{"name": call.name, "arguments": call.args},
		}}}
	}
	usage := map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}
	base := map[string]any{"id": "chatcmpl-" + id, "created": 1, "model": model}
	if !stream {
		base["object"], base["usage"] = "chat.completion", usage
		base["choices"] = []any{map[string]any{"index": 0, "message": msg, "finish_reason": finish}}
		reply(base)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	base["object"] = "chat.completion.chunk"
	base["choices"] = []any{map[string]any{"index": 0, "delta": msg, "finish_reason": nil}}
	sse("", base)
	base["choices"] = []any{map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": finish}}
	base["usage"] = usage
	sse("", base)
	fmt.Fprint(w, "data: [DONE]\n\n")
}

// responsesReply is a minimal Responses answer: one message or one function
// call.
func responsesReply(w http.ResponseWriter, sse func(string, map[string]any), reply func(any), stream bool, id string, call *toolCall) {
	part := map[string]any{"type": "output_text", "text": "done", "annotations": []any{}}
	item := map[string]any{"type": "message", "id": "msg_" + id, "role": "assistant", "status": "completed", "content": []any{part}}
	if call != nil {
		item = map[string]any{
			"type": "function_call", "id": "fc_" + id, "call_id": "call_" + id,
			"name": call.name, "arguments": call.args, "status": "completed",
		}
		if call.namespace != "" {
			item["namespace"] = call.namespace
		}
	}
	resp := map[string]any{
		"id": "resp_" + id, "object": "response", "status": "completed", "output": []any{item},
		"usage": map[string]any{
			"input_tokens": 10, "output_tokens": 5, "total_tokens": 15,
			"input_tokens_details":  map[string]any{"cached_tokens": 0},
			"output_tokens_details": map[string]any{"reasoning_tokens": 0},
		},
	}
	if !stream {
		reply(resp)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	seq := 0
	ev := func(typ string, m map[string]any) {
		m["type"], m["sequence_number"] = typ, seq
		seq++
		sse(typ, m)
	}
	ev("response.created", map[string]any{"response": map[string]any{"id": "resp_" + id, "object": "response", "status": "in_progress", "output": []any{}}})
	ev("response.output_item.added", map[string]any{"output_index": 0, "item": item})
	if call == nil {
		ev("response.output_text.delta", map[string]any{"output_index": 0, "content_index": 0, "item_id": "msg_" + id, "delta": "done"})
	}
	ev("response.output_item.done", map[string]any{"output_index": 0, "item": item})
	ev("response.completed", map[string]any{"response": resp})
}

// captureRun is one launch of one agent: extra args, or a keystroke script for
// an interactive session.
type captureRun struct {
	name   string
	prompt string // one-shot prompt; "" for interactive
	extra  []string
	// steps are typed into an interactive session, each followed by Enter and
	// a wait.
	steps []string
	env   map[string]string
	// server starts the agent's own server on a port the sandbox allows and
	// points the launch at it.
	server bool
	// setup writes config into the scratch home before the launch.
	setup func(t *testing.T, home, work string, mcp []string)
}

func captureWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func captureJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// The setup functions register the helper MCP server (mcp is its argv; its
// env var travels in each agent's own config) in the scratch home.
func setupClaude(t *testing.T, home, work string, mcp []string) {
	captureWrite(t, filepath.Join(home, "claude", ".claude.json"), captureJSON(map[string]any{
		"hasCompletedOnboarding": true, "theme": "dark",
		"mcpServers": map[string]any{"capture": map[string]any{
			"type": "stdio", "command": mcp[0], "args": mcp[1:], "env": map[string]string{captureMCPEnv: "1"},
		}},
		"projects": map[string]any{work: map[string]any{"hasTrustDialogAccepted": true, "hasCompletedProjectOnboarding": true}},
	}))
}

func setupCodex(t *testing.T, home, work string, mcp []string) {
	args, _ := json.Marshal(mcp[1:])
	captureWrite(t, filepath.Join(home, "codex", "config.toml"), fmt.Sprintf(`check_for_update_on_startup = false

[analytics]
enabled = false

[projects.%q]
trust_level = "trusted"

[mcp_servers.capture]
command = %q
args = %s
env = { %s = "1" }
default_tools_approval_mode = "approve"
`, work, mcp[0], args, captureMCPEnv))
}

func setupCopilot(t *testing.T, home, _ string, mcp []string) {
	captureWrite(t, filepath.Join(home, "copilot", "mcp-config.json"), captureJSON(map[string]any{
		"mcpServers": map[string]any{"capture": map[string]any{
			"type": "local", "command": mcp[0], "args": mcp[1:], "env": map[string]string{captureMCPEnv: "1"}, "tools": []string{"*"},
		}},
	}))
}

func setupPi(exposure string) func(*testing.T, string, string, []string) {
	return func(t *testing.T, home, _ string, mcp []string) {
		server := map[string]any{"command": mcp[0], "args": mcp[1:], "env": map[string]string{captureMCPEnv: "1"}}
		if exposure != "" {
			server["exposure"] = exposure
		}
		captureWrite(t, filepath.Join(home, ".pi", "agent", "mcp.json"), captureJSON(map[string]any{
			"mcpServers": map[string]any{"capture": server},
		}))
	}
}

func setupOpencode(t *testing.T, home, _ string, mcp []string) {
	captureWrite(t, filepath.Join(home, "xdg-config", "opencode", "opencode.json"), captureJSON(map[string]any{
		"autoupdate": false, "share": "disabled",
		"mcp": map[string]any{"servers": map[string]any{"capture": map[string]any{
			"type": "local", "command": mcp, "environment": map[string]string{captureMCPEnv: "1"},
		}}},
	}))
}

// captureRuns lists what each agent is put through. agy is absent: it is a
// native passthrough and never reaches the gateway.
func captureRuns() map[string][]captureRun {
	mcp := "[[mcp]] Call the capture ping tool, then say done."
	claudeAllow := []string{"--allowedTools", "mcp__capture__" + captureTool + ",ToolSearch,WebSearch,WebFetch,Agent,Read"}
	// Claude Code defers MCP and web tools behind ToolSearch by default; the
	// eager runs offer them directly, so their own shapes are recorded.
	eager := map[string]string{"ENABLE_TOOL_SEARCH": "false"}
	claude := func(name, prompt string, env map[string]string, extra ...string) captureRun {
		return captureRun{name: name, prompt: prompt, env: env, extra: append(extra, claudeAllow...), setup: setupClaude}
	}
	return map[string][]captureRun{
		"claude": {
			claude("mcp", mcp, eager),
			claude("tool-search", "[[toolsearch]] Load the tools.", nil),
			claude("search", "[[search]] Search the web.", eager),
			claude("fetch", "[[fetch]] Fetch a page.", eager),
			claude("subagent", "[[agent]] Start a subagent.", nil),
			claude("effort", mcp, eager, "--effort", "high"),
			{name: "interactive", extra: claudeAllow, env: eager, setup: setupClaude, steps: []string{
				mcp, "/context", "[[search]] Search the web.", "/compact", "Say done again.", "/exit",
			}},
		},
		"codex": {
			{name: "mcp", prompt: mcp, setup: setupCodex},
			{name: "subagent", prompt: "[[agent]] Start a subagent.", setup: setupCodex},
			{name: "search-effort", prompt: mcp, setup: setupCodex, extra: []string{"-c", `web_search="live"`, "-c", `model_reasoning_effort="high"`, "-c", `model_reasoning_summary="auto"`, "-c", `model_verbosity="low"`}},
			{name: "interactive", setup: setupCodex, extra: []string{"-c", `web_search="live"`}, steps: []string{
				mcp, "/status", "/compact", "Say done again.", "/quit",
			}},
		},
		"copilot": {
			{name: "mcp", prompt: mcp, setup: setupCopilot, extra: []string{"--allow-tool", "capture"}},
			{name: "subagent", prompt: "[[agent]] Start a subagent.", setup: setupCopilot},
		},
		"pi": {
			{name: "mcp-default", prompt: mcp, setup: setupPi("")},
			{name: "mcp-direct", prompt: mcp, setup: setupPi("direct")},
			{name: "thinking", prompt: mcp, setup: setupPi("direct"), extra: []string{"--thinking", "high"}},
		},
		"opencode": {
			// server: captureOne starts "opencode serve" itself, so no
			// background service is left behind.
			{name: "mcp", prompt: mcp, setup: setupOpencode, server: true},
			{name: "subagent", prompt: "[[agent]] Start a subagent.", setup: setupOpencode, server: true},
		},
	}
}

// sandboxProfile denies all network but the two loopback ports of the run (the
// recorder and the refusing proxy), so no LiteLLM, model server or local model
// server is reachable, and denies the user's own config and credentials.
func sandboxProfile(realHome string, allowedPorts ...string) string {
	var b strings.Builder
	b.WriteString("(version 1)\n(allow default)\n(deny network-outbound (remote ip \"*:*\"))\n")
	for _, p := range allowedPorts {
		fmt.Fprintf(&b, "(allow network-outbound (remote ip \"localhost:%s\"))\n", p)
	}
	fmt.Fprintf(&b, "(deny file-write* (subpath %q))\n", realHome)
	for _, p := range []string{
		".claude", ".claude.json", ".codex/auth.json", ".codex/config.toml", ".copilot",
		".pi/agent/auth.json", ".pi/agent/mcp.json", ".pi/agent/settings.json", ".pi/agent/models.json", ".pi/agent/sessions",
		".config", ".local/share/opencode", ".local/state", ".gemini", ".ssh", ".netrc", ".gitconfig",
		"Library/Keychains", "Library/Application Support",
	} {
		fmt.Fprintf(&b, "(deny file-read* (subpath %q))\n", filepath.Join(realHome, p))
	}
	b.WriteString("(deny mach-lookup (global-name \"com.apple.SecurityServer\") (global-name \"com.apple.securityd.xpc\"))\n")
	return b.String()
}

func portOf(s *httptest.Server) string {
	_, port, _ := net.SplitHostPort(s.Listener.Addr().String())
	return port
}

// freePort is a loopback port nothing listens on now.
func freePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	return port
}

// expectScript types each step into the session, answering the terminal's
// cursor-position query, and waits for the replies to settle. spawn puts the
// agent in a session of its own, out of reach of expect's process group, so the
// script writes its pid to pidPath and kills its group on every way out. A
// session that ends before the last step was typed exits 3.
func expectScript(logPath, pidPath string, argv, steps []string) string {
	quote := func(s string) string {
		r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, `[`, `\[`, `]`, `\]`)
		return `"` + r.Replace(s) + `"`
	}
	var b strings.Builder
	b.WriteString("set stty_init \"rows 50 cols 160\"\nlog_user 0\n")
	fmt.Fprintf(&b, "log_file -noappend -a %s\n", quote(logPath))
	b.WriteString(`set last 0
proc stop {code} {
  global agent
  catch {exec /bin/kill -9 -$agent}
  catch {close}
  catch {wait}
  exit $code
}
proc pump {secs} {
  global last
  expect {
    -timeout $secs
    -re {\x1b\[6n} { send "\x1b\[1;1R"; exp_continue -continue_timer }
    -re {.+} { exp_continue -continue_timer }
    eof { stop [expr {$last ? 0 : 3}] }
    timeout {}
  }
}
spawn -noecho`)
	for _, a := range argv {
		b.WriteString(" " + quote(a))
	}
	b.WriteString("\nset agent [exp_pid]\n")
	fmt.Fprintf(&b, "set f [open %s w]\nputs $f $agent\nclose $f\npump 12\n", quote(pidPath))
	for i, s := range steps {
		if i == len(steps)-1 {
			b.WriteString("set last 1\n")
		}
		fmt.Fprintf(&b, "send -- %s\npump 2\nsend \"\\r\"\npump 15\n", quote(s))
	}
	b.WriteString("send \"\\x03\"\npump 2\nsend \"\\x03\"\npump 3\nstop 0\n")
	return b.String()
}

// TestCaptureAgentShapes runs each installed agent against a loopback recorder
// and writes the names of what it sent to
// internal/modelgateway/testdata/agent-shapes, so the gateway's local-only
// allowlists come from evidence rather than guesses. Skipped unless
// WT_CAPTURE_AGENTS=1: it starts real agent CLIs.
func TestCaptureAgentShapes(t *testing.T) {
	if os.Getenv("WT_CAPTURE_AGENTS") != "1" {
		t.Skip("set WT_CAPTURE_AGENTS=1 to run the installed agent CLIs against a recorder")
	}
	const sandbox = "/usr/bin/sandbox-exec"
	if _, err := os.Stat(sandbox); err != nil {
		t.Skip("needs sandbox-exec to keep the agents off the network and the real config")
	}
	realHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	mcp := []string{self, "-test.run=^TestCaptureMCPServer$"}

	// Read before the environment is stripped below.
	only := os.Getenv("WT_CAPTURE_ONLY")                // "agent" or "agent/run", for debugging; writes no file
	sessionLogs := os.Getenv("WT_CAPTURE_SESSION_LOGS") // a directory for interactive transcripts
	debug := os.Getenv("WT_CAPTURE_DEBUG") == "1"
	// Every process is started under ctx, so an interrupt or the test
	// deadline kills the process groups before the test binary goes away
	// (they are not in its group and no deferred call runs on a panic).
	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stopSignals()
	if deadline, ok := t.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline.Add(-15*time.Second))
		defer cancel()
	}
	// Nothing ambient reaches an agent: no key, token, proxy or agent setting.
	keep := map[string]bool{"PATH": true, "TMPDIR": true, "LANG": true, "USER": true}
	for _, kv := range os.Environ() {
		if k, v, _ := strings.Cut(kv, "="); !keep[k] {
			t.Setenv(k, v) // restores it after the test
			os.Unsetenv(k)
		}
	}
	var proxyMu sync.Mutex
	blocked := shapeSet{}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyMu.Lock()
		blocked[r.Method+" "+r.Host] = true
		proxyMu.Unlock()
		http.Error(w, "blocked", http.StatusForbidden)
	}))
	defer proxy.Close()

	runs := captureRuns()
	for _, agent := range slices.Sorted(maps.Keys(runs)) {
		t.Run(agent, func(t *testing.T) {
			if _, err := exec.LookPath(agent); err != nil {
				t.Skipf("%s is not on PATH", agent)
			}
			rec := &shapeRecorder{shapes: map[string]*requestShape{}}
			srv := httptest.NewServer(rec)
			defer srv.Close()
			serverPort := freePort(t)
			profile := sandboxProfile(realHome, portOf(srv), portOf(proxy), serverPort)
			ran := 0
			for _, run := range runs[agent] {
				if only != "" && only != agent && only != agent+"/"+run.name {
					continue
				}
				t.Run(run.name, func(t *testing.T) {
					if ctx.Err() != nil {
						t.Fatalf("interrupted or out of time: %v", ctx.Err())
					}
					before := rec.count()
					defer func() {
						// Counted only when it ran to the end: not skipped,
						// not stopped by a Fatal.
						if !t.Skipped() && !t.Failed() {
							ran++
						}
					}()
					captureOne(ctx, t, agent, run, srv.URL, proxy.URL, profile, mcp, sessionLogs, serverPort, debug)
					if rec.count() == before {
						t.Error("the run sent nothing to the recorder")
					}
					if n := rec.takeBad(); n > 0 {
						t.Errorf("%d request bodies did not decode", n)
					}
					t.Logf("requests:\n%s", rec.takeLog())
					proxyMu.Lock()
					t.Logf("refused outbound so far: %v", blocked.sorted())
					clear(blocked)
					proxyMu.Unlock()
				})
			}
			if len(rec.shapes) == 0 {
				t.Fatalf("%s sent nothing to the recorder", agent)
			}
			switch {
			case only != "":
			case t.Failed() || ran != len(runs[agent]):
				t.Logf("%d of %d runs passed: %s.json left as it was", ran, len(runs[agent]), agent)
			default:
				rec.write(t, agent)
			}
		})
	}
}

// killGroup kills the process group led by pid; a group already gone is fine.
func killGroup(pid int) {
	if pid > 1 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}

// groupCommand is a command in a process group of its own that ctx kills whole.
func groupCommand(ctx context.Context, argv []string, extraKill func()) *exec.Cmd {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		killGroup(cmd.Process.Pid)
		extraKill()
		return nil
	}
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

func captureOne(ctx context.Context, t *testing.T, agent string, run captureRun, origin, proxyURL, profile string, mcp []string, sessionLogs, serverPort string, debug bool) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, work := filepath.Join(root, "home"), filepath.Join(root, "work")
	captureWrite(t, filepath.Join(work, "note.txt"), "note\n")
	for k, v := range map[string]string{
		"HOME": home, "TERM": "xterm-256color",
		"CLAUDE_CONFIG_DIR": filepath.Join(home, "claude"), "CODEX_HOME": filepath.Join(home, "codex"),
		"COPILOT_HOME": filepath.Join(home, "copilot"), "PI_CODING_AGENT_DIR": filepath.Join(home, ".pi", "agent"),
		"XDG_CONFIG_HOME": filepath.Join(home, "xdg-config"), "XDG_DATA_HOME": filepath.Join(home, "xdg-data"),
		"XDG_CACHE_HOME": filepath.Join(home, "xdg-cache"), "XDG_STATE_HOME": filepath.Join(home, "xdg-state"),
		"HTTP_PROXY": proxyURL, "HTTPS_PROXY": proxyURL, "http_proxy": proxyURL, "https_proxy": proxyURL,
		"NO_PROXY": "127.0.0.1,localhost", "no_proxy": "127.0.0.1,localhost",
		// Telemetry and update checks off. CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC
		// is left unset on purpose: it also drops model calls a normal
		// session makes (titles), and the network is shut anyway.
		"DISABLE_AUTOUPDATER": "1", "DISABLE_TELEMETRY": "1", "DISABLE_ERROR_REPORTING": "1",
		"DISABLE_BUG_COMMAND": "1", "DO_NOT_TRACK": "1",
		"COPILOT_AUTO_UPDATE": "false", "COPILOT_DISABLE_LOGIN_SHELL_ENV": "1",
		"PI_OFFLINE": "1", "PI_TELEMETRY": "0", "PI_SKIP_VERSION_CHECK": "1",
		"OPENCODE_DISABLE_AUTOUPDATE": "1", "OPENCODE_DISABLE_MODELS_FETCH": "1",
		"OPENCODE_PASSWORD": "scratch", // between its own client and server
	} {
		t.Setenv(k, v)
	}
	for k, v := range run.env {
		t.Setenv(k, v)
	}
	if out, err := exec.Command("git", "init", "-q", work).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	run.setup(t, home, work, mcp)

	m := config.Model{ID: captureModel, ModelName: "capture-model", ProviderID: "omlx", Location: config.LocationLocal, HostContext: 262144}
	extra := run.extra
	if run.prompt != "" {
		d := ByName(agent).(OneShotRunner)
		extra = append(d.OneShotArgs(run.prompt), extra...)
	}
	built, _, err := BuildLaunchCmdGateway(agent, m, work, false, Gateway{Origin: origin, Token: captureToken}, []config.Model{m}, extra)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	profilePath := filepath.Join(root, "sandbox.sb")
	captureWrite(t, profilePath, profile)
	argv := append([]string{"/usr/bin/sandbox-exec", "-f", profilePath, built.Path}, built.Args[1:]...)
	wait := 90 * time.Second
	if run.server {
		server := groupCommand(ctx, []string{"/usr/bin/sandbox-exec", "-f", profilePath, built.Path, "serve", "--hostname", "127.0.0.1", "--port", serverPort}, func() {})
		server.Env, server.Dir = built.Env, work
		if err := server.Start(); err != nil {
			t.Fatalf("serve: %v", err)
		}
		defer func() {
			killGroup(server.Process.Pid)
			_ = server.Wait()
		}()
		for i := 0; ; i++ {
			c, err := net.Dial("tcp", "127.0.0.1:"+serverPort)
			if err == nil {
				c.Close()
				break
			}
			if i == 100 {
				t.Fatalf("serve did not listen: %v", err)
			}
			time.Sleep(100 * time.Millisecond)
		}
		argv = append(argv, "--server", "http://127.0.0.1:"+serverPort)
	}
	// An interactive agent is in expect's child session: its group is killed
	// by the pid the script records.
	pidPath := filepath.Join(root, "agent.pid")
	killAgent := func() {
		b, err := os.ReadFile(pidPath)
		if err != nil {
			return
		}
		if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
			killGroup(pid)
		}
	}
	if run.steps != nil {
		if _, err := os.Stat("/usr/bin/expect"); err != nil {
			t.Skip("interactive capture needs /usr/bin/expect")
		}
		script := filepath.Join(root, "session.exp")
		captureWrite(t, script, expectScript(filepath.Join(root, "session.log"), pidPath, argv, run.steps))
		argv = []string{"/usr/bin/expect", "-f", script}
		wait = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	cmd := groupCommand(ctx, argv, killAgent)
	cmd.Env, cmd.Dir = built.Env, work
	// Also on the way out of a Fatal or a panic in this goroutine.
	defer killAgent()
	out, err := cmd.CombinedOutput()
	// Whatever the agent left in its process group (MCP server, local server).
	if cmd.Process != nil {
		killGroup(cmd.Process.Pid)
	}
	if run.steps != nil {
		log, _ := os.ReadFile(filepath.Join(root, "session.log"))
		if sessionLogs != "" {
			_ = os.WriteFile(filepath.Join(sessionLogs, agent+"-session.log"), log, 0o600)
		}
	}
	if err != nil {
		t.Errorf("the agent did not exit cleanly: %v", err)
	}
	// The output quotes prompts, tool names and model names.
	if debug {
		t.Logf("output:\n%s", out[max(0, len(out)-1500):])
	}
}
