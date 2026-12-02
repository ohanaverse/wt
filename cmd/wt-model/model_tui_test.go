package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/identity"
	"github.com/ohanaverse/local-ai-setup/wt/internal/localmodels"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modeleditor"
	"github.com/ohanaverse/local-ai-setup/wt/internal/scores"
	"github.com/ohanaverse/local-ai-setup/wt/internal/servestate"
)

// TestWtModelModelOpensTheModelsTab verifies `wt-model model`, on a terminal,
// opens the Models screen on its Models tab and hands it this package's own
// seams for the probe, the seeding environment and the ollama lookup — so the
// tab reaches the machine the same way the commands do.
func TestWtModelModelOpensTheModelsTab(t *testing.T) {
	modelHome(t, writeRegistry)
	h := testHost()
	h.stdinTTY = func() bool { return true }
	call := stubModelEditor(h, modeleditor.Result{}, nil)
	syncs := stubRouteSync(h, "")
	// Each seam is given an answer no real function would give, and the
	// functions the tab was handed are then asked: non-nil alone would pass
	// localmodels.Inventory handed over directly, and the tab would probe
	// the developer's providers under this package's tests.
	stubProbeInventory(h, localmodels.Snapshot{Entries: []localmodels.Entry{{ModelID: "marker/probe"}}})
	stubSeedEnv(h, config.SeedEnv{OnPath: onPath("marker-seed")})
	stubOllamaCaps(h, map[string]any{"marker_caps": true}, nil)
	if _, _, err := execWTModel(t, h, "model"); err != nil {
		t.Fatal(err)
	}
	if !call.called || call.opts.StartTab != modeleditor.TabModels {
		t.Fatalf("called = %v, start tab = %d; want the screen opened on the Models tab", call.called, call.opts.StartTab)
	}
	d := call.opts.Models
	if d.Probe == nil || d.SeedEnv == nil || d.Capabilities == nil {
		t.Fatalf("the tab was not given cmd/wt-model's seams: %+v", d)
	}
	if snap := d.Probe(&config.Config{}); len(snap.Entries) != 1 || snap.Entries[0].ModelID != "marker/probe" {
		t.Errorf("the tab's probe is not cmd/wt-model's probeInventory seam: %+v", snap)
	}
	if env := d.SeedEnv(); env.OnPath == nil || !env.OnPath("marker-seed") {
		t.Error("the tab's seeding environment is not cmd/wt-model's seedEnv seam")
	}
	if info, err := d.Capabilities(nil, "x"); err != nil || info["marker_caps"] != true {
		t.Errorf("the tab's ollama lookup is not cmd/wt-model's ollamaCaps seam: %v, %v", info, err)
	}
	if *syncs != 0 {
		t.Errorf("syncs = %d with nothing changed, want 0", *syncs)
	}
}

// TestWtModelModelWiresTheAliasesTab verifies the Aliases tab is handed this
// package's own seams, each asked with an answer no real function would give:
// the routes through routedAliases, the sessions through clientSessions over
// the runtime record (an unread server arrives as an error).
func TestWtModelModelWiresTheAliasesTab(t *testing.T) {
	modelHome(t, writeRegistry)
	h := testHost()
	h.stdinTTY = func() bool { return true }
	call := stubModelEditor(h, modeleditor.Result{}, nil)
	stubRouteSync(h, "")
	var unread error
	h.clientSessions = func(_ context.Context, _ io.Writer, _ servestate.Store, u *error) func() map[string]int {
		*u = unread
		return func() map[string]int { return map[string]int{"alias/marker": 3} }
	}
	if _, _, err := execWTModel(t, h, "model"); err != nil {
		t.Fatal(err)
	}
	d := call.opts.Aliases
	if d.Routed == nil || d.Sessions == nil {
		t.Fatalf("the tab was not given the alias seams: %+v", d)
	}
	// No proxy pair in the test host: routes are unknown, and the tab is told
	// why, naming the command that sets the pair (#811: every ROUTED cell
	// read "?" and no line said why).
	if routed, warn := d.Routed(context.Background(), &config.Config{}); routed != nil ||
		!strings.Contains(warn, "no LiteLLM proxy pair is set") || !strings.Contains(warn, "wt-model litellm set") || !strings.Contains(warn, "ROUTED shows ?") {
		t.Errorf("Routed with no pair = %v, %q; want nil and the reason", routed, warn)
	}
	if got, err := d.Sessions(context.Background()); err != nil || got["alias/marker"] != 3 {
		t.Errorf("Sessions = %v, %v; want the clientSessions seam's answer", got, err)
	}
	unread = errors.New("server running, sessions unreadable")
	if _, err := d.Sessions(context.Background()); err == nil {
		t.Error("an unreadable server must reach the tab as an error")
	}
	// `wt-model setup` opens the same screen with the same deps.
	call2 := stubModelEditor(h, modeleditor.Result{}, nil)
	if _, _, err := execWTModel(t, h, "setup"); err != nil || !call2.called || call2.opts.Aliases.Sessions == nil {
		t.Errorf("setup opens the screen too, with the Aliases deps: err = %v, called = %v", err, call2.called)
	}
}

