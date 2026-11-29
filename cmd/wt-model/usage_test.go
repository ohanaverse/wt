package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/litellm"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/spend"
)

// usageRegistry is the registry the usage tests join against (illustrative,
// 2026-11-28): the claude-sonnet slot alias (a subscription target with a
// cloud fallback), an alias with two cloud targets, an alias whose two local
// targets serve the same route string (omlx and mtplx both log openai/mini),
// and a redirect left behind by a rename.
const usageRegistry = `[[providers]]
id = "claude-subscription"
name = "Claude subscription"
location = "cloud"

[providers.auth]
type = "client-login"

[[providers]]
id = "openrouter"
name = "OpenRouter"
location = "cloud"

[providers.auth]
type = "api_key"
secret_ref = "WT_TEST_USAGE_OPENROUTER_KEY"
base_url = "https://openrouter.ai/api/v1"

[[providers]]
id = "omlx"
name = "oMLX"
location = "local"

[providers.auth]
type = "none"
base_url = "http://localhost:8000"

[[providers]]
id = "mtplx"
name = "MTPLX"
location = "local"

[providers.auth]
type = "none"
base_url = "http://localhost:8003"

[[models]]
id = "claude-sonnet-5-5"
family = "claude"
provider_id = "claude-subscription"
model_name = "claude-sonnet-5-5"
tags = []
context_window = 1000000

[[models]]
id = "openrouter/glm-5.3-flash"
family = "glm"
provider_id = "openrouter"
model_name = "z-ai/glm-5.3-flash"
tags = []

[[models]]
id = "openrouter/mimo-v2.6-flash"
family = "mimo"
provider_id = "openrouter"
model_name = "xiaomi/mimo-v2.6-flash"
tags = []

[[models]]
id = "omlx/mini"
family = "mini"
provider_id = "omlx"
model_name = "mini"
tags = []

[[models]]
id = "mtplx/mini"
family = "mini"
provider_id = "mtplx"
model_name = "mini"
tags = []

[[aliases]]
id = "alias/open-flash"
targets = [{ model = "openrouter/glm-5.3-flash", order = 1 }, { model = "openrouter/mimo-v2.6-flash", order = 2 }]

[[aliases]]
id = "alias/claude-sonnet"
targets = [{ model = "claude-sonnet-5-5", order = 1 }, { model = "openrouter/glm-5.3-flash", order = 2 }]

[[aliases]]
id = "alias/fast"
targets = [{ model = "omlx/mini", order = 1 }, { model = "mtplx/mini", order = 2 }]

[[aliases]]
id = "alias/old-flash"
redirect_to = "alias/open-flash"
`

// usageAsOf is the pinned clock of every usage test (illustrative).
var usageAsOf = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

// usageRows are the spend rows the tests serve: the slot alias on its
// subscription target, a fallback target and an out-of-chain row under
// alias/open-flash, an ambiguous pair under alias/fast, a redirect's own
// traffic, and one row with no model group.
func usageRows() []spend.ServedRow {
	at := func(min int) time.Time { return usageAsOf.Add(-time.Duration(min) * time.Minute) }
	return []spend.ServedRow{
		{ModelGroup: "alias/claude-sonnet", Model: "anthropic/claude-sonnet-5-5", Requests: 21, Errors: 2,
			PromptTokens: 180400, CompletionTokens: 21350, Spend: 3.7, LastSeen: at(8)},
		{ModelGroup: "alias/open-flash", Model: "openrouter/z-ai/glm-5.3-flash", Requests: 9, Errors: 1,
			PromptTokens: 40210, CompletionTokens: 9900, Spend: 0.0412, LastSeen: at(1)},
		{ModelGroup: "alias/open-flash", Model: "openrouter/other/extra-1", Requests: 2, Errors: 1,
			PromptTokens: 5400, CompletionTokens: 310, Spend: 0.002, LastSeen: at(29)},
		{ModelGroup: "alias/fast", Model: "openai/mini", Requests: 5, Errors: 0,
			PromptTokens: 2210, CompletionTokens: 640, Spend: 0, LastSeen: at(18)},
		{ModelGroup: "alias/old-flash", Model: "openrouter/xiaomi/mimo-v2.6-flash", Requests: 4,
			PromptTokens: 31200, CompletionTokens: 4100, Spend: 0.0123, LastSeen: at(39)},
		{ModelGroup: "", Model: "", Requests: 1, Errors: 1, LastSeen: at(45)},
	}
}

