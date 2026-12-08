package main

import (
	"errors"
	"strings"
	"testing"
	"unicode"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
)

// The raw values the profile texts below carry, TOML-escaped in the texts:
// an ESC sequence and a carriage return, each of which would repaint or
// overwrite the terminal if printed as it came.
const (
	rawEnvValue  = "a\x1b[31m\rb"
	rawArg       = "--x\x1b]0;t\x07"
	rawSlotValue = "s\x1b[2J\rv"
)

// visAutoValid is automatic profiles that pass validation and carry control
// characters in their launch values: claude's env value, codex's arg and
// pi's wrapper binary.
const visAutoValid = `
[[profiles]]
agent = "claude"
match = "location"
location = "local"
env = { VIS = "a\u001b[31m\rb" }

[[profiles]]
agent = "codex"
match = "location"
location = "local"
args = ["--x\u001b]0;t\u0007"]

[[profiles]]
agent = "pi"
match = "location"
location = "local"
wrapper = { binary = "w\u001b[1m", args_template = ["{{args}}"] }
`

// visAutoInvalid adds a profile whose agent and match carry control
// characters, so the list rows and the validation warning embed them.
const visAutoInvalid = visAutoValid + `
[[profiles]]
agent = "cl\u001b[31maude"
match = "lo\rcation"
location = "local"
`

// visSlots holds a usable profile with control characters in its env value
// and a config_content override key, one whose name is malformed with an
// ESC in it, and an unknown top-level key holding one.
const visSlots = `
"unk\u001bnown" = 1

[[profile]]
name    = "mix"
agent   = "claude"
default = "sonnet"
env     = { SVIS = "s\u001b[2J\rv" }
config_content = { modelOverrides = { "k\u001b[1m" = "openrouter/zz" } }

[profile.slots]
sonnet = "openrouter/a"

[[profile]]
name    = "b\u001bad"
agent   = "claude"
default = "sonnet"

[profile.slots]
sonnet = "openrouter/a"
`

// visibleApp is an app on a fake model server that serves auto and slots
// as its profile documents and a catalog holding ollama/x (local, running)
// and openrouter/a.
func visibleApp(t *testing.T, auto, slots string) *app {
	t.Helper()
	f := newFakeModelServer(t,
		modelapi.Row{ID: "ollama/x", GatewayID: "ollama/x", ProviderID: "ollama", ModelName: "x",
			Location: "local", Tags: []string{"code"}, Registered: true, State: modelapi.StateRunning, Action: modelapi.ActionLaunch, Order: 1},
		wireRow("openrouter/a", modelapi.ActionLaunch, 2))
	f.Profiles = &modelapi.ProfileDoc{ProfilesVersion: 1, Automatic: modelapi.ProfileFile{Text: auto}, Slots: modelapi.ProfileFile{Text: slots}, Problems: []string{}}
	return lazyProfileApp(t, f)
}

