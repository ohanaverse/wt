package modelsetup

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
)

// TestMain points the config home at a scratch directory for the whole test
// binary and arms the registry write guard, so no test touches the real one.
// It also redirects HOME and WT_LITELLM_CONFIG into that directory (the
// isolation already unsets WT_REGISTRY and MODELMAN_REGISTRY), so a test that
// reaches the home directory or the LiteLLM config through a real path reads
// scratch state, never the developer's. A WT_MODEL_LABEL in the developer's
// shell is dropped, so DefaultEnv reads the default label.
func TestMain(m *testing.M) {
	dir, cleanup := config.IsolateConfigHomeForTest()
	os.Unsetenv(LabelEnv)
	os.Setenv("HOME", dir)
	os.Setenv("WT_LITELLM_CONFIG", filepath.Join(dir, "litellm", "config.yaml"))
	code := m.Run()
	cleanup()
	os.Exit(code)
}
