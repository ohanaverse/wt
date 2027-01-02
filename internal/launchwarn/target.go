package launchwarn

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ohanaverse/wt/internal/rootclaim"
	"github.com/ohanaverse/wt/internal/sessionclaim"
	"github.com/ohanaverse/wt/internal/worktree"
)

// ForDir reads the Target for a launch that starts in dir, from live git and
// the session claims. A directory outside a repository, or a bare repository's
// own directory, yields the zero Target and a nil error: no launch warns
// there. A linked worktree of a bare repository is read like any other
// directory, except that there is no root checkout: IsRoot, RootChosen,
// Default, RootBranch, RootDrift and Hint stay empty. It is read-only (it
// prunes no claim). Only the PR facts stay zero now, for a caller that has a
// cleanup row to set them: the upstream fact is read here from git
// (upstreamGone), as ForNew reads it.
func ForDir(dir string) (Target, error) {
	return forDir(dir, nil)
}

// ForDirKnownDirt is ForDir with the dirt already known: dirty is the
// caller's gathered answer (a unified-list row's raw losses), so the
// full-tree `git status --porcelain` probe is skipped entirely and a
// resolved Target carries the value as Target.Dirty. (The zero-Target
// paths — outside a repository or in a bare one's own directory — carry no
// dirt either way.)
// Everything else is read live as ForDir reads it. A caller with no
// gathered answer uses ForDir and gets a probed answer.
func ForDirKnownDirt(dir string, dirty bool) (Target, error) {
	return forDir(dir, &dirty)
}

// forDir is the body ForDir and ForDirKnownDirt share; knownDirt, non-nil, is
// the caller's gathered dirt answer in place of the probe.
func forDir(dir string, knownDirt *bool) (Target, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Target{}, err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return Target{}, err
	}
	// A real read failure is surfaced, not swallowed as "not a repository":
	// the partial Target carries what was read (the directory) and the callers
	// print one "wt: note:" and proceed.
	var t Target
	primary, err := worktree.PrimaryOf(resolved)
	switch {
	case err == nil:
		t = rootTarget(primary)
		t.IsRoot = worktree.SameCheckout(resolved, primary)
	case !errors.Is(err, worktree.ErrNotACheckout):
		return Target{Dir: resolved}, err
	default:
		// No primary checkout: a bare repository's linked worktree still has
		// a worktree to read, with no root facts.
		if _, serr := rootclaim.LocateSite(resolved); serr != nil {
			if errors.Is(serr, worktree.ErrNotACheckout) {
				return Target{}, nil // not a repository, or a bare one's own directory
			}
			return Target{Dir: resolved}, serr
		}
	}
	t.Dir = resolved
	branch := worktree.CurrentBranchAt(resolved)
	t.Branch = sentinelBranch(branch)
	// The probe takes the raw current branch, never sentinelBranch's "(detached)"
	// display sentinel: git accepts a branch literally named (detached), and
	// its upstream state must not reach a detached launch's warnings.
	t.UpstreamGone = upstreamGone(resolved, branch)
	if knownDirt != nil {
		t.Dirty = *knownDirt
	} else {
		t.Dirty = dirty(resolved)
	}

	commonDir, err := worktree.CommonDirAt(resolved)
	if err != nil {
		return t, err
	}
	claimPath := resolved
	if top, err := worktree.RepoRootAt(resolved); err == nil {
		if r, err := filepath.EvalSymlinks(top); err == nil {
			claimPath = r
		}
	}
	me := sessionclaim.Claim{PID: os.Getpid(), Path: claimPath}
	held, err := sessionclaim.AncestorHolds(commonDir, me)
	if err != nil {
		return t, err
	}
	if held {
		// A nested launch under an ancestor that holds this root carries
		// that consent at the root (RootChosen) and never warns about the
		// ancestor — Others skips this session's ancestor pids, which is why
		// filling Holders below cannot bring the ancestor back. But the
		// root's other live sessions are strangers still: dropping them here
		// meant two agents at one root never warned about each other.
		t.RootChosen = t.IsRoot
	}
	t.Holders, err = sessionclaim.Others(commonDir, me)
	return t, err
}

