package identity

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"
)

const maxBuildLen = 40

var (
	namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*$`)
	datePattern = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`)
)

// The keys an entry and a row may hold; any other is an unknown key,
// reported and ignored. The file's own keys are the fields of file.
var (
	entryKeys = []string{"identity_name", "identity_family", "vendor", "models_dev_key", "supersedes", "checked_on", "evidence", "rows"}
	rowKeys   = []string{"provider_id", "model_name", "build"}
)

// file is the TOML shape of a catalog file. Each entry is decoded on its
// own, so a type error in one costs only that entry.
type file struct {
	Schema   int              `toml:"schema"`
	Version  string           `toml:"version"`
	Identity []toml.Primitive `toml:"identity"`
}

// ParseShipped reads the shipped catalog. The error is for a file that is
// not usable at all: not TOML, a schema other than 1, or no version.
func ParseShipped(data []byte) (Catalog, []Problem, error) {
	return parse(data, "shipped", true)
}

// ParseOverlay reads a user overlay: like ParseShipped, but its version is
// optional, and an empty (zero-byte or whitespace-only) file is an empty
// overlay with no problem.
func ParseOverlay(data []byte) (Catalog, []Problem, error) {
	if strings.TrimSpace(string(data)) == "" {
		return newCatalog(""), nil, nil
	}
	return parse(data, "overlay", false)
}

func parse(data []byte, source string, needVersion bool) (Catalog, []Problem, error) {
	var f file
	md, err := toml.Decode(string(data), &f)
	if err != nil {
		return Catalog{}, nil, fmt.Errorf("identity catalog: %w", err)
	}
	if f.Schema != Schema {
		return Catalog{}, nil, fmt.Errorf("identity catalog: schema %d is not supported (want %d)", f.Schema, Schema)
	}
	if needVersion && f.Version == "" {
		return Catalog{}, nil, fmt.Errorf("identity catalog: version is empty")
	}

	var problems []Problem
	seen := map[string]bool{}
	for _, k := range md.Undecoded() {
		// identity's own keys are judged per entry below.
		if top := k[0]; top != "identity" && !seen[top] {
			seen[top] = true
			problems = append(problems, unknownKey("", top))
		}
	}

	c := newCatalog(f.Version)
	for i, p := range f.Identity {
		e, where, entryProblems, ok := decodeEntry(&md, p, i+1)
		problems = append(problems, entryProblems...)
		if !ok {
			continue
		}
		e.Source = source
		if msg := c.add(e); msg != "" {
			problems = append(problems, Problem{Entry: where, Msg: msg})
		}
	}
	return c, problems, nil
}

// decodeEntry decodes the n-th (1-based) [[identity]] entry. where is how a
// problem names it: its identity_name, or `entry #N` when it has none. The
// problems are its unknown keys (the entry is kept) and, with ok false, the
// type error that dropped it.
func decodeEntry(md *toml.MetaData, p toml.Primitive, n int) (e Entry, where string, problems []Problem, ok bool) {
	where = fmt.Sprintf("entry #%d", n)
	var raw map[string]any
	if err := md.PrimitiveDecode(p, &raw); err != nil {
		return Entry{}, where, []Problem{{Entry: where, Msg: "cannot be read: " + err.Error()}}, false
	}
	if name, isString := raw["identity_name"].(string); isString && name != "" {
		where = name
	}
	for _, k := range unknownKeys(raw, entryKeys) {
		problems = append(problems, unknownKey(where, k))
	}
	for _, row := range tablesOf(raw["rows"]) {
		for _, k := range unknownKeys(row, rowKeys) {
			problems = append(problems, unknownKey(where, "rows."+k))
		}
	}
	if v, present := raw["checked_on"]; present {
		if _, isString := v.(string); !isString {
			return Entry{}, where, append(problems, Problem{Entry: where, Msg: `checked_on must be written as a quoted "YYYY-MM-DD" string, not a bare TOML date or number`}), false
		}
	}
	if err := md.PrimitiveDecode(p, &e); err != nil {
		return Entry{}, where, append(problems, Problem{Entry: where, Msg: "cannot be read: " + err.Error()}), false
	}
	return e, where, problems, true
}

