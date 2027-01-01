package modelserver

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/lifecycle"
	"github.com/ohanaverse/wt/internal/litellm"
	"github.com/ohanaverse/wt/internal/localmodels"
	"github.com/ohanaverse/wt/internal/modelapi"
	"github.com/ohanaverse/wt/internal/tokenfile"
)

// fakeProxy is what LiteLLM lists, and how often it was asked.
type fakeProxy struct {
	mu       sync.Mutex
	confErr  error // what CheckProxyConfig says
	deps     []litellm.Deployment
	aliases  map[string]bool
	depsErr  error
	aliasErr error
	reads    int
	gate     chan struct{} // when set, a deployments read waits for it
	started  chan struct{} // when set, gets a value as each read starts
}

func (p *fakeProxy) deployments(ctx context.Context) ([]litellm.Deployment, error) {
	p.mu.Lock()
	p.reads++
	gate, started := p.gate, p.started
	p.mu.Unlock()
	if started != nil {
		started <- struct{}{}
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.deps, p.depsErr
}

func (p *fakeProxy) groupAliases(context.Context) (map[string]bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.aliases, p.aliasErr
}

func (p *fakeProxy) config() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.confErr
}

func (p *fakeProxy) set(f func(*fakeProxy)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f(p)
}

func (p *fakeProxy) readCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.reads
}

// deployment is a listed deployment of an omlx or mtplx model under name.
func deployment(name, model string) litellm.Deployment {
	provider, short, _ := strings.Cut(model, "/")
	base := map[string]string{"omlx": "http://localhost:8000/v1", "mtplx": "http://localhost:8003/v1"}[provider]
	return litellm.Deployment{ModelName: name, ID: "wt:" + name + "/" + model, Params: map[string]any{"model": "openai/" + short, "api_base": base}}
}

func cloudDeployment(name string) litellm.Deployment {
	return litellm.Deployment{ModelName: name, ID: "c:" + name, Params: map[string]any{"model": "openrouter/c"}}
}

// localProxy lists omlx/a and the two targets of alias/two.
func localProxy() *fakeProxy {
	return &fakeProxy{deps: []litellm.Deployment{
		deployment("omlx/a", "omlx/a"), deployment("alias/two", "omlx/a"), deployment("alias/two", "omlx/b"), cloudDeployment("openrouter/c"),
	}}
}

// policyServer is a server over localAliasCfg and p, with a clock to advance.
func policyServer(t *testing.T, p *fakeProxy, mut func(*Deps)) (*Server, *fakeClock) {
	t.Helper()
	clk := &fakeClock{t: testNow}
	d := (&fakeLife{snap: localSnap()}).deps(localAliasCfg())
	d.Now = clk.now
	d.Deployments, d.GroupAliases, d.ProxyConfig = p.deployments, p.groupAliases, p.config
	if mut != nil {
		mut(&d)
	}
	s, _ := newTestServerDeps(t, d, nil)
	return s, clk
}

func wantAllowed(t *testing.T, s *Server, id string, want bool) {
	t.Helper()
	if got, err := s.local.Allowed(context.Background(), id); err != nil || got != want {
		t.Errorf("Allowed(%q) = %v, %v; want %v", id, got, err, want)
	}
}

func wantPolicyError(t *testing.T, s *Server, id string) {
	t.Helper()
	if got, err := s.local.Allowed(context.Background(), id); err == nil || got {
		t.Errorf("Allowed(%q) = %v, %v; want an error", id, got, err)
	}
}

// TestLocalPolicyChecksDeployments pins that a name the registry calls local
// is still refused when LiteLLM would route it elsewhere: alias rows outlive a
// failed sync, so an all-local alias can have a stale cloud row.
func TestLocalPolicyChecksDeployments(t *testing.T) {
	p := localProxy()
	s, _ := policyServer(t, p, nil)
	wantAllowed(t, s, "omlx/a", true)
	wantAllowed(t, s, "alias/two", true)
	wantAllowed(t, s, "omlx/b", false) // local, with no deployment

	p.set(func(p *fakeProxy) { p.deps = append(slices.Clone(p.deps), cloudDeployment("alias/two")) })
	s.dropLocalCache()
	wantAllowed(t, s, "alias/two", false)
	wantAllowed(t, s, "omlx/a", true)

	// An ollama model the probe did not see has no known route, whatever is
	// listed: it may be a cloud model under a local name.
	q := litellm.Deployment{ModelName: "ollama/q", ID: "q", Params: map[string]any{"model": "ollama_chat/q", "api_base": "http://localhost:11434"}}
	p.set(func(p *fakeProxy) { p.deps = append(slices.Clone(p.deps), q) })
	gone, _ := policyServer(t, p, func(d *Deps) { d.Inventory = func(*config.Config) localmodels.Snapshot { return serverSnap() } })
	wantAllowed(t, gone, "ollama/q", false)
}

