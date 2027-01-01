package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

// testEnv is an env with tiny poll intervals and timeouts so polling tests run
// in milliseconds. It also clears the occupant-stopped route hook: the
// injectable cores stay hook-free, so a core-level test never reaches
// config.yaml (the public wrappers are covered in wrappers_test.go instead).
// runOut answers "not stubbed" so a readiness check never shells out to a
// binary on the developer's machine; a test that reads one sets it.
// wiredLimit reports no limit, so the preflight never reads the real sysctl.
func testEnv() *env {
	e := defaultEnv()
	e.onOccupantStopped = nil
	e.runOut = func(context.Context, string, ...string) ([]byte, error) {
		return nil, errors.New("runOut not stubbed")
	}
	e.wiredLimit = func() (int64, bool, error) { return 0, false, nil }
	e.pollInterval = 5 * time.Millisecond
	e.warmupTimeout = 300 * time.Millisecond
	e.loadTimeout = 300 * time.Millisecond
	e.stopTimeout = 200 * time.Millisecond
	e.omlxUnloadTimeout = 200 * time.Millisecond
	e.stopGrace = 100 * time.Millisecond
	e.portUpTimeout = 300 * time.Millisecond
	// Long: a probe that answers returns at once, so the budget costs nothing,
	// but 200 ms was exceeded on a loaded runner (liveServed read the timeout as
	// "unknown" and failed tests that expected a known answer). A test that waits
	// the budget out sets a short one itself.
	e.prebindTimeout = 5 * time.Second
	e.ollamaUnloadTimeout = 20 * time.Millisecond
	return e
}

// TestProbeClassifiesResponses verifies probe's three outcomes: any HTTP
// response (even 404) is "responded"; a stalled listener is "timedOut"; a
// closed port is neither. The distinction matters: "still holds the port" must
// count a stalled listener but not a refused connection.
func TestProbeClassifiesResponses(t *testing.T) {
	e := testEnv()
	ctx := context.Background()

	notFound := httptest.NewServer(http.NotFoundHandler())
	if responded, timedOut := e.probe(ctx, notFound.URL, time.Second); !responded || timedOut {
		t.Errorf("404 server: responded=%v timedOut=%v, want true,false", responded, timedOut)
	}
	notFound.Close()
	if responded, timedOut := e.probe(ctx, notFound.URL, time.Second); responded || timedOut {
		t.Errorf("closed server: responded=%v timedOut=%v, want false,false", responded, timedOut)
	}

	stall := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(300 * time.Millisecond) }))
	defer stall.Close()
	if responded, timedOut := e.probe(ctx, stall.URL, 30*time.Millisecond); responded || !timedOut {
		t.Errorf("stalled server: responded=%v timedOut=%v, want false,true", responded, timedOut)
	}
}

// TestWaitPortOpenAndClosed verifies the two waits: waitPortOpen reports true
// for an answering server and false (no error) after its timeout for a dead
// one; portClosedWithin is the mirror image, and a stalled listener does NOT
// count as closed.
func TestWaitPortOpenAndClosed(t *testing.T) {
	e := testEnv()
	ctx := context.Background()
	up := httptest.NewServer(http.NotFoundHandler())
	defer up.Close()

	if ok, err := e.waitPortOpen(ctx, up.URL, "", 100*time.Millisecond); !ok || err != nil {
		t.Errorf("waitPortOpen(up) = %v, %v", ok, err)
	}
	if closed, err := e.portClosedWithin(ctx, up.URL, "", 60*time.Millisecond); closed || err != nil {
		t.Errorf("portClosedWithin(up) = %v, %v; want false, nil", closed, err)
	}
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	if ok, err := e.waitPortOpen(ctx, dead.URL, "", 60*time.Millisecond); ok || err != nil {
		t.Errorf("waitPortOpen(dead) = %v, %v; want false, nil", ok, err)
	}
	if closed, err := e.portClosedWithin(ctx, dead.URL, "", 100*time.Millisecond); !closed || err != nil {
		t.Errorf("portClosedWithin(dead) = %v, %v; want true, nil", closed, err)
	}
}

