package profiles

import (
	"reflect"
	"testing"
)

// TestEncodeReadsBack pins that both files' encoders give text their own
// parser reads back unchanged, a switched-off store included, and "" when there
// is nothing to say: a local-only session gets these instead of the files.
func TestEncodeReadsBack(t *testing.T) {
	const entry = `agent = "claude"
env = {K = "a \"b\"\n#"}
args = ["-x"]
config_content = {"a.b" = {n = 1, f = 1.0, d = 2026-12-24, l = [{x = 1}, "y", []]}}
wrapper = {binary = "w", args_template = ["{{args}}"]}
`
	for _, text := range []string{
		"", "enabled = false\n",
		"[[profiles]]\nmatch = \"model\"\nmodel = \"omlx/a\"\nconfig_defaults = {a = true}\n" + entry,
	} {
		want, err := ParseStore([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		out, err := EncodeStore(want)
		if err != nil || (text == "") != (out == "") {
			t.Fatalf("EncodeStore(%q) = %q, %v", text, out, err)
		}
		if got, err := ParseStore([]byte(out)); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("read back %+v, %v\nwant %+v", got, err, want)
		}
	}
	want, err := ParseSlots([]byte("[[profile]]\nname = \"p\"\ndefault = \"opus\"\ncontext = 9\nslots = {opus = \"omlx/a\"}\n" + entry))
	if err != nil {
		t.Fatal(err)
	}
	out, err := EncodeSlots(want.Profiles)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ParseSlots([]byte(out)); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("read back %+v, %v\nwant %+v", got, err, want)
	}
	if out, err := EncodeSlots(nil); out != "" || err != nil {
		t.Errorf("EncodeSlots(nil) = %q, %v", out, err)
	}
}
