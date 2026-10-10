# pi-wt

## Overview

`pi-wt` is the worktree launcher for [pi](https://github.com/mariozechner/pi-coding-agent), a provider-agnostic AI coding agent built by Mario Zechner. pi reads its provider list and model catalogue from `~/.pi/agent/models.json` at startup and presents whichever models are reachable with the current credentials. See [README](README.md) for launcher flags and model rotation.

## Installation

```bash
npm install -g @mariozechner/pi-coding-agent
```

This installs the `pi` binary globally. The `pi-wt` file in this repo is a shim that forwards to `wt --agent pi`. Install `pi-wt` itself by copying `bin/pi-wt` (and the rest of `bin/`) into `~/.local/bin/`. The launcher verifies models against `~/.pi/agent/models.json` using native Go JSON parsing (no `jq` dependency).

## Configuration files & locations

pi reads from `~/.pi/agent/`. Key files:

| File | Purpose |
|---|---|
| `~/.pi/agent/models.json` | Provider and model catalogue. pi only shows models declared here. |
| `~/.pi/agent/settings.json` | Non-credential UI state (last-seen pi version, theme, installed packages). |
| `~/.pi/agent/pi-wrapper.sh` | **Site-specific wrapper.** Fetches LiteLLM credentials, exports them, and `exec`s `pi`. Optional — vanilla pi users do not have this file. |

`models.json` supports environment-variable substitution at runtime: `apiKey: $ANTHROPIC_API_KEY` reads the env var when pi launches, so credentials never have to live on disk inside `models.json`.

## Authentication & credentials

pi obtains API keys from environment variables referenced in `~/.pi/agent/models.json`. The credential-refresh-on-launch pattern is: a wrapper script fetches a fresh key (typically via a credential helper that talks to a vault or SSO endpoint), exports the key into the environment, and `exec`s `pi`. pi then resolves `$ANTHROPIC_API_KEY` (or whichever variable the provider references) when it parses `models.json`.

In the corporate LiteLLM deployment on this machine, the wrapper is `~/.pi/agent/pi-wrapper.sh`. It calls `/usr/local/bin/corp-credential-helper.sh` to fetch a LiteLLM key, exports `ANTHROPIC_API_KEY` and `LITELLM_API_KEY`, sets `ANTHROPIC_DEFAULT_OPUS_MODEL=claude-opus-4-7` and `ANTHROPIC_CUSTOM_HEADERS="x-user-tag: team-a"`, then `exec`s `pi "$@"`. The wrapper also injects `--provider anthropic --model claude-opus-4-7` when neither `--model` nor `--provider` is already in `"$@"`.

## Model selection

pi picks a model from `~/.pi/agent/models.json` based on `--model <id>` and `--provider <name>` arguments. With no flags, pi prompts the user (or, in the LiteLLM wrapper, falls back to the injected default).

`pi-wt` interacts with this via `--model` passthrough. The launcher's rotation chooses a model from the shared `registry.toml` (agents and their eligibility live in `~/.config/agent-wt/config.toml`); `pi-wt` then verifies the model is both present in `~/.pi/agent/models.json` **and** marked `._launch: true` (only models explicitly configured for launch are used — orphaned entries are skipped) using native Go JSON parsing (no `jq` dependency). If verified, `pi-wt` execs `pi --model <provider>/<name>`. On a direct route that is `<registry provider id>/<ModelName>` (e.g. `ollama/minimax-m3:cloud`), looked up under the pi provider named after the registry provider, with the **bare** provider-specific name (`config.Model.ModelName`) as the API model name. On a LiteLLM route it is `litellm/<registry model id>` (see [LiteLLM routing](#litellm-routing)). pi was the first driver to follow this contract; see the "Model id contract" note in CLAUDE.md for the rationale shared across all drivers.

**Auto-sync on launch:** `pi-wt` automatically syncs non-native models from `registry.toml` into `~/.pi/agent/models.json` if they are missing — including both cloud models (`:cloud` suffix) and local models (MLX, etc.). This happens on every launch and is idempotent. Direct mode writes one pi provider entry per registry provider id (each dialed at that provider's own `auth.base_url` — no hardcoded ollama); litellm mode additionally maintains the `litellm` provider block (below), reverts stale litellm values found in the direct provider blocks, and removes only wt-generated registry-id entries — user-authored entries always survive. For a non-ollama direct-mode block, wt also resyncs `baseUrl`/`apiKey` to the registry's current values whenever it owns the block — recorded as a `_wtOwned` marker on the block once confirmed, so a later registry model rename/removal can't cause the block to look foreign and get stuck on a stale value. A block wt didn't create (no marker, and holding a model wt doesn't recognize) is left with its own `baseUrl`/`apiKey`, though registry models are still appended to its model list. The sync is silent: when something changed it rewrites `models.json` atomically and prints nothing. The only message it can emit is a stderr note when a provider's secret cannot be resolved and that provider is not the one being launched (the provider is skipped).

**The launch target is synced too**, even when it is not a registry model: a discovered local model (on disk, no `registry.toml` entry) gets the same entry a registry model would — under `litellm` keyed by its discovered id (`<provider>/<artifact>`) when routing through LiteLLM, or under the pi provider named after its registry provider, keyed by the artifact name and using that provider's `base_url`/`secret_ref`, when direct. Only the model being launched is added this way; other discovered models get an entry when they are launched. Like the registry-model sync, this does nothing on a direct route while pi has no `models.json` yet (wt creates the file only when the launch routes through LiteLLM). A hand-written provider block that already holds the artifact is left as yours — wt appends nothing and does not resync its `baseUrl`/`apiKey`.

**The entry follows the launch's route, not just the LiteLLM toggle.** With the toggle off, a model whose provider shares no wire protocol with pi is still routed through LiteLLM (`wt` says so at launch); the sync then writes that one model under `litellm` with the gateway endpoint, alongside the usual direct entries for everything else.

**If the model ID is not present in `models.json` and sync fails**, `pi-wt` prints a warning and falls back to pi's default model — this is intentional, not a bug (what is left after the sync: no `models.json` yet on a direct route, an entry the user set `_launch: false`, a provider with no usable `base_url`/secret, an unreadable `models.json`). `wt smoke` treats the same fallback as a FAIL, since the row would otherwise test pi's default model instead of the one named. The sync function uses native Go JSON parsing (no `jq` dependency).

For `pi/native` (the launcher's "use pi's own default" sentinel), `pi-wt` execs `pi` with no `--model` flag and lets pi choose.

### LiteLLM routing

When LiteLLM routing is enabled (`wt litellm status`), `pi-wt` routes non-native models through the LiteLLM proxy (URL from the `[litellm]` table in wt's config.toml, typically `http://localhost:4000`) instead of pi's direct provider entries.

Proxy-routed models **cannot** live under pi's `ollama` provider: pi splits a `--model` value on the first slash and matches the remainder against the named provider's entries, so `ollama/<registry-id>` would always resolve to the bare-id entry and LiteLLM would receive the unprefixed name. The sync therefore manages two provider blocks:

- **`litellm` (wt-created)** — `{"api": "openai-completions", "baseUrl": "http://localhost:4000/v1", "apiKey": "<litellm.api_key>"}` plus one `_launch: true` entry per non-native registry model, keyed by the full registry id (e.g. `ollama/qwen3.8:27b-mlx`). Launches use `--model litellm/<registry-model-id>`; the `litellm` prefix selects the provider while the registry id survives verbatim as the API model name.
- **direct providers (pi's direct entries, e.g. `ollama`)** — always reset to the provider's own direct endpoint with pi's placeholder key when their values match the LiteLLM proxy or a local-ollama variant, and pruned of wt-generated registry-id entries an older sync added there (pi's `--model` grammar can never launch them). Bare-name entries and every non-wt-managed provider round-trip untouched.

All three values are required: pi's models.json schema rejects an empty `apiKey` (a single bad provider invalidates the whole catalog — "No models available"), so direct-mode reverts write the placeholder `"ollama"`, never `""`. Native models (`pi/native`) continue to use pi's default provider and ignore LiteLLM routing. See [litellm-troubleshooting.md](litellm-troubleshooting.md) for the resolution-grammar details and diagnostics.

## Agent init

`pi-wt --init` seeds project-level instruction files:

- `AGENTS.md` — shared instruction template (if missing)

Pi has no project-level instruction file convention, so no pointer file is created.

## Verified on this machine

**Verified on this machine, 2026-06-01.**

Concrete observations from this machine:

- **Binary:** `$(npm prefix -g)/bin/pi` (npm-installed, raw).
- **Wrapper script:** `~/.pi/agent/pi-wrapper.sh`. Fetches LiteLLM key via `/usr/local/bin/corp-credential-helper.sh`, exports `ANTHROPIC_API_KEY` and `LITELLM_API_KEY`, sets `ANTHROPIC_DEFAULT_OPUS_MODEL=claude-opus-4-7` and `ANTHROPIC_CUSTOM_HEADERS="x-user-tag: team-a"`. Injects `--provider anthropic --model claude-opus-4-7` only when neither `--model` nor `--provider` is present in the args, then `exec pi "$@"`.
- **Interactive entry point:** `pi()` zsh function in `~/.zshrc`, calling `pi-wrapper.sh "$@"`.
- **Provider config:** `~/.pi/agent/models.json` declares one provider, `anthropic`, named "Anthropic (LiteLLM proxy)", with:
  - `baseUrl: https://litellm.corp.example`
  - `api: openai-completions` (an OpenAI-compatible API surface routed through LiteLLM to Anthropic)
  - `apiKey: $ANTHROPIC_API_KEY` (env-var substitution at runtime)
  - Four model IDs: `claude-opus-4-7`, `claude-opus-4-6`, `claude-sonnet-4-6`, `claude-haiku-4-5`
  - Bare model IDs (no `anthropic/` prefix), differing from the separate note's generic example.
- **Credential helper:** `/usr/local/bin/corp-credential-helper.sh` (root-owned, executable, ~5.9KB). Implementation details out of scope; treated as opaque dependency.
- **Settings:** `~/.pi/agent/settings.json` records last-seen pi version (`0.78.0`), theme, and one installed package (`https://github.com/obra/superpowers`).

### Documented gotcha (pi-wt-specific)

`pi-wt` is a shim for the Go `wt` binary, which resolves `pi` by PATH lookup. It never sees a zsh `pi()` function, so it finds the raw npm binary, not the wrapper. The result: pi launches without LiteLLM credentials and reports "No models available."

wt does not auto-detect `~/.pi/agent/pi-wrapper.sh`; the sibling spec [`2026-06-01-pi-wt-litellm-wrapper-design.md`](../superpowers/specs/2026-06-01-pi-wt-litellm-wrapper-design.md) proposes that and is not implemented. To launch pi through a wrapper, declare it as a `wrapper` profile for pi in `profiles.toml` (see [profiles.md](profiles.md)). A profile applies only when `profiles.toml` has `enabled` on and the launched model is a non-native model the profile matches. A `pi/native` launch never gets a profile: it always runs the `pi` found on PATH.

### Background context (provider system)

pi's provider system is provider-agnostic: any provider declared in `models.json` (or via an extension that overrides selection) can serve models, as long as its API surface matches one of pi's supported types (`openai-completions`, `anthropic`, etc.). The env-var substitution syntax (`$NAME` in any string field) is resolved at launch. The credential-refresh-on-launch pattern — fetch a fresh key in a wrapper, then `exec pi` — keeps short-lived enterprise credentials working without persisting them to disk.

A separate note describes a generic LiteLLM topology with `localhost:4000` and `anthropic/`-prefixed model IDs. The deployed reality on this machine differs (real gateway URL `https://litellm.corp.example`, bare model IDs). This file records the deployed reality; the separate note remains the broader narrative reference for users with a different LiteLLM topology.