// TestServerProfileTextIsCleanedOnDisplay verifies no control character of
// a profile the model server serves reaches the terminal through `wt profile
// list`, `wt profile show` (automatic and slot), the launch and smoke
// warnings or the slot launch notes, while the values a launch applies stay
// byte-exact. The server's text is the host's file, and TOML lets an ESC or
// a CR into a string: printed raw it would repaint the user's terminal
// (spec anti-goal); cleaned at launch it would change what the agent runs
// with (trust model: only display strings are cleaned).
func TestServerProfileTextIsCleanedOnDisplay(t *testing.T) {
	check := func(t *testing.T, what, out string) {
		t.Helper()
		for _, r := range out {
			if unicode.IsControl(r) && r != '\n' && r != '\t' {
				t.Errorf("%s carries control character %q:\n%q", what, r, out)
				return
			}
		}
	}

	t.Run("list with an invalid profile", func(t *testing.T) {
		a := visibleApp(t, visAutoInvalid, visSlots)
		stderr := captureStderr(t)
		out, err := runProfileCmd(t, a, "list")
		if err != nil {
			t.Fatalf("profile list: %v\n%s", err, out)
		}
		if !strings.Contains(out, `cl\x1b[31maude`) || !strings.Contains(out, "failed validation") {
			t.Errorf("list = %q, want the agent shown escaped and the validation warning", out)
		}
		check(t, "list", out)
		check(t, "stderr", stderr.String())
		for _, line := range slotWarningsRemote(a) {
			check(t, "slot launch note", line)
		}
		pp := a.profileState()
		check(t, "launch warning", pp.errText(pp.validateErr))
		out, err = runProfileCmd(t, a, "show", "-A", "claude", "-M", "ollama/x")
		if err != nil {
			t.Fatalf("show: %v", err)
		}
		check(t, "show with an invalid profile", out)
	})

	t.Run("show", func(t *testing.T) {
		a := visibleApp(t, visAutoValid, visSlots)
		captureStderr(t)
		for agent, want := range map[string]string{"claude": `VIS=a\x1b[31m\rb`, "codex": `--x\x1b]0;t\a`, "pi": `w\x1b[1m`} {
			out, err := runProfileCmd(t, a, "show", "-A", agent, "-M", "ollama/x")
			if err != nil {
				t.Fatalf("profile show -A %s: %v\n%s", agent, err, out)
			}
			if !strings.Contains(out, want) {
				t.Errorf("show -A %s = %q, want %q (the value shown escaped)", agent, out, want)
			}
			check(t, "show -A "+agent, out)
		}
		// The values a launch applies are the file's, byte for byte.
		m := config.Model{ID: "ollama/x", Location: config.LocationLocal}
		resolve := func(agent string) profiles.ResolvedProfile {
			rp, matched, rerr := resolveLaunchProfile(agent, m, &config.Config{}, a.profileState())
			if rerr != nil || !matched {
				t.Fatalf("resolve %s = %v, %v", agent, matched, rerr)
			}
			return rp
		}
		if rp := resolve("claude"); rp.Env["VIS"] != rawEnvValue {
			t.Errorf("claude env = %q, want %q byte-exact", rp.Env["VIS"], rawEnvValue)
		}
		if rp := resolve("codex"); len(rp.ExtraArgs) != 1 || rp.ExtraArgs[0] != rawArg {
			t.Errorf("codex args = %q, want [%q] byte-exact", rp.ExtraArgs, rawArg)
		}
		if rp := resolve("pi"); rp.Wrapper == nil || rp.Wrapper.Binary != "w\x1b[1m" {
			t.Errorf("pi wrapper = %+v, want the binary byte-exact", rp.Wrapper)
		}
	})

	t.Run("slot list and show", func(t *testing.T) {
		a := visibleApp(t, "", visSlots)
		captureStderr(t)
		out, err := runProfileCmd(t, a, "list")
		if err != nil {
			t.Fatalf("profile list: %v\n%s", err, out)
		}
		check(t, "slot list", out)
		out, err = runProfileCmd(t, a, "show", "-A", "claude", "-M", "profile/mix")
		if err != nil {
			t.Fatalf("slot show: %v\n%s", err, out)
		}
		check(t, "slot show", out)
		checks, _, _ := a.slotState()
		if len(checks) == 0 || checks[0].Profile.Env["SVIS"] != rawSlotValue {
			t.Errorf("slot checks = %+v, want the env value byte-exact", checks)
		}
	})

	t.Run("warning text", func(t *testing.T) {
		pp := &precomputedProfiles{loadErr: errors.New("parse x: bad \x1b[31m\r")}
		check(t, "load warning", pp.errText(pp.loadErr))
		check(t, "validate warning", pp.errText(errors.New("profile 1: agent \"a\x1bb\"\r")))
	})

	t.Run("returned error", func(t *testing.T) {
		a := visibleApp(t, "x = \"\u001b\"\n[[profiles]]\nagent = 1\n", "")
		captureStderr(t)
		_, err := runProfileCmd(t, a, "status")
		if err == nil {
			t.Fatal("status: want the parse error")
		}
		check(t, "status error", err.Error())
	})
}
