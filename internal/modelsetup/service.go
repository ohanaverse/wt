package modelsetup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ohanaverse/wt/internal/modelmode"
	"github.com/ohanaverse/wt/internal/modelping"
	"github.com/ohanaverse/wt/internal/servestate"
	"github.com/ohanaverse/wt/internal/tokenfile"
)

// ServiceLabel is the model server LaunchAgent's default Label, under the
// name the service engine (restart, rotate) uses. It is AgentLabel, not a
// second label; the engine acts on Env.ServeLabel (WT_MODEL_LABEL, #796).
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
	// ScanTranscripts (rotate only) adds the agents' transcript directories to
	// the stale-copy scan.
	ScanTranscripts bool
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
	// Total is the larger of the sums of Models and Tokens: a session on two
	// models counts twice in the first, one that lists no model, or only
	// models the server hides from this token, only in the second. Models is
	// the count by model id (SessionsCounted only; a model with no session is
	// absent).
	Total  int
	Models map[string]int
	// Tokens is the count of live sessions by the name of the token that
	// registered each (SessionsCounted and TokensKnown only; a name with none is
	// absent); TokensKnown is false when the server did not report it (one that
	// predates it, or the ask failed), which reads as "unknown", never "none".
	Tokens      map[string]int
	TokensKnown bool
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
	// Symlink is whether Path is a symlink; LinkTarget is where its chain of
	// links ends (followLinks: a link to a link is followed to the first path
	// that is no link), each relative hop resolved against its own link's
	// directory (so it is always absolute), cleaned with modelping.Clean.
	Symlink    bool
	LinkTarget string
	// IsDir is whether Path (followed) is a directory.
	IsDir bool
	// Dangling is whether Path is a symlink whose target does not exist
	// (Exists is still true: the link itself is there).
	Dangling bool
	// LinkLoop is whether Path is a chain of symlinks that never reaches a
	// file: it loops, or is longer than maxLinkHops. LinkTarget is then the
	// first link the chain met twice (or the last one read).
	LinkLoop bool
	// NotOwned is whether the file's owner is not this host's user; an
	// unknown owner counts as owned. It is judged on the followed (Stat)
	// info, so for a symlink it is the target's owner, not the link's:
	// rotate refuses a symlink before it looks at the owner, and for any
	// other path the followed and the link's own owner are the same.
	NotOwned bool
	// Fingerprint (tokenfile.Fingerprint) and Short are filled when the file
	// was read and holds a token. A loose file is never read, so it has
	// neither. The token itself is never stored.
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
	Token TokenFileState
	// HostToken is the token the host authenticates with: the host-only token
	// <dir>/host (tokenfile.HostPathFS over hostTokenDir's directory) when
	// that path exists in any form, else Token itself (equal to it, field for
	// field). Token keeps meaning the file serve reads as `default`: rotate
	// edits and fingerprints Token, never this.
	HostToken TokenFileState
	Sessions  SessionsState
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

// ServiceObserve says how ObserveService reads.
type ServiceObserve struct {
	// SkipSessions leaves the client sessions unasked: a read-only command
	// that only wants the agent, the record and the token file (token
	// status) asks no session endpoint, and Sessions.Outcome stays
	// SessionsNoServer.
	SkipSessions bool
}

// ObserveService reads the agent, the runtime record, the token file as serve
// will load it, the live client sessions and whether this process is inside a
// session of this server. It writes nothing, holds no token and never pings:
// the sessions seam reads the record's token file itself.
func ObserveService(ctx context.Context, env Env, o ServiceObserve) ServiceState {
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

	path := serviceTokenPath(st.Agent, st.Record.Record.TokenFile, st.ConfigHome)
	st.Token = readTokenFile(env, path)
	st.HostToken = st.Token
	dir := hostTokenDir(st.Agent, st.Record.Seen && st.Record.Alive, st.Record.Record.TokenDir, st.ConfigHome)
	if hp := tokenfile.HostPathFS(path, dir, env.FS.Lstat); hp != path {
		st.HostToken = readTokenFile(env, hp)
	}
	// serve's own check of the [gateway] pair; "" when none is configured.
	if env.TLSPair != nil {
		st.TLSPair = env.TLSPair(env.Host.Now())
	}

	if !o.SkipSessions {
		st.Sessions = observeSessions(ctx, env, st.Record)
	}

	for _, listen := range []string{st.Agent.Listen, st.Record.Record.Listen} {
		if listen != "" && insideServerSession(env.Host.Getenv, listen) {
			st.InSession = true
		}
	}
	return st
}

