package modeladmin

import (
	"slices"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
)

// syncRegistry is aliasRegistry plus a claude-subscription provider with one
// model, five plain models, and two aliases: alias/claude-opus (the
// subscription model, then a local and a cloud target) and alias/open-pro (a
// group of two local targets, then a cloud one). The Claude subscription
// provider is declared as the registry sample does: client-login, no base_url.
const syncRegistry = aliasRegistry + `
[[providers]]
id = "claude-subscription"
name = "Claude subscription"
location = "cloud"
protocols = ["anthropic"]

[providers.auth]
type = "client-login"

[[models]]
id = "claude-opus-5-5"
family = "claude"
provider_id = "claude-subscription"
model_name = "claude-opus-5-5"
tags = []
context_window = 1000000

[[models]]
id = "ollama/a"
family = "f"
provider_id = "ollama"
model_name = "a"
tags = []

[[models]]
id = "ollama/b"
family = "f"
provider_id = "ollama"
model_name = "b"
tags = []

[[models]]
id = "ollama/c"
family = "f"
provider_id = "ollama"
model_name = "c"
tags = []

[[models]]
id = "openrouter/x"
family = "f"
provider_id = "openrouter"
model_name = "org/x"
tags = []

[[models]]
id = "openrouter/y"
family = "f"
provider_id = "openrouter"
model_name = "org/y"
tags = []

[[aliases]]
id = "alias/claude-opus"
targets = [
    { model = "claude-opus-5-5", order = 1 },
    { model = "ollama/a", order = 2 },
    { model = "openrouter/x", order = 3 },
]

[[aliases]]
id = "alias/open-pro"
targets = [
    { model = "ollama/b", order = 1 },
    { model = "ollama/c", order = 1 },
    { model = "openrouter/y", order = 2 },
]
`

// syncKinds is a diff's lines as "Kind:model" strings, for one comparison.
func syncKinds(d SyncDiff) []string {
	names := map[SyncKind]string{SyncSame: "same", SyncKept: "kept", SyncRemoved: "removed", SyncAdded: "added", SyncMoved: "moved"}
	var out []string
	for _, l := range d.Lines {
		out = append(out, names[l.Kind]+":"+l.Model)
	}
	return out
}

// TestSyncPlanKeepsFirstGroupAndAppendsSourceShifted pins the sync rule on the
// motivating case: the destination keeps its subscription group, the source's
// groups follow it renumbered after it (a group of two stays a group), and the
// destination's own later targets are removed. The lines run kept, added in
// new-list order, then removed in old order, and a request carries the
// resolved list as Approved and leaves the window out.
func TestSyncPlanKeepsFirstGroupAndAppendsSourceShifted(t *testing.T) {
	scratchRegistry(t, syncRegistry)
	cfg := loadCfg(t)
	req, diff, err := SyncPlan(cfg, "alias/claude-opus", "alias/open-pro")
	if err != nil {
		t.Fatal(err)
	}
	want := targets("claude-opus-5-5", 1, "ollama/b", 2, "ollama/c", 2, "openrouter/y", 3)
	resolved, err := ResolveRequest(cfg, req)
	if err != nil || !slices.Equal(resolved.Targets, want) {
		t.Fatalf("resolved = %v, %v; want %v", resolved.Targets, err, want)
	}
	if !slices.Equal(req.Approved, want) {
		t.Errorf("Approved = %v, want %v", req.Approved, want)
	}
	if req.ID != "alias/claude-opus" || req.Edit == nil || req.ContextWindow != nil || req.KeepTargets {
		t.Errorf("request = %+v", req)
	}
	kinds := []string{"kept:claude-opus-5-5", "added:ollama/b", "added:ollama/c", "added:openrouter/y", "removed:ollama/a", "removed:openrouter/x"}
	if got := syncKinds(diff); !slices.Equal(got, kinds) {
		t.Errorf("lines = %v, want %v", got, kinds)
	}
	if !diff.Changed || len(diff.Notes) != 0 {
		t.Errorf("Changed = %v, Notes = %v", diff.Changed, diff.Notes)
	}
}

