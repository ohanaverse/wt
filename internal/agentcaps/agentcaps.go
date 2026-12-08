// Package agentcaps holds the agent capability tables that profile
// validation asks about: which agents exist, each agent's profile mechanisms
// and their couplings, and claude's model slots, reserved env keys,
// config_content rule and default alias. It is the one home of those tables:
// internal/agents' drivers answer from them on the session, and wt-model,
// which may not link internal/agents (internal/depcheck), validates with them
// on the host, so the two sides cannot disagree.
//
// It imports only internal/profiles and the standard library
// (TestAgentcapsLinksOnlyProfiles). The launch builds stay in
// internal/agents.
package agentcaps

import (
	"slices"

	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
)

// names are the agents internal/agents registers a driver for
// (TestAgentcapsKnowsTheRegisteredDrivers holds the two lists equal).
var names = []string{"agy", "claude", "codex", "copilot", "opencode", "pi", "shell"}

// mechanisms are the profile mechanisms each agent accepts (its driver's
// profiles.ProfileCapable). An agent absent here accepts none.
//
//   - claude: env (the attribution-header/thinking-token tweaks, and any
//     override of the ANTHROPIC_DEFAULT_*_MODEL variables wt itself sets on a
//     single-model launch), config_file (settings written to
//     .claude/settings.local.json), and config_defaults (the same settings,
//     applied only where a leaf is absent).
//   - codex: env, args (inline -c overrides) and config_file (a dedicated
//     ~/.codex/agent-wt-profile.config.toml).
//   - opencode: env and config_file, which is merged into the
//     OPENCODE_CONFIG_CONTENT env payload, not written as a separate file.
//   - pi: wrapper (the little-coder integration) and env. There is no
//     pi-specific env lever, but profile env lands on the launched process,
//     which with the little-coder wrapper is little-coder itself, and it
//     reads LITTLE_CODER_* env vars.
var mechanisms = map[string][]profiles.Mechanism{
	"claude":   {profiles.MechanismEnv, profiles.MechanismConfigFile, profiles.MechanismConfigDefaults},
	"codex":    {profiles.MechanismEnv, profiles.MechanismArgs, profiles.MechanismConfigFile},
	"opencode": {profiles.MechanismEnv, profiles.MechanismConfigFile},
	"pi":       {profiles.MechanismWrapper, profiles.MechanismEnv},
}

// Names lists the known agents, in a fresh slice.
func Names() []string { return slices.Clone(names) }

// Known reports whether agent is one wt has a driver for.
func Known(agent string) bool { return slices.Contains(names, agent) }

// ProfileMechanisms is the profile mechanisms agent accepts, nil for an
// unknown agent or one that accepts none (copilot, shell, agy). It has the
// signature profiles.Validate and ValidateEntry take for their mechanismsFor
// callback. Each call returns a fresh slice.
func ProfileMechanisms(agent string) []profiles.Mechanism {
	return slices.Clone(mechanisms[agent])
}

// RequiredMechanism is the mechanism agent requires alongside m on the same
// profile entry, ok=false when there is none. Only pi declares one: env has
// no effect on pi without wrapper, since bare pi has no env lever of its own
// and only the little-coder wrapper reads LITTLE_CODER_* vars. It has the
// signature profiles.Validate and ValidateEntry take for their
// requiredMechanismFor callback.
func RequiredMechanism(agent string, m profiles.Mechanism) (profiles.Mechanism, bool) {
	if agent == "pi" && m == profiles.MechanismEnv {
		return profiles.MechanismWrapper, true
	}
	return "", false
}

// Slots is agent's model slots in display order, nil when the agent has no
// slot support (only claude has). Each call returns a fresh slice, so a
// caller cannot reorder the table.
func Slots(agent string) []string {
	if agent != ClaudeAgent {
		return nil
	}
	return slices.Clone(claudeSlots)
}

// ReservedEnv is the variables wt sets for agent's slot-profile launch, nil
// for an agent without slot support. A profile may not set them, in env or
// under config_content.env.
func ReservedEnv(agent string) []string {
	if agent != ClaudeAgent {
		return nil
	}
	return ClaudeReservedEnvKeys()
}

// CheckConfigContent is agent's static rule for a profile's config_content:
// nil when the agent accepts cc, else the error that blocks the profile. An
// agent without slot support has no rule and accepts any cc.
func CheckConfigContent(agent string, cc map[string]any) error {
	if agent != ClaudeAgent {
		return nil
	}
	return ClaudeCheckConfigContent(cc)
}

// DefaultAlias reports agent's alias for a profile's default named name.
// claude has one, opusplan; no other agent has any.
func DefaultAlias(agent, name string) (profiles.SlotAlias, bool) {
	if agent != ClaudeAgent {
		return profiles.SlotAlias{}, false
	}
	return ClaudeDefaultAlias(name)
}

// SlotDrivers is the profiles.SlotDrivers these tables back: what
// profiles.ValidateSlots and slotedit ask about agents. agents.SlotDrivers
// gives the same answers for every registered driver
// (TestAgentsSlotDriversMatchAgentcaps).
func SlotDrivers() profiles.SlotDrivers {
	return profiles.SlotDrivers{
		Known:         Known,
		Slots:         Slots,
		ReservedEnv:   ReservedEnv,
		Mechanisms:    ProfileMechanisms,
		Required:      RequiredMechanism,
		ConfigContent: CheckConfigContent,
		DefaultAlias:  DefaultAlias,
	}
}
