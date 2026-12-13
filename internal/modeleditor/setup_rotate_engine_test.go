package modeleditor

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelping"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelsetup"
	"github.com/ohanaverse/local-ai-setup/wt/internal/servestate"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tokenfile"
)

// rotateHost is tmpHost on macOS, with the test user's uid (the engine
// refuses a token file the user does not own) and real entropy.
type rotateHost struct{ tmpHost }

func (rotateHost) GOOS() string { return "darwin" }
func (rotateHost) UID() int     { return os.Getuid() }

// tmpHost.Executable errors; the plist above names this binary, and a
// rotation that re-renders or compares the agent's arguments needs it.
func (rotateHost) Executable() (string, error) { return "/usr/local/bin/wt-model", nil }
func (rotateHost) RandRead(b []byte) error {
	_, err := rand.Read(b) // crypto/rand
	return err
}

// loadedLaunchd is a launchd with the agent loaded and running. It records
// every call as a string and runs onKick on a kickstart, which is where the
// test starts the "new server" by writing a newer serve.json.
type loadedLaunchd struct {
	calls  *[]string
	onKick func()
}

func (loadedLaunchd) Available() bool { return true }
func (loadedLaunchd) Print(context.Context, string) (modelsetup.LaunchdJob, error) {
	return modelsetup.LaunchdJob{Loaded: true, Running: true, PID: 4242}, nil
}
func (l loadedLaunchd) Bootstrap(_ context.Context, p string) error {
	*l.calls = append(*l.calls, "bootstrap "+p)
	return nil
}
func (l loadedLaunchd) Bootout(_ context.Context, label string) error {
	*l.calls = append(*l.calls, "bootout "+label)
	return nil
}
func (l loadedLaunchd) Kickstart(_ context.Context, label string, kill bool) error {
	*l.calls = append(*l.calls, "kickstart "+label+" kill="+strconv.FormatBool(kill))
	l.onKick()
	return nil
}

// acceptNet is recNet whose Ping answers cleanly and keeps the token each
// ping carried, in a slice the test only searches, never prints.
type acceptNet struct {
	recNet
	tokens *[]string
}

func (n acceptNet) Ping(_ context.Context, ep modelping.Endpoint) (modelapi.Ping, modelping.Kind, string, error) {
	*n.tokens = append(*n.tokens, ep.Token)
	return modelapi.Ping{}, modelping.KindNone, "", nil
}

