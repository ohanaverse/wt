package slotedit

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/profilehome"
	"github.com/ohanaverse/wt/internal/profiles"
)

// Options configures Apply.
type Options struct {
	Drivers  profiles.SlotDrivers
	ModelIDs []string // catalog row ids (models and aliases) a slot of Target may name
	// IDsWhere names where ModelIDs came from in the refusal of an unknown
	// id ("in the registry" on the host); "" means "on the model server".
	IDsWhere string
	// Target is the profile that must be usable afterwards; "" for a
	// removal, where no profile is checked for usability or ids.
	Target string
	Now    func() time.Time // backup timestamp; time.Now when nil
	// ExpectMTime is the file's modification time when the caller read it
	// (a form's load). Under the lock Apply refuses with ErrChanged, writing
	// nothing, when the file's mtime differs or the file is gone. The zero
	// time skips the check, so a caller that saw no file has no guard
	// against one created since.
	ExpectMTime time.Time
	// Auto makes the file profiles.toml (automatic profiles) rather than
	// slot-profiles.toml: the result must parse with profiles.ParseStore, may
	// not gain an unknown key, and must pass CheckAuto when it is set.
	// Drivers, ModelIDs and Target are not used.
	Auto bool
	// CheckAuto judges one automatic profile, the one at index i of the
	// edited file. The host writers (the wt-model profile commands and the
	// Profiles tab) set it to profiles.ValidateEntry against the agents'
	// mechanisms; nil checks nothing beyond the parse. Apply refuses only a
	// problem the edit makes: an entry that fails is excused when the old
	// file holds an identical entry (each old entry excuses one new one), so
	// a profile already broken blocks no unrelated edit, the way a slot
	// profile that was not usable before may stay so.
	CheckAuto func(i int, p profiles.Profile) error
}

// ErrChanged is Apply's refusal when the file changed since the caller read
// it (Options.ExpectMTime). Nothing is written; reload and edit again.
var ErrChanged = errors.New("the file changed since it was loaded; reload it and edit again")

type profKey struct{ agent, name string }

// Apply reads path (a missing file is empty input), runs edit on its bytes,
// checks the result and writes it atomically after backing the old file up.
// A file in the wt-model home (config.ModelHome) is backed up by
// profilehome.Backup into the home's backups directory, which keeps the
// newest 20; any other file is copied to <path>.bak-<20060102-150405> beside
// it (a "-2", "-3" ... suffix on a collision). It returns the backup path,
// "" when there was nothing to back up.
//
// The whole read-edit-write runs under a flock on <path>.lock
// (config.WithFileLock), like every other read-modify-write wt performs:
// two concurrent `wt-model profile slots` edits otherwise both start from the
// same bytes, and the second rename silently drops the first edit.
//
// Apply refuses, leaving the file untouched and writing no backup, when the
// file's mtime is not ExpectMTime (ErrChanged); the new text does not parse;
// it gains a key the schema does not name. For a slot file it also refuses
// when Target is not usable; a slot of Target names an id outside ModelIDs;
// or a profile still present (matched by agent and name) was usable before
// and is not now. For an automatic file (Auto) it refuses an entry CheckAuto
// fails that the old file did not already hold.
func Apply(path string, edit func([]byte) ([]byte, error), o Options) (backup string, err error) {
	inHome := underModelHome(path)
	homePath := path // profilehome.Backup names the backup after the path the caller gave
	// Write through a symlink and keep the file's mode: WriteFileAtomic
	// renames over its path, which would replace a link and reset the mode.
	mode := os.FileMode(0o644)
	if resolved, rerr := filepath.EvalSymlinks(path); rerr == nil {
		path = resolved
		if st, serr := os.Stat(path); serr == nil {
			mode = st.Mode().Perm()
		}
	} else if lst, lerr := os.Lstat(path); lerr == nil && lst.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%s is a dangling symlink (its target does not exist); fix or remove the link first", path)
	}
	inHome = inHome || underModelHome(path)
	if inHome && mode == 0o644 && !fileExists(path) {
		// A profile file created in the wt-model home is private from the
		// start: its env can carry tokens (profile import writes 0600 for the
		// same reason), and an existing file keeps whatever mode it has.
		mode = 0o600
	}
	err = config.WithFileLock(path+".lock", func() error {
		if !o.ExpectMTime.IsZero() {
			st, serr := os.Stat(path)
			if serr != nil && !errors.Is(serr, fs.ErrNotExist) {
				return serr
			}
			if serr != nil || !st.ModTime().Equal(o.ExpectMTime) {
				return fmt.Errorf("%s: %w", path, ErrChanged)
			}
		}
		old, err := os.ReadFile(path)
		existed := err == nil
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		newData, err := edit(old)
		if err != nil {
			return err
		}
		if o.Auto {
			err = checkAuto(old, newData, o)
		} else {
			err = checkSlots(old, newData, o)
		}
		if err != nil {
			return err
		}
		if existed {
			if inHome {
				backup, err = profilehome.Backup(homePath)
			} else {
				backup, err = writeBackup(path, old, mode, o)
			}
			if err != nil {
				return err
			}
		}
		if err := config.WriteFileAtomic(path, newData, mode); err != nil {
			if backup != "" && !inHome {
				_ = os.Remove(backup)
			}
			return err
		}
		return nil
	})
	return backup, err
}

