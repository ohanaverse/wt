package modelserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ohanaverse/wt/internal/candidates"
	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/lifecycle"
	"github.com/ohanaverse/wt/internal/litellm"
	"github.com/ohanaverse/wt/internal/localmodels"
	"github.com/ohanaverse/wt/internal/modelapi"
	"github.com/ohanaverse/wt/internal/modeljobs"
	"github.com/ohanaverse/wt/internal/scores"
	"github.com/ohanaverse/wt/internal/spend"
)

// StopBatcher finishes one model's stop (lifecycle.StopBatch's Stop).
type StopBatcher interface {
	Stop(ctx context.Context, en localmodels.Entry) (restartOwed bool, err error)
}

// Deps is everything the start/stop jobs and the auto-stopper reach outside
// the process through. DefaultDeps wires the real lifecycle engine, inventory
// probe and gateway; tests build one from closures.
type Deps struct {
	// Config returns the host config. It is called at each request, job and
	// scan, so edits to the registry (wt-model model, wt-model cloud-sync) show without a
	// restart; DefaultDeps backs it with a reload that keeps the last good
	// config when the file cannot be read.
	Config       func() *config.Config
	Inventory    func(*config.Config) localmodels.Snapshot
	Now          func() time.Time
	Start        func(context.Context, *config.Config, lifecycle.Target, lifecycle.Options) error
	Settle       func(context.Context, io.Writer, *config.Config, lifecycle.Target) error
	BeginStops   func(context.Context, *config.Config, []localmodels.Entry) StopBatcher
	SettleRoutes func(context.Context, io.Writer, *config.Config)
	// Routed returns nil once gatewayID answers through the gateway.
	Routed func(ctx context.Context, gatewayID string) error
	// RoutedIDs returns the ids the gateway lists right now; a nil func or an
	// error means LiteLLM could not be asked (the catalog then leaves
	// Row.Routed unset).
	RoutedIDs func(ctx context.Context) (map[string]bool, error)
	// AliasListed reports whether LiteLLM lists alias's database row for
	// target (an alias start confirms it after the target's route write); an
	// error means the rows could not be listed. nil is never asked.
	AliasListed func(ctx context.Context, cfg *config.Config, alias, target string) (bool, error)
	// Deployments lists every deployment LiteLLM serves, any owner's, and
	// GroupAliases every name its router renames (model_group_alias), hidden
	// ones included; an error also means its default params could redirect a
	// call, or that it logs or alerts. ProxyConfig is an error when the proxy's
	// config.yaml could rename a model or send a request elsewhere
	// (litellm.CheckProxyConfig), or the proxy is not on this host. Local-only
	// tokens are checked against all three, and are refused while one is nil or
	// fails.
	Deployments  func(ctx context.Context) ([]litellm.Deployment, error)
	GroupAliases func(ctx context.Context) (map[string]bool, error)
	ProxyConfig  func() error
	// Rank orders the registry's models for a slot (the candidates endpoint),
	// joining each row through join (nil: no row is scored).
	Rank func(cfg *config.Config, join scores.Joiner, q candidates.Query) []candidates.Candidate
	// Scoring reads the scores once for a request: the scores file's Result,
	// the identity catalog and the Joiner over both. The candidates endpoint
	// ranks with the Joiner of the same read it reports the status of. nil
	// means no scores (an empty status, nothing scored).
	Scoring func() Scoring
	// Profiles reads the host's two profile files (the profiles endpoint).
	// DefaultDeps reads them at each request and keeps the last good document
	// when a read yields nothing but problems; nil serves an empty document.
	Profiles func() modelapi.ProfileDoc
	// Spend reads the LiteLLM spend log for (start, end]. The database
	// address stays inside the real function and never leaves the host.
	Spend func(ctx context.Context, start, end time.Time) (spend.Result, error)
	// Served reads the spend log grouped by requested model group and served
	// model for the window (start, end] (the usage endpoint). nil answers
	// "not configured"; the database address stays inside the real function.
	Served func(ctx context.Context, start, end time.Time) ([]spend.ServedRow, error)
	// UsageTimeout bounds the Served call of one usage request; zero is
	// defaultUsageTimeout. A test shortens it.
	UsageTimeout time.Duration
}

// readsProxy reports whether all three reads a local-only request is checked
// with are set.
func (d Deps) readsProxy() bool {
	return d.Deployments != nil && d.GroupAliases != nil && d.ProxyConfig != nil
}

