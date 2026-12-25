package tokenfile

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"
)

// DefaultName is the name of the token file given to --token-file. It is
// reserved: no file in the token directory may use it.
const DefaultName = "default"

// IndexName is the grants file inside the token directory.
const IndexName = "index.toml"

// LocalSuffix ends the file name of a local-only token: <dir>/NAME.local is the
// token NAME, restricted to local models. The file name alone carries the
// restriction, so no state of index.toml can lift it.
const LocalSuffix = ".local"

// indexVersion is the only index.toml format this build reads.
const indexVersion = 1

// maxTokenFileBytes bounds what the store reads from one token or index file.
const maxTokenFileBytes = 64 << 10

var nameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// ValidName reports whether name may name a token in the directory:
// ^[a-z][a-z0-9-]{0,31}$, and not the reserved "default".
func ValidName(name string) bool { return name != DefaultName && nameRE.MatchString(name) }

// Entry is one valid token with its grants. It holds the secret value: never
// log or print it.
type Entry struct {
	Name       string
	Token      string
	HeaderMode bool
	Admin      bool
	// LocalOnly restricts the token to local models. A local-only entry never
	// has HeaderMode.
	LocalOnly bool
}

// String shows the name, grants and fingerprint, never the token value.
func (e Entry) String() string {
	return fmt.Sprintf("{%s header=%t admin=%t local=%t fp=%s}", e.Name, e.HeaderMode, e.Admin, e.LocalOnly, Fingerprint(e.Token))
}

// GoString is String, so %#v does not print the token either.
func (e Entry) GoString() string { return "tokenfile.Entry" + e.String() }

// String lists the entries by name, grants and fingerprint. Store's own
// fields are unexported, so without this fmt would print each Entry's raw
// Token (it cannot call Entry.String on an unexported field).
func (s *Store) String() string {
	parts := make([]string, 0, len(s.entries))
	for _, e := range s.entries {
		parts = append(parts, e.String())
	}
	return "tokenfile.Store[" + strings.Join(parts, " ") + "]"
}

// GoString is String, so %#v does not print a token either.
func (s *Store) GoString() string { return s.String() }

// EntryStatus is one token's state for a status listing. It carries no
// token value.
type EntryStatus struct {
	Name        string
	Default     bool
	Valid       bool
	Reason      string // why a rejected entry is invalid; empty when valid
	Fingerprint string // of the token, when it could be read
	HeaderMode  bool
	Admin       bool
	LocalOnly   bool // the token's file name ends in LocalSuffix (or, for default, a .local file holds its value)
	// Restriction says which file makes default local-only and how to undo
	// it; empty for every other entry.
	Restriction string
}

// Store is an immutable snapshot of the valid tokens. Build one with
// LoadStore; a Reloader publishes fresh ones.
type Store struct {
	entries []Entry // the default entry first, then valid names in order
	digests [][sha256.Size]byte
	status  []EntryStatus
	notes   []string // stale or mismatched index entries
	dirErr  string   // the directory could not be read (degraded)
	idxErr  string   // index.toml is malformed (grants all restrictive)
}

func newStore(entries []Entry) *Store {
	s := &Store{entries: entries}
	for _, e := range entries {
		s.digests = append(s.digests, sha256.Sum256([]byte(e.Token)))
	}
	return s
}

// Match returns the entry whose token equals presented. It hashes presented
// once and compares the digest of every entry in constant time, never exits
// early and does not branch on which entry hit.
func (s *Store) Match(presented string) (Entry, bool) {
	e, ok, _ := s.matchN(presented)
	return e, ok
}

// matchN is Match plus the number of digest comparisons made (tests assert it
// equals the number of entries, hit or miss).
func (s *Store) matchN(presented string) (Entry, bool, int) {
	h := sha256.Sum256([]byte(presented))
	found := -1
	n := 0
	for i := range s.digests {
		eq := subtle.ConstantTimeCompare(s.digests[i][:], h[:])
		found = subtle.ConstantTimeSelect(eq, i, found)
		n++
	}
	if found < 0 {
		return Entry{}, false, n
	}
	return s.entries[found], true, n
}