// usageCalls records what the usage seam was asked.
type usageCalls struct {
	n          int
	start, end time.Time
}

// usageHost is a host on a scratch machine whose registry is registry, whose
// clock is usageAsOf and whose spend query answers rows and err. No serve
// runs: nothing here reaches a server or a database.
func usageHost(t *testing.T, registry string, rows []spend.ServedRow, err error) (*host, *usageCalls) {
	t.Helper()
	dir := t.TempDir()
	withCleanConfigEnv(t, dir)
	path := filepath.Join(dir, "scratch", "registry.toml")
	if e := os.MkdirAll(filepath.Dir(path), 0o700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(path, []byte(registry), 0o600); e != nil {
		t.Fatal(e)
	}
	t.Setenv("WT_REGISTRY", path)
	t.Setenv("WT_TEST_USAGE_OPENROUTER_KEY", "sk-or-SENTINEL-must-never-print")
	calls := &usageCalls{}
	h := testHost()
	h.usageNow = func() time.Time { return usageAsOf }
	h.usageQuery = func(_ context.Context, start, end time.Time) ([]spend.ServedRow, error) {
		calls.n++
		calls.start, calls.end = start, end
		return rows, err
	}
	return h, calls
}

// TestUsagePrintsAliasBlocksThenModels pins the plain report: the slot alias
// block leads the alias blocks, the model table follows them, and the window
// the seam was asked for is (as_of - since, as_of] with as_of the seam's
// clock. It matters because this is the one view of what each alias served.
func TestUsagePrintsAliasBlocksThenModels(t *testing.T) {
	h, calls := usageHost(t, usageRegistry, usageRows(), nil)
	out, errOut, err := execWTModel(t, h, "usage", "--since", "6h")
	if err != nil || errOut != "" {
		t.Fatalf("usage = %v, stderr %q, want a clean run", err, errOut)
	}
	slot := strings.Index(out, "alias/claude-sonnet")
	other := strings.Index(out, "alias/open-flash")
	models := strings.Index(out, "MODEL ")
	if slot < 0 || other < 0 || models < 0 || !(slot < other && other < models) {
		t.Errorf("want the slot alias block, then the other blocks, then the model table (positions %d %d %d):\n%s", slot, other, models, out)
	}
	if !strings.Contains(out, "since 6h") {
		t.Errorf("the alias headers do not name the 6h window:\n%s", out)
	}
	if calls.n != 1 || !calls.end.Equal(usageAsOf) || !calls.start.Equal(usageAsOf.Add(-6*time.Hour)) {
		t.Errorf("seam called %d times for (%v, %v], want once for (%v, %v]", calls.n, calls.start, calls.end, usageAsOf.Add(-6*time.Hour), usageAsOf)
	}
	if strings.Contains(out, "SENTINEL") {
		t.Errorf("a secret reached the report:\n%s", out)
	}
}

// TestUsageDefaultsToOneHour pins the --since default: an hour, no flag.
func TestUsageDefaultsToOneHour(t *testing.T) {
	h, calls := usageHost(t, usageRegistry, nil, nil)
	if _, _, err := execWTModel(t, h, "usage"); err != nil {
		t.Fatal(err)
	}
	if !calls.start.Equal(usageAsOf.Add(-time.Hour)) {
		t.Errorf("window starts %v, want one hour before %v", calls.start, usageAsOf)
	}
}

// TestUsageUnavailableStillPrintsChainsAndExits1 pins the unreadable-usage
// path: the chains print first with no counts, one stderr line says why and
// the exit is 1; under --json the document is the fixture's and the stderr
// line is dropped (style guide J1). Not configured prints the query's own
// error, which names the file it read and the fix (M6): the proxy pair
// (`wt-model litellm set`) is not where the database is looked up, so
// pointing there would change nothing.
func TestUsageUnavailableStillPrintsChainsAndExits1(t *testing.T) {
	cause := fmt.Errorf("%w: psql exited 2", spend.ErrQuery)
	h, _ := usageHost(t, usageRegistry, nil, cause)
	out, errOut, err := execWTModel(t, h, "usage")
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

	h, _ = usageHost(t, usageRegistry, nil,
		fmt.Errorf("%w: %s", litellm.ErrNoDatabase, "/Users/user_name/.config/litellm/config.yaml does not exist (set WT_LITELLM_DATABASE_URL)"))
	out, _, err = execWTModel(t, h, "usage")
	want := "usage not configured: no LiteLLM database configured: /Users/user_name/.config/litellm/config.yaml does not exist (set WT_LITELLM_DATABASE_URL)"
	if err == nil || err.Error() != want || exitcode.Of(err) != 1 || exitcode.IsQuiet(err) {
		t.Errorf("not-configured error = %v (code %d), want %q with exit 1", err, exitcode.Of(err), want)
	}
	if !strings.Contains(out, "alias/claude-sonnet") {
		t.Errorf("not configured should still print the chains:\n%s", out)
	}

	h, _ = usageHost(t, usageRegistry, nil, cause)
	out, errOut, err = execWTModel(t, h, "usage", "--json")
	if exitcode.Of(err) != 1 || !exitcode.IsQuiet(err) || errOut != "" {
		t.Errorf("--json: err = %v (code %d, quiet %v), stderr %q, want a quiet exit 1", err, exitcode.Of(err), exitcode.IsQuiet(err), errOut)
	}
	if want := mustRead(t, "../../../docs/contracts/usage-report.unavailable.sample.json"); out != want {
		t.Errorf("--json document differs from usage-report.unavailable.sample.json:\n%s", out)
	}
}

// TestUsageNotConfiguredJSONExitsQuietly pins --json with no database named:
// the document is printed (status not_configured, no usage_reason, since the
// error text names host paths, the chains still listed, models []) and the
// exit is a quiet 1, so the stderr line never mixes into a parser's input
// (style guide J1).
func TestUsageNotConfiguredJSONExitsQuietly(t *testing.T) {
	h, _ := usageHost(t, usageRegistry, nil,
		fmt.Errorf("%w: %s", litellm.ErrNoDatabase, "/Users/user_name/.config/litellm/config.yaml does not exist (set WT_LITELLM_DATABASE_URL)"))
	out, errOut, err := execWTModel(t, h, "usage", "--json")
	if exitcode.Of(err) != 1 || !exitcode.IsQuiet(err) || errOut != "" {
		t.Errorf("err = %v (code %d, quiet %v), stderr %q, want a quiet exit 1", err, exitcode.Of(err), exitcode.IsQuiet(err), errOut)
	}
	var rep modelapi.UsageReport
	if e := json.Unmarshal([]byte(out), &rep); e != nil {
		t.Fatalf("stdout is not one document: %v\n%s", e, out)
	}
	if rep.UsageStatus != modelapi.UsageNotConfigured || rep.UsageReason != "" || len(rep.Aliases) == 0 || rep.Models == nil || len(rep.Models) != 0 {
		t.Errorf("document = %+v, want not_configured, no reason, the chains and models []", rep)
	}
	if strings.Contains(out, "user_name") || strings.Contains(out, "usage_reason") {
		t.Errorf("the host path reached the document:\n%s", out)
	}
}

// TestUsageBadSinceNeverQueries pins that a bad --since is refused with
// ParseSince's own wording before the registry is read or anything queried:
// the review-focus inputs (zero, negative, too short, too long, fractional
// days, junk, empty) all stop there, or, for the empty one, read as the
// default.
func TestUsageBadSinceNeverQueries(t *testing.T) {
	for _, c := range []struct{ since, want string }{
		{"0", `--since "0" is outside 1m to 90d`},
		{"-1h", `--since "-1h" is outside 1m to 90d`},
		{"30s", `--since "30s" is outside 1m to 90d`},
		{"91d", `--since "91d" is outside 1m to 90d`},
		{"1.5d", `--since "1.5d" is not a duration (use 90m, 6h or 2d)`},
		{"abc", `--since "abc" is not a duration (use 90m, 6h or 2d)`},
	} {
		h, calls := usageHost(t, usageRegistry, usageRows(), nil)
		out, _, err := execWTModel(t, h, "usage", "--since", c.since)
		if err == nil || err.Error() != c.want || exitcode.Of(err) != 1 {
			t.Errorf("--since %q: err = %v, want %q with exit 1", c.since, err, c.want)
		}
		if calls.n != 0 || out != "" {
			t.Errorf("--since %q: queried %d times and printed %q, want neither", c.since, calls.n, out)
		}
	}
	h, calls := usageHost(t, usageRegistry, nil, nil)
	if _, _, err := execWTModel(t, h, "usage", "--since", ""); err != nil || calls.n != 1 {
		t.Errorf("--since \"\": err = %v, %d queries, want the default window", err, calls.n)
	}
}

// TestUsageHostileIdsAreEscaped pins that a model group holding an escape
// and a right-to-left override reaches the terminal spelled out: the host
// path never passes through the session client's clean(), so the renderer is
// the only guard. Without it a logged model name could rewrite the screen.
func TestUsageHostileIdsAreEscaped(t *testing.T) {
	rows := []spend.ServedRow{{ModelGroup: "alias/x\x1b[2J\u202eevil", Model: "m\x1b]0;t\a", Requests: 3,
		LastSeen: usageAsOf.Add(-time.Minute)}}
	h, _ := usageHost(t, usageRegistry, rows, nil)
	out, _, err := execWTModel(t, h, "usage")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"\x1b", "\u202e", "\a"} {
		if strings.Contains(out, bad) {
			t.Errorf("stdout holds %q raw:\n%q", bad, out)
		}
	}
	if !strings.Contains(out, `\x1b`) || !strings.Contains(out, `\u202e`) {
		t.Errorf("stdout should spell the characters out:\n%s", out)
	}
}

