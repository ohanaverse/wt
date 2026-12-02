// wt-model model add / edit / rm — the commands that change the registry's
// model rows. Each does one locked registry write (internal/modeladmin) and
// then one LiteLLM route sync.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ohanaverse/local-ai-setup/wt/internal/catalog"
	"github.com/ohanaverse/local-ai-setup/wt/internal/cli"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/litellm"
	"github.com/ohanaverse/local-ai-setup/wt/internal/localmodels"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modeladmin"
	"github.com/ohanaverse/local-ai-setup/wt/internal/servestate"
	"github.com/spf13/cobra"
)

// modelFieldFlags registers the flags that carry a model's editable fields
// and returns a function that reads the ones the user actually passed: a
// flag left out is a nil field, which an edit leaves alone.
func modelFieldFlags(c *cobra.Command) func() modeladmin.Fields {
	f := c.Flags()
	// Local flags: --family and --tags here set one model's value, and shadow
	// the root's persistent -F/--family and -T/--tags filters.
	f.String(modeladmin.FieldFamily, "", "model family, e.g. qwen3.8 (what -F filters on)")
	f.String(modeladmin.FieldTags, "", "comma-separated tags, e.g. code,design (what -T filters on)")
	f.String(modeladmin.FieldLocation, "", "local or cloud; empty inherits the provider's")
	f.String(modeladmin.FieldInputPrice, "", "input price, $ per million tokens")
	f.String(modeladmin.FieldCachePrice, "", "cached-input price, $ per million tokens")
	f.String(modeladmin.FieldOutputPrice, "", "output price, $ per million tokens")
	f.String(modeladmin.FieldSubscriptionPrice, "", "subscription price, $ per period")
	f.String(modeladmin.FieldSubscriptionPeriod, "", "month or year")
	f.StringArray(modeladmin.FieldServeArg, nil, "mtplx only: one argument for `mtplx serve`, appended after wt's own; repeat it, one element each (--serve-arg --profile --serve-arg turbo)")
	f.Int(modeladmin.FieldContextWindow, 0, "context window in tokens; 0 removes it (edit)")
	return func() modeladmin.Fields {
		get := func(name string) *string {
			if !f.Changed(name) {
				return nil
			}
			v, _ := f.GetString(name)
			return &v
		}
		var serveArgs *[]string
		if f.Changed(modeladmin.FieldServeArg) {
			v, _ := f.GetStringArray(modeladmin.FieldServeArg)
			serveArgs = &v
		}
		var contextWindow *int
		if f.Changed(modeladmin.FieldContextWindow) {
			v, _ := f.GetInt(modeladmin.FieldContextWindow)
			contextWindow = &v
		}
		return modeladmin.Fields{
			ServeArgs: serveArgs, ContextWindow: contextWindow,
			Family: get(modeladmin.FieldFamily), Tags: get(modeladmin.FieldTags), Location: get(modeladmin.FieldLocation),
			InputPrice: get(modeladmin.FieldInputPrice), CachePrice: get(modeladmin.FieldCachePrice), OutputPrice: get(modeladmin.FieldOutputPrice),
			SubscriptionPrice: get(modeladmin.FieldSubscriptionPrice), SubscriptionPeriod: get(modeladmin.FieldSubscriptionPeriod),
		}
	}
}

