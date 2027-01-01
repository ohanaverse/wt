// wt-model token add | revoke, and the per-name rows of token status: the
// commands that make and remove the named client tokens serve reads from its
// token directory (docs/wt-model-server.md "Named client tokens"). None prints
// a token value: a fingerprint stands for it, and the value leaves this
// machine only through `copy-to --name`.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ohanaverse/wt/internal/exitcode"
	"github.com/ohanaverse/wt/internal/modelping"
	"github.com/ohanaverse/wt/internal/modelsetup"
	"github.com/ohanaverse/wt/internal/servestate"
	"github.com/ohanaverse/wt/internal/tokenfile"
	"github.com/spf13/cobra"
)

// tokenPollEvery is how often add and revoke ask the running server whether
// it has noticed the change; tokenPollDeadline is how long they wait: the
// server checks its token directory at most once a second, so twice that and a
// second to answer (spec 4.3).
const tokenPollEvery = 250 * time.Millisecond

var tokenPollDeadline = 2*tokenfile.DefaultReloadEvery + time.Second

type pollOutcome int

const (
	pollConfirmed   pollOutcome = iota // the server answered as expected
	pollUnreachable                    // no server answered at all
	pollTimedOut                       // a server answered, but not as expected, by the deadline
	pollInterrupted                    // the command was cancelled (Ctrl-C) before the answer
	pollNoGrants                       // the server accepted the token but reports no grants (older build; pollGrants only)
)

// pollToken asks the running server with tok every tokenPollEvery until it
// accepts it (wantAccepted) or refuses it (!wantAccepted), at most until the
// deadline on the host clock. A server that cannot be reached is not a failure
// of the write: the reason says why, and the caller exits 0 with a note.
func pollToken(ctx context.Context, env modelsetup.Env, st modelsetup.ServiceState, tok string, wantAccepted bool) (pollOutcome, string, time.Duration) {
	start := env.Host.Now()
	deadline := start.Add(tokenPollDeadline)
	for {
		state, reason, _ := modelsetup.ProbeToken(ctx, env, st, tok)
		if ctx.Err() != nil {
			return pollInterrupted, "", env.Host.Now().Sub(start)
		}
		switch {
		case state == modelsetup.HoldsUnreachable:
			return pollUnreachable, reason, env.Host.Now().Sub(start)
		case (state == modelsetup.HoldsYes) == wantAccepted:
			return pollConfirmed, "", env.Host.Now().Sub(start)
		}
		if !env.Host.Now().Before(deadline) {
			return pollTimedOut, "", env.Host.Now().Sub(start)
		}
		if env.Host.Sleep(ctx, tokenPollEvery) != nil {
			return pollInterrupted, "", env.Host.Now().Sub(start)
		}
	}
}

// namedTokenDir is the directory a host command writes and reads: the one the
// running server's record names, else the default under the wt-model home,
// where a server started without the flag looks. "" means there is no home to
// default to. A record that names no directory (named tokens off, or an older
// build) still gets the default: the commands then say the server will not
// read it.
func namedTokenDir(st modelsetup.ServiceState) string {
	if st.Record.Seen && st.Record.Record.TokenDir != "" {
		return st.Record.Record.TokenDir
	}
	return resolveTokenDir("", false)
}

// tokenDirFor is the directory of named client tokens a host command reads,
// from the running server's record, else the default under the wt-model home.
// unread is true when a running server's record names no token directory (it
// was started with --token-dir "" or by an older build): it does not read the
// directory, so a named token in it would be refused. A host built without the
// service seam (a copy-to test) gets the default and false.
func (h *host) tokenDirFor(ctx context.Context, rec servestate.Store) (dir string, unread bool) {
	if h.serviceEnv == nil {
		return resolveTokenDir("", false), false
	}
	env := h.serviceEnv()
	env.Record = rec
	st := modelsetup.ObserveService(ctx, env, modelsetup.ServiceObserve{SkipSessions: true})
	return namedTokenDir(st), st.Record.Seen && st.Record.Record.TokenDir == ""
}

// listenIsLoopback reports whether addr (host:port) is a loopback address, for
// the token commands' approval and warning. An empty or unparseable address is
// not known to be loopback, and neither is an unusual spelling of localhost:
// the address can be text from a LaunchAgent plist, so, unlike serve's
// loopbackListen, only the exact word counts.
func listenIsLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}