// TestWaitsAbortOnCancel verifies a cancelled context ends both waits promptly
// with the context's error — a user pressing cancel during a long start must
// not wait out the 300s model-load budget.
func TestWaitsAbortOnCancel(t *testing.T) {
	e := testEnv()
	up := httptest.NewServer(http.NotFoundHandler())
	defer up.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if _, err := e.portClosedWithin(ctx, up.URL, "", 5*time.Second); !errors.Is(err, context.Canceled) {
		t.Errorf("portClosedWithin err = %v, want context.Canceled", err)
	}
	if _, err := e.waitPortOpen(ctx, "http://127.0.0.1:1/", "", 5*time.Second); !errors.Is(err, context.Canceled) {
		t.Errorf("waitPortOpen err = %v, want context.Canceled", err)
	}
	if time.Since(start) > time.Second {
		t.Errorf("waits took %v after cancel, want prompt return", time.Since(start))
	}
}

type fakeProc struct {
	done bool
	err  error
}

func (f *fakeProc) exited() (bool, error) { return f.done, f.err }

// TestWaitReadyModelsList verifies waitReady returns once /v1/models lists the
// model (lenient prefix match), times out with a clear error when it never
// does, and fails fast with the process's exit error when the serve process
// dies during load instead of waiting out the whole budget.
func TestWaitReadyModelsList(t *testing.T) {
	e := testEnv()
	ctx := context.Background()
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&hits, 1) < 3 {
			_, _ = w.Write([]byte(`{"data":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"org/Qwen3.8"}]}`))
	}))
	defer srv.Close()
	if err := e.waitReady(ctx, "mtplx", nil, "", srv.URL, "Qwen3.8", "", time.Second); err != nil {
		t.Fatalf("waitReady: %v", err)
	}

	never := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"data":[]}`)) }))
	defer never.Close()
	if err := e.waitReady(ctx, "mtplx", nil, "", never.URL, "x", "", 60*time.Millisecond); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Errorf("never-listed err = %v, want timed out", err)
	}

	dead := &fakeProc{done: true, err: errors.New("exit status 3")}
	start := time.Now()
	if err := e.waitReady(ctx, "mtplx", dead, "", never.URL, "x", "", 5*time.Second); err == nil || !strings.Contains(err.Error(), "exited") {
		t.Errorf("dead-proc err = %v, want exited", err)
	}
	if time.Since(start) > time.Second {
		t.Errorf("dead process should fail fast, took %v", time.Since(start))
	}
}

// TestWaitReadyModelsListCountsEveryListedEntry verifies the models-list wait reads a
// family's listing as it always has: an entry flagged "loaded": false still
// counts, since only a family that opts in (FamilySpec.LoadedOnly, sushi, which
// is not waited on this way) reads that flag. A list without the model times
// out.
func TestWaitReadyModelsListCountsEveryListedEntry(t *testing.T) {
	e := testEnv()
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"org/Qwen","loaded":false}]}`))
	}))
	defer srv.Close()
	if err := e.waitReady(ctx, "mtplx", nil, "", srv.URL, "Qwen", "", time.Second); err != nil {
		t.Fatalf("waitReady: %v", err)
	}

	never := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"org/Other"}]}`))
	}))
	defer never.Close()
	if err := e.waitReady(ctx, "mtplx", nil, "", never.URL, "Qwen", "", 60*time.Millisecond); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Errorf("never-listed err = %v, want timed out", err)
	}
}

// TestWarmupSendsOneTokenChatAndWaitsForCompletion verifies warmup polls the
// health URL, POSTs a 1-token chat completion naming the model, and only
// succeeds when the reply carries the chat.completion marker (an early error
// body is retried). A model is "loaded" only when a real completion came back.
func TestWarmupSendsOneTokenChatAndWaitsForCompletion(t *testing.T) {
	e := testEnv()
	var posts int32
	var lastBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &lastBody)
		if atomic.AddInt32(&posts, 1) < 2 {
			http.Error(w, "loading", 503)
			return
		}
		_, _ = w.Write([]byte(`{"object": "chat.completion","choices":[]}`))
	}))
	defer srv.Close()

	if err := e.warmup(context.Background(), srv.URL+"/v1/chat/completions", "m1", srv.URL+"/health", "", time.Second); err != nil {
		t.Fatalf("warmup: %v", err)
	}
	if lastBody["model"] != "m1" || lastBody["max_tokens"] != float64(1) || lastBody["stream"] != false {
		t.Errorf("request body = %v, want model m1, max_tokens 1, stream false", lastBody)
	}
	if atomic.LoadInt32(&posts) != 2 {
		t.Errorf("posts = %d, want 2 (first attempt errored)", posts)
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"error":"no"}`)) }))
	defer bad.Close()
	if err := e.warmup(context.Background(), bad.URL, "m1", bad.URL, "", 80*time.Millisecond); err == nil || !strings.Contains(err.Error(), "warm") {
		t.Errorf("never-completes err = %v, want warm-up failure", err)
	}
}

