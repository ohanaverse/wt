package modeleditor

import (
	"strings"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/lipgloss"
	"github.com/ohanaverse/wt/internal/editorkit"
	"github.com/ohanaverse/wt/internal/themes"
	"github.com/ohanaverse/wt/internal/tuilayout"
)

// dim is the style of a screen's secondary lines: details and key hints.
func (m *model) dim() lipgloss.Style {
	return lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenDim))
}

// tableFrame is one layout of a table screen: the tab bar, the status, the
// head lines, the table, the detail, a warning and the key hint line, each
// left out when empty. spaced puts blank lines round the status. status, head
// and warn are already wrapped and hint already fitted.
func (m *model) tableFrame(tab Tab, spaced bool, status, head string, detail []string, warn, hint string) tuilayout.ListFrame {
	dim := m.dim()
	return func(listView string) string {
		gap := "\n"
		if spaced {
			gap = "\n\n"
		}
		out := m.tabBar(tab) + gap
		if status != "" {
			out += status + gap
		}
		if head != "" {
			out += head + "\n"
		}
		out += listView
		if len(detail) > 0 {
			out += "\n" + dim.Render(strings.Join(detail, "\n"))
		}
		if warn != "" {
			out += "\n" + dim.Render(warn)
		}
		if hint != "" {
			out += "\n" + dim.Render(hint)
		}
		return out
	}
}

// roomyFrames are those of frames that leave the table at least least lines
// (every one before a height is known): a screen's fuller layouts are used
// only where they do not squeeze the table.
func (m *model) roomyFrames(least int, frames ...tuilayout.ListFrame) []tuilayout.ListFrame {
	var out []tuilayout.ListFrame
	for _, f := range frames {
		// An empty list view still occupies one line, hence the -1.
		if m.height <= 0 || m.height-(lipgloss.Height(f(""))-1) >= least {
			out = append(out, f)
		}
	}
	return out
}

// drawTable draws a table screen in the first of frames that fits. A status
// so long that even the sparest frame is taller than the terminal (a refusal
// that ends with the registry's path, at 40x12) has the screen to itself,
// under the tab bar and over the hints, until the next key takes it down:
// Bubble Tea would drop the view's top lines, the tab bar and the start of the
// very status that has to be read. A status too tall even for that loses lines
// from its middle, behind a marker that counts them, never the hints or its
// end, which is the path of the file to fix (tuilayout.MessageAlone).
func (m *model) drawTable(tab Tab, l *list.Model, frames []tuilayout.ListFrame, status string, hints []string) string {
	view := tuilayout.DrawnFrame(l, m.height, frames...)(l.View())
	if status == "" || lipgloss.Height(view) <= m.height {
		return view
	}
	return tuilayout.MessageAlone(m.tabBar(tab), status, editorkit.FitHints(m.width, hints), m.width, m.height, m.dim())
}
