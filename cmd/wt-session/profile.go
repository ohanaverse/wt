// wt profile — inspect the profile layer (internal/profiles) as this session
// reads it: the model server's copy, or this machine's files in native mode.
// The writes (on|off, slots add|set|rm|repoint) moved to `wt-model profile`
// (moved.go). See docs/wt-agents/profiles.md.
package main

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/ohanaverse/local-ai-setup/wt/internal/catalog"
	"github.com/ohanaverse/local-ai-setup/wt/internal/cli"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelclient"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
	"github.com/spf13/cobra"
)

func matchValueForDisplay(p profiles.Profile) string {
	switch p.Match {
	case "location":
		return "location=" + p.Location
	case "provider":
		return "provider=" + p.Provider
	case "model":
		return "model=" + p.Model
	default:
		return fmt.Sprintf("match=%q (invalid)", p.Match)
	}
}

// printVisible prints one display line of profile text, formatted, with
// every character that is not a visible one spelled out (cli.VisibleID): the
// text is the model server's (the host's file), and TOML lets an ESC or a CR
// into a string, which printed raw would repaint the terminal. Only what is
// shown is cleaned; the values a launch applies are never passed through
// here.
func printVisible(w io.Writer, format string, args ...any) {
	fmt.Fprintln(w, cli.VisibleID(fmt.Sprintf(format, args...)))
}

// visibleError is an error whose text is shown through cli.VisibleID. It
// unwraps to the error it shows, so an exit code it carries still counts.
type visibleError struct{ err error }

func (e visibleError) Error() string { return cli.VisibleID(e.err.Error()) }
func (e visibleError) Unwrap() error { return e.err }

// visibleErr is err with its text cleaned for display (visibleError): nil
// for nil, and err itself when its text needs no cleaning.
func visibleErr(err error) error {
	if err == nil || cli.VisibleID(err.Error()) == err.Error() {
		return err
	}
	return visibleError{err}
}

// profilesOffLine is the line `wt profile list` adds under the origin line
// while WT_PROFILES=off switches the automatic profiles off for the run.
const profilesOffLine = "automatic profiles: off for this run (WT_PROFILES=off)"

