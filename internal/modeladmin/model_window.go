package modeladmin

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/windows"
)

// AliasShrink is one alias whose declared window a model edit makes smaller
// (#808): its id and the window change, judged by the same rule an alias
// write is (WindowChange.Shrinks).
type AliasShrink struct {
	ID string
	WindowChange
}

// ModelWindowShrinks lists every alias in cfg whose window (windows.Alias:
// its own override, else the smallest over its targets; a redirect one hop
// away) would get smaller, or go, if model id's context_window became window
// (0 clears the key, as Fields.ContextWindow does). The order is cfg's. It is
// empty for a nil window, an id cfg does not hold, a native or a
// claude-subscription model (an alias targets neither, and neither has a
// window an alias reads), and an edit that leaves every alias's window as it
// is or larger. cfg is not changed.
func ModelWindowShrinks(cfg *config.Config, id string, window *int) []AliasShrink {
	if cfg == nil || window == nil {
		return nil
	}
	i := config.IndexModelByID(cfg.Models, id)
	if i < 0 || cfg.Models[i].Native {
		return nil
	}
	if config.IsSubscriptionProvider(cfg.Models[i].ProviderID) && *window <= 0 {
		return nil // Edit refuses clearing a subscription model's window
	}
	after := *cfg
	after.Models = slices.Clone(cfg.Models)
	after.Models[i].ContextWindow = config.ContextTokens(max(*window, 0))
	var out []AliasShrink
	for _, a := range cfg.Aliases {
		before, _ := windows.Alias(cfg, a)
		next, _ := windows.Alias(&after, a)
		w := WindowChange{Old: before.Tokens, New: next.Tokens, OldSource: before.Source, NewSource: next.Source, Had: true, Alias: a, After: &after}
		w.Shrinks = shrinks(w.Had, w.Old, w.New)
		if w.Shrinks {
			out = append(out, AliasShrink{ID: a.ID, WindowChange: w})
		}
	}
	return out
}

// ModelShrinkSentences is one sentence per shrink (WindowChange.ShrinkSentence),
// with the alias's client session count from sessions; a nil map (the
// sessions could not be read, or there is no server) gives no count. show
// makes an id printable (the tab's visible; the command passes it through).
func ModelShrinkSentences(shrinks []AliasShrink, sessions map[string]int, show func(string) string) []string {
	out := make([]string, 0, len(shrinks))
	for _, s := range shrinks {
		count := -1
		if sessions != nil {
			count = sessions[s.ID]
		}
		out = append(out, s.ShrinkSentence(show(s.ID), count))
	}
	return out
}

// ErrWindowChanged is what ModelShrinkGuard's refusal wraps: the registry
// changed between the question and the write, so the edit would shrink an
// alias window nobody approved. A caller that keeps its own copy of the
// registry (the Models tab) reads it again on this error, so the rerun the
// refusal asks for is judged on the registry as it is now.
var ErrWindowChanged = errors.New("the window changed since the check; nothing was changed, rerun")

// ModelShrinkGuard is the shrink check of a model edit run again inside the
// registry write (#808), as ShrinkGuard is for an alias write: the question
// was asked over a registry read before the lock, so a concurrent change
// could make the edit shrink an alias nobody was asked about. Under the lock
// it recomputes the shrinks over the document and refuses any that is not
// exactly one approved (same alias, same old and new window), unless
// acceptSmaller was given (the CLI's --accept-smaller-window). An approved
// shrink that no longer happens is fine. Refusing, not re-asking, keeps a
// prompt out of the lock; it is pure (the apply may run up to three times).
func ModelShrinkGuard(id string, window *int, acceptSmaller bool, approved []AliasShrink) func(*config.Config) error {
	return func(c *config.Config) error {
		if acceptSmaller {
			return nil
		}
		for _, s := range ModelWindowShrinks(c, id, window) {
			j := slices.IndexFunc(approved, func(a AliasShrink) bool { return a.ID == s.ID })
			if j >= 0 && approved[j].Old == s.Old && approved[j].New == s.New {
				continue
			}
			was := "nothing was approved for it"
			if j >= 0 {
				was = fmt.Sprintf("you approved %s to %s", WindowText(approved[j].Old), WindowText(approved[j].New))
			} else if len(approved) == 0 {
				was = "nothing was approved"
			}
			return fmt.Errorf("%s's context window would now go from %s to %s tokens (%s); %w",
				s.ID, WindowText(s.Old), WindowText(s.New), was, ErrWindowChanged)
		}
		return nil
	}
}

// shrinks is the one shrink rule (decision 7): the alias exists with a
// window, and the new one is smaller or none.
func shrinks(had bool, old, next int) bool {
	return had && old > 0 && (next <= 0 || next < old)
}

// ModelShrinkQuestion is the question a model edit asks before it shrinks
// the aliases in sentences: one line per alias under a heading naming the
// model, then ask.
func ModelShrinkQuestion(id string, sentences []string, ask string) string {
	return fmt.Sprintf("Changing %s's context window makes %d alias window(s) smaller:\n  %s\n%s",
		id, len(sentences), strings.Join(sentences, "\n  "), ask)
}

// RegistryWindowShrinks is ModelWindowShrinks over the registry file as the
// write's own guard reads it (RegistryDoc.RefConfig, without the lock), so a
// command's question and ModelShrinkGuard judge the same windows, and a
// registry that fails validation (the edit may be its repair) is still
// judged. Nothing for a nil window; the file's read error otherwise.
func RegistryWindowShrinks(id string, window *int) ([]AliasShrink, error) {
	if window == nil {
		return nil, nil
	}
	d, err := config.ReadRegistryDoc()
	if err != nil {
		return nil, err
	}
	return ModelWindowShrinks(d.RefConfig(), id, window), nil
}
