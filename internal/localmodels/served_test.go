package localmodels

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/ohanaverse/wt/internal/config"
)

// fakeOmlx is an omlx server as 0.7.0 answers: /v1/models lists every model of
// the pool it does not hide, loaded or not; /health gives the pool's counts
// with no key; /v1/models/status names the loaded ones but is management-auth,
// so with key set it wants that Bearer token.
type fakeOmlx struct {
	listed []string        // /v1/models
	pool   map[string]bool // every pool model -> loaded
	// loading is a pool model that is mid-load; healthStatus is /health's
	// status code (0 = 200; omlx answers 503 while pinned models preload).
	loading      string
	healthStatus int
	key          string // required by /v1/models and /v1/models/status when set
	noHealth     bool   // an omlx old enough to have no /health
	statusHits   int
	noStatus     bool             // an omlx old enough to have no status endpoint
	sizes        map[string]int64 // resident_estimated_size per model
	estimated    map[string]int64 // estimated_size per model
	pinned       map[string]bool
	lastAccess   map[string]float64
	ceiling      int64 // final_ceiling
	inUse        int64 // current_model_memory
}

func (f *fakeOmlx) serve(t *testing.T) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		if f.key != "" && r.Header.Get("Authorization") != "Bearer "+f.key {
			http.Error(w, `{"error":{"message":"API key required"}}`, http.StatusUnauthorized)
			return
		}
		data := []map[string]string{}
		for _, id := range f.listed {
			data = append(data, map[string]string{"id": id})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	})
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		if f.noHealth {
			http.NotFound(w, r)
			return
		}
		if f.healthStatus != 0 && f.healthStatus != http.StatusOK {
			w.WriteHeader(f.healthStatus)
		}
		loaded := 0
		for _, l := range f.pool {
			if l {
				loaded++
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "healthy", "engine_pool": map[string]int{"model_count": len(f.pool), "loaded_count": loaded}})
	})
	mux.HandleFunc("/v1/models/status", func(w http.ResponseWriter, r *http.Request) {
		f.statusHits++
		if f.noStatus {
			http.NotFound(w, r)
			return
		}
		if f.key != "" && r.Header.Get("Authorization") != "Bearer "+f.key {
			http.Error(w, `{"error":{"message":"API key required"}}`, http.StatusUnauthorized)
			return
		}
		ms := []map[string]any{}
		for id, l := range f.pool {
			ms = append(ms, map[string]any{
				"id": id, "loaded": l, "is_loading": id == f.loading,
				"pinned": f.pinned[id], "resident_estimated_size": f.sizes[id],
				"estimated_size": f.estimated[id],
				"last_access":    f.lastAccess[id],
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"final_ceiling": f.ceiling, "current_model_memory": f.inUse, "models": ms,
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

func omlxCfgAt(url, secretRef string) *config.Config {
	p := config.Provider{ID: "omlx", Location: config.LocationLocal, Auth: config.AuthConfig{Type: "none", BaseURL: url}}
	if secretRef != "" {
		p.Auth = config.AuthConfig{Type: "api_key", BaseURL: url, SecretRef: secretRef}
	}
	return &config.Config{Providers: []config.Provider{p}}
}

// TestServedIDsOmlxCountsOnlyLoadedModels pins #201. omlx's /v1/models lists
// every model in its pool, loaded or not, and wt read that list as "running":
// with the service up and nothing loaded, every omlx model on disk showed as
// running, was a launch row, was routed by sync and offered by the stop
// picker. ServedIDs answers from what omlx says is loaded: status when it answers,
// else /health's counts and the list.
func TestServedIDsOmlxCountsOnlyLoadedModels(t *testing.T) {
	for _, tc := range []struct {
		name string
		srv  fakeOmlx
		want []string
	}{
		{"up, nothing loaded", fakeOmlx{listed: []string{"A", "B"}, pool: map[string]bool{"A": false, "B": false}}, nil},
		{"every model loaded", fakeOmlx{listed: []string{"A", "B"}, pool: map[string]bool{"A": true, "B": true}}, []string{"A", "B"}},
		{"one of two loaded", fakeOmlx{listed: []string{"A", "B"}, pool: map[string]bool{"A": false, "B": true}}, []string{"B"}},
		// A hidden model is in the pool's counts but not in the list, so "all
		// loaded" cannot be read off the list: only status says which.
		{"a hidden model loaded, the listed one not", fakeOmlx{listed: []string{"A"}, pool: map[string]bool{"A": false, "H": true}}, []string{"H"}},
		// Every pool model loaded, but the list is one short: the list is not
		// the pool, so "all loaded" is answered by status, not by the list.
		{"all loaded, one of them hidden", fakeOmlx{listed: []string{"A"}, pool: map[string]bool{"A": true, "H": true}}, []string{"A", "H"}},
		// health's loaded_count is the engines already built; status also
		// says which one is mid-load, and that one occupies the server.
		{"one loaded, one loading", fakeOmlx{listed: []string{"A", "B", "C"}, pool: map[string]bool{"A": true, "B": false, "C": false}, loading: "B"}, []string{"A", "B"}},
		// An omlx with no /health predates the counts: the list is all wt has.
		{"no /health endpoint", fakeOmlx{listed: []string{"A", "B"}, pool: map[string]bool{"A": false, "B": false}, noHealth: true, noStatus: true}, []string{"A", "B"}},
		// /health 503s while pinned models preload: its counts say nothing is
		// built, but loaded_count cannot see a model mid-load, so zero built
		// does not settle "nothing" until status has said no one is loading.
		{"503 while preloading, status says none loading", fakeOmlx{listed: []string{"A", "B"}, pool: map[string]bool{"A": false, "B": false}, healthStatus: http.StatusServiceUnavailable}, nil},
		{"503 while preloading, one model mid-load", fakeOmlx{listed: []string{"A", "B"}, pool: map[string]bool{"A": false, "B": false}, loading: "B", healthStatus: http.StatusServiceUnavailable}, []string{"B"}},
	} {
		srv := tc.srv
		got, err := ServedIDs(omlxCfgAt(srv.serve(t), ""), testClient, "omlx")
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		slices.Sort(got)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: served = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestServedIDsOmlxNeedsTheKeyOnlyForAMixedPool pins the key handling. omlx's
// status endpoint wants the server's API key when one is set (as its list
// does; /health does not), and wt has one only if the registry's omlx provider names
// a secret_ref. Without it a mixed pool is an error — the caller's "running
// state is not trustworthy" — never a guess: reporting nothing loaded would
// let a start replace a serving model unasked, and reporting everything
// loaded is the bug. With the secret_ref the key is sent and the answer read.
func TestServedIDsOmlxNeedsTheKeyOnlyForAMixedPool(t *testing.T) {
	mixed := func() *fakeOmlx {
		return &fakeOmlx{listed: []string{"A", "B"}, pool: map[string]bool{"A": false, "B": true}, key: "sk-omlx"}
	}
	srv := mixed()
	if ids, err := ServedIDs(omlxCfgAt(srv.serve(t), ""), testClient, "omlx"); err == nil {
		t.Errorf("no key: served = %v with no error, want an error for a mixed pool whose status is refused", ids)
	} else if refused(err) {
		t.Errorf("no key: err = %v reads as a refused connection; the server is up", err)
	}
	t.Setenv("WT_TEST_OMLX_KEY", "sk-omlx")
	srv = mixed()
	ids, err := ServedIDs(omlxCfgAt(srv.serve(t), "os.environ/WT_TEST_OMLX_KEY"), testClient, "omlx")
	if err != nil || !slices.Equal(ids, []string{"B"}) {
		t.Errorf("with the registry's secret_ref: served = %v err = %v, want [B]", ids, err)
	}
	// A refused status does not make an idle pool an error: /health settles it.
	idle := &fakeOmlx{listed: []string{"A"}, pool: map[string]bool{"A": false}, key: "sk-omlx"}
	if ids, err := ServedIDs(omlxCfgAt(idle.serve(t), ""), testClient, "omlx"); err != nil || len(ids) != 0 {
		t.Errorf("idle pool, no key: served = %v err = %v want none, nil", ids, err)
	}
}

// TestServedIDsOmlxFullyLoadedKeyedPool pins what a real keyed omlx (0.7.0)
// showed: with every pool model loaded wt reads /v1/models, which such a
// server refuses without the key. That refusal was returned as the answer —
// "no usable answer" for the commonest keyed state, a one-model pool with its
// model loaded — where status, asked with the key, says exactly what is
// loaded.
func TestServedIDsOmlxFullyLoadedKeyedPool(t *testing.T) {
	t.Setenv("WT_TEST_OMLX_KEY", "sk-omlx")
	srv := &fakeOmlx{listed: []string{"A", "B"}, pool: map[string]bool{"A": true, "B": true}, key: "sk-omlx"}
	ids, err := ServedIDs(omlxCfgAt(srv.serve(t), "os.environ/WT_TEST_OMLX_KEY"), testClient, "omlx")
	slices.Sort(ids)
	if err != nil || !slices.Equal(ids, []string{"A", "B"}) {
		t.Errorf("keyed, all loaded: served = %v err = %v, want [A B]", ids, err)
	}
	// Without the key nothing can say, and that is still an error.
	srv = &fakeOmlx{listed: []string{"A"}, pool: map[string]bool{"A": true}, key: "sk-omlx"}
	if ids, err := ServedIDs(omlxCfgAt(srv.serve(t), ""), testClient, "omlx"); err == nil {
		t.Errorf("keyed, all loaded, no key: served = %v with no error, want an error", ids)
	}
}

// TestServedIDsOtherFamiliesReadTheList pins that only omlx changed: mtplx and
// mlx_lm_server serve one model per process, so their /v1/models is already
// what is loaded, and a server that is down is still a refused connection.
func TestServedIDsOtherFamiliesReadTheList(t *testing.T) {
	srv := modelsServer(t, "Org/Q")
	cfg := &config.Config{Providers: []config.Provider{{ID: "mtplx", Location: config.LocationLocal, Auth: config.AuthConfig{Type: "none", BaseURL: srv.URL}}}}
	if ids, err := ServedIDs(cfg, testClient, "mtplx"); err != nil || !slices.Equal(ids, []string{"Org/Q"}) {
		t.Errorf("mtplx served = %v err = %v, want [Org/Q]", ids, err)
	}
	if _, err := ServedIDs(omlxCfgAt("http://127.0.0.1:1", ""), testClient, "omlx"); !refused(err) {
		t.Errorf("omlx down: err = %v, want a refused connection", err)
	}
}

// TestServedIDsLoadedFieldPerFamily pins that the loaded filter is opt-in
// (FamilySpec.LoadedOnly, only sushi): sushi drops an entry its /v1/models
// marks "loaded": false, every other family reads each listed id as served, and
// omlx keeps reading its own pool.
func TestServedIDsLoadedFieldPerFamily(t *testing.T) {
	for _, family := range []string{"mtplx", "mlx_lm_server", "rec", "ollama", "sushi"} {
		unloaded := []string{"Org/Q"}
		if family == "sushi" {
			unloaded = []string{}
		}
		for name, tc := range map[string]struct {
			body string
			want []string
		}{
			"no loaded field": {`{"data":[{"id":"Org/Q"}]}`, []string{"Org/Q"}},
			"loaded true":     {`{"data":[{"id":"Org/Q","loaded":true}]}`, []string{"Org/Q"}},
			"loaded false":    {`{"data":[{"id":"Org/Q","loaded":false}]}`, unloaded},
		} {
			t.Run(family+" "+name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(tc.body)) }))
				defer srv.Close()
				cfg := &config.Config{Providers: []config.Provider{{ID: family, Location: config.LocationLocal, Auth: config.AuthConfig{Type: "none", BaseURL: srv.URL}}}}
				if ids, err := ServedIDs(cfg, testClient, family); err != nil || !slices.Equal(ids, tc.want) {
					t.Errorf("%s served = %v err = %v, want %v", family, ids, err, tc.want)
				}
			})
		}
	}
	f := &fakeOmlx{listed: []string{"A"}, pool: map[string]bool{"A": true}}
	if ids, err := ServedIDs(omlxCfgAt(f.serve(t), ""), testClient, "omlx"); err != nil || !slices.Equal(ids, []string{"A"}) {
		t.Errorf("omlx served = %v err = %v, want [A]", ids, err)
	}
}

// TestInventoryOmlxListedButUnloadedIsNotRunning pins #201 where users see it:
// the inventory entry of an omlx model that is on disk and listed by a running
// service, but not loaded, is not Running — so the picker offers to start it
// and sync does not route it — while the family stays trusted (StatusOK). A
// mixed pool wt cannot read is StatusPartial, the existing "Running is not
// trustworthy" state, and is not Down.
func TestInventoryOmlxListedButUnloadedIsNotRunning(t *testing.T) {
	dir := t.TempDir()
	mkOmlxModels(t, dir, "A", "B")
	models := []config.Model{{ID: "omlx/A", ProviderID: "omlx", ModelName: "A"}, {ID: "omlx/B", ProviderID: "omlx", ModelName: "B"}}
	run := func(f *fakeOmlx) Snapshot {
		return inventory(&config.Config{Providers: []config.Provider{localProvider("omlx", f.serve(t), dir)}, Models: models}, testClient)
	}
	snap := run(&fakeOmlx{listed: []string{"A", "B"}, pool: map[string]bool{"A": false, "B": false}})
	for _, id := range []string{"omlx/A", "omlx/B"} {
		if en, ok := byModelID(snap, id); !ok || en.Running || !en.ArtifactKnown {
			t.Errorf("idle service: %s = %+v ok=%v, want on disk and not running", id, en, ok)
		}
	}
	if got := snap.Providers["omlx"]; got != StatusOK {
		t.Errorf("idle service: status = %q, want %q", got, StatusOK)
	}
	snap = run(&fakeOmlx{listed: []string{"A", "B"}, pool: map[string]bool{"A": false, "B": true}})
	a, _ := byModelID(snap, "omlx/A")
	b, _ := byModelID(snap, "omlx/B")
	if a.Running || !b.Running {
		t.Errorf("one loaded: A.Running=%v B.Running=%v, want false/true", a.Running, b.Running)
	}
	snap = run(&fakeOmlx{listed: []string{"A", "B"}, pool: map[string]bool{"A": false, "B": true}, key: "sk"})
	if got := snap.Providers["omlx"]; got != StatusPartial || snap.Down["omlx"] {
		t.Errorf("mixed pool, status refused: status = %q down = %v, want %q and not down", got, snap.Down["omlx"], StatusPartial)
	}
}

// TestInventoryMarksAnOmlxModelMidLoad pins #259 at its source. omlx counts a
// model that is still loading as occupying the pool, and the inventory read
// that as plain Running: `wt start` on it printed "already running" and
// returned, and a launch handed an agent a model that could not answer yet.
// The entry now says Loading as well, for a registered model and a discovered
// one alike, and only for the model that is mid-load.
func TestInventoryMarksAnOmlxModelMidLoad(t *testing.T) {
	dir := t.TempDir()
	mkOmlxModels(t, dir, "A", "B", "C")
	// A and B are registered; C is on disk only, so its entry is discovered.
	models := []config.Model{{ID: "omlx/A", ProviderID: "omlx", ModelName: "A"}, {ID: "omlx/B", ProviderID: "omlx", ModelName: "B"}}
	for _, loading := range []string{"A", "C"} {
		t.Run(loading, func(t *testing.T) {
			srv := &fakeOmlx{listed: []string{"A", "B", "C"}, pool: map[string]bool{"A": false, "B": true, "C": false}, loading: loading}
			snap := inventory(&config.Config{Providers: []config.Provider{localProvider("omlx", srv.serve(t), dir)}, Models: models}, testClient)
			for _, id := range []string{"omlx/A", "omlx/B", "omlx/C"} {
				en, ok := byModelID(snap, id)
				if !ok {
					t.Fatalf("no entry for %s", id)
				}
				wantLoading := id == "omlx/"+loading
				wantRunning := wantLoading || id == "omlx/B"
				if en.Running != wantRunning || en.Loading != wantLoading {
					t.Errorf("%s: Running=%v Loading=%v, want %v/%v", id, en.Running, en.Loading, wantRunning, wantLoading)
				}
			}
		})
	}
}

// TestInventoryFallbackPoolReadingNeverSaysLoading pins the limit of #259's
// fix: a keyed omlx whose key the registry does not name answers only through
// /health and the list, which cannot see a model mid-load. Such a model reads
// as not running, as it did before, and is never marked Loading — a flag wt
// invented there would make `wt start` wait on a load it cannot observe.
func TestInventoryFallbackPoolReadingNeverSaysLoading(t *testing.T) {
	dir := t.TempDir()
	mkOmlxModels(t, dir, "A")
	srv := &fakeOmlx{listed: []string{"A"}, pool: map[string]bool{"A": false}, loading: "A", key: "sk-omlx"}
	cfg := &config.Config{
		Providers: []config.Provider{localProvider("omlx", srv.serve(t), dir)},
		Models:    []config.Model{{ID: "omlx/A", ProviderID: "omlx", ModelName: "A"}},
	}
	snap := inventory(cfg, testClient)
	en, ok := byModelID(snap, "omlx/A")
	if !ok || en.Running || en.Loading {
		t.Errorf("omlx/A = %+v ok=%v, want an entry that is neither running nor loading", en, ok)
	}
	if snap.OmlxPool == nil || snap.OmlxPool.SizesKnown {
		t.Errorf("pool = %+v, want the fallback reading (no sizes)", snap.OmlxPool)
	}
}

// TestInventoryLoadingFlagEdges covers two readings the plain mid-load case
// does not. omlx can report a model loaded and is_loading at once (a reload):
// it can answer, so it is running and not Loading, and stays a launch row. And
// two registry rows, omlx and omlx-6bit, can name the one model that is
// mid-load: both entries must say Loading, or the row that does not would be
// offered for launch while the other is offered for start.
func TestInventoryLoadingFlagEdges(t *testing.T) {
	dir := t.TempDir()
	mkOmlxModels(t, dir, "A")
	run := func(f *fakeOmlx, models ...config.Model) Snapshot {
		url := f.serve(t)
		return inventory(&config.Config{
			Providers: []config.Provider{localProvider("omlx", url, dir), localProvider("omlx-6bit", url, dir)},
			Models:    models,
		}, testClient)
	}
	plain := config.Model{ID: "omlx/A", ProviderID: "omlx", ModelName: "A"}
	sixBit := config.Model{ID: "omlx-6bit/A", ProviderID: "omlx-6bit", ModelName: "A"}

	snap := run(&fakeOmlx{listed: []string{"A"}, pool: map[string]bool{"A": true}, loading: "A"}, plain)
	if en, _ := byModelID(snap, "omlx/A"); !en.Running || en.Loading {
		t.Errorf("loaded and is_loading: Running=%v Loading=%v, want running and not loading", en.Running, en.Loading)
	}

	snap = run(&fakeOmlx{listed: []string{"A"}, pool: map[string]bool{"A": false}, loading: "A"}, plain, sixBit)
	for _, id := range []string{"omlx/A", "omlx-6bit/A"} {
		if en, ok := byModelID(snap, id); !ok || !en.Running || !en.Loading {
			t.Errorf("%s = %+v ok=%v, want running and loading", id, en, ok)
		}
	}
}

// keyedModelsServer serves /v1/models listing ids, but only to a request
// carrying "Bearer <key>" — the rec-style server whose every route, /health
// and /v1/models included, wants the key. Every request's Authorization header
// is recorded, so a test can also pin what was sent.
func keyedModelsServer(t *testing.T, key string, ids ...string) (*httptest.Server, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Get("Authorization"))
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+key {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		data := []map[string]string{}
		for _, id := range ids {
			data = append(data, map[string]string{"id": id})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

// TestFetchModelIDsSendsNoHeaderWithoutAKey pins the hard constraint of the
// keyed probe: with no key the request carries no Authorization header at
// all, so ollama, omlx and mtplx with no secret_ref are asked exactly as they
// were before keys reached the probes.
func TestFetchModelIDsSendsNoHeaderWithoutAKey(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Values("Authorization")...)
		_, _ = w.Write([]byte(`{"data":[{"id":"a"}]}`))
	}))
	defer srv.Close()
	if ids, err := FetchModelIDsErr(testClient, srv.URL); err != nil || !slices.Equal(ids, []string{"a"}) {
		t.Fatalf("FetchModelIDsErr = %v, %v, want [a]", ids, err)
	}
	if _, err := FetchModelIDsKeyed(testClient, srv.URL, ""); err != nil {
		t.Fatalf("FetchModelIDsKeyed(no key): %v", err)
	}
	if len(got) != 0 {
		t.Errorf("Authorization headers sent = %q, want none", got)
	}
}

