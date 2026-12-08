package selfupdate

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// client is an Env double for RunClient: it records every Fetch, Run and temp
// write and answers from fixed values.
type client struct {
	fake
	fetched []string
	body    string
	fetchEr error
	commit  string
	getenv  map[string]string
	temp    []byte
	removed bool
}

func (c *client) env() Env {
	e := c.fake.env()
	e.Fetch = func(_ context.Context, u string) ([]byte, error) {
		c.fetched = append(c.fetched, u)
		return []byte(c.body), c.fetchEr
	}
	e.WriteTemp = func(d []byte) (string, func(), error) {
		c.temp = d
		return "/tmp/inst.sh", func() { c.removed = true }, nil
	}
	e.Getenv = func(k string) string { return c.getenv[k] }
	e.Commit = func() string { return c.commit }
	e.ExecDir = func() string { return "" }
	return e
}

const (
	shaA = "aaaaaaaaaaaa1111111111111111111111111111"
	shaB = "bbbbbbbbbbbb2222222222222222222222222222"
)

// TestClientCheckCompares proves --check says "Up to date" for an equal
// 12-char prefix and "Update available: installed X -> Y" otherwise, both exit
// 0, with one head fetch from the API URL and nothing run. Why: a script reads
// the line, and a check must change nothing.
func TestClientCheckCompares(t *testing.T) {
	c := &client{commit: shaA, body: shaA + "\n"}
	code, err := RunClient(context.Background(), "main", true, false, c.env())
	if code != 0 || err != nil || !strings.Contains(c.out.String(), "Up to date") {
		t.Fatalf("equal: %d %v %q", code, err, c.out.String())
	}
	if len(c.fetched) != 1 || c.fetched[0] != "https://api.github.com/repos/ohanaverse/local-ai-setup/commits/main" || len(c.calls) != 0 {
		t.Errorf("fetched %q calls %q", c.fetched, c.calls)
	}
	c = &client{commit: shaA, body: shaB}
	code, err = RunClient(context.Background(), "main", true, false, c.env())
	if code != 0 || err != nil || !strings.Contains(c.out.String(), "Update available: installed aaaaaaaaaaaa → bbbbbbbbbbbb") {
		t.Errorf("different: %d %v %q", code, err, c.out.String())
	}
}

// TestClientCheckCouldNot proves an unreachable head, a malformed answer and
// an unstamped build are each "could not check", exit 1. Why: a rate limit or
// a build without a commit must not read as "up to date".
func TestClientCheckCouldNot(t *testing.T) {
	cases := map[string]*client{
		"unreachable": {commit: shaA, fetchEr: errors.New("HTTP 403 (rate limited or refused)")},
		"malformed":   {commit: shaA, body: "<html>nope</html>"},
		"unknown":     {commit: "", body: shaB},
	}
	for name, c := range cases {
		code, err := RunClient(context.Background(), "main", true, false, c.env())
		if code != 1 || err == nil || !strings.HasPrefix(err.Error(), "could not check: ") {
			t.Errorf("%s: %d %v", name, code, err)
		}
	}
	c := cases["unknown"]
	_, err := RunClient(context.Background(), "main", true, false, c.env())
	if !strings.Contains(err.Error(), "does not record its commit") || len(c.fetched) != 0 {
		t.Errorf("unknown: %v fetched %q", err, c.fetched)
	}
}

// TestClientRejectsBadRefs proves refs that could escape a URL or an option
// are exit 1 with no Fetch, in check and update mode. Why: the ref goes into a
// URL and an environment variable.
func TestClientRejectsBadRefs(t *testing.T) {
	for _, ref := range []string{"../x", "-rf", "a b", "  ", "", "/abs", "a;b", "x?y"} {
		for _, check := range []bool{true, false} {
			c := &client{commit: shaA, body: shaB}
			c.yes = true
			code, err := RunClient(context.Background(), ref, check, true, c.env())
			if code != 1 || err == nil || len(c.fetched) != 0 || len(c.calls) != 0 {
				t.Errorf("ref %q check %v: %d %v fetched %q", ref, check, code, err, c.fetched)
			}
		}
	}
	for _, ref := range []string{"HEAD", "main", "v1.2.3", "feat/x-y_z", " main "} {
		if code, _ := RunClient(context.Background(), ref, true, false, (&client{commit: shaA, body: shaA}).env()); code != 0 {
			t.Errorf("ref %q rejected", ref)
		}
	}
}

// TestClientUpdateDownloadsAsksThenRuns proves an update fetches the script,
// asks naming its URL and size, then runs bash on the saved copy with
// LOCAL_AI_REF set, and removes the copy. Why: the person approves what will
// run, and the ref must reach install.sh.
func TestClientUpdateDownloadsAsksThenRuns(t *testing.T) {
	c := &client{body: "#!/bin/bash\necho hi\n"}
	c.tty, c.answer = true, true
	code, err := RunClient(context.Background(), "v1.0", false, false, c.env())
	if code != 0 || err != nil {
		t.Fatalf("%d %v", code, err)
	}
	url := "https://raw.githubusercontent.com/ohanaverse/local-ai-setup/v1.0/install.sh"
	if len(c.fetched) != 1 || c.fetched[0] != url {
		t.Errorf("fetched %q", c.fetched)
	}
	if len(c.asked) != 1 || !strings.Contains(c.asked[0], url) || !strings.Contains(c.asked[0], "20 bytes") {
		t.Errorf("asked %q", c.asked)
	}
	if len(c.calls) != 1 || c.calls[0] != "env LOCAL_AI_REF=v1.0 bash /tmp/inst.sh" {
		t.Errorf("calls %q", c.calls)
	}
	if string(c.temp) != c.body || !c.removed {
		t.Errorf("temp %q removed %v", c.temp, c.removed)
	}
}

