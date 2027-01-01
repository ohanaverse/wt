// wt-model token — look at the model server's token file and replace it:
// `status` says whether the file is sound and whether the running server
// holds it, `rotate` writes a generated token, restarts the server onto it,
// verifies and names the places that may still hold the old one. None prints
// a token: the fingerprint (8 hex of a domain-separated SHA-256) is
// all that is ever shown.
package main

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/ohanaverse/wt/internal/exitcode"
	"github.com/ohanaverse/wt/internal/modelsetup"
	"github.com/ohanaverse/wt/internal/servestate"
	"github.com/ohanaverse/wt/internal/tokenfile"
	"github.com/spf13/cobra"
)

// tokenCmd is the `wt-model token` group. rec is where the running server
// keeps its runtime record, read by its subcommands.
func tokenCmd(h *host, rec servestate.Store) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "token",
		Short: "Check, rotate and copy the model server's token; add and revoke named client tokens",
		Long: "Commands for the wt-model server's token file: status shows whether the\n" +
			"file is sound and whether the running server accepts it (and lists the\n" +
			"named client tokens), rotate replaces it with a generated token, and\n" +
			"copy-to sends it to wt on another machine over ssh. add and revoke make\n" +
			"and remove a named client token, so a peer holds a token of its own with\n" +
			"only the grants it needs. demote-default takes header mode and admin off\n" +
			"the token file's token once the host token 'host' holds them, and\n" +
			"restore-default gives them back. A token value is never printed; a\n" +
			"fingerprint (8 hex characters) stands for it.",
		Args: cobra.NoArgs,
	}
	cmd.AddCommand(tokenStatusCmd(h, rec), tokenRotateCmd(h, rec), tokenCopyToCmd(h, rec), tokenAddCmd(h, rec), tokenRevokeCmd(h, rec),
		tokenDemoteCmd(h, rec), tokenRestoreCmd(h, rec))
	return cmd
}

// tokenStatusCmd is `wt-model token status [--scan-transcripts]`.
func tokenStatusCmd(h *host, rec servestate.Store) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show the token file, whether the running server holds it, and where copies are",
		Long: "Read-only. Prints the token file (path, mode, modified time and\n" +
			"fingerprint), the running server, whether the server accepts the file's\n" +
			"token (answered by pinging it with that token: yes, no, or not reachable\n" +
			"with the reason), the client copies on this machine and the files that\n" +
			"hold the current value (names only, never a line).\n\n" +
			"The scan reads a fixed list of files (the [model-server] token file when\n" +
			"it is another path, the remote client file, pi's models.json, slot\n" +
			"profiles, config.toml). --scan-transcripts adds the agents' session\n" +
			"transcripts (~/.claude/projects, pi sessions), bounded in time; it is\n" +
			"off by default because those directories can be large.\n\n" +
			"Exit codes:\n" +
			"  0  printed, whatever the state (a loose file included)\n" +
			"  1  could not: no readable token file, or config.toml cannot be read\n" +
			"     (the block is printed first)\n" +
			"  2  not used\n" +
			"  3  not used",
		Example: "  wt-model token status\n  wt-model token status --scan-transcripts",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			scan, _ := cmd.Flags().GetBool("scan-transcripts")
			env := h.serviceEnv()
			env.Record = rec
			// One reading of the server, sessions included, serves the block,
			// the named rows and the readers of default.
			st := modelsetup.ObserveService(cmd.Context(), env, modelsetup.ServiceObserve{})
			s := modelsetup.TokenStatusOf(cmd.Context(), env, st, modelsetup.TokenStatusWant{ScanTranscripts: scan})
			// The named tokens: a degraded directory is the first line,
			// the per-name rows follow the default's block.
			var degraded string
			var named []string
			if tokenFileProblem(s.File) == "" && s.File.Path != "" {
				degraded, named = namedStatus(cmd.Context(), env, st, s.File.Path)
			}
			if degraded != "" {
				fmt.Fprintf(cmd.OutOrStdout(), "degraded     %s\n", degraded)
			}
			// A short token is a "warning" row of the block, printed once
			// there and not again on stderr (#820).
			fmt.Fprint(cmd.OutOrStdout(), s.Format())
			for _, l := range named {
				fmt.Fprintln(cmd.OutOrStdout(), l)
			}
			if tokenFileProblem(s.File) == "" && s.File.Path != "" {
				for _, l := range h.defaultReaderLines(cmd.Context(), env, st, s.File.Path) {
					fmt.Fprintln(cmd.OutOrStdout(), l)
				}
			}
			if reason := tokenFileProblem(s.File); reason != "" {
				return exitcode.New(1, fmt.Errorf("no readable token file at %s: %s", s.File.Path, reason), false)
			}
			if s.ConfigErr != "" {
				return exitcode.New(1, fmt.Errorf("config.toml cannot be read: %s", s.ConfigErr), false)
			}
			return nil
		},
	}
	cmd.Flags().Bool("scan-transcripts", false, "Also scan the agents' session transcripts for the current token (bounded; can be slow)")
	return cmd
}