// TestSyncFromOrdering pins the renumbering: the kept group is the
// destination's lowest-order group whole (any order, several models), the
// source's groups are compressed to consecutive orders after it (a source gap
// does not survive and a group skipped in full leaves no gap), and a source
// target already in the kept group is skipped. SyncFrom is called directly,
// over an in-memory config, as the writer calls it. An unsorted source and
// lists with omitted orders (read as their positions) are among the cases, so
// the purity check also sees inputs the edit has to sort or fill: an edit that
// sorted or filled them in place would change the caller's lists, which the
// writer may hand it again (it runs up to three times).
func TestSyncFromOrdering(t *testing.T) {
	for name, tc := range map[string]struct {
		cur, src []config.AliasTarget
		want     []config.AliasTarget
	}{
		"gapped source":       {targets("k", 1), targets("a", 1, "b", 3), targets("k", 1, "a", 2, "b", 3)},
		"multi-model kept":    {targets("p", 1, "q", 1), targets("a", 1, "b", 2), targets("p", 1, "q", 1, "a", 2, "b", 3)},
		"kept order not 1":    {targets("x", 2, "y", 5), targets("a", 1), targets("x", 2, "a", 3)},
		"whole group skipped": {targets("k", 1), targets("k", 1, "a", 2, "b", 3), targets("k", 1, "a", 2, "b", 3)},
		"partly skipped":      {targets("k", 1), targets("k", 1, "a", 1, "b", 2), targets("k", 1, "a", 2, "b", 3)},
		"kept after others":   {targets("z", 4, "k", 1, "w", 2), targets("a", 7), targets("k", 1, "a", 2)},
		"unsorted source":     {targets("k", 1), targets("b", 3, "a", 1, "c", 3), targets("k", 1, "a", 2, "b", 3, "c", 3)},
		"cur omits orders":    {targets("k", 0, "m", 0), targets("a", 1), targets("k", 1, "a", 2)},
		"source omits orders": {targets("k", 1), targets("b", 0, "a", 0), targets("k", 1, "b", 2, "a", 3)},
	} {
		cfg := &config.Config{Aliases: []config.Alias{{ID: "alias/src", Targets: tc.src}}}
		curBefore, srcBefore := slices.Clone(tc.cur), slices.Clone(tc.src)
		got, err := SyncFrom("alias/src")(cfg, "alias/dest", tc.cur)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
		if !slices.Equal(tc.cur, curBefore) || !slices.Equal(tc.src, srcBefore) {
			t.Errorf("%s: cur or the source was changed", name)
		}
	}
}

// TestSyncFromRefusals pins the edit's own errors: each names the alias it is
// about, and an alias with nothing to keep is not synced to the source's list
// alone.
func TestSyncFromRefusals(t *testing.T) {
	cfg := &config.Config{Aliases: []config.Alias{
		{ID: "alias/ok", Targets: targets("a", 1)},
		{ID: "alias/redir", RedirectTo: "alias/ok"},
		{ID: "alias/bad", Targets: targets("a", 1), Malformed: "unknown key"},
		{ID: "alias/empty"},
	}}
	for _, tc := range []struct{ src, cur, want string }{
		{"alias/nope", "k", "alias alias/nope cannot be a sync source: it does not exist"},
		{"alias/redir", "k", "alias alias/redir cannot be a sync source: it is a redirect to alias/ok"},
		{"alias/bad", "k", "alias alias/bad cannot be a sync source: it is malformed (unknown key)"},
		{"alias/empty", "k", "alias alias/empty cannot be a sync source: it has no targets"},
		{"alias/ok", "", "alias alias/dest has no first group to keep"},
	} {
		var cur []config.AliasTarget
		if tc.cur != "" {
			cur = targets(tc.cur, 1)
		}
		if _, err := SyncFrom(tc.src)(cfg, "alias/dest", cur); err == nil || err.Error() != tc.want {
			t.Errorf("src %s: err = %v, want %q", tc.src, err, tc.want)
		}
	}
}

// TestSyncPlanSkipsSourceTargetsAlreadyKept pins that a source target that is
// also in the destination's kept group is not added a second time: the plan
// passes CheckAlias (a duplicate would be refused) and the model has one line,
// of kind kept.
func TestSyncPlanSkipsSourceTargetsAlreadyKept(t *testing.T) {
	scratchRegistry(t, syncRegistry+`
[[aliases]]
id = "alias/src"
targets = [
    { model = "claude-opus-5-5", order = 1 },
    { model = "ollama/b", order = 2 },
]
`)
	req, diff, err := SyncPlan(loadCfg(t), "alias/claude-opus", "alias/src")
	if err != nil {
		t.Fatal(err)
	}
	if want := targets("claude-opus-5-5", 1, "ollama/b", 2); !slices.Equal(req.Approved, want) {
		t.Errorf("Approved = %v, want %v", req.Approved, want)
	}
	want := []string{"kept:claude-opus-5-5", "added:ollama/b", "removed:ollama/a", "removed:openrouter/x"}
	if got := syncKinds(diff); !slices.Equal(got, want) {
		t.Errorf("lines = %v, want %v", got, want)
	}
}

