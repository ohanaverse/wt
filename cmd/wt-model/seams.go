package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/buildinfo"
	"github.com/ohanaverse/local-ai-setup/wt/internal/cli"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/hoststop"
	"github.com/ohanaverse/local-ai-setup/wt/internal/identity"
	"github.com/ohanaverse/local-ai-setup/wt/internal/lifecycle"
	"github.com/ohanaverse/local-ai-setup/wt/internal/litellm"
	"github.com/ohanaverse/local-ai-setup/wt/internal/localmodels"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modeladmin"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modeleditor"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelping"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelsetup"
	"github.com/ohanaverse/local-ai-setup/wt/internal/scores"
	"github.com/ohanaverse/local-ai-setup/wt/internal/selfupdate"
	"github.com/ohanaverse/local-ai-setup/wt/internal/servestate"
	"github.com/ohanaverse/local-ai-setup/wt/internal/spend"
	"github.com/ohanaverse/local-ai-setup/wt/internal/themes"
	"github.com/spf13/cobra"
)

// seams are the hooks of wt-model's admin commands, carried per call on the
// host (rootCmd builds one) so parallel tests cannot leak stub state into
// each other. newHost fills them with the real functions; a test builds its
// host with testHost, whose seams reach nothing on the developer's machine.
type seams struct {
	// probeInventory is one inventory round of the local providers
	// (localmodels.Inventory).
	probeInventory func(*config.Config) localmodels.Snapshot
	// adminFor is the LiteLLM model-API client a route write sends local
	// routes through (litellm.Options.Admin, #598): adminFromPair over the
	// proxy pair cfg's load resolved, nil when either half is empty. testHost
	// makes it nil, so no test reaches a proxy unless it hands in a fake.
	adminFor func(*config.Config) *litellm.AdminClient
	// seedEnv describes the machine a registry write seeds provider rows
	// for: what is on the machine's PATH (no file is read).
	seedEnv func() config.SeedEnv
	// ollamaCaps is the best-effort capability lookup an add of an ollama
	// model makes (modeladmin.OllamaCapabilities).
	ollamaCaps func(*config.Config, string) (map[string]any, error)
	// syncRoutesAfterWrite runs the one LiteLLM route sync that follows a
	// registry write and returns a warning for the user, or "" when the
	// routes are in step.
	syncRoutesAfterWrite func(out, errOut io.Writer) string
	// syncRoutesAfterAliasRemoval is syncRoutesAfterWrite after `wt-model
	// alias rm` (litellm.SyncAfterAliasRemoval): a database half that cannot
	// run says the removed aliases' rows still route (decision 4).
	syncRoutesAfterAliasRemoval func(out, errOut io.Writer) string
	// openTTY opens the controlling terminal a question is asked on.
	openTTY func() (*os.File, error)
	// confirmRemove asks before `wt-model model rm` or `wt-model alias rm`
	// removes rows, and before `wt-model alias set` makes an alias's window
	// smaller: a y/N prompt on the controlling terminal (realConfirmRemove),
	// so piped input can never authorise it.
	confirmRemove func(question string) (bool, error)
	// clientSessions is the running model server's client sessions per
	// model or alias id, read through serve's runtime record in rec
	// (aliasSessionReader: nil with no record). `wt-model alias list|set|rm`
	// read it; testHost knows none. When the running server's sessions
	// cannot be read the reader stores why in *unread (nil: not wanted), so
	// `alias rm` refuses rather than reading it as "no session".
	clientSessions func(ctx context.Context, w io.Writer, rec servestate.Store, unread *error) func() map[string]int
	// confirmChange asks before a service change (`wt-model restart`, later
	// rotate and copy-to) acts on the running model server: the y/N prompt on
	// the controlling terminal (realConfirmRemove, which appends " [y/N] "
	// itself and returns cli.ErrNoTerminal with no terminal), so piped input
	// can never authorise it. testHost refuses it unanswered.
	confirmChange func(question string) (bool, error)
	// updateEnv builds the Env of one `wt-model update` run (selfupdate.RealEnv
	// in a real run); updateRoot is the checkout this binary was built in;
	// offerRestart offers `wt-model restart` after a successful update.
	// testHost fails all three closed.
	updateEnv    func(cmd *cobra.Command, yes bool) selfupdate.Env
	updateRoot   func() string
	offerRestart func(cmd *cobra.Command, rec servestate.Store) error
	// confirmProfileImport asks before `wt-model profile import` copies the
	// session-side profile files into the wt-model home: the y/N prompt on
	// the controlling terminal (realConfirmRemove; cli.ErrNoTerminal with no
	// terminal, which the command turns into exit 3). testHost refuses it
	// unanswered.
	confirmProfileImport func(question string) (bool, error)
	// serviceEnv is the machine the service commands plan and act on
	// (setupEnv in a real run). testHost keeps it: DefaultEnv's launchctl
	// seams refuse in a test binary, so it fails closed.
	serviceEnv func() modelsetup.Env
	// stdinTTY reports whether stdin is a terminal.
	stdinTTY func() bool
	// stdoutWidth is the terminal's width in columns, or 0 when stdout is
	// not a terminal (cli.StdoutWidth): what `wt-model model list` fits its
	// table to.
	stdoutWidth func() int
	// modeleditorRun opens the Models screen; a seam because it needs a
	// terminal.
	modeleditorRun func(theme themes.Theme, cfg *config.Config, cfgErr error, o modeleditor.Options) (modeleditor.Result, error)

	// The `wt-model cloud-sync` seams (cloudsync*.go). testHost makes the
	// fetch, the ollama CLI and the confirmation fail closed, so no test
	// reaches the network, a terminal or the developer's ollama.

	// cloudFetch GETs one public page: OpenRouter's model list,
	// ollama.com/pricing, an ollama.com/library tags page.
	cloudFetch func(ctx context.Context, url string) ([]byte, error)
	// confirmCloudSync asks the one question that covers both printed plans
	// (h.promptCloudSync).
	confirmCloudSync func(question string) (bool, error)
	// cloudSyncNow is the clock the stamps and the saved-page name read.
	cloudSyncNow func() time.Time
	// ollamaCLI runs the ollama command against the daemon at origin and
	// returns what it printed (h.realOllamaCLI).
	ollamaCLI func(ctx context.Context, origin string, args ...string) (stdout, stderr string, err error)
	// ollamaWaitDelay bounds what a time limit leaves open. The limit kills
	// the command wt-model started; if that was a wrapper script, the process
	// it started in turn lives on holding the output pipes, and without this
	// Run would wait for it to exit, however long that takes.
	ollamaWaitDelay time.Duration

	// The `wt-model stop <provider>|--all` seams (stop.go). testHost probes
	// nothing, stops nothing and declines every question, so no test reaches
	// a live server or stops a real model.

	// stopState is one inventory round and one read of the live client
	// sessions: the stop candidates, and per provider family what its probe
	// said and how many client sessions use it
	// (hoststop.ReadStopStateSessions over stopSessions).
	stopState func(*config.Config) hoststop.StopState
	// stopSessions is the running model server's client sessions per model
	// id, read through serve's runtime record (nil: none known). The stop
	// command sets it (hostSessionReader); the default knows none.
	stopSessions func() map[string]int
	// stopSessionsUnread is why the running model server's client sessions
	// could not be read (hostSessionReader sets it while the server's
	// process is alive): the stop then asks before stopping anything, as
	// for a model in use, instead of reading the unknown as "no session".
	stopSessionsUnread error
	// stopCtx is the stop command's own context (cmd.Context(), which main
	// cancels on the first Ctrl+C): one cancelled by the time the sessions
	// and the inventory are read, or the question is answered, ends the
	// command with nothing stopped (stopCancelled). nil: never cancelled.
	stopCtx context.Context
	// stopEntries is the model-by-model stop loop (hoststop.StopEntries).
	stopEntries func(io.Writer, *config.Config, []localmodels.Entry) error
	// confirmStop asks before stopping a model client sessions use: the y/N
	// prompt on the controlling terminal that `wt-model model rm` asks with
	// too (realConfirmRemove), so piped input can never authorise it.
	confirmStop func(question string) (bool, error)
	// stopProvider stops a provider's server as a whole (`wt-model stop
	// omlx`; lifecycle.Stop).
	stopProvider func(ctx context.Context, cfg *config.Config, providerID string) error
	// stopLoading ends a provider's server that has not opened its port yet
	// (an mtplx still reading its weights), by the pid the stop state
	// verified (lifecycle.StopLoading).
	stopLoading func(ctx context.Context, cfg *config.Config, providerID string, pid int) error
	// waitPendingRoutes waits for the LiteLLM proxy restart a route write
	// started (lifecycle.WaitPendingRoutes): `wt-model stop --all` waits on
	// it between halts, so two restarts never run at once. Tests stub it to
	// observe that ordering without a proxy.
	waitPendingRoutes func()
	// startSignalCtx is signal.NotifyContext over SIGINT and SIGTERM: a test
	// needs a cancellable context without installing a real signal handler.
	startSignalCtx func() (context.Context, context.CancelFunc)

	// The `wt-model usage` seams (usage.go). testHost makes the query fail
	// closed and stops the clock, so no test reaches the spend database.

	// usageQuery reads the spend log's rows grouped by requested model group
	// and served model over (start, end] through the DSN litellm.DatabaseURL
	// finds (realUsageQuery; the model server's endpoint does the same).
	usageQuery func(ctx context.Context, start, end time.Time) ([]spend.ServedRow, error)
	// usageNow is the clock the report's as_of reads.
	usageNow func() time.Time

	// The `wt-model identity` seams (identity.go). testHost loads an empty
	// catalog and fixes the clock (2026-11-29 09:30 UTC), so no test reads
	// the overlay on the developer's machine.

	// identityLoad is the identity catalog: the shipped one merged with the
	// overlay in the wt-model home (identity.Load over DefaultOverlayPath).
	identityLoad func() identity.Loaded
	// scoresLoad reads the scores file against the catalog identityLoad
	// returned, for `wt-model model list`'s scores notes (realScoresLoad;
	// model_list.go). testHost reads no file: it returns the zero Result,
	// which prints nothing.
	scoresLoad func(cat *identity.Catalog) scores.Result
	// identityNow is the clock `identity add` stamps into the overlay.
	identityNow func() time.Time

	// The seams of serve's subscription hazard check (decision 5 of the
	// phase 3 plan), run at start when [gateway] subscription_passthrough is
	// on. testHost answers with a clean proxy, so no serve test reads the
	// real LaunchAgent plist or dials a proxy.

	// ProxyEnv is the LiteLLM proxy's environment (litellm.LoadProxyEnv: the
	// LaunchAgent plist's EnvironmentVariables), asked only through IsSet.
	ProxyEnv func() litellm.ProxyEnv
	// ModelInfo lists the proxy's deployments (/model/info through the proxy
	// pair the host config resolves).
	ModelInfo litellm.ModelInfoFunc

	// The `wt-model token copy-to` seams (tokencopy.go). Each real
	// implementation refuses in a test binary and testHost fails closed, so
	// no test reaches a real ssh, a real known_hosts or the live service
	// state.

	// sshStart streams one ssh command: argv[0] is "ssh", the token goes to
	// the session's Stdin only after the remote prints the import handshake
	// line. env is the explicit, token-scrubbed child environment. The real one
	// is exec.CommandContext over an os.Pipe shared by stdout and stderr.
	sshStart func(ctx context.Context, argv, env []string) (sshSession, error)
	// sshResolve resolves HOST the way ssh will, running argv (sshResolveArgv:
	// `ssh [-F FILE] -G -- HOST`; a Host alias may point elsewhere): the
	// hostname, user and port ssh would dial, and its UserKnownHostsFile.
	sshResolve func(ctx context.Context, argv []string) (sshTarget, error)
	// sshKnownHost reports whether entry (knownHostEntry) is already known
	// (`ssh-keygen -F`): in the user's default known_hosts when files is nil,
	// else in one of files (the --ssh-config's UserKnownHostsFile). An unknown
	// host needs a terminal for ssh's own host-key prompt.
	sshKnownHost func(ctx context.Context, entry string, files []string) (bool, error)
	// sshHandshakeTimeout is how long copy-to waits for the remote importer's
	// ready line before it kills ssh and sends nothing (real: 60s).
	sshHandshakeTimeout time.Duration
	// serverToken reads the token file the host's served model server loads
	// and the address it listens on, through the service engine's observe (no
	// client-session read) over the command's own record store rec. Its error
	// is the service state's own problem text when the file is missing or
	// unusable.
	serverToken func(ctx context.Context, rec servestate.Store) (serverTokenInfo, error)
}

