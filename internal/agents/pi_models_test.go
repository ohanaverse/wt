package agents

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
)

// emptyPiModels is a minimal valid models.json with no models but pi's own
// provider config (api/apiKey/baseUrl) that a sync must preserve verbatim.
const emptyPiModels = `{"providers":{"ollama":{"api":"openai-completions","apiKey":"ollama","baseUrl":"http://127.0.0.1:11434/v1","models":[]}}}`

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readPiModels(t *testing.T, path string) piModelsFile {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f piModelsFile
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

// syncModels must add non-native models that are missing from models.json,
// marking each _launch: true, while resetting the ollama provider to the
// standard local endpoint in direct mode. Other pi provider fields are preserved.
func TestPiSyncModelsAddsMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	writeFile(t, path, emptyPiModels)
	cfg := &config.Config{
		Providers: []config.Provider{{ID: "ollama", Protocols: []config.Protocol{config.ProtocolAnthropic, config.ProtocolOpenAIChat}, Auth: config.AuthConfig{Type: "none", BaseURL: "http://localhost:11434"}}},
		Models: []config.Model{
			{ID: "ollama/deepseek-v4-pro:cloud", ModelName: "deepseek-v4-pro:cloud", ProviderID: "ollama"},
			{ID: "claude/native", ModelName: "native", Native: true},
		},
	}
	if err := syncModels(cfg, path, config.Model{}, Route{}); err != nil {
		t.Fatalf("syncModels: %v", err)
	}
	f := readPiModels(t, path)
	ol := f.Providers[piOllamaProviderID]
	if len(ol.Models) != 1 {
		t.Fatalf("models = %d, want 1 (native skipped)", len(ol.Models))
	}
	m := ol.Models[0]
	if m.ID != "deepseek-v4-pro:cloud" || !m.Launch {
		t.Errorf("model = %+v, want id deepseek-v4-pro:cloud with _launch true", m)
	}
	if ol.API != "openai-completions" {
		t.Errorf("api not preserved: %+v", ol)
	}
	if ol.BaseURL != defaultPiOllamaBaseURL {
		t.Errorf("baseUrl = %q, want %q", ol.BaseURL, defaultPiOllamaBaseURL)
	}
	if ol.APIKey != defaultPiOllamaAPIKey {
		t.Errorf("apiKey = %q, want %q (pi placeholder)", ol.APIKey, defaultPiOllamaAPIKey)
	}
}

// syncModels must be idempotent: running it twice must not duplicate entries.
// A duplicate would grow models.json on every launch.
func TestPiSyncModelsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	writeFile(t, path, emptyPiModels)
	cfg := &config.Config{
		Providers: []config.Provider{{ID: "ollama", Protocols: []config.Protocol{config.ProtocolAnthropic, config.ProtocolOpenAIChat}, Auth: config.AuthConfig{Type: "none", BaseURL: "http://localhost:11434"}}},
		Models: []config.Model{
			{ID: "ollama/deepseek-v4-pro:cloud", ModelName: "deepseek-v4-pro:cloud", ProviderID: "ollama"},
		},
	}
	if err := syncModels(cfg, path, config.Model{}, Route{}); err != nil {
		t.Fatalf("first syncModels: %v", err)
	}
	if err := syncModels(cfg, path, config.Model{}, Route{}); err != nil {
		t.Fatalf("second syncModels: %v", err)
	}
	f := readPiModels(t, path)
	if len(f.Providers[piOllamaProviderID].Models) != 1 {
		t.Fatalf("models = %d, want 1 after two syncs", len(f.Providers[piOllamaProviderID].Models))
	}
}

// syncModels must use ModelName (bare name) as the models.json id, not the
// provider-prefixed ID. pi's catalog keys on the bare name; using the prefixed
// ID would create an entry pi never matches.
func TestPiSyncModelsUsesModelName(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	writeFile(t, path, emptyPiModels)
	cfg := &config.Config{
		Providers: []config.Provider{{ID: "ollama", Protocols: []config.Protocol{config.ProtocolAnthropic, config.ProtocolOpenAIChat}, Auth: config.AuthConfig{Type: "none", BaseURL: "http://localhost:11434"}}},
		Models: []config.Model{
			{ID: "ollama/deepseek-v4-pro:cloud", ModelName: "deepseek-v4-pro:cloud", ProviderID: "ollama"},
		},
	}
	if err := syncModels(cfg, path, config.Model{}, Route{}); err != nil {
		t.Fatalf("syncModels: %v", err)
	}
	f := readPiModels(t, path)
	if f.Providers[piOllamaProviderID].Models[0].ID != "deepseek-v4-pro:cloud" {
		t.Errorf("id = %q, want %q (bare ModelName)", f.Providers[piOllamaProviderID].Models[0].ID, "deepseek-v4-pro:cloud")
	}
}

// syncModels must leave existing entries untouched, including ones marked
// _launch: false. Removing or flipping them would change pi's own catalog.
func TestPiSyncModelsPreservesExisting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	writeFile(t, path, `{"providers":{"ollama":{"api":"openai-completions","apiKey":"ollama","baseUrl":"http://127.0.0.1:11434/v1","models":[{"_launch":false,"contextWindow":1000,"id":"manual-model","input":["text"],"reasoning":false}]}}}`)
	cfg := &config.Config{
		Providers: []config.Provider{{ID: "ollama", Protocols: []config.Protocol{config.ProtocolAnthropic, config.ProtocolOpenAIChat}, Auth: config.AuthConfig{Type: "none", BaseURL: "http://localhost:11434"}}},
		Models: []config.Model{
			{ID: "ollama/deepseek-v4-pro:cloud", ModelName: "deepseek-v4-pro:cloud", ProviderID: "ollama"},
		},
	}
	if err := syncModels(cfg, path, config.Model{}, Route{}); err != nil {
		t.Fatalf("syncModels: %v", err)
	}
	f := readPiModels(t, path)
	ol := f.Providers[piOllamaProviderID]
	if len(ol.Models) != 2 {
		t.Fatalf("models = %d, want 2 (existing + added)", len(ol.Models))
	}
	if ol.Models[0].ID != "manual-model" || ol.Models[0].Launch {
		t.Errorf("existing entry changed: %+v", ol.Models[0])
	}
}

// syncModels must return nil (not an error) when models.json does not exist.
// A missing catalog is not a failure — there is simply nothing to sync.
func TestPiSyncModelsMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	cfg := &config.Config{
		Providers: []config.Provider{{ID: "ollama", Protocols: []config.Protocol{config.ProtocolAnthropic, config.ProtocolOpenAIChat}, Auth: config.AuthConfig{Type: "none", BaseURL: "http://localhost:11434"}}},
		Models: []config.Model{
			{ID: "ollama/deepseek-v4-pro:cloud", ModelName: "deepseek-v4-pro:cloud", ProviderID: "ollama"},
		},
	}
	if err := syncModels(cfg, path, config.Model{}, Route{}); err != nil {
		t.Fatalf("syncModels on missing file = %v, want nil", err)
	}
}

// TestPiDirectModelArgPrefixesProvider is the regression for a live bug:
// pi splits --model on the first slash to find the provider, so an
// unqualified model name containing a slash (e.g. openrouter's
// "z-ai/glm-4.6") was silently resolved against provider "z-ai" instead
// of "openrouter". Direct-mode launches must prefix the provider id.
func TestPiDirectModelArgPrefixesProvider(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	piDir := filepath.Join(dir, ".pi", "agent")
	if err := os.MkdirAll(piDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(piDir, "models.json")
	writeFile(t, path, `{"providers":{"openrouter":{"apiKey":"sk-or","baseUrl":"https://openrouter.ai/api/v1","models":[{"_launch":true,"id":"z-ai/glm-4.6"}]}}}`)

	m := config.Model{ID: "openrouter/z-ai/glm-4.6", ModelName: "z-ai/glm-4.6", ProviderID: "openrouter"}
	r := config.Route{ProviderID: "openrouter", ModelRef: "z-ai/glm-4.6", Litellm: false}
	lc := piDriver{}.Build(m, false, r)
	if !argsContain(lc.Args, "--model", "openrouter/z-ai/glm-4.6") {
		t.Errorf("args = %v, want --model openrouter/z-ai/glm-4.6", lc.Args)
	}
}

func argsContain(args []string, flag, value string) bool {
	for i := 0; i < len(args)-1; i++ {
		if args[i] == flag && args[i+1] == value {
			return true
		}
	}
	return false
}

// isLaunchable must return true only when the model is present under the
// named provider AND marked _launch: true. A model present but _launch: false
// must not be launched; an entry under the wrong provider must not match.
func TestIsLaunchable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	writeFile(t, path, `{"providers":{"ollama":{"models":[{"_launch":true,"id":"good"},{"_launch":false,"id":"orphan"}]},"litellm":{"models":[{"_launch":true,"id":"ollama/good"}]}}}`)
	if !isLaunchable("ollama", "good", path) {
		t.Error("isLaunchable(ollama, good) = false, want true")
	}
	if isLaunchable("ollama", "orphan", path) {
		t.Error("isLaunchable(ollama, orphan) = true, want false (_launch false)")
	}
	if isLaunchable("ollama", "missing", path) {
		t.Error("isLaunchable(ollama, missing) = true, want false")
	}
	if !isLaunchable("litellm", "ollama/good", path) {
		t.Error("isLaunchable(litellm, ollama/good) = false, want true")
	}
	if isLaunchable("ollama", "ollama/good", path) {
		t.Error("isLaunchable(ollama, ollama/good) = true, want false (wrong provider)")
	}
}

