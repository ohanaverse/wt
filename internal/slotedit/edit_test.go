package slotedit

import (
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
)

// fixture is shaped like a real hand-annotated slot-profiles.toml: a file
// header comment, entries with leading comment blocks, a comment directly
// above [profile.env] inside an entry, and a config_content subtable.
const fixture = `# Slot profiles: named sets of models.
# Hand-written.

# First entry.
[[profile]]
name    = "alpha"
agent   = "claude"
default = "sonnet"

[profile.slots]
fable  = "ollama/a:cloud"
opus   = "ollama/b:cloud"
sonnet = "ollama/c:cloud"
haiku  = "ollama/d:cloud"

# Second entry, two lines
# of comment.
[[profile]]
name    = "beta"
agent   = "claude"
default = "sonnet"

[profile.slots]
opus   = "ollama/b:cloud"
sonnet = "ollama/c:cloud"

# Send the summarizer to the cloud.
[profile.env]
REMEMBER_MODEL = "ollama/c:cloud"
# Declares the real window.
CLAUDE_CODE_MAX_CONTEXT_TOKENS = "245760"

[profile.config_content.modelOverrides]
"claude-sonnet-4-6" = "ollama/c:cloud"

# Third entry.
[[profile]]   # trailing comment on the header
name    = "gamma"
agent   = "claude"
default = "opus"

[profile.slots]
opus = "openrouter/x"
`

// mustParse fails the test unless out parses as slot-profiles.toml, and
// returns its profiles.
func mustParse(t *testing.T, out []byte) []profiles.SlotProfile {
	t.Helper()
	st, err := profiles.ParseSlots(out)
	if err != nil {
		t.Fatalf("result does not parse: %v\n%s", err, out)
	}
	if len(st.Unknown) > 0 {
		t.Fatalf("result has unknown keys %v\n%s", st.Unknown, out)
	}
	return st.Profiles
}

// replaceOnce returns s with old replaced by new, failing unless old occurs
// exactly once: the expected output of an edit is the input with one exact
// textual change, so every other byte is pinned.
func replaceOnce(t *testing.T, s, old, new string) string {
	t.Helper()
	if n := strings.Count(s, old); n != 1 {
		t.Fatalf("expected %q once in the fixture, found %d", old, n)
	}
	return strings.Replace(s, old, new, 1)
}

