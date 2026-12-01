// wt-model model list — every registry model and every discovered local
// model, with live status. Read-only.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/ohanaverse/local-ai-setup/wt/internal/cli"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/identity"
	"github.com/ohanaverse/local-ai-setup/wt/internal/localmodels"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modeladmin"
	"github.com/ohanaverse/local-ai-setup/wt/internal/scores"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tuilayout"
	"github.com/spf13/cobra"
)

// modelListColumns are the text listing's columns. SIZE and PATH are the two
// a narrow terminal gives up (fitModelList).
var modelListColumns = []cli.PlainColumn{
	{Head: "MODEL"}, {Head: "FAMILY"}, {Head: "LOC"}, {Head: "STATUS"}, {Head: "RUNNING"},
	{Head: "SIZE", Right: true}, {Head: "PATH"},
}

func modelListCmd(h *host) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "list",
		Short: "List every registry model and every local model found on this machine",
		Long: "List every model in the registry, and every local model the providers have\n" +
			"that the registry does not (STATUS new), from one live probe.\n\n" +
			"  STATUS   ok       a cloud model, or local weights the probe found\n" +
			"           missing  a registered local model that is not on disk\n" +
			"           unknown  the provider could not be asked\n" +
			"           new      on disk or pulled, not in the registry\n" +
			"           -        an mlx_lm_server pairing (never enumerated)\n" +
			"  RUNNING  run, load (omlx is still loading it), blank, or ? (could not tell)\n\n" +
			"SIZE and PATH are shown when the terminal is wide enough for them; --json\n" +
			"always has them (size_bytes, path).\n\n" +
			"--json also gives each row identity_name and identity_family from the identity\n" +
			"catalog (`wt-model identity`), both \"\" for a row the catalog does not list;\n" +
			"the text listing says how many rows have none. A problem found while\n" +
			"reading the catalog is one line on stderr, with --json too.\n\n" +
			"The scores file the command read, and why it is empty when it is, are lines\n" +
			"on stderr as well, with --json too: `wt-model: note: scores: <problem> (read\n" +
			"<path>)`, then one `wt-model: note: scores: ...` line per note (an entry\n" +
			"dropped, a warning about the [scoring] table). A usable\n" +
			"file with nothing to say prints nothing. The path is WT_SCORES_FILE, else\n" +
			"[scoring] file in the wt-model home's config.toml, else scores.toml in the\n" +
			"local-ai config directory.\n\n" +
			"A model whose fetch or draft is malformed in the registry (not a table, or a\n" +
			"repo or local_path that is not a string) is still listed, with that value\n" +
			"read as absent; a line on stderr names the row and the problem, and --json\n" +
			"has the same in each model's \"malformed\" array. A cost.time_prices row that\n" +
			"breaks the registry's rules (an unknown timezone, a time that is not HH:MM)\n" +
			"is named the same way: the model picker does not apply such a row.\n\n" +
			"The model server's catalog as a client session sees it is `wt model list --server`, on the session machine.",
		Example:      "  wt-model model list\n  wt-model model list --json",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// The load error only: a registry with a gap in it (a model
			// whose provider has no row) is exactly what this list is for.
			cfg, loadErr := h.hostConfig()
			if loadErr != nil {
				return config.ConfigError(loadErr)
			}
			// One catalog read per run, not per row. Its notes go to stderr
			// in both modes, so --json's stdout stays the document alone.
			loaded := h.identityLoad()
			printIdentityNotes(cmd.ErrOrStderr(), loaded.Notes)
			// The scores file is read against the same catalog (one identity
			// read per run); what it says goes to stderr in both modes.
			printScoresNotes(cmd.ErrOrStderr(), h.scoresLoad(&loaded.Catalog))
			ids := identityLookup(loaded)
			return runModelListWith(cmd.OutOrStdout(), cmd.ErrOrStderr(), h.probeInventory, cfg, asJSON, h.stdoutWidth(), ids)
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "machine-readable output, with size_bytes and path for every row")
	return c
}

