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

// scopedConfig is a Config whose store holds the default (header mode on) and
// "peer", a valid token with no header_mode grant.
func scopedConfig(t *testing.T, up *httptest.Server, on bool) Config {
	c := subConfig(t, up, on)
	c.Tokens = tokenfile.StaticSource(tokenfile.NewStaticStore(
		tokenfile.Entry{Name: tokenfile.DefaultName, Token: tokenSentinel, HeaderMode: true, Admin: true},
		tokenfile.Entry{Name: "peer", Token: secondSentinel},
	))
	return c
}

// TestHeaderModeNeedsTheGrant pins the grant check of spec 4.2: a valid token
// without header_mode gets 403 subscription_token_scope in the header mode
// whatever the host switch and the peer say (so the answer never depends on
// subscription state or trust), nothing reaches the upstream, and the check
// runs after the token is known, so an unknown token is still a 401. It matters
// because this is what keeps a peer's own token from carrying a login through
// the gateway (#848).
func TestHeaderModeNeedsTheGrant(t *testing.T) {
	for _, on := range []bool{true, false} {
		for _, peer := range []string{loopbackPeer, "203.0.113.9:4000"} {
			for _, tls := range []bool{false, true} {
				up := newHeaderUpstream(t)
				h := New(scopedConfig(t, up.srv, on))
				hdr := hdrs(TokenHeader, secondSentinel, "Authorization", "Bearer sk-ant-oat01-login")
				wantGatewayError(t, "ungranted token", serveDirect(h, "/v1/messages", peer, hdr, tls), 403, errSubScope)
				wantGatewayError(t, "unknown token", serveDirect(h, "/v1/messages", peer, hdrs(TokenHeader, "nope"), tls), 401, errUnauthorized)
				if n := up.calls.Load(); n != 0 {
					t.Errorf("on=%v peer=%s tls=%v: upstream calls %d, want 0", on, peer, tls, n)
				}
			}
		}
	}
}

// TestUngrantedTokenStillServesSwapMode pins that the grant only gates the
// header mode: the same token authenticates a plain Bearer request, so a
// peer's own token keeps working for the open-source models. Without it the
// grant check could be moved ahead of the header test and lock peers out of
// the gateway altogether.
func TestUngrantedTokenStillServesSwapMode(t *testing.T) {
	up := newHeaderUpstream(t)
	h := New(scopedConfig(t, up.srv, true))
	rec := serveDirect(h, "/v1/messages", loopbackPeer, hdrs("Authorization", "Bearer "+secondSentinel), false)
	if rec.Code != 200 {
		t.Fatalf("status %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
}

// TestGrantedTokenKeepsTheOrderBehindIt pins that a token with header_mode
// still meets the later checks in the old order: mode off is 403
// subscription_off, an untrusted peer 403 subscription_insecure. It matters
// because the new grant step sits in front of them: a misplaced check would
// change what the host's own token is told.
func TestGrantedTokenKeepsTheOrderBehindIt(t *testing.T) {
	up := newHeaderUpstream(t)
	h := New(scopedConfig(t, up.srv, false))
	wantGatewayError(t, "mode off", serveDirect(h, "/v1/messages", loopbackPeer, hdrs(TokenHeader, tokenSentinel), false), 403, errSubOff)
	h = New(scopedConfig(t, up.srv, true))
	wantGatewayError(t, "untrusted peer", serveDirect(h, "/v1/messages", "203.0.113.9:4000", hdrs(TokenHeader, tokenSentinel), false), 403, errSubInsecure)
}
