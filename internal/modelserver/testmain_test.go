package modelserver

import (
	"os"
	"testing"

	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/gitenv"
	"github.com/ohanaverse/wt/internal/lifecycle"
	"github.com/ohanaverse/wt/internal/scores"
)

// TestMain isolates the developer's config home, git, scores file and local
// processes from every test in the package.
func TestMain(m *testing.M) {
	_, rmConfigHome := config.IsolateConfigHomeForTest()
	gitenv.IsolateForTest()
	scores.IsolateForTest()
	lifecycle.IsolateProcessesForTest()
	code := m.Run()
	rmConfigHome()
	os.Exit(code)
}