// isLaunchable must return false (not panic) when models.json is missing or
// unparseable, so the caller falls back to pi's default model.
func TestIsLaunchableMissingOrCorrupt(t *testing.T) {
	if isLaunchable("ollama", "x", filepath.Join(t.TempDir(), "nope.json")) {
		t.Error("isLaunchable on missing file = true, want false")
	}
	path := filepath.Join(t.TempDir(), "models.json")
	writeFile(t, path, `{not valid json`)
	if isLaunchable("ollama", "x", path) {
		t.Error("isLaunchable on corrupt file = true, want false")
	}
}

// syncModels in litellm mode must put gateway models under a dedicated
// "litellm" provider keyed by full registry id, and leave pi's ollama provider
// alone. Under the "ollama" provider such entries are unreachable: pi splits
// --model on the first slash, so "ollama/<id>" would always resolve to the
// bare <id> entry and the bare name would be sent to LiteLLM (400).
func TestSyncModelsLitellm(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "models.json")
	writeFile(t, path, emptyPiModels)
	cfg := &config.Config{
		Models: []config.Model{
			{ID: "ollama/qwen3.8:27b-mlx", ModelName: "qwen3.8:27b-mlx", ProviderID: "ollama"},
		},
	}
	cfg.SetLitellmForTest(config.LitellmState{Enabled: true, URL: "http://localhost:4000", APIKey: "sk-litellm"})
	if err := syncModels(cfg, path, config.Model{}, Route{}); err != nil {
		t.Fatalf("syncModels: %v", err)
	}
	f := readPiModels(t, path)
	lw := f.Providers[piLitellmProviderID]
	if lw.BaseURL != "http://localhost:4000/v1" {
		t.Errorf("litellm baseUrl = %q, want %q", lw.BaseURL, "http://localhost:4000/v1")
	}
	if lw.APIKey != "sk-litellm" {
		t.Errorf("litellm apiKey = %q, want %q", lw.APIKey, "sk-litellm")
	}
	if len(lw.Models) != 1 || lw.Models[0].ID != "ollama/qwen3.8:27b-mlx" || !lw.Models[0].Launch {
		t.Errorf("unexpected litellm models: %v", lw.Models)
	}
	ol := f.Providers[piOllamaProviderID]
	if ol.BaseURL != defaultPiOllamaBaseURL {
		t.Errorf("ollama baseUrl = %q, want local direct preserved", ol.BaseURL)
	}
	if len(ol.Models) != 0 {
		t.Errorf("ollama models = %v, want none added in litellm mode", ol.Models)
	}
}

// Switching to litellm mode must migrate the state an older wt sync left
// behind: pi's ollama provider restored from the gateway to the local endpoint
// (its bare entries 400 through LiteLLM), the un-launchable "ollama/…" entries
// pruned from it, and gateway entries created under the litellm provider
// instead. A second sync must be a no-op. Otherwise pi keeps sending bare
// model names to LiteLLM and every launch fails with "Invalid model name".
func TestSyncModelsLitellmDedicatedProvider(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "models.json")
	writeFile(t, path, `{"providers":{"ollama":{"api":"openai-completions","apiKey":"sk-litellm","baseUrl":"http://localhost:4000/v1","models":[{"_launch":true,"id":"qwen3.8:27b-mlx"},{"_launch":true,"id":"ollama/qwen3.8:27b-mlx"},{"_launch":false,"id":"user-model"}]}}}`)
	cfg := &config.Config{
		Models: []config.Model{
			{ID: "ollama/qwen3.8:27b-mlx", ModelName: "qwen3.8:27b-mlx", ProviderID: "ollama"},
		},
	}
	cfg.SetLitellmForTest(config.LitellmState{Enabled: true, URL: "http://localhost:4000", APIKey: "sk-litellm"})
	for run := 1; run <= 2; run++ {
		if err := syncModels(cfg, path, config.Model{}, Route{}); err != nil {
			t.Fatalf("syncModels run %d: %v", run, err)
		}
	}
	f := readPiModels(t, path)
	ol := f.Providers[piOllamaProviderID]
	if ol.BaseURL != defaultPiOllamaBaseURL {
		t.Errorf("ollama baseUrl = %q, want %q (gateway redirect not reverted)", ol.BaseURL, defaultPiOllamaBaseURL)
	}
	if ol.APIKey != defaultPiOllamaAPIKey {
		t.Errorf("ollama apiKey = %q, want %q (pi placeholder; empty fails pi schema)", ol.APIKey, defaultPiOllamaAPIKey)
	}
	ids := []string{}
	for _, m := range ol.Models {
		ids = append(ids, m.ID)
	}
	if !slices.Equal(ids, []string{"qwen3.8:27b-mlx", "user-model"}) {
		t.Errorf("ollama models = %v, want bare entry + user model (prefixed artifact pruned)", ids)
	}
	lw := f.Providers[piLitellmProviderID]
	if len(lw.Models) != 1 || lw.Models[0].ID != "ollama/qwen3.8:27b-mlx" || !lw.Models[0].Launch {
		t.Errorf("unexpected litellm models: %v", lw.Models)
	}
}

// syncModels in direct mode must leave the litellm provider block alone: it
// is either wt-created (harmless stale routing the user can flip back) or a
// user's own provider config that must never be dropped.
func TestSyncModelsDirectPreservesLitellmProvider(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "models.json")
	writeFile(t, path, `{"providers":{"litellm":{"api":"openai-completions","apiKey":"sk-x","baseUrl":"http://localhost:4000/v1","models":[{"_launch":true,"id":"ollama/qwen3.8:27b-mlx"}]},"ollama":{"api":"openai-completions","apiKey":"ollama","baseUrl":"http://localhost:11434/v1","models":[]}}}`)
	cfg := &config.Config{
		Providers: []config.Provider{{ID: "ollama", Protocols: []config.Protocol{config.ProtocolAnthropic, config.ProtocolOpenAIChat}, Auth: config.AuthConfig{Type: "none", BaseURL: "http://localhost:11434"}}},
		Models: []config.Model{
			{ID: "ollama/qwen3.8:27b-mlx", ModelName: "qwen3.8:27b-mlx", ProviderID: "ollama"},
		},
	}
	if err := syncModels(cfg, path, config.Model{}, Route{}); err != nil {
		t.Fatalf("syncModels: %v", err)
	}
	f := readPiModels(t, path)
	lw := f.Providers[piLitellmProviderID]
	if len(lw.Models) != 1 || lw.BaseURL != "http://localhost:4000/v1" || lw.APIKey != "sk-x" {
		t.Errorf("litellm provider not preserved: %+v", lw)
	}
}

// syncModels in direct mode must revert a previously-gateway ollama provider
// config back to the local Ollama endpoint. If gateway settings were sticky,
// disabling gateway mode would keep pi routing through LiteLLM. The gateway
// config still carries the url/api_key the user flipped to "direct", so the
// revert can match the values wt itself wrote.
func TestSyncModelsDirectRevertsGatewayProvider(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "models.json")
	writeFile(t, path, `{"providers":{"ollama":{"api":"openai-completions","apiKey":"sk-litellm","baseUrl":"http://localhost:4000/v1","models":[]}}}`)
	cfg := &config.Config{
		Providers: []config.Provider{{ID: "ollama", Protocols: []config.Protocol{config.ProtocolAnthropic, config.ProtocolOpenAIChat}, Auth: config.AuthConfig{Type: "none", BaseURL: "http://localhost:11434"}}},
		Models: []config.Model{
			{ID: "ollama/qwen3.8:27b-mlx", ModelName: "qwen3.8:27b-mlx", ProviderID: "ollama"},
		},
	}
	cfg.SetLitellmForTest(config.LitellmState{URL: "http://localhost:4000", APIKey: "sk-litellm"})
	if err := syncModels(cfg, path, config.Model{}, Route{}); err != nil {
		t.Fatalf("syncModels: %v", err)
	}
	f := readPiModels(t, path)
	ol := f.Providers[piOllamaProviderID]
	if ol.BaseURL != defaultPiOllamaBaseURL {
		t.Errorf("baseUrl = %q, want %q", ol.BaseURL, defaultPiOllamaBaseURL)
	}
	if ol.APIKey != defaultPiOllamaAPIKey {
		t.Errorf("apiKey = %q, want %q (pi placeholder)", ol.APIKey, defaultPiOllamaAPIKey)
	}
}

