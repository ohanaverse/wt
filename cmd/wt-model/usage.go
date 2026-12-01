// wt-model usage — what each alias and each served model handled over a
// window. It reads the registry's alias chains and LiteLLM's spend log
// directly on the host (the model server's /usage endpoint builds the same
// report for `wt usage`), so it works with serve stopped.
package main

import (
	"fmt"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/cli"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/usagereport"
	"github.com/ohanaverse/local-ai-setup/wt/internal/usageview"
	"github.com/spf13/cobra"
)

func usageCmd(h *host) *cobra.Command {
	var sinceFlag string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "usage",
		Short: "Show usage by alias and served model",
		Long: "Show what each gateway alias and each served model handled over a window:\n" +
			"one block per alias (the slot aliases first) with every target of its chain\n" +
			"and what it served, then one table of the served models. Reads the registry\n" +
			"and LiteLLM's spend log directly, so it works with serve stopped; `wt usage`\n" +
			"shows the same report through a model server.\n\n" +
			"--since is a duration (90m, 6h) or whole days (2d), from 1m to 90d; the window\n" +
			"is the time before now, and the default is 1h.\n\n" +
			"Every dollar amount is an estimate: LiteLLM's list price for the tokens logged,\n" +
			"not a bill, and a subscription model's spend (claude-subscription) is the list\n" +
			"price of the tokens it served. The report prints the amounts plain, so they\n" +
			"stay aligned.\n\n" +
			"Exit 0 means the report was printed. Exit 1 means it was not, or not whole:\n" +
			"a bad --since (nothing is queried), or usage that could not be read (no LiteLLM\n" +
			"database is named, or the spend log did not answer). In that last case the\n" +
			"alias chains are still printed, with no counts, and one stderr line says why.\n" +
			"With --json the document (usage-report.sample.json) is printed either way, and\n" +
			"usage_status says which; the stderr line is dropped.",
		Example: "  wt-model usage\n  wt-model usage --since 6h\n  wt-model usage --since 2d --json",
		Args:    cobra.NoArgs,
		// An unreadable log is the expected failure here, not a usage mistake.
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			since, err := cli.ParseSince(sinceFlag)
			if err != nil {
				return err
			}
			// The load error only: this reads the alias chains and writes
			// nothing, so a validation gap elsewhere must not hide the report.
			cfg, loadErr := h.hostConfig()
			if loadErr != nil {
				return config.ConfigError(loadErr)
			}
			// Whole seconds, as the wire carries them, so the window
			// queried is the window reported: the report's as_of carries
			// whole seconds (RFC 3339), so the clock is cut to the second
			// too and both window edges land on the second the report names.
			since = since.Truncate(time.Second)
			asOf := h.usageNow().UTC().Truncate(time.Second)
			in := usagereport.Input{Cfg: cfg, AsOf: asOf, Since: since}
			in.Rows, in.Err = h.usageQuery(cmd.Context(), asOf.Add(-since), asOf)
			rep := usagereport.Build(in)

			out := cmd.OutOrStdout()
			if asJSON {
				if err := writeIndentedJSON(out, rep); err != nil {
					return err
				}
			} else {
				fmt.Fprint(out, usageview.Render(rep, h.stdoutWidth()))
			}
			// The report carries no reason for not_configured (its text can
			// name host paths); here on the host the query error is in hand,
			// and it names the file it read and the fix.
			detail := ""
			if in.Err != nil {
				detail = in.Err.Error()
			}
			problem := usageview.Problem(rep, detail)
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
