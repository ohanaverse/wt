package modeladmin

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/ohanaverse/local-ai-setup/wt/internal/config"
	"github.com/ohanaverse/local-ai-setup/wt/internal/localmodels"
)

// The names of a model's inputs, as FieldError reports them. They are the
// CLI's flag names, so an error reads the same from a flag and from the form.
const (
	FieldProvider           = "provider"
	FieldName               = "name"
	FieldID                 = "id"
	FieldFamily             = "family"
	FieldTags               = "tags"
	FieldLocation           = "location"
	FieldInputPrice         = "input-price"
	FieldCachePrice         = "cache-price"
	FieldOutputPrice        = "output-price"
	FieldSubscriptionPrice  = "subscription-price"
	FieldSubscriptionPeriod = "subscription-period"
	FieldDraft              = "draft"
	FieldSource             = "source"
	FieldServeArg           = "serve-arg"
	FieldContextWindow      = "context-window"
)

// FieldError is a value the user gave that cannot be used. Field names the
// input, so the form can put the cursor on it.
type FieldError struct {
	Field string
	Msg   string
}

func (e *FieldError) Error() string { return e.Msg }

func fieldErr(field, format string, args ...any) error {
	return &FieldError{Field: field, Msg: fmt.Sprintf(format, args...)}
}

// Fields are a model's editable fields as the user typed them: a flag's
// value or a form input. A nil field was not given and is left alone. An
// empty one clears the key, except Family, which a model must have.
type Fields struct {
	Family             *string
	Tags               *string // comma-separated
	Location           *string // local, cloud, or "" to inherit the provider's
	InputPrice         *string // $ per million tokens
	CachePrice         *string
	OutputPrice        *string
	SubscriptionPrice  *string
	SubscriptionPeriod *string // month or year
	Source             *string // manual or curated; edit only (add sets manual itself)
	// ServeArgs is the model's serve_args, one argv element per entry (a
	// flag and its value are two): nil is not given, an empty list clears
	// the key. mtplx models only (config.ServeArgsProblems).
	ServeArgs *[]string
	// ContextWindow is the model's context_window in tokens: nil is not
	// given, 0 clears the key, a negative number is refused.
	ContextWindow *int
}

// Empty reports whether no field was given.
func (f Fields) Empty() bool {
	return f.Family == nil && f.Tags == nil && f.Location == nil && f.InputPrice == nil && f.CachePrice == nil &&
		f.OutputPrice == nil && f.SubscriptionPrice == nil && f.SubscriptionPeriod == nil && f.Source == nil && f.ServeArgs == nil && f.ContextWindow == nil
}

// priceKeys maps each price field to its key in the model row.
var priceKeys = []struct{ field, key string }{
	{FieldInputPrice, "cost.input_price_per_million"},
	{FieldCachePrice, "cost.cache_price_per_million"},
	{FieldOutputPrice, "cost.output_price_per_million"},
	{FieldSubscriptionPrice, "cost.subscription_price"},
}

func (f Fields) price(field string) *string {
	switch field {
	case FieldInputPrice:
		return f.InputPrice
	case FieldCachePrice:
		return f.CachePrice
	case FieldOutputPrice:
		return f.OutputPrice
	}
	return f.SubscriptionPrice
}

// patch turns the fields into the keys to set and the keys to delete on a
// model row (config.RegistryDoc.PatchModel's arguments). It checks each field
// by itself; the one rule that needs two fields is checkSubscription's.
func (f Fields) patch() (set map[string]any, unset []string, err error) {
	set = map[string]any{}
	if f.Family != nil {
		family := strings.TrimSpace(*f.Family)
		if family == "" {
			return nil, nil, fieldErr(FieldFamily, "family is required")
		}
		set["family"] = family
	}
	if f.Tags != nil {
		tags := config.ParseFilterList(*f.Tags)
		if tags == nil {
			tags = []string{}
		}
		set["tags"] = tags
	}
	if f.Location != nil {
		switch loc := strings.TrimSpace(*f.Location); loc {
		case "":
			unset = append(unset, "location")
		case string(config.LocationLocal), string(config.LocationCloud):
			set["location"] = loc
		default:
			return nil, nil, fieldErr(FieldLocation, "location must be local or cloud, got %q", loc)
		}
	}
	for _, p := range priceKeys {
		text := f.price(p.field)
		if text == nil {
			continue
		}
		price, given, err := ParsePrice(p.field, *text)
		if err != nil {
			return nil, nil, err
		}
		if given {
			set[p.key] = price
		} else {
			unset = append(unset, p.key)
		}
	}
	if f.SubscriptionPeriod != nil {
		switch period := strings.TrimSpace(*f.SubscriptionPeriod); period {
		case "":
			unset = append(unset, "cost.subscription_period")
		case "month", "year":
			set["cost.subscription_period"] = period
		default:
			return nil, nil, fieldErr(FieldSubscriptionPeriod, "subscription period must be month or year, got %q", period)
		}
	}
	if f.Source != nil {
		switch src := strings.TrimSpace(*f.Source); src {
		case string(config.SourceManual), string(config.SourceCurated):
			set["source"] = src
		default:
			return nil, nil, fieldErr(FieldSource, "source must be manual or curated, got %q", src)
		}
	}
	if f.ServeArgs != nil {
		if len(*f.ServeArgs) == 0 {
			unset = append(unset, "serve_args")
		} else {
			set["serve_args"] = slices.Clone(*f.ServeArgs)
		}
	}
	if f.ContextWindow != nil {
		switch {
		case *f.ContextWindow < 0:
			return nil, nil, fieldErr(FieldContextWindow, "context window must not be negative, got %d", *f.ContextWindow)
		case *f.ContextWindow == 0:
			unset = append(unset, "context_window")
		default:
			set["context_window"] = *f.ContextWindow
		}
	}
	return set, unset, nil
}

