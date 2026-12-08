// wt-model alias list / set / rm — the registry's [[aliases]] (#596): a
// gateway id (alias/<name>) that names one model or several in priority
// order. set and rm do one locked registry write (internal/modeladmin) and
// then the one route sync every registry write runs, which writes the
// alias's LiteLLM database rows. No output carries a row's litellm_params: a
// cloud target's row holds its resolved key (decision 13).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ohanaverse/local-ai-setup/wt/internal/cli"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/litellm"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modeladmin"
	"github.com/ohanaverse/local-ai-setup/wt/internal/servestate"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tomlw"
	"github.com/spf13/cobra"
)

// aliasListTimeout bounds `alias list`'s one read of LiteLLM's database (the
// ROUTED column): a proxy that does not answer makes the column `?`.
const aliasListTimeout = 10 * time.Second

// aliasCmd is `wt-model alias`. rec is where a running model server keeps its
// runtime record: the client sessions list and rm read are found through it.
func aliasCmd(h *host, rec servestate.Store) *cobra.Command {
	c := &cobra.Command{
		Use:   "alias",
		Short: "List, show, set, edit, rename and remove registry aliases (one gateway id for one model or a priority group)",
		Long: "An alias is a registry id alias/<name> that a slot profile, pi or codex can name\n" +
			"like a model: it routes to one model, or to several in priority order (a group;\n" +
			"LiteLLM tries a lower order first; targets with equal order share the requests).\n" +
			"Its routes live in LiteLLM's database and follow its targets: a cloud target always, a local\n" +
			"one while it runs. `wt-model alias set` re-points an alias with no gap and no\n" +
			"restart; `wt-model alias target add|rm|mv` changes one target and `alias set\n" +
			"--from` gives an alias another alias's list. `wt-model alias show` reviews\n" +
			"one alias's targets. `wt-model alias rename` gives an alias a new id and keeps the old id\n" +
			"working as a redirect until its sessions end. `wt-model model` has an Aliases\n" +
			"tab that does the same on a terminal.",
	}
	c.AddCommand(aliasListCmd(h, rec), aliasShowCmd(h), aliasSetCmd(h, rec), aliasTargetCmd(h, rec), aliasApplyCmd(h, rec), aliasRenameCmd(h), aliasRmCmd(h, rec))
	return c
}

func aliasListCmd(h *host, rec servestate.Store) *cobra.Command {
	var asJSON, asTOML bool
	c := &cobra.Command{
		Use:   "list",
		Short: "List the registry's aliases with their targets, window, client sessions and routes",
		Long: "List every alias in the registry, one row each:\n\n" +
			"  ALIAS     the alias id\n" +
			"  TARGETS   order:model for each target, lowest order first tried (a redirect\n" +
			"            shows the targets of the alias it redirects to)\n" +
			"  CONTEXT   the window the alias declares: its own context_window when it has\n" +
			"            one, else the smallest of its targets' windows, a target stating\n" +
			"            none reading the 262144 default; a * after it says the window\n" +
			"            rests on that default (a guess, not a stated window); - only when\n" +
			"            a target is missing or native with no window\n" +
			"  SESSIONS  client sessions of the running model server using it, - when no\n" +
			"            server is running (read through serve's runtime record)\n" +
			"  ROUTED    yes when LiteLLM's database has a row for it, no when it has none,\n" +
			"            ? when the proxy pair is not set or the database cannot be read\n" +
			"  REDIRECT  `-> alias/new` for an alias kept by `alias rename`; the column\n" +
			"            shows only when some alias is one\n\n" +
			"It needs neither a running model server nor the proxy. An alias the registry\n" +
			"cannot use (malformed, or a target that names no model) is listed, and a\n" +
			"warning says why. No output carries a route's parameters.\n\n" +
			"Flags:\n" +
			"  --json   print one JSON document (docs/contracts/alias-list.sample.json);\n" +
			"           context_source says where the window comes from: set (the\n" +
			"           alias's own), derived (the smallest of stated target windows) or\n" +
			"           default; the key is left out when the window is unknown\n" +
			"  --toml   print the aliases as [[aliases]] tables in the shape `alias apply`\n" +
			"           reads, each target with an explicit order and the alias's own\n" +
			"           context_window when it has one, and nothing else (no\n" +
			"           server or proxy is asked): `alias list --toml > aliases.toml`\n" +
			"           captures a machine's groups, and `alias apply aliases.toml`\n" +
			"           replays them (`no change` for an equivalent alias the registry\n" +
			"           already holds, whatever its spelling). Only aliases apply would\n" +
			"           accept are printed: a redirect, a malformed alias and one with a\n" +
			"           target naming no model are left out, and one stderr note names\n" +
			"           them. Notes are not printed. Exclusive with --json\n\n" +
			"Exit codes:\n" +
			"  0  done\n" +
			"  1  the registry could not be read, or --json and --toml were both given",
		Example:      "  wt-model alias list\n  wt-model alias list --json\n  wt-model alias list --toml > aliases.toml",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if asJSON && asTOML {
				cmd.SilenceUsage = false
				return errors.New("--json and --toml cannot be used together: pass one")
			}
			if asTOML {
				return h.runAliasListTOML(cmd.OutOrStdout(), cmd.ErrOrStderr())
			}
			return h.runAliasList(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), rec, asJSON)
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print one JSON document (docs/contracts/alias-list.sample.json)")
	c.Flags().BoolVar(&asTOML, "toml", false, "print the aliases in the shape alias apply reads (exclusive with --json)")
	return c
}

// runAliasListTOML is `wt-model alias list --toml`: the text from
// modeladmin.AliasesTOML on out and, when it left aliases out, one note on
// errOut naming each with its reason. It reads the registry only.
func (h *host) runAliasListTOML(out, errOut io.Writer) error {
	cfg, loadErr := h.hostConfig()
	if loadErr != nil {
		return config.ConfigError(loadErr)
	}
	text, skipped, err := modeladmin.AliasesTOML(cfg)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(out, text); err != nil {
		return err
	}
	if len(skipped) > 0 {
		parts := make([]string, 0, len(skipped))
		for _, s := range skipped {
			parts = append(parts, cli.VisibleID(s.ID)+" ("+cli.VisibleID(s.Why)+")")
		}
		noun := "aliases"
		if len(skipped) == 1 {
			noun = "alias"
		}
		fmt.Fprintf(errOut, "wt-model: note: %d %s skipped: %s\n", len(skipped), noun, strings.Join(parts, ", "))
	}
	return nil
}

