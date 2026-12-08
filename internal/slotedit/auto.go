package slotedit

// The automatic-profile editors: profiles.toml as text, by the same rules as
// the slot editors. An entry starts at a [[profiles]] line, its comment block
// is the run of # lines directly above it, and an edit changes only the
// lines it targets. Entries are addressed by index, the position in
// profiles.Store.Profiles, since an automatic profile has no name.
//
// Every field is written on one line, as the hand-written file does (inline
// tables for env, config_content, config_defaults and wrapper; a one-line
// array for args). The editor refuses an entry it cannot follow: a value
// spanning lines, a field written as a sub-table ([profiles.env]) or as
// dotted keys (env.K = "v"), and a file whose entries are not all
// [[profiles]] headers (an inline `profiles = [...]` array). Whether the
// result is a valid profile is the caller's question (Apply's re-parse and
// Options.CheckAuto).

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tomlw"
)

// AutoProfile is a new automatic profile: the fields of profiles.Profile
// and the comment written above its [[profiles]] line (one "# " line per
// line of it; "" writes none).
type AutoProfile struct {
	profiles.Profile
	Comment string
}

// AutoPatch is a change to one automatic profile; a nil field changes
// nothing. Agent and Match may not be set to "". A match value
// (Location, Provider, Model) of "" removes its key, as does an empty Env,
// Args, ConfigContent or ConfigDefaults. Wrapper sets the wrapper and
// UnsetWrapper removes it.
type AutoPatch struct {
	Agent, Match              *string
	Location, Provider, Model *string
	Env                       *map[string]string
	Args                      *[]string
	ConfigContent             *map[string]any
	ConfigDefaults            *map[string]any
	Wrapper                   *profiles.WrapperSpec
	UnsetWrapper              bool
}

// autoField is one key of an entry with its value as one line of TOML; ""
// removes the key.
type autoField struct{ key, val string }

func isAutoHeader(l line) bool {
	n, ok := tableName(l)
	return ok && n == "[[profiles]]"
}

