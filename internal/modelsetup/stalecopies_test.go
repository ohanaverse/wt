package modelsetup

import (
	"context"
	"errors"
	"fmt"
	"maps"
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

// scanPastClock is a clock fixed well in the past: a walk deadline counted
// from it has passed before the walk starts.
func scanPastClock() time.Time { return time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC) }

// scanPastBudget is the options of a transcript scan that starts out of time:
// a nanosecond budget counted from scanPastClock.
func scanPastBudget() ScanOptions {
	return ScanOptions{Transcripts: true, Budget: time.Nanosecond, Now: scanPastClock}
}

// TestScanStaleTranscriptDeadlineComesFromTheOptions pins how the listing
// deadlines are made: the options' clock plus a share of their budget (with no
// budget given, ScanTranscriptBudget), half the budget for the listing of all
// roots, given out in turn, pi's sessions first, so pi's root may list until a
// quarter of the budget and ~/.claude/projects until half. It matters because
// the budget and the clock are the scan's per-call seams (#821), set by a test
// instead of a shrunk package variable and a sleep, because a listing that
// could take the whole budget would leave nothing to read (#819), and because
// the root listed second keeps whatever the first left of its share: pi's
// root is normally the small one, so the large Claude tree gets most of the
// half instead of a fixed quarter.
func TestScanStaleTranscriptDeadlineComesFromTheOptions(t *testing.T) {
	at := time.Date(2030, 5, 6, 7, 8, 9, 0, time.UTC)
	for _, tc := range []struct {
		name   string
		budget time.Duration
	}{
		{"default budget", 0},
		{"given budget", 8 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := tc.budget
			if b == 0 {
				b = ScanTranscriptBudget
			}
			want := []string{
				fmt.Sprintf("%s until %s", scanPiSess, at.Add(b/4)),
				fmt.Sprintf("%s until %s", scanClaude, at.Add(b/2)),
			}
			f := newFakeEnv(t)
			env := f.Env()
			var got []string
			env.Scan = listScan{fakeScan{f}, func(ctx context.Context, root string, done map[string]bool) ([]ScanFile, error) {
				d, _ := ctx.Deadline()
				got = append(got, fmt.Sprintf("%s until %s", root, d))
				return nil, nil
			}}
			ScanStale(context.Background(), env, scanState(), scanOld,
				ScanOptions{Transcripts: true, Budget: tc.budget, Now: func() time.Time { return at }})
			if !slices.Equal(got, want) {
				t.Errorf("listings = %v, want %v", got, want)
			}
		})
	}
}