// sshTarget is a destination resolved by `ssh -G`: what ssh would dial;
// KnownHosts, its userknownhostsfile value as printed (space-separated paths);
// HostKeyAlias, the name ssh verifies the host key under when one is set.
// GlobalKnownHosts, its globalknownhostsfile value, which ssh also consults.
type sshTarget struct{ HostName, User, Port, KnownHosts, GlobalKnownHosts, HostKeyAlias string }

// sshSession is one streaming ssh command. Stdout is its stdout and stderr
// merged (one pipe): the remote import's messages and any banner share it.
type sshSession interface {
	Stdin() io.WriteCloser // the remote command's stdin
	Stdout() io.Reader     // its stdout AND stderr, merged
	Kill()
	Wait() error
}

// serverTokenInfo is the file serve reads, the address it listens on, and
// whether it speaks TLS (which the no-stored-url rerun must preserve).
type serverTokenInfo struct {
	Path, Listen string
	TLS          bool
}

// newHost is the host of a real run: every seam is the real function.
func newHost() *host {
	h := &host{seams: seams{
		probeInventory:  localmodels.Inventory,
		seedEnv:         config.DefaultSeedEnv,
		ollamaCaps:      modeladmin.OllamaCapabilities,
		openTTY:         func() (*os.File, error) { return os.OpenFile("/dev/tty", os.O_RDWR, 0) },
		stdinTTY:        cli.IsStdinTTY,
		stdoutWidth:     cli.StdoutWidth,
		cloudFetch:      realCloudFetch,
		cloudSyncNow:    time.Now,
		usageNow:        time.Now,
		identityNow:     time.Now,
		identityLoad:    func() identity.Loaded { return identity.Load(identity.DefaultOverlayPath()) },
		scoresLoad:      realScoresLoad,
		usageQuery:      realUsageQuery,
		clientSessions:  aliasSessionReader,
		ollamaWaitDelay: defaultOllamaWaitDelay,
		modeleditorRun: func(theme themes.Theme, cfg *config.Config, cfgErr error, o modeleditor.Options) (modeleditor.Result, error) {
			return modeleditor.Run(theme, cfg, cfgErr, o)
		},
	}}
	h.adminFor = func(cfg *config.Config) *litellm.AdminClient {
		return adminFromPair(cfg.LitellmBaseURL(), cfg.LitellmAPIKey())
	}
	h.ProxyEnv = litellm.LoadProxyEnv
	h.ModelInfo = h.realModelInfo
	h.sshStart = realSSHStart
	h.sshResolve = realSSHResolve
	h.sshKnownHost = realSSHKnownHost
	h.sshHandshakeTimeout = 60 * time.Second
	h.serverToken = h.realServerToken
	h.syncRoutesAfterWrite = h.realSyncRoutesAfterWrite
	h.syncRoutesAfterAliasRemoval = h.realSyncRoutesAfterAliasRemoval
	h.confirmRemove = h.realConfirmRemove
	h.confirmChange = h.realConfirmRemove
	h.confirmProfileImport = h.realConfirmRemove
	h.serviceEnv = h.setupEnv
	h.updateEnv = h.realUpdateEnv
	h.updateRoot = func() string { return buildinfo.Current().RepoRoot }
	h.offerRestart = h.realOfferRestart
	h.confirmCloudSync = h.promptCloudSync
	h.ollamaCLI = h.realOllamaCLI
	h.stopSessions = func() map[string]int { return nil }
	h.stopState = func(cfg *config.Config) hoststop.StopState {
		return hoststop.ReadStopStateSessions(cfg, h.stopSessions())
	}
	h.stopEntries = hoststop.StopEntries
	h.confirmStop = h.realConfirmRemove
	h.stopProvider = lifecycle.Stop
	h.stopLoading = lifecycle.StopLoading
	h.waitPendingRoutes = lifecycle.WaitPendingRoutes
	h.startSignalCtx = func() (context.Context, context.CancelFunc) {
		return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	}
	return h
}

