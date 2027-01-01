package modeladmin

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ohanaverse/wt/internal/config"
)

// editRegistry is aliasRegistry plus two aliases: alias/pair holds big and
// small (big stored without an order key, so the reader fills its position)
// and alias/main holds big alone. openrouter/unknown and openrouter/spare are
// in no alias.
const editRegistry = aliasRegistry + `
[[models]]
id = "openrouter/spare"
family = "f"
provider_id = "openrouter"
model_name = "org/spare"
tags = []

[[aliases]]
id = "alias/pair"
targets = [
    { model = "openrouter/big" },
    { model = "openrouter/small", order = 2 },
]

[[aliases]]
id = "alias/main"
targets = [
    { model = "openrouter/big", order = 1 },
]
`

// appendUnknown is an AliasEdit that adds openrouter/unknown at order 3 to
// whatever the alias holds when it runs, and records what it was given.
func appendUnknown(seenID *string, seenCur *[]config.AliasTarget) AliasEdit {
	return func(_ *config.Config, id string, cur []config.AliasTarget) ([]config.AliasTarget, error) {
		if seenID != nil {
			*seenID = id
		}
		if seenCur != nil {
			*seenCur = slices.Clone(cur)
		}
		return append(slices.Clone(cur), config.AliasTarget{Model: "openrouter/unknown", Order: 3}), nil
	}
}

// TestResolveRequestFillsTargetsAndKeepsTheEdit pins what ResolveRequest
// returns for an Edit request: a copy whose Targets are the edit's output and
// whose Edit is still set (the writer calls it again over its own document),
// the input untouched, and the edit handed the alias id and the stored targets
// with every omitted order filled with its position. A caller that planned
// from the copy and a writer that re-resolves must see the same shape.
func TestResolveRequestFillsTargetsAndKeepsTheEdit(t *testing.T) {
	scratchRegistry(t, editRegistry)
	var id string
	var cur []config.AliasTarget
	in := AliasRequest{ID: "alias/pair", Edit: appendUnknown(&id, &cur)}
	out, err := ResolveRequest(loadCfg(t), in)
	if err != nil {
		t.Fatal(err)
	}
	if out.Edit == nil {
		t.Error("the copy lost its Edit")
	}
	if want := targets("openrouter/big", 1, "openrouter/small", 2, "openrouter/unknown", 3); !slices.Equal(out.Targets, want) {
		t.Errorf("Targets = %v, want %v", out.Targets, want)
	}
	if in.Targets != nil {
		t.Errorf("the input was changed: Targets = %v", in.Targets)
	}
	if id != "alias/pair" {
		t.Errorf("the edit got id %q, want alias/pair", id)
	}
	if want := targets("openrouter/big", 1, "openrouter/small", 2); !slices.Equal(cur, want) {
		t.Errorf("the edit got cur %v, want %v (orders filled)", cur, want)
	}
}

// TestResolveRequestRefusesEditOnMissingOrRedirectAlias pins that an Edit
// stands on the stored targets as a window-only set does, so it refuses a
// missing alias and a redirect in KeepStoredTargets' words: an edit of
// targets that are not the alias's own would write another alias's list.
func TestResolveRequestRefusesEditOnMissingOrRedirectAlias(t *testing.T) {
	scratchRegistry(t, editRegistry+`
[[aliases]]
id = "alias/old"
redirect_to = "alias/main"
`)
	cfg := loadCfg(t)
	for _, id := range []string{"alias/nope", "alias/old"} {
		_, want := KeepStoredTargets(cfg, AliasRequest{ID: id})
		if want == nil {
			t.Fatalf("%s: KeepStoredTargets accepted it; the case proves nothing", id)
		}
		_, err := ResolveRequest(cfg, AliasRequest{ID: id, Edit: appendUnknown(nil, nil)})
		if err == nil || err.Error() != want.Error() {
			t.Errorf("%s: err = %v, want %v", id, err, want)
		}
	}
}