// checkSlots re-parses a slot file's old and new text and runs check.
func checkSlots(old, newData []byte, o Options) error {
	before, err := profiles.ParseSlots(old)
	if err != nil {
		// The existing file is already broken; nothing to compare against.
		before = profiles.SlotStore{}
	}
	after, err := profiles.ParseSlots(newData)
	if err != nil {
		return fmt.Errorf("edited file does not parse: %w", err)
	}
	return check(before, after, o)
}

// checkAuto re-parses an automatic-profiles file's new text with
// profiles.ParseStore, refuses a key the schema does not name that the old
// text did not have, and runs o.CheckAuto on each entry, refusing only the
// failures the old file does not already hold (newAutoProblems).
func checkAuto(old, newData []byte, o Options) error {
	after, err := profiles.ParseStore(newData)
	if err != nil {
		return fmt.Errorf("edited file does not parse: %w", err)
	}
	beforeUnknown, _ := autoUnknown(old) // a broken old file has nothing to compare against
	afterUnknown, err := autoUnknown(newData)
	if err != nil {
		return fmt.Errorf("edited file does not parse: %w", err)
	}
	if err := newUnknownKeys(beforeUnknown, afterUnknown); err != nil {
		return err
	}
	if o.CheckAuto == nil {
		return nil
	}
	before, err := profiles.ParseStore(old)
	if err != nil {
		before = profiles.Store{} // a broken old file has nothing to compare against
	}
	return newAutoProblems(before, after, o.CheckAuto)
}

// newAutoProblems runs check on every entry of after and returns the
// failures the edit made, joined by "; " as profiles.Validate joins them. A
// failing entry is excused when before holds an identical entry not yet
// used to excuse another, so an unchanged broken entry passes wherever the
// edit moved it, and a copy of it does not.
func newAutoProblems(before, after profiles.Store, check func(int, profiles.Profile) error) error {
	used := make([]bool, len(before.Profiles))
	var problems []string
	for i, p := range after.Profiles {
		err := check(i, p)
		if err == nil {
			continue
		}
		excused := false
		for j, q := range before.Profiles {
			if !used[j] && reflect.DeepEqual(p, q) {
				used[j], excused = true, true
				break
			}
		}
		if !excused {
			problems = append(problems, err.Error())
		}
	}
	if len(problems) == 0 {
		return nil
	}
	return errors.New(strings.Join(problems, "; "))
}

