// wt-model profile — the host copy of the two profile files, which live in
// the wt-model home and which every session pulls from the model server:
// profiles.toml (automatic profiles) and slot-profiles.toml (slot profiles,
// the profile/<name> rows of the Claude picker). `list` reads both,
// `on|off` switch the automatic layer, `slots add|set|rm|repoint` edit slot
// profiles, and `import` copies a session machine's files in once. Every edit
// goes through slotedit.Apply (lock, comment-preserving edit, backup into
// the home's backups, atomic write) with the file's mtime taken when the
// command read it, so an edit that raced another one is refused.
package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/ohanaverse/local-ai-setup/wt/internal/agentcaps"
	"github.com/ohanaverse/local-ai-setup/wt/internal/cli"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profileadmin"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profilehome"
	"github.com/ohanaverse/local-ai-setup/wt/internal/profiles"
	"github.com/ohanaverse/local-ai-setup/wt/internal/slotedit"
	"github.com/ohanaverse/local-ai-setup/wt/internal/windows"
	"github.com/spf13/cobra"
)

// profileStill is what a refused profile edit says is still true.
const profileStill = "nothing was changed"

// importStill is what a refused import says is still true.
const importStill = "nothing was imported"

func profileCmd(h *host) *cobra.Command {
	c := &cobra.Command{
		Use:   "profile",
		Short: "List, switch, edit and import the profiles every session pulls from this host",
		Long: "The wt-model home holds the one copy of the two profile files that every\n" +
			"session with a model server pulls when it launches: profiles.toml\n" +
			"(automatic profiles, applied to a launch that matches an agent and a\n" +
			"location, provider or model) and slot-profiles.toml (slot profiles, the\n" +
			"profile/<name> rows of the Claude model picker).\n\n" +
			"Every edit keeps the file's comments, backs the old file up into the home's\n" +
			"backups directory (the newest 20 are kept) and is refused when the file\n" +
			"changed while the command ran. `import` copies a session machine's files in\n" +
			"once; it never merges and never deletes the source.",
	}
	c.AddCommand(profileListCmd(), profileToggleCmd("on", true), profileToggleCmd("off", false), profileSlotsCmd(h), profileImportCmd(h))
	return c
}

// homePath is path, or a refusal when there is no config home to hold it.
func homePath(path string) (string, error) {
	if path == "" {
		return "", errors.New("there is no config home (HOME and XDG_CONFIG_HOME are unset); " + profileStill)
	}
	return path, nil
}

// applyHostEdit runs edit on path through slotedit.Apply, refusing when the
// file's mtime is no longer mtime, and prints the backup path (or
// "created PATH"). It returns the backup path.
func applyHostEdit(w io.Writer, path string, mtime time.Time, edit func([]byte) ([]byte, error), o slotedit.Options) (string, error) {
	o.ExpectMTime = mtime
	backup, err := slotedit.Apply(path, edit, o)
	if errors.Is(err, slotedit.ErrChanged) {
		return "", fmt.Errorf("%s changed while this command ran (another edit, or the Profiles tab); %s: run the command again", path, profileStill)
	}
	if err != nil {
		return "", fmt.Errorf("%w; %s", err, profileStill)
	}
	if backup == "" {
		fmt.Fprintf(w, "created %s\n", path)
	} else {
		fmt.Fprintf(w, "backup: %s\n", backup)
	}
	return backup, nil
}

