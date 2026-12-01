package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
)

// aliasWindowNote is the one stderr line an override of 1,000,000 over
// openrouter/big (262,144) prints: a note (style guide M4) naming the limiting
// target.
const aliasWindowNote = "wt-model: note: alias/a: 1,000,000 is above target openrouter/big at 262,144; a session may compact too late on it\n"

// registryAlias is the registry's alias id as the reader reads it now.
func registryAlias(t *testing.T, id string) config.Alias {
	t.Helper()
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("load the registry: %v", err)
	}
	a, ok := cfg.AliasByID(id)
	if !ok {
		t.Fatalf("no alias %s in the registry", id)
	}
	return a
}

// TestAliasSetContextWindow pins `alias set --target ID... --context-window N`
// (the window with its targets restated; the window-only form is
// alias_window_only_test.go's): a dry run
// prints `context: <old> -> <new>` with the new effective window and changes
// nothing, the real run writes the key, setting targets without the flag keeps
// it, 0 clears it (which shrinks the window back to the derived one, so it
// asks: exit 3 with no terminal, then the flag answers), and a negative value
// is a plain error with CheckAlias's sentence and exit 1. If the flag were
// dropped on the way to the request, the override would silently never reach
// the registry.
func TestAliasSetContextWindow(t *testing.T) {
	h, _, path := aliasEnv(t, aliasRegistry)
	h.confirmRemove = h.realConfirmRemove // testHost's openTTY fails: no terminal
	if _, _, err := execAlias(t, h, "alias", "set", "alias/a", "--target", "openrouter/big"); err != nil {
		t.Fatal(err)
	}
	before := mustRead(t, path)
	out, _, err := execAlias(t, h, "alias", "set", "alias/a", "--target", "openrouter/big", "--context-window", "500000", "--dry-run")
	if err != nil || !strings.Contains(out, "context: 262144 -> 500000\n") || !strings.HasSuffix(out, "dry run: nothing was changed\n") {
		t.Fatalf("dry run: err %v stdout %q", err, out)
	}
	if mustRead(t, path) != before {
		t.Fatal("a dry run wrote the registry")
	}
	out, _, err = execAlias(t, h, "alias", "set", "alias/a", "--target", "openrouter/big", "--context-window", "500000")
	if err != nil || !strings.HasPrefix(out, "set alias: alias/a\n") {
		t.Fatalf("set: err %v stdout %q", err, out)
	}
	if a := registryAlias(t, "alias/a"); a.ContextWindow != 500000 || a.Malformed != "" {
		t.Fatalf("alias = %+v, want the override written", a)
	}
	// Other targets, no flag: the override stays.
	if _, _, err := execAlias(t, h, "alias", "set", "alias/a", "--target", "openrouter/small"); err != nil {
		t.Fatal(err)
	}
	if a := registryAlias(t, "alias/a"); a.ContextWindow != 500000 {
		t.Fatalf("a set without the flag changed the override: %+v", a)
	}
	// 0 clears, and clearing 500000 back to the derived 131072 is a shrink.
	_, _, err = execAlias(t, h, "alias", "set", "alias/a", "--target", "openrouter/small", "--context-window", "0")
	if err == nil || exitcode.Of(err) != 3 || registryAlias(t, "alias/a").ContextWindow != 500000 {
		t.Fatalf("clearing without approval: err %v (exit %d)", err, exitcode.Of(err))
	}
	out, _, err = execAlias(t, h, "alias", "set", "alias/a", "--target", "openrouter/small", "--context-window", "0", "--accept-smaller-window")
	if err != nil || !strings.HasPrefix(out, "set alias: alias/a\n") {
		t.Fatalf("clear: err %v stdout %q", err, out)
	}
	if a := registryAlias(t, "alias/a"); a.ContextWindow != 0 || strings.Contains(mustRead(t, path), "context_window = 500000") {
		t.Fatalf("0 left the key: %+v\n%s", a, mustRead(t, path))
	}
	before = mustRead(t, path)
	// Negative, and above math.MaxInt32 (a window no reader would accept).
	for _, v := range []string{"-3", "3000000000"} {
		_, _, err = execAlias(t, h, "alias", "set", "alias/a", "--target", "openrouter/small", "--context-window", v)
		if err == nil || exitcode.Of(err) != 1 || !strings.Contains(err.Error(), "context window must be a whole number of tokens from 1; 0 clears it") {
			t.Fatalf("--context-window %s: err %v (exit %d)", v, err, exitcode.Of(err))
		}
	}
	if mustRead(t, path) != before {
		t.Fatal("a refused value wrote the registry")
	}
}

