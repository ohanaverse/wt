package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/agents"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelclient"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelping"
	"github.com/ohanaverse/local-ai-setup/wt/internal/themes"
	"github.com/ohanaverse/local-ai-setup/wt/internal/usage"
)

// fakeModels is a ModelClient that answers from memory: no network, no port.
// catErrs are returned one per Catalog call, then the catalog is answered.
type fakeModels struct {
	mu       sync.Mutex
	cat      modelapi.Catalog
	catErrs  []error
	catCalls int

	resolveRow modelapi.Row
	resolveErr error
	resolved   []string

	// subOff is what SubscriptionOff answers: decision 2's message while the
	// server's ping lacks the passthrough, "" otherwise.
	subOff string

	// startFn scripts RunStart: n is the 1-based call number. nil fails the
	// start.
	startFn func(ctx context.Context, n int, req modelapi.StartRequest, prog modelclient.Progress) (modelapi.JobStatus, error)
	starts  []modelapi.StartRequest
	// cancelled are the job ids CancelJob was asked for.
	cancelled []string
	// onCancel, when set, runs after CancelJob records its id.
	onCancel func(string)
	// cancelErr is what CancelJob answers (the server refusing the cancel).
	cancelErr error
	// answerers are the Answerer each RunStart call was handed.
	answerers []modelclient.Answerer
	// registerBlock, when set, holds the client session's first register
	// until it is closed or the register's context is cancelled.
	registerBlock chan struct{}
	// registerErr is what the client session's first register returns.
	registerErr error
	// log is every start, cancel and client session call, in order:
	// "register a,b", "add x", "remove x", "end", "start x", "cancel j";
	// and "catalog" for each Catalog call while logCatalog is set.
	log        []string
	logCatalog bool
	// gw is what Gateway answers: the zero gateway unless a test names one.
	gw agents.Gateway
}

func (f *fakeModels) record(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, s)
}

// calls in order, a copy.
func (f *fakeModels) history() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.log)
}

func (f *fakeModels) startReqs() []modelapi.StartRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.starts)
}

func (f *fakeModels) cancels() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.cancelled)
}

// fakeSession is a ClientSession that writes its calls to its fake's log.
type fakeSession struct {
	f      *fakeModels
	models []string
}

func (s *fakeSession) Start(ctx context.Context) error {
	s.f.mu.Lock()
	block := s.f.registerBlock
	s.f.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			s.f.record("register cancelled")
			return ctx.Err()
		}
	}
	s.f.record("register " + strings.Join(s.models, ","))
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	return s.f.registerErr
}
func (s *fakeSession) Add(_ context.Context, ids ...string) error {
	s.f.record("add " + strings.Join(ids, ","))
	return nil
}
func (s *fakeSession) Remove(_ context.Context, id string) error {
	s.f.record("remove " + id)
	return nil
}
func (s *fakeSession) End(context.Context) error {
	s.f.record("end")
	return nil
}

func (f *fakeModels) Catalog(context.Context) (modelapi.Catalog, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.catCalls++
	if f.logCatalog {
		f.log = append(f.log, "catalog")
	}
	if len(f.catErrs) > 0 {
		err := f.catErrs[0]
		f.catErrs = f.catErrs[1:]
		return modelapi.Catalog{}, err
	}
	return f.cat, nil
}

func (f *fakeModels) Resolve(_ context.Context, id string) (modelapi.Row, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolved = append(f.resolved, id)
	if f.resolveRow.ID == "" && f.resolveErr == nil {
		// No scripted answer: the catalog's own row, or the server's
		// unknown-model refusal.
		for _, r := range f.cat.Rows {
			if r.ID == id {
				return r, nil
			}
		}
		return modelapi.Row{}, &modelclient.UnknownModelError{Message: fmt.Sprintf("unknown model %q", id)}
	}
	return f.resolveRow, f.resolveErr
}

func (f *fakeModels) RunStart(ctx context.Context, req modelapi.StartRequest, ans modelclient.Answerer, prog modelclient.Progress) (modelapi.JobStatus, error) {
	f.record("start " + req.Model)
	f.mu.Lock()
	f.starts = append(f.starts, req)
	f.answerers = append(f.answerers, ans)
	n, fn := len(f.starts), f.startFn
	f.mu.Unlock()
	if fn == nil {
		return modelapi.JobStatus{}, errors.New("RunStart is not scripted in this test")
	}
	return fn(ctx, n, req, prog)
}
func (f *fakeModels) CancelJob(_ context.Context, id string) error {
	f.record("cancel " + id)
	f.mu.Lock()
	f.cancelled = append(f.cancelled, id)
	hook, err := f.onCancel, f.cancelErr
	f.mu.Unlock()
	if hook != nil {
		hook(id)
	}
	return err
}
func (f *fakeModels) NewSession(models []string, _ modelclient.SessionOptions) ClientSession {
	return &fakeSession{f: f, models: slices.Clone(models)}
}
func (f *fakeModels) SubscriptionOff(context.Context) string { return f.subOff }
func (f *fakeModels) Gateway() agents.Gateway                { return f.gw }
func (f *fakeModels) Now() time.Time                         { return time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC) }

func (f *fakeModels) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.catCalls
}

// wireRow is a catalog row a test edits.
func wireRow(id, family string, mut func(*modelapi.Row)) modelapi.Row {
	prov, name, _ := strings.Cut(id, "/")
	r := modelapi.Row{
		ID: id, GatewayID: id, ProviderID: prov, ModelName: name, Family: family,
		Location: "cloud", Tags: []string{"code"}, Registered: true,
		State: modelapi.StateRunning, Action: modelapi.ActionLaunch,
	}
	if mut != nil {
		mut(&r)
	}
	return r
}