// TestWtModelModelSyncsRoutesOnceOnExit verifies the Models screen's one
// route sync: it runs once after the screen closes, only when the tab wrote
// the registry, a sync warning is printed, and it still runs when the screen
// ended with an error — the registry write already happened. Per-change syncs
// would restart the proxy once for every model added in a sitting.
func TestWtModelModelSyncsRoutesOnceOnExit(t *testing.T) {
	modelHome(t, writeRegistry)
	h := testHost()
	h.stdinTTY = func() bool { return true }

	stubModelEditor(h, modeleditor.Result{}, nil)
	syncs := stubRouteSync(h, "")
	if _, _, err := execWTModel(t, h, "model"); err != nil || *syncs != 0 {
		t.Errorf("nothing changed: err = %v, syncs = %d; want no sync", err, *syncs)
	}
	stubModelEditor(h, modeleditor.Result{RegistryChanged: true}, nil)
	syncs = stubRouteSync(h, "LiteLLM routes not synced: proxy config is read-only")
	_, errOut, err := execWTModel(t, h, "model")
	if err != nil || *syncs != 1 || !strings.Contains(errOut, "warning: LiteLLM routes not synced: proxy config is read-only") {
		t.Errorf("registry changed: err = %v, syncs = %d, stderr = %q; want one sync and its warning", err, *syncs, errOut)
	}

	stubModelEditor(h, modeleditor.Result{RegistryChanged: true}, errors.New("terminal went away"))
	syncs = stubRouteSync(h, "")
	if _, _, err := execWTModel(t, h, "model"); err == nil || *syncs != 1 {
		t.Errorf("screen failed after a write: err = %v, syncs = %d; want the error and still one sync", err, *syncs)
	}
}

