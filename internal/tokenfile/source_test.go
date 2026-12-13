package tokenfile

import "testing"

// TestStaticSourceAndDefaultStore pins that a fixed Store satisfies Source
// and returns the same store every time, that NewDefaultStore holds exactly
// the default entry with every grant, and that an empty token yields a store
// that matches nothing (not even an empty presented value). The server and
// gateway build their string-token convenience on these.
func TestStaticSourceAndDefaultStore(t *testing.T) {
	st := NewDefaultStore(tok("a"))
	var src Source = StaticSource(st)
	if src.Current() != st || src.Current() != st {
		t.Fatal("StaticSource must return its store every time")
	}
	e, ok := st.Match(tok("a"))
	if !ok || e.Name != DefaultName || !e.HeaderMode || !e.Admin {
		t.Fatalf("default match = %v, %v", e, ok)
	}
	if _, ok := st.Match(tok("b")); ok {
		t.Fatal("a different token matched")
	}
	empty := NewDefaultStore("")
	for _, p := range []string{"", tok("a")} {
		if _, ok := empty.Match(p); ok {
			t.Fatal("an empty-token store matched")
		}
	}
	two := NewStaticStore(Entry{Name: DefaultName, Token: tok("a")}, Entry{Name: "ci", Token: tok("c")})
	if e, ok := two.Match(tok("c")); !ok || e.Name != "ci" {
		t.Fatalf("static store match = %v, %v", e, ok)
	}
}