// TestUsageEmptyWindowExitsZero pins an answered, empty window: status ok,
// the chains print, the model table is replaced by one line, models is []
// under --json and the exit is 0. A zero-request alias must not divide by
// zero.
func TestUsageEmptyWindowExitsZero(t *testing.T) {
	h, _ := usageHost(t, usageRegistry, []spend.ServedRow{}, nil)
	out, errOut, err := execWTModel(t, h, "usage")
	if err != nil || errOut != "" {
		t.Fatalf("err = %v, stderr %q, want exit 0", err, errOut)
	}
	if !strings.Contains(out, "alias/claude-sonnet") || !strings.Contains(out, "no requests in the last 1h") {
		t.Errorf("want the chains and the empty-window line:\n%s", out)
	}
	h, _ = usageHost(t, usageRegistry, nil, nil)
	out, _, err = execWTModel(t, h, "usage", "--json")
	if err != nil || !strings.Contains(out, `"usage_status": "ok"`) || !strings.Contains(out, `"models": []`) {
		t.Errorf("--json of an empty window: err = %v\n%s", err, out)
	}
}

// TestUsageNeedsNoRunningServer pins that the command reads the registry and
// the spend log directly: no serve runs, no model-server pair or token file
// exists, and it still reports.
func TestUsageNeedsNoRunningServer(t *testing.T) {
	h, _ := usageHost(t, usageRegistry, usageRows(), nil)
	t.Setenv("WT_MODEL_URL", "")
	t.Setenv("WT_MODEL_MODE", "")
	var out bytes.Buffer
	cmd := rootCmdWith(fakeDeps, h)
	asWTModel(t)
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"usage"})
	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "alias/open-flash") {
		t.Errorf("no report:\n%s", out.String())
	}
}

// TestUsageHelpNamesTheContract pins the flag help and the exit codes in
// Long: --json names the fixture, --since its forms, and the exit paragraph
// says what 1 means (style guide C2, C3).
func TestUsageHelpNamesTheContract(t *testing.T) {
	c, _, err := rootCmdWith(fakeDeps, testHost()).Find([]string{"usage"})
	if err != nil || c.Name() != "usage" {
		t.Fatalf("usage not found: %v", err)
	}
	if c.Short != "Show usage by alias and served model" {
		t.Errorf("Short = %q", c.Short)
	}
	if f := c.Flags().Lookup("json"); f == nil || f.Usage != "print one JSON document (docs/contracts/usage-report.sample.json)" {
		t.Errorf("--json help = %v", f)
	}
	if f := c.Flags().Lookup("since"); f == nil || f.DefValue != "1h" {
		t.Errorf("--since = %v, want a 1h default", f)
	}
	for _, want := range []string{"Exit 0", "exit 1", "serve"} {
		if !strings.Contains(strings.ToLower(c.Long), strings.ToLower(want)) {
			t.Errorf("Long does not mention %q:\n%s", want, c.Long)
		}
	}
}