// TestLocalPolicyRefusesRemoteBase pins that a model whose provider is marked
// local but served from another host is refused, with the route LiteLLM lists
// matching the registry's.
func TestLocalPolicyRefusesRemoteBase(t *testing.T) {
	for base, want := range map[string]bool{"http://127.0.0.1:8000": true, "http://192.168.1.5:8000": false} {
		cfg := localAliasCfg()
		cfg.Providers[slices.IndexFunc(cfg.Providers, func(p config.Provider) bool { return p.ID == "omlx" })].Auth.BaseURL = base
		p := &fakeProxy{deps: []litellm.Deployment{{ModelName: "omlx/a", ID: "a", Params: map[string]any{"model": "openai/a", "api_base": base + "/v1"}}}}
		s, _ := policyServer(t, p, func(d *Deps) { d.Config = func() *config.Config { return cfg } })
		wantAllowed(t, s, "omlx/a", want)
	}
}

// TestLocalPolicyRefusesOtherBackends pins that only ollama and omlx, omlx's
// variants included, serve local-only requests, however local the route is.
func TestLocalPolicyRefusesOtherBackends(t *testing.T) {
	cfg := localAliasCfg()
	p := &fakeProxy{}
	want := map[string]bool{"omlx-6bit": true, "mtplx": false, "rec": false}
	for id := range want {
		base := "http://localhost:8123"
		if i := slices.IndexFunc(cfg.Providers, func(p config.Provider) bool { return p.ID == id }); i < 0 {
			cfg.Providers = append(cfg.Providers, config.Provider{ID: id, Location: config.LocationLocal})
		}
		i := slices.IndexFunc(cfg.Providers, func(p config.Provider) bool { return p.ID == id })
		cfg.Providers[i].Auth.BaseURL = base
		m := config.Model{ID: id + "/only", ProviderID: id, ModelName: "only", Location: config.LocationLocal}
		cfg.Models = append(cfg.Models, m)
		r, ok := litellm.LocalRouteFor(cfg, m)
		if !ok {
			t.Fatalf("%s has no local route, so the test proves nothing", id)
		}
		p.deps = append(p.deps, litellm.Deployment{ModelName: m.ID, ID: id, Params: map[string]any{"model": r.Model, "api_base": r.APIBase}})
	}
	s, _ := policyServer(t, p, func(d *Deps) { d.Config = func() *config.Config { return cfg } })
	for id, ok := range want {
		wantAllowed(t, s, id+"/only", ok)
	}
}

// TestLocalPolicyRefusesWithoutReading pins that a name not spelled as a local
// model or an alias costs no read of the proxy, whether or not it exists.
func TestLocalPolicyRefusesWithoutReading(t *testing.T) {
	p := localProxy()
	p.depsErr = errors.New("down")
	s, _ := policyServer(t, p, nil)
	for _, id := range []string{"openrouter/c", "openrouter/none", "ollama/big:cloud", "ollama/none:cloud", "omlx/a,openrouter/c", ""} {
		wantAllowed(t, s, id, false)
	}
	if n := p.readCount(); n != 0 {
		t.Errorf("the proxy was read %d times, want none", n)
	}
}

// TestLocalPolicyTimingHidesCloudNames pins that a registered cloud model or
// alias answers as an unknown name of the same spelling does: after the same
// read, with the same answer when LiteLLM is down. An answer at once for one of
// them would tell a restricted client which cloud models the host has.
func TestLocalPolicyTimingHidesCloudNames(t *testing.T) {
	for _, id := range []string{"ollama/kimi", "ollama/none", "alias/x", "alias/none"} {
		p := localProxy()
		p.gate, p.started = make(chan struct{}), make(chan struct{}, 1)
		p.depsErr = errors.New("down")
		cfg := localAliasCfg()
		cfg.Models = append(cfg.Models, config.Model{ID: "ollama/kimi", ProviderID: "ollama", ModelName: "kimi:cloud", Location: config.LocationLocal})
		s, _ := policyServer(t, p, func(d *Deps) { d.Config = func() *config.Config { return cfg } })
		done := make(chan struct{})
		go func() {
			defer close(done)
			wantAllowed(t, s, id, false)
		}()
		select {
		case <-p.started:
		case <-done:
			t.Errorf("%s was answered without the read", id)
		}
		close(p.gate)
		<-done
	}
}

