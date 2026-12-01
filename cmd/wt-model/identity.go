// wt-model identity — the identity catalog: which registry model rows are the
// same underlying model, kept as reviewed claims with evidence. The shipped
// catalog is embedded; the user's own claims live in an overlay file in the
// wt-model home. list, resolve and suggest only read; add writes the overlay.
package main

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/ohanaverse/local-ai-setup/wt/internal/cli"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/exitcode"
	"github.com/ohanaverse/local-ai-setup/wt/internal/identity"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modeladmin"
	"github.com/spf13/cobra"
)

// identityListSchema and identitySuggestSchema are the schema numbers of the
// two JSON documents (identity-list.sample.json, identity-suggest.sample.json),
// which change apart from the catalog file's own identity.Schema.
const (
	identityListSchema    = 1
	identitySuggestSchema = 1
)

// identityListJSON is `wt-model identity list --json`'s one document
// (docs/contracts/identity-list.sample.json). Every key is always written: a
// string is "" and an array is [] when there is nothing to say.
type identityListJSON struct {
	Schema         int            `json:"schema"`
	CatalogVersion string         `json:"catalog_version"`
	Overlay        string         `json:"overlay"`
	Identities     []identityJSON `json:"identities"`
	Notes          []string       `json:"notes"`
}

type identityJSON struct {
	IdentityName   string            `json:"identity_name"`
	IdentityFamily string            `json:"identity_family"`
	Vendor         string            `json:"vendor"`
	ModelsDevKey   string            `json:"models_dev_key"`
	Supersedes     []string          `json:"supersedes"`
	CheckedOn      string            `json:"checked_on"`
	Evidence       string            `json:"evidence"`
	Source         string            `json:"source"`
	Rows           []identityRowJSON `json:"rows"`
}

type identityRowJSON struct {
	ProviderID string `json:"provider_id"`
	ModelName  string `json:"model_name"`
	Build      string `json:"build"`
}

// identityResolveJSON is `identity resolve --json`'s document, printed for a
// hit and for a miss (empty identity strings).
type identityResolveJSON struct {
	ProviderID     string `json:"provider_id"`
	ModelName      string `json:"model_name"`
	Matched        bool   `json:"matched"`
	IdentityName   string `json:"identity_name"`
	IdentityFamily string `json:"identity_family"`
}

// identitySuggestJSON is `identity suggest --json`'s document
// (docs/contracts/identity-suggest.sample.json): one entry per unmatched row,
// identity_name "" when there is no proposal, and the catalog's notes. Both
// arrays are always written.
type identitySuggestJSON struct {
	Schema      int                      `json:"schema"`
	Suggestions []identitySuggestionJSON `json:"suggestions"`
	Notes       []string                 `json:"notes"`
}

type identitySuggestionJSON struct {
	ProviderID   string `json:"provider_id"`
	ModelName    string `json:"model_name"`
	IdentityName string `json:"identity_name"`
}

func identityCmd(h *host) *cobra.Command {
	c := &cobra.Command{
		Use:   "identity",
		Short: "List, resolve, add and suggest model identities (which registry rows are the same model)",
		Long: "An identity is one underlying model, with the registry rows that serve it\n" +
			"(an omlx build, an ollama tag, an OpenRouter id) and the evidence that they\n" +
			"are the same. The catalog is the shipped one merged with the overlay file\n" +
			"identity.toml in the wt-model home. Matching is exact: a row belongs to an\n" +
			"identity only when the catalog lists that provider id and model name.\n\n" +
			"The registry itself is never touched: no key is added to registry.toml, and\n" +
			"`wt-model model add` does not consult the catalog.",
	}
	c.AddCommand(identityListCmd(h), identityResolveCmd(h), identityAddCmd(h), identitySuggestCmd(h))
	return c
}

// printIdentityNotes writes the catalog's notes to errOut, one per line, as
// `wt-model: note: <note>` (style guide N1 and M4). A note already carries its
// own "identity:" package label (M3), so a line reads
// `wt-model: note: identity: overlay PATH: entry "x": ...`.
func printIdentityNotes(errOut io.Writer, notes []string) {
	for _, n := range notes {
		// Overlay text (a path, an entry name) is untrusted: a newline would
		// leave a line without the prefix, an escape would reach the terminal.
		fmt.Fprintf(errOut, "wt-model: note: %s\n", cli.VisibleID(n))
	}
}

