package litellm

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
)

// weekdays is the registry's day names Monday first, so a day's index plus 1
// is LiteLLM's ISO weekday number.
var weekdays = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

// ollamaShape is the cost cloud-sync writes for an ollama cloud model: flat
// prices at the peak rate and one UTC row labelled off-peak.
func ollamaShape() config.ModelCost {
	return config.ModelCost{
		InputPricePerMillion: f64(0.6), CachePricePerMillion: f64(0.12), OutputPricePerMillion: f64(2.4),
		TimePrices: []config.TimePrice{{
			Label: "off-peak", Timezone: "UTC",
			InputPricePerMillion: f64(0.3), CachePricePerMillion: f64(0.06), OutputPricePerMillion: f64(1.2),
			Windows: []config.CostWindow{
				{Days: []string{"mon", "tue", "wed", "thu", "fri"}, Start: "00:00", End: "12:00"},
				{Days: []string{"mon", "tue", "wed", "thu", "fri"}, Start: "18:00", End: "24:00"},
				{Days: []string{"sat", "sun"}, Start: "00:00", End: "24:00"},
			},
		}},
	}
}

// liteLLMOffPeak is LiteLLM's rule for whether an instant is off-peak, as its
// _is_off_peak reads a block (litellm_core_utils/llm_cost_calc/utils.py,
// 1.109.1): the flat hours_utc windows apply every day, and a windows rule's
// hours apply on its ISO weekdays (read on the UTC calendar here, since wt
// never sets weekday_timezone). A window whose start is not before its end
// wraps midnight, and an equal start and end is the whole day.
func liteLLMOffPeak(block map[string]any, at time.Time) bool {
	at = at.UTC()
	inHours := func(v any) bool {
		var list []string
		switch h := v.(type) {
		case string:
			list = []string{h}
		case []any:
			for _, e := range h {
				list = append(list, e.(string))
			}
		}
		now := at.Hour()*60 + at.Minute()
		for _, w := range list {
			s, e, _ := strings.Cut(w, "-")
			start, end := minutes(s), minutes(e)
			if start < end {
				if start <= now && now < end {
					return true
				}
			} else if now >= start || now < end {
				return true
			}
		}
		return false
	}
	if h, ok := block["hours_utc"]; ok && inHours(h) {
		return true
	}
	rules, _ := block["windows"].([]any)
	iso := int(at.Weekday())
	if iso == 0 {
		iso = 7
	}
	for _, r := range rules {
		rule := r.(map[string]any)
		for _, d := range rule["weekdays"].([]any) {
			if d.(int) == iso && inHours(rule["hours_utc"]) {
				return true
			}
		}
	}
	return false
}

func minutes(s string) int {
	var h, m int
	for i, part := range strings.Split(s, ":") {
		n := 0
		for _, c := range part {
			n = n*10 + int(c-'0')
		}
		if i == 0 {
			h = n
		} else {
			m = n
		}
	}
	return h*60 + m
}

// TestOffPeakPricingMapsTheOllamaRow pins the exact block LiteLLM is sent for
// the row cloud-sync writes: weekday hours grouped under the weekdays that
// share them, a 24:00 end written as LiteLLM's 00:00, and every rate spelled
// per token with the cache price on both cache keys. Without the block LiteLLM
// bills every hour at the flat peak rate.
func TestOffPeakPricingMapsTheOllamaRow(t *testing.T) {
	got, skip := OffPeakPricing(ollamaShape())
	if skip != "" {
		t.Fatalf("skip = %q, want a block", skip)
	}
	want := map[string]any{
		"windows": []any{
			map[string]any{"hours_utc": []any{"00:00-12:00", "18:00-00:00"}, "weekdays": []any{1, 2, 3, 4, 5}},
			map[string]any{"hours_utc": []any{"00:00-00:00"}, "weekdays": []any{6, 7}},
		},
		"input_cost_per_token":            0.3 / 1_000_000,
		"output_cost_per_token":           1.2 / 1_000_000,
		"cache_read_input_token_cost":     0.06 / 1_000_000,
		"cache_creation_input_token_cost": 0.06 / 1_000_000,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("block =\n%v\nwant\n%v", got, want)
	}
}

