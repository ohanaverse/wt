# Deployment: one `wt-model` server, `wt` sessions anywhere

> Use this to: install the `wt` client on a session machine without a checkout, and point it at a model server in one of three layouts: both on one machine, a VM against its host, or two machines.

The model half of wt (`wt-model serve`, the registry, LiteLLM routes, local model start and stop) runs on the machine that owns the models: the model host. Agent sessions (`wt`, also installed as `wt-session`, and the `*-wt` shims) run on the same machine or on others and reach every model through the server. The server itself, its flags, tokens and TLS are in [wt-model-server.md](wt-model-server.md); the session side is [wt-session.md](wt-session.md).

## Prerequisites

- **On the model host**: a full install from a checkout (`make install`: `wt`, `wt-session`, `wt-model` and the shims in `~/.local/bin/`), the LiteLLM proxy ([litellm-setup.md](litellm-setup.md)) and wt-model's LiteLLM pair (`wt-model litellm set --url URL --api-key KEY`; `wt-model serve` refuses to start without it).
- **On a session machine**: the client only, from a checkout (`make install-client`) or without one (below).

## Install the wt client without the repo

`install.sh` downloads a ref's source from GitHub, builds the client and installs it. Its platform check accepts macOS and Linux (arm64 or amd64), and it never prompts:

```bash
curl -fsSL https://raw.githubusercontent.com/ohanaverse/wt/HEAD/install.sh | bash
# with flags:
curl -fsSL https://raw.githubusercontent.com/ohanaverse/wt/HEAD/install.sh | bash -s -- --ref <commit> --prefix ~/bin
# the help text:
curl -fsSL https://raw.githubusercontent.com/ohanaverse/wt/HEAD/install.sh | bash -s -- --help
```

Each flag has a variable; a flag overrides its variable and a variable overrides the default:

| Flag | Variable | Default | Meaning |
|---|---|---|---|
| `--ref REF` | `LOCAL_AI_REF` | `HEAD` | branch, tag or commit sha to install |
| `--prefix DIR` | `LOCAL_AI_PREFIX` | `~/.local/bin` | where `wt`, `wt-session` and the `*-wt` shims go |
| `--src DIR` | `LOCAL_AI_SRC` | `~/.local/share/local-ai-setup` | where the source tree is kept |
| `--agents "A B"` | `LOCAL_AI_AGENTS` | `claude pi codex` | agents to install the `wt-repo-cleanup` and `wt-manage-slot-profiles` skills for (`claude`, `pi`, `codex`); only those found on `PATH` get it |

`LOCAL_AI_TARBALL_URL` replaces the download URL (for tests; `file://` works) and `LOCAL_AI_GO_BASE` the Go download base (default `https://dl.google.com/go`).

**What it installs.** The client only: `wt`, `wt-session`, the `*-wt` shims and the `wt-repo-cleanup` and `wt-manage-slot-profiles` skills for each of claude, pi and codex found on `PATH`. It never installs `wt-model`, LiteLLM or any model backend. The same install from a checkout is `make install-client [PREFIX=DIR] [AGENTS="A B"]`.

**Re-running upgrades in place.** Run the same command again: it replaces the source tree and rebuilds. `HEAD` follows the default branch, so for an unattended or repeatable install pin `LOCAL_AI_REF` (or `--ref`) to a commit. `wt update` does the same for you ([wt-update.md](wt-update.md)).

**Where the source goes.** The source directory is hidden state, marked by a `.local-ai-install` file the installer writes, and replaced on each run, so keep nothing in it. The installer refuses a `--src` that is a git checkout or any non-empty directory it did not create, and it refuses `/`, your home directory and the prefix. The default install directory name `~/.local/share/local-ai-setup` and the `/tmp/local-ai-setup-*` pidfile and log names are historical (wt began in a repository of that name) and are kept so existing installs keep working.

**Go.** The build needs the Go version `go.mod` names. A `go` on `PATH` that is new enough is used. Otherwise the official toolchain is downloaded from `LOCAL_AI_GO_BASE`, checked against its published sha256 and kept in `<src>-toolchain`; a checksum mismatch stops the install. It also needs `curl`, `tar`, `make` and `sha256sum` or `shasum`; on macOS, the Command Line Tools (`xcode-select --install`).

