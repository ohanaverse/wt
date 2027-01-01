# `wt-model model …`

The models in the registry (`~/.config/local-ai/registry.toml`): list them,
add, edit and remove them. The commands are `wt-model model …`, run on the
machine that runs wt-model (`wt-model config` is the same command under a
second name, subcommands included; it is not `wt config`, the session side's
Agents and Mode tabs); under `wt` the same subcommand names (`model
init`, `model list`, `model add`, `model edit`, `model rm`, their names
before phase 4 stage 2) print a one-line pointer here and exit 1, and only
`wt model list --server` stays in wt. wt never downloads a model and never
deletes weights; it registers what a provider already has, or will have.

```bash
wt-model model                    # the Models tab, on the host (needs a terminal); see below
                                  # Tab: the Aliases tab (alias set|rm, target review and sync), then Setup
wt-model model list [--json]      # every registry model, and every local model found on this machine
wt model list --server [--json]   # the model server's catalog, as a client session sees it
wt-model model init [--json]      # create the registry if it is missing; add the default provider rows
wt-model model add <provider> <name> --family F [--tags a,b] [--location local|cloud] [price flags] [--id ID]
wt-model model edit <id> [--family F] [--tags a,b] [--location local|cloud] [--source manual|curated] [--context-window N [--accept-smaller-window]] [price flags]
wt-model model rm <id>... [--yes]
wt-model alias list|show|set|target|apply|rename|rm ...   # registry aliases and priority groups; see "wt-model alias" below
wt-model identity list|resolve|add|suggest   # which registry rows are the same model; see "wt-model identity" below
                                  # (a scorer's scores.toml joins through it: wt-scores.md)
wt-model model add mlx_lm_server <target> --draft <draft> --family F   # a target+draft pairing
wt-model usage [--since DUR] [--json]   # what each alias and served model handled; see "wt-model usage" below
wt-model profile list|on|off|slots|import   # the profile files sessions pull; see "wt-model profile" below
wt-model token status|rotate|copy-to|add|revoke|demote-default|restore-default  # the server's token file and its named client tokens: check, replace, send, make, remove; see "wt-model token" below
```

`wt-model served` and `wt-model warm` (what a provider serves, and loading a model
before a run) also live in `wt-model`; see [wt-start-stop.md](wt-start-stop.md).

Each of the three writing commands makes one locked write of the registry and
then syncs the LiteLLM routes once. The exit code is 0 when the write
succeeded, even if the sync could only warn; it is 1 for a value that cannot
be used, an unknown or duplicate id, an id that more than one registry row
carries (`edit` and `rm`), or a registry that cannot be read; it is 3 for a
`rm` that needed approval and got none (no `--yes` and no terminal, or the
question was declined) and removed nothing.

