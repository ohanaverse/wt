package modelserver

import (
	"fmt"
	"log"
	"slices"
	"strings"

	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/lifecycle"
	"github.com/ohanaverse/wt/internal/localmodels"
	"github.com/ohanaverse/wt/internal/modelapi"
)

// This file is what a local-only token sees of the jobs. A job is visible when
// the name its caller asked for, and the name it is keyed by, may be local; no
// probe is made, so the time an answer takes tells nothing. What a visible job
// says is rebuilt from fixed text, since error text and engine output can name
// any model and the job may be another client's.

// localOnlyMark precedes the recorded name of a job a local-only token asked
// for. It is kept in the name so the join rule reads it in the same critical
// section as the submit. A client can send the mark in a model name; what
// defeats that is the job's key, which is that name with the mark still in it:
// joinStart compares only jobs of one key, so no real start shares it, and
// localJob judges the key too.
const localOnlyMark = "\x00"

// msgLocalWarning stands for a warning step, whose reason can quote LiteLLM.
const msgLocalWarning = "warning: the model started, but an alias row for it is not confirmed; ask the model server's host if requests to the alias fail"

// joinStart is which queued or running start a new one may join: one asked for
// with the same restriction, and for a local-only caller one it can see. A job
// carries its first request's restriction, so joining across would refuse an
// unrestricted caller's replace or lift a local-only caller's limit.
func joinStart(cfg *config.Config, localOnly bool) func(string) bool {
	return func(requested string) bool {
		name, theirs := strings.CutPrefix(requested, localOnlyMark)
		return theirs == localOnly && (!localOnly || mayBeLocal(cfg, name))
	}
}

// localJob is the job as a local-only token reads it, false when it may not
// see it.
func (s *Server) localJob(cfg *config.Config, st modelapi.JobStatus) (modelapi.JobStatus, bool) {
	requested, ok := s.jobs.Requested(st.ID)
	name, own := strings.CutPrefix(requested, localOnlyMark)
	if !ok || !mayBeLocal(cfg, name) || !mayBeLocal(cfg, st.Model) {
		return modelapi.JobStatus{}, false
	}
	st.Step = localStep(st.Step, own)
	if st.Result != nil && st.Result.Error != nil {
		// New values: st shares its lists with the job every caller reads.
		res := *st.Result
		p, withheld := localProblem(cfg, st.ID, st.Model, *res.Error)
		if withheld {
			s.logWithheld(st.ID, res.Error.Message)
		}
		res.Error = p
		st.Result = &res
	}
	return st, true
}

// localStep cuts a step that carries another component's error text. The other
// steps name only the job's own models and stages; on another token's job, the
// stages that say something is stopped to make way read as the start. A client
// reads the still-finishing prefix, so that stays.
func localStep(step string, own bool) string {
	switch {
	case strings.HasPrefix(step, "warning: "):
		return msgLocalWarning
	case strings.HasPrefix(step, modelapi.StepStillFinishing):
		return modelapi.StepStillFinishing
	case !own && (step == lifecycle.StageLabel(lifecycle.StageStoppingOccupant) || step == lifecycle.StageLabel(lifecycle.StageStoppingOthers)):
		return "starting"
	}
	return step
}

// localProblem is p with only the models a local-only token may see and a
// message that names none but the job's own. A question left with nothing to
// ask about becomes a failure. withheld reports that the reason was left out,
// so the message names the job for the host's log instead.
func localProblem(cfg *config.Config, id, model string, p modelapi.Problem) (out *modelapi.Problem, withheld bool) {
	out = &modelapi.Problem{
		Code:          p.Code,
		OthersUnknown: slices.Clone(p.OthersUnknown),
		Sessions:      slices.Clone(p.Sessions),
	}
	for _, m := range p.Occupants {
		if residentVisible(cfg, m) {
			out.Occupants = append(out.Occupants, m)
		}
	}
	for _, r := range p.Others {
		if residentVisible(cfg, r.ID) {
			out.Others = append(out.Others, r)
		}
	}
	if out.Code == modelapi.CodeOccupied && len(out.Occupants) == 0 {
		out.Code = modelapi.CodeOthers
	}
	if out.Code == modelapi.CodeOthers && len(out.Others) == 0 && len(out.OthersUnknown) == 0 {
		out.Code = modelapi.CodeFailed
	}
	out.Message, withheld = localMessage(out, model, p)
	if withheld {
		out.Message += fmt.Sprintf(" (job %s; the model server's log has the reason)", id)
	}
	var started []string
	for _, m := range p.LocalStarted {
		if mayBeLocal(cfg, m) {
			started = append(started, m)
		}
	}
	if len(started) > 0 {
		list := strings.Join(started, ", ")
		out.Message = fmt.Sprintf("%s: started %s, then failed: %s; %s keeps running", model, list, out.Message, list)
	}
	return out, withheld
}

// localMessage is the fixed text for out, which p was filtered into, and
// whether p's own reason is left out of it.
func localMessage(out *modelapi.Problem, model string, p modelapi.Problem) (string, bool) {
	// The texts the job or the job manager fixed itself.
	if p.LocalMessage != "" {
		return p.LocalMessage, false
	}
	if strings.HasPrefix(p.Message, "cancelled — ") || strings.HasPrefix(p.Message, "cancelled while running — ") {
		return p.Message, false
	}
	switch out.Code {
	case modelapi.CodeOccupied:
		return fmt.Sprintf("starting %s would stop another model — confirm to replace", model), false
	case modelapi.CodeOthers:
		return fmt.Sprintf("starting %s loads it beside models of other providers — confirm to keep or stop them", model), false
	case modelapi.CodeOccupancyUnknown:
		return fmt.Sprintf("cannot tell whether the provider of %s is already serving a model — confirm before replacing it", model), false
	case modelapi.CodeUnknownModel:
		return unknownModel(model), false
	case modelapi.CodeBlocked:
		return model + " is blocked on the model server", true
	case modelapi.CodeStopped:
		return model + " was stopped before it was ready", true
	case modelapi.CodeCancelled:
		return "cancelled before the job finished — check the model's state", true
	}
	return fmt.Sprintf("the job for %s failed", model), true
}

// maxWithheldLogged bounds the job ids logWithheld remembers; the job manager
// keeps fewer finished jobs than this.
const maxWithheldLogged = 200

// logWithheld tells the host the reason a local-only reader was not given,
// once for each job however often it is polled.
func (s *Server) logWithheld(id, reason string) {
	s.withheldMu.Lock()
	seen := s.withheld[id]
	if len(s.withheld) >= maxWithheldLogged || s.withheld == nil {
		s.withheld = map[string]bool{}
	}
	s.withheld[id] = true
	s.withheldMu.Unlock()
	if seen {
		return
	}
	l := s.o.ErrorLog
	if l == nil {
		l = log.Default()
	}
	l.Printf("job %s, reason withheld from a local-only token: %q", id, reason)
}

// residentVisible reports whether a model named in a job's lists may be shown.
// A discovered id is "<family>/<name>", so the name is also checked against the
// registry rows that are not local (mayDisplace); a bare name is hidden.
func residentVisible(cfg *config.Config, id string) bool {
	family, name, _ := strings.Cut(id, "/")
	return mayDisplace(cfg, localmodels.Entry{ProviderID: family, ModelID: id, ModelName: name})
}