// splitIdentityRow splits "<provider_id>/<model_name>" on the first slash
// only: a provider id never holds one, a model name may.
func splitIdentityRow(arg string) (providerID, modelName string, err error) {
	providerID, modelName, ok := strings.Cut(arg, "/")
	if !ok || providerID == "" || modelName == "" {
		return "", "", fmt.Errorf("%q is not a registry row: write it <provider_id>/<model_name>", arg)
	}
	return providerID, modelName, nil
}

func identityListCmd(h *host) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "list",
		Short: "List every identity in the catalog",
		Long: "List the catalog's identities, one line each:\n\n" +
			"  NAME    the identity_name\n" +
			"  FAMILY  the identity_family\n" +
			"  ROWS    how many registry rows the catalog lists for it\n" +
			"  SOURCE  shipped, overlay, or shipped+overlay (the overlay added rows to a\n" +
			"          shipped identity)\n\n" +
			"A problem found while reading the catalog (an overlay entry that was\n" +
			"dropped, an unreadable overlay) is one line on stderr and never stops the\n" +
			"listing; with --json the lines ride in the document's notes[] instead. With\n" +
			"no config home there is no overlay and the shipped catalog\n" +
			"is listed alone.\n\n" +
			"--json prints one document (docs/contracts/identity-list.sample.json) with\n" +
			"every row, the evidence and the notes.\n\n" +
			"Exit 0 means the catalog was listed.",
		Example:      "  wt-model identity list\n  wt-model identity list --json",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			loaded := h.identityLoad()
			entries := loaded.Catalog.Entries()
			out := cmd.OutOrStdout()
			if asJSON {
				doc := identityListJSON{
					Schema: identityListSchema, CatalogVersion: loaded.Catalog.Version, Overlay: loaded.OverlayPath,
					Identities: []identityJSON{}, Notes: append([]string{}, loaded.Notes...),
				}
				for _, e := range entries {
					j := identityJSON{
						IdentityName: e.Name, IdentityFamily: e.Family, Vendor: e.Vendor, ModelsDevKey: e.ModelsDevKey,
						Supersedes: append([]string{}, e.Supersedes...), CheckedOn: e.CheckedOn, Evidence: e.Evidence,
						Source: e.Source, Rows: []identityRowJSON{},
					}
					for _, r := range e.Rows {
						j.Rows = append(j.Rows, identityRowJSON{ProviderID: r.ProviderID, ModelName: r.ModelName, Build: r.Build})
					}
					doc.Identities = append(doc.Identities, j)
				}
				return writeIndentedJSON(out, doc)
			}
			printIdentityNotes(cmd.ErrOrStderr(), loaded.Notes)
			if len(entries) == 0 {
				fmt.Fprintln(out, "no identities: the catalog is empty (`wt-model identity add` records one)")
				return nil
			}
			cols := []cli.PlainColumn{{Head: "NAME"}, {Head: "FAMILY"}, {Head: "ROWS", Right: true}, {Head: "SOURCE"}}
			rows := make([][]string, 0, len(entries))
			for _, e := range entries {
				rows = append(rows, []string{e.Name, e.Family, strconv.Itoa(len(e.Rows)), e.Source})
			}
			fmt.Fprint(out, cli.RenderPlainTable(cols, rows, h.stdoutWidth()))
			return nil
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print one JSON document (docs/contracts/identity-list.sample.json)")
	return c
}

