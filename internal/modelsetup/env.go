// Package modelsetup is the admin-side setup of the model server: it reads
// and writes the host's wt-model LaunchAgent, config home and LiteLLM files.
// Everything it does to the machine goes through the seams of Env, so tests
// run the whole flow against fakes. It is on the admin side of the import
// graph (internal/depcheck): no session library package links it.
package modelsetup

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/litellm"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelmode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/servestate"
)

const (
	// AgentLabel is the model server LaunchAgent's Label: the one every run
	// uses unless WT_MODEL_LABEL names another (Env.Label).
	AgentLabel = labelNamespace + "serve"
	// labelNamespace is wt-model's own label prefix: a WT_MODEL_LABEL value
	// must stay inside it.
	labelNamespace = "local.wt-model."
	// LabelEnv is the variable that replaces AgentLabel for a run (#796), so
	// a scratch HOME can also have a scratch agent. ResolveLabel judges it.
	LabelEnv = "WT_MODEL_LABEL"
	// DefaultListen is the address the model server listens on by default.
	// It is modelmode.DefaultListen.
	DefaultListen = modelmode.DefaultListen
)

// FS is the file system the setup reads and writes: the session-safe five
// (from modelmode) plus the removal and the dated backup.
type FS interface {
	modelmode.FS
	// Readlink is the target a symlink at path names (an error when path is
	// no symlink). It is a read: like ReadFile, Stat and Lstat it is not
	// guarded in a test binary.
	Readlink(path string) (string, error)
	Remove(path string) error
	// WriteNew writes path with perm like WriteAtomic, but fails with
	// fs.ErrExist when path exists (a dangling symlink included): the data
	// goes to a temp file beside it and is hard-linked into place, so a file
	// created between a caller's look and this write is never replaced.
	WriteNew(path string, data []byte, perm os.FileMode) error
	// WithLock runs fn holding an exclusive cross-process lock on path (the
	// file is created when missing and never removed).
	WithLock(path string, fn func() error) error
	// Backup copies path to a dated file in dir (created 0700 when absent,
	// tightened to 0700 when looser: tightened says so), at path's mode
	// without group or other bits, and returns the copy's path. It never
	// replaces an earlier backup: a second one in the same second gets a -2,
	// -3, ... suffix.
	Backup(path, dir string) (dst string, tightened bool, err error)
}

// LaunchdJob is what launchctl reports for one job.
type LaunchdJob struct {
	Loaded, Running bool
	PID             int
	// Arguments is the argv launchd has loaded for the job, one string per
	// entry of the `arguments = { ... }` block of launchctl print. Nil means
	// unknown (no block, or one that did not parse) and is never a reason to
	// reload the job.
	Arguments []string
}

// Launchd is the user's launchd domain (gui/<uid>).
type Launchd interface {
	Available() bool
	Print(ctx context.Context, label string) (LaunchdJob, error)
	Bootstrap(ctx context.Context, plistPath string) error
	Bootout(ctx context.Context, label string) error
	Kickstart(ctx context.Context, label string, kill bool) error
}

// ConfigStore is wt's config home: the [model-server] table (modelmode's)
// and the LiteLLM proxy pair.
type ConfigStore interface {
	modelmode.ConfigStore
	Pair() (config.ProxyPair, error)
	SetPair(url, key *string) error
}

// Net is the network and process table as the setup sees them: modelmode's
// ping plus the listener and process probes.
type Net interface {
	modelmode.Net
	Get(ctx context.Context, url, bearer string) (status int, body []byte, err error)
	ListenerPID(ctx context.Context, port int) (pid int, ok bool, err error)
	// ParentPID is pid's parent process (0 when it has none).
	ParentPID(ctx context.Context, pid int) (int, error)
	ProcessStart(ctx context.Context, pid int) (time.Time, error)
}