// ForNew reads the Target for a launch that will create the worktree plan
// describes in the repository at repoRoot. Nothing is created. With no primary
// checkout (a bare repository) the Target carries the plan's facts and no root
// facts, with a nil error; a real read failure returns that partial Target plus
// the error. Either partial keeps the plan's Creation — its facts do not
// depend on PrimaryOf, so the frozen creation line still announces exactly
// what the commit point creates.
func ForNew(repoRoot string, plan *worktree.Plan) (Target, error) {
	t := Target{Dir: plan.Path(), Branch: plan.Branch()}
	t.UpstreamGone = upstreamGone(repoRoot, t.Branch)
	t.Creation = &Creation{Branch: t.Branch, Tracks: plan.Tracks(), NewBranch: plan.Creates(), Path: plan.Path()}
	primary, err := worktree.PrimaryOf(repoRoot)
	if err != nil {
		if errors.Is(err, worktree.ErrNotACheckout) {
			return t, nil // a bare repository: no root to read
		}
		return t, err
	}
	root := rootTarget(primary)
	t.Default, t.RootBranch, t.RootDrift, t.Hint = root.Default, root.RootBranch, root.RootDrift, root.Hint
	return t, nil
}

// rootTarget fills what comes from the repository's root checkout, read live:
// its current branch (never cached), the default, rootclaim.Drift's line for
// the pair, and the drift hint. raw is the branch with no display sentinel —
// Drift reads "" as detached, and a branch literally named "(detached)" must
// not drift as if its HEAD were.
func rootTarget(primary string) Target {
	raw := worktree.CurrentBranchAt(primary)
	def := worktree.DefaultBranch(primary)
	branch := sentinelBranch(raw)
	return Target{Default: def, RootBranch: branch,
		RootDrift: rootclaim.Drift(rootclaim.Site{Path: primary, Branch: raw}, def),
		Hint:      rootclaim.Hint(branch, def)}
}

// sentinelBranch is b as display text: "(detached)" when there is none. For
// display and claim keys only, never Drift's input: git accepts a branch
// literally named (detached), and Drift reads "" as detached.
func sentinelBranch(b string) string {
	if b == "" {
		return "(detached)"
	}
	return b
}

// dirty reports uncommitted, non-ignored changes at dir; a git failure is not
// dirty (this is a warning's input, not a gate).
func dirty(dir string) bool {
	cmd := exec.Command("git", "status", "--porcelain")
	cmd.Dir = dir
	out, err := cmd.Output()
	return err == nil && strings.TrimSpace(string(out)) != ""
}

// upstreamGone reports whether branch's configured upstream's remote-tracking
// ref no longer exists — the fact a cleanup row carries, read here from pure
// git for the flag and typed launch paths (no network, no gh). Git records the
// upstream on the branch itself (branch.<n>.remote/.merge, which
// `for-each-ref %(upstream)` prints whether or not the ref is still there —
// `@{upstream}` by contrast fails once the ref is gone), and show-ref says
// whether that ref exists. A branch with no configured upstream, or one git
// cannot answer for, is not gone: this is a warning's input, not a gate.
func upstreamGone(dir, branch string) bool {
	if branch == "" {
		// Detached HEAD: there is no branch to probe, and the pattern
		// refs/heads/ would match every branch and lend the first one's
		// upstream to a target that has none.
		return false
	}
	cmd := exec.Command("git", "for-each-ref", "--format=%(upstream)", "refs/heads/"+branch)
	cmd.Dir = dir
	out, err := cmd.Output()
	upstream := strings.TrimSpace(string(out))
	if err != nil || upstream == "" {
		return false
	}
	ref := exec.Command("git", "show-ref", "--verify", "--quiet", upstream)
	ref.Dir = dir
	return ref.Run() != nil
}
