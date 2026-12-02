package modeladmin

import (
	"fmt"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
)

// ShrinkGuard is the shrink check run again inside the registry write
// (#689): the window decision above read the registry before the lock, so a
// concurrent `model edit --context-window` could turn an approved (or
// harmless) set into an unapproved shrink. Under the lock it recomputes the
// windows over the document and refuses a shrink unless it is exactly the
// (old, new) pair that was approved, or acceptSmaller was given (the CLI's
// --accept-smaller-window). Refusing, not re-asking, keeps a prompt out of
// the lock. It is pure (the apply may run up to three times).
//
// The request is resolved over the document the guard is given
// (ResolveRequest): a window-only request keeps the stored targets and an Edit
// request applies its edit to them, both read again under the lock, so the
// guard judges the targets the write will use, not the copy the caller read
// before.
func ShrinkGuard(req AliasRequest, acceptSmaller, approvedShrink bool, approvedOld, approvedNew int) func(*config.Config) error {
	return func(c *config.Config) error {
		if acceptSmaller {
			return nil
		}
		r, err := ResolveRequest(c, req)
		if err != nil {
			return err
		}
		wc := AliasWindowChange(c, r)
		if !wc.Shrinks || approvedShrink && wc.Old == approvedOld && wc.New == approvedNew {
			return nil
		}
		approved := "nothing was approved"
		if approvedShrink {
			approved = fmt.Sprintf("you approved %s to %s", WindowText(approvedOld), WindowText(approvedNew))
		}
		return fmt.Errorf("%s's context window would now go from %s to %s tokens (%s); the window changed since the check; nothing was changed, rerun",
			req.ID, WindowText(wc.Old), WindowText(wc.New), approved)
	}
}