// aliasListJSON is `wt-model alias list --json`'s one document (J1, J4).
// Lists are always present (J6); a scalar that exists but is unknown is null:
// context when a target is missing or native with no window (context_source
// is then left out), sessions with no server record, routed when the database
// was not read.
type aliasListJSON struct {
	Version  int            `json:"version"`
	Aliases  []aliasListRow `json:"aliases"`
	Warnings []string       `json:"warnings"`
	Error    *jsonErrorBody `json:"error,omitempty"`
}

type aliasListRow struct {
	ID string `json:"id"`
	// RedirectTo is the alias this one redirects to (#687), null for an
	// ordinary alias; Targets are then the effective ones.
	RedirectTo *string           `json:"redirect_to"`
	Targets    []aliasListTarget `json:"targets"`
	Context    *int              `json:"context"`
	// ContextSource is where Context comes from: set, derived or default
	// (windows.Source); left out with a null context.
	ContextSource string `json:"context_source,omitempty"`
	Sessions      *int   `json:"sessions"`
	Routed        *bool  `json:"routed"`
}

type aliasListTarget struct {
	Model string `json:"model"`
	Order int    `json:"order"`
}

// jsonErrorBody is J4's error object.
type jsonErrorBody struct {
	Message string `json:"message"`
}

// runAliasList is `wt-model alias list`.
func (h *host) runAliasList(ctx context.Context, out, errOut io.Writer, rec servestate.Store, asJSON bool) error {
	cfg, loadErr := h.hostConfig()
	if loadErr != nil {
		err := config.ConfigError(loadErr)
		if asJSON {
			doc := aliasListJSON{Version: 1, Aliases: []aliasListRow{}, Warnings: []string{}, Error: &jsonErrorBody{Message: err.Error()}}
			if werr := writeIndentedJSON(out, doc); werr != nil {
				return werr
			}
			return exitcode.New(1, err, true)
		}
		return err
	}
	views := modeladmin.AliasViews(cfg)
	var warnings []string
	for _, a := range cfg.Aliases {
		if err := config.AliasFault(cfg, a); err != nil {
			warnings = append(warnings, oneLineText(err.Error())+"; its routes are left as they are")
		}
	}
	sessions := h.clientSessions(ctx, errOut, rec, nil)()
	routed, routeWarn := h.routedAliases(ctx, cfg)
	if routeWarn != "" {
		warnings = append(warnings, routeWarn)
	}
	if asJSON {
		doc := aliasListJSON{Version: 1, Aliases: []aliasListRow{}, Warnings: append([]string{}, warnings...)}
		for _, v := range views {
			row := aliasListRow{ID: v.ID, Targets: []aliasListTarget{}}
			if v.RedirectTo != "" {
				row.RedirectTo = &v.RedirectTo
			}
			for _, t := range v.Targets {
				row.Targets = append(row.Targets, aliasListTarget{Model: t.Model, Order: t.Order})
			}
			if v.Context > 0 {
				row.Context = &v.Context
				row.ContextSource = string(v.ContextSource)
			}
			if sessions != nil {
				n := sessions[v.ID]
				row.Sessions = &n
			}
			if routed != nil {
				r := routed[v.ID]
				row.Routed = &r
			}
			doc.Aliases = append(doc.Aliases, row)
		}
		return writeIndentedJSON(out, doc)
	}
	if len(views) == 0 {
		fmt.Fprintln(out, "no aliases: `wt-model alias set alias/<name> --target ID` adds one")
	} else {
		cells := make([][]string, 0, len(views))
		anyRedirect := false
		for _, v := range views {
			anyRedirect = anyRedirect || v.RedirectTo != ""
		}
		for _, v := range views {
			parts := make([]string, 0, len(v.Targets))
			for _, t := range v.Targets {
				parts = append(parts, strconv.Itoa(t.Order)+":"+t.Model)
			}
			window, sess, route := modeladmin.WindowMarked(v.Context, v.ContextSource), "-", "?"
			if sessions != nil {
				sess = strconv.Itoa(sessions[v.ID])
			}
			if routed != nil {
				route = "no"
				if routed[v.ID] {
					route = "yes"
				}
			}
			// Registry text: no control sequence may reach the terminal.
			row := []string{cli.VisibleID(v.ID), cli.VisibleID(strings.Join(parts, ",")), window, sess, route}
			if anyRedirect {
				redirect := "-"
				if v.RedirectTo != "" {
					redirect = "-> " + cli.VisibleID(v.RedirectTo)
				}
				row = append(row, redirect)
			}
			cells = append(cells, row)
		}
		cols := []cli.PlainColumn{{Head: "ALIAS"}, {Head: "TARGETS"}, {Head: "CONTEXT"}, {Head: "SESSIONS"}, {Head: "ROUTED"}}
		if anyRedirect {
			cols = append(cols, cli.PlainColumn{Head: "REDIRECT"})
		}
		fmt.Fprintln(out, cli.RenderPlainTable(cols, cells, 0))
	}
	for _, w := range warnings {
		fmt.Fprintf(errOut, "wt-model: warning: %s\n", cli.VisibleID(w))
	}
	return nil
}

// aliasRoutesNoPair is the Aliases tab's footer when no proxy pair is set, so
// the routes were never asked for (#811).
const aliasRoutesNoPair = "routes not read: no LiteLLM proxy pair is set (wt-model litellm set --url URL --api-key KEY); ROUTED shows ?"

// aliasRoutesHalfPair is the footer when the pair has a url or a key but not
// both, so the routes were never asked for either.
const aliasRoutesHalfPair = "routes not read: the LiteLLM proxy pair is incomplete, a url or a key is missing (wt-model litellm set --url URL --api-key KEY); ROUTED shows ?"

// aliasRoutesUnasked is why the Aliases tab did not ask LiteLLM for its
// routes when cfg has no usable proxy pair: the load's own error when a pair
// is configured but could not be resolved (cfg.ProxyErr: an unparseable home
// config.toml, a dangling link, a loose or unreadable key file, each with its
// fix), else a half-set pair, else none set. Its one line never says no pair
// is set when one is (#811 review).
func aliasRoutesUnasked(cfg *config.Config) string {
	if cfg == nil {
		return aliasRoutesNoPair
	}
	if perr := cfg.ProxyErr(); perr != nil {
		return "routes not read: the LiteLLM proxy pair could not be read (" + oneLineText(perr.Error()) + "); ROUTED shows ?"
	}
	if cfg.LitellmBaseURL() != "" || cfg.LitellmAPIKey() != "" {
		return aliasRoutesHalfPair
	}
	return aliasRoutesNoPair
}

