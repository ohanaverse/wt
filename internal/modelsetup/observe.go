package modelsetup

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ohanaverse/wt/internal/litellm"
	"github.com/ohanaverse/wt/internal/modelmode"
	"github.com/ohanaverse/wt/internal/urlrule"
)

// ObserveOptions tunes Observe. ListenPort is the port to look for a
// listener on; zero means the port of the LaunchAgent's listen address, else
// of DefaultListen.
type ObserveOptions struct {
	modelmode.ObserveOptions
	ListenPort int
	// SkipLiteLLMProbe leaves out the lookups only a local-mode LiteLLM
	// create plan reads: the binary search and the listener on the default
	// port. Native and remote choices set it, so a read there pays for none.
	SkipLiteLLMProbe bool
	// ProbeLiteLLMWhenLocal overrides SkipLiteLLMProbe when the mode the
	// read resolves is local: a caller that does not yet know the mode (the
	// configuration editor's first read) pays for the probe only then.
	ProbeLiteLLMWhenLocal bool
}

// LiteLLMProbeSkipped reports whether a read made with o and resolving
// mode left out the LiteLLM probe (so its binary and port are unknown, not
// absent). Observe follows the same rule.
func (o ObserveOptions) LiteLLMProbeSkipped(mode modelmode.Mode) bool {
	return o.SkipLiteLLMProbe && !(o.ProbeLiteLLMWhenLocal && mode == modelmode.ModeLocal)
}

// Platform says whether the local mode can be set up here: macOS with launchd.
type Platform struct {
	OK     bool
	Reason string
}

// ConfigState is config.toml's [model-server] table as read (modelmode's
// session-half type).
type ConfigState = modelmode.ConfigState

// TokenState describes the token file (modelmode's session-half type).
type TokenState = modelmode.TokenState

// PairState describes the LiteLLM proxy pair; the key is only a flag.
type PairState struct {
	URL    string
	KeySet bool
	Err    string
}

// AgentState describes the wt-model LaunchAgent: its plist and launchd job.
type AgentState struct {
	// Label is the LaunchAgent label observed (Env.Label: empty means
	// AgentLabel; read it through ServeLabel).
	Label string
	// LabelRefused is true when WT_MODEL_LABEL was refused (Env.LabelErr):
	// no label is observed, and a screen must not name the default as the
	// one in use. Err then carries the refusal.
	LabelRefused     bool
	PlistPath        string
	Present, Managed bool
	Job              LaunchdJob
	Listen, Binary   string
	TokenFile        string
	// Args is the plist's ProgramArguments, in order.
	Args []string
	// Content is the plist file as read (it holds no secret: the token is a
	// path), so a plan can tell whether a rewrite would change it.
	Content []byte
	Err     string
	// LabelMismatch is why a plist found under a scratch label's file name
	// is not that agent's, "" otherwise: launchd names a job from the
	// plist's own Label, so a plist whose Label is another (a copy of the
	// real agent's, say) would load that other job. Only a non-default
	// label is judged, and only a plist that parses. Every plan that would
	// bootstrap, kickstart or reload the agent refuses with it, and Control
	// refuses to start it.
	LabelMismatch string
	// HomeMoved says that HOME is not this user's own, or that the user's
	// real home cannot be determined (one clean clause, "" otherwise),
	// whatever the label: the plist paths are a scratch run's, while the
	// LiteLLM job's label is never redirected. Plans with a LiteLLM job step
	// warn with it (liteLLMRedirectNote).
	HomeMoved string
	// ConfigMoved says that XDG_CONFIG_HOME (a leading ~ expanded) names a
	// config home other than <real home>/.config and that the agent's plist
	// is not tied to it (absent, no token file, or its token file outside
	// <XDG config home>/wt-model) (one clean clause, "" otherwise), whatever
	// the label and HOME: the wt-model pair, token and backups are a scratch
	// run's while the LiteLLM plist and job are not XDG-relative. Plans with
	// a LiteLLM job step warn with it too, and the default label's Redirect
	// reuses it.
	ConfigMoved string
	// LiteLLMPlistMoved says that the LiteLLM plist path (WT_LITELLM_PLIST,
	// else under HOME) is not <real home>/Library/LaunchAgents/
	// local.litellm.proxy.plist (one clean clause, "" otherwise): the job's
	// label never moves, so a scratch plist still addresses the real job.
	LiteLLMPlistMoved string
	// Redirect says that HOME is unknown or moved, or XDG_CONFIG_HOME is
	// away from this user's own with the agent's plist not tied to it
	// (ConfigMoved), while the label is still AgentLabel (one clean clause,
	// "" otherwise): the files are a scratch run's, the launchd job the
	// machine's own. Plans warn with it (labelRedirectNote); nothing refuses.
	Redirect string
}

