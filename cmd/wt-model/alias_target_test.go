package main

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
)

// aliasEditRegistry is aliasRegistry plus a Claude subscription model, two
// more OpenRouter models and three aliases: alias/claude-x (the subscription
// model first, then openrouter/x), alias/open-pro (a group of two, then
// openrouter/y) and alias/old, a redirect to alias/open-pro.
const aliasEditRegistry = aliasRegistry + `
[[providers]]
id = "claude-subscription"
name = "Claude subscription"
location = "cloud"
protocols = ["anthropic"]

[providers.auth]
type = "client-login"

[[models]]
id = "claude-sub"
family = "claude"
provider_id = "claude-subscription"
model_name = "claude-sub"
tags = []
context_window = 1000000

[[models]]
id = "openrouter/x"
family = "f"
provider_id = "openrouter"
model_name = "org/x"
tags = []
context_window = 262144

[[models]]
id = "openrouter/y"
family = "f"
provider_id = "openrouter"
model_name = "org/y"
tags = []
context_window = 262144

[[aliases]]
id = "alias/claude-x"
targets = [{ model = "claude-sub", order = 1 }, { model = "openrouter/x", order = 2 }]

[[aliases]]
id = "alias/open-pro"
targets = [{ model = "openrouter/big", order = 1 }, { model = "openrouter/x", order = 1 }, { model = "openrouter/y", order = 2 }]

[[aliases]]
id = "alias/old"
redirect_to = "alias/open-pro"
`

// storedTargets is alias id's targets as the registry now reads them, each
// "model:order" with an omitted order filled by its position.
func storedTargets(t *testing.T, id string) []string {
	t.Helper()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	a, ok := cfg.AliasByID(id)
	if !ok {
		t.Fatalf("no alias %s", id)
	}
	var out []string
	for i, tg := range cfg.AliasTargets(a) {
		o := tg.Order
		if o < 1 {
			o = i + 1
		}
		out = append(out, tg.Model+":"+strconv.Itoa(o))
	}
	return out
}

// TestAliasTargetVerbsEditOneTarget pins the per-target verbs (#806): add
// (with an order, and without one: the highest order the alias holds), rm of
// several ids in one write, and mv to another group each change only what
// they name, print `set alias: <id>`, and run the one route sync, which
// leaves one database row per target. Restating the whole list by hand is
// what the verbs replace: one typo there re-points routing.
func TestAliasTargetVerbsEditOneTarget(t *testing.T) {
	h, fake, _ := aliasEnv(t, aliasEditRegistry)
	steps := []struct {
		args []string
		want []string
	}{
		{[]string{"add", "alias/claude-x", "openrouter/y:3"}, []string{"claude-sub:1", "openrouter/x:2", "openrouter/y:3"}},
		{[]string{"add", "alias/claude-x", "openrouter/big"}, []string{"claude-sub:1", "openrouter/x:2", "openrouter/y:3", "openrouter/big:3"}},
		{[]string{"mv", "alias/claude-x", "openrouter/big", "2"}, []string{"claude-sub:1", "openrouter/x:2", "openrouter/big:2", "openrouter/y:3"}},
		{[]string{"rm", "alias/claude-x", "openrouter/x", "openrouter/y"}, []string{"claude-sub:1", "openrouter/big:2"}},
	}
	for _, s := range steps {
		args := append([]string{"alias", "target"}, s.args...)
		out, errOut, err := execAlias(t, h, append(args, "--accept-smaller-window")...)
		if err != nil || !strings.HasPrefix(out, "set alias: alias/claude-x\n") {
			t.Fatalf("%v: err %v stdout %q stderr %q", s.args, err, out, errOut)
		}
		if got := storedTargets(t, "alias/claude-x"); !slices.Equal(got, s.want) {
			t.Fatalf("%v: targets %v, want %v", s.args, got, s.want)
		}
	}
	// The subscription target has no row without a clean subscription check;
	// openrouter/big's row is there.
	rows := aliasRows(fake, "alias/claude-x")
	if !slices.ContainsFunc(rows, func(r string) bool { return strings.HasSuffix(r, "/openrouter/big") }) {
		t.Fatalf("alias rows %v, want openrouter/big's", rows)
	}
	if slices.ContainsFunc(rows, func(r string) bool { return strings.HasSuffix(r, "/openrouter/x") }) {
		t.Fatalf("alias rows %v still hold the removed openrouter/x", rows)
	}
}

