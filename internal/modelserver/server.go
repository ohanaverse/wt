package modelserver

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ohanaverse/wt/internal/buildinfo"
	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/lifecycle"
	"github.com/ohanaverse/wt/internal/localmodels"
	"github.com/ohanaverse/wt/internal/modelapi"
	"github.com/ohanaverse/wt/internal/modelgateway"
	"github.com/ohanaverse/wt/internal/modeljobs"
	"github.com/ohanaverse/wt/internal/sessionreg"
	"github.com/ohanaverse/wt/internal/tokenfile"
)

const (
	// sessionTTL is how long a session lives without a heartbeat.
	sessionTTL = 60 * time.Second
	// autoStopEvery is how often the auto-stop scan runs.
	autoStopEvery = 30 * time.Second
	// maxBody caps a control request body.
	maxBody = 1 << 20
	// httpShutdownGrace bounds the HTTP server's graceful shutdown.
	httpShutdownGrace = 10 * time.Second
	// routedTTL is how long a catalog reuses LiteLLM's model list.
	routedTTL = 2 * time.Second
	// localTTL is how long the checks of local-only requests reuse one read of
	// LiteLLM's deployments and aliases and of the inventory.
	localTTL = 5 * time.Second
	// jobsShutdownGrace bounds the wait for the running job on shutdown.
	jobsShutdownGrace = 30 * time.Second
	// pingCheckWait is how long a ping waits for the check of the proxy. A
	// client's profile fetch pings first and has 2 s in all
	// (modelclient.ProfileFetchTimeout), so this must leave room in it. The
	// read goes on after the ping has answered, for the next one to find.
	pingCheckWait = time.Second
)

// Options configures a Server.
type Options struct {
	Listen string // host:port to listen on
	Token  string // bearer token (the default entry); required unless Tokens is set
	// Tokens, when set, is what authenticates. Nil builds a default-only store from Token.
	Tokens      tokenfile.Source
	IdleGrace   time.Duration // how long an unused model survives before auto-stop
	Upstream    *url.URL      // the LiteLLM proxy the gateway forwards to
	UpstreamKey string        // the gateway's upstream credential
	// LocalKey loads the local key and checks that the proxy stores no
	// prompts under it; local-only requests are forwarded with it. It is run
	// by Serve at the start and every minute after. Nil, or an error, refuses
	// those requests.
	LocalKey func(context.Context) (string, error)
	// SubscriptionPassthrough turns on the gateway's header mode and is
	// advertised by the ping; serve sets it from the home's [gateway] table.
	SubscriptionPassthrough bool
	// Build is the server's build identity, reported by the ping (an unknown
	// build reports no version or commit). The zero value has an empty
	// Version, which Known reports as known, so serve always sets it.
	Build buildinfo.Info
	// ErrorLog receives the gateway proxy's transport errors and why
	// local-only requests are refused; nil is the standard logger. With TLS set it is also the http.Server's ErrorLog
	// (handshake errors, which name the client's address only).
	ErrorLog *log.Logger
	// TLS, when set, makes Serve speak TLS on its listener (decision 13);
	// nil is plain http, today's server exactly.
	TLS *tls.Config
	// TLSOff is the fixed reason TLS is off although configured (the
	// certificate's dates, tlsfile's DateReason), advertised by the ping as
	// tls_off; empty otherwise.
	TLSOff string
}

// tlsIdleTimeout closes idle keep-alive connections of a TLS server; a plain
// server keeps net/http's defaults (no idle timeout), as before.
const tlsIdleTimeout = 120 * time.Second

