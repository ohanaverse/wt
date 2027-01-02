package tui

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/ohanaverse/wt/internal/agents"
	"github.com/ohanaverse/wt/internal/catalog"
	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/worktree"
)

// bareRepo builds a bare repository with one linked worktree and returns both,
// symlinks resolved: the layout with no primary checkout.
func bareRepo(t *testing.T) (bare, linked string) {
	t.Helper()
	src := rootRepo(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bare, linked = filepath.Join(dir, "repo.git"), filepath.Join(dir, "feature")
	for _, args := range [][]string{
		{"clone", "-q", "--bare", src, bare},
		{"-C", bare, "worktree", "add", "-q", "-b", "feature", linked},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return bare, linked
}

// bareClaim is this process's claim file in the bare repository at bare.
func bareClaim(bare string) string {
	return filepath.Join(bare, "wt-sessions", strconv.Itoa(os.Getpid()))
}

// TestSlotLaunchInABareRepoWorktreeClaimsIt checks a slot-profile launch from
// the picker in a bare repository's linked worktree holds a session claim
// while the agent runs. The gate's claim is its only one, and without it another
// wt session can offer to remove the worktree under the running agent. With
// nobody else there the gate says where it launches and nothing more.
func TestSlotLaunchInABareRepoWorktreeClaimsIt(t *testing.T) {
	keepPendingPostExit(t)
	t.Cleanup(releaseRootClaim)
	stubSlotApplier(t, func(*exec.Cmd, string, catalog.Row, bool) (func() error, error) { return nil, nil })
	bare, linked := bareRepo(t)
	stderr := answerOnStdio(t, "")
	agent := exec.Command("sh", "-c", "grep -qFx 'path="+linked+"' '"+bareClaim(bare)+"'")
	agent.Dir = linked
	row := catalog.Row{Model: config.Model{ID: "profile/cloud"}, Profile: &catalog.ProfileRow{}}
	m := model{agent: "claude", selectedPath: linked}
	done, ok := runSlotAndWaitCmd(agent, "claude", row, m.gateFor(), false)().(launchDoneMsg)
	if !ok || done.err != nil {
		t.Fatalf("msg = %#v; the agent did not see the claim while it ran", done)
	}
	if _, err := os.Stat(bareClaim(bare)); err == nil {
		t.Error("the claim outlived the agent")
	}
	if got := stderr(); got != "wt: launching in "+linked+"\n" {
		t.Errorf("gate printed %q; want the launching line alone, no warning or prompt", got)
	}
}

// TestRunCommandsInABareRepoWorktreeClaimIt checks the single-model, command
// and native picker launches in a bare repository's linked worktree hold a
// session claim while the agent runs, and drop it after. These run commands
// take no claim of their own, so the gate's is the only thing stopping
// another wt session from offering to remove the worktree under the agent.
func TestRunCommandsInABareRepoWorktreeClaimIt(t *testing.T) {
	model1 := config.Model{ID: "prov/m"}
	cases := map[string]func(m model, agent *exec.Cmd) tea.Cmd{
		"single model": func(m model, agent *exec.Cmd) tea.Cmd {
			return runRecordAndWaitWith(agent, "claude", model1, nil, noteAfterGate(m.gateFor(), "note"), func() {}, nil, false)
		},
		"command": func(m model, agent *exec.Cmd) tea.Cmd {
			return runAndWaitCmd(agent, "shell", config.Model{}, m.gateFor())
		},
		"native": func(m model, agent *exec.Cmd) tea.Cmd {
			return runAndWaitCmd(agent, "claude", agents.NativeModel(), sayAfterGate(m.gateFor(), io.Discard, "native"))
		},
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			keepPendingPostExit(t)
			t.Cleanup(releaseRootClaim)
			bare, linked := bareRepo(t)
			answerOnStdio(t, "")
			agent := exec.Command("sh", "-c", "grep -qFx 'path="+linked+"' '"+bareClaim(bare)+"'")
			agent.Dir = linked
			m := model{agent: "claude", selectedPath: linked}
			done, ok := run(m, agent)().(launchDoneMsg)
			if !ok || done.err != nil {
				t.Fatalf("msg = %#v; the agent did not see the claim while it ran", done)
			}
			if _, err := os.Stat(bareClaim(bare)); err == nil {
				t.Error("the claim outlived the agent")
			}
		})
	}
}

