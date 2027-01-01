package modelgateway

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Limits on the body of a local-only request. Unlike an ordinary request,
// which is streamed, it is held in memory and decoded, and a decoded value
// costs many times its bytes: the counts are checked before decoding.
const (
	maxInferenceBody = 32 << 20
	maxBodyValues    = 1_000_000
	maxBodyDepth     = 200
)

// A check looks at one decoded value and returns "" to accept it, or what is
// wrong, starting with the path below that value (`.tools[].type "mcp"`, or a
// phrase after a space).
type check func(v any) string

// members is the complete list of what an object may hold, each with its
// check. A member that is not listed refuses the request, so a field LiteLLM
// acts on cannot arrive inside a listed one unnoticed. Free-form values are
// only: text, a tool call's input, and the inside of a JSON Schema (whose
// references jsonSchema checks).
type members map[string]check

// The bodies of the endpoints a local-only token may call. What agents send is
// recorded in testdata/agent-shapes. Something is added here only when LiteLLM
// cannot take a model, an endpoint, a credential or a server-side resource
// from it. model is checked by rewriteLocal, which returns it.
var localBodies = map[string]check{
	"/v1/messages": object(members{
		"model": data, "messages": anthropicMessages, "system": textOr(list(typed(map[string]members{"text": textBlock}))),
		"max_tokens": scalar, "stop_sequences": list(text), "stream": scalar, "temperature": scalar, "top_p": scalar, "top_k": scalar,
		"thinking": anthropicThinking, "tools": anthropicTools, "tool_choice": toolChoice,
		"output_config": outputConfig, "output_format": schemaFormat, "service_tier": text, "cache_control": cacheControl,
		"context_management": contextManagement, "metadata": userMetadata, "safeguards": removed,
	}),
	"/v1/messages/count_tokens": object(members{
		"model": data, "messages": anthropicMessages, "system": textOr(list(typed(map[string]members{"text": textBlock}))),
		"thinking": anthropicThinking, "tools": anthropicTools, "tool_choice": toolChoice, "output_config": outputConfig,
		"context_management": contextManagement,
	}),
	"/v1/chat/completions": object(members{
		"model": data, "messages": chatMessages, "stream": scalar, "stream_options": object(members{"include_usage": scalar, "include_obfuscation": scalar}),
		"max_tokens": scalar, "max_completion_tokens": scalar, "temperature": scalar, "top_p": scalar, "stop": textOr(list(text)), "seed": scalar, "n": scalar,
		"presence_penalty": scalar, "frequency_penalty": scalar, "parallel_tool_calls": scalar, "reasoning_effort": text, "verbosity": text, "store": scalar,
		"response_format": object(members{"type": oneOf("text", "json_object", "json_schema"), "json_schema": object(members{"name": text, "description": text, "schema": jsonSchema, "strict": scalar})}),
		"tools":           list(typed(map[string]members{"function": {"function": object(functionMembers), "cache_control": cacheControl}})),
		"tool_choice":     toolChoice, "user": text, "prompt_cache_key": text, "prompt_cache_retention": text,
	}),
	"/v1/responses": object(members{
		"model": data, "input": textOr(list(inputItem)), "instructions": text, "stream": scalar, "store": scalar, "include": list(text),
		"reasoning": object(members{"effort": text, "summary": text}), "text": object(members{"verbosity": text, "format": schemaFormat}),
		"tools": list(typed(responseTools)), "tool_choice": toolChoice, "parallel_tool_calls": scalar, "max_output_tokens": scalar,
		"temperature": scalar, "top_p": scalar, "prompt_cache_key": text, "service_tier": text, "client_metadata": removed, "metadata": userMetadata,
	}),
}

// removedFields are accepted and never forwarded, so their inside does not
// matter. safeguards makes LiteLLM call a classifier model of the host's
// choosing. metadata may hold only user_id, from which LiteLLM reads a session
// id (`…_session_<id>`), and client_metadata holds codex's: session ids go
// upstream only as headers, rewritten per token (scopedID).
var removedFields = []string{"safeguards", "metadata", "client_metadata"}

func removed(any) string { return "" }

