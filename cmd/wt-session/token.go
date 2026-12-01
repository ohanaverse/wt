// wt token — the client half of the model server's token lifecycle (#790):
// `import` saves a token on this machine and points [model-server] at it,
// framing the input so a truncated or mistyped token is refused before it is
// written. A token value is never printed; the fingerprint (8 hex of a
// domain-separated SHA-256) is all that is ever shown.
//
// The admin commands that moved to wt-model (rotate, status, copy-to) are
// hidden pointer stubs registered from movedCommands in moved.go.
package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/charmbracelet/x/term"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelclient"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelmode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelping"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tokenfile"
	"github.com/spf13/cobra"
)

// importOpts is `wt token import`'s flags.
type importOpts struct {
	url, fromFile      string
	noCheck, handshake bool
}

// tokenCmd is `wt token`: a group whose only live command is import. It has no
// RunE: a bare `wt token` prints the group help, and rotate/status/copy-to are
// hidden stubs from movedCommands so they point at wt-model (exit 1) rather
// than reading as a group that succeeded.
func tokenCmd(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "token",
		Short: "Save the model server's token on this machine",
		Long: "Work with the client copy of the model server's token. Only import is\n" +
			"live here; rotate, status and copy-to run on the server host as\n" +
			"`wt-model token ...`. A token value is never printed: a fingerprint\n" +
			"(8 hex characters) stands for it.",
		Args: cobra.NoArgs,
	}
	cmd.AddCommand(tokenImportCmd(a))
	return cmd
}

// tokenImportCmd is `wt token import [--url URL] [--from-file PATH] [--no-check]
// [--handshake]`.
func tokenImportCmd(a *app) *cobra.Command {
	var o importOpts
	cmd := &cobra.Command{
		Use:   "import",
		Short: "Save a model server token on this machine and point this client at it",
		Long: "Read one token line, check it against the model server, write it to\n" +
			"~/.config/agent-wt/remote-model-server.token (mode 0600) and set\n" +
			"[model-server] to remote with the stored url or --url. The import is\n" +
			"framed before anything is planned: exactly one newline-terminated line,\n" +
			"at most 4 KiB, printable ASCII with no spaces. A token the server refuses\n" +
			"or a server that does not answer is a refusal that leaves the existing\n" +
			"token file untouched; --no-check saves a token whose server cannot answer\n" +
			"and says it is unverified. A terminal is refused on any input (a typed\n" +
			"token would echo), including --from-file - or a terminal PATH: use a file.\n\n" +
			"Flags:\n" +
			"  --url URL         The model server's url; defaults to the stored one\n" +
			"  --from-file PATH  Read the token from PATH (\"-\" is stdin)\n" +
			"  --no-check        Save the token even when the server does not answer\n" +
			"  --handshake       Print the ready line before reading, for wt-model token copy-to\n\n" +
			"A stored local mode is refused even when the environment overrides it: there\n" +
			"the token file is the server's own, so run `wt-model token rotate` instead.\n\n" +
			"Exit codes:\n" +
			"  0  imported\n" +
			"  1  refused before anything was written (nothing changed), or failed during\n" +
			"     the write; the token file may already hold the new token while\n" +
			"     [model-server] is unchanged — run the import again",
		Example: "  wt token import < FILE\n  wt token import --from-file FILE --url http://HOST:8787",
		Args:    tokenImportArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runTokenImport(cmd, o)
		},
	}
	cmd.Flags().StringVar(&o.url, "url", "", "The model server's url; defaults to the stored one")
	cmd.Flags().StringVar(&o.fromFile, "from-file", "", "Read the token from PATH (\"-\" is stdin)")
	cmd.Flags().BoolVar(&o.noCheck, "no-check", false, "Save the token even when the server does not answer")
	cmd.Flags().BoolVar(&o.handshake, "handshake", false, "Print the ready line before reading, for wt-model token copy-to")
	return cmd
}

// tokenImportArgs refuses a positional without quoting it. cobra.NoArgs would
// echo args[0], printing a token passed as `wt token import "$WT_MODEL_TOKEN"`.
func tokenImportArgs(_ *cobra.Command, args []string) error {
	if len(args) != 0 {
		return errors.New("wt token import takes no positional arguments; pipe the token (wt token import < FILE) or pass --from-file FILE; nothing was changed")
	}
	return nil
}

