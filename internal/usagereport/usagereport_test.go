package usagereport

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/litellm"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/spend"
)

// asOf is the report time of every test (2026-11-28, illustrative).
var asOf = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

// fixtureCfg is the registry the tests join against. The aliases are in a
// registry order that puts the slot alias third, so the slot-first rule shows.
func fixtureCfg() *config.Config {
	return &config.Config{
		Providers: []config.Provider{
			{ID: "claude-subscription", Location: config.LocationCloud},
			{ID: "ollama", Location: config.LocationLocal},
			{ID: "openrouter", Location: config.LocationCloud},
			{ID: "omlx", Location: config.LocationLocal},
			{ID: "mtplx", Location: config.LocationLocal},
		},
		Models: []config.Model{
			{ID: "claude-sonnet-5-5", ProviderID: "claude-subscription", ModelName: "claude-sonnet-5-5"},
			{ID: "ollama/glm-5.3-flash:cloud", ProviderID: "ollama", ModelName: "glm-5.3-flash:cloud", Location: config.LocationCloud},
			{ID: "ollama/mimo-v2.6-flash:cloud", ProviderID: "ollama", ModelName: "mimo-v2.6-flash:cloud", Location: config.LocationCloud},
			{ID: "ollama/inkling-2-small:cloud", ProviderID: "ollama", ModelName: "inkling-2-small:cloud", Location: config.LocationCloud},
			{ID: "openrouter/qwen--qwen3.8-flash", ProviderID: "openrouter", ModelName: "qwen/qwen3.8-flash"},
			{ID: "omlx/a", ProviderID: "omlx", ModelName: "x"},
			{ID: "mtplx/b", ProviderID: "mtplx", ModelName: "x"},
		},
		Aliases: []config.Alias{
			{ID: "alias/open-flash", Targets: []config.AliasTarget{
				{Model: "ollama/glm-5.3-flash:cloud", Order: 1},
				{Model: "ollama/mimo-v2.6-flash:cloud", Order: 1},
			}},
			{ID: "alias/dup", Targets: []config.AliasTarget{
				{Model: "omlx/a", Order: 1},
				{Model: "mtplx/b", Order: 1},
			}},
			{ID: "alias/claude-sonnet", Targets: []config.AliasTarget{
				{Model: "ollama/glm-5.3-flash:cloud", Order: 2},
				{Model: "claude-sonnet-5-5", Order: 1},
			}},
			{ID: "alias/old", RedirectTo: "alias/open-flash"},
		},
	}
}

// row builds one served row with requests and errors; the tokens and spend
// stay zero unless a test sets them.
func row(group, model string, req, errs int64) spend.ServedRow {
	return spend.ServedRow{ModelGroup: group, Model: model, Requests: req, Errors: errs,
		LastSeen: time.Date(2026, 11, 28, 11, 0, 0, 0, time.UTC)}
}

// liveRows are the dated live examples (2026-11-28, 24 h, illustrative).
func liveRows() []spend.ServedRow {
	sonnet := row("alias/claude-sonnet", "anthropic/claude-sonnet-5-5", 2332, 2)
	sonnet.PromptTokens, sonnet.CompletionTokens, sonnet.Spend = 554020928, 1694901, 104.38
	// A non-UTC zone: the report must still say UTC.
	sonnet.LastSeen = time.Date(2026, 11, 28, 1, 52, 10, 0, time.FixedZone("HST", -10*3600))
	return []spend.ServedRow{
		sonnet,
		row("alias/open-flash", "ollama_chat/mimo-v2.6-flash:cloud", 218, 0),
		row("alias/open-flash", "ollama_chat/glm-5.3-flash:cloud", 23, 0),
		row("ollama/inkling-2-small:cloud", "ollama_chat/inkling-2-small:cloud", 380, 0),
		row("openrouter/qwen--qwen3.8-flash", "openrouter/qwen/qwen3.8-flash", 33, 0),
	}
}