// syncModels in direct mode must still revert gateway provider settings when
// no new models are added (added==0). The early-return must not skip the write
// when the provider config still needs reverting — otherwise disabling gateway
// mode leaves pi pointed at LiteLLM forever.
func TestSyncModelsDirectRevertsWhenNoModelsAdded(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "models.json")
	// The model is already present (bare ModelName from an earlier direct-mode
	// sync) but the provider block still points at the gateway from a later
	// litellm-mode run.
	writeFile(t, path, `{"providers":{"ollama":{"api":"openai-completions","apiKey":"sk-litellm","baseUrl":"http://localhost:4000/v1","models":[{"_launch":true,"id":"qwen3.8:27b-mlx"}]}}}`)
	cfg := &config.Config{
		Providers: []config.Provider{{ID: "ollama", Protocols: []config.Protocol{config.ProtocolAnthropic, config.ProtocolOpenAIChat}, Auth: config.AuthConfig{Type: "none", BaseURL: "http://localhost:11434"}}},
		Models: []config.Model{
			{ID: "ollama/qwen3.8:27b-mlx", ModelName: "qwen3.8:27b-mlx", ProviderID: "ollama"},
		},
	}
	cfg.SetLitellmForTest(config.LitellmState{URL: "http://localhost:4000", APIKey: "sk-litellm"})
	if err := syncModels(cfg, path, config.Model{}, Route{}); err != nil {
		t.Fatalf("syncModels: %v", err)
	}
	f := readPiModels(t, path)
	ol := f.Providers[piOllamaProviderID]
	if ol.BaseURL != defaultPiOllamaBaseURL {
		t.Errorf("baseUrl = %q, want %q (gateway settings not reverted)", ol.BaseURL, defaultPiOllamaBaseURL)
	}
	if ol.APIKey != defaultPiOllamaAPIKey {
		t.Errorf("apiKey = %q, want %q (pi placeholder)", ol.APIKey, defaultPiOllamaAPIKey)
	}
}

// A provider whose secret_ref is an exec: form that fails (e.g. the Vault
// credential helper isn't logged in) must abort the whole sync with that
// error, not silently skip the provider block the way a merely-unset
// os.environ/NAME secret_ref does. Before this fix, ResolveSecret had no
// error return at all, so a failing exec: helper and a genuinely-unset env
// var were indistinguishable — both produced "" and got skipped.
func TestSyncModelsDirectPropagatesExecSecretError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	writeFile(t, path, emptyPiModels)

	scriptDir := t.TempDir()
	failScript := filepath.Join(scriptDir, "fail.sh")
	if err := os.WriteFile(failScript, []byte("#!/bin/sh\necho 'no key found' >&2\nexit 2\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{
		Providers: []config.Provider{
			{ID: "corp-litellm", Auth: config.AuthConfig{Type: "api_key", BaseURL: "https://litellm.corp.example", SecretRef: "exec:" + failScript}},
		},
		Models: []config.Model{
			{ID: "corp-litellm/claude-sonnet-4-6", ModelName: "claude-sonnet-4-6", ProviderID: "corp-litellm"},
		},
	}

	// The failing provider is the one being launched, so its secret_ref
	// error must abort the sync.
	err := syncModels(cfg, path, cfg.Models[0], Route{})
	if err == nil {
		t.Fatal("syncModels: want error from failing exec: secret_ref, got nil")
	}
	if !strings.Contains(err.Error(), "no key found") {
		t.Errorf("syncModels error = %q, want it to include the helper's stderr (\"no key found\")", err.Error())
	}
}

// TestSyncModelsDirectUnrelatedProviderFailureDoesNotAbort pins the fix for
// a real launch-blocking bug: a registry with two direct-mode providers, one
// broken (a failing exec: credential helper) and one healthy, must still let
// a launch of the healthy one's model succeed. Before this fix,
// syncDirectProviders resolved every provider's secret up front and aborted
// the whole sync on the first failure, so launching a healthy ollama model
// failed just because an unrelated, broken corp-litellm provider was also in
// the registry.
func TestSyncModelsDirectUnrelatedProviderFailureDoesNotAbort(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	writeFile(t, path, emptyPiModels)

	scriptDir := t.TempDir()
	failScript := filepath.Join(scriptDir, "fail.sh")
	if err := os.WriteFile(failScript, []byte("#!/bin/sh\necho 'no key found' >&2\nexit 2\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{
		Providers: []config.Provider{
			{ID: "ollama", Protocols: []config.Protocol{config.ProtocolAnthropic, config.ProtocolOpenAIChat}, Auth: config.AuthConfig{Type: "none", BaseURL: "http://localhost:11434"}},
			{ID: "corp-litellm", Auth: config.AuthConfig{Type: "api_key", BaseURL: "https://litellm.corp.example", SecretRef: "exec:" + failScript}},
		},
		Models: []config.Model{
			{ID: "ollama/qwen3.8:27b-mlx", ModelName: "qwen3.8:27b-mlx", ProviderID: "ollama"},
			{ID: "corp-litellm/claude-sonnet-4-6", ModelName: "claude-sonnet-4-6", ProviderID: "corp-litellm"},
		},
	}

	// Launching the ollama model: corp-litellm's broken helper must not
	// abort the sync.
	target := cfg.Models[0]
	if err := syncModels(cfg, path, target, Route{}); err != nil {
		t.Fatalf("syncModels: want nil (unrelated provider's failure must not abort), got %v", err)
	}
	f := readPiModels(t, path)
	if _, ok := f.Providers["ollama"]; !ok {
		t.Error("ollama provider block missing — the launch target's own sync must still succeed")
	}
	if _, ok := f.Providers["corp-litellm"]; ok {
		t.Error("corp-litellm block written despite its secret_ref failing — should be skipped, not written")
	}
}

// syncModels in direct mode must preserve a user's own custom pi provider
// config verbatim. Only values that match the configured gateway are reverted;
// an arbitrary remote baseUrl/apiKey must survive a sync that adds a model.
func TestSyncModelsDirectPreservesCustomProvider(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "models.json")
	writeFile(t, path, `{"providers":{"ollama":{"api":"openai-completions","apiKey":"sk-remote","baseUrl":"http://192.168.1.5:11434/v1","models":[]}}}`)
	cfg := &config.Config{
		Providers: []config.Provider{{ID: "ollama", Protocols: []config.Protocol{config.ProtocolAnthropic, config.ProtocolOpenAIChat}, Auth: config.AuthConfig{Type: "none", BaseURL: "http://localhost:11434"}}},
		Models: []config.Model{
			{ID: "ollama/qwen3.8:27b-mlx", ModelName: "qwen3.8:27b-mlx", ProviderID: "ollama"},
		},
	}
	if err := syncModels(cfg, path, config.Model{}, Route{}); err != nil {
		t.Fatalf("syncModels: %v", err)
	}
	f := readPiModels(t, path)
	ol := f.Providers[piOllamaProviderID]
	if ol.BaseURL != "http://192.168.1.5:11434/v1" {
		t.Errorf("baseUrl = %q, want custom value preserved", ol.BaseURL)
	}
	if ol.APIKey != "sk-remote" {
		t.Errorf("apiKey = %q, want custom value preserved", ol.APIKey)
	}
}

// syncModels in direct mode must resync a non-ollama provider's baseUrl/apiKey
// to the registry's current values even when a block already exists, unlike
// ollama (which supports a legitimate user-customized remote endpoint — see
// TestSyncModelsDirectPreservesCustomProvider). Without this, a value wt
// itself wrote at some earlier point (e.g. a registry base_url that has since
// changed) gets permanently stuck: isLaunchable only checks that the model id
// is present and _launch:true, never the provider's baseUrl, so a stale port
// silently causes every launch against that provider to fail to connect
// (observed live: an mtplx provider block stuck on a stale port 8001 while
// the registry — and the actual running server — had moved to 8003).
func TestSyncModelsDirectResyncsStaleNonOllamaProvider(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	writeFile(t, path, `{"providers":{"mtplx":{"api":"openai-completions","apiKey":"mtplx-local","baseUrl":"http://127.0.0.1:8001/v1","models":[{"_launch":true,"id":"Youssofal/Qwen3.6-35B-A3B-MTPLX-Optimized-Balance"}]}}}`)
	cfg := &config.Config{
		Providers: []config.Provider{
			{ID: "mtplx", Protocols: []config.Protocol{config.ProtocolOpenAIChat}, Auth: config.AuthConfig{Type: "none", BaseURL: "http://localhost:8003/v1"}},
		},
		Models: []config.Model{
			{ID: "mtplx/Youssofal--Qwen3.6-35B-A3B-MTPLX-Optimized-Balance", ModelName: "Youssofal/Qwen3.6-35B-A3B-MTPLX-Optimized-Balance", ProviderID: "mtplx"},
		},
	}
	if err := syncModels(cfg, path, config.Model{}, Route{}); err != nil {
		t.Fatalf("syncModels: %v", err)
	}
	f := readPiModels(t, path)
	p := f.Providers["mtplx"]
	if p.BaseURL != "http://localhost:8003/v1" {
		t.Errorf("baseUrl = %q, want the registry's current value %q (stale wt-written value must not stick)", p.BaseURL, "http://localhost:8003/v1")
	}
	if p.APIKey != defaultPiOllamaAPIKey {
		t.Errorf("apiKey = %q, want %q (resynced placeholder)", p.APIKey, defaultPiOllamaAPIKey)
	}
}

