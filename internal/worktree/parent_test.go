package worktree

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ohanaverse/wt/internal/gittest"
)

// physicalTemp is a temp dir in the spelling git reports (macOS /var is a
// symlink to /private/var).
func physicalTemp(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// parentRepo is a repository with one commit at <tmp>/repo.
func parentRepo(t *testing.T) string {
	t.Helper()
	root := filepath.Join(physicalTemp(t), "repo")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	gitInit(t, root)
	return root
}

func addLinked(t *testing.T, from, path, branch string) string {
	t.Helper()
	gittest.Git(t, from, "worktree", "add", "-q", "-b", branch, path)
	return path
}

func ensureAt(t *testing.T, dir, name, want string) {
	t.Helper()
	p, err := Resolve(dir, name)
	if err != nil {
		t.Fatalf("Resolve(%s, %s): %v", dir, name, err)
	}
	if got := p.Path(); got != want {
		t.Errorf("Path() = %q, want %q", got, want)
	}
	got, err := p.Ensure()
	if err != nil {
		t.Fatalf("Ensure(%s): %v", name, err)
	}
	if got != want {
		t.Fatalf("Ensure() = %q, want %q", got, want)
	}
	if _, err := os.Stat(got); err != nil {
		t.Fatalf("worktree not there: %v", err)
	}
}

// TestCreationFromALinkedWorktreeGoesUnderTheRoot checks that a new branch, an
// existing branch and a remote-tracking name asked for from a linked worktree,
// or from an already nested one, are all created under the primary checkout's
// .worktrees, and that a new branch still starts from the HEAD of the worktree
// it was asked from. Why: a nested worktree is deleted, uncommitted work
// included, by a plain `git worktree remove` of the one around it (#31).
func TestCreationFromALinkedWorktreeGoesUnderTheRoot(t *testing.T) {
	for _, from := range []string{"linked", "nested"} {
		t.Run(from, func(t *testing.T) {
			root := parentRepo(t)
			dir := addLinked(t, root, filepath.Join(root, ".worktrees", "outer"), "outer")
			if from == "nested" {
				dir = addLinked(t, dir, filepath.Join(dir, ".worktrees", "inner"), "inner")
			}
			gittest.Git(t, dir, "commit", "--allow-empty", "-q", "-m", "linked only")
			head := gittest.Git(t, dir, "rev-parse", "HEAD")
			gittest.Git(t, root, "branch", "existing")
			gittest.Git(t, root, "remote", "add", "origin", "https://example.invalid/o.git")
			gittest.Git(t, root, "update-ref", "refs/remotes/origin/far", "HEAD")

			under := func(n string) string { return filepath.Join(root, ".worktrees", n) }
			ensureAt(t, dir, "fresh", under("fresh"))
			ensureAt(t, dir, "existing", under("existing"))
			ensureAt(t, dir, "origin/far", under("far"))
			if got := gittest.Git(t, root, "rev-parse", "fresh"); got != head {
				t.Errorf("fresh started at %s, want the linked HEAD %s", got, head)
			}
			if _, err := os.Stat(filepath.Join(dir, ".worktrees", "fresh")); err == nil {
				t.Error("a nested .worktrees/fresh was made")
			}
		})
	}
}

// TestCreationFromALinkedWorktreeSeesARootNameClash checks a name whose
// directory under the root another branch holds is refused from a linked
// worktree, before any branch is made. Why: the destination moved to the root,
// so the collision check must look there.
func TestCreationFromALinkedWorktreeSeesARootNameClash(t *testing.T) {
	root := parentRepo(t)
	dir := addLinked(t, root, filepath.Join(root, ".worktrees", "outer"), "outer")
	addLinked(t, root, filepath.Join(root, ".worktrees", "a-x"), "a/x")
	if _, err := Resolve(dir, "a-x"); err == nil || !strings.Contains(err.Error(), "already in use by branch") {
		t.Fatalf("Resolve = %v, want the collision refusal", err)
	}
	if refExists(root, "refs/heads/a-x") {
		t.Error("branch a-x was created")
	}
}

// TestOccupiedDestinationLeavesNoBranch checks a destination that exists, is
// not empty and is no registered worktree is refused at classification and
// again at creation time, for a new and a tracking name, and that no branch is
// left behind; an empty directory is accepted, as git accepts it. Why: `git
// worktree add -b` makes the branch before it looks at the path.
func TestOccupiedDestinationLeavesNoBranch(t *testing.T) {
	root := parentRepo(t)
	gittest.Git(t, root, "remote", "add", "origin", "https://example.invalid/o.git")
	gittest.Git(t, root, "update-ref", "refs/remotes/origin/far", "HEAD")
	occupy := func(n string) {
		d := filepath.Join(root, ".worktrees", n)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "f"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, branch := range map[string]string{"fresh": "fresh", "origin/far": "far"} {
		plan, err := Resolve(root, name)
		if err != nil {
			t.Fatal(err)
		}
		occupy(branch) // after the plan was read
		if _, err := plan.Ensure(); err == nil || !strings.Contains(err.Error(), "already exists") {
			t.Errorf("Ensure(%s) = %v, want an occupied refusal", name, err)
		}
		if _, err := Resolve(root, name); err == nil || !strings.Contains(err.Error(), "is not a worktree") {
			t.Errorf("Resolve(%s) = %v, want an occupied refusal", name, err)
		}
		if refExists(root, "refs/heads/"+branch) {
			t.Errorf("branch %s was left behind", branch)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, ".worktrees", "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	ensureAt(t, root, "empty", filepath.Join(root, ".worktrees", "empty"))
}

// TestCreationInABareRepositoryGoesBesideIt checks that in each bare layout
// (repo.git, .bare, .git) a creation from a linked worktree, and a rescue-style
// check run from the bare directory itself, land in .worktrees beside the bare
// directory. Why: inside the git directory `wt remove` refuses the worktree.
func TestCreationInABareRepositoryGoesBesideIt(t *testing.T) {
	for _, layout := range []string{"repo.git", ".bare", ".git"} {
		t.Run(layout, func(t *testing.T) {
			src := parentRepo(t)
			outer := physicalTemp(t)
			bare := filepath.Join(outer, layout)
			gittest.Git(t, src, "clone", "-q", "--bare", src, bare)
			gittest.Git(t, bare, "config", "user.email", "t@e")
			gittest.Git(t, bare, "config", "user.name", "t")
			linked := filepath.Join(outer, "main-wt")
			gittest.Git(t, bare, "worktree", "add", "-q", linked, "main")

			ensureAt(t, linked, "fresh", filepath.Join(outer, ".worktrees", "fresh"))
			got, err := CheckNew(bare, "rescued/x")
			if want := filepath.Join(outer, ".worktrees", "rescued-x"); err != nil || got != want {
				t.Errorf("CheckNew = %q, %v; want %q", got, err, want)
			}
			got, err = CheckNewDetached(bare, "det", "")
			if want := filepath.Join(outer, ".worktrees", "det"); err != nil || got != want {
				t.Errorf("CheckNewDetached = %q, %v; want %q", got, err, want)
			}
		})
	}
}

// TestCreationInASubmoduleGoesUnderItsCheckout checks a submodule's worktrees
// go under the submodule checkout's .worktrees, asked from that checkout, from
// one of its linked worktrees, or (as rescue does) from its git directory.
// Why: the common git directory is inside the superproject's .git.
func TestCreationInASubmoduleGoesUnderItsCheckout(t *testing.T) {
	src := parentRepo(t)
	super := parentRepo(t)
	gittest.Git(t, super, "-c", "protocol.file.allow=always", "submodule", "add", "-q", src, "sub")
	sub := filepath.Join(super, "sub")
	gittest.Git(t, sub, "config", "user.email", "t@e")
	gittest.Git(t, sub, "config", "user.name", "t")
	under := func(n string) string { return filepath.Join(sub, ".worktrees", n) }

	ensureAt(t, sub, "one", under("one"))
	ensureAt(t, under("one"), "two", under("two"))
	common, err := CommonDirAt(sub)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := CheckNew(common, "three"); err != nil || got != under("three") {
		t.Errorf("CheckNew(gitdir) = %q, %v; want %q", got, err, under("three"))
	}
}

// TestSeparateGitDirFallsBackToTheCurrentCheckout checks a --separate-git-dir
// repository: the main checkout creates under itself, and a linked worktree
// keeps creating under itself, while a rescue-style check from the git
// directory (what `wt rescue` passes) lands inside it. Why: nothing in the git
// directory names the main checkout, so this is the documented fallback.
func TestSeparateGitDirFallsBackToTheCurrentCheckout(t *testing.T) {
	outer := physicalTemp(t)
	root := filepath.Join(outer, "checkout")
	gittest.Git(t, outer, "init", "-q", "-b", "main", "--separate-git-dir", filepath.Join(outer, "meta"), root)
	gittest.Git(t, root, "config", "user.email", "t@e")
	gittest.Git(t, root, "config", "user.name", "t")
	gittest.Git(t, root, "commit", "--allow-empty", "-q", "-m", "init")
	one := filepath.Join(root, ".worktrees", "one")
	ensureAt(t, root, "one", one)
	ensureAt(t, one, "two", filepath.Join(one, ".worktrees", "two"))
	want := filepath.Join(outer, "meta", ".worktrees", "three")
	if got, err := CheckNew(filepath.Join(outer, "meta"), "three"); err != nil || got != want {
		t.Errorf("CheckNew(gitdir) = %q, %v; want %q", got, err, want)
	}
}

// TestCreationWithGitDirExportedStaysOutOfTheGitDirectory checks creation from
// a linked worktree with GIT_DIR (alone, or with GIT_WORK_TREE) exported still
// lands under the primary checkout. Why: git exports GIT_DIR to a `!` alias run
// from a linked worktree, and `rev-parse --show-toplevel` then names the git
// directory itself, where `wt remove` refuses the worktree.
func TestCreationWithGitDirExportedStaysOutOfTheGitDirectory(t *testing.T) {
	for _, withTree := range []bool{false, true} {
		t.Run(fmt.Sprintf("work-tree=%v", withTree), func(t *testing.T) {
			root := parentRepo(t)
			linked := addLinked(t, root, filepath.Join(root, ".worktrees", "a"), "a")
			t.Setenv("GIT_DIR", filepath.Join(root, ".git", "worktrees", "a"))
			if withTree {
				t.Setenv("GIT_WORK_TREE", linked)
			}
			ensureAt(t, linked, "b", filepath.Join(root, ".worktrees", "b"))
		})
	}
}

// twoBareRepos is a.git and b.git in one directory, each with a linked
// worktree to run from.
func twoBareRepos(t *testing.T) (outer, fromA, fromB string) {
	t.Helper()
	src := parentRepo(t)
	outer = physicalTemp(t)
	from := map[string]string{}
	for _, n := range []string{"a", "b"} {
		bare := filepath.Join(outer, n+".git")
		gittest.Git(t, src, "clone", "-q", "--bare", src, bare)
		from[n] = filepath.Join(outer, "main-"+n)
		gittest.Git(t, bare, "worktree", "add", "-q", from[n], "main")
	}
	return outer, from["a"], from["b"]
}

// TestForeignDirectoryIsNotReused checks a registration whose directory was
// deleted and then recreated by a second bare repository sharing .worktrees is
// refused by branch name and by path. Why: reusing it would launch the agent in
// the other repository, on its branch.
func TestForeignDirectoryIsNotReused(t *testing.T) {
	outer, fromA, fromB := twoBareRepos(t)
	x := filepath.Join(outer, ".worktrees", "x")
	ensureAt(t, fromA, "x", x)
	if err := os.RemoveAll(x); err != nil {
		t.Fatal(err)
	}
	ensureAt(t, fromB, "x", x)
	if _, err := Resolve(fromA, "x"); err == nil || !strings.Contains(err.Error(), "another repository") {
		t.Fatalf("Resolve = %v, want the other-repository refusal", err)
	}
}

// TestSecondPlanForTheSameNameSaysItWasTaken checks that when two plans for one
// name both create, the loser is told the path was taken since its plan was
// read. Why: "not a worktree of this repository; move it away" is false there
// and moving it would break the winner's worktree.
func TestSecondPlanForTheSameNameSaysItWasTaken(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprintf("existing=%v", existing), func(t *testing.T) {
			root := parentRepo(t)
			if existing {
				gittest.Git(t, root, "branch", "x")
			}
			a, err := Resolve(root, "x")
			if err != nil {
				t.Fatal(err)
			}
			b, err := Resolve(root, "x")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.Ensure(); err != nil {
				t.Fatal(err)
			}
			if _, err := b.Ensure(); err == nil || !strings.Contains(err.Error(), "taken since") {
				t.Fatalf("Ensure = %v, want a taken-since refusal", err)
			}
		})
	}
}

// TestTrackingNameOnADetachedWorktreeLeavesNoBranch checks a remote-tracking
// name whose directory a detached worktree holds is refused before git runs.
// Why: `git worktree add -b` would leave the branch behind.
func TestTrackingNameOnADetachedWorktreeLeavesNoBranch(t *testing.T) {
	root := parentRepo(t)
	gittest.Git(t, root, "remote", "add", "origin", "https://example.invalid/o.git")
	gittest.Git(t, root, "update-ref", "refs/remotes/origin/far", "HEAD")
	gittest.Git(t, root, "worktree", "add", "-q", "--detach", filepath.Join(root, ".worktrees", "far"))
	if _, err := Resolve(root, "origin/far"); err == nil || !strings.Contains(err.Error(), "detached worktree") {
		t.Fatalf("Resolve = %v, want the detached refusal", err)
	}
}

// TestSymlinkedWorktreesDirectoryLeavesNoBranch checks two odd .worktrees
// symlinks are refused before git runs: one holding a registered worktree whose
// directory is gone, and a dangling one. Why: both made `git worktree add -b`
// fail after creating the branch.
func TestSymlinkedWorktreesDirectoryLeavesNoBranch(t *testing.T) {
	for _, kind := range []string{"registered-missing", "dangling"} {
		t.Run(kind, func(t *testing.T) {
			root := parentRepo(t)
			real := filepath.Join(physicalTemp(t), "trees")
			if err := os.Symlink(real, filepath.Join(root, ".worktrees")); err != nil {
				t.Fatal(err)
			}
			if kind == "registered-missing" {
				if err := os.Mkdir(real, 0o755); err != nil {
					t.Fatal(err)
				}
				addLinked(t, root, filepath.Join(root, ".worktrees", "x"), "other")
				if err := os.RemoveAll(filepath.Join(real, "x")); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := Resolve(root, "x"); err == nil {
				t.Error("Resolve accepted the name")
			}
			if refExists(root, "refs/heads/x") {
				t.Error("branch x was left behind")
			}
		})
	}
}

// TestEnsureRechecksAReusedWorktree checks a reuse plan refuses a directory
// emptied after the plan was read. Why: the launch question waits between the
// two, and an agent in an emptied directory works on the root's files.
func TestEnsureRechecksAReusedWorktree(t *testing.T) {
	root := parentRepo(t)
	x := addLinked(t, root, filepath.Join(root, ".worktrees", "x"), "x")
	p, err := Resolve(root, "x")
	if err != nil || p.Owes() {
		t.Fatalf("Resolve = %v, owes = %v; want a reuse", err, p != nil && p.Owes())
	}
	if err := os.Remove(filepath.Join(x, ".git")); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Ensure(); err == nil || !strings.Contains(err.Error(), "is not a worktree") {
		t.Errorf("Ensure = %v, want the refusal", err)
	}
}
