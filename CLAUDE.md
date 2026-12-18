# CLAUDE.md

Rules and gotchas live here; mechanisms, function lists and step-by-step detail live in [docs/internals/](docs/internals/) (each section names its page; [packages.md](docs/internals/packages.md) lists every file and package).

## What this repo is

The `wt` binary (`cmd/wt-session/`) launches an AI coding agent CLI (claude, codex, copilot, pi, agy, opencode) or a shell command in a chosen worktree, branch, and model. Three launch inputs:

1. **Where** — `--root` (the primary checkout, from anywhere), `--cwd` (the current directory; no git repository needed), `-W <name>` (named worktree; a new name is created and said so, `--new` is a no-op), or the worktree picker (internal/cleanup's rows: the root, the default branch and held rows included, each launchable). Outside a repository `-W` refuses (`not in a git repo`).
2. **What** — `-A <name>`: an LLM agent, or `shell` for a plain command. **Never defaulted**: omitting `-A` always shows the agent/command picker.
3. **Which model** — `-M <provider>/<name>`, filtered by `-T <tags>` / `-F <family>`, or picked (the picker's cursor opens on the `-M` pin, else the row the last launch picked, which is where the `> ` marker sits, else the first row that is not blocked).

`bin/*-wt` are shims that forward to `wt` (`claude-wt` → `wt --agent claude`), so `wt` must be on `$PATH`. All logic lives in Go.

## Working rules

- **Never create a branch or commit in the primary checkout**: work in `.worktrees/` via `wt -W <name>`. The `block-main-commit` hook blocks a commit on any named branch there (a detached HEAD and linked worktrees are allowed). If a session's worktree vanished and you are standing in the root, run `wt restore-root`.
- **A change under `.gitea/`, to `scripts/pre-pr`, `scripts/go-test-sharded`, `scripts/test-gitea-workflow` or the `Makefile` is called out in the PR body** for the maintainer's review: these files define what the gate runs, so a PR that weakens them could turn its own check green.
- **A PR that must leave an issue open** writes `Refs #N`: no `close`/`fix`/`resolve` followed by `#N` anywhere in the body, including a "then close #N" step (the forge scans the whole text).
- **The `wt-repo-cleanup` skill and `wt` are kept in sync.** `.claude/skills/wt-repo-cleanup/` drives `wt worktrees|remove|rescue|restore-root` from any agent, so a change to the command surface, flags, keys, exit codes, JSON shape or verdict/proof wording updates both together. Skills are all named `wt-*` (directory name = frontmatter `name:`; `make lint-skills` checks it).
- **Shell scripts use `#!/bin/bash`** (macOS system bash 3.2, deliberately); `scripts/check-links` is the Python exception. Bash 3.2 mis-parses an unparenthesised `case pat) … esac` inside `$( )`: write `(pat)`.
- **Running test binaries or scripts outside `go test` or a foreground shell**: a `&` job in a bash script starts with SIGINT/SIGQUIT *ignored* and every child inherits that, so a test doing `kill -INT $$` silently does nothing (reset them in the child, as `scripts/go-test-sharded` and `scripts/pre-pr`'s `async` do); give tests stdin `/dev/null` (a test that reads the terminal hangs the run); pass `-test.run=RE` as one token (several `cmd/wt-session` tests call cobra `SetArgs(nil)`, which reads `os.Args[1:]`, so a separate regexp token becomes a positional "model id").

## Installation

`make install` builds `bin/wt-session`, `bin/wt` (the same binary under two names: `wt` for the commands you type, `wt-session` for the session client's name beside `wt-model`; both print `wt <version>`) and `bin/wt-model` (the model server and every host-admin command) and copies them and the shims to `~/.local/bin/` (Go 1.26.7, see `go.mod`; `make help` lists targets). `make test` needs `make install` first — it exercises the installed binary. `make install-all` does this and also installs the `wt-repo-cleanup` skill for each of claude, pi and codex whose command resolves on `PATH` (an absent agent is skipped with a `skipped <agent>: not on PATH` line, not an error); `make install-skills` is just the skill half, `make uninstall-skills` removes all three, and `make test-install-skills` checks it in a scratch `HOME`. `make install-client [PREFIX=DIR] [AGENTS="A B"]` and `install.sh` (`curl -fsSL https://raw.githubusercontent.com/ohanaverse/wt/HEAD/install.sh | bash`) are the repo-less client install for a session machine: `wt`, `wt-session`, the `*-wt` shims and the skill, never `wt-model` ([docs/deployment.md](docs/deployment.md#install-the-wt-client-without-the-repo): flags, `LOCAL_AI_*` variables, the hidden source dir and its refusals, the Go download).

> **macOS codesign.** `make build`/`install` re-seal the ad-hoc signature (`codesign --force --sign -`); a drifted one is rejected by AMFI ("Taskgated Invalid Signature") and SIGKILLs the binary (exit 137).

## Commands

Flags, exit codes and behavior live in the page named on each line.

- `wt worktrees` (alias `wt worktree`) / `wt remove` / `wt rescue` / `wt restore-root` — user-driven cleanup of worktrees, local and remote branches: `worktrees` lists each with a verdict and evidence (a hard stop locks a row `[-]`; `held`, the default branch and an unknown PR only floor it at less sure); `remove` takes only named items that re-check as proven (`--accept-loss` for less sure ones, `--force` uncommitted changes, `-D` an unmerged branch, `--remote` never implied, `--record` prunes `wt rescue` records); `rescue` copies a worktree's local-only work into `rescued/<name>` and a record `refs/wt/rescued/<id>`; `restore-root` moves the root's branch and work into a new worktree and puts the root back on the default branch. Nothing is cleaned up automatically. Exit codes: `worktrees` 0 listed, 1 not classifiable; the others 0 done, 1 could not start, 2 refused/failed, 3 approval missing. JSON contracts `docs/contracts/{cleanup-list,remove-result,rescue-result,restore-root-result}.*` (read the list's `notes` before acting on `rows`). [docs/wt-cleanup.md](docs/wt-cleanup.md), [internal/cleanup/CLAUDE.md](internal/cleanup/CLAUDE.md).
- `wt start <model>` / `wt stop <model>` — start and stop one local model through the `wt-model` server; `wt-model stop <provider>` and `wt-model stop --all` are the host commands, and read client sessions through serve's runtime record to ask before stopping a model in use (`wt stop` given a provider or `--all` only points there, exit 1). A start registers a client session before its job and ends it after, so the server stops the model after its idle grace unless a client session uses it. [docs/wt-start-stop.md](docs/wt-start-stop.md)
- `wt job [ID] [--cancel]` — the model server's queued/running start-stop jobs, one job's steps, or cancel one. [docs/wt-job.md](docs/wt-job.md)
- `wt smoke [model-id] [--tools] [--hops N] [--only a,b] [--subscription]` — one-shot prompt through every agent eligible for a model, over the model server's gateway; it ends its client session and exits (no stop prompt; the server stops a model only it used after the idle grace); a Claude subscription model runs only when named with `--subscription`, claude only. [docs/wt-smoke.md](docs/wt-smoke.md)
- `wt model list --server [--json]` — the model server's catalog as a session sees it; the host registry listing is `wt-model model list [--json]`. [docs/wt-model.md](docs/wt-model.md)
- `wt usage [--since DUR] [--json]` / `wt-model usage [--since DUR] [--json]` — what each gateway alias and each served model handled over a window (1m to 90d, default 1h): the registry's aliases joined with LiteLLM's spend log. `wt usage` asks the model server (`GET /control/v1/usage`; exit 1 without one); `wt-model usage` reads the host directly. `wt stats` is retired (a hidden stub, exit 1). [docs/wt-usage.md](docs/wt-usage.md)
- `wt-model cloud-sync [--only openrouter,ollama] [--dry-run] [--yes --approve-removals DIGEST[,DIGEST]] [--force] [--html FILE]` — refresh OpenRouter prices and mirror ollama.com/pricing into `registry.toml`, ollama and LiteLLM routes. Start with `--dry-run`; exit codes 2–5 say which flow changed nothing and why; removals need approval, and a model added with `wt-model model add` is `source = "manual"` and kept until its source lists it. [docs/wt-cloud-sync.md](docs/wt-cloud-sync.md)
- `wt-model identity list|resolve|add|suggest` — the identity catalog (which registry rows are the same model; keys `identity_name`/`identity_family`, never the registry's `family`); `add` writes only the overlay `~/.config/wt-model/identity.toml`, never the registry or the shipped catalog. `wt-model alias list|show|set|target|apply|rename|rm` — registry `[[aliases]]`: one gateway id for a model or a priority group, served as LiteLLM database rows; an alias's context window is its own `context_window`, else the smallest of its targets' windows, else the default 262144. Start every write with `--dry-run`; exit 3 is approval missing. [docs/wt-model.md](docs/wt-model.md)
- `wt-model profile slots add|set|rm|repoint` / `wt-model profile list|on|off` / `wt-model profile import` — edit `~/.config/wt-model/slot-profiles.toml` and `profiles.toml` on the model host (backup into `backups/`, newest 20; validation against `internal/agentcaps`; comment-preserving). `wt-model serve` serves them at `GET /control/v1/profiles`; a session fetches them at every launch (2s timeout) and caches the last good copy in `~/.config/agent-wt/profiles-cache.json` (native mode reads the local files; `WT_PROFILES=off` skips automatic profiles for a run). On a session the write commands are pointers (exit 1). [docs/wt-agents/slot-profiles.md](docs/wt-agents/slot-profiles.md)
- `wt-model setup [--listen ADDR] [--allow-non-loopback]` — the Setup tab: the `local.wt-model.serve` LaunchAgent, the token file, the LiteLLM pair and the LiteLLM plist actions, each a plan you confirm; the Mode tab of `wt config` chooses how a session reaches a server (`native`/`remote`, or `local` as a pointer). `modelsetup` (admin side, linked only by `wt-model`) does the setup and `modelmode` (session side) the Mode tab's plans; `WT_MODEL_MODE` overrides the stored mode for a run. [docs/wt-model-server.md](docs/wt-model-server.md#wt-model-setup), [docs/litellm-setup.md](docs/litellm-setup.md)
- `wt-model restart [--dry-run] [--yes] [--reload]` — restart the serve LaunchAgent (one kickstart, or a reload when the plist changed), asking when client sessions are live; exit 0/1/2/3. [docs/wt-restart.md](docs/wt-restart.md)
- `wt-model token status|rotate|add|revoke|copy-to|demote-default|restore-default` — the serve token file and named client tokens (one file per name in `<wt-model home>/tokens/`, grants in `index.toml`; `host` is the host-only token). No command prints a token, only a fingerprint; exit 0 done, 1 refused, 2 changed but the server did not confirm, 3 approval missing. [docs/wt-model.md](docs/wt-model.md#wt-model-token), [docs/wt-model-server.md](docs/wt-model-server.md#named-client-tokens)
- `wt version [--json]` / `wt-model version [--json]` — the build (version, commit, built) and, for `wt`, its comparison with the model server's build and compatibility epoch; `wt` prints one stderr line when a launch finds them different (`WT_NO_VERSION_WARN` silences it). [docs/wt-session.md](docs/wt-session.md#wt-version)
- `wt update [--check] [--yes] [--ref REF]` / `wt-model update [--check] [--yes]` — rebuild and reinstall from the checkout the binary was built in, as it stands (no `git pull`; `make install-all`; `wt-model update` then offers `wt-model restart`); only a `make install`/`install-all` build records its checkout, so a client from `make install-client` or `install.sh` updates through `install.sh` after asking. `--check` exits 0 for current and for available alike. Exit 0 done, 1 could not start/check, 2 the update failed, 3 approval missing. `LOCAL_AI_INSTALL_URL`/`LOCAL_AI_HEAD_URL` redirect the two downloads. [docs/wt-update.md](docs/wt-update.md)
- `scripts/update/wt [--pull] [--dry-run] [--check]` — rebuild and reinstall from this checkout through `make install` (no `git pull` unless `--pull`); it prints the `[update:wt] <status> — <detail>` trailer of `scripts/lib/update-common.sh` (exit 0 ok, 1 failed, 3 needs a manual step).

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

`docs/`: [style-guide.md](docs/style-guide.md) (**the CLI and TUI standard for every wt tool** — message prefixes, prompts, exit codes, JSON, layout, keys, look; read it before adding a command, a message or a screen, and cite rule IDs in review), `wt-*.md` command references, `wt-agents/` per-agent reference (`README.md`: LiteLLM routes and post-exit order; `profiles.md`, `slot-profiles.md`), `configuration.md` (which file each part owns: `wt-model` is the only writer of `registry.toml`; `wt` owns `~/.config/agent-wt/config.toml`), `deployment.md` (layouts and the client install), `litellm-setup.md` (the LiteLLM proxy on the model host), `contracts/` (fixtures read by tests, below), `internals/` (code-level notes, one page per topic; the package rules themselves sit in the nested `CLAUDE.md` files listed under "Package notes").

**Guides never embed live model state**: no counts, routing snapshots or "today that's X, Y" inventories in `docs/`. Show the command that reveals the state (`wt-model litellm list`, `wt-model model list`); label captured output as an illustrative or dated example, and write `/Users/user_name` for a home directory.

**`docs/contracts/` holds cross-language fixtures** read by the Go contract tests and by other tools that read wt's output: the cleanup JSON (`cleanup-list`, `remove-result`, `rescue-result`, `restore-root-result`: schemas and samples), `model-api.sample.json` (the wire types of `internal/modelapi`), `model-list.sample.json` and `identity-list.sample.json` (`wt-model model list --json` and `identity list --json`, held by `cmd/wt-model`'s contract tests), `identity-catalog.toml` (byte-equal to `internal/identity/data/identity.toml`, held by a test), `scores.sample.toml` (the scores format, parsed by `internal/scores/contract_test.go`), `registry.sample.toml`/`registry.written.sample.toml`, `process-providers.toml` (the mirror of the process-server specs in `internal/provider/table.go`, held by `internal/config/process_providers_contract_test.go`) and `session-claims.md`. A key added to or renamed in `modelListJSON`/`modelListRow`, a scores format change or a change to a `Process` spec must reach the fixture in the same change.

## Go tests

Every `Test*` has a top-level `//` comment stating **what** it tests and **why** it matters.

- **Test seams are per-call values, not package globals** — pass hooks and inputs where the call happens (`rootmove.Engine.Hooks`, `cleanup.GatherInputs.PRList`/`PRBaseList`, `internal/lifecycle`'s `env` struct), so parallel tests cannot leak stub state into each other. A package-var seam (`var x = realX`, swapped and restored around the test) is the migrating exception, not the rule: convert it to per-call when you touch its package.
- **Tests stay off the developer's machine**: each package's `TestMain` isolates what it reaches — `lifecycle.IsolateProcessesForTest()` (every process family's pidfile, signals, the wired-limit read), `scores.IsolateForTest()` (`WT_SCORES_FILE` at a never-created path: `cmd/wt-model`, `cmd/wt-session`, `internal/modelserver` and `internal/tui`; `internal/agents` calls none, a claude launch reads no scores file), `config.IsolateConfigHomeForTest` (anything reaching `config.Dir()`), `gitenv.IsolateForTest()` (anything that can run git; `TestEveryPackageThatRunsGitIsolatesIt`). The one-P list is guarded the same way: `TestEveryGoroutineWaitingPackageIsInTheSingleP` (internal/gitenv) fails for a package whose tests use `go`, `time.Sleep` or `<-time.After` and that is not in `SINGLE_P_PKGS` in `Makefile`, the list's only home. A new package needs the same; a session path runs against a fake model server (`cmd/wt-session/boundary_test.go` keeps it off the registry and the lifecycle); no test runs `psql`; scratch registries go through `WT_REGISTRY`.
- **Assert on unexported functions directly**; parsing rendered lipgloss output flakes under forced-color ANSI.
- **A test that creates worktrees builds a fresh repo per case** (`t.TempDir()` + `gitInit`): one wrong success leaves `.worktrees/<name>`, and the path-collision error then masks every later case. Use a branch name like `topic`, not `feature`, when a case also needs `feature/<x>` (git forbids a ref that is both a leaf and a directory).
- **A test that depends on filesystem case-sensitivity probes and skips** (write `CaseProbe`, stat `caseprobe`), and asserts on `git for-each-ref` output, never `refExists`: on a case-insensitive volume `show-ref` resolves `Feature/x` through `feature/x`'s ref file and says yes.
- **A test's `WarmupSeconds` must outlast the helper server's first answer.** Each warmup request is capped at the time left in the window, so a 1 s budget on a loaded runner fails on the deadline, not on the response you meant to assert on. Use 3 s or more.
- **The full suite is slow** (`go test ./...` ~10 min: `internal/removal` ~6 min, `rescue` ~3 min, `tui` ~2 min, `cleanup` ~2 min): run it with `run_in_background` or a long timeout, and scope with `-run` while iterating.
- **A renamed function or changed launch note is quoted in prose**: before finishing, `grep -rn <name>` over `CLAUDE.md`, `docs/`, `docs/contracts/` and test comments (comments there still said `holdRoot` after the rename).

Read [docs/internals/testing.md](docs/internals/testing.md) before adding a seam, a `TestMain`, or a test that launches, runs git, starts a model, or touches routes.

```bash
go test ./...
go test ./internal/agents -run TestOpenCodeOllamaPrefix   # one test
go vet ./...
make check   # lint (shellcheck, skill names, links) + shfmt + gofmt -l (the last step of `scripts/pre-pr`); `make format` writes both
make pre-pr  # before a PR: the merge gate in a scratch HOME (below); ARGS=--serial for plain test-all
make test-all   # lint, the install and workflow tests, the sharded-runner tests, build/vet/test and the one-P pass, one after another, real HOME
```

**`make pre-pr` (`scripts/pre-pr`) is the merge gate.** Gitea Actions runs it (`.gitea/workflows/pre-pr.yml`, a fresh macOS VM clone per job) once a runner is set up for this repository; by hand it is the same command, so run it before pushing. It runs the static half (`make lint`, the install and workflow tests, the sharded-runner tests) and the Go half (build, vet, then `scripts/go-test-sharded`: the slow packages split into shards, the multi-P and the `GOMAXPROCS=1` passes together, and every shard must report each test it was given) at the same time, then `make check` and `scripts/check-config-dirs-untouched`, with `HOME` set to a fresh empty directory (go caches and tool paths resolved first) and the `ANTHROPIC_*`/`CLAUDE_CODE_*` variables unset (run from inside Claude Code they fail `wt-session`'s clean-agent-environment tests), so a test that reads or writes the real config home or relies on `~/.gitconfig` fails here as it would on a clean runner; `--keep` keeps the scratch HOME. Exit 0 green, 1 a step failed (named), 2 a tool is missing. `--serial` runs plain `make test-all` one stage after another: use it to rule out a sharding artifact. Add a package to `HEAVY` in `scripts/go-test-sharded` when its tests alone take over a minute; `make test-go-sharded` tests the runner. It takes about 5 minutes, so run it with `run_in_background` and read the exit from the log.

## Go module

The repository root is the module root (`go.mod`: `github.com/ohanaverse/wt`); run `go build ./...` / `go test ./...` from there. Packages are `cmd/wt-session`, `cmd/wt-model` plus `internal/{config,agentcaps,claudelogin,provider,tomlw,candidates,slotedit,profilehome,profileadmin,cloudsync,usage,hoststop,survey,agents,profiles,guard,sessionclaim,rootclaim,worktree,initseed,gitenv,gittest,scratchdir,launchwarn,themes,tui,tuilayout,sessioneditor,modeleditor,catalog,localmodels,modeladmin,identity,scores,windows,lifecycle,litellm,spend,smoke,cleanup,dirtsnap,removal,rescue,rootmove,modelapi,modelclient,tokenfile,tlsfile,tlstest,sessionreg,modeljobs,modelgateway,modelserver,modelsetup,modelping,modelmode,urlrule,editorkit,modeview,cli,usagereport,usageview,exitcode,servestate,depcheck}`.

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

`internal/buildinfo` is the one reading of the stamped build (`Version`, `Commit`, `Built`, `RepoRoot`, `Ref`, set by `-ldflags -X` in `Makefile`), `internal/versioncheck` the one comparison, and `internal/selfupdate` the update (`RunCheckout` for a checkout, `RunClient` for a machine with none): it runs no VCS command, holds no package state and does every effect through `selfupdate.Env`'s per-call funcs. A ref is validated (`ValidRef`) before it reaches a URL or an environment variable. [docs/wt-update.md](docs/wt-update.md).

## Guard, init seeding, sessions

- `internal/guard` manages the `block-main-commit` hook (v2 blocks commits to `main`/`master` anywhere, and commits on any named branch in the primary checkout, where `--absolute-git-dir` equals the physical `--git-common-dir`; a detached HEAD and linked worktrees are allowed; the message names `wt restore-root` and `wt -W <name>`; `Install` is idempotent, appends, and upgrades a v1 hook in place, keeping a preserved tail, which `Check` already reports Installed and `Uninstall` removes; the upgrade prints the same first-install line; `git rev-parse --git-common-dir` covers all worktrees). A first-time install prints `wt: installed the block-main-commit hook (--no-guard to skip)` on stderr on every install path (launch-time and `wt --init`); a hook already present is silent.
- `wt --init` seeds `AGENTS.md` and a pointer file (`cmd/wt-session/main.go`, before any agent-binary requirement); existing files are never overwritten.
- wt launches a fresh agent every time and leaves session handling to the agent (#198, #204): continue with the agent's own flags after `--` (`claude-wt -- --continue`). Why the session lookup stays removed: [docs/internals/launch-flow.md](docs/internals/launch-flow.md#sessions-go).
- Every launch claims the worktree the agent runs in — the root or a linked one — under `<git-common-dir>/wt-sessions/<pid>` (`internal/sessionclaim`), so other launches' warnings name the session (`held`) exactly while the agent runs; the warnings judge the resolved directory, and `-W <root's branch>` launches in the root with the root warning. A claims failure only prints a note. Stale claims (a dead or reused pid) are deleted only by the writers' locked prune and `sessionclaim.Prune` — the latter on the `wt worktrees` list's `F` refresh and a fetch-first `--json`, never on list-open and never with `--no-fetch`; reader scans delete nothing. The launch warnings (`internal/launchwarn`) run through `cmd/wt-session`'s `confirmLaunch` in `RunE` on the resolved directory before `runLaunchPath` — for `--root` (consent for the root warning alone), `-W` (a creation is announced before it exists) and `--cwd` (each also starts a background `gh` lookup that adds `PR #N is merged` when it answers within 1 s, #585) — in `runSmoke` before the model is resolved for `wt smoke --cwd`, and in the TUI at the run commands' commit point (`internal/tui/launchgate.go`'s `launchGate`, which claims the launch's worktree there; a preset path RunE already confirmed is claimed but never asked again — a root launch is asked at most once); one default-yes question (`continue? [Y/n]`) covers every warning on a terminal, and with no terminal the warnings print and the launch proceeds. The root warning is silent when a parent wt session already holds the root *live* (a nested `shell-wt --cwd` under an agent at the root; a stale claim whose pid was recycled does not count — `docs/contracts/session-claims.md`). Where the warnings run and the claim is written and released: [docs/internals/launch-flow.md](docs/internals/launch-flow.md#session-claims-internalsessionclaim-internalrootclaim); the file format a reader needs (the retired repo-cleanup script read it too): [docs/contracts/session-claims.md](docs/contracts/session-claims.md).

## Host-side architecture

- **`wt-model`** (`cmd/wt-model`) — second binary built beside `wt`: `serve` exposes a JSON control API (`/control/v1`) and a streaming gateway to LiteLLM (`/v1`, inference paths only: `modelgateway.InferencePaths`) on one port. A token is always required (mode 0600 file, loopback included) and the gateway swaps it for the LiteLLM key, so run `wt-model litellm set --url URL --api-key KEY` first. It holds every host-admin command (`model`, `alias`, `identity`, `gateway`, `served`, `warm`, `cloud-sync`, `litellm`, `stop`, `restart`, `token`, `setup`); under `wt` the old names only print a pointer and exit 1 (`cmd/wt-session/moved.go`). Wire types `internal/modelapi` (fixture `docs/contracts/model-api.sample.json`). [cmd/wt-model/CLAUDE.md](cmd/wt-model/CLAUDE.md).
- **LiteLLM config `~/.config/litellm/config.yaml` is written only by wt** (`WT_LITELLM_CONFIG` overrides the path, `WT_LITELLM_RESTART_CMD` the restart; `MODELMAN_LITELLM_*` are legacy aliases). The path follows none of `WT_REGISTRY`, `MODELMAN_REGISTRY` and `XDG_CONFIG_HOME`, so wt refuses route writes and dry runs (`litellm.ErrRegistryRedirected`) when the registry is redirected and nothing names config.yaml — **any ad-hoc `wt-model` run against a scratch registry must set `WT_LITELLM_CONFIG` too**, and redirect the wt-model home (`HOME` or `XDG_CONFIG_HOME`) as well.
- **Routing is derived, not stored**: no file marks a model as routed. wt builds the routes from `registry.toml` plus live probes — a cloud model always, a local model while it runs (an ollama model while pulled). Whether a model is routed is `wt-model litellm list` (a host command). A session never builds or reads a route: the model server's start and stop jobs write the routes on its host, and every agent reaches its model through the server's gateway.
- **Scores (`~/.config/local-ai/scores.toml`) are read only host-side**, by `wt-model serve` and `wt-model model list` (`WT_SCORES_FILE`, else `[scoring] file` in the wt-model home's `config.toml`, else that default; [docs/wt-scores.md](docs/wt-scores.md)); an external scorer writes the file and wt never does; sessions get scores from the model server; nothing routes on a score, and a model's served context window is its registry `context_window`, else the default 262144.
- **Process providers** (`internal/provider/table.go`, mirrored in `docs/contracts/process-providers.toml`; change both in one commit): `mtplx` (one model per process, pidfile-tracked, never a LaunchAgent), `rec` (one instance per machine on port 11500, serving only `flint`; its key comes from `rec auth token`), `sushi` (`sushi serve`, one model-less server on port 12345 that loads a pack on the first request naming it; its spawn argv, `--ctx-size 131072 …`, is wt-owned; it has no stop command, so wt signals the verified pid from `/tmp/local-ai-setup-sushi.pid`, `WT_SUSHI_PIDFILE` relocates it; a start whose pack does not fit `iogpu.wired_limit_mb` is refused, and wt never sets that limit) and `mlx_lm_server` (one target+draft pairing per process). `llamacpp` is still a provider row (retired as a backend, never auto-created) so a registry model naming it still resolves. `local_path` artifacts are user-produced and wt never deletes them (`wt-model model rm` prints the path). [docs/internals/local-models.md](docs/internals/local-models.md).

## Package notes (nested CLAUDE.md)

These sections moved, word for word, into a `CLAUDE.md` beside the code. A session loads one only when it works under that directory, so **read the file before changing its package** (a change from outside, e.g. `internal/removal` or `internal/rescue`, still needs the cleanup file). Backticked paths inside them are relative to the repository root:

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
