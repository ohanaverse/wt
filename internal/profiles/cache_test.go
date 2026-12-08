package profiles

import (
	"os"
	"path/filepath"
	"testing"
)

// TestCacheRoundTripKeyedByURL verifies the session's copy of the model
// server's profiles comes back only for the server it was fetched from: a
// session pointed at another server must never launch with the first one's
// profiles, so a read for another URL is a miss, not a stale hit.
func TestCacheRoundTripKeyedByURL(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if _, ok := ReadCache("http://a:1"); ok {
		t.Fatal("ReadCache with no file = ok, want a miss")
	}
	want := Cache{URL: "http://a:1", Automatic: "enabled = false\n", Slots: "# slots\n"}
	if err := WriteCache(want); err != nil {
		t.Fatalf("WriteCache: %v", err)
	}
	if filepath.Dir(CachePath()) != filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "agent-wt") || filepath.Base(CachePath()) != "profiles-cache.json" {
		t.Errorf("CachePath() = %s, want agent-wt/profiles-cache.json", CachePath())
	}
	got, ok := ReadCache("http://a:1")
	if !ok || got != want {
		t.Fatalf("ReadCache(same URL) = %+v, %v; want %+v, true", got, ok, want)
	}
	if _, ok := ReadCache("http://b:2"); ok {
		t.Error("ReadCache(another URL) = ok, want a miss: a copy for one server is never used for another")
	}
	if err := os.WriteFile(CachePath(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadCache("http://a:1"); ok {
		t.Error("ReadCache of a corrupt file = ok, want a miss")
	}
}

// TestParseStoreKeepsMissingFileSemantics verifies ParseStore over empty
// bytes is what Load gives for a missing file (profiles on, none defined), so
// a server that holds no profiles.toml (it sends empty text) launches exactly
// like a machine that never wrote one.
func TestParseStoreKeepsMissingFileSemantics(t *testing.T) {
	st, err := ParseStore(nil)
	if err != nil || !st.Enabled || len(st.Profiles) != 0 {
		t.Fatalf("ParseStore(nil) = %+v, %v; want Enabled and no profiles", st, err)
	}
	st, err = ParseStore([]byte("enabled = false\n"))
	if err != nil || st.Enabled {
		t.Fatalf("ParseStore(enabled = false) = %+v, %v; want disabled", st, err)
	}
	if _, err := ParseStore([]byte("[[profiles]\n")); err == nil {
		t.Error("ParseStore(malformed) = nil error, want the parse error")
	}
}