// routedAliases is, per alias id, whether LiteLLM's database has a row for
// it, read once through the proxy pair's model API; nil (and a warning when
// the read failed) when it could not be read. It reads ids, targets and
// orders only (AdminClient.RouteList), never a row's params.
func (h *host) routedAliases(ctx context.Context, cfg *config.Config) (map[string]bool, string) {
	admin := h.adminFor(cfg)
	if admin == nil {
		return nil, ""
	}
	ctx, cancel := context.WithTimeout(ctx, aliasListTimeout)
	defer cancel()
	listed, err := admin.RouteList(ctx)
	if err != nil {
		return nil, "routes not read from LiteLLM's database (" + oneLineText(err.Error()) + "); ROUTED shows ?"
	}
	out := map[string]bool{}
	for _, r := range listed {
		if r.Kind == "alias" {
			out[r.Name] = true
		}
	}
	return out, ""
}

// writeIndentedJSON writes doc as one document indented two spaces (J1).
func writeIndentedJSON(out io.Writer, doc any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(doc)
}

// oneLineText is s with every run of whitespace one space.
func oneLineText(s string) string { return strings.Join(strings.Fields(s), " ") }

func aliasSetCmd(h *host, rec servestate.Store) *cobra.Command {
	var specs, keepFirst []string
	var acceptSmaller, dryRun bool
	var contextWindow, orderOffset int
	var from string
	c := &cobra.Command{
		Use:   "set <alias/name> --target ID[:ORDER]... | --from <alias> | --context-window N",
		Short: "Create an alias, replace its whole target list (or copy another alias's), or set its window",
		Long: "Create the alias, or replace its whole target list with the --target flags\n" +
			"given (repeat the flag, one target each). ID is a registry model id\n" +
			"(`wt-model model list`); :ORDER is its LiteLLM order, 1 first tried (left\n" +
			"out: its position among the flags). A model id that itself ends in :<digits>\n" +
			"is read whole; a :<digits> suffix is split off as the order only when what\n" +
			"is left is a registered model id, else the value is refused as typed. An alias targets no alias and no native model. It may have\n" +
			"several local targets (a start starts each in turn), but no two of one\n" +
			"exclusive family such as mtplx, which runs one model at a time.\n\n" +
			"With --context-window and no --target, the alias must already exist: its\n" +
			"stored targets and their orders stay as they are and only the window\n" +
			"changes (an alias that does not exist, a redirect, and a call with neither\n" +
			"flag are refused, exit 1).\n\n" +
			"With --from <alias> in place of --target, the alias takes that alias's targets\n" +
			"(one that is a redirect gives the targets of the alias it redirects to): each\n" +
			"of its order groups is renumbered to consecutive orders starting at\n" +
			"--order-offset N plus 1 (a gap in its orders does not survive), after the\n" +
			"--keep-first ID[:ORDER] targets (repeat for several; an order left out is 1),\n" +
			"and a source target already kept is not added twice. Without --order-offset\n" +
			"the source starts after the highest kept order (at 1 with nothing kept), so\n" +
			"`--from alias/open-pro --keep-first claude-x` puts claude-x at 1 and the\n" +
			"source from 2. The alias's own window is kept (the source's context_window is\n" +
			"never copied; --context-window sets one as usual). An alias that exists is\n" +
			"edited under the registry lock with the source as it is then; one that does\n" +
			"not is created. The dry run also prints the change against the live list, and\n" +
			"a note names a Claude subscription model the new list drops.\n\n" +
			"The window the alias declares is its own --context-window when it has one,\n" +
			"else the smallest of its targets' windows (a target stating none reads the\n" +
			"262144 default, and the dry run marks such a window with a *). A set that\n" +
			"makes it smaller, or none where it was known, asks first (client sessions\n" +
			"already running keep the window they launched with); --accept-smaller-window\n" +
			"answers yes. A set without --context-window keeps the override the alias\n" +
			"already holds; one above what its targets can hold is written and a stderr\n" +
			"note says which target limits it, so a session may compact too late on it.\n" +
			"An older wt-model freezes an alias holding a key it does not know: install\n" +
			"this build on every machine that reads the registry (and restart\n" +
			"`wt-model serve`) before the first override is written.\n\n" +
			"The LiteLLM routes are synced once afterwards: the alias's database rows are\n" +
			"added before the old ones are deleted, so a re-point has no gap. When the\n" +
			"database cannot be reached the registry is still written, a warning says so,\n" +
			"and `wt-model litellm sync` adds the rows later.\n\n" +
			"Flags:\n" +
			"  --target ID[:ORDER]       one target; repeat for a group (left out with\n" +
			"                            --context-window: keep the stored targets)\n" +
			"  --from ALIAS              take this alias's targets (exclusive with --target)\n" +
			"  --order-offset N          with --from: the source's first group gets order\n" +
			"                            N+1 (a whole number from 0)\n" +
			"  --keep-first ID[:ORDER]   with --from: a target put before the source's;\n" +
			"                            repeat for several\n" +
			"  --context-window N        the alias's own window in tokens (a whole number\n" +
			"                            from 1); 0 removes the override; left out, the\n" +
			"                            alias keeps the one it has\n" +
			"  --accept-smaller-window   set it even when the window gets smaller\n" +
			"  --dry-run                 say what would happen and change nothing\n\n" +
			"Exit codes:\n" +
			"  0  done (also when the routes could not be written; a warning says so)\n" +
			"  1  a plain error: a bad target, source or window, a refused alias, a registry write\n" +
			"     that failed\n" +
			"  3  approval missing: the window gets smaller and there is no terminal to ask\n" +
			"     (or the answer was no); nothing was changed",
		Example: "  wt-model alias set alias/main --target openrouter/x --target ollama/y:2 --dry-run\n" +
			"  wt-model alias set alias/main --target openrouter/x --context-window 500000\n" +
			"  wt-model alias set alias/main --context-window 500000\n" +
			"  wt-model alias set alias/main --target openrouter/x --target ollama/y:2\n" +
			"  wt-model alias set alias/main --target openrouter/z --accept-smaller-window\n" +
			"  wt-model alias set alias/claude-opus --from alias/open-pro --keep-first claude-opus-5-5 --dry-run",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			var window *int
			if cmd.Flags().Changed("context-window") {
				window = &contextWindow
			}
			fromSet := cmd.Flags().Changed("from")
			switch {
			case fromSet && len(specs) > 0:
				cmd.SilenceUsage = false
				return errors.New("--from and --target cannot be used together: pass one")
			case !fromSet && (cmd.Flags().Changed("order-offset") || len(keepFirst) > 0):
				cmd.SilenceUsage = false
				return errors.New("--order-offset and --keep-first need --from <alias>")
			case fromSet:
				var offset *int
				if cmd.Flags().Changed("order-offset") {
					offset = &orderOffset
				}
				return h.runAliasSetFrom(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), rec, args[0], from, offset, keepFirst, window, acceptSmaller, dryRun)
			}
			if len(specs) == 0 && window == nil {
				cmd.SilenceUsage = false
				return errors.New("nothing to set: pass at least one --target ID[:ORDER], or --context-window N for an alias that exists")
			}
			return h.runAliasSet(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), rec, args[0], specs, window, acceptSmaller, dryRun)
		},
	}
	c.Flags().StringArrayVar(&specs, "target", nil, "one target, a registry model id with an optional :ORDER; repeat for a group")
	c.Flags().StringVar(&from, "from", "", "take another alias's targets (exclusive with --target)")
	c.Flags().IntVar(&orderOffset, "order-offset", 0, "with --from: the source's first group gets order N+1")
	c.Flags().StringArrayVar(&keepFirst, "keep-first", nil, "with --from: a target ID[:ORDER] put before the source's; repeat for several")
	c.Flags().IntVar(&contextWindow, "context-window", 0, "the alias's own context window in tokens; 0 removes the override")
	c.Flags().BoolVar(&acceptSmaller, "accept-smaller-window", false, "set it even when the alias's window gets smaller")
	c.Flags().BoolVar(&dryRun, "dry-run", false, "say what would happen and change nothing")
	return c
}

