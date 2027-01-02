# Changelog

Issue and pull request numbers in entries written before this repository existed refer to an earlier, private tracker, not to this repository's issues.

## Unreleased

### Changed

- **Behavior change:** a new worktree goes under the primary checkout's `.worktrees/` even when `wt -W` or the launch picker runs from a linked worktree; it was nested inside that worktree, where a plain `git worktree remove` of the outer one deleted it. A new branch still starts from the current HEAD. In a bare repository it goes in `.worktrees/` beside the bare directory. Already nested worktrees are left where they are; `git worktree move <linked>/.worktrees/x <root>/.worktrees/x` moves one out. A `--separate-git-dir` repository still nests, because git does not record its primary checkout (one whose separate directory is itself named `.git` gets `.worktrees/` beside that directory instead).
- **Behavior change:** `wt rescue` and `wt restore-root` use the same rule, so in a bare repository and in a submodule a rescue copy is no longer made inside the git directory (where `wt remove` refused it); the reported destination path changes. In a `--separate-git-dir` repository the copy still goes inside the git directory.
- A destination that exists, is not empty and is not a worktree of the repository is refused before git runs, so no stray branch is left behind. So are a remote-tracking name whose directory a detached worktree holds, a `.worktrees` that is a file or a dangling symlink, and a registered worktree missing behind a symlinked `.worktrees`.
- A registered worktree whose directory now holds another repository's worktree, or is no longer a worktree at all (emptied, or its `.git` link lost or broken), is not launched into (`-W` and the picker), and `wt worktrees`, `wt remove` and `wt rescue` read its state as unknown. The message names `git worktree repair` and `git worktree prune`.
- A new worktree whose destination cannot be written (a bare repository in a read-only directory, say) is refused before git runs, so no branch is left behind.
- **Breaking (local-only tokens):** after upgrading, every `POST` made with a local-only token (`token add --local-only`) is a 503 `local_key_unavailable` until the host has a local key. Run `wt-model litellm local-key create` once, then `wt-model restart` to start the new server (`GET /v1/models` and other tokens are not affected). The local key is a second LiteLLM key, `wt-model-local`, whose metadata makes LiteLLM store no prompts; serve checks it at the start and every minute (every 5 seconds while it has none that passed), and one that stops passing is used for at most 75 seconds more. The main key never stands in for it. The key needs LiteLLM's database: the LaunchAgent plist that `wt-model setup` creates has no `DATABASE_URL`, so such a host cannot create the key and local-only tokens stay refused. A key with `aliases`, `router_settings`, `policies` or an organization is refused. `token add --local-only` now says the key is needed. `wt-model litellm local-key status` checks it. Every `wt-model` host on one proxy shares the key's name, so `create --replace` on one invalidates the others' keys. **LiteLLM still stores the error text of a failed request, which can echo prompt text** (Refs local-dev-setup#173).
- **Behavior change (local-only tokens):** more requests are refused, so that none leaves the host. Only an ollama or omlx model at a loopback `api_base` is served (another backend or a LAN address is a 404 `unknown_model`, and `catalog`, `candidates`, `profiles`, `resolve` and `start` no longer offer it). Every request is a 503 while LiteLLM is not at a loopback address, or logs, caches, alerts, has a guardrail, a pass-through endpoint or a forward proxy, in `config.yaml` or the running proxy (a null proxy variable, or `CONFIG_FILE_PATH` or `LITELLM_CONFIG_BUCKET_NAME`, under `environment_variables` counts), or while wt cannot check that; serve prints why. It is a 503 too while `litellm_settings.api_base` or an enabled `mcp_semantic_tool_filter` is set, debug logging is on (`LITELLM_LOG=DEBUG`, `DEBUG`, `DETAILED_DEBUG`, `--debug`, `--detailed_debug`, `set_verbose`, `LITELLM_PRINT_STANDARD_LOGGING_PAYLOAD`), LiteLLM's database is not on this Mac or cannot be determined, or LiteLLM's LaunchAgent cannot be read or does not serve the port of the LiteLLM url (so also with `WT_LITELLM_RESTART_CMD`). Web search tools are removed from the request, which is not refused.
- A local-only token's ping lists in `local_protections` which of `no_prompt_storage`, `no_web_search`, `loopback_backends_only` and `no_callbacks` are in force now; other tokens get no list. What is still not checked is listed under [Local-only tokens](docs/wt-model-server.md#local-only-tokens).
- `wt-model setup` names LiteLLM as `http://127.0.0.1:<port>` where it makes the listener loopback-only: the create plan stores that url in the pair and waits on it (it was `http://localhost:<port>`, which a client that resolves `localhost` to `::1` first and does not retry IPv4 cannot reach, since the plist's `--host 127.0.0.1` is IPv4 only), and the bind-loopback plan waits on it. A rotation or key reuse names `127.0.0.1` when the plist's own `--host` is `127.0.0.1` and keeps `localhost` otherwise (an old plist listens everywhere), and a pair the user already set is not rewritten by a plan that does not set the pair. The bind plan carries a note when the stored pair still says `localhost` (the wait dials `127.0.0.1`, so it cannot vouch for the pair) and points it at `wt-model litellm set --url http://127.0.0.1:<port>`; a shell-wrapped plist whose command line has `--host 127.0.0.1` counts as loopback for rotation and key reuse (a word match, not a shell parse). Recovery text for a failed create now gives `127.0.0.1` too (Refs #14).
- `wt-model setup` warns when the wt-labelled LiteLLM plist has no `--host` argument (LiteLLM then listens on every interface; plists an earlier build created are like that) and offers the fix: the Setup tab's status block shows a warning, and the `k` menu gains `bind LiteLLM to 127.0.0.1 (add --host)`, a plan you confirm that backs the plist up to `~/.config/wt-model/backups/`, appends `--host 127.0.0.1` to its program arguments (every other byte and the mode are kept), reloads LiteLLM (bootout, then bootstrap) and waits for it. The pair is not touched and no argument is ever edited without that confirmation (Refs #15).
- **Behavior change:** the LiteLLM LaunchAgent plist that the Setup tab of `wt-model setup` creates now passes `--host 127.0.0.1`, so a new proxy listens on loopback only instead of LiteLLM's default of every interface (the plan text names the flag). Only a client that dials port 4000 directly from another machine or VM loses access; sessions reach the proxy through `wt-model serve`. The listener is IPv4 only, so a client that resolves `localhost` to `::1` and does not retry IPv4 should use `wt-model litellm set --url http://127.0.0.1:4000 …`. An existing plist, including one an earlier build created, is not edited on its own: the Setup tab warns and the `k` menu offers the edit (next entry), or add the flag by hand (`docs/litellm-setup.md#loopback-only`).
- The worktree picker now fetches the remotes (`git fetch --prune`, each bounded at 30s) when it opens, behind the already-painted local rows: the header reads `fetching every remote…` until it lands, a failure shows there, and a branch deleted on the server after its PR merged no longer lingers as a stale `origin/<name>` row until you press `F`. The first paint never waits on the network; `F` keeps its longer timeouts (origin 120s, the others 30s).
- `wt` finds pull requests on Gitea (and Forgejo) as well as GitHub. An `origin` on github.com still goes through `gh`; any other host is asked once (`GET <scheme>://<host>/api/v1/version`, 2 s, per host per process) and, unless it clearly answers that it is not Gitea, the same lookups (the PR for a branch in any state, the open PRs that target a branch) read its REST API (`internal/forge`) and feed the one parser the `gh` JSON uses. Auth: `WT_GITEA_TOKEN`, sent only to the server `WT_GITEA_URL` names, else what (over https only) `git credential fill` returns for the host; a public repository answers without. `WT_FORGE=github|gitea|none` overrides the detection (`none` turns the lookups off); `WT_GITEA_URL` names the web address when the remote is ssh to a server not on https port 443; it applies to an origin on the same host name (any with `WT_FORGE=gitea`). Gitea cannot filter a PR list by head branch, so one listing of the repository's open and closed PRs (cached 5 s) serves every branch; a closed list past 2000 PRs with no match for a branch reads as unknown, never as none. A host that does not answer, errors or asks for a sign-in reads as an unknown lookup (this includes an ssh alias or a git host with no web server; `WT_FORGE=none` turns the lookups off). A host that clearly is not Gitea is unchanged: the lookup does not apply. The `needs gh` label now reads `needs PR lookup`, and the restore hints no longer name GitHub. The "not applicable" wording now reads `origin is not on GitHub or Gitea`.
- **Behavior change:** profiles live in wt-model. With a model server configured, a session no longer reads `~/.config/agent-wt/profiles.toml` or `slot-profiles.toml`: it fetches the host's two files (`~/.config/wt-model/profiles.toml` and `slot-profiles.toml`) from the server at every launch, keeps the last copy as a stale fallback for when the server does not answer, and prints one note when the local files are still there (they are ignored). Native mode, no mode chosen, and a server too old to serve profiles (404) still read this machine's files. On a session, `wt profile on|off` and `wt profile slots add|set|rm|repoint` are now pointers (exit 1, nothing changed) to the new host commands `wt-model profile list|on|off`, `wt-model profile slots add|set|rm|repoint` and `wt-model profile import [--from DIR] [--dry-run] [--yes] [--force]`; `wt-model model` gains the Profiles and Slot profiles tabs (Models, Aliases, Profiles, Slot profiles, Setup). `wt profile list|show|status` and `slots usage|candidates` read the served copy. **Upgrade order:** on the machine that holds the profile files, run `wt-model profile import --dry-run`, then `wt-model profile import` (for files copied from a session machine, copy them to the host and run `wt-model profile import --from DIR` there) **before** `make install` and the `wt-model serve` restart. Otherwise every session's slot-profile rows and automatic profiles disappear until the import is run, with only the "ignored" note to say why. See `docs/wt-model.md` (`wt-model profile`).

- **Behavior change:** the local url wt derives from the model server's listen address maps an unspecified host (`0.0.0.0`, `[::]`) to `127.0.0.1` with TLS off too, as it already did with TLS on: a `0.0.0.0:8787` listen gives `http://127.0.0.1:8787`, no longer `http://0.0.0.0:8787` (`modelmode.LocalURL`). It is the url the Setup tab's local plan stores and waits on, the one Observe derives, pings and shows for a local mode with no stored url, and the one the Setup tab's token check compares a stored `[model-server] url` with (that check claims the local server only when the stored url equals it): a hand-stored `url = "http://0.0.0.0:<port>"` beside a wt agent on `0.0.0.0` no longer matches, so the token row no longer says whether the server holds the token, and a local plan offers to rewrite the url to `http://127.0.0.1:<port>`.
- **Behavior change:** `wt-model restart` and `wt-model token rotate` print each line of the plan's advice once, in the plan on stdout under `left alone and notes:`, where a warning now starts `warning: ` (`  - warning: this command is running inside a session that uses this server; ...`); they no longer repeat it on stderr as a `wt-model: warning:` or `wt-model: note:` line before the plan. `wt-model token status` likewise keeps its short-token warning to the block's `warning` row and no longer adds `wt-model: warning: the token is shorter than 32 characters; ...` on stderr. Progress lines and the warnings and notes of the restart itself (the recovery note included) stay on stderr. A script that read these advice lines from stderr must read stdout. The one exception: with stdout redirected to a file the question is still asked on the terminal, so the plan's warnings are then also said on stderr (a `wt-model: warning:` line each) before it. The Setup tab's rotate confirm already showed each once and is unchanged (Refs #820).
- `wt-model token status|rotate --scan-transcripts` reads its two transcript roots (`~/.claude/projects` and pi's sessions) as one list, newest file first across both, instead of one root after the other, so a large Claude tree no longer spends the 20-second bound before pi's newest sessions are read. The listing that comes before any read may now use only half of the bound, shared between the roots in turn, pi's sessions first (until 5 seconds, then `~/.claude/projects` until 10, keeping what pi's did not use), and enters the most recently changed directories first: a very large tree used to be able to spend the whole bound listing and read nothing while reporting only `stopped after the 20s time bound`. The half is a floor for the reads, not a cap: once what was listed has been read, a root whose listing was cut is listed again under the rest of the bound and the files it adds are read, newest first, so time the reads leave is no longer handed back unused while files that listing never reached go unread (that second listing goes on past the directories the first one finished instead of walking them again, so a tree that lists and reads within the 20 seconds is still read to its end). A root whose listing was cut short now says so, `ROOT: listing stopped at its share of the 20s time bound: N of the M files listed were read, files it did not list were not` (or `... before any file was listed: none was read`); `ROOT: stopped after the 20s time bound` now means the root was listed in full and the reading ran out of time, and a root read to its end has no line even when the other root's reading was stopped (Refs #819).
- **Behavior change:** a model's context window edit that makes an alias's window smaller now asks first, as an alias's own window change does. `wt-model model edit <id> --context-window N` (`0` included, when the default it falls to is smaller) names each alias whose window would shrink (one that targets the model and has no window of its own, and a redirect to such an alias) with its client sessions and asks `Change it anyway? [y/N]`; the new `--accept-smaller-window` answers yes, and with no terminal and no flag it prints each sentence as a `wt-model: note:` line, changes nothing and exits 3 (`approval missing: pass --accept-smaller-window (there is no terminal to ask); nothing was changed`), so a script that shrinks a window an alias reads must add the flag. The Models tab's form asks the same before it saves a Context that shrinks an alias (`Save it anyway? [y/N]`; only `y` writes). Both writes check again under the registry lock and refuse a shrink other than the one approved (`... the window changed since the check; nothing was changed, rerun`). An edit that raises the window, leaves it, or touches a model no alias targets asks nothing, as before (Refs #808).
- The window-shrink sentence groups its digits: `alias/x's context window would go from 262,144 to 131,072 tokens` (a default window `262,144*`) instead of `262144 to 131072`, the same format as the override note read beside it. It is the one sentence of the CLI's shrink questions (`wt-model alias set`, `set --from`, `alias target add`, and each line of `alias apply`'s question), of their `wt-model: note:` line when there is no terminal, and of the Aliases tab's shrink question and sync diff; a script that matched the ungrouped numbers in it must match the grouped ones. No other number changes: the guard's `would now go from X to Y tokens` refusal, the dry runs, `alias list` and the targets detail keep their digits (Refs #811).
- The sync diff (`s` on the Aliases tab of `wt-model model`) on a short terminal: each run of adjacent `=` lines it gives up now has its own `… N unchanged lines not shown …` line where the run was (a second run used to vanish with no marker, while the one marker sat at the first), and N counts the diff's lines, not the rows a long id wrapped to. When the diff does not fit at all, the "does not fit" frame is no longer cut in its middle (at 40x6 it lost its opening sentence and the title's source id): it shows the title and the sentence, the title and the short form `Enlarge to review (needs N rows).`, or a sentence alone. Its narrow key hints say `any key but y back` in place of `esc back`, since every key but `y` goes back (Refs #811).
- The sync diff (`s` on the Aliases tab of `wt-model model`) shows the override note above `Apply? [y/N]` when the alias's own window, which a sync keeps, is above a target's after the sync (`alias/x: 200,000 is above target m at 131,072; a session may compact too late on it`), so the warning is read before `y` instead of only in the status after the write. The note is never cut on a short terminal and counts toward the rows the "does not fit" line asks for (Refs #812).
- The targets screen (`t` on the Aliases tab of `wt-model model`) cuts MODEL, down to 12 columns, before it gives up a column, so one long target id no longer drops CONF, IN/OUT, PRICED and WINDOW for every row (with no scores the table showed no data at all); MODEL takes back the room the kept columns leave, and the drop order is unchanged. The Aliases list does the same with TARGETS, so one long targets text no longer hides ROUTED and SESSIONS (and with them the `?` of routes not read) at every width, as it did since the tab was added; and a `?` there now always has a footer line saying why, also when the proxy pair is not usable (no line said anything then): when it could not be loaded, such as a key file others can read, the line gives the load's error and fix; when it is half set or not set, it names `wt-model litellm set`; when no config loaded at all, it says the pair is unknown. When a short terminal gives up the targets screen's alias line, its key hints now start with the alias id, so the screen still says which alias it reviews (at 40x12 nothing did). The add and move prompts draw the tab's status line, so `Enter` pressed while a read is out shows `reading aliases...` instead of looking inert, and when that read finds the alias removed, the list's status keeps the prompt's refusal ahead of `alias/x was removed` instead of replacing it. The Aliases list and the targets table label their pager `page 1 of 2` in place of bubbles' unlabeled dots (Refs #811).
- The alias override note for a target that states no window (printed by `wt-model alias set|apply`, and shown by the Aliases tab in its shrink question and after a save) now ends "if it holds more, set that model's context window in the Models tab form or with `wt-model model edit`" instead of naming `wt-model model edit <target> --context-window N`, a command line the tab has no flags for; a script that matched the old wording should match the new one (Refs #814).
- The targets screen (`t` on the Aliases tab of `wt-model model`) draws its WINDOW column abbreviated, as the Aliases list's CTX column and the Models tab do (`262k`, `1M`, `262k*` for a default, `131k!` below the alias's window), instead of the digits; the detail under the table keeps the exact number (Refs #810).
- The Aliases tab shows CONTEXT as its second column, ahead of TARGETS, and both tabs show a window abbreviated (`262k`, `1M`, `262k*` for a default) instead of the digits. The sentences keep exact numbers (the shrink question, the detail block), and so do `wt-model alias list` and the dry runs. A session already applies a registry window when it starts for claude (`CLAUDE_CODE_MAX_CONTEXT_TOKENS`) and pi (`contextWindow`); codex, opencode and copilot do not yet.
- The Aliases tab of `wt-model model` gained a targets review screen (`t`: tier, confidence, prices, pricing age and window for each target of an alias), per-target edits on it (`a` add, `x` remove, `m` move) and a sync of an alias from another alias (`s`: pick the source, read the diff, `y` to approve). Each edit and sync is applied to the target list the registry writer holds under its lock, not to the list the tab read, so a stale read cannot revert another program's change; a sync is refused at write time when the alias's list is not the one the diff was made from (a target added since to the tail a sync drops is never removed unseen) or when its result differs from the approved diff. A sync diff taller than the terminal gives up only its unchanged (`=`) lines and its title, behind one marker that counts them; when its changed lines, notes, shrink sentence and question still do not fit, the screen says to enlarge the window (and how many rows it needs) in place of the question, and `y` writes nothing. Every Aliases-tab write now carries the in-lock shrink guard (`modeladmin.ShrinkGuard`, moved from `cmd/wt-model`), which closes a gap in the tab's earlier writes: a window shrink that appeared between the question and the write is now refused instead of written. The CLI verbs for the same operations (`alias show`, `alias target add|rm|mv`, `alias set --from`) are not part of this change (Refs #806).
- `wt token import` refuses an input it could not read with its own rule, `the token input was refused: the input could not be read; nothing was changed`, in place of the reader's error text, which a reader may fill with what it read: a `--from-file` path that is a directory used to print `is a directory` there. The 4 KiB edge is unchanged and now pinned by tests: 4095 printable bytes plus the newline is accepted, 4096 plus the newline is refused as longer than 4096 bytes (Refs #799).
- The two 401 texts that still named no token source now name it (Refs #800). The session heartbeat's note checks where this session's token came from: `check token_file under [model-server] in config.toml, which names PATH` (config), `check PATH, the file WT_MODEL_TOKEN_FILE names`, or `check WT_MODEL_TOKEN: unset it to use the token file under [model-server], or set it to the server's current token`, in place of the fixed `check token_file under [model-server] in config.toml` for every source. The Mode tab's check of a typed token file says `... refused the token (...) from PATH (the token file entered)`, then the remote rotation clause and `check the token file entered and that the server was started with the same token`; the Setup tab's local check, which pings with wt-model's own token file, says `... from PATH (wt-model's own token file) — if the server's token was rotated, run 'wt-model token status' on this machine, then 'wt-model restart' if its token file is newer; if not, check that the server was started with this token file`. A pasted check token and host commands keep the old text. Scripts matching the heartbeat note for a config token keep the substring `token_file under [model-server]`.
- **Breaking:** the model server's 401 text changed. With the token read from a file it now says which file and where the path came from, then the way to a rotated token: `model server at ADDR refused the token (missing or wrong bearer token) from PATH (config token_file) — if the server's token was rotated, get the new one: on the server host run 'wt-model token copy-to THIS-HOST', or here 'wt token import'; if not, check token_file under [model-server] in config.toml and that the server was started with the same token` (with `WT_MODEL_TOKEN_FILE` the source reads `(WT_MODEL_TOKEN_FILE)` and the check names that variable; with the literal `WT_MODEL_TOKEN` it reads `... from WT_MODEL_TOKEN — unset it to use the token file under [model-server], or set it to the server's current token`). In local mode the rotation clause instead says to run `wt-model token status` on this machine, then `wt-model restart` if its token file is newer, make the token source match and relaunch; the heartbeat makes the same distinction, so neither local message recommends the refused `wt token import`. Host commands, which know no source, keep the old text. The http-to-TLS hint ends `rotate the token on the host (wt-model token rotate)` in place of `(wt-model setup)`, and the remote heartbeat note names `wt token import` (the local one names `wt-model token status`/`wt-model restart`). Scripts that match the old text move to the substring `token_file under [model-server]`, which the config wording keeps.
- **Breaking:** the restart hints changed. `wt-model gateway` and `wt-model gateway subscription on|off` (their output and `--help`) now say `restart wt-model serve for it to take effect: run 'wt-model restart'` (`gateway subscription on|off` prints it as the line after its write; `gateway` prefixes it with `serve reads [gateway] once, at start: `; the `--help` says `restarted: run 'wt-model restart'`) in place of the bootout/bootstrap and launchctl recipe (a kickstart is now enough, `wt-model restart` reloads when the plist changed); the Setup tab's gateway row says `restart serve after (R, or wt-model restart)` in local mode and `restart serve after (wt-model restart on the host)` otherwise, its `g` prompt `(R here, or wt-model restart)` and `(wt-model restart on the host; R works only in local mode)`, and its after-write status `serve must be restarted: press R (or run wt-model restart)` and `serve must be restarted: run wt-model restart on the host`; `wt`'s unreachable-local-server hint says `local mode: start it with wt-model setup or run wt-model restart` in place of `... or run launchctl kickstart -k gui/<uid>/local.wt-model.serve`. Scripts that match the old texts move to the substring `wt-model restart`.
- The Setup tab's `R` (restart the `local.wt-model.serve` LaunchAgent) now goes through the restart engine that `wt-model restart` uses: it refuses with the engine's refusals (for example a host with no plist, instead of a blind `launchctl kickstart -k`), and it waits for the new server to answer, up to 120 seconds, before it says `restarted`; the tab shows `restarting the LaunchAgent…` and keeps drawing and taking keys during the wait (the form and other actions say `wait: ...` until it ends, and a quit waits for the result). A reload (a changed plist) finishes once begun, even if interrupted, and writes `wt-model/restart-last.txt` under the config home with the outcome and the by-hand recovery command (#790).
- `wt-model token status|rotate --scan-transcripts` reads each transcript root newest file first (by modification time, across the whole root) instead of in name order, so when the 20-second bound runs out it is the oldest sessions that were left unread, not the recent ones likely to hold the token. A token file that is a chain of symlinks is now followed to its end: `token rotate`'s refusal and its way out (`set the token file to TARGET`) name the file the chain reaches, not the first link (which would be refused again), a chain that dangles names its missing end, and a chain that loops gets its own problem, `token file PATH is a chain of symlinks that never reaches a file (it loops at LINK); run wt-model setup` (Refs #798).
- A token file that is a directory, or a symlink whose target does not exist, now gets its own one-line problem in `wt-model`'s token checks (`token file PATH: is a directory; run wt-model setup`, `token file PATH is a symlink to TARGET, which does not exist; run wt-model setup`), instead of the generic read error or `does not exist; run wt-model setup`; a script that matched the old wording should match `run wt-model setup`. Neither line shows the token.
- `wt usage` and `wt-model usage` print every dollar amount without the `*` a subscription row used to carry, so the SPEND column's amounts line up, and the `* list-price estimate …` footnote is gone. The text marks no amount: every dollar amount is an estimate, LiteLLM's list price for the tokens logged, not a bill, a subscription model's spend included. Both commands' `--help` and [docs/wt-usage.md](docs/wt-usage.md) say so; `--json` still carries `subscription` for a script that wants to tell such a row apart.
- The identity catalog's problem notes, and the registry-row notes of `wt-model model list` (a malformed `fetch`, `draft` or `time_prices` row, a refused `serve_args`, "N models have no identity"), the scores-file lines (`scores: <problem> (read PATH)` and its notes) and the width note (`PATH not shown at this width; ...`, which lost its parentheses) now start with `wt-model: note: ` on stderr (style guide N1 and M4, issue #770). A catalog note reads `wt-model: note: identity: overlay PATH: entry "x": ...`. A script that filtered these lines by their old bare start (`identity: ` or the model id) must match the new prefix. The `notes[]` of `identity list --json` and `identity suggest --json` are unchanged.
- The model picker's launch (a single model and a slot profile) now prints the same `wt: note:` default-window line to stderr that a plain `wt` claude or pi launch prints, after the launch question is past (the picker has given the terminal back) and before the agent starts; the picker used to print nothing, so a default-window model launched from the picker gave no hint that its window was a default (Refs #780).
- Context windows have a default and say where each came from (PR 1 of the context-window defaults design). The chain is a stated value (a model's `context_window`; a slot profile's `context` key), else the smallest over an alias's targets (`derived`), else the default 262144 (`default`). The model server's catalog row (and profile row) carries the new additive key `context_source` (`set`, `derived` or `default`) next to `context`, with no schema bump (an older client ignores it; an older server sends none, and a client then reads a row with a `context` as stated); every non-native row now has a `context`, and a native row that states none keeps neither key and shows `-`. An alias's window is never withheld any more: a target with no stated window counts at the default, and the row reads `default`. **Behavior change:** a claude launch of a model with no stated window now declares `CLAUDE_CODE_MAX_CONTEXT_TOKENS=262144` where Claude Code used to assume 200K (the `isn't recognized` notice goes away; a local model served below 262144 compacts later than it should), and the launch note now reads `<id> has no stated context window: using the default 262144; set it with `wt-model model edit <id> --context-window N`` (claude and pi; an older server's `context: 0` keeps the old `no known context window` note). The picker's CTX cell is `262k*` for a default and plain for a stated or derived window, the mode line spells the source (`ctx 262k (default)`, `(set)`, `(derived)`, `(default, set by <target>)` for an alias, `(profile override)` for a profile's own `context`), a profile row's cell shows its own `context` override, and CTX is now the last column dropped on a narrow terminal (`30D, 7D, 1D, COST, TIER, LOC, FAMILY, CTX`; MODEL, STATUS and RUNNING never). `wt profile show` adds `(a slot model has no stated window; default)` when a slot rests on the default. An `[[aliases]]` entry may carry an optional positive whole-number `context_window` (a window of its own that replaces the derived one): this build **reads** it (anything else, or the key on a renamed alias's `redirect_to` entry, marks the alias malformed); the writers are the `alias set <alias> [--target ID...] --context-window N` entry under Added, and an older binary freezes an alias with a key it does not know, so install this reader on both machines before writing one. A renamed alias's redirect reads the window of the alias it points at, that alias's own `context_window` included; `wt-model alias apply` writes a file entry's `context_window` (see the alias-override entry below). **Behavior change for slot profiles:** a slot whose model has no stated window now counts at the default 262144 when the declared window is worked out, where such a slot used to be ignored, so a profile with a 1M default slot and one unstated local slot now declares 262144 (the profile's `context` key or its `env` still overrides it). **Mixed versions:** once the new `wt-model serve` is installed, a session machine not yet upgraded gets a `context` of 262144 for every unstated model and declares it, with no `*` marker and no note (the older session ignores `context_source`); upgrade the session machines with the server.
- **Breaking:** wt reads a scores file instead of modeltiers' `tiers.toml`. `wt-model serve` (and `wt-model model list`) read `scores.toml` at `WT_SCORES_FILE`, else the `[scoring] file` key of the wt-model home's `config.toml`, else `~/.config/local-ai/scores.toml` ([docs/wt-scores.md](docs/wt-scores.md)); `tiers.toml` is left on disk and never read, `MODELTIERS_OUT` is not read by wt, and a session machine reads no scores file at all (it gets scores from the model server). A model joins its score through the identity catalog (`identity_name`), not the registry row. The wire schema moves from 2 to 3, so an older `wt-model serve` and a newer `wt` (or the reverse) refuse each other with the schema message: install and restart both together. Removed from the wire: a row's `tier`, `tier_code`, `aligned` and `tier_sources`, a candidate's `tier`, the candidate list's `tiers_generated`. Added: a row's `identity_name`, `identity_family`, `score_display`, `score_sort`, `score_label`, `score_summary`, `score_rated`, `score_inherited`, a candidate's `label` and `score_display`, and a `scores` status (`scorer`, `generated_at`, `problem`) on the catalog and on the candidates answer. Renamed CLI keys: `wt profile slots candidates --json` has `label` where it had `tier` (plus `score_display`), and `scores_generated_at` where it had `tiers_generated_at`; its freshness line now reads `scores: <scorer>, generated <age> ago`, or `scores: <problem>`. `wt model list --server`'s TIER column prints the scorer's label, else its display cell. What you see differs too: the picker's TIER cell is the scorer's display, right-aligned (`Q9` shows ` Q9`); rows sort by the scorer's exact sort value, so rows that used to tie on a rounded score can split; an alias row shows the score of the lowest-scoring target among its first-choice targets, and copies that target's rated flag; the highlighted row's line under the table ends with `scores: <problem>`, when it fits, if the model server reports a scores problem (when the table must narrow, an all-dash TIER column is the first to go); `wt profile slots candidates` reports a model's `context` as its registry window only (0 when unknown); the standalone pickers of `wt start` and `wt smoke` now take the model server's state, action, price and score, and sort an alias into the alias group; `wt-model model list` prints `scores: <problem> (read <path>)` and the scores notes on stderr. Install and restart `wt-model serve` only after the whole stack has merged: modeltiers must write `scores.toml` before wt shows any score, and until then every TIER cell is `-`.
- **Breaking:** a model's context window now comes only from the registry's `context_window`; `tiers.toml`'s `context` is no longer read for a window (the picker's CTX column, claude's `CLAUDE_CODE_MAX_CONTEXT_TOKENS`, pi's `contextWindow`, alias and slot-profile windows, and the model server's catalog `context` all follow the registry alone; an absent, `0` or malformed value is unknown). A cloud row that got its window from `tiers.toml` and has no registry value loses it on upgrade: the picker's CTX column shows `-`, claude assumes its default window and prints one `wt: note:` per launch, pi falls back to 262144, and an alias containing such a row declares no window, and neither does a slot profile whose default slot is such a row. To see which rows are affected, run `wt model list --server --json` (each row's `context`) or `wt-model alias list` (the CONTEXT column). To fix each one, run `wt-model model edit <id> --context-window N`, before installing where possible; a row added by `wt-model cloud-sync` has no window until you set one. Update the server before its clients: a newer client against an older server may declare a window that no registry value set. `wt profile slots candidates` reports the registry window too (stage 3). (Superseded by the Context-windows entry above and the alias-override entry below: a row with no stated window reads the default 262,144, marked `*`, and an alias containing one is no longer left without a window.)
- **Breaking:** `wt stats` is retired; use `wt usage` (spend by gateway alias and served model; `wt-model usage` on the host). `wt stats` stays as a hidden stub that prints `wt: stats was removed: run 'wt usage' for LiteLLM usage by alias and served model; nothing was changed` and exits 1, so a script that ran it fails loudly. Removed: the survey table, the launches-and-spend table, `--window`, `--model`, `--agent`, `--family` and `--json` of `wt stats`, the `wt stats` JSON document, `usage.AllCounts`, `survey.ComboRow`, `survey.AllAgentModelStats`, `modelclient.Client.Spend`, `modelclient.NoServer`, `modelclient.NoServerConfigured` and `docs/wt-stats.md`. Kept: the launch log `~/.config/agent-wt/usage.jsonl` (written by every launch, read by the model picker's 1D/7D/30D launch columns and `wt profile slots usage`); the model server's `GET /control/v1/spend` endpoint, `spend.Query` and `modelapi.SpendReport`, for older `wt` builds that still call the endpoint (no current `wt` client does); the post-session survey code (switched off since #136). `survey.jsonl` is now read by nothing, and the file is left as it is: nothing writes or prunes it while the survey is off (the 30-day pruning applies again only if the survey is switched back on). Guide 07 is rewritten around `wt usage`.
- **Breaking:** `wt-model model init` and `wt-model model add` no longer add a provider row because an agent's `supported_providers` lists it; only a model that references the provider, or an installed command, does. `wt-model model init --json` no longer has the `providers_unseeded` key (the other keys keep their order), and `wt-model model init` and `add` no longer print `no default row for provider: … (an agent lists it …)`. A provider wt has no default row for is still a hand edit of `registry.toml` (Refs #763).
- **Breaking:** the per-agent `supported_providers` lists no longer decide what an agent is offered; that is derived from the model row. Every agent but agy is offered every non-native model row, sushi and paid OpenRouter rows included (a paid OpenRouter row used to reach only the agents that listed `openrouter`; it is now offered to, and can be spent on by, every agent but agy); an agent's own native row is still offered to it only, and agy sees nothing else; a Claude-subscription row still reaches claude only. `[[agents]]` now only marks an agent as configured, and the Agents tab of `wt config` no longer edits the lists (it edits the name only); the next bullet says what became of the keys. `wt-model model add sushi` no longer edits `config.toml` (it prints no `added sushi to supported_providers of:` line), and opencode is no longer pinned to ollama. The migration that added an agy `[[agents]]` entry is gone; agy's native row no longer depends on it (the `wt-model model init` bullet below: it now adds all four native rows) (Refs #763).
- **Breaking:** `Agent.SupportedProviders` and `DefaultProvider` are removed: wt no longer reads or writes `supported_providers` or `default_provider`. A `config.toml` that still has them loads (even when a list names a provider the registry lacks: the host no longer refuses `agent "<name>": unknown provider "<id>"`), and the keys disappear at the next save of `config.toml` (the Agents tab, the Mode tab, `wt-model setup`, or the first load that drops a legacy `[gateway]` block). A `config.toml` re-saved by this build has agent entries with only `name`, which a build older than the eligibility change (the bullet above) cannot load. Install this build on every machine (`make install`, from a root on `main`) before saving `config.toml` on any of them. The one-line stderr note the previous build printed for a customized list is gone with the field, and so are the `google` to `agy` rename of agent lists and its `migrated config to native-provider alignment (renamed google→agy)` stderr line: the only schema fixup left is the legacy `[gateway]` notice, and `LoadSession` migrates nothing (Refs #763).
- **Breaking:** `wt-model model init` no longer reads `config.toml` to seed (the route sync after a change still loads it, and warns if it cannot); it adds a native row for each of claude, codex, copilot and agy whether or not that agent is installed (an unused native row is inert, offered only to the agent it is named for) and never one for pi or opencode; existing rows stay. A row you do not want is deleted from `registry.toml` by hand (its `[[providers]]` block, or its line when the file lists providers inline; no command removes a provider row), and `model init` adds it back. `wt-model model add` no longer re-adds the native rows of the agents in `config.toml`, only the one a model names (`model add claude native ...` creates the claude row). A fresh registry holding only native rows is laid out as an inline `providers = [ ... ]` list (Refs #763).
- Every write of `config.yaml` (a `wt-model litellm sync`, a `wt start` or `wt stop`, an alias write's sync, the Models tab's closing sync, serve's startup sync) now fills in whichever of LiteLLM's session-affinity `router_settings` keys are absent (`optional_pre_call_checks: [session_affinity]`, `deployment_affinity_ttl_seconds: 14400`, `session_affinity_repin_on_failover: true`), so one conversation stays on one deployment of a model group (Refs #751). A machine that lacks the keys restarts the proxy once, on whichever of those writes comes first (the dry run says so); a config that already has the block sees no change. A value you wrote is the opt-out and is never replaced, a checks list without `session_affinity` is never extended and draws a warning that affinity is off, and an aliased or root-merged `router_settings` is never written through — with a warning only while its shared block leaves one of the three keys unset or unreadable (a shared block that already sets them is silent, #758). Guide 04 section 7 has the details.
- The launcher's model picker opens with the row you picked last (the `> ` marker's row, so a bare Enter repeats the previous selection) as the current selection. With no previous launch, or when that row is gone, blocked or not offered to the agent, the cursor falls back to the first row that is not blocked (row 0 when every row is blocked); an explicit `-M` pin still wins.
- The model picker lists alias rows (`alias/<name>`) in their own group right after the slot profiles and before the running local models, by tier score, highest first (a row with no score after the scored ones, by id). The cursor opens on the `-M` pin, otherwise on the row you launched last (when it is shown and usable), otherwise on the first row that is not blocked, so the order is also what a bare Enter picks when there was no previous launch or its row is unusable.
- **Breaking:** model rotation is removed. The launcher picker's cursor no longer starts on the model that follows your last launch in rotation: it opens on the `-M` pin, otherwise on the row launched last (the `> ` marker's row) when this table shows it and it is not blocked, otherwise on the first row of the sorted list (native models, slot profiles, aliases, running local models, the rest) that is not blocked. A row that needs a start counts as not blocked, so a stopped alias or local model can be the one the cursor opens on, and Enter starts it; with every row blocked the cursor is on the first row. The cursor can now open on a Claude-subscription row (an alias over a subscription target, or a `claude-subscription` model), which rotation used to skip: as the fallback row when nothing was launched before or the remembered row is unusable, and as your own previous choice after you launched such a row (while it is not blocked): Enter on it is an explicit choice of a visible row, and the subscription guard still runs before the launch (opt-in `[model-server] subscription`, an https or loopback endpoint, a claude.ai login). A launch with no pin and no terminal still never chooses an alias or a subscription row. The `> ` marker is unchanged: it still sits on the row launched last (`last-picked.state`, written by the same call as the `usage.jsonl` event, a slot-profile launch included). The cursor starts on that row when it is shown and not blocked. The launch log (`usage.jsonl`, read by the 1D/7D/30D columns and `wt profile slots usage`) records as before. An old `rotation.state` or `rotation-*.state` is no longer read, written or deleted: it stays on disk unread, and the marker no longer falls back to it. The non-TUI launch with no `-M` never rotated and is unchanged. `internal/rotation` and `catalog.RegisteredOrdered` are deleted.
- **Breaking:** `wt rotate <tag>` is removed. It stays as a hidden stub that prints `rotate was removed: the model picker no longer rotates, it opens on the row you launched last, else the first row that is not blocked; nothing was changed` and exits 1.
- The cleanup list's `R` offers a detached root whenever a local or remote-tracking branch holds its HEAD, not only when the default branch does, and explains it only when no branch does (`wt restore-root --branch NAME`) (Refs #749). The root row carries the fact as the new optional `head_held` key of `wt worktrees --json` (version stays 1), read with the same git call `wt restore-root` makes; the `wt-repo-cleanup` skill changed with it: re-run `make install-skill-claude|pi|codex`.
- `wt restore-root` moves a root on a detached HEAD (#584, refs #584). When a local or remote-tracking branch already holds its commit, the work is carried into a new worktree left detached at that commit (no ref or branch name is made; the directory is `detached-<8 hex>` or `--to`), and a clean such root only switches to the default branch with no worktree and no record (`moved`, `created` false, no `dest_path`). When no branch holds its commits, the new `--branch NAME` creates `NAME` at that commit in the new worktree, after the copy and the record and before the root is released; without it such a root is refused (`detached_root`, now naming the flag). New refusals `branch_unneeded`, `branch_invalid`, `branch_exists` and failure `branch_create_failed` (root untouched); JSON gains `detached`, `head` and `branch_created` (version stays 1) and `dest_path` is absent for a clean detached move. `removal.ReleaseRoot` takes `RootRelease.DetachedAt` and re-proves a branch holds the commits. The list's `R` offers a detached root the default branch reaches and, for one at commits the default lacks, says `wt restore-root` (needs `--branch NAME` if no branch holds them). The `wt-repo-cleanup` skill changed with it: re-run `make install-skill-claude|pi|codex`.
- One fetch mechanism: `wt worktrees --fetch` and the list's `F` (and the picker's `F`) now run the same per-remote, never-prompting fetch as `--json`/`--plain` (origin first at 120s, the others at 30s), so the header names each remote; the old `git fetch --all --prune` capped at 5s and its "(up to 5s)" copy are gone. A repository with no remote reads `fetch: skipped (no remotes)`. Every fetch-first run (`--json`, `--plain`, a pipe, `--fetch`) and the list's `F` now drops stale session claims; `--no-fetch` and opening the list drop nothing (Refs #586).
- The `block-main-commit` hook is now v2 and also blocks a commit on any named branch in the repository's primary checkout (a detached HEAD and linked worktrees are allowed; the message names `wt restore-root` and `wt -W <name>`; `git commit --no-verify` and `WT_SKIP_MAIN_BLOCK=1` still bypass). The next launch upgrades a v1 hook in place, keeping any preserved original hook, and prints the usual install line. Creating a branch is not blocked: the commit is where the harm starts. wt cannot detect "my worktree was removed" after launch, since Claude Code owns the session's directory; the root-launch warning and `--root` consent already cover launches wt starts (Refs #560).
- `wt rescue` prints a failure or refusal reason, its done lines and warnings whole on one line (it cut them at 200 characters, which could drop the remedy), as `wt restore-root` does; paths and branch names in the plan stay capped (Refs #558).
- A copy of 100 or more untracked files by `wt rescue` or `wt restore-root` writes `copying untracked files: N of M` to stderr every 100 files and at the end (never to stdout, and not under `--json` or `--dry-run`; one plain line per tick, no terminal control codes) (Refs #558).
- The refusal for an assume-unchanged or skip-worktree entry in the root (`wt remove` of the root's work) now names the remedy per case, as `wt restore-root` does: `git update-index --no-assume-unchanged <path>`, `git sparse-checkout disable`, or `git update-index --no-skip-worktree <path>` (Refs #558).
- Refusing to remove the worktree you are standing in (hard blocker `current`) now says where to run it from: `wt remove <path>` from the repository root or any directory outside it (#569). The `wt-repo-cleanup` skill reports such a proven row as deferred and, only with the user's yes, removes it as a last step from the repository root. wt still never removes its own working directory; offering removal when an agent session exits is not built.
- `wt worktree` is now an alias of `wt worktrees` (the singular used to fall through to the launch picker, which has no tick boxes). `wt cleanup`, the old alias, is removed and refused with a pointer to `wt worktrees`.
- An origin branch whose PR merged but that moved on afterwards (a stacked PR merged into it) is **proven** when its tree is identical to the base's, so `wt worktrees` lists it `safe` and `wt remove origin/<name> --remote` removes it.
- An origin branch wt could read in full but not prove merged (verdict `check`) is now removable: `wt remove origin/<name> --remote --accept-loss`, or the list's typed `delete origin`. Unique work, an Unknown row (origin not fetched, gh down) and any blocker stay refused. The refusal for any other status now reads "only a proven or less-sure origin branch can be removed".

### Added

- `wt-model serve` answers `GET /control/v1/profiles` (`modelapi.ProfileDoc`: `profiles_version`, `automatic` and `slots` each `{"text"}` exactly as written on the host, and `problems`, always an array) and `modelclient.Client.Profiles` reads it; a server that predates it answers 404 `not_found`. The document has its own `ProfilesVersion` (1); `schema` did not change.
- `wt-model setup --listen ADDR --allow-non-loopback`: an explicit opt-in for the local plan to write the `local.wt-model.serve` LaunchAgent on `0.0.0.0:<port>`, for a host whose clients cannot use a fixed address (Tart VMs reach the host on softnet bridges whose address changes per VM and per start). `--listen` fills the Setup tab's listen field; `--allow-non-loopback` is the separate acknowledgement. The plan text then starts with a warning: the port is reachable from other machines on every interface the Mac has, the token is the only authenticator, the connection is plain HTTP unless native TLS is on, and a firewall must restrict who can reach it (wt writes none); the tab keeps it whole on a short terminal. Only `0.0.0.0` is accepted: `[::]`, `:<port>`, one interface's address and host names are refused, before the tab opens when given as `--listen`. A `--listen` that is not loopback without the acknowledgement exits 1 before the tab opens. Without the flags the plan refuses a non-loopback address word for word as before, adding `, or rerun wt-model setup with --allow-non-loopback to keep it` only when wt's agent already listens on that `0.0.0.0` address (the LiteLLM key actions on such a host need the flag too). Everything else the plan writes is unchanged (token file required, wt's marker comment, a plist wt did not write never overwritten), and this machine's stored url stays `http://127.0.0.1:<port>`. `docs/wt-model-server.md` ("`wt-model setup`").
- `wt-model token copy-to --ssh-config FILE` runs ssh as `ssh -F FILE`, for a host the default ssh config does not describe (a VM with its own key, known-hosts file and per-start address). `-F FILE` goes first in both the real ssh argv and the plan's `ssh -G`, the "host must be known" check then searches the files FILE's `UserKnownHostsFile` and `GlobalKnownHostsFile` name (`ssh-keygen -F HOST -f FILE` each; a missing one is not known; a path that is not absolute, or has a space, which `ssh -G` cannot show whole, is refused) instead of `known_hosts`, the plan shows `ssh config   FILE`, and the no-stored-url rerun keeps the flag. FILE is trusted like `~/.ssh/config`, so it must exist and be a regular file (not a symlink or a directory) owned by the user and not writable by group or others; anything else is exit 1 before any ssh runs (only FILE itself is checked, not its parent directories; a FILE with an `Include` line is refused, since the included files are not checked). The fixed options win only for their own keywords: FILE still controls the destination, proxying, `Match exec`, `KnownHostsCommand`, `StrictHostKeyChecking` and `HostKeyAlias`, and with `StrictHostKeyChecking no` the known-hosts check proves nothing. The remote command is the same, an unknown host still needs a terminal (`--yes` never overrides it), the token still travels on ssh's stdin only, and without the flag every call is the same as before unless the config sets a `HostKeyAlias` or known-hosts files (next entries).
- **Behavior change (fix):** `wt-model token copy-to`'s "host must be known" check, with or without `--ssh-config`, now searches the files `ssh -G` reports as `UserKnownHostsFile` and `GlobalKnownHostsFile` for the host, not just `~/.ssh/known_hosts`. A host known only in the default file, while the default ssh config names another, is now unknown (needs a terminal), and one known only in `/etc/ssh/ssh_known_hosts` is known. A path with a space is still refused, as are two neighbouring paths whose space-joined name exists.
- **Behavior change (fix):** `wt-model token copy-to`'s "host must be known" check looks the host up under the config's `HostKeyAlias`, verbatim, when `ssh -G` reports one (with or without `--ssh-config`), since that is the name ssh verifies the key under. It used to look up the resolved hostname, so a config with `HostKeyAlias` and `StrictHostKeyChecking accept-new` whose hostname was already known passed the check with `--yes` and no terminal while ssh accepted an unverified key for the alias. A config without `HostKeyAlias` is checked exactly as before.
- `wt-model alias show <alias> [--json]`, `wt-model alias target add|rm|mv` and `wt-model alias set <alias> --from <other-alias> [--order-offset N] [--keep-first ID[:ORDER]]` (Refs #806): the Aliases tab's review, per-target edits and sync as commands. `show` lists one alias's targets with identity, tier, confidence, prices, the pricing date and each target's window (a `<` marks one below the alias's window), and says where the alias's window comes from; its `--json` document is pinned by `docs/contracts/alias-show.sample.json`. `target add <alias> <ID[:ORDER]>`, `target rm <alias> <ID>...` and `target mv <alias> <ID> <ORDER>` change one alias's targets without restating the rest, applied to the list the registry holds under its lock. `set --from` gives an alias another alias's list (a redirect source gives the list of the alias it redirects to), its groups renumbered to consecutive orders after the `--keep-first` targets or from `--order-offset` plus 1; the alias keeps its own window, and a note names a Claude subscription model the new list drops. All of them keep `alias set`'s contract: `--dry-run` prints the targets, the window, the database rows and now a `changes:` block against the live list; a smaller window asks (`--accept-smaller-window`, exit 3 without a terminal) and is checked again inside the write; an edit the alias already holds is `no change` and writes nothing; one registry write and one route sync. A target id and an alias id in `alias set --dry-run`'s block are now printed with control characters escaped.
- `WT_MODEL_LABEL` names the model server's LaunchAgent label for a run, so a scratch `HOME` can also have a scratch agent (Refs #796). `wt-model setup`, `wt-model restart`, `wt-model token rotate|status` and the Setup tab's `s`, `x`, `R` and `T` then print, bootout, bootstrap and kickstart that label only, read and write `~/Library/LaunchAgents/<label>.plist` (whose `Label` it is), and judge a plist as wt's only under it; their plans say `the LaunchAgent label is LABEL (from WT_MODEL_LABEL), not local.wt-model.serve`. The value must be `local.wt-model.serve` or `local.wt-model.` followed by dot-separated segments of ASCII letters, digits, `_` and `-`, at most 128 characters; an empty value, the LiteLLM label, any other job's label, a case variant of the default (its plist file would be the real one on a case-insensitive volume) and anything with a slash, whitespace or a control character is refused before launchd is asked, and every plan that would touch the agent is refused with the reason (the real label is never used in its place; the Setup tab's agent row says `(WT_MODEL_LABEL refused)` and its `s`, `x`, `R` and `T` show the refusal text); under a scratch label a plist carrying another `Label` (a copy of the real agent's) makes the setup and restart plans and the Setup tab's `s` refuse. Unset, nothing changes and the plist is byte for byte the same. When `HOME` is not this user's own (or cannot be read) while the label is still the default, or `XDG_CONFIG_HOME` is away from the default and the agent's plist does not name a token file under `<XDG_CONFIG_HOME>/wt-model`, the setup, restart and rotate plans and the Setup tab's agent rows now warn that the launchctl steps act on this machine's own server; nothing is refused for it. `WT_MODEL_LABEL` does not move the LiteLLM job `local.litellm.proxy`: a plan step that touches it carries a note when `HOME`, `XDG_CONFIG_HOME` (unless the agent's plist is already under it) or the LiteLLM plist path (`WT_LITELLM_PLIST`) is redirected; with `XDG_CONFIG_HOME` alone, a rotation restarts the real proxy while the new key lands in the scratch config home's pair. A real home that cannot be determined warns too. [docs/wt-model-server.md](docs/wt-model-server.md#a-scratch-launchagent-label-wt_model_label).
- `wt-model config` is a second name for `wt-model model`, subcommands included (`wt-model config list|add|edit|rm|init`); it is not `wt config`, which is the session side. Both spellings open the same Models, Aliases and Setup screen.
- The Models tab has a CTX column (the picker's name for it; after MODEL, never dropped on a narrow terminal; the Aliases tab's is second, ahead of TARGETS) and its form a Context field, the model's own `context_window`: empty when none is stated (the list shows the default `262k*`), a whole number sets it, `0` or an emptied field removes it, a native model's reads `(its agent's own)`. The Aliases tab's Window field hints at the window the alias derives (`derived 131k from <target> (tokens to override)`); a number above 1048576 is refused on the form, a malformed `context_window` is repaired from the Context field, and an empty Context reads `(default 262k)`.
- `wt-model serve` can refresh OpenRouter prices on a schedule (PR 1 of 3 for prices that stay current): set `price_refresh = "6h"` (`1h` to `168h`) under `[cloud_sync]` in the wt-model home's `config.toml`, restart serve, and it runs the openrouter flow of `wt-model cloud-sync` two minutes after the start and every interval, logging `wt-model: price refresh: …` lines on stderr. Off when the key is absent. It reads only OpenRouter's list (the ollama flow has no prices-only mode) and approves no removal: a plan that removes a model is refused whole and the log names `wt-model cloud-sync --only openrouter --dry-run` to review it. Routes are synced only when a price changed. See `docs/wt-cloud-sync.md` "Scheduled price refresh".
- A database route now carries the registry's off-peak hours, so LiteLLM bills them at the off-peak price (before, every hour billed the flat, peak, price while the model picker showed the off-peak one). A model with exactly one `cost.time_prices` row in `UTC` (every row `wt-model cloud-sync` writes for a model with one off-peak level) gets `model_info.off_peak_pricing`: the row's windows (a window keeps the weekday it starts on, one that runs past midnight is cut at midnight), its rates, and the flat price for any rate it leaves unset. A model with two or more applied rows (an OpenRouter model with several levels) or a row in another timezone is skipped, with one `<id>: ...` warning from `wt-model litellm sync` and its dry run, and bills the flat price at every hour as before. A model's own `model_info.off_peak_pricing` wins. The route hash covers the block, so a changed window replaces the stored route once (no proxy restart); a route without one keeps its hash. A route still in `config.yaml` is rewritten once with the block and restarts the proxy once, and an alias row whose target gains a block is replaced once (its id carries the route hash). Requests already logged are not repriced. `docs/wt-cloud-sync.md` "What LiteLLM bills in the off-peak hours".
- The Setup tab of `wt-model setup` has a `T` key that rotates the local server's token through the same plan as `wt-model token rotate` (plan and question on the confirm screen, then the new fingerprint and the stale-copy report). It follows the server's token file, not a session override, and acts only in local mode with a local LaunchAgent and that file present. The apply revalidates the plan under the setup lock and refuses a changed service identity before writing or restarting; the wait uses the runtime record read under that lock. The stale-copy report appears whenever the token write completed, including a failed restart or verification, and distinguishes an unreadable old token from a clean scan. A failed durable write is reported as unconfirmed rather than certainly unchanged, with `wt-model token status` as the check (Refs #790).
- `wt token import [--url URL] [--from-file PATH] [--no-check] [--handshake]` takes a token framed from stdin or `--from-file` (exactly one newline-terminated line, an EOF without the newline being a truncation, at most 4 KiB read, printable ASCII with no spaces; every error names the rule and never an input byte), always offers it to the server, even with `--no-check`, and writes it to `~/.config/agent-wt/remote-model-server.token` at mode 0600 through the Mode tab's remote plan, so `[model-server]` becomes `mode = "remote"` with the stored url or `--url`. A refused token or another API leaves an existing file untouched even with `--no-check`; an unreachable server or a check that could not be made is a refusal unless `--no-check` (then the unverified state is said). It is idempotent, refuses on a machine whose stored mode is `local` even when the environment overrides it (there the token is the server's own file: use `wt-model token rotate`), refuses a surviving inline `token` key before the handshake, and refuses a terminal before reading it for bare input, `--from-file -`, and an opened `--from-file PATH` (including `/dev/stdin`, `/dev/fd/0` and `/dev/tty`), and prints a `wt: note:` when `WT_MODEL_TOKEN` or `WT_MODEL_TOKEN_FILE` is set (they override the stored file). `--handshake` prints the ready line `wt-token-import v1 ready` before reading stdin, which is what `wt-model token copy-to` passes. Exit 0 imported or unchanged, 1 refused or failed.
- `wt-model token copy-to [--url URL] [--remote-wt PATH] [--dry-run] [--yes] HOST` sends the server's token to `wt token import` on HOST over ssh, for a remote client: the token goes to ssh's stdin only, after HOST prints `wt-token-import v1 ready`, and never into argv, the environment or the terminal. HOST must be `[user@]host` (letters, digits, `.`, `_`, `-`, or a bracketed IPv6 host) and already be in `known_hosts`; an unknown host needs a terminal to answer ssh's own prompt and `--yes` never overrides that. The ssh options are fixed (`-T -o RequestTTY=no -o RemoteCommand=none -o ClearAllForwardings=yes -o PermitLocalCommand=no`), its child environment drops every inherited value containing the token (so `SendEnv` cannot forward it), and a `--url` is single-quoted in the remote command so an IPv6 literal survives a zsh login shell. A no-stored-url rerun preserves the server's TLS scheme and names the client's `ca_file`/`WT_MODEL_CA_FILE` step instead of suggesting plaintext http to a TLS listener. Remote output is relayed cleaned and with any token redacted, and only the fingerprint is printed. Exit 0 sent and imported (or `--dry-run`), 1 could not start (nothing sent), 2 the handshake never came or the remote import failed, 3 approval missing.
- `wt token rotate`, `wt token status` and `wt token copy-to` are hidden pointers to `wt-model token rotate|status|copy-to`: each prints one line and exits 1, as for the other moved admin commands.
- `wt-model token status [--scan-transcripts]` and `wt-model token rotate [--dry-run] [--yes] [--no-restart] [--scan-transcripts]` (#790). `status` prints the token file (path, mode, modified time, fingerprint), the running server, whether the server accepts the file's token (it pings the server with it), the client copies on this machine and the files that hold the current value (names only); it exits 0 whatever the state and 1 when there is no readable token file. `rotate` replaces the token file with a generated one (32 random bytes, mode 0600, no backup), restarts the server onto it through the `wt-model restart` engine, checks that the new server accepts it, prints the new fingerprint and names the known files that still hold the old token plus the holders no scan can see (running sessions, remote clients); every refusal comes before anything is written. Exit 0 done or `--dry-run`, 1 refused or could not start, 2 changed but the new server did not answer, 3 approval missing (pass `--yes`). `--scan-transcripts` adds the agents' session transcripts to the scan (bounded by 20 seconds for all roots together, with no file-count cap, so a large transcript directory is read to the end unless the time runs out; a file over 4 MiB is read at its first and last 4 MiB, and oversize transcripts are summarised in one line per root). The stale-copy report is printed whenever the new token was written, including on the exit-2 path where the restart could not be confirmed, and it survives a Ctrl-C during the wait; when the old token could not be read the report says no scan was made instead of claiming no file holds it. Neither prints a token: only a fingerprint. `tokenfile.Fingerprint` (the first 8 hex characters of SHA-256 over `wt-model-token-fp-v1`, a NUL and the token) is the one function that makes it. By hand, `umask 077; head -c 32 /dev/urandom | base64 > FILE` and `wt-model restart` remain the fallback. `docs/wt-model.md` has the section.
- The Setup tab's token group says whether the server holds the token file's token: `ok (FINGERPRINT); server holds it`, or `ok (FINGERPRINT); restart needed (press R)` when it does not (`server does not hold it` when R cannot act then). No line is shown when the check was not made or the server did not answer, nor when the session's token file (`WT_MODEL_TOKEN_FILE` or `[model-server] token_file`) is another path than the file the server loaded (the LaunchAgent's `--token-file`, else, on a host with no plist naming one, the `token_file` of serve's runtime record `serve.json`; #797): a stale copy's 401 is not a reason to restart.
- `wt-model restart [--dry-run] [--yes] [--reload]` restarts the serve LaunchAgent: one atomic `launchctl kickstart -k`, or a reload when the plist's arguments changed; it asks first when client sessions use the server and never prints the token. When the new server does not answer in time it exits 2, and its two recovery texts (`the old wt-model (pid N) is still shutting down ...`, `no new wt-model started within ...`) name `wt-model token status` as a way to check; these texts are new with the command, so no released wording changed and nothing is **Breaking**. See `docs/wt-restart.md`.
- `wt-model alias set <alias> [--target ID...] --context-window N` gives an alias its own window (`0` removes it; without the flag a set keeps the stored one; without `--target` the alias must exist and keeps its stored targets and orders, and an alias that does not exist, a redirect and a call with neither flag are refused, exit 1), an `alias apply` file's `context_window` writes it (an entry without the key keeps the stored override; apply never removes one), `alias list --toml` prints it so `apply` of its output is a no-op, and `alias rename` moves it to the new alias. `alias list` marks a window resting on the default with `*` (`262144*`) and `--json` gains `context_source` (`set`, `derived`, `default`; absent when the window is unknown), the dry run's `context:` line marks a default the same way, and a set or apply that leaves an override above what its targets can hold prints one `wt-model: note:` line naming the limiting target. A hand-written malformed alias `context_window` now makes `alias set` refuse (naming `--context-window N`) instead of reporting `set alias` and leaving the alias frozen. A file's `context_window = 0` is refused with the way to clear an override (`alias set <alias> --context-window 0`), since apply never removes one. The dry runs of `alias set` and `alias apply` print the same override note as the real run, and `alias set --dry-run` refuses what the real run refuses over an alias malformed outside its targets, in the real run's words, and says `no change` (with no note) where the real run would; a window-only set leaves the targets array as the file spells it. **Install gate:** an older binary freezes an alias holding the key, so install the context-window build of PR 1 on both machines (and restart `wt-model serve`) before the first write of an override.
- The Aliases tab's add/edit form has a Window field for the alias's own `context_window` (the same override as `wt-model alias set <alias> [--target ID...] --context-window N`): a whole number sets it, `0` clears it, empty keeps the key as it is (a pre-filled field you empty clears it), anything else is refused on the form in the command's words with nothing written; a value above what the targets can hold is saved with the command's note on the status line (and on the shrink question), a value below it silently. `Enter` on Targets still saves, and on Window too. For an alias whose stored `context_window` is malformed the form's refusal names the window field instead of `--context-window`.
- `wt usage [--since DUR] [--json]` and `wt-model usage [--since DUR] [--json]` report what each gateway alias and each served model handled over a window (`--since` 1 minute to 90 days, default 1 hour): one block per alias (the Claude slot aliases first) with every target of its chain and what it served, then a table of the served models, from the registry's aliases joined with LiteLLM's spend log. `wt usage` asks the model server's new `GET /control/v1/usage?since=SECONDS` and needs a configured model server (exit 1 without one, and for a server that predates the endpoint, which answers 404 `not_found`); `wt-model usage` reads the registry and the spend log on the host, with serve stopped. An unreadable spend log still prints the chains with no counts and exits 1; `--json` prints the document either way (`usage_status` `ok`, `not_configured` or `unavailable`). No `schema` bump, so an old and a new pair keep working with each other, but run `make install` on both machines and restart `wt-model serve` on the host before `wt usage` works against it. Reference: `docs/wt-usage.md`; fixtures `docs/contracts/usage-report.sample.json`, `usage-report.unavailable.sample.json` and the `usage` member of `model-api.sample.json`.
- `wt-model alias apply <file> [--dry-run] [--accept-smaller-window]` creates or replaces several aliases from one file of `[[aliases]]` tables in one registry update and one route sync (all or nothing; an alias whose effective targets already match is `no change` and not rewritten, but a malformed registry alias never is: one whose fault is in its targets is rewritten, which repairs it, and one whose fault is elsewhere in its table (an unknown key, a non-string `notes`) refuses the file with the remedy; one shrink question for every alias; it never removes an alias the file omits and creates no models), and `wt-model alias list --toml` prints the existing aliases in exactly the shape `apply` reads, so `alias list --toml > groups.toml` on one machine and `alias apply groups.toml` on another sets up the same groups (Refs #751). Sample: `docs/contracts/alias-apply.sample.toml`.
- An alias may name several local targets (#690): `config.AliasFault` now refuses only two local targets of one Exclusive-tenancy family (mtplx), not every second local target. A start of such an alias starts each local target in turn through the same per-model path (steps `starting <id> (i of n)`, a running routed target skipped so a re-post resumes, a final check that no later start displaced an earlier one, no rollback on a partial failure), the job is keyed by the alias id, the catalog row reads every local target, a slot profile counts the alias's whole local set as one local model, and a stop of the alias names every target. `Config.AliasLocalTargets` lists them; `AliasLocalTarget` is its first.
- Context windows, follow-up to #626 (#689): pi's `models.json` entries take the catalog's window instead of a fixed 262144 (an existing `_launch: true` entry follows a changed known window); the model picker has a **CTX** column (and the mode line names the highlighted row's window); `wt profile show` prints a `context:` line and `wt profile list` the declared `context`; a slot profile may set `context` (`wt profile slots add|set --context N`, claude only, 0 derives it again); a launch of a claude or pi gateway model with no known window prints one `wt: note:` naming `wt-model model edit <id> --context-window N`; and `wt-model alias set` checks a window shrink again inside the registry write and refuses one that is not the pair you approved.
- `wt-model alias rename <old> <new>` (#687): gives an alias a new id and keeps the old one working as a **redirect** (`redirect_to = "alias/<new>"` in `registry.toml`, no `targets` of its own: it routes to the new alias's targets, so a later `alias set` moves both). Both ids keep LiteLLM rows with no gap and no restart; the output ends with `wt profile slots repoint <old> <new>` for each session machine. `wt-model alias rm --finished` removes every redirect no client session uses; `alias list` gains a REDIRECT column (only while one exists) and a `redirect_to` JSON field (null when absent; same version). `wt profile slots repoint <old> <new> [--dry-run]` rewrites every slot (and env) value on the old id to the new one in one locked, backed-up, idempotent write, and a slot launch on a redirect prints one note naming it. The model server's catalog row carries `redirect_to` (schema 2, additive). An older `wt-model` freezes a redirect as malformed: update the server first.
- `wt remove --record <id>...` prunes rescue records (the `refs/wt/rescued/<id>` refs), and `wt worktrees` lists them in a `Rescue records` block (`--plain`) and an optional `records` array (`--json`) (#543). A record a worktree still matches is refused; one younger than 7 days or of unknown age needs `--accept-loss`; the delete is a compare-and-swap on the listed commit and the result prints `git update-ref <ref> <commit>` to restore it until gc. The JSON contracts gain `records` (additive; row kinds unchanged). The tick list does not show records; its header carries a one-line pointer.
- A launch by `--root`, `-W` or `--cwd` (and `wt smoke --cwd`) on a branch whose pull request is merged now warns `PR #N is merged` in the one launch question, as the picker already did. It asks `gh` in the background and waits at most about a second: no `gh`, a failure, a slow answer, a non-GitHub origin, the default branch, a brand-new branch, an open PR, or a branch name reused after its PR merged all add no warning and never block or delay the launch (Refs #585).

- `wt-model` holds the host-admin commands (phase 4 stage 2): `wt-model setup` (the Setup tab: this machine's LaunchAgent, token file and LiteLLM key; local and native), `wt-model model` (the Models tab TUI), `wt-model model init|list|add|edit|rm`, `wt-model served`, `wt-model warm`, `wt-model stop <provider>|--all`, `wt-model cloud-sync` and `wt-model litellm sync|list|providers|restart`.
- `wt-model serve` keeps a runtime record, `~/.config/wt-model/serve.json` (pid, listen address, token file path, never the token; mode 0600), and removes it on a clean stop.
- A stored **model-server mode**: `mode` under `[model-server]` in `config.toml` is `native`, `local` or `remote`, and `WT_MODEL_MODE` overrides it (so does `WT_MODEL_URL` with a token, which reads as remote). With **native** mode chosen, `wt -A <agent>` and the agent picker launch a model-driven agent natively (#615): no model prompt, no client session, the agent's own configuration decides the model. One `wt:` line says so. `-W`, `--root`, `--cwd`, the guard, `--yolo` and arguments after `--` work as usual; `profiles.toml` overlays do not apply, and no last-picked or usage record is written. An explicit native ignores stray `url`/`token_file` values. A launch that asks for a model (`-M`, `-T`, `-F`) still refuses. See `docs/wt-session.md`.
- A **Model server tab** (now split between the Mode tab of `wt config`, which has two tabs, Agents and Mode, and `wt-model setup`): it shows the mode and what the machine has, and writes `[model-server]` as a plan you confirm. For `local` it makes the token file `~/.config/wt-model/server.token`, sets wt-model's LiteLLM pair and installs the `local.wt-model.serve` LaunchAgent; for `remote` it stores the url and a token file (or a pasted token, written 0600 to `~/.config/agent-wt/remote-model-server.token`). It stays reachable when `config.toml` has a syntax error or a key that does not decode (in `[model-server]` or elsewhere), lists the problem and writes nothing until you fix it. See `docs/wt-config.md`.
- The **first-run gate**: on a terminal, the first launch that needs a model with no mode chosen opens `wt config` on the Mode tab once (then `wt-model setup` when you chose local and accepted), then goes on with the mode you chose (or ends with exit 1 when none was). A command agent (`wt -A shell`) needs no mode and never opens it.
- **LiteLLM plist writes** from the Setup tab of `wt-model setup` (local mode, each a plan you confirm; `docs/litellm-setup.md`): it creates `~/Library/LaunchAgents/local.litellm.proxy.plist` (0600, new master and salt keys) only when no plist exists and the `litellm` binary and its `config.yaml` do; it rotates `LITELLM_MASTER_KEY` in an existing XML plist after a backup to `~/.config/wt-model/backups/` (a 0700 directory, never beside the plist in LaunchAgents) and pairs wt-model with the new key; and it tightens a looser plist to 0600. It never changes `LITELLM_SALT_KEY`, `DATABASE_URL`, provider keys or the UI login. A url containing an `@` anywhere (a `user:password`, with or without a scheme, however it is typed) is refused with a fixed message that echoes no part of it (not even the host): wt does not store credentials in config.toml; use a token file. Such a url, stored in config.toml or set in `WT_MODEL_URL`, is shown only as "(hidden: the url contains an @)" and is never pinged (a failed ping's text quotes the parsed host, or the whole url when malformed, so redaction cannot be relied on): the server check reads "not checked: the url contains an @; retype it without credentials".

### Changed

- The picker's launch-gate warnings and the local-model profile question are now popups inside the picker (issue #625, picker half): answered before the terminal is released, a go-back (at either popup) returns to the picker (wt stays running, nothing created or started, holds released) instead of ending the run with exit 3. The flag paths (`--root`, `-W`, `--cwd`) and `wt smoke` keep their raw `[Y/n]` prompt and exit 3. With no terminal, no warnings or a preset path nothing changes.
- The worktree picker and `wt worktrees` list fit narrow terminals by keeping the worktree, branch and PR: `IGN`, `STATUS`, `DIFF` and `VERDICT` drop first (in that order; PR# is no longer the first column to go), then the PR's state word, which becomes one character in front of the number (`✓12` merged, `●12` open, `✗12` closed; `#12` for any other state), then `WORKTREE` and `BRANCH` merge into one `NAME` column (the worktree, else the branch), which is cut with `…` last and never takes the PR number with it. The detail block under the list names the highlighted row's verdict, status, ignored count, PR state and branch (and a cut name, whole) whenever the table does not draw them. The table measures names in terminal cells, so a CJK name cannot push the PR number off the edge. `docs/style-guide.md` L6 and L8 carry the matching exception.
- **Breaking:** every host-admin command moved from `wt` to `wt-model` (phase 4 stage 2): `wt model init|list|add|edit|rm` → `wt-model model init|list|add|edit|rm`; bare `wt model` (the Models tab) → `wt-model model`; `wt cloud-sync` → `wt-model cloud-sync`; `wt litellm sync|list|providers|restart` → `wt-model litellm sync|list|providers|restart`; `wt served` and `wt warm` → `wt-model served` and `wt-model warm`; `wt stop <provider>` and `wt stop --all` → `wt-model stop <provider>` and `wt-model stop --all` (run on the machine that runs the model server; they ask about the running server's client sessions through its runtime record). Flags, output, JSON and exit codes are unchanged (cloud-sync keeps its codes 0 to 5; its error lines now start `wt-model: `). Each old name prints one line, `wt: <old> moved to wt-model — run 'wt-model <new>'; nothing was changed`, and exits 1 (for example `wt: cloud-sync moved to wt-model — run 'wt-model cloud-sync'; nothing was changed`). Stay in `wt`: `wt model list --server`, `wt stop <model>` (a provider or `--all` is the pointer) and `wt litellm status|set` (in both binaries). `wt config` now has two tabs, Agents and Mode (native, remote, or local as a pointer that offers to run `wt-model setup`); this machine's local setup is `wt-model setup`. Callers moved with it: modeltiers reads `wt-model model list --json` and llmbench's omlx backend calls `wt-model warm` and `wt-model served`, so `wt-model` must be on PATH for both; the LiteLLM update script feature-detects and runs `wt-model litellm restart`, `scripts/update/wt` reads an install without `wt-model` as stale, the stale-pricing notice says `run 'wt-model cloud-sync'`, and the skills run the new names. `wt-model litellm restart` reads only the proxy pair: a config.toml or registry that does not load no longer affects it (before, a config that failed to load made it restart without waiting).
- **Breaking:** `wt-model litellm set --url` and `wt litellm set --url` refuse a LiteLLM url that contains an `@` anywhere (a `user:password`, with or without a scheme), exit 1, with a fixed message that quotes none of it, and write nothing; give the key with `--api-key` (#640). A url with an `@` already stored is still what the gateway forwards to, but it is never printed: `litellm status` (text and `--json`), the Mode tab of `wt config` and the Setup tab of `wt-model setup`, their plans and every error show it only as "(hidden: the url contains an @)", and the Setup tab's LiteLLM checks do not request it ("not checked: the pair url contains an @"). A plan that re-sets the pair (use the plist's key, an entered key, create, rotate) writes the `http://localhost:<port>` url it derives, as before. A `config.toml` that does not parse because a `url` (or `*_url`) is typed without quotes — in the `~/.config/wt-model/` home, the legacy `[litellm]` table or `[model-server]` — is reported by line and key name only, never with the parser's message, which quotes the text in front of the `@`.
- **Breaking:** a model-server url that contains an `@` anywhere (`WT_MODEL_URL` or `url` under `[model-server]`, with or without a scheme) is now refused before any request, exit 1, with a fixed message that quotes no part of it: `the model server url contains an @ (read as a user:password); wt does not use credentials in the url: use a token file (WT_MODEL_TOKEN_FILE or token_file under [model-server])` (#639). A url with a valid scheme and a `user:password` used to work, since the userinfo was ignored and the request carried only the `Authorization: Bearer` header; a schemeless or malformed one printed the password in its "not reachable" error and `--listen` hint. Drop the userinfo (percent-encode an `@` a path really needs as `%40`). Native mode still ignores the url. A url with no host (or one that does not parse) now fails with fixed text too, never echoing the url.
- **Breaking:** every `wt` run that needs a model is now a **client session**
  of a model server (`wt-model serve`): the pickers, `-M`, `wt start`/`wt stop
  <model>`, `wt job`, `wt smoke`, `wt model list --server` and the spend in
  `wt stats` all come from one endpoint and one token, named under
  `[model-server]` (`mode`, `url`, `token_file`) in `~/.config/agent-wt/config.toml`
  (written by the Mode tab of `wt config` or `wt-model setup`, or by hand; the environment
  overrides with `WT_MODEL_MODE`, `WT_MODEL_URL`, `WT_MODEL_TOKEN_FILE`). With
  no mode chosen a model-needing command refuses before anything starts
  (exit 1), naming `wt config` and `WT_MODEL_MODE` (on a terminal it opens the
  tab first). This **reverses** the earlier native fallback, which launched
  natively whenever nothing was configured: native is now an explicit mode.
  A session never starts a server itself and never guesses an address. Every agent reaches its model through the
  server's gateway: the direct routes and pi's direct `models.json` rewrite
  are removed, and pi's file now holds the gateway origin and the client
  token (written mode 0600), never the LiteLLM key. `[litellm] enabled` is
  retired (kept as written on save, read by nothing; a `true` value prints
  one note per process) and `wt litellm on|off` are hidden stubs that change
  nothing and exit 1. The `[litellm]` `url`/`api_key` stay in `config.toml`
  as host state `wt-model serve` reads to reach the proxy. Host commands
  still read the registry on the machine they run on (they live in
  `wt-model` since phase 4 stage 2; see the first bullet). See `docs/wt-session.md` and
  `docs/deployment.md`.

- **Breaking:** the post-exit stop picker is gone. A run ends its client
  session when the agent exits (a killed wt cannot tell the server, and the
  server's 60 s TTL ends the client
  session instead), and the model server stops a local model no live client
  session uses once its idle grace has passed (`--idle-grace`, default 10m).
  `wt start <model>` registers a client session around its job, so nothing it
  loads stays up forever, and says so on stderr. `wt smoke` reduces its exit
  step the same way: with a model server configured there is no stop prompt
  at all. The pid-based in-use counting (`internal/refcount`) is removed; an
  existing install may still hold `refcount.jsonl` and `refcount.jsonl.lock`
  beside the other state files, which nothing reads or writes any more.

- An older wt that saves `config.toml` drops the `mode` key from `[model-server]` (it does not know it); choose the mode again after going back to this version.

- `make build`/`make install` now produce `bin/wt-session` and
  `bin/wt` (the same binary under two names — `wt` stays what you type, and
  the stderr prefix and the `wt <version>` word stay `wt`) beside
  `bin/wt-model`; `cmd/wt` is renamed `cmd/wt-session` and the `*-wt` shims
  keep `exec wt`. An install that predates the split (only `~/.local/bin/wt`)
  gains `wt-session` and `wt-model` with one `make -C wt install`.

- A "no" at any question now exits 3 with one line, `wt: approval missing:
  declined; nothing was <started|stopped|removed|launched|created|changed>`,
  like a missing approval: the replace, others, stop and `model rm` questions,
  the `wt: continue? [Y/n]` launch question (the picker's included, which
  ended with exit 0 and no message) and the `y/N` questions of `wt remove`,
  `wt rescue` and `wt restore-root` (their `not confirmed` line now reads the
  same). `wt cloud-sync` keeps its own codes.

- The worktree list's `PR#` column names the PR and its state (`#555 merged`,
  `#3 open`) and shows `?` while a PR lookup could not answer; the row's
  badges after the verdict no longer repeat PR info, and the `/` filter keeps
  finding a row by its PR number through the column. `PR#` is left-aligned,
  and when a narrow terminal drops it the detail block names the highlighted
  row's PR instead.

- `wt cleanup` is now `wt worktrees` (`wt cleanup` stays as an alias). On a
  terminal the list is grouped by kind (WORKTREES, LOCAL BRANCHES, REMOTE
  BRANCHES) with per-row tags, lists the primary checkout, the default branch
  and held worktrees, shows every remote's branches and does not fetch when it
  opens (`--fetch` fetches every remote first, the list's `F` while it is
  open); `--json`, `--plain` and a pipe still fetch first unless `--no-fetch`.
  In the list a remote ref folds into the local row it belongs to (the head's own
  upstream, else `origin/<name>`) as its `upstream`; `--json` and `--plain` still
  list it as its own row too. A held
  session and the default branch are floors, not hard stops: the row reads
  less sure and `wt remove` needs `--accept-loss` (and `-D` for a branch not
  proven merged). An unknown PR lookup also floors a row below proven (`?` in
  the `PR#` column),
  except when `origin` is not on GitHub (or not recognised as github.com). An
  open PR is a hard stop only on an `origin` branch or one that targets it. `cleanup-list` gains `hard_stop` and
  `upstream` (additive, version 1 unchanged). The launch picker is a view over
  the same rows. See `docs/wt-cleanup.md`.

- A dirty original that `wt rescue` has copied now reads removable with
  `--accept-loss` when its index and working tree are exactly what the record
  captured: the row is `less_sure` (reason `preserved`, never default-ticked),
  needs no `--force`, and `wt remove` re-checks the record right before
  `git worktree remove` (a change then is `skipped_changed`). The preview adds
  `uncommitted changes are kept in <ref> (copy: <path>)`. Not kept: ignored
  files, file modes beyond the executable bit, empty directories. Cost: a
  covered row hashes its changed files on every list and re-check, and once
  more before removal. `cleanup-list` and `remove-result` are unchanged.
- A clean original that `wt rescue` has copied now reads removable. `wt cleanup`
  reads the `refs/wt/rescued/*` records; when one matches a branch or
  detached worktree with no staged, unstaged or untracked changes, whose own
  commits are the only thing missing from the remote-tracking refs, the row
  is `proven` with evidence `rescued` and the informational reason
  `preserved`, and `wt remove <path> --yes` removes it and its own branch
  with no other approval. A row with uncommitted changes stays unique work
  (`--accept-loss --force -D`) unless B2 below covers it. Ignored files, an open or
  unknown PR and a local base keep their usual effect. `cleanup-list` gains the evidence
  value `rescued` and the reason code `preserved` (additive, version 1
  unchanged); `remove-result` is unchanged. See `docs/wt-cleanup.md`.

### Fixed

- A launch in a bare repository's linked worktree now warns that another session holds it (and that it has uncommitted changes, or its upstream is gone) and prints `launching in <dir>`, from `-W`, `--cwd`, `wt smoke --cwd` and the picker. It said nothing, so a second agent could start in a worktree already in use (Refs #29).
- Creating a worktree in a bare repository now prints the creation line. The branch and worktree were created unannounced (Refs #30).
- A remote-tracking name (`-W origin/<branch>`, or the picker's remote row) whose worktree directory another branch holds is now refused before anything is announced. wt first printed a creation line with an empty path, then failed with `already in use by branch`.
- A slot-profile launch from the picker in a linked worktree of a bare repository now claims that worktree while the agent runs. It claimed nothing, so another `wt` session did not see it as held and could offer to remove it. Other picker launches there already claimed it.
- opencode's `--auto=true` now follows `run` where `run` is the command. opencode v2.4.6 declares the flag on `run` only and rejects it in front (`Unrecognized flag: --auto in command opencode run`), so every opencode row of `wt smoke` and `wt --yolo -A opencode -- run <prompt>` failed there; 1.18 accepts it in both places. `wt smoke`'s one-shot is now `opencode run --auto=true <prompt>` and the passthrough becomes `opencode run --auto=true <prompt>`; the interactive launch and any other passthrough subcommand still lead with `--auto=true` (Refs #849).
- Under a scratch `WT_MODEL_LABEL`, every bootstrap of the model server's LaunchAgent (the setup plan's, `wt-model restart`'s when the job is not loaded, and a reload's) re-reads the plist right before `launchctl bootstrap` and refuses one that cannot be read or whose own `Label` is another (`... (it changed since the plan), so wt does not load it; nothing was loaded: check again`), running no later step; a plist rewritten with `Label local.wt-model.serve` between the plan and the apply could otherwise load the real job. A reload reads it before its bootout too, so such a plist leaves the running server alone (`nothing was changed`), and a setup plan refused after it set the LiteLLM pair gives its by-hand `launchctl bootstrap` of the agent's plist only once that plist carries the scratch `Label` again. The default label's bootstraps read nothing new and load the plist as before (Refs #822).
- The Aliases tab of `wt-model model` no longer prints a control character
  from the registry in its older status and error lines (the remove refusals
  and `removing`/`removed`, the refusal for `enter` on a redirect, the form's
  refusals and `no change`, a read's load error, and the load banner the Models
  and Aliases tabs show): each is made printable where it is stored, the way the newer
  screens already were, so an id or an error that quotes one with an escape
  sequence from a hand-edited registry reads with a `?` for each control
  character instead of reaching the terminal. A multi-line load error keeps
  its line breaks. The Models tab is covered by the next entry (Refs #813).
- The Models tab of `wt-model model` no longer prints a control character
  from the registry either: a row's id, family and location in the table, the
  detail block under it (id, provider, tags, target, draft, path), the remove
  prompt, the remove refusals and `removing`/`removed`/`not removed`, a
  probe's load error, the form's `Edit` and `Register` titles and refusal,
  the form's Provider row (edit and register) and Provider choice (add), and
  the `saved`/`added`/`no change to` status are made printable where they are
  stored or drawn, so an id or a provider id with an escape sequence from a
  hand-edited registry reads with a `?` for each control character (a save
  still sends the provider id as the registry holds it). The Family field no
  longer offers a family holding a control character as a suggestion: its
  completion drew the escape as it is, and accepting it wrote a different
  family than the registry's (the field drops control characters). A
  multi-line refusal or load error keeps its line breaks, and on the Aliases
  tab a refused save and a refused target edit now keep theirs too, instead
  of drawing each break as `?` (Refs #818).
- `wt usage` showed `$0.00` for every ollama cloud and OpenRouter model, and a
  registry price change reached no route. A database route's token prices
  (`input_cost_per_token`, `output_cost_per_token` and the two cache keys)
  were written to `model_info`, which LiteLLM's `/model/new` drops, so any
  model its built-in cost map does not know was priced at zero. They now go
  in `litellm_params`, which LiteLLM keeps and prices from, and the route
  hash covers them, so the next sync (`wt-model litellm sync`, a
  `wt-model cloud-sync`, or `wt-model serve`'s start) replaces each priced
  route once, with no proxy restart (each route is briefly missing between its
  delete and its add, so a request in that moment gets model-not-found; a
  failed add leaves it missing until the next sync), and a later price refresh
  reaches the proxy the same way. Requests already logged keep their `$0.00`: LiteLLM
  prices a request when it is served. Every amount stays an estimate at list
  price, and an ollama total reads high: LiteLLM records no cached tokens for
  an `ollama_chat` request (0 of 3,440 deepseek rows in a 24 hour sample, where
  the Claude rows were 96% cached), so every prompt token is priced at the
  input rate, not the cache price. `config.yaml` rows are unchanged. Install
  the new `wt-model` and restart `wt-model serve` for the sync to run.
- `wt-model litellm sync` and `sync --dry-run` no longer warn that wt did not
  write the session affinity settings when `router_settings` is a YAML alias
  or comes from a root `<<` merge key and the shared block already sets all
  three keys (any value, `false` included), nor that it did not write
  `cancel_on_disconnect: true` when such a shared `general_settings` already
  sets it (Refs #758). The warning still fires, with the same text, while a
  key is absent or null there or the shared block is not a mapping wt can
  read (one read through a mapping with more than one `<<` key counts, since
  LiteLLM's loader lets the last win where wt would take the first), and wt
  still never writes through the shared block. The affinity-off warning (a
  checks list without `session_affinity`) now judges an aliased or root-merged
  `router_settings` too, not only a literal one (but not one read through
  repeated `<<` keys).
- A `<<` merge in `config.yaml` whose value aliases a list of mappings
  (`<<: *overrides`) is now read like an inline list. It was ignored, so wt
  could write `session_affinity_repin_on_failover: true` over a `false` the
  list supplied (#760). A literal `router_settings` or `general_settings`
  with more than one `<<` key is no longer written into and draws the skip
  warning (`is read through repeated merge keys (<<)`), since the proxy's
  loader lets the last key win where wt took the first (#761); and a literal
  one that is not a mapping now draws it too (`is not a mapping`, #762).
  Fold repeated merges into one list (`<<: [*a, *b]`) to have wt fill the
  keys again (Refs #758), keeping in mind PyYAML 6.0.4 reads a key two
  sources of one list both carry last-wins, where wt takes the first; keep a
  contested key in one source there.
- A `general_settings` (or `litellm_settings`, `environment_variables`)
  whose resolution carries repeated merge keys is now reported as one wt
  cannot vouch for, instead of being read as if wt's first-source reading
  were the proxy's (the follow-up to #760-#762). `wt-model litellm sync` says
  wt cannot tell whether the database routes are on (it said nothing when its
  read saw `store_model_in_db: true`, and "database routes are off" when it
  did not); the subscription check reports each unvouchable block (the
  `forward_client_headers_to_llm_api`, credential, `key_management_system`,
  `use_azure_key_vault`, `use_google_kms` and `store_prompts_in_spend_logs`
  probes stand down there) instead of a verdict read from one source; and
  `wt stats` refuses a `general_settings` it cannot resolve with
  `ErrInvalid` instead of reading a possibly different database than the
  proxy logs to (`WT_LITELLM_DATABASE_URL` names one explicitly). A block
  whose merges carry no repeated keys is read exactly as before.
- A LiteLLM key rotate on the Setup tab of `wt-model setup` no longer refuses
  a loaded `local.wt-model.serve` LaunchAgent just because its plist is not
  marked `managed by wt` (#708): the plan leaves that hand-written plist as
  written and restarts it with `launchctl kickstart -k`, provided the
  `--listen` and `--token-file` it runs match what the plan would store as the
  url and token file (the listen by port) — a plist wt cannot read back as
  those arguments, one that names another listen or token file, and an
  unloaded agent all still refuse, and every other plan still refuses to touch
  a hand-written plist. A kept agent is reloaded only through the kickstart,
  never a bootout plus bootstrap of the file wt does not write.
- The local-model profile popup offers a third answer, **launch without
  profile** (the middle item, or `n`): a profile is optional, but the popup's
  only two answers were "apply profile" and "go back", so a local model whose
  profile the person did not want could not be launched from the picker at
  all. `n` keeps the meaning it had in the raw `/dev/tty` prompt this popup
  replaced ("no, do not apply it, launch anyway"); going back is `esc` or the
  last item, and `q`/`ctrl+c` decline and quit wt. Both ask popups' footer now
  names every answer key with what it does: `[enter] choose`, `[y] launch`,
  `[esc] back`, plus `[n] decline` on the gate and `[n] launch w/o profile` on
  the profile popup — the `y`/`n` shortcuts are discoverable without the
  changelog (style guide T5). The carried answer still reaches the applier as
  `(rp, false)`, so the released phase never asks again.

### Added

- `wt job [ID] [--cancel]` lists the model server's queued and running
  start/stop jobs (all models, or one model's; oldest first), shows one
  job's state and steps, or cancels one. `wt model list --server [--json]`
  is the model server's catalog as a session sees it (state, action, tier,
  price, client sessions); the plain `wt model list` stays the host registry
  listing that modeltiers reads. `wt stats`' spend columns now come from the
  model server (`GET /control/v1/spend`), which reads LiteLLM's spend log on
  its own machine — `psql` is needed there, not on the session machine.
  Reference: `docs/wt-job.md`, `docs/wt-model.md`, `docs/wt-stats.md`.

- `wt-model serve --listen ADDR --token-file PATH [--idle-grace DUR]`, a
  second binary built beside `wt`: a control API (`/control/v1/`) that lists,
  starts and stops local models for agent sessions on other machines, and a
  streaming gateway (`/v1/`) to the LiteLLM proxy. A bearer token is required
  on every address. Reference: `docs/wt-model-server.md`.

- `wt restore-root [--to DIR-NAME] [--dry-run] [--yes] [--json] [--no-fetch]`
  moves the branch the repository's root has checked out, with its staged,
  unstaged and untracked work, into a new worktree under `.worktrees/` and puts
  the root back on the default branch (the same branch, not a copy; the
  default is fast-forwarded to `origin/<default>` only when that is a strict
  descendant, never by a merge). The work is carried and verified by the
  `wt rescue` engine and a record `refs/wt/rescued/<id>` is written before the
  root is reset, so every failure leaves the work reachable and says where.
  It refuses, creating nothing, a detached root, a root already on the
  default branch (exit 0), a default branch checked out elsewhere, a root held
  by another live `wt` session, a repository that does not ignore
  `.worktrees/`, an ignored file the move would overwrite, assume-unchanged or
  skip-worktree entries (so a sparse checkout) and every state `wt rescue`
  refuses. Exit 0 moved (or would move, or already on the default), 1 could
  not start, 2 refused or failed, 3 approval missing. New contract
  `docs/contracts/restore-root-result.*`. Cost: one `git fetch --prune` per
  remote (none with `--dry-run` or `--no-fetch`) and one extra fingerprint at the
  release. The one launch confirmation (`wt: continue? [Y/n]`, which lists
  the warnings) prints a hint pointing at it when the root is on a non-default
  branch. `wt rescue` of the primary
  checkout still refuses, now naming `wt restore-root`. See
  `docs/wt-cleanup.md`.
- `wt rescue` leaves a record after a verified copy: the ref
  `refs/wt/rescued/<id>` in the source's repository, holding the source's
  commits and its working state (staged, unstaged and untracked non-ignored
  files) as two commits. The text output gains a `record:` line and
  `--json` an additive `record {ref, commit}`. If the record cannot be
  written the rescue stays `moved` with a `record_not_written:` warning.
  When this entry was written nothing read the record; `wt cleanup` and
  `wt remove` now do (see the entry above for what changed). See
  `docs/wt-cleanup.md`.
- `wt cleanup` lists the repository's worktrees, local branches and origin
  branches in four groups by how sure wt is each can go (proven merged, looks merged and less sure, has work that exists nowhere
  else, in use or locked), with the evidence per row. A terminal list does not
  fetch when it opens (`--fetch` fetches every remote first, the list's `F`
  while it is open); `--json`, `--plain` and a pipe fetch first unless
  `--no-fetch`. It prints text with `--plain` or a pipe and one JSON
  document with `--json` (`docs/contracts/cleanup-list.*`), and a branch
  at or behind the base and younger than `--min-age` (default 10m) is never proven merged. On a
  terminal, enter removes the ticked worktrees, local branches and proven
  `origin` branches after a confirmation (`y` when every entry is proven, the
  typed word `delete` otherwise; when any entry deletes an `origin` branch the
  required word is `delete origin`, and `y` and the plain `delete` never grant
  it).
  `wt remove <worktree-path-or-branch>...` removes named targets through the
  same engine, re-checking each first, with one flag per approval (`--yes`
  for a proven item, `--accept-loss`, `--force`, `-D`), plus `--dry-run`,
  `--json`, `--no-fetch` and `--min-age`. Exit 0 removed, 1 could not start,
  2 some item refused, skipped or failed, 3 approval missing (no `--yes` and
  no terminal, or declined); `docs/contracts/remove-result.*`. See
  `docs/wt-cleanup.md` (#520).
- `--root` launches in the repository's primary checkout from anywhere and
  consents to the root warning alone — only that warning is then not shown;
  root drift (`root is on <b>, not <d>`), a root another live session holds, and
  any other warning still ask the one launch confirmation `wt: continue?
  [Y/n]` on a terminal (the shared-root menu and `--allow-shared-root` are
  gone). A `--cwd`
  or `wt smoke --cwd` launch standing in a repository root, and `-W <the
  root's branch>`, warn and proceed — on a terminal the one launch question
  `wt: continue? [Y/n]` (default yes) comes first; with no terminal the
  warnings print and the launch proceeds, never refusing (first shipped in
  #523 as gates: `--cwd` at a root asked a default-no question and,
  **breaking for scripts,** refused with no terminal and named `--root`, so
  scripts swapped `claude-wt --cwd` for `--root`; `-W <the root's branch>` was
  refused and pointed at `--root`; `wt smoke --cwd` asked at a root). The
  worktree picker dropped the root row (#523); the unified worktree list
  shows it again, tagged `root`.
- `wt remove origin/<name> --remote` (and, in the `wt cleanup` list, a proven
  `origin` row ticked by hand and confirmed by typing `delete origin`) deletes
  a merged branch on origin. Nothing else grants it (`--yes`, `y`,
  `--accept-loss`, `-D`, `--force` and the plain `delete` do not), only a
  proven row qualifies (a merged PR with exactly that head, nothing open on or
  targeting it, origin fetched this run, so `--no-fetch` refuses it), and the
  push is a lease on the listed commit, so a branch pushed to since is left
  alone. The result prints the commit and `git push origin <sha>:refs/heads/<n>`
  to restore it. Fetching is the user's call now (it used to run on every
  list, never prompting); `--json` and `--plain` still fetch by default,
  `--no-fetch` stops them, and the header and JSON (`fetch.remotes`) say what
  was fetched or that nothing was. Origin rows whose tip moved after their PR
  merged are now less sure.
- `wt rescue <worktree-path-or-branch>` copies a worktree's local-only work into a new branch (`rescued/<name>`, or `--to NAME`) and worktree under `.worktrees/`: the branch starts at the original's exact HEAD (so its commits come along) and carries staged, unstaged and untracked files, then checks the copy against the original before it reports `moved`. The original is only read (a later change lets a clean one read removable once its record exists; see the Unreleased entry). Refuses, creating nothing, a rebase or merge in progress, unmerged paths, skip-worktree files, a changed submodule, a file both staged and modified, a nested repository and similar; a failure after the new worktree exists keeps it. `--dry-run`, `--yes`, `--json` ([contract](docs/contracts/rescue-result.schema.json)); exit 0 done, 1 could not start, 2 refused or failed, 3 approval missing. In `wt cleanup`'s list, `r` rescues the row under the cursor. Every git call `wt cleanup` and `wt remove` make now runs with `GIT_OPTIONAL_LOCKS=0`, so listing no longer refreshes a worktree's index.
- A `[launch] exit_prompt` key in `config.toml` is tolerated and ignored (the
  exit prompt it once configured is removed — nothing is offered when an agent
  exits, and cleanup is user-driven: `wt worktrees` lists what can go, `wt
  remove` removes named targets). Any value parses and survives wt's saves;
  nothing validates it and nothing consults it, and a non-empty value prints
  one note per process: `wt: note: config.toml: [launch] exit_prompt is no
  longer used and is ignored`.
- A first-time install of the `block-main-commit` hook is announced on stderr:
  `wt: installed the block-main-commit hook (--no-guard to skip)`. Every
  install path prints it — a launch inside a git repo and `wt --init` alike —
  and a hook already present is left alone and prints nothing.
- `-W <name>` uses or creates a branch and worktree for the name without a
  question of its own: a name that creates anything is announced first by its
  creation line, one shape per case: `creating branch <b> and worktree <p>` (a
  new branch), `creating worktree <p> for branch <b>` (a worktree for an
  existing branch), or `creating worktree <p> for branch <b> tracking <r>` (a
  local branch tracking a remote-tracking name) — and made
  unless the one launch question `wt: continue? [Y/n]` (asked on a terminal
  when a warning applies, default yes) is declined — a decline exits 0 with
  nothing created — and with no terminal the warnings print and the creation
  proceeds. It once asked `create it from <base>? [y/N]` first (Enter or `n`
  declined), and with no terminal refused and named `--new`. `--new` is
  accepted and ignored, kept for old scripts (it once answered yes in
  advance). Existing branches and worktrees are reused without a question. In
  a repository with no commits a created branch starts as an empty orphan
  branch with no shared history — git creates an orphan there, never a branch
  off the unborn HEAD. An invalid branch name (`a..b`, `foo.lock`) is refused
  before anything is created with git's reason, a name another branch blocks
  (`feature` vs `feature/x`, or `Feature/x` on a case-insensitive volume)
  names that branch and is refused too, and a case-only variant of an existing
  branch or remote-tracking ref is an error, not a second checkout of that
  branch.
- Sushi is a local provider: `wt start|stop|list` manage it, and `wt -A
  claude|pi -M sushi/...` launches on it. `wt model add sushi ...` adds
  `sushi` to the `supported_providers` of claude and pi in config.toml when
  they lack it. One model-less `sushi serve` runs on port 12345 with
  its context fixed at 131072 in the spawn command. A start waits for
  `GET /health`, then loads the pack with a 400 s warmup budget, and sushi
  is listed Running unless `/v1/models` flags the pack `loaded: false`.
  `wt stop sushi` signals the verified pid, never runs the bare `sushi`, and
  never kills a server wt did not start. A start checks `iogpu.wired_limit_mb`
  against the pack and prints `sudo sysctl iogpu.wired_limit_mb=59000` when it
  is too low (wt never sets it). Process specs gain a required
  `WarmupSeconds` (mtplx and rec stay 120 s), an `http-get` ready kind and an
  empty `Stop` for stop-by-pid, and the served list of a family flagged
  `LoadedOnly` (sushi) ignores `loaded: false` entries. A start finding the port busy
  with a sushi wt itself started (up, no pack loaded yet) reuses it and loads the
  pack there instead of failing with `port in use`. `config.Load` lists sushi for
  claude and pi in memory whenever the registry holds a sushi model, not only after
  `wt model add`. Register a pack with `wt model add sushi <org>/<pack> --family
  <f>`; see `docs/wt-model.md`.
- `wt profile slots add|set|rm|usage|candidates` manage
  `slot-profiles.toml`: edits keep other entries and comments byte for byte,
  copy the old file to `slot-profiles.toml.bak-<stamp>`, serialize on a lock
  beside the file and are validated
  before they replace it; `usage` shows launches per profile and `candidates`
  ranks registry models by tier score and price. Hand editing stays valid. See
  `docs/wt-agents/slot-profiles.md` ("Managing the file").
- A launch in a repository's root checkout now notices another live wt
  session there: the launch warnings name it (`held`) and the one launch
  confirmation `wt: continue? [Y/n]` lists the warnings and asks before the
  launch, in both the plain launch and the picker (no `c`/`w`/`q` menu;
  `--allow-shared-root` is gone). Launches in a linked worktree (`-W` or a
  picker row) never see this warning. With no terminal the warnings print and
  the launch proceeds. Each root session writes a claim file under
  `<git-common-dir>/wt-sessions/`, in the format
  `docs/contracts/session-claims.md` fixes so `repo-cleanup` can read it. A
  claims failure prints a note and never stops the launch.
- `wt cloud-sync` now removes OpenRouter models that OpenRouter no longer
  lists, after the same approval ollama's removals need: the prompt, or
  `--yes` with `--approve-removals <digest>` from a dry run
  (`--approve-removals` takes both flows' digests, comma-separated, and
  `--force` lifts the mass-removal refusal for either flow; exit 4 and 5 now
  name the flow). A model listed without a usable price is not removed, and
  a list of fewer than 20 models plans no removals.
- A cloud model you add with `wt model add` (any OpenRouter model, an ollama
  cloud model such as one missing from ollama.com/pricing) is marked
  `source = "manual"`: `wt cloud-sync` keeps it, and never `ollama rm`s its
  tag, until the pricing page or OpenRouter's list includes it, then prices
  it and sets it to `curated`. `wt model edit <id> --source manual|curated`
  changes the mark. **Migration:** a cloud model you added by hand before
  this change is not marked; run `wt model edit <id> --source manual` on it
  before the next `wt cloud-sync`, or decline it in the removal list.

- A local start by `wt start`, `wt smoke`, or a `wt -M` launch that skips
  wt's picker screens (`-W <name>`, `--cwd`, or outside a git repository; a
  slot profile's local model included) that would load a model beside
  models of other providers (an mtplx server, an ollama model still in memory, omlx's pool) lists
  them, each with the memory its server says it holds (`9.6 GB loaded`,
  `18.2 GB resident (omlx estimate)`, or `memory use unknown`) and its wt
  sessions, and asks `stop them first, keep them and start, or cancel?
  [s/k/N]` (#412). An mlx_lm_server pairing is listed but cannot be
  stopped, and a provider wt cannot read is a `cannot tell whether …`
  line. The new root flag `--others=keep|stop` answers without asking;
  `--replace` still covers only the model's own provider and never stops
  another's. When stdin is not a terminal (scripts, CI) and `--others` is
  not given, the start keeps them and prints one warning line, so it
  neither hangs nor stops anything. An omlx model of another provider that
  is still loading is listed but never stopped: omlx refuses to unload a
  model mid-load.
- A start from the picker screens (Enter on a start row, a slot profile's
  local model, or `wt -M <id>` that opens the picker) that would load a
  model beside other providers' models asks in a dialog (#412): under
  `Also loaded, by other providers:` one line per model with its memory
  figure and wt sessions, and a `cannot tell whether …` line per provider wt
  cannot read. The choices are `Cancel` (the default), `Start and keep them`
  and `Stop them, then start` (absent when nothing listed can be stopped,
  and while a terminal too short for the whole list hides some of the
  models it would stop: the dialog then says to enlarge the terminal);
  when the start would also replace a model of its own provider they read
  `Replace, keep the others` and `Replace and stop the others`. esc and
  ctrl+c stop nothing. `--others=keep|stop` now reaches the picker too and
  answers for the `-M` pinned model only, as `--replace` does.
- A profile may set `config_defaults`, a table of the same shape as
  `config_content` that is applied only where a value is absent (#402):
  each leaf `.claude/settings.local.json` in the worktree does not already
  have is written for the session and removed at exit, and a value the file
  already has is never written or touched. A leaf `config_content` also sets
  is `config_content`'s. Claude only (`config_defaults` is refused for any
  other agent) and automatic profiles only; `.claude/settings.json` and
  `~/.claude/settings.json` are not read.
- `wt litellm restart` restarts the LiteLLM proxy the way `wt litellm sync`
  does after a route change: one SIGTERM, a wait of up to 3 minutes for a
  request in flight to finish, launchd starts it again, then a wait of up to
  30s for it to answer, even when it was down before the restart. It exits 1 when the restart fails or the proxy does
  not answer. The LiteLLM update script now runs it after an upgrade in place of
  `launchctl kickstart -k`, which killed the proxy 5 seconds after its
  SIGTERM and cut off any request an agent was waiting on; with a wt too old
  to have the command it still falls back to the forced restart, and says so.
- A slot profile may set `default = "opusplan"` when it fills the `opus` and
  `sonnet` slots (#391). wt launches Claude Code with `--model opusplan`, so
  plan mode runs on the `opus` slot's model and everything else on the
  `sonnet` slot's, and sets `CLAUDE_CODE_DISABLE_1M_CONTEXT=1`: in plan mode
  Claude Code would otherwise assume a 1M-token window for the opus model.
  The row is priced as the `sonnet` slot's model, the picker's slot line
  starts with `opusplan`, and `wt profile show` prints a `default:` line. A
  profile that names `opusplan` without filling both slots is blocked with
  `default "opusplan" needs the opus slot filled` (or `sonnet`). A native
  `claude/opusplan` row (`wt model add claude opusplan --family claude`)
  launches the subscription with `--model opusplan`; no code change was
  needed for it.

- The model picker has a TIER column after MODEL: each model's advisory
  capability tier from modeltiers' `tiers.toml` (`MODELTIERS_OUT`, else
  `~/.config/local-ai/tiers.toml`), as its letter and rounded aligned score
  (`S44`, the digits right-aligned down the column: `Q 9`); an unrated model
  with an aligned score shows the score alone (`  9`), and `-` means no
  score at all, not in the file, or no file. The line under the table spells out the highlighted model's tier
  after its price where it fits (`tier standard · score 44 (3 sources) ·
  high confidence`), and a slot profile's line puts each rated slot model's
  letter and score (`S44`) after its name. On a narrow terminal TIER goes
  after COST and before LOC, or first when no model has a tier or a score
  (no `tiers.toml`), so a column of dashes never costs the prices.
  wt only reads the file; nothing sorts or routes on a tier.
- Slot profiles: a named, hand-written entry in
  `~/.config/agent-wt/slot-profiles.toml` assigns a registry model to each of
  Claude Code's model slots (`fable`, `opus`, `sonnet`, `haiku`), so
  background work, subagents and `/model` switches no longer send Anthropic
  ids the LiteLLM proxy rejects. A profile is a row in the claude model
  picker, after the native rows, and `-M profile/<name>` pins it. A launch
  always goes through the proxy, may mix cloud models with one local model
  (started first when idle), restarts the proxy at most once, writes no
  Claude Code settings file, and never starts unless the whole profile
  applies. `wt profile list` and `wt profile show -A claude -M profile/<name>`
  report profiles; `wt stats` gives each its own launch row. Rotation,
  `wt start` and `wt smoke` ignore slot profiles. Every single-model launch
  now also writes `last-picked.state`, the picker's marker, beside
  `rotation.state`. See `docs/wt-agents/slot-profiles.md`.
- `wt cloud-sync` gains its second flow, `ollama`, replacing
  `modelman ollama-catalog sync` (which still works): it mirrors
  <https://ollama.com/pricing> into the registry's ollama cloud entries
  (prices, off-peak included), into ollama (`ollama pull` for new cloud
  models, `ollama rm` for retired ones, both pinned to the registry's ollama
  address) and, through one route sync, into LiteLLM. Both flows run unless
  `--only openrouter` or `--only ollama` picks one, and neither stops the
  other. `--yes` never deletes on its own: a plan that removes anything
  needs `--approve-removals` with the digest a dry run printed (the same
  digest modelman prints), and a plan that removes more than half the cloud
  entries needs `--force` as well. `--html FILE` reads a saved pricing page
  instead of fetching it (cloud tags are still looked up on
  ollama.com/library); an ollama-flow flag together with `--only openrouter` is a
  usage error. Exit codes 2 to 5 say why the ollama flow changed nothing
  (inputs unreadable, page shape changed with its HTML saved, mass removal
  refused, removals not approved or the registry changed after the plan was
  printed); every other wt command still exits 1 on an error. A failed
  `ollama pull` or `ollama rm` is one error line (ollama's last line, without
  its progress output) followed by what is left and what to run next, and a
  command wt stopped at its own time limit says so. An ollama provider row
  whose `base_url` names no daemon (`/v1`, a blank, no `http://`) stops the
  flow before anything is fetched (exit 2), since ollama would otherwise
  fall back to its default daemon. A registry with no `ollama` provider row has no catalog to
  mirror: the flow prints one line and is skipped with exit 0, also when it
  was asked for by name (`--only ollama` or one of its flags), so with
  neither an ollama row nor an OpenRouter-priced model the command fetches,
  asks and writes nothing. An ollama cloud entry the plan would change or
  remove whose id is in the registry twice is refused before the plan, in a
  dry run too (exit 1). Reference: `docs/wt-cloud-sync.md`.
- `docs/wt-cloud-sync.md`, the reference for `wt cloud-sync`: the two flows,
  what a run does in order, every flag and exit code with each of its
  causes, what is skipped and when, what it reads and writes, and how to
  recover from a failed pull, a failed removal or an interrupted run. The
  `cloud-sync` skill (`.claude/skills/cloud-sync/`) is the same command as a
  procedure for an agent, including the parser repair after an exit 3; it
  replaces modelman's `ollama-catalog` skill, which moved here.
- `wt cloud-sync [--only openrouter] [--dry-run] [--yes]` refreshes the per-token
  prices of the registry's OpenRouter-priced models from OpenRouter's public
  model list, replacing `modelman refresh-prices` (which still works). It
  prints its plan as `id: old -> new` first; `--dry-run` stops there, and
  otherwise it asks once on the terminal unless `--yes` is given. Input and
  output prices take OpenRouter's value; a cache price is replaced only when
  OpenRouter reports one, and a subscription or time-windowed price is never
  touched (but for the flow's own `openrouter` rows on a model priced by
  time of day: the entry under Fixed). Every matched model is stamped, changed or not, which is what the
  stale-pricing notice reads. The LiteLLM routes are synced once when a
  price changed, and not at all when none did. With no OpenRouter-priced
  model in the registry it says so and exits 0 without fetching, asking or
  writing anything. `--only` given with an empty value is a usage error, not
  "every flow", and a model id that is in the registry twice is refused
  before the plan, in a dry run too. Nothing refreshes prices automatically.
- `wt model add mlx_lm_server <target> --draft <draft> --family F` registers a
  target+draft pairing, each side a Hugging Face repo or a local path, and
  prints the command that starts it. A side is a local path when it starts
  with `/`, `~`, `./` or `../`; a `./` or `../` path is stored as the
  absolute path it names, and a side registered as a repo that is also a
  directory in the working directory gets a `note:` saying so. Two pairings
  are the same when their sides are, not their names — `~/x` and the
  absolute path of the same directory are one side. wt cannot start a pairing: where it
  used to say `modelman start <id>`, it now names `llmbench provider isolate
  --solo mlx_lm_server <target> --draft <draft>` with the pairing's own
  target and draft. In the launcher that message is the agent picker's
  status, which is now wrapped to the terminal's width instead of cut at its
  edge, so the command is on screen. The Models tab lists a pairing
  (`STATUS -`), shows its target and draft under the table and edits its
  family, tags and prices; it does not create one, and its add form names
  the command that does while the cursor is on Provider. Whether a pairing row reads as running is still
  decided as before, and can name the wrong pairing (a known, open limit).
- `wt config` has a second tab, Models (`Tab` switches; `wt model` opens the
  editor on it): every registry model and every local model found, with
  status and running state. `d` removes the selected model from the registry
  after a prompt that shows where its weights are; `r` probes again; `/`
  filters. A change is written at once, and the LiteLLM routes are synced
  once when the editor closes. The selected row's detail names a malformed
  `fetch` or `draft` (`fetch is not a table; read as absent`). Removing an id
  that more than one registry row carries is refused with `wt model rm`'s
  message, and nothing is written.
- The Models tab adds and edits models: `n` opens a form for a new model,
  `Enter` edits the selected one or registers a `new` row under the id it
  already has. The form has the fields `wt model add` takes (the provider,
  location and subscription period are choices changed with `←`/`→`), offers
  the registry's families as suggestions (`→` at the end of the text takes
  one), and saves with `Ctrl+S` — straight to `registry.toml`, with the
  routes synced when the editor closes. An edit writes only the fields that
  changed. A refused save keeps the form open with the cursor on the field
  at fault; an edit of an id the registry holds twice, or of a row whose
  `fetch` is malformed, is refused with nothing written. On a short terminal
  the fields scroll (`↑ N more` / `↓ N more`).
- `wt model add <provider> <name> --family F`, `wt model edit <id>` and
  `wt model rm <id>...` register, change and remove models in the registry.
  Each makes one locked write and then syncs the LiteLLM routes once. `add`
  derives the id (the discovered id for a local model, `/` as `--` for a
  cloud one; `--id` overrides), seeds a missing default provider row —
  openrouter's too, which `wt model init` now also adds for a model that
  references it — and for an ollama model records what `ollama show` says it
  supports. `edit` changes only the named fields; an edit of a price also
  moves a row out of modelman's old cost layout. `rm` removes registry rows
  only and prints where the weights are. An id that more than one registry
  row carries is refused by `edit` and `rm`, with nothing written: `model
  "<id>" is in the registry twice (providers A, B); wt cannot tell which one
  you mean — fix the entry in <registry path>`. Reference: `docs/wt-model.md`.
- `wt litellm sync` warns when a registry model names a provider that has no
  `[[providers]]` row; it used to leave such a model unrouted without a word.
- `wt model list [--json]` lists every model in the registry and every local
  model the providers have that the registry does not, with live status
  (`ok`, `missing`, `unknown`, `new`, `-`) and running state (`run`, `load`,
  blank, `?`). The text table has no borders and fits the terminal; `--json`
  adds each model's size and path. A model whose `fetch` or `draft` is
  malformed in the registry is still listed, with that value read as absent,
  and is named on stderr (`<id>: fetch is not a table; wt reads it as absent
  (fix the entry in <registry path>)`) and in the model's `malformed` array in
  `--json`. Reference: `docs/wt-model.md`.
- `wt stop --all [--yes]` stops every running local model and then halts the
  omlx service. It asks once when a live wt session is using one of them,
  keeps going when one stop fails (and then exits 1), and takes no argument.
  Ctrl+C ends it where it is: a run interrupted while it stops the models does
  not go on to halt omlx.
- `WT_REGISTRY` names the model registry file. It outranks `MODELMAN_REGISTRY`,
  which keeps working as an alias; modelman and llmbench read the same name.
- `wt model init [--json]` creates the model registry when it is missing and
  adds the provider rows it lacks: ollama, omlx and mtplx when installed, used
  by a model or listed by a configured agent; mlx_lm_server when used by a
  model or listed by an agent; openrouter when used by a model or listed by an agent, with
  `auth.secret_ref = "OPENROUTER_API_KEY"` (the variable's name, never a key,
  so a missing key is an error instead of an empty `api_key` in the route);
  and a native row for each configured agent. It never changes a row that
  exists, and it names any provider an agent lists that it has no default row
  for. A `config.toml` that cannot be read is a warning, since no agent gets a
  row until it is fixed. The "model registry not found" error now names this
  command, once, where it named `modelman migrate` twice.
- `wt stats` reports launches and LiteLLM spend per model. Below the survey
  table it prints a second table for the same `--window`: MODEL, LAUNCHES,
  REQUESTS, PROMPT, COMPLETION, SPEND. Launches come from `usage.jsonl`;
  the rest is one query against the proxy's `"LiteLLM_SpendLogs"` table
  through `psql`. The database is found the way the proxy finds it, with
  nothing to export: `WT_LITELLM_DATABASE_URL` (legacy alias
  `MODELMAN_LITELLM_DATABASE_URL`), else `general_settings.database_url` in
  LiteLLM's `config.yaml`, else `DATABASE_URL` — an `os.environ/NAME` value
  and `DATABASE_URL` are read from wt's environment and then from the
  proxy's LaunchAgent plist. Without `psql`, a reachable database or a
  configured URL, the launch counts still print, the spend cells show `-`,
  one note on stderr says why (an unreachable database is named by host and
  port, and by nothing else from the connection string), and the exit code
  stays 0. The connection string reaches `psql` in its environment, never
  on its command line where `ps` would show the password to other users
  (#282). Requests the proxy logged under the other spelling of a wt id —
  `mtplx/Org/Name` for `mtplx/Org--Name` — are added to that id's row, when
  the logged id is not itself a registry or launched id. `--family` narrows
  the new table; `--agent` narrows its launch counts and leaves spend out;
  launches and spend are counted over one window ending at one instant, so a
  launch dated after it is not counted. The window starts just after
  `as_of - window` and includes `as_of`, for launches, requests and survey
  answers alike (#298): a request logged exactly at the start is left out,
  as a launch at that instant is, where it used to be counted while the
  launch was not.
  `--family` is `stats`' own flag and takes one exact family: the root
  command's `-F` shorthand, which `wt stats` used to accept and ignore, is
  now an error there. This replaces `modelman usage report`, which still works until modelman
  is removed. Not carried over: `--days N`, the Markdown output, the
  Reconciliation sections and the "Last wt launch" line.
- `wt stats --json` prints both tables as one JSON document (`window`,
  `as_of`, `survey`, `usage`) on stdout; notes stay on stderr. A usage row
  lists in `also_logged_as` the other spellings whose requests it includes.

### Changed

- A worktree directory now derives from the whole branch name, not its last
  component: `feature/x` creates `.worktrees/feature-x` (was `.worktrees/x`),
  so `feature/x` and `bug/x` can both have worktrees. Path-hostile characters
  (slash, backslash, colon, control characters) become `-`; two names that
  flatten to the same directory (`feature/x` and `feature-x`) error with
  `already in use by branch …`, and a derived name over 255 bytes is
  refused. Worktrees made earlier (`.worktrees/x` holding `feature/x`) keep
  resolving by branch, with no migration (#517).
- The model picker is ordered by tier score, and its SURVEY column is gone.
  Rows now fall in four bands: native models, slot-profile rows (now
  alphabetical by `profile/<name>` rather than in `slot-profiles.toml`
  order), local models that are running and ready, then every other model.
  Within the last two bands the TIER score orders the rows, highest first,
  with ties alphabetical by family, then id, and a model with no score
  (added since the last `modeltiers run`) placed by the best score among its
  family's scored rows, right under the scored rows it borrows from; a model
  whose family has no scored row stays last. Price and 7-day
  usage no longer order anything. The first row is still the default pick,
  so a bare Enter now launches the highest-scored model rather than the
  cheapest. `wt stats` still reports the survey answers already recorded.
- A single-model launch of Claude Code on a non-native model now maps all
  four of Claude Code's model slots to that model. Wherever wt sets
  `ANTHROPIC_BASE_URL` (a direct provider or the LiteLLM proxy), it also
  sets `ANTHROPIC_DEFAULT_FABLE_MODEL`, `ANTHROPIC_DEFAULT_OPUS_MODEL`,
  `ANTHROPIC_DEFAULT_SONNET_MODEL` and `ANTHROPIC_DEFAULT_HAIKU_MODEL` to
  the `--model` reference, and the four matching `…_MODEL_NAME` variables
  to the model's provider-side name. Before, background requests and
  built-in subagents sent an Anthropic id such as `claude-haiku-5-5`, the
  endpoint rejected it with `Invalid model name`, and Claude Code fell back
  to the session model. A value an applied automatic profile sets in `env`
  for one of the eight still wins; a value exported in the shell is now
  replaced by wt's. The native launch and slot-profile launches are
  unchanged. See `docs/wt-agents/claude-wt.md`.
- What follows a start that succeeded is one call into the engine,
  `lifecycle.SettleStart` (#349): the wait for the LiteLLM proxy restart, the
  check that the model's server is still there (#343), and, when it is not,
  the wait for the restart that removing its route starts. The sequence was
  written out twice, in the non-TUI start driver and in the model picker's
  start, and the two had drifted. What wt prints, and in what order, is
  unchanged. One thing moves: after a `wt start`, `wt smoke` or `-M` launch
  whose model was stopped during the proxy wait, the wait for the proxy to
  restart without the removed route is now part of the start, as it already
  was in the picker, instead of the wait wt makes as it exits. A first
  Ctrl+C during that wait is therefore taken by the start, as during the
  rest of it, and no longer ends wt mid-restart; a second one still does.
  The check drops the caller's
  cancellation inside the engine, so no caller has to, and the check without
  its waits (`ConfirmStarted`, `ConfirmStartedTo`) is no longer exported.
- The model picker shows the price in force now. For a model with
  `cost.time_prices` rows (ollama's off-peak row, the rows `wt cloud-sync`
  stores for a model OpenRouter prices by time of day, or rows written by
  hand), the COST column shows the prices of the
  row whose timezone and windows hold the current instant, and the model's
  own price when none does. It used to show the model's own price at every
  hour, which for an ollama cloud model is the peak price (and for a model
  OpenRouter prices by time of day would be its dearest level). Such a
  price is marked `~`, and the column heading then reads `COST (~ varies
  by time)`.
  The mark and the heading take room: at a few widths a table with a
  time-priced model in it shows one usage column fewer (1D, 7D or 30D)
  than it would without one, and at three widths, where COST is
  the last column there is room for, it shows no COST column where a table
  of single prices has one.
  The line under the launcher's table now names the highlighted model's
  price beside the LiteLLM mode, as `cost~ 0.66/0.022/1.98`, whole or not
  at all: on a terminal too narrow for both (at 40 columns, a price with
  many digits, and nearly every price when LiteLLM is off) the price takes
  the line and the mode gives way (the mode is gone since the model-server
  session entry above; the line now names the model's client sessions and
  its price, `docs/wt-cloud-sync.md`). The COST column itself is dropped on a
  narrow terminal, as before. Because the sort uses the
  current price, a time-priced model's place in the list, and so the first
  row, can differ from one hour to the next. The price is read when the
  picker opens, not while it is open. A row that breaks the registry's
  rules (an unknown timezone; a time that is not `HH:MM`; a negative
  price) is not applied, and `wt model list` now names it on stderr and in
  `--json`'s `malformed` array, as it does a malformed `fetch`. Not
  changed: LiteLLM's route, and any spend computed from it, uses the
  model's own price at every hour; `wt model list` and `wt config`'s
  Models tab show no price, and the model form edits the model's own
  price. Reference: `docs/wt-cloud-sync.md` ("The price the picker
  shows").
- A window of a `cost.time_prices` row may run past midnight. With its
  `end` before its `start` (`start = "22:00"`, `end = "06:00"`) it is one
  window, from `start` on each listed day to `end` on the next day, on the
  clock of the row's timezone; the picker applies it. The registry used to
  refuse such a row (`start must be before end`), so a model that carried
  one could not be edited or re-priced until the window was split in two.
  A window whose `start` equals its `end` is still refused (`start and end
  must differ`; a whole day is `00:00` to `24:00`). A wt built before this
  change still loads a row with a window past midnight but refuses to
  write its model (`start must be before end`), so write one only once the
  installed wt has this change. Reference: `docs/wt-cloud-sync.md` ("A row
  you write by hand").
- **Breaking:** the provider key `openrouter_priced` is no longer read, and
  the rule it overrode is simpler: a model takes its price from OpenRouter
  when its `provider_id` is `openrouter`, and never otherwise. That one rule
  decides what `wt cloud-sync`'s openrouter flow refreshes and what the
  stale-pricing notice watches. Until now a model of any cloud provider that
  is not an agent's native one counted too, and the key could put a
  provider's models in (`true`) or take them out (`false`); it dates from
  when ollama's cloud models had no published prices. A registry that still
  has the key loads as before, nothing warns about it, and wt keeps the key
  when it writes the file; it just decides nothing. So a model under a cloud
  provider other than `openrouter` (a gateway that serves OpenRouter ids,
  say) is no longer refreshed, and no longer watched by the notice, whether
  the key was `true` or was never set. It keeps the price it has. To have
  it refreshed, register the model under the `openrouter` provider; to keep
  it where it is, set its price yourself with `wt model edit <id>
  --input-price … --output-price …`. The line a run prints when no model
  could be refreshed no longer names the key: it ends `the warnings above
  say why for each model`. Reference: `docs/wt-cloud-sync.md`.
- **Breaking:** `wt cloud-sync`'s two flows are named for the provider each
  one syncs: `prices` is now `openrouter` and `catalog` is now `ollama`.
  The names changed everywhere they appear: `--only openrouter`, `--only
  ollama`, each flow's output lines (`openrouter:`, `ollama:`; the route
  sync's `routes:` lines keep their prefix), the last error line (`wt:
  cloud-sync: the ollama flow changed nothing: …`) and `--help`. There are no aliases: `--only prices` and `--only catalog` are
  unknown flows (exit 1, `--only: unknown flow "prices" (valid: openrouter,
  ollama)`), so a script that names one stops instead of running something
  else. Two lines were reworded with the rename: `ollama: ollama at
  <address>` read badly and is now `ollama: daemon at <address>`, and the
  refusal both gates print ends `Nothing was changed by the ollama flow.`
  where it said `Nothing was changed for the catalog.` What each flow does
  has not changed. Reference: `docs/wt-cloud-sync.md`.
- **Breaking:** wt no longer reads `~/.config/local-ai/modelman.toml`. Its
  `[litellm]` table was a fallback for routing state (on/off, proxy URL, API
  key); wt has kept that state in its own `~/.config/agent-wt/config.toml`
  since 2026-09-21, and copied the old table there the first time it ran
  with a `config.toml` that had none. A machine where that copy was made is
  unaffected. On a machine that has no `config.toml`, or where wt has not
  run since that date, routing now reads as off and unset
  (`wt litellm status`), agents dial providers directly, and a launch that
  needs the proxy (codex, always) stops with `litellm routing is required
  for this model but no URL is configured`. Nothing warns about it. To
  restore it, take the URL and key from the `[litellm]` table of the old
  file and run `wt litellm set --url <url> --api-key <key>`; it writes
  `config.toml` (0600), creating it if needed (the `wt litellm on` this
  entry first named is retired since the model-server session entry above —
  there is no routing switch, and the session's `[model-server]` is
  configured separately, `docs/deployment.md`).
  If wt then stops with `config error: agent "agy": unknown provider "agy"`,
  run `wt model init`: the restore created `config.toml`, and that command
  adds the provider row it needs to `registry.toml`.
  A malformed or unreadable `modelman.toml` no longer stops every wt command
  with `parse modelman.toml: …`.
- The stale-pricing notice wt prints after a launch takes its date from
  `registry.toml`: the newest `pricing_updated_at` among the models priced by
  OpenRouter. It now speaks when that is more than 7 days old, or when no
  such model was ever refreshed, and it names `wt cloud-sync`; it used to
  speak whenever `modelman.toml`'s `price_refresh_last_run` was not today,
  and name `modelman refresh-prices`. wt no longer reads that key. Either
  tool's refresh still clears the notice for a registry in which it matches
  at least one model, since both stamp the models they match; when a refresh
  matches none, `wt cloud-sync` says that the notice stays.
- omlx is handled as the multi-model pool it is (#213). `wt start` loads an
  omlx model beside the ones already loaded instead of stopping the service
  first, and asks only when the model does not fit, naming what omlx is
  expected to unload. `wt stop <model>` unloads that model and leaves the
  others up; `wt stop omlx` stops the service. Routes follow each model's
  loaded state, so two loaded omlx models are both routed. On an omlx that
  wants its API key for load and unload but not for inference, and with
  no `auth.secret_ref` in the registry, a start still loads the model through
  a keyless chat request, and a model stop fails with the two ways to proceed.
- **Removed:** `wt start --json` and `wt start --plan`. modelman, their only
  caller, is deleted. Either flag is now `unknown flag`. `wt model list --json`
  shows what is on disk and running before a `wt start <id> --replace`.

### Fixed

- The Setup tab of `wt-model setup` no longer warns "config.yaml is newer than
  the proxy; restart it" right after a restart. `ps` reports the proxy's start
  to the whole second while `config.yaml`'s mtime has sub-second precision, so
  a `wt-model litellm sync` (which writes the config and restarts the proxy
  within one second) always read as owed; both are now compared to the second.

- `wt -W origin/<default>` (and `upstream/<default>`) never creates a linked
  worktree on a local branch literally named `origin/main`: the remote form
  names the default branch itself — its tracking worktree goes at
  `.worktrees/<default>`, or the checkout already holding the branch is
  reused. Refused like the bare default branch at first, these are ordinary
  names now; `<remote>/HEAD` gets only git's "not a valid branch name" (the
  alias names no branch), and a local `feature/<default>` branch is still
  allowed (#516).
- `wt` now writes `general_settings.cancel_on_disconnect: true` into LiteLLM's
  `config.yaml` when the key is absent, so the proxy cancels the upstream call
  when a client abandons a non-streamed request. Before, LiteLLM never noticed
  the client had left: a local model (measured on oMLX) kept generating for
  nobody until the proxy restarted, and the memory it held made oMLX refuse the
  next prompt (#399). A hand-written value, `false` included, is kept. The first
  wt write to an existing config adds the key and restarts the proxy once. A
  cancelled request shows in LiteLLM's logs as a failed `499` with no cost.
  The setting is proxy-wide, so a client that disconnects from a cloud route
  now cancels that call too. LiteLLM logs it with no cost, though the provider may still bill the
  tokens already generated, so its spend logs can undercount cloud spend. When
  `general_settings` is a YAML alias or comes from a root merge key, wt leaves
  it alone and `wt litellm sync` warns that the key was not written.
- A local branch or worktree in the picker now takes its pull request tag from
  the repository it pushes to (its `pushRemote`) or tracks, and from no other
  remote (#387). A collaborator's fork you added as a remote, or upstream's
  closed PR from a same-named branch, no longer tags a branch that is
  pushed elsewhere. A branch that neither pushes nor tracks anywhere keeps
  the old rule. The `no remote is …` status line no longer appears for a fork
  whose remotes have no PRs; it shows only when a remote row's branch has a
  PR that no remote row can be tagged with. The picker also reads
  `git remote -v` once per load instead of twice.

- The worktree picker shows pull request tags when `origin` is your own fork
  (#387). `gh pr list` then lists the upstream repository, every PR you
  opened from your fork's branches is cross-repository, and the picker
  skipped those, so no row was tagged. Each PR now belongs to the
  repository and branch it was opened from, a fork's included. A remote
  branch shows the PR from its own remote's repository and branch:
  `origin/feat-x` shows the PR you opened from your fork's `feat-x`,
  `upstream/feat-y` shows upstream's own PR from `feat-y`, and
  `upstream/feat-x` shows nothing. A local branch or worktree shows a PR
  opened from a branch of its name in this repository or in one of your
  remotes' repositories (your fork, when it is a remote), never a
  stranger's fork, so a stranger's PR from their fork's `main` does not tag
  your `main`; a branch that pushes or tracks nowhere matches every
  remote's repository, and when two of those repositories both have a PR,
  the open one wins, else the higher number. A
  remote that is a local path, a `file://` URL or one wt cannot find is
  still never tagged, and a PR from a deleted fork is not shown. The
  `no remote is …` status line no longer appears when the listing's PRs
  all come from forks, or when a remote row's repository opened one of the
  listing's PRs (your fork with a PR, after the base repository's remote
  was renamed or transferred).
- A slot profile whose `config_content.modelOverrides` has a target that is
  not a string (a number, a boolean, an array or a table) is now blocked
  with `config_content.modelOverrides["<key>"] must be a model id string`
  (#418), naming the first such key and never its value: in the picker, for
  a `-M profile/<name>` pin, and in `wt profile list` and `show`. Before, it
  was only a warning and the profile launched, so Claude Code received an
  override it cannot use in its `--settings`, and on the picker path the
  warning printed only after the session. An empty-string target is still a
  string and still only warns.
- `wt profile show -A claude -M profile/<name>` now prints the
  `modelOverrides` warning that `wt profile list` and a launch print (#419):
  one `warning: <profile> (claude): config_content.modelOverrides["<key>"]
  targets "<id>", which is not one of the profile's slot models, so wt does
  not make sure it is routed` line per such target of the shown profile,
  under its slot lines, and the command still exits 0. Before, `show`
  printed the profile's settings, the override included, with no sign that
  wt does not route its target. A blocked profile still prints its reason
  alone.
- The full-screen picker's replace dialog now says how many wt sessions use
  each model it would stop (#412), as the `wt -M` and `wt start` prompt
  always has: under `Starting <id> will stop:`, each occupant on a line of
  its own as `<occupant> (in use by N wt session(s))`, wrapped rather than
  cut at the terminal's edge, for an ordinary start row and a slot
  profile's local model alike. A model nobody uses is named by its id
  alone, and the count, taken
  when the dialog opens, never includes the wt that is asking. Before, the
  dialog named the occupants only, so "Replace and start" gave no sign that
  it would cut off a session in another terminal.
- `-M profile/<name>` now says why a slot profile it names cannot be pinned
  (#412). Under `-T`/`-F` it prints
  `model "profile/<name>" is a slot profile, excluded by -T` (or `-F`, or
  `-T and -F`: the flags you set), also for a blocked profile, and for
  another agent's profile
  `model "profile/<name>" is a slot profile for agent "claude", not "codex"`
  (the profile's own agent, then the launching one).
  Both read before as `model "profile/<name>" is not in the eligible list
  for agent "<agent>"`, as if the profile did not exist. That message stays
  for an unknown name, a skipped profile, a `slot-profiles.toml` that does
  not load, or a registry that holds the reserved `profile/` prefix. The
  picker's pin returns to the agent picker with the same words.
- A session launched from the picker now ends with the agent's exit status
  (#412), as a launch without the picker always has: an agent that exits 3
  makes wt exit 3, and one a signal killed makes it exit 255. Before, wt
  exited 0 after any picker session. The post-exit steps (stop picker,
  summary line) still run first, and nothing more is printed. This covers
  slot-profile launches from the picker too. An agent that cannot be started
  at all (the binary is missing or not executable) now prints `wt: <error>`
  and exits 1 from the picker as well; before, it exited 0. So does a
  profile that cannot be applied (a wrapper naming a missing binary): it
  exits 1 from the picker, as it does without it.
- A slot profile's `config_content.modelOverrides` is checked (#412). One
  that is not a table (a string, a number, a boolean or an array) blocks the
  row with `config_content.modelOverrides must be a table`, in the picker,
  for a `-M profile/<name>` pin and in `wt profile list` and `show`; before,
  it went into Claude Code's `--settings` as it was. A target that is not a
  string blocks the row too (#418, under Fixed). A target that is not one of
  the profile's slot models (the ids a launch makes sure are routed) is a
  warning naming the profile, the key and the target, printed by a launch on
  either path, by `wt profile list` and by `wt profile show` (#419); it never
  blocks the row. The keys are not checked.
- A claude profile that pins an array in `config_content` (such as
  `permissions.allow`) no longer leaves its elements in
  `.claude/settings.local.json` when the session appended to the array
  (#401). Cleanup now takes the profile's elements out and keeps the ones the
  session added, with the original's elements first; before, any change to
  the array kept the whole array.
- The worktree picker no longer tags a remote branch with another
  repository's pull request (#388). A remote-tracking row such as
  `user/feat-x`, from a fork you push to, showed the base repository's PR
  for its own `feat-x`, because the lookup went by branch name alone. A
  remote row is now tagged only when its remote is the repository
  `gh pr list` reports; rows from other remotes stay untagged (showing their
  own repository's PRs is #387). Local branches and worktrees still match by
  branch name. The host in a remote's URL is ignored when comparing, so an
  Enterprise host with the same owner/repo matches; a remote that is a local
  path or a `file://` URL never does. The row's name is unchanged
  (`user/feat-x` still shows `feat-x`).
  When the listing has pull requests but no remote row is in the repository
  `gh` named (a renamed or transferred repository, an old `gh`), the picker
  now says so in its status line instead of dropping the remote tags
  silently. `RemoteRepos` reads every remote's URL with one `git remote -v`
  instead of one `git remote get-url` per remote.
- A claude profile's `config_content` no longer costs the session what Claude
  Code saved under the same table (#401). Cleanup restored
  `.claude/settings.local.json` per top-level key, so a profile that pins
  `permissions.defaultMode` put the whole `permissions` object back at exit
  and an "always allow" grant saved under `permissions.allow` mid-session was
  lost. wt now records each value the profile wrote by its path (with a hash
  of the value, never the value) and restores only those: a sibling the
  session wrote stays, a value the session changed or deleted after the merge
  keeps the session's state, and a table the profile created is removed once
  it is empty. A backup left by an older wt still self-heals as before.
- The claude local profile example no longer overrides your own
  `permissions.defaultMode` (#402). Its `defaultMode = "default"` moved from
  `config_content` to the new `config_defaults` table, so a mode already set
  in the worktree's `.claude/settings.local.json` (`plan`, `acceptEdits`,
  ...) is left as it is; the example still keeps a local session that sets
  none out of auto mode (#393). When every default is already present the
  file is not written at all, so its formatting, permissions and mtime
  stay as you left them. Copy the change into your own
  `profiles.toml` to get it.
- A directory written after `--cwd` is refused (#392). `--cwd` takes no
  value, so `claude-wt --cwd ~/proj -- -p "task"` used to launch in the
  current directory, pass `~/proj` to claude as its first argument (which
  claude read as the prompt), and exit 0. With `--cwd`, a first argument
  before `--` that names an existing directory now stops the launch with
  `--cwd takes no value: "<dir>" is a directory; cd into it and run --cwd
  there, or pass it to the agent after --` (for `.`, the message says to
  drop it). Any other word, and anything after `--`, is passed on as
  before, and so is a shell command's bare name found on `$PATH`
  (`shell-wt --cwd wt model list` beside a `wt/` directory).
- An ollama stop that outlasts wt's 3-minute wait is no longer a failure
  (#379). ollama accepted the stop and unloads the model when its request
  ends, so the line now ends in
  `still finishing a request; ollama unloads it when that ends` and that
  model alone does not make `wt stop` exit 1. Stopping several ollama models
  at once (`wt stop ollama`, `wt stop --all`, the stop picker's `a`) sends
  every `ollama stop` first and waits for all of them under one 3-minute
  bound, so three models finishing long requests no longer hold `--all`'s
  omlx halt or the exit flow's summary back for 9 minutes. A stop still
  waiting after 2 seconds says so on its line
  (`waiting for ollama to finish a request in flight (up to 3m0s)`), and a
  Ctrl+C names the models whose stop ollama had already accepted.
- Stopping an ollama model that is still answering a request no longer
  reports a failure. ollama accepts the stop, keeps the model in
  `ollama ps` as `Stopping...` and unloads it when the request ends (6 to 20
  seconds later, as seen after an agent session's last background request);
  wt checked once, at once, so the stop picker printed `failed` and
  `wt stop` exited 1 for a model that did stop. After an `ollama stop` that
  exits 0, wt now checks every second until the model is gone, for up to 3
  minutes, and the `Stopping <id>...` line stays open for that long. A model
  still listed after that wait is reported as still finishing a request
  (#379, above), not as a failed stop.
  A stop ollama refuses is still reported at once, and Ctrl+C during the
  wait ends wt's wait (ollama still unloads the model when its request ends). A Ctrl+C that landed in wt's first check could be printed
  as `done`; it is `cancelled` now.
- `wt --cwd` launches in the current directory whether or not it is inside a
  git repository. Outside one it stopped with `wt: not in a git repo: exit
  status 128`, although nothing a `--cwd` launch does needs a repository. It
  is now the same launch as inside one (pickers, `-M` pins and slot profiles,
  LiteLLM routes, automatic profiles, rotation and usage records, the stop
  picker and summary), minus the main guard, which is a git hook and is
  installed only inside a checkout. A bare repository and a directory inside
  `.git` launch the same way, also without the guard. Inside a repository
  nothing changes. `-W` and the worktree picker still need a repository and
  `-W` still says so; `wt smoke --cwd` never needed one and is unchanged.
- Two gaps between slot profiles and their design. A blocked profile row now
  shows its local model's state in RUNNING (`run`, `load` or `-`) whichever
  rule blocked it; a profile blocked by a missing `[litellm]` url or api key,
  by another slot's model or by a static error showed `-` while its local
  model was serving. A profile with no local model, with two, or whose local
  model has no row still shows `-`. And a Claude profile whose
  `config_content.env` is not a table is now a blocked row with the reason
  `config_content.env must be a table`, reported by `wt profile list` and
  `wt profile show`; it was drawn as a launch row and failed at the launch
  with that message. A claude profile whose `config_content` holds a value
  the `--settings` JSON cannot carry (a TOML nan or inf) is now the same
  kind of blocked row (`config_content cannot be encoded as the --settings
  JSON`); its launch failed at the slot build's encode, after the routes
  were written.
- A command named `models` or `agents` given after `--` is now run (#353).
  `shell-wt -- models` and `wt -A shell -- agents list` exited with
  ``wt models is removed; use `wt config` to view models`` (or the `agents`
  form), exit 1: the check that refuses the two removed subcommands looked
  only at the first word, wherever it stood. After `--` every word is the
  command, whatever its name. `wt models` and `wt agents` are refused as
  before, and so is either word typed before a `--` or with none
  (`wt models -- x`, `shell-wt agents`): put the `--` before the command.
- `wt start` of an mtplx model no longer fails when the registry's mtplx
  `base_url` names no port (#348). With `base_url = "http://127.0.0.1/v1"`
  wt started mtplx on its default port, 8003, waited for it there, and then
  looked for it on port 80, the url as written: every start ended in
  `<id> is not running: it started, and was stopped while wt updated the
  LiteLLM routes (mtplx no longer answers at http://127.0.0.1)`, exit 1,
  with the model serving and its route removed. The same reading was behind
  every other use of that address: `wt model list` and the pickers showed a
  serving model as not running, `wt stop` and `wt served mtplx` found
  nothing, a start did not see the model it was about to replace, the
  LiteLLM route's `api_base` and a direct launch pointed at port 80, and
  `wt litellm sync` removed the family's routes as if the server were down.
  An `http` url for the mtplx provider on this machine (`localhost`,
  `127.0.0.1`, or `0.0.0.0`) with no port now means 8003 everywhere,
  the port `wt start` serves mtplx on. **If such a url really meant port 80**
  (an mtplx you run yourself on 80, or something on 80 in front of it),
  write the port: `base_url = "http://127.0.0.1:80/v1"`. Until you do, wt
  looks on 8003, shows the model as not running and drops its route on the
  next sync. A host name that only resolves to this machine (an `/etc/hosts`
  alias) is not recognised, so that url has to name its port too.
- `wt start` of an mtplx model now refuses a `base_url` with no port that wt
  cannot serve mtplx at, and starts nothing (#348): a host that is not
  `localhost`, `127.0.0.1` or `0.0.0.0` (an `/etc/hosts` alias, another
  machine, `[::1]`, `127.0.0.2`), or an `https` url. wt runs mtplx on
  `127.0.0.1`, and used to start it on port 8003 for such a url anyway while
  everything else read the url as written: under an alias the start exited 1
  with the server left running where wt never looked, and for another host
  or `[::1]` it waited the whole load timeout on an address the server was
  not at. The message names the url; write the port in it
  (`base_url = "http://mybox:8003/v1"`) or use `http://127.0.0.1`.
- A LiteLLM route for an OpenAI-compatible server on `0.0.0.0`, `[::]`,
  `localhost.` or any `127.x` address now gets `use_chat_completions_api:
  true`, as one on `localhost`, `127.0.0.1` or `[::1]` already did. wt wrote
  the route for an mtplx `base_url` spelled that way without it, so a codex
  launch sent `/v1/responses` to a server that has only
  `/v1/chat/completions`: a 404, then 429s from the router's cooldown. A
  hand-written `openai/` row in `config.yaml` on one of those addresses
  gains the setting on wt's next route write.
  Nothing else changes: a `base_url` that names
  a port is that port; an mtplx url that is `https` or names another host,
  and every omlx, ollama and mlx_lm_server url, is read as written (no port
  meaning the scheme's own), because wt passes those servers no port. A
  registry whose mtplx `base_url` names its port, as the row `wt model init`
  writes does, is unaffected.
- A failed start is printed once (#344). `wt start`, `wt smoke` and a launch
  whose `-M` pin had to be started printed the whole message twice, as
  `Error: failed to start ...` and again as `wt: failed to start ...`, each
  with the server's multi-line log tail. The `wt:` line is the one that
  remains; exit codes are unchanged. Every other error of `wt start` and
  `wt smoke` is printed once as well, and so is a start the launch refused
  or that was cancelled.
- The log tail a failed mtplx start shows begins at the start of a line. It
  was cut at 512 bytes wherever that fell, so it could begin mid-word.
- `wt start` no longer prints `<id> is running` and exits 0 for a model that
  was stopped while it waited for the LiteLLM proxy (#343). A start reports
  success as soon as the route is written; the wait for the proxy that
  follows takes about ten seconds, and a `wt stop` from another terminal in
  that time left the first one announcing a server that was gone. After the
  wait wt now asks the provider's server once whether the model is still
  there, and a model that is gone is one error line and exit 1:
  `<id> is not running: it started, and was stopped while wt updated the
  LiteLLM routes (...)`. The route the start wrote is removed, so a stop
  that ran just before the start's route write does not leave a route to a
  dead port. Gone means: an mtplx whose port refuses the connection or that
  no longer serves the model, an omlx that refuses or no longer has it
  loaded, an ollama daemon that refuses. An ollama model that was only
  unloaded still counts as running, because ollama loads it on the next
  request. `wt smoke`, a `-M` launch that starts its model and the model
  picker's start make the same check before they use the model. In the
  picker a model that is gone is a failed start: the picker comes back with
  that line on its status, under whatever the start printed, the agent is
  not launched, and when the start printed anything those lines are printed
  again, with that line under them, when wt exits. The check is
  made behind the start screen's `updating LiteLLM routes`, which keeps
  answering keys meanwhile, and it is made for a start whose cancel came too
  late as well, which then reads `is not running` instead of `started <id>;
  launch cancelled`. Quitting wt with ctrl+c at `updating LiteLLM routes`
  no longer leaves before that check is done: wt waits for the proxy and
  the check (`wt: waiting for the LiteLLM proxy restart…`), so a model that
  was stopped meanwhile does not keep its route, and the proxy is restarted
  after the route is removed.
- `wt stop` of a serving mtplx removes the pidfile and wt's start record
  (#343). Only the stop of a server that was still loading did; the ordinary
  stop left both in `/tmp` naming a dead pid. They are removed only when the
  pidfile named the server that was stopped, verified before the stop as a
  loading server is (the user's own regular file, no symlink, the user's own
  mtplx server on that port, the recorded start time), and only once that
  process is gone. A pidfile naming any other process is left alone.
- The model picker shows what a start printed. A start from the picker ran
  with nowhere to print but stderr, which the full-screen picker hides: a
  model started while `config.yaml` could not be written launched its agent
  into `Invalid model name` with the line that explains it,
  `LiteLLM route not updated: …`, lost, as were the proxy restart's
  warnings and the `(not predicted)` on a model omlx unloaded. The picker
  now takes every line the start prints: above the agent's output after a
  start that succeeds, and on the status above the failure, and again on
  the terminal when wt exits, after one that fails or is cancelled (a start
  that printed nothing leaves its failure on the status only). The
  picker's status is wrapped to the terminal's width instead of cut at its
  edge, and one too tall for the terminal has the screen to itself until the
  next key. A row the picker just started now gets the launch-time route
  check like any other, so a route the start could not write is tried once
  more before the agent launches; when it still cannot be written the agent
  is launched as before, with the lines that say why above its output.
  After a failed or cancelled start that had already unloaded a model, the
  start screen now stays up until the proxy has restarted. Once a start
  shows `updating LiteLLM routes` it can no longer be cancelled (the model
  is loaded): esc does nothing there and ctrl+c quits wt, where an esc used
  to end in `cancelled` with the model running. Quitting during a start
  prints what it had printed. On a terminal too narrow for the start
  screen's line the stage is on a line of its own instead of cut off (#275).
- `wt cloud-sync` no longer stores, for a model OpenRouter prices by time of
  day, whichever price was in force when the sync ran (#322). Such a model
  used to flip between its rates from one sync to the next, each flip
  reported as a price update, written to LiteLLM's routes and able to
  restart the proxy. The openrouter flow now reads the model's whole
  schedule from OpenRouter's list (the entries of `pricing.overrides` that
  have `utc_start`, `utc_end` or `utc_days`) and never the price at the top
  of the entry, and it reads no clock. It stores the dearest level (the one
  with the highest output price) as the model's price, and each other
  level as a `[[models.cost.time_prices]]` row labelled `openrouter`, in
  UTC, each day's hours under that day (a level that runs past midnight is
  two windows). The plan line shows them: `<id>: <old> -> <price>
  (openrouter <in>/<cached>/<out> <windows>)`. The model picker, which
  already applied `cost.time_prices` rows, now shows and sorts by the level
  OpenRouter charges at the moment it opens, marked `~`; LiteLLM's route
  carries the model's price, the dearest level, at every hour.
  What to expect: the first sync after this change lists one update for
  each such model, and a sync run later in another window lists none. When
  only the rows are new (the stored price already was the dearest level,
  `<price> -> <price> (openrouter …)`), the update is still listed and
  counted and the routes are synced, but `config.yaml` is left byte for
  byte and the proxy is not restarted.
  The label is the sync's: on a model of the `openrouter` provider a row
  labelled `openrouter` is replaced or removed, one you wrote yourself
  included (the plan line shows it as found, with `timezone="…"` or `+keys`
  where it differs from the sync's own), and the rows are left exactly
  where they stand when they already hold the schedule. Rows under any
  other label are kept as they are. A price that depends on prompt size
  (`min_prompt_tokens`) is not a schedule: it is ignored and the model's
  listed price is stored, as before. A schedule wt cannot read with
  certainty is a `warning: Could not use OpenRouter's time-of-day pricing
  for <id>: <reason>`; the model is left as it is and not stamped, and wt
  does not fall back to the listed price. A model whose `pricing.overrides`
  is not a list, or holds an entry that is not an object, is refused the
  same way (`its overrides are not a list`, `an overrides entry is not an
  object`), where it used to be priced from the top of its entry.
  Not fixed here: only a few of OpenRouter's models are priced by time of
  day, and a model that several providers serve can still show a different
  price from one sync to the next, because OpenRouter lists the price of
  one of them and that price moves.
  That is left as it is, since wt stores what is listed, and is described
  in `docs/wt-cloud-sync.md` ("A listed price that moves between syncs").
  Reference: `docs/wt-cloud-sync.md` ("A model OpenRouter prices by time of
  day").
- `wt cloud-sync`'s mass-removal refusal (exit 4) prints the count its gate
  uses. `<n> of <m> ollama cloud entries would be removed` printed the
  number of removal lines, a re-tagged entry included, while the gate that
  decides the refusal leaves re-tagged entries out, since they come straight
  back under another tag: a plan with two entries gone and one re-tagged
  read `3 of 3`. It now reads `2 of 3 ollama cloud entries would be removed
  (re-tagged entries are not counted)`; the clause is printed only when the
  plan re-tags something, where `<n>` is smaller than the count heading the
  plan's removal list. Which plans are refused, the printed plan and the
  removal digest are unchanged (#320).
- `wt stop --all` and `wt stop mtplx` stop mtplx unless its port refuses the
  connection, also when wt cannot tell what it has loaded — a server that
  answered with an error, with nothing loaded, or not at all within the
  probe's 2 seconds. They used to print `wt: no running local models` /
  `wt: nothing running on mtplx` and exit 0 with the server still up (#308).
  A stop that leaves the port answering prints `failed` and exits 1.
- `wt stop --all` and `wt stop mtplx` stop an mtplx that is still loading
  (#308). mtplx reads its weights before it opens its port, so a load in
  progress refuses the connection and both commands reported nothing running
  and exited 0. They now read the pidfile wt writes when it starts mtplx and
  stop the process it names — `Stopping mtplx (still loading, pid N)... done`
  — after the in-use question when a live wt session is on mtplx
  (`mtplx is still loading (pid N) and is in use by ...; stop anyway?`). The
  pid alone is never enough: the process must be alive, the current user's,
  an mtplx server on the provider's port by its exact arguments, and, when
  wt recorded its start time (a new file beside the pidfile, written by
  `wt start` from now on), the process that started then. Anything else is
  left alone, with a line saying what the pidfile names; if the process
  table cannot be read the commands exit 1 with
  `cannot tell whether mtplx is still loading`. wt sends SIGTERM, waits 10
  seconds, checks the process is still the same one, and only then sends
  SIGKILL; a process that is already exiting by then (a large server takes
  a moment to free its memory) is waited for and not killed. A stop it
  cannot confirm prints `failed` and exits 1. Ctrl+C during the wait prints
  `cancelled` and says the server was already sent SIGTERM, instead of
  `mtplx was not stopped`. A port that
  refuses with no such process behind it is still "nothing running", and so
  is a pidfile that is a symlink or that another user owns.
  `wt stop <mtplx model>` during a load stops nothing and names
  `wt stop mtplx`; a pidfile naming a process wt could not verify, or one
  that is not an mtplx server, puts that line in the error in place of the
  bare "is not running". Bare `wt stop` has no picker row for a loading
  mtplx and stops none: it prints
  `wt: mtplx is still loading (pid N) — "wt stop mtplx" or "wt stop --all" stops it`
  where it used to print `wt: no running local models`. An mtplx started by
  hand has no pidfile and is still not seen while it loads.
- `wt stop omlx`, `wt stop --all` and the mtplx stop above ask the in-use
  question whenever a live wt session uses any model of the provider they are
  about to stop as a whole, counted across the provider and not from the
  models wt could see running. With omlx's probe untrusted (an omlx that
  wants its API key with no `auth.secret_ref` on the registry's omlx row and
  a partly loaded pool, or a `/health` that did not answer in time), or with
  the session on a model that was not loaded or has no registry entry, the
  service was halted under the other terminal's session with no question
  (#307). When wt could not tell what the provider has loaded the question
  says so (`..., and wt could not tell what it has loaded; stop anyway?`).
- `wt: nothing running on <provider>` and `wt: no running local models` are
  printed only when that is known. When ollama's probe gives no usable answer
  and its port does not refuse, `wt stop ollama` and `wt stop --all` exit 1
  with `cannot tell what is running on ollama` (`--all` after stopping
  everything else), and bare `wt stop` with nothing to list exits 1 naming
  the provider it could not read. `wt stop <model>` of such a provider exits 1
  the same way, instead of reporting the model not running: a model id stops
  nothing there, and the model may be loaded. Each used to report nothing
  running and exit 0. When the picker does list models, bare `wt stop` adds
  a line naming a provider it could not read (`wt: could not tell what is
  running on mtplx — "wt stop mtplx" or "wt stop --all" stops mtplx`); the
  command it names is given only for mtplx and omlx, since no command stops
  an ollama wt cannot read. None of these failures prints the usage text:
  `wt stop` now shows it only for an argument mistake, as `wt stop --all`
  already did.
- `wt stop --all` waits for the LiteLLM proxy restart one halted provider
  started before it halts the next (mtplx, then omlx), as it already did
  between the model stops and the first halt.
- `wt config`, Models tab: a refusal too long for a short terminal even with
  the screen to itself (a registry path of 160 characters or more at 40x12)
  no longer ends, unmarked, wherever the terminal does — which first dropped
  the "press a key to go back to the form" line and then the end of the
  registry's path, the file the message tells the user to fix. The key hint
  is always the last line; the message keeps its first and its last lines,
  and one line between them says how many are not shown (`… 9 lines not
  shown …`). The same holds for the table's status (a refused removal), which
  now always has the key hints under it. The tests of these two screens no
  longer pass or fail with the length of `TMPDIR` (#318).
- The check wt makes before launching an ollama model directly (not through
  LiteLLM) now runs `ollama list` against the ollama address in
  `registry.toml`, as `wt stop`, `wt model add` and `wt cloud-sync` already
  did. It used to ask whichever daemon the shell's `OLLAMA_HOST` named, so
  with that variable pointing elsewhere a model the registry's daemon has
  was reported as "not available". When the registry has no ollama provider
  row, or the row's `base_url` is not an `http://host:port` address, the
  check now says so (`ollama check failed: ...`, as the picker's status or
  the launch's error; the status names what `base_url` must be within 80
  columns) instead of asking ollama's default daemon. The check also stops
  `ollama list` after 30 seconds, the limit `wt cloud-sync` already gives the
  same command, so a daemon that takes the connection and never answers fails
  the launch instead of freezing the picker on the update goroutine.
- wt's own tests no longer run the `ollama` on PATH: `go test ./...` made
  three `ollama list` calls from `internal/tui`, and
  `TestOllamaWarnShownWhenUnavailable` failed whenever that command exited
  non-zero. The lookup and the list are a seam
  (`ollamacheck.StubListForTest`) that `internal/tui` and `cmd/wt` fail
  closed (#317).
- `wt litellm sync` on a registry with one model id on two rows (which every
  launch refuses, and sync does not) routes the id from the row of the
  provider that is serving it. It used to take the first row with the id for
  its checks and the last one for the route, so the route could name a server
  that was not serving the model. When more than one of the rows is to be
  routed — both providers serve it, or a cloud model shares the id — or a
  cloud model shares the id with a local model whose provider's probe did not
  succeed, sync leaves the id's route as it is and warns once: `model "<id>" is in the
  registry twice (providers A, B); its route is left as it is — fix the entry
  in <registry path>`. The sync after a `wt model` write does the same. Such
  an id no longer brings on the `refused the probe connection ... its local
  routes are treated as stale` warning for a stopped provider that holds one
  of its rows: the route was not that provider's to lose.
- Ctrl+C during `wt stop omlx` is reported as `cancelled`, with an error that
  says the service was not stopped. It printed `failed` and `context canceled`,
  as if the provider were broken.
- `wt config`: `/` on the Agents tab filters the list (it showed `Filter: …`
  above every agent), and `Esc` on the list no longer ends the editor without
  the unsaved-changes prompt. Only `q` and `Ctrl+C` quit.
- `wt litellm sync`, `status`, `on`, `off` and `set` name the repair that
  works when wt's configuration does not load (#291). Each ended its refusal
  with "run `wt config` to repair" whatever had failed, so a missing registry
  was given two repairs (`wt model init`, then `wt config`) and a registry
  link that leads nowhere was sent to an editor that cannot touch it. They now
  say what `wt start` and `wt stop` say: nothing more for a missing registry,
  `fix the link or move it aside` for a broken link, and `wt config` only for
  a problem in `config.toml`. Every command also stops sending a registry.toml
  that does not parse, cannot be read, or sits at a path wt cannot examine (a
  file where its directory should be) to `wt config`: the hint is `fix that
  file by hand`, which `wt model init` now adds too, for a registry it cannot
  parse or read and for a top-level key it will not write. A provider or
  model row that fails validation (an empty or repeated id, no `model_name`,
  a model whose provider has no row, no location) gets `fix the entry in
  <registry path>`, as a mistyped location already did, from `wt`, `wt
  start`, `wt stop`, `wt smoke` and the `wt config` editor; the `model_name`
  error no longer carries its own `(add model_name to this registry.toml
  entry)` beside it. The `--family` note of `wt stats` follows the same rule
  and no longer names `modelman migrate`.
- A registry path that is a symlink to a file that is not there is reported
  as a broken link, naming the link and its target, instead of `model
  registry not found` (#248). An unconfigured agent no longer launches with no
  model routing in that case, and the hint no longer says to seed a registry
  that exists behind the link. The same goes for a registry whose directory
  is the broken link (`~/.config/local-ai` linked into a checkout or a volume
  that is not there).
- The `wt` picker says which omlx models a start unloaded (#258). The line
  was printed only on stderr, which the full-screen picker hides, so a model
  another session was using could go without a word. It is now on the
  picker's status line after a failed or cancelled start, and above the
  agent's output after a successful one (and on the status line again if
  the agent then fails to launch).
- An omlx model that is still loading is no longer treated as loaded (#259).
  `wt start` on it waits for the load instead of printing `already running`,
  and the pickers show `load` in the RUNNING column and start it on Enter
  instead of launching an agent on a model that cannot answer yet. It still
  counts as occupying the pool and keeps its route. `wt stop <id>` on it
  fails as before — omlx does not unload a model mid-load — but now says
  that omlx is still loading it and that `wt stop omlx` stops the service,
  instead of `omlx still has <id> loaded`.
- The omlx scan's single-model fallback matches omlx (#263). A model
  directory that is itself a LoRA adapter, or that holds a Hugging Face cache
  entry, is no longer listed as a model omlx does not serve. wt and modelman
  are tested against one shared fixture of directory trees.
- omlx models inside an organization folder are found (#213). wt now scans
  omlx's model directory two levels deep, as omlx does, so a model at
  `<model dir>/mlx-community/<model>` is listed under the name omlx serves
  it by and can be started and stopped. The folder itself is no longer
  listed as a model, and neither is a LoRA adapter or a directory with no
  `config.json`.
- `wt start` can start a model on an omlx that has an API key (#256). The
  warmup request now carries the key the registry's omlx provider names
  (`auth.secret_ref`), as the "what is loaded" probe already did; it used to
  go keyless, be refused, and be retried for the whole ten-minute warmup
  budget. A warmup the server refuses (401/403) now fails at once, for every
  provider, with an error that says whether a key is missing or was refused.

### Added

- `wt warm <provider> <model>` loads a model into a running omlx server with
  one keyed request — the warmup step of `wt start` by itself, with nothing
  started, stopped or routed. `modelman start` asks it when omlx refuses its
  keyless warmup.

### Changed

- wt refuses to write LiteLLM routes when the registry is redirected and
  nothing names `config.yaml`. The registry path follows `MODELMAN_REGISTRY`
  and `XDG_CONFIG_HOME`; `config.yaml` follows neither, so a run that
  redirected only the registry (an ad-hoc `modelman migrate` against a
  throwaway registry) synced it onto the real `config.yaml`: every route that
  registry lacked was removed and the live proxy restarted. `wt litellm sync`
  (and `--dry-run`) and the start, stop and launch route updates now answer
  `LiteLLM routes not touched: the registry is … but config.yaml is the
  default …`. Set `WT_LITELLM_CONFIG` to the `config.yaml` that registry
  belongs to — the default path is a valid answer. **If `XDG_CONFIG_HOME` is
  part of your everyday environment, set `WT_LITELLM_CONFIG` once**, or no
  route is written.
- The post-session survey is switched off (#136). wt no longer asks "did it
  work?", speed, quality and task after a session, and prints no
  after-survey stats block. The code is kept behind `survey.Enabled`
  (`false`) so it can be brought back. `wt stats` and the picker's SURVEY
  column still show the answers already recorded, which drop out as they
  pass the 30-day window. The stop prompt is unaffected.
- The stop prompt (`wt stop` with no argument, and the one after an agent
  exits) is one line, applied on Enter (#139). Type the numbers to stop,
  separated by spaces (`1 3`), or `a` / `all` for every listed model; Enter
  on an empty line stops nothing. It used to be a checkbox list: a number
  ticked a line and a second Enter confirmed. `none` is gone (Enter does
  that), and a line with anything unreadable on it now stops nothing and
  asks again, where it used to act on the numbers it could read.
- `wt litellm sync` and `sync --dry-run` now warn about an ollama row whose
  `api_base` is an `os.environ/VAR` reference to a variable that is not set
  for the proxy (#211). LiteLLM resolves the reference before deciding
  whether to start its own `ollama serve`, and an unset variable counts as no
  `api_base` — the second-server problem of #202, which wt neither repaired
  nor reported for this spelling. "Set for the proxy" is read from the proxy
  LaunchAgent's `EnvironmentVariables`
  (`~/Library/LaunchAgents/local.litellm.proxy.plist`, or `WT_LITELLM_PLIST`),
  not from the shell wt runs in; wt's own environment is used only when
  `WT_LITELLM_RESTART_CMD` is set or the plist cannot be read, and the
  warning names which it consulted. The row is never rewritten. A bare
  `os.environ/` with no variable name is reported in its own words (#218).
- `wt config` now says where to fix a mistyped `location` (#209). The editor
  opens on an invalid config so it can be repaired, but a location error is
  in `registry.toml`, which the editor cannot edit, and its status line
  showed only the raw error. It now ends with the same `(fix the entry in
  <path to registry.toml>)` hint the other commands print. The status line
  also wraps to the terminal's width: it was drawn as one line and cut off at
  the right edge, so on an 80-column terminal the end of a long error —
  where the hint is — was never visible.
- An omlx model is "running" only when omlx has it loaded (#201). omlx's
  `/v1/models` lists every model in its model directory, loaded or not, and
  wt read that list as running: with the omlx service up, every omlx model on
  disk showed as running in the picker, launched without being started, was
  routed by `wt litellm sync` and offered by the stop picker; with two models
  on disk, sync and `wt start` kept undoing each other's routes, restarting
  the LiteLLM proxy each time; and a start into an idle server asked to
  replace a model that was not loaded. wt now asks omlx what is loaded. A
  model that is on disk but not loaded is a start row, and Enter or `-M`
  loads it as before.
  - No configuration is needed when omlx has nothing loaded or everything
    loaded: its `/health` answers that without a key. Its counts answer
    "everything" only when the list carries the whole pool — a hidden model
    is counted without being listed — so that case asks the status endpoint,
    which wants the key when one is set.
  - A 503 `/health` answer is not an outage: omlx 503s while its pinned
    models preload, and the counts ride the 503 body. With zero built there,
    wt still asks the status endpoint, because loaded_count cannot see a
    model that is mid-load — so a sync inside the preload window routes the
    models omlx is loading, instead of unrouting everything.
  - When only some models are loaded, wt needs omlx's `/v1/models/status`,
    which wants the server's API key if one is set. Give it through
    `auth.secret_ref` on the registry's omlx provider. Without it wt cannot
    tell which model is loaded: the family's running state is untrusted, so
    `wt litellm sync` leaves omlx routes as they are, with a warning that
    carries the reason and the repair, and a start asks before replacing.
  - wt still treats omlx as holding one model: a start replaces what is
    loaded and a stop stops the service.
- Follow-ups to the ollama `api_base` repair (#206):
  - `wt litellm sync` and `sync --dry-run` now warn about a row LiteLLM starts
    its own `ollama serve` for that wt does not repair. LiteLLM's test is the
    word `ollama` anywhere in the model with no `api_base` (`openai/ollama-proxy`),
    wider than the `ollama/` and `ollama_chat/` rows wt fills in; wt leaves
    such a row alone, since the ollama address would be wrong for it, and
    prints `warning: row "<name>" (model <model>) has no api_base: …` (JSON:
    in `warnings`) until the row is given one.
  - When the registry's ollama provider has no `base_url`, or there is no
    ollama provider, wt now uses `http://localhost:11434` — the address it
    already dials in that case — both for the repair and for the ollama rows
    it writes itself. It used to repair nothing and write its own ollama rows
    with no `api_base`, each of which made LiteLLM start a second server.
  - A repaired row that has no `model_name` is reported as
    `(no model_name: <model>)` instead of with an empty id (`: api_base set`,
    `{"id": ""}`).
  - A launch prints `wt: LiteLLM route for <id> updated` only when that
    model's own route was added or rewritten. It used to print it whenever
    the write changed `config.yaml`, so a launch that only filled another
    row's `api_base` or restored a `litellm_settings` key claimed a route
    change, and a model whose row could not be built got `updated` beside
    its own `not updated`. Such a launch now prints the line for what it did
    (`… <other id>: api_base set`), or `wt: LiteLLM config.yaml updated` when
    there is nothing more specific; the proxy restart is unchanged.
- A `location` that is neither `local` nor `cloud` is now rejected (#200).
  `"Local"` or `"Cloud"` used to pass as a third kind of location: the model
  was offered, `wt litellm sync` put it in neither its local nor its cloud set
  and never routed it, and the launch failed at the proxy with `Invalid model
  name`. A mistyped value is now a validation error that fails the launch:
  `wt`, `wt start`, `wt stop` and `wt smoke` stop with `config error: provider
  "<id>" has location "<value>"; expected "local" or "cloud"` (or the same
  with `model "<id>"` when a model's own value is mistyped) until
  `registry.toml` is fixed. The model is not offered, and `wt litellm sync`
  keeps its existing row until the registry is repaired; its family is frozen,
  and the run warns naming the gap, only when the family could not be probed —
  always the case for a mistyped provider entry, since the inventory probes
  only an exact `local`. Unlike a location left out, which a model may
  inherit from its provider, a value that is set but wrong never falls back.
  **One mistyped entry stops every launch**, as a missing location already
  did. The message names the registry file to edit; `wt config` cannot repair
  it.
- wt no longer resumes an agent session by itself, on any launch path
  (#198, #204). Every launch starts the agent fresh: no session lookup, no
  resume flag, and the picker's "Resume previous session?" prompt is gone.
  To continue a conversation, pass the agent's own flags after `--`, which
  wt hands over unchanged, in the picker too: `claude-wt -- --continue`
  (or `-- --resume <id>`, or `-- --continue --fork-session` to fork) and
  `opencode-wt -- --continue` (or `-- --session <id>`, or
  `-- --continue --fork`). The automatic resume appended a one-shot run
  (`-- -p "..."`) to whichever conversation was newest, including one another
  process was using (#204), and made an opencode launch fail when the resumed
  session had stored a different model (#198). The `--debug-session <agent>`
  flag is removed. Native models are no longer special-cased for resume:
  whether a resumed session's stored model overrides the chosen one is the
  agent's behaviour, and wt does not guard against it.
- `--cwd` launches the agent in the directory you typed the command in, not
  at the root of the current checkout. A relative path after `--` then means
  what you meant. `-W` and the worktree picker still start at a worktree's
  root. The agent looks for its sessions in the directory it starts in, so
  `-- --continue` finds a session started at the repo root only when you
  launch from the root.
- `wt smoke` runs each agent in its own fresh temporary git repository, removed
  when the row ends, instead of the current directory (#193). Smoke runs
  agents with permission checks off, and a model's stray tool call had written
  a junk file into a real repo. Pass `--cwd` to run in the current directory
  as before.
- `wt smoke`'s default prompt no longer contains the text the row looks for
  (#193). It gives the text in lower case and asks for it in upper case. An
  agent that prints the prompt back, as codex does, used to pass the row on
  that echo whatever the model replied; a model that cannot answer now FAILs.
- `wt litellm sync` reconciles every route, not just the local ones (#179,
  "configured is exposed"). It routes every registry cloud model whose
  provider is non-native and has a LiteLLM mapping, plus the running local
  models (an ollama model counts while it is pulled, loaded or not); rewrites
  wt rows that drifted from the registry (prices, base URL, credentials); and
  removes the rows wt owns that are no longer desired. Every row wt writes
  carries `model_info.wt_managed: true`. wt touches a row only when it carries
  that marker or is named like a managed registry id (an unmarked row of a
  desired id is adopted once); hand-written rows are never removed or
  rewritten. A rebuilt row keeps the old row's hand-added `litellm_params`
  keys other than `model`/`api_base`/`api_key`. New `--dry-run` prints the
  plan (add/adopt/rewrite/remove/errors) and the probe warnings and writes
  nothing. `wt litellm list` prints a hand-written row as
  `id<TAB>(hand-written)` and its `--json` gains `rows: [{id, managed}]`.
  A `config.yaml` whose `model_list` is not a list is refused on every
  writing path.
- On a terminal too narrow for the whole model table, the model picker (and
  the picker `wt start` and `wt smoke` use) now drops whole columns —
  survey first, then usage (30D, 7D, 1D), cost, location and family — and
  always keeps the model id, status and running columns. The list used to cut
  a row wider than itself wherever its own width fell, ending it in `…`,
  which on a long model id hid whether the model was running. The filter still matches the dropped columns' text, and
  widening the terminal brings the columns back. Only when the three kept
  columns alone do not fit is a row cut at the edge.
- Stopping an ollama model no longer removes its LiteLLM route: a pulled
  model is still served on request (#179).
- Local models are discovered, not configured (#179 Phase B). A local row in
  the model picker, `wt start`, `wt smoke` and the non-TUI launch path now
  comes only from what wt's live probes find on disk or running; a registry
  entry is an optional overlay (family, tags, cost, `model_info`) matched to
  a found model by provider family and `model_name`. A registry local model
  that is not on disk is no longer listed (a failed probe still lists it, as
  `unknown`, and a stopped `mlx_lm_server` pairing is not listed either);
  pinning one (`-M`, `wt start`, `wt smoke`) says
  `<id> is not on disk — pull or download it first`.
- A local model with no registry entry is routed through LiteLLM like any
  other (#179 Phase B), under its discovered id `<family>/<artifact>`
  (`ollama/<name:tag>`, `omlx/<dir>`, `mtplx/<org>/<name>`): by the start
  hook when wt starts it, and by `wt litellm sync` while it runs (an ollama
  model while it is pulled). The row carries the marker and $0 pricing. A
  discovered route never replaces a hand-written (unmarked) row of the same
  name. **The first sync after upgrading adds a route for every pulled
  ollama model and every running omlx/mtplx model that has no registry
  entry** — additive, listed by `wt litellm sync --dry-run`, and removed
  again when the artifact goes. A local model started outside wt has no
  route until a sync runs or wt launches it (see Fixed, #192).
- Starting a model on a single-model provider (omlx, mtplx) clears that
  provider family's routes — every wt-marked row (discovered siblings
  included) and the family's registry-model rows, marked or legacy-unmarked
  — keeping only the started model's own route; stopping one clears them
  all (#179 Phase B). Hand-written rows are still never removed.
- `wt litellm sync` freezes every route of a local provider family it cannot
  vouch for — its discovered routes as well as its registry ids — when the
  family's probe ran and was neither OK nor refused, or when the registry
  references the family without a resolvable location (#179 Phase B). A
  family the registry does not reference at all is not frozen: its leftover
  marked routes are removed.
- Stopping several models at once (the post-exit stop picker or `wt stop`)
  restarts the LiteLLM proxy once at the end instead of once per model (#142).
- The post-session stale-pricing notice is no longer printed when no model
  takes its price from OpenRouter, e.g. a catalog of only ollama cloud models
  and native agents (#151).
- Native models (the agent's own subscription model) now always sort first in
  the model picker (#172). Before, a native model with no price data sorted
  as "no data", below every priced cloud model. **This also changes which
  model is selected by default.** The pickers that have no other default
  (`wt smoke`/`wt start`'s standalone picker, and `wt`'s no-rotation
  fallback) highlight the first row, so where a native model is present a
  bare Enter now picks it — launching the agent's own subscription model
  rather than the cheapest cloud model. Use `-M` to pin a model explicitly,
  or arrow down; rotation still decides the cursor in `wt` once a launch has
  been recorded for that agent.
- The model picker is now an aligned table whose header is rendered as the list
  title:
  `FAMILY  MODEL  LOC  STATUS  RUNNING  COST  1D  7D  30D  SURVEY`
  The table keeps the two ordering groups described below, now under the
  native-first rule above: rows sort cost-ascending (output price, then input
  price; local and subscription-only models count as $0, and a model with no
  price data sorts last within that group), then by 7-day usage ascending,
  then by id; non-running local models form a second group sorted by id. The
  previous compact one-liner
  (`family  <fam-30d>  <provider/model>  <location>  <1d/7d/30d> [tags]`) and
  its family divider header rows are gone — including the per-family 30-day
  count column, so there are no inline `[tags]` either. Navigation indices are
  dense (0..n-1); up at the first row wraps to the last and down at the last
  wraps to the first.

### Breaking changes

- `-w` short flag for `--worktree` has been removed. Use `-W` or `--worktree`.
  Running `wt -w foo` now errors with: `-w is removed; use -W or --worktree`.

### Added

- `wt served <provider> [--json]` prints the model ids an `omlx`, `mtplx` or
  `mlx_lm_server` server is serving now — the probe `wt start`, `wt stop` and
  the pickers already act on. For omlx that is the models loaded or loading,
  asked with the key the registry's omlx provider names (`auth.secret_ref`)
  when the server has one. It exits 1 rather than print nothing when the
  server gives no usable answer. modelman asks it for a keyed omlx with a
  partly loaded pool, where it used to leave a stale `running` flag in place.
- `-A`/`--agent` short flag (alias for `--agent`).
- `-M`/`--model` flag to pin a model as `<provider>/<name>`. Resolved from
  live rows: a cloud or running local model launches; a non-running local
  model is started first (timestamped progress on stderr, Ctrl+C cancels, a
  second Ctrl+C exits); a model that cannot be used errors with the row's own
  reason. The pin is looked up among all rows, including models discovered on
  disk that have no registry entry.
- `--replace` flag: with `-M`, start the model even if it means stopping a
  running one. Without it, an occupied provider prompts y/N on a TTY (default
  N; Ctrl+C at the prompt aborts) and refuses when stdin is not a TTY. In the
  picker it covers only the pinned row; other start rows still show the
  replace dialog.
- `-T`/`--tags` flag to filter models by tag (comma-delimited, OR within flag).
- `-F`/`--family` flag to filter models by family (comma-delimited, OR within flag).
- `internal/config.EligibleModels(agent, tags, family)` returns the models
  usable by an agent after applying tag and family filters.
- `-A` accepts command agents (currently `shell`); commands skip the model
  picker and launch directly with no model, no yolo, no session resume.
- New `phaseAgent` picker screen after the worktree picker: lists agents
  and commands, `enter` on an agent transitions to the model picker,
  `enter` on a command launches immediately.
- Global rotation replaces the legacy per-tag rotation. State is kept in a
  single file, `~/.config/agent-wt/rotation.state`, holding one bare model
  id; the next picker entry lands on the model after the last-launched one
  within the current `-T`/`-F` eligible set. Legacy `rotation-*.state` files
  are folded in once on first launch and then removed.
- Model picker now honors `-T` and `-F` filters from the CLI: only
  models matching the agent + tag set + family set are eligible.
- When the eligible list contains exactly one model, the model picker is
  skipped and the agent launches. Reuses the picker's own launch and
  rotation-recording flow.

### Fixed

- Launching a registry cloud model through LiteLLM (or smoke-testing one)
  writes its route when `config.yaml` has no row for it. Only local models
  were repaired at launch, so a `config.yaml` that had lost its cloud rows
  answered every cloud launch with `Invalid model name` until someone ran
  `wt litellm sync`. A cloud row that is there is left as it is: keeping it
  current stays with `wt litellm sync`.
- A local ollama model no longer stays loaded after wt stops it (#202). The
  cause was a second Ollama server: LiteLLM runs `ollama serve` itself at
  proxy startup for every ollama row in `config.yaml` that has no `api_base`,
  and with Ollama already running that server shares port 11434, bound to
  `127.0.0.1` beside the first one's wildcard socket. Clients then reached
  one or the other depending on how `localhost` resolved, a model was loaded
  in both, and wt unloaded it in the one it could see and reported `done`.
  wt now gives an ollama row with no `api_base` the registry's ollama address
  whenever it writes `config.yaml` — **on hand-written rows too**, that one
  field, and only when it is empty — and reports it (`<id>: api_base set`;
  `would set api_base` in a dry run; `wt: LiteLLM route for <id>: api_base
  set` when a start, stop or launch makes the write). A row that names its
  own address, or inherits one through a YAML merge key, is left alone.
- wt prints a note when an argument after `--` is a relative path that
  resolves differently for the agent than for you. An agent starts in the
  worktree wt launches it in, so `opencode-wt -- ../../other`, typed in a
  subdirectory, reached opencode where that path named nothing and failed
  with `Failed to change directory`. The note names the directory the agent
  starts in and the absolute path to pass. The argument is not rewritten.
  There is no note for the same path in the worktree you launched
  (`shell-wt -W feat -- cat README.md` from the repo root), nor for the
  program name `shell-wt` runs.
- A provider entry whose `location` is mistyped (`"Local"`, say) no longer
  costs its models their LiteLLM routes (#195). The inventory probes only an
  exact `local`, so such a family went unprobed, and `wt litellm sync` then
  removed its marked routes with no warning. Any location that is neither
  `local` nor `cloud` is now a registry gap like a missing one: the routes are
  kept, and the warning names the value. That warning no longer needs a
  discovered model's route to be present: a family whose only routes are its
  registry models' own was kept with no warning at all.
- `wt litellm sync`'s "could not be probed" warning says which registry gap
  it found — no location, an invalid location, or models with no provider
  entry — instead of "no resolvable location" for all of them (#195).
- A stopped provider whose only routes belong to discovered models is warned
  about like any other when `wt litellm sync` removes those routes as stale;
  it used to remove them silently (#195).
- A route removal that removed nothing is no longer recorded as an outcome.
  Stopping a model on a single-model provider recorded every registry model
  of that provider as `unrouted` in the route writer's result, whether or not
  it had a route (#195). Nothing printed those entries, so no command's output
  changes.
- Launching a running local model that wt did not start no longer fails with
  `Invalid model name` (#192). wt writes the model's LiteLLM route, if it is
  missing, before handing the model to an agent — on a `-M` pin, on rotation,
  in the picker and in `wt smoke` — and `wt start <id>` on a running model now
  repairs the route instead of only reporting `already running`. It prints
  `wt: LiteLLM route for <id> updated` when it wrote one. In the picker, a
  launch that had to write the route shows an "Updating the LiteLLM route"
  progress screen while the proxy restarts instead of freezing, and that line
  and any route warning are printed on the terminal once the picker releases
  it (when the agent starts, or after wt exits). A hand-written row
  whose name is not a registry model id is never replaced (one named like a
  registry id is adopted, as `wt litellm sync` does), and nothing is written when
  the launch dials the provider directly.
- The model picker's agent/tag header and its status line are on screen
  again. The picker's view was taller than the terminal — the list took the
  window height minus two under six to eight lines of the picker's own — and
  the terminal UI drops a too-tall view's top lines, so the header and every
  status the picker set (a failed start, `cancelled`, a resume warning) were
  pushed off the top. The list is now sized to leave room for them, and
  re-sized when a status appears or clears, the list's help is expanded with
  `?`, or the terminal is resized. The agent picker's `directory:` line was
  lost the same way and is fixed the same way; the ollama availability prompt
  now follows a window resize. A terminal too short for the whole model picker
  gives up its blank margin, then the header, then the mode line and key
  hints; the agent picker gives up its `directory:` line (below 14 lines when
  a status is showing).
- `loading worktrees...` no longer stays on the picker after the worktrees
  have loaded. It was the picker's initial status and nothing cleared it; it
  went unnoticed on the agent and model pickers only because their status
  line was off the top of the screen.
- No picker screen is wider than the terminal. The model picker's table was
  sized two columns past the right edge, and a long status line widened the
  whole screen; lists are now sized to the columns their screen leaves, and
  status lines, paths and key hints end at the edge.
- The start hook writes a model's route under the id the picker showed. An
  artifact whose name resembles a registry model's (`org/name` beside `name`)
  was routed under the registry model's id (#195).
- The model picker (TUI) fetches the agent's full catalog once and filters it
  in place via `cfg.EligibleModelsIn`, sharing a single traversal with
  `EligibleModels` instead of re-scanning the catalog to build a family-count
  map. (The map and its column are gone with the compact layout.)
- A configured local model now reads `unknown` rather than `absent` when the
  probe could not determine whether its artifact is present (a failed ollama
  probe). Previously a transient daemon hiccup made every configured
  ollama model unlaunchable in the TUI even though the same model launched
  fine through `-M` and the non-TUI path. (The `absent` status itself is
  gone since #179 Phase B: a model the provider answered for and does not
  have, and a non-running `mlx_lm_server` pairing, now have no row — see
  Changed and Removed.)
- pi can launch a discovered local model (on disk, no registry entry). The
  pre-launch sync of `~/.pi/agent/models.json` only wrote registry models, so
  a discovered launch target had no entry and pi silently ran its own default
  model instead (`pi: model "…" not configured for pi, using default model`).
  The launch target is now synced like a registry model (so, as for one,
  not in direct mode while pi has no `models.json` yet): under the
  `litellm` pi provider keyed by its discovered id when routing through
  LiteLLM, or under the pi provider named after its registry provider keyed
  by the artifact name when direct (#179 Phase B). A hand-written pi provider
  block holding that artifact stays the user's: the discovered target does
  not count toward the legacy "wt wrote every model in this block" ownership
  inference, so its `baseUrl`/`apiKey` are not resynced.
- pi's sync follows the launch's resolved route, not the LiteLLM toggle
  alone. With the toggle off, a model whose provider shares no protocol with
  pi is forced through LiteLLM and looked up as `litellm/<id>`, but the sync
  only wrote direct entries, so pi silently ran its default model. The forced
  launch target now gets its `litellm` entry and the gateway endpoint
  (creating `models.json` if needed), and that provider's own `secret_ref`
  can no longer fail the launch — LiteLLM holds the key.
- opencode's skip-permissions flag is `--auto`, passed as `--auto=true`. wt
  still passed `--dangerously-skip-permissions`, which opencode 1.18 does not
  have, so `wt --yolo -A opencode` and every opencode row of `wt smoke`
  (which forces yolo) ended in opencode's usage text and exit 1. The value is
  attached because a bare `--auto` in front of a subcommand swallows it
  (`opencode --auto run …` starts the TUI in a directory named `run`); with
  `=true` the flag leads every argv form — the interactive launch
  (`opencode --auto=true`), smoke's one-shot (`opencode --auto=true run
  <prompt>`) and a passthrough subcommand (`wt --yolo -A opencode -- run
  <prompt>`). Note `--auto` approves permissions that are "not explicitly denied":
  unlike an unconditional skip, a permission the opencode config denies
  stays denied.
- `wt smoke` no longer reports PASS for an agent that fell back to a
  different model. A row whose driver could not select the model under test
  is FAIL (`<agent> fell back to its default model instead of <id>: …`) and
  the agent is not run — the default model echoes the sentinel just as well,
  which is how the pi bug above passed smoke. A real launch still warns and
  continues.

### Removed

- `wt litellm expose` and `wt litellm unexpose` (#179), with their
  `--dry-run`/`--skip-ready-gate` flags. They remain as hidden stubs that exit
  1 and point to `wt litellm sync`, so a script calling them fails instead of
  silently doing nothing.
- The model picker's EXPOSED column (#179). Every configured native, cloud and
  local model is in the catalog (local: see the Phase B entry above — a row
  needs the model on disk or running); whether a model is routed is
  `wt litellm list`.
- Reading modelman's per-model state from `modelman.toml` (#179): first the
  `exposed` / legacy `litellm_exposed` keys, then (Phase B) `ready` and
  legacy `downloaded` too. wt now reads no `[model_state]` key at all — what
  is on disk and what is running come from its live probes.
- The ready gate (#179 Phase B): a local model is routed because a probe
  found it running (or pulled, for ollama), never because modelman flagged
  it downloaded.
- The "not in LiteLLM" refusal for discovered models (#179 Phase B): an
  unregistered local model is selectable with LiteLLM routing on, in the
  picker, with `-M` and in `wt smoke`. The refusal remains for a cloud model
  whose provider has no LiteLLM mapping.
- The `absent` picker status and the unselectable "not on disk" row (#179
  Phase B): a registry local model that is not on disk has no row.
- The `d` keybinding in the model picker has been removed. Tag groups
  are now selected via the `-T` flag instead of an in-picker toggle.

### Changed

- Worktree picker now always shows at least the default branch plus the
  `+ New worktree…` sentinel, even from inside a worktree. Rows are
  ordered: sentinel → local branches and worktrees alphabetical →
  remote-only branches alphabetical with a separator.
- Picker is skipped when `-W`/`--worktree`, `--cwd`, or non-git-repo
  conditions hold.

### Notes

- All PRs 1-4 of the wt flow cleanup plan are bundled in this release;
  the unified design document is not part of this repository.
- `CLAUDE.md` and `docs/wt-agents/{README.md,shell-wt.md}` were re-synced
  to the new flag surface and three-input mental model (directory /
  agent-or-command / model). The legacy `-w` short flag references were
  removed; `-W`/`-A`/`-M`/`-T`/`-F` are now documented everywhere they
  apply. The Rotation (Go) section reflects the global rotation introduced
  in PR 3.
