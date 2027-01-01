package modelserver

import (
	"context"
	"time"

	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/lifecycle"
	"github.com/ohanaverse/wt/internal/localmodels"
	"github.com/ohanaverse/wt/internal/modelapi"
	"github.com/ohanaverse/wt/internal/modeljobs"
	"github.com/ohanaverse/wt/internal/sessionreg"
)

// jobAutoStop is the kind of the jobs the auto-stopper submits.
const jobAutoStop = "auto-stop"

// AutoStopper stops local models no live session has used for Grace. It only
// considers models some session registered (Sessions.Seen), so a cloud model
// or a model started by hand with no session is never touched. A seen model
// that is not running is forgotten once it is idle past Grace, so a later
// start by hand (or by llmbench) with no session is left alone too.
type AutoStopper struct {
	Deps     Deps
	Sessions *sessionreg.Registry
	Grace    time.Duration
	Jobs     *modeljobs.Manager
	// Wrap, when set, wraps each stop job: the server drops what it cached
	// about LiteLLM's routes when the job ends.
	Wrap func(modeljobs.RunFunc) modeljobs.RunFunc
}

// Tick runs one scan. A model is stopped when it is running locally in a
// fresh inventory whose probe of its family is trusted, no live session uses
// it (family-wide on an Exclusive provider), its idle clock is at least Grace old and no job for it is queued
// or running. The stop is an ordinary StopJob without ConfirmInUse, so a
// session that registers between the scan and the job still blocks it.
//
// The config is loaded first, so every session read of the scan expands
// aliases (a client session on an alias uses its local target) from it.
func (a *AutoStopper) Tick(ctx context.Context) {
	cfg := a.Deps.Config()
	seen := a.Sessions.Seen()
	if len(seen) == 0 || ctx.Err() != nil {
		return
	}
	snap := a.Deps.Inventory(cfg)
	now := a.Deps.Now()
	for _, id := range seen {
		en, ok := runningEntry(snap, id)
		if !ok {
			a.forgetIdle(cfg, snap, id, now)
			continue
		}
		if !lifecycle.CanStop(en.ProviderID) {
			continue
		}
		// An untrusted probe would make StopJob refuse; skip the model
		// instead of submitting a failing job on every scan.
		if !lifecycle.ProbeTrusted(snap, localmodels.Family(en.ProviderID)) {
			continue
		}
		if len(stopBlockers(cfg, a.Sessions, en)) > 0 {
			continue
		}
		since, seenOK := a.Sessions.IdleSince(id)
		if !seenOK || now.Sub(since) < a.Grace {
			continue
		}
		if pendingStart(cfg, a.Jobs, id) {
			continue
		}
		run := a.Deps.StopJob(modelapi.StopRequest{Model: id}, a.Sessions)
		if a.Wrap != nil {
			run = a.Wrap(run)
		}
		a.Jobs.Submit(jobAutoStop, id, run)
	}
}

// forgetIdle forgets a seen model a fresh inventory shows not running, when
// no live session uses it, no job for it is queued or running and its idle
// clock is at least Grace old. A model whose family's probe is not trusted
// is kept: "not running" may only mean the probe failed. A model with a job
// pending is kept too: the client registers before it asks for a start, but
// that session lapses after its TTL while the job may still be waiting, and
// a model forgotten then starts unseen (Touch does not bring a forgotten
// model back) and is never auto-stopped — the same job check the stop path
// above makes. An alias (never running itself) is forgotten by the same
// rules; Forget then carries its idle clock to its local target.
func (a *AutoStopper) forgetIdle(cfg *config.Config, snap localmodels.Snapshot, id string, now time.Time) {
	if fam := localmodels.ModelFamily(cfg, id); fam != "" && !lifecycle.ProbeTrusted(snap, fam) {
		return
	}
	if len(a.Sessions.Users(id)) > 0 {
		return
	}
	// An alias's start is keyed by its single local target (startKey), or by
	// its own id when it has several (#690).
	if pendingStart(cfg, a.Jobs, id) {
		return
	}
	if since, ok := a.Sessions.IdleSince(id); !ok || now.Sub(since) < a.Grace {
		return
	}
	a.Sessions.Forget(id)
}

// Run calls Tick every interval until ctx is cancelled.
func (a *AutoStopper) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			a.Tick(ctx)
		}
	}
}