// errNoTokenHome is the refusal when there is no wt-model home to hold the
// directory of named client tokens.
func errNoTokenHome() error {
	return exitcode.New(1, errors.New("no wt-model home to keep the token directory in (set XDG_CONFIG_HOME or HOME)"), false)
}

// observeTokenDir is how a token command that reads or writes the named
// tokens opens: the host's service environment over rec, one observation of
// the running server (o) and the token directory it leads to, or
// errNoTokenHome.
func (h *host) observeTokenDir(ctx context.Context, rec servestate.Store, o modelsetup.ServiceObserve) (modelsetup.Env, modelsetup.ServiceState, string, error) {
	env := h.serviceEnv()
	env.Record = rec
	st := modelsetup.ObserveService(ctx, env, o)
	dir := namedTokenDir(st)
	if dir == "" {
		return env, st, "", errNoTokenHome()
	}
	return env, st, dir, nil
}

// printUnreadDirNote says, in a command's plan, that the running server will
// not read the token directory: its record names none. Nothing otherwise.
func printUnreadDirNote(out io.Writer, st modelsetup.ServiceState) {
	if st.Record.Seen && st.Record.Record.TokenDir == "" {
		fmt.Fprintln(out, "  note         the running server's record names no token directory: it was started with --token-dir \"\" or by an older build, and will not read this one until it is restarted with this build")
	}
}

// badNameError words a refused name; "default" is the token file.
func badNameError(name string) error {
	if name == tokenfile.DefaultName {
		return errors.New(`"default" is the token file and is reserved: replace it with 'wt-model token rotate'`)
	}
	return fmt.Errorf("%q is not a token name: use 1 to 32 characters of a-z, 0-9 and '-', starting with a letter", name)
}

func grantsText(g tokenfile.Grants) string {
	text := fmt.Sprintf("header_mode=%s admin=%s", yesNo(g.HeaderMode), yesNo(g.Admin))
	if g.LocalOnly {
		text += " local_only=yes"
	}
	return text
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// tokenAddCmd is `wt-model token add NAME [--header-mode] [--admin]
// [--local-only] [--dry-run] [--yes]`.
func tokenAddCmd(h *host, rec servestate.Store) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "add NAME",
		Short: "Create a named client token (no grants unless asked) and confirm the server accepts it",
		Long: "Generate a token (32 random bytes, the generator rotate uses), write it\n" +
			"as tokens/NAME in the token directory (mode 0600; the directory is made\n" +
			"0700 on the first add) and an entry for it in index.toml, then ask the\n" +
			"running server until it accepts the new token (every 250 ms, at most\n" +
			"3 seconds). It prints the name, fingerprint and grants and never the\n" +
			"value: send it to a client with 'wt-model token copy-to HOST --name NAME'.\n\n" +
			"NAME is 1 to 32 characters of a-z, 0-9 and '-', starting with a letter;\n" +
			"'default' is the token file and is reserved. With no grants a token works\n" +
			"for every ordinary request and is refused in the subscription header mode\n" +
			"and for stop and job cancel. --header-mode allows the header mode (asked\n" +
			"about first when the server listens beyond loopback: --yes answers),\n" +
			"--admin allows stop and job cancel. The name 'host' is the token only\n" +
			"the host's own admin commands use: it always holds both grants (the\n" +
			"beyond-loopback question applies), and --header-mode or --admin with it\n" +
			"is refused. --local-only restricts the token to local models: the file is\n" +
			"tokens/NAME.local, and the name alone carries the restriction, so no\n" +
			"edit of index.toml lifts it. It goes with --admin, never with\n" +
			"--header-mode or the name 'host'. Its requests are served only once the\n" +
			"host has a local key: run 'wt-model litellm local-key create' once.\n" +
			"An existing token of that name, in\n" +
			"either form, is refused (revoke it first); so is a malformed index.toml,\n" +
			"which a rewrite would damage. --dry-run prints what would be done and\n" +
			"creates nothing.\n\n" +
			"Exit codes:\n" +
			"  0  added and the server accepts it, or the server is not running (said)\n" +
			"     or --dry-run\n" +
			"  1  refused or could not write; nothing is left but, after a failed\n" +
			"     index write, a valid token file with no grants\n" +
			"  2  written but the running server did not accept it in time: it runs\n" +
			"     under another wt-model home, is an older build, or was started with\n" +
			"     --token-dir \"\"\n" +
			"  3  approval missing or declined (--header-mode beyond loopback)",
		Example: "  wt-model token add vm-build\n  wt-model token add ci --header-mode --yes\n  wt-model token add box --local-only\n  wt-model token add host",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dry, _ := cmd.Flags().GetBool("dry-run")
			yes, _ := cmd.Flags().GetBool("yes")
			g := tokenfile.Grants{}
			g.HeaderMode, _ = cmd.Flags().GetBool("header-mode")
			g.Admin, _ = cmd.Flags().GetBool("admin")
			g.LocalOnly, _ = cmd.Flags().GetBool("local-only")
			return runTokenAdd(cmd.Context(), h, rec, cmd.OutOrStdout(), args[0], g, dry, yes)
		},
	}
	cmd.Flags().Bool("header-mode", false, "Allow the subscription header mode (x-wt-model-token)")
	cmd.Flags().Bool("admin", false, "Allow stop and job cancel")
	cmd.Flags().Bool("local-only", false, "Restrict the token to local models (file NAME.local)")
	cmd.Flags().Bool("dry-run", false, "Print what would be done and create nothing")
	cmd.Flags().Bool("yes", false, "Answer the header-mode question for a server that listens beyond loopback")
	return cmd
}

