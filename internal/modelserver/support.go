package modelserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/candidates"
	"github.com/ohanaverse/local-ai-setup/wt/internal/litellm"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/spend"
	"github.com/ohanaverse/local-ai-setup/wt/internal/usagereport"
)

// candidates answers GET /control/v1/candidates?open_only=BOOL&provider=a,b&
// near=ID&per_provider=N: the registry's models ranked for a slot, with the
// scores file's status and stale sources. per_provider without near is a
// 400, as in the CLI.
func (s *Server) candidates(w http.ResponseWriter, r *http.Request) {
	qv := r.URL.Query()
	q := candidates.Query{Near: qv.Get("near")}
	if qv.Has("open_only") {
		v := qv.Get("open_only")
		open, err := strconv.ParseBool(v)
		if err != nil {
			writeError(w, http.StatusBadRequest, modelapi.CodeBadRequest, fmt.Sprintf("open_only %q is not a boolean", v))
			return
		}
		q.OpenOnly = open
	}
	if qv.Has("per_provider") {
		if q.Near == "" {
			writeError(w, http.StatusBadRequest, modelapi.CodeBadRequest, "per_provider needs near")
			return
		}
		n, err := strconv.Atoi(qv.Get("per_provider"))
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, modelapi.CodeBadRequest, fmt.Sprintf("per_provider %q is not a non-negative integer", qv.Get("per_provider")))
			return
		}
		q.PerProvider = n
	}
	for _, p := range strings.Split(qv.Get("provider"), ",") {
		if p = strings.TrimSpace(p); p != "" {
			q.Providers = append(q.Providers, p)
		}
	}

	// One read of the scores per request: Rank ranks with the Joiner of the
	// same read the status comes from (a second read could see a file that
	// changed in between — internal/profiles/CLAUDE.md's "read each input file once per
	// command").
	sc := s.scoring()
	out := modelapi.CandidateList{
		Scores:       scoresInfoWire(sc.Result),
		StaleSources: make([]string, 0, len(sc.Result.Info.StaleSources)),
		Candidates:   []modelapi.Candidate{},
	}
	for _, src := range sc.Result.Info.StaleSources {
		out.StaleSources = append(out.StaleSources, wireText(src, modelapi.MaxScoresName))
	}
	if s.d.Rank != nil {
		for _, c := range s.d.Rank(s.d.Config(), sc.Join, q) {
			out.Candidates = append(out.Candidates, wireCandidate(c))
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// wireCandidate is c on the wire; the scorer's label and display are clamped
// like every score string the host sends.
func wireCandidate(c candidates.Candidate) modelapi.Candidate {
	wc := modelapi.Candidate{
		ID: c.ID, Provider: c.Provider, Location: c.Location, Confidence: c.Confidence,
		Label:        wireText(c.Label, modelapi.MaxScoreLabel),
		ScoreDisplay: wireText(c.ScoreDisplay, modelapi.MaxScoreDisplay),
		Rated:        c.Rated, OpenWeights: c.OpenWeights, Context: c.Context,
		OutputPerMillion: c.OutputPerMillion, Subscription: c.Subscription, SubscriptionPeriod: c.SubscriptionPeriod,
		Flags: c.Flags,
	}
	if wc.Flags == nil {
		wc.Flags = []string{}
	}
	if c.HasScore {
		score := c.Score
		wc.Score = &score
	}
	return wc
}

// spend answers GET /control/v1/spend?start=RFC3339&end=RFC3339 from the
// LiteLLM spend log. A database nothing names is 503 spend_not_configured;
// any other failure is 503 spend_unavailable. Neither message carries the
// connection string (spend's own errors never do).
func (s *Server) spend(w http.ResponseWriter, r *http.Request) {
	qv := r.URL.Query()
	var bounds [2]time.Time
	for i, name := range []string{"start", "end"} {
		v := qv.Get(name)
		if v == "" {
			writeError(w, http.StatusBadRequest, modelapi.CodeBadRequest, name+" is required (an RFC 3339 time)")
			return
		}
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			writeError(w, http.StatusBadRequest, modelapi.CodeBadRequest, fmt.Sprintf("%s %q is not an RFC 3339 time", name, v))
			return
		}
		bounds[i] = t
	}
	if s.d.Spend == nil {
		writeError(w, http.StatusServiceUnavailable, modelapi.CodeSpendNotConfigured, modelapi.MsgSpendNotConfigured)
		return
	}
	res, err := s.d.Spend(r.Context(), bounds[0], bounds[1])
	if err != nil {
		if errors.Is(err, litellm.ErrNoDatabase) || errors.Is(err, spend.ErrNoConnectionString) {
			writeError(w, http.StatusServiceUnavailable, modelapi.CodeSpendNotConfigured, modelapi.MsgSpendNotConfigured)
			return
		}
		writeError(w, http.StatusServiceUnavailable, modelapi.CodeSpendUnavailable, fmt.Sprintf("spend unavailable: %v", err))
		return
	}
	rep := modelapi.SpendReport{Rows: []modelapi.SpendRow{}, Unattributed: res.Unattributed}
	rep.Rows = append(rep.Rows, res.Rows...)
	writeJSON(w, http.StatusOK, rep)
}

// usage answers GET /control/v1/usage?since=SECONDS: the registry's alias
// chains joined with the spend log's rows over (as_of - since, as_of], as_of
// read from the server's own clock. since is required, whole seconds, between
// modelapi.MinUsageSince and MaxUsageSince; anything else is a 400. The
// database's state is the report's usage_status, never an HTTP error: a
// missing Served seam reads as not_configured, a query still running after
// Deps.UsageTimeout as unavailable, and the chains list either way.
func (s *Server) usage(w http.ResponseWriter, r *http.Request) {
	minSec, maxSec := int64(modelapi.MinUsageSince/time.Second), int64(modelapi.MaxUsageSince/time.Second)
	v := r.URL.Query().Get("since")
	secs, err := strconv.ParseInt(v, 10, 64)
	if err != nil || secs < minSec || secs > maxSec {
		writeError(w, http.StatusBadRequest, modelapi.CodeBadRequest,
			fmt.Sprintf("since must be whole seconds from %d to %d, got %q", minSec, maxSec, v))
		return
	}
	since := time.Duration(secs) * time.Second
	// The report's as_of carries whole seconds (RFC 3339): cut the clock to
	// the second, so the window queried is the window reported.
	asOf := s.d.Now().UTC().Truncate(time.Second)
	in := usagereport.Input{Cfg: s.d.Config(), AsOf: asOf, Since: since}
	if s.d.Served == nil {
		in.Err = spend.ErrNoConnectionString
	} else {
		timeout := s.d.UsageTimeout
		if timeout <= 0 {
			timeout = defaultUsageTimeout
		}
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		in.Rows, in.Err = s.d.Served(ctx, asOf.Add(-since), asOf)
		// Our own bound fired, not the client's hang-up: say so, rather than
		// the query's "cancelled" wording, which reads as the caller's doing.
		if in.Err != nil && r.Context().Err() == nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			in.Err = fmt.Errorf("%w: no answer within %s", spend.ErrUnreachable, timeout)
		}
		cancel()
	}
	writeJSON(w, http.StatusOK, usagereport.Build(in))
}
