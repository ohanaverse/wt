#!/bin/bash
# update-common.sh — the shared contract behind scripts/update/*.
#
# Why this file exists: an update script must not invent its own banner, flag
# parsing, dry-run handling and exit codes. Every script prints a one-line
# trailer when it finishes (see below) — deliberately a visible stdout line
# rather than an env var or a temp file, so that running a script by hand
# shows exactly what a caller reads.
#
# Usage in a per-tool script:
#
#   # shellcheck source=lib/update-common.sh
#   source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/../lib/update-common.sh"
#   update_usage() { cat <<'EOF'
#   ...help text...
#   EOF
#   }
#   update_init <tool> "$@"
#   update_note "installed: $(tool --version)"
#   run make install || update_fail "make install failed"
#   update_finish updated "$before -> $after"
#
# Trailer vocabulary — the status word:
#   updated        the update ran and the tool answers at a new version
#   current        already at the newest available version
#   stale          an update is available but was not applied (--check)
#   dry-run        --dry-run: the commands were printed, nothing was run
#   manual         no scriptable update path; a human must do it
#   not-installed  the tool is not on this machine
#   failed         the update was attempted and failed
#
# Exit codes:
#   0  updated | current | stale | dry-run
#   1  failed
#   3  manual | not-installed   (nothing attempted; not an error in itself)

UPDATE_TOOL=""
UPDATE_DRY_RUN=0
UPDATE_CHECK=0
UPDATE_ARGS=()

# update_init <tool> [flags...] — set the tool name, parse the two flags every
# script shares, and print the banner. Anything unrecognised lands in
# UPDATE_ARGS for the script to validate itself (e.g. update/wt's --pull).
# Each script must define update_usage before calling this.
update_init() {
    UPDATE_TOOL="$1"
    shift
    for arg in "$@"; do
        case "$arg" in
            --dry-run) UPDATE_DRY_RUN=1 ;;
            --check) UPDATE_CHECK=1 ;;
            -h | --help)
                update_usage
                exit 0
                ;;
            *) UPDATE_ARGS+=("$arg") ;;
        esac
    done
    printf '==> %s\n' "$UPDATE_TOOL"
}

update_note() { printf '    %s\n' "$*"; }

# run <cmd...> — run a command, or under --dry-run print it instead. Returns
# the command's status so the caller can decide how to report the failure.
run() {
    if [ "$UPDATE_DRY_RUN" -eq 1 ]; then
        printf '    would run: %s\n' "$*"
        return 0
    fi
    printf '    run: %s\n' "$*"
    "$@"
}

# dry_run_stop — true when the caller has finished printing its commands and
# must not go on to verify or restart anything.
dry_run_stop() { [ "$UPDATE_DRY_RUN" -eq 1 ]; }

# update_finish <status> [detail] — print the trailer and exit.
update_finish() {
    printf '[update:%s] %s' "$UPDATE_TOOL" "$1"
    [ -n "${2:-}" ] && printf ' — %s' "$2"
    printf '\n'
    case "$1" in
        failed) exit 1 ;;
        manual | not-installed) exit 3 ;;
        *) exit 0 ;;
    esac
}

update_fail() {
    printf '    FAILED: %s\n' "$*" >&2
    update_finish failed "$*"
}
