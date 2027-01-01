package modelserver

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/lifecycle"
	"github.com/ohanaverse/wt/internal/litellm"
	"github.com/ohanaverse/wt/internal/localmodels"
	"github.com/ohanaverse/wt/internal/modelapi"
	"github.com/ohanaverse/wt/internal/provider"
)

// This file decides which names a local-only client token may use. A wrong
// yes sends a restricted client to a cloud model or reveals one, so every
// doubt answers no.

// localSet is that judgement over one registry and one inventory snapshot.
// Registry ids are judged from the registry, not from catalog rows: a model
// that is not on disk has no row and is still local.
type localSet struct {
	cfg  *config.Config
	snap localmodels.Snapshot
	// assume, when set, tells which families are taken to have on disk every
	// model named of them (assuming).
	assume func(family string) bool
}

func newLocalSet(cfg *config.Config, snap localmodels.Snapshot) localSet {
	return localSet{cfg: cfg, snap: snap}
}

// unlisted is the gateway's families, sorted, whose probe could not list what
// they have: for a model of one, neither yes nor no is known. Of any other
// family the answer is no whatever it has. A family that listed its
// models and is not serving is not one of them.
func (l localSet) unlisted() []string {
	var out []string
	for f, st := range l.snap.Providers {
		if st == localmodels.StatusUnreachable && gatewayFamily(f) {
			out = append(out, f)
		}
	}
	slices.Sort(out)
	return out
}

// assuming is l as it would be if the given families had every model on disk:
// what a no from l may turn into once they can be asked.
func (l localSet) assuming(families []string) localSet {
	l.assume = func(f string) bool { return slices.Contains(families, f) }
	return l
}

// Allowed reports whether a model or alias id is wholly local. It does not
// say a route exists for it: that is Routes, which the gateway also needs.
func (l localSet) Allowed(id string) bool {
	ids, ok := localTargets(l.cfg, id)
	return ok && !slices.ContainsFunc(ids, func(t string) bool { return len(l.models(t)) == 0 })
}

// Usable is Allowed for a model the gateway can forward to, running or not: it
// is what the control API offers. Offering another one would get it loaded and
// then answer 404 to every request.
func (l localSet) Usable(id string) bool {
	ids, ok := localTargets(l.cfg, id)
	return ok && !slices.ContainsFunc(ids, func(t string) bool {
		models := l.models(t)
		return len(models) == 0 || slices.ContainsFunc(models, func(m config.Model) bool {
			_, ok := gatewayRoute(l.cfg, m)
			return !ok
		})
	})
}

// mayBeUsable is Usable without a probe, for profiles: a model with no registry
// row is judged by its spelling, as mayBeLocal judges it.
func mayBeUsable(cfg *config.Config, id string) bool {
	return newLocalSet(cfg, localmodels.Snapshot{}).assuming(localmodels.Families()).Usable(id)
}

// gatewayFamily reports whether the gateway forwards to a backend of family.
func gatewayFamily(family string) bool { return family == "ollama" || family == "omlx" }

// gatewayRoute is m's route when the gateway can forward a local-only request
// to it: ollama or omlx at a loopback address.
func gatewayRoute(cfg *config.Config, m config.Model) (litellm.LocalRoute, bool) {
	r, ok := litellm.LocalRouteFor(cfg, m)
	return r, ok && litellm.LoopbackBase(r.APIBase) && gatewayFamily(provider.FamilyOr(m.ProviderID))
}

// Routes is the routes a deployment under id may be: a model's own, or one
// per target of an alias. False, with no routes, unless id is allowed and
// every one of them is known, served by ollama or omlx at a loopback address:
// a local-only request leaves this host in no other case.
func (l localSet) Routes(id string) ([]litellm.LocalRoute, bool) {
	ids, ok := localTargets(l.cfg, id)
	if !ok {
		return nil, false
	}
	var out []litellm.LocalRoute
	for _, t := range ids {
		models := l.models(t)
		if len(models) == 0 {
			return nil, false
		}
		for _, m := range models {
			r, ok := gatewayRoute(l.cfg, m)
			if !ok || (provider.FamilyOr(m.ProviderID) == "ollama" && !l.onDisk(m)) {
				return nil, false
			}
			out = append(out, r)
		}
	}
	return out, true
}