// runAliasSet is `wt-model alias set`. window is the --context-window value,
// nil when the flag was not given (the alias keeps its override).
func (h *host) runAliasSet(ctx context.Context, out, errOut io.Writer, rec servestate.Store, id string, specs []string, window *int, acceptSmaller, dryRun bool) error {
	cfg, loadErr := h.hostConfig()
	if loadErr != nil {
		return config.ConfigError(loadErr)
	}
	var err error
	req := modeladmin.AliasRequest{ID: strings.TrimSpace(id), ContextWindow: window}
	if len(specs) == 0 {
		// A window-only set: the alias must exist and keeps its targets.
		req.KeepTargets = true
		if req, err = modeladmin.KeepStoredTargets(cfg, req); err != nil {
			return err
		}
	} else if req.Targets, err = modeladmin.ParseAliasTargets(cfg, specs); err != nil {
		return err
	}
	if err := modeladmin.CheckAlias(cfg, req); err != nil {
		return err
	}
	// The shrink guard (decision 7) reads the same cfg the check did; the
	// write checks the request again against the file under its lock. The rule
	// itself is modeladmin.AliasWindowChange's, shared with the Aliases tab.
	wc := modeladmin.AliasWindowChange(cfg, req)
	oldW, newW, shrinks := wc.Old, wc.New, wc.Shrinks
	if dryRun {
		// The write's own apply over a detached copy of the registry, so the
		// dry run refuses what the real run refuses (an alias malformed
		// outside the targets, which the rewrite keeps), in the same words,
		// and says `no change` where the real run would, with no note.
		plain := req
		plain.Guard = nil
		changed, err := modeladmin.PlanAliasesAs([]modeladmin.AliasRequest{plain}, "set")
		if err != nil {
			return err
		}
		if len(changed) == 0 {
			fmt.Fprintf(out, "no change: %s\n", req.ID)
			fmt.Fprintln(out, "dry run: nothing was changed")
			return nil
		}
		printOverrideNotes(errOut, cfg, req)
		return h.printAliasDryRun(out, wc)
	}
	if err := h.askShrink(ctx, errOut, rec, req.ID, wc, acceptSmaller); err != nil {
		return err
	}
	req.Guard = modeladmin.ShrinkGuard(req, acceptSmaller, shrinks, oldW, newW)
	changed, err := modeladmin.SetAlias(req)
	if err != nil {
		return err
	}
	if !changed {
		fmt.Fprintf(out, "no change: %s\n", req.ID)
		return nil
	}
	fmt.Fprintf(out, "set alias: %s\n", req.ID)
	printOverrideNotes(errOut, cfg, req)
	return h.syncAndWarn(out, errOut, nil)
}

// printOverrideNotes says, for each request that leaves its alias with a
// window above what its targets can hold (modeladmin.AliasOverrideNote), one
// `wt-model: note:` line on errOut (style guide N1, M4): the write went
// through, so it is advice and never a failure. cfg is the registry as the
// command read it before the write.
func printOverrideNotes(errOut io.Writer, cfg *config.Config, reqs ...modeladmin.AliasRequest) {
	for _, r := range reqs {
		if note := modeladmin.AliasOverrideNote(cfg, r); note != "" {
			fmt.Fprintf(errOut, "wt-model: note: %s\n", cli.VisibleID(note))
		}
	}
}

