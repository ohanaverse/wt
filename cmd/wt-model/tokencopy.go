// wt-model token copy-to — send the server's token to `wt token import` on
// another machine, over ssh, with the value on the pipe only: it is written to
// the remote command's stdin after that command has announced itself with
// modelmode.ImportHandshakeLine, never into argv, the environment or the
// terminal. The destination is an allowlist, the host must be known, the ssh
// options are fixed (an opt-in --ssh-config adds only `-F FILE` in front, and
// its known-hosts files are then where "known" is looked up), and remote
// output is relayed cleaned with any token redacted; only the fingerprint is
// ever printed for the token.
package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/ohanaverse/wt/internal/cli"
	"github.com/ohanaverse/wt/internal/exitcode"
	"github.com/ohanaverse/wt/internal/modelmode"
	"github.com/ohanaverse/wt/internal/modelping"
	"github.com/ohanaverse/wt/internal/servestate"
	"github.com/ohanaverse/wt/internal/tokenfile"
	"github.com/spf13/cobra"
)

// hostRE is the destination allowlist: [user@]host with letters, digits, '.',
// '_' or '-', or a bracketed IPv6 host. validHost also refuses a leading '-'
// on either part, which the character class alone would allow.
var hostRE = regexp.MustCompile(`^(?:[A-Za-z0-9._-]+@)?(?:[A-Za-z0-9._-]+|\[[0-9A-Fa-f:.]+\])$`)

// The character classes --remote-wt and --url accept: a path on the remote's
// non-login PATH, and a URL with no userinfo. remoteCommand shell-quotes the
// URL because bracketed IPv6 literals are glob characters to a remote zsh.
var (
	remoteWtRE = regexp.MustCompile(`^[A-Za-z0-9._/~-]+$`)
	urlRE      = regexp.MustCompile(`^[A-Za-z0-9:/._\[\]-]+$`)
	safePathRE = regexp.MustCompile(`^[A-Za-z0-9/._+@%:,=~-]+$`)
)

// copyOpts is `wt-model token copy-to`'s flags. SSHConfig is --ssh-config's
// file ("" when the flag is absent); SSHConfigSet tells an explicit empty
// value, which is refused, from no flag.
type copyOpts struct {
	URL          string
	RemoteWt     string
	SSHConfig    string
	SSHConfigSet bool
	DryRun       bool
	Yes          bool
	// Name is --name's value: send that named client token instead of the
	// token file's. NameSet tells an explicit empty value, which is refused,
	// from no flag.
	Name    string
	NameSet bool
}