// profileFields renders p's non-empty fields in the order AddAuto writes
// them: agent, match, the match values, then the mechanisms.
func profileFields(p profiles.Profile) ([]autoField, error) {
	var out []autoField
	add := func(key string, empty bool, v any) error {
		if empty {
			return nil
		}
		s, err := inlineValue(v)
		if err != nil {
			return fmt.Errorf("slotedit: %s: %w", key, err)
		}
		out = append(out, autoField{key, s})
		return nil
	}
	for _, f := range []struct {
		key   string
		empty bool
		v     any
	}{
		{"agent", p.Agent == "", p.Agent},
		{"match", p.Match == "", p.Match},
		{"location", p.Location == "", p.Location},
		{"provider", p.Provider == "", p.Provider},
		{"model", p.Model == "", p.Model},
		{"env", len(p.Env) == 0, stringMap(p.Env)},
		{"args", len(p.Args) == 0, p.Args},
		{"config_content", len(p.ConfigContent) == 0, p.ConfigContent},
		{"config_defaults", len(p.ConfigDefaults) == 0, p.ConfigDefaults},
		{"wrapper", p.Wrapper == nil, wrapperTable(p.Wrapper)},
	} {
		if err := add(f.key, f.empty, f.v); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// patchFields renders patch in profileFields' order.
func patchFields(patch AutoPatch) ([]autoField, error) {
	if patch.Wrapper != nil && patch.UnsetWrapper {
		return nil, errors.New("slotedit: the wrapper is both set and unset")
	}
	var out []autoField
	put := func(key string, remove bool, v any) error {
		if remove {
			out = append(out, autoField{key, ""})
			return nil
		}
		s, err := inlineValue(v)
		if err != nil {
			return fmt.Errorf("slotedit: %s: %w", key, err)
		}
		out = append(out, autoField{key, s})
		return nil
	}
	var err error
	for _, s := range []struct {
		key      string
		v        *string
		required bool
	}{
		{"agent", patch.Agent, true}, {"match", patch.Match, true},
		{"location", patch.Location, false}, {"provider", patch.Provider, false}, {"model", patch.Model, false},
	} {
		if s.v == nil {
			continue
		}
		if *s.v == "" && s.required {
			return nil, fmt.Errorf("slotedit: %s may not be empty", s.key)
		}
		if err = put(s.key, *s.v == "", *s.v); err != nil {
			return nil, err
		}
	}
	if patch.Env != nil {
		if err = put("env", len(*patch.Env) == 0, stringMap(*patch.Env)); err != nil {
			return nil, err
		}
	}
	if patch.Args != nil {
		if err = put("args", len(*patch.Args) == 0, *patch.Args); err != nil {
			return nil, err
		}
	}
	if patch.ConfigContent != nil {
		if err = put("config_content", len(*patch.ConfigContent) == 0, *patch.ConfigContent); err != nil {
			return nil, err
		}
	}
	if patch.ConfigDefaults != nil {
		if err = put("config_defaults", len(*patch.ConfigDefaults) == 0, *patch.ConfigDefaults); err != nil {
			return nil, err
		}
	}
	if patch.Wrapper != nil || patch.UnsetWrapper {
		if err = put("wrapper", patch.UnsetWrapper, wrapperTable(patch.Wrapper)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func stringMap(m map[string]string) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// wrapperTable is w as a table in its struct's field order.
func wrapperTable(w *profiles.WrapperSpec) *tomlw.Table {
	t := tomlw.NewTable()
	if w == nil {
		return t
	}
	t.Set("binary", w.Binary)
	tmpl := make([]any, len(w.ArgsTemplate))
	for i, a := range w.ArgsTemplate {
		tmpl[i] = a
	}
	t.Set("args_template", tmpl)
	return t
}

// inlineValue writes v as one line of TOML: a table inline ({ k = v, ... },
// keys sorted unless v is a *tomlw.Table), an array as [a, b].
func inlineValue(v any) (string, error) {
	tv, err := tomlw.Value(v)
	if err != nil {
		return "", err
	}
	return renderInline(tv)
}

func renderInline(v any) (string, error) {
	switch x := v.(type) {
	case bool:
		return strconv.FormatBool(x), nil
	case int64:
		return strconv.FormatInt(x, 10), nil
	case float64:
		return formatFloat(x), nil
	case string:
		return formatString(x), nil
	case *tomlw.Table:
		if x.Len() == 0 {
			return "{}", nil
		}
		var parts []string
		for _, k := range x.Keys() {
			val, _ := x.Get(k)
			s, err := renderInline(val)
			if err != nil {
				return "", fmt.Errorf("%s: %w", k, err)
			}
			parts = append(parts, formatKey(k)+" = "+s)
		}
		return "{ " + strings.Join(parts, ", ") + " }", nil
	case []any:
		parts := make([]string, len(x))
		for i, item := range x {
			s, err := renderInline(item)
			if err != nil {
				return "", err
			}
			parts[i] = s
		}
		return "[" + strings.Join(parts, ", ") + "]", nil
	}
	return "", fmt.Errorf("cannot write a %T; edit the file by hand", v)
}

// formatFloat writes f so it reads back as the same float (a whole number
// keeps a ".0").
func formatFloat(f float64) string {
	switch {
	case math.IsNaN(f):
		return "nan"
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	}
	s := strconv.FormatFloat(f, 'g', -1, 64)
	if !strings.ContainsAny(s, ".e") {
		s += ".0"
	}
	return s
}

// valueEnd returns one past the last byte of the one-line value that starts
// at l[i] (before trailing spaces and a comment), or -1 when the value does
// not end on this line (a multi-line array or string).
func valueEnd(l line, i int) int {
	depth := 0
	j := i
	for j < len(l) {
		switch c := l[j]; {
		case c == '"' || c == '\'':
			e := scanString(l, j)
			if e < 0 {
				return -1
			}
			j = e
			continue
		case c == '[' || c == '{':
			depth++
		case c == ']' || c == '}':
			depth--
		case c == '#' || c == '\n' || c == '\r':
			if depth > 0 {
				return -1
			}
			return trimValue(l, i, j)
		}
		j++
	}
	if depth > 0 {
		return -1
	}
	return trimValue(l, i, j)
}

func trimValue(l line, i, j int) int {
	for j > i && (l[j-1] == ' ' || l[j-1] == '\t') {
		j--
	}
	return j
}

// writeComment writes comment as "# " lines ("#" for an empty line).
func writeComment(b *strings.Builder, comment string) {
	c := strings.TrimRight(comment, "\n")
	if c == "" {
		return
	}
	for _, l := range strings.Split(c, "\n") {
		if l == "" {
			b.WriteString("#\n")
		} else {
			b.WriteString("# " + l + "\n")
		}
	}
}

// AddAuto appends p as a new [[profiles]] entry, preceded by its comment.
// Every byte of src is kept; one blank line separates the new entry from
// what is above it, and the result ends in one newline. It refuses an
// empty agent or match.
func AddAuto(src []byte, p AutoProfile) ([]byte, error) {
	if p.Agent == "" || p.Match == "" {
		return nil, errors.New("slotedit: a profile needs an agent and a match")
	}
	lines, _, err := scanWith(src, isAutoHeader)
	if err != nil {
		return nil, err
	}
	fields, err := profileFields(p.Profile)
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	b.Write(src)
	if len(src) > 0 {
		if !bytes.HasSuffix(src, []byte("\n")) {
			b.WriteString("\n")
		}
		if !isBlank(lines[len(lines)-1]) {
			b.WriteString("\n")
		}
	}
	writeComment(&b, p.Comment)
	b.WriteString("[[profiles]]\n")
	for _, f := range fields {
		b.WriteString(f.key + " = " + f.val + "\n")
	}
	return []byte(b.String()), nil
}

// autoEntry finds entry index. It refuses a file that does not parse, and
// one whose [[profiles]] headers are not exactly its profiles (an inline
// profiles array), since an index would then name the wrong lines.
func autoEntry(src []byte, index int) ([]line, entryBlock, error) {
	lines, entries, err := scanWith(src, isAutoHeader)
	if err != nil {
		return nil, entryBlock{}, err
	}
	st, err := profiles.ParseStore(src)
	if err != nil {
		return nil, entryBlock{}, fmt.Errorf("slotedit: %w", err)
	}
	if len(entries) != len(st.Profiles) {
		return nil, entryBlock{}, fmt.Errorf("slotedit: the file has %d profiles but %d [[profiles]] lines; edit it by hand", len(st.Profiles), len(entries))
	}
	if index < 0 || index >= len(entries) {
		return nil, entryBlock{}, fmt.Errorf("slotedit: no profile at index %d (the file has %d)", index, len(entries))
	}
	return lines, entries[index], nil
}

// SetAuto applies patch to the entry at index, changing only the lines it
// targets: a key that exists has its value replaced in place (a trailing
// comment kept), a removed key loses its line, and a missing key is inserted
// after the entry's last key (before any sub-table). A comment above a
// removed key stays where it was.
func SetAuto(src []byte, index int, patch AutoPatch) ([]byte, error) {
	fields, err := patchFields(patch)
	if err != nil {
		return nil, err
	}
	lines, e, err := autoEntry(src, index)
	if err != nil {
		return nil, err
	}
	keys := map[string]int{}
	dotted := map[string]bool{}
	var tables []string
	last := e.header
	inOwn := true
	for i := e.header + 1; i < e.end; i++ {
		if n, ok := tableName(lines[i]); ok {
			tables = append(tables, n)
			inOwn = false
			continue
		}
		if !inOwn {
			continue
		}
		if root, ok := dottedRoot(lines[i]); ok {
			dotted[root] = true
			continue
		}
		if kv, ok := parseKV(lines[i]); ok {
			if valueEnd(lines[i], kv.valStart) < 0 {
				return nil, fmt.Errorf("slotedit: profile %d: %s spans more than one line; edit the file by hand", index, kv.key)
			}
			keys[kv.key] = i
			last = i
		}
	}

	replace := map[int]string{}
	drop := map[int]bool{}
	var inserted []string
	for _, f := range fields {
		if dotted[f.key] || slices.ContainsFunc(tables, func(n string) bool {
			return strings.HasPrefix(n, "[profiles."+f.key+"]") || strings.HasPrefix(n, "[profiles."+f.key+".") ||
				strings.HasPrefix(n, "[[profiles."+f.key+"]") || strings.HasPrefix(n, "[[profiles."+f.key+".")
		}) {
			return nil, fmt.Errorf("slotedit: profile %d writes %s as a table or dotted keys; edit the file by hand", index, f.key)
		}
		i, has := keys[f.key]
		switch {
		case f.val == "" && has:
			drop[i] = true
		case f.val == "":
		case has:
			kv, _ := parseKV(lines[i])
			end := valueEnd(lines[i], kv.valStart)
			replace[i] = lines[i][:kv.valStart] + f.val + lines[i][end:]
		default:
			inserted = append(inserted, f.key+" = "+f.val+"\n")
		}
	}

	var b strings.Builder
	for i, l := range lines {
		if r, ok := replace[i]; ok {
			l = r
		}
		if !drop[i] {
			b.WriteString(l)
		}
		if i == last && len(inserted) > 0 {
			if !drop[i] && !strings.HasSuffix(l, "\n") {
				b.WriteString("\n")
			}
			b.WriteString(strings.Join(inserted, ""))
		}
	}
	return []byte(b.String()), nil
}

// RemoveAuto deletes the entry at index the way Remove deletes a slot
// profile: its comment block, its lines up to its content's end and the
// blank lines after them. A comment paragraph after its content stays.
func RemoveAuto(src []byte, index int) ([]byte, error) {
	lines, e, err := autoEntry(src, index)
	if err != nil {
		return nil, err
	}
	return removeBlock(lines, e), nil
}

// SetEnabled writes the file's top-level enabled switch: an existing
// `enabled = ...` line has its value replaced in place (a trailing comment
// kept); a file without one gets `enabled = <on>` above its first table's
// comment block (after a file header that a blank line separates), or at
// the end when it has no table. The line is written even when on is true,
// which an absent key also means.
func SetEnabled(src []byte, on bool) ([]byte, error) {
	lines, _, err := scanWith(src, isAutoHeader)
	if err != nil {
		return nil, err
	}
	val := strconv.FormatBool(on)
	at := len(lines)
	for i, l := range lines {
		if _, ok := tableName(l); ok {
			at = i
			break
		}
		kv, ok := parseKV(l)
		if !ok || kv.key != "enabled" {
			continue
		}
		end := valueEnd(l, kv.valStart)
		if end < 0 {
			return nil, errors.New("slotedit: enabled spans more than one line; edit the file by hand")
		}
		out := slices.Clone(lines)
		out[i] = l[:kv.valStart] + val + l[end:]
		return []byte(strings.Join(out, "")), nil
	}
	var b strings.Builder
	if at < len(lines) {
		for at > 0 && isComment(lines[at-1]) {
			at--
		}
		b.WriteString(strings.Join(lines[:at], ""))
		b.WriteString("enabled = " + val + "\n\n")
		b.WriteString(strings.Join(lines[at:], ""))
		return []byte(b.String()), nil
	}
	b.Write(src)
	if len(src) > 0 && !bytes.HasSuffix(src, []byte("\n")) {
		b.WriteString("\n")
	}
	b.WriteString("enabled = " + val + "\n")
	return []byte(b.String()), nil
}
