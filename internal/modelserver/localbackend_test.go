package modelserver

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/localmodels"
	"github.com/ohanaverse/wt/internal/modelapi"
	"github.com/ohanaverse/wt/internal/profiles"
)

// TestLocalControlHidesUnservableModels pins that a local-only token is not
// offered a local model the gateway never forwards to (another backend, or an
// address off this host): it would load the model and then get only 404s.
func TestLocalControlHidesUnservableModels(t *testing.T) {
	cfg := controlCfg()
	cfg.Providers = append(cfg.Providers, config.Provider{ID: "omlx-6bit", Location: config.LocationLocal,
		Auth: config.AuthConfig{BaseURL: "http://192.168.1.5:8000"}})
	cfg.Models = append(cfg.Models, config.Model{ID: "omlx-6bit/lan", ProviderID: "omlx-6bit", ModelName: "lan"})
	_, ts, _ := localControlServer(t, func(d *Deps) { d.Config = func() *config.Config { return cfg } })

	var c modelapi.Catalog
	getAs(t, ts, "/control/v1/catalog", localAuth, &c)
	listed := map[string]bool{}
	for _, r := range c.Rows {
		listed[r.ID] = true
	}
	if !listed["omlx/a"] || !listed["ollama/q"] || !listed["omlx/found"] {
		t.Fatalf("the catalog lost a servable model: %v", listed)
	}
	for _, id := range []string{"mtplx/x", "llamacpp/l", "omlx-6bit/lan"} {
		if listed[id] {
			t.Errorf("the catalog lists %s", id)
		}
		st, b := callAuth(t, ts, "GET", "/control/v1/resolve?model="+url.QueryEscape(id), "", localAuth)
		wantAPIError(t, st, b, http.StatusNotFound, modelapi.CodeUnknownModel)
		st, b = callAuth(t, ts, "POST", "/control/v1/start", `{"model":"`+id+`"}`, localAuth)
		wantAPIError(t, st, b, http.StatusNotFound, modelapi.CodeUnknownModel)
	}
}

// TestLocalProfilesHideUnservableModels pins that a local-only token is not
// given a profile naming a model the gateway never forwards to.
func TestLocalProfilesHideUnservableModels(t *testing.T) {
	keep := newProfileFilter(controlCfg())
	slot := func(id string) profiles.SlotProfile {
		return profiles.SlotProfile{Name: "p", Agent: "claude", Default: "opus", Slots: map[string]string{"opus": id}}
	}
	for id, want := range map[string]bool{"omlx/a": true, "omlx/stopped": true, "mtplx/x": false, "mtplx/unregistered": false} {
		if got := keep.Slot(slot(id)); got != want {
			t.Errorf("slot profile naming %s kept = %v, want %v", id, got, want)
		}
		if _, got := keep.Auto(profiles.Profile{Agent: "claude", Match: "model", Model: id}); got != want {
			t.Errorf("automatic profile matching %s kept = %v, want %v", id, got, want)
		}
	}
}

// TestLocalPolicyUnservableFamilyIsNotFound pins that a name the gateway can
// never forward to is a no, not a 503, while its family cannot list its
// models: a client retries a 503, and no retry could ever succeed.
func TestLocalPolicyUnservableFamilyIsNotFound(t *testing.T) {
	s, setSnap := unlistedServer(t, localProxy(), false)
	snap := localSnap()
	snap.Providers = map[string]localmodels.Status{"mtplx": localmodels.StatusUnreachable}
	setSnap(snap)
	for _, id := range []string{"mtplx/none", "mtplx/x", "rec/flint", "sushi/none"} {
		wantAllowed(t, s, id, false)
	}
}