func aliasApplyCmd(h *host, rec servestate.Store) *cobra.Command {
	var acceptSmaller, dryRun bool
	c := &cobra.Command{
		Use:   "apply <file>",
		Short: "Create or replace several aliases from one file, in one registry write",
		Long: "Create every alias the file holds, or replace its whole target list: `alias\n" +
			"set` for many aliases at once. The file holds [[aliases]] tables exactly as\n" +
			"registry.toml does (id = \"alias/<name>\", targets = [{ model = \"ID\", order = N }],\n" +
			"an optional context_window, the alias's own window in tokens, and an optional\n" +
			"notes, which is ignored) and nothing else: any other key or table is refused.\n" +
			"An order left out is the target's position in its list\n" +
			"(docs/contracts/alias-apply.sample.toml is a sample). An alias without a\n" +
			"context_window keeps the one the registry holds: apply never removes it\n" +
			"(`alias set <alias> --context-window 0` does). It never removes aliases absent from\n" +
			"the file and creates no models: register the targets first.\n\n" +
			"Every alias is checked as `alias set` checks it before anything is asked or\n" +
			"written, and one that fails (a target that names no model, a redirect id, an\n" +
			"id given twice) refuses the whole file. An alias whose targets already mean\n" +
			"the same (the same models at the same orders and the same context_window, if\n" +
			"the file gives one) is `no change` and is not rewritten. The rest are\n" +
			"written in one registry write, and the LiteLLM routes are synced once\n" +
			"afterwards; when the database cannot be reached the registry is still\n" +
			"written, a warning says so, and `wt-model litellm sync` adds the rows\n" +
			"later.\n\n" +
			"When any alias's window would get smaller, or none where it was known, one\n" +
			"question names each of them (client sessions already running keep the window\n" +
			"they launched with); --accept-smaller-window answers yes. An alias left with a\n" +
			"window above what its targets can hold gets one stderr note naming the\n" +
			"limiting target, as `alias set` prints.\n\n" +
			"Flags:\n" +
			"  --accept-smaller-window   apply it even when a window gets smaller\n" +
			"  --dry-run                 say what would happen and change nothing\n\n" +
			"Exit codes:\n" +
			"  0  done (also when the routes could not be written; a warning says so)\n" +
			"  1  a plain error: a file that cannot be read or is refused, a registry write\n" +
			"     that failed\n" +
			"  3  approval missing: a window gets smaller and there is no terminal to ask\n" +
			"     (or the answer was no); nothing was changed",
		Example: "  wt-model alias apply aliases.toml --dry-run\n" +
			"  wt-model alias apply aliases.toml\n" +
			"  wt-model alias apply aliases.toml --accept-smaller-window",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return h.runAliasApply(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), rec, args[0], acceptSmaller, dryRun)
		},
	}
	c.Flags().BoolVar(&acceptSmaller, "accept-smaller-window", false, "apply it even when an alias's window gets smaller")
	c.Flags().BoolVar(&dryRun, "dry-run", false, "say what would happen and change nothing")
	return c
}

// parseAliasFile reads an `alias apply` file: [[aliases]] tables only, each
// judged by the registry's own reader (config.Alias.UnmarshalTOML), so apply
// and `alias set` refuse the same shapes. notes is accepted and dropped; an
// order the file leaves out stays 0 (written without an order key, read as
// the position). It refuses invalid TOML, any top-level key but aliases, an
// entry that is not a table, a malformed alias, a redirect_to (apply sets
// targets; `alias rename` makes a redirect), an id given twice and a file with
// no alias. A context_window the reader accepts (a positive whole number)
// reaches the request; an entry without the key leaves it nil, so apply keeps
// the stored override (it never removes one). Its errors do not name the file;
// the caller adds it.
func parseAliasFile(data []byte) ([]modeladmin.AliasRequest, error) {
	doc, err := tomlw.Decode(data)
	if err != nil {
		return nil, fmt.Errorf("not valid TOML: %w", err)
	}
	for _, k := range doc.Keys() {
		if k != "aliases" {
			return nil, fmt.Errorf("unknown top-level key %q (an alias file holds [[aliases]] tables only)", k)
		}
	}
	errEmpty := errors.New("no [[aliases]] table, so there is nothing to apply")
	raw, ok := doc.Get("aliases")
	if !ok {
		return nil, errEmpty
	}
	entries, ok := raw.([]any)
	if !ok {
		return nil, errors.New("aliases is not an array of tables (write [[aliases]] tables)")
	}
	if len(entries) == 0 {
		return nil, errEmpty
	}
	var reqs []modeladmin.AliasRequest
	where := map[string]int{}
	for i, e := range entries {
		row, ok := e.(*tomlw.Table)
		if !ok {
			return nil, fmt.Errorf("aliases[%d] is not a table", i)
		}
		plain, _ := plainTOML(row).(map[string]any)
		var a config.Alias
		_ = a.UnmarshalTOML(plain)
		// The flag and the Aliases tab read 0 as "remove the override", so a
		// file will try it: say that apply never removes one. The reader
		// reports only the first fault of an entry, so the remedy is added
		// whichever fault that is.
		const zeroRemedy = "apply never removes one: `alias set <alias> --context-window 0` does"
		zero := plain["context_window"] == int64(0)
		switch {
		case a.Malformed != "" && zero && strings.Contains(a.Malformed, "context_window must be a positive"):
			return nil, fmt.Errorf("aliases[%d]: alias %q: %s; %s", i, a.ID, a.Malformed, zeroRemedy)
		case a.Malformed != "" && zero && a.RedirectTo == "":
			return nil, fmt.Errorf("aliases[%d]: alias %q: %s; and its context_window = 0 is refused too: %s", i, a.ID, a.Malformed, zeroRemedy)
		case a.Malformed != "":
			return nil, fmt.Errorf("aliases[%d]: alias %q: %s", i, a.ID, a.Malformed)
		case a.RedirectTo != "":
			return nil, fmt.Errorf("aliases[%d]: alias %q: redirect_to is not accepted here: apply sets targets (`wt-model alias rename` makes a redirect)", i, a.ID)
		}
		if j, dup := where[a.ID]; dup {
			return nil, fmt.Errorf("alias %q is listed more than once (aliases[%d] and aliases[%d])", a.ID, j, i)
		}
		where[a.ID] = i
		// The reader fills an omitted order with the position; the request
		// keeps it omitted, as `alias set --target ID` does.
		rows, _ := plain["targets"].([]any)
		targets := slices.Clone(a.Targets)
		for k := range targets {
			if k < len(rows) {
				if t, isMap := rows[k].(map[string]any); isMap {
					if _, has := t["order"]; !has {
						targets[k].Order = 0
					}
				}
			}
		}
		req := modeladmin.AliasRequest{ID: a.ID, Targets: targets}
		if a.ContextWindow > 0 {
			w := a.ContextWindow
			req.ContextWindow = &w
		}
		reqs = append(reqs, req)
	}
	return reqs, nil
}

// plainTOML is a tomlw document value as BurntSushi's decoder hands it to an
// UnmarshalTOML method: a table a map[string]any, an array a []any.
func plainTOML(v any) any {
	switch x := v.(type) {
	case *tomlw.Table:
		m := make(map[string]any, x.Len())
		for _, k := range x.Keys() {
			val, _ := x.Get(k)
			m[k] = plainTOML(val)
		}
		return m
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = plainTOML(e)
		}
		return out
	}
	return v
}

// aliasApplyItem is one alias of an `alias apply` file with its window change.
type aliasApplyItem struct {
	req modeladmin.AliasRequest
	wc  modeladmin.WindowChange
}