// tokenFileProblem is why the token file cannot be read, "" when it can or
// when it is only loose (a loose file is a state status reports, not a
// failure). The leading "token file PATH " of the engine's sentence is cut:
// the error already names the path.
func tokenFileProblem(f modelsetup.TokenFileState) string {
	if f.HasKind && f.Kind == tokenfile.KindLoose {
		return ""
	}
	if f.Problem == "" {
		return ""
	}
	return strings.TrimPrefix(f.Problem, "token file "+f.Path+" ")
}

// tokenRotateCmd is `wt-model token rotate [--dry-run] [--yes] [--no-restart]
// [--scan-transcripts]`.
func tokenRotateCmd(h *host, rec servestate.Store) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "rotate",
		Short: "Replace the token with a generated one, restart the server and name the stale copies",
		Long: "Replace the wt-model token file with a generated token (32 random bytes,\n" +
			"mode 0600; the old token is not kept anywhere), restart the server onto\n" +
			"it, check that the new server accepts it and print the new fingerprint.\n" +
			"Then it names the known files that still hold the old token and the\n" +
			"holders no scan can look at: running agent sessions, which must be\n" +
			"relaunched, and remote clients, which need the new token.\n\n" +
			"Every refusal comes before anything is written: a token file that is a\n" +
			"symlink, a directory or another user's, a server that is not the\n" +
			"agent's, an agent that cannot be restarted. It prints the plan, asks\n" +
			"(--yes answers; with no terminal and no --yes: exit 3, nothing changed),\n" +
			"and a restart cuts the requests in flight of the server's client\n" +
			"sessions, which the question counts. --no-restart writes the file only,\n" +
			"says the server still holds the old token and prints the serve command\n" +
			"to restart by hand. --scan-transcripts adds the agents' session\n" +
			"transcripts to the stale-copy scan (bounded; can be slow). The report\n" +
			"is printed whenever the new token was written, even when the restart\n" +
			"could not be confirmed. A token value is never printed.\n\n" +
			"--name NAME rotates one named client token instead (see 'token add'): its\n" +
			"file is replaced by a generated value with its grants kept, no restart is\n" +
			"needed (the server reads its token directory every second), the server is\n" +
			"asked until it accepts the new value and refuses the old one, and the\n" +
			"stale-copy report covers this run only (the old value is not kept). Send\n" +
			"the new value with 'copy-to HOST --name NAME'. --no-restart does not\n" +
			"apply to it, and 'default' is rotated without --name. A name with no file\n" +
			"or a malformed index.toml is refused with nothing written.\n\n" +
			"Exit codes:\n" +
			"  0  rotated and the new server answers (or --dry-run, or --no-restart\n" +
			"     wrote the file)\n" +
			"  1  could not start, no restart issued (a refused token file, no agent\n" +
			"     to restart, a bad flag, a failed write; after a failed write the\n" +
			"     file's content is unconfirmed: 'wt-model token status' shows it)\n" +
			"  2  the token was written or the restart issued but the new server did\n" +
			"     not answer in time; the stale-copy report is still printed; run\n" +
			"     'wt-model restart', then 'wt-model token status'\n" +
			"  3  approval missing or declined",
		Example: "  wt-model token rotate --dry-run\n  wt-model token rotate --yes\n  wt-model token rotate --yes --no-restart\n  wt-model token rotate --name vm-build",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dry, _ := cmd.Flags().GetBool("dry-run")
			yes, _ := cmd.Flags().GetBool("yes")
			noRestart, _ := cmd.Flags().GetBool("no-restart")
			scan, _ := cmd.Flags().GetBool("scan-transcripts")
			if cmd.Flags().Changed("name") {
				name, _ := cmd.Flags().GetString("name")
				return runTokenRotateNamed(cmd.Context(), h, rec, cmd.OutOrStdout(), rotateNamedOpts{
					Name: name, DryRun: dry, Yes: yes, NoRestart: noRestart, ScanTranscript: scan,
				})
			}
			// The report is the same on success and on a failure after the
			// write: the old token is stale either way, and only this run
			// still holds it.
			report := func(out io.Writer, r modelsetup.ServiceResult) {
				printStaleReport(out, r.Stale)
			}
			return h.runServicePlan(cmd, rec, serviceRun{
				Want: modelsetup.ServiceWant{
					Op: modelsetup.OpRotate, NoRestart: noRestart, ScanTranscripts: scan,
				},
				DryRun: dry,
				Yes:    yes,
				Success: func(out io.Writer, r modelsetup.ServiceResult) {
					if noRestart {
						fmt.Fprintf(out, "wt-model: token written: fingerprint %s (server not restarted)\n", r.NewFingerprint)
					} else {
						fmt.Fprintf(out, "wt-model: token rotated: fingerprint %s\n", r.NewFingerprint)
					}
					report(out, r)
				},
				Failure: report,
			})
		},
	}
	cmd.Flags().String("name", "", "Rotate this named client token instead of the token file: replaced in place with its grants kept, no restart")
	cmd.Flags().Bool("dry-run", false, "Print the plan and change nothing")
	cmd.Flags().Bool("yes", false, "Rotate without asking, also when client sessions use the server")
	cmd.Flags().Bool("no-restart", false, "Write the new token file only; the server keeps the old token until it restarts")
	cmd.Flags().Bool("scan-transcripts", false, "Also scan the agents' session transcripts for the old token (bounded; can be slow)")
	return cmd
}

