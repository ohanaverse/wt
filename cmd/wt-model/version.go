package main

import (
	"encoding/json"
	"fmt"

	"github.com/ohanaverse/local-ai-setup/wt/internal/buildinfo"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/spf13/cobra"
)

// versionCmd is `wt-model version [--json]`: this binary's build and the
// client-server compatibility epoch it reports in its ping.
func versionCmd() *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "version",
		Short: "Show this binary's build and compatibility epoch",
		Long: "Print this wt-model's build and the client-server compatibility epoch its\n" +
			"ping reports. --json prints {\"version\":1,\"build\":{version,commit,built},\"epoch\":N}.",
		Example: "  wt-model version\n  wt-model version --json",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			b := buildinfo.Current()
			out := cmd.OutOrStdout()
			if asJSON {
				doc := struct {
					Version int `json:"version"`
					Build   struct {
						Version string `json:"version"`
						Commit  string `json:"commit"`
						Built   string `json:"built"`
					} `json:"build"`
					Epoch int `json:"epoch"`
				}{Version: 1, Epoch: modelapi.ClientServerEpoch}
				doc.Build.Version, doc.Build.Commit, doc.Build.Built = b.Version, b.Commit, b.Built
				buf, err := json.MarshalIndent(doc, "", "  ")
				if err != nil {
					return err
				}
				_, err = fmt.Fprintln(out, string(buf))
				return err
			}
			fmt.Fprintf(out, "wt-model %s\nclient-server epoch %d\n", b.String(), modelapi.ClientServerEpoch)
			return nil
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print the result as one JSON document")
	return c
}
