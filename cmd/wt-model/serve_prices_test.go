package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/cloudsync"
)

// hy3OnlyBody prices hy3, which timeOfDayRegistry holds with no cost, and
// leaves deepseek's schedule unreadable (it is warned about and left alone),
// so a refresh of that registry changes exactly one price.
const hy3OnlyBody = `{"data": [
	{"id": "deepseek/deepseek-v4-pro-0813", "pricing": {"prompt": "0.00000066", "completion": "0.00000198", "overrides": [
		{"utc_start": 0, "utc_end": 1200, "prompt": "0.00000132", "completion": "0.00000396"}
	]}},
	{"id": "tencent/hy3", "pricing": {"prompt": "0.000001", "completion": "0.000002"}}
]}`

// TestRefreshPricesAppliesThePlanAndSaysWhatChanged pins the scheduled
// refresh's good run: it takes the prices OpenRouter lists, writes them,
// syncs the routes once, and leaves one line in serve's log saying how many
// models and prices changed, plus the plan's own warning for the model whose
// schedule it could not read. Without that line a refresh that works is
// indistinguishable, in the LaunchAgent's log, from one that never ran.
func TestRefreshPricesAppliesThePlanAndSaysWhatChanged(t *testing.T) {
	h := testHost()
	path, cfg := cloudSyncHome(t, h, timeOfDayRegistry)
	synced := stubRouteSync(h, "")
	stubCloudFetch(t, h, map[string]string{cloudsync.OpenRouterModelsURL: hy3OnlyBody})
	var log bytes.Buffer
	h.refreshPrices(context.Background(), cfg, &log)
	const want = "wt-model: price refresh: openrouter: warning: Could not use OpenRouter's time-of-day pricing for openrouter/deepseek--deepseek-v4-pro-0813: its windows do not cover the whole week\n" +
		"wt-model: price refresh: refreshed 1 model(s); 1 price(s) changed\n"
	if log.String() != want {
		t.Errorf("log:\n%s\nwant:\n%s", log.String(), want)
	}
	if *synced != 1 {
		t.Errorf("the routes were synced %d time(s), want once", *synced)
	}
	if !strings.Contains(mustRead(t, path), "input_price_per_million = 1.0\noutput_price_per_million = 2.0\n") {
		t.Errorf("hy3's price was not written:\n%s", mustRead(t, path))
	}
}

// TestRefreshPricesWithNothingNewIsOneQuietLine pins the common run: the
// prices are already what OpenRouter lists, so the refresh changes nothing,
// syncs no route (a sync can restart the proxy under running agents) and
// says so in one line. A refresh every few hours must not print a plan each
// time.
func TestRefreshPricesWithNothingNewIsOneQuietLine(t *testing.T) {
	h := testHost()
	path, cfg := cloudSyncHome(t, h, vanishedRegistry())
	synced := stubRouteSync(h, "")
	stubCloudFetch(t, h, map[string]string{cloudsync.OpenRouterModelsURL: healthyOpenRouterBody()})
	var log bytes.Buffer
	h.refreshPrices(context.Background(), cfg, &log)
	// The first run stamps the model even when no price moved; read what
	// that left, then run again: the second run is the quiet one.
	log.Reset()
	before := mustRead(t, path)
	h.refreshPrices(context.Background(), cfg, &log)
	if !strings.HasSuffix(log.String(), "refreshed 1 model(s); 0 price(s) changed\n") || strings.Count(log.String(), "\n") != 1 {
		t.Errorf("log:\n%s\nwant one line ending in the zero-change summary", log.String())
	}
	if *synced != 0 {
		t.Errorf("the routes were synced %d time(s) for runs that changed no price", *synced)
	}
	if got := mustRead(t, path); !strings.Contains(got, "pricing_updated_at") || got == "" || before == "" {
		t.Errorf("the registry holds no refresh stamp:\n%s", got)
	}
}

// TestRefreshPricesNeverRemovesAModel pins the line the unattended refresh
// must not cross: a model that left OpenRouter's list is a removal, a removal
// needs a person's approval (the digest of a reviewed dry run), and the
// refresh has none to give. The run is refused whole, the registry and the
// routes stay as they were, and the log names the command that shows the
// removal, so the refusal is seen rather than silently repeated every cycle.
func TestRefreshPricesNeverRemovesAModel(t *testing.T) {
	h := testHost()
	path, cfg := cloudSyncHome(t, h, vanishedRegistry("old"))
	before := mustRead(t, path)
	synced := stubRouteSync(h, "")
	stubCloudFetch(t, h, map[string]string{cloudsync.OpenRouterModelsURL: healthyOpenRouterBody()})
	var log bytes.Buffer
	h.refreshPrices(context.Background(), cfg, &log)
	for _, want := range []string{
		"wt-model: price refresh: openrouter: error: ",
		"Nothing was changed by the openrouter flow.",
		"wt-model: price refresh: not applied: the openrouter flow changed nothing: removals not approved; review it with `wt-model cloud-sync --only openrouter --dry-run`\n",
	} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, log.String())
		}
	}
	if mustRead(t, path) != before {
		t.Error("the refused refresh changed the registry")
	}
	if *synced != 0 {
		t.Errorf("the routes were synced %d time(s) after a refused refresh", *synced)
	}
}

