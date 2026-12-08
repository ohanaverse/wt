package modeleditor

import (
	"context"
	"errors"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/editorkit"
	"github.com/ohanaverse/local-ai-setup/wt/internal/localmodels"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modeladmin"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelsetup"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profileadmin"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profilehome"
	"github.com/ohanaverse/local-ai-setup/wt/internal/scores"
	"github.com/ohanaverse/local-ai-setup/wt/internal/slotedit"
	"github.com/ohanaverse/local-ai-setup/wt/internal/themes"
)

// Tab is one of the screen's tabs.
type Tab int

const (
	// TabModels manages the models in the shared registry.toml. Each change
	// there is written at once.
	TabModels Tab = iota
	// TabAliases manages the registry's aliases (one gateway id for one
	// model or a priority group): the same registry write and the same
	// checks as `wt-model alias set|rm`. It is a tab of its own, not a mode
	// of the Models table, so that table stays what it is.
	TabAliases
	// TabProfiles manages the automatic profiles of the wt-model home's
	// profiles.toml (the copy every session pulls): the same write and checks
	// as `wt-model profile on|off`. It is not a registry change.
	TabProfiles
	// TabSlotProfiles manages the slot profiles of the wt-model home's
	// slot-profiles.toml: the write and checks of `wt-model profile slots
	// add|set|rm`. It is not a registry change.
	TabSlotProfiles
	// TabSetup sets up and controls wt-model on this machine (local mode:
	// its LaunchAgent, token and the LiteLLM it fronts) or chooses native.
	// Nothing is written until a plan is confirmed.
	TabSetup
)

// tabNames are the tabs in the order they are drawn and switched.
var tabNames = []string{"Models", "Aliases", "Profiles", "Slot profiles", "Setup"}

// nextTab is the tab the tab key goes to: Models, Aliases, Profiles, Slot
// profiles, Setup, and round to Models again.
func nextTab(t Tab) Tab { return Tab((int(t) + 1) % len(tabNames)) }

// Options are what the Models screen is opened with.
type Options struct {
	// StartTab is the tab shown first.
	StartTab Tab
	// Models are the functions the Models tab reaches the machine through.
	// Run fills in the real ones for any left nil.
	Models ModelsDeps
	// Aliases are the functions the Aliases tab reaches the machine through,
	// beside Models.Load, which reads its config. Run fills in the defaults
	// for any left nil.
	Aliases AliasDeps
	// Profiles are the functions the Profiles tab reads and writes the
	// wt-model home's profiles.toml through. Run fills in the real ones.
	Profiles ProfilesDeps
	// SlotProfiles are the functions the Slot profiles tab reads and writes
	// the wt-model home's slot-profiles.toml through, beside Models.Load,
	// which reads the registry its slot ids are checked against. Run fills in
	// the real ones.
	SlotProfiles SlotProfilesDeps
	// Setup are the functions the Setup tab reaches the machine through.
	// Run fills in the real ones for any left nil.
	Setup SetupDeps
	// UserHome is the home directory paths are abbreviated against; nil
	// means os.UserHomeDir. It is read once, in Run.
	UserHome func() (string, error)
	// SetupListen is `wt-model setup --listen ADDR`: the Setup tab's listen
	// field shows it, in place of wt's agent's listen, until the user edits
	// the fields. Empty: the agent's listen, else an empty field (the
	// default address).
	SetupListen string
	// AllowNonLoopback is `wt-model setup --allow-non-loopback`: every plan
	// the Setup tab asks for carries it (modelsetup.AdminWant), so a local
	// plan accepts 0.0.0.0:<port> with its warning instead of refusing it.
	AllowNonLoopback bool
}

// ModelsDeps are the Models tab's ways out of the program: reading the
// config, probing the providers, and what an add needs. Each is called from a
// tea.Cmd, never from Update, so a slow provider cannot freeze the screen.
// They are fields rather than package variables so that a test hands the tab
// a machine of its own.
type ModelsDeps struct {
	// Load re-reads config.toml and the registry (config.Load).
	Load func() (*config.Config, error)
	// Probe is one inventory round (localmodels.Inventory).
	Probe func(*config.Config) localmodels.Snapshot
	// SeedEnv describes the machine an add seeds provider rows for
	// (config.DefaultSeedEnv).
	SeedEnv func() config.SeedEnv
	// Capabilities asks ollama what a model can do
	// (modeladmin.OllamaCapabilities).
	Capabilities func(cfg *config.Config, name string) (map[string]any, error)
}

