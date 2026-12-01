package agents

import (
	"slices"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/catalog"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
)

// windowModels returns a constructor for "provider/model_name" ids whose
// models carry the HostContext the model server reports, from windows (0 or
// absent: none, as a model with no registry window has). It clears the user's own variable
// unless a test sets it. The server decides the window (the registry's
// context_window only, #470, internal/modelserver's
// TestCatalogContextIsTheRegistryWindowOnly); the driver reads only
// HostContext.
func windowModels(t *testing.T, windows map[string]int) func(id string) config.Model {
	t.Helper()
	t.Setenv(claudeContextVar, "")
	return func(id string) config.Model {
		p, n, _ := strings.Cut(id, "/")
		return config.Model{ID: id, ProviderID: p, ModelName: n, HostContext: windows[id]}
	}
}

// TestClaudeBuildDeclaresTheHostWindow pins #405 for a single-model launch:
// a gateway-routed model whose HostContext (the window the model server's
// catalog carries, the registry's context_window) is set gets
// CLAUDE_CODE_MAX_CONTEXT_TOKENS, so Claude Code stops assuming 200K and
// printing its "isn't recognized" notice. A model with no entry, an entry
// with no context (a model with no registry window) and a native model get nothing: wt has no
// number to give, and the notice is Claude's own message.
func TestClaudeBuildDeclaresTheHostWindow(t *testing.T) {
	model := windowModels(t, map[string]int{"ollama/glm-5.3:cloud": 1048576})
	for _, tc := range []struct {
		name string
		m    config.Model
		want []string
	}{
		{"cloud with a window", model("ollama/glm-5.3:cloud"), []string{"1048576"}},
		{"no registry window", model("ollama/qwen3.8:27b-mlx"), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lc := claudeDriver{}.Build(tc.m, false, litellmRoute(tc.m))
			if got := envValues(lc.Env, claudeContextVar); !slices.Equal(got, tc.want) {
				t.Errorf("%s entries = %v, want %v", claudeContextVar, got, tc.want)
			}
			// wt clears nothing for it: a user's own export is theirs.
			if slices.Contains(lc.ClearEnv, claudeContextVar) {
				t.Errorf("ClearEnv = %v, want it to leave %s alone", lc.ClearEnv, claudeContextVar)
			}
		})
	}
	native := config.Model{ID: "claude/opus", ProviderID: "claude", ModelName: "opus", Native: true}
	if got := envValues(claudeDriver{}.Build(native, false, config.Route{}).Env, claudeContextVar); got != nil {
		t.Errorf("native model got %v, want nothing", got)
	}
}

// TestClaudeWindowYieldsToTheUsersOwnValue verifies a variable already set in
// the environment wt started from is left alone, on both launch paths: it is
// one value per session and the user chose theirs. wt adding its own would
// override a deliberate smaller window.
func TestClaudeWindowYieldsToTheUsersOwnValue(t *testing.T) {
	m := windowModels(t, map[string]int{"ollama/glm-5.3:cloud": 1048576})("ollama/glm-5.3:cloud")
	t.Setenv(claudeContextVar, "123456")
	if got := envValues(claudeDriver{}.Build(m, false, litellmRoute(m)).Env, claudeContextVar); got != nil {
		t.Errorf("single-model launch set %v over the user's value", got)
	}
	in := slotTestInput(false)
	in.Models["sonnet"] = m
	sc, err := claudeDriver{}.BuildSlots(in)
	if err != nil {
		t.Fatal(err)
	}
	if _, set := slotSettings(t, sc.Args)["env"].(map[string]any)[claudeContextVar]; set {
		t.Error("slot profile set the variable over the user's value")
	}
}

