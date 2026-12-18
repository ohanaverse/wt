# `wt update` and `wt-model update`

```bash
wt update --check      # is an update waiting? changes nothing
wt update              # ask, then rebuild and reinstall
wt update --yes        # no question (a script, or a terminal-less run)
wt update --ref REF    # with no checkout: install from this branch, tag or commit
wt-model update [--check] [--yes]   # the same, then offers wt-model restart
```

Both commands update a machine that has the repo checkout its binaries were
built in (the build stamps the checkout's root; `wt version` shows the build).
Only `make install` / `make install-all` stamp the root: a client installed
with `make install-client` or `install.sh` updates by re-running `install.sh`
(below); only a machine installed with `make install` / `install-all` updates
from its checkout.

The update is `make -C <checkout> install-all`: it rebuilds `wt`, `wt-session`
and `wt-model` from the checkout as it stands, installs them and the `*-wt`
shims, and refreshes the `wt-repo-cleanup` skill for each agent found on `PATH`. The install removes each installed file before
copying, so the running binary is replaced by a new file rather than rewritten
in place (rewriting a running ad-hoc-signed executable can get it killed on
macOS, and fails on Linux). It never runs `git pull`: the checkout is updated
by you, so `git pull` it first for newer commits.

`--check` runs the checkout's `scripts/update/wt --check` and nothing else. Its
`[update:wt] <status> — <detail>` line maps to: `current` prints
`Up to date: ...` (exit 0), `stale` prints `Update available: ...` (exit 0),
`failed` exits 2, and a manual step (`manual`, `not-installed`, script exit 3)
exits 3 with the detail. Every exit-0 report adds one line: the check compares
the checkout as it stands (`git pull` it first for newer commits), and an
update runs `make install-all`, which installs `wt`, `wt-session`, `wt-model`, the
`*-wt` shims and the `wt-repo-cleanup` skill for each agent on `PATH`.

Without `--yes` the command asks one question on the controlling terminal; the
question names `make -C <checkout> install-all` and the checkout, says the
build is of the checkout as it stands (`git pull` first for newer commits) and
that it also installs the `*-wt` shims and refreshes the skill. With no
terminal and no `--yes` it prints the approval-missing line, exits 3 and runs
nothing; answering no is also exit 3.

After a successful `wt-model update` on a terminal, the server keeps running
the old binary, so the command offers `wt-model restart` (the restart's own
plan and question, which names live client sessions). With no terminal, a
refusal, or a restart that cannot start, it prints a line saying to run
`wt-model restart` and the exit stays 0. A restart that was issued and did not
answer is exit 2.

`install-all` rebuilds `wt-model` from `wt update` too, but only
`wt-model update` offers the restart. After a successful checkout update,
`wt update` prints one stderr line instead (not after a failure, not with
`--check`):

```
wt: note: a running wt-model serve keeps the old build until 'wt-model restart'
```

## A client with no checkout

A binary with no usable checkout (a client built by `install.sh` or
`make install-client`, which records none; a moved or deleted checkout: no
executable `scripts/update/wt` and no `Makefile` at the stamped root) updates
through the installer instead. When the build recorded a checkout that is no
longer usable, `wt update` first says so on stderr:

```
wt: note: the checkout this build was made in (<root>) is gone; updating as a repo-less client
```

A usable checkout always wins; only `wt update` has this path, and `wt-model update` with no checkout
exits 1 saying this build records no checkout and an update needs one. A
`make install` run from a linked worktree stamps the primary checkout (the
parent of the shared `.git`), so removing the worktree does not strand the
build.

`--ref REF` names the branch, tag or commit; the default is the ref this build
was installed from (stamped by `install.sh`), else `HEAD`. A ref may hold only
letters, digits and `. _ / -`, no `..`, and not start with `-` or `/`; anything
else is exit 1 before any network call. The installer is
`https://raw.githubusercontent.com/ohanaverse/wt/<ref>/install.sh`;
`LOCAL_AI_INSTALL_URL` replaces it (tests, a mirror; `file://` works), the way
`LOCAL_AI_TARBALL_URL` replaces install.sh's own download.

- **Update:** with no terminal and no `--yes` the command exits 3 before any
  download. Otherwise it downloads the script, prints its URL and size, asks
  (`--yes` skips the question), saves it to a private temp file (mode 0600,
  removed after) and runs `bash` on it with stdin from `/dev/null` and
  `LOCAL_AI_REF=<ref>` set. A non-zero script exit is exit 2: the install may be
  partly updated, rerun it.
- **Where it installs:** the script gets `LOCAL_AI_PREFIX` set to the
  directory of the running `wt` (symlinks resolved), so a client installed with
  `--prefix /opt/wt/bin` is updated in place; an explicit `LOCAL_AI_PREFIX`
  in the environment wins, and an executable that cannot be resolved adds
  nothing (the installer's default applies). A non-default `--src` or `--agents`
  is not inferred: give it again through `LOCAL_AI_SRC` and `LOCAL_AI_AGENTS`.
- **Trust:** `LOCAL_AI_INSTALL_URL` is a trust boundary, because the script at
  that URL is run with `bash`; point it only at a source you trust. An inherited
  `LOCAL_AI_TARBALL_URL` is passed through to `install.sh`, so the source built
  may not come from the ref named in the question. URLs are printed as scheme,
  host and path only: any userinfo (a password or a username-only token) shows
  as `***@`, the query and fragment are left out, and the same parts are taken
  out of a transport error's text. A redirect from an https URL to a non-https
  one is refused.
- **`--ref` with a checkout:** ignored (the checkout path wins); one stderr line
  says so and names the checkout.
- **`--check`:** compares this build's stamped commit with the ref's head, read
  from an unauthenticated `GET` of
  `https://api.github.com/repos/ohanaverse/wt/commits/<ref>` with
  `Accept: application/vnd.github.sha` (`LOCAL_AI_HEAD_URL` replaces the URL).
  The first 12 characters decide: equal prints `Up to date: <sha>`, different
  prints `Update available: installed <sha> → <sha>`. **Both exit 0**: a script
  reads the `Update available` line, not the exit code. An unreachable or
  rate-limited answer, a malformed one, or a build that records no commit prints
  `could not check: <reason>` and exits 1. Nothing is downloaded or run.

| Exit | Meaning |
|---|---|
| 0 | updated, or up to date / update available (`--check`) |
| 1 | could not start or could not check: `make` or `bash` would not run, a bad `--ref`, the download failed (`--check`: `could not check: ...`) |
| 2 | the update or the check failed (make or install.sh non-zero: the install may be partial, rerun it) |
| 3 | approval missing or declined; a manual step reported by `--check` |

No token or secret is read or printed.
