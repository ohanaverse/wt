package modeladmin

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tomlw"
	"github.com/ohanaverse/local-ai-setup/wt/internal/windows"
)

// TestSetAliasContextWindow pins the override through `alias set`: a new alias
// carries it after its targets, a nil request leaves a stored one alone, a new
// number replaces it, 0 clears it, an out-of-range number is refused before any
// write with the one sentence the command shows, and a redirect refuses, naming
// the alias to set instead. If nil cleared the key, every `alias set` of
// targets would silently drop an operator's window.
func TestSetAliasContextWindow(t *testing.T) {
	path := scratchRegistry(t, aliasRegistry)
	tg := targets("openrouter/big", 1)
	if _, err := SetAlias(AliasRequest{ID: "alias/x", Targets: tg, ContextWindow: intp(500000)}); err != nil {
		t.Fatal(err)
	}
	got := read(t, path)
	ti, ci := strings.LastIndex(got, "targets = "), strings.Index(got, "context_window = 500000")
	if ci < 0 || ti < 0 || ci < ti {
		t.Fatalf("context_window must sit after targets (targets %d, key %d):\n%s", ti, ci, got)
	}
	if a, _ := loadCfg(t).AliasByID("alias/x"); a.ContextWindow != 500000 || a.Malformed != "" {
		t.Fatalf("alias = %+v", a)
	}
	// nil leaves the key alone, even while the targets change.
	if _, err := SetAlias(AliasRequest{ID: "alias/x", Targets: targets("openrouter/small", 1)}); err != nil {
		t.Fatal(err)
	}
	if a, _ := loadCfg(t).AliasByID("alias/x"); a.ContextWindow != 500000 || a.Targets[0].Model != "openrouter/small" {
		t.Errorf("nil changed the override: %+v", a)
	}
	if _, err := SetAlias(AliasRequest{ID: "alias/x", Targets: targets("openrouter/small", 1), ContextWindow: intp(100000)}); err != nil {
		t.Fatal(err)
	}
	if a, _ := loadCfg(t).AliasByID("alias/x"); a.ContextWindow != 100000 {
		t.Errorf("changed override = %d", a.ContextWindow)
	}
	// Only the window changes: SetAlias reports it, not a no-op.
	if changed, err := SetAlias(AliasRequest{ID: "alias/x", Targets: targets("openrouter/small", 1), ContextWindow: intp(0)}); err != nil || !changed {
		t.Fatalf("clear = %v, %v", changed, err)
	}
	if a, _ := loadCfg(t).AliasByID("alias/x"); a.ContextWindow != 0 || strings.Contains(read(t, path), "context_window = 100000") {
		t.Errorf("0 left the key: %+v", a)
	}
	cfg := loadCfg(t)
	for _, n := range []int{-1, 2147483648} {
		err := CheckAlias(cfg, AliasRequest{ID: "alias/x", Targets: tg, ContextWindow: intp(n)})
		if err == nil || !strings.Contains(err.Error(), "context window must be a whole number of tokens from 1; 0 clears it") {
			t.Errorf("CheckAlias(%d) = %v", n, err)
		}
	}
	// A redirect refuses (CheckAlias, before any write).
	if err := RenameAlias(RenameRequest{Old: "alias/x", New: "alias/y"}); err != nil {
		t.Fatal(err)
	}
	err := CheckAlias(loadCfg(t), AliasRequest{ID: "alias/x", Targets: tg, ContextWindow: intp(5)})
	if err == nil || !strings.Contains(err.Error(), "alias/y") {
		t.Errorf("a redirect: %v, want a refusal naming alias/y", err)
	}
}

