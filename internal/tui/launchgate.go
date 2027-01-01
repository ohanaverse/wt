package tui

import (
	"cmp"
	"errors"
	"fmt"
	"os"

	"github.com/charmbracelet/x/term"
	"github.com/ohanaverse/wt/internal/exitcode"
	"github.com/ohanaverse/wt/internal/launchwarn"
	"github.com/ohanaverse/wt/internal/rootclaim"
	"github.com/ohanaverse/wt/internal/sessionclaim"
	"github.com/ohanaverse/wt/internal/worktree"
)

// launchCreation is a pick that owes its worktree at the commit point: a bare
// branch (a branch no worktree checks out yet) or a remote-only branch (a
// local branch tracking it). The pick resolves the plan read-only — nothing
// exists yet — so the gate can state the creation in launchwarn's frozen
// wording and a declined gate creates nothing. plan.Ensure makes the worktree
// only once the person has continued, at exactly plan.Path(), which is the
// path the launch's command was built for.
type launchCreation struct {
	repoRoot string
	name     string // what the row named: a branch, or <remote>/<branch>
	plan     *worktree.Plan
}

// target is the launch's already-read Target: the creation's facts (the
// branch, its tracking ref and the path it goes to), so Check prints the
// creation line as the one informational line before anything exists.
func (c *launchCreation) target() (launchwarn.Target, error) {
	return launchwarn.ForNew(c.repoRoot, c.plan)
}

// ensure creates (or reuses) the worktree the pick owes and returns its path.
// plan.Ensure is idempotent: a branch or worktree that already existed is
// reused unchanged.
func (c *launchCreation) ensure() (string, error) {
	return c.plan.Ensure()
}

// rootClaimRelease removes this session's claim on the launch's worktree. It
// is set by claimLaunch and called through releaseRootClaim, mirroring cmd/wt-session.
var rootClaimRelease = func() {}

// releaseRootClaim removes this session's claim on the launch's worktree, if
// it holds one. Safe to call more than once: every run command calls it after
// the agent exits, and a declined gate before any claim is a no-op.
func releaseRootClaim() {
	release := rootClaimRelease
	rootClaimRelease = func() {}
	release()
}

// launchTarget is the already-read Target of the launch this model is bound
// to: the owed creation's (ForNew) when the pick was a bare or remote-only
// branch, otherwise the directory's (ForDir, or ForDirKnownDirt when a list
// row holds the dirt already) — read when the run command runs, so a session
// that appeared after the pick is named in the warnings like any other — with
// the picked list row's own facts folded in (foldRowFacts).
// A read failure is the caller's to note (gateFor); the partial Target still
// carries what was learned.
//
// The picker's root row names the repository root explicitly and carries the
// root warning into the one confirmation like every other warning: choosing
// it is not consent. RootChosen is consent only where the person gave it —
// the --root flag on the flag paths (RunE), and ForDir's ancestor-held case.
// A root nobody else holds therefore still asks its one question naming the
// root; one another session holds names the holder in that same question.
func (m model) launchTarget() (launchwarn.Target, error) {
	var row *launchwarn.Target
	if m.pickedRow != nil {
		row = launchwarn.FromRow(*m.pickedRow)
	}
	if m.creation != nil {
		t, err := m.creation.target()
		return foldRowFacts(t, row), err
	}
	dir := m.selectedPath
	if dir == "" {
		dir = m.prePath
	}
	if row != nil {
		// A list pick's row already holds the dirt (raw losses): its answer
		// goes in place of ForDir's probe (ForDirKnownDirt), so the
		// full-tree `git status` scan is skipped outright — not run and its
		// answer thrown away — while the person waits at the commit point.
		t, err := launchwarn.ForDirKnownDirt(dir, row.Dirty)
		return foldRowFacts(t, row), err
	}
	return launchwarn.ForDir(dir)
}

