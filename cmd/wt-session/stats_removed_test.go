package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

// TestWtStatsIsARetiredStub pins the stub `wt stats` became when `wt usage`
// replaced it (2026-11-28): with no model server configured, bare `wt stats`,
// `wt stats --help` and `wt stats` given every flag the old command took each
// print exactly the one removal line, naming `wt usage`, and nothing else on
// stderr, and exit 1, with nothing on stdout, no agent run and the config home
// left as it was. Without the stub the root's ArbitraryArgs would take
// "stats ..." as agent arguments and open the picker, and an old script would
// get a launch instead of a pointer; without flag parsing off, --help would
// print a help page and exit 0. The command is hidden and carries its removal
// date (style guide C5), so `wt --help` no longer lists it.
func TestWtStatsIsARetiredStub(t *testing.T) {
	const want = "wt: stats was removed: run 'wt usage' for LiteLLM usage by alias and served model; nothing was changed"
	for _, args := range [][]string{
		{"stats"},
		{"stats", "--help"},
		{"stats", "--window", "7d", "--json", "--model", "x", "--agent", "y", "--family", "z"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			home, marker, h := noServerHome(t)
			cfgDir := filepath.Join(home, ".config", "agent-wt")
			before := dirSnapshot(t, cfgDir)
			stdout, stderr, code := runRootSplit(t, h, args...)
			if code != 1 {
				t.Errorf("exit = %d, want 1\nstdout %q\nstderr %q", code, stdout, stderr)
			}
			if stdout != "" {
				t.Errorf("stdout = %q, want nothing", stdout)
			}
			if stderr != want+"\n" {
				t.Errorf("stderr %q, want exactly the one line %q", stderr, want)
			}
			if fileExists(marker) {
				t.Error("an agent process ran")
			}
			if after := dirSnapshot(t, cfgDir); after != before {
				t.Errorf("the config home changed:\nbefore %s\nafter  %s", before, after)
			}
		})
	}

	c, _, err := rootCmdWith(testHooks()).Find([]string{"stats"})
	if err != nil || c == nil || c.Name() != "stats" {
		t.Fatalf("stats is not registered: %v, %v", c, err)
	}
	if !c.Hidden || !c.DisableFlagParsing || !c.SilenceUsage || c.Annotations[removedCmdAnnotation] != statsRetired {
		t.Errorf("stats: hidden=%v flags-off=%v silence=%v annotation=%q", c.Hidden, c.DisableFlagParsing, c.SilenceUsage, c.Annotations[removedCmdAnnotation])
	}
	help, err := runWT(t, "--help")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(help, "stats") {
		t.Errorf("wt --help still names stats:\n%s", help)
	}
}

// runRootSplit is runRootWith with stdout and stderr kept apart, the error
// line reported to stderr the way main reports it, so a test can tell that a
// command printed nothing on stdout.
func runRootSplit(t *testing.T, h hooks, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	root := rootCmdWith(h)
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(args)
	if err := root.Execute(); err != nil {
		code = reportExit(err, &errb)
	}
	return out.String(), errb.String(), code
}