func runTokenAdd(ctx context.Context, h *host, rec servestate.Store, out io.Writer, name string, g tokenfile.Grants, dry, yes bool) error {
	if !tokenfile.ValidName(name) {
		return exitcode.New(1, badNameError(name), false)
	}
	if g.LocalOnly && tokenfile.IsHost(name) {
		return exitcode.New(1, errors.New(`the token "host" cannot be local-only: it is this machine's own credential, with every grant; drop --local-only; nothing was created`), false)
	}
	if g.LocalOnly && g.HeaderMode {
		return exitcode.New(1, errors.New("a local-only token cannot have the header mode (it forwards a Claude login to a cloud model): drop --header-mode or --local-only; nothing was created"), false)
	}
	if tokenfile.IsHost(name) {
		if g.HeaderMode || g.Admin {
			return exitcode.New(1, errors.New(`the token "host" always holds both grants (header mode and admin): drop --header-mode and --admin; nothing was created`), false)
		}
		g = tokenfile.HostGrants()
	}
	env, st, dir, err := h.observeTokenDir(ctx, rec, modelsetup.ServiceObserve{SkipSessions: true})
	if err != nil {
		return err
	}
	listen := modelsetup.ListenOf(st)
	beyondLoopback := g.HeaderMode && !listenIsLoopback(listen)

	fmt.Fprintf(out, "add token %s:\n", name)
	fmt.Fprintf(out, "  directory    %s\n", dir)
	fmt.Fprintf(out, "  grants       %s\n", grantsText(g))
	if g.LocalOnly {
		fmt.Fprintln(out, "  note         its requests also need the local key on this host: wt-model litellm local-key create")
	}
	printUnreadDirNote(out, st)
	if dry {
		if err := tokenfile.CheckAdd(dir, name); err != nil {
			return exitcode.New(1, err, false)
		}
		fmt.Fprintln(out, "  dry run      nothing was created")
		return nil
	}
	if beyondLoopback && !yes {
		where := "an address beyond loopback"
		if listen != "" {
			where = listen
		}
		if err := approve(h.confirmChange, "allow the header mode for token "+name+": the server listens on "+where+", and a token with it lets its holder send a Claude login through the gateway", "--yes", "nothing was created"); err != nil {
			return err
		}
	}

	tok, err := modelsetup.GenerateToken(env)
	if err != nil {
		return exitcode.New(1, err, false)
	}
	res, err := tokenfile.Add(dir, name, tok, g, env.Host.Now())
	if err != nil {
		return exitcode.New(1, scrubToken(err, tok), false)
	}
	fmt.Fprintf(out, "  fingerprint  %s\n", res.Fingerprint)

	switch o, reason, took := pollToken(ctx, env, st, tok, true); o {
	case pollConfirmed:
		fmt.Fprintf(out, "  server       accepts it (after %s)\n", took.Round(10*time.Millisecond))
		if g.HeaderMode || g.Admin {
			// The server may have read the directory between the two renames
			// and so accept the token before it holds its grants; a reload
			// that starts after the index entry landed is at most one
			// interval away, so wait it out before saying the grants are on.
			if env.Host.Sleep(ctx, tokenfile.DefaultReloadEvery+tokenPollEvery) != nil {
				return exitcode.New(2, fmt.Errorf("interrupted: token %s was written and accepted but its grants were not confirmed loaded; run 'wt-model token status'", name), false)
			}
			fmt.Fprintf(out, "  grants       loaded (%s)\n", grantsText(g))
		}
	case pollUnreachable:
		fmt.Fprintf(out, "  server       not reachable (%s): nothing to confirm; it takes effect when the server reads the directory\n", reason)
	case pollInterrupted:
		return exitcode.New(2, fmt.Errorf("interrupted: token %s was written but the server was not confirmed to accept it; run 'wt-model token status'", name), false)
	default:
		return exitcode.New(2, fmt.Errorf("token %s was written but the running server did not accept it within %s: is it serving under the same wt-model home (serve.json names the directory it watches)? An older wt-model, or one started with --token-dir \"\", ignores the directory: run 'wt-model restart' with this build, then 'wt-model token status'", name, tokenPollDeadline), false)
	}
	fmt.Fprintf(out, "send it to a client with: wt-model token copy-to HOST --name %s\n", name)
	return nil
}

