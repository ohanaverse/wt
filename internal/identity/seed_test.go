package identity

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

// seedDraftPath is the dated draft the shipped catalog was seeded from,
// relative to this package's directory.
const seedDraftPath = "../../../docs/superpowers/plans/2026-11-29-identity-seed-draft.toml"

// hypotheticalPrefix marks a draft row that was not registered when the
// draft was written; the catalog still lists the row, under its plain name.
const hypotheticalPrefix = "(hypothetical) "

// draftKeyPattern is a draft old_canonical that is a models.dev key
// (vendor/model); anything else there is a descriptor, and the identity
// then has no key.
var draftKeyPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)

// seedDeviation is a reviewed decision to depart from the draft for one
// row: map it to another identity (want), or leave it out of the catalog
// (omitted), so it resolves to nothing.
type seedDeviation struct {
	want    string // the identity_name the catalog gives the row; "" when omitted
	omitted bool   // the row is deliberately not in the catalog
	why     string
}

// seedDeviations lists the draft rows ("provider_id/model_name") the shipped
// catalog deliberately does not give the draft's identity. Every entry is a
// reviewed decision and says why in one line, and every key must be a draft
// row (a stale one fails the test).
var seedDeviations = map[string]seedDeviation{
	"openrouter/recursive/flint-v1.0:free": {
		omitted: true,
		why: "the draft doubts it is the flint revision the other rows serve (no models.dev canonical; " +
			"the paid flint-v1.0 is a 2026-11-16 closed-weights release) and it has no score; ruling R5 " +
			"leaves it unmatched until the owner records it with `wt-model identity add`",
	},
}

type seedDraft struct {
	Draft []struct {
		OldCanonical   string   `toml:"old_canonical"`
		IdentityFamily string   `toml:"identity_family"`
		IdentityName   string   `toml:"identity_name"`
		Rows           []string `toml:"rows"`
		Confidence     string   `toml:"confidence"`
		Note           string   `toml:"note"`
	} `toml:"draft"`
}

// TestShippedCatalogHasNoProblems: the seeded catalog must load with no
// note at all (every wt-model start would print one; an unknown key is a
// note too, so this also pins that the file uses only keys the format has)
// and must actually hold the seed, not an empty file.
func TestShippedCatalogHasNoProblems(t *testing.T) {
	l := Load("")
	if len(l.Notes) != 0 {
		t.Fatalf("notes = %v", l.Notes)
	}
	if n := len(l.Catalog.Entries()); n < 48 {
		t.Errorf("shipped catalog has %d entries, want at least 48", n)
	}
}

// TestSeedDraftRowsResolveToTheDraftIdentities holds the shipped catalog to
// the reviewed draft it was seeded from: every draft row resolves to the
// draft's identity (name and family), unless seedDeviations records why
// not; an identity whose draft old_canonical is a models.dev key carries
// exactly that key (the spelling modeltiers stores, and equal ignoring case,
// the comparison stage 3 makes), and one whose old_canonical is a descriptor
// carries none. The draft's pseudo-row entry (no identity_name) must stay
// without an identity, since those rows are never models.
func TestSeedDraftRowsResolveToTheDraftIdentities(t *testing.T) {
	data, err := os.ReadFile(seedDraftPath)
	if err != nil {
		t.Fatal(err)
	}
	var d seedDraft
	if _, err := toml.Decode(string(data), &d); err != nil {
		t.Fatal(err)
	}
	if len(d.Draft) == 0 {
		t.Fatal("draft has no entries")
	}
	c := Load("").Catalog
	draftRows := map[string]bool{}
	for _, e := range d.Draft {
		if e.IdentityName != "" {
			checkSeedKey(t, &c, e.IdentityName, e.OldCanonical)
		}
		for _, raw := range e.Rows {
			row := strings.TrimPrefix(raw, hypotheticalPrefix)
			draftRows[row] = true
			provider, model, ok := strings.Cut(row, "/")
			if !ok {
				t.Errorf("draft row %q has no provider", raw)
				continue
			}
			got, found := c.Resolve(provider, model)
			if e.IdentityName == "" {
				if !NoIdentity(provider, model) {
					t.Errorf("draft row %q has no identity but NoIdentity is false", row)
				}
				if found {
					t.Errorf("pseudo row %q resolves to %q", row, got.Name)
				}
				continue
			}
			want, wantFamily := e.IdentityName, e.IdentityFamily
			if dev, ok := seedDeviations[row]; ok {
				if dev.omitted {
					if found {
						t.Errorf("draft row %q is omitted on purpose but resolves to %q", row, got.Name)
					}
					continue
				}
				want, wantFamily = dev.want, ""
			}
			if !found {
				t.Errorf("draft row %q does not resolve (draft identity %q)", row, e.IdentityName)
				continue
			}
			if got.Name != want {
				t.Errorf("draft row %q resolves to %q, want %q", row, got.Name, want)
			}
			if wantFamily != "" && got.Family != wantFamily {
				t.Errorf("draft row %q: identity_family %q, want %q", row, got.Family, wantFamily)
			}
		}
	}
	for row, dev := range seedDeviations {
		if strings.TrimSpace(dev.why) == "" {
			t.Errorf("seedDeviations[%q] has no reason", row)
		}
		if !draftRows[row] {
			t.Errorf("seedDeviations[%q] names no draft row (a stale deviation)", row)
		}
		if dev.omitted == (dev.want != "") {
			t.Errorf("seedDeviations[%q] must either be omitted or name an identity, not both or neither", row)
		}
	}
}

// checkSeedKey holds the catalog entry name to the draft's old_canonical: a
// vendor/model key is the entry's models_dev_key exactly and ignoring case;
// a descriptor means no key.
func checkSeedKey(t *testing.T, c *Catalog, name, oldCanonical string) {
	t.Helper()
	e, ok := c.ByName(name)
	if !ok {
		t.Errorf("draft identity %q is not in the catalog", name)
		return
	}
	if !draftKeyPattern.MatchString(oldCanonical) {
		if e.ModelsDevKey != "" {
			t.Errorf("identity %q has models_dev_key %q, want none (draft old_canonical is %q)", name, e.ModelsDevKey, oldCanonical)
		}
		return
	}
	if e.ModelsDevKey != oldCanonical {
		t.Errorf("identity %q has models_dev_key %q, want %q as modeltiers stores it", name, e.ModelsDevKey, oldCanonical)
	}
	if !strings.EqualFold(e.ModelsDevKey, oldCanonical) {
		t.Errorf("identity %q: models_dev_key %q does not equal %q ignoring case", name, e.ModelsDevKey, oldCanonical)
	}
}
