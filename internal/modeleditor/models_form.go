package modeleditor

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/editorkit"
	"github.com/ohanaverse/local-ai-setup/wt/internal/localmodels"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modeladmin"
	"github.com/ohanaverse/local-ai-setup/wt/internal/themes"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tuilayout"
	"github.com/ohanaverse/local-ai-setup/wt/internal/windows"
)

// The model form's fields, top to bottom.
const (
	mfProvider = iota
	mfName
	mfFamily
	mfTags
	mfLocation
	mfContext
	mfInput
	mfCache
	mfOutput
	mfSubPrice
	mfSubPeriod
	mfCount
)

// modelFormLabels are the fields' labels; modelFormFields the names
// modeladmin.FieldError uses for them, so a refused save puts the cursor on
// the field at fault.
var (
	modelFormLabels = [mfCount]string{"Provider", "Model name", "Family", "Tags", "Location", "Context", "Input $/M", "Cache $/M", "Output $/M", "Subscription $", "Subscription period"}
	modelFormFields = [mfCount]string{
		modeladmin.FieldProvider, modeladmin.FieldName, modeladmin.FieldFamily, modeladmin.FieldTags, modeladmin.FieldLocation, modeladmin.FieldContextWindow,
		modeladmin.FieldInputPrice, modeladmin.FieldCachePrice, modeladmin.FieldOutputPrice, modeladmin.FieldSubscriptionPrice, modeladmin.FieldSubscriptionPeriod,
	}
	locationChoices = []string{"", "local", "cloud"}
	periodChoices   = []string{"", "month", "year"}
)

// modelFormMode is what a save of the form does.
type modelFormMode int

const (
	modelFormAdd      modelFormMode = iota // n: a new model, every field open
	modelFormRegister                      // enter on a `new` row: provider and name are the row's
	modelFormEdit                          // enter on a registry row: id, provider and name are fixed
)

// modelForm is the add / register / edit form of the Models tab, hand-built
// on bubbles/textinput like the agent form. Text fields are inputs; the three
// fields with a fixed set of values (provider, location, period) are choices
// changed with left and right.
type modelForm struct {
	mode modelFormMode
	// id is the model being edited (modelFormEdit).
	id string
	// providers are the provider choices of an add; choice[f] is the index
	// chosen in field f's list (providers, locationChoices, periodChoices).
	providers []string
	choice    [mfCount]int
	// text are the inputs of the text fields; the choice fields' are unused.
	text [mfCount]textinput.Model
	// initial are the fields' values when the form opened. An edit sends
	// only the fields whose value differs, so an untouched field is never
	// rewritten.
	initial [mfCount]string
	// malformed is true for an edit of a row whose fetch or draft the loader
	// read as absent, or which has a cost.time_prices row the validator
	// refuses (config.Model.Malformed): the registry writer refuses to write
	// such a row back, and no field of the form can repair it (a malformed
	// context_window is the exception: the Context field does, and
	// windowMalformed says so).
	malformed bool
	// native is true for an edit of a native model: its window is its
	// agent's own, so the Context field is shown and not editable.
	native bool
	// windowMalformed is true for an edit of a row whose context_window the
	// loader read as malformed: the Context field repairs it (a number sets
	// it, 0 removes it), so a refusal about it is no reason to open the file.
	windowMalformed bool
	// otherMalformed is true when the row has a fault besides its window (a
	// malformed fetch, draft, serve_args or cost.time_prices row): setting
	// Context repairs only the window, so the form does not promise that it
	// clears the refusal.
	otherMalformed bool
	// nativeProviders are the providers whose models are native; an add
	// decides native from the provider chosen at the moment.
	nativeProviders map[string]bool
	cursor          int
	err             string
	saving          bool
}

// modelSavedMsg reports a save of the form.
type modelSavedMsg struct {
	id      string
	changed bool
	notes   []string
	err     error
}

func isChoice(f int) bool { return f == mfProvider || f == mfLocation || f == mfSubPeriod }

// choices are field f's values.
func (f *modelForm) choices(field int) []string {
	switch field {
	case mfProvider:
		return f.providers
	case mfLocation:
		return locationChoices
	}
	return periodChoices
}

// value is field f's current value, as text.
func (f *modelForm) value(field int) string {
	if isChoice(field) {
		return f.choices(field)[f.choice[field]]
	}
	return strings.TrimSpace(f.text[field].Value())
}

