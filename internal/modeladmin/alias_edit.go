package modeladmin

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tomlw"
)

// AliasEdit changes an alias's targets from what the registry holds when the
// writer runs it: cfg is the registry as the caller holds it (the locked
// document when the writer calls it), id the alias being edited (so an edit
// words its own errors), cur the alias's stored targets with every omitted
// order filled with its 1-based position. It returns the whole new list. The
// writer may call it up to three times (config.UpdateRegistry), so it must be
// pure: no prompt, no write, no state kept between calls.
type AliasEdit func(cfg *config.Config, id string, cur []config.AliasTarget) ([]config.AliasTarget, error)

// ResolveRequest is a copy of r with its Targets filled, for the callers that
// need them before the write (a plan, a diff) and for the writer over the
// document it holds under the lock. Edit, KeepTargets, Approved and
// ApprovedFrom are left as they were, so the writer resolves again over its
// own document.
//
//   - KeepTargets: as KeepStoredTargets.
//   - Edit: the alias's stored targets (with KeepStoredTargets' refusals: a
//     missing alias, a redirect, targets that cannot be trusted), refused when
//     ApprovedFrom is set and they differ from it by (model, effective order),
//     passed through Edit; then, when Approved is set and the result differs
//     from it the same way, the request is refused too. Either refusal means
//     the alias changed since the person approved the diff, and both say so in
//     the same words.
//   - neither: r unchanged.
//
// KeepTargets together with Edit is an error. r's own Targets are never read
// for an Edit request, and r is not changed.
func ResolveRequest(cfg *config.Config, r AliasRequest) (AliasRequest, error) {
	switch {
	case r.KeepTargets && r.Edit != nil:
		return r, errors.New("AliasRequest: KeepTargets and Edit are exclusive")
	case r.KeepTargets:
		return KeepStoredTargets(cfg, r)
	case r.Edit == nil:
		return r, nil
	}
	kept, err := KeepStoredTargets(cfg, r)
	if err != nil {
		return r, err
	}
	cur := filledOrders(kept.Targets)
	changed := fmt.Errorf("alias %s changed since the diff was made; nothing was changed", r.ID)
	if r.ApprovedFrom != nil && !slices.Equal(effectiveTargets(cur), effectiveTargets(r.ApprovedFrom)) {
		return r, changed
	}
	targets, err := r.Edit(cfg, r.ID, cur)
	if err != nil {
		return r, err
	}
	if r.Approved != nil && !slices.Equal(effectiveTargets(targets), effectiveTargets(r.Approved)) {
		return r, changed
	}
	r.Targets = targets
	return r, nil
}

// writeRows is the target rows to write for r over d, the document the writer
// holds. A plain request writes its targets as given (targetRows). An Edit
// request's targets come from the stored list with every omitted order filled
// in (the reader gives an omitted order its position, so cfg cannot tell the
// file's spelling: d's own rows are read), and writing them as given would
// add an order key to each row the edit never touched. A row keeps its stored
// spelling (no order key) when the file stores that model without one and its
// order is its position in the new list, which is what an omitted order reads
// as.
func (r AliasRequest) writeRows(d *config.RegistryDoc) []map[string]any {
	rows := r.targetRows()
	if r.Edit == nil {
		return rows
	}
	bare := map[string]bool{}
	for _, a := range d.Aliases() {
		if id, _ := a.Get("id"); id != r.ID {
			continue
		}
		v, _ := a.Get("targets")
		list, _ := v.([]any)
		for _, e := range list {
			row, ok := e.(*tomlw.Table)
			if !ok {
				continue
			}
			model, _ := row.Get("model")
			if m, ok := model.(string); ok && !row.Has("order") {
				bare[m] = true
			}
		}
	}
	for i, t := range r.Targets {
		if t.Order == i+1 && bare[t.Model] {
			delete(rows[i], "order")
		}
	}
	return rows
}

// editIsNoOp reports whether r is an Edit request whose result the alias in
// cfg already holds (by model and effective order), so the targets are left
// as the file spells them, as a window-only request leaves them.
func (r AliasRequest) editIsNoOp(cfg *config.Config) bool {
	return r.Edit != nil && AliasTargetsEqual(cfg, r.ID, r.Targets)
}