func build(cfg *config.Config, rows []spend.ServedRow) modelapi.UsageReport {
	return Build(Input{Cfg: cfg, AsOf: asOf, Since: 24 * time.Hour, Rows: rows})
}

func aliasIDs(r modelapi.UsageReport) []string {
	var ids []string
	for _, a := range r.Aliases {
		ids = append(ids, a.ID)
	}
	return ids
}

func findAlias(t *testing.T, r modelapi.UsageReport, id string) modelapi.UsageAlias {
	t.Helper()
	for _, a := range r.Aliases {
		if a.ID == id {
			return a
		}
	}
	t.Fatalf("no alias block %s in %v", id, aliasIDs(r))
	return modelapi.UsageAlias{}
}

func findModel(t *testing.T, r modelapi.UsageReport, model string) modelapi.UsageModel {
	t.Helper()
	for _, m := range r.Models {
		if m.Model == model {
			return m
		}
	}
	t.Fatalf("no model row %s in %+v", model, r.Models)
	return modelapi.UsageModel{}
}

// extras returns an alias block's rows outside the chain.
func extras(a modelapi.UsageAlias) []modelapi.UsageTarget {
	var out []modelapi.UsageTarget
	for _, tg := range a.Targets {
		if !tg.InChain {
			out = append(out, tg)
		}
	}
	return out
}

// TestSlotAliasesComeFirstAndChainsAreWhole: the slot aliases lead the report
// whatever their registry position, the rest keep registry order, a redirect
// with no traffic is left out, and a chain lists every target in its order,
// the unserved one included with no stats, so the user sees the whole chain
// and not only what happened to carry traffic.
func TestSlotAliasesComeFirstAndChainsAreWhole(t *testing.T) {
	r := build(fixtureCfg(), liveRows())
	if got, want := aliasIDs(r), []string{"alias/claude-sonnet", "alias/open-flash", "alias/dup"}; !slices.Equal(got, want) {
		t.Fatalf("alias order = %v, want %v", got, want)
	}
	if !r.Aliases[0].Slot || r.Aliases[1].Slot || r.Aliases[2].Slot {
		t.Errorf("only alias/claude-sonnet is a slot alias: %+v", r.Aliases)
	}
	s := r.Aliases[0]
	if len(s.Targets) != 2 {
		t.Fatalf("sonnet targets = %+v, want 2", s.Targets)
	}
	first, second := s.Targets[0], s.Targets[1]
	if first.ID != "claude-sonnet-5-5" || first.Order != 1 || second.ID != "ollama/glm-5.3-flash:cloud" || second.Order != 2 {
		t.Errorf("chain order = %+v", s.Targets)
	}
	if second.Requests != 0 || second.LastSeen != "" || !second.InChain {
		t.Errorf("unserved second target = %+v, want in chain, 0 requests, no last seen", second)
	}
	if second.Served != "ollama_chat/glm-5.3-flash:cloud" || second.ProviderID != "ollama" || second.Location != "cloud" {
		t.Errorf("second target's route facts = %+v", second)
	}
	if r.Version != modelapi.UsageVersion || r.AsOf != "2026-11-28T12:00:00Z" || r.SinceSeconds != 86400 || r.UsageStatus != modelapi.UsageStatusOK {
		t.Errorf("header = %d %q %d %q", r.Version, r.AsOf, r.SinceSeconds, r.UsageStatus)
	}
}