// runAliasApply is `wt-model alias apply`: `alias set` for every alias of a
// file, all or nothing. Every alias is checked before anything is asked; a
// dry run runs the write's apply over a copy of the registry
// (modeladmin.PlanAliases), so it refuses what the write refuses, and prints
// each changed alias's `alias set --dry-run` block (or `no change:`) and one
// `dry run: nothing was changed` footer for the whole file;
// a real run asks one question for every shrinking window, writes the
// changed aliases in one registry write (modeladmin.SetAliases, each with
// its shrink re-check) and runs one route sync, only when something changed.
func (h *host) runAliasApply(ctx context.Context, out, errOut io.Writer, rec servestate.Store, path string, acceptSmaller, dryRun bool) error {
	data, err := os.ReadFile(path)
	if err != nil {
		// The path leads, as in every other refusal; the PathError's own copy
		// of it would say it twice.
		why := err
		var pe *fs.PathError
		if errors.As(err, &pe) {
			why = pe.Err
		}
		return fmt.Errorf("%s: cannot read the alias file: %w; nothing was changed", path, why)
	}
	reqs, err := parseAliasFile(data)
	if err != nil {
		return fmt.Errorf("%s: %w; nothing was changed", path, err)
	}
	cfg, loadErr := h.hostConfig()
	if loadErr != nil {
		return config.ConfigError(loadErr)
	}
	// Every alias is checked first, so a dry run refuses what the real run
	// refuses (a stale or redirect alias is never "no change"), and a bad
	// alias anywhere in the file refuses it before anything is asked.
	for _, r := range reqs {
		if err := modeladmin.CheckAlias(cfg, r); err != nil {
			return fmt.Errorf("%s: %w; nothing was changed", path, err)
		}
	}
	items := make([]aliasApplyItem, 0, len(reqs))
	var shrinking []aliasApplyItem
	for _, r := range reqs {
		it := aliasApplyItem{req: r, wc: modeladmin.AliasWindowChange(cfg, r)}
		items = append(items, it)
		if it.wc.Shrinks {
			shrinking = append(shrinking, it)
		}
	}
	if dryRun {
		// The write's own apply over a detached copy of the registry: the
		// same ids change and the same refusals (an alias apply cannot
		// repair) come back in the same words.
		changed, err := modeladmin.PlanAliases(reqs)
		if err != nil {
			return aliasApplyError(path, err)
		}
		for _, it := range items {
			if !slices.Contains(changed, it.req.ID) {
				fmt.Fprintf(out, "no change: %s\n", it.req.ID)
				continue
			}
			h.printAliasDryRunBlock(out, it.wc)
			// The note the real run prints, so the advice arrives before the write.
			printOverrideNotes(errOut, cfg, it.req)
		}
		fmt.Fprintln(out, "dry run: nothing was changed")
		return nil
	}
	if len(shrinking) > 0 && !acceptSmaller {
		sessions := h.clientSessions(ctx, errOut, rec, nil)()
		sentences := make([]string, 0, len(shrinking))
		for _, it := range shrinking {
			count := -1
			if sessions != nil {
				count = sessions[it.req.ID]
			}
			sentences = append(sentences, it.wc.ShrinkSentence(it.req.ID, count))
		}
		question := "Applying " + path + " makes " + strconv.Itoa(len(shrinking)) + " alias window(s) smaller:\n  " +
			strings.Join(sentences, "\n  ") + "\nApply it anyway?"
		ok, err := h.confirmRemove(question)
		if errors.Is(err, cli.ErrNoTerminal) {
			for _, s := range sentences {
				fmt.Fprintf(errOut, "wt-model: note: %s\n", s)
			}
		}
		if err != nil {
			return cli.NoTerminalRefusal(err, "--accept-smaller-window", "nothing was changed")
		}
		if !ok {
			return cli.Declined("nothing was changed")
		}
	}
	writes := make([]modeladmin.AliasRequest, 0, len(items))
	for _, it := range items {
		r := it.req
		r.Guard = modeladmin.ShrinkGuard(r, acceptSmaller, it.wc.Shrinks, it.wc.Old, it.wc.New)
		writes = append(writes, r)
	}
	changed, err := modeladmin.SetAliases(writes)
	if err != nil {
		return aliasApplyError(path, err)
	}
	for _, r := range reqs {
		if slices.Contains(changed, r.ID) {
			fmt.Fprintf(out, "set alias: %s\n", r.ID)
		} else {
			fmt.Fprintf(out, "no change: %s\n", r.ID)
		}
	}
	if len(changed) == 0 {
		return nil
	}
	for _, r := range reqs {
		if slices.Contains(changed, r.ID) {
			printOverrideNotes(errOut, cfg, r)
		}
	}
	return h.syncAndWarn(out, errOut, nil)
}

// aliasApplyError is a refusal of the registry write (or of its dry-run
// plan) as `apply` words it: the file first, then the reason, ending in
// `; nothing was changed`, which the write is all or nothing about; a reason
// whose own text already says so (the shrink re-check, an alias apply cannot
// repair) does not get it twice.
func aliasApplyError(path string, err error) error {
	if strings.Contains(err.Error(), "nothing was changed") {
		return fmt.Errorf("%s: %w", path, err)
	}
	return fmt.Errorf("%s: %w; nothing was changed", path, err)
}

// printAliasDryRun is `alias set --dry-run`: the targets, the window change
// and each database row the write's sync would plan for the alias, as id,
// target, order and h8 — never its params (a cloud target's row holds its
// resolved key). A local target is live only while it runs (the inventory
// probe says), so a stopped one plans no row and says so; a Claude
// subscription target is live only while the write's subscription check is
// clean, and is skipped with the check's own reason otherwise.
func (h *host) printAliasDryRun(out io.Writer, wc modeladmin.WindowChange) error {
	h.printAliasDryRunBlock(out, wc)
	fmt.Fprintln(out, "dry run: nothing was changed")
	return nil
}

// printAliasDryRunBlock is printAliasDryRun without its footer, so `alias
// apply --dry-run` can print one block per changed alias and one footer for
// the whole file.
//
// Each window is marked with a * when it rests on the default, as the list's
// CONTEXT column marks it.
func (h *host) printAliasDryRunBlock(out io.Writer, wc modeladmin.WindowChange) {
	cfg, a := wc.After, wc.Alias
	fmt.Fprintf(out, "would set alias: %s\n", cli.VisibleID(a.ID))
	for _, t := range cfg.AliasTargets(a) {
		fmt.Fprintf(out, "  target %s order %d\n", cli.VisibleID(t.Model), t.Order)
	}
	old := "-"
	if wc.Had {
		old = modeladmin.WindowMarked(wc.Old, wc.OldSource)
	}
	line := fmt.Sprintf("context: %s -> %s", old, modeladmin.WindowMarked(wc.New, wc.NewSource))
	if wc.Shrinks {
		line += " (smaller: the real run asks, or needs --accept-smaller-window)"
	}
	fmt.Fprintln(out, line)
	h.printAliasRows(out, cfg, a)
}