// tokenCopyToCmd is `wt-model token copy-to HOST [--ssh-config FILE] [--url URL]
// [--remote-wt PATH] [--dry-run] [--yes]`. rec is the record store tokenCmd was
// registered with, so the real serverToken seam reads the command's own
// record, not the default.
func tokenCopyToCmd(h *host, rec servestate.Store) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "copy-to HOST",
		Short: "Send the token to wt on HOST over ssh, for a remote client",
		Long: "Send the model server's token to `wt token import` on HOST over ssh, for\n" +
			"a client on another machine. The token goes to ssh's stdin only, after\n" +
			"the remote has announced itself with its ready line; it never appears\n" +
			"in argv, the environment or the terminal, and only its fingerprint is\n" +
			"printed.\n\n" +
			"With --name NAME it sends that named client token (see 'token add' and\n" +
			"'token rotate --name') instead of the token file's, which is the shared\n" +
			"token. Without --name, while named tokens exist, the plan warns what the\n" +
			"token file's token holds (header-mode and admin; admin, local models\n" +
			"only, when a .local file holds its value) and the question says so\n" +
			"(--yes answers it): a peer should usually get its own.\n" +
			"--name host is refused: the host token never leaves this host.\n\n" +
			"HOST must be [user@]host (letters, digits, '.', '_', '-', or a bracketed\n" +
			"IPv6 host) and already be in known_hosts, unless a terminal can answer\n" +
			"ssh's own host-key prompt (--yes never overrides that). --remote-wt\n" +
			"names the wt program on HOST's non-login PATH when plain `wt` is not\n" +
			"there. --url is stored on HOST when the client has none; a server that\n" +
			"listens on loopback only draws a warning before anything is sent.\n\n" +
			"--ssh-config FILE runs ssh as `ssh -F FILE` (in place of ~/.ssh/config),\n" +
			"for the plan's `ssh -G` too, and HOST must then be known in that config's\n" +
			"UserKnownHostsFile or GlobalKnownHostsFile (under its HostKeyAlias when\n" +
			"it sets one). FILE may not have an Include line. FILE is\n" +
			"trusted like ~/.ssh/config, so it must be a regular file you own that\n" +
			"group and others cannot write (not a symlink); anything else is refused\n" +
			"before ssh starts. With StrictHostKeyChecking no in FILE the known-hosts\n" +
			"check proves nothing. The token still goes to ssh's stdin only.\n\n" +
			"Exit codes:\n" +
			"  0  sent and imported (or --dry-run)\n" +
			"  1  could not start (a bad host, url, --remote-wt or --ssh-config; an\n" +
			"     unknown host with no terminal; no ssh; no usable token file);\n" +
			"     nothing was sent\n" +
			"  2  the handshake never came, or the remote import failed; the remote's\n" +
			"     cleaned output is relayed\n" +
			"  3  approval missing or declined",
		Example: "  wt-model token copy-to --dry-run client.example\n" +
			"  wt-model token copy-to --yes --url http://this-host:8787 client.example\n" +
			"  wt-model token copy-to --ssh-config ./vm.ssh_config --url http://host.vm:8787 vm",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			url, _ := cmd.Flags().GetString("url")
			remoteWt, _ := cmd.Flags().GetString("remote-wt")
			sshConfig, _ := cmd.Flags().GetString("ssh-config")
			dry, _ := cmd.Flags().GetBool("dry-run")
			yes, _ := cmd.Flags().GetBool("yes")
			name, _ := cmd.Flags().GetString("name")
			return runCopyTo(cmd, h, rec, args[0], copyOpts{URL: url, RemoteWt: remoteWt, SSHConfig: sshConfig, SSHConfigSet: cmd.Flags().Changed("ssh-config"), DryRun: dry, Yes: yes, Name: name, NameSet: cmd.Flags().Changed("name")})
		},
	}
	cmd.Flags().String("ssh-config", "", "An ssh config file to run ssh with (ssh -F FILE) in place of ~/.ssh/config")
	cmd.Flags().String("url", "", "The model server URL to store on HOST (default: the client's stored one)")
	cmd.Flags().String("remote-wt", "", "The wt program on HOST's non-login PATH (default: wt)")
	cmd.Flags().String("name", "", "Send this named client token instead of the token file's (see 'token add')")
	cmd.Flags().Bool("dry-run", false, "Print the plan and change nothing")
	cmd.Flags().Bool("yes", false, "Send without asking")
	return cmd
}

