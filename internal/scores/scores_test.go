package scores

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPathFollowsTheRule pins the file's location: WT_SCORES_FILE, else the
// configured [scoring] file, else XDG_CONFIG_HOME, else ~/.config, each only
// when not empty. Were wt to look elsewhere, a scorer the user pointed
// somewhere on purpose would show no scores, or a stale file's.
func TestPathFollowsTheRule(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	t.Setenv(Env, "/x/s.toml")
	t.Setenv("XDG_CONFIG_HOME", "/xdg")
	if got := Path("/c.toml"); got != "/x/s.toml" {
		t.Errorf("with %s: Path = %q", Env, got)
	}

	t.Setenv(Env, "")
	if got := Path("/c.toml"); got != "/c.toml" {
		t.Errorf("with a configured file: Path = %q", got)
	}
	if got, want := Path(""), filepath.Join("/xdg", "local-ai", "scores.toml"); got != want {
		t.Errorf("with XDG_CONFIG_HOME: Path = %q, want %q", got, want)
	}

	t.Setenv("XDG_CONFIG_HOME", "")
	if got, want := Path(""), filepath.Join(home, ".config", "local-ai", "scores.toml"); got != want {
		t.Errorf("with neither: Path = %q, want %q", got, want)
	}

	t.Setenv("HOME", "")
	if got := Path(""); got != "" {
		t.Errorf("with no home: Path = %q, want empty", got)
	}
}

// TestIsolateForTestPointsAtNothing pins what every package's TestMain relies
// on: after IsolateForTest the default path is under the temp directory and
// names nothing, so no test reads the developer's scores.toml.
func TestIsolateForTestPointsAtNothing(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv(Env, "")
	IsolateForTest()
	p := Path("")
	if !strings.HasPrefix(p, os.TempDir()) {
		t.Errorf("Path(\"\") = %q, not under %q", p, os.TempDir())
	}
	if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Stat(%q) = %v, want ErrNotExist", p, err)
	}
}

// TestZeroIndexFindsNothing pins that the zero Index is usable: a failed read
// hands callers one.
func TestZeroIndexFindsNothing(t *testing.T) {
	var ix Index
	if _, ok := ix.Lookup("a"); ok || ix.Len() != 0 {
		t.Errorf("zero Index: Lookup ok=%v Len=%d", ok, ix.Len())
	}
}
