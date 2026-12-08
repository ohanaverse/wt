package profileadmin

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
	"github.com/ohanaverse/local-ai-setup/wt/internal/slotedit"
)

// TestMain keeps the tests off the developer's config home: slotedit.Apply
// asks config.ModelHome where backups go.
func TestMain(m *testing.M) {
	_, cleanup := config.IsolateConfigHomeForTest()
	code := m.Run()
	cleanup()
	os.Exit(code)
}

// TestReadAndSaveAutoGuardTheModificationTime pins the guard the Profiles tab
// relies on: Read gives the time the file had when it was read, SaveAuto with
// that time writes, and SaveAuto with a time the file no longer has is
// refused with slotedit.ErrChanged and writes nothing.
func TestReadAndSaveAutoGuardTheModificationTime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profiles.toml")
	missing, err := Read(path)
	if err != nil || missing.Text != "" || !missing.MTime.IsZero() || missing.Path != path {
		t.Fatalf("a missing file reads as empty with no time: %+v, %v", missing, err)
	}
	if err := os.WriteFile(path, []byte("enabled = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := Read(path)
	if err != nil || f.Text != "enabled = true\n" || f.MTime.IsZero() {
		t.Fatalf("Read = %+v, %v", f, err)
	}
	if _, err := SaveAuto(path, f.MTime, func(src []byte) ([]byte, error) { return slotedit.SetEnabled(src, false) }); err != nil {
		t.Fatalf("a save with the read's time should write: %v", err)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	_, err = SaveAuto(path, f.MTime, func(src []byte) ([]byte, error) { return slotedit.SetEnabled(src, true) })
	if !errors.Is(err, slotedit.ErrChanged) {
		t.Fatalf("a save with a stale time should be ErrChanged, got %v", err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Errorf("a refused save wrote the file:\n%s", after)
	}
	if _, err := Read(""); !errors.Is(err, ErrNoHome) {
		t.Errorf("no path: %v, want ErrNoHome", err)
	}
}

// TestCheckAutoUsesTheAgentTables verifies CheckAuto judges an entry by the
// agents' mechanisms: env on claude passes, env on copilot does not.
func TestCheckAutoUsesTheAgentTables(t *testing.T) {
	ok := profiles.Profile{Agent: "claude", Match: "location", Location: "local", Env: map[string]string{"A": "1"}}
	if err := CheckAuto(0, ok); err != nil {
		t.Errorf("claude env: %v", err)
	}
	bad := profiles.Profile{Agent: "copilot", Match: "location", Location: "local", Env: map[string]string{"A": "1"}}
	if err := CheckAuto(0, bad); err == nil {
		t.Error("copilot env should fail")
	}
}

// TestModelIDsAreModelsAndPrefixedAliases verifies the ids a slot may name:
// every model and every alias with the alias/ prefix.
func TestModelIDsAreModelsAndPrefixedAliases(t *testing.T) {
	cfg := &config.Config{
		Models:  []config.Model{{ID: "ollama/a"}},
		Aliases: []config.Alias{{ID: "alias/main"}, {ID: "bare"}},
	}
	got := ModelIDs(cfg)
	if len(got) != 2 || got[0] != "ollama/a" || got[1] != "alias/main" {
		t.Errorf("ModelIDs = %v", got)
	}
	if ModelIDs(nil) != nil {
		t.Error("no config: no ids")
	}
}