// TestSyncPlanSameAndMovedAgainstDestinationOrder pins that a line's kind is
// decided against the destination's old list: c is in both at order 2 (same),
// y is in both but was at 3 and is now at 2 (moved, with its old order), b is
// new and a is gone.
func TestSyncPlanSameAndMovedAgainstDestinationOrder(t *testing.T) {
	scratchRegistry(t, syncRegistry+`
[[aliases]]
id = "alias/dest"
targets = [
    { model = "claude-opus-5-5", order = 1 },
    { model = "ollama/c", order = 2 },
    { model = "openrouter/y", order = 3 },
    { model = "ollama/a", order = 4 },
]

[[aliases]]
id = "alias/src"
targets = [
    { model = "ollama/c", order = 1 },
    { model = "openrouter/y", order = 1 },
    { model = "ollama/b", order = 2 },
]
`)
	req, diff, err := SyncPlan(loadCfg(t), "alias/dest", "alias/src")
	if err != nil {
		t.Fatal(err)
	}
	if want := targets("claude-opus-5-5", 1, "ollama/c", 2, "openrouter/y", 2, "ollama/b", 3); !slices.Equal(req.Approved, want) {
		t.Errorf("Approved = %v, want %v", req.Approved, want)
	}
	want := []SyncLine{
		{Kind: SyncKept, Model: "claude-opus-5-5", Order: 1},
		{Kind: SyncSame, Model: "ollama/c", Order: 2},
		{Kind: SyncMoved, Model: "openrouter/y", Order: 2, WasOrder: 3},
		{Kind: SyncAdded, Model: "ollama/b", Order: 3},
		{Kind: SyncRemoved, Model: "ollama/a", Order: 4},
	}
	if !slices.Equal(diff.Lines, want) {
		t.Errorf("lines = %+v, want %+v", diff.Lines, want)
	}
}

// TestSyncPlanNoteWithoutSubscriptionModel pins the note: a sync whose kept
// group holds no Claude subscription model (here an ollama one) says so, so a
// person syncing the wrong alias sees it before approving, and a sync that
// keeps a subscription model has no note.
func TestSyncPlanNoteWithoutSubscriptionModel(t *testing.T) {
	scratchRegistry(t, syncRegistry+`
[[aliases]]
id = "alias/local"
targets = [
    { model = "ollama/a", order = 1 },
]
`)
	cfg := loadCfg(t)
	_, diff, err := SyncPlan(cfg, "alias/local", "alias/open-pro")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"nothing is kept from a Claude subscription model"}; !slices.Equal(diff.Notes, want) {
		t.Errorf("Notes = %v, want %v", diff.Notes, want)
	}
	if _, diff, err = SyncPlan(cfg, "alias/claude-opus", "alias/open-pro"); err != nil || len(diff.Notes) != 0 {
		t.Errorf("subscription kept: Notes = %v, err = %v", diff.Notes, err)
	}
}

// TestSyncPlanNoChangeWhenAlreadySynced pins Changed: a destination that
// already holds what the sync would give it is reported unchanged, so the tab
// can say so instead of offering an empty write, and the lines are all kept
// or same.
func TestSyncPlanNoChangeWhenAlreadySynced(t *testing.T) {
	scratchRegistry(t, syncRegistry+`
[[aliases]]
id = "alias/done"
targets = [
    { model = "claude-opus-5-5", order = 1 },
    { model = "ollama/b", order = 2 },
    { model = "ollama/c", order = 2 },
    { model = "openrouter/y", order = 3 },
]
`)
	_, diff, err := SyncPlan(loadCfg(t), "alias/done", "alias/open-pro")
	if err != nil {
		t.Fatal(err)
	}
	if diff.Changed {
		t.Errorf("Changed = true: %+v", diff.Lines)
	}
	want := []string{"kept:claude-opus-5-5", "same:ollama/b", "same:ollama/c", "same:openrouter/y"}
	if got := syncKinds(diff); !slices.Equal(got, want) {
		t.Errorf("lines = %v, want %v", got, want)
	}
}

