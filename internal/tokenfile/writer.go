package tokenfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Errors the writer returns (test with errors.Is).
var (
	// ErrIndexMalformed is wrapped by Add, Revoke's report and HasEntry when
	// index.toml cannot be read or parsed. A rewrite would drop other tokens'
	// grants, so Add refuses and Revoke leaves the index alone.
	ErrIndexMalformed = errors.New("index.toml is malformed")
	// ErrExists is returned by Add when the token file is already there.
	ErrExists = errors.New("token already exists")
	// ErrNotFound is returned when neither an index entry nor a token file
	// exists for the name.
	ErrNotFound = errors.New("token not found")
)

// Grants are the scopes of one named token.
type Grants struct{ HeaderMode, Admin bool }

// AddResult says what Add wrote. It holds no token value.
type AddResult struct {
	Fingerprint          string
	IndexPath, TokenPath string
}

// RevokeResult says which halves of a revoke were done. It holds no token
// value.
type RevokeResult struct {
	IndexEntryRemoved bool   // an index entry existed and was dropped
	FileRemoved       bool   // the token file existed and was removed
	IndexSkipped      bool   // index.toml is malformed and was left untouched
	Fingerprint       string // of the token file, when it could be read
}

// lockDir takes an exclusive flock on <dir>/.lock (a dot name the reader
// skips) and returns the release function.
func lockDir(dir string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("lock token directory: %s", reason(err))
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, fmt.Errorf("lock token directory: %v", err)
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

// sweepTemps removes the dot-named temp files a killed writer left behind. A
// temp file for a token holds its value, and the reader skips dot names, so
// nothing else would ever remove it. Every writer holds the directory lock for
// the whole of its temp-and-rename, so under the lock none is in flight.
func sweepTemps(dir string) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".tmp-") && !e.IsDir() {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

func checkName(name string) error {
	if name == DefaultName {
		return fmt.Errorf("the name %q is reserved for the default token (rotate it with `wt-model token rotate`)", DefaultName)
	}
	if !ValidName(name) {
		return fmt.Errorf("invalid token name %q (want ^[a-z][a-z0-9-]{0,31}$)", name)
	}
	return nil
}

// checkDir requires an existing token directory to be trustworthy.
func checkDir(dir string) error {
	di, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if msg := dirProblem(di); msg != "" {
		return fmt.Errorf("token directory %s %s", dir, msg)
	}
	return nil
}

// ensureDir creates dir at 0700 when absent, else requires it to pass dirProblem.
func ensureDir(dir string) error {
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("create token directory %s: %s", dir, reason(err))
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return fmt.Errorf("create token directory %s: %s", dir, reason(err))
		}
	} else if err != nil {
		return fmt.Errorf("token directory %s: %s", dir, reason(err))
	}
	if err := checkDir(dir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("token directory %s: %s", dir, reason(err))
		}
		return err
	}
	return nil
}

// readIdx reads the index, wrapping any failure in ErrIndexMalformed.
func readIdx(dir string) (map[string]indexEntry, error) {
	idx, err := readIndex(filepath.Join(dir, IndexName))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrIndexMalformed, err)
	}
	return idx, nil
}

// writeAtomic writes data to dir/final at 0600 through a dot-named temp file
// in dir and a rename; the temp file is removed on any error.
func writeAtomic(dir, final, tmpPrefix string, data []byte) (err error) {
	f, err := os.CreateTemp(dir, ".tmp-"+tmpPrefix+"-*")
	if err != nil {
		return errors.New(reason(err))
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			os.Remove(tmp)
		}
	}()
	if err = f.Chmod(0o600); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return errors.New(reason(err))
	}
	if err = os.Rename(tmp, filepath.Join(dir, final)); err != nil {
		return errors.New(reason(err))
	}
	return nil
}

