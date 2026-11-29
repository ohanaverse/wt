package modelserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/litellm"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/spend"
)

// servedFunc is the shape of Deps.Served.
type servedFunc = func(context.Context, time.Time, time.Time) ([]spend.ServedRow, error)

// usageCfg is a registry whose aliases exercise every key of the usage report:
// a slot alias with a subscription target, a duplicate route string, a
// redirect alias and a chain with a target that has no traffic.
func usageCfg() *config.Config {
	return &config.Config{
		Providers: []config.Provider{
			{ID: "claude-subscription", Location: config.LocationCloud},
			{ID: "openrouter", Location: config.LocationCloud},
			{ID: "omlx", Location: config.LocationLocal},
			{ID: "mtplx", Location: config.LocationLocal},
		},
		Models: []config.Model{
			{ID: "claude-sonnet-5-5", ProviderID: "claude-subscription", ModelName: "claude-sonnet-5-5"},
			{ID: "openrouter/m", ProviderID: "openrouter", ModelName: "m"},
			{ID: "omlx/a", ProviderID: "omlx", ModelName: "x"},
			{ID: "mtplx/b", ProviderID: "mtplx", ModelName: "x"},
		},
		Aliases: []config.Alias{
			{ID: "alias/claude-sonnet", Targets: []config.AliasTarget{
				{Model: "claude-sonnet-5-5", Order: 1}, {Model: "omlx/a", Order: 2},
			}},
			{ID: "alias/dup", Targets: []config.AliasTarget{
				{Model: "omlx/a", Order: 1}, {Model: "mtplx/b", Order: 2},
			}},
			{ID: "alias/review", Targets: []config.AliasTarget{{Model: "openrouter/m", Order: 1}}},
			{ID: "alias/old", RedirectTo: "alias/review"},
		},
	}
}

// usageRows touch every alias and leave one row outside any chain and one with
// no model group.
func usageRows() []spend.ServedRow {
	seen := time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	return []spend.ServedRow{
		{ModelGroup: "alias/claude-sonnet", Model: "anthropic/claude-sonnet-5-5", Requests: 21, Errors: 2, PromptTokens: 100, CompletionTokens: 20, LastSeen: seen},
		{ModelGroup: "alias/dup", Model: "openai/x", Requests: 4, PromptTokens: 7, CompletionTokens: 3, LastSeen: seen},
		{ModelGroup: "alias/review", Model: "openrouter/m", Requests: 6, Spend: 0.5, LastSeen: seen},
		{ModelGroup: "alias/review", Model: "openrouter/gone", Requests: 2, Errors: 1, LastSeen: seen},
		{ModelGroup: "alias/old", Model: "openrouter/m", Requests: 3, LastSeen: seen},
		{ModelGroup: "", Model: "", Requests: 1, Errors: 1, LastSeen: seen},
	}
}

// usageTS is a test server over usageCfg whose Served seam is served (nil
// leaves the seam unset).
func usageTS(t *testing.T, served servedFunc) *httptest.Server {
	t.Helper()
	cfg := usageCfg()
	_, ts := newSupportTS(t, func(d *Deps) {
		d.Config = func() *config.Config { return cfg }
		d.Served = served
	})
	return ts
}

// TestUsageReturnsChainsAndRows pins the window the handler asks for (the
// server's own clock: (now - since, now]) and that the body is the usage
// report built from the registry and the rows, because the client never sends
// a time and must read the same window the server judged.
func TestUsageReturnsChainsAndRows(t *testing.T) {
	var gotStart, gotEnd time.Time
	ts := usageTS(t, func(_ context.Context, s, e time.Time) ([]spend.ServedRow, error) {
		gotStart, gotEnd = s, e
		return usageRows(), nil
	})
	st, b := call(t, ts, "GET", "/control/v1/usage?since=21600", "")
	if st != 200 {
		t.Fatalf("status %d: %s", st, b)
	}
	if !gotEnd.Equal(testNow) || !gotStart.Equal(testNow.Add(-6*time.Hour)) {
		t.Errorf("window = (%v, %v], want (%v, %v]", gotStart, gotEnd, testNow.Add(-6*time.Hour), testNow)
	}
	var rep modelapi.UsageReport
	if err := json.Unmarshal(b, &rep); err != nil {
		t.Fatal(err)
	}
	if rep.UsageStatus != modelapi.UsageStatusOK || rep.AsOf != "2026-11-15T10:00:00Z" || rep.SinceSeconds != 21600 || rep.Version != modelapi.UsageVersion {
		t.Errorf("header = %+v", rep)
	}
	if len(rep.Aliases) == 0 || rep.Aliases[0].ID != "alias/claude-sonnet" || !rep.Aliases[0].Slot || rep.Aliases[0].Requests != 21 {
		t.Errorf("aliases = %+v, want the slot alias first with 21 requests", rep.Aliases)
	}
	var found bool
	for _, m := range rep.Models {
		if m.Model == "anthropic/claude-sonnet-5-5" && m.ID == "claude-sonnet-5-5" && m.Requests == 21 {
			found = true
		}
	}
	if !found {
		t.Errorf("models = %+v, want the sonnet row", rep.Models)
	}
}

