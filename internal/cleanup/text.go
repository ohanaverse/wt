package cleanup

import (
	"errors"
	"fmt"

	"github.com/ohanaverse/wt/internal/modelapi"
)

// noPRLookupDetail is the detail of a PR-lookup reason when the lookup left
// no error text. The header's gh line leaves it out beside a real cause.
const noPRLookupDetail = "no PR lookup for this branch"

// notCheckedDetail is the detail of a not_checked reason: nothing asks gh
// about another remote's branch, so this is not a gh failure and the header's
// gh line never names it.
const notCheckedDetail = "the pull-request state of another remote's branch is not checked"

// noGitHubDetail is the origin row's not_checked detail when origin is not on
// GitHub: there are no pull requests, so none is looked up or missing.
const noGitHubDetail = "origin is not on GitHub or Gitea, so no pull request is checked"

// fetchErrMax caps a fetch error's length in runes.
const fetchErrMax = 200

// gitErrMax caps, in runes, git's stderr in a failed git command's error
// (the command and exit code before it are never cut), and any other error
// text a row detail shows.
const gitErrMax = 200

// gitErrText is error text that did not come from gitFailure as a row
// detail shows it: one sanitised line (flat), at most gitErrMax runes.
func gitErrText(s string) string {
	return capRunes(flat(s), gitErrMax)
}

// OneLine is error text from outside the classifier (the registry load, the
// OS) as a header line or row detail shows it: one sanitised line, at most
// gitErrMax runes. It is gitErrText, exported for cmd/wt-session.
func OneLine(s string) string { return gitErrText(s) }

// Flatten is OneLine without the length cap: one sanitised line (every
// control and bidi rune dropped or made a space, whitespace runs collapsed)
// of any length. For messages wt composed itself whose end matters, such as
// wt restore-root's and wt rescue's recovery sentences, reasons and remedies; text that is git's
// output stays capped through OneLine where it is quoted.
func Flatten(s string) string { return flat(s) }

// OneLines is ss as one sanitised line each (OneLine, which leaves text that
// already is one unchanged), never nil.
func OneLines(ss []string) []string {
	out := make([]string, 0, len(ss))
	for _, s := range ss {
		out = append(out, OneLine(s))
	}
	return out
}

// gitError is a gitFailure: its text is already one sanitised line with
// only git's stderr capped, so it is never cut again.
type gitError struct{ msg string }

func (e *gitError) Error() string { return e.msg }

// gitDetail is err's text as a row detail (GatesErr, ClaimsErr, the
// unpushed texts) shows it. Text holding a gitFailure is only sanitised
// (flat): capping it again would cut the exit code and stderr off a long
// command line. Any other text is sanitised and capped (gitErrText).
func gitDetail(err error) string {
	var ge *gitError
	if errors.As(err, &ge) {
		return flat(err.Error())
	}
	return gitErrText(err.Error())
}

// flat is s as one printable line (modelapi.CleanLine): every line of s
// joined into one. Tool stderr shown on a header must not drive the terminal
// (retitle it, recolour it, reorder the line).
func flat(s string) string { return modelapi.CleanLine(s) }

// capRunes cuts s to max runes, ending in "…" when it was longer.
func capRunes(s string, max int) string {
	if r := []rune(s); len(r) > max {
		return string(r[:max-1]) + "…"
	}
	return s
}

// fetchErrText is a failed fetch's text as the header and JSON fetch.error
// show it: all of git's lines on one sanitised line, at most fetchErrMax
// runes. git's later lines ("Could not read from remote repository") often
// say more than its first, so they are joined, not dropped.
func fetchErrText(s string) string {
	return capRunes(flat(s), fetchErrMax)
}

// RecordLines is the "Rescue records" block `wt worktrees --plain` prints
// under the groups, one line per record plus its reason, empty when the
// report has no records. Each line carries the id `wt remove --record`
// takes.
func RecordLines(r Report) []string {
	if len(r.Records) == 0 {
		return nil
	}
	out := []string{"Rescue records (remove one with: wt remove --record <id>)"}
	for _, rr := range r.Records {
		age := "age unknown"
		if rr.AgeDays >= 0 {
			age = fmt.Sprintf("%dd old", rr.AgeDays)
		}
		dest := flat(rr.DestBranch)
		if !rr.DestExists {
			dest += " (branch gone)"
		}
		out = append(out, fmt.Sprintf("  %s  %-6s  %s  from %s  to %s  [%s]", rr.ID, rr.Status, age,
			flat(rr.SourcePath), dest, flat(rr.Reason)))
	}
	return out
}
