package modeladmin

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/tomlw"
	"github.com/ohanaverse/wt/internal/windows"
)

// The registry half of `wt-model alias list|set|rm` (#596): a registry alias
// is a top-level [[aliases]] table (config.Alias), written only here through
// config.UpdateRegistry. The LiteLLM rows follow from the route sync the
// command runs after the write; nothing here reaches LiteLLM.

// AliasRequest is one `alias set`: the alias id and its whole target list
// (it replaces whatever the alias had). An Order of 0 is written without an
// order key, which the reader takes as the target's 1-based position.
type AliasRequest struct {
	ID      string
	Targets []config.AliasTarget
	// ContextWindow is the alias's own window override in tokens: nil leaves
	// the registry's key alone (an alias set of other targets keeps an
	// existing override), 0 clears it, a positive n sets it. It is judged
	// by CheckAlias (a whole number from 1 up to math.MaxInt32, or 0).
	ContextWindow *int
	// KeepTargets marks a window-only set (`alias set <alias> --context-window
	// N` with no --target): the request leaves the targets of an alias that
	// exists as they are. Targets is then filled by KeepStoredTargets, which
	// the writer calls again over the document it holds under the lock, so a
	// target change made since the caller's read is kept and never restored.
	KeepTargets bool
	// Edit, when set, computes the targets from the alias as the writer finds
	// it under the lock (ResolveRequest): Targets is ignored and filled from
	// its result, so an edit built from a screen's earlier read keeps a change
	// made since. Exclusive with KeepTargets. Like Guard it must be pure.
	Edit AliasEdit
	// Approved, when non-nil, is the target list a person approved for an Edit
	// request: ResolveRequest refuses the write when the edit's result over the
	// locked document differs from it by (model, effective order).
	Approved []config.AliasTarget
	// ApprovedFrom, when non-nil, is the alias's target list (orders filled
	// with their positions) that an Edit request's Approved list was planned
	// from: ResolveRequest refuses the write, in the Approved mismatch's words,
	// when the list under the lock differs from it by (model, effective order).
	// A sync drops the destination's tail, so a target another program added
	// there since the diff would be dropped with the same result and never be
	// shown; Approved alone cannot see that. Only SyncPlan sets it: the
	// per-target edits are meant to apply to the fresh list.
	ApprovedFrom []config.AliasTarget
	// Guard, when set, is called inside SetAlias's apply with the document's
	// rows (RegistryDoc.RefConfig, which carries each model's provider,
	// model_name and context_window) after the shape checks pass; an error
	// refuses the write and nothing is changed. `wt-model alias set` supplies
	// the shrink re-check (#689): the window decision was made before the
	// lock, so a window another program changed since is caught here. The
	// apply is pure and may run up to three times (config.UpdateRegistry), so
	// Guard must be pure too: no prompt, no write.
	Guard func(cfg *config.Config) error
}

// alias is r as the reader would read it: the shape judged by the reader's
// own judge (config.Alias.UnmarshalTOML), so the command and the writer
// refuse the same things.
func (r AliasRequest) alias() config.Alias {
	var a config.Alias
	_ = a.UnmarshalTOML(r.table())
	return a
}

// table is r as the decoded TOML table the reader judges: targets as inline
// tables, an order only where one was given.
func (r AliasRequest) table() map[string]any {
	targets := make([]any, 0, len(r.Targets))
	for _, t := range r.Targets {
		row := map[string]any{"model": t.Model}
		if t.Order != 0 {
			row["order"] = int64(t.Order)
		}
		targets = append(targets, row)
	}
	row := map[string]any{"id": r.ID, "targets": targets}
	if r.ContextWindow != nil && *r.ContextWindow > 0 {
		row["context_window"] = int64(*r.ContextWindow)
	}
	return row
}

// targetRows is r's targets as RegistryDoc.SetAliasTargets takes them.
func (r AliasRequest) targetRows() []map[string]any {
	rows := make([]map[string]any, 0, len(r.Targets))
	for _, t := range r.Targets {
		row := map[string]any{"model": t.Model}
		if t.Order != 0 {
			row["order"] = t.Order
		}
		rows = append(rows, row)
	}
	return rows
}

// ConfigWithAlias is a shallow copy of cfg whose aliases hold r in place of
// the alias with its id (appended when there is none), and r as the reader
// reads it: what the command plans the window and the dry run's rows over.
// An alias set that names no ContextWindow keeps the stored override, as the
// write does, so the plan never reports a window the file will not hold.
// cfg is not changed.
func ConfigWithAlias(cfg *config.Config, r AliasRequest) (*config.Config, config.Alias) {
	a := r.alias()
	out := *cfg
	out.Aliases = slices.Clone(cfg.Aliases)
	if i := slices.IndexFunc(out.Aliases, func(o config.Alias) bool { return o.ID == a.ID }); i >= 0 {
		if r.ContextWindow == nil {
			a.ContextWindow = out.Aliases[i].ContextWindow
		}
		out.Aliases[i] = a
	} else {
		out.Aliases = append(out.Aliases, a)
	}
	return &out, a
}

