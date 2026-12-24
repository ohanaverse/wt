package modelsetup

import (
	"context"
	"strings"
	"testing"

	"github.com/ohanaverse/wt/internal/litellm"
	"github.com/ohanaverse/wt/internal/modelclient"
	"github.com/ohanaverse/wt/internal/modelmode"
)

// oldPlist is the plist an earlier build wrote: RenderLiteLLMPlist without
// the --host pair.
func oldPlist() []byte {
	b := RenderLiteLLMPlist(LiteLLMSpec{Binary: plLiteLLMBin, ConfigPath: plLiteLLMCfg, Path: plPATH, Home: plHome,
		Port: 4000, MasterKey: apOldMaster, SaltKey: apOldSalt})
	return []byte(strings.Replace(string(b), "\t\t<string>--host</string>\n\t\t<string>127.0.0.1</string>\n", "", 1))
}

func bindWant() Desired {
	return Desired{Desired: modelmode.Desired{Mode: modelclient.ModeLocal}, AdminWant: AdminWant{LiteLLM: LiteLLMBindLoopback}}
}

func bindState() State {
	st := rotateState()
	st.LiteLLMPlist.NoHost = true
	return st
}

// TestAddHostArgKeepsEveryOtherByte pins that the argument edit inserts only
// the two new strings after the last argument: removing them gives back the
// input byte for byte, so keys, environment and formatting survive. Why: the
// plist holds the master key and tuning the user wrote; a rewrite would lose it.
func TestAddHostArgKeepsEveryOtherByte(t *testing.T) {
	out, err := AddHostArg(oldPlist())
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != string(RenderLiteLLMPlist(LiteLLMSpec{Binary: plLiteLLMBin, ConfigPath: plLiteLLMCfg, Path: plPATH, Home: plHome,
		Port: 4000, MasterKey: apOldMaster, SaltKey: apOldSalt})) {
		t.Errorf("edited old plist differs from what a new build renders:\n%s", out)
	}
}

// TestAddHostArgRefuses pins the refusals: a plist that already names --host
// (either form), a binary plist and one with no ProgramArguments change
// nothing. Why: a second run must not append the flag again.
func TestAddHostArgRefuses(t *testing.T) {
	cur := RenderLiteLLMPlist(LiteLLMSpec{Binary: plLiteLLMBin, ConfigPath: plLiteLLMCfg, Path: plPATH, Home: plHome, Port: 4000, MasterKey: "k", SaltKey: "s"})
	eq := strings.Replace(string(cur), "<string>--host</string>\n\t\t<string>127.0.0.1</string>", "<string>--host=0.0.0.0</string>", 1)
	for name, in := range map[string][]byte{"has host": cur, "has host=": []byte(eq), "binary": []byte("bplist00"),
		"none": []byte(`<?xml version="1.0"?><plist version="1.0"><dict><key>Label</key><string>x</string></dict></plist>`)} {
		if out, err := AddHostArg(in); err == nil || out != nil {
			t.Errorf("%s: want a refusal, got %q, %v", name, out, err)
		}
	}
}

// TestObserveFlagsAPlistWithoutHost pins that Observe sets NoHost only for
// wt's own label with arguments and no --host. Why: the warning must not fire
// for a plist already bound, or for one that is not wt's.
func TestObserveFlagsAPlistWithoutHost(t *testing.T) {
	for _, c := range []struct {
		label string
		args  []string
		want  bool
	}{
		{litellm.ProxyLabel, []string{"/b/litellm", "--port", "4000"}, true},
		{litellm.ProxyLabel, []string{"/b/litellm", "--host", "127.0.0.1"}, false},
		{litellm.ProxyLabel, []string{"/b/litellm", "--host=0.0.0.0"}, false},
		{"other.label", []string{"/b/litellm"}, false},
		{litellm.ProxyLabel, nil, false},
	} {
		f := obsConfigured(t)
		f.plistInfo = litellm.ProxyPlistInfo{Path: plLiteLLM, Label: c.label, ProgramArguments: c.args, Port: 4000, EnvNames: []string{"LITELLM_MASTER_KEY"}}
		st := Observe(context.Background(), f.Env(), ObserveOptions{})
		if st.LiteLLMPlist.NoHost != c.want {
			t.Errorf("%s %v: NoHost = %v, want %v", c.label, c.args, st.LiteLLMPlist.NoHost, c.want)
		}
	}
}

// TestBuildPlanBindLoopbackSteps pins the plan: backup, edit, reload, wait, in
// that order, with no pair or agent step, and a refusal when --host is set.
// Why: the edit must be backed up first and applied by a bootout/bootstrap.
func TestBuildPlanBindLoopbackSteps(t *testing.T) {
	p := mustPlan(t, bindState(), bindWant())
	if !sameKinds(kinds(p), StepBackup, StepHostArg, StepKickstartLiteLLM, StepWait) {
		t.Fatalf("steps = %v", kinds(p))
	}
	text := p.Format()
	for _, w := range []string{"--host 127.0.0.1", "launchctl bootout gui/501/local.litellm.proxy", "IPv4"} {
		if !strings.Contains(text, w) {
			t.Errorf("Format does not say %q:\n%s", w, text)
		}
	}
	st := bindState()
	st.LiteLLMPlist.NoHost = false
	q, err := BuildPlan(st, bindWant())
	mustRefuse(t, q, err, "already names --host")
}