// isNative reports whether the model the form writes is native: the edited
// model's own flag, or in an add the provider chosen now. Its window is its
// agent's own, so Context is shown read-only and never sent.
func (f *modelForm) isNative() bool {
	if f.mode == modelFormEdit {
		return f.native
	}
	return f.nativeProviders[f.value(mfProvider)]
}

// editable reports whether the cursor can land on a field. The provider and
// the model name are fixed once a model exists (or was found on disk): usage
// history and profiles key on the id they make.
func (f *modelForm) editable(field int) bool {
	if field == mfContext && f.isNative() {
		return false
	}
	return f.mode == modelFormAdd || (field != mfProvider && field != mfName)
}

// formProviders are the providers an add can choose: every registry provider
// and the ones wt can seed a row for when a model names them (openrouter
// among them), without mlx_lm_server — its model is a target+draft pairing,
// which takes two artifacts: `wt-model model add mlx_lm_server <target> --draft
// <draft>` adds one, and the form has no field for a draft — and without
// claude-subscription: its model needs a context window, and an empty Context
// field means none (the default applies), so `wt-model model add ...
// --context-window N` adds it.
func formProviders(cfg *config.Config) []string {
	ids := []string{}
	for _, p := range cfg.Providers {
		ids = append(ids, p.ID)
	}
	for _, id := range config.SeedableProviderIDs() {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	ids = slices.DeleteFunc(ids, func(id string) bool {
		return localmodels.RunningOnly(id) || config.IsSubscriptionProvider(id)
	})
	sort.Strings(ids)
	return ids
}

// formFamilies are the families the registry already uses, offered as
// suggestions for the Family field. A family holding a control character
// (a hand-edited registry) is left out (#818): bubbles draws the rest of a
// matched suggestion as it is, so it would reach the terminal, and the text
// input cannot hold it (SetValue drops the control characters), so accepting
// it would write a different family than the registry's.
func formFamilies(cfg *config.Config) []string {
	var fams []string
	for _, m := range cfg.Models {
		if m.Family != "" && !strings.ContainsFunc(m.Family, unicode.IsControl) && !slices.Contains(fams, m.Family) {
			fams = append(fams, m.Family)
		}
	}
	sort.Strings(fams)
	return fams
}

// formModel is the registry row behind a table row: the model with the row's
// id under the row's provider. Both, because the tab lists a registry in
// which two rows share an id (modeladmin.Rows pairs them the same way), and
// the form then opens with the values of the row under the cursor, not the
// first one's.
func formModel(cfg *config.Config, row modeladmin.Row) (config.Model, bool) {
	for _, mdl := range cfg.Models {
		if mdl.ID == row.ID && mdl.ProviderID == row.ProviderID {
			return mdl, true
		}
	}
	return config.Model{}, false
}

func priceText(p *float64) string {
	if p == nil {
		return ""
	}
	return strconv.FormatFloat(*p, 'f', -1, 64)
}

// openModelForm opens the form: for a new model (row nil), to register a
// discovered row, or to edit a registry row.
func (m *model) openModelForm(row *modeladmin.Row) {
	cfg := m.models.cfg
	if cfg == nil {
		cfg = &config.Config{}
	}
	f := &modelForm{mode: modelFormAdd, providers: formProviders(cfg), nativeProviders: map[string]bool{}}
	for _, p := range cfg.Providers {
		f.nativeProviders[p.ID] = p.Auth.Type == "native"
	}
	// An add starts on ollama: the provider most models are added to, and
	// one that is always among the choices.
	f.choice[mfProvider] = max(0, slices.Index(f.providers, "ollama"))
	var values [mfCount]string
	switch {
	case row == nil:
	case !row.Registered:
		f.mode = modelFormRegister
		values[mfName] = row.ModelName
		f.providers, f.choice[mfProvider] = []string{row.ProviderID}, 0
	default:
		f.mode, f.id, f.malformed = modelFormEdit, row.ID, len(row.Malformed) > 0
		f.providers, f.choice[mfProvider] = []string{row.ProviderID}, 0
		values[mfName], values[mfFamily], values[mfTags] = row.ModelName, row.Family, strings.Join(row.Tags, ",")
		if mdl, ok := formModel(cfg, *row); ok {
			// The row's own keys, not what they resolve to: a model that
			// inherits its provider's location has none of its own.
			f.choice[mfLocation] = max(0, slices.Index(locationChoices, string(mdl.Location)))
			f.choice[mfSubPeriod] = max(0, slices.Index(periodChoices, mdl.Cost.SubscriptionPeriod))
			values[mfInput], values[mfCache], values[mfOutput] = priceText(mdl.Cost.InputPricePerMillion), priceText(mdl.Cost.CachePricePerMillion), priceText(mdl.Cost.OutputPricePerMillion)
			values[mfSubPrice] = priceText(mdl.Cost.SubscriptionPrice)
			// The model's own window, not the effective one: an empty field
			// is "none stated" and the list shows the default.
			if mdl.ContextWindow > 0 {
				values[mfContext] = strconv.Itoa(int(mdl.ContextWindow))
			}
			f.native = mdl.Native
			f.windowMalformed = mdl.ContextWindow < 0
			for _, p := range row.Malformed {
				if !strings.HasPrefix(p, "context_window ") {
					f.otherMalformed = true
				}
			}
		}
	}
	for field := range f.text {
		// The value goes in before the suggestions: bubbles v1.0.0 panics on
		// the accept key when SetValue follows a matched suggestion.
		placeholder := ""
		if field == mfContext {
			placeholder = "tokens (default " + windows.Short(windows.DefaultFloor) + ")"
		}
		f.text[field] = editorkit.NewTextInput(values[field], placeholder)
		// No "> " prompt: the label is beside it, and editorkit.RenderFormFields marks
		// the focused row.
		f.text[field].Prompt = ""
	}
	fam := &f.text[mfFamily]
	fam.ShowSuggestions = true
	// The form accepts a suggestion itself (updateModelForm: right, with the
	// cursor at the end of the text). bubbles' own accept key is off: it is
	// tab, which is "next field" here, it fires wherever the cursor is, and
	// it completes what was typed without correcting its case. Its "previous
	// suggestion" key (ctrl+p) is a second v1.0.0 fault: with no suggestion
	// matching it sets the index to -1, which CurrentSuggestion does not
	// guard, so updateModelForm checks the match list and the index before
	// it asks.
	fam.KeyMap.AcceptSuggestion = key.NewBinding(key.WithDisabled())
	fam.SetSuggestions(formFamilies(cfg))
	for field := 0; field < mfCount; field++ {
		f.initial[field] = f.value(field)
	}
	for !f.editable(f.cursor) {
		f.cursor++
	}
	m.models.form = f
	m.models.phase = modelsForm
	m.focusModelField()
	m.resizeModelForm()
}

// focusModelField gives the focus to the field under the cursor, with the
// cursor at the end of its text.
func (m *model) focusModelField() {
	f := m.models.form
	for field := range f.text {
		f.text[field].Blur()
	}
	if !isChoice(f.cursor) {
		f.text[f.cursor].Focus()
		f.text[f.cursor].CursorEnd()
	}
}

// modelFieldRoom is how many columns field's value has beside its label:
// editorkit.RenderFormFields draws "> Label: " in front of it, which is four columns
// past the label's runes.
func (m *model) modelFieldRoom(field int) int {
	return max(m.width-utf8.RuneCountInString(modelFormLabels[field])-4, 4)
}

// resizeModelForm fits each input to the columns left beside its own label —
// not the longest label's, which on a 40-column terminal would leave every
// field sixteen columns.
func (m *model) resizeModelForm() {
	f := m.models.form
	if f == nil {
		return
	}
	for field := range f.text {
		// One column less than the room: a textinput draws its cursor after
		// the text.
		f.text[field].Width = max(m.modelFieldRoom(field)-1, 3)
	}
}

// moveModelField moves the cursor to the next (step 1) or previous (step -1)
// field the user can change, wrapping round.
func (m *model) moveModelField(step int) {
	f := m.models.form
	for {
		f.cursor = (f.cursor + step + mfCount) % mfCount
		if f.editable(f.cursor) {
			break
		}
	}
	m.focusModelField()
}

// updateModelForm handles a message while the form is showing.
func (m *model) updateModelForm(msg tea.Msg) (tea.Model, tea.Cmd) {
	f := m.models.form
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	if f.saving {
		// The write is in a command; only ctrl+c is answered meanwhile.
		if k.Type == tea.KeyCtrlC {
			return m.quit()
		}
		return m, nil
	}
	if k.Type != tea.KeyCtrlC && m.modelFormLayout().errorAlone {
		// The refusal had the screen to itself (modelFormView). The key that
		// follows only brings the fields back: one that also typed into a
		// field, or saved, would act on a form the user could not see.
		f.err = ""
		return m, nil
	}
	switch k.Type {
	case tea.KeyCtrlC:
		return m.quit()
	case tea.KeyEsc:
		m.models.phase, m.models.form = modelsList, nil
		return m, nil
	case tea.KeyCtrlS:
		// writing: a quit typed before the write has reported waits for it
		// (leave).
		f.saving, f.err, m.models.writing = true, "", true
		return m, m.saveModelFormCmd()
	case tea.KeyTab, tea.KeyDown, tea.KeyEnter:
		m.moveModelField(1)
		return m, nil
	case tea.KeyShiftTab, tea.KeyUp:
		m.moveModelField(-1)
		return m, nil
	}
	if isChoice(f.cursor) {
		n := len(f.choices(f.cursor))
		switch k.Type {
		case tea.KeyLeft:
			f.choice[f.cursor] = (f.choice[f.cursor] + n - 1) % n
		case tea.KeyRight, tea.KeySpace:
			f.choice[f.cursor] = (f.choice[f.cursor] + 1) % n
		}
		return m, nil
	}
	in := &f.text[f.cursor]
	if f.cursor == mfFamily && k.Type == tea.KeyRight && in.Position() == len([]rune(in.Value())) {
		// Right at the end of the text accepts the suggestion; anywhere else
		// it only moves the cursor. The field takes the suggestion whole:
		// "QW" completed to "QWen3.8" would be a new family beside qwen3.8.
		// bubbles is asked only when it has a suggestion to give: ctrl+p with
		// nothing matching leaves its index at -1, and CurrentSuggestion then
		// indexes the empty match list with it (openModelForm).
		if len(in.MatchedSuggestions()) > 0 && in.CurrentSuggestionIndex() >= 0 {
			if s := in.CurrentSuggestion(); s != "" {
				in.SetValue(s)
				in.CursorEnd()
			}
		}
		return m, nil
	}
	var cmd tea.Cmd
	*in, cmd = in.Update(k)
	return m, cmd
}

// saveModelFormCmd writes the form's model in a command: a registry write
// takes a file lock, and an ollama add first runs `ollama show`.
func (m *model) saveModelFormCmd() tea.Cmd {
	f, deps, cfg := m.models.form, m.opts.Models, m.models.cfg
	given := func(field int) *string {
		v := f.value(field)
		if f.mode == modelFormEdit && v == f.initial[field] {
			return nil // untouched: an edit leaves the key as it is
		}
		if f.mode != modelFormEdit && v == "" && field != mfFamily {
			return nil // an add writes no key for an empty field
		}
		return &v
	}
	var window *int
	if f.isNative() {
		// Its agent's own window: nothing is sent.
	} else if v := given(mfContext); v != nil {
		tokens, ok, err := modeladmin.ParseContextWindow(*v)
		if err != nil {
			return func() tea.Msg { return modelSavedMsg{err: err} }
		}
		// An edit that empties a field that had a value removes the window,
		// as 0 does.
		if ok || f.mode == modelFormEdit {
			window = &tokens
		}
	}
	fields := modeladmin.Fields{
		ContextWindow: window,
		Family:        given(mfFamily), Tags: given(mfTags), Location: given(mfLocation),
		InputPrice: given(mfInput), CachePrice: given(mfCache), OutputPrice: given(mfOutput),
		SubscriptionPrice: given(mfSubPrice), SubscriptionPeriod: given(mfSubPeriod),
	}
	if f.mode == modelFormEdit {
		id := f.id
		if window == nil {
			return editModelCmd(id, fields, nil)
		}
		// A window that makes an alias's window smaller asks first (#808),
		// as the Aliases tab's form does for its own window. The shrinks are
		// judged in the command over the registry as it is now
		// (modeladmin.RegistryWindowShrinks, the read the CLI's question and
		// the write's guard judge), never over the tab's copy (m.models.cfg),
		// which is as old as the last probe: judged there, the question named
		// a stale window, y met the guard's refusal on every rerun, and a
		// shrink the copy did not have sent the write with nothing approved.
		// Until the command answers it counts as a write in flight, so a quit
		// meanwhile waits for it (leave): applyModelShrinkAsk issues it when
		// the question comes back with nothing written.
		sessions := m.opts.Aliases.withDefaults().Sessions
		return func() tea.Msg {
			shrinks, err := modeladmin.RegistryWindowShrinks(id, window)
			if err == nil && len(shrinks) > 0 {
				counts, err := sessions(context.Background())
				if err != nil {
					counts = nil // unread: the sentences give no count
				}
				return modelShrinkAskMsg{id: id, fields: fields, shrinks: shrinks, sessions: counts}
			}
			// No shrink, or a registry that could not be read: the write
			// reads it again under the lock and says what is wrong with it,
			// and its guard, with nothing approved, refuses any shrink.
			return editModel(id, fields, nil)
		}
	}
	req := modeladmin.AddRequest{ProviderID: f.value(mfProvider), ModelName: f.value(mfName), Fields: fields}
	return func() tea.Msg {
		// What can be refused without the registry is refused before the
		// lookup, which can take its whole timeout when ollama is down.
		if err := modeladmin.CheckAdd(req); err != nil {
			return modelSavedMsg{err: err}
		}
		var notes []string
		if modeladmin.UsesOllama(req.ProviderID) {
			info, err := deps.Capabilities(cfg, req.ModelName)
			switch {
			case errors.Is(err, exec.ErrNotFound):
				// The usual reason, in words that fit a status line.
				notes = append(notes, "added without tool/vision capabilities: ollama is not installed")
			case err != nil:
				notes = append(notes, "added without tool/vision capabilities: "+err.Error())
			}
			req.ModelInfo = info
		}
		res, err := modeladmin.Add(req, deps.SeedEnv())
		if err != nil {
			return modelSavedMsg{err: err}
		}
		for _, p := range res.ProvidersAdded {
			notes = append(notes, "added provider "+p)
		}
		return modelSavedMsg{id: res.ID, changed: true, notes: append(notes, res.Warnings...)}
	}
}

// modelShrinkAskMsg is an edit whose window would make alias windows
// smaller (#808): the shrinks the question names and the running server's
// client sessions per alias (nil: unknown).
type modelShrinkAskMsg struct {
	id       string
	fields   modeladmin.Fields
	shrinks  []modeladmin.AliasShrink
	sessions map[string]int
}

// editModelCmd writes an edit in a command. A window edit carries the shrink
// guard (modeladmin.ModelShrinkGuard): under the registry lock any shrink
// other than the approved ones (none when nothing was asked) is refused with
// "rerun", not written, so a registry changed since the tab read it cannot
// slip a shrink past the question.
func editModelCmd(id string, fields modeladmin.Fields, approved []modeladmin.AliasShrink) tea.Cmd {
	return func() tea.Msg { return editModel(id, fields, approved) }
}

// editModel is editModelCmd's write, for a command that has already done
// its own reading (saveModelFormCmd's shrink check).
func editModel(id string, fields modeladmin.Fields, approved []modeladmin.AliasShrink) modelSavedMsg {
	var guard func(*config.Config) error
	if fields.ContextWindow != nil {
		guard = modeladmin.ModelShrinkGuard(id, fields.ContextWindow, false, approved)
	}
	changed, err := modeladmin.EditGuarded(id, fields, guard)
	return modelSavedMsg{id: id, changed: changed, err: err}
}

// applyModelShrinkAsk shows the shrink question over the form that asked
// for it. Nothing has been written, so the save is no longer in flight; a
// quit held for it (leave) ends the program now instead of asking.
func (m *model) applyModelShrinkAsk(msg modelShrinkAskMsg) tea.Cmd {
	mt := &m.models
	mt.writing = false
	if m.quitPending {
		m.quitPending = false
		_, cmd := m.quit()
		return cmd
	}
	if mt.form == nil || mt.phase != modelsForm {
		return nil
	}
	mt.form.saving = false
	mt.ask, mt.phase = &msg, modelsConfirm
	return nil
}

// updateModelShrink handles the shrink question: only y writes, with the
// shrinks it showed as the approved ones; every other key goes back to the
// form with nothing written.
func (m *model) updateModelShrink(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return m, nil
	}
	mt := &m.models
	ask := mt.ask
	switch key.String() {
	case "ctrl+c":
		return m.quit()
	case "y", "Y":
		if ask != nil && mt.form != nil {
			mt.ask, mt.phase = nil, modelsForm
			mt.form.saving, mt.form.err, mt.writing = true, "", true
			return m, editModelCmd(ask.id, ask.fields, ask.shrinks)
		}
	}
	mt.ask, mt.phase = nil, modelsForm
	return m, nil
}

