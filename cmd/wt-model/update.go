package main

import (
	"errors"
	"fmt"
	"io"

	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelsetup"
	"github.com/ohanaverse/local-ai-setup/wt/internal/selfupdate"
	"github.com/ohanaverse/local-ai-setup/wt/internal/servestate"
	"github.com/spf13/cobra"
)

// realUpdateEnv is the Env of a real `wt-model update`: the question is asked
// on the controlling terminal (confirmChange), so piped input never answers it.
func (h *host) realUpdateEnv(cmd *cobra.Command, yes bool) selfupdate.Env {
	return selfupdate.RealEnv(cmd.OutOrStdout(), cmd.ErrOrStderr(), yes, h.stdinTTY(), h.confirmChange)
}

// realOfferRestart offers `wt-model restart` after an update: the running
// server keeps the old binary until it restarts. It runs the restart's own
// plan, which prints it and asks (naming the live client sessions). With no
// terminal, an answer of no, or a restart that could not start, the update
// still stands: it says to run `wt-model restart` and returns nil. A restart
// that was issued and did not answer is returned (exit 2).
func (h *host) realOfferRestart(cmd *cobra.Command, rec servestate.Store) error {
	out := cmd.OutOrStdout()
	note := func(why string) {
		fmt.Fprintf(out, "wt-model: the running server still runs the old binary (%s); run 'wt-model restart' to load the new one\n", why)
	}
	if !h.stdinTTY() {
		note("no terminal to ask on")
		return nil
	}
	err := h.runServicePlan(cmd, rec, serviceRun{
		Want: modelsetup.ServiceWant{Op: modelsetup.OpRestart},
		Success: func(w io.Writer, r modelsetup.ServiceResult) {
			fmt.Fprintf(w, "wt-model: restarted: pid %d, listening %s\n", r.PID, r.Listen)
		},
	})
	switch exitcode.Of(err) {
	case 2:
		return err
	}
	if err != nil {
		note(err.Error())
	}
	return nil
}

// updateCmd is `wt-model update [--check] [--yes]`.
func updateCmd(h *host, rec servestate.Store) *cobra.Command {
	var check, yes bool
	c := &cobra.Command{
		Use:   "update",
		Short: "Rebuild and reinstall wt-model from the checkout it was built in",
		Long: "Update wt, wt-session and wt-model from the repo checkout this binary was\n" +
			"built in: it runs 'make -C <checkout> install-all' on the checkout as it\n" +
			"stands ('git pull' it first for newer commits), which also installs\n" +
			"llmbench and modeltiers (uv venvs) and refreshes the wt-repo-cleanup\n" +
			"skill for each agent on PATH. It asks first (--yes\n" +
			"answers; with no terminal and no --yes: exit 3, nothing run).\n" +
			"--check runs the checkout's bin/update/wt --check instead and changes nothing.\n\n" +
			"The running server keeps the old binary until it restarts, so after a\n" +
			"successful update on a terminal the restart is offered (the restart's own\n" +
			"plan and question); with no terminal, say 'wt-model restart' next.\n\n" +
			"Exit codes:\n" +
			"  0  updated, or up to date (--check)\n" +
			"  1  could not start (no checkout to update from, make would not run)\n" +
			"  2  the update or the check failed, or the offered restart did not answer\n" +
			"  3  approval missing or declined, or the check reports a manual step",
		Example:       "  wt-model update --check\n  wt-model update --yes",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			env := h.updateEnv(cmd, yes)
			if _, ok := selfupdate.CheckoutScript(h.updateRoot(), env); !ok {
				return exitcode.New(1, errors.New("this wt-model build records no checkout (it was not made by make install or install-all), so an update needs the repo checkout it was built from (none is usable here); update it there with 'wt-model update' or 'make install-all'"), false)
			}
			code, err := selfupdate.RunCheckout(cmd.Context(), h.updateRoot(), check, env)
			if err := selfupdate.Result(code, err); err != nil {
				return err
			}
			if check {
				return nil
			}
			return h.offerRestart(cmd, rec)
		},
	}
	c.Flags().BoolVar(&check, "check", false, "only report whether an update is available; change nothing")
	c.Flags().BoolVar(&yes, "yes", false, "update without asking (the restart is still asked on a terminal)")
	return c
}
