package modelserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tokenfile"
)

// adminScopeServer is a test server whose store holds the default (admin), a
// second admin token "ops" and "peer", a valid token with no grants.
func adminScopeServer(t *testing.T) (*httptest.Server, *fakeLife) {
	t.Helper()
	f := &fakeLife{snap: serverSnap()}
	s, err := NewServer(Options{
		Listen: "127.0.0.1:0", Token: "unused", IdleGrace: time.Hour,
		Tokens: tokenfile.StaticSource(tokenfile.NewStaticStore(
			tokenfile.Entry{Name: tokenfile.DefaultName, Token: "default-token", HeaderMode: true, Admin: true},
			tokenfile.Entry{Name: "ops", Token: "ops-token", Admin: true},
			tokenfile.Entry{Name: "peer", Token: "peer-token"},
		)),
	}, f.deps(serverCfg()))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return ts, f
}

// TestAdminGatesStopAndCancel pins the admin grant of spec 4.2: a valid token
// without it gets 403 forbidden_scope on POST /control/v1/stop and on
// /jobs/{id}/cancel (before the body is read, so a bad body changes nothing),
// a token with it reaches the handler (the 404 for an unknown job and the 202
// for a stop prove that), and an unknown token is still the generic 401, not
// the 403. It matters because these two calls act on models other clients are
// using, and a peer's own token must not be able to take them away.
func TestAdminGatesStopAndCancel(t *testing.T) {
	ts, f := adminScopeServer(t)
	calls := []struct{ name, path, body string }{
		{"stop", "/control/v1/stop", `{"model":"omlx/a"}`},
		{"stop with a bad body", "/control/v1/stop", `not json`},
		{"cancel", "/control/v1/jobs/nope/cancel", ""},
	}
	for _, c := range calls {
		st, b := callAuth(t, ts, "POST", c.path, c.body, "Bearer peer-token")
		wantAPIError(t, st, b, http.StatusForbidden, modelapi.CodeForbiddenScope)
		st, b = callAuth(t, ts, "POST", c.path, c.body, "Bearer nobody-token")
		wantAPIError(t, st, b, http.StatusUnauthorized, modelapi.CodeUnauthorized)
	}
	// The refused stops submitted nothing.
	time.Sleep(50 * time.Millisecond)
	if got := f.stopped(); len(got) != 0 {
		t.Fatalf("refused stops reached the lifecycle: %+v", got)
	}
	for _, tok := range []string{"default-token", "ops-token"} {
		if st, b := callAuth(t, ts, "POST", "/control/v1/stop", `{"model":"omlx/a"}`, "Bearer "+tok); st != http.StatusAccepted {
			t.Errorf("admin %s stop = %d %s, want 202", tok, st, b)
		}
		st, b := callAuth(t, ts, "POST", "/control/v1/jobs/nope/cancel", "", "Bearer "+tok)
		wantAPIError(t, st, b, http.StatusNotFound, modelapi.CodeUnknownJob)
	}
}

// TestUngrantedTokenKeepsTheRestOfTheControlAPI pins that the admin grant
// gates only stop, cancel and a start that stops others: a token without it still reads the catalog and
// jobs, starts a model, and registers, beats and ends a client session, so a
// peer can work. It matters because a gate that spread to start or sessions
// would lock the peers out the design exists to serve.
func TestUngrantedTokenKeepsTheRestOfTheControlAPI(t *testing.T) {
	ts, _ := adminScopeServer(t)
	auth := "Bearer peer-token"
	for _, p := range []string{"/control/v1/ping", "/control/v1/catalog", "/control/v1/jobs", "/control/v1/profiles"} {
		if st, b := callAuth(t, ts, "GET", p, "", auth); st == http.StatusForbidden || st == http.StatusUnauthorized {
			t.Errorf("GET %s = %d %s, want it open to any valid token", p, st, b)
		}
	}
	if st, b := callAuth(t, ts, "POST", "/control/v1/sessions", `{"id":"s1","models":[]}`, auth); st == http.StatusForbidden || st == http.StatusUnauthorized {
		t.Errorf("register = %d %s, want open", st, b)
	}
	if st, b := callAuth(t, ts, "POST", "/control/v1/sessions/s1/heartbeat", `{"models":[]}`, auth); st == http.StatusForbidden || st == http.StatusUnauthorized {
		t.Errorf("heartbeat = %d %s, want open", st, b)
	}
	if st, b := callAuth(t, ts, "DELETE", "/control/v1/sessions/s1", "", auth); st == http.StatusForbidden || st == http.StatusUnauthorized {
		t.Errorf("end session = %d %s, want open", st, b)
	}
	if st, b := callAuth(t, ts, "POST", "/control/v1/start", `{"model":"omlx/a"}`, auth); st == http.StatusForbidden || st == http.StatusUnauthorized {
		t.Errorf("start = %d %s, want open", st, b)
	}
}