// runTokenImport is `wt token import`. Each step returns before the next on
// failure, so a refusal writes nothing: the token value goes only into the
// plan that writes it, and the output names the fingerprint, never the token.
func runTokenImport(cmd *cobra.Command, o importOpts) error {
	stdout, stderr := cmd.OutOrStdout(), cmd.ErrOrStderr()

	// Read the stored table before announcing readiness. An inline token makes
	// every non-native session refuse before token_file is read, so copy-to must
	// not send a replacement that cannot take effect. Its value is never shown.
	env := modelmode.DefaultEnv()
	file := env.Config.Read()
	stored := config.ModelServerState{}
	if file.Table != nil {
		stored = *file.Table
	}
	if stored.Token != "" {
		return exitcode.New(1, errors.New(
			"config.toml's [model-server] holds an inline token, which every non-native session refuses before it reads token_file, so the import would not take effect — remove the token key by hand (its value is not shown here or deleted), then run the import again; nothing was changed"), false)
	}

	// 1. --handshake: the ready line first, so copy-to knows an importer is
	// there before it writes the token to this stdin.
	if o.handshake {
		fmt.Fprintln(stdout, modelmode.ImportHandshakeLine)
	}

	// 2. Input: one framed line. Refuse a terminal before its contents are
	// read, whether it is stdin, the "-" alias, or an opened --from-file path.
	// The opened-handle ioctl also catches /dev/stdin, /dev/fd/0 and /dev/tty.
	var in io.Reader
	switch {
	case o.fromFile == "-" || o.fromFile == "":
		if stdinTTY() {
			return exitcode.New(1, errors.New(
				"stdin is a terminal, where a typed token would echo — redirect a file into it (wt token import < FILE) or pass --from-file FILE; nothing was changed"), false)
		}
		in = cmd.InOrStdin()
	default:
		f, err := os.Open(o.fromFile)
		if err != nil {
			// The path alone may hold a token typed into the wrong place: only
			// the OS reason is shown.
			return exitcode.New(1, fmt.Errorf("cannot read the --from-file path: %s; nothing was changed", pathErrorReason(err)), false)
		}
		defer f.Close()
		if term.IsTerminal(f.Fd()) {
			return exitcode.New(1, errors.New(
				"the --from-file path is a terminal, where a typed token would echo — redirect a file into stdin (wt token import < FILE) or pass --from-file FILE that is not a terminal; nothing was changed"), false)
		}
		in = f
	}
	tok, err := modelmode.ReadImportToken(in)
	if err != nil {
		return exitcode.New(1, fmt.Errorf("the token input was refused: %s; nothing was changed", importRule(err)), false)
	}

	// 3. This machine's stored mode, not its environment-resolved mode: an
	// override must not bypass the server machine's refusal. WT_MODEL_MODE=local
	// is the one environment mode that refuses too, as the spec states.
	storedMode, _ := modelmode.ParseMode(stored.Mode)
	envMode, _ := modelmode.ParseMode(os.Getenv("WT_MODEL_MODE"))
	if storedMode == modelmode.ModeLocal {
		return exitcode.New(1, errors.New(
			"this machine's stored mode is local, where the token file is the server's own; importing over it would break the server — run wt-model token rotate on this machine instead; nothing was changed"), false)
	}
	if envMode == modelmode.ModeLocal {
		return exitcode.New(1, errors.New(
			"WT_MODEL_MODE=local selects the machine's own server token file; importing over it would break the server — run wt-model token rotate on this machine instead; nothing was changed"), false)
	}
	url := strings.TrimSpace(o.url)
	if url == "" {
		url = strings.TrimSpace(stored.URL)
	}
	if url == "" {
		return exitcode.New(1, errors.New("no model server url is stored here; pass --url URL; nothing was changed"), false)
	}

	// 4. Always offer the pasted token to the server. --no-check relaxes only a
	// check that could not verify it; a reachable 401 or another API still
	// refuses, so a bad replacement cannot destroy a working token.
	st := modelmode.Observe(cmd.Context(), env, modelmode.ObserveOptions{CheckURL: url, CheckToken: tok})
	addr := modelping.Addr(url)
	saveUnchecked := false
	if !st.Server.Checked {
		if !o.noCheck {
			msg := st.Server.Message
			if msg == "" {
				msg = "not checked"
			}
			return exitcode.New(1, fmt.Errorf(
				"the server at %s was not checked (%s); nothing was changed — fix what stopped the check, or pass --no-check to save the token unverified",
				addr, msg), false)
		}
		saveUnchecked = true
	}
	if st.Server.Checked && !st.Server.OK {
		switch st.Server.Kind {
		case modelmode.KindUnauthorized:
			return exitcode.New(1, fmt.Errorf(
				"the server at %s refused this token (fingerprint %s); nothing was changed — check it is the server's current token (on the server host: wt-model token status)",
				addr, tokenfile.Fingerprint(string(tok))), false)
		case modelmode.KindUnreachable:
			if !o.noCheck {
				return exitcode.New(1, fmt.Errorf(
					"the server at %s did not answer the check (%s); nothing was changed — start it or fix --url, or pass --no-check to save the token unverified",
					addr, modelmode.ServerFailure(st.Server)), false)
			}
			saveUnchecked = true
		default:
			// A server that is not this one: saving a token for it is not a way
			// out, so --no-check is not offered.
			return exitcode.New(1, fmt.Errorf(
				"the check of %s failed (%s); nothing was changed",
				addr, modelmode.ServerFailure(st.Server)), false)
		}
	}

	// 5. Plan and apply: the Mode tab's remote plan over the pasted token.
	plan, err := modelmode.BuildPlanWith(st, modelmode.Desired{Mode: modelmode.ModeRemote, URL: url, PastedToken: tok, SaveUnchecked: saveUnchecked}, modelmode.PlanHooks{})
	if err != nil {
		var refusal *modelmode.RefusalError
		if errors.As(err, &refusal) {
			msg := strings.Join(refusal.Reasons, "; ")
			if !strings.HasSuffix(msg, "nothing was changed") {
				msg += "; nothing was changed"
			}
			return exitcode.New(1, errors.New(msg), false)
		}
		return err
	}
	if res := modelmode.Apply(cmd.Context(), env, plan, nil); res.Err != nil {
		return modelclient.Still(res.Err, "the token file may already hold the new token while [model-server] is unchanged; run the import again")
	}

	// 6. Notes: what makes the import not take effect here, a short token, an
	// unverified save, and a re-pointed token_file.
	for _, name := range []string{"WT_MODEL_TOKEN_FILE", "WT_MODEL_TOKEN"} {
		if os.Getenv(name) != "" {
			fmt.Fprintf(stderr, "wt: note: %s is set in this shell, so a session started here keeps using that token, not the one just imported\n", name)
		}
	}
	if tokenfile.Short(string(tok)) {
		fmt.Fprintf(stderr, "wt: note: the token is shorter than 32 characters (fingerprint %s); wt-model token rotate makes longer ones\n", tokenfile.Fingerprint(string(tok)))
	}
	if saveUnchecked {
		if st.Server.Checked {
			fmt.Fprintln(stderr, "wt: note: the server did not answer (--no-check); the token is saved unverified")
		} else {
			fmt.Fprintln(stderr, "wt: note: the server was not checked (--no-check); the token is saved unverified")
		}
	}
	if stored.TokenFile != "" {
		old := modelmode.ExpandIn(strings.TrimSpace(stored.TokenFile), st.Host.Home)
		if old != plan.Want.TokenFile {
			fmt.Fprintf(stderr, "wt: note: token_file under [model-server] now names %s (it named %s); the old file is left in place\n", plan.Want.TokenFile, old)
		}
	}

	// 7. The one success line: fingerprint, path, server. Never the token.
	fmt.Fprintf(stdout, "wt: token imported: fingerprint %s, saved to %s, server %s\n",
		tokenfile.Fingerprint(string(tok)), plan.Want.TokenFile, url)
	return nil
}

// importRule is ReadImportToken's refusal rule; a non-framing read error is
// shown by pathErrorReason, so a failed read of a --from-file path (say, a
// directory) never echoes that path, which may hold a token.
func importRule(err error) string {
	var ie *modelmode.ImportInputError
	if errors.As(err, &ie) {
		return ie.Rule
	}
	return pathErrorReason(err)
}

// pathErrorReason is a file-open failure's OS reason only, never its path: a
// path typed into the wrong place can hold a token.
func pathErrorReason(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}
