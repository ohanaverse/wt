package modelgateway

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httputil"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ohanaverse/wt/internal/modelapi"
)

// LocalPolicy decides which gateway ids a local-only token may use.
type LocalPolicy interface {
	// Allowed reports whether id may be used. false is an unknown model; an
	// error means it cannot be checked, which refuses the request.
	Allowed(ctx context.Context, id string) (bool, error)
	// Models lists the allowed ids, sorted, from a fresh read of the proxy.
	Models(ctx context.Context) ([]string, error)
}

// The headers a local-only request keeps as sent. Everything else is dropped,
// not refused, except the ids localHeader rewrites.
var localHeaders = []string{
	"accept", "user-agent", "anthropic-version", "anthropic-beta", "anthropic-dangerous-direct-browser-access",
	"x-app", "originator", "openai-beta", "x-openai-subagent", "x-initiator", "x-interaction-type", "openai-intent",
	"copilot-vision-request", "x-codex-beta-features",
}

// localHeader tells whether a header is forwarded, and whether its values are
// ids to rewrite with scopedID. x-claude-code-agent-id is dropped: beside a
// session id it makes LiteLLM use the auto-router bound to that session in
// place of the requested model. x-codex-turn-metadata is dropped: it is JSON
// with codex's ids inside, read only by routers a local-only token cannot name.
func localHeader(name string) (keep, id bool) {
	name = strings.ToLower(name)
	switch name {
	case "session-id", "thread-id", "x-session-id", "x-session-affinity", "x-client-request-id":
		return true, true
	}
	if strings.HasPrefix(name, "x-") && strings.HasSuffix(name, "-session-id") {
		return true, true
	}
	for _, prefix := range []string{"x-stainless-", "x-codex-", "x-interaction-"} {
		if strings.HasPrefix(name, prefix) && strings.HasSuffix(name, "-id") {
			return true, true
		}
	}
	return strings.HasPrefix(name, "x-stainless-") || slices.Contains(localHeaders, name), false
}

var uuidForm = regexp.MustCompile(`^[0-9A-Fa-f]{8}(-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12}$`)

