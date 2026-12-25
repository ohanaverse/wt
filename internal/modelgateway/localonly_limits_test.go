package modelgateway

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ohanaverse/wt/internal/modelapi"
	"github.com/ohanaverse/wt/internal/tokenfile"
)

// memberRefusals are requests whose field, tool or part type is listed but
// which hold a member that is not. The first groups are the ones shown to
// reach the host: vector_store_ids on a tool searches the host's stores with
// their keys, and a schema with enforce_validation or a remote $ref is fetched
// by LiteLLM, loopback and file:// included.
func memberRefusals() []refusal {
	const no, local = http.StatusForbidden, modelapi.CodeLocalOnlyRefused
	paths := map[string]func(string) string{
		"/v1/chat/completions": chatWith, "/v1/messages": messagesWith,
		"/v1/messages/count_tokens": func(x string) string {
			return `{"model":"omlx/a","messages":[{"role":"user","content":"hi"}]` + x + `}`
		},
		"/v1/responses": func(x string) string { return `{"model":"omlx/a","input":"salaries"` + x + `}` },
	}
	var out []refusal
	add := func(path, name, extra string) {
		out = append(out, refusal{path + " " + name, gwRequest{target: path, body: paths[path]("," + extra)}, no, local})
	}
	const chat, msgs, count, resp = "/v1/chat/completions", "/v1/messages", "/v1/messages/count_tokens", "/v1/responses"

	// Vector stores, on every tool type of every wire.
	const vs = `"vector_store_ids":["vs_secret"]`
	chatFn := `{"type":"function","function":{"name":"f","parameters":{"type":"object","properties":{}}}`
	respFn := `{"type":"function","name":"f","parameters":{"type":"object","properties":{}}`
	msgFn := `{"name":"f","input_schema":{"type":"object","properties":{}}`
	add(chat, "function vector store", `"tools":[`+chatFn+`,`+vs+`}]`)
	add(chat, "function body vector store", `"tools":[{"type":"function","function":{"name":"f",`+vs+`}}]`)
	add(resp, "function vector store", `"tools":[`+respFn+`,`+vs+`}]`)
	add(resp, "custom vector store", `"tools":[{"type":"custom","name":"f",`+vs+`}]`)
	add(resp, "web_search vector store", `"tools":[{"type":"web_search",`+vs+`}]`)
	add(resp, "namespace vector store", `"tools":[{"type":"namespace","name":"n",`+vs+`,"tools":[`+respFn+`}]}]`)
	add(resp, "namespace member vector store", `"tools":[{"type":"namespace","name":"n","tools":[`+respFn+`,`+vs+`}]}]`)
	for _, p := range []string{msgs, count} {
		add(p, "tool vector store", `"tools":[`+msgFn+`,`+vs+`}]`)
		add(p, "web_search vector store", `"tools":[{"type":"web_search_20250305","name":"web_search",`+vs+`}]`)
	}

	// Schemas LiteLLM would validate against, and remote references.
	for _, ref := range []string{"http://127.0.0.1:1/remote-schema.json", "file:///etc/hosts", "other.json", ""} {
		enforce := `{"type":"json_object","response_schema":{"$ref":"` + ref + `"},"enforce_validation":true}`
		add(chat, "enforce_validation "+ref, `"response_format":`+enforce)
		add(resp, "enforce_validation "+ref, `"text":{"format":`+enforce+`}`)
		add(msgs, "output_format enforce_validation "+ref, `"output_format":`+enforce)
		add(msgs, "output_config enforce_validation "+ref, `"output_config":{"format":`+enforce+`}`)
		add(count, "output_config enforce_validation "+ref, `"output_config":{"format":`+enforce+`}`)
		for _, kw := range []string{"$ref", "$dynamicRef", "$recursiveRef"} {
			for where, s := range map[string]string{
				"root":   `{"` + kw + `":"` + ref + `"}`,
				"nested": `{"type":"object","properties":{"a":{"anyOf":[{"items":{"` + kw + `":"` + ref + `"}}]}}}`,
				"defs":   `{"$defs":{"a":{"` + kw + `":"` + ref + `"}},"$ref":"#/$defs/a"}`,
			} {
				n := kw + " " + where + " " + ref
				add(chat, "response_format "+n, `"response_format":{"type":"json_schema","json_schema":{"name":"x","schema":`+s+`}}`)
				add(chat, "parameters "+n, `"tools":[{"type":"function","function":{"name":"f","parameters":`+s+`}}]`)
				add(resp, "text.format "+n, `"text":{"format":{"type":"json_schema","name":"x","schema":`+s+`}}`)
				add(resp, "parameters "+n, `"tools":[{"type":"function","name":"f","parameters":`+s+`}]`)
				add(resp, "namespace parameters "+n, `"tools":[{"type":"namespace","name":"n","tools":[{"type":"function","name":"f","parameters":`+s+`}]}]`)
				add(msgs, "output_format "+n, `"output_format":{"type":"json_schema","schema":`+s+`}`)
				add(msgs, "output_config "+n, `"output_config":{"format":{"type":"json_schema","schema":`+s+`}}`)
				add(msgs, "input_schema "+n, `"tools":[{"name":"f","input_schema":`+s+`}]`)
				add(count, "input_schema "+n, `"tools":[{"name":"f","input_schema":`+s+`}]`)
			}
		}
	}

	// A "#" reference beside an id: the id moves the base the reference is
	// resolved against, so it is fetched after all.
	evil := func(id string) string {
		return `{"$ref":"#/x/a","x":{"a":{"allOf":[{` + id + `,"$ref":"#/foo"}]}}}`
	}
	for name, s := range map[string]string{
		"http $id": evil(`"$id":"http://127.0.0.1:1/evil.json"`), "file $id": evil(`"$id":"file:///etc/hosts"`), "relative $id": evil(`"$id":"evil.json"`),
		"draft 4 id":  evil(`"$schema":"http://json-schema.org/draft-04/schema#","id":"http://127.0.0.1:1/evil.json"`),
		"$dynamicRef": `{"$dynamicRef":"#/x","x":{"$id":"http://127.0.0.1:1/e"}}`, "$recursiveRef": `{"$recursiveRef":"#","x":[{"$id":"http://127.0.0.1:1/e"}]}`,
		"in default": `{"$ref":"#/default/a","default":{"a":{"allOf":[{"$id":"http://127.0.0.1:1/e","$ref":"#/foo"}]}}}`,
		"in enum":    `{"$ref":"#/enum/0","enum":[{"allOf":[{"$id":"http://127.0.0.1:1/e","$ref":"#/foo"}]}]}`,
		"id at root": `{"$id":"http://127.0.0.1:1/e","properties":{"a":{"$ref":"#/$defs/a"}}}`,
	} {
		add(chat, "response_format id "+name, `"response_format":{"type":"json_schema","json_schema":{"name":"x","schema":`+s+`}}`)
		add(chat, "parameters id "+name, `"tools":[{"type":"function","function":{"name":"f","parameters":`+s+`}}]`)
		add(resp, "text.format id "+name, `"text":{"format":{"type":"json_schema","name":"x","schema":`+s+`}}`)
		add(msgs, "output_format id "+name, `"output_format":{"type":"json_schema","schema":`+s+`}`)
		add(msgs, "input_schema id "+name, `"tools":[{"name":"f","input_schema":`+s+`}]`)
	}

	// A made-up member, or a structure where a scalar belongs, in every
	// structured field; none may pass unnoticed.
	const x = `"zz":1`
	for path, fields := range map[string][]string{
		chat: {
			`"response_format":{"type":"text",` + x + `}`, `"response_format":{"type":"json_schema","json_schema":{"name":"n",` + x + `}}`, `"response_format":{"type":"brand_new"}`,
			`"stream_options":{"include_usage":true,` + x + `}`, `"stop":[{"a":1}]`, `"stop":{"a":1}`, `"reasoning_effort":{"effort":"high"}`,
			`"tools":[{"type":"function","function":{"name":"f",` + x + `}}]`, `"tools":[{"type":"function","function":"f"}]`,
			`"tools":[` + chatFn + `,"cache_control":{"type":"ephemeral",` + x + `}}]`, `"tools":[{"type":"function","function":{"name":"litellm_code_execution"}}]`,
			`"tool_choice":{"type":"function",` + x + `}`, `"tool_choice":{"type":"function","function":{"name":"f",` + x + `}}`,
			`"user":{"a":1}`, `"seed":[1]`, `"stream":{"a":1}`, `"store":[true]`, `"temperature":{"a":1}`, `"prompt_cache_key":["a"]`, `"verbosity":["a"]`,
		},
		msgs: {
			`"thinking":{"type":"enabled",` + x + `}`, `"output_config":{"effort":"high",` + x + `}`, `"output_format":{"type":"json_schema",` + x + `}`,
			`"cache_control":{"type":"ephemeral",` + x + `}`, `"stop_sequences":[{"a":1}]`, `"tool_choice":{"type":"auto",` + x + `}`,
			`"context_management":{"edits":[{"type":"clear_tool_uses_20250919",` + x + `}]}`, `"context_management":{"edits":[{"type":"clear_thinking_20251015","keep":{"type":"thinking_turns",` + x + `}}]}`,
			`"tools":[{"name":"f",` + x + `}]`, `"tools":[{"type":"web_search_20250305","user_location":{"type":"approximate",` + x + `}}]`, `"tools":[{"name":"litellm_web_search"}]`,
			`"system":[{"type":"text","text":"x",` + x + `}]`, `"service_tier":{"a":1}`, `"top_k":{"a":1}`,
		},
		resp: {
			`"reasoning":{"effort":"high",` + x + `}`, `"text":{` + x + `}`, `"text":{"format":{"type":"text",` + x + `}}`, `"include":[{"a":1}]`, `"include":{"a":1}`,
			`"tools":[{"type":"web_search","filters":{"allowed_domains":["a"],` + x + `}}]`, `"tools":[{"type":"custom","name":"c","format":{"type":"grammar",` + x + `}}]`,
			`"tools":[{"type":"local_shell",` + x + `}]`, `"tools":[{"type":"namespace","name":"n","tools":[{"type":"function","name":"litellm_content_retrieve"}]}]`,
			`"service_tier":["a"]`, `"parallel_tool_calls":{"a":1}`, `"prompt_cache_key":{"a":1}`,
		},
	} {
		for _, f := range fields {
			add(path, f, f)
		}
	}
	for name, body := range map[string]string{
		"chat text part":       `{"model":"omlx/a","messages":[{"role":"user","content":[{"type":"text","text":"x",` + x + `}]}]}`,
		"chat text object":     `{"model":"omlx/a","messages":[{"role":"user","content":[{"type":"text","text":{"a":1}}]}]}`,
		"chat role object":     `{"model":"omlx/a","messages":[{"role":{"a":1},"content":"x"}]}`,
		"tool_calls member":    `{"model":"omlx/a","messages":[{"role":"assistant","tool_calls":[{"id":"c","type":"function",` + x + `}]}]}`,
		"tool_calls function":  `{"model":"omlx/a","messages":[{"role":"assistant","tool_calls":[{"id":"c","type":"function","function":{"name":"f",` + x + `}}]}]}`,
		"tool_calls arguments": `{"model":"omlx/a","messages":[{"role":"assistant","tool_calls":[{"id":"c","type":"function","function":{"name":"f","arguments":{"a":1}}}]}]}`,
		"reasoning_details":    `{"model":"omlx/a","messages":[{"role":"assistant","reasoning_details":[{"type":"t",` + x + `}]}]}`,
	} {
		out = append(out, refusal{name, gwRequest{target: chat, body: body}, no, local})
	}
	for _, b := range []string{
		`{"type":"text","text":"x",` + x + `}`, `{"type":"tool_use","id":"t","name":"n","input":{},` + x + `}`, `{"type":"thinking","thinking":"t",` + x + `}`,
		`{"type":"tool_result","tool_use_id":"t","content":"x",` + x + `}`, `{"type":"text","text":"x","citations":[{"type":"c",` + x + `}]}`,
		`{"type":"web_search_tool_result","tool_use_id":"t","content":[{"type":"web_search_result",` + x + `}]}`, `{"type":"text","text":"x","cache_control":{` + x + `}}`,
	} {
		out = append(out, refusal{"messages block " + b, gwRequest{target: msgs, body: `{"model":"omlx/a","messages":[{"role":"user","content":[` + b + `]}]}`}, no, local})
	}
	for _, b := range []string{`{"type":"image"}`, `{"type":"document","source":null}`, `{"type":"image","source":{"type":"base64","media_type":"image/png"}}`, `{"type":"server_tool_use","id":"s"}`} {
		out = append(out, refusal{"messages block " + b, gwRequest{target: msgs, body: `{"model":"omlx/a","messages":[{"role":"user","content":[` + b + `]}]}`}, no, local})
	}
	for _, b := range []string{`{"type":"image_url"}`, `{"type":"image_url","image_url":{}}`, `{"type":"file","file":{"filename":"x"}}`, `{"type":"input_audio"}`} {
		out = append(out, refusal{"chat part " + b, gwRequest{target: chat, body: `{"model":"omlx/a","messages":[{"role":"user","content":[` + b + `]}]}`}, no, local})
	}
	for _, i := range []string{
		`{"type":"message","role":"user","content":[{"type":"input_file","filename":"x"}]}`, `{"type":"message","role":"user","content":[{"type":"input_image"}]}`,
		`{"type":"function_call","call_id":"c","name":"n","arguments":{"a":1}}`, `{"type":"function_call","call_id":"c","content":"x"}`, `{"type":"message","role":"user","content":[{"type":"input_text","text":"x",` + x + `}]}`,
		`{"type":"local_shell_call","action":{"type":"exec",` + x + `}}`, `{"type":"web_search_call","action":{"type":"search",` + x + `}}`, `{"type":"web_search_call","action":{"type":"search","sources":[{"type":"url",` + x + `}]}}`,
		`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"x","annotations":[{"type":"file_citation","file_id":"f"}]}]}`, `{"type":"reasoning","summary":[{"type":"summary_text",` + x + `}]}`,
	} {
		out = append(out, refusal{"input item " + i, gwRequest{target: resp, body: responsesInput("[" + i + "]")}, no, local})
	}
	return out
}

