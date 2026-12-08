package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/usage"
)

// slotsFixture points XDG_CONFIG_HOME at a scratch dir whose config.toml
// names a fake model server serving the slot fixture's models, with initial
// as its slot-profiles.toml (the copy a session reads), and returns an app
// for it.
func slotsFixture(t *testing.T, initial string) *app {
	t.Helper()
	f := slotsServer(t)
	f.Profiles = &modelapi.ProfileDoc{ProfilesVersion: 1, Slots: modelapi.ProfileFile{Text: initial}, Problems: []string{}}
	return pointAtFake(t, f, "")
}

// slotsServer is a fake model server whose catalog is the slot fixture's
// models, in order.
func slotsServer(t *testing.T) *fakeModelServer {
	t.Helper()
	var rows []modelapi.Row
	for i, m := range slotFixtureConfig().Models {
		rows = append(rows, wireRow(m.ID, modelapi.ActionLaunch, i+1))
	}
	return newFakeModelServer(t, rows...)
}

// candidatesFixture is slotsFixture whose model server answers the
// candidates query with list.
func candidatesFixture(t *testing.T, list modelapi.CandidateList) *app {
	t.Helper()
	f := slotsServer(t)
	f.Candidates = list
	return pointAtFake(t, f, "")
}

// candScore is a pointer to v, for a candidate's score.
func candScore(v float64) *float64 { return &v }

// candidatesFromServer is what the model server ranks from a scores file (the
// ranking is the server's, internal/candidates): the scorer and its
// generation time, a stale source, and the openrouter models, best first.
func candidatesFromServer(generated string) modelapi.CandidateList {
	return modelapi.CandidateList{Scores: modelapi.ScoresInfo{Scorer: "modeltiers", GeneratedAt: generated}, StaleSources: []string{"arena"}, Candidates: []modelapi.Candidate{
		{ID: "openrouter/a", Provider: "openrouter", Location: "cloud", Label: "deep", ScoreDisplay: "D60", Confidence: "high", Score: candScore(60), Rated: true, Flags: []string{}},
		{ID: "openrouter/b", Provider: "openrouter", Location: "cloud", Label: "standard", ScoreDisplay: "S50", Confidence: "high", Score: candScore(50), Rated: true, Flags: []string{}},
	}}
}

const slotsBase = `[[profile]]
name = "base"
agent = "claude"
default = "sonnet"

[profile.slots]
sonnet = "openrouter/a"
haiku = "openrouter/b"
`

const slotsTwo = `# the base note
# second line
[[profile]]
name = "base"
agent = "claude"
default = "sonnet"

[profile.slots]
sonnet = "openrouter/a"
haiku = "openrouter/b"

[[profile]]
name = "idle"
agent = "claude"
default = "sonnet"

[profile.slots]
sonnet = "omlx/q"
`

type usageTestRow struct {
	Name        string            `json:"name"`
	Launches30d int               `json:"launches_30d"`
	LastLaunch  *string           `json:"last_launch"`
	Comment     string            `json:"comment"`
	Slots       map[string]string `json:"slots"`
}

