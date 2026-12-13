package tokenfile

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeClock is a settable clock safe for concurrent reads.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type logs struct {
	mu    sync.Mutex
	lines []string
}

func (l *logs) add(s string) {
	l.mu.Lock()
	l.lines = append(l.lines, s)
	l.mu.Unlock()
}
func (l *logs) all() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

func newReloader(t *testing.T, defFile, dir string) (*Reloader, *fakeClock, *logs) {
	t.Helper()
	clk := &fakeClock{t: time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)}
	lg := &logs{}
	r, err := NewReloader(defFile, dir, Options{Now: clk.Now, Logf: lg.add})
	if err != nil {
		t.Fatal(err)
	}
	return r, clk, lg
}

// replace writes a file the way the CLI will: temp then rename.
func replace(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	tmp := filepath.Join(filepath.Dir(path), ".tmp-"+filepath.Base(path))
	writeFile(t, tmp, content, mode)
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

func has(s *Store, token string) (Entry, bool) { return s.Match(token) }

// TestReloaderTick checks a change is invisible before one rate-limit tick
// and seen after it.
func TestReloaderTick(t *testing.T) {
	defFile, dir := fixture(t)
	r, clk, _ := newReloader(t, defFile, dir)
	writeFile(t, filepath.Join(dir, "a"), tok("a"), 0o600)
	clk.Advance(500 * time.Millisecond)
	if _, ok := has(r.Current(), tok("a")); ok {
		t.Fatal("seen before the tick")
	}
	clk.Advance(500 * time.Millisecond)
	if _, ok := has(r.Current(), tok("a")); !ok {
		t.Fatal("not seen after the tick")
	}
}

// TestReloaderSameSizeRename checks a same-size rewrite by rename is seen
// (the inode changes even when size and mtime tick do not).
func TestReloaderSameSizeRename(t *testing.T) {
	defFile, dir := fixture(t)
	writeFile(t, filepath.Join(dir, "a"), tok("a"), 0o600)
	r, clk, _ := newReloader(t, defFile, dir)
	if _, ok := has(r.Current(), tok("a")); !ok {
		t.Fatal("setup")
	}
	// Keep size and both mtimes equal, so only the inode tells the files apart.
	p := filepath.Join(dir, "a")
	fi, _ := os.Stat(p)
	di, _ := os.Stat(dir)
	replace(t, p, tok("b"), 0o600)
	if err := os.Chtimes(p, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(dir, di.ModTime(), di.ModTime()); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Second)
	s := r.Current()
	if _, ok := has(s, tok("a")); ok {
		t.Error("old value still valid")
	}
	if _, ok := has(s, tok("b")); !ok {
		t.Error("new value not seen")
	}
}

// TestReloaderDirectoryCreatedLater checks an absent directory is the normal
// state (no log, default only) and one created later is picked up.
func TestReloaderDirectoryCreatedLater(t *testing.T) {
	defFile, dir := fixture(t)
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	r, clk, lg := newReloader(t, defFile, dir)
	if n := len(r.Current().Entries()); n != 1 || lg.all() != "" {
		t.Fatalf("entries %d log %q", n, lg.all())
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "a"), tok("a"), 0o600)
	clk.Advance(time.Second)
	if _, ok := has(r.Current(), tok("a")); !ok {
		t.Fatal("created directory not seen")
	}
}

// TestReloaderFullRebuildBackstop checks an unchanged signature still
// rebuilds after the backstop interval, and not before.
func TestReloaderFullRebuildBackstop(t *testing.T) {
	defFile, dir := fixture(t)
	r, clk, _ := newReloader(t, defFile, dir)
	base := r.Rebuilds()
	for i := 0; i < 29; i++ {
		clk.Advance(time.Second)
		r.Current()
	}
	if r.Rebuilds() != base {
		t.Fatalf("rebuilt without a change: %d", r.Rebuilds()-base)
	}
	clk.Advance(2 * time.Second)
	r.Current()
	if r.Rebuilds() != base+1 {
		t.Fatalf("no backstop rebuild: %d", r.Rebuilds()-base)
	}
}

// TestReloaderRevokeThenCorruptIndex checks a revoked token stays invalid and
// every named grant is restrictive when the index then goes bad.
func TestReloaderRevokeThenCorruptIndex(t *testing.T) {
	defFile, dir := fixture(t)
	writeFile(t, filepath.Join(dir, "a"), tok("a"), 0o600)
	writeFile(t, filepath.Join(dir, "b"), tok("b"), 0o600)
	writeIndex(t, dir, indexFor("a", tok("a"), true, true)+indexFor("b", tok("b"), true, true))
	r, clk, lg := newReloader(t, defFile, dir)
	if e, _ := has(r.Current(), tok("b")); !e.Admin {
		t.Fatal("setup grants")
	}
	// Revoke a: index entry first, then the file; then the index is corrupted.
	writeIndex(t, dir, indexFor("b", tok("b"), true, true))
	if err := os.Remove(filepath.Join(dir, "a")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, IndexName), "version = 1\n[[token\n", 0o600)
	clk.Advance(time.Second)
	s := r.Current()
	if _, ok := has(s, tok("a")); ok {
		t.Error("revoked token valid")
	}
	e, ok := has(s, tok("b"))
	if !ok || e.HeaderMode || e.Admin {
		t.Errorf("b: %+v ok=%v", e, ok)
	}
	if d, _ := has(s, tok("d")); !d.Admin {
		t.Error("default lost grants")
	}
	if !strings.Contains(lg.all(), "malformed") || strings.Contains(lg.all(), tok("b")) {
		t.Errorf("log: %q", lg.all())
	}
}

