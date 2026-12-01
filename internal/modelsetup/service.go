package modelsetup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/modelmode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelping"
	"github.com/ohanaverse/local-ai-setup/wt/internal/servestate"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tokenfile"
)

// ServiceLabel is the model server LaunchAgent's Label, under the name the
// service engine (restart, rotate) uses. It is AgentLabel, not a second label.
const ServiceLabel = AgentLabel

// ServiceOp is what a service plan does to the running model server.
type ServiceOp string

const (
	// OpRestart restarts the server so it loads what is on disk.
	OpRestart ServiceOp = "restart"
	// OpRotate replaces the token file and restarts the server.
	OpRotate ServiceOp = "rotate"
)

// ServiceWant is what a caller asks the service engine for.
type ServiceWant struct {
	Op ServiceOp
	// Reload asks for a bootout and bootstrap instead of a kickstart.
	Reload bool
	// NoRestart (rotate only) replaces the token file and leaves the server
	// running on the old one.
	NoRestart bool
}

// SessionsOutcome says what ObserveService learned about the server's client
// sessions.
type SessionsOutcome int

const (
	// SessionsNoServer: no runtime record was read, so no server to ask.
	SessionsNoServer SessionsOutcome = iota
	// SessionsStale: the record names a process that is not running.
	SessionsStale
	// SessionsCounted: the live server answered; Total and Models are set.
	SessionsCounted
	// SessionsRefused: the live server answered 401 to the record's token
	// (the usual state after a hand rotation: the file changed and the
	// running server still holds the old token).
	SessionsRefused
	// SessionsUnread: the live server could not be asked or did not answer;
	// its client sessions are unknown, never "none". Reason says why.
	SessionsUnread
)

// SessionsState is the live client sessions of the server, read once.
type SessionsState struct {
	Outcome SessionsOutcome
	// Total is the sum of the counts and Models the count by model id
	// (SessionsCounted only; a model with no session is absent).
	Total  int
	Models map[string]int
	// Reason is one clean line, set only for SessionsUnread.
	Reason string
}

// RecordState is the runtime record serve.json as read.
type RecordState struct {
	Seen   bool
	Record servestate.Record
	// Err is why the record could not be read (Seen is then false).
	Err string
	// Alive is whether the record's pid is running; false with no record.
	Alive bool
}

// TokenFileState describes the token file as serve would load it. It never
// holds the token: the value is parsed, checked and dropped.
type TokenFileState struct {
	Path   string
	Exists bool
	// Problem is one clean line with its way out; "" means serve would load
	// the file.
	Problem string
	// Kind is the failed check when HasKind.
	Kind    tokenfile.Kind
	HasKind bool
	Perm    os.FileMode
	ModTime time.Time
	// Fingerprint and Short are filled by a later change; empty for now.
	Fingerprint string
	Short       bool
}

// ServiceState is everything the service engine plans from, read once and
// with no side effect.
type ServiceState struct {
	Platform Platform
	Agent    AgentState
	Record   RecordState
	// Token is the plist's --token-file (for a hand-written plist's loaded
	// job, the job's own when launchd names it), else the record's, else
	// DefaultLocalTokenPath.
	Token    TokenFileState
	Sessions SessionsState
	// InSession is true when this process runs inside a session that uses
	// this server (one of the session variables names its address). It
	// warns; it never refuses.
	InSession        bool
	Home, ConfigHome string
	// TLSPair is why serve would refuse to start with the [gateway] key pair
	// (Env.TLSPair, serve's own check); "" when it would load it or none is
	// configured.
	TLSPair string
}

// ServiceObserve says how ObserveService reads. It is empty for now.
type ServiceObserve struct{}

// ObserveService reads the agent, the runtime record, the token file as serve
// will load it, the live client sessions and whether this process is inside a
// session of this server. It writes nothing, holds no token and never pings:
// the sessions seam reads the record's token file itself.
func ObserveService(ctx context.Context, env Env, _ ServiceObserve) ServiceState {
	var st ServiceState
	st.Platform = observePlatform(env)
	st.Agent = observeAgent(ctx, env, st.Platform)

	home, herr := env.Host.Home()
	st.Home = home
	st.ConfigHome = modelmode.ConfigHome(env.Host.Getenv("XDG_CONFIG_HOME"), home, herr)

	rec, seen, rerr := env.Record.Read()
	if rerr != nil {
		st.Record.Err = rerr.Error()
	} else if seen {
		st.Record.Seen, st.Record.Record = true, rec
		st.Record.Alive = env.pidAlive(rec.PID)
	}

	path := st.Agent.TokenFile
	// A hand-written plist is only kickstarted, which re-runs the loaded
	// job's arguments: the token file the new server reads is the job's.
	if !st.Agent.Managed && st.Agent.Job.Loaded {
		if v := flagValue(st.Agent.Job.Arguments, "--token-file"); v != "" {
			path = v
		}
	}
	if path == "" {
		path = st.Record.Record.TokenFile
	}
	if path == "" {
		path = DefaultLocalTokenPath(st.ConfigHome)
	}
	st.Token = readTokenFile(env, path)
	// serve's own check of the [gateway] pair; "" when none is configured.
	if env.TLSPair != nil {
		st.TLSPair = env.TLSPair(env.Host.Now())
	}

	st.Sessions = observeSessions(ctx, env, st.Record)

	for _, listen := range []string{st.Agent.Listen, st.Record.Record.Listen} {
		if listen != "" && insideServerSession(env.Host.Getenv, listen) {
			st.InSession = true
		}
	}
	return st
}

