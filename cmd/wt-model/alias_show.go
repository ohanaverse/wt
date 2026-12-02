// wt-model alias show (#806): one alias's targets with what judging each
// takes, the identity, tier, prices and window, joined from the registry, the
// identity catalog and the scores file (modeladmin.TargetReviews, the
// Aliases tab's targets screen's rows). It reads; it writes nothing and asks
// no server or proxy.
package main

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/cli"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modeladmin"
	"github.com/ohanaverse/local-ai-setup/wt/internal/windows"
	"github.com/spf13/cobra"
)

func aliasShowCmd(h *host) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "show <alias/name>",
		Short: "Show one alias's targets with their identity, tier, prices and windows",
		Long: "Show the alias's window and where it comes from (set: its own\n" +
			"context_window; derived: the smallest of its targets' windows; default: a\n" +
			"target states none, so 262144 is a guess), then one row per target, lowest\n" +
			"order first (a redirect shows the targets of the alias it redirects to):\n\n" +
			"  ORDER     its LiteLLM order (1 first tried; equal orders share requests)\n" +
			"  TARGET    the registry model id\n" +
			"  IDENTITY  the identity catalog's identity_name, - when it lists none\n" +
			"  TIER      the scores file's display for the identity, - when unscored\n" +
			"  CONF      the score's confidence\n" +
			"  IN/CACHE/OUT  prices per million tokens (- when the registry states\n" +
			"            none; a * after OUT: a time_prices row applies at some hours;\n" +
			"            a subscription model shows its price in IN)\n" +
			"  PRICED    the date of pricing_updated_at\n" +
			"  CONTEXT   the target's window (* when it states none and 262144 is the\n" +
			"            default; < when it is below the alias's window)\n\n" +
			"An alias the registry cannot use is shown with a warning saying why. It\n" +
			"reads the registry, the identity catalog and the scores file only.\n\n" +
			"Flags:\n" +
			"  --json   print one JSON document (docs/contracts/alias-show.sample.json)\n\n" +
			"Exit codes:\n" +
			"  0  shown\n" +
			"  1  the registry could not be read, or the id is not an alias",
		Example:      "  wt-model alias show alias/main\n  wt-model alias show alias/main --json",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return h.runAliasShow(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), args[0], asJSON)
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print one JSON document (docs/contracts/alias-show.sample.json)")
	return c
}

// aliasShowJSON is `wt-model alias show --json`'s one document (J1, J4):
// Alias is null only beside an error. Warnings is always present.
type aliasShowJSON struct {
	Version  int            `json:"version"`
	Alias    *aliasShowBody `json:"alias"`
	Warnings []string       `json:"warnings"`
	Error    *jsonErrorBody `json:"error,omitempty"`
}

type aliasShowBody struct {
	ID         string  `json:"id"`
	RedirectTo *string `json:"redirect_to"`
	// Context is the alias's window, null when unknown (a missing or native
	// target); ContextSource (set, derived or default) is left out then.
	Context       *int              `json:"context"`
	ContextSource string            `json:"context_source,omitempty"`
	Targets       []aliasShowTarget `json:"targets"`
}

// aliasShowTarget is one target. Known is false for a target the registry
// has no model for: every other value is then null (below_alias false).
type aliasShowTarget struct {
	Order          int                `json:"order"`
	Model          string             `json:"model"`
	Known          bool               `json:"known"`
	IdentityName   *string            `json:"identity_name"`
	IdentityFamily *string            `json:"identity_family"`
	ScoreDisplay   *string            `json:"score_display"`
	ScoreLabel     *string            `json:"score_label"`
	Confidence     *string            `json:"confidence"`
	Price          *aliasShowPrice    `json:"price"`
	Subscription   *aliasShowSubPrice `json:"subscription"`
	PricingUpdated *string            `json:"pricing_updated_at"`
	Context        *int               `json:"context"`
	ContextSource  string             `json:"context_source,omitempty"`
	BelowAlias     bool               `json:"below_alias"`
}

// aliasShowPrice is a model's flat prices per million tokens, each null when
// the registry states none; TimePriced says a time_prices row also applies.
type aliasShowPrice struct {
	Input      *float64 `json:"input"`
	Cache      *float64 `json:"cache"`
	Output     *float64 `json:"output"`
	TimePriced bool     `json:"time_priced"`
}

// aliasShowSubPrice is a subscription model's price per period ("month",
// "year", or null when the registry states none).
type aliasShowSubPrice struct {
	Price  float64 `json:"price"`
	Period *string `json:"period"`
}

// runAliasShow is `wt-model alias show`.
func (h *host) runAliasShow(ctx context.Context, out, errOut io.Writer, id string, asJSON bool) error {
	fail := func(err error) error {
		if !asJSON {
			return err
		}
		doc := aliasShowJSON{Version: 1, Warnings: []string{}, Error: &jsonErrorBody{Message: err.Error()}}
		if werr := writeIndentedJSON(out, doc); werr != nil {
			return werr
		}
		return exitcode.New(1, err, true)
	}
	cfg, loadErr := h.hostConfig()
	if loadErr != nil {
		return fail(config.ConfigError(loadErr))
	}
	id = strings.TrimSpace(id)
	a, ok := cfg.AliasByID(id)
	if !ok {
		return fail(fmt.Errorf("%w: %q (`wt-model alias list` shows every alias)", config.ErrAliasNotFound, id))
	}
	views := modeladmin.AliasViews(cfg)
	view := views[slices.IndexFunc(views, func(v modeladmin.AliasView) bool { return v.ID == a.ID })]
	join, note := h.aliasScores(ctx)
	if note != "" {
		fmt.Fprintf(errOut, "wt-model: note: scores: %s\n", note)
	}
	reviews := modeladmin.TargetReviews(cfg, a.ID, join)
	warnings := []string{}
	if err := config.AliasFault(cfg, a); err != nil {
		warnings = append(warnings, oneLineText(err.Error())+"; its routes are left as they are")
	}
	if asJSON {
		return writeIndentedJSON(out, aliasShowJSON{Version: 1, Alias: aliasShowDoc(view, reviews), Warnings: warnings})
	}
	printAliasShow(out, view, reviews)
	for _, w := range warnings {
		fmt.Fprintf(errOut, "wt-model: warning: %s\n", cli.VisibleID(w))
	}
	return nil
}