// TestClaudeBuildSlotsDeclaresTheSmallestSlotWindow pins the slot-profile
// rule (#471): the variable is one value per session and /model can move the
// session onto any slot, so it carries the smallest window among the slots
// that have one, provided the default slot has one. A slot with no window (a
// model with no registry window) is ignored and does not veto; a default slot with none
// declares nothing even when another slot has one; and a profile's own env or
// config_content.env value for it wins.
func TestClaudeBuildSlotsDeclaresTheSmallestSlotWindow(t *testing.T) {
	model := windowModels(t, map[string]int{"openrouter/big": 1000000, "openrouter/small": 200000})
	build := func(t *testing.T, mutate func(*profiles.SlotBuildInput)) map[string]any {
		t.Helper()
		in := slotTestInput(false)
		in.Models["sonnet"] = model("openrouter/big")
		in.Models["opus"] = model("openrouter/small")
		in.Models["haiku"] = model("ollama/local")
		if mutate != nil {
			mutate(&in)
		}
		sc, err := claudeDriver{}.BuildSlots(in)
		if err != nil {
			t.Fatal(err)
		}
		return slotSettings(t, sc.Args)["env"].(map[string]any)
	}

	if got := build(t, nil)[claudeContextVar]; got != "200000" {
		t.Errorf("default sonnet 1M, opus 200K: %s = %v, want the smallest, 200000 (a /model opus must not keep 1M)", claudeContextVar, got)
	}
	if got := build(t, func(in *profiles.SlotBuildInput) { in.Models["opus"] = model("openrouter/big") })[claudeContextVar]; got != "1000000" {
		t.Errorf("every slot with a window has 1M, one local slot beside them: %s = %v, want 1000000 (the local slot does not veto)", claudeContextVar, got)
	}
	if _, set := build(t, func(in *profiles.SlotBuildInput) { in.Default = "haiku" })[claudeContextVar]; set {
		t.Error("default haiku (a model with no registry window) declared a window from another slot")
	}
	if got := build(t, func(in *profiles.SlotBuildInput) { in.Env[claudeContextVar] = "4242" })[claudeContextVar]; got != "4242" {
		t.Errorf("profile env value lost: %v", got)
	}
	got := build(t, func(in *profiles.SlotBuildInput) {
		in.ConfigContent["env"].(map[string]any)[claudeContextVar] = "5151"
	})[claudeContextVar]
	if got != "5151" {
		t.Errorf("config_content.env value lost: %v", got)
	}
}

// TestClaudeBuildSlotsOpusplanTakesTheSmallerWindow verifies opusplan, which
// is the opus slot's model in plan mode and the sonnet slot's otherwise,
// declares the smaller of the two windows, and nothing when either has none:
// a window known for one says nothing about the other, which may be smaller.
func TestClaudeBuildSlotsOpusplanTakesTheSmallerWindow(t *testing.T) {
	model := windowModels(t, map[string]int{"openrouter/big": 1000000, "openrouter/small": 200000})
	run := func(opus, sonnet string) (string, bool) {
		in := slotTestInput(false)
		in.Default = claudeOpusplan
		in.Models["opus"] = model(opus)
		in.Models["sonnet"] = model(sonnet)
		sc, err := claudeDriver{}.BuildSlots(in)
		if err != nil {
			t.Fatal(err)
		}
		v, ok := slotSettings(t, sc.Args)["env"].(map[string]any)[claudeContextVar].(string)
		return v, ok
	}
	if v, ok := run("openrouter/big", "openrouter/small"); !ok || v != "200000" {
		t.Errorf("opus big, sonnet small: %q, %v; want 200000", v, ok)
	}
	if v, ok := run("openrouter/small", "openrouter/big"); !ok || v != "200000" {
		t.Errorf("opus small, sonnet big: %q, %v; want 200000", v, ok)
	}
	if v, ok := run("openrouter/big", "ollama/local"); ok {
		t.Errorf("one slot with no window declared %q, want nothing", v)
	}
	// And a slot outside the pair that has a smaller window lowers it, as for
	// any default (#471): /model can still move the session there.
	in := slotTestInput(false)
	in.Default = claudeOpusplan
	big := model("openrouter/big")
	in.Models["opus"], in.Models["sonnet"] = big, big
	in.Models["haiku"] = model("openrouter/small")
	sc, err := claudeDriver{}.BuildSlots(in)
	if err != nil {
		t.Fatal(err)
	}
	if v := slotSettings(t, sc.Args)["env"].(map[string]any)[claudeContextVar]; v != "200000" {
		t.Errorf("opusplan with a smaller haiku: %v, want 200000", v)
	}
}

