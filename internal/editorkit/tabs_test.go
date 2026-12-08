package editorkit

import (
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/themes"
)

// TestTabBarBracketsTheCurrentTab verifies the tab bar draws the names it is
// given in order with the current one in brackets: the names are passed in,
// and the current tab must be bracketed for a terminal without colour.
func TestTabBarBracketsTheCurrentTab(t *testing.T) {
	if got, want := ansi.Strip(TabBar(themes.Theme{}, []string{"A", "B"}, 1)), " A   [B]"; got != want {
		t.Errorf("TabBar current 1 = %q, want %q", got, want)
	}
	if got, want := ansi.Strip(TabBar(themes.Theme{}, []string{"A", "B"}, 0)), "[A]   B "; got != want {
		t.Errorf("TabBar current 0 = %q, want %q", got, want)
	}
}

// TestTabBarFitNarrowsToTheWidth verifies TabBarFit draws the full bar when
// it fits and otherwise the fullest narrower form that does, ending with the
// current tab alone: a screen with five tabs must still fit a 40-column
// terminal, and the current tab must stay bracketed in every form.
func TestTabBarFitNarrowsToTheWidth(t *testing.T) {
	names := []string{"Models", "Aliases", "Profiles", "Slot profiles", "Setup"}
	short := []string{"", "", "", "Slots", ""}
	for _, tc := range []struct {
		current, width int
		want           string
	}{
		{1, 80, " Models   [Aliases]   Profiles    Slot profiles    Setup "},
		{1, 0, " Models   [Aliases]   Profiles    Slot profiles    Setup "},
		{1, 50, " Models   [Aliases]   Profiles    Slots    Setup "},
		{1, 40, "Models [Aliases] Profiles Slots Setup"},
		{3, 40, "Models Aliases Profiles [Slots] Setup"},
		{3, 20, "[Slot profiles] 4 of 5"},
	} {
		got := ansi.Strip(TabBarFit(themes.Theme{}, names, short, tc.current, tc.width))
		if got != tc.want {
			t.Errorf("TabBarFit(current %d, width %d) = %q, want %q", tc.current, tc.width, got, tc.want)
		}
	}
}