// TestApplyBindLoopbackEditsBacksUpAndReloads pins the apply: the old plist is
// kept in the backup directory, the live one gains --host 127.0.0.1 with the
// same mode and environment, LiteLLM is reloaded from it and wt-model's pair
// is untouched. Why: this is the one place setup edits arguments of a plist.
func TestApplyBindLoopbackEditsBacksUpAndReloads(t *testing.T) {
	f := rotEnv(t)
	f.files[plLiteLLM] = oldPlist()
	st := bindState()
	r, _ := apply(t, f, mustPlan(t, st, bindWant()))
	if r.Failed != nil || r.Err != nil {
		t.Fatalf("Failed = %+v, Err = %v", r.Failed, r.Err)
	}
	sc, err := scanArgs(f.files[plLiteLLM])
	if err != nil || !hasHostArg(sc.args) {
		t.Fatalf("plist args = %v, %v", sc.args, err)
	}
	if f.modes[plLiteLLM] != 0o644 {
		t.Errorf("mode = %04o, want unchanged 0644", f.modes[plLiteLLM])
	}
	if envOf(t, f, plLiteLLM)["LITELLM_MASTER_KEY"] != apOldMaster || f.pair.APIKey != apOldMaster {
		t.Errorf("the key or the pair changed")
	}
	if len(backupsOf(f, plLiteLLM)) != 1 {
		t.Errorf("backups = %v", backupsOf(f, plLiteLLM))
	}
	if !f.called("Launchd.Bootout "+litellm.ProxyLabel) || !f.called("Launchd.Bootstrap "+plLiteLLM) {
		t.Errorf("LiteLLM not reloaded: %v", f.calls)
	}
}

// TestApplyBindLoopbackRefusesAnEditedPlistBeforeTheBackup pins that a plist
// that gained --host between plan and apply is refused with nothing written
// or backed up. Why: the edit must not append the flag twice.
func TestApplyBindLoopbackRefusesAnEditedPlistBeforeTheBackup(t *testing.T) {
	f := rotEnv(t) // already carries --host
	r, _ := apply(t, f, mustPlan(t, bindState(), bindWant()))
	if r.Failed == nil || r.Failed.Kind != StepBackup {
		t.Fatalf("Failed = %+v, Err = %v", r.Failed, r.Err)
	}
	if len(backupsOf(f, plLiteLLM)) != 0 || f.called("Launchd.Bootout") {
		t.Errorf("something ran: %v", f.calls)
	}
	if !strings.Contains(r.Recovery, "not changed") {
		t.Errorf("Recovery = %q", r.Recovery)
	}
}

// TestBuildPlanBindLoopbackRefusals pins the plan-time refusals the apply would
// otherwise meet only after the user confirmed: a shell-wrapped plist and an
// unknown home (BackupDir("") is a path relative to the working directory).
// Why: the plan must not offer an edit that cannot work or write a backup into
// the current directory.
func TestBuildPlanBindLoopbackRefusals(t *testing.T) {
	st := bindState()
	st.LiteLLMPlist.ShellWrapped = true
	q, err := BuildPlan(st, bindWant())
	mustRefuse(t, q, err, "through a shell")
	st = bindState()
	st.Host.ConfigHome = ""
	q, err = BuildPlan(st, bindWant())
	mustRefuse(t, q, err, "home directory is not known")
}

// TestBuildPlanBindLoopbackWarnsOfANonLoopbackPair pins the note for a pair url
// that does not name this machine. Why: after the bind wt-model cannot reach
// LiteLLM at a LAN address, while the plan's own wait dials localhost and passes.
func TestBuildPlanBindLoopbackWarnsOfANonLoopbackPair(t *testing.T) {
	for url, want := range map[string]bool{"http://localhost:4000": false, "http://127.0.0.1:4000": false, "": false,
		"http://192.168.1.5:4000": true, "http://mac.local:4000": true} {
		st := bindState()
		st.Pair.URL = url
		text := mustPlan(t, st, bindWant()).Format()
		if got := strings.Contains(text, "does not name 127.0.0.1 or localhost"); got != want {
			t.Errorf("pair url %q: note = %v, want %v", url, got, want)
		}
	}
}

