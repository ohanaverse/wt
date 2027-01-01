package modelsetup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/modelmode"
)

// ScanStatus is how one bounded read of a file ended.
type ScanStatus int

const (
	// ScanRead: the whole file was read.
	ScanRead ScanStatus = iota
	// ScanAbsent: there is no such file (a dangling link included).
	ScanAbsent
	// ScanSkipped: the file is larger than the cap; only its first bytes
	// were read.
	ScanSkipped
	// ScanFailed: the path is not a regular file (a directory, a FIFO, a
	// device, a link to one) or could not be read.
	ScanFailed
)

// ScanFS is the read-only file access the stale-copy scan has. It is its own
// seam, apart from FS, because it reads files that are not the setup's own
// (a user's agent configs and session transcripts) and so refuses in a test
// binary unless a test hands it a fake. A seam may also offer the other end
// of an oversize file — ReadTail(path, max int64) ([]byte, error), osScan's
// signature — which the scan uses when the head did not match; a seam
// without it leaves an oversize file head-only.
type ScanFS interface {
	// ReadCapped reads at most max bytes of the regular file at path.
	// ScanSkipped returns the first max bytes of a larger file.
	ReadCapped(path string, max int64) (data []byte, st ScanStatus, err error)
	// List returns every regular file under root with its modification
	// time, never following a symlink, in any order (the scan orders them).
	// A missing root lists nothing and is no error. The listing observes ctx
	// at every entry, directories included: on a cancelled or expired ctx it
	// returns the files listed so far with ctx's error, so a huge
	// directory-only subtree (or slow filesystem I/O) cannot outlast the
	// caller's deadline, and what was listed can still be read.
	//
	// done makes a cut listing resumable: List lists nothing under a
	// directory done names, and adds to done (when it is not nil) each
	// directory it listed to its end, every file and subdirectory under it,
	// root included. A later List of the same root handed the same done set
	// so goes on past the directories an earlier, cut listing finished
	// instead of walking them again. An implementation may leave done alone;
	// the later listing then starts over (the scan drops what it already
	// had).
	List(ctx context.Context, root string, done map[string]bool) ([]ScanFile, error)
}

// ScanFile is one regular file a listing found.
type ScanFile struct {
	Path string
	Mod  time.Time // modification time; the scan reads the newest first
}

const (
	// ScanMaxFileBytes is how much of one file the scan reads at each end:
	// the first bytes of every file, and the last bytes of a file over the
	// cap when the seam can read them (a token pasted late in a long
	// append-only transcript is otherwise outside the window).
	ScanMaxFileBytes = 4 << 20
)

// ScanTranscriptBudget is the time the transcript walk may take, all roots
// together, when ScanOptions.Budget is zero.
const ScanTranscriptBudget = 20 * time.Second

// ScanOptions says what a scan covers beyond its fixed list.
type ScanOptions struct {
	// Transcripts adds the agents' session transcripts (walked, bounded).
	Transcripts bool
	// Skip lists paths left out of the scan because the caller reports them
	// itself (token status lists the files that hold the token).
	Skip []string
	// Budget is the time the transcript walk may take, all roots together;
	// zero means ScanTranscriptBudget.
	Budget time.Duration
	// Now is the clock the walk's deadline is counted from (Now() plus the
	// budget); nil means time.Now. A test passes a clock in the past to start
	// the walk with its deadline already gone, without sleeping.
	Now func() time.Time
}

// StaleReport is where a token may still be held after it changed. Every
// field holds names only: a path, or a line about a path. No byte of any
// file read is kept.
type StaleReport struct {
	// Holding: files whose content contains the token, in list order.
	Holding []string
	// Skipped: locations not (fully) read. A file over the cap or unreadable
	// in the fixed list is its plain path; a transcript root left partly
	// unread by the time bound (its listing cut short, or files listed and
	// not read) or by a cancelled context is a line naming the root and why,
	// unreadable transcript files are named one by one, and oversize
	// transcripts are one summary line per root; with no scan seam every
	// location is "path: scan not available".
	Skipped []string
	// Reminders: the holders no scan can look at.
	Reminders []string
	// NoToken is true when there was no token to look for (the old file was
	// missing, empty or unreadable). Nothing was scanned, so the report must
	// say that instead of the reassuring "no known file holds the old token".
	NoToken bool
	// Orphan is <config home>/agent-wt/model-server.token when it exists: an
	// earlier setup's token file that nothing reads (never read here).
	Orphan string
	// Checked: every location looked at, for the plan text and tests.
	Checked []string
}

