package cleanup

import (
	"os"
	"reflect"
	"sync"
	"testing"
)

// TestFillReadsWorktreesInParallelLikeSerially pins that reading the gates
// several worktrees at a time gives the rows a one-at-a-time fill gives, in
// the same order, never more than Parallel at once, and from one shared
// worktree list (which still blocks a worktree another sits inside). Why: the
// rows decide what may be removed, so speed must not change an answer.
func TestFillReadsWorktreesInParallelLikeSerially(t *testing.T) {
	f := newFixture(t)
	outer := f.Worktree("outer")
	f.git("worktree", "add", "-q", "-b", "inner", outer+"/inner")
	f.DirtyIn(f.Worktree("dirty"), "notes.txt")
	f.Worktree("clean")
	noGh(t)
	g := Git{Dir: f.Dir}

	var mu sync.Mutex
	var running, most int
	var listed []int
	gates := func(g Git, w WorktreeFact, in GateInputs) (Gates, error) {
		mu.Lock()
		running++
		most = max(most, running)
		listed = append(listed, len(in.All))
		mu.Unlock()
		defer func() {
			mu.Lock()
			running--
			mu.Unlock()
		}()
		return CheckGates(g, w, in)
	}

	fill := func(parallel int) Snapshot {
		t.Helper()
		s, err := Gather(g, GatherInputs{CWD: f.Dir, OwnRepo: "o/r", Parallel: parallel, gates: gates})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	serial := fill(0)
	if most != 1 {
		t.Fatalf("Parallel 0 ran %d gate reads at once, want 1", most)
	}
	most = 0
	parallel := fill(3)
	if most > 3 {
		t.Fatalf("Parallel 3 ran %d gate reads at once", most)
	}
	if !reflect.DeepEqual(serial.Worktrees, parallel.Worktrees) {
		t.Fatalf("parallel rows differ:\n serial %+v\n parallel %+v", serial.Worktrees, parallel.Worktrees)
	}
	for _, n := range listed {
		if n != len(serial.Worktrees) {
			t.Fatalf("a fill gate read got a list of %d worktrees, want %d", n, len(serial.Worktrees))
		}
	}
	nested := false
	for _, ws := range parallel.Worktrees {
		if ws.Fact.Branch == "refs/heads/outer" {
			for _, b := range ws.Gates.Blockers {
				nested = nested || b.Code == BlockNested
			}
		}
	}
	if !nested {
		t.Fatal("outer worktree is not blocked as nested")
	}
}

// TestFillReadsOneWorktreeAtATimeWithATempDirInside pins that the gates are
// read serially when the temp directory sits inside a listed worktree. Why:
// the index copies are made there, and one made for another row would show as
// an untracked file, so a clean worktree would read as dirty now and then.
func TestFillReadsOneWorktreeAtATimeWithATempDirInside(t *testing.T) {
	f := newFixture(t)
	holder := f.Worktree("holder")
	f.DirtyIn(f.Worktree("dirty"), "notes.txt")
	noGh(t)
	tmp := holder + "/tmp"
	if err := os.Mkdir(tmp, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmp)

	var mu sync.Mutex
	var running, most int
	gates := func(g Git, w WorktreeFact, in GateInputs) (Gates, error) {
		mu.Lock()
		running++
		most = max(most, running)
		mu.Unlock()
		defer func() {
			mu.Lock()
			running--
			mu.Unlock()
		}()
		return CheckGates(g, w, in)
	}
	s, err := Gather(Git{Dir: f.Dir}, GatherInputs{CWD: f.Dir, OwnRepo: "o/r", Parallel: 4, gates: gates})
	if err != nil {
		t.Fatal(err)
	}
	if most != 1 {
		t.Errorf("%d gate reads ran at once, want 1", most)
	}
	for _, ws := range s.Worktrees {
		if ws.Fact.Path == holder && ws.Gates.Dirty {
			t.Error("the clean worktree holding the temp directory reads dirty")
		}
	}
}

// TestFillSeesAWorktreeAddedAfterTheFacts pins that the nested check reads the
// worktree list at fill time. Why: a screen paints the facts first, and a
// worktree added inside a listed one meanwhile must still block its removal.
func TestFillSeesAWorktreeAddedAfterTheFacts(t *testing.T) {
	f := newFixture(t)
	outer := f.Worktree("outer")
	noGh(t)
	g, in := Git{Dir: f.Dir}, GatherInputs{CWD: f.Dir, OwnRepo: "o/r", Parallel: 2}
	facts, err := GatherFacts(g, in)
	if err != nil {
		t.Fatal(err)
	}
	f.git("worktree", "add", "-q", "-b", "inner", outer+"/inner")
	s, err := FillDetails(g, facts, in)
	if err != nil {
		t.Fatal(err)
	}
	for _, ws := range s.Worktrees {
		if ws.Fact.Branch != "refs/heads/outer" {
			continue
		}
		for _, b := range ws.Gates.Blockers {
			if b.Code == BlockNested {
				return
			}
		}
	}
	t.Fatal("outer worktree is not blocked as nested")
}
