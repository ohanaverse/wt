package main

import (
	"errors"
	"net"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/litellm"
	"github.com/ohanaverse/local-ai-setup/wt/internal/localmodels"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modeleditor"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelmode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelsetup"
	"github.com/ohanaverse/local-ai-setup/wt/internal/servestate"
	"github.com/spf13/cobra"
)

// setupCmd is `wt-model setup`: it opens the Models screen on its Setup tab
// (this machine's LaunchAgent, token file and LiteLLM key), which needs a
// terminal. It runs the same runModelEditor as `wt-model model`, so a Models
// edit made after switching tabs still gets its one route sync.
//
// --listen fills the tab's listen field; --allow-non-loopback is the
// separate acknowledgement a local plan needs to listen on 0.0.0.0:<port>
// (VMs that reach the host on bridges whose address changes).
// A --listen that is not loopback without it exits 1 before the screen
// opens; the plan itself still refuses any address the flags let through
// that it does not accept (modelsetup.BuildPlan).
func setupCmd(h *host, rec servestate.Store) *cobra.Command {
	var preset setupPreset
	c := &cobra.Command{
		Use:          "setup",
		Short:        "Set up wt-model on this machine (LaunchAgent, token file, LiteLLM key)",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// The plan trims the listen address it is given, so the checks
			// and the tab's field see the same text.
			preset.listen = strings.TrimSpace(preset.listen)
			if err := preset.check(); err != nil {
				return err
			}
			if !h.stdinTTY() {
				return errors.New("wt-model setup needs a terminal to open the Setup tab")
			}
			return runModelEditor(cmd.OutOrStdout(), cmd.ErrOrStderr(), h, rec, modeleditor.TabSetup, preset)
		},
	}
	c.Flags().StringVar(&preset.listen, "listen", "", "listen address the Setup tab's listen field starts with (default: the LaunchAgent's, else "+modelsetup.DefaultListen+")")
	c.Flags().BoolVar(&preset.allowNonLoopback, "allow-non-loopback", false, "let a local plan listen on 0.0.0.0:<port>, every interface; the token is then the only authenticator and a firewall must restrict the port")
	return c
}

// setupPreset is what `wt-model setup`'s flags hand the Setup tab: the
// listen field's first value and the non-loopback acknowledgement. The zero
// value is bare `wt-model setup`.
type setupPreset struct {
	listen           string
	allowNonLoopback bool
}

// check refuses, before the screen opens, a --listen that is not loopback
// without --allow-non-loopback, and with it any address the plan would
// refuse at `a` (all but 0.0.0.0), in the plan's own words
// (modelsetup.WildcardOnlyRefusal). An address it cannot split is left to
// the plan's own refusal; one holding an '@' is refused here without being
// echoed (modelmode.CredentialsReason).
func (p setupPreset) check() error {
	if strings.Contains(p.listen, "@") {
		return errors.New(modelmode.CredentialsReason("--listen"))
	}
	host, _, err := net.SplitHostPort(p.listen)
	switch {
	case p.listen == "" || err != nil || modelsetup.LoopbackListenHost(host):
		return nil
	case !p.allowNonLoopback:
		return errors.New("--listen " + p.listen + " is not loopback: add " + modelsetup.AllowNonLoopbackFlag +
			" to listen there (the plan then says who can reach it); nothing was changed")
	case host != modelsetup.WildcardHost:
		return errors.New(modelsetup.WildcardOnlyRefusal(p.listen, host))
	}
	return nil
}

// setupEnv is the Setup tab's machine: modelsetup's real one, with the
// routes check asking what a sync would write now through the host's
// probeInventory seam (read at call time, so a test's stub is the one used),
// the database's routes included through the adminFor seam.
func (h *host) setupEnv() modelsetup.Env {
	env := modelsetup.DefaultEnv()
	env.DesiredRoutes = litellm.DesiredRouteIDsFor(func(c *config.Config) localmodels.Snapshot {
		return h.probeInventory(c)
	}, func(c *config.Config) *litellm.AdminClient { return h.adminFor(c) })
	env.Shield = realShield
	if env.Record == (servestate.Store{}) {
		env.Record = servestate.Default()
	}
	return env
}

// realShield holds off the signals that would end this process while a
// reload runs (the reload may stop the very session that issued it): it
// notifies a buffered channel, drained by a goroutine, for SIGINT, SIGTERM,
// SIGHUP and SIGPIPE, so none of them takes its default action. The returned
// release stops the notification and the goroutine, once however often it is
// called.
func realShield() func() {
	ch := make(chan os.Signal, 8)
	done := make(chan struct{})
	signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGPIPE)
	go func() {
		for {
			select {
			case <-ch:
			case <-done:
				return
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			signal.Stop(ch)
			close(done)
		})
	}
}