// TestRefreshPricesSaysWhenOpenRouterCannotBeRead pins a failed fetch: the
// log says the refresh did not apply and why, the registry is untouched, and
// the only page asked for is OpenRouter's list. The ollama flow has no
// prices-only mode, so the unattended refresh must never reach for its page.
func TestRefreshPricesSaysWhenOpenRouterCannotBeRead(t *testing.T) {
	h := testHost()
	path, cfg := cloudSyncHome(t, h, timeOfDayRegistry)
	before := mustRead(t, path)
	synced := stubRouteSync(h, "")
	rec := stubCloudFetch(t, h, map[string]string{})
	var log bytes.Buffer
	h.refreshPrices(context.Background(), cfg, &log)
	if !strings.Contains(log.String(), "could not read OpenRouter's prices: HTTP 404; no price was changed") ||
		!strings.Contains(log.String(), "wt-model: price refresh: not applied: ") {
		t.Errorf("log:\n%s\nwant the fetch failure and the not-applied line", log.String())
	}
	if mustRead(t, path) != before || *synced != 0 {
		t.Errorf("a failed fetch changed the registry or synced routes (%d)", *synced)
	}
	if urls := rec.all(); len(urls) != 1 || urls[0] != cloudsync.OpenRouterModelsURL {
		t.Errorf("fetched %q, want only OpenRouter's model list", urls)
	}
}

// TestRefreshPricesWithNoOpenRouterModelFetchesNothing pins that a registry
// with no OpenRouter-priced model costs the network nothing: the scheduled
// task is safe to leave on for a machine that has since stopped using
// OpenRouter.
func TestRefreshPricesWithNoOpenRouterModelFetchesNothing(t *testing.T) {
	h := testHost()
	_, cfg := cloudSyncHome(t, h, minimalRegistry)
	stubRouteSync(h, "")
	rec := stubCloudFetch(t, h, map[string]string{})
	var log bytes.Buffer
	h.refreshPrices(context.Background(), cfg, &log)
	if len(rec.all()) != 0 {
		t.Errorf("fetched %q for a registry with no OpenRouter model", rec.all())
	}
	if want := "wt-model: price refresh: no OpenRouter-priced model in the registry; nothing to refresh\n"; log.String() != want {
		t.Errorf("log %q, want %q", log.String(), want)
	}
}

// TestWatchPriceRefreshRunsOnItsScheduleAndStopsWithItsContext pins the
// loop: the first run waits `first`, the later ones `every`, one at a time,
// and cancelling the context ends the loop even while it waits, so serve's
// shutdown never hangs on it.
func TestWatchPriceRefreshRunsOnItsScheduleAndStopsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var runs, overlap atomic.Int32
	ran := make(chan struct{}, 8)
	done := make(chan struct{})
	go func() {
		defer close(done)
		watchPriceRefresh(ctx, time.Millisecond, 2*time.Millisecond, func(context.Context) {
			if overlap.Add(1) != 1 {
				t.Error("two refreshes ran at once")
			}
			time.Sleep(3 * time.Millisecond)
			overlap.Add(-1)
			runs.Add(1)
			ran <- struct{}{}
		})
	}()
	for range 3 {
		select {
		case <-ran:
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d refresh(es) ran", runs.Load())
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the loop did not stop after its context was cancelled")
	}
}

// TestWatchPriceRefreshDoesNotRunBeforeItsFirstDelay pins that a serve that
// stops before the first delay is over never starts a refresh: a restart
// loop (KeepAlive) must not fetch OpenRouter's list on every attempt.
func TestWatchPriceRefreshDoesNotRunBeforeItsFirstDelay(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var runs atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		watchPriceRefresh(ctx, time.Hour, time.Hour, func(context.Context) { runs.Add(1) })
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the loop did not stop")
	}
	if runs.Load() != 0 {
		t.Errorf("%d refresh(es) ran before the first delay", runs.Load())
	}
}

