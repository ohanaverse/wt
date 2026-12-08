package modeleditor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profileadmin"
	"github.com/ohanaverse/local-ai-setup/wt/internal/slotedit"
)

// autoFixture is a profiles.toml with automatic profiles on, two valid
// entries and one copilot entry that uses env, which copilot does not
// accept.
const autoFixture = `# hand-written automatic profiles
enabled = true

# local runs think less
[[profiles]]
agent = "claude"
match = "location"
location = "local"
env = { MAX_THINKING_TOKENS = "0" }

[[profiles]]
agent = "codex"
match = "provider"
provider = "ollama"
args = ["-c", "model_reasoning_effort=low"]

[[profiles]]
agent = "copilot"
match = "model"
model = "ollama/qwen3:8b"
env = { X = "1" }
`

// slotFixture is a slot-profiles.toml with one usable claude profile.
const slotFixture = `# slot profiles
[[profile]]
name    = "pair"
agent   = "claude"
default = "sonnet"

[profile.slots]
sonnet = "openrouter/anthropic--claude-sonnet-4.5-thinking"
haiku  = "omlx/Qwen3.8-27B-Instruct-MLX-6bit"
`

// profileMachine is the two profile tabs' throwaway machine: the two files
// in a test directory, read and written through profileadmin (the real
// mtime guard), with every read and write counted.
type profileMachine struct {
	autoPath, slotPath    string
	autoLoads, slotLoads  int
	autoSaves, slotSaves  int
	autoWrites, slotWrite int // saves that returned no error
}

func newProfileMachine(t *testing.T, auto, slots string) *profileMachine {
	t.Helper()
	dir := t.TempDir()
	pm := &profileMachine{autoPath: filepath.Join(dir, "profiles.toml"), slotPath: filepath.Join(dir, "slot-profiles.toml")}
	if auto != "" {
		writeFileT(t, pm.autoPath, auto)
	}
	if slots != "" {
		writeFileT(t, pm.slotPath, slots)
	}
	return pm
}

func (pm *profileMachine) profilesDeps() ProfilesDeps {
	return ProfilesDeps{
		Load: func() (profileadmin.File, error) {
			pm.autoLoads++
			return profileadmin.Read(pm.autoPath)
		},
		Save: func(mtime time.Time, edit func([]byte) ([]byte, error)) (string, error) {
			pm.autoSaves++
			b, err := profileadmin.SaveAuto(pm.autoPath, mtime, edit)
			if err == nil {
				pm.autoWrites++
			}
			return b, err
		},
	}
}

func (pm *profileMachine) slotDeps() SlotProfilesDeps {
	return SlotProfilesDeps{
		Load: func() (profileadmin.File, error) {
			pm.slotLoads++
			return profileadmin.Read(pm.slotPath)
		},
		Save: func(mtime time.Time, edit func([]byte) ([]byte, error), o slotedit.Options) (string, error) {
			pm.slotSaves++
			b, err := profileadmin.SaveSlots(pm.slotPath, mtime, edit, o)
			if err == nil {
				pm.slotWrite++
			}
			return b, err
		},
	}
}

// profilesEditor is the editor in a terminal of the given size, opened on
// start (TabProfiles or TabSlotProfiles) with its first read delivered.
func profilesEditor(t *testing.T, tm *tabMachine, pm *profileMachine, start Tab, width, height int) *model {
	t.Helper()
	cfg, _ := tm.deps().Load()
	m := newModel(testTheme(), cfg, nil)
	m.home = testUserHome
	m.opts = Options{StartTab: start, Models: tm.deps(), Profiles: pm.profilesDeps(), SlotProfiles: pm.slotDeps()}
	m.tab = start
	m = send(t, m, tea.WindowSizeMsg{Width: width, Height: height})
	m = runCmd(t, m, m.Init())
	return m
}

// pkeys delivers keys on the profile tabs: inside a form only ctrl+s and
// enter start a command worth running (a typed character returns a cursor
// blink that sleeps).
func pkeys(t *testing.T, m *model, ks ...string) *model {
	t.Helper()
	for _, k := range ks {
		inForm := (m.tab == TabProfiles && m.profiles.phase == profilesForm) || (m.tab == TabSlotProfiles && m.slots.phase == slotsForm)
		if inForm && k != "ctrl+s" && k != "enter" {
			next, _ := m.Update(keyMsg(k))
			m = next.(*model)
			continue
		}
		m = send(t, m, keyMsg(k))
	}
	return m
}

