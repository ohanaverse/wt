package config

import (
	"fmt"
	"os"
	"time"
)

// cloudSyncPriceRefreshKey is the one [cloud_sync] key.
const cloudSyncPriceRefreshKey = "price_refresh"

// The interval `wt-model serve` accepts for the scheduled price refresh. An
// hour is the floor because the refresh fetches OpenRouter's whole model list
// and syncs the routes; a week is the ceiling because a longer wait is one
// the stale-pricing notice would already be calling out.
const (
	MinPriceRefresh = time.Hour
	MaxPriceRefresh = 7 * 24 * time.Hour
)

// CloudSyncConf is the home's [cloud_sync] table as `wt-model serve` reads it.
type CloudSyncConf struct {
	// PriceRefresh is how often serve refreshes OpenRouter prices; zero is
	// off, which is also what an absent, wrong-typed or out-of-range value
	// reads as (with one warning for the last two).
	PriceRefresh time.Duration
}

// CloudSyncSettings reads the wt-model home's [cloud_sync] table
// (ProxyHomePath, through decodeProxyHome, under the same shared lock as the
// pair). No home or no config.toml is the zero value and creates nothing,
// lock file included. A value that is not a string, not a Go duration, or
// outside [MinPriceRefresh, MaxPriceRefresh] is off plus one warning naming
// the key and what is wrong, never the value. A file that does not parse is
// an error, worded without any value from it. Nothing writes the table: it
// is hand-edited, and the home's writers keep it as written.
func CloudSyncSettings() (CloudSyncConf, []string, error) {
	home := ProxyHomePath()
	if home == "" {
		return CloudSyncConf{}, nil, nil
	}
	if _, serr := os.Stat(home); os.IsNotExist(serr) {
		if _, lerr := os.Lstat(home); os.IsNotExist(lerr) {
			return CloudSyncConf{}, nil, nil
		}
	}
	var doc proxyHomeDoc
	err := WithFileLockShared(home+".lock", func() error {
		var derr error
		doc, _, derr = decodeProxyHome(home)
		return derr
	})
	if err != nil {
		return CloudSyncConf{}, nil, err
	}
	conf, warns := cloudSyncFromDoc(doc)
	return conf, warns, nil
}

// cloudSyncFromDoc interprets a decoded home document's [cloud_sync] table.
func cloudSyncFromDoc(doc proxyHomeDoc) (CloudSyncConf, []string) {
	if doc.CloudSync == nil {
		return CloudSyncConf{}, nil
	}
	const off = "; the price refresh is off"
	table, isTable := doc.CloudSync.(map[string]any)
	if !isTable {
		return CloudSyncConf{}, []string{fmt.Sprintf("[cloud_sync] in %s must be a table, not %s%s",
			ProxyHomePath(), tomlTypeName(doc.CloudSync), off)}
	}
	v, ok := table[cloudSyncPriceRefreshKey]
	if !ok {
		return CloudSyncConf{}, nil
	}
	s, isString := v.(string)
	if !isString {
		return CloudSyncConf{}, []string{fmt.Sprintf("[cloud_sync] %s in %s must be a string such as \"6h\", not %s%s",
			cloudSyncPriceRefreshKey, ProxyHomePath(), tomlTypeName(v), off)}
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return CloudSyncConf{}, []string{fmt.Sprintf("[cloud_sync] %s in %s is not a duration such as \"6h\" or \"90m\"%s",
			cloudSyncPriceRefreshKey, ProxyHomePath(), off)}
	}
	if d < MinPriceRefresh || d > MaxPriceRefresh {
		return CloudSyncConf{}, []string{fmt.Sprintf("[cloud_sync] %s in %s must be between 1h and 168h%s",
			cloudSyncPriceRefreshKey, ProxyHomePath(), off)}
	}
	return CloudSyncConf{PriceRefresh: d}, nil
}