// TestLocalPolicyCache pins that a read is reused for localTTL at most and
// dropped when a start, a stop or an auto-stop job ends: those jobs change
// routes, and a stale list could allow a route that is gone or replaced.
func TestLocalPolicyCache(t *testing.T) {
	p := localProxy()
	s, clk := policyServer(t, p, func(d *Deps) {
		snap := localSnap()
		snap.Entries[1].Running = true // omlx/b
		d.Inventory = func(*config.Config) localmodels.Snapshot { return snap }
	})
	if s.localTTL != 5*time.Second {
		t.Errorf("localTTL = %s, want 5s", s.localTTL)
	}
	reads := func(want int, when string) {
		t.Helper()
		wantAllowed(t, s, "omlx/a", true)
		if n := p.readCount(); n != want {
			t.Fatalf("%s: %d reads, want %d", when, n, want)
		}
	}
	reads(1, "first call")
	clk.advance(s.localTTL - time.Millisecond)
	reads(1, "within the TTL")
	clk.advance(time.Millisecond)
	reads(2, "at the TTL")

	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	want := 2
	for _, job := range []string{"start", "stop"} {
		st, b := call(t, ts, "POST", "/control/v1/"+job, `{"model":"omlx/a"}`)
		var ref modelapi.JobRef
		if err := json.Unmarshal(b, &ref); err != nil || st != http.StatusAccepted {
			t.Fatalf("%s = %d %s", job, st, b)
		}
		waitJob(t, s, ref.ID)
		want++
		reads(want, "after a "+job+" job")
	}

	if err := s.sessions.Register("s", []string{"omlx/b"}); err != nil {
		t.Fatal(err)
	}
	s.sessions.End("s")
	clk.advance(2 * s.o.IdleGrace)
	want++
	reads(want, "before the scan")
	s.stopper.Tick(context.Background())
	drain(t, s.jobs)
	want++
	reads(want, "after an auto-stop job")
}

// TestLocalPolicyDropDuringRead pins that a read already running when a job
// ends is not kept: it may have listed the routes as they were before.
func TestLocalPolicyDropDuringRead(t *testing.T) {
	p := localProxy()
	p.gate, p.started = make(chan struct{}), make(chan struct{}, 8)
	s, _ := policyServer(t, p, nil)
	done := make(chan error, 1)
	go func() {
		_, err := s.local.Allowed(context.Background(), "omlx/a")
		done <- err
	}()
	<-p.started
	s.dropLocalCache()
	close(p.gate)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	wantAllowed(t, s, "omlx/a", true)
	if n := p.readCount(); n != 2 {
		t.Errorf("%d reads, want 2: the read from before the drop was kept", n)
	}
}

// TestLocalPolicyErrorNotCached pins that a failed read refuses and is asked
// again on the next call, and that a client that goes away neither cancels the
// read other clients share nor leaves its cancellation as their answer.
func TestLocalPolicyErrorNotCached(t *testing.T) {
	p := localProxy()
	p.depsErr = errors.New("down")
	s, _ := policyServer(t, p, nil)
	wantPolicyError(t, s, "omlx/a")
	wantPolicyError(t, s, "omlx/a")
	if n := p.readCount(); n != 2 {
		t.Errorf("%d reads, want 2: a failure was cached", n)
	}
	p.set(func(p *fakeProxy) { p.depsErr = nil })
	wantAllowed(t, s, "omlx/a", true)

	s.dropLocalCache()
	p.set(func(p *fakeProxy) { p.gate, p.started = make(chan struct{}), make(chan struct{}, 8) })
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() {
		_, err := s.local.Allowed(ctx, "omlx/a")
		first <- err
	}()
	<-p.started
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Errorf("the cancelled call = %v, want context.Canceled", err)
	}
	close(p.gate)
	wantAllowed(t, s, "omlx/a", true)
	if n := p.readCount(); n != 4 {
		t.Errorf("%d reads, want 4: the shared read was cancelled with its first caller", n)
	}
}

// TestLocalPolicyReadPanics pins that a panic while reading refuses the
// request: the read runs outside the request's goroutine, where a panic would
// end the server.
func TestLocalPolicyReadPanics(t *testing.T) {
	s, _ := policyServer(t, localProxy(), func(d *Deps) {
		d.Deployments = func(context.Context) ([]litellm.Deployment, error) { panic("boom") }
	})
	wantPolicyError(t, s, "omlx/a")
}

// TestLocalPolicyNilDeployments pins that a server that cannot ask LiteLLM
// refuses: with nothing to check, a local name may be routed anywhere.
func TestLocalPolicyNilDeployments(t *testing.T) {
	for name, mut := range map[string]func(*Deps){
		"Deployments":  func(d *Deps) { d.Deployments = nil },
		"GroupAliases": func(d *Deps) { d.GroupAliases = nil },
		"ProxyConfig":  func(d *Deps) { d.ProxyConfig = nil },
	} {
		s, _ := policyServer(t, localProxy(), mut)
		wantPolicyError(t, s, "omlx/a")
		if ids, err := s.local.Models(context.Background()); err == nil {
			t.Errorf("nil %s: Models = %v, want an error", name, ids)
		}
	}
}