// Host is the process environment: variables and paths (modelmode's), the
// clock and entropy.
type Host interface {
	modelmode.Host
	Executable() (string, error)
	LookPath(string) (string, error)
	Now() time.Time
	Sleep(ctx context.Context, d time.Duration) error
	RandRead([]byte) error
	GOOS() string
	UID() int
}

// LiteLLMFiles is where the LiteLLM proxy's plist and config.yaml live and
// what can be read from the plist.
type LiteLLMFiles interface {
	PlistPath() string
	ConfigPath() string
	ReadPlist(path string) (litellm.ProxyPlistInfo, error)
	PlistVar(path, name string) (value string, ok bool, err error)
	Binary() (path string, ok bool)
}

// Env bundles every seam. A zero field is a programming error; build one with
// DefaultEnv or a test's fake.
type Env struct {
	FS      FS
	Launchd Launchd
	Config  ConfigStore
	Net     Net
	Host    Host
	LiteLLM LiteLLMFiles
	// Gateway reads the home's [gateway] subscription switch for the Setup
	// tab's status row (#693). Nil is not asked.
	Gateway func() GatewayState
	// SetGateway writes the home's [gateway] subscription switch (the Setup
	// tab's g key, #693). Nil refuses the write rather than doing nothing.
	SetGateway func(on bool) (config.GatewayWrite, error)
	// DesiredRoutes lists the model names the LiteLLM config should hold.
	DesiredRoutes func(ctx context.Context) ([]string, error)
	// TLSPair is serve's own check of the [gateway] tls_cert and tls_key pair
	// at now: "" when serve would load it (or none is configured), else why it
	// would refuse to start. It reads the private key, so it is an admin-side
	// seam only. Nil is not asked (a test that does not care).
	TLSPair func(now time.Time) string
	// Record is the runtime record serve writes while it runs (serve.json in
	// the wt-model home). A zero Store reads nothing.
	Record servestate.Store
	// Sessions asks the server a record names which models have client
	// sessions (model id -> count). It reads the token itself from
	// r.TokenFile, so the engine passes none. Nil means servestate.Sessions.
	Sessions func(ctx context.Context, r servestate.Record) (map[string]int, error)
	// SessionTokens asks the same server for its live client sessions by the
	// name of the token that registered each. Nil means servestate.SessionTokens
	// when Sessions is nil too; with a faked Sessions it means "not reported",
	// so a test never dials a record it did not mean to. A nil answer is
	// unknown, never none.
	SessionTokens func(ctx context.Context, r servestate.Record) (map[string]int, error)
	// PidAlive says whether a process is running. Nil means
	// servestate.PidAlive.
	PidAlive func(pid int) bool
	// Shield holds off the signals that would end this process while a
	// reload runs (the reload may stop the very session that issued it) and
	// returns the function that lifts it. Nil is a no-op shield.
	Shield func() (release func())
	// Scan is the read-only file access of the stale-copy scan (ScanStale).
	// Nil reads nothing and reports every location as skipped.
	Scan ScanFS
	// Label is the LaunchAgent label this run observes, plans and acts on:
	// WT_MODEL_LABEL as ResolveLabel took it, read once by DefaultEnv. Empty
	// means AgentLabel; read it through ServeLabel.
	Label string
	// LabelErr is why DefaultEnv refused WT_MODEL_LABEL (WithLabelError).
	// While it is set the platform is unusable, no plist is read and the
	// Launchd seam refuses every call: a refused label never falls back to
	// the real one.
	LabelErr error
	// RealHome is this user's home as the account database names it,
	// whatever HOME says. It is asked only to warn: that HOME or
	// XDG_CONFIG_HOME is redirected while the label is still AgentLabel
	// (any plan that acts on the agent), and, under any label, that a plan
	// step touching the LiteLLM job (never redirected) runs in a redirected
	// HOME, XDG_CONFIG_HOME or LiteLLM plist path. Nil is not asked (no
	// warning); an answer with an error or no home reads as "cannot rule a
	// redirect out" and warns, except errUnderTest (a test binary's real
	// seam), which is not asked either.
	RealHome func() (string, error)
}

