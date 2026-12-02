package modelsetup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
)

const (
	scanOld      = "SENTINEL-old-token-4c1e7"
	scanModels   = plHome + "/.pi/agent/models.json"
	scanSlots    = plConfigHome + "/agent-wt/slot-profiles.toml"
	scanCfg      = plConfigHome + "/agent-wt/config.toml"
	scanRemote   = plConfigHome + "/agent-wt/remote-model-server.token"
	scanOrphan   = plConfigHome + "/agent-wt/model-server.token"
	scanClaude   = plHome + "/.claude/projects"
	scanPiSess   = plHome + "/.pi/agent/sessions"
	scanOldToken = plLocalTok
)

func scanState() ServiceState {
	st := baseServiceState()
	st.Token.Path = scanOldToken
	return st
}

func scanCalls(f *fakeEnv, prefix string) []string {
	var out []string
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			out = append(out, strings.TrimPrefix(c, prefix))
		}
	}
	return out
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// TestScanStaleNamesOnlyAndSkipsTheTokenFile plants the old token in two of
// the fixed files and checks that the report names exactly those paths in
// list order, never lists the server's own token file, and holds no byte of
// the token. It matters because the report is printed where logs capture it.
func TestScanStaleNamesOnlyAndSkipsTheTokenFile(t *testing.T) {
	f := newFakeEnv(t)
	f.putScan(scanModels, `{"apiKey":"`+scanOld+`"}`, ScanRead)
	f.putScan(scanSlots, "key = '"+scanOld+"'", ScanRead)
	f.putScan(scanCfg, "nothing", ScanRead)
	f.putScan(scanOldToken, scanOld, ScanRead)

	r := ScanStale(context.Background(), f.Env(), scanState(), scanOld, ScanOptions{})
	if want := []string{scanModels, scanSlots}; !reflect.DeepEqual(r.Holding, want) {
		t.Errorf("Holding = %v, want %v", r.Holding, want)
	}
	if contains(r.Checked, scanOldToken) || contains(scanCalls(f, "Scan.ReadCapped "), scanOldToken) {
		t.Errorf("the server's token file was scanned: %v", r.Checked)
	}
	if out := fmt.Sprintf("%+v %#v", r, r); strings.Contains(out, scanOld) {
		t.Errorf("the report holds the token: %s", out)
	}
	if len(r.Reminders) != 2 {
		t.Errorf("Reminders = %v", r.Reminders)
	}
}

// TestScanStaleEmptyTokenMatchesNothing checks that an empty token (no old
// token known) finds no holder in files that hold anything. It matters
// because bytes.Contains with an empty needle is always true.
func TestScanStaleEmptyTokenMatchesNothing(t *testing.T) {
	f := newFakeEnv(t)
	f.putScan(scanModels, "anything", ScanRead)
	f.putScan(scanSlots, "", ScanRead)
	r := ScanStale(context.Background(), f.Env(), scanState(), "", ScanOptions{Transcripts: true})
	if len(r.Holding) != 0 {
		t.Errorf("Holding = %v, want none", r.Holding)
	}
}

// TestScanStaleOversizeIsPartialAndSkipped checks that a file over the cap
// is Skipped and still Holding when the token is in the bytes that were
// read. It matters because a partial read can prove a copy but never clear
// a file.
func TestScanStaleOversizeIsPartialAndSkipped(t *testing.T) {
	f := newFakeEnv(t)
	f.putScan(scanModels, scanOld+" and more", ScanSkipped)
	f.putScan(scanSlots, "no token in the first bytes", ScanSkipped)
	r := ScanStale(context.Background(), f.Env(), scanState(), scanOld, ScanOptions{})
	if !reflect.DeepEqual(r.Holding, []string{scanModels}) {
		t.Errorf("Holding = %v", r.Holding)
	}
	if !reflect.DeepEqual(r.Skipped, []string{scanModels, scanSlots}) {
		t.Errorf("Skipped = %v", r.Skipped)
	}
}

