package tui

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/agents"
	"github.com/ohanaverse/local-ai-setup/wt/internal/catalog"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
)

// windowVar is the variable that declares Claude Code's context window.
const windowVar = "CLAUDE_CODE_MAX_CONTEXT_TOKENS"

// windowNoteLine is the one line a launch of a default-window model prints.
const windowNoteLine = "wt: note: openrouter/w has no stated context window: using the default 262144; set it with `wt-model model edit openrouter/w --context-window N`\n"

// defaultWindowRow is a cloud row whose window rests on the default.
func defaultWindowRow() modelapi.Row {
	return wireRow("openrouter/w", "w", func(r *modelapi.Row) {
		r.Order, r.Context, r.ContextSource = 9, 262144, "default"
	})
}

// noUserWindow makes the test's own environment declare no window, so the
// user-environment suppression is exercised only where a test sets it.
func noUserWindow(t *testing.T) {
	t.Helper()
	t.Setenv(windowVar, "")
	if err := os.Unsetenv(windowVar); err != nil {
		t.Fatal(err)
	}
}

// stubWindowProfile makes the launch profile layer resolve rp for every
// launch, the way ProfileLayer.Resolve does for a matching profiles.toml
// entry (no applier: this test is about the note, not the application).
func stubWindowProfile(t *testing.T, rp profiles.ResolvedProfile) {
	t.Helper()
	old := profileResolver
	profileResolver = func(string, config.Model) (profiles.ResolvedProfile, bool, error) { return rp, true, nil }
	t.Cleanup(func() { profileResolver = old })
}

// runPinnedLaunch drives `wt -A claude -M openrouter/w` through the picker
// with the model picker skipped: the pin, the server's resolve, the prep, the
// build (env is the built command's environment) and the released-phase run.
// It returns what the launch wrote to stderr, which the terminal shows once
// the picker has released it.
func runPinnedLaunch(t *testing.T, env []string) string {
	t.Helper()
	stubRouteNotes(t)
	prevSummary, prevSurvey := pendingSummary, pendingSurveyState
	t.Cleanup(func() { pendingSummary, pendingSurveyState = prevSummary, prevSurvey })
	row := defaultWindowRow()
	f := &fakeModels{cat: modelapi.Catalog{Schema: 1, Generated: "2026-11-16T12:00:00Z", Rows: []modelapi.Row{row}}, resolveRow: row}
	m := remoteModel(t, f, 80, 24)
	m.selectedPath = t.TempDir()
	m.pinnedModel = "openrouter/w"
	m.hooks.gateway = func(_ string, _ config.Model, _ string, _ bool, _ agents.Gateway, _ []config.Model, _ []string) (*exec.Cmd, agents.LaunchInfo, error) {
		cmd := exec.Command("true")
		cmd.Env = env
		return cmd, agents.LaunchInfo{}, nil
	}
	m, cmd := m.enterModelPhaseForAgent()
	m, cmd = updateMsg(m, cmd())
	if m.phase != phaseLaunching || cmd == nil {
		t.Fatalf("phase = %v, status %q: want the pinned row launching", m.phase, m.status)
	}
	m, run := updateMsg(m, cmd())
	if run == nil {
		t.Fatalf("no run command (status %q)", m.status)
	}
	stderr := answerOnStdio(t, "y\n")
	if done, ok := run().(launchDoneMsg); !ok || done.err != nil {
		t.Fatalf("launch = %#v, want a clean run", done)
	}
	return stderr()
}

// TestTUIPinnedLaunchPrintsTheWindowNote pins #780 for a single model: a
// launch through the picker's path with -A and -M preset (no model table
// shown, so no * marker either) prints the same one-line note a plain launch
// does when the model's window rests on the default, once the terminal is
// released, and stays quiet exactly when runLaunch does: the user's
// environment declares a window, the built command declares a different one
// (a profile overlay), or a launch profile's env or config_content does.
func TestTUIPinnedLaunchPrintsTheWindowNote(t *testing.T) {
	t.Run("default window", func(t *testing.T) {
		noUserWindow(t)
		if got := runPinnedLaunch(t, nil); !strings.Contains(got, windowNoteLine) {
			t.Errorf("stderr = %q, want the note %q", got, windowNoteLine)
		}
	})
	t.Run("wt's own declaration of the default is not a reason to stay quiet", func(t *testing.T) {
		noUserWindow(t)
		if got := runPinnedLaunch(t, []string{windowVar + "=262144"}); !strings.Contains(got, windowNoteLine) {
			t.Errorf("stderr = %q, want the note %q", got, windowNoteLine)
		}
	})
	t.Run("user environment declares a window", func(t *testing.T) {
		t.Setenv(windowVar, "131072")
		if got := runPinnedLaunch(t, nil); strings.Contains(got, "context window") {
			t.Errorf("stderr = %q, want no window note", got)
		}
	})
	t.Run("built command declares another window", func(t *testing.T) {
		noUserWindow(t)
		if got := runPinnedLaunch(t, []string{windowVar + "=131072"}); strings.Contains(got, "context window") {
			t.Errorf("stderr = %q, want no window note", got)
		}
	})
	t.Run("profile env declares a window", func(t *testing.T) {
		noUserWindow(t)
		stubWindowProfile(t, profiles.ResolvedProfile{Env: map[string]string{windowVar: "131072"}})
		if got := runPinnedLaunch(t, nil); strings.Contains(got, "context window") {
			t.Errorf("stderr = %q, want no window note", got)
		}
	})
	t.Run("profile config_content declares a window", func(t *testing.T) {
		noUserWindow(t)
		stubWindowProfile(t, profiles.ResolvedProfile{ConfigContent: map[string]any{"env": map[string]any{windowVar: "131072"}}})
		if got := runPinnedLaunch(t, nil); strings.Contains(got, "context window") {
			t.Errorf("stderr = %q, want no window note", got)
		}
	})
}