// TestAliasTargetNoChangeWritesNothing pins that an edit the alias already
// holds (a move to the order a target has) says `no change: <id>`, leaves
// the file byte for byte and runs no route sync, as `alias set` does.
func TestAliasTargetNoChangeWritesNothing(t *testing.T) {
	h, _, path := aliasEnv(t, aliasEditRegistry)
	before := mustRead(t, path)
	syncs := stubRouteSync(h, "")
	out, _, err := execAlias(t, h, "alias", "target", "mv", "alias/claude-x", "openrouter/x", "2")
	if err != nil || out != "no change: alias/claude-x\n" || *syncs != 0 || mustRead(t, path) != before {
		t.Fatalf("err %v stdout %q syncs %d changed %v", err, out, *syncs, mustRead(t, path) != before)
	}
	out, _, err = execAlias(t, h, "alias", "target", "mv", "alias/claude-x", "openrouter/x", "2", "--dry-run")
	if err != nil || out != "no change: alias/claude-x\ndry run: nothing was changed\n" {
		t.Fatalf("dry run: err %v stdout %q", err, out)
	}
}

// TestAliasTargetDryRunPrintsTheDeltaAndRows pins the dry run's contract,
// the one `alias set --dry-run` keeps: the resulting targets, the window
// change, each planned database row (id, target, order, h8; never its
// params: the OpenRouter key must not print), then the delta against the
// live list, and nothing written.
func TestAliasTargetDryRunPrintsTheDeltaAndRows(t *testing.T) {
	h, _, path := aliasEnv(t, aliasEditRegistry)
	before := mustRead(t, path)
	out, errOut, err := execAlias(t, h, "alias", "target", "add", "alias/open-pro", "openrouter/small:3", "--dry-run")
	if err != nil {
		t.Fatalf("err %v stderr %q", err, errOut)
	}
	for _, want := range []string{
		"would set alias: alias/open-pro\n",
		"  target openrouter/small order 3\n",
		"context: 262144 -> 131072 (smaller: the real run asks, or needs --accept-smaller-window)\n",
		"  row wta:alias/open-pro/",
		"changes:\n  + openrouter/small order 3\n",
		"dry run: nothing was changed\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out+errOut, aliasKeySentinel) || mustRead(t, path) != before {
		t.Fatalf("dry run printed the key or wrote the registry:\n%s", out)
	}
	out, _, err = execAlias(t, h, "alias", "target", "rm", "alias/open-pro", "openrouter/x", "--dry-run")
	if err != nil || !strings.Contains(out, "changes:\n  - openrouter/x order 1\n") {
		t.Fatalf("rm dry run: err %v\n%s", err, out)
	}
	out, _, err = execAlias(t, h, "alias", "target", "mv", "alias/open-pro", "openrouter/y", "1", "--dry-run")
	if err != nil || !strings.Contains(out, "changes:\n  ~ openrouter/y order 1 (was 2)\n") {
		t.Fatalf("mv dry run: err %v\n%s", err, out)
	}
}

// TestAliasTargetShrinkAsksAsSetDoes pins the window approval the verbs
// share with `alias set` (decision 7, #689): an add that makes the window
// smaller is refused with no terminal (exit 3, the registry unchanged, the
// remedy --accept-smaller-window), and goes through with the flag.
func TestAliasTargetShrinkAsksAsSetDoes(t *testing.T) {
	h, _, path := aliasEnv(t, aliasEditRegistry)
	h.confirmRemove = h.realConfirmRemove // testHost's openTTY fails: no terminal
	stubSessions(h, map[string]int{"alias/open-pro": 1})
	before := mustRead(t, path)
	_, errOut, err := execAlias(t, h, "alias", "target", "add", "alias/open-pro", "openrouter/small")
	want := "approval missing: pass --accept-smaller-window (there is no terminal to ask); nothing was changed"
	if err == nil || err.Error() != want || exitcode.Of(err) != 3 || mustRead(t, path) != before {
		t.Fatalf("err %v (exit %d), want %q; registry changed %v", err, exitcode.Of(err), want, mustRead(t, path) != before)
	}
	if !strings.Contains(errOut, "1 client session(s)") {
		t.Errorf("stderr %q does not name the sessions", errOut)
	}
	if out, _, err := execAlias(t, h, "alias", "target", "add", "alias/open-pro", "openrouter/small", "--accept-smaller-window"); err != nil || !strings.HasPrefix(out, "set alias: alias/open-pro\n") {
		t.Fatalf("with the flag: err %v stdout %q", err, out)
	}
}

