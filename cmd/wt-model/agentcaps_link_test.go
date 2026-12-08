package main

import (
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/agentcaps"
)

// TestAgentcapsLinksIntoWtModel builds wt-model's tests against
// internal/agentcaps, the host-safe agent capability tables the profile
// commands validate with (wt-model may not link internal/agents). It fails to
// compile if agentcaps grew an import cycle with this binary's packages, and
// it pins that the host knows claude's slots, so a host-side slot check is
// never run against empty tables. The non-test closure check
// (internal/depcheck's TestModelServerBinaryStaysOffTheSessionPackages)
// covers agentcaps once wt-model's own code imports it;
// agentcaps' TestAgentcapsLinksOnlyProfiles keeps its closure inside
// profiles', which wt-model already links.
func TestAgentcapsLinksIntoWtModel(t *testing.T) {
	if !agentcaps.Known("claude") {
		t.Fatal(`agentcaps.Known("claude") = false`)
	}
	if got := agentcaps.SlotDrivers().Slots("claude"); len(got) == 0 {
		t.Fatal("agentcaps.SlotDrivers().Slots(claude) is empty")
	}
}