// KeepStoredTargets is r with its Targets taken from the alias r.ID in cfg,
// for a request that names a window and no target (KeepTargets): the stored
// targets and their orders, so only the window changes. It refuses what a
// window cannot stand on: an alias cfg does not have (the message says to
// pass --target to create it), a redirect (its targets are another alias's)
// and an alias malformed in a way the window does not explain (its targets
// cannot be trusted as read: restate them with --target, or, for a fault
// outside the targets, which restating them cannot repair, edit the alias by
// hand or remove it). An alias whose only fault is its context_window is
// accepted, since the request repairs it.
func KeepStoredTargets(cfg *config.Config, r AliasRequest) (AliasRequest, error) {
	cur, ok := cfg.AliasByID(r.ID)
	switch {
	case !ok:
		return r, fmt.Errorf("alias %q does not exist: pass --target ID[:ORDER] to create it", r.ID)
	case cur.RedirectTo != "":
		return r, fmt.Errorf("alias %q is a redirect to %q (#687); set %s's targets instead", r.ID, cur.RedirectTo, cur.RedirectTo)
	case cur.Malformed != "" && !strings.Contains(cur.Malformed, "context_window must be"):
		// Malformed holds the first fault. A fault in the targets (readAlias
		// words each "targets..." or "target ...") is repaired by restating
		// them; any other (an unknown key, a bad notes or id) survives that,
		// and restating would only meet stillMalformed's refusal, so say that
		// remedy now.
		if strings.HasPrefix(cur.Malformed, "targets") || strings.HasPrefix(cur.Malformed, "target ") {
			return r, fmt.Errorf("alias %q is malformed (%s), so its stored targets cannot be kept: restate them with --target ID[:ORDER]", r.ID, cur.Malformed)
		}
		return r, fmt.Errorf("alias %q is malformed (%s), which restating its targets with --target cannot repair: edit the alias in %s by hand, or run `wt-model alias rm %s`", r.ID, cur.Malformed, config.RegistryPath(), r.ID)
	}
	r.Targets = slices.Clone(cur.Targets)
	return r, nil
}

// CheckAlias refuses an alias request that the registry writer would refuse,
// before anything is asked or written: its shape (an id alias/<name>, at
// least one target, none twice, orders from 1) and the cross-table rules
// over cfg with the request in place (config.AliasFault: every target names
// exactly one model that is neither an alias nor native, no two local targets
// of one Exclusive-tenancy family (#690), an id no model has).
func CheckAlias(cfg *config.Config, r AliasRequest) error {
	if cur, ok := cfg.AliasByID(r.ID); ok && cur.RedirectTo != "" {
		return fmt.Errorf("alias %q is a redirect to %q (#687); set %s's targets instead", r.ID, cur.RedirectTo, cur.RedirectTo)
	}
	if n := r.ContextWindow; n != nil && (*n < 0 || *n > math.MaxInt32) {
		return fmt.Errorf("alias %q: context window must be a whole number of tokens from 1; 0 clears it", r.ID)
	}
	if slices.ContainsFunc(r.Targets, func(t config.AliasTarget) bool { return t.Order < 0 }) {
		return fmt.Errorf("alias %q: an order must be a whole number from 1", r.ID)
	}
	after, a := ConfigWithAlias(cfg, r)
	if a.Malformed != "" {
		return fmt.Errorf("alias %q: %s", a.ID, a.Malformed)
	}
	return config.AliasFault(after, a)
}

// SetAlias writes r to the registry: a new [[aliases]] table, or the whole
// target list of the alias with its id replaced. changed is false when the
// file already held exactly that. The apply is pure (config.UpdateRegistry
// may run it up to three times): each run checks r again against the
// document it is handed (CheckAlias over RegistryDoc.RefConfig), so a model
// another program removed since the caller's check is refused here too.
func SetAlias(r AliasRequest) (changed bool, err error) {
	return config.UpdateRegistry(func(d *config.RegistryDoc) error {
		cfg := d.RefConfig()
		r, err := resolveAndCheck(cfg, r)
		if err != nil {
			return err
		}
		after, err := writeAlias(d, cfg, r, "set")
		if err != nil {
			return err
		}
		return stillMalformed(after, r, "set")
	})
}

// resolveAndCheck is r resolved over cfg (ResolveRequest), then refused by
// CheckAlias and then by its Guard, in that order.
func resolveAndCheck(cfg *config.Config, r AliasRequest) (AliasRequest, error) {
	r, err := ResolveRequest(cfg, r)
	if err != nil {
		return r, err
	}
	if err := CheckAlias(cfg, r); err != nil {
		return r, err
	}
	if r.Guard != nil {
		if err := r.Guard(cfg); err != nil {
			return r, err
		}
	}
	return r, nil
}

