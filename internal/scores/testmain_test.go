package scores

import (
	"os"
	"testing"
)

// TestMain points WT_SCORES_FILE at a file that does not exist, so no test
// reads the developer's real scores.toml.
func TestMain(m *testing.M) {
	IsolateForTest()
	os.Exit(m.Run())
}
