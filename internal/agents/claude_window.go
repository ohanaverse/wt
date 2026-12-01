package agents

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
	"github.com/ohanaverse/local-ai-setup/wt/internal/windows"
)

// claudeContextVar is the variable Claude Code reads for the context window
// of a model it does not recognize. Without it a model id the proxy routes
// (anything that is not an Anthropic id) gets an assumed 200K window and the
// startup notice `Model "..." isn't recognized`.
const claudeContextVar = "CLAUDE_CODE_MAX_CONTEXT_TOKENS"

// claudeWindow is the context window, in tokens, of every one of models, the
// smallest of them: each model's HostContext, the window the model server
// reports for it (the windows chain: its registry context_window, else the
// default 262144, never a scorer's file, #626, #405, #470; for an alias, its
// own context_window, else the minimum over its targets, #596). It reports
// false when any model is native (Claude Code knows those) or has no
// HostContext (an older server's unknown window): a window for some of the
// models says nothing about the others, which may be smaller.
func claudeWindow(models ...config.Model) (int, bool) {
	window := 0
	for _, m := range models {
		if m.Native || m.HostContext <= 0 {
			return 0, false
		}
		if window == 0 || m.HostContext < window {
			window = m.HostContext
		}
	}
	return window, window > 0
}

// claudeSlotWindow is the window a slot profile's session declares (#471):
// the default slot's (claudeActiveModels, strict as claudeWindow is), lowered
// to the smallest window of any other slot that has one, since /model can move
// the session onto any slot and the variable is one value per session. A slot
// with no registry window has the server's default 262144 and counts at it; a
// slot with no window at all (a native model, or an older server's unknown
// one) is ignored, not a veto, so one such slot does not withdraw the
// declaration and return the session to Claude Code's assumed 200K. A
// default can sit above what the model serves, so the session can still run
// past it; the profile's own env or `context` key is the escape hatch. A
// profile's explicit `context` (#689) replaces the derivation altogether.
func claudeSlotWindow(in profiles.SlotBuildInput) (int, bool) {
	if in.Context > 0 {
		return in.Context, true // the profile's own `context` key (#689) wins over the derived minimum
	}
	window, ok := claudeWindow(claudeActiveModels(in)...)
	if !ok {
		return 0, false
	}
	for _, slot := range claudeSlots {
		if m, filled := in.Models[slot]; filled {
			if w, known := claudeWindow(m); known && w < window {
				window = w
			}
		}
	}
	return window, true
}

// declaredWindow is the variable's value for window's answer, or false when
// there is none to declare or the user already set the variable in the
// environment wt was started from: one value per session, and the user's own
// always wins.
func declaredWindow(window func() (int, bool)) (string, bool) {
	if os.Getenv(claudeContextVar) != "" {
		return "", false
	}
	w, ok := window()
	if !ok {
		return "", false
	}
	return strconv.Itoa(w), true
}

// claudeWindowValue is the window, as the variable's value, that a
// single-model launch of models should declare.
func claudeWindowValue(models ...config.Model) (string, bool) {
	return declaredWindow(func() (int, bool) { return claudeWindow(models...) })
}

// claudeWindowEnv is claudeWindowValue as a "KEY=VALUE" entry, or "" when
// there is none.
func claudeWindowEnv(models ...config.Model) string {
	if w, ok := claudeWindowValue(models...); ok {
		return claudeContextVar + "=" + w
	}
	return ""
}

// claudeActiveModels are the models whose window anchors a slot profile's
// declaration: the default slot's, or for opusplan the opus and sonnet slots'
// (plan mode and every other mode). claudeSlotWindow lowers it by the other
// slots.
func claudeActiveModels(in profiles.SlotBuildInput) []config.Model {
	if in.Default == claudeOpusplan {
		return []config.Model{in.Models["opus"], in.Models["sonnet"]}
	}
	return []config.Model{in.Models[in.Default]}
}

