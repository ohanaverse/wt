package modeleditor

import (
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modeladmin"
)

// syncTabRegistry is aliasTabRegistry plus the shape of modeladmin's sync
// fixture: an ollama provider, a claude-subscription provider (declared as
// the registry sample does: client-login, no base_url) with two models, five
// plain models, and four aliases. alias/claude-opus holds the subscription
// model, then ollama/a and openrouter/x, and its own window 200000;
// alias/open-pro a group of ollama/b and ollama/c, then openrouter/y;
// alias/claude-sonnet the sonnet subscription model, then openrouter/big
// (262144); alias/open-flash openrouter/small (131072) alone, so a sync of
// claude-sonnet from it shrinks the window.
const syncTabRegistry = aliasTabRegistry + `
[[providers]]
id = "ollama"
name = "Ollama"
location = "local"

[providers.auth]
type = "none"
base_url = "http://localhost:11434"

[[providers]]
id = "claude-subscription"
name = "Claude subscription"
location = "cloud"
protocols = ["anthropic"]

[providers.auth]
type = "client-login"

[[models]]
id = "claude-opus-5-5"
family = "claude"
provider_id = "claude-subscription"
model_name = "claude-opus-5-5"
tags = []
context_window = 1000000

[[models]]
id = "claude-sonnet-5"
family = "claude"
provider_id = "claude-subscription"
model_name = "claude-sonnet-5"
tags = []
context_window = 1000000

[[models]]
id = "ollama/a"
family = "f"
provider_id = "ollama"
model_name = "a"
tags = []

[[models]]
id = "ollama/b"
family = "f"
provider_id = "ollama"
model_name = "b"
tags = []

[[models]]
id = "ollama/c"
family = "f"
provider_id = "ollama"
model_name = "c"
tags = []

[[models]]
id = "openrouter/x"
family = "f"
provider_id = "openrouter"
model_name = "org/x"
tags = []

[[models]]
id = "openrouter/y"
family = "f"
provider_id = "openrouter"
model_name = "org/y"
tags = []

[[aliases]]
id = "alias/claude-opus"
targets = [
    { model = "claude-opus-5-5", order = 1 },
    { model = "ollama/a", order = 2 },
    { model = "openrouter/x", order = 3 },
]
context_window = 200000

[[aliases]]
id = "alias/open-pro"
targets = [
    { model = "ollama/b", order = 1 },
    { model = "ollama/c", order = 1 },
    { model = "openrouter/y", order = 2 },
]

[[aliases]]
id = "alias/claude-sonnet"
targets = [
    { model = "claude-sonnet-5", order = 1 },
    { model = "openrouter/big", order = 2 },
]

[[aliases]]
id = "alias/open-flash"
targets = [
    { model = "openrouter/small", order = 1 },
]
`

// syncPicked is the source under the pick screen's cursor ("" with none).
func syncPicked(m *model) string {
	s := m.aliases.sync
	if s.cursor < 0 || s.cursor >= len(s.sources) {
		return ""
	}
	return s.sources[s.cursor]
}

// openSync selects id on the list and opens its sync pick screen with s.
func openSync(t *testing.T, m *model, id string) *model {
	t.Helper()
	m = selectAlias(t, m, id)
	m = press(t, m, "s")
	if m.aliases.phase != aliasesSyncPick || m.aliases.targetsID != id {
		t.Fatalf("s on %s should open the pick screen: phase = %d, targetsID = %q\n%s", id, m.aliases.phase, m.aliases.targetsID, m.View())
	}
	return m
}

// pickSource moves the pick screen's cursor onto src and presses enter.
func pickSource(t *testing.T, m *model, src string) *model {
	t.Helper()
	m = press(t, m, "up", "up", "up", "up", "up", "up", "up", "up", "up", "up")
	for i := 0; i < 12 && syncPicked(m) != src; i++ {
		m = press(t, m, "down")
	}
	if syncPicked(m) != src {
		t.Fatalf("source %s is not offered:\n%s", src, m.View())
	}
	return press(t, m, "enter")
}

// openDiff opens the diff of a sync of dest from src.
func openDiff(t *testing.T, m *model, dest, src string) *model {
	t.Helper()
	m = pickSource(t, openSync(t, m, dest), src)
	if m.aliases.phase != aliasesSyncDiff {
		t.Fatalf("picking %s for %s should open the diff: phase = %d, status = %q\n%s", src, dest, m.aliases.phase, m.aliases.status, m.View())
	}
	return m
}

// TestSyncPickPreselectsByName pins the pick screen's starting cursor: a
// claude-opus alias starts on alias/open-pro and a claude-sonnet one on
// alias/open-flash (SuggestSyncSource), any other alias on the first source;
// the destination itself is never offered. The preselection is what makes
// the usual sync two keys.
func TestSyncPickPreselectsByName(t *testing.T) {
	tm := newTabMachine(t, syncTabRegistry)
	for dest, want := range map[string]string{
		"alias/claude-opus":   "alias/open-pro",
		"alias/claude-sonnet": "alias/open-flash",
		"alias/main":          "alias/pair",
	} {
		m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
		m = openSync(t, m, dest)
		if got := syncPicked(m); got != want {
			t.Errorf("%s: the cursor starts on %q, want %q", dest, got, want)
		}
		for _, src := range m.aliases.sync.sources {
			if src == dest {
				t.Errorf("%s: the destination is offered as its own source", dest)
			}
		}
		if v := ansi.Strip(m.View()); !strings.Contains(v, "> "+want) {
			t.Errorf("%s: the cursor should be drawn on %s:\n%s", dest, want, v)
		}
	}
}

