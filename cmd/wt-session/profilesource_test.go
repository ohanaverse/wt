package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelclient"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
)

// srcAutoText is an automatic profile a test serves or writes: claude on one
// model gets an env var. It passes Validate.
const srcAutoText = `
[[profiles]]
agent = "claude"
match = "location"
location = "local"
env = { SRC_TEST = "1" }
`

// srcSlotText is one usable slot profile.
const srcSlotText = `
[[profile]]
name    = "mixed"
agent   = "claude"
default = "opus"

[profile.slots]
opus = "openrouter/a"
`

// writeLocalProfileFiles writes the session's own profiles.toml and
// slot-profiles.toml in the current config home; an empty body writes no
// file.
func writeLocalProfileFiles(t *testing.T, auto, slots string) {
	t.Helper()
	dir := config.Dir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if auto != "" {
		if err := os.WriteFile(filepath.Join(dir, "profiles.toml"), []byte(auto), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if slots != "" {
		if err := os.WriteFile(filepath.Join(dir, "slot-profiles.toml"), []byte(slots), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// lazyProfileApp is pointAtFake's app with its profile state left to the
// source, as newApp leaves it.
func lazyProfileApp(t *testing.T, f *fakeModelServer) *app {
	t.Helper()
	a := pointAtFake(t, f, "")
	a.profilesLazy = true
	return a
}

// notesWith counts the notes that contain sub.
func notesWith(notes []string, sub string) int {
	n := 0
	for _, s := range notes {
		if strings.Contains(s, sub) {
			n++
		}
	}
	return n
}

// TestSourceServerWins_LocalFilesUnread verifies that with a model server
// answering, its copy is the one source: the local files (here malformed, so
// a read would show) are not parsed, one note names `wt-model profile import`,
// a second ask makes no second request, and the answer is cached for that
// server. Two live sources for one session is an anti-goal of the design.
func TestSourceServerWins_LocalFilesUnread(t *testing.T) {
	f := newFakeModelServer(t)
	f.Profiles = &modelapi.ProfileDoc{ProfilesVersion: 1, Automatic: modelapi.ProfileFile{Text: srcAutoText}, Slots: modelapi.ProfileFile{Text: srcSlotText}, Problems: []string{}}
	a := lazyProfileApp(t, f)
	writeLocalProfileFiles(t, "[[profiles\n", "[[profile\n")
	stderr := captureStderr(t)

	src := a.profileSource(context.Background())
	if src.Origin != "server" || src.Stale || string(src.Auto) != srcAutoText || string(src.Slots) != srcSlotText {
		t.Fatalf("source = %+v, want the server's text, not stale", src)
	}
	if n := notesWith(src.Notes, "wt-model profile import"); n != 1 || len(src.Notes) != 1 {
		t.Errorf("notes = %q, want exactly one naming wt-model profile import", src.Notes)
	}
	a.profileSource(context.Background())
	if n := f.count("GET /control/v1/profiles"); n != 1 {
		t.Errorf("profile requests = %d, want 1 per command", n)
	}
	if strings.Count(stderr.String(), "wt-model profile import") != 1 {
		t.Errorf("stderr = %q, want the import note printed once", stderr.String())
	}
	pp := a.profileState()
	if pp.loadErr != nil || pp.validateErr != nil || len(pp.store.Profiles) != 1 {
		t.Errorf("profile state = %+v, want the server's one profile (the malformed local file unread)", pp)
	}
	checks, _, serr := a.slotState()
	if serr != nil || len(checks) != 1 {
		t.Errorf("slot state = %+v, %v; want the server's one slot profile", checks, serr)
	}
	c, ok := profiles.ReadCache(f.URL)
	if !ok || c.Automatic != srcAutoText || c.Slots != srcSlotText {
		t.Errorf("cache = %+v, %v; want the fetched document", c, ok)
	}
}

// TestSourceFallsBackToCacheWhenUnreachable_Stale verifies a server that does
// not answer costs the launch nothing but freshness: the last copy fetched
// from that server is used, marked stale, one note says so, and `wt profile
// list` names the origin and the stale label.
func TestSourceFallsBackToCacheWhenUnreachable_Stale(t *testing.T) {
	f := newFakeModelServer(t)
	a := lazyProfileApp(t, f)
	if err := profiles.WriteCache(profiles.Cache{URL: f.URL, Automatic: srcAutoText, Slots: srcSlotText}); err != nil {
		t.Fatal(err)
	}
	f.Close()
	captureStderr(t)

	src := a.profileSource(context.Background())
	if src.Origin != "cache" || !src.Stale || string(src.Auto) != srcAutoText || string(src.Slots) != srcSlotText {
		t.Fatalf("source = %+v, want the cached copy, stale", src)
	}
	if notesWith(src.Notes, "stale") != 1 {
		t.Errorf("notes = %q, want one stale note", src.Notes)
	}
	out, err := runProfileCmd(t, a, "list")
	if err != nil {
		t.Fatalf("profile list: %v", err)
	}
	if !strings.Contains(out, "cached copy") || !strings.Contains(out, "stale") {
		t.Errorf("profile list = %q, want the origin and the stale label", out)
	}
}

// TestSourceIgnoresCacheForOtherURL verifies a cached copy fetched from
// another server is never used: the session is unprofiled instead.
func TestSourceIgnoresCacheForOtherURL(t *testing.T) {
	f := newFakeModelServer(t)
	a := lazyProfileApp(t, f)
	if err := profiles.WriteCache(profiles.Cache{URL: "http://127.0.0.1:1", Automatic: srcAutoText, Slots: srcSlotText}); err != nil {
		t.Fatal(err)
	}
	f.Close()
	captureStderr(t)

	src := a.profileSource(context.Background())
	if src.Origin != "none" || len(src.Auto) != 0 || len(src.Slots) != 0 {
		t.Fatalf("source = %+v, want none: another server's copy is ignored", src)
	}
}

// TestSource404ReadsLocalOnce verifies a server older than the endpoint (404
// not_found) is the one server-mode case that reads this machine's files:
// once per command, with one note.
func TestSource404ReadsLocalOnce(t *testing.T) {
	f := newFakeModelServer(t)
	f.ProfilesCode = modelapi.CodeNotFound
	a := lazyProfileApp(t, f)
	writeLocalProfileFiles(t, srcAutoText, srcSlotText)
	captureStderr(t)

	src := a.profileSource(context.Background())
	if src.Origin != "local" || src.Stale || string(src.Auto) != srcAutoText || string(src.Slots) != srcSlotText {
		t.Fatalf("source = %+v, want the local files", src)
	}
	if notesWith(src.Notes, "cannot serve profiles") != 1 || len(src.Notes) != 1 {
		t.Errorf("notes = %q, want one note that the server cannot serve profiles", src.Notes)
	}
	a.profileSource(context.Background())
	if n := f.count("GET /control/v1/profiles"); n != 1 {
		t.Errorf("profile requests = %d, want 1", n)
	}
	if _, ok := profiles.ReadCache(f.URL); ok {
		t.Error("a 404 wrote the cache; only a served document may")
	}
}

// TestSourceNativeReadsLocal verifies native mode (no model server) reads the
// local files exactly as before, with nothing to say about it.
func TestSourceNativeReadsLocal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	writeLocalProfileFiles(t, srcAutoText, srcSlotText)
	if err := os.WriteFile(filepath.Join(config.Dir(), "config.toml"), []byte("[model-server]\nmode = \"native\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &app{hooks: testHooks(), profilesLazy: true}
	// The mode must be native specifically: any other refusal of the server
	// setting would also reach no server, and it must not read local files.
	if _, err := a.buildModels(""); !modelclient.IsNativeMode(err) {
		t.Fatalf("buildModels = %v, want the native-mode answer", err)
	}

	src := a.profileSource(context.Background())
	if src.Origin != "local" || src.Stale || len(src.Notes) != 0 || string(src.Auto) != srcAutoText || string(src.Slots) != srcSlotText {
		t.Fatalf("source = %+v, want the local files and no note", src)
	}
}

// TestSourceUnsetModeReadsLocal verifies a machine with no mode chosen at all
// (nothing configured) reads its own files, as native does: there is no
// server whose copy could be the profiles.
func TestSourceUnsetModeReadsLocal(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	writeLocalProfileFiles(t, srcAutoText, srcSlotText)
	a := &app{hooks: testHooks(), profilesLazy: true}
	if _, err := a.buildModels(""); !modelclient.IsModeUnset(err) {
		t.Fatalf("buildModels = %v, want the mode-unset answer", err)
	}
	src := a.profileSource(context.Background())
	if src.Origin != "local" || string(src.Auto) != srcAutoText || string(src.Slots) != srcSlotText {
		t.Fatalf("source = %+v, want the local files", src)
	}
}

// TestSourceBrokenServerSettingNeverReadsLocal verifies a server mode whose
// setting cannot be used (here remote with a url and no token) never reads
// this machine's files: the spec allows that only for a 404. It uses the
// cached copy of the server the setting names (stale, saying the setting is
// the problem), else no profiles at all.
func TestSourceBrokenServerSettingNeverReadsLocal(t *testing.T) {
	const url = "http://127.0.0.1:9"
	for _, cached := range []bool{false, true} {
		t.Run(fmt.Sprintf("cached=%v", cached), func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			t.Setenv("WT_MODEL_TOKEN", "")
			t.Setenv("WT_MODEL_TOKEN_FILE", "")
			t.Setenv("WT_MODEL_URL", "")
			writeLocalProfileFiles(t, srcAutoText, srcSlotText)
			if err := os.WriteFile(filepath.Join(config.Dir(), "config.toml"), []byte("[model-server]\nmode = \"remote\"\nurl = \""+url+"\"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if cached {
				if err := profiles.WriteCache(profiles.Cache{URL: url, Slots: "# cached\n"}); err != nil {
					t.Fatal(err)
				}
			}
			a := &app{hooks: testHooks(), profilesLazy: true}
			if _, err := a.buildModels(""); err == nil || modelclient.IsNativeMode(err) || modelclient.IsModeUnset(err) {
				t.Fatalf("buildModels = %v, want a refused server setting", err)
			}
			captureStderr(t)
			src := a.profileSource(context.Background())
			if string(src.Auto) == srcAutoText || string(src.Slots) == srcSlotText || src.Origin == "local" {
				t.Fatalf("source = %+v: this machine's files were read", src)
			}
			wantOrigin, wantLine := "none", "profiles from: none (the model server setting is not usable and no copy is cached)"
			if cached {
				wantOrigin, wantLine = "cache", "profiles from: the cached copy of the model server's profiles (stale: the model server setting is not usable)"
				if string(src.Slots) != "# cached\n" || !src.Stale {
					t.Errorf("source = %+v, want the cached copy, stale", src)
				}
			}
			if src.Origin != wantOrigin || notesWith(src.Notes, "setting is not usable") != 1 {
				t.Errorf("origin %q, notes %q; want %q and one note naming the setting", src.Origin, src.Notes, wantOrigin)
			}
			a.ensureProfiles()
			if got := a.profileOriginLine(); got != wantLine {
				t.Errorf("origin line = %q, want %q", got, wantLine)
			}
		})
	}
}

// TestSourceVersionZeroIsSkew verifies only profiles_version 1 is read: a
// document claiming 0 (an empty or broken answer) is skew like a newer one,
// so the stale cached copy is used and the cache is never overwritten with it.
func TestSourceVersionZeroIsSkew(t *testing.T) {
	f := newFakeModelServer(t)
	f.Profiles = &modelapi.ProfileDoc{ProfilesVersion: 0, Automatic: modelapi.ProfileFile{Text: "zero = 1\n"}, Problems: []string{}}
	a := lazyProfileApp(t, f)
	if err := profiles.WriteCache(profiles.Cache{URL: f.URL, Automatic: srcAutoText}); err != nil {
		t.Fatal(err)
	}
	captureStderr(t)
	src := a.profileSource(context.Background())
	if src.Origin != "cache" || !src.Stale || string(src.Auto) != srcAutoText {
		t.Fatalf("source = %+v, want the cached copy", src)
	}
	if notesWith(src.Notes, "profiles_version 0") != 1 {
		t.Errorf("notes = %q, want one naming profiles_version 0", src.Notes)
	}
	if c, _ := profiles.ReadCache(f.URL); c.Automatic != srcAutoText {
		t.Errorf("cache = %+v, want it left alone", c)
	}
}

// TestStaleWordingSaysWhetherTheServerAnswered verifies the stale note and
// the origin line tell "the server did not answer" (try again later) from
// "it answered with something this wt cannot use" (update wt, or the server):
// the two need different fixes, so one wording for both misleads.
func TestStaleWordingSaysWhetherTheServerAnswered(t *testing.T) {
	for _, tc := range []struct {
		name               string
		setup              func(f *fakeModelServer)
		note, line, notSay string
	}{
		{"no answer", func(f *fakeModelServer) { f.Close() },
			"the model server did not answer for profiles",
			"profiles from: the cached copy of the model server's profiles (stale: the model server did not answer)",
			"could not be used"},
		{"newer document", func(f *fakeModelServer) {
			f.Profiles = &modelapi.ProfileDoc{ProfilesVersion: 2, Problems: []string{}}
		},
			"the model server answered, but not with profiles this wt can use",
			"profiles from: the cached copy of the model server's profiles (stale: the model server's answer could not be used)",
			"did not answer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeModelServer(t)
			a := lazyProfileApp(t, f)
			if err := profiles.WriteCache(profiles.Cache{URL: f.URL, Automatic: srcAutoText}); err != nil {
				t.Fatal(err)
			}
			tc.setup(f)
			captureStderr(t)
			src := a.profileSource(context.Background())
			if notesWith(src.Notes, tc.note) != 1 || notesWith(src.Notes, tc.notSay) != 0 {
				t.Errorf("notes = %q, want one with %q and none with %q", src.Notes, tc.note, tc.notSay)
			}
			a.ensureProfiles()
			if got := a.profileOriginLine(); got != tc.line {
				t.Errorf("origin line = %q, want %q", got, tc.line)
			}
		})
	}
}

// TestUnauthorizedIsAnAnswerNotAnOutage pins how a 401 (the server refused
// the session's token) is classified: the server answered, so it is the
// bad-answer case (stale cached copy, the note and origin line say the
// answer could not be used), never "did not answer", which would send the
// user to wait for a server that is up and needs the token fixed.
func TestUnauthorizedIsAnAnswerNotAnOutage(t *testing.T) {
	f := newFakeModelServer(t)
	a := lazyProfileApp(t, f)
	if err := profiles.WriteCache(profiles.Cache{URL: f.URL, Automatic: srcAutoText}); err != nil {
		t.Fatal(err)
	}
	f.Status = http.StatusUnauthorized
	captureStderr(t)
	src := a.profileSource(context.Background())
	if src.Origin != "cache" || !src.Stale || src.Why != whyBadAnswer {
		t.Fatalf("source = %+v, want the stale cached copy, why %q", src, whyBadAnswer)
	}
	if notesWith(src.Notes, "answered, but not with profiles this wt can use") != 1 || notesWith(src.Notes, "did not answer") != 0 {
		t.Errorf("notes = %q, want the answered-but-unusable lead", src.Notes)
	}
}

// TestNoneOriginLineSaysWhy verifies the `none` origin line says why there
// are no profiles in the same two words: a server that did not answer, or
// one whose answer could not be used, with no cached copy either way.
func TestNoneOriginLineSaysWhy(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(f *fakeModelServer)
		line  string
	}{
		{"no answer", func(f *fakeModelServer) { f.Close() }, "profiles from: none (the model server did not answer and no copy is cached)"},
		{"bad answer", func(f *fakeModelServer) { f.Profiles = &modelapi.ProfileDoc{ProfilesVersion: 2, Problems: []string{}} },
			"profiles from: none (the model server's answer could not be used and no copy is cached)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeModelServer(t)
			a := lazyProfileApp(t, f)
			tc.setup(f)
			captureStderr(t)
			out, err := runProfileCmd(t, a, "list")
			if err != nil {
				t.Fatalf("profile list: %v", err)
			}
			if first, _, _ := strings.Cut(out, "\n"); first != tc.line {
				t.Errorf("first line = %q, want %q\n%s", first, tc.line, out)
			}
		})
	}
}

// TestLocalOriginLineInNativeMode verifies `wt profile list` in native mode
// starts with the local origin line, so a user can tell this machine's files
// from the server's copy.
func TestLocalOriginLineInNativeMode(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	writeLocalProfileFiles(t, srcAutoText, "")
	if err := os.WriteFile(filepath.Join(config.Dir(), "config.toml"), []byte("[model-server]\nmode = \"native\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &app{hooks: testHooks(), profilesLazy: true}
	out, err := runProfileCmd(t, a, "list")
	if err != nil {
		t.Fatalf("profile list: %v", err)
	}
	if first, _, _ := strings.Cut(out, "\n"); first != "profiles from: this machine's files" {
		t.Errorf("first line = %q\n%s", first, out)
	}
}

// TestImportNoteNamesOnlyTheFilesThatExist verifies the note about ignored
// local files names exactly the files present (by path), says they can be
// removed once imported, and is absent when there is no local file: a note
// about a file that is not there sends the user looking for nothing.
func TestImportNoteNamesOnlyTheFilesThatExist(t *testing.T) {
	for _, tc := range []struct {
		name        string
		auto, slots string
	}{
		{"none", "", ""},
		{"slots only", "", srcSlotText},
		{"auto only", srcAutoText, ""},
		{"both", srcAutoText, srcSlotText},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeModelServer(t)
			a := lazyProfileApp(t, f)
			writeLocalProfileFiles(t, tc.auto, tc.slots)
			captureStderr(t)
			src := a.profileSource(context.Background())
			if tc.auto == "" && tc.slots == "" {
				if len(src.Notes) != 0 {
					t.Errorf("notes = %q, want none with no local file", src.Notes)
				}
				return
			}
			if len(src.Notes) != 1 {
				t.Fatalf("notes = %q, want the one import note", src.Notes)
			}
			n := src.Notes[0]
			if !strings.Contains(n, "wt-model profile import") || !strings.Contains(n, "removed") {
				t.Errorf("note = %q, want the import command and that the files can be removed", n)
			}
			// A session machine that is not the host has no wt-model home to
			// import into: the note says to copy the files there and import
			// them with --from.
			if !strings.Contains(n, "copy") || !strings.Contains(n, "to the model host") || !strings.Contains(n, "wt-model profile import --from DIR") {
				t.Errorf("note = %q, want it to say to copy the files to the host and run 'wt-model profile import --from DIR' there", n)
			}
			if strings.Contains(n, "\n") {
				t.Errorf("note = %q, want one line", n)
			}
			if got := strings.Contains(n, profiles.Path()); got != (tc.auto != "") {
				t.Errorf("note = %q: names %s = %v, want %v", n, profiles.Path(), got, tc.auto != "")
			}
			if got := strings.Contains(n, profiles.SlotPath()); got != (tc.slots != "") {
				t.Errorf("note = %q: names %s = %v, want %v", n, profiles.SlotPath(), got, tc.slots != "")
			}
		})
	}
}

// TestParseErrorsNameTheFileOnce verifies a profile file that does not parse
// is named once in the error, whichever copy it is: the server's two files
// (`wt profile list`'s error and slot section) and this machine's
// profiles.toml in native mode (`wt profile status`). A name said twice
// ("profiles.toml: parse profiles.toml: ...") reads as two files.
func TestParseErrorsNameTheFileOnce(t *testing.T) {
	t.Run("server", func(t *testing.T) {
		f := newFakeModelServer(t)
		f.Profiles = &modelapi.ProfileDoc{ProfilesVersion: 1, Automatic: modelapi.ProfileFile{Text: "[[profiles\n"}, Slots: modelapi.ProfileFile{Text: "[[profile\n"}, Problems: []string{}}
		a := lazyProfileApp(t, f)
		captureStderr(t)
		out, err := runProfileCmd(t, a, "list")
		if err == nil || strings.Count(err.Error(), "profiles.toml") != 1 || !strings.Contains(err.Error(), "the model server's profiles.toml") {
			t.Errorf("err = %v, want the server's profiles.toml named once", err)
		}
		slotLine := ""
		for _, l := range strings.Split(out, "\n") {
			if strings.HasPrefix(l, "slot profiles:") {
				slotLine = l
			}
		}
		if strings.Count(slotLine, "slot-profiles.toml") != 1 || !strings.Contains(slotLine, "the model server's slot-profiles.toml") {
			t.Errorf("slot line = %q, want the server's slot-profiles.toml named once\n%s", slotLine, out)
		}
		pp := a.profileState()
		if line := pp.errText(pp.loadErr); strings.Count(line, "profiles.toml") != 1 {
			t.Errorf("launch warning text = %q, want profiles.toml named once", line)
		}
	})
	t.Run("native", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		writeLocalProfileFiles(t, "[[profiles\n", "")
		if err := os.WriteFile(filepath.Join(config.Dir(), "config.toml"), []byte("[model-server]\nmode = \"native\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		a := &app{hooks: testHooks(), profilesLazy: true}
		_, err := runProfileCmd(t, a, "status")
		if err == nil || strings.Count(err.Error(), "profiles.toml") != 1 {
			t.Errorf("err = %v, want profiles.toml named once", err)
		}
	})
}

// TestValidateErrorTextNamesTheFile verifies a validation error, which does
// not name its file, gets the file prefixed in the launch and smoke warning,
// so errText does not drop the name while fixing the double one.
func TestValidateErrorTextNamesTheFile(t *testing.T) {
	pp := &precomputedProfiles{validateErr: errors.New("profile 1: bad match"), file: "the model server's profiles.toml"}
	if got := pp.errText(pp.validateErr); got != "the model server's profiles.toml: profile 1: bad match" {
		t.Errorf("errText = %q", got)
	}
}

// TestProfilesOffIsSaidByStatusAndList verifies `wt profile status` and
// `list` say when WT_PROFILES=off switches the automatic profiles off for
// this run, and say nothing of it otherwise: without it, "profiles: off"
// would send the user to the host's file, which says on.
func TestProfilesOffIsSaidByStatusAndList(t *testing.T) {
	for _, env := range []string{"", "off"} {
		t.Run("WT_PROFILES="+env, func(t *testing.T) {
			t.Setenv("WT_PROFILES", env)
			f := newFakeModelServer(t)
			f.Profiles = &modelapi.ProfileDoc{ProfilesVersion: 1, Automatic: modelapi.ProfileFile{Text: srcAutoText}, Problems: []string{}}
			a := lazyProfileApp(t, f)
			captureStderr(t)
			status, err := runProfileCmd(t, a, "status")
			if err != nil {
				t.Fatal(err)
			}
			list, err := runProfileCmd(t, a, "list")
			if err != nil {
				t.Fatal(err)
			}
			want := "profiles: on\n"
			if env == "off" {
				want = "profiles: off (WT_PROFILES=off for this run)\n"
			}
			if status != want {
				t.Errorf("status = %q, want %q", status, want)
			}
			if got := strings.Contains(list, "WT_PROFILES=off"); got != (env == "off") {
				t.Errorf("list names WT_PROFILES=off = %v, want %v\n%s", got, env == "off", list)
			}
		})
	}
}

// TestSourceNoCacheNoServerIsUnprofiledWithWarning verifies no server and no
// copy is an unprofiled launch with one warning, never a failure: the state
// is profiles on, none defined, no slot rows, no error.
func TestSourceNoCacheNoServerIsUnprofiledWithWarning(t *testing.T) {
	f := newFakeModelServer(t)
	a := lazyProfileApp(t, f)
	f.Close()
	captureStderr(t)

	src := a.profileSource(context.Background())
	if src.Origin != "none" || notesWith(src.Notes, "warning") != 1 {
		t.Fatalf("source = %+v, want none with one warning", src)
	}
	pp := a.profileState()
	if pp.loadErr != nil || pp.validateErr != nil || !pp.store.Enabled || len(pp.store.Profiles) != 0 {
		t.Errorf("profile state = %+v, want on with no profiles", pp)
	}
	checks, unknown, err := a.slotState()
	if checks != nil || unknown != nil || err != nil {
		t.Errorf("slot state = %v %v %v, want nothing", checks, unknown, err)
	}
}

// TestSourceVersionSkewTreatedAsGone verifies a document of a newer
// profiles_version than this wt reads is not parsed: it is skew, so the cached
// copy (stale) is used with a note, and the cache is not overwritten.
func TestSourceVersionSkewTreatedAsGone(t *testing.T) {
	f := newFakeModelServer(t)
	f.Profiles = &modelapi.ProfileDoc{ProfilesVersion: 2, Automatic: modelapi.ProfileFile{Text: "new = 1\n"}, Problems: []string{}}
	a := lazyProfileApp(t, f)
	if err := profiles.WriteCache(profiles.Cache{URL: f.URL, Automatic: srcAutoText}); err != nil {
		t.Fatal(err)
	}
	captureStderr(t)

	src := a.profileSource(context.Background())
	if src.Origin != "cache" || !src.Stale || string(src.Auto) != srcAutoText {
		t.Fatalf("source = %+v, want the cached copy", src)
	}
	if notesWith(src.Notes, "profiles_version 2") != 1 {
		t.Errorf("notes = %q, want one naming profiles_version 2", src.Notes)
	}
	if c, _ := profiles.ReadCache(f.URL); c.Automatic != srcAutoText {
		t.Errorf("cache = %+v, want it left alone", c)
	}
}

// TestWTProfilesOffSkipsAutomatic verifies WT_PROFILES=off switches the
// automatic profiles off for the run (a matching profile does not apply) and
// leaves the slot profiles listed: it is a per-machine debugging switch, not
// a way to hide the picker's profile rows.
func TestWTProfilesOffSkipsAutomatic(t *testing.T) {
	model := config.Model{ID: "ollama/x", Location: config.LocationLocal}
	for _, tc := range []struct {
		env   string
		match bool
	}{{"", true}, {"off", false}} {
		t.Run("WT_PROFILES="+tc.env, func(t *testing.T) {
			t.Setenv("WT_PROFILES", tc.env)
			f := newFakeModelServer(t)
			f.Profiles = &modelapi.ProfileDoc{ProfilesVersion: 1, Automatic: modelapi.ProfileFile{Text: srcAutoText}, Slots: modelapi.ProfileFile{Text: srcSlotText}, Problems: []string{}}
			a := lazyProfileApp(t, f)
			captureStderr(t)
			_, matched, err := resolveLaunchProfile("claude", model, &config.Config{}, a.profileState())
			if err != nil || matched != tc.match {
				t.Errorf("matched = %v, %v; want %v", matched, err, tc.match)
			}
			if checks, _, _ := a.slotState(); len(checks) != 1 {
				t.Errorf("slot checks = %d, want 1 whatever WT_PROFILES says", len(checks))
			}
		})
	}
}

// TestMissingFileSemanticsKept verifies a server holding neither file (empty
// text) gives what a machine with no files gave: automatic profiles on with
// none defined, and no slot rows, with no error.
func TestMissingFileSemanticsKept(t *testing.T) {
	f := newFakeModelServer(t)
	f.Profiles = &modelapi.ProfileDoc{ProfilesVersion: 1, Problems: []string{}}
	a := lazyProfileApp(t, f)
	captureStderr(t)
	pp := a.profileState()
	if pp.loadErr != nil || !pp.store.Enabled || len(pp.store.Profiles) != 0 {
		t.Errorf("profile state = %+v, want Enabled with none", pp)
	}
	checks, unknown, err := a.slotState()
	if checks != nil || unknown != nil || err != nil {
		t.Errorf("slot state = %v %v %v, want no rows", checks, unknown, err)
	}
}

// TestResetModelCachesRereadsTheProfiles verifies resetModelCaches also
// forgets the profiles read from the model server: the first-run gate calls
// it after wt config may have changed the mode, and a source read before
// that (from another server, or this machine's files under the old mode)
// would otherwise launch with profiles from the wrong place.
func TestResetModelCachesRereadsTheProfiles(t *testing.T) {
	f := newFakeModelServer(t)
	f.Profiles = &modelapi.ProfileDoc{ProfilesVersion: 1, Automatic: modelapi.ProfileFile{Text: srcAutoText}, Problems: []string{}}
	a := lazyProfileApp(t, f)
	captureStderr(t)
	if pp := a.profileState(); len(pp.store.Profiles) != 1 {
		t.Fatalf("first read: %+v, want the server's one profile", pp.store)
	}
	f.Profiles = &modelapi.ProfileDoc{ProfilesVersion: 1, Problems: []string{}}
	a.resetModelCaches()
	if pp := a.profileState(); len(pp.store.Profiles) != 0 {
		t.Errorf("after reset: %+v, want the server's new (empty) copy", pp.store)
	}
	if n := f.count("GET /control/v1/profiles"); n != 2 {
		t.Errorf("profile requests = %d, want 2 (one per read)", n)
	}
}

// TestReadProblemKeepsTheCachedCopy verifies a served document that carries
// a read problem for either file (the host could not read it, so its text
// is empty) is used but not cached: caching it would replace a good cached
// copy with an empty or partial one, which the next launch without a server
// answer would then use. A parse problem keeps the file's text, so that
// document is cached as served.
func TestReadProblemKeepsTheCachedCopy(t *testing.T) {
	for _, tc := range []struct {
		name      string
		doc       modelapi.ProfileDoc
		wantCache string // the cached Automatic text afterwards
	}{
		{"read problem, automatic", modelapi.ProfileDoc{ProfilesVersion: 1, Slots: modelapi.ProfileFile{Text: srcSlotText},
			Problems: []string{"profiles.toml: open profiles.toml: permission denied"}}, srcAutoText},
		{"read problem, slots", modelapi.ProfileDoc{ProfilesVersion: 1, Automatic: modelapi.ProfileFile{Text: "enabled = false\n"},
			Problems: []string{"slot-profiles.toml: read slot-profiles.toml: is a directory"}}, srcAutoText},
		{"parse problem", modelapi.ProfileDoc{ProfilesVersion: 1, Automatic: modelapi.ProfileFile{Text: "[[profiles\n"},
			Problems: []string{"profiles.toml: not valid TOML: line 1: unexpected EOF"}}, "[[profiles\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeModelServer(t)
			doc := tc.doc
			f.Profiles = &doc
			a := lazyProfileApp(t, f)
			if err := profiles.WriteCache(profiles.Cache{URL: f.URL, Automatic: srcAutoText, Slots: srcSlotText}); err != nil {
				t.Fatal(err)
			}
			captureStderr(t)
			src := a.profileSource(context.Background())
			if src.Origin != "server" || string(src.Auto) != doc.Automatic.Text {
				t.Errorf("source = %+v, want the served document", src)
			}
			if c, _ := profiles.ReadCache(f.URL); c.Automatic != tc.wantCache {
				t.Errorf("cached automatic = %q, want %q", c.Automatic, tc.wantCache)
			}
		})
	}
}

// TestProblemsPrintedAsWarnings verifies the host's own read or parse
// problems reach the session as warnings, once, like a broken local file's.
func TestProblemsPrintedAsWarnings(t *testing.T) {
	f := newFakeModelServer(t)
	f.Profiles = &modelapi.ProfileDoc{ProfilesVersion: 1, Problems: []string{"slot-profiles.toml: toml: line 2: unexpected EOF"}}
	a := lazyProfileApp(t, f)
	stderr := captureStderr(t)
	a.profileSource(context.Background())
	a.profileState()
	a.slotState()
	want := "wt: warning: the model server's profiles: slot-profiles.toml: toml: line 2: unexpected EOF"
	if got := stderr.String(); strings.Count(got, want) != 1 {
		t.Errorf("stderr = %q, want %q once", got, want)
	}
}
