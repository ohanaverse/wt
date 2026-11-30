package modelserver

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/ohanaverse/local-ai-setup/wt/internal/identity"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/scores"
)

// TestScoresInfoNeverCarriesThePath pins that the scores status a session
// receives never names the host's file: a problem line that quotes the path
// has it replaced by "the scores file", since a host path is the host's
// business (and names its user) and the status goes to remote sessions.
func TestScoresInfoNeverCarriesThePath(t *testing.T) {
	const path = "/Users/user_name/.config/local-ai/scores.toml"
	info := scoresInfoWire(scores.Result{Path: path, Info: scores.Info{Problem: "cannot read " + path + ": permission denied"}})
	if want := "cannot read the scores file: permission denied"; info.Problem != want {
		t.Errorf("problem = %q, want %q", info.Problem, want)
	}
	b, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "/Users/user_name") {
		t.Errorf("the wire status names the host path: %s", b)
	}
}

// TestWireTextCleansAndCaps pins the host's clamp: every string the scores
// file gives a session is one printable line cut to its cap in runes (not
// bytes, which would split a character), so a hostile or broken file cannot
// paint a client's terminal or overflow its table.
func TestWireTextCleansAndCaps(t *testing.T) {
	got := wireText("a\nb\x1b[2Jc", 120)
	if strings.ContainsFunc(got, unicode.IsControl) || strings.Contains(got, "\n") {
		t.Errorf("wireText kept a control rune: %q", got)
	}
	if got := wireText(strings.Repeat("é", 300), modelapi.MaxScoreDisplay); utf8.RuneCountInString(got) != 12 || !utf8.ValidString(got) {
		t.Errorf("cut = %q (%d runes), want 12 whole runes", got, utf8.RuneCountInString(got))
	}
	hostile := strings.Repeat("line\n\x1b]0;title\x07\r\t", 200)
	p := scoresInfoWire(scores.Result{Info: scores.Info{Problem: hostile, Scorer: hostile, GeneratedAt: hostile}})
	for name, s := range map[string]string{"problem": p.Problem, "scorer": p.Scorer, "generated_at": p.GeneratedAt} {
		if strings.ContainsFunc(s, unicode.IsControl) {
			t.Errorf("%s kept a control rune: %q", name, s)
		}
	}
	if n := utf8.RuneCountInString(p.Problem); n > modelapi.MaxScoresProblem || n == 0 {
		t.Errorf("problem is %d runes, want 1 to %d", n, modelapi.MaxScoresProblem)
	}
	if n := utf8.RuneCountInString(p.Scorer); n > modelapi.MaxScoresName {
		t.Errorf("scorer is %d runes, want at most %d", n, modelapi.MaxScoresName)
	}
}

// firstShippedIdentity is the first shipped identity that lists a row: the
// tests below score it through the real embedded catalog.
func firstShippedIdentity(t testing.TB) identity.Entry {
	t.Helper()
	l := identity.Load("")
	for _, e := range l.Catalog.Entries() {
		if len(e.Rows) > 0 {
			return e
		}
	}
	t.Fatal("the shipped identity catalog has no identity with rows")
	return identity.Entry{}
}

// scoresFile is a scores v1 file with one scored entry per identity.
func scoresFile(ids ...identity.Entry) string {
	var b strings.Builder
	b.WriteString("schema = 1\nscorer = \"test\"\ngenerated_at = \"2026-11-29T12:00:00Z\"\n")
	for i, e := range ids {
		fmt.Fprintf(&b, "\n[[models]]\nidentity_name = %q\nidentity_family = %q\ndisplay = \"S%d\"\nsort = %d.5\n", e.Name, e.Family, i, i)
	}
	return b.String()
}