// aliasModel is the session's model for an alias row as the model server
// sends it (#596): id and gateway id the alias id, model name its bare name,
// Context the minimum over its targets' windows (0 when one is unknown),
// converted by catalog.ToModel as every launch path converts a row.
func aliasModel(name, loc string, context int, targets ...modelapi.AliasTarget) config.Model {
	id := "alias/" + name
	return catalog.ToModel(modelapi.Row{ID: id, GatewayID: id, ProviderID: "alias", Family: "alias", ModelName: name,
		Kind: modelapi.KindAlias, Location: loc, Context: context, Registered: true,
		State: modelapi.StateRunning, Action: modelapi.ActionLaunch, Targets: targets})
}

// TestClaudeSlotWithAliasDeclaresItsWindow pins a claude slot naming an
// alias: the slot's model variable carries the alias id (the gateway routes
// it to the alias's database rows), its _NAME the alias's bare name, and the
// declared window is the alias's (the server's minimum over its targets)
// under the unchanged slot rule; an alias the server sends no window for (a
// missing or native target, or an older server's unknown one) declares
// nothing as the default slot. Over-declaring
// would make Claude Code compact too late on the smaller target.
func TestClaudeSlotWithAliasDeclaresItsWindow(t *testing.T) {
	t.Setenv(claudeContextVar, "")
	build := func(t *testing.T, m config.Model) map[string]any {
		t.Helper()
		in := slotTestInput(false)
		in.Models["sonnet"] = m
		sc, err := claudeDriver{}.BuildSlots(in)
		if err != nil {
			t.Fatal(err)
		}
		return slotSettings(t, sc.Args)["env"].(map[string]any)
	}
	group := aliasModel("sonnet-main", "cloud", 200000,
		modelapi.AliasTarget{ID: "openrouter/big", Order: 1, ProviderID: "openrouter", Location: "cloud", Context: 1000000},
		modelapi.AliasTarget{ID: "omlx/small", Order: 2, ProviderID: "omlx", Location: "local", Context: 200000})
	env := build(t, group)
	for k, want := range map[string]string{
		"ANTHROPIC_DEFAULT_SONNET_MODEL":      "alias/sonnet-main",
		"ANTHROPIC_DEFAULT_SONNET_MODEL_NAME": "sonnet-main",
		claudeContextVar:                      "200000",
	} {
		if got := env[k]; got != want {
			t.Errorf("%s = %v, want %q", k, got, want)
		}
	}
	unknown := aliasModel("sonnet-main", "cloud", 0,
		modelapi.AliasTarget{ID: "openrouter/big", Order: 1, ProviderID: "openrouter", Location: "cloud", Context: 1000000},
		modelapi.AliasTarget{ID: "omlx/small", Order: 2, ProviderID: "omlx", Location: "local"})
	if v, set := build(t, unknown)[claudeContextVar]; set {
		t.Errorf("an alias with an unknown target declared %v, want nothing", v)
	}
}

// TestClaudeSlotWithTwoAliasesDeclaresTheMinimum pins the slot rule over two
// aliases: sonnet (the default) a cloud alias, haiku a local-only alias whose
// target has a registry context_window (#626). /model can move the session
// onto haiku, so the declared window is the smaller, haiku's; a session that
// dropped a local row's window would keep sonnet's and overrun haiku.
func TestClaudeSlotWithTwoAliasesDeclaresTheMinimum(t *testing.T) {
	t.Setenv(claudeContextVar, "")
	in := slotTestInput(false)
	in.Models["sonnet"] = aliasModel("sonnet-main", "cloud", 400000,
		modelapi.AliasTarget{ID: "openrouter/big", Order: 1, ProviderID: "openrouter", Location: "cloud", Context: 400000})
	in.Models["haiku"] = aliasModel("haiku-local", "local", 131072,
		modelapi.AliasTarget{ID: "omlx/small", Order: 1, ProviderID: "omlx", Location: "local", Context: 131072})
	sc, err := claudeDriver{}.BuildSlots(in)
	if err != nil {
		t.Fatal(err)
	}
	env := slotSettings(t, sc.Args)["env"].(map[string]any)
	if got := env[claudeContextVar]; got != "131072" {
		t.Errorf("%s = %v, want 131072 (the local alias's window)", claudeContextVar, got)
	}
	if got := env["ANTHROPIC_DEFAULT_HAIKU_MODEL"]; got != "alias/haiku-local" {
		t.Errorf("ANTHROPIC_DEFAULT_HAIKU_MODEL = %v, want alias/haiku-local", got)
	}
}