// foldRowFacts folds the picked list row's mapped facts (launchwarn.FromRow;
// nil when the pick came from no row) into the live read t: row facts win for
// the PR state and number, the dirt and the gone upstream. The PR facts are
// what ForDir and ForNew leave zero "for a caller that has a cleanup row to
// set them" (the upstream is read live from git now, and a row's gathered
// answer still wins here); the dirt is the row's raw answer, which the
// ForDir branch passes in as the gathered value so no probe runs to be
// overwritten (ForDir probes dirt for the callers that have no row — preset
// paths, typed names, cmd/wt-session's confirmLaunch — and keeps doing so).
// Everything else keeps its existing source — the holders, the root's branch
// and default, the hint, and the creation the pick's plan owns (one creation
// path). A typed-name or preset-path pick (row nil) is untouched.
func foldRowFacts(t launchwarn.Target, row *launchwarn.Target) launchwarn.Target {
	if row == nil {
		return t
	}
	t.PRState, t.PRNumber = row.PRState, row.PRNumber
	t.UpstreamGone, t.Dirty = row.UpstreamGone, row.Dirty
	return t
}

// gateFor binds this model's launchGate to the launch it is about to make, as
// the per-call value the run commands ask at the commit point. It reads the
// Target at the ask (launchTarget), never earlier, and probes stdin's
// TTY-ness the way cmd/wt-session's confirmLaunch does (its stdinTTY parity): without
// a terminal the warnings print and the launch proceeds, stdin never read.
func (m model) gateFor() func() (bool, error) {
	return func() (bool, error) {
		if m.gateAnswer != nil && m.gateTarget != nil {
			// The popup asked and read the Target: consume it, never re-read.
			return m.launchGate(m.gateTarget, stdinTTY())
		}
		t, readErr := m.launchTarget()
		if readErr != nil {
			fmt.Fprintf(os.Stderr, "wt: note: %v\n", readErr)
		}
		return m.launchGate(&t, stdinTTY())
	}
}

// stdinTTY is the interactive-invocation probe cmd/wt-session's confirmLaunch uses:
// stdin is a terminal. It is called at the ask, so a redirected stdin (a
// script, a test) is honestly no terminal and can never be read. It is a
// variable only so a test can force the popup path.
var stdinTTY = func() bool { return term.IsTerminal(os.Stdin.Fd()) }

// launchGate is the one question before a launch commits, asked at the
// commit point with the terminal the user's again (the run commands call it
// where the root-claim prompt used to be). It mirrors cmd/wt-session's confirmLaunch and
// holdLaunch: the collected warnings — or, with none, the one informational
// line "launching in <dir>" every pick with a directory gets (the creation
// line of a pick that owes a worktree is the one line in its place) — and one
// default-yes question when a warning remains and there is a terminal. With
// no terminal the warnings print and the launch proceeds, stdin never read.
//
// A "no" is a choice, not a failure: ok is false and err is nil, nothing is
// created, claimed, recorded or run, and the run commands end it with
// errLaunchDeclined, exit 3 like every declined prompt (C9). A creation that fails once the person continued is a failure, not a
// choice: err is that error and nothing is printed here, so it travels out as
// the run's error and main prints it once and exits non-zero, exactly as
// cmd/wt-session's -W path does through refuse. Either way the owed worktree is made
// only here, and the run's worktree is claimed for exactly the agent's run;
// every claims failure is one "wt: note:", never a refusal.
//
// A preset path (m.prePath: -W, --cwd, --root through the flag paths) was
// judged and answered in RunE's confirmLaunch already. This is its second
// arrival at the commit point, so the gate speaks and asks nothing there —
// a root launch is asked at most once — and only claims.
func (m model) launchGate(t *launchwarn.Target, isTTY bool) (ok bool, err error) {
	if m.prePath != "" {
		m.claimLaunch(m.claimDir(t))
		return true, nil
	}
	warnings, info := launchwarn.Collect(*t)
	if t.Dir == "" {
		// The zero Target (outside any repository, or a bare one, its
		// linked worktrees included): no informational line, as
		// confirmLaunch decides it.
		info = ""
	}
	if m.gateAnswer == nil {
		if !launchwarn.Check(os.Stdin, os.Stderr, isTTY, warnings, info, t.Creation) {
			return false, nil
		}
	}
	if t.Hint != "" {
		fmt.Fprintf(os.Stderr, "wt: %s\n", t.Hint)
	}
	if m.creation != nil {
		if _, cerr := m.creation.ensure(); cerr != nil {
			return false, cerr
		}
	} else if m.typedPlan != nil {
		// A typed name that announced nothing still runs its plan's Ensure
		// here — cmd/wt-session's -W runs it unconditionally after the question
		// (main.go:551). A reused worktree is Ensure's idempotent no-op and
		// keeps this silent; a path that is only debris (a partial add, a
		// stray file) is git's own error instead of a launch at a directory
		// that is not a worktree, where every git command resolves to the
		// repository root. A registered worktree whose directory is gone
		// never reaches here at all: worktree.Resolve refuses the name (run
		// git worktree prune), so nothing announces or launches at a path
		// that does not exist.
		if _, cerr := m.typedPlan.Ensure(); cerr != nil {
			return false, cerr
		}
	}
	m.claimLaunch(m.claimDir(t))
	return true, nil
}

