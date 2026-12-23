#!/bin/bash
# install.sh — put the wt client (wt, wt-session, the *-wt shims and the wt-repo-cleanup and wt-manage-slot-profiles skills) on
# this machine from a ref of ohanaverse/wt. No checkout, no prompts, macOS or Linux.
#
#   curl -fsSL https://raw.githubusercontent.com/ohanaverse/wt/HEAD/install.sh | bash
#   curl -fsSL .../install.sh | bash -s -- --ref <sha-or-branch> --prefix ~/bin
#
# It downloads the ref's tarball, extracts it into LOCAL_AI_SRC, and runs `make install-client` there.
# It installs the client only: never wt-model, LiteLLM, llmbench or modeltiers. It touches the install
# prefix, the source directory, its siblings <src>-toolchain and <src>-cache (Go and Go's caches), the
# agents' skill directories and nothing else: no sudo, no shell profile or PATH edits. Re-running upgrades in place.
#
# Every statement is inside a function and the last line calls main, so a truncated download runs
# nothing. The script may itself arrive on stdin, so every child gets stdin from /dev/null, curl too.
# Must parse and run under macOS system bash 3.2.

# die MSG -> message on stderr, exit 1. (Inside $( ) it ends only the subshell: callers check status.)
die() {
    printf 'install.sh: %s\n' "$*" >&2
    exit 1
}