// TestLocalPolicyHiddenAlias pins that a local name LiteLLM renames through
// model_group_alias is refused: the rename comes before the deployments, and
// the deployment list leaves a hidden alias out.
func TestLocalPolicyHiddenAlias(t *testing.T) {
	p := localProxy()
	p.aliases = map[string]bool{"omlx/a": true, "other": true}
	s, _ := policyServer(t, p, nil)
	wantAllowed(t, s, "omlx/a", false)
	wantAllowed(t, s, "alias/two", true)
	if ids, err := s.local.Models(context.Background()); err != nil || !slices.Equal(ids, []string{"alias/two"}) {
		t.Errorf("Models = %v, %v; want alias/two without omlx/a", ids, err)
	}
	p.set(func(p *fakeProxy) { p.aliasErr = errors.New("down") })
	s.dropLocalCache()
	wantPolicyError(t, s, "omlx/a")
	wantPolicyError(t, s, "alias/two")
}

// TestLocalPolicyDuringAJob pins that nothing read before or during a start or
// stop job is used again while it runs: the job takes routes away before it
// ends, and a request for a route that is gone could go to a wildcard one.
func TestLocalPolicyDuringAJob(t *testing.T) {
	p := localProxy()
	gate, started := make(chan struct{}), make(chan struct{}, 2)
	s, _ := policyServer(t, p, func(d *Deps) {
		start := d.Start
		d.Start = func(ctx context.Context, c *config.Config, tg lifecycle.Target, o lifecycle.Options) error {
			started <- struct{}{}
			<-gate
			return start(ctx, c, tg, o)
		}
	})
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	reads := func(want int, when string) {
		t.Helper()
		wantAllowed(t, s, "omlx/a", true)
		if n := p.readCount(); n != want {
			t.Errorf("%s: %d reads, want %d", when, n, want)
		}
	}
	reads(1, "before the job")
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	st, b := call(t, ts, "POST", "/control/v1/start", `{"model":"omlx/b"}`)
	var ref modelapi.JobRef
	if err := json.Unmarshal(b, &ref); err != nil || st != http.StatusAccepted {
		t.Fatalf("start = %d %s", st, b)
	}
	<-started
	reads(2, "while the job runs")
	reads(3, "again while it runs")
	release()
	waitJob(t, s, ref.ID)
	reads(4, "after the job")
	reads(4, "within the TTL after the job")
}

// TestLocalPolicyWildcard pins that a wildcard deployment refuses every local
// name, since it takes the requests of any route that goes away, and that a
// group alias listed with its target's id does not count as one.
func TestLocalPolicyWildcard(t *testing.T) {
	for name, extra := range map[string][]litellm.Deployment{
		"as written": {{ModelName: "*", ID: "w", Params: map[string]any{"model": "openai/gpt-4o"}}},
		"expanded": {
			{ModelName: "gpt-6-luna", ID: "w", Params: map[string]any{"model": "openai/gpt-6-luna"}},
			{ModelName: "gpt-6-astra", ID: "w", Params: map[string]any{"model": "openai/gpt-6-astra"}},
		},
	} {
		p := localProxy()
		p.deps = append(p.deps, extra...)
		s, _ := policyServer(t, p, nil)
		wantPolicyError(t, s, "omlx/a")
		if ids, err := s.local.Models(context.Background()); err == nil {
			t.Errorf("%s: Models = %v, want an error", name, ids)
		}
	}
	p := localProxy()
	vis := deployment("vis", "omlx/a")
	vis.ID = p.deps[0].ID
	p.deps, p.aliases = append(p.deps, vis), map[string]bool{"vis": true}
	s, _ := policyServer(t, p, nil)
	wantAllowed(t, s, "omlx/a", true)
}

// TestLocalPolicyProxyConfig pins that a config.yaml that could rename models
// refuses every name.
func TestLocalPolicyProxyConfig(t *testing.T) {
	p := localProxy()
	p.confErr = errors.New("config.yaml sets litellm_settings.model_alias_map")
	s, _ := policyServer(t, p, nil)
	wantPolicyError(t, s, "omlx/a")
	p.set(func(p *fakeProxy) { p.confErr = nil })
	wantAllowed(t, s, "omlx/a", true)
}

// TestLocalPolicyModelsEndsWithItsRequest pins that a model list read stops
// with its client and that only a few run at once, so a client that keeps
// asking and leaving cannot pile reads up on LiteLLM.
func TestLocalPolicyModelsEndsWithItsRequest(t *testing.T) {
	p := localProxy()
	p.gate, p.started = make(chan struct{}), make(chan struct{}, 2*localReadSlots)
	s, _ := policyServer(t, p, nil)
	ctx, cancel := context.WithCancel(context.Background())
	errs := make(chan error, localReadSlots+2)
	for range localReadSlots + 2 {
		go func() {
			_, err := s.local.Models(ctx)
			errs <- err
		}()
	}
	for range localReadSlots {
		<-p.started
	}
	select {
	case <-p.started:
		t.Errorf("more than %d reads run at once", localReadSlots)
	case <-time.After(50 * time.Millisecond):
	}
	cancel() // the gate stays shut: only the cancellation can end the reads
	for range localReadSlots + 2 {
		if err := <-errs; !errors.Is(err, context.Canceled) {
			t.Errorf("Models = %v, want context.Canceled", err)
		}
	}
	close(p.gate)
	if _, err := s.local.Models(context.Background()); err != nil {
		t.Errorf("a slot was not given back: %v", err)
	}
}

