package tokenfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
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
	// ErrAmbiguous is returned when a name has both a plain and a .local token
	// file: the store accepts neither.
	ErrAmbiguous = errors.New("token has both a plain and a " + LocalSuffix + " file")
)

// Grants are the scopes of one named token. LocalOnly is a restriction carried
// by the token file's name, never by index.toml.
type Grants struct{ HeaderMode, Admin, LocalOnly bool }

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

// validValue reports whether token may be written as a token's value: long
// enough, one line, no leading or trailing space.
func validValue(token string) bool {
	return !Short(token) && !strings.ContainsAny(token, "\r\n") && strings.TrimSpace(token) == token
}

// namedForms returns the paths of name's token files that exist, the plain one
// first.
func namedForms(dir, name string) ([]string, error) {
	var found []string
	for _, p := range []string{filepath.Join(dir, name), filepath.Join(dir, name+LocalSuffix)} {
		if _, err := os.Lstat(p); err == nil {
			found = append(found, p)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("inspect %s: %s", p, reason(err))
		}
	}
	return found, nil
}

// existsError is the refusal of an add over found (namedForms' answer): it
// says which form is there, since the other one could not be added beside it.
func existsError(found []string) error {
	forms := make([]string, len(found))
	for i, p := range found {
		form := "plain form, not local-only"
		if strings.HasSuffix(p, LocalSuffix) {
			form = "local-only form"
		}
		forms[i] = fmt.Sprintf("%s (the %s)", p, form)
	}
	return fmt.Errorf("%w: %s", ErrExists, strings.Join(forms, " and "))
}

// NamedPath returns name's token file in dir, NAME or NAME.local, and whether
// it is the local-only form. ErrNotFound when neither exists, ErrAmbiguous
// when both do. The host token has the plain form only, as in the store.
func NamedPath(dir, name string) (path string, localOnly bool, err error) {
	if err := checkName(name); err != nil {
		return "", false, err
	}
	found, err := namedForms(dir, name)
	if IsHost(name) {
		found = slices.DeleteFunc(found, func(p string) bool { return strings.HasSuffix(p, LocalSuffix) })
	}
	switch {
	case err != nil:
		return "", false, err
	case len(found) == 0:
		return "", false, fmt.Errorf("%w: %q", ErrNotFound, name)
	case len(found) > 1:
		return "", false, fmt.Errorf("%w: %q in %s; revoke it and add it again", ErrAmbiguous, name, dir)
	}
	return found[0], strings.HasSuffix(found[0], LocalSuffix), nil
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

// existingDir is checkDir for an operation on name's existing token: a missing
// directory is ErrNotFound.
func existingDir(dir, name string) error {
	err := checkDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %q (no token directory %s)", ErrNotFound, name, dir)
	}
	return err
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

// rewriteIndex rewrites index.toml with the entries, sorted by name, keeping
// the [default] table the file now has (a caller holds the directory lock).
// When the file cannot be re-read it writes nothing and returns the error
// (wrapping ErrIndexMalformed): going on without the [default] table would
// give a demoted default its grants back.
func rewriteIndex(dir string, idx map[string]indexEntry) error {
	_, def, err := readIndexFull(filepath.Join(dir, IndexName))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrIndexMalformed, err)
	}
	var g *Grants
	if def != nil {
		v := def.grants()
		g = &v
	}
	return rewriteIndexDefault(dir, idx, g)
}