// defaultUsageTimeout bounds the usage endpoint's spend query. It is shorter
// than a client's per-call timeout (modelping.DefaultTimeout, 10 s, which is
// also spend's own psql deadline), so a database that hangs past connect is
// answered as usage_status unavailable with a reason, chains included, before
// the client gives up on the connection.
const defaultUsageTimeout = 8 * time.Second

// routePollEvery is how often the default Routed asks the gateway.
const routePollEvery = 500 * time.Millisecond

// routeRequestTimeout bounds one /v1/models request of the default Routed.
const routeRequestTimeout = 5 * time.Second

// reloadingConfig returns a Deps.Config getter: each call runs reload and
// returns the fresh config, or the last good one (initially cfg) when reload
// fails, so a half-written registry never fails a request. Safe for
// concurrent use.
func reloadingConfig(cfg *config.Config, reload func() (*config.Config, error)) func() *config.Config {
	var mu sync.Mutex
	last := cfg
	return func() *config.Config {
		mu.Lock()
		defer mu.Unlock()
		if fresh, err := reload(); err == nil && fresh != nil {
			last = fresh
		}
		return last
	}
}

// DefaultDeps wires the real functions: the only place this package names a
// lifecycle function that does I/O. cfg is the initial config and reload
// (production passes config.Load) re-reads it on each use. Routed polls GET <upstream>/v1/models with
// upstreamKey every 500 ms for up to litellm.ProxyReadyTimeout. SettleRoutes
// also waits for the proxy restart it starts, so a stop job ends with the
// route gone. Deployments and GroupAliases ask upstream with upstreamKey, the
// proxy the gateway forwards to, and stay nil without both.
func DefaultDeps(cfg *config.Config, reload func() (*config.Config, error), upstream *url.URL, upstreamKey string) Deps {
	w := routeWaiter{
		client:   &http.Client{Timeout: routeRequestTimeout},
		upstream: upstream, key: upstreamKey,
		every: routePollEvery, timeout: litellm.ProxyReadyTimeout,
	}
	d := Deps{
		Config:    reloadingConfig(cfg, reload),
		Inventory: localmodels.Inventory,
		Now:       time.Now,
		Start:     lifecycle.Start,
		Settle:    lifecycle.SettleStart,
		BeginStops: func(ctx context.Context, cfg *config.Config, entries []localmodels.Entry) StopBatcher {
			return lifecycle.BeginStops(ctx, cfg, entries)
		},
		SettleRoutes: func(ctx context.Context, out io.Writer, cfg *config.Config) {
			lifecycle.SettleRoutesTo(ctx, out, cfg)
			lifecycle.WaitPendingRoutes()
		},
		Routed:      w.wait,
		RoutedIDs:   w.ids,
		AliasListed: aliasListed,
		Rank: func(cfg *config.Config, join scores.Joiner, q candidates.Query) []candidates.Candidate {
			return candidates.Rank(cfg.Models, join, q)
		},
		Scoring:  defaultScoring,
		Profiles: defaultProfiles(),
		Spend:    realQuerySpend,
		Served:   realQueryServed,
		ProxyConfig: onHostConfig(upstream, func() error {
			env := litellm.LoadProxyEnv()
			if err := litellm.CheckProxyConfig(litellm.PairedConfigPath(), env); err != nil {
				return err
			}
			return litellm.CheckProxyPort(upstream, env)
		}),
	}
	if upstream != nil {
		if admin := litellm.AdminFromPair(upstream.String(), upstreamKey); admin != nil {
			d.Deployments, d.GroupAliases = admin.Deployments, admin.GroupAliases
		}
	}
	return d
}

// onHostConfig is the default ProxyConfig: check, once upstream, the LiteLLM
// the gateway forwards to, is known to be on this host. A proxy elsewhere would
// receive a local-only request whatever its routes say.
func onHostConfig(upstream *url.URL, check func() error) func() error {
	return func() error {
		if upstream == nil || !litellm.LoopbackBase(upstream.String()) {
			return errors.New("the LiteLLM proxy is not at a loopback address of this host")
		}
		return check()
	}
}

