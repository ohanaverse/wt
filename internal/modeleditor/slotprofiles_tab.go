package modeleditor

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/ohanaverse/local-ai-setup/wt/internal/agentcaps"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/editorkit"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profileadmin"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
	"github.com/ohanaverse/local-ai-setup/wt/internal/slotedit"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tuilayout"
	"github.com/ohanaverse/local-ai-setup/wt/internal/windows"
)

// The Slot profiles tab: the slot profiles of the wt-model home's
// slot-profiles.toml (the profile/<name> rows of every session's Claude
// picker), with the add, set and rm of `wt-model profile slots` as a form
// and a remove prompt. It follows the Profiles tab's rules (profiles_tab.go):
// the host file itself, the modification time of the tab's read as the
// guard of every save, no registry change. A slot must name a model or an
// alias of the host registry, read with ModelsDeps.Load beside the file: the
// form checks the ids it was given before the write, and the write checks
// every slot of the profile again under the file's lock. An add is for
// claude, as `wt-model profile slots add` is. An edit sets or adds slots and
// never removes one (as `slots set`), and keeps args, config_content and
// wrapper as they are.

// slotsPhase is what the Slot profiles tab is showing.
type slotsPhase int

const (
	slotsList   slotsPhase = iota
	slotsForm              // add / edit
	slotsRemove            // the remove prompt
)

// The slot-profile form's fields, top to bottom.
const (
	sfName = iota
	sfSlots
	sfDefault
	sfEnv
	sfContext
	sfComment
)

var slotFormLabels = []string{"Name", "Slots", "Default", "Env", "Context", "Comment"}

// The Slot profiles tab's columns; SLOTS is the flexible one.
const (
	scName = iota
	scAgent
	scDefault
	scStatus
	scSlots
)

// slotsTab is the Slot profiles tab's state.
type slotsTab struct {
	phase  slotsPhase
	table  pTable
	file   profileadmin.File
	store  profiles.SlotStore
	checks []profiles.SlotCheck
	// idsErr says why the registry did not load when the tab read it, shown
	// over the table. The slot ids themselves are never kept: every save
	// reads the registry again (startSlotsWrite), so a model removed or an
	// alias added since is judged on the registry as it is.
	idsErr   string
	parseErr string

	asked, loaded bool
	gen           int
	busy, writing bool
	status        string
	loadErr       string
	keep          int

	form      *pform
	formIdx   int // the entry the form edits; -1 for an add
	formAgent string
	remove    int
}

// slotsLoadedMsg carries one read of slot-profiles.toml and the registry.
type slotsLoadedMsg struct {
	gen    int
	file   profileadmin.File
	err    error
	cfg    *config.Config
	cfgErr error
}

// slotSavedMsg reports a write the tab started.
type slotSavedMsg struct {
	done   string
	backup string
	path   string
	err    error
	from   slotsPhase
	keep   int
}

// slotWrite is one write of the tab: its edit and, for an add or a set,
// target (the profile that must be usable afterwards) and the slots the form
// gave. A removal has no target and reads no registry, as
// `wt-model profile slots rm` reads none.
type slotWrite struct {
	edit   func([]byte) ([]byte, error)
	target string
	slots  map[string]string
}

// slotIDError is a save's refusal of a slot id the registry does not have,
// which the form shows on its Slots field.
type slotIDError struct{ msg string }

func (e slotIDError) Error() string { return e.msg }

// registryUnread is the refusal when the registry could not be read, so no
// slot id can be checked.
func registryUnread(err error) error {
	why := "no registry was read"
	if err != nil {
		why = err.Error()
	}
	return errors.New("the registry did not load, so no slot id can be checked: " + why)
}

// checkSlotIDs refuses the first slot (in name order) whose id is not one of
// ids.
func checkSlotIDs(slots map[string]string, ids []string) error {
	for _, s := range sortedMapKeys(slots) {
		if id := slots[s]; !slices.Contains(ids, id) {
			return slotIDError{fmt.Sprintf("slot %s names %q, which is not a model or alias %s", s, id, profileadmin.IDsWhere)}
		}
	}
	return nil
}

