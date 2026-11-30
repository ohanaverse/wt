package scores

import (
	"errors"
	"io"
	"os"
	"sync"

	"github.com/ohanaverse/local-ai-setup/wt/internal/identity"
)

// The one-line reasons the file itself gives no scores. PR2 prints them
// verbatim, so none names a path.
const (
	problemMissing    = "no scores file"
	problemUnreadable = "scores file cannot be read"
	problemNotRegular = "scores file is not a regular file"
	problemOversized  = "scores file is over 16 MiB"
)

// cacheKey is what says the file is the one already parsed: the path, the
// modification time and the size. A rewrite that keeps the last two the same
// is not noticed.
type cacheKey struct {
	path            string
	mtimeNano, size int64
}

// loader reads a scores file through a one-entry cache. The cache holds what
// the file says (a rawDoc), never a Result: every call resolves it again
// against the catalog it was given, so an identity-catalog change (the host
// builds the catalog per request, and an overlay edit alters it) takes effect
// with the scores file untouched, and a Result is always a fresh copy.
type loader struct {
	mu sync.Mutex // held for the whole load: one read and parse at a time
	// limit is the most bytes read (MaxFileSize; tests lower it).
	limit int64
	// beforeOpen, when set, runs between the stat and the open (a test swaps
	// the file for a named pipe there).
	beforeOpen func()
	// afterOpen, when set, runs after the open and the cache check and before
	// the read (a test grows the file there).
	afterOpen func()

	key  cacheKey
	raw  rawDoc
	have bool

	// parses, reads and lastRead count the work done, for the tests.
	parses, reads, lastRead int
}

func newLoader() *loader { return &loader{limit: MaxFileSize} }

// processLoader is the process's one cache. A cache is process state, so this
// is the documented exception to the per-call seam rule; tests use newLoader.
var processLoader = newLoader()

// Load reads the scores file at path against the identity catalog (nil is no
// catalog) through a cache keyed by (path, mtime, size). It never fails: a
// file that gives no scores is a Result that is not Usable, with Info.Problem
// saying why in one line that never names the path. Result.Path is path.
func Load(path string, cat *identity.Catalog) Result {
	return processLoader.load(path, cat)
}

// load is Load on one loader. The order is the safety property: the path is
// statted before it is opened, so a named pipe is refused without being
// opened (an open would block), and the open itself never waits
// (openNoBlock), so a pipe swapped in between is refused from the opened
// file's own stat, before any read; the size is judged from the stat, so an
// oversized file is never read; and the read stops one byte past the limit, so
// a file that grows after the stat cannot be read without bound. Nothing a
// failure produced is cached.
func (l *loader) load(path string, cat *identity.Catalog) Result {
	l.mu.Lock()
	defer l.mu.Unlock()

	fail := func(problem string) Result {
		return Result{Info: Info{Problem: problem, StaleSources: []string{}}, Path: path, Notes: []string{}}
	}
	if path == "" {
		return fail(problemMissing)
	}
	fi, err := os.Stat(path)
	if err != nil {
		return fail(statProblem(err))
	}
	if p := l.refuse(fi); p != "" {
		return fail(p)
	}
	if l.beforeOpen != nil {
		l.beforeOpen()
	}
	f, err := openNoBlock(path)
	if err != nil {
		return fail(statProblem(err))
	}
	defer f.Close()
	// The file may have been replaced since the stat: judge and key the one
	// that was opened.
	if fi, err = f.Stat(); err != nil {
		return fail(problemUnreadable)
	}
	if p := l.refuse(fi); p != "" {
		return fail(p)
	}
	key := cacheKey{path: path, mtimeNano: fi.ModTime().UnixNano(), size: fi.Size()}
	if !l.have || l.key != key {
		if l.afterOpen != nil {
			l.afterOpen()
		}
		data, err := io.ReadAll(io.LimitReader(f, l.limit+1))
		l.reads++
		l.lastRead = len(data)
		if err != nil {
			return fail(problemUnreadable)
		}
		if int64(len(data)) > l.limit {
			return fail(problemOversized)
		}
		l.raw, l.key, l.have = parseFile(data), key, true
		l.parses++
	}
	res := resolve(l.raw, cat)
	res.Path = path
	return res
}

// refuse is the problem a stat gives, "" when the file may be read: not a
// regular file, or over the limit.
func (l *loader) refuse(fi os.FileInfo) string {
	switch {
	case !fi.Mode().IsRegular():
		return problemNotRegular
	case fi.Size() > l.limit:
		return problemOversized
	}
	return ""
}

// statProblem is the problem for a failed stat or open: an absent path
// (including a dangling link) is missing, anything else cannot be read.
func statProblem(err error) string {
	if errors.Is(err, os.ErrNotExist) {
		return problemMissing
	}
	return problemUnreadable
}