// TestScanStaleCutListingIsResumedWhenTimeIsLeft pins that a root whose
// listing was cut at its share is listed again once the reads of what was
// listed are done, under the rest of the whole budget, and that the files the
// second listing adds are read, newest first, with no file read twice; when
// the second listing is cut too, the root's line counts every file either
// listing found. It matters because the listing's share is a floor for the
// reads, not a cap on the scan: a mid-sized Claude tree whose listing outran
// its share used to have the rest of it never read while the scan returned
// well inside the 20s bound, so it scanned less than the build before the
// share existed (#819).
func TestScanStaleCutListingIsResumedWhenTimeIsLeft(t *testing.T) {
	at := time.Date(2030, 5, 6, 7, 8, 9, 0, time.UTC)
	base := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	setup := func(t *testing.T) *fakeEnv {
		f := newFakeEnv(t)
		f.putScanAt(scanClaude+"/p/new.jsonl", "clean", base)
		f.putScanAt(scanClaude+"/p/mid.jsonl", "has "+scanOld, base.Add(-time.Hour))
		f.putScanAt(scanClaude+"/q/old.jsonl", "has "+scanOld, base.Add(-3*time.Hour))
		f.putScanAt(scanPiSess+"/s/pi.jsonl", "clean", base.Add(-2*time.Hour))
		return f
	}
	// list answers Claude's first listing with its newest file and the
	// deadline, and every later listing with what second answers.
	list := func(f *fakeEnv, deadlines *[]string, second func([]ScanFile) ([]ScanFile, error)) func(context.Context, string, map[string]bool) ([]ScanFile, error) {
		calls := 0
		return func(ctx context.Context, root string, done map[string]bool) ([]ScanFile, error) {
			d, _ := ctx.Deadline()
			*deadlines = append(*deadlines, fmt.Sprintf("%s until %s", root, d))
			files, err := fakeScan{f}.List(ctx, root, nil) // a listing that starts over each time
			if root != scanClaude {
				return files, err
			}
			calls++
			if calls == 1 {
				return []ScanFile{{Path: scanClaude + "/p/new.jsonl", Mod: base}}, context.DeadlineExceeded
			}
			return second(files)
		}
	}
	transcriptReads := func(f *fakeEnv) []string {
		var read []string
		for _, p := range scanCalls(f, "Scan.ReadCapped ") {
			if strings.HasPrefix(p, scanClaude) || strings.HasPrefix(p, scanPiSess) {
				read = append(read, p)
			}
		}
		return read
	}

	t.Run("second listing completes", func(t *testing.T) {
		f := setup(t)
		env := f.Env()
		var deadlines []string
		env.Scan = listScan{fakeScan{f}, list(f, &deadlines, func(all []ScanFile) ([]ScanFile, error) { return all, nil })}
		r := ScanStale(context.Background(), env, scanState(), scanOld,
			ScanOptions{Transcripts: true, Now: func() time.Time { return at }})
		wantRead := []string{
			scanClaude + "/p/new.jsonl", scanPiSess + "/s/pi.jsonl", // the first pass, newest first
			scanClaude + "/p/mid.jsonl", scanClaude + "/q/old.jsonl", // what the second listing added
		}
		if got := transcriptReads(f); !slices.Equal(got, wantRead) {
			t.Errorf("transcripts read in order %v, want %v", got, wantRead)
		}
		wantDeadlines := []string{
			fmt.Sprintf("%s until %s", scanPiSess, at.Add(ScanTranscriptBudget/4)),
			fmt.Sprintf("%s until %s", scanClaude, at.Add(ScanTranscriptBudget/2)),
			fmt.Sprintf("%s until %s", scanClaude, at.Add(ScanTranscriptBudget)),
		}
		if !slices.Equal(deadlines, wantDeadlines) {
			t.Errorf("listings = %v, want %v", deadlines, wantDeadlines)
		}
		if want := []string{scanClaude + "/p/mid.jsonl", scanClaude + "/q/old.jsonl"}; !slices.Equal(r.Holding, want) {
			t.Errorf("Holding = %v, want %v", r.Holding, want)
		}
		if len(r.Skipped) != 0 {
			t.Errorf("Skipped = %v, want none once the resumed listing read the root to its end", r.Skipped)
		}
	})

	t.Run("second listing cut too", func(t *testing.T) {
		f := setup(t)
		env := f.Env()
		var deadlines []string
		env.Scan = listScan{fakeScan{f}, list(f, &deadlines, func(all []ScanFile) ([]ScanFile, error) {
			var out []ScanFile // the newest directory only: p/, not q/
			for _, sf := range all {
				if strings.HasPrefix(sf.Path, scanClaude+"/p/") {
					out = append(out, sf)
				}
			}
			return out, context.DeadlineExceeded
		})}
		r := ScanStale(context.Background(), env, scanState(), scanOld,
			ScanOptions{Transcripts: true, Now: func() time.Time { return at }})
		if n := len(scanCalls(f, "Scan.ReadCapped "+scanClaude+"/p/new.jsonl")); n != 1 {
			t.Errorf("the file both listings found was read %d times, want once", n)
		}
		if want := []string{scanClaude + "/p/mid.jsonl"}; !slices.Equal(r.Holding, want) {
			t.Errorf("Holding = %v, want %v", r.Holding, want)
		}
		line := scanClaude + ": listing stopped at its share of the 20s time bound: 2 of the 2 files listed were read, files it did not list were not"
		if !slices.Equal(r.Skipped, []string{line}) {
			t.Errorf("Skipped = %v, want only %q", r.Skipped, line)
		}
	})
}

// cutAfterCtx is a context that answers context.DeadlineExceeded from Err
// once it has answered n times, so a test can cut a listing after a known
// number of entries without a clock or a sleep. Deadline and Done are the
// parent's.
type cutAfterCtx struct {
	context.Context
	left *int
}

func (c cutAfterCtx) Err() error {
	if *c.left <= 0 {
		return context.DeadlineExceeded
	}
	*c.left--
	return c.Context.Err()
}