func modelAddCmd(h *host) *cobra.Command {
	var id, draft string
	c := &cobra.Command{
		Use:   "add <provider> <name> --family <family>",
		Short: "Add a model to the registry",
		Long: "Add one model to the registry.\n\n" +
			"<name> is the model as its provider lists it: an ollama tag (qwen3:8b), the\n" +
			"name of an omlx model directory, an mtplx org/name, or a cloud provider's\n" +
			"model id. wt downloads nothing: pull or download a local model with its\n" +
			"provider's own tool, before or after adding it (`wt-model model list`\n" +
			"shows what is on disk and not yet registered as STATUS new).\n\n" +
			"The id is <provider-family>/<name> for a local provider — the id wt already\n" +
			"lists a discovered model under — and <provider>/<name> with each \"/\" in the\n" +
			"name written \"--\" for any other provider. --id overrides it, with an id\n" +
			"of that shape: <provider>/<name>, no spaces. The id, the provider and the\n" +
			"name cannot be changed afterwards.\n\n" +
			"An mtplx model may carry --serve-arg flags for `mtplx serve` (repeat the flag,\n" +
			"one argument each: --serve-arg --profile --serve-arg turbo); see\n" +
			"`wt-model model edit --help`.\n\n" +
			"A missing default provider row (ollama, omlx, mlx_lm_server, mtplx, rec,\n" +
			"sushi, openrouter) is added in the same write, and so is the native row of a\n" +
			"model of claude, codex, copilot or agy; a provider wt has no default row\n" +
			"for must have its [[providers]] block in registry.toml first. For an\n" +
			"ollama model wt runs `ollama show` once and records whether the model\n" +
			"supports tools and vision; if that fails the model is added without them\n" +
			"and a warning says so.\n\n" +
			"An mlx_lm_server model is a target+draft pairing: <name> is the target and\n" +
			"--draft the draft, each a Hugging Face repo or a local path. A local path\n" +
			"starts with /, ~, ./ or ../; anything else is taken for a repo. A ./ or ../\n" +
			"path is stored as the absolute path it names from the working directory.\n" +
			"wt registers a pairing and cannot start one; it prints the llmbench command\n" +
			"that does. Two pairings whose target and draft end in the same names need\n" +
			"--id for the second.\n\n" +
			"The LiteLLM routes are synced once afterwards; a sync that cannot run is a\n" +
			"warning, and the exit status is still 0.",
		Example: "  wt-model model add ollama qwen3:8b --family qwen3 --tags code\n" +
			"  wt-model model add openrouter qwen/qwen3.8-27b --family qwen3.8 --input-price 0.5 --output-price 2\n" +
			"  wt-model model add mlx_lm_server mlx-community/Qwen3.8-27B-4bit --draft mlx-community/Qwen3.8-4B-4bit --family qwen3.8",
		Args:         cobra.ExactArgs(2),
		SilenceUsage: true,
	}
	fields := modelFieldFlags(c)
	c.Flags().StringVar(&id, "id", "", "the model's id, instead of the derived one")
	c.Flags().StringVar(&draft, modeladmin.FieldDraft, "", "mlx_lm_server only: the pairing's draft model (a repo or a local path)")
	_ = c.MarkFlagRequired(modeladmin.FieldFamily)
	c.RunE = func(cmd *cobra.Command, args []string) error {
		req := modeladmin.AddRequest{ProviderID: args[0], ModelName: args[1], ID: id, Draft: draft, Fields: fields()}
		if localmodels.RunningOnly(strings.TrimSpace(req.ProviderID)) {
			// Here, where the working directory is the one the user typed
			// the path in: internal/modeladmin never reads it.
			var err error
			if req.ModelName, err = absDotRelative(req.ModelName); err != nil {
				return err
			}
			if req.Draft, err = absDotRelative(req.Draft); err != nil {
				return err
			}
		}
		cfg, _ := h.hostConfig()
		return h.runModelAdd(cmd.OutOrStdout(), cmd.ErrOrStderr(), cfg, req)
	}
	return c
}

// absDotRelative makes one side of a pairing that is spelled relative to the
// working directory (".", "..", "./x", "../x") the absolute path it names
// from here. The registry is shared: llmbench resolves a relative local_path
// against its own working directory — llmbench/ under
// `uv run --directory llmbench` — so a row holding "./x" would name a
// different directory there than it did here, and the start command wt
// prints would fail when run the documented way. A side spelled any other
// way ("/x", "~/x", a repo id) is returned as it was typed.
func absDotRelative(side string) (string, error) {
	s := strings.TrimSpace(side)
	if s != "." && s != ".." && !strings.HasPrefix(s, "./") && !strings.HasPrefix(s, "../") {
		return side, nil
	}
	abs, err := filepath.Abs(s)
	if err != nil {
		return "", fmt.Errorf("cannot resolve %s against the working directory: %w", s, err)
	}
	return abs, nil
}