// TestAliasTargetRefusals pins exit 1 with nothing written for what the
// verbs cannot do: a target the alias does not hold, a target it already
// holds, an order that is not a whole number from 1, an alias that does not
// exist, a redirect (its targets are another alias's), and removing the last
// target (an alias needs one: `alias rm` removes it).
func TestAliasTargetRefusals(t *testing.T) {
	h, _, path := aliasEnv(t, aliasEditRegistry)
	before := mustRead(t, path)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"rm", "alias/claude-x", "openrouter/y"}, "target openrouter/y is not in alias/claude-x"},
		{[]string{"add", "alias/claude-x", "openrouter/x"}, "target openrouter/x is already in alias/claude-x"},
		{[]string{"mv", "alias/claude-x", "openrouter/x", "two"}, "ORDER two: an order must be a whole number from 1"},
		{[]string{"mv", "alias/claude-x", "openrouter/x", "0"}, "an order must be a whole number from 1"},
		{[]string{"add", "alias/none", "openrouter/x"}, `alias not found: "alias/none"`},
		{[]string{"add", "alias/old", "openrouter/small"}, `alias "alias/old" is a redirect to "alias/open-pro"`},
		{[]string{"rm", "alias/claude-x", "claude-sub", "openrouter/x"}, "at least one target"},
	} {
		_, _, err := execAlias(t, h, append([]string{"alias", "target"}, tc.args...)...)
		if err == nil || !strings.Contains(err.Error(), tc.want) || exitcode.Of(err) != 1 {
			t.Errorf("%v: err %v (exit %d), want one containing %q", tc.args, err, exitcode.Of(err), tc.want)
		}
	}
	if mustRead(t, path) != before {
		t.Fatal("a refused edit wrote the registry")
	}
}

// TestAliasTargetRmTrimsBeforeDeduplicating pins that `target rm` trims each
// id before it drops repeats: naming one model twice, once with stray
// whitespace (a quoted or pasted argument), is one removal, not a second
// RemoveTarget that fails with "not in alias" and refuses the whole command.
func TestAliasTargetRmTrimsBeforeDeduplicating(t *testing.T) {
	h, _, _ := aliasEnv(t, aliasEditRegistry)
	out, errOut, err := execAlias(t, h, "alias", "target", "rm", "alias/open-pro", "openrouter/x", " openrouter/x ", "--accept-smaller-window")
	if err != nil || !strings.HasPrefix(out, "set alias: alias/open-pro\n") {
		t.Fatalf("err %v stdout %q stderr %q", err, out, errOut)
	}
	if got, want := storedTargets(t, "alias/open-pro"), []string{"openrouter/big:1", "openrouter/y:2"}; !slices.Equal(got, want) {
		t.Fatalf("targets %v, want %v", got, want)
	}
}

// TestAliasSetFromClonesAnotherAlias pins `alias set --from` (#806): the
// alias takes the source's list with every group shifted by --order-offset
// (source groups compressed as the tab's sync compresses them), after the
// --keep-first targets; with --keep-first and no --order-offset the source
// starts after the kept order. The destination keeps its own context_window
// (the source's is never copied), a redirect source clones the alias it
// redirects to, and the write is one registry write plus one route sync.
func TestAliasSetFromClonesAnotherAlias(t *testing.T) {
	h, _, _ := aliasEnv(t, aliasEditRegistry+`
[[aliases]]
id = "alias/wide"
targets = [{ model = "openrouter/big" }]
context_window = 500000
`)
	syncs := stubRouteSync(h, "")
	out, errOut, err := execAlias(t, h, "alias", "set", "alias/claude-x", "--from", "alias/open-pro", "--keep-first", "claude-sub", "--accept-smaller-window")
	if err != nil || out != "set alias: alias/claude-x\n" || *syncs != 1 {
		t.Fatalf("err %v stdout %q stderr %q syncs %d", err, out, errOut, *syncs)
	}
	if got, want := storedTargets(t, "alias/claude-x"), []string{"claude-sub:1", "openrouter/big:2", "openrouter/x:2", "openrouter/y:3"}; !slices.Equal(got, want) {
		t.Fatalf("targets %v, want %v", got, want)
	}
	if _, _, err := execAlias(t, h, "alias", "set", "alias/wide", "--from", "alias/old", "--order-offset", "2"); err != nil {
		t.Fatal(err)
	}
	if got, want := storedTargets(t, "alias/wide"), []string{"openrouter/big:3", "openrouter/x:3", "openrouter/y:4"}; !slices.Equal(got, want) {
		t.Fatalf("wide targets %v, want %v", got, want)
	}
	cfg, _ := config.Load()
	if a, _ := cfg.AliasByID("alias/wide"); a.ContextWindow != 500000 {
		t.Errorf("alias/wide's window %d, want its own 500000", a.ContextWindow)
	}
	out, _, err = execAlias(t, h, "alias", "set", "alias/wide", "--from", "alias/old", "--order-offset", "2")
	if err != nil || out != "no change: alias/wide\n" || *syncs != 2 {
		t.Fatalf("again: err %v stdout %q syncs %d", err, out, *syncs)
	}
}