// Server is the wt-model control API and gateway.
type Server struct {
	o        Options
	d        Deps
	sessions *sessionreg.Registry
	jobs     *modeljobs.Manager
	stopper  *AutoStopper
	handler  http.Handler
	// autoStopEvery is the auto-stop scan period; tests shorten it.
	autoStopEvery time.Duration
	// routedTTL is how long the answer of Deps.RoutedIDs is reused; tests
	// shorten or lengthen it.
	routedTTL time.Duration
	routedMu  sync.Mutex
	routedAt  time.Time
	routedSet map[string]bool
	// local decides what local-only tokens may use; localTTL is how long it
	// reuses one read.
	local    *localPolicy
	localTTL time.Duration
	// pingCheckWait bounds the ping's wait for that read; tests shorten it.
	pingCheckWait time.Duration
	// checkedKey is the local key that passed the last check, nil when it did
	// not. keyLogged is the reason last logged, "" after a pass, and
	// keyPending a check that has not returned; both are the polling's own.
	// localKeyEvery, localKeyRetry and localKeyTimeout are the check period,
	// the wait after a check that left no key, and the check's bound; tests
	// change them.
	checkedKey      atomic.Pointer[passedKey]
	keyLogged       string
	keyPending      chan keyResult
	localKeyEvery   time.Duration
	localKeyRetry   time.Duration
	localKeyTimeout time.Duration
	// withheld is the jobs whose reason has been logged (logWithheld).
	withheldMu sync.Mutex
	withheld   map[string]bool
	// subscription is whether the gateway's header mode is on now: Options'
	// SubscriptionPassthrough at the start, and false for good once
	// DisableSubscriptionPassthrough has seen a hazard (#697). The ping, the
	// catalog and the gateway all read it, so they never disagree.
	subscription atomic.Bool
}

// serverOption adjusts a Server in NewServer (test seams only).
type serverOption func(*Server)

// NewServer builds the server. It refuses a non-positive IdleGrace (a model
// would be auto-stopped the moment it went idle) and an empty Token on every Listen
// address: the control API starts and stops models and the gateway spends the
// host's upstream key, so neither is ever open.
func NewServer(o Options, d Deps, opts ...serverOption) (*Server, error) {
	if o.Tokens == nil && o.Token == "" {
		return nil, fmt.Errorf("a token is required; create one with '%s' and pass --token-file PATH", tokenCreateCmd)
	}
	if o.Tokens != nil {
		st := o.Tokens.Current()
		if st == nil || len(st.Entries()) == 0 {
			return nil, fmt.Errorf("a token is required; create one with '%s' and pass --token-file PATH", tokenCreateCmd)
		}
		for _, e := range st.Entries() {
			if e.Token == "" {
				return nil, fmt.Errorf("token %q is empty; a token must not be empty", e.Name)
			}
		}
	} else {
		o.Tokens = tokenfile.StaticSource(tokenfile.NewDefaultStore(o.Token))
	}
	if o.IdleGrace <= 0 {
		return nil, fmt.Errorf("the idle grace must be greater than zero, got %s", o.IdleGrace)
	}
	sessions := sessionreg.New(sessionTTL, d.Now)
	// A client session on an alias uses the alias's local target (#596):
	// the registry expands aliases from the config each read loaded.
	d = tapConfig(d, sessions)
	s := &Server{o: o, d: d, sessions: sessions, autoStopEvery: autoStopEvery, routedTTL: routedTTL, localTTL: localTTL, pingCheckWait: pingCheckWait, localKeyEvery: localKeyEvery, localKeyRetry: localKeyRetry, localKeyTimeout: localKeyTimeout}
	s.local = newLocalPolicy(s)
	s.subscription.Store(o.SubscriptionPassthrough)
	s.jobs = modeljobs.NewManager(d.Now)
	s.stopper = &AutoStopper{Deps: d, Sessions: s.sessions, Grace: o.IdleGrace, Jobs: s.jobs, Wrap: s.invalidatingRouted}
	for _, opt := range opts {
		opt(s)
	}
	s.handler = s.routes()
	return s, nil
}

// errorLog is Options.ErrorLog, or the standard logger when it is nil.
func (s *Server) errorLog() *log.Logger {
	if s.o.ErrorLog != nil {
		return s.o.ErrorLog
	}
	return log.Default()
}

