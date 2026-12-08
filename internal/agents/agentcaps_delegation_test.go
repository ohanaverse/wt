package agents

import (
	"math"
	"reflect"
	"slices"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/agentcaps"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
)

// errText is an error's message, "" for nil, so two answers compare by what
// a user would read.
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// TestAgentsSlotDriversMatchAgentcaps holds the session's validation callbacks
// (agents.SlotDrivers, which asks the registered drivers) to the host-safe
// tables in internal/agentcaps that wt-model validates with. If the two
// disagreed, a profile the host accepts could be blocked on the session, or
// the reverse, and the tables would no longer have one home.
func TestAgentsSlotDriversMatchAgentcaps(t *testing.T) {
	sess, host := SlotDrivers(), agentcaps.SlotDrivers()
	agentsToCheck := []string{"claude", "codex", "opencode", "pi", "copilot", "shell", "agy", "no-such-agent"}
	mechs := []profiles.Mechanism{profiles.MechanismEnv, profiles.MechanismArgs, profiles.MechanismConfigFile,
		profiles.MechanismWrapper, profiles.MechanismConfigDefaults, "no-such-mechanism"}
	contents := []map[string]any{
		nil,
		{"theme": "dark"},
		{"env": map[string]any{"A": "1"}, "modelOverrides": map[string]any{"x": "y"}},
		{"env": "not a table"},
		{"modelOverrides": "not a table"},
		{"modelOverrides": map[string]any{"b": 1, "a": 2}},
		{"n": math.NaN()},
	}
	for _, agent := range agentsToCheck {
		if s, h := sess.Known(agent), host.Known(agent); s != h {
			t.Errorf("Known(%q): agents %v, agentcaps %v", agent, s, h)
		}
		if s, h := sess.Slots(agent), host.Slots(agent); !reflect.DeepEqual(s, h) {
			t.Errorf("Slots(%q): agents %#v, agentcaps %#v", agent, s, h)
		}
		if s, h := sess.ReservedEnv(agent), host.ReservedEnv(agent); !reflect.DeepEqual(s, h) {
			t.Errorf("ReservedEnv(%q): agents %#v, agentcaps %#v", agent, s, h)
		}
		if s, h := sess.Mechanisms(agent), host.Mechanisms(agent); !reflect.DeepEqual(s, h) {
			t.Errorf("Mechanisms(%q): agents %#v, agentcaps %#v", agent, s, h)
		}
		for _, m := range mechs {
			sm, sok := sess.Required(agent, m)
			hm, hok := host.Required(agent, m)
			if sm != hm || sok != hok {
				t.Errorf("Required(%q, %q): agents %q %v, agentcaps %q %v", agent, m, sm, sok, hm, hok)
			}
		}
		for _, name := range []string{"opusplan", "sonnet", "fable", "no-such-alias", ""} {
			sa, sok := sess.DefaultAlias(agent, name)
			ha, hok := host.DefaultAlias(agent, name)
			if !reflect.DeepEqual(sa, ha) || sok != hok {
				t.Errorf("DefaultAlias(%q, %q): agents %#v %v, agentcaps %#v %v", agent, name, sa, sok, ha, hok)
			}
		}
		for i, cc := range contents {
			if s, h := errText(sess.ConfigContent(agent, cc)), errText(host.ConfigContent(agent, cc)); s != h {
				t.Errorf("ConfigContent(%q, contents[%d]): agents %q, agentcaps %q", agent, i, s, h)
			}
		}
	}
	// The profile-mechanism callbacks profiles.Validate and ValidateEntry take
	// on the session (cmd/wt-session's agentProfileMechanisms and
	// agentRequiredMechanism ask the drivers' ProfileCapable and
	// MechanismRequirer) are agentcaps' exported functions on the host.
	for _, agent := range agentsToCheck {
		var want []profiles.Mechanism
		if pc, ok := ByName(agent).(profiles.ProfileCapable); ok {
			want = pc.ProfileMechanisms()
		}
		if got := agentcaps.ProfileMechanisms(agent); !reflect.DeepEqual(got, want) {
			t.Errorf("agentcaps.ProfileMechanisms(%q) = %#v, the driver says %#v", agent, got, want)
		}
		for _, m := range mechs {
			var wm profiles.Mechanism
			var wok bool
			if mr, ok := ByName(agent).(profiles.MechanismRequirer); ok {
				wm, wok = mr.RequiredMechanism(m)
			}
			if gm, gok := agentcaps.RequiredMechanism(agent, m); gm != wm || gok != wok {
				t.Errorf("agentcaps.RequiredMechanism(%q, %q) = %q %v, the driver says %q %v", agent, m, gm, gok, wm, wok)
			}
		}
	}
}

// TestAgentcapsKnowsTheRegisteredDrivers keeps agentcaps' agent list equal
// to the drivers this package registers. A driver added here but not there
// would be an unknown agent to every host-side check (its profiles refused by
// wt-model), and one listed there but not registered would let the host
// accept a profile no session can launch.
func TestAgentcapsKnowsTheRegisteredDrivers(t *testing.T) {
	registered := slices.Sorted(slices.Values(Names()))
	listed := slices.Sorted(slices.Values(agentcaps.Names()))
	if !slices.Equal(registered, listed) {
		t.Errorf("registered drivers %v, agentcaps.Names() %v", registered, listed)
	}
	for _, name := range registered {
		if !agentcaps.Known(name) {
			t.Errorf("agentcaps.Known(%q) = false for a registered driver", name)
		}
	}
	if agentcaps.Known("no-such-agent") {
		t.Error(`agentcaps.Known("no-such-agent") = true`)
	}
	// The slot-capable drivers are exactly the agents agentcaps gives slots.
	for _, name := range registered {
		_, capable := SlotsFor(name)
		if has := agentcaps.Slots(name) != nil; has != capable {
			t.Errorf("agent %q: driver slot-capable %v, agentcaps has slots %v", name, capable, has)
		}
	}
}
