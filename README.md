# wt

Launch AI coding agent CLIs in git worktrees on the model you pick.

`wt` picks a worktree or branch, an agent and a model, and launches the agent there. The `*-wt` shims are thin wrappers (`claude-wt` is `wt --agent claude`, `shell-wt` is `wt --agent shell`). It also cleans up worktrees and branches you are done with (`wt worktrees`, `wt remove`), always on your say.

`wt-model` is the second binary, the model host: it keeps the model registry, starts and stops local models, manages the LiteLLM routes, and serves all of it over one port (`wt-model serve`: a control API and a gateway to LiteLLM), so agent sessions on the same machine, in a VM or on another machine reach every model through it. A session that needs no model server can launch an agent natively.

macOS is the main platform (LaunchAgents, local MLX backends); the client installs on macOS and Linux.

## Supported agents

| Launcher | Agent | Model picker |
|---|---|---|
| `claude-wt` | Claude Code | Yes |
| `codex-wt` | OpenAI Codex CLI | Yes |
| `copilot-wt` | GitHub Copilot CLI | Yes |
| `opencode-wt` | OpenCode | Yes |
| `pi-wt` | pi-coding-agent | Yes |
| `agy-wt` | Antigravity CLI | No |
| `shell-wt` | Shell command | No |

## Install

**A session machine (the client only):** `wt`, `wt-session`, the `*-wt` shims and the `wt-repo-cleanup` and `wt-manage-slot-profiles` skills for each of claude, pi and codex found on `PATH`, built from source with no checkout:

```bash
curl -fsSL https://raw.githubusercontent.com/ohanaverse/wt/HEAD/install.sh | bash
```

Flags, pinning a ref, and where the source and Go toolchain go: [docs/deployment.md](docs/deployment.md#install-the-wt-client-without-the-repo).

**From a checkout (everything, including `wt-model`):**

```bash
make install      # build bin/wt-session, bin/wt (the same binary) and bin/wt-model; copy them and the shims to ~/.local/bin
make install-all  # make install, then the wt skills (wt-repo-cleanup, wt-manage-slot-profiles) for each of claude, pi and codex on PATH
make install-client [PREFIX=DIR] [AGENTS="A B"]   # the client only, like install.sh
make help         # every target
```

It needs the Go version `go.mod` names. On macOS `make install` re-seals the ad-hoc code signature, which a manual `go build` into `$GOPATH/bin` skips (the kernel then kills the binary on launch, exit 137). The shims `exec wt`, so the installed `wt` must be on `PATH`. `wt update` rebuilds and reinstalls later ([docs/wt-update.md](docs/wt-update.md)).

**The model host** also needs the LiteLLM proxy ([docs/litellm-setup.md](docs/litellm-setup.md)), then `wt-model setup`; a session machine picks its mode with `wt config` ([docs/deployment.md](docs/deployment.md)).

## Quick start

```bash
claude-wt                     # pickers for the worktree, then the model
claude-wt -W my-feature       # that worktree; a new name is created and said so
claude-wt --cwd               # the current directory (no worktree picker; works outside a git repo)
claude-wt -M <provider>/<name>   # pin the model
claude-wt -- --continue       # anything after -- goes to the agent unchanged
wt worktrees                  # what can be cleaned up, with the evidence for each
```

`wt` never resumes a session: pass the agent's own flags after `--` (`claude-wt -- --continue`). Every launcher flag: [docs/wt-agents/README.md](docs/wt-agents/README.md#common-launcher-flags).

## Main guard

Launchers install a `block-main-commit` pre-commit hook in the repository they run in (`wt --init` does too), and say so the first time. It blocks commits to `main`/`master`, and commits on any named branch in the repository's primary checkout; a detached HEAD and linked worktrees are allowed, and the message points to `wt -W <name>` and `wt restore-root`. Bypass it with `git commit --no-verify`, `WT_SKIP_MAIN_BLOCK=1`, or remove it with `<launcher> --no-guard`.

## Documentation

| Topic | Page |
|---|---|
| Sessions, modes and the model server from the client side | [docs/wt-session.md](docs/wt-session.md) |
| `wt config` (agents, mode, themes) | [docs/wt-config.md](docs/wt-config.md) |
| Worktree and branch cleanup (`wt worktrees`, `remove`, `rescue`, `restore-root`) | [docs/wt-cleanup.md](docs/wt-cleanup.md) |
| Starting and stopping local models, jobs, smoke tests, usage | [docs/wt-start-stop.md](docs/wt-start-stop.md), [docs/wt-job.md](docs/wt-job.md), [docs/wt-smoke.md](docs/wt-smoke.md), [docs/wt-usage.md](docs/wt-usage.md) |
| The model server and host commands | [docs/wt-model-server.md](docs/wt-model-server.md), [docs/wt-model.md](docs/wt-model.md), [docs/wt-cloud-sync.md](docs/wt-cloud-sync.md), [docs/wt-restart.md](docs/wt-restart.md), [docs/wt-scores.md](docs/wt-scores.md) |
| Layouts and the client install | [docs/deployment.md](docs/deployment.md) |
| LiteLLM on the model host | [docs/litellm-setup.md](docs/litellm-setup.md) |
| Which file each part owns | [docs/configuration.md](docs/configuration.md) |
| Per-agent notes, profiles and slot profiles | [docs/wt-agents/](docs/wt-agents/README.md) |
| Updating | [docs/wt-update.md](docs/wt-update.md) |
| A walk through launching: shims, pickers, model pins, launch history | [docs/wt-launch-guide.md](docs/wt-launch-guide.md) |
| How wt compares with worktrunk (research snapshot) | [docs/worktrunk-comparison.md](docs/worktrunk-comparison.md) |
| The CLI and TUI style guide | [docs/style-guide.md](docs/style-guide.md) |
| Code-level notes | [docs/internals/](docs/internals/packages.md), [CLAUDE.md](CLAUDE.md) |
| JSON and TOML contracts | [docs/contracts/](docs/contracts/) |
| Release notes | [CHANGELOG.md](CHANGELOG.md) |

## Development

```bash
go build ./... && go vet ./...
go test ./...      # the full suite is slow; scope with -run while iterating
make check         # lint (shellcheck, skills, links) + shell and Go format checks
make pre-pr        # the merge gate, in a scratch HOME (about 5 minutes)
```

`make lint`, `make check` and `make pre-pr` need `shellcheck` (they fail without it) and `python3` (`scripts/check-links`); install `shfmt` too (`brew install shellcheck shfmt`, or through mise: `mise use -g shellcheck shfmt`, with mise's shims or activation on PATH), because the shell-format step prints "skipping" and passes without it. `scripts/pre-pr` also needs `go`, `make` and `git` on PATH.

Every `Test*` function has a top-level comment saying what it tests and why. Contributor rules and gotchas: [CLAUDE.md](CLAUDE.md).

Issue and pull request numbers in the docs, code comments and CHANGELOG that predate this repository (for example `#597`) refer to an earlier, private tracker, not to this repository's issues.

## License

See [LICENSE](LICENSE).