// TestLocalOnlyMemberRefusals drives every request of memberRefusals: the
// field is listed, what is inside is not. Two such members were shown to read
// the host's documents and fetch URLs from the host, so a listed name alone
// must never let its contents through.
func TestLocalOnlyMemberRefusals(t *testing.T) {
	up := newLocalUpstream(t, nil)
	h := New(localConfig(t, up.srv, testPolicy))
	for _, c := range memberRefusals() {
		rec := c.send(h, localSentinel)
		if rec.Code != c.status || errorCode(t, rec) != c.code {
			t.Errorf("%s: %d %s", c.name, rec.Code, rec.Body.String())
		}
	}
	if n := len(up.seen()); n != 0 {
		t.Errorf("upstream calls %d, want 0", n)
	}
}

// TestLocalOnlyAcceptsSchemas pins the other side: the documented members and
// in-document references pass, a property that is only named $ref or id is no
// reference or id, and
// a tool may be called anything but LiteLLM's own names. Tools' schemas come
// from the user's MCP servers, so refusing plain ones would break agents.
func TestLocalOnlyAcceptsSchemas(t *testing.T) {
	up := newLocalUpstream(t, nil)
	h := New(localConfig(t, up.srv, testPolicy))
	const s = `{"$schema":"http://json-schema.org/draft-07/schema#","type":"object","properties":{"$ref":{"type":"string"},"id":{"type":"string"},"$id":{"$ref":"#/$defs/a"},"vector_store_ids":{"type":"array"},"a":{"$ref":"#/$defs/a"},"b":{"$ref":"#"}},"$defs":{"a":{"pattern":"^a+$"}},"additionalProperties":false}`
	const named = `{"$id":"https://example.com/s","type":"object","properties":{"a":{"type":"string","default":{"id":"x"}}}}`
	for name, q := range map[string]gwRequest{
		"an id and no reference": {body: chatWith(`,"tools":[{"type":"function","function":{"name":"f","parameters":` + named + `}}]`)},
		"chat":                   {body: chatWith(`,"stop":["a","b"],"stream_options":{"include_usage":true},"tool_choice":{"type":"function","function":{"name":"f"}},"response_format":{"type":"json_schema","json_schema":{"name":"x","description":"d","strict":true,"schema":` + s + `}},"tools":[{"type":"function","function":{"name":"f","description":"d","strict":true,"parameters":` + s + `}}]`)},
		"messages": {target: "/v1/messages", body: messagesWith(`,"stop_sequences":["a"],"thinking":{"type":"enabled","budget_tokens":5},"tool_choice":{"type":"tool","name":"f","disable_parallel_tool_use":true},"output_format":{"type":"json_schema","schema":` + s + `},"output_config":{"effort":"high","format":{"type":"json_schema","schema":` + s + `}},
			"context_management":{"edits":[{"type":"clear_thinking_20251015","keep":"all"},{"type":"clear_tool_uses_20250919","trigger":{"type":"input_tokens","value":5},"keep":{"type":"tool_uses","value":3},"exclude_tools":["f"],"clear_tool_inputs":true}]},
			"tools":[{"name":"f","description":"d","input_schema":` + s + `,"cache_control":{"type":"ephemeral","ttl":"1h"}},{"type":"web_search_20250305","name":"web_search","max_uses":8,"allowed_domains":["a"],"user_location":{"type":"approximate","city":"c"}}]`)},
		"responses": {target: "/v1/responses", body: `{"model":"omlx/a","input":"x","include":["reasoning.encrypted_content"],"reasoning":{"effort":"high","summary":"auto"},"text":{"verbosity":"low","format":{"type":"json_schema","name":"x","strict":true,"schema":` + s + `}},
			"tools":[{"type":"function","name":"f","strict":false,"parameters":` + s + `},{"type":"custom","name":"apply_patch","format":{"type":"grammar","syntax":"lark","definition":"x"}},{"type":"local_shell"},{"type":"web_search","external_web_access":true,"filters":{"allowed_domains":["a"]}},{"type":"namespace","name":"n","description":"d","tools":[{"type":"function","name":"g","parameters":` + s + `}]}]}`},
	} {
		if rec := q.send(h, localSentinel); rec.Code != 200 {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
}

// TestLocalOnlyValueDenseBody pins that a body made of very many tiny values,
// or very deep ones, is refused before it is decoded, in every shape, and that
// refusing it costs memory near its own size. 32 MiB of `{"":0}` decoded into
// gigabytes, so one client could take the server down for all.
func TestLocalOnlyValueDenseBody(t *testing.T) {
	fill := func(unit string) []byte {
		const prefix, suffix = `{"model":"omlx/a","messages":[`, `]}`
		n := (maxInferenceBody - len(prefix) - len(suffix)) / len(unit)
		return []byte(prefix + strings.TrimSuffix(strings.Repeat(unit, n), ",") + suffix)
	}
	for name, unit := range map[string]string{"numbers": "0,", "objects": "{},", "keyed objects": `{"":0},`, "lists": "[],", "strings": `"",`} {
		body := fill(unit)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, _, refused, err := rewriteLocal("/v1/chat/completions", "laptop", body)
		runtime.ReadMemStats(&after)
		if err == nil || refused != "" {
			t.Errorf("%s: refused %q err %v, want an error", name, refused, err)
		}
		if mb := (after.TotalAlloc - before.TotalAlloc) >> 20; mb > 500 {
			t.Errorf("%s: allocated %d MiB in all for a %d MiB body", name, mb, len(body)>>20)
		}
	}
	deep := func(n int) []byte {
		return []byte(chatWith(`,"tools":[{"type":"function","function":{"name":"f","parameters":{"default":` + strings.Repeat("[", n) + strings.Repeat("]", n) + `}}}]`))
	}
	if _, _, refused, err := rewriteLocal("/v1/chat/completions", "laptop", deep(100)); err != nil || refused != "" {
		t.Errorf("100 levels: refused %q err %v", refused, err)
	}
	if _, _, _, err := rewriteLocal("/v1/chat/completions", "laptop", deep(400)); err == nil {
		t.Error("400 levels were accepted")
	}
}

// TestLocalOnlyBodiesAreLimited pins the limit on bodies checked at once: with
// every slot taken a request waits, one whose client leaves stops waiting, and
// a slot comes back even when the check panics (net/http recovers a handler's
// panic, so a lost slot would stay lost until every local-only request hangs).
func TestLocalOnlyBodiesAreLimited(t *testing.T) {
	slots := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	inside, done, got := make(chan bool), make(chan bool), make(chan bool, 1)
	go inSlot(context.Background(), slots, func() { inside <- true; <-done })
	<-inside
	go func() { got <- inSlot(ctx, slots, func() {}) }()
	select {
	case <-got:
		t.Fatal("a second body did not wait")
	case <-time.After(20 * time.Millisecond):
	}
	cancel()
	select {
	case ran := <-got:
		if ran {
			t.Error("a cancelled wait got a slot")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a cancelled wait never ended")
	}
	close(done)
	func() {
		defer func() { _ = recover() }()
		inSlot(context.Background(), slots, func() { panic("in the check") })
	}()
	late, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if !inSlot(late, slots, func() {}) {
		t.Error("a panic kept its slot")
	}
}

// localServer is a real server over a local-only gateway with the given
// receive limits; tokens are two local-only ones.
func localServer(t *testing.T, up *httptest.Server, l receiveLimits) *httptest.Server {
	t.Helper()
	c := localConfig(t, up, testPolicy)
	c.receive = l
	c.Tokens = tokenfile.StaticSource(tokenfile.NewStaticStore(
		tokenfile.Entry{Name: "laptop", Token: localSentinel, LocalOnly: true},
		tokenfile.Entry{Name: "desk", Token: secondSentinel, LocalOnly: true},
	))
	gw := httptest.NewServer(New(c))
	t.Cleanup(gw.Close)
	return gw
}

// stall opens a request that sends part of its body and then nothing. The
// caller reads the answer from the connection.
func stall(t *testing.T, gw *httptest.Server, token string, sent int) net.Conn {
	t.Helper()
	conn, err := net.Dial("tcp", gw.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	fmt.Fprintf(conn, "POST /v1/chat/completions HTTP/1.1\r\nHost: gw\r\nAuthorization: Bearer %s\r\nContent-Length: %d\r\n\r\n", token, sent+1000)
	if _, err := conn.Write([]byte(chatWith("")[:1] + strings.Repeat(" ", sent-1))); err != nil {
		t.Fatal(err)
	}
	return conn
}

func postLocal(t *testing.T, gw *httptest.Server, token, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("POST", gw.URL+"/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

// TestLocalOnlyStalledBody pins that a sender that stops half way is answered
// 408 and cut off at the deadline, and that the deadline is over once the body
// is in: a reply that streams for longer than it is still delivered whole.
// Without the first, stalled uploads hold their memory for ever; without the
// second, every long answer would break.
func TestLocalOnlyStalledBody(t *testing.T) {
	const limit = 300 * time.Millisecond
	up := newLocalUpstream(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for i := range 5 {
			fmt.Fprintf(w, "data: {\"n\":%d}\n\n", i)
			w.(http.Flusher).Flush()
			select {
			case <-time.After(limit / 2):
			case <-r.Context().Done():
				return
			}
		}
		io.WriteString(w, "data: [DONE]\n\n")
	})
	gw := localServer(t, up.srv, receiveLimits{timeout: limit, perToken: 1 << 20, total: 1 << 20})

	conn := stall(t, gw, localSentinel, 1000)
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("a stalled body got no answer: %v", err)
	}
	if resp.StatusCode != http.StatusRequestTimeout || !resp.Close {
		t.Errorf("status %d, close %v, want 408 and a closed connection", resp.StatusCode, resp.Close)
	}
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		t.Error(err)
	}
	if n, err := conn.Read(make([]byte, 1)); err == nil {
		t.Errorf("the connection stayed open (%d bytes)", n)
	}
	if n := len(up.seen()); n != 0 {
		t.Errorf("upstream calls %d, want 0", n)
	}

	// Twice on one connection: the deadline must not reach the next request.
	for range 2 {
		b, err := io.ReadAll(postLocal(t, gw, localSentinel, chatWith("")).Body)
		if err != nil || !strings.HasSuffix(string(b), "data: {\"n\":4}\n\ndata: [DONE]\n\n") {
			t.Errorf("a stream longer than the deadline: %q %v", b, err)
		}
	}
}

// TestLocalOnlyStalledBodyHTTP2 pins the same deadline on HTTP/2, which serve
// speaks over TLS: the stalled request alone is answered 408, and another one
// on the same connection is served while it stalls and after.
func TestLocalOnlyStalledBodyHTTP2(t *testing.T) {
	up := newLocalUpstream(t, nil)
	c := localConfig(t, up.srv, testPolicy)
	c.receive = receiveLimits{timeout: 300 * time.Millisecond, perToken: 1 << 20, total: 1 << 20}
	gw := httptest.NewUnstartedServer(New(c))
	gw.EnableHTTP2 = true
	gw.StartTLS()
	defer gw.Close()
	var conns sync.Map // the client connections used
	post := func(body io.Reader) (*http.Response, error) {
		ctx := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) { conns.Store(i.Conn.LocalAddr().String(), true) }})
		req, _ := http.NewRequestWithContext(ctx, "POST", gw.URL+"/v1/chat/completions", body)
		req.Header.Set("Authorization", "Bearer "+localSentinel)
		return gw.Client().Do(req)
	}
	pr, pw := io.Pipe()
	defer pw.Close()
	stalled := make(chan *http.Response, 1)
	go func() {
		resp, err := post(pr)
		if err != nil {
			t.Errorf("stalled: %v", err)
		}
		stalled <- resp
	}()
	pw.Write([]byte("{"))
	for _, when := range []string{"while it stalls", "after"} {
		resp, err := post(strings.NewReader(chatWith("")))
		if err != nil || resp.StatusCode != 200 || resp.ProtoMajor != 2 {
			t.Fatalf("%s: %v %v", when, resp, err)
		}
		resp.Body.Close()
		if when == "after" {
			break
		}
		select {
		case resp := <-stalled:
			if resp == nil || resp.StatusCode != http.StatusRequestTimeout {
				t.Errorf("stalled: %v, want 408", resp)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the stalled request got no answer")
		}
	}
	used := 0
	conns.Range(func(any, any) bool { used++; return true })
	if used != 1 {
		t.Errorf("%d connections used, want 1: the stall ended the others' connection", used)
	}
}

// TestLocalOnlyReceiveBudget pins the bytes being received at once: stalled
// senders of one token use up that token's share and further bodies of it are
// told to retry, another token is served meanwhile, and the share comes back
// when the senders go. Bytes are counted, not requests, so a stalled sender of
// little blocks little.
func TestLocalOnlyReceiveBudget(t *testing.T) {
	up := newLocalUpstream(t, nil)
	gw := localServer(t, up.srv, receiveLimits{timeout: time.Minute, perToken: 100_000, total: 1 << 20})
	small, big := chatWith(""), chatWith(`,"user":"`+strings.Repeat("x", 30_000)+`"`)
	conns := []net.Conn{stall(t, gw, localSentinel, 45_000), stall(t, gw, localSentinel, 45_000)}
	waitFor := func(what string, want int, token, body string) {
		t.Helper()
		var resp *http.Response
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			if resp = postLocal(t, gw, token, body); resp.StatusCode == want {
				return
			}
		}
		t.Fatalf("%s: status %d, want %d", what, resp.StatusCode, want)
	}
	waitFor("over the token's share", http.StatusServiceUnavailable, localSentinel, big)
	if resp := postLocal(t, gw, localSentinel, big); resp.Header.Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	if resp := postLocal(t, gw, localSentinel, small); resp.StatusCode != 200 {
		t.Errorf("a small body of the same token: %d, want 200", resp.StatusCode)
	}
	if resp := postLocal(t, gw, secondSentinel, big); resp.StatusCode != 200 {
		t.Errorf("another token: %d, want 200", resp.StatusCode)
	}
	for _, c := range conns {
		c.Close()
	}
	waitFor("after the senders left", 200, localSentinel, big)
}

