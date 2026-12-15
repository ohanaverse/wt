package forge

import (
	"os"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/gitenv"
)

// TestMain isolates git: credentialFor names git, and no test here may reach
// the developer's credential helper. gitenv.IsolateForTest has the rationale.
func TestMain(m *testing.M) {
	gitenv.IsolateForTest()
	os.Exit(m.Run())
}