// ServeLabel is the label the observed agent has: Label, else AgentLabel.
func (a AgentState) ServeLabel() string {
	if a.Label == "" {
		return AgentLabel
	}
	return a.Label
}

// ListenerState is whatever listens on the model server's port. Ours is true
// when it is the LaunchAgent job's own process.
type ListenerState struct {
	Port, PID int
	Ours      bool
}

// ServerKind says how a ping failed (modelmode's alias of modelping.Kind).
type ServerKind = modelmode.ServerKind

const (
	KindNone         = modelmode.KindNone
	KindUnreachable  = modelmode.KindUnreachable
	KindUnauthorized = modelmode.KindUnauthorized
	KindNotWtModel   = modelmode.KindNotWtModel
	KindSkew         = modelmode.KindSkew
	KindSchema       = modelmode.KindSchema
)

// ServerState is the result of pinging the configured model server
// (modelmode's session-half type).
type ServerState = modelmode.ServerState

// HostState is the session half of the host's facts: home and config home
// (modelmode's type). The admin facts are ToolsState.
type HostState = modelmode.HostState

// LiteLLMPlistState is the proxy LaunchAgent plist as read; never a secret.
// Binary is a bplist (it cannot be edited); Err never quotes the XML parser,
// whose text can echo a fragment of the file.
type LiteLLMPlistState struct {
	Path         string
	Present      bool
	Port         int
	Mode         os.FileMode
	HasMasterKey bool
	// HasSaltKey and HasDatabaseURL say whether LITELLM_SALT_KEY and
	// DATABASE_URL are set (names only, never values).
	HasSaltKey, HasDatabaseURL bool
	Binary                     bool
	Err                        string
	// NoHost says the plist is wt's LiteLLM job (its Label is
	// litellm.ProxyLabel), has program arguments, and none of them is --host:
	// LiteLLM then listens on every interface (an earlier build created such
	// plists, and setup never edits arguments except on request). Only a
	// plist that read cleanly can set it.
	NoHost bool
	// HostLoopback says the program arguments bind LiteLLM to 127.0.0.1, so
	// the pair must name 127.0.0.1 too (#14).
	HostLoopback bool
	// ShellWrapped says the program arguments run a shell with -c: an added
	// --host would be the shell's parameter, so setup does not offer the edit.
	ShellWrapped bool
	// JobChecked says launchd was asked about the plist's job (only when a
	// plist is present and launchd is available); JobLoaded is its answer.
	// A rotation restarts the job with kickstart, which fails when the job
	// is not loaded, so the plan refuses first.
	JobChecked, JobLoaded bool
}

// LiteLLMInstallState is what a create plan needs to know of an installed
// LiteLLM: the binary (LiteLLMFiles.Binary, empty when none was found) and
// whether its config.yaml exists. wt never installs either.
type LiteLLMInstallState struct {
	Binary, ConfigPath string
	ConfigExists       bool
	// Port is the port a created plist would use; ListenerPID is the
	// process listening on it (0 for none), ListenerChecked whether it was
	// looked at (only when no LiteLLM plist exists).
	Port, ListenerPID int
	ListenerChecked   bool
}

// CheckStatus is the outcome of one LiteLLM check.
type CheckStatus int

const (
	CheckSkipped CheckStatus = iota
	CheckOK
	CheckWarn
	CheckFail
)

// Check is one LiteLLM check's outcome and the words for it.
type Check struct {
	Status CheckStatus
	Detail string
}

// LiteLLMState holds the LiteLLM checks (filled by CheckLiteLLM, which Observe
// calls in local mode only).
type LiteLLMState struct {
	Checked                                                                             bool
	Reachable, Database, KeyAccepted, RoutesInSync, RestartOwed, PortMatches, PlistMode Check
}

