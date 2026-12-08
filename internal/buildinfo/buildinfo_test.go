package buildinfo

import (
	"strings"
	"testing"
)

// TestCurrentUnstampedIsUnknown: a binary built without ldflags (go build,
// go test) must say it does not know its version, never a made-up number.
func TestCurrentUnstampedIsUnknown(t *testing.T) {
	got := Current()
	if got.Version != "unknown" || got.Known() {
		t.Errorf("Current() = %+v, Known %v; want Version unknown and not Known", got, got.Known())
	}
	if strings.Contains(got.String(), "0.1.0") {
		t.Errorf("String() = %q, must never carry the old hard-coded 0.1.0", got.String())
	}
}

// TestStringShape: the line `--version` prints is "<version> (<short commit>, <date>)".
func TestStringShape(t *testing.T) {
	got := Info{Version: "v-abc", Commit: "abcdef1234567890", Built: "2026-12-07"}.String()
	if want := "v-abc (abcdef1, 2026-12-07)"; got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
}

// TestStringVersionOnly: with no commit and no date there is nothing to put
// in parentheses, so only the version prints (a hand-stamped or test build).
func TestStringVersionOnly(t *testing.T) {
	if got := (Info{Version: "9.9.9"}).String(); got != "9.9.9" {
		t.Errorf("String() = %q, want %q", got, "9.9.9")
	}
}
