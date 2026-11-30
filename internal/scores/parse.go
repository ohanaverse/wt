package scores

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/BurntSushi/toml"

	"github.com/ohanaverse/local-ai-setup/wt/internal/identity"
)

// The one-line reasons a file gives no scores at all. PR2 prints them
// verbatim, so none names a path.
const (
	problemSyntax   = "scores file is not valid TOML"
	problemNoSchema = "scores file has no integer schema (wt reads schema 1)"
	problemSchema   = "scores file schema %d is not supported (wt reads schema 1)"
	problemEmpty    = "scores file has no usable entries"
	problemCatalog  = "scores file was written against identity catalog %q, this one is %q"
)

const notePrefix = "scores: "

// Bounds on what the TOML decoder is asked to read. The decoder has no limit
// of its own: a value nested millions deep overflows the Go stack, which no
// recover catches, and one dotted key of n parts costs n squared time.
const (
	maxNesting = 64 // brackets and braces open at once
	maxKeyDots = 16 // dots outside strings and comments in one key or value
	// maxTableHeaders bounds the `[[` array-table headers that start a line. The
	// decoder builds a table for every one before maxEntries is applied, so a
	// file under MaxFileSize made only of `[[models]]` lines would cost hundreds
	// of MiB. It is above maxEntries on purpose: a file with a few more entries
	// than wt reads still parses, with the note that counts the rest.
	maxTableHeaders = 4 * maxEntries
)

// nestingTooDeep scans the file's bytes once, with no allocation, for a
// bracket or brace depth over maxNesting, more than maxTableHeaders `[[`
// headers at the start of a line, or a run of more than maxKeyDots dots
// outside strings and comments, skipping strings of every kind and comments.
// The dots are counted per key: the count starts again at a newline, an `=`, a
// comma or a bracket or brace, so a one-line array of floats (one dot each) is
// fine and only a dotted key of many parts, whose decode cost grows with the
// square of its length, is refused. It is deliberately crude: a header's own
// brackets count, a closer with nothing open is ignored, and a false positive
// only costs a hostile-looking file its scores. A file a scorer writes stays
// far under all three bounds.
func nestingTooDeep(data []byte) bool {
	depth, dots, headers := 0, 0, 0
	lineStart := true // only blanks since the last newline
	for i := 0; i < len(data); i++ {
		c := data[i]
		atStart := lineStart
		lineStart = c == '\n' || (atStart && (c == ' ' || c == '\t'))
		switch c {
		case '\n', '=', ',':
			dots = 0
		case '#':
			for i+1 < len(data) && data[i+1] != '\n' {
				i++
			}
		case '[', '{':
			dots = 0
			if c == '[' && atStart && i+1 < len(data) && data[i+1] == '[' {
				if headers++; headers > maxTableHeaders {
					return true
				}
			}
			if depth++; depth > maxNesting {
				return true
			}
		case ']', '}':
			dots = 0
			if depth > 0 {
				depth--
			}
		case '.':
			if dots++; dots > maxKeyDots {
				return true
			}
		case '"', '\'':
			i = skipString(data, i)
		}
	}
	return false
}

// skipString returns the index of the last byte of the string that starts at
// data[i] (a quote). A single-line string ends before a newline, so an
// unterminated one cannot hide the rest of the file.
func skipString(data []byte, i int) int {
	q := data[i]
	if i+2 < len(data) && data[i+1] == q && data[i+2] == q {
		for j := i + 3; j < len(data); j++ {
			switch {
			case q == '"' && data[j] == '\\':
				j++
			case data[j] == q && j+2 < len(data) && data[j+1] == q && data[j+2] == q:
				j += 2
				// up to two more quotes belong to the content before the delimiter
				for k := 0; k < 2 && j+1 < len(data) && data[j+1] == q; k++ {
					j++
				}
				return j
			}
		}
		return len(data) - 1
	}
	for j := i + 1; j < len(data); j++ {
		switch {
		case data[j] == '\n':
			return j - 1
		case q == '"' && data[j] == '\\' && j+1 < len(data) && data[j+1] != '\n':
			j++
		case data[j] == q:
			return j
		}
	}
	return len(data) - 1
}

// rawEntry is an entry that passed its own rules, with its 1-based position
// in the file's models array (the number a note names).
type rawEntry struct {
	Pos int
	Entry
	// SortAbsent is true when the entry's table has no `sort` key at all (a
	// key that is present and unusable is not absent).
	SortAbsent bool
}