// rewriteIndex rewrites index.toml with the entries, sorted by name.
func rewriteIndex(dir string, idx map[string]indexEntry) error {
	names := make([]string, 0, len(idx))
	for n := range idx {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("version = 1\n")
	for _, n := range names {
		e := idx[n]
		b.WriteString("\n[[token]]\n")
		fmt.Fprintf(&b, "name = %s\nfp = %s\nheader_mode = %t\nadmin = %t\n", strconv.Quote(e.Name), strconv.Quote(e.FP), e.HeaderMode, e.Admin)
		if !e.Created.IsZero() {
			fmt.Fprintf(&b, "created = %s\n", e.Created.UTC().Format(time.RFC3339))
		}
	}
	return writeAtomic(dir, IndexName, "index", []byte(b.String()))
}

// Add writes the token file for name (mode 0600, new only) and then its index
// entry with the grants, creating dir at 0700 when absent. It refuses an
// invalid name, a short token, an existing token file and a malformed index
// (before writing anything). An existing index entry for name is replaced.
// If the index write fails after the file landed, the error says the file
// was kept (it is valid, with restrictive grants).
func Add(dir, name, token string, g Grants, now time.Time) (AddResult, error) {
	return add(dir, name, token, g, now, writeHooks{})
}

// writeHooks lets a test stop a write between its two steps, to pin the order
// that makes every crash point safe. A nil hook does nothing.
type writeHooks struct {
	// afterFirst runs after add's token file or revoke's index entry (the
	// first step) has landed; an error from it ends the call there.
	afterFirst func() error
}

// CheckAdd reports, without writing anything (the directory is not created),
// the refusals Add would make for name in dir that do not depend on the token:
// an invalid or reserved name, an untrusted directory, a token file already
// there and a malformed index.toml. A directory that does not exist yet is
// fine. It is for a dry run.
func CheckAdd(dir, name string) error {
	if err := checkName(name); err != nil {
		return err
	}
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("token directory %s: %s", dir, reason(err))
	}
	if err := checkDir(dir); err != nil {
		return err
	}
	tokPath := filepath.Join(dir, name)
	if _, err := os.Lstat(tokPath); err == nil {
		return fmt.Errorf("%w: %s", ErrExists, tokPath)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("inspect %s: %s", tokPath, reason(err))
	}
	if _, err := readIdx(dir); err != nil {
		return fmt.Errorf("%w; nothing would be written (fix or remove %s first)", err, filepath.Join(dir, IndexName))
	}
	return nil
}

func add(dir, name, token string, g Grants, now time.Time, hk writeHooks) (AddResult, error) {
	if err := checkName(name); err != nil {
		return AddResult{}, err
	}
	if Short(token) || strings.ContainsAny(token, "\r\n") || strings.TrimSpace(token) != token {
		return AddResult{}, fmt.Errorf("token for %q is shorter than %d characters, has a line break or has leading or trailing space", name, MinLength)
	}
	if err := ensureDir(dir); err != nil {
		return AddResult{}, err
	}
	unlock, err := lockDir(dir)
	if err != nil {
		return AddResult{}, err
	}
	defer unlock()
	sweepTemps(dir)

	tokPath := filepath.Join(dir, name)
	if _, err := os.Lstat(tokPath); err == nil {
		return AddResult{}, fmt.Errorf("%w: %s", ErrExists, tokPath)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return AddResult{}, fmt.Errorf("inspect %s: %s", tokPath, reason(err))
	}
	idx, err := readIdx(dir)
	if err != nil {
		return AddResult{}, fmt.Errorf("%w; nothing was written (fix or remove %s first)", err, filepath.Join(dir, IndexName))
	}
	if err := writeAtomic(dir, name, name, []byte(token+"\n")); err != nil {
		return AddResult{}, fmt.Errorf("write token file %s: %v", tokPath, err)
	}
	if hk.afterFirst != nil {
		if err := hk.afterFirst(); err != nil {
			return AddResult{}, err
		}
	}
	fp := Fingerprint(token)
	if idx == nil {
		idx = map[string]indexEntry{}
	}
	idx[name] = indexEntry{Name: name, FP: fp, HeaderMode: g.HeaderMode, Admin: g.Admin, Created: now.UTC()}
	if err := rewriteIndex(dir, idx); err != nil {
		return AddResult{}, fmt.Errorf("write %s: %v; the token file %s was kept (valid, with no grants); run add again after removing it with revoke", IndexName, err, tokPath)
	}
	return AddResult{Fingerprint: fp, IndexPath: filepath.Join(dir, IndexName), TokenPath: tokPath}, nil
}