// TestOffPeakPricingAgreesWithPriceAt is the guard against the two clocks
// drifting: for every quarter hour of a week, LiteLLM's rule over the mapped
// block says off-peak exactly when the registry's PriceAt applies the row.
// The shapes cover the ollama row, a window that wraps midnight, one that
// wraps from Sunday into Monday, a whole-week row and a window of one
// weekday. The registry is what the picker and the user read, so the bill
// must change at the same instants.
func TestOffPeakPricingAgreesWithPriceAt(t *testing.T) {
	row := func(windows ...config.CostWindow) config.ModelCost {
		return config.ModelCost{
			InputPricePerMillion: f64(2),
			TimePrices:           []config.TimePrice{{Timezone: "UTC", InputPricePerMillion: f64(1), Windows: windows}},
		}
	}
	all := weekdays
	shapes := map[string]config.ModelCost{
		"ollama":           ollamaShape(),
		"wraps midnight":   row(config.CostWindow{Days: []string{"mon", "wed"}, Start: "22:00", End: "06:00"}),
		"sunday to monday": row(config.CostWindow{Days: []string{"sun"}, Start: "20:30", End: "02:15"}),
		"whole week":       row(config.CostWindow{Days: all, Start: "00:00", End: "24:00"}),
		"one day":          row(config.CostWindow{Days: []string{"thu"}, Start: "09:00", End: "10:30"}),
		"day tail":         row(config.CostWindow{Days: []string{"fri"}, Start: "12:00", End: "24:00"}),
	}
	// 2026-11-30 is a Monday.
	week := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	for name, cost := range shapes {
		block, skip := OffPeakPricing(cost)
		if block == nil {
			t.Fatalf("%s: no block (skip %q)", name, skip)
		}
		for step := 0; step < 7*24*4; step++ {
			at := week.Add(time.Duration(step) * 15 * time.Minute)
			want := cost.PriceAt(at).Row >= 0
			if got := liteLLMOffPeak(block, at); got != want {
				t.Fatalf("%s at %s: LiteLLM off-peak = %v, registry row applies = %v\nblock %v", name, at.Format("Mon 15:04"), got, want, block)
			}
		}
	}
}

// TestOffPeakPricingEveryDayUsesFlatHours pins the simple form: a row whose
// hours are the same on all seven days is sent as hours_utc, with no
// per-weekday rules.
func TestOffPeakPricingEveryDayUsesFlatHours(t *testing.T) {
	cost := config.ModelCost{
		InputPricePerMillion: f64(2),
		TimePrices: []config.TimePrice{{Timezone: "UTC", InputPricePerMillion: f64(1), Windows: []config.CostWindow{
			{Days: weekdays, Start: "01:00", End: "05:00"},
		}}},
	}
	block, _ := OffPeakPricing(cost)
	if !reflect.DeepEqual(block["hours_utc"], []any{"01:00-05:00"}) {
		t.Fatalf("hours_utc = %v, want [01:00-05:00]", block["hours_utc"])
	}
	if _, has := block["windows"]; has {
		t.Fatalf("a whole-week row must not carry windows: %v", block)
	}
}

// TestOffPeakPricingFillsUnsetRatesFromTheFlatPrices pins that a row naming
// only some prices is sent with every rate resolved, the unset ones taken from
// the flat prices as PriceAt does, so LiteLLM never depends on its own
// fallback for a model its cost map does not know.
func TestOffPeakPricingFillsUnsetRatesFromTheFlatPrices(t *testing.T) {
	cost := config.ModelCost{
		InputPricePerMillion: f64(2), OutputPricePerMillion: f64(8), CachePricePerMillion: f64(0.5),
		TimePrices: []config.TimePrice{{Timezone: "UTC", OutputPricePerMillion: f64(4), Windows: []config.CostWindow{
			{Days: weekdays, Start: "00:00", End: "06:00"},
		}}},
	}
	block, _ := OffPeakPricing(cost)
	for key, want := range map[string]float64{
		"input_cost_per_token":            2.0 / 1_000_000,
		"output_cost_per_token":           4.0 / 1_000_000,
		"cache_read_input_token_cost":     0.5 / 1_000_000,
		"cache_creation_input_token_cost": 0.5 / 1_000_000,
	} {
		if block[key] != want {
			t.Errorf("%s = %v, want %v", key, block[key], want)
		}
	}
}