// repoThatIsADirectory returns the sides of a pairing that were registered as
// Hugging Face repos (modeladmin.IsLocalPath says what is a path) and are
// also directories under the working directory: `quant/Big-4bit` typed for
// `./quant/Big-4bit`. mlx_lm.server would load that directory only when
// started from this same directory, and try to download a repo of that name
// from anywhere else, so the add says what it took the side for.
func repoThatIsADirectory(sides ...string) []string {
	var found []string
	for _, side := range sides {
		side = strings.TrimSpace(side)
		if side == "" || modeladmin.IsLocalPath(side) || slices.Contains(found, side) {
			continue
		}
		if info, err := os.Stat(side); err == nil && info.IsDir() {
			found = append(found, side)
		}
	}
	return found
}

// runModelAdd implements `wt-model model add` over h's seams. cfg is the
// config as loaded (an empty one when there is no registry yet; a test may
// pass nil); it is read only for the ollama address.
func (h *host) runModelAdd(out, errOut io.Writer, cfg *config.Config, req modeladmin.AddRequest) error {
	// What can be refused without the registry is refused first: a mistyped
	// price must not wait on `ollama show`, up to its timeout when the
	// daemon is down.
	if err := modeladmin.CheckAdd(req); err != nil {
		return err
	}
	var warnings []string
	if modeladmin.UsesOllama(req.ProviderID) {
		// Before the write: the registry's apply function must not run a
		// command.
		info, err := h.ollamaCaps(cfg, req.ModelName)
		if err != nil {
			warnings = append(warnings, "added without model_info.supports_function_calling / supports_vision: "+err.Error())
		}
		req.ModelInfo = info
	}
	res, err := modeladmin.Add(req, h.seedEnv())
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "added model: %s\n", res.ID)
	if req.Draft != "" {
		// wt registers a pairing and has no engine to start one.
		// Trimmed as the row was written (planAdd), so the command names
		// what the registry holds.
		fmt.Fprintf(out, "start it with: %s\n", catalog.PairingStartCommand(strings.TrimSpace(req.ModelName), strings.TrimSpace(req.Draft)))
		for _, side := range repoThatIsADirectory(req.ModelName, req.Draft) {
			fmt.Fprintf(errOut, "note: %s is also a directory here; it was registered as a Hugging Face repo — to register the directory, run `wt-model model rm %s` and add the pairing again with ./%s\n", side, res.ID, side)
		}
	}
	for _, p := range res.ProvidersAdded {
		fmt.Fprintf(out, "added provider: %s\n", p)
	}
	warnings = append(warnings, res.Warnings...)
	return h.syncAndWarn(out, errOut, warnings)
}

// syncAndWarn runs the one route sync that follows a registry write
// (litellm.SyncAndWarn), with h's syncRoutesAfterWrite seam.
func (h *host) syncAndWarn(out, errOut io.Writer, w []string) error {
	return litellm.SyncAndWarn(out, errOut, w, h.syncRoutesAfterWrite)
}