// Served reports whether providerModel is the route string of an allowed
// model, on disk or not: it is what a usage row names.
func (l localSet) Served(providerModel string) bool {
	if strings.Contains(providerModel, ",") {
		return false
	}
	var ids []string
	for _, m := range l.cfg.Models {
		ids = append(ids, m.ID)
	}
	for _, e := range l.snap.Entries {
		if !e.Registered {
			ids = append(ids, e.ModelID)
		}
	}
	for _, id := range ids {
		if strings.Contains(id, ",") {
			continue
		}
		for _, m := range l.models(id) {
			if s, ok := provider.RouteModelFor(m.ProviderID, m.ModelName); ok && s == providerModel {
				return true
			}
		}
	}
	return false
}

// models is the models a model id stands for, nil unless all are local: every
// registry row with the id, else (a registry id wins) the discovered entries.
func (l localSet) models(id string) []config.Model {
	rows := registryModels(l.cfg, id)
	if len(rows) == 0 {
		for _, e := range l.snap.Entries {
			if !e.Registered && e.ModelID == id && e.Artifact != "" {
				rows = append(rows, litellm.DiscoveredModel(e.ProviderID, e.Artifact))
			}
		}
		if family, name, _ := strings.Cut(id, "/"); len(rows) == 0 && l.assume != nil && l.assume(family) && spelledLocal(id) {
			for _, p := range localmodels.FamilyProviderIDs(family) {
				if l.cfg.ProviderByID(p) != nil {
					rows = append(rows, litellm.DiscoveredModel(p, name))
					break
				}
			}
		}
		if slices.ContainsFunc(rows, func(m config.Model) bool { return hiddenTwin(l.cfg, m.ProviderID, m.ModelName) }) {
			return nil
		}
	}
	if slices.ContainsFunc(rows, func(m config.Model) bool { return !litellm.LocalModel(l.cfg, m) }) {
		return nil
	}
	return rows
}

// onDisk reports whether the probe saw an ollama artifact the model names.
// The probe skips cloud models, so this is what tells an `ollama cp` of one
// apart. Any entry counts: the inventory gives an artifact to one row only.
func (l localSet) onDisk(m config.Model) bool {
	return l.assume != nil && l.assume("ollama") || slices.ContainsFunc(l.snap.Entries, func(e localmodels.Entry) bool {
		return localmodels.Family(e.ProviderID) == "ollama" && e.Artifact != "" &&
			localmodels.OllamaNameMatches(e.Artifact, m.ModelName)
	})
}

// hiddenTwin reports whether a registry row that is not local names the model
// name of providerID's family. The inventory lists such a model, when it is
// there, as a discovered one under an id of its own.
func hiddenTwin(cfg *config.Config, providerID, name string) bool {
	family := localmodels.Family(providerID)
	return slices.ContainsFunc(cfg.Models, func(m config.Model) bool {
		return localmodels.Family(m.ProviderID) == family && lifecycle.SameModel(family, m.ModelName, name) && !litellm.LocalModel(cfg, m)
	})
}

// mayBeLocal is Allowed without a probe, for session registrations, profiles
// and jobs:
// an id with no registry row counts when it is spelled as a discovered local
// model that is no hiddenTwin, whether or not anything serves it now.
func mayBeLocal(cfg *config.Config, id string) bool {
	ids, ok := localTargets(cfg, id)
	if !ok {
		return false
	}
	for _, t := range ids {
		rows := registryModels(cfg, t)
		if len(rows) == 0 {
			if family, name, _ := strings.Cut(t, "/"); !spelledLocal(t) || hiddenTwin(cfg, family, name) {
				return false
			}
			continue
		}
		if slices.ContainsFunc(rows, func(m config.Model) bool { return !litellm.LocalModel(cfg, m) }) {
			return false
		}
	}
	return true
}

