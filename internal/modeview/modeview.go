// Package modeview words the model-server mode for a screen: the mode and
// where it came from, the url, the token file, the server check, the
// env-override line and the config problems, as editorkit lines, and the
// plan-and-apply flow's texts (why a write is blocked, the plan to confirm,
// why there is none, what an apply did). It is one copy of those for every
// editor that shows them, and a session-safe leaf: it reads only modelmode's
// types and links no admin package.
package modeview

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/ohanaverse/wt/internal/editorkit"
	"github.com/ohanaverse/wt/internal/modelmode"
)

// ModeSource says where the effective mode came from.
func ModeSource(r modelmode.Resolution) string {
	switch r.Source {
	case modelmode.SourceEnvMode:
		return "from WT_MODEL_MODE"
	case modelmode.SourceEnvEndpoint:
		return "from WT_MODEL_URL with a token"
	case modelmode.SourceStored:
		return "from config.toml"
	case modelmode.SourceInferred:
		return "inferred: a url or token is set"
	}
	return ""
}

// EnvNames splits State.EnvOverride into the variable names.
func EnvNames(st modelmode.State) []string {
	if st.EnvOverride == "" {
		return nil
	}
	return strings.Split(st.EnvOverride, ", ")
}

func hasEnv(st modelmode.State, name string) bool {
	for _, n := range EnvNames(st) {
		if n == name {
			return true
		}
	}
	return false
}

// ModeLine is the effective mode and where it came from.
func ModeLine(st modelmode.State) editorkit.Line {
	r := st.Resolution
	switch {
	case r.Mode != "":
		return editorkit.Line{Label: "mode", Text: string(r.Mode) + " (" + ModeSource(r) + ")", Tone: editorkit.ToneNone}
	case st.Config.ParseErr != "":
		// The banner above says why, once.
		return editorkit.Line{Label: "mode", Text: "unknown: config.toml is not readable", Tone: editorkit.ToneWarn}
	case r.Problem != "":
		return editorkit.Line{Label: "mode", Text: "problem: " + editorkit.Scrub(r.Problem), Tone: editorkit.ToneBad}
	}
	return editorkit.Line{Label: "mode", Text: "unset: choose one below", Tone: editorkit.ToneWarn}
}

// URLLine is the stored url, scrubbed, or "none set".
func URLLine(st modelmode.State) editorkit.Line {
	url := st.Config.Table.URL
	if url == "" {
		url = "none set"
	}
	return editorkit.Line{Label: "url", Text: editorkit.Scrub(url), Tone: editorkit.ToneNone}
}

// TokenLine is the token file and its state, as a word.
func TokenLine(st modelmode.State, userHome string) editorkit.Line {
	t := st.Token
	if t.Path == "" {
		if hasEnv(st, "WT_MODEL_TOKEN") {
			return editorkit.Line{Label: "token", Text: "from WT_MODEL_TOKEN (not shown)", Tone: editorkit.ToneNone}
		}
		return editorkit.Line{Label: "token", Text: "none set", Tone: editorkit.ToneDim}
	}
	path := editorkit.HomePath(t.Path, st.Host.Home, userHome)
	switch {
	case t.Loose:
		return editorkit.Line{Label: "token", Text: path + "  loose: chmod 600 " + path, Tone: editorkit.ToneBad}
	case t.Err != "":
		return editorkit.Line{Label: "token", Text: path + "  problem: " + t.Err, Tone: editorkit.ToneBad}
	case !t.Exists:
		return editorkit.Line{Label: "token", Text: path + "  missing", Tone: editorkit.ToneBad}
	}
	return editorkit.Line{Label: "token", Text: path + "  ok", Tone: editorkit.ToneNone}
}

// KindWord names how a ping failed.
func KindWord(k modelmode.ServerKind) string {
	switch k {
	case modelmode.KindUnauthorized:
		return "token refused"
	case modelmode.KindNotWtModel:
		return "not a wt-model server"
	case modelmode.KindSkew:
		return "api version differs"
	case modelmode.KindSchema:
		return "schema differs"
	}
	return "unreachable"
}

// ServerCheckLine is the server check: none in native mode, not checked and
// why, ok, or the problem.
func ServerCheckLine(st modelmode.State) editorkit.Line {
	s := st.Server
	switch {
	case st.Resolution.Mode == modelmode.ModeNative:
		return editorkit.Line{Label: "server", Text: "none in native mode", Tone: editorkit.ToneDim}
	case !s.Checked && s.Message != "":
		// A message that already says so (a url with an '@', a cancelled
		// read) is not prefixed twice.
		return editorkit.Line{Label: "server", Text: "not checked: " + editorkit.Scrub(strings.TrimPrefix(s.Message, "not checked: ")), Tone: editorkit.ToneDim}
	case !s.Checked:
		return editorkit.Line{Label: "server", Text: "not checked: " + missingForCheck(st), Tone: editorkit.ToneDim}
	case s.OK:
		return editorkit.Line{Label: "server", Text: fmt.Sprintf("ok: wt-model answers at %s (api %d, schema %d)", editorkit.Scrub(s.URL), s.API, s.Schema), Tone: editorkit.ToneNone}
	}
	return editorkit.Line{Label: "server", Text: "problem: " + KindWord(s.Kind) + ": " + editorkit.Scrub(s.Message), Tone: editorkit.ToneBad}
}

