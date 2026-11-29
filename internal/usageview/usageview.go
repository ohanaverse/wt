// Package usageview renders the usage report (modelapi.UsageReport) as the
// text `wt usage` and `wt-model usage` print: one block per alias with its
// chain, then a table of the served models, then the footnotes that apply.
// Both commands print through Render, so their text cannot drift apart. It
// imports only modelapi and cli, so session code may link it, and it reads
// no clock: ages are measured from the report's own as_of.
package usageview

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/cli"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
)

const (
	// noGroup is the model-table row every request with an empty model group
	// collapses into (internal/usagereport names it).
	noGroup = "(no model group)"
	// noServed names an extra row whose served string is empty.
	noServed = "(none)"

	starNote  = "* list-price estimate for a subscription model, not a bill"
	groupNote = noGroup + " is mostly /v1/models listing and auth failures"

	// indent leads every target line under its alias header.
	indent = "  "
	// keyFloor is the narrowest key column the alias table keeps a column
	// for: room for "#1 " and a short name.
	keyFloor = 8
	// viaFloor is the narrowest a cut VIA cell gets, however narrow the
	// terminal (viaBudget).
	viaFloor = 16
	// modelKeyFloor is the key column the model table keeps, when its long
	// keys move onto lines of their own, before VIA takes the rest: room for
	// "(no model group)" and a short id.
	modelKeyFloor = 16
)

// Tokens is a token count in a few cells: plain below a thousand, else one
// decimal with k, M or B (steps of 1000); a negative count reads as 0. A
// value that would round to 1000 of one unit moves to the next (999,999 is
// 1.0M, never 1000.0k).
func Tokens(n int64) string {
	if n < 1000 {
		return strconv.FormatInt(max(n, 0), 10)
	}
	v := float64(n)
	for i, unit := range []string{"k", "M", "B"} {
		v /= 1000
		if math.Round(v*10) < 10000 || i == 2 {
			return strconv.FormatFloat(v, 'f', 1, 64) + unit
		}
	}
	return "" // unreachable
}

// Age is how long before asOf lastSeen (RFC 3339) was: never when it is
// empty, <1m under a minute (or after asOf), else whole minutes, hours or
// days with "ago". A time that does not parse is ? (tried and could not
// answer).
func Age(lastSeen string, asOf time.Time) string {
	if lastSeen == "" {
		return "never"
	}
	t, err := time.Parse(time.RFC3339, lastSeen)
	if err != nil || asOf.IsZero() {
		return "?"
	}
	switch d := asOf.Sub(t); {
	case d < time.Minute:
		return "<1m"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int64(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int64(d/time.Hour))
	default:
		return fmt.Sprintf("%dd ago", int64(d/(24*time.Hour)))
	}
}

// Money is a spend in dollars with two decimals ($0.00 for zero), with a
// trailing * when it is a subscription model's list-price estimate.
func Money(v float64, subscription bool) string {
	s := fmt.Sprintf("$%.2f", v)
	if subscription {
		s += "*"
	}
	return s
}

// Problem is the one error line a report whose usage was not read ends with,
// or nil for an answered report. Both usage commands end through it, so their
// wording cannot drift. A not_configured report carries no reason, so the
// caller words that case's detail: `wt-model usage` passes its own query
// error (it names the file it read and the fix), `wt usage` where to look.
// An empty detail reads "no LiteLLM database is named", and an unavailable
// report with no reason reads "no reason given". Every text goes
// through cli.VisibleID.
func Problem(rep modelapi.UsageReport, notConfigured string) error {
	switch rep.UsageStatus {
	case modelapi.UsageStatusOK:
		return nil
	case modelapi.UsageNotConfigured:
		if notConfigured == "" {
			notConfigured = "no LiteLLM database is named"
		}
		return errors.New("usage not configured: " + cli.VisibleID(notConfigured))
	default:
		reason := rep.UsageReason
		if reason == "" {
			reason = "no reason given"
		}
		return errors.New("usage unavailable: " + cli.VisibleID(reason))
	}
}

