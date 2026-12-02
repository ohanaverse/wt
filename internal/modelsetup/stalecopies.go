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
	"syscall"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelmode"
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
	// Walk calls visit with the path of every regular file under root,
	// never following a symlink. The real walk (osScan) visits the newest
	// files first, by modification time; a fake may use any order. A missing root visits
	// nothing and is no error. An error from visit stops the walk and is
	// returned. The walk itself observes ctx at every entry, directories
	// included, and returns its error: a huge directory-only subtree (or
	// slow filesystem I/O) must not outlast the caller's deadline just
	// because no regular file ever reaches visit.
	Walk(ctx context.Context, root string, visit func(path string) error) error
}

const (
	// ScanMaxFileBytes is how much of one file the scan reads at each end:
	// the first bytes of every file, and the last bytes of a file over the
	// cap when the seam can read them (a token pasted late in a long
	// append-only transcript is otherwise outside the window).
	ScanMaxFileBytes = 4 << 20
)

// ScanTranscriptBudget is the time the transcript walk may take, all roots
// together. A var so a test can shrink it.
var ScanTranscriptBudget = 20 * time.Second

// ScanOptions says what a scan covers beyond its fixed list.
type ScanOptions struct {
	// Transcripts adds the agents' session transcripts (walked, bounded).
	Transcripts bool
	// Skip lists paths left out of the scan because the caller reports them
	// itself (token status lists the files that hold the token).
	Skip []string
}

// StaleReport is where a token may still be held after it changed. Every
// field holds names only: a path, or a line about a path. No byte of any
// file read is kept.
type StaleReport struct {
	// Holding: files whose content contains the token, in list order.
	Holding []string
	// Skipped: locations not (fully) read. A file over the cap or unreadable
	// in the fixed list is its plain path; a transcript root that hit the
	// time bound or a cancelled context is a line naming the root and the
	// bound, unreadable transcript files are named one by one, and oversize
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
// reporting a clean result. The walk reads each root's newest files first, so
// a budget that runs out leaves the oldest sessions unread.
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
		data, status, _ := scan.ReadCapped(p, ScanMaxFileBytes)
		switch status {
		case ScanRead:
		case ScanSkipped, ScanFailed:
			r.Skipped = append(r.Skipped, p)
		default: // ScanAbsent: nothing there, nothing to report
			continue
		}
		if status != ScanFailed && (matches(data) || (status == ScanSkipped && tailHolds(p))) {
			r.Holding = append(r.Holding, p)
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
	roots := []string{
		filepath.Join(st.Home, ".claude", "projects"),
		filepath.Join(st.Home, ".pi", "agent", "sessions"),
	}
	walkCtx, cancel := context.WithTimeout(ctx, ScanTranscriptBudget)
	defer cancel()
	for _, root := range roots {
		if !want(root) {
			continue
		}
		if !available {
			r.Skipped = append(r.Skipped, root+": scan not available")
			continue
		}
		if ctx.Err() != nil {
			r.Skipped = append(r.Skipped, root+": not scanned, the run was cancelled")
			continue
		}
		oversize := 0
		// walkCtx's deadline is observed for every entry, not only per file;
		// each read is separately bounded by ScanMaxFileBytes per end.
		err := scan.Walk(walkCtx, root, func(p string) error {
			if err := walkCtx.Err(); err != nil {
				return err
			}
			data, status, _ := scan.ReadCapped(p, ScanMaxFileBytes)
			switch status {
			case ScanSkipped:
				// One summary line per root, not a line per file: a large
				// transcript directory would otherwise bury the holders.
				oversize++
			case ScanFailed:
				r.Skipped = append(r.Skipped, p)
			}
			if (status == ScanRead || status == ScanSkipped) && (matches(data) || (status == ScanSkipped && tailHolds(p))) {
				r.Holding = append(r.Holding, p)
			}
			return nil
		})
		switch {
		case err == nil:
		case ctx.Err() != nil:
			r.Skipped = append(r.Skipped, root+": stopped, the run was cancelled")
		case errors.Is(err, context.DeadlineExceeded):
			r.Skipped = append(r.Skipped, fmt.Sprintf("%s: stopped after the %s time bound", root, ScanTranscriptBudget))
		default:
			r.Skipped = append(r.Skipped, root+": could not be walked")
		}
		if oversize > 0 {
			r.Skipped = append(r.Skipped, fmt.Sprintf("%s: %d transcripts over %d MiB were only partly read",
				root, oversize, ScanMaxFileBytes>>20))
		}
	}
	return r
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
			filepath.Join(st.ConfigHome, "agent-wt", "config.toml"))
	}
	return l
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

func (realScan) Walk(ctx context.Context, root string, visit func(string) error) error {
	if testing.Testing() {
		return errUnderTest
	}
	return osScan{}.Walk(ctx, root, visit)
}

func (realScan) ReadTail(p string, max int64) ([]byte, error) {
	if testing.Testing() {
		return nil, errUnderTest
	}
	return osScan{}.ReadTail(p, max)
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
	f, _, st, err := openRegular(p)
	if err != nil {
		return nil, st, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, max+1))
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
	return io.ReadAll(io.LimitReader(f, max))
}

func absentOrFailed(err error) ScanStatus {
	if errors.Is(err, fs.ErrNotExist) {
		return ScanAbsent
	}
	return ScanFailed
}

// Walk visits the regular files under root, newest modification time first
// across the whole tree (the path breaks a tie), so a time-bounded scan reads
// the recent sessions, the likely holders, before the old ones. It lists the
// tree first, then visits. Listing reads each directory once (the entry type
// comes with the directory read) and costs one more lstat for every regular
// file, for its modification time; the whole root is listed before any file is
// read, so on a very large tree the time budget can run out in the listing,
// before a single file is read. A directory it cannot read is left out, links,
// FIFOs and devices are neither entered nor visited, and only an error from
// visit or a cancelled or expired ctx stops it; ctx is observed at every
// entry, directories included, in both passes.
func (osScan) Walk(ctx context.Context, root string, visit func(string) error) error {
	type file struct {
		path string
		mod  time.Time
	}
	var files []file
	var list func(dir string) error
	list = func(dir string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil // an unreadable directory (the root included) is left out
		}
		for _, d := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			p := filepath.Join(dir, d.Name())
			switch {
			case d.IsDir():
				if err := list(p); err != nil {
					return err
				}
			case d.Type().IsRegular():
				if info, err := d.Info(); err == nil { // gone since the read: not listed
					files = append(files, file{p, info.ModTime()})
				}
			}
		}
		return nil
	}
	ri, err := os.Lstat(root)
	switch {
	case err != nil:
		return nil // a missing (or unreadable) root visits nothing
	case ri.IsDir():
		if err := list(root); err != nil {
			return err
		}
	case ri.Mode().IsRegular():
		files = append(files, file{root, ri.ModTime()})
	}
	sort.Slice(files, func(i, j int) bool {
		if !files[i].mod.Equal(files[j].mod) {
			return files[i].mod.After(files[j].mod)
		}
		return files[i].path < files[j].path
	})
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := visit(f.path); err != nil {
			return err
		}
	}
	return nil
}
