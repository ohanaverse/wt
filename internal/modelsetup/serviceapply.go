package modelsetup

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/modelping"
	"github.com/ohanaverse/local-ai-setup/wt/internal/servestate"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tokenfile"
)

// The restart's tunables are variables so a test shrinks them on the fake
// clock; nothing else changes them.
var (
	// RestartTimeout is how long the wait for the new server polls.
	RestartTimeout = 120 * time.Second
	// RestartPoll is the pause between two looks at the runtime record.
	RestartPoll = 500 * time.Millisecond
	// BootstrapRetryWindow is how long a reload retries a bootstrap launchd
	// refuses while it still lists the label.
	BootstrapRetryWindow = 45 * time.Second
	// BootstrapRetryEvery is the pause between two of those retries.
	BootstrapRetryEvery = time.Second
	// ReloadBootoutTimeout is how long a reload waits, after its bootout, for
	// launchd to stop listing the label. It covers serve's graceful shutdown
	// (10 s of HTTP grace, then up to 30 s for jobs) and launchd's own exit
	// timeout, which the Setup path's BootoutTimeout (10 s) does not.
	ReloadBootoutTimeout = 60 * time.Second
)

// maxLogLine caps the err.log line a failure quotes, in runes.
const maxLogLine = 200

// ServiceResult is what ApplyService did: the steps that ran, the one that
// failed and why, whether anything was changed, and what the new server
// reported. It never holds a token.
type ServiceResult struct {
	Done     []Step
	Failed   *Step
	Err      error
	Warnings []string
	Notes    []string
	// Recovery is one line to run by hand after a failure ("" when nothing
	// was changed and nothing need be done).
	Recovery string
	// Changed is true once a token write completed or a launchd change was
	// issued (the latter even when its call returned an error).
	Changed bool
	// Uncertain is true only when a failed durable token write may already
	// have replaced the file although Changed is false. It is never implied
	// by Changed: a pre-write failure leaves both false.
	Uncertain bool
	// PID, Listen and Started are the new server's, set when it answered.
	PID     int
	Listen  string
	Started time.Time
	// NewFingerprint is the new token's fingerprint (tokenfile.Fingerprint),
	// set from the moment a rotate wrote it; never the token.
	NewFingerprint string
	// Stale is where the old token may still be held (rotate only): names
	// only, filled once the file changed.
	Stale StaleReport
}

// serviceEndpoint is the plain-http endpoint of listen, used when the runtime
// record cannot give one.
func serviceEndpoint(listen string, token string) modelping.Endpoint {
	return modelping.Endpoint{URL: servestate.DialURL(listen), Token: token}
}

// ApplyService executes p's steps in order under the plan's lock and stops at
// the first failure. It calls progress with one short line before each step.
// It reads no client sessions (ObserveService did, once) and never holds the
// token: the wait reads the file's current content into a local, hands it to
// the ping seam and drops it.
func ApplyService(ctx context.Context, env Env, p ServicePlan, progress func(string)) ServiceResult {
	if progress == nil {
		progress = func(string) {}
	}
	if p.LockPath == "" {
		return applyServiceOp(ctx, env, p, progress)
	}
	var r ServiceResult
	if err := env.FS.WithLock(p.LockPath, func() error {
		r = applyServiceOp(ctx, env, p, progress)
		return nil
	}); err != nil {
		return ServiceResult{Err: fmt.Errorf("take the setup lock %s: %w", p.LockPath, err), Recovery: "nothing was changed: no step ran"}
	}
	return r
}