// serviceTokenPath resolves the file the next server start reads: the managed
// plist's --token-file, a hand-written loaded job's argument, the runtime
// record's path, then the local default. Observe and ObserveService share it so
// the Setup tab's rotate key and the rotate plan cannot choose different files.
func serviceTokenPath(agent AgentState, recordToken, configHome string) string {
	if path := namedServiceTokenPath(agent, recordToken); path != "" {
		return path
	}
	return DefaultLocalTokenPath(configHome)
}

// namedServiceTokenPath is serviceTokenPath without the local default: the
// served file as the plist, the loaded job or the runtime record names it, ""
// when none does.
func namedServiceTokenPath(agent AgentState, recordToken string) string {
	path := agent.TokenFile
	// A hand-written plist is only kickstarted, which re-runs the loaded
	// job's arguments: the token file the new server reads is the job's.
	if !agent.Managed && agent.Job.Loaded {
		if v := flagValue(agent.Job.Arguments, "--token-file"); v != "" {
			path = v
		}
	}
	if path == "" {
		path = recordToken
	}
	return path
}

// hostTokenDir is the directory of named client tokens the server reads, where
// the host-only token lives: a live record's token_dir (empty when that server
// reads none: --token-dir "" or an older build, so no host token is used),
// else the --token-dir the next start passes (a hand-written plist's loaded
// job's arguments when launchd gives them, as namedServiceTokenPath reads
// --token-file, else the plist's own; an empty value turns named tokens off
// and a relative one, which serve resolves against launchd's working
// directory, is not guessed at), else the default under the config home. ""
// means no directory: the host uses the token file.
func hostTokenDir(agent AgentState, recordLive bool, recordDir, configHome string) string {
	if recordLive {
		return recordDir
	}
	args := agent.Args
	if !agent.Managed && agent.Job.Loaded && agent.Job.Arguments != nil {
		args = agent.Job.Arguments
	}
	if v, given := flagLookup(args, "--token-dir"); given {
		if !filepath.IsAbs(v) {
			return ""
		}
		return filepath.Clean(v)
	}
	if configHome == "" {
		return ""
	}
	return modelmode.DefaultTokenDir(configHome)
}

// observeSessions asks the server for its client sessions, the counts per model
// and per token from one catalog request.
func observeSessions(ctx context.Context, env Env, r RecordState) SessionsState {
	switch {
	case !r.Seen:
		return SessionsState{Outcome: SessionsNoServer}
	case !r.Alive:
		return SessionsState{Outcome: SessionsStale}
	}
	sum, err := env.sessions(ctx, r.Record)
	var stale *servestate.StaleError
	var unauth *modelping.UnauthorizedError
	switch {
	case err == nil:
		s := SessionsState{Outcome: SessionsCounted, Models: make(map[string]int, len(sum.Models))}
		for id, n := range sum.Models {
			s.Models[id] = n
			s.Total += n
		}
		if sum.Tokens != nil {
			s.Tokens, s.TokensKnown = sum.Tokens, true
			byToken := 0
			for _, n := range sum.Tokens {
				byToken += n
			}
			s.Total = max(s.Total, byToken)
		}
		return s
	case errors.As(err, &stale):
		return SessionsState{Outcome: SessionsStale}
	case errors.As(err, &unauth):
		return SessionsState{Outcome: SessionsRefused}
	}
	return SessionsState{Outcome: SessionsUnread, Reason: modelping.Clean(err.Error())}
}

// maxLinkHops is how many links followLinks reads before it calls a chain a
// loop: macOS's own limit (MAXSYMLINKS) for one path.
const maxLinkHops = 32