// remoteConfig is the session config the picker reads: one agent that takes
// every provider, and the default tag the header names.
func remoteConfig() *config.Config {
	return &config.Config{DefaultTag: "code", Agents: []config.Agent{{Name: "claude", Synthesized: true}}}
}

// remoteModel is the picker on the agent screen with the server fake attached,
// ready for the user's Enter on the claude row (enterModelPhaseForAgent).
func remoteModel(t *testing.T, f *fakeModels, width, height int) model {
	t.Helper()
	tempStateDir(t)
	stubUsageStore(t)
	return model{
		cfg: remoteConfig(), client: f, theme: themes.Default, agent: "claude", phase: phaseAgent,
		width: width, height: height,
	}
}

// settle runs cmd and feeds its message back through Update, once.
func settle(t *testing.T, m model, cmd tea.Cmd) model {
	t.Helper()
	if cmd == nil {
		t.Fatal("no command to run")
	}
	next, _ := updateMsg(m, cmd())
	return next
}

func plain(m model) string { return ansi.Strip(m.View()) }

func smallCatalog() modelapi.Catalog {
	return modelapi.Catalog{Schema: 1, Generated: "2026-11-16T12:00:00Z", Rows: []modelapi.Row{
		wireRow("openrouter/glm-5.3", "glm", func(r *modelapi.Row) { r.Order = 1; r.Price = &modelapi.Price{Input: f64(0.5), Output: f64(2)} }),
		wireRow("openrouter/kimi-3", "kimi", func(r *modelapi.Row) { r.Order = 2 }),
	}}
}

// TestModelPhaseFetchesInACommand pins T12: entering the model phase on the
// API path only returns a command and shows a loading screen. The catalog is
// asked for inside that command, never in Update, and ctrl+c leaves the
// loading screen.
func TestModelPhaseFetchesInACommand(t *testing.T) {
	f := &fakeModels{cat: smallCatalog()}
	m := remoteModel(t, f, 80, 24)
	m, cmd := m.enterModelPhaseForAgent()
	if f.calls() != 0 {
		t.Fatalf("Catalog was called %d times inside Update, want 0", f.calls())
	}
	if cmd == nil || m.phase != phaseCatalog {
		t.Fatalf("phase = %v, cmd nil = %v: want the loading phase and a fetch command", m.phase, cmd == nil)
	}
	if !strings.Contains(plain(m), "loading") {
		t.Errorf("loading view = %q, want it to say loading", plain(m))
	}
	if _, quit := updateMsg(m, tea.KeyMsg{Type: tea.KeyCtrlC}); quit == nil || quit() != tea.Quit() {
		t.Errorf("ctrl+c while loading did not quit")
	}
	m = settle(t, m, cmd)
	if f.calls() != 1 || m.phase != phaseModel {
		t.Fatalf("after the fetch: %d catalog calls, phase %v, want 1 and the table", f.calls(), m.phase)
	}
	if got := len(m.models.Items()); got != 2 {
		t.Errorf("table has %d rows, want 2", got)
	}
}

// TestLoadingAndFetchErrorViewsFit40x12 holds L13 for the two screens this
// task adds: the loading view and the failed-fetch view, with an error as long
// as a real server error, fit the smallest terminal.
func TestLoadingAndFetchErrorViewsFit40x12(t *testing.T) {
	for _, size := range [][2]int{{40, 12}, {80, 24}, {40, 5}} {
		loading, failed := catalogScreens(t, size[0], size[1])
		assertFits(t, "loading", loading, size[0], size[1])
		assertFits(t, "fetch failed", failed, size[0], size[1])
	}
	_, failed := catalogScreens(t, 40, 12)
	if !strings.Contains(ansi.Strip(failed), "F retry") {
		t.Errorf("failed view = %q, want the F retry hint", ansi.Strip(failed))
	}
}

// catalogScreens is the loading view and the failed-fetch view at a size.
func catalogScreens(t *testing.T, width, height int) (loading, failed string) {
	t.Helper()
	long := errors.New("model server at http://127.0.0.1:8099 is not reachable (connection refused) — start it with 'wt-model serve --listen 127.0.0.1:8099 --token-file PATH', or fix url under [model-server] in config.toml")
	f := &fakeModels{cat: smallCatalog(), catErrs: []error{long}}
	m := remoteModel(t, f, width, height)
	m, cmd := m.enterModelPhaseForAgent()
	m = resized(t, m, width, height)
	loading = m.View()
	m = settle(t, m, cmd)
	return loading, m.View()
}

// TestCatalogFetchFailureShowsStatusAndRetries pins T10 and T5: a failed fetch
// is an `error: ` status with the server's text, the keys that act are named
// only while it shows, and F fetches again and shows the table.
func TestCatalogFetchFailureShowsStatusAndRetries(t *testing.T) {
	f := &fakeModels{cat: smallCatalog(), catErrs: []error{errors.New("model server at http://x:1 is not reachable (refused) — start it with 'wt-model serve'")}}
	m := remoteModel(t, f, 80, 24)
	m, cmd := m.enterModelPhaseForAgent()
	if strings.Contains(plain(m), "F retry") {
		t.Errorf("loading footer = %q, must not offer F retry yet", plain(m))
	}
	m = settle(t, m, cmd)
	if m.phase != phaseCatalog || !strings.HasPrefix(m.status, "error: ") {
		t.Fatalf("phase %v, status %q: want the failed fetch to stay on its screen with an error: status", m.phase, m.status)
	}
	for _, want := range []string{"not reachable", "wt-model serve", "F retry"} {
		if !strings.Contains(plain(m), want) {
			t.Errorf("failed view = %q, want %q", plain(m), want)
		}
	}
	// Keys that do nothing here do not clear the failure.
	m, _ = updateMsg(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
	if !strings.HasPrefix(m.status, "error: ") {
		t.Fatalf("a stray key cleared the failure: %q", m.status)
	}
	m, cmd = updateMsg(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("F")})
	if cmd == nil || strings.Contains(plain(m), "F retry") {
		t.Fatalf("F: cmd nil = %v, view %q: want a fetch and no retry hint while it runs", cmd == nil, plain(m))
	}
	if f.calls() != 1 {
		t.Fatalf("Catalog was called inside Update: %d calls", f.calls())
	}
	m = settle(t, m, cmd)
	if f.calls() != 2 || m.phase != phaseModel || m.status != "" {
		t.Fatalf("after retry: %d calls, phase %v, status %q, want the table", f.calls(), m.phase, m.status)
	}
	if strings.Contains(plain(m), "F retry") {
		t.Errorf("the table footer offers F retry with nothing failed: %q", plain(m))
	}
}

