package main

import (
	"errors"

	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
	"github.com/spf13/cobra"
)

// statsRetired is the date `wt stats` was retired for `wt usage` (style guide
// C5: a hidden stub carries its removal date).
const statsRetired = "2026-11-28 (wt stats retired; use wt usage)"

// removedStatsCmd is the hidden stub `wt stats` became when `wt usage`
// replaced it (2026-11-28): the usage report reads LiteLLM's log by alias and
// served model on the model server's host, so the survey, launch and spend
// tables have no command left. Without the stub the root would take `stats
// --window 7d` as agent arguments and open the picker. It needs no model
// server; flag parsing is off and any arguments are accepted, so every old
// flag reaches the same line, exit 1. Its Long is what `wt help stats`
// prints — cobra's help path never runs RunE — so that page names `wt usage`
// instead of a bare usage line. The removedCmdAnnotation marks the
// Hidden as deliberate for TestNoWtCommandIsHidden.
func removedStatsCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "stats",
		Short:  "Removed; use wt usage",
		Long:   "stats was removed: run 'wt usage' for LiteLLM usage by alias and served model; nothing was changed.",
		Hidden: true, DisableFlagParsing: true, SilenceUsage: true,
		Args:        cobra.ArbitraryArgs,
		Annotations: map[string]string{removedCmdAnnotation: statsRetired},
		RunE: func(*cobra.Command, []string) error {
			return exitcode.New(1, errors.New("stats was removed: run 'wt usage' for LiteLLM usage by alias and served model; nothing was changed"), false)
		},
	}
}

// removedRotateCmd is the hidden stub `wt rotate` became when rotation was
// removed (2026-11-27): the model picker opens on the row the last launch picked
// (else the first row that is not blocked), so there is no "model after the
// last-launched" left to print.
// Without the stub the root, which accepts any positional arguments, would
// take `rotate code` as agent arguments and open the picker. It needs no
// model server; flag parsing is off and any arguments are accepted, so
// `wt rotate --json` reaches the same line, exit 1. The removedCmdAnnotation
// marks the Hidden as deliberate for TestNoWtCommandIsHidden.
func removedRotateCmd() *cobra.Command {
	return &cobra.Command{
		Use: "rotate", Hidden: true, DisableFlagParsing: true, SilenceUsage: true,
		Args:        cobra.ArbitraryArgs,
		Annotations: map[string]string{removedCmdAnnotation: "2026-11-27 (rotation removed)"},
		RunE: func(*cobra.Command, []string) error {
			return exitcode.New(1, errors.New("rotate was removed: the model picker no longer rotates, it opens on the row you launched last, else the first row that is not blocked; nothing was changed"), false)
		},
	}
}