var (
	userMetadata = object(members{"user_id": text})
	cacheControl = object(members{"type": oneOf("ephemeral"), "ttl": text, "scope": text})

	anthropicThinking = object(members{"type": text, "budget_tokens": scalar, "display": text})
	outputConfig      = object(members{"effort": text, "format": schemaFormat})
	// schemaFormat is output_format, output_config.format and text.format.
	// LiteLLM validates a reply against a response_schema member here, and
	// fetches that schema's references: it must never be listed.
	schemaFormat = object(members{"type": oneOf("text", "json_object", "json_schema"), "name": text, "description": text, "schema": jsonSchema, "strict": scalar})

	// amount is a context edit's threshold: a number, a word, or {type, value}.
	amount = either(scalar, object(members{"type": text, "value": scalar}))
	// contextManagement lists only the edits LiteLLM applies without a model;
	// a compact edit calls a summary model, and so does the OpenAI list form.
	contextManagement = object(members{"edits": list(typed(map[string]members{
		"clear_tool_uses_20250919": {"trigger": amount, "keep": amount, "clear_at_least": amount, "exclude_tools": list(text), "clear_tool_inputs": either(scalar, list(text))},
		"clear_thinking_20251015":  {"keep": amount},
	}))})
)

// Tools. The key "" is a tool with no type, a client tool on the messages wire.
var (
	functionMembers = members{"name": toolName, "description": text, "parameters": jsonSchema, "strict": scalar}
	userLocation    = object(members{"type": text, "city": text, "region": text, "country": text, "timezone": text})

	clientTool     = members{"name": toolName, "description": text, "input_schema": jsonSchema, "defer_loading": scalar, "strict": scalar, "eager_input_streaming": scalar, "cache_control": cacheControl}
	anthropicTools = list(typed(map[string]members{
		"": clientTool, "custom": clientTool,
		"web_search_20250305": {"name": toolName, "max_uses": scalar, "allowed_domains": list(text), "blocked_domains": list(text), "user_location": userLocation, "defer_loading": scalar, "cache_control": cacheControl},
	}))

	customTool = members{"name": toolName, "description": text, "format": object(members{"type": text, "syntax": text, "definition": text})}
	webSearch  = members{
		"external_web_access": scalar, "search_context_size": text, "search_content_types": list(text), "user_location": userLocation,
		"filters": object(members{"allowed_domains": list(text), "blocked_domains": list(text)}),
	}
	responseTools = map[string]members{
		"function": functionMembers, "custom": customTool, "local_shell": {}, "web_search": webSearch, "web_search_preview": webSearch,
		"namespace": {"name": toolName, "description": text, "tools": list(typed(map[string]members{"function": functionMembers, "custom": customTool}))},
	}

	toolChoice = eitherText(oneOf("auto", "none", "any", "required"), object(members{
		"type": oneOf("auto", "none", "any", "required", "tool", "function", "custom", "web_search", "web_search_preview", "local_shell"),
		"name": toolName, "function": object(members{"name": toolName}), "custom": object(members{"name": toolName}), "disable_parallel_tool_use": scalar,
	}))
)

// The messages wire.
var (
	textBlock = members{"text": text, "cache_control": cacheControl, "citations": list(object(members{
		"type": text, "cited_text": text, "url": text, "title": text, "source": text, "encrypted_index": text, "search_result_index": scalar,
		"document_index": scalar, "document_title": text, "start_char_index": scalar, "end_char_index": scalar, "start_page_number": scalar,
		"end_page_number": scalar, "start_block_index": scalar, "end_block_index": scalar,
	}))}
	caller = object(members{"type": text, "tool_id": text})
	// inlineSource holds the bytes themselves; a url or file source would make
	// LiteLLM or the backend fetch one.
	inlineSource = typed(map[string]members{
		"base64": {"media_type": matching(mediaType, "a media type"), "data": base64Data},
		"text":   {"media_type": oneOf("text/plain"), "data": text},
	})
	imageBlock    = members{"source": required(inlineSource), "cache_control": cacheControl}
	documentBlock = members{"source": required(inlineSource), "title": text, "context": text, "citations": object(members{"enabled": scalar}), "cache_control": cacheControl}

	anthropicMessages = list(object(members{"role": text, "content": textOr(list(typed(map[string]members{
		"text": textBlock, "image": imageBlock, "document": documentBlock,
		"thinking":          {"thinking": text, "signature": text, "cache_control": cacheControl},
		"redacted_thinking": {"data": text, "cache_control": cacheControl},
		"tool_use":          {"id": text, "name": text, "input": data, "caller": caller, "cache_control": cacheControl},
		"tool_result": {"tool_use_id": text, "is_error": scalar, "cache_control": cacheControl, "content": textOr(list(typed(map[string]members{
			"text": textBlock, "image": imageBlock, "document": documentBlock, "tool_reference": {"tool_name": text, "cache_control": cacheControl},
		})))},
		"server_tool_use": {"id": text, "name": required(oneOf("web_search")), "input": data, "caller": caller, "cache_control": cacheControl},
		// Results replayed from the history: their URLs are text to the model.
		"web_search_tool_result": {"tool_use_id": text, "caller": caller, "cache_control": cacheControl, "content": either(
			list(typed(map[string]members{"web_search_result": {"url": text, "title": text, "encrypted_content": text, "page_age": text}})),
			typed(map[string]members{"web_search_tool_result_error": {"error_code": text}}),
		)},
	})))}))
)

