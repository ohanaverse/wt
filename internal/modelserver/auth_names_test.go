package modelserver

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tokenfile"
)

// TestRequireTokenPutsNameInContext pins that the default token reaches the
// handler with the name "default" in the request context, and that a miss is
// the unchanged generic 401 with the handler never run. PR 3/4 read the name
// through TokenName.
func TestRequireTokenPutsNameInContext(t *testing.T) {
	src := tokenfile.StaticSource(tokenfile.NewDefaultStore(testToken))
	var got string
	ran := false
	h := requireToken(src, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ran = true
		got = TokenName(r.Context())
	}))
	req := httptest.NewRequest("GET", "/control/v1/x", nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	h.ServeHTTP(httptest.NewRecorder(), req)
	if !ran || got != tokenfile.DefaultName {
		t.Fatalf("ran=%v name=%q", ran, got)
	}

	ran = false
	rec := httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/control/v1/x", nil)
	req.Header.Set("Authorization", "Bearer nope")
	h.ServeHTTP(rec, req)
	if ran {
		t.Fatal("handler ran on a bad token")
	}
	wantAPIError(t, rec.Code, rec.Body.Bytes(), http.StatusUnauthorized, modelapi.CodeUnauthorized)
}

// TestServerAuthenticatesThroughTokens pins that Options.Tokens, not the
// string Token, decides who is let in: with a hand-built two-entry store both
// tokens reach the control API and a third gets the 401. Serve only supplies
// the default today, so this is what proves the matcher is in the path.
func TestServerAuthenticatesThroughTokens(t *testing.T) {
	f := &fakeLife{snap: serverSnap()}
	s, err := NewServer(Options{
		Listen: "127.0.0.1:0", Token: "ignored-when-tokens-set", IdleGrace: time.Hour,
		Tokens: tokenfile.StaticSource(tokenfile.NewStaticStore(
			tokenfile.Entry{Name: tokenfile.DefaultName, Token: "first-token", Admin: true},
			tokenfile.Entry{Name: "ci", Token: "second-token"},
		)),
	}, f.deps(serverCfg()))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	for _, tok := range []string{"first-token", "second-token"} {
		if st, _ := callAuth(t, ts, "GET", "/control/v1/catalog", "", "Bearer "+tok); st != http.StatusOK {
			t.Errorf("a current token got %d, want 200", st)
		}
	}
	for _, tok := range []string{"third-token", "ignored-when-tokens-set"} {
		st, b := callAuth(t, ts, "GET", "/control/v1/catalog", "", "Bearer "+tok)
		wantAPIError(t, st, b, http.StatusUnauthorized, modelapi.CodeUnauthorized)
	}
}

// TestNewServerRefusesNoToken pins that with neither Token nor Tokens the
// server still refuses to build, naming the token-create recipe.
func TestNewServerRefusesNoToken(t *testing.T) {
	_, err := NewServer(Options{Listen: "127.0.0.1:0", IdleGrace: time.Hour}, Deps{})
	if err == nil {
		t.Fatal("NewServer built without a token")
	}
	if want := tokenCreateCmd; !strings.Contains(err.Error(), want) {
		t.Errorf("error %q lacks the token-create hint", err)
	}
}

// TestGatewayAuthenticatesThroughTokens pins that /v1 takes its tokens from
// Options.Tokens: the second store token reaches the (fake) upstream, the
// ignored string Token and a stranger get 401. Without the Tokens wiring in
// routes() this fails.
func TestGatewayAuthenticatesThroughTokens(t *testing.T) {
	up := newFakeUpstream(t)
	upURL, err := url.Parse(up.URL)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeLife{snap: serverSnap()}
	s, err := NewServer(Options{
		Listen: "127.0.0.1:0", Token: "ignored-when-tokens-set", IdleGrace: time.Hour,
		Upstream: upURL, UpstreamKey: e2eUpstreamKey,
		Tokens: tokenfile.StaticSource(tokenfile.NewStaticStore(
			tokenfile.Entry{Name: tokenfile.DefaultName, Token: "first-token", Admin: true},
			tokenfile.Entry{Name: "ci", Token: "second-token"},
		)),
	}, f.deps(serverCfg()))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	for _, tok := range []string{"first-token", "second-token"} {
		if st, _ := callAuth(t, ts, "POST", "/v1/chat/completions", "{}", "Bearer "+tok); st != http.StatusOK {
			t.Errorf("a current token got %d on /v1, want 200", st)
		}
	}
	for _, tok := range []string{"third-token", "ignored-when-tokens-set", ""} {
		if st, _ := callAuth(t, ts, "POST", "/v1/chat/completions", "{}", "Bearer "+tok); st != http.StatusUnauthorized {
			t.Errorf("token %q got %d on /v1, want 401", tok, st)
		}
	}
}

// TestEmptyTokenNeverAuthenticates pins that a store holding an entry with an
// empty token cannot be served (NewServer refuses it) and that requireToken
// on its own still 401s "Bearer " with an empty value.
func TestEmptyTokenNeverAuthenticates(t *testing.T) {
	src := tokenfile.StaticSource(tokenfile.NewStaticStore(tokenfile.Entry{Name: "blank", Token: ""}))
	if _, err := NewServer(Options{Listen: "127.0.0.1:0", IdleGrace: time.Hour, Tokens: src}, Deps{}); err == nil {
		t.Error("NewServer accepted an empty token entry")
	}
	ran := false
	h := requireToken(src, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { ran = true }))
	req := httptest.NewRequest("GET", "/control/v1/x", nil)
	req.Header.Set("Authorization", "Bearer ")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if ran || rec.Code != http.StatusUnauthorized {
		t.Fatalf("ran=%v code=%d, want 401", ran, rec.Code)
	}
}

// TestNewServerRefusesTokenlessSource pins that a Tokens source with no store
// or no entry is refused like a missing token, not served as "401 for all".
func TestNewServerRefusesTokenlessSource(t *testing.T) {
	for name, src := range map[string]tokenfile.Source{
		"no entries": tokenfile.StaticSource(tokenfile.NewDefaultStore("")),
		"nil store":  tokenfile.StaticSource(nil),
	} {
		if _, err := NewServer(Options{Listen: "127.0.0.1:0", IdleGrace: time.Hour, Tokens: src}, Deps{}); err == nil {
			t.Errorf("%s: NewServer built with no usable token", name)
		}
	}
}
