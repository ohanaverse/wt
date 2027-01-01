package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/ohanaverse/wt/internal/cleanup"
	"github.com/ohanaverse/wt/internal/rescue"
	"github.com/ohanaverse/wt/internal/rootmove"
	"github.com/ohanaverse/wt/internal/themes"
)

// hintSep joins the hints of a footer line.
const hintSep = " · "

// fitHints lays hints out for a terminal width: the long forms on one line
// when they fit; else the long forms on two lines; else the short forms on
// two lines. A hint is shortened before any is dropped; only a terminal too
// narrow for even the short forms on two lines loses the tail, and each line
// is cut at the edge. A width that is not positive gives the long forms on
// one line.
func fitHints(hints []keyHint, width int) string {
	long := make([]string, len(hints))
	short := make([]string, len(hints))
	for i, h := range hints {
		long[i], short[i] = h.long, h.short
	}
	if width <= 0 {
		return strings.Join(long, hintSep)
	}
	// One line first, the long wording before the short. Then two lines, if
	// two lines must be: also long before short, and balanced, so a wrapped
	// footer does not leave one key alone under the rest.
	if lines := packHints(long, width); len(lines) <= 1 {
		return strings.Join(lines, "\n")
	}
	if two, ok := balanceHints(long, width); ok {
		return two
	}
	if lines := packHints(short, width); len(lines) <= 1 {
		return strings.Join(lines, "\n")
	}
	if two, ok := balanceHints(short, width); ok {
		return two
	}
	lines := packHints(short, width)
	return strings.Join(lines[:2], "\n")
}

// balanceHints splits forms into two lines, each no wider than width, as even
// as the split allows: the footer's last line is read as a whole, and one
// dangling key under a full line reads as a stray. ok is false when no split
// puts both halves on one line each.
func balanceHints(forms []string, width int) (string, bool) {
	best, bestDiff := "", 0
	for k := 1; k < len(forms); k++ {
		a, b := strings.Join(forms[:k], hintSep), strings.Join(forms[k:], hintSep)
		wa, wb := lipgloss.Width(a), lipgloss.Width(b)
		if wa > width || wb > width {
			continue
		}
		diff := wa - wb
		if diff < 0 {
			diff = -diff
		}
		if best == "" || diff < bestDiff {
			best, bestDiff = a+"\n"+b, diff
		}
	}
	return best, best != ""
}

// packHints fills lines greedily with forms, each line no wider than width
// unless one form alone is wider (the caller clips that one).
func packHints(forms []string, width int) []string {
	var lines []string
	cur := ""
	for _, f := range forms {
		switch {
		case cur == "":
			cur = f
		case lipgloss.Width(cur+hintSep+f) <= width:
			cur += hintSep + f
		default:
			lines = append(lines, cur)
			cur = f
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}

// footer is the screen's key legend for the highlighted row, dim, one or two
// lines no wider than the terminal; "" when there is nothing to show.
func (m *cleanupListModel) footer() string {
	hints := m.rowKeys()
	if len(hints) == 0 {
		return ""
	}
	dim := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenDim))
	lines := strings.Split(fitHints(hints, m.width), "\n")
	for i, line := range lines {
		lines[i] = dim.Render(clip(line, m.width))
	}
	return strings.Join(lines, "\n")
}

// rowOffers are the row actions that would start on a row now.
type rowOffers struct{ remove, origin, rescue, restore bool }

// offered reads the predicates the row-key handlers read (cleanupLocked,
// originTarget, rescue.Offered, rootmove.Offered, the wired RemoveFuncs, the
// fill in flight), for the footer and the detail screen's action list.
func (m cleanupListModel) offered(row cleanup.Row) rowOffers {
	// No removal while the fill is in flight: the removal funcs are built
	// from the filled snapshot only, so the keys are absent exactly when
	// their handlers would refuse (nil-RemoveFuncs rule).
	filling := m.filling()
	canRemove := !filling && m.rm.Off == "" && m.rm.Preview != nil
	target, has := m.originTarget(row)
	rescuable, _ := rescue.Offered(row)
	restorable, _ := rootmove.Offered(row)
	return rowOffers{
		remove:  canRemove && !cleanupLocked(row),
		origin:  canRemove && has && !cleanupLocked(target),
		rescue:  rescuable && !filling && m.rm.Rescue != nil,
		restore: restorable && !filling && m.rm.RestoreRoot != nil,
	}
}

// keyHint is one entry of the worktree screens' footer: the key as the
// handlers see it, the wording shown when there is room (long) and the
// shorter wording for a narrow terminal (short).
type keyHint struct{ key, long, short string }

// rowKeys are the keys that work on the highlighted row right now, in display
// order: movement, the screen's own keys, the row keys, then F and q. It
// reads the same predicates the handlers read (offered, cleanupLocked), so a
// key is listed exactly when its handler would not refuse it; TestRowKeysMatchTheHandlers
// holds the two together. The `/` input, while open, owns every printable
// key, so it shows only what it answers to; a query kept with the input
// closed lists esc, which clears it then and no other time (with no query,
// esc falls through to the quit binding). The long form of d follows
// startRowAction's seeding: `d +branch` on a worktree row, `d remove`
// elsewhere, where the branch is the row itself.
func (m *cleanupListModel) rowKeys() []keyHint {
	if m.empty() {
		return nil
	}
	move := keyHint{"↑/↓", "↑/↓ move", "↑/↓"}
	if m.filtering {
		return []keyHint{
			move,
			{"enter", "enter keep filter", "enter"},
			{"esc", "esc clear filter", "esc"},
			{"ctrl+c", "ctrl+c quit", "ctrl+c"},
		}
	}
	out := []keyHint{move}
	it := m.items[m.cursor]
	filling := m.filling()
	onRow := !m.hidden(m.cursor)
	if m.launch() {
		if onRow && (it.newWorktree || !it.row.Bare) {
			out = append(out, keyHint{"enter", "enter launch", "enter"})
		}
		out = append(out, keyHint{"n", "n new worktree", "n new"}, keyHint{"/", "/ filter", "/"})
		if m.filter != "" {
			out = append(out, keyHint{"esc", "esc clear filter", "esc"})
		}
	} else {
		if onRow && !it.locked {
			out = append(out, keyHint{"space", "space tick", "space"})
		}
		out = append(out, keyHint{"a", "a proven", "a"})
		if !filling {
			out = append(out, keyHint{"enter", "enter remove ticked", "enter"})
		}
	}
	if row, ok := m.selectedRow(); ok {
		// `i` opens the detail screen on every row, the root and a remote row
		// included, the fill in flight too: it only reads (an action it lists
		// is still refused while the fill has not landed).
		out = append(out, keyHint{"i", "i details", "i"})
		offers := m.offered(row)
		if offers.remove {
			// The branch toggle is seeded only for a worktree row
			// (startRowAction), so `d +branch` is its long form; elsewhere d
			// is x, the branch being the row itself.
			dLong := "d remove"
			if it.row.Kind == cleanup.KindWorktree {
				dLong = "d +branch"
			}
			out = append(out, keyHint{"x", "x remove", "x"}, keyHint{"d", dLong, "d"})
		}
		if offers.origin {
			out = append(out, keyHint{"o", "o delete origin", "o"})
		}
		if offers.rescue {
			out = append(out, keyHint{"r", "r rescue", "r"})
		}
		if offers.restore {
			out = append(out, keyHint{"R", "R restore root", "R restore"})
		}
	}
	fetch := "F refresh"
	if m.launch() {
		fetch = "F fetch"
	}
	return append(out, keyHint{"F", fetch, "F"}, keyHint{"q", "q quit", "q"})
}
