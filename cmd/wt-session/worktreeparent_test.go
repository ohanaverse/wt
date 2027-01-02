package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestWorktreeFlagFromALinkedWorktreeAnnouncesTheRootPath checks -W run from a
// linked worktree announces a path under the primary checkout's .worktrees and
// creates and launches in exactly that path. Why: the line a person reads and
// the directory made must not disagree (#31).
func TestWorktreeFlagFromALinkedWorktreeAnnouncesTheRootPath(t *testing.T) {
	root := sharedRootRepo(t)
	linked := filepath.Join(root, ".worktrees", "outer")
	if out, err := exec.Command("git", "-C", root, "worktree", "add", "-q", "-b", "outer", linked).CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}
	stubStdinTTY(t, false)
	notes := captureNotes(t)
	res := runPinnedLaunch(t, linked, []string{"-W", "inner"})
	want := filepath.Join(root, ".worktrees", "inner")
	if res.err != nil || res.agentDir != want {
		t.Fatalf("err=%v agentDir=%q; want a launch in %s", res.err, res.agentDir, want)
	}
	if line := "creating branch inner and worktree " + want + "\n"; !strings.Contains(notes.String(), line) {
		t.Errorf("notes = %q; want %q", notes.String(), line)
	}
}

// TestRescueThenRemoveInABareRepository checks `wt rescue` in a bare
// repository copies into .worktrees beside the bare directory, and that `wt
// remove` then accepts the copy. Why: a copy inside the git directory could
// never be removed by wt again (#31).
func TestRescueThenRemoveInABareRepository(t *testing.T) {
	a := rescueApp(t)
	src := cleanupRepo(t)
	outer := physical(t, t.TempDir())
	bare := filepath.Join(outer, "repo.git")
	cgit(t, src, "clone", "-q", "--bare", src, bare)
	cgit(t, bare, "config", "user.email", "t@e")
	cgit(t, bare, "config", "user.name", "t")
	main := filepath.Join(outer, "main-wt")
	cgit(t, bare, "worktree", "add", "-q", main, "main")
	spike := workWorktree(t, main)

	stdout, stderr, err := runRescue(t, a, main, "", "spike", "--yes", "--json", "--no-fetch")
	if err != nil {
		t.Fatalf("rescue: %v\n%s\n%s", err, stdout, stderr)
	}
	dest := filepath.Join(outer, ".worktrees", "rescued-spike")
	if !fileExists(filepath.Join(dest, "new.txt")) {
		t.Fatalf("no rescued copy at %s\n%s", dest, stdout)
	}
	if fileExists(filepath.Join(bare, ".worktrees")) {
		t.Error("something was created inside the git directory")
	}
	if !fileExists(spike) {
		t.Fatal("the source is gone")
	}
	stdout, stderr, err = runRemove(t, a, main, "", dest, "--yes", "--force", "-D", "--accept-loss", "--no-fetch")
	if err != nil || fileExists(dest) {
		t.Fatalf("remove of the rescued copy: %v\n%s\n%s", err, stdout, stderr)
	}
}

// TestCleanupRefusesAnotherRepositorysDirectory checks a bare repository whose
// registered worktree directory now holds a second bare repository's worktree:
// `wt rescue` refuses it as unreadable and `wt remove` refuses it without
// running git's removal. Why: rescue would copy one repository's
// files into another and record the copy as verified.
func TestCleanupRefusesAnotherRepositorysDirectory(t *testing.T) {
	a := rescueApp(t)
	src := cleanupRepo(t)
	outer := physical(t, t.TempDir())
	x := filepath.Join(outer, ".worktrees", "x")
	from := map[string]string{}
	for _, n := range []string{"a", "b"} {
		bare := filepath.Join(outer, n+".git")
		cgit(t, src, "clone", "-q", "--bare", src, bare)
		from[n] = filepath.Join(outer, "main-"+n)
		cgit(t, bare, "worktree", "add", "-q", from[n], "main")
	}
	cgit(t, from["a"], "worktree", "add", "-q", "-b", "x", x)
	if err := os.RemoveAll(x); err != nil {
		t.Fatal(err)
	}
	cgit(t, from["b"], "worktree", "add", "-q", "-b", "x", x)
	theirs := filepath.Join(x, "theirs.txt")
	if err := os.WriteFile(theirs, []byte("b's work\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, err := runRescue(t, a, from["a"], "", "x", "--yes", "--json", "--no-fetch")
	if err == nil || !strings.Contains(stdout+stderr, "gates_unknown") {
		t.Errorf("rescue = %v, want gates_unknown\n%s\n%s", err, stdout, stderr)
	}
	if fileExists(filepath.Join(outer, ".worktrees", "rescued-x")) {
		t.Error("a copy was made")
	}
	stdout, stderr, err = runRemove(t, a, from["a"], "", x, "--yes", "--force", "-D", "--accept-loss", "--no-fetch")
	if err == nil || !fileExists(theirs) {
		t.Errorf("remove = %v, want a refusal that keeps the directory\n%s\n%s", err, stdout, stderr)
	}
	if strings.Contains(stdout+stderr, "partly removed") {
		t.Errorf("remove reached git:\n%s\n%s", stdout, stderr)
	}
}

// TestRescueIntoAnUnwritableDirectoryLeavesNoBranch checks `wt rescue` in a
// bare repository whose parent directory is not writable refuses with that
// reason, without the "--to NAME" advice, and makes no rescued/<name> branch.
// Why: git made the branch and then failed on the directory, and another name
// would fail the same way.
func TestRescueIntoAnUnwritableDirectoryLeavesNoBranch(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	a := rescueApp(t)
	src := cleanupRepo(t)
	outer := physical(t, t.TempDir())
	bare := filepath.Join(outer, "repo.git")
	cgit(t, src, "clone", "-q", "--bare", src, bare)
	// A clone takes no identity from its source, and a runner may have none.
	cgit(t, bare, "config", "user.email", "t@e")
	cgit(t, bare, "config", "user.name", "t")
	main := filepath.Join(physical(t, t.TempDir()), "main-wt")
	cgit(t, bare, "worktree", "add", "-q", main, "main")
	workWorktree(t, main)
	if err := os.Chmod(outer, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(outer, 0o755) })

	stdout, stderr, err := runRescue(t, a, main, "", "spike", "--yes", "--json", "--no-fetch")
	out := stdout + stderr
	if err == nil || !strings.Contains(out, "is not a writable directory") {
		t.Errorf("rescue = %v, want the unwritable refusal\n%s", err, out)
	}
	if strings.Contains(out, "--to NAME") {
		t.Errorf("rescue advises another name:\n%s", out)
	}
	refs, gerr := exec.Command("git", "-C", bare, "for-each-ref", "--format=%(refname)", "refs/heads/rescued").Output()
	if gerr != nil || len(refs) != 0 {
		t.Errorf("rescued branch left: %q %v", refs, gerr)
	}
}