// TestWarmupRejectsNon2xx verifies a non-2xx answer is not accepted as a
// successful warmup even when its body carries the chat.completion marker, and
// that a non-2xx does not abandon the warmup: the loop retries at least once
// more. Accepting a non-2xx reports a model as resident when it is not, so the
// caller's "ready to use" assumption is wrong on the very next request; and a
// provider whose server is still booting answers 503 for a while, so giving up on
// the first one would turn every normal cold start into a spurious failure. The
// POST counter is what pins that retry: an error substring matches on the first
// attempt too. It pins "retried after the first non-2xx", not retry-to-the-
// deadline (a two-attempt cap would satisfy it); the exact retry count is pinned
// by TestWarmupSendsOneTokenChatAndWaitsForCompletion, whose second POST succeeds.
func TestWarmupRejectsNon2xx(t *testing.T) {
	e := testEnv()
	var posts int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			atomic.AddInt32(&posts, 1)
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"object":"chat.completion"}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer srv.Close()

	if err := e.warmup(context.Background(), srv.URL, "m", srv.URL, "", e.warmupTimeout); err == nil {
		t.Error("warmup must fail on a non-2xx response carrying a chat.completion body")
	}
	// The test env's 300ms window with a 5ms poll interval gives ~60 attempts,
	// and the GET health poll always answers 200, so the loop always reaches the
	// POST: >= 2 cannot flake.
	if got := atomic.LoadInt32(&posts); got < 2 {
		t.Errorf("posts = %d, want >= 2: the loop must retry the non-2xx instead of failing on the first attempt", got)
	}
}