// byOrder sorts ts by order, keeping the list position among equal orders,
// which is the (order, position) order the per-target edits return.
func byOrder(ts []config.AliasTarget) []config.AliasTarget {
	slices.SortStableFunc(ts, func(a, b config.AliasTarget) int { return cmp.Compare(a.Order, b.Order) })
	return ts
}

// targetIndex is the position of model in ts, or -1.
func targetIndex(ts []config.AliasTarget, model string) int {
	return slices.IndexFunc(ts, func(t config.AliasTarget) bool { return t.Model == model })
}

// AddTarget is the edit that adds one target to the alias. spec is
// model[:order], read by ParseAliasTargets (so a model id that itself ends in
// :digits, like ollama/qwen3:8, is taken whole when the registry has it); with
// no order the target joins the highest order the alias holds (1 for an alias
// holding none). It refuses a bad ID:ORDER and a model the alias already
// holds. A bare id the registry does not know passes: CheckAlias refuses it
// (it names no model) in the one wording every writer shares.
func AddTarget(spec string) AliasEdit {
	return func(cfg *config.Config, id string, cur []config.AliasTarget) ([]config.AliasTarget, error) {
		spec := strings.TrimSpace(spec)
		if spec == "" {
			return nil, errors.New("a target is empty: name a registry model")
		}
		parsed, err := ParseAliasTargets(cfg, []string{spec})
		if err != nil {
			// The parser words its refusals for the command's --target flag;
			// the edit's callers have no such flag.
			return nil, errors.New(strings.TrimPrefix(err.Error(), "--target "))
		}
		t := parsed[0]
		if targetIndex(cur, t.Model) >= 0 {
			return nil, fmt.Errorf("target %s is already in %s", t.Model, id)
		}
		if t.Order < 1 {
			t.Order = 1
			for _, c := range cur {
				t.Order = max(t.Order, c.Order)
			}
		}
		return byOrder(append(slices.Clone(cur), t)), nil
	}
}

// RemoveTarget is the edit that drops model from the alias, returning the rest
// in (order, position) order (byOrder). It refuses a model the alias does not
// hold. Removing the only target is not its refusal: it returns the empty list
// and CheckAlias refuses it in the writer's words.
func RemoveTarget(model string) AliasEdit {
	return func(_ *config.Config, id string, cur []config.AliasTarget) ([]config.AliasTarget, error) {
		i := targetIndex(cur, model)
		if i < 0 {
			return nil, fmt.Errorf("target %s is not in %s", model, id)
		}
		out := slices.Clone(cur)
		return byOrder(slices.Delete(out, i, i+1)), nil
	}
}

// MoveTarget is the edit that gives model the order n. Gaps between orders and
// joining an existing group are both allowed; moving a target to the order it
// already has returns the list unchanged. It refuses an order below 1 and a
// model the alias does not hold.
func MoveTarget(model string, order int) AliasEdit {
	return func(_ *config.Config, id string, cur []config.AliasTarget) ([]config.AliasTarget, error) {
		if order < 1 {
			return nil, errors.New("an order must be a whole number from 1")
		}
		i := targetIndex(cur, model)
		if i < 0 {
			return nil, fmt.Errorf("target %s is not in %s", model, id)
		}
		out := slices.Clone(cur)
		out[i].Order = order
		return byOrder(out), nil
	}
}

// ChainEdits is the edit that runs edits in turn, each over the previous
// one's result (the first over cur), and stops at the first error, returned
// as it is: `wt-model alias target rm` removes several targets in one write
// this way. It is pure when every edit is.
func ChainEdits(edits ...AliasEdit) AliasEdit {
	return func(cfg *config.Config, id string, cur []config.AliasTarget) ([]config.AliasTarget, error) {
		out := cur
		for _, e := range edits {
			next, err := e(cfg, id, out)
			if err != nil {
				return nil, err
			}
			out = next
		}
		return out, nil
	}
}