// TestSyncModelsDirectWritesMtplxWhereWtServesIt verifies pi's direct mtplx
// block gets the address wt's own probes use (#348): a registry base_url with
// no port means the port `wt start` serves mtplx on. Written as it stands in
// the registry, pi dials port 80 and cannot reach the model wt just started.
func TestSyncModelsDirectWritesMtplxWhereWtServesIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	// The block as an earlier wt wrote it, from the url as it stands.
	writeFile(t, path, `{"providers":{"mtplx":{"api":"openai-completions","apiKey":"mtplx-local","baseUrl":"http://127.0.0.1/v1","models":[{"_launch":true,"id":"Y/Q35"}]}}}`)
	cfg := &config.Config{
		Providers: []config.Provider{
			{ID: "mtplx", Protocols: []config.Protocol{config.ProtocolOpenAIChat}, Auth: config.AuthConfig{Type: "none", BaseURL: "http://127.0.0.1/v1"}},
		},
		Models: []config.Model{
			{ID: "mtplx/Y--Q35", ModelName: "Y/Q35", ProviderID: "mtplx"},
		},
	}
	if err := syncModels(cfg, path, config.Model{}, Route{}); err != nil {
		t.Fatalf("syncModels: %v", err)
	}
	if got := readPiModels(t, path).Providers["mtplx"].BaseURL; got != "http://127.0.0.1:8003/v1" {
		t.Errorf("baseUrl = %q, want http://127.0.0.1:8003/v1", got)
	}
}

// A non-ollama provider block holding a model wt doesn't recognize (i.e. not
// one of the registry's own models for that provider id) must be treated as
// the user's own independently-configured pi provider, not wt-owned — its
// baseUrl/apiKey must survive a sync untouched, the same protection ollama
// gets via its fixed-pattern check (TestSyncModelsDirectPreservesCustomProvider).
// Without this, TestSyncModelsDirectResyncsStaleNonOllamaProvider's fix for
// stale wt-written values would also silently clobber a user's personal
// "openrouter" (or any other) provider block that happens to share a
// provider id with the registry.
func TestSyncModelsDirectPreservesForeignNonOllamaProvider(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	writeFile(t, path, `{"providers":{"openrouter":{"api":"openai-completions","apiKey":"sk-personal-key","baseUrl":"https://openrouter.ai/api/v1","models":[{"_launch":true,"id":"anthropic/claude-opus-4"}]}}}`)
	cfg := &config.Config{
		Providers: []config.Provider{
			{ID: "openrouter", Protocols: []config.Protocol{config.ProtocolOpenAIChat}, Auth: config.AuthConfig{Type: "secret_ref", SecretRef: "sk-registry-key", BaseURL: "https://openrouter.ai/api/v2"}},
		},
		Models: []config.Model{
			{ID: "openrouter/z-ai/glm-5.3-flash", ModelName: "z-ai/glm-5.3-flash", ProviderID: "openrouter"},
		},
	}
	if err := syncModels(cfg, path, config.Model{}, Route{}); err != nil {
		t.Fatalf("syncModels: %v", err)
	}
	f := readPiModels(t, path)
	p := f.Providers["openrouter"]
	if p.BaseURL != "https://openrouter.ai/api/v1" {
		t.Errorf("baseUrl = %q, want the user's own value preserved", p.BaseURL)
	}
	if p.APIKey != "sk-personal-key" {
		t.Errorf("apiKey = %q, want the user's own key preserved", p.APIKey)
	}
	foundForeign, foundRegistry := false, false
	for _, m := range p.Models {
		if m.ID == "anthropic/claude-opus-4" {
			foundForeign = true
		}
		if m.ID == "z-ai/glm-5.3-flash" {
			foundRegistry = true
		}
	}
	if !foundForeign {
		t.Error("user's own model entry was removed")
	}
	if !foundRegistry {
		t.Error("registry model entry was not added alongside the user's own")
	}
}

// A non-ollama block explicitly marked _wtOwned must resync its
// baseUrl/apiKey even when one of its existing model ids is no longer in the
// registry's current model set for that provider — the scenario a plain
// model rename/removal produces (delete the old registry entry, add a new
// variant; see docs/guides/10-mlx-lm-quantization.md). Without the marker,
// the legacy model-membership inference alone would misclassify this block
// as foreign and re-introduce the exact stale-baseUrl bug
// TestSyncModelsDirectResyncsStaleNonOllamaProvider fixed, permanently, since
// model entries are only ever appended and never pruned.
func TestSyncModelsDirectMarkedBlockSurvivesModelRename(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	writeFile(t, path, `{"providers":{"mtplx":{"api":"openai-completions","apiKey":"mtplx-local","baseUrl":"http://127.0.0.1:8001/v1","models":[{"_launch":true,"id":"old-quant-variant"}],"_wtOwned":true}}}`)
	cfg := &config.Config{
		Providers: []config.Provider{
			{ID: "mtplx", Protocols: []config.Protocol{config.ProtocolOpenAIChat}, Auth: config.AuthConfig{Type: "none", BaseURL: "http://localhost:8003/v1"}},
		},
		Models: []config.Model{
			// Registry has moved on to a new variant; "old-quant-variant" no
			// longer appears anywhere in cfg.Models for this provider.
			{ID: "mtplx/new-quant-variant", ModelName: "new-quant-variant", ProviderID: "mtplx"},
		},
	}
	if err := syncModels(cfg, path, config.Model{}, Route{}); err != nil {
		t.Fatalf("syncModels: %v", err)
	}
	f := readPiModels(t, path)
	p := f.Providers["mtplx"]
	if p.BaseURL != "http://localhost:8003/v1" {
		t.Errorf("baseUrl = %q, want the registry's current value %q (marker must survive the stale old-quant-variant id)", p.BaseURL, "http://localhost:8003/v1")
	}
	if p.APIKey != defaultPiOllamaAPIKey {
		t.Errorf("apiKey = %q, want %q (resynced placeholder)", p.APIKey, defaultPiOllamaAPIKey)
	}
}

// A legacy (pre-marker) non-ollama block that the model-membership inference
// confirms as wt-owned must get _wtOwned stamped onto it, so it stays
// resyncable even after a future registry model rename/removal would
// otherwise defeat that inference (see
// TestSyncModelsDirectMarkedBlockSurvivesModelRename). This is the
// self-migration path: no user action is needed to adopt the marker.
func TestSyncModelsDirectStampsLegacyOwnedBlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	writeFile(t, path, `{"providers":{"mtplx":{"api":"openai-completions","apiKey":"mtplx-local","baseUrl":"http://127.0.0.1:8001/v1","models":[{"_launch":true,"id":"Youssofal/Qwen3.6-35B-A3B-MTPLX-Optimized-Balance"}]}}}`)
	cfg := &config.Config{
		Providers: []config.Provider{
			{ID: "mtplx", Protocols: []config.Protocol{config.ProtocolOpenAIChat}, Auth: config.AuthConfig{Type: "none", BaseURL: "http://localhost:8003/v1"}},
		},
		Models: []config.Model{
			{ID: "mtplx/Youssofal--Qwen3.6-35B-A3B-MTPLX-Optimized-Balance", ModelName: "Youssofal/Qwen3.6-35B-A3B-MTPLX-Optimized-Balance", ProviderID: "mtplx"},
		},
	}
	if err := syncModels(cfg, path, config.Model{}, Route{}); err != nil {
		t.Fatalf("syncModels: %v", err)
	}
	f := readPiModels(t, path)
	if !f.Providers["mtplx"].WTOwned {
		t.Error("_wtOwned was not stamped onto a block the legacy inference confirmed as wt-owned")
	}
}

// A foreign non-ollama block (the user's own independently-configured
// provider) must never gain the _wtOwned marker, even though wt still
// appends registry models into its model list (see
// TestSyncModelsDirectPreservesForeignNonOllamaProvider). Otherwise a later
// sync would treat it as wt's to rewrite and clobber the user's baseUrl/apiKey.
func TestSyncModelsDirectForeignBlockNeverMarked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	writeFile(t, path, `{"providers":{"openrouter":{"api":"openai-completions","apiKey":"sk-personal-key","baseUrl":"https://openrouter.ai/api/v1","models":[{"_launch":true,"id":"anthropic/claude-opus-4"}]}}}`)
	cfg := &config.Config{
		Providers: []config.Provider{
			{ID: "openrouter", Protocols: []config.Protocol{config.ProtocolOpenAIChat}, Auth: config.AuthConfig{Type: "secret_ref", SecretRef: "sk-registry-key", BaseURL: "https://openrouter.ai/api/v2"}},
		},
		Models: []config.Model{
			{ID: "openrouter/z-ai/glm-5.3-flash", ModelName: "z-ai/glm-5.3-flash", ProviderID: "openrouter"},
		},
	}
	if err := syncModels(cfg, path, config.Model{}, Route{}); err != nil {
		t.Fatalf("syncModels: %v", err)
	}
	f := readPiModels(t, path)
	p := f.Providers["openrouter"]
	if p.WTOwned {
		t.Error("_wtOwned was set on a foreign provider block")
	}
	if p.BaseURL != "https://openrouter.ai/api/v1" || p.APIKey != "sk-personal-key" {
		t.Error("foreign block's baseUrl/apiKey were not preserved")
	}
}