// observeSessions asks the server for its client sessions, once.
func observeSessions(ctx context.Context, env Env, r RecordState) SessionsState {
	switch {
	case !r.Seen:
		return SessionsState{Outcome: SessionsNoServer}
	case !r.Alive:
		return SessionsState{Outcome: SessionsStale}
	}
	counts, err := env.sessions(ctx, r.Record)
	var stale *servestate.StaleError
	var unauth *modelping.UnauthorizedError
	switch {
	case err == nil:
		s := SessionsState{Outcome: SessionsCounted, Models: make(map[string]int, len(counts))}
		for id, n := range counts {
			s.Models[id] = n
			s.Total += n
		}
		return s
	case errors.As(err, &stale):
		return SessionsState{Outcome: SessionsStale}
	case errors.As(err, &unauth):
		return SessionsState{Outcome: SessionsRefused}
	}
	return SessionsState{Outcome: SessionsUnread, Reason: modelping.Clean(err.Error())}
}

// readTokenFile reads the token file through env.FS in tokenfile.Load's
// order: Stat, CheckMode (a loose file is never read), ReadFile, Parse. The
// token is checked and dropped; it reaches no field and no error text.
func readTokenFile(env Env, path string) TokenFileState {
	ts := TokenFileState{Path: path}
	info, err := env.FS.Stat(path)
	if err != nil {
		ts.Kind, ts.HasKind = tokenfile.KindStat, true
		if errors.Is(err, fs.ErrNotExist) {
			ts.Problem = fmt.Sprintf("token file %s does not exist; run wt-model setup", path)
		} else {
			ts.Exists = true
			ts.Problem = tokenProblem(&tokenfile.Error{Path: path, Kind: tokenfile.KindStat, Detail: fsReason(err), Err: err})
		}
		return ts
	}
	ts.Exists, ts.Perm, ts.ModTime = true, info.Mode().Perm(), info.ModTime()
	fail := func(err error) {
		var te *tokenfile.Error
		if errors.As(err, &te) {
			ts.Kind, ts.HasKind = te.Kind, true
		}
		ts.Problem = tokenProblem(err)
	}
	if err := tokenfile.CheckMode(path, ts.Perm); err != nil {
		fail(err)
		return ts
	}
	raw, err := env.FS.ReadFile(path)
	if err != nil {
		fail(&tokenfile.Error{Path: path, Kind: tokenfile.KindRead, Detail: fsReason(err), Err: err})
		return ts
	}
	if _, err := tokenfile.Parse(path, ts.Perm, raw); err != nil {
		fail(err)
	}
	return ts
}

// fsReason is the OS reason of a file call's error without the operation and
// path.
func fsReason(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// tokenProblem is the one-line text of a token file failure, with its way
// out: the loose sentence already holds one; the others get wt-model setup.
func tokenProblem(err error) string {
	msg := modelping.Clean(err.Error())
	var te *tokenfile.Error
	if errors.As(err, &te) && te.Kind == tokenfile.KindLoose {
		return msg
	}
	return msg + "; run wt-model setup"
}

// sessionEnvVars name the model server in the environment of a session that
// uses one.
var sessionEnvVars = []string{"WT_MODEL_URL", "ANTHROPIC_BASE_URL", "OPENAI_BASE_URL", "OPENAI_API_BASE"}

// insideServerSession reports whether any session variable names the server
// bound to listen: the value's host:port equals the address a host command
// dials for listen, or listen itself (loopback names and unspecified hosts
// count alike).
func insideServerSession(getenv func(string) string, listen string) bool {
	want := loopbackNorm(servestate.DialAddr(listen))
	for _, name := range sessionEnvVars {
		v := getenv(name)
		if v == "" {
			continue
		}
		u, err := url.Parse(v)
		if err != nil || u.Hostname() == "" {
			continue
		}
		port := u.Port()
		if port == "" {
			switch u.Scheme {
			case "https":
				port = "443"
			case "http":
				port = "80"
			}
		}
		addr := net.JoinHostPort(u.Hostname(), port)
		if addr == listen || loopbackNorm(addr) == want {
			return true
		}
	}
	return false
}

// loopbackNorm writes a host:port with a loopback or unspecified host (and
// the name localhost) as 127.0.0.1:port; anything else comes back unchanged.
func loopbackNorm(hostport string) string {
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		return hostport
	}
	if ip := net.ParseIP(host); host == "" || host == "localhost" || (ip != nil && ip.IsUnspecified()) {
		return net.JoinHostPort("127.0.0.1", port)
	}
	return hostport
}
