package main

import (
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
)

// twoTargetAlias is an alias with two targets at explicit orders (the second
// listed first), so a window-only set that restated them in file order, or
// dropped the orders, would show.
const twoTargetAlias = `
[[aliases]]
id = "alias/a"
targets = [{ model = "openrouter/small", order = 2 }, { model = "openrouter/big", order = 1 }]
`

// TestAliasSetWindowOnlyKeepsTheStoredTargets pins the window-only form
// `alias set <alias> --context-window N` (#779 item 3): on an alias that
// exists it changes the window and keeps its targets and their orders, the
// dry run says so (targets, context line, override note) and writes nothing,
// and the real run, 0 (a shrink, so approval: exit 3 with no terminal, then
// --accept-smaller-window) and a repeat (no change) all follow the same
// rules as a set that restates the targets.
func TestAliasSetWindowOnlyKeepsTheStoredTargets(t *testing.T) {
	h, _, path := aliasEnv(t, aliasRegistry+twoTargetAlias)
	h.confirmRemove = h.realConfirmRemove // testHost's openTTY fails: no terminal
	before := mustRead(t, path)

	out, errOut, err := execAlias(t, h, "alias", "set", "alias/a", "--context-window", "500000", "--dry-run")
	if err != nil || !strings.Contains(out, "target openrouter/big order 1\n") || !strings.Contains(out, "target openrouter/small order 2\n") ||
		!strings.Contains(out, "context: 131072 -> 500000\n") || !strings.HasSuffix(out, "dry run: nothing was changed\n") {
		t.Fatalf("dry run: err %v stdout %q stderr %q", err, out, errOut)
	}
	if !strings.Contains(errOut, "alias/a: 500,000 is above target openrouter/small at 131,072") {
		t.Fatalf("the dry run did not print the override note: %q", errOut)
	}
	if mustRead(t, path) != before {
		t.Fatal("a dry run wrote the registry")
	}

	out, errOut, err = execAlias(t, h, "alias", "set", "alias/a", "--context-window", "500000")
	if err != nil || !strings.HasPrefix(out, "set alias: alias/a\n") || !strings.Contains(errOut, "500,000 is above target openrouter/small") {
		t.Fatalf("set: err %v stdout %q stderr %q", err, out, errOut)
	}
	a := registryAlias(t, "alias/a")
	if a.ContextWindow != 500000 || a.Malformed != "" || len(a.Targets) != 2 ||
		a.Targets[0].Model != "openrouter/small" || a.Targets[0].Order != 2 || a.Targets[1].Model != "openrouter/big" || a.Targets[1].Order != 1 {
		t.Fatalf("alias = %+v, want the window written and both targets and orders kept", a)
	}

	out, errOut, err = execAlias(t, h, "alias", "set", "alias/a", "--context-window", "500000")
	if err != nil || out != "no change: alias/a\n" || errOut != "" {
		t.Fatalf("again: err %v stdout %q stderr %q", err, out, errOut)
	}

	// 0 clears it, which shrinks 500000 back to 131072: approval is needed.
	after := mustRead(t, path)
	_, _, err = execAlias(t, h, "alias", "set", "alias/a", "--context-window", "0")
	if err == nil || exitcode.Of(err) != 3 || mustRead(t, path) != after {
		t.Fatalf("clearing without approval: err %v (exit %d)", err, exitcode.Of(err))
	}
	out, _, err = execAlias(t, h, "alias", "set", "alias/a", "--context-window", "0", "--accept-smaller-window")
	if err != nil || !strings.HasPrefix(out, "set alias: alias/a\n") {
		t.Fatalf("clear: err %v stdout %q", err, out)
	}
	a = registryAlias(t, "alias/a")
	if a.ContextWindow != 0 || len(a.Targets) != 2 || a.Targets[0].Model != "openrouter/small" || a.Targets[0].Order != 2 {
		t.Fatalf("after clearing: %+v", a)
	}
}