// runCopyTo is `wt-model token copy-to`'s body. Every refusal before the
// handshake sends nothing; the value is held in one local and reaches only
// ssh's stdin.
func runCopyTo(cmd *cobra.Command, h *host, rec servestate.Store, host string, o copyOpts) error {
	ctx := cmd.Context()
	out := cmd.OutOrStdout()
	errOut := cmd.ErrOrStderr()

	if !validHost(host) {
		return exitcode.New(1, errors.New("refusing the host: it must be [user@]host with letters, digits, '.', '_' or '-' (bracketed IPv6 for the host), and neither part may start with '-'"), false)
	}
	if o.RemoteWt != "" && !remoteWtRE.MatchString(o.RemoteWt) {
		return exitcode.New(1, errors.New("refusing --remote-wt: only letters, digits and '.', '_', '/', '~', '-' are allowed"), false)
	}
	if o.URL != "" && !urlRE.MatchString(o.URL) {
		return exitcode.New(1, errors.New("refusing --url: only letters, digits and ':', '/', '.', '_', '[', ']', '-' are allowed"), false)
	}
	if o.SSHConfigSet {
		// Checked before anything runs: the file decides where ssh connects
		// and which host keys it trusts. Made absolute so it can never read as
		// an option, and the plan and the rerun name it unambiguously.
		if o.SSHConfig == "" {
			return exitcode.New(1, errors.New("refusing --ssh-config: it names no file"), false)
		}
		abs, err := filepath.Abs(o.SSHConfig)
		if err != nil {
			return exitcode.New(1, fmt.Errorf("refusing --ssh-config: %w", err), false)
		}
		if err := checkSSHConfig(abs, os.Getuid()); err != nil {
			return exitcode.New(1, err, false)
		}
		o.SSHConfig = abs
	}

	if o.NameSet {
		switch {
		case o.Name == tokenfile.DefaultName:
			return exitcode.New(1, errors.New(`"default" is the token file: omit --name to send it`), false)
		case tokenfile.IsHost(o.Name):
			return exitcode.New(1, errors.New(`the host token never leaves this host: it is this machine's own credential, with every grant; give the peer a named token of its own ('wt-model token add NAME', then 'copy-to --name NAME'); nothing was sent`), false)
		case !tokenfile.ValidName(o.Name):
			return exitcode.New(1, badNameError(o.Name), false)
		}
	}

	info, err := h.serverToken(ctx, rec)
	if err != nil {
		return exitcode.New(1, err, false)
	}
	// The value is read once, here, and that local is what the plan
	// fingerprints and what reaches ssh's stdin: a rotation that lands in
	// between cannot make the shown fingerprint differ from what is sent.
	tokenPath := info.Path
	tokenLabel := tokenfile.DefaultName
	var token string
	var warnDefault bool
	defaultGrants := "header-mode and admin"
	dir, serverIgnoresDir := h.tokenDirFor(ctx, rec)
	if o.NameSet {
		if dir == "" {
			return exitcode.New(1, errors.New("no wt-model home to keep the token directory in (set XDG_CONFIG_HOME or HOME)"), false)
		}
		token, err = tokenfile.ReadNamed(dir, o.Name)
		if err != nil {
			if errors.Is(err, tokenfile.ErrNotFound) {
				return exitcode.New(1, fmt.Errorf("no token named %q in %s", o.Name, dir), false)
			}
			return exitcode.New(1, err, false)
		}
		// The server reads a named token only from a trusted directory and
		// only while the store counts it valid (not a duplicate of the token
		// file's value, not loose): refuse to send what it would 401.
		if why := namedTokenProblem(info.Path, dir, o.Name); why != "" {
			return exitcode.New(1, fmt.Errorf("token %q cannot be sent: %s", o.Name, why), false)
		}
		tokenPath, _, err = tokenfile.NamedPath(dir, o.Name)
		if err != nil {
			return exitcode.New(1, err, false)
		}
		tokenLabel = o.Name
	} else {
		token, err = tokenfile.Load(info.Path)
		if err != nil {
			return exitcode.New(1, err, false)
		}
		if dir != "" {
			// A directory that cannot be trusted gives a default-only store
			// and an error; only peer entries make the warning (the host token is this machine's own).
			store, _ := tokenfile.LoadStore(info.Path, dir)
			if store != nil {
				for _, e := range store.Entries() {
					switch {
					case e.Name == tokenfile.DefaultName:
						defaultGrants = heldGrantsText(e)
					case !tokenfile.IsHost(e.Name):
						warnDefault = true
					}
				}
			}
		}
	}
	// A wt-launched agent can hold this token in its own environment. ssh must
	// not inherit it: SendEnv would transmit it before the importer handshake.
	childEnv := withoutTokenEnv(os.Environ(), token)
	if o.NameSet {
		// The shared token must not ride out either: a peer sent its own token
		// is not meant to learn the one with every grant.
		if def, derr := tokenfile.Load(info.Path); derr == nil {
			childEnv = withoutTokenEnv(childEnv, def)
		}
	}
	// Nor the host token, which a host session started on it holds: found the
	// way the host's own clients find it, and never printed.
	if hp := tokenfile.HostPath(info.Path, dir); hp != info.Path {
		if ht, herr := tokenfile.Load(hp); herr == nil {
			childEnv = withoutTokenEnv(childEnv, ht)
		}
	}
	fp := tokenfile.Fingerprint(token)

	tgt, err := h.sshResolve(ctx, sshResolveArgv(o.SSHConfig, host))
	if err != nil {
		return exitcode.New(1, err, false)
	}
	// The lookup searches the files ssh itself will check for this target: its
	// UserKnownHostsFile and GlobalKnownHostsFile, as `ssh -G` reports them
	// (under --ssh-config that is FILE's; without, the default config's).
	// Nothing reported (nil) is the plain `ssh-keygen -F`, the default file.
	khFiles := strings.Fields(tgt.KnownHosts)
	if o.SSHConfig != "" && len(khFiles) == 0 {
		return exitcode.New(1, errors.New("refusing --ssh-config: ssh -G names no UserKnownHostsFile for HOST, so it cannot be checked as known"), false)
	}
	khFiles = append(khFiles, strings.Fields(tgt.GlobalKnownHosts)...)
	if len(khFiles) == 0 {
		khFiles = nil
	}
	// ssh -G prints the paths unquoted: "/tmp/a b/kh" arrives as "/tmp/a"
	// and "b/kh". A piece that is not absolute (or ~/) cannot be read
	// safely, so the whole list is refused rather than guessed at.
	for _, f := range khFiles {
		if f != "none" && !strings.HasPrefix(f, "/") && !strings.HasPrefix(f, "~/") {
			return exitcode.New(1, fmt.Errorf("refusing: ssh's known-hosts file list has a path that is not absolute (%s), or one with a space, which ssh -G cannot show whole; name absolute paths without spaces", modelping.Clean(f)), false)
		}
	}
	known, err := h.sshKnownHost(ctx, knownHostEntry(tgt), khFiles)
	if err != nil {
		return exitcode.New(1, err, false)
	}
	if !known {
		tty, terr := h.openTTY()
		if terr != nil {
			if o.SSHConfig != "" {
				return exitcode.New(1, errors.New("the host is not in the --ssh-config's known-hosts files and there is no terminal to answer ssh's host-key prompt; connect to it once by hand (ssh -F FILE HOST), then run this again"), false)
			}
			return exitcode.New(1, errors.New("the host is not in known_hosts and there is no terminal to answer ssh's host-key prompt; connect to it once by hand (ssh HOST), then run this again"), false)
		}
		_ = tty.Close()
	}

	dest := sshDestination(tgt)
	if loopbackOnly(info.Listen) {
		fmt.Fprintf(errOut, "wt-model: warning: the server listens on %s, so a client on another machine cannot reach it; give the client an address it can reach (--url URL)\n", modelping.Clean(info.Listen))
	}
	if tokenfile.Short(token) {
		fmt.Fprintln(errOut, "wt-model: note: the token is shorter than 32 characters; consider 'wt-model token rotate'")
	}

	command := remoteCommand(o.RemoteWt, o.URL)
	fmt.Fprintf(out, "send the token to %s over ssh:\n", dest)
	fmt.Fprintf(out, "  destination  %s\n", dest)
	if o.SSHConfig != "" {
		fmt.Fprintf(out, "  ssh config   %s\n", modelping.Clean(o.SSHConfig))
	}
	fmt.Fprintf(out, "  remote       %s\n", command)
	fmt.Fprintf(out, "  token        %s\n", tokenLabel)
	fmt.Fprintf(out, "  fingerprint  %s\n", fp)
	fmt.Fprintf(out, "  token file   %s\n", tokenPath)
	if o.NameSet && serverIgnoresDir {
		fmt.Fprintln(out, "  warning      the running server's record names no token directory (--token-dir \"\" or an older build): it does not read named tokens, so the client would get 401 until the server is restarted with this build")
	}
	if warnDefault {
		fmt.Fprintln(out, "  warning      this is the token file's token: "+defaultGrants+"; named tokens exist, so send one of them with --name NAME unless this client must have these grants")
	}
	if o.URL != "" {
		fmt.Fprintf(out, "  url          %s\n", o.URL)
	} else {
		fmt.Fprintln(out, "  url          the client's stored url")
	}

	if o.DryRun {
		return nil
	}
	if !o.Yes {
		question := "send the token to " + dest + " over ssh"
		if warnDefault {
			question = "send the shared default token (" + defaultGrants + ") to " + dest + " over ssh, although named tokens exist"
		}
		ok, err := h.confirmChange(question)
		if err != nil {
			return cli.NoTerminalRefusal(err, "--yes", "nothing was sent")
		}
		if !ok {
			return cli.Declined("nothing was sent")
		}
	}

	sess, err := h.sshStart(ctx, sshArgv(o.SSHConfig, host, command), childEnv)
	if err != nil {
		return exitcode.New(1, err, false)
	}
	lines := newSessionLines(io.LimitReader(sess.Stdout(), 64*1024))
	defer lines.Close()

	// The handshake: nothing is sent until the remote prints exactly the
	// ready line. Banner lines before it are kept for the relay; EOF, the
	// timeout or a cancelled context kills ssh and sends nothing.
	timer := time.NewTimer(h.sshHandshakeTimeout)
	defer timer.Stop()
	var seen []string
handshake:
	for {
		select {
		case line, ok := <-lines.ch:
			if !ok {
				return copyHandshakeFailure(lines, sess, seen, token, errOut)
			}
			if line == modelmode.ImportHandshakeLine {
				break handshake
			}
			seen = append(seen, line)
		case <-timer.C:
			return copyHandshakeFailure(lines, sess, seen, token, errOut)
		case <-ctx.Done():
			lines.Close()
			sess.Kill()
			_ = sess.Wait()
			return exitcode.New(2, errors.New("cancelled before the token was sent; nothing was sent"), false)
		}
	}

	stdin := sess.Stdin()
	if _, err := io.WriteString(stdin, token+"\n"); err != nil {
		lines.Close()
		sess.Kill()
		_ = sess.Wait()
		return exitcode.New(2, errors.New("the remote importer could not take the token; nothing was imported"), false)
	}
	_ = stdin.Close()

	var after []string
reading:
	for {
		select {
		case line, ok := <-lines.ch:
			if !ok {
				break reading
			}
			after = append(after, line)
		case <-ctx.Done():
			lines.Close()
			sess.Kill()
			_ = sess.Wait()
			return exitcode.New(2, errors.New("cancelled while reading the remote importer's output; the token was sent"), false)
		}
	}

	werr := sess.Wait()
	relay := redactRemote(strings.Join(append(seen, after...), "\n"), token)
	if werr != nil {
		if relay != "" {
			fmt.Fprintln(errOut, relay)
		}
		msg := "the remote import failed"
		if o.URL == "" {
			msg += "; if the client has no stored url, rerun: " + remoteURLRerun(info, o.SSHConfig, host, o.Name)
		}
		return exitcode.New(2, errors.New(msg), false)
	}
	if relay != "" {
		fmt.Fprintln(out, relay)
	}
	fmt.Fprintf(out, "wt-model: token sent to %s: fingerprint %s\n", dest, fp)
	return nil
}

