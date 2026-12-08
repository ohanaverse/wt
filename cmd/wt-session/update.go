package main

import (
	"fmt"

	"github.com/ohanaverse/local-ai-setup/wt/internal/buildinfo"
	"github.com/ohanaverse/local-ai-setup/wt/internal/selfupdate"
	"github.com/spf13/cobra"
)

// realUpdateEnv builds the Env of one `wt update` run. The question is asked
// on /dev/tty (cli.AskOnTTY), so piped input can never authorise an update.
func realUpdateEnv(cmd *cobra.Command, yes bool) selfupdate.Env {
	return selfupdate.RealEnv(cmd.OutOrStdout(), cmd.ErrOrStderr(), yes, stdinTTY(), promptReplace)
}

// realUpdateRoot is the checkout this binary was built in (empty for a tarball).
func realUpdateRoot() string { return buildinfo.Current().RepoRoot }

// updateCmd is `wt update [--check] [--yes]`; envFor and root are per-call seams.
func updateCmd(envFor func(cmd *cobra.Command, yes bool) selfupdate.Env, root func() string) *cobra.Command {
	var check, yes bool
	var ref string
	c := &cobra.Command{
		Use:   "update",
		Short: "Rebuild and reinstall wt from the checkout it was built in",
		Long: "Update wt, wt-session and wt-model from the repo checkout this binary was\n" +
			"built in (only make install / install-all record one): it runs\n" +
			"'make -C <checkout> install-all' on the checkout as it stands ('git pull'\n" +
			"it first for newer commits), which also installs llmbench and modeltiers\n" +
			"(uv venvs) and refreshes the wt-repo-cleanup skill for each agent on PATH.\n" +
			"It asks first (--yes answers; with no terminal and no --yes: exit 3,\n" +
			"nothing run). A running wt-model serve keeps the old build until\n" +
			"'wt-model restart'. --check runs the checkout's bin/update/wt --check\n" +
			"instead and changes nothing.\n\n" +
			"With no usable checkout (a client installed by install.sh or make\n" +
			"install-client, or a checkout that is gone) it downloads\n" +
			"install.sh for --ref (default: the ref this build was installed from, else\n" +
			"HEAD), shows its URL and size, asks, and runs it with bash. --check there\n" +
			"compares this build's commit with the ref's head and runs nothing; it exits 0\n" +
			"for both current and available, so read the 'Update available' line.\n\n" +
			"Exit codes:\n" +
			"  0  updated, or up to date or update available (--check)\n" +
			"  1  could not start or could not check (bad --ref, download failed)\n" +
			"  2  the update or the check failed\n" +
			"  3  approval missing or declined, or the check reports a manual step",
		Example:       "  wt update --check\n  wt update --yes\n  wt update --ref main",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			env := envFor(cmd, yes)
			if _, ok := selfupdate.CheckoutScript(root(), env); !ok {
				if r := root(); r != "" {
					// A full install records its checkout; say why install.sh
					// runs instead of make.
					fmt.Fprintf(cmd.ErrOrStderr(), "wt: note: the checkout this build was made in (%s) is gone; updating as a repo-less client\n", r)
				}
				if !cmd.Flags().Changed("ref") {
					ref = buildinfo.Current().Ref
					if ref == "" {
						ref = "HEAD"
					}
				}
				code, err := selfupdate.RunClient(cmd.Context(), ref, check, yes, env)
				return selfupdate.Result(code, err)
			}
			if cmd.Flags().Changed("ref") {
				fmt.Fprintf(cmd.ErrOrStderr(), "wt: --ref applies only to a machine without a checkout; updating from %s\n", root())
			}
			code, err := selfupdate.RunCheckout(cmd.Context(), root(), check, env)
			if code == 0 && err == nil && !check {
				// install-all rebuilt wt-model too, but only `wt-model update`
				// offers the restart that loads it.
				fmt.Fprintln(cmd.ErrOrStderr(), "wt: note: a running wt-model serve keeps the old build until 'wt-model restart'")
			}
			return selfupdate.Result(code, err)
		},
	}
	c.Flags().BoolVar(&check, "check", false, "only report whether an update is available; change nothing")
	c.Flags().BoolVar(&yes, "yes", false, "update without asking")
	c.Flags().StringVar(&ref, "ref", "", "git ref to install from when there is no checkout (default: the installed ref, else HEAD)")
	return c
}
