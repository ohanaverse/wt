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

// Advice is one line of the plan's advice: a warning or a note. Format lists
// it under "left alone and notes:", a warning labeled "warning: "; that is the
// one place the CLI prints it (#820).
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
	Question string
	Restart  RestartKind
	// reload records an explicit --reload, not a reload Restart kind inferred
	// from differing arguments: revalidation must recheck the latter.
	reload    bool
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
	// Home and ConfigHome are the host's, copied from the state by a rotate
	// plan: ApplyService takes only the plan, and the stale-copy scan needs
	// them with TokenFile.
	Home, ConfigHome string
	// ScanTranscripts is the caller's ask (rotate only) to scan the agents'
	// transcript directories too.
	ScanTranscripts bool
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

// BuildServicePlan decides the steps that restart the model server, or
// replace its token and restart it, from st. It is pure: everything it needs
// is in st. A refusal is a *RefusalError and leaves no step behind.
func BuildServicePlan(st ServiceState, want ServiceWant) (ServicePlan, error) {
	switch want.Op {
	case OpRestart:
		return buildRestartPlan(st, want)
	case OpRotate:
		return buildRotatePlan(st, want)
	}
	return ServicePlan{}, &RefusalError{Reasons: []string{reason(fmt.Sprintf("service operation %q is not known", string(want.Op)), "use restart")}}
}

// restartShape is how a restart brings the server back, as restart and rotate
// both need it: the kind, the steps, the notes and advice that go with them,
// the question's clause, and the listen address and token file the restarted
// server reads.
type restartShape struct {
	Kind   RestartKind
	Steps  []Step
	Notes  []string
	Advice []Advice
	// Clause is the question without its "; VERB anyway?" tail.
	Clause string
	// Listen and TokenFile are what the restarted server is started with.
	Listen, TokenFile string
}

// unusableAgent is the fact that stops a LaunchAgent restart before anything
// else: the platform, a missing plist or an unreadable one. readErr is true
// for the last. "" means none of the three applies.
func unusableAgent(st ServiceState) (fact string, readErr bool) {
	switch {
	case !st.Platform.OK:
		return "the LaunchAgent cannot be used here: " + st.Platform.Reason, false
	case !st.Agent.Present:
		return "no wt-model LaunchAgent plist at " + st.Agent.PlistPath, false
	case st.Agent.Err != "":
		return "the LaunchAgent plist " + st.Agent.PlistPath + " cannot be read (" + st.Agent.Err + ")", true
	}
	return "", false
}

// checkRecordMatchesPlist is rule 3: a live record of a server the plist did
// not start. A live record whose pid is the loaded job's describes the
// agent's own server: an edited plist then differs from it by design and the
// reload handles that. Only a record of another process (a serve started by
// hand) is compared with the plist, by the address serve binds. An empty name
// in the plist says nothing and is not compared.
func checkRecordMatchesPlist(st ServiceState) (fact string, disagree bool) {
	rec := st.Record.Record
	if !st.Record.Seen || !st.Record.Alive {
		return "", false
	}
	job := st.Agent.Job
	if job.Loaded && job.Running && job.PID != 0 && rec.PID == job.PID {
		return "", false
	}
	if (st.Agent.TokenFile != "" && filepath.Clean(rec.TokenFile) != filepath.Clean(st.Agent.TokenFile)) ||
		(st.Agent.Listen != "" && !sameListen(rec.Listen, st.Agent.Listen)) {
		return fmt.Sprintf("the running server was not started by the LaunchAgent: it uses %s with %s, the plist names %s with %s",
			rec.Listen, rec.TokenFile, st.Agent.Listen, st.Agent.TokenFile), true
	}
	return "", false
}

// splitProblem splits a token problem line into its fact and its way out: the
// text after the last "; " is the way out ("run wt-model setup" when there is
// none).
func splitProblem(problem string) (fact, wayOut string) {
	fact, wayOut = problem, "run wt-model setup"
	if i := strings.LastIndex(problem, "; "); i >= 0 {
		fact, wayOut = problem[:i], problem[i+2:]
	}
	return fact, wayOut
}