// ServeLabel is the LaunchAgent label this Env acts on: Label, else
// AgentLabel.
func (e Env) ServeLabel() string {
	if e.Label == "" {
		return AgentLabel
	}
	return e.Label
}

// labelMax bounds a WT_MODEL_LABEL value.
const labelMax = 128

// ResolveLabel reads WT_MODEL_LABEL through lookup and returns the label it
// names, or "" when the variable is unset (AgentLabel applies). The rule:
// the value must be AgentLabel itself or a label in its own namespace,
// AgentLabel's "local.wt-model." prefix followed by one or more dot-separated
// segments of ASCII letters, digits, '_' and '-' (local.wt-model.scratch,
// local.wt-model.serve.test), at most 128 characters. So an empty value,
// the LiteLLM proxy's label (local.litellm.proxy), any other job's label
// (homebrew.*, com.apple.*), and anything holding a slash, whitespace, a
// control character or an empty segment are refused, as is a case variant of
// AgentLabel (its plist file may be the real one): the label goes
// straight into launchctl print, bootout and kickstart gui/<uid>/<label>,
// and must never address another job or a path.
func ResolveLabel(lookup func(string) (string, bool)) (string, error) {
	v, ok := lookup(LabelEnv)
	if !ok {
		return "", nil
	}
	refuse := func(why string) (string, error) {
		return "", fmt.Errorf("%s=%s is refused: %s; unset it, or name a scratch label such as %s",
			LabelEnv, strconv.QuoteToASCII(v), why, labelNamespace+"scratch")
	}
	switch {
	case v == "":
		return refuse("it is empty")
	case strings.EqualFold(v, litellm.ProxyLabel):
		return refuse("it is the LiteLLM proxy's label")
	case strings.Contains(v, "/"):
		return refuse("a label holds no slash")
	case strings.IndexFunc(v, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0:
		return refuse("a label holds no whitespace or control character")
	case len(v) > labelMax:
		return refuse(fmt.Sprintf("it is longer than %d characters", labelMax))
	}
	if v == AgentLabel {
		return v, nil
	}
	// A case variant of the default names the same plist file on a
	// case-insensitive volume (APFS by default): a scratch run would read,
	// and a plan bootstrap, the real agent's plist. (A variant of the
	// namespace prefix is refused below, as outside it.)
	if strings.EqualFold(v, AgentLabel) {
		return refuse("it differs from " + AgentLabel + " only in case, so on a case-insensitive volume its plist file would be the real agent's")
	}
	rest, ok := strings.CutPrefix(v, labelNamespace)
	if !ok {
		return refuse("it is not in wt-model's own namespace " + labelNamespace + "*")
	}
	for _, seg := range strings.Split(rest, ".") {
		if seg == "" {
			return refuse("it has an empty segment")
		}
		for _, c := range seg {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
				return refuse("a segment holds only ASCII letters, digits, '_' and '-'")
			}
		}
	}
	return v, nil
}

// WithLabelError is e under a refused WT_MODEL_LABEL: LabelErr is err and
// the Launchd seam refuses every call with it (Available is false), so no
// path reaches a launchd job, the real one included.
func WithLabelError(e Env, err error) Env {
	e.LabelErr = err
	e.Label = ""
	e.Launchd = refusedLaunchd{err}
	return e
}

// refusedLaunchd is the Launchd seam under a refused label.
type refusedLaunchd struct{ err error }

func (refusedLaunchd) Available() bool { return false }
func (x refusedLaunchd) Print(context.Context, string) (LaunchdJob, error) {
	return LaunchdJob{}, x.err
}
func (x refusedLaunchd) Bootstrap(context.Context, string) error       { return x.err }
func (x refusedLaunchd) Bootout(context.Context, string) error         { return x.err }
func (x refusedLaunchd) Kickstart(context.Context, string, bool) error { return x.err }

