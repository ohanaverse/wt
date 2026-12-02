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

// TestShrinkGuardKeepTargetsJudgesTheStoredTargets pins the window-only path
// (KeepTargets, `alias set <id> --context-window N`) at package level: the
// guard keeps the targets the document it is given stores and judges the new
// window against them, refusing an unapproved shrink (262144 to 100000 over
// [big]), passing the approved pair, and passing a window that grows.
// Removing an override (--context-window 0) is the case that needs the stored
// targets: the window falls to the one derived over them (500000 to 262144),
// and a guard that skipped the KeepTargets resolve would derive it over an
// empty list and refuse the very pair the person approved.
func TestShrinkGuardKeepTargetsJudgesTheStoredTargets(t *testing.T) {
	scratchRegistry(t, editRegistry+`
[[aliases]]
id = "alias/over"
targets = [{ model = "openrouter/big", order = 1 }]
context_window = 500000
`)
	cfg := loadCfg(t)
	req := AliasRequest{ID: "alias/main", KeepTargets: true, ContextWindow: intp(100000)}
	err := ShrinkGuard(req, false, false, 0, 0)(cfg)
	if err == nil || !strings.Contains(err.Error(), "from 262144 to 100000 tokens (nothing was approved)") {
		t.Fatalf("err = %v, want the re-check refusal naming 262144 to 100000", err)
	}
	if err := ShrinkGuard(req, false, true, 262144, 100000)(cfg); err != nil {
		t.Errorf("the approved pair was refused: %v", err)
	}
	grow := AliasRequest{ID: "alias/main", KeepTargets: true, ContextWindow: intp(500000)}
	if err := ShrinkGuard(grow, false, false, 0, 0)(cfg); err != nil {
		t.Errorf("a growing window was refused: %v", err)
	}
	clear := AliasRequest{ID: "alias/over", KeepTargets: true, ContextWindow: intp(0)}
	if err := ShrinkGuard(clear, false, true, 500000, 262144)(cfg); err != nil {
		t.Errorf("removing the override, approved 500000 to 262144: %v", err)
	}
	if err := ShrinkGuard(clear, false, false, 0, 0)(cfg); err == nil || !strings.Contains(err.Error(), "from 500000 to 262144 tokens") {
		t.Errorf("removing the override, nothing approved: err = %v, want the refusal naming 500000 to 262144", err)
	}
}

// TestShrinkGuardRefusesWhatResolveRequestRefuses pins that the guard refuses,
// in ResolveRequest's own words, a request it cannot resolve over the locked
// document: the alias vanished, it became a redirect (for a window-only and
// an Edit request both), or an Edit's result no longer matches what was
// approved. The guard runs before the write applies the request, so a guard
// that let these through would judge a window over targets that are not the
// alias's.
func TestShrinkGuardRefusesWhatResolveRequestRefuses(t *testing.T) {
	scratchRegistry(t, editRegistry+`
[[aliases]]
id = "alias/old"
redirect_to = "alias/main"
`)
	cfg := loadCfg(t)
	appendSmall := func(_ *config.Config, _ string, cur []config.AliasTarget) ([]config.AliasTarget, error) {
		return append(slices.Clone(cur), config.AliasTarget{Model: "openrouter/small", Order: 2}), nil
	}
	for name, tc := range map[string]struct {
		req  AliasRequest
		want string
	}{
		"vanished, window only": {AliasRequest{ID: "alias/gone", KeepTargets: true, ContextWindow: intp(100000)}, `alias "alias/gone" does not exist`},
		"vanished, edit":        {AliasRequest{ID: "alias/gone", Edit: appendSmall}, `alias "alias/gone" does not exist`},
		"redirect, window only": {AliasRequest{ID: "alias/old", KeepTargets: true, ContextWindow: intp(100000)}, `alias "alias/old" is a redirect to "alias/main"`},
		"redirect, edit":        {AliasRequest{ID: "alias/old", Edit: appendSmall}, `alias "alias/old" is a redirect to "alias/main"`},
		"approved mismatch": {AliasRequest{ID: "alias/main", Edit: appendSmall, Approved: targets("openrouter/big", 1, "openrouter/spare", 2)},
			"alias alias/main changed since the diff was made; nothing was changed"},
	} {
		_, want := ResolveRequest(cfg, tc.req)
		if want == nil || !strings.Contains(want.Error(), tc.want) {
			t.Fatalf("%s: ResolveRequest = %v; the case proves nothing", name, want)
		}
		// approvedShrink with the very pair the request would make: only the
		// resolve can refuse it.
		if err := ShrinkGuard(tc.req, false, true, 262144, 131072)(cfg); err == nil || err.Error() != want.Error() {
			t.Errorf("%s: err = %v, want %v", name, err, want)
		}
	}
}
