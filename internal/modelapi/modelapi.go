// Package modelapi holds the wire types shared by the wt-model server and its
// clients. It imports only the standard library so any side can depend on it.
// The contract fixture is docs/contracts/model-api.sample.json.
//
// Compatibility within one APIMajor: a minor version may add optional fields
// to any response and to any request body. A server therefore ignores unknown
// request fields, treats an empty request body as an empty JSON object, and
// refuses a body carrying data after its first JSON value; a client ignores
// unknown response fields.
package modelapi

import (
	"strings"
	"time"
	"unicode"
)

const (
	// APIMajor is the wire API's major version; a client refuses a server
	// whose Ping reports a different one.
	APIMajor = 1
	// SchemaVersion is the catalog document's schema version. A client refuses
	// a server older than it (the new fields and endpoints it relies on are
	// absent there) as well as one newer. Schema 3 replaced the tier fields
	// of a row and a candidate with the score_* fields.
	SchemaVersion = 3
	// ClientServerEpoch is the compatibility epoch of the session client and
	// the model server. Raise it by one in any change that needs both sides
	// updated and does not already raise APIMajor or SchemaVersion; a client
	// and a server whose epochs differ are out of step. The ping carries it
	// (an older server omits it, read as 0). While it is 1, an absent epoch
	// is not judged; when ClientServerEpoch is raised above 1, change the
	// `p.Epoch != 0` guard in versioncheck.Compare to treat 0 as differing
	// (a server that predates epochs cannot speak the new epoch's API).
	ClientServerEpoch = 1
)

// TokenGrants are the scopes of the token that authenticated a request, as
// the server holds them (a default token demoted by index.toml reports both
// false).
type TokenGrants struct {
	HeaderMode bool `json:"header_mode"`
	Admin      bool `json:"admin"`
	// LocalOnly restricts the token to local models.
	LocalOnly bool `json:"local_only"`
}

// The names Ping.LocalProtections lists.
const (
	// ProtectionNoPromptStorage: requests are forwarded with a LiteLLM key
	// that stores no prompts, and it passed its last check.
	ProtectionNoPromptStorage = "no_prompt_storage"
	// ProtectionNoWebSearch: web search is taken out of a request.
	ProtectionNoWebSearch = "no_web_search"
	// ProtectionLoopbackBackendsOnly: a model is served only by a route to a
	// loopback address of the host.
	ProtectionLoopbackBackendsOnly = "loopback_backends_only"
	// ProtectionNoCallbacks: nothing of the LiteLLM proxy's settings would
	// send a request, or a copy of it, elsewhere.
	ProtectionNoCallbacks = "no_callbacks"
)

// Ping is the reply to the server's liveness/version probe.
type Ping struct {
	APIMajor int    `json:"api_major"`
	Schema   int    `json:"schema"`
	Server   string `json:"server"`
	// TokenGrants are the grants of the token that authenticated THIS ping.
	// An older server omits it (nil), which a controller reads as "the server
	// is older than this build".
	TokenGrants *TokenGrants `json:"token_grants,omitempty"`
	// SubscriptionPassthrough is true when the server accepts the header
	// mode (x-wt-model-token beside the client's own claude.ai login). It is
	// omitted when off, so an off server and an older one look the same.
	SubscriptionPassthrough bool `json:"subscription_passthrough,omitempty"`
	// TLSOff is set only when TLS was configured ([gateway] tls_cert and
	// tls_key) and serve fell back to plain http because the certificate is
	// expired or not yet valid: the fixed reason ("certificate expired
	// 2026-11-01", "certificate not valid until …"), a date, never
	// certificate bytes. A client then knows its connection is plain http.
	TLSOff string `json:"tls_off,omitempty"`
	// Version and Commit identify the server's build; both are omitted for an
	// unstamped (unknown) build and by an older server.
	Version string `json:"version,omitempty"`
	Commit  string `json:"commit,omitempty"`
	// Epoch is the server's ClientServerEpoch; omitted by an older server.
	Epoch int `json:"epoch,omitempty"`
	// LocalProtections names what keeps the requests of THIS ping's token on
	// the server's host (the Protection constants), each only while in force.
	// Omitted for a token that is not local-only, when none is in force and
	// by an older server: a missing name always means "not protected".
	LocalProtections []string `json:"local_protections,omitempty"`
}