// TestAliasSetRefusesToLeaveAMalformedWindowFrozen pins the fix for a set over
// a hand-written bad `context_window`: without --context-window the rewrite of
// the targets keeps the bad key, so the alias would stay frozen while the
// command printed `set alias` and exited 0. It is now a plain error (exit 1)
// naming `--context-window N` (0 removes the key) as the repair, the registry
// is unchanged, and the same set with the flag repairs the alias.
func TestAliasSetRefusesToLeaveAMalformedWindowFrozen(t *testing.T) {
	h, _, path := aliasEnv(t, aliasRegistry+`
[[aliases]]
id = "alias/m"
targets = [{ model = "openrouter/big" }]
context_window = -5
`)
	before := mustRead(t, path)
	out, _, err := execAlias(t, h, "alias", "set", "alias/m", "--target", "openrouter/big")
	if err == nil || exitcode.Of(err) != 1 || !strings.Contains(err.Error(), "--context-window N") || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("err %v (exit %d) stdout %q, want a refusal naming --context-window N", err, exitcode.Of(err), out)
	}
	if strings.Contains(out, "set alias") || mustRead(t, path) != before {
		t.Fatalf("a refused set printed %q or changed the registry", out)
	}
	out, _, err = execAlias(t, h, "alias", "set", "alias/m", "--target", "openrouter/big", "--context-window", "300000")
	if err != nil || !strings.HasPrefix(out, "set alias: alias/m\n") {
		t.Fatalf("repair: err %v stdout %q", err, out)
	}
	if a := registryAlias(t, "alias/m"); a.Malformed != "" || a.ContextWindow != 300000 {
		t.Fatalf("not repaired: %+v", a)
	}
}

// TestAliasSetOverrideNoteOnStderr pins the advice after a set: an override
// above the smallest window over its targets prints exactly one `wt-model:
// note:` line on stderr (rule N1/M4: the binary name, then the severity word)
// and exits 0; one at or below prints none, and neither does a run that
// changed nothing. The note is advice, so the registry holds the override
// either way.
func TestAliasSetOverrideNoteOnStderr(t *testing.T) {
	h, _, _ := aliasEnv(t, aliasRegistry)
	out, errOut, err := execAlias(t, h, "alias", "set", "alias/a", "--target", "openrouter/big", "--context-window", "1000000")
	if err != nil || !strings.HasPrefix(out, "set alias: alias/a\n") || errOut != aliasWindowNote {
		t.Fatalf("err %v stdout %q stderr %q, want exactly %q", err, out, errOut, aliasWindowNote)
	}
	if registryAlias(t, "alias/a").ContextWindow != 1000000 {
		t.Fatal("the note replaced the write")
	}
	_, errOut, err = execAlias(t, h, "alias", "set", "alias/a", "--target", "openrouter/big", "--context-window", "1000000")
	if err != nil || errOut != "" {
		t.Fatalf("no change: err %v stderr %q, want none", err, errOut)
	}
	_, errOut, err = execAlias(t, h, "alias", "set", "alias/b", "--target", "openrouter/big", "--context-window", "200000")
	if err != nil || errOut != "" {
		t.Fatalf("below: err %v stderr %q, want none", err, errOut)
	}
}