// TestScanStaleTranscriptsOnlyWhenAsked checks the transcript roots are
// looked at only with Transcripts, that the files there are read, and that a
// directory with thousands of them is read to the end: only the time bound
// stops the walk, never a file count. It matters because transcripts can be
// huge, and a lexical walk capped at a few thousand files would silently
// leave most of a real ~/.claude/projects — the place a leaked token sits —
// unread behind a "no known file holds it" line.
func TestScanStaleTranscriptsOnlyWhenAsked(t *testing.T) {
	f := newFakeEnv(t)
	f.putScan(scanClaude+"/p/a.jsonl", "x "+scanOld, ScanRead)
	f.putScan(scanClaude+"/p/b.jsonl", "clean", ScanRead)

	r := ScanStale(context.Background(), f.Env(), scanState(), scanOld, ScanOptions{})
	if contains(r.Checked, scanClaude) || len(r.Holding) != 0 || f.called("Scan.Walk") {
		t.Errorf("transcripts scanned without being asked: %+v", r)
	}

	r = ScanStale(context.Background(), f.Env(), scanState(), scanOld, ScanOptions{Transcripts: true})
	if !contains(r.Checked, scanClaude) || !contains(r.Checked, scanPiSess) {
		t.Errorf("Checked = %v", r.Checked)
	}
	if !reflect.DeepEqual(r.Holding, []string{scanClaude + "/p/a.jsonl"}) {
		t.Errorf("Holding = %v", r.Holding)
	}

	g := newFakeEnv(t)
	const many = 2500 // beyond the file cap earlier builds stopped at
	for i := 0; i < many; i++ {
		g.putScan(fmt.Sprintf("%s/s/%05d.jsonl", scanClaude, i), "clean", ScanRead)
	}
	g.putScan(scanClaude+"/z/last.jsonl", "the token is "+scanOld, ScanRead)
	r = ScanStale(context.Background(), g.Env(), scanState(), scanOld, ScanOptions{Transcripts: true})
	if n := len(scanCalls(g, "Scan.ReadCapped "+scanClaude)); n != many+1 {
		t.Errorf("read %d transcript files, want all %d", n, many+1)
	}
	if !contains(r.Holding, scanClaude+"/z/last.jsonl") {
		t.Errorf("Holding = %v, want the file that sorts last too", r.Holding)
	}
	for _, s := range r.Skipped {
		if strings.HasPrefix(s, scanClaude+":") {
			t.Errorf("Skipped = %v, want no bound line for a fully read root", r.Skipped)
		}
	}
}

// TestScanStaleCancelledContextStopsTheTranscriptWalk checks a cancelled
// context skips both transcript roots (one line each, no Holding from
// them) while the cheap fixed-list files are still read. It matters because
// Ctrl-C must end the slow part without hiding the quick answer.
func TestScanStaleCancelledContextStopsTheTranscriptWalk(t *testing.T) {
	f := newFakeEnv(t)
	f.putScan(scanModels, scanOld, ScanRead)
	f.putScan(scanClaude+"/a.jsonl", scanOld, ScanRead)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := ScanStale(ctx, f.Env(), scanState(), scanOld, ScanOptions{Transcripts: true})
	if !reflect.DeepEqual(r.Holding, []string{scanModels}) {
		t.Errorf("Holding = %v", r.Holding)
	}
	var roots int
	for _, s := range r.Skipped {
		if strings.HasPrefix(s, scanClaude+":") || strings.HasPrefix(s, scanPiSess+":") {
			roots++
		}
	}
	if roots != 2 {
		t.Errorf("Skipped = %v, want one line per transcript root", r.Skipped)
	}
	if f.called("Scan.Walk") {
		t.Error("a transcript root was walked after cancel")
	}
}