// applyServiceOp revalidates the confirmed plan against the service as it is
// now, under ApplyService's lock, then runs it by op. The fresh observation
// skips client sessions: their count belongs to the question already answered,
// and must not be read from a server this apply may be restarting.
func applyServiceOp(ctx context.Context, env Env, p ServicePlan, progress func(string)) ServiceResult {
	// An already-cancelled apply reaches the existing pre-step cancellation
	// branches. They change nothing, so no fresh observation is needed.
	if ctx.Err() == nil {
		fresh, err := BuildServicePlan(ObserveService(ctx, env, ServiceObserve{SkipSessions: true}), ServiceWant{
			Op: p.Op, Reload: p.reload,
			NoRestart: p.Op == OpRotate && p.Restart == RestartNone, ScanTranscripts: p.ScanTranscripts,
		})
		if err != nil {
			return ServiceResult{Err: fmt.Errorf("the model server changed after this plan was confirmed: %w", err)}
		}
		if difference := servicePlanDifference(p, fresh); difference != "" {
			return ServiceResult{Err: errors.New("the model server changed after this plan was confirmed: " + modelping.Clean(difference) + "; make a fresh plan; nothing was changed")}
		}
		// A server another restart started while the question was open is not
		// this apply's new server. Wait from the record read under the lock.
		p.Before = fresh.Before
	}
	if p.Op == OpRotate {
		return applyRotate(ctx, env, p, progress)
	}
	return applyServiceSteps(ctx, env, p, progress)
}

// servicePlanDifference names the first identity difference between the plan
// the user confirmed and one built from the locked, current service state.
// These fields decide which file and plist the steps touch and how the server
// is restarted; changed notes or session counts do not change those actions.
func servicePlanDifference(confirmed, fresh ServicePlan) string {
	switch {
	case confirmed.TokenFile != fresh.TokenFile:
		return fmt.Sprintf("the token file was %s and is now %s", confirmed.TokenFile, fresh.TokenFile)
	case confirmed.PlistPath != fresh.PlistPath:
		return fmt.Sprintf("the plist was %s and is now %s", confirmed.PlistPath, fresh.PlistPath)
	case confirmed.Restart != fresh.Restart:
		return fmt.Sprintf("the restart was %s and is now %s", confirmed.Restart, fresh.Restart)
	case confirmed.Listen != fresh.Listen:
		return fmt.Sprintf("the listen address was %s and is now %s", confirmed.Listen, fresh.Listen)
	}
	return ""
}

func applyServiceSteps(ctx context.Context, env Env, p ServicePlan, progress func(string)) ServiceResult {
	if p.Restart == RestartReload {
		return applyReload(ctx, env, p, progress)
	}
	var r ServiceResult
	began := env.Host.Now()
	// loaded says whether launchd lists the job as far as this apply knows:
	// it picks the by-hand recovery.
	loaded := p.Restart != RestartBootstrap
	fail := func(s Step, err error) ServiceResult {
		r.Failed = &s
		r.Err = fmt.Errorf("%s: %w", stepLabel(s), err)
		r.Recovery = serviceRecovery(env, p, loaded)
		return r
	}
	for _, s := range p.Steps {
		if err := ctx.Err(); err != nil {
			return fail(s, err)
		}
		progress(stepLabel(s))
		switch {
		case s.Kind == StepKickstart:
			r.Changed = true
			if err := env.Launchd.Kickstart(ctx, env.ServeLabel(), true); err != nil {
				return fail(s, err)
			}
		case s.Kind == StepBootstrap && p.Restart == RestartBootstrap:
			if why := agentLabelChanged(env, s.Path); why != "" {
				// No by-hand recovery: it would load the plist just refused.
				r.Failed = &s
				r.Err = fmt.Errorf("%s: %w", stepLabel(s), labelChangedError(why, "nothing was loaded"))
				return r
			}
			r.Changed = true
			if err := env.Launchd.Bootstrap(ctx, s.Path); err != nil {
				return fail(s, err)
			}
			loaded = true
		case s.Kind == StepWait && s.Action == ActionWaitNewServer:
			if err := waitNewServer(ctx, env, p, &r, began); err != nil {
				return fail(s, err)
			}
		default:
			// A step this engine does not run for the plan's restart kind
			// stops the apply here.
			return fail(s, fmt.Errorf("the %s restart has no %s step this engine runs", p.Restart, s.Kind))
		}
		r.Done = append(r.Done, s)
	}
	return r
}