// TestObserveShellWrappedPlist pins that a shell-wrapped plist is flagged and
// that a shell command line naming --host is not warned about. Why: the edit
// cannot reach a shell's command line, and the warning would be false.
func TestObserveShellWrappedPlist(t *testing.T) {
	for _, c := range []struct {
		args          []string
		wrapped, want bool
	}{
		{[]string{"/bin/sh", "-c", "litellm --port 4000"}, true, true},
		{[]string{"/bin/sh", "-c", "litellm --host 127.0.0.1"}, true, false},
	} {
		f := obsConfigured(t)
		f.plistInfo = litellm.ProxyPlistInfo{Path: plLiteLLM, Label: litellm.ProxyLabel, ProgramArguments: c.args, Port: 4000, EnvNames: []string{"LITELLM_MASTER_KEY"}}
		st := Observe(context.Background(), f.Env(), ObserveOptions{})
		if st.LiteLLMPlist.ShellWrapped != c.wrapped || st.LiteLLMPlist.NoHost != c.want {
			t.Errorf("%v: ShellWrapped = %v NoHost = %v, want %v %v", c.args, st.LiteLLMPlist.ShellWrapped, st.LiteLLMPlist.NoHost, c.wrapped, c.want)
		}
	}
}

// TestLiteLLMURLNamesLoopbackWhereWtBindsIt pins which host a plan's LiteLLM
// url carries: 127.0.0.1 for a create and a bind-loopback edit (the listener
// is IPv4 only, so localhost may resolve to ::1 and be refused), localhost for
// the plans that act on a plist wt did not bind, and the plist's own port.
// Why: the pair and the wait step must dial an address the listener answers.
func TestLiteLLMURLNamesLoopbackWhereWtBindsIt(t *testing.T) {
	st := State{}
	st.LiteLLMPlist.Port = 4111
	for a, want := range map[LiteLLMAction]string{
		LiteLLMCreate:         "http://127.0.0.1:4000",
		LiteLLMBindLoopback:   "http://127.0.0.1:4111",
		LiteLLMRotateKey:      "http://localhost:4111",
		LiteLLMUseExistingKey: "http://localhost:4111",
	} {
		if got := liteLLMURL(st, a); got != want {
			t.Errorf("liteLLMURL(%q) = %q, want %q", a, got, want)
		}
	}
	if got := liteLLMURL(State{}, LiteLLMBindLoopback); got != "http://127.0.0.1:4000" {
		t.Errorf("no plist port: %q", got)
	}
}

// TestLiteLLMURLFollowsThePlistsLoopbackHost pins that a rotation or key reuse
// on a plist whose own --host is 127.0.0.1 names 127.0.0.1 in the pair and the
// wait, and that --host= and a non-loopback host are read correctly. Why: a
// plist wt created earlier is IPv4 only, so a rotation that rewrote the pair
// as localhost would bring back the unreachable-listener problem (#14).
func TestLiteLLMURLFollowsThePlistsLoopbackHost(t *testing.T) {
	for _, c := range []struct {
		args []string
		want bool
	}{
		{[]string{"litellm", "--host", "127.0.0.1"}, true},
		{[]string{"litellm", "--host=127.0.0.1"}, true},
		{[]string{"litellm", "--host", "0.0.0.0"}, false},
		{[]string{"litellm", "--host"}, false},
		{[]string{"litellm", "--port", "4000"}, false},
	} {
		if got := hostArgIsLoopback(c.args); got != c.want {
			t.Errorf("hostArgIsLoopback(%v) = %v, want %v", c.args, got, c.want)
		}
	}
	st := State{}
	st.LiteLLMPlist.Port, st.LiteLLMPlist.HostLoopback = 4111, true
	for _, a := range []LiteLLMAction{LiteLLMRotateKey, LiteLLMUseExistingKey} {
		if got := liteLLMURL(st, a); got != "http://127.0.0.1:4111" {
			t.Errorf("liteLLMURL(%q) = %q, want the loopback url", a, got)
		}
	}
}

// TestBindPlanNotesLocalhostPair pins that a bind-loopback plan whose stored
// pair url says localhost carries a note that the wait dials 127.0.0.1. Why:
// the wait would pass while a ::1-first client still cannot reach LiteLLM.
func TestBindPlanNotesLocalhostPair(t *testing.T) {
	st := bindState()
	st.Pair.URL = "http://localhost:4000"
	if n := pairNotLoopbackNote(st); !strings.Contains(n, "still says localhost") {
		t.Fatalf("localhost pair note = %q", n)
	}
	st.Pair.URL = "http://127.0.0.1:4000"
	if n := pairNotLoopbackNote(st); n != "" {
		t.Fatalf("loopback pair note = %q, want none", n)
	}
}

// TestShellHostIsLoopback pins the word match on a shell-wrapped plist's
// command line. Why: rotation must follow a `--host 127.0.0.1` inside `sh -c`
// the way it follows a literal argument, and must not match another host.
func TestShellHostIsLoopback(t *testing.T) {
	for cmd, want := range map[string]bool{
		"litellm --port 4000 --host 127.0.0.1": true,
		"litellm --host=127.0.0.1 --port 4000": true,
		`litellm --host "127.0.0.1"`:           true,
		"litellm --host 0.0.0.0":               false,
		"litellm --port 4000":                  false,
	} {
		if got := shellHostIsLoopback([]string{"/bin/sh", "-c", cmd}); got != want {
			t.Errorf("%q: got %v, want %v", cmd, got, want)
		}
	}
}
