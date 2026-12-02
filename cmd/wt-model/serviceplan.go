// The service plan driver: the one non-TTY flow every command that changes
// the running model server shares (`wt-model restart` now; rotate and copy-to
// later). It observes the machine, builds the plan, says what it will do,
// asks (or is told --yes), applies it and maps the outcome to the exit codes.
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/charmbracelet/x/term"
	"github.com/ohanaverse/local-ai-setup/wt/internal/cli"
	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelsetup"
	"github.com/ohanaverse/local-ai-setup/wt/internal/servestate"
	"github.com/spf13/cobra"
)

// serviceRun is one run of the service plan driver.
type serviceRun struct {
	// Want is what the engine is asked for.
	Want modelsetup.ServiceWant
	// DryRun prints the plan and changes nothing.
	DryRun bool
	// Yes answers the confirmation.
	Yes bool
	// Success prints the command's own outcome line on stdout after a plan
	// that ran to the end; it is not called for a failure or a dry run.
	Success func(out io.Writer, r modelsetup.ServiceResult)
	// Failure prints the command's own report on stdout after a plan that
	// failed *after* changing something (exit 2). It runs before the recovery
	// note, so the returned error is still the last line. A rotate needs it:
	// the old token is kept nowhere, so the stale-copy report computed on
	// that path can never be rebuilt by a later command.
	Failure func(out io.Writer, r modelsetup.ServiceResult)
}

// quietWriter passes writes to w and swallows its errors: a closed pipe on a
// progress line must never stop a restart that has begun.
type quietWriter struct{ w io.Writer }

func (q quietWriter) Write(p []byte) (int, error) {
	_, _ = q.w.Write(p)
	return len(p), nil
}

// runServicePlan observes the service state (the runtime record read through
// rec, the store the command was registered with), plans, prints the plan,
// asks, applies and maps the outcome:
//
//	refusal (nothing changed) 1; approval missing or declined 3;
//	a failure before any change 1; a failure after a change was issued 2.
//
// The plan's advice is printed once, inside the plan on stdout (Format lists
// it, a warning labeled), never again on stderr (#820); stderr carries the
// progress lines and the apply's own warnings and notes. A token value is in
// none of it: the engine reads the token file into a local for the ping and
// the plan, the result and the errors hold paths and fingerprints at most.
func (h *host) runServicePlan(cmd *cobra.Command, rec servestate.Store, run serviceRun) error {
	out := quietWriter{cmd.OutOrStdout()}
	errOut := quietWriter{cmd.ErrOrStderr()}

	env := h.serviceEnv()
	env.Record = rec

	st := modelsetup.ObserveService(cmd.Context(), env, modelsetup.ServiceObserve{})
	plan, err := modelsetup.BuildServicePlan(st, run.Want)
	if err != nil {
		return exitcode.New(1, err, false)
	}
	fmt.Fprint(out, plan.Format())
	if run.DryRun {
		return nil
	}
	if !run.Yes {
		// The question is asked on the terminal, whatever stdout is. With
		// stdout redirected the plan, and so the warnings in it, goes to the
		// file, so a person at the terminal would be asked without them: the
		// warnings are said on stderr then (and only then, #820).
		if f, ok := cmd.OutOrStdout().(*os.File); ok && !term.IsTerminal(f.Fd()) {
			for _, a := range plan.Advice {
				if a.Warning {
					fmt.Fprintf(errOut, "wt-model: warning: %s\n", a.Text)
				}
			}
		}
		ok, err := h.confirmChange(plan.Question)
		if err != nil {
			return cli.NoTerminalRefusal(err, "--yes", "nothing was changed")
		}
		if !ok {
			return cli.Declined("nothing was changed")
		}
	}

	progress := func(line string) { fmt.Fprintf(errOut, "wt-model: %s\n", line) }
	res := modelsetup.ApplyService(cmd.Context(), env, plan, progress)
	for _, w := range res.Warnings {
		fmt.Fprintf(errOut, "wt-model: warning: %s\n", w)
	}
	for _, n := range res.Notes {
		fmt.Fprintf(errOut, "wt-model: note: %s\n", n)
	}
	if res.Err != nil {
		// A failure after a change still prints the command's report (for a
		// rotate, who holds the old token). Before any change there is
		// nothing to report: the scan's answer would be a false "none".
		if run.Failure != nil && res.Changed {
			run.Failure(out, res)
		}
		// The recovery goes first: the returned error is what main reports
		// as the one "wt-model:" line, and it must be the last thing said.
		if res.Recovery != "" {
			fmt.Fprintf(errOut, "wt-model: note: %s\n", res.Recovery)
		}
		code := 1
		if res.Changed {
			code = 2
		}
		return exitcode.New(code, res.Err, false)
	}
	if run.Success != nil {
		run.Success(out, res)
	}
	return nil
}