// Render is the report as text at width cells (0: no limit), every line
// ending in a newline. Each alias gets a header (`<id>  since <window>`, a
// redirect `<id> -> <target>`) and one line per target. When usage_status is
// not ok, the chains print with no counts and nothing else; the command says
// why. Every id and served string goes through cli.VisibleID.
func Render(rep modelapi.UsageReport, width int) string {
	asOf, _ := time.Parse(time.RFC3339, rep.AsOf)
	r := renderer{asOf: asOf, width: width, ok: rep.UsageStatus == modelapi.UsageStatusOK}
	var lines []string
	lines = append(lines, r.aliasBlocks(rep.Aliases, sinceText(rep.SinceSeconds))...)
	if r.ok {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		if len(rep.Models) == 0 {
			lines = append(lines, "no requests in the last "+sinceText(rep.SinceSeconds))
		} else {
			lines = append(lines, r.modelTable(rep.Models)...)
		}
	}
	if r.starred {
		lines = append(lines, starNote)
	}
	if r.sawNoGroup {
		lines = append(lines, groupNote)
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

// renderer carries what every line needs and what the footnotes ask: whether
// a marked spend or the (no model group) row was printed.
type renderer struct {
	asOf       time.Time
	width      int
	ok         bool
	starred    bool
	sawNoGroup bool
}

// aliasBlocks lays every target of every alias out as one borderless table,
// so the columns line up across blocks, then splits it back into blocks
// under their headers. The table has no heading line (each number carries
// its unit), and its key is the order and name, which the table never cuts:
// a key too long for the width moves onto a line of its own. Columns 1 and
// 2 (provider, location) are the ones a narrow width drops, whole and in that
// order (dropColumns).
func (r *renderer) aliasBlocks(aliases []modelapi.UsageAlias, since string) []string {
	var rows [][]string
	for _, a := range aliases {
		for _, t := range a.Targets {
			rows = append(rows, r.targetRow(a, t))
		}
	}
	cols := []cli.PlainColumn{{}, {}, {}}
	if r.ok {
		cols = append(cols, cli.PlainColumn{Right: true}, cli.PlainColumn{Right: true},
			cli.PlainColumn{Right: true}, cli.PlainColumn{Right: true}, cli.PlainColumn{Right: true},
			cli.PlainColumn{Right: true}, cli.PlainColumn{Right: true})
	}
	inner := 0
	if r.width > 0 {
		inner = max(r.width-len(indent), 1)
	}
	if inner > 0 && len(rows) > 0 {
		cols, rows = dropColumns(cols, rows, inner)
	}
	// The heading line is blank (no column has a head); a row's first line
	// starts with its key, never a space, so a line that starts with a space
	// is the rest of a row whose key took the line before.
	var rowLines [][]string
	if len(rows) > 0 {
		for _, l := range strings.Split(cli.RenderPlainTable(cols, rows, inner), "\n")[1:] {
			if l != "" && l[0] != ' ' {
				rowLines = append(rowLines, nil)
			}
			rowLines[len(rowLines)-1] = append(rowLines[len(rowLines)-1], indent+l)
		}
	}

	heads := make([]string, len(aliases))
	pad := 0
	for i, a := range aliases {
		heads[i] = cli.VisibleID(a.ID)
		if a.RedirectTo != "" {
			heads[i] += " -> " + cli.VisibleID(a.RedirectTo)
		}
		pad = max(pad, cells(heads[i]))
	}
	var out []string
	next := 0
	for i, a := range aliases {
		tail := "since " + since
		head := heads[i] + strings.Repeat(" ", pad-cells(heads[i])+2) + tail
		if r.width > 0 && cells(head) > r.width {
			head = heads[i] + "  " + tail
		}
		out = append(out, head)
		for range a.Targets {
			out = append(out, rowLines[next]...)
			next++
		}
	}
	return out
}

// targetRow is one target's cells: key (`#<order> <name>`, ? for a row not
// in the chain, with (ambiguous) or (not in chain) after the name), provider
// and location (each its own column), then the counts. A target with no requests prints its count
// and share but blanks the rest; an alias with no requests prints - for each
// share. Without usage data only the key, provider and location remain.
func (r *renderer) targetRow(a modelapi.UsageAlias, t modelapi.UsageTarget) []string {
	order := "?"
	if t.InChain {
		order = "#" + strconv.Itoa(t.Order)
	}
	name := t.ID
	if name == "" {
		name = t.Served
	}
	if name == "" {
		name = noServed
	}
	key := order + " " + cli.VisibleID(name)
	switch {
	case t.Ambiguous:
		key += " (ambiguous)"
	case !t.InChain:
		key += " (not in chain)"
	}
	row := []string{key, cli.VisibleID(t.ProviderID), cli.VisibleID(t.Location)}
	if !r.ok {
		return row
	}
	share := "-"
	if a.Requests > 0 {
		share = strconv.FormatFloat(100*float64(t.Requests)/float64(a.Requests), 'f', 1, 64) + "%"
	}
	if t.Requests == 0 {
		return append(row, "0 req", share, "", "", "", "", Age(t.LastSeen, r.asOf))
	}
	r.starred = r.starred || t.Subscription
	return append(row,
		strconv.FormatInt(t.Requests, 10)+" req", share,
		strconv.FormatInt(t.Errors, 10)+" err",
		Tokens(t.PromptTokens)+" in", Tokens(t.CompletionTokens)+" out",
		Money(t.Spend, t.Subscription), Age(t.LastSeen, r.asOf))
}

// dropColumns fits the alias table to inner cells by dropping whole
// columns: first the provider (the target id already starts with it), then
// the location; no other column drops, and no cell is shortened. The fullest
// layout whose every key fits on its row wins; failing that, the fullest whose
// columns fit beside a key column of keyFloor cells (the plain table narrows
// the key column and moves a longer key onto a line of its own); failing that,
// both go. A dropped fact is in --json.
func dropColumns(cols []cli.PlainColumn, rows [][]string, inner int) ([]cli.PlainColumn, [][]string) {
	without := func(n int) ([]cli.PlainColumn, [][]string) {
		c := append(cols[:1:1], cols[1+n:]...)
		rs := make([][]string, len(rows))
		for i, row := range rows {
			rs[i] = append(row[:1:1], row[1+n:]...)
		}
		return c, rs
	}
	for _, wrapKeys := range []bool{false, true} {
		for n := 0; n <= 2; n++ {
			c, rs := without(n)
			key, rest := cli.PlainTableWidth(c, rs)
			if wrapKeys {
				key = keyFloor
			}
			if key+rest <= inner {
				return c, rs
			}
		}
	}
	return without(2)
}

// modelTable is the served-model table. MODEL is the never-cut key: the
// registry id when the row has one (the name the alias blocks use), else the
// logged route string. VIA (the model groups that sent the model traffic:
// aliases, model ids requested directly, any other logged group) is the one
// cell shortened to fit the width, whole entries first (joinVia).
func (r *renderer) modelTable(models []modelapi.UsageModel) []string {
	cols := []cli.PlainColumn{
		{Head: "MODEL"}, {Head: "VIA"}, {Head: "REQ", Right: true}, {Head: "ERR", Right: true},
		{Head: "IN", Right: true}, {Head: "OUT", Right: true}, {Head: "SPEND", Right: true}, {Head: "LAST", Right: true},
	}
	rows := make([][]string, len(models))
	vias := make([][]string, len(models))
	for i, m := range models {
		vias[i] = make([]string, len(m.Via))
		for j, v := range m.Via {
			vias[i][j] = cli.VisibleID(v)
		}
		name := m.ID
		if name == "" {
			name = m.Model
		}
		rows[i] = []string{
			cli.VisibleID(name), "",
			strconv.FormatInt(m.Requests, 10), strconv.FormatInt(m.Errors, 10),
			Tokens(m.PromptTokens), Tokens(m.CompletionTokens),
			Money(m.Spend, m.Subscription), Age(m.LastSeen, r.asOf),
		}
		r.starred = r.starred || m.Subscription
		r.sawNoGroup = r.sawNoGroup || m.Model == noGroup
	}
	budget := 0
	if r.width > 0 {
		budget = viaBudget(cols, rows, vias, r.width)
	}
	for i := range rows {
		rows[i][1] = joinVia(vias[i], budget)
	}
	return strings.Split(cli.RenderPlainTable(cols, rows, r.width), "\n")
}

// viaBudget is the most cells a VIA cell may take at width. The MODEL and VIA
// columns share what the other columns leave. When the full key column and
// every VIA cell whole fit, nothing is cut. Else, when the full key column
// fits beside VIA cells shortened to their first entry and a count
// (shortestVia), VIA gets everything the full key column leaves, so every key
// stays on its row. Else the long keys move onto lines of their own anyway (the
// plain table narrows the key column), so the budget is measured from that
// narrowed column: VIA gets all but modelKeyFloor cells, and never less than
// its shortest form, as long as the MODEL heading still fits beside it.
func viaBudget(cols []cli.PlainColumn, rows [][]string, vias [][]string, width int) int {
	others := make([][]string, len(rows))
	for i, row := range rows {
		others[i] = append(row[:1:1], row[2:]...)
	}
	key, rest := cli.PlainTableWidth(append(cols[:1:1], cols[2:]...), others)
	// What MODEL and VIA share: the width less the other columns and the gap
	// before VIA.
	avail := width - rest - 2
	widest, need := cells(cols[1].Head), cells(cols[1].Head)
	for _, v := range vias {
		widest = max(widest, cells(joinVia(v, 0)))
		need = max(need, cells(shortestVia(v)))
	}
	switch {
	case key+widest <= avail:
		return widest
	case key+need <= avail:
		return avail - key
	default:
		return max(avail-modelKeyFloor, min(need, avail-cells(cols[0].Head)), min(widest, viaFloor))
	}
}

// shortestVia is the narrowest form joinVia gives entries without cutting a
// name: the one entry, or the first with the count of the rest.
func shortestVia(entries []string) string {
	if len(entries) <= 1 {
		return strings.Join(entries, ",")
	}
	return entries[0] + viaMore(len(entries)-1)
}

// viaMore is the tail that stands for n entries left out of a VIA cell.
func viaMore(n int) string { return ",+" + strconv.Itoa(n) }

// joinVia is the entries joined with commas in at most n cells (0: no
// limit): whole when they fit, else as many leading entries as fit followed by
// ,+N for the N left out (every entry is in --json). An entry is cut with …
// only when even the first alone, with its count, does not fit.
func joinVia(entries []string, n int) string {
	all := strings.Join(entries, ",")
	if n <= 0 || cells(all) <= n {
		return all
	}
	for k := len(entries) - 1; k >= 1; k-- {
		if s := strings.Join(entries[:k], ",") + viaMore(len(entries)-k); cells(s) <= n {
			return s
		}
	}
	if len(entries) == 1 {
		return cut(entries[0], n)
	}
	more := viaMore(len(entries) - 1)
	if n > cells(more) {
		return cut(entries[0], n-cells(more)) + more
	}
	return cut(all, n)
}

// cut shortens s to at most n cells, ending it with … when anything went.
func cut(s string, n int) string {
	if cells(s) <= n {
		return s
	}
	rs := []rune(s)
	for k := len(rs) - 1; k > 0; k-- {
		if t := string(rs[:k]) + "…"; cells(t) <= n {
			return t
		}
	}
	return "…"
}

// cells is s's width in terminal cells, measured the way the plain table
// measures its cells.
func cells(s string) int {
	key, _ := cli.PlainTableWidth([]cli.PlainColumn{{}}, [][]string{{s}})
	return key
}

// sinceText is the window in its largest whole unit: 2d, 6h, 90m, or
// seconds when it is no whole minute.
func sinceText(sec int64) string {
	switch {
	case sec > 0 && sec%86400 == 0:
		return strconv.FormatInt(sec/86400, 10) + "d"
	case sec > 0 && sec%3600 == 0:
		return strconv.FormatInt(sec/3600, 10) + "h"
	case sec > 0 && sec%60 == 0:
		return strconv.FormatInt(sec/60, 10) + "m"
	default:
		return strconv.FormatInt(sec, 10) + "s"
	}
}