// TestAliasSetMarksADefaultWindow pins that the dry run's `context:` line
// marks a window resting on the default with a * (the picker's marker), and
// not one that is stated or derived from stated windows: the 262144 of a
// model that states none is a guess, and the line must not read as a fact.
func TestAliasSetMarksADefaultWindow(t *testing.T) {
	h, _, _ := aliasEnv(t, aliasRegistry)
	out, _, err := execAlias(t, h, "alias", "set", "alias/d", "--target", "openrouter/unknown", "--dry-run")
	if err != nil || !strings.Contains(out, "context: - -> 262144*\n") {
		t.Fatalf("default: err %v stdout %q", err, out)
	}
	out, _, err = execAlias(t, h, "alias", "set", "alias/d", "--target", "openrouter/small", "--dry-run")
	if err != nil || !strings.Contains(out, "context: - -> 131072\n") {
		t.Fatalf("stated: err %v stdout %q", err, out)
	}
	out, _, err = execAlias(t, h, "alias", "set", "alias/d", "--target", "openrouter/unknown", "--context-window", "300000", "--dry-run")
	if err != nil || !strings.Contains(out, "context: - -> 300000\n") {
		t.Fatalf("override over a default target: err %v stdout %q", err, out)
	}
}

// TestAliasApplyReadsContextWindow pins that a file's context_window reaches
// the registry (PR 1 refused it): a new alias gets it, the dry run shows the
// `context:` change, the same file again is `no change`, a different value is
// a change, and an entry without the key over a stored override keeps it (apply
// is additive and never removes: clearing is `alias set <alias> --context-window 0`),
// with the dry run showing the window kept. The override-above-target note goes
// to stderr once per alias that earns one.
func TestAliasApplyReadsContextWindow(t *testing.T) {
	h, _, path := aliasEnv(t, aliasRegistry)
	file := writeAliasFile(t, "[[aliases]]\nid = \"alias/a\"\ncontext_window = 1000000\ntargets = [{ model = \"openrouter/big\" }]\n\n"+
		"[[aliases]]\nid = \"alias/b\"\ntargets = [{ model = \"openrouter/big\" }]\n")
	before := mustRead(t, path)
	out, errOut, err := execAlias(t, h, "alias", "apply", file, "--dry-run")
	// The dry run prints the same override note as the real run (#779): the
	// advice that the 1,000,000 is above the target has to arrive before the
	// write, since the docs say to start with --dry-run. It is stderr, once,
	// for alias/a only (alias/b has no override).
	if err != nil || !strings.Contains(out, "context: - -> 1000000\n") || !strings.Contains(out, "context: - -> 262144\n") || errOut != aliasWindowNote {
		t.Fatalf("dry run: err %v stdout %q stderr %q", err, out, errOut)
	}
	if mustRead(t, path) != before {
		t.Fatal("a dry run wrote the registry")
	}
	out, errOut, err = execAlias(t, h, "alias", "apply", file)
	if err != nil || !strings.HasPrefix(out, "set alias: alias/a\nset alias: alias/b\n") || errOut != aliasWindowNote {
		t.Fatalf("apply: err %v stdout %q stderr %q", err, out, errOut)
	}
	if a := registryAlias(t, "alias/a"); a.ContextWindow != 1000000 || a.Malformed != "" {
		t.Fatalf("alias/a = %+v", a)
	}
	if registryAlias(t, "alias/b").ContextWindow != 0 {
		t.Fatal("an entry without the key got a window")
	}
	out, errOut, err = execAlias(t, h, "alias", "apply", file)
	if err != nil || out != "no change: alias/a\nno change: alias/b\n" || errOut != "" {
		t.Fatalf("again: err %v stdout %q stderr %q", err, out, errOut)
	}
	// Without the key over a stored override: kept, shown as kept.
	file = writeAliasFile(t, "[[aliases]]\nid = \"alias/a\"\ntargets = [{ model = \"openrouter/small\" }]\n")
	out, _, err = execAlias(t, h, "alias", "apply", file, "--dry-run")
	if err != nil || !strings.Contains(out, "context: 1000000 -> 1000000\n") {
		t.Fatalf("keep dry run: err %v stdout %q", err, out)
	}
	if _, _, err = execAlias(t, h, "alias", "apply", file); err != nil || registryAlias(t, "alias/a").ContextWindow != 1000000 {
		t.Fatalf("keep: err %v alias %+v", err, registryAlias(t, "alias/a"))
	}
	// A different value is a change (a shrink here, so it is approved).
	file = writeAliasFile(t, "[[aliases]]\nid = \"alias/a\"\ncontext_window = 400000\ntargets = [{ model = \"openrouter/small\" }]\n")
	out, _, err = execAlias(t, h, "alias", "apply", file, "--accept-smaller-window")
	if err != nil || !strings.HasPrefix(out, "set alias: alias/a\n") || registryAlias(t, "alias/a").ContextWindow != 400000 {
		t.Fatalf("change: err %v stdout %q", err, out)
	}
}

