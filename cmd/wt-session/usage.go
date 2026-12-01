// wt usage — what each alias and each served model handled over a window,
// as the model server reports it. It is the session twin of `wt-model usage`,
// which builds the same report on the host from the registry and LiteLLM's
// spend log; this one asks the server (GET usage), so a session machine with
// no registry and no database can read it.
package main

import (
	"errors"
	"fmt"

	"github.com/ohanaverse/local-ai-setup/wt/internal/cli"
	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelclient"
	"github.com/ohanaverse/local-ai-setup/wt/internal/usageview"
	"github.com/spf13/cobra"
)

// usageStill is the clause every refusal of `wt usage` ends with.
const usageStill = "usage is not shown"

func usageCmd(a *app) *cobra.Command {
	var sinceFlag string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "usage",
		Short: "Show usage by alias and served model",
		Long: "Show what each gateway alias and each served model handled over a window:\n" +
			"one block per alias (the slot aliases first) with every target of its chain\n" +
			"and what it served, then one table of the served models. The model server\n" +
			"builds the report from its registry and LiteLLM's spend log, so this needs a\n" +
			"model server ([model-server] in config.toml, or WT_MODEL_URL); on the host,\n" +
			"`wt-model usage` prints the same report with serve stopped.\n\n" +
			"--since is a duration (90m, 6h) or whole days (2d), from 1m to 90d; the window\n" +
			"is the time before now, and the default is 1h.\n\n" +
			"Every dollar amount is an estimate: LiteLLM's list price for the tokens logged,\n" +
			"not a bill, and a subscription model's spend (claude-subscription) is the list\n" +
			"price of the tokens it served. The report prints the amounts plain, so they\n" +
			"stay aligned.\n\n" +
			"Exit 0 means the report was printed. Exit 1 means it was not, or not whole:\n" +
			"a bad --since (nothing is asked), no model server, a server that predates\n" +
			"usage, or usage the server could not read (no LiteLLM database is named, or\n" +
			"the spend log did not answer). In that last case the alias chains are still\n" +
			"printed, with no counts, and one stderr line says why. With --json the\n" +
			"document (usage-report.sample.json) is printed either way, and usage_status\n" +
			"says which; the stderr line is dropped.",
		Example: "  wt usage\n  wt usage --since 6h\n  wt usage --since 2d --json",
		Args:    cobra.NoArgs,
		// An unreadable log is the expected failure here, not a usage mistake.
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			since, err := cli.ParseSince(sinceFlag)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			// openModels' errors carry their own tail: not wrapped again.
			ms, err := a.openModels(ctx, usageStill)
			if err != nil {
				return remoteExit(err)
			}
			rep, err := ms.client.Usage(ctx, since)
			if err != nil {
				if modelclient.IsCode(err, modelapi.CodeNotFound) {
					return exitcode.New(1, errors.New("this model server predates usage — update wt-model and restart wt-model serve"), false)
				}
				return remoteExit(modelclient.Still(err, usageStill))
			}

			out := cmd.OutOrStdout()
			if asJSON {
				if err := writeJSON(out, rep); err != nil {
					return err
				}
			} else {
				fmt.Fprint(out, usageview.Render(rep, a.hooks.width()))
			}
			problem := usageview.Problem(rep, usageNotConfiguredRemote)
			if problem == nil {
				return nil
			}
			return exitcode.New(1, problem, asJSON)
		},
	}
	cmd.Flags().StringVar(&sinceFlag, "since", "1h", "window to report: a duration or whole days, 1m to 90d (90m, 6h, 2d)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print one JSON document (docs/contracts/usage-report.sample.json)")
	return cmd
}

// usageNotConfiguredRemote is the detail of a not_configured report on a
// session machine: the report carries no reason (the host's own text can name
// its paths), and only `wt-model usage` on the host has the query error.
const usageNotConfiguredRemote = "the model server names no LiteLLM database — run 'wt-model usage' on the model server's host to see why"
