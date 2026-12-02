package modeladmin

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/ohanaverse/local-ai-setup/wt/internal/cloudsync"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/localmodels"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tomlw"
)

// AddRequest is one model to add to the registry.
type AddRequest struct {
	ProviderID string
	// ModelName is the name as the provider lists it: an ollama tag, an omlx
	// model directory's name, an mtplx org/name, a cloud provider's model id.
	ModelName string
	// ID overrides the derived id (DeriveID) when not empty.
	ID string
	// Draft makes the model an mlx_lm_server pairing: ModelName is then the
	// target and Draft the draft, each a Hugging Face repo or a local path.
	Draft string
	Fields
	// ModelInfo is written as the row's model_info table when not empty: the
	// capabilities looked up before the write (OllamaCapabilities).
	ModelInfo map[string]any
}

// AddResult is what an add did.
type AddResult struct {
	ID string
	// ProvidersAdded are the provider rows seeding added in the same write
	// (config.SeedRegistryDefaults).
	ProvidersAdded []string
	Warnings       []string
}

// addPlan is an add that passed every check that needs no registry: the
// request with its text trimmed, the id the row gets, and the row's keys.
// For a pairing, req.ModelName is the pairing's name (PairingName) and
// target and draft are its two sides as their tables.
type addPlan struct {
	req           AddRequest
	id            string
	set           map[string]any
	target, draft map[string]any
}

// planAdd checks a request by itself — what is required, each field's value,
// the subscription rule, the shape of a given id — and works out the row.
func planAdd(req AddRequest) (addPlan, error) {
	req.ProviderID, req.ModelName, req.ID, req.Draft = strings.TrimSpace(req.ProviderID), strings.TrimSpace(req.ModelName), strings.TrimSpace(req.ID), strings.TrimSpace(req.Draft)
	pairing := localmodels.RunningOnly(req.ProviderID)
	switch {
	case req.ProviderID == "":
		return addPlan{}, fieldErr(FieldProvider, "a provider is required")
	case req.ModelName == "":
		return addPlan{}, fieldErr(FieldName, "a model name is required")
	case req.Family == nil:
		return addPlan{}, fieldErr(FieldFamily, "family is required")
	case pairing && req.Draft == "":
		return addPlan{}, fieldErr(FieldDraft, "an mlx_lm_server model is a target+draft pairing: name the target and pass --draft <draft>")
	case !pairing && req.Draft != "":
		return addPlan{}, fieldErr(FieldDraft, "--draft is for an mlx_lm_server pairing; a model of provider %s has no draft", req.ProviderID)
	}
	if err := checkID(req.ProviderID, req.ModelName, req.ID); err != nil {
		return addPlan{}, err
	}
	if config.IsSubscriptionProvider(req.ProviderID) {
		if err := checkSubscriptionAdd(req); err != nil {
			return addPlan{}, err
		}
	}
	set, _, err := req.Fields.patch()
	if err != nil {
		return addPlan{}, err
	}
	if req.ServeArgs != nil {
		if err := checkServeArgs(req.ProviderID, *req.ServeArgs); err != nil {
			return addPlan{}, err
		}
	}
	plan := addPlan{}
	if pairing {
		// The registry row names the pairing, and records each side where
		// llmbench reads it to start the server.
		target, draft := req.ModelName, req.Draft
		plan.target, plan.draft = artifactTable(target), artifactTable(draft)
		req.ModelName = PairingName(target, draft)
		set["fetch"], set["draft"] = plan.target, plan.draft
		// Any other derived id comes from a name a provider lists; this one
		// comes from the last segment of what the user typed, which may be a
		// directory with a space in it, or nothing at all ("/").
		if derived := DeriveID(req.ProviderID, req.ModelName); req.ID == "" &&
			(lastSegment(target) == "" || lastSegment(draft) == "" || checkID(req.ProviderID, req.ModelName, derived) != nil) {
			return addPlan{}, fieldErr(FieldName, "the target and draft do not make a usable id (%q): pass --id mlx_lm_server/<name>", derived)
		}
	}
	_, hasPrice := set["cost.subscription_price"]
	period, _ := set["cost.subscription_period"].(string)
	if err := checkSubscription(hasPrice, period); err != nil {
		return addPlan{}, err
	}
	location := ""
	if req.Location != nil {
		location = strings.TrimSpace(*req.Location)
	}
	if location == "" && UsesOllama(req.ProviderID) && cloudsync.IsCloudTag(req.ModelName) {
		// The ollama provider is local; a cloud tag would inherit that and
		// list as a missing local model. cloud-sync writes the same key.
		location = string(config.LocationCloud)
		set["location"] = location
	}
	if cloudsync.CoveredBySync(req.ProviderID, location, req.ModelName) {
		// Hand-added: cloud-sync keeps it until its source lists it.
		set["source"] = string(config.SourceManual)
	}
	if _, ok := set["tags"]; !ok {
		set["tags"] = []string{} // every row has the key
	}
	if len(req.ModelInfo) > 0 {
		set["model_info"] = req.ModelInfo
	}
	id := req.ID
	if id == "" {
		id = DeriveID(req.ProviderID, req.ModelName)
	}
	plan.req, plan.id, plan.set = req, id, set
	return plan, nil
}

