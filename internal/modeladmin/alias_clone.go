package modeladmin

import (
	"errors"
	"fmt"
	"slices"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
)

// CloneFrom is the edit behind `wt-model alias set <alias> --from <src>`
// (#806): the alias's whole list becomes keep (each target at its own order)
// followed by the targets of the alias src that keep does not hold, src's
// groups renumbered to consecutive orders starting at offset+1, as the tab's
// sync renumbers them (appendSource), sorted by order with keep first among
// equal orders. The alias's own list (cur) is replaced, not read. src is read
// from the cfg the edit is handed (under the lock, the fresh source); a
// source that is a redirect (`alias rename`) gives the targets of the alias
// it redirects to, as `alias list` shows them. It refuses a negative offset,
// a kept order below 1, a source that resolves to the alias itself and a
// source that cannot be a sync source (missing, malformed, without targets).
// No window is part of it: the alias keeps its own context_window. It is
// pure and changes neither its inputs nor the source.
func CloneFrom(src string, offset int, keep []config.AliasTarget) AliasEdit {
	return func(cfg *config.Config, id string, _ []config.AliasTarget) ([]config.AliasTarget, error) {
		if offset < 0 {
			return nil, errors.New("an order offset must be a whole number from 0")
		}
		if slices.ContainsFunc(keep, func(t config.AliasTarget) bool { return t.Order < 1 }) {
			return nil, errors.New("a kept target's order must be a whole number from 1")
		}
		from := src
		if a, ok := cfg.AliasByID(src); ok && a.RedirectTo != "" {
			from = a.RedirectTo
		}
		switch {
		case from == id && from == src:
			return nil, fmt.Errorf("alias %s cannot be set from itself", id)
		case from == id:
			return nil, fmt.Errorf("alias %s cannot be set from itself (%s redirects to it)", id, src)
		}
		ts, err := syncSource(cfg, from)
		if err != nil {
			return nil, err
		}
		return byOrder(appendSource(keep, ts, offset)), nil
	}
}
