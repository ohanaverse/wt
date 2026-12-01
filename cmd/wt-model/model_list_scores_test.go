package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/identity"
	"github.com/ohanaverse/local-ai-setup/wt/internal/localmodels"
	"github.com/ohanaverse/local-ai-setup/wt/internal/scores"
)

// scoresListHome is a one-model registry on a host that reads no scores file
// and no catalog unless the test installs a seam.
func scoresListHome(t *testing.T) *host {
	t.Helper()
	modelHome(t, `
[[providers]]
id = "omlx"
location = "local"
[providers.auth]
type = "none"

[[models]]
id = "omlx/Qwen3.8-27B-Instruct-MLX-6bit"
family = "qwen"
provider_id = "omlx"
model_name = "Qwen3.8-27B-Instruct-MLX-6bit"
`)
	h := testHost()
	h.probeInventory = probeOf(localmodels.Snapshot{})
	// The catalog lists the row, so the text listing's no-identity line (a
	// different note, tested elsewhere) does not mix into these stderrs.
	h.identityLoad = func() identity.Loaded { return listIdentityLoaded(t) }
	return h
}

// TestModelListPrintsTheScoresProblemAndPath pins the stderr contract of the
// scores status: one line naming the problem and the file read (the only
// place the path is shown), then each note, in text mode and with --json
// alike, stdout staying the document alone in --json.
func TestModelListPrintsTheScoresProblemAndPath(t *testing.T) {
	h := scoresListHome(t)
	h.scoresLoad = func(*identity.Catalog) scores.Result {
		return scores.Result{
			Path:  "/Users/user_name/.config/local-ai/scores.toml",
			Info:  scores.Info{Problem: "the file is missing"},
			Notes: []string{"scores: 2 entries name an identity the catalog lacks"},
		}
	}
	want := "wt-model: note: scores: the file is missing (read /Users/user_name/.config/local-ai/scores.toml)\n" +
		"wt-model: note: scores: 2 entries name an identity the catalog lacks\n"

	_, errOut, err := execWTModel(t, h, "model", "list")
	if err != nil {
		t.Fatal(err)
	}
	if errOut != want {
		t.Errorf("text stderr = %q, want %q", errOut, want)
	}

	out, errOut, err := execWTModel(t, h, "model", "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if errOut != want {
		t.Errorf("--json stderr = %q, want %q", errOut, want)
	}
	if got := identityKeysOf(t, []byte(out)); len(got) != 1 {
		t.Errorf("--json stdout must decode as the document alone: %q", out)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &doc); err != nil || len(doc) != 3 {
		t.Errorf("--json document keys = %v (err %v), want registry, models, providers only", doc, err)
	}
}

// TestPrintScoresNotesShapes pins the line shapes the command prints: a
// leading "scores: " in the problem is not doubled, an empty path drops the
// parenthesis, and notes alone print with no problem line.
func TestPrintScoresNotesShapes(t *testing.T) {
	cases := []struct {
		name string
		res  scores.Result
		want string
	}{
		{"prefixed problem", scores.Result{Path: "/p", Info: scores.Info{Problem: "scores: no file"}}, "wt-model: note: scores: no file (read /p)\n"},
		{"no path", scores.Result{Info: scores.Info{Problem: "no file"}}, "wt-model: note: scores: no file\n"},
		{"notes only", scores.Result{Path: "/p", Notes: []string{"scores: a", "scores: b"}}, "wt-model: note: scores: a\nwt-model: note: scores: b\n"},
		{"zero value", scores.Result{}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var b strings.Builder
			printScoresNotes(&b, c.res)
			if b.String() != c.want {
				t.Errorf("printed %q, want %q", b.String(), c.want)
			}
		})
	}
}