**PATH.** The installer never edits a shell profile, never uses `sudo`, and touches only the prefix, the source directory, the agents' skill directories, `<src>-cache` (Go's caches for the build; safe to delete) and `<src>-toolchain`. When the prefix is not on your `PATH`, it prints the `export PATH=...` line to add. Exit 0 means installed; a failure prints `install.sh: ...` on stderr and exits 1.

**Then point the session at the model server.** Run `wt config` and choose the Mode tab's `remote`, then import the server's token into `~/.config/agent-wt/remote-model-server.token`: run `wt-model token copy-to` on the host ([wt-model.md](wt-model.md#copy-to)), or copy the token file yourself, mode 0600.

## Layouts

`wt-model setup` (on the model host) and the Mode tab of `wt config` (on a session machine) do most of what follows: `wt-model setup`'s `local` makes the token file `~/.config/wt-model/server.token`, installs a `wt-model` LaunchAgent on `127.0.0.1:8787` and writes this machine's `[model-server]` table ([wt-model-server.md](wt-model-server.md#wt-model-setup)); the Mode tab's `remote` writes the table and keeps a copy of the server's token in `~/.config/agent-wt/remote-model-server.token`. The tables below are the same settings by hand. A session with no mode chosen refuses a launch that needs a model.

### Both on one machine

```bash
mkdir -p ~/.config/wt-model; umask 077; head -c 32 /dev/urandom | base64 > ~/.config/wt-model/server.token
wt-model serve --listen 127.0.0.1:8787 --token-file ~/.config/wt-model/server.token
```

```toml
# ~/.config/agent-wt/config.toml
[model-server]
mode = "local"
url = "http://127.0.0.1:8787"
token_file = "~/.config/wt-model/server.token"
```

Loopback needs the token all the same: the server never opens without one.

### A VM sandbox and its host

The agent runs in the VM; the models run on the host. The VM needs one open connection, to the server's listen address, for both control and inference traffic. On the host, listen on an address the VM can reach (the host's VM-facing interface if you can; `wt-model setup --listen 0.0.0.0:8787 --allow-non-loopback` when that address is not fixed, with a firewall restricting the port), then send the VM the token:

```bash
wt-model token copy-to --url http://<host>:8787 <vm>
```

```toml
# ~/.config/agent-wt/config.toml, in the VM (the host's address as the VM sees it)
[model-server]
mode = "remote"
url = "http://<host>:8787"
token_file = "~/.config/agent-wt/remote-model-server.token"
```

### Two machines

The same two halves over a LAN: `wt-model serve` on the model host listening on its LAN address, and a session machine with the token and a `[model-server]` table naming that address (as in the VM layout). Several session machines can use one server at once; each run registers its own client session, and the server stops a local model no client session uses after its idle grace.

To encrypt the hop, or to use a Claude subscription model from another machine, give the server a certificate and point the session at `https://` with a `ca_file` ([Native TLS](wt-model-server.md#native-tls), [Subscription passthrough](wt-model-server.md#subscription-passthrough)). A tunnel that arrives on the model host's loopback (`ssh -L`, `tailscale serve`) works too; see [Where it runs](wt-model-server.md#where-it-runs) for what the server can and cannot check behind one.

**Give each peer a token of its own.** The shared token can stop models and, in header mode, forward a Claude login. `wt-model token add NAME` makes a named token with only the grants you give it, `wt-model token copy-to HOST --name NAME` sends it, and `wt-model token revoke NAME` ends it; `add --local-only` limits a peer to local models ([Named client tokens](wt-model-server.md#named-client-tokens), [wt-model token](wt-model.md#wt-model-token)).

## Verification

```bash
wt-model --version            # on the host
wt-model token status         # on the host: the token file, its fingerprint, whether the running server holds it
wt model list --server        # on a session machine: the server's catalog as this session sees it
```

## Gotchas

- **A session never starts a server and never guesses an address.** With no mode chosen, a `wt` that needs a model refuses (exit 1) instead of falling back to a local server. A plain `wt -A <agent>` launches the agent natively only in native mode ([wt-session.md](wt-session.md#native-launch-native-mode)).
- **Host commands run on the host.** `wt-model model …`, `wt-model cloud-sync` and `wt-model litellm …` read and write `registry.toml` and `config.yaml` on the machine they run on.
- **The token is the whole boundary.** It travels to each session machine and into the launched agent's environment; keep the file 0600 and rotate it (`wt-model token rotate`) when a machine that held it goes away.
