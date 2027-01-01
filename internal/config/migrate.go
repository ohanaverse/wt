package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
)

// bashArrayRe matches a bash array assignment `NAME=( "a" "b" ... )`,
// capturing the name and the text between the parentheses.
var bashArrayRe = regexp.MustCompile(`([A-Z_]+)=\(([^)]*)\)`)

// quotedRe matches a double-quoted token.
var quotedRe = regexp.MustCompile(`"([^"]*)"`)

// extractQuoted returns the quoted tokens in s (e.g. `"a" "b"` → [a b]).
func extractQuoted(s string) []string {
	var vals []string
	for _, q := range quotedRe.FindAllStringSubmatch(s, -1) {
		vals = append(vals, q[1])
	}
	return vals
}

// stripComments removes bash comments (from # to end of line). Model names
// never contain #, so this is safe for the legacy format.
func stripComments(s string) string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if idx := strings.Index(line, "#"); idx >= 0 {
			line = line[:idx]
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// Migrate converts a legacy models.conf into the new TOML Config, if the new
// config does not already exist. Returns whether if performed a migration.
// Only default_tag and the agent entries are carried over: providers and
// models live in registry.toml, so the old model names are not copied.
// models.conf itself is left on disk.
func Migrate() (bool, error) {
	if _, err := os.Stat(Path()); err == nil {
		return false, nil // new config already exists
	} else if !os.IsNotExist(err) {
		return false, err
	}

	data, err := os.ReadFile(filepath.Join(Dir(), "models.conf"))
	if os.IsNotExist(err) {
		return false, nil // nothing to migrate
	}
	if err != nil {
		return false, err
	}

	cfg := &Config{DefaultTag: "code"}

	// The regex matches across newlines, so run it over the whole file
	// content rather than line-by-line (the real models.conf spreads each
	// array across multiple lines).
	for _, m := range bashArrayRe.FindAllStringSubmatch(stripComments(string(data)), -1) {
		if name := m[1]; name != "CODE_MODELS" && name != "DESIGN_MODELS" {
			continue
		}
		for _, id := range extractQuoted(m[2]) {
			agent, native := strings.CutPrefix(id, "native:")
			// "native:google" was a pseudo-native used only by the old agy
			// special case (agy is added below); noNativeAgents are added
			// below too.
			if !native || agent == "google" || noNativeAgents[agent] {
				continue
			}
			ensureAgent(cfg, agent)
		}
	}

	// Every legacy install gets these agents, named in models.conf or not.
	for _, name := range []string{"pi", "opencode", "agy"} {
		ensureAgent(cfg, name)
	}

	if err := writeConfigFile(cfg); err != nil {
		return false, err
	}
	return true, nil
}

// noNativeAgents lists agents a legacy "native:X" entry does not add: the
// migration adds each of them whatever models.conf names.
var noNativeAgents = map[string]bool{
	"pi":       true,
	"opencode": true,
}

// migrateConfigSchema applies the idempotent fixup that is left to an
// already-decoded cfg: notice and drop wt's legacy [gateway] block. It edits
// no agent: an agent names no provider, so the old google-to-agy rewrite and
// the provider-list rewiring are gone.
//
// Provider and model data are owned by the registry and are reloaded from
// it after migration, so provider/model-level fixups are intentionally
// omitted here.
//
// The fixup is self-extinguishing: once applied, the old pattern no longer
// exists in cfg, so subsequent calls are no-ops. The boolean return is true
// iff the fixup changed cfg.
func migrateConfigSchema(cfg *Config) (bool, error) {
	// GatewayConfig was deleted (Task 9): LiteLLM routing is now a wt-owned
	// [litellm] table (managed with `wt litellm ...`). The decoded Config
	// simply has no Gateway field, so re-saving drops the block; this
	// fixup only detects its presence to point the user at the new
	// control surface. Self-extinguishing: after the triggered Save, the
	// block is gone and the probe no longer matches.
	return dropLegacyGateway(Path()), nil
}

// dropLegacyGateway detects a config.toml still carrying [gateway] (from
// before GatewayConfig was deleted) and reports a one-time notice. The
// Gateway field no longer exists on Config, so decoding config.toml
// simply ignores an unknown [gateway] table (toml decoders skip unknown
// keys by default) — this fixup only needs to detect it well enough to
// tell the user where their settings moved (legacyGatewayNotice).
func dropLegacyGateway(path string) (changed bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	msg, ok := legacyGatewayNotice(raw)
	if !ok {
		return false
	}
	fmt.Fprintln(os.Stderr, msg)
	return true
}

// legacyGatewayNotice is dropLegacyGateway's decision on config.toml's bytes:
// the one notice line and whether there is a [gateway] table at all.
// A table holding subscription_passthrough, tls_cert or tls_key is the host
// side written in the wrong file (serve never reads agent-wt's config.toml):
// the notice then names those keys and the wt-model home's config.toml
// instead of the legacy wording.
func legacyGatewayNotice(raw []byte) (string, bool) {
	var probe struct {
		Gateway map[string]any `toml:"gateway"`
	}
	if err := toml.Unmarshal(raw, &probe); err != nil || probe.Gateway == nil {
		return "", false
	}
	var keys []string
	for _, k := range []string{gatewayPassthroughKey, gatewayTLSCertKey, gatewayTLSKeyKey} {
		if _, ok := probe.Gateway[k]; ok {
			keys = append(keys, k)
		}
	}
	if len(keys) > 0 {
		verb, pron := "is", "it belongs"
		if len(keys) > 1 {
			verb, pron = "are", "they belong"
		}
		named := strings.Join(keys[:len(keys)-1], ", ")
		if named != "" {
			named += " and "
		}
		named += keys[len(keys)-1]
		return BinaryName + ": config.toml: [gateway] " + named + " " + verb + " not read here — " + pron + " under [gateway] in " + ProxyHomeFile() + ", which wt-model serve reads; this block will be dropped on next save", true
	}
	return BinaryName + ": found a legacy [gateway] block in config.toml — LiteLLM routing is now controlled by wt (see 'wt litellm status'); this block will be dropped on next save", true
}

// ensureAgent appends an Agent named name to cfg.Agents when none has that
// name, and reports whether it did. The legacy models.conf migration calls it
// for each agent it seeds; the result is ignored there.
func ensureAgent(cfg *Config, name string) bool {
	if _, err := cfg.AgentByName(name); err == nil {
		return false
	}
	cfg.Agents = append(cfg.Agents, Agent{Name: name})
	return true
}
