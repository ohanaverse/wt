package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeLocalKey writes a file in the wt-model home at the given mode.
func writeLocalKey(t *testing.T, home, name, key string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(home, "wt-model", name)
	must(t, p, key)
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestSetProxyKeepsLocalKeyFile pins that a proxy set re-encodes the home
// config.toml without dropping a hand-set local_key_file: losing it would
// make the local key read as absent.
func TestSetProxyKeepsLocalKeyFile(t *testing.T) {
	home := proxyEnv(t, "")
	p := writeProxyHome(t, home, "[litellm]\nurl = \"http://a\"\nlocal_key_file = \"other.key\"\n")
	if err := SetProxy(ptr("http://b"), nil); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `local_key_file = "other.key"`) || !strings.Contains(string(data), "http://b") {
		t.Fatalf("config.toml after set:\n%s", data)
	}
}

// TestSetGatewayPassthroughKeepsLocalKeyFile pins the same for the home's
// other writer of config.toml.
func TestSetGatewayPassthroughKeepsLocalKeyFile(t *testing.T) {
	home := proxyEnv(t, "")
	p := writeProxyHome(t, home, "[litellm]\nurl = \"http://a\"\nlocal_key_file = \"other.key\"\n")
	if _, err := SetGatewayPassthrough(true); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `local_key_file = "other.key"`) || !strings.Contains(string(data), "subscription_passthrough = true") {
		t.Fatalf("config.toml after the switch:\n%s", data)
	}
}

// TestLocalProxyKeyRefusesLooseMode pins that a key file others can read, or
// an empty one, is an error with no key: it must never be used silently.
func TestLocalProxyKeyRefusesLooseMode(t *testing.T) {
	home := proxyEnv(t, "")
	writeLocalKey(t, home, "litellm-local.key", "sk-local-secret", 0o644)
	key, err := LocalProxyKey()
	if err == nil || key != "" || strings.Contains(err.Error(), "sk-local-secret") {
		t.Fatalf("loose file: key %q, err %v", key, err)
	}
	writeLocalKey(t, home, "litellm-local.key", "\n", 0o600)
	if key, err := LocalProxyKey(); err == nil || key != "" {
		t.Fatalf("empty file: key %q, err %v", key, err)
	}
}

// TestSetLocalProxyKeyRoundTrips pins the absent case, the 0600 write (also
// over a loose file), the custom file name, and that no config.toml appears:
// a [litellm] table created here would end the legacy pair's fallback.
func TestSetLocalProxyKeyRoundTrips(t *testing.T) {
	home := proxyEnv(t, "")
	if key, err := LocalProxyKey(); err != nil || key != "" {
		t.Fatalf("absent: key %q, err %v", key, err)
	}
	p := filepath.Join(home, "wt-model", "litellm-local.key")
	for range 2 {
		if err := SetLocalProxyKey("sk-local-secret"); err != nil {
			t.Fatal(err)
		}
		if st, err := os.Stat(p); err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("key file: %v, %v", st, err)
		}
		if key, err := LocalProxyKey(); err != nil || key != "sk-local-secret" {
			t.Fatalf("read back: key %q, err %v", key, err)
		}
		if err := os.Chmod(p, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Lstat(ProxyHomePath()); !os.IsNotExist(err) {
		t.Fatalf("config.toml appeared: %v", err)
	}
	writeProxyHome(t, home, "[litellm]\nlocal_key_file = \"other.key\"\n")
	if err := SetLocalProxyKey("sk-other"); err != nil {
		t.Fatal(err)
	}
	if got, err := LocalProxyKeyPath(); err != nil || got != filepath.Join(home, "wt-model", "other.key") {
		t.Fatalf("path %q, err %v", got, err)
	}
	if key, err := LocalProxyKey(); err != nil || key != "sk-other" {
		t.Fatalf("custom file: key %q, err %v", key, err)
	}
	if err := SetLocalProxyKey(" "); err == nil {
		t.Fatal("an empty key was stored")
	}
}

// TestLocalKeyFileNeverIsTheMainKeyFile pins that a local_key_file naming the
// main key's file is refused both ways: reading it would hand the master key
// to a local-only token, writing it would overwrite the master key.
func TestLocalKeyFileNeverIsTheMainKeyFile(t *testing.T) {
	home := proxyEnv(t, "")
	main := writeLocalKey(t, home, "litellm.key", "sk-main-secret", 0o600)
	writeProxyHome(t, home, "[litellm]\nlocal_key_file = \"litellm.key\"\n")
	if key, err := LocalProxyKey(); err == nil || key != "" {
		t.Fatalf("read: key %q, err %v", key, err)
	}
	if err := SetLocalProxyKey("sk-local-secret"); err == nil {
		t.Fatal("the main key file was overwritten")
	}
	if data, err := os.ReadFile(main); err != nil || string(data) != "sk-main-secret" {
		t.Fatalf("main key file changed: %v", err)
	}
}