// matchValue is an automatic profile's match condition as `wt profile list`
// shows it.
func matchValue(p profiles.Profile) string {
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

// writeAutoList prints the automatic-profile section of `profile list` from
// text, the host file's bytes. A file that does not parse is the error.
func writeAutoList(w io.Writer, text string) error {
	store, err := profiles.ParseStore([]byte(text))
	if err != nil {
		fmt.Fprintf(w, "automatic profiles: %s\n", cli.VisibleID(err.Error()))
		return err
	}
	state := map[bool]string{true: "on", false: "off"}[store.Enabled]
	fmt.Fprintf(w, "automatic profiles: %s\n", state)
	if len(store.Profiles) == 0 {
		fmt.Fprintln(w, "  (none defined)")
		return nil
	}
	for _, p := range store.Profiles {
		fmt.Fprintf(w, "  %s: match=%s %s\n", cli.VisibleID(p.Agent), cli.VisibleID(p.Match), cli.VisibleID(matchValue(p)))
	}
	if verr := profiles.Validate(store, agentcaps.ProfileMechanisms, agentcaps.RequiredMechanism); verr != nil {
		fmt.Fprintf(w, "  warning: failed validation, so sessions apply no automatic profile: %s\n", cli.VisibleID(verr.Error()))
	}
	return nil
}

// writeSlotList prints the slot-profile section of `profile list` from text,
// the host file's bytes, judged by the agents' slot tables (agentcaps). A
// file that does not parse is the error.
func writeSlotList(w io.Writer, text string) error {
	store, err := profiles.ParseSlots([]byte(text))
	if err != nil {
		fmt.Fprintf(w, "slot profiles: %s\n", cli.VisibleID(err.Error()))
		return err
	}
	checks := profiles.ValidateSlots(store, agentcaps.SlotDrivers())
	if len(checks) == 0 {
		fmt.Fprintln(w, "slot profiles: (none defined)")
	} else {
		fmt.Fprintln(w, "slot profiles:")
	}
	for _, c := range checks {
		switch {
		case !c.Usable:
			fmt.Fprintf(w, "  %s: error: %s\n", c.Label(), cli.VisibleID(fmt.Sprint(c.Err)))
		case c.Err != nil:
			fmt.Fprintf(w, "  %s: %s error: %s\n", cli.VisibleID(c.Profile.Agent), cli.VisibleID(c.Label()), cli.VisibleID(c.Err.Error()))
		default:
			ctx := ""
			if c.Profile.Context > 0 {
				ctx = ", context " + windows.Short(c.Profile.Context)
			}
			fmt.Fprintf(w, "  %s: %s ok%s\n", cli.VisibleID(c.Profile.Agent), cli.VisibleID(c.Label()), ctx)
		}
	}
	for _, key := range store.Unknown {
		fmt.Fprintf(w, "  warning: unknown key %s (ignored)\n", cli.VisibleID(key))
	}
	return nil
}

// writeHostSlotList re-reads the host slot file and prints its section.
func writeHostSlotList(w io.Writer) error {
	return writeSlotList(w, profilehome.Read().Slots)
}

func profileListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the automatic and slot profiles in the wt-model home",
		Long: "Print both profile files of the wt-model home: whether automatic profiles\n" +
			"are on and each one's agent and match, then each slot profile with its\n" +
			"verdict (ok, or the error that keeps sessions from offering it). A file\n" +
			"that cannot be read or is not valid TOML is named on stderr.\n\n" +
			"Exit 0 means both files were listed; exit 1 means one did not parse.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			doc := profilehome.Read()
			for _, p := range doc.Problems {
				fmt.Fprintf(cmd.ErrOrStderr(), "wt-model: warning: %s\n", cli.VisibleID(p))
			}
			aerr := writeAutoList(out, doc.Automatic)
			serr := writeSlotList(out, doc.Slots)
			switch {
			case aerr != nil:
				return fmt.Errorf("%s: %w", profilehome.AutoPath(), aerr)
			case serr != nil:
				return fmt.Errorf("%s: %w", profilehome.SlotPath(), serr)
			}
			return nil
		},
	}
}