// Price is a model's per-token price, in the unit config.PriceInForce uses.
type Price struct {
	Input  *float64 `json:"input,omitempty"`
	Cache  *float64 `json:"cache,omitempty"`
	Output *float64 `json:"output,omitempty"`
	// TimePriced is true when the model has time-windowed prices, so the
	// figure above is the one in force at the catalog's Generated time.
	TimePriced bool `json:"time_priced,omitempty"`
}

// Row states.
const (
	StateRunning = "running"
	StateLoading = "loading"
	StateStopped = "stopped"
	StateBlocked = "blocked"
	StateUnknown = "unknown"
)

// Row actions: what selecting the row would do.
const (
	ActionLaunch = "launch"
	ActionStart  = "start"
	ActionBlock  = "block"
)

// KindAlias is the Kind of an alias row (#596): a gateway id that names one
// model (an alias) or several in priority order (a group). An older client
// ignores Kind and sees an ordinary row it can launch.
const KindAlias = "alias"

// AliasTarget is one target of an alias row: a registry model id, its
// LiteLLM deployment order (1 first; targets with equal order share the
// requests; a lower order is tried first, measured on LiteLLM 1.109.1) and the
// target row's provider, location, state and effective context window with its
// source (ContextSource; both zero only when the target's row is missing or native).
type AliasTarget struct {
	ID         string `json:"id"`
	Order      int    `json:"order"`
	ProviderID string `json:"provider_id"`
	Location   string `json:"location"`
	State      string `json:"state"`
	Context    int    `json:"context,omitempty"`
	// ContextSource is where Context came from: "set", "derived" or "default".
	ContextSource string `json:"context_source,omitempty"`
}

// Row is one model in the catalog.
type Row struct {
	ID string `json:"id"`
	// GatewayID is the id the gateway routes the model by; "" for a native
	// row, which never goes through the gateway.
	GatewayID string `json:"gateway_id"`
	// Native marks a model whose provider authenticates natively.
	Native bool `json:"native,omitempty"`
	// Order is the model's place in the registry (discovered rows follow the
	// registry's, by id); clients list rows in this order.
	Order int `json:"order"`
	// Routed is whether the gateway lists the model; nil when the server
	// could not ask LiteLLM, so a client must not read it as false.
	Routed      *bool    `json:"routed,omitempty"`
	Family      string   `json:"family"`
	ProviderID  string   `json:"provider_id"`
	ModelName   string   `json:"model_name"`
	Location    string   `json:"location"`
	Tags        []string `json:"tags"`
	Registered  bool     `json:"registered"`
	Discovered  bool     `json:"discovered"`
	State       string   `json:"state"`
	Action      string   `json:"action"`
	BlockReason string   `json:"block_reason,omitempty"`
	Confidence  string   `json:"confidence,omitempty"`
	// IdentityName and IdentityFamily are the identity catalog's keys for the
	// row; empty for an unmatched row and for an alias.
	IdentityName   string `json:"identity_name,omitempty"`
	IdentityFamily string `json:"identity_family,omitempty"`
	// The score fields come from the scores file. ScoreDisplay is the cell
	// text (at most MaxScoreDisplay runes), ScoreSort the number rows order by
	// (a pointer: 0 is a score), ScoreLabel and ScoreSummary the scorer's
	// words (MaxScoreLabel and MaxScoreSummary runes). ScoreRated is whether
	// the scorer rates the model; ScoreInherited marks a local row scored
	// through its identity rather than by itself.
	ScoreDisplay   string   `json:"score_display,omitempty"`
	ScoreSort      *float64 `json:"score_sort,omitempty"`
	ScoreLabel     string   `json:"score_label,omitempty"`
	ScoreSummary   string   `json:"score_summary,omitempty"`
	ScoreRated     bool     `json:"score_rated,omitempty"`
	ScoreInherited bool     `json:"score_inherited,omitempty"`
	Context        int      `json:"context,omitempty"`
	// ContextSource is where Context came from: "set", "derived" or "default"; absent with Context.
	ContextSource string   `json:"context_source,omitempty"`
	Protocols     []string `json:"protocols"`
	Price         *Price   `json:"price,omitempty"`
	Sessions      int      `json:"sessions"`
	// Kind is KindAlias for an alias row and absent for a model row.
	Kind string `json:"kind,omitempty"`
	// Targets are an alias row's targets, in the alias's order; absent on a
	// model row. A redirect row (RedirectTo set) carries the targets of the
	// alias it redirects to.
	Targets []AliasTarget `json:"targets,omitempty"`
	// RedirectTo is the alias id an alias row redirects to (#687, `wt-model
	// alias rename` left it behind); absent on every other row. The row stays
	// launchable: running sessions and unchanged profiles keep working. Added
	// to schema 2 without a bump: an older client ignores the key.
	RedirectTo string `json:"redirect_to,omitempty"`
}