// SubscriptionPassthrough reports whether the gateway's header mode is on
// now: it starts as Options.SubscriptionPassthrough and is turned off, never
// back on, by DisableSubscriptionPassthrough.
func (s *Server) SubscriptionPassthrough() bool { return s.subscription.Load() }

// DisableSubscriptionPassthrough turns the header mode off for the rest of
// this run and reports whether it was on. serve calls it when a hazard check
// made while serving finds what would make a keyless anthropic/ row unsafe
// (#697): the ping stops advertising the mode, a subscription row is blocked
// in the catalog and the next header-mode request is a 403. A request
// already forwarded finishes. Turning the mode back on takes a restart, after
// the host fixed the proxy: a check that clears is no proof the hazard did not
// come and go.
func (s *Server) DisableSubscriptionPassthrough() bool {
	return s.subscription.CompareAndSwap(true, false)
}

// Handler returns the full HTTP handler (control API and gateway).
func (s *Server) Handler() http.Handler { return s.handler }

// localMode is how a control route treats a local-only token. The zero value is
// a route that does not say, which a test refuses.
type localMode int

const (
	// localSame: the route shows and does nothing about any model.
	localSame localMode = iota + 1
	// localFiltered: the handler shows and accepts allowed models only.
	localFiltered
)

type controlRoute struct {
	pattern string
	h       http.HandlerFunc
	local   localMode
}

// controlRoutes is every route of the control API.
func (s *Server) controlRoutes() []controlRoute {
	return []controlRoute{
		{"GET /control/v1/ping", s.ping, localSame},
		{"GET /control/v1/catalog", s.catalog, localFiltered},
		{"GET /control/v1/resolve", s.resolve, localFiltered},
		{"GET /control/v1/candidates", s.candidates, localFiltered},
		{"GET /control/v1/profiles", s.profiles, localFiltered},
		{"GET /control/v1/spend", s.spend, localFiltered},
		{"GET /control/v1/usage", s.usage, localFiltered},
		{"POST /control/v1/start", s.start, localFiltered},
		{"POST /control/v1/stop", requireAdmin(s.stop), localFiltered},
		{"GET /control/v1/jobs", s.jobsList, localFiltered},
		{"GET /control/v1/jobs/{id}", s.job, localFiltered},
		{"POST /control/v1/jobs/{id}/cancel", requireAdmin(s.cancel), localFiltered},
		{"POST /control/v1/sessions", s.register, localFiltered},
		{"POST /control/v1/sessions/{id}/heartbeat", s.heartbeat, localFiltered},
		{"DELETE /control/v1/sessions/{id}", s.endSession, localSame},
	}
}

func (s *Server) routes() http.Handler {
	ctl := http.NewServeMux()
	for _, c := range s.controlRoutes() {
		ctl.HandleFunc(c.pattern, c.h)
	}

	root := http.NewServeMux()
	root.Handle("/control/v1/", requireToken(s.o.Tokens, controlErrors(ctl)))
	// The gateway authenticates itself; it is not wrapped again.
	root.Handle("/v1/", modelgateway.New(modelgateway.Config{
		Upstream: s.o.Upstream, UpstreamKey: s.o.UpstreamKey, Tokens: s.o.Tokens,
		AllowPaths:         modelgateway.InferencePaths,
		SubscriptionSwitch: &s.subscription,
		Local:              s.local,
		LocalKey:           s.localKey,
		ErrorLog:           s.o.ErrorLog,
	}))
	return root
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// decodeBody decodes a JSON request body into v; false means a 400 has been
// written. Unknown fields are ignored (a newer minor version may add optional
// request fields) and an empty body is an empty object, so v keeps its zero
// value; a body that is not valid JSON, or one carrying data after its first
// JSON value (two requests concatenated into one body would silently apply
// only the first), is a 400.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, modelapi.CodeBadRequest, "the request body is not valid JSON")
		return false
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, modelapi.CodeBadRequest, "trailing data after the JSON request body")
		return false
	}
	return true
}

