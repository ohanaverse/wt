package profiles

import (
	"fmt"
	"strings"
	"testing"
)

// TestValidateRejectsUnsupportedMechanism verifies a profile using a
// mechanism its agent does not declare (e.g. config_content for an agent
// that only declares wrapper) fails loudly at validation time, naming the
// offending profile — so a bad hand-edit to profiles.toml is caught at
// startup, not silently misapplied (or silently dropped) at launch time.
func TestValidateRejectsUnsupportedMechanism(t *testing.T) {
	store := Store{Profiles: []Profile{
		{Agent: "pi", Match: "location", Location: "local", ConfigContent: map[string]any{"x": "1"}},
	}}
	mechs := func(agent string) []Mechanism {
		if agent == "pi" {
			return []Mechanism{MechanismWrapper}
		}
		return nil
	}
	err := Validate(store, mechs, nil)
	if err == nil {
		t.Fatal("Validate() = nil, want an error naming the config_content/pi mismatch")
	}
}

// TestValidateAcceptsDeclaredMechanisms verifies a profile using only
// mechanisms its agent declares passes cleanly, so a correctly authored
// profiles.toml never gets a spurious startup warning.
func TestValidateAcceptsDeclaredMechanisms(t *testing.T) {
	store := Store{Profiles: []Profile{
		{Agent: "claude", Match: "location", Location: "local", Env: map[string]string{"X": "1"}},
	}}
	mechs := func(agent string) []Mechanism { return []Mechanism{MechanismEnv, MechanismConfigFile} }
	if err := Validate(store, mechs, nil); err != nil {
		t.Errorf("Validate() = %v, want nil", err)
	}
}

// TestValidateUnknownAgentRejectsAnyMechanism verifies a profile naming an
// agent with no declared mechanisms at all (e.g. copilot, or a typo)
// fails the same way an explicitly-unsupported mechanism does.
func TestValidateUnknownAgentRejectsAnyMechanism(t *testing.T) {
	store := Store{Profiles: []Profile{
		{Agent: "copilot", Match: "location", Location: "local", Env: map[string]string{"X": "1"}},
	}}
	mechs := func(agent string) []Mechanism { return nil }
	if err := Validate(store, mechs, nil); err == nil {
		t.Fatal("Validate() = nil, want an error for copilot (no declared mechanisms)")
	}
}

// TestValidateMultipleOffendingProfiles verifies that Validate collects
// and reports every offending profile in one combined error message — so
// a hand-edited profiles.toml with multiple violations is surfaced all at
// once, not one at a time, and a user can fix them all in one edit cycle.
func TestValidateMultipleOffendingProfiles(t *testing.T) {
	store := Store{Profiles: []Profile{
		{Agent: "claude", Match: "location", Location: "local", ConfigContent: map[string]any{"x": "1"}},
		{Agent: "pi", Match: "location", Location: "local", Args: []string{"--arg"}},
	}}
	mechs := func(agent string) []Mechanism {
		if agent == "claude" {
			return []Mechanism{MechanismEnv}
		}
		if agent == "pi" {
			return []Mechanism{MechanismWrapper}
		}
		return nil
	}
	err := Validate(store, mechs, nil)
	if err == nil {
		t.Fatal("Validate() = nil, want an error naming both offending profiles")
	}
	errMsg := err.Error()
	// Both profiles should be mentioned by index in the combined error message
	if !strings.Contains(errMsg, "profiles.toml[0]") || !strings.Contains(errMsg, "profiles.toml[1]") {
		t.Errorf("Validate() error message does not name both profiles: %v", errMsg)
	}
}

// TestValidateZeroMechanismsAlwaysPasses verifies that a profile using no
// mechanisms at all (no Env, Args, ConfigContent, or Wrapper) always passes
// validation regardless of what mechanisms its agent declares or doesn't
// declare — a bare profile with just agent/match/selector fields has nothing
// to validate and is always valid.
func TestValidateZeroMechanismsAlwaysPasses(t *testing.T) {
	store := Store{Profiles: []Profile{
		{Agent: "unknown", Match: "location", Location: "local"},
	}}
	mechs := func(agent string) []Mechanism { return nil }
	if err := Validate(store, mechs, nil); err != nil {
		t.Errorf("Validate() = %v, want nil for profile with zero mechanisms", err)
	}
}

// TestValidateRejectsInvalidMatchTier verifies a profile whose `match`
// field is anything other than "location"/"provider"/"model" (typically a
// typo) fails validation loudly instead of passing silently — before this
// check existed, Resolve's tierRank lookup silently skipped such a profile
// forever, with no error anywhere to tell the user why it never applied.
func TestValidateRejectsInvalidMatchTier(t *testing.T) {
	store := Store{Profiles: []Profile{
		{Agent: "claude", Match: "locaton", Location: "local", Env: map[string]string{"X": "1"}},
	}}
	mechs := func(agent string) []Mechanism { return []Mechanism{MechanismEnv} }
	err := Validate(store, mechs, nil)
	if err == nil {
		t.Fatal("Validate() = nil, want an error naming the invalid match tier")
	}
	if !strings.Contains(err.Error(), "invalid match") {
		t.Errorf("Validate() error = %v, want it to mention the invalid match value", err)
	}
}