// TestServeRunsTheConfiguredPriceRefresh pins the wiring end to end: a
// [cloud_sync] price_refresh in the wt-model home makes `wt-model serve` say
// so after its announce line and run the refresh on schedule, through the
// host's own fetch (the stub here), and a serve with no such key fetches
// nothing at all. The opt-in is the point: nobody's machine starts calling
// OpenRouter because it was upgraded.
func TestServeRunsTheConfiguredPriceRefresh(t *testing.T) {
	seedProxyHome(t, "http://127.0.0.1:4000", "sk-test", 0o600)
	if err := os.WriteFile(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "local-ai", "registry.toml"), []byte(timeOfDayRegistry), 0o600); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "wt-model", "config.toml")
	body, err := os.ReadFile(home)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(home, append(body, []byte("\n[cloud_sync]\nprice_refresh = \"6h\"\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	h := testHost()
	synced := stubRouteSync(h, "")
	rec := stubCloudFetch(t, h, map[string]string{cloudsync.OpenRouterModelsURL: hy3OnlyBody})
	rt := testRuntime(t)
	rt.PriceRefreshFirst = 5 * time.Millisecond
	readErr, _, stop := serveUntilListeningOn(t, h, rt, writeToken(t, 0o600))
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(readErr(), "price refresh: refreshed 1 model(s); 1 price(s) changed") {
		if time.Now().After(deadline) {
			_ = stop()
			t.Fatalf("serve never logged a refresh; stderr:\n%s", readErr())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := stop(); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("serve: %v", err)
	}
	if !strings.Contains(readErr(), "wt-model: refreshing OpenRouter prices every 6h0m0s") {
		t.Errorf("serve did not announce the schedule:\n%s", readErr())
	}
	if urls := rec.all(); len(urls) == 0 || urls[0] != cloudsync.OpenRouterModelsURL {
		t.Errorf("fetched %q, want OpenRouter's model list", urls)
	}
	if *synced != 1 {
		t.Errorf("the routes were synced %d time(s), want once", *synced)
	}
}

// TestServeWithoutTheKeyNeverRefreshesPrices pins the default: no
// [cloud_sync] table, no fetch and no schedule line, however short the
// runtime's first delay is.
func TestServeWithoutTheKeyNeverRefreshesPrices(t *testing.T) {
	seedProxyHome(t, "http://127.0.0.1:4000", "sk-test", 0o600)
	h := testHost()
	rec := stubCloudFetch(t, h, map[string]string{cloudsync.OpenRouterModelsURL: hy3OnlyBody})
	rt := testRuntime(t)
	rt.PriceRefreshFirst = time.Millisecond
	readErr, _, stop := serveUntilListeningOn(t, h, rt, writeToken(t, 0o600))
	time.Sleep(200 * time.Millisecond)
	_ = stop()
	if len(rec.all()) != 0 || strings.Contains(readErr(), "price refresh") || strings.Contains(readErr(), "refreshing OpenRouter prices") {
		t.Errorf("serve with no [cloud_sync] key fetched %q and logged:\n%s", rec.all(), readErr())
	}
}

// TestRefreshPricesSaysWhenOpenRouterListLooksTruncated pins that the plan's
// "no removals are planned" explanation reaches serve's log: the run goes on,
// but a short list is a signal an operator reading the log must be able to see.
func TestRefreshPricesSaysWhenOpenRouterListLooksTruncated(t *testing.T) {
	h := testHost()
	_, cfg := cloudSyncHome(t, h, vanishedRegistry("old"))
	stubRouteSync(h, "")
	stubCloudFetch(t, h, map[string]string{cloudsync.OpenRouterModelsURL: `{"data": [{"id": "vendor/gpt", "pricing": {"prompt": "0.0000025", "completion": "0.00001"}}]}`})
	var log bytes.Buffer
	h.refreshPrices(context.Background(), cfg, &log)
	if !strings.Contains(log.String(), "wt-model: price refresh: OpenRouter's list has 1 models (fewer than 20), so no removals are planned\n") {
		t.Errorf("log lacks the withheld-removals line:\n%s", log.String())
	}
}

// TestRefreshPricesCutShortByShutdownIsNotARefusal pins that a run whose
// context ended is logged as stopped, not as a refusal that sends the reader
// to review a plan.
func TestRefreshPricesCutShortByShutdownIsNotARefusal(t *testing.T) {
	h := testHost()
	_, cfg := cloudSyncHome(t, h, vanishedRegistry())
	stubRouteSync(h, "")
	h.cloudFetch = func(ctx context.Context, url string) ([]byte, error) { return nil, ctx.Err() }
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var log bytes.Buffer
	h.refreshPrices(ctx, cfg, &log)
	if strings.Contains(log.String(), "review it with") {
		t.Errorf("a shutdown was logged as a refusal:\n%s", log.String())
	}
}
