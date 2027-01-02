package worktree

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ohanaverse/wt/internal/gittest"
)

// readOnly makes dir unwritable for the test's duration; root ignores the
// mode bits, so the test is skipped there.
func readOnly(t *testing.T, dir string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
}

// TestUnwritableDestinationLeavesNoBranch checks a bare repository whose parent
// directory is not writable is refused at classification, at Ensure (for a plan
// read before the directory became unwritable), by CheckNew, by CheckNewDetached
// and by CreateAt, with no branch made. Why: `git worktree add -b` creates the
// branch and only then fails on mkdir, leaving it behind.
func TestUnwritableDestinationLeavesNoBranch(t *testing.T) {
	src := parentRepo(t)
	gittest.Git(t, src, "branch", "existing")
	outer := physicalTemp(t)
	bare := filepath.Join(outer, "repo.git")
	gittest.Git(t, src, "clone", "-q", "--bare", src, bare)
	gittest.Git(t, bare, "remote", "add", "up", src)
	gittest.Git(t, bare, "update-ref", "refs/remotes/up/far", "HEAD")
	head := gittest.Git(t, bare, "rev-parse", "HEAD")

	var plans []*Plan
	for _, n := range []string{"fresh", "existing", "up/far"} {
		p, err := Resolve(bare, n)
		if err != nil {
			t.Fatal(err)
		}
		plans = append(plans, p)
	}
	readOnly(t, outer)

	refused := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, ErrNotWritable) || !strings.Contains(err.Error(), outer+" is not a writable directory") {
			t.Errorf("%s = %v, want the unwritable refusal", what, err)
		}
	}
	for _, p := range plans {
		_, err := p.Ensure()
		refused("Ensure("+p.name+")", err)
		_, err = Resolve(bare, p.name)
		refused("Resolve("+p.name+")", err)
	}
	_, err := CheckNew(bare, "rescued/x")
	refused("CheckNew", err)
	_, err = CheckNewDetached(bare, "det", "")
	refused("CheckNewDetached", err)
	_, err = CreateAt(bare, "rescued/x", head)
	refused("CreateAt", err)
	var nc *NotCreatedError
	if !errors.As(err, &nc) || nc.NameUnavailable {
		t.Errorf("CreateAt = %#v, want NotCreatedError without NameUnavailable", err)
	}
	for _, b := range []string{"fresh", "far", "rescued/x"} {
		if refExists(bare, "refs/heads/"+b) {
			t.Errorf("branch %s was left behind", b)
		}
	}
}