// rawDoc is what the file says before any catalog is consulted: the header,
// the entries that passed their own rules in file order, and the notes so far.
// fatal means no scores at all (info.Problem says why).
type rawDoc struct {
	info    Info
	fatal   bool
	entries []rawEntry
	notes   []string
	extra   int
}

// note records one line. The list keeps at most maxNotes+1 of them (resolve
// shows maxNotes and says how many more there were) and counts the rest, so
// a file of a million bad entries builds no more strings than one of twenty.
func (d *rawDoc) note(format string, args ...any) {
	if len(d.notes) > maxNotes {
		d.extra++
		return
	}
	d.notes = append(d.notes, notePrefix+fmt.Sprintf(format, args...))
}

// clip is the first n runes of s, for a note: a hostile string can be as long
// as the file.
func clip(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}

// Parse reads the text of a scores file against the identity catalog; there is
// no cache and no file. It never fails: a file that gives no scores is a
// Result that is not Usable, with Info.Problem saying why. Text over
// MaxFileSize is refused as Load refuses a file that size, without being read.
func Parse(data []byte, cat *identity.Catalog) Result {
	if len(data) > MaxFileSize {
		return Result{Info: Info{Problem: problemOversized, StaleSources: []string{}}, Notes: []string{}}
	}
	return resolve(parseFile(data), cat)
}

// resolve turns what the file says into a Result: the index of entries by
// canonical identity name, the notes capped, Usable set. With a catalog an
// entry written under a superseded name is read under the current one and a
// family that differs from the catalog's is noted. The first of two entries
// naming one identity wins (with or without a catalog), with one note per
// repeated name; an identity the catalog lacks stays in the Index and is
// counted in one note. A catalog_version that differs from the catalog's sets
// Info.Problem and leaves the file Usable. It copies every slice, so a Result
// never aliases a rawDoc, which may be resolved again. Path is left to the
// loader.
func resolve(raw rawDoc, cat *identity.Catalog) Result {
	d := raw
	d.notes = slices.Clone(raw.notes)
	res := Result{Info: raw.info, Usable: !raw.fatal}
	res.Info.StaleSources = append([]string{}, raw.info.StaleSources...)
	if !raw.fatal {
		res.Index = d.index(cat)
		// A fatal problem is never replaced by the catalog's.
		if cat != nil && cat.Version != "" && raw.info.CatalogVersion != "" && raw.info.CatalogVersion != cat.Version {
			res.Info.Problem = fmt.Sprintf(problemCatalog, raw.info.CatalogVersion, cat.Version)
		}
	}
	if total := len(d.notes) + d.extra; total > maxNotes {
		res.Notes = append(slices.Clone(d.notes[:maxNotes]), fmt.Sprintf("%s%d more notes not shown", notePrefix, total-maxNotes))
	} else {
		res.Notes = append([]string{}, d.notes...)
	}
	return res
}

// index builds the Index from the kept entries in file order and notes what
// the catalog rules find. d is resolve's private copy of the raw document.
// The "no usable sort" note is made here, after the duplicates are dropped, so
// a dropped duplicate leaves no note of its own behind.
func (d *rawDoc) index(cat *identity.Catalog) Index {
	m := make(map[string]Entry, len(d.entries))
	repeated := map[string]bool{}
	unknown := 0
	for _, re := range d.entries {
		e := re.Entry
		var current identity.Entry
		var known bool
		if cat != nil {
			if current, known = cat.ByName(e.IdentityName); known {
				e.IdentityName = current.Name
			}
		}
		if _, dup := m[e.IdentityName]; dup {
			if !repeated[e.IdentityName] {
				repeated[e.IdentityName] = true
				d.note("entry #%d repeats identity %q; the first entry is used", re.Pos, e.IdentityName)
			}
			continue
		}
		switch {
		case cat == nil:
		case !known:
			unknown++
		case e.IdentityFamily != "" && e.IdentityFamily != current.Family:
			d.note("identity_family %q for %q differs from the catalog's %q (the entry is still used)",
				e.IdentityFamily, e.IdentityName, clip(current.Family, maxIdentity))
		}
		if e.Scored() && !e.HasSort && !(re.SortAbsent && bareCode(e.Display)) {
			d.note("entry #%d has no usable sort; it sorts last", re.Pos)
		}
		m[e.IdentityName] = e
	}
	if unknown > 0 {
		d.note("%d identities in the file are not in the catalog (they are never joined)", unknown)
	}
	return Index{m: m}
}

