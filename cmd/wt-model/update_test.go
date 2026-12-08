package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/selfupdate"
	"github.com/ohanaverse/local-ai-setup/wt/internal/servestate"
	"github.com/spf13/cobra"
)

// updateRig runs `wt-model update args...` over a fake checkout at /r whose
// make exits with makeExit, and reports its stdout and stderr together, the
// commands run and whether the restart was offered.
func updateRig(t *testing.T, makeExit int, args ...string) (out string, err error, calls []string, offered bool) {
	t.Helper()
	h := testHost()
	h.updateRoot = func() string { return "/r" }
	h.updateEnv = func(cmd *cobra.Command, yes bool) selfupdate.Env {
		return selfupdate.Env{
			Run: func(_ context.Context, _, name string, a ...string) (string, int, error) {
				calls = append(calls, name+" "+strings.Join(a, " "))
				if name == "make" {
					return "", makeExit, nil
				}
				return "[update:wt] stale — newer source\n", 0, nil
			},
			Stat:        func(string) bool { return true },
			Interactive: false,
			Yes:         yes,
			Out:         cmd.OutOrStdout(),
		}
	}
	h.offerRestart = func(*cobra.Command, servestate.Store) error { offered = true; return nil }
	root := rootCmdWith(fakeDeps, h)
	var buf bytes.Buffer
	root.SetOut(&buf)
	root.SetErr(&buf)
	root.SetArgs(append([]string{"update"}, args...))
	err = root.Execute()
	return buf.String(), err, calls, offered
}

// TestUpdateOffersRestartAfterSuccess proves a successful update runs make and
// then offers the restart. Why: serve keeps the old binary until restarted.
func TestUpdateOffersRestartAfterSuccess(t *testing.T) {
	_, err, calls, offered := updateRig(t, 0, "--yes")
	if err != nil || !offered || len(calls) != 1 || calls[0] != "make -C /r install-all" {
		t.Errorf("err %v offered %v calls %q", err, offered, calls)
	}
}

// TestUpdateNoRestartOfferOnFailureOrCheck proves a failed update (exit 2) and
// --check offer no restart. Why: nothing new is installed to load.
func TestUpdateNoRestartOfferOnFailureOrCheck(t *testing.T) {
	_, err, _, offered := updateRig(t, 2, "--yes")
	if exitcode.Of(err) != 2 || offered {
		t.Errorf("failed make: err %v offered %v", err, offered)
	}
	out, err, calls, offered := updateRig(t, 0, "--check")
	if err != nil || offered || len(calls) != 1 || !strings.Contains(out, "Update available") {
		t.Errorf("check: out %q err %v offered %v calls %q", out, err, offered, calls)
	}
}

// TestUpdateLeavesTheServerNoteToWt proves wt-model update prints none of
// wt update's "a running wt-model serve keeps the old build" note, on success
// or with --check. Why: wt-model update offers the restart itself, so the note
// would repeat it.
func TestUpdateLeavesTheServerNoteToWt(t *testing.T) {
	for _, args := range [][]string{{"--yes"}, {"--check"}} {
		out, err, _, _ := updateRig(t, 0, args...)
		if err != nil || strings.Contains(out, "keeps the old build") {
			t.Errorf("%v: err %v out %q", args, err, out)
		}
	}
}

// TestUpdateNoTerminalIsExit3 proves no terminal and no --yes is exit 3, make
// never runs and no restart is offered. Why: no accidental update.
func TestUpdateNoTerminalIsExit3(t *testing.T) {
	_, err, calls, offered := updateRig(t, 0)
	if exitcode.Of(err) != 3 || len(calls) != 0 || offered {
		t.Errorf("err %v calls %q offered %v", err, calls, offered)
	}
}

// TestOfferRestartWithoutTerminalSaysSo proves the real offer, with no
// terminal, prints the 'wt-model restart' hint and returns nil without
// touching the service. Why: a scripted update must not fail or restart.
func TestOfferRestartWithoutTerminalSaysSo(t *testing.T) {
	h := testHost()
	c := &cobra.Command{}
	var buf bytes.Buffer
	c.SetOut(&buf)
	if err := h.realOfferRestart(c, servestate.Store{}); err != nil || !strings.Contains(buf.String(), "wt-model restart") {
		t.Errorf("err %v out %q", err, buf.String())
	}
}

// TestUpdateWithoutCheckoutRefuses proves `wt-model update` with no usable
// checkout is exit 1 saying this build records no checkout, and makes
// no Fetch or Run call. Why: only wt has a client install path.
func TestUpdateWithoutCheckoutRefuses(t *testing.T) {
	var touched bool
	h := testHost()
	h.updateRoot = func() string { return "/gone" }
	h.updateEnv = func(cmd *cobra.Command, yes bool) selfupdate.Env {
		return selfupdate.Env{
			Run: func(context.Context, string, string, ...string) (string, int, error) {
				touched = true
				return "", 0, nil
			},
			Fetch: func(context.Context, string) ([]byte, error) { touched = true; return nil, nil },
			Stat:  func(string) bool { return false },
			Yes:   yes,
			Out:   cmd.OutOrStdout(),
		}
	}
	root := rootCmdWith(fakeDeps, h)
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"update", "--yes"})
	err := root.Execute()
	if exitcode.Of(err) != 1 || touched || err == nil || !strings.Contains(err.Error(), "records no checkout") {
		t.Errorf("err %v exit %d touched %v", err, exitcode.Of(err), touched)
	}
}
