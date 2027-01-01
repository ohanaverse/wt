// Package modeleditor is wt-model's screen: a Models tab that manages the
// models in the shared registry.toml (through internal/modeladmin), opened by
// `wt-model model`, an Aliases tab that manages its aliases through the same
// package (the registry half of `wt-model alias set|rm`), and a Setup tab that sets up wt-model on this machine
// (local mode's LaunchAgent, token and LiteLLM, through internal/modelsetup,
// reached only by its injected SetupDeps) or chooses native. It is an admin
// screen: it reads and writes the registry, probes the providers and
// changes the machine, so it is linked by the host binary, never by the
// session one.
package modeleditor

import (
	"os"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/themes"
)

// loadedMsg carries the config after loading.
type loadedMsg struct {
	cfg *config.Config
	err error
}

type model struct {
	// tab is the tab showing; opts are what the screen was opened with.
	tab  Tab
	opts Options
	// models is the Models tab's state. registryChanged is true once that
	// tab has written registry.toml (Result.RegistryChanged).
	models          modelsTab
	registryChanged bool
	// aliases is the Aliases tab's state.
	aliases aliasesTab
	// profiles and slots are the Profiles and Slot profiles tabs' state.
	profiles profilesTab
	slots    slotsTab
	// setup is the Setup tab's state.
	setup setupTab
	// quitPending is true when the user asked to leave while a registry
	// write, or a setup apply or start/stop, was in flight: the screen quits
	// when its result is in.
	quitPending bool
	theme       themes.Theme
	cfg         *config.Config
	cfgErr      error // captured at construction for the initial loadedMsg
	width       int
	height      int
	ready       bool
	// status is the load banner: why the config handed to Run did not load
	// or validate. modelsStatus draws it.
	status string

	// home is the home directory paths are abbreviated against
	// (Options.UserHome, read once in Run); empty writes every path in full.
	home string
}

func newModel(theme themes.Theme, cfg *config.Config, cfgErr error) *model {
	return &model{theme: theme, cfg: cfg, cfgErr: cfgErr}
}

// Init emits the loaded config at once and starts the read that fills the
// tab it opens on: the Models tab's probe (it has nothing to show before the
// providers answer) or the Setup tab's observation. The other tab is read on
// its first visit (switchTab).
func (m *model) Init() tea.Cmd {
	loaded := func() tea.Msg {
		// cfg and cfgErr are captured when newModel is called.
		return loadedMsg{cfg: m.cfg, err: m.cfgErr}
	}
	switch m.tab {
	case TabSetup:
		return tea.Batch(loaded, m.observeSetupCmd())
	case TabAliases:
		return tea.Batch(loaded, m.loadAliasesCmd())
	case TabProfiles:
		return tea.Batch(loaded, m.loadProfilesCmd())
	case TabSlotProfiles:
		return tea.Batch(loaded, m.loadSlotsCmd())
	}
	return tea.Batch(loaded, m.probeCmd())
}

// Update handles a message and then re-fits the table: the status can
// appear, change length or clear on any message.
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.update(msg)
	if nm, ok := next.(*model); ok && nm.ready {
		nm.fitModels()
		nm.fitAliases()
		nm.fitTargets()
		nm.fitProfiles()
		nm.fitSlots()
		return nm, cmd
	}
	return next, cmd
}

func (m *model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.resizeModelForm()
		m.resizeAliasForm()
		m.resizeTargetPrompt()
		m.resizeSetupInputs()
		m.profiles.form.resize(m.width)
		m.slots.form.resize(m.width)
	case loadedMsg:
		m.ready = true
		if msg.cfg == nil {
			msg.cfg = &config.Config{DefaultTag: "code"}
		}
		m.cfg = msg.cfg
		if msg.err != nil {
			m.status = "config load/validation error: " + msg.err.Error()
			// An error whose repair is in registry.toml must say so here
			// of all places: this screen manages that file.
			if hint := config.RegistryFixHint(msg.err); hint != "" {
				m.status += " (" + hint + ")"
			}
			// The error can quote registry text (an id a hand edit left),
			// so the banner the Models and Aliases tabs show is made printable here, once.
			m.status = visibleLines(m.status)
		}
		return m, nil
	case modelsLoadedMsg:
		m.applyModels(msg)
		return m, nil
	case modelRemovedMsg:
		return m, m.applyModelRemoved(msg)
	case modelSavedMsg:
		return m, m.applyModelSaved(msg)
	case modelShrinkAskMsg:
		return m, m.applyModelShrinkAsk(msg)
	case aliasesLoadedMsg:
		m.applyAliases(msg)
		return m, nil
	case aliasSavedMsg:
		return m, m.applyAliasSaved(msg)
	case aliasRemovedMsg:
		return m, m.applyAliasRemoved(msg)
	case profilesLoadedMsg:
		m.applyProfiles(msg)
		return m, nil
	case profileSavedMsg:
		return m, m.applyProfileSaved(msg)
	case slotsLoadedMsg:
		m.applySlots(msg)
		return m, nil
	case slotSavedMsg:
		return m, m.applySlotSaved(msg)
	case filterMatchesMsg:
		return m, m.applyFilterMatches(msg)
	case setupObservedMsg:
		return m, m.applySetupObserved(msg)
	case setupPlannedMsg:
		m.applySetupPlanned(msg)
		return m, nil
	case setupAppliedMsg:
		return m, m.applySetupApplied(msg)
	case setupGatewayMsg:
		return m, m.applySetupGateway(msg)
	case setupRotatePlannedMsg:
		m.applySetupRotatePlanned(msg)
		return m, nil
	case setupRotatedMsg:
		return m, m.applySetupRotated(msg)
	case setupControlledMsg:
		return m, m.applySetupControlled(msg)
	case setupSettleMsg:
		if !m.setup.waiting {
			return m, nil // the wait ended (r or c, or an answer) before this tick
		}
		m.setup.waiting = false
		return m, m.observeSetupCmd()
	}
	switch m.tab {
	case TabSetup:
		return m.updateSetup(msg)
	case TabAliases:
		return m.updateAliases(msg)
	case TabProfiles:
		return m.updateProfiles(msg)
	case TabSlotProfiles:
		return m.updateSlots(msg)
	}
	return m.updateModels(msg)
}