// reloadSteps picks the three steps of a reload plan: the bootout, the
// bootstrap and the wait. ok is false for a plan that does not hold all three
// (nothing is then changed).
func reloadSteps(p ServicePlan) (out, in, wait Step, ok bool) {
	var haveOut, haveIn, haveWait bool
	for _, s := range p.Steps {
		switch {
		case s.Kind == StepBootout && !haveOut:
			out, haveOut = s, true
		case s.Kind == StepBootstrap && !haveIn:
			in, haveIn = s, true
		case s.Kind == StepWait && s.Action == ActionWaitNewServer && !haveWait:
			wait, haveWait = s, true
		}
	}
	return out, in, wait, haveOut && haveIn && haveWait
}

// applyReload is the reload restart: bootout, then bootstrap, then the wait.
// Between the bootout and the accepted bootstrap the server is unloaded, so
// the whole window runs on a context the caller cannot cancel and under the
// signal shield: a Ctrl-C there would strand the server unloaded. The shield
// is lifted exactly once, after the bootstrap was accepted (the wait is
// interruptible again) or, when it never was, after the by-hand recovery has
// been handed to progress. A write of the restart-last file is best effort
// and holds no token.
func applyReload(ctx context.Context, env Env, p ServicePlan, progress func(string)) ServiceResult {
	var r ServiceResult
	release := env.shield()
	lifted := false
	lift := func() {
		if !lifted {
			lifted = true
			release()
		}
	}
	outStep, inStep, waitStep, ok := reloadSteps(p)
	if !ok {
		lift()
		r.Err = errors.New("the reload plan lacks its bootout, bootstrap or wait step; nothing was changed")
		return r
	}
	if err := ctx.Err(); err != nil {
		lift()
		r.Failed = &outStep
		r.Err = fmt.Errorf("%s: %w", stepLabel(outStep), err)
		return r
	}
	// From here until the bootstrap is accepted or the window ends nothing the
	// caller does can cancel a call.
	ctx2 := context.WithoutCancel(ctx)
	began := env.Host.Now()
	uid := strconv.Itoa(env.Host.UID())
	byHandStart := "launchctl bootstrap gui/" + uid + " " + p.PlistPath
	last := func(state, recovery string) {
		if p.LastPath == "" {
			return
		}
		body := "state: " + state + "\nplist: " + p.PlistPath + "\nlisten: " + p.Listen + "\n"
		if recovery != "" {
			body += "recovery: " + recovery + "\n"
		}
		if err := env.FS.WriteAtomic(p.LastPath, []byte(body), 0o600); err != nil {
			r.Warnings = append(r.Warnings, "could not write "+p.LastPath+": "+modelping.Clean(fsReason(err)))
		}
	}

	progress(stepLabel(outStep))
	// The bootstrap re-reads the plist's own Label (#822); reading it before
	// the bootout too means a plist changed since the plan leaves the running
	// server alone instead of unloaded.
	if why := agentLabelChanged(env, p.PlistPath); why != "" {
		r.Err = fmt.Errorf("%s: %w", stepLabel(inStep), labelChangedError(why, "nothing was changed"))
		lift()
		return r
	}
	last("bootout starting", "if the server is gone: "+byHandStart)
	check := "check with: launchctl print gui/" + uid + "/" + env.ServeLabel() + "; if it is gone, start it by hand: " + byHandStart
	warning, issued, err := reloadBootout(ctx2, env)
	if !issued {
		// launchctl refused the bootout and the job still runs the old
		// server: nothing was unloaded.
		r.Failed = &outStep
		r.Err = fmt.Errorf("%s: %w", stepLabel(outStep), err)
		r.Recovery = check
		last("bootout refused, the server was not stopped", r.Recovery)
		lift()
		return r
	}
	r.Changed = true
	if err != nil {
		// launchd took the bootout, yet the old server still runs after the
		// whole shutdown window: a bootstrap now would fail or race it.
		r.Failed = &outStep
		r.Err = fmt.Errorf("%s: %w", stepLabel(outStep), err)
		r.Recovery = check
		last("bootout issued, but launchd still runs the old server", r.Recovery)
		progress(r.Recovery)
		lift()
		return r
	}
	if warning != "" {
		r.Warnings = append(r.Warnings, warning)
	}
	r.Done = append(r.Done, outStep)

	progress(stepLabel(inStep))
	if why := agentLabelChanged(env, p.PlistPath); why != "" {
		r.Failed = &inStep
		r.Err = fmt.Errorf("%s: %w", stepLabel(inStep), labelChangedError(why, "nothing was loaded"))
		r.Recovery = "the server is unloaded: once " + p.PlistPath + " carries the Label " + env.ServeLabel() + " again, start it by hand: " + byHandStart
		last("bootstrap refused, the plist's Label changed, the server is unloaded", r.Recovery)
		progress(r.Recovery)
		lift()
		return r
	}
	deadline := env.Host.Now().Add(BootstrapRetryWindow)
	var berr error
	for {
		if berr = env.Launchd.Bootstrap(ctx2, p.PlistPath); berr == nil {
			break
		}
		// A launchctl that failed after launchd took the request (a signal,
		// say) leaves the job loaded, and every retry would fail with
		// "already loaded": a loaded job goes to the wait instead.
		if job, perr := env.Launchd.Print(ctx2, env.ServeLabel()); perr == nil && job.Loaded {
			r.Warnings = append(r.Warnings, "launchctl bootstrap failed ("+modelping.Clean(berr.Error())+"), but launchd lists the job; waiting for it")
			berr = nil
			break
		}
		if !env.Host.Now().Before(deadline) {
			break
		}
		if serr := env.Host.Sleep(ctx2, BootstrapRetryEvery); serr != nil {
			berr = fmt.Errorf("%w (retry interrupted: %v)", berr, serr)
			break
		}
	}
	if berr != nil {
		r.Failed = &inStep
		r.Err = fmt.Errorf("%s: %w", stepLabel(inStep), berr)
		r.Recovery = "to start it by hand: " + byHandStart
		last("bootstrap failed, the server is unloaded", r.Recovery)
		// The recovery is out before the shield drops: a second Ctrl-C may
		// escape only once the user has been told what to run.
		progress(r.Recovery)
		lift()
		return r
	}
	r.Done = append(r.Done, inStep)
	last("bootstrapped, waiting for the new server", "")
	lift()

	// A Ctrl-C the shield swallowed in the window above has still cancelled
	// the caller's context (main's signal context sees it too); the wait then
	// runs to its end on the uncancellable one, so a server that is starting
	// is not reported as a failed restart. A second Ctrl-C now ends the
	// process (main restored the default action after the first).
	waitCtx := ctx
	if ctx.Err() != nil {
		waitCtx = ctx2
	}
	progress(stepLabel(waitStep))
	if werr := waitNewServer(waitCtx, env, p, &r, began); werr != nil {
		r.Failed = &waitStep
		r.Err = fmt.Errorf("%s: %w", stepLabel(waitStep), werr)
		r.Recovery = serviceRecovery(env, p, true)
		last("the new server did not answer: "+modelping.Clean(werr.Error()), r.Recovery)
		return r
	}
	r.Done = append(r.Done, waitStep)
	last("done, the new server answers", "")
	return r
}