// realUsageQuery reads the spend log through the DSN litellm.DatabaseURL
// finds; the DSN is used here only and spend's errors name no part of it.
func realUsageQuery(ctx context.Context, start, end time.Time) ([]spend.ServedRow, error) {
	dsn, err := litellm.DatabaseURL()
	if err != nil {
		return nil, err
	}
	return spend.QueryServed(ctx, dsn, start, end)
}

// realConfirmRemove asks question on the terminal h.openTTY opens (read per
// call, so a test that takes the terminal away reaches the real refusal):
// cli.ErrNoTerminal when there is none. It is the one y/N prompt of
// `wt-model model rm` and `wt-model stop` (confirmRemove, confirmStop).
func (h *host) realConfirmRemove(question string) (bool, error) {
	return cli.AskOnTTY(h.openTTY, question, cli.ErrNoTerminal)
}

// realSyncRoutesAfterWrite reloads the config (the registry just changed) and
// reconciles the routes exactly as `wt-model litellm sync` does
// (litellm.SyncAfterWrite, with the host's probeInventory and adminFor
// seams).
func (h *host) realSyncRoutesAfterWrite(out, errOut io.Writer) string {
	return litellm.SyncAfterWrite(out, errOut, h.probeInventory, func(c *config.Config) *litellm.AdminClient { return h.adminFor(c) })
}

