package main

import (
	"context"
	"errors"
	"io"
	"strings"

	"github.com/ohanaverse/local-ai-setup/wt/internal/cli"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/litellm"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modeleditor"
	"github.com/ohanaverse/local-ai-setup/wt/internal/scores"
	"github.com/ohanaverse/local-ai-setup/wt/internal/servestate"
	"github.com/spf13/cobra"
)

// modelCmd is `wt-model model`: bare, it opens the Models screen on its
// Models tab, which needs a terminal (`wt-model config` is the same command
// under a second name, subcommands included; the Aliases tab beside it edits the
// aliases `wt-model alias` does); init, list, add, edit and rm work without
// one. rec is the model server's runtime record, which the Aliases tab reads
// client sessions through.
func modelCmd(h *host, rec servestate.Store) *cobra.Command {
	c := &cobra.Command{
		Use:          "model",
		Aliases:      []string{"config"},
		Short:        "Manage the model registry (registry.toml); `config` is the same command",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !h.stdinTTY() {
				return errors.New("wt-model model needs a terminal to open the Models tab (wt-model config is the same command); without one use `wt-model model list`, `wt-model model add`, `wt-model model edit` or `wt-model model rm`")
			}
			return runModelEditor(cmd.OutOrStdout(), cmd.ErrOrStderr(), h, rec, modeleditor.TabModels, setupPreset{})
		},
	}
	c.AddCommand(modelInitCmd(h), modelListCmd(h), modelAddCmd(h), modelEditCmd(h, rec), modelRmCmd(h))
	return c
}

// runModelEditor opens the Models screen on tab start, on the host's config
// with this package's seams (the Setup tab over setupEnv), then runs the one
// route sync when the screen wrote the registry — even when the screen ended
// with an error, since the write already happened. It returns the screen's
// error. preset is `wt-model setup`'s flags (zero for `wt-model model`).
func runModelEditor(out, errOut io.Writer, h *host, rec servestate.Store, start modeleditor.Tab, preset setupPreset) error {
	theme, err := loadTheme()
	if err != nil {
		return err
	}
	cfg, _ := h.hostConfig()
	res, err := h.modeleditorRun(theme, cfg, h.hostConfigErr(), modeleditor.Options{
		StartTab:         start,
		Models:           modeleditor.ModelsDeps{Probe: h.probeInventory, SeedEnv: h.seedEnv, Capabilities: h.ollamaCaps},
		Aliases:          h.aliasDeps(rec),
		Setup:            modeleditor.SetupDepsFromEnv(h.setupEnv()),
		SetupListen:      preset.listen,
		AllowNonLoopback: preset.allowNonLoopback,
	})
	if res.RegistryChanged {
		// What `wt-model model add|edit|rm` run after their write: the sync's own
		// lines, then its warning on stderr. It never fails.
		_ = litellm.SyncAndWarn(out, errOut, nil, h.syncRoutesAfterWrite)
	}
	return err
}

// aliasDeps is the Aliases tab's machine, read through the same seams the
// `wt-model alias` commands use, so the tab and the commands cannot disagree:
// the routes through routedAliases (ids only, never a row's params; with no
// usable proxy pair, nil and aliasRoutesUnasked, so the tab says why ROUTED
// is ?: the pair's load error, a half-set pair or none set), the
// sessions through clientSessions over the server's runtime record rec (an
// unread server comes back as an error, which the tab's remove guard refuses
// on, as `alias rm` does without --force-in-use). Each is read when called, so a test's stub is the one used.
func (h *host) aliasDeps(rec servestate.Store) modeleditor.AliasDeps {
	return modeleditor.AliasDeps{
		Routed: func(ctx context.Context, cfg *config.Config) (map[string]bool, string) {
			if h.adminFor(cfg) == nil {
				// `alias list` prints "?" here with no warning (its page says
				// "?" covers an unset pair); the tab's footer says why (#811):
				// the pair's load error, a half-set pair, or none set.
				return nil, aliasRoutesUnasked(cfg)
			}
			return h.routedAliases(ctx, cfg)
		},
		Sessions: func(ctx context.Context) (map[string]int, error) {
			var unread error
			sessions := h.clientSessions(ctx, io.Discard, rec, &unread)()
			return sessions, unread
		},
		Scores: h.aliasScores,
	}
}

// aliasScores is the Aliases tab's scores dep: the identity catalog and the
// scores file read through the host's loaders, as `wt-model model list` reads
// them (model_list.go's printScoresNotes is the rule for the note). The note
// is the scores problem when there is one, else the first identity note, else
// the first scores note, each made visible and without a leading "scores: "
// (the screen adds it); "" when both read fine.
func (h *host) aliasScores(context.Context) (scores.Joiner, string) {
	loaded := h.identityLoad()
	res := h.scoresLoad(&loaded.Catalog)
	note := res.Info.Problem
	if note == "" && len(loaded.Notes) > 0 {
		note = loaded.Notes[0]
	}
	if note == "" && len(res.Notes) > 0 {
		note = res.Notes[0]
	}
	note = strings.TrimPrefix(cli.VisibleID(note), "scores: ")
	return scores.NewJoiner(&loaded.Catalog, res.Index), note
}