// State is everything Observe saw: the session half embedded (modelmode's
// State: the mode read, the config and token files, the ping, the host's
// session paths) plus the admin half. It never holds a secret.
type State struct {
	Platform Platform
	modelmode.State
	Pair           PairState
	Agent          AgentState
	Listener       ListenerState
	Tools          ToolsState
	LiteLLMPlist   LiteLLMPlistState
	LiteLLMInstall LiteLLMInstallState
	LiteLLM        LiteLLMState
	// Gateway is the home's [gateway] subscription switch, for the status
	// row (`wt-model gateway subscription on|off` writes it).
	Gateway GatewayState
	// ServedToken is the server file OpRotate targets, resolved independently
	// of the session token choice above. It holds no token.
	ServedToken TokenFileState
	// Serve is what the running serve's runtime record says about TLS.
	Serve ServeState
	// TLSPair is why serve would refuse to start with the [gateway] key pair
	// ("" when it would load it, or none is configured): serve's own check,
	// read only when the settings name a certificate they can use (#698).
	TLSPair string
	// TokenCheck is what the Setup tab's token line adds to the file check:
	// whether the server the ping reached holds the token file's token. It
	// is filled in local mode only and holds no token.
	TokenCheck TokenCheck
}

// TokenCheck is the token file read once more for the Setup tab: Observe
// reads the file through readTokenFile and reuses the ping it already made
// (no second request). Checked is true only when that ping was made with
// this file's token to the local server (local mode, a sound file, a ping
// attempted, and no WT_MODEL_TOKEN or WT_MODEL_URL redirecting it). Only the
// fingerprint of the token is kept.
type TokenCheck struct {
	Checked     bool
	Fingerprint string
	// Holds is from the server check Observe ran: Server.OK is HoldsYes, a
	// refused token (KindUnauthorized) HoldsNo, anything else HoldsUnreachable.
	Holds HoldsState
}

// ServeState is serve.json in the wt-model home as a plan needs it: whether
// it was read, the pid, token-file path and token directory it names and
// whether serve speaks TLS (the record has tls_cert iff it does). No token
// value is kept.
type ServeState struct {
	Seen      bool
	PID       int
	TokenFile string
	// TokenDir is the record's token_dir: the directory of named client
	// tokens that server reads ("" when it reads none, or an older build).
	TokenDir string
	TLS      bool
}

// ToolsState is the admin host facts a plan needs: the wt-model binary
// (beside the running wt, else on PATH, written as found), the captured PATH
// and the uid.
type ToolsState struct {
	Binary, BinaryErr, Path string
	UID                     int
}