// modelShrinkView is the shrink question with the screen to itself: the
// alias commands' sentence for each alias, then the ask.
func (m *model) modelShrinkView() string {
	ask := m.models.ask
	if ask == nil {
		return tabBar(m.theme, TabModels)
	}
	q := modeladmin.ModelShrinkQuestion(visible(ask.id), modeladmin.ModelShrinkSentences(ask.shrinks, ask.sessions, visible), "Save it anyway? [y/N]")
	dim := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenDim))
	return tuilayout.MessageAlone(tabBar(m.theme, TabModels), editorkit.WrapIndented(q, m.width), editorkit.FitHints(m.width, aliasesPromptHints), m.width, m.height, dim)
}

// saveErrorText is a refused save as the form words it: the error, and for a
// row the form opened knowing its fetch or draft is malformed, or that one
// of its cost.time_prices rows breaks the validator's rules (malformed),
// which the registry writer will not write back as it stands in the file,
// the file to repair, in config.RegistryFixHint's words — nothing in the form
// can fix it. Every other refusal is passed through unchanged: a duplicated
// id (config.ErrModelAmbiguous) and a provider with no row already name the
// file, and a row the writer refuses for a key the form owns — a hand-written
// row with no family, a location that does not resolve — is repaired in the
// form, where a hint to edit the file would send the user away from the
// field that fixes it.
func saveErrorText(err error, malformed bool) string {
	text := err.Error()
	if malformed && errors.Is(err, config.ErrRegistryInvalid) {
		text += " (" + config.RegistryFixHint(config.ErrRegistryEntry) + ")"
	}
	return text
}

