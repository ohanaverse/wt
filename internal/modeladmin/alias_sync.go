package modeladmin

import (
	"fmt"
	"slices"
	"strings"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
)

// Sync keeps an alias's first group (for a claude-* alias, the Claude
// subscription models) and gives it the targets of another alias after them.
// SyncFrom is the AliasEdit, run under the registry lock over the fresh
// source; SyncPlan is the client-side planner the Aliases tab calls first, to
// show a diff and to build the request whose Approved and ApprovedFrom lists
// bind the write.

// lowestGroup is the targets of cur (orders filled) that share the lowest
// order, in list order, and that order. ok is false for an empty list.
func lowestGroup(cur []config.AliasTarget) (group []config.AliasTarget, order int, ok bool) {
	if len(cur) == 0 {
		return nil, 0, false
	}
	order = cur[0].Order
	for _, t := range cur {
		order = min(order, t.Order)
	}
	for _, t := range cur {
		if t.Order == order {
			group = append(group, t)
		}
	}
	return group, order, true
}

// syncSource is the targets of the alias src in cfg, with orders filled and
// sorted by order (list position among equal orders), or why src cannot be a
// sync source.
func syncSource(cfg *config.Config, src string) ([]config.AliasTarget, error) {
	refuse := func(reason string) error {
		return fmt.Errorf("alias %s cannot be a sync source: %s", src, reason)
	}
	a, ok := cfg.AliasByID(src)
	switch {
	case !ok:
		return nil, refuse("it does not exist")
	case a.RedirectTo != "":
		return nil, refuse("it is a redirect to " + a.RedirectTo)
	case a.Malformed != "":
		return nil, refuse("it is malformed (" + a.Malformed + ")")
	case len(a.Targets) == 0:
		return nil, refuse("it has no targets")
	}
	return byOrder(filledOrders(a.Targets)), nil
}

// SyncFrom is the edit that keeps the lowest-order group of the alias whole
// and appends the targets of the alias src after it. src is read from the cfg
// the edit is handed (under the lock, the fresh source). A source target
// already in the kept group is skipped; the rest are renumbered to start at
// the kept group's order plus 1, the source's groups compressed to consecutive
// orders (a gap in the source does not survive, and a source group skipped in
// full leaves no gap). The alias's other targets are dropped. It refuses a
// source that is missing, a redirect, malformed or without targets, and an
// alias with no first group to keep. It is pure and changes neither cur nor
// the source.
func SyncFrom(src string) AliasEdit {
	return func(cfg *config.Config, id string, cur []config.AliasTarget) ([]config.AliasTarget, error) {
		kept, keptOrder, ok := lowestGroup(filledOrders(cur))
		if !ok {
			return nil, fmt.Errorf("alias %s has no first group to keep", id)
		}
		from, err := syncSource(cfg, src)
		if err != nil {
			return nil, err
		}
		return appendSource(kept, from, keptOrder), nil
	}
}

// appendSource is kept followed by the targets of from (orders filled, sorted
// by order) that kept does not hold, each of from's groups renumbered to
// consecutive orders starting at base+1: a gap in from does not survive, and
// a group skipped in full leaves no gap. It is the one renumbering of the
// tab's sync (SyncFrom) and `alias set --from` (CloneFrom). Neither input is
// changed.
func appendSource(kept, from []config.AliasTarget, base int) []config.AliasTarget {
	out := slices.Clone(kept)
	order, last := base, 0
	for _, t := range from {
		if slices.ContainsFunc(kept, func(k config.AliasTarget) bool { return k.Model == t.Model }) {
			continue
		}
		if t.Order != last {
			order++
			last = t.Order
		}
		out = append(out, config.AliasTarget{Model: t.Model, Order: order})
	}
	return out
}

// SyncKind says what a sync does to one target, decided by model id against
// the destination's old list.
type SyncKind int

const (
	// SyncSame is a target in the old and new lists at the same order that is
	// not in the kept group.
	SyncSame SyncKind = iota
	// SyncKept is a target of the kept (lowest-order) group.
	SyncKept
	// SyncRemoved is a target only in the old list.
	SyncRemoved
	// SyncAdded is a target only in the new list.
	SyncAdded
	// SyncMoved is a target in both lists at different orders.
	SyncMoved
)

// SyncLine is one target of a sync diff. Order is the target's order in the
// list the line belongs to (the new list, or the old one for SyncRemoved);
// WasOrder is the old order, set for SyncMoved only.
type SyncLine struct {
	Kind     SyncKind
	Model    string
	Order    int
	WasOrder int
}

// SyncDiff is what a sync would do. Lines run kept first, then the other
// new-list lines in new-list order, then the removed ones in old order. Notes
// are warnings for the person. Changed is false when the new list equals the
// old.
type SyncDiff struct {
	Lines   []SyncLine
	Notes   []string
	Changed bool
}

// noSubscriptionNote is the note for a sync that keeps no Claude
// subscription model.
const noSubscriptionNote = "nothing is kept from a Claude subscription model"

// syncDiff is the diff from old (the destination's list, orders filled) to
// next (the resolved list): targetDiff with the destination's lowest group
// kept, and the note when that group holds no Claude subscription model.
func syncDiff(cfg *config.Config, old, next []config.AliasTarget) SyncDiff {
	kept, _, _ := lowestGroup(old)
	d := targetDiff(old, next, kept)
	subscription := false
	for _, t := range kept {
		for _, m := range cfg.Models {
			if m.ID == t.Model && config.IsSubscriptionProvider(m.ProviderID) {
				subscription = true
			}
		}
	}
	if !subscription {
		d.Notes = append(d.Notes, noSubscriptionNote)
	}
	return d
}

