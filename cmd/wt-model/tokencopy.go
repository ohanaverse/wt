// wt-model token copy-to — send the server's token to `wt token import` on
// another machine, over ssh, with the value on the pipe only: it is written to
// the remote command's stdin after that command has announced itself with
// modelmode.ImportHandshakeLine, never into argv, the environment or the
// terminal. The destination is an allowlist, the host must be known, the ssh
// options are fixed, and remote output is relayed cleaned with any token
// redacted; only the fingerprint is ever printed for the token.
package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/cli"
	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelmode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelping"
	"github.com/ohanaverse/local-ai-setup/wt/internal/servestate"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tokenfile"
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
)

// copyOpts is `wt-model token copy-to`'s flags.
type copyOpts struct {
	URL      string
	RemoteWt string
	DryRun   bool
	Yes      bool
}

// tokenCopyToCmd is `wt-model token copy-to HOST [--url URL] [--remote-wt PATH]
// [--dry-run] [--yes]`. rec is the record store tokenCmd was registered with,
// so the real serverToken seam reads the command's own record, not the default.
func tokenCopyToCmd(h *host, rec servestate.Store) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "copy-to HOST",
		Short: "Send the token to wt on HOST over ssh, for a remote client",
		Long: "Send the model server's token to `wt token import` on HOST over ssh, for\n" +
			"a client on another machine. The token goes to ssh's stdin only, after\n" +
			"the remote has announced itself with its ready line; it never appears\n" +
			"in argv, the environment or the terminal, and only its fingerprint is\n" +
			"printed.\n\n" +
			"HOST must be [user@]host (letters, digits, '.', '_', '-', or a bracketed\n" +
			"IPv6 host) and already be in known_hosts, unless a terminal can answer\n" +
			"ssh's own host-key prompt (--yes never overrides that). --remote-wt\n" +
			"names the wt program on HOST's non-login PATH when plain `wt` is not\n" +
			"there. --url is stored on HOST when the client has none; a server that\n" +
			"listens on loopback only draws a warning before anything is sent.\n\n" +
			"Exit codes:\n" +
			"  0  sent and imported (or --dry-run)\n" +
			"  1  could not start (a bad host, url or --remote-wt; an unknown host\n" +
			"     with no terminal; no ssh; no usable token file); nothing was sent\n" +
			"  2  the handshake never came, or the remote import failed; the remote's\n" +
			"     cleaned output is relayed\n" +
			"  3  approval missing or declined",
		Example: "  wt-model token copy-to --dry-run client.example\n  wt-model token copy-to --yes --url http://this-host:8787 client.example",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			url, _ := cmd.Flags().GetString("url")
			remoteWt, _ := cmd.Flags().GetString("remote-wt")
			dry, _ := cmd.Flags().GetBool("dry-run")
			yes, _ := cmd.Flags().GetBool("yes")
			return runCopyTo(cmd, h, rec, args[0], copyOpts{URL: url, RemoteWt: remoteWt, DryRun: dry, Yes: yes})
		},
	}
	cmd.Flags().String("url", "", "The model server URL to store on HOST (default: the client's stored one)")
	cmd.Flags().String("remote-wt", "", "The wt program on HOST's non-login PATH (default: wt)")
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

	info, err := h.serverToken(ctx, rec)
	if err != nil {
		return exitcode.New(1, err, false)
	}
	token, err := tokenfile.Load(info.Path)
	if err != nil {
		return exitcode.New(1, err, false)
	}
	// A wt-launched agent can hold this token in its own environment. ssh must
	// not inherit it: SendEnv would transmit it before the importer handshake.
	childEnv := withoutTokenEnv(os.Environ(), token)
	fp := tokenfile.Fingerprint(token)

	tgt, err := h.sshResolve(ctx, host)
	if err != nil {
		return exitcode.New(1, err, false)
	}
	known, err := h.sshKnownHost(ctx, knownHostEntry(tgt))
	if err != nil {
		return exitcode.New(1, err, false)
	}
	if !known {
		tty, terr := h.openTTY()
		if terr != nil {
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
	fmt.Fprintf(out, "  remote       %s\n", command)
	fmt.Fprintf(out, "  fingerprint  %s\n", fp)
	fmt.Fprintf(out, "  token file   %s\n", info.Path)
	if o.URL != "" {
		fmt.Fprintf(out, "  url          %s\n", o.URL)
	} else {
		fmt.Fprintln(out, "  url          the client's stored url")
	}

	if o.DryRun {
		return nil
	}
	if !o.Yes {
		ok, err := h.confirmChange("send the token to " + dest + " over ssh")
		if err != nil {
			return cli.NoTerminalRefusal(err, "--yes", "nothing was sent")
		}
		if !ok {
			return cli.Declined("nothing was sent")
		}
	}

	sess, err := h.sshStart(ctx, sshArgv(host, command), childEnv)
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
			msg += "; if the client has no stored url, rerun: " + remoteURLRerun(info, host)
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
// echoed, forwarded or intercepted, then "--", HOST and the one command.
func sshArgv(host, command string) []string {
	return []string{"ssh", "-T", "-o", "RequestTTY=no", "-o", "RemoteCommand=none", "-o", "ClearAllForwardings=yes", "-o", "PermitLocalCommand=no", "--", host, command}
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
// the bare hostname on the default port, [host]:port otherwise.
func knownHostEntry(t sshTarget) string {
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

// remoteURLRerun is the exact command to rerun with a URL the client can
// reach, for a remote that has none stored. Its scheme follows the server:
// http:// against a TLS listener would send the bearer token unencrypted.
func remoteURLRerun(info serverTokenInfo, host string) string {
	port := "8787"
	if _, p, err := net.SplitHostPort(info.Listen); err == nil && p != "" {
		port = p
	}
	scheme := "http"
	if info.TLS {
		scheme = "https"
	}
	rerun := "wt-model token copy-to --url " + scheme + "://THIS-HOST:" + port + " " + host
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