// copyHandshakeFailure kills ssh that never printed the ready line: nothing
// was sent; what it did print is relayed (redacted and bounded) and the error
// names the likely cause and the way out.
func copyHandshakeFailure(lines *sessionLines, sess sshSession, seen []string, token string, errOut io.Writer) error {
	lines.Close()
	sess.Kill()
	_ = sess.Wait()
	if text := redactRemote(strings.Join(seen, "\n"), token); text != "" {
		fmt.Fprintln(errOut, text)
	}
	return exitcode.New(2, errors.New("the remote never said it was ready; is wt installed on HOST, on the PATH a non-login ssh command gets? pass --remote-wt PATH"), false)
}

// validHost is the destination allowlist: hostRE, and no leading '-' on the
// user or the host part (which the character class alone would allow).
func validHost(s string) bool {
	if !hostRE.MatchString(s) {
		return false
	}
	user, host := "", s
	if i := strings.LastIndex(s, "@"); i >= 0 {
		user, host = s[:i], s[i+1:]
	}
	return !strings.HasPrefix(user, "-") && !strings.HasPrefix(host, "-")
}

// withoutTokenEnv drops every environment entry whose value contains token.
// This covers both ANTHROPIC_AUTH_TOKEN=TOKEN and a token embedded in
// ANTHROPIC_CUSTOM_HEADERS, while leaving unrelated ssh settings inherited.
func withoutTokenEnv(env []string, token string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		_, value, _ := strings.Cut(entry, "=")
		if token != "" && strings.Contains(value, token) {
			continue
		}
		out = append(out, entry)
	}
	return out
}