// TestAliasApplyRefusesABadContextWindow pins the refusals of a file's key:
// the reader's own (zero, a negative, a string, on a redirect) end the whole
// file with exit 1 before anything is written, so a typo is never silently
// dropped.
func TestAliasApplyRefusesABadContextWindow(t *testing.T) {
	h, _, path := aliasEnv(t, aliasRegistry)
	before := mustRead(t, path)
	for _, v := range []string{"0", "-5", `"big"`, "1.5"} {
		file := writeAliasFile(t, "[[aliases]]\nid = \"alias/w\"\ncontext_window = "+v+"\ntargets = [{ model = \"openrouter/big\" }]\n")
		out, _, err := execAlias(t, h, "alias", "apply", file)
		if err == nil || exitcode.Of(err) != 1 || !strings.Contains(err.Error(), "context_window") || !strings.Contains(err.Error(), "nothing was changed") {
			t.Errorf("context_window = %s: err %v (exit %d) stdout %q", v, err, exitcode.Of(err), out)
		}
	}
	if mustRead(t, path) != before {
		t.Fatal("a refused file changed the registry")
	}
}

// TestAliasListTOMLPrintsContextWindow pins the export of an override and the
// file-level round trip through parseAliasFile: `list --toml` prints
// context_window once, after targets, only for the alias that has one, and
// `alias apply` of that text over the same registry is a no-op for every alias
// (no route sync), which is what makes it a backup of a machine's groups.
func TestAliasListTOMLPrintsContextWindow(t *testing.T) {
	h, _, path := aliasEnv(t, aliasRegistry+`
[[aliases]]
id = "alias/a"
targets = [{ model = "openrouter/big" }]
context_window = 500000

[[aliases]]
id = "alias/b"
targets = [{ model = "openrouter/small" }]
`)
	out, errOut, err := execAlias(t, h, "alias", "list", "--toml")
	if err != nil || errOut != "" {
		t.Fatalf("list --toml: %v\n%s%s", err, out, errOut)
	}
	if strings.Count(out, "context_window") != 1 || strings.Index(out, "context_window = 500000") < strings.Index(out, "targets") {
		t.Fatalf("want one context_window after targets:\n%s", out)
	}
	before := mustRead(t, path)
	syncs := countRouteSync(h)
	applyOut, applyErr, err := execAlias(t, h, "alias", "apply", writeAliasFile(t, out))
	if err != nil || applyOut != "no change: alias/a\nno change: alias/b\n" || applyErr != "" || *syncs != 0 || mustRead(t, path) != before {
		t.Fatalf("apply: err %v stdout %q stderr %q syncs %d", err, applyOut, applyErr, *syncs)
	}
}

// TestAliasListTOMLRoundTripsIntoAFreshRegistry pins the capture-and-apply
// round trip of #782: `list --toml` over a registry whose alias has an
// override, applied by `alias apply` into a different registry that holds the
// models and no alias, gives the same override (and the same targets and
// orders) back, and an alias without one stays without. If the export dropped
// the key or apply refused it, the second machine would silently get the
// derived window.
func TestAliasListTOMLRoundTripsIntoAFreshRegistry(t *testing.T) {
	h, _, _ := aliasEnv(t, aliasRegistry+`
[[aliases]]
id = "alias/a"
targets = [{ model = "openrouter/big", order = 1 }, { model = "openrouter/small", order = 2 }]
context_window = 500000

[[aliases]]
id = "alias/b"
targets = [{ model = "openrouter/small" }]
`)
	exported, errOut, err := execAlias(t, h, "alias", "list", "--toml")
	if err != nil || errOut != "" || !strings.Contains(exported, "context_window = 500000") {
		t.Fatalf("list --toml: %v\n%s%s", err, exported, errOut)
	}
	// A fresh registry: the same models, no alias.
	h2, _, _ := aliasEnv(t, aliasRegistry)
	if fresh, lerr := config.Load(); lerr != nil || len(fresh.Aliases) != 0 {
		t.Fatalf("the fresh registry holds aliases: %v %+v", lerr, fresh.Aliases)
	}
	out, errOut, err := execAlias(t, h2, "alias", "apply", writeAliasFile(t, exported))
	if err != nil || !strings.HasPrefix(out, "set alias: alias/a\nset alias: alias/b\n") {
		t.Fatalf("apply: err %v stdout %q stderr %q", err, out, errOut)
	}
	a, b := registryAlias(t, "alias/a"), registryAlias(t, "alias/b")
	if a.Malformed != "" || a.ContextWindow != 500000 || len(a.Targets) != 2 || a.Targets[0].Model != "openrouter/big" || a.Targets[1].Model != "openrouter/small" || a.Targets[1].Order != 2 {
		t.Errorf("alias/a came back as %+v", a)
	}
	if b.ContextWindow != 0 || b.Malformed != "" {
		t.Errorf("alias/b came back as %+v", b)
	}
	again, _, err := execAlias(t, h2, "alias", "list", "--toml")
	if err != nil || again != exported {
		t.Errorf("a second export differs (err %v):\n%s\nwant\n%s", err, again, exported)
	}
}

