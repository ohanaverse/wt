package config

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

// loadConfigFile reads and decodes config.toml directly (bypassing Load's
// registry join) so migration tests can assert the raw migration output.
func loadConfigFile(t *testing.T, dir string) *Config {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "agent-wt", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg Config
	if _, err := toml.Decode(string(data), &cfg); err != nil {
		t.Fatal(err)
	}
	return &cfg
}

// stripComments removes bash comments so commented-out model entries (e.g.
// `# "nemotron-3-ultra:cloud"`) are not migrated. The real models.conf uses
// comments to disable models, and those must not appear in the new config.
func TestStripComments(t *testing.T) {
	in := "CODE_MODELS=(\n  \"a\"\n  # \"b\"\n  \"c\"\n)\n"
	out := stripComments(in)
	if strings.Contains(out, `"b"`) {
		t.Errorf("stripComments left commented model in output: %q", out)
	}
	if !strings.Contains(out, `"a"`) || !strings.Contains(out, `"c"`) {
		t.Errorf("stripComments removed active models: %q", out)
	}
}

// TestMigrate_EndToEnd converts a real multi-line models.conf and checks the
// written config.toml: the default tag and the agent entries, with no
// provider or model rows and no commented-out entry, and a second run doing
// nothing. Why: this is the whole of what a legacy install carries over, and a
// rerun must not overwrite the config the user has since edited.
func TestMigrate_EndToEnd(t *testing.T) {
	tmp := t.TempDir()
	cfgDir := filepath.Join(tmp, "agent-wt")

	legacy := `# comment
CODE_MODELS=(
  "native:copilot"
  "deepseek-v4-pro:cloud"
  # "native:commented-out"
)
DESIGN_MODELS=(
  "native:copilot"
  "kimi-k2.6:cloud"
)
PROVIDER_OLLAMA_BASE_URL="http://localhost:9999"
`
	must(t, filepath.Join(cfgDir, "models.conf"), legacy)
	t.Setenv("XDG_CONFIG_HOME", tmp)

	migrated, err := Migrate()
	if err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	if !migrated {
		t.Fatal("expected migration to run")
	}

	cfg := loadConfigFile(t, tmp)
	if cfg.DefaultTag != "code" {
		t.Errorf("default_tag = %q, want code", cfg.DefaultTag)
	}
	if len(cfg.Providers) != 0 || len(cfg.Models) != 0 {
		t.Errorf("providers = %+v, models = %+v, want none", cfg.Providers, cfg.Models)
	}
	if got, want := agentNames(cfg), []string{"copilot", "pi", "opencode", "agy"}; !slices.Equal(got, want) {
		t.Errorf("agents = %v, want %v", got, want)
	}

	// Second run must not migrate again
	migrated, err = Migrate()
	if err != nil {
		t.Fatalf("second Migrate() error = %v", err)
	}
	if migrated {
		t.Error("expected second migration to be skipped")
	}
}

// agentNames is cfg's agent names in file order.
func agentNames(cfg *Config) []string {
	var out []string
	for _, a := range cfg.Agents {
		out = append(out, a.Name)
	}
	return out
}

// Migrate must be a no-op when there is no legacy models.conf.
func TestMigrate_NoLegacyFile(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)

	migrated, err := Migrate()
	if err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	if migrated {
		t.Error("expected no migration when models.conf is absent")
	}
}

// TestMigrate_AgySeedingIsIdempotent migrates a file naming native:agy and
// the old native:google pseudo-native: agy is listed once and google not at
// all. Why: agy is also added unconditionally, and a duplicate agent name
// would fail validation of the file the migration writes.
func TestMigrate_AgySeedingIsIdempotent(t *testing.T) {
	tmp := t.TempDir()

	legacy := `CODE_MODELS=(
	  "native:agy"
	  "native:google"
	)
	`
	must(t, filepath.Join(tmp, "agent-wt", "models.conf"), legacy)
	t.Setenv("XDG_CONFIG_HOME", tmp)

	migrated, err := Migrate()
	if err != nil {
		t.Fatalf("Migrate() error = %v", err)
	}
	if !migrated {
		t.Fatal("expected migration to run")
	}

	if got, want := agentNames(loadConfigFile(t, tmp)), []string{"agy", "pi", "opencode"}; !slices.Equal(got, want) {
		t.Errorf("agents = %v, want %v", got, want)
	}
}

// TestMigrateConfigSchemaOnlyProbesTheGatewayBlock proves the schema fixup
// that is left looks at the legacy [gateway] block and nothing else: a file
// with the block reports changed true, one without it false, and neither adds
// or edits an agent (an agent whose old list holds google is still read as an
// agent named as written, since nothing reads the list). Why: the google to
// agy rename and the agent rewiring are gone, so a fixup that touched an
// agent would write a config.toml nobody asked to change.
func TestMigrateConfigSchemaOnlyProbesTheGatewayBlock(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmp)
	const agents = `
[[agents]]
name = "agy"
supported_providers = ["google"]
default_provider = "google"

[[agents]]
name = "opencode"
`
	for _, c := range []struct {
		name, body string
		want       bool
	}{
		{"legacy gateway block", "default_tag = \"code\"\n\n[gateway]\nsubscription_passthrough = true\n" + agents, true},
		{"no gateway block", "default_tag = \"code\"\n" + agents, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			must(t, Path(), c.body)
			cfg := loadConfigFile(t, tmp)
			before := slices.Clone(cfg.Agents)
			changed, err := migrateConfigSchema(cfg)
			if err != nil {
				t.Fatalf("migrateConfigSchema: %v", err)
			}
			if changed != c.want {
				t.Errorf("changed = %v, want %v", changed, c.want)
			}
			if !reflect.DeepEqual(before, cfg.Agents) {
				t.Errorf("agents edited: before %+v, after %+v", before, cfg.Agents)
			}
			if len(cfg.Agents) != 2 || cfg.Agents[0].Name != "agy" || cfg.Agents[1].Name != "opencode" {
				t.Errorf("agents = %+v, want agy and opencode as written", cfg.Agents)
			}
		})
	}
}