const (
	reminderSessions = "running agent sessions hold the old token in their environment: relaunch them"
	// The one command that sends the new token to a client: `wt-model token
	// copy-to` reads the server's file itself and runs the importer on HOST,
	// so no one has to handle the value.
	reminderRemote = "remote clients hold their own copy: send the new token with wt-model token copy-to HOST"
)

// ScanStale looks for copies of token in the places a wt-model token is
// known to be copied to, and reports their names. It never returns or logs a
// byte of any file, and token == "" matches nothing (NoToken is then set and
// nothing is read). The server's own token file (st.Token.Path) is never
// scanned. The fixed list is cheap and bounded (each file capped at
// ScanMaxFileBytes per end); the transcript walk is bounded in time and stops
// at a cancelled ctx, with no file-count cap: a walk that stopped at a few
// thousand files would leave most of a real transcript directory unread while
// reporting a clean result. The roots are listed first, pi's sessions first,
// each within its share of half the budget, then their files are read as one
// list, newest first across all roots, so a budget that runs out leaves the
// oldest sessions unread, whichever root they are in. Time those reads leave
// goes to a root whose listing was cut: its listing resumes under the rest of
// the budget, past the directories the first one finished, and the files it
// adds are read, newest first.
func ScanStale(ctx context.Context, env Env, st ServiceState, token string, o ScanOptions) StaleReport {
	r := StaleReport{Reminders: []string{reminderSessions, reminderRemote}}
	scan := env.Scan
	available := scan != nil
	// An empty token matches nothing, so reading the files would only buy a
	// false "none holds it". Nothing is scanned; the orphan look below still
	// runs, since it reads nothing.
	r.NoToken = token == ""

	skip := map[string]bool{}
	for _, p := range o.Skip {
		skip[filepath.Clean(p)] = true
	}
	if st.Token.Path != "" {
		skip[filepath.Clean(st.Token.Path)] = true
	}
	// want says whether a location is looked at, and counts it as Checked.
	seen := map[string]bool{}
	want := func(p string) bool {
		p = filepath.Clean(p)
		if seen[p] || skip[p] {
			return false
		}
		seen[p] = true
		r.Checked = append(r.Checked, p)
		return true
	}
	matches := func(data []byte) bool {
		return token != "" && bytes.Contains(data, []byte(token))
	}
	// tailHolds looks at the end of an oversize file whose head did not
	// match, when the seam can read it: a leak in an append-only JSONL
	// session is as likely to sit at the end as at the start.
	tailHolds := func(p string) bool {
		ts, ok := scan.(interface {
			ReadTail(string, int64) ([]byte, error)
		})
		if !ok || token == "" {
			return false
		}
		data, err := ts.ReadTail(p, ScanMaxFileBytes)
		return err == nil && matches(data)
	}

	// readFixed reads one listed file and reports it holding or skipped.
	readFixed := func(p string) {
		data, status, _ := scan.ReadCapped(p, ScanMaxFileBytes)
		switch status {
		case ScanRead:
		case ScanSkipped, ScanFailed:
			r.Skipped = append(r.Skipped, p)
		default: // ScanAbsent: nothing there, nothing to report
			return
		}
		if status != ScanFailed && (matches(data) || (status == ScanSkipped && tailHolds(p))) {
			r.Holding = append(r.Holding, p)
		}
	}
	for _, p := range fixedScanList(env, st) {
		if r.NoToken {
			break
		}
		if !want(p) {
			continue
		}
		if !available {
			r.Skipped = append(r.Skipped, p+": scan not available")
			continue
		}
		readFixed(p)
	}

	// The wt-model home's dated backups of its two profile files
	// (profilehome.Backup: <name>.bak-<stamp>, the newest 20 of each): a
	// profile's env can carry the token, and a backup keeps it after the
	// file itself is edited. The directory's names are read (ScanDirNamer,
	// not List: the transcript walk's time bound is not spent on it); only
	// those backups are read, in name order. A seam that cannot name a
	// directory's entries (a test's) skips them without a line.
	namer, canName := scan.(ScanDirNamer)
	if dir := profileBackupDir(st); dir != "" && !r.NoToken && (!available || canName) && want(dir) {
		if !available {
			r.Skipped = append(r.Skipped, dir+": scan not available")
		} else if names, err := namer.DirNames(dir); err != nil {
			r.Skipped = append(r.Skipped, dir+": could not be listed")
		} else {
			for _, p := range profileBackups(dir, names) {
				if want(p) {
					readFixed(p)
				}
			}
		}
	}

	// The orphan is found by a look through env.FS, not read through the scan
	// seam, so it is reported even when Env.Scan is nil; it is not reported
	// when it is the server's own token file.
	if st.ConfigHome != "" {
		orphan := filepath.Join(st.ConfigHome, "agent-wt", "model-server.token")
		if filepath.Clean(orphan) != filepath.Clean(st.Token.Path) {
			if _, err := env.FS.Lstat(orphan); err == nil {
				r.Orphan = orphan
			}
		}
	}

	if !o.Transcripts || st.Home == "" || r.NoToken {
		return r
	}
	piSessions := filepath.Join(st.Home, ".pi", "agent", "sessions")
	roots := []string{filepath.Join(st.Home, ".claude", "projects"), piSessions}
	budget, now := o.Budget, o.Now
	if budget <= 0 {
		budget = ScanTranscriptBudget
	}
	if now == nil {
		now = time.Now
	}
	start := now()
	walkCtx, cancel := context.WithDeadline(ctx, start.Add(budget))
	defer cancel()

	// One transcript root's scan: what it listed and read, and how its
	// listing ended.
	type rootScan struct {
		root           string
		known          map[string]bool // every path a listing of the root found
		done           map[string]bool // the directories a listing finished (ScanFS.List)
		read, oversize int
		cut, cancelled bool // the last listing stopped at its deadline / at a cancel
		walked         bool // a listing ran (not skipped at a cancel, not unwalkable)
	}
	type listed struct {
		ScanFile
		rs *rootScan
	}
	var scans []*rootScan // in report order, the roots' order
	for _, root := range roots {
		if !want(root) {
			continue
		}
		if !available {
			r.Skipped = append(r.Skipped, root+": scan not available")
			continue
		}
		scans = append(scans, &rootScan{root: root, known: map[string]bool{}, done: map[string]bool{}})
	}
	// list lists one root until deadline, past the directories an earlier
	// listing of it finished, and returns the files no earlier listing of it
	// found; false means the root could not be walked.
	list := func(rs *rootScan, deadline context.Context) ([]listed, bool) {
		got, err := scan.List(deadline, rs.root, rs.done)
		switch {
		case err == nil:
			rs.cut = false
		case ctx.Err() != nil:
			rs.cancelled = true
		case errors.Is(err, context.DeadlineExceeded):
			rs.cut = true
		default:
			return nil, false
		}
		rs.walked = true
		var added []listed
		for _, f := range got {
			if !rs.known[f.Path] {
				rs.known[f.Path] = true
				added = append(added, listed{f, rs})
			}
		}
		return added, true
	}
	// readAll reads files newest first across the roots until walkCtx's
	// deadline, observed before every read; each read is separately bounded
	// by ScanMaxFileBytes per end.
	readAll := func(files []listed) {
		sort.SliceStable(files, func(i, j int) bool { return newerFirst(files[i].ScanFile, files[j].ScanFile) })
		for _, f := range files {
			if walkCtx.Err() != nil {
				return
			}
			f.rs.read++
			data, status, _ := scan.ReadCapped(f.Path, ScanMaxFileBytes)
			switch status {
			case ScanSkipped:
				// One summary line per root, not a line per file: a large
				// transcript directory would otherwise bury the holders.
				f.rs.oversize++
			case ScanFailed:
				r.Skipped = append(r.Skipped, f.Path)
			}
			if (status == ScanRead || status == ScanSkipped) && (matches(data) || (status == ScanSkipped && tailHolds(f.Path))) {
				r.Holding = append(r.Holding, f.Path)
			}
		}
	}

	// The roots are listed in turn, pi's sessions first, and may take half
	// the budget between them: the root listed i-th may list until (i+1)/n
	// of that half, so a pathologically large tree cannot spend the whole
	// budget listing and leave nothing to read, and a root it delayed still
	// gets its own share. A deadline is a point in time, not a length, so the
	// root listed second keeps whatever the first left of its share: pi's
	// root is normally the small one, which leaves the large Claude tree most
	// of the half.
	var order []*rootScan
	for _, rs := range scans {
		if rs.root == piSessions {
			order = append(order, rs)
		}
	}
	for _, rs := range scans {
		if rs.root != piSessions {
			order = append(order, rs)
		}
	}
	var files []listed
	for i, rs := range order {
		if ctx.Err() != nil {
			r.Skipped = append(r.Skipped, rs.root+": not scanned, the run was cancelled")
			continue
		}
		share := budget / 2 * time.Duration(i+1) / time.Duration(len(order))
		listCtx, stop := context.WithDeadline(walkCtx, start.Add(share))
		added, ok := list(rs, listCtx)
		stop()
		if !ok {
			r.Skipped = append(r.Skipped, rs.root+": could not be walked")
			continue
		}
		files = append(files, added...)
	}
	readAll(files)

	// The share is a floor for the reads, not a cap on the scan: when the
	// reads of what was listed are done inside the budget, a root whose
	// listing was cut is listed again under the rest of the budget, and the
	// files that listing adds are read, newest first. The new listing skips
	// the directories the first one finished (rs.done), so it goes on from
	// the first one's frontier, re-reading only the directories that frontier
	// was in: a tree that lists in L and reads in R, both within the budget,
	// is read to its end as it was before the share existed. A root that
	// cannot be walked this time keeps its first, cut listing.
	files = nil
	for _, rs := range order {
		if rs.walked && rs.cut && walkCtx.Err() == nil {
			added, _ := list(rs, walkCtx)
			files = append(files, added...)
		}
	}
	readAll(files)

	for _, rs := range scans {
		if !rs.walked {
			continue
		}
		listedN := len(rs.known)
		unread := rs.read < listedN
		switch {
		case rs.cancelled || (unread && ctx.Err() != nil):
			r.Skipped = append(r.Skipped, rs.root+": stopped, the run was cancelled")
		case rs.cut && listedN == 0:
			r.Skipped = append(r.Skipped, fmt.Sprintf("%s: listing stopped at its share of the %s time bound before any file was listed: none was read",
				rs.root, budget))
		case rs.cut:
			r.Skipped = append(r.Skipped, fmt.Sprintf("%s: listing stopped at its share of the %s time bound: %d of the %d files listed were read, files it did not list were not",
				rs.root, budget, rs.read, listedN))
		case unread:
			r.Skipped = append(r.Skipped, fmt.Sprintf("%s: stopped after the %s time bound", rs.root, budget))
		}
		if rs.oversize > 0 {
			r.Skipped = append(r.Skipped, fmt.Sprintf("%s: %d transcripts over %d MiB were only partly read",
				rs.root, rs.oversize, ScanMaxFileBytes>>20))
		}
	}
	return r
}