// TestWarmupTimeoutErrorIncludesLastFailureReason pins that a warmup
// timeout's error names the actual reason the last attempt failed, not just
// a generic "failed to warm up" message. Without this, a warmup loop that
// retries against a model the server will never serve (e.g. an incomplete
// download the server correctly excludes from /v1/models and 404s) looks
// indistinguishable from "still starting" for the entire warmupTimeout — a
// real incident (omlx, 2026-09-25) needed raw server-log spelunking to find
// the 404's explanation because this reason was being discarded here.
func TestWarmupTimeoutErrorIncludesLastFailureReason(t *testing.T) {
	e := testEnv()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"Model 'm' not found. Available models: other-model"}`))
	}))
	defer srv.Close()

	err := e.warmup(context.Background(), srv.URL+"/v1/chat/completions", "m", srv.URL+"/health", "", e.warmupTimeout)
	if err == nil {
		t.Fatal("warmup: want an error, got nil")
	}
	for _, want := range []string{"404", "not found", "other-model"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("warmup err = %q, want it to contain %q (the server's own explanation)", err.Error(), want)
		}
	}
}

// TestTryChatReasonIsTruncated pins that a large response body embedded in
// tryChat's failure reason is bounded, not copied verbatim — a warmup
// failure against a server returning an HTML error page or a large JSON
// blob must not balloon the caller's final error message.
func TestTryChatReasonIsTruncated(t *testing.T) {
	e := testEnv()
	big := strings.Repeat("x", 10_000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(big))
	}))
	defer srv.Close()

	ok, _, reason := e.tryChat(context.Background(), srv.URL, "", []byte(`{}`), chatRequestTimeout)
	if ok {
		t.Fatal("tryChat: want ok=false for a 500 response")
	}
	if len(reason) > 400 {
		t.Errorf("reason length = %d, want it truncated well under the 10,000-byte body (max 300 chars of body plus a short prefix)", len(reason))
	}
}

// TestTruncateForErrorRespectsUTF8Boundary pins that truncating at the
// 300-byte limit never splits a multibyte rune (code review finding,
// 2026-09-25): a naive byte slice at exactly the wrong offset would leave
// invalid UTF-8 in the error text a caller might print or log verbatim.
func TestTruncateForErrorRespectsUTF8Boundary(t *testing.T) {
	// A single-byte prefix shifts every subsequent 3-byte rune ("★") off a
	// multiple-of-3 boundary, so the naive s[:300] cut lands one byte inside
	// a rune (300-1=299, and 299 is not a multiple of 3) instead of
	// harmlessly on a rune boundary.
	body := "x" + strings.Repeat("★", 200) // 601 bytes
	got := truncateForError([]byte(body))
	if !utf8.ValidString(got) {
		t.Fatalf("truncateForError result is not valid UTF-8: %q", got)
	}
}

// TestTruncateForErrorCollapsesWhitespace pins that embedded newlines and
// other whitespace runs are collapsed to single spaces (code review finding,
// 2026-09-25): the function's own doc comment promises a "readable
// one-liner", but an HTML error page or a formatted stack trace body would
// otherwise carry its original line breaks straight into the caller's
// single-line error message.
func TestTruncateForErrorCollapsesWhitespace(t *testing.T) {
	body := "line one\nline two\n\tindented line three"
	got := truncateForError([]byte(body))
	if strings.ContainsAny(got, "\n\t") {
		t.Fatalf("truncateForError result still contains a newline or tab: %q", got)
	}
	want := "line one line two indented line three"
	if got != want {
		t.Errorf("truncateForError(%q) = %q, want %q", body, got, want)
	}
}

// TestWarmupHealthCheckNeverRespondingReasonIsDistinct pins that a server
// whose health endpoint never answers reports that specifically, not a
// generic or stale chat-completion reason — a cold-starting server's
// eventual timeout error should say "did not respond", not misattribute the
// failure to whatever tryChat last returned in an earlier iteration.
func TestWarmupHealthCheckNeverRespondingReasonIsDistinct(t *testing.T) {
	e := testEnv()
	err := e.warmup(context.Background(), "http://127.0.0.1:1/chat", "m", "http://127.0.0.1:1/health", "", e.warmupTimeout)
	if err == nil {
		t.Fatal("warmup: want an error when the health endpoint never responds")
	}
	if !strings.Contains(err.Error(), "did not respond") {
		t.Errorf("warmup err = %q, want it to contain \"did not respond\"", err.Error())
	}
}

// TestWarmupStaleChatReasonReplacedByHealthReason pins the other half of the
// distinct-reason contract (code review finding, 2026-09-25): a chat
// failure's reason must not linger in the final error once the server goes
// away entirely. The health endpoint answers normally until the first chat
// request fails (404), then starts refusing every connection — without
// warmup overwriting lastReason on every iteration (not just chat
// failures), the final timeout error would misleadingly still say "not
// found" for a server that has, by the time warmup gives up, been down for
// most of the timeout window.
func TestWarmupStaleChatReasonReplacedByHealthReason(t *testing.T) {
	e := testEnv()
	var down int32
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		if atomic.LoadInt32(&down) == 1 {
			// Simulate the server going away: hijack and close the raw
			// connection with no response, so the client sees a connection
			// error rather than a slow-but-valid HTTP response.
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					conn.Close()
					return
				}
			}
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/chat", func(w http.ResponseWriter, r *http.Request) {
		atomic.StoreInt32(&down, 1)
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"Model 'm' not found"}`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	err := e.warmup(context.Background(), srv.URL+"/chat", "m", srv.URL+"/health", "", e.warmupTimeout)
	if err == nil {
		t.Fatal("warmup: want an error, got nil")
	}
	if !strings.Contains(err.Error(), "did not respond") {
		t.Errorf("warmup err = %q, want it to contain \"did not respond\" (the health reason must win once the server stops answering)", err.Error())
	}
	if strings.Contains(err.Error(), "not found") {
		t.Errorf("warmup err = %q, want it to NOT still carry the earlier chat-completion reason after the health check started failing", err.Error())
	}
}

// authRecorder answers every request — 401 unless it carries "Bearer <key>",
// then a /v1/models body listing ids — and records each request's
// Authorization header.
type authRecorder struct {
	mu   sync.Mutex
	key  string
	ids  []string
	seen []string
}

func (a *authRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	a.seen = append(a.seen, r.Header.Get("Authorization"))
	a.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+a.key {
		http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
		return
	}
	data := []map[string]string{}
	for _, id := range a.ids {
		data = append(data, map[string]string{"id": id})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

func (a *authRecorder) headers() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.seen...)
}