// refusalText words a refused save and names the field the cursor should go
// to (-1: none). A field's own refusal (modeladmin.FieldError) puts the
// cursor on that field. Two refusals about the window are reworded for the
// form, because the command's text sends the user the wrong way: a
// claude-subscription model's missing window names a flag, and a row whose
// context_window is malformed names the file, though the Context field
// repairs it (said only when the window is the row's one fault).
func (f *modelForm) refusalText(err error) (text string, field int) {
	var fe *modeladmin.FieldError
	switch {
	case f.windowMalformed && !f.otherMalformed && errors.Is(err, config.ErrRegistryInvalid) && strings.Contains(err.Error(), "context_window"):
		return err.Error() + " (set Context, or enter 0 to remove it)", mfContext
	case errors.As(err, &fe) && fe.Field == modeladmin.FieldContextWindow && fe.Msg == modeladmin.SubscriptionWindowRefusal:
		return "a claude-subscription model needs a context window (Claude Code's window for it)", mfContext
	case errors.As(err, &fe):
		return saveErrorText(err, f.malformed), slices.Index(modelFormFields[:], fe.Field)
	}
	return saveErrorText(err, f.malformed), -1
}

// applyModelSaved takes a save's outcome. A refusal stays on the form, with
// the cursor on the field at fault when the refusal names one
// (modeladmin.FieldError); any other refusal — an id the registry holds
// twice, a row whose fetch is malformed — is the save's error and moves
// nothing. A success goes back to the table, which is re-probed with the
// cursor on the saved model, and the routes are owed a sync.
//
// A quit that was waiting for the write (leave) happens now, with the change
// recorded for the caller, like applyModelRemoved's. After a refusal the quit
// does not happen, because the refusal has to be read.
func (m *model) applyModelSaved(msg modelSavedMsg) tea.Cmd {
	mt := &m.models
	mt.writing = false
	f := mt.form
	if f == nil {
		return nil
	}
	f.saving = false
	if msg.err != nil {
		m.refuseHeldQuit()
		var field int
		f.err, field = f.refusalText(msg.err)
		// The refusal can name registry text (an id): made printable,
		// keeping the line breaks of an errors.Join.
		f.err = visibleLines(f.err)
		if field >= 0 && f.editable(field) {
			f.cursor = field
			m.focusModelField()
		}
		if errors.Is(msg.err, modeladmin.ErrWindowChanged) {
			// The registry changed under the tab (#808): read it again so
			// the list behind the form shows it, as the rerun's question,
			// judged on the file itself, does.
			return m.probeCmd()
		}
		return nil
	}
	verb := "saved "
	switch {
	case f.mode != modelFormEdit:
		verb = "added "
	case !msg.changed:
		verb = "no change to "
	}
	// Each note on a line of its own.
	// Made printable (visibleLines): the id and the notes are registry text.
	mt.status = visibleLines(strings.Join(append([]string{verb + msg.id}, msg.notes...), "\n"))
	mt.phase, mt.form = modelsList, nil
	m.registryChanged = m.registryChanged || msg.changed
	if msg.changed {
		// The Aliases tab's snapshot lacks this model: its next visit reads
		// again, so a target naming it is judged on the registry as it is.
		m.aliases.asked = false
	}
	if m.quitPending {
		m.quitPending = false
		_, cmd := m.quit()
		return cmd
	}
	if !msg.changed {
		return nil
	}
	mt.selectID = msg.id
	return m.probeCmd()
}

