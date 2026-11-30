package scores

import (
	"os"
	"path/filepath"
)

// IsolateForTest points WT_SCORES_FILE at a file that does not exist, so a test
// binary that builds a model table never reads the developer's real
// scores.toml (and never sees one WT_SCORES_FILE named in the shell the tests
// were run from). Nothing is created: the path is in a directory under the
// system temp directory that is never made. A test that wants a score sets
// WT_SCORES_FILE itself (t.Setenv) to a file it wrote.
//
// It is called from the TestMain of every package whose tests build a model
// table. Production code never calls it.
func IsolateForTest() {
	os.Setenv(Env, filepath.Join(os.TempDir(), "wt-test-no-scores-dir-never-created", "scores.toml"))
}