// spelledLocal reports whether id has the form of a discovered local model,
// "<family>/<name>", with no ollama cloud tag.
func spelledLocal(id string) bool {
	family, name, _ := strings.Cut(id, "/")
	return name != "" && slices.Contains(localmodels.Families(), family) &&
		(family != "ollama" || !provider.IsCloudTag(strings.ToLower(name)))
}

// needsRead reports whether id is judged only after a read of the inventory.
// It depends on the spelling alone for every id that is not allowed: an id
// spelled as a local model or an alias always waits, a cloud model's included,
// so the time an answer takes does not tell a cloud model from a name that
// does not exist.
func needsRead(cfg *config.Config, id string) bool {
	return !strings.Contains(id, ",") &&
		(spelledLocal(id) || strings.HasPrefix(id, config.AliasIDPrefix) || mayBeLocal(cfg, id))
}

// localTargets is the model ids a requested name stands for: itself, or a
// sound alias's targets, redirects resolved. False for a name with a comma
// (LiteLLM calls each part) and for an alias that is faulty or has no target.
// It does not judge the models.
func localTargets(cfg *config.Config, id string) ([]string, bool) {
	if cfg == nil || id == "" || strings.Contains(id, ",") {
		return nil, false
	}
	a, ok := serverAlias(cfg, id)
	if !ok {
		return []string{id}, true
	}
	if repeatedAlias(cfg, id) || config.AliasFault(cfg, a) != nil {
		return nil, false
	}
	// AliasFault does not judge a redirect's target alias, and a malformed one
	// may have dropped a target while being read.
	if a.RedirectTo != "" {
		if t, found := cfg.AliasByID(a.RedirectTo); !found || repeatedAlias(cfg, a.RedirectTo) || config.AliasFault(cfg, t) != nil {
			return nil, false
		}
	}
	// Never AliasLocalTargets: it drops the cloud targets.
	var ids []string
	for _, t := range cfg.AliasTargets(a) {
		if strings.Contains(t.Model, ",") {
			return nil, false
		}
		ids = append(ids, t.Model)
	}
	return ids, len(ids) > 0
}

// repeatedAlias reports whether two aliases have the id. A load does not
// refuse that, and judging one copy would leave the other's targets unseen.
func repeatedAlias(cfg *config.Config, id string) bool {
	n := 0
	for _, a := range cfg.Aliases {
		if a.ID == id {
			n++
		}
	}
	return n > 1
}

// registryModels is every registry row with the id.
func registryModels(cfg *config.Config, id string) []config.Model {
	var out []config.Model
	for _, m := range cfg.Models {
		if m.ID == id {
			out = append(out, m)
		}
	}
	return out
}

const (
	// localReadTimeout bounds one read of LiteLLM.
	localReadTimeout = 10 * time.Second
	// localReadSlots is how many reads that are not shared run at once.
	localReadSlots = 4
	// localLogEvery is the least time between two lines about refusals.
	localLogEvery = time.Minute
)

// localPolicy is the gateway's modelgateway.LocalPolicy: a name is allowed when
// the registry calls it local and LiteLLM would send it to nothing but that
// model's own routes. litellm.OnlyLocalRoutes lists the host settings that are
// trusted instead of checked. A route that changes after the check and before
// LiteLLM picks it is not seen.
type localPolicy struct {
	s      *Server
	slots  chan struct{}
	mu     sync.Mutex
	last   *localRead // the read to share: running, or done without an error
	jobs   int        // start and stop jobs running now
	logged time.Time  // when a refusal was last logged
}

func newLocalPolicy(s *Server) *localPolicy {
	return &localPolicy{s: s, slots: make(chan struct{}, localReadSlots)}
}

// localRead is one read of the inventory and of LiteLLM. err is about LiteLLM
// only: snap still tells whether a name is a local model, unless its family is
// one of localSet.unlisted.
type localRead struct {
	start   time.Time     // of a shared read
	done    chan struct{} // closed when a shared read is finished
	snap    localmodels.Snapshot
	deps    []litellm.Deployment
	aliases map[string]bool
	err     error
}