// claudeWindowSetting is the declared window for a slot profile's settings
// env, set only when neither the profile's env nor its config_content.env
// names the variable (env already holds both).
func claudeWindowSetting(env map[string]any, in profiles.SlotBuildInput) (string, bool) {
	if _, set := env[claudeContextVar]; set {
		return "", false
	}
	return declaredWindow(func() (int, bool) { return claudeSlotWindow(in) })
}

// Slot-window sources, as SlotWindow reports them.
const (
	SlotWindowFromContext = "profile context key"
	SlotWindowFromSlots   = "slots"
	SlotWindowUnknown     = "unknown"
)

// SlotWindow is the window a slot profile's session declares to its agent,
// and where it comes from, for `wt profile show` (#689). Only claude declares
// one: another agent gets (0, ""). It is claudeSlotWindow's answer before the
// environment overrides (the profile env, config_content.env and the user's
// own variable still win at launch).
func SlotWindow(sl profiles.SlotLaunch) (int, string) {
	if sl.Agent != "claude" {
		return 0, ""
	}
	in := profiles.SlotBuildInput{SlotLaunch: sl}
	if sl.Context > 0 {
		return sl.Context, SlotWindowFromContext
	}
	if w, ok := claudeSlotWindow(in); ok {
		return w, SlotWindowFromSlots
	}
	return 0, SlotWindowUnknown
}

// WindowNote is the launch-time note for a gateway model whose context window
// is unknown (#689): the agent then assumes its own default, which can be
// larger or smaller than the model's. A model whose window is the server's
// default (HostContextSource "default", a guess that is declared like any
// window) gets a second kind of note naming the default and the fix. "" when
// there is nothing to say: any agent but claude and pi, a native model, or a
// stated window (source "set", "derived" or "" from an older server). For an
// alias it names the target without a window, or resting on the default (the
// alias's own HostContext is 0 exactly for the first; WindowLimiter names the
// target in both). The note is advice, not a launch warning: it never reaches
// LaunchCmd.Warn, which `wt smoke` treats as a failure.
func WindowNote(agent string, models ...config.Model) string {
	var assumes string
	switch agent {
	case "claude":
		assumes = "claude assumes 200K"
	case "pi":
		assumes = fmt.Sprintf("pi assumes %d", piDefaultWindow)
	default:
		return ""
	}
	for _, m := range models {
		if m.Native {
			continue
		}
		if m.HostContext > 0 {
			if m.HostContextSource == string(windows.SourceDefault) {
				// A guess, declared like any window: say so and how to state it.
				id := m.ID
				if m.WindowLimiter != "" {
					id = m.WindowLimiter
				}
				return fmt.Sprintf("%s has no stated context window: using the default %d; set it with `wt-model model edit %s --context-window N`", id, m.HostContext, id)
			}
			continue
		}
		name := m.ID
		if m.GatewayID != "" {
			name = m.GatewayID
		}
		if m.WindowLimiter != "" {
			return fmt.Sprintf("%s has no known context window (%s has none): %s; set it with `wt-model model edit %s --context-window N`", name, m.WindowLimiter, assumes, m.WindowLimiter)
		}
		return fmt.Sprintf("%s has no known context window: %s; set it with `wt-model model edit %s --context-window N`", name, assumes, m.ID)
	}
	return ""
}

// EnvDeclaresWindow reports whether env ("KEY=VALUE" entries, as an
// exec.Cmd carries them) already sets Claude Code's context-window variable:
// the user's own value, or one a profile put there. A launch that does is not
// told its window is unknown.
func EnvDeclaresWindow(env []string) bool {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, claudeContextVar+"="); ok && v != "" {
			return true
		}
	}
	return false
}

// EnvWindowValue is the value env ("KEY=VALUE" entries, as an exec.Cmd
// carries them) gives Claude Code's context-window variable, and whether env
// names it at all. The last entry wins, as it does for a process environment.
func EnvWindowValue(env []string) (string, bool) {
	value, found := "", false
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, claudeContextVar+"="); ok {
			value, found = v, true
		}
	}
	return value, found
}