// TestWrongFileGatewayKeyPointsAtTheHome pins decision 1's wrong-file notice:
// subscription_passthrough written under [gateway] in agent-wt's config.toml
// (which serve never reads) gets a notice naming the wt-model home's
// config.toml, not the legacy-routing wording, while an old [gateway] block
// without the key keeps the legacy notice.
func TestWrongFileGatewayKeyPointsAtTheHome(t *testing.T) {
	msg, ok := legacyGatewayNotice([]byte("[gateway]\nsubscription_passthrough = true\n"))
	if !ok {
		t.Fatal("no notice for a [gateway] table in agent-wt's config.toml")
	}
	if !strings.Contains(msg, ProxyHomeFile()) || !strings.Contains(msg, "subscription_passthrough") {
		t.Errorf("notice = %q, want it to name subscription_passthrough and %s", msg, ProxyHomeFile())
	}
	if strings.Contains(msg, "LiteLLM routing is now controlled by wt") {
		t.Errorf("notice = %q, want the home pointer, not the legacy wording", msg)
	}
	legacy, ok := legacyGatewayNotice([]byte("[gateway]\nmode = \"litellm\"\n"))
	if !ok || !strings.Contains(legacy, "LiteLLM routing is now controlled by wt") {
		t.Errorf("legacy block notice = %q (%t), want the legacy wording", legacy, ok)
	}
	if _, ok := legacyGatewayNotice([]byte("default_tag = \"code\"\n")); ok {
		t.Error("a notice without any [gateway] table")
	}
}

// TestWrongFileGatewayTLSKeysPointAtTheHome pins decision 13's wrong-file
// case: tls_cert/tls_key under [gateway] in agent-wt's config.toml are never
// read (serve reads only the wt-model home), so the notice names the keys and
// the home's config.toml instead of the legacy wording, and quotes no value.
func TestWrongFileGatewayTLSKeysPointAtTheHome(t *testing.T) {
	for _, body := range []string{
		"[gateway]\ntls_cert = \"/x/SECRETPATH.crt\"\ntls_key = \"/x/SECRETPATH.key\"\n",
		"[gateway]\ntls_key = \"/x/SECRETPATH.key\"\n",
		"[gateway]\nsubscription_passthrough = true\ntls_cert = \"/x/SECRETPATH.crt\"\n",
	} {
		msg, ok := legacyGatewayNotice([]byte(body))
		if !ok {
			t.Fatalf("no notice for %q", body)
		}
		if !strings.Contains(msg, ProxyHomeFile()) || strings.Contains(msg, "LiteLLM routing is now controlled by wt") {
			t.Errorf("notice = %q, want the home pointer", msg)
		}
		for _, k := range []string{"tls_cert", "tls_key", "subscription_passthrough"} {
			if strings.Contains(body, k+" =") && !strings.Contains(msg, k) {
				t.Errorf("notice = %q, want it to name %s", msg, k)
			}
		}
		if strings.Contains(msg, "SECRETPATH") {
			t.Errorf("notice quotes a value: %q", msg)
		}
	}
}

// TestWrongFileGatewayNoticeNamesTheMovedConfigHome pins #700 for the notice
// that sends a [gateway] key to the wt-model home: with XDG_CONFIG_HOME moved
// it names the file under it, never the conventional ~/.config path.
func TestWrongFileGatewayNoticeNamesTheMovedConfigHome(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	msg, ok := legacyGatewayNotice([]byte("[gateway]\nsubscription_passthrough = true\n"))
	if !ok {
		t.Fatal("no notice")
	}
	want := filepath.Join(xdg, "wt-model", "config.toml")
	if !strings.Contains(msg, "under [gateway] in "+want+",") || strings.Contains(msg, "~/.config") {
		t.Errorf("notice = %q, want it to name %s", msg, want)
	}
}

// TestEnsureAgent proves ensureAgent appends an agent named as given the first
// time, reports true, and then finds it and reports false without a second
// entry. Why: the legacy models.conf migration calls it for every agent it
// seeds, and a duplicate name would fail validation of the file it writes.
func TestEnsureAgent(t *testing.T) {
	cfg := &Config{}
	if !ensureAgent(cfg, "pi") {
		t.Error("first ensureAgent reported no change")
	}
	if ensureAgent(cfg, "pi") {
		t.Error("second ensureAgent reported a change")
	}
	if len(cfg.Agents) != 1 || cfg.Agents[0].Name != "pi" {
		t.Errorf("agents = %+v, want one agent named pi", cfg.Agents)
	}
}
