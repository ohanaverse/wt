package selfupdate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/buildinfo"
)

// Where the installer and a ref's head live; LOCAL_AI_INSTALL_URL and
// LOCAL_AI_HEAD_URL replace them (tests, mirrors), the way install.sh's
// LOCAL_AI_TARBALL_URL replaces its download URL.
const (
	installURLFmt = "https://raw.githubusercontent.com/ohanaverse/local-ai-setup/%s/install.sh"
	headURLFmt    = "https://api.github.com/repos/ohanaverse/local-ai-setup/commits/%s"
	maxBody       = 8 << 20
	shortLen      = 12
)

// ValidRef reports whether ref may be put in a URL and an environment
// variable: only [A-Za-z0-9._/-], no "..", not starting with "-" or "/".
func ValidRef(ref string) bool {
	if ref == "" || strings.Contains(ref, "..") || ref[0] == '-' || ref[0] == '/' {
		return false
	}
	for _, r := range ref {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '.', r == '_', r == '/', r == '-':
		default:
			return false
		}
	}
	return true
}

func (e Env) getenv(k string) string {
	if e.Getenv != nil {
		return e.Getenv(k)
	}
	return os.Getenv(k)
}

func short(sha string) string {
	if len(sha) > shortLen {
		return sha[:shortLen]
	}
	return sha
}

// RunClient updates (or, with check, only checks) a machine with no usable
// checkout by running the repo's install.sh for ref. Exit codes: 0 done, up to
// date or update available (--check), 1 could not start or could not check, 2
// the installer failed, 3 approval missing or declined. With no terminal and
// no --yes nothing is downloaded.
func RunClient(ctx context.Context, ref string, check, yes bool, env Env) (int, error) {
	out := env.Out
	if out == nil {
		out = io.Discard
	}
	ref = strings.TrimSpace(ref)
	if !ValidRef(ref) {
		return 1, fmt.Errorf("invalid --ref %q: use letters, digits and . _ / - only, no \"..\", and not a leading - or /", ref)
	}
	if check {
		fetch := env.Fetch
		if fetch == nil {
			fetch = fetchWith(newHTTPClient(), shaAccept)
		}
		return clientCheck(ctx, ref, env, fetch, out)
	}
	fetch := env.Fetch
	if fetch == nil {
		fetch = fetchWith(newHTTPClient(), "")
	}
	yes = yes || env.Yes
	if !yes && (!env.Interactive || env.Confirm == nil) {
		return 3, ErrApprovalMissing
	}
	src := env.getenv("LOCAL_AI_INSTALL_URL")
	if src == "" {
		src = fmt.Sprintf(installURLFmt, ref)
	}
	shown := redact(src)
	script, err := fetch(ctx, src)
	if err != nil {
		return 1, fmt.Errorf("could not download %s: %s", shown, scrub(err, src))
	}
	if len(script) == 0 {
		return 1, fmt.Errorf("could not download %s: empty answer", shown)
	}
	fmt.Fprintf(out, "Downloaded the installer from %s (%d bytes)\n", shown, len(script))
	if !yes {
		q := fmt.Sprintf("Run the installer downloaded from %s (%d bytes) with bash? It rebuilds and reinstalls the wt client from ref %s.", shown, len(script), ref)
		ok, err := env.Confirm(q)
		if err != nil {
			if errors.Is(err, ErrApprovalMissing) {
				return 3, ErrApprovalMissing
			}
			return 1, err
		}
		if !ok {
			return 3, ErrDeclined
		}
	}
	write := env.WriteTemp
	if write == nil {
		write = realWriteTemp
	}
	path, remove, err := write(script)
	if err != nil {
		return 1, fmt.Errorf("could not save the installer: %w", err)
	}
	defer remove()
	fmt.Fprintf(out, "Running the installer for ref %s\n", ref)
	// env adds LOCAL_AI_REF (and LOCAL_AI_PREFIX, so the install lands where
	// this wt runs); a Run that sets no stdin reads /dev/null.
	args := []string{"LOCAL_AI_REF=" + ref}
	if env.getenv("LOCAL_AI_PREFIX") == "" {
		execDir := realExecDir
		if env.ExecDir != nil {
			execDir = env.ExecDir
		}
		if dir := execDir(); dir != "" {
			args = append(args, "LOCAL_AI_PREFIX="+dir)
		}
	}
	args = append(args, "bash", path)
	_, code, err := env.Run(ctx, "", "env", args...)
	if err != nil {
		return 1, fmt.Errorf("could not run bash: %w", err)
	}
	if code != 0 {
		return 2, fmt.Errorf("the installer failed (exit %d); the installed binaries may be partly updated, rerun it to finish", code)
	}
	fmt.Fprintln(out, "Updated: the wt client is reinstalled by install.sh.")
	return 0, nil
}

