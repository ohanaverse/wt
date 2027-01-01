package modelclient

import (
	"github.com/ohanaverse/wt/internal/modelapi"
	"github.com/ohanaverse/wt/internal/modelping"
)

// clean is this package's name for modelping.Clean: the server is a remote
// party (style guide M11), so every string it sends passes through here
// before wt shows it.
func clean(s string) string { return modelping.Clean(s) }

// cleanCapped is clean plus a cut to maxRunes: the score strings have caps the
// wire contract states (modelapi.MaxScore*). It is modelapi.ClampScore, the one
// implementation the host and the session screens share.
func cleanCapped(s string, maxRunes int) string { return modelapi.ClampScore(s, maxRunes) }

func cleanScores(s *modelapi.ScoresInfo) {
	s.Scorer = cleanCapped(s.Scorer, modelapi.MaxScoresName)
	s.GeneratedAt = cleanCapped(s.GeneratedAt, modelapi.MaxScoresName)
	s.Problem = cleanCapped(s.Problem, modelapi.MaxScoresProblem)
}

func cleanAll(ss []string) []string {
	for i, s := range ss {
		ss[i] = clean(s)
	}
	return ss
}