// TestSyncPlanRunsCheckAlias pins that the plan is judged by the registry's
// rules before anything is shown: two local targets of one Exclusive family
// (mtplx) in one alias are refused with CheckAlias's error and no diff.
func TestSyncPlanRunsCheckAlias(t *testing.T) {
	scratchRegistry(t, syncRegistry+`
[[aliases]]
id = "alias/two-local"
targets = [
    { model = "mtplx/m1", order = 1 },
    { model = "mtplx/m2", order = 1 },
]
`)
	cfg := loadCfg(t)
	req, diff, err := SyncPlan(cfg, "alias/claude-opus", "alias/two-local")
	if err == nil || !strings.Contains(err.Error(), "both served by the mtplx family") {
		t.Fatalf("err = %v", err)
	}
	if diff.Lines != nil || diff.Notes != nil || diff.Changed || req.ID != "" {
		t.Errorf("a refused plan returned %+v, %+v", req, diff)
	}
}

// TestSyncPlanRefusals pins the planner's refusals, worded for the tab (no
// flag is named): the same alias as both ends, a source that is a redirect or
// holds no targets, a destination that is missing or a redirect, and a
// destination with any malformed text, which is told to open the alias with
// enter to repair it.
func TestSyncPlanRefusals(t *testing.T) {
	scratchRegistry(t, syncRegistry+`
[[aliases]]
id = "alias/redir"
redirect_to = "alias/open-pro"

[[aliases]]
id = "alias/bad"
notes = 5
targets = [
    { model = "ollama/a", order = 1 },
]
`)
	cfg := loadCfg(t)
	if a, _ := cfg.AliasByID("alias/bad"); a.Malformed == "" {
		t.Fatal("the malformed fixture reads as sound")
	}
	for name, tc := range map[string]struct{ dest, src, want string }{
		"same":          {"alias/open-pro", "alias/open-pro", "cannot be synced from itself"},
		"source redir":  {"alias/claude-opus", "alias/redir", "cannot be a sync source: it is a redirect"},
		"missing":       {"alias/claude-opus", "alias/nope", "cannot be a sync source: it does not exist"},
		"dest missing":  {"alias/nope", "alias/open-pro", "alias alias/nope does not exist"},
		"dest redirect": {"alias/redir", "alias/claude-opus", "is a redirect to alias/open-pro"},
		"dest bad":      {"alias/bad", "alias/open-pro", "open it with enter to repair"},
	} {
		req, diff, err := SyncPlan(cfg, tc.dest, tc.src)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		} else if strings.Contains(err.Error(), "--") {
			t.Errorf("%s: the refusal names a flag: %v", name, err)
		}
		if req.ID != "" || diff.Lines != nil {
			t.Errorf("%s: a refused plan returned %+v, %+v", name, req, diff)
		}
	}
	// A source without targets: a table that reads with none is malformed, so
	// it is refused as a source all the same.
	scratchRegistry(t, syncRegistry+`
[[aliases]]
id = "alias/none"
targets = []
`)
	if _, _, err := SyncPlan(loadCfg(t), "alias/claude-opus", "alias/none"); err == nil || !strings.Contains(err.Error(), "cannot be a sync source") {
		t.Errorf("source with no targets: err = %v", err)
	}
}

// TestSyncPlanKeepsDestinationWindow pins that a sync leaves the destination's
// own context_window alone ("left out keeps"): the plan names no window, so
// after the write the override is still 500000 and the targets are the
// synced ones.
func TestSyncPlanKeepsDestinationWindow(t *testing.T) {
	scratchRegistry(t, syncRegistry+`
[[aliases]]
id = "alias/win"
context_window = 500000
targets = [
    { model = "claude-opus-5-5", order = 1 },
    { model = "ollama/a", order = 2 },
]
`)
	req, _, err := SyncPlan(loadCfg(t), "alias/win", "alias/open-pro")
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := SetAlias(req); err != nil || !changed {
		t.Fatalf("SetAlias = %v, %v", changed, err)
	}
	a, _ := loadCfg(t).AliasByID("alias/win")
	if a.ContextWindow != 500000 {
		t.Errorf("ContextWindow = %d, want 500000", a.ContextWindow)
	}
	if want := targets("claude-opus-5-5", 1, "ollama/b", 2, "ollama/c", 2, "openrouter/y", 3); !slices.Equal(a.Targets, want) {
		t.Errorf("targets = %v, want %v", a.Targets, want)
	}
}