// unlistedServer is a server whose ollama probe fails as status and down say,
// with registry rows and aliases over ollama, and routes for them in p.
func unlistedServer(t *testing.T, p *fakeProxy, down bool) (s *Server, setSnap func(localmodels.Snapshot)) {
	t.Helper()
	cfg := localAliasCfg()
	cfg.Models = append(cfg.Models,
		config.Model{ID: "ollama/marked", ProviderID: "ollama", ModelName: "marked", Location: config.LocationCloud},
		config.Model{ID: "ollama/kimi", ProviderID: "ollama", ModelName: "kimi:cloud", Location: config.LocationLocal})
	cfg.Aliases = append(cfg.Aliases,
		config.Alias{ID: "alias/o", Targets: []config.AliasTarget{{Model: "omlx/a"}, {Model: "ollama/q"}}},
		config.Alias{ID: "alias/mixed", Targets: []config.AliasTarget{{Model: "ollama/q"}, {Model: "ollama/marked"}}})
	snap := serverSnap() // what the other families hold
	q := entry("ollama", "q", false)
	q.Artifact, q.ArtifactKnown = "", false
	snap.Entries = append(snap.Entries, q)
	snap.Providers = map[string]localmodels.Status{"omlx": localmodels.StatusOK, "mtplx": localmodels.StatusPartial, "ollama": localmodels.StatusUnreachable}
	snap.Down = map[string]bool{"mtplx": true, "ollama": down}
	f := &fakeLife{snap: snap}
	s, _ = policyServer(t, p, func(d *Deps) {
		d.Config = func() *config.Config { return cfg }
		d.Inventory = f.deps(cfg).Inventory
	})
	return s, f.setSnap
}

func ollamaDeployment(name, model string) litellm.Deployment {
	return litellm.Deployment{ModelName: name, ID: "wt:" + name + "/" + model, Params: map[string]any{"model": "ollama_chat/" + model, "api_base": "http://localhost:11434"}}
}

// TestLocalPolicyUnlistedFamily pins the answers while ollama cannot say which
// models it has: a model of it "cannot be checked", not "unknown", and by its
// spelling alone, or the difference would tell a hidden cloud row from a name
// that does not exist. Other families' models are served as before, the host's
// log says why, and the next request reads again.
func TestLocalPolicyUnlistedFamily(t *testing.T) {
	for _, down := range []bool{false, true} {
		p := localProxy()
		p.deps = append(p.deps, ollamaDeployment("ollama/q", "q"), ollamaDeployment("ollama/new:latest", "new:latest"),
			ollamaDeployment("ollama/marked", "marked"), deployment("alias/o", "omlx/a"), ollamaDeployment("alias/o", "q"), ollamaDeployment("alias/mixed", "q"))
		s, setSnap := unlistedServer(t, p, down)
		var out syncBuffer
		s.o.ErrorLog = log.New(&out, "", 0)
		unsure := []string{"ollama/q", "ollama/new:latest", "ollama/none", "ollama/marked", "ollama/kimi", "alias/o"}
		for _, id := range unsure {
			wantPolicyError(t, s, id)
		}
		if got := out.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, "could not be listed for ollama,") || strings.Contains(got, "/") {
			t.Errorf("log = %q, want one line that names the family and no model", got)
		}
		for _, id := range []string{"alias/mixed", "alias/none", "ollama/none:cloud", "ollama/big:cloud", "openrouter/c", "omlx/none", "mtplx/none"} {
			wantAllowed(t, s, id, false)
		}
		wantAllowed(t, s, "omlx/a", true)
		wantAllowed(t, s, "alias/two", true)

		// With LiteLLM down too the names must still answer alike.
		p.set(func(p *fakeProxy) { p.depsErr = errors.New("down") })
		for _, id := range unsure {
			wantPolicyError(t, s, id)
		}
		wantAllowed(t, s, "alias/mixed", false)
		p.set(func(p *fakeProxy) { p.depsErr = nil })

		wantPolicyError(t, s, "ollama/q")
		setSnap(localSnap())
		wantAllowed(t, s, "ollama/q", true)
		wantAllowed(t, s, "ollama/new:latest", true)
		wantAllowed(t, s, "ollama/none", false)
	}
}

