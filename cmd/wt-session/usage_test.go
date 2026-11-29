package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/usageview"
)

const (
	usageSampleFixture      = "../../../docs/contracts/usage-report.sample.json"
	usageUnavailableFixture = "../../../docs/contracts/usage-report.unavailable.sample.json"
)

// usageFixtureReport is the report a fixture document holds, as the wire type.
func usageFixtureReport(t *testing.T, path string) modelapi.UsageReport {
	t.Helper()
	var rep modelapi.UsageReport
	if err := json.Unmarshal([]byte(mustRead(t, path)), &rep); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return rep
}

// usageRig points an app at a fake model server answering GET usage with rep.
func usageRig(t *testing.T, rep modelapi.UsageReport) (*app, *fakeModelServer) {
	t.Helper()
	f := newFakeModelServer(t)
	f.Usage = rep
	a := pointAtFake(t, f, "")
	a.hooks.newClient = fastModelClient
	return a, f
}

// runUsageCmd runs `usage args…` under wt, returning stdout, stderr and the error.
func runUsageCmd(t *testing.T, a *app, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	cmd := usageCmd(a)
	// The root silences cobra's own error line; a lone command must too.
	cmd.SilenceErrors = true
	cmd.SetArgs(args)
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	err := cmd.Execute()
	return out.String(), errOut.String(), err
}

// TestUsagePrintsLikeTheHost pins that `wt usage --json` prints the wire
// report verbatim: with the fake server answering the fixture document, stdout
// is byte-identical to docs/contracts/usage-report.sample.json, the same file
// `wt-model usage --json` is held to, so host and client agree on the
// document.
func TestUsagePrintsLikeTheHost(t *testing.T) {
	a, f := usageRig(t, usageFixtureReport(t, usageSampleFixture))
	out, errOut, err := runUsageCmd(t, a, "--json")
	if err != nil || errOut != "" {
		t.Fatalf("usage --json = %v, stderr %q, want a clean run", err, errOut)
	}
	if want := mustRead(t, usageSampleFixture); out != want {
		t.Errorf("--json differs from usage-report.sample.json:\n%s", out)
	}
	if got := f.count("GET /control/v1/usage?since=3600"); got != 1 {
		t.Errorf("usage asked %d times for since=3600 in %q, want once", got, f.reqs())
	}
}

// TestUsageTextMatchesTheHost is a render-path check: the plain report `wt
// usage` prints is usageview.Render of the report the server answered, at
// width 0 when stdout is no terminal, with nothing added or dropped. It does
// not run `wt-model usage`; the host/client agreement proof is the --json
// byte identity (TestUsagePrintsLikeTheHost here and the wt-model fixture test
// hold both commands to usage-report.sample.json), and both print text
// through the same Render.
func TestUsageTextMatchesTheHost(t *testing.T) {
	rep := usageFixtureReport(t, usageSampleFixture)
	a, _ := usageRig(t, rep)
	out, errOut, err := runUsageCmd(t, a)
	if err != nil || errOut != "" {
		t.Fatalf("usage = %v, stderr %q, want a clean run", err, errOut)
	}
	if want := usageview.Render(rep, 0); out != want {
		t.Errorf("text differs from the host's rendering:\n--- got\n%s--- want\n%s", out, want)
	}
}

// TestUsageEmptyWindowExitsZero pins an answered, empty window: the chains
// print, the model table is replaced by one line, models is [] under --json
// and the exit is 0.
func TestUsageEmptyWindowExitsZero(t *testing.T) {
	rep := usageFixtureReport(t, usageSampleFixture)
	rep.Models = []modelapi.UsageModel{}
	for i := range rep.Aliases {
		a := &rep.Aliases[i]
		a.Requests, a.Errors = 0, 0
		for j := range a.Targets {
			a.Targets[j] = modelapi.UsageTarget{ID: a.Targets[j].ID, Served: a.Targets[j].Served, Order: a.Targets[j].Order,
				ProviderID: a.Targets[j].ProviderID, Location: a.Targets[j].Location, InChain: a.Targets[j].InChain}
		}
	}
	a, _ := usageRig(t, rep)
	out, errOut, err := runUsageCmd(t, a)
	if err != nil || errOut != "" {
		t.Fatalf("err = %v, stderr %q, want exit 0", err, errOut)
	}
	if !strings.Contains(out, "alias/claude-sonnet") || !strings.Contains(out, "no requests in the last 1h") {
		t.Errorf("want the chains and the empty-window line:\n%s", out)
	}
	out, _, err = runUsageCmd(t, a, "--json")
	if err != nil || !strings.Contains(out, `"usage_status": "ok"`) || !strings.Contains(out, `"models": []`) {
		t.Errorf("--json of an empty window: err = %v\n%s", err, out)
	}
}

