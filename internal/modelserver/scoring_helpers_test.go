package modelserver

import (
	"github.com/ohanaverse/local-ai-setup/wt/internal/identity"
	"github.com/ohanaverse/local-ai-setup/wt/internal/scores"
	"github.com/ohanaverse/local-ai-setup/wt/internal/scorestest"
)

// scoringOf is the Scoring a request would take, built from a scorestest
// fixture, for BuildCatalog's sc argument.
func scoringOf(b scorestest.Built) *Scoring {
	return &Scoring{Result: b.Result, Catalog: b.Catalog, Join: b.Join}
}

// joinOne is a Scoring whose Joiner answers one row (provider/model) with a
// hand-built entry under identity name/family, and every other row with
// nothing. It reaches what the scores parser refuses to produce (an entry
// with over-long or control-character strings), so the host's own clamp is
// tested by itself.
func joinOne(provider, model, name, family string, e scores.Entry) *Scoring {
	return &Scoring{Join: func(p, m string) scores.Joined {
		if p != provider || m != model {
			return scores.Joined{}
		}
		return scores.Joined{
			Matched:  true,
			Identity: identity.Entry{Name: name, Family: family},
			Entry:    e,
			Scored:   true,
		}
	}}
}