Bare `model` under wt opens nothing: it prints `wt: model moved to wt-model — run
'wt-model model'; nothing was changed` and exits 1. The Models tab it used to
open is `wt-model model` ([below](#the-models-tab-wt-model-model)).

## `wt-model model list [--json]`

One row per registry model, then one per local model a provider has that the
registry does not (`STATUS new`), from one live probe of the providers.

| Column | Values |
|---|---|
| `STATUS` | `ok` — a cloud model, or local weights the probe found; `missing` — a registered local model that is not on disk; `unknown` — the provider could not be asked, wt has no probe for it, or the row's location does not resolve; `new` — on disk or pulled, not in the registry; `-` — an mlx_lm_server pairing, which is never enumerated |
| `RUNNING` | `run`; `load` (omlx is still loading it); blank; `?` when the probe could not tell |
| `SIZE` | the weights' size when the probe reports it (ollama); `-` otherwise |
| `PATH` | the model's directory (omlx, mtplx) or its `fetch.local_path`; `-` otherwise, including when the only directory found belongs to another organization's model of the same name, and when omlx has that name in more than one directory |

The text table has no borders and fits the terminal: `PATH` is shown only when
every row fits on one line with it, and `SIZE` only while it leaves `MODEL` at
least 20 columns (or all its ids need, when that is less). A model id is never cut — one too long for its column gets a
line of its own, above its cells. When a column is left out, a note on stderr
says so. Into a pipe every column is printed, one model per line.

`--json` gives each row two more keys, `identity_name` and `identity_family`,
the identity catalog's answer for that row ([`wt-model identity`](#wt-model-identity));
both are `""` for a row the catalog does not list, and a row's own `family`
keeps its registry meaning. The text listing prints one line on stderr saying
how many rows have no identity and pointing at `wt-model identity suggest`
(`wt-model: note: 2 models have no identity (...)`; the `native` rows, and
claude's `opusplan`, are not counted). A problem found while reading the
identity catalog (a dropped overlay entry, an unreadable overlay) is one
`wt-model: note: identity: ...` line on stderr, with `--json` too; stdout
stays the listing or the document.

The command also says what it read of the scores file
([wt-scores.md](wt-scores.md)), on stderr and with `--json` too: when the file
is missing, unreadable or unusable, or its `catalog_version` does not match the
catalog, one line `wt-model: note: scores: <problem> (read <path>)`, then one
`wt-model: note: scores: ...` line per note (an entry dropped, a `[scoring]` value ignored). A usable file with
nothing to say prints nothing. This is the only place the path is shown: the
model server's wire never carries it. The path is `WT_SCORES_FILE`, else the
`[scoring] file` key of the wt-model home's `config.toml`, else `scores.toml` in
the `local-ai` config directory (`$XDG_CONFIG_HOME/local-ai/scores.toml`, else
`/Users/user_name/.config/local-ai/scores.toml`). `[scoring]` is read on every
run, so an edit shows on the next listing; a `[scoring]` value that is not a
string, or is blank, is one `scores:` warning line and the default file is used.
A relative `[scoring] file` is opened as written: `wt-model model list`
resolves it from its own working directory, while `wt-model serve` under
launchd resolves it from the LaunchAgent's and reads it as no scores file, so it
serves no scores. Write an absolute path (or `~/...`).

A row whose `fetch` or `draft` is malformed in the registry — the value is not
a table, or its `repo` or `local_path` is not a string — is still listed, and
wt reads that value as absent: the row has no path (so a model meant to be
found at a `local_path` reads `missing`), or a pairing has no target or draft.
After the table, one line per such row on stderr says so, in the registry's
order, each as a `wt-model: note:` line (style guide N1 and M4):

```text
wt-model: note: omlx/mine: fetch is not a table; wt reads it as absent (fix the entry in /Users/you/.config/local-ai/registry.toml)
wt-model: note: mlx_lm_server/T+draft-D: fetch.repo is not a string, draft is not a table; wt reads it as absent (fix the entry in /Users/you/.config/local-ai/registry.toml)
```

The path is the registry wt read, in full. The table on stdout is the same
with or without the line, and the command still exits 0. A hand-typed
`fetch = "~/models/mine"` is the usual cause; what was meant is

```toml
[models.fetch]
local_path = "~/models/mine"
```

A `cost.time_prices` row that breaks the registry's rules is named the same
way, after the `fetch` and `draft` phrases of its model (illustrative):

```text
wt-model: note: openrouter/mine: cost.time_prices[0]: windows[0]: start must be HH:MM, got 9:00; wt reads it as absent (fix the entry in /Users/you/.config/local-ai/registry.toml)
```

The model picker does not apply such a row, at any hour: it shows the
model's own price
([wt-cloud-sync.md](wt-cloud-sync.md#a-row-you-write-by-hand) has the rules;
a window whose `end` is before its `start` breaks none, it runs past
midnight). The listing itself shows no price.

`--json` always has everything: `registry` (the file), `models` (each with
`id`, `family`, `provider_id`, `model_name`, `location`, `tags`,
`registered`, `status`, `running`, `size_bytes` and `path` — the last two
`null` when wt does not know them — `target` and `draft` for a pairing,
`serve_args` for an mtplx model that carries them (left out otherwise), and
`malformed`, an array of the phrases above (`"fetch is not a table"`,
`"draft.local_path is not a string"`, `"cost.time_prices[0]: windows[0]:
start must be HH:MM, got 9:00"`) that is always there and empty for a
row with nothing malformed), and `providers` (each probed provider's status:
`ok`, `partial`, `unreachable`). Stdout is that one document; the stderr
lines for malformed rows are printed in this mode too.

The text listing names a model's `serve_args` under the table, one
`<id>: serve_args <args>` line each, since the table has no column for them.

It runs on a registry that has a gap in it (a model whose provider has no
row, a mistyped location): that is what the list is for. Only a registry that
cannot be read at all stops it.

### `wt model list --server [--json]`

With `--server`, `model list` (in wt, on a session machine) reads the model server's catalog
(`[model-server]` in `config.toml`, or `WT_MODEL_URL`) instead of the
registry: the models a client session can launch or start, in the server's
order, with their state. Nothing is read from the registry and no provider is
probed. Without `--server`, the same `model list` only points at `wt-model model
list` (exit 1).

| Column | Values |
|---|---|
| `MODEL` | the model id |
| `STATE` | `running`, `loading`, `stopped`, `blocked` or `unknown` (the full state words; the registry listing's `run`/`load` are its own) |
| `LOC` | `local` or `cloud` |
| `TIER` | the scorer's `score_label`, else its `score_display` when it wrote no label, `-` when the model has no score |
| `CLIENT SESSIONS` | how many client sessions have registered the model |

A blocked row's reason is not in the table; `--json` has it.

**`--server --json` is not the registry's `model list --json`.** The registry's
document (`registry`, `models`, `providers`; `docs/contracts/model-list.sample.json`)
is what modeltiers reads and is unchanged. `--server --json` prints the
session's catalog view, `{"version": 1, "schema": N, "generated": "…",
"providers": {…}, "rows": […]}`, where each row is the server's own row (state,
action, `block_reason`, identity and `score_*` fields, price, client session
count) plus the catalog's `scores` status (`scorer`, `generated_at`, `problem`;
never the file's path);
`docs/contracts/model-list.server.sample.json` is its fixture. When the
command fails it prints `{"version": 1, "error": {"message": "…", "code":
"…"}}` on stdout instead, writes nothing to stderr and exits 1.

## `wt-model model init [--json]`

Creates the registry when it is missing and adds the provider rows wt needs
and the registry lacks. It never changes a row that exists. `wt-model model init
--help` lists which rows, and why. The `sushi` row is written when the `sushi`
command is on PATH:

```toml
[[providers]]
id = "sushi"
name = "Sushi"
location = "local"
model_dir = "~/.sushi/models"

[providers.auth]
type = "none"
base_url = "http://127.0.0.1:12345/v1"
```

It has no `protocols` and no `secret_ref`.

Init also adds a native provider row (`auth.type = "native"`, `location =
"cloud"`) for each of claude, codex, copilot and agy, whether or not that agent
is installed on this machine; pi and opencode have no native provider and get
none. The set is fixed: seeding reads no `config.toml`. (The route sync that follows
a change still loads it, so on a machine with a LiteLLM `config.yaml` an
unreadable `config.toml` is that sync's warning, `LiteLLM routes not synced:
…`.) A native row is offered only to the agent it is named for, so an
unused one is inert. No command removes a provider row, so a row you do not
want is deleted from `registry.toml` by hand (its `[[providers]]` block, or its
line when the file lists its providers inline); `wt-model model init` adds it
back.

## `wt-model model add <provider> <name> --family <family>`

`<name>` is the model as its provider lists it: an ollama tag (`qwen3:8b`), the
name of an omlx model directory, an mtplx `org/name`, a Sushi pack `org/pack`
(`beamster/Qwen3.8-Flash-Next-Sushi-STQ-2.75bpw`, written to `model_name`
exactly as given), or a cloud provider's model id. Pull or download a local model with its provider's own tool, before
or after adding it; `wt-model model list` shows what is on disk and unregistered as
`STATUS new`.

| Flag | Meaning |
|---|---|
| `--family` | required; what `-F` filters on |
| `--tags a,b` | what `-T` filters on |
| `--location local\|cloud` | only when the model differs from its provider's location |
| `--input-price`, `--cache-price`, `--output-price` | $ per million tokens |
| `--subscription-price`, `--subscription-period month\|year` | a subscription price needs a period |
| `--id` | the id, instead of the derived one: `<provider>/<name>`, with no spaces |
| `--context-window N` | the model's context window in tokens (#626); see [the window](#a-models-context-window) |

A cloud model that `wt-model cloud-sync` covers (any `openrouter` model, an ollama
model with `--location cloud` or a cloud tag) is written with `source =
"manual"`: cloud-sync keeps it even if the source it mirrors does not list it,
and sets it to `curated` once it does ([wt-cloud-sync.md](wt-cloud-sync.md#models-you-add-by-hand)).

The id is derived: for a local provider it is the id wt already lists the
model under when it finds it unregistered (`ollama/qwen3:8b`,
`omlx/<directory>`, `mtplx/<org>/<name>`, `sushi/<org>/<pack>`; an `omlx-6bit` model is `omlx/…`), so
registering a model does not rename it. For any other provider it is
`<provider>/<name>` with each `/` in the name written `--`
(`openrouter/qwen--qwen3.8-27b`). The id, the provider and the name cannot be
changed afterwards: usage history and launch profiles key on the id.
`wt-model model add sushi beamster/Qwen3.8-Flash-Next-Sushi-STQ-2.75bpw --family <family>`
registers `sushi/beamster/Qwen3.8-Flash-Next-Sushi-STQ-2.75bpw`, an
illustrative id; only a cloud id spells its slash
`--`.

In the same write wt adds the default provider row the model needs when it is
missing — for ollama, omlx, mtplx, rec, sushi and openrouter (openrouter's holds no key,
only `auth.secret_ref = "OPENROUTER_API_KEY"`, the environment variable wt
reads the key from) — and, for a model of claude, codex, copilot or agy, that
agent's native row. It adds no other agent's native row (one deleted by hand
stays deleted until `wt-model model init`). A provider
wt has no default row for (pi and opencode have no native provider) is refused: add its `[[providers]]` block to
`registry.toml` first. A second entry for an artifact that is already
registered is refused too. A value that cannot be used is refused before
anything else happens.

For an ollama model wt runs `ollama show <name>` once, against the address of
the registry's ollama provider, and records `model_info.supports_function_calling`
and `model_info.supports_vision` when ollama lists the capability; wt copies
`model_info` into the model's LiteLLM route. If the lookup fails the model is
added without them and a warning says so. wt looks nothing up for any other
provider, a Sushi pack included: a `model_info` table (such as
`supports_function_calling`) is written by hand in `registry.toml`.

### Claude subscription models

The `claude-subscription` provider serves Claude models on the user's own
Claude subscription, through the gateway's header mode (#597;
[wt-model-server.md](wt-model-server.md#subscription-passthrough) has the
host switch, the hazards and the install order). Add one with
`wt-model model add`:

```bash
wt-model model add claude-subscription claude-haiku-5-5 --family claude --context-window 1000000
```

- **The id is the bare Claude id**, equal to the Anthropic API id
  (`claude-haiku-5-5`): no provider prefix, no date suffix, no `[1m]`. Only
  this provider takes a slash-less id; a name with `/`, `[`, `]`, a space or
  a control character is refused.
- **`--context-window` is required** for this provider (refused otherwise:
  `a claude-subscription model needs --context-window (Claude Code's window
  for it)`), and `wt-model model edit` refuses to clear it. 1000000 is the
  window of each of the current ids `claude-fable-5-2`, `claude-opus-5-5`,
  `claude-sonnet-5-5` and `claude-haiku-5-5`.
- **`--location local` is refused**, on `add` and on `edit`
  (`a claude-subscription model is served over a cloud route, so it cannot be
  local: leave --location off, or pass cloud`): the provider is cloud and its
  route the keyless `anthropic/` row, so a local mark could never be served.
- **`--family` is required as for any model.** Anthropic publishes no
  family for these ids; `claude` is only this page's choice, and any family
  of your own works.
- The provider row (`Claude subscription`, `auth.type = "client-login"`, no
  `base_url`, no key) is added in the same write. It is left out of the
  Models tab's form: its Context field means no window when empty, and this
  model needs one.
- No price and no `source` key are written, and `wt-model cloud-sync` never
  touches the provider. LiteLLM books its own list price for such a row
  (the route's zero cost is not honoured by LiteLLM 1.109.1; seen on a live
  check), and Claude Code shows list price too; neither is what your plan
  charges.
- The route is a keyless `anthropic/<id>` row, a LiteLLM database row
  (`STORE db`; in `config.yaml` only where database routes are off), routed
  only while the proxy shows none of the hazards the host checks: a seen
  hazard deletes the row, a check that could not look keeps it and adds
  none. Adding or removing one restarts nothing. An alias over one is a
  database row, like any alias.
- The rows are offered only to `claude`, and an alias with a subscription
  target is claude-only. The subscription is the user's own login only.
- **Usage credits.** Depending on the plan and seat tier, a Fable row (and
  other large models) may need usage credits or count against the plan's
  limits; Claude Code's `/model` picker can show "Requires usage credits".
  Check the plan before pointing a slot at one.

See what is registered with `wt-model model list` on the host, or
`wt model list --server` from a session.

### An mlx_lm_server pairing

An mlx_lm_server model is a target and a draft served together by
`mlx_lm.server --draft-model`. `wt-model model add mlx_lm_server <target> --draft
<draft> --family <family>` registers one: each side is a Hugging Face repo
(`org/name`) or a local path (starting `/`, `~`, `./` or `../`), written to the
row's `[models.fetch]` and `[models.draft]`. Anything else is taken for a
repo, a bare relative directory such as `out/Big-4bit` included — when a
directory of that name is in the working directory, a `note:` on stderr says
what it was registered as and how to register the directory instead
(`./out/Big-4bit`). A `./` or `../` path is stored as the absolute path it
names from the directory the command ran in, so the row means the same
directory to llmbench, which runs from its own directory. A `~` path is stored as
typed. The id is
`mlx_lm_server/<target>+draft-<draft>`, from the last segment of each; when
that would not be a usable id (a directory name with a space in it), the add
is refused and `--id mlx_lm_server/<name>` names it.

A pairing is its two sides, not their names. The same target and draft
again are refused, whatever `--id` says and however a local path is spelled
(`~/quant/Big-4bit`, the absolute path of the same directory, a trailing
slash). A different pairing whose sides end
in the same two names — a target you quantized into `/quant/Big-4bit` beside
`mlx-community/Big-4bit`, with one draft — would get the id that is taken:
the add says so, and `--id mlx_lm_server/<name>` registers it.

wt registers a pairing and cannot start one. `add` prints the command that
does, and so does a launch or `wt start` of a pairing that is not running:

```bash
llmbench provider isolate --solo mlx_lm_server <target> --draft <draft>
```

(llmbench is a separate benchmarking tool, not part of this repository; `--solo` leaves the other local providers running; a path with a
space in it is printed quoted, so the line can be pasted). Without llmbench,
start the same pairing by hand on the port of the provider's `base_url` (8001
by default): `mlx_lm.server --model <target> --draft-model <draft> --port 8001`,
and stop it with Ctrl+C or by its pid. A pairing is a
row of `wt-model model list` and of the Models tab with `STATUS -`, since no probe
can enumerate it; its family, tags and prices are edited like any model's,
and the tab's form does not create one.

A pairing row's `RUNNING` is not proof that this pairing is the one being
served (a known, open limit).
The server lists the Hugging Face repo or path it serves, never a pairing's
name, and nothing records which target and draft a running `mlx_lm.server`
was started with:

- With exactly one pairing registered, anything served on the mlx_lm_server
  port marks that pairing `run` — a different, unregistered pairing started
  with `llmbench provider isolate` included. `wt-model model add mlx_lm_server`
  makes this case easy to reach: one add, and the registry has exactly one.
- A pairing whose name is the end of a served repo id reads `run` as well.
- With two or more registered and no name matching, `RUNNING` is `?`.

wt shows the state and syncs the pairing's LiteLLM route by it, as it did
before this command existed; `wt-model model add`, `edit` and `rm` decide nothing by
it. When it matters which pairing is up, check
`/tmp/local-ai-setup-mlx-lm-server.log` or the server's `/v1/models`.

## `wt-model model edit <id> [flags]`

Changes the fields named by the flags, and nothing else in the row: every
other key (off-peak prices, `model_info`, `fetch`, keys wt does not know) is
kept as it is. A flag left out leaves its field alone; an empty value clears
it (`--tags ""`, `--input-price ""`), and an empty `--location` makes the
model inherit its provider's. `--source manual|curated` sets the row's
source; it is for models `wt-model cloud-sync` covers (an `openrouter` model, an
ollama cloud model) and is refused for any other. Use `--source manual` on a
cloud model you added by hand before cloud-sync knew the mark, so the next sync
does not offer to remove it. `--context-window N` sets the window (`0` removes the key). No flag at all is a usage error. It does not
change `pricing_updated_at`. When nothing changes it says `no change` and
syncs nothing.

A `--context-window` that makes an alias's window smaller asks first (#808),
as `wt-model alias set` does for its own window: the model is a target of an
alias that has no `context_window` of its own, so the alias's window is the
smallest over its targets, and the new window (or the 262144 default, when `0`
removes the key) is below it. A redirect to such an alias counts too. The
question names each alias and the client sessions using it (they keep the
window they launched with):

```text
Changing openrouter/small's context window makes 1 alias window(s) smaller:
  alias/pair's context window would go from 131,072 to 32,768 tokens; 2 client session(s) use it and keep the window they launched with
Change it anyway? [y/N]
```

(an illustrative example). `--accept-smaller-window` answers yes. Without a
terminal it changes nothing, prints each sentence as a `wt-model: note:` line
and refuses: `approval missing: pass --accept-smaller-window (there is no
terminal to ask); nothing was changed`, exit 3; a no is exit 3 as well. The
write checks again under the registry lock: a shrink that is not exactly one
you approved (another program changed a window since the question) is refused
with `<alias>'s context window would now go from X to Y tokens (...); the
window changed since the check; nothing was changed, rerun` (exit 1). An edit
that raises the window, leaves it as it is, or changes a model no alias targets
asks nothing. A native model is never asked about (no alias can target one); a
claude-subscription model is, like any other that an alias targets.

### A model's context window

`context_window` is an optional whole number of tokens on a `[[models]]` row
(`wt-model model add|edit --context-window N`; `0` on `edit` removes it; a
negative is refused, and a hand-written value that is not a whole number reads
as absent, it never fails the load). It is the only
source of a *stated* window, local or cloud: an absent, `0` or malformed value
is not stated, and no scorer's file is read for a window. A window is a chain
with provenance: the stated value (`set`), else for an alias the smallest over
its targets (`derived`), else the default 262144 (`default`). A cloud
row added by `wt-model cloud-sync`, or by `wt-model model add` without
`--context-window`, reads the default until you set one. The model server sends
the window as the catalog row's `context` and its source as `context_source`
(`set`, `derived` or `default`; additive, no schema bump): the registry value
when it is positive, else 262144. An alias row's is the smallest of its
targets', never withheld (a target on the default counts at 262144 and the
alias reads `default`); an `[[aliases]]` entry may carry its own
`context_window` (a positive whole number), which replaces the derived value
(source `set`) and is written by `wt-model alias set <alias> [--target ID...] --context-window N`
([the alias commands](#wt-model-alias)). A native row that states no
window has none: no `context`, no `context_source`, `-` in the picker. Claude Code reads it to declare
`CLAUDE_CODE_MAX_CONTEXT_TOKENS` ([claude-wt.md](wt-agents/claude-wt.md#context-window-of-a-gateway-model)).
pi uses the same window for its `models.json` entries
([pi-wt.md](wt-agents/pi-wt.md)); the other agents do not use it.

### `serve_args`: extra flags for an mtplx model

`--serve-arg` sets the extra arguments `mtplx serve` gets for one model, after
the ones wt passes itself; repeat it, **one argv element per flag**, so a flag
and its value are two: `--serve-arg --profile --serve-arg turbo` (or
`--serve-arg=--profile --serve-arg=turbo`). `--clear-serve-args` removes them.
They are stored as `serve_args = ["--profile", "turbo"]` on the model's row,
and `wt-model model add mtplx … --serve-arg …` writes them with the row.

- **mtplx models only.** Any other provider refuses them, naming the provider.
- **wt's own flags are refused**, alone or as `--flag=value`: `--model`,
  `--port`, `--host` and `--model-id`. wt's route, probes and stop path assume
  the port, host and model name it passed, and it reads the model's name back
  from `--model-id` of a server still loading. An empty argument is refused
  too.
- **They apply from the next start.** wt cannot see the flags a running server
  was started with, so a changed `serve_args` does not make it a different
  server; the edit says so. `wt stop` then `wt start` picks them up.
- **A row whose `serve_args` is unusable** (hand-edited: not an array of
  strings, or one of wt's flags) loads, `wt-model model list` names the problem like
  any other malformed value, and `wt start` of that model stops before
  spawning, naming the row, rather than ignoring it.
- **`--model-id` and turbo.** wt always passes `--model-id <name>`, which makes
  mtplx skip its per-model promotion to the turbo profile, so a model that
  mtplx would run in turbo runs in `sustained` under wt. Ask for it with
  `--serve-arg --profile --serve-arg turbo`. llmbench starts mtplx from its own
  spec and does not apply `serve_args`.

Two things follow from an edit of a price or of a subscription field, and
only from one. Clearing a model's last price removes its `[models.cost]`
table with it. And a row still in the old cost layout (`kind =
"per_token"` with `price_per_million_tokens`, or `kind = "subscription"` with
`price_per_period` and `period`) is moved to the current keys in the same
write: a table that held both layouts would carry two prices for one
model.

An id that more than one registry row carries is refused, with nothing
written and no sync: wt cannot tell which row you mean, and there is no flag
to choose one. The message names each row's provider, in the file's order,
and the file to repair:

```text
wt: model "ollama/qwen3:8b" is in the registry twice (providers ollama, openrouter); wt cannot tell which one you mean — fix the entry in /Users/you/.config/local-ai/registry.toml
```

Give one of the rows another id, or delete it, by hand. The rows beside it,
each with an id of its own, are edited as usual.

## `wt-model model rm <id>... [--yes]`

Removes the rows from the registry, and nothing else: it prints where each
removed model's weights are, because wt deletes none. A local model that is
still on disk shows up again in `wt-model model list` as `STATUS new`. It asks on
the terminal first (`--yes` skips; with no terminal and no `--yes` it refuses,
removing nothing, with `approval missing: pass --yes (there is no terminal to
ask); nothing was removed` and exit 3).
When one id is not in the registry, none is removed.

An id that more than one registry row carries is refused in the same way,
before the question and with the message `wt-model model edit` gives: none of the
ids named is removed, whichever of them it is. Removing one of two rows that
share an id is a hand edit — only there can you see which row is which.

A model a registry alias targets is refused too, before the question: the
message names the aliases (`model is an alias target: model "<id>" is a
target of alias/<x>; change or remove the alias first (wt-model alias
set|rm)`), and nothing is removed. The Models tab's `d` says the same.

## `wt-model alias`

A registry alias is a gateway id `alias/<name>` (`<name>` matches
`^[a-z0-9][a-z0-9.-]*$`) that a slot profile, pi or codex names like a model
and that routes to one model, or to several in priority order (a group: a
lower `order` is tried first). Aliases live in a top-level `[[aliases]]`
array of `registry.toml`, never in `[[models]]`: `id` and
`targets = [{ model = "<registry id>", order = N }, ...]`, and an optional
`notes` string for your own comments (#691: wt ignores it, never stores it
and keeps it when it rewrites the alias; a non-string `notes` marks the alias
malformed). Any other unknown key marks the alias malformed, and wt freezes
it. The one other key is `redirect_to =
"alias/<new>"`, which `alias rename` writes in place of `targets` (an alias
holds one or the other, never both); see **Renaming** below. `order` left out is the target's
position, from 1. A target names exactly one registry model; no alias or native
model is a target; an alias may name several local targets (a start starts each
in turn), but never two of one Exclusive-tenancy family such as mtplx, which
runs one model at a time (Pool and Shared providers such as oMLX and Ollama may
hold several; `config.AliasFault`). An alias id never equals a model id, and provider id
`alias` and model ids under `alias/` are refused.

```bash
wt-model alias list [--json]
wt-model alias list --toml
wt-model alias set <alias/name> --target ID[:ORDER]... [--context-window N] [--accept-smaller-window] [--dry-run]
wt-model alias set <alias/name> --context-window N [--accept-smaller-window] [--dry-run]   # an existing alias, targets kept
wt-model alias set <alias/name> --from <alias> [--order-offset N] [--keep-first ID[:ORDER]]... [--context-window N] [--accept-smaller-window] [--dry-run]
wt-model alias show <alias/name> [--json]
wt-model alias target add <alias/name> <ID[:ORDER]> [--accept-smaller-window] [--dry-run]
wt-model alias target rm <alias/name> <ID>... [--accept-smaller-window] [--dry-run]
wt-model alias target mv <alias/name> <ID> <ORDER> [--accept-smaller-window] [--dry-run]
wt-model alias apply <file> [--dry-run] [--accept-smaller-window]
wt-model alias rename <alias/old> <alias/new> [--dry-run]
wt-model alias rm <alias/name>... | --finished [--yes] [--force-in-use]
```

`list` needs neither a model server nor the proxy: ALIAS, TARGETS
(`order:model`), CONTEXT (the window the alias declares: its own
`context_window`, else the smallest over its targets, a target stating none
reading the 262144 default; a `*` after the number says the window rests on
that default, as in the picker's CTX column, and `-` means a target the
registry cannot use), SESSIONS (client sessions of the running model server; `-` when
no server record answers; a record that cannot be read, or one whose server
is not running, is one note, `wt-model: note: could not read client sessions
from the model server (<why>) — no alias is counted as in use`, and the
command goes on with no counts, so `rm` then needs no `--force-in-use`; a
server that is running but cannot be asked is one note ending `it is running
(pid N), so an alias is not removed without --force-in-use`, and `rm` then
needs `--force-in-use`, exit 3 without it) and ROUTED (`yes`, `no`, or `?` when the proxy
pair is not set or the database cannot be read). A **REDIRECT** column
(`-> alias/new`) appears only while some alias is a redirect; a redirect's
TARGETS are its target alias's. `--json` prints one
document, [alias-list.sample.json](contracts/alias-list.sample.json),
with `null` for an unknown `sessions` or `routed` (and for a `context` no window can be worked out for, such as a target the registry cannot use; a target stating no window reads the 262144 default), and for
`redirect_to` on an ordinary alias. `context_source` (`set`, the alias's own
override; `derived`, the smallest of stated target windows; `default`, an
answer resting on a target that states none) sits beside `context` and is left
out when `context` is null. An alias the
registry cannot use is listed with a warning. No output carries a route's
parameters.

`set` creates the alias or replaces its **whole** target list. A `--target`
whose id is a registry model is read whole (an ollama tag such as
`ollama/qwen3:8b` holds a colon); otherwise a digit suffix after the last
colon is the order, split off only when what is left is a registry model id
(#691: `ollama/qwen3:8` with no such model is refused as typed, `--target
ollama/qwen3:8: not a registry model`, not read as order 8). It prints `set alias: <id>` or `no change: <id>`. A set
that makes the alias's window smaller asks
y/N (default No), in the sentence `alias/x's context window would go from
262,144 to 131,072 tokens; N client session(s) use it and keep the window they
launched with. Set it anyway?` (digits grouped, as in the override note; a `*`
after a window resting on the default; `alias target add` and `alias apply`,
which lists one such sentence per alias, say the same);
`--accept-smaller-window` answers yes. Without a
terminal it refuses: `approval missing: pass --accept-smaller-window (there is
no terminal to ask); nothing was changed`, exit 3. The window decision is
checked again inside the registry write (#689): the write recomputes the old
and new windows over the document under its lock, and a shrink that is not
exactly the pair you approved (another program changed a model's window since,
or nothing was approved because the first check saw no shrink) is refused with
`<id>'s context window would now go from X to Y tokens (...); the window
changed since the check; nothing was changed, rerun` (a plain error, exit 1).
It refuses rather than asks again, so no prompt runs under the lock;
`--accept-smaller-window` accepts any shrink. `--dry-run` prints the
targets, the window change and each database row the write would plan (row
id, target, order and the 8-character hash `h8`, never the parameters),
changes nothing and writes no row at all when no proxy pair is set. The rows
and the targets left without one (a stopped local model, a Claude subscription
model while its hazard check is blocked) come from the same planner as the
write, so the preview says what the write does.

`--context-window N` gives the alias its own window in tokens (a whole number
from 1; a negative or too large value is a plain error, exit 1), which replaces
the smallest-of-targets window. `0` removes the override. Left out, a set keeps
the override the alias already holds, so re-pointing the targets never drops
it. With `--target`, `set` replaces the whole target list (naming the targets
and orders the alias holds, in the same list order, is `no change`; another
list order is written, since local targets that share an order start in that
order); **without
`--target`** the form `alias set <alias> --context-window N` changes only the
window of an alias that exists and keeps its stored targets and their orders
(restating every target to change one number invites a typo that re-points
live routing); its targets array is not rewritten at all, so an `order` the file
leaves out stays out. It refuses, exit 1 and nothing changed, an alias that does
not exist (`alias "alias/x" does not exist: pass --target ID[:ORDER] to create
it`), a redirect, an alias malformed in a way the window does not explain (a
fault in its targets: restate them with `--target`; a fault elsewhere in the
alias table, such as an unknown key: edit it by hand or `alias rm`, since
restating the targets cannot repair that) and a call with neither `--target`
nor `--context-window`. It has the dry run, the shrink
question and the exit 3 of any set, and it repairs an alias whose only fault is
a malformed `context_window`. **Install gate:** an older `wt-model` freezes an
alias holding a key it does not know, so install this build on every machine
that reads the registry (and restart `wt-model serve`) before the first
override is written. The shrink rule above compares effective windows, so lowering an override,
or removing a 500000 one that leaves a 262144 window, asks. The dry run's
`context: <old> -> <new>` line shows both windows, a `*` marking one that rests
on the default, and a dry run refuses what the real run refuses (an alias
malformed outside its targets included, in the real run's words) and prints the
override note below too, so the advice arrives before the write; on an alias the
real run would leave alone it prints `no change: <id>` and the footer, and no
note. An override **above** the smallest target window is written
(you may know better than the registry) and one stderr line says which target
limits it: `wt-model: note: alias/x: 1,000,000 is above target openrouter/big
at 262,144; a session may compact too late on it`, exit 0. When that target
states no window (its 262,144 is the default), the note says so instead:
``alias/x: 500,000 is above the default 262,144 that target m rests on (it
states no window); if it holds more, set that model's context window in the
Models tab form or with `wt-model model edit` ``. The Aliases tab shows the same
note (in its shrink question and after a save). When the database half cannot
run (the proxy does not answer, `store_model_in_db` is off) the preview says
so instead of rows, in the write's own words.

`show <alias>` (#806) is one alias's targets with what judging each takes,
read from the registry, the identity catalog and the scores file (no server or
proxy is asked, nothing is written): a header with the alias's window and its
source (`set`, `derived`, `default`; a redirect says `redirect to alias/new`
and shows that alias's targets), then one row per target, lowest order first:
ORDER, TARGET, IDENTITY (the catalog's `identity_name`), TIER and CONF (the
scores file's display and confidence for that identity), IN, CACHE and OUT
(prices per million tokens; a `*` after OUT when a `time_prices` row also
applies; a subscription model's price in IN), PRICED (the date of
`pricing_updated_at`) and CONTEXT (the target's own window, `*` when it
states none and reads the default, `<` when it is below the alias's window, as
the override note warns). A legend line explains each mark the table uses. A
scores-file problem is one `wt-model: note: scores: ...` line on stderr, and an
alias the registry cannot use (a target that names no model) gets the warning
`alias list` prints. `--json` prints one document,
[alias-show.sample.json](contracts/alias-show.sample.json):
`alias` holds `id`, `redirect_to`, `context` and `context_source` (as `alias
list --json`), and `targets`, each with `order`, `model`, `known` (false for a
target the registry has no model for: every other value is then `null`),
`identity_name`, `identity_family`, `score_display`, `score_label`,
`confidence`, `price` (`input`, `cache`, `output`, each `null` when unstated,
and `time_priced`), `subscription` (`price` and `period`, or `null`),
`pricing_updated_at`, the target's own `context` and `context_source`, and
`below_alias`; `warnings` is always present. An id that is not an alias is
exit 1 (with `--json`, a document whose `alias` is `null` and whose `error`
says why). Exit 0 shown, 1 not.

`target add|rm|mv` (#806) change one alias's targets without restating the
rest: `target add <alias> <ID[:ORDER]>` adds a model (`ID[:ORDER]` read as
`--target` reads it; with no order it joins the highest order the alias
holds), `target rm <alias> <ID>...` removes each named model in one write (one
the alias does not hold refuses the command; removing every target is refused,
`alias rm` removes an alias), and `target mv <alias> <ID> <ORDER>` gives a
target another order (an existing group or a new one; gaps are allowed). The
alias must exist (`alias set --target` creates one) and must not be a redirect.
Each is an edit the registry writer applies to the targets it holds under its
lock (the Aliases tab's `a`, `x` and `m` write the same edits), so a change
another program made since the command read the file is kept; a row the edit
leaves alone keeps the file's spelling (no `order` key added to a row that had
none). The rest is `set`'s: `--dry-run` prints `would set alias: <id>`, the
resulting targets, the `context:` line, the database rows, then a `changes:`
block against the live list (`+ <id> order N` added, `- <id> order N`
removed, `~ <id> order N (was M)` moved) and `dry run: nothing was changed`;
a change that makes the window smaller asks (`--accept-smaller-window`
answers yes; no terminal is exit 3) and is checked again inside the write; an
edit the alias already holds is `no change: <id>` and writes nothing; one
registry write, then one route sync. Exit codes as `set`.

`set <alias> --from <src>` (#806), in place of `--target`, gives the alias the
targets of another alias: src's order groups are renumbered to consecutive
orders starting at `--order-offset N` plus 1 (a gap in src's orders does not
survive; the Aliases tab's sync renumbers the same way), after the
`--keep-first ID[:ORDER]` targets (repeat the flag for several; an order left
out is 1), and a src target already kept is not added twice. Without
`--order-offset` src starts after the highest kept order, at 1 with nothing
kept: `alias set alias/claude-opus --from alias/open-pro --keep-first
claude-opus-5-5` puts the subscription model at 1 and open-pro's groups from 2.
A src that is a redirect gives the targets of the alias it redirects to, as
`alias list` shows them; a src that is missing, malformed or without targets,
and an alias set from itself (directly or through a redirect to it), are
refused, exit 1. `--from` is exclusive with `--target`, and `--order-offset`
and `--keep-first` need `--from` (usage errors, exit 1). The alias keeps its
own `context_window`: the source's is never copied, and `--context-window N`
sets or (with 0) removes one as in any set. An alias that exists is edited
under the registry lock over src as it is then; one that does not is created
from src as read. The dry run prints the same blocks as `target`'s, and both
the dry run and the write print one stderr note for each Claude subscription
model the new list drops: `wt-model: note: alias/x drops Claude subscription
model <id> (--keep-first <id>:1 keeps it)`. The window rule, `no change`, the
single write and route sync and the exit codes are `set`'s. Like any set
naming no new key, `--from` writes nothing an older `wt-model` does not read;
the install gate above applies only when `--context-window` writes an
override.

`list --toml` prints the existing aliases as `[[aliases]]` tables in exactly the
shape `apply` reads, and nothing else (it asks neither the model server nor the
proxy): every target carries an explicit `order`, in `alias list`'s order, and
notes are not printed. A redirect, a malformed alias and one that fails the
alias rules (for example a target that names no model) are left out, and one
stderr note names them (`wt-model: note: 2 aliases skipped: <id> (<why>), <id> (<why>)`, `1 alias` for one).
It is exclusive with `--json` (exit 1). `wt-model alias list --toml >
groups.toml` captures a machine's groups; `wt-model alias apply groups.toml` on
another registry replays them, and on the same one answers `no change` for
every alias.

`apply <file>` is `set` for many aliases in one registry write. The file holds
`[[aliases]]` tables as `registry.toml` does and nothing else: `id`,
`targets = [{ model = "<registry id>", order = N }, ...]` (an `order` left out
is the target's position, from 1) and an optional `notes` string, which is
accepted and ignored; any other top-level key or table, a `redirect_to`, an id
given twice and a file with no alias are refused. A refusal of the file, a
file that cannot be read and one refused inside the registry write included,
reads `<file>: <why>; nothing was changed` and changes nothing. Three
refusals read differently and change nothing either: a registry that cannot
be loaded is the registry's own error, a missing approval is `approval
missing: ...; nothing was changed` (exit 3, below), and the window re-check
inside the write ends `the window changed since the check; nothing was
changed, rerun`. A sample file:
[alias-apply.sample.toml](contracts/alias-apply.sample.toml).

```toml
[[aliases]]
id = "alias/example-pro"
targets = [
    { model = "openrouter/example-large", order = 1 },
    { model = "openrouter/example-small", order = 2 },
]

[[aliases]]
id = "alias/example-fast"
context_window = 200000
targets = [
    { model = "openrouter/example-small" },
    { model = "openrouter/example-large" },
]
```

Every alias is checked first, as `set` checks it (a target must already be a
registered model; no alias or native target; no two local targets of one
Exclusive family; an id that is currently a redirect refuses the file), so one
bad alias anywhere refuses the whole file and nothing is changed or asked. An
alias whose effective targets are the ones the file names (the same models at
the same orders) is `no change`: it is not rewritten, and the registry keeps
the spelling it has. An alias the registry holds malformed is never `no
change`, even when the targets it could read match (`list --toml` names such
an alias in its note). When the fault is in its `targets` (an order of 0, an
unknown key in a target), `apply` rewrites the targets, which repairs it:
write the corrected table to a file and `apply` it. A fault elsewhere in the
alias table (an unknown key such as `priority`, a non-string `notes`)
survives a rewrite of the targets, so `apply` refuses the whole file, naming
the alias and its fault, with the remedy: edit the alias in `registry.toml`
by hand, or `wt-model alias rm <id>` and apply again. The rest are written in one registry update and one route
sync runs, only when something changed. The output is one line per alias in
file order, `set alias: <id>` or `no change: <id>`. `--dry-run` prints each
changed alias's plan as `set --dry-run` does (`would set alias: <id>`, targets,
window change and rows; `no change: <id>` for the others), then one `dry run:
nothing was changed` line for the whole file, and changes nothing; it runs
the write's own apply over a copy of the registry, so it refuses what the
real run refuses (an alias `apply` cannot repair included) in the same words.
A file entry may carry `context_window = N` (a positive whole number): it is
written as `set --context-window N` is, and the entry is `no change` only when
its targets and that number equal the registry's. An entry **without** the key
keeps the override the registry holds (the dry run's `context:` line shows it
unchanged); apply is additive and never removes one, so clearing is `alias set <alias>
--context-window 0`. The same override note is printed on stderr for each
changed alias that earns one (by `--dry-run` too), and `list --toml` prints `context_window` after
`targets` for an alias that has one, so `apply` of its output is a no-op.
When any window gets smaller, **one** question
names every such alias and asks y/N (default No); `--accept-smaller-window`
answers yes, and without a terminal or on an answer of no it exits 3 with
nothing changed. As with `set`, the window is checked again inside the write.
Exit codes as `set`: 0 done (also when the routes could not be written and a
warning says so), 1 a plain error or a refused file, 3 approval missing.

What `apply` does not do: it **never removes** an alias the file omits (use
`rm`), and it creates **no models**, no slot profile and no provider rows:
register the targets first (`wt-model model add`, `wt-model cloud-sync`) and
add a slot profile on this host with `wt-model profile slots add`.

`rm` removes the aliases and, through the sync that follows, their rows; the
models they target are not touched. It asks on the terminal (`--yes` skips;
without either it refuses, exit 3). An alias that client sessions use also
needs `--force-in-use`. When one id is not an alias none is removed.

Exit codes of `set`, `target`, `apply`, `rename` and `rm`: 0 done or no change (also when the routes could not be
written: a warning says so), 1 a plain error (a bad target, a refused alias,
a failed registry write), 3 approval missing, nothing changed.

**The routes.** After the registry write one route sync runs. Each alias
becomes one LiteLLM database row per live target (a cloud target always, a
local one while it runs), `model_name` the alias id and the target's own
parameters plus `order`; rows are added before the old ones are deleted, so a
re-point has no gap and no proxy restart. Targets with equal `order` share
the requests (measured on LiteLLM 1.109.1: two equal-order targets each served
part of 30 requests, no even split promised); a lower order is tried first. A cloud target's resolved key is stored, encrypted by LiteLLM,
in its alias row (never printed). Aliases are never written to `config.yaml`.
Detail: [internals/litellm-routes.md](internals/litellm-routes.md#alias-rows).

**When the database cannot be reached** (no proxy pair, `store_model_in_db`
off, a failed list, the deadline) the registry write still happens, exit stays
0, nothing is written to the file, and one warning says:

```text
alias routes unavailable (<reason>); registry written, LiteLLM not updated; run 'wt-model litellm sync' when the proxy answers
```

`alias rm` prints it too, when the rows could not be deleted. Existing alias
rows survive in the database and keep routing. The repair is any full sync:
`wt-model litellm sync` (serve also runs one at start). Until then, while the
gateway does not list the alias id, its catalog row reads `start` when its
local target runs (the alias is unrouted) or any local target must start (the
start re-runs each target's route write, which adds the alias's rows); else `block`
when any target is servable but the alias is not routed; else `start` when no
target is servable but any target can start; else `block`. The one
exception to the warning: with no `config.yaml` at all (no LiteLLM set up on
this machine) the write runs no sync and prints nothing.

**Renaming** (#687). `wt-model alias rename alias/old alias/new` makes one
locked registry write: `alias/new` gets `alias/old`'s current targets, and
`alias/old` becomes a **redirect**, `redirect_to = "alias/new"` with no
`targets` of its own. A redirect routes to whatever its target alias targets,
resolved at read time (`Config.AliasTargets`), so a later `alias set
alias/new` moves both ids and the two cannot drift. The one route sync that
follows leaves both ids with a row per live target (add first, so there is no
gap and no proxy restart), and the catalog keeps `alias/old` launchable (its
row carries `redirect_to`), so running sessions and unchanged slot profiles
keep working. A rename never changes the window, so it asks nothing. The rules:
one hop only (the target is a real alias that is not a redirect, and no other
redirect points at the old id: remove those with `alias rm --finished`
first), the new id must not exist, and an alias that a redirect points at is
not removed until the redirect is (`alias rm alias/new` names the redirects;
one `rm` of both works in either order). `--dry-run` prints the plan and the
rows the sync would write. The output ends with the line `next, move the slot
profiles that use it: wt-model profile slots repoint alias/old alias/new`: the
one slot-profiles file lives in this host's wt-model home, but a rename never
edits it, so [repointing](wt-agents/slot-profiles.md#repointing-a-renamed-alias)
is explicit. A slot launch on a redirect prints `wt: note: alias/old is
renamed to alias/new; run 'wt-model profile slots repoint alias/old alias/new'
on the model server's host` and goes on. Once no profile uses the old id, `wt-model alias rm --finished`
removes every redirect no client session uses (it keeps and names the ones in
use; with the running server's sessions unreadable it refuses, exit 3,
unless `--force-in-use`, which also removes redirects in use); a plain
`alias rm alias/old` works too, under the same in-use guard. An older
`wt-model` reads a redirect as a malformed alias and freezes its rows
(they keep routing, unchanged), which is safe: update the server first.

**Upgrade order.** An older `wt-model` refuses every registry write once
`[[aliases]]` exists, and ignores alias rows (its start, stop and sync neither
add nor remove them). Run `make install`, then run `wt-model restart` before
the first `alias set` (it reloads the job itself when the plist's arguments
changed, which a `kickstart` alone would not pick up). Install the server and the clients together: a client
refuses a server whose wire schema differs from its own, in either direction
(`CHANGELOG.md`, the scores cutover moved it to 3).

An alias with no live target has no rows: LiteLLM answers its unknown-model
error. The warning `alias/<x> has no live target` is said once, by the write
that takes the alias's last row away (#691); a later sync, or a stop of one
of its targets, finds the alias already unrouted and stays quiet (`alias set
--dry-run` and the `unrouted` outcome still show the state). A target that is
only unresolvable (a cloud key missing from serve's environment) keeps its
existing row and warns. Rows are compared by the hash stamped on them, so a
hand edit in the LiteLLM UI that keeps the stamp is not detected. Two aliases
with one id fail the registry load, the one case where a bad alias does.

**Launching.** `-M alias/<name>`, the picker and slot profiles list and launch an alias like a model. A launch with no pin never picks an alias: it launches the one launchable model, or, with several, hands a terminal launch to the picker and refuses one without a terminal. The picker lists aliases in their own band after the slot profiles and opens its cursor on one when it is the row the last launch picked (and not blocked) or, with no such row, the first row that is not blocked.

The Aliases tab of `wt-model model` does the same set and remove on a terminal (see [The Aliases tab](#the-aliases-tab-wt-model-model)).

## `wt-model identity`

An **identity** says that several registry rows are one underlying model: the
omlx build, the ollama tag and the OpenRouter id of the same weights. It is a
reviewed claim with the evidence it rests on, kept in a catalog, so a tool that
meets the model under three ids can join them. It is not the registry's
`family` (the hand-set grouping `-F` filters on); the catalog has its own two
keys and they are always spelled `identity_name` and `identity_family`, never
bare `name` or `family`. A scorer's `scores.toml` joins to the registry through
the identity's name; the file's format is [wt-scores.md](wt-scores.md).

```text
wt-model identity list [--json]
wt-model identity resolve <provider_id>/<model_name> [--json]
wt-model identity add <provider_id>/<model_name> --name NAME --evidence TEXT [--family FAMILY] [--dry-run]
wt-model identity suggest [--json]
```

The catalog is the shipped one (embedded in `wt-model`, mirrored for readers at
[`docs/contracts/identity-catalog.toml`](contracts/identity-catalog.toml);
it is code, not config, and `wt-model` never edits it) merged with your overlay,
`identity.toml` in the wt-model home (`~/.config/wt-model/identity.toml`;
`XDG_CONFIG_HOME` moves it, like the rest of the home). With no config home
there is no overlay and the shipped catalog still works. The registry is never
touched: no key or table is added to `registry.toml`, and `wt-model model add`
does not consult the catalog. Matching is exact: a row belongs to an identity
only when the catalog lists that `provider_id` and `model_name`, with no case
folding, trimming or normalization. A row the catalog does not list is
**unmatched**, which is not an error anywhere: the commands print it as
unmatched, and every other command works as before.

**`list`** prints one line per identity: `NAME`, `FAMILY`, `ROWS` (how many
registry rows the catalog lists for it) and `SOURCE` (`shipped`, `overlay`, or
`shipped+overlay` when your overlay added rows to a shipped identity). With
`--json` it prints one document (`schema`, `catalog_version`, `overlay`,
`identities[]` with every row, `evidence`, `checked_on`, `source`, and
`notes[]`; every key is always written), pinned by
[`identity-list.sample.json`](contracts/identity-list.sample.json).
An empty catalog prints one line saying so.

**`resolve`** looks up one row and prints its `identity_name` and
`identity_family`, two spaces apart. The argument is split at the first slash
only, so a model name with slashes works. Exit 0 when the row has an identity;
exit 1 when it has none (one line on stderr). With `--json` a well-formed
argument prints the document (`provider_id`, `model_name`, `matched`,
`identity_name`, `identity_family`) either way, empty strings for a miss; a
malformed argument is a usage error with no document.

**`add`** records one claim in the overlay: this row is (a build of) the
identity `NAME`. A `NAME` the catalog does not know becomes a new identity
whose family is `--family`, else the name; a known one gains the row and keeps
its shipped family; a `--family` that differs from the known identity's family
is refused (exit 1), and so is a `NAME` that a shipped identity has superseded
(the message names the identity to add the row to). Today's date is stamped as
`checked_on` and added to the evidence; when the identity already has an entry
in your overlay, the new evidence is appended to that entry's as
`; <evidence> (added YYYY-MM-DD)` and `checked_on` becomes that date. A row already listed under `NAME` changes nothing (the line says
`already`); a row another identity owns is refused, naming it. The overlay is
copied to the home's `backups/` directory before it is replaced, and the write
takes the overlay's lock. `--dry-run` judges the claim the same way, prints what
would change and writes nothing (no lock, no backup). With no config home there
is no overlay to write and the command refuses. Exit 0 when the row was
recorded or already was; exit 1 when it was refused, with nothing written. An
overlay the parser reports any problem in (a dropped entry, an unknown key, a
value of the wrong type) is left as it is, because a rewrite would delete what
the parser skipped: fix it by hand first. `add` also refuses, writing nothing,
when the new row would not resolve to `NAME` once the overlay is merged (an
overlay identity the merge drops whole takes the row with it).

**`suggest`** reads the registry and, for every row the catalog does not list,
prints `<provider_id>/<model_name>  -> <identity_name>` when exactly one
catalog identity has the same name once serving words (`mlx`, `4bit`, `cloud`,
...) and punctuation are set aside, or `no proposal`. A row that by design
never has an identity — every `native` row and claude's `opusplan` — is left
out. It applies nothing: check
a row against its model card, then record it with `add`. `--json` prints
`{schema, suggestions[], notes[]}` (`provider_id`, `model_name`, and
`identity_name`, empty for no proposal), pinned by
[`identity-suggest.sample.json`](contracts/identity-suggest.sample.json).
Exit 0 when the report was printed.

A problem found while reading the catalog is one `wt-model: note: identity: ...`
line on stderr for `resolve`, `add` and `wt-model model list` (text and `--json`
alike: stdout stays the listing or the document). `list` and `suggest` print
it on stderr in their text output, and under `--json` carry the lines in the
document's `notes[]` instead. The stderr line is the document's note behind
the `wt-model: note: ` prefix (style guide N1 and M4, so a filter on
`wt-model: ` keeps it); the `notes[]` entries themselves still begin
`identity: `, the package label, and are unchanged.

### What the overlay may do

An overlay is a TOML file with `schema = 1` and `[[identity]]` entries (a
`version` is optional there); an empty or whitespace-only file is an empty
overlay. It may **add** a new identity, or **add rows** to a shipped one. It
cannot change a shipped identity's metadata: an entry for a shipped identity
whose `identity_family` disagrees keeps the shipped family, with a note naming
both, and its rows are still added; its own `supersedes` or `models_dev_key`
is ignored the same way, one note each. When the overlay extends a known
identity, a row another identity already owns is dropped alone; a new overlay
identity with such a row is dropped whole. An unknown key (a typo, at file,
entry or row level) is a note and is ignored; the entry stays. A value of the
wrong type (`checked_on = 2026-11-29` unquoted is a TOML date, not a string)
drops only its entry. The catalog never fails a caller: an unreadable overlay
or a bad entry is one `wt-model: note: identity: ...` line on stderr (under `--json`, a
`notes[]` entry in the `list` and `suggest` documents instead), and the rest
of the catalog is used. An entry with no
`identity_name` is named in a note by its position, `entry #N`. When `add`
rewrites a symlinked overlay, the link is replaced by a regular file (mode
0644); the file it pointed to is left as it was.

Both names match `^[a-z0-9][a-z0-9.-]*$`. `identity_name`, `models_dev_key` and
each `(provider_id, model_name)` pair are unique across the whole catalog
(`models_dev_key` ignoring case, as modeltiers compares keys; the spelling as
written is kept). A row's `build` is optional printable text of at most 40
characters; `provider_id`, `model_name`, `vendor` and `models_dev_key` may not
hold a control character.

### The evidence rule

Every entry carries `checked_on = "YYYY-MM-DD"` (a quoted string, not a TOML
date) and an `evidence` that is non-empty and contains a `YYYY-MM-DD` date.
Evidence says what the mapping rests on: a model card, a vendor page, a hash of
the weights, a tool's own resolution. **A name or an architecture match alone is
not evidence**; it is what `suggest` offers as a hint. An entry without
evidence, or without a date in it, is dropped with a note.

The two `model list --json` keys are described under
[`wt-model model list`](#wt-model-model-list---json), pinned by
[`model-list.sample.json`](contracts/model-list.sample.json).

Illustrative example (the identities are made up; your catalog differs, and
`list` shows it):

```text
$ wt-model identity resolve omlx/Qwen3.8-27B-8bit
qwen3.8-27b  qwen3.8
$ wt-model identity add ollama/qwen3.8:27b --name qwen3.8-27b --evidence "publisher model card lists the Q4 build as example-org/Qwen3.8-27B-GGUF, read 2026-11-29" --dry-run
would add row ollama/qwen3.8:27b to identity qwen3.8-27b in /Users/user_name/.config/wt-model/identity.toml
```

## `wt-model usage`

```text
wt-model usage [--since DUR] [--json]
```

What each alias in the registry and each served model handled over a window
(`--since` 1 minute to 90 days, default 1 hour): one block per alias, the
four Claude slot aliases first, with every target of its chain and what it
served, then a table of the served models. It reads the registry and
LiteLLM's spend log directly, so it works with `wt-model serve` stopped, and
writes nothing; a session machine reads the same report with `wt usage`,
through the server. Exit 0 when the report was printed, 1 for a bad `--since`
or usage it could not read (the chains still print, with no counts). Flags,
the reading guide, the JSON document and exit codes: [wt-usage.md](wt-usage.md).

## `wt-model profile`

```text
wt-model profile list
wt-model profile on|off
wt-model profile slots add <name> --slot SLOT=ID... [--default SLOT] [--env K=V]... [--comment TEXT] [--context N]
wt-model profile slots set <name> [--slot SLOT=ID]... [--default SLOT] [--env K=V]... [--unset-env K]... [--context N]
wt-model profile slots rm <name>
wt-model profile slots repoint <alias/old> <alias/new> [--dry-run]
wt-model profile import [--from DIR] [--dry-run] [--yes] [--force]
```

The wt-model home holds the one copy of the two profile files that sessions
pull from the model server: `profiles.toml` (automatic profiles) and
`slot-profiles.toml` (slot profiles). `list` prints both. `on|off` switch
automatic profiles for every session. `slots add|set|rm|repoint` take the
flags `wt profile slots` used to take (it is now a pointer to these
commands, exit 1), and they edit the host file; a slot id must be a model or
an alias of this host's registry (no model server is asked). Every edit keeps the file's comments, is checked against the agents'
capability tables (`internal/agentcaps`), backs the old file up into
`<home>/backups` (the newest 20 are kept) and is refused when the file changed
while the command ran. Exit 0 written (or, for `repoint`, no change needed), 1 nothing was changed; these commands never exit 3.

The same files are edited by the Profiles and Slot profiles tabs of
`wt-model model` (tab order Models, Aliases, Profiles, Slot profiles, Setup):
each lists the entries with their status, shows one in detail (environment
keys only, never values) and offers add, edit and remove with a y/N prompt;
the Profiles tab also toggles the global `enabled` switch. A save is refused,
and the file read again, when its modification time changed since the tab read
it.

`wt-model serve` serves the two files' raw text at `GET /control/v1/profiles`
([wt-model-server.md](wt-model-server.md)); a session with a model server
fetches them at every launch. Anyone holding the server token can change what
every session launches, and values are applied exactly as written.
`wt profile list`, `show`, `status` and `slots usage|candidates` read the
served copy on a session.

`import` copies the session-side `~/.config/agent-wt/profiles.toml` and
`slot-profiles.toml` (or the two files in `--from DIR`) into the home once.
It never merges. A target that exists is refused unless `--force`, which backs
it up first. A source that is not a regular file (a symlink to one is read) or
not valid TOML stops the whole import; those are the only checks it makes.
The host files are written mode 0600 whatever the source's mode (profile
`env` can carry tokens). The source files are never changed or deleted.
Start with `--dry-run`. Without `--yes` it asks on the terminal. Exit 0
copied, 1 refused or failed, 3 approval missing.

**Upgrade order.** When upgrading to the build that moved profiles here, run
the import on the machine that holds the profile files **before** `make
install` and the `wt-model serve` restart; for files on a session machine,
copy them to the host and run `wt-model profile import --from DIR` there.
Once the new server runs, sessions stop reading their own files: until the
import, every session loses its slot-profile rows and automatic profiles,
with only the note that the local files are ignored.

## `wt-model version`

`wt-model version [--json]` prints this binary's build and the client-server
compatibility epoch its ping reports (the same values `wt version` compares
against). It reads nothing from the machine and starts nothing. `--json`
prints `{"version":1,"build":{version,commit,built},"epoch":N}`. Exit 0.
`wt-model --version` still prints the build line alone.

## `wt-model update`

`wt-model update [--check] [--yes]` updates this machine from the repo checkout
the binary was built in: `make -C <checkout> install-all`. After a successful
update on a terminal it offers `wt-model restart` (its own plan and question,
naming live client sessions), because the running server keeps the old binary
until restarted; with no terminal it says to run `wt-model restart`. Full
reference, exit codes and `--check`: [wt-update.md](wt-update.md). With no
usable checkout it exits 1: this build records no checkout, so an
update needs the checkout (`wt update` has the repo-less path, for `wt` alone).

## `wt-model gateway`

```text
wt-model gateway
wt-model gateway subscription on|off [--dry-run]
```

The host's `[gateway]` table in the wt-model home's `config.toml`
(`~/.config/wt-model/config.toml`), which `wt-model serve` reads once, at
start (#693). Bare `gateway` shows it and changes nothing: whether the Claude
subscription header mode is switched on, and which TLS pair serve speaks with
(paths only). The Setup tab (`wt-model setup`) shows the same switch as its
`gateway` status row, and its `g` key turns it on or off (the same writer,
`Turn subscription passthrough on? [y/N]`, default No; the status line names the
backup and the restart). `g` acts when the other write keys do: not while the tab
is still reading, busy, or holding a `config.toml` that does not parse.

`gateway subscription on|off` writes `subscription_passthrough`, the one key
that has a writer; `tls_cert` and `tls_key` stay hand edits. It changes that
key and leaves the rest of the file (the `[litellm]` table, the TLS pair) as
decoded, under the lock the proxy pair's writer uses, keeps the file's mode,
and writes through a symlink. A `config.toml` that does not parse is refused and
left as it is. The file it replaces is first copied, byte for byte, to
`backups/config.toml.bak-<date>-<time>` beside it (a 0700 directory, a 0600
file), and the command prints that path. Like `litellm set`, a real write drops
the file's hand comments. Backups are never pruned, so a scripted toggle
leaves one file per change in `backups/`; delete old ones by hand. Asking for what the file already says prints
`already on; nothing was changed` and writes nothing, and `--dry-run` says what
would change and writes nothing.

A change takes effect when serve is restarted: run `wt-model restart` (or press
`R` in `wt-model setup`); the command says so.
With the mode on, serve checks the proxy for subscription hazards at start and
then every minute, and turns the mode off at the first hazard (it stays off
until serve is restarted)
([What keeps it off](wt-model-server.md#what-keeps-it-off)).

Exit codes: `0` done (also when nothing needed changing), `1` any failure: a word
other than `on` or `off`, a `config.toml` that cannot be read or written.

## `wt-model token`

```text
wt-model token status [--scan-transcripts]
wt-model token rotate [--name NAME] [--dry-run] [--yes] [--no-restart] [--scan-transcripts]
wt-model token copy-to [--ssh-config FILE] [--url URL] [--remote-wt PATH] [--name NAME] [--dry-run] [--yes] HOST
wt-model token add NAME [--header-mode] [--admin] [--local-only] [--dry-run] [--yes]
wt-model token revoke NAME [--yes]
wt-model token demote-default [--header-mode] [--admin] [--dry-run] [--yes]
wt-model token restore-default [--dry-run] [--yes]
```

The model server's token file (the path the `local.wt-model.serve`
LaunchAgent names with `--token-file`, `~/.config/wt-model/server.token` for a
setup `wt-model setup` made). None of these commands prints a token, puts one
in an error or keeps one in a backup: the only thing ever shown is a fingerprint,
the first 8 hex characters of SHA-256 over a domain label and the token
(`tokenfile.Fingerprint`). Two copies of a token have the same fingerprint.
All of them run on the machine that runs the server. `rotate` restarts
the agent `WT_MODEL_LABEL` names when it is set, and warns when a redirected
`HOME` or `XDG_CONFIG_HOME` would still restart the real one
([A scratch LaunchAgent label](wt-model-server.md#a-scratch-launchagent-label-wt_model_label)).

### `status`

Read-only. It prints a block of rows (an illustrative shape, not live
output):

```text
token file   /Users/user_name/.config/wt-model/server.token
mode         0600 (ok)
modified     2026-12-01 10:00:00
fingerprint  1a2b3c4d
server       pid 4242, listening 127.0.0.1:8787, started 2026-12-01 10:00:05
server holds this token   yes
client copies on this machine
  /Users/user_name/.config/agent-wt/remote-model-server.token   absent
  files holding the current value: /Users/user_name/.pi/agent/models.json
```

- The token file: path, mode (a loose mode is flagged with the `chmod 600`
  fix, and the file is then not read, so there is no fingerprint), modified
  time and fingerprint. A token shorter than 32 characters adds a `warning`
  row that `wt-model token rotate` replaces it (in the block only; nothing
  goes to stderr).
- The server: the running server's runtime record (pid, listen address,
  start time), or `no runtime record`.
- `server holds this token`: answered by pinging the server with the file's
  token. `yes`; `no` with the reason (the file changed after the server
  started, or the server holds a different token: run `wt-model restart`); or
  `not reachable` with the reason (no record and no listen address, a refused
  connection, TLS settings that cannot be used).
- Client copies on this machine: the remote client file
  `~/.config/agent-wt/remote-model-server.token`, `same`, `differs` or
  `absent` against the server's token. Then the files that hold the current
  value, by name only (a `[model-server]` token file on another path shows up
  there, not as a `same`/`differs` row), and an `orphan` line when an earlier
  setup left `~/.config/agent-wt/model-server.token`, which nothing reads.

- Named client tokens, after that block: `named tokens  none in DIR`, or one
  row per valid token with its name, fingerprint, grants (`header_mode`,
  `admin`, and `local_only=yes` for a [local-only
  token](wt-model-server.md#local-only-tokens)) and whether the running server accepts that value (one ping per
  token; `the server refuses it` means it has not read the directory yet, or
  runs under another home or an older build), then each rejected file with its
  reason (a loose mode, a symlink, a foreign owner, a short token, a duplicate
  of another value, a reserved or invalid name). A token directory the server
  cannot trust or read (a symlink, group or other writable, unreadable), or a
  malformed `index.toml`, is the **first line of the output**, `degraded`,
  with the reason: the server then keeps only the token file, or keeps named
  tokens with every grant off. The directory is the one the running server's
  record names (`token_dir`), else `tokens/` in the wt-model home. The block's
  `server holds this token` row is about the token file, `default`, only. A
  `default` whose grants were demoted prints `the token file (demoted)` with its
  real grants, and a `server reports` row when the server's answer differs;
  `server is older than this build: it ignores the [default] table` says a
  demotion is recorded that the running server does not apply. When a `.local`
  file holds the token file's value, `default` shows `local_only=yes`, the
  file and the way out.
- `readers of default`, printed only once a valid `host` token exists: what on
  this host still resolves to `default`, by kind and place, never a value:
  `config` (`[model-server] token_file` in `config.toml` names the token file,
  a symlink to it or a copy of it, judged by the value it loads),
  `env-file` (`WT_MODEL_TOKEN_FILE` does, by the same rule), `env-literal` (`WT_MODEL_TOKEN`
  holds its value, named by variable only), `client-file` (a file of the
  stale-copy scan holds its value, for example pi's `models.json`; the scan
  runs without transcripts here) and `live-session` (client sessions
  registered under the name `default`, or `live sessions: unknown (<reason>)`
  when the server's sessions could not be counted by token: a host session
  launched before a repoint may still present `default`'s value). With none: `readers of default  none
  found`. It is the list `demote-default` works from.

The fixed scan list is: the `[model-server]` token file (when it is another
path), the remote client file, pi's `~/.pi/agent/models.json`, the session's
`~/.config/agent-wt/slot-profiles.toml`, `config.toml`, `profiles.toml` (the
legacy or native-mode profile copies stay in the scan after `wt-model profile
import`, which never deletes them) and `profiles-cache.json` (the session's
cached copy of the server's profiles), the host's
`~/.config/wt-model/profiles.toml` and `slot-profiles.toml` (a profile's `env`
can carry the token), and their dated backups in `~/.config/wt-model/backups/`
(`profiles.toml.bak-*`, `slot-profiles.toml.bak-*`; the directory is named in
the checked list). Each file is read up to 4 MiB at each end
(first and last); a larger or unreadable one is named as not fully scanned.
Names only, never a line of any file.

`--scan-transcripts` adds the agents' session transcripts
(`~/.claude/projects`, pi's sessions). It is off by default because those
directories can be large, and it is bounded by 20 seconds for all roots
together, with no file-count cap: a large transcript directory is read to the
end unless the time runs out. The two roots are read as one list, newest file
first (by modification time, across both roots), so when the time runs out it
is the oldest sessions that were not read, whichever root they are in: a large
`~/.claude/projects` cannot keep pi's newest sessions from being read. The
files that hold the token are printed in that same order, newest first (the
path breaks a tie), not in path order, so the list can change between runs as
sessions are written. Before it reads any file the scan lists each root and
takes each file's modification time. The listing may use half of the 20
seconds, shared between the roots in turn, pi's sessions first (until 5
seconds, then `~/.claude/projects` until 10, so the Claude tree also gets
whatever pi's sessions did not use), and lists the most recently changed
directories first, so a very large tree still leaves time to read what was
listed. The half is a floor for the reads, not a cap on the scan: when the
files listed have all been read and time is left, a root whose listing was
cut is listed again under the rest of the 20 seconds and the files that
listing adds are read, newest first. That listing goes on past the
directories the first one listed to their end instead of walking them again,
so a tree that can be listed and read within the 20 seconds is still read to
its end. A root left partly
unread is printed as one line:
`not fully scanned: ROOT: stopped after the 20s time bound` when it was listed
and the reading ran out of time,
`not fully scanned: ROOT: listing stopped at its share of the 20s time bound: N of the M files listed were read, files it did not list were not`
when its listing was cut short (`... before any file was listed: none was read`
when it listed nothing). A root with transcripts over 4 MiB (read at both ends, so a
token appended late in a long session is still found; their middle is not
read) adds one
`not fully scanned: ROOT: N transcripts over 4 MiB were only partly read`
line, so a clean result is never mistaken for a complete one.

Exit codes: `0` printed, whatever the state (a loose file included); `1` no
readable token file (missing, a directory, a dangling link, a link loop) or a
`config.toml` that cannot be read, the block printed first; `2` and `3` are not
used.

### `rotate`

Replaces the token file with a generated token (32 random bytes, base64, mode
0600: what `umask 077; head -c 32 /dev/urandom | base64 > FILE` makes by hand,
which stays the fallback), restarts the server onto it, checks that the new
server accepts it and prints the new fingerprint. The old token is kept
nowhere: no backup.

Every refusal comes before anything is written: a token file that is a
symlink (the refusal names the resolved target, where the chain ends when a
link points at another link, an absolute path even for a relative dotfiles
link, and the way out is to set the token file to it or replace the link with
a file; a chain that never reaches a file, a loop, is refused as one), a
directory or another user's; a server that
is not the agent's own
(a live runtime record that names another server than the plist's); an agent that cannot be restarted (an unmanaged plist that is
not loaded or lacks `--listen` or `--token-file`, a bad `[gateway]` TLS pair).
`wt-model restart`'s refusals apply, as rotate restarts through the same
engine. It prints the plan, then asks (`--yes` answers). The restart cuts the
in-flight requests of the server's client sessions, and the question says
how many sessions use it. With no terminal and no `--yes` it exits 3 and
changes nothing. `--dry-run` prints the plan and changes nothing. After
confirmation, the apply re-reads the service under the setup lock without
asking for client sessions again. A fresh refusal or a changed token file,
plist, listen address or restart kind stops it before any write or restart
(exit 1, nothing changed); otherwise the wait uses the runtime record read
under that lock, so another restart completed while the question was open is
not accepted as this one's new server.

After a successful rotation it prints `wt-model: token rotated: fingerprint XXXXXXXX`,
then the stale-copy report: the known files that still hold the old token
(`files still holding the old token: ...`, or `no known file holds the old
token`), any location not fully scanned, and two reminders for the holders
no scan can see: running agent sessions hold the old token in their
environment (relaunch them), and remote clients hold their own copy (send the
new token with `wt-model token copy-to HOST`). The scan reads the same fixed
list as `status`; `--scan-transcripts` adds the transcripts, with the same
bounds. The report is printed whenever the new token was written, including on
the exit-2 path where the restart could not be confirmed: the old token is
kept nowhere and `token status` scans for the *new* value, so that output is
the only record of the copies still holding the old one. When the old token
could not be read (the file was missing, empty or unreadable) the report says
`the old token could not be read: no scan for its copies was made` instead of
claiming no file holds it, and no file is scanned.

`--no-restart` writes the file only. It says `wt-model: token written:
fingerprint XXXXXXXX (server not restarted)`, that the running server still
holds the old token, and prints the `wt-model serve --listen ...` command to
restart by hand (`wt-model restart` does it). Run from inside a session that
uses this server, any rotate warns in the plan on stdout (a `warning: ` line
under `left alone and notes:`, not repeated on stderr) that the restart cuts
that session's own model; it never refuses for that.

| Exit | Meaning |
|---|---|
| 0 | Rotated and the new server answers; or `--dry-run`; or `--no-restart` wrote the file |
| 1 | Could not start, no restart issued: a refused token file, no agent to restart, a bad flag, a failed write. After a failed write the file's content is unconfirmed (a durable write renames before its last fsync): `wt-model token status` shows which token is on disk |
| 2 | The token was written or the restart issued but the new server did not answer in time: the stale-copy report is still printed, then run `wt-model restart`, then `wt-model token status` |
| 3 | Approval missing (no terminal and no `--yes`) or declined |

The Setup tab (`wt-model setup`) shows the same check in its token group:
`ok (FINGERPRINT); server holds it`, or, when the server does not, `ok
(FINGERPRINT); restart needed (press R)` (`server does not hold it` when R
cannot act at that moment). No such line is shown when the check was not made
or the server did not answer (the server-check row says why): in remote or
native mode, under `WT_MODEL_TOKEN` or `WT_MODEL_URL`, for a loose or missing
token file, and when the session's token file (`WT_MODEL_TOKEN_FILE` or
`[model-server] token_file`) names another path than the file the server
loaded: the LaunchAgent's `--token-file`, else the `token_file` of serve's
runtime record (`serve.json`) on a host with no plist naming one (with
neither, the ping is all there is). That last case is a stale *copy*: its 401 is a reason to
update the copy, not to restart the server. The tab's `T` key runs the same
rotation plan; [wt-model-server.md](wt-model-server.md#wt-model-setup) has its
local-agent and served-file rules.

### `add`

```text
wt-model token add NAME [--header-mode] [--admin] [--local-only] [--dry-run] [--yes]
```

Make a named client token, so a peer holds one of its own with only the
grants it needs ([Named client tokens](wt-model-server.md#named-client-tokens)).
It generates 32 random bytes in base64 (the generator `rotate` uses), writes
`tokens/NAME` (0600) in the token directory, creating the directory (0700) on
the first add, and then the entry in `index.toml`; it then asks the running
server with the new value every 250 ms until it accepts it, for at most 3
seconds (twice the server's one-second directory check, plus one). When
the token has a grant it then waits one more directory check before printing
`grants loaded`, because the server may have read the directory between the
token file and the index entry and accepted the value before it held its
grants. Under its lock `add` (and `revoke`) also deletes any `.tmp-*` file a
killed earlier writer left in the directory, since such a file holds a token
value that nothing else would remove. It prints
the name, the directory, the grants and the fingerprint, and **never the
value**: send it to the client with `copy-to HOST --name NAME`.

- `NAME` is 1 to 32 characters of `a-z`, `0-9` and `-`, starting with a letter;
  `default` is reserved for the token file.
- `host` is the host-only token, the one the host's own commands and a local
  session use when `tokens/host` exists (`wt-model token add host`). It always
  holds both grants whatever `index.toml` says, so `--header-mode` and
  `--admin` with it are refused (exit 1, nothing created); the beyond-loopback
  header-mode question still applies. `copy-to --name host` is refused: it
  never leaves this host. See the
  [Runbook](#runbook-host-token-and-demoting-default-853).
- With no flag the token has no grants: it serves every ordinary request and
  is refused (403 `subscription_token_scope`) in the subscription header mode
  and (403 `forbidden_scope`) for `stop` and job cancel. `--header-mode` and
  `--admin` grant those two, and are the only ways to.
- `--local-only` restricts the token to local models, whatever the client asks
  for. The file is `tokens/NAME.local`; every other command takes `NAME`. It
  goes with `--admin`, and is refused with `--header-mode` or the name `host`.
  Its requests are refused (503 `local_key_unavailable`) until the host has a
  local key, made once with `wt-model litellm local-key create`
  ([The local key](wt-model-server.md#the-local-key): LiteLLM stores no prompts
  under it, but still stores error text, which can echo prompt text). Web search
  is removed from its requests, and `wt-model`'s ping lists the
  [protections in force](wt-model-server.md#what-the-ping-reports). What the
  token allows, what refuses it and what stays unchecked:
  [Local-only tokens](wt-model-server.md#local-only-tokens).
- `--header-mode` on a server that listens beyond loopback (or whose listen
  address is unknown) asks first, because the holder can then send a Claude
  login through the gateway; `--yes` answers, and no terminal without it is
  exit 3 with nothing created.
- It refuses, before writing anything: a name that is invalid or taken (in
  either form: `add` does not convert a token, so revoke it first), a
  token directory that is a symlink or that group or other can write, and a
  malformed `index.toml` (rewriting it would drop other tokens' grants: repair
  it, or remove the entry by hand).
- `--dry-run` prints the plan and creates nothing, the directory included. A
  server whose record names no token directory (started with `--token-dir ""`
  or by an older build) is noted: it does not read the directory until it is
  restarted with this build.

| Code | Meaning |
|---|---|
| 0 | Added and the server accepts it; or no answer could be had from a server (printed as `not reachable` with the reason: not running, or a ping that failed other than by a 401; it reads the directory when it starts); or `--dry-run` |
| 1 | Refused or could not write. After a failed index write the token file stays: it is valid with no grants |
| 2 | Written, but the running server did not accept the value in time (or the command was interrupted before it answered): it runs under another wt-model home, is an older build, or was started with `--token-dir ""`; `wt-model restart` with this build, then `wt-model token status` |
| 3 | Approval missing or declined (`--header-mode` beyond loopback) |

### `revoke`

```text
wt-model token revoke NAME [--yes]
```

Remove a named token: the index entry first, then the file, so a crash between
the two leaves a valid token with no grants rather than a grant with no token,
and running `revoke` again finishes it. It asks first (`--yes` answers; no
terminal without it is exit 3 with nothing removed) and says how many client
sessions are registered under that token's name (the server records the name of
the token that registered each session, so a name is what `revoke` can count; a
session can still send another token on `/v1`, and one whose token was rotated
in place keeps its name). A server that does not report names (one that
predates the catalog's `session_tokens`) gives the total instead and says any may be the token's. Then it asks the running server with the old value until it answers
401, for at most 3 seconds. No restart is needed, and a request already
streaming when the token is revoked finishes: its next request is 401. A
restart cuts it at once.

When both `NAME` and `NAME.local` exist, `revoke` removes both. When `default`
or another name holds the same value, that value stays accepted, and the
question says as whom instead of promising a 401. With no `.local` file
involved that is still exit 2, naming the other holder, since the revoke has not
ended anyone's access: revoke or rotate that token too. **Revoking a `.local` token
can then lift the restriction**: the plan says so on a `restriction` line, such
as `default regains cloud models and the header mode`. Read it before you
answer, or use `--yes`. If wt cannot check this it prints a `warning` line and
still asks.

`default` is refused (replace it with `rotate`), as is a name nothing holds,
and so is `host` while `default` is demoted (it would leave no admin token:
`restore-default` first) or while `index.toml` is malformed (whether `default`
is demoted cannot be read: edit or delete its `[default]` table by hand).
Revoking `host` while `default` is local-only is not refused, but then neither
has the header mode. For
any other name a
malformed `index.toml` is not rewritten: the file is removed, which revokes the
token on its own, and the command says the index needs repair. Exit codes: `0`
revoked and the server refuses the old value, or another name holds a value
that a `.local` file restricts or did until now (said), or no answer could be had from a server (`not reachable` with the reason; a ping that failed other than by a 401
counts, so check `status` if it says anything but not running);
`1` refused or could not remove; `2` removed but the server still accepted the
old value at the deadline (another name holds it, which the message names, or
the server keeps its last tokens for up to 60 seconds when it cannot read the
directory; `wt-model restart` ends that at once); `3`
approval missing or declined.

### Runbook: peers with tokens of their own (#848)

Until every peer has its own token, every peer holds `default`, which can do
everything. On the model host, with the build that has these commands
installed and serving (`make install`, then `wt-model restart`: an older
server ignores the token directory, so `add` would exit 2):

1. `wt-model token status`: one token, `default`, and `named tokens  none`.
2. For each peer, `wt-model token add NAME` (no `--header-mode`, no `--admin`),
   then send it to the peer with `wt-model token copy-to HOST --name NAME`.
   Relaunch the peer's session and run `wt smoke` there. To replace a peer's
   token later, `wt-model token rotate --name NAME` and send it again.
3. Only when every peer has its own token, `wt-model token rotate`: it replaces
   `default`, restarts and verifies, and any peer still holding the old
   `default` now gets 401, which is the point.
4. Give the new `default` to nothing but the host. Relaunch every host session
   that read it with a literal `WT_MODEL_TOKEN`; sessions that follow the token
   file need no action.
5. `wt-model token status`: `default` has no copies elsewhere, each peer shows
   its own name and grants.

### `demote-default` and `restore-default`

```text
wt-model token demote-default [--header-mode] [--admin] [--dry-run] [--yes]
wt-model token restore-default [--dry-run] [--yes]
```

`demote-default` records a `[default]` table in the token directory's
`index.toml` (see [The `host` token](wt-model-server.md#the-host-token-and-demoting-default-853))
so that `default`, the token file's token, loses the header mode and the
`admin` grant, and only `host` keeps them. `--header-mode` keeps the header
mode on `default` and `--admin` keeps admin; with neither both go. Both
together is exit 1 (nothing to demote: use `restore-default`).

It refuses, in this order, with nothing written (exit 1):

1. a token file it cannot read (no value to confirm with);
2. no valid `host` token (`wt-model token add host`); a `host` file that is
   not a token of its own (the token file's value, or the value of a named
   token sorting before it: the server rejects it as a duplicate); or a server
   that is not reachable, does not accept the host token within the poll or
   does not report both grants for it (a demotion could not be confirmed);
3. a running server older than this build: its ping carries no `token_grants`,
   so it would ignore the table (`wt-model restart` first);
4. a reader of `default` it cannot offer to move: `WT_MODEL_TOKEN_FILE` naming
   the token file (or a symlink to it or a copy of it), or `WT_MODEL_TOKEN`
   holding its value. They are listed (by
   variable) for you to change and are never edited;
5. a malformed `index.toml` (it is not rewritten; see below).

Then it asks, all before any write (`--yes` answers; no terminal and no `--yes`
is exit 3):

- when `[model-server] token_file` in `config.toml` names the token file, the
  **repoint**: it shows the config path with the old and the new path (`<token
  dir>/host`) and writes only that one key, through the Mode tab's locked config
  save (a fresh read under the lock; it refuses if the key changed meanwhile).
  Declining is exit 1, because the host's own session would lose the demoted
  grants. It never edits `WT_MODEL_TOKEN_FILE`, `WT_MODEL_TOKEN`, pi's
  `models.json` or any other client file;
- the **client files and live sessions** that still hold `default` (listed, by
  place and count, or a live-session count that is unknown): they are cut off
  from the demoted grants; a no answer, or no terminal and no `--yes`, is exit 3.

`--dry-run` prints all of this and writes nothing. Otherwise it writes the
repoint, then the table, and asks the server with `default`'s value until it
reports the new grants (the server reads the directory about once a second; at
most 3 seconds). It ends with `undo with: wt-model token restore-default`.

`restore-default` removes the `[default]` table, so `default` has both grants
again, and polls until the server reports them. It needs no host token (a lost
or damaged `host` is recoverable) and does not move `token_file` back: if it
names the host token, that keeps working there. With no table it says so and
exits 0. A malformed `index.toml` is refused, exit 1, nothing written: edit or
delete the `[default]` table in `<token dir>/index.toml` by hand, then run
`wt-model token status`. When the server is not reachable, or is older and never
read the table, it exits 0 with a note (the table is gone either way).

| Code | Meaning |
|---|---|
| 0 | Done and the server reports the new grants; or `--dry-run`; or (`restore-default`) nothing to restore, the server not running or older, said |
| 1 | Refused, nothing written (a guard above, a declined repoint, both grants kept, a malformed index) |
| 2 | Written, but the server did not report the new grants in time (or the command was interrupted or the server went away): `wt-model token status` |
| 3 | Approval missing or declined (no terminal and no `--yes`, or the clients question answered no) |

### Runbook: host token and demoting `default` (#853)

Goal: the host's own commands and sessions use `host`, and `default` (copied to
clients over time) is no longer an admin, header-mode credential. Needs this
build installed and serving on the model host (`make install`, then
`wt-model restart`). The illustrative output below is an example, not live state.

1. `wt-model token add host`. It prints the name, the grants (`header_mode`
   and `admin`) and a fingerprint, and confirms the server accepts it.
2. `wt-model token status`. With `host` present it ends with `readers of
   default`, for example:

   ```text
   readers of default
     config        token_file under [model-server] in config.toml
     client-file   /Users/user_name/.pi/agent/models.json
     live-session  1 live session(s) registered under default
   ```

3. Move what holds `default` to `host` by hand: the `config` reader is offered
   a repoint by `demote-default` (step 4), but `WT_MODEL_TOKEN_FILE` (point it
   at `<token dir>/host`), a literal `WT_MODEL_TOKEN`, pi's `models.json` and any
   other client file are yours to change, and a running host session must be
   relaunched to pick up the new file. Re-run `token status` until nothing but
   the `config` reader is left.
4. `wt-model token demote-default --dry-run`: read the repoint it would make
   and the lists of client files and sessions. Then `wt-model token
   demote-default` (answer the questions, or `--yes`). Exit 0 means the server
   reports the new grants for `default`; 2 means it was written but not
   confirmed (`wt-model token status`).
5. Verify on the host, once after installing:
   - an admin call with `host` works (`wt-model stop <provider>` or `wt stop`),
     and a Claude subscription launch from the host works;
   - a request with the old `default` value to `POST /control/v1/jobs/x/cancel`
     is 403 `forbidden_scope`, and in the header mode (`x-wt-model-token`) is
     403 `subscription_token_scope` (read the value from the file in a shell
     variable; never paste or print it);
   - `wt-model token status` shows `the token file (demoted)`.
6. To undo: `wt-model token restore-default` (`--dry-run` first). To recover
   from a deleted `host` file with a demotion recorded: the same command, which
   needs no host token. `wt-model token rotate --name host` replaces `host`
   later; it prints the files holding the old value.

### `rotate --name`

```text
wt-model token rotate --name NAME [--dry-run] [--yes] [--scan-transcripts]
```

Replaces one **named** client token's value ([`add`](#add)) with a generated
one and keeps its grants. The server needs no restart: it reads its token
directory within a second. The file is replaced first and the index entry's
fingerprint after, so between the two renames the new value is valid with no
grants and the old one is already refused (never a grant held by a value the
file no longer has); running the command again completes an interrupted one,
but then the grants are not restored: the entry no longer matches the file, so
the new value starts with none, and the plan says so (`add` the token again to
grant them). A token with no index entry stays without one.

It prints the directory, the current fingerprint, the grants that will be
kept, how many live client sessions are registered under this name (the total, with
a note, from a server that does not report names; no relaunch is needed when it
is none, which does not cover a client that sends the token on `/v1` without
registering a session) and asks first (`--yes` answers; no terminal without it is
exit 3 with nothing changed; `--dry-run` prints the plan only). It writes the
new value, prints the new fingerprint and the **stale-copy report** (files that
still hold the old value, and the holders no scan can look at; its resend
reminder names `copy-to HOST --name NAME`), then asks the running server until
it accepts the new value and refuses the old one (every 250 ms, at most 3
seconds). The old value is not kept anywhere, so the report covers this run
only. Refused with nothing written: `default` (rotate it without `--name`), an
invalid name, a name with no token file (an index entry alone is a
half-finished revoke: run `revoke`), a malformed `index.toml` (repair it
first), `--no-restart` (nothing is restarted), a token file the server
would not read, and a local-only token whose value `default` or another name
also holds: replacing it would give that value cloud models again, so rotate
the other holder first (the refusal names the command), or lift the
restriction on purpose with `revoke`. A local-only token stays local-only. Exit codes: `0` rotated and confirmed, or no answer could be
had from a server (said); `1` refused or could not write; `2` replaced but the
server did not accept the new value, or still accepted the old one, at the
deadline (or the command was interrupted): `wt-model restart`, then `wt-model
token status`; `3` approval missing or declined. A request already streaming
when the value is replaced finishes; its next request is 401. Send the new
value with `copy-to HOST --name NAME`.

### `copy-to`

Send the server's token to `wt token import` on another machine, over ssh:

```text
wt-model token copy-to [--ssh-config FILE] [--url URL] [--remote-wt PATH] [--name NAME] [--dry-run] [--yes] HOST
```

`--name NAME` sends that **named** client token instead of the token file's:
the plan shows its name, fingerprint and file, and the value is read once, at
the plan, and that same value is sent. Without `--name`, while named tokens
exist, the plan warns what the token file's token holds (header-mode and admin; admin
and local models only when a `.local` file holds its value), and the question names the shared default (`--yes` answers
both; no terminal without it is exit 3): a peer should usually be sent its own
token. `default` is not a valid `--name` (omit the flag), `host` is refused
(exit 1: the host token never leaves this host; give the peer a named token of
its own), and an unknown name is exit 1 with nothing sent. The rerun command printed when the client has no
stored url carries the same `--name`.

The token goes to ssh's stdin only, after HOST has printed
`wt-token-import v1 ready`; it never appears in argv, the environment or the
terminal, and only its fingerprint is printed. Before starting ssh, copy-to
removes every inherited environment entry whose value contains the token (and,
when they differ from it, the token file's and the host token's values), so
`SendEnv` cannot forward one ahead of the handshake. HOST must be `[user@]host`
(letters, digits, `.`, `_`, `-`, or a bracketed IPv6 host), and already be in
`known_hosts`: an unknown host is accepted only when a terminal answers ssh's
own host-key prompt, and `--yes` never overrides that. So an agent with
`--yes` cannot send the token to a machine the user has never connected to.
The name looked up is the one ssh verifies the key under: the config's
`HostKeyAlias`, verbatim, when it sets one, else the host `ssh -G` resolves
(`[host]:port` off port 22).

The ssh options are fixed (`-T -o RequestTTY=no -o RemoteCommand=none -o
ClearAllForwardings=yes -o PermitLocalCommand=no`), and the one remote command
is `wt token import --handshake`, with a single-quoted `--url 'URL'` when given
(the quoting keeps an IPv6 literal's brackets from becoming a remote-shell
glob). `--remote-wt PATH` names the `wt` program on HOST's non-login `PATH`
when plain `wt` is not there. There is no free-form remote command. Remote output is relayed
cleaned, capped to a few lines, with any occurrence of the token replaced by
`[redacted]`.

`--ssh-config FILE` is for a host your default ssh config does not describe,
such as a VM with its own key, its own known-hosts file and an address that
changes: copy-to runs `ssh -F FILE` (so ssh reads FILE in place of
`~/.ssh/config`), both for the real run and for the plan's `ssh -G`, and HOST
must then be known in the files FILE's `UserKnownHostsFile` and
`GlobalKnownHostsFile` name (as `ssh -G` reports them; a missing one counts as
not known; a path that is not absolute, or one with a space, which `ssh -G`
cannot show whole, is refused) instead of `known_hosts`. Without the flag the
same lookup uses what the default config reports, so a `UserKnownHostsFile`
set in `~/.ssh/config` is the file searched. The unknown-host rule is the same: only a terminal answering
ssh's own prompt lets it through, never `--yes`.

FILE is trusted the way `~/.ssh/config` is, which is why it is checked: it
must exist and be a regular file (not a symlink or a directory) owned by you
that group and others cannot write, or copy-to refuses with exit 1 before ssh
starts. Only FILE itself is checked, not the directories above it; a FILE with an
`Include` line is refused, since the included files are not checked. The fixed options above come after `-F FILE` and win only for
their own keywords; FILE still decides everything else: the destination
(`HostName`, `User`, `Port`), `ProxyCommand`/`ProxyJump`, `Match exec`,
`KnownHostsCommand`, `StrictHostKeyChecking` and `HostKeyAlias`. With
`StrictHostKeyChecking no` (or `accept-new` for a new key) in FILE, ssh does
not verify the key the way the known-hosts check assumes, so that check
proves nothing; use `StrictHostKeyChecking yes` in a FILE you hand to
copy-to. The remote command is the same, and the token still travels on
ssh's stdin only, never in argv, the environment, FILE or the terminal. The
plan shows the file as `ssh config`, and the rerun copy-to suggests keeps it.

`--url` is optional: a client that already has a stored url keeps it; a
client with none and no `--url` fails before writing anything, and `copy-to`
names the exact rerun. Its scheme follows the runtime record's TLS state (or
the stopped server's `[gateway]` certificate): a TLS server gets `https://`,
plus advice to set the client's `ca_file` or `WT_MODEL_CA_FILE` unless its CA
is already trusted. A server that listens on loopback only draws a warning
before anything is sent (a remote client cannot reach it).

`--dry-run` prints the plan (the destination `ssh -G` resolves, the ssh
config when given, the remote command, the fingerprint and the url) and
starts no ssh. Without `--yes` it
asks before sending; with no terminal that is exit 3.

```bash
wt-model token copy-to --dry-run client.example
wt-model token copy-to --yes --url http://this-host:8787 client.example
# a VM reached through its own ssh config (Host alias vm, its key and known-hosts file):
wt-model token copy-to --ssh-config ./vm.ssh_config --url http://host.vm:8787 vm
```

Exit codes:

| Exit | Meaning |
|---|---|
| 0 | Sent and imported (or `--dry-run`) |
| 1 | Could not start: a bad host, url, `--remote-wt` or `--ssh-config`; an unknown host with no terminal; no ssh; no usable token file. Nothing was sent |
| 2 | The handshake never came, or the remote import failed; the remote's cleaned output is relayed |
| 3 | Approval missing (no terminal and no `--yes`) or declined |

## What stays a hand edit of `registry.toml`

- A `[[providers]]` row wt has no default for (a cloud provider other than
  openrouter, a gateway of your own).
- A model served from a directory of your own, `[models.fetch] local_path =
  "…"` (for example a quantization you made with mlx-lm). wt keeps the key, shows the path, and
  takes the model's presence from a stat of it.
- `[[families]]` display names. wt reads only each model's `family`.
- The two sides of an mlx_lm_server pairing that is already registered: no
  command changes a row's `[models.fetch]` or `[models.draft]`. (`wt-model model
  add mlx_lm_server … --draft …` writes them once; to change a side, remove
  the pairing and add it again, or edit the two tables.)
- Two `[[models]]` rows with one id. Every launch refuses such a registry
  (`duplicate model id`), and `wt-model model edit`, `wt-model model rm` and the Models
  tab refuse the id rather than pick a row; `wt-model model list` and the tab still
  show both rows, each with its provider's status.
- A `fetch` or `draft` that is not a table (or whose `repo` or `local_path`
  is not a string). wt lists the row, and refuses to write it — `wt-model model
  edit` and the form say `fetch must be a table` — until the value is fixed.

Run `wt-model litellm sync` after a hand edit: no tool saw it.

## The Models tab (`wt-model model`)

`wt-model model` opens it on the host that holds the registry, the first of
the screen's tabs (Models, Aliases, Setup); it needs a terminal (without one it exits 1 and names `wt-model model
list`, `add`, `edit` and `rm`). Bare `model` under wt only points here.

The same rows as `wt-model model list`, as a table: FAMILY, MODEL, CTX, LOC,
STATUS, RUNNING, SIZE. CTX (the picker's name for it) is the window a session gets, abbreviated:
`262k` for a stated `context_window`, `262k*` for the default 262144 that a
model with none stated reads, and `-` for a native model, whose window is its
agent's own (whatever the registry holds for it: a launch never applies one). On a narrow terminal it gives up SIZE, then LOC, then FAMILY —
never MODEL, CTX, STATUS or RUNNING. When an id is still too long for the MODEL
column it loses its middle to an ellipsis
(`omlx/Qwen3.8-35B-A3B-Instruct-abliterat…-dynamic-quant-6bit`): the start
says which provider, the end which variant.

Under the table is the selected row's detail: its id, whole, then its status,
`running` / `loading` / `running?`, and its tags (for a pairing, its target
and draft); and the path of its weights on a line of its own, written from
`~`. A short terminal drops the path before it drops table rows, and a
pairing's target and draft before its key hints and the id.

A row whose `fetch` or `draft` is malformed in `registry.toml` has one more
line under its id, in the words `wt-model model list` prints on stderr: `fetch is
not a table; read as absent`. wt reads such a value as absent, which is why
the row has no path, or reads `missing` when its weights are there. A
`cost.time_prices` row that breaks a rule is on that line too
(`cost.time_prices[0]: windows[0]: start must be HH:MM, got 9:00; read as
absent`): the model picker does not apply it.

| Key | Does |
|---|---|
| `↑`/`↓`, `j`/`k` | move |
| `enter` | edit the selected registry model; on a `new` row, register it (the form, below) |
| `n` | add a model (the form, below) |
| `d` | remove the selected registry model, after a `y/N` prompt that shows where its weights are (on a terminal too short for a long id and path the prompt drops its blank lines, then its closing sentence, before any of the path); the path is repeated in the status afterwards |
| `r` | probe the providers again; the status says `probing providers...` until they answer — also after a save or a removal, which probe again — and `n`, `enter`, `r` and `d` wait for it |
| `/` | filter by id or family: type, `Enter` to keep the filter, `Esc` to clear it |
| `Tab` | the next tab: Aliases, then Setup, then back to Models |
| `q`, `Ctrl+C` | quit — but on the remove prompt `q` cancels it, as `Esc` and `n` do (`Ctrl+C` also quits while a filter is being typed, where `q` is text) |

`Esc` does not quit, and `Ctrl+S` does nothing here: there is nothing to save.
The providers are probed when the tab is first shown; `q` works while that
first probe is still out.

### The form

`n`, and `enter`, open a form with the fields `wt-model model add` and `wt-model model
edit` take: Provider, Model name, Family, Tags, Location, Context, the three
per-token prices, and the subscription price and period.

Context is the model's own `context_window` in tokens, the same key as
`--context-window`. It is empty when the model states none (the list shows the
default as `262k*`, and the empty field's hint says `tokens (default 262k)`).
A whole number from 1 sets it; `0`, or emptying a field that had a value,
removes the key; an untouched field is never rewritten. Anything else (`262k`,
`262,144`, a fraction, a negative number, above 1048576, one Mi tokens) is refused on the
form with `context window must be a whole number of tokens from 1; 0 clears
it` (`context window must be at most 1048576 tokens` for a number that is too
large) and the cursor on the field. An unfocused empty field reads
`(default 262k)`. The command's own limit stays 2147483647. Emptying a claude-subscription model's Context is refused (`a claude-subscription
model needs a context window`): that model keeps one. A native model's Context reads `(its agent's
own)` and the cursor skips it; in the add form that follows the Provider
choice, and a window typed before switching to a native provider is not written.

An edit whose Context makes an alias's window smaller (the rule of
[`model edit --context-window`](#wt-model-model-edit-id-flags)) asks before it
writes, as the Aliases tab's form does for an alias's window: `Ctrl+S` reads
the registry file as it is then (not the tab's last read of it) and shows one
sentence per alias, with the client sessions using it when the model server
answers, and `Save it anyway? [y/N]`. Only `y` writes; any other key goes back
to the form with nothing written. The write checks again under the registry
lock and a shrink other than the one shown is refused on the form with the
command's `... the window changed since the check; nothing was changed, rerun`;
the tab then reads the registry again, and the rerun is `Ctrl+S` from the same
form, which asks with the windows as they are now.

| Key | Does |
|---|---|
| `Tab`, `↓`, `Enter` | next field |
| `Shift+Tab`, `↑` | previous field |
| `←` / `→` | change Provider, Location or Subscription period |
| `→` at the end of Family | replace what was typed with the family the registry already has (`Ctrl+N` / `Ctrl+P`: the next and the previous one that matches); with no family matching, nothing changes |
| `Ctrl+S` | save |
| `Esc` | cancel |

Provider offers every provider in the registry and the ones wt adds a row
for by itself (ollama, omlx, mtplx, openrouter), but not mlx_lm_server: its
model is a target+draft pairing, which takes two artifacts and is added on
the command line (`wt-model model add mlx_lm_server <target> --draft <draft>`,
above). While the add form's cursor is on Provider, a dim line above the key
hints names that command (a shorter spelling at 40 columns; on a terminal too
short to spare the row it is left out). `enter` on a pairing row opens the form like any other, to edit its
family, tags, location and prices; its target and draft are not fields, and a
save leaves `[models.fetch]` and `[models.draft]` as they are. When editing, and when registering a `new` row, the provider
and the model name are fixed, and the title names the id. An edit writes only
the fields you changed; saving an untouched form writes nothing and says `no
change`. Adding an ollama model runs the `ollama show` lookup `wt-model model add`
runs, after the values have been checked; if it fails the model is added
without its capabilities and the status says so.

A value that cannot be used keeps the form open, with the reason above the
key hints and the cursor on that field. Two refusals are about the registry
row, not about a field, and move nothing; nothing is written and no sync is
owed:

- an id that more than one row carries — the message `wt-model model edit` gives
  (`model "<id>" is in the registry twice (providers A, B); wt cannot tell
  which one you mean — fix the entry in <registry path>`). The form opens on
  the row under the cursor, but wt will not choose a row to write;
- a row whose `fetch` or `draft` is malformed — `invalid registry entry:
  model "<id>": fetch must be a table (fix the entry in <registry path>)`.
  wt reads the value as absent but does not write the row back around it.
  The form adds `(fix the entry in <registry path>)` only for such a row,
  where no field can repair what is wrong. (A malformed `context_window` is
  not one: the Context field repairs it, and a refusal about it puts the cursor
  on Context with `set Context, or enter 0 to remove it`.) A row with a `cost.time_prices`
  row that breaks a rule is refused the same way (`… cost: time_prices[0]:
  windows[0]: start must be HH:MM, got 9:00`), with the same hint.

Both are repaired in `registry.toml`; `r` on the table reads it again. A
hand-written row the registry writer refuses for a key the form has a field
for — a row with no `family` — is shown the writer's message as it is
(`invalid registry entry: model "<id>": family is required`), with no file to
fix: filling the field in the same form and saving repairs it.

On a terminal too short for every field the fields scroll, and `↑ N more` /
`↓ N more` count the ones off the screen. The title wraps; a fixed value too
long for its row loses its middle to an ellipsis, and a field that is not
being edited shows the start of its value. A refusal too long to leave the
fields three rows — the field being edited and the two markers — (a
duplicated 72-column id, at 40 columns and 12 lines) is shown whole without
them, and the next key brings the form back and does nothing else.

A saved form and a removal are each written to `registry.toml` at once. The LiteLLM routes are not
synced per change: the status says `LiteLLM routes pending (sync on quit)`,
and that one sync runs when `wt-model model` closes, only if the registry changed. A
quit typed while a change is still being written waits for it, on this tab
(the form's title says `saving, then quitting...`). A
removal the registry refuses is reported and the table is read again: nothing
is written and no sync is owed. An id that more than one row carries is
refused that way, with the message `wt-model model rm` gives (`model "<id>" is in
the registry twice (providers A, B); wt cannot tell which one you mean — fix
the entry in <registry path>`); both rows are listed, and the cursor stays on
the one it was on. If wt is
killed before the sync, the next `wt start`, `wt stop` or launch through
LiteLLM repairs the routes, and `wt-model litellm sync` does it at once. A sync that
leaves `config.yaml` unchanged does not restart the proxy.

What the last action said stays above the table until the next key. On a
terminal too short for both (a refusal that ends with a long path, at 12
lines) it is shown whole without the table, and the next key brings the table
back. A registry that does not load is reported the same way, with the repair
that fits the error (`fix that file by hand`), and stays until `r` reads it
again.

## The Aliases tab (`wt-model model`)

`Tab` from the Models tab opens it (its data is read on the first visit, off
the screen's loop, so a slow proxy does not freeze it). It does what
`wt-model alias list|set|rm` do, with the same checks and the same words: the
parser, the checks and the shrink rule are the command's own functions
(`modeladmin.ParseAliasTargets`, `CheckAlias`, `AliasWindowChange`), so the
two cannot disagree. It is a tab of its own, not a mode of the Models table.
Beyond them it reviews one alias's targets and edits them one at a time or
syncs them from another alias (below). It writes `registry.toml` only; the one
route sync is what runs when the screen closes, as for the Models tab, and the
tab shows `LiteLLM routes pending (sync on quit)` once it has written.

The table: ALIAS, CTX
(the window the alias declares, abbreviated like the Models tab's: its own `context_window`, else the smallest over its targets, a target with none stated counting at 262144 and marked `*` (`262k*`); `-` only when none can be worked out, such as a target the registry cannot use), TARGETS (`1:model,2:model`, lowest order tried first; CTX comes first so it shows before a long targets text), ROUTED (`yes`
when LiteLLM's database has a row for it, `no`, `?` when the database was not
read; a footer line says why: the proxy pair could not be loaded (an
unparseable wt-model home `config.toml`, a dangling link, a key file others
can read or one that cannot be read), with the load's error and its fix; the pair is
incomplete, a url or a key missing, or no pair is set, each naming
`wt-model litellm set`; or the read failed, with its error) and SESSIONS (client sessions of the running
model server using it; `-` with no server, `?` when a running server's
sessions could not be read). A narrow terminal first cuts TARGETS, down to 12
columns, losing the end of long rows to an ellipsis, and only then gives up
SESSIONS, then ROUTED, never ALIAS, CTX or TARGETS; TARGETS takes back
whatever room the columns kept leave. A table longer than the terminal is
paged (`←`/`→`), and the line under it says which page shows (`page 1 of 2`);
the targets screen's table does the same. Under the table is the selected alias's detail: its
id, a redirect (`redirects to alias/new`), its targets whole, and, for an alias
the registry cannot use, `unusable:` with the reason (`config.AliasFault`'s
text).

| Key | Does |
|---|---|
| `↑`/`↓`, `j`/`k` | move |
| `n` | add an alias (the form) |
| `enter` | edit the selected alias's targets; a redirect says it is one and opens nothing |
| `t` | review the selected alias's targets, one row each (the targets screen below); a redirect, a malformed alias and an alias with no targets are refused with a status line |
| `s` | sync the selected alias from another alias (the sync screens below); refused for the same aliases as `t`, and when no other alias can be a source |
| `d` | remove the selected alias after `Remove alias/x from the registry? Its LiteLLM routes go with it. [y/N]` |
| `r` | read everything again |
| `Tab` | the next tab: Setup |
| `q`, `Ctrl+C` | quit; held until a write in flight has reported, so the route sync is not skipped |

**The form** has an Alias field (an add only; `alias/` is supplied when left
out), a Targets field, written as `wt-model alias set --target` reads
it: `model[:order], model[:order]`, a model id that itself ends in `:<digits>`
read whole, and a Window field, the alias's own `context_window` in tokens
(the same override as `wt-model alias set <alias> --context-window`). `Ctrl+S` saves; `Enter` on Targets or
Window does too; `Tab` and `Shift+Tab`
move; `Esc` cancels. The Window field is pre-filled with the override the alias
holds (empty when it has none, with the hint `derived 131k from <target> (tokens to override)`
naming the window its targets give it and the target that sets it, `262k*`
when that is the default). A
whole number from 1 sets it; `0` clears it;
an empty field keeps the key as it is, except that a pre-filled field you empty
clears it (the hint under the fields says which applies). Anything else (a
word, a negative number, above 2147483647) is refused on the form in the
command's words, `context window must be a whole number of tokens from 1; 0
clears it`, with nothing written. A value above what the targets can hold
(their smallest window) is saved and the status line adds the command's note,
`alias/x: 500,000 is above target m at 131,072; a session may compact too late
on it` (also shown on the shrink question below); a value below it is saved
without a word. Any malformed alias (a hand-written `context_window` among its faults) is
never `no change`: a save is refused with the registry writer's reason, which
here says to set the window field (0 removes the key), and naming a window
repairs it. The targets are free text checked by the real rules, not
a picker: an unknown model, an alias or a native model as a target, two local
targets, an order below 1 and a target given twice are each refused on the
form, with nothing written. A save that changes nothing says `no change`. A
save that makes the alias's window smaller
asks first, in the command's sentence: `alias/x's context window would go from
X to Y tokens; N client session(s) use it and keep the window they launched
with. Set it anyway? [y/N]` (X and Y with their digits grouped, `262,144`, as
in the override note; a window resting on the default carries a `*`, as in
the dry run and the CTX column). Only `y` writes; any other key goes back to the
form. The write checks the request again under the registry lock, so a model
another program removed since the tab read the registry is refused on the form.

**The targets screen** (`t`) lists the alias's targets lowest order first, and
every edit it makes is the same registry write as the form's, so the same checks
and the same shrink question apply. Columns: ORD, MODEL, TIER (the scorer's own
display for the model, `-` when the model is unscored or the scores are
unavailable), CONF (its confidence), IN/OUT (the model's flat input and output
price per million tokens; `sub N` for a subscription model's price; a `*` after
them when a time-priced row also applies at some hours), PRICED (how long ago
`pricing_updated_at` was stamped, in whole days, or hours under a day; `-` with
no stamp) and WINDOW (the model's window abbreviated as the list's CTX column
and the Models tab draw it, `262k` or `1M`, `*` when it is the default, `-` when
unknown; a `!` after it when it is below the alias's window). A target the
registry has no model for shows `-` in TIER, CONF, PRICED and WINDOW and `-/-`
in IN/OUT. The detail under the
table starts with the alias itself: its id and its window as the exact number
of tokens with where it comes from (`alias/x · window 262144 (set)`; the
source is `set`, `derived` or `default`, and the line says `window unknown`
when it has none). Then it carries the selected target's whole id,
tier label and confidence, its
window as the exact number of tokens and whether it is below the alias's, its prices (input, cache when
stated, output, and whether a time-priced row applies), its pricing stamp with
the date, and one `scores:` line when scores or the identity catalog are
unavailable; for a target the registry has no model for, the line `names no
registry model` stands in for the window, price and stamp. A narrow terminal
first cuts MODEL, down to 12 columns, and only then gives up PRICED, then CONF,
then IN/OUT, then WINDOW; ORD, MODEL and TIER are kept, and MODEL takes back
whatever room the columns kept leave. MODEL is cut in the middle, as on the
Models tab: the cell keeps the start of the id and its end, where two variants
of one model differ (`-4bit`, `-6bit`), and the detail shows the id whole. A short terminal
gives up the blank lines, then the detail's parts (the alias line first, the
selected target's id last), then the key hints; once the alias line is gone the
key hints start with the alias id (`alias/x · a · x · m · r · esc · q` at 40
columns, a long id cut in the middle), so the screen still names the alias.

| Key | Does |
|---|---|
| `↑`/`↓`, `j`/`k` | move |
| `a` | add a target: a prompt for `model[:order]`; with no order it joins the highest order the alias holds |
| `x` | remove the selected target, with no prompt |
| `m` | move the selected target: a prompt for its new order, a whole number from 1; a gap between orders and joining an existing group are both allowed |
| `r` | read everything again |
| `esc` | back to the list |
| `Tab` | the next tab |
| `q`, `Ctrl+C` | quit; held until a write in flight has reported |

The prompt takes `Enter` to save and `Esc` to cancel; a refusal is shown under
the input and the prompt stays open. `Enter` waits while a read is out (a
refused write reads again), saying `reading aliases...` above the prompt (the
tab's status line, drawn on the prompt too), and the prompt closes when that
read finds the alias gone: the list's status then shows the refusal, followed
by `alias/x was removed`. After a write the targets screen stays
open with the cursor on the same target (or the one that followed a removed
one). While a write is out only `q` and `Ctrl+C` act.

**A per-target edit is applied to the list the writer holds under the
registry lock**, not to the list the tab read: an add, a removal or a move
re-runs on what is stored at that moment, so a stale read cannot revert a
change another program made to the alias's other targets (`modeladmin.AddTarget`,
`RemoveTarget`, `MoveTarget`, as `AliasRequest.Edit`). The shrink guard
(`modeladmin.ShrinkGuard`) runs in the same lock on the same resolved list. An
add that makes the alias's window smaller asks the window question above; a
removal or a move never shrinks it, and so never asks. Refused with nothing
written: an add of a model the alias already holds, of a model that is not in
the registry, of an alias or a native model, or of a local target of an
Exclusive-tenancy family (one model at a time, such as mtplx) when the alias
already holds a local target of that family (`config.AliasFault`; several
local targets are fine otherwise, and so are several of a Pool or Shared
provider such as oMLX or Ollama); a
removal or a move of a target the alias no longer holds; a move to an order
below 1; and removing the last target (`alias "alias/x": targets must hold at
least one target`, from the writer's own check; remove the alias with `d`
instead).
An edit that leaves the list as it is says `no change: alias/x`.

**The sync screens** (`s`) give one alias the targets of another. The first
screen picks the source from every other alias that is not a redirect, not
malformed and has at least one target, in registry order; the cursor starts on
the suggested one when there is one (an alias whose id names a fable or opus
slot suggests `alias/open-pro`, a sonnet or haiku slot `alias/open-flash`) and
the line says so. Keys: `↑`/`↓` (or `j`/`k`) move, `Enter` plans the sync from
the alias under the cursor, `Esc` goes back to the list, `q` and `Ctrl+C` quit.
The second screen is the plan as a diff and one question, `Apply? [y/N]`. An
example, with placeholder model ids:

```
= 1:model-a (kept)
= 2:model-b
~ 3:model-c (was 2)
+ 4:model-d
- 2:model-e
```

`=` is a target of the kept group (marked `(kept)`) or one that stays at its
order, `~` one that moves to another order (followed by `(was M)`, its old
order), `+` one that is added and `-` one that is removed, each as
`order:model`; notes follow in dim text, above the question: the plan's own
and, when the alias's own window is above what a target after the sync can
hold, the override note the form and `a` show before `y` (`alias/x: 200,000 is
above target m at 131,072; a session may compact too late on it`). `y` writes; every other key, `q` included, goes back to the
pick screen, and `Ctrl+C` quits. A terminal too short for the whole diff gives
up the blank lines, then only the `=` lines (and then the title): each run of
adjacent lines given up becomes one line, where the run was, that counts the
diff's lines in it (not the rows they wrapped to): `… 3 unchanged lines not
shown …`, or `… title + 3 unchanged lines not shown …` when the run starts at
the title. The `+`, `-` and `~` lines, the notes (the override note among
them), the shrink sentence and the question are never cut. When even those do
not fit, the question is replaced by `This diff does not fit this window:
enlarge it to review and approve (needs N rows).` after the title, and a
shorter terminal gets `Enlarge to review (needs N rows).` after the title, then
either sentence alone (never part of the title or of a sentence); the hint line
says `any key but y back · ctrl+c quit` (narrower: `any key but y back`), and
`y` writes nothing until the window is large enough (the screen asks again as
soon as it is); any other key still goes back. A sync that would leave the alias as it is
says `no change: alias/x already matches alias/y` and goes back to the list.

The rule of a sync (`modeladmin.SyncFrom`):

- It keeps the destination's lowest-order group whole, with its orders.
- It skips every source target that is already in that group.
- It appends the source's remaining targets after the kept group, shifted to
  start at the kept group's order plus 1, with the source's groups compressed
  to consecutive orders (a gap in the source does not survive, and a source
  group skipped in full leaves no gap). The destination's other targets are
  dropped.
- It keeps the alias's own `context_window` (it is never sent), so the window
  changes only through the targets; a sync that makes the alias's window
  smaller shows the shrink question's sentence on the diff screen, and `y`
  approves it. A kept window above a target's after the sync draws the
  override note on the diff, before `y` (worked out over the list the sync
  writes).
- It notes `nothing is kept from a Claude subscription model` when the kept
  group holds no Claude subscription model.
- At write time the same edit runs again under the registry lock over the
  source as it is then; when the alias's own list is not the one the diff was
  made from (`AliasRequest.ApprovedFrom`: a target another program added to
  the tail a sync drops would otherwise be removed with no `-` line ever
  shown), or the list the edit produces differs from the approved diff
  (`AliasRequest.Approved`), the write is refused with `alias <id> changed
  since the diff was made; nothing was changed`, the tab goes back to the list
  with that in its status and reads again, and you plan it again from what is
  stored. A stale read can therefore not revert another program's change by a
  sync either.

A source that is missing, a redirect, malformed or without targets, a sync of
an alias from itself and a destination with no target to keep are refused in the
same way, with the refusal in the status. A recipe in keys: open the Aliases
tab, move to a `claude-*` alias, press `t` to review its targets, `Esc`, press
`s`, pick the source, read the diff, then `y`.

The same operations have CLI verbs ([`wt-model alias`](#wt-model-alias)):
`alias show` is the review, `alias target add|rm|mv` the per-target edits and
`alias set --from` a clone of another alias's list; the tab's sync keeps the
alias's lowest group, which `set --from --keep-first` states explicitly.

**Remove guard.** `d` refuses, with no prompt, while a client session of the
running server uses the alias (`not removed: alias/x is used by N client
session(s); `wt-model alias rm --force-in-use` overrides`), and while the
running server's sessions cannot be read. There is no force override in the
tab; with no server running nothing is in use. `wt-model model rm` and the
Models tab's `d` still refuse a model an alias targets, unchanged.