// Entries returns a copy of the valid entries (the default first).
func (s *Store) Entries() []Entry { return append([]Entry(nil), s.entries...) }

// Statuses lists every token the store saw, valid or rejected, the default
// first and then by name, for a status command. It holds no token value.
func (s *Store) Statuses() []EntryStatus { return append([]EntryStatus(nil), s.status...) }

// Degraded says why the store is not fully trusted: the directory could not
// be read, or index.toml is malformed (every grant restrictive). Empty when
// healthy.
func (s *Store) Degraded() string {
	var parts []string
	if s.dirErr != "" {
		parts = append(parts, s.dirErr)
	}
	if s.idxErr != "" {
		parts = append(parts, s.idxErr)
	}
	return strings.Join(parts, "; ")
}

// Notes lists every condition worth one log line: the degraded state, each
// rejected entry and each stale or mismatched index entry. It never holds a
// token value.
func (s *Store) Notes() []string {
	var out []string
	if s.dirErr != "" {
		out = append(out, "token directory: "+s.dirErr)
	}
	if s.idxErr != "" {
		out = append(out, "token index: "+s.idxErr+"; every grant is restrictive")
	}
	for _, st := range s.status {
		if !st.Valid {
			out = append(out, fmt.Sprintf("token %q rejected: %s", st.Name, st.Reason))
		}
	}
	return append(out, s.notes...)
}

// restrict makes name's entry local-only. Only for a store that is not yet
// published.
func (s *Store) restrict(name string) {
	for i := range s.entries {
		if s.entries[i].Name == name {
			s.entries[i].LocalOnly, s.entries[i].HeaderMode = true, false
		}
	}
	// A rejected file may carry the same name, and it has no entry.
	for i := range s.status {
		if s.status[i].Name == name && s.status[i].Valid {
			s.status[i].LocalOnly, s.status[i].HeaderMode = true, false
		}
	}
}

// restrictDefault is restrict for the default entry.
func (s *Store) restrictDefault() { s.restrict(DefaultName) }

// defaultLocalOnly reports whether the default entry is local-only.
func (s *Store) defaultLocalOnly() bool {
	for _, e := range s.entries {
		if e.Name == DefaultName {
			return e.LocalOnly
		}
	}
	return false
}

// restricted returns a copy of s with every peer token's grants dropped and
// dirErr set; the default and the host token keep theirs (the host's are
// pinned from its file alone). LocalOnly is a restriction, not a grant: it
// stays on every entry.
func (s *Store) restricted(dirErr string) *Store {
	c := newStore(append([]Entry(nil), s.entries...))
	c.status = append([]EntryStatus(nil), s.status...)
	c.notes, c.idxErr, c.dirErr = s.notes, s.idxErr, dirErr
	for i := range c.entries {
		if c.entries[i].Name != DefaultName && !IsHost(c.entries[i].Name) {
			c.entries[i].HeaderMode, c.entries[i].Admin = false, false
		}
	}
	for i := range c.status {
		if !c.status[i].Default && !IsHost(c.status[i].Name) {
			c.status[i].HeaderMode, c.status[i].Admin = false, false
		}
	}
	return c
}

// defaultOnly is the directory-problem fallback: host is not loaded here, so
// default is the only way in and keeps full grants; a demotion in index.toml
// lapses while the directory is unreadable (anti-lockout).
func defaultOnly(def string, dirErr string) *Store {
	s := newStore([]Entry{{Name: DefaultName, Token: def, HeaderMode: true, Admin: true}})
	s.status = []EntryStatus{{Name: DefaultName, Default: true, Valid: true, Fingerprint: Fingerprint(def), HeaderMode: true, Admin: true}}
	s.dirErr = dirErr
	return s
}

// NewDefaultStore returns a store whose only entry is the default token with
// every grant. An empty token gives a store with no entry, which matches
// nothing (an empty presented value never authenticates).
func NewDefaultStore(token string) *Store {
	if token == "" {
		return newStore(nil)
	}
	return defaultOnly(token, "")
}

// NewStaticStore returns a store of exactly the given entries, as a fixed set
// for a caller or test that has no token files. Entries are used as given.
func NewStaticStore(entries ...Entry) *Store {
	return newStore(append([]Entry(nil), entries...))
}