// TestAliasSetWindowOnlyRefusals pins what the window-only form still
// refuses, each with exit 1 and the registry untouched: no flag at all, an
// alias that does not exist (a window needs targets to stand on, so the
// message says to pass --target), a redirect (its targets are another
// alias's) and a negative window; the dry run refuses the same ones.
func TestAliasSetWindowOnlyRefusals(t *testing.T) {
	h, _, path := aliasEnv(t, aliasRegistry+twoTargetAlias+`
[[aliases]]
id = "alias/old"
redirect_to = "alias/a"
`)
	before := mustRead(t, path)
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"no flag", []string{"alias", "set", "alias/a"}, "nothing to set: pass at least one --target"},
		{"no flag dry run", []string{"alias", "set", "alias/a", "--dry-run"}, "nothing to set: pass at least one --target"},
		{"missing alias", []string{"alias", "set", "alias/nope", "--context-window", "5000"}, `alias "alias/nope" does not exist: pass --target ID[:ORDER] to create it`},
		{"missing alias dry run", []string{"alias", "set", "alias/nope", "--context-window", "5000", "--dry-run"}, `alias "alias/nope" does not exist: pass --target ID[:ORDER] to create it`},
		{"redirect", []string{"alias", "set", "alias/old", "--context-window", "5000"}, `alias "alias/old" is a redirect to "alias/a"`},
		{"redirect dry run", []string{"alias", "set", "alias/old", "--context-window", "5000", "--dry-run"}, `alias "alias/old" is a redirect to "alias/a"`},
		{"negative", []string{"alias", "set", "alias/a", "--context-window", "-3"}, "context window must be a whole number of tokens from 1; 0 clears it"},
	}
	for _, c := range cases {
		out, _, err := execAlias(t, h, c.args...)
		if err == nil || exitcode.Of(err) != 1 || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err %v (exit %d) stdout %q, want exit 1 naming %q", c.name, err, exitcode.Of(err), out, c.want)
		}
	}
	if mustRead(t, path) != before {
		t.Fatal("a refused set wrote the registry")
	}
}

// TestAliasSetWindowOnlyRepairsAMalformedWindow pins the repair the refusal of
// a set over a malformed context_window names (`--context-window N`): the bare
// flag now repairs it without restating the targets, while an alias malformed
// elsewhere (an unknown key) is refused, since a window cannot repair it.
func TestAliasSetWindowOnlyRepairsAMalformedWindow(t *testing.T) {
	h, _, path := aliasEnv(t, aliasRegistry+`
[[aliases]]
id = "alias/m"
targets = [{ model = "openrouter/big" }]
context_window = -5

[[aliases]]
id = "alias/k"
targets = [{ model = "openrouter/big" }]
priority = 3
`)
	before := mustRead(t, path)
	_, _, err := execAlias(t, h, "alias", "set", "alias/k", "--context-window", "300000")
	if err == nil || exitcode.Of(err) != 1 || !strings.Contains(err.Error(), "malformed") || mustRead(t, path) != before {
		t.Fatalf("alias malformed elsewhere: err %v (exit %d)", err, exitcode.Of(err))
	}
	out, _, err := execAlias(t, h, "alias", "set", "alias/m", "--context-window", "300000")
	if err != nil || !strings.HasPrefix(out, "set alias: alias/m\n") {
		t.Fatalf("repair: err %v stdout %q", err, out)
	}
	if a := registryAlias(t, "alias/m"); a.Malformed != "" || a.ContextWindow != 300000 || len(a.Targets) != 1 || a.Targets[0].Model != "openrouter/big" {
		t.Fatalf("not repaired: %+v", a)
	}
}

