// `wt profile slots usage|candidates`: the read-only views of the slot
// profiles. `usage` reads the session's copy (profileSource: the model
// server's, or this machine's file in native mode) and the local launch log;
// `candidates` asks the model server. The writes (add|set|rm|repoint) moved to
// `wt-model profile slots` (moved.go). See docs/wt-agents/slot-profiles.md.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/cli"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelclient"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
	"github.com/ohanaverse/local-ai-setup/wt/internal/slotedit"
	"github.com/ohanaverse/local-ai-setup/wt/internal/usage"
	"github.com/ohanaverse/local-ai-setup/wt/internal/windows"
	"github.com/spf13/cobra"
)

// slotsCmd is `wt profile slots`. Subcommands are registered here, in one
// place; the moved writes are pointer stubs added by addMovedStubs.
func slotsCmd(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:   "slots",
		Short: "Review slot profiles: launches per profile and candidate models (edit them with wt-model profile slots)",
	}
	c.AddCommand(slotsUsageCmd(a), slotsCandidatesCmd(a))
	return c
}

// slotUsageJSON is one `wt profile slots usage --json` element.
type slotUsageJSON struct {
	Name        string            `json:"name"`
	Launches30d int               `json:"launches_30d"`
	LastLaunch  *string           `json:"last_launch"`
	Comment     string            `json:"comment"`
	Slots       map[string]string `json:"slots"`
}

func writeJSON(w io.Writer, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(b))
	return err
}

func slotsUsageCmd(a *app) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use: "usage", Short: "Show launches of each slot profile over the last 1, 7 and 30 days", Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			w := cmd.OutOrStdout()
			// One read of the session's copy feeds both halves of the
			// report: the parsed profiles and their leading comments.
			ps := a.profileSource(cmd.Context())
			if ps.slotsErr != nil {
				return ps.slotsErr
			}
			src := ps.Slots
			store, err := profiles.ParseSlots(src)
			if err != nil {
				return visibleErr(relabelParseErr(err, profileFileFrom(ps.Origin, "slot-profiles.toml")))
			}
			comments := slotedit.LeadingComments(src)
			asOf := time.Now()
			us := usage.NewStore()
			counts, last := us.AllActivity("", asOf)
			// Profiles in the file drive the rows: ids of a renamed or removed
			// profile linger in usage.jsonl and are not reported.
			var rows []slotUsageJSON
			var all []usage.UsageCounts
			for _, p := range store.Profiles {
				id := p.ID()
				r := slotUsageJSON{Name: p.Name, Launches30d: counts[id].ThirtyDay, Comment: comments[p.Name], Slots: p.Slots}
				if r.Slots == nil {
					r.Slots = map[string]string{}
				}
				if t, ok := last[id]; ok {
					s := t.UTC().Format(time.RFC3339)
					r.LastLaunch = &s
				}
				rows = append(rows, r)
				all = append(all, counts[id])
			}
			if asJSON {
				if rows == nil {
					rows = []slotUsageJSON{}
				}
				return writeJSON(w, rows)
			}
			if len(rows) == 0 {
				fmt.Fprintln(w, "slot profiles: (none defined)")
				return nil
			}
			tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "PROFILE\t1D\t7D\t30D\tLAST LAUNCH\tCOMMENT")
			for i, r := range rows {
				lastS := "-"
				if r.LastLaunch != nil {
					lastS = *r.LastLaunch
				}
				// The name and comment are the model server's text: shown
				// cleaned (a tab in a comment would also shift the columns).
				fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%s\t%s\n", cli.VisibleID(r.Name), all[i].OneDay, all[i].SevenDay, all[i].ThirtyDay, lastS,
					cli.VisibleID(strings.ReplaceAll(r.Comment, "\n", " ")))
			}
			return tw.Flush()
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return c
}

