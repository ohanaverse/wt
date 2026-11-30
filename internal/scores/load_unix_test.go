//go:build unix

package scores

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestLoadRefusesAFifoWithoutOpeningIt pins the order of the checks: a named
// pipe is refused from the stat, before any open, because opening one for
// reading blocks until a writer appears and would hang every request that
// reads the scores. A regression hangs until the test timeout.
func TestLoadRefusesAFifoWithoutOpeningIt(t *testing.T) {
	p := filepath.Join(t.TempDir(), "scores.toml")
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Skip("no fifos here:", err)
	}
	l := newLoader()
	r := l.load(p, nil)
	if r.Usable || r.Info.Problem != problemNotRegular || l.reads != 0 {
		t.Errorf("Usable %v, Problem %q, reads %d", r.Usable, r.Info.Problem, l.reads)
	}
}

// TestLoadDoesNotHangOnAFileSwappedForAFifoAfterTheStat pins the other half of
// the same safety: the stat saw a regular file, a named pipe took its place
// before the open, and the open must not wait for a writer. A regression
// blocks forever with the loader's mutex held, so the test gives the load a
// deadline and reports a hang instead of timing out the whole run.
func TestLoadDoesNotHangOnAFileSwappedForAFifoAfterTheStat(t *testing.T) {
	p := filepath.Join(t.TempDir(), "scores.toml")
	if err := os.WriteFile(p, []byte("schema = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	l := newLoader()
	l.beforeOpen = func() {
		if err := os.Remove(p); err != nil {
			t.Error(err)
		}
		if err := syscall.Mkfifo(p, 0o600); err != nil {
			t.Error(err)
		}
	}
	done := make(chan Result, 1)
	go func() { done <- l.load(p, nil) }()
	select {
	case r := <-done:
		if r.Usable || r.Info.Problem != problemNotRegular || l.reads != 0 {
			t.Errorf("Usable %v, Problem %q, reads %d", r.Usable, r.Info.Problem, l.reads)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("load blocked opening a named pipe swapped in after the stat")
	}
}
