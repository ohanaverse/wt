// Package scores reads the provider-neutral scoring file (`scores.toml`, schema
// 1) a scorer such as modeltiers writes, so wt can show a model's score as
// guidance. wt only reads the file: it never writes it, computes a score, or
// routes on one.
//
// The file's format is the contract fixture docs/contracts/scores.sample.toml
// at the monorepo root. Its entries are keyed by identity name (the identity
// catalog's canonical model name), not by a provider's row, so one entry
// serves every registry row the catalog maps to that identity.
//
// The reader never fails: a missing, unreadable, oversized or unparseable file
// is a Result that is not Usable, whose Info.Problem is one line saying why,
// and a bad entry is dropped (or kept without a sort) with one note. A scorer's
// bad value must never silently unrate a model: an entry that shows a score
// but has no usable sort is kept and sorts last.
//
// The package is admin-side (internal/depcheck's adminBanned): the model
// server reads the file and hands each session the joined result.
package scores

import (
	"os"
	"path/filepath"
	"unicode"
	"unicode/utf8"
)

// Schema is the file schema version wt reads.
const Schema = 1

// Env names the file in place of every other location (the first rule of
// Path).
const Env = "WT_SCORES_FILE"

// MaxFileSize bounds what is read: the file holds one short entry per model,
// so anything near this size is not one a scorer wrote.
const MaxFileSize = 16 << 20

// Caps on what a file may put in front of a user. A display is a table cell,
// a label a short word, a summary one mode-line sentence.
const (
	maxDisplay = 12
	maxLabel   = 24
	maxSummary = 120
	maxVersion = 40
	// maxIdentity caps identity_name and identity_family: the keys the join
	// and the wire carry for every row.
	maxIdentity = 80
	maxNotes    = 20
	// maxEntries and maxStale bound the two collections a file can grow: the
	// entries of the index (the catalog holds a few dozen identities) and the
	// stale sources Info carries into every answer.
	maxEntries = 5000
	maxStale   = 64
)

// Path is the file wt reads: Env when it is set and not empty, else
// configured (the [scoring] file value of the wt-model home's config.toml, ""
// when unset), else `$XDG_CONFIG_HOME/local-ai/scores.toml` when that variable
// is set and not empty, else `~/.config/local-ai/scores.toml`. It is "" only
// when none of those names a file and no home directory can be found.
func Path(configured string) string {
	if p := os.Getenv(Env); p != "" {
		return p
	}
	if configured != "" {
		return configured
	}
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return ""
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "local-ai", "scores.toml")
}

// Entry is one `[[models]]` entry of the file: the fields wt shows. Every other
// key of the file is left unread.
type Entry struct {
	IdentityName, IdentityFamily string
	// Display is the table cell the scorer chose, 1 to 12 printable
	// characters; "-" means the model is listed but not scored.
	Display string
	// Sort orders the table, higher first; HasSort is false for a "-" entry
	// and for a scored entry whose sort is absent or not a finite number
	// (the entry is kept and sorts last).
	Sort    float64
	HasSort bool
	// Rated is the scorer's own verdict (assessment.rated), true by default
	// for a scored entry and always false for "-".
	Rated          bool
	Label, Summary string
	// Confidence is "", high, medium, low or none.
	Confidence string
	// MeasuredAt is RFC 3339 UTC, "" when absent or not a time.
	MeasuredAt  string
	OpenWeights bool
	ToolCall    bool
	// HasToolCall is false when the entry has no tool_call (or a non-bool), so
	// "unknown" differs from "no".
	HasToolCall bool
	// ContextCeiling is the scorer's hint of the model's largest window, 0
	// when absent. It is a hint, never a served window.
	ContextCeiling int
}

// Scored reports whether the scorer scored the model (Display is not "-").
func (e Entry) Scored() bool { return e.Display != "-" }

// Info is what the file says about itself.
type Info struct {
	Scorer, ScorerVersion, CatalogVersion string
	// GeneratedAt is RFC 3339 UTC, "" when absent or not a time with an offset
	// (a local datetime or a bare date has no instant and reads as not a time).
	GeneratedAt string
	// StaleSources are the [sources.<name>] whose status is not "ok", sorted,
	// the first maxStale of them. Never nil.
	StaleSources []string
	// Problem is one line, "" when fine. A fatal reason (no usable scores) and
	// a catalog_version mismatch both set it. It never names a path.
	Problem string
}

// Index is the file's entries by canonical identity name. The zero Index has
// no entries; every lookup on it finds nothing.
type Index struct {
	m map[string]Entry
}

// Lookup returns the entry for an identity name, and whether the file has one.
// The keys are canonical names.
func (ix Index) Lookup(identityName string) (Entry, bool) {
	e, ok := ix.m[identityName]
	return e, ok
}

// Len is the number of entries.
func (ix Index) Len() int { return len(ix.m) }

// Result is what reading a file gives.
type Result struct {
	Index Index
	Info  Info
	// Path is the file read, host-side only; it never goes on the wire.
	Path string
	// Usable is false when the file gives no scores at all (Info.Problem says
	// why).
	Usable bool
	// Notes are one line each, prefixed "scores: ": warnings and dropped
	// entries. At most maxNotes lines plus one saying how many more there were.
	// Never nil: no notes is an empty slice.
	Notes []string
}

// printable reports whether s is valid text made only of printable runes
// (unicode.IsPrint: no control characters, no unusual spaces).
func printable(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}