// TestServedRowLandsOnItsTarget: a served row matches the target whose route
// string the proxy logged, so the subscription model gets its own counts and
// the alias total equals them; last seen is RFC 3339 UTC.
func TestServedRowLandsOnItsTarget(t *testing.T) {
	s := findAlias(t, build(fixtureCfg(), liveRows()), "alias/claude-sonnet")
	tg := s.Targets[0]
	if tg.Requests != 2332 || tg.Errors != 2 || tg.PromptTokens != 554020928 || tg.CompletionTokens != 1694901 || tg.Spend != 104.38 {
		t.Errorf("sonnet target stats = %+v", tg)
	}
	if !tg.Subscription || tg.Served != "anthropic/claude-sonnet-5-5" || tg.Location != "cloud" {
		t.Errorf("sonnet target = %+v, want subscription, served anthropic/claude-sonnet-5-5", tg)
	}
	if tg.LastSeen != "2026-11-28T11:52:10Z" {
		t.Errorf("last seen = %q, want 2026-11-28T11:52:10Z", tg.LastSeen)
	}
	if s.Requests != 2332 || s.Errors != 2 {
		t.Errorf("alias total = %d/%d, want 2332/2", s.Requests, s.Errors)
	}
	if len(extras(s)) != 0 {
		t.Errorf("unexpected extra rows: %+v", extras(s))
	}
}

// TestEqualOrderTargetsShareTraffic: two targets of equal order (LiteLLM
// splits requests between them) each get their own row's counts, in registry
// order, with the alias total their sum.
func TestEqualOrderTargetsShareTraffic(t *testing.T) {
	a := findAlias(t, build(fixtureCfg(), liveRows()), "alias/open-flash")
	if len(a.Targets) != 2 {
		t.Fatalf("targets = %+v", a.Targets)
	}
	glm, mimo := a.Targets[0], a.Targets[1]
	if glm.ID != "ollama/glm-5.3-flash:cloud" || mimo.ID != "ollama/mimo-v2.6-flash:cloud" {
		t.Errorf("equal-order targets not in registry order: %+v", a.Targets)
	}
	if glm.Order != 1 || mimo.Order != 1 || glm.Requests != 23 || mimo.Requests != 218 {
		t.Errorf("glm %+v mimo %+v", glm, mimo)
	}
	if glm.Subscription || mimo.Subscription || glm.Ambiguous || mimo.Ambiguous {
		t.Errorf("ollama targets wrongly flagged: %+v", a.Targets)
	}
	if a.Requests != 241 {
		t.Errorf("alias total = %d, want 241", a.Requests)
	}
}

// TestServedRowOutsideTheChainIsKept: traffic the chain does not explain (a
// target removed since, a failure with no served model) is an extra row
// after the chain, never dropped, never marked as a subscription, and counted
// in the alias total.
func TestServedRowOutsideTheChainIsKept(t *testing.T) {
	rows := append(liveRows(),
		row("alias/claude-sonnet", "ollama_chat/zzz:cloud", 3, 0),
		row("alias/claude-sonnet", "", 1, 1),
	)
	s := findAlias(t, build(fixtureCfg(), rows), "alias/claude-sonnet")
	ex := extras(s)
	if len(ex) != 2 || len(s.Targets) != 4 {
		t.Fatalf("targets = %+v, want 2 chain + 2 extra", s.Targets)
	}
	if s.Targets[2] != ex[0] || s.Targets[3] != ex[1] {
		t.Errorf("extra rows are not last: %+v", s.Targets)
	}
	zzz, none := ex[0], ex[1]
	if zzz.Served != "ollama_chat/zzz:cloud" || zzz.Order != 0 || zzz.ID != "" || zzz.Subscription || zzz.Requests != 3 {
		t.Errorf("zzz extra row = %+v", zzz)
	}
	if none.Served != "(none)" || none.Requests != 1 || none.Errors != 1 || none.ID != "" {
		t.Errorf("empty-model extra row = %+v", none)
	}
	if s.Requests != 2336 || s.Errors != 3 {
		t.Errorf("alias total = %d/%d, want 2336/3", s.Requests, s.Errors)
	}
}

