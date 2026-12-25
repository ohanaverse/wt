// wt-model token demote-default | restore-default: take header mode and admin
// off `default` (the token file) once the host-only token carries them, and
// give them back (design 5.5, #853). The grants live in the [default] table of
// the token directory's index.toml; serve reads it with the directory. No
// token value is printed: a fingerprint stands for it.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/ohanaverse/wt/internal/cli"
	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/exitcode"
	"github.com/ohanaverse/wt/internal/modelping"
	"github.com/ohanaverse/wt/internal/modelsetup"
	"github.com/ohanaverse/wt/internal/servestate"
	"github.com/ohanaverse/wt/internal/tokenfile"
	"github.com/spf13/cobra"
)

// demoteOpts are demote-default's flags: KeepHeaderMode and KeepAdmin keep one
// grant on default (with neither, both are removed).
type demoteOpts struct {
	KeepHeaderMode, KeepAdmin, DryRun, Yes bool
}

// tokenDemoteCmd is `wt-model token demote-default [--header-mode] [--admin]
// [--dry-run] [--yes]`.
func tokenDemoteCmd(h *host, rec servestate.Store) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "demote-default",
		Short: "Take header mode and admin off the token file's token, once the host token holds them",
		Long: "Record in the token directory's index.toml that 'default' (the token\n" +
			"file's token, the one clients copied) no longer has the header mode or the\n" +
			"admin grant (stop and job cancel), so only the host token 'host' has\n" +
			"them. --header-mode keeps the header mode on default and --admin keeps\n" +
			"admin; with neither both are removed.\n\n" +
			"It refuses (nothing written) unless: the host token exists ('wt-model\n" +
			"token add host') and the running server accepts it; the server is this\n" +
			"build or newer (an older one ignores the table: 'wt-model restart'); and\n" +
			"nothing on this host still reads default: WT_MODEL_TOKEN_FILE naming the\n" +
			"token file or a WT_MODEL_TOKEN holding its value are listed for you to\n" +
			"change, never edited. A [model-server] token_file in config.toml naming\n" +
			"the token file is offered a repoint to the host token (shown with both\n" +
			"paths and asked; only that key is written; declining refuses the\n" +
			"demotion, since the host session would break). Client files holding\n" +
			"default's value and live sessions registered under default are listed and\n" +
			"asked about: they are cut off from the demoted grants. --yes answers every\n" +
			"question; --dry-run prints what would be done and changes nothing.\n\n" +
			"After the write it asks the server with default's value until it reports\n" +
			"the new grants (the server reads the directory about once a second, at\n" +
			"most 3 seconds). Undo with 'wt-model token restore-default'.\n\n" +
			"Exit codes:\n" +
			"  0  demoted and the server reports it, or --dry-run\n" +
			"  1  refused, nothing written (no host token, server not reachable or\n" +
			"     older, a reader of default left, a declined config repoint, both\n" +
			"     grants kept, a malformed index)\n" +
			"  2  written but the server did not report the new grants in time: run\n" +
			"     'wt-model token status'\n" +
			"  3  approval missing, or the question about the clients and sessions\n" +
			"     that lose the grants declined (a declined repoint is exit 1)",
		Example: "  wt-model token demote-default --dry-run\n  wt-model token demote-default --yes\n  wt-model token demote-default --header-mode",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var o demoteOpts
			o.KeepHeaderMode, _ = cmd.Flags().GetBool("header-mode")
			o.KeepAdmin, _ = cmd.Flags().GetBool("admin")
			o.DryRun, _ = cmd.Flags().GetBool("dry-run")
			o.Yes, _ = cmd.Flags().GetBool("yes")
			return runTokenDemoteDefault(cmd.Context(), h, rec, cmd.OutOrStdout(), o)
		},
	}
	cmd.Flags().Bool("header-mode", false, "Keep the subscription header mode on default")
	cmd.Flags().Bool("admin", false, "Keep stop and job cancel on default")
	cmd.Flags().Bool("dry-run", false, "Print what would be done and change nothing")
	cmd.Flags().Bool("yes", false, "Answer every question (the config repoint, the clients that lose the grants)")
	return cmd
}

