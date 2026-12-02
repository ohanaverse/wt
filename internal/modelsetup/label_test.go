package modelsetup

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/litellm"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelclient"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelmode"
)

// lbScratch is the scratch label the label-seam tests set, and lbScratchPlist
// the plist it names under the fake home.
const (
	lbScratch      = "local.wt-model.scratch"
	lbScratchPlist = plHome + "/Library/LaunchAgents/" + lbScratch + ".plist"
)

// lookupOf is an environment lookup that holds the given variables only.
func lookupOf(vars map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := vars[k]
		return v, ok
	}
}

// TestResolveLabel pins WT_MODEL_LABEL's rule (#796): unset keeps AgentLabel
// (an empty override), a label in wt-model's own namespace is taken, and
// everything that could address another launchd job or a path is refused
// with the variable named, a case variant of the default included: it matters
// because the label goes straight into launchctl bootout, kickstart and print,
// and on a case-insensitive volume a case variant names the real agent's plist
// file.
func TestResolveLabel(t *testing.T) {
	if got, err := ResolveLabel(lookupOf(nil)); err != nil || got != "" {
		t.Errorf("unset: %q, %v; want no override", got, err)
	}
	for _, ok := range []string{AgentLabel, lbScratch, "local.wt-model.serve.scratch", "local.wt-model.a_b-2.c"} {
		got, err := ResolveLabel(lookupOf(map[string]string{LabelEnv: ok}))
		if err != nil || got != ok {
			t.Errorf("%q: %q, %v; want it taken", ok, got, err)
		}
	}
	bad := map[string]string{
		"empty":             "",
		"the LiteLLM label": litellm.ProxyLabel,
		"LiteLLM any case":  "Local.LiteLLM.Proxy",
		"a slash":           "local.wt-model.a/b",
		"a domain":          "gui/501/local.wt-model.serve",
		"a space":           "local.wt-model.a b",
		"a tab":             "local.wt-model.a\tb",
		"a newline":         "local.wt-model.a\n",
		"a control char":    "local.wt-model.a\x01",
		"another job":       "homebrew.mxcl.ollama",
		"an apple job":      "com.apple.Finder",
		"the bare prefix":   "local.wt-model.",
		"an empty segment":  "local.wt-model..x",
		"a trailing dot":    "local.wt-model.x.",
		"no namespace":      "scratch",
		"a sibling":         "local.wt-modelx.serve",
		"non-ASCII":         "local.wt-model.caf\u00e9",
		"too long":          "local.wt-model." + strings.Repeat("x", 200),
		// On a case-insensitive volume the first three name the real agent's
		// plist file. The last is a different file; it is here because the
		// namespace check is case-sensitive too.
		"default in upper case":   "local.wt-model.SERVE",
		"default in mixed case":   "local.wt-model.Serve",
		"namespace in mixed case": "local.WT-model.serve",
		"namespace in upper case": "LOCAL.WT-MODEL.scratch",
	}
	for name, v := range bad {
		got, err := ResolveLabel(lookupOf(map[string]string{LabelEnv: v}))
		if err == nil {
			t.Errorf("%s (%q): taken as %q, want refused", name, v, got)
			continue
		}
		msg := err.Error()
		// A case variant of the default, namespace included, is the same file
		// on a case-insensitive volume, so it is refused by that rule first;
		// "namespace in upper case" is another file and the namespace rule's.
		if (strings.HasPrefix(name, "default in") || name == "namespace in mixed case") && !strings.Contains(msg, "only in case") {
			t.Errorf("%s: error %q does not say the value differs only in case", name, msg)
		}
		if !strings.Contains(msg, LabelEnv) || !strings.HasSuffix(msg, "unset it, or name a scratch label such as "+lbScratch) {
			t.Errorf("%s: error %q does not name %s and the way out", name, msg, LabelEnv)
		}
		for _, c := range msg {
			if c < 0x20 || c == 0x7f {
				t.Errorf("%s: error %q holds a control character", name, msg)
				break
			}
		}
	}
}

// TestAgentPlistRoundTripsAScratchLabel pins that a plist rendered for a
// scratch label is managed under that label and not under the default, and
// that the default label still renders the golden bytes: it matters because a
// scratch setup must never judge the real agent's plist as its own, and the
// real plist must not change.
func TestAgentPlistRoundTripsAScratchLabel(t *testing.T) {
	s := testSpec()
	s.Label = lbScratch
	out := RenderAgentPlist(s)
	if !strings.Contains(string(out), "<string>"+lbScratch+"</string>") {
		t.Fatalf("scratch plist does not name its label:\n%s", out)
	}
	p, err := ParseAgentPlist(out, lbScratch)
	if err != nil || !p.Managed || p.Label != lbScratch {
		t.Errorf("parsed under the scratch label: %+v, %v; want managed", p, err)
	}
	if p, _ := ParseAgentPlist(out, AgentLabel); p.Managed {
		t.Errorf("a scratch plist is managed under the default label")
	}
	if p, _ := ParseAgentPlist(RenderAgentPlist(testSpec()), lbScratch); p.Managed {
		t.Errorf("the default plist is managed under the scratch label")
	}
	d := testSpec()
	d.Label = AgentLabel
	if string(RenderAgentPlist(d)) != string(RenderAgentPlist(testSpec())) {
		t.Errorf("an explicit default label renders other bytes than an empty one")
	}
}

// launchdCalls is every recorded Launchd call that names a job or a plist
// (Available names neither).
func launchdCalls(f *fakeEnv) []string {
	var out []string
	for _, c := range f.calls {
		if strings.HasPrefix(c, "Launchd.") && c != "Launchd.Available" {
			out = append(out, c)
		}
	}
	return out
}

// onlyScratch fails when a launchd call names the default label or plist, or
// when no call was made at all.
func onlyScratch(t *testing.T, what string, f *fakeEnv) {
	t.Helper()
	calls := launchdCalls(f)
	if len(calls) == 0 {
		t.Errorf("%s: no launchd call was made", what)
	}
	for _, c := range calls {
		if strings.HasSuffix(c, " "+AgentLabel) || strings.Contains(c, " "+AgentLabel+" ") || strings.Contains(c, AgentLabel+".plist") {
			t.Errorf("%s: %q names the default label", what, c)
		}
	}
}

// scratchEnv is f's Env with the scratch label set, as DefaultEnv would build
// it from WT_MODEL_LABEL.
func scratchEnv(f *fakeEnv) Env {
	env := f.Env()
	env.Label = lbScratch
	return env
}