// reloadBootout unloads the agent for a reload and waits, up to
// ReloadBootoutTimeout, for launchd to stop listing it. issued says whether
// the stop may have been taken: false only when launchctl refused it while
// the job plainly runs on, or when it errored and the same old process is
// still listed at the end of the window (nothing changed either way). With
// issued true, err wraps errStillListed when launchd took the bootout but
// still runs the same old process after the window; nil means go on to the
// bootstrap (the label is gone, or listed without the old process).
func reloadBootout(ctx context.Context, env Env) (warning string, issued bool, err error) {
	oldPID := 0
	if job, perr := env.Launchd.Print(ctx, env.ServeLabel()); perr == nil && job.Loaded && job.Running {
		oldPID = job.PID
	}
	accepted := true
	if berr := env.Launchd.Bootout(ctx, env.ServeLabel()); berr != nil {
		job, perr := env.Launchd.Print(ctx, env.ServeLabel())
		switch {
		case perr == nil && !job.Loaded:
			return notLoadedWarning(env.ServeLabel()), true, nil
		case perr == nil && job.Running && !bootoutMayBeIssued(berr):
			return "", false, berr
		}
		// launchd may be unloading it: poll as for an accepted bootout.
		accepted, err = false, berr
	}
	gone, last, werr := waitUnlisted(ctx, env, env.ServeLabel(), ReloadBootoutTimeout)
	if werr != nil {
		// Only a sleep the context ended stops the poll early; ctx is the
		// uncancellable reload context, so this is a test seam's error.
		return "", accepted, werr
	}
	if gone || !last.Loaded || !last.Running || (oldPID != 0 && last.PID != oldPID) {
		return "", true, nil
	}
	if !accepted {
		return "", false, err
	}
	target := "gui/" + strconv.Itoa(env.Host.UID()) + "/" + env.ServeLabel()
	return "", true, &stillListedError{fmt.Sprintf("launchd took the bootout but still runs %s (pid %d) %s later; check with `launchctl print %s`",
		env.ServeLabel(), last.PID, ReloadBootoutTimeout, target)}
}