// ensureAliasRow adds the alias id to d with no targets when d has none.
func ensureAliasRow(d *config.RegistryDoc, id string) error {
	if slices.ContainsFunc(d.Aliases(), func(t *tomlw.Table) bool {
		got, _ := t.Get("id")
		return got == id
	}) {
		return nil
	}
	row := tomlw.NewTable()
	row.Set("id", id)
	row.Set("targets", []any{})
	return d.AddAlias(row)
}

// reorders reports whether r is a plain `set` that lists the targets the alias
// holds in another list order. The order among targets that share an order is
// the order local targets start in (Config.AliasLocalTargets), and `set`
// replaces the list, so that is a write. `apply` and a per-target Edit keep
// the file's list. Only meaningful when AliasTargetsEqual holds.
func reorders(cfg *config.Config, r AliasRequest, verb string) bool {
	if verb != "set" || r.Edit != nil || r.KeepTargets {
		return false
	}
	cur, ok := cfg.AliasByID(r.ID)
	return ok && !SameTargetList(cfg.AliasTargets(cur), r.Targets)
}

// writeAlias writes a resolved and checked r to d, the one write step of
// SetAlias, SetAliases and their dry runs. cfg is d as read before the write.
// The targets stay as the file spells them for a window-only request (it holds
// them as the reader gives them, an omitted order read as the position, so
// writing them back would only add `order` keys the file never had) and for
// targets the alias already holds (AliasTargetsEqual, unless reorders), which
// is what makes SetAlias report no change where the dry run does. It returns the alias as d now reads it: a fault
// outside the targets survives their rewrite, so the caller passes it to
// stillMalformed rather than report a frozen alias as set.
func writeAlias(d *config.RegistryDoc, cfg *config.Config, r AliasRequest, verb string) (config.Alias, error) {
	if err := ensureAliasRow(d, r.ID); err != nil {
		return config.Alias{}, err
	}
	if !r.KeepTargets && (!AliasTargetsEqual(cfg, r.ID, r.Targets) || reorders(cfg, r, verb)) {
		if err := d.SetAliasTargets(r.ID, r.writeRows(d)); err != nil {
			return config.Alias{}, err
		}
	}
	if r.ContextWindow != nil {
		if err := d.SetAliasContextWindow(r.ID, *r.ContextWindow); err != nil {
			return config.Alias{}, err
		}
	}
	after, _ := d.RefConfig().AliasByID(r.ID)
	return after, nil
}

// AliasSetWindowFix is the remedy `alias set`'s refusal names for an alias
// whose stored context_window is malformed: the command's own flag. The
// Aliases tab has no flag, so it swaps this exact text for its field's name
// (modeleditor's formSaveError); keeping the text here makes the two move
// together.
const AliasSetWindowFix = "pass `--context-window N`"

// stillMalformed is the refusal for an alias that is still malformed after
// its targets (and window, when the request names one) were rewritten, since
// the fault sits elsewhere in its table and the rewrite keeps it; nil for a
// well-formed alias. verb is "set" or "apply" and words the remedy: a
// malformed context_window is repaired by naming one (`--context-window N`,
// or 0 to remove the key), any other fault by a hand edit or `alias rm`.
func stillMalformed(after config.Alias, r AliasRequest, verb string) error {
	if after.Malformed == "" {
		return nil
	}
	again := "apply again"
	if verb == "set" {
		again = "set it again"
	}
	if r.ContextWindow == nil && strings.Contains(after.Malformed, "context_window must be") {
		fix := "give the file's alias a context_window N, or run `wt-model alias set " + r.ID + " --context-window N`"
		if verb == "set" {
			fix = AliasSetWindowFix
		}
		return fmt.Errorf("alias %q has a malformed context_window (%s), which a rewrite of its targets keeps: %s (0 removes the key), or run `wt-model alias rm %s` and %s; nothing was changed",
			r.ID, after.Malformed, fix, r.ID, again)
	}
	return fmt.Errorf("alias %q is malformed outside its targets (%s), which %s does not rewrite: edit the alias in %s by hand, or run `wt-model alias rm %s` and %s; nothing was changed",
		r.ID, after.Malformed, verb, config.RegistryPath(), r.ID, again)
}

// AliasTargetsEqual reports whether the registry in cfg already holds alias id
// with exactly targets: the same set of (model, effective order) pairs as
// Config.AliasTargets gives, an omitted order (0) being the target's 1-based
// position in its list. The list order among targets that share an order does
// not matter. An alias cfg does not have is never equal, and neither is a
// malformed one (the reader keeps the targets it could read, but the alias is
// frozen until it is rewritten) or a redirect (its targets are its target
// alias's, not its own).
func AliasTargetsEqual(cfg *config.Config, id string, targets []config.AliasTarget) bool {
	cur, ok := cfg.AliasByID(id)
	if !ok || cur.Malformed != "" || cur.RedirectTo != "" {
		return false
	}
	have := effectiveTargets(cfg.AliasTargets(cur))
	want := effectiveTargets(targets)
	return slices.Equal(have, want)
}

