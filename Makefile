.PHONY: help build build-client install install-client install-all install-skills install-skill-claude install-skill-pi install-skill-codex uninstall uninstall-skills uninstall-skill-claude uninstall-skill-pi uninstall-skill-codex check lint lint-shell lint-skills check-links format format-check go-format-check single-p print-single-p-pkgs test test-all test-smoke test-agents test-go-sharded test-install-skills test-install-client test-install-sh test-gitea-workflow pre-pr clean

.DEFAULT_GOAL := help

help: ## List the targets (the default)
	@awk -F':.*## ' '/^[a-zA-Z_-]+:.*## /{printf "  %-24s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

BINDIR := $(HOME)/.local/bin
SRCDIR := bin

# Build identity stamped into every binary (internal/buildinfo). Every git call
# tolerates no .git (a tarball build): then LOCAL_AI_COMMIT, from install.sh,
# stands in, and with neither the binary reports "unknown".
BUILDINFO := github.com/ohanaverse/wt/internal/buildinfo
# git is trusted only when this repository itself holds it (its toplevel is this directory): a
# tarball unpacked inside another repository (HOME as a dotfiles repo) must not take that
# repository's describe, commit or root.
GIT_ROOT := $(shell top=$$(git rev-parse --show-toplevel 2>/dev/null) && [ "$$top" = "$$(pwd -P)" ] && printf '%s' "$$top" || true)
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

build: ## Build bin/wt-session, bin/wt (the same binary, a copy) and bin/wt-model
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

install: build ## Build, then copy bin/* (wt, wt-session, wt-model and the *-wt shims) to BINDIR (default ~/.local/bin)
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

build-client: ## Build bin/wt-session and bin/wt only (no wt-model)
	@echo "Building wt-session and wt..."
	go build -ldflags "$$WT_LDFLAGS" -o bin/wt-session ./cmd/wt-session
	cp bin/wt-session bin/wt
ifeq ($(shell uname -s),Darwin)
	@# Same re-seal as `build`: AMFI rejects a stale linker signature.
	@codesign --force --sign - bin/wt-session
	@codesign --force --sign - bin/wt
endif
	@echo "Built bin/wt-session and bin/wt (the same binary)"

install-client: build-client ## Install wt, wt-session and the *-wt shims to PREFIX (default ~/.local/bin) plus the skill for AGENTS found on PATH; never wt-model
	@$(MAKE) --no-print-directory install-binaries-client BINDIR="$(PREFIX)"
	@$(MAKE) --no-print-directory install-skills AGENTS="$(AGENTS)"

.PHONY: install-binaries-client
install-binaries-client:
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