// scrubToken is err with tok replaced, so a value can never ride out in an
// error text.
func scrubToken(err error, tok string) error {
	if err == nil || tok == "" || !strings.Contains(err.Error(), tok) {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), tok, "[token]"))
}

// tokenRevokeCmd is `wt-model token revoke NAME [--yes]`.
func tokenRevokeCmd(h *host, rec servestate.Store) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "revoke NAME",
		Short: "Remove a named client token and confirm the server refuses it",
		Long: "Remove the index entry of the named token, then its file (NAME, or\n" +
			"NAME.local for a local-only token; both if both exist), and ask the\n" +
			"running server until it refuses the old value (every 250 ms, at most\n" +
			"3 seconds); no restart is needed. When default or another name holds\n" +
			"the same value it stays accepted: the plan and question say as whom, and\n" +
			"whether removing a .local file gives it cloud models back. It asks first\n" +
			"(--yes answers; with no terminal and no --yes: exit 3, nothing changed)\n" +
			"and says how many client sessions registered under the token's name are\n" +
			"live (a server that does not report names gives the total instead, any of\n" +
			"which may be the token's). A request already streaming when the token is\n" +
			"revoked finishes; the next request gets 401. 'default' is the token file:\n" +
			"use 'wt-model token rotate'. An interrupted revoke is finished by running\n" +
			"it again. A malformed index.toml is not rewritten: the file is removed\n" +
			"(that alone revokes the token) and the index is left for you to repair.\n\n" +
			"Exit codes:\n" +
			"  0  revoked and the server refuses it; the server is not running (said);\n" +
			"     or the value lives on under another name and is restricted to local\n" +
			"     models, or was until now (said)\n" +
			"  1  refused (default, an unknown name) or could not remove\n" +
			"  2  removed but the running server still accepts the old value at the\n" +
			"     deadline: 'wt-model restart' ends it at once, unless default or\n" +
			"     another name holds the same value (named)\n" +
			"  3  approval missing or declined",
		Example: "  wt-model token revoke vm-build",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			yes, _ := cmd.Flags().GetBool("yes")
			return runTokenRevoke(cmd.Context(), h, rec, cmd.OutOrStdout(), args[0], yes)
		},
	}
	cmd.Flags().Bool("yes", false, "Answer the question")
	return cmd
}