// TestWindowNote pins #689's launch-time note for an unknown window (what an
// older server, before the window chain, sends as context 0): only claude and
// pi, only a non-native gateway model with no window, naming the fix; an alias
// names the target that has none.
func TestWindowNote(t *testing.T) {
	known := config.Model{ID: "ollama/a:cloud", HostContext: 1000}
	unknown := config.Model{ID: "omlx/b", GatewayID: "omlx/b"}
	alias := config.Model{ID: "alias/x", GatewayID: "alias/x", WindowLimiter: "omlx/b"}
	native := config.Model{ID: "claude/opus", Native: true}
	if got := WindowNote("claude", known, native); got != "" {
		t.Errorf("known + native = %q, want none", got)
	}
	if got := WindowNote("codex", unknown); got != "" {
		t.Errorf("codex = %q, want none", got)
	}
	got := WindowNote("claude", known, unknown)
	for _, want := range []string{"omlx/b", "claude assumes 200K", "wt-model model edit omlx/b --context-window N"} {
		if !strings.Contains(got, want) {
			t.Errorf("claude note %q lacks %q", got, want)
		}
	}
	if got := WindowNote("pi", unknown); !strings.Contains(got, "pi assumes 262144") {
		t.Errorf("pi note = %q", got)
	}
	got = WindowNote("claude", alias)
	if !strings.Contains(got, "alias/x") || !strings.Contains(got, "wt-model model edit omlx/b --context-window N") {
		t.Errorf("alias note = %q", got)
	}
}

// TestWindowNoteDefaultSource pins the default-window note (context-window
// defaults, Task 5): a non-native model whose window is the server's default
// (HostContextSource "default") is declared like any window, but the launch
// says it is a guess and how to state it. claude and pi say the same
// sentence; a stated window ("set", or "" from an older server) says
// nothing; an unknown window (HostContext 0) keeps the old note; an alias row
// names its WindowLimiter, the target to fix, in both places.
func TestWindowNoteDefaultSource(t *testing.T) {
	guess := config.Model{ID: "omlx/g", GatewayID: "omlx/g", HostContext: 262144, HostContextSource: "default"}
	want := "omlx/g has no stated context window: using the default 262144; set it with `wt-model model edit omlx/g --context-window N`"
	for _, agent := range []string{"claude", "pi"} {
		if got := WindowNote(agent, guess); got != want {
			t.Errorf("%s note = %q, want %q", agent, got, want)
		}
	}
	if got := WindowNote("codex", guess); got != "" {
		t.Errorf("codex note = %q, want none", got)
	}
	for _, src := range []string{"set", "derived", ""} {
		m := guess
		m.HostContextSource = src
		if got := WindowNote("claude", m); got != "" {
			t.Errorf("source %q note = %q, want none", src, got)
		}
	}
	native := config.Model{ID: "claude/opus", Native: true, HostContext: 262144, HostContextSource: "default"}
	if got := WindowNote("claude", native); got != "" {
		t.Errorf("native note = %q, want none", got)
	}
	unknown := config.Model{ID: "omlx/b", GatewayID: "omlx/b"}
	if got := WindowNote("claude", unknown); !strings.Contains(got, "omlx/b has no known context window: claude assumes 200K") {
		t.Errorf("unknown note = %q, want the old note", got)
	}
	alias := config.Model{ID: "alias/x", GatewayID: "alias/x", HostContext: 262144, HostContextSource: "default", WindowLimiter: "omlx/g"}
	if got := WindowNote("claude", alias); got != want {
		t.Errorf("alias note = %q, want %q", got, want)
	}
	known := config.Model{ID: "ollama/a:cloud", HostContext: 1000, HostContextSource: "set"}
	if got := WindowNote("claude", known, guess); got != want {
		t.Errorf("stated + default note = %q, want %q", got, want)
	}
}