// Observe reads the machine and never writes to it. It is total: every part
// carries its own error text. The session half (config and mode read, the
// token choice, the files a plan may choose, the ping) comes from
// modelmode.Observe through the four session seams; this function adds the
// admin reads around it: platform, tools, agent, pair, LiteLLM.
func Observe(ctx context.Context, env Env, opts ObserveOptions) State {
	var st State
	getenv := env.Host.Getenv

	st.Platform = observePlatform(env)

	// Tools and home: the admin host facts (the session half re-reads home
	// itself through env.Mode(); no test pins call order across the seams).
	st.Tools.UID = env.Host.UID()
	st.Tools.Path = getenv("PATH")
	st.Tools.Binary, st.Tools.BinaryErr = findModelBinary(env)

	st.Agent = observeAgent(ctx, env, st.Platform)

	// The session half, over the four session seams: config and mode read,
	// the token choice, the files a plan may choose and the ping. The agent's
	// own token file and listen go along as the local fallback a local-mode
	// read with nothing stored falls back to, with the directory where the
	// host-only token lives (hostTokenDir: the plist when one exists, since a restart
	// runs it and the server then reads its --token-dir, else the running
	// serve's record, which a plan also compares its scheme against since
	// serve reads [gateway] only at start), for the local plan.
	home, herr := env.Host.Home()
	configHome := modelmode.ConfigHome(getenv("XDG_CONFIG_HOME"), home, herr)
	serve := readServeRecord(env, configHome)
	o := opts.ObserveOptions
	o.Local = modelmode.LocalFallback{TokenFile: st.Agent.TokenFile, Listen: st.Agent.Listen,
		TokenDir: hostTokenDir(st.Agent, serve.Seen && env.pidAlive(serve.PID) && !st.Agent.Present, serve.TokenDir, configHome), TokenDirSet: true}
	st.State = modelmode.Observe(ctx, env.Mode(), o)
	st.Serve = serve

	// Pair.
	pair, perr := env.Config.Pair()
	// The pair url is shown like every url here: one holding an '@' is the
	// fixed placeholder, whole (#640). The pair still reads as present.
	st.Pair = PairState{URL: modelmode.ShownURL(pair.URL), KeySet: pair.APIKey != ""}
	if perr != nil {
		st.Pair.Err = perr.Error()
		if urlrule.HasUserinfo(st.Pair.Err) {
			st.Pair.Err = pairErrHidden
		}
	}

	// LiteLLM plist.
	lp := env.LiteLLM.PlistPath()
	st.LiteLLMPlist.Path = lp
	if info, err := env.LiteLLM.ReadPlist(lp); err != nil {
		// A symlink there that does not resolve is a plist that exists (a
		// create must not replace the link), but one wt cannot read.
		dangling := modelmode.DanglingLink(env.FS, lp)
		st.LiteLLMPlist.Present = dangling || !errors.Is(err, fs.ErrNotExist)
		var se *xml.SyntaxError
		switch {
		case dangling:
			st.LiteLLMPlist.Err = lp + " is a symlink that does not resolve"
		case !st.LiteLLMPlist.Present:
		case errors.Is(err, litellm.ErrBinaryPlist):
			st.LiteLLMPlist.Binary, st.LiteLLMPlist.Err = true, err.Error()
		case errors.As(err, &se):
			st.LiteLLMPlist.Err = lp + " is not a well-formed XML plist"
		default:
			st.LiteLLMPlist.Err = PlistReadError(lp, err)
		}
	} else {
		st.LiteLLMPlist.Present, st.LiteLLMPlist.Port, st.LiteLLMPlist.Mode = true, info.Port, info.Mode
		st.LiteLLMPlist.ShellWrapped = wrapsInShell(info.ProgramArguments)
		st.LiteLLMPlist.HostLoopback = hostArgIsLoopback(info.ProgramArguments) ||
			(st.LiteLLMPlist.ShellWrapped && shellHostIsLoopback(info.ProgramArguments))
		st.LiteLLMPlist.NoHost = info.Label == litellm.ProxyLabel && len(info.ProgramArguments) > 0 && !hasHostArg(info.ProgramArguments) &&
			// a shell command line that names --host is already bound
			!(st.LiteLLMPlist.ShellWrapped && strings.Contains(strings.Join(info.ProgramArguments, " "), "--host"))
		for _, n := range info.EnvNames {
			switch n {
			case "LITELLM_MASTER_KEY":
				st.LiteLLMPlist.HasMasterKey = true
			case "LITELLM_SALT_KEY":
				st.LiteLLMPlist.HasSaltKey = true
			case "DATABASE_URL":
				st.LiteLLMPlist.HasDatabaseURL = true
			}
		}
	}

	if st.LiteLLMPlist.Present && st.Platform.OK && ctx.Err() == nil {
		if job, err := env.Launchd.Print(ctx, litellm.ProxyLabel); err == nil {
			st.LiteLLMPlist.JobChecked, st.LiteLLMPlist.JobLoaded = true, job.Loaded
		}
	}

	// LiteLLM install (for a create plan): the binary and config.yaml.
	skipProbe := opts.LiteLLMProbeSkipped(st.Resolution.Mode)
	if !skipProbe {
		st.LiteLLMInstall.Binary, _ = env.LiteLLM.Binary()
	}
	st.LiteLLMInstall.ConfigPath = env.LiteLLM.ConfigPath()
	if st.LiteLLMInstall.ConfigPath != "" {
		if _, err := env.FS.Stat(st.LiteLLMInstall.ConfigPath); err == nil {
			st.LiteLLMInstall.ConfigExists = true
		}
	}

	// With no LiteLLM plist, whatever listens on the port a created one would
	// use (a LiteLLM run by hand or under another label) blocks a create.
	if !st.LiteLLMPlist.Present && !skipProbe && ctx.Err() == nil {
		st.LiteLLMInstall.Port = DefaultLiteLLMPort
		if pid, ok, err := env.Net.ListenerPID(ctx, DefaultLiteLLMPort); err == nil {
			st.LiteLLMInstall.ListenerChecked = true
			if ok {
				st.LiteLLMInstall.ListenerPID = pid
			}
		}
	}

	// Listener.
	port := opts.ListenPort
	if port == 0 {
		port = portOf(st.Agent.Listen)
	}
	if port == 0 {
		port = portOf(DefaultListen)
	}
	st.Listener.Port = port
	if ctx.Err() == nil {
		if pid, ok, err := env.Net.ListenerPID(ctx, port); err == nil && ok {
			st.Listener.PID = pid
			st.Listener.Ours = st.Agent.Job.Running && st.Agent.Job.PID == pid
		}
	}

	// The key pair, as serve would load it: only where the settings name a
	// certificate they can use (an unusable [gateway] is LocalTLS.Err's to
	// report, and no tls_cert is plain http). This reads the private key, so
	// it is here on the admin side and never in the session's observation.
	if env.TLSPair != nil && st.LocalTLS.Cert != "" && st.LocalTLS.Err == "" {
		st.TLSPair = env.TLSPair(env.Host.Now())
	}

	// LiteLLM checks: only where the local model server is in use.
	if st.Resolution.Mode == modelmode.ModeLocal && ctx.Err() == nil {
		st.LiteLLM = CheckLiteLLM(ctx, env, pair)
	}

	st.ServedToken = readTokenFile(env, serviceTokenPath(st.Agent, st.Serve.TokenFile, st.Host.ConfigHome))
	st.TokenCheck = observeTokenCheck(env, opts, st, namedServiceTokenPath(st.Agent, st.Serve.TokenFile))
	if env.Gateway != nil {
		st.Gateway = env.Gateway()
	}
	return st
}

