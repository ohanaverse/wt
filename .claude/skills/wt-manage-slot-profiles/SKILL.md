---
name: wt-manage-slot-profiles
description: Keep Claude Code slot profiles (~/.config/wt-model/slot-profiles.toml, on the model host) healthy with `wt profile slots` (review) and `wt-model profile slots` (writes) - refresh the scores when stale, remove profiles no longer launched, propose better models for each slot, create new profiles (including an ollama/openrouter twin pair), research thinly scored models and smoke-test the chosen ones. Asks before every write. Use when the user wants to create, clean up or review slot profiles, asks which models to put in a slot, or says new models were released.
---

## When to use

A slot profile gives each of Claude Code's four slots (`fable`, `opus`, `sonnet`, `haiku`) its own registry model; the format and launch behavior are in `docs/wt-agents/slot-profiles.md`. Use this skill when the user wants to:

- create a profile, or a twin pair of profiles on ollama and openrouter models;
- clean up profiles they no longer launch;
- check whether a profile's models are still good choices, for example after new models were released or `wt-model cloud-sync` added some.

Do the steps that fit the request, in this order. A plain "clean up my profiles" is steps 1-3; "make me a profile" is steps 1, 4, 5 and 6. Steps 2-4 change the file, so step 6 follows any of them.

**This skill needs the model host.** The profile files live in `~/.config/wt-model/` on the machine that runs `wt-model serve`, and every write is a `wt-model profile slots add|set|rm` command that runs there. On a session machine `wt profile slots add|set|rm|repoint` only print a pointer to those commands (exit 1, nothing changed), so when this session is not on the host, say so, do the read-only steps (`wt profile slots candidates|usage`, `wt profile list`) and ask the user to run each write on the host (or to start this skill there). Each write backs the file up (into `~/.config/wt-model/backups/`, newest 20), keeps every other entry and comment byte for byte, checks slot ids against the host's registry (models and `alias/<name>`; `wt-model model list`, `wt-model alias list`) and refuses a result that would leave a profile unusable or the file changed while the command ran. Each command prints the backup path and then the slot profile list; read it, and stop and report if any profile there is not `ok`.

**With a model server** (the mode is local or remote: `[model-server]` in config.toml, or `WT_MODEL_URL` plus a token): `wt profile slots candidates` and `wt profile show -M profile/<name>` read the server's catalog and fail when it does not answer (exit 1). Tell the user the server is unreachable and stop. `wt profile slots usage` and `wt profile list` read the served copy of the profiles (or its cache, labelled stale). The scorer's refresh below runs on the model-server host: ask the user to run it there (or to say where it runs) instead of running it here when this is a session machine. Exiting a launched profile ends its client session; the server stops an unused local model after its idle grace, so there is nothing to stop by hand. See `docs/wt-agents/slot-profiles.md`, "On a client session (model server)".

## 1 Freshness

