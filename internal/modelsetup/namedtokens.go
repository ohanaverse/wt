package modelsetup

import (
	"context"
	"strings"

	"github.com/ohanaverse/wt/internal/modelping"
	"github.com/ohanaverse/wt/internal/tokenfile"
)

// GenerateToken is a fresh token from the host's random source, the one
// setup and rotate use, for `wt-model token add`.
func GenerateToken(env Env) (string, error) { return newToken(env) }

// ServerEndpoint is the endpoint of the running model server carrying tok as
// its bearer: the runtime record's (TLS fields included) when one was read,
// else the plist's --listen with the home's [gateway] TLS setting. A reason
// (never the token) says why there is none.
func ServerEndpoint(env Env, st ServiceState, tok string) (modelping.Endpoint, string) {
	switch {
	case st.Record.Seen:
		ep, err := st.Record.Record.Endpoint(tok)
		if err != nil {
			return modelping.Endpoint{}, err.Error()
		}
		return ep, ""
	case st.Agent.Listen != "":
		return noRecordEndpoint(env, st.Agent.Listen, tok)
	}
	return modelping.Endpoint{}, "no runtime record and no listen address in the plist"
}

// ListenOf is the address the model server listens on, from the runtime
// record, else the plist; "" when neither names one.
func ListenOf(st ServiceState) string {
	if st.Record.Seen && st.Record.Record.Listen != "" {
		return st.Record.Record.Listen
	}
	return st.Agent.Listen
}

// ProbeToken pings the running server with tok and says whether it accepts
// it: HoldsYes, HoldsNo (the server answered 401) or HoldsUnreachable with a
// clean reason (no server, wrong kind of server, TLS trouble). tok is never
// put in the reason. On HoldsYes the grants are the ones the server reports
// for tok, nil when it sent none (a server older than the field).
func ProbeToken(ctx context.Context, env Env, st ServiceState, tok string) (HoldsState, string, *tokenfile.Grants) {
	scrub := func(s string) string {
		s = modelping.Clean(s)
		if tok != "" {
			s = strings.ReplaceAll(s, tok, "[token]")
		}
		return s
	}
	ep, reason := ServerEndpoint(env, st, tok)
	if reason != "" {
		return HoldsUnreachable, scrub(reason), nil
	}
	p, kind, msg, err := env.Net.Ping(ctx, ep)
	if err == nil {
		var g *tokenfile.Grants
		if p.TokenGrants != nil {
			g = &tokenfile.Grants{HeaderMode: p.TokenGrants.HeaderMode, Admin: p.TokenGrants.Admin, LocalOnly: p.TokenGrants.LocalOnly}
		}
		return HoldsYes, "", g
	}
	if kind == modelping.KindUnauthorized {
		return HoldsNo, "", nil
	}
	if msg == "" {
		msg = err.Error()
	}
	return HoldsUnreachable, scrub(msg), nil
}