// TestValidateRejectsEmptyMatchField is the regression lock for the other
// half of the matchesTier empty-field bug: a profile whose match tier
// names a field left empty (e.g. `match = "model"` with no `model = ...`)
// must fail loudly at validation time — the same way an invalid match tier
// value already does — rather than silently becoming a wildcard that
// matches every launch of its agent.
func TestValidateRejectsEmptyMatchField(t *testing.T) {
	store := Store{Profiles: []Profile{
		{Agent: "claude", Match: "model", Env: map[string]string{"X": "1"}}, // Model left empty
	}}
	mechs := func(agent string) []Mechanism { return []Mechanism{MechanismEnv} }
	err := Validate(store, mechs, nil)
	if err == nil {
		t.Fatal("Validate() = nil, want an error naming the empty model match field")
	}
	if !strings.Contains(err.Error(), "empty") {
		t.Errorf("Validate() error = %v, want it to mention the empty match field", err)
	}
}

// TestValidateRejectsWrapperArgsTemplateMissingPlaceholder is the
// regression lock for the code-review finding that a wrapper profile
// missing "{{args}}" in its args_template passed validation cleanly, only
// to silently drop the launched agent's own arguments at launch time.
func TestValidateRejectsWrapperArgsTemplateMissingPlaceholder(t *testing.T) {
	store := Store{Profiles: []Profile{
		{Agent: "pi", Match: "location", Location: "local", Wrapper: &WrapperSpec{Binary: "little-coder", ArgsTemplate: []string{"--foo"}}},
	}}
	mechs := func(agent string) []Mechanism { return []Mechanism{MechanismWrapper} }
	err := Validate(store, mechs, nil)
	if err == nil {
		t.Fatal("Validate() = nil, want an error naming the missing {{args}} placeholder")
	}
	if !strings.Contains(err.Error(), "{{args}}") {
		t.Errorf("Validate() error = %v, want it to mention the missing {{args}} placeholder", err)
	}
}

// TestValidateRejectsMechanismMissingRequiredPair is the regression lock for
// the code-review finding that pi's env mechanism was accepted even without
// wrapper on the same profile entry — env has no effect on bare pi (only
// the little-coder wrapper reads LITTLE_CODER_* vars), so a hand-edited
// profiles.toml setting env alone would silently do nothing at launch time.
func TestValidateRejectsMechanismMissingRequiredPair(t *testing.T) {
	store := Store{Profiles: []Profile{
		{Agent: "pi", Match: "location", Location: "local", Env: map[string]string{"LITTLE_CODER_PERMISSION_MODE": "accept-all"}},
	}}
	mechs := func(agent string) []Mechanism { return []Mechanism{MechanismWrapper, MechanismEnv} }
	requires := func(agent string, m Mechanism) (Mechanism, bool) {
		if agent == "pi" && m == MechanismEnv {
			return MechanismWrapper, true
		}
		return "", false
	}
	err := Validate(store, mechs, requires)
	if err == nil {
		t.Fatal("Validate() = nil, want an error naming the env-without-wrapper mismatch")
	}
	if !strings.Contains(err.Error(), "no effect without") {
		t.Errorf("Validate() error = %v, want it to mention the missing required mechanism", err)
	}
}

// TestValidateAcceptsMechanismWithRequiredPair verifies a profile entry
// that sets both a mechanism and the one it requires (e.g. pi's env
// alongside wrapper, on the same entry) passes cleanly.
func TestValidateAcceptsMechanismWithRequiredPair(t *testing.T) {
	store := Store{Profiles: []Profile{
		{
			Agent: "pi", Match: "location", Location: "local",
			Env:     map[string]string{"LITTLE_CODER_PERMISSION_MODE": "accept-all"},
			Wrapper: &WrapperSpec{Binary: "little-coder", ArgsTemplate: []string{"{{args}}"}},
		},
	}}
	mechs := func(agent string) []Mechanism { return []Mechanism{MechanismWrapper, MechanismEnv} }
	requires := func(agent string, m Mechanism) (Mechanism, bool) {
		if agent == "pi" && m == MechanismEnv {
			return MechanismWrapper, true
		}
		return "", false
	}
	if err := Validate(store, mechs, requires); err != nil {
		t.Errorf("Validate() = %v, want nil for env paired with wrapper", err)
	}
}

// TestValidateEntryMatchesValidate checks that the per-entry check says what
// Validate says about that entry, under the index it is given: a writer that
// checks entries one at a time (slotedit's CheckAuto, which must tell a new
// problem from an old one) reports the same text a launch would.
func TestValidateEntryMatchesValidate(t *testing.T) {
	store := Store{Profiles: []Profile{
		{Agent: "claude", Match: "location", Location: "local", Env: map[string]string{"X": "1"}},
		{Agent: "claude", Match: "location", Location: "local", Args: []string{"-x"}},
		{Agent: "claude", Match: "typo", Location: "local"},
	}}
	mechs := func(string) []Mechanism { return []Mechanism{MechanismEnv} }
	if err := ValidateEntry(0, store.Profiles[0], mechs, nil); err != nil {
		t.Errorf("a valid entry fails: %v", err)
	}
	var parts []string
	for i, p := range store.Profiles {
		if err := ValidateEntry(i, p, mechs, nil); err != nil {
			if want := fmt.Sprintf("profiles.toml[%d]", i); !strings.Contains(err.Error(), want) {
				t.Errorf("entry %d: %v does not name %s", i, err, want)
			}
			parts = append(parts, err.Error())
		}
	}
	err := Validate(store, mechs, nil)
	if err == nil || err.Error() != strings.Join(parts, "; ") {
		t.Errorf("Validate = %v, entries joined = %q", err, strings.Join(parts, "; "))
	}
}