// realHome is this user's home from the account database (os/user), which
// HOME does not move. In a test binary it answers nothing, like the other
// real seams, so no test's plan carries the developer's home.
func realHome() (string, error) {
	if testing.Testing() {
		return "", errUnderTest
	}
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	return u.HomeDir, nil
}

// DefaultEnv is the real machine. Its launchctl, lsof and ps seams refuse in
// a test binary. WT_MODEL_LABEL is read here, once: a refused value leaves
// an Env whose launchd seam refuses everything (WithLabelError).
func DefaultEnv() Env {
	env := Env{
		FS:         realFS{},
		Launchd:    realLaunchd{},
		Config:     realConfig{},
		Gateway:    realGateway,
		SetGateway: config.SetGatewayPassthrough,
		Net:        realNet{},
		Host:       realHost{},
		LiteLLM:    realLiteLLM{},
		TLSPair:    realTLSPair,
		Record:     servestate.Default(),
		Scan:       realScan{},
		RealHome:   realHome,
	}
	label, err := ResolveLabel(os.LookupEnv)
	if err != nil {
		return WithLabelError(env, err)
	}
	env.Label = label
	return env
}

// Mode is the session-safe view of this Env: the four seam values modelmode
// needs, nothing more (the wider seams stay on this side of the boundary).
func (e Env) Mode() modelmode.Env {
	return modelmode.Env{FS: e.FS, Config: e.Config, Net: e.Net, Host: e.Host}
}

// sessions is the Sessions seam with its nil default applied: the engine
// calls this, never the field, so a nil seam reads the live server.
func (e Env) sessions(ctx context.Context, r servestate.Record) (map[string]int, error) {
	if e.Sessions == nil {
		return servestate.Sessions(ctx, r)
	}
	return e.Sessions(ctx, r)
}

// sessionTokens is the SessionTokens seam with its default applied (see the
// field): nil means "not reported" when Sessions is faked.
func (e Env) sessionTokens(ctx context.Context, r servestate.Record) (map[string]int, error) {
	switch {
	case e.SessionTokens != nil:
		return e.SessionTokens(ctx, r)
	case e.Sessions == nil:
		return servestate.SessionTokens(ctx, r)
	}
	return nil, nil
}

// pidAlive is the PidAlive seam with its nil default applied.
func (e Env) pidAlive(pid int) bool {
	if e.PidAlive == nil {
		return servestate.PidAlive(pid)
	}
	return e.PidAlive(pid)
}

// shield is the Shield seam with its nil default applied: a nil seam gives a
// no-op shield, and a seam that returns a nil release is made safe to call.
func (e Env) shield() (release func()) {
	if e.Shield != nil {
		if release = e.Shield(); release != nil {
			return release
		}
	}
	return func() {}
}

// errUnderTest is what the real launchctl, lsof and ps seams return in a test
// binary, so no test loads, unloads or inspects the developer's services.
var errUnderTest = errors.New("the machine's services and process table are not touched from a test binary")

// realFS is the real file system seam: modelmode.RealFS's five methods
// (guards included) with this package's Remove and Backup on top.
type realFS struct {
	modelmode.RealFS
}

// Readlink is os.Readlink: a read, unguarded like the other reads.
func (realFS) Readlink(p string) (string, error) { return os.Readlink(p) }

// Remove refuses in a test binary any path outside the temp directory
// (through modelmode's guard, and the nearest existing ancestor's), so a
// test never deletes a developer's file. It is the one os.Remove in this
// package (internal/removal's deletion scan counts it).
func (x realFS) Remove(p string) error {
	if err := modelmode.GuardUnderTest(p); err != nil {
		return err
	}
	if err := x.GuardAncestorUnderTest(p); err != nil {
		return err
	}
	return os.Remove(p)
}

