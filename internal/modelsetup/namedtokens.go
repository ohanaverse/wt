package modelsetup

import (
	"context"
	"strings"

	"github.com/ohanaverse/local-ai-setup/wt/internal/modelping"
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
// put in the reason.
func ProbeToken(ctx context.Context, env Env, st ServiceState, tok string) (HoldsState, string) {
	scrub := func(s string) string {
		s = modelping.Clean(s)
		if tok != "" {
			s = strings.ReplaceAll(s, tok, "[token]")
		}
		return s
	}
	ep, reason := ServerEndpoint(env, st, tok)
	if reason != "" {
		return HoldsUnreachable, scrub(reason)
	}
	_, kind, msg, err := env.Net.Ping(ctx, ep)
	if err == nil {
		return HoldsYes, ""
	}
	if kind == modelping.KindUnauthorized {
		return HoldsNo, ""
	}
	if msg == "" {
		msg = err.Error()
	}
	return HoldsUnreachable, scrub(msg)
}