// modelFormHints are the form's key hints, fullest first.
var modelFormHints = []string{
	"ctrl+s save · esc cancel · tab/↑/↓ move · ←/→ change",
	"^s save · esc · ↑/↓ · ←/→ change",
}

// modelFormPairingHints say where an mlx_lm_server pairing is added, fullest
// first: the add form's Provider choice does not offer one (a pairing is two
// artifacts, and the form has one name field), and a user looking for the
// provider there would otherwise find it missing and nothing that says how a
// pairing is added.
var modelFormPairingHints = []string{
	"a pairing: wt-model model add mlx_lm_server <target> --draft <draft>",
	"wt-model model add mlx_lm_server T --draft D",
	"wt-model model add mlx_lm_server …",
}

// formWindow chooses which of a form's n fields are drawn in room rows: count
// fields from first, always including the one under the cursor. When not all
// of them fit and there are rows to spare for it, the first and the last row
// go to a marker saying how many fields are above and below (above, below),
// so that a field off the screen is never a field the user does not know of.
// Fewer than three rows have none to spare; modelFormLayout keeps the form
// from being drawn in so few when it is an error that took the others.
func formWindow(cursor, n, room int) (first, count int, above, below bool) {
	if room >= n {
		return 0, n, false, false
	}
	if room < 3 {
		// No row to spare for a marker: the fields alone. Only a terminal
		// shorter than wt supports gets here.
		return max(0, cursor-room+1), room, false, false
	}
	for first = 0; first < n; first++ {
		above = first > 0
		rows := room
		if above {
			rows--
		}
		count = min(rows, n-first)
		if below = first+count < n; below {
			count = rows - 1
		}
		if cursor < first+count {
			break
		}
	}
	return first, count, above, below
}

