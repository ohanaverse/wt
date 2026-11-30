# Profiles — notes for `wt/internal/profiles`

Opt-in overlays from `~/.config/agent-wt/profiles.toml` (`profiles.Resolve`), applied on both launch paths and by `wt smoke`; operator reference [docs/wt-agents/profiles.md](../../docs/wt-agents/profiles.md).

- Call the `config_content` cleanup explicitly after the run — `runAgentCmd`'s `os.Exit` skips defers.
- Apply order is env/args → `config_content` (with `config_defaults`) → wrapper; load/validate/apply errors degrade to an unprofiled launch with a warning.

**Slot profiles** (`~/.config/agent-wt/slot-profiles.toml`, hand-editable and written by wt only through `wt profile slots add|set|rm` (`internal/slotedit`: dated backup, validate under a `config.WithFileLock` flock, comment-preserving); [docs/wt-agents/slot-profiles.md](../../docs/wt-agents/slot-profiles.md)) map an agent's model slots to registry models and are pinned with `-M profile/<name>`; claude is the only slot agent. A rule that belongs to one agent goes on that interface and is asked through `profiles.SlotDrivers` (warn-only: `agents.SlotConfigWarner`), never into `internal/profiles` or `internal/catalog`, which do not import `internal/agents` (#418).

**No flag points a claude launch at another LiteLLM** (the LiteLLM url comes only from the proxy pair — the `~/.config/wt-model/` home first, the `[litellm]` table of `config.toml` its read-only fallback). To A/B a proxy setting, run a scratch `litellm --config <scratch>.yaml --port 4001` and start `claude` directly with the env `claudeDriver.BuildSlots` builds, `ANTHROPIC_BASE_URL` at the scratch (`internal/agents/claude_slots.go`: `ANTHROPIC_BASE_URL` / `ANTHROPIC_AUTH_TOKEN` in token mode, per-slot `ANTHROPIC_DEFAULT_*_MODEL` plus `_NAME` in the `--settings` env JSON, `--model`). The scratch config holds the omlx key, so delete it afterwards.

- **A slot profile is its own launch unit; the twins are `launchSlotProfileRemote` (`cmd/wt-session`) and `beginRemoteSlotLaunch` (`slot_flow.go`)**: one catalog read, register every `Distinct()` slot model, start the local one only when `catalog.NeedsStart`, build against the gateway; `TestSlotFlowParity` (both packages, `internal/profiles/testdata/slot_launch_remote_parity.txt`) holds them to the same server calls. `profile slots rm|usage` never open a client.
- **The file's problems are warnings, never a stopped wt** (`slotWarningsRemote`; #418, #419).
- **Fail closed, always the gateway, no file written**: `config_content` travels only in inline `--settings`, the gateway token only in the process env.
- **Automatic profiles are never applied to a slot-profile launch** (`applySlotProfile`, never `applyProfileForLaunch`).
- **A default may be an agent alias** (`SlotCapable.DefaultAlias`, #391): use `SlotCheck.RestSlot()`/`FilledOrder()`, never `Profile.Default`.
- **Read each input file once per command** (`wt profile slots usage`: `usage.AllActivity`; `candidates` makes one request to the model server and reads no file of its own): a second parse re-reads a file that may have changed between them, so a report can mix two generations — and the duplicated I/O buys nothing.

Read [docs/internals/launch-flow.md](../../docs/internals/launch-flow.md#profiles-internalprofiles) before changing profiles, or its [slot-profile section](../../docs/internals/launch-flow.md#slot-profile-launch) before changing a slot-profile launch step.