func writeFile(t testing.TB, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestDefaultScoringReadsEachRequest pins the production seam: each call reads
// the scores file and the identity catalog afresh (the overlay included), so
// an overlay edit or a new scores file shows on the next request with no
// serve restart, and a missing scores file is a reason, not a failure, while
// the catalog still matches rows.
func TestDefaultScoringReadsEachRequest(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "scores.toml")
	t.Setenv(scores.Env, file)
	t.Setenv("XDG_CONFIG_HOME", dir)
	id := firstShippedIdentity(t)
	writeFile(t, file, scoresFile(id))
	row := id.Rows[0]

	sc := defaultScoring()
	if !sc.Result.Usable || sc.Catalog == nil || sc.Join == nil {
		t.Fatalf("defaultScoring = usable %v, catalog %v, problem %q", sc.Result.Usable, sc.Catalog != nil, sc.Result.Info.Problem)
	}
	if j := sc.Join(row.ProviderID, row.ModelName); !j.Scored || j.Entry.Display != "S0" {
		t.Errorf("join %s/%s = %+v, want scored S0", row.ProviderID, row.ModelName, j)
	}
	if j := sc.Join("ollama", "zz-test:1b"); j.Matched {
		t.Fatalf("ollama/zz-test:1b matched before the overlay names it: %+v", j)
	}

	overlay := fmt.Sprintf("schema = 1\n\n[[identity]]\nidentity_name = %q\nidentity_family = %q\nchecked_on = \"2026-11-29\"\nevidence = \"test overlay, read 2026-11-29\"\n\n  [[identity.rows]]\n  provider_id = \"ollama\"\n  model_name = \"zz-test:1b\"\n", id.Name, id.Family)
	writeFile(t, filepath.Join(dir, "wt-model", "identity.toml"), overlay)
	if j := defaultScoring().Join("ollama", "zz-test:1b"); !j.Matched || !j.Scored || j.Identity.Name != id.Name {
		t.Errorf("after the overlay edit: %+v, want matched and scored as %s", j, id.Name)
	}

	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	sc = defaultScoring()
	if sc.Result.Usable || sc.Result.Info.Problem == "" {
		t.Errorf("without the file: usable %v, problem %q", sc.Result.Usable, sc.Result.Info.Problem)
	}
	if j := sc.Join(row.ProviderID, row.ModelName); !j.Matched || j.Scored {
		t.Errorf("without the file: join = %+v, want matched and not scored", j)
	}
}

// TestDefaultScoringTellsSessionsARefusedScoringSetting pins that a [scoring]
// file the home config refuses (a wrong type) no longer vanishes: the default
// scores file is used and the Result's Problem says so, in a sentence that
// carries neither the host's config path nor the value.
func TestDefaultScoringTellsSessionsARefusedScoringSetting(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "scores.toml")
	t.Setenv(scores.Env, file)
	t.Setenv("XDG_CONFIG_HOME", dir)
	id := firstShippedIdentity(t)
	writeFile(t, file, scoresFile(id))

	if p := defaultScoring().Result.Info.Problem; p != "" {
		t.Fatalf("no [scoring] table: problem %q, want none", p)
	}
	writeFile(t, filepath.Join(dir, "wt-model", "config.toml"), "[scoring]\nfile = 31337\n")
	sc := defaultScoring()
	if !sc.Result.Usable {
		t.Errorf("the default scores file should still load: %+v", sc.Result.Info)
	}
	p := sc.Result.Info.Problem
	if p != problemScoringSetting || strings.Contains(p, dir) || strings.Contains(p, "31337") {
		t.Errorf("problem = %q, want the fixed path-free sentence", p)
	}
}

// BenchmarkDefaultScoring measures one request's scoring read (the identity
// catalog parsed afresh, a 40-entry scores file through its cache), the cost
// that decides whether the identity load needs a cache of its own.
func BenchmarkDefaultScoring(b *testing.B) {
	dir := b.TempDir()
	file := filepath.Join(dir, "scores.toml")
	b.Setenv(scores.Env, file)
	b.Setenv("XDG_CONFIG_HOME", dir)
	var ids []identity.Entry
	l := identity.Load("")
	for _, e := range l.Catalog.Entries() {
		if len(ids) < 40 {
			ids = append(ids, e)
		}
	}
	if len(ids) < 40 {
		b.Fatalf("the shipped catalog has %d identities, the benchmark wants 40", len(ids))
	}
	writeFile(b, file, scoresFile(ids...))
	if sc := defaultScoring(); sc.Result.Index.Len() != 40 {
		b.Fatalf("the scores file holds %d entries, want 40 (problem %q, notes %q)", sc.Result.Index.Len(), sc.Result.Info.Problem, sc.Result.Notes)
	}
	b.ReportAllocs()
	for b.Loop() {
		_ = defaultScoring()
	}
}
