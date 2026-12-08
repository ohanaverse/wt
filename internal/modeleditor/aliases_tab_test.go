package modeleditor

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modeladmin"
	"github.com/ohanaverse/local-ai-setup/wt/internal/scores"
)

// aliasTabRegistry is tabRegistry plus a native provider and model, three
// openrouter models (a 262144 window, a 131072 one, none) and two aliases.
const aliasTabRegistry = tabRegistry + `
[[providers]]
id = "claude"
name = "Claude"
location = "cloud"

[providers.auth]
type = "native"

[[providers]]
id = "mtplx"
name = "MTPLX"
location = "local"

[providers.auth]
type = "none"

[[models]]
id = "mtplx/m1"
family = "f"
provider_id = "mtplx"
model_name = "m1"
tags = []

[[models]]
id = "mtplx/m2"
family = "f"
provider_id = "mtplx"
model_name = "m2"
tags = []

[[models]]
id = "claude/native-one"
family = "sonnet"
provider_id = "claude"
model_name = "native-one"
tags = []

[[models]]
id = "openrouter/big"
family = "f"
provider_id = "openrouter"
model_name = "org/big"
tags = []
context_window = 262144

[[models]]
id = "openrouter/small"
family = "f"
provider_id = "openrouter"
model_name = "org/small"
tags = []
context_window = 131072

[[models]]
id = "openrouter/unknown"
family = "f"
provider_id = "openrouter"
model_name = "org/unknown"
tags = []

[[aliases]]
id = "alias/main"
targets = [
    { model = "openrouter/big", order = 1 },
]

[[aliases]]
id = "alias/pair"
targets = [
    { model = "openrouter/big", order = 1 },
    { model = "openrouter/small", order = 2 },
]
`

// aliasMachine is the Aliases tab's throwaway machine: canned routes and
// sessions, and a count of the reads.
type aliasMachine struct {
	routed    map[string]bool
	routeWarn string
	sessions  map[string]int
	sessErr   error
	reads     int
	// joiner, scoresNote and now are what the Scores and Now deps answer;
	// scoreReads counts the Scores calls.
	joiner     scores.Joiner
	scoresNote string
	now        time.Time
	scoreReads int
}

func (am *aliasMachine) deps() AliasDeps {
	return AliasDeps{
		Routed: func(context.Context, *config.Config) (map[string]bool, string) {
			am.reads++
			return am.routed, am.routeWarn
		},
		Sessions: func(context.Context) (map[string]int, error) { return am.sessions, am.sessErr },
		Scores: func(context.Context) (scores.Joiner, string) {
			am.scoreReads++
			return am.joiner, am.scoresNote
		},
		Now: func() time.Time { return am.now },
	}
}

// aliasEditor is the editor in a terminal of the given size, opened on the
// Aliases tab with its first read delivered.
func aliasEditor(t *testing.T, tm *tabMachine, am *aliasMachine, width, height int) *model {
	t.Helper()
	cfg, _ := tm.deps().Load()
	m := newModel(testTheme(), cfg, nil)
	m.home = testUserHome
	m.opts = Options{StartTab: TabAliases, Models: tm.deps(), Aliases: am.deps()}
	m.tab = TabAliases
	m = send(t, m, tea.WindowSizeMsg{Width: width, Height: height})
	m = runCmd(t, m, m.Init())
	return m
}

func defaultAliasMachine() *aliasMachine {
	return &aliasMachine{routed: map[string]bool{"alias/main": true}, sessions: map[string]int{"alias/main": 2}}
}

// press delivers keys: a command is run only for the keys that start one
// (a typed character in a form or the targets prompt returns a cursor blink
// that sleeps).
func press(t *testing.T, m *model, ks ...string) *model {
	t.Helper()
	for _, k := range ks {
		inForm := m.tab == TabAliases && (m.aliases.phase == aliasesForm || m.aliases.phase == aliasesPrompt)
		if inForm && k != "ctrl+s" && k != "enter" {
			next, _ := m.Update(keyMsg(k))
			m = next.(*model)
			continue
		}
		if inForm && k == "enter" && m.aliases.phase == aliasesForm && m.aliases.form.cursor == afID {
			next, _ := m.Update(keyMsg(k))
			m = next.(*model)
			continue
		}
		m = send(t, m, keyMsg(k))
	}
	return m
}

// typeText types s into the focused form field.
func typeAlias(t *testing.T, m *model, s string) *model {
	t.Helper()
	for _, r := range s {
		next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = next.(*model)
	}
	return m
}

func selectAlias(t *testing.T, m *model, id string) *model {
	t.Helper()
	m = press(t, m, "up", "up", "up", "up", "up", "up")
	for i := 0; i < 10; i++ {
		if v, ok := m.selectedAlias(); ok && v.ID == id {
			return m
		}
		m = press(t, m, "down")
	}
	t.Fatalf("alias %s not in the table:\n%s", id, m.View())
	return m
}

// TestAliasesTabListsTheAliasesWithTheirColumns pins the table: ALIAS,
// CTX, TARGETS, ROUTED and SESSIONS, with routed yes/no and the sessions
// count, "?" for routes not read and "-" for no server.
func TestAliasesTabListsTheAliasesWithTheirColumns(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 100, 24)
	view := ansi.Strip(m.View())
	for _, want := range []string{"[Aliases]", "ALIAS", "TARGETS", "CTX", "ROUTED", "SESSIONS", "alias/main", "1:openrouter/big", "alias/pair", "1:openrouter/big,2:openrouter/small", "262k", "131k"} {
		if !strings.Contains(view, want) {
			t.Errorf("the table lacks %q:\n%s", want, view)
		}
	}
	// CTX is the second column, ahead of the long TARGETS text, and no
	// cell is the digit string.
	if h := strings.Index(view, "ALIAS"); !(h >= 0 && strings.Index(view, "CTX") > h && strings.Index(view, "CTX") < strings.Index(view, "TARGETS")) {
		t.Errorf("CTX should come between ALIAS and TARGETS:\n%s", view)
	}
	if strings.Contains(view, "262144") || strings.Contains(view, "131072") {
		t.Errorf("a table cell is abbreviated, never the digits:\n%s", view)
	}
	line := func(id string) string {
		for _, l := range strings.Split(view, "\n") {
			if strings.Contains(l, id) && strings.Contains(l, "1:") {
				return l
			}
		}
		return ""
	}
	if got := strings.Fields(line("alias/main")); got[len(got)-2] != "yes" || got[len(got)-1] != "2" {
		t.Errorf("alias/main row = %v, want routed yes and 2 sessions", got)
	}
	if got := strings.Fields(line("alias/pair")); got[len(got)-2] != "no" || got[len(got)-1] != "0" {
		t.Errorf("alias/pair row = %v, want routed no and 0 sessions", got)
	}
	// Unknown routes and no server read as ? and -.
	m = aliasEditor(t, tm, &aliasMachine{routeWarn: "routes not read (down)"}, 100, 24)
	view = ansi.Strip(m.View())
	if got := strings.Fields(line("alias/main")); got[len(got)-2] != "?" || got[len(got)-1] != "-" {
		t.Errorf("unread row = %v:\n%s", got, view)
	}
	if !strings.Contains(view, "routes not read (down)") {
		t.Errorf("the routes warning should be the footer:\n%s", view)
	}
}

// TestAliasesTabFitsTheTerminal checks the table, the form, an error and the
// prompts at 80x24 and 40x12 (and two more): nothing taller or wider than the
// terminal, the three columns that are never dropped always there, the
// dropped ones in order.
func TestAliasesTabFitsTheTerminal(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	for _, sz := range [][2]int{{80, 24}, {40, 12}, {60, 16}, {120, 40}} {
		w, h := sz[0], sz[1]
		m := aliasEditor(t, tm, defaultAliasMachine(), w, h)
		assertFits(t, "table", m.View(), w, h)
		view := ansi.Strip(m.View())
		for _, col := range []string{"ALIAS", "TARGETS", "CTX"} {
			if !strings.Contains(view, col) {
				t.Errorf("%dx%d: %s is never dropped:\n%s", w, h, col, view)
			}
		}
		if w == 40 && (strings.Contains(view, "SESSIONS") || strings.Contains(view, "ROUTED")) {
			t.Errorf("40x12 should have dropped SESSIONS and ROUTED:\n%s", view)
		}
		if w == 80 && !strings.Contains(view, "SESSIONS") {
			t.Errorf("80x24 should keep every column:\n%s", view)
		}
		m = selectAlias(t, m, "alias/pair")
		assertFits(t, "table, pair selected", m.View(), w, h)
		// The form, with an error on it.
		m = press(t, m, "n")
		assertFits(t, "add form", m.View(), w, h)
		m = press(t, m, "enter")
		m = typeAlias(t, m, "openrouter/nope, openrouter/big:0, claude/native-one, "+strings.Repeat("x", 60))
		m = press(t, m, "ctrl+s")
		assertFits(t, "form with an error", m.View(), w, h)
		m = press(t, m, "esc")
		// The prompts.
		m = selectAlias(t, m, "alias/main")
		m = press(t, m, "enter", "ctrl+u")
		m = typeAlias(t, m, "openrouter/small")
		m = press(t, m, "ctrl+s")
		if m.aliases.phase != aliasesConfirm {
			t.Fatalf("%dx%d: want the shrink question, view:\n%s", w, h, m.View())
		}
		assertFits(t, "shrink question", m.View(), w, h)
		m = press(t, m, "n", "esc")
		m = selectAlias(t, m, "alias/pair")
		m = press(t, m, "d")
		assertFits(t, "remove prompt", m.View(), w, h)
	}
}

