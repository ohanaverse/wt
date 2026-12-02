# `wt-model restart`

Restart the model server of this machine so it re-reads what is on disk: its
token file, `config.toml` (the `[gateway]` table among it) and its LaunchAgent
plist. It restarts the `local.wt-model.serve` LaunchAgent only, so it needs
macOS and a managed or hand-written plist at
`~/Library/LaunchAgents/local.wt-model.serve.plist` (`wt-model setup` writes
the managed one; [wt-model-server.md](wt-model-server.md)). It is a host
command: a session machine has no server of its own to restart.
`WT_MODEL_LABEL` names a scratch label in its place (`local.wt-model.*`, with
its own plist `<label>.plist`); a redirected `HOME` or `XDG_CONFIG_HOME` alone
still restarts the real agent, and the plan warns when it would
([A scratch LaunchAgent label](wt-model-server.md#a-scratch-launchagent-label-wt_model_label)).

```bash
wt-model restart --dry-run   # print the plan, change nothing
wt-model restart             # print the plan, ask, restart, wait for the new server
wt-model restart --yes       # no question (a script, or a terminal-less run)
```

The plan is printed on stdout, and its advice with it: each warning or note
is a line under `left alone and notes:` (a warning starts `warning: `), printed
once and not repeated on stderr (with stdout redirected to a file, and a question to ask on the terminal, its warnings are also said on stderr before the question). Progress, and the warnings and notes of the
restart itself, go to stderr as `wt-model: note:` and `wt-model: warning:`
lines. On success one line on stdout
says `wt-model: restarted: pid N, listening ADDR`. No token value appears in
any output: the command reads the token file into the expected bearer for the
ping and never formats it.

## The three paths

| Path | When | What it does |
|---|---|---|
| kickstart | The agent is loaded and the loaded job already runs the plist's arguments (the default) | One `launchctl kickstart -k`: the job is restarted in place and never unloaded. The new process re-reads the token file and `config.toml`. |
| reload | `--reload`, or the loaded job's arguments differ from the plist's (an edited `--listen` or `--token-file` included) | `launchctl bootout`, a wait of up to 60 seconds for the old server to shut down and launchd to drop the label, then `launchctl bootstrap` of the plist, retried for up to 45 seconds. The server is unloaded between the two. |
| bootstrap | The agent is not loaded (a managed plist only) | `launchctl bootstrap` alone: a restart of a server that is not running is a start. |

A plist wt did not write (no `managed by wt` marker) is **kicked, never
reloaded or bootstrapped**: wt does not boot out and bootstrap a file it does
not write, so only the running job restarts (on the arguments launchd holds
for it, and the token file those arguments name is the one checked) and a note
says the plist is not re-read. Such a plist is refused (exit 1) when it is not
loaded (load it yourself, or run `wt-model setup`), when it does not give
`--listen ADDR` and `--token-file PATH` as separate arguments, and with
`--reload`.

The runtime record of the running server decides whether it is the agent's:
a record whose pid is the loaded job's is the agent's own server, so a plist
edited since the job started is reloaded, not refused. A live record of
another process (a `wt-model serve` started by hand) is compared with the
plist by the address serve binds (`localhost` is `127.0.0.1`, `0.0.0.0` and
`:PORT` are `[::]`; a wildcard and a loopback address are different servers)
and the token file, and a difference is refused.

After confirmation, the apply re-reads the service under the setup lock without
asking for client sessions again. A fresh refusal or a changed token file,
plist, listen address or restart kind stops it before any launchd change (exit
1, nothing changed). An explicit `--reload` stays requested; a reload inferred
from the old argument mismatch is rechecked, not forced when the fresh plan
would kickstart. Otherwise the wait's baseline is the runtime record read under
that lock: a server another restart completed while the question was open is not
accepted as this restart's new process.

Every path ends by waiting, up to 120 seconds, until a new server (another pid
or a later start than that baseline) is alive and answers the token file's
current content.

## Flags

| Flag | Meaning |
|---|---|
| `--dry-run` | Print the plan and change nothing; exit 0. |
| `--yes` | Answer the question. Without it the command asks on a terminal; with no terminal and no `--yes` it refuses (exit 3) and nothing changed. |
| `--reload` | Take the reload path (bootout, bootstrap) instead of a kickstart. Run it from a plain terminal. Refused for a hand-written plist, loaded or not. |

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Restarted and the new server answers, or `--dry-run`. |
| 1 | Could not start, nothing changed: not macOS, no LaunchAgent plist, an unreadable plist, the running server is not the agent's (another listen address or token file), a bad token file or `[gateway]` TLS pair, a hand-written plist wt cannot restart, a refused bootout, a bad flag. |
| 2 | The restart was issued but the new server did not answer in time, or a reload step after an accepted bootout failed. The error and a recovery line say what to run. |
| 3 | Approval missing (`approval missing: pass --yes`) or the question declined. Nothing changed. |

## Client sessions

The question names how many client sessions use the server, read from the
running server's runtime record; requests in flight are cut by the restart. A
session that cannot be counted (the server refuses the token, or does not
answer) reads as "possibly in use". Run from inside a session that reaches its
model through this server, the command warns that the session's own requests
fail until the server answers again, and says to run it from a plain terminal.
A reload is the longer gap: the server is unloaded for a moment, so a reload
belongs in a terminal that does not depend on it.

## `restart-last.txt`

A reload records where it is in `<wt-model home>/restart-last.txt`
(`~/.config/wt-model/restart-last.txt` by default, mode 0600): the state
(`bootout starting`, `bootstrapped, waiting for the new server`, `done, the new
server answers`, or the failure), the plist and listen address, and the
by-hand recovery command when one applies. It is the text to read when a
reload was interrupted. It never holds the token. During the bootout-to-
bootstrap window the command ignores Ctrl+C (and runs each `launchctl` in its
own process group, so the terminal's Ctrl+C does not reach it either), so an
interrupt cannot strand the server unloaded; the recovery line is printed
before the interrupt is honoured, and a Ctrl+C in that window does not cut
short the wait for the new server that follows.

## Failure and recovery

- **No plist, or the platform is not macOS.** Exit 1. When a server is running
  the error prints the command that starts the same server by hand:
  `wt-model serve --listen ADDR --token-file PATH`. Otherwise it points at
  `wt-model setup`.
- **The running server is not the agent's.** Exit 1: a server started by hand
  on another address or token file is not restarted. Stop it, or run
  `wt-model setup` so the plist matches it.
- **A bad token file or `[gateway]` TLS pair.** Exit 1 before anything
  changes: serve would refuse to start on it (a loose or mismatched key, a
  token file that is missing, empty or not 0600), and launchd's KeepAlive
  would loop on it with the old server already gone.
- **The new server did not answer within 120 seconds.** Exit 2. The error says
  why (the old process is still shutting down, the new one exited at once, it
  answers but refuses the token in the file, or its TLS certificate is not
  trusted; when no new server ever started, the last line of
  `~/.wt-model.err.log`, if the log changed during the restart) and prints the
  command to run by hand:
  `launchctl kickstart -k gui/<uid>/local.wt-model.serve`, or, after a reload
  or a start, `launchctl bootstrap gui/<uid> PLIST`. The two texts that wait
  (the old process still shutting down, no new server started) also point at
  `wt-model token status`, which says whether the running server holds the
  token file's token.
- **A bootout that was refused.** Exit 1, nothing changed: launchctl refused
  it and the job still runs (or, after an answer that launchd may still act
  on, such as `Operation now in progress`, the same process still runs 60
  seconds later). The error prints the check
  `launchctl print gui/<uid>/local.wt-model.serve` and the by-hand bootstrap
  for the case where the job is gone after all.
- **A bootout launchd took whose old server never exits.** Exit 2: launchd
  still runs the same process 60 seconds after the bootout, so no bootstrap is
  tried; the error prints the same check and by-hand bootstrap.
- **The server refuses the token before the restart.** A note says it started
  before the token file changed; the restart makes it read the new one.

Design: [the token lifecycle design](../../docs/superpowers/specs/2026-11-30-wt-model-token-lifecycle-design.md).
