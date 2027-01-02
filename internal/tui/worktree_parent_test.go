package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/worktree"
)

// TestPickerCreationsFromALinkedWorktreeGoUnderTheRoot checks a typed name and
// a bare-branch row picked in a linked worktree both select a path under the
// primary checkout's .worktrees, and that the owed creation makes exactly that
// path. Why: the picker creates through its own route, not -W's (#31).
func TestPickerCreationsFromALinkedWorktreeGoUnderTheRoot(t *testing.T) {
	root := rootRepo(t)
	linked := linkedWorktree(t, root)
	if out, err := exec.Command("git", "-C", root, "branch", "bare-branch").CombinedOutput(); err != nil {
		t.Fatalf("git branch: %v\n%s", err, out)
	}
	base := model{cfg: &config.Config{}, width: 80, height: 24, repoRoot: linked, newInput: newInputModel(80)}

	typed := base
	typed.phase = phaseNewWorktree
	typed.newInput.SetValue("typed")
	row := selectedEntryMsg{entry: worktree.Entry{Type: worktree.TypeBranch, Branch: "bare-branch"}}

	for name, pick := range map[string]struct {
		m   model
		msg tea.Msg
	}{
		"typed":       {typed, tea.KeyMsg{Type: tea.KeyEnter}},
		"bare-branch": {base, row},
	} {
		got, _ := updateMsg(pick.m, pick.msg)
		want := filepath.Join(root, ".worktrees", name)
		if got.selectedPath != want || got.creation == nil {
			t.Fatalf("%s: selectedPath = %q creation = %v (err %q %q), want %q", name, got.selectedPath, got.creation, got.newError, got.listError, want)
		}
		if _, err := got.creation.ensure(); err != nil {
			t.Fatalf("%s: ensure: %v", name, err)
		}
		if _, err := os.Stat(want); err != nil {
			t.Errorf("%s: not created: %v", name, err)
		}
	}
}

// TestTypedNameEmptyDirIsMadeAWorktreeAtTheCommitPoint checks a typed existing
// branch whose destination is an empty leftover directory owes an announced
// creation, and the launch gate makes the worktree there before the agent runs.
// Why: a creation is always said first, and an agent running in the plain
// directory would have every git command answer for the root.
func TestTypedNameEmptyDirIsMadeAWorktreeAtTheCommitPoint(t *testing.T) {
	keepPendingPostExit(t)
	profileApplier = nil
	t.Cleanup(releaseRootClaim)
	root := rootRepo(t)
	if out, err := exec.Command("git", "-C", root, "branch", "fresh").CombinedOutput(); err != nil {
		t.Fatalf("git branch: %v\n%s", err, out)
	}
	path := filepath.Join(root, ".worktrees", "fresh")
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	m := model{cfg: &config.Config{}, phase: phaseNewWorktree, width: 80, height: 24, repoRoot: root, agent: "claude", newInput: newInputModel(80)}
	m.newInput.SetValue("fresh")
	m, _ = updateMsg(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.creation == nil {
		t.Fatal("no creation owed, so nothing would announce the worktree")
	}
	answerOnStdio(t, "")
	agent := exec.Command("true")
	agent.Dir = path
	msg := runAndWaitCmd(agent, "claude", config.Model{}, m.gateFor())()
	if done, ok := msg.(launchDoneMsg); !ok || done.err != nil {
		t.Fatalf("msg = %#v", msg)
	}
	if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
		t.Errorf("the directory was not made a worktree: %v", err)
	}
}

// TestPickingAnotherRepositorysDirectoryIsRefused checks a worktree row whose
// directory belongs to another repository stays on the list with the reason.
// Why: bare repositories side by side share .worktrees, and launching there
// would run the agent in the other one.
func TestPickingAnotherRepositorysDirectoryIsRefused(t *testing.T) {
	root, other := rootRepo(t), rootRepo(t)
	m := model{cfg: &config.Config{}, width: 80, height: 24, repoRoot: root, newInput: newInputModel(80)}
	got, cmd := updateMsg(m, selectedEntryMsg{entry: worktree.Entry{Type: worktree.TypeWorktree, Branch: "x", Path: other}})
	if !strings.Contains(got.listError, "another repository") || got.selectedPath != "" || cmd != nil {
		t.Errorf("listError = %q selectedPath = %q; want the refusal", got.listError, got.selectedPath)
	}
}

// TestPresetSubdirectoryIsNotRefused checks the --cwd preset path, here a
// subdirectory of the checkout, passes the picker's selection without the
// registered-worktree check. Why: a subdirectory is not a worktree's top level,
// so the check refused every `wt --cwd` run from one that needed the picker.
func TestPresetSubdirectoryIsNotRefused(t *testing.T) {
	root := rootRepo(t)
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	m := model{cfg: &config.Config{}, width: 80, height: 24, repoRoot: root, prePath: sub, newInput: newInputModel(80)}
	got, _ := updateMsg(m, m.Init()())
	if got.listError != "" || got.selectedPath != sub {
		t.Errorf("listError = %q selectedPath = %q; want %q selected", got.listError, got.selectedPath, sub)
	}
}
