# `wt-model cloud-sync`

Brings `registry.toml` up to date with what two public services publish:
OpenRouter's per-token prices, and ollama's cloud catalog. Nothing runs it
for you: wt never fetches prices on a launch, it only reminds you (see
[The stale-pricing notice](#the-stale-pricing-notice)).

```bash
wt-model cloud-sync --dry-run                              # print both plans, change nothing
wt-model cloud-sync                                        # print both plans, ask once, apply
wt-model cloud-sync --yes --approve-removals <digest>      # apply without a terminal
wt-model cloud-sync --only openrouter                      # one flow
```

`cloud-sync` run under `wt` (its home before phase 4 stage 2) prints
`wt: cloud-sync moved to wt-model — run 'wt-model cloud-sync'; nothing was changed`
and exits 1; it changes nothing and never exits 2 to 5. Run it where
`wt-model serve` runs: it writes that machine's `registry.toml`, ollama and
LiteLLM routes.

An agent running the sync for you follows the `wt-cloud-sync` skill
(`wt/.claude/skills/wt-cloud-sync/SKILL.md`), which is this page as a
procedure.

## The two flows

Both run unless `--only` names one. They are independent: a flow that fails
or is refused does not stop the other. Every output line says which flow it
is about (`openrouter:`, `ollama:`); the route sync's lines are `routes:`.

A sync never sets a context window. A row a sync adds (a new model, or one
listed again after it was removed) has no stated window until you set one with
`wt-model model edit <id> --context-window N` (it reads the default, 262144, meanwhile), and a row that was removed
loses a hand-set window (it is re-added without one). A retag of an existing
row keeps its window.

### openrouter

Fetches `https://openrouter.ai/api/v1/models` and re-prices the registry's
OpenRouter-priced models: the models whose `provider_id` is `openrouter`,
and no other ([guide 02](../../docs/guides/02-providers-and-models.md)). A
model is matched on its `model_name`. A model of any other provider is never
fetched for, changed or warned about, whatever its name is.

- Input and output prices always take OpenRouter's value. The cache price is
  replaced only when OpenRouter reports one. A subscription price is never
  touched, and neither is a `time_prices` row, except the rows labelled
  `openrouter` on these models, which are this flow's own.
- **A model OpenRouter prices by time of day is stored as its whole
  schedule**, the same way whatever hour the sync runs in: its dearest
  level as the model's price, each other level as a `time_prices` row
  labelled `openrouter`. See [A model OpenRouter prices by time of
  day](#a-model-openrouter-prices-by-time-of-day).
- **A price that depends on the size of the prompt** (an entry of
  `pricing.overrides` with `min_prompt_tokens` and no time key) is not a
  schedule. It is ignored without a word: the model's listed price is
  stored, and the price for larger prompts is not stored anywhere.
- Every matched model is stamped (`pricing_updated_at`), whether or not its
  price moved.
- **A model OpenRouter no longer lists is removed from the registry**, after
  approval ([Removals need approval](#removals-need-approval)); its route
  follows through the route sync. Only absence from the list removes: a
  model OpenRouter lists but cannot price (below) still exists. A list with
  fewer than 20 models is read as an outage, not as "every model is gone":
  no removal is planned, the old `warning: No OpenRouter match for …` stays,
  and the run says `openrouter: OpenRouter's list has N models (fewer than
  20), so no removals are planned`. A model added by hand is
  [kept](#models-you-add-by-hand) instead.
- **A `:variant` of a listed model is kept, not removed.** A registry
  `model_name` such as `vendor/model:nitro` that the list does not carry as
  an id, while `vendor/model` is listed, is still served, so it never shows
  under `Registry removals`. The dry run says what happens to its price in a
  `warning: No OpenRouter match for <id> (<name>); its base model is listed,
  so it is …` line:
  - `kept and priced from <base>`: an ordinary suffix (`:thinking`, …) takes
    the base model's price. The line appears only when that price moved; a
    row already at the base's price is refreshed silently, so a steady-state
    sync does not repeat it. `:online` also bills a per-request web-search fee
    the base price does not include, so its stored price may understate the
    cost, and the warning says so on every sync.
  - `kept at its current price: :<suffix> bills at its own rate`: `:free`,
    `:nitro` and `:floor` are priced as the provider they route to, not as the
    base, so the row keeps the price it has (a `:free` row never turns into a
    charge). A row with no stored price says `left unpriced: … set a price by
    hand` instead, since there is no current price to keep.
  - `kept at its current price: <base> has no usable price`: the base is
    listed but its price cannot be used (if the registry also holds the base
    model, a `warning` for its own row says why; otherwise the line above is
    all the run says).

  A suffix OpenRouter has dropped, while its base is still listed, is **not**
  detected: wt cannot tell it from a routing suffix it never lists, and the
  row stays at its price. Remove such a row with `wt-model model rm`.
- **An alias or a redirect id has no `:`** to tell it from a model that is
  gone, so it is planned as a removal like one. The plan text says so under
  `Registry removals` (a `Note:` line, outside what the digest covers), and
  the approval is the check: look at each id before approving it, and protect
  one OpenRouter still serves under another name with `wt-model model edit <id>
  --source manual`.
- A model OpenRouter lists with no price (`warning: No pricing data for …`), or lists with a
  price that is negative or not a number (`warning: Could not use
  OpenRouter's pricing for …`; OpenRouter gives `-1` for a price that
  varies) is left exactly as it is, and is not stamped. So is a model whose
  time-of-day pricing wt cannot read with certainty (`warning: Could not
  use OpenRouter's time-of-day pricing for <id>: <reason>`; the reasons are
  listed [below](#a-schedule-wt-cannot-read)).
- When there are OpenRouter-priced models and not one could be matched, the
  run says so: `openrouter: no model could be refreshed, so nothing is stamped
  and wt's stale-pricing notice is not cleared; the warnings above say why
  for each model`.
- **The provider key `openrouter_priced` is no longer read.** It used to put
  another provider's models into this flow (`true`) or take a provider's
  models out (`false`). A registry that still has it loads as before, the
  key decides nothing, nothing warns about it, and wt leaves it in the file
  when it writes; delete it by hand when you like.
- **A model under any other cloud provider is no longer refreshed**, whether
  or not that key was ever set. Until #322 a model of a cloud provider that
  is not an agent's native one (a gateway that serves OpenRouter ids, say)
  was refreshed from OpenRouter and counted for the stale-pricing notice.
  It now keeps the price it has, and the notice does not watch it. To have
  it refreshed, register it under the `openrouter` provider
  (`provider_id = "openrouter"`); it is then also reached through
  OpenRouter. To keep it where it is, set its price yourself:
  `wt-model model edit <id> --input-price … --output-price …`
  ([wt-model.md](wt-model.md)).

#### A model OpenRouter prices by time of day

OpenRouter prices a few of its models by the hour and the weekday, in UTC.
For such a model the price at the top of its entry in OpenRouter's list is
the one in force at the moment the list is fetched, so it differs from one
fetch to the next. wt does not read it. Until #322 it did: the stored price
was that of whichever window the sync ran in, and it flipped between syncs,
each flip reported as a price update and written to LiteLLM's routes.

- **What is read.** The model's time-of-day entries: the entries of
  `pricing.overrides` that have `utc_start`, `utc_end` or `utc_days`. They
  give the price of every window of the week in every response.
  `utc_start` and `utc_end` are clock numbers in UTC (`1630` is 16:30); a
  window holds its start and not its end, and runs past midnight when its
  end is not after its start; `utc_days` names the UTC weekdays it applies
  on, every day when absent; where two entries overlap, the later one in
  the list wins. Nothing in the flow reads a clock, so for one registry and
  one published schedule the plan is the same text whenever the sync runs.
- **What is stored.** The **dearest level** of the schedule, the one with
  the highest output price (then input, then cached input), is the model's
  own price. **Each other level is one `[[models.cost.time_prices]]` row
  labelled `openrouter`**: `timezone = "UTC"`, its three prices, and the
  windows it applies in. For a schedule that is cheaper from 20:00 to 08:00
  UTC on weekdays and all weekend (illustrative; a made-up model):

  ```toml
  [[models]]
  id = "openrouter/acme--alpha-1"
  family = "alpha"
  provider_id = "openrouter"
  model_name = "acme/alpha-1"
  location = "cloud"

  [models.cost]
  input_price_per_million = 1.0
  cache_price_per_million = 0.1
  output_price_per_million = 4.0

  [[models.cost.time_prices]]
  label = "openrouter"
  timezone = "UTC"
  input_price_per_million = 0.5
  cache_price_per_million = 0.05
  output_price_per_million = 2.0
  windows = [
      { days = ["mon", "tue", "wed", "thu", "fri"], start = "00:00", end = "08:00" },
      { days = ["mon", "tue", "wed", "thu", "fri"], start = "20:00", end = "24:00" },
      { days = ["sat", "sun"], start = "00:00", end = "24:00" },
  ]
  ```

  (wt writes each window as its own `[[models.cost.time_prices.windows]]`
  table with one day to a line; the inline form above is the same data. A
  price wt converts from OpenRouter's per-token figure can carry a long
  tail of digits (`0.09999999999999999` for 0.1); the plan line prints it
  rounded to six significant digits.)
  The sync writes each day's hours under that day: a level that runs past
  midnight is two windows, one to `24:00` and one from `00:00`, as the
  20:00 to 08:00 level is here. A row you write by hand may use one window
  that runs past midnight; the sync's own never do. With more than two
  levels there is one row per level, dearest first.
- **The plan line shows the schedule**: the price, then each `openrouter`
  row with its prices and windows. Three shapes (illustrative):

  ```text
  openrouter:   openrouter/acme--alpha-1: 0.5/0.05/2 -> 1/0.1/4 (openrouter 0.5/0.05/2 mon-fri 00:00-08:00 20:00-24:00, sat-sun 00:00-24:00)
  openrouter:   openrouter/acme--alpha-1: 1/0.1/4 -> 1/0.1/4 (openrouter 0.5/0.05/2 mon-fri 00:00-08:00 20:00-24:00, sat-sun 00:00-24:00)
  openrouter:   openrouter/acme--alpha-1: 1/0.1/4 (openrouter 0.5/0.05/2 mon-fri 00:00-08:00 20:00-24:00, sat-sun 00:00-24:00) -> 1.2/0.1/4.8
  ```

  The first is a model an earlier sync stored at the price of the window
  it ran in: when the price on the left is one of the levels in the
  brackets, OpenRouter did not re-price the model. The second is one that
  sync happened to store at its dearest level: the price does not move and
  only the row is new. The third is a model that no longer has a schedule:
  its rows go.
- **The first sync after this change lists one update for each
  time-priced model**, in one of the first two shapes, and counts it in `N
  price(s) changed`. Because a price update was written, the routes are
  synced; where only rows were added (the second shape) that sync finds
  `config.yaml` as it should be, leaves it byte for byte, and does not
  restart the proxy. After that, a sync run in another window lists the
  model under `Unchanged prices`, stamps it, and syncs no route.
- **The `openrouter` rows are the sync's**, on models of the `openrouter`
  provider. When they already hold the published schedule they are left
  exactly where they stand in the file. When the schedule changed they are
  replaced, together, where the first of them stood; a model that had none
  gets them after its other rows; a model that no longer has a schedule
  loses them. Rows are tried in file order
  ([The price the picker shows](#the-price-the-picker-shows)), so a row of
  yours that stands before them wins at an instant both hold. **A row you
  label `openrouter` yourself on such a model is replaced or removed like
  any other**, whatever it holds, and the plan line shows it as it was
  found: `timezone="<zone>"` when its zone is not UTC, `+keys` when the row
  or one of its windows has a key the sync does not write, `?` for windows
  it cannot print. Give your own rows another label. A row with any other
  label is kept as it is, and so is a row labelled `openrouter` on a model
  of another provider. (The ollama flow's `off-peak` rows are on ollama
  cloud entries, which this flow never touches: no model is in both flows.)
- **A wt built before this change** loads and writes a registry that holds
  these rows and keeps them as they are, but its own cloud-sync stores the
  price of the window it ran in as the model's price and leaves the rows.
  Until the next sync with this wt, the picker then shows that window's
  price at every hour. That sync puts the dearest level back: the line has
  the same brackets on both sides and a price on the left that is one of
  the bracketed levels (illustrative):

  ```text
  openrouter:   openrouter/acme--alpha-1: 0.5/0.05/2 (openrouter 0.5/0.05/2 mon-fri 00:00-08:00 20:00-24:00, sat-sun 00:00-24:00) -> 1/0.1/4 (openrouter 0.5/0.05/2 mon-fri 00:00-08:00 20:00-24:00, sat-sun 00:00-24:00)
  ```
- **What uses which price.** The model picker applies the rows: it shows,
  and sorts by, the level in force when it opens, marked `~` ([The price
  the picker shows](#the-price-the-picker-shows)). LiteLLM's route carries
  the model's own price, the dearest level, and, when the model has exactly
  one `openrouter` row, that row as `model_info.off_peak_pricing`, so the
  route bills the row's hours at its level ([What LiteLLM bills in the
  off-peak hours](#what-litellm-bills-in-the-off-peak-hours)). A model with
  several levels has more than LiteLLM's one off-peak tier can hold: the
  sync warns and the route bills the dearest level at every hour. LiteLLM
  logs OpenRouter's own cost figure for a request where it reads one and
  prices the request from the route where it does not; for those requests,
  in the hours another level applies and the route has no block, the spend
  `wt usage` shows is higher than what was charged. It is not lower as long as the dearest level is also
  the highest on input and cached input, which wt does not check. (Which
  requests are priced from the route depends on the API the agent speaks
  and on the LiteLLM version. With LiteLLM 1.103.1 it was the Responses
  API, which codex speaks, measured against a stand-in for OpenRouter and
  not the live service.)

#### A schedule wt cannot read

A model whose time-of-day entries cannot be read with certainty is left
exactly as it is, with the price and the rows it had, and is not stamped.
Its listed price would be that of the current window, so wt never falls
back to it. The run prints `warning: Could not use OpenRouter's time-of-day
pricing for <id>: <reason>`, with the same text in every window. The
reasons:

| `<reason>` | What OpenRouter's entry holds |
|---|---|
| `its windows do not cover the whole week` | some minute of the week has no price |
| `an entry has a key wt does not know ("<key>")` | a condition that is not a time and not a price |
| `an entry sets both a time window and min_prompt_tokens` | a price by time and by prompt size at once |
| `an entry has no prompt or no completion price` | a window that would take a price from the top of the entry |
| `its <prompt, completion or input_cache_read> price in one window is negative or not a number` | a window's price that is no price |
| `some of its windows have a cached-input price and some do not` | |
| `an entry has only one of utc_start and utc_end` | |
| `utc_start or utc_end is not an HHMM time` | |
| `utc_days is not a list of weekday names` | |
| `its overrides are not a list` | `pricing.overrides` is some other value, so wt cannot say the model has no schedule |
| `an overrides entry is not an object` | the same, for one entry of the list |

The last two refuse a model whether or not it is priced by time of day. The
warning comes back on every run until OpenRouter's list or wt's parser
(`wt/internal/cloudsync/timeofday.go`) changes; nothing in the registry
fixes it. Until then the model keeps what it had, which may be the price of
whichever window an earlier sync ran in. When every OpenRouter-priced model
is refused, nothing is stamped and the stale-pricing notice stays.

#### What the schedule does not cover

- **A listed price can still differ between two syncs** for a reason that
  is not the clock: [A listed price that moves between
  syncs](#a-listed-price-that-moves-between-syncs).
- **The picker follows the clock itself; the route follows LiteLLM's.** A
  model with exactly one `openrouter` row bills that row's hours at its
  level; a model with several levels uses the dearest level at every hour
  ([What LiteLLM bills in the off-peak
  hours](#what-litellm-bills-in-the-off-peak-hours)).
- **A row of the model that breaks the registry's rules** (one written by
  hand: [A row you write by hand](#a-row-you-write-by-hand)) makes wt
  refuse to write that model, and the openrouter flow stamps every model
  it matched in one write, so no price is refreshed until that row is
  fixed.

#### A listed price that moves between syncs

For a model that several providers serve, the price in OpenRouter's list is
one provider's quote, and OpenRouter can change which quote it lists within
minutes. wt stores what is listed and does not smooth it. So two syncs run
minutes apart can each list a price update for such a model although no
provider changed a price. One sync and the next, a few minutes later
(illustrative; a made-up model and prices):

```text
openrouter:   openrouter/acme--alpha-1: 1/0.1/4 -> 0.9/0.09/3.6
openrouter:   openrouter/acme--alpha-1: 0.9/0.09/3.6 -> 1/0.1/4
```

This is expected
([#337](https://github.com/ohanaverse/local-ai-setup/issues/337)). Each
such update is applied like any other price update: the registry price is
rewritten (the row is stamped in `pricing_updated_at`, as every matched
model's is on every sync), and where LiteLLM is set up the model's route is
rewritten (a database row costs no restart; a `config.yaml` row, where database routes are off, restarts the proxy). The plan line reads the same as for a
price a provider did change, so the line alone does not say which it is.
`--dry-run` shows the moves without applying them.

This is not time-of-day pricing. A model with a published schedule is
stored as its schedule ([above](#a-model-openrouter-prices-by-time-of-day)),
so the hour a sync runs in does not move its price. The schedule is read
from the same listed entry as the price, though: if the provider OpenRouter
lists for a model changes, the model can gain, lose or change its schedule,
and that too is reported as a price update.

### ollama

Mirrors `https://ollama.com/pricing` into three places: the registry's
ollama cloud entries, the cloud tags `ollama list` shows, and (through the
route sync) LiteLLM's routes.

- It updates prices, the off-peak row included; adds an entry for each new
  page model and `ollama pull`s it; pulls the tag of an existing entry that
  `ollama list` does not show (which is how a run after a failed pull
  retries it); removes entries the page no longer lists and `ollama rm`s
  their tags; and `ollama rm`s pulled cloud tags that have no entry.
- **A page name does not determine its tag.** A name that pins a size maps
  directly (`<name>:<size>` to `<name>:<size>-cloud`). A bare name is looked
  up on `https://ollama.com/library/<name>/tags`: `<name>:cloud` if ollama
  publishes it, else the single `<name>:<size>-cloud`. A name whose
  registry entry's tag is already pulled is not looked up again — unless
  two pulled entries claim it, the mark of an earlier re-tag killed before
  its removal, where the library lookup decides. A model
  with no cloud tag, several, or a library page that could not be read is
  skipped with a `warning:`: nothing is added or pulled for it, and no entry
  or pulled tag with its name is removed; an entry wt can still match to it
  gets the page's prices. An outage of ollama.com/library is therefore never read
  as "these models are gone".
- **Re-tagging.** An entry under a tag ollama does not publish is replaced
  by one under the real tag; its removal line reads `(re-tagged as <new
  id>)`. The replacement is a copy of the old row (family, tags, and every
  other key) with four overrides: `id` and `model_name` become the new
  tag, and `location` and `source` are set to `cloud` and `curated`. Its
  LiteLLM route name changes with the id, because the route name is the
  model id.
- **A new entry's family** is that of an existing ollama entry with the same
  name stem, else the stem itself. Change it afterwards with
  `wt-model model edit <id> --family <name>` ([wt-model.md](wt-model.md)).
- **A new entry's subscription** price and period are the ones every
  existing ollama cloud entry shares. If they disagree it gets none, and the
  plan says `warning: ollama cloud entries disagree on subscription pricing;
  new entries get none`.
- **An id that is already taken is not added**: `warning: <id> already
  exists …; not adding`.
- **A price cell the parser does not recognize keeps the registry's price**
  (`warning: <name> input: unrecognized price '<cell>'; existing price
  kept`). Only an empty or `-` cell clears a price. A page where most cells
  are unrecognized is exit 3 instead.
- **Off-peak prices** are stored as the `[[models.cost.time_prices]]` row
  labelled `off-peak`: UTC, weekdays outside 12:00–18:00, all day at
  weekends. That window is ollama's published one and is written, not read
  from the page. Rows with any other label are not this flow's and are
  kept. The model picker applies the row: outside ollama's peak hours it shows the
  off-peak price ([The price the picker
  shows](#the-price-the-picker-shows)). LiteLLM's route carries the peak
  price as its flat rate and the row as `model_info.off_peak_pricing`, so
  it bills the off-peak hours at the off-peak price ([What LiteLLM bills in
  the off-peak hours](#what-litellm-bills-in-the-off-peak-hours)).
- **Local models are never touched.** Only ollama cloud entries and `*:cloud`
  / `*-cloud` tags are in scope. An entry marked `location = "cloud"` whose
  `model_name` is not a cloud tag is removed from the registry like any other
  entry the page does not list, but its tag is never handed to `ollama rm`;
  the plan carries a `warning:` that says so.
- **`ollama` is run as a command** (`list`, `pull`, `rm`), pinned with
  `OLLAMA_HOST` to the address of the registry's `ollama` provider row,
  whatever `OLLAMA_HOST` your shell exports. A run with pulls or removals
  prints that address once: `ollama: daemon at <address>`.

## A flow the registry does not use is skipped

Each flow is one sync for one service. When the registry does not use that
service the flow prints one line on stdout, fetches nothing, and counts as
finished (exit 0). This is never an error, however the flow was asked for.

| The registry has | Line printed |
|---|---|
| no OpenRouter-priced model | `openrouter: no OpenRouter-priced model in the registry; nothing to refresh` |
| no `ollama` provider row | `ollama: no ollama provider in the registry; nothing to mirror` |

- The openrouter rule is judged by the models, not by whether an `openrouter`
  provider row exists: a row with no model under it is skipped, and a model
  whose `provider_id` is `openrouter` counts even when the row is missing.
- The ollama rule holds for `--only ollama`, `--html`,
  `--approve-removals` and `--force` too; with no `ollama` row the `--html`
  file is not even opened. `wt-model cloud-sync` never adds a provider row:
  `wt-model model init` does, for one on a machine where `ollama` is on `PATH`
  ([wt-model.md](wt-model.md)).
- With neither, the command prints the two lines and nothing else: it asks
  nothing, writes nothing and syncs no route.

## What a run does, in order

1. **Reads the registry and plans both flows.** Nothing is locked or
   written. A model id that is in the registry more than once stops a flow
   here (exit 1), in a dry run too, because the write could never address
   the row: for openrouter, on any OpenRouter-priced model, before anything is
   fetched; for ollama, on a row its plan re-prices, removes or copies
   a re-tagged entry from.
2. **Prints both plans.** `--dry-run` stops here.
3. **Applies each flow's removal gates** ([Removals need approval](#removals-need-approval)).
   A gated plan is dropped; the other flow's plan goes on.
4. **Asks one question** on the terminal, `Apply these changes? [y/N]`,
   covering every plan still pending. Only `y` or `yes` applies; anything
   else prints `<flow>: not applied (declined)` for each pending flow, which
   then counts as finished (exit 0, unless another flow failed or step 3
   refused a flow). Input piped to the command can never approve.
   `--yes` skips the question; with no terminal and no `--yes` the run stops
   (`<flow>: error: not applied: there is no terminal to confirm on — rerun
   with --yes to apply without asking` for each pending flow; exit 1, or
   the 4 or 5 of a flow step 3 refused). A plan with nothing to apply
   is not asked about.
5. **Writes `registry.toml` once**, for both flows. Under the file's lock
   each plan is made again from the file as it then is, and a plan that no
   longer prints as it did is not applied; the other flow's still is. A
   registry removed since the plan was printed is not created. Each flow
   that was written says so: `openrouter: refreshed N model(s); N price(s)
   changed`, `ollama: updated N, added N and removed N model(s)`.
6. **Runs the ollama flow's `ollama pull`s, then its `ollama rm`s.** A failure
   is an `error:` line and exit 1, and the rest still run. A tag is removed
   only if it is a cloud tag, `ollama list` showed it, and no remaining
   registry entry names it. Each one that worked is a line: `ollama:
   pulled <tag>`, `ollama: removed <tag>`.
7. **Syncs the LiteLLM routes once**, if a price or the set of models
   changed, or a tag was pulled or removed. A run that only re-stamped
   prices that were already current does not sync, so it cannot restart the
   proxy. On a machine with no LiteLLM `config.yaml` there is nothing to
   sync, and no warning. A sync that fails is a `routes: warning:` and
   never changes the exit status; run `wt-model litellm sync`.

The route sync is the last step. A run interrupted before it (Ctrl-C during
a pull) leaves the routes behind the registry; the next `wt-model cloud-sync`
syncs them only if it still has a tag to pull or remove, so after an
interrupted run, run `wt-model litellm sync`.

An illustrative dry run (made-up models and prices; yours will differ):

```text
openrouter: openrouter.ai: 2 OpenRouter-priced models in the registry (prices are input/cached/output per million tokens)
openrouter: Price updates (1):
openrouter:   openrouter/acme--alpha-1: 1/-/4 -> 0.8/-/3.2
openrouter: Unchanged prices: 1
ollama: ollama.com/pricing: 6 models (prices are input/cached/output per million tokens)
ollama: Price updates (0):
ollama: Registry additions (1):
ollama:   ollama/beta-2:cloud [family beta-2]: 0.5/0.05/2 (off-peak 0.25/0.025/1)
ollama: Unchanged prices: 5
ollama: ollama pull (1):
ollama:   ollama/beta-2:cloud
ollama: Registry removals — off ollama.com/pricing or under a tag ollama doesn't publish; `ollama rm` if pulled (1):
ollama:   ollama/gamma-3:cloud
ollama: ollama rm — pulled, unregistered, off the page (0):
ollama: Removal digest: 0bcc560b956e (apply non-interactively with `--yes --approve-removals 0bcc560b956e`)
```

## Removals need approval

Answering `y` at the question approves the plans on the screen, removals
included. `--yes` has nobody reading, so it never deletes on its own.

- **The removal digest.** When the ollama plan removes anything (a registry
  entry, or a stray pulled tag), it ends with a `Removal digest:` line, as
  in the example above. Under `--yes` that plan is applied only with
  `--approve-removals` and that digest. The digest covers exactly the
  registry removals and the stray `ollama rm`s, so a page that changed since
  the dry run cannot delete a model nobody reviewed. Without `--yes`,
  `--approve-removals` is ignored and the question is asked.
- **Mass removal.** A plan that would remove more than half the ollama cloud
  entries is refused unless `--force` is given, with or without `--yes`: it
  is more likely a page that parsed wrong than a catalog that shrank.
  Re-tagged entries do not count, since they come straight back, and entries
  added by hand or targeted by an alias are not in the total (both are kept,
  never removed). `--force`
  does not replace the digest. A dry run of such a plan still exits 0; the
  refusal is the apply's.

Either refusal means the flow changes nothing at all: no price
update, no addition, no pull. The other flow is not held up.

The openrouter flow works the same way. Its plan ends with its own
`Registry removals` section and `Removal digest:` line, and a plan that would
remove more than half the OpenRouter-priced models (models added by hand or
targeted by an alias do not count) is refused unless `--force` is given. When both flows remove
something, the plans end with a line that names both digests
(`removals: approve both with --yes --approve-removals <openrouter>,<ollama>`);
`--approve-removals` takes a comma-separated list, and each flow looks for its
own digest in it. Naming only one applies that flow and refuses the other.

## Models you add by hand

A model that is free, or new, may not be on the source a flow mirrors: an
ollama cloud model missing from ollama.com/pricing (for example
`ollama.com/library/beam`), an OpenRouter model not listed. `wt-model model add`
marks such a cloud model `source = "manual"` (any `openrouter` model, any
ollama model with `--location cloud` or a cloud tag), and for as long as it
is manual `cloud-sync`:

- never removes it, never re-tags it and never hands its tag to `ollama rm`;
- prints it as `Kept (manual, not on …)` when the source does not list it,
  and leaves it out of the mass-removal count;
- when the source does list it, prices it as it would any model and sets its
  source to `curated` (`Graduated (manual -> curated)`). From then on it is
  an ordinary synced model and is removed, after approval, if it later
  disappears. Wt assumes a free model that has been priced does not go back.

For models already in the registry (added before this), mark them first:
`wt-model model edit <id> --source manual` (see [wt-model.md](wt-model.md)).
Otherwise the next sync lists them under `Registry removals`, where you can
decline.

A manual ollama entry whose tag is not the one ollama publishes for its
name (`beam:cloud` against a published `beam:120b-cloud`) is kept as it is,
not graduated and not duplicated by an added row; the plan warns about it.
wt does not pull the tag of a kept manual entry: pulling a model that is off
the page is yours to do, as it is when you add a local model.

## Models an alias targets

A model that a registry alias targets (`wt-model alias list`) is never
removed by either flow, whatever its source says: it stays out of
`Registry removals` and out of the removal digest, an ollama entry keeps its
tag (no `ollama rm`), and one the page now lists under another tag is kept
as it is rather than replaced. The plan says so in one warning per model,
`kept <id>: alias/<x> targets it`. To let such a model go, re-point or
remove the alias first (`wt-model alias set` or `wt-model alias rm`); the
next sync then plans its removal. The aliases are read from the registry
file as written, so a malformed alias still protects its targets.

## Flags

| Flag | Meaning |
|---|---|
| `--only <flows>` | Run only these flows: a comma list of `openrouter`, `ollama`. Default: both |
| `--dry-run` | Print the plans and change nothing |
| `--yes` | Apply without asking. Removals still need `--approve-removals` |
| `--approve-removals <digests>` | with `--yes`: the removal digest(s) a reviewed `--dry-run` printed, comma-separated when both flows remove |
| `--force` | apply even if more than half a flow's entries would be removed |
| `--html <file>` | ollama: parse this saved pricing page instead of fetching it |

- `--html` is not an offline mode: cloud tags are still looked up on
  ollama.com/library, and `ollama list` is still run.
- Usage errors (exit 1, nothing fetched): `--only` with an empty value
  (`--only: no flow named (valid: openrouter, ollama)`) or an unknown name; and
  `--html` together with `--only openrouter` (`--html is for the ollama flow,
  which --only openrouter leaves out`).

## Exit status

| Code | Meaning |
|---|---|
| 0 | Every selected flow finished, was skipped, had nothing to do, or was declined at the question |
| 1 | A step failed in either flow, or a usage error |
| 2 | ollama changed nothing: an input could not be read |
| 3 | ollama changed nothing: the pricing page changed shape |
| 4 | a flow changed nothing: mass removal refused |
| 5 | a flow changed nothing: removals not approved, or (ollama) the registry changed after the plan was printed |

Codes 2 and 3 are the ollama flow's alone; 4 and 5 are either flow's (the
stderr line names it), and all four win over 1 (the ollama flow's over the
openrouter flow's). The other flow may have been applied, or have failed, in
the same run; its lines say which.
Every other wt command exits 1 on any error.

cloud-sync is a named exception to the exit table the other wt and wt-model commands
share (3 there means approval missing). Here approval missing is not 3:
with no terminal and no `--yes` the run changes nothing and exits **1**
(`not applied: there is no terminal to confirm on`), and a "no" at the
question exits **0** (`not applied (declined)`). 3 stays the ollama flow's
`the pricing page changed shape`.

The last line on stderr gives the reason: `wt-model: cloud-sync: the ollama flow
changed nothing: <why>` (or `the openrouter flow`) for 2 to 5, and `wt-model: cloud-sync: a step failed; see
the error lines above` for 1.

**Exit 1** — each cause has its own `error:` line:

- openrouter: OpenRouter's list could not be fetched or read (`could not read
  OpenRouter's prices: …; no price was changed`).
- openrouter: the registry changed after the plan was printed (`no price was
  changed — run it again`).
- either flow: a model id is in the registry twice — on any
  OpenRouter-priced model (openrouter), or on a row the ollama plan addresses.
  Refused before the plan is printed.
- either flow: no terminal to confirm on, without `--yes`.
- either flow: the registry write was refused (`registry.toml was not
  changed: …`). When the refusal is a row that would not load and both flows
  were pending, each flow is then written on its own, so the broken row
  holds up only the flow that owns it; that flow's line names the row (`the
  price changes were not written: …` / `the ollama flow's changes were not
  written: …`).
- ollama: an `ollama pull` or an `ollama rm` failed, or wt stopped it at
  its time limit. See [Failure and recovery](#failure-and-recovery).
- a usage error; a `config.toml` or registry that could not be loaded; a
  missing registry (``model registry not found at <path> — seed it with
  `wt-model model init` ``).

**Exit 2** — an input could not be read. Each line ends `nothing was
changed`:

- the pricing page could not be fetched (`could not fetch
  ollama.com/pricing: …`);
- the `--html` file could not be read (`cannot read <file>: …`);
- `ollama list` could not be run (``could not run `ollama list` against
  <address> (is the ollama daemon up?): …``; with no `ollama` command on
  `PATH` the reason is `the ollama command is not installed (not on PATH)`);
- not one page model's cloud tag could be resolved (`could not resolve a
  cloud tag for any model on ollama.com/library`);
- the `ollama` provider row's `base_url` names no daemon (`… (it reads as
  "<value>"): set auth.base_url to http://host:port`). This one is checked
  before anything is fetched. ollama reads an empty or unusable
  `OLLAMA_HOST` as its default daemon, so wt refuses rather than pull into,
  or remove from, a daemon the registry does not name. A row with no
  `base_url` at all has wt's default address and is fine.

**Exit 3** — the pricing page no longer reads as a price table. The line
names the check that failed, and the page is saved:
`ollama: raw HTML saved to <path>`, a new file
`$TMPDIR/ollama-pricing-<YYYYMMDD-HHMMSS>.html`, mode 0600. A `--html` file
that does not parse is copied there too, and its message still says `could
not parse ollama.com/pricing`. If the page cannot be saved, that line
reads `ollama: the raw HTML could not be saved: <why>` instead: fetch the
page again yourself, or pass a saved copy with `--html`. The repair is a
code change to `wt/internal/cloudsync/pricingpage.go`; the `cloud-sync`
skill has the steps.

**Exit 4** — `<n> of <m> ollama cloud entries would be removed — check the
page parsed correctly, then re-run with --force. Nothing was changed by
the ollama flow.` `<n>` is the number the gate above weighs: the entries
that leave the registry for good, re-tagged ones left out. `<m>` is the
number of ollama cloud entries before the run. When the plan re-tags an
entry, `<n>` is smaller than the count in its `Registry removals` heading,
which counts every removal line, and the exit-4 line says so: `<n> of <m>
ollama cloud entries would be removed (re-tagged entries are not counted)
— …`. For the openrouter flow the line reads `<n> of <m>
OpenRouter-priced models would be removed — check OpenRouter's list is
complete, then re-run with --force. Nothing was changed by the openrouter
flow.`, where `<m>` leaves out models added by hand.

**Exit 5** — two causes, told apart by the last line:

- `…: removals not approved`: under `--yes` the plan deletes, and
  `--approve-removals` was missing or carried another plan's digest. The
  error line prints the digest of the plan it just made; review a dry run
  before using it.
- `…: the registry changed after the plan was printed`: another program
  wrote the registry between the plan and the write, so this is no longer
  the plan that was approved. Run it again. (The openrouter flow's version of
  this is exit 1.)

## Failure and recovery

The registry is written before ollama is touched, so a failure after the
write leaves the two out of step in a known way, and the next run finishes
the job.

- **A failed pull.** One line, ``ollama: error: `ollama pull <tag>`
  failed: <ollama's last line>``, then ``<tag> is in the registry but not
  pulled, so it is not routed; run `wt-model cloud-sync` again to retry the
  pull``. A pull needs no digest. Whether pulling a cloud model needs you to
  be signed in to ollama has not been verified; if it does, this is where
  it shows.
- **A failed rm.** ``ollama: error: `ollama rm <tag>` failed: …``, then
  `<tag> is left pulled; the next run lists it as a stray tag — start again
  from --dry-run, since the removal digest may have changed`. When the tag
  belonged to a removed entry, that entry is already gone from the
  registry, so the digest is a different one and the same approved command
  would exit 5; a stray tag's digest may be unchanged. Either way, start
  from `--dry-run`.
- **An `ollama rm` that answers "not found"** and names the tag counts as
  done: the tag is gone, which is what was wanted. wt matches those words
  and the tag in ollama's message; ollama's exact wording has not been
  checked against a real daemon, so if a removal of an already-gone tag is
  reported as failed, that match is the place to look.
- **A timeout** reads `timed out after 10m (wt's own limit)` for a pull, `1m`
  for an rm, `30s` for `ollama list` (which is exit 2). The limit is wt's,
  not ollama's.
- **An interrupted run.** Run `wt-model cloud-sync --dry-run` again to see what is
  left, and `wt-model litellm sync` for the routes.

## What it reads and writes

- **Reads** the registry, the three public pages named above
  (`openrouter.ai/api/v1/models`, `ollama.com/pricing`,
  `ollama.com/library/<name>/tags`), and `ollama list`. No API key is sent
  to any of them.
- **Writes `registry.toml`** through wt's one registry writer, which keeps
  every key it was not asked to change. openrouter: the cost keys that moved,
  the `openrouter` rows of `cost.time_prices` (on a model priced by time of
  day, and only when the schedule they hold changed), and
  `pricing_updated_at`. ollama: the cost keys that moved and
  `pricing_updated_at` on ollama cloud entries, plus
  the `off-peak` row of `cost.time_prices` and `catalog_name` (the page name
  an entry was matched to); ollama cloud rows added and removed. As with
  every tool that writes the registry, comments in the file do not survive.
- **Writes LiteLLM's `config.yaml`** only through the route sync.
- **Changes ollama's store** through `ollama pull` and `ollama rm`.

### Against a copy of the registry

A trial run that redirects the registry (`WT_REGISTRY=/path/to/copy`, or
`XDG_CONFIG_HOME`) must also set `WT_LITELLM_CONFIG`. `config.yaml`'s path
follows neither variable, so without it wt refuses the route sync rather
than rewrite the real proxy's routes from a scratch registry:

```text
routes: warning: LiteLLM routes not touched: the registry is <copy> but config.yaml is the default <path> — set WT_LITELLM_CONFIG to the config.yaml that registry belongs to
```

The copy is still written and the exit status is unchanged. Redirecting the
registry does not redirect ollama: an apply still runs the real `ollama`
against the address in the copy's provider row. Use `--dry-run`, or put a
stand-in `ollama` first on `PATH`.

## The price the picker shows

`cost.time_prices` rows are what the sync stores; the model picker is what
reads them. For every model, the picker's COST column uses the price **in force at the moment the picker opens**:

- The rows are tried in file order. The first row with a window that holds
  the current instant supplies each price it sets; a price it does not set
  stays the model's own (flat) one. When no row's window holds the instant,
  the model's own price is in force.
- A window is `[start, end)` on the listed days, on the wall clock of the
  row's `timezone`, so a row in a zone with daylight saving time follows
  it. A window whose `end` is before its `start` runs past midnight, into
  the next day ([A row you write by hand](#a-row-you-write-by-hand)). The
  rows the sync writes are all UTC.
- This holds for every row, whoever wrote it: the ollama flow's `off-peak`
  row (the model's own price is the peak one), the openrouter flow's
  `openrouter` rows (the model's own price is the dearest level of
  OpenRouter's schedule, and a row is each other level), and a row you
  wrote by hand. So after a sync, the price beside a model OpenRouter
  prices by time of day is the one OpenRouter charges at that moment.
- **A price that depends on the time is marked `~`** after its three
  numbers, and the column's heading then reads `COST (~ varies by time)`.
  The mark says the model has a row that applies, at any hour: the price
  beside it is the one in force now and will change. The mark and its
  heading take room. The mark makes the COST column one character wider, so
  a table with a time-priced model in it can show one usage column fewer
  (1D, 7D or 30D) than the same table without one, at the one
  width where that column only just fitted. And where COST is the last
  column the terminal has room for, the longer heading needs three columns
  more than `COST` does, so at those three widths such a table has no COST
  column where a table of single prices has one. The line under the table
  names the price there (next bullet).
- **The line under the table names the highlighted model's price** beside
  its client sessions on the model server (when any):
  `2 client session(s)   cost~ 0.66/0.022/1.98` (input, cached input and
  output per million tokens; `cost~` when the price depends on the time;
  illustrative). There is no LiteLLM mode to name: the model server routes.
  The COST column is not always drawn: a narrow
  table gives up whole columns, and one with a model id longer than about
  15 characters in it, which is most tables, has no COST column at 80
  columns. This line is there when the column is not. The price on it is whole or absent, never cut
  short: on a terminal too narrow for the client-session count and the
  price together (at 40 columns, a price with many digits) the price takes
  the line and the count gives way, and a price too long even on its own is
  left off the line. The pickers of `wt start` and `wt smoke` have no such
  line; they have the COST column only.
- The price is read once, when the table is built: on opening the picker,
  and when it is rebuilt after a start attempt. A picker left open across a
  window boundary keeps the prices and the order it opened with; reopen it
  for the new ones.
- **The picker reads the clock when it is built.** `wt-model model list`
  shows no price at all. What LiteLLM bills is a separate rule, next.

### What LiteLLM bills in the off-peak hours

LiteLLM prices a request when it is served, from its route. A route carries
the model's flat prices and, where the registry's `cost.time_prices` can be
expressed in it, a `model_info.off_peak_pricing` block that LiteLLM applies
to the hours it names (UTC). `wt-model litellm sync` (and every route write)
builds the block, and a changed block replaces the stored route once, as a
changed price does.

- **What maps:** a model with exactly one `time_prices` row that the
  registry accepts and whose `timezone` is `UTC`, which is every row
  `cloud-sync` writes for a model with one off-peak level. Each window keeps
  its meaning, a window belongs to the weekday it starts on, and one that
  runs past midnight is cut at midnight. Each rate the row leaves unset is
  the flat price, and the cache price is on both cache keys.
- **What is skipped, with a warning from the sync** (`<id>: ...`): a model
  with two or more accepted rows (LiteLLM holds one off-peak tier, so an
  OpenRouter model with several levels is skipped whole), and a row whose
  timezone is not `UTC` (LiteLLM's hours are UTC, and a zone with daylight
  saving moves its hours against UTC during the year). The route then bills
  the flat price at every hour. A row the registry refuses is not applied
  anywhere and gets no warning.
- **A model's own `model_info.off_peak_pricing` wins** over the one derived
  from its rows, as any hand-written `model_info` key does.
- **Requests already logged are not repriced.** Only requests served after
  the route was replaced use the block.

### A row you write by hand

A row needs a `timezone` (an IANA name such as `America/New_York`; not
empty, not `Local`) and `windows`. The prices it sets (`input_`, `cache_`
and `output_price_per_million`, none below zero) replace the model's own
while one of its windows holds the instant. Each window has `days` (from
`mon` to `sun`) and `start` and `end` as `"HH:MM"`; `"24:00"` is the end of
a day.

**A window may run past midnight.** When `end` is before `start`, the
window starts at `start` on each listed day and ends at `end` on the next
day: `22:00` to `06:00` on `mon` is Monday 22:00 to Tuesday 06:00
(illustrative):

```toml
[[models.cost.time_prices]]
label = "night"
timezone = "America/New_York"
output_price_per_million = 10.0
windows = [
    { days = ["mon", "tue", "wed", "thu", "fri"], start = "22:00", end = "06:00" },
]
```

`days` are the days a window starts on, so this row holds Saturday 05:00
(Friday's night) and not Monday 05:00 (Sunday is not listed). The next day
is a calendar day on the row's own clock: on a night the zone's clocks
change, the window is an hour longer or shorter and still ends when the
clock reads 06:00. `start` and `end` must differ; a whole day is `00:00`
to `24:00`. A window that runs past midnight may not end at `00:00`: the
end of the listed day is `24:00`.
The rows the sync writes never run past midnight (each day's hours are
under that day), and the sync keeps a row of yours that does, as the one
window you wrote. (As for any entry, the first write by wt lays a file
typed by hand out again in its own layout and drops comments.) A wt built
before this change still loads a row with such a window but refuses to
write its model (`start must be before end`), so write one only once the
installed wt has this change.

A row that breaks one of these rules is still loaded, and it is **not
applied**, whole, at any hour: the picker shows the model's own price, and
no `~` unless another row of the model applies. `wt-model model list` names the
row and the rule on stderr; for a time written `9:00`, which is not
`HH:MM`:
`wt-model: note: <id>: cost.time_prices[0]: windows[0]: start must be HH:MM, got 9:00; wt reads it as absent (fix the entry in <registry>)`. The Models tab
of `wt-model model` shows the same under the selected model. wt also refuses to
write that model's entry until the row is fixed: `wt-model model edit`, a save
in the Models tab of `wt-model model`, or a `wt-model cloud-sync` with a change for that model is
refused with `invalid registry entry: model "<id>": cost: time_prices[0]:
windows[0]: start must be HH:MM, got 9:00`, and nothing is written.

A value of the wrong TOML type is another matter. `windows = "always"`, or a
price in quotes, makes the registry unreadable, and every wt command stops
with `wt: config error: parse <registry>: toml: line N (last key
"models.cost.time_prices.windows"): incompatible types: TOML value has type
string; destination has type slice (fix that file by hand)` until that line
is fixed, as for a wrong type anywhere else in the registry.

## Scheduled price refresh

OpenRouter changes prices, and a price in the registry is read when a
request is logged, so a price that is a week old bills a week of requests
at the wrong rate. `wt-model serve` can run the refresh itself. It is off
until the wt-model home's `config.toml` says

```toml
[cloud_sync]
price_refresh = "6h"
```

(a duration from `1h` to `168h`; serve reads it at start; the keys and
warnings are in [wt-model-server.md](wt-model-server.md)). Serve then runs
the openrouter flow two minutes after it starts and every interval after
that, the way `wt-model cloud-sync --only openrouter --yes` would, with
three limits that make an unattended run safe:

- **Only OpenRouter's list is read.** The ollama flow can pull and delete
  models and has no prices-only mode, so it is never run on a schedule.
  Ollama's prices change with `wt-model cloud-sync` run by hand.
- **No removal is approved.** A plan that removes a model (one OpenRouter no
  longer lists) is refused whole, as a `--yes` run without the digest is
  (exit 5 there), so the run writes nothing: no price update either. The
  log says so and names the command that shows the removal; approve it
  with the digest from `wt-model cloud-sync --only openrouter --dry-run`
  and the schedule carries on from the next run. A refusal repeats each
  interval until then, which is the point: it is meant to be noticed.
- **Routes are synced only when a price changed**, as for a run by hand. A
  database route is replaced with no proxy restart; a route in
  `config.yaml` restarts the proxy once (see [the routes](internals/litellm-routes.md)).

Each run leaves lines in serve's log (the LaunchAgent's stderr), all
starting `wt-model: price refresh: `: the summary
(`refreshed 2 model(s); 1 price(s) changed`, or `no OpenRouter-priced model
in the registry; nothing to refresh`), the plan's warnings, the route
sync's lines, and for a run that did not apply, the plan's error and a
`not applied: …` line naming the dry run. A run that fails (OpenRouter
unreachable, a registry row that will not load) is the same lines; the next
interval is its retry, and serve never stops for it. A refresh stamps the
models it matches, so it clears the stale-pricing notice below.

## The stale-pricing notice

After a launch wt prints `wt: token pricing last refreshed <date> — run 'wt-model
cloud-sync'` when the newest `pricing_updated_at` among the OpenRouter-priced
models is more than 7 days old, or `wt: token pricing has never been
refreshed — run 'wt-model cloud-sync'` when none has a stamp. Nothing else stores
the date. The ollama flow's stamps on ollama cloud entries do not count,
and with no OpenRouter-priced model the notice is silent.

On a launch through the model server the notice reads the same stamp from the
server's catalog (its `pricing` member, present exactly when some model is
priced from OpenRouter) and measures its age on the server's clock, so a clock
on this machine that is off cannot make a fresh stamp read stale. It costs at
most one catalog fetch after the agent exits; if that fails, nothing prints.

Running `wt-model cloud-sync` clears it as long as the openrouter flow matches at
least one model. When it matches none, every model of the `openrouter`
provider has a `warning:` that says why (a `model_name` OpenRouter does not
list, most often); correct the name, or remove the model
(`wt-model model rm <id>`), and the notice goes with the last of them.

The notice watches the models of the `openrouter` provider only. A model
under any other cloud provider neither raises it nor clears it, and the
provider key `openrouter_priced`, which once changed that, is no longer
read (see [openrouter](#openrouter)).