// TestSyncPlanApprovedGuardsTheLock pins that the diff a person approved
// binds the write: the source changes in the registry after the plan was made,
// so the list under the lock differs from the approved one, SetAlias refuses
// and the registry is as it was.
func TestSyncPlanApprovedGuardsTheLock(t *testing.T) {
	path := scratchRegistry(t, syncRegistry)
	req, _, err := SyncPlan(loadCfg(t), "alias/claude-opus", "alias/open-pro")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SetAlias(AliasRequest{ID: "alias/open-pro", Targets: targets("ollama/b", 1)}); err != nil {
		t.Fatal(err)
	}
	before := read(t, path)
	if _, err := SetAlias(req); err == nil || !strings.Contains(err.Error(), "changed since the diff was made") {
		t.Fatalf("SetAlias = %v", err)
	}
	if read(t, path) != before {
		t.Error("the registry changed")
	}
}

// TestSyncSourcesAndSuggestion pins the source list (other aliases that are
// neither redirects nor malformed and hold a target, in file order) and the
// suggestion (open-pro for a fable or opus destination, open-flash for sonnet
// or haiku, only when that alias is a listed source).
func TestSyncSourcesAndSuggestion(t *testing.T) {
	scratchRegistry(t, syncRegistry+`
[[aliases]]
id = "alias/redir"
redirect_to = "alias/open-pro"

[[aliases]]
id = "alias/bad"
notes = 5
targets = [
    { model = "ollama/a", order = 1 },
]

[[aliases]]
id = "alias/open-flash"
targets = [
    { model = "ollama/a", order = 1 },
]
`)
	cfg := loadCfg(t)
	got := SyncSources(cfg, "alias/claude-opus")
	if want := []string{"alias/open-pro", "alias/open-flash"}; !slices.Equal(got, want) {
		t.Errorf("sources = %v, want %v", got, want)
	}
	if got, want := SyncSources(cfg, "alias/open-pro"), []string{"alias/claude-opus", "alias/open-flash"}; !slices.Equal(got, want) {
		t.Errorf("sources of open-pro = %v, want %v", got, want)
	}
	all := []string{"alias/open-pro", "alias/open-flash"}
	for dest, want := range map[string]string{
		"alias/claude-opus":   "alias/open-pro",
		"alias/claude-fable":  "alias/open-pro",
		"alias/claude-sonnet": "alias/open-flash",
		"alias/claude-haiku":  "alias/open-flash",
		"alias/other":         "",
	} {
		if got := SuggestSyncSource(dest, all); got != want {
			t.Errorf("%s: suggestion = %q, want %q", dest, got, want)
		}
	}
	if got := SuggestSyncSource("alias/claude-opus", []string{"alias/open-flash"}); got != "" {
		t.Errorf("an unlisted suggestion was returned: %q", got)
	}
}

// TestSyncPlanApprovedFromGuardsTheDestinationTail pins that a sync's write is
// bound to the destination list the diff was made from, not only to the list
// it produces: another program adds a target to the destination's tail after
// the plan, which the sync would drop with the same result, so an Approved
// check alone lets it through and the target is lost with no "-" line ever
// shown. SetAlias refuses and the registry keeps that program's change.
func TestSyncPlanApprovedFromGuardsTheDestinationTail(t *testing.T) {
	path := scratchRegistry(t, syncRegistry)
	req, _, err := SyncPlan(loadCfg(t), "alias/claude-opus", "alias/open-pro")
	if err != nil {
		t.Fatal(err)
	}
	if want := targets("claude-opus-5-5", 1, "ollama/a", 2, "openrouter/x", 3); !slices.Equal(req.ApprovedFrom, want) {
		t.Errorf("ApprovedFrom = %v, want %v", req.ApprovedFrom, want)
	}
	tail := targets("claude-opus-5-5", 1, "ollama/a", 2, "openrouter/x", 3, "openrouter/big", 4)
	if _, err := SetAlias(AliasRequest{ID: "alias/claude-opus", Targets: tail}); err != nil {
		t.Fatal(err)
	}
	before := read(t, path)
	want := "alias alias/claude-opus changed since the diff was made; nothing was changed"
	if _, err := SetAlias(req); err == nil || err.Error() != want {
		t.Fatalf("SetAlias = %v, want %q", err, want)
	}
	if read(t, path) != before {
		t.Error("the registry changed")
	}
}
