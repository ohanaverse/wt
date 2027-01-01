// wt-model alias target add|rm|mv and alias set --from (#806): one target of
// an alias edited without restating the rest, and an alias given another
// alias's list. Each is an AliasRequest.Edit (internal/modeladmin) that the
// writer applies to the targets it finds under the registry lock, the same
// edits the Aliases tab's targets screen and sync write, with `alias set`'s
// contract: a dry run first, the shrink question (--accept-smaller-window) and
// its in-lock re-check, one registry write and one route sync.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/ohanaverse/wt/internal/cli"
	"github.com/ohanaverse/wt/internal/config"
	"github.com/ohanaverse/wt/internal/modeladmin"
	"github.com/ohanaverse/wt/internal/servestate"
	"github.com/spf13/cobra"
)

// aliasEditFlagsHelp and aliasEditExitHelp are the flag and exit-code text
// the three target verbs share.
const (
	aliasEditFlagsHelp = "Flags:\n" +
		"  --accept-smaller-window   change it even when the window gets smaller\n" +
		"  --dry-run                 say what would happen and change nothing\n\n"
	aliasEditExitHelp = "Exit codes:\n" +
		"  0  done, or no change (also when the routes could not be written; a\n" +
		"     warning says so)\n" +
		"  1  a plain error: an alias that does not exist or is a redirect, a target\n" +
		"     the alias does not hold (or already holds), a bad order, a registry\n" +
		"     write that failed\n" +
		"  3  approval missing: the window gets smaller and there is no terminal to ask\n" +
		"     (or the answer was no); nothing was changed"
	aliasEditCommonHelp = "The alias is read again under the registry lock and the edit applied to the\n" +
		"targets it holds then, so a change made since is kept. The window rule and the\n" +
		"route sync are `alias set`'s: a change that makes the alias's window smaller,\n" +
		"or none where it was known, asks first (--accept-smaller-window answers yes),\n" +
		"and the LiteLLM routes are synced once afterwards. An edit the alias already\n" +
		"holds is `no change` and writes nothing. The dry run prints the resulting\n" +
		"targets, the window, the database rows the write would plan and the change\n" +
		"against the live list.\n\n"
)

func aliasTargetCmd(h *host, rec servestate.Store) *cobra.Command {
	c := &cobra.Command{
		Use:   "target",
		Short: "Add, remove or move one target of an alias without restating the rest",
		Long: "Edit one alias's targets one at a time: add a model, remove models, or move a\n" +
			"model to another order (fall-back group). `wt-model alias show` lists the\n" +
			"targets with their tiers, prices and windows; `wt-model alias set` replaces\n" +
			"the whole list.",
	}
	c.AddCommand(aliasTargetAddCmd(h, rec), aliasTargetRmCmd(h, rec), aliasTargetMvCmd(h, rec))
	return c
}

// aliasEditFlags adds the two flags every target verb takes.
func aliasEditFlags(c *cobra.Command, acceptSmaller, dryRun *bool) {
	c.Flags().BoolVar(acceptSmaller, "accept-smaller-window", false, "change it even when the alias's window gets smaller")
	c.Flags().BoolVar(dryRun, "dry-run", false, "say what would happen and change nothing")
}

func aliasTargetAddCmd(h *host, rec servestate.Store) *cobra.Command {
	var acceptSmaller, dryRun bool
	c := &cobra.Command{
		Use:   "add <alias/name> <ID[:ORDER]>",
		Short: "Add one target to an alias",
		Long: "Add the registry model ID to the alias at ORDER (1 first tried; targets with\n" +
			"equal order share the requests). Left out, the order is the highest the alias\n" +
			"holds, so the model joins its last group. ID[:ORDER] is read as `alias set\n" +
			"--target` reads it: a model id that itself ends in :<digits> is read whole.\n\n" +
			aliasEditCommonHelp + aliasEditFlagsHelp + aliasEditExitHelp,
		Example:      "  wt-model alias target add alias/main openrouter/x:2 --dry-run\n  wt-model alias target add alias/main openrouter/x",
		Args:         cobra.ExactArgs(2),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return h.runAliasTarget(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), rec, args[0], modeladmin.AddTarget(args[1]), acceptSmaller, dryRun)
		},
	}
	aliasEditFlags(c, &acceptSmaller, &dryRun)
	return c
}

