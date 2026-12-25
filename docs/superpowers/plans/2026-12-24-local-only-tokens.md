# Local-only client tokens: implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `wt-model token add NAME --local-only` makes a token that can see and use only local models, enforced by the model server.

**Architecture:** The restriction is carried by the token's filename (`tokens/NAME.local`) into `tokenfile.Entry.LocalOnly`. `modelserver` owns one "is this name local" predicate and a check of LiteLLM's deployments; `modelgateway` gets a separate default-deny path for local-only requests; each control handler filters with the same predicate.

**Tech Stack:** Go 1.26.7, `net/http`, `httputil.ReverseProxy`, LiteLLM 1.113.3 (installed).

**Spec:** `docs/superpowers/specs/2026-12-24-local-only-tokens-design.md`, including its "Amendments" section.

## Global Constraints

- Unrestricted tokens take today's code path unchanged; their bodies are streamed, never read.
- For a local-only token, anything not listed is refused (headers are the exception: unlisted ones are dropped).
- "Local" is the registry `location`; ollama `:cloud` and `-cloud` tags are cloud whatever the row says.
- A model the token cannot use answers `unknown model %q` (`modelapi.CodeUnknownModel`), the same as one that does not exist.
- A deployment list is cached at most 5 seconds; a failed read is never cached.
- Nothing logs a request, a header, a body or a token value.
- `local_only` is added to `modelapi.TokenGrants` without `omitempty`; no `SchemaVersion` or `ClientServerEpoch` bump.
- Every `Test*` has a `//` comment saying what it tests and why. A renamed function is grepped for in prose.
- `modelgateway` imports only `modelapi` and `tokenfile` from this module.
- Commit messages end with `Co-Authored-By: Claude Code <noreply@anthropic.com>`.

## Review Focus

1. A model started a moment ago: the first request must not be refused from a cached list. Test in Task 7.
2. The same token value under a restricted and an unrestricted name: it must never authenticate as unrestricted. Test in Task 2.
   A `.local` copy of the `default` value must make `default` local-only.
3. A local route with hand-added tuning (`timeout`, `rpm`): it must keep working. Test in Task 4.
4. LiteLLM down while the model name is local: a 503 "proxy unavailable", not "unknown model", and the next request asks again. Test in Task 7.
5. A heartbeat naming a discovered local model that is stopped: it must not be dropped, or auto-stop could take a model in use. Test in Task 8.

## Files

| File | Responsibility |
|---|---|
| `internal/agents/capture_test.go` (new) | Env-gated recorder of what each agent sends |
| `internal/modelgateway/testdata/agent-shapes/*.json` (new) | Recorded names only, never values |
| `internal/tokenfile/{store,writer}.go` | `.local` files and the `LocalOnly` grant |
| `internal/provider/cloudtag.go` (new) | `IsCloudTag`, moved down from `cloudsync` |
| `internal/litellm/localroute.go` (new) | Deployments, expected local route, matcher |
| `internal/modelserver/localonly.go` (new) | The name predicate, the cached `LocalPolicy` |
| `internal/modelgateway/localonly.go` (new) | Method/path/query/header policy, models list |
| `internal/modelgateway/localbody.go` (new) | Body field and tool-type allowlists, re-encoding |
| `internal/modelserver/{server,support,profiles,auth}.go`, `internal/modeljobs/modeljobs.go` | Control API filtering |
| `cmd/wt-model/token_named.go` and neighbours | The CLI |

---

### Task 1: Record what the agents send

The allowlists in Task 6 must come from evidence, not guesses.

**Files:**
- Create: `internal/agents/capture_test.go`
- Create: `internal/modelgateway/testdata/agent-shapes/{claude,codex,copilot,pi,opencode}.json`

**Interfaces:**
- Produces: one JSON file per agent:
  `{"agent":"claude","requests":[{"method":"POST","path":"/v1/messages","query":["beta=true"],"headers":["anthropic-beta"],"fields":["model"],"tool_types":["custom"],"input_types":[],"content_encoding":""}]}`
  Every array is sorted and unique. `query` keeps the value (`beta=true`); `headers` and `fields` are names only.