// readServeRecord reads serve.json in the wt-model home under configHome
// through the FS seam: a zero ServeState when there is none or it does not
// parse with a pid.
func readServeRecord(env Env, configHome string) ServeState {
	if configHome == "" {
		return ServeState{}
	}
	data, err := env.FS.ReadFile(filepath.Join(configHome, "wt-model", "serve.json"))
	if err != nil {
		return ServeState{}
	}
	var r struct {
		PID       int    `json:"pid"`
		TokenFile string `json:"token_file"`
		TokenDir  string `json:"token_dir"`
		TLSCert   string `json:"tls_cert"`
	}
	if json.Unmarshal(data, &r) != nil || r.PID <= 0 {
		return ServeState{}
	}
	return ServeState{Seen: true, PID: r.PID, TokenFile: r.TokenFile, TokenDir: r.TokenDir, TLS: r.TLSCert != ""}
}

// observeTokenCheck derives the Setup tab's token check from the ping Observe
// already made. The ping used the token file only when no WT_MODEL_TOKEN
// literal beat it and no WT_MODEL_URL pointed it elsewhere, so under either
// override nothing is claimed about the file. Nothing is claimed either when
// the file the ping used is not the file the server loads: `token status`
// judges the served file, and a 401 for a *copy* must not read as "restart
// needed" — a restart cannot change what a copy holds. served is the file
// the plist, the loaded job or the runtime record names (serviceTokenPath's
// answer before its default), "" when none names one.
func observeTokenCheck(env Env, opts ObserveOptions, st State, served string) TokenCheck {
	getenv := env.Host.Getenv
	if st.Resolution.Mode != modelmode.ModeLocal || st.Token.Path == "" || !st.Server.Checked ||
		getenv("WT_MODEL_TOKEN") != "" || getenv("WT_MODEL_URL") != "" ||
		strings.TrimSpace(opts.CheckURL) != "" {
		return TokenCheck{}
	}
	// The session's token choice (WT_MODEL_TOKEN_FILE, then the stored
	// [model-server] token_file) may name another path than the served one
	// (the plist's --token-file, else the runtime record's token_file) —
	// after a rotate that copy is exactly the stale one. With neither, no
	// running server is known to have loaded any file (serve always writes
	// its record), and the ping is all there is.
	// The host-only token the server reads (st.HostToken) is checked too: a
	// local plan stores it once it exists, and the ping then used it.
	if served != "" {
		home, _ := env.Host.Home()
		mine := filepath.Clean(modelmode.ExpandIn(st.Token.Path, home))
		isHost := st.HostToken != "" && mine == filepath.Clean(st.HostToken)
		if !isHost && filepath.Clean(modelmode.ExpandIn(served, home)) != mine {
			return TokenCheck{}
		}
	}
	// A url stored under [model-server] is what the ping used instead of the
	// derived local one; it counts as the local server only when it is that
	// url, so a local mode left pointing at another host claims nothing.
	if stored := st.Config.Table.URL; stored != "" {
		listen := st.Agent.Listen
		if listen == "" {
			listen = modelmode.DefaultListen
		}
		if st.LocalTLS.Err != "" || stored != modelmode.LocalURL(listen, st.LocalTLS.On) {
			return TokenCheck{}
		}
	}
	tf := readTokenFile(env, st.Token.Path)
	if tf.Problem != "" || tf.Fingerprint == "" {
		return TokenCheck{}
	}
	tc := TokenCheck{Checked: true, Fingerprint: tf.Fingerprint, Holds: HoldsUnreachable}
	switch {
	case st.Server.OK:
		tc.Holds = HoldsYes
	case st.Server.Kind == modelmode.KindUnauthorized:
		tc.Holds = HoldsNo
	}
	return tc
}

