package slotedit

import (
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/agentcaps"
)

// TestEditOptionsNamesWhereIDsCameFrom checks that a host edit's refusal of
// an unknown slot id names the registry, while the session's (IDsWhere "")
// keeps saying "on the model server": the user must be pointed at the list
// that was actually checked.
func TestEditOptionsNamesWhereIDsCameFrom(t *testing.T) {
	p := setup(t, applyBase)
	o := EditOptions(agentcaps.SlotDrivers(), []string{"m/a", "m/b", "m/c"}, "alpha", "in the registry")
	_, err := Apply(p, replace(`"m/b"`, `"m/zzz"`), o)
	if err == nil || !strings.Contains(err.Error(), `"m/zzz", which is not a model or alias in the registry`) {
		t.Fatalf("err = %v", err)
	}
	assertUntouched(t, p, applyBase)
}

// TestParseFlagsAndPatch checks the shared flag half both binaries use: a
// slot the agent does not declare, a duplicate slot or env key, a malformed
// pair and a set with nothing to change are refused with the words the
// commands print, so `wt-model profile slots` and `wt profile slots` cannot
// drift.
func TestParseFlagsAndPatch(t *testing.T) {
	d := agentcaps.SlotDrivers()
	if _, err := ParseSlotFlags(d, "claude", []string{"bogus=x"}); err == nil || !strings.Contains(err.Error(), "claude declares the slots") {
		t.Errorf("undeclared slot: err = %v", err)
	}
	if _, err := ParseSlotFlags(d, "claude", []string{"sonnet=a", "sonnet=b"}); err == nil || !strings.Contains(err.Error(), "given twice") {
		t.Errorf("duplicate slot: err = %v", err)
	}
	if _, err := ParseEnvFlags("env", []string{"K=1", "K=2"}); err == nil || !strings.Contains(err.Error(), "--env K given twice") {
		t.Errorf("duplicate env: err = %v", err)
	}
	if _, err := ParseKV("env", []string{"novalue"}); err == nil || !strings.Contains(err.Error(), "want KEY=VALUE") {
		t.Errorf("malformed pair: err = %v", err)
	}
	if _, err := NewPatch(nil, nil, nil, nil, nil); err == nil || !strings.HasPrefix(err.Error(), "nothing to change") {
		t.Errorf("empty set: err = %v", err)
	}
	neg := -1
	if _, err := NewPatch(nil, nil, nil, nil, &neg); err == nil || !strings.Contains(err.Error(), "--context -1") {
		t.Errorf("negative context: err = %v", err)
	}
	def, zero := "opus", 0
	p, err := NewPatch(map[string]string{"opus": "m/a"}, nil, []string{"X"}, &def, &zero)
	if err != nil || p.Slots["opus"] != "m/a" || *p.Default != "opus" || *p.Context != 0 || p.SetEnv != nil || p.UnsetEnv[0] != "X" {
		t.Errorf("patch = %+v, err = %v", p, err)
	}
}