// loadSlotsCmd reads the file and the registry once, off the update loop.
func (m *model) loadSlotsCmd() tea.Cmd {
	st := &m.slots
	st.gen++
	st.asked, st.busy = true, true
	gen, load, loadCfg := st.gen, m.opts.SlotProfiles.withDefaults().Load, m.opts.Models.withDefaults().Load
	return func() tea.Msg {
		f, err := load()
		cfg, cfgErr := loadCfg()
		return slotsLoadedMsg{gen: gen, file: f, err: err, cfg: cfg, cfgErr: cfgErr}
	}
}

const slotsReading = "reading slot-profiles.toml..."

// slotText is a profile's slots as "slot=id, slot=id", in the agent's
// declared order and then the rest sorted.
func slotText(p profiles.SlotProfile) string {
	order := agentcaps.Slots(p.Agent)
	var parts []string
	for _, s := range order {
		if id, ok := p.Slots[s]; ok {
			parts = append(parts, s+"="+id)
		}
	}
	for _, s := range sortedMapKeys(p.Slots) {
		if !slices.Contains(order, s) {
			parts = append(parts, s+"="+p.Slots[s])
		}
	}
	return strings.Join(parts, ", ")
}

// applySlots takes a read.
func (m *model) applySlots(msg slotsLoadedMsg) {
	st := &m.slots
	if msg.gen != st.gen {
		return
	}
	at := st.keep
	if at < 0 {
		at, _ = st.table.selected()
	}
	st.loaded, st.busy, st.keep = true, st.writing, -1
	st.status = strings.TrimSuffix(strings.TrimSuffix(st.status, slotsReading), "\n")
	st.file, st.loadErr, st.parseErr = msg.file, "", ""
	st.store, st.checks = profiles.SlotStore{}, nil
	st.idsErr = ""
	if msg.cfg == nil {
		st.idsErr = visibleLines(registryUnread(msg.cfgErr).Error() + "; a save reads it again")
	}
	if msg.err != nil {
		st.loadErr = visibleLines("slot-profiles.toml not read: " + msg.err.Error())
	} else if s, err := profiles.ParseSlots([]byte(msg.file.Text)); err != nil {
		st.parseErr = visibleLines(err.Error())
	} else {
		st.store = s
	}
	st.checks = profiles.ValidateSlots(st.store, agentcaps.SlotDrivers())
	rows := make([][]string, len(st.checks))
	for i, c := range st.checks {
		p := c.Profile
		name := p.Name
		if name == "" {
			name = "(unnamed)"
		}
		status := "ok"
		if c.Err != nil || !c.Usable {
			status = "error"
		}
		rows[i] = []string{visible(name), visible(p.Agent), visible(p.Default), status, visible(slotText(p))}
	}
	st.table = buildPTable(m.theme, []string{"NAME", "AGENT", "DEFAULT", "STATUS", "SLOTS"}, rows, scSlots, []int{scAgent, scDefault})
	st.table.selectIdx(at)
}

// slotsHead is the line over the table: the file, and why the registry or
// the file could not be used.
func (m *model) slotsHead() []string {
	st := &m.slots
	lines := m.headWithPath("slot profiles", st.file.Path)
	if st.parseErr != "" {
		lines = append(lines, editorkit.WrapText("slot-profiles.toml does not parse, so it is shown with no rows and every change is refused: "+st.parseErr+"; fix it by hand, then r", m.width))
	}
	if st.idsErr != "" {
		lines = append(lines, editorkit.WrapText(st.idsErr, m.width))
	}
	if len(st.store.Unknown) > 0 {
		lines = append(lines, editorkit.Flow(append([]string{"unknown keys (ignored):"}, visibleAll(st.store.Unknown)...), " ", m.width)...)
	}
	return lines
}