// Allowed implements modelgateway.LocalPolicy. A disallowed name answers false
// even when LiteLLM is down, and needsRead decides whether it waits for the
// read. While a family cannot list its models, every name spelled as one of
// them that is not known to be allowed is an error, a hidden cloud row's
// included. Neither the answer nor the time it takes tells a cloud model from
// a name that does not exist.
func (p *localPolicy) Allowed(ctx context.Context, id string) (bool, error) {
	cfg := p.s.d.Config()
	if !needsRead(cfg, id) {
		return false, nil
	}
	r, err := p.read(ctx, true)
	if err != nil {
		return false, err
	}
	set := newLocalSet(cfg, r.snap)
	unlisted := set.unlisted()
	family, _, _ := strings.Cut(id, "/")
	switch {
	case r.err != nil && set.Allowed(id):
		err = r.err
	case r.routesLocally(set, id):
		return true, nil
	case spelledLocal(id) && slices.Contains(unlisted, family), r.routesLocally(set.assuming(unlisted), id):
		err = unlistedError(unlisted)
		// The family may answer by the next request.
		p.mu.Lock()
		if p.last == r {
			p.last = nil
		}
		p.mu.Unlock()
	default:
		return false, nil
	}
	p.logRefusal(err)
	return false, err
}

// localProtections is what keeps a local-only request on this host now, for
// the ping. A caller refuses to run without all of them, so a name is listed
// only while its protection is in force. None is when local-only requests
// cannot be served at all, for want of a key check or of one of the proxy
// reads.
func (s *Server) localProtections(ctx context.Context) []string {
	d := s.d
	if s.o.LocalKey == nil || d.Deployments == nil || d.GroupAliases == nil || d.ProxyConfig == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, s.pingCheckWait)
	defer cancel()
	quiet := s.local.proxyPasses(ctx)
	var out []string
	// Asked after the wait above: the key may have stopped passing meanwhile.
	if _, ok := s.localKey(); ok {
		out = append(out, modelapi.ProtectionNoPromptStorage)
	}
	// Web search is taken out of a request whatever the host's settings are.
	out = append(out, modelapi.ProtectionNoWebSearch)
	// A route to a loopback address is an address on the proxy's host, which
	// is this one only when the proxy is.
	if s.o.Upstream != nil && litellm.LoopbackBase(s.o.Upstream.String()) {
		out = append(out, modelapi.ProtectionLoopbackBackendsOnly)
	}
	if quiet {
		out = append(out, modelapi.ProtectionNoCallbacks)
	}
	return out
}

// proxyPasses reports whether the whole check of the proxy passes, by the read
// local-only requests are checked with. False when ctx ends first: a read this
// call makes for itself does not end with ctx everywhere (ProxyConfig takes
// none), so it is waited for on the side.
func (p *localPolicy) proxyPasses(ctx context.Context) bool {
	passed := make(chan bool, 1)
	go func() {
		r, err := p.read(ctx, true)
		if err == nil && r.err != nil {
			p.logRefusal(r.err)
		}
		passed <- err == nil && r.err == nil
	}()
	select {
	case ok := <-passed:
		return ok
	case <-ctx.Done():
		return false
	}
}

// unlistedError is why a name cannot be checked while families is what
// localSet.unlisted says.
func unlistedError(families []string) error {
	return fmt.Errorf("the models on disk could not be listed for %s, so a request for one of them cannot be checked", strings.Join(families, ", "))
}

// Models implements modelgateway.LocalPolicy: always a read of its own, so it
// fails as soon as LiteLLM does. It also fails when it would leave out a model
// that is routed as a local one, only because its family could not list what it
// has. A family nothing listens for is left out instead: its models cannot be
// used, and a client reads a failed list as a proxy that is down.
func (p *localPolicy) Models(ctx context.Context) ([]string, error) {
	r, err := p.read(ctx, false)
	if err != nil {
		return nil, err
	}
	if r.err != nil {
		p.logRefusal(r.err)
		return nil, r.err
	}
	set := newLocalSet(p.s.d.Config(), r.snap)
	unlisted := slices.DeleteFunc(set.unlisted(), func(f string) bool { return r.snap.Down[f] })
	assumed := set.assuming(unlisted)
	var ids []string
	for _, d := range r.deps {
		switch {
		case slices.Contains(ids, d.ModelName):
		case r.routesLocally(set, d.ModelName):
			ids = append(ids, d.ModelName)
		case r.routesLocally(assumed, d.ModelName):
			err := unlistedError(unlisted)
			p.logRefusal(err)
			return nil, err
		}
	}
	slices.Sort(ids)
	return ids, nil
}

