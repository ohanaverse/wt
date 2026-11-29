package cli

import (
	"strings"
	"testing"
	"time"
)

// TestParseSince pins the --since grammar both `wt usage` and `wt-model
// usage` share: a Go duration or <N>d, from one minute to 90 days, an empty
// value meaning one hour. It matters because the server clamps nothing the
// client can get wrong silently: an out-of-range or wrapped value must be
// refused here with one stable wording (style guide M6), and the <N>d form
// is bounded on the integer so a huge N can never wrap time.Duration back
// into range.
func TestParseSince(t *testing.T) {
	const (
		notDuration = `is not a duration (use 90m, 6h or 2d)`
		outside     = `is outside 1m to 90d`
	)
	for _, tc := range []struct {
		in   string
		want time.Duration
		err  string // "" for success, else the wording that must follow the quoted value
	}{
		{"", time.Hour, ""},
		{"90m", 90 * time.Minute, ""},
		{"6h", 6 * time.Hour, ""},
		{"1.5h", 90 * time.Minute, ""},
		{"2d", 48 * time.Hour, ""},
		{"1d", 24 * time.Hour, ""},
		{"90d", 90 * 24 * time.Hour, ""},
		{"60s", time.Minute, ""},
		{"91d", 0, outside},
		{"0", 0, outside},
		{"-1h", 0, outside},
		{"30s", 0, outside},
		{"59s", 0, outside},
		{"0d", 0, outside},
		{"1.5d", 0, notDuration},
		{"d", 0, notDuration},
		{"-1d", 0, notDuration},
		{"abc", 0, notDuration},
		{"1d12h", 0, notDuration},
		{"213504d", 0, outside},
		{"9223372036854775807d", 0, outside},
		{"99999999999999999999d", 0, notDuration},
	} {
		got, err := ParseSince(tc.in)
		if tc.err == "" {
			if err != nil || got != tc.want {
				t.Errorf("ParseSince(%q) = %v, %v; want %v, nil", tc.in, got, err, tc.want)
			}
			continue
		}
		if err == nil {
			t.Errorf("ParseSince(%q) = %v, nil; want an error ending %q", tc.in, got, tc.err)
			continue
		}
		wantMsg := "--since " + `"` + tc.in + `" ` + tc.err
		if err.Error() != wantMsg {
			t.Errorf("ParseSince(%q) error = %q; want %q", tc.in, err.Error(), wantMsg)
		}
	}
}

// TestParseSinceQuotesTheValueVisibly verifies the quoted value in an error
// passes through VisibleID, so a control or bidi character typed into the
// flag cannot reach the terminal raw.
func TestParseSinceQuotesTheValueVisibly(t *testing.T) {
	_, err := ParseSince("x‮\x1b")
	if err == nil {
		t.Fatal("ParseSince accepted a hostile value")
	}
	if strings.ContainsAny(err.Error(), "‮\x1b") {
		t.Errorf("error %q carries a raw control or bidi character", err.Error())
	}
}