// TestSyncDiffShowsThePlanAndYWrites pins the motivating sync: claude-opus
// from open-pro shows the plan's lines and the question, and y writes the
// kept subscription model at 1 and the source's targets after it at 2 and 3,
// leaving the alias's own context_window as it was and recording the change
// for the caller's route sync. That is the write the feature exists for.
func TestSyncDiffShowsThePlanAndYWrites(t *testing.T) {
	tm := newTabMachine(t, syncTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = openDiff(t, m, "alias/claude-opus", "alias/open-pro")
	v := ansi.Strip(m.View())
	for _, want := range []string{"= 1:claude-opus-5-5 (kept)", "+ 2:ollama/b", "+ 2:ollama/c", "+ 3:openrouter/y", "- 2:ollama/a", "- 3:openrouter/x", "Apply? [y/N]"} {
		if !strings.Contains(v, want) {
			t.Errorf("the diff lacks %q:\n%s", want, v)
		}
	}
	if tm.text(t) != syncTabRegistry {
		t.Fatal("nothing may be written before y")
	}
	m = press(t, m, "y")
	if got, want := storedTargets(t, tm, "alias/claude-opus"), "claude-opus-5-5:1, ollama/b:2, ollama/c:2, y:3"; got != want {
		t.Errorf("stored = %q, want %q", got, want)
	}
	if row := aliasRegistryRow(tm.text(t), "alias/claude-opus"); !strings.Contains(row, "context_window = 200000") {
		t.Errorf("the alias's own window should be untouched:\n%s", row)
	}
	if !m.registryChanged || m.aliases.phase != aliasesList || !strings.Contains(m.aliases.status, "set alias/claude-opus") {
		t.Errorf("registryChanged = %v, phase = %d, status = %q", m.registryChanged, m.aliases.phase, m.aliases.status)
	}
	if sel, ok := m.selectedAlias(); !ok || sel.ID != "alias/claude-opus" {
		t.Errorf("the list cursor should be on the synced alias, got %q", sel.ID)
	}
}

// TestSyncDiffRendersSameAndMoved pins the line shapes the motivating case
// does not produce: a target at the same order is "=", one at another order
// "~" with its old order, a removed one "-" with no old order (Removed lines
// carry theirs in Order), and the plan's notes are drawn. A wrong marker would
// misstate what the write does.
func TestSyncDiffRendersSameAndMoved(t *testing.T) {
	tm := newTabMachine(t, syncTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	al := &m.aliases
	al.phase, al.targetsID = aliasesSyncDiff, "alias/claude-opus"
	al.sync = syncScreen{sources: []string{"alias/open-pro"}, src: "alias/open-pro", diff: modeladmin.SyncDiff{
		Lines: []modeladmin.SyncLine{
			{Kind: modeladmin.SyncKept, Model: "claude-opus-5-5", Order: 1},
			{Kind: modeladmin.SyncSame, Model: "ollama/c", Order: 2},
			{Kind: modeladmin.SyncMoved, Model: "openrouter/y", Order: 2, WasOrder: 3},
			{Kind: modeladmin.SyncRemoved, Model: "ollama/a", Order: 3, WasOrder: 9},
		},
		Notes:   []string{"nothing is kept from a Claude subscription model"},
		Changed: true,
	}}
	v := ansi.Strip(m.View())
	for _, want := range []string{"= 1:claude-opus-5-5 (kept)", "= 2:ollama/c", "~ 2:openrouter/y (was 3)", "- 3:ollama/a", "nothing is kept from a Claude subscription model"} {
		if !strings.Contains(v, want) {
			t.Errorf("the diff lacks %q:\n%s", want, v)
		}
	}
	if strings.Contains(v, "(was 9)") || strings.Contains(v, "= 2:ollama/c (") {
		t.Errorf("a removed line shows no old order and a same line no suffix:\n%s", v)
	}
}

// TestSyncDiffAnyOtherKeyWritesNothing pins the question: every key but y
// (and ctrl+c, which quits) goes back to the pick screen with nothing
// written, so a stray key can never rewrite a live routing list.
func TestSyncDiffAnyOtherKeyWritesNothing(t *testing.T) {
	tm := newTabMachine(t, syncTabRegistry)
	for _, k := range []string{"n", "N", "q", "esc", "enter", "x", "down", "tab"} {
		m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
		m = openDiff(t, m, "alias/claude-opus", "alias/open-pro")
		m = press(t, m, k)
		if m.aliases.phase != aliasesSyncPick || syncPicked(m) != "alias/open-pro" {
			t.Errorf("%q: phase = %d, picked %q; want the pick screen back on the source", k, m.aliases.phase, syncPicked(m))
		}
		if tm.text(t) != syncTabRegistry || m.registryChanged {
			t.Errorf("%q wrote the registry", k)
		}
	}
}

// TestSyncAlreadyMatchesSaysNoChange pins a sync that would change nothing:
// no question is asked, the list says so in the status, and nothing is
// written (the second sync after a first one).
func TestSyncAlreadyMatchesSaysNoChange(t *testing.T) {
	tm := newTabMachine(t, syncTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = openDiff(t, m, "alias/claude-opus", "alias/open-pro")
	m = press(t, m, "y")
	after := tm.text(t)
	m.registryChanged = false
	m = pickSource(t, openSync(t, m, "alias/claude-opus"), "alias/open-pro")
	if m.aliases.phase != aliasesList || m.aliases.targetsID != "" {
		t.Errorf("an unchanged sync should go back to the list: phase = %d", m.aliases.phase)
	}
	if want := "no change: alias/claude-opus already matches alias/open-pro"; m.aliases.status != want {
		t.Errorf("status = %q, want %q", m.aliases.status, want)
	}
	if tm.text(t) != after || m.registryChanged {
		t.Error("an unchanged sync must write nothing")
	}
}

// TestSyncRefusesARedirectOrMalformedAndNeverOffersARedirect pins s's
// refusals, the same words as t's (a redirect has no targets of its own, a
// malformed alias is repaired on the form first), and that the pick screen
// offers neither a redirect nor a malformed alias as a source: SyncPlan would
// refuse them, and a pick that can only fail is no choice.
func TestSyncRefusesARedirectOrMalformedAndNeverOffersARedirect(t *testing.T) {
	reg := syncTabRegistry + `
[[aliases]]
id = "alias/old"
redirect_to = "alias/open-pro"

[[aliases]]
id = "alias/badtarget"
targets = [{ model = "openrouter/big", weight = 2 }]
`
	tm := newTabMachine(t, reg)
	m := aliasEditor(t, tm, defaultAliasMachine(), 140, 24)
	m = selectAlias(t, m, "alias/old")
	m = press(t, m, "s")
	if m.aliases.phase != aliasesList || m.aliases.targetsID != "" {
		t.Errorf("s on a redirect must not open the pick screen: phase = %d", m.aliases.phase)
	}
	if v := flatView(m.View()); !strings.Contains(v, "alias/old is a redirect to alias/open-pro: open that one") {
		t.Errorf("redirect refusal:\n%s", m.View())
	}
	m = selectAlias(t, m, "alias/badtarget")
	m = press(t, m, "s")
	if m.aliases.phase != aliasesList || m.aliases.targetsID != "" {
		t.Errorf("s on a malformed alias must not open the pick screen: phase = %d", m.aliases.phase)
	}
	v := flatView(m.View())
	if !strings.Contains(v, "alias/badtarget is malformed (") || !strings.Contains(v, "): open it with enter to repair it") {
		t.Errorf("malformed refusal:\n%s", m.View())
	}
	m = openSync(t, m, "alias/claude-opus")
	for _, src := range m.aliases.sync.sources {
		if src == "alias/old" || src == "alias/badtarget" {
			t.Errorf("%s is offered as a source: %v", src, m.aliases.sync.sources)
		}
	}
	if v := ansi.Strip(m.View()); strings.Contains(v, "alias/old") || strings.Contains(v, "alias/badtarget") {
		t.Errorf("the pick screen draws an unusable source:\n%s", v)
	}
	// A registry whose only other alias is a redirect has nothing to offer.
	only := aliasTabRegistry + "\n[[aliases]]\nid = \"alias/old\"\nredirect_to = \"alias/main\"\n"
	only = strings.Replace(only, "[[aliases]]\nid = \"alias/pair\"\ntargets = [\n    { model = \"openrouter/big\", order = 1 },\n    { model = \"openrouter/small\", order = 2 },\n]\n", "", 1)
	tm = newTabMachine(t, only)
	m = aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = selectAlias(t, m, "alias/main")
	m = press(t, m, "s")
	if m.aliases.phase != aliasesList || m.aliases.status != "no other alias to sync from" {
		t.Errorf("phase = %d, status = %q; want the list and %q", m.aliases.phase, m.aliases.status, "no other alias to sync from")
	}
}

// TestSyncRefusesWhenTheSourceChangedAfterTheDiff pins the Approved guard
// through the tab: another program edits open-pro between the diff and y, so
// the list the lock would write is not the one shown; the write is refused in
// the status on the list, the registry keeps what that program left, the tab
// reads again, and a new s plans against the new source. The approved diff is
// the only list a y may write.
func TestSyncRefusesWhenTheSourceChangedAfterTheDiff(t *testing.T) {
	tm := newTabMachine(t, syncTabRegistry)
	am := defaultAliasMachine()
	m := aliasEditor(t, tm, am, 120, 24)
	m = openDiff(t, m, "alias/claude-opus", "alias/open-pro")
	changed := strings.Replace(syncTabRegistry, "    { model = \"openrouter/y\", order = 2 },\n]\n", "    { model = \"openrouter/y\", order = 2 },\n    { model = \"openrouter/x\", order = 3 },\n]\n", 1)
	if changed == syncTabRegistry {
		t.Fatal("fixture: open-pro's last target not found")
	}
	writeFileT(t, tm.registry, changed)
	reads := am.reads
	m = press(t, m, "y")
	if st := m.aliases.status; m.aliases.phase != aliasesList || !strings.Contains(st, "changed since the diff was made") || !strings.HasPrefix(st, "not saved: ") {
		t.Errorf("phase = %d, status = %q; want the refusal on the list", m.aliases.phase, st)
	}
	if tm.text(t) != changed || m.registryChanged {
		t.Error("the refused sync must leave the other program's registry as it was")
	}
	if am.reads != reads+1 {
		t.Errorf("reads %d -> %d, want one re-read", reads, am.reads)
	}
	m = openDiff(t, m, "alias/claude-opus", "alias/open-pro")
	if v := ansi.Strip(m.View()); !strings.Contains(v, "~ 4:openrouter/x (was 3)") {
		t.Errorf("the new diff should be planned against the new source:\n%s", v)
	}
}

// TestSyncRefusesWhenTheDestinationTailChangedAfterTheDiff pins the
// ApprovedFrom guard through the tab: another program adds openrouter/big to
// claude-opus's tail between the diff and y. The sync drops that tail, so the
// list the lock would write equals the one shown, yet the diff never showed a
// "-" line for openrouter/big; y must refuse in the status on the list and the
// registry must keep what that program left. A tab read can be hours old.
func TestSyncRefusesWhenTheDestinationTailChangedAfterTheDiff(t *testing.T) {
	tm := newTabMachine(t, syncTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = openDiff(t, m, "alias/claude-opus", "alias/open-pro")
	if v := ansi.Strip(m.View()); strings.Contains(v, "openrouter/big") {
		t.Fatalf("fixture: the diff already names openrouter/big:\n%s", v)
	}
	changed := strings.Replace(syncTabRegistry, "    { model = \"openrouter/x\", order = 3 },\n]\ncontext_window = 200000\n", "    { model = \"openrouter/x\", order = 3 },\n    { model = \"openrouter/big\", order = 4 },\n]\ncontext_window = 200000\n", 1)
	if changed == syncTabRegistry {
		t.Fatal("fixture: claude-opus's last target not found")
	}
	writeFileT(t, tm.registry, changed)
	m = press(t, m, "y")
	if st := m.aliases.status; m.aliases.phase != aliasesList || !strings.Contains(st, "changed since the diff was made") {
		t.Errorf("phase = %d, status = %q; want the refusal on the list", m.aliases.phase, st)
	}
	if tm.text(t) != changed || m.registryChanged {
		t.Errorf("the refused sync must leave the other program's registry as it was:\n%s", aliasRegistryRow(tm.text(t), "alias/claude-opus"))
	}
}

// TestSyncRefusesWhenTheDestinationVanishedAfterTheDiff pins the lock-time
// refusal for a destination another program removed between the diff and y:
// the writer's words come back in the tab's (no --target), on the list, and
// the registry keeps what that program left.
func TestSyncRefusesWhenTheDestinationVanishedAfterTheDiff(t *testing.T) {
	tm := newTabMachine(t, syncTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = openDiff(t, m, "alias/claude-opus", "alias/open-pro")
	gone := strings.Replace(syncTabRegistry, `id = "alias/claude-opus"`, `id = "alias/elsewhere"`, 1)
	writeFileT(t, tm.registry, gone)
	m = press(t, m, "y")
	st := m.aliases.status
	if m.aliases.phase != aliasesList || !strings.HasPrefix(st, "not saved: ") || !strings.Contains(st, "does not exist") || !strings.Contains(st, "add it with n") {
		t.Errorf("phase = %d, status = %q; want the tab-worded refusal on the list", m.aliases.phase, st)
	}
	for _, flag := range []string{"--target", "--context-window", "--force"} {
		if strings.Contains(st, flag) {
			t.Errorf("the refusal names %s: %q", flag, st)
		}
	}
	if tm.text(t) != gone || m.registryChanged {
		t.Error("the refused sync must leave the other program's registry as it was")
	}
}

// TestSyncRefusesWhenTheSourceVanishedAfterTheDiff pins the lock-time
// refusal for a source another program removed, or turned into a redirect,
// between the diff and y: SyncFrom reads the source again under the lock and
// refuses it in its own words, which the tab shows on the list after "not
// saved: ", and the registry keeps what that program left. Writing the
// approved list anyway would sync from an alias that no longer holds it.
func TestSyncRefusesWhenTheSourceVanishedAfterTheDiff(t *testing.T) {
	proBlock := "[[aliases]]\nid = \"alias/open-pro\"\ntargets = [\n    { model = \"ollama/b\", order = 1 },\n    { model = \"ollama/c\", order = 1 },\n    { model = \"openrouter/y\", order = 2 },\n]\n"
	for name, c := range map[string]struct{ old, new, want string }{
		"removed":    {`id = "alias/open-pro"`, `id = "alias/elsewhere"`, "alias alias/open-pro cannot be a sync source: it does not exist"},
		"a redirect": {proBlock, "[[aliases]]\nid = \"alias/open-pro\"\nredirect_to = \"alias/open-flash\"\n", "alias alias/open-pro cannot be a sync source: it is a redirect to alias/open-flash"},
	} {
		tm := newTabMachine(t, syncTabRegistry)
		m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
		m = openDiff(t, m, "alias/claude-opus", "alias/open-pro")
		changed := strings.Replace(syncTabRegistry, c.old, c.new, 1)
		if changed == syncTabRegistry {
			t.Fatalf("%s: fixture text not found", name)
		}
		writeFileT(t, tm.registry, changed)
		m = press(t, m, "y")
		if st := m.aliases.status; m.aliases.phase != aliasesList || st != "not saved: "+c.want {
			t.Errorf("%s: phase = %d, status = %q; want the list with %q", name, m.aliases.phase, st, "not saved: "+c.want)
		}
		if tm.text(t) != changed || m.registryChanged {
			t.Errorf("%s: the refused sync must leave the other program's registry as it was", name)
		}
	}
}

// TestSyncShrinkAddsTheSentence pins the window question for a sync: a source
// whose target has a smaller window puts the command's shrink sentence on the
// diff screen itself, nothing is written until y, and y writes it (the shrink
// guard is set for the one shrink asked about). Without the sentence a sync
// could narrow a live alias unseen.
func TestSyncShrinkAddsTheSentence(t *testing.T) {
	tm := newTabMachine(t, syncTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = openDiff(t, m, "alias/claude-sonnet", "alias/open-flash")
	v := flatView(m.View())
	for _, want := range []string{"alias/claude-sonnet's context window would go from 262,144 to 131,072 tokens", "+ 2:openrouter/small", "- 2:openrouter/big", "Apply? [y/N]"} {
		if !strings.Contains(v, want) {
			t.Errorf("the diff lacks %q:\n%s", want, m.View())
		}
	}
	if tm.text(t) != syncTabRegistry {
		t.Fatal("nothing may be written before y")
	}
	m = press(t, m, "y")
	if got, want := storedTargets(t, tm, "alias/claude-sonnet"), "claude-sonnet-5:1, small:2"; got != want {
		t.Errorf("stored = %q, want %q (status %q)", got, want, m.aliases.status)
	}
	// A sync that keeps the window asks no window question.
	m = openDiff(t, m, "alias/claude-opus", "alias/open-pro")
	if v := flatView(m.View()); strings.Contains(v, "would go from") {
		t.Errorf("a sync that keeps the window should not carry the sentence:\n%s", m.View())
	}
}

// TestSyncScreensQuitKeys pins the quit keys: q and ctrl+c quit from the pick
// screen, and on the diff only ctrl+c quits while q goes back (it is "any
// other key" there); esc on the pick screen goes back to the list on the same
// alias, and up and down move the cursor.
func TestSyncScreensQuitKeys(t *testing.T) {
	tm := newTabMachine(t, syncTabRegistry)
	for _, k := range []string{"q", "ctrl+c"} {
		m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
		m = openSync(t, m, "alias/claude-opus")
		if _, cmd := m.Update(keyMsg(k)); !isQuit(cmd) {
			t.Errorf("%s should quit from the pick screen", k)
		}
	}
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = openSync(t, m, "alias/claude-opus")
	start := syncPicked(m)
	m = press(t, m, "down")
	if syncPicked(m) == start {
		t.Errorf("down should move the cursor off %s", start)
	}
	m = press(t, m, "up")
	if syncPicked(m) != start {
		t.Errorf("up should move it back to %s, got %s", start, syncPicked(m))
	}
	m = press(t, m, "esc")
	if sel, ok := m.selectedAlias(); m.aliases.phase != aliasesList || m.aliases.targetsID != "" || !ok || sel.ID != "alias/claude-opus" {
		t.Errorf("esc: phase = %d, targetsID = %q, cursor on %q", m.aliases.phase, m.aliases.targetsID, sel.ID)
	}
	m = openDiff(t, m, "alias/claude-opus", "alias/open-pro")
	next, cmd := m.Update(keyMsg("q"))
	m = next.(*model)
	if isQuit(cmd) || m.aliases.phase != aliasesSyncPick {
		t.Errorf("q on the diff should go back, not quit: phase = %d", m.aliases.phase)
	}
	m = press(t, m, "enter")
	if _, cmd := m.Update(keyMsg("ctrl+c")); !isQuit(cmd) {
		t.Error("ctrl+c should quit from the diff")
	}
}

// TestSyncKeysWhileBusyWriteNothing pins the busy rules: s waits for a read
// (the tab says it is reading), y on the diff writes nothing while a read is
// out, and while the write is out every key but ctrl+c is ignored on the diff
// (ctrl+c is held until the write reports). A second write over the first
// would race it.
func TestSyncKeysWhileBusyWriteNothing(t *testing.T) {
	tm := newTabMachine(t, syncTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = selectAlias(t, m, "alias/claude-opus")
	m.aliases.busy = true
	m = press(t, m, "s")
	if m.aliases.phase != aliasesList || m.aliases.status != aliasesReading {
		t.Errorf("s while busy: phase = %d, status = %q", m.aliases.phase, m.aliases.status)
	}
	m.aliases.busy, m.aliases.status = false, ""
	m = openDiff(t, m, "alias/claude-opus", "alias/open-pro")
	m.aliases.busy = true
	next, cmd := m.Update(keyMsg("y"))
	m = next.(*model)
	if cmd != nil || m.aliases.phase != aliasesSyncDiff || m.aliases.writing || m.aliases.status != aliasesReading {
		t.Errorf("y while busy: cmd = %v, phase = %d, writing = %v, status = %q", cmd != nil, m.aliases.phase, m.aliases.writing, m.aliases.status)
	}
	if tm.text(t) != syncTabRegistry {
		t.Error("y while busy wrote the registry")
	}
	m.aliases.writing = true
	for _, k := range []string{"q", "n", "esc", "y", "down"} {
		next, cmd := m.Update(keyMsg(k))
		m = next.(*model)
		if cmd != nil || m.aliases.phase != aliasesSyncDiff {
			t.Errorf("%s while writing: cmd = %v, phase = %d; want it ignored", k, cmd != nil, m.aliases.phase)
		}
	}
	next, cmd = m.Update(keyMsg("ctrl+c"))
	m = next.(*model)
	if cmd != nil || !m.quitPending {
		t.Error("ctrl+c while writing should be held until the write reports")
	}
	if tm.text(t) != syncTabRegistry {
		t.Error("keys while writing wrote the registry")
	}
}

// longSyncAlias is a 90-character alias id, longer than a 40-column terminal.
var longSyncAlias = "alias/open-" + strings.Repeat("l", 79)

// fitSyncRegistry is syncTabRegistry plus the 90-character model, an alias
// with the 90-character id that holds it, and a target id carrying a terminal
// escape, so the screens are fitted with registry text that cannot fit or
// must not be drawn raw.
var fitSyncRegistry = syncTabRegistry + `
[[models]]
id = "` + longTargetID + `"
family = "f"
provider_id = "openrouter"
model_name = "org/long"
tags = []

[[models]]
id = "openrouter/evil\u001b[31m"
family = "f"
provider_id = "openrouter"
model_name = "org/evil"
tags = []

[[aliases]]
id = "` + longSyncAlias + `"
targets = [
    { model = "` + longTargetID + `", order = 1 },
    { model = "openrouter/evil\u001b[31m", order = 2 },
    { model = "ollama/a", order = 3 },
]
`

// assertChangesShown fails when the diff screen asks its question while a
// changed line ("+", "-" or "~") or the shrink sentence is not drawn whole: y
// may only write what the person was shown.
func assertChangesShown(t *testing.T, m *model, w, h int) {
	t.Helper()
	v := flat(ansi.Strip(m.View()))
	if !strings.Contains(v, "Apply?[y/N]") {
		return
	}
	for _, l := range m.aliases.sync.diff.Lines {
		if l.Kind == modeladmin.SyncSame || l.Kind == modeladmin.SyncKept {
			continue
		}
		mark, text := syncDiffLine(l)
		if !strings.Contains(v, flat(mark+text)) {
			t.Errorf("%dx%d: the question is asked but %q is not drawn whole:\n%s", w, h, mark+text, m.View())
		}
	}
	if m.aliases.sync.wc.Shrinks && !strings.Contains(v, shrinkSentence(m)) {
		t.Errorf("%dx%d: the question is asked but the shrink sentence is not whole:\n%s", w, h, m.View())
	}
	if note := m.aliases.sync.override; note != "" && !strings.Contains(v, flat(note)) {
		t.Errorf("%dx%d: the question is asked but the override note is not whole:\n%s", w, h, m.View())
	}
}

// TestSyncScreensFitTheTerminal checks the pick and the diff screens at every
// size from 40x12 to 120x50: nothing taller or wider than the terminal, the
// 90-character ids wrapped whole where they are drawn (never cut at the edge),
// the question always on screen with every changed line and the shrink
// sentence whole, and no escape from an id reaching the view.
func TestSyncScreensFitTheTerminal(t *testing.T) {
	tm := newTabMachine(t, fitSyncRegistry)
	for _, sz := range tabSizes {
		w, h := sz[0], sz[1]
		m := aliasEditor(t, tm, defaultAliasMachine(), w, h)
		if m.aliases.loadErr != "" {
			t.Fatalf("fixture: %s", m.aliases.loadErr)
		}
		m = openSync(t, m, "alias/claude-opus")
		assertFits(t, "pick", m.View(), w, h)
		for i := 0; i < 12 && syncPicked(m) != longSyncAlias; i++ {
			m = press(t, m, "down")
			assertFits(t, "pick, moving", m.View(), w, h)
		}
		if syncPicked(m) != longSyncAlias {
			t.Fatalf("%dx%d: the long alias is not offered", w, h)
		}
		if !strings.Contains(flat(ansi.Strip(m.View())), longSyncAlias) {
			t.Errorf("%dx%d: the selected long id should be drawn whole:\n%s", w, h, m.View())
		}
		m = press(t, m, "enter")
		if m.aliases.phase != aliasesSyncDiff {
			t.Fatalf("%dx%d: want the diff, phase = %d, status = %q", w, h, m.aliases.phase, m.aliases.status)
		}
		assertFits(t, "diff", m.View(), w, h)
		v := m.View()
		if strings.Contains(v, "\x1b[31m") {
			t.Errorf("%dx%d: an escape in an id reached the view: %q", w, h, v)
		}
		if !strings.Contains(flat(ansi.Strip(v)), "Apply?[y/N]") {
			t.Errorf("%dx%d: the question must stay on screen:\n%s", w, h, v)
		}
		if h >= 24 && !strings.Contains(flat(ansi.Strip(v)), "+2:"+longTargetID) {
			t.Errorf("%dx%d: the long target should be drawn whole:\n%s", w, h, v)
		}
		if h == 12 && w == 40 && !strings.Contains(ansi.Strip(v), "… title not shown …") {
			t.Errorf("40x12: a diff taller than the screen should lose an unchanged part (here the title) behind one marker:\n%s", v)
		}
		assertChangesShown(t, m, w, h)
		m = press(t, m, "n", "esc")
		if m.aliases.phase != aliasesList {
			t.Fatalf("%dx%d: n then esc should reach the list, phase = %d", w, h, m.aliases.phase)
		}
		// The shrink sentence too.
		m = openDiff(t, m, "alias/claude-sonnet", "alias/open-flash")
		assertFits(t, "diff with the shrink sentence", m.View(), w, h)
		if !strings.Contains(flat(ansi.Strip(m.View())), "Apply?[y/N]") {
			t.Errorf("%dx%d: the question must stay on screen:\n%s", w, h, m.View())
		}
		assertChangesShown(t, m, w, h)
	}
}

// TestSyncScreensFollowARead pins a read that lands while a sync screen is
// open: when the alias is gone (or now a redirect) the screen gives way to the
// list with the targets screen's reason, the pick screen offers the sources of
// the new read with the cursor kept on its source, and the diff is planned
// again, so the question is never asked about a list an older read planned.
// A sync phase with no state at all (no sources) draws and takes keys without
// panicking.
func TestSyncScreensFollowARead(t *testing.T) {
	for name, c := range map[string]struct{ old, new, want string }{
		"removed":    {`id = "alias/claude-opus"`, `id = "alias/elsewhere"`, "alias/claude-opus was removed"},
		"a redirect": {"[[aliases]]\nid = \"alias/claude-opus\"\ntargets = [\n    { model = \"claude-opus-5-5\", order = 1 },\n    { model = \"ollama/a\", order = 2 },\n    { model = \"openrouter/x\", order = 3 },\n]\ncontext_window = 200000\n", "[[aliases]]\nid = \"alias/claude-opus\"\nredirect_to = \"alias/main\"\n", "alias/claude-opus is now a redirect"},
	} {
		for _, diff := range []bool{false, true} {
			tm := newTabMachine(t, syncTabRegistry)
			m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
			if diff {
				m = openDiff(t, m, "alias/claude-opus", "alias/open-pro")
			} else {
				m = openSync(t, m, "alias/claude-opus")
			}
			changed := strings.Replace(syncTabRegistry, c.old, c.new, 1)
			if changed == syncTabRegistry {
				t.Fatalf("%s: fixture text not found", name)
			}
			writeFileT(t, tm.registry, changed)
			m = runCmd(t, m, m.loadAliasesCmd())
			if m.aliases.phase != aliasesList || m.aliases.targetsID != "" {
				t.Errorf("%s (diff %v): want the list, phase = %d", name, diff, m.aliases.phase)
			}
			if v := flatView(m.View()); !strings.Contains(v, c.want) {
				t.Errorf("%s (diff %v): want %q:\n%s", name, diff, c.want, m.View())
			}
		}
	}
	// The pick screen keeps its source; the diff is planned again.
	tm := newTabMachine(t, syncTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = openSync(t, m, "alias/claude-opus")
	m = press(t, m, "down")
	was := syncPicked(m)
	m = runCmd(t, m, m.loadAliasesCmd())
	if m.aliases.phase != aliasesSyncPick || syncPicked(m) != was {
		t.Errorf("a read on the pick screen: phase = %d, picked %q, want %q", m.aliases.phase, syncPicked(m), was)
	}
	m = press(t, m, "esc")
	m = openDiff(t, m, "alias/claude-opus", "alias/open-pro")
	changed := strings.Replace(syncTabRegistry, "    { model = \"openrouter/y\", order = 2 },\n]\n", "    { model = \"openrouter/y\", order = 2 },\n    { model = \"openrouter/x\", order = 3 },\n]\n", 1)
	writeFileT(t, tm.registry, changed)
	m = runCmd(t, m, m.loadAliasesCmd())
	if v := ansi.Strip(m.View()); m.aliases.phase != aliasesSyncDiff || !strings.Contains(v, "~ 4:openrouter/x (was 3)") {
		t.Errorf("a read on the diff should plan it again: phase = %d\n%s", m.aliases.phase, v)
	}
	m = press(t, m, "y")
	if got, want := storedTargets(t, tm, "alias/claude-opus"), "claude-opus-5-5:1, ollama/b:2, ollama/c:2, y:3, x:4"; got != want {
		t.Errorf("y after the re-plan: stored = %q, want %q (status %q)", got, want, m.aliases.status)
	}
	// No state: draws, and keys neither panic nor write.
	for _, p := range []aliasesPhase{aliasesSyncPick, aliasesSyncDiff} {
		m := aliasEditor(t, tm, defaultAliasMachine(), 40, 12)
		m.aliases.phase, m.aliases.targetsID, m.aliases.sync = p, "alias/main", syncScreen{}
		assertFits(t, "empty sync phase", m.View(), 40, 12)
		m = press(t, m, "down", "up", "enter")
		assertFits(t, "empty sync phase, after keys", m.View(), 40, 12)
	}
}

// wideSyncRegistry is syncTabRegistry plus sixteen cloud models
// openrouter/s01..s16 and two aliases: alias/claude-wide holds the Claude
// subscription model, the sixteen at orders 2..17, then ollama/a and
// openrouter/x; alias/src-wide holds the sixteen at 1..16 and
// openrouter/small (131072). A sync of claude-wide from src-wide keeps sixteen
// "=" lines, adds small, removes a and x, and shrinks the window: three changed
// lines and a shrink sentence under a diff taller than a short terminal.
var wideSyncRegistry = func() string {
	var models, dest, src strings.Builder
	for i := 1; i <= 16; i++ {
		id := fmt.Sprintf("openrouter/s%02d", i)
		fmt.Fprintf(&models, "\n[[models]]\nid = %q\nfamily = \"f\"\nprovider_id = \"openrouter\"\nmodel_name = \"org/s%02d\"\ntags = []\n", id, i)
		fmt.Fprintf(&dest, "    { model = %q, order = %d },\n", id, i+1)
		fmt.Fprintf(&src, "    { model = %q, order = %d },\n", id, i)
	}
	return syncTabRegistry + models.String() + `
[[aliases]]
id = "alias/claude-wide"
targets = [
    { model = "claude-opus-5-5", order = 1 },
` + dest.String() + `    { model = "ollama/a", order = 18 },
    { model = "openrouter/x", order = 19 },
]

[[aliases]]
id = "alias/src-wide"
targets = [
` + src.String() + `    { model = "openrouter/small", order = 17 },
]
`
}()

// tallSyncAlias is a 45-character alias id: its title and its shrink sentence
// take several lines of a 40-column terminal.
var tallSyncAlias = "alias/claude-" + strings.Repeat("t", 32)

// tallSyncRegistry is syncTabRegistry plus alias tallSyncAlias (the
// subscription model, then ollama/a, openrouter/x and openrouter/big) and
// alias/src-six (a group of ollama/b and ollama/c, then openrouter/small): a
// sync of the first from the second changes six lines and shrinks the window,
// more than a 12-row terminal can show with the question.
var tallSyncRegistry = syncTabRegistry + `
[[aliases]]
id = "` + tallSyncAlias + `"
targets = [
    { model = "claude-opus-5-5", order = 1 },
    { model = "ollama/a", order = 2 },
    { model = "openrouter/x", order = 3 },
    { model = "openrouter/big", order = 4 },
]

[[aliases]]
id = "alias/src-six"
targets = [
    { model = "ollama/b", order = 1 },
    { model = "ollama/c", order = 1 },
    { model = "openrouter/small", order = 2 },
]
`

// shrinkSentence is the diff screen's shrink sentence for its plan, as drawn
// with the tab's session count, flattened for a search of a wrapped view.
func shrinkSentence(m *model) string {
	al := &m.aliases
	count := -1
	if al.sessErr == nil && al.sessions != nil {
		count = al.sessions[al.targetsID]
	}
	return flat(al.sync.wc.ShrinkSentence(al.targetsID, count) + ".")
}

// TestSyncDiffCutsOnlyUnchangedLines pins the short-terminal rule for a diff
// that fits once its unchanged lines go: at 40x12, 80x12 and 80x24 every "+",
// "-" and "~" line, the whole shrink sentence and the question stay on screen,
// the "=" lines give way behind one marker that counts them, and y writes. A
// cut from the middle (the old layout) hid changed lines under a question that
// still wrote them.
func TestSyncDiffCutsOnlyUnchangedLines(t *testing.T) {
	for _, sz := range [][2]int{{40, 12}, {80, 12}, {80, 24}} {
		w, h := sz[0], sz[1]
		tm := newTabMachine(t, wideSyncRegistry)
		m := aliasEditor(t, tm, defaultAliasMachine(), w, h)
		if m.aliases.loadErr != "" {
			t.Fatalf("fixture: %s", m.aliases.loadErr)
		}
		m = openDiff(t, m, "alias/claude-wide", "alias/src-wide")
		v := m.View()
		assertFits(t, "wide diff", v, w, h)
		plain := ansi.Strip(v)
		for _, want := range []string{"+ 18:openrouter/small", "- 18:ollama/a", "- 19:openrouter/x", "Apply? [y/N]", "unchanged lines not shown"} {
			if !strings.Contains(plain, want) {
				t.Errorf("%dx%d: the diff lacks %q:\n%s", w, h, want, plain)
			}
		}
		if !m.aliases.sync.wc.Shrinks {
			t.Fatalf("fixture: the sync should shrink the window")
		}
		if s := shrinkSentence(m); !strings.Contains(flat(plain), s) {
			t.Errorf("%dx%d: the shrink sentence %q is not whole:\n%s", w, h, s, plain)
		}
		if strings.Contains(plain, "enlarge") {
			t.Errorf("%dx%d: a diff that fits after the cut asks for a larger window:\n%s", w, h, plain)
		}
		m = press(t, m, "y")
		if got := storedTargets(t, tm, "alias/claude-wide"); !strings.HasSuffix(got, "s16:17, small:18") || strings.Contains(got, "ollama/a") {
			t.Errorf("%dx%d: y should write the sync: stored = %q (status %q)", w, h, got, m.aliases.status)
		}
	}
}

// TestSyncDiffTooSmallForItsChangesHoldsY pins the consent rule when even the
// changed lines, the shrink sentence and the question cannot fit: the screen
// says to enlarge the window and how many rows it needs (the height at which
// it asks, and one row less does not), does not ask
// "Apply? [y/N]", and y writes nothing and starts no write; any other key goes
// back to the pick screen. The same diff in a larger window is asked as usual.
// A person must never approve lines they could not see. The note fixture
// (the tall alias with its own window 200000, kept above openrouter/small's
// 131072) counts the override note among those lines (#812).
func TestSyncDiffTooSmallForItsChangesHoldsY(t *testing.T) {
	tallNote := strings.Replace(tallSyncRegistry, "    { model = \"openrouter/big\", order = 4 },\n]\n", "    { model = \"openrouter/big\", order = 4 },\n]\ncontext_window = 200000\n", 1)
	if tallNote == tallSyncRegistry {
		t.Fatal("fixture: the tall alias's targets not found")
	}
	for _, c := range []struct {
		reg  string
		w, h int
		note bool
	}{{tallSyncRegistry, 40, 12, false}, {tallSyncRegistry, 80, 12, false}, {tallNote, 40, 12, true}} {
		w, h := c.w, c.h
		tm := newTabMachine(t, c.reg)
		m := aliasEditor(t, tm, defaultAliasMachine(), w, h)
		if m.aliases.loadErr != "" {
			t.Fatalf("fixture: %s", m.aliases.loadErr)
		}
		m = openDiff(t, m, tallSyncAlias, "alias/src-six")
		if got := m.aliases.sync.override != ""; got != c.note {
			t.Fatalf("%dx%d: fixture: override note = %q, want one: %v", w, h, m.aliases.sync.override, c.note)
		}
		v := m.View()
		assertFits(t, "too-small diff", v, w, h)
		plain := flat(ansi.Strip(v))
		if strings.Contains(plain, "Apply?[y/N]") {
			t.Errorf("%dx%d: the question is asked over a diff that does not fit:\n%s", w, h, v)
		}
		if !strings.Contains(plain, flat("This diff does not fit this window: enlarge it to review and approve (needs")) {
			t.Errorf("%dx%d: the screen should say to enlarge the window:\n%s", w, h, v)
		}
		// The rows it names are the height at which the question is asked.
		var rows int
		if _, err := fmt.Sscanf(plain[strings.Index(plain, "(needs")+len("(needs"):], "%drows", &rows); err != nil {
			t.Fatalf("%dx%d: no row count in:\n%s", w, h, v)
		}
		for _, r := range []int{rows - 1, rows} {
			m = send(t, m, tea.WindowSizeMsg{Width: w, Height: r})
			asked := strings.Contains(flat(ansi.Strip(m.View())), "Apply?[y/N]")
			if asked != (r == rows) {
				t.Errorf("%dx%d: at %d rows (needs %d) the question asked = %v:\n%s", w, h, r, rows, asked, m.View())
			}
			assertChangesShown(t, m, w, r)
		}
		m = send(t, m, tea.WindowSizeMsg{Width: w, Height: h})
		next, cmd := m.Update(keyMsg("y"))
		m = next.(*model)
		if cmd != nil || m.aliases.writing || m.aliases.phase != aliasesSyncDiff {
			t.Errorf("%dx%d: y on a diff that does not fit: cmd = %v, writing = %v, phase = %d", w, h, cmd != nil, m.aliases.writing, m.aliases.phase)
		}
		if tm.text(t) != c.reg || m.registryChanged {
			t.Errorf("%dx%d: y wrote a diff the person could not see", w, h)
		}
		m = press(t, m, "n")
		if m.aliases.phase != aliasesSyncPick {
			t.Errorf("%dx%d: another key should go back to the pick screen, phase = %d", w, h, m.aliases.phase)
		}
	}
	// A larger window asks, with everything on screen.
	tm := newTabMachine(t, tallSyncRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 80, 24)
	m = openDiff(t, m, tallSyncAlias, "alias/src-six")
	plain := ansi.Strip(m.View())
	for _, want := range []string{"+ 2:ollama/b", "+ 2:ollama/c", "+ 3:openrouter/small", "- 2:ollama/a", "- 3:openrouter/x", "- 4:openrouter/big", "Apply? [y/N]"} {
		if !strings.Contains(plain, want) {
			t.Errorf("80x24: the diff lacks %q:\n%s", want, plain)
		}
	}
	if s := shrinkSentence(m); !strings.Contains(flat(plain), s) {
		t.Errorf("80x24: the shrink sentence %q is not whole:\n%s", s, plain)
	}
	m = press(t, m, "y")
	if got, want := storedTargets(t, tm, tallSyncAlias), "claude-opus-5-5:1, ollama/b:2, ollama/c:2, small:3"; got != want {
		t.Errorf("80x24: stored = %q, want %q (status %q)", got, want, m.aliases.status)
	}
}

// overrideNote is the override note a sync of claude-opus from open-flash
// leaves: the alias keeps its own 200000, above openrouter/small's 131072.
const overrideNote = "alias/claude-opus: 200,000 is above target openrouter/small at 131,072; a session may compact too late on it"

// TestSyncDiffShowsTheOverrideNoteBeforeY pins the override note on the diff
// (#812): a sync keeps the alias's own window, so a source whose target holds
// less (claude-opus at 200000 from open-flash's 131072) draws the note above
// the question, worked out over the resolved request, before anything is
// written; a sync whose window is at or below the derived one draws none. The
// person approves the sync, so the warning belongs before y, not only in the
// status after it.
func TestSyncDiffShowsTheOverrideNoteBeforeY(t *testing.T) {
	tm := newTabMachine(t, syncTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = openDiff(t, m, "alias/claude-opus", "alias/open-flash")
	v := flatView(m.View())
	note, q := strings.Index(v, overrideNote), strings.Index(v, "Apply? [y/N]")
	if note < 0 || q < 0 || note > q {
		t.Errorf("the note should be drawn above the question (note at %d, question at %d):\n%s", note, q, m.View())
	}
	if tm.text(t) != syncTabRegistry {
		t.Fatal("nothing may be written before y")
	}
	if m.aliases.sync.wc.Shrinks {
		t.Error("fixture: the sync keeps the alias's own window and must not shrink it")
	}
	// Below the derived window (262144 over open-pro's targets): no note.
	m = press(t, m, "n", "esc")
	m = openDiff(t, m, "alias/claude-opus", "alias/open-pro")
	if v := flatView(m.View()); strings.Contains(v, "is above") || m.aliases.sync.override != "" {
		t.Errorf("a window below the derived one draws no note:\n%s", m.View())
	}
	// At the derived window (131072 over open-flash's target): no note.
	at := strings.Replace(syncTabRegistry, "context_window = 200000", "context_window = 131072", 1)
	tm = newTabMachine(t, at)
	m = aliasEditor(t, tm, defaultAliasMachine(), 120, 24)
	m = openDiff(t, m, "alias/claude-opus", "alias/open-flash")
	if v := flatView(m.View()); strings.Contains(v, "is above") || m.aliases.sync.override != "" {
		t.Errorf("a window at the derived one draws no note:\n%s", m.View())
	}
}

// TestSyncDiffOverrideNoteFits pins the note as a line the cut never takes:
// at 40x12 and 80x24 the diff with the note fits the terminal, asks the
// question, and draws every changed line and the note whole (assertChangesShown).
// A note cut away under the question would be approved unseen.
func TestSyncDiffOverrideNoteFits(t *testing.T) {
	for _, sz := range [][2]int{{40, 12}, {80, 24}} {
		w, h := sz[0], sz[1]
		tm := newTabMachine(t, syncTabRegistry)
		m := aliasEditor(t, tm, defaultAliasMachine(), w, h)
		m = openDiff(t, m, "alias/claude-opus", "alias/open-flash")
		v := m.View()
		assertFits(t, "diff with the override note", v, w, h)
		plain := flat(ansi.Strip(v))
		if !strings.Contains(plain, "Apply?[y/N]") {
			t.Errorf("%dx%d: the question must stay on screen:\n%s", w, h, v)
		}
		if !strings.Contains(plain, flat(overrideNote)) {
			t.Errorf("%dx%d: the note is not whole:\n%s", w, h, v)
		}
		assertChangesShown(t, m, w, h)
	}
}

// TestSyncDiffMarksEachCutRunAndCountsEntries pins the cut's markers (#811):
// two runs of "=" lines split by a changed line each give way behind their
// own marker, at the place they were, and a marker counts the diff's lines it
// stands for, not the rows they took (a 90-character id wraps to two rows and
// is one line). One marker for both runs sat at the first and let the second
// vanish with nothing in its place, and a row count overstated the cut.
func TestSyncDiffMarksEachCutRunAndCountsEntries(t *testing.T) {
	tm := newTabMachine(t, syncTabRegistry)
	m := aliasEditor(t, tm, defaultAliasMachine(), 80, 10)
	al := &m.aliases
	al.phase, al.targetsID = aliasesSyncDiff, "alias/claude-opus"
	al.sync = syncScreen{sources: []string{"alias/open-pro"}, src: "alias/open-pro", diff: modeladmin.SyncDiff{
		Lines: []modeladmin.SyncLine{
			{Kind: modeladmin.SyncKept, Model: "claude-opus-5-5", Order: 1},
			{Kind: modeladmin.SyncAdded, Model: "ollama/b", Order: 2},
			{Kind: modeladmin.SyncSame, Model: longTargetID, Order: 3},
			{Kind: modeladmin.SyncSame, Model: "openrouter/s02", Order: 4},
			{Kind: modeladmin.SyncRemoved, Model: "ollama/a", Order: 5},
			{Kind: modeladmin.SyncSame, Model: "openrouter/s03", Order: 6},
			{Kind: modeladmin.SyncSame, Model: "openrouter/s04", Order: 7},
			{Kind: modeladmin.SyncSame, Model: "openrouter/s05", Order: 8},
			{Kind: modeladmin.SyncAdded, Model: "openrouter/small", Order: 9},
		},
		Changed: true,
	}}
	msg, approvable := m.syncDiffLayout()
	want := []string{
		"Sync alias/claude-opus from alias/open-pro",
		"= 1:claude-opus-5-5 (kept)",
		"+ 2:ollama/b",
		"… 2 unchanged lines not shown …",
		"- 5:ollama/a",
		"… 3 unchanged lines not shown …",
		"+ 9:openrouter/small",
		"Apply? [y/N]",
	}
	if got := strings.Split(ansi.Strip(msg), "\n"); !approvable || strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("approvable = %v, diff:\n%s\nwant:\n%s", approvable, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	assertFits(t, "two cut runs", m.View(), 80, 10)
}

// TestSyncDiffTooSmallFrameKeepsItsSentence pins the "does not fit" frame at
// very short heights (#811, seen at 40x6): the frame is never cut in its
// middle, so the opening sentence (or its short form) and the row count stay
// whole, and the title is drawn whole, source id included, or not at all; at
// 40x6 both fit. The generic cut used to keep half the title and the end of
// the sentence, so the screen named neither the sync nor what was wrong.
func TestSyncDiffTooSmallFrameKeepsItsSentence(t *testing.T) {
	for _, c := range []struct{ reg, dest, src string }{
		{tallSyncRegistry, tallSyncAlias, "alias/src-six"},
		{wideSyncRegistry, "alias/claude-wide", "alias/src-wide"},
	} {
		tm := newTabMachine(t, c.reg)
		m := aliasEditor(t, tm, defaultAliasMachine(), 120, 40)
		m = openDiff(t, m, c.dest, c.src)
		title := flat("Sync " + c.dest + " from " + c.src)
		for h := 3; h <= 12; h++ {
			m = send(t, m, tea.WindowSizeMsg{Width: 40, Height: h})
			v := m.View()
			assertFits(t, "too-small frame", v, 40, h)
			plain := flat(ansi.Strip(v))
			if strings.Contains(plain, "Apply?[y/N]") {
				continue
			}
			if strings.Contains(plain, "linesnotshown") {
				t.Errorf("40x%d: the frame is cut:\n%s", h, v)
			}
			if !strings.Contains(plain, flat("This diff does not fit this window: enlarge it to review and approve (needs")) && !strings.Contains(plain, flat("Enlarge to review (needs")) {
				t.Errorf("40x%d: the opening sentence is not whole:\n%s", h, v)
			}
			var rows int
			if i := strings.Index(plain, "(needs"); i < 0 {
				t.Errorf("40x%d: no row count:\n%s", h, v)
			} else if _, err := fmt.Sscanf(plain[i+len("(needs"):], "%drows)", &rows); err != nil {
				t.Errorf("40x%d: the row count is not whole:\n%s", h, v)
			}
			if strings.Contains(plain, "Sync") && !strings.Contains(plain, title) {
				t.Errorf("40x%d: the title is drawn in part:\n%s", h, v)
			}
			if h == 6 && !strings.Contains(plain, title) {
				t.Errorf("40x6: the title should be drawn whole:\n%s", v)
			}
			if !strings.Contains(plain, "anykeybutyback") {
				t.Errorf("40x%d: the hint should say any key but y goes back:\n%s", h, v)
			}
		}
	}
}

// TestSyncDiffTooSmallHintsSayAnyKeyGoesBack pins every width's hint for a
// diff that does not fit (#811): each variant says that any key but y goes
// back. The narrow ones said only "esc back", as if other keys did nothing.
func TestSyncDiffTooSmallHintsSayAnyKeyGoesBack(t *testing.T) {
	for _, h := range syncDiffTooSmallHints {
		if !strings.Contains(h, "but y") {
			t.Errorf("hint %q does not say any key but y goes back", h)
		}
	}
}
