package selfupdate

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

// fake is an Env double: it records every Run and answers from fixed values.
type fake struct {
	files    map[string]bool // path -> executable
	calls    []string
	dirs     []string
	stdout   string
	exit     int
	runErr   error
	asked    []string
	answer   bool
	askErr   error
	out      bytes.Buffer
	yes, tty bool
}

func (f *fake) env() Env {
	return Env{
		Run: func(_ context.Context, dir, name string, args ...string) (string, int, error) {
			f.calls = append(f.calls, name+" "+strings.Join(args, " "))
			f.dirs = append(f.dirs, dir)
			return f.stdout, f.exit, f.runErr
		},
		Stat:       func(p string) bool { _, ok := f.files[p]; return ok },
		Executable: func(p string) bool { return f.files[p] },
		Confirm: func(q string) (bool, error) {
			f.asked = append(f.asked, q)
			return f.answer, f.askErr
		},
		Interactive: f.tty,
		Yes:         f.yes,
		Out:         &f.out,
	}
}

func checkout() *fake {
	return &fake{files: map[string]bool{"/r/scripts/update/wt": true, "/r/Makefile": false}, tty: true}
}

// TestCheckoutScriptNeedsScriptAndMakefile proves CheckoutScript is true only
// for a root with an executable scripts/update/wt and a Makefile, and false (no
// panic) for an empty root, a missing one, a non-executable script and a nil
// Stat. Why: a tarball build stamps no root, and a moved checkout leaves a stale one.
func TestCheckoutScriptNeedsScriptAndMakefile(t *testing.T) {
	f := checkout()
	if s, ok := CheckoutScript("/r", f.env()); !ok || s != "/r/scripts/update/wt" {
		t.Errorf("good root = %q, %v", s, ok)
	}
	for _, root := range []string{"", "/missing"} {
		if _, ok := CheckoutScript(root, f.env()); ok {
			t.Errorf("root %q: ok", root)
		}
	}
	f.files["/r/scripts/update/wt"] = false
	if _, ok := CheckoutScript("/r", f.env()); ok {
		t.Error("a non-executable script: ok")
	}
	if _, ok := CheckoutScript("/r", Env{}); ok {
		t.Error("a nil Stat: ok")
	}
	delete(f.files, "/r/Makefile")
	f.files["/r/scripts/update/wt"] = true
	if _, ok := CheckoutScript("/r", f.env()); ok {
		t.Error("no Makefile: ok")
	}
}

// TestCheckRunsOnlyTheScriptAndMapsStatuses proves --check runs
// scripts/update/wt --check and nothing else, and maps the trailer and exit code:
// current and stale exit 0, failed 2, a manual step 3. Why: a check must
// change nothing and say whether an update is waiting.
func TestCheckRunsOnlyTheScriptAndMapsStatuses(t *testing.T) {
	cases := []struct {
		name   string
		stdout string
		exit   int
		code   int
		say    string
	}{
		{"current", "x\n[update:wt] current — v1\n", 0, 0, "Up to date: v1"},
		{"stale", "[update:wt] stale — v1 (newer source)\n", 0, 0, "Update available: v1 (newer source)"},
		{"failed", "[update:wt] failed — boom\n", 1, 2, "boom"},
		{"manual", "[update:wt] not-installed — no binary\n", 3, 3, "manual step"},
		{"no trailer", "", 1, 2, "no status line"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := checkout()
			f.stdout, f.exit = c.stdout, c.exit
			code, err := RunCheckout(context.Background(), "/r", true, f.env())
			if code != c.code {
				t.Fatalf("code = %d (%v), want %d", code, err, c.code)
			}
			if len(f.calls) != 1 || f.calls[0] != "/r/scripts/update/wt --check" || f.dirs[0] != "/r" {
				t.Errorf("calls = %q in %q", f.calls, f.dirs)
			}
			if len(f.asked) != 0 {
				t.Errorf("asked %q", f.asked)
			}
			got := f.out.String()
			if err != nil {
				got = err.Error()
			}
			if !strings.Contains(got, c.say) {
				t.Errorf("report = %q, want %q", got, c.say)
			}
		})
	}
}

// TestUpdateAsksThenRunsMake proves an update asks first, the question names
// make install-all and the root, and the answer yes runs exactly make -C root
// install-all. Why: the update rewrites the installed binaries.
func TestUpdateAsksThenRunsMake(t *testing.T) {
	f := checkout()
	f.answer = true
	code, err := RunCheckout(context.Background(), "/r", false, f.env())
	if code != 0 || err != nil {
		t.Fatalf("code = %d, err = %v", code, err)
	}
	if len(f.asked) != 1 || !strings.Contains(f.asked[0], "make -C /r install-all") {
		t.Errorf("questions = %q", f.asked)
	}
	if len(f.calls) != 1 || f.calls[0] != "make -C /r install-all" {
		t.Errorf("calls = %q", f.calls)
	}
}

