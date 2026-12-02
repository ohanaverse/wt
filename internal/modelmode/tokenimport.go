package modelmode

import (
	"bytes"
	"io"
)

// ImportHandshakeLine is the one fixed line `wt token import --handshake`
// prints on stdout before it reads stdin. `wt-model token copy-to` writes the
// token only after reading exactly this line, so a remote shell that eats
// stdin, or an older wt without the subcommand, never receives one. The value
// is fixed: both binaries' tests quote it.
const ImportHandshakeLine = "wt-token-import v1 ready"

// ImportMaxBytes is the most input ReadImportToken accepts, counting the one
// trailing newline.
const ImportMaxBytes = 4096

// The refusal rules of ReadImportToken. Their values are fixed text: tests
// and `wt token import`'s output quote them, and none may carry an input byte.
const (
	ImportRuleEmpty     = "the input is empty"
	ImportRuleNoNewline = "the input does not end in a newline (it may be cut short)"
	ImportRuleOneLine   = "the input must be exactly one line"
	ImportRuleChars     = "the token may hold only printable ASCII with no spaces"
	ImportRuleLong      = "the input is longer than 4096 bytes"
	ImportRuleRead      = "the input could not be read"
)

// ImportInputError is a refused import input. Rule is one of the ImportRule
// constants, so the error names the rule alone and never quotes a byte of the
// input (which may be a token).
type ImportInputError struct{ Rule string }

// Error names the rule that refused the input.
func (e *ImportInputError) Error() string { return "the token input was refused: " + e.Rule }

// ReadImportToken reads the one-line token `wt token import` accepts. It reads
// at most ImportMaxBytes+1 bytes (io.LimitReader), so a stream that never ends
// cannot grow the read or hang it. Checks, in order: longer than ImportMaxBytes
// (Long); no newline (empty input is Empty, else NoNewline, a cut-short read);
// bytes after the first newline (OneLine); an empty line (Empty); any byte
// outside 0x21-0x7e (Chars, which excludes spaces, tabs, carriage returns and
// non-ASCII). A failed read is Read, whatever the reader said. The error is
// &ImportInputError{Rule: ...} carrying one of the ImportRule constants. A
// refusal returns the empty Secret.
//
// The limit is "at most ImportMaxBytes bytes including the newline": 4095
// printable bytes plus a newline is accepted, 4096 plus a newline is Long, and
// 4096 with no newline is NoNewline.
func ReadImportToken(r io.Reader) (Secret, error) {
	b, err := io.ReadAll(io.LimitReader(r, ImportMaxBytes+1))
	if err != nil {
		// A read failure is refused by its own rule and the reader's error is
		// dropped: a reader's error text may embed what it read (#799).
		return "", &ImportInputError{Rule: ImportRuleRead}
	}
	if len(b) > ImportMaxBytes {
		return "", &ImportInputError{Rule: ImportRuleLong}
	}
	nl := bytes.IndexByte(b, '\n')
	if nl < 0 {
		if len(b) == 0 {
			return "", &ImportInputError{Rule: ImportRuleEmpty}
		}
		return "", &ImportInputError{Rule: ImportRuleNoNewline}
	}
	if nl != len(b)-1 {
		return "", &ImportInputError{Rule: ImportRuleOneLine}
	}
	line := b[:nl]
	if len(line) == 0 {
		return "", &ImportInputError{Rule: ImportRuleEmpty}
	}
	for _, c := range line {
		if c < 0x21 || c > 0x7e {
			return "", &ImportInputError{Rule: ImportRuleChars}
		}
	}
	return Secret(line), nil
}
