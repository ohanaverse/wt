package modelserver

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/wt/internal/modelapi"
	"github.com/ohanaverse/wt/internal/modelclient"
	"github.com/ohanaverse/wt/internal/tokenfile"
)

// pingServer is a server over p with a local-only token and a full one, its
// local key already checked against *keyErr.
func pingServer(t *testing.T, p *fakeProxy, keyErr *error, mut func(*Options, *Deps)) (*Server, *httptest.Server) {
	t.Helper()
	d := (&fakeLife{snap: localSnap()}).deps(localAliasCfg())
	d.Deployments, d.GroupAliases, d.ProxyConfig = p.deployments, p.groupAliases, p.config
	o := Options{
		Listen: "127.0.0.1:0", IdleGrace: time.Hour, UpstreamKey: "upstream-key",
		// Never dialled: every read of the proxy is p's.
		Upstream: &url.URL{Scheme: "http", Host: "127.0.0.1:4000"}, ErrorLog: log.New(&syncBuffer{}, "", 0),
		Tokens: tokenfile.StaticSource(tokenfile.NewStaticStore(
			tokenfile.Entry{Name: "vm", Token: "local-tok", LocalOnly: true},
			tokenfile.Entry{Name: "laptop", Token: "full-tok"},
		)),
		LocalKey: func(context.Context) (string, error) { return "local-key", *keyErr },
	}
	if mut != nil {
		mut(&o, &d)
	}
	s, err := NewServer(o, d)
	if err != nil {
		t.Fatal(err)
	}
	s.checkLocalKey(t.Context())
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return s, ts
}

func pingAs(t *testing.T, ts *httptest.Server, token string) (modelapi.Ping, string) {
	t.Helper()
	st, b := callAuth(t, ts, "GET", "/control/v1/ping", "", "Bearer "+token)
	var p modelapi.Ping
	if err := json.Unmarshal(b, &p); err != nil || st != 200 {
		t.Fatalf("ping = %d %s (%v)", st, b, err)
	}
	return p, string(b)
}

// TestPingReportsLocalProtections pins that the ping lists a protection of a
// local-only token only while it is in force: a caller (the private VM) refuses
// to run unless all four are listed, so a wrong name lets a prompt leave.
func TestPingReportsLocalProtections(t *testing.T) {
	const store, search, loopback, quiet = "no_prompt_storage", "no_web_search", "loopback_backends_only", "no_callbacks"
	all := []string{store, search, loopback, quiet}
	boom := errors.New("secret-reason")
	for name, c := range map[string]struct {
		proxy  func(*fakeProxy)
		keyErr error
		mut    func(*Options, *Deps)
		want   []string
	}{
		"all in force":            {want: all},
		"the key check fails":     {keyErr: boom, want: []string{search, loopback, quiet}},
		"config.yaml or callback": {proxy: func(p *fakeProxy) { p.confErr = boom }, want: []string{store, search, loopback}},
		"running proxy callback":  {proxy: func(p *fakeProxy) { p.aliasErr = boom }, want: []string{store, search, loopback}},
		"deployments unreadable":  {proxy: func(p *fakeProxy) { p.depsErr = boom }, want: []string{store, search, loopback}},
		"wildcard route":          {proxy: func(p *fakeProxy) { p.deps = append(p.deps, cloudDeployment("openrouter/*")) }, want: []string{store, search, loopback}},
		"a proxy on another host": {mut: func(o *Options, d *Deps) {
			o.Upstream = &url.URL{Scheme: "http", Host: "192.168.1.5:4000"}
			d.ProxyConfig = onHostConfig(o.Upstream, func() error { return nil })
		}, want: []string{store, search}},
		"no local key check": {mut: func(o *Options, _ *Deps) { o.LocalKey = nil }},
		"no proxy reads":     {mut: func(_ *Options, d *Deps) { d.Deployments = nil }},
		"no router read":     {mut: func(_ *Options, d *Deps) { d.GroupAliases = nil }},
		"no config check":    {mut: func(_ *Options, d *Deps) { d.ProxyConfig = nil }},
	} {
		t.Run(name, func(t *testing.T) {
			p := localProxy()
			if c.proxy != nil {
				p.set(c.proxy)
			}
			_, ts := pingServer(t, p, &c.keyErr, c.mut)
			got, raw := pingAs(t, ts, "local-tok")
			if !slices.Equal(got.LocalProtections, c.want) {
				t.Errorf("local_protections = %v, want %v", got.LocalProtections, c.want)
			}
			if c.want == nil && strings.Contains(raw, "local_protections") {
				t.Errorf("ping %s carries the key", raw)
			}
			if strings.Contains(raw, "secret-reason") || strings.Contains(raw, "local-key") {
				t.Errorf("ping %s carries a reason or the key", raw)
			}
		})
	}
}