// TestSetupTabRotateOverTheRealEngineNeverShowsTheToken drives T, then y,
// through the production RotatePlan and RotateApply (PR 1's service engine
// with PR 2's rotation) over the seams above: a temp home holding a managed
// plist and a 0600 token file with a recognisable old value, a serve.json
// that a kickstart replaces with a newer one, a Net that accepts every ping.
// At a wide and a 40x12 terminal it scans the plan screen, the screen while
// the apply is out, the result screen, the status, the result's text, notes
// and recovery, and every launchd call and ping url, for the old and the
// new token: none holds either. It also pins what the engine did through
// the tab: the file now differs and is 0600, exactly one `kickstart -k` and
// no bootout were issued, the one ping that carried a token carried the new
// one, and the status names tokenfile.Fingerprint of the new value.
func TestSetupTabRotateOverTheRealEngineNeverShowsTheToken(t *testing.T) {
	const oldTok = "OLD-SENTINEL-0123456789abcdef0123456789abcdef"
	for _, size := range [][2]int{{140, 50}, {40, 12}} {
		dir := t.TempDir()
		t.Setenv("HOME", dir)
		scratchConfigHome(t)
		tokPath := filepath.Join(dir, "wt-model", "server.token")
		plistPath := filepath.Join(dir, "Library", "LaunchAgents", modelsetup.AgentLabel+".plist")
		record := servestate.Store{Path: filepath.Join(dir, "serve.json")}
		for _, d := range []string{filepath.Dir(tokPath), filepath.Dir(plistPath)} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		plist := modelsetup.RenderAgentPlist(modelsetup.AgentSpec{Binary: "/usr/local/bin/wt-model", Listen: "127.0.0.1:8787", TokenFile: tokPath, Path: "/usr/bin:/bin", Home: dir})
		if err := os.WriteFile(tokPath, []byte(oldTok+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(plistPath, plist, 0o600); err != nil {
			t.Fatal(err)
		}
		rec := servestate.Record{PID: 4242, Listen: "127.0.0.1:8787", TokenFile: tokPath, Started: time.Now().Add(-time.Hour)}
		if err := record.Write(rec); err != nil {
			t.Fatal(err)
		}

		var calls, pings, gets, pingTokens []string
		env := modelsetup.DefaultEnv()
		env.Host = rotateHost{tmpHost{home: dir}}
		env.Launchd = loadedLaunchd{calls: &calls, onKick: func() {
			rec.PID, rec.Started = 4243, time.Now()
			if err := record.Write(rec); err != nil {
				t.Error(err)
			}
		}}
		env.Net = acceptNet{recNet{&pings, &gets}, &pingTokens}
		env.LiteLLM = noLiteLLM{dir: dir}
		env.Record = record
		env.PidAlive = func(int) bool { return true }
		env.Sessions = func(context.Context, servestate.Record) (servestate.SessionSummary, error) {
			return servestate.SessionSummary{Models: map[string]int{}}, nil
		}

		sm := &setupMachine{states: []modelsetup.State{fullState()}}
		m := setupEditor(t, sm, size[0], size[1])
		prod := SetupDepsFromEnv(env)
		m.opts.Setup.RotatePlan, m.opts.Setup.RotateApply = prod.RotatePlan, prod.RotateApply

		m = keys(t, m, "T")
		if m.setup.phase != setupConfirm || m.setup.prompt != promptRotate {
			t.Fatalf("%dx%d: T did not reach the rotate confirm: phase %v, status %q", size[0], size[1], m.setup.phase, m.setup.status)
		}
		screens := []string{plain(m), m.setup.status, m.setup.rotateText, m.setup.rotate.Question}
		if size[0] == 140 && !strings.Contains(flat(plain(m)), flat("replace the token file")) {
			t.Errorf("the plan screen does not list the token step:\n%s", plain(m))
		}
		next, apply := m.Update(keyMsg("y"))
		m = next.(*model)
		screens = append(screens, plain(m), m.setup.status)
		m = send(t, m, apply())
		if m.setup.result == nil {
			t.Fatalf("%dx%d: no result screen after the rotation; status %q", size[0], size[1], m.setup.status)
		}
		screens = append(screens, plain(m), m.setup.status, m.setup.result.Text, strings.Join(m.setup.result.Notes, "\n"), m.setup.result.Recovery)

		raw, err := os.ReadFile(tokPath)
		if err != nil {
			t.Fatal(err)
		}
		newTok := strings.TrimSpace(string(raw))
		if newTok == "" || newTok == oldTok {
			t.Fatalf("%dx%d: the token file was not replaced", size[0], size[1])
		}
		if fi, err := os.Stat(tokPath); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%dx%d: token file is not 0600 (stat error %v)", size[0], size[1], err)
		}
		for _, s := range append(append(screens, calls...), append(pings, gets...)...) {
			if strings.Contains(s, oldTok) || strings.Contains(s, newTok) || strings.Contains(s, "SENTINEL") {
				t.Errorf("%dx%d: a token reached the screen or a seam call:\n%s", size[0], size[1], s)
			}
		}
		if len(calls) != 1 || calls[0] != "kickstart "+modelsetup.AgentLabel+" kill=true" {
			t.Errorf("%dx%d: launchd calls = %q, want exactly one kickstart -k and no bootout", size[0], size[1], calls)
		}
		if !slices.Contains(pingTokens, newTok) || slices.Contains(pingTokens, oldTok) {
			t.Errorf("%dx%d: the verifying ping did not carry the new token alone (%d pings with a token)", size[0], size[1], len(pingTokens))
		}
		if want := "token rotated: fingerprint " + tokenfile.Fingerprint(newTok); !strings.Contains(m.setup.status, want) {
			t.Errorf("%dx%d: status %q lacks %q", size[0], size[1], m.setup.status, want)
		}
	}
}