// ptype types s into the focused field of a profile form.
func ptype(t *testing.T, m *model, s string) *model {
	t.Helper()
	for _, r := range s {
		next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = next.(*model)
	}
	return m
}

func readFileT(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestProfilesTabListsRows pins the Profiles tab's table: the file's enabled
// switch above it, and one row per [[profiles]] entry with its agent, its
// match and value, its mechanisms in short and whether it passes the agents'
// checks; the selected broken entry's problem is spelled out under it.
func TestProfilesTabListsRows(t *testing.T) {
	tm := newTabMachine(t, tabRegistry)
	pm := newProfileMachine(t, autoFixture, "")
	m := profilesEditor(t, tm, pm, TabProfiles, 100, 24)
	view := ansi.Strip(m.View())
	for _, want := range []string{"[Profiles]", "automatic profiles: on", "AGENT", "MATCH", "MECHANISMS",
		"claude", "location=local", "env", "codex", "provider=ollama", "args", "copilot", "model=ollama/qwen3:8b", "error"} {
		if !strings.Contains(view, want) {
			t.Errorf("the tab lacks %q:\n%s", want, view)
		}
	}
	if pm.autoLoads != 1 {
		t.Errorf("loads = %d, want 1", pm.autoLoads)
	}
	m = pkeys(t, m, "down", "down")
	if !strings.Contains(flatView(m.View()), "does not support mechanism") {
		t.Errorf("the selected broken entry's problem should be shown:\n%s", m.View())
	}

	// A file that is not there is an empty table that says how to add one.
	pm = newProfileMachine(t, "", "")
	m = profilesEditor(t, tm, pm, TabProfiles, 100, 24)
	if v := ansi.Strip(m.View()); !strings.Contains(v, "automatic profiles: on") || !strings.Contains(v, "n adds one") {
		t.Errorf("a missing file should read as on, with none defined:\n%s", v)
	}
}

// TestProfilesTabSaveRefusedWhenChanged pins the mtime guard: the tab keeps
// the file's modification time from its read, and a save after another
// program changed the file is refused with a message that says so, the file
// is read again, and nothing is written over the other program's change.
// Both write paths are held: the e toggle and the edit form.
func TestProfilesTabSaveRefusedWhenChanged(t *testing.T) {
	tm := newTabMachine(t, tabRegistry)
	pm := newProfileMachine(t, autoFixture, "")
	m := profilesEditor(t, tm, pm, TabProfiles, 100, 24)

	outside := strings.Replace(autoFixture, `agent = "codex"`, `agent = "opencode"`, 1)
	changeBehind := func() {
		t.Helper()
		writeFileT(t, pm.autoPath, outside)
		later := time.Now().Add(time.Hour)
		if err := os.Chtimes(pm.autoPath, later, later); err != nil {
			t.Fatal(err)
		}
	}
	changeBehind()
	m = pkeys(t, m, "e")
	if pm.autoSaves != 1 || pm.autoWrites != 0 {
		t.Fatalf("saves = %d writes = %d, want one refused save", pm.autoSaves, pm.autoWrites)
	}
	if got := readFileT(t, pm.autoPath); got != outside {
		t.Fatalf("the refused toggle wrote the file:\n%s", got)
	}
	view := flatView(m.View())
	if !strings.Contains(view, "not saved") || !strings.Contains(view, "changed since") || !strings.Contains(view, "read again") {
		t.Errorf("the refusal should say the file changed and was read again:\n%s", m.View())
	}
	if pm.autoLoads != 2 || !strings.Contains(ansi.Strip(m.View()), "opencode") {
		t.Errorf("the tab should have read the file again (loads = %d):\n%s", pm.autoLoads, m.View())
	}

	// The edit form: open the first entry, change its value, have the file
	// change behind it, save.
	m = pkeys(t, m, "up", "up", "enter")
	if m.profiles.phase != profilesForm {
		t.Fatalf("enter should open the edit form:\n%s", m.View())
	}
	changeBehind2 := strings.Replace(outside, `location = "local"`, `location = "cloud"`, 1)
	m = ptype(t, m, "x")
	writeFileT(t, pm.autoPath, changeBehind2)
	later := time.Now().Add(2 * time.Hour)
	if err := os.Chtimes(pm.autoPath, later, later); err != nil {
		t.Fatal(err)
	}
	m = pkeys(t, m, "ctrl+s")
	if got := readFileT(t, pm.autoPath); got != changeBehind2 {
		t.Fatalf("the refused form save wrote the file:\n%s", got)
	}
	if m.profiles.phase != profilesList || pm.autoLoads != 3 || !strings.Contains(flatView(m.View()), "changed since") {
		t.Errorf("the form should close with the refusal and the file read again (phase %d, loads %d):\n%s", m.profiles.phase, pm.autoLoads, m.View())
	}
	if !strings.Contains(ansi.Strip(m.View()), "location=cloud") {
		t.Errorf("the table should show the file as it is now:\n%s", m.View())
	}
}

// TestProfilesTabEditsAddsTogglesAndRemoves walks each write of the tab over
// the real file: e switches enabled, n adds an entry, enter edits one, d asks
// and y removes one; comments survive and a backup is written.
func TestProfilesTabEditsAddsTogglesAndRemoves(t *testing.T) {
	tm := newTabMachine(t, tabRegistry)
	pm := newProfileMachine(t, autoFixture, "")
	m := profilesEditor(t, tm, pm, TabProfiles, 100, 24)

	m = pkeys(t, m, "e")
	if got := readFileT(t, pm.autoPath); !strings.Contains(got, "enabled = false") || !strings.Contains(got, "# local runs think less") {
		t.Fatalf("e should switch the file off, comments kept:\n%s", got)
	}
	if !strings.Contains(ansi.Strip(m.View()), "automatic profiles: off") {
		t.Errorf("the tab should show off:\n%s", m.View())
	}

	// Add.
	m = pkeys(t, m, "n")
	m = ptype(t, m, "opencode")
	m = pkeys(t, m, "tab")
	m = ptype(t, m, "provider")
	m = pkeys(t, m, "tab")
	m = ptype(t, m, "openrouter")
	m = pkeys(t, m, "tab")
	m = ptype(t, m, "OPENCODE_X=1")
	m = pkeys(t, m, "ctrl+s")
	got := readFileT(t, pm.autoPath)
	if !strings.Contains(got, `agent = "opencode"`) || !strings.Contains(got, `provider = "openrouter"`) || !strings.Contains(got, `OPENCODE_X = "1"`) {
		t.Fatalf("the add should append the entry:\n%s\n%s", got, m.View())
	}
	if m.profiles.phase != profilesList {
		t.Errorf("a saved add goes back to the list:\n%s", m.View())
	}

	// An add the agents' checks refuse stays in the form with the reason.
	m = pkeys(t, m, "n")
	m = ptype(t, m, "shell")
	m = pkeys(t, m, "tab")
	m = ptype(t, m, "location")
	m = pkeys(t, m, "tab")
	m = ptype(t, m, "local")
	m = pkeys(t, m, "tab")
	m = ptype(t, m, "A=1")
	writes := pm.autoWrites
	m = pkeys(t, m, "ctrl+s")
	if m.profiles.phase != profilesForm || pm.autoWrites != writes || !strings.Contains(flatView(m.View()), "does not support mechanism") {
		t.Fatalf("a refused add should keep the form with the reason:\n%s", m.View())
	}
	m = pkeys(t, m, "esc")

	// Edit the codex entry's value.
	m = pkeys(t, m, "up", "up", "up", "up", "down")
	m = pkeys(t, m, "enter")
	if f := m.profiles.form; f == nil || !f.edit {
		t.Fatalf("enter should open the edit form:\n%s", m.View())
	}
	m.profiles.form.cursor = pfValue
	m.focusProfileField()
	m = pkeys(t, m, "ctrl+u")
	m = ptype(t, m, "omlx")
	m = pkeys(t, m, "ctrl+s")
	if got := readFileT(t, pm.autoPath); !strings.Contains(got, `provider = "omlx"`) || !strings.Contains(got, `args = ["-c", "model_reasoning_effort=low"]`) {
		t.Fatalf("the edit should change the value and keep the args:\n%s\n%s", got, m.View())
	}

	// Remove the copilot entry: d asks, n keeps it, d then y removes it.
	m = pkeys(t, m, "down", "d")
	if m.profiles.phase != profilesRemove {
		t.Fatalf("d should ask:\n%s", m.View())
	}
	m = pkeys(t, m, "n")
	if got := readFileT(t, pm.autoPath); !strings.Contains(got, `agent = "copilot"`) {
		t.Fatal("n must not remove")
	}
	m = pkeys(t, m, "d", "y")
	if got := readFileT(t, pm.autoPath); strings.Contains(got, `agent = "copilot"`) {
		t.Fatalf("y should remove the entry:\n%s", got)
	}
	if m.registryChanged {
		t.Error("a profile write is not a registry change")
	}
}

// TestProfilesTabEditOfABrokenEntryShowsItsProblem pins the form over an
// entry that already fails the agents' checks: the form names the problem,
// and a save that leaves it failing is refused, nothing written.
func TestProfilesTabEditOfABrokenEntryShowsItsProblem(t *testing.T) {
	tm := newTabMachine(t, tabRegistry)
	pm := newProfileMachine(t, autoFixture, "")
	m := profilesEditor(t, tm, pm, TabProfiles, 100, 30)
	m = pkeys(t, m, "down", "down", "enter")
	if !strings.Contains(flatView(m.View()), "does not support mechanism") {
		t.Fatalf("the form should name the entry's problem:\n%s", m.View())
	}
	m.profiles.form.cursor = pfValue
	m.focusProfileField()
	m = ptype(t, m, "-2")
	m = pkeys(t, m, "ctrl+s")
	if pm.autoWrites != 0 || m.profiles.phase != profilesForm || !strings.Contains(flatView(m.View()), "not saved") {
		t.Errorf("a save that leaves the entry broken should be refused in the form (writes %d):\n%s", pm.autoWrites, m.View())
	}
}

// TestSlotProfilesTabListsRows pins the Slot profiles tab's table: each
// [[profile]] with its name, agent, default and slots.
func TestSlotProfilesTabListsRows(t *testing.T) {
	tm := newTabMachine(t, tabRegistry)
	pm := newProfileMachine(t, "", slotFixture)
	m := profilesEditor(t, tm, pm, TabSlotProfiles, 120, 24)
	view := ansi.Strip(m.View())
	for _, want := range []string{"[Slot profiles]", "NAME", "AGENT", "DEFAULT", "SLOTS", "pair", "claude", "sonnet", "haiku=omlx/Qwen3.8-27B-Instruct-MLX-6bit", "ok"} {
		if !strings.Contains(view, want) {
			t.Errorf("the tab lacks %q:\n%s", want, view)
		}
	}
}

// TestSlotProfilesTabAddFormValidatesModelID pins the slot form's model ids:
// an id that is not a model or alias of the host registry is refused in the
// form, naming it, and nothing is written; a registry id is written.
func TestSlotProfilesTabAddFormValidatesModelID(t *testing.T) {
	tm := newTabMachine(t, tabRegistry)
	pm := newProfileMachine(t, "", "")
	m := profilesEditor(t, tm, pm, TabSlotProfiles, 100, 24)
	m = pkeys(t, m, "n")
	m = ptype(t, m, "fast")
	m = pkeys(t, m, "tab")
	m = ptype(t, m, "sonnet=ollama/nope")
	m = pkeys(t, m, "ctrl+s")
	if pm.slotSaves != 0 {
		t.Errorf("an unknown id must not reach the write (saves = %d)", pm.slotSaves)
	}
	if _, err := os.Stat(pm.slotPath); err == nil {
		t.Error("nothing may be written")
	}
	view := flatView(m.View())
	if m.slots.phase != slotsForm || !strings.Contains(view, "ollama/nope") || !strings.Contains(view, "registry") {
		t.Fatalf("the form should refuse the id, naming it and the registry:\n%s", m.View())
	}
	m = pkeys(t, m, "ctrl+u")
	m = ptype(t, m, "sonnet=openrouter/anthropic--claude-sonnet-4.5-thinking")
	m = pkeys(t, m, "ctrl+s")
	got := readFileT(t, pm.slotPath)
	if !strings.Contains(got, `name    = "fast"`) || !strings.Contains(got, `sonnet = "openrouter/anthropic--claude-sonnet-4.5-thinking"`) {
		t.Fatalf("the add should write the profile:\n%s\n%s", got, m.View())
	}
	if m.slots.phase != slotsList || !strings.Contains(ansi.Strip(m.View()), "fast") {
		t.Errorf("a saved add goes back to the table with the row:\n%s", m.View())
	}
}

// TestSlotProfilesTabLocksControlCharacterFields pins that the slot form
// locks a field whose value in the file holds a control character (the
// default, and the slots when a slot name holds one), as the Profiles form
// does: the text input drops control characters from what it is given, so an
// editable field would show a different value and a save would silently
// rewrite it. The file keeps the raw bytes after a save attempt.
func TestSlotProfilesTabLocksControlCharacterFields(t *testing.T) {
	const raw = `# slot profiles
[[profile]]
name    = "odd"
agent   = "claude"
default = "son\u001bnet"

[profile.slots]
sonnet = "openrouter/anthropic--claude-sonnet-4.5-thinking"
"ha\u001biku" = "omlx/Qwen3.8-27B-Instruct-MLX-6bit"
`
	tm := newTabMachine(t, tabRegistry)
	pm := newProfileMachine(t, "", raw)
	m := profilesEditor(t, tm, pm, TabSlotProfiles, 120, 24)
	m = pkeys(t, m, "enter")
	f := m.slots.form
	if f == nil || !f.edit {
		t.Fatalf("enter should open the edit form:\n%s", m.View())
	}
	for _, field := range []int{sfDefault, sfSlots} {
		if f.editable(field) {
			t.Errorf("field %d (%s) is editable; its value holds a control character", field, slotFormLabels[field])
		}
	}
	if !f.editable(sfEnv) || !f.editable(sfContext) {
		t.Error("the fields without a control character should stay editable")
	}
	m = pkeys(t, m, "ctrl+s")
	if got := readFileT(t, pm.slotPath); got != raw {
		t.Errorf("the file changed:\n%q\nwant\n%q", got, raw)
	}
}

// TestSlotProfilesTabEditAndRemove walks the slot tab's edit and remove: an
// edit changes a slot and the default in place, a removal asks first; and a
// save after the file changed behind the tab is refused, the file read again.
func TestSlotProfilesTabEditAndRemove(t *testing.T) {
	tm := newTabMachine(t, tabRegistry)
	pm := newProfileMachine(t, "", slotFixture)
	m := profilesEditor(t, tm, pm, TabSlotProfiles, 120, 24)
	m = pkeys(t, m, "enter")
	f := m.slots.form
	if f == nil || !f.edit {
		t.Fatalf("enter should open the edit form:\n%s", m.View())
	}
	f.cursor = sfDefault
	m.focusSlotField()
	m = pkeys(t, m, "ctrl+u")
	m = ptype(t, m, "haiku")
	m = pkeys(t, m, "ctrl+s")
	got := readFileT(t, pm.slotPath)
	if !strings.Contains(got, `default = "haiku"`) || !strings.Contains(got, "# slot profiles") {
		t.Fatalf("the edit should change the default in place:\n%s\n%s", got, m.View())
	}

	// Changed behind the tab: refused, read again.
	writeFileT(t, pm.slotPath, got+"\n# touched\n")
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(pm.slotPath, later, later); err != nil {
		t.Fatal(err)
	}
	loads := pm.slotLoads
	m = pkeys(t, m, "d", "y")
	if !strings.Contains(readFileT(t, pm.slotPath), `name    = "pair"`) || pm.slotLoads != loads+1 || !strings.Contains(flatView(m.View()), "changed since") {
		t.Fatalf("a stale removal must be refused and the file read again:\n%s", m.View())
	}
	m = pkeys(t, m, "d", "y")
	if strings.Contains(readFileT(t, pm.slotPath), `name    = "pair"`) {
		t.Fatalf("d y should remove the profile:\n%s", m.View())
	}
}

// TestTabQuitHeldDuringWrite pins the held quit on both profile tabs: a quit
// asked while a write is out waits for its result (so the result is not
// dropped unread), the tab says so, and the quit is issued once the write
// reports.
func TestTabQuitHeldDuringWrite(t *testing.T) {
	tm := newTabMachine(t, tabRegistry)
	pm := newProfileMachine(t, autoFixture, slotFixture)
	m := profilesEditor(t, tm, pm, TabProfiles, 100, 24)
	next, write := m.Update(keyMsg("e"))
	m = next.(*model)
	if write == nil || !m.profiles.writing {
		t.Fatal("e should start the write")
	}
	next, cmd := m.Update(keyMsg("q"))
	m = next.(*model)
	if cmd != nil || !m.quitPending || !strings.Contains(flatView(m.View()), "quitting when the write is done") {
		t.Fatalf("the quit should be held:\n%s", m.View())
	}
	next, cmd = m.Update(write())
	m = next.(*model)
	if !isQuit(cmd) {
		t.Error("the held quit should be issued once the write reported")
	}

	// The slot tab, from the remove prompt, with ctrl+c.
	m = profilesEditor(t, tm, pm, TabSlotProfiles, 100, 24)
	m = pkeys(t, m, "d")
	next, write = m.Update(keyMsg("y"))
	m = next.(*model)
	if write == nil || !m.slots.writing {
		t.Fatal("y should start the removal")
	}
	next, cmd = m.Update(keyMsg("ctrl+c"))
	m = next.(*model)
	if cmd != nil || !m.quitPending || m.tab != TabSlotProfiles {
		t.Fatalf("the quit should be held on the slot tab:\n%s", m.View())
	}
	next, cmd = m.Update(write())
	m = next.(*model)
	if !isQuit(cmd) {
		t.Error("the held quit should be issued after the removal")
	}

	// A refused write calls the held quit off: the refusal has to be read.
	pm = newProfileMachine(t, autoFixture, "")
	m = profilesEditor(t, tm, pm, TabProfiles, 100, 24)
	writeFileT(t, pm.autoPath, autoFixture+"\n")
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(pm.autoPath, later, later); err != nil {
		t.Fatal(err)
	}
	next, write = m.Update(keyMsg("e"))
	m = next.(*model)
	next, _ = m.Update(keyMsg("q"))
	m = next.(*model)
	next, cmd = m.Update(write())
	m = next.(*model)
	if isQuit(cmd) || m.quitPending {
		t.Error("a refused write must call the held quit off")
	}
}

// TestNextTabOrder pins the tab order every tab key uses: Models, Aliases,
// Profiles, Slot profiles, Setup, back to Models; and that each profile tab
// reads its file on its first visit only.
func TestNextTabOrder(t *testing.T) {
	want := []string{"Models", "Aliases", "Profiles", "Slot profiles", "Setup"}
	if strings.Join(tabNames, ",") != strings.Join(want, ",") {
		t.Fatalf("tabNames = %v, want %v", tabNames, want)
	}
	for from, to := range map[Tab]Tab{TabModels: TabAliases, TabAliases: TabProfiles, TabProfiles: TabSlotProfiles, TabSlotProfiles: TabSetup, TabSetup: TabModels} {
		if got := nextTab(from); got != to {
			t.Errorf("nextTab(%d) = %d, want %d", from, got, to)
		}
	}

	tm := newTabMachine(t, tabRegistry)
	pm := newProfileMachine(t, autoFixture, slotFixture)
	cfg, _ := tm.deps().Load()
	m := newModel(testTheme(), cfg, nil)
	m.opts = Options{Models: tm.deps(), Aliases: (&aliasMachine{}).deps(), Profiles: pm.profilesDeps(), SlotProfiles: pm.slotDeps(), Setup: (&setupMachine{}).deps()}
	m = send(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m = runCmd(t, m, m.Init())
	if pm.autoLoads != 0 || pm.slotLoads != 0 {
		t.Fatal("a profile tab must not read before its first visit")
	}
	m = keys(t, m, "tab", "tab")
	if m.tab != TabProfiles || pm.autoLoads != 1 || pm.slotLoads != 0 || !strings.Contains(m.View(), "[Profiles]") {
		t.Fatalf("tab = %d autoLoads = %d slotLoads = %d", m.tab, pm.autoLoads, pm.slotLoads)
	}
	m = keys(t, m, "tab")
	if m.tab != TabSlotProfiles || pm.slotLoads != 1 || !strings.Contains(m.View(), "[Slot profiles]") {
		t.Fatalf("tab = %d slotLoads = %d", m.tab, pm.slotLoads)
	}
	m = keys(t, m, "tab", "tab", "tab", "tab", "tab")
	if m.tab != TabSlotProfiles || pm.autoLoads != 1 || pm.slotLoads != 1 {
		t.Errorf("a second visit shows what is there: tab = %d loads = %d/%d", m.tab, pm.autoLoads, pm.slotLoads)
	}
}

// TestProfileTabsFitAt80x24 renders both profile tabs, their forms and their
// remove prompts in an 80x24 terminal, with enough rows to page: every
// screen keeps the tab bar on top, fits the terminal and shows its key hints.
func TestProfileTabsFitAt80x24(t *testing.T) {
	var auto, slots strings.Builder
	auto.WriteString(autoFixture)
	slots.WriteString(slotFixture)
	for i := 0; i < 25; i++ {
		auto.WriteString("\n[[profiles]]\nagent = \"claude\"\nmatch = \"model\"\nmodel = \"openrouter/some-very-long-model-name-that-goes-on-and-on-" + strings.Repeat("x", i) + "\"\nenv = { A = \"1\", B = \"2\" }\nconfig_content = { model = \"m\" }\n")
		slots.WriteString("\n[[profile]]\nname = \"p" + strings.Repeat("q", i) + "\"\nagent = \"claude\"\ndefault = \"sonnet\"\n\n[profile.slots]\nsonnet = \"openrouter/anthropic--claude-sonnet-4.5-thinking\"\nhaiku = \"omlx/Qwen3.8-27B-Instruct-MLX-6bit\"\nopus = \"openrouter/anthropic--claude-sonnet-4.5-thinking\"\n")
	}
	tm := newTabMachine(t, tabRegistry)
	pm := newProfileMachine(t, auto.String(), slots.String())
	for _, tc := range []struct {
		name string
		tab  Tab
		bar  string
		hint string
	}{{"profiles", TabProfiles, "[Profiles]", "e on/off"}, {"slots", TabSlotProfiles, "[Slot profiles]", "n add"}} {
		m := profilesEditor(t, tm, pm, tc.tab, 80, 24)
		view := m.View()
		assertFits(t, tc.name+" table", view, 80, 24)
		if !strings.HasPrefix(strings.TrimSpace(ansi.Strip(view)), "Models") || !strings.Contains(view, tc.bar) || !strings.Contains(ansi.Strip(view), tc.hint) {
			t.Errorf("%s: the table should start with the tab bar and show its hints:\n%s", tc.name, view)
		}
		m = pkeys(t, m, "down", "down", "down")
		assertFits(t, tc.name+" table moved", m.View(), 80, 24)
		m = pkeys(t, m, "enter")
		assertFits(t, tc.name+" form", m.View(), 80, 24)
		if !strings.Contains(m.View(), tc.bar) || !strings.Contains(ansi.Strip(m.View()), "ctrl+s") {
			t.Errorf("%s form: tab bar and hints:\n%s", tc.name, m.View())
		}
		m = pkeys(t, m, "esc", "d")
		assertFits(t, tc.name+" remove prompt", m.View(), 80, 24)
		if !strings.Contains(ansi.Strip(m.View()), "[y/N]") {
			t.Errorf("%s: the remove prompt should ask:\n%s", tc.name, m.View())
		}
	}
}

// slotAliasBlock is an alias of tabRegistry's sonnet model.
const slotAliasBlock = `
[[aliases]]
id = "alias/%s"
targets = [
    { model = "openrouter/anthropic--claude-sonnet-4.5-thinking", order = 1 },
]
`

// slotExtraModel is a model the registry may lose between the tab's read and
// a save.
const slotExtraModel = `
[[models]]
id = "openrouter/extra"
family = "f"
provider_id = "openrouter"
model_name = "org/extra"
tags = []
`

// addSlotProfile fills the add form with name and one sonnet slot, and saves.
func addSlotProfile(t *testing.T, m *model, name, id string) *model {
	t.Helper()
	m = pkeys(t, m, "n")
	m = ptype(t, m, name)
	m = pkeys(t, m, "tab")
	m = ptype(t, m, "sonnet="+id)
	return pkeys(t, m, "ctrl+s")
}

// TestSlotProfilesTabSaveChecksTheCurrentRegistry pins that a save checks the
// slot ids against the registry as it is when the save runs, not the one the
// tab read when it opened: a model removed since (on the Models tab or by
// `wt-model model rm`) is refused and nothing is written; an alias added since
// is accepted without a refresh; and an alias/ id the registry already had is
// accepted through the form.
func TestSlotProfilesTabSaveChecksTheCurrentRegistry(t *testing.T) {
	withAlias := func(name string) string { return strings.Replace(slotAliasBlock, "%s", name, 1) }

	// (a) A model removed after the tab read the registry.
	tm := newTabMachine(t, tabRegistry+slotExtraModel+withAlias("known"))
	pm := newProfileMachine(t, "", "")
	m := profilesEditor(t, tm, pm, TabSlotProfiles, 100, 24)
	writeFileT(t, tm.registry, tabRegistry+withAlias("known"))
	m = addSlotProfile(t, m, "gone", "openrouter/extra")
	if pm.slotSaves != 0 {
		t.Errorf("an id the registry no longer has must not reach the write (saves = %d)", pm.slotSaves)
	}
	if _, err := os.Stat(pm.slotPath); err == nil {
		t.Errorf("nothing may be written:\n%s", readFileT(t, pm.slotPath))
	}
	if v := flatView(m.View()); m.slots.phase != slotsForm || !strings.Contains(v, "openrouter/extra") || !strings.Contains(v, "registry") {
		t.Fatalf("the form should refuse the removed model, naming it and the registry:\n%s", m.View())
	}
	m = pkeys(t, m, "esc")

	// (c) An alias/ id the registry had at load is accepted through the form.
	m = addSlotProfile(t, m, "viaalias", "alias/known")
	if got := readFileT(t, pm.slotPath); !strings.Contains(got, `sonnet = "alias/known"`) {
		t.Fatalf("an alias id should be written:\n%s\n%s", got, m.View())
	}

	// (b) An alias added after the tab read the registry is accepted.
	writeFileT(t, tm.registry, tabRegistry+withAlias("known")+withAlias("fresh"))
	m = addSlotProfile(t, m, "fresh", "alias/fresh")
	if got := readFileT(t, pm.slotPath); !strings.Contains(got, `sonnet = "alias/fresh"`) {
		t.Fatalf("an alias added since the tab's read should be accepted:\n%s\n%s", got, m.View())
	}
	if m.slots.phase != slotsList {
		t.Errorf("the saved add goes back to the table:\n%s", m.View())
	}
}

// TestRegistryWritesMakeTheSlotTabReadAgain pins the invalidation the other
// tabs already do for each other: a registry write on the Models or Aliases
// tab makes the Slot profiles tab read again on its next visit.
func TestRegistryWritesMakeTheSlotTabReadAgain(t *testing.T) {
	tm := newTabMachine(t, aliasTabRegistry)
	pm := newProfileMachine(t, "", slotFixture)
	m := profilesEditor(t, tm, pm, TabSlotProfiles, 100, 24)
	if !m.slots.asked {
		t.Fatal("the tab should have read on open")
	}
	m.applyAliasRemoved(aliasRemovedMsg{id: "alias/pair"})
	if m.slots.asked {
		t.Error("an alias removal should make the Slot profiles tab read again")
	}
	m.slots.asked = true
	m.applyAliasSaved(aliasSavedMsg{id: "alias/pair", changed: true, from: aliasesList})
	if m.slots.asked {
		t.Error("an alias save should make the Slot profiles tab read again")
	}
	m.slots.asked = true
	m.applyModelRemoved(modelRemovedMsg{id: "openrouter/small"})
	if m.slots.asked {
		t.Error("a model removal should make the Slot profiles tab read again")
	}
}
