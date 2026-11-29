package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/agents"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
)

// launchRig points an app at a fake model server whose catalog holds one
// family-qwen row, in its isolated config home.
func launchRig(t *testing.T) (*app, *fakeModelServer) {
	t.Helper()
	f := newFakeModelServer(t, localRow("omlx/q", "running", "launch", nil))
	f.Rows[0].Family = "qwen"
	a := pointAtFake(t, f, "")
	a.hooks.newClient = fastModelClient
	return a, f
}

// remotePriceNote runs the remote launch path's PriceNote for a server
// whose catalog says pricing and whose clock runs skew from the real one,
// returning what it printed on stdout.
func remotePriceNote(t *testing.T, pricing *modelapi.Pricing, skew time.Duration) string {
	t.Helper()
	a, f := launchRig(t)
	f.Pricing, f.ClockSkew = pricing, skew
	ms, err := a.openModels(t.Context(), "x")
	if err != nil {
		t.Fatal(err)
	}
	note := remotePriceNoteFunc(t.Context(), ms)
	return captureFile(t, &os.Stdout, func() { note() })
}

// TestPriceNoticeFromCatalog proves the stale-pricing notice after a remote
// launch comes from the catalog's pricing member: a stamp older than a week
// prints once (the date it names and the cloud-sync advice), a fresh one and
// a catalog with no OpenRouter-priced model print nothing, and a priced
// catalog that was never refreshed says so.
func TestPriceNoticeFromCatalog(t *testing.T) {
	stamp := func(age time.Duration) *modelapi.Pricing {
		return &modelapi.Pricing{Updated: time.Now().Add(-age).UTC().Format(time.RFC3339)}
	}
	got := remotePriceNote(t, stamp(10*24*time.Hour), 0)
	want := agents.PriceNotice(time.Now().Add(-10*24*time.Hour).Truncate(time.Second), true, time.Now()) + "\n"
	if got != want || strings.Count(got, "cloud-sync") != 1 {
		t.Errorf("stale stamp printed %q, want %q", got, want)
	}
	if got := remotePriceNote(t, stamp(time.Hour), 0); got != "" {
		t.Errorf("fresh stamp printed %q", got)
	}
	if got := remotePriceNote(t, nil, 0); got != "" {
		t.Errorf("no OpenRouter-priced model printed %q", got)
	}
	if got := remotePriceNote(t, &modelapi.Pricing{}, 0); got != "wt: token pricing has never been refreshed — run 'wt-model cloud-sync'\n" {
		t.Errorf("never refreshed printed %q", got)
	}
}

// TestPriceNoticeUsesServerClock is R16 for the notice: the age of the stamp
// is measured on the server's clock. The server's clock runs 2 hours behind
// this machine's, and the stamp is 6 days 23 hours old by the server's clock
// (fresh) but 7 days 1 hour old by this machine's (stale): nothing prints.
// Run the other way round (the server's clock 2 hours ahead, the stamp 7 days
// 1 hour old by the server's), the notice prints though this machine thinks
// the stamp fresh. (The notice's threshold is seven days, so the figures are
// set around it; with a client-clock bug either run would give the other
// answer.)
func TestPriceNoticeUsesServerClock(t *testing.T) {
	skew := -2 * time.Hour
	serverNow := time.Now().Add(skew)
	fresh := &modelapi.Pricing{Updated: serverNow.Add(-(7*24*time.Hour - time.Hour)).UTC().Format(time.RFC3339)}
	if got := remotePriceNote(t, fresh, skew); got != "" {
		t.Errorf("stamp fresh on the server's clock printed %q", got)
	}
	skew = 2 * time.Hour
	serverNow = time.Now().Add(skew)
	stale := &modelapi.Pricing{Updated: serverNow.Add(-(7*24*time.Hour + time.Hour)).UTC().Format(time.RFC3339)}
	if got := remotePriceNote(t, stale, skew); !strings.Contains(got, "token pricing last refreshed") {
		t.Errorf("stamp stale on the server's clock printed %q", got)
	}
}

// TestRemoteLaunchPrintsThePriceNoticeAfterTheSummary proves the non-TUI
// remote launch wires the notice (runTail.PriceNote): a catalog whose pricing
// stamp is stale on the server's clock puts the notice on stdout after the
// summary, once; a fresh stamp prints none.
func TestRemoteLaunchPrintsThePriceNoticeAfterTheSummary(t *testing.T) {
	for name, tc := range map[string]struct {
		age  time.Duration
		want int
	}{"stale": {10 * 24 * time.Hour, 1}, "fresh": {time.Hour, 0}} {
		t.Run(name, func(t *testing.T) {
			r := newRemoteRig(t, localRow("omlx/q", "running", "launch", boolp(true)))
			r.f.Pricing = &modelapi.Pricing{Updated: time.Now().Add(-tc.age).UTC().Format(time.RFC3339)}
			var err error
			out := captureFile(t, &os.Stdout, func() {
				err = launchFilteredRemote(t.Context(), r.a, "claude", t.TempDir(), false, "", "", "", false, nil, "", false, nil)
			})
			if err != nil {
				t.Fatal(err)
			}
			if n := strings.Count(out, "token pricing last refreshed"); n != tc.want {
				t.Errorf("notice printed %d times, want %d:\n%s", n, tc.want, out)
			}
			if tc.want == 1 && !strings.HasSuffix(strings.TrimRight(out, "\n"), "run 'wt-model cloud-sync'") {
				t.Errorf("the notice is not last, after the summary:\n%s", out)
			}
		})
	}
}