// TestWtModelModelExitSyncUnderARedirectedRegistry is the scratch-registry
// safety test for `wt-model model`: the Models tab writes the registry, and
// the sync that follows on exit obeys the same rule as `wt-model model add`.
// LiteLLM's config.yaml follows neither registry variable, so with the
// registry redirected and config.yaml not named, the default file is not
// touched and the user is told why; named, that file is the one synced. The
// exit status is 0 either way: the registry change was made.
func TestWtModelModelExitSyncUnderARedirectedRegistry(t *testing.T) {
	setup := func(t *testing.T) (h *host, registry, defaultYAML string) {
		h = testHost()
		registry, defaultYAML = redirectedRegistry(t, h, writeRegistry)
		h.stdinTTY = func() bool { return true }
		// The screen itself needs a terminal; what it reports is a registry
		// its Models tab wrote.
		stubModelEditor(h, modeleditor.Result{RegistryChanged: true}, nil)
		return h, registry, defaultYAML
	}
	t.Run("config.yaml not named", func(t *testing.T) {
		h, registry, defaultYAML := setup(t)
		out, errOut, err := execWTModel(t, h, "model")
		if err != nil {
			t.Fatalf("the registry was written, so the command must exit 0: %v", err)
		}
		want := "warning: LiteLLM routes not touched: the registry is " + registry +
			" but config.yaml is the default " + defaultYAML +
			" — set WT_LITELLM_CONFIG to the config.yaml that registry belongs to\n"
		if got := out + errOut; got != want {
			t.Errorf("output = %q\nwant %q", got, want)
		}
		if got := mustRead(t, defaultYAML); got != "model_list: []\n" {
			t.Errorf("the default config.yaml was touched:\n%s", got)
		}
	})
	t.Run("config.yaml named", func(t *testing.T) {
		h, _, defaultYAML := setup(t)
		scratchYAML := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(scratchYAML, []byte("model_list: []\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("WT_LITELLM_CONFIG", scratchYAML)
		out, errOut, err := execWTModel(t, h, "model")
		if err != nil || strings.Contains(out+errOut, "warning") {
			t.Fatalf("wt-model model = %q, %q, %v; want a clean sync", out, errOut, err)
		}
		if got := mustRead(t, scratchYAML); !strings.Contains(got, "openrouter/a--b") {
			t.Errorf("the named config.yaml was not synced:\n%s", got)
		}
		if got := mustRead(t, defaultYAML); got != "model_list: []\n" {
			t.Errorf("the default config.yaml was touched:\n%s", got)
		}
	})
}

// TestWtModelModelWithoutATerminalSaysSo pins `wt-model model` with no
// terminal on stdin: the screen is not opened and the error says a terminal
// is needed (and which commands work without one).
func TestWtModelModelWithoutATerminalSaysSo(t *testing.T) {
	modelHome(t, writeRegistry)
	h := testHost()
	h.stdinTTY = func() bool { return false }
	call := stubModelEditor(h, modeleditor.Result{}, nil)
	_, _, err := execWTModel(t, h, "model")
	if err == nil || !strings.HasPrefix(err.Error(), "wt-model model needs a terminal") {
		t.Errorf("err = %v, want it to say wt-model model needs a terminal", err)
	}
	if call.called {
		t.Error("the screen was opened without a terminal")
	}
}

// TestBareWtModelStillPrintsHelp pins bare `wt-model`: cobra's help, naming
// every command (model included) under the new root Short, and no screen.
func TestBareWtModelStillPrintsHelp(t *testing.T) {
	h := testHost()
	h.stdinTTY = func() bool { return true }
	call := stubModelEditor(h, modeleditor.Result{}, nil)
	out, _, err := execWTModel(t, h)
	if err != nil {
		t.Fatalf("bare wt-model: %v", err)
	}
	for _, want := range []string{"serve", "litellm", "model", "Serve wt's models and administer the registry, routes and this machine's setup"} {
		if !strings.Contains(out, want) {
			t.Errorf("help does not name %q:\n%s", want, out)
		}
	}
	if call.called {
		t.Error("bare wt-model opened the Models screen")
	}
}

// TestAliasDepsScoresComeFromTheHostLoaders verifies the Aliases tab's Scores
// dep reads through the host's identity and scores loaders (so the tab and
// `wt-model model list` cannot disagree) and says why in one line that never
// starts with "scores: ": the scores problem first, else the first identity
// note, else the first scores note, else nothing. The host leaves the clock
// to the tab's default (time.Now): Now stays nil. Building the deps reads
// nothing; each Scores call reads the catalog and the scores file once, so
// the tab's one call per read command is one read of each.
func TestAliasDepsScoresComeFromTheHostLoaders(t *testing.T) {
	cat, problems, err := identity.ParseShipped([]byte(identityShipped))
	if err != nil || len(problems) != 0 {
		t.Fatalf("identityShipped: %v %v", err, problems)
	}
	cases := []struct {
		name   string
		loaded identity.Loaded
		res    scores.Result
		want   string
	}{
		{"a scores problem", identity.Loaded{Catalog: cat}, scores.Result{Info: scores.Info{Problem: "scores: file missing"}}, "file missing"},
		{"an identity note", identity.Loaded{Catalog: cat, Notes: []string{"identity: bad overlay"}}, scores.Result{}, "identity: bad overlay"},
		{"a scores note", identity.Loaded{Catalog: cat}, scores.Result{Notes: []string{"scores: dropped entry"}}, "dropped entry"},
		{"nothing", identity.Loaded{Catalog: cat}, scores.Result{}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := testHost()
			var idReads, scoreReads int
			h.identityLoad = func() identity.Loaded { idReads++; return c.loaded }
			h.scoresLoad = func(*identity.Catalog) scores.Result { scoreReads++; return c.res }
			d := h.aliasDeps(servestate.Store{})
			if d.Now != nil {
				t.Error("the host set AliasDeps.Now; it leaves the clock to the tab's default")
			}
			if idReads != 0 || scoreReads != 0 {
				t.Errorf("building the deps read the catalog %d and the scores %d times, want 0", idReads, scoreReads)
			}
			join, note := d.Scores(context.Background())
			if idReads != 1 || scoreReads != 1 {
				t.Errorf("one Scores call read the catalog %d and the scores %d times, want 1 each", idReads, scoreReads)
			}
			if note != c.want {
				t.Errorf("note = %q, want %q", note, c.want)
			}
			if join == nil {
				t.Fatal("the joiner is nil")
			}
			if j := join("omlx", "Qwen3.8-27B-8bit"); !j.Matched || j.Identity.Name != "qwen3.8-27b" {
				t.Errorf("the joiner does not resolve the catalog row: %+v", j)
			}
		})
	}
}

// TestConfigIsAnAliasOfModel verifies `wt-model config` resolves to the very
// command `wt-model model` is, subcommands included, so the two spellings
// cannot drift apart; it matters because the user asked for config as a second
// name for the three-tab screen, not for a second command to keep in sync.
func TestConfigIsAnAliasOfModel(t *testing.T) {
	asWTModel(t)
	root := rootCmdWith(fakeDeps, testHost())
	model, _, err := root.Find([]string{"model"})
	if err != nil {
		t.Fatal(err)
	}
	viaConfig, _, err := root.Find([]string{"config"})
	if err != nil {
		t.Fatal(err)
	}
	if viaConfig != model {
		t.Errorf("config resolved to %q, want the model command", viaConfig.CommandPath())
	}
	modelList, _, err := root.Find([]string{"model", "list"})
	if err != nil {
		t.Fatal(err)
	}
	configList, _, err := root.Find([]string{"config", "list"})
	if err != nil {
		t.Fatal(err)
	}
	if configList != modelList {
		t.Errorf("config list resolved to %q, want model list", configList.CommandPath())
	}
}

// TestConfigOpensTheModelsTab verifies bare `wt-model config` on a terminal
// opens the screen on its Models tab exactly as `wt-model model` does; it
// matters because an alias that only resolved but ran something else would
// pass the Find test above.
func TestConfigOpensTheModelsTab(t *testing.T) {
	modelHome(t, writeRegistry)
	h := testHost()
	h.stdinTTY = func() bool { return true }
	call := stubModelEditor(h, modeleditor.Result{}, nil)
	stubRouteSync(h, "")
	if _, _, err := execWTModel(t, h, "config"); err != nil {
		t.Fatal(err)
	}
	if !call.called || call.opts.StartTab != modeleditor.TabModels {
		t.Fatalf("called = %v, start tab = %d; want the screen opened on the Models tab", call.called, call.opts.StartTab)
	}
}

// TestModelWithoutATerminalNamesBothSpellings verifies the no-terminal refusal
// tells a user who typed either spelling that both are the same command; it
// matters because the error is all a script sees.
func TestModelWithoutATerminalNamesBothSpellings(t *testing.T) {
	modelHome(t, writeRegistry)
	h := testHost()
	h.stdinTTY = func() bool { return false }
	_, _, err := execWTModel(t, h, "config")
	if err == nil || !strings.Contains(err.Error(), "wt-model model") || !strings.Contains(err.Error(), "wt-model config") {
		t.Errorf("err = %v, want it to name both wt-model model and wt-model config", err)
	}
}

// TestAliasDepsRoutedNamesAProxyPairThatDidNotLoad pins the Aliases tab's
// footer when a proxy pair is configured but Load could not resolve it (a key
// file others can read, here): the pair comes back empty with cfg.ProxyErr
// set, and the footer must name that load failure with its fix, not claim no
// pair is set and send the user to `wt-model litellm set` (#811 review).
func TestAliasDepsRoutedNamesAProxyPairThatDidNotLoad(t *testing.T) {
	seedProxyHome(t, "http://127.0.0.1:4000", "sk-test", 0o644)
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if cfg.ProxyErr() == nil {
		t.Fatal("seed: a loose key file left ProxyErr nil")
	}
	h := testHost()
	routed, warn := h.aliasDeps(servestate.Store{}).Routed(context.Background(), cfg)
	if routed != nil {
		t.Errorf("Routed = %v, want nil: the routes were not read", routed)
	}
	for _, want := range []string{"could not be read", "chmod 600", "ROUTED shows ?"} {
		if !strings.Contains(warn, want) {
			t.Errorf("footer %q does not say %q", warn, want)
		}
	}
	if strings.Contains(warn, "no LiteLLM proxy pair is set") {
		t.Errorf("footer %q says no pair is set; one is, it failed to load", warn)
	}
	if strings.ContainsAny(warn, "\n\r\t") {
		t.Errorf("footer %q is not one line", warn)
	}
}

// TestAliasDepsRoutedNamesAHalfSetProxyPair pins the footer for a pair with a
// url and no key (or a key and no url): the routes are not asked for, and the
// footer says the pair is incomplete, naming the command that sets both,
// rather than that no pair is set (#811 review).
func TestAliasDepsRoutedNamesAHalfSetProxyPair(t *testing.T) {
	h := testHost()
	d := h.aliasDeps(servestate.Store{})
	for _, pair := range []config.LitellmState{{URL: "http://127.0.0.1:4000"}, {APIKey: "sk-test"}} {
		cfg := &config.Config{}
		cfg.SetLitellmForTest(pair)
		routed, warn := d.Routed(context.Background(), cfg)
		if routed != nil || !strings.Contains(warn, "incomplete") || !strings.Contains(warn, "wt-model litellm set") ||
			strings.Contains(warn, "no LiteLLM proxy pair is set") || strings.Contains(warn, "sk-test") {
			t.Errorf("Routed with url %q, key set %v = %v, %q; want nil and an incomplete-pair footer without the key",
				pair.URL, pair.APIKey != "", routed, warn)
		}
	}
}