// realScoresLoad is the host's scoresLoad: the scores file against cat. The
// path is scores.Path over the home's [scoring] file, and the [scoring] table
// is read on every call (config.ScoringSettings), so an edit shows on the next
// listing, as it does on the next request of serve. config.ScoringFile drops
// the table's warnings; this reads the settings itself so that a value it
// refused is one note here (ruling R9): a warning, or a config.toml that does
// not parse (the error is value-free), each prefixed "scores: ", ahead of the
// file's own notes. Either way the default path takes over, as serve's does.
func realScoresLoad(cat *identity.Catalog) scores.Result {
	sh, warns, err := config.ScoringSettings()
	var pre []string
	if err != nil {
		pre = append(pre, "scores: "+err.Error()+"; the default scores file is used")
		sh = config.ScoringHome{}
	}
	for _, w := range warns {
		pre = append(pre, "scores: "+w)
	}
	res := scores.Load(scores.Path(sh.File), cat)
	if len(pre) > 0 {
		// A fresh slice: res.Notes may be the process cache's own.
		res.Notes = append(pre, res.Notes...)
	}
	return res
}

// printScoresNotes writes what the scores read has to say to errOut: one
// "wt-model: note: scores: <problem> (read <path>)" line when the file is
// unusable or the scorer's catalog_version disagrees (the path, which only
// this host command shows, is dropped with its parenthesis when empty; a
// "scores: " already in the problem is not doubled), then each note, behind
// the same "wt-model: note: " (style guide N1 and M4; a note already starts
// "scores: "). Every string goes through cli.VisibleID, so a control sequence in a file path or a scorer's text never
// reaches the terminal. A clean result prints nothing. Result.Notes is
// already bounded by the parser and is not bounded again.
func printScoresNotes(errOut io.Writer, res scores.Result) {
	if p := res.Info.Problem; p != "" {
		line := "wt-model: note: scores: " + strings.TrimPrefix(cli.VisibleID(p), "scores: ")
		if res.Path != "" {
			line += " (read " + cli.VisibleID(res.Path) + ")"
		}
		fmt.Fprintln(errOut, line)
	}
	for _, n := range res.Notes {
		fmt.Fprintln(errOut, "wt-model: note: "+cli.VisibleID(n))
	}
}

// modelListJSON is `wt-model model list --json`'s one document.
type modelListJSON struct {
	Registry string         `json:"registry"`
	Models   []modelListRow `json:"models"`
	// Providers is each probed provider family's probe status: ok, partial
	// (running state not known) or unreachable.
	Providers map[string]string `json:"providers"`
}

type modelListRow struct {
	ID         string `json:"id"`
	Family     string `json:"family"`
	ProviderID string `json:"provider_id"`
	ModelName  string `json:"model_name"`
	// IdentityName and IdentityFamily are the identity catalog's answer for
	// this row (wt-model identity), "" when the catalog does not list it.
	// Always written; the registry's free-form family above is unrelated.
	IdentityName   string   `json:"identity_name"`
	IdentityFamily string   `json:"identity_family"`
	Location       string   `json:"location"`
	Tags           []string `json:"tags"`
	Registered     bool     `json:"registered"`
	Status         string   `json:"status"`
	// Running is "run", "load", "" or "?", as the text table prints it.
	Running string `json:"running"`
	// SizeBytes and Path are null when wt does not know them.
	SizeBytes *int64  `json:"size_bytes"`
	Path      *string `json:"path"`
	Target    string  `json:"target,omitempty"`
	Draft     string  `json:"draft,omitempty"`
	// ServeArgs is the registry's serve_args for the row (mtplx): extra argv
	// wt appends to the spawn. Left out when the row has none.
	ServeArgs []string `json:"serve_args,omitempty"`
	// Malformed names each fetch or draft value the loader read as absent
	// (config.Model.Malformed). Always an array, empty when there is none.
	Malformed []string `json:"malformed"`
}

// identityLookup answers "which identity is this registry row" from a loaded
// catalog: the identity_name and identity_family, both "" for a row the
// catalog does not list.
func identityLookup(l identity.Loaded) func(providerID, modelName string) (name, family string) {
	cat := &l.Catalog
	return func(providerID, modelName string) (string, string) {
		e, ok := cat.Resolve(providerID, modelName)
		if !ok {
			return "", ""
		}
		return e.Name, e.Family
	}
}

