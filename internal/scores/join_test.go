package scores

import "testing"

func joinFixture(t *testing.T) (Joiner, Index) {
	t.Helper()
	data := models(
		"[[models]]\nidentity_name = \"qwen3.8-27b\"\ndisplay = \"S39\"\nsort = 39.4\n",
		"[[models]]\nidentity_name = \"glm-5.3\"\ndisplay = \"-\"\n",
	)
	res := Parse(data, testCatalog(t))
	if res.Index.Len() != 2 {
		t.Fatalf("fixture Len = %d, notes %q", res.Index.Len(), res.Notes)
	}
	return NewJoiner(testCatalog(t), res.Index), res.Index
}

// TestJoinerJoinsRowsThroughTheCatalog pins the join: a row the catalog knows
// takes the score of its identity (every build of one model shares it), a "-"
// entry is Scored but not scored, and an unlisted known row is matched only.
func TestJoinerJoinsRowsThroughTheCatalog(t *testing.T) {
	join, _ := joinFixture(t)

	j := join("omlx", "Qwen3.8-27B-8bit")
	if !j.Matched || !j.Scored || j.Identity.Name != "qwen3.8-27b" || j.Entry.Display != "S39" {
		t.Errorf("omlx row = %+v", j)
	}
	if k := join("ollama", "qwen3.8:27b-mlx"); !k.Scored || k.Entry != j.Entry {
		t.Errorf("another build did not join to the same entry: %+v", k)
	}
	g := join("ollama", "glm-5.3:cloud")
	if !g.Matched || !g.Scored || g.Entry.Scored() {
		t.Errorf("dash entry = %+v", g)
	}
	if z := join("ollama", "zzz"); z.Matched || z.Scored {
		t.Errorf("unlisted row = %+v", z)
	}
}

// TestJoinerLeavesNonModelRowsAlone pins that the rows that name no model
// (a subscription alias, a native row) get the zero Joined.
func TestJoinerLeavesNonModelRowsAlone(t *testing.T) {
	join, _ := joinFixture(t)
	for _, row := range [][2]string{{"claude", "opusplan"}, {"ollama", "native"}} {
		if j := join(row[0], row[1]); j.Matched || j.Scored || j.Identity.Name != "" || j.Entry != (Entry{}) {
			t.Errorf("%v = %+v", row, j)
		}
	}
}

// TestJoinerWithoutACatalogOrIndex pins the degenerate cases: a nil catalog
// joins nothing and never panics; an empty index keeps the catalog's match
// and scores nothing.
func TestJoinerWithoutACatalogOrIndex(t *testing.T) {
	_, ix := joinFixture(t)
	nilCat := NewJoiner(nil, ix)
	for _, row := range [][2]string{{"omlx", "Qwen3.8-27B-8bit"}, {"ollama", "glm-5.3:cloud"}, {"ollama", "zzz"}} {
		if j := nilCat(row[0], row[1]); j.Matched || j.Scored || j.Identity.Name != "" {
			t.Errorf("nil catalog %v = %+v", row, j)
		}
	}

	empty := NewJoiner(testCatalog(t), Index{})
	if j := empty("omlx", "Qwen3.8-27B-8bit"); !j.Matched || j.Scored || j.Identity.Name != "qwen3.8-27b" {
		t.Errorf("empty index, known row = %+v", j)
	}
	if j := empty("ollama", "zzz"); j.Matched || j.Scored {
		t.Errorf("empty index, unknown row = %+v", j)
	}
	if j := NewJoiner(nil, Index{})("a", "b"); j.Matched || j.Scored {
		t.Errorf("nil catalog and empty index = %+v", j)
	}
}

// TestJoinerJoinsAFileThatUsesASupersededName pins that a file naming an old
// identity still scores the current one's rows.
func TestJoinerJoinsAFileThatUsesASupersededName(t *testing.T) {
	cat := testCatalog(t)
	res := Parse(models("[[models]]\nidentity_name = \"qwen3.8-27b-old\"\ndisplay = \"S7\"\nsort = 7\n"), cat)
	j := NewJoiner(cat, res.Index)("omlx", "Qwen3.8-27B-8bit")
	if !j.Matched || !j.Scored || j.Entry.Display != "S7" {
		t.Errorf("joined = %+v", j)
	}
}

// TestJoinerNeverReachesAnIdentityTheCatalogLacks pins that a scored identity
// the catalog does not know stays in the index but is only reachable by a row
// the catalog resolves, so no row joins it.
func TestJoinerNeverReachesAnIdentityTheCatalogLacks(t *testing.T) {
	cat := testCatalog(t)
	res := Parse(models(entry("not-in-catalog")), cat)
	if res.Index.Len() != 1 {
		t.Fatalf("Len = %d", res.Index.Len())
	}
	join := NewJoiner(cat, res.Index)
	for _, row := range [][2]string{{"ollama", "not-in-catalog"}, {"x", "not-in-catalog"}, {"ollama", "glm-5.3:cloud"}} {
		if j := join(row[0], row[1]); j.Scored {
			t.Errorf("%v joined an identity the catalog lacks: %+v", row, j)
		}
	}
}
