// `wt profile slots add|set|rm`: edit slot-profiles.toml in place through
// internal/slotedit, which backs the file up and refuses a write that would
// leave a profile unusable. See docs/wt-agents/slot-profiles.md.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/agents"
	"github.com/ohanaverse/local-ai-setup/wt/internal/cli"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelclient"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
	"github.com/ohanaverse/local-ai-setup/wt/internal/slotedit"
	"github.com/ohanaverse/local-ai-setup/wt/internal/usage"
	"github.com/ohanaverse/local-ai-setup/wt/internal/windows"
	"github.com/spf13/cobra"
)

// slotAgent is the agent `wt profile slots add` writes profiles for.
const slotAgent = "claude"

// slotsCmd is `wt profile slots`. Subcommands are registered here, in one
// place.
func slotsCmd(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:   "slots",
		Short: "Add, change and remove slot profiles in slot-profiles.toml",
	}
	c.AddCommand(slotsAddCmd(a), slotsSetCmd(a), slotsRepointCmd(a), slotsRmCmd(a), slotsUsageCmd(a), slotsCandidatesCmd(a))
	return c
}

// parseKV splits a repeated "key=value" flag into pairs, in order.
func parseKV(flag string, vals []string) ([][2]string, error) {
	out := make([][2]string, 0, len(vals))
	for _, v := range vals {
		k, val, ok := strings.Cut(v, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("--%s %q: want KEY=VALUE", flag, v)
		}
		out = append(out, [2]string{k, val})
	}
	return out, nil
}

// parseSlotFlags turns repeated --slot name=id values into a map, refusing a
// slot the agent does not declare and a slot given twice.
func parseSlotFlags(vals []string) (map[string]string, error) {
	pairs, err := parseKV("slot", vals)
	if err != nil {
		return nil, err
	}
	declared := agents.SlotDrivers().Slots(slotAgent)
	slots := map[string]string{}
	for _, kv := range pairs {
		if !slices.Contains(declared, kv[0]) {
			return nil, fmt.Errorf("--slot %s=%s: %s declares the slots %s", kv[0], kv[1], slotAgent, strings.Join(declared, ", "))
		}
		if _, dup := slots[kv[0]]; dup {
			return nil, fmt.Errorf("--slot %s given twice", kv[0])
		}
		slots[kv[0]] = kv[1]
	}
	return slots, nil
}

// parseEnvFlags turns repeated --env KEY=VALUE flags into a map, refusing a
// key given twice: like a repeated --slot, a duplicate is a mistake to
// correct, not a value to silently overwrite.
func parseEnvFlags(flag string, vals []string) (map[string]string, error) {
	pairs, err := parseKV(flag, vals)
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	for _, kv := range pairs {
		if _, dup := env[kv[0]]; dup {
			return nil, fmt.Errorf("--%s %s given twice", flag, kv[0])
		}
		env[kv[0]] = kv[1]
	}
	return env, nil
}

// slotEditStill is what a refused `profile slots add|set|rm` says is still
// true.
const slotEditStill = "nothing was changed"

// slotEditOptions builds the Apply options for an add or a set: the model ids
// a slot of target may name, and target, the profile that must be usable
// afterwards. The ids are the model server's catalog rows (one Catalog read),
// and a server that is not configured or does not answer fails the command
// hard (exit 1, nothing was changed): a write that cannot be checked against
// what the server serves is not made. The registry is never read.
func slotEditOptions(ctx context.Context, a *app, target string) (slotedit.Options, error) {
	ms, err := a.openModels(ctx, slotEditStill)
	if err != nil {
		return slotedit.Options{}, remoteExit(err) // openModels' errors carry the still clause
	}
	cat, err := ms.client.Catalog(ctx)
	if err != nil {
		return slotedit.Options{}, remoteExit(modelclient.Still(err, slotEditStill))
	}
	ids := make([]string, 0, len(cat.Rows))
	for _, r := range cat.Rows {
		ids = append(ids, r.ID)
	}
	return slotedit.Options{Drivers: agents.SlotDrivers(), ModelIDs: ids, Target: target}, nil
}

// slotRemoveOptions builds the Apply options for a removal: no target and no
// model ids (a removal checks no profile's ids), so `profile slots rm` needs
// neither a registry nor a model server.
func slotRemoveOptions() slotedit.Options {
	return slotedit.Options{Drivers: agents.SlotDrivers()}
}

// applySlotEdit runs edit through slotedit.Apply on slot-profiles.toml, then
// reloads the app's slot state from disk and prints the backup path (or
// "created") followed by the `wt profile list` slot section.
func applySlotEdit(w io.Writer, a *app, edit func([]byte) ([]byte, error), o slotedit.Options) error {
	backup, err := slotedit.Apply(profiles.SlotPath(), edit, o)
	if err != nil {
		return err
	}
	if backup == "" {
		fmt.Fprintf(w, "created %s\n", profiles.SlotPath())
	} else {
		fmt.Fprintf(w, "backup: %s\n", backup)
	}
	// The write made the app's cached slot state stale.
	a.slotChecks, a.slotUnknown, a.slotLoadErr = loadSlotState()
	return writeSlotProfileList(w, a)
}