// TestScanStaleResumedListingSkipsTheDirectoriesItFinished pins that the
// second listing of a root whose first listing was cut is handed the
// directories the first one listed to their end, lists only the directories
// not yet done, and that the files it adds are read once each, newest first,
// with no Skipped line when it reaches the end of the root. It matters
// because a second listing that started over walked the same newest
// directories again and, at a steady listing speed, only got past the first
// one's frontier when the time left outlasted the first listing: a Claude
// tree that lists in 14s and reads in 4s, fully read by the build before the
// listing share existed, had about 29% of it never read (#819).
func TestScanStaleResumedListingSkipsTheDirectoriesItFinished(t *testing.T) {
	base := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	f := newFakeEnv(t)
	f.putScanAt(scanClaude+"/p/a.jsonl", "clean", base)
	f.putScanAt(scanClaude+"/p/b.jsonl", "has "+scanOld, base.Add(-time.Hour))
	f.putScanAt(scanClaude+"/q/c.jsonl", "has "+scanOld, base.Add(-2*time.Hour))
	f.putScanAt(scanClaude+"/r/d.jsonl", "clean", base.Add(-3*time.Hour))
	f.putScanAt(scanPiSess+"/s/e.jsonl", "clean", base.Add(-30*time.Minute))
	env := f.Env()
	var handed [][]string // the finished directories each Claude listing was given
	var listed [][]string // what each Claude listing returned
	env.Scan = listScan{fakeScan{f}, func(ctx context.Context, root string, done map[string]bool) ([]ScanFile, error) {
		if root != scanClaude {
			return fakeScan{f}.List(ctx, root, done)
		}
		var dirs []string
		for d := range done {
			dirs = append(dirs, d)
		}
		slices.Sort(dirs)
		handed = append(handed, dirs)
		if len(handed) == 1 {
			left := 2 // the first listing is cut after p/'s two files
			ctx = cutAfterCtx{ctx, &left}
		}
		files, err := fakeScan{f}.List(ctx, root, done)
		var paths []string
		for _, sf := range files {
			paths = append(paths, sf.Path)
		}
		listed = append(listed, paths)
		return files, err
	}}
	r := ScanStale(context.Background(), env, scanState(), scanOld, ScanOptions{Transcripts: true})

	wantHanded := [][]string{nil, {scanClaude + "/p"}}
	if !reflect.DeepEqual(handed, wantHanded) {
		t.Errorf("finished directories handed to the listings = %q, want %q", handed, wantHanded)
	}
	wantListed := [][]string{
		{scanClaude + "/p/a.jsonl", scanClaude + "/p/b.jsonl"},
		{scanClaude + "/q/c.jsonl", scanClaude + "/r/d.jsonl"}, // only the directories not yet done
	}
	if !reflect.DeepEqual(listed, wantListed) {
		t.Errorf("Claude listings = %q, want %q", listed, wantListed)
	}
	var read []string
	for _, p := range scanCalls(f, "Scan.ReadCapped ") {
		if strings.HasPrefix(p, scanClaude) || strings.HasPrefix(p, scanPiSess) {
			read = append(read, p)
		}
	}
	wantRead := []string{
		scanClaude + "/p/a.jsonl", scanPiSess + "/s/e.jsonl", scanClaude + "/p/b.jsonl", // the first pass
		scanClaude + "/q/c.jsonl", scanClaude + "/r/d.jsonl", // what the resumed listing added
	}
	if !slices.Equal(read, wantRead) {
		t.Errorf("transcripts read in order %v, want %v", read, wantRead)
	}
	if want := []string{scanClaude + "/p/b.jsonl", scanClaude + "/q/c.jsonl"}; !slices.Equal(r.Holding, want) {
		t.Errorf("Holding = %v, want %v", r.Holding, want)
	}
	if len(r.Skipped) != 0 {
		t.Errorf("Skipped = %v, want none once the resumed listing reached the end of the root", r.Skipped)
	}
}