// TestOffPeakPricingSkipsWhatLiteLLMCannotHold pins warn-and-skip: a model
// with two applied rows (LiteLLM prices one off-peak tier), or a row outside
// UTC (its hours are UTC and a zone with daylight saving moves them), gets no
// block and a reason the sync prints. A row the registry itself refuses and a
// model with no rows are not LiteLLM's concern and say nothing.
func TestOffPeakPricingSkipsWhatLiteLLMCannotHold(t *testing.T) {
	good := ollamaShape().TimePrices[0]
	other := good
	other.Label = "openrouter"
	bad := config.TimePrice{Timezone: "Not/AZone", Windows: []config.CostWindow{{Days: weekdays, Start: "00:00", End: "06:00"}}}
	ny := good
	ny.Timezone = "America/New_York"

	cases := []struct {
		name    string
		rows    []config.TimePrice
		wantMsg string
	}{
		{"two rows", []config.TimePrice{good, other}, "2 time_prices rows"},
		{"not UTC", []config.TimePrice{ny}, "America/New_York"},
		{"refused row only", []config.TimePrice{bad}, ""},
		{"no rows", nil, ""},
	}
	for _, tc := range cases {
		cost := ollamaShape()
		cost.TimePrices = tc.rows
		block, skip := OffPeakPricing(cost)
		if block != nil {
			t.Errorf("%s: block = %v, want none", tc.name, block)
		}
		if tc.wantMsg == "" && skip != "" || tc.wantMsg != "" && !strings.Contains(skip, tc.wantMsg) {
			t.Errorf("%s: skip = %q, want it to contain %q", tc.name, skip, tc.wantMsg)
		}
	}
}

// TestOffPeakPricingIgnoresARefusedRowBesideAGoodOne pins that PriceAt's own
// rule holds here: a row with a Problem is passed over, so one good row and
// one refused row is one tier and still maps.
func TestOffPeakPricingIgnoresARefusedRowBesideAGoodOne(t *testing.T) {
	cost := ollamaShape()
	cost.TimePrices = append(cost.TimePrices, config.TimePrice{Timezone: "Not/AZone", Windows: []config.CostWindow{{Days: weekdays, Start: "00:00", End: "06:00"}}})
	if block, skip := OffPeakPricing(cost); block == nil || skip != "" {
		t.Fatalf("block = %v, skip = %q, want a block and no skip", block, skip)
	}
}

// TestBuildEntryCarriesTheOffPeakBlock pins that the block rides in the row's
// model_info (the one place LiteLLM reads it from), that a database row keeps
// it there rather than in litellm_params, and that a hand-written
// model_info.off_peak_pricing replaces it.
func TestBuildEntryCarriesTheOffPeakBlock(t *testing.T) {
	cfg := testConfig()
	m := cfg.Models[2]
	m.ModelInfo = nil
	m.Cost = ollamaShape()
	row, err := BuildEntry(m, cfg.Providers[2])
	if err != nil {
		t.Fatal(err)
	}
	info, _ := decode(t, row)["model_info"].(map[string]any)
	if _, ok := info["off_peak_pricing"].(map[string]any); !ok {
		t.Fatalf("model_info has no off_peak_pricing: %v", info)
	}
	db, err := DBModelFromRow(row)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := db.Info["off_peak_pricing"]; !ok {
		t.Fatalf("database row Info lost the block: %v", db.Info)
	}
	if _, ok := db.Params["off_peak_pricing"]; ok {
		t.Fatalf("the block must not be a litellm_params key: %v", db.Params)
	}

	m.ModelInfo = map[string]any{"off_peak_pricing": map[string]any{"hours_utc": "01:00-02:00"}}
	row, err = BuildEntry(m, cfg.Providers[2])
	if err != nil {
		t.Fatal(err)
	}
	info, _ = decode(t, row)["model_info"].(map[string]any)
	if !reflect.DeepEqual(info["off_peak_pricing"], map[string]any{"hours_utc": "01:00-02:00"}) {
		t.Fatalf("a hand-written block must win, got %v", info["off_peak_pricing"])
	}
}

