package slotedit

import (
	"fmt"
	"slices"
	"strings"

	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
)

// The command-line half of a slot-profile edit, used on the model host by
// `wt-model profile slots add|set|rm|repoint` (ids from the registry; a
// session's `wt profile slots` writes are pointers to them): the flag
// parsing, the patch a set builds and the Apply options. The caller supplies
// the drivers (agentcaps.SlotDrivers) and the model ids, so this package
// links neither.

// ParseKV splits a repeated "key=value" flag into pairs, in order.
func ParseKV(flag string, vals []string) ([][2]string, error) {
	out := make([][2]string, 0, len(vals))
	for _, v := range vals {
		k, val, ok := strings.Cut(v, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("--%s %q: want KEY=VALUE", flag, v)
		}
		out = append(out, [2]string{k, val})
	}
	return out, nil
}

// ParseSlotFlags turns repeated --slot name=id values into a map, refusing a
// slot agent does not declare (d.Slots) and a slot given twice.
func ParseSlotFlags(d profiles.SlotDrivers, agent string, vals []string) (map[string]string, error) {
	pairs, err := ParseKV("slot", vals)
	if err != nil {
		return nil, err
	}
	declared := d.Slots(agent)
	slots := map[string]string{}
	for _, kv := range pairs {
		if !slices.Contains(declared, kv[0]) {
			return nil, fmt.Errorf("--slot %s=%s: %s declares the slots %s", kv[0], kv[1], agent, strings.Join(declared, ", "))
		}
		if _, dup := slots[kv[0]]; dup {
			return nil, fmt.Errorf("--slot %s given twice", kv[0])
		}
		slots[kv[0]] = kv[1]
	}
	return slots, nil
}

// ParseEnvFlags turns repeated --<flag> KEY=VALUE flags into a map, refusing
// a key given twice: like a repeated --slot, a duplicate is a mistake to
// correct, not a value to silently overwrite.
func ParseEnvFlags(flag string, vals []string) (map[string]string, error) {
	pairs, err := ParseKV(flag, vals)
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	for _, kv := range pairs {
		if _, dup := env[kv[0]]; dup {
			return nil, fmt.Errorf("--%s %s given twice", flag, kv[0])
		}
		env[kv[0]] = kv[1]
	}
	return env, nil
}

// NewPatch is the Patch a `slots set` builds from its parsed flags: def and
// ctx are nil when their flag was not given. It refuses a set that changes
// nothing and a negative context.
func NewPatch(slots, env map[string]string, unset []string, def *string, ctx *int) (Patch, error) {
	if len(slots) == 0 && len(env) == 0 && len(unset) == 0 && def == nil && ctx == nil {
		return Patch{}, fmt.Errorf("nothing to change: give at least one of --slot, --default, --env, --unset-env, --context")
	}
	patch := Patch{UnsetEnv: unset, Default: def}
	if len(slots) > 0 {
		patch.Slots = slots
	}
	if len(env) > 0 {
		patch.SetEnv = env
	}
	if ctx != nil {
		if *ctx < 0 {
			return Patch{}, fmt.Errorf("--context %d: use a token count, or 0 to derive the window again", *ctx)
		}
		patch.Context = ctx
	}
	return patch, nil
}

// EditOptions is the Apply options of a slot add or set: target must be
// usable afterwards and each of its slots must name one of ids, which come
// from where (named in the refusal: "on the model server", "in the
// registry"; "" means the model server).
func EditOptions(d profiles.SlotDrivers, ids []string, target, where string) Options {
	return Options{Drivers: d, ModelIDs: ids, Target: target, IDsWhere: where}
}

// RemoveOptions is the Apply options of a removal or a repoint: no target
// and no model ids (they check no profile's ids), so it needs neither a
// registry nor a model server.
func RemoveOptions(d profiles.SlotDrivers) Options {
	return Options{Drivers: d}
}
