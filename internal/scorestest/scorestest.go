// Package scorestest builds an identity catalog, a scores file and a
// scores.Joiner from Go literals, for the tests of the packages that read
// scores (the model server, the candidates ranking, the catalog commands).
//
// It is a test helper, imported by test files only (internal/depcheck keeps
// every session library off it, and no production code imports it). It never
// fakes the readers: it writes the two files as TOML in the real formats and
// parses them with identity.ParseShipped and scores.Parse, failing the test on
// any problem or note, so a format change in either package fails here first.
// It reads and writes no file outside the test's memory.
package scorestest

import (
	"bytes"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/ohanaverse/local-ai-setup/wt/internal/identity"
	"github.com/ohanaverse/local-ai-setup/wt/internal/scores"
)

const (
	catalogVersion = "test"
	checkedOn      = "2026-11-29"
	evidence       = "scorestest, read 2026-11-29"
	generatedAt    = "2026-11-29T12:00:00Z"
	scorer         = "test"
	rowFamily      = "test"
)

// Built is a catalog, the result of parsing a scores file against it and the
// joiner over both.
type Built struct {
	Catalog *identity.Catalog
	Result  scores.Result
	Join    scores.Joiner
}

// Ident is an identity covering rows written "provider/model" (split at the
// first slash); CheckedOn "2026-11-29", Evidence "scorestest, read 2026-11-29".
func Ident(name, family string, rows ...string) identity.Entry {
	e := identity.Entry{Name: name, Family: family, CheckedOn: checkedOn, Evidence: evidence}
	for _, r := range rows {
		provider, model, _ := strings.Cut(r, "/")
		e.Rows = append(e.Rows, identity.Row{ProviderID: provider, ModelName: model})
	}
	return e
}

// Scored is a rated, scored entry: Display, Sort, HasSort, Rated true,
// Confidence "high"; every other field zero.
func Scored(display string, sort float64) scores.Entry {
	return scores.Entry{Display: display, Sort: sort, HasSort: true, Rated: true, Confidence: "high"}
}

// Dash is a listed-not-scored entry: Display "-", Rated false, no sort.
func Dash() scores.Entry {
	return scores.Entry{Display: "-"}
}

// Build writes the identities as a shipped catalog (version "test") and the
// entries as a scores v1 file (scorer "test", generated_at
// "2026-11-29T12:00:00Z", an empty IdentityFamily filled from the catalog),
// parses both through the real parsers and fails the test on any problem or
// note. Entries are matched to identities by IdentityName. At least one entry
// is required: a scores file with none is not usable, and the parser says so.
// It cannot build a scored entry with no sort: the parser's "no usable sort"
// note would fail the test — hand-roll scores.Parse over a catalog built here
// for one (as modelserver's TestCatalogScoreSortNeedsAFiniteSort does).
func Build(t testing.TB, idents []identity.Entry, entries ...scores.Entry) Built {
	t.Helper()

	cat := parseCatalog(t, idents)
	family := map[string]string{}
	for _, e := range cat.Entries() {
		family[e.Name] = e.Family
	}

	models := make([]modelDoc, 0, len(entries))
	for _, e := range entries {
		if e.IdentityFamily == "" {
			e.IdentityFamily = family[e.IdentityName]
		}
		models = append(models, newModelDoc(e))
	}
	res := scores.Parse(encode(t, scoresDoc{
		Schema:      scores.Schema,
		Scorer:      scorer,
		GeneratedAt: generatedAt,
		Models:      models,
	}), &cat)
	if !res.Usable || res.Info.Problem != "" || len(res.Notes) > 0 {
		t.Fatalf("scorestest: the scores file did not parse cleanly: usable %v, problem %q, notes %q", res.Usable, res.Info.Problem, res.Notes)
	}
	return Built{Catalog: &cat, Result: res, Join: scores.NewJoiner(&cat, res.Index)}
}

// Row is one registry row for ForRows: its identity is IdentityOf(Provider,
// Model), family "test".
type Row struct {
	Provider, Model string
	Entry           scores.Entry
	// NoEntry lists the row in the catalog only: the join says Matched and
	// not Scored.
	NoEntry bool
}