func identityResolveCmd(h *host) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "resolve <provider_id>/<model_name>",
		Short: "Print the identity a registry row belongs to",
		Long: "Look up one registry row in the catalog and print its identity_name and\n" +
			"identity_family, two spaces apart. The argument is split at its first\n" +
			"slash only, so a model name that holds slashes (openrouter/anthropic/claude)\n" +
			"works. Matching is exact.\n\n" +
			"Exit 0 means the row has an identity. Exit 1 means it has none (one line\n" +
			"on stderr). With --json a well-formed argument prints the document either\n" +
			"way, with matched false and empty identity strings for a miss; a malformed\n" +
			"argument is a usage error and prints no document. A problem found while\n" +
			"reading the catalog is one line on stderr, with --json too.",
		Example:      "  wt-model identity resolve omlx/Qwen3.8-27B-8bit\n  wt-model identity resolve openrouter/anthropic/claude-sonnet-5.5 --json",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			providerID, modelName, err := splitIdentityRow(args[0])
			if err != nil {
				return err
			}
			loaded := h.identityLoad()
			printIdentityNotes(cmd.ErrOrStderr(), loaded.Notes)
			e, ok := loaded.Catalog.Resolve(providerID, modelName)
			out := cmd.OutOrStdout()
			if asJSON {
				doc := identityResolveJSON{ProviderID: providerID, ModelName: modelName, Matched: ok, IdentityName: e.Name, IdentityFamily: e.Family}
				if err := writeIndentedJSON(out, doc); err != nil {
					return err
				}
			} else if ok {
				fmt.Fprintf(out, "%s  %s\n", e.Name, e.Family)
			}
			if !ok {
				return exitcode.New(1, fmt.Errorf("%s/%s has no identity in the catalog", providerID, modelName), asJSON)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print one JSON document, for a miss too")
	return c
}

func identityAddCmd(h *host) *cobra.Command {
	var name, family, evidence string
	var dryRun bool
	c := &cobra.Command{
		Use:   "add <provider_id>/<model_name> --name NAME --evidence TEXT [--family FAMILY] [--dry-run]",
		Short: "Record that a registry row is a model of an identity, in the overlay file",
		Long: "Record one claim in the overlay file identity.toml of the wt-model home: this\n" +
			"registry row is (a build of) the identity NAME. A NAME the catalog does not\n" +
			"know becomes a new identity (its family is --family, else the name); a known\n" +
			"one gains the row and keeps its shipped family. --evidence says why the row\n" +
			"is this model; today's date is added to it and stamped as checked_on.\n\n" +
			"A row already listed under NAME changes nothing (the line says `already`).\n" +
			"A row another identity owns is refused, naming it. The file it replaces is\n" +
			"copied to the home's backups first. The shipped catalog is never written, and\n" +
			"neither is the registry.\n\n" +
			"--dry-run judges the claim the same way and prints what would change, taking\n" +
			"no lock and writing nothing. With no config home there is no overlay to\n" +
			"write, and the command refuses. An overlay the parser reports a problem in\n" +
			"(a dropped entry, an unknown key) is left as it is: fix it by hand first.\n" +
			"A problem found while reading the catalog is one line on stderr.\n\n" +
			"Exit 0 means the row was recorded, or already was. Exit 1 means it was\n" +
			"refused; nothing was written.",
		Example: "  wt-model identity add ollama/qwen3.8:27b --name qwen3.8-27b --evidence \"publisher model card lists the Q4 build as example-org/Qwen3.8-27B-GGUF, read 2026-11-29\"\n" +
			"  wt-model identity add ollama/example-coder:14b --name example-coder-14b --family example-coder --evidence \"vendor release page names the 14B weights, read 2026-11-29\" --dry-run",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			providerID, modelName, err := splitIdentityRow(args[0])
			if err != nil {
				return err
			}
			loaded := h.identityLoad()
			printIdentityNotes(cmd.ErrOrStderr(), loaded.Notes)
			res, err := identity.AddRow(loaded.OverlayPath, &loaded.Catalog, identity.AddInput{
				Name: name, Family: family, Evidence: evidence, Now: h.identityNow(), DryRun: dryRun,
				Row: identity.Row{ProviderID: providerID, ModelName: modelName},
			})
			if err != nil {
				return exitcode.New(1, err, false)
			}
			fmt.Fprintln(cmd.OutOrStdout(), identityAddLine(res, name, args[0], dryRun))
			return nil
		},
	}
	c.Flags().StringVar(&name, "name", "", "the identity_name the row belongs to (required)")
	c.Flags().StringVar(&family, "family", "", "the identity_family of a new identity (default: the name)")
	c.Flags().StringVar(&evidence, "evidence", "", "why this row is this model (required)")
	c.Flags().BoolVar(&dryRun, "dry-run", false, "print what would change and write nothing")
	for _, f := range []string{"name", "evidence"} {
		if err := c.MarkFlagRequired(f); err != nil {
			panic(err)
		}
	}
	return c
}

