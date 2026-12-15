package forge

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestParse(t *testing.T) {
	for url, want := range map[string]string{
		"https://github.com/o/r.git":                       "https|github.com|o|r",
		"https://gitea.example.ts.net:3000/ohanaverse/local-ai-setup": "https|gitea.example.ts.net:3000|ohanaverse|local-ai-setup",
		"http://user@git.lan/o/r/":                         "http|git.lan|o|r",
		"ssh://git@git.lan:2222/o/r.git":                   "ssh|git.lan|o|r",
		"git@git.lan:o/r.git":                              "ssh|git.lan|o|r",
		"/srv/git/repo.git":                                "",
		"https://git.lan/onlyone":                          "",
	} {
		s, h, o, r, ok := parse(url)
		got := ""
		if ok {
			got = strings.Join([]string{s, h, o, r}, "|")
		}
		if got != want {
			t.Errorf("parse(%q) = %q, want %q", url, got, want)
		}
	}
}

func TestDetect(t *testing.T) {
	var probed []string
	defer StubProbeForTest(func(root string) bool {
		probed = append(probed, root)
		return strings.Contains(root, "gitea.lan") || strings.Contains(root, "gitea.example.ts.net")
	})()
	if r := Detect("git@github.com:o/r.git"); r.Kind != KindGitHub || r.OwnRepo() != "o/r" {
		t.Errorf("github: %+v", r)
	}
	r := Detect("https://gitea.example.ts.net:3000/ohanaverse/x")
	if r.Kind != KindGitea || r.APIRoot != "https://gitea.example.ts.net:3000/api/v1" || r.OwnRepo() != "ohanaverse/x" {
		t.Errorf("gitea https: %+v", r)
	}
	if r := Detect("git@gitea.lan:o/r.git"); r.Kind != KindGitea || r.APIRoot != "https://gitea.lan/api/v1" {
		t.Errorf("gitea ssh: %+v", r)
	}
	if r := Detect("http://gitea.lan:3000/o/r"); r.APIRoot != "http://gitea.lan:3000/api/v1" {
		t.Errorf("gitea http keeps scheme: %+v", r)
	}
	if r := Detect("https://other.example/o/r"); r.Kind != KindNone || r.OwnRepo() != "" {
		t.Errorf("unknown host: %+v", r)
	}
	n := len(probed)
	Detect("https://other.example/o/r2")
	if len(probed) != n {
		t.Errorf("a host is probed once, probed %v", probed)
	}
}

func TestDetectOverride(t *testing.T) {
	defer StubProbeForTest(func(string) bool { return false })()
	t.Setenv("WT_FORGE", "gitea")
	if r := Detect("https://x.example/o/r"); r.Kind != KindGitea {
		t.Errorf("WT_FORGE=gitea: %+v", r)
	}
	t.Setenv("WT_FORGE", "none")
	if r := Detect("https://github.com/o/r"); r.Kind != KindNone || r.OwnRepo() != "" {
		t.Errorf("WT_FORGE=none: %+v", r)
	}
}

func fakeGitea(t *testing.T, calls *atomic.Int32) Remote {
	t.Helper()
	pr := func(n int, state string, merged bool, head, base, headRepo string) string {
		hr := "null"
		if headRepo != "" {
			hr = fmt.Sprintf(`{"full_name":%q}`, headRepo)
		}
		// As Gitea answers for a PR that is no longer open here: the head
		// branch is deleted, so ref is the PR's own ref and only label names it.
		ref := head
		if state != "open" {
			ref = fmt.Sprintf("refs/pull/%d/head", n)
		}
		return fmt.Sprintf(`{"number":%d,"state":%q,"merged":%v,"merge_commit_sha":"%s","head":{"label":%q,"ref":%q,"sha":"h%d","repo":%s},"base":{"ref":%q,"repo":{"full_name":"o/r"}}}`,
			n, state, merged, map[bool]string{true: "mc"}[merged], head, ref, n, hr, base)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		if req.URL.Path != "/api/v1/repos/o/r/pulls" {
			http.NotFound(w, req)
			return
		}
		var body string
		switch req.URL.Query().Get("state") {
		case "open":
			body = "[" + pr(3, "open", false, "feat", "main", "o/r") + "," + pr(4, "open", false, "fork-br", "main", "someone/r") + "]"
		default:
			body = "[" + pr(2, "closed", true, "feat", "main", "o/r") + "," + pr(1, "closed", false, "gone", "main", "") + "]"
		}
		if req.URL.Query().Get("page") != "1" {
			body = "[]"
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(UseClientForTest(srv.Client()))
	return Remote{Kind: KindGitea, Owner: "o", Repo: "r", APIRoot: srv.URL + "/api/v1"}
}

func TestPRsByHead(t *testing.T) {
	var calls atomic.Int32
	r := fakeGitea(t, &calls)
	out, err := PRsByHead(r, "feat")
	if err != nil {
		t.Fatal(err)
	}
	var rows []ghRow
	if err := json.Unmarshal(out, &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Number != 3 || rows[0].State != "OPEN" || rows[1].State != "MERGED" ||
		rows[1].HeadRefName != "feat" || rows[1].MergeCommit == nil || rows[1].MergeCommit.Oid != "mc" || rows[1].HeadRefOid != "h2" || rows[0].IsCrossRepository {
		t.Errorf("rows = %+v", rows)
	}
	out, _ = PRsByHead(r, "gone")
	rows = nil
	_ = json.Unmarshal(out, &rows)
	if len(rows) != 1 || rows[0].State != "CLOSED" || !rows[0].IsCrossRepository || rows[0].HeadRepository != nil {
		t.Errorf("deleted-fork row = %+v", rows)
	}
	if out, _ := PRsByHead(r, "nothing"); string(out) != "[]" {
		t.Errorf("no PR must be an empty list, got %s", out)
	}
	if got := calls.Load(); got > 4 {
		t.Errorf("listing is cached across branches, made %d requests", got)
	}
	before := calls.Load()
	Flush()
	if _, err := PRsByHead(r, "feat"); err != nil {
		t.Fatal(err)
	}
	if calls.Load() == before {
		t.Error("after Flush the server must be asked again")
	}
}

func TestPRsByBase(t *testing.T) {
	var calls atomic.Int32
	r := fakeGitea(t, &calls)
	out, err := PRsByBase(r, "main")
	if err != nil {
		t.Fatal(err)
	}
	var rows []ghRow
	_ = json.Unmarshal(out, &rows)
	if len(rows) != 2 || rows[1].HeadRefName != "fork-br" || !rows[1].IsCrossRepository {
		t.Errorf("rows = %+v", rows)
	}
}

func TestServerErrorIsAnError(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) }))
	defer srv.Close()
	defer UseClientForTest(srv.Client())()
	_, err := PRsByHead(Remote{Kind: KindGitea, Owner: "o", Repo: "r2", APIRoot: srv.URL + "/api/v1"}, "x")
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("err = %v", err)
	}
}