// TestScanStaleMergesBothTranscriptRootsNewestFirst pins that the two
// transcript roots are read as one list, newest modification time first
// across both, so pi's newest session is read before an older Claude one
// whatever root it sits in, and that a run stopped after the first read
// reports the root that still had unread files and not the one it finished.
// It matters because the roots used to be read one after the other: a large
// Claude tree could spend the whole budget before pi's newest sessions were
// read (#819).
func TestScanStaleMergesBothTranscriptRootsNewestFirst(t *testing.T) {
	base := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	setup := func(t *testing.T) *fakeEnv {
		f := newFakeEnv(t)
		f.putScanAt(scanClaude+"/p/old.jsonl", "has "+scanOld, base.Add(-3*time.Hour))
		f.putScanAt(scanClaude+"/p/mid.jsonl", "has "+scanOld, base.Add(-time.Hour))
		f.putScanAt(scanPiSess+"/s/newest.jsonl", "has "+scanOld, base)
		f.putScanAt(scanPiSess+"/s/older.jsonl", "clean", base.Add(-2*time.Hour))
		return f
	}

	f := setup(t)
	r := ScanStale(context.Background(), f.Env(), scanState(), scanOld, ScanOptions{Transcripts: true})
	var read []string
	for _, p := range scanCalls(f, "Scan.ReadCapped ") {
		if strings.HasPrefix(p, scanClaude) || strings.HasPrefix(p, scanPiSess) {
			read = append(read, p)
		}
	}
	wantRead := []string{scanPiSess + "/s/newest.jsonl", scanClaude + "/p/mid.jsonl", scanPiSess + "/s/older.jsonl", scanClaude + "/p/old.jsonl"}
	if !slices.Equal(read, wantRead) {
		t.Errorf("transcripts read in order %v, want %v", read, wantRead)
	}
	wantHold := []string{scanPiSess + "/s/newest.jsonl", scanClaude + "/p/mid.jsonl", scanClaude + "/p/old.jsonl"}
	if !slices.Equal(r.Holding, wantHold) {
		t.Errorf("Holding = %v, want %v", r.Holding, wantHold)
	}
	if len(r.Skipped) != 0 {
		t.Errorf("Skipped = %v, want none for two fully read roots", r.Skipped)
	}

	// Stopped after the first transcript read: pi's newest was read, and
	// both roots still had unread files, so both say so.
	g := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	env := g.Env()
	env.Scan = cancelAfterScan{fakeScan{g}, scanPiSess + "/s/newest.jsonl", cancel}
	r = ScanStale(ctx, env, scanState(), scanOld, ScanOptions{Transcripts: true})
	if !slices.Equal(r.Holding, []string{scanPiSess + "/s/newest.jsonl"}) {
		t.Errorf("Holding = %v, want pi's newest session read first", r.Holding)
	}
	for _, root := range []string{scanClaude, scanPiSess} {
		if !contains(r.Skipped, root+": stopped, the run was cancelled") {
			t.Errorf("Skipped = %v, want the cancel line for %s", r.Skipped, root)
		}
	}

	// Only pi's root left unread files: Claude's, read to its end, has no line.
	h := newFakeEnv(t)
	h.putScanAt(scanClaude+"/p/a.jsonl", "clean", base)
	h.putScanAt(scanPiSess+"/s/b.jsonl", "clean", base.Add(-time.Hour))
	h.putScanAt(scanPiSess+"/s/c.jsonl", "clean", base.Add(-2*time.Hour))
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	env = h.Env()
	env.Scan = cancelAfterScan{fakeScan{h}, scanPiSess + "/s/b.jsonl", cancel2}
	r = ScanStale(ctx2, env, scanState(), scanOld, ScanOptions{Transcripts: true})
	if want := []string{scanPiSess + ": stopped, the run was cancelled"}; !slices.Equal(r.Skipped, want) {
		t.Errorf("Skipped = %v, want %v", r.Skipped, want)
	}
}