// runModelList is runModelListWith with no identity catalog: both identity
// keys are "" and no note about rows without one is printed. Only tests call
// it; the command goes through runModelListWith with the host's catalog.
func runModelList(out, errOut io.Writer, probe func(*config.Config) localmodels.Snapshot, cfg *config.Config, asJSON bool, width int) error {
	return runModelListWith(out, errOut, probe, cfg, asJSON, width, nil)
}

// runModelListWith prints the listing for cfg from one round of probe (the
// host's probeInventory seam) at width (0: no limit). ids maps a row's
// provider id and model name to its identity (identityLookup); nil means no
// catalog.
func runModelListWith(out, errOut io.Writer, probe func(*config.Config) localmodels.Snapshot, cfg *config.Config, asJSON bool, width int, ids func(providerID, modelName string) (name, family string)) error {
	snap := probe(cfg)
	identityOf := func(r modeladmin.Row) (name, family string) {
		if ids == nil {
			return "", ""
		}
		return ids(r.ProviderID, r.ModelName)
	}
	rows := modeladmin.Rows(cfg, snap)
	if asJSON {
		doc := modelListJSON{Registry: config.RegistryPath(), Models: []modelListRow{}, Providers: map[string]string{}}
		for f, st := range snap.Providers {
			doc.Providers[f] = string(st)
		}
		for _, r := range rows {
			idName, idFamily := identityOf(r)
			jr := modelListRow{
				ID: r.ID, Family: r.Family, ProviderID: r.ProviderID, ModelName: r.ModelName,
				IdentityName: idName, IdentityFamily: idFamily, Location: r.Location,
				Tags: append([]string{}, r.Tags...), Registered: r.Registered, Status: string(r.Status), Running: r.Running,
				Target: r.Target, Draft: r.Draft, Malformed: append([]string{}, r.Malformed...),
				ServeArgs: slices.Clone(r.ServeArgs),
			}
			if r.Size > 0 {
				jr.SizeBytes = &r.Size
			}
			if r.Path != "" {
				jr.Path = &r.Path
			}
			doc.Models = append(doc.Models, jr)
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(doc); err != nil {
			return err
		}
		noteMalformed(errOut, cfg)
		return nil
	}
	if len(rows) == 0 {
		// Only a provider the registry calls local is probed: with none,
		// nothing was looked for, and "none found" would say otherwise.
		if len(snap.Providers) == 0 {
			fmt.Fprintln(out, "no models: the registry has none, and no local provider row to look for models with (`wt-model model init` adds them; `wt-model model add` registers a model)")
			return nil
		}
		fmt.Fprintln(out, "no models: the registry has none, and no local model was found on this machine (add one with `wt-model model add`)")
		return nil
	}
	cols, cells, dropped := fitModelList(rows, width)
	fmt.Fprintln(out, cli.RenderPlainTable(cols, cells, width))
	// serve_args has no column: a registered mtplx model that carries any
	// is named under the table, one line each.
	for _, r := range rows {
		if len(r.ServeArgs) > 0 {
			// Registry text, like the id: no control sequence may reach the terminal.
			fmt.Fprintf(out, "%s: serve_args %s\n", cli.VisibleID(r.ID), cli.VisibleID(strings.Join(r.ServeArgs, " ")))
		}
	}
	if dropped != "" {
		fmt.Fprintf(errOut, "wt-model: note: %s not shown at this width; `wt-model model list --json` has every column\n", dropped)
	}
	noteMalformed(errOut, cfg)
	noteNoIdentity(errOut, rows, ids)
	return nil
}

// noteNoIdentity prints one line saying how many rows the catalog does not
// list, and where to find them. A row that has no identity by design
// (identity.NoIdentity: claude/native) is not counted, and with no catalog
// (nil ids) nothing is said.
func noteNoIdentity(errOut io.Writer, rows []modeladmin.Row, ids func(providerID, modelName string) (name, family string)) {
	if ids == nil {
		return
	}
	n := 0
	for _, r := range rows {
		if identity.NoIdentity(r.ProviderID, r.ModelName) {
			continue
		}
		if name, _ := ids(r.ProviderID, r.ModelName); name == "" {
			n++
		}
	}
	switch n {
	case 0:
	case 1:
		fmt.Fprintln(errOut, "wt-model: note: 1 model has no identity (wt-model identity suggest lists them)")
	default:
		fmt.Fprintf(errOut, "wt-model: note: %d models have no identity (wt-model identity suggest lists them)\n", n)
	}
}

// noteMalformed prints one line for each registry row whose fetch or draft
// the loader read as absent because it is malformed, or which has a
// cost.time_prices row the registry's validator refuses and the model picker
// therefore does not apply (config.Model.Malformed names both), in the
// registry's own order — the order the user meets them in the file, not the
// table's. The load tolerates such a value so that a hand edit cannot stop
// wt, and this listing says so for every row (the Models tab says it for
// the selected one, from the same phrases): without the line a
// `fetch = "~/models/x"` meant as a local_path only makes the row read
// "missing", and a time_prices row with a time written "9:00" only leaves
// the picker showing the flat price. The id is escaped as the table escapes
// it. Each line is `wt-model: note: <id>: ...` (style guide N1 and M4).
func noteMalformed(errOut io.Writer, cfg *config.Config) {
	// A malformed fetch is a bad registry entry, so the repair is worded by
	// the one function that words those.
	hint := config.RegistryFixHint(config.ErrRegistryEntry)
	for _, m := range cfg.Models {
		// serve_args wt keeps but cannot use is not read as absent: a start
		// refuses the model. Say so apart from the values read as absent.
		refused := m.ServeArgsRefused()
		problems := slices.DeleteFunc(m.Malformed(), func(p string) bool { return slices.Contains(refused, p) })
		if len(problems) > 0 {
			fmt.Fprintf(errOut, "wt-model: note: %s: %s; wt reads it as absent (%s)\n", cli.VisibleID(m.ID), strings.Join(problems, ", "), hint)
		}
		if len(refused) > 0 {
			fmt.Fprintf(errOut, "wt-model: note: %s: %s; `wt start` refuses this model until it is fixed (%s, or `wt-model model edit %s --clear-serve-args`)\n",
				cli.VisibleID(m.ID), strings.Join(refused, ", "), hint, cli.VisibleID(m.ID))
		}
	}
}

// modelListMinKey is the least width the MODEL column is given before SIZE
// is dropped to make room: enough for a short id beside its cells. A longer
// id goes on a line of its own (cli.RenderPlainTable), never cut.
const modelListMinKey = 20

// fitModelList picks the columns that fit width (0: no limit) and returns
// them with the rows' cells. PATH is shown only when every row fits on one
// line with it. SIZE stays as long as the other columns leave MODEL at least
// modelListMinKey columns, or all it needs when every id is shorter than
// that. The five columns that say what a row is are never
// dropped. dropped names what was left out, "" when nothing was.
func fitModelList(rows []modeladmin.Row, width int) (cols []cli.PlainColumn, cells [][]string, dropped string) {
	full := make([][]string, len(rows))
	for i, r := range rows {
		// The family is the registry's text and the path a directory's name:
		// like the id, neither may carry a control sequence to the terminal.
		full[i] = []string{
			cli.VisibleID(r.ID), cli.Dash(cli.VisibleID(r.Family)), cli.Dash(r.Location), string(r.Status), r.Running,
			tuilayout.FormatSize(r.Size), cli.Dash(cli.VisibleID(r.Path)),
		}
	}
	take := func(keep int) {
		cols = modelListColumns[:keep]
		cells = make([][]string, len(full))
		for i := range full {
			cells[i] = full[i][:keep]
		}
	}
	take(7)
	if width <= 0 {
		return cols, cells, ""
	}
	if key, rest := cli.PlainTableWidth(cols, cells); key+rest <= width {
		return cols, cells, ""
	}
	take(6)
	if key, rest := cli.PlainTableWidth(cols, cells); min(key, modelListMinKey)+rest <= width {
		return cols, cells, "PATH"
	}
	take(5)
	return cols, cells, "SIZE and PATH"
}