// followLinks reads the chain of symlinks that starts at the link path, one
// Readlink per hop, and returns where it ends: the first path that is no link
// (a file, a directory or nothing at all), the absolute path a token written
// through the link would land in. A dotfiles link (stow and friends) is
// relative to its own directory, so each hop is resolved against the
// directory of the link that named it, never left relative: the refusal's way
// out is "set the token file to <target>", and a relative one would be
// resolved by launchd against its own working directory. loop is true when
// the chain meets a link twice or runs past maxLinkHops; target is then the
// link met twice (or the last one read). It reads links only, never a file,
// and avoids EvalSymlinks so the FS seam stays the one way in. A link whose
// text cannot be read ends the chain at the last target known ("" for the
// first).
func followLinks(fsys FS, path string) (target string, loop bool) {
	cur := path
	seen := map[string]bool{filepath.Clean(path): true}
	for range maxLinkHops {
		next, err := fsys.Readlink(cur)
		if err != nil {
			return target, false
		}
		if !filepath.IsAbs(next) {
			next = filepath.Join(filepath.Dir(cur), next)
		}
		target = next
		key := filepath.Clean(next)
		if seen[key] {
			return target, true
		}
		seen[key] = true
		li, err := fsys.Lstat(next)
		if err != nil || li.Mode()&fs.ModeSymlink == 0 {
			return target, false
		}
		cur = next
	}
	return target, true
}

// readTokenFile reads the token file through env.FS in tokenfile.Load's
// order, with the path's own facts first: Lstat (a symlink reads its target
// through Readlink), Stat of what the path resolves to, CheckMode (a loose
// file is never read), ReadFile, Parse. The token is checked and dropped; its
// fingerprint and length class are the only things kept, and it reaches no
// other field and no error text.
func readTokenFile(env Env, path string) TokenFileState {
	ts := TokenFileState{Path: path}
	notFound := func(err error) {
		ts.Kind, ts.HasKind = tokenfile.KindStat, true
		if errors.Is(err, fs.ErrNotExist) {
			ts.Problem = fmt.Sprintf("token file %s does not exist; run wt-model setup", path)
		} else {
			ts.Exists = true
			ts.Problem = tokenProblem(&tokenfile.Error{Path: path, Kind: tokenfile.KindStat, Detail: fsReason(err), Err: err})
		}
	}
	li, err := env.FS.Lstat(path)
	if err != nil {
		notFound(err)
		return ts
	}
	ts.Exists = true
	if li.Mode()&fs.ModeSymlink != 0 {
		ts.Symlink = true
		var target string
		target, ts.LinkLoop = followLinks(env.FS, path)
		ts.LinkTarget = modelping.Clean(target)
	}
	info, err := env.FS.Stat(path)
	if err != nil {
		if ts.Symlink && errors.Is(err, fs.ErrNotExist) {
			ts.Dangling = true
			ts.Kind, ts.HasKind = tokenfile.KindStat, true
			ts.Problem = fmt.Sprintf("token file %s is a symlink to %s, which does not exist; run wt-model setup", path, ts.LinkTarget)
			return ts
		}
		if ts.LinkLoop {
			ts.Kind, ts.HasKind = tokenfile.KindStat, true
			ts.Problem = fmt.Sprintf("token file %s is a chain of symlinks that never reaches a file (it loops at %s); run wt-model setup", path, ts.LinkTarget)
			return ts
		}
		ts.Exists = false
		notFound(err)
		return ts
	}
	ts.Perm, ts.ModTime = info.Mode().Perm(), info.ModTime()
	if uid, known := fileOwner(info); known && uid != env.Host.UID() {
		ts.NotOwned = true
	}
	fail := func(err error) {
		var te *tokenfile.Error
		if errors.As(err, &te) {
			ts.Kind, ts.HasKind = te.Kind, true
		}
		ts.Problem = tokenProblem(err)
	}
	if info.IsDir() {
		ts.IsDir = true
		fail(&tokenfile.Error{Path: path, Kind: tokenfile.KindRead, Detail: "is a directory"})
		return ts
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
		return ts
	}
	// Parse trims the same way; its token is not returned for an empty file,
	// and a good one is taken here only to be fingerprinted and dropped.
	if tok := strings.TrimSpace(string(raw)); tok != "" {
		ts.Fingerprint, ts.Short = tokenfile.Fingerprint(tok), tokenfile.Short(tok)
	}
	return ts
}

// fileOwner is the owner uid a file's info carries, and false when the info
// has none (a test's fake, or a file system that reports none).
func fileOwner(info fs.FileInfo) (uid int, known bool) {
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st != nil {
		return int(st.Uid), true
	}
	return 0, false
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