// TestModelListScoresNotesAreEscaped pins that a note, a problem and a path
// carrying a terminal control sequence print without the raw escape byte.
func TestModelListScoresNotesAreEscaped(t *testing.T) {
	h := scoresListHome(t)
	h.scoresLoad = func(*identity.Catalog) scores.Result {
		return scores.Result{
			Path:  "/tmp/\x1b[2Jscores.toml",
			Info:  scores.Info{Problem: "bad \x1b[2J file"},
			Notes: []string{"scores: note \x1b[2J here"},
		}
	}
	_, errOut, err := execWTModel(t, h, "model", "list")
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(errOut, 0x1b) {
		t.Errorf("stderr holds a raw escape byte: %q", errOut)
	}
	if !strings.Contains(errOut, `\x1b`) {
		t.Errorf("stderr should show the escape visibly: %q", errOut)
	}
}

// TestModelListSilentWhenScoresAreFine pins that a usable file with nothing
// to say prints nothing about scores.
func TestModelListSilentWhenScoresAreFine(t *testing.T) {
	h := scoresListHome(t)
	h.scoresLoad = func(*identity.Catalog) scores.Result {
		return scores.Result{Path: "/p", Usable: true, Info: scores.Info{Scorer: "modeltiers"}}
	}
	for _, args := range [][]string{{"model", "list"}, {"model", "list", "--json"}} {
		_, errOut, err := execWTModel(t, h, args...)
		if err != nil {
			t.Fatal(err)
		}
		if errOut != "" {
			t.Errorf("%v: stderr = %q, want nothing", args, errOut)
		}
	}
}

// TestModelListLoadsScoresAgainstTheLoadedCatalog pins that the scores seam
// is handed the catalog identityLoad returned, so one identity read serves
// the listing's identity keys and the scores join alike.
func TestModelListLoadsScoresAgainstTheLoadedCatalog(t *testing.T) {
	h := scoresListHome(t)
	var resolved bool
	calls := 0
	h.scoresLoad = func(cat *identity.Catalog) scores.Result {
		calls++
		if cat != nil {
			_, resolved = cat.Resolve("omlx", "Qwen3.8-27B-Instruct-MLX-6bit")
		}
		return scores.Result{}
	}
	if _, _, err := execWTModel(t, h, "model", "list"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || !resolved {
		t.Errorf("scoresLoad calls = %d, catalog resolved the listed row = %v; want 1 call and true", calls, resolved)
	}
}

// TestRealScoresLoadReportsTheScoringWarnings pins ruling R9: a [scoring]
// value the config reader refuses is one note on stderr (config.ScoringFile
// drops it and uses the default path), and a config.toml that does not parse
// is a value-free note that falls back to the default path, never a failure.
// [scoring] is read on every call, so an edit shows on the next listing.
func TestRealScoresLoadReportsTheScoringWarnings(t *testing.T) {
	modelHome(t, "")
	cfgPath := config.ProxyHomePath()
	if cfgPath == "" {
		t.Fatal("no wt-model home in the test environment")
	}
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "never-made", "scores.toml")
	t.Setenv(scores.Env, missing)

	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(cfgPath, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("[scoring]\nfile = 7\n")
	res := realScoresLoad(&identity.Catalog{})
	if len(res.Notes) == 0 || !strings.HasPrefix(res.Notes[0], "scores: ") || !strings.Contains(res.Notes[0], "[scoring] file") {
		t.Errorf("a non-string [scoring] file: notes = %q, want a leading scores: warning", res.Notes)
	}
	if res.Path != missing {
		t.Errorf("Path = %q, want the env override %q", res.Path, missing)
	}
	if res.Info.Problem == "" {
		t.Errorf("a missing scores file must stay a Problem: %+v", res.Info)
	}

	write("[scoring\nfile = \"SECRET-VALUE\"\n")
	res = realScoresLoad(&identity.Catalog{})
	if len(res.Notes) == 0 || !strings.HasPrefix(res.Notes[0], "scores: ") {
		t.Errorf("an unparseable config.toml: notes = %q, want a scores: note", res.Notes)
	}
	for _, n := range res.Notes {
		if strings.Contains(n, "SECRET-VALUE") {
			t.Errorf("a note quotes a config value: %q", n)
		}
	}

	write("[scoring]\nfile = \"" + missing + "\"\n")
	if res = realScoresLoad(&identity.Catalog{}); len(res.Notes) != 0 && strings.Contains(res.Notes[0], "[scoring]") {
		t.Errorf("a good [scoring] file still warns: %q", res.Notes)
	}
}