// TestUsageTextShowsSlotAliasesFirst pins the order the server's report
// arrives in: the slot alias block leads, the other alias blocks follow and
// the model table comes last.
func TestUsageTextShowsSlotAliasesFirst(t *testing.T) {
	a, _ := usageRig(t, usageFixtureReport(t, usageSampleFixture))
	out, _, err := runUsageCmd(t, a, "--since", "6h")
	if err != nil {
		t.Fatal(err)
	}
	slot := strings.Index(out, "alias/claude-sonnet")
	other := strings.Index(out, "alias/open-flash")
	models := strings.Index(out, "MODEL ")
	if slot < 0 || other < 0 || models < 0 || !(slot < other && other < models) {
		t.Errorf("want the slot alias block, then the other blocks, then the model table (positions %d %d %d):\n%s", slot, other, models, out)
	}
}

// TestUsageOldServerSaysSo pins the old-server path: a server without the
// endpoint answers 404 not_found, and the command says so in one error line
// (exit 1, nothing on stdout), not the server's bare "not found".
func TestUsageOldServerSaysSo(t *testing.T) {
	a, f := usageRig(t, modelapi.UsageReport{})
	f.UsageCode = modelapi.CodeNotFound
	for _, args := range [][]string{{}, {"--json"}} {
		out, _, err := runUsageCmd(t, a, args...)
		want := "this model server predates usage — update wt-model and restart wt-model serve"
		if err == nil || err.Error() != want || exitcode.Of(err) != 1 || out != "" {
			t.Errorf("%v: err = %v (code %d), stdout %q, want exit 1 with %q and nothing printed", args, err, exitcode.Of(err), out, want)
		}
	}
}

// TestUsageUnavailableExits1WithChains pins the unreadable-usage path: the
// chains print with no counts, the one error line says why, exit 1; under
// --json the document is the fixture's and the exit is quiet; not configured
// says the server names no database and points at `wt-model usage` on the
// host, the one place the real cause is known.
func TestUsageUnavailableExits1WithChains(t *testing.T) {
	rep := usageFixtureReport(t, usageUnavailableFixture)
	a, _ := usageRig(t, rep)
	out, errOut, err := runUsageCmd(t, a)
	if exitcode.Of(err) != 1 || err == nil || exitcode.IsQuiet(err) {
		t.Fatalf("err = %v (code %d, quiet %v), want a non-quiet exit 1", err, exitcode.Of(err), exitcode.IsQuiet(err))
	}
	if want := "usage unavailable: the spend query failed: psql exited 2"; err.Error() != want {
		t.Errorf("error = %q, want %q", err.Error(), want)
	}
	if errOut != "" {
		t.Errorf("stderr = %q, want the one line left to main", errOut)
	}
	if !strings.Contains(out, "alias/claude-sonnet") || !strings.Contains(out, "claude-sonnet-5-5") || strings.Contains(out, "MODEL ") {
		t.Errorf("stdout should hold the chains and no model table:\n%s", out)
	}

	out, errOut, err = runUsageCmd(t, a, "--json")
	if exitcode.Of(err) != 1 || !exitcode.IsQuiet(err) || errOut != "" {
		t.Errorf("--json: err = %v (code %d, quiet %v), stderr %q, want a quiet exit 1", err, exitcode.Of(err), exitcode.IsQuiet(err), errOut)
	}
	if want := mustRead(t, usageUnavailableFixture); out != want {
		t.Errorf("--json document differs from usage-report.unavailable.sample.json:\n%s", out)
	}

	rep.UsageStatus, rep.UsageReason = modelapi.UsageNotConfigured, ""
	a, _ = usageRig(t, rep)
	out, _, err = runUsageCmd(t, a)
	want := "usage not configured: the model server names no LiteLLM database — run 'wt-model usage' on the model server's host to see why"
	if err == nil || err.Error() != want || exitcode.Of(err) != 1 || exitcode.IsQuiet(err) {
		t.Errorf("not-configured error = %v (code %d), want %q with exit 1", err, exitcode.Of(err), want)
	}
	if !strings.Contains(out, "alias/claude-sonnet") {
		t.Errorf("not configured should still print the chains:\n%s", out)
	}
}