// endCut shortens s to w runes, the last of them an ellipsis.
func endCut(s string, w int) string {
	if runes := []rune(s); len(runes) > w && w > 0 {
		return string(runes[:w-1]) + "…"
	}
	return s
}

// modelFormLayout is what modelFormView draws round the fields, and whether
// there are any fields to draw.
type modelFormLayout struct {
	// head is the tab bar and the title; foot the error, when there is one,
	// and the key hints. errBlock is the error alone, wrapped.
	head, foot, errBlock string
	// room is how many rows the fields have between the two.
	room int
	// errorAlone is true when the error is so long that head and foot leave
	// the fields fewer than three rows — too few for the focused field and
	// the markers that count the fields off the screen (formWindow): the
	// error is then drawn by itself.
	errorAlone bool
}

// modelFormLayout measures the form for the terminal as it is now. The view
// and the key handler both ask it, so that "the error has the screen to
// itself" is one answer.
func (m *model) modelFormLayout() modelFormLayout {
	f := m.models.form
	width := max(m.width, 1)
	title := "Add a model"
	switch f.mode {
	case modelFormRegister:
		// The provider id is registry text no text input sanitized: made
		// printable for the title only (the save sends it as it is).
		title = "Register " + modeladmin.DeriveID(visible(f.value(mfProvider)), f.value(mfName))
	case modelFormEdit:
		title = "Edit " + visible(f.id)
	}
	switch {
	case f.saving && m.quitPending:
		// The quit was taken; it waits for the write (leave).
		title += "  (saving, then quitting...)"
	case f.saving:
		title += "  (saving...)"
	}
	var l modelFormLayout
	if f.err != "" {
		l.errBlock = themes.ErrorStyle(m.theme).Render(editorkit.WrapText(f.err, width))
		l.foot = l.errBlock + "\n"
	}
	dim := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenDim))
	l.head = tabBar(m.theme, TabModels) + "\n" + editorkit.WrapText(title, width) + "\n"
	hints := dim.Render(editorkit.FitHints(m.width, modelFormHints))
	// While the add form's Provider choice is the field being changed, a
	// line above the key hints says where the provider it lacks is added. It
	// is a row the fields lose on a short terminal, so it is drawn only
	// where they keep three (the focused field and the two markers), and
	// never beside an error, which has its own rule for that below.
	pairing := ""
	if f.mode == modelFormAdd && f.cursor == mfProvider && f.err == "" {
		pairing = dim.Render(editorkit.FitHints(m.width, modelFormPairingHints)) + "\n"
	}
	l.room = mfCount
	if m.height <= 0 {
		l.head, l.foot = l.head+"\n", "\n"+l.foot+pairing+hints
		return l
	}
	if pairing != "" && m.height-lipgloss.Height(l.head+pairing+hints) < 3 {
		pairing = ""
	}
	l.foot += pairing + hints
	// head ends with a line break, so this is the lines of the two.
	used := lipgloss.Height(l.head + l.foot)
	// A blank line under the title and above the hints, when the terminal
	// has the two rows to spare.
	if m.height >= used+mfCount+2 {
		l.head, l.foot, used = l.head+"\n", "\n"+l.foot, used+2
	}
	l.room = min(mfCount, m.height-used)
	if l.room < 3 && f.err != "" {
		// One or two fields with no marker would read as the whole form, and
		// the error stays until the next save.
		l.errorAlone = true
	}
	if l.room < 1 {
		l.room = 1
	}
	return l
}

