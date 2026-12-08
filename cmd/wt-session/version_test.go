package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/buildinfo"
	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
)

const versionCommit = "aaaaaaaaaaaa1111111111111111111111111111"

// versionRun runs `wt version args...` against a, returning stdout and the error.
func versionRun(t *testing.T, a *app, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := versionCmd(a)
	cmd.SetArgs(args)
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	err := cmd.Execute()
	return out.String(), err
}

// withLocalBuild stamps the client build for one test and restores it after,
// so the comparison has a known local side. Why: a test binary is unstamped,
// and an unstamped client compares as unknown.
func withLocalBuild(t *testing.T, version, commit string) {
	t.Helper()
	ov, oc := buildinfo.Version, buildinfo.Commit
	buildinfo.Version, buildinfo.Commit = version, commit
	t.Cleanup(func() { buildinfo.Version, buildinfo.Commit = ov, oc })
}

// TestVersionMatchingBuildsSaysMatches proves a server reporting the client's
// commit prints the client line and a "same build" server line, exit 0, and
// that nothing was registered with the server. Why: the command is
// informational and must not start a client session.
func TestVersionMatchingBuildsSaysMatches(t *testing.T) {
	withLocalBuild(t, "v1-1-gaaaaaaa", versionCommit)
	f := newFakeModelServer(t)
	f.PingVersion, f.PingCommit = "v1-1-gaaaaaaa", versionCommit
	a := pointAtFake(t, f, "")
	a.hooks.newClient = fastModelClient
	out, err := versionRun(t, a)
	if err != nil {
		t.Fatalf("err = %v, want exit 0", err)
	}
	if !strings.HasPrefix(out, "wt v1-1-gaaaaaaa") || !strings.Contains(out, "matches this client") {
		t.Errorf("stdout = %q", out)
	}
	if reqs := f.reqs(); len(reqs) != 1 || !strings.Contains(reqs[0], "ping") {
		t.Errorf("requests = %v, want the ping alone", reqs)
	}
}

// TestVersionOlderServerDoesNotReportAVersion proves a ping without a version
// prints "does not report a version" and still exits 0. Why: an older server
// is not an error, only a build the client cannot compare.
func TestVersionOlderServerDoesNotReportAVersion(t *testing.T) {
	withLocalBuild(t, "v1", versionCommit)
	f := newFakeModelServer(t)
	a := pointAtFake(t, f, "")
	a.hooks.newClient = fastModelClient
	out, err := versionRun(t, a)
	if err != nil {
		t.Fatalf("err = %v, want exit 0", err)
	}
	if !strings.Contains(out, "does not report a version") {
		t.Errorf("stdout = %q, want \"does not report a version\"", out)
	}
}

// TestVersionNoServerPrintsOnlyTheClientLine proves native mode and an unset
// mode both print the client line alone, exit 0, never ask the server and
// never open the first-run gate (stdin is a terminal here). Why: with no
// server there is nothing to ask, and `wt version` must work on a machine
// that never chose a mode.
func TestVersionNoServerPrintsOnlyTheClientLine(t *testing.T) {
	for name, extra := range map[string]string{"native": "mode = \"native\"\n", "unset": ""} {
		t.Run(name, func(t *testing.T) {
			withLocalBuild(t, "v1", versionCommit)
			f := newFakeModelServer(t)
			var a *app
			if name == "native" {
				a = pointAtFake(t, f, extra)
			} else {
				// A config home with no [model-server] table at all.
				pointAtFake(t, f, "")
				t.Setenv("XDG_CONFIG_HOME", t.TempDir())
				a = &app{hooks: testHooks()}
			}
			t.Setenv("WT_MODEL_MODE", "")
			stubStdinTTY(t, true)
			out, err := versionRun(t, a)
			if err != nil {
				t.Fatalf("err = %v, want exit 0", err)
			}
			if strings.Count(out, "\n") != 1 || !strings.HasPrefix(out, "wt v1") {
				t.Errorf("stdout = %q, want only the client line", out)
			}
			if len(f.reqs()) != 0 {
				t.Errorf("server was asked: %v", f.reqs())
			}
		})
	}
}

// TestVersionUnreachableServerExits1 proves a configured server that does not
// answer exits 1 with the reason in the error, and that --json still prints
// the document with result "unreachable". Why: the user asked about a server
// and could not be told, which is a failure, not a mismatch.
func TestVersionUnreachableServerExits1(t *testing.T) {
	withLocalBuild(t, "v1", versionCommit)
	f := newFakeModelServer(t)
	a := pointAtFake(t, f, "")
	a.hooks.newClient = fastModelClient
	f.Close()
	out, err := versionRun(t, a)
	if exitcode.Of(err) != 1 || err == nil || err.Error() == "" {
		t.Fatalf("err = %v (exit %d), want exit 1 with a reason", err, exitcode.Of(err))
	}
	if !strings.HasPrefix(out, "wt v1") {
		t.Errorf("stdout = %q, want the client line first", out)
	}
	out, err = versionRun(t, a, "--json")
	if exitcode.Of(err) != 1 {
		t.Fatalf("json: exit %d, want 1", exitcode.Of(err))
	}
	var doc map[string]any
	if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil || doc["result"] != "unreachable" || doc["server"] != nil || doc["message"] == "" {
		t.Errorf("json = %q (%v), want result unreachable, server null, a message", out, jerr)
	}
}

// TestVersionJSONCarriesTheResult proves --json prints one document with the
// version, the client build, the server build and epoch and the result, and
// that a mismatch still exits 0. Why: scripts read the result, not the prose.
func TestVersionJSONCarriesTheResult(t *testing.T) {
	withLocalBuild(t, "v1", versionCommit)
	f := newFakeModelServer(t)
	f.PingVersion, f.PingCommit = "v2", "bbbbbbbbbbbb2222222222222222222222222222"
	a := pointAtFake(t, f, "")
	a.hooks.newClient = fastModelClient
	out, err := versionRun(t, a, "--json")
	if err != nil {
		t.Fatalf("err = %v, want exit 0 (a mismatch is informational)", err)
	}
	var doc struct {
		Version int `json:"version"`
		Client  struct{ Version, Commit, Built string }
		Server  *struct {
			Version, Commit string
			Epoch           int
		}
		Result, Message string
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	if doc.Version != 1 || doc.Client.Version != "v1" || doc.Server == nil || doc.Server.Version != "v2" || doc.Result != "builds_differ" || doc.Message == "" {
		t.Errorf("doc = %+v", doc)
	}
}

// TestVersionReachedThroughTheRealRoot proves `wt version`, run through the
// whole root command, reaches the version command and not the bare-wt
// positional "model id" path. Why: the root also takes positional arguments,
// and a word that collided with a subcommand name would launch instead.
func TestVersionReachedThroughTheRealRoot(t *testing.T) {
	withLocalBuild(t, "v1", versionCommit)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("WT_MODEL_MODE", "native")
	stubStdinTTY(t, false)
	root := rootCmdWith(testHooks())
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"version"})
	if err := root.Execute(); err != nil {
		t.Fatalf("err = %v, want exit 0", err)
	}
	if !strings.HasPrefix(out.String(), "wt v1") || strings.Count(out.String(), "\n") != 1 {
		t.Errorf("stdout = %q, want the client line from the version command", out.String())
	}
}