// TestUsageSinceIsValidated pins that since is required, whole seconds and
// within [1 minute, 90 days]: anything else is a 400 bad_request naming the
// range, and the database is never read for it.
func TestUsageSinceIsValidated(t *testing.T) {
	calls := 0
	ts := usageTS(t, func(context.Context, time.Time, time.Time) ([]spend.ServedRow, error) {
		calls++
		return nil, nil
	})
	for _, q := range []string{"", "?since=", "?since=abc", "?since=59", "?since=7776001", "?since=-5", "?since=1.5", "?since=1h"} {
		st, b := call(t, ts, "GET", "/control/v1/usage"+q, "")
		e := wantAPIError(t, st, b, http.StatusBadRequest, modelapi.CodeBadRequest)
		if !strings.Contains(e.Error.Message, "60") || !strings.Contains(e.Error.Message, "7776000") {
			t.Errorf("usage%s: message %q does not name the allowed range", q, e.Error.Message)
		}
	}
	if calls != 0 {
		t.Errorf("the database was read %d times for a bad since", calls)
	}
	for _, q := range []string{"?since=60", "?since=7776000"} {
		if st, b := call(t, ts, "GET", "/control/v1/usage"+q, ""); st != 200 {
			t.Errorf("usage%s: status %d: %s", q, st, b)
		}
	}
}

// TestUsageDatabaseStates pins that the database's state is the report's
// usage_status, never an HTTP error: a database nothing names is
// not_configured, any other failure unavailable with a reason, and both still
// carry the alias chains.
func TestUsageDatabaseStates(t *testing.T) {
	cases := []struct {
		name   string
		served servedFunc
		status string
		reason bool
	}{
		{"no database", func(context.Context, time.Time, time.Time) ([]spend.ServedRow, error) {
			return nil, fmt.Errorf("%w: reason", litellm.ErrNoDatabase)
		}, modelapi.UsageNotConfigured, false},
		{"no connection string", func(context.Context, time.Time, time.Time) ([]spend.ServedRow, error) {
			return nil, spend.ErrNoConnectionString
		}, modelapi.UsageNotConfigured, false},
		{"unreachable", func(context.Context, time.Time, time.Time) ([]spend.ServedRow, error) {
			return nil, errors.New("psql could not connect")
		}, modelapi.UsageUnavailable, true},
		{"no seam", nil, modelapi.UsageNotConfigured, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ts := usageTS(t, c.served)
			st, b := call(t, ts, "GET", "/control/v1/usage?since=3600", "")
			if st != 200 {
				t.Fatalf("status %d: %s", st, b)
			}
			var rep modelapi.UsageReport
			if err := json.Unmarshal(b, &rep); err != nil {
				t.Fatal(err)
			}
			if rep.UsageStatus != c.status || (rep.UsageReason != "") != c.reason {
				t.Errorf("status %q reason %q, want %q (reason %v)", rep.UsageStatus, rep.UsageReason, c.status, c.reason)
			}
			if len(rep.Aliases) == 0 || rep.Models == nil || len(rep.Models) != 0 {
				t.Errorf("aliases %d models %v, want the chains and an empty models list", len(rep.Aliases), rep.Models)
			}
		})
	}
}

