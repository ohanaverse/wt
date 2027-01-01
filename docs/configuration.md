# Configuration files

Which file each part of wt owns, writes and reads. Paths are the defaults; `XDG_CONFIG_HOME` moves the `~/.config` ones, and the variables named below move single files. Show live state with the commands (`wt-model model list`, `wt-model litellm list`, `wt profile list`); never copy it into a doc.

## Who owns which file

| File | Written by | Read by | What it holds |
|---|---|---|---|
| `~/.config/agent-wt/config.toml` | `wt` (the Agents and Mode tabs of `wt config`); `wt-model setup` for `[model-server]`; you by hand | `wt` (sessions and host commands), `wt-model serve` (the `[litellm]` fallback) | Agents, default tag, `[model-server]` (below), the legacy `[litellm]` url/api_key fallback and the legacy `[launch]` table. No providers or models |
| `~/.config/agent-wt/themes.toml` | `wt config theme set` | `wt` | The active theme ([wt-config.md](wt-config.md)) |
| `~/.config/agent-wt/remote-model-server.token` | the Mode tab (remote, a pasted token), `wt token import` (also what `wt-model token copy-to HOST` runs), or you; mode 0600 | a session on this machine (`token_file` under `[model-server]`) | A remote model server's bearer token |
| `~/.config/agent-wt/usage.jsonl`, `last-picked.state` | `wt`, at each launch | `wt` (the picker's launch columns and `> ` marker, `wt profile slots usage`) | The launch log and the row launched last |
| `~/.config/agent-wt/profiles-cache.json` | `wt`, at each launch with a model server | `wt` | The last good copy of the server's profiles |
| `~/.config/local-ai/registry.toml` | `wt-model` (`model init\|add\|edit\|rm`, `alias …`, `cloud-sync`, the Models and Aliases tabs of `wt-model model`), you by hand for what has no command ([wt-model.md](wt-model.md#what-stays-a-hand-edit-of-registrytoml)) | `wt-model`; `wt worktrees`/`wt remove` (best-effort, to protect model artifacts); other tools read-only | Providers, models and aliases. `WT_REGISTRY` overrides the path |
| `~/.config/local-ai/scores.toml` | an external scorer, never wt | `wt-model serve`, `wt-model model list` (sessions get scores from the server) | Advisory tiers ([wt-scores.md](wt-scores.md)). `WT_SCORES_FILE` overrides the path |
| `~/.config/litellm/config.yaml` | `wt-model` (`litellm sync`, the route syncs of `model …` and `cloud-sync`, the server's start and stop jobs), you for the proxy-only sections | the LiteLLM proxy | `model_list` and `general_settings` ([wt-agents/README.md](wt-agents/README.md#litellm-routes-are-wt-owned)). `WT_LITELLM_CONFIG` overrides the path |
| `~/.config/wt-model/config.toml`, `litellm.key`, `litellm-local.key` | `wt-model litellm set` (or `wt litellm set`), `wt-model setup`, `wt-model litellm local-key create` (the local key); you for `[gateway]`, `[cloud_sync]` and `[scoring]` | `wt-model serve`, `wt-model litellm status` | The LiteLLM proxy pair (url, key file; the key itself only in `litellm.key`, mode 0600; the local key, under which LiteLLM stores no prompts, only in the file `local_key_file` names, `litellm-local.key` by default, mode 0600), and the hand-edited `[gateway]` (TLS, subscription passthrough), `[cloud_sync]` and `[scoring]` tables ([wt-model-server.md](wt-model-server.md)) |
| `~/.config/wt-model/server.token` | `wt-model setup` (local mode), `wt-model token rotate`, or you; mode 0600 | `wt-model serve --token-file`, a session on the same machine | The model server's bearer token |
| `~/.config/wt-model/tokens/` | `wt-model token add\|revoke\|demote-default\|restore-default` | `wt-model serve` (re-read every second) | Named client tokens and their grants ([Named client tokens](wt-model-server.md#named-client-tokens)) |
| `~/.config/wt-model/identity.toml` | `wt-model identity add`, or you | `wt-model` | Your additions to the identity catalog ([wt-model.md](wt-model.md#wt-model-identity)) |
| `~/.config/wt-model/profiles.toml`, `slot-profiles.toml` | `wt-model profile …`, the Profiles and Slot profiles tabs of `wt-model model`, or you (on the model host) | `wt-model serve` (serves them to sessions) | Automatic launch profiles and slot profiles ([wt-agents/profiles.md](wt-agents/profiles.md), [wt-agents/slot-profiles.md](wt-agents/slot-profiles.md)) |
| `~/.config/wt-model/backups/` | `wt-model setup` (a LiteLLM key rotation), `wt-model identity add`, the profile writers | you | Dated copies of the files those commands replaced. A LiteLLM plist backup holds the old master key: remove it once the new key works |
| `~/Library/LaunchAgents/local.wt-model.serve.plist` | `wt-model setup` (local mode); a plist without wt's marker comment is yours and never overwritten | launchd | `wt-model serve` at login ([wt-model-server.md](wt-model-server.md#wt-model-setup)) |
| `~/Library/LaunchAgents/local.litellm.proxy.plist` | you ([litellm-setup.md](litellm-setup.md)), or `wt-model setup` (created when absent; the master key rotated on request) | launchd; wt reads its environment | The LiteLLM proxy on port 4000. `WT_LITELLM_PLIST` overrides the path |

## wt agent launching

A `wt` launch reads no model registry: every model it shows or launches comes from the model server (`wt-model serve`), chosen by the mode under `[model-server]` in `~/.config/agent-wt/config.toml` (below; [wt-session.md](wt-session.md)). One exception reads `~/.config/local-ai/registry.toml` when it exists: `wt worktrees` and `wt remove`, only to protect model artifacts from deletion (a registry that exists but does not load turns that protection off and makes removal refuse). Bare `wt config` edits `config.toml` in two tabs, Agents and Mode ([wt-config.md](wt-config.md)). The model registry is the host's and belongs to `wt-model`: `wt-model model init` creates it and its provider rows, models are added, edited and removed with `wt-model model add|edit|rm` or on the Models tab of `wt-model model` (each syncs the LiteLLM routes itself), and `wt-model setup` sets up a local server on this machine ([wt-model-server.md](wt-model-server.md)).

### Model server setting

`[model-server]` in `~/.config/agent-wt/config.toml` (`mode`, `url`, `token_file`) names the model server a session uses. Two more keys are hand-edited only (the Mode tab keeps them and never sets them): `ca_file`, a certificate file to trust for an `https://` server, and `subscription = true`, this machine's opt-in to sending its own claude.ai login for a Claude subscription model ([wt-session.md](wt-session.md#claude-subscription-header-mode)). It is written by the Mode tab of `wt config` (native, remote, or local as a pointer with the default url and token file) or by `wt-model setup` (which sets up a local server on this machine), each as a plan you confirm, and stays hand-editable. The `wt config` Agents tab's save keeps it as it is. See [wt-session.md](wt-session.md), [wt-config.md](wt-config.md) and the layouts in [deployment.md](deployment.md).

### Exit prompt setting

`[launch] exit_prompt` in `~/.config/agent-wt/config.toml` is a legacy key, tolerated and ignored: the exit prompt it once controlled is removed (nothing is offered when an agent exits; cleanup is user-driven with `wt worktrees` and `wt remove`), no value is validated or consulted, and any value survives wt's saves. A non-empty value prints one note per process:

```
wt: note: config.toml: [launch] exit_prompt is no longer used and is ignored
```

The `wt config` editor neither shows nor writes the `[launch]` table. See [wt-agents/README.md](wt-agents/README.md#post-exit-order).