func (s *Server) ping(w http.ResponseWriter, r *http.Request) {
	g := grantsOf(r.Context())
	p := modelapi.Ping{
		TokenGrants: &g,
		APIMajor:    modelapi.APIMajor, Schema: modelapi.SchemaVersion, Server: "wt-model",
		SubscriptionPassthrough: s.subscription.Load(),
		TLSOff:                  s.o.TLSOff,
		Epoch:                   modelapi.ClientServerEpoch,
	}
	if g.LocalOnly {
		p.LocalProtections = s.localProtections(r.Context())
	}
	if s.o.Build.Known() {
		p.Version, p.Commit = s.o.Build.Version, s.o.Build.Commit
	}
	writeJSON(w, http.StatusOK, p)
}

// routed is the set of ids the gateway lists, or nil when LiteLLM cannot be
// asked (fail soft: unknown, never "nothing is routed", which a restart of
// the proxy would otherwise make every client act on). The answer, success or
// failure, is reused for routedTTL so a burst of calls asks once. It holds
// routedMu across the RoutedIDs call (up to routeRequestTimeout) on purpose,
// so a burst asks LiteLLM once; the first caller's request context is the one
// used, so a client that disconnects early caches an "unknown" for routedTTL
// (it fails soft).
func (s *Server) routed(ctx context.Context) map[string]bool {
	if s.d.RoutedIDs == nil {
		return nil
	}
	s.routedMu.Lock()
	defer s.routedMu.Unlock()
	if now := s.d.Now(); !s.routedAt.IsZero() && now.Sub(s.routedAt) < s.routedTTL {
		return s.routedSet
	}
	ids, err := s.d.RoutedIDs(ctx)
	if err != nil {
		ids = nil
	} else if ids == nil {
		ids = map[string]bool{}
	}
	s.routedSet, s.routedAt = ids, s.d.Now()
	return ids
}

// invalidatingRouted wraps a start, stop or auto-stop job so the cached gateway list is
// dropped when the job ends: the job has just written or removed a route, and
// a catalog read within routedTTL of it would otherwise report a running model
// as unrouted (a client reads that as "needs a start") or a stopped one as
// still routed. While the job runs, local-only requests are checked against
// nothing read before (localPolicy.countJobs).
func (s *Server) invalidatingRouted(run modeljobs.RunFunc) modeljobs.RunFunc {
	return func(ctx context.Context, step func(string)) modelapi.JobResult {
		s.local.countJobs(1)
		defer func() {
			s.routedMu.Lock()
			s.routedAt = time.Time{}
			s.routedMu.Unlock()
			s.local.countJobs(-1)
		}()
		return run(ctx, step)
	}
}

// readCatalog builds the catalog the caller may see. allowed is nil unless the
// caller's token is local-only.
func (s *Server) readCatalog(ctx context.Context) (cat modelapi.Catalog, cfg *config.Config, snap localmodels.Snapshot, allowed func(string) bool) {
	cfg = s.d.Config()
	snap = s.d.Inventory(cfg)
	sc := s.scoring()
	if grantsOf(ctx).LocalOnly {
		allowed = newLocalSet(cfg, snap).Usable
	}
	cat = BuildCatalog(cfg, snap, &sc, s.sessions, s.routed(ctx), s.d.Now(), CatalogOptions{SubscriptionOn: s.subscription.Load(), Allowed: allowed})
	return cat, cfg, snap, allowed
}

func (s *Server) catalog(w http.ResponseWriter, r *http.Request) {
	cat, _, _, _ := s.readCatalog(r.Context())
	writeJSON(w, http.StatusOK, cat)
}

func (s *Server) resolve(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("model")
	cat, cfg, snap, allowed := s.readCatalog(r.Context())
	for _, row := range cat.Rows {
		if row.ID == id {
			writeJSON(w, http.StatusOK, row)
			return
		}
	}
	msg := unknownModel(id)
	// A local-only token gets no reason for a model it may not use: the
	// reason would say it exists.
	if allowed == nil || allowed(id) {
		if why := localmodels.MissingReason(cfg, &snap, id); why != "" {
			msg = why
		}
	}
	writeError(w, http.StatusNotFound, modelapi.CodeUnknownModel, msg)
}