// TestLocalOnlyNoRoomAnswersAtOnce pins that a refused sender hears so now,
// not at the deadline: net/http would first read the rest of a short body,
// which a stalled sender never sends.
func TestLocalOnlyNoRoomAnswersAtOnce(t *testing.T) {
	gw := localServer(t, newLocalUpstream(t, nil).srv, receiveLimits{timeout: time.Minute, perToken: 100, total: 100})
	conn := stall(t, gw, localSentinel, 1000)
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("no answer: %v", err)
	}
	if resp.StatusCode != http.StatusServiceUnavailable || !resp.Close {
		t.Errorf("status %d, close %v, want 503 and a closed connection", resp.StatusCode, resp.Close)
	}
}

// TestReceiveBudget pins the arithmetic of the budget: a token's share and the
// total both hold, a refused reservation takes nothing, and what is given back
// can be taken again. An error in it would lock clients out for good.
func TestReceiveBudget(t *testing.T) {
	b := receiveBudget{limits: receiveLimits{perToken: 10, total: 15}}
	for i, c := range []struct {
		token string
		n     int
		want  bool
	}{{"a", 10, true}, {"a", 1, false}, {"b", 6, false}, {"b", 5, true}, {"c", 1, false}, {"a", -10, true}, {"c", 10, true}, {"a", 1, false}, {"b", -5, true}, {"c", -10, true}} {
		if got := b.reserve(c.token, c.n); got != c.want {
			t.Errorf("step %d: reserve(%s, %d) = %v", i, c.token, c.n, got)
		}
	}
	if b.total != 0 || len(b.tokens) != 0 {
		t.Errorf("left over: %d %v", b.total, b.tokens)
	}
}

