package modeladmin

import (
	"errors"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/windows"
)

// modelWindowRegistry is editRegistry plus a redirect to alias/pair, an alias
// over big with its own window override, and a claude-subscription model with
// a window. alias/pair holds big (262144) and small (131072), so it derives
// 131072; alias/main holds big alone (262144).
const modelWindowRegistry = editRegistry + `
[[aliases]]
id = "alias/to-pair"
redirect_to = "alias/pair"

[[aliases]]
id = "alias/fixed"
context_window = 100000
targets = [
    { model = "openrouter/big", order = 1 },
]
`

// shrinkIDs is the ids of shrinks, in order, with each pair as "old>new".
func shrinkIDs(shrinks []AliasShrink) string {
	var parts []string
	for _, s := range shrinks {
		parts = append(parts, s.ID+" "+WindowText(s.Old)+">"+WindowText(s.New))
	}
	return strings.Join(parts, ", ")
}

// TestModelWindowShrinksListsEveryShrinkingAlias pins #808's rule over a
// model's window edit: lowering small to 32768 shrinks alias/pair (derived
// from small) and its redirect alias/to-pair (one hop, as windows.Alias reads
// it), and nothing else; lowering big to 65536 shrinks alias/main, alias/pair
// and its redirect but not alias/fixed, whose own override holds. Without the
// redirect a session on alias/to-pair would get a smaller window unasked.
func TestModelWindowShrinksListsEveryShrinkingAlias(t *testing.T) {
	scratchRegistry(t, modelWindowRegistry)
	cfg := loadCfg(t)
	if got, want := shrinkIDs(ModelWindowShrinks(cfg, "openrouter/small", intp(32768))), "alias/pair 131072>32768, alias/to-pair 131072>32768"; got != want {
		t.Errorf("small to 32768: %s, want %s", got, want)
	}
	if got, want := shrinkIDs(ModelWindowShrinks(cfg, "openrouter/big", intp(65536))), "alias/pair 131072>65536, alias/main 262144>65536, alias/to-pair 131072>65536"; got != want {
		t.Errorf("big to 65536: %s, want %s", got, want)
	}
	s := ModelWindowShrinks(cfg, "openrouter/small", intp(32768))[0]
	if !s.Had || !s.Shrinks || s.OldSource != windows.SourceDerived {
		t.Errorf("shrink = %+v, want Had, Shrinks and a derived old window", s.WindowChange)
	}
}

// TestModelWindowShrinksNoneWhenNothingShrinks pins that an edit with nothing
// to ask about gives no shrink, so the edit behaves as before #808: no window
// given, a window raised or left equal, a model no alias targets, an id that
// is not in the registry, and clearing big's 262144 (it falls to the default,
// which is the same number).
func TestModelWindowShrinksNoneWhenNothingShrinks(t *testing.T) {
	scratchRegistry(t, modelWindowRegistry)
	cfg := loadCfg(t)
	for _, c := range []struct {
		name, id string
		window   *int
	}{
		{"no window", "openrouter/small", nil},
		{"raised", "openrouter/small", intp(200000)},
		{"equal", "openrouter/small", intp(131072)},
		{"in no alias", "openrouter/spare", intp(1000)},
		{"unknown id", "openrouter/nope", intp(1000)},
		{"cleared to the same default", "openrouter/big", intp(0)},
	} {
		if got := ModelWindowShrinks(cfg, c.id, c.window); len(got) != 0 {
			t.Errorf("%s: %s, want no shrink", c.name, shrinkIDs(got))
		}
	}
}

// TestModelWindowShrinksClearingCanShrink pins that clearing a window counts:
// a model stated at 1M that is cleared rests on the 262144 default, so an
// alias over it alone shrinks from 1M to the default. An emptied Context
// field sends exactly this 0.
func TestModelWindowShrinksClearingCanShrink(t *testing.T) {
	scratchRegistry(t, strings.Replace(modelWindowRegistry, "context_window = 262144", "context_window = 1048576", 1))
	got := ModelWindowShrinks(loadCfg(t), "openrouter/big", intp(0))
	if s := shrinkIDs(got); s != "alias/main 1048576>262144" {
		t.Fatalf("clear big: %s, want alias/main 1048576>262144", s)
	}
	if got[0].NewSource != windows.SourceDefault {
		t.Errorf("new source = %q, want default", got[0].NewSource)
	}
}

// TestModelWindowShrinksSkipsNativeAndJudgesSubscription pins that a native
// model is never judged (no alias can target one, and it has no window an
// alias reads), while a claude-subscription model is: the Claude slot aliases
// target it, so lowering its window below the other targets shrinks the alias.
// Clearing a subscription window asks nothing (the write refuses it).
func TestModelWindowShrinksSkipsNativeAndJudgesSubscription(t *testing.T) {
	scratchRegistry(t, modelWindowRegistry)
	cfg := loadCfg(t)
	cfg.Models = append(cfg.Models,
		config.Model{ID: "claude/native", ProviderID: "claude", Native: true},
		config.Model{ID: "claude-subscription/opus", ProviderID: config.SubscriptionProvider, ContextWindow: 200000})
	cfg.Aliases = append(cfg.Aliases,
		config.Alias{ID: "alias/odd", Targets: targets("claude/native", 1)},
		config.Alias{ID: "alias/claude", Targets: targets("claude-subscription/opus", 1, "openrouter/big", 2)})
	if got := ModelWindowShrinks(cfg, "claude/native", intp(1000)); len(got) != 0 {
		t.Errorf("native: %s, want no shrink", shrinkIDs(got))
	}
	if got, want := shrinkIDs(ModelWindowShrinks(cfg, "claude-subscription/opus", intp(100000))), "alias/claude 200000>100000"; got != want {
		t.Errorf("subscription lowered: %s, want %s", got, want)
	}
	if got := ModelWindowShrinks(cfg, "claude-subscription/opus", intp(0)); len(got) != 0 {
		t.Errorf("subscription cleared: %s, want none (the write refuses it)", shrinkIDs(got))
	}
}

