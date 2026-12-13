# wt sessions and the model server

Every `wt` run that needs a model is a **client session** of a model server
(`wt-model serve`, [wt-model-server.md](wt-model-server.md)): the catalog the
pickers show, the `-M` pin, a start or stop, `wt smoke` and the usage report
of `wt usage` all come from that server, and every agent reaches its model
through the server's gateway. The session reads `config.toml` only, never
`registry.toml`, LiteLLM's `config.yaml` or a local provider, and it never
reads the LiteLLM key.

A wt session never starts a model server, never guesses an address and never
falls back to anything local. It works from a stored **mode**: `native` (no
model server), `local` (a `wt-model` on this machine) or `remote` (one
elsewhere), chosen on the Mode tab of `wt config`
([wt-config.md](wt-config.md)); a local server is set up with `wt-model
setup` ([wt-model-server.md](wt-model-server.md)). With no mode chosen anywhere, a command that
needs a model refuses before anything starts, and on a terminal the first
launch that needs a model opens `wt config` on that tab once (the "first-run
gate", below). With native mode chosen, a launch that asks for no model runs
the agent natively instead (see "Native launch" below). ("Client session" is
the server's record of one wt run; a "wt session" is a launch that claims a
worktree.)

## Configuration: `[model-server]`

The model server is named in `~/.config/agent-wt/config.toml` (or
`$XDG_CONFIG_HOME/agent-wt/config.toml`). The Mode tab of `wt config` (or,
for local mode, `wt-model setup`) writes the table, and you can still edit it by hand:

```toml
[model-server]
mode = "remote"
url = "http://127.0.0.1:7801"
token_file = "~/.config/agent-wt/remote-model-server.token"
```

| Key | Meaning |
|---|---|
| `mode` | `native`, `local` or `remote` (case-insensitive). Absent means no mode is chosen: a command that needs a model refuses (below). A stored `local` or `remote` still needs `url` and `token_file`; with `url` or `token_file` set and no `mode` the mode reads as `remote`. Any other value refuses: `mode under [model-server] is "X"; it must be one of native, local, remote`. |
| `url` | The server's address, as `wt-model serve`'s banner prints it. |
| `token_file` | A file holding the server's bearer token, mode `0600` (a file group or other can read is refused). `~` is expanded. |
| `ca_file` | Hand-edited only (the Mode tab keeps it and never sets it). A PEM file of extra trusted certificates for an `https://` server, added to the system roots: for a server with a self-signed certificate, a copy of its certificate (`server.crt`, never the key). Absolute or `~/`: a relative path here is refused, since it would resolve against whatever directory wt runs in. Ignored, with one `wt: note: ca_file is ignored for an http url`, when the url is `http://`. See [TLS](#tls). |
| `subscription` | Hand-edited only (the Mode tab keeps it and never sets it). `true` opts this machine in to sending its own claude.ai login to the model server for a Claude subscription model; absent or `false` refuses every such launch. See [Claude subscription (header mode)](#claude-subscription-header-mode). |
| `token` | Never used for auth. Its presence is not inert: while it is set a save writes `config.toml` 0600 (and never loosens an existing stricter mode), and a command that needs a model refuses with the inline-token problem (below) until the token moves into a `token_file` (in native mode it is ignored, with one `wt: note:` asking you to remove it). |

What the tab writes: for `remote`, the table above, with the token in a
0600 file (`~/.config/agent-wt/remote-model-server.token` unless you name
another, or paste the token and the tab writes it there); for `local`, the
same table pointing at `http://<listen>` with the token file
`~/.config/wt-model/server.token` that the `wt-model` LaunchAgent
(`local.wt-model.serve`) also uses, and the LaunchAgent itself; for
`native`, `mode = "native"` with no url or token. Doing it by hand, make a
token file once. On one machine running both sides, the server
(`--token-file`) and the session (`token_file`) name the same file,
`~/.config/wt-model/server.token`:

```bash
mkdir -p ~/.config/wt-model; umask 077; head -c 32 /dev/urandom | base64 > ~/.config/wt-model/server.token
```

On a machine that only runs sessions, the session's copy of the server's
token is `~/.config/agent-wt/remote-model-server.token` (same content, mode
0600), and `wt-model serve` on the server machine keeps reading its own
`~/.config/wt-model/server.token`; the layouts are in
[../../docs/guides/13-deployment-use-cases.md](../../docs/guides/13-deployment-use-cases.md).

A token is never shown; a fingerprint (8 hex characters of a domain-separated
SHA-256 of it) says whether two copies are the same. On the machine that runs
the server, `wt-model token status` prints the server's file fingerprint,
whether the running server holds that token, and which client copies on that
machine match; `wt-model token rotate` replaces the token with a generated one,
restarts the server onto it and names the files and holders that still have the
old one (running sessions must be relaunched; a remote client needs the new
token). On a client, `wt token import` saves the token and points the session
at it; on the server host, `wt-model token copy-to HOST` sends it to that
importer over ssh. The host commands are described in
[wt-model.md](wt-model.md#wt-model-token), and the client command below.

### Environment overrides

| Variable | Overrides |
|---|---|
| `WT_MODEL_MODE` | `mode`: `native`, `local` or `remote` (case-insensitive); anything else refuses: `WT_MODEL_MODE is "X"; it must be one of native, local, remote`. Wins over everything below. |
| `WT_MODEL_URL` | `url` (a url containing an `@` refuses; see [The refusals](#the-refusals)) |
| `WT_MODEL_TOKEN_FILE` | `token_file` (and `WT_MODEL_TOKEN`) |
| `WT_MODEL_CA_FILE` | `ca_file`; a relative path here is taken from the current directory (you typed it in your shell), and an empty value is the same as unset |
| `WT_MODEL_TOKEN` | the token itself, as a literal; used when `WT_MODEL_TOKEN_FILE` is unset, and wins over `token_file` |
| `WT_NO_VERSION_WARN` | any non-empty value silences the build-difference warning (see [Client and server builds](#client-and-server-builds)); it overrides no setting |

The environment wins over the file, highest first: `WT_MODEL_URL`, then
`WT_MODEL_TOKEN_FILE`, then `WT_MODEL_TOKEN`.

The effective mode is, in order: a valid `WT_MODEL_MODE`; else `remote` when
`WT_MODEL_URL` and a token (`WT_MODEL_TOKEN_FILE` or `WT_MODEL_TOKEN`) are
both set (the pair overrides a stored `mode`, native included); else the
stored `mode`; else `remote` when any url or token is set anywhere (a
half-configured server, which refuses naming the missing setting); else
unset.

## The refusals

A command that needs a model and finds no model server refuses with one line
and exit 1. With no mode chosen anywhere (no `mode` under `[model-server]`, no
`WT_MODEL_MODE`, no url or token) it begins `no model server is configured`
and names `wt config` and `WT_MODEL_MODE`:

```
wt: no model server is configured — choose a mode: run wt config (Mode tab) or set WT_MODEL_MODE to native, local or remote; nothing was launched
```

On a terminal a launch that needs a model does not refuse at first: this is
the **first-run gate**. The first launch with the mode unset opens `wt config`
on the Mode tab, once per run and before anything is created; when
you quit with a mode chosen the launch goes on (after `wt-model setup`, when
you chose local and answered `y` to running it; a setup that fails prints
`wt: warning: wt-model setup did not finish: …` and the launch still goes on), and with none still chosen it
ends with `no model-server mode chosen — nothing was launched` (exit 1). The
gate never opens for a stored or environment mode, even an invalid one, and
never without a terminal: a script gets the refusal above. A command agent
needs no mode: `wt -A shell` never opens the gate, while a bare `wt` on a
terminal opens it before the agent picker, even when you meant to pick
`shell`.

In native mode it is `wt: no model server is configured — native mode has no
model server; change the mode in wt config; …`. In local or remote mode (or
with only a url or a token set, which reads as remote) with a setting missing,
the line starts `no model server is configured; [litellm] is no longer used by
wt`, `the model server url is not configured` or `the model server token is not
configured`, then `— set url and token_file under [model-server] in config.toml
(or WT_MODEL_URL and WT_MODEL_TOKEN_FILE), or choose the mode in wt config
(Mode tab): native, local or remote`. A server that does not answer its
ping adds the mode's way out: for local, `start it with wt-model setup or
run wt-model restart`; for remote, the url
it tried and `check the server there, or change the url or mode in wt config
(Mode tab)`. The last clause says what did not happen, per command:
`nothing was launched` (a launch that asks for a model: `-M`, `-T`, `-F`), `nothing was started`
(`wt start`), `nothing was stopped` (`wt stop MODEL`), `the job was not read`
or `nothing was cancelled` (`wt job`), `nothing was run` (`wt smoke`),
`nothing was listed`
(`wt model list --server`), `no candidates were listed` (`wt profile slots candidates`) and `nothing was
shown` (`wt profile show -M ...`).

The other refusals of a configuration that cannot be used, each exit 1 with
the same last clause:

- A url (from `WT_MODEL_URL` or `url` under `[model-server]`) that contains
  an `@` anywhere, with or without a scheme: `the model server url contains
  an @ (read as a user:password); wt does not use credentials in the url: use
  a token file (WT_MODEL_TOKEN_FILE or token_file under [model-server])`. No
  part of the url is shown and no request is made; the rule is the Mode
  tab's (any `@`, no parsing). A path that needs an `@` takes `%40`.
  Native mode resolves no url, so it never refuses this.
- A url with no host, or one that does not parse: `the model server url does
  not parse as a url with a host (it is not shown) — write it as
  http://HOST:PORT under [model-server] in config.toml, or in WT_MODEL_URL`.
- An inline token: `[model-server] token is not used for auth — while it is set wt writes config.toml 0600, and no save loosens an existing stricter mode — move the token into a file with mode 0600, set token_file, and remove the token key`.
- A token file group or other can read: `token file PATH is accessible by
  group or other (mode MODE); run 'chmod 600 PATH'`, then `check token_file
  under [model-server] in config.toml` (or `check the file
  WT_MODEL_TOKEN_FILE names` when the variable named it). A missing, empty
  or unreadable file names the path and the reason the same way.
- A server that does not answer, refuses the token, or speaks another API
  version: the address tried and the reason, never a fallback. A refused
  token (401) says where the token came from and the way to a rotated one:

  ```text
  model server at ADDR refused the token (missing or wrong bearer token) from PATH (config token_file) — if the server's token was rotated, get the new one: on the server host run `wt-model token copy-to THIS-HOST`, or here `wt token import`; if not, check token_file under [model-server] in config.toml and that the server was started with the same token
  ```

  In local mode the rotation clause instead names commands that work on this
  machine: run `wt-model token status`, then `wt-model restart` if its token
  file is newer, make the token source match and relaunch the session. It does
  not name `wt token import`, which local mode refuses. The heartbeat's
  recovery note makes the same local/remote distinction.

  From `WT_MODEL_TOKEN_FILE` it names that variable as the source; from the
  literal `WT_MODEL_TOKEN` it says `from WT_MODEL_TOKEN — unset it to use the
  token file under [model-server], or set it to the server's current token`.
  The heartbeat's note names the same source in its check clause (`check
  token_file under [model-server] in config.toml, which names PATH`, `check
  PATH, the file WT_MODEL_TOKEN_FILE names`, or `check WT_MODEL_TOKEN: unset
  it ...`). The Mode tab's check of a typed token file says `from PATH (the
  token file entered)`, and the Setup tab's local check, which reads
  wt-model's own token file, says `from PATH (wt-model's own token file)` with
  the `wt-model token status`/`wt-model restart` recovery. A host command, and
  a check of a pasted token, know no source and keep the old bare text.
- A `ca_file` that cannot be used, before any request: one that is not a
  readable regular file (or is larger than 1 MiB), `ca_file <path> holds no
  PEM certificate`, `ca_file <path> holds a private key: copy only the
  certificate`, and a relative `ca_file` in `config.toml`.
- A TLS failure: one hint per cause ([TLS](#tls)).

A launch on a Claude subscription model has six more refusals of its own
([Claude subscription (header mode)](#claude-subscription-header-mode)).

A `config.toml` that does not parse is the launch's `config error: ... (run
`wt config` to repair)`, also exit 1.

## TLS

A model server can speak TLS itself (`[gateway] tls_cert`/`tls_key` on the
host, [wt-model-server.md](wt-model-server.md#native-tls)). A session then
uses an `https://` url and verifies the server's certificate against the
system roots plus `ca_file` (or `WT_MODEL_CA_FILE`). Nothing skips the
check: there is no flag or variable that turns it off, and TLS 1.2 is the
floor. For a self-signed server certificate, copy the certificate file to
this machine and name it as `ca_file`; on the server machine itself,
`ca_file` is the `tls_cert` path (`wt-model setup` prints the line to add).

A certificate in `ca_file` that is a CA without name constraints gets one
`wt: note:` line: it can vouch for any host, Anthropic's included.

Each TLS failure is one hint, exit 1:

| Cause | Hint |
|---|---|
| The certificate is not trusted | `the model server's certificate is not trusted: set ca_file under [model-server] in ~/.config/agent-wt/config.toml (or WT_MODEL_CA_FILE) to the server's certificate` (naming the `ca_file` when one is set) |
| It does not name the url's host | `the certificate does not name <host>: regenerate it with a subjectAltName for that host (an IP needs an IP SAN)` |
| It is outside its dates by this machine's clock | `the model server's certificate expired on <date>` (or `is not valid until <date>`), then `: check both machines' clocks, or renew it on the host (replace tls_cert and tls_key, restart serve)` |
| `https://` to a plain-HTTP server | `the model server speaks plain http, not https: …`, which also says that serve falls back to plain HTTP when its certificate expired |
| `http://` to a TLS server | `the model server speaks https: use https://<addr> in [model-server] url; this request already sent the token unencrypted to <addr>`, plus `; rotate the token on the host (wt-model token rotate)` when the host is not loopback |

A hint that names a config file shows the resolved path: with `XDG_CONFIG_HOME` moved it replaces the `~/.config/agent-wt/config.toml` quoted above.

The `http://`-to-TLS case is the one where something was sent: the whole
request, the token included, crossed the network before the server's
answer. Rotate the token when the server is on another machine.

When the server was set up for TLS but its certificate's dates turned TLS
off at its last start, its ping carries `tls_off`, and the session prints
once:

```text
wt: note: the model server's TLS is off (certificate expired 2026-11-01); this connection is plain http
```

(Illustrative date.) A session on an `https://` url gets the plain-HTTP hint
instead, since the server no longer speaks TLS.

For claude and pi over an `https://` gateway with `ca_file` set, wt also sets
`NODE_EXTRA_CA_CERTS` to the `ca_file` path, so the agent trusts the same
certificate ([claude-wt.md](wt-agents/claude-wt.md#authentication--credentials)).

## Client and server builds

When the server's ping reports a build that differs from this client's, wt
prints one line on stderr, once per process, from every command that asks the
model server (launches, TUI picker launches included, `wt smoke`,
`wt start|stop`, `wt job`, `wt usage`, `wt model list --server`), from the ping it already
has (no extra request; nothing when the ping failed, the server reports no
version and no differing epoch, the client build is unstamped, or no model
server is configured). A different commit says to run `wt update`; a server
whose compatibility epoch the client lacks says so more strongly:

```
wt: warning: the model server runs v1.4-2-g0123456789ab, a different build than this client; update with 'wt update' (client) and 'wt-model update' (server)
wt: warning: this client and the model server (v1.5, epoch 2) are incompatible; run 'wt update' (client) and 'wt-model update' (server) before relying on it
```

(Illustrative versions.) The server's version and commit are cleaned before
they are printed (control and escape bytes dropped, line breaks folded to a
space), so the line stays one line. Stdout is never touched, so `--json`
output stays valid. Set `WT_NO_VERSION_WARN` to any non-empty value to
silence it; `wt version` shows the comparison on demand.

## Claude subscription (header mode)

A model on the `claude-subscription` provider (and an alias with such a
target) runs on your own Claude subscription, through the model server's
gateway. It is offered only to `claude`. While the server's mode is off, the
catalog degrades an alias whose first target is a subscription model to its
other targets, but a session still refuses to launch that alias (it has a
subscription target, so the subscription checks below apply and the mode is
off). It is different from a native launch:

- **Native** (`claude/native`, `claude/opus`, …) runs Claude Code with its
  own login straight to Anthropic: no model server, no gateway, no wt token.
- **Passthrough** (a `claude-subscription` model) runs Claude Code against
  the gateway in **header mode**. It keeps its own claude.ai login as its
  credential and sends the wt token in an extra header,
  `x-wt-model-token`. The gateway forwards the login to LiteLLM, which sends
  it to Anthropic. Because the whole session uses header mode, one Claude
  Code session can mix subscription slots with alias or local slots (a slot
  profile; [slot-profiles.md](wt-agents/slot-profiles.md)).

**Your own login only.** The subscription passthrough is for the person
whose claude.ai login it is: never point a machine with someone else's
login at your model server, and never share or pool a subscription through
one. wt cannot tell whose login a request carries.

**Opt-in.** The server's host turns the mode on
([wt-model-server.md](wt-model-server.md#subscription-passthrough)), and
each session machine opts in on its own, by hand:

```toml
[model-server]
subscription = true
```

A url wt considers safe for the login is `https://` (any host) or `http://`
to a loopback host (`127.0.0.0/8`, `::1`, or exactly `localhost`). A
remote server over plain `http://` cannot be used for the subscription: use
native TLS on the server, or a tunnel that arrives on loopback.

**The refusals.** Before anything is started or registered, every launch
path (`-M`, the picker, slot profiles, `wt smoke <id> --subscription`)
checks, in this order; each failure is exit 1 and reads
`wt: <model> uses your Claude subscription, but <reason> (nothing was started or registered)`:

1. **Opt-in:** `this machine has not opted in to sending its Claude login to a model server: set [model-server] subscription = true in ~/.config/agent-wt/config.toml`.
2. **Endpoint:** `the model server at <addr> is plain http to a host that is not loopback, so your Claude login would cross the network unencrypted: use an https url (native TLS) or a tunnel that arrives on loopback`. Decided from the url alone, before any request.
3. **Server:** `the model server at <addr> does not accept a Claude login: its subscription passthrough is off, or it is older than this wt (on the host: make install, set [gateway] subscription_passthrough = true in ~/.config/wt-model/config.toml, restart wt-model serve; or a hazard turned it off while serving, which the wt-model serve log names)`. An off server and an older one look the same. The model picker says the same for a blocked subscription row (`<id> uses your Claude subscription, but ` and this text), and not the server's own reason (an older server calls the row unmapped); a slot profile with such a row in a slot says it in that slot's place (`slot <slot>: <id> uses your Claude subscription, but ` and this text), and a server that accepts the login keeps each row's own reason. The picker's one-line mode line says the whole message only while it fits there; a row whose whole reason is wider shows `<id> uses your Claude subscription; passthrough off` (and a slot profile's, `slot <slot>: ` then that) instead of a text cut before its fix, and Enter still sets the whole message as the status.
4. **Launch profile and Node TLS:** `the profile for this launch sets <KEY>, which would replace the header wt sends or displace your Claude login: remove it from that profile` (the keys: `ANTHROPIC_CUSTOM_HEADERS`, `ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_API_KEY`, `ANTHROPIC_BASE_URL`, `CLAUDE_CODE_OAUTH_TOKEN`, any `CLAUDE_CODE_USE_*`, `NODE_TLS_REJECT_UNAUTHORIZED`, and a top-level `apiKeyHelper` in `config_content`; a slot profile's own keys count too); and `NODE_TLS_REJECT_UNAUTHORIZED is set in this environment to turn off certificate checks, so your Claude login could reach a server posing as the gateway: unset it` (for a value of `0` or `false`).
5. **Version:** `it needs Claude Code 2.1.227 or newer and found <version>: update claude`.
6. **Login:** `no claude.ai login was found: run 'claude auth login'` (or `Claude Code (claude) was not found on PATH: install it or put it on PATH`). wt runs `claude auth status --json` (within 10 s, in an environment cleared of `ANTHROPIC_*` credentials and `CLAUDE_CODE_USE_*`) and keeps only whether a first-party claude.ai login is present and when it expires: never the email or organization.

When every check passes, a non-loopback url gets
`wt: note: your Claude login will be sent to the model server at <addr>`,
and a login that expires within 24 hours gets one `wt: note:` line naming
the time. The format of Claude Code's `loginExpiresAt` is not yet verified
against a real login (an RFC 3339 time or an epoch in seconds or
milliseconds is read; anything else gives no note). The login check runs
`claude` in its own process group, so Ctrl-C during it does not reach it
directly; the check still ends with wt's cancel or its 10 s limit.

**What the agent gets.** `ANTHROPIC_BASE_URL` (the gateway),
`ANTHROPIC_API_KEY=` (empty, so Claude Code keeps its login) and
`ANTHROPIC_CUSTOM_HEADERS` holding your inherited lines plus
`x-wt-model-token: <token>` (an inherited `x-wt-model-token` or
`authorization` line is dropped). wt clears `ANTHROPIC_AUTH_TOKEN`,
`CLAUDE_CODE_OAUTH_TOKEN`, the two `*_FILE_DESCRIPTOR` credential variables
and every `CLAUDE_CODE_USE_*` (Bedrock, Vertex or Foundry would take the
session, and the header, away from the gateway). The token is only the
value of that one environment entry: never in argv, the `--settings` JSON
or a file, and masked in `wt profile show`. Claude Code's tool subprocesses
and hooks inherit the environment, so **a header-mode session's shell
carries the token**. Every other launch, for every agent, strips an
inherited `x-wt-model-token` line, so a nested `wt -M claude/opus` from that
shell does not send the token to Anthropic.

Your own `~/.claude/settings.json` `env` block outranks the process
environment: one that sets `ANTHROPIC_CUSTOM_HEADERS` or
`ANTHROPIC_AUTH_TOKEN` replaces what wt sends, and the gateway refuses the
request (401, or 403 `subscription_no_login`). The project's
`.claude/settings.json` `env` (in the directory the session runs in)
outranks it the same way: one that sets `ANTHROPIC_BASE_URL` could send the
session (and the login) elsewhere, and a `CLAUDE_CODE_USE_*` could take it to
another provider (derived from Claude Code's settings precedence, not
verified live). wt does not detect either.

**Proxy variables.** Over an `http://` gateway (loopback only, above), a
header-mode claude gets the gateway's host added to both `NO_PROXY` and
`no_proxy`: appended to an inherited value with a comma (never replacing
it); when only one spelling is inherited, the other spelling starts from the
inherited one, so your own bypass list stays under both; two that differ
keep their own values; an IPv6 literal is listed as both `::1` and `[::1]`. An inherited
`HTTP_PROXY`, `HTTPS_PROXY` or `ALL_PROXY` would otherwise route the
plain-HTTP request, with your login and the wt token, through that proxy.
A live check (#597, 2026-11-23) ran a header-mode smoke with `HTTP_PROXY`,
`HTTPS_PROXY` and `ALL_PROXY` pointing at a counting listener: the gateway
request reached the model server, not the proxy, so the gateway leg bypassed
it. Claude Code's other traffic (telemetry, update and auth checks to
Anthropic's hosts) still went through the proxy, as it does in any Claude
Code run with those variables set; the check could not tell wt's `NO_PROXY`
addition from Claude Code's own loopback handling. Token mode, `https://` gateways, native
launches and other agents are left as they are.

## Exit codes

| Code | When |
|---|---|
| 0 | done; a job that succeeded (a still-finishing stop included) |
| 1 | could not start, nothing asked and nothing changed: not configured, unreachable before anything started, wrong token, API or schema skew, unknown model, a pin that is blocked, unknown job id |
| 2 | a started thing did not finish: a failed, blocked, stopped or cancelled job, a lost server, a lost job, a detach (Ctrl-C during a start: the job keeps running), `wt job ID` of a failed or cancelled job |
| 3 | approval missing: no terminal and no flag, or the prompt was declined; nothing changed |
| agent status | a launch ends with the agent's own exit status; `wt smoke` exits 1 on a FAIL row |

A `--json` command's failure envelope carries the same code as the plain
command's failure: 1 for one that could not start, 2 for `wt job ID --json`
of a failed or cancelled job (or a cancel sent whose outcome is unknown).

## What needs the model server

These refuse, as above, when none is configured, before anything starts:

- a launch of a model-driven agent (`claude`, `codex`, `copilot`, `pi`,
  `agy`, `opencode`) that asks for a model: `-M` (`-M profile/NAME`
  included), `-T` or `-F`;
- the model picker (an agent with no `-M` on a terminal when a server is
  configured is the only case that shows one);
- `wt start`, `wt stop MODEL` (and `wt stop` with no argument), `wt job`;
- `wt smoke`, `wt model list --server`;
- `wt profile slots candidates` and `wt profile show -M ...`.

A model-driven agent with no `[[agents]]` entry in `config.toml` is not an
exception: on a session every driver has an agent, and an `[[agents]]` entry
marks it as configured and nothing more. Eligibility is derived from the
row, never from a list: every non-native row (sushi and paid OpenRouter rows
included) is offered to every agent but agy, an agent's own native row to it
alone (agy sees nothing else), and a Claude-subscription row to claude only.
The `supported_providers` and `default_provider` keys of an entry are no
longer read or written; a file that still has them loads, and the next save of
`config.toml` drops them.

## Native launch: native mode

With native mode chosen (`mode = "native"` under `[model-server]`, or
`WT_MODEL_MODE=native`; a `WT_MODEL_URL` plus a token in the environment
overrides a stored native, `WT_MODEL_MODE` overrides everything), `wt -A <agent>`
and the agent picker launch a model-driven agent **natively** (#615): no model
prompt, no catalog, no client session; the agent's own configuration decides
the model (for example org-managed settings that supply the gateway and
credentials). `-W`, `--root`, `--cwd`, the launch warnings and the guard, the
worktree claim, `--yolo`, arguments after `--` and the summary line work as
for any launch. It prints one line on stderr, so a native launch is never
silent:

```
wt: native mode — launching claude natively, with its own configuration; to choose models through wt-model, change the mode in wt config
```

The agent gets no gateway origin or token (the zero route), no last-picked or
usage record is written (there is no model id), and `profiles.toml` overlays
do not apply to a native launch; slot profiles cannot apply either, so a
problem in `slot-profiles.toml` is not reported on one. In the picker the line
is printed once the launch gate is past, so declining the launch says nothing.

Native is explicit: it is stored (`mode = "native"`) or asked for with
`WT_MODEL_MODE=native`, and a stored or environment native ignores any
`url`, `token_file` or `WT_MODEL_TOKEN*` value left lying around (only an
inline `token` earns one `wt: note:`, asking you to remove it). With no mode
chosen a launch refuses (above). A
**half-configured** server (url without a token, or the reverse, and no mode)
still refuses and names the missing setting, an
unreachable server or a refused token still fails fast, and a launch that asks
for a model (`-M`, `-T`, `-F`, a slot profile) still refuses with nothing
launched. A configured server is never bypassed. `wt start`, `stop`, `job`,
`smoke`, `model list --server` and the slot-profile commands that
need a server refuse as before. This is not the local fallback the design
rules out: a native launch uses no wt-model route and no server at all. A
bare `wt` still needs a terminal for its picker.

## What does not

These run with no model server configured:

- a command agent's launch (`-A shell`, `shell-wt`), the worktree picker for
  it included;
- a model-driven agent's launch that asks for no model, in native mode (above);
- `wt --init`, `--check-guard`, `--no-guard`, `--version`;
- `wt worktrees` (alias `wt worktree`), `wt remove`, `wt rescue`, `wt restore-root`;
- `wt config` (and `wt config theme|path`);
- `wt profile list|status`, `wt profile slots usage`; `wt profile on|off` and `wt profile slots add|set|rm|repoint` are pointers to `wt-model profile`;
- `wt litellm status|set` (the proxy pair's twins, below), and every
  pointer to a command that moved to `wt-model` (below).

## wt version

`wt version [--json]` prints this client's build (`wt <version> (<commit>, <date>)`,
the same text as `wt --version`), then asks the configured model server for
its build through the ping alone and says whether they match. It starts no
client session, registers nothing and never opens the first-run mode screen:
native mode, or no mode chosen, is "no server" and only the client line
prints (exit 0).

Exit 0 whatever the comparison says (a different build, an epoch mismatch, a
server that "does not report a version", an unstamped build are information),
1 when a configured server cannot be asked (the error names the reason).
`--json` prints `{"version":1,"client":{version,commit,built},"server":{version,commit,epoch}|null,"result":R,"message":"…"}`
with `result` one of `match`, `builds_differ`, `epoch_differs`, `not_reported`,
`unknown`, `no_server`, `unreachable` (`server` is null for the last two).

## wt update

`wt update [--check] [--yes] [--ref REF]` rebuilds and reinstalls wt, wt-session and
wt-model from the checkout this binary was built in (`make -C <checkout>
install-all`); `--check` changes nothing. With no usable checkout (a client
installed by `install.sh`) it downloads and runs that ref's `install.sh` after
asking (`--check` compares the stamped commit with the ref's head; exit 0 for
current and for available alike, so read the `Update available` line).
Reference: [wt-update.md](wt-update.md).

## wt token import

`wt token import` is the client half of the token lifecycle (#790): it saves
the model server's token on this machine and points `[model-server]` at it.
It is the one live subcommand of `wt token`; `rotate`, `status`, `copy-to`, `add`
and `revoke` run on the server host as `wt-model token ...` and are pointers here (below).
A token value is never printed: a fingerprint (8 hex characters of a
domain-separated SHA-256) stands for it, and appears in the one success line.

```text
wt token import [--url URL] [--from-file PATH] [--no-check] [--handshake]
```

The work runs in this order, each step refusing before the next. A legacy
inline `token` under `[model-server]` is refused before the handshake and
before stdin is read: remove that key by hand first, or the imported file
would still never be used (its value is neither shown nor deleted).

1. **The input is framed before anything is read into a plan**: exactly one
   newline-terminated line (an EOF without the newline is a truncation), at
   most 4 KiB read counting the newline (4095 printable bytes plus the newline
   is the longest accepted), printable ASCII with no spaces. Every refusal names
   the rule and never an input byte; a read that fails (a `--from-file` path
   that is a directory, say) is refused as `the input could not be read`, never
   with the reader's own error text. A terminal is refused before its contents are
   read on every input form: bare stdin, `--from-file -`, or a `--from-file PATH`
   whose opened handle is a terminal (including `/dev/stdin`, `/dev/fd/0` and
   `/dev/tty`). The opened-handle check is an ioctl, so `/dev/null` and pipes
   still pass. Redirect a file (`wt token import < FILE`) or pass a
   non-terminal `--from-file PATH`. A positional argument is refused without
   quoting it.
2. **This machine's mode**: a stored `local` mode is refused even when
   `WT_MODEL_MODE` or the endpoint environment overrides it, because there the
   token file is the server's own and an import over it would break the server
   (the way out is `wt-model token rotate` on that machine).
   `WT_MODEL_MODE=local` is refused too.
3. **The url**: `--url` if given, else the stored `[model-server]` url; with
   neither it refuses (`no model server url is stored here; pass --url`).
4. **The server check**: the token is always offered to the server, even with
   `--no-check`. A refused token or another API always exits 1 and leaves an
   existing token file untouched. A server that does not answer, or a check
   that could not be made, is allowed only with `--no-check`, which saves the
   token and says it is unverified. A reachable accepted token prints no
   unverified note.
5. **The write**: the Mode tab's remote plan writes the token to
   `~/.config/agent-wt/remote-model-server.token` at mode 0600 and sets
   `[model-server]` to `mode = "remote"` with that url. Importing the same
   token again changes nothing.

`--handshake` prints one fixed line, `wt-token-import v1 ready`, on stdout
before reading stdin: it is what `wt-model token copy-to HOST` passes, so that
command sends the token only after an importer on the far end has announced
itself. Typed by hand it behaves like a plain import after the line.

It prints a `wt: note:` when `WT_MODEL_TOKEN` or `WT_MODEL_TOKEN_FILE` is set
in this shell (they override the stored file, so a session started here keeps
using that token), when the token is shorter than 32 characters
(`wt-model token rotate` generates longer ones), when `--no-check` saved it
unverified, and when `token_file` was re-pointed at the new file (the old
file is left in place).

Exit codes: `0` imported (the same token again included); `1` refused before
anything was written (nothing changed), or failed during the write. In the
latter case the token file may already hold the new token while
`[model-server]` still has the old settings; run the import again.

## Moved to wt-model

The host-admin commands now live in `wt-model`
([wt-model-server.md](wt-model-server.md#commands)); under `wt` the old
names print one line and exit 1, changing nothing: `wt: <old> moved to
wt-model — run 'wt-model <new>'; nothing was changed`. A stray flag or
argument after an old name gets the same line.

| Old | New |
|---|---|
| `wt model init` | `wt-model model init` |
| `wt model add` | `wt-model model add` |
| `wt model edit` | `wt-model model edit` |
| `wt model rm` | `wt-model model rm` |
| `wt served` | `wt-model served` |
| `wt warm` | `wt-model warm` |
| `wt cloud-sync` | `wt-model cloud-sync` |
| `wt litellm list` | `wt-model litellm list` |
| `wt litellm providers` | `wt-model litellm providers` |
| `wt litellm sync` | `wt-model litellm sync` |
| `wt litellm restart` | `wt-model litellm restart` |
| `wt token rotate` | `wt-model token rotate` |
| `wt token status` | `wt-model token status` |
| `wt token copy-to` | `wt-model token copy-to` |
| `wt model` | `wt-model model` |
| `wt model list` | `wt-model model list` |
| `wt stop <provider>` | `wt-model stop <provider>` |
| `wt stop --all` | `wt-model stop --all` |

The last four are conditional: bare `model` points at the Models tab,
`model list` points only without `--server` (`wt model list --server` is a
session command), and `stop` points only when given a provider name or
`--all` (`wt stop MODEL` stops one model through the server). Those
`wt-model` commands act on the machine they run on, reading `registry.toml`
(and `config.yaml`) there, never the model server. `wt litellm status|set`
stay in `wt` as twins of `wt-model litellm status|set`: on a session-only
machine they read and write that machine's `wt-model` config home, not the
server's.

`wt worktrees` and `wt remove` read the registry too, for the model
artifacts they must never delete; with no registry at the default path there
is nothing to protect.

## `[litellm]` on a session

The proxy's `url` and `api_key` live in the `wt-model` config home
(`~/.config/wt-model/config.toml` and the 0600 file its `key_file` names):
host state `wt-model serve` reads to reach LiteLLM, written by
`wt-model litellm set --url URL --api-key KEY` and shown by
`wt-model litellm status` (the `wt litellm set|status` twins read and write
the same home). The `[litellm]` table in `config.toml` is a read-only
fallback: consulted only when the home holds no `[litellm]` table, and never
written again. A session never reads the pair, and every save of
`config.toml` keeps the table as it is. A `wt litellm status` run that resolved the pair from the fallback prints
one note (illustrative — the path is machine-specific):

```
wt: note: config.toml: [litellm] is a read-only fallback — 'wt litellm set' writes /Users/user_name/.config/wt-model/config.toml now
```

Its `enabled` key is retired: every session routes through the model
server, so nothing reads it. A `config.toml` with `enabled = true` prints,
once per process:

```
wt: note: config.toml: [litellm] enabled is no longer used and is ignored
```

and the key is kept as written. `wt litellm on` and `wt litellm off` are
hidden stubs that change nothing and exit 1:

```
wt: litellm on is retired — every session routes through the model server; set url and token_file under [model-server] in config.toml; nothing was changed
```

Nothing is migrated, and `wt` itself never starts a server or writes
`[model-server]` on a launch: only `wt config`'s Mode tab (and `wt-model
setup` for local) does, on your confirmation.

## Interim limits

- **A killed wt cannot end its client session.** wt does not trap `SIGHUP`
  or `SIGTERM` sent to itself, so a terminal closed under a running agent, or
  a `kill`, ends wt before it can tell the server. The server forgets the
  client session when its heartbeats stop, after its 60 s TTL; until then
  the session's models count as in use, and the idle grace starts after.
- **A configured but unreachable server is found only at the launch's ping**,
  after `-W <name>` has already created its worktree and branch. Known limit:
  the worktree and branch then need manual cleanup.

## See also

- [wt-model-server.md](wt-model-server.md) — the server: flags, token file,
  endpoints, client sessions, auto-stop.
- [wt-start-stop.md](wt-start-stop.md), [wt-job.md](wt-job.md),
  [wt-smoke.md](wt-smoke.md),
  [wt-usage.md](wt-usage.md), [wt-config.md](wt-config.md).
- [../../docs/guides/00-config-map.md](../../docs/guides/00-config-map.md)
  (who owns which file) and
  [../../docs/guides/04-litellm-config.md](../../docs/guides/04-litellm-config.md)
  (the proxy and its routes).