// Source yields the current token store; a *Reloader is one.
type Source interface{ Current() *Store }

type staticSource struct{ s *Store }

func (s staticSource) Current() *Store { return s.s }

// StaticSource is a Source that always returns s.
func StaticSource(s *Store) Source { return staticSource{s} }

// LoadStore reads the default token file and the token directory dir. An
// empty dir, or one that does not exist, gives a store of the default alone.
// A default that fails Load is an error and no store. When the directory
// exists but cannot be read, LoadStore returns a default-only store marked
// degraded together with the error. Invalid named entries never fail the
// load: they are skipped by name and shown by Statuses.
func LoadStore(defaultFile, dir string) (*Store, error) {
	s, derr, err := build(defaultFile, dir)
	if err != nil {
		return nil, err
	}
	return s, derr
}

// dirProblem says why the token directory (as Lstat saw it) may not be
// trusted, or "" when it may: a real directory (never a symlink) owned by this
// user with no group or other write bit, so nobody else can rename or delete
// a token file in it.
func dirProblem(di os.FileInfo) string {
	switch {
	case di.Mode()&fs.ModeSymlink != 0:
		return "is a symlink; use the real directory"
	case !di.IsDir():
		return "is not a directory"
	}
	if st, ok := di.Sys().(*syscall.Stat_t); ok && foreignOwner(int(st.Uid), os.Getuid()) {
		return "is owned by another user"
	}
	if di.Mode().Perm()&0o022 != 0 {
		return fmt.Sprintf("is writable by group or others (mode %04o); chmod 700", di.Mode().Perm())
	}
	return ""
}

// restrictedValues maps every value a *.local entry of dir holds to the first
// such file name, whatever the file's name, mode, owner or length, following
// symlinks. It is best effort and only ever restricts: what may authenticate
// is readNamedToken's decision. A file this user cannot read, or a directory
// it cannot list, stays undetectable.
func restrictedValues(dir string, skip ...string) map[string]string {
	out := map[string]string{}
	des, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	for _, de := range des {
		name := de.Name()
		if slices.Contains(skip, name) {
			continue
		}
		// Any case: on a case-insensitive volume NAME.LOCAL is NAME.local.
		if n := len(name) - len(LocalSuffix); n < 0 || !strings.EqualFold(name[n:], LocalSuffix) {
			continue
		}
		if v := anyValue(filepath.Join(dir, name)); v != "" && out[v] == "" {
			out[v] = name
		}
	}
	return out
}

// RestrictedBy names the .local file of dir that holds value, so a server
// reading dir restricts a token of that value to local models; "" when none
// does. Best effort, like restrictedValues.
func RestrictedBy(dir, value string) string { return restrictedValues(dir)[value] }

// anyValue is the trimmed content of the regular file at path, or "".
// O_NONBLOCK keeps a FIFO from blocking the open.
func anyValue(path string) string {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return ""
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxTokenFileBytes))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// defaultRestrictedNote says why default is local-only and the way out.
func defaultRestrictedNote(dir, file string) string {
	return fmt.Sprintf("token file %q holds the default token's value, so default is local-only: run `wt-model token rotate` or remove %s", file, filepath.Join(dir, file))
}

// build returns the snapshot, a directory-level error (the snapshot is then
// default-only), or an error for the default file (no snapshot).
func build(defaultFile, dir string) (s *Store, dirErr error, err error) {
	def, err := Load(defaultFile)
	if err != nil {
		return nil, nil, err
	}
	return buildWith(def, dir)
}

