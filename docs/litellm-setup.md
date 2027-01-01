# LiteLLM setup on the model host

> Use this to: install the LiteLLM proxy and its database on a macOS model host, write its LaunchAgent plist, start it, link its master key to `wt-model`, verify it, and restart and upgrade it. wt never installs LiteLLM; this page is the procedure a human or an agent follows. `wt-model setup` and its refusals point here.
>
> Written against LiteLLM 1.109.1. LiteLLM changes quickly: check its own documentation when a step below disagrees with what you see.

Paths below use `/Users/user_name` for your home directory; substitute your own. `launchd` does not expand `~` or `$HOME` inside a plist, so a plist always carries absolute paths.

## Prerequisites

- macOS with [Homebrew](https://brew.sh) and [uv](https://docs.astral.sh/uv/) on `PATH`.
- `wt` and `wt-model` installed (`make install` from a checkout of this repository) for the wt steps (restart, sync, linking); the proxy itself runs without them.

## TL;DR

```bash
uv tool install --python 3.11 'litellm[proxy,extra-proxy]'      # 1. the proxy (+ Prisma)
brew install postgresql@16 && brew services start postgresql@16  # 2. the database server
/opt/homebrew/opt/postgresql@16/bin/psql -h localhost -d postgres -c "CREATE DATABASE litellm;"
mkdir -p ~/.config/litellm && echo "model_list: []" > ~/.config/litellm/config.yaml   # 4. seed config
# 5-6. write the plist from section 5 (keys from section 6), chmod 600, then:
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/local.litellm.proxy.plist
wt-model litellm set --url http://127.0.0.1:4000 --api-key <master key>   # 10. link wt-model
```

`wt-model setup` can write a minimal plist for you once steps 1 and 4 are done ([What `wt-model setup` does for LiteLLM](#what-wt-model-setup-does-for-litellm)).

## Steps

### 1. Install the proxy

```bash
uv tool install --python 3.11 'litellm[proxy,extra-proxy]'
litellm --version
```

- **`extra-proxy`**: on LiteLLM 1.98 and later the Prisma database stack lives in this extra. `litellm[proxy]` alone boots, then dies at startup with `ModuleNotFoundError: No module named 'prisma'`.
- **Python 3.11**: an unpinned install can land on a newer Python where Prisma's engine binaries are missing (`Unable to find Prisma binaries`). Keep the pin on every reinstall.
- The binary is `~/.local/bin/litellm`; the tool environment is `~/.local/share/uv/tools/litellm/`.

### 2. Install Postgres 16 and create the database

LiteLLM's virtual keys, spend tracking (which `wt usage` reads) and Admin UI login need Postgres. SQLite is not supported.

```bash
brew install postgresql@16
brew services start postgresql@16
/opt/homebrew/opt/postgresql@16/bin/pg_isready -h localhost -p 5432
/opt/homebrew/opt/postgresql@16/bin/psql -h localhost -p 5432 -d postgres -c "CREATE DATABASE litellm;"
```

Homebrew's default cluster trusts local connections, so no password is needed and the URL is `postgresql://user_name@localhost:5432/litellm` (your macOS user name). Connect to `-d postgres` for the create: a database named after your user may not exist yet.

Redis is optional (cross-worker rate limits and router state; LiteLLM warns at startup without it).

### 3. Prisma client and migrations

The Prisma client is generated from the schema of the installed LiteLLM, so generate it after the first install and after every upgrade:

```bash
SP=$(ls -d "$HOME"/.local/share/uv/tools/litellm/lib/python3.*/site-packages | tail -1)
PATH="$HOME/.local/share/uv/tools/litellm/bin:$PATH" \
  "$HOME/.local/share/uv/tools/litellm/bin/python" -m prisma generate --schema="$SP/litellm/proxy/schema.prisma"
```

**Do not run `prisma db push`.** On 1.98 and later the proxy runs `prisma migrate deploy` against `DATABASE_URL` itself at every startup, creating the `LiteLLM_*` tables on first start.

### 4. Seed the config

```bash
mkdir -p ~/.config/litellm
echo "model_list: []" > ~/.config/litellm/config.yaml
```

Do not `touch` an empty file: LiteLLM fails to start on it, while `model_list: []` is a valid empty config. From here **wt owns this file**: `wt-model litellm sync` (and `wt start`/`stop`, `wt-model cloud-sync`) keeps the routes in step with the registry and the running local models ([LiteLLM routes are wt-owned](wt-agents/README.md#litellm-routes-are-wt-owned)). Edit only the proxy-only sections (for example `general_settings`) by hand. `WT_LITELLM_CONFIG` redirects the path wt writes.

### 5. The plist

Save as `~/Library/LaunchAgents/local.litellm.proxy.plist`. The Label **must** be `local.litellm.proxy`: `wt-model litellm restart` targets that job, and wt reads the proxy's environment from that file name.

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>local.litellm.proxy</string>
    <key>ProgramArguments</key>
    <array>
        <string>/Users/user_name/.local/bin/litellm</string>
        <string>--config</string>
        <string>/Users/user_name/.config/litellm/config.yaml</string>
        <string>--port</string>
        <string>4000</string>
        <string>--host</string>
        <string>127.0.0.1</string>
    </array>
    <key>EnvironmentVariables</key>
    <dict>
        <key>PATH</key>
        <string>/Users/user_name/.local/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin</string>
        <key>DATABASE_URL</key>
        <string>postgresql://user_name@localhost:5432/litellm</string>
        <key>LITELLM_MASTER_KEY</key>
        <string>sk-REPLACE_WITH_GENERATED_KEY</string>
        <key>LITELLM_SALT_KEY</key>
        <string>REPLACE_WITH_GENERATED_SALT</string>
        <key>OPENROUTER_API_KEY</key>
        <string>REPLACE_OR_OMIT</string>
        <key>UI_USERNAME</key>
        <string>REPLACE</string>
        <key>UI_PASSWORD</key>
        <string>REPLACE</string>
        <key>MAX_BASE64_LENGTH_FOR_LOGGING</key>
        <string>10000000</string>
        <key>MAX_BASE64_LENGTH_STDOUT_LOG</key>
        <string>10000000</string>
        <key>MAX_EXCEPTION_MESSAGE_LENGTH</key>
        <string>10000000</string>
        <key>MAX_STRING_LENGTH_PROMPT_IN_DB</key>
        <string>10000000</string>
        <key>MAX_STRING_LENGTH_STDOUT_LOG</key>
        <string>10000000</string>
    </dict>
    <key>SoftResourceLimits</key>
    <dict>
        <key>NumberOfFiles</key>
        <integer>10240</integer>
    </dict>
    <key>RunAtLoad</key>
    <true/>
    <key>KeepAlive</key>
    <true/>
    <key>StandardOutPath</key>
    <string>/Users/user_name/.litellm.log</string>
    <key>StandardErrorPath</key>
    <string>/Users/user_name/.litellm.err.log</string>
</dict>
</plist>
```

| Key | What it is | Required? |
|---|---|---|
| `Label` | The launchd job name; wt kickstarts `gui/<uid>/local.litellm.proxy` | Yes, exactly this |
| `ProgramArguments` | The `litellm` binary, `--config <absolute config.yaml>`, `--port 4000`, `--host 127.0.0.1` | Yes for the binary, `--config` and `--port` (4000 is the port wt assumes); `--host` is optional but strongly recommended ([Loopback only](#loopback-only)) |
| `RunAtLoad` / `KeepAlive` | Start at login; relaunch when it exits (this is how a restart comes back) | Yes for `wt-model litellm restart` to work |
| `StandardOutPath` / `StandardErrorPath` | Log files. Lines carry only `HH:MM:SS`, no date | Recommended |
| `SoftResourceLimits.NumberOfFiles` | Open-file limit; launchd's default is low for a proxy holding many connections | Recommended |
| `EnvironmentVariables.PATH` | Where the proxy finds helper binaries | Yes (launchd's default PATH is minimal) |
| `DATABASE_URL` | Postgres connection URL from section 2 | Yes for keys, spend, UI login |
| `LITELLM_MASTER_KEY` | Admin key and the bearer token for the API; must start with `sk-` | Yes |
| `LITELLM_SALT_KEY` | Encrypts provider keys stored in the database (section 6) | Yes once the database holds encrypted data; set it from the start |
| `OPENROUTER_API_KEY` | A provider key. A config reference `os.environ/OPENROUTER_API_KEY` is resolved by the **proxy's** process, which gets only this dict, not your shell. Add one key per provider your routes name | Only for OpenRouter routes |
| `UI_USERNAME` / `UI_PASSWORD` | First-sign-in login for the Admin UI at `/ui`; never leave it `admin`/`admin`, and remove it once you have an account ([Replace the environment UI login](#replace-the-environment-ui-login)). Leaving both unset does not remove the login: the UI then accepts the master key as the password for user `admin` | Optional |
| `LITELLM_LOCAL_MODEL_COST_MAP` | `True` makes LiteLLM use the price and capability list bundled with the installed version and skip its download of `model_prices_and_context_window.json` from GitHub ([The model cost map](#the-model-cost-map)) | Optional |
| `MAX_BASE64_LENGTH_FOR_LOGGING`, `MAX_BASE64_LENGTH_STDOUT_LOG`, `MAX_EXCEPTION_MESSAGE_LENGTH`, `MAX_STRING_LENGTH_PROMPT_IN_DB`, `MAX_STRING_LENGTH_STDOUT_LOG` | Size limits LiteLLM applies to logged and stored text. The sample plist sets each to `10000000`, which raises the limit so long prompts, base64 payloads and exception messages are logged and stored whole (a larger database and larger logs); drop a key to keep LiteLLM's own default. `MAX_STRING_LENGTH_PROMPT_IN_DB` truncates long `content`/`reasoning_content` before the database write. The purposes of the other four (base64 and string length in logs, exception message length) are inferred from the key names; check LiteLLM's own documentation before relying on them | Optional |

wt reads only the **string** values of `EnvironmentVariables` (to check that an `os.environ/NAME` reference is set, and `DATABASE_URL`). With `WT_LITELLM_RESTART_CMD` set, or an unreadable or binary plist, wt falls back to its own environment instead. `WT_LITELLM_PLIST` points wt at a plist elsewhere.

**For a Claude subscription model, keep `ANTHROPIC_*` credentials out of this dict.** Such a model is a **keyless** `anthropic/<id>` row: the client's own claude.ai login, forwarded by wt-model's gateway, is its credential. If the proxy had `ANTHROPIC_API_KEY` (or another Anthropic credential or base-url variable) in its environment, any holder of the wt token could spend that key, or the login would go elsewhere, so `wt-model litellm sync` leaves every subscription model unrouted and `wt-model serve` keeps its subscription passthrough off, each with one warning naming the variable (never its value). The full list: [wt-model-server.md](wt-model-server.md#what-keeps-it-off).

With `general_settings.store_prompts_in_spend_logs` on, the proxy stores every prompt in its spend log (whole, with `MAX_STRING_LENGTH_PROMPT_IN_DB` raised as in the sample plist): never paste a token or key into a prompt.

#### The model cost map

LiteLLM keeps a list of known models (prices, context windows, capability flags). A copy ships inside the package; by default the proxy also tries to download the latest from GitHub when it starts, and falls back to the bundled copy if that fails. The download carries no prompt data but is an outbound connection that happens even when you route only local models. Set `LITELLM_LOCAL_MODEL_COST_MAP` to `True` in the plist's `EnvironmentVariables` to skip it.

What the list adds to wt's rows, read from `GET /model/info` on one proxy (an illustrative example, not a promise about yours: run it on yours):

| Route | Listed in the map? | Effect of the setting |
|---|---|---|
| `ollama_chat/<name>` (local) and `ollama_chat/<name>:cloud` | No: the proxy returned only the four per-token prices wt wrote (`pricing_overrides`) and the provider name; capability and token-limit fields were empty | None |
| keyless `anthropic/<id>` (Claude subscription) | Yes: prices, context window and about twenty capability flags come from the map (`pricing_overrides` is empty) | A model newer than the installed LiteLLM loses them until you upgrade LiteLLM |
| `openrouter/<vendor>/<model>` hand-written rows | Yes: token limits | Same as above |

wt writes explicit per-token prices on every row it manages (a `0` when the registry has none), and the registry's own `context_window` is what wt uses, so a setup that routes only local Ollama models loses nothing. This was measured on one proxy build; repeat it after a LiteLLM upgrade. Whether the proxy fetched the map before the setting was not checked. With it set, sampling the proxy's sockets with `lsof` for 90 seconds after a start showed no connection to GitHub, but did show one short connection to an OpenRouter address (on a config with `openrouter/` routes) before any client request; its cause was not identified, so the setting does not make startup offline. Sampling can miss a very short connection.

To apply it to a plist that is already loaded:

```bash
/usr/libexec/PlistBuddy -c "Add :EnvironmentVariables:LITELLM_LOCAL_MODEL_COST_MAP string True" \
  ~/Library/LaunchAgents/local.litellm.proxy.plist
plutil -lint ~/Library/LaunchAgents/local.litellm.proxy.plist
launchctl bootout gui/$(id -u)/local.litellm.proxy
# bootout returns before the old job has gone; retry for up to a minute (early errors are expected)
for i in {1..30}; do launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/local.litellm.proxy.plist && break; sleep 2; done
```

A restart alone does not re-read the plist (section 7). `wt-model setup`'s LiteLLM actions never replace an existing plist and the key rotation keeps every other byte, so the key survives them.

### 6. Generate the keys; file mode

```bash
echo "sk-$(openssl rand -hex 32)"     # LITELLM_MASTER_KEY
openssl rand -hex 32                  # LITELLM_SALT_KEY
```

Paste each into the plist. Do not echo them into logs or chat, and do not commit the plist.

**The salt key must never change once the database holds encrypted data** (provider keys added through the Admin UI or API). Changing it makes every stored key undecryptable. Back the value up in a password manager before first use. The master key can be rotated: edit the plist, reload the job with `launchctl bootout` followed by `launchctl bootstrap` (section 7; a restart alone does not re-read the plist), then update wt-model (section 10) and any other client. `wt-model setup` can do the rotation for you.

**A plist with `DATABASE_URL` and no `LITELLM_SALT_KEY` needs care before any key change.** LiteLLM falls back to the master key when no salt key is set (see its documentation), so provider credentials stored in the database are then encrypted with the master key, and adding a fresh random salt key, or rotating the master key, would leave them unreadable. If the database already holds stored credentials, first set `LITELLM_SALT_KEY` to the *current* master key's value and reload; after that the master key can be rotated safely. If the database holds no stored credentials, or it is a fresh database, generate a random salt key as above. `wt-model setup` refuses to rotate such a plist and points here.

The plist holds secrets, so restrict it:

```bash
chmod 600 ~/Library/LaunchAgents/local.litellm.proxy.plist
plutil -lint ~/Library/LaunchAgents/local.litellm.proxy.plist   # syntax check; prints OK
```

### 7. Load it

```bash
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/local.litellm.proxy.plist
```

To reload after an edit to a plist already loaded, `launchctl bootout gui/$(id -u)/local.litellm.proxy` first, then `bootstrap` again. `bootout` returns while the proxy is still shutting down, and a `bootstrap` in that window fails with `Bootstrap failed: 5: Input/output error`, leaving the proxy unloaded: wait a few seconds and run it again. (Editing `config.yaml` needs only a restart, section 9.)

### 8. Ports, logs, overrides

| What | Where |
|---|---|
| Proxy API | `http://localhost:4000/v1` (bearer = master key) |
| Admin UI | `http://localhost:4000/ui` |
| Logs | `~/.litellm.log`, `~/.litellm.err.log` (time of day only; bound a grep with `tail`) |
| Config wt writes | `~/.config/litellm/config.yaml`; override `WT_LITELLM_CONFIG` |
| Plist wt reads | `~/Library/LaunchAgents/local.litellm.proxy.plist`; override `WT_LITELLM_PLIST` |
| Restart command | `WT_LITELLM_RESTART_CMD` |

#### Loopback only

Without `--host`, LiteLLM listens on `0.0.0.0`: every network the machine joins can reach the API and the Admin UI, protected only by the master key and the UI password. Nothing in wt needs that. A session on another machine reaches `wt-model serve`, and `wt-model` calls LiteLLM on loopback, so `--host 127.0.0.1` leaves remote sessions working. Only a client that dials port 4000 directly from another machine or VM loses access.

The plist `wt-model setup` creates has `--host 127.0.0.1`. For an existing wt-labelled plist with no `--host` (one an earlier build created) the Setup tab shows `warning: ... has no --host, so LiteLLM listens on every network interface` and the `k` menu offers `bind LiteLLM to 127.0.0.1 (add --host)`: a plan you confirm that backs the plist up to `~/.config/wt-model/backups/`, appends `--host 127.0.0.1` to its program arguments (every other byte and the file mode stay), and reloads LiteLLM (about 15 seconds down). Setup edits no other argument and never one on its own. To do the same by hand:

```bash
P=~/Library/LaunchAgents/local.litellm.proxy.plist
/usr/libexec/PlistBuddy -c "Add :ProgramArguments: string --host" -c "Add :ProgramArguments: string 127.0.0.1" $P
launchctl bootout gui/$(id -u)/local.litellm.proxy
# bootout returns before the old job has gone; retry for up to a minute (early errors are expected)
for i in {1..30}; do launchctl bootstrap gui/$(id -u) $P && break; sleep 2; done
lsof -nP -iTCP:4000 -sTCP:LISTEN     # expect 127.0.0.1:4000, not *:4000
```

Run the `PlistBuddy` line once: it appends, so a second run adds the flag again. The listener is IPv4 only: a client that resolves `localhost` to `::1` and does not retry IPv4 fails, so name it as `127.0.0.1`. The create plan and the bind plan do (create stores and waits on `http://127.0.0.1:<port>`; bind waits on it and leaves a stored pair alone, so an existing pair that says `localhost` stays until `wt-model litellm set --url http://127.0.0.1:4000 …`). A rotation or key reuse names `127.0.0.1` when the plist's own `--host` is `127.0.0.1`, and `localhost` otherwise (an old plist listens everywhere). If the `bootstrap` loop ends after 60 seconds with an error, the proxy is unloaded: read the last error (`plutil -lint $P`) and bootstrap again.

**Ollama has no authentication**, so check it too: `lsof -nP -iTCP:11434 -sTCP:LISTEN` should show `127.0.0.1:11434`. `*:11434` means the app's "Expose Ollama to the network" setting is on (or `OLLAMA_HOST=0.0.0.0` is set): turn it off unless another machine calls Ollama directly. A `:cloud` model reaches Ollama's servers from the Ollama process, not from LiteLLM, so a prompt stays on the machine only when the model it resolves to is a local one.

#### Replace the environment UI login

`UI_USERNAME`/`UI_PASSWORD` are a shared cleartext admin credential in the plist, meant for first sign-in ([LiteLLM: Admin UI](https://docs.litellm.ai/docs/proxy/ui)). It needs `DATABASE_URL`. Once you have your own account, turn it off. **Do the steps in order: disabling it before an account has a password locks you out of the UI.**

1. Sign in at `/ui` with the environment login. **Internal Users → + Invite User**, your email, role `proxy_admin`. Open the invitation link and set a password.
2. Sign out and sign in with the new account. **The username is the full email address** (matched ignoring case), not the user id.
3. Under `general_settings` in `config.yaml` add `disable_env_credential_login: true`. wt's own writes leave it in place.
4. Delete `UI_USERNAME` and `UI_PASSWORD` from the plist and reload it (section 7).

```bash
P=~/Library/LaunchAgents/local.litellm.proxy.plist
/usr/libexec/PlistBuddy -c "Delete :EnvironmentVariables:UI_USERNAME" -c "Delete :EnvironmentVariables:UI_PASSWORD" $P
launchctl bootout gui/$(id -u)/local.litellm.proxy
# bootout returns before the old job has gone; retry for up to a minute (early errors are expected)
for i in {1..30}; do launchctl bootstrap gui/$(id -u) $P && break; sleep 2; done
```

The UI then rejects the environment login and the master key (401). The master key still works as an API bearer token, so `wt-model` is unaffected. **If you lose the password,** remove the `config.yaml` line, restore the two variables and reload.

### 9. Restart and upgrade

```bash
wt-model litellm restart
```

This sends the proxy one SIGTERM and waits for it to finish a request in flight (up to 3 minutes), then launchd starts it again; wt then waits up to 30 s for the proxy to answer when a LiteLLM url is configured. If the job is not running, wt runs the forced `launchctl kickstart -k gui/$(id -u)/local.litellm.proxy`. Prefer `wt-model litellm restart` over a bare `kickstart -k` whenever an agent might be mid-request ([LiteLLM proxy lifecycle](wt-agents/README.md#litellm-proxy-lifecycle)).

`wt-model restart` restarts only the `local.wt-model.serve` agent ([wt-restart.md](wt-restart.md)); it never touches LiteLLM. Restart LiteLLM with `wt-model litellm restart`, and reload it (section 7) after a plist edit.

To upgrade, reinstall with the same pins (`uv tool install --force --python 3.11 'litellm[proxy,extra-proxy]'`), regenerate the Prisma client (section 3), then `wt-model litellm restart`.

### 10. Link the master key to wt-model

`wt-model serve` forwards inference to LiteLLM with its own copy of the master key (the "pair"), kept apart from the plist: nothing in wt reads `LITELLM_MASTER_KEY` from the plist at serve time, so the two agree only because they are kept in step. `wt-model setup` does it when it links or rotates the key; otherwise you do.

```bash
wt-model litellm set --url http://127.0.0.1:4000 --api-key <master key>
wt-model litellm status      # url and masked key; the key is never printed
```

The pair lives in `~/.config/wt-model/` (`config.toml` plus a `0600` `litellm.key`). A running `wt-model serve` reads the pair once at startup: restart it afterwards (`wt-model restart`). `wt-model serve` exits 1 without a pair.

### The local key (optional)

A second LiteLLM key whose metadata (`store_prompts_in_spend_logs: false`) stops the proxy storing prompt bodies for requests made with it.

```bash
wt-model litellm local-key create   # creates, checks and stores it; prints only the file's path
wt-model litellm local-key status   # exit 0 only when the proxy knows it and it stores no prompts
```

It needs `DATABASE_URL` (section 5), on this Mac. The plist `wt-model setup` creates has none, so on such a host `create` fails and local-only tokens stay refused until you add a database. What else those tokens require of the proxy is listed under [Local-only tokens](wt-model-server.md#local-only-tokens).

It is stored mode `0600` as `litellm-local.key` beside the pair (`local_key_file` in `[litellm]` names another file). The proxy keeps key names unique, so `create --replace` deletes its `wt-model-local` key before making a new one.

## Verification

```bash
curl -s -o /dev/null -w "%{http_code}\n" http://localhost:4000/health/liveliness     # 200, no key needed
curl -s http://localhost:4000/health/readiness                                        # no key; shows "db":"connected"
curl -s -o /dev/null -w "%{http_code}\n" -H "Authorization: Bearer <master key>" http://localhost:4000/v1/models
wt-model litellm status      # proxy url, whether wt's key is set (never printed)
wt-model litellm list        # the model ids currently routed (live state: run it, do not copy it)
```

- Liveliness only proves the process is up, not that your key is right.
- Readiness reports the database; if `db` is not connected, check `DATABASE_URL`, Postgres and `~/.litellm.err.log`.
- `/v1/models` is the key check: **200** means the key is accepted, **401** means the key you sent differs from the plist's `LITELLM_MASTER_KEY`.
- An empty `model_list` returns an empty list: that is fine before `wt-model litellm sync`.

## What `wt-model setup` does for LiteLLM

The Setup tab of `wt-model setup` ([wt-model-server.md](wt-model-server.md#wt-model-setup)) sets up the `wt-model` side. For LiteLLM it checks that the proxy is reachable, its database connected, the pair's key accepted and routes in sync, and says what to fix. It also warns when the plist is readable by group or others, and offers two LiteLLM actions in local mode: `k` (the key menu) and `t` (tighten). Both change nothing until you confirm a plan that lists every step.

`k` opens a menu of up to four options, each offered only when it can work; a line under the menu says why an option is missing:

- **use the plist's key**: offered when the plist has a `LITELLM_MASTER_KEY`. It sets wt-model's pair to that key; it never edits the plist.
- **generate a new key**: offered when the plist is an XML plist that has a `LITELLM_MASTER_KEY`, and not when it has `DATABASE_URL` but no `LITELLM_SALT_KEY` (section 6).
- **create the LiteLLM agent**: offered only when no plist exists **and** a `litellm` binary is found (`~/.local/bin`, `/opt/homebrew/bin`, `/usr/local/bin` or `PATH`) **and** LiteLLM's `config.yaml` exists **and** nothing listens on port 4000. The minimal plist it writes (mode 0600, label `local.litellm.proxy`) holds the program arguments (with `--host 127.0.0.1`), `RunAtLoad`/`KeepAlive`, the two log paths and `PATH`, `LITELLM_MASTER_KEY` and `LITELLM_SALT_KEY`, both newly generated. It leaves out `DATABASE_URL`, `SoftResourceLimits.NumberOfFiles`, the UI login and provider keys: add them as sections 5 and 6 describe (spend tracking and the Admin UI need `DATABASE_URL`). It then loads the agent, waits for LiteLLM, checks that the new job is what listens on port 4000 and that it accepts the new key, and sets wt-model's pair to the same key and to the url `http://127.0.0.1:<port>`. Keep a copy of the plist: the generated salt key must never change once LiteLLM stores credentials with it.
- **bind LiteLLM to 127.0.0.1 (add --host)**: offered when the plist is labelled `local.litellm.proxy`, has program arguments and none names `--host`. It backs the plist up, appends `--host 127.0.0.1` to `ProgramArguments` by a strict text edit (every other byte stays), reloads LiteLLM (`launchctl bootout`, then `bootstrap`) and waits for it. It never touches the pair or the master key, and the backup holds the plist's keys: remove it once LiteLLM answers.

`t` tightens a plist that is looser than 0600 to 0600 with one `chmod`, and changes nothing else.

**Rotating the master key** (`k`, generate a new key) backs the plist up to `~/.config/wt-model/backups/local.litellm.proxy.plist.bak-<date>-<time>` (the backup holds the old key; remove it once the new key works), replaces `LITELLM_MASTER_KEY` in the plist keeping every other byte, updates wt-model's pair, reloads LiteLLM (`launchctl bootout`, then `bootstrap`) and waits until it accepts the new key, then restarts wt-model. The reload cuts a request in flight, so rotate when no agent is mid-request. Rotation never touches the salt key, `DATABASE_URL`, provider keys or the UI login. Anything else that holds the old master key stops working once LiteLLM restarts.

**Refusals** say why and what to do, and nothing is changed:

| Refusal | What it tells you |
|---|---|
| a plist already exists (create) | wt creates a plist only when none exists; use the plist's key or generate a new one |
| no `litellm` binary, or no `config.yaml` (create) | wt never installs LiteLLM nor writes a first config; install it as sections 1 and 4 describe |
| something listens on port 4000 (create) | names the pid; stop it, or keep it and enter its master key instead |
| a binary property list (rotate) | run `plutil -convert xml1 <plist>`, then check again |
| an unreadable plist, or no `LITELLM_MASTER_KEY` (rotate) | fix the plist as sections 5 and 6 describe |
| a plist that already names `--host`, a binary plist, no program arguments, or a shell wrapper such as `sh -c` (bind) | add `--host 127.0.0.1` to the litellm command by hand (a binary plist: `plutil -convert xml1 <plist>` first) |
| `DATABASE_URL` but no `LITELLM_SALT_KEY` (rotate) | set `LITELLM_SALT_KEY` to the current master key's value first, or confirm the database holds no stored credentials (section 6) |

The tab never installs LiteLLM, Postgres, Redis or Prisma, never touches the salt key, `DATABASE_URL`, provider keys or the UI login of an existing plist, and never replaces an existing plist.

## Gotchas

| Symptom | Cause and fix |
|---|---|
| `ModuleNotFoundError: No module named 'prisma'` at startup | Installed without `extra-proxy`. Reinstall with section 1's command. |
| `Unable to find Prisma binaries` / run `prisma generate` | Wrong Python, or the client is stale after an upgrade. Reinstall on Python 3.11, then run section 3's generate. |
| Proxy hangs at startup or the UI login fails | No Postgres, a wrong `DATABASE_URL`, or SQLite. Check `pg_isready` and the readiness `db` field. |
| `launchctl bootstrap` fails (`Input/output error`) | The plist is malformed or already loaded. Run `plutil -lint`; `bootout` first if loaded. |
| `/v1/models` returns 401 | Wrong bearer. Compare the key with the plist's `LITELLM_MASTER_KEY`; update wt-model with `wt-model litellm set` and restart it. |
| wt-model returns auth errors after you rotated the master key by hand | wt-model reads the pair once. Restart it. |
| Stored provider keys fail to decrypt | `LITELLM_SALT_KEY` changed. Restore the original; there is no recovery otherwise. |
| `wt` warns an `os.environ/NAME` is unset | `NAME` is missing from the plist's `EnvironmentVariables` (your shell does not count). Add it, then reload the job. |
| Edits to the plist have no effect | `launchd` reads it at load: `bootout`, then `bootstrap` again; a restart alone does not re-read it. |
| Plist is world-readable | `chmod 600`; it holds the master key, salt key and provider keys. |

## Going deeper

- The model server, its token and the pair: [wt-model-server.md](wt-model-server.md); layouts: [deployment.md](deployment.md)
- Routes and the proxy lifecycle: [wt-agents/README.md](wt-agents/README.md)
- Which file each tool owns: [configuration.md](configuration.md)