// slotDetail is the block under the table: the selected profile, its slots
// whole, its env keys and its problem. short keeps the first line.
func (m *model) slotDetail(short bool) []string {
	st := &m.slots
	i, ok := st.table.selected()
	if !ok || i >= len(st.checks) {
		if st.loaded && st.parseErr == "" && st.loadErr == "" && len(st.checks) == 0 {
			return []string{"no slot profiles: n adds one"}
		}
		return nil
	}
	c := st.checks[i]
	p := c.Profile
	head := []string{visible(c.Label()), "agent " + visible(p.Agent), "default " + visible(p.Default)}
	if p.Context > 0 {
		head = append(head, "context "+windows.Short(p.Context))
	}
	lines := editorkit.Flow(head, " · ", m.width)
	if short {
		return lines[:1]
	}
	if len(p.Slots) > 0 {
		lines = append(lines, editorkit.Flow(append([]string{"slots"}, visibleAll(strings.Split(slotText(p), ", "))...), " ", m.width)...)
	}
	if len(p.Env) > 0 {
		lines = append(lines, editorkit.Flow(append([]string{"env"}, visibleAll(sortedMapKeys(p.Env))...), " ", m.width)...)
	}
	if c.Err != nil {
		lines = append(lines, editorkit.Flow(strings.Fields("problem: "+visible(c.Err.Error())), " ", m.width)...)
	}
	return lines
}

// slotsHints are the tab's key hints, fullest first.
var slotsHints = []string{
	"n add · enter edit · d remove · r refresh · tab · q quit",
	"n · enter · d · r · tab · q quit",
}

func (m *model) slotsFrames() []tuilayout.ListFrame {
	st := &m.slots
	return m.pTabFrames(TabSlotProfiles, m.pStatus(st.loadErr, st.status, st.writing), m.slotsHead(), m.slotDetail(false), m.slotDetail(true), slotsHints)
}

// fitSlots sizes the table while it is what is showing.
func (m *model) fitSlots() {
	st := &m.slots
	if m.tab != TabSlotProfiles || st.phase != slotsList || m.width <= 0 || m.height <= 0 || !st.loaded {
		return
	}
	st.table.fit(m.width, m.height, m.slotsFrames())
}

// slotsView renders the Slot profiles tab.
func (m *model) slotsView() string {
	st := &m.slots
	switch st.phase {
	case slotsRemove:
		name := st.checks[st.remove].Profile.Name
		return m.pPromptView(TabSlotProfiles, "Remove the slot profile "+visible(name)+" from the wt-model home's slot-profiles.toml? Sessions stop offering profile/"+visible(name)+". [y/N]")
	case slotsForm:
		v, _ := m.pformRender(TabSlotProfiles, st.form)
		return v
	}
	return m.pTabView(TabSlotProfiles, st.loaded, &st.table, m.slotsFrames(), m.pStatus(st.loadErr, st.status, st.writing), slotsHints, "Reading slot-profiles.toml...")
}

// slotsRefusal is why a write key does nothing, "" when it may write.
func (m *model) slotsRefusal() string {
	st := &m.slots
	switch {
	case st.loadErr != "":
		return "nothing can be changed: slot-profiles.toml was not read; r reads it again"
	case st.parseErr != "":
		return "nothing can be changed: slot-profiles.toml does not parse; fix it by hand, then r"
	}
	return ""
}