// claimDir is the directory the gate claims: the Target's, or, when it names
// none, the one the agent will run in (the selected path, which an owed
// creation sets to its own, else the preset path). A linked worktree of a bare
// repository gets the zero Target (no primary checkout to warn about) and can
// still be claimed. "" when the launch names no directory, or one that is not
// there: the Target's read has already printed a note about that one.
// claimLaunch is a silent no-op for a directory outside any worktree.
func (m model) claimDir(t *launchwarn.Target) string {
	if t.Dir != "" {
		return t.Dir
	}
	dir := cmp.Or(m.selectedPath, m.prePath)
	if _, err := os.Stat(dir); err != nil {
		return ""
	}
	return dir
}

// claimLaunch writes this session's claim on the worktree dir sits in — the
// root or a linked one, every launch (Task 405) — and keeps the release for
// releaseRootClaim, so other launches warn about it (held) exactly while the
// agent runs. It is the claim of the run commands that cannot claim for
// themselves (the slot flow's waiter); runRecordAndWaitCmd claims its own run
// the same way — two claims of one process are one claim file, twice-safe.
// Another live holder is not a question here: launchwarn's held warning has
// named them, and the person has answered it. HoldLaunch's others are dropped
// for the same reason: a launch prints exactly one held line. A claim that
// cannot be read or written is one note and never a refusal.
func (m model) claimLaunch(dir string) {
	if dir == "" {
		// Neither the Target nor the model names a directory that exists
		// (claimDir). A failed read of one that does exist returns a partial
		// Target naming it, which is claimed normally.
		// Here filepath.Abs("") is the working directory: claiming its root
		// would give every other session a false held warning for a root
		// this launch never named.
		return
	}
	release, _, err := rootclaim.HoldLaunch(dir, m.agent)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wt: note: %s\n", sessionclaim.CheckFailed(dir, err))
		return
	}
	rootClaimRelease = release
}

// errLaunchDeclined is the run's error after a "no" at the launch gate: exit
// 3, one line, like cmd/wt-session's confirmLaunch (a declined prompt is approval
// missing, C9). Not a GateError: it carries no exec status to misread.
var errLaunchDeclined = exitcode.New(3, errors.New("approval missing: declined; nothing was launched"), false)

// gateEndError is the run's error when the gate returned false: gerr is a
// creation failure (a GateError, plain exit 1) or nil, a "no".
func gateEndError(gerr error) error {
	if gerr != nil {
		return GateError{Err: gerr}
	}
	return errLaunchDeclined
}