// TestDuplicateRouteStringsAreAmbiguous: two targets that log the same route
// string (omlx and mtplx both serving "x" as openai/x) cannot be told apart,
// so neither gets the traffic: both are flagged and one extra ambiguous row
// carries it; the model table names no registry id for that string.
func TestDuplicateRouteStringsAreAmbiguous(t *testing.T) {
	r := build(fixtureCfg(), append(liveRows(), row("alias/dup", "openai/x", 4, 0)))
	d := findAlias(t, r, "alias/dup")
	if len(d.Targets) != 3 {
		t.Fatalf("targets = %+v, want 2 chain + 1 extra", d.Targets)
	}
	for _, tg := range d.Targets[:2] {
		if !tg.Ambiguous || !tg.InChain || tg.Requests != 0 || tg.Served != "openai/x" {
			t.Errorf("chain target = %+v, want ambiguous with 0 requests", tg)
		}
	}
	ex := d.Targets[2]
	if ex.InChain || !ex.Ambiguous || ex.Requests != 4 || ex.Subscription || ex.Served != "openai/x" || ex.Order != 0 {
		t.Errorf("ambiguous extra row = %+v", ex)
	}
	if d.Requests != 4 {
		t.Errorf("alias total = %d, want 4", d.Requests)
	}
	if m := findModel(t, r, "openai/x"); m.ID != "" || m.Requests != 4 {
		t.Errorf("openai/x model row = %+v, want no id (two registry models share it)", m)
	}
}

// TestRedirectBlockOnlyWithTraffic: a redirect alias left by a rename is
// noise until someone still uses it; then it gets its block, matched against
// the chain of the alias it redirects to.
func TestRedirectBlockOnlyWithTraffic(t *testing.T) {
	if slices.Contains(aliasIDs(build(fixtureCfg(), liveRows())), "alias/old") {
		t.Fatal("a redirect with no traffic has a block")
	}
	r := build(fixtureCfg(), append(liveRows(), row("alias/old", "ollama_chat/glm-5.3-flash:cloud", 2, 0)))
	old := findAlias(t, r, "alias/old")
	if old.RedirectTo != "alias/open-flash" || old.Requests != 2 || len(old.Targets) != 2 {
		t.Fatalf("redirect block = %+v", old)
	}
	if glm := old.Targets[0]; glm.ID != "ollama/glm-5.3-flash:cloud" || glm.Requests != 2 || !glm.InChain {
		t.Errorf("glm target = %+v, want 2 requests", glm)
	}
	if got := aliasIDs(r); got[len(got)-1] != "alias/old" {
		t.Errorf("redirect block not in registry order: %v", got)
	}
}

// TestUnconfiguredGroupOnlyInModels: traffic to a group the registry has no
// alias for (a deleted alias, a typo) has no block to land in, but stays
// visible in the model table under its raw group.
func TestUnconfiguredGroupOnlyInModels(t *testing.T) {
	r := build(fixtureCfg(), append(liveRows(), row("alias/sonnet-main", "anthropic/claude-sonnet-5-5", 6, 0)))
	if slices.Contains(aliasIDs(r), "alias/sonnet-main") {
		t.Fatal("an unconfigured group has a block")
	}
	m := findModel(t, r, "anthropic/claude-sonnet-5-5")
	if !slices.Equal(m.Via, []string{"alias/claude-sonnet", "alias/sonnet-main"}) || m.Requests != 2338 {
		t.Errorf("sonnet model row = %+v", m)
	}
	if !m.Subscription || m.ID != "claude-sonnet-5-5" {
		t.Errorf("sonnet model row id/subscription = %+v", m)
	}
}

