// Package profilehome is the host-side store of the two profile files, which
// live in the wt-model home: profiles.toml (automatic profiles) and
// slot-profiles.toml (slot profiles). It reads them as text, reports a
// malformed file as a problem without altering what was read, and backs a
// file up before a writer changes it.
package profilehome

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
)

const (
	autoName   = modelapi.ProfileAutoFile
	slotName   = modelapi.ProfileSlotsFile
	keepBackup = 20
)

// Doc is what the two files hold: each file's bytes as text ("" when the
// file is missing or unreadable) and one line per problem found.
type Doc struct {
	Automatic string
	Slots     string
	Problems  []string
}

// AutoPath is the automatic-profiles file in the wt-model home, or "" when
// there is no config home.
func AutoPath() string { return homeFile(autoName) }

// SlotPath is the slot-profiles file in the wt-model home, or "" when there
// is no config home.
func SlotPath() string { return homeFile(slotName) }

func homeFile(name string) string {
	home := config.ModelHome()
	if home == "" {
		return ""
	}
	return filepath.Join(home, name)
}

// Read returns both files' text. A missing file is empty and no problem; a
// file that is not valid TOML keeps its text and adds one problem naming it.
func Read() Doc {
	var d Doc
	d.Automatic = readOne(AutoPath(), &d.Problems)
	d.Slots = readOne(SlotPath(), &d.Problems)
	return d
}

func readOne(path string, problems *[]string) string {
	if path == "" {
		return ""
	}
	var data []byte
	var rerr error
	read := func() error {
		data, rerr = os.ReadFile(path)
		return nil
	}
	// A read writes nothing: the lock is taken only when a writer has made
	// its lock file (WithFileLockShared would create the file and the home).
	// With no lock file no writer has run, so there is nothing to tear.
	if _, serr := os.Stat(path + ".lock"); serr != nil {
		_ = read()
	} else if lerr := config.WithFileLockShared(path+".lock", read); lerr != nil && rerr == nil && data == nil {
		rerr = lerr
	}
	if rerr != nil {
		if !os.IsNotExist(rerr) {
			*problems = append(*problems, fmt.Sprintf("%s: %v", filepath.Base(path), rerr))
		}
		return ""
	}
	var v map[string]any
	if _, err := toml.Decode(string(data), &v); err != nil {
		*problems = append(*problems, fmt.Sprintf("%s: not valid TOML: %v", filepath.Base(path), err))
	}
	return string(data)
}

// Backup copies path into <model home>/backups, prunes that file's backups
// to the newest 20 and returns the new backup's path. A missing path is the
// read error; a caller creating the file skips the backup.
//
// The prune is best effort: once the backup is written, a failure to remove
// an old one is ignored, so the edit the backup guards goes on (refusing it
// over housekeeping would block every later edit too). The extra backups
// stay and the next Backup tries again.
func Backup(path string) (string, error) {
	bak, err := config.BackupHomeFile(path, time.Now())
	if err != nil {
		return "", err
	}
	_ = prune(path) // best effort, see above
	return bak, nil
}

// prune removes all but the newest keepBackup backups of path.
func prune(path string) error {
	dir := filepath.Join(config.ModelHome(), "backups")
	prefix := filepath.Base(path) + ".bak-"
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var names []string
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), prefix) {
			names = append(names, e.Name())
		}
	}
	if len(names) <= keepBackup {
		return nil
	}
	// The stamp is fixed-width, so name order is time order; a "-N" suffix
	// from a same-second collision sorts after its base.
	sort.Strings(names)
	for _, n := range names[:len(names)-keepBackup] {
		if err := os.Remove(filepath.Join(dir, n)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