// TestResolveRequestRefusesKeepTargetsWithEdit pins that the two ways of
// taking targets from the store are exclusive: both set would leave it
// unclear which one the request means.
func TestResolveRequestRefusesKeepTargetsWithEdit(t *testing.T) {
	scratchRegistry(t, editRegistry)
	_, err := ResolveRequest(loadCfg(t), AliasRequest{ID: "alias/pair", KeepTargets: true, Edit: appendUnknown(nil, nil)})
	if err == nil || !strings.Contains(err.Error(), "KeepTargets and Edit are exclusive") {
		t.Fatalf("err = %v", err)
	}
}

// TestResolveRequestKeepTargetsAndPlainRequests pins the two cases that need
// no edit: KeepTargets is answered as KeepStoredTargets does, and a request
// with neither comes back unchanged.
func TestResolveRequestKeepTargetsAndPlainRequests(t *testing.T) {
	scratchRegistry(t, editRegistry)
	cfg := loadCfg(t)
	got, err := ResolveRequest(cfg, AliasRequest{ID: "alias/main", KeepTargets: true})
	want, _ := KeepStoredTargets(cfg, AliasRequest{ID: "alias/main", KeepTargets: true})
	if err != nil || !got.KeepTargets || !slices.Equal(got.Targets, want.Targets) {
		t.Errorf("KeepTargets: got %v, %v; want targets %v", got, err, want.Targets)
	}
	plain := AliasRequest{ID: "alias/main", Targets: targets("openrouter/small", 1)}
	got, err = ResolveRequest(cfg, plain)
	if err != nil || !slices.Equal(got.Targets, plain.Targets) || got.Edit != nil || got.KeepTargets {
		t.Errorf("plain: got %v, %v", got, err)
	}
}

// TestResolveRequestApprovedMismatch pins the approval re-check: an Approved
// list equal to the edit's result (by model and effective order) passes, and a
// list that differs in one target is refused, since what the person approved
// is no longer what the edit would write.
func TestResolveRequestApprovedMismatch(t *testing.T) {
	scratchRegistry(t, editRegistry)
	cfg := loadCfg(t)
	same := targets("openrouter/unknown", 3, "openrouter/big", 1, "openrouter/small", 2)
	if _, err := ResolveRequest(cfg, AliasRequest{ID: "alias/pair", Edit: appendUnknown(nil, nil), Approved: same}); err != nil {
		t.Errorf("an equal Approved was refused: %v", err)
	}
	other := targets("openrouter/big", 1, "openrouter/small", 2, "openrouter/spare", 3)
	_, err := ResolveRequest(cfg, AliasRequest{ID: "alias/pair", Edit: appendUnknown(nil, nil), Approved: other})
	want := "alias alias/pair changed since the diff was made; nothing was changed"
	if err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}

// TestSetAliasAppliesEditUnderTheLock pins that the edit runs over the
// document the writer holds: another program drops small after the request is
// built, and the write keeps that change and adds only the edit's target,
// never restoring small from the caller's earlier read.
func TestSetAliasAppliesEditUnderTheLock(t *testing.T) {
	scratchRegistry(t, editRegistry)
	req := AliasRequest{ID: "alias/pair", Edit: appendUnknown(nil, nil)}
	if _, err := SetAlias(AliasRequest{ID: "alias/pair", Targets: targets("openrouter/big", 1)}); err != nil {
		t.Fatal(err)
	}
	if changed, err := SetAlias(req); err != nil || !changed {
		t.Fatalf("SetAlias = %v, %v", changed, err)
	}
	a, _ := loadCfg(t).AliasByID("alias/pair")
	if want := targets("openrouter/big", 1, "openrouter/unknown", 3); !slices.Equal(a.Targets, want) {
		t.Fatalf("stored targets = %v, want %v", a.Targets, want)
	}
}