// TestClientUpdateYesSkipsTheQuestion proves --yes runs without asking and
// LOCAL_AI_INSTALL_URL replaces the URL. Why: unattended updates, tests and mirrors.
func TestClientUpdateYesSkipsTheQuestion(t *testing.T) {
	c := &client{body: "x", getenv: map[string]string{"LOCAL_AI_INSTALL_URL": "file:///m/install.sh"}}
	code, err := RunClient(context.Background(), "HEAD", false, true, c.env())
	if code != 0 || err != nil || len(c.asked) != 0 || len(c.calls) != 1 || c.fetched[0] != "file:///m/install.sh" {
		t.Errorf("%d %v asked %q calls %q fetched %q", code, err, c.asked, c.calls, c.fetched)
	}
}

// TestClientNoApprovalMakesNoNetworkCall proves no terminal and no --yes is
// exit 3 with zero Fetch and Run calls, and a "no" answer runs nothing. Why:
// nothing is downloaded-and-run without a decision.
func TestClientNoApprovalMakesNoNetworkCall(t *testing.T) {
	c := &client{body: "x"}
	code, err := RunClient(context.Background(), "HEAD", false, false, c.env())
	if code != 3 || !errors.Is(err, ErrApprovalMissing) || len(c.fetched) != 0 || len(c.calls) != 0 {
		t.Errorf("%d %v fetched %q calls %q", code, err, c.fetched, c.calls)
	}
	c = &client{body: "x"}
	c.tty = true
	code, err = RunClient(context.Background(), "HEAD", false, false, c.env())
	if code != 3 || !errors.Is(err, ErrDeclined) || len(c.calls) != 0 {
		t.Errorf("declined: %d %v calls %q", code, err, c.calls)
	}
}

// TestClientScriptFailureIsExit2 proves a non-zero installer is exit 2 saying
// it may be partly updated, and a failed download is exit 1 running nothing.
// Why: the caller must tell "failed halfway" from "never began".
func TestClientScriptFailureIsExit2(t *testing.T) {
	c := &client{body: "x"}
	c.exit = 5
	code, err := RunClient(context.Background(), "HEAD", false, true, c.env())
	if code != 2 || err == nil || !strings.Contains(err.Error(), "partly updated") {
		t.Errorf("%d %v", code, err)
	}
	c = &client{fetchEr: errors.New("offline")}
	code, err = RunClient(context.Background(), "HEAD", false, true, c.env())
	if code != 1 || err == nil || len(c.calls) != 0 {
		t.Errorf("download: %d %v calls %q", code, err, c.calls)
	}
}

// TestClientPrefixIsInferredFromTheRunningWt proves the installer gets
// LOCAL_AI_PREFIX set to the directory of the running wt, an explicit
// LOCAL_AI_PREFIX wins untouched, and an unresolvable executable adds nothing.
// Why: a client installed with --prefix must be updated in place, not into the
// default directory while the wt on PATH stays old.
func TestClientPrefixIsInferredFromTheRunningWt(t *testing.T) {
	run := func(dir string, getenv map[string]string) string {
		c := &client{body: "x", getenv: getenv}
		e := c.env()
		e.ExecDir = func() string { return dir }
		if code, err := RunClient(context.Background(), "main", false, true, e); code != 0 || err != nil {
			t.Fatalf("%d %v", code, err)
		}
		return c.calls[0]
	}
	if got := run("/opt/wt/bin", nil); got != "env LOCAL_AI_REF=main LOCAL_AI_PREFIX=/opt/wt/bin bash /tmp/inst.sh" {
		t.Errorf("inferred: %q", got)
	}
	if got := run("/opt/wt/bin", map[string]string{"LOCAL_AI_PREFIX": "/mine"}); strings.Contains(got, "LOCAL_AI_PREFIX") {
		t.Errorf("explicit prefix overridden: %q", got)
	}
	if got := run("", nil); strings.Contains(got, "LOCAL_AI_PREFIX") {
		t.Errorf("unresolvable: %q", got)
	}
}

