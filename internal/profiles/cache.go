package profiles

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
)

// Cache is a session's last good copy of the model server's two profile
// files, as raw TOML text, and the server URL it was fetched from. A session
// uses it only when that same server does not answer (marked stale), never
// for another URL.
type Cache struct {
	URL       string `json:"url"`
	Automatic string `json:"automatic"`
	Slots     string `json:"slots"`
}

// CachePath is the cache file, beside profiles.toml in config.Dir().
func CachePath() string { return filepath.Join(config.Dir(), "profiles-cache.json") }

// ReadCache returns the cached copy fetched from url. A missing or unreadable
// file, one that does not decode, and a copy of another server are all a
// miss: the cache is an optimisation, so none of them is an error.
func ReadCache(url string) (Cache, bool) {
	data, err := os.ReadFile(CachePath())
	if err != nil {
		return Cache{}, false
	}
	var c Cache
	if err := json.Unmarshal(data, &c); err != nil || c.URL == "" || c.URL != url {
		return Cache{}, false
	}
	return c, true
}

// WriteCache replaces the cache with c in one atomic write. The file is
// 0600: a profile can carry env values the user would not share.
func WriteCache(c Cache) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(CachePath(), append(data, '\n'), 0o600)
}
