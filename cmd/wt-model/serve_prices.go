package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
)

// priceRefreshFirstDelay is how long a serve that has a price refresh
// configured waits before the first one. Long enough that the start route
// sync (up to 90 s waiting for the proxy at login) is done and a restart
// loop does not fetch on every attempt; short enough that a serve restarted
// daily still refreshes daily.
const priceRefreshFirstDelay = 2 * time.Minute

// priceRefreshReview is the command the log names when a refresh was
// refused: the dry run prints the plan, the removals and the digest to
// approve.
const priceRefreshReview = "wt-model cloud-sync --only openrouter --dry-run"

// watchPriceRefresh runs run after `first`, then every `every`, one run at a
// time, until ctx ends. A run that takes longer than `every` delays the next
// one rather than overlapping it. A context cancelled while it waits ends it
// at once, so serve's shutdown never waits out an interval.
func watchPriceRefresh(ctx context.Context, first, every time.Duration, run func(context.Context)) {
	timer := time.NewTimer(first)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		run(ctx)
		timer.Reset(every)
	}
}

// refreshPrices is one scheduled price refresh: the OpenRouter flow of
// `wt-model cloud-sync`, applied without asking, and nothing else. It
// reuses that command's plan, gate, write and route sync, so what the
// schedule does is what `wt-model cloud-sync --only openrouter --yes` does:
//
//   - only OpenRouter's list is read; the ollama flow has no prices-only
//     mode and is never run unattended;
//   - no approval is given for a removal, so a plan that removes a model
//     (one that left OpenRouter's list) is refused whole, with nothing
//     written, until a person reviews it with the dry run;
//   - the routes are synced only when a price changed.
//
// Everything it has to say goes to errOut (serve's log) as one line per fact,
// prefixed "wt-model: price refresh: ", and a refusal names the command that
// shows why. It never returns an error: the next run is the retry.
func (h *host) refreshPrices(ctx context.Context, cfg *config.Config, errOut io.Writer) {
	const prefix = "wt-model: price refresh: "
	say := func(format string, args ...any) { fmt.Fprintf(errOut, prefix+format+"\n", args...) }

	var out, errs bytes.Buffer
	err := h.runCloudSync(ctx, &out, &errs, cfg, cloudSyncOpts{openrouter: true, yes: true})

	said := false
	for _, line := range outputLines(errs.String()) {
		say("%s", line)
	}
	for _, line := range outputLines(out.String()) {
		switch {
		case strings.HasPrefix(line, "openrouter: refreshed "), strings.HasPrefix(line, "openrouter: no "):
			say("%s", strings.TrimPrefix(line, "openrouter: "))
			said = true
		case strings.HasPrefix(line, "openrouter: OpenRouter's list has "):
			// plan.Withheld: the list looks truncated, so no removal was
			// planned. The run goes on, but the log must say it was degraded.
			say("%s", strings.TrimPrefix(line, "openrouter: "))
		case strings.Contains(line, ": warning: "), strings.HasPrefix(line, "routes:"):
			say("%s", line)
		}
	}
	if err != nil && ctx.Err() != nil {
		// Serve is shutting down: the run was cut short, not refused, and
		// the next start's refresh is its retry.
		say("stopped: serve is shutting down (%s)", strings.TrimPrefix(err.Error(), "cloud-sync: "))
		return
	}
	if err != nil {
		say("not applied: %s; review it with `%s`", strings.TrimPrefix(err.Error(), "cloud-sync: "), priceRefreshReview)
		return
	}
	if !said {
		say("no price changed")
	}
}

// outputLines is text split into its non-empty lines.
func outputLines(text string) []string {
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	return lines
}