// observePlatform says whether the local mode can be set up here: macOS with
// launchd. Observe and ObserveService both call it, so they cannot disagree.
func observePlatform(env Env) Platform {
	var p Platform
	switch {
	case env.LabelErr != nil:
		p.Reason = env.LabelErr.Error()
	case env.Host.GOOS() != "darwin":
		p.Reason = "the local model server runs as a macOS LaunchAgent; this is " + env.Host.GOOS()
	case !env.Launchd.Available():
		p.Reason = "launchctl is not available"
	default:
		p.OK = true
	}
	return p
}

// observeAgent reads the wt-model LaunchAgent: its plist and, on a platform
// that can run it, the launchd job. It reads the home itself.
func observeAgent(ctx context.Context, env Env, platform Platform) AgentState {
	var ag AgentState
	if env.LabelErr != nil {
		// A refused label reads no plist: the default one is not this run's.
		ag.LabelRefused = true
		ag.Err = env.LabelErr.Error()
		return ag
	}
	ag.Label = env.Label
	home, herr := env.Host.Home()
	ag.LiteLLMPlistMoved = liteLLMPlistMoved(env)
	if herr == nil {
		ag.HomeMoved = homeMoved(env, home)
		ag.PlistPath = filepath.Join(home, "Library", "LaunchAgents", env.ServeLabel()+".plist")
		if data, err := env.FS.ReadFile(ag.PlistPath); err == nil {
			ag.Present = true
			ag.Content = data
			if p, perr := ParseAgentPlist(data, env.ServeLabel()); perr != nil {
				ag.Err = perr.Error()
			} else {
				ag.Managed, ag.Listen, ag.Binary, ag.TokenFile, ag.Args = p.Managed, p.Listen, p.Binary, p.TokenFile, p.Args
				ag.LabelMismatch = labelMismatch(p, env.ServeLabel(), ag.PlistPath)
			}
		} else if modelmode.DanglingLink(env.FS, ag.PlistPath) {
			// A link there that does not resolve is a plist that exists (a
			// plan must not write over the link), but one wt cannot read.
			ag.Present, ag.Err = true, ag.PlistPath+" is a symlink that does not resolve"
		} else if !errors.Is(err, fs.ErrNotExist) {
			ag.Err = err.Error()
		}
		ag.ConfigMoved = configMoved(env, ag, home)
		ag.Redirect = homeRedirect(env, ag, home)
	} else {
		ag.Err = "home directory: " + herr.Error()
		ag.Redirect = homeRedirect(env, ag, "")
	}
	if platform.OK && ctx.Err() == nil {
		job, err := env.Launchd.Print(ctx, env.ServeLabel())
		if err != nil {
			ag.Err = joinErr(ag.Err, "launchctl: "+err.Error())
		}
		ag.Job = job
	}
	return ag
}