func runTokenRevoke(ctx context.Context, h *host, rec servestate.Store, out io.Writer, name string, yes bool) error {
	if name == tokenfile.DefaultName {
		return exitcode.New(1, errors.New(`"default" is the token file: replace it with 'wt-model token rotate'`), false)
	}
	if !tokenfile.ValidName(name) {
		return exitcode.New(1, badNameError(name), false)
	}
	env, st, dir, err := h.observeTokenDir(ctx, rec, modelsetup.ServiceObserve{})
	if err != nil {
		return err
	}
	// host is the only admin token while default is demoted: revoking it
	// would leave none (design 5.1).
	// A malformed index refuses too: whether default is demoted cannot be
	// read, so revoking host might leave no admin token.
	if tokenfile.IsHost(name) {
		g, present, err := tokenfile.ReadDefaultGrants(dir)
		if err != nil {
			return exitcode.New(1, fmt.Errorf("%v: whether default is demoted cannot be read, and revoking host while it is would leave no admin token; nothing was revoked; edit or delete the [default] table in %s by hand, then run this again", err, filepath.Join(dir, tokenfile.IndexName)), false)
		}
		if present && (!g.HeaderMode || !g.Admin) {
			return exitcode.New(1, fmt.Errorf("default is demoted (%s), so host is the token that holds those grants: revoking it would leave none; run 'wt-model token restore-default' first; nothing was revoked", grantsText(g)), false)
		}
	}

	// The old value, for the poll once it is gone; held in this local only.
	tok, rerr := tokenfile.ReadNamed(dir, name)
	known := rerr == nil
	// Both forms of one name: neither is read, and the store accepts neither.
	both := errors.Is(rerr, tokenfile.ErrAmbiguous)
	if !known && errors.Is(rerr, tokenfile.ErrNotFound) {
		if has, _ := tokenfile.HasEntry(dir, name); has {
			known = true // a half-finished revoke: only the index entry is left
		}
	} else if !known {
		known = true // a file that cannot be read still exists and is removed
		tok = ""
	}
	if !known {
		return exitcode.New(1, fmt.Errorf("no token named %q in %s", name, dir), false)
	}

	// Before the question: a value this name shares may stay accepted, and
	// removing a .local file may give it cloud models back.
	after, aerr := tokenfile.AfterRemoving(st.Token.Path, dir, name)
	fmt.Fprintf(out, "revoke token %s in %s\n", name, dir)
	question := "revoke token " + name + ": its holders get 401 on the next request"
	// No survivor is, or was until now, restricted to local models.
	unrestricted := !slices.ContainsFunc(after, func(s tokenfile.Survivor) bool { return s.Lifted || s.LocalOnly })
	if len(after) == 0 {
		fmt.Fprintf(out, "  %s\n", revokeSessionsClause(st.Sessions, name))
	} else {
		label := "restriction"
		if unrestricted {
			label = "shared"
		}
		var says []string
		for _, s := range after {
			text := survivorText(s)
			says = append(says, text)
			fmt.Fprintf(out, "  %-12s %s\n", label, text)
		}
		question = "revoke token " + name + ": " + strings.Join(says, "; ")
	}
	if aerr != nil {
		fmt.Fprintf(out, "  warning      cannot check whether this lifts a local-only restriction: %s\n", modelping.Clean(scrubToken(aerr, tok).Error()))
	}
	if !yes {
		if err := approve(h.confirmChange, question, "--yes", "nothing was revoked"); err != nil {
			return err
		}
	}

	res, err := tokenfile.Revoke(dir, name)
	if err != nil {
		return exitcode.New(1, scrubToken(err, tok), false)
	}
	if res.Fingerprint != "" && !both {
		// The value read above, where there is one: a stray host.local is
		// removed too and must not give the fingerprint.
		fp := res.Fingerprint
		if tok != "" {
			fp = tokenfile.Fingerprint(tok)
		}
		fmt.Fprintf(out, "  fingerprint  %s\n", fp)
	}
	if res.IndexSkipped {
		fmt.Fprintf(out, "  index        index.toml is malformed and was not rewritten: repair or remove its entry for %s by hand\n", name)
	}
	if both {
		fmt.Fprintf(out, "  files        both %s and %s%s were removed\n", name, name, tokenfile.LocalSuffix)
		if len(after) == 0 {
			fmt.Fprintln(out, "  server       not asked (it accepts neither value of a name with both forms)")
			return nil
		}
	}
	if len(after) > 0 && (!unrestricted || tok == "") {
		// No refusal to wait for: the value is another holder's too.
		if tok != "" {
			// Only to tell whether a server is there to accept anything.
			if state, reason, _ := modelsetup.ProbeToken(ctx, env, st, tok); state == modelsetup.HoldsUnreachable {
				fmt.Fprintf(out, "  server       not reachable (%s): nothing to confirm\n", reason)
				return nil
			}
		}
		for _, s := range after {
			held := holderText(s.Holder)
			if s.LocalOnly {
				held += " (still local-only)"
			}
			fmt.Fprintf(out, "  server       still accepts that value, as %s\n", held)
		}
		return nil
	}
	if tok == "" {
		fmt.Fprintln(out, "  server       not asked (the old value could not be read)")
		return nil
	}
	switch o, reason, took := pollToken(ctx, env, st, tok, false); o {
	case pollConfirmed:
		fmt.Fprintf(out, "  server       refuses it (after %s)\n", took.Round(10*time.Millisecond))
	case pollUnreachable:
		fmt.Fprintf(out, "  server       not reachable (%s): nothing to confirm\n", reason)
	case pollInterrupted:
		return exitcode.New(2, fmt.Errorf("interrupted: token %s was removed but the server was not confirmed to refuse it; run 'wt-model token status'", name), false)
	default:
		if len(after) > 0 {
			// Nothing here is meant to keep the value: the revoke has not ended
			// its holders' access.
			return exitcode.New(2, fmt.Errorf("token %s was removed but the running server still accepts its value, as %s, which holds the same one; revoke or rotate that token too", name, holderText(after[0].Holder)), false)
		}
		return exitcode.New(2, fmt.Errorf("token %s was removed but the running server still accepted it after %s: it keeps its last tokens for up to 60 seconds when it cannot read the directory, and an older build ignores the directory; 'wt-model restart' ends it at once, then 'wt-model token status'", name, tokenPollDeadline), false)
	}
	return nil
}