// identityAddLine is the one line `identity add` prints for res.
func identityAddLine(res identity.AddResult, name, row string, dryRun bool) string {
	if !res.Changed {
		return "already " + name
	}
	// verb is the past tense a real run prints, wouldVerb the dry run's.
	verb, wouldVerb, what := "added", "would add", "row "+row+" to identity "+name
	if res.Created {
		verb, wouldVerb, what = "created", "would create", "identity "+name+" with row "+row
	}
	if dryRun {
		verb = wouldVerb
	}
	line := verb + " " + what + " in " + res.Path
	if res.Backup != "" {
		line += " (previous file saved as " + res.Backup + ")"
	}
	return line
}

func identitySuggestCmd(h *host) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "suggest",
		Short: "Propose an identity for each registry row the catalog does not list",
		Long: "Read the registry (and what the local providers have) and, for every row the\n" +
			"catalog does not list, print `<provider_id>/<model_name>  -> <identity_name>`\n" +
			"when exactly one catalog identity has the same name once serving words (mlx,\n" +
			"4bit, cloud, ...) and punctuation are set aside, or `no proposal`. A\n" +
			"`native` row, and claude's `opusplan`, are never models of their own and are\n" +
			"left out.\n\n" +
			"A proposal is a hint, not a claim: nothing is applied. Check a row against\n" +
			"its model card, then record it with `wt-model identity add`.\n\n" +
			"--json prints one document (docs/contracts/identity-suggest.sample.json): a\n" +
			"suggestion per unmatched row, identity_name empty for no proposal, and the\n" +
			"catalog's notes. Exit 0 means the report was printed.",
		Example:      "  wt-model identity suggest\n  wt-model identity suggest --json",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// The load error only: this reads rows and writes nothing.
			cfg, loadErr := h.hostConfig()
			if loadErr != nil {
				return config.ConfigError(loadErr)
			}
			loaded := h.identityLoad()
			var unmatched []identity.Row
			for _, r := range modeladmin.Rows(cfg, h.probeInventory(cfg)) {
				if identity.NoIdentity(r.ProviderID, r.ModelName) {
					continue
				}
				if _, ok := loaded.Catalog.Resolve(r.ProviderID, r.ModelName); ok {
					continue
				}
				unmatched = append(unmatched, identity.Row{ProviderID: r.ProviderID, ModelName: r.ModelName})
			}
			proposed := map[identity.Row]string{}
			for _, s := range identity.Suggest(&loaded.Catalog, unmatched) {
				proposed[identity.Row{ProviderID: s.ProviderID, ModelName: s.ModelName}] = s.IdentityName
			}
			out := cmd.OutOrStdout()
			if asJSON {
				doc := identitySuggestJSON{Schema: identitySuggestSchema, Suggestions: []identitySuggestionJSON{}, Notes: append([]string{}, loaded.Notes...)}
				for _, r := range unmatched {
					doc.Suggestions = append(doc.Suggestions, identitySuggestionJSON{ProviderID: r.ProviderID, ModelName: r.ModelName, IdentityName: proposed[r]})
				}
				return writeIndentedJSON(out, doc)
			}
			printIdentityNotes(cmd.ErrOrStderr(), loaded.Notes)
			if len(unmatched) == 0 {
				fmt.Fprintln(out, "every registry row already has an identity, or is a native row")
				return nil
			}
			for _, r := range unmatched {
				if name, ok := proposed[r]; ok {
					fmt.Fprintf(out, "%s/%s  -> %s\n", r.ProviderID, r.ModelName, name)
				} else {
					fmt.Fprintf(out, "%s/%s  no proposal\n", r.ProviderID, r.ModelName)
				}
			}
			return nil
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print one JSON document")
	return c
}