func slotsAddCmd(a *app) *cobra.Command {
	var slotFlags, envFlags []string
	var def, comment string
	var ctxTokens int
	c := &cobra.Command{
		Use: "add <name>", Short: "Add a slot profile for claude", Args: cobra.ExactArgs(1), SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if !profiles.SlotNameOK(name) {
				return fmt.Errorf("profile name %q: use lowercase letters, digits and hyphens, starting with a letter or digit", name)
			}
			slots, err := parseSlotFlags(slotFlags)
			if err != nil {
				return err
			}
			env, err := parseEnvFlags("env", envFlags)
			if err != nil {
				return err
			}
			o, err := slotEditOptions(cmd.Context(), a, name)
			if err != nil {
				return err
			}
			if ctxTokens < 0 {
				return fmt.Errorf("--context %d: use a token count, or leave it out to derive the window", ctxTokens)
			}
			p := profiles.SlotProfile{Name: name, Agent: slotAgent, Default: def, Slots: slots, Context: ctxTokens}
			if len(env) > 0 {
				p.Env = env
			}
			return applySlotEdit(cmd.OutOrStdout(), a, func(src []byte) ([]byte, error) {
				return slotedit.Add(src, p, comment)
			}, o)
		},
	}
	c.Flags().StringArrayVar(&slotFlags, "slot", nil, "slot=registry-id (repeatable)")
	c.Flags().StringVar(&def, "default", "sonnet", "the default slot")
	c.Flags().StringArrayVar(&envFlags, "env", nil, "KEY=VALUE env entry (repeatable)")
	c.Flags().StringVar(&comment, "comment", "", "comment written above the entry")
	c.Flags().IntVar(&ctxTokens, "context", 0, "context window in tokens the session declares (default: derived from the slot models)")
	return c
}

func slotsSetCmd(a *app) *cobra.Command {
	var slotFlags, envFlags, unsetFlags []string
	var def string
	var ctxTokens int
	c := &cobra.Command{
		Use: "set <name>", Short: "Change slots, default or env of a slot profile", Args: cobra.ExactArgs(1), SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			slots, err := parseSlotFlags(slotFlags)
			if err != nil {
				return err
			}
			env, err := parseEnvFlags("env", envFlags)
			if err != nil {
				return err
			}
			if len(slots) == 0 && len(env) == 0 && len(unsetFlags) == 0 && !cmd.Flags().Changed("default") && !cmd.Flags().Changed("context") {
				return fmt.Errorf("nothing to change: give at least one of --slot, --default, --env, --unset-env, --context")
			}
			patch := slotedit.Patch{UnsetEnv: unsetFlags}
			if len(slots) > 0 {
				patch.Slots = slots
			}
			if len(env) > 0 {
				patch.SetEnv = env
			}
			if cmd.Flags().Changed("default") {
				patch.Default = &def
			}
			if cmd.Flags().Changed("context") {
				if ctxTokens < 0 {
					return fmt.Errorf("--context %d: use a token count, or 0 to derive the window again", ctxTokens)
				}
				patch.Context = &ctxTokens
			}
			o, err := slotEditOptions(cmd.Context(), a, name)
			if err != nil {
				return err
			}
			return applySlotEdit(cmd.OutOrStdout(), a, func(src []byte) ([]byte, error) {
				return slotedit.Set(src, name, patch)
			}, o)
		},
	}
	c.Flags().StringArrayVar(&slotFlags, "slot", nil, "slot=registry-id to set (repeatable)")
	c.Flags().StringVar(&def, "default", "", "new default slot")
	c.Flags().StringArrayVar(&envFlags, "env", nil, "KEY=VALUE env entry to set (repeatable)")
	c.Flags().StringArrayVar(&unsetFlags, "unset-env", nil, "env KEY to remove (repeatable)")
	c.Flags().IntVar(&ctxTokens, "context", 0, "context window in tokens the session declares; 0 derives it from the slot models again")
	return c
}