// TestAliasSetFromCreatesAnAlias pins that --from, like --target, creates an
// alias that does not exist yet, with the source's list.
func TestAliasSetFromCreatesAnAlias(t *testing.T) {
	h, _, _ := aliasEnv(t, aliasEditRegistry)
	stubRouteSync(h, "")
	if out, _, err := execAlias(t, h, "alias", "set", "alias/copy", "--from", "alias/open-pro"); err != nil || out != "set alias: alias/copy\n" {
		t.Fatalf("err %v stdout %q", err, out)
	}
	if got, want := storedTargets(t, "alias/copy"), []string{"openrouter/big:1", "openrouter/x:1", "openrouter/y:2"}; !slices.Equal(got, want) {
		t.Fatalf("targets %v, want %v", got, want)
	}
}

// TestAliasSetFromDryRun pins the --from dry run: the resolved list, the
// rows, the delta against the live list, and one stderr note when the clone
// drops a Claude subscription model the alias held (with the flag that keeps
// it), and nothing written.
func TestAliasSetFromDryRun(t *testing.T) {
	h, _, path := aliasEnv(t, aliasEditRegistry)
	before := mustRead(t, path)
	out, errOut, err := execAlias(t, h, "alias", "set", "alias/claude-x", "--from", "alias/open-pro", "--order-offset", "1", "--dry-run")
	if err != nil {
		t.Fatalf("err %v stderr %q", err, errOut)
	}
	for _, want := range []string{
		"would set alias: alias/claude-x\n",
		"  target openrouter/big order 2\n",
		"changes:\n  + openrouter/big order 2\n  + openrouter/y order 3\n  - claude-sub order 1\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(errOut, "wt-model: note: alias/claude-x drops Claude subscription model claude-sub (--keep-first claude-sub:1 keeps it)\n") {
		t.Errorf("stderr %q lacks the subscription note", errOut)
	}
	if mustRead(t, path) != before {
		t.Fatal("dry run wrote the registry")
	}
}

// TestAliasSetFromFlagRules pins the usage errors (exit 1, nothing read or
// written): --from with --target, --order-offset or --keep-first without
// --from, a negative offset, an alias set from itself (also through a
// redirect to it) and a source that is not an alias.
func TestAliasSetFromFlagRules(t *testing.T) {
	h, _, path := aliasEnv(t, aliasEditRegistry)
	before := mustRead(t, path)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"alias/claude-x", "--from", "alias/open-pro", "--target", "openrouter/x"}, "--from and --target cannot be used together"},
		{[]string{"alias/claude-x", "--target", "openrouter/x", "--order-offset", "1"}, "--order-offset and --keep-first need --from"},
		{[]string{"alias/claude-x", "--target", "openrouter/x", "--keep-first", "claude-sub"}, "--order-offset and --keep-first need --from"},
		{[]string{"alias/claude-x", "--from", "alias/open-pro", "--order-offset", "-1"}, "an order offset must be a whole number from 0"},
		{[]string{"alias/open-pro", "--from", "alias/open-pro"}, "alias alias/open-pro cannot be set from itself"},
		{[]string{"alias/open-pro", "--from", "alias/old"}, "alias alias/open-pro cannot be set from itself (alias/old redirects to it)"},
		{[]string{"alias/claude-x", "--from", "alias/none"}, "alias alias/none cannot be a sync source: it does not exist"},
		{[]string{"alias/claude-x", "--from", "alias/open-pro", "--keep-first", "claude-sub:0"}, "--keep-first claude-sub:0: the order must be a whole number from 1"},
	} {
		_, _, err := execAlias(t, h, append([]string{"alias", "set"}, tc.args...)...)
		if err == nil || !strings.Contains(err.Error(), tc.want) || exitcode.Of(err) != 1 {
			t.Errorf("%v: err %v (exit %d), want one containing %q", tc.args, err, exitcode.Of(err), tc.want)
		}
	}
	if mustRead(t, path) != before {
		t.Fatal("a refused set wrote the registry")
	}
}
