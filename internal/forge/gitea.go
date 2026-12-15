package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	// RequestTimeout bounds one Gitea API call.
	RequestTimeout = 15 * time.Second
	// pageSize is the page size asked for; a server may cap it lower.
	pageSize = 50
	// maxPages bounds one listing: 40 pages of 50 PRs per state.
	maxPages = 40
	// cacheTTL is how long a repository's PR listing is reused, so a gather
	// over many branches reads each state once, not once per branch.
	cacheTTL = 5 * time.Second
)

// errUnderTest keeps a test binary off the network, as for gh.
var errUnderTest = errors.New("gitea API is not called from a test binary")

type giteaPR struct {
	Number         int    `json:"number"`
	State          string `json:"state"`
	Merged         bool   `json:"merged"`
	MergeCommitSHA string `json:"merge_commit_sha"`
	Head           struct {
		// Label is the bare branch name. Ref is that name only while the
		// branch exists: once deleted, it is the PR's own refs/pull/N/head.
		Label string `json:"label"`
		Ref   string `json:"ref"`
		SHA   string `json:"sha"`
		Repo  *struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
	Base struct {
		Ref  string `json:"ref"`
		Repo *struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"base"`
}

type listing struct {
	prs       []giteaPR
	truncated bool
}

// snap is one read of a repository's listings, copied out of the cache entry
// under its lock so a refresh never races a reader.
type snap struct {
	open, closed listing
}

type cacheEntry struct {
	mu     sync.Mutex
	at     time.Time
	open   listing
	closed listing
	err    error
}

var (
	cacheMu sync.Mutex
	cache   = map[string]*cacheEntry{}
)

// Flush forgets every cached listing. A caller starting a new round of
// lookups (a gather, a re-check before a removal) calls it, so the answer is
// never older than the round that asked.
func Flush() {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	cache = map[string]*cacheEntry{}
}

// ghRow is the shape `gh pr list --json ...` prints, which internal/cleanup
// reads for every forge.
type ghRow struct {
	Number      int    `json:"number"`
	State       string `json:"state"`
	HeadRefName string `json:"headRefName"`
	HeadRefOid  string `json:"headRefOid"`
	BaseRefName string `json:"baseRefName"`
	MergeCommit *struct {
		Oid string `json:"oid"`
	} `json:"mergeCommit"`
	HeadRepository *struct {
		NameWithOwner string `json:"nameWithOwner"`
	} `json:"headRepository"`
	IsCrossRepository bool `json:"isCrossRepository"`
}

// headBranch is the name of a PR's head branch, which outlives the branch in
// Head.Label. A git branch name holds no ':', so an "owner:" prefix is cut.
func headBranch(p giteaPR) string {
	if l := p.Head.Label; l != "" {
		return l[strings.LastIndex(l, ":")+1:]
	}
	return p.Head.Ref
}

func toRow(p giteaPR) ghRow {
	state := "OPEN"
	switch {
	case p.Merged:
		state = "MERGED"
	case p.State != "open":
		state = "CLOSED"
	}
	row := ghRow{Number: p.Number, State: state, HeadRefName: headBranch(p), HeadRefOid: p.Head.SHA, BaseRefName: p.Base.Ref}
	if p.Merged && p.MergeCommitSHA != "" {
		row.MergeCommit = &struct {
			Oid string `json:"oid"`
		}{p.MergeCommitSHA}
	}
	head, base := "", ""
	if p.Head.Repo != nil {
		head = p.Head.Repo.FullName
		row.HeadRepository = &struct {
			NameWithOwner string `json:"nameWithOwner"`
		}{head}
	}
	if p.Base.Repo != nil {
		base = p.Base.Repo.FullName
	}
	// A head repository that is gone (a deleted fork) is cross-repository.
	row.IsCrossRepository = !strings.EqualFold(head, base)
	return row
}

// PRsByHead is `gh pr list --head <branch> --state all` for a Gitea remote:
// every PR (any state) whose head branch is branch, as gh's JSON. Gitea's list
// cannot filter by head, so the open and closed listings are read (cached for
// a few seconds) and filtered here. An open listing cut off at the page cap is
// an error (an open PR may be missing), as is a closed one with no match.
func PRsByHead(r Remote, branch string) ([]byte, error) {
	e, err := listPRs(r)
	if err != nil {
		return nil, err
	}
	rows := []ghRow{}
	for _, l := range []listing{e.open, e.closed} {
		for _, p := range l.prs {
			if headBranch(p) == branch {
				rows = append(rows, toRow(p))
			}
		}
	}
	if e.open.truncated || (len(rows) == 0 && e.closed.truncated) {
		return nil, fmt.Errorf("gitea pr list: more than %d PRs in a state; %q may have one beyond the page cap", maxPages*pageSize, branch)
	}
	return json.Marshal(rows)
}

// PRsByBase is `gh pr list --base <branch> --state open` for a Gitea remote,
// with each PR's head branch name.
func PRsByBase(r Remote, base string) ([]byte, error) {
	e, err := listPRs(r)
	if err != nil {
		return nil, err
	}
	rows := []ghRow{}
	for _, p := range e.open.prs {
		if p.Base.Ref == base {
			rows = append(rows, toRow(p))
		}
	}
	if e.open.truncated {
		return nil, fmt.Errorf("gitea pr list: more than %d open PRs; the list may be cut off", maxPages*pageSize)
	}
	return json.Marshal(rows)
}

func listPRs(r Remote) (snap, error) {
	if r.Kind != KindGitea || r.APIRoot == "" || r.OwnRepo() == "" {
		return snap{}, errors.New("gitea pr list: not a Gitea remote")
	}
	key := r.APIRoot + "|" + strings.ToLower(r.OwnRepo())
	cacheMu.Lock()
	e := cache[key]
	if e == nil {
		e = &cacheEntry{}
		cache[key] = e
	}
	cacheMu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.at.IsZero() && time.Since(e.at) < cacheTTL {
		return snap{e.open, e.closed}, e.err
	}
	e.open, e.closed, e.err = listing{}, listing{}, nil
	ctx, cancel := context.WithTimeout(context.Background(), RequestTimeout*4)
	defer cancel()
	auth := credentialFor(r)
	if e.open, e.err = fetchState(ctx, r, "open", auth); e.err == nil {
		e.closed, e.err = fetchState(ctx, r, "closed", auth)
	}
	e.at = time.Now()
	return snap{e.open, e.closed}, e.err
}

func fetchState(ctx context.Context, r Remote, state string, auth func(*http.Request)) (listing, error) {
	var out listing
	total := -1
	for page := 1; page <= maxPages; page++ {
		u := fmt.Sprintf("%s/repos/%s/%s/pulls?state=%s&limit=%d&page=%d",
			r.APIRoot, url.PathEscape(r.Owner), url.PathEscape(r.Repo), state, pageSize, page)
		batch, n, err := getPage(ctx, u, auth)
		if err != nil {
			return listing{}, err
		}
		if n >= 0 {
			total = n
		}
		out.prs = append(out.prs, batch...)
		if len(batch) == 0 || (total >= 0 && len(out.prs) >= total) {
			return out, nil
		}
	}
	out.truncated = total < 0 || len(out.prs) < total
	return out, nil
}

func getPage(ctx context.Context, u string, auth func(*http.Request)) ([]giteaPR, int, error) {
	if isTest() {
		return nil, -1, errUnderTest
	}
	ctx, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, -1, err
	}
	req.Header.Set("Accept", "application/json")
	if auth != nil {
		auth(req)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, -1, fmt.Errorf("gitea pr list timed out after %s", RequestTimeout)
		}
		return nil, -1, fmt.Errorf("gitea pr list: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, -1, fmt.Errorf("gitea pr list: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		hint := ""
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusNotFound {
			hint = " (a private repository needs a git credential for the host, or WT_GITEA_TOKEN with WT_GITEA_URL)"
		}
		return nil, -1, fmt.Errorf("gitea pr list: HTTP %d%s", resp.StatusCode, hint)
	}
	var prs []giteaPR
	if err := json.Unmarshal(body, &prs); err != nil {
		return nil, -1, fmt.Errorf("gitea pr list: unexpected output: %v", err)
	}
	total := -1
	if v := resp.Header.Get("X-Total-Count"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			total = n
		}
	}
	return prs, total, nil
}

var httpClient = &http.Client{}

// isTest is a seam: true under `go test`, so no test reaches a real server
// unless it sets its own transport through UseClientForTest.
var isTest = func() bool { return testing.Testing() && httpClient.Transport == nil }

// UseClientForTest points the Gitea calls at c (an httptest server's client)
// and returns the function that restores the default.
func UseClientForTest(c *http.Client) (restore func()) {
	old := httpClient
	httpClient = c
	Flush()
	return func() { httpClient = old }
}

// credentialFor finds how to authenticate to r: WT_GITEA_TOKEN (a token
// header, sent only to the server WT_GITEA_URL names), else the git credential
// helper's answer for the host (basic auth), else nothing (public repositories
// answer anyway).
func credentialFor(r Remote) func(*http.Request) {
	if t := strings.TrimSpace(os.Getenv("WT_GITEA_TOKEN")); t != "" && tokenAllowed(r.APIRoot) {
		return func(req *http.Request) { req.Header.Set("Authorization", "token "+t) }
	}
	if isTest() {
		return nil
	}
	u, err := url.Parse(r.APIRoot)
	// A stored credential never goes out in the clear; set WT_GITEA_TOKEN to
	// send one over http on purpose.
	if err != nil || u.Scheme != "https" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "credential", "fill")
	cmd.Stdin = strings.NewReader("protocol=" + u.Scheme + "\nhost=" + u.Host + "\n\n")
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never", "GIT_ASKPASS=true", "SSH_ASKPASS=true")
	var out bytes.Buffer
	cmd.Stdout = &out
	// A helper's child holding stdout open must not outlast the timeout.
	cmd.WaitDelay = time.Second
	if cmd.Run() != nil {
		return nil
	}
	var user, pass string
	for _, l := range strings.Split(out.String(), "\n") {
		switch {
		case strings.HasPrefix(l, "username="):
			user = strings.TrimPrefix(l, "username=")
		case strings.HasPrefix(l, "password="):
			pass = strings.TrimPrefix(l, "password=")
		}
	}
	if pass == "" {
		return nil
	}
	return func(req *http.Request) { req.SetBasicAuth(user, pass) }
}

// tokenAllowed says whether WT_GITEA_TOKEN may be sent to apiRoot: only to the
// host WT_GITEA_URL names. The origin URL comes from the cloned repository, so
// it cannot say where the token may go.
func tokenAllowed(apiRoot string) bool {
	base := giteaURL()
	if base == "" {
		return false
	}
	a, aerr := url.Parse(apiRoot)
	b, berr := url.Parse(base)
	return aerr == nil && berr == nil && strings.EqualFold(a.Host, b.Host)
}