// TestScratchLabelReachesEveryLaunchdCall pins #796's seam end to end on the
// fake launchd: with a scratch label, Observe, the setup plan and its apply,
// the restart and rotate service plans and their applies, and the Setup tab's
// start and stop address only the scratch job and its own plist, never the
// real local.wt-model.serve. It matters because a scratch HOME alone moves
// the files but not the agent.
func TestScratchLabelReachesEveryLaunchdCall(t *testing.T) {
	ctx := context.Background()

	// Setup: a fresh host's local plan writes and loads the scratch plist.
	f := apEnv(t)
	f.label = lbScratch
	f.env["PATH"] = plPATH
	f.files[plBinary], f.modes[plBinary] = []byte("bin"), 0o755
	f.plistInfo = litellm.ProxyPlistInfo{Path: plLiteLLM, Port: 4000, EnvNames: []string{"LITELLM_MASTER_KEY"}}
	f.bootstrapPID = 4123
	f.listenerFromJob = true
	st := Observe(ctx, scratchEnv(f), ObserveOptions{})
	if st.Agent.PlistPath != lbScratchPlist || st.Agent.Label != lbScratch {
		t.Fatalf("observed agent %q label %q, want the scratch plist and label", st.Agent.PlistPath, st.Agent.Label)
	}
	p, err := BuildPlan(st, Desired{Desired: modelmode.Desired{Mode: modelclient.ModeLocal}})
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	if p.Agent == nil || p.Agent.Label != lbScratch {
		t.Fatalf("plan agent = %+v, want the scratch label", p.Agent)
	}
	if !strings.Contains(p.Format(), "WT_MODEL_LABEL") {
		t.Errorf("the plan does not say the label comes from WT_MODEL_LABEL:\n%s", p.Format())
	}
	if r := Apply(ctx, scratchEnv(f), p, func(string) {}); r.Err != nil {
		t.Fatalf("Apply: %v", r.Err)
	}
	if got, _ := ParseAgentPlist(f.files[lbScratchPlist], lbScratch); !got.Managed {
		t.Errorf("the scratch plist was not written as managed:\n%s", f.files[lbScratchPlist])
	}
	onlyScratch(t, "setup", f)

	// A loaded job whose plist changes is booted out and loaded again.
	f.calls = nil
	st = Observe(ctx, scratchEnv(f), ObserveOptions{ListenPort: 8788})
	p, err = BuildPlan(st, Desired{Desired: modelmode.Desired{Mode: modelclient.ModeLocal}, AdminWant: AdminWant{Listen: "127.0.0.1:8788"}})
	if err != nil {
		t.Fatalf("BuildPlan (listen change): %v", err)
	}
	if text := p.Format(); !strings.Contains(text, "bootout gui/501/"+lbScratch) || strings.Contains(text, "/"+AgentLabel) {
		t.Errorf("the reload plan does not name the scratch label:\n%s", text)
	}

	// Restart: kickstart and reload.
	for _, reload := range []bool{false, true} {
		f := applyServiceFake(t)
		f.label = lbScratch
		delete(f.files, plAgentPath)
		f.jobs[lbScratch] = f.jobs[AgentLabel]
		delete(f.jobs, AgentLabel)
		f.putFile(lbScratchPlist, string(RenderAgentPlist(AgentSpec{Label: lbScratch, Binary: plBinary, Listen: DefaultListen, TokenFile: plLocalTok, Path: plPATH, Home: plHome})), 0o600)
		sp := ObserveService(ctx, scratchEnv(f), ServiceObserve{})
		if !sp.Agent.Managed {
			t.Fatalf("reload %t: the scratch plist is not managed: %+v", reload, sp.Agent)
		}
		plan, err := BuildServicePlan(sp, ServiceWant{Op: OpRestart, Reload: reload})
		if err != nil {
			t.Fatalf("reload %t: BuildServicePlan: %v", reload, err)
		}
		if res := ApplyService(ctx, scratchEnv(f), plan, nil); res.Err != nil {
			t.Fatalf("reload %t: ApplyService: %v", reload, res.Err)
		}
		onlyScratch(t, "restart", f)
	}

	// Rotate: the token is replaced and the scratch job restarted.
	f = applyServiceFake(t)
	f.label = lbScratch
	delete(f.files, plAgentPath)
	f.putFile(lbScratchPlist, string(RenderAgentPlist(AgentSpec{Label: lbScratch, Binary: plBinary, Listen: DefaultListen, TokenFile: plLocalTok, Path: plPATH, Home: plHome})), 0o600)
	f.jobs[lbScratch] = f.jobs[AgentLabel]
	delete(f.jobs, AgentLabel)
	sp := ObserveService(ctx, scratchEnv(f), ServiceObserve{})
	plan, err := BuildServicePlan(sp, ServiceWant{Op: OpRotate})
	if err != nil {
		t.Fatalf("rotate: BuildServicePlan: %v", err)
	}
	if res := ApplyService(ctx, scratchEnv(f), plan, nil); res.Err != nil {
		t.Fatalf("rotate: ApplyService: %v", res.Err)
	}
	onlyScratch(t, "rotate", f)

	// The Setup tab's start (unloaded, then loaded) and stop.
	for _, c := range []struct {
		name   string
		job    LaunchdJob
		action ControlAction
		want   string
	}{
		{"start unloaded", LaunchdJob{}, ControlStart, "Launchd.Bootstrap " + lbScratchPlist},
		{"start loaded", LaunchdJob{Loaded: true}, ControlStart, "Launchd.Kickstart " + lbScratch + " kill=false"},
		{"stop", LaunchdJob{Loaded: true, Running: true, PID: 7}, ControlStop, "Launchd.Bootout " + lbScratch},
	} {
		f := newFakeEnv(t)
		f.label = lbScratch
		f.putFile(lbScratchPlist, string(RenderAgentPlist(AgentSpec{Label: lbScratch, Binary: plBinary, Listen: DefaultListen, TokenFile: plLocalTok, Path: plPATH, Home: plHome})), 0o644)
		f.jobs[lbScratch] = c.job
		if err := Control(ctx, scratchEnv(f), c.action); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if !f.called(c.want) {
			t.Errorf("%s: calls %q, want %q", c.name, launchdCalls(f), c.want)
		}
		onlyScratch(t, c.name, f)
	}
}

