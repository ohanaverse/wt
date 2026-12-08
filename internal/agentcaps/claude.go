package agentcaps

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
)

// ClaudeAgent is claude's agent name, the one agent with slot support.
const ClaudeAgent = "claude"

// claudeSlots are Claude Code's model slots, in display order.
var claudeSlots = []string{"fable", "opus", "sonnet", "haiku"}

// ClaudeOpusplan is Claude Code's opusplan model alias: the opus slot's
// model in plan mode, the sonnet slot's model otherwise. Claude Code reads
// ANTHROPIC_DEFAULT_OPUS_MODEL and ANTHROPIC_DEFAULT_SONNET_MODEL for it
// (checked live with Claude Code 2.1.299 on 2026-10-14, #391), so a profile
// may name it as its default only when it fills both slots.
const ClaudeOpusplan = "opusplan"

// ClaudeSlotVarNames returns the two variables Claude Code reads for one
// slot: "ANTHROPIC_DEFAULT_" + upper(slot) + "_MODEL", the reference Claude
// Code sends for the slot, and the same name with "_NAME" appended, the
// label its own /model picker shows. The slot-profile build, the
// single-model build and the reserved keys all take the names from here.
func ClaudeSlotVarNames(slot string) (model, label string) {
	model = "ANTHROPIC_DEFAULT_" + strings.ToUpper(slot) + "_MODEL"
	return model, model + "_NAME"
}

// ClaudeSlotKeys lists the two variable names of every slot, in slot order.
func ClaudeSlotKeys() []string {
	keys := make([]string, 0, 2*len(claudeSlots))
	for _, slot := range claudeSlots {
		model, label := ClaudeSlotVarNames(slot)
		keys = append(keys, model, label)
	}
	return keys
}

// ClaudeReservedEnvKeys are the variables wt sets for a claude slot-profile
// launch: the gateway's three, then every slot's two.
func ClaudeReservedEnvKeys() []string {
	return append([]string{"ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY"}, ClaudeSlotKeys()...)
}

// ClaudeCheckConfigContent is claude's static rule for a profile's
// config_content: an env key and a modelOverrides key, when present, are
// tables, every modelOverrides target is a string, and the content can be
// encoded as the --settings JSON. They are ClaudeConfigEnv's,
// ClaudeModelOverrides' and claudeEncodable's rules, the ones the slot build
// applies, so validation and the build cannot disagree.
func ClaudeCheckConfigContent(cc map[string]any) error {
	if _, err := ClaudeConfigEnv(cc); err != nil {
		return err
	}
	if _, err := ClaudeModelOverrides(cc); err != nil {
		return err
	}
	return claudeEncodable(cc)
}

// ClaudeModelOverrides returns the modelOverrides table of a profile's
// config_content as key to target, nil when it has none. Claude Code's
// modelOverrides setting maps model ids to model ids (#412), so one that is
// not a table is an error, and so is a target that is not a string (#418):
// the first such key in key order is named, its value never echoed. Its keys
// are Claude Code's ids, which wt cannot know, and are not judged; an
// empty-string target is a string, and the driver's ConfigContentWarnings
// warns about it.
func ClaudeModelOverrides(cc map[string]any) (map[string]string, error) {
	raw, ok := cc["modelOverrides"]
	if !ok {
		return nil, nil
	}
	table, ok := raw.(map[string]any)
	if !ok {
		return nil, errors.New("config_content.modelOverrides must be a table")
	}
	targets := make(map[string]string, len(table))
	for _, key := range slices.Sorted(maps.Keys(table)) {
		target, ok := table[key].(string)
		if !ok {
			return nil, fmt.Errorf("config_content.modelOverrides[%q] must be a model id string", key)
		}
		targets[key] = target
	}
	return targets, nil
}

// claudeEncodable refuses a config_content the --settings JSON cannot hold.
// A TOML nan or inf decodes to a float json.Marshal refuses, and only the
// build's encode would find that out — at the launch, after the routes were
// written. json.Marshal is the one judge of it: static validation asks it
// here, and the build's encode re-wraps its own failure with the same
// wording (EncodeContentErr) as a second line of defence.
func claudeEncodable(cc map[string]any) error {
	if _, err := json.Marshal(cc); err != nil {
		return EncodeContentErr(err)
	}
	return nil
}

// EncodeContentErr words one failure of encoding a config_content into the
// --settings JSON. One wording, for static validation (claudeEncodable) and
// for the slot build (the agents package's claudeSlotSettings), so the two
// cannot disagree.
func EncodeContentErr(err error) error {
	return fmt.Errorf("config_content cannot be encoded as the --settings JSON: %w", err)
}

// ClaudeConfigEnv returns the env table of a profile's config_content, nil
// when it has none. A config_content.env that is not a table is an error:
// Claude Code's settings take env as an object, and wt merges its own
// variables into it. It is the one statement of that rule, for static
// validation (ClaudeCheckConfigContent) and for the slot build.
func ClaudeConfigEnv(cc map[string]any) (map[string]any, error) {
	raw, ok := cc["env"]
	if !ok {
		return nil, nil
	}
	table, ok := raw.(map[string]any)
	if !ok {
		return nil, errors.New("config_content.env must be a table")
	}
	return table, nil
}

// ClaudeDefaultAlias reports claude's one alias for a profile's default,
// opusplan.
func ClaudeDefaultAlias(name string) (profiles.SlotAlias, bool) {
	if name != ClaudeOpusplan {
		return profiles.SlotAlias{}, false
	}
	return profiles.SlotAlias{
		Requires: []string{"opus", "sonnet"},
		Rest:     "sonnet",
		Doc:      "the opus slot in plan mode, the sonnet slot otherwise",
	}, true
}