// Revoke removes name's index entry and then its token file. An interrupted
// revoke is finished by running it again; the result says which halves were
// removed. A malformed index is left untouched (IndexSkipped). ErrNotFound
// only when neither half existed.
func Revoke(dir, name string) (RevokeResult, error) {
	return revoke(dir, name, writeHooks{})
}

func revoke(dir, name string, hk writeHooks) (RevokeResult, error) {
	if err := checkName(name); err != nil {
		return RevokeResult{}, err
	}
	if err := checkDir(dir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return RevokeResult{}, fmt.Errorf("%w: %q (no token directory %s)", ErrNotFound, name, dir)
		}
		return RevokeResult{}, err
	}
	unlock, err := lockDir(dir)
	if err != nil {
		return RevokeResult{}, err
	}
	defer unlock()
	sweepTemps(dir)

	var res RevokeResult
	idx, ierr := readIdx(dir)
	if ierr != nil {
		res.IndexSkipped = true
	} else if _, ok := idx[name]; ok {
		delete(idx, name)
		if err := rewriteIndex(dir, idx); err != nil {
			return res, fmt.Errorf("write %s: %v; the token file was not removed, run revoke again", IndexName, err)
		}
		res.IndexEntryRemoved = true
		if hk.afterFirst != nil {
			if err := hk.afterFirst(); err != nil {
				return res, err
			}
		}
	}

	tokPath := filepath.Join(dir, name)
	if _, err := os.Lstat(tokPath); err == nil {
		if tok, rerr := readNamedToken(tokPath); rerr == nil {
			res.Fingerprint = Fingerprint(tok)
		}
		if err := os.Remove(tokPath); err != nil {
			if res.IndexEntryRemoved {
				return res, fmt.Errorf("remove %s: %s; its index entry is already gone, so the token is still accepted with no grants: run revoke again", tokPath, reason(err))
			}
			return res, fmt.Errorf("remove %s: %s", tokPath, reason(err))
		}
		res.FileRemoved = true
	} else if !errors.Is(err, fs.ErrNotExist) {
		return res, fmt.Errorf("inspect %s: %s", tokPath, reason(err))
	}
	if !res.IndexEntryRemoved && !res.FileRemoved {
		return res, fmt.Errorf("%w: %q", ErrNotFound, name)
	}
	return res, nil
}

// ReadNamed returns the token of name's file after the reader's checks
// (regular file, this user's, mode 0600 or stricter, long enough). ErrNotFound
// when the file is absent. The error never holds the value.
func ReadNamed(dir, name string) (string, error) {
	if err := checkName(name); err != nil {
		return "", err
	}
	path := filepath.Join(dir, name)
	if _, err := os.Lstat(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("%w: %q", ErrNotFound, name)
		}
		return "", fmt.Errorf("token %q: %s", name, reason(err))
	}
	tok, err := readNamedToken(path)
	if err != nil {
		return "", fmt.Errorf("token file %s %v", path, err)
	}
	return tok, nil
}

// HasEntry reports whether index.toml has an entry for name. An absent index
// is false; a malformed one is an error wrapping ErrIndexMalformed.
func HasEntry(dir, name string) (bool, error) {
	idx, err := readIdx(dir)
	if err != nil {
		return false, err
	}
	_, ok := idx[name]
	return ok, nil
}