// TestModelsViaAndIDs: the model table regroups by served string, lists every
// group that reached it sorted, sums the counts, keeps the latest last seen
// and names the registry model (route string to id, not the other way).
func TestModelsViaAndIDs(t *testing.T) {
	direct := row("ollama/mimo-v2.6-flash:cloud", "ollama_chat/mimo-v2.6-flash:cloud", 7, 1)
	direct.LastSeen = time.Date(2026, 11, 28, 11, 30, 0, 0, time.UTC)
	r := build(fixtureCfg(), append(liveRows(), direct))
	mimo := findModel(t, r, "ollama_chat/mimo-v2.6-flash:cloud")
	if !slices.Equal(mimo.Via, []string{"alias/open-flash", "ollama/mimo-v2.6-flash:cloud"}) {
		t.Errorf("mimo via = %v", mimo.Via)
	}
	if mimo.Requests != 225 || mimo.Errors != 1 || mimo.ID != "ollama/mimo-v2.6-flash:cloud" || mimo.Subscription {
		t.Errorf("mimo row = %+v", mimo)
	}
	if mimo.LastSeen != "2026-11-28T11:30:00Z" {
		t.Errorf("mimo last seen = %q, want the later of its rows", mimo.LastSeen)
	}
	qwen := findModel(t, r, "openrouter/qwen/qwen3.8-flash")
	if qwen.ID != "openrouter/qwen--qwen3.8-flash" || !slices.Equal(qwen.Via, []string{"openrouter/qwen--qwen3.8-flash"}) {
		t.Errorf("qwen row = %+v", qwen)
	}
	var order []string
	for _, m := range r.Models {
		order = append(order, m.Model)
	}
	want := []string{"anthropic/claude-sonnet-5-5", "ollama_chat/inkling-2-small:cloud",
		"ollama_chat/mimo-v2.6-flash:cloud", "openrouter/qwen/qwen3.8-flash", "ollama_chat/glm-5.3-flash:cloud"}
	if !slices.Equal(order, want) {
		t.Errorf("model order = %v, want %v (requests descending)", order, want)
	}
}

// TestEmptyGroupRowsCollapse: requests that never named a group (listing and
// auth failures, mostly) collapse into one "(no model group)" row, last, with
// their errors kept; a named group whose row has no served model is "(none)".
func TestEmptyGroupRowsCollapse(t *testing.T) {
	rows := append(liveRows(),
		row("", "unknown-model", 5, 5),
		row("", "", 52, 52),
		row("alias/x", "", 9000, 0),
	)
	r := build(fixtureCfg(), rows)
	if len(r.Models) == 0 {
		t.Fatal("no model rows")
	}
	last := r.Models[len(r.Models)-1]
	if last.Model != "(no model group)" || last.Requests != 57 || last.Errors != 57 || last.ID != "" {
		t.Errorf("last model row = %+v, want (no model group) 57/57", last)
	}
	if last.Via == nil || len(last.Via) != 0 {
		t.Errorf("(no model group) via = %#v, want []", last.Via)
	}
	none := findModel(t, r, "(none)")
	if !slices.Equal(none.Via, []string{"alias/x"}) || none.Requests != 9000 {
		t.Errorf("(none) row = %+v", none)
	}
	if r.Models[0].Model != "(none)" {
		t.Errorf("the busiest row %q is not first; (no model group) must not sort by requests", r.Models[0].Model)
	}
	for _, a := range r.Aliases {
		for _, tg := range a.Targets {
			if tg.Served == "unknown-model" {
				t.Errorf("empty-group traffic reached alias %s", a.ID)
			}
		}
	}
}