// applyRotate runs a rotate plan: its first step writes a generated token to
// the token file, the rest (when there are any) is the restart engine's, and
// the stale-copy scan closes it. The old token is a local of this function:
// it is read once, used to scan and to scrub, and never stored, formatted or
// handed to progress. The new token is written, never kept: only its
// fingerprint leaves this frame.
func applyRotate(ctx context.Context, env Env, p ServicePlan, progress func(string)) ServiceResult {
	var r ServiceResult
	if len(p.Steps) == 0 || p.Steps[0].Kind != StepRotateToken {
		r.Err = errors.New("the rotate plan has no token step; nothing was changed")
		return r
	}
	step := p.Steps[0]
	const untouched = "nothing was changed: the token file is as it was"
	if err := ctx.Err(); err != nil {
		r.Failed, r.Recovery = &step, untouched
		r.Err = fmt.Errorf("%s: %w", stepLabel(step), err)
		return r
	}
	progress(stepLabel(step))
	// A read error or an empty file is an empty old token, which matches
	// nothing.
	old := ""
	if raw, err := env.FS.ReadFile(step.Path); err == nil {
		old = strings.TrimSpace(string(raw))
	}
	tok, err := newToken(env)
	if err != nil {
		r.Failed, r.Recovery = &step, untouched
		r.Err = fmt.Errorf("%s: %s", stepLabel(step), modelping.Clean(err.Error()))
		return r
	}
	// scrub removes both tokens from a text a seam or a log may have quoted.
	scrub := func(s string) string {
		for _, t := range []string{old, tok} {
			if t != "" {
				s = strings.ReplaceAll(s, t, "[token]")
			}
		}
		return s
	}
	if err := env.FS.WriteAtomic(step.Path, []byte(tok+"\n"), 0o600); err != nil {
		// No restart was issued, so Changed stays false. But WriteFileDurable
		// renames before it fsyncs the directory, so a late failure can
		// already have replaced the file: "nothing was changed" would claim
		// more than is known.
		r.Failed = &step
		r.Uncertain = true
		r.Recovery = "no restart was issued, but the write may already have replaced " + step.Path + " (a durable write renames before its last fsync): check with wt-model token status"
		r.Err = fmt.Errorf("%s: %s", stepLabel(step), scrub(modelping.Clean(fsReason(err))))
		return r
	}
	r.Changed = true
	r.NewFingerprint = tokenfile.Fingerprint(tok)
	r.Done = append(r.Done, step)

	if p.Restart == RestartNone {
		r.Notes = append(r.Notes, "the server still holds the old token: run wt-model restart")
	} else {
		rest := p
		rest.Steps = p.Steps[1:]
		res := applyServiceSteps(ctx, env, rest, progress)
		res.Done = append(r.Done, res.Done...)
		res.Changed, res.NewFingerprint = true, r.NewFingerprint
		r = res
		if r.Err != nil {
			if msg := r.Err.Error(); scrub(msg) != msg {
				r.Err = errors.New(scrub(msg))
			}
			rec := fmt.Sprintf("the new token is in %s (fingerprint %s) but the server may still hold the old one: run wt-model restart, then wt-model token status",
				p.TokenFile, r.NewFingerprint)
			if r.Recovery != "" {
				rec += "; " + scrub(r.Recovery)
			}
			r.Recovery = rec
		}
		for i, w := range r.Warnings {
			r.Warnings[i] = scrub(w)
		}
	}

	// The scan outlives a Ctrl-C (as the reload window does): it is the only
	// record of which files still hold the old token, which is kept nowhere
	// else, and the transcript walk stays bounded by ScanTranscriptBudget.
	r.Stale = ScanStale(context.WithoutCancel(ctx), env, ServiceState{Home: p.Home, ConfigHome: p.ConfigHome, Token: TokenFileState{Path: p.TokenFile}},
		old, ScanOptions{Transcripts: p.ScanTranscripts})
	return r
}