// TestControlStartBootstrapsOnlyAPlistOfItsOwnLabel pins that, under a
// scratch label, start loads a plist only when its own Label is that label.
// launchd names the job from the plist's Label, so a copy of the real agent's
// plist saved under the scratch file name must never be bootstrapped. The
// plist is read here because the label cannot be judged otherwise: one that
// is unreadable or missing is refused too, and a hand-written plist without
// wt's marker but with the right Label still starts. Under the default label
// start never reads the plist, as it always did: a binary plist, or one with
// another Label, is bootstrapped as found. It matters because the scratch
// rule must not take a start away from the default label.
func TestControlStartBootstrapsOnlyAPlistOfItsOwnLabel(t *testing.T) {
	ctx := context.Background()
	scratchSpec := AgentSpec{Label: lbScratch, Binary: plBinary, Listen: DefaultListen, TokenFile: plLocalTok, Path: plPATH, Home: plHome}
	realCopy := string(RenderAgentPlist(plSpec())) // inner Label is the real one
	cases := []struct {
		name    string
		content string
		refuse  string
	}{
		{name: "own plist", content: string(RenderAgentPlist(scratchSpec))},
		{name: "a copy of the real agent's plist", content: realCopy, refuse: "not " + lbScratch},
		{name: "no wt marker, right label", content: strings.Replace(string(RenderAgentPlist(scratchSpec)), "<!-- managed by wt -->", "", 1)},
		{name: "unreadable as a plist", content: "bplist00", refuse: "binary plist"},
		{name: "no plist", refuse: "cannot read"},
	}
	for _, c := range cases {
		f := newFakeEnv(t)
		f.label = lbScratch
		if c.name != "no plist" {
			f.putFile(lbScratchPlist, c.content, 0o644)
		}
		err := Control(ctx, scratchEnv(f), ControlStart)
		if c.refuse == "" {
			if err != nil || !f.called("Launchd.Bootstrap "+lbScratchPlist) {
				t.Errorf("%s: err %v calls %q, want the bootstrap", c.name, err, launchdCalls(f))
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.refuse) {
			t.Errorf("%s: err %v, want it to say %q", c.name, err, c.refuse)
		}
		for _, call := range f.calls {
			if strings.HasPrefix(call, "Launchd.Bootstrap") {
				t.Errorf("%s: bootstrapped anyway: %q", c.name, call)
			}
		}
	}
	// The default label loads whatever is there, unread.
	for name, content := range map[string]string{
		"binary plist":          "bplist00",
		"hand-written, another": string(RenderAgentPlist(scratchSpec)),
	} {
		f := newFakeEnv(t)
		f.putFile(plAgentPath, content, 0o644)
		if err := Control(ctx, f.Env(), ControlStart); err != nil || !f.called("Launchd.Bootstrap "+plAgentPath) {
			t.Errorf("default label, %s: err %v calls %q, want the bootstrap", name, err, launchdCalls(f))
		}
	}
}

// TestAForeignLabelPlistRefusesEveryPlanThatWouldLoadIt pins the observe-time
// guard: a plist saved under the scratch label's file name but carrying the
// real agent's Label (so launchd would load the real job from it) is marked
// by Observe (AgentState.LabelMismatch), and then the setup plan, the restart
// plan and the Setup tab's start all refuse with that reason, whatever the
// job's state, while the same copy under the default label is judged as
// before (no mismatch: it is the default's own file). It matters because the
// bootstrap steps of those plans, not only start, would otherwise load the
// real local.wt-model.serve from a scratch run.
func TestAForeignLabelPlistRefusesEveryPlanThatWouldLoadIt(t *testing.T) {
	ctx := context.Background()
	for _, loaded := range []bool{false, true} {
		f := applyServiceFake(t)
		f.label = lbScratch
		f.env["PATH"] = plPATH
		f.files[plBinary], f.modes[plBinary] = []byte("bin"), 0o755
		delete(f.files, plAgentPath)
		f.putFile(lbScratchPlist, string(RenderAgentPlist(plSpec())), 0o644) // the real Label inside
		f.jobs[lbScratch] = LaunchdJob{Loaded: loaded, Running: loaded, PID: 4123}
		delete(f.jobs, AgentLabel)
		env := scratchEnv(f)

		st := Observe(ctx, env, ObserveOptions{ListenPort: 8788})
		if !strings.Contains(st.Agent.LabelMismatch, AgentLabel) || !strings.Contains(st.Agent.LabelMismatch, lbScratch) {
			t.Fatalf("loaded=%t: LabelMismatch = %q, want it to name both labels", loaded, st.Agent.LabelMismatch)
		}
		_, err := BuildPlan(st, Desired{Desired: modelmode.Desired{Mode: modelclient.ModeLocal}, AdminWant: AdminWant{Listen: "127.0.0.1:8788"}})
		if err == nil || !strings.Contains(err.Error(), st.Agent.LabelMismatch) {
			t.Errorf("loaded=%t: the setup plan was not refused for it: %v", loaded, err)
		}
		_, err = BuildServicePlan(ObserveService(ctx, env, ServiceObserve{}), ServiceWant{Op: OpRestart})
		if err == nil || !strings.Contains(err.Error(), st.Agent.LabelMismatch) {
			t.Errorf("loaded=%t: the restart plan was not refused for it: %v", loaded, err)
		}
		f.jobs[lbScratch] = LaunchdJob{}
		if err := Control(ctx, env, ControlStart); err == nil || !strings.Contains(err.Error(), lbScratch) {
			t.Errorf("loaded=%t: start was not refused for it: %v", loaded, err)
		}
	}

	// The default label never marks a mismatch.
	f := applyServiceFake(t)
	f.putFile(plAgentPath, string(RenderAgentPlist(AgentSpec{Label: lbScratch, Binary: plBinary, Listen: DefaultListen, TokenFile: plLocalTok, Path: plPATH, Home: plHome})), 0o644)
	if st := Observe(ctx, f.Env(), ObserveOptions{}); st.Agent.LabelMismatch != "" {
		t.Errorf("default label: LabelMismatch = %q, want none", st.Agent.LabelMismatch)
	}
}

// swapOnStep returns a progress func that, when the line for the given step
// is printed (the moment after the plan was built and confirmed, right before
// that step runs), rewrites the scratch plist as a managed copy of the real
// agent's plist: its own Label is local.wt-model.serve.
func swapOnStep(f *fakeEnv, step string) func(string) {
	return func(line string) {
		if line == step || strings.HasSuffix(line, ": "+step) {
			f.putFile(lbScratchPlist, string(RenderAgentPlist(plSpec())), 0o644)
		}
	}
}

// bootstrapped reports whether any Launchd.Bootstrap call was made.
func bootstrapped(f *fakeEnv) bool { return f.called("Launchd.Bootstrap") }

// TestABootstrapRechecksThePlistsOwnLabel pins #822: under a scratch label,
// every bootstrap of the agent (the setup plan's, the restart's when the job
// is not loaded, and the reload's) re-reads the plist right before launchctl
// bootstrap and refuses a plist whose own Label is not the scratch label,
// calling no Bootstrap and running no later step. The plist is swapped after
// the plan was built (at the progress line of the step), so only this
// apply-time check can catch it. A reload checks before its bootout too, so a
// plist swapped before the reload began leaves the running server alone;
// swapped between the bootout and the bootstrap, the server is left unloaded
// and the recovery says to check the plist before starting it by hand. A
// setup plan refused after its pair step was set (a key rotation with a plist
// change) likewise gives the by-hand bootstrap only once the plist carries the
// scratch Label again, never a bare bootstrap of the refused file. Under
// the default label the plist is not re-read: the bootstrap goes ahead as it
// always did. It matters because launchd names the job from the plist's own
// Label, so a scratch run would otherwise load the real local.wt-model.serve.
func TestABootstrapRechecksThePlistsOwnLabel(t *testing.T) {
	ctx := context.Background()

	// Setup: a listen change on a loaded scratch agent writes the plist,
	// boots the job out and bootstraps it; the swap lands after the write.
	f := apEnv(t)
	f.label = lbScratch
	f.env["PATH"] = plPATH
	f.files[plBinary], f.modes[plBinary] = []byte("bin"), 0o755
	f.plistInfo = litellm.ProxyPlistInfo{Path: plLiteLLM, Port: 4000, EnvNames: []string{"LITELLM_MASTER_KEY"}}
	f.bootstrapPID = 4123
	f.listenerFromJob = true
	p, err := BuildPlan(Observe(ctx, scratchEnv(f), ObserveOptions{}), Desired{Desired: modelmode.Desired{Mode: modelclient.ModeLocal}})
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	if r := Apply(ctx, scratchEnv(f), p, nil); r.Err != nil {
		t.Fatalf("Apply: %v", r.Err)
	}
	p, err = BuildPlan(Observe(ctx, scratchEnv(f), ObserveOptions{ListenPort: 8788}),
		Desired{Desired: modelmode.Desired{Mode: modelclient.ModeLocal}, AdminWant: AdminWant{Listen: "127.0.0.1:8788"}})
	if err != nil {
		t.Fatalf("BuildPlan (listen change): %v", err)
	}
	f.calls = nil
	r := Apply(ctx, scratchEnv(f), p, swapOnStep(f, "load the LaunchAgent"))
	if r.Err == nil || !strings.Contains(r.Err.Error(), "not "+lbScratch) || !strings.Contains(r.Err.Error(), "nothing was loaded") {
		t.Errorf("setup: err %v, want the label refusal", r.Err)
	}
	if r.Failed == nil || r.Failed.Kind != StepBootstrap {
		t.Errorf("setup: failed step %+v, want the bootstrap", r.Failed)
	}
	if bootstrapped(f) {
		t.Errorf("setup: bootstrapped anyway: %q", launchdCalls(f))
	}
	for _, s := range r.Done {
		if s.Kind == StepWait || s.Kind == StepConfig {
			t.Errorf("setup: a later step ran: %+v", s)
		}
	}

	// Setup, pair already set: a key rotation with a plist change sets the
	// pair before the agent's bootstrap, so the refusal leaves the pair ahead
	// of the server and Recovery speaks. It must not hand the user a bare
	// bootstrap of the plist just refused (that loads the real job): the
	// bootstrap is given only once the plist carries the scratch Label again.
	f = rotEnv(t)
	f.label = lbScratch
	p = mustPlan(t, rotateState(), Desired{Desired: modelmode.Desired{Mode: modelclient.ModeLocal}, AdminWant: AdminWant{LiteLLM: LiteLLMRotateKey}})
	spec := plSpec()
	spec.Label = lbScratch
	p.Agent = &spec
	var steps []Step
	for _, s := range p.Steps {
		if s.Kind == StepKickstart {
			steps = append(steps,
				Step{Kind: StepPlist, Path: lbScratchPlist},
				Step{Kind: StepBootout, Path: lbScratchPlist},
				Step{Kind: StepBootstrap, Path: lbScratchPlist})
			continue
		}
		steps = append(steps, s)
	}
	p.Steps = steps
	r = Apply(ctx, scratchEnv(f), p, swapOnStep(f, "load the LaunchAgent"))
	if r.Failed == nil || r.Failed.Kind != StepBootstrap || !f.called("Config.SetPair") {
		t.Fatalf("setup (pair set): failed %+v err %v, want the bootstrap refused after the pair was set", r.Failed, r.Err)
	}
	if r.Err == nil || !strings.Contains(r.Err.Error(), "not "+lbScratch) {
		t.Errorf("setup (pair set): err %v, want the label refusal", r.Err)
	}
	if f.called("Launchd.Bootstrap " + lbScratchPlist) {
		t.Errorf("setup (pair set): bootstrapped anyway: %q", launchdCalls(f))
	}
	bare := "`launchctl bootstrap gui/501 " + lbScratchPlist + "`"
	gate := "once " + lbScratchPlist + " carries the Label " + lbScratch + " again"
	if i := strings.Index(r.Recovery, bare); i >= 0 && !strings.Contains(r.Recovery[:i], gate) {
		t.Errorf("setup (pair set): Recovery %q gives a bare bootstrap of the refused plist", r.Recovery)
	}
	if !strings.Contains(r.Recovery, gate) || !strings.Contains(r.Recovery, bare) {
		t.Errorf("setup (pair set): Recovery %q, want the bootstrap only %s", r.Recovery, gate)
	}

	// scratchService is a loaded (or not) scratch agent with its own plist.
	scratchService := func(loaded bool) *fakeEnv {
		f := applyServiceFake(t)
		f.label = lbScratch
		delete(f.files, plAgentPath)
		job := f.jobs[AgentLabel]
		delete(f.jobs, AgentLabel)
		if loaded {
			f.jobs[lbScratch] = job
		}
		f.putFile(lbScratchPlist, string(RenderAgentPlist(AgentSpec{Label: lbScratch, Binary: plBinary, Listen: DefaultListen, TokenFile: plLocalTok, Path: plPATH, Home: plHome})), 0o600)
		return f
	}
	servicePlan := func(f *fakeEnv, reload bool, want RestartKind) ServicePlan {
		t.Helper()
		plan, err := BuildServicePlan(ObserveService(ctx, scratchEnv(f), ServiceObserve{}), ServiceWant{Op: OpRestart, Reload: reload})
		if err != nil {
			t.Fatalf("BuildServicePlan: %v", err)
		}
		if plan.Restart != want {
			t.Fatalf("restart kind %s, want %s", plan.Restart, want)
		}
		return plan
	}

	// Restart of a job that is not loaded: a bootstrap.
	f = scratchService(false)
	res := ApplyService(ctx, scratchEnv(f), servicePlan(f, false, RestartBootstrap), swapOnStep(f, "load the LaunchAgent"))
	if res.Err == nil || !strings.Contains(res.Err.Error(), "not "+lbScratch) {
		t.Errorf("restart (bootstrap): err %v, want the label refusal", res.Err)
	}
	if bootstrapped(f) || len(res.Done) != 0 {
		t.Errorf("restart (bootstrap): calls %q, done %+v, want no bootstrap and no step done", launchdCalls(f), res.Done)
	}

	// Reload, swapped before the bootout: nothing is unloaded.
	f = scratchService(true)
	res = ApplyService(ctx, scratchEnv(f), servicePlan(f, true, RestartReload), swapOnStep(f, "unload the LaunchAgent"))
	if res.Err == nil || !strings.Contains(res.Err.Error(), "not "+lbScratch) || !strings.Contains(res.Err.Error(), "nothing was changed") {
		t.Errorf("reload (before the bootout): err %v, want the label refusal", res.Err)
	}
	if bootstrapped(f) || f.called("Launchd.Bootout") || res.Changed {
		t.Errorf("reload (before the bootout): calls %q changed %t, want no bootout and no bootstrap", launchdCalls(f), res.Changed)
	}

	// Reload, swapped after the bootout: the server stays unloaded.
	f = scratchService(true)
	res = ApplyService(ctx, scratchEnv(f), servicePlan(f, true, RestartReload), swapOnStep(f, "load the LaunchAgent"))
	if res.Err == nil || !strings.Contains(res.Err.Error(), "not "+lbScratch) || !strings.Contains(res.Err.Error(), "nothing was loaded") {
		t.Errorf("reload (after the bootout): err %v, want the label refusal", res.Err)
	}
	if bootstrapped(f) || !f.called("Launchd.Bootout "+lbScratch) {
		t.Errorf("reload (after the bootout): calls %q, want the bootout and no bootstrap", launchdCalls(f))
	}
	if res.Failed == nil || res.Failed.Kind != StepBootstrap || !strings.Contains(res.Recovery, lbScratch) {
		t.Errorf("reload (after the bootout): failed %+v recovery %q, want the bootstrap and a recovery naming the label", res.Failed, res.Recovery)
	}
	if f.releaseCalls != f.shieldCalls {
		t.Errorf("reload (after the bootout): shield taken %d, lifted %d", f.shieldCalls, f.releaseCalls)
	}

	// The default label does not re-read: a plist with another Label inside
	// is bootstrapped as found.
	f = applyServiceFake(t)
	f.jobs[AgentLabel] = LaunchdJob{}
	plan, err := BuildServicePlan(ObserveService(ctx, f.Env(), ServiceObserve{}), ServiceWant{Op: OpRestart})
	if err != nil || plan.Restart != RestartBootstrap {
		t.Fatalf("default label: plan %s, err %v, want a bootstrap", plan.Restart, err)
	}
	other := string(RenderAgentPlist(AgentSpec{Label: lbScratch, Binary: plBinary, Listen: DefaultListen, TokenFile: plLocalTok, Path: plPATH, Home: plHome}))
	res = ApplyService(ctx, f.Env(), plan, func(line string) {
		if line == "load the LaunchAgent" {
			f.putFile(plAgentPath, other, 0o600)
		}
	})
	if res.Err != nil || !f.called("Launchd.Bootstrap "+plAgentPath) {
		t.Errorf("default label: err %v calls %q, want the bootstrap", res.Err, launchdCalls(f))
	}
}

// TestABadLabelReachesNoLaunchdJob pins that a WT_MODEL_LABEL DefaultEnv
// refused stops everything before launchctl: Observe reports the platform
// unusable with the variable named, the local and restart plans are refused,
// and Control issues nothing, never falling back to the real label. It
// matters because a fallback would act on the machine's own server in a run
// that asked for a scratch one.
func TestABadLabelReachesNoLaunchdJob(t *testing.T) {
	ctx := context.Background()
	f := apEnv(t)
	f.putFile(plAgentPath, string(RenderAgentPlist(plSpec())), 0o644)
	f.putFile(plLocalTok, "TOKEN-VALUE\n", 0o600)
	f.jobs[AgentLabel] = LaunchdJob{Loaded: true, Running: true, PID: 4123}
	env := f.Env()
	_, lerr := ResolveLabel(lookupOf(map[string]string{LabelEnv: "homebrew.mxcl.ollama"}))
	if lerr == nil {
		t.Fatal("the bad label was taken")
	}
	env = WithLabelError(env, lerr)

	st := Observe(ctx, env, ObserveOptions{})
	if st.Platform.OK || !strings.Contains(st.Platform.Reason, LabelEnv) {
		t.Errorf("platform = %+v, want unusable naming %s", st.Platform, LabelEnv)
	}
	if st.Agent.Present {
		t.Errorf("the real agent plist was read under a refused label: %+v", st.Agent)
	}
	if !st.Agent.LabelRefused || st.Agent.Label != "" {
		t.Errorf("agent = %+v, want LabelRefused with no label", st.Agent)
	}
	if _, err := BuildPlan(st, Desired{Desired: modelmode.Desired{Mode: modelclient.ModeLocal}}); err == nil {
		t.Errorf("a local plan was made under a refused label")
	}
	sst := ObserveService(ctx, env, ServiceObserve{})
	if _, err := BuildServicePlan(sst, ServiceWant{Op: OpRestart}); err == nil {
		t.Errorf("a restart plan was made under a refused label")
	}
	for _, a := range []ControlAction{ControlStart, ControlStop, ControlRestart} {
		if err := Control(ctx, env, a); err == nil {
			t.Errorf("%s under a refused label: no error", a)
		}
	}
	if calls := launchdCalls(f); len(calls) != 0 {
		t.Errorf("launchd was reached under a refused label: %q", calls)
	}
}

// TestRedirectedHomeWithTheDefaultLabelWarns pins the warning half of #796:
// a run whose HOME is not this user's own, or whose XDG_CONFIG_HOME is not the
// config home the real agent was set up with, while the label is still the
// default, says in the setup and restart plans that the steps act on this
// machine's real server (a note, never a refusal); the same run with a
// scratch label, or with the real home, says nothing. XDG alone moves only
// the config home, not the plist: it warns only when the agent's plist (found
// under the real HOME) names a token file outside that XDG home, or there is
// no plist yet, so a user whose everyday shell sets XDG_CONFIG_HOME is not
// warned on every run. It matters because a scratch-HOME dry run used to plan
// a bootout of the live agent silently.
func TestRedirectedHomeWithTheDefaultLabelWarns(t *testing.T) {
	ctx := context.Background()
	const real = "/Users/real_user"
	cases := []struct {
		name    string
		xdg     string
		real    string
		label   string
		tokHome string // config home the agent plist's token lives under ("" keeps plHome/.config)
		noPlist bool
		warn    bool
		what    string
	}{
		{name: "HOME redirected", real: real, warn: true, what: "HOME"},
		{name: "XDG redirected, agent set up elsewhere", real: plHome, xdg: "/tmp/scratch/.config", warn: true, what: "XDG_CONFIG_HOME"},
		{name: "XDG redirected, no plist yet", real: plHome, xdg: "/tmp/scratch/.config", noPlist: true, warn: true, what: "XDG_CONFIG_HOME"},
		{name: "XDG is HOME, not the real token's home", real: plHome, xdg: plHome, warn: true, what: "XDG_CONFIG_HOME"},
		{name: "XDG is the filesystem root", real: plHome, xdg: "/", warn: true, what: "XDG_CONFIG_HOME"},
		{name: "XDG ~/.config is the real default", real: plHome, xdg: "~/.config"},
		{name: "XDG everyday, agent set up under it", real: plHome, xdg: "/Users/user_name/cfg", tokHome: "/Users/user_name/cfg"},
		{name: "XDG at the real default", real: plHome, xdg: plHome + "/.config/"},
		{name: "the real home", real: plHome},
		{name: "scratch label", real: real, label: lbScratch},
	}
	for _, c := range cases {
		f := applyServiceFake(t)
		// What a setup plan also needs: the binary on PATH and the LiteLLM
		// plist's master key.
		f.env["PATH"] = plPATH
		f.files[plBinary], f.modes[plBinary] = []byte("bin"), 0o755
		f.plistPath = plLiteLLM
		f.plistVars["LITELLM_MASTER_KEY"] = apPlistKey
		f.plistInfo = litellm.ProxyPlistInfo{Path: plLiteLLM, Port: 4000, EnvNames: []string{"LITELLM_MASTER_KEY"}}
		if c.xdg != "" {
			f.env["XDG_CONFIG_HOME"] = c.xdg
		}
		if c.tokHome != "" {
			tok := c.tokHome + "/wt-model/server.token"
			f.putFile(tok, "TOKEN-VALUE\n", 0o600)
			f.putFile(plAgentPath, string(RenderAgentPlist(AgentSpec{Binary: plBinary, Listen: DefaultListen, TokenFile: tok, Path: plPATH, Home: plHome})), 0o600)
		}
		if c.noPlist {
			delete(f.files, plAgentPath)
			delete(f.jobs, AgentLabel)
		}
		env := f.Env()
		env.RealHome = func() (string, error) { return c.real, nil }
		if c.label != "" {
			f.label = c.label
			env.Label = c.label
			f.putFile(lbScratchPlist, string(RenderAgentPlist(AgentSpec{Label: lbScratch, Binary: plBinary, Listen: DefaultListen, TokenFile: plLocalTok, Path: plPATH, Home: plHome})), 0o600)
			f.jobs[lbScratch] = f.jobs[AgentLabel]
		}

		plans := map[string]string{}
		if !c.noPlist { // a restart needs an agent plist to act on
			sst := ObserveService(ctx, env, ServiceObserve{})
			sp, err := BuildServicePlan(sst, ServiceWant{Op: OpRestart})
			if err != nil {
				t.Fatalf("%s: BuildServicePlan: %v", c.name, err)
			}
			plans["restart"] = sp.Format()
			for _, a := range sp.Advice {
				plans["restart"] += "\n" + a.Text
			}
		}
		st := Observe(ctx, env, ObserveOptions{ListenPort: 8788})
		p, err := BuildPlan(st, Desired{Desired: modelmode.Desired{Mode: modelclient.ModeLocal}, AdminWant: AdminWant{Listen: "127.0.0.1:8788"}})
		if err != nil {
			t.Fatalf("%s: BuildPlan: %v", c.name, err)
		}
		plans["setup"] = p.Format()
		for what, s := range plans {
			has := strings.Contains(s, "act on this machine's own model server")
			if has != c.warn {
				t.Errorf("%s: %s plan warns %t, want %t:\n%s", c.name, what, has, c.warn, s)
			}
			if c.warn && (!strings.Contains(s, c.what) || !strings.Contains(s, LabelEnv)) {
				t.Errorf("%s: %s warning does not name %s and %s:\n%s", c.name, what, c.what, LabelEnv, s)
			}
		}
	}

	// No RealHome seam (every other test): no warning, no extra read.
	f := applyServiceFake(t)
	f.home = "/tmp/elsewhere"
	if st := Observe(ctx, f.Env(), ObserveOptions{}); st.Agent.Redirect != "" {
		t.Errorf("a nil RealHome seam still judged the home: %q", st.Agent.Redirect)
	}
	// A RealHome that fails cannot rule a redirect out: it warns, with
	// every kind of answer it can give, and under a scratch label only the
	// LiteLLM clause is set. A test binary's own refusal is not asked.
	for name, answer := range map[string]func() (string, error){
		"an error": func() (string, error) { return "", errors.New("no such user") },
		"no home":  func() (string, error) { return "", nil },
		"errUnder": func() (string, error) { return "", errUnderTest },
	} {
		env := f.Env()
		env.RealHome = answer
		st := Observe(ctx, env, ObserveOptions{})
		if name == "errUnder" {
			if st.Agent.HomeMoved != "" || st.Agent.Redirect != "" {
				t.Errorf("%s: warned: %+v", name, st.Agent)
			}
			continue
		}
		if st.Agent.HomeMoved != realHomeCannotBeKnown || st.Agent.Redirect != realHomeCannotBeKnown {
			t.Errorf("%s: HomeMoved %q Redirect %q, want %q", name, st.Agent.HomeMoved, st.Agent.Redirect, realHomeCannotBeKnown)
		}
		env.Label = lbScratch
		if st := Observe(ctx, env, ObserveOptions{}); st.Agent.HomeMoved != realHomeCannotBeKnown || st.Agent.Redirect != "" {
			t.Errorf("%s, scratch label: HomeMoved %q Redirect %q", name, st.Agent.HomeMoved, st.Agent.Redirect)
		}
		// The LiteLLM note of a create or rotate plan carries it.
		ps := rotateState()
		ps.Agent.HomeMoved = st.Agent.HomeMoved
		p := mustPlan(t, ps, Desired{Desired: modelmode.Desired{Mode: modelclient.ModeLocal}, AdminWant: AdminWant{LiteLLM: LiteLLMRotateKey}})
		if !strings.Contains(p.Format(), realHomeCannotBeKnown) {
			t.Errorf("%s: the rotate plan does not carry the unknown-home note:\n%s", name, p.Format())
		}
	}
}

// TestRedirectedHomeWarnsOnEveryLiteLLMJobStep pins that a plan step that
// touches the LiteLLM job (a create's bootstrap, a rotate's restart) carries
// a note naming local.litellm.proxy whenever HOME is not this user's own,
// under the default label and under a scratch WT_MODEL_LABEL alike, because
// the label seam never moves the LiteLLM job: a scratch run's plist path
// follows HOME while launchctl still addresses the real proxy. It matters
// because a scratch run that rotates or creates LiteLLM would otherwise
// plan a bootout and bootstrap of the machine's own proxy with no word. A plan
// with no LiteLLM step, or a real HOME, says nothing about it.
func TestRedirectedHomeWarnsOnEveryLiteLLMJobStep(t *testing.T) {
	const moved = "HOME is /tmp/scratch, not this user's home /Users/real_user"
	create := Desired{Desired: modelmode.Desired{Mode: modelclient.ModeLocal}, AdminWant: AdminWant{LiteLLM: LiteLLMCreate}}
	rotate := Desired{Desired: modelmode.Desired{Mode: modelclient.ModeLocal}, AdminWant: AdminWant{LiteLLM: LiteLLMRotateKey}}
	cases := []struct {
		name  string
		st    func() State
		want  Desired
		label string
		moved bool
		note  bool
	}{
		{name: "create, default label", st: createState, want: create, moved: true, note: true},
		{name: "create, scratch label", st: createState, want: create, label: lbScratch, moved: true, note: true},
		{name: "rotate, default label", st: rotateState, want: rotate, moved: true, note: true},
		{name: "rotate, scratch label", st: rotateState, want: rotate, label: lbScratch, moved: true, note: true},
		{name: "rotate, real home", st: rotateState, want: rotate},
		{name: "rotate, real home, scratch label", st: rotateState, want: rotate, label: lbScratch},
		{name: "no LiteLLM step", st: baseState, want: Desired{Desired: modelmode.Desired{Mode: modelclient.ModeLocal}}, moved: true},
	}
	for _, c := range cases {
		st := c.st()
		st.Agent.Label = c.label
		if c.moved {
			st.Agent.HomeMoved = moved
		}
		p := mustPlan(t, st, c.want)
		var liteSteps int
		for _, s := range p.Steps {
			if s.Kind == StepKickstartLiteLLM || s.Kind == StepBootstrap && s.Path == st.LiteLLMPlist.Path {
				liteSteps++
			}
		}
		if c.note && liteSteps == 0 {
			t.Fatalf("%s: the plan has no LiteLLM job step; the case tests nothing", c.name)
		}
		var notes int
		for _, n := range p.Notes {
			if strings.Contains(n, litellm.ProxyLabel) && strings.Contains(n, "HOME is /tmp/scratch") {
				notes++
				if !strings.Contains(n, "not scratch") && !strings.Contains(n, "not a scratch") {
					t.Errorf("%s: note %q does not say the real proxy is acted on", c.name, n)
				}
			}
		}
		if (notes == 1) != c.note || notes > 1 {
			t.Errorf("%s: %d LiteLLM redirect notes, want note=%t once:\n%s", c.name, notes, c.note, p.Format())
		}
	}
}

// TestObserveJudgesTheMovedHomeForTheLiteLLMNote pins what Observe itself
// reports (not a hand-set state): HomeMoved when HOME is not this user's own,
// ConfigMoved when only XDG_CONFIG_HOME is set away from <real home>/.config
// (a leading ~ expanded like the rest of the code does), both under the
// default and a scratch label, and nothing for a real home; and that the
// LiteLLM note of a create or rotate plan built from that state fires on
// exactly those cases, the XDG-only one saying a rotation restarts the real
// proxy while the new key lands in the scratch pair, and a WT_LITELLM_PLIST
// elsewhere naming the plist. A user whose permanent config home is
// XDG_CONFIG_HOME (the agent's token already under it) gets no note. It
// matters because the LiteLLM job's plist is never XDG-relative but its key,
// pair and backups are, so an XDG-only scratch run restarts the real proxy
// with a key the real wt-model pair never receives; a permanent XDG user must
// not be told that on every run; and a regression in observeAgent would
// otherwise pass the tests that set the state by hand.
func TestObserveJudgesTheMovedHomeForTheLiteLLMNote(t *testing.T) {
	ctx := context.Background()
	const real = "/Users/real_user"
	cases := []struct {
		name         string
		home, xdg    string
		label        string
		homeMoved    bool
		configMoved  bool
		tokHome      string // config home the agent plist's token lives under ("" keeps plHome/.config)
		litePlist    string // WT_LITELLM_PLIST's path ("" keeps the default)
		liteMoved    bool
		noteContains string
	}{
		{name: "HOME moved, default label", home: "/tmp/scratch", homeMoved: true, noteContains: "HOME is /tmp/scratch"},
		{name: "HOME moved, scratch label", home: "/tmp/scratch", label: lbScratch, homeMoved: true, noteContains: "HOME is /tmp/scratch"},
		{name: "XDG only, default label", home: real, xdg: "/tmp/scratch/.config", configMoved: true, noteContains: "lands in the scratch"},
		{name: "XDG only, scratch label", home: real, xdg: "/tmp/scratch/.config", label: lbScratch, configMoved: true, noteContains: "lands in the scratch"},
		{name: "XDG scratch, agent set up elsewhere", home: real, xdg: "/tmp/scratch/.config", tokHome: real + "/.config", configMoved: true, noteContains: "lands in the scratch"},
		{name: "XDG permanent: the agent lives under it", home: real, xdg: real + "/cfg", tokHome: real + "/cfg"},
		{name: "WT_LITELLM_PLIST elsewhere", home: real, litePlist: "/tmp/scratch/litellm.plist", liteMoved: true, noteContains: "the LiteLLM plist is /tmp/scratch/litellm.plist"},
		{name: "WT_LITELLM_PLIST at the default", home: real, litePlist: real + "/Library/LaunchAgents/local.litellm.proxy.plist"},
		{name: "XDG ~/.config is the default", home: real, xdg: "~/.config"},
		{name: "XDG at the default", home: real, xdg: real + "/.config/"},
		{name: "real home", home: real},
	}
	for _, c := range cases {
		f := applyServiceFake(t)
		f.home = c.home
		if c.xdg != "" {
			f.env["XDG_CONFIG_HOME"] = c.xdg
		}
		if c.tokHome != "" {
			tok := c.tokHome + "/wt-model/server.token"
			f.putFile(tok, "TOKEN-VALUE\n", 0o600)
			f.putFile(c.home+"/Library/LaunchAgents/"+AgentLabel+".plist", string(RenderAgentPlist(AgentSpec{Binary: plBinary, Listen: DefaultListen, TokenFile: tok, Path: plPATH, Home: c.home})), 0o600)
		}
		f.plistPath = c.litePlist
		env := f.Env()
		env.RealHome = func() (string, error) { return real, nil }
		env.Label = c.label
		st := Observe(ctx, env, ObserveOptions{})
		if got := st.Agent.HomeMoved != ""; got != c.homeMoved {
			t.Errorf("%s: HomeMoved = %q, want set=%t", c.name, st.Agent.HomeMoved, c.homeMoved)
		}
		if got := st.Agent.ConfigMoved != ""; got != c.configMoved {
			t.Errorf("%s: ConfigMoved = %q, want set=%t", c.name, st.Agent.ConfigMoved, c.configMoved)
		}
		if got := st.Agent.LiteLLMPlistMoved != ""; got != c.liteMoved {
			t.Errorf("%s: LiteLLMPlistMoved = %q, want set=%t", c.name, st.Agent.LiteLLMPlistMoved, c.liteMoved)
		}
		for _, act := range []LiteLLMAction{LiteLLMCreate, LiteLLMRotateKey} {
			ps := createState()
			if act == LiteLLMRotateKey {
				ps = rotateState()
			}
			ps.Agent.HomeMoved, ps.Agent.ConfigMoved, ps.Agent.LiteLLMPlistMoved = st.Agent.HomeMoved, st.Agent.ConfigMoved, st.Agent.LiteLLMPlistMoved
			p := mustPlan(t, ps, Desired{Desired: modelmode.Desired{Mode: modelclient.ModeLocal}, AdminWant: AdminWant{LiteLLM: act}})
			var notes int
			for _, n := range p.Notes {
				if strings.Contains(n, litellm.ProxyLabel) && strings.Contains(n, LabelEnv) {
					notes++
					if c.noteContains == "" || !strings.Contains(n, c.noteContains) {
						t.Errorf("%s/%s: note %q does not hold %q", c.name, act, n, c.noteContains)
					}
				}
			}
			if want := c.homeMoved || c.configMoved || c.liteMoved; (notes == 1) != want || notes > 1 {
				t.Errorf("%s/%s: %d LiteLLM notes, want one=%t:\n%s", c.name, act, notes, want, p.Format())
			}
		}
	}
}

// TestUnknownHomeWithTheDefaultLabelWarns pins that a run whose HOME cannot
// be read (unset) still says, under the default label, that stop and restart
// would address the real agent: with no home the plist path is unknown, so
// the HOME comparison cannot run, and silence would read as safe. A scratch
// label says nothing. The restart and setup plans built on that fact carry
// the warning text. It matters because x and R boot out or kick the real job
// by label alone.
func TestUnknownHomeWithTheDefaultLabelWarns(t *testing.T) {
	ctx := context.Background()
	for _, label := range []string{"", lbScratch} {
		f := applyServiceFake(t)
		f.home = ""
		env := f.Env()
		env.RealHome = func() (string, error) { return "/Users/real_user", nil }
		env.Label = label
		st := Observe(ctx, env, ObserveOptions{})
		has := strings.Contains(st.Agent.Redirect, "HOME is not set")
		if has != (label == "") {
			t.Errorf("label %q: Redirect = %q", label, st.Agent.Redirect)
		}
		if label != "" {
			continue
		}
		// Plans built on that observed fact (the observed home itself gives
		// no plist to plan from, so it is carried onto a ready state) say so.
		ss := baseServiceState()
		ss.Agent.Redirect = st.Agent.Redirect
		sp := mustServicePlan(t, ss, restartWant())
		var advice string
		for _, a := range sp.Advice {
			advice += a.Text + "\n"
		}
		fs := freshState()
		fs.Agent.Redirect = st.Agent.Redirect
		p := mustPlan(t, fs, Desired{Desired: modelmode.Desired{Mode: modelclient.ModeLocal}})
		for what, text := range map[string]string{"restart": advice, "setup": p.Format()} {
			if !strings.Contains(text, "HOME is not set") || !strings.Contains(text, "act on this machine's own model server") {
				t.Errorf("%s plan from an unknown HOME lacks the warning:\n%s", what, text)
			}
		}
	}
}

// TestDefaultEnvReadsTheLabelOnce pins how the real Env takes WT_MODEL_LABEL:
// a good value becomes Env.Label, a refused one leaves LabelErr set and a
// Launchd seam that refuses with it (unavailable, every call an error), and
// the RealHome seam answers nothing in a test binary. It matters because
// DefaultEnv is the one place the variable is read; every path after it gets
// the label as a value.
func TestDefaultEnvReadsTheLabelOnce(t *testing.T) {
	if env := DefaultEnv(); env.Label != "" || env.LabelErr != nil || env.ServeLabel() != AgentLabel {
		t.Errorf("unset: Label %q err %v, want the default", env.Label, env.LabelErr)
	}
	if home, err := DefaultEnv().RealHome(); err == nil || home != "" {
		t.Errorf("RealHome in a test binary = %q, %v; want an error", home, err)
	}
	t.Setenv(LabelEnv, lbScratch)
	if env := DefaultEnv(); env.Label != lbScratch || env.LabelErr != nil || env.ServeLabel() != lbScratch {
		t.Errorf("scratch: Label %q err %v", env.Label, env.LabelErr)
	}
	t.Setenv(LabelEnv, litellm.ProxyLabel)
	env := DefaultEnv()
	if env.LabelErr == nil || env.Label != "" || env.Launchd.Available() {
		t.Fatalf("LiteLLM label: Label %q err %v available %t, want refused", env.Label, env.LabelErr, env.Launchd.Available())
	}
	ctx := context.Background()
	if _, err := env.Launchd.Print(ctx, AgentLabel); !errors.Is(err, env.LabelErr) {
		t.Errorf("Print under a refused label: %v", err)
	}
	for name, err := range map[string]error{
		"Bootstrap": env.Launchd.Bootstrap(ctx, "/x.plist"),
		"Bootout":   env.Launchd.Bootout(ctx, AgentLabel),
		"Kickstart": env.Launchd.Kickstart(ctx, AgentLabel, true),
	} {
		if !errors.Is(err, env.LabelErr) {
			t.Errorf("%s under a refused label: %v", name, err)
		}
	}
}