func assertBytes(t *testing.T, got []byte, want string) {
	t.Helper()
	if string(got) != want {
		t.Fatalf("output differs\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

var sample = profiles.SlotProfile{
	Name:    "new-one",
	Agent:   "claude",
	Default: "sonnet",
	Slots: map[string]string{
		"haiku":  "ollama/d:cloud",
		"sonnet": "ollama/c:cloud",
		"fable":  "ollama/a:cloud",
	},
	Env: map[string]string{"ZED": "1", "ALPHA": "two words"},
}

const sampleText = `# A new profile.
# Second line.
[[profile]]
name    = "new-one"
agent   = "claude"
default = "sonnet"

[profile.slots]
fable  = "ollama/a:cloud"
sonnet = "ollama/c:cloud"
haiku  = "ollama/d:cloud"

[profile.env]
ALPHA = "two words"
ZED = "1"
`

// TestAddToEmptyAndMissingFile checks that Add on a missing (nil) or empty
// file writes exactly one entry in the hand-written layout, with no leading
// blank line, and that the result parses: `wt-model profile slots add`
// creates the file in a wt-model home that has none.
func TestAddToEmptyAndMissingFile(t *testing.T) {
	for name, src := range map[string][]byte{"nil": nil, "empty": []byte("")} {
		t.Run(name, func(t *testing.T) {
			out, err := Add(src, sample, "A new profile.\nSecond line.")
			if err != nil {
				t.Fatal(err)
			}
			assertBytes(t, out, sampleText)
			ps := mustParse(t, out)
			if len(ps) != 1 || ps[0].Name != "new-one" || ps[0].Slots["fable"] != "ollama/a:cloud" || ps[0].Env["ALPHA"] != "two words" {
				t.Fatalf("parsed %+v", ps)
			}
		})
	}
}

// TestAddKeepsExistingBytes checks that Add only appends: the old file is a
// byte-for-byte prefix of the result, separated by one blank line, and a
// file without a trailing newline gets one. The file is hand-annotated, so
// an add must never reflow what is there.
func TestAddKeepsExistingBytes(t *testing.T) {
	out, err := Add([]byte(fixture), sample, "")
	if err != nil {
		t.Fatal(err)
	}
	body := strings.SplitN(sampleText, "[[profile]]", 2)[1]
	assertBytes(t, out, fixture+"\n[[profile]]"+body)
	if ps := mustParse(t, out); len(ps) != 4 {
		t.Fatalf("got %d profiles", len(ps))
	}

	noNL := strings.TrimSuffix(fixture, "\n")
	out, err = Add([]byte(noNL), sample, "")
	if err != nil {
		t.Fatal(err)
	}
	assertBytes(t, out, fixture+"\n[[profile]]"+body)

	// A file that already ends in a blank line gets no second one.
	out, err = Add([]byte(fixture+"\n"), sample, "")
	if err != nil {
		t.Fatal(err)
	}
	assertBytes(t, out, fixture+"\n[[profile]]"+body)
}

// TestAddDuplicateName checks that Add refuses a name an entry already has,
// so a second add cannot create an ambiguous file.
func TestAddDuplicateName(t *testing.T) {
	p := sample
	p.Name = "beta"
	if _, err := Add([]byte(fixture), p, ""); err == nil {
		t.Fatal("expected an error for a duplicate name")
	}
}

// TestAddRefusesFieldsItCannotWrite checks that Add errors rather than
// silently dropping args, config_content or wrapper.
func TestAddRefusesFieldsItCannotWrite(t *testing.T) {
	p := sample
	p.Args = []string{"--x"}
	if _, err := Add(nil, p, ""); err == nil {
		t.Fatal("expected an error for args")
	}
}

// TestSetReplacesSlotLineOnly checks that changing one slot rewrites only
// that line, keeping the entry's alignment, and nothing else in the file.
func TestSetReplacesSlotLineOnly(t *testing.T) {
	out, err := Set([]byte(fixture), "beta", Patch{Slots: map[string]string{"sonnet": "openrouter/new"}})
	if err != nil {
		t.Fatal(err)
	}
	want := replaceOnce(t, fixture,
		"opus   = \"ollama/b:cloud\"\nsonnet = \"ollama/c:cloud\"\n\n# Send",
		"opus   = \"ollama/b:cloud\"\nsonnet = \"openrouter/new\"\n\n# Send")
	assertBytes(t, out, want)
	mustParse(t, out)
}

// TestSetDefaultKeepsTrailingComment checks that replacing a value keeps the
// key's padding and any comment after the value.
func TestSetDefaultKeepsTrailingComment(t *testing.T) {
	src := "[[profile]]\nname = \"a\"\nagent = \"claude\"\ndefault   = \"sonnet\"  # why\n\n[profile.slots]\nopus = \"x\"\nsonnet = \"y\"\n"
	d := "opus"
	out, err := Set([]byte(src), "a", Patch{Default: &d})
	if err != nil {
		t.Fatal(err)
	}
	assertBytes(t, out, replaceOnce(t, src, `default   = "sonnet"  # why`, `default   = "opus"  # why`))
}

// TestSetAddsMissingSlotAndEnvTable checks that a slot the entry lacks is
// added at the end of its table (before the comment that sits above the next
// table), and that an entry without [profile.env] gains one at the end of
// its block, before the blank line that separates it from the next entry.
// The comments of both entries stay as they were.
func TestSetAddsMissingSlotAndEnvTable(t *testing.T) {
	out, err := Set([]byte(fixture), "alpha", Patch{SetEnv: map[string]string{"B": "2", "A": "1"}})
	if err != nil {
		t.Fatal(err)
	}
	want := replaceOnce(t, fixture,
		"haiku  = \"ollama/d:cloud\"\n\n# Second entry",
		"haiku  = \"ollama/d:cloud\"\n\n[profile.env]\nA = \"1\"\nB = \"2\"\n\n# Second entry")
	assertBytes(t, out, want)
	mustParse(t, out)

	out, err = Set([]byte(fixture), "beta", Patch{Slots: map[string]string{"haiku": "h", "fable": "f"}})
	if err != nil {
		t.Fatal(err)
	}
	want = replaceOnce(t, fixture,
		"sonnet = \"ollama/c:cloud\"\n\n# Send",
		"sonnet = \"ollama/c:cloud\"\nfable  = \"f\"\nhaiku  = \"h\"\n\n# Send")
	assertBytes(t, out, want)
	mustParse(t, out)

	// The last entry, in a file with no trailing newline, gains a table.
	noNL := strings.TrimSuffix(fixture, "\n")
	out, err = Set([]byte(noNL), "gamma", Patch{SetEnv: map[string]string{"K": "v"}})
	if err != nil {
		t.Fatal(err)
	}
	assertBytes(t, out, fixture+"\n[profile.env]\nK = \"v\"\n")
	mustParse(t, out)
}

// TestSetUnsetEnvRemovesLineOnly checks that unsetting an env key removes
// that one line, and leaves the comment above it and the table alone.
func TestSetUnsetEnvRemovesLineOnly(t *testing.T) {
	out, err := Set([]byte(fixture), "beta", Patch{UnsetEnv: []string{"REMEMBER_MODEL"}})
	if err != nil {
		t.Fatal(err)
	}
	assertBytes(t, out, replaceOnce(t, fixture, "REMEMBER_MODEL = \"ollama/c:cloud\"\n", ""))
	mustParse(t, out)

	if _, err := Set([]byte(fixture), "beta", Patch{UnsetEnv: []string{"NOPE"}}); err == nil {
		t.Fatal("expected an error for an env key the entry does not set")
	}
}

// TestSetKeepsSubtablesAndMidEntryComments checks that editing env in an
// entry with a comment above [profile.env], comments between env keys and a
// [profile.config_content.modelOverrides] subtable changes the targeted lines
// only: a replaced key in place, a new key after the table's last key.
func TestSetKeepsSubtablesAndMidEntryComments(t *testing.T) {
	out, err := Set([]byte(fixture), "beta", Patch{SetEnv: map[string]string{
		"REMEMBER_MODEL": "ollama/z:cloud",
		"NEW_KEY":        "n",
	}})
	if err != nil {
		t.Fatal(err)
	}
	want := replaceOnce(t, fixture, "REMEMBER_MODEL = \"ollama/c:cloud\"", "REMEMBER_MODEL = \"ollama/z:cloud\"")
	want = replaceOnce(t, want, "CLAUDE_CODE_MAX_CONTEXT_TOKENS = \"245760\"\n", "CLAUDE_CODE_MAX_CONTEXT_TOKENS = \"245760\"\nNEW_KEY = \"n\"\n")
	assertBytes(t, out, want)
	ps := mustParse(t, out)
	if ps[1].ConfigContent == nil {
		t.Fatal("config_content lost")
	}
}

// TestSetAmbiguousName checks that Set and Remove refuse a name two entries
// share, and a name no entry has: an edit must never guess its target.
func TestSetAmbiguousName(t *testing.T) {
	src := fixture + "\n[[profile]]\nname = \"beta\"\nagent = \"claude\"\ndefault = \"opus\"\n"
	if _, err := Set([]byte(src), "beta", Patch{Slots: map[string]string{"opus": "x"}}); err == nil {
		t.Fatal("expected an error for an ambiguous name")
	}
	if _, err := Remove([]byte(src), "beta"); err == nil {
		t.Fatal("expected Remove to refuse an ambiguous name")
	}
	if _, err := Set([]byte(fixture), "nope", Patch{}); err == nil {
		t.Fatal("expected an error for a missing name")
	}
	if _, err := Remove([]byte(fixture), "nope"); err == nil {
		t.Fatal("expected Remove to refuse a missing name")
	}
}

// TestRemoveTakesCommentBlockNotHeader checks that removing the first entry
// takes its comment block but keeps the file header, which a blank line
// separates from the entry.
func TestRemoveTakesCommentBlockNotHeader(t *testing.T) {
	out, err := Remove([]byte(fixture), "alpha")
	if err != nil {
		t.Fatal(err)
	}
	first := fixture[strings.Index(fixture, "# First entry."):strings.Index(fixture, "# Second entry")]
	assertBytes(t, out, replaceOnce(t, fixture, first, ""))
	ps := mustParse(t, out)
	if len(ps) != 2 || ps[0].Name != "beta" {
		t.Fatalf("parsed %+v", ps)
	}
	if !strings.HasPrefix(string(out), "# Slot profiles: named sets of models.\n# Hand-written.\n\n# Second entry") {
		t.Fatalf("header lost:\n%s", out)
	}
}

// TestRemoveMiddleEntryLeavesNeighbours checks that removing the middle
// entry takes its comment block, its mid-entry comments and its subtables,
// and leaves both neighbours (and the last entry's comment block) intact.
func TestRemoveMiddleEntryLeavesNeighbours(t *testing.T) {
	out, err := Remove([]byte(fixture), "beta")
	if err != nil {
		t.Fatal(err)
	}
	mid := fixture[strings.Index(fixture, "# Second entry"):strings.Index(fixture, "# Third entry.")]
	assertBytes(t, out, replaceOnce(t, fixture, mid, ""))
	ps := mustParse(t, out)
	if len(ps) != 2 || ps[0].Name != "alpha" || ps[1].Name != "gamma" {
		t.Fatalf("parsed %+v", ps)
	}
}

// TestRemoveLastEntry checks that removing the last entry also drops the
// blank separator before it, so the file still ends in exactly one newline.
func TestRemoveLastEntry(t *testing.T) {
	out, err := Remove([]byte(fixture), "gamma")
	if err != nil {
		t.Fatal(err)
	}
	cut := fixture[:strings.Index(fixture, "# Third entry.")]
	assertBytes(t, out, strings.TrimSuffix(cut, "\n"))
	mustParse(t, out)

	// The only entry: the header survives, ending in one newline.
	only := "# header\n\n# c\n[[profile]]\nname = \"a\"\n"
	out, err = Remove([]byte(only), "a")
	if err != nil {
		t.Fatal(err)
	}
	assertBytes(t, out, "# header\n")
}

// TestLeadingComments checks the one definition of "the comment belongs to
// the entry below": a contiguous # block directly above [[profile]]; a
// block cut off by a blank line, or a file header, belongs to no entry.
func TestLeadingComments(t *testing.T) {
	src := `# file header

# about a
#   indented
#
[[profile]]
name = "a"

[[profile]]
name = "b"

# orphan, separated by a blank line

[[profile]]
name = "c"
`
	got := LeadingComments([]byte(src))
	want := map[string]string{"a": "about a\n  indented\n", "b": "", "c": ""}
	if len(got) != len(want) {
		t.Fatalf("got %q", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: got %q want %q", k, got[k], v)
		}
	}
	if fc := LeadingComments([]byte(fixture)); fc["beta"] != "Second entry, two lines\nof comment." || fc["alpha"] != "First entry." {
		t.Errorf("fixture comments %q", fc)
	}
}

// twoWithDivider has a divider paragraph between two entries and notes after
// the last one: comment paragraphs that belong to no entry.
const twoWithDivider = `# about a
[[profile]]
name = "a"
agent = "claude"
default = "opus"

[profile.slots]
opus = "x"

# ---- cloud-only profiles below ----

# about b
[[profile]]
name = "b"
agent = "claude"
default = "opus"

[profile.slots]
opus = "y"

# Notes: a commented-out entry
# [[profile]]
# name = "c"
`

// TestRemoveKeepsDividerParagraph checks that removing the entry above a
// divider paragraph removes the entry and the blank line after it, but not
// the divider, which belongs to no entry.
func TestRemoveKeepsDividerParagraph(t *testing.T) {
	out, err := Remove([]byte(twoWithDivider), "a")
	if err != nil {
		t.Fatal(err)
	}
	a := twoWithDivider[:strings.Index(twoWithDivider, "# ---- cloud")]
	assertBytes(t, out, replaceOnce(t, twoWithDivider, a, ""))
	mustParse(t, out)
}

// TestRemoveLastKeepsNotesAtEOF checks that removing the last entry keeps
// the notes and commented-out entry that follow it, with one blank line
// between them and what precedes.
func TestRemoveLastKeepsNotesAtEOF(t *testing.T) {
	out, err := Remove([]byte(twoWithDivider), "b")
	if err != nil {
		t.Fatal(err)
	}
	b := twoWithDivider[strings.Index(twoWithDivider, "# about b"):strings.Index(twoWithDivider, "# Notes:")]
	assertBytes(t, out, replaceOnce(t, twoWithDivider, b, ""))
	if ps := mustParse(t, out); len(ps) != 1 || ps[0].Name != "a" {
		t.Fatalf("parsed %+v", ps)
	}
}

// TestSetAddsTableAboveDivider checks that a table Set adds goes right
// after the entry's last key, above a divider paragraph that follows it.
func TestSetAddsTableAboveDivider(t *testing.T) {
	out, err := Set([]byte(twoWithDivider), "a", Patch{SetEnv: map[string]string{"K": "v"}})
	if err != nil {
		t.Fatal(err)
	}
	assertBytes(t, out, replaceOnce(t, twoWithDivider,
		"opus = \"x\"\n\n# ----",
		"opus = \"x\"\n\n[profile.env]\nK = \"v\"\n\n# ----"))
	mustParse(t, out)

	out, err = Set([]byte(twoWithDivider), "b", Patch{SetEnv: map[string]string{"K": "v"}})
	if err != nil {
		t.Fatal(err)
	}
	assertBytes(t, out, replaceOnce(t, twoWithDivider,
		"opus = \"y\"\n\n# Notes",
		"opus = \"y\"\n\n[profile.env]\nK = \"v\"\n\n# Notes"))
	mustParse(t, out)
}

// TestRefusesMultilineStrings checks that Add, Set and Remove refuse a file
// with a multi-line string, which the line-based scanner cannot follow, but
// not a triple quote inside a comment.
func TestRefusesMultilineStrings(t *testing.T) {
	for _, delim := range []string{`"""`, `'''`} {
		src := "[[profile]]\nname = \"a\"\n[profile.env]\nNOTE = " + delim + "\n[[profile]]\n" + delim + "\n"
		if _, err := Set([]byte(src), "a", Patch{SetEnv: map[string]string{"K": "v"}}); err == nil {
			t.Errorf("Set: expected an error for %s", delim)
		}
		if _, err := Remove([]byte(src), "a"); err == nil {
			t.Errorf("Remove: expected an error for %s", delim)
		}
		if _, err := Add([]byte(src), sample, ""); err == nil {
			t.Errorf("Add: expected an error for %s", delim)
		}
	}
	if _, err := Remove([]byte("# a \"\"\" in a comment\n"+fixture), "alpha"); err != nil {
		t.Errorf("a triple quote in a comment: %v", err)
	}
}

// TestSetRefusesInlineAndDottedTables checks that Set refuses an entry that
// writes slots or env as an inline table or as dotted keys, where adding a
// [profile.slots] or [profile.env] table would redefine it.
func TestSetRefusesInlineAndDottedTables(t *testing.T) {
	for _, body := range []string{
		"slots = { opus = \"x\" }\n",
		"env = { K = \"v\" }\n",
		"slots.opus = \"x\"\n",
		"env . K = \"v\"\n",
	} {
		src := "[[profile]]\nname = \"a\"\nagent = \"claude\"\ndefault = \"opus\"\n" + body
		if _, err := Set([]byte(src), "a", Patch{Slots: map[string]string{"opus": "y"}}); err == nil {
			t.Errorf("expected an error for %q", body)
		}
	}
}

// TestSetRefusesBadPatches checks the patch errors: a key both set and
// unset, and an empty slot id.
func TestSetRefusesBadPatches(t *testing.T) {
	if _, err := Set([]byte(fixture), "beta", Patch{SetEnv: map[string]string{"K": "v"}, UnsetEnv: []string{"K"}}); err == nil {
		t.Error("expected an error for a key both set and unset")
	}
	if _, err := Set([]byte(fixture), "beta", Patch{Slots: map[string]string{"opus": ""}}); err == nil {
		t.Error("expected an error for an empty slot id")
	}
}

// TestSetReplacesLiteralString checks that a single-quoted literal value is
// replaced in place (written back as a basic string), keeping its padding
// and trailing comment.
func TestSetReplacesLiteralString(t *testing.T) {
	src := "[[profile]]\nname = \"a\"\n\n[profile.slots]\nopus  = 'C:\\x' # note\n"
	out, err := Set([]byte(src), "a", Patch{Slots: map[string]string{"opus": "y"}})
	if err != nil {
		t.Fatal(err)
	}
	assertBytes(t, out, replaceOnce(t, src, `opus  = 'C:\x' # note`, `opus  = "y" # note`))
}

// TestAddRefusesConfigContentAndWrapper complements the args case: Add
// writes neither, so it must refuse rather than drop them.
func TestAddRefusesConfigContentAndWrapper(t *testing.T) {
	p := sample
	p.ConfigContent = map[string]any{"k": "v"}
	if _, err := Add(nil, p, ""); err == nil {
		t.Error("expected an error for config_content")
	}
	p = sample
	p.Wrapper = &profiles.WrapperSpec{}
	if _, err := Add(nil, p, ""); err == nil {
		t.Error("expected an error for wrapper")
	}
}

// TestRepointRewritesOnlyTheMatchingValues pins #687's text half: every slot
// value (and env value) equal to the old id becomes the new one, padding,
// comments and every other byte stay, a value that merely contains the old id
// is left alone, the changed profiles are named in file order, and a second
// run changes nothing (idempotent, so every session machine can run it).
func TestRepointRewritesOnlyTheMatchingValues(t *testing.T) {
	src := strings.NewReplacer(
		`opus   = "ollama/b:cloud"
sonnet = "ollama/c:cloud"

# Send`, `opus   = "alias/old"
sonnet = "alias/old-extra"

# Send`,
		`fable  = "ollama/a:cloud"`, `fable  = "alias/old"   # keep this comment`,
		`REMEMBER_MODEL = "ollama/c:cloud"`, `REMEMBER_MODEL = "alias/old"`,
	).Replace(fixture)
	out, changed, err := Repoint([]byte(src), "alias/old", "alias/new")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.NewReplacer(
		`fable  = "alias/old"   # keep this comment`, `fable  = "alias/new"   # keep this comment`,
		`opus   = "alias/old"`, `opus   = "alias/new"`,
		`REMEMBER_MODEL = "alias/old"`, `REMEMBER_MODEL = "alias/new"`,
	).Replace(src)
	if string(out) != want {
		t.Errorf("Repoint =\n%s\nwant\n%s", out, want)
	}
	if strings.Join(changed, ",") != "alpha,beta" {
		t.Errorf("changed = %v, want alpha,beta in file order", changed)
	}
	if !strings.Contains(string(out), `"alias/old-extra"`) {
		t.Error("a value that only contains the old id was rewritten")
	}
	mustParse(t, out)
	again, changed2, err := Repoint(out, "alias/old", "alias/new")
	if err != nil || changed2 != nil || string(again) != string(out) {
		t.Errorf("second Repoint = %v, %v; want no change", changed2, err)
	}
	none, changed3, err := Repoint([]byte(fixture), "alias/old", "alias/new")
	if err != nil || changed3 != nil || string(none) != fixture {
		t.Errorf("no profile uses the id: %v %v", changed3, err)
	}
	if _, _, err := Repoint(nil, "", "x"); err == nil {
		t.Error("an empty id was accepted")
	}
}

// TestRepointRefusesAnInlineSlotsTable pins that a profile whose slots are an
// inline table and mention the old id is refused (as Set refuses it), not
// skipped: skipping would leave it on the id the redirect sweep removes.
func TestRepointRefusesAnInlineSlotsTable(t *testing.T) {
	src := "[[profile]]\nname = \"p\"\nagent = \"claude\"\ndefault = \"opus\"\nslots = { opus = \"alias/old\" }\n"
	if _, _, err := Repoint([]byte(src), "alias/old", "alias/new"); err == nil || !strings.Contains(err.Error(), "inline table") {
		t.Errorf("err = %v, want an inline-table refusal", err)
	}
	if out, changed, err := Repoint([]byte(src), "alias/other", "alias/new"); err != nil || changed != nil || string(out) != src {
		t.Errorf("an inline table without the id: %v %v", changed, err)
	}
}

// TestRepointWholeIdOnlyWhenRefusing pins that the inline-table and dotted-key
// refusals match the old id whole: a longer id sharing it as a prefix must
// not block the repoint.
func TestRepointWholeIdOnlyWhenRefusing(t *testing.T) {
	inline := "[[profile]]\nname = \"p\"\nagent = \"claude\"\ndefault = \"opus\"\nslots = { opus = \"alias/main-2\" }\n"
	if out, changed, err := Repoint([]byte(inline), "alias/main", "alias/primary"); err != nil || changed != nil || string(out) != inline {
		t.Errorf("inline table naming a longer id: %v %v", changed, err)
	}
	dotted := "[[profile]]\nname = \"p\"\nagent = \"claude\"\ndefault = \"opus\"\nslots.opus = \"alias/main-fast\"\n"
	if _, _, err := Repoint([]byte(dotted), "alias/main", "alias/primary"); err != nil {
		t.Errorf("dotted keys naming a longer id: %v", err)
	}
}

// TestContextKey pins #689: Add writes `context` after default, Set inserts,
// replaces (keeping a trailing comment) and removes it (0), touching no other
// line, and every result parses back with the value.
func TestContextKey(t *testing.T) {
	added, err := Add(nil, profiles.SlotProfile{Name: "a", Agent: "claude", Default: "sonnet", Context: 131072,
		Slots: map[string]string{"sonnet": "x/y"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(added), "default = \"sonnet\"\ncontext = 131072\n") {
		t.Errorf("Add output:\n%s", added)
	}
	if s, _ := profiles.ParseSlots(added); len(s.Profiles) != 1 || s.Profiles[0].Context != 131072 || len(s.Unknown) != 0 {
		t.Fatalf("round-trip: %+v", s)
	}
	n := 64000
	set, err := Set(added, "a", Patch{Context: &n})
	if err != nil {
		t.Fatal(err)
	}
	assertBytes(t, set, replaceOnce(t, string(added), "context = 131072", "context = 64000"))

	withComment := strings.Replace(string(added), "context = 131072", "context = 131072  # why", 1)
	set, err = Set([]byte(withComment), "a", Patch{Context: &n})
	if err != nil {
		t.Fatal(err)
	}
	assertBytes(t, set, replaceOnce(t, withComment, "131072  # why", "64000  # why"))

	zero := 0
	cleared, err := Set(added, "a", Patch{Context: &zero})
	if err != nil {
		t.Fatal(err)
	}
	assertBytes(t, cleared, replaceOnce(t, string(added), "context = 131072\n", ""))

	// Insert into an entry that has none, after its own last key.
	ins, err := Set(cleared, "a", Patch{Context: &n})
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := profiles.ParseSlots(ins); s.Profiles[0].Context != 64000 || len(s.Unknown) != 0 {
		t.Errorf("insert:\n%s", ins)
	}
	neg := -1
	if _, err := Set(added, "a", Patch{Context: &neg}); err == nil {
		t.Error("a negative context was accepted")
	}
}