// scopedID is the id LiteLLM gets for a client's id: the same for one token
// and id, another for any other token, and never the original. Local-only
// clients share one LiteLLM key, and LiteLLM pins a session's deployment (and,
// with some host settings, its model) by key and session id, so a plain id
// would let one client's session steer another's. A UUID stays one, and any
// result has the letters, digits and length LiteLLM requires of a session id.
func scopedID(token, id string) string {
	sum := sha256.Sum256([]byte("wt local-only id\x00" + token + "\x00" + id))
	b := sum[:16]
	if !uuidForm.MatchString(id) {
		return hex.EncodeToString(b)
	}
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// localBodySlots is how many local-only bodies are decoded at once; the rest
// wait. It bounds what the values of maxBodyValues cost together.
const localBodySlots = 4

// inSlot runs f in a free slot, waiting for one until ctx ends; it reports
// whether f ran. The slot is given back even when f panics.
func inSlot(ctx context.Context, slots chan struct{}, f func()) bool {
	if ctx.Err() != nil {
		return false
	}
	select {
	case slots <- struct{}{}:
	case <-ctx.Done():
		return false
	}
	defer func() { <-slots }()
	f()
	return true
}

// receiveLimits bounds the bodies of local-only requests while they arrive and
// wait to be checked: how long one may take, and how many bytes are held for
// one token and for all.
type receiveLimits struct {
	timeout         time.Duration
	perToken, total int
}

// defaultReceiveLimits gives a token room for a few bodies of the largest size
// and keeps one token from using up the room of the others.
var defaultReceiveLimits = receiveLimits{timeout: time.Minute, perToken: 4 * maxInferenceBody, total: 16 * maxInferenceBody}

// receiveBudget counts the bytes held under receiveLimits. Bytes, not
// requests, so a slow sender takes only as much as it has sent.
type receiveBudget struct {
	limits receiveLimits
	mu     sync.Mutex
	total  int
	tokens map[string]int
}

// reserve takes n more bytes for token, or gives back -n; false takes nothing.
func (b *receiveBudget) reserve(token string, n int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if n > 0 && (b.total+n > b.limits.total || b.tokens[token]+n > b.limits.perToken) {
		return false
	}
	if b.tokens == nil {
		b.tokens = map[string]int{}
	}
	b.total += n
	if b.tokens[token] += n; b.tokens[token] == 0 {
		delete(b.tokens, token)
	}
	return true
}

var errNoRoom = errors.New("too many request bodies at once")

// budgetReader reserves the bytes it hands on; held is what to give back.
type budgetReader struct {
	src    io.Reader
	budget *receiveBudget
	token  string
	held   int
}

func (r *budgetReader) Read(p []byte) (int, error) {
	n, err := r.src.Read(p)
	if n > 0 {
		if !r.budget.reserve(r.token, n) {
			return 0, errNoRoom
		}
		r.held += n
	}
	return n, err
}

func (r *budgetReader) release() { r.budget.reserve(r.token, -r.held) }

// localBody is a checked body: what to forward and the model it names, or why
// it is not accepted (rewriteLocal's results).
type localBody struct {
	out            []byte
	model, refused string
	err            error
}

// receiveLocal reads and checks the body of a local-only request. ok is false
// when it has answered the request, or its client is gone. The raw body is
// let go of here, and its bytes given back.
func receiveLocal(w http.ResponseWriter, r *http.Request, budget *receiveBudget, slots chan struct{}) (b localBody, ok bool) {
	src := &budgetReader{src: http.MaxBytesReader(w, r.Body, maxInferenceBody), budget: budget, token: TokenName(r.Context())}
	defer src.release()
	// For the body only: the deadline is lifted before the reply, which may
	// stream for hours while net/http keeps reading to notice a client that
	// leaves. (net/http happens to lift it too; that is not documented.) A
	// writer without deadlines, a test's, is left as it is.
	conn := http.NewResponseController(w)
	_ = conn.SetReadDeadline(time.Now().Add(budget.limits.timeout))
	raw, err := io.ReadAll(src)
	if err != nil {
		if r.ProtoMajor == 1 {
			// What is left of the body is not worth reading. On HTTP/2 this
			// would end the client's other requests too.
			w.Header().Set("Connection", "close")
		}
		switch tooBig := (*http.MaxBytesError)(nil); {
		case errors.As(err, &tooBig):
			writeBadRequest(w, http.StatusRequestEntityTooLarge, "the request body is too large")
		case errors.Is(err, os.ErrDeadlineExceeded):
			writeBadRequest(w, http.StatusRequestTimeout, "the request body took too long to arrive")
		case errors.Is(err, errNoRoom):
			w.Header().Set("Retry-After", "5")
			writeError(w, http.StatusServiceUnavailable, modelapi.GatewayErrorObject{
				Message: "too many request bodies are arriving at once; try again", Type: modelapi.TypeAPI, Code: modelapi.CodeProxyUnavailable,
			})
		default:
			writeBadRequest(w, http.StatusBadRequest, "the request body could not be read")
		}
		return b, false
	}
	_ = conn.SetReadDeadline(time.Time{})
	// The slot is taken only now, so a slow sender never holds one.
	ok = inSlot(r.Context(), slots, func() {
		b.out, b.model, b.refused, b.err = rewriteLocal(r.URL.Path, src.token, raw)
	})
	return b, ok
}

// modelsQuery is what agents send on the model list; the gateway ignores it.
var modelsQuery = regexp.MustCompile(`^(beta=true|limit=[0-9]{1,6}|client_version=[0-9A-Za-z._+-]{1,64})?$`)

// localKeyKey carries the local key of one request to Rewrite.
type localKeyKey struct{}

// localKey is the key to forward a local-only request with; false when there
// is none to use.
func (c Config) localKey() (string, bool) {
	if c.LocalKey == nil {
		return "", false
	}
	key, ok := c.LocalKey()
	return key, ok && key != "" && key != c.UpstreamKey
}

func writeNoLocalKey(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "5")
	writeError(w, http.StatusServiceUnavailable, modelapi.GatewayErrorObject{
		Message: modelapi.MsgLocalKeyUnavailable, Type: modelapi.TypeAPI, Code: modelapi.CodeLocalKeyUnavailable,
	})
}

