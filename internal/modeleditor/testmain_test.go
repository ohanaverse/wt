package modeleditor

import (
	"os"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/gitenv"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelsetup"
)

// testUserHome is the home directory the tests' models abbreviate paths
// against (model.home): the tests' paths are under this one, not the
// developer's.
const testUserHome = "/Users/dev"

// TestMain keeps this package's tests off the developer's machine. The Models
// tab writes registry.toml through config.UpdateRegistry, so the package
// needs the throwaway config home and the registry write guard it arms: a
// test that forgot to redirect the registry would otherwise edit the real
// one. The package links internal/worktree through internal/tui, so git is
// kept to the repositories a test makes (gitenv.IsolateForTest). A
// WT_MODEL_LABEL in the developer's shell is dropped, so the Setup tab's
// modelsetup.DefaultEnv acts on the default label in every test.
func TestMain(m *testing.M) {
	_, cleanup := config.IsolateConfigHomeForTest()
	gitenv.IsolateForTest()
	os.Unsetenv(modelsetup.LabelEnv)
	code := m.Run()
	cleanup()
	os.Exit(code)
}

// TestRegistryWriteGuardIsArmedHere verifies this test binary cannot write
// the developer's registry. The guard is off unless a TestMain arms it, so a
// package that reaches the writer and forgot would fail open.
func TestRegistryWriteGuardIsArmedHere(t *testing.T) {
	if !config.RegistryWriteGuardArmed() {
		t.Fatal("the registry write guard is not armed: TestMain must call config.IsolateConfigHomeForTest")
	}
}
