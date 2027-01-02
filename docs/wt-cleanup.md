# `wt worktrees`, `wt remove`, `wt rescue` and `wt restore-root`

`wt worktrees` (`wt worktree` is an alias that does the same) lists the
repository's worktrees, local branches and remote branches. On a terminal the
list is one table with no headings: the root first, then the local worktrees
and branches together, by name, then the remote branches. Each row ends in a
short verdict word — `safe`, `check`, `work` or `locked`, the manage list's
own words for proven, less sure, unique work and in use — and carries only the
badges that warn (`dirty`, `unpushed`, `upstream gone` on a row that is not
proven, and the root's drift badge); `i` opens a detail screen with everything
known about the highlighted row, every key that acts on it, and nothing else
(see [The detail screen](#the-detail-screen)). `--plain` and `--json` carry the
full verdict and its evidence per row, `--plain` grouped by verdict (see
[Groups](#groups)). On a terminal the list removes the
worktrees and local branches you tick, after a confirmation (its `origin`
rows read less sure, because the list has not fetched). `wt remove` does the same for
targets named on the command line. Both use one removal engine, which also
deletes a **proven `origin` branch** when you give it the approval no other
flag implies (`--remote`): see
[Deleting an origin branch](#deleting-an-origin-branch).

```bash
wt worktrees                # interactive tick list on a terminal; enter removes the ticked rows
wt worktrees --plain        # text list, also used when output is a pipe (removes nothing)
wt worktrees --json         # one JSON document (printed on failure too; removes nothing)
wt worktrees --no-fetch     # skip `git fetch --prune <remote>` for every remote
wt worktrees --min-age 30m  # raise the fresh-branch threshold (default 10m)
wt worktree ...               # the same command under its alias

wt remove <worktree-path-or-branch>... --dry-run   # what would happen; changes nothing
wt remove ../repo-wt/topic                         # asks y/N on a terminal
wt remove topic old-spike --yes --accept-loss -D   # non-interactive, with explicit approvals
wt remove origin/merged-topic --remote --yes       # delete a proven branch on origin
```

## What is listed

Every worktree, including the primary checkout (the root) and the one you are
in, every local branch, and the remote branches, are rows. The default branch
is listed too: as its own row when no worktree holds it, and `origin/<default>`
folds into it like any other pair. A remote ref folds into a local row only
when it is that branch's own upstream, or `origin/<name>` when the branch has
no upstream: in the terminal list it is the row's `upstream` (`ref`, `gone`,
and its own status and evidence) and not a row of its own, so
`upstream/foo` beside a local `foo` that tracks `origin/foo` stays its own row.
`--plain` and `--json` still list a folded ref as its own row as well (the
JSON row also carries the `upstream` field), but they list only `origin`'s
branches and those of remotes a local branch tracks; the terminal list shows
every remote's. On a terminal the list does not fetch when it opens (`--fetch` fetches every remote first and the list's `F` fetches while
it is open; `--json`/`--plain` fetch first unless
`--no-fetch`). Stale session claims are dropped by every run that fetches first
(`sessionclaim.Prune` through one gate): `--json`, `--plain` and a pipe unless
`--no-fetch`, a terminal run's `--fetch`, and the list's `F`. `--no-fetch`
drops nothing, and neither does opening the list.
A row's line carries only what warns, so a row read as safe stays quiet: the
`dirty`, `unpushed` and `upstream gone` badges (on a row that is not proven)
and the root's drift badge below. The PR reads in the `PR#` column: `#N <state>`
(`#555 merged`), `?` while a PR lookup is unknown, blank when there is no PR.
Everything else about a row — that it is the root or the one you are in, the
session holding it, its age, its local-only commits, its uncommitted and
ignored files — is on its detail screen (`i`), which also says why a row
cannot be removed. When the
root sits off the default `origin/HEAD` names (or on a detached HEAD) its row carries a
`root_drift` reason and, in the manage list, a drift badge (the launch picker's header
names the drift instead, once: `root is on <b>, not <d>`, or `root is detached`); the drift
label floors nothing on its own — it says where the root is, and `wt
restore-root` is the way back. No `origin/HEAD` default, no drift is invented. A bare
repository's own entry is listed as the root with a `bare` tag: it is never
removable, and in the launch picker enter on it only says that a bare
repository has no working tree to launch in.

On a terminal each row is one table line (the `rowtable.go` renderer over
`tuilayout.Columns`): a session digit (the running wt sessions holding that
worktree; the browsing session never counts itself), the cursor and, in the
tick list, the checkbox, then `WORKTREE BRANCH PR# DIFF IGN STATUS VERDICT`
with the row's badges after the verdict, one line per row and no headings:
the root first, then the local worktrees and branches together, by name, then
the remote branches. `PR#` holds the PR and its state (`#383 merged`; `?` when
the lookup could not answer; blank when there is no PR; `-` while the row is
pending). `VERDICT` is `safe` (proven), `check` (less sure), `work` (work that
exists nowhere else) or `locked` (nothing can be done with it, and the detail
screen says why), `-` while the row is still being read. `DIFF` is the uncommitted change
counted diffstat-style (`+99/-55`; `-` when it could not be read, is over
the caps or includes a binary, unreadable or non-regular file), `IGN` the ignored entries, `STATUS` one of `clean`, `dirty`,
`in main`, `conflicted`, `-`. A narrow terminal takes the table down a ladder, each step only when the one before does not fit: `IGN`, `STATUS`, `DIFF` and `VERDICT` drop, in that order; then the PR cell loses its state word and shows it as one character in front of the number (`✓383` merged, `●383` open, `✗383` closed, not `#383 merged`); then `WORKTREE` and `BRANCH` merge into one `NAME` column showing the worktree (the branch for a row with none); then `NAME` is cut with a trailing `…`, never the PR number. The detail block under the list names, for the highlighted row, whatever the table does not draw: `+N/-N · N ignored` (or `N ignored` alone), `status …`, `verdict …`, `PR #3 open` (or `PR lookup unknown`) and, once merged, `branch …` (plus `name …` when `NAME` is cut, since the rule line above the detail is cut at the same width).
The list paints from the cheap git calls alone (`cleanup.GatherFacts`) and
fills gates, ladder and PRs behind the first paint (`cleanup.FillDetails`,
then the `gh` lookups); while that runs the removal keys (`enter`, `x`, `d`,
`o`, `r`, `R`) are absent and come back with the fill — launching, the
filter, `n`, `i`, `F` and `q` work throughout (`i` reads, so a half-read row
opens its screen, which lists no removal until the fill lands), and nothing
is ever removed from a half-read repository. The key footer sits on the terminal's last line, and a
single step past either end of the row list wraps onto the other (paging
stops at the ends).

A **hard stop** is a state no flag overrides (the primary checkout, the
directory you are in, a locked or nested worktree, a rebase or merge in
progress, a registered model artifact, or an open PR on an `origin` branch
or one that targets it); the row's `hard_stop` JSON field names it. A detached root's row also carries the optional boolean `head_held` (true when a local or remote-tracking branch holds its HEAD, false when none does; absent on every other row and when it was not read). The `current` stop (the directory you are standing in) is never overridden and wt never removes the directory it runs in; its refusal reads `hard blocker: current (<path>); you are standing in it; run `wt remove <path>` from the repository root (<root>) or any directory outside it`, and the `wt-repo-cleanup` skill reports such a proven row as deferred and, only if you say yes, removes it last from the repository root. A worktree whose directory is gone is refused too, but the JSON names it by reason `gates_unavailable`, not `hard_stop`. In the terminal list the hard stops, any `in_use` row, a worktree whose directory is gone and any remote row that is not a proven `origin` branch **lock** the row (`[-]`: it cannot be ticked, and `enter`, `x` and `d` refuse it with the reason; `o` is the exception — it deletes the row's `origin` ref, so it judges the lock of that ref, not of the local row it sits on; `r` and `R` never consult the lock — they copy or move work instead of removing). A local
branch or worktree with an open PR is not a hard stop: it reads unique work and
needs `--accept-loss` and `-D`. A **floor** is a verdict ceiling the user can accept: a held
session claim (`held`), the default branch (`default_branch`), an unknown
pull request (`pr_unknown`), a root that has drifted off the default and a repository with no default branch to
compare against (`no_default_branch`) leave the row `less_sure` at best, so `wt remove`
needs `--accept-loss` for it (in the list a floor never locks a worktree or local branch: you may tick it, and the confirmation asks for the typed `delete`), and, for a branch that is not proven merged,
`-D` as well (the engine asks for `-D` for any unproven branch). A row
proven by any rung — including `changes-in-base`, how a squash merge reads
even after the base later edited the same file — needs no typed phrase:
`wt remove --yes`, or `y` when every item is proven, removes it directly.

On a Gitea or Forgejo origin the lookup reads the server's REST API instead of
`gh`. It authenticates with the git credential helper (https only), or with
`WT_GITEA_TOKEN`, which is sent only to the server `WT_GITEA_URL` names: set
both to use a token. `WT_GITEA_URL` also covers a server not at the remote host
on https. It applies to an origin on the same host name, or to any origin with
`WT_FORGE=gitea`. A host counts as not Gitea only when it clearly says so (for
example a 404 for `/api/v1/version`). One that does not answer, errors or asks
for a sign-in reads as an unknown lookup, and so does an ssh alias or a git
host with no web server: `WT_FORGE=none` turns the lookups off for those.
`WT_FORGE=gitea` skips the detection; `github` only stops the Gitea probe (the
`gh` lookup still needs a github.com origin).
The rest of this page reads the same for both.

An unknown PR lookup (`gh` missing, signed out or offline, or the lookup
failed) floors a row below proven, with `?` in its `PR#` column, because a
merged PR is
part of the proof. The exception is a repository whose `origin` is not on
GitHub or Gitea: the lookup does not apply there (an origin wt does not recognise as
github.com or a Gitea server, such as an ssh host alias, an `insteadOf` short form or GitHub
Enterprise, counts as having no pull requests), so it floors nothing and shows no
tag or `needs PR lookup` wording on any row. An `origin` branch there is still never
proven by a PR: its row reads `not_checked` (no pull request is checked) and
stays less sure or worse.

## Groups

| Group | Meaning |
|---|---|
| Proven merged | A rung of the evidence ladder holds: same commit, ancestor of the base, trees match, no added changes, `merge-tree` adds nothing, or the change-set reverse-applies onto the base's tree (evidence `changes-in-base`: a squash merge whose file the base later edited — content, not hashes, so a later revert on the base does not prove); or a clean worktree whose own commits a `wt rescue` record keeps (evidence `rescued`, see [The record](#wt-rescue-keep-work-before-it-is-lost)). |
| Looks merged (less sure) | Only a weak signal (`git cherry`, patch-id), no proof, or a fact wt could not read; also a rescued original whose uncommitted changes still equal its record. |
| Has work that exists nowhere else | Commits not in the base and not on any remote-tracking ref (unless a rescue record keeps them and the worktree is clean), uncommitted or untracked changes (unless a rescue record holds them exactly: then less sure), or an open PR on a local branch or worktree. |
| In use / locked | A primary, current, locked, nested or mid-operation worktree, a registered model artifact (`protected_artifact`) or an `origin` branch with an open PR, or one an open PR targets: hard stops no flag overrides (the row's `hard_stop`). A held session claim (`held`), the default branch (`default_branch`) and an unknown PR (`pr_unknown`) are floors, not hard stops: the row reads less sure and `wt remove` needs `--accept-loss` for it. |

`origin` branches are rows in these same groups, judged the same way (a proven
one is the only kind that can be removed).

Weak signals are never proofs. Any fact wt cannot establish makes the row
less sure, never proven.

Apart from the fetch, which updates and prunes every remote's remote-tracking
refs (`--no-fetch` skips it), listing writes no ref, index or working file.
It reads the `wt rescue` records under `refs/wt/rescued/` (one `for-each-ref`)
and lists them in a section of their own (see [Rescue records](#rescue-records)).
The per-remote fetch (`--json`, `--plain` and a pipe) takes `origin` first
and on its own (it alone drives classification, 120s), then every other
remote concurrently with a shorter limit (30s); the header and
`fetch.remotes` in the JSON report each remote's result, also when the
repository has no `origin` (`fetch.skipped`). It never prompts: git's
terminal and credential-manager prompts are off, and ssh runs with
`-o BatchMode=yes` unless you set `GIT_SSH_COMMAND` or `core.sshCommand`
yourself, in which case your ssh command is used as it is and any question it
asks is yours. The terminal list's explicit fetches (`--fetch`, the list's
`F`) are the same per-remote fetch, run at the repository's root: the header
names each remote's result, and a repository with no remote reads
`fetch: skipped (no remotes)`.
The merge-adds-nothing proof
(`git merge-tree --write-tree`) may leave unreachable tree objects in the
object store, which `git gc` collects. The `changes-in-base` proof creates
nothing: it validates the change-set against a throwaway index
(`git apply --check`) and never writes a ref, index or object of the
repository.

## `wt worktrees` flags

| Flag | Effect |
|---|---|
| `--json` | Machine-readable report: [cleanup-list.schema.json](contracts/cleanup-list.schema.json), sample [cleanup-list.sample.json](contracts/cleanup-list.sample.json). Its `notes` array holds the caveats the text header prints (a lowered `--min-age`, artifact protection off, no registry, unreadable rescue records: rescued originals then read as unique work); read it before acting on `rows`. |
| `--no-fetch` | Skip the fetch (every remote, never prompting). A repository with no remote skips it anyway; the header says how it went, remote by remote. With the fetch skipped or failed no `origin` row can be proven. |
| `--min-age <duration>` | A branch younger than this that sits at or behind the base is never proven merged (a brand-new branch looks merged). At least `1m` (less is a usage error, exit 1); a value below the default `10m` is named in the header. |
| `--plain` | Text output on a terminal. |

## `wt worktrees` exit codes

0: a list was produced. 1: the repository could not be classified (not a
repository, no default branch), or a usage error (an unknown flag, an
argument), which prints no JSON document even under `--json`. A failed fetch, a missing `gh` and a row wt
could not judge are shown in the output, never an exit status. So is a
registry wt could not read, or a `local_path` in it that is malformed or
relative (write every `local_path` as an absolute path; `~/` is fine): the
list still shows, the header says artifact protection is OFF, registered
model artifacts are not marked in use, and removal is off (`enter`, `x`, `d`
and `o` in the list each say why; `wt remove` exits 1). `r`, `R` and `F` are
not removals and answer anyway: the rescue copies, `F` only fetches and
re-reads, and `R` runs `wt restore-root`, whose command never reads the
registry (it carries the root's work into a new worktree before any reset).
No registry at the default path means
nothing is registered: the header says `registry: none at <path>`; a missing
registry anywhere else (`WT_REGISTRY`, a relocated `XDG_CONFIG_HOME`, no home
directory) counts as could not be read. A `local_path` that is an ancestor of
the repository (`~`, or `/`) blocks every worktree under it as
`protected_artifact`, and the row's detail names that path.

## The detail screen

One row, in full: what it is and what it holds, then only the actions that
apply to it. `i` opens it to read; `x`, `d`, `o`, `r` and `R` open it too,
unarmed, so the first press of a row key never removes or hands off anything —
the second, on the screen, is the action the screen lists.

```
── wt-tweaks ─────────────────────────────────────────────────────────────
 worktree  wt-tweaks
 branch    wt-tweaks
 path      /Users/user_name/github/ohanaverse/wt/.worktrees/wt-tweaks
 PR        #590 open
 age       12 days
 Verdict   work — 2 commits and 3 files exist only here

 Local-only commits (2)
   a1b2c3d4  wip: retry the fill
   b7cc0341  feat(wt): flat list order
 Uncommitted files (1)
   M  internal/tui/cleanup_list.go
 Ignored files (1)
   .venv

 Actions
   x  remove — deletes the worktree directory; keeps the branch unless it is
      proven merged; lists what is lost; unproven rows need the typed word
      delete.
   d  remove + branch — as x, and also deletes the unmerged branch (the box
      starts on, tab toggles it); on a branch-only row it equals x.
   r  rescue — copies uncommitted and unpushed work into a new rescued/<name>
      branch and worktree; the original is untouched.
   esc  back to the list — returns to the list, with the cursor still on this
      row.
```

The block reads: `worktree`/`branch`/`path`/`remote` and `tip`, the `PR` and
its state, the row's `age`, its running `sessions` and the session `holder`
when one holds it, then the **Verdict** line — the same word the list shows,
followed by why: the reason a row cannot be removed (the root cannot be
removed; you are here; contains the directory you are in; ...), or the
facts that lowered it. Then the local-only commits, the uncommitted files
(with their status letters) and the ignored files, twenty of each with
`… and N more` after that (`cleanup.DetailListCap`), and what the removal
preview says would be lost, the processes running in it, and its warnings
and notes.

The listings are read-only (`cleanup.ReadRowDetail`: `git log`, `status
--porcelain=v2`, `ls-files --others --ignored`, in the directory the list was
built in). They run off the update loop, so the screen paints its first lines
while they load; a repository they cannot read says so in one line rather
than failing. When a fill or a refresh replaces the report the screen stays on
its row, re-read from the new report, and when the row is no longer there the
screen closes and the status line says it is gone.

The screen lists an action only when its key would act: `x` and `d` on a row
that can be removed, `o` when the row's `origin` ref can (its own lock
judging, as above), `r` and `R` where a rescue or a restore is offered, and
`esc` always. `x`, `d` and `o` start the same preview → confirmation → run
flow as the list, with the confirmation showing this screen's block, and `esc`
there comes back here; `r` and `R` keep their quit-and-hand-off flow (they ask
on the real terminal, so the alt screen has to close).

## The list's keys and the session loop

On a terminal `wt worktrees` shows every row, locked or not, and acts only on a key you press. Nothing is cleaned up automatically anywhere in wt: nothing is asked when an agent exits, no worktree is removed and the root is never switched for you, and a launch only warns.

| Key | Does |
|---|---|
| `space`, `a` | tick or untick the highlighted row; `a` ticks every proven local row (an `origin` row is never ticked for you) |
| `enter` | remove the **ticked** rows (the confirm says "ticked") |
| `i` | open the highlighted row's [detail screen](#the-detail-screen): everything known about it, and the actions that apply to it |
| `x`, `d`, `o`, `r`, `R` | open that same screen on the highlighted row, unarmed; press the key again there to act |
| `F` | `git fetch --prune <remote>` for every remote at the repository root (origin 120s, the others 30s), then re-read; stale session claims are dropped |
| `q`, `esc` | quit (on the detail screen, `esc` goes back to the list) |

The action on the second press is the one the screen lists. `x` removes the **selected** row alone (the confirm says "selected"; ticks are ignored), `d` as `x` with the worktree's unmerged branch also deleted (the confirm's `[ ] also delete unmerged branch` is seeded on), `o` deletes only the row's `origin` ref — never its worktree or local branch — as the remote-only item `wt remove origin/<name> --remote` builds, under the typed `delete origin`, `r` rescues the row and `R` restores the root (`rootmove.Offered`, below). A key the screen does not list still answers, with the refusal on its status line: a locked row refuses `x` and `d` with `cannot be removed: <its reason>`. `o` is the exception: it deletes the row's `origin` ref, so it judges that ref's lock instead of the local row's — a locked origin target answers `its origin ref cannot be removed: <the origin row's reason>`, and a row with no `origin` ref answers `o` on the status line with `o deletes the highlighted row's origin ref; this row has none` (a locked row with none answers `cannot be removed: <its reason>`). `r`, `R` and `F` ignore the lock entirely: they copy or move work and re-read, never remove. Confirmation (`cleanup_confirm.go`): `y` is accepted only when every entry is proven; anything else needs the typed word `delete`, an `origin` entry `delete origin`, and a held entry's line names `held by session <id>`. A confirmation for one row (one `x`, `d` or `o`) shows that row's [detail block](#the-detail-screen) above the prompt — the same lines `i` showed, plus the toggle and the approvals — and `esc` goes back to the detail screen, not to the list; a batch confirmation (`enter`) keeps the compact per-entry layout and `esc` goes back to the list.

**`R` is offered only from the row.** `rootmove.Offered` (it reads the row, never git) refuses, each with its line on the status line: a row that is not the root ("only the root can be restored"), a bare repository, a root with no commit, a root with no default branch ("no default branch to restore to"), a root already on the default ("root is already on <branch>"), a root with a merge, cherry-pick or revert in progress, a root whose state could not be read, a detached root whose holder read failed ("whether a branch holds the detached HEAD could not be read: run `wt restore-root --dry-run`") and a detached root no branch holds ("the root is detached at commits no branch holds: run `wt restore-root --branch NAME` to give them one"). A detached root is offered when a local or remote-tracking branch holds its HEAD (the default branch or any other: the move can only succeed, the new worktree is left detached); an unread fact is never offered. The row carries the fact as `head_held`, gathered with the same `git for-each-ref --contains` read `wt restore-root` makes (`cleanup.BranchesHolding`) and only for a detached root, so a root on a branch is unchanged. The list reads it when it is built; `R` then fetches every remote, so a holder that appears or is pruned in between can make the list and the command differ, and the command's refusal (`detached_root`, nothing created) is the authority. The list's `R` runs the same interactive restore-root as `wt restore-root` run by hand (fetches every remote, asks `Move? [y/N]` and prints the `root_held` warning in that prompt when another session holds the root; it never passes `--yes`, so a held root is moved only after you answer `y`).

**The session loop** (`RunCleanupList`). After `r` or `R` completes, the list is **re-entered** from a re-read report, so one session can do several actions. The re-read fetches (`RemoveFuncs.Refetch`) unless the hand-off already did: `R` fetches every remote itself, so after it the re-entry only re-reads (`RemoveFuncs.Reread`, chosen by the note's `Fetched`) and the header shows that fetch's result, a failure included; `r` does not fetch, so its re-entry does. The re-entered list opens with the cursor on the row you acted from (the top row when that row is gone). A hand-off that changed nothing (declined at its `y/N`, or refused before anything was created) or finished also re-enters, with a one-line status naming what happened (in `wt worktrees`, a signal that arrived during an `R` move shows on that status line too, as `interrupted (signal ...): the move was not stopped`); a hand-off that failed midway, could not start, or a failed re-read ends the session and is returned, so its recovery text is the last thing printed. The removal log (every outcome of every pass, with each deleted branch's commit) prints each outcome exactly once: the ones not yet printed are flushed before each `r`/`R` hand-off (ctrl+c at its prompt ends wt) and the rest when the session ends. Re-entry is only for `r` and `R`: after a removal run, any key but `q` or ctrl+c on the results screen returns to the list re-read in the same program, and leaving it ends the session. `F` failing to re-read keeps the old rows and says why in one line; a failed *fetch* is not an error: the header reads `fetch: FAILED (...)` and the rows stay listed, judged as of the last fetch.

**The launch selector** (the picker `wt` shows at launch; `internal/tui/picker_rows.go`) is the same row list in launch mode. It opens the same detail screen on `i`, `x`, `d`, `o`, `r` and `R` and acts on the second press through the same `RemoveFuncs`; `enter` still launches the row and `n` makes a new worktree. While the `/` filter box is open it takes every printable key, so action keys act only with it closed. `r` and `R` end the picker (there is no re-entry loop there; their action runs after the screen closes, after the removal log so far has printed). Its ctrl+c cancels a confirmation and waits while a removal runs (only a list at rest quits); termination and hangup signals wait a removal run out too — remembered, with wt quitting once the run's outcomes have printed — and quit a list at rest, the same rule the manage list runs under. A PR lookup landing while a flow is open never swaps the removal functions under it: the swap waits for the list's return to rest. The picker's gather sets `OriginRows`, so `o` works there. Both screens end in a footer that lists the keys that work on the highlighted row, and only those (`i` on every row, `x d` on a row that is not locked, `o` when its origin ref can be removed, `r` and `R` where a rescue or a restore is offered, none of them on the `+ New worktree…` item); with the `/` input open it lists the input's own keys, and, with a query kept and the box closed, `esc clear filter`. Wide terminals get the full wording on one line; a narrower one wraps the hints onto two balanced lines, then shortens them; the footer is the last thing a short terminal gives up. The detail screen's own footer is built from its action list, so it can only offer what the screen does.

## Where new worktrees go

`wt -W`, the launch picker, `wt rescue` and `wt restore-root` create a worktree
under the primary checkout's `.worktrees/`, also when run from a linked
worktree. A new branch from `-W` or the picker still starts from the HEAD you
are on. `--separate-git-dir` repositories are the exception (below).

| Repository | `.worktrees/` is |
|---|---|
| ordinary | under the primary checkout |
| submodule | under the submodule's own checkout |
| bare (`<dir>/repo.git`, `<dir>/.bare` or `<dir>/.git`) | `<dir>/.worktrees/`, beside the bare directory |
| `--separate-git-dir`, `-W` and the picker | under the primary checkout when run there; run from a linked worktree, under that worktree (git does not record where the primary checkout is) |
| `--separate-git-dir`, `wt rescue` | inside the git directory, wherever it is run from; `wt remove` refuses that copy (`path is inside the git directory`), so remove it with `git worktree remove` |

A separate git directory that is itself named `.git` is the other exception:
from a linked worktree, and from `wt rescue`, the copy goes in `.worktrees/`
beside that `.git`, outside both checkouts.

Bare repositories in one directory share `<dir>/.worktrees/`, so a name whose
directory one of them holds is refused in the others. If that directory is
deleted without `git worktree prune`, another repository can take the name; the
first one then refuses to launch into it, and `wt worktrees`, `wt remove` and
`wt rescue` read its state as unknown (`gates_unknown`). Any destination that
exists, is not empty and is not a worktree of this repository is refused before
a branch or directory is made.

So is a destination that cannot be written: the nearest directory that exists on
its path must be writable (for a bare repository that can be the directory the
bare one sits in). wt does not pick another location.

The same unknown state, and the same launch refusal, apply to a registered path
that git no longer reads as its own worktree: emptied, or with a lost or broken
`.git` link. If the link was lost, or the repository was copied or moved, run
`git worktree repair <path>`. Otherwise move that directory away
(`git worktree move` if it is a linked worktree), then `git worktree prune`.

Earlier builds nested a worktree created from a linked one
(`<linked>/.worktrees/x`). Those keep working and wt does not move them. Move
one out, because a plain `git worktree remove <linked>` deletes the worktrees
inside it, uncommitted work included, when `.worktrees/` is ignored
(`wt remove` refuses it as `nested`):

```bash
git worktree move <linked>/.worktrees/x <root>/.worktrees/x
```

## Removing

Every target is re-checked immediately before it is touched (no new fetch).
If it got worse since you saw it (a less safe group, a moved tip, more to
lose: new uncommitted changes, more unpushed commits, more ignored files) it
is skipped with `skipped_changed` and nothing of it is touched. A worktree
goes with plain `git worktree remove` (`--force` only for an approved dirty
worktree); a branch with a compare-and-swap on the tip that was re-checked,
and only when no other worktree holds it. A worktree's branch is deleted with
it only when the branch is proven merged; otherwise it is kept
(`retained_unmerged`) unless you also approved deleting it.

Some targets are always refused, whatever you approve: a worktree whose
directory is gone ("could not read the worktree's state"; `git worktree
prune` clears its registration), a dirty worktree that holds submodules
("contains submodules; remove by hand": `git worktree remove --force` would
delete the submodules' repositories; this covers an initialised module, an
embedded repository added as one, and a leftover `modules/` directory in the
worktree's git dir, and a check that cannot be read refuses too), and a branch beside one
whose name differs only in case (`Topic` and `topic`: on a case-insensitive
volume git deletes both, so it is kept as `retained_unknown`; delete it by
hand). A repository whose object format is not sha1 is not supported: both
commands stop before reading anything else (exit 1).

Every deleted branch's full commit id is reported (the `branch_tip` key in
JSON, "branch tip was ..." in text and on the results screen, kept after the
list closes). Restore one with `git branch <name> <sha>` while git still has
the commit (until a `git gc` prunes it); for a branch whose name starts with
`-`, which `git branch` refuses, the restore line is `git update-ref
refs/heads/<name> <sha> ""` (the empty old value makes it create-only, like
`git branch`: it fails rather than move a branch re-created since). The
"survives only until git gc prunes it" warning appears (on every path: deleted,
re-created, not restored) only when no other local branch or remote-tracking
branch (`main`, `origin/<other>`, another branch) reaches the deleted tip;
otherwise a gc loses nothing and the warning is left out. Tags and stash
entries do not count, and neither does `origin/<the deleted branch's own
name>`, which goes in the same cleanup or is what you are removing. If git
cannot answer, the warning stays.

A deleted branch's upstream settings (`branch.<name>.remote` and `.merge`) go
with it, as with `git branch -D`, so a branch restored under the same name does
not inherit a stale upstream; a restore does not bring them back. If they
cannot be removed the outcome carries a warning.

### Approvals

Approvals are per item. Each one means exactly one thing (`--dry-run` lists the losses and changes nothing, and needs none):

| Approval | `wt remove` flag | In the list | Covers |
|---|---|---|---|
| go ahead | `--yes` (or `y` at the prompt) | `y` | a proven item; nothing else |
| accept the loss | `--accept-loss` | the typed word `delete` | any item that is not proven or loses something (ignored files such as `.venv`, commits only on this machine, a fresh branch, a PR state wt could not read) |
| force | `--force` | the typed word `delete` | also lose a worktree's uncommitted changes, or a detached HEAD's commits |
| delete unmerged branch | `-D` | `tab` on that entry, then `delete` | delete a branch not proven merged: a named branch, or (per entry) a removed worktree's branch |
| delete on origin | `--remote` | the typed phrase `delete origin` (reachable from the list once a fetch proved the row — tick it, type `delete origin` at the confirmation) | a proven `origin/<name>` row; no other approval grants it |

`--force` never implies `-D`, and neither implies `--accept-loss`: a dirty
worktree needs `--force --accept-loss`, an unmerged branch `-D
--accept-loss`. An item whose approval is missing is refused (`refused`,
naming the missing flags) and the others go on. No approval overrides a hard
blocker: the primary checkout, the directory you are in, a locked or nested
worktree, a rebase or merge in progress, a registered model artifact, or an
open PR on an `origin` branch (or one that targets it). A held session and the default branch are floors, not blockers:
`--accept-loss` approves them (and `-D` a branch that is not proven merged;
`origin/<default>` is still never deleted). A registry that did not load refuses
every removal.

`wt remove` without `--yes` asks on a terminal (default No), after listing
each item's losses, the processes running in it, and every unmerged branch
`-D` would delete by name. Without a terminal it removes nothing (exit 3).
`--dry-run` needs neither and applies the same approval checks, so
`--dry-run` with your flags shows exactly what the real run would do.

A clean original that `wt rescue` has copied (its commits are the only thing
it holds that exists nowhere else, and a record keeps them; see
[the record](#wt-rescue-keep-work-before-it-is-lost)) reads proven, so `--yes`
alone removes it and its own branch. One with uncommitted changes needs
`--accept-loss` alone while its index and working tree still equal the record
(it reads less sure); once they differ it needs `--accept-loss`, `--force`
and `-D` again.

In the list, enter shows a confirmation with every ticked entry: its group,
what it would lose, running processes, and the approvals it needs. When every
entry is proven `y` confirms; otherwise only the typed word `delete` then
enter does, and any other key cancels. The prompt always states how many
items will be removed and how many need force or `-D`, and how many are not
on screen. The list does not fetch when it opens, so without a fetch this run
(`--fetch`, or the list's `F`) an `origin` row is never proven. These
fetch reasons appear only where pull requests are checked (a
GitHub or Gitea origin); any other origin's rows read `not_checked`
(above) and never name the fetch state. With no fetch
flags its reason says `origin was not refreshed in this list` (it names no
flag, since you passed none) and the header says
`fetch: not run (this list does not fetch when it opens)`. With `--no-fetch`
the reason names the flag instead —
`origin was not fetched this run (--no-fetch)` — and the header says
`fetch: skipped`. Either way the row cannot be ticked — only a
proven `origin` row can be, and one you ticked is removed only through the
confirmation's `ORIGIN BRANCHES` group, which names how many
branches are on `origin`, refuses `y` and the plain `delete`, and needs
`delete origin` typed. `wt remove origin/<name> --remote` removes one by name
instead, fetching first. While removal runs, keys
and ctrl+c wait until it ends, and so do termination and hangup signals in both screens — the picker's program forwards them to its list the way the manage program always has, so a signal mid-run is remembered and wt quits once the run's outcomes have printed. A confirmation's ctrl+c cancels it. The results screen shows
every outcome and the same outcomes print again when wt exits.

### Rescue records

`wt worktrees --plain` and the terminal text end with a `Rescue records`
block, and `--json` carries the same records as an additive `records` array
([cleanup-list.schema.json](contracts/cleanup-list.schema.json);
absent when there are none). Records are not rows: the row kinds are
unchanged and the tick list does not show them (its header carries one note,
`N rescue records, see wt worktrees --plain / wt remove --record`; a records
tab is a follow-up). One line per record:

```
  3f9c2a1b7d4e5f60  unused  30d old  from /path/to/.worktrees/spike  to rescued/spike  [no worktree matches it]
```

| Column | Meaning |
|---|---|
| id | the first 16 hex digits of the record commit (the ref is `refs/wt/rescued/<id>`); what `wt remove --record` takes |
| status | `in_use`: a worktree still has the recorded path, branch (or detached HEAD) and head, or reads as rescued through this record. `recent`: younger than 7 days, or of unknown age. `unused`: neither |
| age | days since the record commit was made |
| from / to | the source worktree and the copy's branch; `(branch gone)` when the copy's branch no longer exists |


### `wt remove` arguments, output and exit codes

An argument is a worktree path (relative to the current directory) or a local
branch's exact name; a branch name also selects the worktree that has it
checked out; `origin/<branch>` names that branch on origin (a local branch
literally called `origin/<branch>` makes it ambiguous). An argument matching nothing, or
two different targets, stops the run before anything is touched.

`--json` prints one document,
[remove-result.schema.json](contracts/remove-result.schema.json)
(samples beside it), on failure too, a usage error (no arguments, an unknown
flag) included: it prints the error document and exits 1. A bad flag is seen
as a `--json` request only when `--json` comes before it. If stdout cannot be written (a closed pipe) the result
goes to stderr as text, restore ids included, and the exit is 2. `--no-fetch`
and `--min-age` behave as for `wt worktrees`.

| Exit | Meaning |
|---|---|
| 0 | every target was removed (a removed worktree whose branch was kept because it is unmerged, checked out elsewhere or the default branch counts) |
| 1 | could not start: an argument matched no target or more than one, no default branch, a registry that did not load, a `--min-age` below `1m` |
| 2 | some item was refused, skipped or failed, or a branch was kept because it moved or its state could not be read |
| 3 | approval missing: no `--yes` and no terminal, or the prompt was declined; nothing was removed |

### Pruning rescue records: `wt remove --record`

```bash
wt remove --record 3f9c2a1b7d4e5f60 --dry-run   # what would happen; changes nothing
wt remove --record 3f9c2a1b7d4e5f60 --yes       # prune it
wt remove --record <id> --yes --accept-loss     # a record younger than 7 days
```

Every argument is a record id or the full `refs/wt/rescued/<id>` ref (a
worktree or branch target cannot be mixed in, and `--force`, `-D` and
`--remote` are refused: they name other things). It deletes only the record's
ref; the rescued commits stay in the repository until git's gc, and the result
prints the commit and the command that puts the ref back
(`git update-ref <ref> <commit>`). Rules, checked again immediately before the
delete:

- **In use is never prunable.** If a worktree still matches the record (same
  path, branch or detached HEAD, and head), the record is `refused_in_use` and
  no flag overrides it: it is the only copy of that worktree's rescued state.
  A record whose source is gone, or has moved on, is unused.
- **A record younger than 7 days (or of unknown age) needs `--accept-loss`**;
  without it the outcome is `retained_recent`. The floor is a decision: a
  fresh record is usually the only copy of just-rescued work. An old record
  needs only `--yes` (or the y/N prompt, which names the source, the copy's
  branch and the age).
- A destination branch that no longer exists does not block the prune (the
  record still pins commits, which is the point of pruning it); the prompt says so.
- The delete is `update-ref -d` on the commit that was listed, so a record that
  moved since is `skipped_changed`; the ref is then read back, and one that
  exists again is not reported pruned.

`--json` prints [remove-result.schema.json](contracts/remove-result.schema.json)
with `items: []` and a `records` array (`outcome`: `pruned`, `refused_in_use`,
`skipped_changed`, `retained_recent` or `failed`; `commit` when the run issued
the delete). Exit 0: every record pruned (a dry run: would be); 1: could not
start (an argument that is no record, a forbidden flag); 2: some record was
refused, retained, skipped or failed; 3: approval missing (no `--yes` and no
terminal, or declined).

The tick list exits 0 after a removal run, whatever the outcomes: they were
on screen and are printed at exit, unless the repository could not be
re-read afterwards (exit 1; the outcomes still print).

## `wt rescue`: keep work before it is lost

A worktree in the "has work that exists nowhere else" group holds commits and
files that exist only there. `wt rescue` copies them into a new branch and
worktree so they survive; it only creates, and never changes or removes the
original.

```bash
wt rescue ../repo-wt/spike --dry-run   # what would be copied; changes nothing
wt rescue spike                        # asks y/N on a terminal
wt rescue spike --yes --to keep/spike  # no prompt; choose the branch name
```

In the `wt worktrees` list, `r` on a worktree row with work to keep does the same
after the list closes, and the list then comes back with a fresh read (see
[The list's keys](#the-lists-keys-and-the-session-loop)).

The new branch (default `rescued/<branch>`, or `rescued/<directory>` for a
detached worktree) starts at the original's exact HEAD, so every commit
comes with it, and its worktree goes under the primary checkout's `.worktrees/`
(in a bare repository beside the bare directory, not inside it:
[where new worktrees go](#where-new-worktrees-go)). Carried on top:
staged changes (still staged), unstaged changes and untracked files that are
not ignored. Not carried: ignored files (`.env`, `.venv`; the count is
reported) and empty directories. Before it reports `moved`, wt checks that the
new worktree's `git status` equals the original's and that every changed file
has the same content, mode and link target (a changed tracked file gets the
original's exact permission bits, since `git apply` would write `0666` minus
the umask). The new worktree is added with git hooks disabled
(`core.hooksPath=/dev/null`): when the repository has a `post-checkout` hook, the
plan carries a warning that it did not run there, so run whatever it sets up
yourself. A directory the copy creates for
untracked files gets the original directory's mode (a `0700` one stays
`0700`), and the check compares those modes too.

**The original stays as it was.** It is never changed or removed by the rescue. It is read with
optional locks off (no index refresh) and compared before and after: its HEAD,
its own branch ref, its staged content (not the index file's bytes, which a
`git status` elsewhere may refresh) and the files the status names. Other
refs, other worktrees' commits and a background fetch do not fail the run. Its commits
are counted against remote-tracking refs only and its files were copied, not
moved. What happens to it afterwards depends on the record (next paragraph):
while it is clean (no staged, unstaged or untracked changes) and the record
keeps its commits, `wt worktrees` lists it as proven and `wt remove <path> --yes`
removes it and its own branch. An original with uncommitted changes is
covered only while it is exactly what the record captured: its index and
working tree (staged, unstaged and untracked files that are not ignored) must
equal the record's, and its HEAD and branch tip must still be the commit the
record names. Then `wt worktrees` lists it as less sure (reason `preserved`,
evidence unchanged) and `wt remove <path> --accept-loss` removes it; it never
needs `--force`, and it is not ticked by default in the list. Any change that
leaves it different (a change of file modes other than the executable bit is
not seen, see below),
a file marked skip-worktree or assume-unchanged, or a record that no longer
matches returns it to having work
that exists nowhere else, needing `--accept-loss`, `--force` and `-D`.
`wt remove` re-reads the record immediately before `git worktree remove` and
skips the item (`skipped_changed`) if the original changed since the
preview; an error in that re-read refuses it. The preview notes where the
changes are kept: `uncommitted changes are kept in <ref> (copy: <path>)`.
What the removal loses even then: ignored files, file modes beyond the
executable bit, empty directories, and anything written to the original in the
short window between the re-check and `git worktree remove`. Cost: a covered
row hashes its changed files on every list and re-check, and once more right
before removal (a worktree with over 20000 changed files (tracked changes and untracked)
or 512 MiB in them is not covered). Remove it after you have checked the copy.

**The record.** After the copy is verified, and only then, wt re-reads the
source and, if it did not change, leaves a record in the source's repository:
the ref `refs/wt/rescued/<id>`, printed as a `record:` line (JSON
`record {ref, commit}`). It points at two commits: the source's index state
(parent: the source's HEAD) and its working state on top of that. So it holds
the commits and the working state: staged, unstaged and untracked files that
are not ignored. It does not hold the contents of ignored files, file modes beyond the executable bit, or empty directories. The commits carry the source path,
branch and HEAD in `Wt-*` trailers. Inspect it:

```bash
git for-each-ref refs/wt/rescued
git log --stat <ref>
```

If the record cannot be written (the source changed after the verification,
a SHA-256 repository, or a git step failed), the rescue stays `moved` and the
report carries a warning starting `record_not_written:`; the copy is unaffected. `wt worktrees` and
`wt remove` read the records (`for-each-ref refs/wt/rescued/`, afresh on every
classification, including the re-check before a removal). A record counts for a
branch or detached worktree only when everything below holds; otherwise it is
ignored and the row reads as it would without it:

- the ref is `refs/wt/rescued/` plus the first 16 hex digits of its commit, and
  its trailers are well formed (`Wt-Version` 1);
- its source path, ref (`detached` for a detached HEAD) and head equal the
  worktree's, and for a branch the branch tip is still that head;
- its commit and the commit's parent exist, and the worktree's HEAD reaches
  nothing that neither the record nor a remote-tracking ref reaches;
- the worktree has no uncommitted, staged or untracked change, nothing wt
  could not read, and no hard blocker;
- the row has no merge proof and its own commits are what exists nowhere else.

Then the row's evidence is `rescued` and it carries the informational reason
`preserved` (`preserved by <record ref> (copy: <path>)`; it never lowers the
status). Everything else keeps its usual effect: an open or unknown PR, a
branch judged against a local default, and ignored files (the row stays less
sure and needs `--accept-loss`). `rescued` rows are not age-gated. The source ref must
match the record exactly: on a case-insensitive volume, a worktree whose HEAD
spells the branch in a different case from the ref's spelling does not read
removable (it fails closed; `--accept-loss` still works). Only the source of a
rescue is ever preserved, never the copy. A record pins its objects until you
prune it: [`wt remove --record`](#pruning-rescue-records-wt-remove---record)
does that after you have checked the copy, and `wt worktrees --plain` lists
the records. The manual form, which skips every check below, is
`git update-ref -d refs/wt/rescued/<id> <commit>` (the commit is the compare-and-swap value;
keep it, because it is what restores the ref).

Refused, with nothing created (JSON `code` in brackets): nothing to keep
(`nothing_to_keep`); the primary checkout (`primary`; [`wt restore-root`](#wt-restore-root-move-the-roots-branch-into-a-worktree) moves its branch and work into a worktree); a rebase, merge
or similar in progress (`operation_in_progress`) or unmerged paths
(`unmerged_paths`); a skip-worktree or assume-unchanged file
(`hidden_index_flags`); a changed submodule (`submodule_change`); a file both
staged and modified (`staged_and_modified`); an intent-to-add file
(`intent_to_add`); a nested git repository (`nested_repo`); an untracked path that is a fifo, socket or other
non-file, or whose path is unsafe to copy (`special_file`); a changed file whose
line endings git converts (a `text`/`eol` attribute, `core.autocrlf` or `core.eol`)
and that holds CRLF or would be written with CRLF there, such as an LF file
under `core.eol=crlf` with a `text` attribute (`line_endings`, naming only the
affected paths); a changed file a `filter`, `ident` or `working-tree-encoding`
attribute handles, git-lfs or any clean/smudge filter, which a copy could not
reproduce byte for byte (`content_filter`); more than 20000
untracked files, or more than 512 MiB of untracked files and changed tracked
files together (`too_large`; a changed tracked file counts as the larger of its
working file and its index or HEAD blob, so a staged deletion of a big file
counts too, whatever its name holds; a staged rename is one file, counted once
at the larger of the old path's HEAD blob and the new path's blob, while a
deletion plus a different big addition counts both); a source that changed while it was being checked
(`source_changed`); a commit count that cannot be read, or reads 0 while the classifier counted unpushed
commits (exit 1, never a plan claiming 0 commits; a detached HEAD that a remote-tracking ref
already holds legitimately counts 0); an unreadable worktree
(`gates_unknown`, `unreadable`); a name already taken (`name_unavailable`,
naming `--to`; there is no automatic suffix); a destination that cannot be
written, or a `.worktrees` that is not a directory (`name_unavailable` without
the `--to` advice, which would not help). A taken name can also be answered
while the y/N prompt waited, when someone took the branch or directory in the
meantime:
then it is a `refused` outcome, nothing was created and nothing is kept); a branch with no worktree
(`not_worktree`; `wt -W <branch>` gives it one). Current, locked and held
worktrees are allowed (a held one is warned about: if its session edits files
during the copy the run fails with `source_changed_while_copying` rather than
report a stale copy). With `--yes` the source is not re-read between the check
and the copy (nothing was shown in between); a change in that instant is
caught by the comparison after the copy and fails the run, keeping the new
worktree. After a prompt the source is re-read before anything is created.

**A failure after the new worktree exists keeps it** (`created: true`, its
path in the message; when creating the worktree failed after git made the
branch, `branch_kept` is true and the message names the branch, which a rerun
would otherwise report as `name_unavailable`): nothing is rolled back, because undoing it would mean a
forced removal of a directory that now holds your work. Look at it, then
`wt remove` it if you do not want it. When copying the untracked files is what
failed, the directories made so far already carry the original's modes; if one
of them could not be set (its source is gone), the message ends with
"directory modes could not be restored".

One narrow window is not closed: a branch that someone else creates under the
new name in the instant between wt's last look at the name and `git worktree
add` is indistinguishable from a leftover of the failed add, so a failure of
that add may then report it as kept. It is untestable without a race and not
guarded against.

The JSON `code` says which step failed: `create_failed` (git could not create
the worktree; `created` says whether anything was left), `carry_failed` (the
worktree exists but staged changes, unstaged changes, file modes or an
untracked file could not be copied into it) and `verify_failed` (the copy was
made but the comparison with the source found a difference).

| Exit | Meaning |
|---|---|
| 0 | the work was copied and verified (with `--dry-run`: it would be) |
| 1 | could not start: no or ambiguous target, `--min-age` below `1m`, the repository could not be classified |
| 2 | refused or failed |
| 3 | approval missing: no `--yes` and no terminal, or the prompt was declined; nothing was created |

`--json` prints one document,
[rescue-result.schema.json](contracts/rescue-result.schema.json)
(samples beside it), on failure too. `--no-fetch` and `--min-age` behave as
for `wt worktrees`. `--dry-run` writes no ref, index or working file (like
listing, the merge proof may leave unreachable tree objects): it does not
fetch, so what counts as unpushed or merged is as of the last fetch, and the
report says so in `warnings`.

## `wt restore-root`: move the root's branch into a worktree

Work started directly in the repository root leaves it on a branch other than
the default, which blocks sessions and tools that expect the default branch
there. `wt restore-root` moves that same branch (its ref, commits, upstream and
config stay; nothing is copied or renamed) into a new worktree under
`.worktrees/` and puts the root back on the default branch. It runs from
anywhere in the repository and builds on `wt rescue`'s engine.

```bash
wt restore-root --dry-run          # what would move and what stays; changes nothing, fetches nothing
wt restore-root                    # asks Move? [y/N] on a terminal
wt restore-root --to spike --yes   # no prompt; --to names only the directory under .worktrees/
wt restore-root --branch spike     # a detached root whose commits no branch holds: create spike there
```

| Flag | Meaning |
|---|---|
| `--to DIR-NAME` | the new worktree's directory under `.worktrees/` (default: the branch name flattened); names only the directory; the branch is never renamed |
| `--branch NAME` | only for a root on a detached HEAD whose commits no branch holds: the branch to create at that commit, in the new worktree; see [a detached root](#a-detached-root) |
| `--dry-run` | say what would happen; writes no ref, index or working file and does not fetch |
| `--yes` | move without asking |
| `--json` | one document, [restore-root-result.schema.json](contracts/restore-root-result.schema.json) (samples beside it), printed on refusal and failure too |
| `--no-fetch` | do not fetch before the fast-forward check |

A real run first fetches every remote (it updates remote-tracking refs,
nothing else), exactly as `wt worktrees` does (one `git fetch --prune` per
remote). Uncommitted work is carried by the rescue engine:
a new worktree is added detached at the branch's tip, staged, unstaged and
untracked non-ignored files are copied into it and verified against the root
(`git status` equal, every path equal in kind, mode, content and link target),
and the record `refs/wt/rescued/<id>` is written. The record is required: with
no record the root is not released. Only then is the root reset, the carried
untracked files removed (exactly those paths, never `git clean`) and the root
switched to the default branch; the new worktree is switched onto the branch,
and the default branch is fast-forwarded to `origin/<default>` when that is a
strict descendant (never a merge; skipped with a warning, still `moved`, when
the update would overwrite an ignored file, or remove one under a path the
update replaces by a file). Git hooks do not run in any of
these steps; a `post-checkout` hook gets the same warning as in `wt rescue`.
`moved` is reported only after both checkouts are read back. A root with
nothing uncommitted skips the copy and the record; it needs an unchanged
fingerprint and a clean status to be released. Copying untracked files is the
slow part: measured at about 17 ms per file (2000 untracked files took about
34 s). A copy of 100 or more files prints `copying untracked files: N of M`
lines on stderr as it goes (in `wt rescue` and `wt restore-root` alike; not
under `--json` or `--dry-run`, and never on stdout); this is an observed cost,
not a promise.

### A detached root

A root on a detached HEAD (for example after `git checkout origin/main`) has no
branch to move, so what is kept is its commits, and the move splits three ways
by what git says about its HEAD commit (`git for-each-ref --contains` over
`refs/heads` and `refs/remotes`: a tag, the stash, a rescue record or another
worktree's HEAD does not count as a branch; the cleanup list reads the same
fact as `head_held` to decide whether `R` is offered):

- **A branch holds it** (a local branch, or a remote-tracking ref). There are
  no commits to park. The root's staged, unstaged and untracked work is carried
  into a new worktree under `.worktrees/` that is left **detached** at that
  commit, with no ref and no invented branch name (the directory is
  `detached-<first 8 of the commit>`, or `--to NAME`), and the root goes back to
  the default branch. The record's `Wt-Dest-Branch` trailer reads `detached`
  (`Wt-Source-Ref` already did). A **clean** such root has nothing to keep: no
  worktree and no record are made, only the root switches to the default branch
  (same gates as any clean release: unchanged fingerprint, empty status, no
  hidden index entry, no ignored file at risk); the result is `moved` with
  `created` false and no `dest_path`. When only a remote-tracking ref holds the
  commit, a warning says a pruned tracking ref could orphan the commits of a
  clean move (a dirty move is covered by the record); it never refuses.
- **No branch holds it** and `--branch NAME` is given. After the verified copy
  and the record, and **before** the root is released, `NAME` is created at
  that commit **in the new worktree** (`git switch --no-track -c NAME`, hooks
  off; never in the root), which ends on it. The release then proves afresh
  that a branch holds the commits. A clean root still gets the new worktree,
  because `NAME` lives there, but no record: the branch is the protection.
  `--branch` is also honoured on a root a branch already holds.
- **No branch holds it** and no `--branch`: refused as `detached_root`, and the
  message names `--branch NAME` (or `git switch -c NAME` first).

`--branch` is refused with nothing created when the root is on a branch
(`branch_unneeded`), when `NAME` is not a valid new branch name by
`git check-ref-format --branch`, is `@` or starts with `refs/`
(`branch_invalid`), or exists (`branch_exists`); an empty, whitespace-only or
padded name is a usage error (exit 1). The checks run again when the branch is
created: a name that appeared in between is `branch_create_failed` (the
existing branch is not touched, the root is untouched).

Refused, with nothing created (JSON `code` in brackets): a detached HEAD whose
commits no branch holds, with no `--branch` (`detached_root`); `--branch` on
a root that is on a branch (`branch_unneeded`), an invalid name
(`branch_invalid`) or an existing one (`branch_exists`); a root already on the
default branch (`already_default`; exit 0, nothing to do); no commit yet
(`no_commit`); no default branch, or one that exists only as `origin/<name>`
(`no_default_branch`); the default branch checked out in another worktree
(`default_in_worktree`); a root that does not ignore
`.worktrees/` (`worktrees_not_ignored`; the message gives the one-line fix, and
wt writes nothing to the repository); an ignored file the reset would destroy,
or one at a path the default branch tracks (`ignored_collision`; ignored files
are never overwritten); any assume-unchanged or skip-worktree entry
(`hidden_index_flags`, which includes a sparse checkout); and every state
`wt rescue` refuses (see above), except that a root always counts as having
something to keep. The JSON `code` of a failure after the new worktree exists
is `create_failed`, `carry_failed`, `verify_failed`, `record_not_written` (the
copy could not be recorded, so the root was not released), `release_refused`
(a proof was missing at the release; the root was not changed),
`release_failed` (the reset or switch stopped part-way), `switch_failed` (the
new worktree could not be switched onto the branch), `branch_create_failed`
(`--branch NAME` could not be created in the new worktree; the root is
untouched) or
`source_changed_while_copying` (the root changed during the copy).

A root held by another live `wt` session refuses nothing and is never a
`code`: the plan carries one `root_held: ` warning line naming the holder
(`HeldWarningPrefix`, JSON `warnings`), and the move goes on once the person
says so: the y/N on a terminal, or `--yes --accept-loss` (the agent running in
the root is left in a root that changes under it). `--yes` alone with a held
root is exit 3, approval missing, nothing changed. Nothing checks the session
claims again after that read.

| Exit | Meaning |
|---|---|
| 0 | moved (with `--dry-run`: would move), or `already_default` |
| 1 | could not start: not in a repository, a bad flag, the repository could not be read |
| 2 | refused or failed |
| 3 | approval missing: no `--yes` and no terminal, or the prompt was declined; nothing was changed |

**Recovery.** A failure stops at its step and nothing is rolled back; the
message ends with where the root, the new worktree and the work are:

| Failed at | Root | New worktree | Work |
|---|---|---|---|
| creating the worktree, the copy or the record | untouched (a record that could not be written means the root was NOT released) | absent, half-built or the verified copy; kept, path named | all in the root (and, after the copy, in the kept copy too) |
| the release, before the reset (a live session appeared, or a proof failed) | untouched | the verified copy | in the root and the copy |
| the release, after the reset began (`release_failed`; for a detached root the new worktree is already final, detached or on `NAME`, so only the root is switched) | reset or partly changed; run `git status` there | the verified copy, detached at the branch tip | in the copy and the record; finish with `git switch <default>` in the root, then `git switch <branch>` in the new worktree (look at the root's `git status` first) |
| switching the new worktree onto the branch (`switch_failed`) | on the default branch, clean | detached with all the work | in the copy and the record; `git switch <branch>` there finishes it, unless the branch moved during the run: then the message says not to switch blindly (that would lay the work over the moved branch), the new worktree stays detached at the old tip, and you decide where the work belongs first |
| creating `--branch NAME` in the new worktree (`branch_create_failed`; a detached root) | untouched, still detached at the commit, work intact | the verified copy, detached; kept | in the root, the copy and the record (none when clean): nothing was released, so the commits are held only by the root's HEAD and the record; give them a branch (`git switch -c <name>` in the new worktree), check the root's `git status`, then `git switch <default>` there |
| the fast-forward | on the default branch | on the branch | all moved; only the fast-forward is missing (a warning) |
| the final read-back (`verify_failed`) | as read back | as read back | nothing is undone; in the copy and the record |

Once the confirmation is answered (or with `--yes`), SIGINT, SIGTERM and
SIGHUP to wt do not stop the move: wt finishes, prints the result and then
`interrupted (signal ...): the move was not stopped; see the result above`. A
Ctrl-C on the terminal also reaches the git command running at that moment;
the step it kills fails and its row above is printed. A move killed from
outside (SIGKILL, power loss) is recovered by the same table: the root is
untouched until the release, and a half-built `.worktrees/<name>` is cleared
with `wt remove <path> --force --accept-loss` (add `--yes` without a terminal).

Running `wt restore-root` again after a failure is refused while the kept
directory exists; check the work, then clear it with `wt remove`. For a kept
copy holding uncommitted work, `wt remove <path> --yes --dry-run` says
`refused: needs --force, --accept-loss` (verified on a half-built copy), so
the command is `wt remove <path> --force --accept-loss`.

**Declared losses.** Ignored files and empty directories stay in the root
(ignored files are never overwritten or removed; the count is reported). File
modes beyond the executable bit are not kept. A change made to the root in the
instant between the last claim and record checks and the reset is lost, the
same window as `wt remove` of a dirty rescued original (a carried untracked
file edited then is kept). After the move the record names the root as its
source, so `wt worktrees` does not list the new worktree as preserved by it.
`wt rescue` and `wt restore-root` both print reasons, warnings and steps in
full (one line, control characters stripped, no length cap).

When the root is on a non-default branch, the launch warnings' hint is one
line pointing here, printed by `cmd/wt-session`'s `confirmLaunch` and the picker's
launch gate (hidden when `origin/HEAD` is not set).

## Deleting an origin branch

`wt remove origin/<name> --remote` deletes the branch on `origin` (the
terminal list does not fetch when it opens, so without `--fetch`/`F` its
origin rows are never proven and cannot
be ticked). It is visible
to everyone with access to the repository and this tool cannot undo it, so
the rules are narrower than for a local branch:

- Only a **proven** row on **`origin`**: a MERGED pull request into the default
  branch whose head is exactly the branch's tip, whose merge commit is in the
  base (a branch that took more commits after its PR merged, such as a stacked
  PR merged into it, counts too when its tree is identical to the base's:
  evidence `trees-match`, and the gate checks that again just before
  pushing); no open PR with the branch as head; no open PR (from this repository or
  a fork) with it as base; content in the base; and `origin` fetched cleanly
  **this run**. `--no-fetch`, a terminal list that fetched nothing (it does
  not fetch when it opens; `--fetch` and the list's `F` fetch), a failed fetch,
  a missing `gh` or a failed query each make the row
  unproven *and unreadable*: no approval deletes it.
- A **less-sure** row on `origin` that wt could read in full (its verdict is
  `check`, not unknown: for example the content is in the base but no merged PR
  backs the branch) is removable too, with `--accept-loss` as well as
  `--remote` (in the list, the same `delete origin` phrase, which approves each
  item only what it needs). A row with unique work, an open PR, a dependent PR
  or any other hard stop is never removable, and `-D` and `--force` never apply.
- The approval is its own: `--remote` on the CLI (`delete origin` in the list's
  confirmation, once the list can read an origin row).
  `--yes`, `y`, `--accept-loss`, `-D`, `--force` and the plain `delete` never
  grant it, and `--remote` grants nothing else.
- Right before the push the engine re-asks `gh` about this one branch (so a PR
  opened since the list is seen), re-reads origin with `git ls-remote`, and
  compares four things that must be the same commit: the listed tip, the
  tracking ref, origin's live ref and the merged PR's head. Then it runs
  `git push --porcelain --no-verify --force-with-lease=refs/heads/<n>:<sha> origin :refs/heads/<n>`;
  the server compares `<sha>`, so a branch pushed to since is left alone
  (`retained_moved`). Git runs with prompts disabled (see the fetch note above for ssh) and a 120s limit. Just before pushing, the gate also asks git itself that the merged PR's merge commit is an ancestor of the base; it does not rely on the list's answer.
- Success is judged by reading origin again, never by the push's exit status:
  `deleted` means a fresh read found the ref gone; `retained_unknown` means
  origin refused it (branch protection, a server hook, `receive.denyDeletes`)
  or could not be read; `retained_moved` also covers a branch that was already
  gone because someone else deleted it while wt's own push failed (nothing is
  recorded as deleted by wt and no restore line is printed). The JSON `branch_tip` and the printed restore line
  (`git push origin <sha>:refs/heads/<n>`) are present whenever the ref may be
  gone; the merged PR's page may also offer "Restore branch". Your
  clone keeps the commit only until `git gc`.
- A same-named local branch and its worktree are not touched; a warning names
  a local branch that tracked it.
- One race stays open: a PR opened against the branch between the engine's
  last `gh` read and the push is closed by GitHub. Restore the branch and
  reopen the PR.
- Only `origin` rows are removable; rows of other remotes stay listed and
  locked. The PR lookups (by head branch, and the open PRs found by base)
  describe the repository `origin` points at, so a row of another remote reads
  none of them: a PR found for `origin/foo` never blocks, adds a reason to or
  names a dependant of `upstream/foo`. Nothing asks `gh` about another remote,
  so that row's pull-request state is unknown and it is at most less sure
  (reason `not_checked`, "the pull-request state of another remote's branch
  is not checked"; it is not a gh failure, so the header's gh line never names
  it), never proven by git's proofs alone.

## Notes for scripts and agents

- **A branch can read as new right after a repack.** An old branch whose reflog has expired reads as new (younger than `--min-age`) for 10 minutes after anything rewrites `packed-refs` (a clone, `git gc`, a fetch that prunes a packed ref); re-run later or with `--no-fetch`.
- **A fetch that needs a passphrase fails at once.** On `--json`, `--plain` and a pipe the fetch never prompts, so a remote that would ask for a passphrase or password fails immediately; the header names the failed fetch and the rows are judged as of the last fetch. Load the key into `ssh-agent`, or fetch by hand, and run the command again.
- **An unknown or unrecognised forge.** A repository whose `origin` is not on GitHub or Gitea, or one wt does not recognise as either (an ssh host alias, an `insteadOf` short form, GitHub Enterprise, a Gitea server that does not answer), counts as having no pull requests, so no PR state floors its rows.

### Letting an agent drive it

The `wt-repo-cleanup` skill runs this same cleanup in Claude Code, Pi or Codex (ask your agent to run `wt-repo-cleanup`; how a host invokes a skill by name differs). It reads `wt worktrees --json` (which fetches every remote first), asks you per item whether to keep, move (`wt rescue`) or discard it, offers `wt restore-root` when the main checkout sits off the default branch, and applies each decision through `wt remove` with only the approval flags you gave for that item. It never switches the root on its own. It ends by fast-forwarding the default branch to `origin/<default>` (`git pull --ff-only`, or `git fetch origin <default>:<default>` when the root is on another branch) and reports it when that cannot be done (it skips a checkout another live session holds or that has uncommitted changes); it never resets, merges or pushes to force it level. It needs a `wt` that knows the `worktrees` subcommand (`wt worktrees --help` prints the list's own help; an older `wt` prints the launcher's help); the PR lookup that proves an origin branch merged uses `gh` for a github.com origin and the server's REST API for a Gitea or Forgejo one (a git credential, or `WT_GITEA_TOKEN` with `WT_GITEA_URL`, see above), and when the lookup cannot answer the row is floored at less sure instead of proven.

The skill lives in this repository (`.claude/skills/wt-repo-cleanup/`) and is installed globally from it: `install.sh` (for each agent found on `PATH`, and again on a re-run) or, in a checkout, `make install-all` / `make install-skills` / `make install-skill-claude|pi|codex` ([deployment.md](deployment.md#install-the-wt-client-without-the-repo)). These write to the default config dirs (`~/.claude`, `~/.agents`, `~/.codex`): they do not follow `CLAUDE_CONFIG_DIR` or `CODEX_HOME`, so an agent that relocates its config will not see the skill until you copy it there by hand.