// TestAliasesTabShowsWhyAnAliasIsUnusable verifies the detail block under the
// table gives the whole targets and config.AliasFault's text for an alias the
// registry cannot use.
func TestAliasesTabShowsWhyAnAliasIsUnusable(t *testing.T) {
	reg := aliasTabRegistry + "\n[[aliases]]\nid = \"alias/bad\"\ntargets = [\n    { model = \"claude/native-one\", order = 1 },\n]\n"
	tm := newTabMachine(t, reg)
	m := aliasEditor(t, tm, defaultAliasMachine(), 80, 24)
	m = selectAlias(t, m, "alias/bad")
	view := flatView(m.View())
	for _, want := range []string{"unusable:", "is a native model", "1:claude/native-one"} {
		if !strings.Contains(view, want) {
			t.Errorf("the detail lacks %q:\n%s", want, m.View())
		}
	}
}

// TestAliasesTabEmptyRegistry says how to add the first alias.
func TestAliasesTabEmptyRegistry(t *testing.T) {
	tm := newTabMachine(t, tabRegistry)
	for _, w := range []int{80, 40} {
		m := aliasEditor(t, tm, defaultAliasMachine(), w, 12)
		assertFits(t, "empty", m.View(), w, 12)
		if !strings.Contains(m.View(), "no aliases: n adds one") {
			t.Errorf("empty table should say how to add:\n%s", m.View())
		}
	}
}

// TestAliasesTabAddWritesTheAlias adds an alias with the prefix left out and
// checks the registry, the routes-pending note and Result.RegistryChanged.
func TestAliasesTabAddWritesTheAlias(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 80, 24)
	m = press(t, m, "n")
	m = typeAlias(t, m, "fresh")
	m = press(t, m, "enter")
	m = typeAlias(t, m, "openrouter/small, openrouter/big:5")
	m = press(t, m, "enter")
	if !m.registryChanged || m.aliases.phase != aliasesList {
		t.Fatalf("registryChanged = %v, phase = %d, view:\n%s", m.registryChanged, m.aliases.phase, m.View())
	}
	text := tm.text(t)
	if !strings.Contains(text, `id = "alias/fresh"`) || !strings.Contains(text, `{ model = "openrouter/small" }`) || !strings.Contains(text, `{ model = "openrouter/big", order = 5 }`) {
		t.Errorf("registry lacks the new alias:\n%s", text)
	}
	view := m.View()
	if !strings.Contains(view, "alias/fresh") || !strings.Contains(view, "set alias/fresh") || !strings.Contains(view, routesPending) {
		t.Errorf("the table should show the new alias, the status and the pending note:\n%s", view)
	}
}

// TestAliasesTabEditTargets edits alias/pair down to one target (a bigger
// window, so no question) and checks the form was prefilled from the config.
func TestAliasesTabEditTargets(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 80, 24)
	m = selectAlias(t, m, "alias/pair")
	m = press(t, m, "enter")
	if got := m.aliases.form.text[afTargets].Value(); got != "openrouter/big:1, openrouter/small:2" {
		t.Fatalf("prefill = %q", got)
	}
	m = press(t, m, "ctrl+u")
	m = typeAlias(t, m, "openrouter/big:1")
	m = press(t, m, "ctrl+s")
	if m.aliases.phase != aliasesList || !m.registryChanged {
		t.Fatalf("an enlarging edit should write at once; view:\n%s", m.View())
	}
	text := tm.text(t)
	i := strings.Index(text, `id = "alias/pair"`)
	if i < 0 || strings.Contains(text[i:], "openrouter/small") {
		t.Errorf("alias/pair should hold one target now:\n%s", text[max(i, 0):])
	}
}

// TestAliasesTabRefusesWhatTheCommandRefuses pins the live validation: the
// same refusals as `wt-model alias set`, shown on the form, nothing written.
func TestAliasesTabRefusesWhatTheCommandRefuses(t *testing.T) {
	for name, tc := range map[string]struct{ targets, want string }{
		"an alias":       {"alias/main", "an alias cannot target an alias"},
		"a native model": {"claude/native-one", "is a native model"},
		"two exclusive":  {"mtplx/m1, mtplx/m2", "both served by the mtplx family"},
		"an unknown":     {"openrouter/nope", "names no model"},
		"a bad order":    {"openrouter/big:0", "order must be a whole number from 1"},
		"twice":          {"openrouter/big, openrouter/big:2", "more than once"},
		"nothing":        {" , ", "no targets"},
	} {
		tm := newTabMachine(t, aliasTabRegistry)
		m := aliasEditor(t, tm, defaultAliasMachine(), 80, 24)
		m = press(t, m, "n")
		m = typeAlias(t, m, "newone")
		m = press(t, m, "enter")
		m = typeAlias(t, m, tc.targets)
		m = press(t, m, "ctrl+s")
		if m.aliases.phase != aliasesForm || m.registryChanged || tm.text(t) != aliasTabRegistry {
			t.Errorf("%s: the form should stay open with nothing written", name)
		}
		if err := m.aliases.form.err; !strings.Contains(err, tc.want) || strings.Contains(err, "--target") {
			t.Errorf("%s: error = %q, want %q (and no flag name)", name, err, tc.want)
		}
		if view := flatView(m.View()); !strings.Contains(view, flatView(tc.want)) {
			t.Errorf("%s: the error should be on the form:\n%s", name, m.View())
		}
	}
	// An id that exists, and an empty id.
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 80, 24)
	m = press(t, m, "n", "ctrl+s")
	if !strings.Contains(m.aliases.form.err, "needs an id") {
		t.Errorf("empty id: %q", m.aliases.form.err)
	}
	m = typeAlias(t, m, "alias/main")
	m = press(t, m, "enter")
	m = typeAlias(t, m, "openrouter/big")
	m = press(t, m, "ctrl+s")
	if !strings.Contains(m.aliases.form.err, "already an alias") {
		t.Errorf("existing id: %q", m.aliases.form.err)
	}
}

// TestAliasesTabShrinkAsksFirst pins decision 7 in the tab: a save that makes
// the window smaller asks in the command's own sentence, anything but y goes
// back to the form with nothing written, y writes.
func TestAliasesTabShrinkAsksFirst(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = selectAlias(t, m, "alias/main")
	m = press(t, m, "enter", "ctrl+u")
	m = typeAlias(t, m, "openrouter/small")
	m = press(t, m, "ctrl+s")
	want := "alias/main's context window would go from 262,144 to 131,072 tokens; 2 client session(s) use it and keep the window they launched with. Set it anyway? [y/N]"
	if m.aliases.phase != aliasesConfirm || !strings.Contains(flatView(m.View()), flatView(want)) {
		t.Fatalf("want the question %q, view:\n%s", want, m.View())
	}
	m = press(t, m, "n")
	if m.aliases.phase != aliasesForm || tm.text(t) != aliasTabRegistry || m.registryChanged {
		t.Fatalf("n must go back to the form and write nothing")
	}
	m = press(t, m, "ctrl+s")
	if m.aliases.phase != aliasesConfirm {
		t.Fatalf("ctrl+s should ask again; phase = %d", m.aliases.phase)
	}
	m = press(t, m, "enter")
	if m.aliases.phase != aliasesForm || tm.text(t) != aliasTabRegistry {
		t.Fatal("a key other than y must go back to the form and write nothing")
	}
	m = press(t, m, "ctrl+s", "y")
	if !m.registryChanged || !strings.Contains(tm.text(t), `{ model = "openrouter/small" }`) {
		t.Errorf("y should write; registry:\n%s", tm.text(t))
	}
	// A target with no stated window reads the 262144 default, which is larger
	// than the 131072 the alias now has: no shrink, so no question.
	m = selectAlias(t, m, "alias/main")
	m = press(t, m, "enter", "ctrl+u")
	m = typeAlias(t, m, "openrouter/unknown")
	m = press(t, m, "ctrl+s")
	if m.aliases.phase == aliasesConfirm || !strings.Contains(tm.text(t), `{ model = "openrouter/unknown" }`) {
		t.Errorf("a window that rises to the default should write without asking; registry:\n%s", tm.text(t))
	}
	// Sessions that cannot be read add nothing about them.
	am := defaultAliasMachine()
	am.sessErr = errors.New("serve.json unreadable")
	m = aliasEditor(t, newTabMachine(t, aliasTabRegistry), am, 120, 24)
	m = selectAlias(t, m, "alias/main")
	m = press(t, m, "enter", "ctrl+u")
	m = typeAlias(t, m, "openrouter/small")
	m = press(t, m, "ctrl+s")
	if v := flatView(m.View()); !strings.Contains(v, "131,072 tokens. Set it anyway?") {
		t.Errorf("unread sessions: %s", v)
	}
}

// TestAliasesTabNoChange verifies a save that changes nothing says so and
// writes nothing.
func TestAliasesTabNoChange(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 80, 24)
	m = press(t, m, "enter", "ctrl+s")
	if m.registryChanged || m.aliases.phase != aliasesList || !strings.Contains(m.View(), "no change: alias/main") || tm.text(t) != aliasTabRegistry {
		t.Errorf("want no change; view:\n%s", m.View())
	}
}

