package modelserver

import (
	"strings"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/identity"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/scores"
)

// Scoring is one read of the scores: the scores file's Result, the identity
// catalog it was resolved against and the Joiner over both. A request takes
// one Scoring and uses it for everything it answers, so its rows and its
// status come from the same read.
type Scoring struct {
	Result  scores.Result
	Catalog *identity.Catalog
	Join    scores.Joiner
}

// defaultScoring is the production Deps.Scoring: the identity catalog (the
// shipped one plus the user's overlay) and the scores file, both read for
// this call, so an overlay edit or a new scores file shows on the next request
// without a restart. The scores file goes through scores.Load's stat-keyed
// cache; the catalog is parsed afresh each time (measured under 3 ms a call,
// see BenchmarkDefaultScoring). It never fails: what is wrong is the
// Result's Info.Problem and Notes, and the catalog's notes. A [scoring] file
// setting the home config refuses (a wrong type, blank, or a config.toml that
// does not parse) falls back to the default scores file, and a session is told
// so through Info.Problem; the setting's own warning names the host's config
// path, so only this fixed, path-free sentence goes on the wire.
func defaultScoring() Scoring {
	l := identity.Load(identity.DefaultOverlayPath())
	sh, warns, err := config.ScoringSettings()
	ignored := err != nil || len(warns) != 0
	if ignored {
		sh = config.ScoringHome{}
	}
	res := scores.Load(scores.Path(sh.File), &l.Catalog)
	if ignored {
		if res.Info.Problem == "" {
			res.Info.Problem = problemScoringSetting
		} else {
			res.Info.Problem += "; " + problemScoringSetting
		}
	}
	return Scoring{Result: res, Catalog: &l.Catalog, Join: scores.NewJoiner(&l.Catalog, res.Index)}
}

// problemScoringSetting is what a session reads when the host's [scoring] file
// setting was refused. It carries no path or value from the host's config.
const problemScoringSetting = "the host's [scoring] file setting is unusable (see wt-model model list); the default scores file is used"

// scoring is this request's read through Deps.Scoring; the zero Scoring (no
// scores, a nil Joiner) when the seam is unset.
func (s *Server) scoring() Scoring {
	if s.d.Scoring == nil {
		return Scoring{}
	}
	return s.d.Scoring()
}

// scoresInfoWire is the scores status a session receives. The host path
// never goes on the wire: Result.Info.Problem is path-free by contract, and
// every occurrence of Result.Path a problem might still hold is replaced by
// "the scores file" all the same. Each string is cleaned and capped.
func scoresInfoWire(r scores.Result) modelapi.ScoresInfo {
	problem := r.Info.Problem
	if r.Path != "" {
		problem = strings.ReplaceAll(problem, r.Path, "the scores file")
	}
	return modelapi.ScoresInfo{
		Scorer:      wireText(r.Info.Scorer, modelapi.MaxScoresName),
		GeneratedAt: wireText(r.Info.GeneratedAt, modelapi.MaxScoresName),
		Problem:     wireText(problem, modelapi.MaxScoresProblem),
	}
}

// wireText is the host's clamp on a score string it sends: one printable line
// of at most maxRunes runes (modelapi.ClampScore, the clamp every reader of
// the wire shares).
func wireText(s string, maxRunes int) string {
	return modelapi.ClampScore(s, maxRunes)
}
