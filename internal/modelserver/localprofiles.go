package modelserver

import (
	"slices"
	"strings"

	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/litellm"
	"github.com/ohanaverse/wt/internal/profiles"
)

// profileFilter decides which profiles a local-only token may see. It reads the
// registry only: a client waits two seconds for its profiles and keeps the copy
// it gets, so the answer must not wait for, or change with, a probe. A model
// that is not registered is therefore judged by its spelling (mayBeUsable).
type profileFilter struct {
	cfg *config.Config
	// All in lower case. ids and names are what the models and aliases the
	// token may not use are called, by wt and by their providers; allowed is
	// both for those it may use. A string in allowed is in neither other list.
	ids, names, allowed []string
}

func newProfileFilter(cfg *config.Config) profileFilter {
	f := profileFilter{cfg: cfg}
	add := func(id, name string) {
		if mayBeLocal(cfg, id) {
			f.allowed = append(f.allowed, strings.ToLower(id), strings.ToLower(name))
			return
		}
		f.ids = append(f.ids, strings.ToLower(id))
		f.names = append(f.names, strings.ToLower(name))
	}
	for _, m := range cfg.Models {
		name := m.ModelName
		if p := cfg.ProviderByID(m.ProviderID); m.Native || p != nil && p.Auth.Type == "native" {
			name = "" // often a plain word, such as "opus"
		}
		add(m.ID, name)
	}
	for _, a := range cfg.Aliases {
		add(a.ID, "")
		add(a.RedirectTo, "")
		for _, t := range a.Targets {
			add(t.Model, "")
		}
	}
	drop := func(s string) bool { return s == "" || slices.Contains(f.allowed, s) }
	f.ids, f.names = slices.DeleteFunc(f.ids, drop), slices.DeleteFunc(f.names, drop)
	return f
}

// Slot reports whether a slot profile assigns at least one model, only allowed
// ones, and names no other model in what it sets.
func (f profileFilter) Slot(p profiles.SlotProfile) bool {
	for slot, id := range p.Slots {
		if !mayBeUsable(f.cfg, id) || f.has(slot, f.ids) {
			return false
		}
	}
	return len(p.Slots) > 0 && !f.has(p.Agent, f.ids) && !f.has(p.Name, f.ids) && !f.has(p.Default, f.ids) &&
		!f.inSettings(p.Env, p.Args, p.Wrapper, p.ConfigContent)
}

// Auto is an automatic profile as a local-only token may see it, false when it
// may not: it matches a model that is not allowed, a provider or a location
// that is not local, or names another model in what it sets.
func (f profileFilter) Auto(p profiles.Profile) (profiles.Profile, bool) {
	if f.has(p.Agent, f.ids) || f.inSettings(p.Env, p.Args, p.Wrapper, p.ConfigContent, p.ConfigDefaults) {
		return p, false
	}
	// Only the field Match names has an effect; another may name anything.
	location, prov, model := p.Location, p.Provider, p.Model
	p.Location, p.Provider, p.Model = "", "", ""
	switch p.Match {
	case "location":
		p.Location = location
		return p, location == string(config.LocationLocal)
	case "provider":
		p.Provider = prov
		return p, f.provider(prov)
	case "model":
		p.Model = model
		return p, mayBeUsable(f.cfg, model)
	}
	return p, false
}

// provider reports whether id is a local provider, or the provider of some
// allowed model or, for aliases, of some allowed alias.
func (f profileFilter) provider(id string) bool {
	if id == config.AliasProvider {
		return slices.ContainsFunc(f.cfg.Aliases, func(a config.Alias) bool { return servedAliasID(a.ID) && mayBeLocal(f.cfg, a.ID) })
	}
	return litellm.LocalModel(f.cfg, config.Model{ProviderID: id, ModelName: "any"}) ||
		slices.ContainsFunc(f.cfg.Models, func(m config.Model) bool { return m.ProviderID == id && mayBeLocal(f.cfg, m.ID) })
}

// inSettings reports whether anything a profile sets names a hidden model.
func (f profileFilter) inSettings(env map[string]string, args []string, w *profiles.WrapperSpec, tables ...map[string]any) bool {
	for k, v := range env {
		if f.inKey(k) || f.inValue(v) {
			return true
		}
	}
	if w != nil && (f.inValue(w.Binary) || slices.ContainsFunc(w.ArgsTemplate, f.inValue)) {
		return true
	}
	return slices.ContainsFunc(args, f.inValue) || slices.ContainsFunc(tables, func(t map[string]any) bool { return f.inTOML(t) })
}

// inTOML is inValue and inKey over a decoded TOML value.
func (f profileFilter) inTOML(v any) bool {
	switch v := v.(type) {
	case string:
		return f.inValue(v)
	case map[string]any:
		for k, e := range v {
			if f.inKey(k) || f.inTOML(e) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(v, f.inTOML)
	case []map[string]any:
		return slices.ContainsFunc(v, func(e map[string]any) bool { return f.inTOML(e) })
	}
	return false
}

func (f profileFilter) inValue(s string) bool { return f.has(s, f.ids) || f.has(s, f.names) }

// inKey is inValue for a key, where a provider's name must be the whole key:
// one is often a common word, and so is a setting.
func (f profileFilter) inKey(s string) bool {
	return f.has(s, f.ids) || slices.Contains(f.names, strings.ToLower(s))
}

// has reports whether s names one of hidden, other than as a part of an allowed
// name: "x" in "omlx/x:20b" is not the cloud model x.
func (f profileFilter) has(s string, hidden []string) bool {
	s = strings.ToLower(s)
	var ok [][2]int // where allowed names are, looked up when first needed
	for _, h := range hidden {
		for _, at := range nameSpans(s, h) {
			if ok == nil {
				ok = [][2]int{}
				for _, a := range f.allowed {
					ok = append(ok, nameSpans(s, a)...)
				}
			}
			if !slices.ContainsFunc(ok, func(a [2]int) bool { return a[0] <= at[0] && at[1] <= a[1] }) {
				return true
			}
		}
	}
	return false
}

// nameSpans is where name stands in s as a name of its own, not as a part of a
// longer word: "kimi-k2" is in "vendor/kimi-k2:free", not in "kimi-k2.5".
func nameSpans(s, name string) (spans [][2]int) {
	if name == "" {
		return nil
	}
	for from := 0; ; {
		i := strings.Index(s[from:], name)
		if i < 0 {
			return spans
		}
		start := from + i
		end := start + len(name)
		// Dots that end a sentence are no part of the word before them.
		rest := strings.TrimLeft(s[end:], ".")
		if (start == 0 || !nameByte(s[start-1])) && (rest == "" || !nameByte(rest[0])) {
			spans = append(spans, [2]int{start, end})
		}
		from = start + 1
	}
}

// nameByte reports whether c, in lower case, continues a model name's word.
func nameByte(c byte) bool {
	return 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '.' || c == '_' || c == '-'
}