// TestAliasesTabRemove walks the remove prompt: the question, no, then yes.
func TestAliasesTabRemove(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 80, 24)
	m = selectAlias(t, m, "alias/pair")
	m = press(t, m, "d")
	if v := flatView(m.View()); !strings.Contains(v, "Remove alias/pair from the registry? Its LiteLLM routes go with it. [y/N]") {
		t.Fatalf("remove prompt:\n%s", m.View())
	}
	m = press(t, m, "n")
	if m.aliases.phase != aliasesList || tm.text(t) != aliasTabRegistry {
		t.Fatal("n must go back with nothing removed")
	}
	m = press(t, m, "d", "y")
	if !m.registryChanged || strings.Contains(tm.text(t), "alias/pair") || !strings.Contains(m.View(), "removed alias/pair") || strings.Contains(m.View(), "alias/pair  ") {
		t.Errorf("alias/pair should be gone:\n%s\n%s", m.View(), tm.text(t))
	}
	if !strings.Contains(m.View(), routesPending) {
		t.Errorf("the pending note:\n%s", m.View())
	}
}

// TestAliasesTabRefusesToRemoveAnAliasInUse pins the guard: no prompt while a
// client session uses the alias or the sessions cannot be read; no session
// and no server removes.
func TestAliasesTabRefusesToRemoveAnAliasInUse(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = press(t, m, "d")
	if m.aliases.phase != aliasesList || !strings.Contains(flatView(m.View()), "not removed: alias/main is used by 2 client session(s); `wt-model alias rm --force-in-use` overrides") {
		t.Errorf("in use:\n%s", m.View())
	}
	am := defaultAliasMachine()
	am.sessErr = errors.New("boom")
	m = aliasEditor(t, tm, am, 120, 24)
	m = press(t, m, "d")
	if m.aliases.phase != aliasesList || !strings.Contains(flatView(m.View()), "client sessions could not be read") || !strings.Contains(m.View(), "SESSIONS") {
		t.Errorf("unreadable:\n%s", m.View())
	}
	// No server: nothing is in use, and the column says -.
	m = aliasEditor(t, tm, &aliasMachine{}, 120, 24)
	m = press(t, m, "d")
	if m.aliases.phase != aliasesRemove {
		t.Errorf("with no server running the prompt should open:\n%s", m.View())
	}
	if tm.text(t) != aliasTabRegistry {
		t.Error("nothing should have been written")
	}
}

// TestAliasesTabWriteFailures verifies a registry that changed since the read
// is refused by the write, on the form and as a status, and the table is read
// again.
func TestAliasesTabWriteFailures(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	am := defaultAliasMachine()
	m := aliasEditor(t, tm, am, 120, 24)
	m = press(t, m, "n")
	m = typeAlias(t, m, "late")
	m = press(t, m, "enter")
	m = typeAlias(t, m, "openrouter/small")
	// Another program removes the model between the read and the save.
	gone := strings.Replace(aliasTabRegistry, `id = "openrouter/small"`, `id = "openrouter/other"`, 1)
	gone = strings.Replace(gone, `{ model = "openrouter/small", order = 2 }`, `{ model = "openrouter/big", order = 2 }`, 1)
	writeFileT(t, tm.registry, gone)
	reads := am.reads
	m = press(t, m, "ctrl+s")
	if m.aliases.phase != aliasesForm || m.registryChanged || !strings.Contains(m.aliases.form.err, "not saved: ") || !strings.Contains(m.aliases.form.err, "names no model") {
		t.Fatalf("the write should be refused on the form: %q", m.aliases.form.err)
	}
	if am.reads != reads+1 {
		t.Errorf("a refused write should read again: reads %d -> %d", reads, am.reads)
	}
	// A removal of an alias another program already removed.
	m = press(t, m, "esc")
	m = selectAlias(t, m, "alias/pair")
	m = press(t, m, "d")
	writeFileT(t, tm.registry, strings.Replace(gone, `id = "alias/pair"`, `id = "alias/gone"`, 1))
	reads = am.reads
	m = press(t, m, "y")
	if m.registryChanged || !strings.Contains(flatView(m.View()), "not removed: ") || am.reads != reads+1 {
		t.Errorf("a refused removal should say so and read again (reads %d -> %d):\n%s", reads, am.reads, m.View())
	}
}

// TestAliasesTabQuitWaitsForTheWrite verifies a quit asked for while a write
// is out is held, and issued when the write has reported, with the change
// recorded for the caller (the route sync it owes).
func TestAliasesTabQuitWaitsForTheWrite(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, &aliasMachine{}, 80, 24)
	m = selectAlias(t, m, "alias/pair")
	m = press(t, m, "d")
	next, write := m.Update(keyMsg("y"))
	m = next.(*model)
	if write == nil || !m.aliases.writing {
		t.Fatal("y should start the write")
	}
	next, cmd := m.Update(keyMsg("q"))
	m = next.(*model)
	if cmd != nil || !m.quitPending || !strings.Contains(m.View(), "quitting when the registry write is done") {
		t.Fatalf("the quit should be held; view:\n%s", m.View())
	}
	next, cmd = m.Update(write())
	m = next.(*model)
	if !isQuit(cmd) || !m.registryChanged {
		t.Errorf("the quit should be issued once the write reported, with the change recorded (registryChanged = %v)", m.registryChanged)
	}

	// The same from the form, with ctrl+c.
	tm = newTabMachine(t, aliasTabRegistry)
	m = aliasEditor(t, tm, &aliasMachine{}, 80, 24)
	m = press(t, m, "n")
	m = typeAlias(t, m, "held")
	m = press(t, m, "enter")
	m = typeAlias(t, m, "openrouter/small")
	next, write = m.Update(keyMsg("enter"))
	m = next.(*model)
	if write == nil || !m.aliases.writing {
		t.Fatal("enter on the targets should start the write")
	}
	next, cmd = m.Update(keyMsg("ctrl+c"))
	m = next.(*model)
	if cmd != nil || !m.quitPending || !strings.Contains(m.View(), "saving, then quitting") {
		t.Fatalf("the quit should be held:\n%s", m.View())
	}
	next, cmd = m.Update(write())
	m = next.(*model)
	if !isQuit(cmd) || !m.registryChanged {
		t.Error("the held quit should be issued after the save")
	}
}

// TestAliasesTabRefreshReadsAgain pins r: one read per press, none while one is
// out.
func TestAliasesTabRefreshReadsAgain(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	am := defaultAliasMachine()
	m := aliasEditor(t, tm, am, 80, 24)
	if am.reads != 1 {
		t.Fatalf("reads after open = %d", am.reads)
	}
	m = press(t, m, "r")
	if am.reads != 2 {
		t.Errorf("reads after r = %d, want 2", am.reads)
	}
}

// TestAliasesTabIsTheSecondTab cycles Models, Aliases, Profiles, Slot
// profiles, Setup and round: the Aliases tab reads on its first visit only,
// and a registry change there makes the Models tab read again on its next
// visit.
func TestAliasesTabIsTheSecondTab(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	am := defaultAliasMachine()
	cfg, _ := tm.deps().Load()
	m := newModel(testTheme(), cfg, nil)
	m.home = testUserHome
	m.opts = Options{Models: tm.deps(), Aliases: am.deps(), Setup: (&setupMachine{}).deps()}
	m = send(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m = runCmd(t, m, m.Init())
	if am.reads != 0 || !strings.Contains(m.View(), "[Models]") {
		t.Fatalf("the Aliases tab must not read before its first visit (reads = %d)", am.reads)
	}
	m = keys(t, m, "tab")
	if m.tab != TabAliases || am.reads != 1 || !strings.Contains(m.View(), "[Aliases]") {
		t.Fatalf("tab = %d reads = %d", m.tab, am.reads)
	}
	m = keys(t, m, "tab", "tab", "tab")
	if m.tab != TabSetup {
		t.Fatalf("three more tabs should reach Setup (past Profiles and Slot profiles), tab = %d", m.tab)
	}
	m = keys(t, m, "tab")
	if m.tab != TabModels {
		t.Fatalf("the next tab should round to Models, tab = %d", m.tab)
	}
	m = keys(t, m, "tab")
	if m.tab != TabAliases || am.reads != 1 {
		t.Errorf("a second visit shows what is there: tab = %d reads = %d", m.tab, am.reads)
	}
	// StartTab opens on the tab and reads at once.
	am2 := defaultAliasMachine()
	m = aliasEditor(t, tm, am2, 80, 24)
	if am2.reads != 1 || !strings.Contains(m.View(), "alias/main") {
		t.Errorf("StartTab = TabAliases: reads = %d\n%s", am2.reads, m.View())
	}
}

// TestAliasesTabRefusesAStaleRedirectEdit says why enter does nothing on a
// redirect: the writer's own sentence.
func TestAliasesTabRefusesToEditARedirect(t *testing.T) {
	reg := strings.Replace(aliasTabRegistry, "[[aliases]]\nid = \"alias/pair\"", "[[aliases]]\nid = \"alias/old\"\nredirect_to = \"alias/main\"\n\n[[aliases]]\nid = \"alias/pair\"", 1)
	tm := newTabMachine(t, reg)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = selectAlias(t, m, "alias/old")
	if !strings.Contains(flatView(m.View()), "redirects to alias/main") {
		t.Errorf("the detail should say it is a redirect:\n%s", m.View())
	}
	m = press(t, m, "enter")
	if m.aliases.phase != aliasesList || !strings.Contains(flatView(m.View()), "is a redirect to") {
		t.Errorf("enter on a redirect should refuse:\n%s", m.View())
	}
}

// TestAliasesTabMarksADefaultWindow pins the CTX column's provenance
// marker, the same as `alias list`: a window resting on the default (a target
// stating none) reads `262k*`, while a derived or an overridden one has no
// marker. The tab goes through Update (its first read) before View, so the
// cells are the ones the real screen builds; a column that printed a guess as
// a stated window would mislead the operator who is about to set one.
func TestAliasesTabMarksADefaultWindow(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry+`
[[aliases]]
id = "alias/guess"
targets = [{ model = "openrouter/unknown" }]

[[aliases]]
id = "alias/own"
targets = [{ model = "openrouter/big" }]
context_window = 500000
`)
	m := aliasEditor(t, tm, defaultAliasMachine(), 100, 24)
	view := ansi.Strip(m.View())
	row := func(id string) string {
		for _, l := range strings.Split(view, "\n") {
			if strings.Contains(l, id) && strings.Contains(l, "1:") {
				return l
			}
		}
		return ""
	}
	if l := row("alias/guess"); !strings.Contains(l, "262k*") {
		t.Errorf("a default window is not marked:\n%s", view)
	}
	if l := row("alias/own"); !strings.Contains(l, "500k") || strings.Contains(l, "500k*") {
		t.Errorf("an override must read plain 500k: %q", l)
	}
	if l := row("alias/pair"); !strings.Contains(l, "131k") || strings.Contains(l, "131k*") {
		t.Errorf("a derived window must read plain: %q", l)
	}
}