// TestFetchModelIDsKeyedSendsBearer verifies a key goes with the request as a
// Bearer token, so a server that wants a key on /v1/models answers the probe.
func TestFetchModelIDsKeyedSendsBearer(t *testing.T) {
	srv, seen := keyedModelsServer(t, "k", "Org/A", "Org/B")
	ids, err := FetchModelIDsKeyed(testClient, srv.URL, "k")
	if err != nil || !slices.Equal(ids, []string{"Org/A", "Org/B"}) {
		t.Fatalf("FetchModelIDsKeyed = %v, %v; want [Org/A Org/B]", ids, err)
	}
	if !slices.Equal(*seen, []string{"Bearer k"}) {
		t.Errorf("Authorization = %q, want [Bearer k]", *seen)
	}
}

// TestFetchModelIDsKeyedRefusal verifies a 401 is told apart from any other
// failure: the error is ErrKeyRefused, so a caller can say "set or fix the
// key" instead of "the server is broken", and no ids come back.
func TestFetchModelIDsKeyedRefusal(t *testing.T) {
	srv, _ := keyedModelsServer(t, "k", "Org/A")
	ids, err := FetchModelIDsKeyed(testClient, srv.URL, "wrong")
	if !errors.Is(err, ErrKeyRefused) || ids != nil {
		t.Errorf("FetchModelIDsKeyed(wrong key) = %v, %v; want nil, ErrKeyRefused", ids, err)
	}
}