// remoteCommand is the one string ssh hands the remote shell: the wt program
// (or --remote-wt's path) and the import invocation, with --url when given.
func remoteCommand(remoteWt, url string) string {
	prog := "wt"
	if remoteWt != "" {
		prog = remoteWt
	}
	cmd := prog + " token import --handshake"
	if url != "" {
		// The URL allowlist excludes single quotes. Quote only this argument:
		// brackets in an IPv6 literal are a zsh glob, while a leading ~ in the
		// program path must remain unquoted for remote tilde expansion.
		cmd += " --url '" + url + "'"
	}
	return cmd
}

// sshArgv is the fixed option list that removes the ways the token could be
// echoed, forwarded or intercepted, then "--", HOST and the one command; with
// an ssh config (--ssh-config) `-F FILE` comes first. Command-line -o options
// win over the file only for their own keywords; FILE still decides the
// destination, proxying, Match exec and host-key policy (trusted like
// ~/.ssh/config, hence checkSSHConfig).
func sshArgv(sshConfig, host, command string) []string {
	return append(sshConfigArgs(sshConfig), "-T", "-o", "RequestTTY=no", "-o", "RemoteCommand=none", "-o", "ClearAllForwardings=yes", "-o", "PermitLocalCommand=no", "--", host, command)
}

