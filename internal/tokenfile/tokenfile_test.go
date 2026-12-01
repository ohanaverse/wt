package tokenfile

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestTokenFileKindsAndLooseSentence proves each failure has its own Kind and
// that only the loose-mode failure carries a complete shared sentence (the
// others leave the way out to each caller), and that a good file is trimmed.
func TestTokenFileKindsAndLooseSentence(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string, mode os.FileMode) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	kindOf := func(err error) (*Error, bool) {
		var te *Error
		return te, errors.As(err, &te)
	}

	loose := write("loose", "tok\n", 0o644)
	_, err := Load(loose)
	te, ok := kindOf(err)
	if !ok || te.Kind != KindLoose || te.Path != loose {
		t.Fatalf("loose: %v", err)
	}
	want := "token file " + loose + " is accessible by group or other (mode 0644); run 'chmod 600 " + loose + "'"
	if err.Error() != want {
		t.Errorf("loose text = %q, want %q", err.Error(), want)
	}

	for _, body := range []string{"", " \n\t\n"} {
		p := write("empty", body, 0o600)
		_, err = Load(p)
		te, ok = kindOf(err)
		if !ok || te.Kind != KindEmpty || !strings.Contains(err.Error(), p) {
			t.Errorf("empty %q: %v", body, err)
		}
	}

	missing := filepath.Join(dir, "nope")
	_, err = Load(missing)
	te, ok = kindOf(err)
	if !ok || te.Kind != KindStat || !strings.Contains(err.Error(), missing) || !strings.Contains(err.Error(), "no such file") {
		t.Errorf("missing: %v", err)
	}

	good := write("good", "  secret \n", 0o600)
	tok, err := Load(good)
	if err != nil || tok != "secret" {
		t.Errorf("good = %q, %v", tok, err)
	}
}

// TestLoadStatErrorsKeepTheMissingDistinction proves that a stat failure
// keeps its underlying OS cause inspectable: only a genuinely missing file
// reads as os.ErrNotExist (every reader maps that to "no key"), while any
// other stat failure — the ENOTDIR of a path traversing a regular file, say
// — must not. Load assigns KindStat to every os.Stat failure, so without the
// preserved cause a caller cannot tell "no key yet" from "cannot inspect the
// key"; the wt-model home's reader silently reported `(unset)` over a key
// file it never managed to stat (fix round 2, Finding 1).
func TestLoadStatErrorsKeepTheMissingDistinction(t *testing.T) {
	dir := t.TempDir()
	filler := filepath.Join(dir, "file")
	if err := os.WriteFile(filler, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := Load(filepath.Join(dir, "missing"))
	var te *Error
	if !errors.As(err, &te) || te.Kind != KindStat {
		t.Fatalf("missing: %v", err)
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing file's stat error = %v, want errors.Is(err, os.ErrNotExist) to hold", err)
	}

	_, err = Load(filepath.Join(filler, "key")) // ENOTDIR: filler is a regular file
	if !errors.As(err, &te) || te.Kind != KindStat {
		t.Fatalf("ENOTDIR: %v", err)
	}
	if errors.Is(err, os.ErrNotExist) {
		t.Errorf("an ENOTDIR stat failure reads as missing: %v", err)
	}
	if !strings.Contains(err.Error(), "not a directory") {
		t.Errorf("ENOTDIR error text = %q, want the OS reason kept in it", err.Error())
	}
}

// TestParseMatchesLoad proves Parse over (path, perm, bytes) gives the same
// token and the same error kind, detail and text as Load over the file on
// disk. The service engine validates a token file through an FS seam with
// Parse; if the two drifted, a token file would be judged differently by the
// session client and by the setup flow.
func TestParseMatchesLoad(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		body string
		mode os.FileMode
	}{
		{"good", "tok\n", 0o600},
		{"blank", "  \n", 0o600},
		{"loose", "tok", 0o644},
		{"loose-empty", "", 0o640},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := filepath.Join(dir, c.name)
			if err := os.WriteFile(p, []byte(c.body), c.mode); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(p, c.mode); err != nil {
				t.Fatal(err)
			}
			st, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			wantTok, wantErr := Load(p)
			gotTok, gotErr := Parse(p, st.Mode().Perm(), []byte(c.body))
			if gotTok != wantTok {
				t.Errorf("token = %q, Load gave %q", gotTok, wantTok)
			}
			if (gotErr == nil) != (wantErr == nil) {
				t.Fatalf("Parse err = %v, Load err = %v", gotErr, wantErr)
			}
			if wantErr == nil {
				return
			}
			var g, w *Error
			if !errors.As(gotErr, &g) || !errors.As(wantErr, &w) {
				t.Fatalf("not *Error: Parse %v, Load %v", gotErr, wantErr)
			}
			if g.Kind != w.Kind || g.Detail != w.Detail || gotErr.Error() != wantErr.Error() {
				t.Errorf("Parse = %+v (%q), Load = %+v (%q)", g, gotErr, w, wantErr)
			}
		})
	}
}

