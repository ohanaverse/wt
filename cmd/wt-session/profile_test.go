// wt/cmd/wt-session/profile_test.go
package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
)

// TestProfileListPrintsEveryProfile verifies `wt profile list` prints one
// line per profiles.toml entry, naming its agent and match tier — the
// simplest possible smoke test that the command reads a.profiles rather
// than reloading the file itself.
func TestProfileListPrintsEveryProfile(t *testing.T) {
	a := &app{profiles: profiles.Store{Enabled: true, Profiles: []profiles.Profile{
		{Agent: "claude", Match: "location", Location: "local"},
		{Agent: "pi", Match: "location", Location: "local"},
	}}}
	var out bytes.Buffer
	cmd := profileCmd(a)
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"list"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute error = %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "claude") || !strings.Contains(got, "pi") {
		t.Errorf("output = %q, want both claude and pi listed", got)
	}
}

// TestProfileShowResolvesForAgentAndModel verifies `wt profile show -A
// claude -M <id>` dry-runs Resolve() against the model server's row for the
// id and reports what would apply, without launching anything.
func TestProfileShowResolvesForAgentAndModel(t *testing.T) {
	// The model comes from the model server: its row says it is local.
	a := ollamaXServerApp(t)
	a.profiles = profiles.Store{Enabled: true, Profiles: []profiles.Profile{
		{Agent: "claude", Match: "location", Location: "local", Env: map[string]string{"X": "1"}},
	}}
	var out bytes.Buffer
	cmd := profileCmd(a)
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"show", "-A", "claude", "-M", "ollama/x"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute error = %v", err)
	}
	if !strings.Contains(out.String(), "X=1") {
		t.Errorf("output = %q, want the resolved env var shown", out.String())
	}
}

// TestProfileShowWithoutModelDoesNotError verifies `wt profile show -A
// <agent>` (no `-M`) succeeds instead of erroring "model \"\" not found in
// registry" — the design spec documents `-M` as optional
// (`wt profile show -A <agent> [-M <model>]`), but findModelByID used to be
// called unconditionally with an empty id, which can never match a
// registry entry.
func TestProfileShowWithoutModelDoesNotError(t *testing.T) {
	// The model comes from the model server: its row says it is local.
	a := ollamaXServerApp(t)
	a.profiles = profiles.Store{Enabled: true, Profiles: []profiles.Profile{
		{Agent: "claude", Match: "location", Location: "local", Env: map[string]string{"X": "1"}},
	}}
	var out bytes.Buffer
	cmd := profileCmd(a)
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"show", "-A", "claude"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute error = %v, want nil (-M is optional)", err)
	}
	if !strings.Contains(out.String(), "no matching profile") {
		t.Errorf("output = %q, want \"no matching profile\" (a location-tier profile can't match without a model)", out.String())
	}
}

// TestProfileListFlagsInvalidMatchTier is the regression lock for the
// code-review finding that `wt profile list` silently misdescribed a
// profile with an invalid/typo'd match tier as "model=" (showing whatever
// stale/empty Model field happened to be set) instead of flagging the
// problem the same way `wt profile show`/a real launch would.
func TestProfileListFlagsInvalidMatchTier(t *testing.T) {
	a := &app{profiles: profiles.Store{Enabled: true, Profiles: []profiles.Profile{
		{Agent: "claude", Match: "locaton", Location: "local"},
	}}}
	var out bytes.Buffer
	cmd := profileCmd(a)
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"list"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute error = %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "invalid") {
		t.Errorf("output = %q, want the invalid match tier flagged", got)
	}
	if strings.Contains(got, "model=") {
		t.Errorf("output = %q, misdescribed the invalid entry as a model match", got)
	}
}

// TestProfileListWarnsOnValidateError verifies `wt profile list` also
// surfaces a.profilesValidateErr as a warning after the listing — the file
// parsed fine (list still shows every entry) but no profile in it can ever
// actually apply at launch time, and the user should see that.
func TestProfileListWarnsOnValidateError(t *testing.T) {
	a := &app{
		profiles: profiles.Store{Enabled: true, Profiles: []profiles.Profile{
			{Agent: "claude", Match: "location", Location: "local"},
		}},
		profilesValidateErr: errors.New(`profiles.toml[0] (agent=claude): agent does not support mechanism "wrapper"`),
	}
	var out bytes.Buffer
	cmd := profileCmd(a)
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"list"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute error = %v", err)
	}
	if !strings.Contains(out.String(), "disabled for every launch") {
		t.Errorf("output = %q, want a validate-error warning", out.String())
	}
}

