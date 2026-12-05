package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/localmodels"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modeleditor"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelsetup"
)

// TestWtModelSetupOpensTheSetupTab verifies `wt-model setup`, on a terminal,
// opens the Models screen on its Setup tab and hands that tab the machine's
// setup functions.
func TestWtModelSetupOpensTheSetupTab(t *testing.T) {
	modelHome(t, writeRegistry)
	h := testHost()
	h.stdinTTY = func() bool { return true }
	call := stubModelEditor(h, modeleditor.Result{}, nil)
	syncs := stubRouteSync(h, "")
	if _, _, err := execWTModel(t, h, "setup"); err != nil {
		t.Fatal(err)
	}
	if !call.called || call.opts.StartTab != modeleditor.TabSetup {
		t.Fatalf("called = %v, start tab = %d; want the screen opened on the Setup tab", call.called, call.opts.StartTab)
	}
	if call.opts.Setup.Observe == nil {
		t.Error("the Setup tab was not given its Observe function")
	}
	if *syncs != 0 {
		t.Errorf("syncs = %d with nothing changed, want 0", *syncs)
	}
}

// TestWtModelSetupGivesTheRoutesCheckTheProbeSeam pins the Setup tab's
// routes check end to end in wt-model (the twin of cmd/wt-session's
// TestDesiredRouteIDsAreWhatASyncWouldWrite): with the registry, the
// host's probeInventory seam and config.yaml all faked, setupEnv's
// DesiredRoutes asks that seam and returns the ids a sync would leave, a
// cloud model added and a stale wt row dropped. It touches no real provider
// or config.
func TestWtModelSetupGivesTheRoutesCheckTheProbeSeam(t *testing.T) {
	modelHome(t, writeRegistry)
	t.Setenv("OPENROUTER_API_KEY", "sk-test")
	yamlPath := filepath.Join(t.TempDir(), "config.yaml")
	t.Setenv("WT_LITELLM_CONFIG", yamlPath)
	if err := os.WriteFile(yamlPath, []byte(`model_list:
  - model_name: gone/stale
    litellm_params: {model: openai/stale}
    model_info: {wt_managed: true}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	h := testHost()
	probes := 0
	h.probeInventory = func(*config.Config) localmodels.Snapshot {
		probes++
		return localmodels.Snapshot{}
	}

	got, err := h.setupEnv().DesiredRoutes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"openrouter/a--b"}) {
		t.Fatalf("DesiredRoutes = %v, want [openrouter/a--b]", got)
	}
	if probes == 0 {
		t.Error("the routes check did not ask the host's probeInventory seam")
	}
}

// TestWtModelSetupHandsTheTabTheNonLoopbackOptIn pins the opt-in's command
// surface: `--listen 0.0.0.0:8787 --allow-non-loopback` opens the Setup tab
// with that address in its listen field and the acknowledgement for its
// plans, and `--allow-non-loopback` alone carries the acknowledgement (the
// address is then typed in the field), while bare `setup` hands over
// neither, so the default plan refuses as before.
func TestWtModelSetupHandsTheTabTheNonLoopbackOptIn(t *testing.T) {
	for _, c := range []struct {
		args   []string
		listen string
		allow  bool
	}{
		{[]string{"setup"}, "", false},
		{[]string{"setup", "--listen", "0.0.0.0:8787", "--allow-non-loopback"}, "0.0.0.0:8787", true},
		{[]string{"setup", "--allow-non-loopback"}, "", true},
		{[]string{"setup", "--listen", "127.0.0.1:9000"}, "127.0.0.1:9000", false},
	} {
		modelHome(t, writeRegistry)
		h := testHost()
		h.stdinTTY = func() bool { return true }
		call := stubModelEditor(h, modeleditor.Result{}, nil)
		if _, _, err := execWTModel(t, h, c.args...); err != nil {
			t.Fatalf("%v: %v", c.args, err)
		}
		if !call.called || call.opts.SetupListen != c.listen || call.opts.AllowNonLoopback != c.allow {
			t.Errorf("%v: called %v, listen %q, allow %v; want %q, %v", c.args, call.called, call.opts.SetupListen, call.opts.AllowNonLoopback, c.listen, c.allow)
		}
	}
}

// TestWtModelSetupRefusesANonLoopbackListenWithoutTheAcknowledgement pins
// that naming an address that is not loopback is not enough: without
// --allow-non-loopback the command exits 1 before the screen opens, naming
// the flag, so the warning-bearing plan is only ever reached on purpose.
func TestWtModelSetupRefusesANonLoopbackListenWithoutTheAcknowledgement(t *testing.T) {
	for _, listen := range []string{"0.0.0.0:8787", "[::]:8787", "192.168.64.1:8787"} {
		modelHome(t, writeRegistry)
		h := testHost()
		h.stdinTTY = func() bool { return true }
		call := stubModelEditor(h, modeleditor.Result{}, nil)
		_, _, err := execWTModel(t, h, "setup", "--listen", listen)
		want := "--listen " + listen + " is not loopback: add --allow-non-loopback to listen there (the plan then says who can reach it); nothing was changed"
		if err == nil || err.Error() != want || exitcode.Of(err) != 1 {
			t.Errorf("%s: err = %v (exit %d), want %q (exit 1)", listen, err, exitcode.Of(err), want)
		}
		if call.called {
			t.Errorf("%s: the screen was opened without the acknowledgement", listen)
		}
	}
}

// TestWtModelSetupRefusesAnAddressTheOptInDoesNotAccept pins that the
// acknowledgement is checked up front with the plan's own rule: an address
// it does not accept (the IPv6 wildcard, an empty host, one interface's
// address) exits 1 before the screen opens, with the very refusal the plan
// gives at `a` (modelsetup.WildcardOnlyRefusal), while 0.0.0.0 opens it.
func TestWtModelSetupRefusesAnAddressTheOptInDoesNotAccept(t *testing.T) {
	for _, c := range []struct{ listen, host string }{
		{"[::]:8787", "::"}, {":8787", ""}, {"192.168.64.1:8787", "192.168.64.1"},
	} {
		modelHome(t, writeRegistry)
		h := testHost()
		h.stdinTTY = func() bool { return true }
		call := stubModelEditor(h, modeleditor.Result{}, nil)
		_, _, err := execWTModel(t, h, "setup", "--allow-non-loopback", "--listen", c.listen)
		want := modelsetup.WildcardOnlyRefusal(c.listen, c.host)
		if err == nil || err.Error() != want || exitcode.Of(err) != 1 ||
			!strings.Contains(want, "--allow-non-loopback accepts 0.0.0.0:<port> only") {
			t.Errorf("%s: err = %v (exit %d), want %q (exit 1)", c.listen, err, exitcode.Of(err), want)
		}
		if call.called {
			t.Errorf("%s: the screen was opened for an address the plan refuses", c.listen)
		}
	}
}

// TestWtModelSetupWithoutATerminalSaysSo pins `wt-model setup` with no
// terminal on stdin: the screen is not opened and the error says why.
func TestWtModelSetupWithoutATerminalSaysSo(t *testing.T) {
	modelHome(t, writeRegistry)
	h := testHost()
	h.stdinTTY = func() bool { return false }
	call := stubModelEditor(h, modeleditor.Result{}, nil)
	_, _, err := execWTModel(t, h, "setup")
	if err == nil || err.Error() != "wt-model setup needs a terminal to open the Setup tab" {
		t.Errorf("err = %v, want %q", err, "wt-model setup needs a terminal to open the Setup tab")
	}
	if call.called {
		t.Error("the screen was opened without a terminal")
	}
}