// TestParseLooseAndEmpty pins CheckMode and Parse on their own: a loose mode
// reports its octal detail, a blank file is empty, a good file is trimmed,
// and the loose check runs before the empty one so a loose empty file reports
// loose. The service engine's messages depend on that order.
func TestParseLooseAndEmpty(t *testing.T) {
	kind := func(err error) (*Error, bool) {
		var te *Error
		return te, errors.As(err, &te)
	}
	const path = "/x/server.token"

	_, err := Parse(path, 0o644, []byte("tok"))
	if te, ok := kind(err); !ok || te.Kind != KindLoose || te.Detail != "0644" {
		t.Errorf("loose: %v", err)
	}
	_, err = Parse(path, 0o600, []byte(" \n"))
	if te, ok := kind(err); !ok || te.Kind != KindEmpty {
		t.Errorf("empty: %v", err)
	}
	tok, err := Parse(path, 0o600, []byte("  abc \n"))
	if err != nil || tok != "abc" {
		t.Errorf("good = %q, %v", tok, err)
	}
	_, err = Parse(path, 0o640, []byte(" "))
	if te, ok := kind(err); !ok || te.Kind != KindLoose {
		t.Errorf("loose and empty: %v", err)
	}
	if err := CheckMode("/x", 0o600); err != nil {
		t.Errorf("CheckMode 0600 = %v", err)
	}
	err = CheckMode("/x", 0o604)
	if te, ok := kind(err); !ok || te.Kind != KindLoose || te.Detail != "0604" {
		t.Errorf("CheckMode 0604: %v", err)
	}
}

// TestLoadNeverReadsALooseFile proves a group- or other-accessible file is
// reported loose even when the owner cannot read it: Load checks the mode
// before it reads, so the failure is KindLoose, never KindRead. A refactor
// that read first would change which message the user sees and would read a
// file that must not be read.
func TestLoadNeverReadsALooseFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any file")
	}
	p := filepath.Join(t.TempDir(), "server.token")
	if err := os.WriteFile(p, []byte("tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o204); err != nil {
		t.Fatal(err)
	}
	_, err := Load(p)
	var te *Error
	if !errors.As(err, &te) || te.Kind != KindLoose {
		t.Fatalf("Load = %v, want KindLoose", err)
	}
}

// TestFingerprintIsDomainSeparated pins that the fingerprint is not the
// plain SHA-256 of the token: a fingerprint of this system must match no
// other system's hash of the same string (spec section 2).
func TestFingerprintIsDomainSeparated(t *testing.T) {
	plain := sha256.Sum256([]byte("abc"))
	if got := Fingerprint("abc"); got == hex.EncodeToString(plain[:4]) { // "ba7816bf"
		t.Fatalf("fingerprint %q is the undomained hash", got)
	}
	want := sha256.Sum256([]byte("wt-model-token-fp-v1\x00abc"))
	if got := Fingerprint("abc"); got != hex.EncodeToString(want[:4]) {
		t.Errorf("Fingerprint(abc) = %q, want %q", got, hex.EncodeToString(want[:4]))
	}
}

// TestFingerprintIs8Hex proves a fingerprint is always 8 lowercase hex
// characters, stable across calls, and differs between two tokens, so it can
// stand in for a token in a plan line or a status row.
func TestFingerprintIs8Hex(t *testing.T) {
	re := regexp.MustCompile(`^[0-9a-f]{8}$`)
	for _, tok := range []string{"", "a", strings.Repeat("k", 44)} {
		if got := Fingerprint(tok); !re.MatchString(got) {
			t.Errorf("Fingerprint(%d chars) = %q, want 8 lowercase hex", len(tok), got)
		}
	}
	if Fingerprint("a") == Fingerprint("b") {
		t.Error("Fingerprint(a) == Fingerprint(b)")
	}
	if Fingerprint("a") != Fingerprint("a") {
		t.Error("Fingerprint is not stable across calls")
	}
}

// TestShort pins the short-token threshold: 31 characters is short, 32 is
// not, and an empty token is short.
func TestShort(t *testing.T) {
	if !Short(strings.Repeat("x", 31)) {
		t.Error("31 characters should be short")
	}
	if Short(strings.Repeat("x", 32)) {
		t.Error("32 characters should not be short")
	}
	if !Short("") {
		t.Error("empty should be short")
	}
}