// filledOrders is ts with every omitted order filled with its 1-based
// position, in a new slice in ts's own order: the one reading of an omitted
// order for the edits (ResolveRequest), the sync (SyncFrom, syncSource,
// SyncPlan), the review rows (TargetReviews), the listings (AliasViews,
// AliasesTOML, AliasTargetsText) and the comparisons (effectiveTargets,
// SameTargetList).
func filledOrders(ts []config.AliasTarget) []config.AliasTarget {
	out := slices.Clone(ts)
	for i := range out {
		if out[i].Order < 1 {
			out[i].Order = i + 1
		}
	}
	return out
}

// SameTargetList is true when two target lists are one list: the same models
// in the same list order with the same orders, an order left out read as its
// position. Unlike AliasTargetsEqual, the list order counts.
func SameTargetList(a, b []config.AliasTarget) bool {
	return slices.Equal(filledOrders(a), filledOrders(b))
}

// effectiveTargets is ts with every omitted order filled in with the 1-based
// position, sorted by (order, model) so that the list order among equal
// orders is gone.
func effectiveTargets(ts []config.AliasTarget) []config.AliasTarget {
	out := filledOrders(ts)
	slices.SortFunc(out, func(a, b config.AliasTarget) int {
		if c := cmp.Compare(a.Order, b.Order); c != 0 {
			return c
		}
		return cmp.Compare(a.Model, b.Model)
	})
	return out
}

// SetAliases writes every request in one registry update, all or nothing: each
// request is checked (CheckAlias, then its Guard) against the document with
// the earlier requests of the call already applied, and any failure refuses
// all and changes nothing. A request whose effective targets already equal the
// registry's well-formed alias (AliasTargetsEqual) is skipped, so the file
// keeps its own spelling and, when every request is equal, is not written at
// all. A malformed registry alias is never equal: one whose fault is in its
// targets is rewritten, which repairs it; one whose fault is elsewhere in its
// table (an unknown key, a non-string notes), which a rewrite of the targets
// keeps, refuses the call with the remedy (applyAliasRequests). changed lists
// the ids written, in request order. An id given twice is refused. The apply
// is pure (config.UpdateRegistry may run it up to three times), so a Guard
// must be pure too.
func SetAliases(reqs []AliasRequest) (changed []string, err error) {
	if err := refuseDuplicateIDs(reqs); err != nil {
		return nil, err
	}
	var ids []string
	wrote, err := config.UpdateRegistry(func(d *config.RegistryDoc) error {
		var err error
		ids, err = applyAliasRequests(d, reqs, "apply")
		return err
	})
	if err != nil {
		return nil, err
	}
	if !wrote {
		return nil, nil
	}
	return ids, nil
}

// PlanAliases is what SetAliases would do, without writing: the same apply
// (applyAliasRequests) over a detached copy of the registry
// (config.ReadRegistryDoc), so a dry run reports the ids the write would
// change and refuses what it would refuse, in the same words. Guards are not
// run: they re-check approvals a dry run never asks for.
func PlanAliases(reqs []AliasRequest) (changed []string, err error) {
	return PlanAliasesAs(reqs, "apply")
}

// PlanAliasesAs is PlanAliases for the command that would do the write: verb
// is "apply" (SetAliases) or "set" (SetAlias, whose refusals word their
// remedy with the verb `alias set` uses), so a dry run of either gives the
// real run's instructions and counts a reorder as `set` writes it (reorders).
func PlanAliasesAs(reqs []AliasRequest, verb string) (changed []string, err error) {
	if err := refuseDuplicateIDs(reqs); err != nil {
		return nil, err
	}
	d, err := config.ReadRegistryDoc()
	if err != nil {
		return nil, err
	}
	plain := make([]AliasRequest, len(reqs))
	for i, r := range reqs {
		r.Guard = nil
		plain[i] = r
	}
	return applyAliasRequests(d, plain, verb)
}

// refuseDuplicateIDs refuses a call that names one alias id twice.
func refuseDuplicateIDs(reqs []AliasRequest) error {
	seen := map[string]bool{}
	for _, r := range reqs {
		if seen[r.ID] {
			return fmt.Errorf("alias %q is given more than once", r.ID)
		}
		seen[r.ID] = true
	}
	return nil
}