// localOnly serves every request of a local-only token. Whatever is not
// accepted here is refused: a listed path, query, encoding and body, a model
// the policy allows, and only listed headers go on to LiteLLM.
func localOnly(c Config, transport http.RoundTripper) http.Handler {
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(c.Upstream)
			key, _ := pr.In.Context().Value(localKeyKey{}).(string)
			pr.Out.Header.Set("Authorization", "Bearer "+key)
		},
		FlushInterval: -1,
		ErrorLog:      c.ErrorLog,
		Transport:     localTransport{transport},
		ErrorHandler:  proxyFailed,
	}
	slots := make(chan struct{}, localBodySlots)
	budget := &receiveBudget{limits: c.receive}
	if c.receive == (receiveLimits{}) {
		budget.limits = defaultReceiveLimits
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c.Local == nil {
			proxyFailed(w, r, nil)
			return
		}
		if r.Method == http.MethodGet && (r.URL.Path == "/v1/models" || strings.HasPrefix(r.URL.Path, "/v1/models/")) {
			serveLocalModels(c.Local, w, r)
			return
		}
		query := ""
		switch r.URL.Path {
		case "/v1/messages", "/v1/messages/count_tokens":
			query = "beta=true"
		case "/v1/chat/completions", "/v1/responses":
		default:
			writePathNotServed(w)
			return
		}
		if r.Method != http.MethodPost {
			writePathNotServed(w)
			return
		}
		if r.URL.RawQuery != "" && r.URL.RawQuery != query {
			writeRefused(w, "this query string")
			return
		}
		if len(r.Header.Values("Upgrade")) > 0 {
			writeRefused(w, "a protocol upgrade")
			return
		}
		if len(r.Header.Values("Content-Encoding")) > 0 {
			writeRefused(w, "a Content-Encoding")
			return
		}
		// LiteLLM parses a form type as a form, reading other fields out of
		// the same bytes. The value is checked but never forwarded.
		if ct := r.Header.Values("Content-Type"); len(ct) > 0 {
			if mt, _, err := mime.ParseMediaType(ct[0]); len(ct) != 1 || err != nil || mt != "application/json" {
				writeRefused(w, "a Content-Type other than application/json")
				return
			}
		}
		// Refused here, before the body is read; asked again before it is
		// forwarded, since receiving one can take a minute.
		if _, ok := c.localKey(); !ok {
			writeNoLocalKey(w)
			return
		}
		body, ok := receiveLocal(w, r, budget, slots)
		if !ok {
			return
		}
		if body.err != nil {
			writeBadRequest(w, http.StatusBadRequest, body.err.Error())
			return
		}
		if body.refused != "" {
			writeRefused(w, body.refused)
			return
		}
		// LiteLLM splits a comma name and calls each part.
		allowed := false
		if !strings.Contains(body.model, ",") {
			var err error
			if allowed, err = c.Local.Allowed(r.Context(), body.model); err != nil {
				proxyFailed(w, r, nil)
				return
			}
		}
		if !allowed {
			writeUnknownModel(w, body.model)
			return
		}
		key, ok := c.localKey()
		if !ok {
			writeNoLocalKey(w)
			return
		}
		proxy.ServeHTTP(w, localRequest(r.WithContext(context.WithValue(r.Context(), localKeyKey{}, key)), body.out))
	})
}