// updateSlots handles a message while the Slot profiles tab is showing.
func (m *model) updateSlots(msg tea.Msg) (tea.Model, tea.Cmd) {
	st := &m.slots
	switch st.phase {
	case slotsForm:
		return m.updatePForm(TabSlotProfiles, st.form, msg, m.saveSlotForm, func() { st.phase, st.form = slotsList, nil })
	case slotsRemove:
		return m.updateSlotRemove(msg)
	}
	key, isKey := msg.(tea.KeyMsg)
	if !isKey {
		return m, nil
	}
	switch key.String() {
	case "q", "ctrl+c":
		return m.quit()
	case "tab":
		return m, m.switchTab()
	}
	if !st.loaded {
		return m, nil
	}
	if !st.busy {
		st.status = ""
	}
	switch key.String() {
	case "r", "n", "enter", "d":
		if st.busy {
			noteBusy(&st.status, st.writing, slotsReading)
			return m, nil
		}
		if key.String() == "r" {
			st.status = slotsReading
			return m, m.loadSlotsCmd()
		}
		if why := m.slotsRefusal(); why != "" {
			st.status = why
			return m, nil
		}
	}
	switch key.String() {
	case "n":
		m.openSlotForm(-1)
		return m, nil
	case "enter", "d":
		i, ok := st.table.selected()
		if !ok {
			return m, nil
		}
		if st.checks[i].Profile.Name == "" {
			st.status = "slot-profiles.toml[" + strconv.Itoa(i) + "] has no name, so it cannot be addressed here: edit the file by hand"
			return m, nil
		}
		if key.String() == "d" {
			st.phase, st.remove = slotsRemove, i
			return m, nil
		}
		m.openSlotForm(i)
		return m, nil
	}
	var cmd tea.Cmd
	st.table.list, cmd = st.table.list.Update(msg)
	return m, cmd
}

// updateSlotRemove handles the remove prompt.
func (m *model) updateSlotRemove(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	st := &m.slots
	switch key.String() {
	case "y", "Y":
		idx := st.remove
		name := st.checks[idx].Profile.Name
		st.phase = slotsList
		return m, m.startSlotsWrite("removing "+visible(name)+"...", "removed "+visible(name), slotWrite{edit: func(src []byte) ([]byte, error) {
			return slotedit.Remove(src, name)
		}}, slotsList, idx)
	case "ctrl+c":
		return m.quit()
	}
	st.phase = slotsList
	return m, nil
}

// startSlotsWrite runs w over the file in a command, guarded by the
// modification time of the tab's last read. An add or a set reads the
// registry in that command, as `wt-model profile slots add|set` reads it when
// it runs: the form's slot ids are checked against it first (a refusal there
// never reaches the write), and its ids are the ones slotedit.Apply checks
// every slot of the target against under the file's lock. So a model removed
// or an alias added on another tab, or by another program, since the tab's
// read is judged on the registry as it is now.
func (m *model) startSlotsWrite(doing, done string, w slotWrite, from slotsPhase, keep int) tea.Cmd {
	st := &m.slots
	if from == slotsForm && st.form != nil {
		st.form.saving, st.form.err = true, ""
	} else {
		st.status = doing
	}
	st.busy, st.writing = true, true
	mtime, path := st.file.MTime, st.file.Path
	save, loadCfg := m.opts.SlotProfiles.withDefaults().Save, m.opts.Models.withDefaults().Load
	return func() tea.Msg {
		msg := slotSavedMsg{done: done, path: path, from: from, keep: keep}
		o := profileadmin.SlotRemoveOptions()
		if w.target != "" {
			cfg, cfgErr := loadCfg()
			if cfg == nil {
				msg.err = registryUnread(cfgErr)
				return msg
			}
			ids := profileadmin.ModelIDs(cfg)
			if err := checkSlotIDs(w.slots, ids); err != nil {
				msg.err = err
				return msg
			}
			o = profileadmin.SlotEditOptions(ids, w.target)
		}
		msg.backup, msg.err = save(mtime, w.edit, o)
		return msg
	}
}

// applySlotSaved takes a write's outcome, as applyProfileSaved does.
func (m *model) applySlotSaved(msg slotSavedMsg) tea.Cmd {
	st := &m.slots
	st.busy, st.writing = false, false
	if msg.err != nil {
		m.refuseHeldQuit()
		if errors.Is(msg.err, slotedit.ErrChanged) {
			st.phase, st.form, st.status, st.keep = slotsList, nil, m.changedRefusal(msg.path), -1
			return m.loadSlotsCmd()
		}
		text := "not saved: " + visibleLines(msg.err.Error())
		if msg.from == slotsForm && st.form != nil {
			st.phase, st.form.saving = slotsForm, false
			field := -1
			if errors.As(msg.err, new(slotIDError)) {
				field = sfSlots
			}
			st.form.fail(field, text)
		} else {
			st.phase, st.status = slotsList, text
		}
		return nil
	}
	st.phase, st.form, st.keep = slotsList, nil, msg.keep
	st.status = m.savedLine(msg.done, msg.backup, msg.path)
	if m.quitPending {
		m.quitPending = false
		_, cmd := m.quit()
		return cmd
	}
	return m.loadSlotsCmd()
}