// realSyncRoutesAfterAliasRemoval is realSyncRoutesAfterWrite after a write
// that removed aliases (litellm.SyncAfterAliasRemoval).
func (h *host) realSyncRoutesAfterAliasRemoval(out, errOut io.Writer) string {
	return litellm.SyncAfterAliasRemoval(out, errOut, h.probeInventory, func(c *config.Config) *litellm.AdminClient { return h.adminFor(c) })
}

// realModelInfo lists the proxy's deployments through the proxy pair the host
// config resolves (h.adminFor); with no pair it cannot look, an error.
func (h *host) realModelInfo(ctx context.Context) ([]litellm.DeploymentInfo, error) {
	cfg, _ := h.hostConfig()
	admin := h.adminFor(cfg)
	if admin == nil {
		return nil, errors.New("no LiteLLM proxy pair is set")
	}
	return admin.ModelInfo(ctx)
}

// realSSHSession is one `ssh` process: its stdin is the remote command's
// stdin, its stdout is a pipe its stdout and stderr share (the parent's write
// end is closed after Start, so the read end sees EOF when the child exits).
type realSSHSession struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	out   *os.File
}

func (s *realSSHSession) Stdin() io.WriteCloser { return s.stdin }
func (s *realSSHSession) Stdout() io.Reader     { return s.out }
func (s *realSSHSession) Kill()                 { _ = s.cmd.Process.Kill() }

