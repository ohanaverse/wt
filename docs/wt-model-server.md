# `wt-model`

The model server: a second binary, built beside `wt`, that holds the model
side of wt (the registry, the live inventory of local models, start and stop,
the LiteLLM routes) and serves it over HTTP, so an agent session that runs
somewhere else needs no registry of its own. It has `wt-model serve`, the
host-admin commands (`model`, `cloud-sync`, `litellm`, `served`, `warm`,
`stop <provider>|--all`) and `wt-model setup`; [Commands](#commands) lists
them. (This page is the server and its command list; the `wt-model model`
registry commands are on [wt-model.md](wt-model.md).)

```bash
wt-model serve --listen 127.0.0.1:8787 --token-file ~/.config/wt-model/server.token   # loopback, same machine
wt-model serve --listen 0.0.0.0:8787 --token-file ~/.config/wt-model/server.token     # reachable from another host
wt-model serve --listen 127.0.0.1:0 --token-file TOKEN --idle-grace 30m        # the kernel picks the port; the banner prints it
wt-model --version                                                              # wt-model <version>
```

One port carries two surfaces:

- the control API under `/control/v1/`, which lists the models and starts and
  stops local ones for a client;
- the gateway under `/v1/`, a streaming reverse proxy to the LiteLLM proxy
  that `wt-model litellm set --url URL --api-key KEY` configured. It swaps the
  client's token for the LiteLLM key, so that key and every provider key stay
  on the host, and it serves only the inference paths (see
  [Endpoints](#endpoints)).

## Commands

Bare `wt-model` prints its help and exits 0.

| Command | What | Page |
|---|---|---|
| `wt-model serve` | Run the model server: the control API and the gateway on one port | this page ([Flags](#flags)) |
| `wt-model setup [--listen ADDR] [--allow-non-loopback]` | The Setup tab (a TUI): local setup on this machine, the `local.wt-model.serve` LaunchAgent, the token file, the LiteLLM pair and the LiteLLM plist actions; `--allow-non-loopback` lets it listen on `0.0.0.0:<port>` | [below](#wt-model-setup) |
| `wt-model model` | Bare: the Models tab (a TUI) over this host's `registry.toml` | [below](#wt-model-model), [wt-model.md](wt-model.md) |
| `wt-model model init\|list\|add\|edit\|rm` | The registry commands, no terminal needed | [wt-model.md](wt-model.md) |
| `wt-model cloud-sync` | Refresh OpenRouter prices and mirror the ollama cloud catalog | [wt-cloud-sync.md](wt-cloud-sync.md) |
| `wt-model litellm sync\|list\|providers\|status\|set\|restart\|local-key` | The LiteLLM routes (routes in LiteLLM's database when the pair is set and `store_model_in_db` is on, else in `config.yaml`), the proxy pair, the proxy restart, the [local key](#the-local-key) | [wt-agents/README.md](wt-agents/README.md#litellm-routes-are-wt-owned), [Proxy url and key](#proxy-url-and-key) |
| `wt-model usage [--since DUR] [--json]` | What each alias and each served model handled over a window, read from the registry and LiteLLM's spend log directly (serve need not run); `wt usage` shows the same report through this server | [wt-usage.md](wt-usage.md) |
| `wt-model served <provider>` | The model ids a local provider's server is serving now | [wt-start-stop.md](wt-start-stop.md#wt-model-served-provider) |
| `wt-model warm <provider> <model>` | Load a model into a running omlx server with one short request | [wt-start-stop.md](wt-start-stop.md#wt-model-warm-provider-model) |
| `wt-model stop <provider>\|--all` | Stop every running model of a provider, or every local model, asking first about a model client sessions use | [wt-start-stop.md](wt-start-stop.md) |
| `wt-model restart [--dry-run] [--yes] [--reload]` | Restart the serve LaunchAgent: one atomic kickstart, or a reload when the plist changed; asks first when client sessions are live | [wt-restart.md](wt-restart.md) |
| `wt-model token status [--scan-transcripts]` / `wt-model token rotate [--dry-run] [--yes] [--no-restart] [--scan-transcripts]` | Show the token file, whether the running server holds its token, and where copies are; replace the token with a generated one, restart onto it and name the stale copies. Neither prints a token: a fingerprint stands for it | [wt-model.md](wt-model.md#wt-model-token) |
| `wt-model token copy-to [--ssh-config FILE] [--url URL] [--remote-wt PATH] [--dry-run] [--yes] HOST` | Send the token to `wt token import` on HOST over ssh, for a remote client; the token goes on stdin only after HOST's ready line, and only its fingerprint is printed. `--ssh-config FILE` runs `ssh -F FILE` in place of `~/.ssh/config` (a VM's own key and known-hosts file); FILE is trusted like that file, so only one you own and others cannot write is accepted | [wt-model.md](wt-model.md#copy-to) |

`wt-model stop` takes a provider or `--all`, never a model id: given one it
is a usage error (exit 1) naming `wt stop <model>`, the session command that
stops one model through the server.

## Setting it up

The way in is `wt-model setup` (the Setup tab: local or native;
[below](#wt-model-setup)), run on the machine that will serve. Choose `local`
there and its plan writes the token file, wt-model's LiteLLM pair and a LaunchAgent, `local.wt-model.serve`, that
runs `wt-model serve` on a loopback address (`127.0.0.1:8787` unless you name
another) at login; macOS only, and a plist wt did not write (no wt marker
comment) is never overwritten. The tab shows the plan and asks `Apply this
plan? [y/N]` (default no) before anything is written. The LiteLLM proxy
itself is a separate concern: the tab only checks it and offers narrow
actions on its plist ([LiteLLM setup](litellm-setup.md)).

The plan refuses a listen address that is not loopback (`127.0.0.1`,
`localhost` or `::1`): `listen address <addr> is not loopback; use
127.0.0.1:<port>; nothing was changed`. The one exception is an explicit
opt-in for a host whose clients cannot use a fixed address, such as VMs that
reach it on bridges whose address changes per VM and per start:

```bash
wt-model setup --listen 0.0.0.0:8787 --allow-non-loopback
```

It accepts only `0.0.0.0:<port>` and is described under
[`wt-model setup`](#wt-model-setup); everything else the plan writes is the
same, and the url stored for this machine's own sessions stays
`http://127.0.0.1:<port>`.

A session machine chooses `remote` (or `native`) on the Mode tab of
`wt config` ([wt-config.md](wt-config.md), "Mode tab"): `remote` points it at a server on
another machine, and `local` stores the default url and token file and points
at `wt-model setup` (offering to run it when `wt-model` is on `PATH`).

Running `wt-model serve` yourself, as the rest of this page describes, stays
the alternative: a server started by hand on the chosen port is refused by
`wt-model setup`, not adopted, so use one route or the other per port.

### A hand-written LaunchAgent

`wt-model serve` is a foreground process; a LaunchAgent runs it at login. The
usual way is `wt-model setup` (choose `local`), which writes a plist of this
shape (plus a `managed by wt` marker comment), the token file and the
machine's `[model-server]` table for you and loads the agent. The hand-written
file below is the alternative. It has the shape of the file `wt-model setup`
writes for `local` mode (`local.wt-model.serve`, token
`~/.config/wt-model/server.token`); the tab recognises a plist with that label
only when it carries the marker comment, and otherwise reports it as not
managed and never overwrites it, so a hand-made plist is yours to maintain. Use a token file (mode `0600`) that sessions also name
(`token_file` under `[model-server]`, [deployment](deployment.md)); a remote
server's token is a separate file:

```bash
mkdir -p ~/.config/wt-model
umask 077; head -c 32 /dev/urandom | base64 > ~/.config/wt-model/server.token
```

(The same command as [The token file](#the-token-file).) Save as `~/Library/LaunchAgents/local.wt-model.serve.plist`:

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>local.wt-model.serve</string>
    <key>ProgramArguments</key>
    <array>
        <string>/Users/user_name/.local/bin/wt-model</string>
        <string>serve</string>
        <string>--listen</string>
        <string>127.0.0.1:8787</string>
        <string>--token-file</string>
        <string>/Users/user_name/.config/wt-model/server.token</string>
    </array>
    <key>EnvironmentVariables</key>
    <dict>
        <key>PATH</key>
        <string>/Users/user_name/.local/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin</string>
    </dict>
    <key>RunAtLoad</key>
    <true/>
    <key>KeepAlive</key>
    <true/>
    <key>StandardOutPath</key>
    <string>/Users/user_name/.wt-model.log</string>
    <key>StandardErrorPath</key>
    <string>/Users/user_name/.wt-model.err.log</string>
</dict>
</plist>
```

`PATH` must include wherever `ollama`, `omlx`, `mtplx`, `rec` and `sushi`
live, or wt-model cannot start local models. Load it with
`launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/local.wt-model.serve.plist`.
After `wt-model litellm set` or a token change, `wt-model restart` restarts
it, as one `launchctl kickstart -k` of the loaded job: it does not re-read the
plist (`--reload` is refused for a plist wt did not write), so after editing
the file yourself run `launchctl bootout` and `launchctl bootstrap` on it. Do not run a second, hand-started `wt-model` on the same port:
`KeepAlive` would loop on the bind failure. Named client tokens
(`wt-model token add NAME`) need no plist change: `wt-model serve` reads
`~/.config/wt-model/tokens` whether or not the plist names `--token-dir`
([Named client tokens](#named-client-tokens)); the host-only `host` token and
demoting the plist's `--token-file` token (`wt-model token demote-default`)
are in the same section.

This plist carries no "managed by wt" marker, so wt's local-mode setup treats
it as hand-written: it never overwrites it and offers the native or remote
mode instead — remove it yourself (after
`launchctl bootout gui/$(id -u)/local.wt-model.serve`) if you want wt to write
and manage one. The LiteLLM key rotate is the one plan that can go on with the
file as written: it leaves the wt-model serve plist untouched and restarts the
server with `launchctl kickstart -k` (the rotate still reloads LiteLLM and
re-pairs wt-model with the new key), provided the server is loaded and the
plist's `--listen` and `--token-file` match what the rotate would store; an
unloaded server, or a plist wt cannot read back as arguments or that names
another listen or token file, still refuses ([LiteLLM setup](litellm-setup.md)).

## Where it runs

The server runs on the machine that owns the models. Three setups use it the
same way and differ only in `--listen` and in what is allowed to reach it:

- **A VM sandbox to its host.** The agent runs in a VM; the models run on the
  host. Listen on an address the VM can reach (the host's VM-facing interface,
  not every interface if you can avoid it). When that interface's address is
  not fixed (Tart's softnet gives every VM its own network, so the host's
  address differs per VM and per start), listen on `0.0.0.0:<port>` and let
  a firewall (pf) allow the port on the VM bridges and drop it on every other
  interface; `wt-model setup --listen 0.0.0.0:<port> --allow-non-loopback`
  writes that LaunchAgent ([`wt-model setup`](#wt-model-setup)).
- **One machine to another.** The agent runs on a laptop; the models run on a
  workstation. Listen on the workstation's LAN address.
- **The same machine.** Listen on `127.0.0.1`. The token is still required.

By default the server speaks plain HTTP. It can speak TLS itself
([Native TLS](#native-tls)); without it, keep it on a network you trust, or
reach it through a tunnel. Either way the shared token is the only
authenticator: anyone who holds it can use the server, and the gateway's
header mode (a client's own claude.ai login forwarded) is accepted only from
a loopback peer or over a real TLS connection to `wt-model` itself, never
from another machine over plain HTTP. With TLS on a LAN, any holder of the
token can send header-mode requests from anywhere, forwarding whatever login
it carries; the owner-only rule is not something wt can enforce.

Header mode from another machine therefore needs native TLS
([Native TLS](#native-tls)) or a tunnel. A deployment that puts a TLS
terminator in front of `wt-model` instead is judged by how the request
reaches `wt-model`:

- **A terminator on the same host** (`ssh -L`, `tailscale serve`, Caddy or
  cloudflared on the server machine) reaches `wt-model` from `127.0.0.1`, so
  header mode passes (derived from the peer rule, not yet verified until the
  phase 3 live check, #597). Every client of that terminator looks the same,
  host and remote peers alike: see
  [Behind a same-host terminator the peer check is advisory](#behind-a-same-host-terminator-the-peer-check-is-advisory).
- **A terminator on another host that re-encrypts** to `wt-model`'s own TLS
  port arrives over TLS, so it passes (derived, unverified until the same
  live check).
- **A terminator on another host that forwards plain HTTP** is a non-loopback
  peer without TLS, so header mode is refused (`subscription_insecure`).

Forwarding headers (`X-Forwarded-For`, `X-Forwarded-Proto`, `X-Real-IP`,
`Forwarded`) are never read to allow a request, only to refuse one. Any
proto value that is not `https` refuses, on loopback and over TLS alike.
From a loopback peer, a client address that is not loopback refuses unless
a proto indicator is present and every one says `https`. A same-host
plain-HTTP forwarder that adds none of these headers (socat, a Docker or
OrbStack `-p` port, Caddy or nginx without TLS and without forwarding
headers) makes a LAN client look like a loopback peer. wt cannot detect it:
whoever runs such a forwarder vouches for its encryption.

### Behind a same-host terminator the peer check is advisory

With `tailscale serve` (or any terminator on the server machine) in front of
a `wt-model` that listens only on loopback, `wt-model` sees the terminator's
address, `127.0.0.1`, for every client: a tailnet peer cannot be told from
the host itself, so the loopback rule in header mode cannot refuse one. A
forwarding header could still refuse (a non-loopback `X-Forwarded-For`
without an `https` proto indicator, see above), but what Serve adds is not
checked here, and whatever it adds is the same for the host and for a peer.
Treat the check as advisory there. What limits who can send a Claude login through the
server is then:

- the **token**, which every client needs for any request (the bearer token,
  or `x-wt-model-token` in header mode), and
- the **access rules of the network in front of it** (for a tailnet, its
  access grants and which nodes may reach the served port).

So any node that can reach the served port and holds a token with the
header mode can send a
Claude login through header mode, and wt cannot see whose login it is, so
the owner-only rule in [Subscription passthrough](#subscription-passthrough)
is yours to keep. Turning `subscription_passthrough` off closes that,
but it is all-or-nothing: the host's own Claude session uses header mode too,
so a setup that needs the host to keep it while peers cannot send one has no
switch for that. Per-client tokens are the answer to it: give each peer a
named token without `header_mode` ([Named client tokens](#named-client-tokens)),
and a peer's own token is refused in header mode whatever the host switch says.
Until every peer holds one, the shared token still carries the grant.
A listener that serves peers with passthrough off stays an open design question. Identity headers
a terminator may add (Tailscale Serve's `Tailscale-User-Login` and the like)
are not read; they are also reported absent for tagged nodes, which VMs
usually are (unchecked against the Serve docs).

## Flags

`wt-model serve` takes only these flags and has no `--json`.

| Flag | Meaning |
|---|---|
| `--listen ADDR` | Address to listen on, `host:port`. Required; there is no default. Port `0` lets the kernel choose; the banner prints the bound port. |
| `--token-file PATH` | File holding the shared bearer token. Required on every address, loopback included. See [The token file](#the-token-file). |
| `--token-dir PATH` | Directory of named client tokens, one file per name. Default: `tokens` under the wt-model home (`~/.config/wt-model/tokens`), never a directory next to the token file. `--token-dir ""` turns named tokens off. The directory need not exist: the server notices it when it appears. See [Named client tokens](#named-client-tokens). |
| `--idle-grace DUR` | How long a model no live client session uses survives before auto-stop. Default `10m0s`; must be greater than zero. |

## Exit codes

| Code | Meaning |
|---|---|
| 0 | stopped cleanly on SIGINT or SIGTERM |
| 1 | any failure (a bad flag, an unreadable token file, an unconfigured LiteLLM proxy, a `config.toml` in the wt-model home that does not parse, a `[gateway]` TLS pair serve cannot use ([Native TLS](#native-tls)), an address that cannot be bound) |

A failure prints one line on stderr, `wt-model: <message>`, with the way out
last, for example `wt-model: token file PATH is accessible by group or other
(mode 0644); run 'chmod 600 PATH'`. An unconfigured proxy names
`wt-model litellm set --url URL --api-key KEY`.

## The token file

Every request needs the shared bearer token, on every listen address:
the control API starts and stops models and the gateway spends the host's
LiteLLM key, so neither is ever open.

- The path is whatever `--token-file` names. The server reads it once at
  startup. The tab's `local` mode writes `~/.config/wt-model/server.token`
  (unless you name another path); its `remote` mode, given a pasted token,
  writes the client's copy to `~/.config/agent-wt/remote-model-server.token`.
  Both are written 0600, and the tab never deletes a token file.
- The mode must be `0600` or stricter (no group or other bits). A looser mode
  is refused with `chmod 600 PATH`.
- After trimming surrounding whitespace the token must not be empty.
- Create one that nobody else can read:

  ```bash
  mkdir -p ~/.config/wt-model
  umask 077; head -c 32 /dev/urandom | base64 > ~/.config/wt-model/server.token
  ```

- To rotate, run `wt-model token rotate` (`--dry-run` first): it writes a new
  generated token to the same file (the command above, in effect; 0600, the
  old token is kept nowhere), restarts the server onto it, checks that the new
  server accepts it and prints the new fingerprint. It then names the files
  that still hold the old token, and reminds you of the holders no scan can
  see: running agent sessions (relaunch them) and remote clients (they need the
  new token). Give every client the new token with
  `wt-model token copy-to HOST` (ssh runs `wt token import` on HOST; the token
  goes on stdin only after HOST prints `wt-token-import v1 ready`). The old
  token stops working when
  the old process ends. By hand the same steps are: write a new file with the
  command above, `wt-model restart`, and give every client the new token
  (by hand: `remote-model-server.token` in each client's agent-wt config home,
  `~/.config/agent-wt` by default, mode 0600).
  `wt-model token status` says whether the running server holds the file's
  token. Every token command shows a fingerprint (8 hex characters of a
  domain-separated SHA-256), never the token; see
  [wt-model.md](wt-model.md#wt-model-token).

### Named client tokens

The token file above is the token called `default`: it can do everything and
may use the header mode (until you demote it, see
[The `host` token](#the-host-token-and-demoting-default-853)). Besides it, the server accepts one token per file in
a token directory (`--token-dir`, by default `~/.config/wt-model/tokens`,
mode 0700, owned by the user serve runs as), so a peer can hold a token of
its own. A file's name is the token's name (`^[a-z][a-z0-9-]{0,31}$`;
`default` is reserved) and its content is one token, mode 0600, in the same
form as the token file and at least 32 characters. A file name ending in
`.local` makes a [local-only token](#local-only-tokens). A symlink, a file that is
not a regular file, a file owned by someone else or one with a loose mode is
skipped, and so is a directory that is a symlink or that group or other can
write to (the server then keeps only the token file, and says why on stderr).

What a named token may do is its grant, kept in `index.toml` beside the files
(`header_mode`, and `admin`, which allows stopping models and cancelling jobs,
see below). A token with no index entry, or whose entry was written for another
value (its `fp` differs from the file's fingerprint), has no grants. With
`header_mode` off a token works for every ordinary request (the swap mode,
`Authorization: Bearer` or `x-api-key`) and is refused in the header mode
with 403 `subscription_token_scope`, after the 401 for an unknown token and
before the host switch and the peer checks. An optional `[default]` table in `index.toml` (`header_mode` and `admin`, each a
bool, an absent key meaning true; any other key makes the index malformed)
demotes the token file's token: without it `default` has every grant. A
malformed `index.toml` leaves every named token valid and every named token's
grants off (`host` keeps its own; `default` keeps its own too, unless a valid
`host` token exists, in which case it is restricted as well, since the
unreadable index may hold its demotion); the server logs it and goes on. While
the token directory itself cannot be read the server falls back to the token
file alone and `default` has every grant again (a demotion lapses, so the
token file stays a way in), except that a
[local-only](#local-only-tokens) restriction the server has already seen stays.

The name `host` is the host-only token: when `tokens/host` exists the host's own
clients (session counts for `stop` and `restart`, the Setup tab's check, a local
plan's `[model-server] token_file`) authenticate with it instead of the token
file. Its grants are pinned to `header_mode` and `admin` from the file alone, so
an `index.toml` row or a damaged index cannot weaken it. `wt-model token add
host` makes it; it is never sent to a peer (`copy-to --name host` is refused).

The server checks the directory at most once a second (and rebuilds every 30
seconds), so a token added, replaced or removed there takes effect without a
restart. If the directory cannot be read it keeps the last good tokens, with
every named token's grants off, for 60 seconds, then falls back to the token file alone. With
no directory at all it is the single-token server it always was; the token
file's behaviour never changes. An older `wt-model` ignores the directory, so
a named client gets 401 from it.

**What `admin` gates.** Three control calls act on state other clients share:
`POST /control/v1/stop`, `POST /control/v1/jobs/{id}/cancel`, and
`POST /control/v1/start` when its body asks to stop other models
(`allow_replace: true`, or a non-empty `others.stop`; `wt start --replace` and
`--others=stop` send these). A valid named token without the `admin` grant gets
403 `forbidden_scope` on them, before the job is queued; `default` always holds the grant, so `wt-model stop`,
`wt stop` against the host and every existing install behave as before. Every
other call, a plain `start` included, stays open to any valid token, because a peer must be able to start
a model, hold a client session and read the catalog to work at all. That is
exposure, not hidden: any valid token that is not
[local-only](#local-only-tokens) can still read all of `profiles` (which carries
the host's profile env values), `spend` and `usage`, as it could before. A
token without `admin` also cannot stop a model its own session started; the
server stops an idle model after its grace.

`serve.json` records the directory as `token_dir`, and serve prints one line
naming it (`wt-model: named client tokens are read from DIR`) when the
directory exists or the flag was given. `wt-model token add NAME` makes a
token and its grants, `token revoke NAME` removes one and `token status` lists
them with whether the running server accepts each
([wt-model.md](wt-model.md#wt-model-token)); `token rotate --name NAME`
replaces one token's value with its grants kept and `token copy-to HOST --name
NAME` sends it to a client. Writing a token file by hand still works (`umask 077`, same
recipe as above, into the directory) and gives it no grants.

#### Local-only tokens

`wt-model token add NAME --local-only` makes a token that can use local models
only. The server enforces it, so the client needs no change: its pickers list
what the server lists, and `-M` with a cloud model fails as an unknown model.
Every other token works as before.

The token's file is `NAME.local`; its name everywhere else is `NAME`. **The
file name alone is the restriction**, so no edit of `index.toml` lifts it, and
an older `wt-model` refuses the token (401). It never has the header mode, may
have `admin`, and an existing token is not converted: revoke it and add it
again.

- If `NAME` and `NAME.local` both exist, neither is accepted; `token revoke
  NAME` removes both.
- A value held by a `.local` file and by an unrestricted named token (`host`
  included) is accepted for neither. A `.local` file with the token file's value makes
  `default` local-only, without the header mode, until you remove that file or
  run `wt-model token rotate`. For this even a `.local` file the server rejects
  counts (a loose mode, a symlink, a bad name), as long as serve can read it.
- That restriction on `default` lapses when the token directory is removed, or
  cannot be listed when the server starts.
- `host.local` and `default.local` are rejected. Delete such a file by hand.

**What it may use**: a model whose registry `location` is `local`, a local
model found on the host, and an alias whose targets are all local. An ollama
cloud tag (`:cloud`, `-cloud`) is cloud whatever the row says. Anything else is
answered as if it did not exist.

**What it is offered and served** is narrower: only an ollama or omlx model
(`omlx-6bit` included) whose `api_base` is an `http` or `https` address with no
user name and a host of `localhost`, `127.0.0.0/8` or `::1`. Another backend
(mtplx, say) or another address, a LAN one included, is a 404 `unknown_model`:
on the gateway, and on `resolve` and `start`. `catalog`, `candidates` and
`profiles` leave it out.

On the control API:

- `catalog`, `candidates`, `usage` and `spend` hold only those models. There is
  no `pricing` object, and requests logged without a model are left out.
- `profiles` holds only profiles that name no other model, in a slot or in a
  value they set, rewritten without comments. An automatic profile must match
  a local model, provider or location.
- `start` and `stop` of another model are a 404 `unknown_model`. `stop`, jobs,
  sessions, `usage` and `spend` still cover every local model, on any backend. A start that
  would stop a model the token may not use fails with `blocked`. `stop`, job
  cancel and replacing a model still need `admin`. In `others.stop`, every id the
  server offered is accepted; one that is spelled as a local model and cannot be
  stopped with this token is ignored, as one that is not loaded is.
- Jobs for other models are unknown jobs, and a start never shares a job with
  an unrestricted token's. Jobs still run one at a time, so a job can wait
  behind one the client cannot see.
- A client session's other model names are dropped without an error.
- Job errors are fixed texts. When one leaves the reason out it names the job,
  and serve prints the reason on stderr: `wt-model: job ID, reason withheld
  from a local-only token: "..."`.

On the gateway, **whatever is not listed is refused**:

- The paths are `POST /v1/messages`, `/v1/messages/count_tokens`,
  `/v1/chat/completions` and `/v1/responses`, and `GET /v1/models` and
  `/v1/models/{id}`. `/v1/completions`, `/v1/embeddings` and
  `/v1/responses/{id}` are not served.
- The body must be uncompressed JSON. Its fields, tool types and content types
  are fixed lists taken from what the agents send, so **a new agent release can
  be refused until wt adds its new field**. The 403 names the field.
- Images and files must be inline: a URL or a file id is refused. A JSON schema
  may not refer outside itself, or hold both a reference and an `$id`.
- **There is no web search.** A local backend (omlx) runs one itself, which
  would send the conversation off the host, so the search tool is removed from
  the request before it is forwarded, with a `tool_choice` that asks for it; the
  request is not refused. Removed from the request's `tools`, on every path:
  every tool whose type starts
  with `web_search`, and what LiteLLM takes for a search on `/v1/messages`: a
  tool that is untyped or `custom` and has the top-level name `web_search`, with
  or without an `input_schema` (so a `custom` tool of that name on
  `/v1/responses` is removed too), or the name `WebSearch` and no
  `input_schema`. A `function` tool named `web_search` on chat or responses
  stays: the client runs it. A tool nested in a responses `namespace` is not
  removed: only `function` and `custom` are accepted there (a nested search
  type is a 403), so a nested `custom` tool named `web_search` is forwarded.
  The three
  LiteLLM checks behind this, to read again after an upgrade, are
  `is_web_search_tool` (its search callback) and the search tests of its two
  `/v1/messages` adapters, `is_anthropic_web_search_tool` (`adapters`) and
  `_is_web_search_tool` (`responses_adapters`).
- LiteLLM must hold a route for the model, and only routes `wt` would build for
  it. Otherwise the answer is 404 `unknown_model`, also for a local model that
  is not running or not routed (`wt-model litellm list`). A hand-edited
  parameter on a `wt` route, a different `api_base` or a second deployment under
  the same name has the same effect, and serve logs nothing. Run `wt-model
  litellm sync`, or remove the extra deployment.
- While a provider cannot list the models it has (ollama is stopped or does not
  answer in time), a request under its name is a 503 instead, since wt cannot
  tell a local model from one it must not serve. Only a routed model wt can
  confirm without that list is still served: one the registry calls local, on a
  provider other than ollama. A name of a backend the gateway never forwards to
  stays a 404. Other providers' models work. `GET /v1/models` is
  a 503 too when it would leave out a routed local model for that reason; when
  nothing listens on the provider's port, it leaves that provider's models out.
- **A model the agent asks for by itself** (for titles, subagents or background
  tasks) must be local too, or that call is a 404. Give the agent a local model
  for each, for example with a [slot
  profile](wt-agents/slot-profiles.md). `agy` has no models with a local-only
  token, because its only row is its own login.
- LiteLLM's fallbacks do not run. Its error texts are replaced and most of its
  response headers dropped, since both can name other models.
- Headers that are not listed are dropped. Session ids are forwarded as a hash
  of the token's name and the id.
- A body may be 32 MiB and take 60 seconds to arrive (about 4.5 Mbit/s for the
  largest). One token may have 128 MiB arriving at once, all local-only tokens
  together 512 MiB. Bodies already being forwarded are not counted.

##### The local key

LiteLLM stores prompts for the key wt forwards with, so a local-only token's
requests are forwarded with a second key that stores none: make it once with
`wt-model litellm local-key create` (`local-key status` checks it). **The key
needs LiteLLM's database.** The LaunchAgent plist that `wt-model setup` creates
has no `DATABASE_URL`, so a host set up that way cannot create the key, and
local-only tokens stay refused until LiteLLM has a database on this Mac
([LiteLLM setup](litellm-setup.md#5-the-plist)). Every other
token still uses the main key, which never stands in for the local one. The
check fails the main key itself, a key that is blocked, expired or deleted, one
that is in a team, project or organization, one with `aliases`,
`router_settings` or `policies` of its own, or one whose metadata does not set
`store_prompts_in_spend_logs` to `false` or sets `logging`, `guardrails`,
`policies` or `disable_fallbacks: false`. The key's name, `wt-model-local`, is
shared by every `wt-model` host on a proxy, so `create --replace` on one host
invalidates the key the others hold.

**Error text is still stored.** The local key stops LiteLLM storing prompt and
response bodies, not the error of a failed request, and an error text can echo
part of the prompt.

Serve loads and checks the key when it starts and every minute after, and every
5 seconds while the last check left it without a key, so a new
or replaced key needs no restart, and one that stops passing can be used for up
to 75 seconds more: a pass counts for the minute between checks, the 10 seconds
one may take and 5 of slack. While there is no key, it fails the check, or the check cannot
be made (LiteLLM restarting, say), every `POST` of a local-only token is a 503
`local_key_unavailable` with `Retry-After: 5`; `GET /v1/models` still works.
While a local-only token exists, serve prints why when the refusals start and
again when the reason changes (`wt-model: local-only requests are refused:
<reason>`), and one line when the key passes again.

##### What the ping reports

`GET /control/v1/ping` made with a local-only token lists in
`local_protections` what is keeping that token's requests on this Mac. A name is
there only while its protection is in force, so a caller that needs one refuses
to go on without it. Any other token gets no list: none of these apply to it.
The reply gives no reason; serve's stderr does.

- `no_prompt_storage`: the [local key](#the-local-key) passed its last check.
- `no_web_search`: web search is taken out of a request.
- `loopback_backends_only`: a model is served only through a route to a
  loopback address, by a LiteLLM that is itself at one.
- `no_callbacks`: the whole check of LiteLLM passes, so none of the settings
  listed below is set. The name stands for all of them, not for callbacks only.

The list is missing altogether when serve has no way to check (no proxy url and
key). The ping waits at most 1 second for LiteLLM and then leaves
`no_callbacks` out; it uses the same read, up to 5 seconds old, as the requests
are checked with, and that read goes on after the ping has answered. So a
missing name is not final at once: ask again a few times, a second or so apart
(say 5 tries), before giving up. A longer pause can miss the read, which is
kept for 5 seconds from its start, and while a model is being started or stopped
every ping reads anew.

**When every request is a 503.** Some LiteLLM settings could send a local
model's request elsewhere, and while one is set no local-only request is
served. Serve prints why on stderr, at most once a minute: `wt-model:
local-only requests are refused: <reason>`. The settings are:

- any wildcard route;
- `router_settings.default_litellm_params`, whatever it holds;
- `litellm_settings.model_alias_map` or `general_settings.completion_model` in
  `config.yaml`;
- anything that logs, caches or alerts: `litellm_settings.success_callback`,
  `failure_callback`, `callbacks` or `cache`, or `general_settings.alerting`, in
  `config.yaml`; and any callback, alerting destination or active alert the
  running proxy reports, its database's included (`GET /get/config/callbacks`,
  read with the main key; a read that fails or has another shape counts);
- a response cache or a guardrail in the running proxy (`GET
  /health/readiness/details`, `GET /v2/guardrails/list`, on the same terms);
- `litellm_settings.input_callback`, `service_callback` or `guardrails`,
  `guardrails`, `general_settings.pass_through_endpoints`, a proxy variable
  under `environment_variables` with any value but `""` (a null counts), or
  `CONFIG_FILE_PATH` or `LITELLM_CONFIG_BUCKET_NAME` there with any value, in
  `config.yaml`;
- `HTTP_PROXY`, `HTTPS_PROXY` or `ALL_PROXY` (in any case) in the
  `EnvironmentVariables` of LiteLLM's LaunchAgent plist;
- `litellm_settings.api_base`, which replaces a local model's own address, and
  an enabled `litellm_settings.mcp_semantic_tool_filter`;
- debug logging, which prints prompts: `LITELLM_LOG=DEBUG` (any case) in the
  plist or under `environment_variables`; `DEBUG` or `DETAILED_DEBUG` in the
  plist with any value but empty, `0`, `false`, `f`, `no`, `n` or `off`;
  `--debug` or `--detailed_debug` in the plist's command;
  `litellm_settings.set_verbose`, or `router_settings.set_verbose` with
  `debug_level: DEBUG`; `LITELLM_PRINT_STANDARD_LOGGING_PAYLOAD` in the plist
  with any value but empty, or under `environment_variables` with any but `""`
  (a null there counts);
- a LiteLLM database that is not on this Mac, or that cannot be determined.
  `general_settings.database_url` (an `os.environ/NAME` is looked up in the
  plist) or `DATABASE_URL` in the plist (or the `DATABASE_HOST`,
  `DATABASE_USERNAME` and `DATABASE_NAME` set) must name one, and every one
  named, `DIRECT_URL` and `DATABASE_URL_READ_REPLICA` included, must be a
  Postgres url at a loopback address or a unix socket (`?host=/path`). IAM or
  Entra token auth, and a `general_settings.key_management_system` that could
  supply the url, are refused;
- a proxy LaunchAgent wt cannot tie to the LiteLLM url: the port it serves (the
  command's `--port`; without one, `PORT` or 4000 when the command runs
  `litellm` itself) must be the url's port. **A plist that is missing, binary or
  unreadable, a wrapper command with no `--port`, and
  `WT_LITELLM_RESTART_CMD` all refuse**, since neither the port nor the command
  can then be checked;
- a LiteLLM url (`[litellm]`) that is not a loopback address of this host;
- a `config.yaml` wt cannot check: missing, unreadable, not identified, or with
  a duplicate key, anchor, merge key, include or tag;
- a proxy that runs on another config: its LaunchAgent plist names a `--config`
  that is not the file wt checks (`WT_LITELLM_CONFIG`, by default
  `~/.config/litellm/config.yaml`), or sets `CONFIG_FILE_PATH` or
  `LITELLM_CONFIG_BUCKET_NAME`.

`WT_LITELLM_CONFIG` counts only in the environment serve itself runs with, so an
export in your shell does nothing for the LaunchAgent. Add it to
`EnvironmentVariables` in serve's plist
(`~/Library/LaunchAgents/local.wt-model.serve.plist`) and run
`wt-model restart --reload` (a plain restart keeps the old environment). When
`wt-model setup` writes that plist anew, add it again.

**Limits.** The host is trusted with the following; wt does not check it:

- the error text LiteLLM stores for a failed request, which can echo prompt
  text;
- a registry model marked `local` whose server forwards elsewhere;
- LiteLLM's shadow evaluation jobs;
- the macOS system proxy, which LiteLLM falls back to when its environment has
  no proxy variable: setting `NO_PROXY=localhost,127.0.0.1,::1` for LiteLLM
  turns that fallback off;
- proxy, debug or database variables LiteLLM has from elsewhere than its plist
  (`launchctl setenv`, a `.env` file, a wrapper script, say), and what a
  wrapper script adds to the command;
- the database-only forms of `input_callback`, pass-through endpoints,
  `environment_variables`, `litellm_settings.api_base`,
  `mcp_semantic_tool_filter`, `set_verbose` and the other debug settings;
- alerting removed from `config.yaml` without a LiteLLM restart;
- that LiteLLM runs on the `config.yaml` wt checks, when the proxy's LaunchAgent
  plist names no `--config`, and that the process on the port is the one that
  plist starts;
- a loopback database address that forwards to another machine (a tunnel);
- LiteLLM started with `--model`, and a `model_alias_map` or `completion_model`
  set only in its database, or removed from `config.yaml` without a restart;
- LiteLLM callbacks that change the model, and a wildcard in its database that
  matches a single model;
- LiteLLM's `enable_json_schema_validation`: with it on, a client's schema
  `pattern` can stall the proxy.

And it does not cover everything:

- A route changed outside serve (`litellm sync`, `cloud-sync`, `alias apply`, a
  hand edit) can take 5 seconds to be seen.
- omlx chooses what it unloads to make room, so a start can still push out a
  model the token may not use.
- `spend` and `usage` go by LiteLLM's route string, so a cloud model with the
  same string as a local one is counted. So are requests logged without the
  model that answered.
- Live session counts by token name are visible, as to any token.
- A client that switches to a local-only token can still show the profiles it
  cached from the same server when a fetch fails. They give it no access.
- The client machine's own logins and network, and what an agent's tools or a
  web search tool configured in LiteLLM send out, are not restricted.

#### The `host` token and demoting `default` (#853)

By default `default` holds both grants, so a copy of it that leaks (a client
file, a transcript) is an admin, header-mode credential. To change that, give
the host its own token and demote `default`:

- **`host`** is a named token with a reserved role. `wt-model token add host`
  makes it, with both grants always: its entry is pinned, so the server gives
  it `header_mode` and `admin` from its file alone and ignores any `index.toml`
  row for it (a damaged or edited index cannot weaken it). It takes no grant
  flags. The name still passes the ordinary name check; "reserved" means the
  pinned grants and no grant flags.
- **Which readers use it.** With a valid `host` file in the token directory,
  the host-side readers that authenticate as the host use it in place of the
  token file: the session counts behind `stop`, `restart`, `rotate`, `revoke`
  and the alias commands, the Setup tab's health ping, and the local token
  path that `wt-model setup` and the Mode tab's `local` pointer store as
  `[model-server] token_file`. The token directory is the running server's
  (`token_dir` in `serve.json`; a running server whose record names none
  reads no host token), else `tokens/` in the wt-model home (`wt-model setup`
  also reads the plist's `--token-dir`). With no `host` file every reader
  behaves as before. These stay on `default`, on purpose, because they check the file
  serve reads as `default`: `token status` ("server holds this token"), the
  `token rotate` restart verification, and `token copy-to` without `--name`
  (which still sends `default`, with its warning). `copy-to --name host` is
  refused: the host token never leaves this host.
- **The `[default]` table** in `index.toml` holds the grants of `default`:

  ```toml
  [default]
  header_mode = false
  admin = false
  ```

  Each key is a boolean and an absent table or key means `true`, so an
  existing file changes nothing. An unknown key or a non-boolean value makes
  the index malformed. `wt-model token demote-default` and `restore-default`
  write and remove the table (add, revoke and rotate keep it); the server
  reads it with the directory, about once a second.
- **A malformed `index.toml`** leaves every named token's grants off, except
  `host`, whose grants are pinned. `default` becomes restrictive too only when
  a valid `host` file exists (fail closed, since a demotion may have been
  recorded and cannot be read; the host keeps working through `host`). With no
  `host` file `default` keeps both grants, as today.
- **The ping reports it.** `GET /control/v1/ping` carries `token_grants`
  (`header_mode`, `admin`, `local_only`): the grants of the token that made the
  request.
  `demote-default` and `token status` read it; a server that sends none is
  older than this build.

Three things to know before you demote:

1. **A demotion lapses while the token directory cannot be read.** When the
   server gives up on the directory (after the 60 seconds described above) it
   falls back to `default` alone, with full grants (except that a local-only
   restriction already seen stays), so the host is never locked
   out, and the demotion applies again once the directory reads. A symlinked,
   group- or world-writable or unreadable directory therefore restores
   `default`'s power meanwhile; `token status` prints the directory as
   `degraded`.
2. **A hand-deleted `host` file while a demotion is recorded leaves no admin
   token**: `default` is demoted and `host` is gone. The way out is
   `wt-model token restore-default`, which needs no host token. If `index.toml`
   is malformed it refuses; edit or delete the `[default]` table in
   `<token dir>/index.toml` by hand. (`token revoke host` refuses while a
   demotion is recorded or `index.toml` is malformed, so this only happens by
   deleting the file yourself.)
3. **An older `wt-model` server ignores the `[default]` table and the `host`
   pin**: it keeps `default` admin and header-mode. `demote-default` refuses
   against one (the ping carries no `token_grants`); `wt-model restart` onto
   this build first.

The commands and the step-by-step runbook are in
[wt-model.md](wt-model.md#runbook-host-token-and-demoting-default-853) and
[deployment.md](deployment.md).

A client sends the token as `Authorization: Bearer TOKEN`. The gateway also
accepts it as `x-api-key: TOKEN`; when an `Authorization: Bearer` header is
present it is the only credential checked, so a wrong one is refused even
beside a correct `x-api-key`.

Upstream, the gateway also drops every other credential header the client sent
that LiteLLM would take a key from: `x-litellm-api-key` (which LiteLLM prefers
to `Authorization`, so a client that kept it could authenticate with a key of
its own choosing), `api-key`, `x-api-key`, `x-goog-api-key` and
`ocp-apim-subscription-key`. The only credential LiteLLM sees is the host's key
(#692). A host that names its own key header with LiteLLM's
`general_settings.litellm_key_header_name`, which wt never writes, has one
more the gateway does not know; leave it unset.

### Copying the token to a client

`wt-model token copy-to HOST` reads the server's token file on this machine
and sends it to `wt token import` on HOST over ssh. It is the one path that
moves a token to another machine without anyone handling its value.

- **The destination is an allowlist, not a denylist**: `[user@]host` with
  letters, digits, `.`, `_` or `-` (a bracketed IPv6 host too), and neither
  part may start with `-`. The plan prints the destination ssh resolves
  (`ssh -G`'s hostname and user) beside the fingerprint, so a `Host` alias
  that points elsewhere is visible.
- **The host must already be known**: it must be found in `known_hosts`. An
  unknown host is accepted only when a terminal answers ssh's own host-key
  prompt; `--yes` never overrides that, so an agent with `--yes` cannot send
  the token to a machine the user has never connected to. wt adds no
  host-key option of its own and honours the user's ssh config. The name
  looked up is the one ssh verifies the key under: the config's
  `HostKeyAlias`, verbatim, when set, else the resolved host (`[host]:port`
  off port 22). The check means something only while ssh itself verifies
  keys: with `StrictHostKeyChecking no` (or `accept-new` for a new key) in
  the config it proves nothing.
- **`--ssh-config FILE` swaps the config file**: for a host the default
  config does not describe (a VM with its own key, known-hosts file and
  per-start address), copy-to runs `ssh -F FILE` for the real run and for
  the plan's `ssh -G`, and "known" then means found in the files FILE's
  `UserKnownHostsFile` and `GlobalKnownHostsFile` name (a path that is not
  absolute, or has a space, is refused; so is a FILE with an `Include`
  line); without the flag the default config's two settings are searched; the terminal rule above still holds. FILE is trusted like
  `~/.ssh/config`, so it must be a regular file (not a symlink or a
  directory) owned by the user that group and others cannot write, or
  copy-to refuses (exit 1) before ssh starts; only FILE itself is checked,
  not its parent directories. The fixed options below
  follow `-F FILE` and win only for their own keywords: FILE still controls
  the destination, `ProxyCommand`/`ProxyJump`, `Match exec`,
  `KnownHostsCommand`, `StrictHostKeyChecking` and `HostKeyAlias`. The
  token still travels on ssh's stdin only. Example:
  `wt-model token copy-to --ssh-config ./vm.ssh_config --url http://host.vm:8787 vm`.
- **The ssh options and child environment are fixed**: `-T -o RequestTTY=no
  -o RemoteCommand=none -o ClearAllForwardings=yes -o PermitLocalCommand=no`,
  then `--`, HOST and one remote command (`wt token import --handshake`, with
  a single-quoted `--url 'URL'` when given so IPv6 brackets are not a shell
  glob; `--remote-wt PATH` replaces `wt` for a remote whose non-login `PATH`
  lacks `~/.local/bin`). There is no free-form remote command. Before starting
  ssh, copy-to drops every inherited environment entry whose value contains
  the token, so `SendEnv` cannot forward it before the handshake.
- **The handshake comes before the secret**: the token is written to ssh's
  stdin only after HOST prints `wt-token-import v1 ready`. A remote with an
  older `wt`, a shell startup that eats stdin, or any other program never
  prints it, and nothing is sent: ssh is killed and the command says what it
  saw, cleaned.
- **Remote output is relayed cleaned and redacted**: flattened, bounded to a
  few lines, with any occurrence of the token replaced by `[redacted]`.
- `--url` is optional: when the client has a stored url, the import keeps it;
  when it has none and none was passed, the remote import fails before writing
  anything and names the exact rerun. The rerun uses `https://` for a TLS
  server (from its runtime record, or the stopped server's `[gateway]`
  certificate), with `ca_file`/`WT_MODEL_CA_FILE` guidance; it never suggests
  plain http to such a server. A server that listens on loopback only draws a
  warning before anything is sent (a remote client cannot reach it).

Exit codes: `0` sent and imported (or `--dry-run`); `1` could not start (a bad
host, url, `--remote-wt` or `--ssh-config`, an unknown host with no terminal, no ssh, no
usable token file), nothing sent; `2` the handshake never came or the remote
import failed; `3` approval missing or declined.

## Proxy url and key

The pair the gateway forwards to LiteLLM with lives in the `wt-model` config
home: `~/.config/wt-model/config.toml` holds the url and a `key_file`
pointer under `[litellm]`, and the api key itself is in the 0600 file that
names (`litellm.key` when `key_file` is absent). The setup command is
`wt-model litellm set --url URL --api-key KEY` (its `wt litellm set` twin
writes the same home), and `wt-model litellm status` shows the pair as every
reader resolves it — the key is never printed, only masked.

- The key file's mode must be `0600` or stricter (no group or other bits).
  A looser mode is refused with `chmod 600 PATH`.
- The url holds no credentials: `litellm set --url` refuses a url with an `@`
  anywhere in it (exit 1, a fixed message that quotes none of it, nothing
  written); give the key with `--api-key`, and write an `@` a path needs as
  `%40`. A url with an `@` already stored (a hand edit, an older wt) is still
  what the gateway forwards to, but `litellm status`, the Setup tab of
  `wt-model setup` and every error print it only as
  `(hidden: the url contains an @)`, and the tab's LiteLLM checks do not
  request it (they read `not checked: the pair url contains an @`).
- A home that cannot be read (a loose or unreadable key file, a `config.toml`
  that does not parse, a dangling link) is never replaced by the legacy pair.
  Only what uses the pair refuses on it: `wt-model serve` at startup,
  `litellm status|set`, and `wt-model litellm restart` and the slot-profile proxy
  checks. Every other command, and every session, runs as usual.
- The same `config.toml` may hold a `[gateway]` table, which `serve` reads
  once at start: `subscription_passthrough = true` turns on the gateway's
  header mode (off when absent or `false`; any other type is off with one
  `wt-model: warning:` line), and `tls_cert`/`tls_key` turn on
  [Native TLS](#native-tls). `wt-model gateway subscription on|off` writes the
  switch (and `wt-model gateway` shows the table, the Setup tab's `gateway` row
  too, whose `g` key writes the same switch); the TLS pair is hand-edited, and `litellm set` keeps the table as
  written; an older `wt-model litellm set` or `wt litellm set` drops the
  table, which turns the
  mode off at the next `serve` restart (the safe direction) and brings serve
  back on plain HTTP (sessions configured with `https://` then fail at the
  handshake, never in clear).
- The same `config.toml` may hold a `[cloud_sync]` table with one hand-edited
  key, `price_refresh = "6h"`, that turns on the scheduled price refresh
  (off when the key is absent: nothing is fetched unless you ask). The value
  is a duration string from `1h` to `168h` (`"90m"` is too short; `"1d"` is
  not a duration, write `"24h"`). Serve reads it once, at start (restart it
  after an edit), says `wt-model: refreshing OpenRouter prices every 6h0m0s
  (the first in 2m0s)` after its announce line, and then runs the OpenRouter
  flow of `wt-model cloud-sync` on that schedule: the first run two minutes
  after the start, then every interval. A value that is not a string, not a
  duration, or outside the range is off with one `wt-model: warning:` line
  naming the key and what is wrong (never the value). What a run does and
  never does is in [wt-cloud-sync.md](wt-cloud-sync.md#scheduled-price-refresh).
  `litellm set` and `wt-model gateway` keep the table as written.
- The same `config.toml` may hold a `[scoring]` table with one hand-edited
  key, `file = "/Users/user_name/.config/local-ai/scores.toml"`: the scores
  file wt-model reads (a leading `~` is expanded; a relative path is kept as
  written, so under launchd it reads as no scores file). The environment
  variable `WT_SCORES_FILE` overrides it, and with neither set the file is
  `$XDG_CONFIG_HOME/local-ai/scores.toml`, else
  `/Users/user_name/.config/local-ai/scores.toml` (the file's format:
  [wt-scores.md](wt-scores.md)). A value that is not a
  string, or is blank, is ignored with one warning naming the key and the
  type (never the value) and the default file is used; a `scoring` that is
  not a table at all (`scoring = 3`) gets one warning of the same kind. The
  warnings come from `config.ScoringSettings`: `wt-model model list` prints
  each as a `scores:` line on stderr (it reads `[scoring]` on every run, as
  serve does on every request, so an edit needs no restart). `config.ScoringFile`,
  the bare path, drops them, so a caller that can print uses the former.
  Serve prints nothing but tells sessions: while it ignores the setting, the
  scores status they read carries a fixed, path-free problem sentence (see the
  `scores` object below). `litellm set` and
  `wt-model gateway` keep the table as written; an older `wt-model litellm
  set` or `wt litellm set` drops it, as it does `[gateway]`.
- The key is the file's content with surrounding whitespace trimmed. A
  missing or empty key file is no key at all, and `--api-key ""` clears the
  value without deleting the file. wt never deletes the file.
- Create one that nobody else can read (the hand way, beside the setup
  command):

  ```bash
  mkdir -p ~/.config/wt-model
  umask 077; printf %s "$LITELLM_KEY" > ~/.config/wt-model/litellm.key
  ```
- The pair is read once, at startup: a running server keeps the pair it
  started with; restart it after `wt-model litellm set`.
- The same pair is the master key wt's route writes use for LiteLLM's model
  API (#598): with both halves set, a local model's route is a row in
  LiteLLM's database (`/model/new`, id `wt:<model-id>`, `wt_managed`), so a
  start or stop costs no proxy restart; with either half empty every route
  stays in `config.yaml`, as before. This covers the model server's start and
  stop jobs, `wt-model litellm sync` (and its `--dry-run`, which only lists
  the database), the sync after a registry write and `wt-model stop`. The key
  is sent only as the `Authorization` header and never printed.
- `wt-model litellm list` shows where each route lives, in its `STORE`
  column: `file` for a `config.yaml` row, `db` for a wt route in the
  database (`--json`: a `"store"` field per row,
  [`litellm-cli.sample.json`](contracts/litellm-cli.sample.json)).
  The `OWNER` column says `wt` or `hand-written`. When the database cannot be
  listed (the proxy is down, say), one `wt-model: warning: database routes
  not listed (…)` line on stderr says so and the `config.yaml` rows are still
  printed. Illustrative:

  ```text
  ID                           STORE  OWNER
  openrouter/qwen/qwen3.8-27b  file   wt
  ollama/gemma4:9b             db     wt
  ```
- A home `config.toml` with no `[litellm]` table falls back to the legacy
  `[litellm]` table of wt's `~/.config/agent-wt/config.toml` — read-only,
  nothing writes it again. A `wt-model` run that resolves the pair there
  (`wt-model serve` or `wt-model litellm status`) prints one note on
  stderr (illustrative — the path is machine-specific):

  ```text
  wt-model: note: config.toml: [litellm] is a read-only fallback — 'wt-model litellm set' writes /Users/user_name/.config/wt-model/config.toml now
  ```
- While the legacy table holds the pair, the first set (the one that creates
  the home's `[litellm]` table) needs both `--url` and `--api-key`. Nothing
  is copied from the legacy table, so a first set with one flag would leave
  the other unset; it is refused and writes nothing.

Both commands answer `0` done and `1` any failure. A set that wrote the pair
prints `litellm: updated`; a set with no flag is refused with `nothing to
set: pass --url and/or --api-key`.

## Native TLS

`wt-model serve` speaks TLS itself when the wt-model home's `config.toml`
(`~/.config/wt-model/config.toml`) names a PEM certificate and its key under
the same `[gateway]` table (the TLS pair hand-edited), read once at start (there is no
`serve` flag: `wt-model setup` re-renders the LaunchAgent's arguments, so the
table survives a re-render). Absent means plain HTTP, exactly as before.

```toml
[gateway]
tls_cert = "~/.config/wt-model/tls/server.crt"
tls_key  = "~/.config/wt-model/tls/server.key"
```

- **Both or neither, strings only, absolute.** A leading `~` is expanded.
  One key without the other, a value that is not a string, an empty value or
  a relative path refuses the start, never a silent fall back to plain HTTP:
  `wt-model: [gateway] tls_cert and tls_key must be set together`,
  `wt-model: [gateway] tls_cert must be a string`,
  `wt-model: [gateway] tls_key is a relative path: write it as an absolute path or ~/...`
  (a relative path would resolve against serve's working directory, `/`
  under launchd). The same keys in agent-wt's
  `config.toml` are never read; a notice there names the wt-model home.
- **A value must be a path, never the file's contents.** A value holding a
  control character (a pasted PEM spans lines), a `-----BEGIN` armor line or
  `PRIVATE KEY` refuses with `wt-model: [gateway] tls_key must be a path to a
  PEM file, not its contents` (or `tls_cert`), naming the key and nothing of
  the value. A path that could not be printed safely (a control character,
  or longer than 200 bytes) is shown as `<unprintable path>` or
  `<path too long>`.
- **The key file is 0600 or stricter** (the token file's rule): a group or
  other bit refuses with
  `wt-model: [gateway] tls_cert/tls_key: TLS key PATH is accessible by group or other (mode 0644); run chmod 600 PATH`.
- **Everything else that makes the pair unusable refuses the start** with one
  line, `wt-model: [gateway] tls_cert/tls_key: <reason> (<path>)`, exit 1
  (every refusal of the pair's files shares that prefix, and the loose
  key's reason ends with its chmod hint instead of `(<path>)`; a refusal of
  one key's value, in the bullets above, starts `wt-model: [gateway] <key> …`
  instead),
  before listening and before `serve.json` is written: a missing or
  unreadable file, a directory, a certificate file that holds a private key
  (it would be recorded and copied as "the certificate"), `tls_cert` and
  `tls_key` naming one file, a file that is not a PEM certificate or key that
  parses, or a key that does not match the certificate. The reason is fixed
  per failure; no message ever holds certificate or key bytes.
- **An expired or not-yet-valid certificate is not a refusal** (a LaunchAgent
  that kept refusing would restart in a loop and take every local session
  down). The dates are checked last, so every other check passed. Serve
  starts on plain HTTP, exactly as if no certificate were configured, prints
  one warning after the listening line and records no `tls_cert` in
  `serve.json`:

  ```text
  wt-model: warning: TLS is off: the certificate <path> expired on <date>; serving plain http. Remote https clients fail and the subscription header mode is refused from non-loopback peers until it is renewed and serve restarted
  ```

  The ping says so (`tls_off`). Consequences until both files are replaced
  and serve restarted: every `https://` client (a local session whose url
  setup wrote as `https://` included) gets a connection error, the header
  mode is refused from every non-loopback peer, and ordinary token-swap
  sessions on `http://` keep working. A certificate that expires while serve
  runs keeps serving TLS until the next restart.
- **Protocol.** TLS 1.2 is the floor; for TLS 1.2 serve offers only the six
  ECDHE AES-GCM and ChaCha20-Poly1305 suites. HTTP/2 stays on, and streaming
  (server-sent events) is flushed per event over it as over HTTP/1.1. With
  TLS the server closes idle keep-alive connections after 120 seconds and
  writes TLS handshake errors (the client's address only) to its stderr;
  there is still no read or write timeout.
- **Report.** After the listening line (unchanged, still the bare address)
  serve prints `wt-model: TLS is on (tls_cert <path>, TLS 1.2+; clients that do
  not trust it need ca_file or a CA the system trusts)`, then a warning when
  the certificate expires within 14 days and one when it names neither
  `127.0.0.1` nor `localhost` (local sessions dial loopback).
- **Host commands.** `serve.json` records the certificate's absolute path as
  `tls_cert` while TLS is on (never the key's), so `wt-model stop` and
  `wt-model alias` reach the server over `https://`, trusting exactly that
  file, verified at the record's start time (serve validated it then and
  serves it until restarted, so one that expired since still works). When
  the server named by the record is running but its client sessions cannot
  be read, the count is unknown, never "none": `wt-model stop` asks before
  stopping anything (`--yes` answers; no terminal: exit 3) and
  `wt-model alias rm` needs `--force-in-use`. A record whose server is not
  running is one note and the command goes on, as before. A host command whose
  own token is [local-only](#local-only-tokens) gets the same unknown count,
  because the server hides cloud models from it; `wt-model token add host`
  gives the host a token of its own.
- **Setup and the Mode tab.** While TLS is on (`tls_cert` set and the
  certificate within its dates), `wt-model setup`'s local plan and the Mode
  tab's local plan write `https://` on the loopback listen address
  (`127.0.0.1` for an unspecified host), and setup's readiness wait trusts
  `tls_cert` directly. Neither writes any TLS key or `ca_file`: when the
  session trusts no CA file, the plan carries one note naming the line to add,
  `ca_file = "<tls_cert path>"` under `[model-server]` in
  `~/.config/agent-wt/config.toml`. With an expired certificate the plans
  write `http://`, the url serve will speak, and note the date and the
  renewal. TLS settings that cannot be read refuse a local plan, and so does a
  key pair serve itself would refuse to start with (a loose key file, a key
  that is not the certificate's, one file named twice): setup runs serve's own
  check (`tlsfile.Load`) when it reads the machine, so the refusal names serve's
  reason and the way out and no plan restarts serve into a launchd loop. An
  expired certificate is not one of these (see above). Serve reads
  `[gateway]` only at start, so when setup's local plan changes the url's
  scheme (or the running serve's record says it speaks the other one) and
  the LaunchAgent is loaded, the plan reloads it (bootout, then bootstrap)
  and waits on the new url. The Mode tab swaps only the scheme of a stored
  loopback url (`127.0.0.1`, `::1`, `localhost`, any port; a non-loopback or
  hand-written url is kept) and, since a session cannot restart serve, notes
  that it must be restarted on the host (`wt-model setup` or
  `wt-model restart` does it).
- **Rotation and renewal.** Replace both files and run `wt-model restart`
  ([Renewal and rotation](#renewal-and-rotation)); it refuses, before it
  stops anything, a key pair serve would refuse. There is no hot reload, and
  a restart cuts the streams in flight.

### Making a certificate

wt has no certificate generator. A file a session machine trusts as its
`ca_file` can vouch for any name it is allowed to sign, `api.anthropic.com`
included, in every process that trusts it (Claude Code and pi get it as
`NODE_EXTRA_CA_CERTS`). So the recipe below makes a certificate that is
**not a CA**: a self-signed leaf that can vouch only for itself.

The lead form names the host's LAN IP address, the address remote sessions
use, plus `127.0.0.1` for local sessions. Replace `192.0.2.7` with the
host's LAN address:

```bash
mkdir -p ~/.config/wt-model/tls && cd ~/.config/wt-model/tls
umask 077
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 825 \
  -subj '/CN=wt-model' \
  -addext 'basicConstraints=critical,CA:FALSE' \
  -addext 'subjectAltName=IP:192.0.2.7,IP:127.0.0.1' \
  -keyout server.key -out server.crt
chmod 644 server.crt
chmod 600 server.key
```

- The `subjectAltName` is required: clients check the name against it, never
  against the CN. An IP address needs an `IP:` entry.
- Keep the key and the certificate in two files, never one combined PEM:
  serve refuses a certificate file that holds a key, and the certificate is
  the file you copy to session machines.
- If the `openssl` on the `PATH` (macOS ships LibreSSL) rejects `-addext`,
  use Homebrew's: `$(brew --prefix openssl)/bin/openssl`.
- Point `[gateway]` at the two files and restart serve. On the host, a local
  session trusts the certificate with `ca_file` set to the `tls_cert` path
  under `[model-server]` in `~/.config/agent-wt/config.toml`;
  `wt-model setup` prints that line when it is missing. On a session
  machine, copy `server.crt` (only the certificate) and name the copy as
  `ca_file` ([wt-session.md](wt-session.md#configuration-model-server)).

Alternatives:

- **A DNS or tailnet name.** Add `DNS:HOST` to the `subjectAltName`
  (`subjectAltName=DNS:HOST,IP:127.0.0.1`) and use `https://HOST:PORT` as
  the session's url. For a tailnet name, `tailscale cert` gives a publicly
  trusted certificate, so session machines need no `ca_file`. Such a
  certificate does not name `127.0.0.1`: serve warns at start, and a local
  session must then use the url with that name (a hand edit of `url`),
  since setup's local url is `https://127.0.0.1:PORT`.
- **A name-constrained CA** instead of a self-signed leaf: a CA certificate
  with a critical `nameConstraints` extension that permits only the names in
  the leaf's `subjectAltName`, which then signs the leaf. Session machines
  trust the CA certificate as `ca_file`. A CA without name constraints gets
  one `wt: note:` line from every session that trusts it.
- **mkcert.** It works, but its `rootCA.pem` (the clients' `ca_file`) is an
  unconstrained CA that trusts every name: whoever holds its
  `rootCA-key.pem` can impersonate any site, Anthropic's included, to every
  agent on the session machine. Prefer the recipe above.

Whether Go and Node both accept a self-signed, non-CA leaf trusted directly
is to be confirmed by the phase 3 live check (#597).

### Renewal and rotation

1. Make new files with the same recipe (a new `-days`), and put them where
   `tls_cert` and `tls_key` point (replace both).
2. Restart the serve LaunchAgent:

   ```bash
   wt-model restart
   ```

   Run it from a terminal that does not depend on the gateway (not from an
   agent session that reaches its model through this server: the restart
   ends that session's requests). `wt-model restart` reloads (bootout, then
   bootstrap) by itself when the plist's arguments differ from the loaded
   job's.
3. A session machine that copied the old self-signed certificate as its
   `ca_file` needs the new one copied too.

Serve warns at start when the certificate expires within 14 days. A
certificate that expires while serve runs keeps serving TLS until the next
restart. At a start with an expired (or not yet valid) certificate, serve
still starts, prints one warning line, and serves plain HTTP exactly as with
no certificate; the ping says `tls_off`. Until the certificate is renewed
and serve restarted:

- header mode is refused for every non-loopback peer;
- token-swap sessions on `http://` are unaffected;
- every `https://` client fails with a connection or certificate error,
  including local sessions set up for TLS.

A missing or unreadable file, a loose key, or a mismatched or unparseable
pair still refuses to start (configuration errors, not dates).

## Subscription passthrough

The gateway's **header mode** lets a Claude Code session use the user's own
Claude subscription through the same gateway as every other model (#597).
A request that carries `x-wt-model-token: TOKEN` is authenticated by that
header. Its `Authorization` (the client's own claude.ai login,
`Bearer sk-ant-oat…`) is forwarded to LiteLLM, which forwards it to the
keyless `anthropic/` rows of the `claude-subscription` provider
([wt-model.md](wt-model.md#claude-subscription-models)). A request without
the header is the token swap (which, since #692, also drops every client-sent LiteLLM
credential header).

**The owner's own login only.** The subscription is for the person whose
claude.ai login it is. Do not share it or pool it: a host that served other
people's logins would be intermediating their credentials, which Anthropic's
terms forbid. wt cannot tell whose login a request carries (the one shared
token is the only authenticator), so this rule is yours to keep.

### Turning it on

The mode is off by default on both sides, and no command turns it on.

1. Upgrade first. Run `make install` on every machine with a `wt-model` that
   can sync routes, and restart its serve, before the first subscription
   model is added. An older `wt-model` serve or sync does not know the
   provider: it drops the model's `config.yaml` row and restarts the proxy,
   and the next new sync adds the row back with another restart. Upgrade
   every session machine too: an older `wt` offers subscription rows to every
   agent and launches claude in token mode, which the keyless row answers
   with a 401.
2. On the host, in `~/.config/wt-model/config.toml`:

   ```toml
   [gateway]
   subscription_passthrough = true
   ```

   Absent or `false` is off. Any other type (`"true"`, `1`) is off, with one
   `wt-model: warning:` line naming the key and the expected type. Serve
   reads the table once, at start: restart serve after a change
   ([Renewal and rotation](#renewal-and-rotation) has the two `launchctl`
   lines). The same key in `~/.config/agent-wt/config.toml` is never read;
   a notice there names the wt-model home.
3. Add the subscription models with `wt-model model add claude-subscription …`
   ([wt-model.md](wt-model.md#claude-subscription-models)).
4. On each session machine that may send its login, opt in with
   `[model-server] subscription = true` in `~/.config/agent-wt/config.toml`
   ([wt-session.md](wt-session.md#claude-subscription-header-mode)).

An older `wt-model litellm set` or `wt litellm set` re-encodes the home
`config.toml` and drops `[gateway]`. The mode is then off at the next serve restart (the safe
direction), and `tls_cert`/`tls_key` go with it, so serve comes back on
plain HTTP.

### What serve prints

After the listening line (and the TLS lines), with the mode on:

```text
wt-model: subscription passthrough is on (x-wt-model-token; refused from non-loopback peers over plain http; owner's own login only)
```

When the listen address is not loopback and TLS is off, one warning
follows:

```text
wt-model: warning: remote subscription requests need TLS (set tls_cert and tls_key under [gateway] in ~/.config/wt-model/config.toml) or a tunnel arriving from loopback; other remote traffic is unaffected
```

The path in a message like this is the config file the host actually reads:
with `XDG_CONFIG_HOME` moved it is the resolved path, not `~/.config/...`.

When TLS is configured but off on its dates, the info line ends instead
`…; TLS is off: the certificate expired on <date>, so header mode is
refused from every non-loopback peer)`. The ping carries the mode as
`subscription_passthrough: true` ([Endpoints](#endpoints)).

### Where it is accepted

The check order and the answers are in [Errors](#errors) (the gateway
table). In short:

1. The header must be one value equal to a current token, else 401.
2. That token must be allowed the header mode (`header_mode`; `default`
   always is), else 403 `subscription_token_scope`.
3. The mode must be on, else 403 `subscription_off`.
4. The peer must be loopback or a TLS connection to `wt-model` itself, and
   no forwarding header may refuse ([Where it runs](#where-it-runs)), else
   403 `subscription_insecure`.
5. `Authorization` must not be any current wt token (401) and, when present, must be
   one `Bearer sk-ant-oat…` value, else 403 `subscription_no_login`.

Upstream, the request loses `x-wt-model-token` and every client-sent LiteLLM
credential header (the list above), keeps the login and the `anthropic-*`
headers as sent, and gets `x-litellm-api-key` set to the host's LiteLLM key. `wt-model` never logs a request, a header
or a body.

### What keeps it off

The keyless `anthropic/` rows would serve any holder of the shared token if
the proxy had a credential of its own, and LiteLLM forwards a client's
OAuth login to every `anthropic/` deployment it has. So serve checks the
proxy before listening (up to 5 s), and every route sync checks it before it
routes a subscription model. The check fails closed: a hazard keeps the mode
off in serve, with one warning naming it (never a value):

```text
wt-model: warning: subscription passthrough is kept off: <hazard> (fix it, then restart wt-model serve)
```

and a sync leaves every subscription model unrouted (wt's rows removed, none
added), with its own warning, which names the models rather than the mode:

```text
Claude subscription models (<id>, …) are not routed: <hazard>
```

While the mode is on, serve repeats the same check every minute (#697). The
first time it finds a hazard it turns the mode off for the rest of the run, at
once and for every reader: the ping stops advertising `subscription_passthrough`,
a subscription row is blocked in the catalog, and the next header-mode request
is a 403 `subscription_off`. A request already forwarded finishes. Serve prints
one line, naming the hazard and never a value:

```text
wt-model: warning: subscription passthrough turned off while serving: <hazard> (fix it, then restart wt-model serve)
```

A check that finds nothing, or cannot be made (the proxy restarting or slow),
changes nothing and prints nothing, as at the start. The mode never turns back
on by itself: after fixing the proxy's environment, `config.yaml` or its
deployments (in the LiteLLM UI or its database), restart `wt-model serve`. So
a hazard that arrives while serve runs is noticed within about a minute; until
then the gateway would forward a client's login as it did before. A sync that
finds a hazard still unroutes wt's rows on its own.

The hazards:

- **`config.yaml` not identified.** With the registry redirected and
  `WT_LITELLM_CONFIG` unset, wt does not know which `config.yaml` the proxy
  runs on, so serve keeps the mode off with the hazard
  `config.yaml not identified (set WT_LITELLM_CONFIG when the registry is redirected)`,
  and the subscription rows stay unrouted.
- **The proxy's environment cannot be read.** wt reads it from the default
  LiteLLM LaunchAgent plist and never stands in its own environment. A host
  that runs LiteLLM any other way (`WT_LITELLM_RESTART_CMD` set: brew
  services, a container, another plist; or a plist that is missing,
  unreadable or binary) always fails closed, and there is no override.
- **A credential or address variable in the proxy's environment:**
  `ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN`, the workload-identity variables
  (`ANTHROPIC_FEDERATION_RULE_ID`, `ANTHROPIC_FEDERATION_WORKSPACE_ID`,
  `ANTHROPIC_ORGANIZATION_ID`, `ANTHROPIC_SERVICE_ACCOUNT_ID`,
  `ANTHROPIC_IDENTITY_TOKEN`, `ANTHROPIC_IDENTITY_TOKEN_FILE`,
  `ANTHROPIC_IDENTITY_SOURCE`), `ANTHROPIC_API_BASE`, `ANTHROPIC_BASE_URL`;
  and `CONFIG_FILE_PATH` or `LITELLM_CONFIG_BUCKET_NAME`, which make the
  proxy load another config than the `config.yaml` wt checks.
- **In `config.yaml`:** client-header forwarding
  (`forward_client_headers_to_llm_api`) under `general_settings` or
  `litellm_settings`; one of the variables above named under
  `environment_variables`; `litellm_settings.api_base`, `api_key` or
  `anthropic_key`; a secret manager (`general_settings.key_management_system`,
  `use_azure_key_vault` unless a plain `false`, a `use_google_kms` that is
  not plainly off); and a file wt cannot read. wt reads `config.yaml`
  strictly: anchors, aliases, merge keys (`<<`), a root `include`, explicit
  tags, a duplicate key and nesting deeper than 64 levels are each a hazard,
  because wt does not evaluate them the way LiteLLM does. A settings block
  whose resolution carries repeated `<<` keys (wt reads the first source,
  LiteLLM the last) is one hazard per block naming what wt cannot vouch for,
  and the per-key probes stand down there rather than guess:
  `environment_variables` (which variables it names), `litellm_settings`
  (`api_base`, `api_key`, `anthropic_key` and `forward_client_headers_to_llm_api`),
  `general_settings` (`key_management_system`, `use_azure_key_vault`,
  `use_google_kms` and `forward_client_headers_to_llm_api`).
- **In the proxy's deployments** (`/model/info`, wt's rows and hand-written
  ones alike): a wildcard routed to anthropic (or to no provider); an
  anthropic deployment whose `api_base` or `base_url` is not exactly
  `https://api.anthropic.com`, that names a `litellm_credential_name`, or
  that has an `anthropic_*` key in its `litellm_params`. A deployment with no
  provider whose model starts with `claude` counts as anthropic.

A proxy that does not answer within the bound is one warning and the mode
stays on; the sync then keeps the subscription routes that exist and adds
none until it can check. `general_settings.store_prompts_in_spend_logs` on
is one warning, not a hazard: the proxy then keeps the prompts of
subscription requests in its spend log, so never paste a token into a
prompt; when the block is read through repeated merge keys the warning says
wt cannot tell instead. LiteLLM books its own list price for a subscription row (the route
carries a zero cost, which LiteLLM 1.109.1 does not honour; seen on a live
check), while Claude Code shows list price; neither is what your plan charges.

**What the check cannot see** (known gaps; check them yourself before turning
the mode on):

- settings stored in LiteLLM's **database**: `environment_variables` and
  `general_settings` rows (the UI or `/config/update` writes them, and the
  proxy copies the variables into its environment), and the forwarding
  settings the UI can store there;
- secret managers driven by database-stored config (HashiCorp Vault,
  CyberArk);
- `litellm_settings.headers`;
- environment sources a plist does not show: a `.env` file the proxy loads
  from its working directory in development mode, `launchctl setenv`, and a
  plist whose program is a shell wrapper that sources a file;
- per-deployment keys other than the `anthropic_` ones;
- that the proxy really runs the `config.yaml` wt checks: a missing
  `config.yaml` reads as no hazard, and `WORKER_CONFIG` is safe only while
  the proxy starts through the `litellm` CLI (which overwrites it).

### The session side

A claude launch that uses a subscription model sends the wt token only as
the value of one environment entry,
`ANTHROPIC_CUSTOM_HEADERS=…x-wt-model-token: TOKEN…`: never in argv, the
`--settings` JSON or a file, and masked in `wt profile show`. Claude Code's
tool subprocesses and hooks inherit that environment, so a header-mode
session's shell carries the token. The session-side checks, the opt-in and
the refusals are on [wt-session.md](wt-session.md#claude-subscription-header-mode).

## `wt-model setup`

`wt-model setup` opens the Setup tab, the same TUI as `wt-model model` on its
Setup tab (`tab` cycles Models, Aliases, Setup; a Models edit made there still gets its one route
sync when the screen closes). It sets up and controls wt-model on this
machine and offers two modes, `local` and `native`; `remote` is not offered
here, since a session's remote server is set on the Mode tab of `wt config`.
The choice says so under it, as the note "run `wt config` (Mode tab) to use a
server elsewhere (remote)", the mirror of the Mode tab's local pointer note.

- `local` plans the token file, wt-model's LiteLLM pair, the
  `local.wt-model.serve` LaunchAgent and the `[model-server]` table (see
  [Setting it up](#setting-it-up)). macOS only: elsewhere choose `native`.
  While config.toml stores `remote`, the choice carries the note
  "config.toml says remote: applying local replaces its url and token", and
  applying asks first (default no):
  ``config.toml says remote: applying local replaces its url and token.
  next: to use that server again, set remote on `wt config`'s Mode tab.
  Continue? [y/N]`` — the next step resolving the conflict goes with the
  question. `t` and an apply that replaces nothing ask only the plan's own
  confirm.
- `native` leaves local: its plan asks, default no, whether to boot out and
  remove the LaunchAgent wt wrote.
- The rows show the platform, the LaunchAgent, the LiteLLM pair, the listener
  and each LiteLLM check. Keys (the footer names the ones that apply):
  `left`/`right`/`space` choose the mode, `down`/`enter` move through its
  fields, `a` plans and applies (press it from the mode row: `enter` moves
  into the listen field, where letters are typed as text and `esc` leaves
  it), `c` checks, `r` re-reads, `s` / `x` / `R` start, stop or restart the
  local server — while config.toml stores `remote` or `native`, `s` and `R`
  ask first (default no):
  ``the mode is remote: no session uses the local server. next: stop it with
  x when done, or make the mode local on `wt config`'s Mode tab.
  Start it anyway? [y/N]`` — `x` never asks, and while the local server runs
  unused the choice carries the note "the local server runs but remote is in
  effect: nothing uses it. next: press x to stop it (choose local first), or
  apply native here to remove it". After `s` or `R` succeeds the tab keeps its
  last state and reads again every half second, up to 20 times, while the agent
  is loaded and the server still refuses the connection (launchd returns a
  little before serve listens), so the server line never shows that gap as a
  problem; it shows what answered, or the failure itself if nothing did in
  about ten seconds. A refused token or another server on the port is shown at
  once, and `r` or `c` pressed during the wait ends it with their own read. `tab` switches tabs and `q` quits. Two keys act on the
  LiteLLM LaunchAgent, each as a plan you
  confirm: `k` opens the master-key menu (use the key the plist already has,
  generate a new one, which rotates `LITELLM_MASTER_KEY` with a backup under
  `~/.config/wt-model/backups/`, create the LiteLLM agent when it has no
  plist, or, when a wt-labelled plist has no `--host` argument (the status
  block then warns that LiteLLM listens on every interface), add
  `--host 127.0.0.1` to it with the same backup and a LiteLLM reload), and `t` tightens a LiteLLM plist looser than 0600 to 0600 and
  changes nothing else. A plan that restarts or unloads a running LiteLLM or
  wt-model (`launchctl kickstart -k`, `bootout`) says so: requests in flight
  are cut at once, unlike `wt-model litellm restart`, which lets them finish.
  The same restart, without the rest of the plan, is
  [`wt-model restart`](wt-restart.md).
  A key rotation reloads LiteLLM (it unloads the job and bootstraps the edited
  plist; a `kickstart -k` would restart the definition launchd already holds,
  with the old key), so LiteLLM is down for the reload, about 15 seconds.
  A rotate leaves a wt-model LaunchAgent plist that is not marked `managed by wt`
  (one written by hand) as written and only restarts it (a `kickstart -k`, never
  a `bootout` plus `bootstrap` of the file it does not write), provided it is
  loaded and the `--listen` and `--token-file` in the plist match what the plan
  would store (the listen by port, the token file by path): the keep never
  rewrites them, so a plist wt cannot read back as arguments, or one that names
  another listen or token file, still refuses.
  Every other plan, and a rotate with that agent not loaded, still refuses to
  touch it.
  One apply runs at a time on a machine: a second `wt-model setup` or
  `wt config` apply waits for the first to finish, on
  `~/.config/wt-model/setup.lock` (a plain lock file, never removed), and
  Create writes the LiteLLM plist only when none exists, even if one appears
  while the plan runs.
  `T` rotates the local server's token, as `wt-model token rotate` does, with
  the same plan: it lists each step, asks (default no) naming the client
  sessions it cuts, then writes a new token file, restarts the server onto it,
  checks that the server accepts it, and shows the new fingerprint with the
  stale-copy report (names only) on a result screen. The key follows the
  server's token file, not a session copy chosen by `WT_MODEL_TOKEN`,
  `WT_MODEL_TOKEN_FILE` or `[model-server] token_file`. It acts only in local
  mode with a local LaunchAgent and that served file present; otherwise its
  status line says why and nothing is changed. Under the setup lock, the apply
  re-reads the service and refuses a plan whose target, plist, listen address
  or restart kind changed (or which now refuses), before any write or restart.
  The stale-copy report appears whenever the token write completed, even when
  the restart or verification failed; an unreadable old token says no scan was
  made, and a clean scan says no known file holds it. A failed durable write is
  called unconfirmed, never certainly unchanged, and points at
  `wt-model token status`. The tab never shows a token, only the fingerprint.
  It has no `--no-restart` and does not scan agent transcripts. When either is
  wanted, run `wt-model token rotate --no-restart` or
  `wt-model token rotate --scan-transcripts` instead of `T`; a later scan
  cannot find the token an earlier rotation replaced. Run T from a plain
  terminal, not from a session that reaches its model through
  this server: the restart cuts that session's next request.
- It needs a terminal. Without one it exits 1 with `wt-model setup needs a
  terminal to open the Setup tab`.
- `--listen ADDR` fills the tab's listen field (in place of the LaunchAgent's
  listen address) until you edit the fields; the plan checks it like a typed
  one. `--allow-non-loopback` is the separate acknowledgement that lets a
  local plan listen on every interface:

  ```bash
  wt-model setup --listen 0.0.0.0:8787 --allow-non-loopback
  ```

  - Without `--allow-non-loopback`, a `--listen` that is not loopback exits 1
    before the tab opens: `--listen <addr> is not loopback: add
    --allow-non-loopback to listen there (the plan then says who can reach
    it); nothing was changed`. An address typed into the field instead gets
    the plan's loopback refusal ([Setting it up](#setting-it-up)), worded as
    before the flag existed.
  - With it the plan accepts `0.0.0.0:<port>` and nothing else that is not
    loopback. `[::]:<port>` and `:<port>` are refused (serve would listen
    dual-stack, on every IPv6 address as well), and so is one interface's
    address or a host name (it can change, and the warning below is about
    every interface); each refusal names `0.0.0.0:<port>`. Given as
    `--listen`, such an address exits 1 before the tab opens, with the same
    refusal the plan would give.
  - The plan text then starts with one warning, before the steps and the
    `Apply this plan? [y/N]` question (default no). The tab shows it under
    the tab bar, kept whole when a short terminal cuts the plan's middle
    (down to about 16 rows at 80 columns). With plain HTTP it reads
    (an illustrative example, port 8787):
    ``warning: wt-model will listen on 0.0.0.0:8787, so port 8787 will be
    reachable from other machines on every interface this Mac has (Wi-Fi,
    Ethernet, VPN, VM bridges); the token is the only thing that
    authenticates a client; the connection is plain HTTP, so the token and
    every request and reply cross the network unencrypted (native TLS,
    [gateway] tls_cert and tls_key, would encrypt it); a firewall must
    restrict who can reach port 8787 (for VMs, allow the VM bridges and drop
    it on every other interface)``. With [native TLS](#native-tls) on, the
    connection clause says HTTPS instead. wt writes no firewall rule.
  - Everything else the plan writes is what a loopback plan writes: the token
    file (still required), wt-model's LiteLLM pair, the LaunchAgent plist with
    wt's marker comment (`serve --listen 0.0.0.0:<port> --token-file …`) and
    `[model-server]`. A plist wt did not write is still never overwritten.
    The url stored for this machine's own sessions, and the one the plan
    waits on, is `http://127.0.0.1:<port>` (`https://127.0.0.1:<port>` with
    TLS), never `http://0.0.0.0:<port>`.
  - The acknowledgement lasts one run. A later `wt-model setup` without it,
    while the LaunchAgent listens on `0.0.0.0` (the field shows that
    address), gets the loopback refusal with one hint more: `listen address
    0.0.0.0:8787 is not loopback; use 127.0.0.1:<port>, or rerun wt-model
    setup with --allow-non-loopback to keep it; nothing was changed`. Pass
    the flag again, or enter `127.0.0.1:<port>` to go back to loopback (which
    cuts off the VMs). The LiteLLM key actions (`k`: use the plist's key,
    a new key, create) plan through the same local plan, so on such a host
    they need the flag too. The Setup tab reached from `wt-model model`
    never carries it.

### A scratch LaunchAgent label (`WT_MODEL_LABEL`)

A redirected `HOME` moves every LaunchAgent plist path, the token file and the
config home; a redirected `XDG_CONFIG_HOME` moves only the config home and the
token file, not the plist. Neither moves the launchd job: the label
`local.wt-model.serve` is addressed as `gui/<uid>/local.wt-model.serve`
whatever either variable says. So a
scratch run of `wt-model setup`, `wt-model restart` or `wt-model token
rotate` (and the Setup tab's `s`, `x`, `R` and `T`) would print, bootout,
bootstrap or kickstart this machine's own server. `WT_MODEL_LABEL` names
another label for the run: every launchctl call, the plist
(`~/Library/LaunchAgents/<label>.plist`, with its `Label`) and the check of
whether a plist is wt's then use it, and the plans add the note `the
LaunchAgent label is LABEL (from WT_MODEL_LABEL), not local.wt-model.serve`.
Unset, nothing changes: the plist wt writes is byte for byte the same.

The value must be `local.wt-model.serve` itself or a label in its namespace:
`local.wt-model.` followed by one or more dot-separated segments of ASCII
letters, digits, `_` and `-` (`local.wt-model.scratch`,
`local.wt-model.serve.test`), at most 128 characters. Anything else is
refused before launchd is asked anything: an empty value, the LiteLLM label
`local.litellm.proxy`, another job's label (`homebrew.mxcl.ollama`,
`com.apple.*`), any value with a slash, whitespace, a control character or an
empty segment, and a case variant of the default (`local.wt-model.SERVE`: on
a case-insensitive volume its plist file is the real agent's, so the value is
refused as differing from `local.wt-model.serve` only in case). Under a
refused value the platform row says why
(`WT_MODEL_LABEL="..." is refused: ...; unset it, or name a scratch label such
as local.wt-model.scratch`), no plist is read, every plan that would touch the
agent is refused and `s`, `x`, `R` and `T` in the Setup tab show the same text
in the status line (whatever mode is chosen); the Setup tab's
agent row reads `(WT_MODEL_LABEL refused)` where the label would be, never
the real one; the real label is never used in its place.

Under a scratch label a plist found at `~/Library/LaunchAgents/<label>.plist`
whose own `Label` is another is not that agent's: launchd names the job from
the plist's `Label`, so a copy of the real agent's plist saved under the
scratch file name would load the real job. The setup and restart plans refuse
it (`... has the Label "local.wt-model.serve", not local.wt-model.scratch, so
launchd would load that job instead of this agent`), and `s` (start) refuses
it too (it reads the plist then; under the default label it loads the plist as
found, unread, as it always did). A plist rewritten after the plan was made is
caught at the step itself: under a scratch label every bootstrap of the agent
(the setup plan's, a restart's when the job is not loaded, and a reload's)
re-reads the plist right before `launchctl bootstrap` and refuses one that
cannot be read or whose own `Label` is another (`... (it changed since the
plan), so wt does not load it; nothing was loaded: check again`); no later
step of the plan runs. A reload reads it before its bootout too, so a plist
changed before the reload began leaves the running server alone (`nothing was
changed`); one changed between the bootout and the bootstrap leaves the server
unloaded, and the recovery says to start it by hand only once the plist
carries the scratch `Label` again. A setup plan refused after it set the
LiteLLM pair (a key rotation or a create whose agent bootstrap comes later)
words its recovery the same way: the by-hand `launchctl bootstrap` of the
agent's plist is given only once that plist carries the scratch `Label`
again. The default label's bootstraps do not re-read the plist.

A scratch label still lives in this user's `gui/<uid>` domain and, unless told
otherwise, listens on the default port: give its setup a listen address of
its own (the Setup tab's listen field), or the scratch server and the real one
fight over the port.

When `HOME` is not this user's home (the account database's, which `HOME` does
not move; if that home cannot be determined, a redirect cannot be ruled out and
the plans say so) or cannot be read at all (unset), while the label is still
`local.wt-model.serve`, every plan that acts on the agent says so (a setup plan
as a note; a restart or rotate plan as a `warning:`), for example: `HOME is
/tmp/scratch, not this user's home /Users/user_name, but the LaunchAgent label
is still local.wt-model.serve: the launchctl steps here act on this machine's
own model server, not a scratch one; to keep a scratch run off it, set
WT_MODEL_LABEL to a scratch label such as local.wt-model.scratch (and give it
a listen address of its own)`. The Setup tab's agent rows add the same fact as
a warning. A set `XDG_CONFIG_HOME` (a leading `~` expanded, as everywhere
else) moves only the config home and the token file, not the plist, so it is
judged against the agent's own plist: the same warning appears when its
config home is not `<that home>/.config` and either no readable agent plist
names a token file (there is none yet, it cannot be parsed, or it has no
`--token-file`) or the plist's token file is not under
`<XDG_CONFIG_HOME>/wt-model`, because then a plan would rewrite or reload the
real agent with a plist that points at a scratch token file. A plist whose
token file already sits under `<XDG_CONFIG_HOME>/wt-model` is the agent of a
user who keeps their config there and is not warned about (an
`XDG_CONFIG_HOME` that is only an ancestor, such as `$HOME`, does not count).
It is a warning only: nothing is refused for it.

`WT_MODEL_LABEL` moves only the model server's agent. The LiteLLM job
`local.litellm.proxy` is never redirected, and its plist path follows
`WT_LITELLM_PLIST`, then `HOME`, so a LiteLLM create or key rotation in a
scratch run (the Setup tab's LiteLLM create and key rotation) still acts on
this machine's own proxy. The rotation boots out `gui/<uid>/local.litellm.proxy`
and bootstraps the edited plist. The create is a bootstrap only: the apply
refuses it when launchd already runs `local.litellm.proxy` from another plist,
and otherwise it would load the scratch plist as the machine's proxy. With
`XDG_CONFIG_HOME` alone moved the plist and the job are the real ones, while
the new master key, the wt-model pair and the plist backups go to the scratch
config home: a rotation restarts the real proxy while the real wt-model pair
keeps the old key and starts failing. Every plan with a step that touches the
LiteLLM job (the create's bootstrap, the rotation's restart) therefore carries
a note, whatever the wt-model label, when `HOME` is not this user's own (or
that home cannot be determined), when `XDG_CONFIG_HOME` is away from `<that
home>/.config` and the agent's plist is not tied to it (the same rule as the
warning above, so a user whose permanent config home is `XDG_CONFIG_HOME` is
not told this on every run), or when the LiteLLM plist path is not
`<that home>/Library/LaunchAgents/local.litellm.proxy.plist` (for example a
`WT_LITELLM_PLIST` scratch file). The note names `local.litellm.proxy` and says
the steps act on this machine's own proxy, not a scratch one. It is a note
only. Do not run a LiteLLM create or rotation from a scratch `HOME`,
`XDG_CONFIG_HOME` or `WT_LITELLM_PLIST`.

## `wt-model model`

`wt-model model` opens the Models tab: the models in this host's
`registry.toml` and every local model found on it, with `n` to add, `enter`
to edit or register and `d` to remove. It is a host screen: run it on the
machine that holds the registry and `config.yaml`, not on a session machine.
Its keys, columns and form are in [wt-model.md](wt-model.md) ("The Models
tab"); `model` run bare under `wt` prints only `wt: model moved to wt-model —
run 'wt-model model'; nothing was changed` and exits 1.

- It needs a terminal. Without one it exits 1 and names the commands that
  need none: `wt-model model list`, `wt-model model add`, `wt-model model edit` and `wt-model model
  rm`.
- Each saved form and each removal is written to `registry.toml` at once.
  The LiteLLM routes are synced once, when the screen closes, and only if it
  wrote the registry (also when it ended with an error, since the write
  already happened). The sync prints what `wt-model model add|edit|rm` print after
  their write, its warning on stderr; it never changes the exit code.
- With the registry redirected (`WT_REGISTRY`) and nothing naming
  `config.yaml` (`WT_LITELLM_CONFIG`), that sync refuses to write the real
  routes and says so on stderr, as `wt-model model add|edit|rm` do.

## Endpoints

All control paths are under `/control/v1/` and answer JSON. A local-only token
gets fewer models from most of them ([Local-only tokens](#local-only-tokens)).

| Method and path | Meaning |
|---|---|
| `GET /control/v1/ping` | Liveness and version: `api_major`, `schema`, `server`, and `subscription_passthrough: true` when the server accepts the gateway's header mode (`x-wt-model-token` beside the client's own claude.ai login; `[gateway] subscription_passthrough = true` in the wt-model home's `config.toml`, read once at `serve` start). The key is omitted when the mode is off, so an off server and an older one answer alike. `tls_off` is set only when TLS was configured and serve fell back to plain HTTP on the certificate's dates ([Native TLS](#native-tls)), holding the fixed reason (`certificate expired 2026-11-01`, `certificate not valid until <date>`): a date, never certificate bytes; it is omitted otherwise. `version` and `commit` name the server's build and are omitted for an unstamped build (and by an older server); `token_grants` (`{header_mode, admin, local_only}`) is the grants of the token that authenticated this ping, as the server holds them (a demoted `default` reports `header_mode` and `admin` false; `local_only` is true for a token whose file ends in `.local`); an older server omits it. `local_protections` is sent only to a local-only token and names what is in force for its requests now ([What the ping reports](#what-the-ping-reports)). `epoch` is the compatibility epoch (`modelapi.ClientServerEpoch`, 1), always sent and read as 0 from an older server. Raise the epoch by one in any change that needs the client and the server updated together and does not already raise `api_major` or `schema`. A client refuses a server whose `api_major` or `schema` differs from its own: a newer `schema` needs a newer wt, an older one is a `wt-model` still running from before wt was updated (an update does not restart it: `wt-model restart` does), and the error says `restart wt-model`. |
| `GET /control/v1/catalog` | Every model and every registry alias: state, action, identity and score, price, protocols, and how many live client sessions use it, with the catalog's `scores` status object. Slot-profile rows are not included. |
| `GET /control/v1/resolve?model=ID` | One catalog row, or a 404 `unknown_model` naming why. |
| `GET /control/v1/candidates` | The registry's models ranked for a slot, as `wt profile slots candidates --json` ranks them. Query: `open_only=BOOL`, `provider=a,b`, `near=ID`, `per_provider=N` (needs `near`, else 400 `bad_request`). Answers `{"scores", "stale_sources", "candidates"}`: `scores` is the same status object the catalog carries ([Catalog rows](#catalog-rows); a host with no scores file sends `{"problem": "no scores file"}`); `stale_sources` and `candidates` are always present. A candidate carries `id`, `provider`, `location`, `flags` (always a list) and, where they apply, `label` (the scorer's label), `score_display`, `confidence`, `score` (the raw sort number; absent when unscored), `rated`, `open_weights`, `context` (the registry's served window; absent when unknown), `output_per_million`, `subscription`, `subscription_period`. |
| `GET /control/v1/spend?start=T&end=T` | Per-model request, token and spend totals from LiteLLM's spend log, for the window between two RFC 3339 times (fractional seconds allowed; both required, else 400 `bad_request`; a `+` in an RFC 3339 offset must be URL-encoded as `%2B`, since a bare `+` decodes to a space and the request is a 400): `{"rows", "unattributed"}`, `rows` always present, `unattributed` the requests logged without a model. No current `wt` client calls it (`wt usage` asks `GET /control/v1/usage` instead); older `wt` builds, whose `wt stats` did, still can, so the endpoint stays. The database address is read on the host and never sent; see the 503 codes below. |
| `GET /control/v1/profiles` | The host's two profile files, as written: 200 `modelapi.ProfileDoc` (`profiles_version`, `automatic` and `slots` each `{"text"}` with the file's exact bytes, comments included, and `problems`, always an array: a file that could not be read or does not parse). A missing file is empty `text` and no problem. The server keeps each file's last good text: a file it cannot read is served from its own last good copy (the other file as read now) with one more problem, `serving the last good copy: <reason>`. It has its own `profiles_version` (1) and did not bump `schema`; a client returns a larger version unchanged and the session decides about skew. A server that predates the endpoint answers 404 `not_found`. |
| `GET /control/v1/usage?since=SECONDS` | The usage report `wt usage` prints ([wt-usage.md](wt-usage.md)): every registry alias's chain joined with what LiteLLM's spend log says each target served, then the served models. `since` is required, whole seconds from 60 to 7776000 (1 minute to 90 days); the server computes the window `(as_of - since, as_of]` from its own clock and returns `as_of`. Answers 200 `modelapi.UsageReport` (`version`, `as_of`, `since_seconds`, `usage_status`, `usage_reason`, `aliases`, `models`; `aliases` and `models` always present) with `usage_status` `ok`, `not_configured` (nothing names the database; no `usage_reason`, since the cause can name host paths) or `unavailable` (named, the query failed or gave no answer within 8 s, a bound under the client's 10 s per-call timeout; `usage_reason` says which): the chains are listed with zero counts and `models` is `[]` even when the database is unreadable, so the database's state is never an HTTP error here (unlike `spend`'s 503s). A missing, non-integer or out-of-range `since` is a 400 `bad_request`. A server that predates the endpoint answers 404 `not_found`, which `wt usage` reads as "predates usage". It did not bump `schema`. |
| `POST /control/v1/start` | Start a local model. Body `{"model", "allow_replace", "others"}`. Answers 202 with a job id. While a start of the same model is queued or running, the answer is that job's id instead of a new job (see [Jobs and client sessions](#jobs-and-client-sessions)). An alias id starts the alias's local target (below). |
| `POST /control/v1/stop` | Stop a model (needs the `admin` grant: 403 `forbidden_scope` without it; `default` has it unless `index.toml`'s `[default]` table demotes it). Body `{"model", "confirm_in_use", "session"}`. Answers 202 with a job id. A model that is not running is a succeeded no-op; an alias id fails (`failed`, `alias/x has nothing to stop; stop <target>`). `session` is the requester's own client session id: it does not count as a user of the model, so a session stopping a model only it uses needs no `confirm_in_use`. |
| `GET /control/v1/jobs?model=ID` | The queued and running jobs of one model, or of every model without `model`, oldest first: `{"jobs": [...]}`. `jobs` is always present, `[]` when none is active. |
| `GET /control/v1/jobs/{id}` | A job's state, step text and, once finished, its result. |
| `POST /control/v1/jobs/{id}/cancel` | Cancel a job. 204. Needs the `admin` grant, as `stop` does. |
| `POST /control/v1/sessions` | Register a client session and the models it uses: `{"id", "models"}`. Registering again replaces the model set. 204. |
| `POST /control/v1/sessions/{id}/heartbeat` | Renew a client session and add models to its set: `{"models"}`. 204, or 410 `unknown_session` when it has lapsed. |
| `DELETE /control/v1/sessions/{id}` | End a client session. 204, also for an unknown id. |
| `/v1/*` | The gateway: an inference path is forwarded to LiteLLM, streaming, with the host's LiteLLM key; any other path is a 404 (below). |

The gateway serves these paths only, matched on the path (the query is
passed through untouched, so `/v1/messages?beta=true` is served). A local-only
token gets [fewer of them](#local-only-tokens), and only the queries the agents
send, which are not forwarded:

| Path | Serves |
|---|---|
| `/v1/messages`, `/v1/messages/count_tokens` | Anthropic messages |
| `/v1/chat/completions`, `/v1/completions`, `/v1/embeddings` | OpenAI inference |
| `/v1/responses` and every path below `/v1/responses/` | OpenAI responses |
| `/v1/models` and every path below `/v1/models/` | the model list, one model |

LiteLLM's other `/v1` routes (files, batches, `/v1/model/info`) are not
served. A path that is not already clean (`..` or `.` segments, a doubled or
trailing slash) or that is percent-encoded where it need not be (`%2e%2e`, an
escaped `/`) is not served either, whatever it would decode to. The token is
checked first: a wrong one is a 401 on any path.

### Catalog rows

Every row carries `id`, `family`, `provider_id`, `model_name`, `location`,
`tags`, `registered`, `discovered`, `state`, `action`, `protocols` and
`sessions`. These fields need a note:

| Field | Meaning |
|---|---|
| `gateway_id` | The id to send through the gateway. Empty for a native row (`native: true`), which never goes through the gateway. |
| `order` | The model's registry index; discovered rows follow the registry's, by id. Rows are sorted by `id`, so a client that lists in registry order sorts on this. Always present. |
| `routed` | Whether LiteLLM lists the model. Three states: `true`, `false`, and **absent** when the server could not ask LiteLLM (a proxy restart). Absent means unknown, never "not routed". The same goes for `resolve`. The server asks LiteLLM at most once per 2 seconds. |
| `identity_name`, `identity_family` | The identity catalog's keys for the row ([wt-model.md](wt-model.md#wt-model-identity)); absent for a row the catalog does not know, and always absent on an alias row. `identity_family` never appears without `identity_name`. |
| `score_display` | The scorer's cell text for the row (at most 12 runes, one printable line); absent when the scorer has no score for it. Every other `score_*` key below needs it. |
| `score_sort` | The number rows order by (`0` is a score; absent when the scorer wrote none, which sorts the row last). |
| `score_label`, `score_summary` | The scorer's words for the score (at most 24 and 120 runes). |
| `score_rated` | True when the scorer rates the model. An entry the scorer lists with a score but does not rate is sent with its display, sort, label and summary and no `score_rated`. |
| `score_inherited` | True only on a `local` row scored through its identity rather than by itself; never on a cloud or alias row. |
| `confidence` | The scorer's confidence word (`high`, `medium`, `low` or `none`); sent only with a score and only when the scorer gave one. |
| `context` | The context window in tokens, from the window chain (`internal/windows`): the registry's `context_window` (any location) when it states one, else the 262144 default; the scores file is not read for it. Present on every non-native row (a cloud row added by `wt-model cloud-sync`, or by `wt-model model add` without `--context-window`, reads the default until `wt-model model edit <id> --context-window N` sets one); absent only on a native row that states no window. |
| `context_source` | Where `context` came from: `"set"` (a stated registry `context_window`, or an alias's own), `"derived"` (an alias's smallest stated target window) or `"default"` (the 262144 default, or an alias answer resting on a default target). Absent when `context` is. Added to schema 3 without a bump. |
| `price.time_priced` | True when the model has time-windowed prices, so the figures are those in force at `generated`. |
| `kind` | `"alias"` on an alias row, absent on a model row. |
| `targets` | An alias row's targets in the alias's order, each `{"id", "order", "provider_id", "location", "state", "context", "context_source"}` (the target row's own window and source; both absent when its row has none). Absent on a model row. A redirect row (#687) carries its target alias's targets. |
| `redirect_to` | An alias row's redirect target (`alias/<new>`, left by `wt-model alias rename`); absent on every other row. The row stays launchable; a client names it in a launch note and `wt-model profile slots repoint` moves profiles off it. Added to schema 2 without a bump. |

**Alias rows** (#596). Each registry `[[aliases]]` entry is one row:
`id` and `gateway_id` are the alias id, `provider_id` and `family` are
`alias`, `model_name` is the name after `alias/`, `registered` is true,
`order` follows every model's, there is no `price`, and the score fields
(`score_display`, `score_sort`, `score_label`, `score_summary`, `score_rated`,
`confidence`) are copied from one target: among the targets with the lowest
`order`, the one with the lowest `score_sort`, a target with no score counting
as the lowest and a tie keeping the first listed. An alias row has no
`identity_name`, `identity_family` or `score_inherited`. `context` is the alias's own `context_window` when it states one (`context_source` `"set"`), else
the smallest window over all targets (`"derived"`, or `"default"` when a default target sits at the minimum). `location` is `local` only when the lowest-order
targets include a local target, else `cloud`. An alias may have several local
targets (#690); the action then reads all of them. The action: `start`
when any local target must start, or runs while the alias id is not routed
(the start re-runs its route write, which adds the alias's rows); `launch`
when a target is servable and the alias is routed; `block` when a target is
servable but the alias is not routed (`run 'wt-model litellm sync'`); `start`
when any target can start; else `block`, naming each target's reason. The
state follows the action, as on every model row: `launch` is `running`,
`block` is `blocked` (with `block_reason`), and `start` is `stopped`, or the
local target's own state (`stopped`, `loading`, `unknown`) when exactly one
target needs the start, else `loading` if any target is loading, else
`stopped`. So a servable alias that is not routed reads `blocked`,
a local target running while the alias is not routed reads `stopped` with
`start`, and a `local` alias whose local target is blocked but whose routed
cloud target is servable reads `running` with `launch`. A malformed alias is a
`block` row naming its fault. Only an id under `alias/` is ever an alias on the
server: a hand-edited malformed alias whose id lacks the prefix gets no row,
and a start, stop or client session naming that id reaches the model with that
id, if any. An older client (from before aliases) ignores `kind` and
`targets` and reads an alias row as a model of provider `alias`: an agent
allowed every provider (each agent a session synthesizes) finds it eligible,
so a launch with no `-M` counts it among the launchable models (one model plus
an alias over it is then "multiple models match"), and
a launch of it goes to the gateway under the alias id, which LiteLLM routes;
an agent whose `config.toml` listed its providers never saw it (that older behavior is gone: a current client derives eligibility from the row, and offers an alias to every agent but agy, to claude alone when a target is on the subscription).

A newer client against an older server may declare a window for claude that
no registry value set, so update the server before its clients.

The catalog's `session_tokens` object counts the live client sessions by the
name of the token that registered each (`{"default": 1, "vm-build": 2}`; a
session counts once, however many models it lists, and one registered without a
name is left out). The server takes the name from the authenticated request,
never from the body, and sends the object (empty when no session is live)
whenever it reports names; a server that predates it omits the member, which a
client reads as unknown, not none. It is a name only, never a value or a
fingerprint (but any valid token can read the catalog, so a non-admin named
token sees which names hold live sessions, as it already sees `spend` and `usage`), and it is held in memory with the sessions: a restart empties it.
`wt-model token revoke` and `rotate --name` read it to say which sessions the
token's end can cut off. No schema or epoch bump: the member is additive.

The catalog's `scores` object is always present: `{"scorer", "generated_at",
"problem"}`, each key omitted when empty, so `{}` means there is nothing to report
(a host with no scores file sends `{"problem": "no scores file"}`). `scorer` and `generated_at` come from the scores file's header
([wt-scores.md](wt-scores.md)); `problem` is one line saying why scores are
missing or partly unusable (`no scores file`, `scores file cannot be read`,
`scores file is not a regular file`, `scores file is over 16 MiB`,
`scores file is not valid TOML`, `scores file has no integer schema (wt reads
schema 1)`, `scores file schema N is not supported (wt reads schema 1)`,
`scores file has no usable entries`, or `scores file was written against
identity catalog "A", this one is "B"`; and, appended after a `; ` to any of
these or alone, `the host's [scoring] file setting is unusable (see wt-model
model list); the default scores file is used` while serve ignores a refused
`[scoring]` setting). The key list is the host's: the
file's path never goes on the wire, and a path a problem line might name is
replaced by `the scores file`. Every string is one printable line (`scorer` and
`generated_at` at most 40 runes, `problem` at most 200).

The catalog's `pricing` object is present exactly when some model is priced
from OpenRouter; its `updated` is the RFC 3339 time of the newest price stamp
and is absent when prices were never refreshed. A resident listed in a job's
`others` carries a `figure`: the memory it holds, as wt words it.

A request body may carry fields this server does not know (ignored), may be
empty (an empty object) and is limited to 1 MiB. A body that is not JSON, or
that carries data after its first JSON value, is a 400 `bad_request`.

## Errors

**Control API.** Every non-2xx answer is `{"error": {"message": "...",
"code": "..."}}`, and a failed job carries the same object under its result. A
path or method the control API does not route also answers this object, with
`Allow` set on a 405.

| Status | Code | When |
|---|---|---|
| 400 | `bad_request` | A body that is not valid JSON or has trailing data, a missing `model`, an empty client session id, a `usage` `since` that is missing, not whole seconds or outside 60 to 7776000 |
| 401 | `unauthorized` | The token is missing or wrong |
| 403 | `forbidden_scope` | `stop` or a job `cancel` from a valid named token without the `admin` grant ([Named client tokens](#named-client-tokens)); the message is fixed text with no name or value |
| 404 | `not_found` | No such control endpoint |
| 404 | `unknown_model` | `resolve` of an id nothing knows. With a [local-only token](#local-only-tokens), also `resolve`, `start` or `stop` of a model it may not use, or an `others.stop` id that cannot be a local model |
| 404 | `unknown_job` | A job id, polled or cancelled, the server does not hold: unknown, finished and dropped from the list, or the server restarted |
| 405 | `method_not_allowed` | The path exists for other methods |
| 410 | `unknown_session` | A heartbeat for a client session that is unknown or lapsed: register again |
| 503 | `spend_not_configured` | `spend`: nothing names the LiteLLM database (see `wt-model litellm` for where wt looks); the message is the fixed text `spend is not configured on the model server`, never the wrapped error, which can name host paths |
| 503 | `spend_unavailable` | `spend`: the database is named but could not be queried; the message is `spend unavailable: <reason>` and never carries the connection string |

A job that cannot do what was asked finishes `failed` with one of these
codes in `result.error`:

| Code | Meaning |
|---|---|
| `occupied` | Another model occupies the server; `occupants` names them. Post the start again with `allow_replace` to replace them. |
| `others` | Other resident models would be stopped; `others` lists them, `others_unknown` those it could not identify. Post again with an `others.stop` answer. |
| `occupancy_unknown` | It cannot tell what the provider is serving. |
| `in_use` | Live client sessions use the model (`sessions` names them). Post the stop again with `confirm_in_use`. |
| `blocked` | The model cannot start here; the message says why. |
| `stopped` | The model started, then was gone again (stopped by another wt, or died) while the LiteLLM routes were updated. |
| `unknown_model` | Nothing knows the id. |
| `failed` | The start or stop did not work; the message says why. A cloud model has nothing to start or stop and fails this way. |
| `cancelled` | The job was cancelled. |

A stop the provider accepted but has not finished (ollama) is a succeeded job
whose step text begins `still finishing: ` followed by the engine's text (the
constant `modelapi.StepStillFinishing`); it is not an error.

**Gateway.** An error the gateway itself writes is OpenAI-style, because
agents parse it: `{"error": {"message": "...", "type": "...", "code":
"..."}}`. Whatever LiteLLM answers passes through untouched, except to a
[local-only token](#local-only-tokens) (below). The four `subscription_*` 403s
answer only a request that carries the `x-wt-model-token` header (the header
mode, which forwards the client's own claude.ai login; a request without the
header is served by the token swap). Each message is fixed
text and never carries a header value.

| Status | Code | Type | Message | When |
|---|---|---|---|---|
| 401 | `unauthorized` | `authentication_error` | `missing or wrong bearer token` (the control API's wording) | The token is missing or wrong. In the header mode: the header is not exactly one value equal to a current token (an empty or second value included, even beside a valid `Authorization: Bearer TOKEN`), or `Authorization` holds any current token itself |
| 403 | `subscription_token_scope` | `permission_error` | `this token may not use the subscription; ask the host for one made with --header-mode` | In the header mode, the token is valid but a named token without the `header_mode` grant ([Named client tokens](#named-client-tokens)); checked before the host switch and the peer, so it does not depend on either. An unknown token is the 401 |
| 403 | `subscription_off` | `permission_error` | `subscription passthrough is off on this model server` | The header is valid but the host has not turned the mode on (off by default); a wrong header is the 401, so the mode is not disclosed |
| 403 | `subscription_insecure` | `permission_error` | `a Claude login is accepted only from a loopback peer or over TLS` | The peer is neither loopback (`127.0.0.0/8`, `::1`, `::ffff:127.x`) nor a TLS connection to wt-model itself, or a forwarding header refuses: any `X-Forwarded-Proto` value or `Forwarded` `proto=` element that is not `https`, or, from a loopback peer, any `X-Forwarded-For`, `X-Real-IP` or `Forwarded` `for=` element naming a non-loopback client while no proto indicator says `https`. Forwarding headers are only ever read to refuse |
| 403 | `subscription_no_login` | `permission_error` | `the Authorization header is not a Claude login (Bearer sk-ant-oat...)` | In the header mode, `Authorization` is present and is not one `Bearer sk-ant-oat…` value (an API key, any other string, two values). An absent `Authorization` is forwarded absent |
| 404 | `not_found` | `invalid_request_error` | `path is not served by the gateway` | A path the gateway does not serve (checked after the token, both modes) |
| 503 | `proxy_unavailable` | `api_error` | `model proxy is restarting` | LiteLLM cannot be reached; with `Retry-After: 5`. For a local-only token also when its routes, its settings or the models a provider has cannot be checked (serve's stderr says why) |

These answer only a [local-only token](#local-only-tokens):

| Status | Code | Type | Message | When |
|---|---|---|---|---|
| 400 | `bad_request` | `invalid_request_error` | what is wrong with the body | Not one JSON object, a key named twice, no `model`, more than 1,000,000 values or 200 levels |
| 403 | `local_only_refused` | `permission_error` | `this token may use local models only, and the gateway does not accept <what>` | A body field, tool or content type, query, `Content-Type`, `Content-Encoding` or upgrade that is not listed; `<what>` names it |
| 404 | `unknown_model` | `invalid_request_error` | `unknown model "<id>"` | A model the token may not use, one that does not exist, or a local one LiteLLM has no local route for |
| 503 | `local_key_unavailable` | `api_error` | `local-only requests are refused: the model server has no usable key that stores no prompts` | A `POST` with no checked [local key](#the-local-key); with `Retry-After: 5`; serve's stderr says why |
| 408, 413 | `bad_request` | `invalid_request_error` | `the request body took too long to arrive`, `the request body is too large` | Over 60 seconds, over 32 MiB |
| 503 | `proxy_unavailable` | `api_error` | `too many request bodies are arriving at once; try again` | Over the limits on bodies arriving; with `Retry-After: 5` |

An error from LiteLLM keeps its status and `Retry-After` and gets a fixed
message (in the Anthropic shape on `/v1/messages`). A prompt that does not fit
reads `prompt is too long: ...` with the code `context_length_exceeded`, which
most agents look for.

In the header mode the upstream request loses `x-wt-model-token` and
`x-api-key`, keeps the client's `Authorization` (the login) and
`anthropic-beta` as sent, and gets `x-litellm-api-key` set to the host's
LiteLLM key (a client's own value is replaced).

## Jobs and client sessions

A start or stop is a job: the request answers 202 at once and the client polls
`GET /control/v1/jobs/{id}`. Jobs run one at a time, in memory; a job goes on
if its client disconnects, and after a server restart all jobs are gone and
state is re-derived from live probes. The server never asks a question: a
prompt becomes a typed error the client answers by posting again.

- **One start per model.** A start of a model whose start is already queued
  or running joins that job: the answer is its id, and it runs once. A start
  of an alias with one local target is keyed by that target, so it joins a start
  of that model (and the reverse); the job's `model` is the target id. An alias
  with several local targets (#690) is keyed by its own id, and auto-stop treats
  every target of a running start as pending, so none is forgotten or stopped
  under it. It waits for the
  target to answer through the gateway, then checks that LiteLLM lists the
  alias's row for it: a missing row fails the job only when the gateway does
  not list the alias id at all, otherwise it is one `warning:` step. An alias
  with no local target answers `failed` (nothing to start). A start of an alias
  with several local targets starts them one after another, in (order, file
  position) order, each through the same per-model path (catalog row, the
  engine's own memory and occupancy checks, settle, wait for the gateway), and
  reports `starting <id> (i of n)`. A target already running and routed is
  skipped, so re-posting after answering an `occupied` or `others` problem
  resumes instead of restarting. After the last start the job re-reads the
  inventory and fails, naming the model, if a later start displaced an
  earlier one (a Pool eviction). There is no rollback on a partial failure:
  the message names the targets that started, the one that failed and why,
  and says to run the start again. Cancelling stops between targets. A stop of
  an alias id stops nothing and names every local target ("stop A and B"). The
  joining request's own `allow_replace` and `others` are ignored; the job keeps
  the answers of the request that created it, so a replace another client
  agreed to goes ahead for both. A start that has already been cancelled is
  not joined: the new request queues a job of its own. A stop is never joined.
- **Retention.** A finished job stays readable until 100 later jobs have
  finished; after that, or after a server restart, its id answers 404
  `unknown_job`, for a poll and a cancel alike.

A client session is a client-chosen id plus the models it uses.

- A client session lives while its last heartbeat is within the TTL of 60 seconds.
  The server enforces only the TTL; clients heartbeat every 20 seconds so two
  missed beats still leave it live.
- A heartbeat adds models; removing one is a new register.
- Ending a client session, or letting it lapse, starts the idle clock of the models
  only it used.
- A client session that names an alias also uses the alias's current local
  target, read from the registry at each scan and request: a re-point is seen
  without registering again. While the session is live the target counts it
  as a user (and the target's idle clock follows the session's heartbeats, so
  after a re-point the old target is stopped once idle past the grace);
  after it ends the target's idle clock is the alias's.

**Auto-stop.** Every 30 seconds the server scans for local models to stop. A
model stops when some client session registered it at some point, no live client session
uses it now, its idle clock is at least `--idle-grace` old, no job for it is
queued or running, wt can stop its provider and the probe of that provider is
trusted. A successful start restarts the model's idle clock. A cloud model, and a model started by
hand on the host that no client session ever registered, is never auto-stopped. After a
restart of the server the registry is empty, so nothing is auto-stopped until
a client session registers again.

The registry also forgets: a registered model that a trusted probe shows not
running, that no live client session uses, that has no job queued or running
and whose idle clock is at least `--idle-grace` old is dropped from it. A
model auto-stopped (or stopped any other way) and later started by hand on
the host, or by `llmbench provider isolate`, is then left alone like any
model no client session registered. A client session registers before it
asks for a start, and a job is kept however that session then fares: it
lapses after its TTL while the job may still be waiting, and a model
forgotten then would start unseen (a forgotten model never comes back) and
never be auto-stopped.

The stop is an ordinary stop job, so a client session that registers between the
scan and the stop still blocks it. On an Exclusive provider (a server that holds one
model at a time, such as mtplx) the stop takes the whole server, so every
client session on any model of that family counts as a user, both for auto-stop and
for the `in_use` check of an explicit stop.

## Startup and shutdown

Once it is listening the server prints one line on stderr, the only
machine-readable startup signal. `<addr>` is the bound address, so port `0`
prints the real port:

```text
wt-model: listening on <addr> (gateway /v1, control /control/v1)
```

With TLS the line is the same (the address, no scheme). The TLS state
([Native TLS](#native-tls)) and the header mode are reported on their own
lines after it, TLS first.

Right after that line it reconciles the LiteLLM routes once, as
`wt-model litellm sync` does, through the same pair (local routes in
LiteLLM's database): a database that was wiped is repopulated the next
time `wt-model serve` starts, without waiting for the next start or stop (a
proxy restart keeps its database rows and runs no sync). It runs beside the
serving, so sessions can reach the server meanwhile, and only when it can see
the database: it first waits up to 90 seconds for the proxy to answer (at
login the proxy and its database start after the server listens) and then
lists the database. A proxy that does not answer, or a listing that fails,
skips the whole sync with one line and changes nothing:

```text
wt-model: warning: LiteLLM routes not synced at start: <why>; nothing was changed (run 'wt-model litellm sync' once the proxy answers)
```

Otherwise each change is a `wt-model: start route sync: <id>: <action>` line
on stderr and each warning a `wt-model: warning: start route sync: …` line; a
sync that fails is one `wt-model: warning: LiteLLM routes not synced at
start: …` line. None of them stops the server, and no `config.yaml` at all
(LiteLLM not set up on this host) is silent. The sync never restarts the proxy
itself: when it changed `config.yaml` (the first `store_model_in_db`, the
move of wt's rows to the database, a route the database could not carry) it hands the one restart it
owes to the same queue the start and stop jobs' restarts use, so two restarts
never run at once.

It prints nothing on stdout and nothing when it stops. On SIGINT or SIGTERM it
shuts down in order: the auto-stop loop, the HTTP server (up to 10 seconds
for open requests), the running job (up to 30 seconds), then every LiteLLM
restart a route write or the start-up sync handed off (each runs to its end,
one at a time; a restart can wait up to 3 minutes for a request in flight),
then the start-up sync if it is still running (its waits for the proxy end
with the signal, and it restarts nothing itself, so this costs at most the
config.yaml write in progress), and last any restart that sync handed off
meanwhile. It exits 0. A second signal during a hung
shutdown kills it.

While it runs the server keeps a runtime record, `~/.config/wt-model/serve.json`
(in the wt-model home, so `XDG_CONFIG_HOME` moves it), which is how a host
command finds the live server: it is read by `wt-model stop`, which asks the
server named there for its client sessions before stopping a model they use
([wt-start-stop.md](wt-start-stop.md#in-use-confirmation)). It holds the record version, the server's pid,
the bound listen address, the absolute path of the token file and the start
time; never the token itself or any key:

```json
{"version": 1, "pid": 4242, "listen": "127.0.0.1:8787", "token_file": "/Users/user_name/.config/wt-model/server.token", "token_dir": "/Users/user_name/.config/wt-model/tokens", "started": "2026-11-19T10:00:00Z"}
```

| Key | Meaning |
|---|---|
| `version` | the record format, `1` |
| `pid` | the serving process |
| `listen` | the bound address the listening line printed |
| `token_file` | the token file's absolute path (never the token) |
| `started` | the start time, UTC |
| `token_dir` | the absolute directory of named client tokens serve watches (it may not exist yet), never a token; absent with `--token-dir ""`. Additive: the version stays `1` |
| `tls_cert` | only while serve speaks TLS: the certificate's absolute path (never the key's). A host command then dials `https://`, trusting exactly this file. Absent for plain HTTP, the expired-certificate fallback included. Additive: the version stays `1` |

The file is mode 0600 (the home is made 0700 only when serve has to create it;
an existing home keeps its mode) and is written (atomically) before the
listening line, so whoever saw that line can read it. A record that cannot be
written is one `wt-model: note: could not write the runtime record (…)` line on
stderr and the server goes on serving; host commands then cannot see its
client sessions. On a clean stop (SIGINT or SIGTERM) the server removes the
record only when it still names its own pid; a second serve overwrites the
record, and the first one's exit then leaves the second's in place. A serve
that cannot bind its address neither writes nor removes it. A killed server
leaves its record behind. `wt-model stop <provider>|--all` reads the record to
ask the live server for its client sessions; a record whose pid is no longer
running is stale and is not asked (another process may hold the port now).
A stale record (or one that cannot be read) is one note on stderr and the
stop goes on without asking about any model; a server that is running but
cannot be asked makes the stop ask before stopping anything
([wt-start-stop.md](wt-start-stop.md#in-use-confirmation)):

```text
wt-model: note: could not read client sessions from the model server (the model server (pid 4242) is not running: stale record) — models they use are stopped without asking
```

No record at all (no server running) is silent: there is nothing to ask.

## Known limits

- **The only model limit per client is local-only.** Any other token opens every
  inference path and every model LiteLLM routes; there is no list of models per
  client ([Local-only tokens](#local-only-tokens)).
- **TLS encrypts the hop; it does not identify the client.** The shared
  token is still the only authenticator: with TLS on a LAN, any holder of it
  can send header-mode requests, forwarding whatever login they carry.
- **A same-host plain-HTTP forwarder is undetectable** when it adds no
  forwarding header ([Where it runs](#where-it-runs)): a LAN client behind it
  looks like a loopback peer.
- **Behind `tailscale serve` or another same-host terminator the peer check
  is advisory**: every client looks like the terminator, so the token and the
  network's access rules are the controls
  ([Behind a same-host terminator](#behind-a-same-host-terminator-the-peer-check-is-advisory)).
- **An older `wt-model litellm set` or `wt litellm set` drops `[gateway]`**, and with it TLS and
  the subscription passthrough, at the next serve restart.
- **A session still on `http://` after TLS is turned on has already sent its
  token in clear** by the time it shows the "the model server speaks https"
  hint (Go writes the whole request before the server's 400): rotate the
  token on the host ([The token file](#the-token-file)).
- **An expired certificate turns TLS off at the next serve start** rather
  than stopping serve, so remote `https://` sessions and remote header mode
  stop working until the certificate is renewed and serve restarted
  ([Renewal and rotation](#renewal-and-rotation)).
- **A header-mode claude over an `http://` gateway gets the gateway's host
  added to `NO_PROXY` and `no_proxy`** (appended to an inherited value,
  never replacing it; when only one spelling is inherited, the other
  spelling starts from the inherited one; an IPv6 literal in both forms,
  `::1` and `[::1]`), so
  an inherited `HTTP_PROXY`/`HTTPS_PROXY`/`ALL_PROXY` does not carry the
  login and the wt token in clear through a proxy. A live check
  (#597, 2026-11-23) found the gateway request bypassing a proxy set through
  `HTTP_PROXY`/`HTTPS_PROXY`/`ALL_PROXY`, while Claude Code's other traffic
  (telemetry, update and auth checks to Anthropic) still used it; it could
  not tell this addition from Claude Code's own loopback handling.
- **The client uses no environment proxy.** The control and gateway calls ignore `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY`, so the bearer token and the prompts go straight to the `[model-server]` url and never to a third party. A session machine that can reach the server only through a proxy cannot use it.
- Config is read per request, job and scan, so `wt-model model …` and `wt-model cloud-sync`
  edits show without a restart.

## Wire contract

The request and response shapes are pinned by
[`docs/contracts/model-api.sample.json`](contracts/model-api.sample.json),
held by the `internal/modelapi` tests; its `usage` member is the answer of
`GET /control/v1/usage` (`modelapi.UsageReport`), and the same report's two
CLI documents are `usage-report.sample.json` and
`usage-report.unavailable.sample.json` ([wt-usage.md](wt-usage.md#--json)).