// TestLocalPolicyUnlistedFamilyKeepsReads pins that a read made while ollama
// cannot list its models still serves the other families for localTTL: ollama
// not running is a steady state on some hosts, and each read asks LiteLLM and
// every provider again. Only a request that such a read could not answer drops
// it, and a hidden row costs the reads that an unknown name does.
func TestLocalPolicyUnlistedFamilyKeepsReads(t *testing.T) {
	p := localProxy()
	p.deps = append(p.deps, ollamaDeployment("ollama/q", "q"))
	s, setSnap := unlistedServer(t, p, false)
	reads := func(want int, when string) {
		t.Helper()
		if n := p.readCount(); n != want {
			t.Fatalf("%s: %d reads, want %d", when, n, want)
		}
	}
	for range 20 {
		wantAllowed(t, s, "omlx/a", true)
		wantAllowed(t, s, "omlx/none", false)
		wantAllowed(t, s, "alias/none", false)
	}
	reads(1, "other families")
	for i, id := range []string{"ollama/q", "ollama/marked", "ollama/none"} {
		wantPolicyError(t, s, id)
		wantAllowed(t, s, "omlx/a", true)
		reads(i+2, "after "+id)
	}
	if ids, err := s.local.Models(context.Background()); err == nil {
		t.Errorf("Models = %v, want an error", ids)
	}
	reads(5, "the model list reads for itself")
	setSnap(localSnap())
	if _, err := s.local.Models(context.Background()); err != nil {
		t.Errorf("Models once ollama answers: %v", err)
	}
	wantPolicyError(t, s, "ollama/q") // from the kept read, which this drops
	wantAllowed(t, s, "ollama/q", true)
}

// TestLocalPolicyModelsUnlistedFamily pins the model list while ollama cannot
// say which models it has. A list that would silently lose a model the token
// may use is an error. One that loses nothing is served, and so is one without
// ollama's models when nothing listens on its port: they cannot be used then,
// and the other families' can. A route the token could never use must not
// decide, since the error would say that it exists.
func TestLocalPolicyModelsUnlistedFamily(t *testing.T) {
	base := []litellm.Deployment{deployment("omlx/a", "omlx/a")}
	for name, tc := range map[string]struct {
		deps []litellm.Deployment
		fail bool
	}{
		"no ollama route":           {nil, false},
		"a registry model":          {[]litellm.Deployment{ollamaDeployment("ollama/q", "q")}, true},
		"a discovered model":        {[]litellm.Deployment{ollamaDeployment("ollama/new:latest", "new:latest")}, true},
		"an alias":                  {[]litellm.Deployment{ollamaDeployment("alias/o", "q")}, true},
		"a hidden row":              {[]litellm.Deployment{ollamaDeployment("ollama/marked", "marked")}, false},
		"a hidden row's other name": {[]litellm.Deployment{ollamaDeployment("ollama/marked:latest", "marked:latest")}, false},
		"a mixed alias":             {[]litellm.Deployment{ollamaDeployment("alias/mixed", "q")}, false},
		"a foreign route":           {[]litellm.Deployment{cloudDeployment("ollama/any")}, false},
	} {
		for _, down := range []bool{false, true} {
			p := &fakeProxy{deps: slices.Concat(base, tc.deps)}
			s, _ := unlistedServer(t, p, down)
			ids, err := s.local.Models(context.Background())
			if want := tc.fail && !down; (err != nil) != want || (!want && !slices.Equal(ids, []string{"omlx/a"})) {
				t.Errorf("%s, down %v: Models = %v, %v; want an error %v, else omlx/a", name, down, ids, err, want)
			}
		}
	}
}