// slotsRepointCmd is `wt profile slots repoint <alias/old> <alias/new>`
// (#687): after `wt-model alias rename`, move every slot profile on this
// machine from the old alias id to the new one. wt-model cannot reach this
// file, so the move is explicit and runs on each session machine; it is
// idempotent, so running it again, or on a machine that never used the old
// id, is safe.
func slotsRepointCmd(a *app) *cobra.Command {
	var dryRun bool
	c := &cobra.Command{
		Use:   "repoint <alias/old> <alias/new>",
		Short: "Move every slot profile from a renamed alias to its new id",
		Long: "Rewrite every slot value (and env value that names a model, as\n" +
			"REMEMBER_MODEL does) that equals <alias/old> to <alias/new>, in every profile,\n" +
			"in one locked, backed-up write: the same lock and .bak as `slots set`. Run it\n" +
			"on each machine that launches slot profiles after `wt-model alias rename`\n" +
			"prints it; the old id keeps working as a redirect until `wt-model alias rm\n" +
			"--finished` removes it. It prints the profiles it changed, and `no change`\n" +
			"when none use <alias/old>, so a second run is harmless.\n\n" +
			"<alias/new> must be on the model server and not itself a redirect.\n\n" +
			"Flags:\n" +
			"  --dry-run   name the profiles that would change and write nothing",
		Example: "  wt profile slots repoint alias/sonnet-main alias/main --dry-run\n" +
			"  wt profile slots repoint alias/sonnet-main alias/main",
		Args: cobra.ExactArgs(2), SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSlotsRepoint(cmd.Context(), cmd.OutOrStdout(), a, args[0], args[1], dryRun)
		},
	}
	c.Flags().BoolVar(&dryRun, "dry-run", false, "name the profiles that would change and write nothing")
	return c
}

// runSlotsRepoint is `wt profile slots repoint`.
func runSlotsRepoint(ctx context.Context, w io.Writer, a *app, from, to string, dryRun bool) error {
	for _, id := range []string{from, to} {
		if !strings.HasPrefix(id, config.AliasIDPrefix) {
			return fmt.Errorf("%q is not an alias id (alias/<name>); repoint moves a renamed alias, `wt profile slots set` changes a slot to any other model", id)
		}
	}
	if from == to {
		return fmt.Errorf("%q is both the old and the new id; nothing to repoint", from)
	}
	// A file with no profile on the old id needs no server: say so first.
	src, rerr := os.ReadFile(profiles.SlotPath())
	if rerr != nil && !os.IsNotExist(rerr) {
		return rerr
	}
	_, changed, err := slotedit.Repoint(src, from, to)
	if err != nil {
		return err
	}
	if len(changed) == 0 {
		fmt.Fprintf(w, "no change: no slot profile uses %s\n", cli.VisibleID(from))
		return nil
	}
	// The new id is checked against what the server serves, as `slots set`
	// checks a slot: a typo here would break every profile it moves.
	ms, err := a.openModels(ctx, slotEditStill)
	if err != nil {
		return remoteExit(err)
	}
	cat, err := ms.client.Catalog(ctx)
	if err != nil {
		return remoteExit(modelclient.Still(err, slotEditStill))
	}
	i := slices.IndexFunc(cat.Rows, func(r modelapi.Row) bool { return r.ID == to })
	switch {
	case i < 0:
		return fmt.Errorf("%s is not a model or alias on the model server; nothing was changed", cli.VisibleID(to))
	case cat.Rows[i].RedirectTo != "":
		return fmt.Errorf("%s is itself a redirect to %s; repoint to %s. Nothing was changed", cli.VisibleID(to), cli.VisibleID(cat.Rows[i].RedirectTo), cli.VisibleID(cat.Rows[i].RedirectTo))
	}
	if dryRun {
		fmt.Fprintf(w, "would repoint %s -> %s in: %s\ndry run: nothing was changed\n", cli.VisibleID(from), cli.VisibleID(to), strings.Join(changed, ", "))
		return nil
	}
	var done []string
	o := slotedit.Options{Drivers: agents.SlotDrivers()}
	if err := applySlotEdit(w, a, func(b []byte) ([]byte, error) {
		out, names, err := slotedit.Repoint(b, from, to)
		done = names
		return out, err
	}, o); err != nil {
		return err
	}
	fmt.Fprintf(w, "repointed %s -> %s in: %s\n", cli.VisibleID(from), cli.VisibleID(to), strings.Join(done, ", "))
	return nil
}

func slotsRmCmd(a *app) *cobra.Command {
	return &cobra.Command{
		Use: "rm <name>", Short: "Remove a slot profile", Args: cobra.ExactArgs(1), SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			return applySlotEdit(cmd.OutOrStdout(), a, func(src []byte) ([]byte, error) {
				return slotedit.Remove(src, name)
			}, slotRemoveOptions())
		},
	}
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
			// One read of the file feeds both halves of the report: the
			// parsed profiles and their leading comments.
			src, rerr := os.ReadFile(profiles.SlotPath())
			if rerr != nil && !os.IsNotExist(rerr) {
				return rerr
			}
			store, err := profiles.ParseSlots(src)
			if err != nil {
				return err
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
				fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%s\t%s\n", r.Name, all[i].OneDay, all[i].SevenDay, all[i].ThirtyDay, lastS,
					strings.ReplaceAll(r.Comment, "\n", " "))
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