// newerFirst is the scan's read order: the newest modification time first,
// the path breaking a tie.
func newerFirst(a, b ScanFile) bool {
	if !a.Mod.Equal(b.Mod) {
		return a.Mod.After(b.Mod)
	}
	return a.Path < b.Path
}

// newestFirst sorts files into the scan's read order (newerFirst).
func newestFirst(files []ScanFile) {
	sort.Slice(files, func(i, j int) bool { return newerFirst(files[i], files[j]) })
}

// fixedScanList is the fixed list of files that may hold a copy of the
// server's token, in report order. Shell profiles are not on it (v1).
func fixedScanList(env Env, st ServiceState) []string {
	var l []string
	if t := env.Config.Read().Table; t != nil && t.TokenFile != "" {
		p, err := config.ExpandHome(t.TokenFile)
		if err != nil {
			p = t.TokenFile // keep the raw path when ~ cannot be expanded
		}
		if filepath.Clean(p) != filepath.Clean(st.Token.Path) {
			l = append(l, p)
		}
	}
	if st.ConfigHome != "" {
		l = append(l, modelmode.RemoteTokenPath(st.ConfigHome))
	}
	if st.Home != "" {
		l = append(l, filepath.Join(st.Home, ".pi", "agent", "models.json"))
	}
	if st.ConfigHome != "" {
		l = append(l,
			filepath.Join(st.ConfigHome, "agent-wt", "slot-profiles.toml"),
			filepath.Join(st.ConfigHome, "agent-wt", "config.toml"),
			// The session's own automatic profiles (native mode, or a copy
			// from before the server held them) and its cached copy of the
			// server's two files (profiles.CachePath).
			filepath.Join(st.ConfigHome, "agent-wt", "profiles.toml"),
			filepath.Join(st.ConfigHome, "agent-wt", "profiles-cache.json"),
			// The host's two profile files, the one copy sessions are served
			// (profilehome.AutoPath, SlotPath).
			filepath.Join(st.ConfigHome, "wt-model", "profiles.toml"),
			filepath.Join(st.ConfigHome, "wt-model", "slot-profiles.toml"))
	}
	return l
}