- [ ] **Step 1: Write the capture test.** `TestCaptureAgentShapes` skips unless `WT_CAPTURE_AGENTS=1`, and skips an agent not on `PATH`. It starts an `httptest.Server` that records the shapes above and answers each wire with a minimal SSE reply, the first reply being one tool call so follow-up shapes appear. It builds each command with `agents.BuildLaunchCmdGateway` against `agents.Gateway{Origin: srv.URL, Token: "capture-token"}` and the agent's `OneShotArgs`, with scratch `HOME`, `CODEX_HOME`, `PI_CODING_AGENT_DIR` and `XDG_*`. Write the per-wire SSE replies (Messages, chat completions, Responses, each with one tool call) from scratch in this file. Scratch `CLAUDE_CONFIG_DIR` and `COPILOT_HOME` too, and clear ambient `ANTHROPIC_*` and `CLAUDE_CODE_*`. Give each agent that supports MCP one local stdio MCP server, so the tool shapes it adds are recorded; record nested tool types as well.
- [ ] **Step 2: Run it.** `WT_CAPTURE_AGENTS=1 go test ./internal/agents -run TestCaptureAgentShapes -v`. Expected: PASS, one file per installed agent. An agent CLI may send its own telemetry while it runs; say so to the user before running.
- [ ] **Step 3: Capture one interactive session each** for claude and codex against the same recorder (title generation, compaction, `count_tokens` and web search do not happen one-shot), with the same MCP server configured, and merge the names into their files.
- [ ] **Step 4: Check the files hold no values**: `grep -c capture-token internal/modelgateway/testdata/agent-shapes/*.json` prints 0 for each.
- [ ] **Step 5: Commit** `test: record the request shapes each agent sends`.

### Task 2: `.local` token files

**Files:**
- Modify: `internal/tokenfile/store.go` (`Entry` :42, `EntryStatus` :73, `restricted` :170, `build` :259-381)
- Modify: `internal/tokenfile/writer.go` (`Grants` :30, `CheckAdd` :234, `add`, `revoke` :351, `inspectRotateLocked` :404, `rotate` :484, `ReadNamed` :511)
- Modify: `internal/modelapi/modelapi.go:41`, `internal/modelserver/auth.go:112`, `internal/modelsetup/namedtokens.go:63`, `docs/contracts/model-api.sample.json`
- Test: `internal/tokenfile/localonly_test.go` (new)

**Interfaces:**
- Produces: `LocalOnly bool` on `tokenfile.Entry`, `EntryStatus`, `Grants` and `modelapi.TokenGrants` (`json:"local_only"`); `const tokenfile.LocalSuffix = ".local"`; `var tokenfile.ErrAmbiguous`; `func tokenfile.NamedPath(dir, name string) (path string, localOnly bool, err error)` (`ErrNotFound`, `ErrAmbiguous`).

- [ ] **Step 1: Write the failing tests**, using `fixture`, `writeFile`, `writeIndex`, `status` from `store_test.go`:
  - `TestLocalSuffixMakesATokenLocalOnly`: `tokens/laptop.local` loads as entry `laptop`, `LocalOnly` true, `HeaderMode` false even when the index says `header_mode = true`, `Admin` as the index says.
  - `TestDamagedIndexKeepsLocalOnly`: with a malformed `index.toml`, and in the degraded-directory grace period, `LocalOnly` stays true.
  - `TestBothFormsRejected`: `laptop` and `laptop.local` give no `laptop` entry and one rejected status.
  - `TestSameValueNeverUnrestricted`: a value held by `aaa` and `zed.local` authenticates neither; a `.local` file holding the default token's value is rejected **and the `default` entry becomes `LocalOnly` with `HeaderMode` false**, with a note to run `wt-model token rotate` or remove the file.
  - `TestReservedNamesWithSuffixRejected`: `host.local` and `default.local` are rejected.
  - `TestWriterKeepsTheSuffix`: `Add` with `Grants{LocalOnly: true}` writes `NAME.local`; `Add` of either form when the other exists is `ErrExists`; `Rotate` leaves only `NAME.local`; `Revoke` removes both forms when both exist; `Add` refuses `host` or `HeaderMode` with `LocalOnly`; `CheckRotate` and `Rotate` report `Grants.LocalOnly` from the filename, with or without an index entry.
