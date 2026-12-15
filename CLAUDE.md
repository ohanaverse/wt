# CLAUDE.md

Rules and gotchas live here; mechanisms, function lists and step-by-step detail live in [docs/internals/](docs/internals/) (each section names its page; [packages.md](docs/internals/packages.md) lists every file and package).

## What this repo is

The `wt` binary (`cmd/wt-session/`) launches an AI coding agent CLI (claude, codex, copilot, pi, agy, opencode) or a shell command in a chosen worktree, branch, and model. Three launch inputs:

1. **Where** — `--root` (the primary checkout, from anywhere), `--cwd` (the current directory; no git repository needed), `-W <name>` (named worktree; a new name is created and said so, `--new` is a no-op), or the worktree picker (internal/cleanup's rows: the root, the default branch and held rows included, each launchable). Outside a repository `-W` refuses (`not in a git repo`).
2. **What** — `-A <name>`: an LLM agent, or `shell` for a plain command. **Never defaulted**: omitting `-A` always shows the agent/command picker.
3. **Which model** — `-M <provider>/<name>`, filtered by `-T <tags>` / `-F <family>`, or picked (the picker's cursor opens on the `-M` pin, else the row the last launch picked, which is where the `> ` marker sits, else the first row that is not blocked).

`bin/*-wt` are shims that forward to `wt` (`claude-wt` → `wt --agent claude`), so `wt` must be on `$PATH`. All logic lives in Go.

## Installation

`make install` builds `bin/wt-session`, `bin/wt` (the same binary under two names: `wt` for the commands you type, `wt-session` for the session client's name beside `wt-model`; both print `wt <version>`) and `bin/wt-model` (the model server and every host-admin command) and copies them and the shims to `~/.local/bin/` (Go 1.26.7, see `go.mod`; `make help` lists targets). `make test` needs `make install` first — it exercises the installed binary. From the repo root, `make install-all` does this and also installs the `wt-repo-cleanup` skill for each of claude, pi and codex found on `PATH`.

> **macOS codesign.** `make build`/`install` re-seal the ad-hoc signature (`codesign --force --sign -`); a drifted one is rejected by AMFI ("Taskgated Invalid Signature") and SIGKILLs the binary (exit 137).

## Key flags

Any combination of `-W`, `-A`, `-M`, `-T`, `-F` is valid; missing flags come from pickers or defaults. The agent is never defaulted.

| Flag | Effect |
|---|---|
| `-W <name>`, `--worktree <name>` | Use the worktree for `<name>`; skip the worktree picker. An existing worktree is reused with no question of its own (one `launching in …` line when nothing warns). A name that creates anything is announced first by its creation line, one shape per case: `creating branch <b> and worktree <p>` (a new branch), `creating worktree <p> for branch <b>` (a worktree for an existing branch), `creating worktree <p> for branch <b> tracking <r>` (a local branch tracking a remote-tracking name). The one launch question is asked before it only when a warning also applies (on a terminal). The root's own branch names the root and launches there with the root warning |
| `--new` | Accepted and ignored: a name that matches nothing is created and said so either way (kept for old scripts). A usage error without `-W` or with `--cwd`/`--root`. The picker's "+ New worktree…" prompt never asks |
| `-A <name>`, `--agent <name>` | Pin the agent or `shell`; never defaulted |
| `-M <id>`, `--model <id>` | Pin model as `<provider>/<name>`: cloud or running → launch; a non-running local starts; a blocked model errors with that row's reason. Without `-A`, the agent is prompted first. `-M profile/<name>` pins a slot profile |
| `--replace` | With `-M`, start the model even if it means stopping a running one (same provider only) |
| `--others=keep\|stop` | Answer without asking when a start loads a model beside other providers' models (picker: `-M` row only). Unset: ask; with no TTY keep them and warn once (#412) |
| `-T <tags>`, `--tags <tags>` | Filter models by tag (comma-delimited, OR) |
| `-F <family>`, `--family <family>` | Filter models by family (comma-delimited, OR) |
| `--root` | Launch in the repository's primary checkout, found from anywhere (a linked worktree or subdirectory too); the flag consents to the root warning, which is then not shown (any other warning still asks). Exclusive with `--cwd` and `-W`; refuses outside a repository and in a bare one |
| `--cwd` | Launch in the current directory, repository or not. Standing in the repository root it warns and proceeds, terminal or not (a terminal with any warning is asked the one launch question first). Takes no value: a first argument before `--` naming an existing directory is refused (#392) unless `shell`'s first word is a bare name on `$PATH` |
| `--yolo` | Prepend the agent's skip-permissions flag |
| `--init` / `--check-guard` / `--no-guard` | Seed AGENTS.md + pointer files then exit / check / remove the `block-main-commit` guard |

## Passthrough args

Extra args forward to the launched agent; `--` is required when any argument begins with a dash. Agents append them to the command; `shell` (`ArgSetter`) takes them as argv (`d.args[0]` = binary).

```bash
claude-wt -W feat -- --verbose  # → claude --model X --verbose
shell-wt -W test -- npm test    # → exec npm test in .worktrees/test
```

## Post-exit flow

After the launched subprocess exits, the TUI and non-TUI paths run the same fixed sequence — [docs/wt-agents/README.md#post-exit-order](docs/wt-agents/README.md#post-exit-order). Change both paths together.

- The client session ends first (`runTail.End`, the TUI's `exitTail.end`); there is no stop picker (the model server stops an idle model after its grace; `survey.Picker`, `ReleaseSession` and `internal/refcount` were deleted with Task 19). The summary line (`agents.Summary`) never affects the exit code.
- **wt exits with the agent's status on both paths, after the whole tail** (#412): non-TUI `os.Exit(ee.ExitCode())`; TUI `tui.Run` returns the error and `runTUI` makes an `exitcode.New(code, err, quiet)` error. **Never `os.Exit` inside `internal/tui`.**
- A batch of host stops (`wt-model stop <provider>`/`--all`) costs one LiteLLM restart and one ollama wait (#379, #142); a stop ollama accepted and still lists at the bound is `*lifecycle.StillFinishingError`, not a failure.
- A slot-profile session's tail is end → summary (no survey, no price notice).
- **There is no post-exit prompt.** `internal/exitprompt` (its `Offer`) is **deleted** (Task 304): nothing is asked when the agent exits and an untouched session worktree is never offered for removal — cleanup is user-driven (`wt worktrees`, `wt remove`). The agent's exit status (above) is the tail's only outcome. A `[launch] exit_prompt` key is tolerated and ignored (`config.LaunchState` round-trips it; no value is validated or consulted) and a non-empty value prints one note per process: `wt: note: config.toml: [launch] exit_prompt is no longer used and is ignored`.

Read [docs/internals/launch-flow.md](docs/internals/launch-flow.md) before changing the summary line, the stale-pricing notice, the survey, session handling, or profiles.

## Session survey (Go)

**The survey is switched off** (`survey.Enabled = false`, #136); the code is kept and tested, and nothing reads `survey.jsonl` now (`wt stats`, which reported the stored answers, is retired). Keep `drainTTYInput` after the last question. [Details](docs/internals/launch-flow.md#session-survey-go).

## Docs

`docs/`: [style-guide.md](docs/style-guide.md) (**the CLI and TUI standard for every wt tool** — message prefixes, prompts, exit codes, JSON, layout, keys, look; read it before adding a command, a message or a screen, and cite rule IDs in review), `wt-*.md` command references, `wt-agents/` per-agent reference (`README.md`: LiteLLM routes and post-exit order; `profiles.md`, `slot-profiles.md`), `configuration.md`, `internals/` (code-level notes, one page per topic; the package rules themselves sit in the nested `CLAUDE.md` files listed under "Package notes"). Design specs and plans live in `../docs/superpowers/`. `../CLAUDE.md`: monorepo commands and config ownership (the module's `wt-model` is the only writer of `registry.toml`; `wt` owns `~/.config/agent-wt/config.toml`).

## Go tests

Every `Test*` has a top-level `//` comment stating **what** it tests and **why** it matters.

- **Test seams are per-call values, not package globals** — pass hooks and inputs where the call happens (`rootmove.Engine.Hooks`, `cleanup.GatherInputs.PRList`/`PRBaseList`, `internal/lifecycle`'s `env` struct), so parallel tests cannot leak stub state into each other. A package-var seam (`var x = realX`, swapped and restored around the test) is the migrating exception, not the rule: convert it to per-call when you touch its package.
- **Tests stay off the developer's machine**: each package's `TestMain` isolates what it reaches — `lifecycle.IsolateProcessesForTest()` (every process family's pidfile, signals, the wired-limit read), `scores.IsolateForTest()` (`WT_SCORES_FILE` at a never-created path: `cmd/wt-model`, `cmd/wt-session`, `internal/modelserver` and `internal/tui`; `internal/agents` calls none, a claude launch reads no scores file), `config.IsolateConfigHomeForTest` (anything reaching `config.Dir()`), `gitenv.IsolateForTest()` (anything that can run git; `TestEveryPackageThatRunsGitIsolatesIt`). The one-P list is guarded the same way: `TestEveryGoroutineWaitingPackageIsInTheSingleP` (internal/gitenv) fails for a package whose tests use `go`, `time.Sleep` or `<-time.After` and that is not in `SINGLE_P_PKGS` in `wt/Makefile`, the list's only home. A new package needs the same; a session path runs against a fake model server (`cmd/wt-session/boundary_test.go` keeps it off the registry and the lifecycle); no test runs `psql`; scratch registries go through `WT_REGISTRY`.
- **Assert on unexported functions directly**; parsing rendered lipgloss output flakes under forced-color ANSI.
- **A test that creates worktrees builds a fresh repo per case** (`t.TempDir()` + `gitInit`): one wrong success leaves `.worktrees/<name>`, and the path-collision error then masks every later case. Use a branch name like `topic`, not `feature`, when a case also needs `feature/<x>` (git forbids a ref that is both a leaf and a directory).
- **A test that depends on filesystem case-sensitivity probes and skips** (write `CaseProbe`, stat `caseprobe`), and asserts on `git for-each-ref` output, never `refExists`: on a case-insensitive volume `show-ref` resolves `Feature/x` through `feature/x`'s ref file and says yes.
- **A test's `WarmupSeconds` must outlast the helper server's first answer.** Each warmup request is capped at the time left in the window, so a 1 s budget on a loaded runner fails on the deadline, not on the response you meant to assert on. Use 3 s or more.
- **The full suite is slow** (`go test ./...` ~10 min: `internal/removal` ~6 min, `rescue` ~3 min, `tui` ~2 min, `cleanup` ~2 min): run it with `run_in_background` or a long timeout, and scope with `-run` while iterating.
- **A renamed function or changed launch note is quoted in prose**: before finishing, `grep -rn <name>` over `CLAUDE.md`, `docs/`, `../docs/contracts/` and test comments (comments there still said `holdRoot` after the rename).

Read [docs/internals/testing.md](docs/internals/testing.md) before adding a seam, a `TestMain`, or a test that launches, runs git, starts a model, or touches routes.

```bash
go test ./...
go test ./internal/agents -run TestOpenCodeOllamaPrefix   # one test
go vet ./...
make check   # shellcheck, shfmt, gofmt -l (part of `bin/pre-pr`); `make format` writes both
make -C .. pre-pr     # before a PR (the Gitea gate runs this; run it locally first): lint, Python and sharded Go tests (both passes) at once in a scratch HOME + wt check + config-dir check; ARGS=--serial for plain test-all
make -C .. test-all   # root lint + llmbench + modeltiers + wt (+ single-P), real HOME
```

## Go module

Module root is `wt/` (`go.mod`: `github.com/ohanaverse/local-ai-setup/wt`); run `go build ./...` / `go test ./...` from there, not from the monorepo root. Packages are `cmd/wt-session`, `cmd/wt-model` plus `internal/{config,agentcaps,claudelogin,provider,tomlw,candidates,slotedit,profilehome,profileadmin,cloudsync,usage,hoststop,survey,agents,profiles,guard,sessionclaim,rootclaim,worktree,initseed,gitenv,gittest,scratchdir,launchwarn,themes,tui,tuilayout,sessioneditor,modeleditor,catalog,localmodels,modeladmin,identity,scores,windows,lifecycle,litellm,spend,smoke,cleanup,dirtsnap,removal,rescue,rootmove,modelapi,modelclient,tokenfile,tlsfile,tlstest,sessionreg,modeljobs,modelgateway,modelserver,modelsetup,modelping,modelmode,urlrule,editorkit,modeview,cli,usagereport,usageview,exitcode,servestate,depcheck}`.

**Never use the stock `toml.Encoder` on the registry** (`internal/tomlw` reproduces tomli-w's layout). `internal/spend` never takes the connection string as a `psql` argument (#282).

Every file and package in full: [docs/internals/packages.md](docs/internals/packages.md).

## Config (Go)

`~/.config/agent-wt/config.toml` is wt-owned and holds **only Agents, DefaultTag, the `[model-server]` table (`config.ModelServerState`: mode, url, token_file — a session that asks for a model needs it; the `wt config` Mode tab writes it through `modelmode` (native, remote, the local pointer) and `wt-model setup` through `modelsetup`, and it stays hand-editable), the `[litellm]` table (the read-only fallback for the proxy pair the model server reads — the pair lives in the `~/.config/wt-model/` home, written by `wt-model litellm set --url URL --api-key KEY`; `enabled` is ignored) and the `[launch]` table** (`config.LaunchState`; its `exit_prompt` key is tolerated and ignored — parsed and round-tripped by a save, validated and consulted by nothing, and a non-empty value prints one note per process: `wt: note: config.toml: [launch] exit_prompt is no longer used and is ignored`); Providers/Models live in the registry and this file's write path never touches them.

- **Writers go through `(*Config).PatchSave` or `lockedApply`** (flock, re-read fresh, mutate only their own fields); `Save(cfg)` only for a known-fresh `Config`. **Any read-modify-write of a wt-owned file flocks via `config.WithFileLock`** — the one helper (`WithLock` for config.toml, `SetProxy` for the `~/.config/wt-model/` home, `UpdateRegistry` for registry.toml, `slotedit.Apply` for the wt-model home's `profiles.toml` and `slot-profiles.toml`, written only on the host by `wt-model profile`/`wt-model model`, never by a session); a new write path without it can silently lose a concurrent edit.
- **An agent entry holds only its `name`; eligibility is derived** (`catalog.providerEligible`, four clauses: a `claude-subscription` row reaches claude only; agy sees only its own native row; any other native row reaches only the agent named for it; every other row reaches every agent). `[[agents]]` marks an agent as configured and nothing else. `supported_providers` and `default_provider` from an older build are not decoded or written: a file that has them loads, and the next save (Agents tab, Mode tab, `wt-model setup`, or the first load that drops a legacy `[gateway]` block: `Load`'s `lockedApply(migrateConfigSchema)` rewrites the whole file then, and only then) drops them, so a re-saved file cannot be loaded by a build older than the eligibility change (#763, PR 1).
- `wt config` (`internal/sessioneditor`: Agents and Mode tabs) reads no registry (`config.LoadSession`), launches even when `config.toml` fails `ValidateSession`, so the editor can repair it, and its save never writes an agent `LoadSession` synthesized.

Read [docs/internals/config-and-registry.md](docs/internals/config-and-registry.md) before changing config load/save, migrations, the proxy pair (`internal/config/proxyhome.go`), registry loading, catalog membership, or location validation.

## LiteLLM routing state (wt-owned)

Since the flip (Task 18) every session needs a model server, chosen by a **mode** (`modelclient.ResolveMode`: a valid `WT_MODEL_MODE`; else `WT_MODEL_URL` plus a token; else `[model-server] mode`; else any url/token value, read as remote; else unset): a model-needing path with the mode unset refuses with `*modelclient.ModeUnsetError` (`no model server is configured — choose a mode…`, exit 1, naming `wt config` and `WT_MODEL_MODE`), and a local or remote mode missing a setting with `*modelclient.NotConfiguredError`, before anything starts. On a terminal the first model-needing launch with an unset mode opens `wt config` on the Mode tab once (the first-run gate, `app.ensureMode`, run by the RunE pre-flight and the picker; a script gets the refusal), then `wt-model setup` when the tab asked for it (a failed setup is one warning and the gate goes on). Native is a stored or `WT_MODEL_MODE` choice, never a fallback (this reverses #615's "native whenever nothing is configured"; the stray url/token values of an explicit native are ignored, an inline token with one note): in native mode a launch asking for no model (no `-M`/`-T`/`-F`) runs the agent natively (`nativeFallback`, `launchNative`, `agents.NativeModel`, the TUI's nil client; one bare `wt:` line (not a `note:`, style guide M4), `agents.NativeNote`, said after the launch gate in the picker, zero route, no client session, no launch record (`usage.jsonl`, `last-picked.state`), no profile overlay); a half-configured server still refuses; `wt-model`'s commands read the registry (`cmd/wt-model/host.go`); `wt` reads it only best-effort through `app.hostConfig()` (cleanup's protected paths), and session paths read `app.sessionCfg()` (there is no `app.cfg`). The proxy pair (`url`/`api_key`) is host state `wt-model serve` reads — the `~/.config/wt-model/` home first, the `[litellm]` table of `config.toml` its read-only fallback — set with `wt-model litellm set --url URL --api-key KEY` (the `wt litellm set` twin writes the same home) and shown by `wt litellm status`; the table's `enabled` is retired (one note per process, kept on save) and `wt litellm on|off` are hidden stubs exiting 1. Reference: [docs/wt-session.md](docs/wt-session.md).

## Local-model resolution

Every model row wt shows or resolves is built by `localmodels.CatalogRows` from the caller's model list (the registry's models, already filtered by -T/-F where those apply; eligibility of the row for an agent is derived afterwards by `catalog.EligibleWire`, not by this input) plus one live `localmodels.Inventory` snapshot (no stored flag); a session's pickers, the standalone `wt start`/`wt smoke` ones included, show the model server's rows as sent (`catalog.FromWire`); `internal/catalog` owns the `Row` and what a row does. A row's action is **launch** (cloud, or local and running), **start** (local ollama/omlx/omlx-6bit/mtplx/rec/sushi, not running or still loading) or **block**.

- **`config.Provider.Origin` is the one reading of a provider's address** (#348): the probes and the LiteLLM routes use it, and so must any new reader. A test never binds or dials the mtplx default port 8003.
- **`localmodels.ServedIDs` is the one answer to "what is this server serving"** (#201).
- A `-M` pin is looked up among all rows (`catalog.Find`, else `localmodels.MissingReason`, on the model server); without `-M`, the non-TUI path picks only launch rows of the server's catalog — only a pin may start a model.
- **A slot-profile row is not a model row** (`Model` holds only `profile/<name>`, `Row.Profile` the rest): test `r.Profile != nil` before reading any other `Model` field, or launching/starting `Model`. A session resolves profiles against the model server's catalog only (`catalog.ResolveSlotProfileWire`).

Read [docs/internals/local-models.md](docs/internals/local-models.md) before changing row policy, the inventory probes, omlx loaded-state detection, pin resolution, launch history, or `wt start`/`wt stop`.

## Launch history (Go)

Each successful launch, a single model or a slot profile, calls `usage.NewStore().RecordLaunch(agent, id)`: it writes `~/.config/agent-wt/last-picked.state` (the row the picker's `> ` marker sits on) and appends the agent-tagged event to `usage.jsonl` (read by the picker's launch-count columns and `wt profile slots usage`; no report command prints it, `wt stats` is retired). `LastPicked()` reads that file only; the marker and the picker's starting cursor use it (the cursor only when that row is shown, not blocked and offered to this agent). Nothing reads `rotation.state`.

- **The sort order is also the default selection** — the picker's cursor opens on the `-M` pin, else the row the last launch picked (`last-picked.state`, where the `> ` marker sits) when this table shows it and it is not blocked, else the first row of the sorted list that is not blocked (a start row counts; every row blocked, row 0), so changing `sortRows` changes what a first-ever or fallback Enter picks. The marker is plain ASCII `> ` (Unicode misaligns CJK terminals).

Details and pinned tests: [docs/internals/local-models.md](docs/internals/local-models.md#launch-history-go).

## Start/stop (`wt start`, `wt stop`)

`cmd/wt-session/model_cmds.go` (`wt start`, `wt stop <model>`; a provider or `--all` is a pointer) and `cmd/wt-model/stop.go` (`wt-model stop <provider>|--all`); [docs/wt-start-stop.md](docs/wt-start-stop.md); code notes: [docs/internals/local-models.md](docs/internals/local-models.md#startstop-wt-start-wt-stop).

## Version and update

`internal/buildinfo` is the one reading of the stamped build (`Version`, `Commit`, `Built`, `RepoRoot`, `Ref`, set by `-ldflags -X` in `wt/Makefile`), `internal/versioncheck` the one comparison, and `internal/selfupdate` the update (`RunCheckout` for a checkout, `RunClient` for a machine with none): it runs no VCS command, holds no package state and does every effect through `selfupdate.Env`'s per-call funcs. A ref is validated (`ValidRef`) before it reaches a URL or an environment variable. [docs/wt-update.md](docs/wt-update.md).

## Guard, init seeding, sessions

- `internal/guard` manages the `block-main-commit` hook (v2 blocks commits to `main`/`master` anywhere, and commits on any named branch in the primary checkout, where `--absolute-git-dir` equals the physical `--git-common-dir`; a detached HEAD and linked worktrees are allowed; the message names `wt restore-root` and `wt -W <name>`; `Install` is idempotent, appends, and upgrades a v1 hook in place, keeping a preserved tail, which `Check` already reports Installed and `Uninstall` removes; the upgrade prints the same first-install line; `git rev-parse --git-common-dir` covers all worktrees). A first-time install prints `wt: installed the block-main-commit hook (--no-guard to skip)` on stderr on every install path (launch-time and `wt --init`); a hook already present is silent.
- `wt --init` seeds `AGENTS.md` and a pointer file (`cmd/wt-session/main.go`, before any agent-binary requirement); existing files are never overwritten.
- wt launches a fresh agent every time and leaves session handling to the agent (#198, #204): continue with the agent's own flags after `--` (`claude-wt -- --continue`). Why the session lookup stays removed: [docs/internals/launch-flow.md](docs/internals/launch-flow.md#sessions-go).
- Every launch claims the worktree the agent runs in — the root or a linked one — under `<git-common-dir>/wt-sessions/<pid>` (`internal/sessionclaim`), so other launches' warnings name the session (`held`) exactly while the agent runs; the warnings judge the resolved directory, and `-W <root's branch>` launches in the root with the root warning. A claims failure only prints a note. Stale claims (a dead or reused pid) are deleted only by the writers' locked prune and `sessionclaim.Prune` — the latter on the `wt worktrees` list's `F` refresh and a fetch-first `--json`, never on list-open and never with `--no-fetch`; reader scans delete nothing. The launch warnings (`internal/launchwarn`) run through `cmd/wt-session`'s `confirmLaunch` in `RunE` on the resolved directory before `runLaunchPath` — for `--root` (consent for the root warning alone), `-W` (a creation is announced before it exists) and `--cwd` (each also starts a background `gh` lookup that adds `PR #N is merged` when it answers within 1 s, #585) — in `runSmoke` before the model is resolved for `wt smoke --cwd`, and in the TUI at the run commands' commit point (`internal/tui/launchgate.go`'s `launchGate`, which claims the launch's worktree there; a preset path RunE already confirmed is claimed but never asked again — a root launch is asked at most once); one default-yes question (`continue? [Y/n]`) covers every warning on a terminal, and with no terminal the warnings print and the launch proceeds. The root warning is silent when a parent wt session already holds the root *live* (a nested `shell-wt --cwd` under an agent at the root; a stale claim whose pid was recycled does not count — `docs/contracts/session-claims.md`). Where the warnings run and the claim is written and released: [docs/internals/launch-flow.md](docs/internals/launch-flow.md#session-claims-internalsessionclaim-internalrootclaim); the file format a reader needs (the retired repo-cleanup script read it too): [docs/contracts/session-claims.md](../docs/contracts/session-claims.md).

## Package notes (nested CLAUDE.md)

These sections moved, word for word, into a `CLAUDE.md` beside the code. A session loads one only when it works under that directory, so **read the file before changing its package** (a change from outside, e.g. `internal/removal` or `internal/rescue`, still needs the cleanup file). Backticked paths inside them keep their meaning from here: relative to `wt/` unless they start with `../`:

- [`internal/config/CLAUDE.md`](internal/config/CLAUDE.md) — Registry
- [`internal/lifecycle/CLAUDE.md`](internal/lifecycle/CLAUDE.md) — Lifecycle (`internal/lifecycle`)
- [`internal/agents/CLAUDE.md`](internal/agents/CLAUDE.md) — Agents (Go)
- [`internal/profiles/CLAUDE.md`](internal/profiles/CLAUDE.md) — Profiles (`internal/profiles`)
- [`internal/smoke/CLAUDE.md`](internal/smoke/CLAUDE.md) — Smoke test (`wt smoke`)
- [`internal/cloudsync/CLAUDE.md`](internal/cloudsync/CLAUDE.md) — Cloud sync (`wt-model cloud-sync`)
- [`internal/litellm/CLAUDE.md`](internal/litellm/CLAUDE.md) — LiteLLM routes (`wt-model litellm`)
- [`internal/tui/CLAUDE.md`](internal/tui/CLAUDE.md) — TUI (Go)
- [`internal/worktree/CLAUDE.md`](internal/worktree/CLAUDE.md) — Worktree (Go)
- [`internal/cleanup/CLAUDE.md`](internal/cleanup/CLAUDE.md) — Cleanup classifier and removal (`wt worktrees`, alias `wt worktree`; `wt remove`, `wt rescue`, `wt restore-root`)
- [`internal/depcheck/CLAUDE.md`](internal/depcheck/CLAUDE.md) — Import graph ratchet (`internal/depcheck`)
- [`cmd/wt-model/CLAUDE.md`](cmd/wt-model/CLAUDE.md) — wt-model (`cmd/wt-model`); also read it before changing `internal/modelapi` (the wire-type, page and fixture rule), `internal/modeladmin`, `internal/modelserver`, `internal/usagereport`, `internal/identity` or `internal/servestate`, which have no file of their own

## Verification commands

Run the Go test block above before any commit, then exercise the installed binary:

```bash
wt -W my-feature -A claude           # named worktree + launch (a new name is created and said so)
wt-model model list [--json]         # every registry model and local model found, with live status
wt-model cloud-sync --dry-run        # plan a price and ollama-catalog refresh; changes nothing
wt smoke <model-id> [--only claude,codex] [--prompt P] [--timeout 5m] [--json]
make test-agents                     # live agent × model matrix, gateway mode only (needs WT_MODEL_URL and WT_MODEL_TOKEN_FILE)
```

The full command list (`wt-model served`, `wt-model warm`, `wt worktrees`, `wt remove`, `wt-model model add|edit|rm|init`, `wt profile list`, `wt usage`, `wt profile list|show`, `wt start|stop`, `wt-model litellm`, `wt litellm status|set`, …): [docs/internals/testing.md](docs/internals/testing.md#verification-commands).

> Verifying a branch's behavior requires building it first (`D=$(mktemp -d)`, then `go build -o "$D/wt" ./cmd/wt-session` and `go build -o "$D/wt-model" ./cmd/wt-model`) — `~/.local/bin/wt` is whatever was last `make install`ed and may predate the branch.

> **A built wt that must not touch this machine** runs with every path redirected. Any one left out reaches the real file:
>
> ```bash
> env -i PATH="$PATH" HOME="$D/home" WT_REGISTRY="$D/registry.toml" \
>   WT_LITELLM_CONFIG="$D/config.yaml" WT_LITELLM_RESTART_CMD=true \
>   WT_MTPLX_PIDFILE="$D/mtplx.pid" WT_REC_PIDFILE="$D/rec.pid" WT_SUSHI_PIDFILE="$D/sushi.pid" "$D/wt-model" model list
> ```
>
> This redirects files, not servers: a start, stop or probe still reaches whatever answers at the registry's `base_url`s, and `wt-model cloud-sync` still runs the real `ollama`. Nor does it redirect the LaunchAgent: `wt-model setup`, `restart` and `token rotate` address `gui/<uid>/local.wt-model.serve` whatever `HOME` says, unless `WT_MODEL_LABEL=local.wt-model.<name>` names a scratch label (`modelsetup.ResolveLabel`; their plans warn when a redirected or unreadable `HOME` still has the real label, and an `XDG_CONFIG_HOME` away from the default when the agent's plist is not tied to `<it>/wt-model`). The LiteLLM job's label is not redirected and its plist path follows `WT_LITELLM_PLIST`, then `HOME`: a LiteLLM key rotation in a scratch run boots out and bootstraps the real `local.litellm.proxy`, a create bootstraps it (refused when launchd already runs it from another plist), and with only `XDG_CONFIG_HOME` moved (and the agent's plist not tied to it) a rotation restarts the real proxy while the new key lands in the scratch pair; a plan step that touches it carries a note when `HOME`, `XDG_CONFIG_HOME` or the LiteLLM plist path is redirected. Under a scratch label a plist carrying another `Label` makes the setup and restart plans and `s` refuse (`AgentState.LabelMismatch`), and every bootstrap step of the agent re-reads it right before `launchctl bootstrap` (`agentLabelChanged`, #822). The `TestMain`s of `cmd/wt-model` and `cmd/wt-session` (through `lifecycle.IsolateProcessesForTest`) set `WT_SUSHI_PIDFILE`, like every other process family's pidfile variable, to a path that does not exist.