// localRequest is r with only the listed headers, no query, and body.
func localRequest(r *http.Request, body []byte) *http.Request {
	out := r.Clone(r.Context())
	out.URL.RawQuery, out.URL.ForceQuery = "", false
	out.Header = http.Header{"Content-Type": {"application/json"}, "Accept-Encoding": {"identity"}}
	for name, vs := range r.Header {
		keep, id := localHeader(name)
		if !keep {
			continue
		}
		vs = slices.Clone(vs)
		for i, v := range vs {
			if id && v != "" {
				vs[i] = scopedID(TokenName(r.Context()), v)
			}
		}
		out.Header[name] = vs
	}
	out.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
	out.Body, _ = out.GetBody()
	out.ContentLength = int64(len(body))
	out.TransferEncoding, out.Trailer = nil, nil
	return out
}

// serveLocalModels answers the model list, or one model, from the policy:
// LiteLLM's own list names every model of the host.
func serveLocalModels(p LocalPolicy, w http.ResponseWriter, r *http.Request) {
	id, one := strings.CutPrefix(r.URL.Path, "/v1/models/")
	if !modelsQuery.MatchString(r.URL.RawQuery) {
		writeRefused(w, "this query string")
		return
	}
	ids, err := p.Models(r.Context())
	if err != nil {
		proxyFailed(w, r, nil)
		return
	}
	type model struct {
		ID      string `json:"id"`
		Object  string `json:"object"`
		Created int64  `json:"created"`
		OwnedBy string `json:"owned_by"`
	}
	entry := func(id string) model { return model{ID: id, Object: "model", OwnedBy: "wt"} }
	var answer any
	if one {
		if !slices.Contains(ids, id) {
			writeUnknownModel(w, id)
			return
		}
		answer = entry(id)
	} else {
		data := make([]model, 0, len(ids))
		for _, id := range ids {
			data = append(data, entry(id))
		}
		answer = struct {
			Object string  `json:"object"`
			Data   []model `json:"data"`
		}{"list", data}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(answer)
}

func writePathNotServed(w http.ResponseWriter) {
	writeError(w, http.StatusNotFound, modelapi.GatewayErrorObject{
		Message: modelapi.MsgPathNotServed, Type: modelapi.TypeInvalidRequest, Code: modelapi.CodeNotFound,
	})
}

func writeRefused(w http.ResponseWriter, what string) {
	writeForbidden(w, modelapi.MsgLocalOnlyRefused+what, modelapi.CodeLocalOnlyRefused)
}

func writeBadRequest(w http.ResponseWriter, status int, msg string) {
	writeError(w, status, modelapi.GatewayErrorObject{Message: msg, Type: modelapi.TypeInvalidRequest, Code: modelapi.CodeBadRequest})
}

// writeUnknownModel is the one answer for a model the token may not use,
// whether it is a cloud model or no model at all.
func writeUnknownModel(w http.ResponseWriter, id string) {
	writeError(w, http.StatusNotFound, modelapi.GatewayErrorObject{
		Message: "unknown model " + quoted(id), Type: modelapi.TypeInvalidRequest, Code: modelapi.CodeUnknownModel,
	})
}

// localTransport filters what LiteLLM answers a local-only request. Its error
// texts list other deployments and its headers the host key's spend, so
// errors are written anew and only the headers a client needs are kept.
type localTransport struct{ next http.RoundTripper }

var responseHeaders = []string{"Content-Type", "Cache-Control", "Date"}

var digits = regexp.MustCompile(`^[0-9]{1,6}$`)

func (t localTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.next.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	// A new response, so nothing of the old one (a trailer, say) comes along.
	out := &http.Response{
		StatusCode: resp.StatusCode, Proto: resp.Proto, ProtoMajor: resp.ProtoMajor, ProtoMinor: resp.ProtoMinor,
		Header: http.Header{}, Request: r, Body: resp.Body, ContentLength: -1,
	}
	for _, name := range responseHeaders {
		if vs := resp.Header.Values(name); len(vs) > 0 {
			out.Header[name] = vs
		}
	}
	// The path is still the client's here unless the upstream has a base path.
	wire := wireOf(r.URL.Path)
	replace := func(status int, overflow bool) (*http.Response, error) {
		resp.Body.Close()
		b := wire.errorBody(status, overflow)
		out.StatusCode, out.ContentLength = status, int64(len(b))
		out.Header = http.Header{"Content-Type": {"application/json"}, "Content-Length": {strconv.Itoa(len(b))}}
		if ra := resp.Header.Get("Retry-After"); digits.MatchString(ra) {
			out.Header.Set("Retry-After", ra)
		}
		out.Body = io.NopCloser(bytes.NewReader(b))
		return out, nil
	}
	if resp.StatusCode >= 400 {
		text, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return replace(resp.StatusCode, isOverflow(resp.StatusCode, text))
	}
	if enc := resp.Header.Get("Content-Encoding"); resp.StatusCode < 200 || resp.StatusCode >= 300 || enc != "" && enc != "identity" {
		return replace(http.StatusBadGateway, false)
	}
	switch mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mt {
	case "text/event-stream":
		out.Body = &eventFilter{src: resp.Body, r: bufio.NewReader(resp.Body), wire: wire, max: maxInferenceBody}
		return out, nil
	case "application/json":
		b, err := io.ReadAll(io.LimitReader(resp.Body, maxInferenceBody+1))
		if err != nil {
			resp.Body.Close()
			return nil, err
		}
		if len(b) > maxInferenceBody {
			return replace(http.StatusBadGateway, false)
		}
		if failed(b) {
			if isOverflow(errorStatus(b), b) {
				return replace(http.StatusBadRequest, true)
			}
			return replace(http.StatusBadGateway, false)
		}
		resp.Body.Close()
		out.Body, out.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
		out.Header.Set("Content-Length", strconv.Itoa(len(b)))
		return out, nil
	}
	return replace(http.StatusBadGateway, false)
}

// wire is one of the three API shapes an error is written in.
type wire int

const (
	wireChat wire = iota
	wireMessages
	wireResponses
)

func wireOf(path string) wire {
	switch {
	case strings.HasSuffix(path, "/v1/messages"), strings.HasSuffix(path, "/v1/messages/count_tokens"):
		return wireMessages
	case strings.HasSuffix(path, "/v1/responses"):
		return wireResponses
	}
	return wireChat
}

// codeOverflow and msgOverflow are what agents recognise as a prompt that does
// not fit: claude, opencode and pi match the message, OpenAI clients the code.
const (
	codeOverflow = "context_length_exceeded"
	msgOverflow  = "prompt is too long: it does not fit the model's context window"
)

var overflowTexts = []string{
	"contextwindowexceeded", codeOverflow, "prompt is too long", "maximum context length",
	"exceeds the context window", "exceeds the available context size", "exceed context limit",
}

// isOverflow tells whether an upstream error is about the prompt's length. A
// status that means something else to an agent is never read as one.
func isOverflow(status int, text []byte) bool {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusTooManyRequests, http.StatusServiceUnavailable, 529:
		return false
	}
	low := bytes.ToLower(text)
	return slices.ContainsFunc(overflowTexts, func(s string) bool { return bytes.Contains(low, []byte(s)) })
}