func aliasTargetRmCmd(h *host, rec servestate.Store) *cobra.Command {
	var acceptSmaller, dryRun bool
	c := &cobra.Command{
		Use:   "rm <alias/name> <ID>...",
		Short: "Remove one or more targets from an alias",
		Long: "Remove each named model from the alias, in one registry write; the other\n" +
			"targets keep their orders. An id the alias does not hold refuses the whole\n" +
			"command, and so does removing every target (`wt-model alias rm` removes an\n" +
			"alias). The models themselves are not touched.\n\n" +
			aliasEditCommonHelp + aliasEditFlagsHelp + aliasEditExitHelp,
		Example:      "  wt-model alias target rm alias/main openrouter/x openrouter/y --dry-run\n  wt-model alias target rm alias/main openrouter/x",
		Args:         cobra.MinimumNArgs(2),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			var ids []string
			for _, id := range args[1:] {
				ids = append(ids, strings.TrimSpace(id))
			}
			var edits []modeladmin.AliasEdit
			for _, id := range uniqueInOrder(ids) {
				edits = append(edits, modeladmin.RemoveTarget(id))
			}
			return h.runAliasTarget(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), rec, args[0], modeladmin.ChainEdits(edits...), acceptSmaller, dryRun)
		},
	}
	aliasEditFlags(c, &acceptSmaller, &dryRun)
	return c
}

func aliasTargetMvCmd(h *host, rec servestate.Store) *cobra.Command {
	var acceptSmaller, dryRun bool
	c := &cobra.Command{
		Use:   "mv <alias/name> <ID> <ORDER>",
		Short: "Move one target of an alias to another order",
		Long: "Give the alias's target ID the order ORDER (a whole number from 1): a group\n" +
			"that exists (the targets share the requests) or a new one; gaps between\n" +
			"orders are allowed.\n\n" +
			aliasEditCommonHelp + aliasEditFlagsHelp + aliasEditExitHelp,
		Example:      "  wt-model alias target mv alias/main openrouter/x 1 --dry-run\n  wt-model alias target mv alias/main openrouter/x 3",
		Args:         cobra.ExactArgs(3),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			n, err := strconv.Atoi(strings.TrimSpace(args[2]))
			if err != nil {
				return fmt.Errorf("ORDER %s: an order must be a whole number from 1", cli.VisibleID(args[2]))
			}
			return h.runAliasTarget(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), rec, args[0], modeladmin.MoveTarget(strings.TrimSpace(args[1]), n), acceptSmaller, dryRun)
		},
	}
	aliasEditFlags(c, &acceptSmaller, &dryRun)
	return c
}

// runAliasTarget is a target verb: the alias must exist (an edit needs a list
// to edit; `alias set --target` creates one), then runAliasEdit.
func (h *host) runAliasTarget(ctx context.Context, out, errOut io.Writer, rec servestate.Store, id string, edit modeladmin.AliasEdit, acceptSmaller, dryRun bool) error {
	cfg, loadErr := h.hostConfig()
	if loadErr != nil {
		return config.ConfigError(loadErr)
	}
	id = strings.TrimSpace(id)
	if _, ok := cfg.AliasByID(id); !ok {
		return fmt.Errorf("%w: %q (`wt-model alias set %s --target ID` creates it)", config.ErrAliasNotFound, id, cli.VisibleID(id))
	}
	return h.runAliasEdit(ctx, out, errOut, rec, cfg, modeladmin.AliasRequest{ID: id, Edit: edit}, acceptSmaller, dryRun, true, nil)
}