// Pricing describes the OpenRouter price refresh.
type Pricing struct {
	// Updated is the RFC 3339 time of the newest price stamp; absent when
	// prices were never refreshed.
	Updated string `json:"updated,omitempty"`
}

// Catalog is the model list document.
type Catalog struct {
	Schema    int               `json:"schema"`
	Generated string            `json:"generated"`
	Providers map[string]string `json:"providers"`
	Rows      []Row             `json:"rows"`
	// Pricing is present exactly when some model is priced from OpenRouter.
	Pricing *Pricing `json:"pricing,omitempty"`
	// Scores says what the scores file gave: always present, empty when there
	// is nothing to report.
	Scores ScoresInfo `json:"scores"`
	// SessionTokens counts the live client sessions by the name of the token
	// that registered them (a name, never a value; the server derives it from
	// the authenticated request). A server that reports it always sends the
	// member, an empty object when no session is live; a server that predates
	// it omits it, so a client reads absent (nil) as "unknown", never "none".
	SessionTokens map[string]int `json:"session_tokens"`
}

// Caps on the score strings, in runes. The host clamps to them and a client
// clamps again (the server is a remote party), both through ClampScore.
const (
	MaxScoreDisplay  = 12
	MaxScoreLabel    = 24
	MaxScoreSummary  = 120
	MaxScoresProblem = 200
	MaxScoresName    = 40
)

// ScoresInfo is the scores file's status: the scorer that wrote it, when, and
// one line saying why there are no usable scores or what looks off. Every key
// is absent when empty.
type ScoresInfo struct {
	Scorer      string `json:"scorer,omitempty"`
	GeneratedAt string `json:"generated_at,omitempty"`
	Problem     string `json:"problem,omitempty"`
}