// TestEnvWindowValue pins the helper that reads the window variable out of an
// exec.Cmd-style environment: the last entry wins (as in a process
// environment), an absent variable is not found, and an empty value is found.
func TestEnvWindowValue(t *testing.T) {
	for _, tc := range []struct {
		name  string
		env   []string
		want  string
		found bool
	}{
		{"absent", []string{"A=1", "CLAUDE_CODE_MAX_CONTEXT_TOKENS_X=2"}, "", false},
		{"one", []string{"A=1", "CLAUDE_CODE_MAX_CONTEXT_TOKENS=5"}, "5", true},
		{"last wins", []string{"CLAUDE_CODE_MAX_CONTEXT_TOKENS=5", "CLAUDE_CODE_MAX_CONTEXT_TOKENS=7"}, "7", true},
		{"empty", []string{"CLAUDE_CODE_MAX_CONTEXT_TOKENS="}, "", true},
	} {
		if got, found := EnvWindowValue(tc.env); got != tc.want || found != tc.found {
			t.Errorf("%s: EnvWindowValue = (%q, %v), want (%q, %v)", tc.name, got, found, tc.want, tc.found)
		}
	}
}

// TestLaunchWindowNote pins when a single-model launch prints the window
// note: a claude default-source model is noted although wt declared it in the
// command's environment, silenced by the user's own declaration or a
// different value in the command's environment; an unknown window is
// silenced by any declaration; other agents follow WindowNote.
func TestLaunchWindowNote(t *testing.T) {
	guess := config.Model{ID: "omlx/g", HostContext: 262144, HostContextSource: "default"}
	unknown := config.Model{ID: "omlx/b"}
	stated := config.Model{ID: "omlx/s", HostContext: 1000, HostContextSource: "set"}
	own := []string{claudeContextVar + "=262144"}
	other := []string{claudeContextVar + "=100000"}
	for _, tc := range []struct {
		name     string
		agent    string
		m        config.Model
		cmd, usr []string
		note     bool
	}{
		{"default, wt declared", "claude", guess, own, nil, true},
		{"default, user declared", "claude", guess, own, other, false},
		{"default, cmd differs", "claude", guess, other, nil, false},
		{"default, cmd silent", "claude", guess, nil, nil, true},
		{"unknown, wt-less", "claude", unknown, nil, nil, true},
		{"unknown, cmd declared", "claude", unknown, own, nil, false},
		{"unknown, user declared", "claude", unknown, nil, own, false},
		{"stated", "claude", stated, []string{claudeContextVar + "=1000"}, nil, false},
		{"pi default", "pi", guess, nil, own, true},
	} {
		if got := LaunchWindowNote(tc.agent, tc.m, tc.cmd, tc.usr); (got != "") != tc.note {
			t.Errorf("%s: note = %q, want note=%v", tc.name, got, tc.note)
		}
	}
}

// TestProfileWindowEnv pins what a launch profile adds to Claude Code's
// context-window variable, read before the profile is applied: its env value,
// else config_content.env's (config_defaults.env below that), as "KEY=VALUE"
// entries in rising precedence, so LaunchWindowNote's last-entry-wins reading
// sees the value the session gets. Without it a profile that sets its own
// window still got "using the default 262144", false for that launch.
func TestProfileWindowEnv(t *testing.T) {
	if got := ProfileWindowEnv(profiles.ResolvedProfile{Env: map[string]string{"OTHER": "1"}}); len(got) != 0 {
		t.Errorf("no window key: %v, want none", got)
	}
	rp := profiles.ResolvedProfile{
		Env:            map[string]string{claudeContextVar: "100000"},
		ConfigDefaults: map[string]any{"env": map[string]any{claudeContextVar: "150000"}},
		ConfigContent:  map[string]any{"env": map[string]any{claudeContextVar: 120000}},
	}
	want := []string{claudeContextVar + "=100000", claudeContextVar + "=150000", claudeContextVar + "=120000"}
	if got := ProfileWindowEnv(rp); !slices.Equal(got, want) {
		t.Errorf("ProfileWindowEnv = %v, want %v", got, want)
	}
	guess := config.Model{ID: "omlx/g", HostContext: 262144, HostContextSource: "default"}
	own := []string{claudeContextVar + "=262144"}
	if got := LaunchWindowNote("claude", guess, append(own, ProfileWindowEnv(rp)...), nil); got != "" {
		t.Errorf("a profile declaring its own window: note %q, want none", got)
	}
}

