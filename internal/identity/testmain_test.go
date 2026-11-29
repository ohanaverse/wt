package identity

import (
	"os"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
)

// TestMain moves the config home to a throwaway directory before any test
// runs: AddRow backs the overlay up under the wt-model home, and no test may
// write a backup into the developer's real one.
func TestMain(m *testing.M) {
	_, rmConfigHome := config.IsolateConfigHomeForTest()
	code := m.Run()
	rmConfigHome()
	os.Exit(code)
}