// Wait closes the read end and waits for the process: closing first unblocks a
// child still writing past the reader's cap, and the caller has read to EOF
// (or its 64 KiB limit) before asking.
func (s *realSSHSession) Wait() error {
	_ = s.out.Close()
	return s.cmd.Wait()
}

// realSSHStart starts argv[0] (ssh) with the fixed options argv[1:] carry and
// the explicit token-scrubbed env, streaming stdout and stderr merged through
// one pipe while stdin stays a pipe for the token. It refuses in a test binary:
// a test's seam must be a fake.
func realSSHStart(ctx context.Context, argv, env []string) (sshSession, error) {
	if testing.Testing() {
		return nil, errors.New("sshStart refuses to run in a test binary")
	}
	if len(argv) == 0 {
		return nil, errors.New("no ssh command to start")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = env
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdout, cmd.Stderr = pw, pw
	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return nil, err
	}
	// The parent's write end must go, or the read end never sees EOF.
	_ = pw.Close()
	return &realSSHSession{cmd: cmd, stdin: stdin, out: pr}, nil
}

// realSSHResolve runs argv (`ssh [-F FILE] -G -- HOST`, from sshResolveArgv)
// and reads what it would dial (parseSSHG). None of its output is shown: a
// Host alias that points elsewhere is named to the user through the plan, not
// this line.
func realSSHResolve(ctx context.Context, argv []string) (sshTarget, error) {
	if testing.Testing() {
		return sshTarget{}, errors.New("sshResolve refuses to run in a test binary")
	}
	if len(argv) == 0 {
		return sshTarget{}, errors.New("no ssh -G command to run")
	}
	out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).Output()
	if err != nil {
		return sshTarget{}, fmt.Errorf("could not resolve the ssh destination with ssh -G: %w", err)
	}
	return parseSSHG(string(out))
}