The ranking is only as current as the scores file the model server reads (written by a scorer; the table's first line names it, for example `scores: modeltiers, generated 3 days ago`).

```bash
wt profile slots candidates --json
```

Read `scores_generated_at` and `stale_sources`. If `scores_generated_at` is `null` (the plain table's first line then says why, as `scores: <reason>`), older than 7 days, or `stale_sources` is not empty, tell the user which, and offer to refresh with the scorer's own command. The `--json` document has no `problem` key, so also run the plain `wt profile slots candidates` (no `--json`) once and read its first lines: a `scores: <problem>` line there means the server flagged the file even though the JSON looked healthy (for example an identity-catalog version mismatch keeps the scores and sends `problem` alongside a healthy `generated_at`) — tell the user and offer the refresh for that too. For modeltiers (it lives in the `local-ai-setup` checkout on the model host, not in this repository: replace `<local-ai-setup>` with that checkout's path, and ask the user for it if you do not know it):

```bash
uv run --directory <local-ai-setup>/modeltiers modeltiers run     # add --dry-run first if the user wants to see the report without writing
```

Run it only on a yes, and on the machine that holds the registry (the model-server host, when there is one). Then by exit code of `modeltiers run`:

- **0**: written; re-run `candidates --json` and go on.
- **1**: not written. Show the last stderr line (`ERROR: modeltiers run FAILED (exit 1): …`), which names the cause; go on with the old file and say how old it is.
- **2**: written, but a source fell back to its last good snapshot; name it, say its scores are as old as that snapshot, and go on.
- **3**: a sentinel (a pinned reference model) moved and nothing was written. Stop this step and tell the user; do not re-pin anything from here. If this session is in the `local-ai-setup` checkout, hand off to its `wt-sentinel-failure` skill; otherwise tell the user to run that skill there. Go on with the old file only if the user wants to, and say it is stale.

If the user declines, go on and say the scores are from `<scores_generated_at>`.

## 2 Cleanup

```bash
wt profile slots usage --json
```

Each element is `{name, launches_30d, last_launch, comment, slots}`. Usage history is pruned at 30 days, so `launches_30d == 0` means "not launched in 30 days", not "never used". List those profiles with their `last_launch` (or "none recorded") and their `comment` verbatim; the comment often says the profile was a one-off test, or why it is kept.

Ask about each one separately ("Remove `<name>`?"). Remove only the ones the user confirms, one command per profile:

```bash
wt-model profile slots rm <name>
```

`rm` also removes the comment block directly above the entry. A profile launched recently is not a removal candidate unless the user names it.

## 3 Review

For each remaining profile, one profile at a time, compare every filled slot with what the registry offers now. For each slot model:

```bash
wt profile slots candidates --near <slot-model-id> --provider ollama,openrouter --json
```

`--near` lists, per provider, the rated models whose score is nearest the slot model's (itself excluded; `--per-provider N` for more than 3). The slot model itself may be unrated but scored (flag `unrated`, a `score_display` still shown): it still anchors the list, and the neighbours are rated. Its list is empty when the slot model has no score at all; then rank without it, `wt profile slots candidates --provider <the slot model's provider> --json`, and say the comparison has no anchor. Read the slot model's own row (label, score_display, score, confidence, price, flags) from the plain `candidates --json` output. A slot model missing from that output is either not in the registry (`wt profile list` already says so) or excluded because the scores file says it cannot call tools: report it as a problem, not a choice.

Propose a swap only when it gains something, and say what:

- **Score first.** Compare by `score` within the one scorer that wrote the file; `label` is the scorer's own descriptive word (for modeltiers, a tier name), not a rank, and scores of different scorers are not comparable. A clearly higher score is the reason to swap. Open-weights models come before closed ones at a similar score.
- **Price second.** Between models of similar score, the cheaper output `$/M` wins. A row flagged `subscription` (ollama cloud) shows a subscription price and period, not a per-token price, and is not comparable per token with an openrouter row; say so instead of comparing the numbers.
- **Say when the evidence is thin.** Name any `low-confidence`, `unrated` or `tool_call unknown` flag on the current or the proposed model, and offer step 5 for it.
- Apply the slot guidance below (haiku floor, local models).

Present the proposals for one profile as a short table (slot, current model, proposed model, label and score of each, price of each, reason), then ask which to apply. Apply the accepted ones with one command for that profile:

```bash
wt-model profile slots set <name> --slot sonnet=<model-id> --slot haiku=<model-id>
```

`set` also takes `--default <slot|opusplan>`, `--context N` (the profile's own context window in tokens), `--env K=V` and `--unset-env K`. It cannot change the comment above the entry; if a swap makes that comment wrong, say so and leave the edit to the user.

## 4 Create

Walk the user through the profile, one decision at a time:

1. **Slots, in order: `fable`, `opus`, `sonnet`, `haiku`.** For each, show the top of `wt profile slots candidates --json` (open weights first, then score, then price; `--open-only` and `--provider a,b` narrow it) and let the user pick. A slot may be left unfilled; it then takes the `default` slot's model. `sonnet` is where the session works, so it usually gets the strongest model the user is willing to pay for per token; `opus` gets a stronger model than `sonnet` only if it is worth paying for in plan mode or `/model opus`.
2. **`default`**: the slot the session starts on, usually `sonnet`. Offer `opusplan` when `opus` holds a stronger model than `sonnet`: plan mode then runs on `opus` and everything else on `sonnet`. It needs both `opus` and `sonnet` filled (the command refuses otherwise).
3. **`REMEMBER_MODEL`**: when any slot is a local model, offer `--env REMEMBER_MODEL=<cloud-model-id>` so the remember plugin's background summarizer goes to a cloud model and does not queue behind the session on the local model or reload it after wt stops it.
4. **Context window of a slot model.** wt declares `CLAUDE_CODE_MAX_CONTEXT_TOKENS` itself, for a cloud and a local model alike, from the model's registry `context_window` (`wt-model model edit <id> --context-window N`); a model without one counts at the default 262144 (shown `262k*` in the picker, with a `wt: note:` at launch when it sets the declared value), which can sit above or below what the model really serves. When the default slot (or any slot `/model` may switch to) is a model with no registry window whose real window is known, offer the registry value — but note that `wt-model model edit <id> --context-window N` is a **host** command and must run on the machine whose `wt-model serve` answers the session; editing this session machine's registry has no effect in remote mode. A value below the window an alias derives from this model makes `model edit` print which aliases shrink and ask first; an agent has no terminal, so it exits 3 (`approval missing`) with the sentences on stderr: show them to the user and re-run with `--accept-smaller-window` only after they agree. The alternative, for this profile only, is `--env CLAUDE_CODE_MAX_CONTEXT_TOKENS=<window minus a margin>` and say where the window figure came from.
5. **Comment**: always pass `--comment` with today's date and the reason, for example `--comment "Added <YYYY-MM-DD>: <why, and how the models were chosen>"`. Step 2 of a later cleanup reads it.

Show the full command and ask before running it:

```bash
wt-model profile slots add <name> --slot fable=<model-id> --slot opus=<model-id> \
  --slot sonnet=<model-id> --slot haiku=<model-id> --default sonnet \
  --env REMEMBER_MODEL=<cloud-model-id> --comment "Added <YYYY-MM-DD>: <reason>"
```

Names are lowercase letters, digits and hyphens. `add` refuses a name already in the file.

**Aliases as slot targets.** A slot may name an alias (`alias/<name>`: one id for a model or a priority group), which `candidates` does not rank: take the id from the user, and rate it by its targets. An alias and its own local target count as one local model (a profile may name one), a cloud-first group with a local fallback counts as cloud, and the alias's window is its own `context_window` when the registry gives it one, else the smallest of its targets' windows (a target with no stated window counts at the default 262144). To give an alias a window of its own, run `wt-model alias set <alias> --context-window N` on the host (`0` removes the override, and an alias with none reads the smallest over its targets); without `--target` the alias must exist and keeps its stored targets and orders. With `--target`, `set` replaces the whole target list, so read the current targets first with `wt-model alias list` (or `alias list --toml`) and restate every one of them with its `:ORDER`; a mistyped target re-points live routing. To move a profile to another alias, `wt-model profile slots set` it (after an alias rename, `wt-model profile slots repoint alias/old alias/new`) (the alias must exist; creating or re-pointing one is `wt-model alias set` on the host, not this skill).

**Twin pair.** When the user wants to switch between ollama and openrouter by picking the other row in the picker, build two independent profiles named `<stem>-ollama` and `<stem>-openrouter`. The models need not be the same on both sides. Choose one side first (or start from an existing profile), then for each of its slot models run `wt profile slots candidates --near <that-model-id> --provider <the other provider> --json` and let the user pick each slot of the other side from those nearest-scoring models. Show both profiles side by side (slot, model, label, score, price) before writing, then run two `add` commands, each confirmed. Give both the same `default` and options, and a comment that names its twin.

## 5 Research

When a model the user is considering is `unrated` or `low-confidence`, or two candidates are too close to call, offer to look it up. On a yes, search the web for its release notes or model card and for independent benchmarks (not only the vendor's own numbers), and check tool-calling support. Present what you found as **supporting evidence**, kept apart from the scores, with the source and date of each claim. It never overrides a score; it helps the user decide whether to take a thinly scored model, and whether to smoke it first.

## 6 Verify

`wt smoke` exercises one model, and a profile launch exercises only its `default` slot (usually `sonnet`), so trying the profile once proves nothing about the other slots. So after a write, offer to smoke each distinct model the profile names, one at a time:

```bash
wt smoke <model-id> --only claude --tools --hops 3
```

`--tools` checks a real tool call and result round trip; `--hops N` (1-10) chains N dependent reads. Report PASS or FAIL per slot, with the failing row's detail. A failing model is the user's call: offer a swap (step 3) and do not change anything on your own.

Never smoke a Claude subscription model (provider `claude-subscription`, or an alias with such a target) without asking first: it spends the user's own plan, and a fable row may need usage credits. `wt smoke` runs one only when named with `--subscription` (`wt smoke <id> --subscription --only claude`), after its pre-launch checks; a plain smoke walk reports such rows as SKIP.

A local model is started by smoke on the model server, and smoke asks nothing when it ends: it ends its client session, and the server stops the model after its idle grace unless another client session uses it. So after smoking a local model, tell the user it stays loaded until then and offer `wt stop <model-id>` to unload it now. Unload each local model before smoking the next one, so a memory failure belongs to the model under test.

## Slot guidance

- **`haiku` is the fast, cheap slot**: background titles and summaries, and haiku-tier subagents. Use a score floor, not "cheapest wins", because a weak model's summaries mislead the main model. The floor this skill uses: a rated model, with tool calling not ruled out, and a warning to the user when its `score` is more than 10 points under the `sonnet` slot model's (a gap of raw scores from the same scorer; if the scorer's scale is not points, say what the gap means in its own terms). State those numbers when you apply them. Tool calling must work; smoke it (step 6).
- **A local model suits `haiku` best; the other slots are cloud.** Say the costs before the user picks one:
  - memory: tens of GB resident while it runs;
  - load time: wt starts it at launch when it is not running, and the first request waits for the load;
  - the context cap: `CLAUDE_CODE_MAX_CONTEXT_TOKENS` (step 4) when it is a slot the session may run on;
  - queueing: when the same local model also serves `sonnet`, background requests wait behind the main session;
  - point `REMEMBER_MODEL` at a cloud model.
  A profile may name only one distinct local model. For an mtplx model on a slot that gets Claude Code's full prompt, see "A local slot model and memory" in `docs/wt-agents/slot-profiles.md`.
- **`opusplan` needs both `opus` and `sonnet` filled.**
- **Claude subscription models as `fable`/`opus` targets.** When the host has `claude-subscription` models (they show in `wt model list --server` with that provider, claude only), the user may put them on `fable` and `opus` and keep `sonnet` and `haiku` on aliases or other models; the whole session then runs in header mode on the user's own claude.ai login (`docs/wt-agents/slot-profiles.md`, "Claude subscription slots"). Say before the user picks one: it is the user's own login only (never shared), it needs this machine's `[model-server] subscription = true` opt-in and a claude.ai login, and a fable row (and other large models) may need usage credits or count against the plan's limits depending on plan and seat tier (Claude Code's `/model` can show "Requires usage credits"). Scores do not price it: never compare its cost with a per-token price.

## Rules

- Never edit `slot-profiles.toml` by hand, and never write it with anything but `wt-model profile slots` on the host. If the user asks for something those commands cannot do (an `args`, `wrapper` or `config_content` change, a comment edit), say so and leave the hand edit to them.
- Every write is shown and confirmed first. Removals are confirmed and run one profile at a time; review proposals are presented one profile at a time.
- Open weights first and score first; price second.
- Say plainly when confidence is low, a model is unrated, tool calling is unknown, or the scores are stale. Never present a subscription price as comparable with a per-token one.
- Model names, counts and scores come from the commands at the time you run them. Never write them into repo docs, and never state them from memory.
- Nothing routes on a score; this skill only edits the file. It does not run `wt-model cloud-sync`, add registry models or change LiteLLM routes; suggest those instead when a model the user wants is not in the registry (`wt-model model add`).
