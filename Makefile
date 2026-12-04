# AgentMux build orchestration.
#
# Common targets:
#   make build           # build CLI for the host (no embedded WebUI)
#   make web             # build the React WebUI into web/dist
#   make release         # build CLI with embedded WebUI for the host
#   make cross           # cross-compile CLI (+embedded WebUI) for all platforms
#   make desktop         # build the Wails desktop app (requires wails toolchain)
#   make menubar         # build the macOS SwiftUI menu bar app (macOS only)
#   make test            # run Go tests
#   make check           # every check CI runs; BASE=<ref> runs only what the
#                        # changes since the merge base with <ref> need
#   make sign-macos      # codesign + notarize the macOS artifacts (needs creds)

BINARY      := amux
ALIAS       := agentmux
CMD         := ./cmd/amux
HOOK_BINARY := agentmux-hook
HOOK_CMD    := ./cmd/agentmux-hook
DIST        := dist
REMOTE_ASSETS := desktop/build/remote-assets
# Local builds are dev builds of the patch release after the newest vX.Y.Z tag,
# numbered by the date and commit count of HEAD (0.1.15-dev.YYYYMMDD.N after
# v0.1.14), so every machine reports which build it runs, the Console can tell
# an older one from a newer one, and the desktop updater never offers a
# published release older than the build. Tagged releases pass their own
# VERSION through GoReleaser. FALLBACK_BASE_VERSION is used only where no tag
# is reachable (a shallow clone); keep it at or above the newest release.
FALLBACK_BASE_VERSION := 0.1.15
LATEST_TAG   := $(shell git tag --list 'v[0-9]*' --sort=-v:refname 2>/dev/null | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$$' | head -n 1)
BASE_VERSION := $(or $(shell echo '$(LATEST_TAG)' | awk -F. '/^v[0-9]+\.[0-9]+\.[0-9]+$$/ { sub(/^v/, "", $$1); printf "%d.%d.%d", $$1, $$2, $$3 + 1 }'),$(FALLBACK_BASE_VERSION))
ifeq ($(origin VERSION),undefined)
BUILD_DATE  := $(shell TZ=UTC git log -1 --date=format-local:%Y%m%d --format=%cd 2>/dev/null)
BUILD_COUNT := $(shell git rev-list --count HEAD 2>/dev/null)
VERSION     := $(if $(and $(BUILD_DATE),$(BUILD_COUNT)),$(BASE_VERSION)-dev.$(BUILD_DATE).$(BUILD_COUNT),0.1.0)
endif
LDFLAGS     := -s -w -X main.version=$(VERSION)
HOOK_LDFLAGS := -s -w
PLATFORMS   := darwin/amd64 darwin/arm64 linux/amd64 linux/arm64 windows/amd64
WAILS       ?= $(HOME)/go/bin/wails
GORELEASER  ?= goreleaser
STATICCHECK ?= staticcheck
WEB_DEPS_STAMP := web/node_modules/.package-lock.json
# The Go packages test, vet and staticcheck check. `make check BASE=<ref>`
# narrows it to the packages a change can affect.
GO_PKGS     ?= ./...
CHECK_PLAN  := go run ./scripts/checkplan

.PHONY: all build web web-deps web-test release cross remote-assets desktop menubar test vet staticcheck tidy-check check check-plan clean tidy release-check snapshot

all: release

build:
	go build -ldflags "$(LDFLAGS)" -o $(BINARY) $(CMD)
	go build -ldflags "$(HOOK_LDFLAGS)" -o $(HOOK_BINARY) $(HOOK_CMD)
	@ln -sf $(BINARY) $(ALIAS)

$(WEB_DEPS_STAMP): web/package.json web/package-lock.json
	cd web && npm ci

web-deps: $(WEB_DEPS_STAMP)

web: web-deps
	cd web && npm run build

web-test: web-deps
	cd web && npm test

# Release build with the WebUI embedded (requires `make web` first).
release: web
	go build -tags embedweb -ldflags "$(LDFLAGS)" -o $(BINARY) $(CMD)
	go build -ldflags "$(HOOK_LDFLAGS)" -o $(HOOK_BINARY) $(HOOK_CMD)
	@ln -sf $(BINARY) $(ALIAS)

# Cross-compile the CLI with embedded WebUI for every target platform.
cross: web
	@mkdir -p $(DIST)
	@for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; \
		ext=""; [ "$$os" = "windows" ] && ext=".exe"; \
		out="$(DIST)/$(BINARY)-$(VERSION)-$$os-$$arch$$ext"; \
		hook_out="$(DIST)/$(HOOK_BINARY)-$(VERSION)-$$os-$$arch$$ext"; \
		echo "building $$out"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch \
			go build -tags embedweb -ldflags "$(LDFLAGS)" -o "$$out" $(CMD) || exit 1; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch \
			go build -ldflags "$(HOOK_LDFLAGS)" -o "$$hook_out" $(HOOK_CMD) || exit 1; \
	done
	@echo "artifacts in $(DIST)/"

# CLI payloads used by the desktop Console to bootstrap SSH machines without
# requiring a pre-existing AgentMux installation on the target.
remote-assets: web
	@mkdir -p $(REMOTE_ASSETS)
	@for p in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do \
		os=$${p%/*}; arch=$${p#*/}; out="$(REMOTE_ASSETS)/amux-$$os-$$arch"; \
		echo "building remote installer $$out"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch \
			go build -tags embedweb -ldflags "$(LDFLAGS)" -o "$$out" $(CMD) || exit 1; \
	done

# Wails desktop app. Requires: go install github.com/wailsapp/wails/v2/cmd/wails@latest
# and a frontend symlink: ln -s ../web desktop/frontend
desktop: web remote-assets
	node desktop/frontend/sync-web-dist.mjs
	go build -ldflags "$(HOOK_LDFLAGS)" -o $(HOOK_BINARY) $(HOOK_CMD)
	@if [ "$$(uname -s)" = "Darwin" ]; then $(MAKE) menubar; fi
	@mkdir -p desktop/build
	@cp assets/branding/agentmux-logo.png desktop/build/appicon.png
	cd desktop && $(WAILS) build -tags "desktop embedweb" -skipbindings -ldflags "$(LDFLAGS)"
	@for app_dir in desktop/build/bin/*.app; do \
		[ -d "$$app_dir" ] || continue; \
		mkdir -p "$$app_dir/Contents/Resources/agentmux-remote"; \
		cp $(REMOTE_ASSETS)/amux-* "$$app_dir/Contents/Resources/agentmux-remote/"; \
	done
	@if [ "$$(uname -s)" = "Darwin" ]; then \
		for app_dir in desktop/build/bin/*.app; do \
			[ -d "$$app_dir" ] || continue; \
			macos_dir="$$app_dir/Contents/MacOS"; \
			cp macos-menubar/AgentMuxMenuBar "$$macos_dir/AgentMuxMenuBar"; \
			cp $(HOOK_BINARY) "$$macos_dir/$(HOOK_BINARY)"; \
			codesign --force --sign - "$$macos_dir/AgentMuxMenuBar"; \
			codesign --force --sign - "$$macos_dir/$(HOOK_BINARY)"; \
			codesign --force --deep --sign - "$$app_dir"; \
		done; \
	fi

# macOS menu bar app (SwiftUI). macOS only.
menubar:
	cd macos-menubar && swiftc -O -o AgentMuxMenuBar main.swift AppDelegate.swift \
		-framework AppKit -framework SwiftUI

test:
	go test $(GO_PKGS)

vet:
	go vet $(GO_PKGS)

staticcheck:
	$(STATICCHECK) $(GO_PKGS)

tidy-check:
	go mod tidy -diff

# `make check` runs every check. With BASE=<ref> it runs, in parallel, only the
# checks the changes since the merge base with <ref> need (committed,
# uncommitted and untracked), as planned by the path table in
# scripts/checkplan/plan.go. ALL=1 runs every check even with BASE.
ifneq ($(and $(BASE),$(if $(ALL),,1)),)
check:
	@$(CHECK_PLAN) -base '$(BASE)' -run -make '$(MAKE)'
else
check: test vet staticcheck tidy-check web-test web
endif

# Prints the plan of `make check BASE=<ref>` without running it.
check-plan:
	@test -n '$(BASE)' || { echo 'usage: make check-plan BASE=<ref>' >&2; exit 2; }
	@$(CHECK_PLAN) -base '$(BASE)'

tidy:
	go mod tidy

release-check:
	$(GORELEASER) check

snapshot:
	HOMEBREW_TAP_GITHUB_TOKEN='' $(GORELEASER) release --snapshot --clean --skip=publish

clean:
	rm -rf $(DIST) $(REMOTE_ASSETS) $(BINARY) $(ALIAS) $(HOOK_BINARY) web/dist macos-menubar/AgentMuxMenuBar

# Codesign + notarize macOS artifacts. Set these env vars first:
#   MACOS_SIGN_IDENTITY  e.g. "Developer ID Application: Your Name (TEAMID)"
#   AC_PROFILE           notarytool keychain profile name
sign-macos:
	@test -n "$(MACOS_SIGN_IDENTITY)" || (echo "set MACOS_SIGN_IDENTITY" && exit 1)
	codesign --force --options runtime --timestamp \
		--sign "$(MACOS_SIGN_IDENTITY)" $(DIST)/$(BINARY)-$(VERSION)-darwin-arm64
	codesign --force --options runtime --timestamp \
		--sign "$(MACOS_SIGN_IDENTITY)" $(DIST)/$(BINARY)-$(VERSION)-darwin-amd64
	@echo "To notarize: xcrun notarytool submit <zip> --keychain-profile $(AC_PROFILE) --wait"