// realHomeCannotBeKnown is the HomeMoved clause when the RealHome seam
// answers with an error or nothing: the comparison cannot run, and silence
// would read as "not redirected".
const realHomeCannotBeKnown = "this user's real home cannot be determined, so a redirected HOME cannot be ruled out"

// askRealHome asks the RealHome seam. asked is false when there is no seam,
// or it refuses as the real one does in a test binary (errUnderTest): no
// comparison is made then. known is false when it was asked and gave no
// home.
func askRealHome(env Env) (real string, asked, known bool) {
	if env.RealHome == nil {
		return "", false, false
	}
	real, err := env.RealHome()
	if errors.Is(err, errUnderTest) {
		return "", false, false
	}
	if err != nil || real == "" {
		return "", true, false
	}
	return filepath.Clean(real), true, true
}

// homeMoved is AgentState.HomeMoved: "" unless the RealHome seam is asked and
// HOME (home) is not this user's own home, or the real home cannot be known.
// HOME is the variable that moves every LaunchAgent plist path.
func homeMoved(env Env, home string) string {
	if home == "" {
		return ""
	}
	real, asked, known := askRealHome(env)
	switch {
	case !asked:
		return ""
	case !known:
		return realHomeCannotBeKnown
	case filepath.Clean(home) != real:
		return "HOME is " + home + ", not this user's home " + real
	}
	return ""
}

// configMoved is AgentState.ConfigMoved: "" unless XDG_CONFIG_HOME is set and
// its config home, read as the rest of the code reads it
// (modelmode.ConfigHome: a leading ~ expanded against home), is not <real
// home>/.config, and the agent's plist is not tied to it. XDG moves only the
// config home and the token file, not the plist, so with the real HOME a plan
// still acts on the real agent and the real LiteLLM job, while the token,
// the wt-model pair and the backups go to the scratch config home; that is
// the case worth a warning. A plist whose token file already sits under
// <XDG_CONFIG_HOME>/wt-model is the agent of a user whose config home that
// is, and warning on it would repeat on every run (an ancestor such as
// XDG_CONFIG_HOME=$HOME does not count: only wt-model's own directory ties
// the plist to it).
func configMoved(env Env, ag AgentState, home string) string {
	xdg := env.Host.Getenv("XDG_CONFIG_HOME")
	real, _, known := askRealHome(env)
	if xdg == "" || !known || home == "" {
		return ""
	}
	cfg := modelmode.ConfigHome(xdg, home, nil)
	want := filepath.Join(real, ".config")
	if cfg == "" || filepath.Clean(cfg) == want {
		return ""
	}
	clause := "XDG_CONFIG_HOME is " + xdg + ", not " + want
	switch {
	case !ag.Present || ag.TokenFile == "":
		return clause + ", and no readable agent plist names a token file under it"
	case !pathUnder(ag.TokenFile, filepath.Join(cfg, "wt-model")):
		return clause + ", and the agent's token file " + ag.TokenFile + " is not under " + filepath.Join(cfg, "wt-model")
	}
	return ""
}

// homeRedirect is AgentState.Redirect, judged once the agent's plist is read
// (home is "" when HOME is not known): "" unless the label is AgentLabel and
// HOME is unknown or moved (ag.HomeMoved), or XDG_CONFIG_HOME is away from
// this user's own with the plist not tied to it (ag.ConfigMoved). An unknown
// HOME cannot be compared at all: stop and restart would still address the
// real job by label, so it warns too.
func homeRedirect(env Env, ag AgentState, home string) string {
	if env.ServeLabel() != AgentLabel || env.RealHome == nil {
		return ""
	}
	if home == "" {
		return "HOME is not set or cannot be read, so the agent's plist cannot be located"
	}
	if ag.HomeMoved != "" {
		return ag.HomeMoved
	}
	return ag.ConfigMoved
}