// ownAliasRegistry is aliasTabRegistry plus alias/own, which targets the
// 262144-token model and overrides the window to 500000.
const ownAliasRegistry = aliasTabRegistry + `
[[aliases]]
id = "alias/own"
targets = [{ model = "openrouter/big" }]
context_window = 500000
`

// aliasRegistryRow is the registry text of one alias's table, from its id to
// the next [[aliases]] header (or the end).
func aliasRegistryRow(text, id string) string {
	i := strings.Index(text, `id = "`+id+`"`)
	if i < 0 {
		return ""
	}
	rest := text[i:]
	if j := strings.Index(rest[1:], "[[aliases]]"); j >= 0 {
		rest = rest[:j+1]
	}
	return rest
}

// openWindowForm opens the edit form of id and moves to the window field.
func openWindowForm(t *testing.T, m *model, id string) *model {
	t.Helper()
	m = selectAlias(t, m, id)
	m = press(t, m, "enter", "tab")
	if m.aliases.phase != aliasesForm || m.aliases.form.cursor != afWindow {
		t.Fatalf("want the window field focused; view:\n%s", m.View())
	}
	return m
}

// TestAliasFormWindowField pins the form's window field, through Update then
// View: a whole number sets the alias's own context_window, empty leaves the
// key as it is, 0 (or an emptied pre-filled field) clears it, non-numeric or
// out-of-range input is refused on the form in CheckAlias's own words with
// nothing written, a value above the alias's derived minimum is saved and the
// advice shown, a value below it is saved silently. Without it an operator
// could only set an alias's window with the command, and a typo would reach
// the registry.
func TestAliasFormWindowField(t *testing.T) {
	const refusal = "context window must be a whole number of tokens from 1; 0 clears it"
	t.Run("a number sets the window and above the minimum shows the note", func(t *testing.T) {
		tm := newTabMachine(t, aliasTabRegistry)
		m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
		m = openWindowForm(t, m, "alias/pair")
		view := flatView(m.View())
		for _, want := range []string{"Window", "empty keeps none, 0 clears"} {
			if !strings.Contains(view, want) {
				t.Errorf("the form lacks %q:\n%s", want, m.View())
			}
		}
		m = typeAlias(t, m, "500000")
		m = press(t, m, "ctrl+s")
		if m.aliases.phase != aliasesList || !m.registryChanged {
			t.Fatalf("a window above the minimum is advice, not a refusal; view:\n%s", m.View())
		}
		if row := aliasRegistryRow(tm.text(t), "alias/pair"); !strings.Contains(row, "context_window = 500000") {
			t.Errorf("the registry lacks the override:\n%s", row)
		}
		want := "alias/pair: 500,000 is above target openrouter/small at 131,072; a session may compact too late on it"
		if v := flatView(m.View()); !strings.Contains(v, "set alias/pair") || !strings.Contains(v, flatView(want)) {
			t.Errorf("the status should say set and carry the note %q:\n%s", want, m.View())
		}
	})
	t.Run("a number below the minimum is silent", func(t *testing.T) {
		tm := newTabMachine(t, aliasTabRegistry)
		m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
		m = press(t, m, "n")
		m = typeAlias(t, m, "fresh")
		m = press(t, m, "enter")
		m = typeAlias(t, m, "openrouter/small")
		m = press(t, m, "tab")
		m = typeAlias(t, m, "100000")
		m = press(t, m, "enter")
		if row := aliasRegistryRow(tm.text(t), "alias/fresh"); !strings.Contains(row, "context_window = 100000") {
			t.Fatalf("the registry lacks the override:\n%s\nview:\n%s", row, m.View())
		}
		if v := m.View(); strings.Contains(v, "above target") || strings.Contains(v, "compact too late") {
			t.Errorf("a window below the minimum must show no note:\n%s", v)
		}
	})
	t.Run("empty on a field that was empty writes no key, a pre-filled one survives a targets edit", func(t *testing.T) {
		tm := newTabMachine(t, aliasTabRegistry)
		m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
		m = openWindowForm(t, m, "alias/pair")
		m = press(t, m, "up", "ctrl+u")
		m = typeAlias(t, m, "openrouter/big:1")
		m = press(t, m, "ctrl+s")
		if !m.registryChanged || strings.Contains(aliasRegistryRow(tm.text(t), "alias/pair"), "context_window") {
			t.Errorf("an empty window must not write the key:\n%s", tm.text(t))
		}
		tm = newTabMachine(t, ownAliasRegistry)
		m = aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
		m = openWindowForm(t, m, "alias/own")
		if got := m.aliases.form.text[afWindow].Value(); got != "500000" {
			t.Fatalf("the window should be pre-filled with the override, got %q", got)
		}
		m = press(t, m, "up", "ctrl+u")
		m = typeAlias(t, m, "openrouter/big, openrouter/small")
		m = press(t, m, "ctrl+s")
		if row := aliasRegistryRow(tm.text(t), "alias/own"); !strings.Contains(row, "context_window = 500000") || !strings.Contains(row, "openrouter/small") {
			t.Errorf("an untouched pre-filled window must survive a targets edit:\n%s", row)
		}
	})
	t.Run("zero and an emptied pre-filled field clear the key", func(t *testing.T) {
		for name, typed := range map[string]string{"zero": "0", "emptied": ""} {
			tm := newTabMachine(t, ownAliasRegistry)
			m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
			m = openWindowForm(t, m, "alias/own")
			m = press(t, m, "ctrl+u")
			m = typeAlias(t, m, typed)
			m = press(t, m, "ctrl+s")
			// Dropping a 500000 override to the targets' 262144 is a shrink.
			if m.aliases.phase != aliasesConfirm {
				t.Fatalf("%s: clearing a larger override should ask; view:\n%s", name, m.View())
			}
			m = press(t, m, "y")
			if !m.registryChanged || strings.Contains(aliasRegistryRow(tm.text(t), "alias/own"), "context_window") {
				t.Errorf("%s: the key should be gone:\n%s", name, tm.text(t))
			}
		}
	})
	t.Run("a refused value writes nothing", func(t *testing.T) {
		for name, typed := range map[string]string{"text": "abc", "negative": "-5", "huge": "99999999999999999999", "over int32": "2147483648", "fraction": "1.5"} {
			tm := newTabMachine(t, aliasTabRegistry)
			m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
			m = openWindowForm(t, m, "alias/pair")
			m = typeAlias(t, m, typed)
			m = press(t, m, "ctrl+s")
			if m.aliases.phase != aliasesForm || m.registryChanged || tm.text(t) != aliasTabRegistry {
				t.Errorf("%s: the form should stay open with nothing written", name)
			}
			if err := m.aliases.form.err; !strings.Contains(err, refusal) {
				t.Errorf("%s: error = %q, want %q", name, err, refusal)
			}
			if v := flatView(m.View()); !strings.Contains(v, flatView(refusal)) {
				t.Errorf("%s: the refusal should be on the form:\n%s", name, m.View())
			}
		}
	})
	t.Run("a window alone is a change, the same window is none", func(t *testing.T) {
		tm := newTabMachine(t, aliasTabRegistry)
		m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
		m = openWindowForm(t, m, "alias/pair")
		m = typeAlias(t, m, "200000")
		m = press(t, m, "ctrl+s")
		if !m.registryChanged || !strings.Contains(tm.text(t), "context_window = 200000") {
			t.Fatalf("a window with the same targets must write:\n%s", m.View())
		}
		m = openWindowForm(t, m, "alias/pair")
		m = press(t, m, "ctrl+s")
		if v := m.View(); !strings.Contains(v, "no change: alias/pair") {
			t.Errorf("saving the form as it was pre-filled is no change:\n%s", v)
		}
	})
	t.Run("the shrink question carries the note", func(t *testing.T) {
		tm := newTabMachine(t, aliasTabRegistry+"\n[[aliases]]\nid = \"alias/own\"\ntargets = [{ model = \"openrouter/small\" }]\ncontext_window = 500000\n")
		m := aliasEditor(t, tm, defaultAliasMachine(), 140, 24)
		m = openWindowForm(t, m, "alias/own")
		m = press(t, m, "ctrl+u")
		m = typeAlias(t, m, "400000")
		m = press(t, m, "ctrl+s")
		if m.aliases.phase != aliasesConfirm {
			t.Fatalf("a smaller override should ask; view:\n%s", m.View())
		}
		if v := flatView(m.View()); !strings.Contains(v, "alias/own: 400,000 is above target openrouter/small at 131,072") || !strings.Contains(v, "Set it anyway?") {
			t.Errorf("the question should carry the note:\n%s", m.View())
		}
	})
}