uninstall: ## Remove the installed wt, wt-session, wt-model and *-wt shims from BINDIR
	rm -f $(BINDIR)/*-wt $(BINDIR)/wt-session $(BINDIR)/wt $(BINDIR)/wt-model
	@echo "Uninstalled wt scripts from $(BINDIR)"

# wt-repo-cleanup and wt-manage-slot-profiles are the skills meant to run outside a wt checkout
# (cleanup in any repo, slot profiles on the model host), so they are installed globally for each
# agent host. The other wt-* skills are repo-local. Each install replaces the old repo-cleanup
# copy (from the retired standalone repo) and any earlier copy of an installed skill.
SKILLS := wt-repo-cleanup wt-manage-slot-profiles

# PREFIX is where `install-client` puts the binaries; AGENTS the skill hosts. Both are read from
# the command line only: a PREFIX or AGENTS exported in the environment (common names) must not
# redirect the install or change which agents `make install-all` writes skills for.
ifneq ($(origin PREFIX),command line)
PREFIX := $(HOME)/.local/bin
endif
ifneq ($(origin AGENTS),command line)
AGENTS := claude pi codex
endif

install-skill-claude: ## Install the wt skills ($(SKILLS)) for Claude Code (.claude/skills)
	@rm -rf $(HOME)/.claude/skills/repo-cleanup
	@for s in $(SKILLS); do \
		rm -rf $(HOME)/.claude/skills/$$s || exit 1; \
		mkdir -p $(HOME)/.claude/skills/$$s || exit 1; \
		cp .claude/skills/$$s/SKILL.md $(HOME)/.claude/skills/$$s/SKILL.md || exit 1; \
		echo "installed $$s -> $(HOME)/.claude/skills/$$s"; \
	done

install-skill-pi: ## Install the wt skills ($(SKILLS)) for Pi (.agents/skills)
	@rm -rf $(HOME)/.agents/skills/repo-cleanup
	@for s in $(SKILLS); do \
		rm -rf $(HOME)/.agents/skills/$$s || exit 1; \
		mkdir -p $(HOME)/.agents/skills/$$s || exit 1; \
		cp .claude/skills/$$s/SKILL.md $(HOME)/.agents/skills/$$s/SKILL.md || exit 1; \
		echo "installed $$s -> $(HOME)/.agents/skills/$$s"; \
	done

install-skill-codex: ## Install the wt skills ($(SKILLS)) for Codex (.codex/skills)
	@rm -rf $(HOME)/.codex/skills/repo-cleanup
	@for s in $(SKILLS); do \
		rm -rf $(HOME)/.codex/skills/$$s || exit 1; \
		mkdir -p $(HOME)/.codex/skills/$$s || exit 1; \
		cp .claude/skills/$$s/SKILL.md $(HOME)/.codex/skills/$$s/SKILL.md || exit 1; \
		echo "installed $$s -> $(HOME)/.codex/skills/$$s"; \
	done

install-skills: ## Install the wt skills for each of AGENTS (default claude, pi and codex) found on PATH
	@installed=""; skipped=""; \
	for a in $(AGENTS); do \
		if command -v $$a > /dev/null 2>&1; then \
			$(MAKE) --no-print-directory install-skill-$$a || exit 1; \
			installed="$$installed $$a"; \
		else \
			echo "skipped $$a: not on PATH"; skipped="$$skipped $$a"; \
		fi; \
	done; \
	echo "skills: installed:$${installed:- none}; skipped:$${skipped:- none}"

# One command for the whole machine: the binaries, then the skill for each agent whose command is
# on PATH (the test wt itself uses to launch an agent). An absent agent is skipped, not an error.
install-all: install ## Install everything: make install, then the wt skills for each of claude, pi, codex on PATH
	@$(MAKE) --no-print-directory install-skills
	@echo "next: this installs no model server. On a machine that serves models, run 'wt-model setup' (Setup tab: choose local, then a); a session machine uses 'wt config' (Mode tab)."

uninstall-skill-claude: ## Remove the wt skills from Claude Code
	@for s in $(SKILLS); do rm -rf $(HOME)/.claude/skills/$$s; done

uninstall-skill-pi: ## Remove the wt skills from Pi
	@for s in $(SKILLS); do rm -rf $(HOME)/.agents/skills/$$s; done

uninstall-skill-codex: ## Remove the wt skills from Codex
	@for s in $(SKILLS); do rm -rf $(HOME)/.codex/skills/$$s; done

# Removal ignores PATH: an agent uninstalled since the install still has its copy to clean up.
uninstall-skills: uninstall-skill-claude uninstall-skill-pi uninstall-skill-codex ## Remove the wt skills from claude, pi and codex, whether or not they are on PATH
	@echo "removed $(SKILLS) from claude, pi and codex"

SHELL_SCRIPTS := \
	scripts/lib/update-common.sh \
	scripts/check-config-dirs-untouched \
	scripts/pre-pr \
	scripts/test-install-skills \
	scripts/test-install-client \
	scripts/test-install-sh \
	scripts/test-gitea-workflow \
	scripts/test-test-gitea-workflow \
	scripts/update/wt \
	scripts/agents-smoke.sh \
	install.sh \
	$(wildcard $(SRCDIR)/*-wt)

lint: lint-shell lint-skills check-links ## Run lint-shell, lint-skills and check-links

# bash -n over every shell script, shellcheck (error severity) over all of them, and the full
# shellcheck over the *-wt shims and agents-smoke.sh.
lint-shell: ## bash -n and shellcheck over the shell scripts
	@for f in $(SHELL_SCRIPTS); do \
		echo "bash -n $$f"; \
		bash -n "$$f" || exit 1; \
	done
	@command -v shellcheck >/dev/null 2>&1 || { echo "shellcheck not found. Install with: brew install shellcheck"; exit 1; }
	shellcheck --severity=error $(SHELL_SCRIPTS)
	shellcheck $(SRCDIR)/*-wt scripts/agents-smoke.sh
	@echo "Lint passed."

# Every skill is named wt-<dir>: the directory name equals the frontmatter name, which starts with wt-.
lint-skills: ## Check every skill is named wt-<dir>
	@n=0; for f in .claude/skills/*/SKILL.md; do \
		dir=$$(basename "$$(dirname "$$f")"); \
		name=$$(sed -n 's/^name: *//p' "$$f" | head -1); \
		case "$$name" in wt-*) ;; *) echo "FAIL: $$f: name '$$name' lacks the wt- prefix"; exit 1;; esac; \
		[ "$$name" = "$$dir" ] || { echo "FAIL: $$f: name '$$name' differs from directory '$$dir'"; exit 1; }; \
		n=$$((n+1)); \
	done; echo "  OK: $$n skills named wt-<dir>"

check-links: ## Validate repo-relative links in tracked *.md
	@scripts/check-links