func TestGiteaURLOverride(t *testing.T) {
	defer StubProbeForTest(func(root string) bool { return root == "http://gitea.lan:3000/api/v1" })()
	t.Setenv("WT_GITEA_URL", "http://gitea.lan:3000/")
	if r := Detect("git@gitea.lan:o/r.git"); r.Kind != KindGitea || r.APIRoot != "http://gitea.lan:3000/api/v1" {
		t.Errorf("%+v", r)
	}
}

// TestGiteaURLSpeaksForItsHostOnly tests that WT_GITEA_URL does not redirect
// another host's origin to that server. Why: its PRs are not that
// repository's, and the lookup decides what is safe to delete.
func TestGiteaURLSpeaksForItsHostOnly(t *testing.T) {
	defer StubProbeForTest(func(root string) bool { return root == "https://gitea.lan/api/v1" })()
	t.Setenv("WT_GITEA_URL", "gitea.lan")
	if r := Detect("git@gitea.lan:o/r.git"); r.Kind != KindGitea || r.APIRoot != "https://gitea.lan/api/v1" {
		t.Errorf("same host: %+v", r)
	}
	if r := Detect("https://other.example/o/r"); r.Kind != KindNone {
		t.Errorf("another host: %+v", r)
	}
}

// TestTokenGoesOnlyToTheNamedServer tests that with WT_GITEA_URL set the token
// is withheld from any other host. Why: an origin URL comes from the cloned
// repository, and a host that merely answers as Gitea must not be handed it.
func TestTokenGoesOnlyToTheNamedServer(t *testing.T) {
	t.Setenv("WT_GITEA_TOKEN", "secret")
	t.Setenv("WT_GITEA_URL", "https://gitea.lan")
	if credentialFor(Remote{APIRoot: "https://gitea.lan/api/v1"}) == nil {
		t.Error("the named server gets the token")
	}
	if credentialFor(Remote{APIRoot: "https://other.example/api/v1"}) != nil {
		t.Error("another host must not get the token")
	}
}

// TestProbeFailsClosed tests that only a clear "no" from a host rules Gitea
// out. Why: "not applicable" drops the open-PR protections, so a server that is
// down, erroring or asking for a sign-in must lead to a lookup that reads as
// unknown instead.
func TestProbeFailsClosed(t *testing.T) {
	for name, c := range map[string]struct {
		status int
		body   string
		want   bool
	}{
		"gitea":        {200, `{"version":"1.22.0"}`, true},
		"sign-in wall": {403, "", true},
		"unauthorized": {401, "", true},
		"rate limited": {429, "", true},
		"bad gateway":  {502, "", true},
		"not found":    {404, "", false},
		"a web page":   {200, "<html></html>", false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(c.status)
			fmt.Fprint(w, c.body)
		}))
		if got := mayBeGitea(srv.Client(), srv.URL+"/api/v1"); got != c.want {
			t.Errorf("%s: mayBeGitea = %v, want %v", name, got, c.want)
		}
		srv.Close()
	}
	srv := httptest.NewServer(http.NotFoundHandler())
	client, root := srv.Client(), srv.URL+"/api/v1"
	srv.Close()
	if !mayBeGitea(client, root) {
		t.Error("no answer at all must not rule Gitea out")
	}
}

// TestTokenNeedsANamedServer tests that with WT_GITEA_URL unset the token is
// sent nowhere. Why: any cloned repository picks the origin host.
func TestTokenNeedsANamedServer(t *testing.T) {
	t.Setenv("WT_GITEA_TOKEN", "secret")
	t.Setenv("WT_GITEA_URL", "")
	if credentialFor(Remote{APIRoot: "https://gitea.lan/api/v1"}) != nil {
		t.Error("an unnamed host must not get the token")
	}
}