// TestAliasOverrideNote pins the one sentence for an override above the
// derived minimum (a session may compact too late on it), and silence for an
// override at or below it, with no override, or when the minimum is unknown (a
// target the registry has no row for, which CheckAlias would refuse anyway). A
// target stating no window is not unknown: it reads the 262,144 default, so an
// override above that is noted. The note is advice, never a refusal.
func TestAliasOverrideNote(t *testing.T) {
	scratchRegistry(t, aliasRegistry)
	cfg := loadCfg(t)
	req := func(n *int, models ...string) AliasRequest {
		var ts []config.AliasTarget
		for i, m := range models {
			ts = append(ts, config.AliasTarget{Model: m, Order: i + 1})
		}
		return AliasRequest{ID: "alias/x", Targets: ts, ContextWindow: n}
	}
	want := "alias/x: 1,000,000 is above target openrouter/big at 262,144; a session may compact too late on it"
	if got := AliasOverrideNote(cfg, req(intp(1000000), "openrouter/big")); got != want {
		t.Errorf("note = %q, want %q", got, want)
	}
	// The limiting target is the smallest one.
	if got := AliasOverrideNote(cfg, req(intp(200000), "openrouter/big", "openrouter/small")); !strings.Contains(got, "target openrouter/small at 131,072") {
		t.Errorf("group note = %q", got)
	}
	for name, r := range map[string]AliasRequest{
		"equal":       req(intp(262144), "openrouter/big"),
		"below":       req(intp(100000), "openrouter/big"),
		"cleared":     req(intp(0), "openrouter/big"),
		"no override": req(nil, "openrouter/big"),
		"default":     req(intp(262145), "openrouter/unknown"),
		"unknown":     req(intp(900000), "openrouter/nonexistent"),
	} {
		got := AliasOverrideNote(cfg, r)
		if name == "default" {
			if got == "" {
				t.Errorf("%s: a default target is a window at 262,144 and 262,145 is above it", name)
			}
			// The default is a guess, so the note says the target states no
			// window and names the fix, never "above target X at 262,144". The
			// fix is worded for both the CLI and the Aliases tab, which shows
			// the same note and has no flags to pass.
			if w := "alias/x: 262,145 is above the default 262,144 that target openrouter/unknown rests on (it states no window); if it holds more, set that model's context window in the Models tab form or with `wt-model model edit`"; got != w {
				t.Errorf("%s: note = %q, want %q", name, got, w)
			}
			continue
		}
		if got != "" {
			t.Errorf("%s: note = %q, want none", name, got)
		}
	}
}

// TestAliasWindowChangeUsesTheOverride pins that the shrink rule compares the
// effective windows, an override included: an alias at its derived 262,144
// that gets an override of 100,000 shrinks (and asks), one that gets 500,000
// does not, and removing a 500,000 override back to 262,144 shrinks.
func TestAliasWindowChangeUsesTheOverride(t *testing.T) {
	scratchRegistry(t, aliasRegistry)
	if _, err := SetAlias(AliasRequest{ID: "alias/x", Targets: targets("openrouter/big", 1)}); err != nil {
		t.Fatal(err)
	}
	cfg := loadCfg(t)
	tg := targets("openrouter/big", 1)
	for name, tc := range map[string]struct {
		n        *int
		shrinks  bool
		old, new int
	}{
		"smaller override": {intp(100000), true, 262144, 100000},
		"larger override":  {intp(500000), false, 262144, 500000},
		"nil":              {nil, false, 262144, 262144},
	} {
		wc := AliasWindowChange(cfg, AliasRequest{ID: "alias/x", Targets: tg, ContextWindow: tc.n})
		if wc.Shrinks != tc.shrinks || wc.Old != tc.old || wc.New != tc.new {
			t.Errorf("%s: %+v, want shrinks %v old %d new %d", name, wc, tc.shrinks, tc.old, tc.new)
		}
	}
	if _, err := SetAlias(AliasRequest{ID: "alias/x", Targets: tg, ContextWindow: intp(500000)}); err != nil {
		t.Fatal(err)
	}
	cfg = loadCfg(t)
	if wc := AliasWindowChange(cfg, AliasRequest{ID: "alias/x", Targets: tg, ContextWindow: intp(0)}); !wc.Shrinks || wc.Old != 500000 || wc.New != 262144 {
		t.Errorf("clearing the override: %+v, want a shrink 500000 -> 262144", wc)
	}
}

