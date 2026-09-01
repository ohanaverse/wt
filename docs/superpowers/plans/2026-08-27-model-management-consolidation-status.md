# Model Management Consolidation — Phase Status

**Not an execution plan.** This is a cross-repo status tracker for a
multi-repo effort spanning `the earlier launcher repo` (this repo), `modelman`, and
`local-ai-setup`. Each sub-project below gets its own
brainstorm → spec → plan cycle in the repo it lands in; this doc just
tracks where each one stands so a fresh session doesn't have to
re-derive it from `git log` across three repos.

**Last verified:** 2026-08-28, against `modelman` PR #19 (`033674b`); `uv run pytest -q` = 349 passed, `make check` clean.
Re-verify before trusting stale checkmarks.

## Why this effort exists

Each repo grew its own model/provider metadata model independently:
`wt`'s `config.toml` (Provider/Model/Agent), `modelman`'s `config.yaml` +
`families/*.yaml`, and LiteLLM's `model_list` in `local-ai-setup`. That
causes drift. Model management, per the original framing, has three areas:

1. Provider/model registry across ollama/llama.cpp/omlx/openrouter
2. Which models are exposed via LiteLLM
3. Configuring an agent to use a chosen model

The full scope was too large for one spec, so it's split into sub-projects.

## Sub-project 1 — Shared model registry

Areas 1+2. `modelman` becomes the sole owner of the registry; `wt` becomes
a read-only consumer of it. This is the foundation the other sub-projects
build on.

Spec: `modelman/docs/superpowers/specs/2026-08-27-shared-model-registry-design.md`

| Step | What it does | Status |
|---|---|---|
| Phase 1 | Schema + migration (`registry.py`/`state.py`/`migrate.py`) | ✅ Merged — `modelman` PR #2 (`e880aa6`) |
| Phase 2 PR 1 | Additive `Registry.families()`/`models_by_family()`/`provider_config()` + `modelman.toml` family-display-name overlay; zero consumers changed | ✅ Merged — `modelman` PR #3 (`5959bc0`) |
| Phase 2 PR 2 | `queue.py` `PendingChanges` + `screens/models.py` `ModelScreen` rewritten onto `Registry`/`StateStore` (the big one) | ✅ Merged — `modelman` PR #4 (`e535dc2`) |
| Phase 2 PR 3 | Migrate `FamilyScreen` + `AddFamilyModal`/`EditFamilyModal` off globbing `families/*.yaml` onto `Registry`/`StateStore` | ✅ Merged — `modelman` PR #5 (`9ba6714`, 2026-08-28) |
| Phase 2 PR 4 | Clean up `app.py`'s `--initial-family` path off the legacy manifest; drop `MODELMAN_CONFIG`/`MODELMAN_FAMILY_DIR` env-vars | ✅ Merged — `modelman` PR #6 (`d32390e`) |
| Phase 3 | LiteLLM exposure — `expose`/`unexpose` CLI + TUI `l` key; write/remove `model_list` entries in LiteLLM `config.yaml` | ✅ Merged — `modelman` PR #11 (`2b2d146`, 2026-08-28) |
| Phase 4 | wt consumer — read `registry.toml` read-only, join it in memory with `config.toml`, delete `internal/registry` and the `wt config ollama` subcommand | ✅ Merged — `the earlier launcher repo` PR #94 (`79d620f`, 2026-08-28) |

Phase 2 PR 3 also fixed a live regression: `FamilyScreen` was still
constructing `ModelScreen` with PR 2's removed legacy positional
signature, so every "open family" action was broken at runtime (masked
by tests that were marked skip pending this PR) until it landed.

After Phase 2 PR 4, `modelman` also shipped the provider-reconcile `sync`
work (`modelman` PRs #8/9/10: `sync` discovers/merges and reconciles
configured ollama + llamacpp/omlx models, keyed by model id) — part of
sub-project 1's provider-sync capability, not tracked as a separate row
above.