// buildWith is build with default's value given, reading dir as if the entries
// named in skip were not there.
func buildWith(def, dir string, skip ...string) (s *Store, dirErr error, err error) {
	if dir == "" {
		return defaultOnly(def, ""), nil, nil
	}
	di, lerr := os.Lstat(dir)
	if lerr != nil {
		if errors.Is(lerr, fs.ErrNotExist) {
			return defaultOnly(def, ""), nil, nil
		}
		derr := fmt.Errorf("token directory %s: %s", dir, reason(lerr))
		return defaultOnly(def, derr.Error()), derr, nil
	}
	if msg := dirProblem(di); msg != "" {
		derr := fmt.Errorf("token directory %s %s", dir, msg)
		s := defaultOnly(def, derr.Error())
		// Nothing in an untrusted directory grants, but it may still restrict.
		if file := restrictedValues(dir, skip...)[def]; file != "" {
			s.restrictDefault()
			note := defaultRestrictedNote(dir, file)
			s.status[0].Restriction = note
			s.notes = append(s.notes, note)
		}
		return s, derr, nil
	}
	des, rerr := os.ReadDir(dir)
	des = slices.DeleteFunc(des, func(de os.DirEntry) bool { return slices.Contains(skip, de.Name()) })
	if rerr != nil {
		derr := fmt.Errorf("token directory %s: %s", dir, reason(rerr))
		return defaultOnly(def, derr.Error()), derr, nil
	}

	idx, idxDef, idxErr := readIndexFull(filepath.Join(dir, IndexName))
	defG := idxDef.grants()

	st := &Store{}
	type cand struct {
		name, tok string
		local     bool
	}
	var cands []cand
	var listed = map[string]bool{}
	var rejected []EntryStatus
	files := map[string]bool{}
	for _, de := range des {
		files[de.Name()] = true
	}
	// Such a value must never authenticate as unrestricted.
	restrictedBy := restrictedValues(dir, skip...)
	for _, de := range des {
		file := de.Name()
		if file == IndexName || strings.HasPrefix(file, ".") {
			continue // the grants file; writers' temp files
		}
		// The suffix comes off first: everything but the read goes by the
		// token's name.
		name, local := strings.CutSuffix(file, LocalSuffix)
		fail := func(name, reason string) {
			rejected = append(rejected, EntryStatus{Name: name, Reason: reason, LocalOnly: local})
		}
		// Before anything keyed by name: host's grants are pinned by name.
		if local && (name == DefaultName || IsHost(name)) {
			fail(file, fmt.Sprintf("the %q token cannot be local-only", name))
			continue
		}
		listed[name] = true
		if name == DefaultName {
			fail(name, `the name "default" is reserved`)
			continue
		}
		if !nameRE.MatchString(name) {
			fail(name, "not a valid name (^[a-z][a-z0-9-]{0,31}$)")
			continue
		}
		if !IsHost(name) && files[name] && files[name+LocalSuffix] {
			if local { // one status for the pair
				fail(name, fmt.Sprintf("both %s and %s%s exist; remove one", name, name, LocalSuffix))
			}
			continue
		}
		tok, terr := readNamedToken(filepath.Join(dir, file))
		if terr != nil {
			fail(name, terr.Error())
			continue
		}
		cands = append(cands, cand{name, tok, local})
	}

	defEntry := Entry{Name: DefaultName, Token: def, HeaderMode: defG.HeaderMode, Admin: defG.Admin}
	restriction := ""
	if file := restrictedBy[def]; file != "" {
		defEntry.LocalOnly, defEntry.HeaderMode = true, false
		restriction = defaultRestrictedNote(dir, file)
		st.notes = append(st.notes, restriction)
	}
	entries := []Entry{defEntry}
	st.status = []EntryStatus{{Name: DefaultName, Default: true, Valid: true, Fingerprint: Fingerprint(def), HeaderMode: defEntry.HeaderMode, Admin: defEntry.Admin, LocalOnly: defEntry.LocalOnly, Restriction: restriction}}
	seen := map[string]string{def: DefaultName}
	sort.Slice(cands, func(i, j int) bool { return cands[i].name < cands[j].name })
	openBy := map[string]string{} // value to the first unrestricted name holding it
	for _, c := range cands {
		if !c.local && openBy[c.tok] == "" {
			openBy[c.tok] = c.name
		}
	}
	var named []EntryStatus
	for _, c := range cands {
		reject := func(reason string) {
			rejected = append(rejected, EntryStatus{Name: c.name, Fingerprint: Fingerprint(c.tok), Reason: reason, LocalOnly: c.local})
		}
		if other, dup := seen[c.tok]; dup {
			reject("same token as " + other)
			continue
		}
		// A value shared by a restricted and an unrestricted name
		// authenticates neither, whichever sorts first.
		if file, open := restrictedBy[c.tok], openBy[c.tok]; file != "" && open != "" {
			other := file
			if c.local {
				other = open
			}
			reject("same token as " + other + "; a value shared with a local-only token authenticates neither")
			continue
		}
		seen[c.tok] = c.name
		e := Entry{Name: c.name, Token: c.tok, LocalOnly: c.local}
		fp := Fingerprint(c.tok)
		if IsHost(c.name) {
			g := HostGrants()
			e.HeaderMode, e.Admin = g.HeaderMode, g.Admin
		} else if ie, ok := idx[c.name]; ok {
			if ie.FP == fp {
				e.HeaderMode, e.Admin = ie.HeaderMode && !c.local, ie.Admin
			} else {
				st.notes = append(st.notes, fmt.Sprintf("index entry %q does not match its token file (fp); grants are restrictive", c.name))
			}
		}
		entries = append(entries, e)
		named = append(named, EntryStatus{Name: c.name, Valid: true, Fingerprint: fp, HeaderMode: e.HeaderMode, Admin: e.Admin, LocalOnly: e.LocalOnly})
	}
	staleNames := make([]string, 0)
	for n := range idx {
		if !listed[n] {
			staleNames = append(staleNames, n)
		}
	}
	sort.Strings(staleNames)
	for _, n := range staleNames {
		st.notes = append(st.notes, fmt.Sprintf("index entry %q has no token file; dropped", n))
	}
	sort.Slice(rejected, func(i, j int) bool { return rejected[i].Name < rejected[j].Name })
	named = append(named, rejected...)
	sort.SliceStable(named, func(i, j int) bool { return named[i].Name < named[j].Name })
	st.status = append(st.status, named...)
	if idxErr != nil {
		st.idxErr = idxErr.Error()
		// A demotion of default may be recorded in the unreadable index, so
		// with a valid host entry (the way in) default fails closed too;
		// without one it keeps its grants, as before.
		hostValid := false
		for _, e := range entries {
			if IsHost(e.Name) {
				hostValid = true
			}
		}
		for i := range entries {
			if !IsHost(entries[i].Name) && (entries[i].Name != DefaultName || hostValid) {
				entries[i].HeaderMode, entries[i].Admin = false, false
			}
		}
		for i := range st.status {
			if !IsHost(st.status[i].Name) && (!st.status[i].Default || hostValid) {
				st.status[i].HeaderMode, st.status[i].Admin = false, false
			}
		}
	}
	st.entries = entries
	for _, e := range entries {
		st.digests = append(st.digests, sha256.Sum256([]byte(e.Token)))
	}
	return st, nil, nil
}