// planRestartShape decides how the server is restarted: the restart rules 1
// and 2 (a usable agent), 3 (the record matches the plist, where it always
// sat), 4 (the token file serve would load), 5 (the TLS pair), 6 (the kind
// and its steps) and 7 (the notes and advice). For OpRotate it skips rule 4:
// the write fixes a missing, empty or loose file, and rotate's own target
// checks decide what still refuses.
func planRestartShape(st ServiceState, want ServiceWant) (restartShape, error) {
	refuse := func(fact, wayOut string) (restartShape, error) {
		return restartShape{}, &RefusalError{Reasons: []string{reason(fact, wayOut)}}
	}
	// byHand is the way out of a host where the LaunchAgent cannot be used:
	// the live server's own command, else setup.
	byHand := "wt-model setup"
	if st.Record.Seen && st.Record.Alive {
		byHand = "restart it by hand with: " + ServeCommand(st.Record.Record.Listen, st.Record.Record.TokenFile)
	}

	if fact, readErr := unusableAgent(st); fact != "" {
		if readErr {
			return refuse(fact, "fix or remove it, or run wt-model setup")
		}
		return refuse(fact, byHand)
	}
	if st.Agent.LabelMismatch != "" {
		return refuse(st.Agent.LabelMismatch, "move it aside or remove it yourself, or unset "+LabelEnv)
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
	if fact, disagree := checkRecordMatchesPlist(st); disagree {
		return refuse(fact, "stop that server, or run wt-model setup to make the plist match it")
	}
	if want.Op != OpRotate && st.Token.Problem != "" {
		fact, wayOut := splitProblem(st.Token.Problem)
		return refuse(fact, wayOut)
	}
	// A key pair serve itself would refuse (a loose key, a key that is not the
	// certificate's) stops the plan before the old server is gone, not in the
	// err log after launchd's KeepAlive has looped on it (#698).
	if st.TLSPair != "" {
		return refuse("serve would refuse to start with the [gateway] TLS settings: "+st.TLSPair,
			"fix tls_cert and tls_key under [gateway] in the wt-model home's config.toml, or remove both for plain http")
	}

	sh := restartShape{Listen: listen, TokenFile: tokenFile, Clause: restartClause(st.Sessions)}
	switch {
	case !st.Agent.Job.Loaded:
		sh.Kind = RestartBootstrap
	case !st.Agent.Managed:
		if want.Reload {
			return refuse("wt never boots out and bootstraps a plist it did not write", "drop --reload")
		}
		sh.Kind = RestartKickstart
		sh.Notes = append(sh.Notes, "the plist is not managed by wt, so it is not re-read; only the running job is restarted")
	case (len(st.Agent.Job.Arguments) > 0 && !slices.Equal(st.Agent.Job.Arguments, st.Agent.Args)) || want.Reload:
		sh.Kind = RestartReload
	default:
		sh.Kind = defaultRestartKind
	}

	wait := Step{Kind: StepWait, Action: ActionWaitNewServer, Detail: "wait for the new wt-model to answer"}
	switch sh.Kind {
	case RestartKickstart:
		sh.Steps = []Step{{Kind: StepKickstart, Detail: "restart the running job (launchctl kickstart -k)"}, wait}
	case RestartReload:
		sh.Steps = []Step{
			{Kind: StepBootout, Detail: "unload the LaunchAgent (launchctl bootout)"},
			{Kind: StepBootstrap, Path: st.Agent.PlistPath, Detail: "load the LaunchAgent from " + st.Agent.PlistPath + " (launchctl bootstrap)"},
			wait,
		}
		sh.Advice = append(sh.Advice, Advice{Warning: true, Text: "run this from a plain terminal; the server is unloaded for a moment"})
	case RestartBootstrap:
		sh.Steps = []Step{{Kind: StepBootstrap, Path: st.Agent.PlistPath, Detail: "load the LaunchAgent from " + st.Agent.PlistPath + " (launchctl bootstrap)"}, wait}
	}

	if n := labelOverrideNote(st.Agent); n != "" {
		sh.Notes = append(sh.Notes, n)
	}
	if n := labelRedirectNote(st.Agent); n != "" {
		sh.Advice = append(sh.Advice, Advice{Warning: true, Text: n})
	}
	if st.Sessions.Outcome == SessionsRefused {
		sh.Advice = append(sh.Advice, Advice{Text: "the running server refuses the token in " + tokenFile +
			" \u2014 it was started before the file changed; restarting makes it read the new one"})
	}
	if st.InSession {
		sh.Advice = append(sh.Advice, Advice{Warning: true, Text: "this command is running inside a session that uses this server; " +
			"its model requests fail until the server answers again \u2014 run it from a plain terminal"})
	}
	return sh, nil
}

func buildRestartPlan(st ServiceState, want ServiceWant) (ServicePlan, error) {
	sh, err := planRestartShape(st, want)
	if err != nil {
		return ServicePlan{}, err
	}
	p := ServicePlan{
		Op:        want.Op,
		Listen:    sh.Listen,
		TokenFile: sh.TokenFile,
		PlistPath: st.Agent.PlistPath,
		LockPath:  SetupLockPath(st.ConfigHome),
		LastPath:  RestartLastPath(st.ConfigHome),
		Restart:   sh.Kind,
		reload:    want.Reload,
		Steps:     sh.Steps,
		Notes:     sh.Notes,
		Advice:    sh.Advice,
		Question:  serviceQuestion(sh.Clause, "restart"),
	}
	if st.Record.Seen {
		p.Before.PID, p.Before.Started = st.Record.Record.PID, st.Record.Record.Started
	}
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
	v, _ := flagLookup(args, flag)
	return v
}

// flagLookup is flagValue that also says whether the flag was given, so an
// explicit empty value (--token-dir "") is told apart from no flag.
func flagLookup(args []string, flag string) (string, bool) {
	for i := 1; i < len(args); i++ {
		if args[i] == flag && i+1 < len(args) {
			return args[i+1], true
		}
		if v, ok := strings.CutPrefix(args[i], flag+"="); ok {
			return v, true
		}
	}
	return "", false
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
			// The advice text keeps the spec's em dash; the confirm text is
			// ASCII. A warning says so: this is the only place it is printed.
			label := ""
			if a.Warning {
				label = "warning: "
			}
			b.WriteString("  - " + label + strings.ReplaceAll(a.Text, "—", "-") + "\n")
		}
	}
	return b.String()
}