// TestAliasFormNamesTheFieldNotTheFlag pins the tab's wording for an alias
// whose stored context_window is malformed: the command's refusal says to pass
// --context-window, a flag the tab has not got, so the form says to set the
// window field. Saving the untouched form must reach that refusal (not "no
// change"), since the alias stays frozen until a window is named.
func TestAliasFormNamesTheFieldNotTheFlag(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry+"\n[[aliases]]\nid = \"alias/bad\"\ntargets = [{ model = \"openrouter/big\" }]\ncontext_window = \"big\"\n")
	m := aliasEditor(t, tm, defaultAliasMachine(), 140, 24)
	m = selectAlias(t, m, "alias/bad")
	m = press(t, m, "enter", "ctrl+s")
	if m.aliases.phase != aliasesForm || !strings.Contains(m.aliases.form.err, "malformed context_window") {
		t.Fatalf("saving a frozen alias untouched should be refused; view:\n%s", m.View())
	}
	err := m.aliases.form.err
	if strings.Contains(err, "--context-window") || !strings.Contains(err, "set the window field (0 removes the key)") {
		t.Errorf("the refusal should name the field, not the flag: %q", err)
	}
	m = press(t, m, "tab")
	m = typeAlias(t, m, "300000")
	m = press(t, m, "ctrl+s")
	if m.aliases.phase != aliasesList || !strings.Contains(aliasRegistryRow(tm.text(t), "alias/bad"), "context_window = 300000") {
		t.Errorf("naming a window should repair the alias:\n%s", tm.text(t))
	}
}

func writeFileT(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestAliasesTabReadsScoresOnceInACommand pins that the Scores dep is called
// once per load, in the read command and not in Update, and that the tab
// then holds the joiner, the note and the clock: a later screen reads them
// without touching a file or a server.
func TestAliasesTabReadsScoresOnceInACommand(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	am := defaultAliasMachine()
	am.joiner = func(providerID, modelName string) scores.Joined {
		return scores.Joined{Matched: providerID == "marker"}
	}
	am.scoresNote = "file missing"
	am.now = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	m := aliasEditor(t, tm, am, 100, 24)
	if am.scoreReads != 1 {
		t.Errorf("scoreReads after the first load = %d, want 1", am.scoreReads)
	}
	if m.aliases.joiner == nil || !m.aliases.joiner("marker", "x").Matched {
		t.Error("the tab does not hold the joiner the dep returned")
	}
	if m.aliases.scoresNote != "file missing" {
		t.Errorf("scoresNote = %q, want %q", m.aliases.scoresNote, "file missing")
	}
	if m.aliases.now == nil || !m.aliases.now().Equal(am.now) {
		t.Error("the tab does not hold the clock the dep returned")
	}
	m = press(t, m, "r")
	if am.scoreReads != 2 {
		t.Errorf("scoreReads after r = %d, want 2", am.scoreReads)
	}
}

// TestAliasesTabUpdateNeverReadsScores pins that Update itself never calls
// the Scores dep, whatever the keys: a tab switch away and back, opening the
// targets screen, moving on it, leaving it and r only return commands, and
// the scores are read when the read command runs, once. A scores read in
// Update would block the screen on a file and the catalog at every key.
func TestAliasesTabUpdateNeverReadsScores(t *testing.T) {
	tm := newTabMachine(t, aliasReviewRegistry)
	am := reviewMachine()
	m := aliasEditor(t, tm, am, 120, 24)
	if am.scoreReads != 1 {
		t.Fatalf("scoreReads after the first load = %d, want 1", am.scoreReads)
	}
	m = selectAlias(t, m, "alias/review")
	update := func(k string) tea.Cmd {
		t.Helper()
		next, cmd := m.Update(keyMsg(k))
		m = next.(*model)
		return cmd
	}
	update("tab")
	for i := 0; i < len(tabNames) && m.tab != TabAliases; i++ {
		update("tab")
	}
	if m.tab != TabAliases {
		t.Fatalf("tab did not come back to the Aliases tab: tab = %d", m.tab)
	}
	update("t")
	if m.aliases.phase != aliasesTargets {
		t.Fatalf("t should open the targets screen: phase = %d", m.aliases.phase)
	}
	update("down")
	update("esc")
	refresh := update("r")
	if am.scoreReads != 1 {
		t.Errorf("scoreReads after the keys = %d, want 1: Update read the scores", am.scoreReads)
	}
	if refresh == nil {
		t.Fatal("r returned no read command")
	}
	m = runCmd(t, m, refresh)
	if am.scoreReads != 2 {
		t.Errorf("scoreReads after r's command = %d, want 2", am.scoreReads)
	}
}

// TestAliasFormSaveSetsTheShrinkGuard pins the in-lock shrink re-check on a
// tab write: the shrink question approves 262144 to 131072, another program
// then lowers openrouter/small to 65536, and y must be refused under the lock
// (the shrink that would happen is not the one approved), nothing written.
// Without the guard the tab would write a shrink no one was asked about.
func TestAliasFormSaveSetsTheShrinkGuard(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = selectAlias(t, m, "alias/main")
	m = press(t, m, "enter", "ctrl+u")
	m = typeAlias(t, m, "openrouter/small")
	m = press(t, m, "ctrl+s")
	if m.aliases.phase != aliasesConfirm || m.aliases.confirmBack != aliasesForm {
		t.Fatalf("want the shrink question opened from the form: phase = %d, confirmBack = %d", m.aliases.phase, m.aliases.confirmBack)
	}
	changed := strings.Replace(aliasTabRegistry, "model_name = \"org/small\"\ntags = []\ncontext_window = 131072", "model_name = \"org/small\"\ntags = []\ncontext_window = 65536", 1)
	if changed == aliasTabRegistry {
		t.Fatal("fixture: openrouter/small's window was not found")
	}
	writeFileT(t, tm.registry, changed)
	m = press(t, m, "y")
	if m.aliases.phase != aliasesForm || m.registryChanged || tm.text(t) != changed {
		t.Fatalf("the write should be refused on the form, nothing written: phase = %d, registryChanged = %v", m.aliases.phase, m.registryChanged)
	}
	if err := m.aliases.form.err; !strings.HasPrefix(err, "not saved: ") || !strings.Contains(err, "the window changed since the check") {
		t.Errorf("form error = %q, want the guard's refusal", err)
	}
}

// TestAliasesTabConfirmReturnsToWhereItWasOpened pins confirmBack: the shrink
// question goes back to the screen that asked it, so a question asked from
// the list (or, later, the targets screen) never lands on a form that is not
// there. The form's own path is TestAliasesTabShrinkAsksFirst.
func TestAliasesTabConfirmReturnsToWhereItWasOpened(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	for _, k := range []string{"n", "enter", "x"} {
		al := &m.aliases
		al.pending = plainAliasRequest("alias/main", "openrouter/small")
		al.confirmBack, al.phase = aliasesList, aliasesConfirm
		m = press(t, m, k)
		if m.aliases.phase != aliasesList || m.aliases.form != nil || tm.text(t) != aliasTabRegistry {
			t.Errorf("%q: phase = %d, form = %v; want the list and nothing written", k, m.aliases.phase, m.aliases.form != nil)
		}
		if v := ansi.Strip(m.View()); !strings.Contains(v, "ALIAS") {
			t.Errorf("%q: the list should show:\n%s", k, v)
		}
	}
	// The form's save sets confirmBack itself; a stale value is never used.
	m.aliases.confirmBack = aliasesTargets
	m = selectAlias(t, m, "alias/main")
	m = press(t, m, "enter", "ctrl+u")
	m = typeAlias(t, m, "openrouter/small")
	m = press(t, m, "ctrl+s")
	if m.aliases.confirmBack != aliasesForm {
		t.Fatalf("confirmBack = %d after the form's question, want the form", m.aliases.confirmBack)
	}
	m = press(t, m, "n")
	if m.aliases.phase != aliasesForm {
		t.Errorf("n should go back to the form, phase = %d", m.aliases.phase)
	}
}

// plainAliasRequest is a plain alias set of id to the targets given.
func plainAliasRequest(id string, targets ...string) modeladmin.AliasRequest {
	req := modeladmin.AliasRequest{ID: id}
	for _, t := range targets {
		req.Targets = append(req.Targets, config.AliasTarget{Model: t})
	}
	return req
}

// TestFormSaveErrorSpeaksTheTabsWords drives the writer's real refusals that
// name the command's flags (KeepStoredTargets' for an alias that vanished or
// is malformed, stillMalformed's after a rewrite, the target parser's) through
// formSaveError: the tab has no flags, so the text must name the tab's keys
// instead, and never --target, --context-window or --force. Each remedy is
// pinned whole (a fault outside the targets says restating them cannot
// repair it and to remove it with d; a rewrite still malformed says to remove
// it with d and add it again), so a remedy reworded only in part fails here.
func TestFormSaveErrorSpeaksTheTabsWords(t *testing.T) {
	const reg = aliasTabRegistry + `
[[aliases]]
id = "alias/badtarget"
targets = [{ model = "openrouter/big", weight = 2 }]

[[aliases]]
id = "alias/badkey"
targets = [{ model = "openrouter/big" }]
bogus = 1

[[aliases]]
id = "alias/badwindow"
targets = [{ model = "openrouter/big" }]
context_window = "big"
`
	tm := newTabMachine(t, reg)
	cfg, err := tm.deps().Load()
	if cfg == nil {
		t.Fatalf("load: %v", err)
	}
	keep := func(id string) error {
		_, err := modeladmin.KeepStoredTargets(cfg, modeladmin.AliasRequest{ID: id, KeepTargets: true})
		if err == nil {
			t.Fatalf("KeepStoredTargets(%s) should refuse", id)
		}
		return err
	}
	set := func(id string) error {
		_, err := modeladmin.SetAlias(plainAliasRequest(id, "openrouter/big"))
		if err == nil {
			t.Fatalf("SetAlias(%s) should refuse", id)
		}
		return err
	}
	_, parseErr := modeladmin.ParseAliasTargets(cfg, []string{"openrouter/nope:3"})
	for name, c := range map[string]struct {
		err  error
		want []string
	}{
		"vanished":                {keep("alias/gone"), []string{"add it with n"}},
		"malformed targets":       {keep("alias/badtarget"), []string{"open it with enter to repair it"}},
		"malformed elsewhere":     {keep("alias/badkey"), []string{"which restating its targets cannot repair: edit the alias in ", ", or remove it with d"}},
		"still malformed":         {set("alias/badkey"), []string{"remove it with d and add it again"}},
		"still malformed, window": {set("alias/badwindow"), []string{"set the window field"}},
		"the parser":              {parseErr, []string{"target openrouter/nope:3"}},
	} {
		if c.err == nil {
			t.Fatalf("%s: no error to map", name)
		}
		got := formSaveError(c.err)
		for _, flag := range []string{"--target", "--context-window", "--force", "wt-model alias"} {
			if strings.Contains(got, flag) {
				t.Errorf("%s: %q names %q, which the tab has not got (from %q)", name, got, flag, c.err)
			}
		}
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: %q, want %q in it (from %q)", name, got, w, c.err)
			}
		}
	}
	if tm.text(t) != reg {
		t.Error("the refused sets should have written nothing")
	}
}