- [ ] **Step 2:** `go test ./internal/tokenfile` — expected FAIL (no `LocalOnly`).
- [ ] **Step 3: Implement.** `build` splits the suffix first, then validates and keys `listed`, `idx` and statuses by the logical name; `ValidName` is unchanged. `restricted` and the index-error loop clear only `HeaderMode` and `Admin`. `Entry.String` shows `local=`. Copy the field in `auth.go`, `namedtokens.go`, and add `"local_only": false` to the fixture's `token_grants`.
- [ ] **Step 4:** `go test ./internal/tokenfile ./internal/modelapi ./internal/modelserver ./internal/modelsetup` — expected PASS.
- [ ] **Step 5: Commit** `feat(tokenfile): a .local token file is a local-only token`.

### Task 3: Cloud tags and LiteLLM local routes

**Files:**
- Create: `internal/provider/cloudtag.go`, `internal/litellm/localroute.go`, `internal/litellm/localroute_test.go`
- Modify: `internal/cloudsync/tags.go:44` (delegate), `internal/litellm/entry.go:104` (share the `api_base` logic)

**Interfaces:**
- Produces:
```go
// provider
func IsCloudTag(tag string) bool
// litellm
type Deployment struct{ ModelName, ID string; Params map[string]any }
func (c *AdminClient) Deployments(ctx context.Context) ([]Deployment, error)
type LocalRoute struct{ Model, APIBase string }
func LocalRouteFor(cfg *config.Config, m config.Model) (LocalRoute, bool) // resolves no secret
func OnlyLocalRoutes(deps []Deployment, name string, want []LocalRoute) bool
```

- [ ] **Step 1: Write the failing tests.**
  - `TestLocalRouteForRefuses`: false for a native model, a `Cloud` policy provider marked local (`openrouter`), an ollama `x:cloud` row marked local, `Auth.Type == "native"`, and an empty `api_base` on a non-ollama provider.
  - `TestLocalRouteForMatchesBuildEntry`: for every local provider in `discoveredCfg()`, the route equals `BuildEntry`'s `model` and `api_base`.
  - `TestOnlyLocalRoutes`, a table: false for no row under the name; a second row under the name with a cloud `model`; a matching `model` at another `api_base`; a row carrying `custom_llm_provider`, `base_url`, `litellm_credential_name`, `extra_body`, `fallbacks`, `mock_response` or an unknown key; a different row whose `model_info.id` equals the name. True for the wt row alone; with `order`, `additional_drop_params`, `use_chat_completions_api`, the four cost keys, LiteLLM's added defaults set to false, and `timeout`, `stream_timeout`, `max_retries`, `rpm`, `tpm`, `weight`, `max_tokens`.
- [ ] **Step 2:** `go test ./internal/litellm -run 'LocalRoute|OnlyLocal'` — expected FAIL (undefined).
- [ ] **Step 3: Implement.** `Deployments` wraps `listRows`. The matcher compares `ModelName` case-sensitively and `(model, api_base)` as written, against any `want`. To confirm the added defaults, make one read-only `GET /model/info` call with the master key and print key names only; ask the user first.
- [ ] **Step 4:** `go test ./internal/litellm ./internal/cloudsync ./internal/provider` — expected PASS.
- [ ] **Step 5: Commit** `feat(litellm): tell whether a deployment is a local route`.

### Task 4: The name predicate

**Files:**
- Create: `internal/modelserver/localonly.go`, `internal/modelserver/localonly_test.go`

**Interfaces:**
- Consumes: Task 3's `LocalRouteFor`, `provider.IsCloudTag`.
- Produces:
```go
type localSet struct{ /* cfg, snapshot */ }
func newLocalSet(cfg *config.Config, snap localmodels.Snapshot) localSet
func (l localSet) Allowed(id string) bool                    // model or alias
func (l localSet) Routes(id string) ([]litellm.LocalRoute, bool) // model: one; alias: one per target
func (l localSet) Profile(p profiles.SlotProfile) bool       // non-empty Slots, every value Allowed
func (l localSet) Served(providerModel string) bool          // a route string of an allowed model
func mayBeLocal(cfg *config.Config, id string) bool          // no probe, models and aliases: sessions and jobs
```