// upstreamError is the gateway's own words for an upstream status.
func upstreamError(status int, overflow bool) modelapi.GatewayErrorObject {
	e := modelapi.GatewayErrorObject{Message: "the model server's proxy could not complete the request", Type: modelapi.TypeAPI, Code: strconv.Itoa(status)}
	switch {
	case overflow:
		e.Message, e.Type, e.Code = msgOverflow, modelapi.TypeInvalidRequest, codeOverflow
	case status == http.StatusUnauthorized:
		e.Message, e.Type = "the model server's proxy did not accept the host's key", modelapi.TypeAuthentication
	case status == http.StatusForbidden:
		e.Message, e.Type = "the model server's proxy refused the request", modelapi.TypePermission
	case status == http.StatusNotFound:
		e.Message, e.Type = "the model is not available on the model server's proxy", "not_found_error"
	case status == http.StatusRequestEntityTooLarge:
		e.Message, e.Type = "the request is too large for the model server's proxy", "request_too_large"
	case status == http.StatusTooManyRequests:
		e.Message, e.Type = "the model is busy or cooling down after errors; try again later", "rate_limit_error"
	case status == 529:
		e.Message, e.Type = "the model is overloaded; try again later", "overloaded_error"
	case status < 500:
		e.Message, e.Type = "the model or the model server's proxy rejected the request", modelapi.TypeInvalidRequest
	}
	return e
}