// The chat-completions wire.
var (
	audioPart = members{"input_audio": required(object(members{"data": required(base64Data), "format": text})), "cache_control": cacheControl}
	imageURL  = eitherText(dataURL, object(members{"url": required(dataURL), "detail": text}))

	chatMessages = list(object(members{
		"role": text, "name": text, "tool_call_id": text, "refusal": text, "cache_control": cacheControl,
		"reasoning_content": text, "reasoning": text, "reasoning_text": text, "reasoning_opaque": text,
		"reasoning_details": list(object(members{"type": text, "id": text, "format": text, "index": scalar, "text": text, "summary": text, "data": text, "signature": text})),
		"content": textOr(list(typed(map[string]members{
			"text": {"text": text, "cache_control": cacheControl}, "refusal": {"refusal": text}, "input_audio": audioPart,
			"image_url": {"image_url": required(imageURL), "cache_control": cacheControl},
			"file":      {"file": required(object(members{"file_data": required(dataURL), "filename": text})), "cache_control": cacheControl},
		}))),
		"tool_calls": list(typed(map[string]members{
			"function": {"id": text, "index": scalar, "function": object(members{"name": text, "arguments": text})},
			"custom":   {"id": text, "index": scalar, "custom": object(members{"name": text, "input": text})},
		})),
	}))
)

// The responses wire. LiteLLM reads more input items than these: an
// additional_tools item adds tools, an item_reference names a stored one.
var (
	responseParts = textOr(list(typed(map[string]members{
		"input_text": {"text": text, "cache_control": cacheControl}, "text": {"text": text}, "refusal": {"refusal": text}, "input_audio": audioPart,
		"output_text": {"text": text, "logprobs": emptyList, "annotations": list(object(members{"type": text, "url": text, "title": text, "start_index": scalar, "end_index": scalar}))},
		"input_image": {"image_url": required(imageURL), "detail": text, "cache_control": cacheControl},
		"input_file":  {"file_data": required(dataURL), "filename": text, "cache_control": cacheControl},
	})))

	messageItem = members{"id": text, "role": text, "status": text, "phase": text, "content": responseParts}
	outputItem  = members{"id": text, "call_id": text, "name": text, "status": text, "output": responseParts}
	inputTyped  = typed(map[string]members{
		"message":              messageItem,
		"function_call":        {"id": text, "call_id": text, "name": text, "namespace": text, "arguments": text, "status": text},
		"function_call_output": outputItem, "custom_tool_call_output": outputItem, "local_shell_call_output": outputItem,
		"custom_tool_call": {"id": text, "call_id": text, "name": text, "namespace": text, "input": text, "status": text},
		"local_shell_call": {"id": text, "call_id": text, "status": text, "action": object(members{
			"type": text, "command": list(text), "env": textMap, "timeout_ms": scalar, "user": text, "working_directory": text,
		})},
		"reasoning": {"id": text, "status": text, "encrypted_content": text,
			"summary": list(typed(map[string]members{"summary_text": {"text": text}})),
			"content": list(typed(map[string]members{"reasoning_text": {"text": text}, "text": {"text": text}}))},
		"web_search_call": {"id": text, "status": text, "action": object(members{
			"type": text, "query": text, "queries": list(text), "url": text, "pattern": text,
			"sources": list(object(members{"type": text, "url": text, "title": text})),
		})},
	})
	inputMessage = object(messageItem)
)

// inputItem is one input[] element; a message may leave its type out.
func inputItem(v any) string {
	if o, ok := v.(map[string]any); ok {
		if _, typed := o["type"]; !typed && o["role"] != nil && o["content"] != nil {
			return inputMessage(v)
		}
	}
	return inputTyped(v)
}