// TestAdminGatesStartThatStopsOthers pins that a start asking to stop other
// models (allow_replace, or others.stop naming a model) needs the admin grant,
// while a plain start and an others.stop of none stay open. It matters because
// start is otherwise a way round the stop gate: a peer's token could stop the
// model another client uses by replacing it.
func TestAdminGatesStartThatStopsOthers(t *testing.T) {
	ts, _ := adminScopeServer(t)
	refused := []string{
		`{"model":"omlx/a","allow_replace":true}`,
		`{"model":"omlx/a","others":{"stop":["omlx/b"]}}`,
	}
	for _, body := range refused {
		st, b := callAuth(t, ts, "POST", "/control/v1/start", body, "Bearer peer-token")
		wantAPIError(t, st, b, http.StatusForbidden, modelapi.CodeForbiddenScope)
		if st, b := callAuth(t, ts, "POST", "/control/v1/start", body, "Bearer ops-token"); st != http.StatusAccepted {
			t.Errorf("admin start %s = %d %s, want 202", body, st, b)
		}
	}
	for _, body := range []string{`{"model":"omlx/a"}`, `{"model":"omlx/a","others":{"stop":[]}}`} {
		if st, b := callAuth(t, ts, "POST", "/control/v1/start", body, "Bearer peer-token"); st != http.StatusAccepted {
			t.Errorf("peer start %s = %d %s, want 202", body, st, b)
		}
	}
}

// TestRequireAdminRefusesWithoutRequireToken pins the fail-closed default: a
// request that never passed requireToken carries no admin flag, so requireAdmin
// refuses it and the handler never runs. It matters because a route wired
// without the token wrapper must not become an open admin route by accident.
func TestRequireAdminRefusesWithoutRequireToken(t *testing.T) {
	ran := false
	h := requireAdmin(func(http.ResponseWriter, *http.Request) { ran = true })
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest("POST", "/control/v1/stop", nil))
	if ran {
		t.Fatal("handler ran without the admin flag")
	}
	wantAPIError(t, rec.Code, rec.Body.Bytes(), http.StatusForbidden, modelapi.CodeForbiddenScope)
}

// TestRegisterRecordsTheAuthenticatedTokenName pins that a session registered
// through POST /control/v1/sessions is counted in the catalog's session_tokens
// under the name of the token that authenticated the request, that a name the
// body claims is ignored (SessionRegister has no such field and an extra key is
// not read), and that the member is an object even with no session. It matters
// because revoke and rotate say which sessions a token's end affects from this
// count, and a client must not be able to name itself as another token.
func TestRegisterRecordsTheAuthenticatedTokenName(t *testing.T) {
	ts, _ := adminScopeServer(t)
	counts := func() map[string]int {
		st, b := callAuth(t, ts, "GET", "/control/v1/catalog", "", "Bearer default-token")
		var c modelapi.Catalog
		if err := json.Unmarshal(b, &c); err != nil || st != 200 {
			t.Fatalf("catalog = %d %s (%v)", st, b, err)
		}
		if c.SessionTokens == nil {
			t.Fatal("session_tokens missing: a reporting server sends an object even when none is live")
		}
		return c.SessionTokens
	}
	if got := counts(); len(got) != 0 {
		t.Fatalf("before any session: %v", got)
	}
	reg := func(tok, body string) {
		t.Helper()
		if st, b := callAuth(t, ts, "POST", "/control/v1/sessions", body, "Bearer "+tok); st != http.StatusNoContent {
			t.Fatalf("register = %d %s", st, b)
		}
	}
	reg("peer-token", `{"id":"s1","models":["omlx/a"]}`)
	reg("peer-token", `{"id":"s2","models":["omlx/a"],"token":"default"}`)
	reg("ops-token", `{"id":"s3","models":["omlx/a"]}`)
	reg("default-token", `{"id":"s4","models":[]}`)
	got := counts()
	if len(got) != 3 || got["peer"] != 2 || got["ops"] != 1 || got["default"] != 1 {
		t.Errorf("session_tokens = %v, want peer:2 ops:1 default:1", got)
	}
}

// TestPingReportsPresentedTokenGrants pins that the ping reports the grants of
// the token that authenticated that very request: an admin-only token gets
// header_mode=false admin=true, a full default both, and a demoted default
// both false. It matters because token status and demote-default read it to
// confirm the server holds what index.toml says.
func TestPingReportsPresentedTokenGrants(t *testing.T) {
	f := &fakeLife{snap: serverSnap()}
	s, err := NewServer(Options{
		Listen: "127.0.0.1:0", Token: "unused", IdleGrace: time.Hour,
		Tokens: tokenfile.StaticSource(tokenfile.NewStaticStore(
			tokenfile.Entry{Name: tokenfile.DefaultName, Token: "default-token"},
			tokenfile.Entry{Name: "ops", Token: "ops-token", Admin: true},
		)),
	}, f.deps(serverCfg()))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	for tok, want := range map[string]modelapi.TokenGrants{
		"ops-token":     {HeaderMode: false, Admin: true},
		"default-token": {HeaderMode: false, Admin: false}, // a demoted default
	} {
		st, b := callAuth(t, ts, "GET", "/control/v1/ping", "", "Bearer "+tok)
		var p modelapi.Ping
		if st != http.StatusOK || json.Unmarshal(b, &p) != nil || p.TokenGrants == nil || *p.TokenGrants != want {
			t.Errorf("%s: status %d body %s, want grants %+v", tok, st, b, want)
		}
	}
}
