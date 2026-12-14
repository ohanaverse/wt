package tokenfile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// ReadDefaultGrants returns the grants of the [default] table in dir's
// index.toml and whether the table is present (an absent key reads true). An
// absent index or table gives all-true grants and false; a malformed index is
// an error wrapping ErrIndexMalformed. On an error the grants are all-true
// and meaningless: a caller must check the error before it reads them.
func ReadDefaultGrants(dir string) (Grants, bool, error) {
	_, def, err := readIndexFull(filepath.Join(dir, IndexName))
	if err != nil {
		return Grants{HeaderMode: true, Admin: true}, false, errors.Join(ErrIndexMalformed, err)
	}
	return def.grants(), def != nil, nil
}

// WriteDefaultGrants records g as the [default] table of index.toml (nil
// removes the table), keeping every token entry. It creates the directory
// and the index when missing, takes the directory lock and writes atomically.
// It refuses a malformed index and writes nothing.
func WriteDefaultGrants(dir string, g *Grants) error {
	if g == nil {
		if _, err := os.Lstat(filepath.Join(dir, IndexName)); errors.Is(err, fs.ErrNotExist) {
			return nil // nothing to remove
		}
	}
	if err := ensureDir(dir); err != nil {
		return err
	}
	unlock, err := lockDir(dir)
	if err != nil {
		return err
	}
	defer unlock()
	sweepTemps(dir)
	idx, err := readIdx(dir)
	if err != nil {
		return err
	}
	if idx == nil {
		idx = map[string]indexEntry{}
	}
	return rewriteIndexDefault(dir, idx, g)
}