// countingPolicy counts the models it is asked about.
type countingPolicy struct {
	fakePolicy
	asked *int
}

func (p countingPolicy) Allowed(ctx context.Context, id string) (bool, error) {
	*p.asked++
	return p.fakePolicy.Allowed(ctx, id)
}

// TestLocalOnlyGoneClientIsNotChecked pins that the handler goes through
// inSlot: a request whose client has left is dropped there, before its body
// is decoded or its model looked up.
func TestLocalOnlyGoneClientIsNotChecked(t *testing.T) {
	up, asked := newLocalUpstream(t, nil), 0
	h := New(localConfig(t, up.srv, countingPolicy{testPolicy, &asked}))
	for _, gone := range []bool{false, true} {
		r := httptest.NewRequest("POST", "http://gw.test/v1/chat/completions", strings.NewReader(chatWith("")))
		r.Header.Set("Authorization", "Bearer "+localSentinel)
		ctx, cancel := context.WithCancel(r.Context())
		if gone {
			cancel()
		}
		h.ServeHTTP(httptest.NewRecorder(), r.WithContext(ctx))
		cancel()
	}
	if asked != 1 || len(up.seen()) != 1 {
		t.Errorf("policy asked %d times, %d upstream calls, want 1 and 1", asked, len(up.seen()))
	}
}