// tokenRestoreCmd is `wt-model token restore-default [--dry-run] [--yes]`.
func tokenRestoreCmd(h *host, rec servestate.Store) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "restore-default",
		Short: "Give the token file's token back header mode and admin",
		Long: "Remove the [default] table from the token directory's index.toml, so\n" +
			"'default' (the token file's token) has the header mode and admin again,\n" +
			"then ask the server with default's value until it reports both. It\n" +
			"needs no host token, so a lost or damaged one is recoverable. A\n" +
			"[model-server] token_file repointed to the host token is left there:\n" +
			"the host token keeps working. It asks first (--yes answers); --dry-run\n" +
			"prints what would be done and changes nothing. A malformed index.toml is\n" +
			"not rewritten: edit or delete its [default] table by hand.\n\n" +
			"Exit codes:\n" +
			"  0  restored and the server reports it, default was not demoted, the\n" +
			"     server is not running (said), or --dry-run\n" +
			"  1  refused, nothing written (a malformed index.toml)\n" +
			"  2  removed but the server did not report both grants in time: run\n" +
			"     'wt-model token status'\n" +
			"  3  approval missing or declined",
		Example: "  wt-model token restore-default --dry-run\n  wt-model token restore-default --yes",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dry, _ := cmd.Flags().GetBool("dry-run")
			yes, _ := cmd.Flags().GetBool("yes")
			return runTokenRestoreDefault(cmd.Context(), h, rec, cmd.OutOrStdout(), dry, yes)
		},
	}
	cmd.Flags().Bool("dry-run", false, "Print what would be done and change nothing")
	cmd.Flags().Bool("yes", false, "Answer the question")
	return cmd
}

// manualIndexFix is the way out when the writer refuses a malformed index.
func manualIndexFix(dir string, err error) error {
	return exitcode.New(1, fmt.Errorf("%s: nothing was written; edit or delete the [default] table in %s by hand, then run 'wt-model token status'", strings.ReplaceAll(err.Error(), "\n", ": "), filepath.Join(dir, tokenfile.IndexName)), false)
}

// pollGrants asks the running server with tok every tokenPollEvery until the
// ping reports want as tok's grants, at most until tokenPollDeadline on the
// host clock. pollNoGrants is a server that accepted tok but reports no grants
// (older than this build). A server that reports tok local-only holds no
// header mode for it whatever index.toml says (the restriction is the file
// name's), so want is judged on what index.toml still decides. got is what the
// server reported on pollConfirmed.
func pollGrants(ctx context.Context, env modelsetup.Env, st modelsetup.ServiceState, tok string, want tokenfile.Grants) (outcome pollOutcome, why string, took time.Duration, reported tokenfile.Grants) {
	start := env.Host.Now()
	deadline := start.Add(tokenPollDeadline)
	for {
		state, reason, got := modelsetup.ProbeToken(ctx, env, st, tok)
		if ctx.Err() != nil {
			return pollInterrupted, "", env.Host.Now().Sub(start), reported
		}
		expect := want
		if got != nil && got.LocalOnly {
			expect.LocalOnly, expect.HeaderMode = true, false
		}
		switch {
		case state == modelsetup.HoldsUnreachable:
			return pollUnreachable, reason, env.Host.Now().Sub(start), reported
		case state == modelsetup.HoldsYes && got == nil:
			return pollNoGrants, "", env.Host.Now().Sub(start), reported
		case state == modelsetup.HoldsYes && *got == expect:
			return pollConfirmed, "", env.Host.Now().Sub(start), *got
		}
		if !env.Host.Now().Before(deadline) {
			return pollTimedOut, "", env.Host.Now().Sub(start), reported
		}
		if env.Host.Sleep(ctx, tokenPollEvery) != nil {
			return pollInterrupted, "", env.Host.Now().Sub(start), reported
		}
	}
}

// defaultRestriction is why default is local-only, "" when it is not (or the
// token file cannot be loaded). It names a file, never a value.
func defaultRestriction(defaultFile, dir string) string {
	s, _ := tokenfile.LoadStore(defaultFile, dir)
	if s == nil {
		return ""
	}
	for _, es := range s.Statuses() {
		if es.Default {
			return modelping.Clean(es.Restriction)
		}
	}
	return ""
}

