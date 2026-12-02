package modeleditor

import (
	"os"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
)

// shrinkEditor is the Models tab over aliasTabRegistry (alias/main over big
// at 262144; alias/pair over big and small, so 131072), its Aliases deps
// answering sessions, with the edit form open on Context of id.
func shrinkEditor(t *testing.T, tm *tabMachine, sessions map[string]int, id string) *model {
	t.Helper()
	m := modelsEditor(t, tm, 120, 30)
	m.opts.Aliases = (&aliasMachine{sessions: sessions}).deps()
	m = keys(t, selectModel(t, m, id), "enter")
	return keys(t, moveTo(t, m, mfContext), "ctrl+u")
}

// TestModelFormWindowShrinkAsksFirst pins #808 in the Models tab: a Context
// save that makes an alias's window smaller shows the alias commands'
// sentence (with the alias's client sessions) and writes nothing until y;
// any other key goes back to the form with nothing written. Before #808 one
// keystroke shrank every alias over the model, and the sessions on it, with
// no word.
func TestModelFormWindowShrinkAsksFirst(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := typeText(t, shrinkEditor(t, tm, map[string]int{"alias/pair": 2}, "openrouter/small"), "32768")
	m = keys(t, m, "ctrl+s")
	want := "Changing openrouter/small's context window makes 1 alias window(s) smaller: alias/pair's context window would go from 131,072 to 32,768 tokens; 2 client session(s) use it and keep the window they launched with Save it anyway? [y/N]"
	if m.models.phase != modelsConfirm || !strings.Contains(flatView(m.View()), want) {
		t.Fatalf("want the question %q, view:\n%s", want, m.View())
	}
	if tm.text(t) != aliasTabRegistry || m.registryChanged {
		t.Fatal("the question must come before any write")
	}
	m = keys(t, m, "n")
	if m.models.phase != modelsForm || m.models.form == nil || m.models.form.saving || tm.text(t) != aliasTabRegistry {
		t.Fatalf("n must go back to the form and write nothing (phase %d)", m.models.phase)
	}
	m = keys(t, m, "ctrl+s")
	if m.models.phase != modelsConfirm {
		t.Fatalf("ctrl+s should ask again; phase = %d", m.models.phase)
	}
	m = keys(t, m, "y")
	if m.models.phase != modelsList || !m.registryChanged || !strings.Contains(tm.text(t), "context_window = 32768") {
		t.Fatalf("y should write; phase %d, registry:\n%s", m.models.phase, tm.text(t))
	}
}

// TestModelFormWindowWithNoShrinkWritesAtOnce pins that an edit that shrinks
// no alias writes on ctrl+s as before #808: a raise, and a model no alias
// targets.
func TestModelFormWindowWithNoShrinkWritesAtOnce(t *testing.T) {
	for _, c := range []struct{ id, typed string }{
		{"openrouter/small", "500000"},
		{"openrouter/unknown", "1000"},
	} {
		tm := newTabMachine(t, aliasTabRegistry)
		m := keys(t, typeText(t, shrinkEditor(t, tm, nil, c.id), c.typed), "ctrl+s")
		if m.models.phase != modelsList || !strings.Contains(tm.text(t), "context_window = "+c.typed) {
			t.Errorf("%s to %s: phase %d, want a write with no question", c.id, c.typed, m.models.phase)
		}
	}
}

