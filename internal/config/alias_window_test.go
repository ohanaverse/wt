package config

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/tomlw"
)

// TestAddAliasLaysContextWindowAfterTargets pins the schema order of a new
// alias table (aliasSchemas): a row built with context_window before targets
// is written id, targets, context_window, so a hand edit and the writer agree
// on where the key sits and a later patch never moves it.
func TestAddAliasLaysContextWindowAfterTargets(t *testing.T) {
	path := scratchRegistry(t, aliasRegistry)
	if _, err := UpdateRegistry(func(d *RegistryDoc) error {
		row := tomlw.NewTable()
		row.Set("id", "alias/w")
		row.Set("context_window", int64(500000))
		row.Set("targets", []any{})
		if err := d.AddAlias(row); err != nil {
			return err
		}
		return d.SetAliasTargets("alias/w", []map[string]any{tgt("openrouter/x", 1)})
	}); err != nil {
		t.Fatal(err)
	}
	got := readFile(t, path)
	ti, ci := strings.Index(got, "targets = "), strings.Index(got, "context_window = 500000")
	if ti < 0 || ci < ti {
		t.Errorf("context_window is not laid out after targets (targets at %d, context_window at %d):\n%s", ti, ci, got)
	}
}

// TestSetAliasContextWindow pins the override writer: a positive n sets the
// key after targets, another n changes it, the same n writes nothing, 0
// removes it, a missing alias is ErrAliasNotFound, an out-of-range n is
// refused, and a redirect refuses, naming the alias whose window to set
// instead. Each is a patch of the one key, so a hand-written notes key
// survives.
func TestSetAliasContextWindow(t *testing.T) {
	path := scratchRegistry(t, aliasRegistry+`
[[aliases]]
id = "alias/new"
targets = [{ model = "openrouter/x" }]
notes = "keep me"

[[aliases]]
id = "alias/old"
redirect_to = "alias/new"
`)
	set := func(id string, n int) (bool, error) {
		return UpdateRegistry(func(d *RegistryDoc) error { return d.SetAliasContextWindow(id, n) })
	}
	if changed, err := set("alias/new", 500000); err != nil || !changed {
		t.Fatalf("set 500000 = (%v, %v)", changed, err)
	}
	got := readFile(t, path)
	ti, ci, ni := strings.LastIndex(got, "targets = ["), strings.Index(got, "context_window = 500000"), strings.Index(got, "notes = ")
	if ti < 0 || ci < ti || ni < 0 {
		t.Errorf("layout after set (targets %d, context_window %d, notes %d):\n%s", ti, ci, ni, got)
	}
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if a, _ := cfg.AliasByID("alias/new"); a.Malformed != "" || a.ContextWindow != 500000 {
		t.Errorf("alias after set = %+v", a)
	}
	if changed, err := set("alias/new", 500000); err != nil || changed {
		t.Errorf("same value again = (%v, %v), want (false, nil)", changed, err)
	}
	if changed, err := set("alias/new", 100000); err != nil || !changed {
		t.Errorf("change = (%v, %v)", changed, err)
	}
	if got := readFile(t, path); !strings.Contains(got, "context_window = 100000") || strings.Contains(got, "500000") {
		t.Errorf("value not replaced:\n%s", got)
	}
	if changed, err := set("alias/new", 0); err != nil || !changed {
		t.Errorf("clear = (%v, %v)", changed, err)
	}
	got = readFile(t, path)
	if strings.Contains(got, "context_window") || !strings.Contains(got, `notes = "keep me"`) {
		t.Errorf("clear left the wrong keys:\n%s", got)
	}
	if changed, err := set("alias/new", 0); err != nil || changed {
		t.Errorf("clear of an absent key = (%v, %v), want (false, nil)", changed, err)
	}
	if _, err := set("alias/none", 5); !errors.Is(err, ErrAliasNotFound) {
		t.Errorf("missing alias: %v", err)
	}
	for _, n := range []int{-1, math.MaxInt32 + 1} {
		if _, err := set("alias/new", n); err == nil || !strings.Contains(err.Error(), "whole number of tokens") {
			t.Errorf("n = %d: %v, want a refusal", n, err)
		}
	}
	if _, err := set("alias/old", 5000); err == nil || !strings.Contains(err.Error(), "alias/new") {
		t.Errorf("a redirect: %v, want a refusal naming alias/new", err)
	}
	if _, err := set("alias/old", 0); err == nil || !strings.Contains(err.Error(), "alias/new") {
		t.Errorf("clearing a redirect's: %v, want the same refusal", err)
	}
}

// TestRedirectAliasDropsContextWindow pins that turning an alias into a
// redirect removes its context_window with its targets: a redirect holds no
// window (the reader calls the key malformed on one), so keeping it would make
// the write fail validation where a dry run, which never writes, says it works.
func TestRedirectAliasDropsContextWindow(t *testing.T) {
	path := scratchRegistry(t, aliasRegistry+`
[[aliases]]
id = "alias/new"
targets = [{ model = "openrouter/x" }]

[[aliases]]
id = "alias/old"
targets = [{ model = "openrouter/x" }]
context_window = 500000
`)
	if _, err := UpdateRegistry(func(d *RegistryDoc) error { return d.RedirectAlias("alias/old", "alias/new") }); err != nil {
		t.Fatalf("RedirectAlias on an alias holding context_window: %v", err)
	}
	if got := readFile(t, path); strings.Contains(got, "context_window") || !strings.HasSuffix(got, "[[aliases]]\nid = \"alias/old\"\nredirect_to = \"alias/new\"\n") {
		t.Errorf("redirect row wrong:\n%s", got)
	}
}
