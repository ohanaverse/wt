package rootclaim

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// repo makes a repository with one commit on main and returns its root with
// symlinks resolved. The commit carries its own identity: a CI runner has none,
// and git on Linux refuses to commit without one (macOS guesses it from the
// account), so a test relying on the guess fails only off the developer's Mac.
func repo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"},
		{"symbolic-ref", "HEAD", "refs/heads/main"},
		{"-c", "user.name=T", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-q", "-m", "init"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// TestHintNamesTheDefault checks the restore-root hint appears only when the
// root sits on a named branch other than a known default: on the default, on a
// detached HEAD or with no known default (origin/HEAD unset) it is empty, so
// the line never points at a move there is nothing to do for or cannot name.
func TestHintNamesTheDefault(t *testing.T) {
	want := "run `wt restore-root` to move it and put the root back on main"
	if got := Hint("topic", "main"); got != want {
		t.Errorf("Hint(topic on main) = %q; want %q", got, want)
	}
	for name, r := range map[string]struct{ branch, def string }{
		"on the default":  {"main", "main"},
		"detached":        {"(detached)", "main"},
		"unknown default": {"topic", ""},
	} {
		if got := Hint(r.branch, r.def); got != "" {
			t.Errorf("Hint(%s) = %q; want empty", name, got)
		}
	}
}

// TestAskContinueDefaultsToYes checks an empty line, y and Y continue and
// anything else, including Esc, Ctrl-C and the end of input, stops.
func TestAskContinueDefaultsToYes(t *testing.T) {
	for in, want := range map[string]bool{
		"\n": true, "y\n": true, "Y\n": true, " y \n": true,
		"n\n": false, "N\n": false, "x\n": false, "\x1b\n": false, "\x03\n": false,
		"yes please\n": false, "": false,
	} {
		var out bytes.Buffer
		if got := AskContinue(strings.NewReader(in), &out); got != want {
			t.Errorf("AskContinue(%q) = %v, want %v", in, got, want)
		}
		if strings.Contains(out.String(), "[Y/n]") {
			t.Errorf("AskContinue printed a prompt: %q", out.String())
		}
	}
}