// TestLocalOnlySessionIDs pins that every id header reaches LiteLLM as a value
// of the token's own: stable for one token, different for another, never the
// original, and in a form LiteLLM still reads as a session id (a UUID stays
// one). All clients share one LiteLLM key, and LiteLLM pins by key and session
// id, so a plain id would let one client steer another's session; dropping it
// would lose the session's deployment and its prompt cache.
func TestLocalOnlySessionIDs(t *testing.T) {
	const uuid, plain, cacheKey = "0199a213-81c0-7800-8aa1-bbab2a035a53", "ses_abcdefgh12345", "0199a213-aaaa-7800-8aa1-bbab2a035a53"
	uuidRE := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	idRE := regexp.MustCompile(`^[a-zA-Z0-9_\-]{8,}$`) // _SESSION_ID_VALUE_RE and _CLAUDE_CODE_SESSION_ID_RE
	hashed := []string{
		"Session-Id", "Thread-Id", "X-Session-Id", "X-Litellm-Session-Id", "X-Parent-Session-Id", "X-Claude-Code-Session-Id",
		"X-Session-Affinity", "X-Client-Request-Id", "X-Client-Session-Id", "X-Opencode-Session-Id", "X-Codex-Window-Id", "X-Interaction-Id", "X-Stainless-Trace-Id",
	}
	dropped := []string{"X-Claude-Code-Agent-Id", "X-Codex-Turn-Metadata", "X-Codex-Other", "X-Interaction-Other", "X-Opencode-Session", "Session_id", "X-Litellm-Trace-Id", "Traceparent", "B3"}
	up := newLocalUpstream(t, nil)
	c := localConfig(t, up.srv, testPolicy)
	c.Tokens = tokenfile.StaticSource(tokenfile.NewStaticStore(
		tokenfile.Entry{Name: "laptop", Token: localSentinel, LocalOnly: true},
		tokenfile.Entry{Name: "desk", Token: secondSentinel, LocalOnly: true},
	))
	h := New(c)
	send := func(token, id string) upstreamHit {
		hdr := hdrs("Content-Type", "application/json", "X-Codex-Beta-Features", "a,b", "X-Interaction-Type", "conversation-agent")
		for _, n := range append(append([]string{}, hashed...), dropped...) {
			hdr[http.CanonicalHeaderKey(n)] = []string{id}
		}
		body := `{"model":"omlx/a","input":"x","prompt_cache_key":"` + cacheKey + `","client_metadata":{"session_id":"` + id + `"},"metadata":{"user_id":"u_session_` + id + `"}}`
		if rec := (gwRequest{target: "/v1/responses", body: body, header: hdr}).send(h, token); rec.Code != 200 {
			t.Fatalf("%d %s", rec.Code, rec.Body.String())
		}
		hits := up.seen()
		return hits[len(hits)-1]
	}
	for _, id := range []string{uuid, plain} {
		a, again, b := send(localSentinel, id), send(localSentinel, id), send(secondSentinel, id)
		for _, hit := range []upstreamHit{a, b} {
			if all := fmt.Sprint(hit.header, hit.body); strings.Contains(all, id) || strings.Contains(all, cacheKey) {
				t.Errorf("an original id reached upstream: %s", all)
			}
		}
		for _, n := range hashed {
			va, vb := a.header.Get(n), b.header.Get(n)
			if !idRE.MatchString(va) || va != again.header.Get(n) || va == vb {
				t.Errorf("%s: %q, again %q, other token %q", n, va, again.header.Get(n), vb)
			}
			if (id == uuid) != uuidRE.MatchString(va) {
				t.Errorf("%s: %q for %q: a UUID must stay one", n, va, id)
			}
		}
		if a.header.Get("Session-Id") != a.header.Get("Thread-Id") {
			t.Error("one id became two: LiteLLM reads the same session from either header")
		}
		for _, n := range dropped {
			if v := a.header[http.CanonicalHeaderKey(n)]; v != nil {
				t.Errorf("%s reached upstream: %q", n, v)
			}
		}
		if a.header.Get("X-Codex-Beta-Features") != "a,b" || a.header.Get("X-Interaction-Type") != "conversation-agent" {
			t.Errorf("a header with no id was lost: %v", a.header)
		}
		var ka, kb struct {
			Key string `json:"prompt_cache_key"`
		}
		_, _ = json.Unmarshal([]byte(a.body), &ka), json.Unmarshal([]byte(b.body), &kb)
		if !uuidRE.MatchString(ka.Key) || ka.Key == kb.Key {
			t.Errorf("prompt_cache_key %q, other token %q", ka.Key, kb.Key)
		}
	}
}