// The checks. Each accepts null, which LiteLLM reads as absent, except where
// required says otherwise.

func scalar(v any) string {
	switch v.(type) {
	case nil, string, bool, json.Number:
		return ""
	}
	return " that is not a plain value"
}

func text(v any) string {
	if _, ok := v.(string); ok || v == nil {
		return ""
	}
	return " that is not a string"
}

// data accepts anything: a tool call's input, which goes to the model as text,
// or a value checked elsewhere.
func data(any) string { return "" }

func required(c check) check {
	return func(v any) string {
		if v == nil {
			return " that is missing"
		}
		return c(v)
	}
}

func oneOf(values ...string) check {
	return func(v any) string {
		s, ok := v.(string)
		if v == nil || ok && slices.Contains(values, s) {
			return ""
		}
		if !ok {
			return text(v)
		}
		return " " + quoted(s)
	}
}

func matching(re *regexp.Regexp, what string) check {
	return func(v any) string {
		if s, ok := v.(string); ok && re.MatchString(s) {
			return ""
		}
		return " that is not " + what
	}
}

// toolName refuses the names LiteLLM keeps for tools it runs itself on the
// host (litellm_code_execution, litellm_content_retrieve, litellm_skill_…).
func toolName(v any) string {
	if s, _ := v.(string); strings.HasPrefix(strings.ToLower(s), "litellm") {
		return " that LiteLLM keeps for itself"
	}
	return text(v)
}

// textOr accepts text or whatever c accepts.
func textOr(c check) check { return eitherText(text, c) }

// eitherText checks a string with s and anything else with c.
func eitherText(s, c check) check {
	return func(v any) string {
		if _, ok := v.(string); ok {
			return s(v)
		}
		return c(v)
	}
}

// either accepts what one of the two accepts, and words the refusal of the one
// that fits the value's shape.
func either(a, b check) check {
	return func(v any) string {
		ra := a(v)
		if ra == "" {
			return ""
		}
		rb := b(v)
		if rb != "" && !strings.HasPrefix(ra, " ") {
			return ra // a got further into the value than "not a list"
		}
		return rb
	}
}

func list(c check) check {
	return func(v any) string {
		if v == nil {
			return ""
		}
		l, ok := v.([]any)
		if !ok {
			return " that is not a list"
		}
		for _, e := range l {
			if e == nil {
				return "[] that is null"
			}
			if why := c(e); why != "" {
				return "[]" + why
			}
		}
		return ""
	}
}

func emptyList(v any) string {
	if l, ok := v.([]any); v == nil || ok && len(l) == 0 {
		return ""
	}
	return " that is not empty"
}

func textMap(v any) string {
	o, ok := v.(map[string]any)
	if v == nil {
		return ""
	}
	if !ok {
		return " that is not an object"
	}
	for _, e := range o {
		if why := text(e); why != "" {
			return "[]" + why
		}
	}
	return ""
}

func object(m members) check {
	return func(v any) string {
		if v == nil {
			return ""
		}
		o, ok := v.(map[string]any)
		if !ok {
			return " that is not an object"
		}
		return m.check(o, "")
	}
}

// typed checks an object by its type; the key "" is for one without a type.
func typed(types map[string]members) check {
	return func(v any) string {
		if v == nil {
			return ""
		}
		o, ok := v.(map[string]any)
		if !ok {
			return " that is not an object"
		}
		raw, present := o["type"]
		typ, ok := raw.(string)
		if present && (!ok || typ == "") {
			return ".type of this kind"
		}
		m, ok := types[typ]
		if !ok && !present {
			return " without a type"
		}
		if !ok {
			return ".type " + quoted(typ)
		}
		return m.check(o, "type")
	}
}

// check runs every member of o, except skip, against the list, and the listed
// ones that are absent, so a required one is missed.
func (m members) check(o map[string]any, skip string) string {
	for _, k := range slices.Sorted(maps.Keys(o)) {
		if k == skip && skip != "" {
			continue
		}
		c, ok := m[k]
		if !ok {
			return memberPath(k)
		}
		if why := c(o[k]); why != "" {
			return memberPath(k) + why
		}
	}
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if _, ok := o[k]; !ok {
			if why := m[k](nil); why != "" {
				return memberPath(k) + why
			}
		}
	}
	return ""
}