// aliasShowDoc is the document's alias object.
func aliasShowDoc(v modeladmin.AliasView, reviews []modeladmin.TargetReview) *aliasShowBody {
	body := &aliasShowBody{ID: v.ID, Targets: []aliasShowTarget{}}
	if v.RedirectTo != "" {
		body.RedirectTo = &v.RedirectTo
	}
	if v.Context > 0 {
		body.Context = &v.Context
		body.ContextSource = string(v.ContextSource)
	}
	str := func(s string) *string {
		if s == "" || s == "-" {
			return nil
		}
		return &s
	}
	for _, r := range reviews {
		t := aliasShowTarget{Order: r.Order, Model: r.Model, Known: r.Known}
		if r.Known {
			t.IdentityName, t.IdentityFamily = str(r.IdentityName), str(r.IdentityFamily)
			t.ScoreDisplay, t.ScoreLabel, t.Confidence = str(r.Score), str(r.Label), str(r.Confidence)
			t.Price = &aliasShowPrice{Input: r.Input, Cache: r.Cache, Output: r.Output, TimePriced: r.TimePriced}
			if r.Subscription != nil {
				t.Subscription = &aliasShowSubPrice{Price: *r.Subscription, Period: str(r.SubscriptionPeriod)}
			}
			if r.HasPricedAt {
				s := r.PricedAt.UTC().Format(time.RFC3339)
				t.PricingUpdated = &s
			}
			if r.Window.Tokens > 0 {
				w := r.Window.Tokens
				t.Context, t.ContextSource = &w, string(r.Window.Source)
			}
			t.BelowAlias = r.BelowAlias
		}
		body.Targets = append(body.Targets, t)
	}
	return body
}

// printAliasShow is the text view: a header line, the table and a legend
// line for each mark the table uses. Registry text is made printable.
func printAliasShow(out io.Writer, v modeladmin.AliasView, reviews []modeladmin.TargetReview) {
	head := cli.VisibleID(v.ID)
	if v.RedirectTo != "" {
		head += "  redirect to " + cli.VisibleID(v.RedirectTo)
	}
	context := "context -"
	if v.Context > 0 {
		context = "context " + strconv.Itoa(v.Context) + " (" + string(v.ContextSource) + ")"
	}
	fmt.Fprintf(out, "%s  %s\n", head, context)
	if len(reviews) == 0 {
		fmt.Fprintln(out, "no targets")
		return
	}
	dash := func(s string) string {
		if s == "" {
			return "-"
		}
		return cli.VisibleID(s)
	}
	money := func(p *float64) string {
		if p == nil {
			return "-"
		}
		return strconv.FormatFloat(*p, 'f', 2, 64)
	}
	var timed, defaulted, below bool
	cells := make([][]string, 0, len(reviews))
	for _, r := range reviews {
		row := []string{strconv.Itoa(r.Order), cli.VisibleID(r.Model)}
		if !r.Known {
			row = append(row, "-", "-", "-", "-", "-", "-", "-", "-")
			cells = append(cells, row)
			continue
		}
		in, cache, outP := money(r.Input), money(r.Cache), money(r.Output)
		if r.Subscription != nil {
			in, cache, outP = "sub "+money(r.Subscription)+periodShort(r.SubscriptionPeriod), "-", "-"
		} else if r.TimePriced {
			outP += "*"
			timed = true
		}
		priced := "-"
		if r.HasPricedAt {
			priced = r.PricedAt.UTC().Format("2006-01-02")
		}
		window := modeladmin.WindowMarked(r.Window.Tokens, r.Window.Source)
		defaulted = defaulted || r.Window.Tokens > 0 && r.Window.Source == windows.SourceDefault
		if r.BelowAlias {
			window += " <"
			below = true
		}
		row = append(row, dash(r.IdentityName), dash(r.Score), dash(r.Confidence), in, cache, outP, priced, window)
		cells = append(cells, row)
	}
	cols := []cli.PlainColumn{{Head: "ORDER", Right: true}, {Head: "TARGET"}, {Head: "IDENTITY"}, {Head: "TIER"}, {Head: "CONF"},
		{Head: "IN", Right: true}, {Head: "CACHE", Right: true}, {Head: "OUT", Right: true}, {Head: "PRICED"}, {Head: "CONTEXT"}}
	fmt.Fprintln(out, cli.RenderPlainTable(cols, cells, 0))
	if timed {
		fmt.Fprintln(out, "OUT*: a time_prices row also applies at some hours")
	}
	if defaulted {
		fmt.Fprintf(out, "*: the target states no window; %d is the default\n", windows.DefaultFloor)
	}
	if below {
		fmt.Fprintf(out, "<: below the alias's window of %d\n", v.Context)
	}
}

// periodShort is a subscription period as a price suffix: /mo, /yr, or ""
// for none (or one the registry spells otherwise).
func periodShort(p string) string {
	switch p {
	case "month":
		return "/mo"
	case "year":
		return "/yr"
	}
	return ""
}
