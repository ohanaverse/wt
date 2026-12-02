package modeladmin

import (
	"errors"
	"testing"
)

// TestParseContextWindow verifies the form's Context text: empty is not
// given, 0 is given (it clears the key), a whole number from 1 is the window,
// and everything else — a suffix, a separator, a fraction, a negative, a
// number past int32 — is a FieldError on the context-window field with the
// sentence the form shows. A lenient parse here would store a window the
// registry's own validator refuses, and the save would fail further from the
// field at fault.
func TestParseContextWindow(t *testing.T) {
	for _, c := range []struct {
		text   string
		tokens int
		given  bool
	}{
		{"", 0, false},
		{"  ", 0, false},
		{"0", 0, true},
		{"1", 1, true},
		{" 262144 ", 262144, true},
		{"1000000", 1000000, true},
		{"1048576", MaxContextWindow, true},
	} {
		tokens, given, err := ParseContextWindow(c.text)
		if err != nil || tokens != c.tokens || given != c.given {
			t.Errorf("ParseContextWindow(%q) = %d, %v, %v; want %d, %v, nil", c.text, tokens, given, err, c.tokens, c.given)
		}
	}
	const want = "context window must be a whole number of tokens from 1; 0 clears it"
	for _, text := range []string{"262k", "262,144", "1.5", "-5", "abc"} {
		_, _, err := ParseContextWindow(text)
		var fe *FieldError
		if !errors.As(err, &fe) || fe.Field != FieldContextWindow || fe.Msg != want {
			t.Errorf("ParseContextWindow(%q) error = %v; want a %s FieldError saying %q", text, err, FieldContextWindow, want)
		}
	}
}

// TestParseContextWindowRefusesAnImplausiblyLargeNumber verifies the form's
// ceiling: a whole number above MaxContextWindow (1 Mi tokens, what a "1M"
// window really is) is refused with a sentence that names the ceiling,
// rather than the "whole number" one, which the typed text already is. No
// model serves 2 billion tokens, so a number that large is a slip of the
// finger, and storing it would list as "2.1G"-sized nonsense.
func TestParseContextWindowRefusesAnImplausiblyLargeNumber(t *testing.T) {
	for _, text := range []string{"1048577", "2147483647", "2147483648", "99999999999999999999"} {
		_, _, err := ParseContextWindow(text)
		var fe *FieldError
		if !errors.As(err, &fe) || fe.Field != FieldContextWindow || fe.Msg != "context window must be at most 1048576 tokens here; a larger window is set with `wt-model model edit --context-window`" {
			t.Errorf("ParseContextWindow(%q) error = %v; want the ceiling sentence on %s", text, err, FieldContextWindow)
		}
	}
}