- [ ] **Step 1: Write the failing tests** over `serverCfg()`/`aliasServerCfg()` plus added ollama and native rows:
  - `TestLocalSetModels`: local registry and discovered models allowed; cloud, native, ollama `:cloud` marked local, unknown ids refused; a duplicated id is allowed only if every row is local.
  - `TestLocalSetAliases`: an all-local alias and a redirect to it allowed; `alias/x` (mixed, local first) refused; a broken redirect and an alias with a config fault refused.
  - `TestLocalSetOllamaNeedsArtifact`: a registry ollama row marked local whose snapshot entry has no `Artifact` gets no route (it may be an `ollama cp` of a cloud model).
  - `TestMayBeLocal`: registry ids judged by location; an unregistered `ollama/x` true, `ollama/x:cloud` false, an unknown prefix false. Aliases: an all-local alias and a redirect to it true; a mixed, broken or faulty one false.
- [ ] **Step 2:** `go test ./internal/modelserver -run 'LocalSet|MayBeLocal'` — expected FAIL.
- [ ] **Step 3: Implement.** Judge registered ids from `cfg`, not catalog rows. Aliases use `AliasByID`, `AliasTargets` and `AliasFault` (never `AliasLocalTargets`, which drops cloud targets) and need at least one target. Discovered models come from snapshot entries with `!Registered`, built with `litellm.DiscoveredModel`; a registry id wins. `mayBeLocal` handles `alias/` ids from the registry: `AliasByID`, `AliasTargets`, no `AliasFault`, at least one target, every target judged by the same location and cloud-tag rule.
- [ ] **Step 4:** run Step 2's command — expected PASS.
- [ ] **Step 5: Commit** `feat(modelserver): decide which names a local-only token may use`.

### Task 5: Gateway request filter

**Files:**
- Create: `internal/modelgateway/localonly.go`, `localbody.go`, `localonly_test.go`, `localbody_test.go`
- Modify: `internal/modelgateway/gateway.go` (`Config` :40, `New` :159, `authenticated` :209), `internal/modelapi/modelapi.go` (error code)

**Interfaces:**
- Consumes: `tokenfile.Entry.LocalOnly`, Task 1's shape files.
- Produces:
```go
type LocalPolicy interface {
	Allowed(ctx context.Context, id string) (bool, error) // false: unknown model; err: cannot check
	Models(ctx context.Context) ([]string, error)         // sorted allowed ids, from a fresh proxy read
}
// Config.Local LocalPolicy; nil refuses every local-only request with 503
func rewriteLocal(path string, body []byte) (out []byte, model, refused string, err error)
const maxInferenceBody = 32 << 20
// modelapi.CodeLocalOnlyRefused = "local_only_refused"
```

The lists (anything else is refused):

| Request | Rule |
|---|---|
| `POST /v1/messages`, `/v1/messages/count_tokens` | query empty or exactly `beta=true`, then stripped |
| `POST /v1/chat/completions`, `/v1/responses` | query empty |
| `GET /v1/models`, `/v1/models/{id}` | answered by the gateway from `Models`, in OpenAI list shape, never forwarded; 503 `proxy_unavailable` with `Retry-After: 5` when `Models` fails; query empty, `beta=true`, `limit=N` or `client_version=V` |