// TestAliasApplyRefusesAContextWindowOnARedirect pins that the key is never
// accepted on a redirect_to entry: the file is refused with exit 1 and
// nothing is written.
func TestAliasApplyRefusesAContextWindowOnARedirect(t *testing.T) {
	h, _, path := aliasEnv(t, aliasRegistry)
	before := mustRead(t, path)
	file := writeAliasFile(t, "[[aliases]]\nid = \"alias/r\"\nredirect_to = \"alias/a\"\ncontext_window = 300000\n")
	_, _, err := execAlias(t, h, "alias", "apply", file)
	if err == nil || exitcode.Of(err) != 1 || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("err %v (exit %d)", err, exitcode.Of(err))
	}
	if mustRead(t, path) != before {
		t.Fatal("a refused file changed the registry")
	}
}

// TestAliasListShowsWhereTheWindowComesFrom pins provenance in `alias list`:
// the text CONTEXT cell carries a * after a window that rests on the default
// (as the picker's CTX column does) and nothing after a stated, derived or
// overridden one; --json gains `context_source` (set, derived or default)
// beside `context`, and an alias whose window is unknown has `context: null`
// and no `context_source` key at all.
func TestAliasListShowsWhereTheWindowComesFrom(t *testing.T) {
	h := testHost()
	modelHome(t, aliasRegistry+`
[[aliases]]
id = "alias/own"
targets = [{ model = "openrouter/big" }]
context_window = 500000

[[aliases]]
id = "alias/derived"
targets = [{ model = "openrouter/big" }, { model = "openrouter/small" }]

[[aliases]]
id = "alias/guess"
targets = [{ model = "openrouter/unknown" }]
`)
	out, _, err := execAlias(t, h, "alias", "list")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"500000  ", "131072  ", "262144* "} {
		if !strings.Contains(out, want) {
			t.Errorf("table lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "500000*") || strings.Contains(out, "131072*") {
		t.Errorf("a stated window is marked:\n%s", out)
	}
	jsonOut, _, err := execAlias(t, h, "alias", "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Aliases []map[string]any `json:"aliases"`
	}
	if err := json.Unmarshal([]byte(jsonOut), &doc); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"alias/own": "set", "alias/derived": "derived", "alias/guess": "default"}
	for _, row := range doc.Aliases {
		id, _ := row["id"].(string)
		if row["context_source"] != want[id] {
			t.Errorf("%s: context_source %v, want %q (row %v)", id, row["context_source"], want[id], row)
		}
	}
	// An unknown window has no source.
	h2 := testHost()
	modelHome(t, aliasRegistry+`
[[aliases]]
id = "alias/gone"
targets = [{ model = "openrouter/missing" }]
`)
	jsonOut, _, err = execAlias(t, h2, "alias", "list", "--json")
	if err != nil || !strings.Contains(jsonOut, `"context": null`) || strings.Contains(jsonOut, "context_source") {
		t.Fatalf("unknown window: err %v\n%s", err, jsonOut)
	}
}
