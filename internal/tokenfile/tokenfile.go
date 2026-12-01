// Package tokenfile loads the shared bearer token that wt-model and its
// session clients read from a private file.
package tokenfile

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// FingerprintDomain separates this system's token fingerprints from any other
// system's hash of the same string.
const FingerprintDomain = "wt-model-token-fp-v1\x00"

// MinLength is the shortest token the setup and rotate paths call long enough;
// anything shorter is "short" (see Short).
const MinLength = 32

// Fingerprint returns the first 8 lowercase hex characters of
// SHA-256(FingerprintDomain + token). It is for comparing two copies of a
// token (a status row, a plan line) without showing either; it is not a
// secret and is not safe to show for a short or human-chosen token, which a
// guess could confirm.
func Fingerprint(token string) string {
	sum := sha256.Sum256([]byte(FingerprintDomain + token))
	return hex.EncodeToString(sum[:4])
}

// Short reports whether a token is shorter than MinLength.
func Short(token string) bool { return len(token) < MinLength }

// Kind says which check a token file failed.
type Kind int

const (
	KindStat  Kind = iota // the file could not be stat'ed
	KindRead              // the file could not be read
	KindEmpty             // the file holds no token
	KindLoose             // group or other can access the file
)

// Error is a token file failure. Only a KindLoose error carries a complete
// sentence with its way out; the other kinds carry the path and the OS
// reason, and each caller adds its own way out. Err keeps the underlying OS
// error, so errors.Is can tell a genuinely missing file (os.ErrNotExist —
// which every reader maps to "no key") from any other failure to inspect the
// file (EACCES, ENOTDIR, …), which must never read as absence.
type Error struct {
	Path   string
	Kind   Kind
	Detail string // the OS reason, or the mode for KindLoose
	Err    error  // the underlying OS error, when the failure came from one
}

// Unwrap exposes Err to errors.Is/errors.As.
func (e *Error) Unwrap() error { return e.Err }

func (e *Error) Error() string {
	switch e.Kind {
	case KindLoose:
		return fmt.Sprintf("token file %s is accessible by group or other (mode %s); run 'chmod 600 %s'", e.Path, e.Detail, e.Path)
	case KindEmpty:
		return fmt.Sprintf("token file %s is empty", e.Path)
	default:
		return fmt.Sprintf("token file %s: %s", e.Path, e.Detail)
	}
}

// reason is why a file call failed without the operation and path.
func reason(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// CheckMode reports a *Error of KindLoose when group or other can access a
// file of this mode (anything but 0600 or stricter), else nil. It reads no
// file: a caller checks the mode before it reads, so a loose file is never
// read.
func CheckMode(path string, perm os.FileMode) error {
	if perm&0o077 != 0 {
		return &Error{Path: path, Kind: KindLoose, Detail: fmt.Sprintf("%04o", perm&0o777)}
	}
	return nil
}

// Parse validates a token file from its mode and bytes: CheckMode first, then
// the trimmed token, or a KindEmpty *Error when it holds none. A loose empty
// file reports loose. A caller that has not read yet runs CheckMode before
// reading (Load does), so Parse's own check repeats it harmlessly.
func Parse(path string, perm os.FileMode, raw []byte) (string, error) {
	if err := CheckMode(path, perm); err != nil {
		return "", err
	}
	tok := strings.TrimSpace(string(raw))
	if tok == "" {
		return "", &Error{Path: path, Kind: KindEmpty}
	}
	return tok, nil
}

// Load reads the token from path. The file must not be accessible by group
// or other (mode 0600 or stricter) and must hold a non-empty token;
// surrounding whitespace is trimmed. A failure is an *Error.
func Load(path string) (string, error) {
	st, err := os.Stat(path)
	if err != nil {
		return "", &Error{Path: path, Kind: KindStat, Detail: reason(err), Err: err}
	}
	if err := CheckMode(path, st.Mode().Perm()); err != nil {
		return "", err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", &Error{Path: path, Kind: KindRead, Detail: reason(err), Err: err}
	}
	return Parse(path, st.Mode().Perm(), raw)
}