// TestAliasSavedRoutesByWhereTheWriteStarted pins applyAliasSaved's routing
// for each screen a write can start from: a refusal stays where it can be
// read (the form's or the prompt's error line, the targets screen's status;
// the sync diff goes back to the list with it), a success goes to the list
// with the cursor on the alias (form, sync diff) or keeps the targets screen
// open (prompt, targets). Every outcome reads again. The later screens (T8 to
// T10) rely on this; a wrong route would drop a refusal unread.
func TestAliasSavedRoutesByWhereTheWriteStarted(t *testing.T) {
	refusal := errors.New("--target openrouter/nope: not a registry model")
	for _, c := range []struct {
		from             aliasesPhase
		err              error
		wantPhase        aliasesPhase
		wantForm, wantPr bool // error on the form / on the prompt line
		wantStatus       string
	}{
		{from: aliasesForm, err: refusal, wantPhase: aliasesForm, wantForm: true},
		{from: aliasesPrompt, err: refusal, wantPhase: aliasesPrompt, wantPr: true},
		{from: aliasesTargets, err: refusal, wantPhase: aliasesTargets, wantStatus: "not saved: target openrouter/nope"},
		{from: aliasesSyncDiff, err: refusal, wantPhase: aliasesList, wantStatus: "not saved: target openrouter/nope"},
		{from: aliasesForm, wantPhase: aliasesList, wantStatus: "set alias/pair"},
		{from: aliasesSyncDiff, wantPhase: aliasesList, wantStatus: "set alias/pair"},
		{from: aliasesPrompt, wantPhase: aliasesTargets, wantStatus: "set alias/pair"},
		{from: aliasesTargets, wantPhase: aliasesTargets, wantStatus: "set alias/pair"},
	} {
		name := map[aliasesPhase]string{aliasesForm: "form", aliasesPrompt: "prompt", aliasesTargets: "targets", aliasesSyncDiff: "sync diff"}[c.from]
		if c.err != nil {
			name += " refused"
		} else {
			name += " saved"
		}
		tm := newTabMachine(t, aliasTabRegistry)
		am := defaultAliasMachine()
		m := aliasEditor(t, tm, am, 120, 24)
		m = selectAlias(t, m, "alias/main")
		al := &m.aliases
		if c.from == aliasesForm {
			v, _ := m.selectedAlias()
			m.openAliasForm(&v)
		}
		al.phase, al.targetsID = c.from, "alias/pair"
		al.busy, al.writing = true, true
		m.models.asked = true
		reads := am.reads
		m = send(t, m, aliasSavedMsg{id: "alias/pair", from: c.from, changed: c.err == nil, err: c.err})
		al = &m.aliases
		if al.phase != c.wantPhase || al.busy || al.writing {
			t.Errorf("%s: phase = %d (want %d), busy = %v, writing = %v", name, al.phase, c.wantPhase, al.busy, al.writing)
		}
		if am.reads != reads+1 {
			t.Errorf("%s: reads %d -> %d, want one re-read", name, reads, am.reads)
		}
		if c.wantForm != (al.form != nil && al.form.err != "") || c.wantForm && (!strings.HasPrefix(al.form.err, "not saved: target ") || al.form.saving) {
			t.Errorf("%s: the form's error = %v", name, al.form)
		}
		if c.wantPr != (al.promptErr != "") || c.wantPr && !strings.HasPrefix(al.promptErr, "not saved: target ") {
			t.Errorf("%s: promptErr = %q", name, al.promptErr)
		}
		if c.wantStatus != "" && !strings.Contains(al.status, c.wantStatus) {
			t.Errorf("%s: status = %q, want %q", name, al.status, c.wantStatus)
		}
		if c.err == nil {
			if !m.registryChanged || m.models.asked {
				t.Errorf("%s: registryChanged = %v, models.asked = %v; want the change recorded and the Models tab to read again", name, m.registryChanged, m.models.asked)
			}
			if c.wantPhase == aliasesList {
				if v, ok := m.selectedAlias(); !ok || v.ID != "alias/pair" || al.form != nil || al.targetsID != "" {
					t.Errorf("%s: cursor on %q, form open = %v, targetsID = %q; want the list on alias/pair", name, v.ID, al.form != nil, al.targetsID)
				}
			} else if al.targetsID != "alias/pair" {
				t.Errorf("%s: targetsID = %q, want the targets screen kept on alias/pair", name, al.targetsID)
			}
		} else if m.registryChanged {
			t.Errorf("%s: a refusal recorded a change", name)
		}
	}
}

// TestAliasSavedHeldQuitFromTheTargetsScreen pins the held quit for a write
// started off the form: issued once a success reports, called off by a
// refusal (which has to be read), as on the form.
func TestAliasSavedHeldQuitFromTheTargetsScreen(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := aliasEditor(t, tm, &aliasMachine{}, 80, 24)
	al := &m.aliases
	al.phase, al.targetsID, al.busy, al.writing = aliasesTargets, "alias/pair", true, true
	m.quitPending = true
	if cmd := m.applyAliasSaved(aliasSavedMsg{id: "alias/pair", from: aliasesTargets, changed: true}); !isQuit(cmd) || !m.registryChanged {
		t.Errorf("a success should issue the held quit (registryChanged = %v)", m.registryChanged)
	}
	al.phase, al.busy, al.writing = aliasesPrompt, true, true
	m.quitPending = true
	if cmd := m.applyAliasSaved(aliasSavedMsg{id: "alias/pair", from: aliasesPrompt, err: errors.New("boom")}); isQuit(cmd) || m.quitPending {
		t.Error("a refusal should call the held quit off")
	}
}

// TestAliasTabWriteResolvesAnEditBeforeReadingIt pins the rule that an Edit
// request is never read for targets until resolved: startAliasWrite's
// override note and the shrink question's note come from ResolveRequest's
// result (an Edit request's own Targets are empty, so reading them would
// lose the note), and a resolve refusal shows where the write started, in the
// tab's words, with nothing written.
func TestAliasTabWriteResolvesAnEditBeforeReadingIt(t *testing.T) {
	reg := aliasTabRegistry + "\n[[aliases]]\nid = \"alias/own\"\ntargets = [{ model = \"openrouter/big\" }]\ncontext_window = 200000\n"
	tm := newTabMachine(t, reg)
	m := aliasEditor(t, tm, defaultAliasMachine(), 140, 24)
	req := modeladmin.AliasRequest{ID: "alias/own", Edit: modeladmin.AddTarget("openrouter/small")}
	const note = "alias/own: 200,000 is above target openrouter/small at 131,072"

	al := &m.aliases
	al.pending, al.wc = req, modeladmin.WindowChange{Old: 262144, New: 131072, Had: true, Shrinks: true}
	al.confirmBack, al.phase = aliasesTargets, aliasesConfirm
	if v := flatView(m.View()); !strings.Contains(v, flatView(note)) {
		t.Errorf("the shrink question should carry the resolved request's note:\n%s", m.View())
	}

	al.phase, al.targetsID = aliasesTargets, "alias/own"
	resolved, err := modeladmin.ResolveRequest(al.cfg, req)
	if err != nil {
		t.Fatal(err)
	}
	m = runCmd(t, m, m.startAliasWrite(req, modeladmin.AliasWindowChange(al.cfg, resolved), aliasesTargets))
	if m.aliases.phase != aliasesTargets || !strings.Contains(m.aliases.status, "set alias/own") || !strings.Contains(flatView(m.aliases.status), flatView(note)) {
		t.Errorf("phase = %d, status = %q; want set with the note", m.aliases.phase, m.aliases.status)
	}
	if !strings.Contains(aliasRegistryRow(tm.text(t), "alias/own"), "openrouter/small") {
		t.Errorf("the edit should be written:\n%s", tm.text(t))
	}

	before := tm.text(t)
	m.registryChanged = false
	m.aliases.targetsID = "alias/gone"
	reread := m.startAliasWrite(modeladmin.AliasRequest{ID: "alias/gone", Edit: modeladmin.AddTarget("openrouter/small")}, modeladmin.WindowChange{}, aliasesTargets)
	if st := m.aliases.status; m.aliases.phase != aliasesTargets || !strings.HasPrefix(st, "not saved: ") || strings.Contains(st, "--target") || m.aliases.writing {
		t.Errorf("a resolve refusal: phase = %d, status = %q, writing = %v", m.aliases.phase, st, m.aliases.writing)
	}
	// The re-read finds no alias/gone: the targets screen gives way to the
	// list, the refusal still in the status with the reason after it.
	m = runCmd(t, m, reread)
	if st := m.aliases.status; m.aliases.phase != aliasesList || !strings.HasPrefix(st, "not saved: ") || !strings.HasSuffix(st, "alias/gone was removed") || m.aliases.busy {
		t.Errorf("after the re-read: phase = %d, status = %q, busy = %v", m.aliases.phase, st, m.aliases.busy)
	}
	if m.registryChanged || tm.text(t) != before {
		t.Error("a resolve refusal must write nothing")
	}
}

