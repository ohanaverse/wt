package main

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/selfupdate"
	"github.com/spf13/cobra"
)

// updateRun runs `wt update args...` with a fake Env over a checkout at /r and
// returns stdout, the error and the commands the fake ran.
func updateRun(t *testing.T, tty bool, exit int, args ...string) (string, error, []string) {
	t.Helper()
	out, _, err, calls := updateRunErr(t, tty, exit, args...)
	return out, err, calls
}

// updateRunErr is updateRun that also returns stderr.
func updateRunErr(t *testing.T, tty bool, exit int, args ...string) (string, string, error, []string) {
	t.Helper()
	var calls []string
	envFor := func(cmd *cobra.Command, yes bool) selfupdate.Env {
		return selfupdate.Env{
			Run: func(_ context.Context, _, name string, a ...string) (string, int, error) {
				calls = append(calls, name+" "+strings.Join(a, " "))
				return "[update:wt] current — v1\n", exit, nil
			},
			Stat:        func(string) bool { return true },
			Confirm:     func(string) (bool, error) { return true, nil },
			Interactive: tty,
			Yes:         yes,
			Out:         cmd.OutOrStdout(),
		}
	}
	var out, errOut bytes.Buffer
	c := updateCmd(envFor, func() string { return "/r" })
	c.SetOut(&out)
	c.SetErr(&errOut)
	c.SetArgs(args)
	err := c.Execute()
	return out.String(), errOut.String(), err, calls
}

// serverNote is the stderr line a successful checkout update from wt prints.
const serverNote = "wt: note: a running wt-model serve keeps the old build until 'wt-model restart'"

// TestUpdateSaysTheServerKeepsTheOldBuild proves a successful checkout update
// prints one stderr note that a running wt-model serve keeps the old build
// until 'wt-model restart', and that a failed update, --check and an
// unapproved run print none. Why: wt update rebuilds wt-model too, but only
// wt-model update offers the restart, so a wt user would otherwise keep
// talking to the old server without knowing.
func TestUpdateSaysTheServerKeepsTheOldBuild(t *testing.T) {
	out, errOut, err, _ := updateRunErr(t, false, 0, "--yes")
	if err != nil || strings.Count(errOut, serverNote) != 1 || strings.Contains(out, serverNote) {
		t.Errorf("success: err %v stdout %q stderr %q", err, out, errOut)
	}
	for name, args := range map[string][]string{"failure": {"--yes"}, "check": {"--check"}, "no approval": nil} {
		exit := 0
		if name == "failure" {
			exit = 2
		}
		_, errOut, _, _ := updateRunErr(t, false, exit, args...)
		if strings.Contains(errOut, "keeps the old build") {
			t.Errorf("%s: stderr %q", name, errOut)
		}
	}
}

// TestUpdateCheckReportsAndRunsOnlyTheScript proves `wt update --check` runs
// the checkout's script with --check and prints the mapped line. Why: a check
// must change nothing.
func TestUpdateCheckReportsAndRunsOnlyTheScript(t *testing.T) {
	out, err, calls := updateRun(t, false, 0, "--check")
	if err != nil || !strings.Contains(out, "Up to date: v1") {
		t.Fatalf("out %q err %v", out, err)
	}
	if len(calls) != 1 || calls[0] != "/r/bin/update/wt --check" {
		t.Errorf("calls = %q", calls)
	}
}

// TestUpdateYesRunsMake proves `wt update --yes` runs make -C root
// install-all with no terminal. Why: scripts update unattended.
func TestUpdateYesRunsMake(t *testing.T) {
	_, err, calls := updateRun(t, false, 0, "--yes")
	if err != nil || len(calls) != 1 || calls[0] != "make -C /r install-all" {
		t.Errorf("err %v calls %q", err, calls)
	}
}

// TestUpdateNoTerminalIsExit3 proves no terminal and no --yes is exit 3 with
// the shared approval line and nothing run. Why: no accidental update.
func TestUpdateNoTerminalIsExit3(t *testing.T) {
	_, err, calls := updateRun(t, false, 0)
	if exitcode.Of(err) != 3 || len(calls) != 0 || !strings.Contains(err.Error(), "approval missing: pass --yes") {
		t.Errorf("err %v (exit %d) calls %q", err, exitcode.Of(err), calls)
	}
}

// TestUpdateMakeFailureIsExit2 proves a failing make is exit 2. Why: the
// installed binaries may be half updated, which the caller must see.
func TestUpdateMakeFailureIsExit2(t *testing.T) {
	_, err, _ := updateRun(t, true, 2, "--yes")
	if exitcode.Of(err) != 2 {
		t.Errorf("err %v (exit %d)", err, exitcode.Of(err))
	}
}

// clientRun runs `wt update args...` where the checkout root is gone (Stat is
// false), with fake Fetch and Run, and returns stdout, the error, the URLs
// fetched and the commands run.
func clientRun(t *testing.T, tty bool, args ...string) (string, error, []string, []string) {
	t.Helper()
	out, _, err, fetched, calls := clientRunAt(t, "/vanished", tty, args...)
	return out, err, fetched, calls
}

