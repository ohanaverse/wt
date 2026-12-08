package slotedit

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/agents"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profilehome"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
)

var update = flag.Bool("update", false, "rewrite the testdata golden files from the current output")

func ptr[T any](v T) *T { return &v }

func readTestdata(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// mustParseStore fails the test unless out parses as profiles.toml.
func mustParseStore(t *testing.T, out []byte) profiles.Store {
	t.Helper()
	st, err := profiles.ParseStore(out)
	if err != nil {
		t.Fatalf("result does not parse: %v\n%s", err, out)
	}
	return st
}

// autoCheck is the check a host caller passes: every profile's mechanisms
// must be ones its agent declares, as the session's own validation says.
func autoCheck(i int, p profiles.Profile) error {
	return profiles.ValidateEntry(i, p, func(agent string) []profiles.Mechanism {
		if pc, ok := agents.ByName(agent).(profiles.ProfileCapable); ok {
			return pc.ProfileMechanisms()
		}
		return nil
	}, nil)
}

// brokenFixture is auto_profiles.toml with one entry already invalid (a
// claude profile with a wrapper, a mechanism claude does not declare) at
// index 1.
func brokenFixture(t *testing.T) string {
	t.Helper()
	return replaceOnce(t, readTestdata(t, "auto_profiles.toml"),
		"agent = \"claude\"\nmatch = \"location\"\nlocation = \"local\"\n",
		"agent = \"claude\"\nmatch = \"location\"\nlocation = \"local\"\nwrapper = { binary = \"w\", args_template = [\"{{args}}\"] }\n")
}

// TestCheckAutoRefusesOnlyNewProblems checks that an entry already invalid in
// the file blocks no unrelated edit (the slot side's "was usable before, not
// now" rule): the master switch still flips and another entry can still be
// removed, the bad entry itself can be removed, but adding a second invalid
// entry is refused, naming the new entry's index. Otherwise one typo would
// freeze every edit until it was fixed in the same write.
func TestCheckAutoRefusesOnlyNewProblems(t *testing.T) {
	broken := brokenFixture(t)
	opts := Options{Auto: true, CheckAuto: autoCheck}

	p := setup(t, broken)
	if _, err := Apply(p, func(b []byte) ([]byte, error) { return SetEnabled(b, false) }, opts); err != nil {
		t.Fatalf("SetEnabled with an old invalid entry: %v", err)
	}
	p = setup(t, broken)
	if _, err := Apply(p, func(b []byte) ([]byte, error) { return RemoveAuto(b, 0) }, opts); err != nil {
		t.Fatalf("removing another entry (indices shift): %v", err)
	}
	p = setup(t, broken)
	if _, err := Apply(p, func(b []byte) ([]byte, error) { return RemoveAuto(b, 1) }, opts); err != nil {
		t.Fatalf("removing the invalid entry: %v", err)
	}
	if st := mustParseStore(t, mustRead(t, p)); len(st.Profiles) != 2 || st.Profiles[1].Agent != "codex" {
		t.Errorf("after removing the invalid entry: %+v", st.Profiles)
	}

	p = setup(t, broken)
	_, err := Apply(p, func(b []byte) ([]byte, error) {
		return AddAuto(b, AutoProfile{Profile: profiles.Profile{
			Agent: "opencode", Match: "location", Location: "local", Args: []string{"-x"},
		}})
	}, opts)
	if err == nil || !strings.Contains(err.Error(), `profiles.toml[3]`) || !strings.Contains(err.Error(), `does not support mechanism "args"`) {
		t.Fatalf("a second invalid entry: err = %v", err)
	}
	if strings.Contains(err.Error(), "profiles.toml[1]") {
		t.Errorf("the refusal blames the old entry too: %v", err)
	}
	assertUntouched(t, p, broken)

	// A copy of the old invalid entry is a new problem: one old entry
	// excuses one new one.
	p = setup(t, broken)
	_, err = Apply(p, func(b []byte) ([]byte, error) {
		return AddAuto(b, AutoProfile{Profile: profiles.Profile{
			Agent: "claude", Match: "location", Location: "local",
			Wrapper: &profiles.WrapperSpec{Binary: "w", ArgsTemplate: []string{"{{args}}"}},
		}})
	}, opts)
	if err == nil || !strings.Contains(err.Error(), `profiles.toml[3]`) {
		t.Fatalf("a duplicate of the invalid entry: err = %v", err)
	}
	assertUntouched(t, p, broken)
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestApplyKeepsComments runs each automatic-profile edit through Apply on a
// hand-annotated profiles.toml in the wt-model home and compares the result
// with a golden file: the file belongs to the user, so an edit changes only
// the lines it targets and every comment survives (a whole-file re-encode,
// as the retired profiles.Save did, is exactly what these editors must not
// be). It also
// checks the model-home backup: the old bytes land in <home>/backups, never
// beside the file.
func TestApplyKeepsComments(t *testing.T) {
	fixture := readTestdata(t, "auto_profiles.toml")
	cases := []struct {
		name, golden string
		edit         func([]byte) ([]byte, error)
	}{
		{"add", "auto_add.golden", func(b []byte) ([]byte, error) {
			return AddAuto(b, AutoProfile{
				Profile: profiles.Profile{
					Agent: "opencode", Match: "provider", Provider: "ollama",
					ConfigContent: map[string]any{"compaction": map[string]any{"auto": true, "reserved": 10000}},
				},
				Comment: "opencode: compaction on ollama models.",
			})
		}},
		{"set", "auto_set.golden", func(b []byte) ([]byte, error) {
			return SetAuto(b, 1, AutoPatch{
				Location:       ptr("local"),
				Env:            &map[string]string{"MAX_THINKING_TOKENS": "8192"},
				ConfigContent:  &map[string]any{},
				ConfigDefaults: &map[string]any{"permissions": map[string]any{"defaultMode": "default"}},
			})
		}},
		{"remove", "auto_remove.golden", func(b []byte) ([]byte, error) { return RemoveAuto(b, 1) }},
		{"enabled", "auto_enabled.golden", func(b []byte) ([]byte, error) { return SetEnabled(b, false) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			p := profilehome.AutoPath()
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(fixture), 0o644); err != nil {
				t.Fatal(err)
			}
			st, _ := os.Stat(p)
			bak, err := Apply(p, c.edit, Options{Auto: true, CheckAuto: autoCheck, ExpectMTime: st.ModTime()})
			if err != nil {
				t.Fatal(err)
			}
			got, _ := os.ReadFile(p)
			mustParseStore(t, got)
			if *update {
				if err := os.WriteFile(filepath.Join("testdata", c.golden), got, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if want := readTestdata(t, c.golden); string(got) != want {
				t.Errorf("result differs from %s:\n--- got ---\n%s--- want ---\n%s", c.golden, got, want)
			}
			if !strings.HasPrefix(bak, filepath.Join(config.ModelHome(), "backups", "profiles.toml.bak-")) {
				t.Errorf("backup = %q, want one under the model home's backups", bak)
			}
			if b, _ := os.ReadFile(bak); string(b) != fixture {
				t.Errorf("backup content differs: %q", b)
			}
			if m, _ := filepath.Glob(p + ".bak-*"); len(m) != 0 {
				t.Errorf("backup written beside the file: %v", m)
			}
		})
	}
}

// TestApplyGoesOnWhenThePruneFails checks that an edit of a file in the
// wt-model home is written when its backup was made but pruning the old
// backups failed: the prune is housekeeping, and refusing an edit whose
// backup is safely on disk would block every later edit until someone
// cleared the backups directory by hand.
func TestApplyGoesOnWhenThePruneFails(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	p := profilehome.AutoPath()
	dir := filepath.Join(config.ModelHome(), "backups")
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	// 20 backups, the oldest a non-empty directory no prune can remove.
	if err := os.MkdirAll(filepath.Join(dir, "profiles.toml.bak-"+base.Format("20060102-150405"), "inside"), 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < 20; i++ {
		name := "profiles.toml.bak-" + base.Add(time.Duration(i)*time.Second).Format("20060102-150405")
		if err := os.WriteFile(filepath.Join(dir, name), []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(p, []byte("enabled = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bak, err := Apply(p, func(b []byte) ([]byte, error) { return SetEnabled(b, false) }, Options{Auto: true, CheckAuto: autoCheck})
	if err != nil {
		t.Fatalf("Apply = %v, want the edit written", err)
	}
	if got, _ := os.ReadFile(p); string(got) != "enabled = false\n" {
		t.Errorf("file = %q, want the edit", got)
	}
	if b, _ := os.ReadFile(bak); string(b) != "enabled = true\n" {
		t.Errorf("backup %q = %q, want the old file", bak, b)
	}
}

// TestAddAutoRejectsUnknownMechanismViaCheck checks that Apply runs the
// caller's CheckAuto on the re-parsed result and refuses before any write: a
// claude profile with a wrapper would load and then be dropped with a
// warning at every launch, so the editor must never put one on disk.
func TestAddAutoRejectsUnknownMechanismViaCheck(t *testing.T) {
	fixture := readTestdata(t, "auto_profiles.toml")
	p := setup(t, fixture)
	_, err := Apply(p, func(b []byte) ([]byte, error) {
		return AddAuto(b, AutoProfile{Profile: profiles.Profile{
			Agent: "claude", Match: "model", Model: "ollama/x",
			Wrapper: &profiles.WrapperSpec{Binary: "w", ArgsTemplate: []string{"{{args}}"}},
		}})
	}, Options{Auto: true, CheckAuto: autoCheck})
	if err == nil || !strings.Contains(err.Error(), `does not support mechanism "wrapper"`) {
		t.Fatalf("err = %v", err)
	}
	assertUntouched(t, p, fixture)
}

// TestSetEnabledAddsLineWhenAbsent checks that the master switch is written
// as an explicit line when the file has none (an absent key means on): it
// goes above the first entry's comment block, after any file header, and an
// empty file gets the one line.
func TestSetEnabledAddsLineWhenAbsent(t *testing.T) {
	src := "# header\n\n# first\n[[profiles]]\nagent = \"codex\"\nmatch = \"location\"\nlocation = \"local\"\n"
	out, err := SetEnabled([]byte(src), false)
	if err != nil {
		t.Fatal(err)
	}
	want := "# header\n\nenabled = false\n\n# first\n[[profiles]]\nagent = \"codex\"\nmatch = \"location\"\nlocation = \"local\"\n"
	if string(out) != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
	if st := mustParseStore(t, out); st.Enabled || len(st.Profiles) != 1 {
		t.Errorf("store = %+v", st)
	}
	out, err = SetEnabled(nil, true)
	if err != nil || string(out) != "enabled = true\n" {
		t.Errorf("empty file: %q, %v", out, err)
	}
}

// TestSetEnabledEditsTheOneLineInPlace carries over the regression locks of
// the session's retired `wt profile on|off` (which had its own line editor):
// an existing enabled line is switched in place whatever follows its value (a
// trailing comment, bare trailing whitespace, a CRLF ending), so the result
// has exactly one enabled key and parses; every other byte, comments and
// entries included, is kept. A second enabled line (the old bug) is a
// duplicate key the next load rejects.
func TestSetEnabledEditsTheOneLineInPlace(t *testing.T) {
	const entry = "[[profiles]]\nagent = \"claude\"\nmatch = \"location\"\nlocation = \"local\"\n"
	for _, tc := range []struct{ name, src, want string }{
		{"comments and entries kept",
			"enabled = true\n\n# my own hand-written comment\n" + entry + "env = { MY_OWN_KEY = \"my-own-value\" }\n",
			"enabled = false\n\n# my own hand-written comment\n" + entry + "env = { MY_OWN_KEY = \"my-own-value\" }\n"},
		{"trailing comment", "enabled = true  # keep local profiles on\n\n" + entry, "enabled = false  # keep local profiles on\n\n" + entry},
		{"trailing whitespace", "enabled = true  \n\n" + entry, "enabled = false  \n\n" + entry},
		{"crlf", strings.ReplaceAll("enabled = true\n\n"+entry, "\n", "\r\n"), strings.ReplaceAll("enabled = false\n\n"+entry, "\n", "\r\n")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := SetEnabled([]byte(tc.src), false)
			if err != nil {
				t.Fatal(err)
			}
			if string(out) != tc.want {
				t.Errorf("got  %q\nwant %q", out, tc.want)
			}
			if st := mustParseStore(t, out); st.Enabled || len(st.Profiles) != 1 {
				t.Errorf("store = %+v, want off with the one entry", st)
			}
		})
	}
}

// TestAutoEditsRefuseWhatTheyCannotFollow checks the editor's refusals: an
// index past the entries, a value spanning lines (a multi-line array), a key
// written as a sub-table, and entries written as an inline array (no
// [[profiles]] header to anchor an index) — each is left for a hand edit
// rather than guessed at.
func TestAutoEditsRefuseWhatTheyCannotFollow(t *testing.T) {
	fixture := readTestdata(t, "auto_profiles.toml")
	if _, err := RemoveAuto([]byte(fixture), 3); err == nil {
		t.Error("index 3 of 3 entries: want refusal")
	}
	if _, err := SetAuto([]byte(fixture), -1, AutoPatch{Agent: ptr("x")}); err == nil {
		t.Error("index -1: want refusal")
	}
	multi := "[[profiles]]\nagent = \"codex\"\nmatch = \"location\"\nlocation = \"local\"\nargs = [\n  \"-c\",\n]\n"
	if _, err := SetAuto([]byte(multi), 0, AutoPatch{Args: &[]string{"x"}}); err == nil {
		t.Error("multi-line args: want refusal")
	}
	sub := "[[profiles]]\nagent = \"codex\"\nmatch = \"location\"\nlocation = \"local\"\n[profiles.env]\nK = \"v\"\n"
	if _, err := SetAuto([]byte(sub), 0, AutoPatch{Env: &map[string]string{"K": "w"}}); err == nil {
		t.Error("env as a sub-table: want refusal")
	}
	inline := "profiles = [{ agent = \"codex\", match = \"location\", location = \"local\" }]\n"
	if _, err := RemoveAuto([]byte(inline), 0); err == nil {
		t.Error("inline array of profiles: want refusal")
	}
	if _, err := AddAuto(nil, AutoProfile{Profile: profiles.Profile{Agent: "codex"}}); err == nil {
		t.Error("empty match: want refusal")
	}
}

// TestSetAutoWrapperAndArgs checks the remaining patch fields: a wrapper is
// written as an inline table in its own field order and removed with
// UnsetWrapper, args as a one-line array; the result reads back as the
// profile the patch describes.
func TestSetAutoWrapperAndArgs(t *testing.T) {
	src := "[[profiles]]\nagent = \"pi\"\nmatch = \"location\"\nlocation = \"local\"\nwrapper = { binary = \"a\", args_template = [\"{{args}}\"] }\n"
	out, err := SetAuto([]byte(src), 0, AutoPatch{UnsetWrapper: true, Args: &[]string{"--x", `q"t`}, Match: ptr("model"), Location: ptr(""), Model: ptr("ollama/m")})
	if err != nil {
		t.Fatal(err)
	}
	want := "[[profiles]]\nagent = \"pi\"\nmatch = \"model\"\nmodel = \"ollama/m\"\nargs = [\"--x\", \"q\\\"t\"]\n"
	if string(out) != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
	out, err = SetAuto(out, 0, AutoPatch{Wrapper: &profiles.WrapperSpec{Binary: "b", ArgsTemplate: []string{"--", "{{args}}"}}})
	if err != nil {
		t.Fatal(err)
	}
	st := mustParseStore(t, out)
	if w := st.Profiles[0].Wrapper; w == nil || w.Binary != "b" || len(w.ArgsTemplate) != 2 {
		t.Errorf("wrapper = %+v\n%s", w, out)
	}
	if !strings.Contains(string(out), `wrapper = { binary = "b", args_template = ["--", "{{args}}"] }`) {
		t.Errorf("wrapper line:\n%s", out)
	}
}

// TestApplyAutoRefusesNewUnknownKey checks the automatic file's unknown-key
// rule, the twin of the slot file's: wt warns about unknown keys at load, so
// an edit may never add one, while one already there blocks nothing.
func TestApplyAutoRefusesNewUnknownKey(t *testing.T) {
	fixture := readTestdata(t, "auto_profiles.toml")
	p := setup(t, fixture)
	_, err := Apply(p, replace(`agent = "codex"`, "agent = \"codex\"\nbogus = 1"), Options{Auto: true})
	if err == nil || !strings.Contains(err.Error(), "unknown keys") {
		t.Fatalf("err = %v", err)
	}
	assertUntouched(t, p, fixture)

	withUnknown := "bogus = 1\n" + fixture
	p = setup(t, withUnknown)
	if _, err := Apply(p, func(b []byte) ([]byte, error) { return SetEnabled(b, false) }, Options{Auto: true}); err != nil {
		t.Fatalf("a pre-existing unknown key must not block an edit: %v", err)
	}
}

// TestApplyAutoRefusesUnparseableResult checks that an automatic edit whose
// text no longer parses is refused before the file or a backup is touched.
func TestApplyAutoRefusesUnparseableResult(t *testing.T) {
	fixture := readTestdata(t, "auto_profiles.toml")
	p := setup(t, fixture)
	_, err := Apply(p, replace("[[profiles]]", "[[profiles]"), Options{Auto: true})
	if err == nil || errors.Is(err, ErrChanged) {
		t.Fatalf("err = %v", err)
	}
	assertUntouched(t, p, fixture)
}