// clientCheck compares the installed commit with the ref's head; it
// downloads and runs no script.
func clientCheck(ctx context.Context, ref string, env Env, fetch func(context.Context, string) ([]byte, error), out io.Writer) (int, error) {
	fail := func(why string) (int, error) { return 1, fmt.Errorf("could not check: %s", why) }
	var installed string
	if env.Commit != nil {
		installed = env.Commit()
	} else {
		installed = buildinfo.Current().Commit
	}
	installed = strings.ToLower(strings.TrimSpace(installed))
	if installed == "" {
		return fail("this build does not record its commit")
	}
	src := env.getenv("LOCAL_AI_HEAD_URL")
	if src == "" {
		src = fmt.Sprintf(headURLFmt, ref)
	}
	body, err := fetch(ctx, src)
	if err != nil {
		return fail(scrub(err, src))
	}
	head := strings.ToLower(strings.TrimSpace(string(body)))
	if len(head) < shortLen || len(head) > 64 || strings.Trim(head, "0123456789abcdef") != "" {
		return fail("the answer from " + redact(src) + " is not a commit sha")
	}
	if len(installed) >= shortLen && installed[:shortLen] == head[:shortLen] {
		fmt.Fprintf(out, "Up to date: %s\n", short(installed))
		return 0, nil
	}
	fmt.Fprintf(out, "Update available: installed %s → %s\n", short(installed), short(head))
	return 0, nil
}

const shaAccept = "application/vnd.github.sha"

// redact returns raw as scheme, host and path only: any userinfo (a password or
// a username-only token) shows as "***@", and the query and fragment are
// dropped, since either may carry a token. Text that does not parse as a URL
// is not echoed.
func redact(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "<unparseable URL>"
	}
	c := *u
	hadUser := c.User != nil
	c.User = nil
	c.RawQuery, c.ForceQuery = "", false
	c.Fragment, c.RawFragment = "", ""
	s := c.String()
	if hadUser {
		// url.User would escape the stars; the marker goes in after "//".
		s = strings.Replace(s, "//", "//***@", 1)
	}
	return s
}

// scrub is err's text with every secret part of raw hidden: the whole URL is
// replaced by its redacted form, then any userinfo, query value or fragment
// left in the text (a transport error can quote them apart, or escaped) is
// replaced by "***". A LOCAL_AI_*_URL may carry a token in any of them.
func scrub(err error, raw string) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	msg := strings.ReplaceAll(err.Error(), raw, redact(raw))
	u, perr := url.Parse(raw)
	if perr != nil {
		return msg
	}
	var secrets []string
	if u.User != nil {
		secrets = append(secrets, u.User.String(), u.User.Username())
		if pw, ok := u.User.Password(); ok {
			secrets = append(secrets, pw)
		}
	}
	secrets = append(secrets, u.RawQuery, u.Fragment, u.EscapedFragment())
	for _, vs := range u.Query() {
		for _, v := range vs {
			secrets = append(secrets, v, url.QueryEscape(v))
		}
	}
	for _, s := range secrets {
		// A part of three bytes or fewer ("git", "1") would mangle ordinary
		// words; the whole-URL replacement above already covered it there.
		if len(s) > 3 {
			msg = strings.ReplaceAll(msg, s, "***")
		}
	}
	return msg
}

// realExecDir is the directory of the running executable with symlinks
// resolved, or "" when it cannot be told.
func realExecDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	return filepath.Dir(exe)
}

// newHTTPClient is the real transport: a timeout and noDowngrade.
func newHTTPClient() *http.Client {
	return &http.Client{Timeout: 30 * time.Second, CheckRedirect: noDowngrade}
}

// noDowngrade refuses a redirect from an https request to a non-https target,
// naming only the host.
func noDowngrade(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
		return fmt.Errorf("refusing a redirect from https to %s (host %s)", req.URL.Scheme, req.URL.Hostname())
	}
	return nil
}

// fetchWith returns a fetch that reads a file:// URL from disk and an
// http(s) URL with hc; the body is capped. A non-empty accept is sent as the
// Accept header (the head lookup asks for the bare-sha media type).
func fetchWith(hc *http.Client, accept string) func(context.Context, string) ([]byte, error) {
	return func(ctx context.Context, raw string) ([]byte, error) {
		u, err := url.Parse(raw)
		if err != nil {
			return nil, errors.New("not a valid URL")
		}
		if u.Scheme == "file" {
			f, err := os.Open(u.Path)
			if err != nil {
				return nil, err
			}
			defer f.Close()
			b, err := io.ReadAll(io.LimitReader(f, maxBody+1))
			if err != nil {
				return nil, err
			}
			if len(b) > maxBody {
				return nil, errors.New("the answer is too large")
			}
			return b, nil
		}
		if u.Scheme != "https" && u.Scheme != "http" {
			return nil, fmt.Errorf("unsupported URL scheme %q", u.Scheme)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
		if err != nil {
			return nil, errors.New("not a valid URL")
		}
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		resp, err := hc.Do(req)
		if err != nil {
			return nil, errors.New(scrub(err, raw))
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
				return nil, fmt.Errorf("HTTP %d (rate limited or refused)", resp.StatusCode)
			}
			return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
		if err != nil {
			return nil, err
		}
		if len(b) > maxBody {
			return nil, errors.New("the answer is too large")
		}
		return b, nil
	}
}

// realWriteTemp writes data to a new 0600 file in the temp dir.
func realWriteTemp(data []byte) (string, func(), error) {
	f, err := os.CreateTemp("", "wt-install-*.sh")
	if err != nil {
		return "", nil, err
	}
	rm := func() { os.Remove(f.Name()) }
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		rm()
		return "", nil, err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		rm()
		return "", nil, err
	}
	if err := f.Close(); err != nil {
		rm()
		return "", nil, err
	}
	return f.Name(), rm, nil
}