// TestRouteHashCoversTheOffPeakBlock pins the other half of reaching the
// proxy: the hash decides whether a stored row is replaced, and it covered
// only litellm_params, so a changed off-peak window changed nothing. A row
// with no block must keep the hash it had, or one release would replace every
// route for no reason.
func TestRouteHashCoversTheOffPeakBlock(t *testing.T) {
	plain := DBModel{ModelName: "m", Params: map[string]any{"model": "x"}, Info: map[string]any{ManagedKey: true}}
	a := plain
	a.Info = map[string]any{ManagedKey: true, "off_peak_pricing": map[string]any{"hours_utc": []any{"01:00-02:00"}}}
	b := plain
	b.Info = map[string]any{ManagedKey: true, "off_peak_pricing": map[string]any{"hours_utc": []any{"01:00-03:00"}}}
	const key = "k"
	if routeHash(a, key) == routeHash(plain, key) || routeHash(a, key) == routeHash(b, key) {
		t.Fatal("the hash must move with the off-peak block")
	}
	if routeHash(a, key) != routeHash(a, key) {
		t.Fatal("the hash must be stable")
	}
	// The hash of a row with no block is the one the earlier builds stored.
	if got := routeHash(plain, key); got != legacyRouteHash(plain) {
		t.Fatalf("a row without a block changed hash: %s, want %s", got, legacyRouteHash(plain))
	}
}

// legacyRouteHash is routeHash as it was before the off-peak block joined it,
// for a row with no api_key: the SHA-256 of the JSON of model_name and
// litellm_params. A stored row's hash was made this way.
func legacyRouteHash(m DBModel) string {
	b, _ := json.Marshal(map[string]any{"model_name": m.ModelName, "litellm_params": m.Params})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// TestPlanDBUpdatesARowWhoseOnlyChangeIsItsOffPeakWindow pins the plan: with
// the block in the hash, a moved window plans one update and an unchanged one
// plans nothing.
func TestPlanDBUpdatesARowWhoseOnlyChangeIsItsOffPeakWindow(t *testing.T) {
	build := func(end string) DBModel {
		cfg := testConfig()
		m := cfg.Models[2]
		m.ModelInfo = nil
		m.Cost = ollamaShape()
		m.Cost.TimePrices[0].Windows[0].End = end
		row, err := BuildEntry(m, cfg.Providers[2])
		if err != nil {
			t.Fatal(err)
		}
		db, err := DBModelFromRow(row)
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	const key = "master"
	old, moved := build("12:00"), build("13:00")
	stored := old
	stored.Info = map[string]any{ManagedKey: true, ParamsHashKey: routeHash(old, key)}
	if !PlanDB([]DBModel{old}, []DBModel{stored}, key).Empty() {
		t.Fatal("an unchanged window must plan nothing")
	}
	if p := PlanDB([]DBModel{moved}, []DBModel{stored}, key); len(p.Update) != 1 {
		t.Fatalf("plan = %+v, want the row updated", p)
	}
}

// TestSyncWarnsOnceForAModelWhoseOffPeakRowIsSkipped pins warn-and-skip at
// the place the user sees it: a sync and its dry run both name a model whose
// time_prices LiteLLM cannot hold, saying every hour bills at the flat price,
// and name no model whose rows map.
func TestSyncWarnsOnceForAModelWhoseOffPeakRowIsSkipped(t *testing.T) {
	cfg := testConfig()
	cfg.Models[2].ModelInfo = nil
	cfg.Models[2].Cost = ollamaShape()
	second := cfg.Models[2].Cost.TimePrices[0]
	second.Label = "openrouter"
	cfg.Models[2].Cost.TimePrices = append(cfg.Models[2].Cost.TimePrices, second)

	count := func(warnings []string) int {
		n := 0
		for _, w := range warnings {
			if strings.HasPrefix(w, "openrouter/x/y: 2 time_prices rows") {
				n++
			}
		}
		return n
	}
	o, _, _ := opts(t, "model_list: []\n")
	plan, err := PlanSync(cfg, nil, o)
	if err != nil {
		t.Fatal(err)
	}
	if n := count(plan.Warnings); n != 1 {
		t.Fatalf("dry run named the model %d times, want once: %q", n, plan.Warnings)
	}
	res, err := Sync(cfg, nil, o)
	if err != nil {
		t.Fatal(err)
	}
	if n := count(res.Warnings); n != 1 {
		t.Fatalf("sync named the model %d times, want once: %q", n, res.Warnings)
	}

	cfg.Models[2].Cost.TimePrices = cfg.Models[2].Cost.TimePrices[:1]
	o, _, _ = opts(t, "model_list: []\n")
	plan, err = PlanSync(cfg, nil, o)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range plan.Warnings {
		if strings.Contains(w, "time_prices") {
			t.Fatalf("a model whose row maps was warned about: %q", w)
		}
	}
}