// focusSlotField focuses the Slot profiles form's current field.
func (m *model) focusSlotField() { m.slots.form.focus() }

// openSlotForm opens the form for a new claude profile (idx < 0) or the
// profile at idx.
func (m *model) openSlotForm(idx int) {
	st := &m.slots
	p := profiles.SlotProfile{Agent: agentcaps.ClaudeAgent, Default: "sonnet"}
	title := "Add a slot profile for claude"
	if idx >= 0 {
		p = st.checks[idx].Profile
		title = "Edit the slot profile " + visible(p.Name)
	}
	f := newPForm(idx >= 0, title, slotFormLabels)
	f.set(sfName, p.Name, "lowercase letters, digits and hyphens")
	slots := slotText(p)
	f.set(sfSlots, slots, "slot=model-id, slot=model-id")
	for slot, id := range p.Slots {
		if !oneLineSafe(id) || strings.ContainsAny(id, " =") {
			f.locked[sfSlots] = "(a model id holds a comma or a space: edit the file by hand)"
		}
		// The text input drops control characters, so a slot name holding
		// one would be saved as another name: locked, as the Profiles form
		// locks such a field.
		if visible(slot) != slot {
			f.locked[sfSlots] = "(a slot name holds a control character: edit the file by hand)"
		}
	}
	f.set(sfDefault, p.Default, "the slot the session starts on")
	if visible(p.Default) != p.Default {
		f.locked[sfDefault] = "(holds a control character: edit the file by hand)"
	}
	env, envLock := pairsText(p.Env)
	f.set(sfEnv, env, "KEY=VALUE, KEY=VALUE")
	f.locked[sfEnv] = envLock
	ctx := ""
	if p.Context > 0 {
		ctx = strconv.Itoa(p.Context)
	}
	f.set(sfContext, ctx, "tokens (empty: derived from the slot models)")
	f.set(sfComment, "", "a line written above the entry")
	if idx >= 0 {
		f.locked[sfName] = visible(p.Name)
		f.locked[sfComment] = "(comments are edited in the file)"
		if err := st.checks[idx].Err; err != nil {
			f.note = visibleLines(err.Error())
		}
	}
	f.help = []string{
		"slots: " + strings.Join(agentcaps.Slots(p.Agent), ", ") + "; each a model or alias of the registry",
		"an edit sets or adds slots; it never removes one",
	}
	f.cursor = sfName
	if f.edit {
		f.cursor = sfSlots
	}
	if !f.editable(f.cursor) {
		f.move(1)
	}
	st.form, st.formIdx, st.formAgent, st.phase = f, idx, p.Agent, slotsForm
	f.focus()
	f.resize(m.width)
}

// parseSlotField reads the Slots field for agent: its declared slots only,
// each once, each with an id. Whether an id is in the registry is the
// save's question (startSlotsWrite reads the registry when it runs).
func parseSlotField(agent, text string) (map[string]string, error) {
	var vals []string
	for _, part := range strings.Split(text, ",") {
		if part = strings.TrimSpace(part); part != "" {
			vals = append(vals, part)
		}
	}
	slots, err := slotedit.ParseSlotFlags(agentcaps.SlotDrivers(), agent, vals)
	if err != nil {
		return nil, errors.New(strings.ReplaceAll(err.Error(), "--slot ", "slot "))
	}
	for _, s := range sortedMapKeys(slots) {
		id := strings.TrimSpace(slots[s])
		slots[s] = id
		if id == "" {
			return nil, fmt.Errorf("slot %s has no model id", s)
		}
	}
	return slots, nil
}