// CleanLine is s as one printable line: tab, newline and carriage return
// become a space, every other control rune and every bidi control rune is
// dropped, and runs of white space collapse to one space. It is the rule for
// text from outside wt before it reaches a terminal; modelping.Clean,
// cleanup.Flatten and ClampScore are it.
func CleanLine(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' || r == '\r' {
			return ' '
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// ClampScore is CleanLine cut to at most max runes, with a space the cut
// leaves at the end dropped (max <= 0 gives ""). The host, the client wall and
// the session screens all call it.
func ClampScore(s string, max int) string {
	if max <= 0 {
		return ""
	}
	s = CleanLine(s)
	if r := []rune(s); len(r) > max {
		s = strings.TrimRight(string(r[:max]), " ")
	}
	return s
}

// OthersAnswer names the other resident models the caller agrees to stop.
type OthersAnswer struct {
	Stop []string `json:"stop"`
}

// OthersDecision is the caller's decision about the other resident models a
// start would share memory with, as the start engine reads it
// (lifecycle.OthersAnswer is an alias of it). It is not a wire type and has no
// JSON form: the request carries OthersAnswer. It lives here, a leaf both the
// session screens and the engine import, so the screens need not link the
// engine for three fields. Decided false is the question not yet asked;
// decided with an empty Stop keeps them all and starts; Stop lists the model
// ids the user saw and approved stopping.
type OthersDecision struct {
	Decided bool
	Stop    []string
}

// StartRequest asks the server to start a model.
type StartRequest struct {
	Model        string        `json:"model"`
	AllowReplace bool          `json:"allow_replace"`
	Others       *OthersAnswer `json:"others,omitempty"`
}

// StopRequest asks the server to stop a model.
type StopRequest struct {
	Model        string `json:"model"`
	ConfirmInUse bool   `json:"confirm_in_use"`
	// Session is the requester's client session id: it is left out of the
	// in-use check and of Problem.Sessions, so a session stopping a model only
	// it uses needs no ConfirmInUse.
	Session string `json:"session,omitempty"`
}

// JobRef names a job the server accepted.
type JobRef struct {
	ID string `json:"id"`
}

// Job states.
const (
	JobQueued    = "queued"
	JobRunning   = "running"
	JobSucceeded = "succeeded"
	JobFailed    = "failed"
	JobCancelled = "cancelled"
)

// StepStillFinishing begins the step of a stop the provider accepted but has
// not finished (style guide S5): the job succeeds and its step reads this,
// then ": " and the engine's text. It is not an error code.
const StepStillFinishing = "still finishing"

// JobStatus is a job's current state.
type JobStatus struct {
	ID      string     `json:"id"`
	Kind    string     `json:"kind"`
	Model   string     `json:"model"`
	State   string     `json:"state"`
	Step    string     `json:"step"`
	Created string     `json:"created"`
	Updated string     `json:"updated"`
	Result  *JobResult `json:"result,omitempty"`
}

// JobList is the answer of GET /control/v1/jobs: the queued and running jobs,
// oldest first. Jobs is always present, [] when none is active.
type JobList struct {
	Jobs []JobStatus `json:"jobs"`
}

// JobResult is a finished job's outcome.
type JobResult struct {
	OK    bool     `json:"ok"`
	Error *Problem `json:"error,omitempty"`
}

// Candidate is one ranked registry model, the answer's row of
// GET /control/v1/candidates. Score is absent for an unscored model.
type Candidate struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Location string `json:"location"`
	// Label and ScoreDisplay are the scorer's label (MaxScoreLabel runes) and
	// cell text (MaxScoreDisplay runes); Score stays the raw sort.
	Label              string   `json:"label,omitempty"`
	ScoreDisplay       string   `json:"score_display,omitempty"`
	Confidence         string   `json:"confidence,omitempty"`
	Score              *float64 `json:"score,omitempty"`
	Rated              bool     `json:"rated,omitempty"`
	OpenWeights        bool     `json:"open_weights,omitempty"`
	Context            int      `json:"context,omitempty"`
	OutputPerMillion   *float64 `json:"output_per_million,omitempty"`
	Subscription       *float64 `json:"subscription,omitempty"`
	SubscriptionPeriod string   `json:"subscription_period,omitempty"`
	// Flags is always present, [] when the model has none.
	Flags []string `json:"flags"`
}

// CandidateList is the answer of GET /control/v1/candidates. Scores is always
// present ({}, only when there is nothing to report: a host whose scores file
// is missing sends {"problem": "no scores file"}, not {}); StaleSources and
// Candidates are always present.
type CandidateList struct {
	Scores       ScoresInfo  `json:"scores"`
	StaleSources []string    `json:"stale_sources"`
	Candidates   []Candidate `json:"candidates"`
}