// applyAliasRequests applies reqs to d in order and returns the ids whose
// alias it changed: each is checked (CheckAlias, then its Guard) against d
// with the earlier ones applied (resolveAndCheck), an equal one is skipped
// (except a reorder under verb "set", see reorders), the rest are written as
// SetAlias writes (writeAlias). An alias still malformed after its rewrite (its fault is
// outside the targets, which SetAliasTargets keeps) is refused, naming the
// fault and the remedy, so nothing is reported as set that was not repaired.
// verb words that refusal (see stillMalformed). It is pure over d.
func applyAliasRequests(d *config.RegistryDoc, reqs []AliasRequest, verb string) ([]string, error) {
	var ids []string
	for _, r := range reqs {
		// Read again per request: the earlier ones have changed d.
		cfg := d.RefConfig()
		r, err := resolveAndCheck(cfg, r)
		if err != nil {
			return nil, err
		}
		if AliasTargetsEqual(cfg, r.ID, r.Targets) && aliasWindowEqual(cfg, r) && !reorders(cfg, r, verb) {
			continue
		}
		before, had := cfg.AliasByID(r.ID)
		after, err := writeAlias(d, cfg, r, verb)
		if err != nil {
			return nil, err
		}
		if err := stillMalformed(after, r, verb); err != nil {
			return nil, err
		}
		if !had || before.Malformed != "" || !slices.Equal(before.Targets, after.Targets) || before.ContextWindow != after.ContextWindow {
			ids = append(ids, r.ID)
		}
	}
	return ids, nil
}

// aliasWindowEqual reports whether r leaves the window override of the alias
// in cfg as it is: it names none (nil), or the number the alias already has
// (0 for no override). Only called for an alias AliasTargetsEqual found, so
// the alias exists and is well-formed.
func aliasWindowEqual(cfg *config.Config, r AliasRequest) bool {
	if r.ContextWindow == nil {
		return true
	}
	cur, ok := cfg.AliasByID(r.ID)
	return ok && cur.ContextWindow == *r.ContextWindow
}

// SkippedAlias is an alias AliasesTOML leaves out, and why (one short line).
type SkippedAlias struct{ ID, Why string }

