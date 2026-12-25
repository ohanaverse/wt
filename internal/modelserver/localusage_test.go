package modelserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/localmodels"
	"github.com/ohanaverse/wt/internal/modelapi"
	"github.com/ohanaverse/wt/internal/spend"
)

// hiddenNames are substrings that only a model or alias a local-only token may
// not use would put into an answer.
var hiddenNames = []string{"openrouter", "kimi", "cloud", "claude", "alias/x", "alias/d", "omlx/gone"}

// wantNoHiddenName fails for an answer that names a hidden model.
func wantNoHiddenName(t *testing.T, body []byte) {
	t.Helper()
	for _, n := range hiddenNames {
		if strings.Contains(string(body), n) {
			t.Errorf("the answer contains %q: %s", n, body)
		}
	}
}

// TestLocalSpend pins that a local-only token's spend is summed from the rows
// of allowed groups served by allowed models, with no unattributed count. The
// spend log's per-group totals would include what a stale route or a fallback
// sent to a cloud model under a local name, so they are read only for an
// unrestricted token. A failed read gets a fixed message, since the database's
// own text may quote a model name.
func TestLocalSpend(t *testing.T) {
	row := func(group, served string, n int64) spend.ServedRow {
		return spend.ServedRow{ModelGroup: group, Model: served, Requests: n, PromptTokens: 10 * n, CompletionTokens: 100 * n, Spend: float64(n)}
	}
	var fail error
	spendReads := 0
	_, ts, _ := localControlServer(t, func(d *Deps) {
		d.Spend = func(context.Context, time.Time, time.Time) (spend.Result, error) {
			spendReads++
			return spend.Result{Unattributed: 7, Rows: []modelapi.SpendRow{{Model: "alias/two", Requests: 103, Spend: 100}, {Model: "openrouter/c", Requests: 1}}}, fail
		}
		d.Served = func(context.Context, time.Time, time.Time) ([]spend.ServedRow, error) {
			// Ordered by group, then served model, as the query answers.
			return []spend.ServedRow{
				row("", "openai/a", 1000),
				row("alias/two", "", 1),
				row("alias/two", "openai/a", 2),
				row("alias/two", "openrouter/vendor/kimi-k2", 2000), // stale cloud row
				row("alias/x", "openai/a", 3000),
				row("omlx/a", "anthropic/claude-sonnet-5-5", 4000), // fallback
				row("omlx/a", "openai/a", 4),
				row("omlx/found", "openai/found", 8),
				row("openrouter/c", "openrouter/vendor/kimi-k2", 5000),
			}, fail
		}
	})
	const path = "/control/v1/spend?start=2026-11-15T00:00:00Z&end=2026-11-15T10:00:00Z"
	var all, local modelapi.SpendReport
	getAs(t, ts, path, everyoneToken, &all)
	if spendReads != 1 || len(all.Rows) != 2 || all.Rows[0].Spend != 100 || all.Unattributed != 7 {
		t.Errorf("unrestricted = %+v after %d reads, want the spend log's own totals", all, spendReads)
	}
	body := getAs(t, ts, path, localAuth, &local)
	sum := func(m string, n int64) modelapi.SpendRow {
		return modelapi.SpendRow{Model: m, Requests: n, PromptTokens: 10 * n, CompletionTokens: 100 * n, Spend: float64(n)}
	}
	want := []modelapi.SpendRow{sum("alias/two", 3), sum("omlx/a", 4), sum("omlx/found", 8)}
	if !slices.Equal(local.Rows, want) || local.Unattributed != 0 || spendReads != 1 {
		t.Errorf("local-only = %+v after %d reads of Spend, want %+v", local, spendReads, want)
	}
	wantNoHiddenName(t, []byte(body))

	fail = errors.New(`relation for openrouter/vendor/kimi-k2 is broken`)
	st, b := callAuth(t, ts, "GET", path, "", localAuth)
	wantAPIError(t, st, b, http.StatusServiceUnavailable, modelapi.CodeSpendUnavailable)
	wantNoHiddenName(t, b)
	if _, b := callAuth(t, ts, "GET", path, "", everyoneToken); !strings.Contains(string(b), "kimi") {
		t.Errorf("unrestricted error = %s, want the database's reason", b)
	}

	_, ts, _ = localControlServer(t, func(d *Deps) { d.Served = nil })
	st, b = callAuth(t, ts, "GET", path, "", localAuth)
	wantAPIError(t, st, b, http.StatusServiceUnavailable, modelapi.CodeSpendNotConfigured)
}

