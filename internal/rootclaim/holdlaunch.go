package rootclaim

import (
	"errors"

	"github.com/ohanaverse/wt/internal/sessionclaim"
	"github.com/ohanaverse/wt/internal/worktree"
)

// HoldLaunch claims the worktree dir sits in for this process — what every
// launch calls once the worktree exists. The claim feeds the labels and the
// launch warnings only and never blocks or fails a launch: a directory with
// no worktree to claim (outside any repository, a bare one) is a clean no-op,
// and a genuinely unexpected failure is returned only for the caller to print
// as a note.
//
// The claim is written by sessionclaim.Hold, which prunes the stale claims
// under the lock before its write. release removes exactly the claim Hold
// wrote and is never nil.
func HoldLaunch(dir, agent string) (release func(), err error) {
	release = func() {}
	site, err := LocateSite(dir)
	if err != nil {
		if errors.Is(err, worktree.ErrNotACheckout) {
			return release, nil // no worktree to claim: nothing to hold
		}
		return release, err
	}
	self, err := sessionclaim.Self(site.Path, site.Branch, agent)
	if err != nil {
		return release, err
	}
	return sessionclaim.Hold(site.CommonDir, self)
}