// TestScanStaleTranscriptBudgetStopsTheWalk shrinks the time budget to a
// nanosecond and checks the walk stops at the first file with one line
// naming the root and the time bound. It matters because a slow disk must
// not hold the command up.
func TestScanStaleTranscriptBudgetStopsTheWalk(t *testing.T) {
	old := ScanTranscriptBudget
	ScanTranscriptBudget = time.Nanosecond
	t.Cleanup(func() { ScanTranscriptBudget = old })

	f := newFakeEnv(t)
	for i := 0; i < 50; i++ {
		f.putScan(fmt.Sprintf("%s/s/%03d.jsonl", scanClaude, i), scanOld, ScanRead)
	}
	time.Sleep(2 * time.Millisecond)
	r := ScanStale(context.Background(), f.Env(), scanState(), scanOld, ScanOptions{Transcripts: true})
	if n := len(scanCalls(f, "Scan.ReadCapped "+scanClaude)); n != 0 {
		t.Errorf("read %d transcript files after the budget ran out", n)
	}
	if len(r.Holding) != 0 {
		t.Errorf("Holding = %v", r.Holding)
	}
	found := false
	for _, s := range r.Skipped {
		if strings.HasPrefix(s, scanClaude+":") && strings.Contains(s, "time bound") {
			found = true
		}
	}
	if !found {
		t.Errorf("Skipped = %v, want a line naming the root and the time bound", r.Skipped)
	}
}

// TestScanStaleReadsTheModelServerTokenFileWhenItDiffers checks the
// [model-server] token_file is scanned when it is another path than the
// server's token file, and not when it is the same. It matters because a
// client config can point at a copy.
func TestScanStaleReadsTheModelServerTokenFileWhenItDiffers(t *testing.T) {
	f := newFakeEnv(t)
	other := plHome + "/elsewhere.token"
	f.configFile.Table = &config.ModelServerState{TokenFile: other}
	f.putScan(other, scanOld, ScanRead)
	r := ScanStale(context.Background(), f.Env(), scanState(), scanOld, ScanOptions{})
	if !contains(r.Checked, other) || !contains(r.Holding, other) {
		t.Errorf("Checked = %v, Holding = %v", r.Checked, r.Holding)
	}

	g := newFakeEnv(t)
	g.configFile.Table = &config.ModelServerState{TokenFile: scanOldToken}
	r = ScanStale(context.Background(), g.Env(), scanState(), scanOld, ScanOptions{})
	if contains(r.Checked, scanOldToken) {
		t.Errorf("the same path was checked: %v", r.Checked)
	}
}

// TestScanStaleSkipOptionAndOrphan checks Skip leaves a path out of Checked
// and that the orphan file sets Orphan without being read. It matters
// because token status lists its own files and the orphan is a token file.
func TestScanStaleSkipOptionAndOrphan(t *testing.T) {
	f := newFakeEnv(t)
	f.putFile(scanOrphan, scanOld, 0o600)
	r := ScanStale(context.Background(), f.Env(), scanState(), scanOld, ScanOptions{Skip: []string{scanRemote}})
	if contains(r.Checked, scanRemote) || !contains(r.Checked, scanModels) {
		t.Errorf("Checked = %v", r.Checked)
	}
	if r.Orphan != scanOrphan {
		t.Errorf("Orphan = %q", r.Orphan)
	}
	if contains(scanCalls(f, "Scan.ReadCapped "), scanOrphan) || contains(r.Holding, scanOrphan) {
		t.Error("the orphan file was read")
	}
}

// TestScanStaleWithoutAScanSeamReportsEverythingSkipped checks a nil Env.Scan
// reads nothing and reports each location as not available. It matters
// because an Env built by hand must never read a user's files by accident.
func TestScanStaleWithoutAScanSeamReportsEverythingSkipped(t *testing.T) {
	f := newFakeEnv(t)
	env := f.Env()
	env.Scan = nil
	r := ScanStale(context.Background(), env, scanState(), scanOld, ScanOptions{Transcripts: true})
	if len(r.Skipped) != len(r.Checked) || len(r.Checked) == 0 {
		t.Fatalf("Skipped = %v, Checked = %v", r.Skipped, r.Checked)
	}
	for _, s := range r.Skipped {
		if !strings.Contains(s, "scan not available") {
			t.Errorf("Skipped line %q", s)
		}
	}
	if len(r.Holding) != 0 {
		t.Errorf("Holding = %v", r.Holding)
	}
}