type indexEntry struct {
	Name       string    `toml:"name"`
	FP         string    `toml:"fp"`
	HeaderMode bool      `toml:"header_mode"`
	Admin      bool      `toml:"admin"`
	Created    time.Time `toml:"created"`
}

// indexDefault is the optional [default] table: grants of the default token.
// An absent key means true.
type indexDefault struct {
	HeaderMode *bool `toml:"header_mode"`
	Admin      *bool `toml:"admin"`
}

func (d *indexDefault) grants() Grants {
	g := Grants{HeaderMode: true, Admin: true}
	if d == nil {
		return g
	}
	if d.HeaderMode != nil {
		g.HeaderMode = *d.HeaderMode
	}
	if d.Admin != nil {
		g.Admin = *d.Admin
	}
	return g
}

type indexFile struct {
	Version int           `toml:"version"`
	Default *indexDefault `toml:"default"`
	Token   []indexEntry  `toml:"token"`
}

// readIndex returns the grants by name. An absent index is no grants and no
// error; an unreadable or malformed one is an error and no grants.
func readIndex(path string) (map[string]indexEntry, error) {
	idx, _, err := readIndexFull(path)
	return idx, err
}

// readIndexFull is readIndex plus the [default] table (nil when absent). An
// unknown key inside [default] or a value that is not a bool is malformed.
func readIndexFull(path string) (map[string]indexEntry, *indexDefault, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("%s: %s", IndexName, reason(err))
	}
	if err := checkRegularOwned(fi); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", IndexName, err)
	}
	if err := CheckMode(path, fi.Mode().Perm()); err != nil {
		return nil, nil, fmt.Errorf("%s: mode %04o is accessible by group or other", IndexName, fi.Mode().Perm())
	}
	if fi.Size() > maxTokenFileBytes {
		return nil, nil, fmt.Errorf("%s: too large", IndexName)
	}
	raw, err := readBounded(path)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %s", IndexName, err)
	}
	var f indexFile
	md, err := toml.Decode(string(raw), &f)
	if err != nil {
		return nil, nil, fmt.Errorf("%s is malformed: %v", IndexName, err)
	}
	for _, k := range md.Undecoded() {
		switch {
		case len(k) == 0 || k[0] == "token":
			// An unknown key inside a [[token]] entry stays tolerated.
		case k[0] == "default":
			return nil, nil, fmt.Errorf("%s is malformed: unknown key %q in [default]", IndexName, k.String())
		default:
			// A misspelled table such as [defualt] would otherwise leave
			// default with full grants and no message.
			return nil, nil, fmt.Errorf("%s is malformed: unknown key %q (did you mean [default]?)", IndexName, k.String())
		}
	}
	if f.Version != indexVersion {
		return nil, nil, fmt.Errorf("%s has unsupported version %d", IndexName, f.Version)
	}
	out := make(map[string]indexEntry, len(f.Token))
	for _, e := range f.Token {
		if _, dup := out[e.Name]; dup {
			return nil, nil, fmt.Errorf("%s lists %q twice", IndexName, e.Name)
		}
		out[e.Name] = e
	}
	return out, f.Default, nil
}