// streamReply serves body as an event stream to a local-only request on path.
func streamReply(t *testing.T, path, body string) string {
	t.Helper()
	req := map[string]string{"/v1/chat/completions": chatWith(""), "/v1/messages": messagesWith(""), "/v1/responses": responsesInput(`"x"`)}[path]
	up := newLocalUpstream(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, body)
	})
	return gwRequest{target: path, body: req}.send(New(localConfig(t, up.srv, testPolicy)), localSentinel).Body.String()
}

// TestLocalOnlyStreamLeaks pins that LiteLLM's text does not get past the
// event filter in a shape other than a plain error event: comments, ids, event
// names, a lone CR (a line end to a client), key case, a FastAPI detail body
// and errors one level down.
func TestLocalOnlyStreamLeaks(t *testing.T) {
	const s = "openrouter/SECRET"
	for name, body := range map[string]string{
		"lone CR event": "event: x\rdata: {\"error\":\"" + s + "\"}\r\r", "CR inside comment": ": ping\rdata: {\"error\":\"" + s + "\"}\n\n",
		"CR inside JSON": "data: {\"type\":\"x\",\r\"y\":\"" + s + "\"}\n\n",
		"comment":        ": model " + s + "\n\n", "id": "id: " + s + "\ndata: {\"type\":\"ping\"}\n\n", "retry": "retry: " + s + "\ndata: {\"type\":\"ping\"}\n\n",
		"event name": "event: litellm " + s + "\ndata: {}\n\n", "key case": "data: {\"error\":\"" + s + "\",\"Error\":null}\n\n",
		"detail": "data: {\"detail\":\"" + s + "\"}\n\n", "delta error": "data: {\"type\":\"message_delta\",\"delta\":{\"error\":\"" + s + "\"}}\n\n",
		"choice error": "data: {\"choices\":[{\"delta\":{},\"error\":{\"message\":\"" + s + "\"}}]}\n\n", "choice delta error": "data: {\"choices\":[{\"delta\":{\"error\":\"" + s + "\"}}]}\n\n",
		"multi data": "data: {\"error\":\ndata: \"" + s + "\"}\n\n", "BOM": "\ufeffdata: {\"error\":\"" + s + "\"}\n\n",
		"incomplete": "data: {\"type\":\"response.incomplete\",\"response\":{\"incomplete_details\":{\"reason\":\"" + s + "\"}}}\n\n", "no blank line": "data: {\"error\":\"" + s + "\"}",
	} {
		if got := streamReply(t, "/v1/chat/completions", body); strings.Contains(got, "SECRET") {
			t.Errorf("%s: %q", name, got)
		}
	}
	const fine = ": ping\n\nevent: ping\ndata: {\"type\":\"ping\"}\n\ndata: {\"type\":\"response.incomplete\",\"response\":{\"incomplete_details\":{\"reason\":\"max_output_tokens\"}}}\n\n"
	if got := streamReply(t, "/v1/responses", fine); got != fine {
		t.Errorf("a clean stream changed: %q", got)
	}
}

