package modelmode

import (
	"errors"
	"io"
	"strings"
	"testing"
)

// TestReadImportTokenAcceptsOneLine pins the accepted shape: exactly one
// newline-terminated line of printable ASCII, up to ImportMaxBytes in all.
// Why: the importer is fed by another machine's ssh, so anything looser lets
// a truncated or concatenated token become a stored one.
func TestReadImportTokenAcceptsOneLine(t *testing.T) {
	for _, in := range []string{"abcDEF0123-_=+/.\n", strings.Repeat("A", ImportMaxBytes-1) + "\n"} {
		got, err := ReadImportToken(strings.NewReader(in))
		if err != nil || got.Reveal() != strings.TrimSuffix(in, "\n") {
			t.Fatalf("len %d: err = %v, token length %d", len(in), err, len(got.Reveal()))
		}
	}
}

// TestReadImportTokenRefusesBadFraming pins each refusal by rule and that no
// input byte reaches the error text (a sentinel in every input).
// Why: a validation error that quotes its input would print a token.
func TestReadImportTokenRefusesBadFraming(t *testing.T) {
	cases := []struct{ name, in, rule string }{
		{"empty input", "", ImportRuleEmpty},
		{"empty line", "\n", ImportRuleEmpty},
		{"truncated, no newline", "SENTINELtoken", ImportRuleNoNewline},
		{"two lines", "SENTINELone\nSENTINELtwo\n", ImportRuleOneLine},
		{"line then blank line", "SENTINELone\n\n", ImportRuleOneLine},
		{"space", "SENTINEL one\n", ImportRuleChars},
		{"tab", "SENTINEL\tone\n", ImportRuleChars},
		{"carriage return", "SENTINELone\r\n", ImportRuleChars},
		{"non-ASCII", "SENTINEL\xc3\xa9\n", ImportRuleChars},
		{"NUL", "SENTINEL\x00\n", ImportRuleChars},
		{"over long", "SENTINEL" + strings.Repeat("A", ImportMaxBytes) + "\n", ImportRuleLong},
	}
	for _, c := range cases {
		got, err := ReadImportToken(strings.NewReader(c.in))
		var ie *ImportInputError
		if !errors.As(err, &ie) || ie.Rule != c.rule {
			t.Errorf("%s: err = %v, want rule %q", c.name, err, c.rule)
			continue
		}
		if got != "" {
			t.Errorf("%s: a token came back with the refusal", c.name)
		}
		for _, bad := range []string{"SENTINEL", "\xc3", "\x00", "\t", "\r"} {
			if strings.Contains(err.Error(), bad) {
				t.Errorf("%s: the error quotes input (%q)", c.name, bad)
			}
		}
	}
}

// endless is a reader of 'A' that counts what was taken from it.
type endless struct{ n int }

func (e *endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'A'
	}
	e.n += len(p)
	return len(p), nil
}

var _ io.Reader = (*endless)(nil)

// TestReadImportTokenReadsAtMostTheLimit pins the 4 KiB bound on a stream that
// never ends. Why: stdin is another machine's ssh; an unbounded read is a
// memory and hang risk.
func TestReadImportTokenReadsAtMostTheLimit(t *testing.T) {
	e := &endless{}
	if _, err := ReadImportToken(e); err == nil {
		t.Fatal("an endless stream was accepted")
	}
	if e.n > ImportMaxBytes+1 {
		t.Errorf("read %d bytes, limit %d", e.n, ImportMaxBytes+1)
	}
}