// checkServeArgs refuses serve_args that provider cannot take, naming the
// flag the way a user typed it (--serve-arg).
func checkServeArgs(providerID string, args []string) error {
	if problems := config.ServeArgsProblems(providerID, args); len(problems) > 0 {
		return fieldErr(FieldServeArg, "%s", problems[0])
	}
	return nil
}

// MaxContextWindow is the largest window the form accepts: 1 Mi tokens, what
// a "1M" window really is. The registry takes up to math.MaxInt32, but no
// model serves more than a million tokens, so a larger typed number is a slip
// and is refused rather than stored.
const MaxContextWindow = 1 << 20

// ParseContextWindow reads a form's Context text. Empty is not given; 0 is
// given and clears the window; a whole number of tokens from 1 to
// MaxContextWindow is the window. Anything else — a suffix (262k), a
// separator (262,144), a fraction, a negative — is a FieldError on
// FieldContextWindow, as is a number above MaxContextWindow, which names the
// ceiling.
func ParseContextWindow(text string) (tokens int, given bool, err error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, false, nil
	}
	// 64 bits: a number that is merely too large must read as one, and not
	// as "not a number".
	n, perr := strconv.ParseUint(text, 10, 64)
	switch {
	case errors.Is(perr, strconv.ErrRange) || perr == nil && n > MaxContextWindow:
		return 0, false, fieldErr(FieldContextWindow, "context window must be at most %d tokens here; a larger window is set with `wt-model model edit --context-window`", MaxContextWindow)
	case perr != nil:
		return 0, false, fieldErr(FieldContextWindow, "context window must be a whole number of tokens from 1; 0 clears it")
	}
	return int(n), true, nil
}

// ParsePrice reads a price a user typed: empty is "no price" (given false);
// otherwise a finite number that is not negative. An error names the field
// as the flag is spelled.
func ParsePrice(field, text string) (price float64, given bool, err error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, false, nil
	}
	price, perr := strconv.ParseFloat(text, 64)
	switch {
	case perr != nil && !math.IsInf(price, 0):
		return 0, false, fieldErr(field, "%s must be a number, got %q", field, text)
	case math.IsNaN(price) || math.IsInf(price, 0):
		return 0, false, fieldErr(field, "%s must be finite", field)
	case price < 0:
		return 0, false, fieldErr(field, "%s must not be negative", field)
	}
	return price, true, nil
}

// checkSubscription is the one rule over two fields: a subscription price
// needs a period. price and period are the row's values once the patch is
// applied.
func checkSubscription(hasPrice bool, period string) error {
	if hasPrice && period != "month" && period != "year" {
		return fieldErr(FieldSubscriptionPeriod, "a subscription price needs a subscription period (month or year)")
	}
	return nil
}

// DeriveID is the id `wt-model model add` gives a model when --id does not. A model
// of a local provider gets config.DiscoveredModelID: the id wt already lists,
// routes and keeps history under for that artifact, so registering a model
// that is on disk does not change its id. Any other provider gets the rule
// for a cloud id, the provider and the name with each "/" in the name
// spelled "--", kept so ids and existing history keep matching. That
// includes a native provider's model (auth.type "native": an agent's own
// provider row, such as claude): wt writes "--" there too, so that every
// derived cloud id has one "/"; --id gives any other spelling. The one id
// with no "/" is a claude-subscription model's (decision 5, #597): the bare
// real Claude id, which is its model name.
func DeriveID(providerID, modelName string) string {
	if config.IsSubscriptionProvider(providerID) {
		return modelName
	}
	if localmodels.Family(providerID) != "" {
		return config.DiscoveredModelID(providerID, modelName)
	}
	return providerID + "/" + strings.ReplaceAll(modelName, "/", "--")
}
