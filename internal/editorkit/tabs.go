package editorkit

import (
	"fmt"

	"github.com/charmbracelet/lipgloss"
	"github.com/ohanaverse/local-ai-setup/wt/internal/themes"
)

// TabBar is the editor's first line: every tab, the current one in brackets
// (and in the accent colour, where there is colour) so that it reads as
// current on a terminal without any.
func TabBar(theme themes.Theme, names []string, current int) string {
	active := lipgloss.NewStyle().Foreground(theme.Token(themes.TokenAccent)).Bold(true)
	dim := lipgloss.NewStyle().Foreground(theme.Token(themes.TokenDim))
	bar := ""
	for i, name := range names {
		if i > 0 {
			bar += "  "
		}
		if i == current {
			bar += active.Render("[" + name + "]")
		} else {
			bar += dim.Render(" " + name + " ")
		}
	}
	return bar
}

// TabBarFit is TabBar made to fit width columns, for a screen with more tabs
// than a narrow terminal holds. It draws the fullest of these that fits:
// TabBar itself; the other tabs by their short names (short[i], or the name
// when short has none); then tight (one space between, no padding), the
// current tab by its name and then by its short name; and last the current
// tab alone with its place ("[Aliases] 2 of 5"). A width that is not
// positive draws TabBar.
func TabBarFit(theme themes.Theme, names, short []string, current, width int) string {
	full := TabBar(theme, names, current)
	if width <= 0 || lipgloss.Width(full) <= width {
		return full
	}
	active := lipgloss.NewStyle().Foreground(theme.Token(themes.TokenAccent)).Bold(true)
	dim := lipgloss.NewStyle().Foreground(theme.Token(themes.TokenDim))
	shortOf := func(i int) string {
		if i < len(short) && short[i] != "" {
			return short[i]
		}
		return names[i]
	}
	draw := func(sep, pad string, currentShort bool) string {
		bar := ""
		for i := range names {
			if i > 0 {
				bar += sep
			}
			switch {
			case i == current && currentShort:
				bar += active.Render("[" + shortOf(i) + "]")
			case i == current:
				bar += active.Render("[" + names[i] + "]")
			default:
				bar += dim.Render(pad + shortOf(i) + pad)
			}
		}
		return bar
	}
	for _, bar := range []string{draw("  ", " ", false), draw(" ", "", false), draw(" ", "", true)} {
		if lipgloss.Width(bar) <= width {
			return bar
		}
	}
	name := ""
	if current >= 0 && current < len(names) {
		name = names[current]
	}
	return active.Render("["+name+"]") + dim.Render(fmt.Sprintf(" %d of %d", current+1, len(names)))
}