// TestAliasSetDryRunAgreesOverAMalformedAlias pins #779 item 1: over a
// hand-written context_window = "big" a set without the flag is refused by the
// real run (the rewrite would keep the bad key), and the dry run now refuses
// the same way (it runs the write's own apply, modeladmin.PlanAliases) instead
// of printing `would set alias`.
func TestAliasSetDryRunAgreesOverAMalformedAlias(t *testing.T) {
	h, _, path := aliasEnv(t, aliasRegistry+`
[[aliases]]
id = "alias/m"
targets = [{ model = "openrouter/big" }]
context_window = "big"
`)
	before := mustRead(t, path)
	_, _, realErr := execAlias(t, h, "alias", "set", "alias/m", "--target", "openrouter/big")
	out, _, dryErr := execAlias(t, h, "alias", "set", "alias/m", "--target", "openrouter/big", "--dry-run")
	if realErr == nil || dryErr == nil || exitcode.Of(dryErr) != 1 || exitcode.Of(realErr) != 1 {
		t.Fatalf("real %v, dry run %v (stdout %q): want both refused with exit 1", realErr, dryErr, out)
	}
	if strings.Contains(out, "would set alias") || !strings.Contains(dryErr.Error(), "malformed context_window") || !strings.Contains(dryErr.Error(), "--context-window N") {
		t.Fatalf("dry run: %v, stdout %q", dryErr, out)
	}
	if mustRead(t, path) != before {
		t.Fatal("a refused run wrote the registry")
	}
	// With the flag both succeed (the dry run says it would).
	out, _, err := execAlias(t, h, "alias", "set", "alias/m", "--target", "openrouter/big", "--context-window", "300000", "--dry-run")
	if err != nil || !strings.Contains(out, "would set alias: alias/m\n") {
		t.Fatalf("dry run with the repair: err %v stdout %q", err, out)
	}
}

// TestAliasSetDryRunPrintsTheOverrideNote pins #779 item 2: the dry run prints
// the override note the real run prints (a value above the smallest target),
// so "start with --dry-run" gives the advice before the write; a value below
// it prints nothing, and the note goes to stderr like the real run's.
func TestAliasSetDryRunPrintsTheOverrideNote(t *testing.T) {
	h, _, _ := aliasEnv(t, aliasRegistry)
	out, errOut, err := execAlias(t, h, "alias", "set", "alias/a", "--target", "openrouter/big", "--context-window", "1000000", "--dry-run")
	if err != nil || errOut != aliasWindowNote || strings.Contains(out, "note:") {
		t.Fatalf("above: err %v stdout %q stderr %q, want the note on stderr only", err, out, errOut)
	}
	_, errOut, err = execAlias(t, h, "alias", "set", "alias/a", "--target", "openrouter/big", "--context-window", "200000", "--dry-run")
	if err != nil || errOut != "" {
		t.Fatalf("below: err %v stderr %q, want none", err, errOut)
	}
}

// omittedOrderAlias is an alias whose file leaves every order out (the
// supported spelling; the reader reads each as its position), so a window-only
// set that rewrote the targets would add `order` keys.
const omittedOrderAlias = `
[[aliases]]
id = "alias/o"
targets = [{ model = "openrouter/big" }, { model = "openrouter/small" }]
`

// TestAliasSetWindowOnlyKeepsTheFilesOrderSpelling pins that a window-only set
// changes the window and nothing else in the file: an alias whose targets
// leave `order` out still leaves it out afterwards (the stored targets are
// kept, so they are not rewritten), a repeat is `no change` in the real run
// and the dry run alike, and neither the repeat nor the dry run prints the
// override note, which belongs to a write.
func TestAliasSetWindowOnlyKeepsTheFilesOrderSpelling(t *testing.T) {
	h, _, path := aliasEnv(t, aliasRegistry+omittedOrderAlias)
	if strings.Contains(mustRead(t, path), "order") {
		t.Fatal("the fixture already holds an order key")
	}
	out, _, err := execAlias(t, h, "alias", "set", "alias/o", "--context-window", "500000")
	if err != nil || !strings.HasPrefix(out, "set alias: alias/o\n") {
		t.Fatalf("set: err %v stdout %q", err, out)
	}
	if strings.Contains(mustRead(t, path), "order") {
		t.Fatalf("a window-only set added order keys:\n%s", mustRead(t, path))
	}
	if a := registryAlias(t, "alias/o"); a.ContextWindow != 500000 || len(a.Targets) != 2 {
		t.Fatalf("alias = %+v, want the window written and both targets kept", a)
	}
	after := mustRead(t, path)
	for _, args := range [][]string{
		{"alias", "set", "alias/o", "--context-window", "500000"},
		{"alias", "set", "alias/o", "--context-window", "500000", "--dry-run"},
	} {
		out, errOut, err := execAlias(t, h, args...)
		want := "no change: alias/o\n"
		if len(args) == 6 {
			want += "dry run: nothing was changed\n"
		}
		if err != nil || out != want || errOut != "" {
			t.Errorf("%v: err %v stdout %q stderr %q, want stdout %q and no stderr", args[3:], err, out, errOut, want)
		}
	}
	if mustRead(t, path) != after {
		t.Fatal("a repeat changed the registry")
	}
}

