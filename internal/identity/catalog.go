// Package identity is wt-model's identity catalog: which registry model rows
// are the same underlying model, kept as reviewed claims with evidence. It is
// admin-side (internal/depcheck keeps sessions off it) and never fails a
// caller: a miss is "unmatched", a bad entry is a Problem.
//
// Matching is exact. No case folding, trimming or normalization happens here.
package identity

// Schema is the only catalog file schema this package reads.
const Schema = 1

// Row is one registry model row an identity covers.
type Row struct {
	ProviderID string `toml:"provider_id"`
	ModelName  string `toml:"model_name"`
	Build      string `toml:"build,omitempty"`
}

// Entry is one identity: a model, the rows that serve it and the evidence
// the claim rests on.
type Entry struct {
	Name         string   `toml:"identity_name"`
	Family       string   `toml:"identity_family"`
	Vendor       string   `toml:"vendor,omitempty"`
	ModelsDevKey string   `toml:"models_dev_key,omitempty"`
	Supersedes   []string `toml:"supersedes,omitempty"`
	CheckedOn    string   `toml:"checked_on"`
	Evidence     string   `toml:"evidence"`
	Rows         []Row    `toml:"rows,omitempty"`

	// Source is "shipped", "overlay" or "shipped+overlay"; the parsers and
	// Merge set it, a file never does.
	Source string `toml:"-"`
}

// Problem is one thing wrong with a catalog file. Most drop the entry they
// name; an unknown key, and an overlay entry's own family, supersedes or
// models_dev_key for a shipped identity, are warnings and the entry stays.
type Problem struct {
	// Entry is the identity_name; `entry #N` (its 1-based position in the
	// file) for an entry with no usable name; "" for the file itself.
	Entry string
	Msg   string
}

type rowKey struct{ provider, model string }

// Catalog is a validated set of entries with exact-match lookups. The zero
// value is an empty catalog.
type Catalog struct {
	Version string

	entries []Entry
	byName  map[string]int // identity_name and every superseded name -> index
	byRow   map[rowKey]int
	keys    map[string]bool // models_dev_key values already kept, in lower case
}

// Entries returns every entry in file order.
func (c *Catalog) Entries() []Entry {
	return append([]Entry(nil), c.entries...)
}

// Resolve returns the entry that lists exactly this (provider id, model
// name) row.
func (c *Catalog) Resolve(providerID, modelName string) (Entry, bool) {
	i, ok := c.byRow[rowKey{providerID, modelName}]
	if !ok {
		return Entry{}, false
	}
	return c.entries[i], true
}

// ByName returns the entry with this identity_name, or the one that
// supersedes this name.
func (c *Catalog) ByName(name string) (Entry, bool) {
	i, ok := c.byName[name]
	if !ok {
		return Entry{}, false
	}
	return c.entries[i], true
}
