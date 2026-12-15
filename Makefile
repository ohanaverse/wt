.PHONY: help build build-client install install-client uninstall check lint format format-check go-format-check single-p print-single-p-pkgs test test-agents clean

help:                   # Show available targets
	@echo "Available targets:"
	@echo "  build     - Build bin/wt-session, bin/wt (the same binary, a copy) and bin/wt-model"
	@echo "  install   - Copy bin/* (wt, wt-session, wt-model and the shims) to ~/.local/bin/"
	@echo "  build-client   - Build bin/wt-session and bin/wt only (no wt-model)"
	@echo "  install-client - Build the client, then copy wt, wt-session and the shims to BINDIR (default ~/.local/bin/); never wt-model"
	@echo "  uninstall - Remove installed scripts from ~/.local/bin/"
	@echo "  lint      - Run shellcheck on bin/*-wt and scripts/agents-smoke.sh"
	@echo "  format    - Run shfmt on bin/*-wt and scripts/agents-smoke.sh, and gofmt on the Go tree"
	@echo "  format-check - Check shfmt formatting on bin/*-wt and scripts/agents-smoke.sh"
	@echo "  go-format-check - Check gofmt formatting of the Go tree"
	@echo "  single-p      - One-P pass over the goroutine-sensitive packages (test-all and bin/go-test-sharded run this)"
	@echo "  print-single-p-pkgs - Print the one-P package list (bin/go-test-sharded reads it)"
	@echo "  check     - Run lint + format-check + go-format-check"
	@echo "  test      - Run smoke tests"
	@echo "  test-agents - Live agent smoke tests, gateway mode only (needs WT_MODEL_URL and WT_MODEL_TOKEN_FILE)"
	@echo "  clean     - Remove build artifacts"

BINDIR := $(HOME)/.local/bin
SRCDIR := bin

# Build identity stamped into every binary (internal/buildinfo). Every git call
# tolerates no .git (a tarball build): then LOCAL_AI_COMMIT, from install.sh,
# stands in, and with neither the binary reports "unknown".
BUILDINFO := github.com/ohanaverse/local-ai-setup/wt/internal/buildinfo
# git is trusted only when wt/'s own repository holds it (its toplevel is wt/'s parent): a
# tarball unpacked inside another repository (HOME as a dotfiles repo) must not take that
# repository's describe, commit or root.
GIT_ROOT := $(shell top=$$(git rev-parse --show-toplevel 2>/dev/null) && [ "$$top" = "$$(cd .. && pwd -P)" ] && printf '%s' "$$top" || true)
# Both paths abbreviate a commit to 12 characters (git describe's g<sha> and LOCAL_AI_COMMIT's prefix).
GIT_DESCRIBE := $(if $(GIT_ROOT),$(shell git describe --tags --always --dirty --abbrev=12 2>/dev/null || true))
GIT_COMMIT := $(if $(GIT_ROOT),$(shell git rev-parse HEAD 2>/dev/null || true))
BUILD_VERSION := $(or $(GIT_DESCRIBE),$(shell printf '%.12s' '$(LOCAL_AI_COMMIT)'))
BUILD_COMMIT := $(or $(GIT_COMMIT),$(LOCAL_AI_COMMIT))
BUILD_DATE := $(shell date -u +%Y-%m-%d)
# go splits -ldflags on spaces, so each -X value is single-quoted (a path with a space survives);
# a value holding a single quote is left out of the stamp. The flags travel in the environment
# ("$$WT_LDFLAGS" in the recipes) so the shell never re-reads them. xflag takes the variable's
# NAME and expands it inside, so a value holding a comma is not cut at it by $(call).
SQ := '
xflag = $(if $(findstring $(SQ),$($(2))),,-X $(SQ)$(BUILDINFO).$(1)=$($(2))$(SQ))
export WT_LDFLAGS := $(call xflag,Version,BUILD_VERSION) $(call xflag,Commit,BUILD_COMMIT) \
	$(call xflag,Built,BUILD_DATE) $(call xflag,Ref,LOCAL_AI_REF)
# RepoRoot is stamped only by `build` (make install / install-all): `wt update` on such a build
# updates from its checkout. A client (`build-client`: make install-client, install.sh) carries
# none, so it updates by re-running install.sh into the directory it runs from, never with a
# whole-machine install-all.
# The stamp names the primary checkout (the parent of the shared .git directory), not a linked
# worktree: this repo works in .worktrees/, and a stamped worktree is gone once its PR merges,
# which would leave `wt update` and `wt-model update` with no checkout. Empty (no stamp) when the
# shared git directory is not named .git (a bare repository).
STAMP_ROOT := $(if $(GIT_ROOT),$(shell c=$$(git rev-parse --path-format=absolute --git-common-dir 2>/dev/null) && [ "$$(basename "$$c")" = .git ] && dirname "$$c" || true))
export WT_LDFLAGS_ROOT := $(call xflag,RepoRoot,STAMP_ROOT)