func (d ModelsDeps) withDefaults() ModelsDeps {
	if d.Load == nil {
		d.Load = config.Load
	}
	if d.Probe == nil {
		d.Probe = localmodels.Inventory
	}
	if d.SeedEnv == nil {
		d.SeedEnv = config.DefaultSeedEnv
	}
	if d.Capabilities == nil {
		d.Capabilities = modeladmin.OllamaCapabilities
	}
	return d
}

// AliasDeps are the Aliases tab's ways out of the program, beside
// ModelsDeps.Load (the config). Each is called from a tea.Cmd, never from
// Update, and each is a field rather than a package variable so that a test
// hands the tab a machine of its own.
type AliasDeps struct {
	// Routed is the alias ids LiteLLM's database has a row for, and a warning
	// when it could not be read. A nil map means unknown: the ROUTED column
	// shows "?" and the footer says why (the warning, else a generic line).
	// It reads ids only, never a row's params.
	Routed func(ctx context.Context, cfg *config.Config) (map[string]bool, string)
	// Sessions is the running model server's live client sessions per alias
	// id. An error means the server is running and its sessions could not be
	// read: the remove guard then refuses, as `alias rm` does without
	// --force-in-use. A nil map and no error means no server is running: the
	// column shows "-" and nothing is in use.
	Sessions func(ctx context.Context) (map[string]int, error)
	// Scores is the joiner the target review scores its rows with (nil: it
	// scores nothing) and one line saying why scores or the identity catalog
	// are unavailable, "" when they are fine. The line never starts with
	// "scores: ": the screen adds that prefix.
	Scores func(ctx context.Context) (scores.Joiner, string)
	// Now is the clock a review reads, so a test fixes the time. Default
	// time.Now.
	Now func() time.Time
}