// SpendRow is one model's totals in the window.
type SpendRow struct {
	Model            string  `json:"model"`
	Requests         int64   `json:"requests"`
	PromptTokens     int64   `json:"prompt_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
	Spend            float64 `json:"spend"`
}

// SpendReport is the answer of GET /control/v1/spend. Rows is always present;
// Unattributed counts requests logged without a model.
type SpendReport struct {
	Rows         []SpendRow `json:"rows"`
	Unattributed int64      `json:"unattributed"`
}

// Usage report values. UsageVersion is the report's own format version (it is
// not SchemaVersion, which stays put so an old pair keeps working); the
// durations bound the since window a request may ask for.
const (
	// UsageStatusOK: the spend log was read; the counts are the window's.
	UsageStatusOK = "ok"
	// UsageNotConfigured: nothing names the LiteLLM database. The report
	// carries no UsageReason for it (the host's error text can name host
	// paths); `wt-model usage` on the host prints the cause.
	UsageNotConfigured = "not_configured"
	// UsageUnavailable: the database is named but could not be read;
	// UsageReason says why.
	UsageUnavailable = "unavailable"

	UsageVersion = 1

	// MaxUsageSince is the longest window the server answers; MinUsageSince
	// the shortest.
	MaxUsageSince = 90 * 24 * time.Hour
	MinUsageSince = time.Minute
)

// ProfilesVersion is the profile document's own format version (not
// SchemaVersion, which stays put so an old pair keeps working). A client
// returns a document with a larger version unchanged; the session decides what
// to do about the skew.
const ProfilesVersion = 1

// The two profile files' names, as a ProfileDoc problem names them: a problem
// about a file starts with its name and a colon (ProfileProblemPrefix). The
// host words its problems with these and a session reads them back with the
// same, so a rewording cannot drift between the two.
const (
	ProfileAutoFile  = "profiles.toml"
	ProfileSlotsFile = "slot-profiles.toml"
)

// ProfileProblemPrefix is what a problem about file (ProfileAutoFile or
// ProfileSlotsFile) starts with.
func ProfileProblemPrefix(file string) string { return file + ":" }

// ProfileFile is one profile file as the host holds it. Text is the file's
// bytes exactly as written (comments, ordering, non-ASCII), so a client must
// not clean it.
type ProfileFile struct {
	Text string `json:"text"`
}

// ProfileDoc is the answer of GET /control/v1/profiles: the host's two profile
// files and a note for each one that could not be read or does not parse.
// Problems is never null. A missing file is empty Text, not a problem.
type ProfileDoc struct {
	ProfilesVersion int         `json:"profiles_version"`
	Automatic       ProfileFile `json:"automatic"`
	Slots           ProfileFile `json:"slots"`
	Problems        []string    `json:"problems"`
}

// UsageReport is the answer of GET /control/v1/usage: the traffic of every
// alias and the models that served it over the window (AsOf - SinceSeconds,
// AsOf], with AsOf an RFC 3339 UTC time read from the server's own clock.
// UsageStatus is "ok", "not_configured" or "unavailable"; when it is not "ok"
// the aliases still list their chains with zero counts and Models is empty.
// UsageReason says why only for "unavailable" (not_configured carries none).
// Aliases and Models are always present, as [] when empty.
type UsageReport struct {
	Version      int          `json:"version"`
	AsOf         string       `json:"as_of"`
	SinceSeconds int64        `json:"since_seconds"`
	UsageStatus  string       `json:"usage_status"`
	UsageReason  string       `json:"usage_reason,omitempty"`
	Aliases      []UsageAlias `json:"aliases"`
	Models       []UsageModel `json:"models"`
}

// UsageAlias is one gateway alias: its chain and what each target served.
// Requests and Errors total every logged row of the alias, matched to a
// target or not. Slot marks one of the four aliases Claude Code's model
// slots name (alias/claude-fable, alias/claude-opus, alias/claude-sonnet and
// alias/claude-haiku: usagereport.SlotAliasIDs); RedirectTo is set on a
// renamed alias that now points at another. Targets is always present.
type UsageAlias struct {
	ID         string        `json:"id"`
	Slot       bool          `json:"slot"`
	RedirectTo string        `json:"redirect_to,omitempty"`
	Requests   int64         `json:"requests"`
	Errors     int64         `json:"errors"`
	Targets    []UsageTarget `json:"targets"`
}

// UsageTarget is one target of an alias chain, or an extra row for traffic
// the chain does not explain. Served is the route string the proxy logged;
// InChain is false for a row whose model is no longer a target; Ambiguous is
// true when two targets share one route string, so the traffic is not split
// between them. Subscription marks a target whose provider is a
// subscription provider: its Spend is a list-price estimate, not a bill (an
// extra row never carries it). Last seen is an RFC 3339 UTC time, absent with
// no traffic.
type UsageTarget struct {
	ID               string  `json:"id,omitempty"`
	Served           string  `json:"served,omitempty"`
	Order            int     `json:"order"`
	ProviderID       string  `json:"provider_id,omitempty"`
	Location         string  `json:"location,omitempty"`
	InChain          bool    `json:"in_chain"`
	Ambiguous        bool    `json:"ambiguous,omitempty"`
	Subscription     bool    `json:"subscription,omitempty"`
	Requests         int64   `json:"requests"`
	Errors           int64   `json:"errors"`
	PromptTokens     int64   `json:"prompt_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
	Spend            float64 `json:"spend"`
	LastSeen         string  `json:"last_seen,omitempty"`
}