// AliasEditDiff is the delta from the targets alias id holds in cfg (none for
// an alias cfg does not have; a redirect's are its target alias's) to next,
// both with omitted orders filled: what `alias target add|rm|mv` and `alias
// set --from` print in a dry run. No group is kept and there are no notes.
func AliasEditDiff(cfg *config.Config, id string, next []config.AliasTarget) SyncDiff {
	var old []config.AliasTarget
	if a, ok := cfg.AliasByID(id); ok {
		old = filledOrders(cfg.AliasTargets(a))
	}
	return targetDiff(old, filledOrders(next), nil)
}

// targetDiff is the lines from old to next (both with orders filled): the
// kept targets first, then the other new-list lines in new-list order, then
// the removed ones in old order; Changed is false when the two lists mean the
// same.
func targetDiff(old, next, kept []config.AliasTarget) SyncDiff {
	var d SyncDiff
	inKept := func(model string) bool {
		return slices.ContainsFunc(kept, func(t config.AliasTarget) bool { return t.Model == model })
	}
	oldOrder := func(model string) (int, bool) {
		if i := targetIndex(old, model); i >= 0 {
			return old[i].Order, true
		}
		return 0, false
	}
	for _, t := range kept {
		d.Lines = append(d.Lines, SyncLine{Kind: SyncKept, Model: t.Model, Order: t.Order})
	}
	for _, t := range next {
		if inKept(t.Model) {
			continue
		}
		was, had := oldOrder(t.Model)
		switch {
		case !had:
			d.Lines = append(d.Lines, SyncLine{Kind: SyncAdded, Model: t.Model, Order: t.Order})
		case was == t.Order:
			d.Lines = append(d.Lines, SyncLine{Kind: SyncSame, Model: t.Model, Order: t.Order})
		default:
			d.Lines = append(d.Lines, SyncLine{Kind: SyncMoved, Model: t.Model, Order: t.Order, WasOrder: was})
		}
	}
	for _, t := range byOrder(slices.Clone(old)) {
		if targetIndex(next, t.Model) < 0 {
			d.Lines = append(d.Lines, SyncLine{Kind: SyncRemoved, Model: t.Model, Order: t.Order})
		}
	}
	d.Changed = !slices.Equal(effectiveTargets(old), effectiveTargets(next))
	return d
}

// SyncPlan plans a sync of dest from src over cfg: the request to hand to
// SetAlias (the edit SyncFrom(src), with Approved set to the list planned so
// the write refuses when the lock produces another, and ApprovedFrom set to
// the destination list it was planned from, so the write also refuses when the
// alias changed in a tail the sync drops, which the result alone cannot show;
// no ContextWindow, so the alias's own window is kept) and the diff to show. The result is also run
// through CheckAlias, whose error is returned with no diff. It refuses
// syncing an alias from itself, a dest that is missing, a redirect or
// malformed, and a source SyncFrom refuses. The wording is the tab's: it has
// no flags.
func SyncPlan(cfg *config.Config, dest, src string) (AliasRequest, SyncDiff, error) {
	if dest == src {
		return AliasRequest{}, SyncDiff{}, fmt.Errorf("alias %s cannot be synced from itself", dest)
	}
	a, ok := cfg.AliasByID(dest)
	switch {
	case !ok:
		return AliasRequest{}, SyncDiff{}, fmt.Errorf("alias %s does not exist", dest)
	case a.RedirectTo != "":
		return AliasRequest{}, SyncDiff{}, fmt.Errorf("alias %s is a redirect to %s; sync %s instead", dest, a.RedirectTo, a.RedirectTo)
	case a.Malformed != "":
		return AliasRequest{}, SyncDiff{}, fmt.Errorf("alias %s is malformed (%s): open it with enter to repair it first", dest, a.Malformed)
	}
	edit := SyncFrom(src)
	resolved, err := ResolveRequest(cfg, AliasRequest{ID: dest, Edit: edit})
	if err != nil {
		return AliasRequest{}, SyncDiff{}, err
	}
	if err := CheckAlias(cfg, resolved); err != nil {
		return AliasRequest{}, SyncDiff{}, err
	}
	old := filledOrders(a.Targets)
	diff := syncDiff(cfg, old, resolved.Targets)
	return AliasRequest{ID: dest, Edit: edit, Approved: slices.Clone(resolved.Targets), ApprovedFrom: slices.Clone(old)}, diff, nil
}

// SyncSources lists the aliases that could be the source of a sync of dest:
// every other alias that is not a redirect, not malformed and holds at least
// one target, in file order.
func SyncSources(cfg *config.Config, dest string) []string {
	var out []string
	for _, a := range cfg.Aliases {
		if a.ID != dest && a.RedirectTo == "" && a.Malformed == "" && len(a.Targets) > 0 {
			out = append(out, a.ID)
		}
	}
	return out
}

// SuggestSyncSource is the source a sync of dest should start on: alias/open-pro
// for a destination whose id names fable or opus, alias/open-flash for sonnet
// or haiku, when that alias is among sources; "" otherwise.
func SuggestSyncSource(dest string, sources []string) string {
	id := strings.ToLower(dest)
	want := ""
	switch {
	case strings.Contains(id, "fable") || strings.Contains(id, "opus"):
		want = "alias/open-pro"
	case strings.Contains(id, "sonnet") || strings.Contains(id, "haiku"):
		want = "alias/open-flash"
	}
	if want != "" && slices.Contains(sources, want) {
		return want
	}
	return ""
}