// TestServedIDsUsesTheFamilysSecretRef verifies ServedIDs asks a keyed
// family's server with the key its registry row's auth.secret_ref names: with
// it the ids come back; with no secret_ref the same server refuses and the
// error says so (ErrKeyRefused) rather than reading as an empty server.
func TestServedIDsUsesTheFamilysSecretRef(t *testing.T) {
	srv, _ := keyedModelsServer(t, "k", "Org/Q")
	keyed := &config.Config{Providers: []config.Provider{{ID: "mtplx", Location: config.LocationLocal, Auth: config.AuthConfig{Type: "api_key", BaseURL: srv.URL, SecretRef: "k"}}}}
	if ids, err := ServedIDs(keyed, testClient, "mtplx"); err != nil || !slices.Equal(ids, []string{"Org/Q"}) {
		t.Errorf("keyed ServedIDs = %v, %v; want [Org/Q]", ids, err)
	}
	keyless := &config.Config{Providers: []config.Provider{{ID: "mtplx", Location: config.LocationLocal, Auth: config.AuthConfig{Type: "none", BaseURL: srv.URL}}}}
	if ids, err := ServedIDs(keyless, testClient, "mtplx"); !errors.Is(err, ErrKeyRefused) || ids != nil {
		t.Errorf("keyless ServedIDs = %v, %v; want nil, ErrKeyRefused", ids, err)
	}
}