// RepeatsRecovery says whether a progress line the apply printed is the
// recovery r carries, so a caller that shows r.Recovery on its own can leave
// that line out. The reload prints its recovery as a progress line before its
// Ctrl-C shield drops; a restart's Recovery is that line itself, a rotate's
// wraps it as "the new token is in ...; <line>". Nothing else matches: a
// step label is never a recovery.
func (r ServiceResult) RepeatsRecovery(line string) bool {
	if line == "" || r.Recovery == "" {
		return false
	}
	return r.Recovery == line || strings.HasSuffix(r.Recovery, "; "+line)
}

// serviceRecovery is the one by-hand line for a restart that did not finish;
// it holds no token.
func serviceRecovery(env Env, p ServicePlan, loaded bool) string {
	uid := strconv.Itoa(env.Host.UID())
	if !loaded {
		return "to start it by hand: launchctl bootstrap gui/" + uid + " " + p.PlistPath
	}
	return "to restart it by hand: launchctl kickstart -k gui/" + uid + "/" + env.ServeLabel()
}

// waitNewServer polls the runtime record until a new server (another pid, or
// a later start) is alive and answers the token file's current content, or
// RestartTimeout has passed on the Host clock. On success it fills r's PID,
// Listen and Started. began is when the restart's first launchd step was
// about to run: a failure quotes the err log only when it changed since.
func waitNewServer(ctx context.Context, env Env, p ServicePlan, r *ServiceResult, began time.Time) error {
	deadline := env.Host.Now().Add(RestartTimeout)
	for {
		var (
			rec      servestate.Record
			haveRec  bool
			pingFail string
			newDead  bool
		)
		if cur, ok, err := env.Record.Read(); err == nil && ok {
			rec, haveRec = cur, true
		}
		if haveRec && (rec.PID != p.Before.PID || rec.Started.After(p.Before.Started)) {
			if !env.pidAlive(rec.PID) {
				newDead = true
			} else if fail := pingNewServer(ctx, env, p, rec); fail == "" {
				r.PID, r.Listen, r.Started = rec.PID, rec.Listen, rec.Started
				return nil
			} else {
				pingFail = fail
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !env.Host.Now().Before(deadline) {
			return errors.New(timeoutText(env, p, rec, haveRec, pingFail, newDead, began))
		}
		if err := env.Host.Sleep(ctx, RestartPoll); err != nil {
			return err
		}
	}
}

// pingNewServer asks the new server whether it answers the token file's
// current content; "" is an answer, anything else is why it did not. The token
// lives in a local for the call and is never formatted.
func pingNewServer(ctx context.Context, env Env, p ServicePlan, rec servestate.Record) string {
	raw, err := env.FS.ReadFile(p.TokenFile)
	if err != nil {
		return "cannot read the token file " + p.TokenFile + ": " + modelping.Clean(fsReason(err))
	}
	tok := strings.TrimSpace(string(raw))
	ep, eerr := rec.Endpoint(tok)
	if eerr != nil {
		ep = serviceEndpoint(p.Listen, tok)
	}
	_, _, _, perr := env.Net.Ping(ctx, ep)
	if perr == nil {
		return ""
	}
	var unauth *modelping.UnauthorizedError
	var trust *modelping.TLSTrustError
	var head string
	switch {
	case errors.As(perr, &unauth):
		head = "the new wt-model answers but refuses the token in " + p.TokenFile
	case errors.As(perr, &trust):
		head = "the new wt-model answers over TLS but its certificate is not trusted"
	default:
		addr := rec.Listen
		if addr == "" {
			addr = p.Listen
		}
		head = "the new wt-model has not answered at " + servestate.DialAddr(addr)
	}
	cause := modelping.Clean(perr.Error())
	if tok != "" {
		// An error from a seam may quote what it was given; the token never
		// reaches a message, whatever the cause says.
		cause = strings.ReplaceAll(cause, tok, "[token]")
	}
	if cause != "" {
		head += ": " + cause
	}
	return head
}

// timeoutText says why the wait ran out, from what its last look saw. It
// names only commands this build has.
func timeoutText(env Env, p ServicePlan, rec servestate.Record, haveRec bool, pingFail string, newDead bool, began time.Time) string {
	printCmd := "launchctl print gui/" + strconv.Itoa(env.Host.UID()) + "/" + env.ServeLabel()
	switch {
	case pingFail != "":
		return pingFail
	case newDead:
		msg := fmt.Sprintf("the new wt-model (pid %d) exited at once", rec.PID)
		if line := redactToken(env, p, lastErrLogLine(env, time.Time{})); line != "" {
			msg += ": " + line
		}
		return msg
	case haveRec && rec.PID == p.Before.PID && env.pidAlive(p.Before.PID):
		return fmt.Sprintf("the old wt-model (pid %d) is still shutting down and no new server has started; nothing was lost: wait, then run wt-model token status (or check with: %s)", p.Before.PID, printCmd)
	}
	// A serve that fails before it listens (a bad [gateway] pair, a held
	// port, LiteLLM not set) writes no runtime record; its reason is in the
	// err log, quoted when the log changed during this restart.
	msg := fmt.Sprintf("no new wt-model started within %s; check with: %s or wt-model token status, then run wt-model restart again", RestartTimeout, printCmd)
	if line := redactToken(env, p, lastErrLogLine(env, began)); line != "" {
		msg += "; last line of ~/.wt-model.err.log: " + line
	}
	return msg
}

// redactToken removes the token file's current content from a line quoted
// from elsewhere (a log), so no message ever holds it.
func redactToken(env Env, p ServicePlan, line string) string {
	if line == "" || p.TokenFile == "" {
		return line
	}
	raw, err := env.FS.ReadFile(p.TokenFile)
	if err != nil {
		return line
	}
	if tok := strings.TrimSpace(string(raw)); tok != "" {
		line = strings.ReplaceAll(line, tok, "[token]")
	}
	return line
}

// lastErrLogLine is the last non-empty line of the agent's stderr log, cleaned
// and capped; a missing or unreadable log, or one not changed since since
// (when since is set), gives "".
func lastErrLogLine(env Env, since time.Time) string {
	path := errLogPath(env, Plan{})
	if !since.IsZero() {
		info, err := env.FS.Stat(path)
		if err != nil || info.ModTime().Before(since) {
			return ""
		}
	}
	raw, err := env.FS.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(string(raw), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := modelping.Clean(lines[i])
		if line == "" {
			continue
		}
		if r := []rune(line); len(r) > maxLogLine {
			line = string(r[:maxLogLine])
		}
		return line
	}
	return ""
}