func unknownModel(id string) string { return fmt.Sprintf("unknown model %q", id) }

// refuseNotLocal answers 404 when the caller's token is local-only and judge
// says no to id, and reports whether it did.
func (s *Server) refuseNotLocal(w http.ResponseWriter, r *http.Request, cfg *config.Config, id string, judge func(localSet, string) bool) bool {
	if !grantsOf(r.Context()).LocalOnly {
		return false
	}
	if needsRead(cfg, id) && judge(newLocalSet(cfg, s.d.Inventory(cfg)), id) {
		return false
	}
	writeError(w, http.StatusNotFound, modelapi.CodeUnknownModel, unknownModel(id))
	return true
}

// refuseHiddenStops judges the others.stop ids of a local-only start by the
// rule that decides which are offered (residentVisible), so that every offered
// one can be answered; reports whether it answered 404. An id spelled as a
// local model that fails the rule is not refused, since one that does not exist
// is not either: it is blanked, which matches no loaded model and leaves the
// start the same work to do.
func (s *Server) refuseHiddenStops(w http.ResponseWriter, r *http.Request, cfg *config.Config, stop []string) bool {
	if !grantsOf(r.Context()).LocalOnly {
		return false
	}
	for i, id := range stop {
		switch {
		case residentVisible(cfg, id):
		case spelledLocal(id):
			stop[i] = ""
		default:
			writeError(w, http.StatusNotFound, modelapi.CodeUnknownModel, unknownModel(id))
			return true
		}
	}
	return false
}

// sessionModels is the models a session may register: all of them, or for a
// local-only token those that may be local. A dropped one is not reported.
// Nothing is probed, since clients beat often, and a discovered model that is
// stopped must stay registered or auto-stop could take it once it runs.
func (s *Server) sessionModels(ctx context.Context, models []string) []string {
	if !grantsOf(ctx).LocalOnly || len(models) == 0 {
		return models
	}
	cfg := s.d.Config()
	return slices.DeleteFunc(models, func(id string) bool { return !mayBeLocal(cfg, id) })
}

func (s *Server) start(w http.ResponseWriter, r *http.Request) {
	var req modelapi.StartRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.Model == "" {
		writeError(w, http.StatusBadRequest, modelapi.CodeBadRequest, "model is required")
		return
	}
	// A start that asks to stop other models (allow_replace, others.stop) acts
	// on models other clients may be using, as stop does: it needs the admin
	// grant. A plain start stays open to any valid token.
	if stopsOthers(req) && !isAdmin(r.Context()) {
		writeError(w, http.StatusForbidden, modelapi.CodeForbiddenScope, modelapi.MsgForbiddenScope)
		return
	}
	// One load, so the refusals and the job key judge one registry.
	cfg := s.d.Config()
	if req.Others != nil && s.refuseHiddenStops(w, r, cfg, req.Others.Stop) {
		return
	}
	if s.refuseNotLocal(w, r, cfg, req.Model, localSet.Usable) {
		return
	}
	// A start of a model whose start is already queued or running joins that
	// job, and so its answers (allow_replace, others): two client sessions
	// starting one model at once must not queue a second start behind the
	// first one's route restart. An alias's start is keyed by its local
	// target (startKey), so it joins a start of that model and the reverse.
	// Restricted and unrestricted starts never share a job (joinStart).
	localOnly := grantsOf(r.Context()).LocalOnly
	requested := req.Model
	if localOnly {
		requested = localOnlyMark + requested
	}
	id, _ := s.jobs.SubmitOnceAs("start", startKey(cfg, req.Model), requested, joinStart(cfg, localOnly), s.invalidatingRouted(s.d.startJob(req, s.sessions, localOnly)))
	writeJSON(w, http.StatusAccepted, modelapi.JobRef{ID: id})
}