// TestInventoryShowsAKeyedFamilyPartialNotDown verifies a server that turns
// the probe away for want of a key is up, not down: the family is
// StatusPartial (its Running flags cannot be read) with the refusal as its
// probe failure, and never Down — Down would let a sync drop the routes of a
// serving model and a start replace it unasked. A secret_ref wt cannot
// resolve reads the same way: partial, with a *KeyUnreadableError naming the
// family.
func TestInventoryShowsAKeyedFamilyPartialNotDown(t *testing.T) {
	root := t.TempDir()
	mkdirs(t, root, "Org--Q")
	srv, _ := keyedModelsServer(t, "k", "Org/Q")

	snap := inventory(&config.Config{Providers: []config.Provider{localProvider("mtplx", srv.URL, root)}}, testClient)
	if snap.Providers["mtplx"] != StatusPartial || snap.Down["mtplx"] || !errors.Is(snap.ProbeFailures["mtplx"], ErrKeyRefused) {
		t.Errorf("unkeyed: status %q down %v failure %v; want partial, not down, ErrKeyRefused", snap.Providers["mtplx"], snap.Down["mtplx"], snap.ProbeFailures["mtplx"])
	}

	unreadable := localProvider("mtplx", srv.URL, root)
	unreadable.Auth = config.AuthConfig{Type: "api_key", BaseURL: srv.URL, SecretRef: "exec:/nonexistent/wt-test-secret"}
	snap = inventory(&config.Config{Providers: []config.Provider{unreadable}}, testClient)
	var ku *KeyUnreadableError
	if snap.Providers["mtplx"] != StatusPartial || snap.Down["mtplx"] || !errors.As(snap.ProbeFailures["mtplx"], &ku) || ku.Family != "mtplx" {
		t.Errorf("unreadable key: status %q down %v failure %v; want partial, not down, *KeyUnreadableError{mtplx}", snap.Providers["mtplx"], snap.Down["mtplx"], snap.ProbeFailures["mtplx"])
	}
}

// TestServedIDsSushiReturnsOnlyLoadedPacks pins what `wt-model served sushi` and the
// route sync are given: sushi lists every pack, and only the one whose entry
// says loaded is serving. An unloaded pack and a loading one are not.
func TestServedIDsSushiReturnsOnlyLoadedPacks(t *testing.T) {
	srv := sushiModelsServer(t, map[string]string{"p/a": "unloaded", "p/b": "ready", "p/c": "loading"})
	cfg := &config.Config{Providers: []config.Provider{{ID: "sushi", Location: config.LocationLocal, Auth: config.AuthConfig{Type: "none", BaseURL: srv.URL + "/v1"}}}}
	if ids, err := ServedIDs(cfg, testClient, "sushi"); err != nil || !slices.Equal(ids, []string{"p/b"}) {
		t.Errorf("sushi served = %v err = %v, want [p/b]", ids, err)
	}
}