// TestUsageQueryTimeoutAnswersUnavailable pins the bound on the spend query:
// a database that hangs past connect is answered within Deps.UsageTimeout as
// a 200 with usage_status unavailable, a reason naming the bound, and the
// chains, because the client's own per-call timeout (and spend's psql
// deadline) is 10 s and must not fire first: a client that times out reports
// a connection error and never sees the chains. The default bound is under
// the client's.
func TestUsageQueryTimeoutAnswersUnavailable(t *testing.T) {
	if defaultUsageTimeout >= 10*time.Second {
		t.Errorf("defaultUsageTimeout = %s, want it under the client's 10 s per-call timeout", defaultUsageTimeout)
	}
	cfg := usageCfg()
	_, ts := newSupportTS(t, func(d *Deps) {
		d.Config = func() *config.Config { return cfg }
		d.UsageTimeout = 50 * time.Millisecond
		d.Served = func(ctx context.Context, _, _ time.Time) ([]spend.ServedRow, error) {
			<-ctx.Done()
			return nil, fmt.Errorf("%w: cancelled before psql answered", spend.ErrQuery)
		}
	})
	began := time.Now()
	st, b := call(t, ts, "GET", "/control/v1/usage?since=3600", "")
	if st != 200 {
		t.Fatalf("status %d: %s", st, b)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("answered after %s, want about the 50ms bound", took)
	}
	var rep modelapi.UsageReport
	if err := json.Unmarshal(b, &rep); err != nil {
		t.Fatal(err)
	}
	if rep.UsageStatus != modelapi.UsageUnavailable || rep.UsageReason != "cannot reach the LiteLLM database: no answer within 50ms" {
		t.Errorf("status %q reason %q, want unavailable naming the bound", rep.UsageStatus, rep.UsageReason)
	}
	if len(rep.Aliases) == 0 || rep.Models == nil || len(rep.Models) != 0 {
		t.Errorf("aliases %d models %v, want the chains and an empty models list", len(rep.Aliases), rep.Models)
	}
}

// TestUsageJSONMatchesFixture pins the keys the server marshals across a
// registry and rows that exercise every optional key against the usage member
// of docs/contracts/model-api.sample.json: neither a key the fixture misses
// nor one it documents but the server never sends, and no key marshals null.
func TestUsageJSONMatchesFixture(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/contracts/model-api.sample.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx struct {
		Usage json.RawMessage `json:"usage"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	want := usageKeys(t, fx.Usage)

	ts := usageTS(t, func(context.Context, time.Time, time.Time) ([]spend.ServedRow, error) { return usageRows(), nil })
	st, b := call(t, ts, "GET", "/control/v1/usage?since=3600", "")
	if st != 200 {
		t.Fatalf("status %d: %s", st, b)
	}
	have := usageKeys(t, b)
	for k := range want {
		if !have[k] {
			t.Errorf("the fixture documents key %q the server never marshals", k)
		}
	}
	for k := range have {
		if !want[k] {
			t.Errorf("the server marshals key %q the fixture does not document", k)
		}
	}
}

// usageKeys is the union of the keys of a usage document, its aliases, their
// targets and its models, each tagged by the object it sits in; a null value
// fails the test.
func usageKeys(t *testing.T, doc []byte) map[string]bool {
	t.Helper()
	keys := map[string]bool{}
	add := func(scope string, obj map[string]json.RawMessage) {
		for k, v := range obj {
			keys[scope+"."+k] = true
			if string(v) == "null" {
				t.Errorf("%s key %q marshalled as null", scope, k)
			}
		}
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(doc, &top); err != nil {
		t.Fatal(err)
	}
	add("report", top)
	var aliases []map[string]json.RawMessage
	if err := json.Unmarshal(top["aliases"], &aliases); err != nil {
		t.Fatal(err)
	}
	for _, a := range aliases {
		add("alias", a)
		var targets []map[string]json.RawMessage
		if err := json.Unmarshal(a["targets"], &targets); err != nil {
			t.Fatal(err)
		}
		for _, tg := range targets {
			add("target", tg)
		}
	}
	var models []map[string]json.RawMessage
	if err := json.Unmarshal(top["models"], &models); err != nil {
		t.Fatal(err)
	}
	for _, m := range models {
		add("model", m)
	}
	return keys
}