// TestLocalOnlyStreamErrorStatus pins that a stream error is worded by its own
// status or type: only a request that is too long may say so, because agents
// answer that by compacting the conversation, and a rate limit or a bad key
// often quotes a context length.
func TestLocalOnlyStreamErrorStatus(t *testing.T) {
	const quote = `"message":"This model's maximum context length is 5"`
	for _, c := range []struct{ path, err, want string }{
		{"/v1/chat/completions", `{"error":{` + quote + `,"code":"429"}}`, "rate_limit_error"},
		{"/v1/chat/completions", `{"error":{` + quote + `,"code":401}}`, "authentication_error"},
		{"/v1/chat/completions", `{"error":{` + quote + `,"code":"400"}}`, codeOverflow},
		{"/v1/chat/completions", `{"error":{` + quote + `}}`, codeOverflow},
		{"/v1/messages", `{"type":"error","error":{"type":"rate_limit_error",` + quote + `}}`, "rate_limit_error"},
		{"/v1/messages", `{"type":"error","error":{"type":"overloaded_error",` + quote + `}}`, "overloaded_error"},
		{"/v1/messages", `{"type":"error","error":{"type":"invalid_request_error",` + quote + `}}`, codeOverflow},
		{"/v1/responses", `{"type":"response.failed","response":{"error":{"code":"rate_limit_exceeded",` + quote + `}}}`, "rate_limit_error"},
		{"/v1/responses", `{"type":"error","code":"429",` + quote + `}`, "rate_limit_error"},
	} {
		got := streamReply(t, c.path, "data: "+c.err+"\n\n")
		if !strings.Contains(got, c.want) || c.want != codeOverflow && strings.Contains(got, "too long") {
			t.Errorf("%s %s: %s", c.path, c.err, got)
		}
	}
}