// printAliasRows is the rows half of a dry run: each database row the
// write's sync would plan for alias a over cfg, or why there are none.
func (h *host) printAliasRows(out io.Writer, cfg *config.Config, a config.Alias) {
	admin := h.adminFor(cfg)
	if admin == nil {
		// The real run writes no row without the pair (decision 4), and an
		// h8 under no key would match no row the proxy ever holds.
		fmt.Fprintln(out, "no proxy pair: no rows would be written")
		return
	}
	// The rows come from the planner the real write uses (PlanSync), so the
	// liveness and the Claude subscription check are the write's own: a local
	// target is live while it runs, a subscription target while its check is
	// clean (#703).
	desired, o, _ := litellm.SyncInputs(cfg, h.probeInventory)
	o.Admin = admin
	rows, skips, err := litellm.PreviewAlias(cfg, desired, o, a)
	if err != nil {
		fmt.Fprintf(out, "cannot preview the rows: %s\n", oneLineText(err.Error()))
		return
	}
	name := strings.TrimPrefix(a.ID, config.AliasIDPrefix)
	for _, m := range rows {
		target, _ := m.Info[litellm.AliasTargetKey].(string)
		h8, _, _ := strings.Cut(strings.TrimPrefix(m.ID, litellm.DBAliasIDPrefix+name+"/"), "/")
		fmt.Fprintf(out, "  row %s target %s order %v h8 %s\n", m.ID, target, m.Params["order"], h8)
	}
	for _, s := range skips {
		fmt.Fprintf(out, "  no row for %s: %s\n", s.Target, oneLineText(s.Reason))
	}
}

func aliasRmCmd(h *host, rec servestate.Store) *cobra.Command {
	var yes, forceInUse, finished bool
	c := &cobra.Command{
		Use:   "rm <alias/name>... | --finished",
		Short: "Remove aliases from the registry and their LiteLLM routes",
		Long: "Remove one or more aliases from the registry; the route sync that follows\n" +
			"deletes their LiteLLM database rows. The models they target are not touched.\n" +
			"When LiteLLM's database cannot be reached (no proxy pair, store_model_in_db\n" +
			"off, the proxy down), the registry is still written and one warning says\n" +
			"`alias routes unavailable (<reason>); registry written, LiteLLM not updated;\n" +
			"run 'wt-model litellm sync' when the proxy answers`: the alias's rows keep\n" +
			"routing until that sync deletes them.\n\n" +
			"It asks for confirmation on the terminal; --yes skips it. An alias that client\n" +
			"sessions of the running model server use is removed only with --force-in-use\n" +
			"as well: those sessions lose their route. When one id is not an alias,\n" +
			"nothing is removed. An alias that a redirect (`alias rename`) points at is\n" +
			"removed only after the redirect is, or in the same command.\n\n" +
			"--finished takes no ids: it removes every redirect that `alias rename` left\n" +
			"and no client session uses any more, and says which it kept. With the running\n" +
			"server's sessions unreadable it refuses (exit 3) unless --force-in-use, which\n" +
			"also removes the redirects in use.\n\n" +
			"Flags:\n" +
			"  --finished       remove every redirect no client session uses\n" +
			"  --yes            do not ask for confirmation\n" +
			"  --force-in-use   also remove an alias client sessions use\n\n" +
			"Exit codes:\n" +
			"  0  removed\n" +
			"  1  a plain error: an id that is not an alias, a registry write that failed\n" +
			"  3  approval missing: no --yes and no terminal, the answer was no, or an\n" +
			"     alias in use without --force-in-use; nothing was removed",
		Example:      "  wt-model alias rm alias/old\n  wt-model alias rm alias/old --yes\n  wt-model alias rm --finished",
		Args:         cobra.ArbitraryArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			switch {
			case finished && len(args) > 0:
				cmd.SilenceUsage = false
				return errors.New("--finished takes no alias ids: it removes every redirect no client session uses")
			case !finished && len(args) == 0:
				cmd.SilenceUsage = false
				return errors.New("nothing to remove: pass an alias id, or --finished")
			}
			return h.runAliasRm(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), rec, args, yes, forceInUse, finished)
		},
	}
	c.Flags().BoolVar(&finished, "finished", false, "remove every redirect left by `alias rename` that no client session uses")
	c.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation")
	c.Flags().BoolVar(&forceInUse, "force-in-use", false, "also remove an alias that client sessions of the running model server use")
	return c
}

// runAliasRm is `wt-model alias rm`.
func (h *host) runAliasRm(ctx context.Context, out, errOut io.Writer, rec servestate.Store, ids []string, yes, forceInUse, finished bool) error {
	ids = uniqueInOrder(ids)
	cfg, loadErr := h.hostConfig()
	if finished {
		return h.runAliasRmFinished(ctx, out, errOut, rec, cfg, loadErr, yes, forceInUse)
	}
	if loadErr == nil {
		// Refused before the question, as model rm does; without a loaded
		// config the write is what finds out.
		for _, id := range ids {
			if _, ok := cfg.AliasByID(id); !ok {
				return fmt.Errorf("%w: %q (`wt-model alias list` shows every alias)", config.ErrAliasNotFound, id)
			}
		}
	}
	if !forceInUse {
		var unread error
		sessions := h.clientSessions(ctx, errOut, rec, &unread)()
		if unread != nil {
			// A running server whose sessions are unknown: any alias may
			// be in use, so the in-use approval is needed.
			return exitcode.New(cli.ExitApprovalMissing,
				errors.New("approval missing: pass --force-in-use (the running model server's client sessions could not be read, so an alias may be in use); nothing was removed"), false)
		}
		for _, id := range ids {
			if n := sessions[id]; n > 0 {
				return exitcode.New(cli.ExitApprovalMissing,
					fmt.Errorf("approval missing: pass --force-in-use (%s is used by %d client session(s)); nothing was removed", id, n), false)
			}
		}
	}
	if !yes {
		ok, err := h.confirmRemove(fmt.Sprintf("Remove %d alias(es) from the registry (%s)? Their LiteLLM routes go with them.", len(ids), strings.Join(ids, ", ")))
		if err != nil {
			return cli.NoTerminalRefusal(err, "--yes", "nothing was removed")
		}
		if !ok {
			return cli.Declined("nothing was removed")
		}
	}
	return h.removeAliasesAndSync(out, errOut, ids)
}

