package main

import (
	"os"
	"strings"
	"testing"

	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
)

// modelWindowCLIRegistry is aliasRegistry with alias/pair over big (262144)
// and small (131072), so it derives 131072, and a redirect alias/to-pair to
// it. openrouter/unknown is in no alias.
const modelWindowCLIRegistry = aliasRegistry + `
[[aliases]]
id = "alias/pair"
targets = [
    { model = "openrouter/big", order = 1 },
    { model = "openrouter/small", order = 2 },
]

[[aliases]]
id = "alias/to-pair"
redirect_to = "alias/pair"
`

// TestModelEditShrinkRefusedWithoutTheFlag pins #808 for the command: a
// `model edit --context-window` that makes an alias's window smaller is
// refused with no terminal (exit 3, the registry unchanged, the message
// naming --accept-smaller-window), and the notes name each alias, the
// redirect too, with its client sessions; with --accept-smaller-window it
// writes. Before #808 the edit shrank the alias silently and sessions on it
// launched with a smaller window nobody chose.
func TestModelEditShrinkRefusedWithoutTheFlag(t *testing.T) {
	h, _, path := aliasEnv(t, modelWindowCLIRegistry)
	h.confirmRemove = h.realConfirmRemove // testHost's openTTY fails: no terminal
	stubSessions(h, map[string]int{"alias/pair": 2})
	before := mustRead(t, path)
	_, errOut, err := execAlias(t, h, "model", "edit", "openrouter/small", "--context-window", "32768")
	want := "approval missing: pass --accept-smaller-window (there is no terminal to ask); nothing was changed"
	if err == nil || err.Error() != want || exitcode.Of(err) != 3 {
		t.Fatalf("err %v (exit %d), want %q", err, exitcode.Of(err), want)
	}
	if mustRead(t, path) != before {
		t.Fatal("a refused edit changed the registry")
	}
	for _, s := range []string{
		"wt-model: note: alias/pair's context window would go from 131,072",
		"to 32,768 tokens; 2 client session(s) use it",
		"wt-model: note: alias/to-pair's context window would go from 131,072",
	} {
		if !strings.Contains(errOut, s) {
			t.Errorf("stderr lacks %q:\n%s", s, errOut)
		}
	}
	out, _, err := execAlias(t, h, "model", "edit", "openrouter/small", "--context-window", "32768", "--accept-smaller-window")
	if err != nil || !strings.HasPrefix(out, "updated model: openrouter/small\n") {
		t.Fatalf("with the flag: err %v stdout %q", err, out)
	}
	if !strings.Contains(mustRead(t, path), "context_window = 32768") {
		t.Error("the accepted edit was not written")
	}
}

// TestModelEditShrinkAsksOnATerminal pins the question: it names the model
// and each shrinking alias; no writes nothing (exit 3, declined), yes writes.
// An edit that shrinks no alias (a raise, the same window, clearing a window
// below the 262144 default, a model in no alias, no window at all) asks
// nothing, as before #808.
func TestModelEditShrinkAsksOnATerminal(t *testing.T) {
	h, _, path := aliasEnv(t, modelWindowCLIRegistry)
	stubSessions(h, nil)
	var questions []string
	answer := false
	h.confirmRemove = func(q string) (bool, error) { questions = append(questions, q); return answer, nil }
	before := mustRead(t, path)
	_, _, err := execAlias(t, h, "model", "edit", "openrouter/small", "--context-window", "32768")
	if err == nil || !strings.Contains(err.Error(), "declined; nothing was changed") || exitcode.Of(err) != 3 || mustRead(t, path) != before {
		t.Fatalf("declined: err %v (exit %d), registry changed %v", err, exitcode.Of(err), mustRead(t, path) != before)
	}
	if len(questions) != 1 {
		t.Fatalf("questions = %q", questions)
	}
	q := questions[0]
	if !strings.HasPrefix(q, "Changing openrouter/small's context window makes 2 alias window(s) smaller:\n") ||
		!strings.Contains(q, "alias/pair's") || !strings.Contains(q, "alias/to-pair's") || !strings.HasSuffix(q, "Change it anyway?") {
		t.Errorf("question = %q", q)
	}
	answer = true
	if out, _, err := execAlias(t, h, "model", "edit", "openrouter/small", "--context-window", "32768"); err != nil || !strings.HasPrefix(out, "updated model: openrouter/small\n") {
		t.Fatalf("yes: err %v stdout %q", err, out)
	}
	questions = nil
	for _, args := range [][]string{
		{"openrouter/small", "--context-window", "500000"},
		{"openrouter/small", "--context-window", "500000"}, // the same window again
		{"openrouter/small", "--context-window", "0"},
		{"openrouter/unknown", "--context-window", "1000"},
		{"openrouter/big", "--family", "g"},
	} {
		if _, _, err := execAlias(t, h, append([]string{"model", "edit"}, args...)...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if len(questions) != 0 {
		t.Errorf("an edit that shrinks no alias asked: %q", questions)
	}
}

// TestModelEditShrinkGuardRefusesAChangedShrink pins the in-lock re-check
// (modeladmin.ModelShrinkGuard): the registry changes while the question is
// on screen so the approved shrink is no longer the one the write would
// make, and the write is refused with "rerun", writing nothing.
func TestModelEditShrinkGuardRefusesAChangedShrink(t *testing.T) {
	h, _, path := aliasEnv(t, modelWindowCLIRegistry)
	stubSessions(h, nil)
	// Approved: pair 131072 -> 32768. During the prompt big drops to 100000,
	// so pair would now go 100000 -> 32768.
	h.confirmRemove = func(string) (bool, error) {
		b := mustRead(t, path)
		if err := os.WriteFile(path, []byte(strings.Replace(b, "context_window = 262144", "context_window = 100000", 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		return true, nil
	}
	_, _, err := execAlias(t, h, "model", "edit", "openrouter/small", "--context-window", "32768")
	if err == nil || !strings.Contains(err.Error(), "from 100000 to 32768") || !strings.Contains(err.Error(), "you approved 131072 to 32768") ||
		!strings.Contains(err.Error(), "the window changed since the check; nothing was changed, rerun") {
		t.Fatalf("err = %v, want the re-check refusal", err)
	}
	if strings.Contains(mustRead(t, path), "context_window = 32768") {
		t.Error("the refused edit was written")
	}
}