// TestScanStaleSlotProfilesPathMatchesTheProfilesPackage checks the scan's
// slot-profiles path is the one the profiles package writes. It matters
// because a drift would leave the file unscanned without any failure.
func TestScanStaleSlotProfilesPathMatchesTheProfilesPackage(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	st := scanState()
	st.Home = home
	st.ConfigHome = filepath.Join(home, ".config")
	f := newFakeEnv(t)
	r := ScanStale(context.Background(), f.Env(), st, scanOld, ScanOptions{})
	if want := profiles.SlotPath(); !contains(r.Checked, want) {
		t.Errorf("Checked = %v, want it to hold %s", r.Checked, want)
	}
}

// TestOsScanRefusesFifoDeviceAndSymlinkToOne runs the real osScan on a temp
// directory: a FIFO and a link to it fail without blocking, an oversize file
// returns exactly max bytes as skipped (and its last max bytes from
// ReadTail), a missing path is absent and a directory fails. It matters
// because a user's config home may hold a FIFO.
func TestOsScanRefusesFifoDeviceAndSymlinkToOne(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(fifo, link); err != nil {
		t.Fatal(err)
	}
	big := filepath.Join(dir, "big")
	if err := os.WriteFile(big, []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	reg := filepath.Join(dir, "reg")
	if err := os.WriteFile(reg, []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	regLink := filepath.Join(dir, "reglink")
	if err := os.Symlink(reg, regLink); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		s := osScan{}
		for _, p := range []string{fifo, link, dir} {
			if _, st, err := s.ReadCapped(p, 100); st != ScanFailed || err == nil {
				t.Errorf("ReadCapped(%s) = %v, %v; want ScanFailed", filepath.Base(p), st, err)
			}
		}
		if d, st, _ := s.ReadCapped(big, 4); st != ScanSkipped || string(d) != "0123" {
			t.Errorf("oversize = %q, %v", d, st)
		}
		if d, err := s.ReadTail(big, 4); err != nil || string(d) != "6789" {
			t.Errorf("ReadTail(big) = %q, %v, want the last 4 bytes", d, err)
		}
		if d, err := s.ReadTail(reg, 100); err != nil || string(d) != "abc" {
			t.Errorf("ReadTail(short) = %q, %v, want the whole file", d, err)
		}
		for _, p := range []string{fifo, link, dir, filepath.Join(dir, "missing")} {
			if _, err := s.ReadTail(p, 4); err == nil {
				t.Errorf("ReadTail(%s) did not fail", filepath.Base(p))
			}
		}
		if d, st, _ := s.ReadCapped(reg, 100); st != ScanRead || string(d) != "abc" {
			t.Errorf("regular = %q, %v", d, st)
		}
		if d, st, _ := s.ReadCapped(regLink, 100); st != ScanRead || string(d) != "abc" {
			t.Errorf("link to a regular file = %q, %v", d, st)
		}
		if _, st, _ := s.ReadCapped(filepath.Join(dir, "missing"), 100); st != ScanAbsent {
			t.Errorf("missing = %v", st)
		}
		if _, st, _ := s.ReadCapped(filepath.Join(dir, "dangling-none"), 100); st != ScanAbsent {
			t.Errorf("missing = %v", st)
		}
		// Walk visits regular files only: not the FIFO, not either link.
		var seen []string
		if err := s.Walk(context.Background(), dir, func(p string) error { seen = append(seen, filepath.Base(p)); return nil }); err != nil {
			t.Errorf("Walk: %v", err)
		}
		if !contains(seen, "big") || !contains(seen, "reg") || contains(seen, "fifo") || contains(seen, "link") || contains(seen, "reglink") {
			t.Errorf("Walk visited %v", seen)
		}
		if err := s.Walk(context.Background(), filepath.Join(dir, "none"), func(string) error { t.Error("visited"); return nil }); err != nil {
			t.Errorf("Walk of a missing root: %v", err)
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("osScan blocked on a FIFO")
	}
}

// TestRealScanRefusesUnderTest checks realScan reads nothing in a test
// binary. It matters because DefaultEnv sets it and a test that forgot to
// swap the seam must not read the developer's agent files.
func TestRealScanRefusesUnderTest(t *testing.T) {
	if _, _, err := (realScan{}).ReadCapped("/etc/hosts", 10); err == nil {
		t.Error("ReadCapped did not refuse")
	}
	if _, err := (realScan{}).ReadTail("/etc/hosts", 10); err == nil {
		t.Error("ReadTail did not refuse")
	}
	if err := (realScan{}).Walk(context.Background(), t.TempDir(), func(string) error { return nil }); err == nil {
		t.Error("Walk did not refuse")
	}
}

// TestScanStaleOrphanIgnoresTheScanSeamAndTheTokenFile checks that Orphan is
// set from the file system seam even with no scan seam, and is not set when
// the orphan path is the server's own token file. It matters because the
// orphan is found by a look, never a read, and the live token file is never
// an orphan of itself.
func TestScanStaleOrphanIgnoresTheScanSeamAndTheTokenFile(t *testing.T) {
	f := newFakeEnv(t)
	f.putFile(scanOrphan, scanOld, 0o600)
	env := f.Env()
	env.Scan = nil
	r := ScanStale(context.Background(), env, scanState(), scanOld, ScanOptions{})
	if r.Orphan != scanOrphan {
		t.Errorf("Orphan = %q with no scan seam, want %q", r.Orphan, scanOrphan)
	}

	st := scanState()
	st.Token.Path = scanOrphan
	r = ScanStale(context.Background(), f.Env(), st, scanOld, ScanOptions{})
	if r.Orphan != "" {
		t.Errorf("Orphan = %q, but that is the server's own token file", r.Orphan)
	}
}

// TestOsScanWalkObservesTheDeadlineForDirectoryEntries pins that the walk
// checks its context for every entry, directories included: a tree holding no
// regular file at all still stops at once on a cancelled or expired context.
// It matters because the stale scan runs detached after a Ctrl-C, and without
// this check a huge directory-only subtree would keep the command in the walk
// past its advertised time bound, with a second Ctrl-C killing the report.
func TestOsScanWalkObservesTheDeadlineForDirectoryEntries(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "a", "b", "c", "d")
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	// No regular file exists, so only the per-entry check can stop this.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	err := (osScan{}).Walk(cancelled, root, func(string) error {
		t.Error("visited a file in a directory-only tree")
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Walk with a cancelled ctx = %v, want context.Canceled", err)
	}
	expired, stop := context.WithTimeout(context.Background(), time.Nanosecond)
	defer stop()
	time.Sleep(2 * time.Millisecond)
	err = (osScan{}).Walk(expired, root, func(string) error { return nil })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Walk with an expired deadline = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("the walks took %s, want them stopped by the context", elapsed)
	}
}

