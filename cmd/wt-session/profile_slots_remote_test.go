package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelclient"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
)

// noModelClient is hooks that make building a model-server client fail the
// test: a command that must work offline never builds one.
func noModelClient(t *testing.T) hooks {
	t.Helper()
	return hooks{newClient: func(modelclient.Endpoint) *modelclient.Client {
		t.Error("a model-server client was built")
		return loopbackOnlyModelClient(modelclient.Endpoint{})
	}}
}

// writeSlotFile writes slot-profiles.toml in the current config home.
func writeSlotFile(t *testing.T, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(profiles.SlotPath()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profiles.SlotPath(), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestSlotsAddFailsHardWhenUnreachable proves `wt profile slots add` and
// `set` on a client session take their model ids from the model server and
// fail hard when it does not answer: exit 1, the server named, "nothing was
// changed", and slot-profiles.toml neither created nor touched. A fallback to
// the registry, or to no id check at all, would write a profile whose slots
// the server may not serve.
func TestSlotsAddFailsHardWhenUnreachable(t *testing.T) {
	f := newFakeModelServer(t)
	a := pointAtFake(t, f, "")
	f.Close()
	_, err := runProfileCmd(t, a, "slots", "add", "mine", "--slot", "sonnet=openrouter/a")
	if err == nil || !strings.HasSuffix(err.Error(), "nothing was changed") || exitcode.Of(err) != 1 {
		t.Fatalf("add: err = %v (exit %d), want exit 1 ending in the still clause", err, exitcode.Of(err))
	}
	if _, serr := os.Stat(profiles.SlotPath()); !os.IsNotExist(serr) {
		t.Errorf("slot-profiles.toml exists after a refused add: %v", serr)
	}
	writeSlotFile(t, slotsBase)
	_, err = runProfileCmd(t, a, "slots", "set", "base", "--slot", "haiku=openrouter/a")
	if err == nil || !strings.HasSuffix(err.Error(), "nothing was changed") || exitcode.Of(err) != 1 {
		t.Fatalf("set: err = %v (exit %d), want exit 1 ending in the still clause", err, exitcode.Of(err))
	}
	if got := readSlotFile(t); got != slotsBase {
		t.Errorf("file changed by a refused set:\n%s", got)
	}
}

// TestSlotsAddTakesModelIDsFromTheCatalog proves the ids `add` accepts are
// the model server's catalog rows, not the registry's: an id the server lists
// is written even when the session has no registry, and one it does not list
// is refused with nothing written.
func TestSlotsAddTakesModelIDsFromTheCatalog(t *testing.T) {
	f := newFakeModelServer(t, wireRow("openrouter/served", modelapi.ActionLaunch, 1))
	a := pointAtFake(t, f, "")
	a.hostCfg, a.hostSet = nil, true
	out, err := runProfileCmd(t, a, "slots", "add", "mine", "--slot", "sonnet=openrouter/served")
	if err != nil {
		t.Fatalf("add: %v\n%s", err, out)
	}
	if !strings.Contains(readSlotFile(t), `sonnet = "openrouter/served"`) {
		t.Errorf("file lacks the slot:\n%s", readSlotFile(t))
	}
	if f.count("GET /control/v1/catalog") != 1 {
		t.Errorf("catalog reads = %d, want 1", f.count("GET /control/v1/catalog"))
	}
	before := readSlotFile(t)
	if _, err := runProfileCmd(t, a, "slots", "add", "other", "--slot", "sonnet=openrouter/a"); err == nil {
		t.Error("an id the server does not list was accepted")
	}
	if readSlotFile(t) != before {
		t.Error("a refused add changed the file")
	}
}

// TestSlotsRmAndUsageWorkOffline proves `profile slots rm` and `usage` need
// neither a model server nor a registry: with no endpoint configured and no
// server anywhere, both succeed and no client is built. They only read or
// shrink slot-profiles.toml, and a laptop away from its model server must
// still be able to tidy it.
func TestSlotsRmAndUsageWorkOffline(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	writeSlotFile(t, slotsBase)
	a := &app{hooks: noModelClient(t)}
	if out, err := runProfileCmd(t, a, "slots", "usage", "--json"); err != nil || !strings.Contains(out, `"name": "base"`) {
		t.Fatalf("usage: %v\n%s", err, out)
	}
	if out, err := runProfileCmd(t, a, "slots", "rm", "base"); err != nil {
		t.Fatalf("rm: %v\n%s", err, out)
	}
	if strings.Contains(readSlotFile(t), "base") {
		t.Errorf("profile still in the file:\n%s", readSlotFile(t))
	}
}

// jsonKeys is the sorted key set of a JSON object.
func jsonKeys(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("%v\n%s", err, raw)
	}
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// TestSlotsCandidatesJSONShape proves `profile slots candidates --json` over
// the model server prints the document the wt-manage-slot-profiles skill
// reads, key for key (Contract section 4 of the scores cutover: the key
// `tier` is gone, `label` and `score_display` are in, the stamp is
// scores_generated_at), which are the golden lists below. The values come
// from the server's candidate list.
func TestSlotsCandidatesJSONShape(t *testing.T) {
	wantTop := []string{"candidates", "scores_generated_at", "stale_sources"}
	wantCand := []string{"confidence", "context", "flags", "id", "label", "location", "open_weights", "output_per_million",
		"provider", "rated", "score", "score_display", "subscription", "subscription_period"}
	shape := func(out string) ([]string, []string, map[string]json.RawMessage) {
		var doc map[string]json.RawMessage
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		var cands []json.RawMessage
		_ = json.Unmarshal(doc["candidates"], &cands)
		if len(cands) == 0 {
			t.Fatalf("no candidates in\n%s", out)
		}
		return jsonKeys(t, []byte(out)), jsonKeys(t, cands[0]), doc
	}

	score, price := 61.5, 2.0
	f := newFakeModelServer(t)
	f.Candidates = modelapi.CandidateList{
		Scores: modelapi.ScoresInfo{Scorer: "modeltiers", GeneratedAt: "2026-11-01T00:00:00Z"}, StaleSources: []string{"arena"},
		Candidates: []modelapi.Candidate{{ID: "openrouter/a", Provider: "openrouter", Location: "cloud", Label: "strong", ScoreDisplay: "B62",
			Score: &score, Rated: true, OutputPerMillion: &price, Flags: []string{}}},
	}
	a := pointAtFake(t, f, "")
	a.hostCfg, a.hostSet = nil, true
	out, err := runProfileCmd(t, a, "slots", "candidates", "--json", "--provider", "openrouter", "--near", "openrouter/a")
	if err != nil {
		t.Fatalf("candidates: %v\n%s", err, out)
	}
	top, cand, doc := shape(out)
	if !slices.Equal(top, wantTop) || !slices.Equal(cand, wantCand) {
		t.Errorf("server path keys = %v / %v, want the golden %v / %v", top, cand, wantTop, wantCand)
	}
	var stale []string
	_ = json.Unmarshal(doc["stale_sources"], &stale)
	if string(doc["scores_generated_at"]) != `"2026-11-01T00:00:00Z"` || !slices.Equal(stale, []string{"arena"}) {
		t.Errorf("freshness = %s / %s", doc["scores_generated_at"], doc["stale_sources"])
	}
	if i := slices.IndexFunc(f.reqs(), func(s string) bool { return strings.HasPrefix(s, "GET /control/v1/candidates?") }); i < 0 ||
		!strings.Contains(f.reqs()[i], "near=openrouter%2Fa") || !strings.Contains(f.reqs()[i], "provider=openrouter") {
		t.Errorf("candidates request = %v, want the query carrying --near and --provider", f.reqs())
	}
}

// TestSlotsCandidatesPassesAnUnparseableStampThrough proves a
// scores.generated_at the client cannot read as a time is not silently
// dropped: --json carries the server's string as it came, and the table says
// the stamp is not a timestamp (with no scorer named, that part is left out).
func TestSlotsCandidatesPassesAnUnparseableStampThrough(t *testing.T) {
	f := newFakeModelServer(t)
	f.Candidates = modelapi.CandidateList{Scores: modelapi.ScoresInfo{GeneratedAt: "yesterday-ish"}, StaleSources: []string{"arena"}}
	a := pointAtFake(t, f, "")
	a.hostCfg, a.hostSet = nil, true
	out, err := runProfileCmd(t, a, "slots", "candidates", "--json")
	if err != nil {
		t.Fatalf("candidates --json: %v\n%s", err, out)
	}
	var doc struct {
		Generated *string  `json:"scores_generated_at"`
		Stale     []string `json:"stale_sources"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Generated == nil || *doc.Generated != "yesterday-ish" || !slices.Equal(doc.Stale, []string{"arena"}) {
		t.Errorf("scores_generated_at = %v, stale %v, want the raw stamp and the stale sources", doc.Generated, doc.Stale)
	}
	table, err := runProfileCmd(t, a, "slots", "candidates")
	if err != nil {
		t.Fatalf("candidates: %v", err)
	}
	const want = "scores: generated yesterday-ish (not a timestamp, so its age is not shown)\n"
	if !strings.HasPrefix(table, want) {
		t.Errorf("table =\n%s\nwant it to start with %q", table, want)
	}
	// With a scorer named, the scorer leads.
	f.Candidates.Scores.Scorer = "modeltiers"
	table, err = runProfileCmd(t, a, "slots", "candidates")
	if err != nil || !strings.HasPrefix(table, "scores: modeltiers, generated yesterday-ish (not a timestamp") {
		t.Errorf("table = %q, %v", table, err)
	}
}

// TestSlotsCandidatesTableColumns pins the candidates table's cells over the
// scorer-neutral fields: TIER prints the scorer's label, SCORE its
// score_display (a "-" for a model it did not score), CONTEXT the short form
// of the registry window ("-" for an unknown one), and a string with an
// escape sequence in it is printed flattened, never raw, because the server
// is a remote party.
func TestSlotsCandidatesTableColumns(t *testing.T) {
	f := newFakeModelServer(t)
	f.Candidates = modelapi.CandidateList{
		Scores: modelapi.ScoresInfo{Scorer: "modeltiers", GeneratedAt: "2026-11-01T00:00:00Z"},
		Candidates: []modelapi.Candidate{
			{ID: "openrouter/a", Provider: "openrouter", Location: "cloud", Label: "standard", ScoreDisplay: "S44", Score: candScore(44.3), Rated: true, Context: 262144, Flags: []string{}},
			{ID: "openrouter/b", Provider: "openrouter", Location: "cloud", Flags: []string{"unrated"}},
		},
	}
	a := pointAtFake(t, f, "")
	a.hostCfg, a.hostSet = nil, true
	table, err := runProfileCmd(t, a, "slots", "candidates")
	if err != nil {
		t.Fatalf("candidates: %v", err)
	}
	var rowA, rowB []string
	for _, l := range strings.Split(table, "\n") {
		switch fs := strings.Fields(l); {
		case len(fs) > 0 && fs[0] == "openrouter/a":
			rowA = fs
		case len(fs) > 0 && fs[0] == "openrouter/b":
			rowB = fs
		}
	}
	// MODEL TIER SCORE OPEN CONTEXT OUT $/M FLAGS: a's OPEN cell is empty.
	if want := []string{"openrouter/a", "standard", "S44", "262k", "-"}; !slices.Equal(rowA, want) {
		t.Errorf("rated row = %q, want %q\n%s", rowA, want, table)
	}
	if want := []string{"openrouter/b", "-", "-", "-", "-", "unrated"}; !slices.Equal(rowB, want) {
		t.Errorf("unscored row = %q, want %q\n%s", rowB, want, table)
	}
	if strings.Contains(table, "44.3") {
		t.Errorf("the raw sort is not a column any more:\n%s", table)
	}
	// An escape sequence in a scorer string is printed as a visible escape.
	j := candidateJSON{ID: "x", Label: "evil\x1b[31m", ScoreDisplay: "S\x1b[0m1", Flags: []string{}}
	var buf strings.Builder
	if err := (candidateReport{cands: []candidateJSON{j}}).write(&buf, false); err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(buf.String(), 0x1b) || !strings.Contains(buf.String(), `evil\x1b[31m`) {
		t.Errorf("table printed a raw escape: %q", buf.String())
	}
}

// TestSlotsCandidatesNearAcceptsAnUnratedReference pins that the CLI neither
// drops nor reorders what the server ranks around a --near reference: the
// query reaches the server with near= unchanged, and an unrated-but-scored
// candidate (the reference itself may be one) is printed with its SCORE and
// its flag. The ranking is the server's.
func TestSlotsCandidatesNearAcceptsAnUnratedReference(t *testing.T) {
	f := newFakeModelServer(t)
	f.Candidates = modelapi.CandidateList{
		Scores: modelapi.ScoresInfo{Scorer: "modeltiers", GeneratedAt: "2026-11-01T00:00:00Z"},
		Candidates: []modelapi.Candidate{
			{ID: "openrouter/n1", Provider: "openrouter", Location: "cloud", Label: "standard", ScoreDisplay: "S40", Score: candScore(40), Rated: true, Flags: []string{}},
			{ID: "openrouter/ref", Provider: "openrouter", Location: "cloud", ScoreDisplay: "9", Score: candScore(9), Rated: false, Flags: []string{"unrated"}},
		},
	}
	a := pointAtFake(t, f, "")
	a.hostCfg, a.hostSet = nil, true
	table, err := runProfileCmd(t, a, "slots", "candidates", "--near", "openrouter/ref")
	if err != nil {
		t.Fatalf("candidates: %v", err)
	}
	if i := slices.IndexFunc(f.reqs(), func(s string) bool { return strings.HasPrefix(s, "GET /control/v1/candidates?") }); i < 0 ||
		!strings.Contains(f.reqs()[i], "near=openrouter%2Fref") {
		t.Errorf("candidates request = %v, want near=openrouter/ref", f.reqs())
	}
	var order []string
	for _, l := range strings.Split(table, "\n") {
		if fs := strings.Fields(l); len(fs) > 0 && strings.HasPrefix(fs[0], "openrouter/") {
			order = append(order, strings.Join(fs[:3], " "))
			if fs[0] == "openrouter/ref" && (fs[2] != "9" || !strings.HasSuffix(l, "unrated")) {
				t.Errorf("unrated reference row = %q, want its SCORE 9 and the unrated flag", l)
			}
		}
	}
	if want := []string{"openrouter/n1 standard S40", "openrouter/ref - 9"}; !slices.Equal(order, want) {
		t.Errorf("rows = %q, want the server's order %q", order, want)
	}
}

// TestProfileShowPreviewUsesTheGatewayAndAMaskedToken is R4 for `wt profile
// show -M profile/NAME` on a client session: the slots come from the model
// server's catalog, and the preview of Claude Code's command names the
// gateway origin and only a masked client token. The [litellm] url and key a
// config.toml (or a registry config) still holds are host state the session
// must never read, so neither appears in the output, nor does the real token.
func TestProfileShowPreviewUsesTheGatewayAndAMaskedToken(t *testing.T) {
	f := newFakeModelServer(t, wireRow("openrouter/a", modelapi.ActionLaunch, 1), wireRow("openrouter/b", modelapi.ActionLaunch, 2))
	f.Token = "gateway-token-9876"
	const litellmURL, litellmKey = "http://litellm-host.example:4000", "sk-host-secret-4242"
	a := pointAtFake(t, f, "\n[litellm]\nurl = \""+litellmURL+"\"\napi_key = \""+litellmKey+"\"\n")
	a.hostCfg, a.hostSet = &config.Config{}, true
	hostCfgOf(a).SetLitellmForTest(config.LitellmState{URL: litellmURL, APIKey: litellmKey})
	a.slotChecks = []profiles.SlotCheck{slotFixtureCheck(0, "mix", "sonnet", map[string]string{"sonnet": "openrouter/a", "haiku": "openrouter/b"})}
	out, err := runProfileCmd(t, a, "show", "-A", "claude", "-M", "profile/mix")
	if err != nil {
		t.Fatalf("show: %v\n%s", err, out)
	}
	for _, want := range []string{"profile/mix (claude): launch", "slot sonnet*: openrouter/a", f.URL, "***9876"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	for _, leak := range []string{litellmURL, litellmKey, "4242", f.Token} {
		if strings.Contains(out, leak) {
			t.Errorf("output leaks %q:\n%s", leak, out)
		}
	}
	if f.count("GET /control/v1/catalog") != 1 {
		t.Errorf("catalog reads = %d, want 1", f.count("GET /control/v1/catalog"))
	}
}