usage() {
    cat <<'EOF'
Usage: install.sh [--ref REF] [--prefix DIR] [--src DIR] [--agents "A B"] [--help]

Installs the wt client: wt, wt-session, the *-wt shims, and the wt-repo-cleanup and wt-manage-slot-profiles skills for each
agent found on PATH. Never wt-model, LiteLLM, llmbench or modeltiers. Never prompts.

  --ref REF       git ref to install: a branch, tag or commit sha        (LOCAL_AI_REF, default HEAD)
  --prefix DIR    where wt, wt-session and the shims go                  (LOCAL_AI_PREFIX, default ~/.local/bin)
  --src DIR       where the source tree is kept; replaced on each run    (LOCAL_AI_SRC, default ~/.local/share/local-ai-setup)
  --agents "A B"  agents to install the skill for, those found on PATH   (LOCAL_AI_AGENTS, default "claude pi codex")
  --help          this text

A flag overrides its variable, a variable overrides the default. Pin LOCAL_AI_REF to a commit for
unattended use. LOCAL_AI_TARBALL_URL replaces the download URL (tests; file:// works).

Go: go.mod names the Go version it needs. A go on PATH that is new enough is used. Otherwise the
official toolchain is downloaded (LOCAL_AI_GO_BASE, default https://dl.google.com/go), its published
sha256 is checked, and it is kept in <src>-toolchain and used for this run only.
EOF
}

# cleanup -> removes the temp directories; runs on every exit.
cleanup() {
    # LOCAL_AI_TMP and LOCAL_AI_GOTMP are set empty first thing in main and then only to a directory
    # this script made.
    if [ -n "${LOCAL_AI_TMP:-}" ]; then
        rm -rf "$LOCAL_AI_TMP"
    fi
    if [ -n "${LOCAL_AI_GOTMP:-}" ]; then
        rm -rf "$LOCAL_AI_GOTMP"
    fi
}

# detect_platform -> sets OS (darwin|linux) and ARCH (arm64|amd64), or dies naming the platform.
detect_platform() {
    local s m
    s=$(uname -s) || die "cannot run uname -s"
    m=$(uname -m) || die "cannot run uname -m"
    case "$s" in
        (Darwin) OS=darwin ;;
        (Linux) OS=linux ;;
        (*) die "unsupported platform: $s $m (macOS and Linux on arm64 or amd64 only)" ;;
    esac
    case "$m" in
        (arm64|aarch64) ARCH=arm64 ;;
        (x86_64|amd64) ARCH=amd64 ;;
        (*) die "unsupported platform: $s $m (macOS and Linux on arm64 or amd64 only)" ;;
    esac
}

# check_prereqs -> dies once, naming every missing tool of curl, tar and make. On macOS make is only
# a stub until the Command Line Tools are installed (command -v finds it, running it opens a dialog
# or fails), so macOS also needs `xcode-select -p` to succeed.
check_prereqs() {
    local missing="" t
    for t in curl tar make; do
        if ! command -v "$t" > /dev/null 2>&1; then
            missing="$missing $t"
        fi
    done
    if [ "$OS" = darwin ] && ! xcode-select -p > /dev/null 2>&1 < /dev/null; then
        missing="$missing (the Command Line Tools: run xcode-select --install)"
    fi
    if [ -n "$missing" ]; then
        die "missing required tools:$missing (install them and run again)"
    fi
}

# learn_commit TARBALL -> sets LOCAL_AI_COMMIT to the full sha of the fetched source, or leaves it
# empty. It is only stamped into the build as its identity, so a failure never fails the install.
# codeload names the tarball top directory wt-<sha> only for a commit ref; for a tag
# or a branch it is wt-<tag or branch>, and then one API call asks for the sha.
learn_commit() {
    local top sha
    LOCAL_AI_COMMIT=${LOCAL_AI_COMMIT:-}
    # A value from the environment reaches make's command line and the build stamp: anything but
    # hex digits is ignored, as if unset (never a failed install).
    case "$LOCAL_AI_COMMIT" in
        (*[!0-9a-fA-F]*) LOCAL_AI_COMMIT="" ;;
    esac
    [ -n "$LOCAL_AI_COMMIT" ] && return 0
    top=$(tar -tzf "$1" < /dev/null 2> /dev/null | awk 'NR==1 {print; exit}') || top=""
    sha=${top%%/*}
    sha=${sha##*-}
    case "$sha" in
        (*[!0-9a-f]*|"") sha="" ;;
    esac
    if [ "${#sha}" -ne 40 ]; then
        sha=""
        # A custom LOCAL_AI_TARBALL_URL (tests, mirrors) has no GitHub ref to ask about.
        if [ -z "${LOCAL_AI_TARBALL_URL:-}" ]; then
            sha=$(curl -fsSL --max-time 10 -H 'Accept: application/vnd.github.sha' \
                "https://api.github.com/repos/ohanaverse/wt/commits/$LOCAL_AI_REF" < /dev/null 2> /dev/null) || sha=""
            case "$sha" in
                (*[!0-9a-f]*|"") sha="" ;;
            esac
            [ "${#sha}" -eq 40 ] || sha=""
        fi
    fi
    LOCAL_AI_COMMIT=$sha
    return 0
}

# fetch_source -> downloads the ref's tarball and replaces LOCAL_AI_SRC with it. The download is
# untrusted data: it is extracted into a fresh empty directory, nothing in it is run, and the old
# tree is replaced only after the download and the extraction both succeeded.
fetch_source() {
    local url parent tarball extract
    url=${LOCAL_AI_TARBALL_URL:-https://codeload.github.com/ohanaverse/wt/tar.gz/$LOCAL_AI_REF}
    parent=$(dirname "$LOCAL_AI_SRC")
    mkdir -p "$parent" || die "cannot create $parent"
    LOCAL_AI_TMP=$(mktemp -d "$parent/.local-ai-install.XXXXXX") || die "cannot create a temp directory in $parent"
    tarball="$LOCAL_AI_TMP/source.tar.gz"
    extract="$LOCAL_AI_TMP/extract"

    printf 'Downloading %s\n' "$url"
    curl -fsSL --retry 3 -o "$tarball" "$url" < /dev/null || die "download failed: $url"
    # curl --retry can exit 0 with no file (a missing file:// URL), so the file must exist and be non-empty.
    [ -s "$tarball" ] || die "download failed: $url"
    learn_commit "$tarball"
    mkdir "$extract" || die "cannot create $extract"
    tar -xzf "$tarball" -C "$extract" --strip-components=1 < /dev/null \
        || die "the download is not a tar.gz of a source tree: $url"
    if [ ! -f "$extract/Makefile" ] || [ ! -f "$extract/go.mod" ]; then
        die "the download is not the wt source tree (no Makefile and go.mod): $url"
    fi

    # Never rm -rf something that is not a previous install of ours: an existing non-empty directory
    # needs the marker this script writes below, and a directory with a .git is never replaced (a
    # developer's checkout has go.mod too).
    if [ -e "$LOCAL_AI_SRC" ] || [ -L "$LOCAL_AI_SRC" ]; then
        if [ -L "$LOCAL_AI_SRC" ] || [ ! -d "$LOCAL_AI_SRC" ]; then
            die "$LOCAL_AI_SRC exists and is not a directory; choose another --src"
        fi
        if [ -e "$LOCAL_AI_SRC/.git" ] || [ -L "$LOCAL_AI_SRC/.git" ]; then
            die "$LOCAL_AI_SRC contains a .git (a checkout, not an install); choose another --src"
        fi
        if [ -n "$(ls -A "$LOCAL_AI_SRC")" ] && [ ! -f "$LOCAL_AI_SRC/$MARKER" ]; then
            die "$LOCAL_AI_SRC is not empty and has no $MARKER (not made by this installer); choose another --src"
        fi
    fi
    printf '%s\n' "$LOCAL_AI_REF" > "$extract/$MARKER" || die "cannot write $extract/$MARKER"
    rm -rf "$LOCAL_AI_SRC" || die "cannot remove the previous $LOCAL_AI_SRC"
    mv "$extract" "$LOCAL_AI_SRC" || die "cannot move the new tree to $LOCAL_AI_SRC"
}

# required_go_version -> prints the go line of the extracted go.mod (status 1 with a message if none).
required_go_version() {
    local v
    v=$(awk '/^go[ \t]/ {print $2; exit}' "$LOCAL_AI_SRC/go.mod") || v=""
    if [ -z "$v" ]; then
        printf 'install.sh: no go line in %s/go.mod\n' "$LOCAL_AI_SRC" >&2
        return 1
    fi
    printf '%s\n' "$v"
}

# go_version_ge A B -> status 0 when dotted numeric version A >= B. A version with anything but
# digits and single dots (1.26rc1, devel, empty) is less than everything.
go_version_ge() {
    local a=$1 b=$2 pa pb i n x y
    case "$a" in (""|.*|*.|*..*|*[!0-9.]*) return 1 ;; esac
    case "$b" in (""|.*|*.|*..*|*[!0-9.]*) return 1 ;; esac
    IFS=. read -r -a pa <<< "$a"
    IFS=. read -r -a pb <<< "$b"
    n=${#pa[@]}
    if [ "${#pb[@]}" -gt "$n" ]; then n=${#pb[@]}; fi
    i=0
    while [ "$i" -lt "$n" ]; do
        x=$((10#${pa[$i]:-0}))
        y=$((10#${pb[$i]:-0}))
        if [ "$x" -gt "$y" ]; then return 0; fi
        if [ "$x" -lt "$y" ]; then return 1; fi
        i=$((i + 1))
    done
    return 0
}

# go_version_of GO -> prints the version GO reports ("1.26.7"), or nothing when it is not runnable.
go_version_of() {
    local v
    # GOROOT unset: a stale one from the user's environment must not change what the probe sees.
    v=$(unset GOROOT; GOTOOLCHAIN=local "$1" version < /dev/null 2> /dev/null | awk '{print $3}' | sed 's/^go//') || v=""
    printf '%s\n' "$v"
}

# sha256_of FILE -> prints the hex sha256 of FILE, with sha256sum or shasum -a 256, whichever exists.
sha256_of() {
    local d
    if command -v sha256sum > /dev/null 2>&1; then
        d=$(sha256sum "$1" < /dev/null) || return 1
    elif command -v shasum > /dev/null 2>&1; then
        d=$(shasum -a 256 "$1" < /dev/null) || return 1
    else
        printf 'install.sh: neither sha256sum nor shasum is installed, so the Go download cannot be verified\n' >&2
        return 1
    fi
    printf '%s\n' "${d%% *}"
}

# fetch_go NEED TC -> downloads Go NEED for this OS/ARCH, checks its published sha256, and only then
# puts it at TC (so TC/go/bin/go exists). The download is untrusted until the digest matches: it is
# extracted into a temp directory beside TC and moved into place after the check, so a failure leaves
# no TC behind.
fetch_go() {
    local need=$1 tc=$2 base file parent want got
    # Go 1.21 and later name a release go1.N.P: a two-part go line (go 1.26) means go1.26.0.
    case "$need" in
        (*.*.*) ;;
        (*) need=$need.0 ;;
    esac
    base=${LOCAL_AI_GO_BASE:-https://dl.google.com/go}
    file="go$need.$OS-$ARCH.tar.gz"
    parent=$(dirname "$tc")
    mkdir -p "$parent" || die "cannot create $parent"
    LOCAL_AI_GOTMP=$(mktemp -d "$parent/.local-ai-go.XXXXXX") || die "cannot create a temp directory in $parent"

    printf 'Downloading Go %s for %s/%s from %s\n' "$need" "$OS" "$ARCH" "$base"
    curl -fsSL --retry 3 -o "$LOCAL_AI_GOTMP/$file" "$base/$file" < /dev/null || die "Go download failed: $base/$file"
    [ -s "$LOCAL_AI_GOTMP/$file" ] || die "Go download failed: $base/$file"
    curl -fsSL --retry 3 -o "$LOCAL_AI_GOTMP/$file.sha256" "$base/$file.sha256" < /dev/null || die "Go checksum download failed: $base/$file.sha256"
    [ -s "$LOCAL_AI_GOTMP/$file.sha256" ] || die "Go checksum download failed: $base/$file.sha256"
    # The .sha256 file is the bare hex digest (a "digest  name" line is accepted too).
    want=$(awk '{print tolower($1); exit}' "$LOCAL_AI_GOTMP/$file.sha256") || want=""
    case "$want" in
        (*[!0-9a-f]*|"") die "the Go checksum file $base/$file.sha256 does not hold a sha256 digest" ;;
    esac
    if [ "${#want}" -ne 64 ]; then
        die "the Go checksum file $base/$file.sha256 does not hold a sha256 digest"
    fi
    got=$(sha256_of "$LOCAL_AI_GOTMP/$file") || die "cannot compute the sha256 of the Go download"
    if [ "$got" != "$want" ]; then
        die "Go download checksum mismatch for $file (published $want, downloaded $got); not installed"
    fi

    mkdir "$LOCAL_AI_GOTMP/extract" || die "cannot create $LOCAL_AI_GOTMP/extract"
    tar -xzf "$LOCAL_AI_GOTMP/$file" -C "$LOCAL_AI_GOTMP/extract" < /dev/null || die "cannot extract the Go download $file"
    if [ ! -x "$LOCAL_AI_GOTMP/extract/go/bin/go" ]; then
        die "the Go download $file has no go/bin/go"
    fi
    got=$(go_version_of "$LOCAL_AI_GOTMP/extract/go/bin/go")
    if ! go_version_ge "$got" "$need"; then
        die "the Go download $file reports version ${got:-none}, not $need"
    fi
    # Replace only a toolchain this function made: one with a go/bin/go, never a stranger's directory.
    if [ -e "$tc" ] || [ -L "$tc" ]; then
        if [ -L "$tc" ] || [ ! -x "$tc/go/bin/go" ]; then
            die "$tc exists and is not a Go toolchain made by this installer; remove it or choose another --src"
        fi
        rm -rf "$tc" || die "cannot remove the old $tc"
    fi
    mv "$LOCAL_AI_GOTMP/extract" "$tc" || die "cannot move the Go toolchain to $tc"
}

# ensure_go -> go on PATH at least the version go.mod requires. A go on PATH that is new enough
# is used; otherwise the official toolchain lives beside the source tree (SRC-toolchain) and is put
# first on PATH for this run only. Nothing is written to a profile or exported to the user's shell.
ensure_go() {
    local need have="" tc
    need=$(required_go_version) || die "cannot read the required Go version"
    if command -v go > /dev/null 2>&1; then
        have=$(go_version_of go)
    fi
    if [ -n "$have" ] && go_version_ge "$have" "$need"; then
        return 0
    fi
    tc="${LOCAL_AI_SRC}-toolchain"
    have=""
    if [ -x "$tc/go/bin/go" ] && [ ! -L "$tc" ]; then
        have=$(go_version_of "$tc/go/bin/go")
    fi
    if [ -z "$have" ] || ! go_version_ge "$have" "$need"; then
        fetch_go "$need" "$tc"
    fi
    # The toolchain in use owns its own GOROOT: an inherited one (say /usr/local/go of an older Go) would
    # make the new go build with the old tree's compiler and standard library.
    GOROOT="$tc/go"
    PATH="$tc/go/bin:$PATH"
    export GOROOT
    export PATH
}

# run_make -> make install-client in the source tree: GOTOOLCHAIN=local so go never downloads one.
# Go's module and build caches go to <src>-cache, a sibling of the source tree (never inside it or
# <src>-toolchain, which are replaced), so the build writes nothing under HOME but what we name.
# -modcacherw keeps the module cache deletable with a plain rm -rf. This script never removes it.
run_make() {
    LOCAL_AI_CACHE="${LOCAL_AI_SRC}-cache"
    mkdir -p "$LOCAL_AI_CACHE/mod" "$LOCAL_AI_CACHE/build" || die "cannot create $LOCAL_AI_CACHE"
    GOTOOLCHAIN=local
    GOMODCACHE="$LOCAL_AI_CACHE/mod"
    GOCACHE="$LOCAL_AI_CACHE/build"
    GOFLAGS="${GOFLAGS:+$GOFLAGS }-modcacherw"
    export GOTOOLCHAIN GOMODCACHE GOCACHE GOFLAGS
    make -C "$LOCAL_AI_SRC" install-client LOCAL_AI_COMMIT="$LOCAL_AI_COMMIT" LOCAL_AI_REF="$LOCAL_AI_REF" PREFIX="$LOCAL_AI_PREFIX" AGENTS="$LOCAL_AI_AGENTS" < /dev/null \
        || die "make install-client failed (see the output above)"
}

# report -> what was installed where, a PATH warning, the next steps.
report() {
    printf '\n'
    if [ -e "$LOCAL_AI_PREFIX/wt-model" ]; then
        printf 'Note: %s/wt-model was not updated by this installer; on a model host rebuild it with make install in a checkout.\n\n' "$LOCAL_AI_PREFIX"
    fi
    printf 'Installed the wt client (%s/%s) from %s:\n' "$OS" "$ARCH" "$LOCAL_AI_REF"
    printf '  commands:  wt, wt-session and the *-wt shims in %s\n' "$LOCAL_AI_PREFIX"
    printf '  skills:    wt-repo-cleanup and wt-manage-slot-profiles for each of "%s" found on PATH (see the make output above)\n' "$LOCAL_AI_AGENTS"
    printf '  source:    %s (replaced on each run)\n' "$LOCAL_AI_SRC"
    case ":$PATH:" in
        (*":$LOCAL_AI_PREFIX:"*) ;;
        (*)
            printf '\nWarning: %s is not on your PATH. Add it in your shell profile, for example:\n' "$LOCAL_AI_PREFIX"
            # shellcheck disable=SC2016 # the $PATH is for the user to paste, not to expand here
            printf '  export PATH="%s:$PATH"\n' "$LOCAL_AI_PREFIX"
            ;;
    esac
    printf '\nNext steps for a session machine:\n'
    printf '  1. Run: wt config   and pick the Mode tab'"'"'s "remote".\n'
    printf '  2. Import the model server'"'"'s token: on the model host run  wt-model token copy-to --url http://<host>:8787 <this machine>\n'
    printf '     (add --remote-wt %s/wt: ssh'"'"'s non-login PATH on this machine may not include %s)\n' "$LOCAL_AI_PREFIX" "$LOCAL_AI_PREFIX"
    printf '     or copy the host'"'"'s token file to ~/.config/agent-wt/remote-model-server.token (mode 0600).\n'
    printf '     Guide: https://github.com/ohanaverse/wt/blob/%s/docs/deployment.md\n' "$LOCAL_AI_REF"
}

# abs_path P -> P made absolute against the current directory, trailing slashes dropped.
abs_path() {
    local p=$1
    case "$p" in
        (/*) ;;
        (*) p="$PWD/$p" ;;
    esac
    while [ "${#p}" -gt 1 ] && [ "${p%/}" != "$p" ]; do
        p=${p%/}
    done
    printf '%s\n' "$p"
}

main() {
    local a
    set -eu
    # Set before the trap: cleanup removes this directory, so an inherited value must never reach it.
    LOCAL_AI_TMP=""
    LOCAL_AI_GOTMP=""
    MARKER=.local-ai-install
    trap cleanup EXIT
    trap 'exit 1' INT TERM HUP

    if [ -z "${HOME:-}" ]; then
        die "HOME is not set"
    fi
    LOCAL_AI_REF=${LOCAL_AI_REF:-HEAD}
    LOCAL_AI_PREFIX=${LOCAL_AI_PREFIX:-$HOME/.local/bin}
    LOCAL_AI_SRC=${LOCAL_AI_SRC:-$HOME/.local/share/local-ai-setup}
    LOCAL_AI_AGENTS=${LOCAL_AI_AGENTS:-claude pi codex}
    while [ $# -gt 0 ]; do
        case "$1" in
            (--help|-h) usage; exit 0 ;;
            (--ref|--prefix|--src|--agents)
                if [ $# -lt 2 ]; then die "$1 needs a value (see --help)"; fi
                case "$2" in (--*) die "$1 needs a value, got the option $2 (see --help)" ;; esac
                case "$1" in
                    (--ref) LOCAL_AI_REF=$2 ;;
                    (--prefix) LOCAL_AI_PREFIX=$2 ;;
                    (--src) LOCAL_AI_SRC=$2 ;;
                    (--agents) LOCAL_AI_AGENTS=$2 ;;
                esac
                shift 2
                ;;
            (--ref=*) LOCAL_AI_REF=${1#--ref=}; shift ;;
            (--prefix=*) LOCAL_AI_PREFIX=${1#--prefix=}; shift ;;
            (--src=*) LOCAL_AI_SRC=${1#--src=}; shift ;;
            (--agents=*) LOCAL_AI_AGENTS=${1#--agents=}; shift ;;
            (*) die "unknown option: $1 (see --help)" ;;
        esac
    done
    for a in $LOCAL_AI_AGENTS; do
        case "$a" in
            (claude|pi|codex) ;;
            (*) die "unknown agent '$a' in --agents/LOCAL_AI_AGENTS (allowed: claude pi codex)" ;;
        esac
    done
    LOCAL_AI_PREFIX=$(abs_path "$LOCAL_AI_PREFIX")
    LOCAL_AI_SRC=$(abs_path "$LOCAL_AI_SRC")
    case "$LOCAL_AI_SRC" in
        (/|"$HOME"|"$LOCAL_AI_PREFIX") die "refusing to use $LOCAL_AI_SRC as the source directory" ;;
    esac

    detect_platform
    check_prereqs
    fetch_source
    ensure_go
    run_make
    report
}

{ main "$@"; }