// stopsOthers reports whether a start request asks the server to stop models
// beyond the one named: allow_replace stops the model occupying an exclusive
// provider, others.stop stops models on other providers.
func stopsOthers(req modelapi.StartRequest) bool {
	return req.AllowReplace || (req.Others != nil && len(req.Others.Stop) > 0)
}

func (s *Server) stop(w http.ResponseWriter, r *http.Request) {
	var req modelapi.StopRequest
	if !decodeBody(w, r, &req) {
		return
	}
	if req.Model == "" {
		writeError(w, http.StatusBadRequest, modelapi.CodeBadRequest, "model is required")
		return
	}
	if grantsOf(r.Context()).LocalOnly && s.refuseNotLocal(w, r, s.d.Config(), req.Model, localSet.Allowed) {
		return
	}
	id := s.jobs.Submit("stop", req.Model, s.invalidatingRouted(s.d.StopJob(req, s.sessions)))
	writeJSON(w, http.StatusAccepted, modelapi.JobRef{ID: id})
}

// jobsList lists the queued and running jobs of ?model=ID, or of every model
// when it is absent. A local-only token gets those it may see (localJob).
func (s *Server) jobsList(w http.ResponseWriter, r *http.Request) {
	jobs := s.jobs.Active(r.URL.Query().Get("model"))
	if grantsOf(r.Context()).LocalOnly {
		cfg := s.d.Config()
		var seen []modelapi.JobStatus
		for _, st := range jobs {
			if view, ok := s.localJob(cfg, st); ok {
				seen = append(seen, view)
			}
		}
		jobs = seen
	}
	if jobs == nil {
		jobs = []modelapi.JobStatus{}
	}
	writeJSON(w, http.StatusOK, modelapi.JobList{Jobs: jobs})
}