// ProfileWindowEnv is what a launch profile sets Claude Code's context-window
// variable to, as "KEY=VALUE" entries in rising precedence (env, then
// config_defaults.env, then config_content.env), for LaunchWindowNote: the
// note is printed before the profile is applied.
func ProfileWindowEnv(rp profiles.ResolvedProfile) []string {
	var out []string
	if v, ok := rp.Env[claudeContextVar]; ok {
		out = append(out, claudeContextVar+"="+v)
	}
	for _, cc := range []map[string]any{rp.ConfigDefaults, rp.ConfigContent} {
		if env, ok := cc["env"].(map[string]any); ok {
			if v, ok := env[claudeContextVar]; ok {
				out = append(out, claudeContextVar+"="+fmt.Sprint(v))
			}
		}
	}
	return out
}

// LaunchWindowNote is the note a single-model launch prints: WindowNote for
// agent and m, held back when someone else already settled the window. cmdEnv
// is the built command's environment (wt's own declaration included, so for
// claude it is never a reason to stay quiet about a default window) followed
// by the launch profile's entries (ProfileWindowEnv; the note is printed
// before the profile is applied) and userEnv the environment wt was started
// from. For claude: the user's own
// declaration silences every note; a default-source model is noted unless
// cmdEnv declares a value other than the model's (a profile overlay replaced
// wt's); an unknown window is noted only while neither environment declares
// one. Other agents are noted as WindowNote says.
func LaunchWindowNote(agent string, m config.Model, cmdEnv, userEnv []string) string {
	note := WindowNote(agent, m)
	if note == "" || agent != "claude" {
		return note
	}
	if EnvDeclaresWindow(userEnv) {
		return ""
	}
	if !m.Native && m.HostContext > 0 {
		if v, ok := EnvWindowValue(cmdEnv); ok && v != "" && v != strconv.Itoa(m.HostContext) {
			return ""
		}
		return note
	}
	if EnvDeclaresWindow(cmdEnv) {
		return ""
	}
	return note
}

// SlotLaunchWindowNote is the note a slot-profile launch prints: SlotWindowNote,
// held back when the environment wt was started from (userEnv) already
// declares a window, as the user's own value settles it. Both launch paths
// (cmd/wt-session's slot launch and the picker's) print what this returns.
func SlotLaunchWindowNote(sl profiles.SlotLaunch, userEnv []string) string {
	if EnvDeclaresWindow(userEnv) {
		return ""
	}
	return SlotWindowNote(sl)
}

// SlotWindowNote is WindowNote for a slot-profile launch: "" unless the
// profile declares no window at all (no `context` key, no window for the
// default slot, nothing in the profile's env), in which case it names the
// first model of the default slot (both opus and sonnet for opusplan) that
// has none. A slot with no window while the default has one is ignored, as
// the declaration ignores it (claudeSlotWindow). When a window is declared,
// the first default-source model among the default slot's models and the
// other slots' whose window is the declared one (the binding slot) is noted
// instead; a default-source slot above the declared window says nothing.
func SlotWindowNote(sl profiles.SlotLaunch) string {
	if sl.Agent != "claude" || sl.Context > 0 {
		return ""
	}
	in := profiles.SlotBuildInput{SlotLaunch: sl}
	window, declared := claudeSlotWindow(in)
	if _, set := sl.Env[claudeContextVar]; set {
		return ""
	}
	if env, ok := sl.ConfigContent["env"].(map[string]any); ok {
		if _, set := env[claudeContextVar]; set {
			return ""
		}
	}
	models := claudeActiveModels(in)
	if declared {
		// A window is declared, so no model is unknown; only a default one
		// that sets the declared value (the binding slot: the default slot's
		// or another's) is worth a note. A default slot above the declared
		// window would name a number the session does not declare.
		candidates := models
		for _, slot := range claudeSlots {
			if m, filled := in.Models[slot]; filled {
				candidates = append(candidates, m)
			}
		}
		models = nil
		for _, m := range candidates {
			if m.HostContext == window {
				models = append(models, m)
			}
		}
	}
	return WindowNote("claude", models...)
}
