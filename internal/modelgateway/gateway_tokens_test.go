package modelgateway

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/tokenfile"
)

const secondSentinel = "wt-SENTINEL-second"

// twoTokenConfig is subConfig with a hand-built two-entry store.
func twoTokenConfig(t *testing.T, up *httptest.Server) Config {
	c := subConfig(t, up, true)
	c.Tokens = tokenfile.StaticSource(tokenfile.NewStaticStore(
		tokenfile.Entry{Name: tokenfile.DefaultName, Token: tokenSentinel, HeaderMode: true, Admin: true},
		tokenfile.Entry{Name: "ci", Token: secondSentinel, HeaderMode: true},
	))
	return c
}

// TestAuthorizationEqualToAnyCurrentTokenRefused pins the any-token guard in
// header mode: an Authorization equal to the second current token, bare or
// Bearer, is refused exactly like one equal to the matched token (the same
// 401), and nothing reaches the upstream. Forwarding headers must never turn
// a refusal into an acceptance.
func TestAuthorizationEqualToAnyCurrentTokenRefused(t *testing.T) {
	up := newHeaderUpstream(t)
	h := New(twoTokenConfig(t, up.srv))
	for _, auth := range []string{secondSentinel, "Bearer " + secondSentinel, tokenSentinel, "Bearer " + tokenSentinel} {
		for _, hdrTok := range []string{tokenSentinel, secondSentinel} {
			hdr := hdrs(TokenHeader, hdrTok)
			hdr.Set("Authorization", auth)
			wantGatewayError(t, "authorization is a current token", serveDirect(h, "/v1/messages", loopbackPeer, hdr, false), 401, errUnauthorized)
		}
	}
	if n := up.calls.Load(); n != 0 {
		t.Errorf("upstream calls %d, want 0", n)
	}
}

// TestGatewayAcceptsEveryCurrentTokenAndNamesIt pins that both tokens of a
// two-entry store authenticate in swap mode (bearer and x-api-key) and a
// third does not, and that the matched name reaches the handler's context.
func TestGatewayAcceptsEveryCurrentTokenAndNamesIt(t *testing.T) {
	up := newHeaderUpstream(t)
	c := twoTokenConfig(t, up.srv)
	var name string
	h := authenticated(c, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { name = TokenName(r.Context()) }))
	for tok, want := range map[string]string{tokenSentinel: "default", secondSentinel: "ci"} {
		for _, key := range []string{"Authorization", "x-api-key"} {
			name = ""
			hdr := http.Header{}
			if key == "Authorization" {
				hdr.Set(key, "Bearer "+tok)
			} else {
				hdr.Set(key, tok)
			}
			if rec := serveDirect(h, "/v1/messages", loopbackPeer, hdr, false); rec.Code != 200 || name != want {
				t.Errorf("%s: status %d name %q, want 200 %q", key, rec.Code, name, want)
			}
		}
	}
	hdr := hdrs("x-api-key", "third")
	wantGatewayError(t, "third token", serveDirect(h, "/v1/messages", loopbackPeer, hdr, false), 401, errUnauthorized)
}