// errorBody is the JSON body of an error response.
func (wr wire) errorBody(status int, overflow bool) []byte {
	e := upstreamError(status, overflow)
	var v any = modelapi.GatewayError{Error: e}
	if wr == wireMessages {
		v = anthropicError{"error", e}
	}
	b, _ := json.Marshal(v)
	return b
}

// anthropicError is the Anthropic error shape, with our code as an extra.
type anthropicError struct {
	Type  string                      `json:"type"`
	Error modelapi.GatewayErrorObject `json:"error"`
}

// errorEvent is an error inside a stream. On the responses wire it is always a
// response.failed: codex (0.169.0, tried) shows that event's message, and
// drops the one of an error event as a stream that merely broke off.
func (wr wire) errorEvent(status int, overflow bool) []byte {
	switch wr {
	case wireResponses:
		b, _ := json.Marshal(map[string]any{"type": "response.failed", "response": map[string]any{
			"id": "resp_failed", "object": "response", "status": "failed", "output": []any{}, "error": upstreamError(status, overflow),
		}})
		return []byte("event: response.failed\ndata: " + string(b) + "\n\n")
	case wireMessages:
		return []byte("event: error\ndata: " + string(wr.errorBody(status, overflow)) + "\n\n")
	}
	return []byte("data: " + string(wr.errorBody(status, overflow)) + "\n\n")
}

// failed tells whether a JSON reply or event reports an error: an error or
// FastAPI detail member at the top or in the objects that carry one, a failed
// state, or anything that is not a JSON object, since every reply of these
// wires is one. Members are read by exact key, so none hides behind another
// spelled alike.
func failed(b []byte) bool {
	var v map[string]json.RawMessage
	if json.Unmarshal(b, &v) != nil || v == nil {
		return true
	}
	if holdsError(v) {
		return true
	}
	for _, k := range []string{"response", "delta", "message"} {
		if holdsError(rawObject(v[k])) {
			return true
		}
	}
	var details struct {
		Reason string `json:"reason"`
	}
	if raw := rawObject(v["response"])["incomplete_details"]; raw != nil {
		if json.Unmarshal(raw, &details) != nil || !plainWord.MatchString(details.Reason) {
			return true
		}
	}
	var choices []map[string]json.RawMessage
	_ = json.Unmarshal(v["choices"], &choices)
	return slices.ContainsFunc(choices, func(c map[string]json.RawMessage) bool {
		return holdsError(c) || holdsError(rawObject(c["delta"])) || holdsError(rawObject(c["message"]))
	})
}

var plainWord = regexp.MustCompile(`^[a-z_.]{0,64}$`)

func rawObject(raw json.RawMessage) (o map[string]json.RawMessage) {
	_ = json.Unmarshal(raw, &o)
	return o
}

func holdsError(o map[string]json.RawMessage) bool {
	for k, raw := range o {
		switch strings.ToLower(k) {
		case "error", "detail":
			if string(raw) != "null" {
				return true
			}
		case "type", "status":
			switch string(raw) {
			case `"error"`, `"response.failed"`, `"failed"`:
				return true
			}
		}
	}
	return false
}