func modelEditCmd(h *host, rec servestate.Store) *cobra.Command {
	var acceptSmaller bool
	c := &cobra.Command{
		Use:   "edit <id> [flags]",
		Short: "Change a registry model's family, tags, location or prices",
		Long: "Change the named fields of one registry model. A flag that is not passed\n" +
			"leaves its field alone; an empty value clears it (--tags \"\", --input-price\n" +
			"\"\"), and an empty --location makes the model inherit its provider's.\n" +
			"Every other key of the row is kept as it is.\n\n" +
			"--serve-arg (repeatable, one argument each) sets the extra arguments an\n" +
			"mtplx model's `mtplx serve` gets after wt's own; --clear-serve-args removes\n" +
			"them. wt refuses its own flags there (--model, --port, --host, --model-id),\n" +
			"and a change applies from the model's next start.\n\n" +
			"The id, the provider and the model name cannot be edited: usage history,\n" +
			"usage history and launch profiles key on the id. Remove the model and add it\n" +
			"again to change one.\n\n" +
			"An id that more than one registry row carries is refused: wt cannot tell\n" +
			"which row is meant, and the message names the file to repair.\n\n" +
			"A --context-window that makes an alias's window smaller, or removes it (the\n" +
			"model is a target and the alias has no window of its own, or a redirect to\n" +
			"one), asks first and names each alias and its client sessions;\n" +
			"--accept-smaller-window answers yes. With no terminal and no flag it\n" +
			"changes nothing and exits 3. Sessions already running keep the window they\n" +
			"launched with.\n\n" +
			"The LiteLLM routes are synced once when something changed.",
		Example:      "  wt-model model edit ollama/qwen3:8b --tags code,design\n  wt-model model edit openrouter/qwen--qwen3.8-27b --output-price 2.5",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
	}
	fields := modelFieldFlags(c)
	c.Flags().String(modeladmin.FieldSource, "", "manual or curated: manual keeps a cloud model through wt-model cloud-sync until its source lists it")
	c.Flags().Bool("clear-serve-args", false, "remove the model's serve_args")
	c.Flags().BoolVar(&acceptSmaller, "accept-smaller-window", false, "change the window even when an alias's window gets smaller")
	c.RunE = func(cmd *cobra.Command, args []string) error {
		f := fields()
		if clear, _ := cmd.Flags().GetBool("clear-serve-args"); clear {
			if f.ServeArgs != nil {
				cmd.SilenceUsage = false
				return errors.New("--serve-arg and --clear-serve-args contradict each other: pass one")
			}
			none := []string{}
			f.ServeArgs = &none
		}
		if cmd.Flags().Changed(modeladmin.FieldSource) {
			src, _ := cmd.Flags().GetString(modeladmin.FieldSource)
			f.Source = &src
		}
		if f.Empty() {
			// A usage mistake, unlike every other failure here: show the flags.
			cmd.SilenceUsage = false
			return errors.New("nothing to change: pass at least one of --family, --tags, --location, --source, --serve-arg, --clear-serve-args, --context-window or a price flag")
		}
		return h.runModelEdit(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), rec, args[0], f, acceptSmaller)
	}
	return c
}

// runModelEdit implements `wt-model model edit` over h's route sync. A
// window edit that makes an alias's window smaller asks first (#808), as
// `alias set` does: acceptSmaller answers yes, no terminal is exit 3 with
// nothing changed, and the write re-checks the shrinks under the registry
// lock (modeladmin.ModelShrinkGuard), so a shrink nobody was asked about is
// refused, not written. An edit that shrinks no alias asks nothing.
func (h *host) runModelEdit(ctx context.Context, out, errOut io.Writer, rec servestate.Store, id string, f modeladmin.Fields, acceptSmaller bool) error {
	// A registry that cannot be read here fails the write below in its own
	// words (a missing file, an unknown id), and the guard still judges any
	// shrink under the lock.
	shrinks, _ := modeladmin.RegistryWindowShrinks(id, f.ContextWindow)
	if len(shrinks) > 0 && !acceptSmaller {
		sentences := modeladmin.ModelShrinkSentences(shrinks, h.clientSessions(ctx, errOut, rec, nil)(), func(s string) string { return s })
		ok, err := h.confirmRemove(modeladmin.ModelShrinkQuestion(id, sentences, "Change it anyway?"))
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
	var guard func(*config.Config) error
	if f.ContextWindow != nil {
		guard = modeladmin.ModelShrinkGuard(id, f.ContextWindow, acceptSmaller, shrinks)
	}
	changed, err := modeladmin.EditGuarded(id, f, guard)
	if err != nil {
		return unknownModelHint(err)
	}
	if !changed {
		fmt.Fprintf(out, "no change: %s\n", id)
		return nil
	}
	fmt.Fprintf(out, "updated model: %s\n", id)
	if f.ServeArgs != nil {
		// wt cannot see the flags a running server was started with, so a
		// change is not a different server: it applies from the next start.
		fmt.Fprintf(out, "note: serve_args apply the next time %s starts; a server already running keeps the flags it started with\n", id)
	}
	return h.syncAndWarn(out, errOut, nil)
}

// unknownModelHint says where the ids are when one was not found. Any other
// refusal is returned as it is: an id the registry holds more than once
// (config.ErrModelAmbiguous) already names the file to repair.
func unknownModelHint(err error) error {
	if errors.Is(err, config.ErrModelNotFound) {
		return fmt.Errorf("%w in the registry (`wt-model model list` shows every id)", err)
	}
	return err
}

func modelRmCmd(h *host) *cobra.Command {
	var yes bool
	c := &cobra.Command{
		Use:   "rm <id>...",
		Short: "Remove models from the registry (never their weights)",
		Long: "Remove one or more models from the registry. Nothing else is touched: wt\n" +
			"never deletes weights, and it prints where each removed model's are so you\n" +
			"can delete them yourself. A local model that is still on disk shows up\n" +
			"again in `wt-model model list` as STATUS new.\n\n" +
			"It asks for confirmation on the terminal; --yes skips it. When one id is\n" +
			"not in the registry, or is the id of more than one row, nothing is\n" +
			"removed.\n\n" +
			"The LiteLLM routes are synced once afterwards.",
		Example:      "  wt-model model rm ollama/qwen3:8b\n  wt-model model rm openrouter/a--b openrouter/c--d --yes",
		Args:         cobra.MinimumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, loadErr := h.hostConfig()
			if loadErr != nil {
				cfg = nil // the removal may be the repair; only the weights lines are lost
			}
			return h.runModelRm(cmd.OutOrStdout(), cmd.ErrOrStderr(), cfg, args, yes)
		},
	}
	c.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation")
	return c
}

