package modelserver

import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profilehome"
)

// TestProfilesEndpointRequiresToken pins that the profile files, which can
// hold env values, are never served without the bearer token.
func TestProfilesEndpointRequiresToken(t *testing.T) {
	_, ts := newTestServer(t, &fakeLife{snap: serverSnap()}, nil)
	for _, auth := range []string{"", "Bearer wrong"} {
		st, b := callAuth(t, ts, "GET", "/control/v1/profiles", "", auth)
		wantAPIError(t, st, b, http.StatusUnauthorized, modelapi.CodeUnauthorized)
	}
}

// TestProfilesEndpointServesRawText pins that both files come back byte for
// byte, comments and non-ASCII included, so an editor can round-trip them.
func TestProfilesEndpointServesRawText(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := os.MkdirAll(config.ModelHome(), 0o755); err != nil {
		t.Fatal(err)
	}
	auto := "# café ☃\n[a]\nx = 1 # note\n"
	slots := "\n\n# slots\n[b]\ny = \"z\"\n"
	if err := os.WriteFile(profilehome.AutoPath(), []byte(auto), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profilehome.SlotPath(), []byte(slots), 0o600); err != nil {
		t.Fatal(err)
	}
	d := (&fakeLife{snap: serverSnap()}).deps(serverCfg())
	d.Profiles = defaultProfiles()
	_, ts := newTestServerDeps(t, d, nil)
	st, b := call(t, ts, "GET", "/control/v1/profiles", "")
	if st != 200 {
		t.Fatalf("status %d %s", st, b)
	}
	var doc modelapi.ProfileDoc
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.ProfilesVersion != modelapi.ProfilesVersion || doc.Automatic.Text != auto || doc.Slots.Text != slots {
		t.Fatalf("doc %+v", doc)
	}
}

// TestProfilesEndpointMissingFiles pins that absent files are a normal 200
// with empty texts and a problems array that is [] and never null.
func TestProfilesEndpointMissingFiles(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	d := (&fakeLife{snap: serverSnap()}).deps(serverCfg())
	d.Profiles = defaultProfiles()
	_, ts := newTestServerDeps(t, d, nil)
	st, b := call(t, ts, "GET", "/control/v1/profiles", "")
	if st != 200 {
		t.Fatalf("status %d %s", st, b)
	}
	if !strings.Contains(string(b), `"problems":[]`) {
		t.Fatalf("body %s", b)
	}
	var doc modelapi.ProfileDoc
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Automatic.Text != "" || doc.Slots.Text != "" {
		t.Fatalf("doc %+v", doc)
	}
}

// writeProfileFiles writes both host profile files in the current wt-model
// home, each under its lock and atomically, as the real writers do.
func writeProfileFiles(t *testing.T, auto, slots string) {
	t.Helper()
	for _, f := range []struct{ path, text string }{{profilehome.AutoPath(), auto}, {profilehome.SlotPath(), slots}} {
		if err := config.WithFileLock(f.path+".lock", func() error {
			return config.WriteFileAtomic(f.path, []byte(f.text), 0o600)
		}); err != nil {
			t.Error(err)
		}
	}
}

// TestProfilesLastGoodCopySaysSo pins that when neither file can be read the
// last good copy is served with one problem saying so and why, and that the
// note goes on a copy: asked again, the answer carries it once, not twice.
// Without it a session would take a copy the host can no longer read for
// the current one.
func TestProfilesLastGoodCopySaysSo(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := os.MkdirAll(config.ModelHome(), 0o755); err != nil {
		t.Fatal(err)
	}
	const auto, slots = "enabled = true\n", "# slots\n"
	writeProfileFiles(t, auto, slots)
	read := defaultProfiles()
	if d := read(); d.Automatic.Text != auto || len(d.Problems) != 0 {
		t.Fatalf("first read %+v", d)
	}
	// Both files become unreadable: a directory where each file was.
	for _, p := range []string{profilehome.AutoPath(), profilehome.SlotPath()} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 2 {
		d := read()
		if d.Automatic.Text != auto || d.Slots.Text != slots {
			t.Fatalf("read %d: %+v, want the last good texts", i, d)
		}
		n := 0
		for _, p := range d.Problems {
			if strings.HasPrefix(p, "serving the last good copy: ") && strings.Contains(p, "profiles.toml") {
				n++
			}
		}
		if n != 1 || len(d.Problems) != 1 {
			t.Errorf("read %d: problems = %q, want one saying the last good copy is served and why", i, d.Problems)
		}
	}
}

// TestProfilesLastGoodCopyPerFile pins that one unreadable file is served
// from its own last good copy while the other file is served as read now.
func TestProfilesLastGoodCopyPerFile(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := os.MkdirAll(config.ModelHome(), 0o755); err != nil {
		t.Fatal(err)
	}
	const auto, slots, auto2 = "enabled = true\n", "# slots\n", "enabled = false\n"
	writeProfileFiles(t, auto, slots)
	read := defaultProfiles()
	read()
	// The slot file becomes unreadable while the automatic file changes.
	p := profilehome.SlotPath()
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profilehome.AutoPath(), []byte(auto2), 0o600); err != nil {
		t.Fatal(err)
	}
	d := read()
	if d.Automatic.Text != auto2 || d.Slots.Text != slots {
		t.Fatalf("got automatic %q slots %q, want the new automatic and the last good slots", d.Automatic.Text, d.Slots.Text)
	}
	if len(d.Problems) != 1 || !strings.HasPrefix(d.Problems[0], "serving the last good copy: slot-profiles.toml") {
		t.Errorf("problems = %q, want one note naming slot-profiles.toml", d.Problems)
	}
}

// TestProfilesConcurrentWritesServeWholeCopies pins that requests served
// while the files are replaced (under their lock, atomically, as the
// writers do) each get a whole old or a whole new copy of every file, never
// a torn or empty one: a session caches what it is served.
func TestProfilesConcurrentWritesServeWholeCopies(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := os.MkdirAll(config.ModelHome(), 0o755); err != nil {
		t.Fatal(err)
	}
	autos := []string{"enabled = true\n# old " + strings.Repeat("a", 4096) + "\n", "enabled = false\n# new " + strings.Repeat("b", 8192) + "\n"}
	slotsV := []string{"# old slots " + strings.Repeat("c", 4096) + "\n", "# new slots " + strings.Repeat("d", 8192) + "\n"}
	writeProfileFiles(t, autos[0], slotsV[0])
	d := (&fakeLife{snap: serverSnap()}).deps(serverCfg())
	d.Profiles = defaultProfiles()
	_, ts := newTestServerDeps(t, d, nil)

	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-done:
				return
			default:
			}
			writeProfileFiles(t, autos[i%2], slotsV[i%2])
		}
	}()
	for i := range 50 {
		st, b := call(t, ts, "GET", "/control/v1/profiles", "")
		if st != 200 {
			t.Fatalf("request %d: status %d %s", i, st, b)
		}
		var doc modelapi.ProfileDoc
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(autos, doc.Automatic.Text) || !slices.Contains(slotsV, doc.Slots.Text) || len(doc.Problems) != 0 {
			t.Errorf("request %d: a torn or partial copy (automatic %d bytes, slots %d bytes, problems %q)",
				i, len(doc.Automatic.Text), len(doc.Slots.Text), doc.Problems)
		}
	}
	close(done)
	wg.Wait()
}