// WriteNew is the FS seam's no-replace write (#642): the temp file sits in
// path's directory (a hard link needs one file system) under a dot name that
// launchd never loads, and goes away once the link holds the content. Guarded
// like WriteAtomic in a test binary.
func (x realFS) WriteNew(p string, d []byte, m os.FileMode) error {
	if err := modelmode.GuardUnderTest(p); err != nil {
		return err
	}
	if err := x.GuardAncestorUnderTest(p); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), "."+filepath.Base(p)+".new-")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = x.Remove(name) }()
	if _, err := tmp.Write(d); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(m); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Link(name, p)
}

// WithLock holds config.WithFileLock's exclusive flock on p for fn. A test
// binary may lock only a path under the temp directory.
func (x realFS) WithLock(p string, fn func() error) error {
	if err := modelmode.GuardUnderTest(p); err != nil {
		return err
	}
	return config.WithFileLock(p, fn)
}

// maxBackupTries bounds the -N suffixes Backup tries within one second.
const maxBackupTries = 1000

// backupCandidate is the n-th name a backup named after p taken at t may
// use: the dated name, then the same with -2, -3, ... (p is the target path
// inside the backup directory: dir/<the file's name>).
func backupCandidate(p string, t time.Time, n int) string {
	name := p + ".bak-" + t.Format("20060102-150405")
	if n > 1 {
		name += "-" + strconv.Itoa(n)
	}
	return name
}

// Backup copies p into dir under the first free dated name, created with
// O_EXCL so an earlier backup is never replaced, at p's mode without group
// or other bits (the copy holds the same secrets). dir is created 0700, or
// tightened to 0700 when it has group or other bits (tightened is then
// true); a dir that is not a directory (a symlink included) is refused.
func (x realFS) Backup(p, dir string) (string, bool, error) {
	if err := modelmode.GuardUnderTest(dir); err != nil {
		return "", false, err
	}
	// The copy goes inside dir, so dir itself counts as an ancestor.
	if err := x.GuardAncestorUnderTest(filepath.Join(dir, filepath.Base(p))); err != nil {
		return "", false, err
	}
	info, err := os.Stat(p)
	if err != nil {
		return "", false, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return "", false, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", false, fmt.Errorf("create the backup directory: %w", err)
	}
	di, err := os.Lstat(dir)
	if err != nil {
		return "", false, err
	}
	if !di.IsDir() {
		return "", false, fmt.Errorf("the backup directory %s is not a directory; nothing was copied", dir)
	}
	tightened := false
	if di.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(dir, 0o700); err != nil {
			return "", false, fmt.Errorf("tighten the backup directory %s to 0700: %w; nothing was copied", dir, err)
		}
		tightened = true
	}
	// The copy holds the same secrets, so it never has group or other bits.
	perm := info.Mode().Perm() &^ 0o077
	now := time.Now()
	target := filepath.Join(dir, filepath.Base(p))
	for n := 1; n <= maxBackupTries; n++ {
		dst := backupCandidate(target, now, n)
		f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", tightened, err
		}
		_, werr := f.Write(data)
		serr := f.Sync()
		cerr := f.Close()
		merr := os.Chmod(dst, perm) // the umask may have narrowed it
		if err := errors.Join(werr, serr, cerr, merr); err != nil {
			return "", tightened, fmt.Errorf("the backup %s is incomplete (remove it by hand): %w", dst, err)
		}
		return dst, tightened, nil
	}
	return "", tightened, fmt.Errorf("no free backup name in %s", dir)
}

type realLaunchd struct{}

func (realLaunchd) Available() bool {
	if testing.Testing() {
		return false
	}
	_, err := exec.LookPath("launchctl")
	return runtime.GOOS == "darwin" && err == nil
}

func domain() string { return "gui/" + strconv.Itoa(os.Getuid()) }

