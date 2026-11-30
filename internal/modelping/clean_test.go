package modelping

import (
	"strings"
	"testing"
	"unicode"

	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
)

// TestCleanDropsControlsAndBidi pins the decode boundary's one rule: text a
// remote server sent comes back as one printable line, so it cannot forge
// lines, retitle the terminal or reorder a line (style guide M11).
func TestCleanDropsControlsAndBidi(t *testing.T) {
	cases := map[string]string{
		"plain":             "plain",
		"a\nb":              "a b",
		"a\r\n\t b":         "a b",
		"x\x1b[31mred\x07":  "x[31mred",
		"‮evil‬":            "evil",
		"  spaced   out  ":  "spaced out",
		"c1\u0085ctl\u009b": "c1ctl",
		"bidi⁦i⁩‏":          "bidii",
	}
	for in, want := range cases {
		if got := Clean(in); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
		for _, r := range Clean(in) {
			if unicode.IsControl(r) {
				t.Errorf("Clean(%q) kept control %U", in, r)
			}
		}
	}
	if strings.Contains(Clean("a\nb"), "\n") {
		t.Error("newline survived")
	}
}

// TestClampScoreMatchesCleanBeforeTheCut pins that modelapi.ClampScore (which
// cannot import this package) and Clean stay one algorithm: the clamp is
// Clean's text cut to n runes, minus a space the cut leaves at the end.
func TestClampScoreMatchesCleanBeforeTheCut(t *testing.T) {
	inputs := []string{
		"S39",
		"S\x1b[31m9\x1b[0m",
		"a\tb\tc",
		"line one\r\nline two",
		"a        b   c",
		"‮evil‬",
		"nul\x00byte",
		"一二三四五六七八九十一二三四",
		strings.Repeat("x", 300),
	}
	for _, s := range inputs {
		for _, n := range []int{0, 1, 5, 12, 300} {
			want := []rune(Clean(s))
			if len(want) > n {
				want = want[:n]
			}
			wantS := string(want)
			if len(want) > 0 && n < len([]rune(Clean(s))) {
				wantS = strings.TrimRight(wantS, " ")
			}
			if got := modelapi.ClampScore(s, n); got != wantS {
				t.Errorf("ClampScore(%q, %d) = %q, want %q", s, n, got, wantS)
			}
		}
	}
}
