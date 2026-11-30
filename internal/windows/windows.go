// Package windows answers one question: how many tokens of context does a
// model have, for the places that must say so (a gateway slot, a LiteLLM
// route). The answer is a chain: the registry's context_window is still the
// only stated source (never a scorer's file, so a "largest_row" window, bug
// #470, can never be declared, and never an identity); a model that states none
// reads DefaultFloor, labelled as a default; an alias reads its own override,
// else the smallest over its targets. Every answer carries its provenance
// (Source). It imports only config.
package windows

import (
	"strconv"
	"strings"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
)

// Source says where a window came from.
type Source string

const (
	// SourceSet is a stated window: a model's registry context_window or an
	// alias's own override.
	SourceSet Source = "set"
	// SourceDerived is the smallest of several stated windows (an alias's).
	SourceDerived Source = "derived"
	// SourceDefault is the DefaultFloor guess, or an answer resting on one.
	SourceDefault Source = "default"
)

// DefaultFloor is the window a model with none stated reads.
const DefaultFloor = 262144

// Window is a context window in tokens with its provenance. The zero value is
// "no window".
type Window struct {
	Tokens int
	Source Source
}

// Effective is m's window: its stated registry value (SourceSet), else
// DefaultFloor (SourceDefault) for an absent, zero or malformed one. A native
// model's window belongs to its agent, so one that states none has no window
// (the zero Window).
func Effective(m config.Model) Window {
	if t := Model(m); t > 0 {
		return Window{t, SourceSet}
	}
	if m.Native {
		return Window{}
	}
	return Window{DefaultFloor, SourceDefault}
}

// Smallest is the smallest of ws. It is the zero Window for no members or any
// member without tokens (a minimum over the known members alone would
// over-state what a session can hold). Its Source is SourceDefault when a
// default member sits at the minimum, else SourceDerived; a member with an empty
// Source counts as stated.
func Smallest(ws ...Window) Window {
	if len(ws) == 0 {
		return Window{}
	}
	least := 0
	for _, w := range ws {
		if w.Tokens <= 0 {
			return Window{}
		}
		if least == 0 || w.Tokens < least {
			least = w.Tokens
		}
	}
	for _, w := range ws {
		if w.Tokens == least && w.Source == SourceDefault {
			return Window{least, SourceDefault}
		}
	}
	return Window{least, SourceDerived}
}

// Derived is the smallest effective window over every configured target of a
// and the target that sets it: on a tie, the first target whose own window
// is a default (the one that makes the answer "default"), else the first. A target that is missing,
// fails the row check or has no window gives the zero Window, naming that
// target. An alias with no targets reads (Window{}, "").
func Derived(cfg *config.Config, a config.Alias) (Window, string) {
	var ws []Window
	var limiting string
	var limitingDefault bool
	least := 0
	for _, t := range cfg.AliasTargets(a) {
		i := config.IndexModelByID(cfg.Models, t.Model)
		if i < 0 || cfg.CheckModelRow(t.Model) != nil {
			return Window{}, t.Model
		}
		w := Effective(cfg.Models[i])
		if w.Tokens <= 0 {
			return Window{}, t.Model
		}
		ws = append(ws, w)
		// On a tie the named target is a default one when there is one, so it
		// is the target that makes Smallest's answer "default".
		isDefault := w.Source == SourceDefault
		if limiting == "" || w.Tokens < least || w.Tokens == least && isDefault && !limitingDefault {
			least, limiting, limitingDefault = w.Tokens, t.Model, isDefault
		}
	}
	return Smallest(ws...), limiting
}

// Alias is the window an alias declares: its own override when set
// (SourceSet), else Derived. A redirect holds no override of its own and
// carries its target alias's, found one hop away as Config.AliasTargets finds
// its targets. The string is always Derived's limiting target, so a caller
// can say which target an override would have to respect.
func Alias(cfg *config.Config, a config.Alias) (Window, string) {
	w, limiting := Derived(cfg, a)
	override := a.ContextWindow
	if a.RedirectTo != "" {
		override = 0
		if t, ok := cfg.AliasByID(a.RedirectTo); ok && t.RedirectTo == "" {
			override = t.ContextWindow
		}
	}
	if override > 0 {
		return Window{override, SourceSet}, limiting
	}
	return w, limiting
}

// Model returns m's context window in tokens, 0 when unknown: the registry's
// context_window when it is positive, whatever m's location. An absent, zero
// or malformed value (the loader's config.MalformedContextTokens, -1) is
// unknown, and an unknown window is never filled in from a scorer's file: the
// window a model serves is the one its owner states.
func Model(m config.Model) int {
	if m.ContextWindow > 0 {
		return int(m.ContextWindow)
	}
	return 0
}

// Short formats a window for a table cell or a one-line summary: "262k",
// "1M", "1.5M", "512"; "-" for an unknown one (n <= 0). Powers of two read
// as their decimal neighbour (262144 is "262k", 1048576 is "1M"). It is the
// one formatter the picker's CTX column and `wt profile` share.
func Short(n int) string {
	switch {
	case n <= 0:
		return "-"
	case n < 1000:
		return strconv.Itoa(n)
	case n < 999500:
		return strconv.Itoa((n+500)/1000) + "k"
	}
	m := float64(n) / 1e6
	return strings.TrimSuffix(strconv.FormatFloat(m, 'f', 1, 64), ".0") + "M"
}