// bareCode reports whether a display carries no digit: a tier code alone
// (`S`), which a scorer writes with no `sort` when it rated the model but has
// no score to order by. Such an entry is kept and sorts last like any other
// without a sort, but a scorer that chose to write no sort has nothing to be
// told, so it costs no note. A display with a number (`S39`) promises a sort,
// and an absent one is still noted.
func bareCode(display string) bool {
	return !strings.ContainsFunc(display, unicode.IsDigit)
}

// parseFile reads the text of a scores file without the catalog: the header
// and each entry against its own rules. Values are decoded as any, so only
// syntax fails the decode and one odd key cannot unrate a model.
func parseFile(data []byte) rawDoc {
	if nestingTooDeep(data) {
		return rawDoc{info: Info{Problem: problemSyntax}, fatal: true}
	}
	var doc map[string]any
	if _, err := toml.Decode(string(data), &doc); err != nil {
		return rawDoc{info: Info{Problem: problemSyntax}, fatal: true}
	}
	schema, ok := doc["schema"].(int64)
	if !ok {
		return rawDoc{info: Info{Problem: problemNoSchema}, fatal: true}
	}
	if schema != Schema {
		return rawDoc{info: Info{Problem: fmt.Sprintf(problemSchema, schema)}, fatal: true}
	}
	var d rawDoc
	d.parseHeader(doc)
	models := modelsOf(doc["models"])
	for i, v := range models {
		pos := i + 1
		if len(d.entries) >= maxEntries {
			d.note("%d entries beyond the first %d are ignored", len(models)-i, maxEntries)
			break
		}
		m, ok := v.(map[string]any)
		if !ok {
			d.note("entry #%d dropped: not a table", pos)
			continue
		}
		e, reason := parseEntry(m)
		if reason != "" {
			d.note("entry #%d dropped: %s", pos, reason)
			continue
		}
		_, hasSortKey := m["sort"]
		d.entries = append(d.entries, rawEntry{Pos: pos, Entry: e, SortAbsent: !hasSortKey})
	}
	if len(d.entries) == 0 {
		d.info.Problem = problemEmpty
		d.fatal = true
	}
	return d
}

// modelsOf reads the models value as a list: an array of tables
// ([[models]]) or an inline array.
func modelsOf(v any) []any {
	switch t := v.(type) {
	case []map[string]any:
		out := make([]any, len(t))
		for i, m := range t {
			out[i] = m
		}
		return out
	case []any:
		return t
	}
	return nil
}

// parseHeader fills d.info from the top-level keys. A bad scorer or
// generated_at is not fatal: the scores stay usable and a note says what was
// ignored.
func (d *rawDoc) parseHeader(doc map[string]any) {
	d.info.StaleSources = []string{}
	scorer, hasScorer := doc["scorer"]
	if s, ok := scorer.(string); ok && validLabel(s) {
		d.info.Scorer = s
	} else if !hasScorer {
		d.note("scorer is missing")
	} else {
		d.note("scorer is not a valid label (ignored)")
	}
	generated, hasGenerated := doc["generated_at"]
	if s, ok := timeString(generated); ok {
		d.info.GeneratedAt = s
	} else if !hasGenerated {
		d.note("generated_at is missing")
	} else {
		d.note("generated_at is not an RFC 3339 time")
	}
	d.info.ScorerVersion = d.version(doc, "scorer_version")
	d.info.CatalogVersion = d.version(doc, "catalog_version")

	sources, _ := doc["sources"].(map[string]any)
	names := make([]string, 0, len(sources))
	for name := range sources {
		names = append(names, name)
	}
	slices.Sort(names)
	unlisted := 0
	for _, name := range names {
		if name == "" || !printable(name) || utf8.RuneCountInString(name) > maxVersion {
			d.note("source %q skipped: its name must be 1 to %d printable characters", clip(name, maxVersion), maxVersion)
			continue
		}
		src, _ := sources[name].(map[string]any)
		if status, _ := src["status"].(string); status == "ok" {
			continue
		}
		if len(d.info.StaleSources) >= maxStale {
			unlisted++
			continue
		}
		d.info.StaleSources = append(d.info.StaleSources, name)
	}
	if unlisted > 0 {
		d.note("%d more stale sources than the %d listed are ignored", unlisted, maxStale)
	}
}

// version reads an optional version string: absent is "", a string that is
// not printable or is over maxVersion runes (or not a string) is "" with a note.
func (d *rawDoc) version(doc map[string]any, key string) string {
	v, present := doc[key]
	if !present {
		return ""
	}
	if s, ok := v.(string); ok && printable(s) && utf8.RuneCountInString(s) <= maxVersion {
		return s
	}
	d.note("%s must be at most %d printable characters (ignored)", key, maxVersion)
	return ""
}