// TestScanStaleDirectoryOnlyTranscriptsHitTheTimeBound runs ScanStale with the
// real osScan over a transcript root that holds only directories, with a
// nanosecond budget. It pins that the root is reported as stopped after the
// time bound instead of the walk running on with no per-file callback to
// notice the deadline, and that the fixed list's answer is still reported.
func TestScanStaleDirectoryOnlyTranscriptsHitTheTimeBound(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".claude", "projects", "p", "q"), 0o700); err != nil {
		t.Fatal(err)
	}
	old := ScanTranscriptBudget
	ScanTranscriptBudget = time.Nanosecond
	t.Cleanup(func() { ScanTranscriptBudget = old })
	time.Sleep(2 * time.Millisecond)

	f := newFakeEnv(t)
	models := filepath.Join(home, ".pi", "agent", "models.json")
	f.putScan(models, scanOld, ScanRead)
	env := f.Env()
	// The fixed list stays on the fake (its paths are the fixture's); only
	// the walk is the real one, over the temp home's directory-only tree.
	env.Scan = fixedThenRealWalk{f: f}
	st := scanState()
	st.Home = home
	root := filepath.Join(home, ".claude", "projects")
	start := time.Now()
	r := ScanStale(context.Background(), env, st, scanOld, ScanOptions{Transcripts: true})
	if !contains(r.Holding, models) {
		t.Errorf("Holding = %v, want the fixed-list holder still named", r.Holding)
	}
	if !contains(r.Skipped, root+": stopped after the 1ns time bound") {
		t.Errorf("Skipped = %v, want %q", r.Skipped, root+": stopped after the 1ns time bound")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("the scan took %s, want it stopped at the time bound", elapsed)
	}
}