// candidateJSON is one candidate in `wt profile slots candidates --json`.
// The scorer's words are label (descriptive, not a rank) and score_display
// (the cell text); score is the raw number candidates are ranked by, only
// comparable within one scorer.
type candidateJSON struct {
	ID                 string   `json:"id"`
	Provider           string   `json:"provider"`
	Location           string   `json:"location"`
	Label              string   `json:"label"`
	Confidence         string   `json:"confidence"`
	Score              *float64 `json:"score"`
	ScoreDisplay       string   `json:"score_display"`
	Rated              bool     `json:"rated"`
	OpenWeights        bool     `json:"open_weights"`
	Context            int      `json:"context"`
	OutputPerMillion   *float64 `json:"output_per_million"`
	Subscription       *float64 `json:"subscription"`
	SubscriptionPeriod string   `json:"subscription_period"`
	Flags              []string `json:"flags"`
}

// wireCandidateJSON is one of the model server's candidates in the document
// the wt-manage-slot-profiles skill reads.
func wireCandidateJSON(c modelapi.Candidate) candidateJSON {
	j := candidateJSON{
		ID: c.ID, Provider: c.Provider, Location: c.Location, Label: c.Label, Confidence: c.Confidence,
		Score: c.Score, ScoreDisplay: c.ScoreDisplay, Rated: c.Rated, OpenWeights: c.OpenWeights, Context: c.Context,
		OutputPerMillion: c.OutputPerMillion, Subscription: c.Subscription, SubscriptionPeriod: c.SubscriptionPeriod, Flags: c.Flags,
	}
	if j.Flags == nil {
		j.Flags = []string{}
	}
	return j
}

// candidateReport is one `profile slots candidates` answer from the model
// server: the ranked candidates and the scores file's status. scorer names
// who wrote the file ("" when the server did not say); problem is why there
// are no (or doubtful) scores; generated is the file's generation time, aged
// against now, nil when there is none. genRaw is the server's stamp when it
// is not an RFC 3339 time (generated is then nil): it is passed through as
// it came, with no age.
type candidateReport struct {
	scorer    string
	problem   string
	generated *time.Time
	genRaw    string
	stale     []string
	cands     []candidateJSON
	now       time.Time
}

// write prints the report as `--json` (the skill's document) or as the table.
func (r candidateReport) write(w io.Writer, asJSON bool) error {
	if asJSON {
		out := struct {
			GeneratedAt *string         `json:"scores_generated_at"`
			Stale       []string        `json:"stale_sources"`
			Candidates  []candidateJSON `json:"candidates"`
		}{Stale: []string{}, Candidates: []candidateJSON{}}
		if r.generated != nil || r.genRaw != "" {
			s := r.genRaw
			if r.generated != nil {
				s = r.generated.UTC().Format(time.RFC3339)
			}
			out.GeneratedAt = &s
		}
		if len(r.stale) > 0 {
			out.Stale = r.stale
		}
		out.Candidates = append(out.Candidates, r.cands...)
		return writeJSON(w, out)
	}
	r.writeFreshness(w)
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "MODEL\tTIER\tSCORE\tOPEN\tCONTEXT\tOUT $/M\tFLAGS")
	for _, c := range r.cands {
		open := ""
		if c.OpenWeights {
			open = "open"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", cli.VisibleID(c.ID), cli.Dash(cli.VisibleID(c.Label)), cli.Dash(cli.VisibleID(c.ScoreDisplay)),
			open, windows.Short(c.Context), fmtPrice(c.OutputPerMillion), cli.VisibleID(strings.Join(c.Flags, ",")))
	}
	return tw.Flush()
}