// TestAliasFormWindowPlaceholderShowsTheDerivedWindow verifies the empty
// Window field of an alias with no override says the window the alias gets
// from its targets (abbreviated, with the * of a default) and the target that
// sets it, one that holds an
// override keeps the clearing hint, and a new alias keeps the plain one. An
// empty field otherwise reads as "no window", when a session still gets one.
func TestAliasFormWindowPlaceholderShowsTheDerivedWindow(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry+`
[[aliases]]
id = "alias/guess"
targets = [{ model = "openrouter/unknown" }]

[[aliases]]
id = "alias/own"
targets = [{ model = "openrouter/big" }]
context_window = 500000
`)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	for _, c := range []struct{ id, want string }{
		{"alias/pair", "derived 131k from openrouter/small (tokens to override)"},
		{"alias/guess", "derived 262k* from openrouter/unknown (tokens to override)"},
		{"alias/own", "tokens (empty or 0 clears)"},
	} {
		open := openWindowForm(t, m, c.id)
		if got := open.aliases.form.text[afWindow].Placeholder; got != c.want {
			t.Errorf("%s: Window placeholder = %q, want %q", c.id, got, c.want)
		}
		m = press(t, open, "esc")
	}
	m = press(t, m, "n")
	if got := m.aliases.form.text[afWindow].Placeholder; got != "tokens (empty: no override)" {
		t.Errorf("a new alias: Window placeholder = %q", got)
	}
}

// evilAlias is escapeAliasRegistry's alias whose id carries a terminal escape,
// and evilRedirect the redirect to alias/pair whose id carries one.
const (
	evilAlias    = "alias/evil\x1b[31m"
	evilRedirect = "alias/redir\x1b[31m"
)

// escapeAliasRegistry is aliasTabRegistry plus two aliases a hand edit could
// leave: one whose id carries an escape (malformed, so listed and removable)
// and a redirect to alias/pair whose id carries one.
const escapeAliasRegistry = aliasTabRegistry + `
[[aliases]]
id = "alias/evil\u001b[31m"
targets = [{ model = "openrouter/big" }]

[[aliases]]
id = "alias/redir\u001b[31m"
redirect_to = "alias/pair"
`

// assertNoEscape fails when the status text a path stored, or the view drawn
// from it, carries the escape an id brought in.
func assertNoEscape(t *testing.T, name, stored string, m *model, w, h int) {
	t.Helper()
	if strings.Contains(stored, "\x1b") {
		t.Errorf("%s at %dx%d: the stored text holds an escape: %q", name, w, h, stored)
	}
	if v := m.View(); strings.Contains(v, "\x1b[31m") {
		t.Errorf("%s at %dx%d: an escape reached the view: %q", name, w, h, v)
	}
	assertFits(t, name, m.View(), w, h)
}

// TestAliasesTabOlderStatusesNeverDrawAnEscape pins #813: every status and
// error line the list, the remove prompt, the form and the reads store is made
// printable (visible) where it is stored, so an alias id, a writer's refusal
// or a load error carrying a terminal escape from a hand-edited registry never
// reaches the terminal, where it could recolour or rewrite the screen. Each
// path is driven through Update and checked in View at 80x24 and 40x12.
func TestAliasesTabOlderStatusesNeverDrawAnEscape(t *testing.T) {
	for _, sz := range [][2]int{{80, 24}, {40, 12}} {
		w, h := sz[0], sz[1]
		open := func(am *aliasMachine) (*tabMachine, *model) {
			tm := newTabMachine(t, escapeAliasRegistry)
			return tm, aliasEditor(t, tm, am, w, h)
		}

		// d on an alias a client session uses, and with the sessions unread.
		am := defaultAliasMachine()
		am.sessions[evilAlias] = 1
		_, m := open(am)
		m = press(t, selectAlias(t, m, evilAlias), "d")
		if !strings.Contains(m.aliases.status, "is used by 1 client session") {
			t.Fatalf("%dx%d: want the in-use refusal, status %q", w, h, m.aliases.status)
		}
		assertNoEscape(t, "in use", m.aliases.status, m, w, h)
		am = defaultAliasMachine()
		am.sessErr = errors.New("serve.json unreadable")
		_, m = open(am)
		m = press(t, selectAlias(t, m, evilAlias), "d")
		if !strings.Contains(m.aliases.status, "could not be read") {
			t.Fatalf("%dx%d: want the unread-sessions refusal, status %q", w, h, m.aliases.status)
		}
		assertNoEscape(t, "sessions unread", m.aliases.status, m, w, h)

		// d then y: the removing status, then removed.
		tm, m := open(&aliasMachine{})
		m = press(t, selectAlias(t, m, evilAlias), "d")
		next, write := m.Update(keyMsg("y"))
		m = next.(*model)
		if write == nil || !strings.HasPrefix(m.aliases.status, "removing ") {
			t.Fatalf("%dx%d: y should start the removal, status %q", w, h, m.aliases.status)
		}
		assertNoEscape(t, "removing", m.aliases.status, m, w, h)
		m = send(t, m, write())
		if !strings.HasPrefix(m.aliases.status, "removed ") || strings.Contains(tm.text(t), "alias/evil") {
			t.Fatalf("%dx%d: want the alias removed, status %q", w, h, m.aliases.status)
		}
		assertNoEscape(t, "removed", m.aliases.status, m, w, h)

		// A refused removal: alias/pair is the target of the redirect whose id
		// carries the escape, and the writer's refusal names it.
		_, m = open(&aliasMachine{})
		m = press(t, selectAlias(t, m, "alias/pair"), "d", "y")
		if !strings.HasPrefix(m.aliases.status, "not removed: ") {
			t.Fatalf("%dx%d: want the writer's refusal, status %q", w, h, m.aliases.status)
		}
		assertNoEscape(t, "not removed", m.aliases.status, m, w, h)
		m.aliases.busy, m.aliases.writing = true, true
		m = send(t, m, aliasRemovedMsg{id: evilAlias, err: errors.New("alias " + evilAlias + " is gone")})
		assertNoEscape(t, "not removed, delivered", m.aliases.status, m, w, h)

		// enter on the redirect: the writer's own refusal.
		_, m = open(defaultAliasMachine())
		m = press(t, selectAlias(t, m, evilRedirect), "enter")
		if m.aliases.phase != aliasesList || !strings.Contains(m.aliases.status, "is a redirect to") {
			t.Fatalf("%dx%d: want the redirect refusal, status %q", w, h, m.aliases.status)
		}
		assertNoEscape(t, "redirect", m.aliases.status, m, w, h)

		// The form: a save of the malformed alias is refused on the form.
		_, m = open(defaultAliasMachine())
		m = press(t, selectAlias(t, m, evilAlias), "enter", "ctrl+s")
		if m.aliases.phase != aliasesForm || m.aliases.form.err == "" {
			t.Fatalf("%dx%d: want a refusal on the form, phase %d", w, h, m.aliases.phase)
		}
		assertNoEscape(t, "form refusal", m.aliases.form.err, m, w, h)

		// A read that failed, and the host's load banner.
		_, m = open(defaultAliasMachine())
		m = send(t, m, aliasesLoadedMsg{gen: m.aliases.gen, cfg: m.aliases.cfg, err: errors.New("bad alias " + evilAlias)})
		if !strings.HasPrefix(m.aliases.loadErr, "config load error: ") {
			t.Fatalf("%dx%d: want the load error, loadErr %q", w, h, m.aliases.loadErr)
		}
		assertNoEscape(t, "load error", m.aliases.loadErr, m, w, h)
		_, m = open(defaultAliasMachine())
		m = send(t, m, loadedMsg{cfg: m.cfg, err: errors.New("bad alias " + evilAlias)})
		assertNoEscape(t, "host banner", m.status, m, w, h)
	}
	// A load error that is an errors.Join of several faults keeps its line
	// breaks: only the other control characters are replaced.
	tm := newTabMachine(t, escapeAliasRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 80, 24)
	m = send(t, m, aliasesLoadedMsg{gen: m.aliases.gen, cfg: m.aliases.cfg, err: errors.Join(errors.New("first "+evilAlias), errors.New("second"))})
	if want := "config load error: first alias/evil?[31m\nsecond"; m.aliases.loadErr != want {
		t.Errorf("loadErr = %q, want %q", m.aliases.loadErr, want)
	}
}

