package modeladmin

import (
	"slices"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
)

// shrinkReq sets alias/main (stored on openrouter/big, 262144) to
// openrouter/small (131072): a shrink of 262144 to 131072.
func shrinkReq() AliasRequest {
	return AliasRequest{ID: "alias/main", Targets: targets("openrouter/small", 1)}
}

// TestShrinkGuardRefusesAnUnapprovedShrink pins the in-lock re-check: a
// request that shrinks the alias's window while nothing was approved is
// refused with the "changed since the check" wording, so a registry change
// between the check and the write cannot slip a shrink past the person.
func TestShrinkGuardRefusesAnUnapprovedShrink(t *testing.T) {
	scratchRegistry(t, editRegistry)
	err := ShrinkGuard(shrinkReq(), false, false, 0, 0)(loadCfg(t))
	if err == nil || !strings.Contains(err.Error(), "the window changed since the check") {
		t.Fatalf("err = %v, want the re-check refusal", err)
	}
	if !strings.Contains(err.Error(), "from 262144 to 131072 tokens (nothing was approved)") {
		t.Errorf("err = %v, want the old and new windows and that nothing was approved", err)
	}
}

// TestShrinkGuardAllowsTheApprovedPair pins that a shrink passes only when it
// is exactly the (old, new) pair the person approved, and a different pair is
// refused naming what was approved.
func TestShrinkGuardAllowsTheApprovedPair(t *testing.T) {
	scratchRegistry(t, editRegistry)
	cfg := loadCfg(t)
	if err := ShrinkGuard(shrinkReq(), false, true, 262144, 131072)(cfg); err != nil {
		t.Errorf("the approved pair was refused: %v", err)
	}
	err := ShrinkGuard(shrinkReq(), false, true, 262144, 100000)(cfg)
	if err == nil || !strings.Contains(err.Error(), "you approved 262144 to 100000") {
		t.Errorf("err = %v, want a refusal naming the approved pair", err)
	}
}

// TestShrinkGuardAcceptSmallerAlwaysPasses pins --accept-smaller-window: the
// guard checks nothing, whatever the request does to the window.
func TestShrinkGuardAcceptSmallerAlwaysPasses(t *testing.T) {
	scratchRegistry(t, editRegistry)
	if err := ShrinkGuard(shrinkReq(), true, false, 0, 0)(loadCfg(t)); err != nil {
		t.Errorf("err = %v, want nil with acceptSmaller", err)
	}
}

// TestShrinkGuardJudgesAnEditOnTheLockedTargets pins that an Edit request is
// judged on the targets the edit makes over the document the guard is given,
// not on a list cached when the request was built. The edit appends small to
// alias/main: over [big] that shrinks 262144 to 131072 and is refused; over a
// document where alias/main already holds small too the window does not move
// and the same guard passes.
func TestShrinkGuardJudgesAnEditOnTheLockedTargets(t *testing.T) {
	scratchRegistry(t, editRegistry)
	req := AliasRequest{ID: "alias/main", Edit: func(_ *config.Config, _ string, cur []config.AliasTarget) ([]config.AliasTarget, error) {
		return append(slices.Clone(cur), config.AliasTarget{Model: "openrouter/small", Order: len(cur) + 1}), nil
	}}
	guard := ShrinkGuard(req, false, false, 0, 0)
	cfg := loadCfg(t)
	if err := guard(cfg); err == nil || !strings.Contains(err.Error(), "the window changed since the check") {
		t.Fatalf("over [big]: err = %v, want the re-check refusal", err)
	}
	for i := range cfg.Aliases {
		if cfg.Aliases[i].ID == "alias/main" {
			cfg.Aliases[i].Targets = append(cfg.Aliases[i].Targets, config.AliasTarget{Model: "openrouter/small", Order: 2})
		}
	}
	if err := guard(cfg); err != nil {
		t.Errorf("over [big, small]: err = %v, want nil (the window does not move)", err)
	}
}
