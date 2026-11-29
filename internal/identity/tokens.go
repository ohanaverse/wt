package identity

import (
	"strings"
)

// dropTokens are pieces that say where or how a model is served, never which
// model it is. It is the same list as modeltiers/src/modeltiers/tokens.py.
var dropTokens = map[string]bool{
	"cloud": true, "free": true, "batch": true, "latest": true, "it": true,
	"mlx": true, "4bit": true, "6bit": true, "8bit": true,
	"nvfp4": true, "fp4": true, "fp8": true, "fp16": true, "bf16": true,
}

func isSeparator(r rune) bool {
	switch r {
	case ' ', '-', '_', '/', ':', '(', ')':
		return true
	}
	return false
}

func isDigit(r rune) bool  { return r >= '0' && r <= '9' }
func isLetter(r rune) bool { return r >= 'a' && r <= 'z' }

// Tokens reduces a model name to the pieces two spellings of one model
// share: a port of modeltiers' tokens(), so the suggester matches exactly as
// modeltiers does. It lower-cases, drops everything through the first "/",
// splits on space - _ / : ( ), drops the serving words in dropTokens, then
// splits each piece where a letter is followed by a digit and at a "."
// between two digits. A digit followed by letters stays whole (qwen3-8b is
// qwen 3 8b, qwen3.8 is qwen 3 8).
func Tokens(name string) []string {
	lowered := strings.ToLower(name)
	body := lowered
	if i := strings.Index(lowered, "/"); i >= 0 {
		body = lowered[i+1:]
	}
	var out []string
	for _, piece := range strings.FieldsFunc(body, isSeparator) {
		if dropTokens[piece] {
			continue
		}
		out = append(out, splitInner(piece)...)
	}
	return out
}

// splitInner cuts a piece between a letter and a digit and at a "." that has
// a digit on each side (the dot itself is dropped); empty parts are omitted.
func splitInner(piece string) []string {
	rs := []rune(piece)
	var parts []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			parts = append(parts, string(cur))
			cur = nil
		}
	}
	for i, r := range rs {
		if r == '.' && i > 0 && i+1 < len(rs) && isDigit(rs[i-1]) && isDigit(rs[i+1]) {
			flush()
			continue
		}
		if isDigit(r) && i > 0 && isLetter(rs[i-1]) {
			flush()
		}
		cur = append(cur, r)
	}
	flush()
	return parts
}

// Suggestion proposes that one registry row is the identity IdentityName.
// It is advice only: nothing applies it.
type Suggestion struct {
	ProviderID, ModelName, IdentityName string
}

// Suggest proposes an identity for each of rows (the rows no catalog entry
// lists) whose Tokens equal those of exactly one catalog identity_name. A row
// with no tokens, with no match or with more than one never gets a
// suggestion. It reads the catalog only; it applies nothing and does not
// call Resolve. Suggestions come in row order.
func Suggest(c *Catalog, rows []Row) []Suggestion {
	byTokens := map[string][]string{}
	for _, e := range c.Entries() {
		toks := Tokens(e.Name)
		if len(toks) == 0 {
			continue
		}
		k := strings.Join(toks, "\x00")
		byTokens[k] = append(byTokens[k], e.Name)
	}
	var out []Suggestion
	for _, r := range rows {
		toks := Tokens(r.ModelName)
		if len(toks) == 0 {
			continue
		}
		names := byTokens[strings.Join(toks, "\x00")]
		if len(names) != 1 {
			continue
		}
		out = append(out, Suggestion{ProviderID: r.ProviderID, ModelName: r.ModelName, IdentityName: names[0]})
	}
	return out
}