func (d AliasDeps) withDefaults() AliasDeps {
	if d.Routed == nil {
		d.Routed = func(context.Context, *config.Config) (map[string]bool, string) { return nil, "" }
	}
	if d.Sessions == nil {
		d.Sessions = func(context.Context) (map[string]int, error) { return nil, nil }
	}
	if d.Scores == nil {
		d.Scores = func(context.Context) (scores.Joiner, string) { return nil, "" }
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	return d
}

// ProfilesDeps are the Profiles tab's ways to the wt-model home's
// profiles.toml. Each is called from a tea.Cmd, never from Update. They read
// and write the host file itself, never the model server's served copy.
type ProfilesDeps struct {
	// Load reads the file with its modification time
	// (profileadmin.Read(profilehome.AutoPath())).
	Load func() (profileadmin.File, error)
	// Save applies edit to the file, refusing with slotedit.ErrChanged when
	// its modification time is no longer mtime (the one Load gave) and
	// refusing an entry the edit leaves failing the agents' checks
	// (profileadmin.SaveAuto). It returns the backup's path, "" when the file
	// was created.
	Save func(mtime time.Time, edit func([]byte) ([]byte, error)) (string, error)
}

func (d ProfilesDeps) withDefaults() ProfilesDeps {
	if d.Load == nil {
		d.Load = func() (profileadmin.File, error) { return profileadmin.Read(profilehome.AutoPath()) }
	}
	if d.Save == nil {
		d.Save = func(mtime time.Time, edit func([]byte) ([]byte, error)) (string, error) {
			return profileadmin.SaveAuto(profilehome.AutoPath(), mtime, edit)
		}
	}
	return d
}

// SlotProfilesDeps are the Slot profiles tab's ways to the wt-model home's
// slot-profiles.toml, read and written as the host file itself.
type SlotProfilesDeps struct {
	// Load reads the file with its modification time
	// (profileadmin.Read(profilehome.SlotPath())).
	Load func() (profileadmin.File, error)
	// Save applies edit under o (profileadmin.SlotEditOptions or
	// SlotRemoveOptions), refusing with slotedit.ErrChanged when the file's
	// modification time is no longer mtime (profileadmin.SaveSlots).
	Save func(mtime time.Time, edit func([]byte) ([]byte, error), o slotedit.Options) (string, error)
}

func (d SlotProfilesDeps) withDefaults() SlotProfilesDeps {
	if d.Load == nil {
		d.Load = func() (profileadmin.File, error) { return profileadmin.Read(profilehome.SlotPath()) }
	}
	if d.Save == nil {
		d.Save = func(mtime time.Time, edit func([]byte) ([]byte, error), o slotedit.Options) (string, error) {
			return profileadmin.SaveSlots(profilehome.SlotPath(), mtime, edit, o)
		}
	}
	return d
}

// SetupDeps are the Setup tab's ways out of the program. Each is called from
// a tea.Cmd, never from Update.
type SetupDeps struct {
	// Observe reads the machine's model-server state.
	Observe func(ctx context.Context, o modelsetup.ObserveOptions) modelsetup.State
	// Plan turns a state and a wish into the steps that would apply it.
	Plan func(st modelsetup.State, want modelsetup.Desired) (modelsetup.Plan, error)
	// Apply runs a plan, reporting each step through progress.
	Apply func(ctx context.Context, p modelsetup.Plan, progress func(string)) modelsetup.Result
	// Control starts, stops or restarts a service.
	Control func(ctx context.Context, a modelsetup.ControlAction) error
	// SetGateway writes the [gateway] subscription switch (g, #693).
	SetGateway func(on bool) (config.GatewayWrite, error)
	// RotatePlan plans the token rotation T offers; RotateApply runs it.
	RotatePlan  func(ctx context.Context) (modelsetup.ServicePlan, error)
	RotateApply func(ctx context.Context, p modelsetup.ServicePlan, progress func(string)) modelsetup.ServiceResult
}

// SetupDepsFromEnv builds every dep over env, so a caller can inject its own
// Env (cmd/wt-model adds the routes it wants this way).
func SetupDepsFromEnv(env modelsetup.Env) SetupDeps {
	return SetupDeps{
		Observe: func(ctx context.Context, o modelsetup.ObserveOptions) modelsetup.State {
			return modelsetup.Observe(ctx, env, o)
		},
		Plan: modelsetup.BuildPlan,
		Apply: func(ctx context.Context, p modelsetup.Plan, progress func(string)) modelsetup.Result {
			return modelsetup.Apply(ctx, env, p, progress)
		},
		Control: func(ctx context.Context, a modelsetup.ControlAction) error {
			return modelsetup.Control(ctx, env, a)
		},
		SetGateway: func(on bool) (config.GatewayWrite, error) {
			if env.SetGateway == nil {
				return config.GatewayWrite{}, errors.New("this build cannot write the gateway switch")
			}
			return env.SetGateway(on)
		},
		RotatePlan: func(ctx context.Context) (modelsetup.ServicePlan, error) {
			st := modelsetup.ObserveService(ctx, env, modelsetup.ServiceObserve{})
			return modelsetup.BuildServicePlan(st, modelsetup.ServiceWant{Op: modelsetup.OpRotate})
		},
		RotateApply: func(ctx context.Context, p modelsetup.ServicePlan, progress func(string)) modelsetup.ServiceResult {
			return modelsetup.ApplyService(ctx, env, p, progress)
		},
	}
}

func (d SetupDeps) withDefaults() SetupDeps {
	def := SetupDepsFromEnv(modelsetup.DefaultEnv())
	if d.Observe == nil {
		d.Observe = def.Observe
	}
	if d.Plan == nil {
		d.Plan = def.Plan
	}
	if d.Apply == nil {
		d.Apply = def.Apply
	}
	if d.Control == nil {
		d.Control = def.Control
	}
	if d.SetGateway == nil {
		d.SetGateway = def.SetGateway
	}
	if d.RotatePlan == nil {
		d.RotatePlan = def.RotatePlan
	}
	if d.RotateApply == nil {
		d.RotateApply = def.RotateApply
	}
	return d
}

// Result is what the screen did that its caller has to act on.
type Result struct {
	// RegistryChanged is true when the Models or Aliases tab wrote
	// registry.toml (a write of the Profiles or Slot profiles tab is not one). The
	// tab does not sync the LiteLLM routes itself — several changes in a row
	// would restart the proxy once each — so the caller runs one sync now.
	RegistryChanged bool
}

// tabBar is the screen's first line: every tab, the current one in brackets
// (and in the accent colour, where there is colour) so that it reads as
// current on a terminal without any.
func tabBar(theme themes.Theme, current Tab) string {
	return editorkit.TabBar(theme, tabNames, int(current))
}

// tabShortNames are the names a narrow terminal's tab bar uses ("" keeps the
// name).
var tabShortNames = []string{"", "", "", "Slots", ""}

// tabBar is the screen's tab bar fitted to the terminal's width: five tabs
// are wider than 40 columns, so a narrow terminal gets a shorter form
// (editorkit.TabBarFit). Before a size arrives it is tabBar.
func (m *model) tabBar(current Tab) string {
	return editorkit.TabBarFit(m.theme, tabNames, tabShortNames, int(current), m.width)
}