// TestCheckoutUpdateSaysWhatItInstalls proves the approval question and a
// --check report (current and stale) both say the update is of the checkout
// as it stands ('git pull' first for newer commits) and that install-all also
// installs the shims and the wt-repo-cleanup skill. Why: the update never
// pulls, and installs more than the wt binaries; the person approving must
// know both.
func TestCheckoutUpdateSaysWhatItInstalls(t *testing.T) {
	want := []string{"as it stands", "'git pull'", "*-wt shims", "wt-repo-cleanup skill"}
	f := checkout()
	f.answer = true
	if code, err := RunCheckout(context.Background(), "/r", false, f.env()); code != 0 || err != nil || len(f.asked) != 1 {
		t.Fatalf("code = %d, err = %v, asked %q", code, err, f.asked)
	}
	for _, w := range want {
		if !strings.Contains(f.asked[0], w) {
			t.Errorf("question %q lacks %q", f.asked[0], w)
		}
	}
	for _, trailer := range []string{"[update:wt] current — v1\n", "[update:wt] stale — v1 (newer source)\n"} {
		f := checkout()
		f.stdout = trailer
		if code, err := RunCheckout(context.Background(), "/r", true, f.env()); code != 0 || err != nil {
			t.Fatalf("check: code = %d, err = %v", code, err)
		}
		for _, w := range want {
			if !strings.Contains(f.out.String(), w) {
				t.Errorf("check report %q lacks %q", f.out.String(), w)
			}
		}
	}
}

// TestUpdateYesSkipsTheQuestion proves --yes runs make without asking. Why:
// scripts and a terminal-less run have no one to answer.
func TestUpdateYesSkipsTheQuestion(t *testing.T) {
	f := checkout()
	f.yes, f.tty = true, false
	if code, err := RunCheckout(context.Background(), "/r", false, f.env()); code != 0 || err != nil {
		t.Fatalf("code = %d, err = %v", code, err)
	}
	if len(f.asked) != 0 || len(f.calls) != 1 {
		t.Errorf("asked %q, calls %q", f.asked, f.calls)
	}
}

// TestUpdateNeedsApproval proves no terminal and no --yes is exit 3 with
// nothing run, and a "no" answer is exit 3 with nothing run. Why: an update
// must never happen by accident.
func TestUpdateNeedsApproval(t *testing.T) {
	f := checkout()
	f.tty = false
	code, err := RunCheckout(context.Background(), "/r", false, f.env())
	if code != 3 || !errors.Is(err, ErrApprovalMissing) || len(f.calls) != 0 {
		t.Errorf("no terminal: code %d, err %v, calls %q", code, err, f.calls)
	}
	f = checkout()
	f.answer = false
	code, err = RunCheckout(context.Background(), "/r", false, f.env())
	if code != 3 || !errors.Is(err, ErrDeclined) || len(f.calls) != 0 {
		t.Errorf("declined: code %d, err %v, calls %q", code, err, f.calls)
	}
}

// TestUpdateMakeFailureIsExit2 proves a non-zero make is exit 2 and a make that
// cannot start is exit 1. Why: the caller must tell "failed halfway" from "never began".
func TestUpdateMakeFailureIsExit2(t *testing.T) {
	f := checkout()
	f.yes, f.exit = true, 2
	if code, err := RunCheckout(context.Background(), "/r", false, f.env()); code != 2 || err == nil {
		t.Errorf("failed make: code %d, err %v", code, err)
	}
	f = checkout()
	f.yes, f.runErr = true, errors.New("no make")
	if code, err := RunCheckout(context.Background(), "/r", false, f.env()); code != 1 || err == nil {
		t.Errorf("no make: code %d, err %v", code, err)
	}
}

// TestNoCheckoutIsExit1 proves an unusable root is exit 1 naming the missing
// checkout and runs nothing. Why: Task 7 replaces this branch with the client path.
func TestNoCheckoutIsExit1(t *testing.T) {
	f := checkout()
	f.yes = true
	code, err := RunCheckout(context.Background(), "", false, f.env())
	if code != 1 || !errors.Is(err, ErrNoCheckout) || len(f.calls) != 0 {
		t.Errorf("code %d, err %v, calls %q", code, err, f.calls)
	}
}

// TestTrailerTakesTheLastLine proves Trailer reads the last update line and
// returns empty for none. Why: the script prints notes before its trailer.
func TestTrailerTakesTheLastLine(t *testing.T) {
	s, d := Trailer("a\n[update:wt] stale — one\n[update:wt] current — two — three\n")
	if s != "current" || d != "two — three" {
		t.Errorf("got %q, %q", s, d)
	}
	if s, d := Trailer("nothing"); s != "" || d != "" {
		t.Errorf("got %q, %q", s, d)
	}
}