// UsageModel is one served model's totals across every model group. Model is
// the route string the proxy logged, "(none)" when a request under a named
// group logged none, and "(no model group)" for the one row every request
// with an empty model group collapses into (last; its Via is []). ID is the
// registry model it matches when exactly one does, and Subscription marks
// that model as a subscription provider's (Spend is then a list-price
// estimate). Via is the model groups that sent it traffic, sorted and always
// present: an alias, a model id a client requested directly, or any other
// logged group (a deleted alias, a typo) as its raw string.
type UsageModel struct {
	Model            string   `json:"model"`
	ID               string   `json:"id,omitempty"`
	Via              []string `json:"via"`
	Subscription     bool     `json:"subscription,omitempty"`
	Requests         int64    `json:"requests"`
	Errors           int64    `json:"errors"`
	PromptTokens     int64    `json:"prompt_tokens"`
	CompletionTokens int64    `json:"completion_tokens"`
	Spend            float64  `json:"spend"`
	LastSeen         string   `json:"last_seen,omitempty"`
}

// Problem codes.
const (
	CodeOccupied         = "occupied"
	CodeOthers           = "others"
	CodeOccupancyUnknown = "occupancy_unknown"
	CodeStillFinishing   = "still_finishing"
	CodeInUse            = "in_use"
	CodeStopped          = "stopped"
	CodeFailed           = "failed"
	CodeCancelled        = "cancelled"
	CodeUnknownModel     = "unknown_model"
	CodeBlocked          = "blocked"
)

// Problem describes why a job could not do what was asked.
type Problem struct {
	Code          string     `json:"code"`
	Message       string     `json:"message"`
	Occupants     []string   `json:"occupants,omitempty"`
	Others        []Resident `json:"others,omitempty"`
	OthersUnknown []string   `json:"others_unknown,omitempty"`
	Sessions      []string   `json:"sessions,omitempty"`
	// LocalMessage and LocalStarted are the server's own notes for a
	// local-only reader of a job and never travel: the fixed text to show in
	// place of Message (empty: one chosen by Code), and the targets of an alias
	// that had started before this failure.
	LocalMessage string   `json:"-"`
	LocalStarted []string `json:"-"`
}