// TestAliasWindowChangeKeepsAnExistingOverride pins deferred item (b) of PR 1's
// review: an `alias set` of other targets on an alias that has an override
// keeps it (the file does), so ConfigWithAlias carries it into the after
// alias and the plan reports no false shrink: the window stays 500,000 and the
// dry run's rows read the override.
func TestAliasWindowChangeKeepsAnExistingOverride(t *testing.T) {
	scratchRegistry(t, aliasRegistry)
	if _, err := SetAlias(AliasRequest{ID: "alias/x", Targets: targets("openrouter/big", 1), ContextWindow: intp(500000)}); err != nil {
		t.Fatal(err)
	}
	cfg := loadCfg(t)
	req := AliasRequest{ID: "alias/x", Targets: targets("openrouter/small", 1)}
	wc := AliasWindowChange(cfg, req)
	if wc.Shrinks || wc.Old != 500000 || wc.New != 500000 {
		t.Errorf("a target change on an overridden alias: %+v, want no shrink at 500000", wc)
	}
	if wc.Alias.ContextWindow != 500000 {
		t.Errorf("the after alias lost the override: %+v", wc.Alias)
	}
	if w, _ := windows.Alias(wc.After, wc.Alias); w.Tokens != 500000 || w.Source != windows.SourceSet {
		t.Errorf("after window = %+v", w)
	}
	// An explicit 0 does clear it in the plan, and the request is not changed.
	if _, a := ConfigWithAlias(cfg, AliasRequest{ID: "alias/x", Targets: req.Targets, ContextWindow: intp(0)}); a.ContextWindow != 0 {
		t.Errorf("0 kept the override: %+v", a)
	}
	// cfg is not changed.
	if cur, _ := cfg.AliasByID("alias/x"); cur.ContextWindow != 500000 || cur.Targets[0].Model != "openrouter/big" {
		t.Errorf("ConfigWithAlias changed cfg: %+v", cur)
	}
}