// TestReloaderRevokeThenUnreadableDirectory checks a directory-level error
// keeps the last good tokens, grants restrictive, for 60 s from the first
// failed pass, then falls to the default only; recovery restores all.
func TestReloaderRevokeThenUnreadableDirectory(t *testing.T) {
	defFile, dir := fixture(t)
	writeFile(t, filepath.Join(dir, "a"), tok("a"), 0o600)
	writeIndex(t, dir, indexFor("a", tok("a"), true, true))
	r, clk, lg := newReloader(t, defFile, dir)
	if e, _ := has(r.Current(), tok("a")); !e.Admin {
		t.Fatal("setup")
	}
	// The directory becomes unlistable: swap it for a regular file.
	moved := dir + ".moved"
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "x", 0o600)

	clk.Advance(time.Second)
	s := r.Current()
	if e, ok := has(s, tok("a")); !ok || e.Admin || e.HeaderMode {
		t.Fatalf("grace: %+v ok=%v", e, ok)
	}
	if s.Degraded() == "" {
		t.Error("not degraded")
	}
	for i := 0; i < 50; i++ { // 51 s since the first failure
		clk.Advance(time.Second)
		if _, ok := has(r.Current(), tok("a")); !ok {
			t.Fatalf("dropped early at +%ds", i+1)
		}
	}
	clk.Advance(10 * time.Second) // 61 s
	s = r.Current()
	if _, ok := has(s, tok("a")); ok {
		t.Fatal("still valid after the grace")
	}
	if e, ok := has(s, tok("d")); !ok || !e.Admin {
		t.Fatal("default lost")
	}
	if !strings.Contains(lg.all(), "default token only") {
		t.Errorf("log: %q", lg.all())
	}
	// Recovery.
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(moved, dir); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Second)
	s = r.Current()
	if e, ok := has(s, tok("a")); !ok || !e.Admin || s.Degraded() != "" {
		t.Fatalf("recovery: %+v ok=%v %q", e, ok, s.Degraded())
	}
}

// TestReloaderStartupDirectoryError checks a directory error with no
// snapshot yet is the default only at once.
func TestReloaderStartupDirectoryError(t *testing.T) {
	defFile, dir := fixture(t)
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "x", 0o600)
	r, _, lg := newReloader(t, defFile, dir)
	s := r.Current()
	if len(s.Entries()) != 1 || s.Degraded() == "" || lg.all() == "" {
		t.Fatalf("%v %q %q", s.Entries(), s.Degraded(), lg.all())
	}
}

// TestReloaderLogsOncePerStateChange checks a standing condition logs once,
// not once per pass, and never a token value.
func TestReloaderLogsOncePerStateChange(t *testing.T) {
	defFile, dir := fixture(t)
	writeFile(t, filepath.Join(dir, "short"), "tooshort", 0o600)
	writeIndex(t, dir, indexFor("ghost", tok("g"), true, true))
	r, clk, lg := newReloader(t, defFile, dir)
	first := lg.all()
	if !strings.Contains(first, "short") || !strings.Contains(first, "ghost") {
		t.Fatalf("log: %q", first)
	}
	for i := 0; i < 40; i++ {
		clk.Advance(time.Second)
		r.Current()
	}
	if lg.all() != first {
		t.Errorf("relogged: %q", lg.all())
	}
	if strings.Contains(lg.all(), "tooshort") || strings.Contains(lg.all(), tok("g")) {
		t.Error("log leaks a value")
	}
}

// TestReloaderDefaultFailureKeepsLast checks a broken default file on reload
// keeps the last snapshot for the grace, then only the default entry as last
// loaded: named tokens go, but a single-token host is never locked out (the
// server holds its token in memory today).
func TestReloaderDefaultFailureKeepsLast(t *testing.T) {
	defFile, dir := fixture(t)
	writeFile(t, filepath.Join(dir, "a"), tok("a"), 0o600)
	r, clk, _ := newReloader(t, defFile, dir)
	if err := os.Chmod(defFile, 0o644); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Second)
	s := r.Current()
	if _, ok := has(s, tok("a")); !ok {
		t.Fatal("snapshot dropped within the grace")
	}
	if e, _ := has(s, tok("a")); e.HeaderMode || e.Admin {
		t.Error("named grants not restrictive")
	}
	clk.Advance(DefaultDirErrGrace + time.Second)
	s = r.Current()
	if _, ok := has(s, tok("a")); ok {
		t.Error("named token valid past the grace")
	}
	if len(s.Entries()) != 1 || s.Entries()[0].Name != DefaultName {
		t.Errorf("want only the default entry, got %d entries", len(s.Entries()))
	}
	if _, ok := has(s, tok("d")); !ok {
		t.Error("default token dropped after the grace")
	}
	if err := os.Chmod(defFile, 0o600); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Second)
	if _, ok := has(r.Current(), tok("a")); !ok {
		t.Error("not recovered")
	}
}