// runAliasSetFrom is `wt-model alias set <id> --from <src>`: the alias takes
// keep (each --keep-first ID[:ORDER], an order left out read as 1) and then
// src's targets, src's groups renumbered from offset+1 (modeladmin.CloneFrom);
// offset is nil when --order-offset was not given, which starts the source
// after the highest kept order (0 with nothing kept). An alias that exists is
// edited under the lock (the source read fresh there); one that does not is
// created from the source as read now, as `alias set --target` creates it.
// window is --context-window, nil to keep the alias's own: the source's is
// never copied.
func (h *host) runAliasSetFrom(ctx context.Context, out, errOut io.Writer, rec servestate.Store, id, src string, offset *int, keepSpecs []string, window *int, acceptSmaller, dryRun bool) error {
	cfg, loadErr := h.hostConfig()
	if loadErr != nil {
		return config.ConfigError(loadErr)
	}
	id, src = strings.TrimSpace(id), strings.TrimSpace(src)
	var keep []config.AliasTarget
	if len(keepSpecs) > 0 {
		var err error
		if keep, err = modeladmin.ParseAliasTargets(cfg, keepSpecs); err != nil {
			// The parser words its refusals for --target.
			return errors.New(strings.Replace(err.Error(), "--target", "--keep-first", 1))
		}
	}
	base := 0
	for i := range keep {
		if keep[i].Order == 0 {
			keep[i].Order = 1
		}
		base = max(base, keep[i].Order)
	}
	if offset != nil {
		base = *offset
	}
	edit := modeladmin.CloneFrom(src, base, keep)
	req := modeladmin.AliasRequest{ID: id, Edit: edit, ContextWindow: window}
	if _, ok := cfg.AliasByID(id); !ok {
		targets, err := edit(cfg, id, nil)
		if err != nil {
			return err
		}
		req = modeladmin.AliasRequest{ID: id, Targets: targets, ContextWindow: window}
	}
	return h.runAliasEdit(ctx, out, errOut, rec, cfg, req, acceptSmaller, dryRun, true, func(next []config.AliasTarget) []string {
		return droppedSubscriptionNotes(cfg, id, next)
	})
}

// droppedSubscriptionNotes is one note per Claude subscription model alias id
// holds in cfg that next does not: a clone replaces the whole list, and the
// subscription model first in a claude-* alias is the one most likely kept on
// purpose. Registry text is made printable.
func droppedSubscriptionNotes(cfg *config.Config, id string, next []config.AliasTarget) []string {
	a, ok := cfg.AliasByID(id)
	if !ok {
		return nil
	}
	var notes []string
	for _, t := range cfg.AliasTargets(a) {
		if slices.ContainsFunc(next, func(n config.AliasTarget) bool { return n.Model == t.Model }) {
			continue
		}
		i := config.IndexModelByID(cfg.Models, t.Model)
		if i < 0 || !config.IsSubscriptionProvider(cfg.Models[i].ProviderID) {
			continue
		}
		m := cli.VisibleID(t.Model)
		notes = append(notes, fmt.Sprintf("%s drops Claude subscription model %s (--keep-first %s:1 keeps it)", cli.VisibleID(id), m, m))
	}
	return notes
}