// Resident is another model resident on the same backend.
type Resident struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Stoppable bool   `json:"stoppable"`
	// Figure is the memory the resident holds, as wt words it.
	Figure string `json:"figure,omitempty"`
}

// StoppableIDs is the ids of the residents the server can stop: what a stop
// answer approves.
func StoppableIDs(rs []Resident) []string {
	var ids []string
	for _, r := range rs {
		if r.Stoppable {
			ids = append(ids, r.ID)
		}
	}
	return ids
}

// SessionRegister announces a session and the models it uses.
type SessionRegister struct {
	ID     string   `json:"id"`
	Models []string `json:"models"`
}

// SessionBeat lists the models to add to a live session's set on a heartbeat;
// removing a model is a re-register (POST sessions).
type SessionBeat struct {
	Models []string `json:"models"`
}

// Control and gateway error codes beyond the job Problem codes above. A
// client may switch on any of them (rule J7), so each is a constant.
const (
	CodeBadRequest       = "bad_request"
	CodeUnauthorized     = "unauthorized"
	CodeNotFound         = "not_found"
	CodeMethodNotAllowed = "method_not_allowed"
	CodeUnknownJob       = "unknown_job"
	CodeUnknownSession   = "unknown_session"
	CodeProxyUnavailable = "proxy_unavailable"
	// CodeForbiddenScope: a valid named client token whose grants lack
	// admin was refused a control call that acts on state shared with other
	// clients (stop a model, cancel a job): 403 on the control API.
	CodeForbiddenScope = "forbidden_scope"
	// CodeSpendNotConfigured: nothing names the LiteLLM database, so no spend
	// can be read; CodeSpendUnavailable: the database is named but could not
	// be queried. Both answer 503, and neither message carries the connection
	// string.
	CodeSpendNotConfigured = "spend_not_configured"
	CodeSpendUnavailable   = "spend_unavailable"
	// The gateway's header-mode refusals (x-wt-model-token, #597), each a
	// 403 of type TypePermission: CodeSubscriptionOff, the host has not
	// turned subscription passthrough on; CodeSubscriptionInsecure, the peer
	// is neither loopback nor a TLS connection, or a forwarding header says
	// the client is remote or came over plain http; CodeSubscriptionNoLogin,
	// the Authorization header is not a claude.ai login. CodeSubscriptionTokenScope
	// is the same kind of 403 for a valid token whose grant lacks header_mode
	// (a named client token, #844); it is checked before the others.
	CodeSubscriptionOff        = "subscription_off"
	CodeSubscriptionInsecure   = "subscription_insecure"
	CodeSubscriptionNoLogin    = "subscription_no_login"
	CodeSubscriptionTokenScope = "subscription_token_scope"
	// CodeLocalOnlyRefused: a local-only token sent the gateway something off
	// its lists (a query, header, field, tool or content type): a 403 of type
	// TypePermission naming it. A model the token may not use is not this but
	// CodeUnknownModel, as if it did not exist.
	CodeLocalOnlyRefused = "local_only_refused"
	// CodeLocalKeyUnavailable: the server has no checked key under which the
	// proxy stores no prompts, so it forwards nothing of a local-only token:
	// a 503 of type TypeAPI.
	CodeLocalKeyUnavailable = "local_key_unavailable"
)

