package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestBaseOriginTrimsV1Suffix pins the normalization rule readers apply to
// stored base_url values — the values themselves are never rewritten
// in-place (openrouter's /api/v1 must round-trip into LiteLLM's config.yaml
// unchanged), so any URL comparison/derivation goes through this function.
func TestBaseOriginTrimsV1Suffix(t *testing.T) {
	cases := map[string]string{
		"http://localhost:11434":        "http://localhost:11434",
		"https://openrouter.ai/api/v1":  "https://openrouter.ai/api",
		"https://openrouter.ai/api/v1/": "https://openrouter.ai/api",
	}
	for in, want := range cases {
		if got := BaseOrigin(in); got != want {
			t.Errorf("BaseOrigin(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestProviderOriginGivesMtplxThePortWtServesItOn pins the one rule about a
// base_url with no port (#348). For the mtplx provider on this machine over
// http it means the port `wt start` serves mtplx on, because that is where
// the server wt started is: read as written it is port 80, and wt then
// started a server on 8003 and looked for it on 80. Nothing else moves: a
// url that names a port; an https url or another host, where the scheme's
// own port is what the user wrote and wt could not have started the server;
// and every other provider, which wt never hands a port to.
func TestProviderOriginGivesMtplxThePortWtServesItOn(t *testing.T) {
	for _, c := range []struct{ id, baseURL, want string }{
		{"mtplx", "http://127.0.0.1/v1", "http://127.0.0.1:8003"},
		{"mtplx", "http://127.0.0.1", "http://127.0.0.1:8003"},
		{"mtplx", "http://localhost/v1/", "http://localhost:8003"},
		{"mtplx", "http://LOCALHOST", "http://LOCALHOST:8003"},
		// Other spellings of this machine: a dial of the unspecified address
		// reaches the server on 127.0.0.1, and "localhost." is localhost.
		{"mtplx", "http://0.0.0.0/v1", "http://0.0.0.0:8003"},
		{"mtplx", "http://[::]/v1", "http://[::]:8003"},
		{"mtplx", "http://localhost./v1", "http://localhost.:8003"},
		{"mtplx", "http://0.0.0.0:80/v1", "http://0.0.0.0:80"},
		// A port that is named is the port.
		{"mtplx", "http://127.0.0.1:9123/v1", "http://127.0.0.1:9123"},
		{"mtplx", "http://localhost:80", "http://localhost:80"},
		// Not a server wt could have started: as written.
		{"mtplx", "https://localhost/v1", "https://localhost"},
		{"mtplx", "https://mtplx.example/v1", "https://mtplx.example"},
		{"mtplx", "http://10.0.0.5/v1", "http://10.0.0.5"},
		{"mtplx", "http://mtplx.example", "http://mtplx.example"},
		{"mtplx", "http://localhost.example", "http://localhost.example"},
		// This machine, but not where a server on 127.0.0.1 answers: wt did
		// not start what is there, so no port is put on it.
		{"mtplx", "http://[::1]/v1", "http://[::1]"},
		{"mtplx", "http://127.0.0.2/v1", "http://127.0.0.2"},
		{"mtplx", "", ""},
		{"mtplx", "127.0.0.1", "127.0.0.1"},
		// wt hands these servers no port.
		{"omlx", "http://127.0.0.1/v1", "http://127.0.0.1"},
		{"omlx-6bit", "http://localhost", "http://localhost"},
		{"ollama", "http://127.0.0.1", "http://127.0.0.1"},
		{"mlx_lm_server", "http://localhost/v1", "http://localhost"},
		{"openrouter", "https://openrouter.ai/api/v1", "https://openrouter.ai/api"},
	} {
		p := Provider{ID: c.id, Auth: AuthConfig{Type: "none", BaseURL: c.baseURL}}
		if got := p.Origin(); got != c.want {
			t.Errorf("%s %q: Origin() = %q, want %q", c.id, c.baseURL, got, c.want)
		}
	}
}

// TestResolveSecret pins every secret_ref form: os.environ/NAME and bare
// NAME env lookups (never error, empty on a miss), a literal value used
// verbatim, and the exec: form that runs a command and returns its trimmed
// stdout, erroring (with the command's own stderr surfaced) on a non-zero
// exit. Getting the exec: form wrong either silently produces an empty key
// (a confusing downstream 401) or panics on a command with no captured
// stderr.
func TestResolveSecret(t *testing.T) {
	t.Setenv("OPENROUTER_API_KEY", "sk-or-from-env")

	scriptDir := t.TempDir()
	okScript := filepath.Join(scriptDir, "ok.sh")
	if err := os.WriteFile(okScript, []byte("#!/bin/sh\necho '  sk-vault-key  '\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	failScript := filepath.Join(scriptDir, "fail.sh")
	if err := os.WriteFile(failScript, []byte("#!/bin/sh\necho 'permission denied' >&2\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		ref     string
		want    string
		wantErr string // substring expected in the error, "" if no error expected
	}{
		{name: "os.environ form", ref: "os.environ/OPENROUTER_API_KEY", want: "sk-or-from-env"},
		{name: "bare env-name form", ref: "OPENROUTER_API_KEY", want: "sk-or-from-env"},
		{name: "os.environ form missing var", ref: "os.environ/NO_SUCH_VAR", want: ""},
		{name: "bare env-name form missing var", ref: "NO_SUCH_VAR_XYZ", want: ""},
		{name: "literal form", ref: "sk-or-v1-literal", want: "sk-or-v1-literal"},
		{name: "exec form success, trims whitespace", ref: "exec:" + okScript, want: "sk-vault-key"},
		{name: "exec form failure surfaces stderr", ref: "exec:" + failScript, wantErr: "permission denied"},
		{name: "exec form nonexistent binary", ref: "exec:/no/such/binary-xyz", wantErr: "no such file"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveSecret(tc.ref)
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("ResolveSecret(%q): want error containing %q, got nil (result %q)", tc.ref, tc.wantErr, got)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("ResolveSecret(%q) error = %q, want substring %q", tc.ref, err.Error(), tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveSecret(%q): unexpected error: %v", tc.ref, err)
			}
			if got != tc.want {
				t.Errorf("ResolveSecret(%q) = %q, want %q", tc.ref, got, tc.want)
			}
		})
	}
}

// TestResolveSecretExecEmptyOutputErrors pins that a helper which exits 0
// but prints nothing is treated as a failure, not a legitimate empty key.
// An os.environ/NAME ref has a documented "unset -> empty string" contract;
// an exec: command that claims success has no such contract, and letting it
// through as "" produces exactly the confusing downstream 401 this feature
// exists to prevent (spec section 6).
func TestResolveSecretExecEmptyOutputErrors(t *testing.T) {
	script := filepath.Join(t.TempDir(), "empty.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := ResolveSecret("exec:" + script)
	if err == nil {
		t.Fatalf("ResolveSecret: want error for empty stdout on success, got value %q", got)
	}
	if !strings.Contains(err.Error(), "no output") {
		t.Errorf("error = %q, want it to mention the command produced no output", err.Error())
	}
}

// TestResolveSecretExecTimesOut pins that a hung exec: command is killed
// after a bounded deadline instead of hanging wt forever — this is the
// only unbounded subprocess in wt otherwise (every other exec site uses
// exec.CommandContext with a deadline). execSecretTimeout is shrunk for
// the duration of this test (wt/CLAUDE.md's var-seam convention) so the
// test doesn't pay the real ~15-17s deadline in wall-clock time on every
// run.
func TestResolveSecretExecTimesOut(t *testing.T) {
	orig := execSecretTimeout
	execSecretTimeout = 200 * time.Millisecond
	t.Cleanup(func() { execSecretTimeout = orig })

	script := filepath.Join(t.TempDir(), "hang.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err := ResolveSecret("exec:" + script)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("ResolveSecret: want timeout error for a hung command, got nil")
	}
	// Bounded by execSecretTimeout (200ms) plus runExecSecret's own 2s
	// WaitDelay grace period for the child's I/O pipes to close.
	if elapsed > 5*time.Second {
		t.Errorf("ResolveSecret took %v with execSecretTimeout=200ms, want it to time out quickly", elapsed)
	}
}

// TestResolveSecretExecErrorNotCached pins that a failed exec: resolution is
// NOT memoized: a helper that fails once (e.g. not yet logged into Vault)
// must succeed on a later call once the underlying problem is fixed,
// without requiring a process restart. Caching the error here would mean a
// wt TUI session started before `vault login` stays broken until relaunched.
func TestResolveSecretExecErrorNotCached(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "flaky.sh")
	body := `#!/bin/sh
if [ -f "` + dir + `/ok" ]; then
  echo sk-recovered
  exit 0
fi
touch "` + dir + `/ok"
echo "not logged in" >&2
exit 1
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	ref := "exec:" + script

	if _, err := ResolveSecret(ref); err == nil {
		t.Fatal("ResolveSecret: want error on first (failing) call, got nil")
	}
	got, err := ResolveSecret(ref)
	if err != nil {
		t.Fatalf("ResolveSecret second call: want success once the helper recovers, got error: %v", err)
	}
	if got != "sk-recovered" {
		t.Errorf("ResolveSecret second call = %q, want %q", got, "sk-recovered")
	}
}

// TestResolveSecretExecDistinctRefsRunConcurrently pins that resolving two
// DIFFERENT exec: refs at the same time does not serialize one behind the
// other — a single global lock held for a whole subprocess run would make
// an unrelated, already-cached-or-fast provider wait out a slow/hung one.
func TestResolveSecretExecDistinctRefsRunConcurrently(t *testing.T) {
	dir := t.TempDir()
	slow := filepath.Join(dir, "slow.sh")
	fast := filepath.Join(dir, "fast.sh")
	if err := os.WriteFile(slow, []byte("#!/bin/sh\nsleep 1\necho sk-slow\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fast, []byte("#!/bin/sh\necho sk-fast\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if _, err := ResolveSecret("exec:" + slow); err != nil {
			t.Errorf("slow ResolveSecret: %v", err)
		}
	}()
	// Give the slow call a moment to acquire and start its subprocess before
	// timing the fast one.
	time.Sleep(100 * time.Millisecond)

	start := time.Now()
	got, err := ResolveSecret("exec:" + fast)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("fast ResolveSecret: %v", err)
	}
	if got != "sk-fast" {
		t.Errorf("fast ResolveSecret = %q, want %q", got, "sk-fast")
	}
	if elapsed > 500*time.Millisecond {
		t.Errorf("fast ResolveSecret took %v while a distinct ref was in flight, want it to not wait on the slow ref", elapsed)
	}
	wg.Wait()
}

// TestResolveSecretExecMemoizedConcurrent pins that concurrent resolutions
// of the same exec: ref run the underlying command exactly once — the
// Load-then-Store pattern has a window where two goroutines can both miss
// the cache, both exec, and both pay the cost the memoization exists to
// avoid (a Vault network round trip). This is reachable in practice: the
// TUI resolves routes for multiple table rows from concurrent goroutines.
func TestResolveSecretExecMemoizedConcurrent(t *testing.T) {
	dir := t.TempDir()
	counterFile := filepath.Join(dir, "count")
	script := filepath.Join(dir, "counted.sh")
	body := "#!/bin/sh\nprintf %s x >> " + counterFile + "\necho sk-counted\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	ref := "exec:" + script

	const n = 20
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func() {
			defer wg.Done()
			if _, err := ResolveSecret(ref); err != nil {
				t.Errorf("ResolveSecret: %v", err)
			}
		}()
	}
	wg.Wait()

	data, err := os.ReadFile(counterFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != 1 {
		t.Errorf("command ran %d times across %d concurrent resolutions of the same ref, want 1 (memoized)", len(data), n)
	}
}

// TestResolveSecretExecMemoized pins that an exec: ref only actually runs
// the command once per process, no matter how many times it is resolved —
// ResolveRoute and pi's models.json sync both resolve the same ref on every
// pi launch, and the underlying command here is a Vault-backed credential
// helper that may trigger a slow network call or an interactive OIDC login
// prompt. A non-memoized implementation would pay that cost twice per
// launch.
func TestResolveSecretExecMemoized(t *testing.T) {
	dir := t.TempDir()
	counterFile := filepath.Join(dir, "count")
	script := filepath.Join(dir, "counted.sh")
	// Each invocation appends one byte to counterFile and echoes the key.
	body := "#!/bin/sh\nprintf %s x >> " + counterFile + "\necho sk-counted\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	ref := "exec:" + script

	for i := 0; i < 3; i++ {
		got, err := ResolveSecret(ref)
		if err != nil {
			t.Fatalf("ResolveSecret call %d: %v", i, err)
		}
		if got != "sk-counted" {
			t.Errorf("call %d: got %q", i, got)
		}
	}

	data, err := os.ReadFile(counterFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != 1 {
		t.Errorf("command ran %d times across 3 resolutions of the same ref, want 1 (memoized)", len(data))
	}
}

// Path must honor XDG_CONFIG_HOME when set, and fall back to ~/.config when
// not. Getting this wrong means the tool reads/writes the wrong config file
// and users lose their settings or see defaults unexpectedly.
func TestPath(t *testing.T) {
	// With XDG_CONFIG_HOME set
	t.Setenv("XDG_CONFIG_HOME", "/custom/xdg")
	if got := Path(); got != "/custom/xdg/agent-wt/config.toml" {
		t.Errorf("Path() = %q, want %q", got, "/custom/xdg/agent-wt/config.toml")
	}

	// Without XDG_CONFIG_HOME — falls back to ~/.config
	t.Setenv("XDG_CONFIG_HOME", "")
	home, _ := os.UserHomeDir()
	want := filepath.Join(home, ".config", "agent-wt", "config.toml")
	if got := Path(); got != want {
		t.Errorf("Path() = %q, want %q", got, want)
	}
}

// First-run experience: when no config file exists, Load must return a usable
// default Config (not an error). registry.toml must exist (`wt model init`
// creates it); with an empty registry, Load returns an empty catalog.
func TestLoad_FileNotExist(t *testing.T) {
	tmp := t.TempDir()
	writeRegistry(t, tmp, "providers = []\nmodels = []\n")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.DefaultTag != "code" {
		t.Errorf("DefaultTag = %q, want %q", cfg.DefaultTag, "code")
	}
	if len(cfg.Providers) != 0 || len(cfg.Models) != 0 || len(cfg.Agents) != 0 {
		t.Error("expected empty Providers, Models, Agents on first run")
	}
}

// End-to-end parse check: a valid config.toml (agents + default tag) joined
// with a valid registry.toml (providers + models) must deserialize correctly
// into the typed structs. This is the happy path that every real config
// follows.
func TestLoad_ValidConfig(t *testing.T) {
	tmp := t.TempDir()
	must(t, filepath.Join(tmp, "agent-wt", "config.toml"), `
default_tag = "design"

[[agents]]
name = "claude"
supported_providers = ["ollama"]
default_provider = "ollama"
`)
	writeRegistry(t, tmp, `
[[providers]]
id = "ollama"
name = "Ollama"
auth = { type = "none", base_url = "http://localhost:11434" }

[[providers]]
id = "agy"
name = "Antigravity"
location = "cloud"
auth = { type = "native" }

[[models]]
id = "ollama/test:1"
family = "test"
provider_id = "ollama"
model_name = "test:1"
location = "local"
tags = ["code"]

[[models]]
id = "agy/native"
family = "agy"
provider_id = "agy"
model_name = "native"
location = "cloud"
tags = ["code", "design"]
`)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.DefaultTag != "design" {
		t.Errorf("DefaultTag = %q, want %q", cfg.DefaultTag, "design")
	}
	if len(cfg.Providers) != 2 {
		t.Fatalf("expected 2 providers (ollama + agy from registry), got %d", len(cfg.Providers))
	}
	if cfg.Providers[0].ID != "ollama" {
		t.Errorf("provider ID = %q, want %q", cfg.Providers[0].ID, "ollama")
	}
	if cfg.Providers[0].Auth.Type != "none" {
		t.Errorf("auth type = %q, want %q", cfg.Providers[0].Auth.Type, "none")
	}
	if cfg.Providers[0].Auth.BaseURL != "http://localhost:11434" {
		t.Errorf("auth base_url = %q, want %q", cfg.Providers[0].Auth.BaseURL, "http://localhost:11434")
	}
	if len(cfg.Models) != 2 {
		t.Fatalf("expected 2 models (test + agy/native from registry), got %d", len(cfg.Models))
	}
	if cfg.Models[0].Family != "test" {
		t.Errorf("model family = %q, want %q", cfg.Models[0].Family, "test")
	}
	if len(cfg.Agents) != 2 {
		t.Fatalf("expected 2 agents (claude + agy from schema migration), got %d", len(cfg.Agents))
	}
	if cfg.Agents[0].DefaultProvider != "ollama" {
		t.Errorf("agent default = %q, want %q", cfg.Agents[0].DefaultProvider, "ollama")
	}
}

// Corrupt config files must produce a clear parse error, not a nil config or
// a panic. Users hand-edit TOML and will make syntax mistakes; the tool must
// surface the problem rather than silently using defaults.
func TestLoad_BadTOML(t *testing.T) {
	tmp := t.TempDir()
	must(t, filepath.Join(tmp, "agent-wt", "config.toml"), `this is not toml {{{`)
	t.Setenv("XDG_CONFIG_HOME", tmp)

	_, err := Load()
	if err == nil {
		t.Fatal("expected error for bad TOML, got nil")
	}
}

// DefaultTag drives which rotation group is used when the user doesn't
// specify --code or --design. An empty tag means the tool has no way to
// select models, so it must be rejected at validation time.
func TestValidate_EmptyDefaultTag(t *testing.T) {
	cfg := &Config{DefaultTag: ""}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected error for empty default_tag")
	}
}

// Provider IDs are the foreign keys that models and agents reference.
// Duplicates would make those references ambiguous — which "ollama" does a
// model mean? Validation must catch this.
func TestValidate_DuplicateProviderID(t *testing.T) {
	cfg := &Config{
		DefaultTag: "code",
		Providers: []Provider{
			{ID: "ollama", Name: "Ollama"},
			{ID: "ollama", Name: "Ollama Dup"},
		},
	}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected error for duplicate provider id")
	}
}

// An empty provider ID is a configuration error — models can't reference a
// provider with no identity. Catch it early so the user gets a clear message.
func TestValidate_EmptyProviderID(t *testing.T) {
	cfg := &Config{
		DefaultTag: "code",
		Providers:  []Provider{{ID: "", Name: "NoID"}},
	}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected error for empty provider id")
	}
}

// Model IDs are the unique keys for the registry. Duplicates would cause
// silent overwrites or ambiguous lookups when the TUI or rotation tries to
// select a model.
func TestValidate_DuplicateModelID(t *testing.T) {
	cfg := &Config{
		DefaultTag: "code",
		Providers:  []Provider{{ID: "ollama", Name: "Ollama"}},
		Models: []Model{
			{ID: "ollama/x", Family: "x", ProviderID: "ollama", ModelName: "x", Location: "local"},
			{ID: "ollama/x", Family: "x", ProviderID: "ollama", ModelName: "x", Location: "local"},
		},
	}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected error for duplicate model id")
	}
}

// Every model's ProviderID must reference a provider that exists in the
// config. An orphan model (pointing to a missing provider) can never be
// launched and indicates a config bug.
func TestValidate_UnknownProvider(t *testing.T) {
	cfg := &Config{
		DefaultTag: "code",
		Models: []Model{
			{ID: "ghost/x", Family: "x", ProviderID: "ghost", ModelName: "x", Location: "local"},
		},
	}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected error for unknown provider")
	}
}

// Location is required for launch (local vs cloud affects how the agent
// connects). If neither the model nor its provider sets a location, the
// tool can't determine how to invoke the model — this must be caught.
func TestValidate_NoLocation(t *testing.T) {
	cfg := &Config{
		DefaultTag: "code",
		Providers:  []Provider{{ID: "ollama", Name: "Ollama"}},
		Models: []Model{
			{ID: "ollama/x", Family: "x", ProviderID: "ollama", ModelName: "x"},
		},
	}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected error for missing location")
	}
}

// When a model omits location but its provider declares one, the config is
// valid — the provider's location is inherited. This is the common case for
// cloud-only providers like OpenRouter where every model is cloud.
func TestValidate_LocationFromProvider(t *testing.T) {
	cfg := &Config{
		DefaultTag: "code",
		Providers:  []Provider{{ID: "ollama", Name: "Ollama", Location: "local"}},
		Models: []Model{
			{ID: "ollama/x", Family: "x", ProviderID: "ollama", ModelName: "x"},
		},
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("expected valid, got: %v", err)
	}
}

// Agent names are used as keys for lookups and launcher dispatch. Duplicates
// would make AgentByName ambiguous — which "claude" agent config should be
// used?
func TestValidate_DuplicateAgentName(t *testing.T) {
	cfg := &Config{
		DefaultTag: "code",
		Providers:  []Provider{{ID: "ollama", Name: "Ollama"}},
		Agents: []Agent{
			{Name: "claude", SupportedProviders: []string{"ollama"}},
			{Name: "claude", SupportedProviders: []string{"ollama"}},
		},
	}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected error for duplicate agent name")
	}
}

// An agent's SupportedProviders must only reference providers that exist.
// Otherwise the cascading filter (agent → providers → models) breaks: the
// TUI would show provider options that can't be resolved.
func TestValidate_AgentUnknownProvider(t *testing.T) {
	cfg := &Config{
		DefaultTag: "code",
		Agents: []Agent{
			{Name: "claude", SupportedProviders: []string{"ghost"}},
		},
	}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected error for agent referencing unknown provider")
	}
}

// DefaultProvider must be in the agent's SupportedProviders list. If it
// isn't, --default would select a provider the agent can't use, producing a
// confusing runtime error instead of a clear config validation error.
func TestValidate_DefaultProviderNotInSupported(t *testing.T) {
	cfg := &Config{
		DefaultTag: "code",
		Providers:  []Provider{{ID: "ollama", Name: "Ollama"}, {ID: "claude", Name: "Claude"}},
		Agents: []Agent{
			{Name: "claude", SupportedProviders: []string{"ollama"}, DefaultProvider: "claude"},
		},
	}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected error for default provider not in supported_providers")
	}
}

// An agent with no supported_providers is unusable: the launcher cannot pick
// a model for it. Validate must reject this so the user sees a clear error
// instead of a runtime "no eligible models" message during launch.
func TestValidate_AgentRequiresProvider(t *testing.T) {
	cfg := &Config{
		DefaultTag: "code",
		Providers:  []Provider{{ID: "ollama", Name: "Ollama", Auth: AuthConfig{Type: "none"}}},
		Agents:     []Agent{{Name: "lonely"}},
	}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected validation error for empty supported_providers")
	}
	if !strings.Contains(err.Error(), "must have at least one supported provider") {
		t.Errorf("error = %q, want it to mention 'supported provider'", err)
	}
}

// ValidateAll must collect every validation error at once, not stop at the
// first one. This gives users a complete list of config problems.
func TestValidateAll_CollectsMultipleErrors(t *testing.T) {
	cfg := &Config{
		DefaultTag: "",
		Providers:  []Provider{{ID: "ollama"}, {ID: "ollama"}},
		Models:     []Model{{ID: "a", ProviderID: "ghost"}},
	}
	err := cfg.ValidateAll()
	if err == nil {
		t.Fatal("expected errors")
	}
	errStr := err.Error()
	if !strings.Contains(errStr, "default_tag") {
		t.Error("expected default_tag error")
	}
	if !strings.Contains(errStr, "duplicate provider") {
		t.Error("expected duplicate provider error")
	}
	if !strings.Contains(errStr, "ghost") {
		t.Error("expected unknown provider error")
	}
}

// Smoke test: a realistic config with multiple providers, cross-provider
// model families, and an agent with a default must pass validation. This
// catches regressions where new validation rules break valid configs.
func TestValidate_ValidFullConfig(t *testing.T) {
	cfg := &Config{
		DefaultTag: "code",
		Providers: []Provider{
			{ID: "ollama", Name: "Ollama"},
			{ID: "openrouter", Name: "OpenRouter", Location: "cloud"},
		},
		Models: []Model{
			{ID: "ollama/gemma4:9b", Family: "gemma4", ProviderID: "ollama", ModelName: "gemma4:9b", Location: "local", Tags: []string{"code"}},
			{ID: "openrouter/gemma-4-9b", Family: "gemma4", ProviderID: "openrouter", ModelName: "gemma-4-9b", Tags: []string{"code"}},
		},
		Agents: []Agent{
			{Name: "claude", SupportedProviders: []string{"ollama", "openrouter"}, DefaultProvider: "ollama"},
		},
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("expected valid, got: %v", err)
	}
}

// ModelsWithTag is the primary filter for rotation (--code / --design).
// It must return only models with the given tag, include models that have
// the tag alongside others, and return empty for unknown tags.
func TestModelsWithTag(t *testing.T) {
	cfg := &Config{
		Models: []Model{
			{ID: "a", Tags: []string{"code", "design"}},
			{ID: "b", Tags: []string{"design"}},
			{ID: "c", Tags: []string{"code"}},
			{ID: "d", Tags: []string{}},
		},
	}
	code := cfg.ModelsWithTag("code")
	if len(code) != 2 {
		t.Fatalf("expected 2 code models, got %d", len(code))
	}
	if code[0].ID != "a" || code[1].ID != "c" {
		t.Errorf("unexpected code models: %v", code)
	}

	design := cfg.ModelsWithTag("design")
	if len(design) != 2 {
		t.Fatalf("expected 2 design models, got %d", len(design))
	}

	empty := cfg.ModelsWithTag("nonexistent")
	if len(empty) != 0 {
		t.Errorf("expected 0 models for unknown tag, got %d", len(empty))
	}
}

// ProviderByID is the primary foreign-key lookup. It must return a pointer
// for found providers (so callers can check nil) and nil for missing ones.
// Used by ResolveLocation and validation.
func TestProviderByID(t *testing.T) {
	cfg := &Config{
		Providers: []Provider{
			{ID: "ollama", Name: "Ollama"},
			{ID: "openrouter", Name: "OpenRouter"},
		},
	}
	p := cfg.ProviderByID("ollama")
	if p == nil {
		t.Fatal("expected to find ollama provider")
	}
	if p.Name != "Ollama" {
		t.Errorf("name = %q, want %q", p.Name, "Ollama")
	}

	p = cfg.ProviderByID("nonexistent")
	if p != nil {
		t.Error("expected nil for unknown provider")
	}
}

// AgentByName looks up an agent by its name. Used by the CLI to resolve
// which agent config to use. Must return a clear error for unknown agents so
// the caller can surface it to the user.
func TestAgentByName(t *testing.T) {
	cfg := &Config{
		Agents: []Agent{
			{Name: "claude", SupportedProviders: []string{"claude"}},
			{Name: "pi", SupportedProviders: []string{"openrouter"}},
		},
	}
	a, err := cfg.AgentByName("claude")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if a.Name != "claude" {
		t.Errorf("name = %q, want %q", a.Name, "claude")
	}

	_, err = cfg.AgentByName("nonexistent")
	if err == nil {
		t.Fatal("expected error for unknown agent")
	}
}

// ResolveLocation implements the inheritance rule: model location overrides
// provider location. This is used at launch time to decide whether to connect
// locally or via cloud API. Must error when neither is set (can't launch
// without knowing where the model lives) and when the provider is unknown.
func TestResolveLocation(t *testing.T) {
	cfg := &Config{
		Providers: []Provider{
			{ID: "ollama", Name: "Ollama"},
			{ID: "openrouter", Name: "OpenRouter", Location: "cloud"},
		},
	}

	// Model has location — takes precedence
	m := Model{ID: "x", ProviderID: "ollama", Location: "local"}
	loc, err := cfg.ResolveLocation(m)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if loc != "local" {
		t.Errorf("location = %q, want %q", loc, "local")
	}

	// Model has no location, provider does
	m2 := Model{ID: "y", ProviderID: "openrouter"}
	loc, err = cfg.ResolveLocation(m2)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if loc != "cloud" {
		t.Errorf("location = %q, want %q", loc, "cloud")
	}

	// Neither has location
	m3 := Model{ID: "z", ProviderID: "ollama"}
	_, err = cfg.ResolveLocation(m3)
	if err == nil {
		t.Fatal("expected error for missing location")
	}

	// Unknown provider
	m4 := Model{ID: "w", ProviderID: "ghost"}
	_, err = cfg.ResolveLocation(m4)
	if err == nil {
		t.Fatal("expected error for unknown provider")
	}
}

// HasTag is used by ModelsWithTag and throughout the TUI for filtering.
// It must handle nil tags safely (no panic) and return true only for exact
// matches.
func TestHasTag(t *testing.T) {
	m := Model{Tags: []string{"code", "design"}}
	if !m.HasTag("code") {
		t.Error("expected HasTag(\"code\") = true")
	}
	if !m.HasTag("design") {
		t.Error("expected HasTag(\"design\") = true")
	}
	if m.HasTag("nonexistent") {
		t.Error("expected HasTag(\"nonexistent\") = false")
	}

	m2 := Model{Tags: nil}
	if m2.HasTag("anything") {
		t.Error("expected HasTag on nil tags = false")
	}
}

// Save writes config.toml atomically via temp file + rename. Providers and
// models belong to registry.toml and are never written to config.toml, so a
// Save of a config carrying providers must not write them to disk.
func TestSave(t *testing.T) {
	tmp := t.TempDir()
	writeRegistry(t, tmp, "providers = []\nmodels = []\n")

	cfg := &Config{
		DefaultTag: "code",
		Providers:  []Provider{{ID: "ollama", Name: "Ollama"}},
	}
	if err := Save(cfg); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	// File must exist and be loadable.
	loaded, err := Load()
	if err != nil {
		t.Fatalf("Load() after Save() error = %v", err)
	}
	if loaded.DefaultTag != "code" {
		t.Errorf("DefaultTag = %q, want %q", loaded.DefaultTag, "code")
	}
	// Save trims providers/models (they belong to registry.toml), so the
	// saved config.toml has no providers and Load returns an empty catalog.
	if len(loaded.Providers) != 0 {
		t.Errorf("Providers = %v, want 0 (providers belong to registry.toml, not config.toml)", loaded.Providers)
	}
}

// TestModelsForAgentFiltersByProvider asserts ModelsForAgent returns only
// models whose ProviderID is in the agent's supported_providers list.
// Without this filter the TUI list would show models the active agent
// cannot drive (e.g. claude/native listed for the codex agent).
func TestModelsForAgentFiltersByProvider(t *testing.T) {
	cfg := &Config{
		Providers: []Provider{
			{ID: "ollama"},
			{ID: "claude"},
		},
		Models: []Model{
			{ID: "claude/native", ProviderID: "claude", ModelName: "native"},
			{ID: "ollama/a:9b", ProviderID: "ollama", Tags: []string{"code"}},
			{ID: "ollama/b:9b", ProviderID: "ollama", Tags: []string{"code"}},
		},
		Agents: []Agent{
			{Name: "codex", SupportedProviders: []string{"ollama"}},
		},
	}
	got, err := cfg.ModelsForAgent("codex")
	if err != nil {
		t.Fatalf("ModelsForAgent: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2 (claude/native filtered out)", len(got))
	}
	for _, m := range got {
		if m.ProviderID != "ollama" {
			t.Errorf("got model %q with provider %q, want only ollama", m.ID, m.ProviderID)
		}
	}
}

// TestModelsForAgentUnknownAgent asserts that asking for a non-existent
// agent returns an error rather than panicking. The TUI uses this to
// surface a clear error if --agent points at a typo.
func TestModelsForAgentUnknownAgent(t *testing.T) {
	cfg := &Config{
		Agents: []Agent{{Name: "claude"}},
	}
	_, err := cfg.ModelsForAgent("nope")
	if err == nil {
		t.Fatal("expected error for unknown agent, got nil")
	}
}

// TestDeriveNative marks models whose provider authenticates natively
// (auth.type == "native") as Native, and leaves others non-native. This is
// the single source of truth for native-ness: a model is native iff its
// provider's auth type is "native", regardless of the model name. Without
// this, a future named native-provider model (e.g. claude/opus) would be
// misrouted through the ollama gateway.
func TestDeriveNative(t *testing.T) {
	cfg := &Config{
		Providers: []Provider{
			{ID: "claude", Auth: AuthConfig{Type: "native"}},
			{ID: "ollama", Auth: AuthConfig{Type: "none"}},
		},
		Models: []Model{
			{ID: "claude/native", ProviderID: "claude", ModelName: "native"},
			{ID: "claude/opus", ProviderID: "claude", ModelName: "opus"},
			{ID: "ollama/gemma4", ProviderID: "ollama", ModelName: "gemma4"},
			{ID: "orphan/x", ProviderID: "missing", ModelName: "x"},
		},
	}
	deriveNative(cfg)
	want := []bool{true, true, false, false}
	for i, m := range cfg.Models {
		if m.Native != want[i] {
			t.Errorf("model %q Native = %v, want %v", m.ID, m.Native, want[i])
		}
	}
}

// TestLoad_DerivesNativeFromRegistryAuth asserts that Load() marks each model
// Native from its provider's auth.type in the registry — the end-to-end wiring
// of deriveNative through the registry join. TestDeriveNative calls the helper
// directly, so a regression that drops the deriveNative(cfg) call from Load()
// would leave every model non-native and silently misroute a named
// native-provider model (e.g. claude/opus) through the ollama gateway. This
// test pins the Load()-level wiring.
func TestLoad_DerivesNativeFromRegistryAuth(t *testing.T) {
	tmp := t.TempDir()
	must(t, filepath.Join(tmp, "agent-wt", "config.toml"), `
default_tag = "code"

[[agents]]
name = "claude"
supported_providers = ["ollama"]
default_provider = "ollama"
`)
	writeRegistry(t, tmp, `
[[providers]]
id = "ollama"
name = "Ollama"
auth = { type = "none", base_url = "http://localhost:11434" }

[[providers]]
id = "claude"
name = "Claude"
location = "cloud"
auth = { type = "native" }

[[providers]]
id = "agy"
name = "Antigravity"
location = "cloud"
auth = { type = "native" }

[[models]]
id = "ollama/test:1"
family = "test"
provider_id = "ollama"
model_name = "test:1"
location = "local"
tags = ["code"]

[[models]]
id = "claude/opus"
family = "claude"
provider_id = "claude"
model_name = "opus"
location = "cloud"
tags = ["code", "design"]

[[models]]
id = "agy/native"
family = "agy"
provider_id = "agy"
model_name = "native"
location = "cloud"
tags = ["code", "design"]
`)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	native := map[string]bool{}
	for _, m := range cfg.Models {
		native[m.ID] = m.Native
	}
	if !native["claude/opus"] {
		t.Errorf("claude/opus Native = false, want true (provider auth.type == \"native\")")
	}
	if native["ollama/test:1"] {
		t.Errorf("ollama/test:1 Native = true, want false (provider auth.type == \"none\")")
	}
}

// TestResolveRouteDirectUsesProviderBaseURL is the regression for the
// original bug this feature exists to fix: before this change, every
// non-ollama provider silently dialed localhost:11434 in direct mode.
func TestResolveRouteDirectUsesProviderBaseURL(t *testing.T) {
	cfg := &Config{
		Providers: []Provider{{
			ID:   "openrouter",
			Auth: AuthConfig{Type: "secret_ref", SecretRef: "sk-or-v1-test", BaseURL: "https://openrouter.ai/api/v1"},
		}},
	}
	m := Model{ID: "openrouter/z-ai/glm-4.6", ModelName: "z-ai/glm-4.6", ProviderID: "openrouter"}

	route, err := cfg.ResolveRoute(m, []Protocol{ProtocolOpenAIChat})
	if err != nil {
		t.Fatalf("ResolveRoute: %v", err)
	}
	if route.BaseOrigin != "https://openrouter.ai/api" {
		t.Errorf("BaseOrigin = %q, want https://openrouter.ai/api", route.BaseOrigin)
	}
	if route.APIKey != "sk-or-v1-test" {
		t.Errorf("APIKey = %q", route.APIKey)
	}
	if route.ModelRef != "z-ai/glm-4.6" {
		t.Errorf("ModelRef = %q, want bare ModelName in direct mode", route.ModelRef)
	}
}

// TestResolveRouteDirectDialsMtplxWhereWtServesIt verifies a direct route
// reads the provider's address as wt's own probes do (#348): with an mtplx
// base_url that names no port the agent is pointed at the port `wt start`
// served the model on. Pointed at the url as written it dials port 80 and
// the launch of a model wt has just started fails to connect.
func TestResolveRouteDirectDialsMtplxWhereWtServesIt(t *testing.T) {
	cfg := &Config{Providers: []Provider{{
		ID: "mtplx", Protocols: []Protocol{ProtocolOpenAIChat},
		Auth: AuthConfig{Type: "none", BaseURL: "http://127.0.0.1/v1"},
	}}}
	route, err := cfg.ResolveRoute(Model{ID: "mtplx/Y--Q35", ModelName: "Y/Q35", ProviderID: "mtplx"}, []Protocol{ProtocolOpenAIChat})
	if err != nil {
		t.Fatalf("ResolveRoute: %v", err)
	}
	if route.BaseOrigin != "http://127.0.0.1:8003" || route.Litellm {
		t.Errorf("route = %+v, want a direct route to http://127.0.0.1:8003", route)
	}
}

// TestResolveRouteDirectExecSecretErrorAborts ensures that a failing exec:
// secret_ref aborts route resolution with that error, instead of silently
// treating it as an empty API key and letting the launch proceed to a
// confusing downstream 401 from the provider.
func TestResolveRouteDirectExecSecretErrorAborts(t *testing.T) {
	scriptDir := t.TempDir()
	failScript := filepath.Join(scriptDir, "fail.sh")
	if err := os.WriteFile(failScript, []byte("#!/bin/sh\necho 'no key found' >&2\nexit 2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{
		Providers: []Provider{{
			ID:   "corp-litellm",
			Auth: AuthConfig{Type: "api_key", BaseURL: "https://litellm.corp.example", SecretRef: "exec:" + failScript},
		}},
	}
	m := Model{ID: "corp-litellm/claude-sonnet-4-6", ModelName: "claude-sonnet-4-6", ProviderID: "corp-litellm"}

	_, err := cfg.ResolveRoute(m, []Protocol{ProtocolOpenAIChat})
	if err == nil {
		t.Fatal("ResolveRoute: want error from failing exec: secret_ref, got nil")
	}
	if !strings.Contains(err.Error(), "no key found") {
		t.Errorf("ResolveRoute error = %q, want it to include the helper's stderr (\"no key found\")", err.Error())
	}
}

// TestResolveRouteLitellmMissingAPIKeyErrors ensures that litellm routing
// with a URL but no API key fails fast at ResolveRoute, instead of launching
// the agent with an empty gateway token and surfacing an opaque runtime 401
// from the proxy.
func TestResolveRouteLitellmMissingAPIKeyErrors(t *testing.T) {
	cfg := &Config{
		litellm:   LitellmState{Enabled: true, URL: "http://localhost:4000"}, // no APIKey
		Providers: []Provider{{ID: "ollama", Auth: AuthConfig{Type: "none", BaseURL: "http://localhost:11434"}}},
	}
	m := Model{ID: "ollama/x", ModelName: "x", ProviderID: "ollama"}

	_, err := cfg.ResolveRoute(m, []Protocol{ProtocolAnthropic})
	if err == nil {
		t.Fatal("expected an error for litellm routing with a URL but no API key")
	}
	if !errors.Is(err, ErrLitellmUnconfigured) {
		t.Errorf("err = %v, want it to wrap ErrLitellmUnconfigured", err)
	}
}

// TestResolveRouteMissingBaseURLErrors ensures a provider with no
// base_url fails at launch with an actionable message, instead of the
// pre-fix behavior of silently misrouting to ollama's port.
func TestResolveRouteMissingBaseURLErrors(t *testing.T) {
	cfg := &Config{
		Providers: []Provider{{ID: "omlx", Auth: AuthConfig{Type: "none"}}},
	}
	m := Model{ID: "omlx/some-model", ModelName: "some-model", ProviderID: "omlx"}

	_, err := cfg.ResolveRoute(m, []Protocol{ProtocolOpenAIChat})
	if err == nil {
		t.Fatal("expected an error for a provider with no base_url in direct mode")
	}
	if errors.Is(err, ErrLitellmUnconfigured) {
		t.Errorf("err = %v, a missing direct auth.base_url must not wrap ErrLitellmUnconfigured", err)
	}
}

// TestClaudeForcesLitellmForOpenRouter: claude only speaks anthropic;
// openrouter only serves openai-chat. The empty intersection must force
// litellm even when the user has it switched off, rather than launching
// claude against an endpoint it cannot speak to.
func TestClaudeForcesLitellmForOpenRouter(t *testing.T) {
	cfg := &Config{
		Providers: []Provider{{
			ID:   "openrouter",
			Auth: AuthConfig{Type: "secret_ref", SecretRef: "k", BaseURL: "https://openrouter.ai/api/v1"},
		}},
	}
	m := Model{ID: "openrouter/z-ai/glm-4.6", ModelName: "z-ai/glm-4.6", ProviderID: "openrouter"}

	_, err := cfg.ResolveRoute(m, []Protocol{ProtocolAnthropic})
	if err == nil {
		// forced litellm requires a configured gateway URL
		t.Fatalf("ResolveRoute: expected error when forced litellm has no URL, got nil")
	}
	if !errors.Is(err, ErrLitellmUnconfigured) {
		t.Errorf("err = %v, want it to wrap ErrLitellmUnconfigured", err)
	}

	cfg.litellm = LitellmState{Enabled: true, URL: "http://localhost:4000", APIKey: "sk-litellm"}
	route, err := cfg.ResolveRoute(m, []Protocol{ProtocolAnthropic})
	if err != nil {
		t.Fatalf("ResolveRoute: %v", err)
	}
	if !route.Litellm || !route.Forced {
		t.Errorf("route = %+v, want Litellm=true Forced=true", route)
	}
}

// TestCodexForcesLitellmWhenProviderLacksResponses: codex speaks only
// openai-responses, and no local provider serves it — codex has no
// working direct path at all, and must always be routed through the
// proxy regardless of the on/off setting.
func TestCodexForcesLitellmWhenProviderLacksResponses(t *testing.T) {
	cfg := &Config{
		litellm: LitellmState{Enabled: true, URL: "http://localhost:4000", APIKey: "sk-litellm"},
		Providers: []Provider{{
			ID:   "ollama",
			Auth: AuthConfig{Type: "none", BaseURL: "http://localhost:11434"},
		}},
	}
	m := Model{ID: "ollama/qwen3.8:27b-mlx", ModelName: "qwen3.8:27b-mlx", ProviderID: "ollama"}

	route, err := cfg.ResolveRoute(m, []Protocol{ProtocolOpenAIResponses})
	if err != nil {
		t.Fatalf("ResolveRoute: %v", err)
	}
	if !route.Forced {
		t.Errorf("route = %+v, want Forced=true", route)
	}
}

// TestDirectRouteWhenProtocolsOverlap: when the intersection is non-empty
// and litellm is off, the pairing must dial direct — forced-litellm must
// not over-trigger for pairings that actually work (e.g. copilot+ollama).
func TestDirectRouteWhenProtocolsOverlap(t *testing.T) {
	cfg := &Config{
		Providers: []Provider{{
			ID:   "ollama",
			Auth: AuthConfig{Type: "none", BaseURL: "http://localhost:11434"},
		}},
	}
	m := Model{ID: "ollama/qwen3.8:27b-mlx", ModelName: "qwen3.8:27b-mlx", ProviderID: "ollama"}

	route, err := cfg.ResolveRoute(m, []Protocol{ProtocolOpenAIChat})
	if err != nil {
		t.Fatalf("ResolveRoute: %v", err)
	}
	if route.Litellm || route.Forced {
		t.Errorf("route = %+v, want a direct, non-forced route", route)
	}
}

// TestLitellmDirectByDefault asserts that a zero-value [litellm] state is
// treated as direct (no proxy). This is the safe default: until the user
// explicitly runs `wt litellm on`, wt must keep routing agents to
// their provider endpoints directly.
func TestLitellmDirectByDefault(t *testing.T) {
	cfg := &Config{}
	if cfg.IsLitellm() {
		t.Fatalf("expected default routing mode not to be litellm")
	}
}

// TestInCatalogNativeAlways asserts that native models are always in the
// catalog, with nothing but the row itself. Native providers cannot route
// through LiteLLM, so hiding them would make the agent unusable.
func TestInCatalogNativeAlways(t *testing.T) {
	cfg := &Config{}
	m := Model{ID: "claude/native", ProviderID: "claude", Native: true}
	if !cfg.InCatalog(m) {
		t.Fatalf("native model must be in the catalog")
	}
}

// TestInCatalogNonNativeAlwaysIncluded asserts that a non-native cloud model
// is in the catalog whenever its provider resolves — no stored per-model
// flag gates inclusion (#179: configured means exposed). Before #179 a cloud
// model without an "exposed" flag in a state file was hidden; a regression
// here would again make wt advertise only models someone had marked by hand.
func TestInCatalogNonNativeAlwaysIncluded(t *testing.T) {
	cfg := &Config{
		Providers: []Provider{{ID: "cloudprov", Location: LocationCloud}},
	}
	flagged := Model{ID: "cloudprov/flagged", ProviderID: "cloudprov"}
	unflagged := Model{ID: "cloudprov/unflagged", ProviderID: "cloudprov"}
	if !cfg.InCatalog(flagged) {
		t.Fatalf("expected flagged cloud model to be in the catalog")
	}
	if !cfg.InCatalog(unflagged) {
		t.Fatalf("expected unflagged cloud model to be in the catalog: configured means exposed (#179)")
	}
}

// TestMigrateDropsLegacyGatewayBlock: a config.toml written before this
// feature still has [gateway]. Once GatewayConfig is deleted from Config,
// the struct simply can't round-trip that block — Save must not
// resurrect it, and the user should see one notice pointing them at the
// new control surface instead of silent data loss.
func TestMigrateDropsLegacyGatewayBlock(t *testing.T) {
	dir := t.TempDir()
	writeRegistry(t, dir, "providers = []\nmodels = []\n")
	must(t, Path(), "default_tag = \"code\"\n\n[gateway]\nmode = \"litellm\"\nurl = \"http://localhost:4000\"\napi_key = \"sk-x\"\n")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}
	written, _ := os.ReadFile(Path())
	if strings.Contains(string(written), "[gateway]") {
		t.Error("Save must not re-emit a deleted [gateway] block")
	}
}

// TestLitellmEnabledMissingURLFailsAtLaunchNotValidate: routing that is on
// with no URL must not fail Validate(), which runs on every wt invocation,
// `wt litellm set` (the command that repairs it) included. It must only
// surface when a route is actually resolved at launch.
func TestLitellmEnabledMissingURLFailsAtLaunchNotValidate(t *testing.T) {
	cfg := &Config{
		DefaultTag: "code",
		litellm:    LitellmState{Enabled: true}, // no URL
		Providers:  []Provider{{ID: "ollama", Auth: AuthConfig{Type: "none", BaseURL: "http://localhost:11434"}}},
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("Validate() must not fail on an incomplete [litellm] table: %v", err)
	}
	_, err := cfg.ResolveRoute(Model{ID: "ollama/x", ProviderID: "ollama"}, []Protocol{ProtocolOpenAIChat})
	if err == nil {
		t.Error("ResolveRoute must error when litellm is required but unconfigured")
	}
}

// TestDiscoveredModelID pins the stat-id format for on-disk models with no
// registry entry: usage/survey history is keyed on this string, so changing
// it silently orphans every recorded discovered-model launch.
func TestDiscoveredModelID(t *testing.T) {
	if got := DiscoveredModelID("omlx", "Qwen3.8-27B-4bit"); got != "omlx/Qwen3.8-27B-4bit" {
		t.Errorf("got %q", got)
	}
	// omlx-6bit shares the omlx family
	if got := DiscoveredModelID("omlx-6bit", "Qwen3.8-27B-6bit"); got != "omlx/Qwen3.8-27B-6bit" {
		t.Errorf("got %q", got)
	}
	// mtplx artifact is the repo id form (org/name), not the directory form (org--name)
	if got := DiscoveredModelID("mtplx", "Youssofal/Qwen3.8-27B-MTPLX"); got != "mtplx/Youssofal/Qwen3.8-27B-MTPLX" {
		t.Errorf("got %q", got)
	}
}

// TestAgentSupportsProvider verifies the agent's supported_providers list is
// the check, and an unknown agent supports nothing — the selector uses it to
// decide which discovered models an agent may show.
func TestAgentSupportsProvider(t *testing.T) {
	cfg := &Config{Agents: []Agent{{Name: "claude", SupportedProviders: []string{"ollama", "omlx"}}}}
	if !cfg.AgentSupportsProvider("claude", "omlx") {
		t.Error("claude should support omlx")
	}
	if cfg.AgentSupportsProvider("claude", "mtplx") || cfg.AgentSupportsProvider("nope", "omlx") {
		t.Error("unsupported provider / unknown agent must be false")
	}
}

// TestValidate_ModelNameRequired verifies a model with an id but no model_name
// is rejected. model_name is the provider-side name the lifecycle engine
// matches against what a provider reports as running; an empty one makes every
// match fail, so a start would warm the empty name for the full 600s budget
// and then fail with no explanation of the real cause.
func TestValidate_ModelNameRequired(t *testing.T) {
	cfg := &Config{
		DefaultTag: "code",
		Providers:  []Provider{{ID: "ollama", Name: "Ollama", Location: "local"}},
		Models:     []Model{{ID: "ollama/qwen3.8:27b-mlx", ProviderID: "ollama"}},
	}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected an error for a model with no model_name")
	}
	if !strings.Contains(err.Error(), "model_name is required") {
		t.Errorf("Validate() = %v, want an error naming model_name", err)
	}
}

// locationTypoConfig is a registry with the two typos #200 is about: a
// provider entry whose location is "Cloud", and a model that sets "Local" on
// an otherwise healthy local provider. A third model overrides the mistyped
// provider's location with a valid one of its own.
func locationTypoConfig() *Config {
	return &Config{
		DefaultTag: "code",
		Providers: []Provider{
			{ID: "ollama", Location: LocationLocal},
			{ID: "acme", Location: "Cloud"},
		},
		Models: []Model{
			{ID: "ollama/good", ProviderID: "ollama", ModelName: "good"},
			{ID: "ollama/typo", ProviderID: "ollama", ModelName: "typo", Location: "Local"},
			{ID: "acme/inherits", ProviderID: "acme", ModelName: "inherits"},
			{ID: "acme/overrides", ProviderID: "acme", ModelName: "overrides", Location: LocationCloud},
		},
		Agents: []Agent{{Name: "claude", SupportedProviders: []string{"ollama", "acme"}}},
	}
}

// TestResolveLocationRejectsAnUnknownValue pins #200: a location that is
// neither "local" nor "cloud" is not a location. ResolveLocation used to hand
// back whatever string was set, so "Local" or "Cloud" resolved without error
// and each consumer then decided for itself what a third kind of location
// meant: the catalog offered the model, sync put it in neither its local nor
// its cloud set and never routed it, and the launch failed at the proxy with
// "Invalid model name". An unknown value now fails the way a missing one
// does, in an error that names the entry and the value — so every consumer
// that already fails closed on a missing location agrees about a mistyped one.
func TestResolveLocationRejectsAnUnknownValue(t *testing.T) {
	cfg := locationTypoConfig()
	for id, wantErr := range map[string]string{
		"ollama/good":    "",
		"acme/overrides": "",
		"ollama/typo":    `model "ollama/typo" has location "Local"; expected "local" or "cloud"`,
		"acme/inherits":  `model "acme/inherits": provider "acme" has location "Cloud"; expected "local" or "cloud"`,
	} {
		m := cfg.Models[IndexModelByID(cfg.Models, id)]
		loc, err := cfg.ResolveLocation(m)
		switch {
		case wantErr == "" && (err != nil || !loc.Valid()):
			t.Errorf("%s: loc = %q err = %v, want a valid location", id, loc, err)
		case wantErr != "" && (err == nil || err.Error() != wantErr):
			t.Errorf("%s: err = %v, want %q", id, err, wantErr)
		case wantErr != "" && loc != "":
			t.Errorf("%s: loc = %q beside the error, want none", id, loc)
		}
	}
}

// TestLocationTypoIsOutOfTheCatalog pins the consequence the user sees: a
// model whose location cannot be trusted is not offered, exactly like one
// with no location at all. It used to be offered and then fail at launch.
func TestLocationTypoIsOutOfTheCatalog(t *testing.T) {
	cfg := locationTypoConfig()
	for id, want := range map[string]bool{"ollama/good": true, "acme/overrides": true, "ollama/typo": false, "acme/inherits": false} {
		if got := cfg.InCatalog(cfg.Models[IndexModelByID(cfg.Models, id)]); got != want {
			t.Errorf("InCatalog(%s) = %v, want %v", id, got, want)
		}
	}
}

// TestValidateReportsEveryMistypedLocation pins that validation names each
// mistyped entry — the provider itself, even though one of its models
// overrides it and another has none, and the model with its own typo — so
// fixing what the first message names does not just reveal the next.
func TestValidateReportsEveryMistypedLocation(t *testing.T) {
	err := locationTypoConfig().ValidateAll()
	if err == nil {
		t.Fatal("ValidateAll() = nil, want the mistyped locations reported")
	}
	got := err.Error()
	for _, want := range []string{
		`provider "acme" has location "Cloud"; expected "local" or "cloud"`,
		`model "ollama/typo" has location "Local"; expected "local" or "cloud"`,
		`model "acme/inherits": provider "acme" has location "Cloud"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("validation errors lack %q:\n%s", want, got)
		}
	}
	for _, id := range []string{"ollama/good", "acme/overrides"} {
		if strings.Contains(got, `"`+id+`"`) {
			t.Errorf("validation errors name the healthy model %s:\n%s", id, got)
		}
	}
	// A provider entry with no models is still checked.
	lone := &Config{DefaultTag: "code", Providers: []Provider{{ID: "idle", Location: "remote"}}}
	if err := lone.ValidateAll(); err == nil || !strings.Contains(err.Error(), `provider "idle" has location "remote"`) {
		t.Errorf("a mistyped provider with no models: err = %v, want it reported", err)
	}
}

// TestLoad_ManualSourceIsAccepted verifies a registry model marked
// source = "manual" (a model added by hand that cloud-sync keeps until its
// source lists it) loads and is read as SourceManual. A loader that refused
// the value would take the whole registry down for a hand-added model.
func TestLoad_ManualSourceIsAccepted(t *testing.T) {
	tmp := t.TempDir()
	must(t, filepath.Join(tmp, "agent-wt", "config.toml"), "")
	writeRegistry(t, tmp, `
[[providers]]
id = "ollama"
name = "Ollama"
auth = { type = "none", base_url = "http://localhost:11434" }

[[models]]
id = "ollama/beam:cloud"
family = "beam"
provider_id = "ollama"
model_name = "beam:cloud"
location = "cloud"
source = "manual"
tags = []
`)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got := cfg.Models[0].Source; got != SourceManual {
		t.Errorf("Source = %q, want %q", got, SourceManual)
	}
}

// TestLastPriceRefresh pins where the date comes from now that nothing
// stores it: the newest pricing_updated_at among OpenRouter-priced models
// only. An ollama cloud model's stamp must not count (the ollama flow
// writes those, and an ollama-only run would silence a notice about prices
// it never refreshed), a model without a stamp or with a mistyped one is
// skipped, not fatal, and with no usable stamp the answer is "never". A
// stamp more than a day ahead of the clock is a typo and is skipped too:
// counted, a year typed as 2062 would silence the notice for good.
func TestLastPriceRefresh(t *testing.T) {
	providers := []Provider{
		{ID: "ollama", Location: LocationLocal},
		{ID: "openrouter", Location: LocationCloud},
	}
	or := func(id string, stamp any) Model {
		return Model{ID: id, ProviderID: "openrouter", PricingUpdatedAt: stamp}
	}
	ollamaCloud := Model{ID: "ollama/glm:cloud", ProviderID: "ollama", Location: LocationCloud, PricingUpdatedAt: "2026-10-07T00:00:00+00:00"}
	newest := time.Date(2026, 10, 4, 2, 31, 25, 0, time.UTC)
	now := time.Date(2026, 10, 7, 9, 0, 0, 0, time.UTC)

	cfg := &Config{Providers: providers, Models: []Model{
		ollamaCloud,
		or("openrouter/old", "2026-09-01T00:00:00+00:00"),
		or("openrouter/newest", "2026-10-03T19:31:25-07:00"),
		or("openrouter/unstamped", nil),
		or("openrouter/typo", "last tuesday"),
		or("openrouter/number", int64(20261004)),
	}}
	if got, ok := cfg.LastPriceRefresh(now); !ok || !got.Equal(newest) {
		t.Errorf("LastPriceRefresh = (%v, %v), want (%v, true)", got, ok, newest)
	}

	// A date-time a hand edit left as a TOML value, and one with no offset.
	cfg.Models = []Model{or("openrouter/a", newest), or("openrouter/b", "2026-10-01T08:00:00")}
	if got, ok := cfg.LastPriceRefresh(now); !ok || !got.Equal(newest) {
		t.Errorf("with a TOML date-time: LastPriceRefresh = (%v, %v), want (%v, true)", got, ok, newest)
	}

	// A stamp far in the future is a typo, not a refresh: it is skipped, so
	// it cannot silence the notice until that date comes. One that is ahead
	// by less than a day is another machine's clock, and counts.
	typo := or("openrouter/typo-year", "2062-10-04T02:31:25+00:00")
	cfg.Models = []Model{typo, or("openrouter/a", newest)}
	if got, ok := cfg.LastPriceRefresh(now); !ok || !got.Equal(newest) {
		t.Errorf("with a stamp in 2062: LastPriceRefresh = (%v, %v), want (%v, true)", got, ok, newest)
	}
	cfg.Models = []Model{typo}
	if got, ok := cfg.LastPriceRefresh(now); ok {
		t.Errorf("with only a stamp in 2062: LastPriceRefresh = (%v, true), want never", got)
	}
	ahead := now.Add(23 * time.Hour)
	cfg.Models = []Model{or("openrouter/skewed", ahead), or("openrouter/a", newest)}
	if got, ok := cfg.LastPriceRefresh(now); !ok || !got.Equal(ahead) {
		t.Errorf("with a stamp 23 hours ahead: LastPriceRefresh = (%v, %v), want (%v, true)", got, ok, ahead)
	}

	cfg.Models = []Model{ollamaCloud, or("openrouter/unstamped", nil)}
	if got, ok := cfg.LastPriceRefresh(now); ok {
		t.Errorf("with no stamped OpenRouter model: LastPriceRefresh = (%v, true), want never", got)
	}
	if _, ok := (*Config)(nil).LastPriceRefresh(now); ok {
		t.Error("(*Config)(nil).LastPriceRefresh(now) reported a refresh")
	}
}

// TestOpenRouterPricedModel pins the rule the stale-pricing notice and
// `wt cloud-sync`'s openrouter flow share (#151, simplified in #322): the
// notice is only worth printing when some model's price comes from
// OpenRouter, which is a model whose provider_id is "openrouter". Ollama
// cloud models (priced by ollama.com), native agent models and the models of
// any other cloud provider never count, or users with no OpenRouter models
// are nagged after every session about a refresh that has nothing to do.
func TestOpenRouterPricedModel(t *testing.T) {
	providers := []Provider{
		{ID: "ollama", Location: LocationLocal},
		{ID: "openrouter", Location: LocationCloud},
		{ID: "claude", Location: LocationCloud, Auth: AuthConfig{Type: "native"}},
		{ID: "acme", Location: LocationCloud},
	}
	ollamaCloud := Model{ID: "ollama/glm:cloud", ProviderID: "ollama", Location: LocationCloud}
	native := Model{ID: "claude/native", ProviderID: "claude", Native: true}
	cases := []struct {
		name   string
		cfg    *Config
		models []Model
		want   bool
	}{
		{"nil config", nil, nil, false},
		{"ollama cloud and native only", &Config{}, []Model{ollamaCloud, native}, false},
		{"openrouter model", &Config{}, []Model{ollamaCloud, {ID: "openrouter/x", ProviderID: "openrouter"}}, true},
		{"another cloud provider, not native", &Config{}, []Model{{ID: "acme/x", ProviderID: "acme"}}, false},
		{"an openrouter model whose provider row is missing", &Config{}, []Model{{ID: "openrouter/x", ProviderID: "openrouter"}}, true},
	}
	for _, tc := range cases {
		if tc.cfg != nil {
			tc.cfg.Providers = providers
			tc.cfg.Models = tc.models
		}
		if got := tc.cfg.OpenRouterPricedModel(); got != tc.want {
			t.Errorf("%s: OpenRouterPricedModel = %v, want %v", tc.name, got, tc.want)
		}
	}
}