// holderText names who a value authenticates as.
func holderText(name string) string {
	if name == tokenfile.DefaultName {
		return name
	}
	return "token " + name
}

// survivorText is what a revoke does to a value that stays accepted.
func survivorText(s tokenfile.Survivor) string {
	who := holderText(s.Holder)
	switch {
	case s.Lifted && s.HeaderMode:
		return who + " regains cloud models and the header mode: it holds the same value, which stays accepted"
	case s.Lifted:
		return who + " regains cloud models: it holds the same value, which stays accepted"
	case s.LocalOnly:
		return "the value stays accepted, as " + who + " (still local-only)"
	}
	return "the value stays accepted, as " + who
}

// revokeSessionsClause says which live client sessions a revoke or a rotate of
// the token name can cut off. A server that reports per-token counts gives the
// sessions registered under exactly this name (a name recorded when the
// session registered: a session can still send another token on /v1, and one
// whose token was rotated in place keeps its name); one that does not gives
// the total and says any may be the token's.
func revokeSessionsClause(s modelsetup.SessionsState, name string) string {
	switch s.Outcome {
	case modelsetup.SessionsCounted:
		if s.TokensKnown {
			if n := s.Tokens[name]; n >= 1 {
				return fmt.Sprintf("%d live client session(s) registered under this token (its next request gets 401, a stream already open finishes); sessions registered under another name are unaffected", n)
			}
			return "no live client session is registered under this token (a client that sends it on /v1 without registering one is not counted, and gets 401 all the same)"
		}
		if s.Total >= 1 {
			return fmt.Sprintf("%d client session(s) are live; this server does not report which token each used, so any may be using it (its next request gets 401, a stream already open finishes)", s.Total)
		}
		return "no client session is live"
	case modelsetup.SessionsUnread, modelsetup.SessionsRefused:
		return "the running server's client sessions could not be read"
	}
	return "no running server was found"
}