// TestSlotsUsageCountsAndLastLaunch checks the usage report against a
// seeded history: counts and the newest launch per profile in --json, and
// a table that lists every profile in file order — the skill's removal and
// review steps read exactly this.
func TestSlotsUsageCountsAndLastLaunch(t *testing.T) {
	a := slotsFixture(t, slotsTwo)
	st := usage.NewStoreAt(config.Dir())
	for i := 0; i < 3; i++ {
		if err := st.RecordFor("claude", "profile/base"); err != nil {
			t.Fatal(err)
		}
	}
	out, err := runProfileCmd(t, a, "slots", "usage", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []usageTestRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(rows) != 2 || rows[0].Name != "base" || rows[1].Name != "idle" {
		t.Fatalf("rows = %+v", rows)
	}
	if rows[0].Launches30d != 3 || rows[0].LastLaunch == nil || !strings.HasSuffix(*rows[0].LastLaunch, "Z") {
		t.Errorf("base = %+v", rows[0])
	}
	if rows[0].Slots["haiku"] != "openrouter/b" {
		t.Errorf("slots = %v", rows[0].Slots)
	}
	table, err := runProfileCmd(t, a, "slots", "usage")
	if err != nil || !strings.Contains(table, "base") || !strings.Contains(table, "idle") {
		t.Errorf("table = %q, %v", table, err)
	}
}

// TestSlotsUsageReadsTheServedCopy checks that with a model server serving
// profiles, `slots usage` lists the server's slot profiles and their leading
// comments, not this machine's file (here malformed, so a read would fail
// the command): the rows must be the profiles a launch can actually pick.
func TestSlotsUsageReadsTheServedCopy(t *testing.T) {
	f := slotsServer(t)
	f.Profiles = &modelapi.ProfileDoc{ProfilesVersion: 1, Slots: modelapi.ProfileFile{Text: slotsTwo}, Problems: []string{}}
	a := pointAtFake(t, f, "")
	writeLocalProfileFiles(t, "", "[[profile\n")
	captureStderr(t)
	out, err := runProfileCmd(t, a, "slots", "usage", "--json")
	if err != nil {
		t.Fatalf("usage: %v\n%s", err, out)
	}
	var rows []usageTestRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(rows) != 2 || rows[0].Name != "base" || rows[0].Comment != "the base note\nsecond line" || rows[1].Name != "idle" {
		t.Errorf("rows = %+v, want the served base and idle", rows)
	}
}

// TestSlotsUsageNoLaunchesShowsZero checks that a profile with no recorded
// launch reports zero and a null last_launch rather than being skipped or
// erroring: zero means "not in the last 30 days", which is what cleanup
// decides on.
func TestSlotsUsageNoLaunchesShowsZero(t *testing.T) {
	a := slotsFixture(t, slotsTwo)
	out, err := runProfileCmd(t, a, "slots", "usage", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []usageTestRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Launches30d != 0 || r.LastLaunch != nil {
			t.Errorf("row = %+v", r)
		}
	}
	if !strings.Contains(out, `"last_launch": null`) {
		t.Errorf("want null last_launch: %s", out)
	}
}

// TestSlotsUsageIgnoresRenamedProfileHistory checks that rows are driven by
// the file, not the history: launches recorded under a profile name that no
// longer exists are not reported, so a rename does not resurrect old usage.
func TestSlotsUsageIgnoresRenamedProfileHistory(t *testing.T) {
	a := slotsFixture(t, slotsTwo)
	st := usage.NewStoreAt(config.Dir())
	if err := st.RecordFor("claude", "profile/old-name"); err != nil {
		t.Fatal(err)
	}
	out, err := runProfileCmd(t, a, "slots", "usage", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "old-name") {
		t.Errorf("renamed profile reported: %s", out)
	}
}

// TestSlotsUsageIncludesLeadingComment checks that each row carries the
// entry's leading comment verbatim: cleanup reads it to tell a one-off
// test profile from one that is kept on purpose.
func TestSlotsUsageIncludesLeadingComment(t *testing.T) {
	a := slotsFixture(t, slotsTwo)
	out, err := runProfileCmd(t, a, "slots", "usage", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []usageTestRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatal(err)
	}
	if rows[0].Comment != "the base note\nsecond line" || rows[1].Comment != "" {
		t.Errorf("comments = %q, %q", rows[0].Comment, rows[1].Comment)
	}
}

type candOut struct {
	GeneratedAt *string  `json:"scores_generated_at"`
	Stale       []string `json:"stale_sources"`
	Candidates  []struct {
		ID    string   `json:"id"`
		Score *float64 `json:"score"`
		Flags []string `json:"flags"`
	} `json:"candidates"`
}

// TestSlotsCandidatesJSONIncludesFreshness checks that --json reports the
// scores file's generation time and stale sources beside the ranking: the
// skill refuses to trust a stale file it cannot see the age of.
func TestSlotsCandidatesJSONIncludesFreshness(t *testing.T) {
	a := candidatesFixture(t, candidatesFromServer("2026-10-12T15:58:00Z"))
	out, err := runProfileCmd(t, a, "slots", "candidates", "--json", "--provider", "openrouter")
	if err != nil {
		t.Fatal(err)
	}
	var r candOut
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if r.GeneratedAt == nil || *r.GeneratedAt != "2026-10-12T15:58:00Z" {
		t.Errorf("generated = %v", r.GeneratedAt)
	}
	if len(r.Stale) != 1 || r.Stale[0] != "arena" {
		t.Errorf("stale = %v", r.Stale)
	}
	if len(r.Candidates) != 2 || r.Candidates[0].ID != "openrouter/a" || r.Candidates[0].Score == nil {
		t.Errorf("candidates = %+v", r.Candidates)
	}
	table, err := runProfileCmd(t, a, "slots", "candidates", "--provider", "openrouter")
	if err != nil || !strings.HasPrefix(table, "scores: modeltiers, generated ") || !strings.Contains(table, "stale sources: arena") {
		t.Errorf("table = %q, %v", table, err)
	}
}

// TestSlotsCandidatesProblemIsTheFreshnessLine checks the no-scores path:
// every model is listed as unrated (score null, flagged), the table's first
// line is the scores problem the server sent (the one reason the ranking is
// degraded), the JSON stamp is null and stale_sources is []; never a failed
// command.
func TestSlotsCandidatesProblemIsTheFreshnessLine(t *testing.T) {
	var unrated []modelapi.Candidate
	for _, m := range slotFixtureConfig().Models {
		unrated = append(unrated, modelapi.Candidate{ID: m.ID, Provider: m.ProviderID, Location: "cloud", Flags: []string{"unrated"}})
	}
	a := candidatesFixture(t, modelapi.CandidateList{Scores: modelapi.ScoresInfo{Problem: "scores file not found"}, Candidates: unrated})
	out, err := runProfileCmd(t, a, "slots", "candidates", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var r candOut
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	if r.GeneratedAt != nil || len(r.Candidates) != 3 || r.Stale == nil || len(r.Stale) != 0 {
		t.Fatalf("result = %+v", r)
	}
	for _, c := range r.Candidates {
		if c.Score != nil || !slices.Contains(c.Flags, "unrated") {
			t.Errorf("candidate = %+v", c)
		}
	}
	table, err := runProfileCmd(t, a, "slots", "candidates")
	if err != nil || !strings.HasPrefix(table, "scores: scores file not found\n") {
		t.Errorf("table = %q, %v", table, err)
	}
}

// TestSlotsCandidatesAgeInWholeDays checks that the file's age prints in
// whole days, never as a raw Go duration, so the freshness line reads the
// same wherever the skill shows it.
func TestSlotsCandidatesAgeInWholeDays(t *testing.T) {
	cases := []struct {
		age  time.Duration
		want string
	}{
		{30*24*time.Hour + 37*time.Minute, "scores: modeltiers, generated 30 days ago\n"},
		{25 * time.Hour, "scores: modeltiers, generated 1 day ago\n"},
		{2 * time.Hour, "scores: modeltiers, generated less than a day ago\n"},
	}
	for _, c := range cases {
		gen := time.Now().Add(-c.age).UTC().Format(time.RFC3339)
		a := candidatesFixture(t, candidatesFromServer(gen))
		out, err := runProfileCmd(t, a, "slots", "candidates")
		if err != nil || !strings.HasPrefix(out, c.want) {
			t.Errorf("age %v: out = %q, %v", c.age, out, err)
		}
	}
}

// TestSlotsCandidatesPerProviderNeedsNear checks that --per-provider without
// --near is refused: the count only means something with a reference model.
func TestSlotsCandidatesPerProviderNeedsNear(t *testing.T) {
	a := slotsFixture(t, "")
	_, err := runProfileCmd(t, a, "slots", "candidates", "--per-provider", "2")
	if err == nil || !strings.Contains(err.Error(), "--per-provider needs --near") {
		t.Fatalf("err = %v", err)
	}
}

// TestSlotsUsageJSONEmptySlotsIsObject checks that a profile with no slots
// serializes `"slots": {}` in JSON, not null: a null breaks typed consumers
// of the --json output.
func TestSlotsUsageJSONEmptySlotsIsObject(t *testing.T) {
	a := slotsFixture(t, "[[profile]]\nname = \"bare\"\nagent = \"claude\"\ndefault = \"sonnet\"\n")
	out, err := runProfileCmd(t, a, "slots", "usage", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"slots": {}`) || strings.Contains(out, `"slots": null`) {
		t.Errorf("out = %s", out)
	}
}