- `/v1/messages` fields: `model messages system max_tokens metadata stop_sequences stream temperature top_p top_k thinking tools tool_choice output_config output_format service_tier cache_control context_management`. `metadata` only `user_id`. Every `context_management.edits[].type` is `clear_tool_uses_20250919` or `clear_thinking_20251015`. Tool `type` absent, `custom` or `web_search_20250305`.
- `safeguards` (claude sends it in interactive auto mode) is accepted and **removed**: never forwarded. `TestLocalOnlyForwards` asserts it is absent upstream.
- `count_tokens` fields: `model messages system tools tool_choice thinking context_management output_config`, same nested rules.
- chat fields: `model messages stream stream_options max_tokens max_completion_tokens temperature top_p stop seed n presence_penalty frequency_penalty response_format tools tool_choice parallel_tool_calls reasoning_effort verbosity store user prompt_cache_key prompt_cache_retention`. Tool type `function`.
- responses fields: `model input instructions stream store include reasoning text tools tool_choice parallel_tool_calls max_output_tokens temperature top_p prompt_cache_key service_tier client_metadata metadata`. No `input[]` item of type `item_reference`. Tool types `function custom local_shell web_search web_search_preview namespace` (codex sends `namespace`), with every nested tool `function` or `custom`.
- A `model` containing a comma is an unknown model: LiteLLM splits it and calls each part.
- A request with a body must carry at most one `Content-Type`, and only `application/json` if any. The client's value is never forwarded: the gateway sets exactly `Content-Type: application/json`. LiteLLM parses a form content type as a form, which would read a different model out of the checked bytes.
- Headers forwarded (`*` is a prefix): `accept user-agent x-stainless-* anthropic-version anthropic-beta anthropic-dangerous-direct-browser-access x-app x-claude-code-* originator session_id session-id thread-id openai-beta x-openai-subagent x-codex-* x-initiator openai-intent x-interaction-* copilot-vision-request x-client-request-id x-session-affinity x-session-id x-parent-session-id x-litellm-session-id`. No other `x-litellm-*`.
- A name in Task 1's files that these lists lack: add it only if it cannot choose a model, endpoint or credential. Otherwise stop and ask the user. `image_generation`, `advisor_*`, `mcp`, `mcp_servers`, `container`, `compact_20260112` and `previous_response_id` are never added.

Responses are filtered too, because LiteLLM's errors and headers name other deployments and the host key's spend:

- Every upstream status of 400 or above gets a gateway-authored body in the request's wire shape, keeping the status and `Retry-After`, with a fixed message per status. A context-window-exceeded error keeps its status and a fixed message that agents recognise as one (check what Task 1's agents look for).
- An error event inside a 200 stream is replaced the same way; every other event is passed through and flushed as today.
- `x-litellm-*` and `llm_provider-*` response headers are dropped.

- [ ] **Step 1: Write the failing tests** with a fake upstream that records every hit, `tokenfile.NewStaticStore(tokenfile.Entry{…, LocalOnly: true})` and a fake `LocalPolicy`:
  - `TestLocalOnlyRefusals`, a table; none may reach upstream: another method or path (`/v1/completions`, `/v1/embeddings`, `/v1/responses/abc`); `?model=cloud`; `Upgrade: websocket`; `Content-Encoding: gzip`; an over-size body; non-JSON; a disallowed model (404 `unknown_model`); duplicate `model` keys, `Model`, a duplicated nested key; each of `fallbacks`, `api_base`, `extra_body`, `previous_response_id`; an advisor tool; `compact_20260112`; an `mcp` tool; a `model` with a comma; `item_reference`; header mode; a urlencoded and a multipart `Content-Type` over a JSON body holding `&model=<cloud>` in a string; two `Content-Type` values.
  - `TestLocalOnlyForwards`: the upstream body has the same `model`, numbers unchanged, `<` not escaped, and `disable_fallbacks: true` (overwriting a client `false`); `ContentLength` matches; the host key is set; `x-litellm-timeout` and an unknown header are absent; `beta=true` is not forwarded; the upstream `Content-Type` is `application/json`.
  - `TestLocalOnlyModelsList`: lists exactly `Models`; `/v1/models/omlx/a` answers; a disallowed id is 404; upstream is never called.
  - `TestLocalOnlyResponses`: a 429 whose body and SSE error event name `cooldown_list=['wt:openrouter/x']` reaches the client without that string; `x-litellm-key-spend` is absent; a normal stream is unchanged.
  - `TestAgentShapesPass`: every request in `testdata/agent-shapes/*.json`, rebuilt with placeholder values, passes.
  - `TestUnrestrictedUntouched`: the same refused requests with an ordinary token reach upstream byte for byte.