// removeAliasesAndSync is the write half of `alias rm`: one registry write,
// a line per alias, then the sync that deletes their rows.
func (h *host) removeAliasesAndSync(out, errOut io.Writer, ids []string) error {
	removed, err := modeladmin.RemoveAliases(ids)
	if err != nil {
		return err
	}
	for _, id := range removed {
		fmt.Fprintf(out, "removed alias: %s\n", id)
	}
	// The sync that deletes the removed aliases' rows; when its database
	// half cannot run it says so with decision 4's line and the repair.
	return litellm.SyncAndWarn(out, errOut, nil, h.syncRoutesAfterAliasRemoval)
}

// runAliasRmFinished is `wt-model alias rm --finished` (#687): the sweep of
// the redirects `alias rename` left. It reads the running server's sessions
// as `alias rm` does and refuses the same way when they cannot be read
// (exit 3, --force-in-use); a redirect a session still uses is kept and
// named, unless --force-in-use removes it too. The removal, the question
// and the route sync are `alias rm`'s own.
func (h *host) runAliasRmFinished(ctx context.Context, out, errOut io.Writer, rec servestate.Store, cfg *config.Config, loadErr error, yes, forceInUse bool) error {
	if loadErr != nil {
		return config.ConfigError(loadErr)
	}
	var unread error
	sessions := h.clientSessions(ctx, errOut, rec, &unread)()
	if unread != nil && !forceInUse {
		return exitcode.New(cli.ExitApprovalMissing,
			errors.New("approval missing: pass --force-in-use (the running model server's client sessions could not be read, so a redirect may be in use); nothing was removed"), false)
	}
	if forceInUse {
		sessions = nil
	}
	ids, inUse := modeladmin.FinishedRedirects(cfg, sessions)
	for _, a := range cfg.Aliases {
		if n, kept := inUse[a.ID]; kept {
			fmt.Fprintf(out, "kept redirect: %s (used by %d client session(s))\n", cli.VisibleID(a.ID), n)
			delete(inUse, a.ID)
		}
	}
	if len(ids) == 0 {
		fmt.Fprintln(out, "no finished redirects")
		return nil
	}
	if !yes {
		ok, err := h.confirmRemove(fmt.Sprintf("Remove %d finished redirect(s) from the registry (%s)? Their LiteLLM routes go with them.", len(ids), strings.Join(ids, ", ")))
		if err != nil {
			return cli.NoTerminalRefusal(err, "--yes", "nothing was removed")
		}
		if !ok {
			return cli.Declined("nothing was removed")
		}
	}
	return h.removeAliasesAndSync(out, errOut, ids)
}

func aliasRenameCmd(h *host) *cobra.Command {
	var dryRun bool
	c := &cobra.Command{
		Use:   "rename <alias/old> <alias/new>",
		Short: "Give an alias a new id and keep the old id working as a redirect",
		Long: "Create alias/new with alias/old's current targets and turn alias/old into a\n" +
			"redirect to it (`redirect_to` in registry.toml), in one registry write. A\n" +
			"redirect has no targets of its own: it routes to whatever alias/new targets, so\n" +
			"a later `alias set alias/new` moves both ids. Both ids keep LiteLLM rows from\n" +
			"the same targets through the one route sync that follows, so running client\n" +
			"sessions and profiles still naming alias/old keep working with no gap and no\n" +
			"proxy restart. A rename never changes the window.\n\n" +
			"Refused: an old id that is not an alias or is itself a redirect, an old id\n" +
			"another redirect points at (run `alias rm --finished` first), and a new id\n" +
			"that exists.\n\n" +
			"The output ends with the command that moves the slot profiles still naming\n" +
			"alias/old, `wt-model profile slots repoint alias/old alias/new`: a rename does\n" +
			"not edit the wt-model home's slot-profiles.toml (the one copy every session\n" +
			"reads), so repointing is explicit. When no session uses alias/old any more,\n" +
			"`wt-model alias rm --finished` removes it.\n\n" +
			"Flags:\n" +
			"  --dry-run   say what would happen and change nothing\n\n" +
			"Exit codes:\n" +
			"  0  done (also when the routes could not be written; a warning says so)\n" +
			"  1  a plain error: a refused rename, a registry write that failed",
		Example:      "  wt-model alias rename alias/sonnet-main alias/main --dry-run\n  wt-model alias rename alias/sonnet-main alias/main",
		Args:         cobra.ExactArgs(2),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return h.runAliasRename(cmd.OutOrStdout(), cmd.ErrOrStderr(), strings.TrimSpace(args[0]), strings.TrimSpace(args[1]), dryRun)
		},
	}
	c.Flags().BoolVar(&dryRun, "dry-run", false, "say what would happen and change nothing")
	return c
}

// repointLine is the last line of `alias rename`: the command that moves the
// slot profiles in the wt-model home onto the new id.
func repointLine(old, nw string) string {
	return fmt.Sprintf("next, move the slot profiles that use it: wt-model profile slots repoint %s %s", old, nw)
}

// runAliasRename is `wt-model alias rename`. A rename never changes the
// window (the new alias has the old one's targets), so it asks nothing: there
// is no --accept-smaller-window to pass.
func (h *host) runAliasRename(out, errOut io.Writer, old, nw string, dryRun bool) error {
	cfg, loadErr := h.hostConfig()
	if loadErr != nil {
		return config.ConfigError(loadErr)
	}
	req := modeladmin.RenameRequest{Old: old, New: nw}
	after, alias, err := modeladmin.CheckRename(cfg, req)
	if err != nil {
		return err
	}
	if dryRun {
		fmt.Fprintf(out, "would rename alias: %s -> %s\n", old, nw)
		fmt.Fprintf(out, "  %s keeps routing as a redirect to %s\n", old, nw)
		for _, t := range after.AliasTargets(alias) {
			fmt.Fprintf(out, "  target %s order %d\n", t.Model, t.Order)
		}
		h.printAliasRows(out, after, alias)
		fmt.Fprintln(out, "dry run: nothing was changed")
		fmt.Fprintln(out, repointLine(old, nw))
		return nil
	}
	if err := modeladmin.RenameAlias(req); err != nil {
		return err
	}
	fmt.Fprintf(out, "renamed alias: %s -> %s\n", old, nw)
	fmt.Fprintf(out, "%s stays as a redirect to %s until `wt-model alias rm --finished`\n", old, nw)
	err = h.syncAndWarn(out, errOut, nil)
	fmt.Fprintln(out, repointLine(old, nw))
	return err
}