// TestGateInABareRepoClaimsTheLaunchDirectory checks the gate's other success
// paths claim the directory the agent will run in: a preset path (-W, --cwd)
// and a worktree the gate itself creates. Each is a separate return or source
// of the directory, so each can lose the claim on its own. The creation also
// prints its creation line: a bare repository's creation was silent, against
// the rule that any creation is announced first. A preset path prints nothing,
// since the flag path already spoke.
func TestGateInABareRepoClaimsTheLaunchDirectory(t *testing.T) {
	cases := map[string]func(t *testing.T, bare, linked string) (model, string){
		"preset path": func(_ *testing.T, _, linked string) (model, string) {
			return model{agent: "claude", prePath: linked, selectedPath: linked}, linked
		},
		"preset path alone": func(_ *testing.T, _, linked string) (model, string) {
			return model{agent: "claude", prePath: linked}, linked
		},
		"creation": func(t *testing.T, bare, _ string) (model, string) {
			plan, err := worktree.Resolve(bare, "topic")
			if err != nil {
				t.Fatal(err)
			}
			c := &launchCreation{repoRoot: bare, name: "topic", plan: plan}
			return model{agent: "claude", creation: c, selectedPath: plan.Path()}, plan.Path()
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(releaseRootClaim)
			bare, linked := bareRepo(t)
			m, dir := build(t, bare, linked)
			stderr := answerOnStdio(t, "")
			if ok, gerr := m.gateFor()(); !ok || gerr != nil {
				t.Fatalf("gate = (%v, %v); want go", ok, gerr)
			}
			want := ""
			if m.creation != nil {
				want = "wt: creating branch topic and worktree " + m.creation.plan.Path() + "\n"
			}
			if got := stderr(); got != want {
				t.Errorf("gate printed %q; want %q", got, want)
			}
			data, err := os.ReadFile(bareClaim(bare))
			if err != nil {
				t.Fatalf("no claim: %v", err)
			}
			resolved, err := filepath.EvalSymlinks(dir)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(data), "path="+resolved+"\n") {
				t.Errorf("claim = %q; want path %s", data, resolved)
			}
		})
	}
}

// TestHeldBareRepoWorktreeAsksInThePopup checks a picker launch into a bare
// repository's linked worktree that another live session holds shows the
// popup naming that session, and that a yes goes on to launch there. It was
// silent, so a second agent started in a worktree already in use.
func TestHeldBareRepoWorktreeAsksInThePopup(t *testing.T) {
	forceTTY(t)
	stubRouteNotes(t)
	t.Cleanup(releaseRootClaim)
	bare, linked := bareRepo(t)
	holder := exec.Command("sleep", "60")
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = holder.Process.Kill(); _ = holder.Wait() })
	pid := holder.Process.Pid
	claims := filepath.Join(bare, "wt-sessions")
	if err := os.MkdirAll(claims, 0o755); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf("pid=%d\nstarted=%d\npath=%s\nbranch=feature\nagent=codex\n", pid, time.Now().Unix(), linked)
	if err := os.WriteFile(filepath.Join(claims, strconv.Itoa(pid)), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	m := model{agent: "claude", selectedPath: linked, phase: phaseModel}
	next, _ := m.commitAsk(config.Model{}, func(mm model) (model, tea.Cmd) {
		return mm.commitLaunch(func() tea.Msg { return nil })
	})
	if next.phase != phaseAsk || next.ask == nil {
		t.Fatalf("commitAsk = phase %v; want the gate popup", next.phase)
	}
	if got := strings.Join(next.ask.body, "\n"); !strings.Contains(got, "in use by another session: codex") {
		t.Errorf("popup body = %q; want the held warning", got)
	}
	after, cmd := updateMsg(next, askKey("enter"))
	if cmd == nil || !after.committed {
		t.Errorf("yes left cmd %v committed %v; want the run command bound", cmd, after.committed)
	}
	if !strings.Contains(pendingRouteNotes, "wt: launching in "+linked) {
		t.Errorf("route notes = %q; want the launching line", pendingRouteNotes)
	}
}

// TestGateAtAVanishedDirectoryPrintsOneNote checks a launch whose directory is
// gone prints the one note its Target read gives. Such a Target names no
// directory, so the gate claims nothing: claiming a path that is not there
// would only add a second note about the same fact.
func TestGateAtAVanishedDirectoryPrintsOneNote(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone")
	for name, m := range map[string]model{
		"picked": {agent: "claude", selectedPath: gone},
		"preset": {agent: "claude", prePath: gone},
	} {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(releaseRootClaim)
			stderr := answerOnStdio(t, "")
			if ok, err := m.gateFor()(); !ok || err != nil {
				t.Fatalf("gate = (%v, %v); want go", ok, err)
			}
			if got := stderr(); strings.Count(got, "wt: note:") != 1 {
				t.Errorf("gate printed %q; want one note", got)
			}
		})
	}
}