// checkID refuses a given id that is not <provider>/<name>: a part on each
// side of the first "/", and no space or control character anywhere. The
// rest of wt takes that shape for granted — `wt stop <arg>` reads an argument
// with no "/" as a provider, and an id with a space cannot be passed to -M
// unquoted. "" (derive the id) is fine. The one exception is a
// claude-subscription model (decision 5, #597): its id is the bare real
// Claude id, equal to its model name (the id Claude Code, the gateway and
// LiteLLM's anthropic/<id> row all name), so a given id must be exactly that.
func checkID(providerID, modelName, id string) error {
	if id == "" {
		return nil
	}
	bad := strings.ContainsFunc(id, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
	if config.IsSubscriptionProvider(providerID) {
		if bad || id != modelName {
			return fieldErr(FieldID, "a %s model's id is its bare model name (%q), got %q", providerID, modelName, id)
		}
		return nil
	}
	provider, name, ok := strings.Cut(id, "/")
	if !ok || provider == "" || name == "" || bad {
		return fieldErr(FieldID, "an id is <provider>/<name> with no spaces, got %q", id)
	}
	return nil
}

// SubscriptionWindowRefusal is the one refusal of a subscription model added
// without a context window (decision 5). It is exported for the model form,
// which rewords it: the flag it names is the command's.
const SubscriptionWindowRefusal = "a claude-subscription model needs --context-window (Claude Code's window for it)"

// subscriptionLocationRefusal is the refusal of --location local on a
// claude-subscription model (#699): the provider is cloud, its LiteLLM row the
// keyless anthropic/ one, so a local mark could never be served.
const subscriptionLocationRefusal = "a claude-subscription model is served over a cloud route, so it cannot be local: leave --location off, or pass cloud"

// checkSubscriptionAdd refuses a claude-subscription model whose name is not
// a bare Claude id (a "/" would make its row anthropic/<prefix>/<name>; a
// space, a control character or a "[" suffix such as "[1m]" is no API id),
// whose location is local (subscriptionLocationRefusal: its route is a cloud
// one), or that has no context window: without one, claudeWindow withdraws
// the window declaration of every profile the model is in.
func checkSubscriptionAdd(req AddRequest) error {
	if strings.ContainsFunc(req.ModelName, func(r rune) bool {
		return r == '/' || r == '[' || r == ']' || unicode.IsSpace(r) || unicode.IsControl(r)
	}) {
		return fieldErr(FieldName, "a %s model name is a bare Claude id such as claude-haiku-5-5, got %q", req.ProviderID, req.ModelName)
	}
	if req.Fields.Location != nil && strings.TrimSpace(*req.Fields.Location) == string(config.LocationLocal) {
		return fieldErr(FieldLocation, "%s", subscriptionLocationRefusal)
	}
	if req.Fields.ContextWindow == nil || *req.Fields.ContextWindow <= 0 {
		return fieldErr(FieldContextWindow, SubscriptionWindowRefusal)
	}
	return nil
}

// CheckAdd reports what Add would refuse without reading the registry: a
// missing provider, name or family, a value that cannot be used, a
// subscription price with no period, an id of the wrong shape. Add makes the
// same checks; this is for a caller that has something slow to do before the
// write (the `ollama show` lookup), so that a request that is going to be
// refused anyway does not wait on it first. A taken id and an artifact that
// is already registered need the registry, and are Add's to refuse.
func CheckAdd(req AddRequest) error {
	_, err := planAdd(req)
	return err
}

// Add appends one model row and seeds any missing default provider row, in
// one locked registry write. It runs no route sync: the caller does, once.
// The registry is created when it is missing.
func Add(req AddRequest, env config.SeedEnv) (AddResult, error) {
	plan, err := planAdd(req)
	if err != nil {
		return AddResult{}, err
	}
	req, id, set := plan.req, plan.id, plan.set
	res := AddResult{ID: id}
	_, err = config.UpdateRegistry(func(d *config.RegistryDoc) error {
		// Everything assigned here is assigned afresh: apply may run again.
		res = AddResult{ID: id}
		if other := samePairing(d.Models(), plan.target, plan.draft); other != "" {
			return fieldErr(FieldName, "model %q already registers this pairing (target %s, draft %s); edit that one (wt-model model edit %s)", other, sideText(plan.target), sideText(plan.draft), other)
		}
		if other := sameArtifact(d.Models(), req.ProviderID, req.ModelName); other != "" {
			return fieldErr(FieldName, "model %q already registers %s on %s; edit that one (wt-model model edit %s)", other, req.ModelName, req.ProviderID, other)
		}
		if err := d.AddModel(map[string]any{
			"id": id, "family": set["family"], "provider_id": req.ProviderID, "model_name": req.ModelName,
		}); err != nil {
			return err
		}
		rest := map[string]any{}
		for k, v := range set {
			if k != "family" {
				rest[k] = v
			}
		}
		if err := d.PatchModel(id, rest, nil); err != nil {
			return err
		}
		// After the model is in: seeding adds the default row of a provider
		// a model references, or the native row of an agent it names.
		var err error
		res.ProvidersAdded, err = config.SeedRegistryDefaults(d, env)
		if err != nil {
			return err
		}
		res.Warnings = providerWarnings(d.Providers(), req.ProviderID)
		return nil
	})
	if err != nil {
		if plan.target != nil && req.ID == "" && errors.Is(err, config.ErrModelExists) {
			// Not the same pairing (samePairing would have said so): another
			// one whose target and draft end in the same two names.
			return AddResult{}, fmt.Errorf("%w: a different pairing already has the id these names make; pass --id mlx_lm_server/<name> to register this one under an id of its own", err)
		}
		return AddResult{}, describe(err, req.ProviderID)
	}
	return res, nil
}

// PairingName is the model_name of an mlx_lm_server pairing, and with the
// provider in front its id: the last path segment of the target and of the
// draft, named as <target>+draft-<draft> (Qwen3.8-27B+draft-Qwen3.8-4B). It
// says what the pairing is wherever a model id is shown.
func PairingName(target, draft string) string {
	return lastSegment(target) + "+draft-" + lastSegment(draft)
}

// lastSegment is what follows the last "/" of a repo id or a path, a
// trailing "/" set aside; "" for one that is nothing but slashes.
func lastSegment(repoOrPath string) string {
	trimmed := strings.TrimRight(repoOrPath, "/")
	return trimmed[strings.LastIndex(trimmed, "/")+1:]
}

// artifactTable is one side of a pairing as a fetch or draft table: a
// local_path for something that is spelled like a path (absolute, ~ or
// dot-relative), a repo for anything else. A Hugging Face repo id is
// org/name and never starts with one of those.
func artifactTable(repoOrPath string) map[string]any {
	if IsLocalPath(repoOrPath) {
		return map[string]any{"local_path": repoOrPath}
	}
	return map[string]any{"repo": repoOrPath}
}

// IsLocalPath reports whether one side of a pairing, as typed, is taken for
// a local path: it starts with "/", "~", "./" or "../". Anything else is
// taken for a Hugging Face repo id — a bare relative directory included,
// which is why `wt-model model add` says so when one is there.
func IsLocalPath(repoOrPath string) bool {
	for _, prefix := range []string{"/", "~", "./", "../"} {
		if strings.HasPrefix(repoOrPath, prefix) {
			return true
		}
	}
	return false
}

// samePairing returns the id of an mlx_lm_server row whose target and draft
// are the ones given: the same repo or the same local path on each side. A
// pairing is what its two sides are, not what they are called — a model
// quantized locally to /quant/Big-4bit and mlx-community/Big-4bit make the
// same pairing name with one draft, and are two pairings. "" when target is
// nil (not a pairing) or no row matches.
func samePairing(models []*tomlw.Table, target, draft map[string]any) string {
	if target == nil {
		return ""
	}
	side := func(row *tomlw.Table, key string) string {
		t, _ := mustGet(row, key).(*tomlw.Table)
		if t == nil {
			return ""
		}
		return sideKey(map[string]any{"repo": mustGet(t, "repo"), "local_path": mustGet(t, "local_path")})
	}
	for _, m := range models {
		if localmodels.RunningOnly(tableString(m, "provider_id")) && side(m, "fetch") == sideKey(target) && side(m, "draft") == sideKey(draft) {
			return tableString(m, "id")
		}
	}
	return ""
}

// sideKey is one side of a pairing in a form every spelling of it shares:
// what kind it is, and for a local path the directory it names — "~" put as
// the home directory llmbench expands it to and the path cleaned ("//", a
// "/./" and a trailing slash gone) — or for a repo its text without a
// trailing slash. Only the comparison uses it; the row keeps what was typed.
// When the home directory cannot be found the text is compared as it is.
func sideKey(side map[string]any) string {
	if p, _ := side["local_path"].(string); p != "" {
		if expanded, err := config.ExpandHome(p); err == nil {
			p = expanded
		}
		return "path:" + filepath.Clean(p)
	}
	repo, _ := side["repo"].(string)
	return "repo:" + strings.TrimRight(repo, "/")
}

// sideText is one side of a pairing as the user gave it.
func sideText(side map[string]any) string {
	if p, _ := side["local_path"].(string); p != "" {
		return p
	}
	repo, _ := side["repo"].(string)
	return repo
}

// sameArtifact returns the id of a model row that already stands for the
// same local artifact: the same provider family and model_name. The
// inventory gives an artifact to the first row that matches it, so a second
// row would read as "missing" for ever. "" for a provider with no probe (a
// cloud provider may list one model under two ids, at two prices) and for an
// mlx_lm_server pairing, which no inventory lists and whose model_name is
// only the last segment of each side (samePairing judges those).
func sameArtifact(models []*tomlw.Table, providerID, modelName string) string {
	family := localmodels.Family(providerID)
	if family == "" || localmodels.RunningOnly(providerID) {
		return ""
	}
	for _, m := range models {
		if localmodels.Family(tableString(m, "provider_id")) == family && tableString(m, "model_name") == modelName {
			return tableString(m, "id")
		}
	}
	return ""
}

// providerWarnings names what is wrong with the provider row a model was
// just added under, when wt can route the model only once it is repaired.
func providerWarnings(providers []*tomlw.Table, providerID string) []string {
	for _, p := range providers {
		if tableString(p, "id") != providerID {
			continue
		}
		auth, _ := p.Get("auth")
		at, _ := auth.(*tomlw.Table)
		if at != nil && tableString(at, "type") == "api_key" && tableString(at, "secret_ref") == "" {
			return []string{fmt.Sprintf("provider %q has no auth.secret_ref, so its LiteLLM routes carry an empty api_key: set it in %s", providerID, config.RegistryPath())}
		}
	}
	return nil
}

func mustGet(t *tomlw.Table, key string) any {
	v, _ := t.Get(key)
	return v
}

func tableString(t *tomlw.Table, key string) string {
	v, _ := t.Get(key)
	s, _ := v.(string)
	return s
}

// describe adds what a user can do about a registry refusal that names a
// provider with no row, for an add and for an edit of a row that has the gap
// (the edit cannot repair it: provider_id is not editable). Seeding added none: a model's reference seeds only
// the providers wt has a default row for and the native row of claude, codex,
// copilot or agy, and wt has no command that writes any other provider row (pi and opencode have no native provider). Every other refusal is passed through as it is —
// an id the registry holds twice (config.ErrModelAmbiguous) already says
// what to repair and where.
func describe(err error, providerID string) error {
	if errors.Is(err, config.ErrNoProviderRow) {
		ids := config.SeedableProviderIDs()
		seeded := strings.Join(ids[:len(ids)-1], ", ") + " and " + ids[len(ids)-1]
		return fmt.Errorf("%w: add a [[providers]] block for %q to %s and run this again (wt adds a default row by itself only for %s)",
			err, providerID, config.RegistryPath(), seeded)
	}
	return err
}

// Edit patches the given fields of model id in one locked registry write and
// reports whether the file changed. The id, the provider and the model name
// are not editable: usage history and launch profiles key on the
// id, and the inventory matches a row to its weights by provider and name.
// It does not stamp pricing_updated_at; `wt-model cloud-sync` owns that date. An
// id that more than one row carries is refused with the registry's own
// message (config.ErrModelAmbiguous): there is no flag to choose a row.
//
// Two things about the row's cost table follow from an edit of a price or of
// a subscription field, and only from one: a table still in the old cost
// layout (cost.kind) is moved to the current one (legacyCost), and a table
// the edit emptied goes with its last key, so a model whose prices were all
// cleared reads like one that never had any.
func Edit(id string, f Fields) (changed bool, err error) {
	return EditGuarded(id, f, nil)
}

// EditGuarded is Edit with guard run inside the registry lock, over the
// document as it stands there (RegistryDoc.RefConfig), before the row is
// patched: a refusal writes nothing. A nil guard is Edit. The guard must be
// pure (the apply may run up to three times); ModelShrinkGuard is the one a
// window edit passes (#808).
func EditGuarded(id string, f Fields, guard func(*config.Config) error) (changed bool, err error) {
	given, givenUnset, err := f.patch()
	if err != nil {
		return false, err
	}
	providerID := ""
	changed, err = config.UpdateRegistry(func(d *config.RegistryDoc) error {
		// Copies: apply may run again, and each run starts from what the
		// user gave.
		set, unset := maps.Clone(given), slices.Clone(givenUnset)
		// Before the rules over the row's cost table: an id that is not there
		// has no row to judge, and "a subscription price needs a period" is
		// the wrong thing to say about a mistyped id. An id two rows carry is
		// refused here for the same reason (config.ErrModelAmbiguous): the
		// rules would be judged by one row and the patch applied to another.
		m, err := d.Model(id)
		if err != nil {
			return err
		}
		providerID = tableString(m, "provider_id")
		// A subscription model keeps its window (decision 5): clearing it
		// would withdraw the window declaration of every profile it is in,
		// the add's refusal.
		if config.IsSubscriptionProvider(providerID) && slices.Contains(unset, "context_window") {
			return fieldErr(FieldContextWindow, SubscriptionWindowRefusal)
		}
		// And it stays a cloud model (#699), as the add requires.
		if loc, given := set["location"].(string); given && config.IsSubscriptionProvider(providerID) && loc == string(config.LocationLocal) {
			return fieldErr(FieldLocation, "%s", subscriptionLocationRefusal)
		}
		if args, ok := set["serve_args"].([]string); ok {
			if err := checkServeArgs(providerID, args); err != nil {
				return err
			}
		}
		if _, ok := set["source"]; ok {
			// Judge the row as the patch leaves it: --location cloud
			// --source manual on a local-tagged ollama row is one edit.
			location := tableString(m, "location")
			if v, given := set["location"].(string); given {
				location = v
			} else if slices.Contains(unset, "location") {
				location = ""
			}
			if !cloudsync.CoveredBySync(providerID, location, tableString(m, "model_name")) {
				return fieldErr(FieldSource, "--source is for models cloud-sync covers (openrouter, or ollama cloud); %s is not one", id)
			}
		}
		cost := tomlw.NewTable()
		if t, ok := mustGet(m, "cost").(*tomlw.Table); ok {
			cost = t
		}
		costKey := func(k string) bool { return strings.HasPrefix(k, "cost.") }
		setsCost := func() bool { return slices.ContainsFunc(slices.Collect(maps.Keys(set)), costKey) }
		if setsCost() || slices.ContainsFunc(unset, costKey) {
			unset = append(unset, legacyCost(cost, set, unset)...)
			// The subscription rule, over the row as the patch leaves it.
			after := cost.Clone()
			for _, k := range unset {
				after.Delete(strings.TrimPrefix(k, "cost."))
			}
			hasPrice, period := after.Has("subscription_price"), tableString(after, "subscription_period")
			if _, ok := set["cost.subscription_price"]; ok {
				hasPrice = true
			}
			if p, ok := set["cost.subscription_period"].(string); ok {
				period = p
			}
			if err := checkSubscription(hasPrice, period); err != nil {
				return err
			}
			if cost.Len() > 0 && after.Len() == 0 && !setsCost() {
				unset = append(unset, "cost")
			}
		}
		if guard != nil {
			if err := guard(d.RefConfig()); err != nil {
				return err
			}
		}
		return d.PatchModel(id, set, unset)
	})
	if err != nil {
		return false, describe(err, providerID)
	}
	return changed, nil
}

// legacyCost moves a cost table in the old cost layout (cost.kind, with the
// price under price_per_million_tokens or price_per_period and the period
// under period) to the current one: a per-token price is the input and the
// output price, a subscription's price and period take their current names.
// It adds the carried values to set — never over a key this edit sets or
// clears — and returns the old keys to delete. The old keys go because a
// table holding both layouts would state its price twice, and the two could
// disagree. Nothing for a table that is not in the old layout.
func legacyCost(cost *tomlw.Table, set map[string]any, unset []string) []string {
	kind, isLegacy := cost.Get("kind")
	if !isLegacy {
		return nil
	}
	carry := func(from string, to ...string) {
		v, ok := cost.Get(from)
		if !ok {
			return
		}
		for _, key := range to {
			if _, given := set[key]; !given && !slices.Contains(unset, key) {
				set[key] = v
			}
		}
	}
	switch kind {
	case "per_token":
		carry("price_per_million_tokens", "cost.input_price_per_million", "cost.output_price_per_million")
	case "subscription":
		carry("price_per_period", "cost.subscription_price")
		carry("period", "cost.subscription_period")
	}
	return []string{"cost.kind", "cost.price_per_million_tokens", "cost.price_per_period", "cost.period"}
}

// Remove deletes the model rows ids from the registry in one locked write:
// all of them, or — when one is not there, or is the id of more than one row
// (config.ErrModelAmbiguous) — none. It touches nothing else:
// no weights, no [[families]] entry, no route (the caller syncs).
func Remove(ids []string) error {
	_, err := config.UpdateRegistry(func(d *config.RegistryDoc) error {
		for _, id := range ids {
			if _, err := d.RemoveModel(id); err != nil {
				return err
			}
		}
		return nil
	})
	return err
}