// pathUnder reports whether path is dir or inside it, by cleaned path.
func pathUnder(path, dir string) bool {
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// labelMismatch is AgentState.LabelMismatch: "" for the default label, and
// for a plist whose own Label is label. The default label is never judged:
// its plist has always been loaded as found.
func labelMismatch(p AgentPlist, label, path string) string {
	if label == AgentLabel || p.Label == label {
		return ""
	}
	return path + " has the Label " + strconv.QuoteToASCII(p.Label) + ", not " + label + ", so launchd would load that job instead of this agent"
}

// liteLLMPlistMoved is AgentState.LiteLLMPlistMoved: "" unless the RealHome
// seam gives a home and the LiteLLM plist path (WT_LITELLM_PLIST, else under
// HOME) is not <real home>/Library/LaunchAgents/local.litellm.proxy.plist.
func liteLLMPlistMoved(env Env) string {
	real, _, known := askRealHome(env)
	if !known || env.LiteLLM == nil {
		return ""
	}
	path := env.LiteLLM.PlistPath()
	want := filepath.Join(real, "Library", "LaunchAgents", litellm.ProxyLabel+".plist")
	if path == "" || filepath.Clean(path) == want {
		return ""
	}
	return "the LiteLLM plist is " + path + ", not " + want
}

// labelRedirectNote is the warning a plan that acts on the agent carries when
// ag.Redirect is set; "" otherwise.
func labelRedirectNote(ag AgentState) string {
	if ag.Redirect == "" {
		return ""
	}
	return ag.Redirect + ", but the LaunchAgent label is still " + AgentLabel +
		": the launchctl steps here act on this machine's own model server, not a scratch one; to keep a scratch run off it, set " +
		LabelEnv + " to a scratch label such as " + labelNamespace + "scratch (and give it a listen address of its own)"
}

// liteLLMRedirectNote is the note a plan step that touches the LiteLLM job
// carries when HOME, XDG_CONFIG_HOME or the LiteLLM plist path is moved:
// WT_MODEL_LABEL never redirects that job, so its bootout, bootstrap and
// kickstart address the machine's own proxy whatever the wt-model label and
// whichever variable moved. With XDG_CONFIG_HOME alone the plist and job are
// the real ones, and a rotation restarts the real proxy while the new key goes
// to the scratch config home's wt-model pair. "" otherwise.
func liteLLMRedirectNote(ag AgentState) string {
	var why []string
	for _, c := range []string{ag.HomeMoved, ag.ConfigMoved, ag.LiteLLMPlistMoved} {
		if c != "" {
			why = append(why, c)
		}
	}
	if len(why) == 0 {
		return ""
	}
	note := strings.Join(why, "; ") + ": " + LabelEnv + " does not move the LiteLLM job " + litellm.ProxyLabel +
		", so the launchctl steps for LiteLLM here act on this machine's own LiteLLM proxy, not a scratch one"
	if ag.ConfigMoved != "" {
		note += "; a rotation restarts the real proxy while the new master key lands in the scratch config home's wt-model pair, " +
			"so the real pair keeps the old key and starts failing"
	}
	return note
}

// labelOverrideNote says, when the agent's label is not AgentLabel, which
// label the plan acts on and where it came from; "" otherwise.
func labelOverrideNote(ag AgentState) string {
	if ag.ServeLabel() == AgentLabel {
		return ""
	}
	return "the LaunchAgent label is " + ag.ServeLabel() + " (from " + LabelEnv + "), not " + AgentLabel
}

// DefaultLocalTokenPath is where the local plan creates the model server's
// token: <config home>/wt-model/server.token. It is
// modelmode.DefaultLocalTokenPath.
func DefaultLocalTokenPath(configHome string) string {
	return modelmode.DefaultLocalTokenPath(configHome)
}

// RemoteTokenPath is the one file a pasted remote token is written to:
// <config home>/agent-wt/remote-model-server.token. It is
// modelmode.RemoteTokenPath.
func RemoteTokenPath(configHome string) string {
	return modelmode.RemoteTokenPath(configHome)
}

// findModelBinary looks for wt-model beside the running executable, then on
// PATH; the path is written as found, not symlink-resolved.
func findModelBinary(env Env) (path, errText string) {
	if exe, err := env.Host.Executable(); err == nil {
		cand := filepath.Join(filepath.Dir(exe), "wt-model")
		if info, serr := env.FS.Stat(cand); serr == nil && !info.IsDir() {
			return cand, ""
		}
	}
	if p, err := env.Host.LookPath("wt-model"); err == nil {
		return p, ""
	}
	return "", "wt-model was not found beside wt or on PATH"
}

func portOf(listen string) int {
	_, p, err := net.SplitHostPort(listen)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(p)
	return n
}

func joinErr(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}