// TestSlotWindowNoteDefaultSource pins the same note for a slot profile: a
// profile with no `context` whose default slot (or another slot with a
// window) rests on a default window names that model and the fix, though the
// default is declared like any window. A profile `context` key, the user's
// own variable in the profile env or config_content.env, or only stated
// windows say nothing.
func TestSlotWindowNoteDefaultSource(t *testing.T) {
	guess := config.Model{ID: "omlx/g", HostContext: 262144, HostContextSource: "default"}
	stated := config.Model{ID: "ollama/s", HostContext: 131072, HostContextSource: "set"}
	other := config.Model{ID: "omlx/o", HostContext: 262144, HostContextSource: "default"}
	want := "omlx/g has no stated context window: using the default 262144; set it with `wt-model model edit omlx/g --context-window N`"
	launch := func(def config.Model, slots map[string]config.Model) profiles.SlotLaunch {
		models := map[string]config.Model{}
		for _, s := range claudeSlots {
			models[s] = def
		}
		for s, m := range slots {
			models[s] = m
		}
		return profiles.SlotLaunch{Agent: "claude", Models: models, Default: "opus"}
	}
	if got := SlotWindowNote(launch(guess, nil)); got != want {
		t.Errorf("default slot note = %q, want %q", got, want)
	}
	// A default-source slot that does not set the declared window says
	// nothing: with a 131072 default slot the session declares 131072, so
	// "using the default 262144" for the haiku slot would name a number the
	// session does not declare (and the picker calls the window derived).
	if got := SlotWindowNote(launch(stated, map[string]config.Model{"haiku": other})); got != "" {
		t.Errorf("non-binding other slot note = %q, want none", got)
	}
	if got := SlotWindowNote(launch(guess, map[string]config.Model{"haiku": stated})); got != "" {
		t.Errorf("non-binding default slot note = %q, want none", got)
	}
	// A default-source slot that is the binding one (the smallest window,
	// which the session declares) is still noted.
	big := config.Model{ID: "ollama/big", HostContext: 1000000, HostContextSource: "set"}
	wantOther := strings.ReplaceAll(want, "omlx/g", "omlx/o")
	if got := SlotWindowNote(launch(big, map[string]config.Model{"haiku": other})); got != wantOther {
		t.Errorf("binding other slot note = %q, want %q", got, wantOther)
	}
	if got := SlotWindowNote(launch(stated, nil)); got != "" {
		t.Errorf("stated windows note = %q, want none", got)
	}
	sl := launch(guess, nil)
	sl.Context = 100000
	if got := SlotWindowNote(sl); got != "" {
		t.Errorf("profile context note = %q, want none", got)
	}
	sl = launch(guess, nil)
	sl.Env = map[string]string{claudeContextVar: "1"}
	if got := SlotWindowNote(sl); got != "" {
		t.Errorf("profile env note = %q, want none", got)
	}
	sl = launch(guess, nil)
	sl.ConfigContent = map[string]any{"env": map[string]any{claudeContextVar: "1"}}
	if got := SlotWindowNote(sl); got != "" {
		t.Errorf("config_content.env note = %q, want none", got)
	}
	unknown := config.Model{ID: "omlx/b"}
	if got := SlotWindowNote(launch(unknown, nil)); !strings.Contains(got, "omlx/b has no known context window") {
		t.Errorf("unknown default note = %q, want the old note", got)
	}
}

// TestSlotLaunchWindowNote pins the one rule both launch paths (cmd/wt-session's
// slot launch and the picker's) print a slot profile's default-window note by
// (#780): SlotWindowNote, silent when the environment wt was started from
// declares a window, whatever else that environment holds.
func TestSlotLaunchWindowNote(t *testing.T) {
	guess := config.Model{ID: "omlx/g", HostContext: 262144, HostContextSource: "default"}
	models := map[string]config.Model{}
	for _, s := range claudeSlots {
		models[s] = guess
	}
	sl := profiles.SlotLaunch{Agent: "claude", Models: models, Default: "opus"}
	if got := SlotLaunchWindowNote(sl, []string{"HOME=/x"}); got != SlotWindowNote(sl) || got == "" {
		t.Errorf("no declaration: note = %q, want SlotWindowNote's %q", got, SlotWindowNote(sl))
	}
	if got := SlotLaunchWindowNote(sl, []string{"HOME=/x", claudeContextVar + "=131072"}); got != "" {
		t.Errorf("user declares a window: note = %q, want none", got)
	}
	if got := SlotLaunchWindowNote(sl, []string{claudeContextVar + "="}); got == "" {
		t.Error("an empty value is no declaration: want the note")
	}
}