// TestProfileShowReportsValidateErrorInsteadOfResolving is the regression
// lock for the code-review finding that `wt profile show` ignored
// a.profilesValidateErr and called profiles.Resolve directly — so its
// dry-run output could claim a profile applies when a real launch would
// disable ALL profile application file-wide (applyProfileForLaunch checks
// both loadErr and validateErr and disables everything on either).
func TestProfileShowReportsValidateErrorInsteadOfResolving(t *testing.T) {
	a := &app{
		hostSet: true, hostCfg: &config.Config{
			Providers: []config.Provider{{ID: "ollama", Location: config.LocationLocal}},
			Models:    []config.Model{{ID: "ollama/x", ProviderID: "ollama", ModelName: "x"}},
		},
		profiles: profiles.Store{Enabled: true, Profiles: []profiles.Profile{
			{Agent: "claude", Match: "location", Location: "local", Env: map[string]string{"X": "1"}},
		}},
		profilesValidateErr: errors.New(`profiles.toml[1] (agent=pi): agent does not support mechanism "config_file"`),
	}
	var out bytes.Buffer
	cmd := profileCmd(a)
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"show", "-A", "claude", "-M", "ollama/x"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute error = %v", err)
	}
	got := out.String()
	if strings.Contains(got, "X=1") {
		t.Errorf("output = %q, showed a profile as applying despite a.profilesValidateErr set (a real launch would disable it)", got)
	}
	if !strings.Contains(got, "disabled") {
		t.Errorf("output = %q, want it to report profiles are disabled due to the validation error", got)
	}
}

// TestProfileListShowStatusReportLoadError verifies list/show/status all
// surface a.profilesLoadErr as a real command error instead of silently
// rendering an empty/default profiles view — the other half of Critical
// finding #1's "blind spot" (a broken profiles.toml must never be
// misreported as "no profiles defined" / "profiles: off").
func TestProfileListShowStatusReportLoadError(t *testing.T) {
	loadErr := errors.New("parse profiles.toml: simulated parse failure")
	a := &app{
		hostSet: true, hostCfg: &config.Config{},
		profilesLoadErr: loadErr,
	}

	for _, args := range [][]string{{"list"}, {"show", "-A", "claude"}, {"status"}} {
		cmd := profileCmd(a)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetArgs(args)
		err := cmd.Execute()
		if err == nil {
			t.Errorf("wt profile %v: err = nil, want the load error surfaced", args)
			continue
		}
		if !strings.Contains(err.Error(), "simulated parse failure") {
			t.Errorf("wt profile %v: err = %v, want it to wrap the load error", args, err)
		}
	}
}

// TestProfileStatusReportsTheStore verifies `wt profile status` prints the
// copy's switch as it is, on or off, with no WT_PROFILES clause when the
// variable is unset: the switch is now edited on the host (`wt-model profile
// on|off`), and status is how a session sees what the host wrote.
func TestProfileStatusReportsTheStore(t *testing.T) {
	t.Setenv("WT_PROFILES", "")
	for _, enabled := range []bool{true, false} {
		a := &app{profiles: profiles.Store{Enabled: enabled}}
		out, err := runProfileCmd(t, a, "status")
		want := map[bool]string{true: "profiles: on\n", false: "profiles: off\n"}[enabled]
		if err != nil || out != want {
			t.Errorf("enabled=%v: status = %q, %v; want %q", enabled, out, err, want)
		}
	}
}

// ollamaXServerApp is an app whose config.toml names a fake model server
// serving one local, running model, ollama/x.
func ollamaXServerApp(t *testing.T) *app {
	t.Helper()
	return pointAtFake(t, newFakeModelServer(t, modelapi.Row{ID: "ollama/x", GatewayID: "ollama/x", ProviderID: "ollama", ModelName: "x",
		Location: "local", Tags: []string{"code"}, Registered: true, State: modelapi.StateRunning, Action: modelapi.ActionLaunch, Order: 1}), "")
}

// TestProfileShowPrintsConfigDefaults verifies `wt profile show` prints the
// resolved config_defaults table.
func TestProfileShowPrintsConfigDefaults(t *testing.T) {
	a := ollamaXServerApp(t)
	a.profiles = profiles.Store{Enabled: true, Profiles: []profiles.Profile{
		{Agent: "claude", Match: "location", Location: "local", ConfigDefaults: map[string]any{
			"permissions": map[string]any{"defaultMode": "default"},
		}},
	}}
	var out bytes.Buffer
	cmd := profileCmd(a)
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"show", "-A", "claude", "-M", "ollama/x"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute error = %v", err)
	}
	if !strings.Contains(out.String(), "config_defaults: map[permissions:map[defaultMode:default]]") {
		t.Errorf("output = %q, want the config_defaults line", out.String())
	}
}