// TestLocalUsage pins that a local-only token's usage report is built from
// allowed aliases, models and rows alone: a cloud model a stale route or a
// fallback served under a local alias must appear in no target, model row,
// via list or count, and a database error must not be quoted.
func TestLocalUsage(t *testing.T) {
	seen := time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	row := func(group, served string, n int64) spend.ServedRow {
		return spend.ServedRow{ModelGroup: group, Model: served, Requests: n, PromptTokens: 10 * n, CompletionTokens: 100 * n, Spend: float64(n), LastSeen: seen}
	}
	var fail error
	probes := 0
	_, ts, _ := localControlServer(t, func(d *Deps) {
		inv := d.Inventory
		d.Inventory = func(c *config.Config) localmodels.Snapshot { probes++; return inv(c) }
		d.Served = func(context.Context, time.Time, time.Time) ([]spend.ServedRow, error) {
			return []spend.ServedRow{
				row("alias/two", "openai/a", 1),
				row("alias/two", "", 2),
				row("alias/two", "openrouter/vendor/kimi-k2", 100), // stale cloud row
				row("alias/two", "ollama_chat/big:cloud", 200),
				row("omlx/found", "openai/found", 4),
				row("omlx/a", "anthropic/claude-sonnet-5-5", 300), // fallback
				row("alias/x", "openai/a", 400),
				row("openrouter/c", "openrouter/vendor/kimi-k2", 500),
				row("", "openai/a", 600),
			}, fail
		}
	})
	const path = "/control/v1/usage?since=3600"
	var all, local modelapi.UsageReport
	allBody := getAs(t, ts, path, everyoneToken, &all)
	if probes != 0 || !strings.Contains(allBody, "kimi") || !strings.Contains(allBody, "alias/x") {
		t.Fatalf("probes %d; the unrestricted report must be unfiltered and unprobed: %s", probes, allBody)
	}
	body := getAs(t, ts, path, localAuth, &local)
	wantNoHiddenName(t, []byte(body))
	if probes != 1 {
		t.Errorf("probes = %d, want one per local-only report", probes)
	}
	var ids, targets []string
	for _, a := range local.Aliases {
		ids = append(ids, a.ID)
		if a.ID != "alias/two" {
			continue
		}
		if a.Requests != 3 {
			t.Errorf("alias/two counts %d requests, want the 3 local ones", a.Requests)
		}
		for _, tg := range a.Targets {
			targets = append(targets, fmt.Sprintf("%s %s %d %d %d %g", tg.ID, tg.Served, tg.Requests, tg.PromptTokens, tg.CompletionTokens, tg.Spend))
		}
	}
	if want := []string{"alias/m", "alias/two"}; !slices.Equal(ids, want) {
		t.Errorf("aliases = %q, want %q", ids, want)
	}
	if want := []string{"omlx/a openai/a 1 10 100 1", "omlx/b openai/b 0 0 0 0", " (none) 2 20 200 2"}; !slices.Equal(targets, want) {
		t.Errorf("alias/two targets = %q, want %q", targets, want)
	}
	var tokens, cost float64
	for _, m := range local.Models {
		tokens += float64(m.PromptTokens + m.CompletionTokens)
		cost += m.Spend
	}
	if tokens != 770 || cost != 7 {
		t.Errorf("models total %g tokens and %g spend, want 770 and 7", tokens, cost)
	}
	got := map[string]string{}
	for _, m := range local.Models {
		got[m.Model] = fmt.Sprintf("%d %s %s", m.Requests, m.ID, strings.Join(m.Via, ","))
	}
	want := map[string]string{"openai/found": "4  omlx/found", "(none)": "2  alias/two", "openai/a": "1 omlx/a alias/two"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("models = %v, want %v", got, want)
	}

	fail = errors.New(`relation for openrouter/vendor/kimi-k2 is broken`)
	body = getAs(t, ts, path, localAuth, &local)
	wantNoHiddenName(t, []byte(body))
	if local.UsageStatus != modelapi.UsageUnavailable || local.UsageReason != msgLocalSpendLog || len(local.Models) != 0 {
		t.Errorf("status %q reason %q models %v", local.UsageStatus, local.UsageReason, local.Models)
	}
	var raw json.RawMessage
	if b := getAs(t, ts, path, everyoneToken, &raw); !strings.Contains(b, "kimi") {
		t.Errorf("unrestricted report = %s, want the database's reason", b)
	}
}