// TestUnreadableUsageKeepsChains: with no usage data the chains still list
// (the configured half is useful alone) with zero counts, the status says
// why, and every list stays [] rather than null.
func TestUnreadableUsageKeepsChains(t *testing.T) {
	for _, tc := range []struct {
		name, status, reason string
		err                  error
	}{
		{"no connection string", modelapi.UsageNotConfigured, "", spend.ErrNoConnectionString},
		{"no database", modelapi.UsageNotConfigured, "", fmt.Errorf("%w: /Users/user_name/x", litellm.ErrNoDatabase)},
		{"unreachable", modelapi.UsageUnavailable, "boom", fmt.Errorf("%w: boom", spend.ErrUnreachable)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Build(Input{Cfg: fixtureCfg(), AsOf: asOf, Since: time.Hour, Rows: liveRows(), Err: tc.err})
			if r.UsageStatus != tc.status {
				t.Errorf("status = %q, want %q", r.UsageStatus, tc.status)
			}
			if tc.reason == "" && r.UsageReason != "" {
				t.Errorf("reason = %q, want none (the wrapped text can name host paths)", r.UsageReason)
			}
			if !strings.Contains(r.UsageReason, tc.reason) {
				t.Errorf("reason = %q, want it to contain %q", r.UsageReason, tc.reason)
			}
			if r.Models == nil || len(r.Models) != 0 {
				t.Errorf("models = %#v, want []", r.Models)
			}
			if got, want := aliasIDs(r), []string{"alias/claude-sonnet", "alias/open-flash", "alias/dup"}; !slices.Equal(got, want) {
				t.Errorf("aliases = %v, want %v", got, want)
			}
			for _, a := range r.Aliases {
				if a.Targets == nil || a.Requests != 0 {
					t.Errorf("alias %+v, want targets present and 0 requests", a)
				}
				for _, tg := range a.Targets {
					if tg.Requests != 0 || !tg.InChain || tg.LastSeen != "" {
						t.Errorf("target %+v, want a zero chain target", tg)
					}
				}
			}
		})
	}
}

// TestAliasWithNoTargetsIsListed: an alias with an empty chain still has a
// block, with Targets [] (never null); a second slot alias also shows that
// slot aliases follow SlotAliasIDs' order, not the registry's.
func TestAliasWithNoTargetsIsListed(t *testing.T) {
	cfg := fixtureCfg()
	cfg.Aliases = append(cfg.Aliases, config.Alias{ID: "alias/claude-opus"})
	r := build(cfg, liveRows())
	if got := aliasIDs(r); len(got) < 2 || got[0] != "alias/claude-opus" || got[1] != "alias/claude-sonnet" {
		t.Errorf("alias order = %v, want claude-opus then claude-sonnet first", got)
	}
	opus := findAlias(t, r, "alias/claude-opus")
	if opus.Targets == nil || len(opus.Targets) != 0 || !opus.Slot {
		t.Errorf("opus block = %#v, want a slot alias with Targets []", opus)
	}
}

// TestTargetWithoutARouteIsListedUnserved: a target naming a model the
// registry no longer has (or one with no route string) stays in its chain
// with no served string and no stats, so it cannot match traffic by accident.
func TestTargetWithoutARouteIsListedUnserved(t *testing.T) {
	cfg := fixtureCfg()
	cfg.Aliases = append(cfg.Aliases, config.Alias{ID: "alias/gone", Targets: []config.AliasTarget{{Model: "ollama/gone:cloud"}}})
	r := build(cfg, append(liveRows(), row("alias/gone", "ollama_chat/gone:cloud", 2, 0)))
	g := findAlias(t, r, "alias/gone")
	if len(g.Targets) != 2 {
		t.Fatalf("targets = %+v", g.Targets)
	}
	if tg := g.Targets[0]; tg.ID != "ollama/gone:cloud" || tg.Served != "" || tg.Requests != 0 || tg.Order != 1 || !tg.InChain || tg.ProviderID != "" {
		t.Errorf("missing-model target = %+v", tg)
	}
	if ex := g.Targets[1]; ex.InChain || ex.Requests != 2 {
		t.Errorf("its traffic = %+v, want an extra row", ex)
	}
}

// TestNeverNullLists: an empty registry with no rows still marshals every
// list as [], which the wire contract requires (style guide J-rules).
func TestNeverNullLists(t *testing.T) {
	b, err := json.Marshal(Build(Input{Cfg: &config.Config{}, AsOf: asOf, Since: time.Hour}))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"aliases":[]`, `"models":[]`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("%s lacks %s", b, want)
		}
	}
	if strings.Contains(string(b), "null") {
		t.Errorf("%s has a null", b)
	}
}
