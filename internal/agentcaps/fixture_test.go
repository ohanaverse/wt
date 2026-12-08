package agentcaps

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
)

// TestModelAPIFixtureProfilesAreRealFiles checks the profiles member of
// docs/contracts/model-api.sample.json holds a real profiles.toml (one
// automatic profile that passes validation) and a real slot-profiles.toml
// (one usable slot profile with no static error). The fixture is what a
// reader of the wire contract copies: text in the other file's syntax, or in
// none, teaches the wrong format and passes every decode-only test.
func TestModelAPIFixtureProfilesAreRealFiles(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/contracts/model-api.sample.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Profiles struct {
			Automatic struct{ Text string } `json:"automatic"`
			Slots     struct{ Text string } `json:"slots"`
		} `json:"profiles"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	store, err := profiles.ParseStore([]byte(doc.Profiles.Automatic.Text))
	if err != nil || len(store.Profiles) != 1 {
		t.Fatalf("automatic = %+v, %v; want one [[profiles]] entry", store, err)
	}
	if err := profiles.Validate(store, ProfileMechanisms, RequiredMechanism); err != nil {
		t.Errorf("automatic profile fails validation: %v", err)
	}
	slots, err := profiles.ParseSlots([]byte(doc.Profiles.Slots.Text))
	if err != nil || len(slots.Profiles) != 1 || len(slots.Unknown) != 0 {
		t.Fatalf("slots = %+v, %v; want one [[profile]] entry and no unknown key", slots, err)
	}
	for _, c := range profiles.ValidateSlots(slots, SlotDrivers()) {
		if !c.Usable || c.Err != nil {
			t.Errorf("slot profile %s: usable %v, err %v", c.Label(), c.Usable, c.Err)
		}
	}
}
