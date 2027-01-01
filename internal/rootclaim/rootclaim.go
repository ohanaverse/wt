// Package rootclaim is what both launch paths (cmd/wt-session's plain terminal and the
// picker) share around internal/sessionclaim: building this session's claim on
// the worktree it runs in (HoldLaunch) and asking the person what to do when
// another live session holds it. sessionclaim stays free of git; the git
// questions are worktree's.
package rootclaim

import (
	"fmt"
	"io"
	"strings"
)

// Hint is the one line that points at `wt restore-root` when the root is on
// branch, a named branch other than its default def, and "" otherwise: on the
// default, on a detached HEAD (branch "(detached)"; restore-root takes one since
// #584, but whether it needs --branch NAME is not known here, so the hint stays
// silent), or when the default is unknown (origin/HEAD unset, a declared limit:
// restore-root itself would still work there).
func Hint(branch, def string) string {
	if def == "" || branch == "(detached)" || branch == def {
		return ""
	}
	return "run `wt restore-root` to move it and put the root back on " + def
}

// AskContinue reads one line from in and reports whether to continue: an empty
// line, y or Y (surrounding space ignored) is yes, the default; n, Esc, Ctrl-C,
// any other text and the end of input are no. It prints no prompt (the caller
// owns the "[Y/n]"); it prints a newline only when input ended with no answer,
// so the next line starts clean. It reads byte by byte, so it takes nothing
// past the newline from a shared reader.
func AskContinue(in io.Reader, out io.Writer) bool {
	var line []byte
	buf := make([]byte, 1)
	for {
		n, err := in.Read(buf)
		if n == 1 {
			if buf[0] == '\n' {
				break
			}
			line = append(line, buf[0])
		}
		if err != nil {
			if len(line) == 0 {
				fmt.Fprintln(out)
				return false
			}
			break
		}
	}
	switch strings.TrimSpace(string(line)) {
	case "", "y", "Y":
		return true
	}
	return false
}