// TestUsageNotConfiguredJSONExitsQuietly pins --json when the server names no
// database: the server's document is printed as it came (not_configured, no
// usage_reason, the chains, models []) and the exit is a quiet 1, so no
// stderr line mixes into a parser's input (style guide J1).
func TestUsageNotConfiguredJSONExitsQuietly(t *testing.T) {
	rep := usageFixtureReport(t, usageUnavailableFixture)
	rep.UsageStatus, rep.UsageReason = modelapi.UsageNotConfigured, ""
	a, _ := usageRig(t, rep)
	out, errOut, err := runUsageCmd(t, a, "--json")
	if exitcode.Of(err) != 1 || !exitcode.IsQuiet(err) || errOut != "" {
		t.Errorf("err = %v (code %d, quiet %v), stderr %q, want a quiet exit 1", err, exitcode.Of(err), exitcode.IsQuiet(err), errOut)
	}
	var got modelapi.UsageReport
	if e := json.Unmarshal([]byte(out), &got); e != nil {
		t.Fatalf("stdout is not one document: %v\n%s", e, out)
	}
	if got.UsageStatus != modelapi.UsageNotConfigured || got.UsageReason != "" || len(got.Aliases) == 0 || got.Models == nil || len(got.Models) != 0 {
		t.Errorf("document = %+v, want not_configured, no reason, the chains and models []", got)
	}
}

// TestUsageBadSinceNeverCallsTheServer pins that a bad --since is refused with
// ParseSince's own wording before the server is opened (not even pinged), the
// review-focus inputs all stopping there; the empty one reads as the default.
func TestUsageBadSinceNeverCallsTheServer(t *testing.T) {
	for _, c := range []struct{ since, want string }{
		{"0", `--since "0" is outside 1m to 90d`},
		{"-1h", `--since "-1h" is outside 1m to 90d`},
		{"30s", `--since "30s" is outside 1m to 90d`},
		{"91d", `--since "91d" is outside 1m to 90d`},
		{"1.5d", `--since "1.5d" is not a duration (use 90m, 6h or 2d)`},
		{"abc", `--since "abc" is not a duration (use 90m, 6h or 2d)`},
	} {
		a, f := usageRig(t, usageFixtureReport(t, usageSampleFixture))
		out, _, err := runUsageCmd(t, a, "--since", c.since)
		if err == nil || err.Error() != c.want || out != "" {
			t.Errorf("--since %q: err = %v, stdout %q, want %q and nothing printed", c.since, err, out, c.want)
		}
		if reqs := f.reqs(); len(reqs) != 0 {
			t.Errorf("--since %q reached the server: %q", c.since, reqs)
		}
	}
	a, f := usageRig(t, usageFixtureReport(t, usageSampleFixture))
	if _, _, err := runUsageCmd(t, a, "--since", ""); err != nil || f.count("GET /control/v1/usage?since=3600") != 1 {
		t.Errorf("--since \"\": err = %v, requests %q, want the default window", err, f.reqs())
	}
}

// TestUsageHostileGroupIsEscaped pins that a model group holding an escape
// sequence and a right-to-left override reaches the terminal spelled out, never
// raw: a served string from the proxy's log must not rewrite the screen.
func TestUsageHostileGroupIsEscaped(t *testing.T) {
	rep := usageFixtureReport(t, usageSampleFixture)
	rep.Aliases[0].ID = "alias/x\x1b[2J\u202eevil"
	// No id, so MODEL prints the logged string itself.
	rep.Models[0].Model, rep.Models[0].ID = "m\x1b]0;t\a", ""
	a, _ := usageRig(t, rep)
	out, _, err := runUsageCmd(t, a)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"\x1b", "\u202e", "\a"} {
		if strings.Contains(out, bad) {
			t.Errorf("stdout holds %q raw:\n%q", bad, out)
		}
	}
}

// TestUsageNoServerConfiguredExits1 pins that, unlike `wt stats`, `wt usage`
// needs a model server: with none configured it refuses with the standard
// refusal and its own clause (exit 1), and prints no report.
func TestUsageNoServerConfiguredExits1(t *testing.T) {
	_, _, h := noServerHome(t)
	out, code := runRootWith(t, h, "usage")
	want := "wt: " + unsetText("usage is not shown")
	if code != 1 {
		t.Errorf("exit = %d, want 1\n%s", code, out)
	}
	if lines := wtLines(out); len(lines) != 1 || lines[0] != want {
		t.Errorf("wt lines = %q, want exactly %q", lines, want)
	}
}

// TestUsageHelpNamesTheContract pins the help the host command has too, with
// the same flag text and default (style guide C2, C3).
func TestUsageHelpNamesTheContract(t *testing.T) {
	c := usageCmd(&app{})
	if c.Short != "Show usage by alias and served model" {
		t.Errorf("Short = %q", c.Short)
	}
	if f := c.Flags().Lookup("json"); f == nil || f.Usage != "print one JSON document (docs/contracts/usage-report.sample.json)" {
		t.Errorf("--json help = %v", f)
	}
	if f := c.Flags().Lookup("since"); f == nil || f.DefValue != "1h" {
		t.Errorf("--since = %v, want a 1h default", f)
	}
	for _, want := range []string{"exit 0", "exit 1", "model server"} {
		if !strings.Contains(strings.ToLower(c.Long), want) {
			t.Errorf("Long does not mention %q:\n%s", want, c.Long)
		}
	}
}