// launchctlCmd is the one way a launchctl child is built. It runs in its own
// process group, so a Ctrl-C at the terminal (sent to the foreground group)
// reaches only wt-model, whose reload shield decides; without it the signal
// would kill a bootout, print or bootstrap in the middle of a reload.
func launchctlCmd(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "launchctl", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd
}

// launchctl runs one launchctl command and returns its combined output.
func launchctl(ctx context.Context, args ...string) ([]byte, error) {
	if testing.Testing() {
		return nil, errUnderTest
	}
	out, err := launchctlCmd(ctx, args...).CombinedOutput()
	if err != nil {
		return out, fmt.Errorf("launchctl %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return out, nil
}

// printExitMeansNotLoaded reports whether a failed `launchctl print` says the
// label is not loaded: an ordinary non-zero exit does. A print a signal
// killed (or that never ran) says nothing about the job, so its caller gets
// an error and a poll keeps polling.
func printExitMeansNotLoaded(err error) bool {
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return false
	}
	if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return false
	}
	return true
}

func (realLaunchd) Print(ctx context.Context, label string) (LaunchdJob, error) {
	if testing.Testing() {
		return LaunchdJob{}, errUnderTest
	}
	out, err := launchctlCmd(ctx, "print", domain()+"/"+label).CombinedOutput()
	if err != nil {
		if printExitMeansNotLoaded(err) {
			return LaunchdJob{}, nil // not loaded
		}
		return LaunchdJob{}, fmt.Errorf("launchctl print: %w", err)
	}
	return parseLaunchdPrint(string(out)), nil
}

// parseLaunchdPrint reads what a loaded job's launchctl print says: its pid
// (a running job) and the argv launchd holds for it, from the tab-indented
// `arguments = {` ... `}` block (one argument per line, whitespace-trimmed).
// A missing or unterminated block leaves Arguments nil.
func parseLaunchdPrint(out string) LaunchdJob {
	job := LaunchdJob{Loaded: true}
	var args []string
	inArgs, haveArgs := false, false
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if inArgs {
			if line == "}" {
				inArgs, haveArgs = false, true
				continue
			}
			args = append(args, line)
			continue
		}
		if line == "arguments = {" && !haveArgs {
			inArgs = true
			args = []string{}
			continue
		}
		if v, ok := strings.CutPrefix(line, "pid = "); ok {
			if pid, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && pid > 0 {
				job.PID, job.Running = pid, true
			}
		}
	}
	if haveArgs {
		job.Arguments = args
	}
	return job
}

func (realLaunchd) Bootstrap(ctx context.Context, plistPath string) error {
	_, err := launchctl(ctx, "bootstrap", domain(), plistPath)
	return err
}

func (realLaunchd) Bootout(ctx context.Context, label string) error {
	_, err := launchctl(ctx, "bootout", domain()+"/"+label)
	return err
}

func (realLaunchd) Kickstart(ctx context.Context, label string, kill bool) error {
	args := []string{"kickstart"}
	if kill {
		args = append(args, "-k")
	}
	_, err := launchctl(ctx, append(args, domain()+"/"+label)...)
	return err
}

type realConfig struct{ modelmode.RealConfig }

func (realConfig) Pair() (config.ProxyPair, error) { return config.ResolveProxy() }
func (realConfig) SetPair(url, key *string) error  { return config.SetProxy(url, key) }

type realNet struct{ modelmode.RealNet }

// maxGetBody bounds what Get reads of a reply.
const maxGetBody = 1 << 20

func (realNet) Get(ctx context.Context, url, bearer string) (int, []byte, error) {
	client := &http.Client{
		Timeout:       10 * time.Second,
		Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true}, // a poll builds a client per call: no idle connection is kept
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, nil, err
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxGetBody))
	return resp.StatusCode, body, err
}

// findTool resolves a system tool: PATH first, then dir.
func findTool(name, dir string) (string, error) {
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	p := dir + "/" + name
	if _, err := os.Stat(p); err != nil {
		return "", fmt.Errorf("%s not found on PATH or in %s", name, dir)
	}
	return p, nil
}