// TestModelShrinkGuard pins the in-lock re-check of a model edit (#808): with
// acceptSmaller it passes; with the exact shrinks approved it passes; a shrink
// that was not approved, or approved at another pair, is refused with the
// "changed since the check, rerun" wording (wrapping ErrWindowChanged, which
// the Models tab reads the registry again on) and nothing is written. Without it
// a registry change between the question and the write could shrink an alias
// the person was never asked about.
func TestModelShrinkGuard(t *testing.T) {
	scratchRegistry(t, modelWindowRegistry)
	cfg := loadCfg(t)
	approved := ModelWindowShrinks(cfg, "openrouter/small", intp(32768))
	if err := ModelShrinkGuard("openrouter/small", intp(32768), false, approved)(cfg); err != nil {
		t.Errorf("the approved shrinks were refused: %v", err)
	}
	if err := ModelShrinkGuard("openrouter/small", intp(32768), true, nil)(cfg); err != nil {
		t.Errorf("acceptSmaller was refused: %v", err)
	}
	if err := ModelShrinkGuard("openrouter/small", intp(200000), false, nil)(cfg); err != nil {
		t.Errorf("a raise was refused: %v", err)
	}
	err := ModelShrinkGuard("openrouter/small", intp(32768), false, nil)(cfg)
	if err == nil || !strings.Contains(err.Error(), "alias/pair's context window would now go from 131072 to 32768 tokens (nothing was approved)") ||
		!strings.Contains(err.Error(), "changed since the check; nothing was changed, rerun") || !errors.Is(err, ErrWindowChanged) {
		t.Errorf("unapproved: err = %v, want the re-check refusal wrapping ErrWindowChanged", err)
	}
	// Approved over a registry where pair derived 262144: the pair moved.
	stale := []AliasShrink{{ID: "alias/pair", WindowChange: WindowChange{Old: 262144, New: 32768, Had: true, Shrinks: true}}, approved[1]}
	err = ModelShrinkGuard("openrouter/small", intp(32768), false, stale)(cfg)
	if err == nil || !strings.Contains(err.Error(), "you approved 262144 to 32768") {
		t.Errorf("stale approval: err = %v, want a refusal naming the approved pair", err)
	}
}

// TestEditGuardedRunsTheGuardInTheLock pins that EditGuarded hands its guard
// the registry as it stands under the lock and writes nothing when the guard
// refuses, and that a nil guard is a plain Edit.
func TestEditGuardedRunsTheGuardInTheLock(t *testing.T) {
	path := scratchRegistry(t, modelWindowRegistry)
	before := read(t, path)
	guard := ModelShrinkGuard("openrouter/small", intp(32768), false, nil)
	if _, err := EditGuarded("openrouter/small", Fields{ContextWindow: intp(32768)}, guard); err == nil || !strings.Contains(err.Error(), "rerun") {
		t.Fatalf("err = %v, want the guard's refusal", err)
	}
	if read(t, path) != before {
		t.Fatal("a refused guard changed the registry")
	}
	approved := ModelWindowShrinks(loadCfg(t), "openrouter/small", intp(32768))
	if changed, err := EditGuarded("openrouter/small", Fields{ContextWindow: intp(32768)}, ModelShrinkGuard("openrouter/small", intp(32768), false, approved)); err != nil || !changed {
		t.Fatalf("approved edit = %v, %v", changed, err)
	}
	if changed, err := EditGuarded("openrouter/small", Fields{ContextWindow: intp(65536)}, nil); err != nil || !changed {
		t.Fatalf("nil guard = %v, %v", changed, err)
	}
}

// TestModelShrinkSentences pins the sentences a model edit's question shows:
// one per shrinking alias in the alias commands' own words, with the alias's
// client session count when the sessions were read (nil map: unknown, so
// no count).
func TestModelShrinkSentences(t *testing.T) {
	scratchRegistry(t, modelWindowRegistry)
	shrinks := ModelWindowShrinks(loadCfg(t), "openrouter/small", intp(32768))
	got := ModelShrinkSentences(shrinks, map[string]int{"alias/pair": 2}, func(s string) string { return s })
	if len(got) != 2 || got[0] != shrinks[0].ShrinkSentence("alias/pair", 2) || got[1] != shrinks[1].ShrinkSentence("alias/to-pair", 0) {
		t.Errorf("sentences = %q", got)
	}
	if got := ModelShrinkSentences(shrinks, nil, func(s string) string { return s }); strings.Contains(got[0], "client session") {
		t.Errorf("no sessions read: %q, want no count", got[0])
	}
}