// readBounded opens path without following a symlink or blocking on a FIFO,
// re-checks the opened file (regular, this user's, within maxTokenFileBytes)
// and reads it, so a file swapped in after the caller's Lstat is not read.
func readBounded(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, errors.New(reason(err))
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, errors.New(reason(err))
	}
	if err := checkRegularOwned(fi); err != nil {
		return nil, err
	}
	if fi.Size() > maxTokenFileBytes {
		return nil, errors.New("too large")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxTokenFileBytes))
	if err != nil {
		return nil, errors.New(reason(err))
	}
	return raw, nil
}

func checkRegularOwned(fi os.FileInfo) error {
	if !fi.Mode().IsRegular() {
		if fi.Mode()&os.ModeSymlink != 0 {
			return errors.New("is a symlink, not a regular file")
		}
		return errors.New("is not a regular file")
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && foreignOwner(int(st.Uid), os.Getuid()) {
		return errors.New("is owned by another user")
	}
	return nil
}

// foreignOwner reports whether a file's owner is not the running user.
func foreignOwner(fileUID, myUID int) bool { return fileUID != myUID }

// readNamedToken reads one token file of the directory: a regular file
// (never a symlink) of this user, mode 0600 or stricter, holding a token of
// at least MinLength. The returned error says why in a sentence with no
// value in it.
func readNamedToken(path string) (string, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("cannot be inspected: %s", reason(err))
	}
	if err := checkRegularOwned(fi); err != nil {
		return "", err
	}
	if err := CheckMode(path, fi.Mode().Perm()); err != nil {
		return "", fmt.Errorf("mode %04o is accessible by group or other", fi.Mode().Perm())
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", fmt.Errorf("cannot be read: %s", reason(err))
	}
	defer f.Close()
	fi2, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("cannot be read: %s", reason(err))
	}
	if err := checkRegularOwned(fi2); err != nil {
		return "", err
	}
	if fi2.Size() > maxTokenFileBytes {
		return "", fmt.Errorf("is larger than %d bytes", maxTokenFileBytes)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxTokenFileBytes))
	if err != nil {
		return "", fmt.Errorf("cannot be read: %s", reason(err))
	}
	tok, err := Parse(path, fi2.Mode().Perm(), raw)
	if err != nil {
		var te *Error
		if errors.As(err, &te) && te.Kind == KindEmpty {
			return "", errors.New("is empty")
		}
		return "", errors.New("is not a valid token file")
	}
	if Short(tok) {
		return "", fmt.Errorf("token is shorter than %d characters", MinLength)
	}
	return tok, nil
}