// modelFormErrorHint is the key hint under an error that has the screen to
// itself.
const modelFormErrorHint = "press a key to go back to the form"

// modelFormView renders the form inside the terminal: the tab bar, a title,
// as many fields as fit — always the one under the cursor — an error when
// there is one, and the key hints. Bubble Tea drops a too-tall view's top
// lines, so on a short terminal the fields scroll instead, with a marker for
// the ones above and below (formWindow). Nothing is cut silently: the title
// wraps, a fixed value too long for its row loses its middle, and a field
// that is not being edited shows the start of its value and an ellipsis.
//
// A refusal can be longer than a short terminal has lines beside the form —
// an id the registry holds twice is named with both providers and the file to
// fix, nine lines at 40 columns. When it leaves the fields fewer than three
// rows it has the screen to itself, under the tab bar, and the next key
// brings the fields back (updateModelForm): a form squeezed to a field or two
// round it, with no row for a marker, would hide the others unannounced.
// The hint that says so is always the last line: an error too tall even for
// that (a long registry path) loses lines from its middle, behind a marker
// that counts them, and keeps the end of the path (tuilayout.MessageAlone).
func (m *model) modelFormView() string {
	f := m.models.form
	width := max(m.width, 1)
	l := m.modelFormLayout()
	dim := lipgloss.NewStyle().Foreground(m.theme.Token(themes.TokenDim))
	if l.errorAlone {
		return tuilayout.MessageAlone(tabBar(m.theme, TabModels), l.errBlock, modelFormErrorHint, width, m.height, dim)
	}
	first, count, above, below := formWindow(f.cursor, mfCount, l.room)
	var fields []editorkit.FormField
	for field := first; field < first+count; field++ {
		value := f.value(field)
		switch {
		case field == mfContext && f.isNative():
			value = "(its agent's own)"
		case !f.editable(field):
			// A fixed value can be the provider id, registry text that is
			// no text input's value: made printable where it is drawn.
			value = middleCut(visible(value), m.modelFieldRoom(field))
		case isChoice(field):
			// The add form's providers are the registry's ids: made
			// printable where they are drawn, sent as they are.
			shown := visible(value)
			if shown == "" {
				shown = map[int]string{mfLocation: "(the provider's)", mfSubPeriod: "(none)"}[field]
			}
			value = "< " + shown + " >"
		case field == f.cursor:
			value = f.text[field].View()
		case field == mfContext && value == "":
			// The list says 262k* for a model that states none; the field
			// says what empty means, as the choice fields do.
			value = "(default " + windows.Short(windows.DefaultFloor) + ")"
		default:
			value = endCut(value, m.modelFieldRoom(field))
		}
		fields = append(fields, editorkit.FormField{Label: modelFormLabels[field], Value: value, Focus: field == f.cursor})
	}
	// editorkit.RenderFormFields ends every row with a newline; the last one's goes,
	// so that clipping does not pad an empty line under the fields.
	rows := tuilayout.Clip(strings.TrimRight(editorkit.RenderFormFields(m.theme, fields), "\n"), width)
	if above {
		rows = dim.Render(fmt.Sprintf("  ↑ %d more", first)) + "\n" + rows
	}
	if below {
		rows += "\n" + dim.Render(fmt.Sprintf("  ↓ %d more", mfCount-first-count))
	}
	return l.head + rows + "\n" + l.foot
}