func profileCmd(a *app) *cobra.Command {
	c := &cobra.Command{
		Use:   "profile",
		Short: "Inspect launch profiles and slot profiles (edit them with wt-model profile)",
	}

	listC := &cobra.Command{
		Use: "list", Short: "List every defined profile", Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			a.ensureProfiles()
			if line := a.profileOriginLine(); line != "" {
				fmt.Fprintln(out, line)
			}
			if profilesOff() {
				fmt.Fprintln(out, profilesOffLine)
			}
			// A load error means profiles.toml is malformed/unreadable —
			// a.profiles is NOT real data (it's the zero-value Store{}), so
			// rendering it as "(no profiles defined)" would misreport a
			// broken file as an empty one. Report the real error instead.
			// The slot-profile section is produced independently of it: it
			// is printed first, and this error is the one returned.
			if a.profilesLoadErr != nil {
				_ = writeSlotProfileList(out, a)
				return visibleErr(a.profilesLoadErr) // it names its file
			}
			if len(a.profiles.Profiles) == 0 {
				fmt.Fprintln(out, "(no profiles defined)")
			} else {
				for _, p := range a.profiles.Profiles {
					printVisible(out, "%s: match=%s %s", p.Agent, p.Match, matchValueForDisplay(p))
				}
				if a.profilesValidateErr != nil {
					printVisible(out, "warning: %s failed validation — profiles are disabled for every launch: %v", a.profileFile("profiles.toml"), a.profilesValidateErr)
				}
			}
			return writeSlotProfileList(out, a)
		},
	}

	var showAgent, showModel string
	showC := &cobra.Command{
		Use: "show", Short: "Dry-run profile resolution for an agent/model, or show a slot profile (-M profile/<name>), without launching", Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if showAgent == "" {
				return fmt.Errorf("-A/--agent is required")
			}
			a.ensureProfiles()
			if line := a.profileOriginLine(); line != "" {
				fmt.Fprintln(cmd.OutOrStdout(), line)
			}
			// A -M value with the profile/ prefix names a slot profile. That
			// branch reads slot-profiles.toml only, so it runs before any
			// profiles.toml check. The profile is resolved against the model
			// server's catalog and the registry is never read; the catalog's
			// own "profile/" holder blocks it. With no model server
			// configured it refuses (Task 18).
			if strings.HasPrefix(showModel, profiles.SlotIDPrefix) {
				return showSlotProfileRemote(cmd.Context(), cmd.OutOrStdout(), a, showAgent, showModel)
			}
			if a.profilesLoadErr != nil {
				return visibleErr(a.profilesLoadErr) // it names its file
			}
			if a.profilesValidateErr != nil {
				printVisible(cmd.OutOrStdout(), "(profiles disabled for every launch — %s failed validation: %v)", a.profileFile("profiles.toml"), a.profilesValidateErr)
				return nil
			}
			// -M is optional (design spec: `wt profile show -A <agent> [-M
			// <model>]`): with none given, resolve with a zero Model
			// instead of erroring — no tier can match without a model
			// (Resolve degrades to reporting no match), which still lets an
			// agent-only run confirm the agent has no profile at all rather
			// than failing outright.
			// A model named with -M is the model server's: its catalog row
			// (resolve) carries the location and provider a profile matches
			// on, so this needs a server; with none configured it refuses.
			// The session config has no registry, and Resolve asks nothing
			// of it for a catalog row.
			var m config.Model
			if showModel != "" {
				var err error
				if m, err = showResolveModel(cmd.Context(), a, showModel); err != nil {
					return err
				}
			}
			scfg, _ := a.sessionCfg()
			rp := profiles.Resolve(a.profiles, showAgent, scfg, m)
			if rp.Empty() {
				fmt.Fprintln(cmd.OutOrStdout(), "(no matching profile)")
				return nil
			}
			// What would apply, shown cleaned (printVisible); a launch
			// applies rp's values as they are.
			for k, v := range rp.Env {
				printVisible(cmd.OutOrStdout(), "env: %s=%s", k, v)
			}
			if len(rp.ExtraArgs) > 0 {
				printVisible(cmd.OutOrStdout(), "args: %v", rp.ExtraArgs)
			}
			if len(rp.ConfigContent) > 0 {
				printVisible(cmd.OutOrStdout(), "config_content: %v", rp.ConfigContent)
			}
			if len(rp.ConfigDefaults) > 0 {
				printVisible(cmd.OutOrStdout(), "config_defaults: %v", rp.ConfigDefaults)
			}
			if rp.Wrapper != nil {
				printVisible(cmd.OutOrStdout(), "wrapper: %s %v", rp.Wrapper.Binary, rp.Wrapper.ArgsTemplate)
			}
			return nil
		},
	}
	showC.Flags().StringVarP(&showAgent, "agent", "A", "", "agent to resolve for")
	showC.Flags().StringVarP(&showModel, "model", "M", "", "model id to resolve for, or profile/<name> for a slot profile")

	statusC := &cobra.Command{
		Use: "status", Short: "Show whether the automatic profiles are on", Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a.ensureProfiles()
			if a.profilesLoadErr != nil {
				return visibleErr(a.profilesLoadErr) // it names its file
			}
			switch {
			case profilesOff():
				// The copy may say on: say why this run is off.
				fmt.Fprintln(cmd.OutOrStdout(), "profiles: off (WT_PROFILES=off for this run)")
			case a.profiles.Enabled:
				fmt.Fprintln(cmd.OutOrStdout(), "profiles: on")
			default:
				fmt.Fprintln(cmd.OutOrStdout(), "profiles: off")
			}
			return nil
		},
	}

	c.AddCommand(listC, showC, statusC, slotsCmd(a))
	return c
}

// showResolveModel is `wt profile show -M <id>`'s model: the model server's
// row for id (resolve), as the profile layer sees a launched model
// (catalog.ToModel). Its errors say nothing was shown.
func showResolveModel(ctx context.Context, a *app, id string) (config.Model, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ms, err := a.openModels(ctx, showStill)
	if err != nil {
		return config.Model{}, remoteExit(err) // openModels' errors carry the still clause
	}
	row, err := ms.client.Resolve(ctx, id)
	if err != nil {
		return config.Model{}, remoteExit(modelclient.Still(err, showStill))
	}
	return catalog.ToModel(row), nil
}