var plainName = regexp.MustCompile(`^[A-Za-z0-9_$-]{1,40}$`)

// memberPath is ".name", quoted and cut short when the name is not a plain
// word: the client chose it.
func memberPath(name string) string {
	if plainName.MatchString(name) {
		return "." + name
	}
	return "." + quoted(name)
}

// quoted is a client-supplied word for an error: quoted, and cut short so the
// answer cannot grow with the request.
func quoted(s string) string {
	if r := []rune(s); len(r) > 40 {
		s = string(r[:40]) + "…"
	}
	return strconv.Quote(s)
}

// jsonSchema accepts any JSON Schema whose references stay in the document.
// LiteLLM's validator fetches any other with urllib, http and file alike, when
// it checks a reply. A "#" reference is not enough: an $id beside or above it
// (draft 4: id) moves the base it is resolved against, so `{"$id": URL, "$ref":
// "#/x"}` fetches URL. A schema may hold references or ids, not both; where
// they are does not matter, since a pointer reaches into default and enum too.
// A property only named like a keyword holds a schema, not a string.
func jsonSchema(v any) string {
	s, ok := v.(map[string]any)
	if !ok {
		if _, isBool := v.(bool); isBool || v == nil {
			return ""
		}
		return " that is not a schema"
	}
	var seen schemaRefs
	seen.walk(s)
	switch {
	case seen.remote:
		return " with a reference outside itself"
	case seen.ref && seen.id:
		return " with both a reference and an $id"
	}
	return ""
}

// schemaRefs is what walk found in a schema.
type schemaRefs struct{ ref, remote, id bool }

func (f *schemaRefs) walk(v any) {
	switch s := v.(type) {
	case []any:
		for _, e := range s {
			f.walk(e)
		}
	case map[string]any:
		for k, e := range s {
			if word, ok := e.(string); ok {
				switch k {
				case "$ref", "$dynamicRef", "$recursiveRef":
					f.ref = true
					f.remote = f.remote || !strings.HasPrefix(word, "#")
				case "$id", "id":
					f.id = true
				}
			}
			f.walk(e)
		}
	}
}

var mediaType = regexp.MustCompile(`^[a-z]+/[A-Za-z0-9.+-]+$`)

// dataURL accepts only data:<type>/<subtype>;base64,<base64>.
func dataURL(v any) string {
	s, _ := v.(string)
	if rest, ok := strings.CutPrefix(s, "data:"); ok {
		media, b64, ok := strings.Cut(rest, ";base64,")
		if ok && mediaType.MatchString(media) && isBase64(b64) {
			return ""
		}
	}
	return " that is not an inline data: URL"
}

func base64Data(v any) string {
	if s, _ := v.(string); isBase64(s) {
		return ""
	}
	return " that is not inline base64"
}

// isBase64 checks the alphabet only: with no colon in it, no URL fits.
func isBase64(s string) bool {
	for i := range len(s) {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("+/=-_\r\n", c) >= 0) {
			return false
		}
	}
	return s != ""
}

// rewriteLocal checks the body of a local-only request for path and returns
// what to forward and the model it names (the caller asks the policy about
// it). refused says what is not accepted, in words for the client; err is a
// body that is not one JSON object of a bounded shape with a model. The body is
// decoded with exact, case-sensitive keys and encoded again, so LiteLLM cannot
// read another model from the same bytes, and disable_fallbacks is always set.
// token is the token's name: prompt_cache_key is codex's session id, so it is
// rewritten like the session headers.
func rewriteLocal(path, token string, body []byte) (out []byte, model, refused string, err error) {
	if err := scanBody(body); err != nil {
		return nil, "", "", err
	}
	var fields map[string]any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&fields); err != nil || fields == nil {
		return nil, "", "", errNotOneObject
	}
	checkBody, ok := localBodies[path]
	if !ok {
		return nil, "", "path " + quoted(path), nil
	}
	if why := checkBody(fields); why != "" {
		why = strings.TrimPrefix(why, ".")
		if !strings.ContainsAny(why, `.[ "`) {
			why = strconv.Quote(why) // the name of a top-level field, nothing more
		}
		return nil, "", "field " + why, nil
	}
	model, _ = fields["model"].(string)
	if model == "" {
		return nil, "", "", errors.New("model must be a string")
	}
	for _, f := range removedFields {
		delete(fields, f)
	}
	dropSearchTools(fields)
	if key, _ := fields["prompt_cache_key"].(string); key != "" {
		fields["prompt_cache_key"] = scopedID(token, key)
	}
	fields["disable_fallbacks"] = true
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(fields); err != nil {
		return nil, "", "", errNotOneObject
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), model, "", nil
}

