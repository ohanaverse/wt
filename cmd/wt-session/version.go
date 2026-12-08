package main

import (
	"context"
	"fmt"
	"io"

	"github.com/ohanaverse/local-ai-setup/wt/internal/buildinfo"
	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelclient"
	"github.com/ohanaverse/local-ai-setup/wt/internal/versioncheck"
	"github.com/spf13/cobra"
)

// versionBuild is a build in `wt version --json`.
type versionBuild struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
	Built   string `json:"built"`
}

// versionServer is the server's build and epoch in `wt version --json`.
type versionServer struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
	Epoch   int    `json:"epoch"`
}

// versionDoc is `wt version --json`.
type versionDoc struct {
	Version int            `json:"version"`
	Client  versionBuild   `json:"client"`
	Server  *versionServer `json:"server"`
	Result  string         `json:"result"`
	Message string         `json:"message"`
}

// versionResultName is the --json name of a comparison kind.
func versionResultName(k versioncheck.Kind) string {
	switch k {
	case versioncheck.Match:
		return "match"
	case versioncheck.BuildsDiffer:
		return "builds_differ"
	case versioncheck.EpochDiffers:
		return "epoch_differs"
	case versioncheck.NotReported:
		return "not_reported"
	}
	return "unknown"
}

// versionCmd is `wt version [--json]`: the client's build and, when a model
// server is configured, whether its build matches (see runVersion).
func versionCmd(a *app) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "version",
		Short: "Show this client's build and the model server's",
		Long: "Print this client's build, then ask the configured model server for its build\n" +
			"and say whether the two match. It asks the server's ping only: it starts no\n" +
			"client session and never opens the first-run mode screen. With no model\n" +
			"server (native mode, or no mode chosen) only the client line prints.\n" +
			"--json prints one document with a 'result' member (match, builds_differ,\n" +
			"epoch_differs, not_reported, unknown, no_server, unreachable).\n\n" +
			"Exit 0 whatever the comparison says, 1 when a configured server cannot be asked.",
		Example:       "  wt version\n  wt version --json",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runVersion(cmd.Context(), cmd.OutOrStdout(), a, asJSON)
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print the result as one JSON document")
	return c
}

func runVersion(ctx context.Context, out io.Writer, a *app, asJSON bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	local := buildinfo.Current()
	doc := versionDoc{Version: 1, Client: versionBuild{local.Version, local.Commit, local.Built}}
	finish := func(code int, err error) error {
		if asJSON {
			if werr := writeJSON(out, doc); werr != nil {
				return exitcode.New(2, werr, false)
			}
		}
		if err != nil {
			return exitcode.New(code, err, asJSON)
		}
		return nil
	}
	if !asJSON {
		fmt.Fprintln(out, "wt", local.String())
	}
	// buildModels, never ensureMode or openModels: an unset or native mode is
	// "no server", and nothing here may register with the server.
	ms, err := a.buildModels("")
	if err != nil {
		if modelclient.IsModeUnset(err) || modelclient.IsNativeMode(err) {
			doc.Result, doc.Message = "no_server", "no model server is configured"
			return finish(0, nil)
		}
		doc.Result, doc.Message = "unreachable", err.Error()
		return finish(1, err)
	}
	p, err := ms.client.Ping(ctx)
	if err != nil {
		err = pingHint(err, ms)
		doc.Result, doc.Message = "unreachable", err.Error()
		return finish(1, err)
	}
	r := versioncheck.Compare(local, p)
	msg := r.Describe()
	doc.Result, doc.Message = versionResultName(r.Kind), msg
	doc.Server = &versionServer{Version: p.Version, Commit: p.Commit, Epoch: p.Epoch}
	if !asJSON {
		fmt.Fprintln(out, msg)
	}
	return finish(0, nil)
}