// slotWindowRows are the catalog rows of the slot-profile note tests: one
// default-window model and one with a stated window.
func slotWindowRows() []modelapi.Row {
	return []modelapi.Row{
		defaultWindowRow(),
		wireRow("openrouter/s", "s", func(r *modelapi.Row) {
			r.Order, r.Context, r.ContextSource = 8, 131072, "set"
		}),
	}
}

// runSlotLaunch drives the slot profile "mix" (sonnet = slot, the default
// slot) through the picker to the released-phase run and returns what it wrote
// to stderr.
func runSlotLaunch(t *testing.T, sonnet string) string {
	t.Helper()
	stubRouteNotes(t)
	prevSummary, prevSurvey := pendingSummary, pendingSurveyState
	t.Cleanup(func() { pendingSummary, pendingSurveyState = prevSummary, prevSurvey })
	stubSlotApplier(t, func(*exec.Cmd, string, catalog.Row, bool) (func() error, error) { return nil, nil })
	m, _ := slotRemoteTable(t, map[string]string{"sonnet": sonnet}, slotWindowRows()...)
	m.hooks.slot = func(profiles.SlotLaunch, string, bool, agents.Gateway, []string) (*exec.Cmd, agents.LaunchInfo, error) {
		return exec.Command("true"), agents.LaunchInfo{}, nil
	}
	m, cmd := enterRemote(t, m, "profile/mix")
	if cmd == nil {
		t.Fatalf("Enter on the profile row returned no command (status %q)", m.status)
	}
	m, run := updateMsg(m, cmd())
	if run == nil {
		t.Fatalf("no run command (status %q)", m.status)
	}
	stderr := answerOnStdio(t, "y\n")
	if done, ok := run().(launchDoneMsg); !ok || done.err != nil {
		t.Fatalf("launch = %#v, want a clean run", done)
	}
	return stderr()
}

// TestTUISlotLaunchPrintsTheWindowNote pins #780's slot-profile half:
// cmd/wt-session's slot launch prints agents.SlotWindowNote, and the picker's
// slot launch must too, with the same suppression (the user's environment
// declaring a window). A stated window says nothing.
func TestTUISlotLaunchPrintsTheWindowNote(t *testing.T) {
	t.Run("default window", func(t *testing.T) {
		noUserWindow(t)
		if got := runSlotLaunch(t, "openrouter/w"); !strings.Contains(got, windowNoteLine) {
			t.Errorf("stderr = %q, want the note %q", got, windowNoteLine)
		}
	})
	t.Run("user environment declares a window", func(t *testing.T) {
		t.Setenv(windowVar, "131072")
		if got := runSlotLaunch(t, "openrouter/w"); strings.Contains(got, "context window") {
			t.Errorf("stderr = %q, want no window note", got)
		}
	})
	t.Run("stated window", func(t *testing.T) {
		noUserWindow(t)
		if got := runSlotLaunch(t, "openrouter/s"); strings.Contains(got, "context window") {
			t.Errorf("stderr = %q, want no window note", got)
		}
	})
}

// TestNoteAfterGateSaysNothingForADeclinedLaunch pins where the note sits
// (#780): after the launch gate, so a launch the person declines (or one whose
// creation failed) never announced a default window it did not use, and an
// empty note prints nothing and leaves the gate untouched.
func TestNoteAfterGateSaysNothingForADeclinedLaunch(t *testing.T) {
	for _, tc := range []struct {
		name string
		ok   bool
		err  error
		note string
		want string
	}{
		{"gate passes", true, nil, "x has no stated context window", "wt: note: x has no stated context window\n"},
		{"gate declines", false, nil, "x has no stated context window", ""},
		{"gate fails", false, errors.New("boom"), "x has no stated context window", ""},
		{"no note", true, nil, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stderr := answerOnStdio(t, "")
			ok, err := noteAfterGate(func() (bool, error) { return tc.ok, tc.err }, tc.note)()
			if ok != tc.ok || err != tc.err {
				t.Errorf("gate answered (%v, %v), want (%v, %v) passed through", ok, err, tc.ok, tc.err)
			}
			if got := stderr(); got != tc.want {
				t.Errorf("stderr = %q, want %q", got, tc.want)
			}
		})
	}
}