// runAliasEdit writes req with `alias set`'s contract: an Edit request, a
// window-only one (KeepTargets) or a plain one naming its targets. Every check
// runs on modeladmin.ResolveRequest's result over cfg (CheckAlias, the window
// change); the write gets the unresolved request, so the writer resolves it
// again against what it finds under the lock, and the shrink re-check
// (modeladmin.ShrinkGuard) judges that result. A dry run is the write's own
// apply over a detached copy (PlanAliasesAs "set"), so it refuses and says
// `no change` where the write would; otherwise it prints `alias set
// --dry-run`'s block and then, when showDelta is set (the target verbs and
// --from; plain `alias set` does not), the delta against the live list.
// notes, when set, are extra advice lines for the resolved targets, printed
// on stderr before a dry run's block and after a write.
func (h *host) runAliasEdit(ctx context.Context, out, errOut io.Writer, rec servestate.Store, cfg *config.Config, req modeladmin.AliasRequest, acceptSmaller, dryRun, showDelta bool, notes func([]config.AliasTarget) []string) error {
	resolved, err := modeladmin.ResolveRequest(cfg, req)
	if err != nil {
		return err
	}
	if err := modeladmin.CheckAlias(cfg, resolved); err != nil {
		return err
	}
	wc := modeladmin.AliasWindowChange(cfg, resolved)
	var advice []string
	if notes != nil {
		advice = notes(resolved.Targets)
	}
	if dryRun {
		changed, err := modeladmin.PlanAliasesAs([]modeladmin.AliasRequest{req}, "set")
		if err != nil {
			return err
		}
		if len(changed) == 0 {
			fmt.Fprintf(out, "no change: %s\n", cli.VisibleID(req.ID))
			fmt.Fprintln(out, "dry run: nothing was changed")
			return nil
		}
		printOverrideNotes(errOut, cfg, resolved)
		printNotes(errOut, advice)
		h.printAliasDryRunBlock(out, wc)
		if showDelta {
			printAliasDelta(out, modeladmin.AliasEditDiff(cfg, req.ID, resolved.Targets))
		}
		fmt.Fprintln(out, "dry run: nothing was changed")
		return nil
	}
	if err := h.askShrink(ctx, errOut, rec, req.ID, wc, acceptSmaller); err != nil {
		return err
	}
	req.Guard = modeladmin.ShrinkGuard(req, acceptSmaller, wc.Shrinks, wc.Old, wc.New)
	changed, err := modeladmin.SetAlias(req)
	if err != nil {
		return err
	}
	if !changed {
		fmt.Fprintf(out, "no change: %s\n", cli.VisibleID(req.ID))
		return nil
	}
	fmt.Fprintf(out, "set alias: %s\n", cli.VisibleID(req.ID))
	printOverrideNotes(errOut, cfg, resolved)
	printNotes(errOut, advice)
	return h.syncAndWarn(out, errOut, nil)
}

// printNotes prints each line as one `wt-model: note:` line on errOut.
func printNotes(errOut io.Writer, lines []string) {
	for _, l := range lines {
		fmt.Fprintf(errOut, "wt-model: note: %s\n", l)
	}
}

// printAliasDelta prints a dry run's change against the live list: one line
// per target added (+), removed (-) or moved to another order (~, with the
// order it had), after a `changes:` line; nothing when no target changes (a
// window-only change).
func printAliasDelta(out io.Writer, d modeladmin.SyncDiff) {
	var lines []string
	for _, l := range d.Lines {
		m := cli.VisibleID(l.Model)
		switch l.Kind {
		case modeladmin.SyncAdded:
			lines = append(lines, fmt.Sprintf("  + %s order %d", m, l.Order))
		case modeladmin.SyncRemoved:
			lines = append(lines, fmt.Sprintf("  - %s order %d", m, l.Order))
		case modeladmin.SyncMoved:
			lines = append(lines, fmt.Sprintf("  ~ %s order %d (was %d)", m, l.Order, l.WasOrder))
		}
	}
	if len(lines) == 0 {
		return
	}
	fmt.Fprintln(out, "changes:")
	for _, l := range lines {
		fmt.Fprintln(out, l)
	}
}

// askShrink is the question a write asks when it makes the alias's window
// smaller (wc.Shrinks; decision 7): nil when the window does not shrink,
// acceptSmaller was given or the answer was yes; exit 3 with nothing changed
// when there is no terminal (after a note with the sentence) or the answer
// was no. The sentence names the client sessions using the alias when they
// can be read.
func (h *host) askShrink(ctx context.Context, errOut io.Writer, rec servestate.Store, id string, wc modeladmin.WindowChange, acceptSmaller bool) error {
	if !wc.Shrinks || acceptSmaller {
		return nil
	}
	count := -1
	if sessions := h.clientSessions(ctx, errOut, rec, nil)(); sessions != nil {
		count = sessions[id]
	}
	sentence := wc.ShrinkSentence(id, count)
	return h.approveShrink(errOut, sentence+". Set it anyway?", []string{sentence})
}

// approveShrink asks question before a write that makes a window smaller. With
// no terminal each sentence is printed as a note, so a script sees what would
// have shrunk; that and a "no" are exit 3 with nothing changed.
func (h *host) approveShrink(errOut io.Writer, question string, sentences []string) error {
	return approve(func(q string) (bool, error) {
		ok, err := h.confirmRemove(q)
		if errors.Is(err, cli.ErrNoTerminal) {
			printNotes(errOut, sentences)
		}
		return ok, err
	}, question, "--accept-smaller-window", "nothing was changed")
}