// aliasListed is the default AliasListed: one admin list of the proxy pair
// cfg names (litellm.AdminClient.RouteList, which never carries a param).
func aliasListed(ctx context.Context, cfg *config.Config, alias, target string) (bool, error) {
	admin := litellm.AdminFor(cfg)
	if admin == nil {
		return false, errors.New("the LiteLLM proxy pair is not set")
	}
	routes, err := admin.RouteList(ctx)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(routes, func(r litellm.ListedRoute) bool {
		return r.Kind == modelapi.KindAlias && r.Name == alias && r.Target == target
	}), nil
}

// realQuerySpend reads the spend log through the DSN litellm.DatabaseURL
// finds. The DSN is used here only; spend.Query's errors name no part of it.
func realQuerySpend(ctx context.Context, start, end time.Time) (spend.Result, error) {
	dsn, err := litellm.DatabaseURL()
	if err != nil {
		return spend.Result{}, err
	}
	return spend.Query(ctx, dsn, start, end)
}

// realQueryServed is realQuerySpend's twin for the usage endpoint: the same
// DSN rules, rows grouped by requested model group and served model.
func realQueryServed(ctx context.Context, start, end time.Time) ([]spend.ServedRow, error) {
	dsn, err := litellm.DatabaseURL()
	if err != nil {
		return nil, err
	}
	return spend.QueryServed(ctx, dsn, start, end)
}

// routeWaiter is the default Routed: it polls the gateway's model list. Its
// interval and timeout are fields so a test can shorten them.
type routeWaiter struct {
	client   *http.Client
	upstream *url.URL
	key      string
	every    time.Duration
	timeout  time.Duration
}

// wait polls until id is listed, the timeout passes (an error naming id and
// the last problem) or ctx ends (ctx's error).
func (w routeWaiter) wait(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	deadline := time.NewTimer(w.timeout)
	defer deadline.Stop()
	for {
		ok, err := w.listed(ctx, id)
		if ok {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		tick := time.NewTimer(w.every)
		select {
		case <-ctx.Done():
			tick.Stop()
			return ctx.Err()
		case <-deadline.C:
			tick.Stop()
			if err != nil {
				return fmt.Errorf("%s is not listed by the gateway after %s (last check: %w); check that the LiteLLM proxy answers, or run 'wt-model litellm restart'", id, w.timeout, err)
			}
			return fmt.Errorf("%s is not listed by the gateway after %s; check the LiteLLM routes with 'wt-model litellm list'", id, w.timeout)
		case <-tick.C:
		}
	}
}

// listed asks the gateway once whether it lists id.
func (w routeWaiter) listed(ctx context.Context, id string) (bool, error) {
	ids, err := w.ids(ctx)
	return ids[id], err
}

// ids asks the gateway once for every id it lists.
func (w routeWaiter) ids(ctx context.Context) (map[string]bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.upstream.JoinPath("v1", "models").String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+w.key)
	resp, err := w.client.Do(req)
	if err != nil {
		// url.Error repeats the request URL, an internal endpoint.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the gateway answered %s", resp.Status)
	}
	var body struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("the gateway model list could not be read: %w", err)
	}
	ids := make(map[string]bool, len(body.Data))
	for _, m := range body.Data {
		ids[m.ID] = true
	}
	return ids, nil
}

// syncBuffer is an io.Writer safe to write from the engine's restart
// goroutine while the job reads it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// withOutput appends what the engine printed to a failure message.
func withOutput(msg string, out *syncBuffer) string {
	if s := strings.TrimSpace(out.String()); s != "" {
		return msg + "\n" + s
	}
	return msg
}

func problem(code, msg string) modelapi.JobResult {
	return modelapi.JobResult{Error: &modelapi.Problem{Code: code, Message: msg}}
}

// fixedProblem is problem for a text that names only the job's own models and
// quotes nothing, so a local-only reader gets it as it is.
func fixedProblem(code, msg string) modelapi.JobResult {
	res := problem(code, msg)
	res.Error.LocalMessage = msg
	return res
}

// guarded turns a panic inside run into a failed result: a lifecycle panic
// must fail its job, not crash the daemon.
func guarded(run modeljobs.RunFunc) modeljobs.RunFunc {
	return func(ctx context.Context, step func(string)) (res modelapi.JobResult) {
		defer func() {
			if r := recover(); r != nil {
				res = problem(modelapi.CodeFailed, fmt.Sprintf("internal error: %v", r))
			}
		}()
		return run(ctx, step)
	}
}