Side spec (deferred out of Phase 2 PR 2's scope, tracked separately):
`modelman/docs/superpowers/specs/2026-09-02-modelman-add-dialog-simplification.md`
— collapse the 6-field add-model dialog to one HF-paste-style `model`
field. Status: approved in chat, no plan written, not implemented.

**Phase 4 — wt consumer** (in `the earlier launcher repo`) is merged: `wt` reads
`registry.toml` read-only, joins it in memory with its own `config.toml`,
and `internal/registry` + the `wt config ollama` subcommand are deleted.
Spec: `example-repo/docs/superpowers/specs/2026-08-28-wt-registry-consumer-design.md`;
plan: `example-repo/docs/superpowers/plans/2026-08-28-wt-registry-consumer.md`.
Merged as PR #94 (squash `79d620f`) onto this tracker branch, then brought
to `main` via PR #93 (merge commit `1ac5e8b`, 2026-08-28) — `main` has the
full Phase 4 code.
Sub-projects 2 and 3 remain unbrainstormed.

## Sub-project 2 — Benchmark tooling

Formalize `local-ai-setup`'s ad hoc bash scripts (LiteLLM proxy +
benchmarking) into an actual tool.

- **Status:** Implementation merged (`modelman` PR, `local-ai-setup` PR).
- **Spec:** `modelman/docs/superpowers/specs/2026-09-05-modelman-benchmark-design.md`
  (`modelman` PR #14, `1c44ee2`).
- **Plan:** Implemented.
- **Notes:**
  - Lives in `modelman` as a new `benchmark` subcommand.
  - Consumes `registry.toml` + `modelman.toml` for model discovery and
    LiteLLM exposure state.
  - Delegates service isolation to new `local-ai-setup` helpers.
  - Pluggable workloads: `short`, `chat`, `long`, `code`.
  - Results as JSON + Markdown on disk; only a latest-run pointer in
    `modelman.toml`.
  - Old `ornith-1.5-benchmark` and `qwen3.8-benchmark` scripts remain in
    `local-ai-setup` until the new tool is verified; then they can be retired.

`local-ai-setup` has two one-off benchmark runs landing in parallel
(`2026-08-26-ornith-1.5-benchmark`, `2026-08-27-qwen3.8-openrouter-benchmark`)
that use the *existing* ad hoc scripts — that's normal usage, not this
formalization effort. Don't conflate the two when checking status.

## Sub-project 3 — Usage/spend tracking

Reconcile `wt`'s `usage.jsonl`/rotation state with LiteLLM's spend DB.

- **Status:** Implementation merged (`modelman` PR #19, `033674b`).
- **Spec:** `modelman/docs/superpowers/specs/2026-08-28-modelman-usage-design.md`
  (`modelman` PR #17).
- **Plan:** `modelman/docs/superpowers/plans/2026-08-28-modelman-usage.md`
  (`modelman` PR #18).
- **Notes:**
  - New `modelman usage report` subcommand in `src/modelman/usage/`.
  - Read-only: queries `~/.config/litellm/config.yaml` for the Postgres
    DB URL, reads `~/.config/agent-wt/usage.jsonl` + `rotation.state`, and
    prints a Markdown report.
  - Report includes per-model/family WT launch counts (1d/7d/30d), LiteLLM
    request/token/spend totals, reconciliation sections (matched,
    WT-only launches, LiteLLM-only spend), and the last launched model.
  - `psycopg2-binary` added as a dependency.
  - 349 tests pass; `make check` clean.

## Conventions for this effort

- Specs/plans for this consolidation work are **committed to git** in
  whichever repo they land in (not left as untracked PR-comment
  attachments) — an explicit override of this repo's global default, agreed
  with the user when the shared-model-registry spec was written.
- When picking up follow-up work, verify status directly (`git log`,
  `gh pr list --state all`, `find docs/superpowers -type f`) in the repo in
  question rather than trusting this doc's checkmarks without a re-check.
