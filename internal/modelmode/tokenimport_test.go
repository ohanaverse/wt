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

// TestReadImportTokenPinsThe4KiBEdges pins both sides of ImportMaxBytes, which
// counts the newline, and each refusal's exact text: 4095 printable bytes plus
// a newline (4096 in all) is accepted; 4096 plus a newline (4097) is Long;
// 4096 with no newline is NoNewline (the length check does not fire at the
// limit); 4097 with no newline is Long. Why: an off-by-one at the limit would
// cut a long token short or refuse one the docs say fits, and only an
// over-long row (4105 bytes) pinned the bound before.
func TestReadImportTokenPinsThe4KiBEdges(t *testing.T) {
	if ImportMaxBytes != 4096 {
		t.Fatalf("ImportMaxBytes = %d, the docs and ImportRuleLong say 4096", ImportMaxBytes)
	}
	accepted := strings.Repeat("A", 4095) + "\n"
	got, err := ReadImportToken(strings.NewReader(accepted))
	if err != nil || len(got.Reveal()) != 4095 {
		t.Fatalf("4096 bytes with the newline: err = %v, token length %d", err, len(got.Reveal()))
	}
	cases := []struct {
		name, in, want string
	}{
		{"4096 printable plus a newline", strings.Repeat("A", 4096) + "\n", "the token input was refused: the input is longer than 4096 bytes"},
		{"4096 bytes with no newline", strings.Repeat("A", 4096), "the token input was refused: the input does not end in a newline (it may be cut short)"},
		{"4097 bytes with no newline", strings.Repeat("A", 4097), "the token input was refused: the input is longer than 4096 bytes"},
	}
	for _, c := range cases {
		got, err := ReadImportToken(strings.NewReader(c.in))
		if err == nil || err.Error() != c.want || got != "" {
			t.Errorf("%s: err = %v, token length %d, want %q", c.name, err, len(got.Reveal()), c.want)
		}
	}
}

// failingReader hands out its bytes, then fails with an error whose text
// holds a sentinel (as a reader that wraps the data it read might).
type failingReader struct {
	data string
	done bool
}

func (f *failingReader) Read(p []byte) (int, error) {
	if !f.done && f.data != "" {
		f.done = true
		return copy(p, f.data), nil
	}
	return 0, errors.New("read failed near SENTINELdata")
}

// TestReadImportTokenRefusesAReadFailureByRule pins that a read failure is a
// refusal by ImportRuleRead with the fixed text, before or after some bytes,
// and that the reader's own error text never reaches it. Why: a reader's
// error may embed what it read (a token); every refusal names its rule and
// quotes no input byte (#799).
func TestReadImportTokenRefusesAReadFailureByRule(t *testing.T) {
	for _, data := range []string{"", "SENTINELpartial", "SENTINELwhole\n"} {
		got, err := ReadImportToken(&failingReader{data: data})
		var ie *ImportInputError
		if !errors.As(err, &ie) || ie.Rule != ImportRuleRead {
			t.Errorf("data %d bytes: err = %v, want rule %q", len(data), err, ImportRuleRead)
			continue
		}
		if err.Error() != "the token input was refused: the input could not be read" {
			t.Errorf("data %d bytes: text %q", len(data), err.Error())
		}
		if strings.Contains(err.Error(), "SENTINEL") || got != "" {
			t.Errorf("data %d bytes: the reader's text or a token came back", len(data))
		}
	}
}