// runModelRm implements `wt-model model rm` over h's seams. cfg is nil when
// the config did not load; the rows are then removed without the lines that
// say where their weights are.
func (h *host) runModelRm(out, errOut io.Writer, cfg *config.Config, ids []string, yes bool) error {
	ids = uniqueInOrder(ids)
	// Where the weights are is learned before the write: afterwards the rows
	// are gone, and a local model's path comes from the probe.
	notes := map[string]string{}
	if cfg != nil {
		// An id that is not there is refused before the question, not after
		// the user has answered it — and so is an id more than one row
		// carries (config.ErrModelAmbiguous), which the write refuses too.
		// Without a loaded config the write is what finds out, as it does
		// for a row that went since the load.
		for _, id := range ids {
			if err := cfg.CheckModelRow(id); err != nil {
				return unknownModelHint(err)
			}
			// A model an alias targets stays (decision 11, #596): refused
			// before the question, in the words of the write's own refusal
			// (RegistryDoc.RemoveModel), which still guards a config that
			// did not load or went stale.
			if users := cfg.AliasesTargeting(id); len(users) > 0 {
				return config.ModelInUseError(id, users)
			}
		}
		local := slices.ContainsFunc(cfg.Models, func(m config.Model) bool {
			loc, err := cfg.ResolveLocation(m)
			return slices.Contains(ids, m.ID) && err == nil && loc == config.LocationLocal
		})
		if local {
			for _, r := range modeladmin.Rows(cfg, h.probeInventory(cfg)) {
				if r.Registered && slices.Contains(ids, r.ID) {
					notes[r.ID] = modeladmin.WeightsNote(r)
				}
			}
		}
	}
	if !yes {
		ok, err := h.confirmRemove(fmt.Sprintf("Remove %d model(s) from the registry (%s)? Weights are not deleted.", len(ids), strings.Join(ids, ", ")))
		if err != nil {
			return cli.NoTerminalRefusal(err, "--yes", "nothing was removed")
		}
		if !ok {
			return cli.Declined("nothing was removed")
		}
	}
	if err := modeladmin.Remove(ids); err != nil {
		return unknownModelHint(err)
	}
	for _, id := range ids {
		fmt.Fprintf(out, "removed model: %s\n", id)
		if note := notes[id]; note != "" {
			fmt.Fprintf(out, "  %s\n", note)
		}
	}
	return h.syncAndWarn(out, errOut, nil)
}

// uniqueInOrder drops repeated ids, keeping the order they were given in: an
// id named twice would otherwise fail the second removal and undo the first.
func uniqueInOrder(ids []string) []string {
	var out []string
	for _, id := range ids {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}
