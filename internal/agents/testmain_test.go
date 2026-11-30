package agents

import (
	"os"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/gitenv"
)

// TestMain keeps git, in this package's tests, to the repositories they make:
// its tests build repositories and linked worktrees in temp directories
// (relargs_test.go).
// gitenv.IsolateForTest carries the full rationale. A claude launch
// reads no scores file and no other file for the model's context window
// (claudeWindowEnv takes the HostContext the model server reports), so there
// is nothing else to isolate; a test that wants a window sets the model's
// HostContext (windowModels). To keep the developer's shell out of the tests, the
// environment's own CLAUDE_CODE_MAX_CONTEXT_TOKENS is unset: declaredWindow
// (claude_window.go) always yields to the user's value, so an ambient one
// would silently drop the declaration the settings goldens assert; a test that
// wants it present sets it with t.Setenv.
func TestMain(m *testing.M) {
	gitenv.IsolateForTest()
	os.Unsetenv(claudeContextVar)
	os.Exit(m.Run())
}