// TestLocalOnlyResponsesStreamError pins that every mid-stream error on the
// responses wire is a response.failed event: codex 0.169.0 was seen to drop
// the message of an "error" event and show the one of response.failed.
func TestLocalOnlyResponsesStreamError(t *testing.T) {
	for _, ev := range []string{
		"event: error\ndata: {\"type\":\"error\",\"message\":\"x\"}\n\n", "data: {\"error\":{\"message\":\"x\",\"code\":\"500\"}}\n\n",
		"data: {\"type\":\"response.failed\",\"response\":{\"error\":{\"message\":\"x\"}}}\n\n", "data: junk\n\n",
	} {
		got := streamReply(t, "/v1/responses", ev)
		_, data, _ := strings.Cut(got, "\ndata: ")
		var v struct {
			Type     string
			Response struct {
				Status string
				Error  struct{ Code, Message string }
			}
		}
		if err := json.Unmarshal([]byte(data), &v); err != nil || !strings.HasPrefix(got, "event: response.failed\n") || v.Type != "response.failed" || v.Response.Status != "failed" || v.Response.Error.Message == "" {
			t.Errorf("%q became %q (%v)", ev, got, err)
		}
	}
}

// TestLocalOnlyOverflowInPlainReply pins that a too-long prompt reported
// inside a 200 JSON reply is a 400, the status agents expect with it; any
// other error there stays a 502.
func TestLocalOnlyOverflowInPlainReply(t *testing.T) {
	for msg, want := range map[string]int{"prompt is too long": 400, "something else": 502} {
		for path, req := range map[string]string{"/v1/chat/completions": chatWith(""), "/v1/messages": messagesWith(""), "/v1/responses": responsesInput(`"x"`)} {
			up := newLocalUpstream(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"error":{"message":"`+msg+`"}}`)
			})
			rec := gwRequest{target: path, body: req}.send(New(localConfig(t, up.srv, testPolicy)), localSentinel)
			if rec.Code != want || strings.Contains(rec.Body.String(), codeOverflow) != (want == 400) {
				t.Errorf("%s %q: %d %s", path, msg, rec.Code, rec.Body.String())
			}
		}
	}
}

// TestLocalOnlyEventSizes pins the reader's edges: a data line longer than its
// 4 KiB buffer passes unchanged, an event that arrives in pieces is put
// together before it is judged, and one over the cap ends the stream with an
// error the agent can read instead of filling memory.
func TestLocalOnlyEventSizes(t *testing.T) {
	long := "data: {\"type\":\"x\",\"text\":\"" + strings.Repeat("a", 50_000) + "\"}\n\n"
	if got := streamReply(t, "/v1/chat/completions", long+long); got != long+long {
		t.Errorf("a %d-byte event came back as %d bytes", len(long), len(got)/2)
	}

	up := newLocalUpstream(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, piece := range []string{"da", "ta: {\"type\":\"ok\"}", "\n", "\nda", "ta: {\"err", "or\":\"openrouter/SECRET\"}\n", "\n"} {
			io.WriteString(w, piece)
			w.(http.Flusher).Flush()
			time.Sleep(2 * time.Millisecond)
		}
	})
	got := gwRequest{body: chatWith("")}.send(New(localConfig(t, up.srv, testPolicy)), localSentinel).Body.String()
	if !strings.HasPrefix(got, "data: {\"type\":\"ok\"}\n\ndata: {\"error\":") || strings.Contains(got, "SECRET") {
		t.Errorf("split events: %q", got)
	}

	big := map[string]string{"one line": "data: {\"a\":\"" + strings.Repeat("x", 9000) + "\"}\n\n", "many lines": strings.Repeat("data:\n", 2000) + "data: {}\n\n"}
	for name, src := range big {
		f := &eventFilter{src: io.NopCloser(nil), r: bufio.NewReader(strings.NewReader("data: {}\n\n" + src + "data: {\"after\":1}\n\n")), wire: wireChat, max: 8192}
		b, err := io.ReadAll(f)
		if err != nil || !strings.HasPrefix(string(b), "data: {}\n\ndata: {\"error\":") || len(b) > 1000 || strings.Contains(string(b), "after") {
			t.Errorf("%s over the cap: %d bytes %.200q err %v", name, len(b), b, err)
		}
	}
	if _, ok := any(httptest.NewRecorder()).(http.Flusher); !ok {
		t.Fatal("the recorder must flush, or the split was not exercised")
	}
}
