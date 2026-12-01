package litellm

import (
	"fmt"
	"slices"
	"strings"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
)

// OffPeakKey is the model_info key LiteLLM reads time-windowed rates from. It
// is read from model_info only: unlike the flat per-token prices (paramPricingKeys)
// it is not a litellm_params key.
const OffPeakKey = "off_peak_pricing"

// minutesPerDay is the end of a registry window written "24:00".
const minutesPerDay = 24 * 60

// OffPeakPricing maps a registry cost's one time_prices row to LiteLLM's
// model_info.off_peak_pricing block, so the proxy bills the hours the registry
// calls off-peak at the row's rates. It returns no block and an empty skip for
// a cost that has no applied row (a row the registry refuses is passed over, as
// ModelCost.PriceAt does), and no block and a reason for one it cannot map:
//
//   - LiteLLM holds one set of off-peak rates per model, so a cost with two
//     applied rows (an ollama off-peak row and an openrouter level, or several
//     OpenRouter levels) is skipped whole, not mapped in part.
//   - LiteLLM's hours are UTC and a zone with daylight saving moves its hours
//     against UTC during the year, so only a UTC row maps. cloud-sync writes UTC.
//
// The rates are the row's, with every one the row leaves unset taken from the
// flat prices (what PriceAt does), each spelled per token; the cache price goes
// on both cache keys, as pricingInfo writes it. The windows keep the registry's
// meaning: a window belongs to the weekday it starts on, so one that runs past
// midnight is cut at midnight and its tail is listed on the next weekday,
// because LiteLLM reads a rule's weekdays at the instant, not at the start. A
// 24:00 end is written 00:00 (a start that is not before its end wraps, so
// "18:00-00:00" is 18:00 to midnight, and "00:00-00:00" is the whole day).
//
// Hours the same on all seven days are sent as hours_utc; otherwise the days
// that share hours are grouped into one windows rule each, in weekday order.
func OffPeakPricing(c config.ModelCost) (block map[string]any, skip string) {
	var rows []config.TimePrice
	for _, r := range c.TimePrices {
		if r.Problem() == "" {
			rows = append(rows, r)
		}
	}
	switch {
	case len(rows) == 0:
		return nil, ""
	case len(rows) > 1:
		return nil, fmt.Sprintf("%d time_prices rows apply, but LiteLLM prices one off-peak tier per model; none was sent, so every hour bills at the flat price", len(rows))
	}
	row := rows[0]
	if row.Timezone != "UTC" {
		return nil, fmt.Sprintf("its time_prices row is in %s, but LiteLLM's off-peak hours are UTC and move against a zone with daylight saving; none was sent, so every hour bills at the flat price", row.Timezone)
	}

	var perDay [7][]string
	for _, w := range row.Windows {
		start, okStart := hhmm(w.Start)
		end, okEnd := hhmm(w.End)
		if !okStart || !okEnd {
			continue // PriceAt passes over a row like this; Problem() already did
		}
		for _, name := range w.Days {
			d := slices.Index(registryWeekdays, name)
			if d < 0 {
				continue
			}
			if start < end {
				perDay[d] = append(perDay[d], span(start, end))
				continue
			}
			perDay[d] = append(perDay[d], span(start, minutesPerDay))
			next := (d + 1) % 7
			perDay[next] = append(perDay[next], span(0, end))
		}
	}
	for d := range perDay {
		slices.Sort(perDay[d])
		perDay[d] = slices.Compact(perDay[d])
	}

	type group struct {
		hours []string
		days  []any
	}
	var groups []*group
	for d, hours := range perDay {
		if len(hours) == 0 {
			continue
		}
		var g *group
		for _, cand := range groups {
			if slices.Equal(cand.hours, hours) {
				g = cand
				break
			}
		}
		if g == nil {
			g = &group{hours: hours}
			groups = append(groups, g)
		}
		g.days = append(g.days, d+1)
	}
	if len(groups) == 0 {
		return nil, ""
	}

	block = map[string]any{}
	toAny := func(s []string) []any {
		out := make([]any, len(s))
		for i, v := range s {
			out[i] = v
		}
		return out
	}
	if len(groups) == 1 && len(groups[0].days) == 7 {
		block["hours_utc"] = toAny(groups[0].hours)
	} else {
		rules := make([]any, len(groups))
		for i, g := range groups {
			rules[i] = map[string]any{"hours_utc": toAny(g.hours), "weekdays": g.days}
		}
		block["windows"] = rules
	}

	perToken := func(own, flat *float64) (float64, bool) {
		switch {
		case own != nil:
			return *own / tokensPerMillion, true
		case flat != nil:
			return *flat / tokensPerMillion, true
		}
		return 0, false
	}
	if v, ok := perToken(row.InputPricePerMillion, c.InputPricePerMillion); ok {
		block["input_cost_per_token"] = v
	}
	if v, ok := perToken(row.OutputPricePerMillion, c.OutputPricePerMillion); ok {
		block["output_cost_per_token"] = v
	}
	if v, ok := perToken(row.CachePricePerMillion, c.CachePricePerMillion); ok {
		block["cache_read_input_token_cost"] = v
		block["cache_creation_input_token_cost"] = v
	}
	return block, ""
}

// registryWeekdays are the registry's day names, Monday first: a name's index
// plus one is LiteLLM's ISO weekday number.
var registryWeekdays = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

// hhmm reads "HH:MM" (an end may be "24:00") as minutes of the day. A row that
// reaches it has passed the registry's validator, so a malformed value only
// ever means "skip this window".
func hhmm(s string) (int, bool) {
	var h, m int
	if len(s) != 5 || s[2] != ':' {
		return 0, false
	}
	if _, err := fmt.Sscanf(s, "%02d:%02d", &h, &m); err != nil || m > 59 || h*60+m > minutesPerDay {
		return 0, false
	}
	return h*60 + m, true
}

// span is one UTC window as LiteLLM spells it, "HH:MM-HH:MM", with the end of
// the day written 00:00.
func span(start, end int) string {
	clock := func(mins int) string { return fmt.Sprintf("%02d:%02d", (mins%minutesPerDay)/60, mins%60) }
	return clock(start) + "-" + clock(end)
}

// offPeakSkipWarning is the sync's line for a model whose time_prices row
// OffPeakPricing could not send, or "" when nothing was skipped or the model's
// own model_info already holds a block (which wins, so the registry's rows are
// not what bills).
func offPeakSkipWarning(m config.Model) string {
	if _, own := m.ModelInfo[OffPeakKey]; own {
		return ""
	}
	if _, skip := OffPeakPricing(m.Cost); skip != "" {
		return strings.TrimSpace(fmt.Sprintf("%s: %s", m.ID, skip))
	}
	return ""
}