// TestSetAliasRefusesAnApprovedListTheLockDoesNotProduce pins that a person's
// approval binds the write: the list approved was computed before another
// program changed the alias, so the edit under the lock gives a different list
// and the write refuses and leaves the registry as it was.
func TestSetAliasRefusesAnApprovedListTheLockDoesNotProduce(t *testing.T) {
	path := scratchRegistry(t, editRegistry)
	edit := appendUnknown(nil, nil)
	approved, err := edit(nil, "alias/pair", targets("openrouter/big", 1, "openrouter/small", 2))
	if err != nil {
		t.Fatal(err)
	}
	req := AliasRequest{ID: "alias/pair", Edit: edit, Approved: approved}
	if _, err := SetAlias(AliasRequest{ID: "alias/pair", Targets: targets("openrouter/big", 1)}); err != nil {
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

// TestPlanAliasesUsesEdit pins that a dry run resolves an Edit request like
// the write does: it reports the alias as changed and writes nothing.
func TestPlanAliasesUsesEdit(t *testing.T) {
	path := scratchRegistry(t, editRegistry)
	before := read(t, path)
	changed, err := PlanAliases([]AliasRequest{{ID: "alias/pair", Edit: appendUnknown(nil, nil)}})
	if err != nil || !slices.Equal(changed, []string{"alias/pair"}) {
		t.Fatalf("PlanAliases = %v, %v", changed, err)
	}
	if read(t, path) != before {
		t.Error("the plan wrote the registry")
	}
}

// TestSetAliasNoOpEditWritesNothing pins that an Edit returning what the
// alias already holds changes nothing: alias/pair is stored with an omitted
// order on its first target, the edit hands back the filled list, and the
// write must report no change and leave the file's bytes alone (the tab says
// "no change" and skips the LiteLLM sync only if this is false).
func TestSetAliasNoOpEditWritesNothing(t *testing.T) {
	path := scratchRegistry(t, editRegistry)
	before := read(t, path)
	noop := func(_ *config.Config, _ string, cur []config.AliasTarget) ([]config.AliasTarget, error) {
		return cur, nil
	}
	changed, err := SetAlias(AliasRequest{ID: "alias/pair", Edit: noop})
	if err != nil || changed {
		t.Fatalf("SetAlias = %v, %v; want no change", changed, err)
	}
	if read(t, path) != before {
		t.Errorf("the file changed:\n%s", read(t, path))
	}
}

// TestSetAliasRestatedTargetsMatchTheDryRun pins that a plain request naming
// the targets the alias already holds is no change for the dry run and the
// write alike, and that with a new window only the window is written. Why: the
// dry run promises what the write does, and a rewrite that only adds order
// keys would print "set alias" and sync routes for nothing.
func TestSetAliasRestatedTargetsMatchTheDryRun(t *testing.T) {
	path := scratchRegistry(t, editRegistry)
	before := read(t, path)
	req := AliasRequest{ID: "alias/pair", Targets: []config.AliasTarget{
		{Model: "openrouter/big", Order: 1}, {Model: "openrouter/small", Order: 2},
	}}
	if planned, err := PlanAliasesAs([]AliasRequest{req}, "set"); err != nil || len(planned) != 0 {
		t.Fatalf("plan = %v, %v, want no change", planned, err)
	}
	if changed, err := SetAlias(req); err != nil || changed {
		t.Fatalf("SetAlias = %v, %v, want no change", changed, err)
	}
	if got := read(t, path); got != before {
		t.Errorf("the registry was rewritten:\n%s", got)
	}
	window := 1000
	req.ContextWindow = &window
	if planned, err := PlanAliasesAs([]AliasRequest{req}, "set"); err != nil || !slices.Equal(planned, []string{"alias/pair"}) {
		t.Fatalf("plan with a window = %v, %v", planned, err)
	}
	if changed, err := SetAlias(req); err != nil || !changed {
		t.Fatalf("SetAlias with a window = %v, %v", changed, err)
	}
	if got := read(t, path); !strings.Contains(got, "{ model = \"openrouter/big\" },") {
		t.Errorf("the targets were rewritten:\n%s", got)
	}
}

// TestSetAliasReorderAmongEqualOrdersIsWritten pins that `alias set` naming
// the held targets and orders in another list order writes the new list, and
// that its dry run says so, while `apply` leaves the file alone. Why: local
// targets that share an order start in list order, and `set` replaces the
// list, so "no change" would leave no way to reorder them.
func TestSetAliasReorderAmongEqualOrdersIsWritten(t *testing.T) {
	path := scratchRegistry(t, editRegistry)
	req := AliasRequest{ID: "alias/pair", Targets: []config.AliasTarget{
		{Model: "openrouter/big", Order: 1}, {Model: "openrouter/small", Order: 1},
	}}
	if changed, err := SetAlias(req); err != nil || !changed {
		t.Fatalf("SetAlias to one order = %v, %v", changed, err)
	}
	before := read(t, path)
	slices.Reverse(req.Targets)
	if planned, err := PlanAliases([]AliasRequest{req}); err != nil || len(planned) != 0 {
		t.Fatalf("apply plan = %v, %v, want no change", planned, err)
	}
	if planned, err := PlanAliasesAs([]AliasRequest{req}, "set"); err != nil || !slices.Equal(planned, []string{"alias/pair"}) {
		t.Fatalf("set plan = %v, %v, want the reorder", planned, err)
	}
	if got := read(t, path); got != before {
		t.Errorf("a dry run wrote:\n%s", got)
	}
	if changed, err := SetAlias(req); err != nil || !changed {
		t.Fatalf("SetAlias reordered = %v, %v, want a write", changed, err)
	}
	got := read(t, path)
	small, big := strings.Index(got, "model = \"openrouter/small\", order"), strings.Index(got, "model = \"openrouter/big\", order")
	if small < 0 || big < small {
		t.Errorf("the list was not reordered:\n%s", got)
	}
}

// TestSetAliasesNoOpEditKeepsTheTargetSpelling pins that SetAliases and the
// dry run of `alias set` share SetAlias's write step: an edit that hands back
// the targets the alias holds, in another list order, with a new window writes
// the window only, so the file's targets are not reordered by one writer and
// kept by the other.
func TestSetAliasesNoOpEditKeepsTheTargetSpelling(t *testing.T) {
	path := scratchRegistry(t, editRegistry)
	reversed := func(_ *config.Config, _ string, cur []config.AliasTarget) ([]config.AliasTarget, error) {
		out := slices.Clone(cur)
		slices.Reverse(out)
		return out, nil
	}
	window := 1000
	spelled := "{ model = \"openrouter/big\" },"
	changed, err := SetAliases([]AliasRequest{{ID: "alias/pair", Edit: reversed, ContextWindow: &window}})
	if err != nil || !slices.Equal(changed, []string{"alias/pair"}) {
		t.Fatalf("SetAliases = %v, %v", changed, err)
	}
	got := read(t, path)
	big, small := strings.Index(got, spelled), strings.Index(got, "openrouter/small\", order")
	if big < 0 || small < big {
		t.Errorf("the targets were rewritten:\n%s", got)
	}
}

// TestSetAliasEditKeepsTheSpellingOfUntouchedTargets pins that a real edit
// adds an order key only where the effective order needs one: big is stored
// without an order and stays so when small is dropped and unknown appended
// after it, while the new target gets its explicit order. The file otherwise
// gains an order key on every row an edit never touched.
func TestSetAliasEditKeepsTheSpellingOfUntouchedTargets(t *testing.T) {
	path := scratchRegistry(t, editRegistry)
	edit := func(_ *config.Config, _ string, cur []config.AliasTarget) ([]config.AliasTarget, error) {
		return []config.AliasTarget{cur[0], {Model: "openrouter/unknown", Order: 2}}, nil
	}
	if changed, err := SetAlias(AliasRequest{ID: "alias/pair", Edit: edit}); err != nil || !changed {
		t.Fatalf("SetAlias = %v, %v", changed, err)
	}
	want := "id = \"alias/pair\"\ntargets = [\n    { model = \"openrouter/big\" },\n    { model = \"openrouter/unknown\", order = 2 },\n]\n"
	if !strings.Contains(read(t, path), want) {
		t.Fatalf("registry lacks\n%s\nfile:\n%s", want, read(t, path))
	}
	a, _ := loadCfg(t).AliasByID("alias/pair")
	if !slices.Equal(effectiveTargets(a.Targets), targets("openrouter/big", 1, "openrouter/unknown", 2)) {
		t.Errorf("stored targets = %v", a.Targets)
	}
}

// resolveEdit runs edit over the stored alias id through ResolveRequest, the
// way the writer and the Aliases tab do, so the tests see the same filled
// orders the constructors are handed.
func resolveEdit(t *testing.T, cfg *config.Config, id string, edit AliasEdit) (AliasRequest, error) {
	t.Helper()
	return ResolveRequest(cfg, AliasRequest{ID: id, Edit: edit})
}

// TestAddTargetDefaultsToTheLastGroup pins that a target given with no order
// joins the highest order the alias holds (here small's 2), so a person who
// adds a model without thinking about orders gets a last-resort fallback,
// never a reshuffle of the existing groups.
func TestAddTargetDefaultsToTheLastGroup(t *testing.T) {
	scratchRegistry(t, editRegistry)
	got, err := resolveEdit(t, loadCfg(t), "alias/pair", AddTarget("openrouter/unknown"))
	if err != nil {
		t.Fatal(err)
	}
	want := targets("openrouter/big", 1, "openrouter/small", 2, "openrouter/unknown", 2)
	if !slices.Equal(got.Targets, want) {
		t.Errorf("Targets = %v, want %v", got.Targets, want)
	}
}

// TestAddTargetWithOrderAndRefusals pins the explicit order, the duplicate
// refusal in the tab's own words, and the split of refusals: a bad id:order is
// the constructor's (no flag name in the text, since the tab shows it), while
// a bare id the registry does not know passes through and is refused by
// CheckAlias, the one home of that rule.
func TestAddTargetWithOrderAndRefusals(t *testing.T) {
	scratchRegistry(t, editRegistry)
	cfg := loadCfg(t)
	got, err := resolveEdit(t, cfg, "alias/pair", AddTarget("openrouter/unknown:1"))
	if err != nil {
		t.Fatal(err)
	}
	want := targets("openrouter/big", 1, "openrouter/unknown", 1, "openrouter/small", 2)
	if !slices.Equal(got.Targets, want) {
		t.Errorf("Targets = %v, want %v", got.Targets, want)
	}

	_, err = resolveEdit(t, cfg, "alias/pair", AddTarget("openrouter/big:3"))
	if err == nil || err.Error() != "target openrouter/big is already in alias/pair" {
		t.Errorf("duplicate: err = %v", err)
	}

	_, err = resolveEdit(t, cfg, "alias/pair", AddTarget("openrouter/nope:2"))
	if err == nil || !strings.Contains(err.Error(), "not a registry model") || strings.Contains(err.Error(), "--target") {
		t.Errorf("bad id:order: err = %v", err)
	}
	for _, bad := range []string{"", "  "} {
		if _, err = resolveEdit(t, cfg, "alias/pair", AddTarget(bad)); err == nil || strings.Contains(err.Error(), "--") {
			t.Errorf("empty spec %q: err = %v", bad, err)
		}
	}

	got, err = resolveEdit(t, cfg, "alias/pair", AddTarget("openrouter/nope"))
	if err != nil {
		t.Fatalf("a bare unknown id must reach CheckAlias, got %v", err)
	}
	if err := CheckAlias(cfg, got); err == nil || !strings.Contains(err.Error(), "names no model") {
		t.Errorf("CheckAlias err = %v, want names no model", err)
	}
}

// TestAddTargetModelIdEndingInDigits pins that AddTarget reads the spec with
// ParseAliasTargets, which prefers a registered id over an id:order split: a
// model id that itself ends in :digits (ollama/qwen3:8) is added whole, with
// its own order when one is typed after it, and a value that is neither a
// registered id nor a registered id plus an order is refused whole, naming the
// value as typed.
func TestAddTargetModelIdEndingInDigits(t *testing.T) {
	scratchRegistry(t, editRegistry+`
[[models]]
id = "ollama/qwen3:8"
family = "f"
provider_id = "ollama"
model_name = "qwen3:8"
tags = []
`)
	cfg := loadCfg(t)
	got, err := resolveEdit(t, cfg, "alias/pair", AddTarget("ollama/qwen3:8"))
	if err != nil {
		t.Fatal(err)
	}
	if want := targets("openrouter/big", 1, "openrouter/small", 2, "ollama/qwen3:8", 2); !slices.Equal(got.Targets, want) {
		t.Errorf("default order: Targets = %v, want %v", got.Targets, want)
	}
	got, err = resolveEdit(t, cfg, "alias/pair", AddTarget("ollama/qwen3:8:1"))
	if err != nil {
		t.Fatal(err)
	}
	if want := targets("openrouter/big", 1, "ollama/qwen3:8", 1, "openrouter/small", 2); !slices.Equal(got.Targets, want) {
		t.Errorf("order 1: Targets = %v, want %v", got.Targets, want)
	}
	_, err = resolveEdit(t, cfg, "alias/pair", AddTarget("ollama/qwen3:9"))
	if err == nil || !strings.Contains(err.Error(), "ollama/qwen3:9") || !strings.Contains(err.Error(), "not a registry model") {
		t.Errorf("unregistered: err = %v", err)
	}
}

// TestRemoveTarget pins removing one target, the refusal for a model the
// alias does not hold, and that removing the only target is not the
// constructor's refusal: it returns the empty list and CheckAlias says it in
// the writer's words, so the tab and the CLI cannot drift apart on it.
func TestRemoveTarget(t *testing.T) {
	scratchRegistry(t, editRegistry)
	cfg := loadCfg(t)
	got, err := resolveEdit(t, cfg, "alias/pair", RemoveTarget("openrouter/small"))
	if err != nil {
		t.Fatal(err)
	}
	if want := targets("openrouter/big", 1); !slices.Equal(got.Targets, want) {
		t.Errorf("Targets = %v, want %v", got.Targets, want)
	}
	_, err = resolveEdit(t, cfg, "alias/pair", RemoveTarget("openrouter/spare"))
	if err == nil || err.Error() != "target openrouter/spare is not in alias/pair" {
		t.Errorf("absent: err = %v", err)
	}
	got, err = resolveEdit(t, cfg, "alias/main", RemoveTarget("openrouter/big"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Targets) != 0 {
		t.Errorf("Targets = %v, want none", got.Targets)
	}
	if err := CheckAlias(cfg, got); err == nil || !strings.Contains(err.Error(), "at least one target") {
		t.Errorf("CheckAlias err = %v, want at least one target", err)
	}
}

// TestRemoveTargetReturnsOrderOrder pins that RemoveTarget returns its list in
// (order, position) order, as AddTarget and MoveTarget do (byOrder): the
// stored list it is handed need not be sorted (KeepStoredTargets keeps the
// file's row order), and the three per-target edits must agree on the order
// they hand the writer.
func TestRemoveTargetReturnsOrderOrder(t *testing.T) {
	cur := targets("openrouter/small", 2, "openrouter/big", 1, "openrouter/spare", 3, "openrouter/unknown", 1)
	got, err := RemoveTarget("openrouter/spare")(nil, "alias/x", cur)
	if err != nil {
		t.Fatal(err)
	}
	want := targets("openrouter/big", 1, "openrouter/unknown", 1, "openrouter/small", 2)
	if !slices.Equal(got, want) {
		t.Errorf("Targets = %v, want %v", got, want)
	}
}

// TestMoveTargetAllowsGapsAndMerges pins that a move changes one target's
// order and nothing else: a gap (small to 3) and a merge into an existing
// group (small to 1) are both sound, an order below 1 is refused in words the
// tab can show, and a model the alias does not hold is refused.
func TestMoveTargetAllowsGapsAndMerges(t *testing.T) {
	scratchRegistry(t, editRegistry)
	cfg := loadCfg(t)
	got, err := resolveEdit(t, cfg, "alias/pair", MoveTarget("openrouter/small", 3))
	if err != nil {
		t.Fatal(err)
	}
	if want := targets("openrouter/big", 1, "openrouter/small", 3); !slices.Equal(got.Targets, want) {
		t.Errorf("gap: Targets = %v, want %v", got.Targets, want)
	}
	got, err = resolveEdit(t, cfg, "alias/pair", MoveTarget("openrouter/small", 1))
	if err != nil {
		t.Fatal(err)
	}
	if want := targets("openrouter/big", 1, "openrouter/small", 1); !slices.Equal(got.Targets, want) {
		t.Errorf("merge: Targets = %v, want %v", got.Targets, want)
	}
	_, err = resolveEdit(t, cfg, "alias/pair", MoveTarget("openrouter/small", 0))
	if err == nil || err.Error() != "an order must be a whole number from 1" {
		t.Errorf("order 0: err = %v", err)
	}
	_, err = resolveEdit(t, cfg, "alias/pair", MoveTarget("openrouter/spare", 2))
	if err == nil || err.Error() != "target openrouter/spare is not in alias/pair" {
		t.Errorf("absent: err = %v", err)
	}
}

// TestMoveTargetToItsOwnOrderIsNoChange pins that moving a target to the order
// it already has yields a list the registry already holds, so the writer's
// no-op check leaves the file alone instead of rewriting it.
func TestMoveTargetToItsOwnOrderIsNoChange(t *testing.T) {
	scratchRegistry(t, editRegistry)
	cfg := loadCfg(t)
	got, err := resolveEdit(t, cfg, "alias/pair", MoveTarget("openrouter/small", 2))
	if err != nil {
		t.Fatal(err)
	}
	if !AliasTargetsEqual(cfg, "alias/pair", got.Targets) {
		t.Errorf("Targets = %v differ from the stored list", got.Targets)
	}
}

// TestPerTargetEditsDoNotChangeTheirInput pins that the constructors return a
// new list and leave cur alone: the writer may run an edit up to three times
// over lists it still holds.
func TestPerTargetEditsDoNotChangeTheirInput(t *testing.T) {
	scratchRegistry(t, editRegistry)
	cfg := loadCfg(t)
	for name, edit := range map[string]AliasEdit{
		"add":    AddTarget("openrouter/unknown:1"),
		"remove": RemoveTarget("openrouter/big"),
		"move":   MoveTarget("openrouter/big", 5),
	} {
		cur := targets("openrouter/big", 1, "openrouter/small", 2)
		before := slices.Clone(cur)
		if _, err := edit(cfg, "alias/pair", cur); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !slices.Equal(cur, before) {
			t.Errorf("%s changed its input: %v, was %v", name, cur, before)
		}
	}
}

// TestResolveRequestApprovedFrom pins the second half of the approval
// re-check: ApprovedFrom, when set, is the list the edit was planned from, and
// a lock-time list that differs from it by (model, effective order) is refused
// in the Approved mismatch's words, even when the edit's result would be the
// same. A list equal to it (orders omitted in the file, given in ApprovedFrom,
// list order among equal orders aside) passes, and an unset ApprovedFrom
// checks nothing, as the per-target edits need.
func TestResolveRequestApprovedFrom(t *testing.T) {
	scratchRegistry(t, editRegistry)
	cfg := loadCfg(t)
	from := targets("openrouter/small", 2, "openrouter/big", 1)
	if _, err := ResolveRequest(cfg, AliasRequest{ID: "alias/pair", Edit: appendUnknown(nil, nil), ApprovedFrom: from}); err != nil {
		t.Errorf("an equal ApprovedFrom was refused: %v", err)
	}
	other := targets("openrouter/big", 1, "openrouter/small", 2, "openrouter/spare", 3)
	_, err := ResolveRequest(cfg, AliasRequest{ID: "alias/pair", Edit: appendUnknown(nil, nil), ApprovedFrom: other})
	want := "alias alias/pair changed since the diff was made; nothing was changed"
	if err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
	if _, err := ResolveRequest(cfg, AliasRequest{ID: "alias/pair", Edit: appendUnknown(nil, nil)}); err != nil {
		t.Errorf("an unset ApprovedFrom was checked: %v", err)
	}
}

// spellingRegistry is editRegistry plus two aliases whose rows mix the two
// spellings: alias/t stores big and small bare (orders 1 and 2 by position)
// and spare with order = 3; alias/eq stores a group of order 1 (big bare,
// small with its order) and spare bare at position 3.
const spellingRegistry = editRegistry + `
[[aliases]]
id = "alias/t"
targets = [
    { model = "openrouter/big" },
    { model = "openrouter/small" },
    { model = "openrouter/spare", order = 3 },
]

[[aliases]]
id = "alias/eq"
targets = [
    { model = "openrouter/big" },
    { model = "openrouter/small", order = 1 },
    { model = "openrouter/spare" },
]
`

// rowSpelling is a target row as the file will spell it: the model, then
// ":order" when the row carries an order key.
func rowSpelling(rows []map[string]any) []string {
	var out []string
	for _, row := range rows {
		s := row["model"].(string)
		if o, ok := row["order"]; ok {
			s += ":" + strconv.Itoa(o.(int))
		}
		out = append(out, s)
	}
	return out
}

// TestWriteRowsSpelling pins the order-spelling rule of an Edit request's
// rows: a row whose stored row has no order key stays bare exactly when its
// position in the new list still equals its order (what an omitted order
// reads as), every other row gets its order written, and a plain request
// writes its targets as given. Over inserts, removals, reorders and
// equal-order groups: a bare row that moved off its position without an
// order key would silently take a different order on the next read, and one
// that gained a key the edit never touched would churn the file.
func TestWriteRowsSpelling(t *testing.T) {
	scratchRegistry(t, spellingRegistry)
	cfg := loadCfg(t)
	d, err := config.ReadRegistryDoc()
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		id   string
		edit AliasEdit
		want []string
	}{
		"insert at the front":         {"alias/t", AddTarget("openrouter/unknown:1"), []string{"openrouter/big", "openrouter/unknown:1", "openrouter/small:2", "openrouter/spare:3"}},
		"insert at the end":           {"alias/t", AddTarget("openrouter/unknown"), []string{"openrouter/big", "openrouter/small", "openrouter/spare:3", "openrouter/unknown:3"}},
		"remove the first":            {"alias/t", RemoveTarget("openrouter/big"), []string{"openrouter/small:2", "openrouter/spare:3"}},
		"remove the last":             {"alias/t", RemoveTarget("openrouter/spare"), []string{"openrouter/big", "openrouter/small"}},
		"reorder to the end":          {"alias/t", MoveTarget("openrouter/big", 4), []string{"openrouter/small:2", "openrouter/spare:3", "openrouter/big:4"}},
		"reorder, bare rows stay put": {"alias/t", MoveTarget("openrouter/spare", 2), []string{"openrouter/big", "openrouter/small", "openrouter/spare:2"}},
		"group: join it":              {"alias/eq", MoveTarget("openrouter/spare", 1), []string{"openrouter/big", "openrouter/small:1", "openrouter/spare:1"}},
		"group: bare at its position": {"alias/eq", AddTarget("openrouter/unknown:3"), []string{"openrouter/big", "openrouter/small:1", "openrouter/spare", "openrouter/unknown:3"}},
		"group: remove a member":      {"alias/eq", RemoveTarget("openrouter/small"), []string{"openrouter/big", "openrouter/spare:3"}},
	} {
		r, err := ResolveRequest(cfg, AliasRequest{ID: tc.id, Edit: tc.edit})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if got := rowSpelling(r.writeRows(d)); !slices.Equal(got, tc.want) {
			t.Errorf("%s: rows = %v, want %v", name, got, tc.want)
		}
	}
	plain := AliasRequest{ID: "alias/t", Targets: targets("openrouter/big", 1, "openrouter/small", 2)}
	if got, want := rowSpelling(plain.writeRows(d)), []string{"openrouter/big:1", "openrouter/small:2"}; !slices.Equal(got, want) {
		t.Errorf("plain request: rows = %v, want %v (written as given)", got, want)
	}
}

// TestChainEditsAppliesEachInTurn pins the composition `alias target rm` uses
// for several ids in one write (#806): each edit gets the previous one's
// result, the first error stops the chain and is returned as it is, and the
// caller's list is not changed (the writer may run the chain up to three
// times).
func TestChainEditsAppliesEachInTurn(t *testing.T) {
	cur := targets("a", 1, "b", 2, "c", 3)
	before := slices.Clone(cur)
	got, err := ChainEdits(RemoveTarget("a"), RemoveTarget("c"))(nil, "alias/x", cur)
	if err != nil || !slices.Equal(got, targets("b", 2)) {
		t.Fatalf("got %v, %v", got, err)
	}
	if !slices.Equal(cur, before) {
		t.Errorf("cur changed: %v", cur)
	}
	if _, err := ChainEdits(RemoveTarget("a"), RemoveTarget("a"))(nil, "alias/x", cur); err == nil || err.Error() != "target a is not in alias/x" {
		t.Errorf("second removal: %v", err)
	}
}