// effectiveGrants is g as default holds it: none of the header mode while a
// .local file holds its value.
func effectiveGrants(g tokenfile.Grants, local bool) tokenfile.Grants {
	if local {
		g.HeaderMode, g.LocalOnly = false, true
	}
	return g
}

// warnUnenforced says when the running server takes default's value and does
// not report the local-only restriction its files put on it.
func warnUnenforced(ctx context.Context, env modelsetup.Env, st modelsetup.ServiceState, out io.Writer, defTok, restriction string) {
	if restriction == "" || defTok == "" {
		return
	}
	if state, _, got := modelsetup.ProbeToken(ctx, env, st, defTok); state == modelsetup.HoldsYes && (got == nil || !got.LocalOnly) {
		fmt.Fprintln(out, "  warning      the running server does not report default as local-only, so it does not enforce it (an older build, or it has not read the directory yet): run 'wt-model restart' with this build")
	}
}

// olderServerError is guard 2's refusal: the server would ignore [default].
func olderServerError() error {
	return exitcode.New(1, errors.New("the running server is older than this build: it reports no token grants and would ignore the [default] table; restart it onto this build with 'wt-model restart', then run this again; nothing was changed"), false)
}

func runTokenDemoteDefault(ctx context.Context, h *host, rec servestate.Store, out io.Writer, o demoteOpts) error {
	want := tokenfile.Grants{HeaderMode: o.KeepHeaderMode, Admin: o.KeepAdmin}
	if want.HeaderMode && want.Admin {
		return exitcode.New(1, errors.New("--header-mode and --admin together keep both grants: there is nothing to demote (undo a demotion with 'wt-model token restore-default'); nothing was changed"), false)
	}
	env := h.serviceEnv()
	env.Record = rec
	st := modelsetup.ObserveService(ctx, env, modelsetup.ServiceObserve{SkipSessions: true})
	dir := namedTokenDir(st)
	if dir == "" {
		return exitcode.New(1, errors.New("no wt-model home to keep the token directory in (set XDG_CONFIG_HOME or HOME)"), false)
	}
	hostPath := filepath.Join(dir, tokenfile.HostName)
	defaultFile := st.Token.Path

	fmt.Fprintln(out, "demote token default:")
	fmt.Fprintf(out, "  directory    %s\n", dir)
	restriction := defaultRestriction(defaultFile, dir)
	local := restriction != ""
	fmt.Fprintf(out, "  grants       %s\n", grantsText(effectiveGrants(want, local)))
	if local {
		fmt.Fprintf(out, "  local_only   yes: %s\n", restriction)
	}

	// The token file's value: default's, for the confirmation ping. Held in
	// this local only.
	defTok, derr := tokenfile.Load(defaultFile)
	if derr != nil {
		return exitcode.New(1, fmt.Errorf("the token file cannot be read (%s), so the demotion could not be confirmed; nothing was changed", scrubToken(derr, defTok)), false)
	}

	// Guard 1: a valid host token the running server accepts.
	hostTok, herr := tokenfile.ReadNamed(dir, tokenfile.HostName)
	if herr != nil || st.HostToken.Path == "" || filepath.Clean(st.HostToken.Path) != filepath.Clean(hostPath) || st.HostToken.Problem != "" {
		why := "it does not exist"
		switch {
		case herr != nil && !errors.Is(herr, tokenfile.ErrNotFound):
			why = scrubToken(herr, hostTok).Error()
		case herr == nil && st.HostToken.Problem != "":
			why = st.HostToken.Problem
		case herr == nil:
			if st.HostToken.Path == "" {
				why = "the running server reads no token directory"
			} else {
				why = fmt.Sprintf("the running server reads its host token at %s, another directory", st.HostToken.Path)
			}
		}
		return exitcode.New(1, fmt.Errorf("no valid host token at %s (%s): create it with 'wt-model token add host', point this host's own clients at it, then run this again; nothing was changed", hostPath, why), false)
	}
	// The host file must be a token of its own: a copy of the token file, or
	// of a named token sorting before it, is rejected by the server as a
	// duplicate, and its ping matches the other token (fingerprints only).
	if tokenfile.Fingerprint(hostTok) == tokenfile.Fingerprint(defTok) {
		return exitcode.New(1, fmt.Errorf("the host token at %s holds the same value as the token file (fingerprint %s), so the server rejects it as a duplicate: revoke it ('wt-model token revoke host') and create a new one with 'wt-model token add host'; nothing was changed", hostPath, tokenfile.Fingerprint(hostTok)), false)
	}
	if s, _ := tokenfile.LoadStore(defaultFile, dir); s != nil {
		for _, es := range s.Statuses() {
			if es.Name == tokenfile.HostName && !es.Valid {
				return exitcode.New(1, fmt.Errorf("the host token at %s is rejected (%s): revoke it ('wt-model token revoke host') and create a new one with 'wt-model token add host'; nothing was changed", hostPath, es.Reason), false)
			}
		}
	}
	switch po, reason, _ := pollToken(ctx, env, st, hostTok, true); po {
	case pollConfirmed:
		fmt.Fprintf(out, "  host         %s  fingerprint %s, the server accepts it\n", hostPath, tokenfile.Fingerprint(hostTok))
	case pollUnreachable:
		return exitcode.New(1, fmt.Errorf("the server is not reachable (%s): a demotion could not be confirmed; start it ('wt-model restart') and run this again; nothing was changed", reason), false)
	case pollInterrupted:
		return exitcode.New(1, errors.New("interrupted; nothing was changed"), false)
	default:
		return exitcode.New(1, fmt.Errorf("the running server does not accept the host token at %s after %s: is it serving under the same wt-model home and token directory? run 'wt-model token status'; nothing was changed", hostPath, tokenPollDeadline), false)
	}

	// Guard 2: a server that reports grants reads [default]; one that does
	// not is older and would ignore it.
	switch state, reason, g := modelsetup.ProbeToken(ctx, env, st, hostTok); {
	case state == modelsetup.HoldsUnreachable:
		return exitcode.New(1, fmt.Errorf("the server is not reachable (%s): a demotion could not be confirmed; nothing was changed", reason), false)
	case state == modelsetup.HoldsYes && g == nil:
		return olderServerError()
	case state != modelsetup.HoldsYes:
		return exitcode.New(1, errors.New("the running server stopped accepting the host token; run 'wt-model token status'; nothing was changed"), false)
	case !g.HeaderMode || !g.Admin:
		return exitcode.New(1, fmt.Errorf("the running server accepts the value at %s but does not report both grants for it (%s), so it reads it as another token than host; run 'wt-model token status'; nothing was changed", hostPath, grantsText(*g)), false)
	}

	warnUnenforced(ctx, env, st, out, defTok, restriction)

	// Guard 3: the readers of default.
	readers := h.defaultReaders(ctx, rec, defaultFile)
	var envReaders, askable []defaultReader
	repoint := false
	for _, r := range readers {
		switch {
		case r.Kind == readerConfig:
			repoint = true
		case r.Blocking():
			envReaders = append(envReaders, r)
		default:
			askable = append(askable, r)
		}
	}
	if len(readers) == 0 {
		fmt.Fprintln(out, "  readers      none of default found on this host")
	} else {
		fmt.Fprintln(out, "  readers of default")
		for _, r := range readers {
			fmt.Fprintf(out, "    %-13s %s\n", r.Kind, r.Where)
		}
	}
	if len(envReaders) > 0 {
		var names []string
		for _, r := range envReaders {
			names = append(names, r.Where)
		}
		return exitcode.New(1, fmt.Errorf("this host still reads default through %s: point it at %s (or unset it) and run this again; it is never edited for you; nothing was changed", strings.Join(names, " and "), hostPath), false)
	}

	var oldTokenFile, cfgPath string
	if repoint {
		f := env.Config.Read()
		cfgPath = f.Path
		if f.Table != nil {
			oldTokenFile = f.Table.TokenFile
		}
		fmt.Fprintf(out, "  repoint      [model-server] token_file in %s\n", cfgPath)
		fmt.Fprintf(out, "                 from %s\n", oldTokenFile)
		fmt.Fprintf(out, "                 to   %s\n", hostPath)
	}
	fmt.Fprintf(out, "  write        [default] in %s\n", filepath.Join(dir, tokenfile.IndexName))
	if o.DryRun {
		if _, _, err := tokenfile.ReadDefaultGrants(dir); err != nil {
			return manualIndexFix(dir, err)
		}
		fmt.Fprintln(out, "  dry run      nothing was changed")
		return nil
	}

	// Questions first, writes after: a no to any of them changes nothing.
	if repoint && !o.Yes {
		ok, err := h.confirmChange(fmt.Sprintf("repoint [model-server] token_file in %s from %s to %s (the host token)", cfgPath, oldTokenFile, hostPath))
		if err != nil {
			return cli.NoTerminalRefusal(err, "--yes", "nothing was changed")
		}
		if !ok {
			return exitcode.New(1, errors.New("config.toml's token_file still names the token file: the host's own session would lose the demoted grants; nothing was changed"), false)
		}
	}
	if len(askable) > 0 && !o.Yes {
		var where []string
		for _, r := range askable {
			where = append(where, r.Where)
		}
		// A local-only default has no header mode left to lose.
		kept := want
		if local {
			kept.HeaderMode = true
		}
		lose := lostGrants(kept)
		if lose == "" {
			lose = "nothing more (default is local-only, so it has no header mode)"
		}
		ok, err := h.confirmChange("demote default although these still use it and lose " + lose + ": " + strings.Join(where, "; "))
		if err != nil {
			return cli.NoTerminalRefusal(err, "--yes", "nothing was changed")
		}
		if !ok {
			return cli.Declined("nothing was changed")
		}
	}
	if _, _, err := tokenfile.ReadDefaultGrants(dir); err != nil {
		return manualIndexFix(dir, err)
	}

	repointed := false
	if repoint {
		err := env.Config.Update(func(cur config.ModelServerState) (config.ModelServerState, error) {
			if cur.TokenFile != oldTokenFile {
				return cur, fmt.Errorf("token_file changed while this ran (now %s)", cur.TokenFile)
			}
			cur.TokenFile = hostPath
			return cur, nil
		})
		if err != nil {
			return exitcode.New(1, fmt.Errorf("could not repoint token_file in %s: %v; nothing else was changed", cfgPath, err), false)
		}
		repointed = true
		fmt.Fprintf(out, "  repointed    token_file now names %s\n", hostPath)
	}
	if err := tokenfile.WriteDefaultGrants(dir, &want); err != nil {
		if errors.Is(err, tokenfile.ErrIndexMalformed) {
			return manualIndexFix(dir, err)
		}
		note := ""
		if repointed {
			note = fmt.Sprintf(" (token_file in %s was already repointed to %s and stays there: the host token keeps working)", cfgPath, hostPath)
		}
		return exitcode.New(1, fmt.Errorf("could not write the [default] table: %v%s", err, note), false)
	}
	fmt.Fprintln(out, "  written      the server reads it within about a second")

	switch po, reason, took, got := pollGrants(ctx, env, st, defTok, want); po {
	case pollConfirmed:
		fmt.Fprintf(out, "  server       reports %s for default (after %s)\n", grantsText(got), took.Round(10*time.Millisecond))
	case pollNoGrants:
		return exitcode.New(2, errors.New("the [default] table was written but the running server now reports no token grants (an older build was started meanwhile?): run 'wt-model restart', then 'wt-model token status'"), false)
	case pollUnreachable:
		return exitcode.New(2, fmt.Errorf("the [default] table was written but the server stopped answering (%s): run 'wt-model token status' once it is back", reason), false)
	case pollInterrupted:
		return exitcode.New(2, errors.New("interrupted: the [default] table was written but the server was not confirmed to enforce it; run 'wt-model token status'"), false)
	default:
		return exitcode.New(2, fmt.Errorf("the [default] table was written but the running server did not report %s for default within %s: run 'wt-model token status'", grantsText(effectiveGrants(want, local)), tokenPollDeadline), false)
	}
	fmt.Fprintln(out, "undo with: wt-model token restore-default")
	return nil
}