// quit leaves the screen. There is nothing unsaved to ask about: every
// change is written to registry.toml when it is made.
func (m *model) quit() (tea.Model, tea.Cmd) {
	return m.leave()
}

// leave ends the program — once the registry write in flight, if there is
// one, has reported, and the Setup tab's apply or start/stop, if one is out.
// The write runs in a command; a program that ended before its message was
// handled would return Result{RegistryChanged: false} for a registry that did
// change, and the caller would skip the route sync it owes, or would drop an
// apply's result unread. So the quit is recorded and shown on the tab of the
// write it waits for, and applyModelRemoved, applyModelSaved,
// applyModelShrinkAsk (a save that stopped at its shrink question, nothing
// written), applyAliasSaved, applyAliasRemoved or finishSetupWrite, whichever
// the write reports to, issues it. That tab says
// the quit is waiting. A probe or an observation in flight holds nothing up.
func (m *model) leave() (tea.Model, tea.Cmd) {
	switch {
	case m.models.writing:
		m.quitPending, m.tab = true, TabModels
		return m, nil
	case m.aliases.writing:
		m.quitPending, m.tab = true, TabAliases
		return m, nil
	case m.profiles.writing:
		m.quitPending, m.tab = true, TabProfiles
		return m, nil
	case m.slots.writing:
		m.quitPending, m.tab = true, TabSlotProfiles
		return m, nil
	case m.setup.writing:
		m.quitPending, m.tab = true, TabSetup
		return m, nil
	}
	return m, tea.Quit
}

// heldQuit issues the quit that was held for a write (leave), if one was, and
// says whether it did; cmd is what the quit returned.
func (m *model) heldQuit() (cmd tea.Cmd, held bool) {
	if !m.quitPending {
		return nil, false
	}
	m.quitPending = false
	_, cmd = m.quit()
	return cmd, true
}

// registryWritten records that the tab by changed registry.toml: the caller
// owes a route sync, and the snapshots of the other tabs that read the
// registry are stale, so each reads again on its next visit (the Models tab's
// rows carry a model's alias guard; the Aliases tab's snapshot lists the
// models a target may name).
func (m *model) registryWritten(by Tab) {
	m.registryChanged = true
	if by != TabAliases {
		m.aliases.asked = false
	}
	if by != TabModels {
		m.models.asked = false
	}
	m.slots.asked = false
}

// refuseHeldQuit calls a quit held for a write off: the write was refused,
// and the refusal has to be read.
func (m *model) refuseHeldQuit() {
	m.quitPending = false
}

func (m *model) View() string {
	if !m.ready {
		return "Loading config..."
	}
	switch m.tab {
	case TabSetup:
		return m.setupTabView()
	case TabAliases:
		return m.aliasesView()
	case TabProfiles:
		return m.profilesView()
	case TabSlotProfiles:
		return m.slotsView()
	}
	return m.modelsView()
}

// resolveHome is the home directory f names: os.UserHomeDir when f is nil,
// and "" (no path is abbreviated) when it cannot be read.
func resolveHome(f func() (string, error)) string {
	if f == nil {
		f = os.UserHomeDir
	}
	home, err := f()
	if err != nil {
		return ""
	}
	return home
}

// Run starts the Models screen with the config already loaded by the caller.
// A non-nil cfgErr is kept as the load banner. The Result says whether the
// screen wrote the registry, in which case the caller owes the LiteLLM routes
// one sync; it is reported even when the program ends with an error, since
// the write happened.
func Run(theme themes.Theme, cfg *config.Config, cfgErr error, o Options, opts ...tea.ProgramOption) (Result, error) {
	m := newModel(theme, cfg, cfgErr)
	o.Models = o.Models.withDefaults()
	o.Aliases = o.Aliases.withDefaults()
	o.Profiles = o.Profiles.withDefaults()
	o.SlotProfiles = o.SlotProfiles.withDefaults()
	o.Setup = o.Setup.withDefaults()
	m.opts, m.tab = o, o.StartTab
	m.home = resolveHome(o.UserHome)
	allOpts := append([]tea.ProgramOption{tea.WithAltScreen()}, opts...)
	p := tea.NewProgram(m, allOpts...)
	_, err := p.Run()
	return Result{RegistryChanged: m.registryChanged}, err
}