// parseSSHG reads `ssh -G` output: the hostname, user and port ssh would dial,
// its userknownhostsfile value, kept as printed, and its hostkeyalias (a line
// ssh -G prints only when one is set). No hostname is an error.
func parseSSHG(out string) (sshTarget, error) {
	var t sshTarget
	for _, line := range strings.Split(out, "\n") {
		key, value, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		switch key {
		case "hostname":
			t.HostName = value
		case "user":
			t.User = value
		case "port":
			t.Port = value
		case "userknownhostsfile":
			t.KnownHosts = value
		case "globalknownhostsfile":
			t.GlobalKnownHosts = value
		case "hostkeyalias":
			t.HostKeyAlias = value
		}
	}
	if t.HostName == "" {
		return sshTarget{}, errors.New("ssh -G did not name the destination host")
	}
	return t, nil
}

// realSSHKnownHost runs each `ssh-keygen -F ENTRY [-f FILE]` knownHostsChecks
// gives: exit 0 means ENTRY is known, exit 1 that it is not in that file, and
// anything else is an error. Its output (the found keys) is discarded. With
// files nil this is the one `ssh-keygen -F ENTRY` over the default known_hosts.
func realSSHKnownHost(ctx context.Context, entry string, files []string) (bool, error) {
	if testing.Testing() {
		return false, errors.New("sshKnownHost refuses to run in a test binary")
	}
	home, _ := os.UserHomeDir()
	checks, err := knownHostsChecks(entry, files, home, fileExists)
	if err != nil {
		return false, err
	}
	for _, argv := range checks {
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
		err := cmd.Run()
		switch {
		case err == nil:
			return true, nil
		case exitStatus(err, 1):
			continue
		default:
			return false, fmt.Errorf("could not check known_hosts with ssh-keygen -F: %w", err)
		}
	}
	return false, nil
}

