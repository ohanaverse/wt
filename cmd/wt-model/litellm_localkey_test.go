package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ohanaverse/wt/internal/config"
)

// fakeKeyProxy is the key half of LiteLLM: one key per alias, as the proxy
// enforces. storesPrompts makes it drop the metadata flag.
type fakeKeyProxy struct {
	made          int
	live          string // the key under the alias, "" for none
	storesPrompts bool
}

func (f *fakeKeyProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/key/generate":
		if f.live != "" {
			w.WriteHeader(400)
			_, _ = w.Write([]byte("Key with alias 'wt-model-local' already exists."))
			return
		}
		f.made++
		f.live = fmt.Sprintf("sk-local-secret-%d", f.made)
		fmt.Fprintf(w, `{"key":%q}`, f.live)
	case "/key/delete":
		f.live = ""
		_, _ = w.Write([]byte(`{}`))
	case "/key/info":
		fmt.Fprintf(w, `{"info":{"metadata":{"store_prompts_in_spend_logs":%v}}}`, f.storesPrompts)
	default:
		w.WriteHeader(404)
	}
}

// TestLocalKeyCreateNeverPrintsKey pins `litellm local-key create|status`:
// create stores the key and prints only its file's path, refuses over a stored
// key, --replace deletes the old alias first (the proxy refuses a duplicate),
// nothing is stored for a key that fails the check, and no output or error
// holds either key.
func TestLocalKeyCreateNeverPrintsKey(t *testing.T) {
	home := proxyEnv(t)
	f := &fakeKeyProxy{}
	srv := httptest.NewServer(f)
	defer srv.Close()
	setPair(t, "--url", srv.URL, "--api-key", "sk-main-secret")
	path := filepath.Join(home, "wt-model", "litellm-local.key")

	run := func(args ...string) (string, error) {
		t.Helper()
		out, errOut, err := execLitellm(t, append([]string{"local-key"}, args...)...)
		all := out + errOut
		if err != nil {
			all += err.Error()
		}
		if strings.Contains(all, "sk-local-secret") || strings.Contains(all, "sk-main-secret") {
			t.Fatalf("%v printed a key: %s", args, all)
		}
		return out, err
	}
	stored := func() string {
		t.Helper()
		key, err := config.LocalProxyKey()
		if err != nil {
			t.Fatal(err)
		}
		return key
	}

	if _, err := run("status"); err == nil {
		t.Fatal("status passed with no key")
	}
	if out, err := run("create"); err != nil || out != path+"\n" || stored() != "sk-local-secret-1" {
		t.Fatalf("create: %q, %v", out, err)
	}
	if _, err := run("status"); err != nil {
		t.Fatalf("status: %v", err)
	}
	if _, err := run("create"); err == nil || !strings.Contains(err.Error(), "--replace") || f.made != 1 {
		t.Fatalf("second create: %v (made %d)", err, f.made)
	}
	if out, err := run("create", "--replace"); err != nil || out != path+"\n" || stored() != "sk-local-secret-2" {
		t.Fatalf("replace: %q, %v", out, err)
	}
	// The file lost, the proxy still holding the alias.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := run("create"); err == nil || !strings.Contains(err.Error(), "--replace") || stored() != "" {
		t.Fatalf("create over a held alias: %v", err)
	}
	f.storesPrompts, f.live = true, ""
	if _, err := run("create"); err == nil || stored() != "" {
		t.Fatalf("a key that stores prompts was stored: %v", err)
	}
	srv.Close()
	if _, err := run("create"); err == nil || stored() != "" {
		t.Fatalf("create with no proxy: %v", err)
	}
}

// TestLocalKeyNeedsTheProxyPair pins that without a url and key the commands
// fail and name the setup command.
func TestLocalKeyNeedsTheProxyPair(t *testing.T) {
	proxyEnv(t)
	for _, sub := range []string{"create", "status"} {
		_, _, err := execLitellm(t, "local-key", sub)
		if err == nil || !strings.Contains(err.Error(), "litellm set --url URL --api-key KEY") {
			t.Fatalf("%s: %v", sub, err)
		}
	}
}
