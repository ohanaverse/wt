package modelserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ohanaverse/wt/internal/candidates"
	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/litellm"
	"github.com/ohanaverse/wt/internal/localmodels"
	"github.com/ohanaverse/wt/internal/modelapi"
	"github.com/ohanaverse/wt/internal/spend"
	"github.com/ohanaverse/wt/internal/usagereport"
)

// candidates answers GET /control/v1/candidates?open_only=BOOL&provider=a,b&
// near=ID&per_provider=N: the registry's models ranked for a slot, with the
// scores file's status and stale sources. per_provider without near is a
// 400, as in the CLI. A local-only token's ranking is over the models it may
// use, so any other near id is an unknown one.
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
		cfg := s.d.Config()
		if grantsOf(r.Context()).LocalOnly {
			// Only registry models are ranked, and those need no probe to judge.
			set, local := newLocalSet(cfg, localmodels.Snapshot{}), *cfg
			local.Models = slices.DeleteFunc(slices.Clone(cfg.Models), func(m config.Model) bool { return !set.Allowed(m.ID) })
			cfg = &local
		}
		for _, c := range s.d.Rank(cfg, sc.Join, q) {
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

// msgLocalSpendLog is all a local-only token is told of a failed spend log
// read: the database's own text may quote a model name.
const msgLocalSpendLog = "the model server could not read the spend log"

// spend answers GET /control/v1/spend?start=RFC3339&end=RFC3339 from the
// LiteLLM spend log. A database nothing names is 503 spend_not_configured;
// any other failure is 503 spend_unavailable. Neither message carries the
// connection string (spend's own errors never do). A local-only token's totals
// are summed by localSpend instead, and it gets no error text.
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
	localOnly := grantsOf(r.Context()).LocalOnly
	query := s.d.Spend
	if localOnly {
		query = s.localSpend
	}
	if query == nil {
		writeError(w, http.StatusServiceUnavailable, modelapi.CodeSpendNotConfigured, modelapi.MsgSpendNotConfigured)
		return
	}
	res, err := query(r.Context(), bounds[0], bounds[1])
	if err != nil {
		if errors.Is(err, litellm.ErrNoDatabase) || errors.Is(err, spend.ErrNoConnectionString) {
			writeError(w, http.StatusServiceUnavailable, modelapi.CodeSpendNotConfigured, modelapi.MsgSpendNotConfigured)
			return
		}
		msg := fmt.Sprintf("spend unavailable: %v", err)
		if localOnly {
			msg = msgLocalSpendLog
		}
		writeError(w, http.StatusServiceUnavailable, modelapi.CodeSpendUnavailable, msg)
		return
	}
	rep := modelapi.SpendReport{Rows: []modelapi.SpendRow{}, Unattributed: res.Unattributed}
	rep.Rows = append(rep.Rows, res.Rows...)
	writeJSON(w, http.StatusOK, rep)
}

// localSpend is Deps.Spend for a local-only token. The spend log's per-group
// totals would include what a stale route, a fallback or an alias's earlier
// targets sent to a cloud model under an allowed name, so it sums the rows of
// Deps.Served that localRow keeps, one total per group. The rows arrive ordered
// by group. Unattributed stays 0.
func (s *Server) localSpend(ctx context.Context, start, end time.Time) (spend.Result, error) {
	if s.d.Served == nil {
		return spend.Result{}, spend.ErrNoConnectionString
	}
	rows, err := s.d.Served(ctx, start, end)
	if err != nil {
		return spend.Result{}, err
	}
	cfg := s.d.Config()
	set := newLocalSet(cfg, s.d.Inventory(cfg))
	var res spend.Result
	for _, r := range rows {
		if !localRow(set, r) {
			continue
		}
		if n := len(res.Rows); n == 0 || res.Rows[n-1].Model != r.ModelGroup {
			res.Rows = append(res.Rows, modelapi.SpendRow{Model: r.ModelGroup})
		}
		t := &res.Rows[len(res.Rows)-1]
		t.Requests += r.Requests
		t.PromptTokens += r.PromptTokens
		t.CompletionTokens += r.CompletionTokens
		t.Spend += r.Spend
	}
	return res, nil
}

// localRow reports whether a local-only token may see a served row: its group
// is allowed and so is the model that answered. A row with no served model is
// kept.
func localRow(set localSet, r spend.ServedRow) bool {
	return set.Allowed(r.ModelGroup) && (r.Model == "" || set.Served(r.Model))
}

// usage answers GET /control/v1/usage?since=SECONDS: the registry's alias
// chains joined with the spend log's rows over (as_of - since, as_of], as_of
// read from the server's own clock. since is required, whole seconds, between
// modelapi.MinUsageSince and MaxUsageSince; anything else is a 400. The
// database's state is the report's usage_status, never an HTTP error: a
// missing Served seam reads as not_configured, a query still running after
// Deps.UsageTimeout as unavailable, and the chains list either way. A
// local-only token's report is built from what it may use (localUsage).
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
	localOnly := grantsOf(r.Context()).LocalOnly
	if localOnly {
		s.localUsage(&in)
	}
	rep := usagereport.Build(in)
	if localOnly && rep.UsageReason != "" {
		rep.UsageReason = msgLocalSpendLog
	}
	writeJSON(w, http.StatusOK, rep)
}

// localUsage cuts a usage report's inputs to what a local-only token may use,
// so no count, target or model row is made from anything else. Rows are judged
// by localRow.
//
// The inventory is probed for every such report, whatever the rows hold, since
// a discovered model's route string needs it: the time taken depends on no
// name.
func (s *Server) localUsage(in *usagereport.Input) {
	set := newLocalSet(in.Cfg, s.d.Inventory(in.Cfg))
	cfg := *in.Cfg
	cfg.Aliases = slices.DeleteFunc(slices.Clone(cfg.Aliases), func(a config.Alias) bool { return !set.Allowed(a.ID) })
	cfg.Models = slices.DeleteFunc(slices.Clone(cfg.Models), func(m config.Model) bool { return !set.Allowed(m.ID) })
	in.Cfg = &cfg
	in.Rows = slices.DeleteFunc(slices.Clone(in.Rows), func(r spend.ServedRow) bool { return !localRow(set, r) })
}