// fixedThenRealWalk answers ReadCapped from the fake and walks with the real
// osScan, so a test can exercise a real directory tree without giving the scan
// access to any real file's content.
type fixedThenRealWalk struct{ f *fakeEnv }

func (x fixedThenRealWalk) ReadCapped(p string, max int64) ([]byte, ScanStatus, error) {
	return fakeScan{x.f}.ReadCapped(p, max)
}
func (x fixedThenRealWalk) Walk(ctx context.Context, root string, visit func(string) error) error {
	x.f.rec("Scan.Walk %s", root)
	return osScan{}.Walk(ctx, root, visit)
}

// errWalkScan is a ScanFS whose Walk runs one fixed function.
type errWalkScan struct {
	fakeScan
	walk func(root string, visit func(string) error) error
}

func (x errWalkScan) Walk(_ context.Context, root string, visit func(string) error) error {
	return x.walk(root, visit)
}

// TestScanStaleOversizeTranscriptIsReadAtBothEnds pins that a transcript over
// the per-file cap is matched on its last bytes as well as its first, that a
// token only in the unread middle still leaves the file reported as partly
// read, and that oversize transcripts collapse into one summary line per root
// instead of a line each. It matters because a token pasted at the end of a
// long append-only session is exactly the copy a rotation must find.
func TestScanStaleOversizeTranscriptIsReadAtBothEnds(t *testing.T) {
	f := newFakeEnv(t)
	f.putScanEnds(scanClaude+"/p/a.jsonl", "head without it", "and at the end: "+scanOld)
	f.putScanEnds(scanClaude+"/p/b.jsonl", "clean head", "clean tail")
	f.putScan(scanClaude+"/p/c.jsonl", "clean", ScanRead)
	r := ScanStale(context.Background(), f.Env(), scanState(), scanOld, ScanOptions{Transcripts: true})
	if !reflect.DeepEqual(r.Holding, []string{scanClaude + "/p/a.jsonl"}) {
		t.Errorf("Holding = %v, want the transcript whose tail holds the token", r.Holding)
	}
	if !contains(scanCalls(f, "Scan.ReadTail "), scanClaude+"/p/b.jsonl") {
		t.Errorf("the second end was never read: %q", f.calls)
	}
	want := fmt.Sprintf("%s: %d transcripts over %d MiB were only partly read", scanClaude, 2, ScanMaxFileBytes>>20)
	if !contains(r.Skipped, want) {
		t.Errorf("Skipped = %v, want %q", r.Skipped, want)
	}
	for _, s := range r.Skipped {
		if s == scanClaude+"/p/a.jsonl" || s == scanClaude+"/p/b.jsonl" {
			t.Errorf("Skipped = %v, want one summary line, not one per oversize file", r.Skipped)
		}
	}
	if out := fmt.Sprintf("%+v", r); strings.Contains(out, scanOld) {
		t.Errorf("the report holds the token: %s", out)
	}
}

