package tui

import (
	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/themes"
)

// pickModel is a minimal standalone Bubble Tea program that shows the same
// selector table buildTable produces for the main TUI's agent flow, for
// callers (e.g. wt smoke) that need a one-off model pick without the full
// worktree->agent->model->launch state machine. Unlike that flow, the
// list here is never scoped to a single agent, and undiscovered models are
// hidden (wt smoke only shows the models it passes in).
type pickModel struct {
	list     list.Model
	selected config.Model
	canceled bool
	quitting bool
	// scoresNote is the catalog's scores problem ("scores: no scores file",
	// scoresNote), "" when the scores are fine: one line under the list, the
	// same whatever row is highlighted, so a user of wt start or wt smoke
	// learns why the TIER column is dashes (Ruling P5). This picker has no
	// mode line of its own; the note is also on every item, as the launcher's
	// mode line reads it (remoteModeLine).
	scoresNote string
	// notice is a one-line message under the list, set when Enter hits a
	// blocked row and cleared on the next key.
	notice string
	// width and height are the terminal's: the list is sized to what the
	// picker's frame leaves of them after every message (fit), and the frame
	// clips the notice to the width.
	width, height int
}

// frame is the picker's layout (layout.go): the list, the scores note under it
// when the catalog's scores have a problem, and the notice when there is one.
// View renders through it and fit measures it, so a line added here is counted
// in the list's height; one added to View instead would push the table's
// header off the top of the screen.
func (m pickModel) frame() listFrame {
	return func(listView string) string {
		if m.scoresNote != "" {
			listView += "\n" + clip(m.scoresNote, m.width)
		}
		if m.notice != "" {
			listView += "\n" + clip(m.notice, m.width)
		}
		return listView
	}
}

// fit sizes the list to the room the frame leaves, as the agent flow's fitLists
// does for its screens. Before the terminal has reported a usable size the list
// keeps the size it was built with: bubbles is never given a zero width.
func (m *pickModel) fit() {
	if m.width <= 0 || m.height <= 0 {
		return
	}
	fitTo(&m.list, m.width, m.height, m.frame())
}

// newPickModel builds the picker's list from rows (the model server's catalog
// rows, as it sent them) via the same buildTable the agent flow uses, so each
// row's state, action, price and score are the server's. The agent argument
// is "" since this list isn't scoped to one agent. scores is the catalog's
// scores status (Ruling P5): a problem is the note under the list and the
// last rung of every item's mode line (scoresNote).
// The rows may include start-able and blocked rows; blocked rows are shown
// (with their reason) but Enter on them does not select.
func newPickModel(rows []modelapi.Row, scores modelapi.ScoresInfo, theme themes.Theme) pickModel {
	tbl := buildTable(tableInput{agent: "", rows: rows, usage: newUsageStore()}, "")
	items := tbl.items
	note := scoresNote(scores)
	for _, it := range items {
		it.scoresNote = note
	}
	delegate := themes.ListDelegate(theme)
	delegate.ShowDescription = false
	delegate.SetSpacing(0)
	listItems := make([]list.Item, len(items))
	for i, it := range items {
		listItems[i] = it
	}
	// 80x24 matches the common default terminal size other picker fixtures
	// in this package use; the real program resizes via the WindowSizeMsg
	// bubbletea sends immediately on start.
	l := list.New(listItems, delegate, 80, 24)
	l.Title = tbl.header
	styleTableTitle(&l, theme)
	l.SetShowStatusBar(false)
	l.InfiniteScrolling = true // the cursor wraps at either edge (spec §6)
	return pickModel{list: l, scoresNote: note}
}

func (m pickModel) Init() tea.Cmd { return nil }

// Update mirrors app.go's phaseModel key handling: 'q' cancels only when the
// list isn't in filter mode (letting it type into the query otherwise, per
// TestQDoesNotQuitWhileFilteringModelList's fix for the main TUI), Esc and
// Ctrl+C always cancel, and Enter selects the highlighted row unless it's
// committing a filter query instead.
//
// The list is fitted after every message, not only a resize: the notice
// appearing or being cleared and `?` expanding the help each change the room
// the list has, and a list sized one message late is a header pushed off the
// screen (see fitLists).
func (m pickModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.update(msg)
	next.fit()
	return next, cmd
}

func (m pickModel) update(msg tea.Msg) (pickModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case tea.KeyMsg:
		m.notice = ""
		switch msg.String() {
		case "ctrl+c", "esc":
			m.canceled = true
			m.quitting = true
			return m, tea.Quit
		case "q":
			if m.list.FilterState() != list.Filtering {
				m.canceled = true
				m.quitting = true
				return m, tea.Quit
			}
		case "enter":
			if m.list.FilterState() != list.Filtering {
				if it, ok := m.list.SelectedItem().(*modelItem); ok {
					if it.blocked != "" {
						m.notice = it.blocked
						return m, nil
					}
					m.selected = it.model
					m.quitting = true
					return m, tea.Quit
				}
			}
		}
	}
	var cmd tea.Cmd
	m.list, cmd = m.list.Update(msg)
	return m, cmd
}

func (m pickModel) View() string {
	if m.quitting {
		return ""
	}
	return m.frame()(m.list.View())
}

// PickStartModel runs a standalone Bubble Tea program showing the selector
// table — the same columns the wt agent flow's model picker uses — and
// returns the user's selection (catalog.ToModel of the chosen row). ok is
// false when the user canceled (Esc/q/Ctrl+C) rather than selecting a model.
// Unlike the agent flow's picker, rows are never filtered down to one agent's
// eligible set; callers scoped to "any agent that can run this model" (e.g.
// wt smoke) pass their own unfiltered union list. rows are the model server's
// catalog rows as it sent them, so what each row does is the server's: a
// running local model reads "run", a row the server blocks is shown with its
// reason but is not selectable, an alias sorts in the alias band, and the
// price is the server's stated one. scores is the catalog's scores status,
// handed over with the rows so a problem is said under the list (Ruling P5).
//
// It is for callers that do not launch an agent from the pick: `wt start`
// (starting is not launching) and `wt smoke` (its candidates were already
// judged per agent by the model server).
func PickStartModel(rows []modelapi.Row, scores modelapi.ScoresInfo, theme themes.Theme) (config.Model, bool, error) {
	return runPick(newPickModel(rows, scores, theme))
}

func runPick(m pickModel) (config.Model, bool, error) {
	p := tea.NewProgram(m, tea.WithAltScreen())
	final, err := p.Run()
	if err != nil {
		return config.Model{}, false, err
	}
	fm := final.(pickModel)
	return fm.selected, !fm.canceled, nil
}
