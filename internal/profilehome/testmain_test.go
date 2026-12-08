package profilehome

import (
	"os"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
)

// TestMain moves the config home to a throwaway directory before any test
// runs: Backup writes under the wt-model home, and no test may write into
// the developer's real one.
func TestMain(m *testing.M) {
	_, rmConfigHome := config.IsolateConfigHomeForTest()
	code := m.Run()
	rmConfigHome()
	os.Exit(code)
}