// TestWireTableRowsSortsAnAliasIntoItsBand pins that an alias row built the
// real way (wireTableRows over the server's catalog rows, which sets Wire) is
// recognised by its wire Kind and sorts ahead of a model with a far higher
// score; hand-built rows alone would not catch a detection that reads a field
// only a test sets.
func TestWireTableRowsSortsAnAliasIntoItsBand(t *testing.T) {
	rows := []modelapi.Row{
		wireRow("openrouter/top", "top", func(r *modelapi.Row) { r.ScoreDisplay, r.ScoreSort, r.ScoreRated = "S90", f64(90), true }),
		wireRow("alias/group", "alias", func(r *modelapi.Row) { r.Kind = modelapi.KindAlias }),
	}
	tr := wireTableRows(rows, time.Time{})
	sortRows(tr)
	assertOrder(t, tr, "alias/group,openrouter/top")
}

// TestTableRowsFromWire pins what a wire row draws: the price the server
// stated and its `~` marker with the cost legend, the TIER cell from the
// scorer's score_display (a rated code and score, or an unrated bare score), the native band first, and the in-use digit from the
// server's client session count.
func TestTableRowsFromWire(t *testing.T) {
	at := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	rows := []modelapi.Row{
		wireRow("openrouter/zeta", "zeta", func(r *modelapi.Row) {
			r.ScoreDisplay, r.ScoreSort, r.ScoreLabel, r.ScoreRated = "S44", f64(44), "standard", true
			r.Price = &modelapi.Price{Input: f64(0.5), Cache: f64(0.1), Output: f64(2), TimePriced: true}
			r.Sessions = 3
		}),
		wireRow("openrouter/alpha", "alpha", func(r *modelapi.Row) { r.ScoreDisplay, r.ScoreSort = "61", f64(61) }),
		wireRow("claude/sonnet", "claude", func(r *modelapi.Row) { r.Native = true; r.Location = "native" }),
		wireRow("openrouter/none", "none", nil),
	}
	tr := wireTableRows(rows, at)
	sortRows(tr)
	refs := map[string]int{}
	for _, r := range tr {
		refs[r.Model.ID] = r.Wire.Sessions
	}
	tbl := renderTable(tr, "claude", refs, "")
	var ids []string
	for _, it := range tbl.items {
		ids = append(ids, it.model.ID)
	}
	if ids[0] != "claude/sonnet" {
		t.Errorf("order = %v, want the native model first", ids)
	}
	line := func(id string) string {
		for _, it := range tbl.items {
			if it.model.ID == id {
				return ansi.Strip(it.Title())
			}
		}
		t.Fatalf("no row %s", id)
		return ""
	}
	zeta := line("openrouter/zeta")
	for _, want := range []string{"S44", " 0.5000", " 2.0000~", "3 "} {
		if !strings.Contains(zeta, want) {
			t.Errorf("zeta row = %q, want %q", zeta, want)
		}
	}
	if !strings.HasPrefix(zeta, "3 ") {
		t.Errorf("zeta row = %q, want the in-use digit 3 first", zeta)
	}
	if !strings.Contains(tbl.header, "COST (~ varies by time)") {
		t.Errorf("header = %q, want the cost legend for a time-priced row", tbl.header)
	}
	alpha := line("openrouter/alpha")
	if !strings.Contains(alpha, "61") || strings.Contains(alpha, "S61") {
		t.Errorf("alpha row = %q, want the bare score 61 the scorer displays for an unrated row", alpha)
	}
	if none := line("openrouter/none"); strings.Contains(none, "~") {
		t.Errorf("none row = %q, want no price mark", none)
	}
	if strings.Index(zeta, "~") < 0 || strings.Contains(alpha, "~") {
		t.Errorf("only the time-priced row carries ~: zeta %q alpha %q", zeta, alpha)
	}
}

// TestInUseDigitComesThroughTheRealFetchCommand pins the in-use digit on the
// path the user takes: the server's catalog row carries `sessions`, the fetch
// command builds the table, and the row draws the count as its first cell.
// TestTableRowsFromWire only checks wireTableRows and renderTable, which would
// still pass if the fetch dropped the count.
func TestInUseDigitComesThroughTheRealFetchCommand(t *testing.T) {
	f := &fakeModels{cat: modelapi.Catalog{Schema: 1, Generated: "2026-11-16T12:00:00Z", Rows: []modelapi.Row{
		wireRow("openrouter/busy", "busy", func(r *modelapi.Row) { r.Order = 1; r.Sessions = 3 }),
		wireRow("openrouter/idle", "idle", func(r *modelapi.Row) { r.Order = 2 }),
	}}}
	m := remoteModel(t, f, 80, 24)
	m, cmd := m.enterModelPhaseForAgent()
	m = settle(t, m, cmd)
	if m.phase != phaseModel {
		t.Fatalf("phase = %v, want the table", m.phase)
	}
	titles := map[string]string{}
	for _, it := range m.models.Items() {
		if mi, ok := it.(*modelItem); ok {
			titles[mi.model.ID] = ansi.Strip(mi.Title())
		}
	}
	if busy := titles["openrouter/busy"]; !strings.HasPrefix(busy, "3 ") {
		t.Errorf("busy row = %q, want the in-use digit 3 first", busy)
	}
	if idle := titles["openrouter/idle"]; strings.HasPrefix(idle, "3 ") {
		t.Errorf("idle row = %q, want no in-use digit", idle)
	}
}