// missingForCheck says what a check of the server lacked: the url, the token
// or both. A local server's url is the agent's listen address, never missing.
func missingForCheck(st modelmode.State) string {
	noURL := st.Resolution.Mode != modelmode.ModeLocal && st.Config.Table.URL == "" && st.Server.URL == "" && !hasEnv(st, "WT_MODEL_URL")
	t := st.Token
	noToken := !(t.Path != "" && t.Exists && t.Err == "") && !hasEnv(st, "WT_MODEL_TOKEN")
	switch {
	case noURL && noToken:
		return "no url and no token"
	case noURL:
		return "no url"
	case noToken:
		return "no token"
	}
	return "no url or no token"
}

// EnvLine names the variables that override config.toml; false when none do.
func EnvLine(st modelmode.State) (editorkit.Line, bool) {
	names := EnvNames(st)
	if len(names) == 0 {
		return editorkit.Line{}, false
	}
	return editorkit.Line{Label: "env", Text: strings.Join(names, ", ") + " set: they override config.toml", Tone: editorkit.ToneWarn}, true
}

// ProblemLines are config.toml's problems, the first labelled "problems":
// the [model-server] table's, the rest of the file's, then the listed ones.
func ProblemLines(st modelmode.State) []editorkit.Line {
	var problems []string
	if st.Config.TableErr != "" {
		problems = append(problems, "[model-server]: "+st.Config.TableErr)
	}
	if st.Config.RestErr != "" {
		problems = append(problems, "config.toml: "+st.Config.RestErr)
	}
	problems = append(problems, st.Config.Problems...)
	var lines []editorkit.Line
	for i, p := range problems {
		label := ""
		if i == 0 {
			label = "problems"
		}
		lines = append(lines, editorkit.Line{Label: label, Text: editorkit.Scrub(p), Tone: editorkit.ToneBad})
	}
	return lines
}

// WriteBlocked is why a write key does nothing now, or "" when it may act:
// the state not yet read, a config.toml that cannot be written over, or an
// action still running.
func WriteBlocked(st modelmode.State, loaded, busy bool) string {
	switch {
	case !loaded:
		return "the model server's state is still being read; nothing was changed"
	case st.Config.ParseErr != "":
		return "config.toml at " + st.Config.Path + " does not parse, so nothing is written; fix it, then press r; nothing was changed"
	case st.Config.TableErr != "":
		return "[model-server] in " + st.Config.Path + " cannot be read, so nothing is written; fix it, then press r; nothing was changed"
	case st.Config.RestErr != "":
		return "config.toml at " + st.Config.Path + " has a key that cannot be read, so nothing is written; fix it, then press r; nothing was changed"
	case busy:
		return "wait: the last action is still running; nothing was changed"
	}
	return ""
}

// PlanText is the text the user confirms: the plan's Format, and a note when
// the plan writes a url (Plan.WritesURL) over a stored one that held an '@'
// (ConfigState.URLHadCredentials; Observe shows it only as a placeholder),
// since the url written replaces it and its credentials are gone. Both are
// data, not wording.
func PlanText(st modelmode.State, format string, writesURL bool) string {
	text := editorkit.Scrub(format)
	if st.Config.URLHadCredentials && writesURL {
		text += "the stored url's credentials are not kept: it contained an @, and the url above replaces it\n"
	}
	return text
}

// PlanError says why there is no plan: a refusal in its own words (each
// reason already says nothing was changed).
func PlanError(err error) string {
	var ref *modelmode.RefusalError
	if errors.As(err, &ref) {
		return editorkit.Scrub(ref.Error())
	}
	return "no plan: " + editorkit.Scrub(err.Error()) + "; nothing was changed"
}

// ResultText says what an apply did: the progress lines, then what ran or
// where it stopped and why, then the warnings. errText words an error the
// caller knows better; nil, or "" from it, is the error's own scrubbed text.
func ResultText(res modelmode.Result, progress []string, errText func(error) string) string {
	var lines []string
	for _, l := range progress {
		lines = append(lines, editorkit.Scrub(l))
	}
	if res.Failed == nil && res.Err == nil {
		if len(res.Done) == 0 {
			lines = append(lines, "applied: nothing needed changing")
		} else {
			noun := "steps"
			if len(res.Done) == 1 {
				noun = "step"
			}
			lines = append(lines, "applied: "+strconv.Itoa(len(res.Done))+" "+noun+" done ("+stepKinds(res.Done)+")")
		}
	} else {
		line := "not applied"
		if res.Failed != nil {
			line = "stopped at the " + string(res.Failed.Kind) + " step"
		}
		if res.Err != nil {
			text := ""
			if errText != nil {
				text = errText(res.Err)
			}
			if text == "" {
				text = editorkit.Scrub(res.Err.Error())
			}
			line += ": " + text
		}
		if len(res.Done) > 0 {
			line += "; done before it: " + stepKinds(res.Done)
		}
		lines = append(lines, line+"; nothing after it was changed")
	}
	for _, w := range res.Warnings {
		lines = append(lines, "warning: "+editorkit.Scrub(w))
	}
	return strings.Join(lines, "\n")
}

// stepKinds lists steps by kind, for a status line.
func stepKinds(steps []modelmode.Step) string {
	var kinds []string
	for _, s := range steps {
		kinds = append(kinds, string(s.Kind))
	}
	return strings.Join(kinds, ", ")
}