// autoUnknown lists the keys of a profiles.toml text that its schema does not
// name, each once, with array indices dropped ("profiles.bogus").
func autoUnknown(data []byte) ([]string, error) {
	var v struct {
		Enabled  *bool              `toml:"enabled"`
		Profiles []profiles.Profile `toml:"profiles"`
	}
	md, err := toml.Decode(string(data), &v)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, k := range md.Undecoded() {
		// config_content and config_defaults are free-form maps; the decoder
		// still lists the keys of a table nested in them as undecoded.
		if len(k) > 2 && k[0] == "profiles" && (k[1] == "config_content" || k[1] == "config_defaults") {
			continue
		}
		s := k.String()
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out, nil
}

// underModelHome reports whether path lies in the wt-model home, comparing
// with symlinks resolved on both sides (a temp dir under /var is /private/var
// on macOS). The file itself need not exist.
func underModelHome(path string) bool {
	home := config.ModelHome()
	if home == "" {
		return false
	}
	if r, err := filepath.EvalSymlinks(home); err == nil {
		home = r
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	dir := filepath.Dir(abs)
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		dir = r
	}
	rel, err := filepath.Rel(home, dir)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func check(before, after profiles.SlotStore, o Options) error {
	usableBefore := map[profKey]bool{}
	for _, c := range profiles.ValidateSlots(before, o.Drivers) {
		if c.Usable && c.Err == nil {
			usableBefore[profKey{c.Profile.Agent, c.Profile.Name}] = true
		}
	}
	targetFound := false
	for _, c := range profiles.ValidateSlots(after, o.Drivers) {
		p := c.Profile
		isTarget := o.Target != "" && p.Name == o.Target
		if isTarget {
			targetFound = true
			if !c.Usable || c.Err != nil {
				if c.Err != nil {
					return fmt.Errorf("profile %q would not be usable: %w", p.Name, c.Err)
				}
				return fmt.Errorf("profile %q would not be usable", p.Name)
			}
			for _, slot := range sortedKeys(p.Slots) {
				if id := p.Slots[slot]; !slices.Contains(o.ModelIDs, id) {
					where := o.IDsWhere
					if where == "" {
						where = "on the model server"
					}
					return fmt.Errorf("profile %q slot %s names %q, which is not a model or alias %s", p.Name, slot, id, where)
				}
			}
		}
		if usableBefore[profKey{p.Agent, p.Name}] && (!c.Usable || c.Err != nil) {
			if c.Err == nil {
				return fmt.Errorf("edit would make profile %q unusable", p.Name)
			}
			return fmt.Errorf("edit would make profile %q unusable: %w", p.Name, c.Err)
		}
	}
	if o.Target != "" && !targetFound {
		return fmt.Errorf("profile %q is not in the edited file", o.Target)
	}
	return newUnknownKeys(before.Unknown, after.Unknown)
}

// newUnknownKeys refuses an edit that leaves a key in after which before did
// not hold; keys the file already had are no reason to refuse.
func newUnknownKeys(before, after []string) error {
	var added []string
	for _, k := range after {
		if !slices.Contains(before, k) {
			added = append(added, k)
		}
	}
	if len(added) > 0 {
		return fmt.Errorf("edit adds unknown keys: %v", added)
	}
	return nil
}

// writeBackup copies old to a fresh <path>.bak-<stamp> file, never
// overwriting an existing one.
func writeBackup(path string, old []byte, mode os.FileMode, o Options) (string, error) {
	now := time.Now
	if o.Now != nil {
		now = o.Now
	}
	base := path + ".bak-" + now().Format("20060102-150405")
	for n := 1; n < 1000; n++ {
		name := base
		if n > 1 {
			name = fmt.Sprintf("%s-%d", base, n)
		}
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		werr := f.Chmod(mode) // O_CREATE honors the umask; the backup keeps the file's mode
		if werr == nil {
			_, werr = f.Write(old)
		}
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			_ = os.Remove(name)
			return "", werr
		}
		return name, nil
	}
	return "", fmt.Errorf("no free backup name for %s", base)
}

// fileExists reports whether path exists (any error but not-exist counts as
// existing, so the caller never narrows a mode it could not read).
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return !errors.Is(err, fs.ErrNotExist)
}