// TestPinnedModelUsesResolve pins a -M pin through the server's resolve: the
// model id is what is asked, the table opens on that row, and an unknown model
// comes back to the agent picker with the server's own message.
func TestPinnedModelUsesResolve(t *testing.T) {
	f := &fakeModels{cat: smallCatalog()}
	f.resolveRow = f.cat.Rows[1]
	m := remoteModel(t, f, 80, 24)
	m.pinnedModel = "openrouter/kimi-3"
	m, cmd := m.enterModelPhaseForAgent()
	if len(f.resolved) != 0 {
		t.Fatalf("Resolve ran inside Update: %v", f.resolved)
	}
	m = settle(t, m, cmd)
	if len(f.resolved) != 1 || f.resolved[0] != "openrouter/kimi-3" {
		t.Fatalf("resolved = %v, want the pinned id", f.resolved)
	}
	// The pinned launch row launches (Task 13): the launching screen, with
	// the table's cursor on the pinned row behind it.
	if m.phase != phaseLaunching || selectedModelID(m) != "openrouter/kimi-3" {
		t.Errorf("phase %v, cursor %q, want the pinned row launching", m.phase, selectedModelID(m))
	}

	const msg = `unknown model "openrouter/nope": the registry has no such id`
	g := &fakeModels{cat: smallCatalog(), resolveErr: &modelclient.UnknownModelError{Message: msg}}
	n := remoteModel(t, g, 80, 24)
	n.pinnedModel = "openrouter/nope"
	n, cmd = n.enterModelPhaseForAgent()
	n = settle(t, n, cmd)
	if n.phase != phaseAgent || n.status != msg || n.pinnedModel != "" {
		t.Errorf("phase %v, status %q, pin %q: want the agent picker, the server's message and the pin dropped", n.phase, n.status, n.pinnedModel)
	}
}

// TestServerTextCannotForgeATableCell pins M11 at the cell: a family and a
// block reason carrying ESC and a newline (a fake client returns them raw,
// which the real client already cleans) draw as one printable line in the
// table and in the line under it.
func TestServerTextCannotForgeATableCell(t *testing.T) {
	cat := smallCatalog()
	cat.Rows = append(cat.Rows, wireRow("openrouter/evil", "fam\x1b[2Jily\nFORGED", func(r *modelapi.Row) {
		r.Order = 3
		r.Action = modelapi.ActionBlock
		r.BlockReason = "bad\x1b[2J\x1b]0;pwn\x07reason\nFORGED row"
	}))
	f := &fakeModels{cat: cat}
	m := remoteModel(t, f, 100, 24)
	m, cmd := m.enterModelPhaseForAgent()
	m = settle(t, m, cmd)
	for _, it := range m.models.Items() {
		title := it.(*modelItem).Title()
		if strings.ContainsAny(title, "\n\x1b\x07") {
			t.Errorf("a table row carries a control character: %q", title)
		}
	}
	m.models.Select(indexOfID(m, "openrouter/evil"))
	view := m.View()
	if strings.Contains(view, "\x1b[2J") || strings.Contains(view, "\x1b]0") {
		t.Errorf("the view carries the server's escape sequence: %q", view)
	}
	var found bool
	for _, line := range strings.Split(ansi.Strip(view), "\n") {
		if strings.Contains(line, "reason") {
			found = true
			if !strings.Contains(line, "FORGED row") {
				t.Errorf("the block reason is split across lines: %q", line)
			}
		}
	}
	if !found {
		t.Errorf("the highlighted row's block reason is not in the view: %q", ansi.Strip(view))
	}
}

// TestWireRowsDefendTheirOwnCells pins that wireTableRows itself flattens the
// text it draws: the client already cleans decoded text, so this is the second
// wall, held by a row built by hand.
func TestWireRowsDefendTheirOwnCells(t *testing.T) {
	r := wireRow("openrouter/x", "a\x1b[1mb\nc", func(r *modelapi.Row) { r.BlockReason = "x\ny\x1b[2J" })
	tr := wireTableRows([]modelapi.Row{r}, time.Time{})
	if got := tr[0].Model.Family; strings.ContainsAny(got, "\n\x1b") {
		t.Errorf("family = %q, want one printable line", got)
	}
	if got := tr[0].BlockReason(); strings.ContainsAny(got, "\n\x1b") {
		t.Errorf("block reason = %q, want one printable line", got)
	}
}

// TestCleanWireRowClampsScoreStrings pins the second wall on the score
// strings and identity keys: a row that reached the table without the
// client's cleaning still draws each as one printable line, the score strings
// no longer than the wire's caps (display 12, label 24, summary 120 runes).
func TestCleanWireRowClampsScoreStrings(t *testing.T) {
	r := cleanWireRow(modelapi.Row{
		ScoreDisplay:   "S44\x1b[31m" + strings.Repeat("9", 20),
		ScoreLabel:     strings.Repeat("l", 20) + "\n" + strings.Repeat("l", 19),
		ScoreSummary:   strings.Repeat("s", 200),
		IdentityName:   "qwen\x1b]0;pwn\x07-27b",
		IdentityFamily: "qwen\nFORGED",
	})
	for _, c := range []struct {
		name, got string
		most      int
	}{
		{"display", r.ScoreDisplay, modelapi.MaxScoreDisplay},
		{"label", r.ScoreLabel, modelapi.MaxScoreLabel},
		{"summary", r.ScoreSummary, modelapi.MaxScoreSummary},
		{"identity name", r.IdentityName, 1 << 20},
		{"identity family", r.IdentityFamily, 1 << 20},
	} {
		if strings.ContainsAny(c.got, "\n\r\x1b\x07") {
			t.Errorf("%s = %q, want one printable line", c.name, c.got)
		}
		if n := len([]rune(c.got)); n > c.most {
			t.Errorf("%s has %d runes, want at most %d", c.name, n, c.most)
		}
	}
}