// TestLocalPolicyLogsRefusals pins that the host's log says why local-only
// requests are refused, at most once a minute, and stays quiet about unknown
// models and clients that left: the client itself gets a fixed message.
func TestLocalPolicyLogsRefusals(t *testing.T) {
	p := localProxy()
	p.depsErr = errors.New("the proxy is down")
	s, clk := policyServer(t, p, nil)
	var out syncBuffer
	s.o.ErrorLog = log.New(&out, "", 0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = s.local.Allowed(ctx, "omlx/a")
	_, _ = s.local.Models(ctx)
	wantAllowed(t, s, "omlx/none", false)
	if out.String() != "" {
		t.Errorf("logged %q for requests that got no 503", out.String())
	}
	wantPolicyError(t, s, "omlx/a")
	wantPolicyError(t, s, "omlx/a")
	_, _ = s.local.Models(context.Background())
	const line = "local-only requests are refused: the proxy is down\n"
	if out.String() != line {
		t.Errorf("log = %q, want %q once", out.String(), line)
	}
	clk.advance(time.Minute)
	wantPolicyError(t, s, "omlx/a")
	if out.String() != line+line {
		t.Errorf("log a minute later = %q, want the line again", out.String())
	}
}

// TestLocalPolicyModelsIsFresh pins that the model list asks LiteLLM every
// time: agents and wt read it to learn whether the proxy is up, so a cached
// list would report a dead proxy as serving.
func TestLocalPolicyModelsIsFresh(t *testing.T) {
	p := localProxy()
	p.deps = append(p.deps, deployment("omlx/found", "omlx/found"))
	s, _ := policyServer(t, p, nil)
	wantAllowed(t, s, "omlx/a", true)
	ids, err := s.local.Models(context.Background())
	if want := []string{"alias/two", "omlx/a", "omlx/found"}; err != nil || !slices.Equal(ids, want) {
		t.Fatalf("Models = %v, %v; want %v", ids, err, want)
	}
	if n := p.readCount(); n != 2 {
		t.Errorf("%d reads, want 2: Models used the cache", n)
	}
	p.set(func(p *fakeProxy) { p.depsErr = errors.New("down") })
	if ids, err := s.local.Models(context.Background()); err == nil {
		t.Errorf("Models with the proxy down = %v, want an error", ids)
	}
}

// policyProxy is an httptest LiteLLM with omlx/a and a chat endpoint; defaults
// is its default_litellm_params. It counts the chat requests, which a
// local-only token's carry the local key; the admin reads carry the main one.
func policyProxy(t *testing.T, defaults *string, status *int) (*url.URL, func() int) {
	t.Helper()
	var mu sync.Mutex
	chats := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		want := "Bearer upstream-key"
		if r.URL.Path == "/v1/chat/completions" {
			want = "Bearer local-key"
		}
		if r.Header.Get("Authorization") != want {
			t.Errorf("%s: Authorization = %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/model/info":
			_, _ = w.Write([]byte(`{"data":[{"model_name":"omlx/a","litellm_params":{"model":"openai/a","api_base":"http://localhost:8000/v1"},"model_info":{"id":"1"}}]}`))
		case "/router/settings":
			w.WriteHeader(*status)
			_, _ = w.Write([]byte(`{"current_values":{"model_group_alias":{},"default_litellm_params":` + *defaults + `},"source":{"default_litellm_params":"default"}}`))
		case "/health/readiness/details":
			_, _ = w.Write([]byte(`{"cache":null}`))
		case "/v2/guardrails/list":
			_, _ = w.Write([]byte(`{"guardrails":[]}`))
		case "/get/config/callbacks":
			_, _ = w.Write([]byte(`{"router_settings":{"model_group_alias":{}},"callbacks":[],"active_alerting_destinations":[],"alerts":[]}`))
		case "/v1/chat/completions":
			mu.Lock()
			chats++
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return u, func() int { mu.Lock(); defer mu.Unlock(); return chats }
}

// proxyReads is DefaultDeps' two reads of the proxy at u, over the fakes for
// everything else.
func proxyReads(u *url.URL) Deps {
	wired := DefaultDeps(serverCfg(), func() (*config.Config, error) { return serverCfg(), nil }, u, "upstream-key")
	d := (&fakeLife{snap: localSnap()}).deps(localAliasCfg())
	d.Deployments, d.GroupAliases = wired.Deployments, wired.GroupAliases
	d.ProxyConfig = func() error { return nil }
	return d
}

// TestLocalPolicyDefaultParams pins, through the real admin reads, that every
// name is refused while the proxy's default_litellm_params could redirect a
// call: LiteLLM applies them over a matching local deployment, and the
// deployment list does not show them. A failed read is an error too.
func TestLocalPolicyDefaultParams(t *testing.T) {
	defaults, status := `{"timeout":null,"max_retries":0,"metadata":{"caching_groups":null}}`, http.StatusOK
	u, _ := policyProxy(t, &defaults, &status)
	s, _ := newTestServerDeps(t, proxyReads(u), u)
	wantAllowed(t, s, "omlx/a", true)
	harmless := defaults
	for _, key := range []string{
		"model", "api_base", "base_url", "custom_llm_provider", "api_key", "litellm_credential_name", "extra_body",
		"extra_headers", "fallbacks", "context_window_fallbacks", "content_policy_fallbacks",
	} {
		defaults = `{"` + key + `":"x"}`
		s.dropLocalCache()
		wantPolicyError(t, s, "omlx/a")
	}
	defaults, status = harmless, http.StatusInternalServerError
	s.dropLocalCache()
	wantPolicyError(t, s, "omlx/a")
}

// TestLocalPolicyOnTheGateway pins that the server hands its policy to the
// gateway: a local-only token reaches a local model, gets "unknown model" for
// a cloud one and sees only local ids, and nothing else reaches LiteLLM.
func TestLocalPolicyOnTheGateway(t *testing.T) {
	defaults, status := `{}`, http.StatusOK
	u, chats := policyProxy(t, &defaults, &status)
	s, err := NewServer(Options{
		Listen: "127.0.0.1:0", IdleGrace: time.Hour, Upstream: u, UpstreamKey: "upstream-key",
		Tokens:   tokenfile.StaticSource(tokenfile.NewStaticStore(tokenfile.Entry{Name: "laptop", Token: "local-tok", LocalOnly: true})),
		LocalKey: func(context.Context) (string, error) { return "local-key", nil },
	}, proxyReads(u))
	if err != nil {
		t.Fatal(err)
	}
	s.checkLocalKey(t.Context())
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	body := func(model string) string {
		return `{"model":"` + model + `","messages":[{"role":"user","content":"hi"}]}`
	}
	if st, b := callAuth(t, ts, "POST", "/v1/chat/completions", body("omlx/a"), "Bearer local-tok"); st != 200 || chats() != 1 {
		t.Errorf("local model = %d %s (%d chats)", st, b, chats())
	}
	if st, b := callAuth(t, ts, "POST", "/v1/chat/completions", body("openrouter/c"), "Bearer local-tok"); st != 404 || chats() != 1 {
		t.Errorf("cloud model = %d %s (%d chats)", st, b, chats())
	}
	st, b := callAuth(t, ts, "GET", "/v1/models", "", "Bearer local-tok")
	var list struct{ Data []struct{ ID string } }
	if err := json.Unmarshal(b, &list); err != nil || st != 200 || len(list.Data) != 1 || list.Data[0].ID != "omlx/a" {
		t.Errorf("models = %d %s", st, b)
	}
}

// TestProxyConfigNeedsALoopbackUpstream pins that local-only requests are
// refused when the LiteLLM wt forwards to is not on this host, whatever its
// config says.
func TestProxyConfigNeedsALoopbackUpstream(t *testing.T) {
	quiet := func() error { return nil }
	for raw, ok := range map[string]bool{
		"http://localhost:4000": true, "http://127.0.0.1:4000/base": true, "https://[::1]:4000": true,
		"http://192.168.1.5:4000": false, "https://proxy.example.com": false, "http://u:p@localhost:4000": false,
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err := onHostConfig(u, quiet)(); (err == nil) != ok {
			t.Errorf("%s: err = %v, want ok %v", raw, err, ok)
		}
	}
	if onHostConfig(nil, quiet)() == nil {
		t.Error("no upstream is accepted")
	}
	u, _ := url.Parse("http://localhost:4000")
	if onHostConfig(u, func() error { return errors.New("config") })() == nil {
		t.Error("the config check's error is lost")
	}
	remote, _ := url.Parse("http://192.168.1.5:4000")
	d := DefaultDeps(serverCfg(), func() (*config.Config, error) { return serverCfg(), nil }, remote, "k")
	if err := d.ProxyConfig(); err == nil || !strings.Contains(err.Error(), "this host") {
		t.Errorf("DefaultDeps over a remote proxy: ProxyConfig = %v", err)
	}
}

// TestDefaultDepsWithoutAProxyPair pins that half a proxy pair leaves both
// reads nil, which refuses local-only requests instead of asking a server
// without its key.
func TestDefaultDepsWithoutAProxyPair(t *testing.T) {
	u, _ := url.Parse("http://127.0.0.1:4000")
	reload := func() (*config.Config, error) { return serverCfg(), nil }
	for name, d := range map[string]Deps{"no key": DefaultDeps(serverCfg(), reload, u, ""), "no url": DefaultDeps(serverCfg(), reload, nil, "k")} {
		if d.Deployments != nil || d.GroupAliases != nil {
			t.Errorf("%s: the proxy reads are set", name)
		}
	}
	if d := DefaultDeps(serverCfg(), reload, u, "k"); d.Deployments == nil || d.GroupAliases == nil || d.ProxyConfig == nil {
		t.Error("a whole pair left a proxy read nil")
	}
}

// TestDefaultProxyConfigChecksThePort pins that the default check refuses when
// the LaunchAgent it read is not for the port wt forwards to.
func TestDefaultProxyConfigChecksThePort(t *testing.T) {
	dir := t.TempDir()
	cfgPath, plist := filepath.Join(dir, "config.yaml"), filepath.Join(dir, "proxy.plist")
	write := func(path, body string) {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(cfgPath, "model_list: []\n")
	write(plist, "<plist><dict><key>ProgramArguments</key><array><string>/bin/litellm</string><string>--port</string><string>4000</string></array>"+
		"<key>EnvironmentVariables</key><dict><key>DATABASE_URL</key><string>postgresql://u@localhost/db</string></dict></dict></plist>")
	t.Setenv("WT_LITELLM_CONFIG", cfgPath)
	t.Setenv("WT_LITELLM_PLIST", plist)
	for _, name := range []string{"WT_LITELLM_RESTART_CMD", "MODELMAN_LITELLM_RESTART_CMD", "LITELLM_CONFIG_BUCKET_NAME", "CONFIG_FILE_PATH"} {
		t.Setenv(name, "")
		_ = os.Unsetenv(name)
	}
	reload := func() (*config.Config, error) { return serverCfg(), nil }
	for raw, ok := range map[string]bool{"http://localhost:4000": true, "http://localhost:4001": false} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err := DefaultDeps(serverCfg(), reload, u, "k").ProxyConfig(); (err == nil) != ok {
			t.Errorf("%s: err = %v, want ok %v", raw, err, ok)
		}
	}
}
