# Local-only client tokens

Status: approved 2026-12-24 (strict gateway).

## Intent

A named `wt-model` client token can be made **local-only**. A `wt` client
holding it sees only local models. A client holding any other token sees what it
sees today.

"Local" is a model's `location` in the registry. Ollama's cloud models are
`cloud`, although they are served by a local ollama.

This is an access boundary enforced by the server, not a client-side filter.

## Goals

- Two levels only: everything (today) or local models only.
- A local-only token cannot get a request served by a cloud model through
  `wt-model`, whatever the client sends.
- Models the token cannot use look like they do not exist.
- No change for existing tokens, and no client change needed to be restricted.

## Non-goals

- Per-model or per-provider allowlists.
- LiteLLM virtual keys.
- Stopping the client machine from using its own logins or its own network
  outside `wt-model` (`-A shell`, native mode, an agent's own `/login`).
- Controlling what a local model's backend or an agent's tools send elsewhere,
  such as web search.

## Constraints

- The gateway swaps every client token for the host's one LiteLLM key, so
  LiteLLM cannot tell clients apart.
- LiteLLM alias rows are database rows that survive a failed sync, so LiteLLM
  can still route an alias to a cloud model after the registry says it is local.
- An older `wt-model` must not treat a local-only token as unrestricted.

## Approaches

| Approach | Trade-off |
|---|---|
| **The gateway checks each request (chosen)** | `wt-model` already knows each model's location, so there is no second list to keep in step. The gateway must now read request bodies. |
| A LiteLLM virtual key limited to local models | LiteLLM enforces it, but `wt-model` must update the key's model list on every registry change. |
| Per-token LiteLLM keys with arbitrary model lists | More general than asked, and needs the same name matching in `wt-model` because a stopped local model has no route. |

## The token

```bash
wt-model token add laptop --local-only
```

- Stored as `tokens/laptop.local`. The name everywhere else is `laptop`.
  `rotate`, `revoke`, `copy-to` and `status` take `laptop`; `status` shows the
  restriction, and `add` prints it.
- The restriction is carried by the filename, not by `index.toml`, so an
  unreadable or damaged index cannot lift it. An older `wt-model` rejects the
  filename as an invalid name, so the token gets 401 there.
- If both `laptop` and `laptop.local` exist, both are rejected.
- `admin` may be granted as usual. `header_mode` is always off, and
  `--header-mode` with `--local-only` is refused.
- `default` and `host` cannot be local-only.
- An existing token is not converted. Revoke it and add a new one.
- The ping reply's `token_grants` gains `local_only`.

## Which names are allowed

One function answers this for every surface below.

- **Model:** its location is `local`. Discovered local models count.
- **Alias:** every target is local, redirects resolved. The catalog row's
  `location` must not be used: it describes only the first-choice targets, and a
  local-first alias with a cloud fallback reads `local`.
- **Ollama cloud tags** (`:cloud`, `-cloud`) are cloud whatever the row's
  `location` says, since a hand-edited row can inherit the provider's `local`.
- **Native rows:** never.
- **Slot profile:** every model and alias it assigns is allowed.
- Anything unknown is not allowed.

## Gateway (`/v1`)

For a local-only token, **everything not listed here is refused**: method and
path, query string, headers and body.

- Only the (method, path) pairs an agent needs are served. Query strings and
  protocol upgrades are refused: LiteLLM lets `?model=` override the body, and
  serves a WebSocket on `/v1/responses`.
- Only known headers are forwarded.
- A request that names a model must send an uncompressed JSON body, up to a
  size limit, whose `model` is exactly one allowed gateway id. The gateway
  parses it with exact, case-sensitive keys and forwards the re-encoded body, so
  it and LiteLLM cannot read different models from it.
- **Body fields are an allowlist per endpoint**, including which tool types may
  appear. A tool can name its own model (`advisor_20260301` does), so removing
  known routing fields is not enough. An unlisted field refuses the request and
  the error names the field.
- **The proxy's deployments are checked too.** Every deployment LiteLLM lists
  under that name (`/model/info`) must be a route `wt` would build for a local
  model. No deployment, or a list that cannot be read, is a refusal. This covers
  stale alias rows and hand-written routes, including wildcards. The list may be
  cached for at most 5 seconds, and is also dropped after `serve`'s own start
  and stop jobs. `litellm sync`, `cloud-sync` and `alias apply` write LiteLLM
  from other processes, so that is the longest a change can go unseen.
- The gateway sets `disable_fallbacks: true`, so LiteLLM's configured fallbacks
  do not run.
- `previous_response_id` and `/v1/responses/{id}` are refused: both reach a
  response by id, with no model to check.
- `GET /v1/models` lists only allowed ids; `GET /v1/models/{id}` answers only
  for one.
- The header (subscription) mode is refused.
- A refusal for the model is the same "unknown model" answer whether the model
  is cloud or does not exist.

Unrestricted tokens take today's path: the body is streamed, not read.

## Control API (`/control/v1`)

| Call | For a local-only token |
|---|---|
| `catalog`, `candidates` | Allowed rows only |
| `resolve` | Unknown model for anything else, with no reason that reveals it exists |
| `profiles` | Slot profiles that are wholly local; automatic profiles unchanged |
| `start` | Allowed names only, refused before a job is queued. `others.stop` may name only allowed models |
| `stop` | Allowed names only, and still needs `admin` |
| `jobs`, `jobs/{id}`, cancel | Jobs for allowed models only; others are unknown jobs. Cancel still needs `admin` |
| `sessions` | Other model names are dropped from the registration |
| `usage`, `spend` | Allowed models' rows only; no unattributed totals |
| `ping` | Unchanged apart from `local_only` |

A start that joins an existing job, and any job or error text, must not name a
model the token cannot use.

## What the client sees

No new client behaviour is required. The pickers are built from the server's
rows, so they show local models, local-only aliases and local slot profiles.
`-M` with a cloud model fails as an unknown model. `agy`, which has only its
native row, has no models.

An agent that asks for a second model on its own (for background tasks) is
refused if that model is not local. That is intended.

## Limits to document

- Automatic profiles carry host environment values to every token, as today.
- Session counts by token name stay visible.
- A registry model marked `local` that in fact forwards elsewhere is trusted.
- The host's own LiteLLM settings that rename a requested model
  (`completion_model`, `--model`, `model_group_alias`) are trusted. `wt` sets
  none of them.
- A route change made outside `serve` can take up to 5 seconds to be seen.
- A new agent release that sends a new request field is refused until the field
  is added to the list.

## Testing

- The gateway, against a fake upstream: cloud model, mixed alias, stale cloud
  alias row under a local name, wildcard route, client `fallbacks`, a `?model=`
  query, a WebSocket upgrade, an advisor tool, an unlisted field, duplicate and
  differently-cased `model` keys, compressed and oversized bodies, header
  mode, `/v1/responses/{id}`, unreadable `/model/info`. None may reach upstream.
- Every control route with a local-only token. A route added later should fail
  a test until it declares how it treats one.
- The token store: damaged index, both files present, and the older filename
  rule rejecting `NAME.local`.

## Docs to update

`docs/wt-model-server.md` (Named client tokens), `docs/wt-model.md`
(`wt-model token`), and `docs/contracts/model-api.sample.json` for the new
grant field.

## Left to the builder

- The body size limit and cache lifetime.
- How a deployment is matched to a local route. An ollama cloud model uses the
  same address as a local one, so the address alone is not enough.
- The exact method, path, header, field and tool-type lists, taken from what the
  agents send and checked against the installed LiteLLM.
- Confirming that `disable_fallbacks` covers every fallback kind.
- Checking that claude, codex, copilot, pi and opencode still work against a
  local model with these rules.

## Amendments (found while planning; need approval)

Where these differ from the text above, these apply.

- **Queries.** claude sends `?beta=true`, so a few exact queries are accepted and
  then stripped. `?model=` is still refused.
- **Headers.** Unlisted headers are dropped rather than refused.
- **Models list.** The gateway answers `/v1/models` itself.
- **Completions and embeddings** are refused: no agent was seen to need them.
- **Routes.** A deployment must match the route of the requested name, not of
  any local model. A few numeric tuning params (`timeout`, `rpm` and similar)
  are allowed. A registry ollama model must also be found on disk.
- **`model_group_alias`** entries are listed by `/model/info`, so they are
  checked rather than trusted.
- **Tokens.** A value shared by a restricted and an unrestricted name
  authenticates neither; `host.local` and `default.local` are rejected; `revoke`
  removes both forms.
- **Catalog** carries no pricing block for a local-only token.
- **Jobs.** A local-only start gets its own job rather than joining one asked
  for under a name it cannot see.
- **Content type.** The gateway sets `Content-Type: application/json` itself.
  Forwarding a form type would let LiteLLM read another model from the body.
- **Responses are filtered.** Upstream errors are replaced with fixed messages,
  and LiteLLM's headers are dropped: both can name other models or show the host
  key's spend.
- **Hidden aliases.** `/model/info` omits hidden `model_group_alias` entries, so
  the alias settings are read too. This replaces the bullet on
  `model_group_alias` above.
- **Automatic profiles** are filtered like slot profiles, so they cannot name a
  cloud model. This replaces "automatic profiles unchanged".
- **A `.local` copy of the default token** makes `default` local-only until the
  file is removed or the token rotated.
- **`/v1/models`** reads LiteLLM on every call, so it still says when the proxy
  is down.
- **Profile values.** A profile is also dropped when its values (environment,
  arguments, config content, wrapper) name a model the token may not use.
- **Router defaults.** If the proxy's `default_litellm_params` sets anything
  that redirects a call (`api_base`, `model` and the like), local-only requests
  are refused: LiteLLM applies it over a matching local deployment.
- **Commas.** A model name containing a comma is refused, because LiteLLM calls
  each part separately.
- **Nested content is listed too.** Content block, part and input item types are
  allowlisted like tool types: an input item can carry a tool of its own.
- **Inline media only.** A remote URL or file id in an image or document is
  refused, because LiteLLM or the backend would fetch it.
- **More trusted host settings:** a sensitive-data guardrail that swaps the
  model, and a key whose metadata re-enables fallbacks.
- **Session ids are hashed.** Session id headers are forwarded for local-only
  tokens as a hash of the token name and the original id, so a conversation keeps
  its backend and can never match another client's session.
  `x-claude-code-agent-id` is not forwarded.
- **`others.stop`.** An id that is spelled as a local model but is unknown, or is
  one the token may not use, is ignored rather than refused. This replaces
  "`others.stop` may name only allowed models": every id the server offered must
  be accepted, and refusing only the hidden ones would show that they exist.
- **Unreachable provider.** While a provider cannot list its models, a request for
  one of its names is answered 503 ("cannot be checked"), whether the model is
  local, cloud or does not exist.
- **Proxy config.** Local-only requests are refused when `config.yaml` is missing,
  or when the proxy's LaunchAgent plist names another `--config`.