// profileBackupDir is the wt-model home's backups directory, where
// profilehome.Backup keeps the profile files' dated copies; "" with no
// config home.
func profileBackupDir(st ServiceState) string {
	if st.ConfigHome == "" {
		return ""
	}
	return filepath.Join(st.ConfigHome, "wt-model", "backups")
}

// ScanDirNamer is the optional part of a ScanFS that names the entries of
// one directory (no recursion, no read): the scan uses it for the wt-model
// home's backups. A missing directory names nothing and is no error.
type ScanDirNamer interface {
	DirNames(dir string) ([]string, error)
}

// profileBackups is the paths, in name order, of dir's dated backups of
// profiles.toml and slot-profiles.toml among names (config.BackupHomeFile's
// <name>.bak-<stamp>[-N]); any other backup there (a config.toml one) is
// not among them.
func profileBackups(dir string, names []string) []string {
	var out []string
	for _, n := range names {
		if strings.HasPrefix(n, "profiles.toml.bak-") || strings.HasPrefix(n, "slot-profiles.toml.bak-") {
			out = append(out, filepath.Join(dir, n))
		}
	}
	sort.Strings(out)
	return out
}

// realScan is the real scan seam: osScan, except in a test binary, where it
// refuses so no test reads a developer's agent files.
type realScan struct{}

