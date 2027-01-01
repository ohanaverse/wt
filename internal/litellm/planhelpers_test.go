package litellm

import (
	"slices"

	"github.com/ohanaverse/wt/internal/config"
)

// Empty reports whether the plan changes nothing.
func (p DBPlan) Empty() bool { return len(p.Add)+len(p.Update)+len(p.Delete) == 0 }

// Empty reports whether the plan changes nothing.
func (p AliasDBPlan) Empty() bool {
	return !slices.ContainsFunc(p.Aliases, func(a AliasRowPlan) bool { return !a.empty() })
}

// cleanAliasRows is dbModelsFromAlias under a clean subscription check.
func cleanAliasRows(cfg *config.Config, a config.Alias, live func(id string) bool, hashKey string) ([]DBModel, []AliasSkip) {
	return dbModelsFromAlias(cfg, a, live, hashKey, aliasSubClean)
}