// TestSymlinkToAnEmptyDirectoryIsAccepted checks a destination that is a
// symlink to an empty directory becomes the worktree. Why: git accepts it, and
// wt did before the occupied check.
func TestSymlinkToAnEmptyDirectoryIsAccepted(t *testing.T) {
	root := parentRepo(t)
	target := physicalTemp(t)
	if err := os.Mkdir(filepath.Join(root, ".worktrees"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, ".worktrees", "x")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	ensureAt(t, root, "x", link)
}

// TestWorktreesParentWithANewlineInThePath checks the parent of a linked
// worktree's creations is the absolute primary checkout when its path holds a
// newline. Why: splitting one two-answer rev-parse on the newline produced a
// relative parent, creating the worktree somewhere unrelated.
func TestWorktreesParentWithANewlineInThePath(t *testing.T) {
	root := filepath.Join(physicalTemp(t), "re\npo")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	gitInit(t, root)
	linked := addLinked(t, root, filepath.Join(physicalTemp(t), "linked"), "linked")
	got, err := worktreesParent(linked)
	if err != nil || got != root {
		t.Errorf("worktreesParent = %q, %v; want %q", got, err, root)
	}
}

// TestUnreadableRegisteredDirectoryIsRefused checks a registered path that git
// cannot read as its own worktree is refused, and not as "another repository":
// an emptied directory under the checkout (git answers for the checkout) and a
// .git pointing nowhere. The advised `git worktree repair` then makes the path
// reusable. Why: launching there runs the agent on the primary checkout's files.
func TestUnreadableRegisteredDirectoryIsRefused(t *testing.T) {
	for _, kind := range []string{"emptied", "dangling-link", "lost-link"} {
		t.Run(kind, func(t *testing.T) {
			root := parentRepo(t)
			x := addLinked(t, root, filepath.Join(root, ".worktrees", "x"), "x")
			switch kind {
			case "emptied":
				if err := os.RemoveAll(x); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(x, 0o755); err != nil {
					t.Fatal(err)
				}
			case "dangling-link":
				if err := os.WriteFile(filepath.Join(x, ".git"), []byte("gitdir: /nowhere\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			case "lost-link":
				if err := os.Remove(filepath.Join(x, ".git")); err != nil {
					t.Fatal(err)
				}
			}
			_, err := Resolve(root, "x")
			if err == nil {
				t.Fatal("Resolve accepted the path")
			}
			for _, want := range []string{"is not a worktree", "git worktree repair " + x, "git worktree move", "git worktree prune"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q lacks %q", err, want)
				}
			}
			if strings.Contains(err.Error(), "another repository") {
				t.Errorf("error %q claims another repository", err)
			}
			if kind == "lost-link" {
				// git 2.54 repairs the link and still exits 1 for a named
				// path, so the result is judged by the reuse below.
				if out, err := exec.Command("git", "-C", root, "worktree", "repair", x).CombinedOutput(); err != nil {
					t.Logf("git worktree repair: %v\n%s", err, out)
				}
				ensureAt(t, root, "x", x)
			}
		})
	}
}

// TestHealthyRegisteredPathsPassTheRepositoryCheck checks CheckSameRepository
// accepts a symlinked and a case-variant spelling, a submodule's checkout,
// linked worktree and listed main entry, a --separate-git-dir repository's,
// a relative gitdir link, a missing directory and a call with GIT_DIR exported.
// Why: a false refusal blocks a launch and reads a clean worktree as unknown.
func TestHealthyRegisteredPathsPassTheRepositoryCheck(t *testing.T) {
	ok := func(t *testing.T, dir, path string) {
		t.Helper()
		if err := CheckSameRepository(dir, path); err != nil {
			t.Errorf("CheckSameRepository(%s, %s) = %v", dir, path, err)
		}
	}
	listed := func(t *testing.T, dir string) {
		t.Helper()
		entries, err := listWorktrees(dir, dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			ok(t, dir, e.Path)
		}
	}
	t.Run("spellings", func(t *testing.T) {
		root := parentRepo(t)
		x := addLinked(t, root, filepath.Join(root, ".worktrees", "x"), "x")
		link := filepath.Join(physicalTemp(t), "link")
		if err := os.Symlink(x, link); err != nil {
			t.Fatal(err)
		}
		ok(t, root, link)
		ok(t, root, filepath.Join(root, ".worktrees", "X")) // missing when case-sensitive
		ok(t, root, filepath.Join(root, ".worktrees", "gone"))
		listed(t, root)
		rel := []byte("gitdir: ../../.git/worktrees/x\n")
		if err := os.WriteFile(filepath.Join(x, ".git"), rel, 0o644); err != nil {
			t.Fatal(err)
		}
		ok(t, root, x)
		t.Setenv("GIT_DIR", filepath.Join(root, ".git", "worktrees", "x"))
		ok(t, x, x)
		ok(t, x, root)
	})
	t.Run("submodule", func(t *testing.T) {
		src := parentRepo(t)
		super := parentRepo(t)
		gittest.Git(t, super, "-c", "protocol.file.allow=always", "submodule", "add", "-q", src, "sub")
		sub := filepath.Join(super, "sub")
		x := addLinked(t, sub, filepath.Join(sub, ".worktrees", "x"), "x")
		ok(t, sub, sub)
		ok(t, sub, x)
		listed(t, sub)
		listed(t, x)
	})
	t.Run("separate-git-dir", func(t *testing.T) {
		outer := physicalTemp(t)
		root := filepath.Join(outer, "checkout")
		gittest.Git(t, outer, "init", "-q", "-b", "main", "--separate-git-dir", filepath.Join(outer, "meta"), root)
		gittest.Git(t, root, "config", "user.email", "t@e")
		gittest.Git(t, root, "config", "user.name", "t")
		gittest.Git(t, root, "commit", "--allow-empty", "-q", "-m", "init")
		x := addLinked(t, root, filepath.Join(root, ".worktrees", "x"), "x")
		ok(t, root, root)
		ok(t, root, x)
		listed(t, root)
		listed(t, x)
	})
}

// TestWorktreesThatIsNoDirectoryIsRefused checks a .worktrees that is a file or
// a dangling symlink is refused by CheckNew and CheckNewDetached as a
// destination no other name would fix. Why: through a dangling link the path
// reads as absent, and "pass --to NAME" would send the person in circles.
func TestWorktreesThatIsNoDirectoryIsRefused(t *testing.T) {
	for _, kind := range []string{"file", "dangling"} {
		t.Run(kind, func(t *testing.T) {
			root := parentRepo(t)
			dir := filepath.Join(root, ".worktrees")
			var err error
			if kind == "file" {
				err = os.WriteFile(dir, []byte("x"), 0o644)
			} else {
				err = os.Symlink(filepath.Join(root, "nowhere"), dir)
			}
			if err != nil {
				t.Fatal(err)
			}
			_, newErr := CheckNew(root, "x")
			_, detErr := CheckNewDetached(root, "y", "")
			for what, err := range map[string]error{"CheckNew": newErr, "CheckNewDetached": detErr} {
				if !errors.Is(err, ErrNotWritable) || !strings.Contains(err.Error(), "is not a directory") {
					t.Errorf("%s = %v, want the not-a-directory refusal", what, err)
				}
			}
		})
	}
}