// parseContext reads the Context field: "" is 0 (derived).
func parseContext(text string) (int, error) {
	if text == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(text)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("context %q: use a token count, or leave it empty to derive the window", text)
	}
	return n, nil
}

// saveSlotForm checks the form and starts the write, or shows why not.
func (m *model) saveSlotForm() tea.Cmd {
	st := &m.slots
	f := st.form
	ctx, err := parseContext(f.value(sfContext))
	if err != nil {
		return f.fail(sfContext, err.Error())
	}
	if !f.edit {
		name := f.value(sfName)
		if !profiles.SlotNameOK(name) {
			return f.fail(sfName, fmt.Sprintf("profile name %q: use lowercase letters, digits and hyphens, starting with a letter or digit", name))
		}
		for _, c := range st.checks {
			if c.Profile.Name == name && c.Profile.Agent == st.formAgent {
				return f.fail(sfName, name+" is already a slot profile: select it in the list and press enter to edit it")
			}
		}
		slots, err := parseSlotField(st.formAgent, f.value(sfSlots))
		if err != nil {
			return f.fail(sfSlots, err.Error())
		}
		if len(slots) == 0 {
			return f.fail(sfSlots, "the profile needs at least one slot: slot=model-id")
		}
		env, err := parsePairs("env", f.value(sfEnv))
		if err != nil {
			return f.fail(sfEnv, err.Error())
		}
		p := profiles.SlotProfile{Name: name, Agent: st.formAgent, Default: f.value(sfDefault), Slots: slots, Context: ctx}
		if len(env) > 0 {
			p.Env = env
		}
		comment := f.value(sfComment)
		return m.startSlotsWrite("", "added "+visible(name), slotWrite{edit: func(src []byte) ([]byte, error) {
			return slotedit.Add(src, p, comment)
		}, target: name, slots: slots}, slotsForm, len(st.checks))
	}

	cur := st.checks[st.formIdx].Profile
	var patch slotedit.Patch
	changed := false
	if f.changed(sfSlots) {
		slots, err := parseSlotField(cur.Agent, f.value(sfSlots))
		if err != nil {
			return f.fail(sfSlots, err.Error())
		}
		for _, s := range sortedMapKeys(cur.Slots) {
			if _, ok := slots[s]; !ok {
				return f.fail(sfSlots, "slot "+s+" cannot be removed here (an edit only sets or adds slots): edit the file by hand, or remove the profile and add it again")
			}
		}
		set := map[string]string{}
		for s, id := range slots {
			if cur.Slots[s] != id {
				set[s] = id
			}
		}
		if len(set) > 0 {
			patch.Slots, changed = set, true
		}
	}
	if f.changed(sfDefault) {
		def := f.value(sfDefault)
		patch.Default, changed = &def, true
	}
	if f.changed(sfEnv) {
		env, err := parsePairs("env", f.value(sfEnv))
		if err != nil {
			return f.fail(sfEnv, err.Error())
		}
		set := map[string]string{}
		for k, v := range env {
			if old, ok := cur.Env[k]; !ok || old != v {
				set[k] = v
			}
		}
		for _, k := range sortedMapKeys(cur.Env) {
			if _, ok := env[k]; !ok {
				patch.UnsetEnv = append(patch.UnsetEnv, k)
			}
		}
		if len(set) > 0 {
			patch.SetEnv = set
		}
		changed = changed || len(set) > 0 || len(patch.UnsetEnv) > 0
	}
	if f.changed(sfContext) && ctx != cur.Context {
		patch.Context, changed = &ctx, true
	}
	name := cur.Name
	if !changed {
		st.phase, st.form, st.status = slotsList, nil, "no change: "+visible(name)
		return nil
	}
	return m.startSlotsWrite("", "saved "+visible(name), slotWrite{edit: func(src []byte) ([]byte, error) {
		return slotedit.Set(src, name, patch)
	}, target: name, slots: patch.Slots}, slotsForm, st.formIdx)
}