// errorStatus is the HTTP status an error in a stream or a 200 reply stands
// for: LiteLLM puts it in error.code, a backend's own error may only have a
// type or a code word. 500 when nothing says.
func errorStatus(b []byte) int {
	top := rawObject(b)
	for _, o := range []map[string]json.RawMessage{rawObject(top["error"]), rawObject(rawObject(top["response"])["error"]), top} {
		for _, k := range []string{"code", "status", "type"} {
			word := strings.Trim(string(o[k]), `"`)
			if n, _ := strconv.Atoi(word); n >= 400 && n <= 599 {
				return n
			}
			switch word {
			case "authentication_error", "invalid_api_key":
				return http.StatusUnauthorized
			case "permission_error":
				return http.StatusForbidden
			case "not_found_error":
				return http.StatusNotFound
			case "rate_limit_error", "rate_limit_exceeded", "insufficient_quota":
				return http.StatusTooManyRequests
			case "overloaded_error", "server_is_overloaded", "slow_down":
				return 529
			case "invalid_request_error", codeOverflow:
				return http.StatusBadRequest
			}
		}
	}
	return http.StatusInternalServerError
}

// eventFilter passes a server-sent event stream through one event at a time,
// writing an error event anew. Read never returns part of an event before the
// event is known to be clean, and returns each as soon as it is complete. An
// event over max bytes ends the stream with an error event.
type eventFilter struct {
	src  io.Closer
	r    *bufio.Reader
	wire wire
	max  int
	out  []byte
	err  error
}

func (f *eventFilter) Close() error { return f.src.Close() }

func (f *eventFilter) Read(p []byte) (int, error) {
	for len(f.out) == 0 {
		if f.err != nil {
			return 0, f.err
		}
		f.next()
	}
	n := copy(p, f.out)
	f.out = f.out[n:]
	return n, nil
}

// next reads one event, up to and with its blank line, into out.
func (f *eventFilter) next() {
	var event []byte
	for start := 0; ; {
		chunk, err := f.r.ReadSlice('\n')
		event = append(event, chunk...)
		if len(event) > f.max {
			f.out, f.err = f.wire.errorEvent(http.StatusBadGateway, false), io.EOF
			return
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			f.err = err
			break
		}
		if len(bytes.TrimRight(event[start:], "\r\n")) == 0 {
			break
		}
		start = len(event)
	}
	f.out = f.filter(event)
}

var plainComment = regexp.MustCompile(`^:[ a-z-]{0,32}$`)

// filter returns event unchanged, without the lines agents have no use for
// (ids, retry times, a comment that is more than a word), or as the gateway's
// own error when it reports one or is not in a shape these wires send. A lone
// CR ends a line for a client, so text holding one is not in that shape.
func (f *eventFilter) filter(event []byte) []byte {
	var kept, data []byte
	odd := false
	for line := range bytes.Lines(event) {
		body := bytes.TrimSuffix(bytes.TrimSuffix(line, []byte("\n")), []byte("\r"))
		if bytes.IndexByte(body, '\r') >= 0 {
			odd = true
		}
		field, value, _ := bytes.Cut(body, []byte(":"))
		value = bytes.TrimPrefix(value, []byte(" "))
		switch string(field) {
		case "": // a blank line, or a comment
			if !plainComment.Match(body) && len(body) > 0 {
				line = []byte(":\n")
			}
		case "event":
			odd = odd || !plainWord.Match(value) || string(value) == "error" || string(value) == "response.failed"
		case "data":
			data = append(append(data, value...), '\n')
		case "id", "retry":
			continue
		default:
			odd = true
		}
		kept = append(kept, line...)
	}
	data = bytes.TrimSpace(data)
	if !odd && (len(data) == 0 || string(data) == "[DONE]" || !failed(data)) {
		return kept
	}
	status := errorStatus(data)
	return f.wire.errorEvent(status, isOverflow(status, data))
}