build:                  # Build wt-session, wt (a copy of it) and wt-model
	@echo "Building wt-session, wt and wt-model..."
	go build -ldflags "$$WT_LDFLAGS $$WT_LDFLAGS_ROOT" -o bin/wt-session ./cmd/wt-session
	cp bin/wt-session bin/wt
	go build -ldflags "$$WT_LDFLAGS $$WT_LDFLAGS_ROOT" -o bin/wt-model ./cmd/wt-model
ifeq ($(shell uname -s),Darwin)
	@# Re-seal the ad-hoc code signature so AMFI doesn't SIGKILL the binary
	@# on launch (a stale/drifted linker signature is rejected with
	@# "Taskgated Invalid Signature"; a fresh codesign regenerates the seal).
	@codesign --force --sign - bin/wt-session
	@codesign --force --sign - bin/wt
	@codesign --force --sign - bin/wt-model
endif
	@echo "Built bin/wt-session, bin/wt (the same binary) and bin/wt-model"

install: build          # Build then install scripts to ~/.local/bin/
	mkdir -p "$(BINDIR)"
	@# Remove before copying, as install-client does: `wt update` runs this from the
	@# installed binary, and rewriting a running executable in place gets the process
	@# killed (AMFI on macOS) or fails with "Text file busy" (Linux). A new inode avoids both.
	@for f in $(SRCDIR)/*; do \
		f=$$(basename "$$f"); \
		rm -f "$(BINDIR)/$$f" || exit 1; \
		cp "$(SRCDIR)/$$f" "$(BINDIR)/$$f" || exit 1; \
	done
	chmod +x $(BINDIR)/*-wt
ifeq ($(shell uname -s),Darwin)
	@# The cp above leaves the copied binary with a signature AMFI rejects
	@# ("Taskgated Invalid Signature"), SIGKILLing it on launch (exit 137)
	@# even though the source bin/wt-session and bin/wt were re-sealed at build time. A conditional
	@# `codesign -v` check is NOT enough: the copy can be structurally valid to
	@# codesign yet still rejected by AMFI, so always force re-seal. The cost is
	@# one codesign syscall per install.
	@codesign --force --sign - $(BINDIR)/wt-session
	@codesign --force --sign - $(BINDIR)/wt
	@codesign --force --sign - $(BINDIR)/wt-model
endif
	@echo "Installed wt scripts to $(BINDIR)"

build-client:           # Build wt-session and wt (a copy of it); never wt-model
	@echo "Building wt-session and wt..."
	go build -ldflags "$$WT_LDFLAGS" -o bin/wt-session ./cmd/wt-session
	cp bin/wt-session bin/wt
ifeq ($(shell uname -s),Darwin)
	@# Same re-seal as `build`: AMFI rejects a stale linker signature.
	@codesign --force --sign - bin/wt-session
	@codesign --force --sign - bin/wt
endif
	@echo "Built bin/wt-session and bin/wt (the same binary)"

install-client: build-client # Install wt, wt-session and the *-wt shims to BINDIR (never wt-model)
	mkdir -p "$(BINDIR)"
	@# Removing before copying is deliberate: cp over a running executable fails on
	@# Linux (Text file busy), and a read-only installed copy also refuses an overwrite.
	@for f in wt wt-session $(SRCDIR)/*-wt; do \
		f=$$(basename "$$f"); \
		rm -f "$(BINDIR)/$$f" || exit 1; \
		cp "$(SRCDIR)/$$f" "$(BINDIR)/$$f" || exit 1; \
	done
	chmod +x "$(BINDIR)"/*-wt
ifeq ($(shell uname -s),Darwin)
	@# Re-seal the copies, as `install` does: a copied signature can be rejected by AMFI.
	@codesign --force --sign - "$(BINDIR)/wt-session"
	@codesign --force --sign - "$(BINDIR)/wt"
endif
	@echo "Installed the wt client to $(BINDIR)"

uninstall:              # Remove installed scripts from ~/.local/bin/
	rm -f $(BINDIR)/*-wt $(BINDIR)/wt-session $(BINDIR)/wt $(BINDIR)/wt-model
	@echo "Uninstalled wt scripts from $(BINDIR)"

lint:                   # Run shellcheck
	@command -v shellcheck >/dev/null 2>&1 || { echo "shellcheck not found. Install with: brew install shellcheck"; exit 1; }
	@echo "Running shellcheck..."
	shellcheck $(SRCDIR)/*-wt scripts/agents-smoke.sh
	@echo "Lint passed."

format:                 # Run shfmt and gofmt (write changes)
	@command -v shfmt >/dev/null 2>&1 || { echo "shfmt not installed, skipping format"; exit 0; }
	shfmt -w -i 2 -ci $(SRCDIR)/*-wt scripts/agents-smoke.sh
	gofmt -w .

format-check:           # Check formatting without modifying
	@command -v shfmt >/dev/null 2>&1 || { echo "shfmt not installed, skipping format check"; exit 0; }
	shfmt -d -i 2 -ci $(SRCDIR)/*-wt scripts/agents-smoke.sh

go-format-check:        # Fail if any Go file is not gofmt-clean
	@unformatted=$$(gofmt -l .) || { echo "gofmt failed (is it installed and on PATH?)"; exit 1; }; \
	if [ -n "$$unformatted" ]; then \
		echo "gofmt: these files need formatting (run 'make format'):"; \
		echo "$$unformatted"; \
		exit 1; \
	fi

# The goroutine-sensitive packages, for the one-P pass. This variable is the
# list's one home: `make single-p`, test-all and bin/go-test-sharded (through
# print-single-p-pkgs) all read it. TestEveryGoroutineWaitingPackageIsInTheSingleP
# in internal/gitenv enforces it: a package whose tests start a goroutine,
# call time.Sleep or receive from time.After must be here, or the test fails.
SINGLE_P_PKGS := ./cmd/wt-session ./internal/tui ./internal/removal ./internal/lifecycle ./internal/sessioneditor ./internal/modeleditor ./internal/config ./internal/litellm ./internal/cloudsync ./internal/localmodels ./internal/profiles ./internal/sessionclaim ./internal/smoke ./internal/spend ./internal/survey ./internal/usage ./internal/cleanup ./internal/modelserver ./internal/modeljobs ./internal/modelgateway ./internal/sessionreg ./internal/modelclient ./internal/modelsetup ./internal/modelmode ./cmd/wt-model ./internal/agents ./internal/claudelogin ./internal/cli ./internal/modelping ./internal/servestate ./internal/scores ./internal/tokenfile

# -count=1 is load-bearing: `go test`'s cache does not account for
# GOMAXPROCS (verified — a single-core run after a parallel one reports
# "(cached)"), and setup-go restores that cache across jobs and runs, so
# without it the single-p pass replays the multi-P run from cache and
# guards nothing.
single-p:               # Run the goroutine-sensitive packages on one P
	GOMAXPROCS=1 go test -timeout 20m -p 3 -count=1 $(SINGLE_P_PKGS)

print-single-p-pkgs:    # Print the one-P package list (read by bin/go-test-sharded)
	@echo $(SINGLE_P_PKGS)

test-agents:            # Run live agent smoke tests (gateway mode)
	@command -v wt >/dev/null 2>&1 || { echo "wt not on PATH; ensure ~/.local/bin is in PATH or run: make install"; exit 1; }
	@scripts/agents-smoke.sh $(ARGS)

check:                  # Run all quality checks
	@echo "Running lint..."
	$(MAKE) lint
	@echo "Running format check..."
	$(MAKE) format-check
	@echo "Running Go format check..."
	$(MAKE) go-format-check

test:                   # Run smoke tests
	@echo "Smoke testing launcher flags..."
	@for launcher in agy-wt claude-wt codex-wt copilot-wt opencode-wt pi-wt shell-wt; do \
		echo "Testing $$launcher --help..."; \
		$(BINDIR)/$$launcher --help >/dev/null 2>&1 || echo "  $$launcher --help: skipped (agent may not be installed)"; \
	done
	@echo "Smoke testing wt config..."
	@echo "Testing wt config --help..."; \
	$(BINDIR)/wt config --help >/dev/null || { echo "  wt config --help: FAILED"; exit 1; }; \
	echo "Testing wt config theme list..."; \
	$(BINDIR)/wt config theme list >/dev/null || { echo "  wt config theme list: FAILED"; exit 1; }; \
	echo "Testing wt config path..."; \
	$(BINDIR)/wt config path >/dev/null || { echo "  wt config path: FAILED"; exit 1; }; \
	echo "wt config smoke tests passed."
	@echo "Smoke testing wt-model..."
	@echo "Testing wt-model --help..."; \
	$(BINDIR)/wt-model --help >/dev/null || { echo "  wt-model --help: FAILED"; exit 1; }; \
	echo "Testing wt-model setup --help..."; \
	$(BINDIR)/wt-model setup --help >/dev/null || { echo "  wt-model setup --help: FAILED"; exit 1; }; \
	echo "Testing wt-model model --help..."; \
	$(BINDIR)/wt-model model --help >/dev/null || { echo "  wt-model model --help: FAILED"; exit 1; }; \
	echo "wt-model smoke tests passed."
	@echo "All tests complete."

clean:                  # Remove build artifacts
	rm -f bin/wt-session bin/wt bin/wt-model
	find . -type f -name "*.test" -delete 2>/dev/null || true