// dropSearchTools takes every request to search the web out of a checked body:
// a local backend (omlx) and LiteLLM's search callback run the search
// themselves, which sends the conversation off the Mac. Nothing is refused,
// since agents list the search tool on ordinary requests. A tool_choice goes
// with the tool it names, and with the last tool, as parallel_tool_calls does.
func dropSearchTools(fields map[string]any) {
	var kept []any
	var dropped, names []string
	tools, _ := fields["tools"].([]any)
	for _, t := range tools {
		tool, _ := t.(map[string]any)
		name, _ := tool["name"].(string)
		if isSearchTool(tool) {
			dropped = append(dropped, name)
			continue
		}
		kept, names = append(kept, t), append(names, name)
	}
	if len(dropped) > 0 {
		fields["tools"] = kept
		if len(kept) == 0 {
			delete(fields, "tools")
			delete(fields, "tool_choice")
			delete(fields, "parallel_tool_calls")
		}
	}
	choice, _ := fields["tool_choice"].(map[string]any)
	typ, _ := choice["type"].(string)
	name, _ := choice["name"].(string)
	for _, form := range []string{"function", "custom"} {
		if nested, _ := choice[form].(map[string]any); name == "" {
			name, _ = nested["name"].(string)
		}
	}
	if strings.HasPrefix(typ, "web_search") || name != "" && slices.Contains(dropped, name) && !slices.Contains(names, name) {
		delete(fields, "tool_choice")
	}
}

// isSearchTool tells whether a backend or LiteLLM may run tool as a web search:
// every search type, and what three LiteLLM checks (1.116.0) take for one
// whatever its type says. Check all three again after an upgrade:
//   - is_web_search_tool (integrations/websearch_interception/tools.py): a typed
//     tool named web_search, and a WebSearch without an input_schema;
//   - is_anthropic_web_search_tool (llms/anthropic/messages/adapters): a
//     web_search without an input_schema;
//   - _is_web_search_tool (llms/anthropic/messages/responses_adapters): any
//     tool named web_search.
//
// So a client tool named web_search (untyped or custom) is removed, schema or
// not. A function tool of that name is kept: the client runs it.
func isSearchTool(tool map[string]any) bool {
	typ, _ := tool["type"].(string)
	name, _ := tool["name"].(string)
	_, schema := tool["input_schema"]
	client := typ == "" || typ == "custom"
	return strings.HasPrefix(typ, "web_search") ||
		client && name == "web_search" ||
		client && name == "WebSearch" && !schema
}

var errNotOneObject = errors.New("the body must be one JSON object")

// scanBody reads the body's tokens without building its values: one document,
// no key named twice in an object at any depth (parsers differ on which one
// wins), and no more values or depth than a request needs.
func scanBody(body []byte) error {
	type level struct {
		object bool
		key    bool            // the next token is a key
		keys   map[string]bool // made at the first key
	}
	var stack []level
	values, documents := 0, 0
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	for {
		tok, err := dec.Token()
		if err == io.EOF && len(stack) == 0 && documents == 1 {
			return nil
		}
		if err != nil {
			return errNotOneObject
		}
		top := len(stack) - 1
		if d, ok := tok.(json.Delim); ok && (d == '}' || d == ']') {
			stack = stack[:top]
			top--
		} else {
			if values++; values > maxBodyValues {
				return fmt.Errorf("the body holds more than %d values", maxBodyValues)
			}
			if top >= 0 && stack[top].key {
				k, _ := tok.(string)
				if stack[top].keys[k] {
					return fmt.Errorf("the body names the key %s twice", quoted(k))
				}
				if stack[top].keys == nil {
					stack[top].keys = map[string]bool{}
				}
				stack[top].keys[k], stack[top].key = true, false
				continue
			}
			if ok {
				if len(stack) == maxBodyDepth {
					return fmt.Errorf("the body is nested more than %d levels deep", maxBodyDepth)
				}
				stack = append(stack, level{object: d == '{', key: d == '{'})
				continue
			}
		}
		// A value ended; in an object a key follows it.
		if top < 0 {
			documents++
		} else if stack[top].object {
			stack[top].key = true
		}
	}
}