// knownHostsChecks is the ssh-keygen calls a known-hosts lookup of entry
// makes. files nil: the one `ssh-keygen -F entry` over the default
// known_hosts. Otherwise one `ssh-keygen -F entry -f FILE` per file that
// exists (a leading ~/ is expanded against home; `none` and a missing file
// are skipped, since ssh-keygen exits 255 on one); none left means the host
// is unknown. A file whose existence cannot be told is an error, and so is a
// path that is not absolute after that expansion: `ssh -G` prints the paths
// unquoted, so "/tmp/a b/kh" arrives as "/tmp/a" and "b/kh", and a relative
// piece would be read against the cwd (runCopyTo refuses these first).
func knownHostsChecks(entry string, files []string, home string, exists func(string) (bool, error)) ([][]string, error) {
	if files == nil {
		return [][]string{{"ssh-keygen", "-F", entry}}, nil
	}
	checks := [][]string{}
	expanded := make([]string, len(files))
	for i, f := range files {
		if rest, ok := strings.CutPrefix(f, "~/"); ok && home != "" {
			f = home + "/" + rest
		}
		expanded[i] = f
	}
	for i, f := range expanded {
		if f == "none" {
			continue
		}
		if !strings.HasPrefix(f, "/") {
			return nil, fmt.Errorf("the known-hosts file %s is not an absolute path", modelping.Clean(f))
		}
		// ssh -G cannot show a space in a path: two neighbours might be one
		// file. When the joined name exists, which one ssh reads is unknowable.
		if i+1 < len(expanded) {
			joined := f + " " + expanded[i+1]
			if j, err := exists(joined); err == nil && j {
				return nil, fmt.Errorf("the known-hosts files %s and %s may be one path with a space in it, which ssh -G cannot show whole; name paths without spaces", modelping.Clean(f), modelping.Clean(expanded[i+1]))
			}
		}
		ok, err := exists(f)
		if err != nil {
			return nil, fmt.Errorf("could not check the known-hosts file %s: %w", modelping.Clean(f), err)
		}
		if ok {
			checks = append(checks, []string{"ssh-keygen", "-F", entry, "-f", f})
		}
	}
	return checks, nil
}

// fileExists reports whether path names something; a missing path is false
// with no error, any other stat failure is the error.
func fileExists(path string) (bool, error) {
	_, err := os.Stat(path)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	default:
		return false, err
	}
}

// exitStatus reports whether err is a command exit with code.
func exitStatus(err error, code int) bool {
	var ee *exec.ExitError
	return errors.As(err, &ee) && ee.ExitCode() == code
}

// realServerToken reads the service state over the command's own record store
// rec (as runServicePlan does), with no client-session read: copy-to needs only
// the token's path and the listen address. A problem with the file is the
// engine's own one-line sentence, returned as the error.
func (h *host) realServerToken(ctx context.Context, rec servestate.Store) (serverTokenInfo, error) {
	if testing.Testing() {
		return serverTokenInfo{}, errors.New("serverToken refuses to run in a test binary")
	}
	env := h.serviceEnv()
	env.Record = rec
	st := modelsetup.ObserveService(ctx, env, modelsetup.ServiceObserve{SkipSessions: true})
	if st.Token.Problem != "" {
		return serverTokenInfo{}, errors.New(st.Token.Problem)
	}
	listen := st.Record.Record.Listen
	if listen == "" {
		listen = modelsetup.DefaultListen
	}
	tlsOn := st.Record.Record.TLSCert != ""
	if !st.Record.Seen {
		// A stopped server has no record to say its scheme. Use the same
		// [gateway] certificate/date reading as local URL resolution rather
		// than advising plain http against the next TLS start.
		tlsOn = env.Config.LocalTLS().On
	}
	return serverTokenInfo{Path: st.Token.Path, Listen: listen, TLS: tlsOn}, nil
}