// TestAliasesTabRefusalsKeepTheirLineBreaks pins #818's second half: a
// multi-line refusal (an errors.Join of the writer's faults) keeps its line
// breaks on the two paths that store a refusal from a save or a target edit,
// as it does on the paths #815 made printable (visibleLines): only the other
// control characters, an escape in an id, are replaced. visible() alone would
// draw every break as "?", one unreadable line.
func TestAliasesTabRefusalsKeepTheirLineBreaks(t *testing.T) {
	joined := errors.Join(errors.New("first "+evilAlias), errors.New("second"))
	const want = "first alias/evil?[31m\nsecond"

	// applyAliasSaved: a refused write, from each screen that stores it.
	for _, from := range []aliasesPhase{aliasesForm, aliasesPrompt, aliasesTargets, aliasesSyncDiff} {
		tm := newTabMachine(t, escapeAliasRegistry)
		m := selectAlias(t, aliasEditor(t, tm, defaultAliasMachine(), 80, 24), "alias/pair")
		al := &m.aliases
		if from == aliasesForm {
			v, _ := m.selectedAlias()
			m.openAliasForm(&v)
		}
		al.phase, al.targetsID, al.busy, al.writing = from, "alias/pair", true, true
		m.applyAliasSaved(aliasSavedMsg{id: "alias/pair", from: from, err: joined})
		var got string
		switch from {
		case aliasesForm:
			got = al.form.err
		case aliasesPrompt:
			got = al.promptErr
		default:
			got = al.status
		}
		if got != "not saved: "+want {
			t.Errorf("save refused from phase %d: stored %q, want %q", from, got, "not saved: "+want)
		}
	}

	// editTarget's refuse: a target edit refused before the write, on the
	// targets screen's status and on the prompt's error line.
	for _, from := range []aliasesPhase{aliasesTargets, aliasesPrompt} {
		tm := newTabMachine(t, escapeAliasRegistry)
		m := openTargets(t, aliasEditor(t, tm, defaultAliasMachine(), 80, 24), "alias/pair")
		refused := func(*config.Config, string, []config.AliasTarget) ([]config.AliasTarget, error) { return nil, joined }
		m.editTarget(refused, from)
		got := m.aliases.status
		if from == aliasesPrompt {
			got = m.aliases.promptErr
		}
		if got != want {
			t.Errorf("target edit refused from phase %d: stored %q, want %q", from, got, want)
		}
	}
}

// TestAliasesListCutsTargetsBeforeDroppingAColumn pins the list's width rule
// (#811) at 40/80/120/150 columns by 12/24/50 rows, with an alias whose
// targets text is longer than the widest terminal and the routes unread:
// TARGETS is cut toward its floor before ROUTED or SESSIONS is dropped, so
// both show from 80 columns, ROUTED with its "?" and the footer line saying
// why when the terminal has the height for it. TARGETS used to take every
// spare column, and neither column, nor so the "?", ever showed (since #743).
func TestAliasesListCutsTargetsBeforeDroppingAColumn(t *testing.T) {
	tm := newTabMachine(t, fitReviewRegistry)
	sizes := append(append([][2]int{}, tabSizes...), [2]int{150, 24}, [2]int{150, 50})
	for _, sz := range sizes {
		w, h := sz[0], sz[1]
		am := reviewMachine()
		am.routed, am.routeWarn = nil, "routes not read (down)"
		m := aliasEditor(t, tm, am, w, h)
		assertFits(t, "list", m.View(), w, h)
		view := ansi.Strip(m.View())
		header := ""
		for _, l := range strings.Split(view, "\n") {
			if strings.HasPrefix(l, "ALIAS") {
				header = l
			}
		}
		for _, col := range []string{"ALIAS", "CTX", "TARGETS"} {
			if !strings.Contains(header, col) {
				t.Errorf("%dx%d: %s is never dropped: %q", w, h, col, header)
			}
		}
		keep := w >= 80
		for _, col := range []string{"ROUTED", "SESSIONS"} {
			if strings.Contains(header, col) != keep {
				t.Errorf("%dx%d: %s shown = %v, want %v: %q\n%s", w, h, col, !keep, keep, header, view)
			}
		}
		if keep {
			if got := strings.Fields(firstLineWith(view, "alias/main")); len(got) < 2 || got[len(got)-2] != "?" {
				t.Errorf("%dx%d: alias/main's ROUTED cell should be ?: %v", w, h, got)
			}
			if h >= 24 && !strings.Contains(view, "routes not read (down)") {
				t.Errorf("%dx%d: the footer should say why ROUTED is ?:\n%s", w, h, view)
			}
		}
		// TARGETS takes the room the kept columns leave.
		if tw := m.aliases.cols.Widths[acTargets]; tw <= aliasesMinTargets {
			t.Errorf("%dx%d: TARGETS is %d wide, want it widened past the floor", w, h, tw)
		}
	}
}

// firstLineWith is the first line of view that contains s, "" when none.
// TestAliasesListSaysWhyRoutedIsUnknownWhenNoReasonCame pins the footer for
// routes that came back unknown with no reason (#811): a Routed dep that
// answers nil and "" (the default, or a host that names no cause) still
// leaves a footer line saying ROUTED shows "?", so a "?" column never stands
// without its why. Before, the footer was drawn only from the dep's warning,
// and nothing said why every ROUTED cell was "?".
func TestAliasesListSaysWhyRoutedIsUnknownWhenNoReasonCame(t *testing.T) {
	tm := newTabMachine(t, fitReviewRegistry)
	am := reviewMachine()
	am.routed, am.routeWarn = nil, ""
	m := aliasEditor(t, tm, am, 150, 24)
	assertFits(t, "list", m.View(), 150, 24)
	view := ansi.Strip(m.View())
	if got := strings.Fields(firstLineWith(view, "alias/main")); len(got) < 2 || got[len(got)-2] != "?" {
		t.Fatalf("alias/main's ROUTED cell should be ?: %v\n%s", got, view)
	}
	if !strings.Contains(view, aliasesRoutesUnknown) {
		t.Errorf("the footer should say why ROUTED is ?:\n%s", view)
	}
	// Routes that were read draw no such line.
	am = reviewMachine()
	m = aliasEditor(t, tm, am, 150, 24)
	if view := ansi.Strip(m.View()); strings.Contains(view, aliasesRoutesUnknown) {
		t.Errorf("routes read, yet the footer says they were not:\n%s", view)
	}
}

// TestAliasesListDoesNotAskForRoutesWhenNoConfigLoaded pins the footer when
// the loader returns no config at all: the proxy pair is then unknown, so the
// Routed dep (which would read an empty config and say none is set) is not
// asked, and the footer says the config did not load (#811 review).
func TestAliasesListDoesNotAskForRoutesWhenNoConfigLoaded(t *testing.T) {
	tm := newTabMachine(t, fitReviewRegistry)
	am := reviewMachine()
	m := aliasEditor(t, tm, am, 150, 24)
	reads := am.reads
	if reads == 0 {
		t.Fatal("seed: the first read never asked for routes")
	}
	m.opts.Models.Load = func() (*config.Config, error) { return nil, errors.New("registry unreadable") }
	m = runCmd(t, m, m.loadAliasesCmd())
	if am.reads != reads {
		t.Errorf("Routed was asked %d more time(s) with no config", am.reads-reads)
	}
	if view := ansi.Strip(m.View()); !strings.Contains(view, aliasesRoutesConfigUnread) {
		t.Errorf("the footer should say the config did not load:\n%s", view)
	}
}

func firstLineWith(view, s string) string {
	for _, l := range strings.Split(view, "\n") {
		if strings.Contains(l, s) {
			return l
		}
	}
	return ""
}

// TestAliasesTablesLabelTheirPages pins the pager of the Aliases list and the
// targets table (#811) at 40/80/120 columns by 12/24/50 rows: a table on
// several pages says "page N of M", never the bare dots bubbles draws by
// default (an unlabeled "••" at 40 columns, whose current page shows only in
// colour), and one on a single page draws no pager at all.
func TestAliasesTablesLabelTheirPages(t *testing.T) {
	tm := newTabMachine(t, fitReviewRegistry)
	for _, sz := range tabSizes {
		w, h := sz[0], sz[1]
		m := aliasEditor(t, tm, reviewMachine(), w, h)
		check := func(name string, pages int) {
			t.Helper()
			view := ansi.Strip(m.View())
			assertFits(t, name, m.View(), w, h)
			if strings.Contains(view, "•") {
				t.Errorf("%dx%d %s: unlabeled pager dots:\n%s", w, h, name, view)
			}
			want := "page 1 of " + strconv.Itoa(pages)
			if pages > 1 && !strings.Contains(view, want) {
				t.Errorf("%dx%d %s: want %q:\n%s", w, h, name, want, view)
			}
			if pages == 1 && strings.Contains(view, "page 1 of") {
				t.Errorf("%dx%d %s: a single page needs no pager:\n%s", w, h, name, view)
			}
		}
		check("list", m.aliases.list.Paginator.TotalPages)
		m = openTargets(t, m, "alias/long")
		check("targets", m.aliases.tg.list.Paginator.TotalPages)
		if h == 12 && m.aliases.tg.list.Paginator.TotalPages < 2 {
			t.Errorf("%dx%d: the fixture should page the targets table", w, h)
		}
	}
}