func (realScan) ReadCapped(p string, max int64) ([]byte, ScanStatus, error) {
	if testing.Testing() {
		return nil, ScanFailed, errUnderTest
	}
	return osScan{}.ReadCapped(p, max)
}

func (realScan) List(ctx context.Context, root string, done map[string]bool) ([]ScanFile, error) {
	if testing.Testing() {
		return nil, errUnderTest
	}
	return osScan{}.List(ctx, root, done)
}

func (realScan) ReadTail(p string, max int64) ([]byte, error) {
	if testing.Testing() {
		return nil, errUnderTest
	}
	return osScan{}.ReadTail(p, max)
}

func (realScan) DirNames(dir string) ([]string, error) {
	if testing.Testing() {
		return nil, errUnderTest
	}
	return osScan{}.DirNames(dir)
}

// DirNames names dir's entries (ScanDirNamer); a missing dir names none.
func (osScan) DirNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	return names, nil
}

// osScan is the unguarded implementation, tested directly in a temp
// directory.
type osScan struct{}

// openRegular opens a regular file, or the regular file a symlink names
// (followed once), for a bounded read. It never blocks on a FIFO or device:
// those are refused from the file's type, and the open is non-blocking in
// case the path changes between the look and the open.
func openRegular(p string) (*os.File, int64, ScanStatus, error) {
	li, err := os.Lstat(p)
	if err != nil {
		return nil, 0, absentOrFailed(err), err
	}
	if li.Mode()&fs.ModeSymlink != 0 {
		si, err := os.Stat(p)
		if err != nil {
			return nil, 0, absentOrFailed(err), err
		}
		li = si
	}
	if !li.Mode().IsRegular() {
		return nil, 0, ScanFailed, fmt.Errorf("%s is not a regular file", p)
	}
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, 0, absentOrFailed(err), err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, ScanFailed, err
	}
	if !fi.Mode().IsRegular() {
		f.Close()
		return nil, 0, ScanFailed, fmt.Errorf("%s is not a regular file", p)
	}
	return f, fi.Size(), ScanRead, nil
}

