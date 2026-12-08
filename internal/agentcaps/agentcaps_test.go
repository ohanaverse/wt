package agentcaps

import (
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
)

const modulePath = "github.com/ohanaverse/local-ai-setup/wt/"

// internalDeps lists the module packages pkg links (non-test), by `go list
// -deps`. It skips when go is not on PATH.
func internalDeps(t *testing.T, pkg string) []string {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go is not on PATH; the closure check needs `go list`")
	}
	out, err := exec.Command(goBin, "list", "-deps", "-f", "{{.ImportPath}}", modulePath+pkg).Output()
	if err != nil {
		t.Fatalf("go list -deps %s: %v", pkg, err)
	}
	var deps []string
	for _, line := range strings.Fields(string(out)) {
		if rel, ok := strings.CutPrefix(line, modulePath); ok {
			deps = append(deps, rel)
		}
	}
	return deps
}

// TestAgentcapsLinksOnlyProfiles keeps this package a leaf both binaries can
// link: every module package it reaches is internal/profiles or one profiles
// itself links. wt-model (which must stay off internal/agents and the rest
// of the session half, internal/depcheck) already links profiles, so an
// import that widened this closure could pull the session half into it.
func TestAgentcapsLinksOnlyProfiles(t *testing.T) {
	allowed := internalDeps(t, "internal/profiles")
	got := internalDeps(t, "internal/agentcaps")
	if !slices.Contains(got, "internal/agentcaps") {
		t.Fatal("go list -deps did not list internal/agentcaps itself; the check would pass vacuously")
	}
	for _, p := range got {
		if p != "internal/agentcaps" && !slices.Contains(allowed, p) {
			t.Errorf("internal/agentcaps links %s, which internal/profiles does not: import only profiles and the standard library", p)
		}
	}
}

// TestClaudeSlotTables pins claude's slots, its reserved env keys and its
// one default alias. They decide which slot profiles are valid on the host
// and on the session alike: a lost slot or key would accept a profile the
// launch overrides, and a changed alias would let a default name a slot pair
// Claude Code does not read.
func TestClaudeSlotTables(t *testing.T) {
	if got, want := Slots("claude"), []string{"fable", "opus", "sonnet", "haiku"}; !slices.Equal(got, want) {
		t.Errorf("Slots(claude) = %v, want %v", got, want)
	}
	Slots("claude")[0] = "changed"
	if got := Slots("claude")[0]; got != "fable" {
		t.Errorf("Slots(claude) shares its table with the caller: first slot now %q", got)
	}
	wantEnv := []string{"ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY",
		"ANTHROPIC_DEFAULT_FABLE_MODEL", "ANTHROPIC_DEFAULT_FABLE_MODEL_NAME",
		"ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL_NAME",
		"ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL_NAME",
		"ANTHROPIC_DEFAULT_HAIKU_MODEL", "ANTHROPIC_DEFAULT_HAIKU_MODEL_NAME"}
	if got := ReservedEnv("claude"); !slices.Equal(got, wantEnv) {
		t.Errorf("ReservedEnv(claude) = %v, want %v", got, wantEnv)
	}
	for _, agent := range []string{"codex", "opencode", "pi", "copilot", "shell", "agy", "no-such-agent"} {
		if Slots(agent) != nil || ReservedEnv(agent) != nil {
			t.Errorf("agent %q has slot tables; only claude has slot support", agent)
		}
		if err := CheckConfigContent(agent, map[string]any{"env": "x"}); err != nil {
			t.Errorf("CheckConfigContent(%q) = %v; an agent without slots has no config_content rule", agent, err)
		}
	}
	a, ok := DefaultAlias("claude", ClaudeOpusplan)
	if !ok || !slices.Equal(a.Requires, []string{"opus", "sonnet"}) || a.Rest != "sonnet" {
		t.Errorf("DefaultAlias(claude, opusplan) = %#v, %v", a, ok)
	}
	if _, ok := DefaultAlias("codex", ClaudeOpusplan); ok {
		t.Error("DefaultAlias gave opusplan to codex")
	}
}

// TestProfileMechanismTables pins each agent's profile mechanisms and pi's
// one coupling. profiles.Validate refuses a mechanism an agent does not list,
// so a lost entry blocks working profiles and an extra one lets a profile
// through that the launch ignores.
func TestProfileMechanismTables(t *testing.T) {
	E, A, F, W, D := profiles.MechanismEnv, profiles.MechanismArgs, profiles.MechanismConfigFile,
		profiles.MechanismWrapper, profiles.MechanismConfigDefaults
	for agent, want := range map[string][]profiles.Mechanism{
		"claude": {E, F, D}, "codex": {E, A, F}, "opencode": {E, F}, "pi": {W, E},
		"copilot": nil, "shell": nil, "agy": nil, "no-such-agent": nil,
	} {
		if got := ProfileMechanisms(agent); !slices.Equal(got, want) {
			t.Errorf("ProfileMechanisms(%q) = %v, want %v", agent, got, want)
		}
	}
	if m, ok := RequiredMechanism("pi", E); !ok || m != W {
		t.Errorf("RequiredMechanism(pi, env) = %q %v, want wrapper true", m, ok)
	}
	if _, ok := RequiredMechanism("pi", W); ok {
		t.Error("RequiredMechanism(pi, wrapper) reported a requirement")
	}
	if _, ok := RequiredMechanism("claude", E); ok {
		t.Error("RequiredMechanism(claude, env) reported a requirement")
	}
}