// lostGrants names the grants a demotion to want takes away.
func lostGrants(want tokenfile.Grants) string {
	var l []string
	if !want.HeaderMode {
		l = append(l, "the header mode")
	}
	if !want.Admin {
		l = append(l, "admin (stop, job cancel)")
	}
	return strings.Join(l, " and ")
}

func runTokenRestoreDefault(ctx context.Context, h *host, rec servestate.Store, out io.Writer, dry, yes bool) error {
	env := h.serviceEnv()
	env.Record = rec
	st := modelsetup.ObserveService(ctx, env, modelsetup.ServiceObserve{SkipSessions: true})
	dir := namedTokenDir(st)
	if dir == "" {
		return exitcode.New(1, errors.New("no wt-model home to keep the token directory in (set XDG_CONFIG_HOME or HOME)"), false)
	}
	cur, present, err := tokenfile.ReadDefaultGrants(dir)
	if err != nil {
		return manualIndexFix(dir, err)
	}
	all := tokenfile.Grants{HeaderMode: true, Admin: true}
	fmt.Fprintln(out, "restore token default:")
	fmt.Fprintf(out, "  directory    %s\n", dir)
	restriction := defaultRestriction(st.Token.Path, dir)
	local := restriction != ""
	if !present {
		held := all
		if local {
			held = effectiveGrants(all, true)
			fmt.Fprintf(out, "  local_only   yes: %s\n", restriction)
		}
		fmt.Fprintf(out, "  grants       %s: default is not demoted, nothing to restore\n", grantsText(held))
		return nil
	}
	fmt.Fprintf(out, "  grants       %s -> %s\n", grantsText(effectiveGrants(cur, local)), grantsText(effectiveGrants(all, local)))
	if local {
		fmt.Fprintf(out, "  local_only   yes: %s\n", restriction)
		tok, _ := tokenfile.Load(st.Token.Path)
		warnUnenforced(ctx, env, st, out, tok, restriction)
	}
	fmt.Fprintf(out, "  write        remove [default] from %s\n", filepath.Join(dir, tokenfile.IndexName))
	fmt.Fprintln(out, "  token_file   [model-server] token_file is not moved back: if it names the host token, the host token still works there")
	if dry {
		fmt.Fprintln(out, "  dry run      nothing was changed")
		return nil
	}
	if !yes {
		gives := "the header mode and admin again"
		if local {
			gives = "admin again (it stays local-only, with no header mode)"
		}
		ok, err := h.confirmChange("give default (the token file's token, which clients hold) " + gives)
		if err != nil {
			return cli.NoTerminalRefusal(err, "--yes", "nothing was changed")
		}
		if !ok {
			return cli.Declined("nothing was changed")
		}
	}
	if err := tokenfile.WriteDefaultGrants(dir, nil); err != nil {
		if errors.Is(err, tokenfile.ErrIndexMalformed) {
			return manualIndexFix(dir, err)
		}
		return exitcode.New(1, fmt.Errorf("could not remove the [default] table: %v", err), false)
	}
	fmt.Fprintln(out, "  written      the server reads it within about a second")

	defTok, derr := tokenfile.Load(st.Token.Path)
	if derr != nil {
		fmt.Fprintln(out, "  server       not asked (the token file cannot be read)")
		return nil
	}
	switch po, reason, took, got := pollGrants(ctx, env, st, defTok, all); po {
	case pollConfirmed:
		fmt.Fprintf(out, "  server       reports %s for default (after %s)\n", grantsText(got), took.Round(10*time.Millisecond))
	case pollNoGrants:
		fmt.Fprintln(out, "  server       reports no token grants: it is older than this build and never read the table")
	case pollUnreachable:
		fmt.Fprintf(out, "  server       not reachable (%s): nothing to confirm; it takes effect when the server reads the directory\n", reason)
	case pollInterrupted:
		return exitcode.New(2, errors.New("interrupted: the [default] table was removed but the server was not confirmed to read it; run 'wt-model token status'"), false)
	default:
		return exitcode.New(2, fmt.Errorf("the [default] table was removed but the running server did not report %s for default within %s: run 'wt-model token status'", grantsText(effectiveGrants(all, local)), tokenPollDeadline), false)
	}
	return nil
}