// TestScanStaleCutListingStillReadsWhatItListed pins that a root whose
// listing ran out of its share of the budget still has the files it listed
// read, newest first, that the other root is still listed in its own share,
// and that the root's line says the listing stopped and how many of the
// listed files were read. It matters because a pathologically large tree used
// to spend the whole budget on listing, read nothing and report only
// "stopped after the 20s time bound" (#819).
func TestScanStaleCutListingStillReadsWhatItListed(t *testing.T) {
	base := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	f := newFakeEnv(t)
	f.putScanAt(scanClaude+"/p/a.jsonl", "has "+scanOld, base.Add(-time.Hour))
	f.putScanAt(scanClaude+"/p/b.jsonl", "clean", base)
	f.putScanAt(scanPiSess+"/s/c.jsonl", "has "+scanOld, base.Add(-2*time.Hour))
	env := f.Env()
	env.Scan = listScan{fakeScan{f}, func(ctx context.Context, root string, done map[string]bool) ([]ScanFile, error) {
		files, err := fakeScan{f}.List(ctx, root, nil)
		if root == scanClaude {
			return files, context.DeadlineExceeded // the listing's share ran out
		}
		return files, err
	}}
	r := ScanStale(context.Background(), env, scanState(), scanOld, ScanOptions{Transcripts: true})
	want := []string{scanClaude + "/p/a.jsonl", scanPiSess + "/s/c.jsonl"}
	if !slices.Equal(r.Holding, want) {
		t.Errorf("Holding = %v, want %v", r.Holding, want)
	}
	line := scanClaude + ": listing stopped at its share of the 20s time bound: 2 of the 2 files listed were read, files it did not list were not"
	if !slices.Equal(r.Skipped, []string{line}) {
		t.Errorf("Skipped = %v, want only %q", r.Skipped, line)
	}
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
	if contains(r.Checked, scanClaude) || len(r.Holding) != 0 || f.called("Scan.List") {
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
	if f.called("Scan.List") {
		t.Error("a transcript root was walked after cancel")
	}
}

// TestScanStaleTranscriptBudgetStopsTheWalk passes a nanosecond budget
// counted from a clock already in the past, so the walk starts out of time,
// and checks it reads no transcript and reports one line naming the root and
// the time bound. It matters because a slow disk must not hold the command up;
// the budget and the clock are per-call ScanOptions values, so the deadline is
// past before the walk starts, with no sleep and no shared package variable.
func TestScanStaleTranscriptBudgetStopsTheWalk(t *testing.T) {
	f := newFakeEnv(t)
	for i := 0; i < 50; i++ {
		f.putScan(fmt.Sprintf("%s/s/%03d.jsonl", scanClaude, i), scanOld, ScanRead)
	}
	r := ScanStale(context.Background(), f.Env(), scanState(), scanOld, scanPastBudget())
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
		// List lists regular files only: not the FIFO, not either link.
		listed, err := s.List(context.Background(), dir, nil)
		if err != nil {
			t.Errorf("List: %v", err)
		}
		var seen []string
		for _, lf := range listed {
			seen = append(seen, filepath.Base(lf.Path))
		}
		if !contains(seen, "big") || !contains(seen, "reg") || contains(seen, "fifo") || contains(seen, "link") || contains(seen, "reglink") {
			t.Errorf("List found %v", seen)
		}
		if none, err := s.List(context.Background(), filepath.Join(dir, "none"), nil); err != nil || len(none) != 0 {
			t.Errorf("List of a missing root = %v, %v; want nothing and no error", none, err)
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
	if _, err := (realScan{}).List(context.Background(), t.TempDir(), nil); err == nil {
		t.Error("List did not refuse")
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

// TestOsScanListObservesTheDeadlineForDirectoryEntries pins that the listing
// checks its context for every entry, directories included: a tree holding no
// regular file at all still stops at once on a cancelled or expired context.
// It matters because the stale scan runs detached after a Ctrl-C, and without
// this check a huge directory-only subtree would keep the command listing
// past its advertised time bound, with a second Ctrl-C killing the report.
func TestOsScanListObservesTheDeadlineForDirectoryEntries(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "a", "b", "c", "d")
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	// No regular file exists, so only the per-entry check can stop this.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	files, err := (osScan{}).List(cancelled, root, nil)
	if len(files) != 0 {
		t.Errorf("listed %v in a directory-only tree", files)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("List with a cancelled ctx = %v, want context.Canceled", err)
	}
	// A deadline already past expires the context when it is made, so no
	// sleep has to wait for a timer to fire.
	expired, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()
	_, err = (osScan{}).List(expired, root, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("List with an expired deadline = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("the listings took %s, want them stopped by the context", elapsed)
	}
}

// TestScanStaleDirectoryOnlyTranscriptsHitTheTimeBound runs ScanStale with the
// real osScan over a transcript root that holds only directories, with a
// nanosecond budget. It pins that the root is reported as stopped at the time
// bound before any file was listed instead of the listing running on with no
// file to notice the deadline, and that the fixed list's answer is still
// reported.
func TestScanStaleDirectoryOnlyTranscriptsHitTheTimeBound(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".claude", "projects", "p", "q"), 0o700); err != nil {
		t.Fatal(err)
	}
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
	r := ScanStale(context.Background(), env, st, scanOld, scanPastBudget())
	if !contains(r.Holding, models) {
		t.Errorf("Holding = %v, want the fixed-list holder still named", r.Holding)
	}
	want := root + ": listing stopped at its share of the 1ns time bound before any file was listed: none was read"
	if !contains(r.Skipped, want) {
		t.Errorf("Skipped = %v, want %q", r.Skipped, want)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("the scan took %s, want it stopped at the time bound", elapsed)
	}
}

// fixedThenRealWalk answers ReadCapped from the fake and lists with the real
// osScan, so a test can exercise a real directory tree without giving the scan
// access to any real file's content.
type fixedThenRealWalk struct{ f *fakeEnv }

func (x fixedThenRealWalk) ReadCapped(p string, max int64) ([]byte, ScanStatus, error) {
	return fakeScan{x.f}.ReadCapped(p, max)
}
func (x fixedThenRealWalk) List(ctx context.Context, root string, done map[string]bool) ([]ScanFile, error) {
	x.f.rec("Scan.List %s", root)
	return osScan{}.List(ctx, root, done)
}

// listScan is a ScanFS whose List runs one fixed function.
type listScan struct {
	fakeScan
	list func(ctx context.Context, root string, done map[string]bool) ([]ScanFile, error)
}

func (x listScan) List(ctx context.Context, root string, done map[string]bool) ([]ScanFile, error) {
	return x.list(ctx, root, done)
}

// cancelAfterScan is the fake scan seam that cancels the run once it has read
// one given file, so a test can stop a scan at a known point in its order.
type cancelAfterScan struct {
	fakeScan
	after  string
	cancel context.CancelFunc
}

func (x cancelAfterScan) ReadCapped(p string, max int64) ([]byte, ScanStatus, error) {
	data, st, err := x.fakeScan.ReadCapped(p, max)
	if p == x.after {
		x.cancel()
	}
	return data, st, err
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
// formats around: the time bound, a listing cut by its share of it, a cancel
// before and during the walk, a root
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
		// The listing ignores its deadline and finishes; the reads that
		// follow find the budget already spent.
		f := newFakeEnv(t)
		f.putScan(scanClaude+"/a.jsonl", "clean", ScanRead)
		env := f.Env()
		env.Scan = listScan{fakeScan{f}, func(_ context.Context, root string, done map[string]bool) ([]ScanFile, error) {
			return fakeScan{f}.List(context.Background(), root, done)
		}}
		r := ScanStale(context.Background(), env, scanState(), scanOld, scanPastBudget())
		has(t, r, scanClaude+": stopped after the 1ns time bound")
	})

	t.Run("listing cut", func(t *testing.T) {
		f := newFakeEnv(t)
		f.putScan(scanClaude+"/a.jsonl", "clean", ScanRead)
		f.putScan(scanClaude+"/b.jsonl", "clean", ScanRead)
		env := f.Env()
		env.Scan = listScan{fakeScan{f}, func(_ context.Context, root string, done map[string]bool) ([]ScanFile, error) {
			files, _ := fakeScan{f}.List(context.Background(), root, nil)
			return files, context.DeadlineExceeded
		}}
		r := ScanStale(context.Background(), env, scanState(), scanOld, ScanOptions{Transcripts: true})
		has(t, r, scanClaude+": listing stopped at its share of the 20s time bound: 2 of the 2 files listed were read, files it did not list were not")
		has(t, r, scanPiSess+": listing stopped at its share of the 20s time bound before any file was listed: none was read")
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
		env.Scan = listScan{fakeScan{f}, func(_ context.Context, root string, done map[string]bool) ([]ScanFile, error) {
			cancel()
			return []ScanFile{{Path: root + "/a.jsonl"}}, nil
		}}
		r := ScanStale(ctx, env, scanState(), scanOld, ScanOptions{Transcripts: true})
		// pi's root is listed first: its listing saw the cancel, and
		// Claude's was never started.
		has(t, r, scanPiSess+": stopped, the run was cancelled")
		has(t, r, scanClaude+": not scanned, the run was cancelled")
	})

	t.Run("not walkable", func(t *testing.T) {
		f := newFakeEnv(t)
		env := f.Env()
		env.Scan = listScan{fakeScan{f}, func(context.Context, string, map[string]bool) ([]ScanFile, error) { return nil, fmt.Errorf("boom") }}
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
// the old token keep the order the scan reads them in, newest modification
// time (as the real listing reports it) first with the path breaking a tie,
// not path order. It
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
	env.Scan = listScan{fakeScan{f}, func(ctx context.Context, root string, done map[string]bool) ([]ScanFile, error) {
		if root != scanClaude {
			return nil, nil
		}
		// The real listing of real files, with each path mapped to the fake's.
		files, err := (osScan{}).List(ctx, dir, nil)
		for i := range files {
			rel, _ := filepath.Rel(dir, files[i].Path)
			files[i].Path = scanClaude + "/" + rel
		}
		return files, err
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

// TestOsScanListAndTheScanOrderPutTheNewestFilesFirst pins the scan's order
// (#798): every regular file the real listing finds under the root, ordered by
// newestFirst, newest modification time first across the whole tree (so a
// recent session in an old project directory comes before an old session in a
// newer one), the path breaking a tie. It matters because the transcript scan
// is bounded in time: a lexical order could spend the whole budget on old
// sessions and never reach the recent one that holds the token.
func TestOsScanListAndTheScanOrderPutTheNewestFilesFirst(t *testing.T) {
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
	listed, err := (osScan{}).List(context.Background(), root, nil)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	newestFirst(listed)
	var seen []string
	for _, f := range listed {
		rel, _ := filepath.Rel(root, f.Path)
		seen = append(seen, rel)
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
		t.Errorf("scan order = %v, want %v", seen, want)
	}
}

// TestOsScanListEntersTheNewestDirectoriesFirst pins the listing's own order:
// the files of a directory, then its subdirectories newest modification time
// first (a directory's time moves when a session file is created in it). It
// matters because a listing cut short by its share of the time budget (#819)
// keeps what it listed, and those should be the recently active project
// directories, not the ones whose names sort first.
func TestOsScanListEntersTheNewestDirectoriesFirst(t *testing.T) {
	root := t.TempDir()
	base := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	for _, rel := range []string{"top.jsonl", "a-old/1.jsonl", "b-newest/2.jsonl", "c-mid/3.jsonl"} {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for rel, age := range map[string]time.Duration{"a-old": 72 * time.Hour, "b-newest": 0, "c-mid": 24 * time.Hour} {
		mt := base.Add(-age)
		if err := os.Chtimes(filepath.Join(root, rel), mt, mt); err != nil {
			t.Fatal(err)
		}
	}
	listed, err := (osScan{}).List(context.Background(), root, nil)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	var seen []string
	for _, f := range listed {
		rel, _ := filepath.Rel(root, f.Path)
		seen = append(seen, rel)
	}
	want := []string{"top.jsonl", "b-newest/2.jsonl", "c-mid/3.jsonl", "a-old/1.jsonl"}
	if !slices.Equal(seen, want) {
		t.Errorf("listing order = %v, want %v", seen, want)
	}
}

// TestOsScanListResumesPastTheDirectoriesItFinished pins the real listing's
// resume contract: a listing cut after any number of entries records in done
// exactly the directories it listed to their end (every file under each was
// listed), a second listing handed that done set lists nothing under them,
// and the two listings together hold every file of the tree; a complete
// listing records every directory, the root included, and a root in done
// lists nothing. It matters because the stale scan lists a cut root a second
// time with the time its reads left, and that listing only reaches files the
// first one never got to when it skips what was finished instead of walking
// the newest directories again (#819).
func TestOsScanListResumesPastTheDirectoriesItFinished(t *testing.T) {
	root := t.TempDir()
	base := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	rels := []string{"top.jsonl", "a-old/1.jsonl", "b-newest/2.jsonl", "b-newest/sub/3.jsonl", "c-mid/4.jsonl", "c-mid/5.jsonl"}
	for _, rel := range rels {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for rel, age := range map[string]time.Duration{"a-old": 72 * time.Hour, "b-newest": 0, "c-mid": 24 * time.Hour} {
		mt := base.Add(-age)
		if err := os.Chtimes(filepath.Join(root, rel), mt, mt); err != nil {
			t.Fatal(err)
		}
	}
	relOf := func(files []ScanFile) []string {
		var l []string
		for _, f := range files {
			rel, _ := filepath.Rel(root, f.Path)
			l = append(l, rel)
		}
		return l
	}
	under := func(rel, dir string) bool {
		d, _ := filepath.Rel(root, dir)
		return d == "." || strings.HasPrefix(rel, d+"/")
	}

	full := map[string]bool{}
	listed, err := (osScan{}).List(context.Background(), root, full)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if got := relOf(listed); len(got) != len(rels) {
		t.Fatalf("a complete listing found %v, want all of %v", got, rels)
	}
	wantDone := []string{root, filepath.Join(root, "a-old"), filepath.Join(root, "b-newest"), filepath.Join(root, "b-newest", "sub"), filepath.Join(root, "c-mid")}
	for _, d := range wantDone {
		if !full[d] {
			t.Errorf("a complete listing did not record %s as done: %v", d, full)
		}
	}
	if again, err := (osScan{}).List(context.Background(), root, full); err != nil || len(again) != 0 {
		t.Errorf("a listing of a finished root = %v, %v; want nothing", relOf(again), err)
	}

	// Cut after every possible number of entries, then resumed.
	for n := 0; ; n++ {
		done := map[string]bool{}
		left := n
		first, err := (osScan{}).List(cutAfterCtx{context.Background(), &left}, root, done)
		if err == nil {
			break // n entries were enough to list the whole tree
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("cut after %d: List = %v, want context.DeadlineExceeded", n, err)
		}
		firstRel := relOf(first)
		finished := maps.Clone(done) // the second listing adds to done
		for d := range finished {
			for _, rel := range rels {
				if under(rel, d) && !contains(firstRel, rel) {
					t.Errorf("cut after %d: %s recorded as done but %s was not listed", n, d, rel)
				}
			}
		}
		second, err := (osScan{}).List(context.Background(), root, done)
		if err != nil {
			t.Fatalf("cut after %d: the resumed List = %v", n, err)
		}
		secondRel := relOf(second)
		for _, rel := range secondRel {
			for d := range finished {
				if under(rel, d) {
					t.Errorf("cut after %d: the resumed listing listed %s under the finished %s", n, rel, d)
				}
			}
		}
		for _, rel := range rels {
			if !contains(firstRel, rel) && !contains(secondRel, rel) {
				t.Errorf("cut after %d: %s was listed by neither listing (%v, then %v)", n, rel, firstRel, secondRel)
			}
		}
		if n > 100 {
			t.Fatal("the listing never finished")
		}
	}
}

// TestScanStaleReadsTheProfileFilesAndTheirBackups checks a token placed in
// each profile file wt-model and a session keep is reported stale: the host's
// profiles.toml and slot-profiles.toml in the wt-model home, the session's
// profiles.toml and its cached copy of the server's profiles, and the home's
// dated backups of both host files (other backups in that directory are not
// read). It matters because a profile's env can carry the server token, and
// a rotate that names none of these copies leaves the old token in them
// unreported.
func TestScanStaleReadsTheProfileFilesAndTheirBackups(t *testing.T) {
	model := plConfigHome + "/wt-model"
	files := []string{
		model + "/profiles.toml",
		model + "/slot-profiles.toml",
		plConfigHome + "/agent-wt/profiles.toml",
		plConfigHome + "/agent-wt/profiles-cache.json",
		model + "/backups/profiles.toml.bak-20261207-101010",
		model + "/backups/slot-profiles.toml.bak-20261207-101010-2",
	}
	f := newFakeEnv(t)
	for _, p := range files {
		f.putScan(p, "env = { K = '"+scanOld+"' }", ScanRead)
	}
	other := model + "/backups/config.toml.bak-20261207-101010"
	f.putScan(other, scanOld, ScanRead)
	r := ScanStale(context.Background(), f.Env(), scanState(), scanOld, ScanOptions{})
	for _, p := range files {
		if !contains(r.Holding, p) {
			t.Errorf("Holding = %v, want it to name %s", r.Holding, p)
		}
	}
	if contains(r.Holding, other) || contains(scanCalls(f, "Scan.ReadCapped "), other) {
		t.Errorf("a backup of another file was read: %v", r.Holding)
	}
	if out := fmt.Sprintf("%+v %#v", r, r); strings.Contains(out, scanOld) {
		t.Errorf("the report holds the token: %s", out)
	}
	if !contains(r.Checked, model+"/backups") {
		t.Errorf("Checked = %v, want the backups directory", r.Checked)
	}
}

// TestOsScanDirNamesAndTheRealSeamUnderTest checks the real DirNames names a
// directory's entries, names nothing for a missing directory without an
// error, and that realScan refuses it in a test binary. It matters because
// a missing backups directory is the common case and must not read as a
// listing failure, and no test may list a developer's wt-model home.
func TestOsScanDirNamesAndTheRealSeamUnderTest(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "profiles.toml.bak-1"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	names, err := osScan{}.DirNames(dir)
	if err != nil || !slices.Equal(names, []string{"profiles.toml.bak-1"}) {
		t.Errorf("DirNames = %v, %v", names, err)
	}
	if names, err := (osScan{}).DirNames(filepath.Join(dir, "missing")); err != nil || len(names) != 0 {
		t.Errorf("missing dir: DirNames = %v, %v; want nothing and no error", names, err)
	}
	if _, err := (realScan{}).DirNames(dir); !errors.Is(err, errUnderTest) {
		t.Errorf("realScan.DirNames err = %v, want errUnderTest", err)
	}
}