// routesLocally reports whether every route LiteLLM has for id is one of the
// local models id stands for.
func (r *localRead) routesLocally(set localSet, id string) bool {
	routes, ok := set.Routes(id)
	return ok && !r.aliases[id] && litellm.OnlyLocalRoutes(r.deps, id, routes)
}

// read returns a finished read, or ctx's error when ctx ends first. With share
// it may be one started less than localTTL ago by another call, unless a start
// or stop job is running: that job is changing the routes.
func (p *localPolicy) read(ctx context.Context, share bool) (*localRead, error) {
	now := p.s.d.Now()
	p.mu.Lock()
	if !share || p.jobs > 0 {
		p.mu.Unlock()
		return p.readAlone(ctx)
	}
	r := p.last
	if r == nil || now.Sub(r.start) >= p.s.localTTL {
		r = &localRead{start: now, done: make(chan struct{})}
		p.last = r
		go p.readShared(context.WithoutCancel(ctx), r)
	}
	p.mu.Unlock()
	select {
	case <-r.done:
		return r, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// readAlone reads for one request, and stops when that request ends.
func (p *localPolicy) readAlone(ctx context.Context) (*localRead, error) {
	select {
	case p.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-p.slots }()
	r := &localRead{}
	p.load(ctx, r)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return r, nil
}

// readShared reads for every request waiting on r, so ctx must not end with the
// one that started it. A failed read is given to those waiting and not kept. One
// with a family that could not list its models is kept, for the names it does
// answer, until Allowed meets one that it does not.
func (p *localPolicy) readShared(ctx context.Context, r *localRead) {
	defer close(r.done)
	p.load(ctx, r)
	if r.err != nil {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.last == r {
			p.last = nil
		}
	}
}

// load does the read. A panic is a failed read: outside a request's goroutine
// it would end the server.
func (p *localPolicy) load(ctx context.Context, r *localRead) {
	defer func() {
		if v := recover(); v != nil {
			r.err = fmt.Errorf("internal error: %v", v)
		}
	}()
	d := p.s.d
	r.snap = d.Inventory(d.Config())
	if d.Deployments == nil || d.GroupAliases == nil || d.ProxyConfig == nil {
		r.err = errors.New("the LiteLLM proxy pair is not set")
		return
	}
	if r.err = d.ProxyConfig(); r.err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, localReadTimeout)
	defer cancel()
	if r.aliases, r.err = d.GroupAliases(ctx); r.err != nil {
		return
	}
	if r.deps, r.err = d.Deployments(ctx); r.err != nil {
		return
	}
	if litellm.HasWildcard(r.deps, r.aliases) {
		r.err = errors.New("LiteLLM has a wildcard route, which could take a local model's requests")
	}
}

// logRefusal tells the host why local-only requests get a 503. The client gets
// a fixed message, and err holds nothing of its request.
func (p *localPolicy) logRefusal(err error) {
	now := p.s.d.Now()
	p.mu.Lock()
	quiet := !p.logged.IsZero() && now.Sub(p.logged) < localLogEvery
	if !quiet {
		p.logged = now
	}
	p.mu.Unlock()
	if quiet {
		return
	}
	l := p.s.o.ErrorLog
	if l == nil {
		l = log.Default()
	}
	l.Printf("local-only requests are refused: %v", err)
}

// countJobs adds delta to the start and stop jobs running and drops the kept
// read, one still running included.
func (p *localPolicy) countJobs(delta int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.jobs += delta
	p.last = nil
}

// dropLocalCache makes the next check of a local-only request read again, even
// while a read from before the call is still running.
func (s *Server) dropLocalCache() { s.local.countJobs(0) }