// ReadCapped reads the first max bytes of a regular file (ScanSkipped with
// exactly max bytes for a larger one).
func (osScan) ReadCapped(p string, max int64) ([]byte, ScanStatus, error) {
	f, size, st, err := openRegular(p)
	if err != nil {
		return nil, st, err
	}
	defer f.Close()
	data, err := readSized(f, size, max+1)
	if err != nil {
		return nil, ScanFailed, err
	}
	if int64(len(data)) > max {
		return data[:max], ScanSkipped, nil
	}
	return data, ScanRead, nil
}

// ReadTail reads the last max bytes of a regular file (the whole file when
// shorter). It is the second end of an oversize file: ReadCapped alone would
// never see a token appended late in a long session transcript.
func (osScan) ReadTail(p string, max int64) ([]byte, error) {
	f, size, _, err := openRegular(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	start := int64(0)
	if size > max {
		start = size - max
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, err
	}
	return readSized(f, size-start, max)
}

// readSized reads at most limit bytes of r, sizing the buffer once from size,
// the file's size when it was opened: the scan reads many large transcripts
// inside a fixed time budget. A file that grew or shrank is still read right.
func readSized(r io.Reader, size, limit int64) ([]byte, error) {
	buf := bytes.NewBuffer(make([]byte, 0, min(size, limit)+bytes.MinRead))
	_, err := buf.ReadFrom(io.LimitReader(r, limit))
	return buf.Bytes(), err
}

func absentOrFailed(err error) ScanStatus {
	if errors.Is(err, fs.ErrNotExist) {
		return ScanAbsent
	}
	return ScanFailed
}

// List lists the regular files under root with their modification times. It
// reads each directory once (the entry type comes with the directory read)
// and costs one more lstat for every regular file and directory, for its
// modification time. Within a directory it lists the files, then enters the
// subdirectories newest first (a directory's time moves when a session file
// is created in it), so a listing cut short by its deadline holds the recently
// active directories rather than the ones whose names sort first; the scan
// orders the files itself (newestFirst). A directory it cannot read is left
// out, links, FIFOs and devices are neither entered nor listed, and only a
// cancelled or expired ctx stops it, observed at every entry, directories
// included; it then returns what it listed so far with ctx's error. A
// directory done names is not entered (nor looked at), and a directory whose
// files and subdirectories were all listed is added to done, so a cut
// listing resumes past what it finished (ScanFS.List).
func (osScan) List(ctx context.Context, root string, done map[string]bool) ([]ScanFile, error) {
	var files []ScanFile
	var list func(dir string) error
	list = func(dir string) error {
		if done[dir] {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil // an unreadable directory (the root included) is left out
		}
		var subdirs []ScanFile
		for _, d := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			p := filepath.Join(dir, d.Name())
			switch {
			case d.IsDir():
				if done[p] {
					continue // finished by an earlier listing
				}
				var mod time.Time // unknown: entered last
				if info, err := d.Info(); err == nil {
					mod = info.ModTime()
				}
				subdirs = append(subdirs, ScanFile{p, mod})
			case d.Type().IsRegular():
				if info, err := d.Info(); err == nil { // gone since the read: not listed
					files = append(files, ScanFile{p, info.ModTime()})
				}
			}
		}
		newestFirst(subdirs)
		for _, sd := range subdirs {
			if err := list(sd.Path); err != nil {
				return err
			}
		}
		if done != nil {
			done[dir] = true
		}
		return nil
	}
	ri, err := os.Lstat(root)
	switch {
	case err != nil:
		return nil, nil // a missing (or unreadable) root lists nothing
	case ri.IsDir():
		err := list(root)
		return files, err
	case ri.Mode().IsRegular():
		return []ScanFile{{root, ri.ModTime()}}, nil
	}
	return nil, nil
}