// TestScanStaleSkippedLineWording pins the Skipped lines the plan text
// formats around: the time bound, a cancel before and during the walk, a root
// that could not be walked and a missing scan seam. It matters because those
// lines are printed, and a script or the plan text may match them.
func TestScanStaleSkippedLineWording(t *testing.T) {
	has := func(t *testing.T, r StaleReport, want string) {
		t.Helper()
		if !contains(r.Skipped, want) {
			t.Errorf("Skipped = %q, want it to hold %q", r.Skipped, want)
		}
	}

	t.Run("time bound", func(t *testing.T) {
		old := ScanTranscriptBudget
		ScanTranscriptBudget = time.Nanosecond
		t.Cleanup(func() { ScanTranscriptBudget = old })
		f := newFakeEnv(t)
		f.putScan(scanClaude+"/a.jsonl", "clean", ScanRead)
		time.Sleep(2 * time.Millisecond)
		r := ScanStale(context.Background(), f.Env(), scanState(), scanOld, ScanOptions{Transcripts: true})
		has(t, r, scanClaude+": stopped after the 1ns time bound")
	})

	t.Run("cancelled before the walk", func(t *testing.T) {
		f := newFakeEnv(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		r := ScanStale(ctx, f.Env(), scanState(), scanOld, ScanOptions{Transcripts: true})
		has(t, r, scanClaude+": not scanned, the run was cancelled")
		has(t, r, scanPiSess+": not scanned, the run was cancelled")
	})

	t.Run("cancelled mid-walk", func(t *testing.T) {
		f := newFakeEnv(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		env := f.Env()
		env.Scan = errWalkScan{fakeScan{f}, func(root string, visit func(string) error) error {
			cancel()
			return visit(root + "/a.jsonl")
		}}
		r := ScanStale(ctx, env, scanState(), scanOld, ScanOptions{Transcripts: true})
		has(t, r, scanClaude+": stopped, the run was cancelled")
	})

	t.Run("not walkable", func(t *testing.T) {
		f := newFakeEnv(t)
		env := f.Env()
		env.Scan = errWalkScan{fakeScan{f}, func(string, func(string) error) error { return fmt.Errorf("boom") }}
		r := ScanStale(context.Background(), env, scanState(), scanOld, ScanOptions{Transcripts: true})
		has(t, r, scanClaude+": could not be walked")
	})

	t.Run("no scan seam", func(t *testing.T) {
		env := newFakeEnv(t).Env()
		env.Scan = nil
		r := ScanStale(context.Background(), env, scanState(), scanOld, ScanOptions{})
		has(t, r, scanModels+": scan not available")
	})
}

// TestScanStaleHoldersComeNewestFirst pins that the files reported as holding
// the old token keep the order the real walk visits them in, newest
// modification time first with the path breaking a tie, not path order. It
// matters because `token status --scan-transcripts` prints that list, and the
// docs say it is newest first, so a change that sorted it by path (or
// reordered it after the scan) would change what users see without a failing
// test.
func TestScanStaleHoldersComeNewestFirst(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	files := []struct {
		rel string
		age time.Duration
	}{
		{"a-old.jsonl", 30 * 24 * time.Hour},
		{"b-tie.jsonl", 2 * time.Hour},
		{"c-tie.jsonl", 2 * time.Hour},
		{"y-clean-newest.jsonl", 0},
		{"z-new.jsonl", time.Hour},
	}
	f := newFakeEnv(t)
	for _, fl := range files {
		p := filepath.Join(dir, fl.rel)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		mt := base.Add(-fl.age)
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
		body := "has " + scanOld
		if strings.Contains(fl.rel, "clean") {
			body = "clean"
		}
		f.putScan(scanClaude+"/"+fl.rel, body, ScanRead)
	}
	env := f.Env()
	env.Scan = errWalkScan{fakeScan{f}, func(root string, visit func(string) error) error {
		if root != scanClaude {
			return nil
		}
		// The real walk over real files, with each path mapped to the fake's.
		return (osScan{}).Walk(context.Background(), dir, func(p string) error {
			rel, _ := filepath.Rel(dir, p)
			return visit(scanClaude + "/" + rel)
		})
	}}
	r := ScanStale(context.Background(), env, scanState(), scanOld, ScanOptions{Transcripts: true})
	var got []string
	for _, p := range r.Holding {
		if strings.HasPrefix(p, scanClaude+"/") {
			got = append(got, strings.TrimPrefix(p, scanClaude+"/"))
		}
	}
	want := []string{"z-new.jsonl", "b-tie.jsonl", "c-tie.jsonl", "a-old.jsonl"}
	if !slices.Equal(got, want) {
		t.Errorf("Holding transcripts = %v, want newest first %v", got, want)
	}
}

// TestOsScanWalkVisitsTheNewestFilesFirst pins the walk's order (#798): every
// regular file under the root, newest modification time first across the
// whole tree (so a recent session in an old project directory comes before an
// old session in a newer one), the path breaking a tie. It matters because the
// transcript scan is bounded in time: a lexical walk could spend the whole
// budget on old sessions and never reach the recent one that holds the token.
func TestOsScanWalkVisitsTheNewestFilesFirst(t *testing.T) {
	root := t.TempDir()
	base := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	files := []struct {
		rel string
		age time.Duration
	}{
		{"a-old-project/1.jsonl", 30 * 24 * time.Hour},
		{"a-old-project/2-recent.jsonl", time.Hour},
		{"b-new-project/3.jsonl", 2 * time.Hour},
		{"b-new-project/sub/4-newest.jsonl", 0},
		{"c-top.jsonl", 10 * 24 * time.Hour},
		{"d-tie.jsonl", 2 * time.Hour},
	}
	for _, f := range files {
		p := filepath.Join(root, f.rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		mt := base.Add(-f.age)
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
	}
	// The old project's directory is the newest entry at the top, the new
	// project's the oldest: a per-directory order would read 1.jsonl early.
	for rel, mt := range map[string]time.Time{"a-old-project": base.Add(time.Hour), "b-new-project": base.Add(-40 * 24 * time.Hour)} {
		if err := os.Chtimes(filepath.Join(root, rel), mt, mt); err != nil {
			t.Fatal(err)
		}
	}
	var seen []string
	if err := (osScan{}).Walk(context.Background(), root, func(p string) error {
		rel, _ := filepath.Rel(root, p)
		seen = append(seen, rel)
		return nil
	}); err != nil {
		t.Fatalf("Walk: %v", err)
	}
	want := []string{
		"b-new-project/sub/4-newest.jsonl",
		"a-old-project/2-recent.jsonl",
		"b-new-project/3.jsonl",
		"d-tie.jsonl",
		"c-top.jsonl",
		"a-old-project/1.jsonl",
	}
	if !slices.Equal(seen, want) {
		t.Errorf("Walk order = %v, want %v", seen, want)
	}

	// A budget that runs out after the first file has still read the newest
	// one: the visit stands in for the deadline, so no sleep is needed.
	stopped, stop := context.WithCancel(context.Background())
	defer stop()
	seen = nil
	err := (osScan{}).Walk(stopped, root, func(p string) error {
		seen = append(seen, filepath.Base(p))
		stop()
		return nil
	})
	if !errors.Is(err, context.Canceled) || !slices.Equal(seen, []string{"4-newest.jsonl"}) {
		t.Errorf("Walk stopped after one file = %v, visited %v; want context.Canceled after 4-newest.jsonl only", err, seen)
	}
}