// sshResolveArgv is the `ssh -G` the plan resolves HOST with: the same
// -F FILE as the real run, so both name one destination.
func sshResolveArgv(sshConfig, host string) []string {
	return append(sshConfigArgs(sshConfig), "-G", "--", host)
}

// sshConfigArgs is "ssh", then "-F FILE" when an ssh config is given.
func sshConfigArgs(sshConfig string) []string {
	if sshConfig == "" {
		return []string{"ssh"}
	}
	return []string{"ssh", "-F", sshConfig}
}

// checkSSHConfig is --ssh-config's rule, checked before any ssh runs: path
// must exist and be a regular file (not a symlink, not a directory) owned by
// uid that group and others cannot write. Its errors name the path, cleaned.
func checkSSHConfig(path string, uid int) error {
	name := modelping.Clean(path)
	fi, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("refusing --ssh-config: %s does not exist", name)
	case err != nil:
		return fmt.Errorf("refusing --ssh-config: could not read %s", name)
	case fi.Mode()&fs.ModeSymlink != 0:
		return fmt.Errorf("refusing --ssh-config: %s is a symbolic link; name the file itself", name)
	case !fi.Mode().IsRegular():
		return fmt.Errorf("refusing --ssh-config: %s is not a regular file", name)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("refusing --ssh-config: could not read the owner of %s", name)
	}
	if int64(st.Uid) != int64(uid) {
		return fmt.Errorf("refusing --ssh-config: %s is not owned by you", name)
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("refusing --ssh-config: %s is writable by group or others (chmod go-w on it is the fix)", name)
	}
	// An Include hands whoever can write the included file (or its directory)
	// ProxyCommand, Match exec and HostName, so FILE must stand alone.
	data, err := os.ReadFile(path)
	if err != nil || len(data) > 1<<20 {
		return fmt.Errorf("refusing --ssh-config: could not read %s", name)
	}
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.FieldsFunc(strings.TrimSpace(line), func(r rune) bool { return r == ' ' || r == '\t' || r == '=' })
		if len(f) > 0 && strings.EqualFold(f[0], "include") {
			return fmt.Errorf("refusing --ssh-config: %s has an Include line, which would trust files this check does not look at; put the settings in the one file", name)
		}
	}
	return nil
}

// sshDestination is the resolved destination the plan shows: user@host.
func sshDestination(t sshTarget) string {
	host := modelping.Clean(t.HostName)
	if user := modelping.Clean(t.User); user != "" {
		return user + "@" + host
	}
	return host
}

// knownHostEntry is the name `ssh-keygen -F` looks up for a resolved target:
// its HostKeyAlias verbatim when the config sets one (ssh verifies the key
// under the alias, with no [ ]:port form, so checking the hostname instead
// would pass a host whose key ssh may then accept unverified), else the bare
// hostname on the default port and [host]:port otherwise.
func knownHostEntry(t sshTarget) string {
	if t.HostKeyAlias != "" {
		return t.HostKeyAlias
	}
	if t.Port == "" || t.Port == "22" {
		return t.HostName
	}
	return "[" + t.HostName + "]:" + t.Port
}

// redactRemote is remote output for the user: the token becomes [redacted] in
// all of s first, then each line is flattened with modelping.Clean, capped to
// 200 runes, and at most 4 lines are kept ("(N more lines)" after them).
func redactRemote(s, token string) string {
	if token != "" {
		s = strings.ReplaceAll(s, token, "[redacted]")
	}
	var out []string
	for _, line := range strings.Split(s, "\n") {
		out = append(out, capRunes(modelping.Clean(line), 200))
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	if len(out) > 4 {
		more := len(out) - 4
		out = append(out[:4], fmt.Sprintf("(%d more lines)", more))
	}
	return strings.Join(out, "\n")
}

// capRunes cuts s to max runes, ending in "…" when it was longer.
func capRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if r := []rune(s); len(r) > max {
		return string(r[:max-1]) + "…"
	}
	return s
}