func (realNet) ListenerPID(ctx context.Context, port int) (int, bool, error) {
	if testing.Testing() {
		return 0, false, errUnderTest
	}
	lsof, err := findTool("lsof", "/usr/sbin")
	if err != nil {
		return 0, false, err
	}
	out, err := exec.CommandContext(ctx, lsof, "-nP", "-sTCP:LISTEN", "-iTCP:"+strconv.Itoa(port), "-F", "p").Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(bytes.TrimSpace(out)) == 0 {
			return 0, false, nil // lsof exits 1 when nothing listens
		}
		return 0, false, fmt.Errorf("lsof: %w", err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "p"); ok {
			if pid, err := strconv.Atoi(v); err == nil && pid > 0 {
				return pid, true, nil
			}
		}
	}
	return 0, false, nil
}

func (realNet) ParentPID(ctx context.Context, pid int) (int, error) {
	if testing.Testing() {
		return 0, errUnderTest
	}
	ps, err := findTool("ps", "/bin")
	if err != nil {
		return 0, err
	}
	out, err := exec.CommandContext(ctx, ps, "-o", "ppid=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0, fmt.Errorf("ps: %w", err)
	}
	ppid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return 0, fmt.Errorf("ps parent pid %q: %w", strings.TrimSpace(string(out)), err)
	}
	return ppid, nil
}

func (realNet) ProcessStart(ctx context.Context, pid int) (time.Time, error) {
	if testing.Testing() {
		return time.Time{}, errUnderTest
	}
	ps, err := findTool("ps", "/bin")
	if err != nil {
		return time.Time{}, err
	}
	out, err := exec.CommandContext(ctx, ps, "-o", "lstart=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return time.Time{}, fmt.Errorf("ps: %w", err)
	}
	s := strings.Join(strings.Fields(string(out)), " ")
	t, err := time.ParseInLocation("Mon Jan 2 15:04:05 2006", s, time.Local)
	if err != nil {
		return time.Time{}, fmt.Errorf("ps start time %q: %w", s, err)
	}
	return t, nil
}

type realHost struct{ modelmode.RealHost }

func (realHost) Executable() (string, error)       { return os.Executable() }
func (realHost) LookPath(n string) (string, error) { return exec.LookPath(n) }
func (realHost) Now() time.Time                    { return time.Now() }
func (realHost) RandRead(b []byte) error           { _, err := rand.Read(b); return err }
func (realHost) GOOS() string                      { return runtime.GOOS }
func (realHost) UID() int                          { return os.Getuid() }

func (realHost) Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type realLiteLLM struct{}

func (realLiteLLM) PlistPath() string  { return litellm.ProxyPlistPath() }
func (realLiteLLM) ConfigPath() string { return litellm.DefaultPath() }
func (realLiteLLM) ReadPlist(p string) (litellm.ProxyPlistInfo, error) {
	return litellm.ReadProxyPlist(p)
}

// Binary finds the litellm binary: the install locations guide 14 and
// Homebrew use, then PATH. It never runs it, and finds nothing in a test
// binary so no test reads the developer's machine.
func (realLiteLLM) Binary() (string, bool) {
	if testing.Testing() {
		return "", false
	}
	var dirs []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		dirs = append(dirs, filepath.Join(home, ".local", "bin"))
	}
	dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
	for _, d := range dirs {
		p := filepath.Join(d, "litellm")
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Mode().Perm()&0o111 != 0 {
			return p, true
		}
	}
	if p, err := exec.LookPath("litellm"); err == nil {
		if abs, err := filepath.Abs(p); err == nil {
			return abs, true
		}
	}
	return "", false
}

func (realLiteLLM) PlistVar(p, n string) (string, bool, error) {
	return litellm.ReadProxyPlistVar(p, n)
}
