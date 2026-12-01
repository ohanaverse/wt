package modelsetup

import (
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// RestartKind is how a restart brings the server back.
type RestartKind string

const (
	// RestartNone: no restart (rotate --no-restart only).
	RestartNone RestartKind = ""
	// RestartKickstart: launchctl kickstart -k, one atomic step.
	RestartKickstart RestartKind = "kickstart"
	// RestartReload: bootout, then bootstrap (the only unloaded window).
	RestartReload RestartKind = "reload"
	// RestartBootstrap: the agent is not loaded, so a restart is a start.
	RestartBootstrap RestartKind = "bootstrap"
)

// defaultRestartKind is the restart a loaded, managed agent whose plist the
// job already runs gets. Task 1.0's live check showed a plain kickstart -k
// makes serve re-read the token file and config.toml (rows 4 and 5 of
// .superpowers/sdd/2026-11-30-wt-model-token-lifecycle/task-1.0-report.md: a
// new token file's bearer answered 200 and the old one 401 after one kickstart
// -k, and a [gateway] line appended to config.toml took effect); if that were
// disproved, this one constant flips to RestartReload.
const defaultRestartKind = RestartKickstart

// Advice is one line the command prints before the plan: a warning or a note.
type Advice struct {
	Warning bool
	Text    string
}

// ServicePlan is what BuildServicePlan decides for the running model server.
// It holds paths, the listen address and the plan's steps; never a token.
type ServicePlan struct {
	Op    ServiceOp
	Steps []Step
	// Notes are printed by Format under "left alone and notes:".
	Notes  []string
	Advice []Advice
	// Question is the confirmation text (no [y/N] suffix: the terminal prompt
	// adds it). It names the live client sessions and that requests in flight
	// are cut.
	Question  string
	Restart   RestartKind
	TokenFile string
	Listen    string
	PlistPath string
	// Before is the server's runtime record when the plan was made (zero when
	// none was seen).
	Before struct {
		PID     int
		Started time.Time
	}
	// LockPath is the cross-process lock the apply holds; LastPath is the
	// restart outcome file.
	LockPath string
	LastPath string
}

// RestartLastPath is the file that records the last restart's outcome.
func RestartLastPath(configHome string) string {
	if configHome == "" {
		return ""
	}
	return filepath.Join(configHome, "wt-model", "restart-last.txt")
}

// ServeCommand is the command that starts the server by hand with the given
// listen address and token file.
func ServeCommand(listen, tokenFile string) string {
	return "wt-model serve --listen " + listen + " --token-file " + tokenFile
}

// serviceQuestion is the one builder of a service plan's confirmation
// question: the clause (what is in use) and the verb (what the user is about
// to do), joined as the question's two halves.
func serviceQuestion(clause, verb string) string {
	return clause + "; " + verb + " anyway?"
}

// restartClause is the question's clause for what the sessions read found.
func restartClause(s SessionsState) string {
	switch s.Outcome {
	case SessionsCounted:
		if s.Total >= 1 {
			return fmt.Sprintf("%d client session(s) use wt-model and requests in flight are cut", s.Total)
		}
		return "no client session uses wt-model; requests in flight are cut"
	case SessionsUnread, SessionsRefused:
		return "wt-model is possibly in use: the running model server's client sessions could not be read"
	}
	return "no running wt-model server was found"
}

// BuildServicePlan decides the steps that restart the model server from st.
// It is pure: everything it needs is in st. A refusal is a *RefusalError and
// leaves no step behind.
func BuildServicePlan(st ServiceState, want ServiceWant) (ServicePlan, error) {
	switch want.Op {
	case OpRestart:
		return buildRestartPlan(st, want)
	case OpRotate:
		return ServicePlan{}, &RefusalError{Reasons: []string{reason("rotate is not available yet", "use wt-model restart")}}
	}
	return ServicePlan{}, &RefusalError{Reasons: []string{reason(fmt.Sprintf("service operation %q is not known", string(want.Op)), "use restart")}}
}

func buildRestartPlan(st ServiceState, want ServiceWant) (ServicePlan, error) {
	refuse := func(fact, wayOut string) (ServicePlan, error) {
		return ServicePlan{}, &RefusalError{Reasons: []string{reason(fact, wayOut)}}
	}
	// byHand is the way out of a host where the LaunchAgent cannot be used:
	// the live server's own command, else setup.
	byHand := "wt-model setup"
	if st.Record.Seen && st.Record.Alive {
		byHand = "restart it by hand with: " + ServeCommand(st.Record.Record.Listen, st.Record.Record.TokenFile)
	}

	if !st.Platform.OK {
		return refuse("the LaunchAgent cannot be used here: "+st.Platform.Reason, byHand)
	}
	if !st.Agent.Present {
		return refuse("no wt-model LaunchAgent plist at "+st.Agent.PlistPath, byHand)
	}
	if st.Agent.Err != "" {
		return refuse("the LaunchAgent plist "+st.Agent.PlistPath+" cannot be read ("+st.Agent.Err+")", "fix or remove it, or run wt-model setup")
	}
	// A plist wt did not write is restarted only as the job launchd already
	// runs (a kickstart): wt never bootstraps it (the Setup plan's rule), and
	// it must name both flags so wt knows what server it restarts.
	if !st.Agent.Managed {
		if !st.Agent.Job.Loaded {
			return refuse("the LaunchAgent plist "+st.Agent.PlistPath+" is not marked \"managed by wt\" and is not loaded; wt will not bootstrap a plist it did not write",
				"load it yourself or run wt-model setup")
		}
		if st.Agent.Listen == "" || st.Agent.TokenFile == "" {
			return refuse("the LaunchAgent plist "+st.Agent.PlistPath+" does not give wt-model serve both --listen and --token-file, so wt cannot tell what the server it would restart runs",
				"fix the plist, or move it aside or remove it yourself and run wt-model setup")
		}
	}
	// ObserveService leaves Agent.Listen and Agent.TokenFile empty when the
	// plist's arguments do not name them (ParseAgentPlist reads only the
	// two-token --listen A / --token-file P form), so an empty name says
	// nothing and is not compared; the token file the plan then holds is the
	// one the token check read (st.Token.Path). A kickstart of a hand-written
	// plist re-runs the loaded job's arguments, so its listen and token file
	// are the job's when launchd names them.
	tokenFile, listen := st.Agent.TokenFile, st.Agent.Listen
	if !st.Agent.Managed {
		if v := flagValue(st.Agent.Job.Arguments, "--token-file"); v != "" {
			tokenFile = v
		}
		if v := flagValue(st.Agent.Job.Arguments, "--listen"); v != "" {
			listen = v
		}
	}
	if tokenFile == "" {
		tokenFile = st.Token.Path
	}
	// A live record whose pid is the loaded job's describes the agent's own
	// server: an edited plist then differs from it by design and the reload
	// below handles that. Only a record of another process (a serve started
	// by hand) is compared with the plist, by the address serve binds.
	if rec := st.Record.Record; st.Record.Seen && st.Record.Alive {
		job := st.Agent.Job
		ownServer := job.Loaded && job.Running && job.PID != 0 && rec.PID == job.PID
		if !ownServer &&
			((st.Agent.TokenFile != "" && filepath.Clean(rec.TokenFile) != filepath.Clean(st.Agent.TokenFile)) ||
				(st.Agent.Listen != "" && !sameListen(rec.Listen, st.Agent.Listen))) {
			return refuse(fmt.Sprintf("the running server was not started by the LaunchAgent: it uses %s with %s, the plist names %s with %s",
				rec.Listen, rec.TokenFile, st.Agent.Listen, st.Agent.TokenFile),
				"stop that server, or run wt-model setup to make the plist match it")
		}
	}
	if st.Token.Problem != "" {
		fact, wayOut := st.Token.Problem, "run wt-model setup"
		// The problem text already ends with its own way out.
		if i := strings.LastIndex(fact, "; "); i >= 0 {
			fact, wayOut = fact[:i], fact[i+2:]
		}
		return refuse(fact, wayOut)
	}
	// A key pair serve itself would refuse (a loose key, a key that is not the
	// certificate's) stops the plan before the old server is gone, not in the
	// err log after launchd's KeepAlive has looped on it (#698).
	if st.TLSPair != "" {
		return refuse("serve would refuse to start with the [gateway] TLS settings: "+st.TLSPair,
			"fix tls_cert and tls_key under [gateway] in the wt-model home's config.toml, or remove both for plain http")
	}

	p := ServicePlan{
		Op:        want.Op,
		Listen:    listen,
		TokenFile: tokenFile,
		PlistPath: st.Agent.PlistPath,
		LockPath:  SetupLockPath(st.ConfigHome),
		LastPath:  RestartLastPath(st.ConfigHome),
	}
	if st.Record.Seen {
		p.Before.PID, p.Before.Started = st.Record.Record.PID, st.Record.Record.Started
	}

	switch {
	case !st.Agent.Job.Loaded:
		p.Restart = RestartBootstrap
	case !st.Agent.Managed:
		if want.Reload {
			return refuse("wt never boots out and bootstraps a plist it did not write", "drop --reload")
		}
		p.Restart = RestartKickstart
		p.Notes = append(p.Notes, "the plist is not managed by wt, so it is not re-read; only the running job is restarted")
	case (len(st.Agent.Job.Arguments) > 0 && !slices.Equal(st.Agent.Job.Arguments, st.Agent.Args)) || want.Reload:
		p.Restart = RestartReload
	default:
		p.Restart = defaultRestartKind
	}

	wait := Step{Kind: StepWait, Action: ActionWaitNewServer, Detail: "wait for the new wt-model to answer"}
	switch p.Restart {
	case RestartKickstart:
		p.Steps = []Step{{Kind: StepKickstart, Detail: "restart the running job (launchctl kickstart -k)"}, wait}
	case RestartReload:
		p.Steps = []Step{
			{Kind: StepBootout, Detail: "unload the LaunchAgent (launchctl bootout)"},
			{Kind: StepBootstrap, Path: p.PlistPath, Detail: "load the LaunchAgent from " + p.PlistPath + " (launchctl bootstrap)"},
			wait,
		}
		p.Advice = append(p.Advice, Advice{Warning: true, Text: "run this from a plain terminal; the server is unloaded for a moment"})
	case RestartBootstrap:
		p.Steps = []Step{{Kind: StepBootstrap, Path: p.PlistPath, Detail: "load the LaunchAgent from " + p.PlistPath + " (launchctl bootstrap)"}, wait}
	}

	if st.Sessions.Outcome == SessionsRefused {
		p.Advice = append(p.Advice, Advice{Text: "the running server refuses the token in " + p.TokenFile +
			" \u2014 it was started before the file changed; restarting makes it read the new one"})
	}
	if st.InSession {
		p.Advice = append(p.Advice, Advice{Warning: true, Text: "this command is running inside a session that uses this server; " +
			"its model requests fail until the server answers again \u2014 run it from a plain terminal"})
	}
	p.Question = serviceQuestion(restartClause(st.Sessions), "restart")
	return p, nil
}

// sameListen reports whether two listen addresses are one bind as serve
// records it: serve writes ln.Addr().String() into its runtime record, so
// localhost:N comes back as 127.0.0.1:N and 0.0.0.0:N or :N as [::]:N. The
// wildcard hosts ("", 0.0.0.0, ::) are one class and localhost/127.0.0.1
// another; a wildcard and a loopback bind differ, and the ports must match.
// An address that does not split compares as text.
func sameListen(a, b string) bool {
	if a == b {
		return true
	}
	ha, pa, ea := net.SplitHostPort(a)
	hb, pb, eb := net.SplitHostPort(b)
	if ea != nil || eb != nil {
		return false
	}
	return pa == pb && listenHostClass(ha) == listenHostClass(hb)
}

// listenHostClass is the bind a listen host stands for: "*" for every
// wildcard, 127.0.0.1 for localhost, the canonical IP for an address, the
// lower-cased name otherwise.
func listenHostClass(h string) string {
	switch h {
	case "", "0.0.0.0", "::":
		return "*"
	case "localhost":
		return "127.0.0.1"
	}
	if ip := net.ParseIP(h); ip != nil {
		if ip.IsUnspecified() {
			return "*"
		}
		return ip.String()
	}
	return strings.ToLower(h)
}

// flagValue is the value args give flag, in either the two-token form
// (--flag V) or the joined one (--flag=V); "" when absent.
func flagValue(args []string, flag string) string {
	for i := 1; i < len(args); i++ {
		if args[i] == flag && i+1 < len(args) {
			return args[i+1]
		}
		if v, ok := strings.CutPrefix(args[i], flag+"="); ok {
			return v
		}
	}
	return ""
}

// plural is the singular or the plural word by count (modelmode's twin).
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// Format is the text the user confirms: the steps, numbered, then what is
// left alone and the advice. Deterministic and ASCII apart from the paths it
// names; it never holds a token.
func (p ServicePlan) Format() string {
	var b strings.Builder
	verb := "restart wt-model"
	if p.Op == OpRotate {
		verb = "rotate the wt-model token"
	}
	fmt.Fprintf(&b, "%s in %d %s:\n", verb, len(p.Steps), plural(len(p.Steps), "step", "steps"))
	for i, s := range p.Steps {
		fmt.Fprintf(&b, "  %d. %s\n", i+1, s.Detail)
	}
	if len(p.Notes)+len(p.Advice) > 0 {
		b.WriteString("left alone and notes:\n")
		for _, n := range p.Notes {
			b.WriteString("  - " + n + "\n")
		}
		for _, a := range p.Advice {
			// The advice text keeps the spec's em dash for the command's
			// stderr line; the confirm text is ASCII.
			b.WriteString("  - " + strings.ReplaceAll(a.Text, "—", "-") + "\n")
		}
	}
	return b.String()
}
