package config

import (
	"os"
	"strings"
	"testing"
	"time"
)

// TestCloudSyncSettings pins how the home's [cloud_sync] price_refresh is
// read: absent is off (the refresh is opt-in, so a machine that never wrote
// the key never fetches a price), a duration string between one hour and
// seven days is the interval, and anything else is off with one pinned
// warning that names the key and what is wrong, never the value. Off is the
// safe direction: a typo must not start a fetch every few seconds, and must
// not pass unnoticed either.
func TestCloudSyncSettings(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       time.Duration
		warn       func(path string) string
		wantErr    bool
	}{
		{name: "no table", body: "[litellm]\nurl = \"http://localhost:4000\"\n"},
		{name: "empty table", body: "[cloud_sync]\n"},
		{name: "six hours", body: "[cloud_sync]\nprice_refresh = \"6h\"\n", want: 6 * time.Hour},
		{name: "compound", body: "[cloud_sync]\nprice_refresh = \"1h30m\"\n", want: 90 * time.Minute},
		{name: "lower bound", body: "[cloud_sync]\nprice_refresh = \"1h\"\n", want: time.Hour},
		{name: "upper bound", body: "[cloud_sync]\nprice_refresh = \"168h\"\n", want: 7 * 24 * time.Hour},
		{name: "too short", body: "[cloud_sync]\nprice_refresh = \"30m\"\n",
			warn: func(p string) string {
				return "[cloud_sync] price_refresh in " + p + " must be between 1h and 168h; the price refresh is off"
			}},
		{name: "too long", body: "[cloud_sync]\nprice_refresh = \"169h\"\n",
			warn: func(p string) string {
				return "[cloud_sync] price_refresh in " + p + " must be between 1h and 168h; the price refresh is off"
			}},
		{name: "negative", body: "[cloud_sync]\nprice_refresh = \"-6h\"\n",
			warn: func(p string) string {
				return "[cloud_sync] price_refresh in " + p + " must be between 1h and 168h; the price refresh is off"
			}},
		{name: "not a duration", body: "[cloud_sync]\nprice_refresh = \"daily\"\n",
			warn: func(p string) string {
				return "[cloud_sync] price_refresh in " + p + " is not a duration such as \"6h\" or \"90m\"; the price refresh is off"
			}},
		{name: "days are not a Go duration", body: "[cloud_sync]\nprice_refresh = \"1d\"\n",
			warn: func(p string) string {
				return "[cloud_sync] price_refresh in " + p + " is not a duration such as \"6h\" or \"90m\"; the price refresh is off"
			}},
		{name: "wrong type", body: "[cloud_sync]\nprice_refresh = 6\n",
			warn: func(p string) string {
				return "[cloud_sync] price_refresh in " + p + " must be a string such as \"6h\", not an integer; the price refresh is off"
			}},
		{name: "cloud_sync is not a table", body: "cloud_sync = \"6h\"\n",
			warn: func(p string) string {
				return "[cloud_sync] in " + p + " must be a table, not a string; the price refresh is off"
			}},
		{name: "syntax error", body: "[cloud_sync]\nprice_refresh = \"SECRETVALUE\n", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := proxyEnv(t, "")
			path := writeProxyHome(t, home, tc.body)
			got, warns, err := CloudSyncSettings()
			if tc.wantErr {
				if err == nil {
					t.Fatal("CloudSyncSettings on a syntax error = nil, want an error")
				}
				if strings.Contains(err.Error(), "SECRETVALUE") {
					t.Errorf("error quotes a value: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("CloudSyncSettings err = %v", err)
			}
			if got.PriceRefresh != tc.want {
				t.Errorf("PriceRefresh = %v, want %v", got.PriceRefresh, tc.want)
			}
			if tc.warn == nil {
				if len(warns) != 0 {
					t.Errorf("warnings = %q, want none", warns)
				}
			} else if len(warns) != 1 || warns[0] != tc.warn(path) {
				t.Errorf("warnings = %q, want exactly %q", warns, tc.warn(path))
			}
		})
	}

	// No home config.toml: the zero value, and the read creates nothing (no
	// wt-model directory, no lock file).
	t.Run("no file creates nothing", func(t *testing.T) {
		home := proxyEnv(t, "")
		got, warns, err := CloudSyncSettings()
		if err != nil || len(warns) != 0 || got != (CloudSyncConf{}) {
			t.Fatalf("CloudSyncSettings = %+v, %q, %v; want the zero value", got, warns, err)
		}
		if _, serr := os.Stat(home + "/wt-model"); !os.IsNotExist(serr) {
			t.Errorf("reading with no config.toml created %s/wt-model (stat: %v)", home, serr)
		}
	})
}

// TestCloudSyncTableSurvivesTheHomeWriters pins that the hand-edited
// [cloud_sync] table is still in config.toml after SetProxy rewrites the
// file. Both home writers re-encode the whole document and drop any key
// outside proxyHomeDoc, so a table the type does not name would vanish the
// next time someone ran `wt-model litellm set`, and the refresh would turn
// itself off with nothing said.
func TestCloudSyncTableSurvivesTheHomeWriters(t *testing.T) {
	home := proxyEnv(t, "")
	writeProxyHome(t, home, "[litellm]\nurl = \"http://localhost:4000\"\n\n[cloud_sync]\nprice_refresh = \"6h\"\n")
	url := "http://localhost:4001"
	if err := SetProxy(&url, nil); err != nil {
		t.Fatalf("SetProxy: %v", err)
	}
	got, warns, err := CloudSyncSettings()
	if err != nil || len(warns) != 0 {
		t.Fatalf("CloudSyncSettings after SetProxy = %+v, %q, %v", got, warns, err)
	}
	if got.PriceRefresh != 6*time.Hour {
		t.Errorf("PriceRefresh after SetProxy = %v, want 6h: the writer dropped the table", got.PriceRefresh)
	}
	if _, err := SetGatewayPassthrough(false); err != nil {
		t.Fatalf("SetGatewayPassthrough: %v", err)
	}
	if got, _, _ := CloudSyncSettings(); got.PriceRefresh != 6*time.Hour {
		t.Errorf("PriceRefresh after SetGatewayPassthrough = %v, want 6h: the writer dropped the table", got.PriceRefresh)
	}
}
