package tokenfile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Survivor is one value of a name's token files that would still authenticate
// with those files gone. It holds no value.
type Survivor struct {
	Holder     string // the name it would authenticate as, DefaultName included
	LocalOnly  bool   // still restricted then
	HeaderMode bool
	// Lifted: a .local file restricts the value now and nothing would then.
	Lifted bool
}

// AfterRemoving reads dir as it would be without name's token files (NAME and
// NAME.local) and reports which of their values would still authenticate, and
// as whom: removing or replacing a .local file can lift the restriction off a
// value that default or another name also holds. It writes nothing. A default
// token file that does not exist holds no value; one that cannot be loaded is
// an error.
func AfterRemoving(defaultFile, dir, name string) ([]Survivor, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	def, err := Load(defaultFile)
	if err != nil {
		if _, serr := os.Stat(defaultFile); !errors.Is(serr, fs.ErrNotExist) {
			return nil, err
		}
		def = ""
	}
	des, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("token directory " + dir + ": " + reason(err))
	}
	forms, err := namedForms(dir, name)
	if err != nil {
		return nil, err
	}
	// The listing's own spelling of those files (a case-insensitive volume
	// may hold NAME.LOCAL).
	var skip []string
	for _, de := range des {
		for _, p := range forms {
			if strings.EqualFold(de.Name(), filepath.Base(p)) {
				skip = append(skip, de.Name())
			}
		}
	}
	after, _, err := buildWith(def, dir, skip...)
	if err != nil {
		return nil, err
	}
	restricted := restrictedValues(dir)
	var out []Survivor
	seen := map[string]bool{}
	for _, p := range forms {
		v := anyValue(p)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		if e, ok := after.Match(v); ok {
			out = append(out, Survivor{Holder: e.Name, LocalOnly: e.LocalOnly, HeaderMode: e.HeaderMode, Lifted: restricted[v] != "" && !e.LocalOnly})
		}
	}
	return out, nil
}