// writeFreshness prints the table's first lines: the scores problem when the
// server sent one, then how old the scores are (naming the scorer when it is
// known), then the stale sources. A status with nothing in it says so.
func (r candidateReport) writeFreshness(w io.Writer) {
	if r.problem != "" {
		fmt.Fprintf(w, "scores: %s\n", cli.VisibleID(r.problem))
	}
	lead := "scores: "
	if r.scorer != "" {
		lead += cli.VisibleID(r.scorer) + ", "
	}
	switch {
	case r.generated != nil:
		fmt.Fprintf(w, "%sgenerated %s ago\n", lead, ageDays(r.now.Sub(*r.generated)))
	case r.genRaw != "":
		fmt.Fprintf(w, "%sgenerated %s (not a timestamp, so its age is not shown)\n", lead, cli.VisibleID(r.genRaw))
	case r.problem != "":
		// The problem line says it all.
	case r.scorer != "":
		fmt.Fprintf(w, "scores: %s (no generation time)\n", cli.VisibleID(r.scorer))
	default:
		fmt.Fprintln(w, "scores: none reported")
	}
	if len(r.stale) > 0 {
		fmt.Fprintf(w, "stale sources: %s\n", cli.VisibleID(strings.Join(r.stale, ", ")))
	}
}

// candidatesStill is what a `profile slots candidates` that could not ask the
// model server says is still true.
const candidatesStill = "no candidates were listed"

// remoteCandidates is the candidate ranking from the model server (one
// Candidates call), where the registry and the scores file live. The scores'
// age is taken on the server's clock.
func remoteCandidates(ctx context.Context, a *app, q modelclient.CandidateQuery) (candidateReport, error) {
	ms, err := a.openModels(ctx, candidatesStill)
	if err != nil {
		return candidateReport{}, remoteExit(err) // openModels' errors carry the still clause
	}
	cl, err := ms.client.Candidates(ctx, q)
	if err != nil {
		return candidateReport{}, remoteExit(modelclient.Still(err, candidatesStill))
	}
	r := candidateReport{scorer: cl.Scores.Scorer, problem: cl.Scores.Problem, stale: cl.StaleSources, now: ms.client.Now()}
	if cl.Scores.GeneratedAt != "" {
		if t, perr := time.Parse(time.RFC3339, cl.Scores.GeneratedAt); perr == nil {
			r.generated = &t
		} else {
			r.genRaw = cl.Scores.GeneratedAt // shown as it came, with no age
		}
	}
	for _, c := range cl.Candidates {
		r.cands = append(r.cands, wireCandidateJSON(c))
	}
	return r, nil
}

func fmtPrice(p *float64) string {
	if p == nil {
		return "-"
	}
	return fmt.Sprintf("%g", *p)
}

// ageDays renders an age in whole days, so the table never shows a Go
// duration such as 719h37m0s.
func ageDays(d time.Duration) string {
	switch days := int(d / (24 * time.Hour)); {
	case days < 1:
		return "less than a day"
	case days == 1:
		return "1 day"
	default:
		return fmt.Sprintf("%d days", days)
	}
}

func slotsCandidatesCmd(a *app) *cobra.Command {
	var asJSON, openOnly bool
	var provider, near string
	var perProvider int
	c := &cobra.Command{
		Use: "candidates", Short: "Rank registry models by the scorer's score and price for a slot", Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			w := cmd.OutOrStdout()
			if cmd.Flags().Changed("per-provider") && near == "" {
				return fmt.Errorf("--per-provider needs --near")
			}
			var providers []string
			for _, p := range strings.Split(provider, ",") {
				if p = strings.TrimSpace(p); p != "" {
					providers = append(providers, p)
				}
			}
			// A client session asks the model server, which holds the
			// registry and the scores file; it fails hard when the server is not
			// configured or does not answer.
			r, err := remoteCandidates(cmd.Context(), a, modelclient.CandidateQuery{OpenOnly: openOnly, Providers: providers, Near: near, PerProvider: perProvider})
			if err != nil {
				return err
			}
			return r.write(w, asJSON)
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	c.Flags().BoolVar(&openOnly, "open-only", false, "only open-weights models")
	c.Flags().StringVar(&provider, "provider", "", "comma-separated provider ids")
	c.Flags().StringVar(&near, "near", "", "registry model id: list the nearest-scoring models per provider")
	c.Flags().IntVar(&perProvider, "per-provider", 0, "with --near, models per provider (default 3)")
	return c
}