// job answers one job. A job a local-only token may not see is unknown.
func (s *Server) job(w http.ResponseWriter, r *http.Request) {
	st, ok := s.jobs.Get(r.PathValue("id"))
	if ok && grantsOf(r.Context()).LocalOnly {
		st, ok = s.localJob(s.d.Config(), st)
	}
	if !ok {
		writeError(w, http.StatusNotFound, modelapi.CodeUnknownJob, "no such job")
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) cancel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ok := true
	if grantsOf(r.Context()).LocalOnly {
		var st modelapi.JobStatus
		st, ok = s.jobs.Get(id)
		if ok {
			_, ok = s.localJob(s.d.Config(), st)
		}
	}
	if !ok || !s.jobs.Cancel(id) {
		writeError(w, http.StatusNotFound, modelapi.CodeUnknownJob, "no such job")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	var req modelapi.SessionRegister
	if !decodeBody(w, r, &req) {
		return
	}
	if err := s.sessions.RegisterAs(req.ID, TokenName(r.Context()), s.sessionModels(r.Context(), req.Models)); err != nil {
		writeError(w, http.StatusBadRequest, modelapi.CodeBadRequest, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) heartbeat(w http.ResponseWriter, r *http.Request) {
	var req modelapi.SessionBeat
	if !decodeBody(w, r, &req) {
		return
	}
	if !s.sessions.Heartbeat(r.PathValue("id"), s.sessionModels(r.Context(), req.Models)) {
		writeError(w, http.StatusGone, modelapi.CodeUnknownSession, "the client session is unknown or has lapsed; register again")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) endSession(w http.ResponseWriter, r *http.Request) {
	s.sessions.End(r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}

// Serve listens on Options.Listen, calls announce with the bound address, runs
// the auto-stop loop, and on ctx done shuts down gracefully: the HTTP server,
// then the job manager, then the pending route settles. It returns nil after a
// clean shutdown.
func (s *Server) Serve(ctx context.Context, announce func(addr string)) error {
	ln, err := net.Listen("tcp", s.o.Listen)
	if err != nil {
		return fmt.Errorf("cannot listen on %s: %s (pick another with --listen HOST:PORT)", s.o.Listen, listenReason(err))
	}
	srv := s.httpServer()
	if announce != nil {
		announce(ln.Addr().String())
	}
	loopCtx, stopLoop := context.WithCancel(ctx)
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		s.stopper.Run(loopCtx, s.autoStopEvery)
	}()
	keyDone := make(chan struct{})
	go func() {
		defer close(keyDone)
		s.watchLocalKey(loopCtx)
	}()
	errc := make(chan error, 1)
	go func() {
		if srv.TLSConfig != nil {
			// The certificate is in TLSConfig; net/http adds h2 to its ALPN.
			errc <- srv.ServeTLS(ln, "", "")
			return
		}
		errc <- srv.Serve(ln)
	}()

	var serveErr error
	select {
	case <-ctx.Done():
	case serveErr = <-errc:
	}
	stopLoop()
	<-loopDone
	<-keyDone
	hctx, hcancel := context.WithTimeout(context.Background(), httpShutdownGrace)
	defer hcancel()
	_ = srv.Shutdown(hctx)
	jctx, jcancel := context.WithTimeout(context.Background(), jobsShutdownGrace)
	defer jcancel()
	_ = s.jobs.Shutdown(jctx)
	lifecycle.WaitPendingRoutes()
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		return serveErr
	}
	return nil
}

// httpServer is the http.Server Serve runs. Plain http is today's server
// exactly (Handler and ReadHeaderTimeout); only with Options.TLS does it
// gain the TLS config, IdleTimeout and the ErrorLog. Never a read or write
// timeout: prompts and streams are long.
func (s *Server) httpServer() *http.Server {
	srv := &http.Server{Handler: s.handler, ReadHeaderTimeout: 10 * time.Second}
	if s.o.TLS != nil {
		srv.TLSConfig = s.o.TLS.Clone()
		srv.IdleTimeout = tlsIdleTimeout
		srv.ErrorLog = s.o.ErrorLog
	}
	return srv
}

// listenReason is why net.Listen failed, without its "listen tcp ADDR:" lead
// and "bind:" syscall label ("address already in use", "missing port in
// address"): the caller names the address itself.
func listenReason(err error) string {
	var oe *net.OpError
	if !errors.As(err, &oe) || oe.Err == nil {
		return err.Error()
	}
	var se *os.SyscallError
	if errors.As(oe.Err, &se) {
		return se.Err.Error()
	}
	var ae *net.AddrError
	if errors.As(oe.Err, &ae) {
		return ae.Err
	}
	return oe.Err.Error()
}

// statusProbe records the status and Allow header a handler would write, and
// drops its body.
type statusProbe struct {
	hdr    http.Header
	status int
}

func (p *statusProbe) Header() http.Header         { return p.hdr }
func (p *statusProbe) Write(b []byte) (int, error) { return len(b), nil }
func (p *statusProbe) WriteHeader(code int)        { p.status = code }

// controlErrors wraps the control mux so a path or method it does not route
// answers the API's error object (404 not_found, 405 method_not_allowed with
// Allow) instead of ServeMux's plain-text body. It runs behind requireToken, so
// an unauthenticated caller still gets the 401 first.
func controlErrors(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h, pattern := mux.Handler(r)
		if pattern == "" {
			p := &statusProbe{hdr: http.Header{}, status: http.StatusOK}
			h.ServeHTTP(p, r)
			switch p.status {
			case http.StatusNotFound:
				writeError(w, http.StatusNotFound, modelapi.CodeNotFound, modelapi.MsgNotFound)
				return
			case http.StatusMethodNotAllowed:
				if allow := p.hdr.Get("Allow"); allow != "" {
					w.Header().Set("Allow", allow)
				}
				writeError(w, http.StatusMethodNotAllowed, modelapi.CodeMethodNotAllowed, modelapi.MsgMethodNotAllowed)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}