// TestProbeKeyedSendsBearerAndPlainProbeSendsNone pins both halves of the
// key on the liveness probes: probeKeyed (and the waits built on it) send
// "Bearer <key>", while probe — and a wait given no key — send no
// Authorization header at all, so a provider with no secret_ref is probed
// exactly as before.
func TestProbeKeyedSendsBearerAndPlainProbeSendsNone(t *testing.T) {
	e := testEnv()
	ctx := context.Background()
	rec := &authRecorder{key: "k"}
	srv := httptest.NewServer(rec)
	defer srv.Close()

	if responded, _ := e.probeKeyed(ctx, srv.URL, "k", time.Second); !responded {
		t.Fatal("probeKeyed did not respond")
	}
	if responded, _ := e.probe(ctx, srv.URL, time.Second); !responded {
		t.Fatal("probe did not respond")
	}
	if ok, err := e.waitPortOpen(ctx, srv.URL, "k", 100*time.Millisecond); !ok || err != nil {
		t.Fatalf("waitPortOpen = %v, %v", ok, err)
	}
	if ok, err := e.waitPortOpen(ctx, srv.URL, "", 100*time.Millisecond); !ok || err != nil {
		t.Fatalf("waitPortOpen(no key) = %v, %v", ok, err)
	}
	want := []string{"Bearer k", "", "Bearer k", ""}
	if got := rec.headers(); !reflect.DeepEqual(got, want) {
		t.Errorf("Authorization headers = %q, want %q", got, want)
	}
}

// TestWaitReadyModelsListWithKey verifies waitReady asks a keyed server with the
// key and returns once the model is listed, and that a key the server turns
// away (401) ends the wait at once with *KeyRefusedError{KeySent: true}: no
// amount of polling changes that answer, so waiting out the load budget only
// hides the cause. With no key, a 401 keeps the old behavior (poll to the
// timeout).
func TestWaitReadyModelsListWithKey(t *testing.T) {
	e := testEnv()
	ctx := context.Background()
	rec := &authRecorder{key: "k", ids: []string{"org/Qwen3.8"}}
	srv := httptest.NewServer(rec)
	defer srv.Close()

	if err := e.waitReady(ctx, "mtplx", nil, "", srv.URL, "Qwen3.8", "k", time.Second); err != nil {
		t.Fatalf("waitReady(right key): %v", err)
	}
	if got := rec.headers(); len(got) == 0 || got[0] != "Bearer k" {
		t.Errorf("Authorization = %q, want Bearer k", got)
	}

	start := time.Now()
	err := e.waitReady(ctx, "mtplx", nil, "", srv.URL, "Qwen3.8", "wrong", 5*time.Second)
	var kr *KeyRefusedError
	if !errors.As(err, &kr) || !kr.KeySent || kr.URL != srv.URL {
		t.Errorf("waitReady(wrong key) = %v, want *KeyRefusedError{URL, KeySent: true}", err)
	}
	if time.Since(start) > time.Second {
		t.Errorf("a refused key should end the wait at once, took %v", time.Since(start))
	}

	if err := e.waitReady(ctx, "mtplx", nil, "", srv.URL, "Qwen3.8", "", 60*time.Millisecond); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Errorf("waitReady(no key) = %v, want timed out", err)
	}
}

// TestTryChatHonoursItsTimeout pins that the per-request cap is the caller's
// argument, not a hard-coded 120 s: a model that takes longer to answer than
// the cap fails the attempt with a deadline reason, and the same server
// succeeds under a roomier cap. Sushi's cold load needs a per-spec budget.
func TestTryChatHonoursItsTimeout(t *testing.T) {
	e := testEnv()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte(`{"object":"chat.completion"}`))
	}))
	defer srv.Close()

	ok, _, reason := e.tryChat(context.Background(), srv.URL, "", []byte(`{}`), 50*time.Millisecond)
	if ok {
		t.Fatal("tryChat with a 50ms cap: want ok=false against a 300ms handler")
	}
	if !strings.Contains(reason, "deadline") && !strings.Contains(reason, "timeout") {
		t.Errorf("reason = %q, want it to mention the deadline or timeout", reason)
	}
	if ok, _, reason := e.tryChat(context.Background(), srv.URL, "", []byte(`{}`), 5*time.Second); !ok {
		t.Errorf("tryChat with a 5s cap: want ok=true, got reason %q", reason)
	}
}

// TestWarmupForNeverRunsPastItsWindow verifies a chat request begun late in
// the warmup window is capped at the time left, so a budget of N seconds is
// at most N seconds and not N plus one more full request. The server answers
// the chat only after 3 s; with a 300 ms window and a 10 s request cap the
// warmup must give up in about 300 ms.
func TestWarmupForNeverRunsPastItsWindow(t *testing.T) {
	e := testEnv()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			select {
			case <-time.After(3 * time.Second):
			case <-r.Context().Done():
			}
		}
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer srv.Close()
	start := time.Now()
	err := e.warmupFor(context.Background(), srv.URL+"/v1/chat/completions", "m", srv.URL+"/health", "", 300*time.Millisecond, 10*time.Second)
	if err == nil {
		t.Fatal("warmup of a server that never answers succeeded")
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("warmup took %v with a 300ms window", took)
	}
}