func profileToggleCmd(use string, on bool) *cobra.Command {
	verb := map[bool]string{true: "Switch automatic profiles on", false: "Switch automatic profiles off"}[on]
	return &cobra.Command{
		Use:   use,
		Short: verb + " for every session",
		Long: verb + " for every session that pulls profiles from this host:\n" +
			"the `enabled` line of the wt-model home's profiles.toml is written in place\n" +
			"(the file is created when there is none), comments kept, the old file\n" +
			"backed up. A session switches them off for one run with WT_PROFILES=off.\n\n" +
			"Exit 0 means the line was written; exit 1 means nothing was changed.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path, err := homePath(profilehome.AutoPath())
			if err != nil {
				return err
			}
			mtime, err := profileadmin.MTime(path)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if _, err := applyHostEdit(out, path, mtime, func(src []byte) ([]byte, error) {
				return slotedit.SetEnabled(src, on)
			}, slotedit.Options{Auto: true, CheckAuto: profileadmin.CheckAuto}); err != nil {
				return err
			}
			fmt.Fprintf(out, "profiles: %s\n", use)
			return nil
		},
	}
}

// profileSlotAgent is the agent `profile slots add` writes profiles for.
const profileSlotAgent = agentcaps.ClaudeAgent

func profileSlotsCmd(h *host) *cobra.Command {
	c := &cobra.Command{
		Use:   "slots",
		Short: "Add, change, remove and repoint slot profiles in the wt-model home",
		Long: "Edit slot-profiles.toml in the wt-model home, the copy every session pulls.\n" +
			"A slot must name a model or an alias of this host's registry. An edit that\n" +
			"would leave a profile unusable is refused; the old file is backed up first.\n\n" +
			"Exit 0 means the file was written (or, for repoint, needed no change);\n" +
			"exit 1 means nothing was changed.",
	}
	c.AddCommand(profileSlotsAddCmd(h), profileSlotsSetCmd(h), profileSlotsRepointCmd(h), profileSlotsRmCmd())
	return c
}

// hostSlotOptions is the Apply options of a host add or set: the model ids
// are the host registry's models and aliases, read directly (no model
// server is asked), and target must be usable afterwards.
func hostSlotOptions(h *host, target string) (slotedit.Options, error) {
	cfg, err := h.hostConfig()
	if err != nil {
		return slotedit.Options{}, fmt.Errorf("%w; %s", config.ConfigError(err), profileStill)
	}
	return profileadmin.SlotEditOptions(profileadmin.ModelIDs(cfg), target), nil
}

// runHostSlotEdit applies edit to the host slot file and prints the slot
// section afterwards.
func runHostSlotEdit(w io.Writer, edit func([]byte) ([]byte, error), o slotedit.Options) error {
	path, err := homePath(profilehome.SlotPath())
	if err != nil {
		return err
	}
	mtime, err := profileadmin.MTime(path)
	if err != nil {
		return err
	}
	if _, err := applyHostEdit(w, path, mtime, edit, o); err != nil {
		return err
	}
	return writeHostSlotList(w)
}