// A foreign non-ollama block with no models yet (the user is still setting
// it up, or cleared it to re-add fresh entries) must not be misclassified as
// wt-owned. The legacy inference treats "every existing model is one wt
// would write" as ownership proof, which is vacuously true over an empty
// set — without an explicit guard an empty foreign block would have its
// baseUrl/apiKey clobbered on the very first sync.
func TestSyncModelsDirectForeignEmptyBlockNeverAdopted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	writeFile(t, path, `{"providers":{"openrouter":{"api":"openai-completions","apiKey":"sk-personal-key","baseUrl":"https://openrouter.ai/api/v1","models":[]}}}`)
	cfg := &config.Config{
		Providers: []config.Provider{
			{ID: "openrouter", Protocols: []config.Protocol{config.ProtocolOpenAIChat}, Auth: config.AuthConfig{Type: "secret_ref", SecretRef: "sk-registry-key", BaseURL: "https://openrouter.ai/api/v2"}},
		},
		Models: []config.Model{
			{ID: "openrouter/z-ai/glm-5.3-flash", ModelName: "z-ai/glm-5.3-flash", ProviderID: "openrouter"},
		},
	}
	if err := syncModels(cfg, path, config.Model{}, Route{}); err != nil {
		t.Fatalf("syncModels: %v", err)
	}
	f := readPiModels(t, path)
	p := f.Providers["openrouter"]
	if p.WTOwned {
		t.Error("_wtOwned was set on a foreign provider block with no existing models")
	}
	if p.BaseURL != "https://openrouter.ai/api/v1" {
		t.Errorf("baseUrl = %q, want the user's own value preserved", p.BaseURL)
	}
	if p.APIKey != "sk-personal-key" {
		t.Errorf("apiKey = %q, want the user's own key preserved", p.APIKey)
	}
}

// syncModels in litellm mode must create models.json when it does not exist,
// so a fresh pi install routes through LiteLLM on the very first launch
// instead of silently bypassing the gateway.
func TestSyncModelsLitellmCreatesMissingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "models.json")
	cfg := &config.Config{
		Models: []config.Model{
			{ID: "ollama/qwen3.8:27b-mlx", ModelName: "qwen3.8:27b-mlx", ProviderID: "ollama"},
		},
	}
	cfg.SetLitellmForTest(config.LitellmState{Enabled: true, URL: "http://localhost:4000", APIKey: "sk-litellm"})
	if err := syncModels(cfg, path, config.Model{}, Route{}); err != nil {
		t.Fatalf("syncModels: %v", err)
	}
	f := readPiModels(t, path)
	lw := f.Providers[piLitellmProviderID]
	if lw.BaseURL != "http://localhost:4000/v1" {
		t.Errorf("baseUrl = %q, want %q", lw.BaseURL, "http://localhost:4000/v1")
	}
	if lw.APIKey != "sk-litellm" {
		t.Errorf("apiKey = %q, want %q", lw.APIKey, "sk-litellm")
	}
	if len(lw.Models) != 1 || lw.Models[0].ID != "ollama/qwen3.8:27b-mlx" {
		t.Errorf("unexpected models: %v", lw.Models)
	}
}

// piDriver.Build in litellm mode must pass the registry id routed through the
// wt-created provider as --model ("litellm/<registry-id>"). pi splits --model
// on the first slash, so "litellm" must carry the entry while the full id —
// which itself contains a slash — lands verbatim in the request body that
// LiteLLM dispatches on. Passing the bare name or a bare "<id>" resolves to
// the wrong entry and 400s at the gateway.
func TestPiBuildLitellm(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	piDir := filepath.Join(dir, ".pi", "agent")
	if err := os.MkdirAll(piDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(piDir, "models.json")
	writeFile(t, path, `{"providers":{"litellm":{"models":[{"_launch":true,"id":"ollama/qwen3.8:27b-mlx"}]}}}`)

	m := config.Model{ID: "ollama/qwen3.8:27b-mlx", ModelName: "qwen3.8:27b-mlx", ProviderID: "ollama"}
	gw := config.LitellmState{Enabled: true, URL: "http://localhost:4000", APIKey: "sk-litellm"}
	lc := piDriver{}.Build(m, false, routeFor(m, gw))
	if !slices.Equal(lc.Args, []string{"--model", "litellm/ollama/qwen3.8:27b-mlx"}) {
		t.Fatalf("expected --model litellm/<registry id>, got %v", lc.Args)
	}
}

// piDriver.Build in litellm mode must fall back to pi's default model with a
// warning when the gateway entry is not present/launchable in models.json —
// for example before the first sync or when the user disabled the entry.
func TestPiBuildLitellmNotConfigured(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	piDir := filepath.Join(dir, ".pi", "agent")
	if err := os.MkdirAll(piDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(piDir, "models.json"), `{"providers":{"ollama":{"models":[{"_launch":true,"id":"ollama/qwen3.8:27b-mlx"}]}}}`)

	m := config.Model{ID: "ollama/qwen3.8:27b-mlx", ModelName: "qwen3.8:27b-mlx", ProviderID: "ollama"}
	gw := config.LitellmState{Enabled: true, URL: "http://localhost:4000", APIKey: "sk-litellm"}
	lc := piDriver{}.Build(m, false, routeFor(m, gw))
	if len(lc.Args) != 0 {
		t.Fatalf("args = %v, want none (fallback to default)", lc.Args)
	}
	if lc.Warn == "" {
		t.Error("warn should be set when falling back")
	}
}

// syncModels in direct mode must write a schema-valid block when it creates
// a provider block that pi's catalog does not have yet (e.g. openrouter, the
// first provider with a secret_ref): baseUrl/apiKey/api must all be
// non-empty, since pi's schema rejects the WHOLE models.json over an empty
// field and every --model lookup then fails. This regression was caught live
// when a direct-mode launch created the openrouter block with empty
// identity fields and pi rejected the file ("No models available").
func TestSyncModelsDirectCreatesSchemaValidProviderBlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	writeFile(t, path, emptyPiModels) // only the ollama block exists
	cfg := &config.Config{
		Providers: []config.Provider{
			{ID: "ollama", Protocols: []config.Protocol{config.ProtocolAnthropic, config.ProtocolOpenAIChat}, Auth: config.AuthConfig{Type: "none", BaseURL: "http://localhost:11434"}},
			{ID: "openrouter", Protocols: []config.Protocol{config.ProtocolOpenAIChat}, Auth: config.AuthConfig{Type: "secret_ref", SecretRef: "sk-or-literal", BaseURL: "https://openrouter.ai/api/v1"}},
		},
		Models: []config.Model{
			{ID: "openrouter/z-ai/glm-5.3-flash", ModelName: "z-ai/glm-5.3-flash", ProviderID: "openrouter"},
		},
	}
	if err := syncModels(cfg, path, config.Model{}, Route{}); err != nil {
		t.Fatalf("syncModels: %v", err)
	}
	f := readPiModels(t, path)
	p := f.Providers["openrouter"]
	if p.BaseURL != "https://openrouter.ai/api/v1" {
		t.Errorf("baseUrl = %q, want https://openrouter.ai/api/v1 (empty would invalidate the whole models.json)", p.BaseURL)
	}
	if p.APIKey != "sk-or-literal" {
		t.Errorf("apiKey = %q, want the resolved secret", p.APIKey)
	}
	if p.API != "openai-completions" {
		t.Errorf("api = %q, want openai-completions", p.API)
	}
	if len(p.Models) != 1 || p.Models[0].ID != "z-ai/glm-5.3-flash" {
		t.Errorf("models = %+v, want the bare ModelName entry", p.Models)
	}
}

// The corp-litellm gateway's Bedrock-backed models reject the OpenAI `store`
// param outright (400 UnsupportedParamsError) instead of dropping it, and
// pi's openai-completions client defaults to sending store:false for any
// provider it doesn't special-case. wt must write compat.supportsStore:
// false into the corp-litellm provider block so pi stops sending the param.
func TestSyncModelsDirectSetsCorpLitellmSupportsStoreFalse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	writeFile(t, path, emptyPiModels)
	cfg := &config.Config{
		Providers: []config.Provider{
			{ID: "corp-litellm", Auth: config.AuthConfig{Type: "api_key", BaseURL: "https://litellm.corp.example", SecretRef: "sk-literal"}},
		},
		Models: []config.Model{
			{ID: "corp-litellm/claude-sonnet-4-6", ModelName: "claude-sonnet-4-6", ProviderID: "corp-litellm"},
		},
	}
	if err := syncModels(cfg, path, config.Model{}, Route{}); err != nil {
		t.Fatalf("syncModels: %v", err)
	}
	p := readPiModels(t, path).Providers["corp-litellm"]
	if p.Compat == nil || p.Compat.SupportsStore == nil || *p.Compat.SupportsStore != false {
		t.Errorf("compat = %+v, want supportsStore: false", p.Compat)
	}
}