// TestReloaderRevokeWhileDefaultBroken checks a revoke made while the default
// file is broken does not outlive the grace.
func TestReloaderRevokeWhileDefaultBroken(t *testing.T) {
	defFile, dir := fixture(t)
	writeFile(t, filepath.Join(dir, "a"), tok("a"), 0o600)
	r, clk, _ := newReloader(t, defFile, dir)
	if err := os.Remove(filepath.Join(dir, "a")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(defFile, 0o644); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Second)
	r.Current() // the grace starts at the first failed pass
	clk.Advance(DefaultDirErrGrace + time.Second)
	if _, ok := has(r.Current(), tok("a")); ok {
		t.Fatal("revoked token still valid")
	}
}

// TestReloaderClockStepBack checks a backward wall-clock step does not stall
// reloads.
func TestReloaderClockStepBack(t *testing.T) {
	defFile, dir := fixture(t)
	writeFile(t, filepath.Join(dir, "a"), tok("a"), 0o600)
	r, clk, _ := newReloader(t, defFile, dir)
	clk.Advance(-time.Hour)
	replace(t, filepath.Join(dir, "a"), tok("b"), 0o600)
	clk.Advance(30 * time.Minute)
	s := r.Current()
	if _, ok := has(s, tok("a")); ok {
		t.Error("old value still valid after a clock step back")
	}
	if _, ok := has(s, tok("b")); !ok {
		t.Error("new value not seen after a clock step back")
	}
}

// TestReloaderSymlinkedDefault checks retargeting a symlinked default file is
// seen within ReloadEvery, not only by the backstop.
func TestReloaderSymlinkedDefault(t *testing.T) {
	defFile, dir := fixture(t)
	d := t.TempDir()
	t1, t2 := filepath.Join(d, "t1"), filepath.Join(d, "t2")
	writeFile(t, t1, tok("one"), 0o600)
	writeFile(t, t2, tok("two"), 0o600)
	link := filepath.Join(d, "link")
	if err := os.Symlink(t1, link); err != nil {
		t.Fatal(err)
	}
	_ = defFile
	r, clk, _ := newReloader(t, link, dir)
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t2, link); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Second)
	if _, ok := has(r.Current(), tok("two")); !ok {
		t.Fatal("retargeted default not seen")
	}
}

// TestReloaderNewFailsWithoutDefault checks startup needs a good default.
func TestReloaderNewFailsWithoutDefault(t *testing.T) {
	_, dir := fixture(t)
	if _, err := NewReloader(filepath.Join(t.TempDir(), "none"), dir, Options{}); err == nil {
		t.Fatal("want error")
	}
}

// TestReloaderConcurrentOneRebuildPerPass checks many goroutines calling
// Current() during a rewrite produce exactly one rebuild for the pass; run
// under -race.
func TestReloaderConcurrentOneRebuildPerPass(t *testing.T) {
	defFile, dir := fixture(t)
	writeFile(t, filepath.Join(dir, "a"), tok("a"), 0o600)
	r, clk, _ := newReloader(t, defFile, dir)
	base := r.Rebuilds()
	replace(t, filepath.Join(dir, "a"), tok("b"), 0o600)
	clk.Advance(time.Second)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for j := 0; j < 50; j++ {
				if r.Current() == nil {
					t.Error("nil store")
				}
			}
		}()
	}
	close(start)
	wg.Wait()
	if got := r.Rebuilds() - base; got != 1 {
		t.Fatalf("%d rebuilds for one pass", got)
	}
	if _, ok := has(r.Current(), tok("b")); !ok {
		t.Fatal("rewrite not seen")
	}
}

// TestReloaderDirFailAndDefaultBadKeepsDefault checks that when the token
// directory cannot be read and the default file is bad too, the grace expiry
// keeps the last loaded default entry instead of leaving a store that accepts
// nothing and locks the host out.
func TestReloaderDirFailAndDefaultBadKeepsDefault(t *testing.T) {
	defFile, dir := fixture(t)
	r, clk, _ := newReloader(t, defFile, dir)
	if _, ok := has(r.Current(), tok("d")); !ok {
		t.Fatal("setup: default not served")
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if err := os.Chmod(dir, 0o000); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadDir(dir); err == nil {
		t.Skip("directory still readable (running as root?)")
	}
	writeFile(t, defFile, "", 0o600)
	clk.Advance(time.Second)
	r.Current()
	clk.Advance(10 * time.Minute)
	if _, ok := has(r.Current(), tok("d")); !ok {
		t.Error("default token lost after grace with unreadable dir and bad default file")
	}
}
