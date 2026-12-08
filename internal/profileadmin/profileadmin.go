// Package profileadmin is the host-side edit of the two profile files in the
// wt-model home, shared by `wt-model profile` (cmd/wt-model) and the
// Profiles and Slot profiles tabs (internal/modeleditor): reading a file
// with the modification time it had when it was read, the checks a host
// write applies (the agents' tables from internal/agentcaps, the slot ids
// from the host registry) and the write itself through slotedit.Apply with
// that time as its guard, so an edit that raced another one is refused.
//
// It is an admin package (internal/depcheck's adminBanned): the session
// binary never writes the host files.
package profileadmin

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/agentcaps"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
	"github.com/ohanaverse/local-ai-setup/wt/internal/slotedit"
)

// IDsWhere is how a host edit's refusal of an unknown slot id names where
// the ids came from (slotedit.Options.IDsWhere).
const IDsWhere = "in the registry (`wt-model model list`, `wt-model alias list`)"

// ErrNoHome is the refusal when there is no config home to hold the files.
var ErrNoHome = errors.New("there is no config home (HOME and XDG_CONFIG_HOME are unset)")

// File is one profile file as a reader saw it: its path, its text ("" when
// it does not exist) and its modification time then (the zero time when it
// does not exist, which a write takes as "no guard").
type File struct {
	Path  string
	Text  string
	MTime time.Time
}

// MTime is path's modification time now, the zero time when it does not
// exist.
func MTime(path string) (time.Time, error) {
	st, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return st.ModTime(), nil
}

// Read reads path with its modification time. The time is taken before the
// bytes, so a write landing between the two leaves an older time than the
// text: the next guarded write is refused (safe), never let through.
func Read(path string) (File, error) {
	if path == "" {
		return File{}, ErrNoHome
	}
	mtime, err := MTime(path)
	if err != nil {
		return File{Path: path}, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return File{Path: path}, nil
	}
	if err != nil {
		return File{Path: path}, err
	}
	return File{Path: path, Text: string(data), MTime: mtime}, nil
}

// CheckAuto judges one automatic profile against the agents' profile
// mechanisms (the tables agentcaps shares with the session):
// slotedit.Options.CheckAuto for every host write of profiles.toml.
func CheckAuto(i int, p profiles.Profile) error {
	return profiles.ValidateEntry(i, p, agentcaps.ProfileMechanisms, agentcaps.RequiredMechanism)
}

// ModelIDs is every id a slot may name on this host: each registry model's
// and each alias's that has the alias/ prefix (the rows the model server's
// catalog serves for them).
func ModelIDs(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	ids := make([]string, 0, len(cfg.Models)+len(cfg.Aliases))
	for _, m := range cfg.Models {
		ids = append(ids, m.ID)
	}
	for _, a := range cfg.Aliases {
		if strings.HasPrefix(a.ID, config.AliasIDPrefix) {
			ids = append(ids, a.ID)
		}
	}
	return ids
}

// SlotEditOptions is the Apply options of a host slot add or set: target
// must be usable afterwards and each of its slots must name one of ids.
func SlotEditOptions(ids []string, target string) slotedit.Options {
	return slotedit.EditOptions(agentcaps.SlotDrivers(), ids, target, IDsWhere)
}

// SlotRemoveOptions is the Apply options of a host slot removal or repoint.
func SlotRemoveOptions() slotedit.Options {
	return slotedit.RemoveOptions(agentcaps.SlotDrivers())
}

// SaveAuto applies edit to the automatic-profiles file at path, refusing
// with slotedit.ErrChanged when its modification time is no longer mtime,
// and refusing an entry the edit leaves failing CheckAuto. It returns the
// backup's path, "" when the file was created.
func SaveAuto(path string, mtime time.Time, edit func([]byte) ([]byte, error)) (string, error) {
	if path == "" {
		return "", ErrNoHome
	}
	return slotedit.Apply(path, edit, slotedit.Options{Auto: true, CheckAuto: CheckAuto, ExpectMTime: mtime})
}

// SaveSlots applies edit to the slot-profiles file at path under o (from
// SlotEditOptions or SlotRemoveOptions), refusing with slotedit.ErrChanged
// when its modification time is no longer mtime. It returns the backup's
// path, "" when the file was created.
func SaveSlots(path string, mtime time.Time, edit func([]byte) ([]byte, error), o slotedit.Options) (string, error) {
	if path == "" {
		return "", ErrNoHome
	}
	o.ExpectMTime = mtime
	return slotedit.Apply(path, edit, o)
}