// TestAliasSetDryRunSaysNoChangeLikeTheRealRun pins that the dry run of
// `alias set` reports what the plan says (modeladmin.PlanAliasesAs): on an
// alias the real run would leave alone it prints `no change:` and the footer,
// not `would set alias` and an override note, as `alias apply --dry-run` does;
// on one it would change it still prints the block and the note.
func TestAliasSetDryRunSaysNoChangeLikeTheRealRun(t *testing.T) {
	h, _, path := aliasEnv(t, aliasRegistry+twoTargetAlias)
	if _, _, err := execAlias(t, h, "alias", "set", "alias/a", "--context-window", "500000"); err != nil {
		t.Fatal(err)
	}
	before := mustRead(t, path)
	out, errOut, err := execAlias(t, h, "alias", "set", "alias/a", "--context-window", "500000", "--dry-run")
	if err != nil || out != "no change: alias/a\ndry run: nothing was changed\n" || errOut != "" {
		t.Fatalf("unchanged: err %v stdout %q stderr %q", err, out, errOut)
	}
	out, errOut, err = execAlias(t, h, "alias", "set", "alias/a", "--target", "openrouter/small:2", "--target", "openrouter/big:1", "--context-window", "500000", "--dry-run")
	if err != nil || out != "no change: alias/a\ndry run: nothing was changed\n" || errOut != "" {
		t.Fatalf("restated targets, same everything: err %v stdout %q stderr %q", err, out, errOut)
	}
	out, errOut, err = execAlias(t, h, "alias", "set", "alias/a", "--context-window", "600000", "--dry-run")
	if err != nil || !strings.HasPrefix(out, "would set alias: alias/a\n") || !strings.Contains(errOut, "600,000 is above target openrouter/small") {
		t.Fatalf("changed: err %v stdout %q stderr %q", err, out, errOut)
	}
	if mustRead(t, path) != before {
		t.Fatal("a dry run wrote the registry")
	}
}

// TestAliasSetDryRunRefusesInTheRealRunsWords pins that the dry run's refusal
// of an alias malformed outside its targets is the real run's, word for word
// (the verb the remedy names is `set`, not apply's): over a malformed window
// without the flag, and over an unknown key.
func TestAliasSetDryRunRefusesInTheRealRunsWords(t *testing.T) {
	h, _, path := aliasEnv(t, aliasRegistry+`
[[aliases]]
id = "alias/m"
targets = [{ model = "openrouter/big" }]
context_window = "big"

[[aliases]]
id = "alias/k"
targets = [{ model = "openrouter/big" }]
priority = 3
`)
	before := mustRead(t, path)
	for _, id := range []string{"alias/m", "alias/k"} {
		_, _, realErr := execAlias(t, h, "alias", "set", id, "--target", "openrouter/big")
		_, _, dryErr := execAlias(t, h, "alias", "set", id, "--target", "openrouter/big", "--dry-run")
		if realErr == nil || dryErr == nil || realErr.Error() != dryErr.Error() {
			t.Errorf("%s:\n real: %v\n dry:  %v\nwant the same error", id, realErr, dryErr)
		}
		if realErr != nil && strings.Contains(realErr.Error(), "apply") {
			t.Errorf("%s: a set's refusal names apply: %v", id, realErr)
		}
	}
	if mustRead(t, path) != before {
		t.Fatal("a refused run wrote the registry")
	}
}