// rewriteIndexDefault is rewriteIndex with the [default] table given (nil
// writes none).
func rewriteIndexDefault(dir string, idx map[string]indexEntry, def *Grants) error {
	names := make([]string, 0, len(idx))
	for n := range idx {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("version = 1\n")
	if def != nil {
		fmt.Fprintf(&b, "\n[default]\nheader_mode = %t\nadmin = %t\n", def.HeaderMode, def.Admin)
	}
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
	// beforeIndex runs under the lock right before the index is rewritten,
	// after the writer's own read of it (a test changes the file there).
	beforeIndex func()
}

func (hk writeHooks) runBeforeIndex() {
	if hk.beforeIndex != nil {
		hk.beforeIndex()
	}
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
	if found, err := namedForms(dir, name); err != nil {
		return err
	} else if len(found) > 0 {
		return existsError(found)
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
	if g.LocalOnly && (IsHost(name) || g.HeaderMode) {
		return AddResult{}, fmt.Errorf("token %q cannot be local-only: neither the host token nor a header-mode token can be", name)
	}
	if IsHost(name) {
		g = HostGrants() // pinned whatever the caller asked
	}
	if !validValue(token) {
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

	if found, err := namedForms(dir, name); err != nil {
		return AddResult{}, err
	} else if len(found) > 0 {
		return AddResult{}, existsError(found)
	}
	file := name
	if g.LocalOnly {
		file += LocalSuffix
	}
	tokPath := filepath.Join(dir, file)
	idx, err := readIdx(dir)
	if err != nil {
		return AddResult{}, fmt.Errorf("%w; nothing was written (fix or remove %s first)", err, filepath.Join(dir, IndexName))
	}
	if err := writeAtomic(dir, file, name, []byte(token+"\n")); err != nil {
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
	hk.runBeforeIndex()
	if err := rewriteIndex(dir, idx); err != nil {
		return AddResult{}, fmt.Errorf("write %s: %v; the token file %s was kept (valid, with no grants); run add again after removing it with revoke", IndexName, err, tokPath)
	}
	return AddResult{Fingerprint: fp, IndexPath: filepath.Join(dir, IndexName), TokenPath: tokPath}, nil
}

// Revoke removes name's index entry and then its token file (both NAME and
// NAME.local when both exist). An interrupted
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
	if err := existingDir(dir, name); err != nil {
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
		hk.runBeforeIndex()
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

	// Both forms go. The plain one first: an interrupted revoke must never
	// leave the unrestricted file without its .local twin.
	found, err := namedForms(dir, name)
	if err != nil {
		return res, err
	}
	for _, tokPath := range found {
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
	}
	if !res.IndexEntryRemoved && !res.FileRemoved {
		return res, fmt.Errorf("%w: %q", ErrNotFound, name)
	}
	return res, nil
}

// RotateResult says what Rotate did (or, from CheckRotate, would do). It holds
// no token value.
type RotateResult struct {
	OldFingerprint, Fingerprint string // Fingerprint is empty from CheckRotate
	HadEntry                    bool   // the index had an entry for name
	GrantsKept                  bool   // the entry's fp matched the old file, so its grants went to the new value
	Grants                      Grants // the grants in force for the new value (only LocalOnly, from the file name, when not kept or no entry)
}

// rotateState is what Rotate and CheckRotate read and decide alike.
type rotateState struct {
	path string // the token file, NAME or NAME.local
	old  string
	idx  map[string]indexEntry
	res  RotateResult
}

// inspectRotate applies the refusals that do not depend on the new value and
// works out what a rotate would keep. The caller holds the lock when it
// writes.
func inspectRotate(dir, name string) (rotateState, error) {
	if err := checkName(name); err != nil {
		return rotateState{}, err
	}
	if err := existingDir(dir, name); err != nil {
		return rotateState{}, err
	}
	return inspectRotateLocked(dir, name)
}

func inspectRotateLocked(dir, name string) (rotateState, error) {
	path, local, err := NamedPath(dir, name)
	var old string
	if err == nil {
		old, err = readAt(path)
	}
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return rotateState{}, fmt.Errorf("%w: %q has no token file in %s (an index entry alone is a half-finished revoke: finish it with `revoke`, or create the token with `add`)", ErrNotFound, name, dir)
		}
		return rotateState{}, err
	}
	idx, err := readIdx(dir)
	if err != nil {
		return rotateState{}, fmt.Errorf("%w; nothing would be written (fix or remove %s first)", err, filepath.Join(dir, IndexName))
	}
	st := rotateState{path: path, old: old, idx: idx}
	st.res.OldFingerprint = Fingerprint(old)
	st.res.Grants.LocalOnly = local
	if e, ok := idx[name]; ok {
		st.res.HadEntry = true
		if e.FP == st.res.OldFingerprint {
			st.res.GrantsKept = true
			st.res.Grants = Grants{HeaderMode: e.HeaderMode && !local, Admin: e.Admin, LocalOnly: local}
		}
	}
	return st, nil
}

// CheckRotate reports, without writing anything (no lock file, no directory),
// the refusals Rotate would make for name that do not depend on the new value,
// and what it would keep. Fingerprint is empty. It is for a dry run.
func CheckRotate(dir, name string) (RotateResult, error) {
	st, err := inspectRotate(dir, name)
	return st.res, err
}

// Rotate replaces name's token value with newToken, keeping its grants. The
// token file lands first (rename over the old one: the old value is invalid
// from then on), then the index entry is rewritten with the new fingerprint.
// Grants are carried over only when the entry's fp equalled the old file's
// fingerprint; otherwise the entry is rewritten with no grants (a token whose
// fp had drifted was already restrictive and is never re-granted). A name
// with no index entry gets none. A crash between the two steps leaves the new
// value valid with an fp mismatch, so restrictive (fail closed); running
// Rotate again from that state completes it, but with GrantsKept=false,
// because the entry's fp is then the value before the interrupted run: the
// grants must be restored by revoke and add, or by repairing the index.
// It refuses an invalid or reserved name, a missing directory or file
// (ErrNotFound), a token file the reader would reject, a malformed index
// (nothing written), a value equal to the old one and an invalid new value.
// The error never holds a token value.
func Rotate(dir, name, newToken string) (RotateResult, error) {
	return rotate(dir, name, newToken, writeHooks{})
}

func rotate(dir, name, newToken string, hk writeHooks) (RotateResult, error) {
	if err := checkName(name); err != nil {
		return RotateResult{}, err
	}
	if !validValue(newToken) {
		return RotateResult{}, fmt.Errorf("new token for %q is shorter than %d characters, has a line break or has leading or trailing space", name, MinLength)
	}
	if err := existingDir(dir, name); err != nil {
		return RotateResult{}, err
	}
	unlock, err := lockDir(dir)
	if err != nil {
		return RotateResult{}, err
	}
	defer unlock()
	sweepTemps(dir)

	st, err := inspectRotateLocked(dir, name)
	if err != nil {
		return st.res, err
	}
	if st.old == newToken {
		return st.res, fmt.Errorf("the new token for %q equals its current value; nothing was written", name)
	}
	res := st.res
	res.Fingerprint = Fingerprint(newToken)
	tokPath := st.path // the same file: writing NAME over NAME.local would make an unrestricted twin
	if err := writeAtomic(dir, filepath.Base(tokPath), name, []byte(newToken+"\n")); err != nil {
		return RotateResult{}, fmt.Errorf("write token file %s: %v", tokPath, err)
	}
	if hk.afterFirst != nil {
		if err := hk.afterFirst(); err != nil {
			return res, err
		}
	}
	if res.HadEntry {
		e := st.idx[name]
		e.FP = res.Fingerprint
		if !res.GrantsKept {
			e.HeaderMode, e.Admin = false, false
		}
		st.idx[name] = e
		hk.runBeforeIndex()
		if err := rewriteIndex(dir, st.idx); err != nil {
			return res, fmt.Errorf("write %s: %v; the new token file %s was kept (valid, with no grants until the index is repaired) and the old value no longer works; rotate again to finish, which drops the grants (the entry no longer matches the file): revoke and add the token again to restore them", IndexName, err, tokPath)
		}
	}
	return res, nil
}

// ReadNamed returns the token of name's file (NAME or NAME.local) after the
// reader's checks (regular file, this user's, mode 0600 or stricter, long
// enough). ErrNotFound when the file is absent, ErrAmbiguous when both forms
// exist. The error never holds the value.
func ReadNamed(dir, name string) (string, error) {
	path, _, err := NamedPath(dir, name)
	if err != nil {
		return "", err
	}
	return readAt(path)
}

// readAt is readNamedToken with the path in the error.
func readAt(path string) (string, error) {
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
