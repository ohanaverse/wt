// wt-model restart — restart the running model server so it loads what is on
// disk (its token file, config.toml, a changed LaunchAgent plist): one
// launchctl kickstart -k, planned, confirmed and waited for.
package main

import (
	"fmt"
	"io"

	"github.com/ohanaverse/local-ai-setup/wt/internal/modelsetup"
	"github.com/ohanaverse/local-ai-setup/wt/internal/servestate"
	"github.com/spf13/cobra"
)

// restartCmd is `wt-model restart [--dry-run] [--yes] [--reload]`. rec is
// where the running server keeps its runtime record: the client sessions the
// question counts and the wait for the new server are read through it.
func restartCmd(h *host, rec servestate.Store) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "restart",
		Short: "Restart the model server so it loads its token file and settings",
		Long: "Restart the wt-model server of this machine's LaunchAgent so it re-reads\n" +
			"what is on disk: its token file, config.toml, and the plist.\n\n" +
			"It prints the plan, asks (--yes answers; with no terminal and no --yes:\n" +
			"exit 3, nothing changed), restarts, and waits until the new server\n" +
			"answers with the token file's current content. The default is one\n" +
			"'launchctl kickstart -k': the job is never unloaded. --reload, and a\n" +
			"plist that differs from what the job runs, take the bootout/bootstrap\n" +
			"path instead, which leaves the server unloaded for a moment: run that\n" +
			"from a plain terminal, not from a session that uses this server.\n\n" +
			"Client sessions of the server lose the requests in flight; the question\n" +
			"says how many sessions use it. A token value is never printed.\n\n" +
			"Exit codes:\n" +
			"  0  restarted and answering (or --dry-run)\n" +
			"  1  could not start, nothing changed (no agent, not macOS, the running\n" +
			"     server is not the agent's, a bad token file or [gateway] TLS pair, a\n" +
			"     hand-written plist wt cannot restart, a refused bootout, a bad flag)\n" +
			"  2  the restart was issued but the new server did not answer in time, or\n" +
			"     a reload step after an accepted bootout failed\n" +
			"  3  approval missing or declined",
		Example: "  wt-model restart --dry-run\n  wt-model restart --yes",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dry, _ := cmd.Flags().GetBool("dry-run")
			yes, _ := cmd.Flags().GetBool("yes")
			reload, _ := cmd.Flags().GetBool("reload")
			return h.runServicePlan(cmd, rec, serviceRun{
				Want:   modelsetup.ServiceWant{Op: modelsetup.OpRestart, Reload: reload},
				DryRun: dry,
				Yes:    yes,
				Success: func(out io.Writer, r modelsetup.ServiceResult) {
					fmt.Fprintf(out, "wt-model: restarted: pid %d, listening %s\n", r.PID, r.Listen)
				},
			})
		},
	}
	cmd.Flags().Bool("dry-run", false, "Print the plan and change nothing")
	cmd.Flags().Bool("yes", false, "Restart without asking, also when client sessions use the server")
	cmd.Flags().Bool("reload", false, "Unload and load the LaunchAgent (bootout, bootstrap) instead of a kickstart; run it from a plain terminal")
	return cmd
}