format: ## Run shfmt and gofmt (write changes)
	@command -v shfmt >/dev/null 2>&1 || { echo "shfmt not installed, skipping format"; exit 0; }
	shfmt -w -i 2 -ci $(SRCDIR)/*-wt scripts/agents-smoke.sh
	gofmt -w .

format-check: ## Check shell formatting without modifying
	@command -v shfmt >/dev/null 2>&1 || { echo "shfmt not installed, skipping format check"; exit 0; }
	shfmt -d -i 2 -ci $(SRCDIR)/*-wt scripts/agents-smoke.sh

go-format-check: ## Fail if any Go file is not gofmt-clean
	@unformatted=$$(gofmt -l .) || { echo "gofmt failed (is it installed and on PATH?)"; exit 1; }; \
	if [ -n "$$unformatted" ]; then \
		echo "gofmt: these files need formatting (run 'make format'):"; \
		echo "$$unformatted"; \
		exit 1; \
	fi

# The goroutine-sensitive packages, for the one-P pass. This variable is the
# list's one home: `make single-p`, test-all and scripts/go-test-sharded (through
# print-single-p-pkgs) all read it. TestEveryGoroutineWaitingPackageIsInTheSingleP
# in internal/gitenv enforces it: a package whose tests start a goroutine,
# call time.Sleep or receive from time.After must be here, or the test fails.
SINGLE_P_PKGS := ./cmd/wt-session ./internal/tui ./internal/removal ./internal/lifecycle ./internal/sessioneditor ./internal/modeleditor ./internal/config ./internal/litellm ./internal/cloudsync ./internal/localmodels ./internal/profiles ./internal/sessionclaim ./internal/smoke ./internal/spend ./internal/survey ./internal/usage ./internal/cleanup ./internal/modelserver ./internal/modeljobs ./internal/modelgateway ./internal/sessionreg ./internal/modelclient ./internal/modelsetup ./internal/modelmode ./cmd/wt-model ./internal/agents ./internal/claudelogin ./internal/cli ./internal/modelping ./internal/servestate ./internal/scores ./internal/tokenfile

# -count=1 is load-bearing: `go test`'s cache does not account for
# GOMAXPROCS (verified — a single-core run after a parallel one reports
# "(cached)"), and setup-go restores that cache across jobs and runs, so
# without it the single-p pass replays the multi-P run from cache and
# guards nothing.
single-p: ## One-P pass over the goroutine-sensitive packages (test-all and scripts/go-test-sharded run this)
	GOMAXPROCS=1 go test -timeout 20m -p 3 -count=1 $(SINGLE_P_PKGS)

print-single-p-pkgs: ## Print the one-P package list (read by scripts/go-test-sharded)
	@echo $(SINGLE_P_PKGS)

test-agents: ## Live agent smoke tests, gateway mode only (needs WT_MODEL_URL and WT_MODEL_TOKEN_FILE)
	@command -v wt >/dev/null 2>&1 || { echo "wt not on PATH; ensure ~/.local/bin is in PATH or run: make install"; exit 1; }
	@scripts/agents-smoke.sh $(ARGS)

check: ## Run lint + format-check + go-format-check
	@echo "Running lint..."
	$(MAKE) lint
	@echo "Running format check..."
	$(MAKE) format-check
	@echo "Running Go format check..."
	$(MAKE) go-format-check

test: ## go build, go vet, go test ./... and the one-P pass
	go build ./... && go vet ./...
	go test -timeout 30m -count=1 ./...
	$(MAKE) single-p

test-all: lint ## Everything one stage after another: lint, the install and workflow tests, the sharded-runner tests, test
	@$(MAKE) --no-print-directory test-install-skills
	@$(MAKE) --no-print-directory test-install-client
	@$(MAKE) --no-print-directory test-install-sh
	@$(MAKE) --no-print-directory test-gitea-workflow
	@$(MAKE) --no-print-directory test-go-sharded
	@$(MAKE) --no-print-directory test

test-go-sharded: ## Tests of scripts/go-test-sharded (a fixture Go module; needs go)
	@scripts/test-go-test-sharded

test-install-skills: ## Check install-skills installs only for agents on PATH (scratch HOME)
	@scripts/test-install-skills

test-install-client: ## Check install-client installs the client only, never wt-model (scratch tree, HOME and PATH)
	@scripts/test-install-client

test-install-sh: ## Check install.sh end to end against a fixture tarball (scratch HOME and PATH, stub go)
	@scripts/test-install-sh

test-gitea-workflow: ## Check the Gitea Actions gate workflow's structure (and the check itself, by mutation)
	@scripts/test-gitea-workflow
	@scripts/test-test-gitea-workflow

pre-pr: ## Run before a PR: the gate, in a clean scratch HOME (ARGS=--serial for one stage after another)
	@scripts/pre-pr $(ARGS)

test-smoke: ## Smoke-test the installed launchers, wt config and wt-model (run make install first)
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

clean: ## Remove build artifacts
	rm -f bin/wt-session bin/wt bin/wt-model
	find . -type f -name "*.test" -delete 2>/dev/null || true