- [ ] **Step 2:** `go test ./internal/modelgateway` — expected FAIL.
- [ ] **Step 3: Implement.** Branch after `authenticated` into the local handler; refuse a local-only entry in the header branch explicitly. Decode into `map[string]any` with `UseNumber`, reject duplicate keys at any depth with a `json.Decoder` token walk, encode with `SetEscapeHTML(false)`, reset `Body`, `ContentLength`, `GetBody` and `TransferEncoding`. A refused field is 403 `local_only_refused` naming the field. Add the code to `ErrorCodes` and the fixture.
- [ ] **Step 4:** `go test ./internal/modelgateway ./internal/modelapi` — expected PASS.
- [ ] **Step 5: Commit** `feat(gateway): default-deny path for local-only tokens`.

### Task 6: Wire the policy into the server

**Files:**
- Modify: `internal/modelserver/localonly.go`, `deps.go` (`Deps` :36, `DefaultDeps` :118), `server.go` (`routes` :162, `invalidatingRouted` :265), `autostop.go`
- Test: `internal/modelserver/localpolicy_test.go`

**Interfaces:**
- Consumes: Tasks 3, 4, 5.
- Produces: `Deps.Deployments func(ctx context.Context) ([]litellm.Deployment, error)`; `Deps.GroupAliases func(ctx context.Context) (map[string]bool, error)` (every `router_settings.model_group_alias` key in effect, hidden ones included); `*localPolicy` implementing `modelgateway.LocalPolicy`; `func (s *Server) dropLocalCache()`; `Server.localTTL` (5s).

- [ ] **Step 1: Write the failing tests** with a counting fake `Deployments`:
  - `TestLocalPolicyChecksDeployments`: an all-local alias whose listed rows include a stale cloud row is refused.
  - `TestLocalPolicyCache`: two calls within the TTL read once; after a start or stop job (and an auto-stop job) the next call reads again.
  - `TestLocalPolicyErrorNotCached`: a failed read returns an error (the gateway answers 503), and the next call reads again; a cancelled request context does not cancel the shared read.
  - `TestLocalPolicyNilDeployments`: a nil func is an error, never "allowed".
  - `TestLocalPolicyDefaultParams`: when `router_settings.default_litellm_params` holds `model`, `api_base`, `base_url`, `custom_llm_provider`, `api_key`, `litellm_credential_name`, `extra_body`, `extra_headers` or any `*fallbacks` key, every name is refused; a failed read is an error. The router applies these over a matching local deployment, so `/model/info` cannot show it. Read them with the same admin call as the group aliases.
  - `TestLocalPolicyHiddenAlias`: a local name that is a `model_group_alias` key, hidden or not, is refused; a failed alias read is an error. `/model/info` omits hidden aliases, but routing applies them first.
  - `TestLocalPolicyModelsIsFresh`: after a successful list, a failing proxy read makes `Models` return an error within the TTL.
- [ ] **Step 2:** `go test ./internal/modelserver -run LocalPolicy` — expected FAIL.
- [ ] **Step 3: Implement.** `Allowed` = `localSet.Allowed` then `litellm.OnlyLocalRoutes(deps, id, routes)`; a disallowed name answers false without reading. Add the admin read in `internal/litellm/localroute.go`: first confirm which endpoint returns both `config.yaml` and database values in LiteLLM 1.113.3; if none does, stop and ask the user. `Models` never uses the cache for the proxy read. Cache deployments, group aliases and the inventory snapshot together under `context.WithoutCancel` with a 10 s timeout. `DefaultDeps` uses `litellm.AdminFromPair(upstream.String(), upstreamKey)` (the pair the gateway forwards to), leaving the func nil when that is nil.
- [ ] **Step 4:** `go test ./internal/modelserver` — expected PASS.
- [ ] **Step 5: Commit** `feat(modelserver): check the proxy's deployments for local-only requests`.

### Task 7: Catalog, candidates, profiles, start, stop, sessions

**Files:**
- Modify: `internal/modelserver/server.go` (routes table; `catalog` :266, `resolve` :272, `start` :288, `stop` :337, `register` :384, `heartbeat` :394), `catalog.go:30`, `support.go:23`, `profiles.go:17`
- Test: `internal/modelserver/localcontrol_test.go`