// validLabel is the scorer's shape: [a-z0-9._-]{1,40}.
func validLabel(s string) bool {
	if s == "" || len(s) > maxVersion {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '.', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}

// timeString reads a TOML datetime or an RFC 3339 string as RFC 3339 in UTC.
// A TOML local datetime, local date or local time has no instant (the decoder
// reads it in the host's zone, so its meaning would change from host to host)
// and is not a time here; neither is an instant whose UTC year passes 9999,
// which RFC 3339 cannot write.
func timeString(v any) (string, bool) {
	var t time.Time
	switch x := v.(type) {
	case time.Time:
		switch x.Location().String() {
		case "datetime-local", "date-local", "time-local":
			return "", false
		}
		t = x
	case string:
		p, err := time.Parse(time.RFC3339, x)
		if err != nil {
			return "", false
		}
		t = p
	default:
		return "", false
	}
	if t.UTC().Year() > 9999 {
		return "", false
	}
	return t.UTC().Format(time.RFC3339), true
}

// parseEntry reads one models entry. A non-empty reason means the entry is
// dropped. An absent or non-finite sort on a scored entry is not a reason (the
// entry is kept and sorts last), and a wrong-typed optional key reads as
// absent.
func parseEntry(m map[string]any) (e Entry, reason string) {
	name, _ := m["identity_name"].(string)
	if name == "" || !printable(name) {
		return e, "identity_name is missing or not printable text"
	}
	if utf8.RuneCountInString(name) > maxIdentity {
		return e, fmt.Sprintf("identity_name must be at most %d printable characters", maxIdentity)
	}
	e.IdentityName = name
	if f, ok := m["identity_family"].(string); ok {
		if !printable(f) {
			return Entry{}, "identity_family is not printable text"
		}
		if utf8.RuneCountInString(f) > maxIdentity {
			return Entry{}, fmt.Sprintf("identity_family must be at most %d printable characters", maxIdentity)
		}
		e.IdentityFamily = f
	}
	display, _ := m["display"].(string)
	if n := utf8.RuneCountInString(display); n < 1 || n > maxDisplay || !printable(display) || display != strings.TrimSpace(display) {
		return e, fmt.Sprintf("display must be 1 to %d printable characters", maxDisplay)
	}
	e.Display = display

	assess, _ := m["assessment"].(map[string]any)
	attrs, _ := m["attributes"].(map[string]any)
	var ok bool
	if e.Label, ok = optionalText(assess, "label", maxLabel); !ok {
		return Entry{}, fmt.Sprintf("label must be at most %d printable characters", maxLabel)
	}
	if e.Summary, ok = optionalText(assess, "summary", maxSummary); !ok {
		return Entry{}, fmt.Sprintf("summary must be at most %d printable characters", maxSummary)
	}

	if e.Scored() {
		switch v := m["sort"].(type) {
		case int64:
			e.Sort, e.HasSort = float64(v), true
		case float64:
			if !math.IsNaN(v) && !math.IsInf(v, 0) {
				e.Sort, e.HasSort = v, true
			}
		}
		e.Rated = true
		if r, ok := assess["rated"].(bool); ok {
			e.Rated = r
		}
	}
	switch c, _ := assess["confidence"].(string); c {
	case "high", "medium", "low", "none":
		e.Confidence = c
	}
	e.MeasuredAt, _ = timeString(assess["measured_at"])

	if b, ok := attrs["open_weights"].(bool); ok {
		e.OpenWeights = b
	}
	if b, ok := attrs["tool_call"].(bool); ok {
		e.ToolCall, e.HasToolCall = b, true
	}
	switch v := attrs["context_ceiling"].(type) {
	case int64:
		if v >= 1 && v <= math.MaxInt32 {
			e.ContextCeiling = int(v)
		}
	case float64:
		if v >= 1 && v <= math.MaxInt32 && v == math.Trunc(v) {
			e.ContextCeiling = int(v)
		}
	}
	return e, ""
}

// optionalText reads an optional text key capped at limit runes: absent or not
// a string reads as "" (fine); a string over the cap or not printable is not ok.
func optionalText(m map[string]any, key string, limit int) (string, bool) {
	s, isString := m[key].(string)
	if !isString {
		return "", true
	}
	if utf8.RuneCountInString(s) > limit || !printable(s) {
		return "", false
	}
	return s, true
}