// A provider whose secret_ref resolves to empty (env var unset) must be
// skipped entirely: writing its block would either carry an empty apiKey
// (schema-invalid) or lose the identity fields.
func TestSyncModelsSkipsProviderWithUnresolvableSecret(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	writeFile(t, path, emptyPiModels)
	t.Setenv("OPENROUTER_API_KEY", "")
	cfg := &config.Config{
		Providers: []config.Provider{
			{ID: "openrouter", Protocols: []config.Protocol{config.ProtocolOpenAIChat}, Auth: config.AuthConfig{Type: "secret_ref", SecretRef: "OPENROUTER_API_KEY", BaseURL: "https://openrouter.ai/api/v1"}},
		},
		Models: []config.Model{
			{ID: "openrouter/z-ai/glm-5.3-flash", ModelName: "z-ai/glm-5.3-flash", ProviderID: "openrouter"},
		},
	}
	if err := syncModels(cfg, path, config.Model{}, Route{}); err != nil {
		t.Fatalf("syncModels: %v", err)
	}
	if _, ok := readPiModels(t, path).Providers["openrouter"]; ok {
		t.Error("openrouter block written despite unresolvable secret — would poison the catalog with an empty apiKey")
	}
}

// TestPiDriverDeclaresWrapperAndEnvProfileMechanisms verifies pi's
// ProfileMechanisms is exactly {wrapper, env} — wrapper is the little-coder
// integration; env is allowed because profile env lands on the launched
// process (cmd/wt applies env before the wrapper), which with the
// little-coder wrapper is little-coder itself and its LITTLE_CODER_*
// whitelist gate reads it. Anything else (args/config_file) must still fail
// Validate rather than silently doing nothing.
func TestPiDriverDeclaresWrapperAndEnvProfileMechanisms(t *testing.T) {
	mechs := piDriver{}.ProfileMechanisms()
	want := map[profiles.Mechanism]bool{profiles.MechanismWrapper: true, profiles.MechanismEnv: true}
	if len(mechs) != len(want) {
		t.Fatalf("ProfileMechanisms() = %v, want exactly %v", mechs, want)
	}
	got := map[profiles.Mechanism]bool{}
	for _, m := range mechs {
		got[m] = true
		if !want[m] {
			t.Errorf("unexpected mechanism %q", m)
		}
	}
	for m := range want {
		if !got[m] {
			t.Errorf("ProfileMechanisms() = %v, missing expected mechanism %q", mechs, m)
		}
	}
}

// TestPiDriverRequiredMechanismCouplesEnvToWrapper verifies pi declares
// (via profiles.MechanismRequirer) that env requires wrapper on the same
// profile entry — env has no effect on bare pi, so profiles.Validate must
// reject a profile setting env without wrapper (code-review regression
// lock: ProfileMechanisms alone let such a profile pass validation
// cleanly, only to silently no-op at launch time).
func TestPiDriverRequiredMechanismCouplesEnvToWrapper(t *testing.T) {
	required, ok := piDriver{}.RequiredMechanism(profiles.MechanismEnv)
	if !ok || required != profiles.MechanismWrapper {
		t.Errorf("RequiredMechanism(env) = (%q, %v), want (wrapper, true)", required, ok)
	}
	if _, ok := (piDriver{}).RequiredMechanism(profiles.MechanismWrapper); ok {
		t.Error("RequiredMechanism(wrapper) reports a requirement, want none")
	}
}

// discoveredModel builds the config.Model wt hands a driver for a local model
// that is on disk but has no registry.toml entry (#179 Phase B): it is not in
// cfg.Models, and its id is config.DiscoveredModelID(family, artifact).
func discoveredModel(providerID, artifact string) config.Model {
	return config.Model{
		ID:         config.DiscoveredModelID(providerID, artifact),
		ModelName:  artifact,
		ProviderID: providerID,
		Location:   config.LocationLocal,
		Source:     config.SourceDiscovered,
	}
}

// discoveredCfg is a registry with the two local providers a discovered model
// can belong to plus one registered ollama model, so a test can tell "the
// target was synced" apart from "the registry models were synced".
func discoveredCfg() *config.Config {
	return &config.Config{
		Providers: []config.Provider{
			{ID: "ollama", Location: config.LocationLocal, Auth: config.AuthConfig{Type: "none", BaseURL: "http://localhost:11434"}},
			{ID: "mtplx", Location: config.LocationLocal, Auth: config.AuthConfig{Type: "none", BaseURL: "http://localhost:8003/v1"}},
		},
		Models: []config.Model{
			{ID: "ollama/qwen3.8:27b-mlx", ModelName: "qwen3.8:27b-mlx", ProviderID: "ollama", Location: config.LocationLocal},
		},
	}
}

// piHomeModelsPath points HOME at a temp dir and returns the models.json path
// piDriver.Build will read there, so a test can run syncModels and Build
// against the same file without touching the developer's real ~/.pi.
func piHomeModelsPath(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	piDir := filepath.Join(dir, ".pi", "agent")
	if err := os.MkdirAll(piDir, 0o755); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(piDir, "models.json")
}

// piBuildFor resolves m's route the way BuildLaunchCmd does and runs
// piDriver.Build on it.
func piBuildFor(t *testing.T, cfg *config.Config, m config.Model) LaunchCmd {
	t.Helper()
	r, err := cfg.ResolveRoute(m, piDriver{}.Protocols())
	if err != nil {
		t.Fatalf("ResolveRoute(%s): %v", m.ID, err)
	}
	return piDriver{}.Build(m, false, r)
}

// discoveredTargets are the two shapes found in host acceptance: an ollama
// tag, and an mtplx artifact whose name itself contains a slash (org/name),
// which makes a three-segment --model value pi splits on the FIRST slash.
var discoveredTargets = []config.Model{
	discoveredModel("ollama", "llama3.2:1b"),
	discoveredModel("mtplx", "Youssofal/Qwen3.6-35B-A3B-MTPLX-Optimized-Balance"),
}

// TestSyncModelsLitellmAddsDiscoveredTarget verifies a discovered launch
// target (on disk, no registry entry, so absent from cfg.Models) gets a
// litellm entry keyed by its discovered id, and that Build then passes
// --model litellm/<id> with no warning. Without it pi silently launches its
// own default model instead of the one the user picked — and wt smoke
// reported that as PASS (#179 Phase B host acceptance).
func TestSyncModelsLitellmAddsDiscoveredTarget(t *testing.T) {
	for _, target := range discoveredTargets {
		t.Run(target.ID, func(t *testing.T) {
			path := piHomeModelsPath(t)
			writeFile(t, path, emptyPiModels)
			cfg := discoveredCfg()
			cfg.SetLitellmForTest(config.LitellmState{Enabled: true, URL: "http://localhost:4000", APIKey: "sk-litellm"})
			if err := syncModels(cfg, path, target, Route{}); err != nil {
				t.Fatalf("syncModels: %v", err)
			}
			models := readPiModels(t, path).Providers[piLitellmProviderID].Models
			if len(models) != 2 {
				t.Fatalf("litellm models = %+v, want the registry model plus the discovered target", models)
			}
			want := piModel{Launch: true, ContextWindow: 262144, ID: target.ID, Input: []string{"text", "image"}, Reasoning: true}
			got := models[1]
			if got.ID != want.ID || !got.Launch || got.ContextWindow != want.ContextWindow || !slices.Equal(got.Input, want.Input) || !got.Reasoning {
				t.Errorf("target entry = %+v, want %+v (same fields a registry model gets)", got, want)
			}

			lc := piBuildFor(t, cfg, target)
			if !slices.Equal(lc.Args, []string{"--model", "litellm/" + target.ID}) {
				t.Errorf("args = %v, want --model litellm/%s", lc.Args, target.ID)
			}
			if lc.Warn != "" || lc.ModelFallback {
				t.Errorf("Warn = %q, ModelFallback = %v, want a clean launch on the picked model", lc.Warn, lc.ModelFallback)
			}

			before, _ := os.ReadFile(path)
			if err := syncModels(cfg, path, target, Route{}); err != nil {
				t.Fatalf("second syncModels: %v", err)
			}
			after, _ := os.ReadFile(path)
			if string(before) != string(after) {
				t.Errorf("second sync rewrote models.json:\nbefore: %s\nafter:  %s", before, after)
			}
		})
	}
}