func profileSlotsAddCmd(h *host) *cobra.Command {
	var slotFlags, envFlags []string
	var def, comment string
	var ctxTokens int
	c := &cobra.Command{
		Use:     "add <name>",
		Short:   "Add a slot profile for claude",
		Example: "  wt-model profile slots add fast --slot sonnet=ollama/qwen3.8:27b --slot haiku=alias/small --comment \"local pair\"",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if !profiles.SlotNameOK(name) {
				return fmt.Errorf("profile name %q: use lowercase letters, digits and hyphens, starting with a letter or digit", name)
			}
			d := agentcaps.SlotDrivers()
			slots, err := slotedit.ParseSlotFlags(d, profileSlotAgent, slotFlags)
			if err != nil {
				return err
			}
			env, err := slotedit.ParseEnvFlags("env", envFlags)
			if err != nil {
				return err
			}
			if ctxTokens < 0 {
				return fmt.Errorf("--context %d: use a token count, or leave it out to derive the window", ctxTokens)
			}
			o, err := hostSlotOptions(h, name)
			if err != nil {
				return err
			}
			p := profiles.SlotProfile{Name: name, Agent: profileSlotAgent, Default: def, Slots: slots, Context: ctxTokens}
			if len(env) > 0 {
				p.Env = env
			}
			return runHostSlotEdit(cmd.OutOrStdout(), func(src []byte) ([]byte, error) {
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

func profileSlotsSetCmd(h *host) *cobra.Command {
	var slotFlags, envFlags, unsetFlags []string
	var def string
	var ctxTokens int
	c := &cobra.Command{
		Use:     "set <name>",
		Short:   "Change slots, default, env or context of a slot profile",
		Example: "  wt-model profile slots set fast --slot opus=alias/main --unset-env MAX_THINKING_TOKENS",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			slots, err := slotedit.ParseSlotFlags(agentcaps.SlotDrivers(), profileSlotAgent, slotFlags)
			if err != nil {
				return err
			}
			env, err := slotedit.ParseEnvFlags("env", envFlags)
			if err != nil {
				return err
			}
			var defP *string
			var ctxP *int
			if cmd.Flags().Changed("default") {
				defP = &def
			}
			if cmd.Flags().Changed("context") {
				ctxP = &ctxTokens
			}
			patch, err := slotedit.NewPatch(slots, env, unsetFlags, defP, ctxP)
			if err != nil {
				return err
			}
			o, err := hostSlotOptions(h, name)
			if err != nil {
				return err
			}
			return runHostSlotEdit(cmd.OutOrStdout(), func(src []byte) ([]byte, error) {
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

func profileSlotsRmCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rm <name>",
		Short: "Remove a slot profile",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			return runHostSlotEdit(cmd.OutOrStdout(), func(src []byte) ([]byte, error) {
				return slotedit.Remove(src, name)
			}, profileadmin.SlotRemoveOptions())
		},
	}
}

func profileSlotsRepointCmd(h *host) *cobra.Command {
	var dryRun bool
	c := &cobra.Command{
		Use:   "repoint <alias/old> <alias/new>",
		Short: "Move every slot profile from a renamed alias to its new id",
		Long: "Rewrite every slot value (and env value that names a model, as\n" +
			"REMEMBER_MODEL does) that equals <alias/old> to <alias/new>, in every profile\n" +
			"of the wt-model home's slot-profiles.toml, in one locked, backed-up write.\n" +
			"Run it after `wt-model alias rename`; the old id keeps working as a redirect\n" +
			"until `wt-model alias rm --finished` removes it. It prints the profiles it\n" +
			"changed, and `no change` when none use <alias/old>, so a second run is\n" +
			"harmless.\n\n" +
			"<alias/new> must be an alias in the registry and not itself a redirect.\n\n" +
			"Flags:\n" +
			"  --dry-run   name the profiles that would change and write nothing",
		Example: "  wt-model profile slots repoint alias/sonnet-main alias/main --dry-run\n" +
			"  wt-model profile slots repoint alias/sonnet-main alias/main",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runHostRepoint(cmd.OutOrStdout(), h, args[0], args[1], dryRun)
		},
	}
	c.Flags().BoolVar(&dryRun, "dry-run", false, "name the profiles that would change and write nothing")
	return c
}

// runHostRepoint is `wt-model profile slots repoint`: the session command's
// checks, with the new id looked up in the host registry.
func runHostRepoint(w io.Writer, h *host, from, to string, dryRun bool) error {
	for _, id := range []string{from, to} {
		if !strings.HasPrefix(id, config.AliasIDPrefix) {
			return fmt.Errorf("%q is not an alias id (alias/<name>); repoint moves a renamed alias, `wt-model profile slots set` changes a slot to any other model", id)
		}
	}
	if from == to {
		return fmt.Errorf("%q is both the old and the new id; nothing to repoint", from)
	}
	path, err := homePath(profilehome.SlotPath())
	if err != nil {
		return err
	}
	mtime, err := profileadmin.MTime(path)
	if err != nil {
		return err
	}
	src, rerr := os.ReadFile(path)
	if rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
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
	cfg, err := h.hostConfig()
	if err != nil {
		return fmt.Errorf("%w; %s", config.ConfigError(err), profileStill)
	}
	a, ok := cfg.AliasByID(to)
	switch {
	case !ok:
		return fmt.Errorf("%s is not an alias in the registry (`wt-model alias list`); %s", cli.VisibleID(to), profileStill)
	case a.RedirectTo != "":
		return fmt.Errorf("%s is itself a redirect to %s; repoint to %s. Nothing was changed", cli.VisibleID(to), cli.VisibleID(a.RedirectTo), cli.VisibleID(a.RedirectTo))
	}
	if dryRun {
		fmt.Fprintf(w, "would repoint %s -> %s in: %s\ndry run: nothing was changed\n", cli.VisibleID(from), cli.VisibleID(to), strings.Join(changed, ", "))
		return nil
	}
	var done []string
	if _, err := applyHostEdit(w, path, mtime, func(b []byte) ([]byte, error) {
		out, names, err := slotedit.Repoint(b, from, to)
		done = names
		return out, err
	}, profileadmin.SlotRemoveOptions()); err != nil {
		return err
	}
	fmt.Fprintf(w, "repointed %s -> %s in: %s\n", cli.VisibleID(from), cli.VisibleID(to), strings.Join(done, ", "))
	return writeHostSlotList(w)
}

// importFile is one file `profile import` copies: its source, its target in
// the wt-model home, and the source's bytes and mode.
type importFile struct {
	src, dst string
	data     []byte
	replaces bool // the target exists (only with --force)
}

// importMode is the mode an imported host file is written with, whatever
// the source's: profile env can carry tokens, and slotedit.Apply keeps a
// file's mode on every later edit.
const importMode os.FileMode = 0o600

func profileImportCmd(h *host) *cobra.Command {
	var from string
	var dryRun, yes, force bool
	c := &cobra.Command{
		Use:   "import [--from DIR] [--dry-run] [--yes] [--force]",
		Short: "Copy a session machine's profile files into the wt-model home, once",
		Long: "Copy profiles.toml and slot-profiles.toml from the session side\n" +
			"(~/.config/agent-wt/, or --from DIR) into the wt-model home, where every\n" +
			"session pulls them from. A file missing from the source is skipped.\n\n" +
			"It never merges: a target that already exists is refused, unless --force\n" +
			"replaces it after backing it up into the home's backups. With two machines\n" +
			"whose files differ, choose the copy with --from. It checks only that each\n" +
			"source file is valid TOML; one that is not stops the whole import. The\n" +
			"source files are never changed or deleted.\n\n" +
			"--dry-run prints the copies and writes nothing. Without --yes it asks on\n" +
			"the terminal; with no terminal and no --yes it exits 3.\n\n" +
			"Exit 0 means the files were copied (or the dry run printed); exit 1 means\n" +
			"the import was refused or failed; exit 3 means approval was missing.",
		Example: "  wt-model profile import --dry-run\n" +
			"  wt-model profile import --yes\n" +
			"  wt-model profile import --from /Volumes/laptop/.config/agent-wt --force --yes",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return h.runProfileImport(cmd.OutOrStdout(), from, dryRun, yes, force)
		},
	}
	c.Flags().StringVar(&from, "from", "", "directory holding the files (default: the session-side ~/.config/agent-wt)")
	c.Flags().BoolVar(&dryRun, "dry-run", false, "print the copies and write nothing")
	c.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation")
	c.Flags().BoolVar(&force, "force", false, "replace a target that exists, after backing it up")
	return c
}

// runProfileImport is `wt-model profile import`: plan every copy, refuse
// before anything is written, then (unless a dry run) ask and copy.
func (h *host) runProfileImport(w io.Writer, from string, dryRun, yes, force bool) error {
	dir := from
	if dir == "" {
		dir = config.Dir()
	}
	plan, err := planImport(dir, force)
	if err != nil {
		return err
	}
	for _, f := range plan {
		line := fmt.Sprintf("copy %s -> %s", f.src, f.dst)
		if f.replaces {
			line += " (replaces it; the old file is backed up first)"
		}
		fmt.Fprintln(w, line)
	}
	if dryRun {
		fmt.Fprintln(w, "dry run: nothing was changed")
		return nil
	}
	if !yes {
		ok, err := h.confirmProfileImport(fmt.Sprintf("Copy %d profile file(s) into the wt-model home?", len(plan)))
		if err != nil {
			return cli.NoTerminalRefusal(err, "--yes", importStill)
		}
		if !ok {
			return cli.Declined(importStill)
		}
	}
	for i, f := range plan {
		backup, err := writeImport(f, force)
		if err != nil {
			if i > 0 {
				return fmt.Errorf("%s: %w (the files before it were imported)", f.dst, err)
			}
			return fmt.Errorf("%s: %w; %s", f.dst, err, importStill)
		}
		if backup != "" {
			fmt.Fprintf(w, "backup: %s\n", backup)
		}
		fmt.Fprintf(w, "imported %s\n", f.dst)
	}
	fmt.Fprintf(w, "the source files in %s were left in place; sessions with a model server no longer read them\n", dir)
	return nil
}

// planImport reads the two source files in dir and judges every copy: a
// source that is not valid TOML, and a target that exists without force,
// refuse the whole import. Missing sources are skipped; none at all is a
// refusal.
func planImport(dir string, force bool) ([]importFile, error) {
	pairs := []struct{ name, dst string }{
		{"profiles.toml", profilehome.AutoPath()},
		{"slot-profiles.toml", profilehome.SlotPath()},
	}
	var plan []importFile
	for _, p := range pairs {
		if p.dst == "" {
			return nil, errors.New("there is no config home (HOME and XDG_CONFIG_HOME are unset); " + importStill)
		}
		src := filepath.Join(dir, p.name)
		st, err := os.Stat(src)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("%w; %s", err, importStill)
		}
		// Only a regular file is read (a symlink to one included: Stat
		// follows it): a FIFO or a device would block the read or never end.
		if !st.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is not a regular file; %s", src, importStill)
		}
		data, err := os.ReadFile(src)
		if err != nil {
			return nil, fmt.Errorf("%w; %s", err, importStill)
		}
		var v map[string]any
		if _, err := toml.Decode(string(data), &v); err != nil {
			return nil, fmt.Errorf("%s: not valid TOML: %v; %s", src, err, importStill)
		}
		_, derr := os.Stat(p.dst)
		exists := derr == nil
		if derr != nil && !errors.Is(derr, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w; %s", derr, importStill)
		}
		if exists && !force {
			return nil, fmt.Errorf("%s already exists: pass --force to replace it (it is backed up first); %s", p.dst, importStill)
		}
		plan = append(plan, importFile{src: src, dst: p.dst, data: data, replaces: exists})
	}
	if len(plan) == 0 {
		return nil, fmt.Errorf("nothing to import: neither profiles.toml nor slot-profiles.toml is in %s", dir)
	}
	return plan, nil
}

// writeImport copies f under the target's lock: an existing target is
// backed up first (only with force; one created since the plan is refused
// without it) and the bytes land atomically with mode 0600 (importMode).
func writeImport(f importFile, force bool) (backup string, err error) {
	err = config.WithFileLock(f.dst+".lock", func() error {
		_, serr := os.Stat(f.dst)
		if serr != nil && !errors.Is(serr, fs.ErrNotExist) {
			return serr
		}
		if serr == nil {
			if !force {
				return errors.New("it was created while the import ran; pass --force to replace it")
			}
			b, berr := profilehome.Backup(f.dst)
			if berr != nil {
				return berr
			}
			backup = b
		}
		return config.WriteFileAtomic(f.dst, f.data, importMode)
	})
	return backup, err
}