// printStaleReport writes where the old token may still be held: the files
// that hold it, the locations the scan could not read, then each reminder.
// Names only, never a line of any file.
func printStaleReport(out io.Writer, s modelsetup.StaleReport) {
	switch {
	case s.NoToken:
		fmt.Fprintln(out, "the old token could not be read: no scan for its copies was made")
	case len(s.Holding) > 0:
		fmt.Fprintf(out, "files still holding the old token: %s\n", strings.Join(s.Holding, ", "))
	default:
		fmt.Fprintln(out, "no known file holds the old token")
	}
	for _, sk := range s.Skipped {
		fmt.Fprintf(out, "not fully scanned: %s\n", sk)
	}
	for _, r := range s.Reminders {
		fmt.Fprintln(out, r)
	}
}

// namedStatus loads the token directory the way serve does and builds the
// per-name rows of `token status`. A default file that cannot be loaded gives
// nothing (the default's own block says why).
func namedStatus(ctx context.Context, env modelsetup.Env, st modelsetup.ServiceState, defaultFile string) (degraded string, rows []string) {
	dir := namedTokenDir(st)
	if dir == "" {
		return "", nil
	}
	// A directory that cannot be trusted gives a default-only store AND an
	// error: the store's Degraded line is what status shows.
	store, _ := tokenfile.LoadStore(defaultFile, dir)
	if store == nil {
		return "", nil
	}
	return namedTokenRows(ctx, env, st, store, dir)
}