// TestSyncModelsDirectAddsDiscoveredTarget verifies the direct-mode half: a
// discovered launch target is written under the pi provider named after its
// registry provider, keyed by the provider-side artifact name and using that
// provider's base_url, and Build passes --model <provider>/<artifact> with no
// warning. The mtplx case pins the two-slash name: pi splits --model on the
// first slash, so the entry id must be the whole "org/name". A regression
// launches pi on its default model instead of the picked one.
func TestSyncModelsDirectAddsDiscoveredTarget(t *testing.T) {
	wantBaseURL := map[string]string{"ollama": "http://localhost:11434/v1", "mtplx": "http://localhost:8003/v1"}
	for _, target := range discoveredTargets {
		t.Run(target.ID, func(t *testing.T) {
			path := piHomeModelsPath(t)
			writeFile(t, path, emptyPiModels)
			cfg := discoveredCfg()
			if err := syncModels(cfg, path, target, Route{}); err != nil {
				t.Fatalf("syncModels: %v", err)
			}
			p := readPiModels(t, path).Providers[target.ProviderID]
			if p.BaseURL != wantBaseURL[target.ProviderID] || p.APIKey == "" || p.API != "openai-completions" {
				t.Errorf("provider block = %+v, want baseUrl %q with a non-empty apiKey and api", p, wantBaseURL[target.ProviderID])
			}
			if !slices.ContainsFunc(p.Models, func(m piModel) bool { return m.ID == target.ModelName && m.Launch }) {
				t.Fatalf("%s models = %+v, want a _launch entry %q", target.ProviderID, p.Models, target.ModelName)
			}

			lc := piBuildFor(t, cfg, target)
			if !slices.Equal(lc.Args, []string{"--model", target.ProviderID + "/" + target.ModelName}) {
				t.Errorf("args = %v, want --model %s/%s", lc.Args, target.ProviderID, target.ModelName)
			}
			if lc.Warn != "" || lc.ModelFallback {
				t.Errorf("Warn = %q, ModelFallback = %v, want a clean launch on the picked model", lc.Warn, lc.ModelFallback)
			}

			before, _ := os.ReadFile(path)
			if err := syncModels(cfg, path, target, Route{}); err != nil {
				t.Fatalf("second syncModels: %v", err)
			}
			after, _ := os.ReadFile(path)
			if string(before) != string(after) {
				t.Errorf("second sync rewrote models.json:\nbefore: %s\nafter:  %s", before, after)
			}
		})
	}
}

