// Package forge tells which code host an origin remote lives on and, for
// Gitea (and its fork Forgejo), asks its REST API the questions the cleanup
// engine asks `gh` on GitHub: which pull requests have this head branch,
// which open ones target this base. Answers come back as the JSON `gh pr
// list --json ...` prints, so internal/cleanup parses one shape for both.
package forge

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// Kind is the code host a remote belongs to.
type Kind string

const (
	// KindNone is a host wt has no PR lookup for: PR state is not applicable.
	KindNone   Kind = ""
	KindGitHub Kind = "github"
	KindGitea  Kind = "gitea"
)

// Remote is a parsed origin URL plus the forge kind found for its host.
type Remote struct {
	Kind  Kind
	Host  string // host[:port] as written in an http(s) URL; bare host for ssh forms
	Owner string
	Repo  string
	// APIRoot is the Gitea API root (https://host[:port]/api/v1); "" for other kinds.
	APIRoot string
}

// OwnRepo is owner/repo, "" when there is none.
func (r Remote) OwnRepo() string {
	if r.Owner == "" || r.Repo == "" {
		return ""
	}
	return r.Owner + "/" + r.Repo
}

var (
	httpURL = regexp.MustCompile(`^(https?)://(?:[^@/]+@)?([^/@\s]+)/([^/\s]+)/([^/\s]+?)(?:\.git)?/?$`)
	sshURL  = regexp.MustCompile(`^ssh://(?:[^@/]+@)?([^/:@\s]+)(?::\d+)?/([^/\s]+)/([^/\s]+?)(?:\.git)?/?$`)
	scpURL  = regexp.MustCompile(`^(?:[^@/\s]+@)?([^/:@\s]+):([^/\s]+)/([^/\s]+?)(?:\.git)?/?$`)
)

// parse splits a remote URL into scheme ("http", "https" or "ssh"), host,
// owner and repo; ok is false for a path, an ssh alias with no owner/repo
// shape or anything else it cannot read.
func parse(raw string) (scheme, host, owner, repo string, ok bool) {
	raw = strings.TrimSpace(raw)
	if m := httpURL.FindStringSubmatch(raw); m != nil {
		return m[1], m[2], m[3], m[4], true
	}
	if m := sshURL.FindStringSubmatch(raw); m != nil {
		return "ssh", m[1], m[2], m[3], true
	}
	if !strings.Contains(raw, "://") {
		if m := scpURL.FindStringSubmatch(raw); m != nil {
			return "ssh", m[1], m[2], m[3], true
		}
	}
	return "", "", "", "", false
}

// override is WT_FORGE: github, gitea, or none (no PR lookups). Anything else
// is ignored.
func override() (Kind, bool) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("WT_FORGE"))) {
	case "github":
		return KindGitHub, true
	case "gitea", "forgejo":
		return KindGitea, true
	case "none":
		return KindNone, true
	}
	return KindNone, false
}

// ProbeTimeout bounds the one unauthenticated version request made per host.
const ProbeTimeout = 2 * time.Second

// probeFn asks a host whether it speaks the Gitea API; a seam for tests.
var probeFn = realProbe

var (
	probeMu    sync.Mutex
	probeCache = map[string]bool{}
)

func realProbe(apiRoot string) bool {
	if testing.Testing() {
		return false
	}
	return mayBeGitea(&http.Client{Timeout: ProbeTimeout}, apiRoot)
}

// mayBeGitea is false only when the host clearly answers that it is not a
// Gitea server. No answer, a server error, a rate limit or a sign-in wall is
// true: the lookup then runs and, failing, reads as unknown rather than as
// "no PRs apply here".
func mayBeGitea(c *http.Client, apiRoot string) bool {
	resp, err := c.Get(apiRoot + "/version")
	if err != nil {
		return true
	}
	defer resp.Body.Close()
	switch s := resp.StatusCode; {
	case s == http.StatusUnauthorized, s == http.StatusForbidden, s == http.StatusTooManyRequests, s >= 500:
		return true
	case s != http.StatusOK:
		return false
	}
	var v struct {
		Version string `json:"version"`
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return true
	}
	return json.Unmarshal(b, &v) == nil && v.Version != ""
}

func isGitea(apiRoot string) bool {
	probeMu.Lock()
	defer probeMu.Unlock()
	if v, ok := probeCache[apiRoot]; ok {
		return v
	}
	v := probeFn(apiRoot)
	probeCache[apiRoot] = v
	return v
}

// StubProbeForTest replaces the Gitea probe and clears its cache; it returns
// the function that restores both. Production code never calls it.
func StubProbeForTest(fn func(apiRoot string) bool) (restore func()) {
	probeMu.Lock()
	old, oldCache := probeFn, probeCache
	probeFn, probeCache = fn, map[string]bool{}
	probeMu.Unlock()
	return func() {
		probeMu.Lock()
		probeFn, probeCache = old, oldCache
		probeMu.Unlock()
	}
}

// Detect reads a remote URL: github.com is GitHub; any other host is Gitea
// unless its /api/v1/version clearly says otherwise (mayBeGitea; one probe per
// host per process), or when WT_FORGE=gitea says so; WT_FORGE=none turns every
// lookup off. A URL it cannot read, or a host that says it is neither, is
// KindNone.
func Detect(rawURL string) Remote {
	scheme, host, owner, repo, ok := parse(rawURL)
	if !ok {
		return Remote{}
	}
	r := Remote{Host: host, Owner: owner, Repo: repo}
	forced, isForced := override()
	if isForced && forced == KindNone {
		return Remote{Host: host}
	}
	bare := strings.ToLower(host)
	if i := strings.LastIndex(bare, ":"); i >= 0 && scheme != "ssh" {
		bare = bare[:i]
	}
	if (!isForced || forced == KindGitHub) && bare == "github.com" {
		r.Kind = KindGitHub
		return r
	}
	if isForced && forced == KindGitHub {
		return Remote{Host: host}
	}
	// A Gitea server is reached over http(s) on the host the URL names. An
	// ssh remote carries no web port, so ask the default https one.
	web := "https"
	if scheme == "http" {
		web = "http"
	}
	root := (&url.URL{Scheme: web, Host: host, Path: "/api/v1"}).String()
	// WT_GITEA_URL names the web address when it is not the remote's host on
	// the default port (an ssh remote to a server on http://host:3000). It
	// speaks for that host only, so an origin elsewhere is never looked up on
	// it; WT_FORGE=gitea applies it to a remote under another host name.
	if u := giteaURL(); u != "" && (isForced || hostname(u) == hostname("//"+bare)) {
		root = u + "/api/v1"
	}
	if isForced || isGitea(root) {
		r.Kind, r.APIRoot = KindGitea, root
		return r
	}
	return Remote{Host: host}
}

// giteaURL is WT_GITEA_URL without a trailing slash, https when it names no
// scheme; "" when unset.
func giteaURL() string {
	u := strings.TrimRight(strings.TrimSpace(os.Getenv("WT_GITEA_URL")), "/")
	if u != "" && !strings.Contains(u, "://") {
		u = "https://" + u
	}
	return u
}

// hostname is the lower-cased host of a URL without its port; "" if unreadable.
func hostname(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}
