package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/buildinfo"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
)

// versionOut runs `wt-model version args...` and returns stdout.
func versionOut(t *testing.T, args ...string) string {
	t.Helper()
	root := rootCmdWith(fakeDeps, testHost())
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&bytes.Buffer{})
	root.SetArgs(append([]string{"version"}, args...))
	if err := root.Execute(); err != nil {
		t.Fatalf("err = %v", err)
	}
	return out.String()
}

// TestVersionPrintsBuildAndEpoch proves `wt-model version` prints this
// binary's own build and the client-server epoch. Why: the user compares it
// with `wt version` to see whether the pair can talk.
func TestVersionPrintsBuildAndEpoch(t *testing.T) {
	out := versionOut(t)
	if !strings.HasPrefix(out, "wt-model "+buildinfo.Current().String()) || !strings.Contains(out, "epoch 1") {
		t.Errorf("stdout = %q", out)
	}
}

// TestVersionJSON proves --json is {"version":1,"build":{...},"epoch":N}.
// Why: scripts read the build and the epoch from it.
func TestVersionJSON(t *testing.T) {
	var doc struct {
		Version int
		Build   struct{ Version, Commit, Built string }
		Epoch   int
	}
	if err := json.Unmarshal([]byte(versionOut(t, "--json")), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Version != 1 || doc.Build.Version != buildinfo.Current().Version || doc.Epoch != modelapi.ClientServerEpoch {
		t.Errorf("doc = %+v", doc)
	}
}