// TestSyncModelsTargetAlreadyCoveredChangesNothing verifies the target only
// ever ADDS a missing entry: a target that is a registry model, and the zero
// config.Model (no launch in progress), both produce byte-for-byte the file a
// target-less sync does, in both routing modes. Otherwise every launch of a
// registered model would duplicate its entry or rewrite the catalog.
func TestSyncModelsTargetAlreadyCoveredChangesNothing(t *testing.T) {
	for _, litellm := range []bool{false, true} {
		cfg := discoveredCfg()
		if litellm {
			cfg.SetLitellmForTest(config.LitellmState{Enabled: true, URL: "http://localhost:4000", APIKey: "sk-litellm"})
		}
		sync := func(target config.Model) string {
			path := filepath.Join(t.TempDir(), "models.json")
			writeFile(t, path, emptyPiModels)
			if err := syncModels(cfg, path, target, Route{}); err != nil {
				t.Fatalf("syncModels: %v", err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			return string(data)
		}
		base := sync(config.Model{})
		if got := sync(cfg.Models[0]); got != base {
			t.Errorf("litellm=%v: registry-model target changed the file:\nzero target: %s\nregistry:    %s", litellm, base, got)
		}
		if strings.Contains(base, "llama3.2:1b") {
			t.Errorf("litellm=%v: zero target wrote an entry that is not in the registry: %s", litellm, base)
		}
	}
}

// TestSyncedModelsAddsOnlyAnUncoveredTarget pins the "covered" rule itself
// (#195). TestSyncModelsTargetAlreadyCoveredChangesNothing cannot: the entry
// writers skip a key that is already present, so with the rule deleted a
// registry-model target is appended, written to the same key, and the file
// comes out identical. What the rule decides is visible here — the model set
// — and in the one case the writers cannot absorb: a target that is the same
// provider-side model as a registry entry under a different id, which would
// otherwise get a second litellm entry for a model the catalog already has.
func TestSyncedModelsAddsOnlyAnUncoveredTarget(t *testing.T) {
	cfg := discoveredCfg()
	reg := cfg.Models[0]
	sameModelOtherID := config.Model{ID: "ollama/alias", ProviderID: reg.ProviderID, ModelName: reg.ModelName, Location: config.LocationLocal}
	for name, target := range map[string]config.Model{
		"a registry model":                       reg,
		"the same provider-side model, new id":   sameModelOtherID,
		"a native model":                         {ID: "claude/opus", ProviderID: "claude", ModelName: "opus", Native: true},
		"a target with no model name":            {ID: "ollama/x", ProviderID: "ollama"},
		"the zero model (no launch in progress)": {},
	} {
		if got := syncedModels(cfg, target); len(got) != len(cfg.Models) {
			t.Errorf("%s: synced %d models, want the registry's %d — the target is covered", name, len(got), len(cfg.Models))
		}
	}
	discovered := config.Model{ID: "ollama/llama3.2:1b", ProviderID: "ollama", ModelName: "llama3.2:1b", Location: config.LocationLocal}
	got := syncedModels(cfg, discovered)
	if len(got) != len(cfg.Models)+1 || got[len(got)-1].ID != discovered.ID {
		t.Fatalf("discovered target: synced %+v, want the registry models plus the target", got)
	}
	if len(cfg.Models) != 1 {
		t.Fatalf("syncedModels grew cfg.Models to %d", len(cfg.Models))
	}

	// The same rule, seen in the file: through LiteLLM an entry is keyed by
	// id, so only the covered check keeps the alias from getting one.
	cfg.SetLitellmForTest(config.LitellmState{Enabled: true, URL: "http://localhost:4000", APIKey: "sk-litellm"})
	sync := func(target config.Model) string {
		path := filepath.Join(t.TempDir(), "models.json")
		writeFile(t, path, emptyPiModels)
		if err := syncModels(cfg, path, target, Route{}); err != nil {
			t.Fatalf("syncModels: %v", err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if base, got := sync(config.Model{}), sync(sameModelOtherID); got != base || strings.Contains(got, "ollama/alias") {
		t.Errorf("a target the registry already serves under another id changed the file:\nno target: %s\nalias:     %s", base, got)
	}
}

// TestSyncModelsDirectDiscoveredTargetSkipsProviderWithoutBaseURL verifies a
// discovered target whose provider has no registry row, or a row with no
// base_url, writes nothing — the same skip registry models get. A block
// written with an empty baseUrl makes pi reject the WHOLE models.json.
func TestSyncModelsDirectDiscoveredTargetSkipsProviderWithoutBaseURL(t *testing.T) {
	for _, providers := range [][]config.Provider{
		nil,
		{{ID: "mtplx", Location: config.LocationLocal, Auth: config.AuthConfig{Type: "none"}}},
	} {
		path := filepath.Join(t.TempDir(), "models.json")
		writeFile(t, path, emptyPiModels)
		cfg := &config.Config{Providers: providers}
		if err := syncModels(cfg, path, discoveredTargets[1], Route{}); err != nil {
			t.Fatalf("syncModels: %v", err)
		}
		if _, ok := readPiModels(t, path).Providers["mtplx"]; ok {
			t.Errorf("providers=%+v: mtplx block written without a base_url", providers)
		}
	}
}

// TestSyncModelsDirectDiscoveredTargetKeepsForeignBlock verifies a discovered
// target landing in a provider block the user configured themselves appends
// its entry without rewriting the block's baseUrl/apiKey, removing or
// reordering its models, or stamping it wt-owned. Otherwise launching one
// discovered model would silently repoint the user's own pi provider.
func TestSyncModelsDirectDiscoveredTargetKeepsForeignBlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	writeFile(t, path, `{"providers":{"mtplx":{"api":"openai-completions","apiKey":"mine","baseUrl":"http://my-box:9000/v1","models":[{"_launch":true,"id":"my/own-model"}]}}}`)
	target := discoveredTargets[1]
	if err := syncModels(discoveredCfg(), path, target, Route{}); err != nil {
		t.Fatalf("syncModels: %v", err)
	}
	p := readPiModels(t, path).Providers["mtplx"]
	if p.BaseURL != "http://my-box:9000/v1" || p.APIKey != "mine" || p.WTOwned {
		t.Errorf("foreign block rewritten: %+v", p)
	}
	if len(p.Models) != 2 || p.Models[0].ID != "my/own-model" || p.Models[1].ID != target.ModelName {
		t.Errorf("models = %+v, want the user's entry first, then the target appended", p.Models)
	}
}

// TestSyncModelsLitellmKeepsDiscoveredDirectEntry verifies the litellm-mode
// cleanup (revertOllamaProvider) does not prune the entry a direct-mode
// launch of a discovered ollama model wrote under pi's ollama provider.
// Pruning it would make the next direct-mode launch re-add it at the end —
// reordering the user's catalog on every routing toggle.
func TestSyncModelsLitellmKeepsDiscoveredDirectEntry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	writeFile(t, path, emptyPiModels)
	target := discoveredTargets[0]
	cfg := discoveredCfg()
	if err := syncModels(cfg, path, target, Route{}); err != nil {
		t.Fatalf("direct syncModels: %v", err)
	}
	cfg.SetLitellmForTest(config.LitellmState{Enabled: true, URL: "http://localhost:4000", APIKey: "sk-litellm"})
	if err := syncModels(cfg, path, target, Route{}); err != nil {
		t.Fatalf("litellm syncModels: %v", err)
	}
	ol := readPiModels(t, path).Providers[piOllamaProviderID].Models
	if !slices.ContainsFunc(ol, func(m piModel) bool { return m.ID == target.ModelName }) {
		t.Errorf("ollama models = %+v, want the discovered direct entry %q kept", ol, target.ModelName)
	}
}

// TestPiBuildFlagsModelFallback verifies both of Build's "using default
// model" paths set LaunchCmd.ModelFallback next to the warning, and a normal
// launch does not. wt smoke reads the flag to fail the row: a launch that
// quietly runs pi's default model answers the smoke prompt just as well as
// the model under test, so the warning text alone let a broken row PASS.
func TestPiBuildFlagsModelFallback(t *testing.T) {
	m := config.Model{ID: "ollama/qwen3.8:27b-mlx", ModelName: "qwen3.8:27b-mlx", ProviderID: "ollama"}

	path := piHomeModelsPath(t)
	writeFile(t, path, `{"providers":{"ollama":{"models":[{"_launch":true,"id":"qwen3.8:27b-mlx"}]}}}`)
	if lc := (piDriver{}).Build(m, false, directRoute(m)); lc.ModelFallback || lc.Warn != "" {
		t.Errorf("launchable model: ModelFallback = %v, Warn = %q, want neither", lc.ModelFallback, lc.Warn)
	}

	writeFile(t, path, `{"providers":{}}`)
	if lc := (piDriver{}).Build(m, false, directRoute(m)); !lc.ModelFallback || lc.Warn == "" {
		t.Errorf("model missing from models.json: ModelFallback = %v, Warn = %q, want both set", lc.ModelFallback, lc.Warn)
	}

	t.Setenv("HOME", "") // os.UserHomeDir fails, so models.json cannot be located
	if lc := (piDriver{}).Build(m, false, directRoute(m)); !lc.ModelFallback || lc.Warn == "" {
		t.Errorf("models.json unlocatable: ModelFallback = %v, Warn = %q, want both set", lc.ModelFallback, lc.Warn)
	}
}

// forcedRouteCfg is a registry whose "anth" provider speaks only the
// anthropic protocol, which pi (openai-chat only) cannot use directly: with
// the LiteLLM toggle OFF but a proxy configured, ResolveRoute forces that
// provider's models through LiteLLM (Route.Litellm && Route.Forced) while
// every other model stays direct.
func forcedRouteCfg() *config.Config {
	cfg := &config.Config{
		Providers: []config.Provider{
			{ID: "ollama", Location: config.LocationLocal, Auth: config.AuthConfig{Type: "none", BaseURL: "http://localhost:11434"}},
			{ID: "anth", Protocols: []config.Protocol{config.ProtocolAnthropic}, Auth: config.AuthConfig{Type: "none", BaseURL: "http://anth.example"}},
		},
		Models: []config.Model{
			{ID: "ollama/qwen3.8:27b-mlx", ModelName: "qwen3.8:27b-mlx", ProviderID: "ollama", Location: config.LocationLocal},
			{ID: "anth/big-model", ModelName: "big-model", ProviderID: "anth"},
		},
	}
	cfg.SetLitellmForTest(config.LitellmState{Enabled: false, URL: "http://localhost:4000", APIKey: "sk-litellm"})
	return cfg
}

// TestSyncModelsForcedLitellmRouteWritesTargetEntry verifies the sync follows
// the launch's RESOLVED route, not the LiteLLM toggle: with the toggle off, a
// model whose provider shares no protocol with pi is forced through LiteLLM,
// so Build looks it up as litellm/<id>. The sync must write that entry (and
// the gateway endpoint) or pi silently launches its default model — with or
// without a models.json already on disk. Only the target goes under litellm;
// the other registry models stay direct-only, as the toggle says.
func TestSyncModelsForcedLitellmRouteWritesTargetEntry(t *testing.T) {
	for _, existing := range []bool{true, false} {
		path := piHomeModelsPath(t)
		if existing {
			writeFile(t, path, emptyPiModels)
		}
		cfg := forcedRouteCfg()
		target := cfg.Models[1]
		r, err := cfg.ResolveRoute(target, piDriver{}.Protocols())
		if err != nil || !r.Litellm || !r.Forced {
			t.Fatalf("ResolveRoute = %+v, %v; want a forced litellm route", r, err)
		}
		if err := syncModels(cfg, path, target, r); err != nil {
			t.Fatalf("existing=%v: syncModels: %v", existing, err)
		}
		f := readPiModels(t, path)
		lp := f.Providers[piLitellmProviderID]
		if lp.BaseURL != "http://localhost:4000/v1" || lp.APIKey != "sk-litellm" || lp.API == "" {
			t.Errorf("existing=%v: litellm block = %+v, want the gateway endpoint", existing, lp)
		}
		if len(lp.Models) != 1 || lp.Models[0].ID != target.ID || !lp.Models[0].Launch {
			t.Errorf("existing=%v: litellm models = %+v, want only the forced target %q", existing, lp.Models, target.ID)
		}
		if ol := f.Providers[piOllamaProviderID].Models; len(ol) != 1 || ol[0].ID != "qwen3.8:27b-mlx" {
			t.Errorf("existing=%v: ollama models = %+v, want the direct registry model still synced", existing, ol)
		}
		lc := piDriver{}.Build(target, false, r)
		if !slices.Equal(lc.Args, []string{"--model", "litellm/" + target.ID}) || lc.ModelFallback {
			t.Errorf("existing=%v: args = %v, ModelFallback = %v, want --model litellm/%s", existing, lc.Args, lc.ModelFallback, target.ID)
		}
	}
}

// TestSyncModelsForcedLitellmRouteIgnoresTargetProviderSecret verifies a
// forced launch does not fail on its own provider's broken credential
// helper. pi reaches a forced model through LiteLLM, which holds the
// provider's key itself, so the direct-mode rule "the target provider's
// secret failure aborts the launch" would block a launch that works.
func TestSyncModelsForcedLitellmRouteIgnoresTargetProviderSecret(t *testing.T) {
	path := filepath.Join(t.TempDir(), "models.json")
	writeFile(t, path, emptyPiModels)
	cfg := forcedRouteCfg()
	cfg.Providers[1].Auth.SecretRef = "exec:false"
	target := cfg.Models[1]
	r, err := cfg.ResolveRoute(target, piDriver{}.Protocols())
	if err != nil {
		t.Fatalf("ResolveRoute: %v", err)
	}
	if err := syncModels(cfg, path, target, r); err != nil {
		t.Fatalf("syncModels: %v, want the forced launch to proceed", err)
	}
	if m := readPiModels(t, path).Providers[piLitellmProviderID].Models; len(m) != 1 || m[0].ID != target.ID {
		t.Errorf("litellm models = %+v, want the forced target", m)
	}
}

// TestSyncModelsDirectDiscoveredTargetKeepsForeignBlockHoldingIt verifies a
// user's own unmarked pi provider block whose ONLY model is the discovered
// launch target stays the user's: baseUrl/apiKey untouched, not stamped
// _wtOwned. wt never wrote a discovered model's entry before it synced the
// launch target, so such a block is hand-written (the workaround for the old
// fallback) — counting the target as "a model wt would write" in the legacy
// ownership inference repointed it at the registry endpoint.
func TestSyncModelsDirectDiscoveredTargetKeepsForeignBlockHoldingIt(t *testing.T) {
	target := discoveredTargets[1]
	path := filepath.Join(t.TempDir(), "models.json")
	writeFile(t, path, `{"providers":{"mtplx":{"api":"openai-completions","apiKey":"mine","baseUrl":"http://my-box:9000/v1","models":[{"_launch":true,"id":"`+target.ModelName+`"}]}}}`)
	if err := syncModels(discoveredCfg(), path, target, Route{}); err != nil {
		t.Fatalf("syncModels: %v", err)
	}
	p := readPiModels(t, path).Providers["mtplx"]
	if p.BaseURL != "http://my-box:9000/v1" || p.APIKey != "mine" || p.WTOwned {
		t.Errorf("foreign block taken over: %+v", p)
	}
	if len(p.Models) != 1 || p.Models[0].ID != target.ModelName {
		t.Errorf("models = %+v, want the user's single entry untouched", p.Models)
	}
}
