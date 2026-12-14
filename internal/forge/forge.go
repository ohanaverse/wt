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
	c := &http.Client{Timeout: ProbeTimeout}
	resp, err := c.Get(apiRoot + "/version")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var v struct {
		Version string `json:"version"`
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return err == nil && json.Unmarshal(b, &v) == nil && v.Version != ""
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
// when its /api/v1/version answers (one probe per host per process), or when
// WT_FORGE=gitea says so; WT_FORGE=none turns every lookup off. A URL it
// cannot read, or a host that is neither, is KindNone.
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
	// the default port (an ssh remote to a server on http://host:3000).
	if u := strings.TrimRight(strings.TrimSpace(os.Getenv("WT_GITEA_URL")), "/"); u != "" {
		root = u + "/api/v1"
	}
	if isForced || isGitea(root) {
		r.Kind, r.APIRoot = KindGitea, root
		return r
	}
	return Remote{Host: host}
}

func testingTesting() bool { return testing.Testing() }