**Interfaces:**
- Consumes: Task 4's `localSet`, `mayBeLocal`; `grantsOf(ctx).LocalOnly`.
- Produces: `type controlRoute struct{ pattern string; h http.HandlerFunc; local localMode }` with `localSame`, `localFiltered`; `func (s *Server) controlRoutes() []controlRoute`; `CatalogOptions.Allowed func(id string) bool` (nil: everything).

- [ ] **Step 1: Write the failing tests** with a static local-only store (pattern: `admin_scope_test.go`):
  - `TestEveryControlRouteDeclaresLocal`: each `controlRoutes()` entry has a mode.
  - `TestLocalCatalog`: no cloud, native or mixed-alias row; no `Pricing`; `Order` renumbered from 0 with no gaps; a local alias keeps its targets.
  - `TestLocalResolve`: a cloud id and a made-up id give the identical `unknown model %q`.
  - `TestLocalCandidates`: filtered before ranking (`per_provider` counts local only; `near=<cloud id>` behaves as unknown).
  - `TestLocalProfiles`: only wholly local slot profiles, re-encoded so no comment or cloud name survives; an unparsable file serves empty text and `slot-profiles.toml: could not be read`. Automatic profiles: an entry matching a model that is not allowed, a cloud provider or `location = "cloud"` is dropped, comments do not survive, and an unparsable file behaves the same way. An entry is also dropped when any string in its `env`, `args`, `config_content`, `config_defaults` or `wrapper` contains the id, or the provider-side model name, of a model or alias the token may not use; a local matcher whose values name a cloud model is absent. Slot profiles get the same value check.
  - `TestLocalStartStop`: a disallowed `model` or `others.stop` entry is a synchronous 404 `unknown_model` with no job queued.
  - `TestLocalSessionsKeepLocalModels`: register and heartbeat drop cloud ids and keep a stopped discovered local id and an all-local alias.
- [ ] **Step 2:** `go test ./internal/modelserver -run 'Local|ControlRoute'` — expected FAIL.
- [ ] **Step 3: Implement.** Filter the catalog after building (alias rows need every model row). Candidates get a shallow `cfg` copy with filtered `Models`. Both profile files are parsed, filtered and re-encoded (automatic ones with the parser in `internal/profiles/profiles.go`); slots go through `profiles.ParseSlots`, filter with `localSet.Profile`, and re-encode from the structs; `Problems` are replaced by fixed wording.
- [ ] **Step 4:** `go test ./internal/modelserver` — expected PASS.
- [ ] **Step 5: Commit** `feat(modelserver): filter the control API for local-only tokens`.

### Task 8: Jobs

**Files:**
- Modify: `internal/modeljobs/modeljobs.go:84-146`, `internal/modelserver/server.go` (`start`, `stop`, `jobsList` :348, `job`, `cancel` :381), `autostop.go:70`
- Test: `internal/modelserver/localjobs_test.go`, `internal/modeljobs`

**Interfaces:**
- Produces: `func (m *Manager) SubmitOnceAs(kind, model, requested string, join func(existingRequested string) bool, run RunFunc) (id string, existed bool)`; `func (m *Manager) Requested(id string) (string, bool)`. `Submit` records `requested = model`.

- [ ] **Step 1: Write the failing tests** using `heldStart`:
  - `TestLocalDoesNotJoinMixedAliasStart`: a full-access start of `alias/mixed` is running; a local-only start of its local target gets a different job id.
  - `TestLocalCannotSeeOtherJobs`: that first job is absent from the local-only `jobs` list, `jobs/{id}` is 404 `unknown_job`, and cancel is 404 without cancelling.
  - `TestLocalJobResultHasNoOtherNames`: a failed job's `Result.Error` carries no appended engine or route output, and `Occupants` and `Others` list only allowed ids; `OthersUnknown` is unchanged (it holds provider family names, not models); an unrestricted reader of the same job still sees everything.
  - `TestLocalOwnsAliasJob`: a local-only start of an all-local alias can be read to the end and cancelled with `admin`.
