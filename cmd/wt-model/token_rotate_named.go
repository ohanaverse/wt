// wt-model token rotate --name NAME: replace one named client token's value,
// keeping its grants, with no restart (the server reads its token directory
// every second). It is not the service plan `rotate` runs for the default
// token: no launchd step, no stop of the server's requests in flight.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ohanaverse/wt/internal/cli"
	"github.com/ohanaverse/wt/internal/exitcode"
	"github.com/ohanaverse/wt/internal/modelsetup"
	"github.com/ohanaverse/wt/internal/servestate"
	"github.com/ohanaverse/wt/internal/tokenfile"
)

// rotateNamedOpts is `token rotate --name`'s flags.
type rotateNamedOpts struct {
	Name           string
	DryRun, Yes    bool
	NoRestart      bool
	ScanTranscript bool
}

func runTokenRotateNamed(ctx context.Context, h *host, rec servestate.Store, out io.Writer, o rotateNamedOpts) error {
	name := o.Name
	if name == tokenfile.DefaultName {
		return exitcode.New(1, errors.New(`"default" is the token file: rotate it with 'wt-model token rotate', without --name`), false)
	}
	if !tokenfile.ValidName(name) {
		return exitcode.New(1, badNameError(name), false)
	}
	if o.NoRestart {
		return exitcode.New(1, errors.New("--no-restart does not apply to --name: a named token is replaced without restarting the server"), false)
	}
	env := h.serviceEnv()
	env.Record = rec
	st := modelsetup.ObserveService(ctx, env, modelsetup.ServiceObserve{})
	dir := namedTokenDir(st)
	if dir == "" {
		return exitcode.New(1, errors.New("no wt-model home to keep the token directory in (set XDG_CONFIG_HOME or HOME)"), false)
	}

	// The old value, for the report and the poll once it is gone; held in
	// this local only. A file that cannot be read is refused by the writer.
	old, _ := tokenfile.ReadNamed(dir, name)
	plan, err := tokenfile.CheckRotate(dir, name)
	if err != nil {
		return exitcode.New(1, scrubToken(err, old), false)
	}

	// CheckRotate passed, so exactly one form exists.
	path, _, err := tokenfile.NamedPath(dir, name)
	if err != nil {
		return exitcode.New(1, err, false)
	}
	localNote := ""
	if plan.Grants.LocalOnly {
		// Replacing the .local file must not free a value others hold.
		after, err := tokenfile.AfterRemoving(st.Token.Path, dir, name)
		if err != nil {
			return exitcode.New(1, fmt.Errorf("cannot check whether rotating %s would lift a local-only restriction: %s; nothing was changed", name, scrubToken(err, old)), false)
		}
		for _, s := range after {
			if !s.Lifted {
				continue
			}
			fix := "'wt-model token rotate --name " + s.Holder + "'"
			if s.Holder == tokenfile.DefaultName {
				fix = "'wt-model token rotate'"
			}
			return exitcode.New(1, fmt.Errorf("token %s is local-only and %s holds the same value: replacing it would give that value, which its holders keep, cloud models again; give %s a new value first (%s), or lift the restriction on purpose with 'wt-model token revoke %s'; nothing was changed", name, holderText(s.Holder), holderText(s.Holder), fix, name), false)
		}
		localNote = "; local_only=yes (kept)"
	}

	fmt.Fprintf(out, "rotate token %s in %s:\n", name, dir)
	fmt.Fprintf(out, "  fingerprint  %s (now)\n", plan.OldFingerprint)
	switch {
	case !plan.HadEntry:
		fmt.Fprintln(out, "  grants       none: the token has no index entry, and the new one gets none"+localNote)
	case plan.GrantsKept:
		fmt.Fprintf(out, "  grants       %s (kept)\n", grantsText(plan.Grants))
	default:
		fmt.Fprintln(out, "  grants       none: the index entry no longer matches the file, so the new value starts with no grants (add the token again to grant them)"+localNote)
	}
	fmt.Fprintf(out, "  sessions     %s\n", revokeSessionsClause(st.Sessions, name))
	fmt.Fprintln(out, "  restart      not needed: the server reads the directory within a second; a request already streaming finishes, the next one with the old value gets 401")
	if st.Record.Seen && st.Record.Record.TokenDir == "" {
		fmt.Fprintln(out, "  note         the running server's record names no token directory: it was started with --token-dir \"\" or by an older build, and will not read this one until it is restarted with this build")
	}
	if o.DryRun {
		fmt.Fprintln(out, "  dry run      nothing was changed")
		return nil
	}
	if !o.Yes {
		ok, err := h.confirmChange("rotate token " + name + ": holders of the old value get 401 on the next request")
		if err != nil {
			return cli.NoTerminalRefusal(err, "--yes", "nothing was changed")
		}
		if !ok {
			return cli.Declined("nothing was changed")
		}
	}

	tok, err := modelsetup.GenerateToken(env)
	if err != nil {
		return exitcode.New(1, err, false)
	}
	res, rotErr := tokenfile.Rotate(dir, name, tok, env.Host.Now())
	if rotErr != nil && res.Fingerprint == "" {
		return exitcode.New(1, scrubToken(scrubToken(rotErr, tok), old), false)
	}
	fmt.Fprintf(out, "  new          %s\n", res.Fingerprint)

	// The report comes as soon as the new value is written, before any
	// wait, so an interrupt or a failed confirmation still gets it. Only
	// this run knows the old value: the scan covers this run and no other.
	// A failure after the file landed (the index write) is the same case:
	// the old value is already refused, so the report is owed too.
	rep := modelsetup.ScanStale(context.WithoutCancel(ctx), env, modelsetup.ServiceState{
		Home: st.Home, ConfigHome: st.ConfigHome,
		Token: modelsetup.TokenFileState{Path: path},
	}, old, modelsetup.ScanOptions{Transcripts: o.ScanTranscript})
	for i, r := range rep.Reminders {
		rep.Reminders[i] = strings.ReplaceAll(r, "wt-model token copy-to HOST", "wt-model token copy-to HOST --name "+name)
	}
	printStaleReport(out, rep)
	if rotErr != nil {
		return exitcode.New(2, scrubToken(scrubToken(rotErr, tok), old), false)
	}

	switch pr, reason, took := pollToken(ctx, env, st, tok, true); pr {
	case pollConfirmed:
		fmt.Fprintf(out, "  server       accepts the new value (after %s)\n", took.Round(10*time.Millisecond))
		if res.GrantsKept && (res.Grants.HeaderMode || res.Grants.Admin) {
			// As after an add: a reload may have run between the two
			// renames, so the new value can be accepted before its grants
			// are loaded; wait one reload out before saying they are on.
			if env.Host.Sleep(ctx, tokenfile.DefaultReloadEvery+tokenPollEvery) != nil {
				return exitcode.New(2, fmt.Errorf("interrupted: token %s was replaced; run 'wt-model token status'", name), false)
			}
		}
	case pollUnreachable:
		fmt.Fprintf(out, "  server       not reachable (%s): nothing to confirm; it reads the new value when it next reads the directory\n", reason)
		return nil
	case pollInterrupted:
		return exitcode.New(2, fmt.Errorf("interrupted: token %s was replaced but the server was not confirmed to accept the new value; run 'wt-model token status'", name), false)
	default:
		return exitcode.New(2, fmt.Errorf("token %s was replaced but the running server did not accept the new value within %s: it may run under another wt-model home, be an older build, or have been started with --token-dir \"\"; 'wt-model restart' with this build, then 'wt-model token status'", name, tokenPollDeadline), false)
	}
	if old == "" {
		return nil
	}
	switch pr, _, took := pollToken(ctx, env, st, old, false); pr {
	case pollConfirmed:
		fmt.Fprintf(out, "  server       refuses the old value (after %s)\n", took.Round(10*time.Millisecond))
	case pollInterrupted:
		return exitcode.New(2, fmt.Errorf("interrupted: token %s was replaced but the server was not confirmed to refuse the old value; run 'wt-model token status'", name), false)
	case pollUnreachable:
		fmt.Fprintln(out, "  server       went away before it could confirm refusing the old value")
	case pollTimedOut:
		return exitcode.New(2, fmt.Errorf("token %s was replaced but the running server still accepted the old value after %s: 'wt-model restart' ends it at once, then 'wt-model token status'", name, tokenPollDeadline), false)
	}
	return nil
}