// AliasesTOML is the registry's aliases as `alias apply` reads them: one
// [[aliases]] table each, in the order `alias list` lists them, with an id and
// targets as inline tables holding model and an explicit order (the effective
// one, Config.AliasTargets with an omitted order read as the position), so the
// registry's own spelling never matters. Only aliases apply would accept are
// printed: a redirect, a malformed alias and one config.AliasFault refuses
// are returned in skipped, in the same order, with a short reason each. notes
// are not printed (they are not loaded). With nothing to print text is empty.
func AliasesTOML(cfg *config.Config) (text string, skipped []SkippedAlias, err error) {
	var rows []any
	for _, a := range cfg.Aliases {
		switch {
		case a.RedirectTo != "":
			skipped = append(skipped, SkippedAlias{a.ID, "a redirect to " + a.RedirectTo})
			continue
		case a.Malformed != "":
			skipped = append(skipped, SkippedAlias{a.ID, "malformed: " + oneLine(a.Malformed)})
			continue
		}
		if ferr := config.AliasFault(cfg, a); ferr != nil {
			why := strings.TrimPrefix(oneLine(ferr.Error()), fmt.Sprintf("alias %q: ", a.ID))
			skipped = append(skipped, SkippedAlias{a.ID, why})
			continue
		}
		targets := make([]any, 0, len(a.Targets))
		for _, t := range filledOrders(cfg.AliasTargets(a)) {
			row := tomlw.NewTable()
			row.Set("model", t.Model)
			row.Set("order", int64(t.Order))
			targets = append(targets, row)
		}
		row := tomlw.NewTable()
		row.Set("id", a.ID)
		row.Set("targets", targets)
		if a.ContextWindow > 0 {
			row.Set("context_window", int64(a.ContextWindow))
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return "", skipped, nil
	}
	root := tomlw.NewTable()
	root.Set("aliases", rows)
	b, err := tomlw.Encode(root)
	if err != nil {
		return "", nil, fmt.Errorf("writing the aliases as TOML: %w", err)
	}
	return string(b), skipped, nil
}

// oneLine is s with every run of whitespace one space.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// RemoveAliases removes the aliases ids from the registry in one write, all
// or nothing: an id the registry does not have (config.ErrAliasNotFound)
// removes none. It returns the ids removed, in the order given.
func RemoveAliases(ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, errors.New("no alias to remove")
	}
	// A redirect goes before the alias it points at, so one write may remove
	// both (RegistryDoc.RemoveAlias refuses a redirect target while a
	// redirect still points at it); the ids returned keep the order given.
	_, err := config.UpdateRegistry(func(d *config.RegistryDoc) error {
		ordered := slices.Clone(ids)
		slices.SortStableFunc(ordered, func(a, b string) int {
			return cmpBool(d.AliasRedirectTo(a) != "", d.AliasRedirectTo(b) != "")
		})
		for _, id := range ordered {
			if _, err := d.RemoveAlias(id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return slices.Clone(ids), nil
}

// AliasView is one alias as `wt-model alias list` shows it: its effective
// targets in file order (Config.AliasTargets: a redirect shows its target
// alias's; an order the file leaves out reads as the position), the alias it
// redirects to (#687, "" for none) and its window (windows.Alias: its own
// context_window, else the smallest effective window over its targets, a
// target with none stated counting at the default 262144; 0 only when a
// target is missing, fails the row check or is native with no window;
// Limiting the target that sets the derived window or gives none).
type AliasView struct {
	ID         string
	RedirectTo string
	Targets    []config.AliasTarget
	Context    int
	// ContextSource is where Context comes from (windows.Source: set, derived
	// or default); empty when Context is 0.
	ContextSource windows.Source
	Limiting      string
}

// AliasViews is every registry alias, malformed ones included (the listing
// warns about them), in file order.
func AliasViews(cfg *config.Config) []AliasView {
	out := make([]AliasView, 0, len(cfg.Aliases))
	for _, a := range cfg.Aliases {
		v := AliasView{ID: a.ID, RedirectTo: a.RedirectTo, Targets: filledOrders(cfg.AliasTargets(a))}
		w, limiting := windows.Alias(cfg, a)
		v.Context, v.Limiting = w.Tokens, limiting
		if w.Tokens > 0 {
			v.ContextSource = w.Source
		}
		out = append(out, v)
	}
	return out
}

// cmpBool orders true before false.
func cmpBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return -1
	}
	return 1
}

// RenameRequest is one `alias rename`: the alias Old becomes New, and Old
// stays as a redirect to New (#687).
type RenameRequest struct {
	Old, New string
}

// CheckRename refuses a rename the writer would refuse, before anything is
// asked or written: Old must be an ordinary, well-formed alias (not a
// redirect, which has nothing of its own to move; rename the alias it
// redirects to), nothing may redirect to Old (a chain would be two hops), New
// must be a new, valid alias id, and the registry's alias rules must hold
// over the result. It returns the config as it would be after the rename and
// the new alias, for the window and the dry run's rows.
func CheckRename(cfg *config.Config, r RenameRequest) (*config.Config, config.Alias, error) {
	old, ok := cfg.AliasByID(r.Old)
	switch {
	case !ok:
		return nil, config.Alias{}, fmt.Errorf("%w: %q (`wt-model alias list` shows every alias)", config.ErrAliasNotFound, r.Old)
	case old.Malformed != "":
		return nil, config.Alias{}, fmt.Errorf("alias %q is malformed (%s); repair it first", r.Old, old.Malformed)
	case old.RedirectTo != "":
		return nil, config.Alias{}, fmt.Errorf("alias %q is already a redirect to %q; rename %s instead, or `wt-model alias rm %s` once its sessions end", r.Old, old.RedirectTo, old.RedirectTo, r.Old)
	case r.New == r.Old:
		return nil, config.Alias{}, fmt.Errorf("alias %q: the new id is the same as the old one", r.Old)
	}
	if _, exists := cfg.AliasByID(r.New); exists {
		return nil, config.Alias{}, fmt.Errorf("%w: %q; pick another id or remove it first", config.ErrAliasExists, r.New)
	}
	if by := cfg.AliasRedirectsTo(r.Old); len(by) > 0 {
		return nil, config.Alias{}, fmt.Errorf("alias %q is the redirect target of %s; run `wt-model alias rm --finished` once their sessions end, then rename", r.Old, strings.Join(by, ", "))
	}
	req := AliasRequest{ID: r.New, Targets: slices.Clone(cfg.AliasTargets(old))}
	if old.ContextWindow > 0 {
		// The override moves to the new alias; the redirect holds none and
		// carries it from there.
		req.ContextWindow = &old.ContextWindow
	}
	if err := CheckAlias(cfg, req); err != nil {
		return nil, config.Alias{}, err
	}
	after, nw := ConfigWithAlias(cfg, req)
	for i := range after.Aliases {
		if after.Aliases[i].ID == r.Old {
			after.Aliases[i] = config.Alias{ID: r.Old, RedirectTo: r.New}
		}
	}
	return after, nw, nil
}

// RenameAlias writes the rename in one locked registry write: alias New is
// created with Old's current targets and Old becomes a redirect to it, so
// both ids keep rows from the same targets and nothing has a gap. The apply
// is pure (config.UpdateRegistry may run it up to three times) and checks the
// request again against the document it is handed.
func RenameAlias(r RenameRequest) error {
	_, err := config.UpdateRegistry(func(d *config.RegistryDoc) error {
		if _, _, err := CheckRename(d.RefConfig(), r); err != nil {
			return err
		}
		old, _ := d.RefConfig().AliasByID(r.Old)
		// CheckRename has refused an existing New, so this adds its row.
		if err := ensureAliasRow(d, r.New); err != nil {
			return err
		}
		req := AliasRequest{ID: r.New, Targets: old.Targets}
		// The reader's positions are written out, so New holds exactly the
		// order Old had even if a later edit reorders the file.
		if err := d.SetAliasTargets(r.New, req.targetRows()); err != nil {
			return err
		}
		if old.ContextWindow > 0 {
			if err := d.SetAliasContextWindow(r.New, old.ContextWindow); err != nil {
				return err
			}
		}
		return d.RedirectAlias(r.Old, r.New)
	})
	return err
}

// FinishedRedirects is the ids of the redirect aliases in cfg that no client
// session uses: sessions is the running server's per-alias count (a missing
// id counts 0). Redirects still in use are returned in inUse with their
// counts, so a sweep can say why it kept them.
func FinishedRedirects(cfg *config.Config, sessions map[string]int) (finished []string, inUse map[string]int) {
	inUse = map[string]int{}
	for _, a := range cfg.Aliases {
		if a.RedirectTo == "" || slices.Contains(finished, a.ID) {
			continue
		}
		if n := sessions[a.ID]; n > 0 {
			inUse[a.ID] = n
			continue
		}
		finished = append(finished, a.ID)
	}
	return finished, inUse
}

// orderSuffixRE is an order written after a target's last colon.
var orderSuffixRE = regexp.MustCompile(`^-?[0-9]+$`)

// ParseAliasTargets reads target specs, ID or ID:ORDER, as `wt-model alias
// set --target` and the TUI's Aliases tab both do (one parser, so the two
// cannot drift). A value that names a registry model whole is that model (an
// ollama tag holds a colon: ollama/qwen3:8b). Otherwise an all-digit suffix
// after the last colon is the order, which must be from 1, and is split off
// only when what is left is itself a registry model (#691): a half-typed tag
// such as ollama/qwen3:8 is refused whole, naming the value as typed, not
// read as order 8 of a model that does not exist. A target given twice is
// refused.
func ParseAliasTargets(cfg *config.Config, specs []string) ([]config.AliasTarget, error) {
	var out []config.AliasTarget
	for _, spec := range specs {
		spec = strings.TrimSpace(spec)
		if spec == "" {
			return nil, errors.New("--target is empty: pass a registry model id")
		}
		t := config.AliasTarget{Model: spec}
		if config.IndexModelByID(cfg.Models, spec) < 0 {
			if i := strings.LastIndex(spec, ":"); i > 0 && orderSuffixRE.MatchString(spec[i+1:]) {
				if config.IndexModelByID(cfg.Models, spec[:i]) < 0 {
					return nil, fmt.Errorf("--target %s: not a registry model (an order is written ID:ORDER with a registered ID)", spec)
				}
				n, err := strconv.Atoi(spec[i+1:])
				if err != nil || n < 1 {
					return nil, fmt.Errorf("--target %s: the order must be a whole number from 1", spec)
				}
				t = config.AliasTarget{Model: spec[:i], Order: n}
			}
		}
		if slices.ContainsFunc(out, func(o config.AliasTarget) bool { return o.Model == t.Model }) {
			return nil, fmt.Errorf("--target %s: target %s is given more than once", spec, t.Model)
		}
		out = append(out, t)
	}
	return out, nil
}

// AliasTargetsText is a's targets in the syntax ParseAliasTargetsText reads:
// "model:order, model:order", the order written for every target (a
// position the file leaves out is its 1-based place).
func AliasTargetsText(cfg *config.Config, a config.Alias) string {
	ts := cfg.AliasTargets(a)
	parts := make([]string, 0, len(ts))
	for _, t := range filledOrders(ts) {
		parts = append(parts, t.Model+":"+strconv.Itoa(t.Order))
	}
	return strings.Join(parts, ", ")
}

// ParseAliasTargetsText reads the text AliasTargetsText writes (and any
// comma-separated ID[:ORDER] list) with ParseAliasTargets. Empty pieces
// between commas are ignored; no piece at all is an error.
func ParseAliasTargetsText(cfg *config.Config, text string) ([]config.AliasTarget, error) {
	var specs []string
	for _, p := range strings.Split(text, ",") {
		if p = strings.TrimSpace(p); p != "" {
			specs = append(specs, p)
		}
	}
	if len(specs) == 0 {
		return nil, errors.New("no targets: write model[:order], model[:order]")
	}
	return ParseAliasTargets(cfg, specs)
}

// WindowChange is what an alias set does to the window the alias declares
// (decision 7): Old is its window now (Had says the alias exists), New the
// window after (windows.Alias, a default target counting at 262144), 0 when
// there is none (a missing or native target). Shrinks is true when the alias
// exists with a window and the new one is smaller or none: the set then asks
// first, because client sessions keep the window they launched with. After
// and Alias are the config with the request in place and the alias as the
// reader reads it, for the dry run's rows.
type WindowChange struct {
	Old, New int
	// OldSource and NewSource say where each window comes from (empty for a
	// window of 0 or an alias that is not there yet).
	OldSource, NewSource windows.Source
	Had                  bool
	Shrinks              bool
	After                *config.Config
	Alias                config.Alias
}

// AliasWindowChange works out the window change of setting req over cfg. It
// is the one home of the shrink rule: `wt-model alias set` and the Aliases tab
// both ask it. cfg is not changed.
func AliasWindowChange(cfg *config.Config, req AliasRequest) WindowChange {
	w := WindowChange{}
	w.After, w.Alias = ConfigWithAlias(cfg, req)
	after, _ := windows.Alias(w.After, w.Alias)
	w.New, w.NewSource = after.Tokens, after.Source
	if old, ok := cfg.AliasByID(req.ID); ok {
		w.Had = true
		before, _ := windows.Alias(cfg, old)
		w.Old, w.OldSource = before.Tokens, before.Source
	}
	w.Shrinks = shrinks(w.Had, w.Old, w.New)
	return w
}

// AliasOverrideNote is the advice line for an alias override above what its
// targets can hold: "" unless the alias r leaves (its own ContextWindow, or
// the stored one when r names none) is larger than the smallest window over
// its targets (windows.Derived), else one sentence naming the limiting target.
// When that target states no window (its number is the default), the sentence
// says so rather than presenting the default as the target's window.
// It is a note, never a refusal: the owner may know better than the registry.
func AliasOverrideNote(cfg *config.Config, r AliasRequest) string {
	after, a := ConfigWithAlias(cfg, r)
	if a.ContextWindow <= 0 {
		return ""
	}
	derived, limiting := windows.Derived(after, a)
	if derived.Tokens <= 0 || a.ContextWindow <= derived.Tokens {
		return ""
	}
	if derived.Source == windows.SourceDefault {
		// The limiting target states no window: its 262,144 is a guess, so the
		// note says so and points at the fix instead of calling it the target's.
		// The Aliases tab shows the same note and has no flags, so the fix
		// names both places a model's window is set, neither as a command line
		// to type.
		return fmt.Sprintf("%s: %s is above the default %s that target %s rests on (it states no window); if it holds more, set that model's context window in the Models tab form or with `wt-model model edit`",
			r.ID, groupDigits(a.ContextWindow), groupDigits(derived.Tokens), limiting)
	}
	return fmt.Sprintf("%s: %s is above target %s at %s; a session may compact too late on it",
		r.ID, groupDigits(a.ContextWindow), limiting, groupDigits(derived.Tokens))
}

// groupDigits is n with a comma between each group of three digits.
func groupDigits(n int) string {
	s := strconv.Itoa(n)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

// WindowText is a window for a line: its tokens, or - when unknown.
func WindowText(w int) string {
	if w <= 0 {
		return "-"
	}
	return strconv.Itoa(w)
}

// WindowCell is a window as a table cell: abbreviated (windows.Short: 262k,
// 1M), with a * after one that rests on the default and - when unknown. The
// two admin tabs' CONTEXT columns draw it; a sentence uses WindowText or
// WindowMarked, which keep the exact number.
func WindowCell(w int, src windows.Source) string {
	if w <= 0 {
		return "-"
	}
	if src == windows.SourceDefault {
		return windows.Short(w) + "*"
	}
	return windows.Short(w)
}

// WindowMarked is WindowText with a * after a window that rests on the default
// (windows.SourceDefault), the marker the picker's CTX column uses: the number
// is a guess, not a stated window.
func WindowMarked(w int, src windows.Source) string {
	if w > 0 && src == windows.SourceDefault {
		return WindowText(w) + "*"
	}
	return WindowText(w)
}

// ShrinkSentence is the sentence that precedes the question a shrinking set
// asks, in the CLI's and the tab's own words. sessions is the number of
// client sessions using the alias, or negative when they could not be read
// (the sentence then says nothing of them). A window resting on the default
// carries the same * as the dry run and the CONTEXT column. Its numbers are
// grouped (262,144), as AliasOverrideNote's are, since the two are read
// together on one question.
func (w WindowChange) ShrinkSentence(id string, sessions int) string {
	grouped := func(n int, src windows.Source) string {
		if n <= 0 {
			return "-"
		}
		if src == windows.SourceDefault {
			return groupDigits(n) + "*"
		}
		return groupDigits(n)
	}
	s := fmt.Sprintf("%s's context window would go from %s to %s tokens", id, grouped(w.Old, w.OldSource), grouped(w.New, w.NewSource))
	if sessions >= 0 {
		s += fmt.Sprintf("; %d client session(s) use it and keep the window they launched with", sessions)
	}
	return s
}