// Shared error wording and the OpenAI-style error types.
const (
	// MsgUnauthorized is the one wording of a 401, control API and gateway.
	MsgUnauthorized = "missing or wrong bearer token"
	// MsgNotFound and MsgMethodNotAllowed word the control API's routing errors.
	MsgNotFound         = "no such control endpoint"
	MsgMethodNotAllowed = "method not allowed for this control endpoint"
	// MsgForbiddenScope words the control API's 403 for a token without the
	// admin grant. Fixed text: no token name, no value.
	MsgForbiddenScope = "this token may not stop models or cancel jobs; use the host's default token or ask the host for one made with --admin"
	// MsgProxyUnavailable is the gateway's 503 wording.
	MsgProxyUnavailable = "model proxy is restarting"
	// MsgLocalKeyUnavailable words the gateway's 503 for a local-only request
	// with no usable local key. Fixed text: the reason is in serve's log.
	MsgLocalKeyUnavailable = "local-only requests are refused: the model server has no usable key that stores no prompts"
	// MsgPathNotServed is the gateway's 404 wording for a path off its
	// allowlist.
	MsgPathNotServed = "path is not served by the gateway"
	// MsgSpendNotConfigured is the spend endpoint's fixed 503 wording when
	// nothing names the LiteLLM database (or this server cannot read spend):
	// fixed text, never a wrapped error, which can name host paths.
	MsgSpendNotConfigured = "spend is not configured on the model server"
	// MsgSubscriptionOff, MsgSubscriptionInsecure and MsgSubscriptionNoLogin
	// word the gateway's header-mode 403s. Fixed text: none ever carries a
	// header value.
	MsgSubscriptionOff      = "subscription passthrough is off on this model server"
	MsgSubscriptionInsecure = "a Claude login is accepted only from a loopback peer or over TLS"
	MsgSubscriptionNoLogin  = "the Authorization header is not a Claude login (Bearer sk-ant-oat...)"
	// MsgSubscriptionTokenScope words the 403 for a valid token that may not
	// use the header mode. Fixed text: no token name, no value.
	MsgSubscriptionTokenScope = "this token may not use the subscription; ask the host for one made with --header-mode"
	// MsgLocalOnlyRefused starts the wording of a local_only_refused 403; what
	// was refused, in the client's own words and cut short, follows it.
	MsgLocalOnlyRefused = "this token may use local models only, and the gateway does not accept "

	TypeAuthentication = "authentication_error"
	TypeAPI            = "api_error"
	TypeInvalidRequest = "invalid_request_error"
	TypePermission     = "permission_error"
)

// ErrorObject is the object inside every non-2xx control response.
type ErrorObject struct {
	Message string `json:"message"`
	Code    string `json:"code"`
}

// APIError is the body of every non-2xx control response:
// {"error": {"message": "...", "code": "..."}}.
type APIError struct {
	Error ErrorObject `json:"error"`
}

// Err makes the body usable as a Go error for a client.
func (e APIError) Err() error { return &ResponseError{Message: e.Error.Message, Code: e.Error.Code} }

// ResponseError is a decoded control error as a Go error.
type ResponseError struct {
	Message string
	Code    string
}

func (e *ResponseError) Error() string { return e.Message }

// GatewayErrorObject is the object inside a gateway-authored /v1 error.
type GatewayErrorObject struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    string `json:"code"`
}

// GatewayError is the OpenAI-style body of an error the gateway itself
// writes: {"error": {"message": "...", "type": "...", "code": "..."}}.
type GatewayError struct {
	Error GatewayErrorObject `json:"error"`
}

// ErrorCodes lists every error code a handler may write (job Problem codes
// included); a test keeps the handlers inside it.
var ErrorCodes = []string{
	CodeOccupied, CodeOthers, CodeOccupancyUnknown, CodeStillFinishing, CodeInUse,
	CodeStopped, CodeFailed, CodeCancelled, CodeUnknownModel, CodeBlocked,
	CodeBadRequest, CodeUnauthorized, CodeNotFound, CodeMethodNotAllowed,
	CodeUnknownJob, CodeUnknownSession, CodeProxyUnavailable, CodeForbiddenScope,
	CodeSpendNotConfigured, CodeSpendUnavailable,
	CodeSubscriptionOff, CodeSubscriptionInsecure, CodeSubscriptionNoLogin,
	CodeSubscriptionTokenScope, CodeLocalOnlyRefused, CodeLocalKeyUnavailable,
}