// namedTokenRows is the per-name part of `token status`: the degraded line
// (printed first by the caller), one row per valid named token with its
// grants and whether the running server accepts that value (one ping each,
// never for a rejected entry), then every rejected entry with its reason.
// Nothing here holds or prints a token value.
func namedTokenRows(ctx context.Context, env modelsetup.Env, st modelsetup.ServiceState, store *tokenfile.Store, dir string) (degraded string, rows []string) {
	degraded = store.Degraded()
	if st.Record.Seen && st.Record.Record.TokenDir == "" {
		rows = append(rows, "named tokens  the running server's record names no token directory (--token-dir \"\" or an older build): it does not read "+dir)
	}
	var named []tokenfile.Entry
	def := tokenfile.Entry{Name: tokenfile.DefaultName, HeaderMode: true, Admin: true}
	for _, e := range store.Entries() {
		if e.Name != tokenfile.DefaultName {
			named = append(named, e)
		} else {
			def = e
		}
	}
	// A local-only default has no header mode from its file name, which is not
	// a demotion: only index.toml demotes.
	demoted := !def.Admin || (!def.HeaderMode && !def.LocalOnly)
	if def.LocalOnly {
		if g, present, err := tokenfile.ReadDefaultGrants(dir); err == nil && present && (!g.HeaderMode || !g.Admin) {
			demoted = true
		}
	}
	fp := map[string]string{}
	restriction := ""
	for _, es := range store.Statuses() {
		fp[es.Name] = es.Fingerprint
		if es.Default {
			restriction = es.Restriction
		}
	}
	if len(named) == 0 && len(store.Statuses()) <= 1 && !demoted && !def.LocalOnly {
		return degraded, append(rows, "named tokens  none in "+dir+" (default, the token file, is header-mode and admin)")
	}
	rows = append(rows, "named tokens  "+dir)
	defGrants := tokenfile.Grants{HeaderMode: def.HeaderMode, Admin: def.Admin, LocalOnly: def.LocalOnly}
	note := "the token file: always header-mode and admin"
	if demoted {
		note = "the token file (demoted)"
		if degraded != "" {
			note = "the token file (restricted while the index is unreadable)"
		}
	}
	if def.LocalOnly {
		if !demoted {
			note = "the token file"
		}
		// restriction is empty only when the directory cannot be read.
		if restriction != "" {
			note += "; " + modelping.Clean(restriction)
		}
	}
	rows = append(rows, fmt.Sprintf("  %-14s %s  %s  %s", tokenfile.DefaultName, fp[tokenfile.DefaultName], grantsText(defGrants), note))
	unreachable := ""
	if def.Token != "" {
		// What the server holds for default: differs from the file's grants
		// on an older server (no field: nothing said) or before a reload.
		// An unreachable answer here stands for the named tokens' pings too.
		state, reason, got := modelsetup.ProbeToken(ctx, env, st, def.Token)
		switch {
		case state == modelsetup.HoldsUnreachable:
			unreachable = reason
		case state == modelsetup.HoldsYes && got != nil && *got != defGrants:
			rows = append(rows, "  "+strings.Repeat(" ", 14)+" server reports "+grantsText(*got))
		case state == modelsetup.HoldsYes && got == nil && demoted:
			rows = append(rows, "  "+strings.Repeat(" ", 14)+" server is older than this build: it ignores the [default] table")
		}
	}
	for _, e := range named {
		state, reason := modelsetup.HoldsUnreachable, unreachable
		if unreachable == "" {
			// One unreachable answer stands for the rest: no server means
			// no ping per token to wait out.
			state, reason, _ = modelsetup.ProbeToken(ctx, env, st, e.Token)
			if state == modelsetup.HoldsUnreachable {
				unreachable = reason
			}
		}
		var ans string
		switch state {
		case modelsetup.HoldsYes:
			ans = "the server accepts it"
		case modelsetup.HoldsNo:
			ans = "the server refuses it (it has not read the directory yet, or runs under another home or an older build)"
		default:
			ans = "server not reachable: " + modelping.Clean(reason)
		}
		rows = append(rows, fmt.Sprintf("  %-14s %s  %s  %s", e.Name, fp[e.Name], grantsText(tokenfile.Grants{HeaderMode: e.HeaderMode, Admin: e.Admin, LocalOnly: e.LocalOnly}), ans))
	}
	for _, es := range store.Statuses() {
		if es.Valid || es.Default {
			continue
		}
		row := fmt.Sprintf("  %-14s rejected: %s", es.Name, modelping.Clean(es.Reason))
		if es.LocalOnly {
			row += " (its value is still restricted to local models, if it can be read: no token holding it gets cloud models while the " + tokenfile.LocalSuffix + " file is there)"
		}
		rows = append(rows, row)
	}
	return degraded, rows
}
