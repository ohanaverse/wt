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
		return fmt.Sprintf(`{"number":%d,"state":%q,"merged":%v,"merge_commit_sha":"%s","head":{"ref":%q,"sha":"h%d","repo":%s},"base":{"ref":%q,"repo":{"full_name":"o/r"}}}`,
			n, state, merged, map[bool]string{true: "mc"}[merged], head, n, hr, base)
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
		rows[1].MergeCommit == nil || rows[1].MergeCommit.Oid != "mc" || rows[1].HeadRefOid != "h2" || rows[0].IsCrossRepository {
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