func unknownKey(where, key string) Problem {
	return Problem{Entry: where, Msg: fmt.Sprintf("unknown key %q (ignored)", key)}
}

// unknownKeys returns the keys of m that are not in known, sorted.
func unknownKeys(m map[string]any, known []string) []string {
	var out []string
	for k := range m {
		if !slices.Contains(known, k) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// tablesOf returns the tables of an array of tables decoded into any, or
// nil for anything else (the entry decode then reports the type).
func tablesOf(v any) []map[string]any {
	switch t := v.(type) {
	case []map[string]any:
		return t
	case []any:
		var out []map[string]any
		for _, x := range t {
			if m, ok := x.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
	return nil
}

func newCatalog(version string) Catalog {
	return Catalog{
		Version: version,
		byName:  map[string]int{},
		byRow:   map[rowKey]int{},
		keys:    map[string]bool{},
	}
}

// add appends e when it passes check and returns "", else returns why not.
func (c *Catalog) add(e Entry) string {
	if msg := c.check(e); msg != "" {
		return msg
	}
	e.Rows = append([]Row(nil), e.Rows...)
	i := len(c.entries)
	c.entries = append(c.entries, e)
	c.byName[e.Name] = i
	for _, s := range e.Supersedes {
		c.byName[s] = i
	}
	if e.ModelsDevKey != "" {
		c.keys[strings.ToLower(e.ModelsDevKey)] = true
	}
	for _, r := range e.Rows {
		c.byRow[rowKey{r.ProviderID, r.ModelName}] = i
	}
	return ""
}

// check returns why e cannot join c, or "" when it can. It reports the first
// problem only, so a broken entry yields one Problem.
func (c *Catalog) check(e Entry) string {
	if !namePattern.MatchString(e.Name) {
		return fmt.Sprintf("identity_name %q must match %s", e.Name, namePattern)
	}
	if !namePattern.MatchString(e.Family) {
		return fmt.Sprintf("identity_family %q must match %s", e.Family, namePattern)
	}
	if e.Evidence == "" {
		return "evidence is empty"
	}
	if !datePattern.MatchString(e.Evidence) {
		return "evidence must contain a YYYY-MM-DD date"
	}
	if _, err := time.Parse("2006-01-02", e.CheckedOn); err != nil {
		return fmt.Sprintf("checked_on %q must be a YYYY-MM-DD date", e.CheckedOn)
	}
	if hasControl(e.Vendor) {
		return fmt.Sprintf("vendor %q must not hold a control character", e.Vendor)
	}
	if hasControl(e.ModelsDevKey) {
		return fmt.Sprintf("models_dev_key %q must not hold a control character", e.ModelsDevKey)
	}

	if _, taken := c.byName[e.Name]; taken {
		return fmt.Sprintf("identity_name %q is already claimed by an earlier entry", e.Name)
	}
	claimed := map[string]bool{e.Name: true}
	for _, s := range e.Supersedes {
		if !namePattern.MatchString(s) {
			return fmt.Sprintf("supersedes name %q must match %s", s, namePattern)
		}
		if claimed[s] {
			return fmt.Sprintf("supersedes name %q repeats the entry's own name or another superseded name", s)
		}
		if _, taken := c.byName[s]; taken {
			return fmt.Sprintf("supersedes name %q is already claimed by an earlier entry", s)
		}
		claimed[s] = true
	}
	if e.ModelsDevKey != "" && c.keys[strings.ToLower(e.ModelsDevKey)] {
		return fmt.Sprintf("models_dev_key %q is already claimed by an earlier entry (keys are compared ignoring case)", e.ModelsDevKey)
	}

	seen := map[rowKey]bool{}
	for _, r := range e.Rows {
		if r.ProviderID == "" || r.ModelName == "" {
			return "a row needs a provider_id and a model_name"
		}
		if hasControl(r.ProviderID) {
			return fmt.Sprintf("provider_id %q must not hold a control character", r.ProviderID)
		}
		if hasControl(r.ModelName) {
			return fmt.Sprintf("model_name %q must not hold a control character", r.ModelName)
		}
		if !validBuild(r.Build) {
			return fmt.Sprintf("build %q must be printable text of at most %d characters", r.Build, maxBuildLen)
		}
		k := rowKey{r.ProviderID, r.ModelName}
		if _, taken := c.byRow[k]; taken || seen[k] {
			return fmt.Sprintf("row %s/%s is already claimed", r.ProviderID, r.ModelName)
		}
		seen[k] = true
	}
	return ""
}

// Merge unions overlay into shipped and returns a new catalog; neither
// argument changes. Entries keep file order: shipped first, then overlay-only
// ones. An overlay entry that names a shipped identity may only add rows: a
// family, supersedes or models_dev_key of its own is ignored with one
// problem each (the shipped entry decides) and its rows are still added,
// except a row another identity owns, which is dropped alone. A new name is
// checked like a parsed entry and is dropped whole on a collision. Merging
// the same rows twice leaves one copy of each, so a catalog that already
// holds the overlay can be merged with it again.
func Merge(shipped, overlay Catalog) (Catalog, []Problem) {
	out := newCatalog(shipped.Version)
	var problems []Problem
	for _, e := range shipped.entries {
		if msg := out.add(e); msg != "" {
			problems = append(problems, Problem{Entry: e.Name, Msg: msg})
		}
	}
	for _, o := range overlay.entries {
		i, known := out.byName[o.Name]
		if !known {
			if o.Source == "" {
				o.Source = "overlay"
			}
			if msg := out.add(o); msg != "" {
				problems = append(problems, Problem{Entry: o.Name, Msg: msg})
			}
			continue
		}
		e := &out.entries[i]
		if e.Name != o.Name {
			problems = append(problems, Problem{Entry: o.Name, Msg: fmt.Sprintf("identity_name %q is already claimed by an earlier entry (superseded by %q)", o.Name, e.Name)})
			continue
		}
		if o.Family != e.Family {
			problems = append(problems, Problem{Entry: o.Name, Msg: fmt.Sprintf("identity_family %q disagrees with the shipped %q; the shipped family is kept and the entry's rows are still added", o.Family, e.Family)})
		}
		if slices.ContainsFunc(o.Supersedes, func(s string) bool { return !slices.Contains(e.Supersedes, s) }) {
			problems = append(problems, Problem{Entry: o.Name, Msg: fmt.Sprintf("overlay supersedes for %q is ignored: the shipped entry decides", o.Name)})
		}
		if o.ModelsDevKey != "" && !strings.EqualFold(o.ModelsDevKey, e.ModelsDevKey) {
			problems = append(problems, Problem{Entry: o.Name, Msg: fmt.Sprintf("overlay models_dev_key for %q is ignored: the shipped entry decides", o.Name)})
		}
		added := false
		for _, r := range o.Rows {
			k := rowKey{r.ProviderID, r.ModelName}
			if j, taken := out.byRow[k]; taken {
				if j != i {
					problems = append(problems, Problem{Entry: o.Name, Msg: fmt.Sprintf("row %s/%s is already claimed by %q", r.ProviderID, r.ModelName, out.entries[j].Name)})
				}
				continue
			}
			e.Rows = append(e.Rows, r)
			out.byRow[k] = i
			added = true
		}
		if added && e.Source == "shipped" {
			e.Source = "shipped+overlay"
		}
	}
	return out, problems
}

// hasControl reports whether s holds a control character (a newline, an
// escape, a tab...), which no name, key or row in the catalog may carry.
func hasControl(s string) bool {
	return strings.IndexFunc(s, unicode.IsControl) >= 0
}

func validBuild(b string) bool {
	if utf8.RuneCountInString(b) > maxBuildLen {
		return false
	}
	for _, r := range b {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}