// loopbackOnly reports whether listen (host:port) binds only a loopback
// address. An unparsable listen is not loopback-only: no warning from a guess.
func loopbackOnly(listen string) bool {
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}

// rerunPath is a path as one shell word for the rerun command: unchanged when
// it holds only safe characters, else single-quoted (a quote inside becomes
// '\”) with control and bidi runes dropped. Clean would collapse the spaces
// of a path like "/home/me/my vm/ssh_config" and split it into two words.
func rerunPath(p string) string {
	if safePathRE.MatchString(p) {
		return p
	}
	p = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, p)
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}

// remoteURLRerun is the exact command to rerun with a URL the client can
// reach, for a remote that has none stored. Its scheme follows the server:
// http:// against a TLS listener would send the bearer token unencrypted. A
// run with --ssh-config keeps it (sshConfig, "" for none), or the rerun would
// resolve HOST through the default config instead.
func remoteURLRerun(info serverTokenInfo, sshConfig, host, name string) string {
	port := "8787"
	if _, p, err := net.SplitHostPort(info.Listen); err == nil && p != "" {
		port = p
	}
	scheme := "http"
	if info.TLS {
		scheme = "https"
	}
	rerun := "wt-model token copy-to "
	if sshConfig != "" {
		rerun += "--ssh-config " + rerunPath(sshConfig) + " "
	}
	if name != "" {
		// The rerun must send the same token, never fall back to the file's.
		rerun += "--name " + name + " "
	}
	rerun += "--url " + scheme + "://THIS-HOST:" + port + " " + host
	if info.TLS {
		rerun += "; on the client, first set ca_file under [model-server] to the server's certificate (or WT_MODEL_CA_FILE), unless the system already trusts its CA"
	}
	return rerun
}

// sessionLines streams a session's merged stdout/stderr as lines to a channel.
// Close it when the caller stops reading: the reader goroutine then exits
// instead of blocking on a send nobody receives.
type sessionLines struct {
	ch   chan string
	stop chan struct{}
	once sync.Once
}

// newSessionLines starts reading r line by line into a channel that closes at
// EOF or on a read error; a line longer than 64 KiB ends the read.
func newSessionLines(r io.Reader) *sessionLines {
	l := &sessionLines{ch: make(chan string), stop: make(chan struct{})}
	go func() {
		defer close(l.ch)
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 4096), 64*1024)
		for sc.Scan() {
			select {
			case l.ch <- sc.Text():
			case <-l.stop:
				return
			}
		}
	}()
	return l
}

// Close stops the reader goroutine, once.
func (l *sessionLines) Close() { l.once.Do(func() { close(l.stop) }) }

// heldGrantsText says what e, the token file's entry, lets its holder do:
// index.toml may have demoted it, and a .local file restricts it.
func heldGrantsText(e tokenfile.Entry) string {
	text := "no header-mode or admin"
	switch {
	case e.HeaderMode && e.Admin:
		text = "header-mode and admin"
	case e.HeaderMode:
		text = "header-mode"
	case e.Admin:
		text = "admin"
	}
	if e.LocalOnly {
		text += ", local models only"
	}
	return text
}

// namedTokenProblem is why the running server would not accept the named token
// name from dir, "" when it would: the directory is not trusted (a symlink, or
// group or other can write it), the file is rejected (a loose mode, a foreign
// owner, a short or duplicate value), or the store does not list it. It never
// holds a value.
func namedTokenProblem(defaultFile, dir, name string) string {
	store, _ := tokenfile.LoadStore(defaultFile, dir)
	if store == nil {
		return "the token file cannot be loaded"
	}
	if d := store.Degraded(); d != "" {
		return "the token directory is not trusted: " + modelping.Clean(d)
	}
	for _, st := range store.Statuses() {
		if st.Name != name {
			continue
		}
		if st.Valid {
			return ""
		}
		return "the server would reject it: " + modelping.Clean(st.Reason)
	}
	return "the server does not list it"
}