// TestModelFormWindowShrinkGuardRefusesAChange pins the in-lock re-check
// the form's write carries (modeladmin.ModelShrinkGuard): the registry
// changes while the question is on screen, so y meets a shrink other than
// the one asked about; the form shows the "rerun" refusal and nothing is
// written. Then the rerun it asks for works from the form: ctrl+s asks again
// with the registry's numbers as they are now, y writes, and the tab's own
// config has caught up. Without that the form asked with the stale numbers
// and every y was refused again until the user left the form.
func TestModelFormWindowShrinkGuardRefusesAChange(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := keys(t, typeText(t, shrinkEditor(t, tm, nil, "openrouter/small"), "32768"), "ctrl+s")
	if m.models.phase != modelsConfirm {
		t.Fatalf("phase = %d, want the question", m.models.phase)
	}
	changed := strings.Replace(aliasTabRegistry, "context_window = 262144", "context_window = 100000", 1)
	if err := os.WriteFile(tm.registry, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	m = keys(t, m, "y")
	if f := m.models.form; f == nil || !strings.Contains(f.err, "changed since the check; nothing was changed, rerun") {
		t.Fatalf("want the re-check refusal in the form; form %+v", m.models.form)
	}
	if tm.text(t) != changed {
		t.Error("a refused re-check wrote the registry")
	}
	if i := slices.IndexFunc(m.models.cfg.Models, func(mm config.Model) bool { return mm.ID == "openrouter/big" }); i < 0 || m.models.cfg.Models[i].ContextWindow != 100000 {
		t.Error("a refused re-check should re-read the registry so the tab's config catches up")
	}
	m = keys(t, m, "ctrl+s")
	want := "alias/pair's context window would go from 100,000 to 32,768 tokens"
	if m.models.phase != modelsConfirm || !strings.Contains(flatView(m.View()), want) {
		t.Fatalf("the rerun should ask with the registry's numbers %q, view:\n%s", want, m.View())
	}
	m = keys(t, m, "y")
	if m.models.phase != modelsList || !strings.Contains(tm.text(t), "context_window = 32768") {
		t.Fatalf("y on the rerun should write; phase %d, view:\n%s\nregistry:\n%s", m.models.phase, m.View(), tm.text(t))
	}
}

// TestModelFormWindowShrinkJudgesTheRegistryNow pins that the question is
// judged on the registry as it is when ctrl+s is pressed, not on the config
// the tab read when it opened: a window changed meanwhile is named with its
// current numbers, and an alias that came to target the model meanwhile is
// asked about rather than refused by the write's re-check. Judging the tab's
// cached config named a stale old window and, when the cache had no shrink,
// sent the write with nothing approved, which the re-check refused on every
// save.
func TestModelFormWindowShrinkJudgesTheRegistryNow(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := typeText(t, shrinkEditor(t, tm, nil, "openrouter/small"), "32768")
	changed := strings.Replace(aliasTabRegistry, "context_window = 262144", "context_window = 100000", 1)
	if err := os.WriteFile(tm.registry, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	m = keys(t, m, "ctrl+s")
	want := "alias/pair's context window would go from 100,000 to 32,768 tokens"
	if m.models.phase != modelsConfirm || !strings.Contains(flatView(m.View()), want) {
		t.Fatalf("want the question with the registry's numbers %q, view:\n%s", want, m.View())
	}
	m = keys(t, m, "y")
	if m.models.phase != modelsList || !strings.Contains(tm.text(t), "context_window = 32768") {
		t.Fatalf("y should write; phase %d, view:\n%s", m.models.phase, m.View())
	}

	tm = newTabMachine(t, aliasTabRegistry)
	m = typeText(t, shrinkEditor(t, tm, nil, "openrouter/unknown"), "1000")
	added := aliasTabRegistry + `
[[aliases]]
id = "alias/late"
targets = [
    { model = "openrouter/unknown", order = 1 },
]
`
	if err := os.WriteFile(tm.registry, []byte(added), 0o600); err != nil {
		t.Fatal(err)
	}
	m = keys(t, m, "ctrl+s")
	want = "alias/late's context window would go from 262,144* to 1,000 tokens" // * the default
	if m.models.phase != modelsConfirm || !strings.Contains(flatView(m.View()), want) {
		t.Fatalf("an alias added since the tab read the registry should be asked about (%q); phase %d, view:\n%s", want, m.models.phase, m.View())
	}
	if tm.text(t) != added {
		t.Fatal("the question must come before any write")
	}
	m = keys(t, m, "y")
	if m.models.phase != modelsList || !strings.Contains(tm.text(t), "context_window = 1000") {
		t.Fatalf("y should write; phase %d, view:\n%s", m.models.phase, m.View())
	}
}

// TestModelFormQuitWhileShrinkIsCheckedQuits pins that a quit typed while
// the save is still reading the registry and the sessions (the write is
// held as in flight) ends the program once the question would be shown:
// nothing was written, and nothing is left to wait for or to read.
func TestModelFormQuitWhileShrinkIsCheckedQuits(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	m := typeText(t, shrinkEditor(t, tm, nil, "openrouter/small"), "32768")
	next, cmd := m.Update(keyMsg("ctrl+s"))
	m = next.(*model)
	if cmd == nil {
		t.Fatal("ctrl+s should return the save's command")
	}
	next, _ = m.Update(keyMsg("ctrl+c"))
	m = next.(*model)
	if !m.quitPending {
		t.Fatal("a quit during the save's read should be held for it")
	}
	ask, ok := cmd().(modelShrinkAskMsg)
	if !ok {
		t.Fatalf("the save's command should ask about the shrink")
	}
	_, quit := m.Update(ask)
	if quit == nil {
		t.Fatal("the held quit should end the program when the question comes back")
	}
	if _, isQuit := quit().(tea.QuitMsg); !isQuit || m.quitPending || tm.text(t) != aliasTabRegistry {
		t.Fatal("want tea.Quit, the quit no longer pending, and nothing written")
	}
}