// TestPingOfAFullTokenListsNoProtections pins that a token the protections do
// not apply to is told of none, and that its ping asks LiteLLM nothing.
func TestPingOfAFullTokenListsNoProtections(t *testing.T) {
	p, keyErr := localProxy(), error(nil)
	_, ts := pingServer(t, p, &keyErr, nil)
	if got, raw := pingAs(t, ts, "full-tok"); got.LocalProtections != nil || strings.Contains(raw, "local_protections") {
		t.Errorf("ping = %s", raw)
	}
	if n := p.readCount(); n != 0 {
		t.Errorf("%d reads of the proxy", n)
	}
}

// TestPingSharesTheRead pins that pings reuse the read local-only requests are
// checked by, and that a check that starts to fail takes the name away.
func TestPingSharesTheRead(t *testing.T) {
	p, keyErr := localProxy(), error(nil)
	s, ts := pingServer(t, p, &keyErr, nil)
	for range 5 {
		pingAs(t, ts, "local-tok")
	}
	if n := p.readCount(); n != 1 {
		t.Errorf("%d reads of the proxy for 5 pings, want 1", n)
	}
	p.set(func(p *fakeProxy) { p.confErr = errors.New("a callback") })
	s.dropLocalCache()
	if got, _ := pingAs(t, ts, "local-tok"); slices.Contains(got.LocalProtections, "no_callbacks") {
		t.Errorf("local_protections = %v", got.LocalProtections)
	}
}

// TestPingDoesNotWaitForASlowCheck pins that a check that does not answer
// leaves no_callbacks out instead of holding the ping, also while a job runs
// and the read is the ping's own, and also when the check ignores its context.
func TestPingDoesNotWaitForASlowCheck(t *testing.T) {
	for name, jobs := range map[string]int{"shared read": 0, "a job running": 1} {
		t.Run(name, func(t *testing.T) {
			p, keyErr := localProxy(), error(nil)
			release := make(chan struct{})
			s, ts := pingServer(t, p, &keyErr, func(_ *Options, d *Deps) {
				d.ProxyConfig = func() error { <-release; return nil }
			})
			defer close(release)
			s.pingCheckWait = 20 * time.Millisecond
			s.local.countJobs(jobs)
			got, _ := pingAs(t, ts, "local-tok")
			if want := []string{"no_prompt_storage", "no_web_search", "loopback_backends_only"}; !slices.Equal(got.LocalProtections, want) {
				t.Errorf("local_protections = %v, want %v", got.LocalProtections, want)
			}
		})
	}
}

// TestPingAsksForTheKeyAfterTheProxy pins that a key that stops passing while
// the ping waits for the proxy is not reported.
func TestPingAsksForTheKeyAfterTheProxy(t *testing.T) {
	p, keyErr := localProxy(), error(nil)
	p.gate, p.started = make(chan struct{}), make(chan struct{}, 1)
	s, ts := pingServer(t, p, &keyErr, nil)
	s.pingCheckWait = time.Minute
	answered := make(chan []byte, 1)
	go func() {
		_, b := callAuth(t, ts, "GET", "/control/v1/ping", "", "Bearer local-tok")
		answered <- b
	}()
	<-p.started
	keyErr = errors.New("the key was deleted")
	s.checkLocalKey(t.Context())
	close(p.gate)
	var got modelapi.Ping
	if err := json.Unmarshal(<-answered, &got); err != nil {
		t.Fatal(err)
	}
	if want := []string{"no_web_search", "loopback_backends_only", "no_callbacks"}; !slices.Equal(got.LocalProtections, want) {
		t.Errorf("local_protections = %v, want %v", got.LocalProtections, want)
	}
}

// TestPingCheckWaitLeavesRoomForAProfileFetch pins the ping's wait against the
// shortest budget a client gives a call that pings first: the profile fetch,
// which has the ping and the request itself to fit in.
func TestPingCheckWaitLeavesRoomForAProfileFetch(t *testing.T) {
	if pingCheckWait > modelclient.ProfileFetchTimeout/2 {
		t.Errorf("pingCheckWait = %s, over half of the %s a profile fetch has", pingCheckWait, modelclient.ProfileFetchTimeout)
	}
}