// TestRemoteDetailNamesClientSessions pins N7 and the detail line: a row that
// client sessions use says `N client session(s)`, never a bare "session".
func TestRemoteDetailNamesClientSessions(t *testing.T) {
	cat := smallCatalog()
	cat.Rows[0].Sessions = 2
	f := &fakeModels{cat: cat}
	m := remoteModel(t, f, 80, 24)
	m, cmd := m.enterModelPhaseForAgent()
	m = settle(t, m, cmd)
	m.models.Select(indexOfID(m, "openrouter/glm-5.3"))
	if v := plain(m); !strings.Contains(v, "2 client session(s)") {
		t.Errorf("view = %q, want the detail to say 2 client session(s)", v)
	}
	if v := plain(m); strings.Contains(v, "LiteLLM") {
		t.Errorf("view = %q, the API path names no LiteLLM mode", v)
	}
}

// TestPinnedModelStartsOrLaunchesOnTheServer pins a -M pin on the API path as
// the registry path treats it: the pin is the user's act, so a pinned row the
// server must start runs the start flow (with --replace, the pin's
// permission), and a pinned row that can launch launches at once, never just
// selected.
func TestPinnedModelStartsOrLaunchesOnTheServer(t *testing.T) {
	cat := startRowCatalog()
	f := &fakeModels{cat: cat, resolveRow: cat.Rows[0]}
	f.startFn = func(ctx context.Context, _ int, _ modelapi.StartRequest, _ modelclient.Progress) (modelapi.JobStatus, error) {
		<-ctx.Done()
		return detached("j1")
	}
	m := remoteModel(t, f, 80, 24)
	m.selectedPath = t.TempDir()
	m.pinnedModel, m.allowReplace = "omlx/qwen3.8", true
	m, cmd := m.enterModelPhaseForAgent()
	m, _ = updateMsg(m, cmd())
	if m.phase != phaseStarting || m.start == nil {
		t.Fatalf("phase = %v: want the pinned start row's start", m.phase)
	}
	t.Cleanup(m.start.cancel)
	if reqs := waitStarts(t, f, 1); !reqs[0].AllowReplace || reqs[0].Model != "omlx/qwen3.8" {
		t.Errorf("start request = %+v, want the pinned model with --replace's allow_replace", reqs[0])
	}

	g := &fakeModels{cat: cat, resolveRow: cat.Rows[1]}
	n := remoteModel(t, g, 80, 24)
	n.selectedPath = t.TempDir()
	n.pinnedModel = "openrouter/glm-5.3"
	n, cmd = n.enterModelPhaseForAgent()
	n, cmd = updateMsg(n, cmd())
	if n.phase != phaseLaunching || cmd == nil || n.launchModel.ID != "openrouter/glm-5.3" {
		t.Errorf("phase %v, cmd nil %v, launch %q: want the pinned launch row launching", n.phase, cmd == nil, n.launchModel.ID)
	}
}

// waitStarts waits until the fake has seen n start requests (the start runs
// in its own goroutine) and returns them.
func waitStarts(t *testing.T, f *fakeModels, n int) []modelapi.StartRequest {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if reqs := f.startReqs(); len(reqs) >= n {
			return reqs
		}
		if time.Now().After(deadline) {
			t.Fatalf("start requests = %d, want %d", len(f.startReqs()), n)
		}
		runtime.Gosched()
	}
}

// cursorCatalog is a start row (a stopped local model) above two launch rows,
// for the cursor and marker tests. All three are unscored and not running
// locally, so they sort by family: qwen, x, y puts the start row first.
func cursorCatalog() modelapi.Catalog {
	return modelapi.Catalog{Schema: 1, Generated: "2026-11-16T12:00:00Z", Rows: []modelapi.Row{
		wireRow("omlx/qwen3.8", "qwen", func(r *modelapi.Row) {
			r.Location, r.State, r.Action, r.Order = "local", modelapi.StateStopped, modelapi.ActionStart, 1
		}),
		wireRow("openrouter/a", "x", func(r *modelapi.Row) { r.Order = 2 }),
		wireRow("openrouter/b", "y", func(r *modelapi.Row) { r.Order = 3 }),
	}}
}

