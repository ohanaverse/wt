package main

import (
	"strings"
	"testing"
)

// TestAskYesNoDefaultsToNo verifies the confirm rule the replace prompt
// relies on: only an explicit y/yes consents; an empty line, other text, or
// EOF is a refusal. A default-yes regression here would let an accidental
// Enter stop a running model.
func TestAskYesNoDefaultsToNo(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  bool
	}{
		{"explicit y", "y\n", true},
		{"explicit yes", "YES\n", true},
		{"empty line refuses", "\n", false},
		{"other text refuses", "n\n", false},
		{"eof refuses", "", false},
	}
	for _, tc := range cases {
		ok, err := askYesNo(strings.NewReader(tc.input))
		if err != nil {
			t.Errorf("%s: err = %v, want nil", tc.name, err)
		}
		if ok != tc.want {
			t.Errorf("%s: askYesNo() = %v, want %v", tc.name, ok, tc.want)
		}
	}
}