// TestClientNeverPrintsURLCredentials proves a LOCAL_AI_INSTALL_URL or
// LOCAL_AI_HEAD_URL carrying a secret — a password, a username-only token, a
// query token or a fragment — never reaches the question, the Downloaded line,
// a check or update error (a transport error that quotes the URL included) or
// the malformed-head error, while the host still shows. Why: a mirror URL may
// carry a token, and url.Redacted hides only a password.
func TestClientNeverPrintsURLCredentials(t *testing.T) {
	const secret = "TOPSECRET"
	cases := map[string]struct{ install, head string }{
		"password": {
			"https://user:" + secret + "@mirror.example/install.sh",
			"https://user:" + secret + "@mirror.example/head",
		},
		"username token": {
			"https://" + secret + "@mirror.example/install.sh",
			"https://" + secret + "@mirror.example/head",
		},
		"query token": {
			"https://mirror.example/install.sh?token=" + secret + "&x=1",
			"https://mirror.example/head?access_token=" + secret,
		},
		"fragment": {
			"https://mirror.example/install.sh#" + secret,
			"https://mirror.example/head#" + secret,
		},
	}
	for name, tc := range cases {
		env := map[string]string{"LOCAL_AI_INSTALL_URL": tc.install, "LOCAL_AI_HEAD_URL": tc.head}
		c := &client{body: "x", getenv: env}
		c.tty, c.answer = true, true
		if code, err := RunClient(context.Background(), "main", false, false, c.env()); code != 0 || err != nil {
			t.Fatalf("%s: %d %v", name, code, err)
		}
		all := c.out.String() + strings.Join(c.asked, "\n")
		if strings.Contains(all, secret) || !strings.Contains(all, "mirror.example/install.sh") {
			t.Errorf("%s: output %q", name, all)
		}
		// A transport error that quotes the URL it failed on, as net/http's do.
		transport := &url.Error{Op: "Get", URL: tc.install + " " + tc.head,
			Err: errors.New("dial " + tc.install + " and " + tc.head + ": refused")}
		for _, fetchEr := range []error{errors.New("boom"), transport} {
			for _, check := range []bool{false, true} {
				c = &client{commit: shaA, fetchEr: fetchEr, getenv: env}
				_, err := RunClient(context.Background(), "main", check, true, c.env())
				if err == nil || strings.Contains(err.Error(), secret) || strings.Contains(c.out.String(), secret) {
					t.Errorf("%s: check %v: err %v out %q", name, check, err, c.out.String())
				}
			}
		}
		c = &client{commit: shaA, body: "<html>", getenv: env}
		if _, err := RunClient(context.Background(), "main", true, false, c.env()); err == nil || strings.Contains(err.Error(), secret) || !strings.Contains(err.Error(), "mirror.example") {
			t.Errorf("%s: malformed head: %v", name, err)
		}
	}
}

// TestRedactKeepsOnlySchemeHostAndPath proves redact drops all userinfo, the
// query and the fragment, and scrub removes every secret part of the URL from
// a transport error's text. Why: these two are the only way a LOCAL_AI_*_URL
// reaches the terminal.
func TestRedactKeepsOnlySchemeHostAndPath(t *testing.T) {
	for raw, want := range map[string]string{
		"https://u:p@h.example:8443/a/install.sh?t=1#f": "https://***@h.example:8443/a/install.sh",
		"https://tok@h.example/x":                       "https://***@h.example/x",
		"https://h.example/x?t=1":                       "https://h.example/x",
		"file:///m/install.sh":                          "file:///m/install.sh",
		"://bad":                                        "<unparseable URL>",
	} {
		if got := redact(raw); got != want {
			t.Errorf("redact(%q) = %q, want %q", raw, got, want)
		}
	}
	raw := "https://abc:PW1234@h.example/x?token=QS1234#FR1234"
	msg := scrub(errors.New("Get \""+raw+"\": PW1234 QS1234 FR1234 abc"), raw)
	for _, s := range []string{"PW1234", "QS1234", "FR1234", raw} {
		if strings.Contains(msg, s) {
			t.Errorf("scrub left %q in %q", s, msg)
		}
	}
}

// TestFetchRefusesAnHTTPSDowngradeRedirect proves the real fetch's redirect
// policy refuses a redirect from https to http, naming only the host. Why: a
// downgrade would let the installer be swapped on the wire.
func TestFetchRefusesAnHTTPSDowngradeRedirect(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("script")) }))
	defer plain.Close()
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL, http.StatusFound)
	}))
	defer secure.Close()
	hc := secure.Client()
	hc.CheckRedirect = noDowngrade
	_, err := fetchWith(hc, "")(context.Background(), secure.URL)
	if err == nil || !strings.Contains(err.Error(), "refusing a redirect from https to http") || strings.Contains(err.Error(), "script") {
		t.Errorf("err %v", err)
	}
}

// TestFetchSendsTheShaAcceptOnlyWhenAsked proves the Accept header is sent for
// the head lookup and not for the installer download. Why: the installer
// request should carry nothing GitHub-specific.
func TestFetchSendsTheShaAcceptOnlyWhenAsked(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Accept"))
		w.Write([]byte("ok"))
	}))
	defer srv.Close()
	if _, err := fetchWith(srv.Client(), shaAccept)(context.Background(), srv.URL); err != nil {
		t.Fatal(err)
	}
	if _, err := fetchWith(srv.Client(), "")(context.Background(), srv.URL); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != shaAccept || got[1] == shaAccept {
		t.Errorf("Accept headers %q", got)
	}
}