// writeLeftoverRotationState writes a rotation.state into the isolated config
// directory, as an older wt left it on disk. Nothing reads that file any more.
func writeLeftoverRotationState(t *testing.T, id string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(config.Dir(), "rotation.state"), []byte(id+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// markedIDs is the ids of the rows that draw the last-picked marker.
func markedIDs(m model) []string {
	var ids []string
	for _, it := range m.models.Items() {
		if mi := it.(*modelItem); mi.marked {
			ids = append(ids, mi.model.ID)
		}
	}
	return ids
}

// TestPickerCursorStartsOnTheFirstRowThatIsNotBlocked pins the picker's
// starting cursor without -M and with no previous launch: the first row in
// sorted order that is not blocked, and a row the server would have to start
// counts. A leftover rotation.state from an older wt moves nothing, so a
// first Enter takes the top usable row.
func TestPickerCursorStartsOnTheFirstRowThatIsNotBlocked(t *testing.T) {
	f := &fakeModels{cat: cursorCatalog()}
	m := remoteModel(t, f, 80, 24)
	writeLeftoverRotationState(t, "openrouter/a")
	m, cmd := m.enterModelPhaseForAgent()
	m = settle(t, m, cmd)
	if got := selectedModelID(m); got != "omlx/qwen3.8" || m.models.Index() != 0 {
		t.Errorf("cursor = %q at %d, want omlx/qwen3.8 at 0 (the first row, a start row, is not blocked)", got, m.models.Index())
	}
}

// TestPickerCursorStartsOnTheLastPickedRow pins that the picker opens on the
// row the last launch recorded (last-picked.state, the row the "> " marker
// draws on), not on the first row, so the model chosen last time is the
// current selection and a bare Enter repeats it.
func TestPickerCursorStartsOnTheLastPickedRow(t *testing.T) {
	f := &fakeModels{cat: cursorCatalog()}
	m := remoteModel(t, f, 80, 24)
	if err := usage.NewStore().RecordLaunch("claude", "openrouter/b"); err != nil {
		t.Fatal(err)
	}
	m, cmd := m.enterModelPhaseForAgent()
	m = settle(t, m, cmd)
	if got := selectedModelID(m); got != "openrouter/b" {
		t.Errorf("cursor = %q, want the last-picked row openrouter/b", got)
	}
	if got := markedIDs(m); !slices.Equal(got, []string{"openrouter/b"}) {
		t.Errorf("marked rows = %v, want [openrouter/b]: the marker and the cursor share the row", got)
	}
}

// TestPickerCursorFallsBackWhenTheLastPickedRowCannotBeUsed pins the two ways
// the remembered row can fail the cursor: the row is not in this table (another
// agent's model, a model since removed or filtered out) or it is blocked now.
// Either way the cursor takes the first row that is not blocked, never a row
// that cannot be launched, and the marker still names the last pick when its
// row is shown.
func TestPickerCursorFallsBackWhenTheLastPickedRowCannotBeUsed(t *testing.T) {
	blocked := cursorCatalog()
	blocked.Rows[2].Action, blocked.Rows[2].BlockReason = modelapi.ActionBlock, "not available"
	for _, tc := range []struct {
		name, last string
		cat        modelapi.Catalog
		marked     []string
	}{
		{"not in the table", "openrouter/gone", cursorCatalog(), nil},
		{"blocked", "openrouter/b", blocked, []string{"openrouter/b"}},
	} {
		f := &fakeModels{cat: tc.cat}
		m := remoteModel(t, f, 80, 24)
		if err := usage.NewStore().RecordLaunch("claude", tc.last); err != nil {
			t.Fatal(err)
		}
		m, cmd := m.enterModelPhaseForAgent()
		m = settle(t, m, cmd)
		if got := selectedModelID(m); got != "omlx/qwen3.8" || m.models.Index() != 0 {
			t.Errorf("%s: cursor = %q at %d, want the first row that is not blocked, omlx/qwen3.8 at 0", tc.name, got, m.models.Index())
		}
		if got := markedIDs(m); !slices.Equal(got, tc.marked) {
			t.Errorf("%s: marked rows = %v, want %v", tc.name, got, tc.marked)
		}
	}
}

// TestPickerCursorIsThePinnedRow pins that a -M pin is the cursor the catalog
// command hands over, not the first unblocked row nor the last-picked one:
// the pin is the user's own choice and the table must open on it.
func TestPickerCursorIsThePinnedRow(t *testing.T) {
	cat := cursorCatalog()
	f := &fakeModels{cat: cat, resolveRow: cat.Rows[2]}
	m := remoteModel(t, f, 80, 24)
	if err := usage.NewStore().RecordLaunch("claude", "openrouter/a"); err != nil {
		t.Fatal(err)
	}
	m.pinnedModel = "openrouter/b"
	m, cmd := m.enterModelPhaseForAgent()
	msg, ok := cmd().(catalogLoadedMsg)
	if !ok {
		t.Fatal("the catalog command did not load the catalog")
	}
	if msg.cursor != "openrouter/b" {
		t.Errorf("msg.cursor = %q, want the pin openrouter/b", msg.cursor)
	}
	if got := selectedModelID(model{models: m.newModelList(msg.tbl, msg.cursor)}); got != "openrouter/b" {
		t.Errorf("cursor = %q, want the pinned row openrouter/b", got)
	}
}

// TestPickerCursorIsRowZeroWhenEveryRowIsBlocked pins the picker's cursor when
// no row can be used: the first row, so the table still opens with a row
// under the cursor whose Enter says why it is blocked.
func TestPickerCursorIsRowZeroWhenEveryRowIsBlocked(t *testing.T) {
	block := func(r *modelapi.Row) { r.Action, r.BlockReason = modelapi.ActionBlock, "not available" }
	cat := modelapi.Catalog{Schema: 1, Generated: "2026-11-16T12:00:00Z", Rows: []modelapi.Row{
		wireRow("openrouter/a", "a", block),
		wireRow("openrouter/b", "b", block),
	}}
	f := &fakeModels{cat: cat}
	m := remoteModel(t, f, 80, 24)
	m, cmd := m.enterModelPhaseForAgent()
	m = settle(t, m, cmd)
	if m.phase != phaseModel {
		t.Fatalf("phase = %v, status %q: want the table", m.phase, m.status)
	}
	if got := selectedModelID(m); got != "openrouter/a" || m.models.Index() != 0 {
		t.Errorf("cursor = %q at %d, want openrouter/a at 0", got, m.models.Index())
	}
}

// TestPickerMarkerFollowsLastPicked pins the "> " marker through the real
// catalog command: it sits on the row last-picked.state names, and a leftover
// rotation.state with no last-picked.state marks nothing and moves no cursor,
// so an old file cannot fabricate a "last used" row.
func TestPickerMarkerFollowsLastPicked(t *testing.T) {
	f := &fakeModels{cat: cursorCatalog()}
	m := remoteModel(t, f, 80, 24)
	if err := usage.NewStore().RecordLaunch("claude", "openrouter/b"); err != nil {
		t.Fatal(err)
	}
	writeLeftoverRotationState(t, "openrouter/a")
	m, cmd := m.enterModelPhaseForAgent()
	m = settle(t, m, cmd)
	if got := markedIDs(m); !slices.Equal(got, []string{"openrouter/b"}) {
		t.Errorf("marked rows = %v, want [openrouter/b] (last-picked.state)", got)
	}

	g := &fakeModels{cat: cursorCatalog()}
	n := remoteModel(t, g, 80, 24)
	writeLeftoverRotationState(t, "openrouter/a")
	n, cmd = n.enterModelPhaseForAgent()
	n = settle(t, n, cmd)
	if got := markedIDs(n); len(got) != 0 {
		t.Errorf("marked rows = %v, want none (no last-picked.state)", got)
	}
	if got := selectedModelID(n); got == "openrouter/a" {
		t.Errorf("cursor = %q: a leftover rotation.state must not place the cursor", got)
	}
}

// TestRemoteTailPrintsThePriceNoticeFromTheLoadedCatalog proves the picker's
// post-launch tail prints the stale-pricing notice from the catalog the
// picker already loaded, aged on the server's clock (the fake's Now is
// 2026-11-16): a stamp from 2026-11-01 prints once after the summary with no
// second catalog fetch, a fresh stamp and a catalog with no priced model print
// nothing, and a launch that has no summary or no model prints nothing.
func TestRemoteTailPrintsThePriceNoticeFromTheLoadedCatalog(t *testing.T) {
	run := func(pricing *modelapi.Pricing, summary string, mdl config.Model) (string, int) {
		f := &fakeModels{cat: startRowCatalog()}
		f.cat.Pricing = pricing
		m := remoteTable(t, f)
		pendingSurveyState = pendingSurvey{agent: "claude", m: mdl}
		pendingSummary = summary
		t.Cleanup(func() { pendingSurveyState, pendingSummary = pendingSurvey{}, "" })
		old := runSurvey
		runSurvey = func(string, config.Model) string { return "" }
		t.Cleanup(func() { runSurvey = old })
		before := f.catCalls
		out := captureStdout(t, func() { printPendingSummaryAndSurveyTail(exitTailOf(m)) })
		return out, f.catCalls - before
	}
	glm := config.Model{ID: "openrouter/glm-5.3"}
	out, fetched := run(&modelapi.Pricing{Updated: "2026-11-01T00:00:00Z"}, "summary line", glm)
	if want := "\nsummary line\nwt: token pricing last refreshed 2026-11-01 — run 'wt-model cloud-sync'\n"; out != want || fetched != 0 {
		t.Errorf("stale stamp: out %q (%d extra catalog fetches), want %q and none", out, fetched, want)
	}
	if out, _ := run(&modelapi.Pricing{Updated: "2026-11-15T00:00:00Z"}, "summary line", glm); strings.Contains(out, "cloud-sync") {
		t.Errorf("fresh stamp printed %q", out)
	}
	if out, _ := run(nil, "summary line", glm); strings.Contains(out, "cloud-sync") {
		t.Errorf("no priced model printed %q", out)
	}
	stale := &modelapi.Pricing{Updated: "2026-11-01T00:00:00Z"}
	if out, _ := run(stale, "", glm); strings.Contains(out, "cloud-sync") {
		t.Errorf("nothing launched printed %q", out)
	}
	if out, _ := run(stale, "summary line", config.Model{}); strings.Contains(out, "cloud-sync") {
		t.Errorf("a command agent printed %q", out)
	}
}

// TestModelClientGatewayCarriesCAFile proves the TUI's gateway keeps the
// session's ca_file: every TUI launch builds its agent from it, and a
// dropped CAFile would leave claude and pi without NODE_EXTRA_CA_CERTS.
func TestModelClientGatewayCarriesCAFile(t *testing.T) {
	ep := modelclient.Endpoint{URL: "https://192.0.2.7:8787/", Token: "wt-SENTINEL-tok", CAFile: "/etc/wt/server.crt"}
	gw := NewModelClient(modelclient.New(ep), ep).Gateway()
	if gw.CAFile != "/etc/wt/server.crt" || gw.Origin != "https://192.0.2.7:8787" || gw.Token != "wt-SENTINEL-tok" {
		t.Errorf("Gateway() = %+v", gw)
	}
}

// subscriptionOffMessage is what a real client says for a server whose ping
// lacks the passthrough (modelping.SubscriptionOffReason, shortened so the
// picker's one line holds it).
const subscriptionOffMessage = "the model server at 127.0.0.1:8787 does not accept a Claude login: off, or older"

// subscriptionCatalog is smallCatalog plus a blocked Claude subscription row,
// as an older server marks it (it has no mapping for the provider).
func subscriptionCatalog() modelapi.Catalog {
	cat := smallCatalog()
	cat.Rows = append(cat.Rows, wireRow("claude-haiku-5-5", "claude", func(r *modelapi.Row) {
		r.ProviderID, r.ModelName, r.Order = "claude-subscription", "claude-haiku-5-5", 3
		r.State, r.Action = modelapi.StateBlocked, modelapi.ActionBlock
		r.BlockReason = `provider "claude-subscription" has no LiteLLM mapping, so the gateway cannot route claude-haiku-5-5`
	}))
	return cat
}

// TestPickerSaysDecisionTwoForABlockedSubscriptionRow pins #699: on a server
// whose ping lacks the passthrough (off, or older than this wt) a blocked
// subscription row says decision 2's message, as a launch does, and not the
// server's own reason ("no LiteLLM mapping" from an older server). A server
// that accepts the login keeps its row's reason, and a subscription row that
// is not blocked is left alone.
func TestPickerSaysDecisionTwoForABlockedSubscriptionRow(t *testing.T) {
	view := func(f *fakeModels) string {
		m := remoteModel(t, f, 160, 30)
		m, cmd := m.enterModelPhaseForAgent()
		m = settle(t, m, cmd)
		m.models.Select(indexOfID(m, "claude-haiku-5-5"))
		return plain(m)
	}
	v := view(&fakeModels{cat: subscriptionCatalog(), subOff: subscriptionOffMessage})
	if !strings.Contains(v, "claude-haiku-5-5 uses your Claude subscription, but "+subscriptionOffMessage) {
		t.Errorf("an older server's row does not say decision 2's message:\n%s", v)
	}
	if strings.Contains(v, "no LiteLLM mapping") {
		t.Errorf("the server's own reason is still shown:\n%s", v)
	}
	if v := view(&fakeModels{cat: subscriptionCatalog()}); !strings.Contains(v, "no LiteLLM mapping") {
		t.Errorf("a server that accepts the login lost its own reason:\n%s", v)
	}
	open := subscriptionCatalog()
	open.Rows[len(open.Rows)-1].State, open.Rows[len(open.Rows)-1].Action, open.Rows[len(open.Rows)-1].BlockReason =
		modelapi.StateRunning, modelapi.ActionLaunch, ""
	{
		f := &fakeModels{cat: open, subOff: subscriptionOffMessage}
		m := remoteModel(t, f, 160, 30)
		m, cmd := m.enterModelPhaseForAgent()
		m = settle(t, m, cmd)
		if got := m.wire["claude-haiku-5-5"].BlockReason; got != "" {
			t.Errorf("a row that is not blocked was given the block reason %q", got)
		}
	}

	// At 80 columns the whole message is cut before its fix, so the mode line
	// says the short form (#699) and Enter still sets the whole one.
	{
		f := &fakeModels{cat: subscriptionCatalog(), subOff: subscriptionOffMessage}
		m := remoteModel(t, f, 80, 24)
		m, cmd := m.enterModelPhaseForAgent()
		m = settle(t, m, cmd)
		m.models.Select(indexOfID(m, "claude-haiku-5-5"))
		v := plain(m)
		if want := "blocked: claude-haiku-5-5 uses your Claude subscription; " + modelping.SubscriptionOffShort; !strings.Contains(v, want) {
			t.Errorf("80 columns: the mode line does not say %q:\n%s", want, v)
		}
		if strings.Contains(v, subscriptionOffMessage) {
			t.Errorf("80 columns: the whole message is in the line, not the short form:\n%s", v)
		}
		it, _ := m.models.SelectedItem().(*modelItem)
		if it == nil || !strings.Contains(it.blocked, subscriptionOffMessage) {
			t.Errorf("Enter's reason = %+v, want the whole message", it)
		}
	}

	// A slot-profile row whose slot is the blocked subscription row says it
	// too, as that launch's guard does.
	sc := subscriptionCatalog()
	sub := sc.Rows[len(sc.Rows)-1]
	pm, pf := slotRemoteTable(t, map[string]string{"sonnet": "claude-haiku-5-5"}, sub)
	pf.subOff = subscriptionOffMessage
	pm, cmd := pm.enterModelPhaseForAgent()
	pm = settle(t, pm, cmd)
	var profile *modelItem
	for _, it := range pm.models.Items() {
		if mi, ok := it.(*modelItem); ok && mi.profile != nil {
			profile = mi
		}
	}
	if profile == nil {
		t.Fatal("no slot-profile row")
	}
	if !strings.Contains(profile.profile.Reason, "claude-haiku-5-5 uses your Claude subscription, but "+subscriptionOffMessage) {
		t.Errorf("profile row reason = %q, want decision 2's message", profile.profile.Reason)
	}
	// Its whole reason is the slot's, so its short form is that slot's too,
	// and Enter keeps the whole one.
	if want := "slot sonnet: claude-haiku-5-5 uses your Claude subscription; " + modelping.SubscriptionOffShort; profile.blockedShort != want {
		t.Errorf("profile row short form = %q, want %q", profile.blockedShort, want)
	}
	if !strings.Contains(profile.blocked, subscriptionOffMessage) {
		t.Errorf("profile row Enter reason = %q, want the whole message", profile.blocked)
	}

	// A pinned subscription model the server blocks says it too.
	f := &fakeModels{cat: subscriptionCatalog(), subOff: subscriptionOffMessage}
	m := remoteModel(t, f, 160, 30)
	m.pinnedModel = "claude-haiku-5-5"
	m, cmd = m.enterModelPhaseForAgent()
	m = settle(t, m, cmd)
	if !strings.Contains(m.status, "uses your Claude subscription, but "+subscriptionOffMessage) {
		t.Errorf("pin: phase %v status %q, want decision 2's message", m.phase, m.status)
	}
}

// TestUsableRowID pins the remembered-row rule on its own: the id comes back
// only when the table shows a row of that id that is not blocked, and a slot
// profile row ("profile/<name>") is remembered like a model.
func TestUsableRowID(t *testing.T) {
	item := func(id, blocked string) *modelItem {
		return &modelItem{model: config.Model{ID: id}, blocked: blocked}
	}
	tbl := modelTable{items: []*modelItem{
		item("native/x", ""), item("profile/work", ""), item("openrouter/b", "not available"),
	}}
	for _, tc := range []struct{ id, want string }{
		{"", ""},
		{"native/x", "native/x"},
		{"profile/work", "profile/work"},
		{"openrouter/b", ""},
		{"openrouter/gone", ""},
	} {
		if got := usableRowID(tbl, tc.id); got != tc.want {
			t.Errorf("usableRowID(%q) = %q, want %q", tc.id, got, tc.want)
		}
	}
}