// TestAliasesTOMLRoundTripsTheOverride pins the export: an alias with an
// override prints context_window after its targets, one without prints none,
// and the text read back by the alias reader (what `alias apply` judges each
// table with) gives the same override and targets.
func TestAliasesTOMLRoundTripsTheOverride(t *testing.T) {
	scratchRegistry(t, aliasRegistry)
	if _, err := SetAlias(AliasRequest{ID: "alias/a", Targets: targets("openrouter/big", 1), ContextWindow: intp(500000)}); err != nil {
		t.Fatal(err)
	}
	if _, err := SetAlias(AliasRequest{ID: "alias/b", Targets: targets("openrouter/small", 1)}); err != nil {
		t.Fatal(err)
	}
	cfg := loadCfg(t)
	text, _, err := AliasesTOML(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(text, "context_window"); n != 1 {
		t.Errorf("want one context_window in the export, got %d:\n%s", n, text)
	}
	if ti, ci := strings.Index(text, "targets"), strings.Index(text, "context_window = 500000"); ci < ti {
		t.Errorf("context_window must follow targets:\n%s", text)
	}
	doc, err := tomlw.Decode([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := doc.Get("aliases")
	var back []config.Alias
	for _, e := range raw.([]any) {
		row := e.(*tomlw.Table)
		plain := map[string]any{}
		for _, k := range row.Keys() {
			v, _ := row.Get(k)
			plain[k] = plainValue(v)
		}
		var a config.Alias
		_ = a.UnmarshalTOML(plain)
		back = append(back, a)
	}
	if len(back) != 2 {
		t.Fatalf("read back %d aliases", len(back))
	}
	for i, id := range []string{"alias/a", "alias/b"} {
		want, _ := cfg.AliasByID(id)
		if back[i].Malformed != "" || back[i].ID != id || back[i].ContextWindow != want.ContextWindow || !slices.Equal(back[i].Targets, cfg.AliasTargets(want)) {
			t.Errorf("%s read back as %+v, want window %d and targets %v", id, back[i], want.ContextWindow, cfg.AliasTargets(want))
		}
	}
}

// plainValue is a decoded tomlw value as the plain maps and slices the alias
// reader takes (tomlw tables become maps).
func plainValue(v any) any {
	switch x := v.(type) {
	case *tomlw.Table:
		m := map[string]any{}
		for _, k := range x.Keys() {
			e, _ := x.Get(k)
			m[k] = plainValue(e)
		}
		return m
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = plainValue(e)
		}
		return out
	}
	return v
}

// TestSetAliasesKeepsAnAliasWithoutAnOverrideUnchanged pins apply's no-change
// rule with the key in play: a request that names the stored targets and no
// window leaves an overridden alias, and the file, untouched; the same request
// with the stored window equal is no change either; a different window is a
// change, planned (PlanAliases) and written (SetAliases) alike; and an alias
// without an override given none stays byte-identical.
func TestSetAliasesKeepsAnAliasWithoutAnOverrideUnchanged(t *testing.T) {
	path := scratchRegistry(t, aliasRegistry)
	tg := targets("openrouter/big", 1)
	if _, err := SetAlias(AliasRequest{ID: "alias/o", Targets: tg, ContextWindow: intp(500000)}); err != nil {
		t.Fatal(err)
	}
	if _, err := SetAlias(AliasRequest{ID: "alias/p", Targets: tg}); err != nil {
		t.Fatal(err)
	}
	before := read(t, path)
	for name, reqs := range map[string][]AliasRequest{
		"no window named":  {{ID: "alias/o", Targets: tg}, {ID: "alias/p", Targets: tg}},
		"the same window":  {{ID: "alias/o", Targets: tg, ContextWindow: intp(500000)}},
		"clearing nothing": {{ID: "alias/p", Targets: tg, ContextWindow: intp(0)}},
	} {
		changed, err := SetAliases(reqs)
		if err != nil || len(changed) != 0 {
			t.Errorf("%s: SetAliases = %v, %v; want no change", name, changed, err)
		}
		if planned, err := PlanAliases(reqs); err != nil || len(planned) != 0 {
			t.Errorf("%s: PlanAliases = %v, %v; want no change", name, planned, err)
		}
		if read(t, path) != before {
			t.Errorf("%s rewrote the file:\n%s", name, read(t, path))
		}
	}
	reqs := []AliasRequest{{ID: "alias/o", Targets: tg, ContextWindow: intp(100000)}, {ID: "alias/p", Targets: tg, ContextWindow: intp(300000)}}
	planned, err := PlanAliases(reqs)
	if err != nil || !slices.Equal(planned, []string{"alias/o", "alias/p"}) {
		t.Fatalf("PlanAliases = %v, %v", planned, err)
	}
	if read(t, path) != before {
		t.Fatal("PlanAliases wrote")
	}
	changed, err := SetAliases(reqs)
	if err != nil || !slices.Equal(changed, []string{"alias/o", "alias/p"}) {
		t.Fatalf("SetAliases = %v, %v", changed, err)
	}
	cfg := loadCfg(t)
	for id, want := range map[string]int{"alias/o": 100000, "alias/p": 300000} {
		if a, _ := cfg.AliasByID(id); a.ContextWindow != want {
			t.Errorf("%s window = %d, want %d", id, a.ContextWindow, want)
		}
	}
	// All or nothing: a bad window in the last request refuses the whole call.
	before = read(t, path)
	if _, err := SetAliases([]AliasRequest{{ID: "alias/o", Targets: tg, ContextWindow: intp(7)}, {ID: "alias/p", Targets: tg, ContextWindow: intp(-3)}}); err == nil {
		t.Error("a negative window was accepted")
	}
	if read(t, path) != before {
		t.Error("a refused call changed the file")
	}
}

// TestRenameAliasMovesTheOverrideToTheNewAlias pins deferred item (a) of PR 1's
// review: renaming an alias that holds a context_window gives the new alias the
// key, leaves the redirect without one (a redirect with the key reads as
// malformed, so the real run used to fail closed while the dry run said it
// worked), makes the dry run (CheckRename) and the real run agree, and keeps the
// redirect's window what it was (it carries the new alias's override).
func TestRenameAliasMovesTheOverrideToTheNewAlias(t *testing.T) {
	path := scratchRegistry(t, aliasRegistry+`
[[aliases]]
id = "alias/old"
targets = [{ model = "openrouter/big", order = 1 }]
context_window = 500000
`)
	cfg := loadCfg(t)
	oldA, _ := cfg.AliasByID("alias/old")
	before, _ := windows.Alias(cfg, oldA)
	if before.Tokens != 500000 {
		t.Fatalf("before = %+v", before)
	}
	after, nw, err := CheckRename(cfg, RenameRequest{Old: "alias/old", New: "alias/new"})
	if err != nil {
		t.Fatal(err)
	}
	if nw.ContextWindow != 500000 {
		t.Errorf("the dry run's new alias lost the override: %+v", nw)
	}
	redirect, _ := after.AliasByID("alias/old")
	if w, _ := windows.Alias(after, redirect); w != before {
		t.Errorf("dry run: redirect window = %+v, want %+v", w, before)
	}
	if err := RenameAlias(RenameRequest{Old: "alias/old", New: "alias/new"}); err != nil {
		t.Fatalf("the real run: %v", err)
	}
	got := read(t, path)
	if want := "[[aliases]]\nid = \"alias/old\"\nredirect_to = \"alias/new\"\n"; !strings.Contains(got, want) {
		t.Errorf("the redirect row holds more than redirect_to:\n%s", got)
	}
	if n := strings.Count(got, "context_window = 500000"); n != 1 {
		t.Errorf("want the key once (on alias/new), got %d:\n%s", n, got)
	}
	cfg = loadCfg(t)
	na, _ := cfg.AliasByID("alias/new")
	ra, _ := cfg.AliasByID("alias/old")
	if na.Malformed != "" || na.ContextWindow != 500000 || ra.Malformed != "" || ra.ContextWindow != 0 {
		t.Errorf("new = %+v, old = %+v", na, ra)
	}
	if w, _ := windows.Alias(cfg, ra); w != before {
		t.Errorf("redirect window after the rename = %+v, want %+v", w, before)
	}
}

// TestAliasViewsCarryTheWindowSource pins the listing's provenance: an alias
// with its own override reads set, one over stated windows derived, one over a
// target stating none default, and a redirect carries its target alias's
// source; an alias whose window is unknown (a missing target) has none. The
// list marks a default with a * from this field, so a wrong source would
// present a guess as a stated window.
func TestAliasViewsCarryTheWindowSource(t *testing.T) {
	scratchRegistry(t, aliasRegistry+`
[[aliases]]
id = "alias/own"
targets = [{ model = "openrouter/big" }]
context_window = 500000

[[aliases]]
id = "alias/old"
redirect_to = "alias/own"

[[aliases]]
id = "alias/derived"
targets = [{ model = "openrouter/big" }, { model = "openrouter/small" }]

[[aliases]]
id = "alias/guess"
targets = [{ model = "openrouter/unknown" }]

[[aliases]]
id = "alias/gone"
targets = [{ model = "openrouter/missing" }]
`)
	got := map[string]windows.Source{}
	ctx := map[string]int{}
	for _, v := range AliasViews(loadCfg(t)) {
		got[v.ID], ctx[v.ID] = v.ContextSource, v.Context
	}
	want := map[string]windows.Source{
		"alias/own": windows.SourceSet, "alias/old": windows.SourceSet, "alias/derived": windows.SourceDerived,
		"alias/guess": windows.SourceDefault, "alias/gone": "",
	}
	for id, src := range want {
		if got[id] != src {
			t.Errorf("%s source = %q, want %q (window %d)", id, got[id], src, ctx[id])
		}
	}
	if m := WindowMarked(262144, windows.SourceDefault); m != "262144*" {
		t.Errorf("WindowMarked(default) = %q", m)
	}
	if m := WindowMarked(262144, windows.SourceDerived) + WindowMarked(0, windows.SourceDefault); m != "262144-" {
		t.Errorf("WindowMarked(stated, none) = %q, want no marker", m)
	}
}

// TestApplyAliasesMalformedWindowNamesTheRepair pins the message when a
// hand-written malformed context_window freezes an alias and the request
// names no window: the rewrite of the targets keeps the bad key, so the
// refusal must name the way out (a window in the file or `alias set <alias>
// --context-window N`, 0 removing it), not only a hand edit or `alias rm`. A
// request that names a window repairs it.
func TestApplyAliasesMalformedWindowNamesTheRepair(t *testing.T) {
	scratchRegistry(t, aliasRegistry+`
[[aliases]]
id = "alias/m"
targets = [{ model = "openrouter/big" }]
context_window = -5
`)
	tg := targets("openrouter/small", 1)
	_, err := SetAliases([]AliasRequest{{ID: "alias/m", Targets: tg}})
	if err == nil || !strings.Contains(err.Error(), "--context-window N") || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("err = %v, want one naming --context-window N", err)
	}
	if _, err := PlanAliases([]AliasRequest{{ID: "alias/m", Targets: tg}}); err == nil || !strings.Contains(err.Error(), "--context-window N") {
		t.Fatalf("plan err = %v", err)
	}
	changed, err := SetAliases([]AliasRequest{{ID: "alias/m", Targets: tg, ContextWindow: intp(300000)}})
	if err != nil || !slices.Equal(changed, []string{"alias/m"}) {
		t.Fatalf("with a window: %v, %v", changed, err)
	}
	if a, _ := loadCfg(t).AliasByID("alias/m"); a.Malformed != "" || a.ContextWindow != 300000 {
		t.Errorf("not repaired: %+v", a)
	}
}

// TestSetAliasRefusesAFaultItCannotRewrite pins SetAlias's post-write check:
// a fault outside the targets (an unknown key here) survives their rewrite,
// so the set is refused in the writer's own words, naming the hand edit or the
// remove command, and the file is unchanged, instead of reporting an alias
// set that is still frozen.
func TestSetAliasRefusesAFaultItCannotRewrite(t *testing.T) {
	path := scratchRegistry(t, aliasRegistry+`
[[aliases]]
id = "alias/p"
targets = [{ model = "openrouter/big" }]
priority = 1
`)
	before := read(t, path)
	_, err := SetAlias(AliasRequest{ID: "alias/p", Targets: targets("openrouter/big", 1)})
	if err == nil || !strings.Contains(err.Error(), "malformed outside its targets") || !strings.Contains(err.Error(), "by hand") {
		t.Fatalf("err = %v", err)
	}
	if read(t, path) != before {
		t.Fatal("a refused set changed the registry")
	}
}

// TestSetAliasKeepTargetsReadsTheTargetsUnderTheLock pins the window-only set
// at the writer (#779): a KeepTargets request carries stale targets from the
// caller's read, and SetAlias resolves the stored ones again inside the write,
// so a target change made in between is kept and only the window is written;
// PlanAliases says the same over a copy; an alias that is missing, a redirect
// and one malformed outside its window are refused with nothing written.
func TestSetAliasKeepTargetsReadsTheTargetsUnderTheLock(t *testing.T) {
	path := scratchRegistry(t, aliasRegistry)
	if _, err := SetAlias(AliasRequest{ID: "alias/a", Targets: targets("openrouter/big", 1)}); err != nil {
		t.Fatal(err)
	}
	stale := AliasRequest{ID: "alias/a", Targets: targets("openrouter/big", 1), ContextWindow: intp(400000), KeepTargets: true}
	// Another program re-points the alias after the caller read it.
	if _, err := SetAlias(AliasRequest{ID: "alias/a", Targets: targets("openrouter/small", 1)}); err != nil {
		t.Fatal(err)
	}
	changed, err := PlanAliases([]AliasRequest{stale})
	if err != nil || len(changed) != 1 || changed[0] != "alias/a" {
		t.Fatalf("plan: %v %v", changed, err)
	}
	before, _ := os.ReadFile(path)
	if ok, err := SetAlias(stale); err != nil || !ok {
		t.Fatalf("set: %v %v", ok, err)
	}
	a, _ := loadCfg(t).AliasByID("alias/a")
	if a.ContextWindow != 400000 || len(a.Targets) != 1 || a.Targets[0].Model != "openrouter/small" {
		t.Fatalf("alias = %+v, want the window written over the targets the file held", a)
	}
	after, _ := os.ReadFile(path)
	if string(before) == string(after) {
		t.Fatal("nothing written")
	}
	for name, req := range map[string]AliasRequest{
		"missing": {ID: "alias/none", ContextWindow: intp(5000), KeepTargets: true},
	} {
		if _, err := SetAlias(req); err == nil || !strings.Contains(err.Error(), "does not exist") {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := PlanAliases([]AliasRequest{req}); err == nil || !strings.Contains(err.Error(), "does not exist") {
			t.Errorf("%s plan: %v", name, err)
		}
	}
	if now, _ := os.ReadFile(path); string(now) != string(after) {
		t.Fatal("a refused request wrote the registry")
	}
}

// TestKeepStoredTargetsRefusesASecondFault pins that an alias whose
// context_window is malformed is accepted only when that is its one fault: a
// target field readAlias would normalise (an unreadable order here) is named
// in Malformed first, so the stored targets are not kept and rewritten, and
// the file is unchanged.
func TestKeepStoredTargetsRefusesASecondFault(t *testing.T) {
	path := scratchRegistry(t, aliasRegistry+`
[[aliases]]
id = "alias/w"
context_window = "big"
targets = [{ model = "openrouter/big" }, { model = "openrouter/small" }]

[[aliases]]
id = "alias/v"
context_window = "big"
targets = [{ model = "openrouter/big", order = "first" }, { model = "openrouter/small", order = 1 }]
`)
	before := read(t, path)
	// The window is the only fault: the window-only set repairs it.
	if _, err := KeepStoredTargets(loadCfg(t), AliasRequest{ID: "alias/w", ContextWindow: intp(200000), KeepTargets: true}); err != nil {
		t.Fatalf("window-only fault refused: %v", err)
	}
	req := AliasRequest{ID: "alias/v", ContextWindow: intp(200000), KeepTargets: true}
	if _, err := KeepStoredTargets(loadCfg(t), req); err == nil || !strings.Contains(err.Error(), "targets[0].order") {
		t.Fatalf("err = %v, want the target fault named", err)
	}
	if _, err := SetAlias(req); err == nil || !strings.Contains(err.Error(), "targets[0].order") {
		t.Fatalf("set err = %v, want the target fault named", err)
	}
	if read(t, path) != before {
		t.Fatal("a refused set changed the registry")
	}
}

// TestKeepStoredTargetsNamesTheRemedyThatCanWork pins the window-only set's
// refusal over an alias malformed beyond its window: a fault in the targets
// says to restate them with --target (that repairs it), a fault elsewhere in
// the alias table (an unknown key, a non-string notes) says to edit it by hand
// or run alias rm, since restating the targets would pass this check and then
// be refused for the same fault.
func TestKeepStoredTargetsNamesTheRemedyThatCanWork(t *testing.T) {
	scratchRegistry(t, aliasRegistry+`
[[aliases]]
id = "alias/t"
targets = [{ model = "openrouter/big", order = "first" }]

[[aliases]]
id = "alias/k"
targets = [{ model = "openrouter/big" }]
priority = 3

[[aliases]]
id = "alias/n"
targets = [{ model = "openrouter/big" }]
notes = 5
`)
	cfg := loadCfg(t)
	_, err := KeepStoredTargets(cfg, AliasRequest{ID: "alias/t", ContextWindow: intp(200000), KeepTargets: true})
	if err == nil || !strings.Contains(err.Error(), "restate them with --target") {
		t.Errorf("target fault: err = %v, want the --target remedy", err)
	}
	for _, id := range []string{"alias/k", "alias/n"} {
		_, err := KeepStoredTargets(cfg, AliasRequest{ID: id, ContextWindow: intp(200000), KeepTargets: true})
		if err == nil || strings.Contains(err.Error(), "restate them") || !strings.Contains(err.Error(), "by hand") || !strings.Contains(err.Error(), "alias rm "+id) {
			t.Errorf("%s: err = %v, want the by-hand and alias rm remedy, not --target", id, err)
		}
	}
}

// TestSetAliasWindowOnlyDoesNotRewriteTheTargets pins at the writer that a
// KeepTargets request writes the window and leaves the targets array as the
// file spells it (omitted orders stay omitted), and that PlanAliasesAs says
// so: an alias already holding the window is no change.
func TestSetAliasWindowOnlyDoesNotRewriteTheTargets(t *testing.T) {
	path := scratchRegistry(t, aliasRegistry+`
[[aliases]]
id = "alias/o"
targets = [{ model = "openrouter/big" }, { model = "openrouter/small" }]
`)
	req := AliasRequest{ID: "alias/o", ContextWindow: intp(500000), KeepTargets: true}
	if changed, err := PlanAliasesAs([]AliasRequest{req}, "set"); err != nil || !slices.Equal(changed, []string{"alias/o"}) {
		t.Fatalf("plan before = %v, %v", changed, err)
	}
	if changed, err := SetAlias(req); err != nil || !changed {
		t.Fatalf("set = %v, %v", changed, err)
	}
	if strings.Contains(read(t, path), "order") {
		t.Fatalf("the targets were rewritten with orders:\n%s", read(t, path))
	}
	if changed, err := PlanAliasesAs([]AliasRequest{req}, "set"); err != nil || len(changed) != 0 {
		t.Fatalf("plan after = %v, %v, want no change", changed, err)
	}
	if changed, err := SetAlias(req); err != nil || changed {
		t.Fatalf("repeat set = %v, %v, want no change", changed, err)
	}
}