// ForRows builds one identity per row (a row only the catalog lists when
// NoEntry); a row absent from the list is unmatched. At least one row needs
// an entry (see Build).
func ForRows(t testing.TB, rows ...Row) Built {
	t.Helper()
	var idents []identity.Entry
	var entries []scores.Entry
	for _, r := range rows {
		name := IdentityOf(r.Provider, r.Model)
		idents = append(idents, identity.Entry{
			Name: name, Family: rowFamily, CheckedOn: checkedOn, Evidence: evidence,
			Rows: []identity.Row{{ProviderID: r.Provider, ModelName: r.Model}},
		})
		if !r.NoEntry {
			e := r.Entry
			e.IdentityName = name
			entries = append(entries, e)
		}
	}
	return Build(t, idents, entries...)
}

// IdentityOf lower-cases "<provider>-<model>" and turns every rune outside
// [a-z0-9.-] into '-'.
func IdentityOf(provider, model string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '-':
			return r
		}
		return '-'
	}, strings.ToLower(provider+"-"+model))
}

// catalogDoc is the shipped catalog file: identity.Entry already carries the
// file's keys as toml tags.
type catalogDoc struct {
	Schema   int              `toml:"schema"`
	Version  string           `toml:"version"`
	Identity []identity.Entry `toml:"identity"`
}

func parseCatalog(t testing.TB, idents []identity.Entry) identity.Catalog {
	t.Helper()
	cat, problems, err := identity.ParseShipped(encode(t, catalogDoc{Schema: identity.Schema, Version: catalogVersion, Identity: idents}))
	if err != nil {
		t.Fatalf("scorestest: the identity catalog did not parse: %v", err)
	}
	if len(problems) > 0 {
		t.Fatalf("scorestest: the identity catalog has problems: %v", problems)
	}
	return cat
}

// The private structs mirror the scores v1 file (docs/contracts/scores.sample.toml).
type scoresDoc struct {
	Schema      int        `toml:"schema"`
	Scorer      string     `toml:"scorer"`
	GeneratedAt string     `toml:"generated_at"`
	Models      []modelDoc `toml:"models"`
}

type modelDoc struct {
	IdentityName   string    `toml:"identity_name"`
	IdentityFamily string    `toml:"identity_family,omitempty"`
	Display        string    `toml:"display"`
	Sort           *float64  `toml:"sort,omitempty"`
	Attributes     attrsDoc  `toml:"attributes"`
	Assessment     assessDoc `toml:"assessment"`
}

type attrsDoc struct {
	OpenWeights    bool  `toml:"open_weights"`
	ToolCall       *bool `toml:"tool_call,omitempty"`
	ContextCeiling int   `toml:"context_ceiling,omitempty"`
}

type assessDoc struct {
	Rated      bool   `toml:"rated"`
	Label      string `toml:"label,omitempty"`
	Summary    string `toml:"summary,omitempty"`
	Confidence string `toml:"confidence,omitempty"`
	MeasuredAt string `toml:"measured_at,omitempty"`
}

func newModelDoc(e scores.Entry) modelDoc {
	m := modelDoc{
		IdentityName:   e.IdentityName,
		IdentityFamily: e.IdentityFamily,
		Display:        e.Display,
		Attributes:     attrsDoc{OpenWeights: e.OpenWeights, ContextCeiling: e.ContextCeiling},
		Assessment: assessDoc{
			Rated: e.Rated, Label: e.Label, Summary: e.Summary,
			Confidence: e.Confidence, MeasuredAt: e.MeasuredAt,
		},
	}
	if e.HasSort {
		sort := e.Sort
		m.Sort = &sort
	}
	if e.HasToolCall {
		toolCall := e.ToolCall
		m.Attributes.ToolCall = &toolCall
	}
	return m
}

func encode(t testing.TB, v any) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(v); err != nil {
		t.Fatalf("scorestest: encoding the fixture: %v", err)
	}
	return buf.Bytes()
}