// clientRunAt is clientRun with the stamped root given ("" for a build that
// records none), returning stderr too.
func clientRunAt(t *testing.T, root string, tty bool, args ...string) (string, string, error, []string, []string) {
	t.Helper()
	var fetched, calls []string
	envFor := func(cmd *cobra.Command, yes bool) selfupdate.Env {
		return selfupdate.Env{
			Run: func(_ context.Context, _, name string, a ...string) (string, int, error) {
				calls = append(calls, name+" "+strings.Join(a, " "))
				return "", 0, nil
			},
			Stat:    func(string) bool { return false },
			Confirm: func(string) (bool, error) { return true, nil },
			Fetch: func(_ context.Context, u string) ([]byte, error) {
				fetched = append(fetched, u)
				return []byte("#!/bin/bash\n"), nil
			},
			WriteTemp:   func([]byte) (string, func(), error) { return "/t/i.sh", func() {}, nil },
			Getenv:      func(string) string { return "" },
			Commit:      func() string { return "" },
			Interactive: tty,
			Yes:         yes,
			Out:         cmd.OutOrStdout(),
		}
	}
	var out, errOut bytes.Buffer
	c := updateCmd(envFor, func() string { return root })
	c.SetOut(&out)
	c.SetErr(&errOut)
	c.SetArgs(args)
	err := c.Execute()
	return out.String(), errOut.String(), err, fetched, calls
}

// TestUpdateSaysTheStampedCheckoutIsGone proves a build whose stamped checkout
// is unusable prints one stderr note naming it before it takes the repo-less
// path (update and --check alike), and a build that records no checkout (a
// client) prints none. Why: a person who built from a checkout expects an
// update from it, and must learn why install.sh runs instead.
func TestUpdateSaysTheStampedCheckoutIsGone(t *testing.T) {
	const note = "wt: note: the checkout this build was made in (/vanished) is gone; updating as a repo-less client"
	for _, args := range [][]string{{"--yes"}, {"--check"}} {
		_, errOut, _, _, calls := clientRunAt(t, "/vanished", false, args...)
		if strings.Count(errOut, note) != 1 || slices.ContainsFunc(calls, func(c string) bool { return strings.HasPrefix(c, "make ") }) {
			t.Errorf("%v: stderr %q calls %q", args, errOut, calls)
		}
	}
	_, errOut, err, fetched, _ := clientRunAt(t, "", false, "--yes")
	if err != nil || strings.Contains(errOut, "is gone") || len(fetched) != 1 {
		t.Errorf("no stamped root: err %v stderr %q fetched %q", err, errOut, fetched)
	}
}

// TestUpdateWithVanishedRootUsesClientPath proves a root that no longer exists
// reaches the install.sh path, with --ref in the URL, and that make never runs.
// Why: a moved checkout or a tarball build must still be updatable.
func TestUpdateWithVanishedRootUsesClientPath(t *testing.T) {
	_, err, fetched, calls := clientRun(t, false, "--yes", "--ref", "v2")
	if err != nil || len(fetched) != 1 || !strings.Contains(fetched[0], "/v2/install.sh") || len(calls) != 1 || !strings.HasPrefix(calls[0], "env LOCAL_AI_REF=v2 ") {
		t.Errorf("err %v fetched %q calls %q", err, fetched, calls)
	}
}

// TestUpdateClientNoTerminalIsExit3 proves the client path with no terminal and
// no --yes is exit 3 and makes no network call. Why: no download without approval.
func TestUpdateClientNoTerminalIsExit3(t *testing.T) {
	_, err, fetched, calls := clientRun(t, false)
	if exitcode.Of(err) != 3 || len(fetched) != 0 || len(calls) != 0 {
		t.Errorf("err %v fetched %q calls %q", err, fetched, calls)
	}
}

// TestUpdateClientBadRefIsExit1 proves a bad --ref is exit 1 with no fetch.
// Why: the ref goes into a URL and an environment variable.
func TestUpdateClientBadRefIsExit1(t *testing.T) {
	_, err, fetched, _ := clientRun(t, true, "--yes", "--ref", "../x")
	if exitcode.Of(err) != 1 || len(fetched) != 0 {
		t.Errorf("err %v fetched %q", err, fetched)
	}
}

// TestUpdateRefWithCheckoutSaysItIsIgnored proves --ref given on a machine
// with a usable checkout prints one stderr line naming the checkout and still
// updates from it. Why: a silently ignored flag reads as honoured.
func TestUpdateRefWithCheckoutSaysItIsIgnored(t *testing.T) {
	var calls []string
	var errBuf bytes.Buffer
	envFor := func(cmd *cobra.Command, yes bool) selfupdate.Env {
		return selfupdate.Env{
			Run: func(_ context.Context, _, name string, a ...string) (string, int, error) {
				calls = append(calls, name+" "+strings.Join(a, " "))
				return "", 0, nil
			},
			Stat: func(string) bool { return true },
			Yes:  yes,
			Out:  cmd.OutOrStdout(),
		}
	}
	c := updateCmd(envFor, func() string { return "/r" })
	c.SetOut(&bytes.Buffer{})
	c.SetErr(&errBuf)
	c.SetArgs([]string{"--yes", "--ref", "v3"})
	if err := c.Execute(); err != nil || len(calls) != 1 || calls[0] != "make -C /r install-all" {
		t.Fatalf("err %v calls %q", err, calls)
	}
	if got := errBuf.String(); !strings.Contains(got, "--ref applies only to a machine without a checkout; updating from /r") {
		t.Errorf("stderr %q", got)
	}
}