- [ ] **Step 2:** `go test ./internal/modelserver ./internal/modeljobs -run Local` — expected FAIL.
- [ ] **Step 3: Implement.** Visibility is `mayBeLocal(cfg, requested)`. Jobs run one at a time, so a second job for the same target is safe. Clone the result's slices before filtering.
- [ ] **Step 4:** `go test ./internal/modelserver ./internal/modeljobs` — expected PASS.
- [ ] **Step 5: Commit** `feat(modelserver): hide other jobs from local-only tokens`.

### Task 9: Usage and spend

**Files:**
- Modify: `internal/modelserver/support.go` (`spend` :99, `usage` :140)
- Test: `internal/modelserver/localusage_test.go`

- [ ] **Step 1: Write the failing tests.**
  - `TestLocalSpend`: only rows whose group is allowed; `unattributed` is 0.
  - `TestLocalUsage`: only allowed aliases and models; a stale cloud row served under a local alias appears nowhere.
- [ ] **Step 2:** `go test ./internal/modelserver -run 'LocalSpend|LocalUsage'` — expected FAIL.
- [ ] **Step 3: Implement** by filtering the inputs: a `cfg` copy with allowed `Aliases` and `Models`, and rows whose `ModelGroup` is allowed and whose served model is `""` or `localSet.Served`.
- [ ] **Step 4:** run Step 2's command — expected PASS.
- [ ] **Step 5: Commit** `feat(modelserver): limit usage and spend for local-only tokens`.

### Task 10: The CLI

Last, so no commit offers the flag before it is enforced.

**Files:**
- Modify: `cmd/wt-model/token_named.go` (`grantsText` :124, `tokenAddCmd` :137, `namedTokenRows` :420), `token_rotate_named.go:104`, `tokencopy.go:207`
- Test: `cmd/wt-model/token_local_test.go`

**Interfaces:**
- Consumes: `tokenfile.NamedPath`, `Grants.LocalOnly`.

- [ ] **Step 1: Write the failing tests** with `namedRig`:
  - `TestTokenAddLocalOnly`: writes `NAME.local`, prints `local_only=yes`, never the value.
  - `TestTokenAddLocalOnlyRefusals`: with `--header-mode`, or name `host`: exit 1, nothing written.
  - `TestTokenStatusShowsLocalOnly`, `TestTokenRotateLocalOnly` (prints `local_only=yes` whether or not an index entry exists, stays `.local`, the stale scan does not report its own file), `TestTokenCopyToLocalOnly` (sends the `.local` value), `TestTokenRevokeLocalOnly`.
- [ ] **Step 2:** `go test ./cmd/wt-model -run Token` — expected FAIL (unknown flag).
- [ ] **Step 3: Implement.** `grantsText` appends `local_only=yes` only when set. Every place that joins `dir` and `name` uses `NamedPath`. Update the command's `Use` and `Long`.
- [ ] **Step 4:** run Step 2's command — expected PASS.
- [ ] **Step 5: Commit** `feat(wt-model): token add --local-only`.

### Task 11: Docs and live check

**Files:**
- Modify: `docs/wt-model-server.md` (Named client tokens), `docs/wt-model.md` (`wt-model token`), `cmd/wt-model/CLAUDE.md`

- [ ] **Step 1: Document** the flag, the filename rule, what is filtered, the lists' effect ("a new agent release can be refused; the error names the field"), and the spec's "Limits to document". Show commands, never live model state.
- [ ] **Step 2:** `make check` and `go test ./...` (slow: run in the background). Expected: PASS.
- [ ] **Step 3: Live check of fallbacks,** on a scratch LiteLLM with fake backends, never the real proxy: configure a general, a context-window, a content-policy and a default fallback, make the primary fail each way, and confirm `disable_fallbacks: true` stops all four. If one still runs, stop and ask the user.
- [ ] **Step 4: Live check of agents.** Build both binaries into a temp dir and run a scratch `serve` as CLAUDE.md "A built wt that must not touch this machine" describes. With a local-only token, run `wt smoke <local-model>` for claude, codex, copilot, pi and opencode, and `curl` a cloud model id (expected: 404 `unknown_model`) and the urlencoded request above (expected: refused). Force one upstream error and confirm the body names no other deployment. This loads a real local model; ask the user first.
- [ ] **Step 5: Commit** `docs: local-only client tokens`.
