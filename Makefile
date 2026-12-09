# The recipes (clean's rm -rf too) name paths relative to the working
# folder, so they run only in Pigeon's source tree, known by its go.mod: run from
# another one (make -f path/to/Makefile) they would act there. make -C
# works. go.mod is read relative to the working folder, so a path with
# spaces (or a symlinked Makefile) changes nothing.
ifneq ($(shell sed -n 's/^module //p' go.mod 2>/dev/null),github.com/yetone/magpie)
  $(error run make in Pigeon's source tree (make -C path/to/pigeon), not in $(CURDIR))
endif

# Keep the version used by the application and installer names in one file.
# Accept the release file's single version scalar before passing it to shell recipes.
ifeq ($(origin VERSION),undefined)
  VERSION := $(shell awk '/^version:/ { \
    count++; sub(/^version:[[:space:]]*/, ""); \
    sub(/[[:space:]]+\#.*/, ""); sub(/[[:space:]]+$$/, ""); \
    if (/^"[0-9.]+"$$/) $$0 = substr($$0, 2, length($$0) - 2); \
    if (/^[0-9]+\.[0-9]+\.[0-9]+$$/) version = $$0; \
  } END { if (count == 1) print version }' release/version.yaml)
  ifeq ($(VERSION),)
    $(error Set one version in release/version.yaml using version: "MAJOR.MINOR.PATCH")
  endif
endif
# Keep recursive builds on the version selected by the top-level invocation.
export VERSION
LDFLAGS  = -s -w -X main.version=$(VERSION)
# Bundle and PE metadata use the numeric part of a release version.
PACKAGE_VERSION = $(or $(shell printf '%s\n' '$(VERSION)' | sed -nE 's/^v?([0-9]+\.[0-9]+\.[0-9]+)([-+].*)?$$/\1/p'),0.0.0)
TAGS     = production
# Tags every build of the binary takes. grpcnotrace: sigstore's Rekor v2
# client links gRPC, whose request tracing (golang.org/x/net/trace) renders
# its /debug pages with html/template. A reachable template Execute calls
# reflect's MethodByName with a name the linker can't know, so it keeps
# every exported method of every type it can reach. Without it (and with
# protobuf v1.36.12) the CLI is about 7.7MB smaller; the GUI's Wails
# bindings still reach such a call. magpie never runs gRPC, and nothing
# serves the /debug pages the tracing registers (lean_test.go).
LEAN     = grpcnotrace
TARGETS  = darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64 windows/arm64 android/arm64
WINDOWS_ARCHES ?= amd64 arm64

# The GUI links the platform webview through cgo, so it is built natively.
# `nogui` builds the terminal and browser edition, which cross-compiles anywhere.
# macOS 12 is the oldest Go (1.25 and later) runs on; Info.plist says so too.
ifeq ($(shell go env GOOS),windows)
  EXE = pigeon.exe
else
  EXE = pigeon
endif
ifeq ($(shell uname -s),Darwin)
  export CGO_CFLAGS  = -mmacosx-version-min=12.0
  export CGO_LDFLAGS = -mmacosx-version-min=12.0
endif
# On Linux, GTK 3 and WebKitGTK 4.1: older distributions have them, where
# Wails' default GTK 4 and WebKitGTK 6 would leave them out.
ifeq ($(shell uname -s),Linux)
  TAGS += gtk3
endif
# Termux uses Android's libc and has no desktop webview. Keep the web UI
# and terminal commands, without linking GTK or Wails.
ifeq ($(shell go env GOOS),android)
  TAGS = nogui
endif

.PHONY: assets-pack conpty-pair build-release build cli install test test-ui app package-macos package-windows package-linux icons release release-cli release-windows release-linux clean dev dev-once
.PHONY: release-windows-portable

# A release build embeds the UI's files as one zip instead of the tree
# (internal/gui/assets_packed.go). The installer targets reuse the embedded
# assets in the same binaries as the portable release targets.
# The zip is not kept in git; every release target makes it first.
assets-pack:
	@go run ./build/assetpack internal/gui/assets internal/gui/assets.zip

# The ConPTY a Windows release carries for Windows before 11 24H2
# (internal/conptypair, #5205): Microsoft's, from nuget.org, checked against its pinned hashes and
# embedded with -tags conptypair.
conpty-pair:
	@go run ./build/conpty

# Use the Darwin heap optimization when Go can overlay its runtime source.
OVERLAY = overlay=$$(sh build/darwin/footprint-overlay.sh .overlay --if-supported) || exit 1;
OVERLAY_ARG = $${overlay:+"$$overlay"}

build:
	$(OVERLAY) go build $(OVERLAY_ARG) -tags "$(TAGS) $(LEAN)" -trimpath -ldflags="$(LDFLAGS)" -o $(EXE) .

cli:
	$(OVERLAY) CGO_ENABLED=0 go build $(OVERLAY_ARG) -tags "nogui $(LEAN)" -trimpath -ldflags="$(LDFLAGS)" -o $(EXE) .

build-release: assets-pack
	$(OVERLAY) go build $(OVERLAY_ARG) -tags "$(TAGS) packedassets $(LEAN)" -trimpath -ldflags="$(LDFLAGS)" -o $(EXE) .

# go install derives the output name from the upstream Go module path.
install:
	@set -eu; \
		bindir=$$(go env GOBIN); \
		if [ -z "$$bindir" ]; then \
			gopath=$$(go env GOPATH); \
			if [ "$$(go env GOHOSTOS)" = windows ]; then gopath=$${gopath%%;*}; else gopath=$${gopath%%:*}; fi; \
			bindir="$$gopath/bin"; \
		fi; \
		mkdir -p "$$bindir"; \
		$(OVERLAY) go build $(OVERLAY_ARG) -tags "$(TAGS) $(LEAN)" -trimpath -ldflags="$(LDFLAGS)" -o "$$bindir/$(EXE)" .

test:
	go vet -tags "$(TAGS)" ./... && go test -tags "$(TAGS)" ./...

# The browser regressions under internal/gui/tests: the real pages in
# Playwright's Chromium and WebKit; see internal/gui/tests/README.md.
UI_TESTS = $(wildcard internal/gui/tests/*.test.cjs)
# Files are independent and run in parallel; 1 diagnoses a flaky one.
UI_TEST_CONCURRENCY ?= 2
# A test that never ends fails after this, and its file's process exits
# with it, browsers and all: one hung file once held a machine's suite
# lock for 8h (#8534). The longest test seen in a whole suite under load
# took ~10 minutes; a test's own timeout option still wins.
UI_TEST_TIMEOUT ?= 1800000

test-ui:
	@test -n "$(UI_TESTS)" || { echo "no GUI tests found under internal/gui/tests" >&2; exit 1; }
	node --test --test-concurrency=$(UI_TEST_CONCURRENCY) --test-timeout=$(UI_TEST_TIMEOUT) --test-force-exit $(UI_TESTS)

override MACOS_APP := aicodex-pigeon.app

# Assemble and ad hoc sign the local app before replacing the previous build.
app: build-release
	@set -eu; \
		stage=$$(mktemp -d ./.pigeon-package.XXXXXX); \
		trap 'rm -rf "$$stage"' EXIT; \
		bundle="$$stage/$(MACOS_APP)"; \
		mkdir -p "$$bundle/Contents/MacOS" "$$bundle/Contents/Resources"; \
		cp pigeon "$$bundle/Contents/MacOS/pigeon"; \
		cp build/darwin/pigeon.icns LICENSE THIRD_PARTY_NOTICES "$$bundle/Contents/Resources/"; \
		sed 's/@VERSION@/$(PACKAGE_VERSION)/' build/darwin/Info.plist > "$$bundle/Contents/Info.plist"; \
		plutil -lint "$$bundle/Contents/Info.plist"; \
		codesign --force --sign - --timestamp=none --entitlements build/darwin/pigeon.entitlements "$$bundle"; \
		codesign --verify --strict "$$bundle"; \
		rm -rf "$(MACOS_APP)"; \
		mv "$$bundle" "$(MACOS_APP)"; \
		echo "  $(MACOS_APP)"

package-macos: app
	@mkdir -p dist
	@set -eu; \
		stage=$$(mktemp -d dist/.pigeon-package.XXXXXX); \
		trap 'rm -rf "$$stage"' EXIT; \
		archive="dist/aicodex-pigeon-$(PACKAGE_VERSION)-macos-$(shell go env GOARCH).dmg"; \
		payload="$$stage/payload"; \
		mkdir "$$payload"; \
		ditto "$(MACOS_APP)" "$$payload/$(MACOS_APP)"; \
		ln -s /Applications "$$payload/Applications"; \
		hdiutil create -fs HFS+ -volname aicodex-pigeon -srcfolder "$$payload" -format UDZO "$$stage/archive.dmg"; \
		hdiutil verify "$$stage/archive.dmg"; \
		mv -f "$$stage/archive.dmg" "$$archive"; \
		echo "  $$archive"

icons:
	@go run ./build/icon/gen.go

release: clean
	@$(MAKE) --no-print-directory build-release
	@mkdir -p dist
	@cp $(EXE) dist/pigeon-$(shell go env GOOS)-$(shell go env GOARCH)$(suffix $(EXE))
	@$(MAKE) --no-print-directory release-cli

release-cli: assets-pack conpty-pair
	@mkdir -p dist
	@$(OVERLAY) for t in $(TARGETS); do \
		os=$${t%/*}; arch=$${t#*/}; ext=""; [ $$os = windows ] && ext=.exe; \
		echo "  $$os/$$arch (cli)"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build $(OVERLAY_ARG) -tags "nogui packedassets conptypair $(LEAN)" -trimpath -ldflags="$(LDFLAGS)" -o dist/pigeon-cli-$$os-$$arch$$ext . || exit 1; \
	done

# The desktop app for Windows: the system WebView2 needs no cgo, so both
# arches cross-compile. Linked as a GUI program (no console window), with
# the icon, version and a DPI-aware manifest from build/windows. It carries
# pigeon.com, the console program a terminal runs for `pigeon` and waits
# for, which it writes beside itself (internal/update/com.go, #3737).
# The launcher is built without the commit stamped in (-buildvcs=false):
# pigeon.com is written again whenever its bytes differ, and with the
# commit in them every release wrote a new one though the launcher was the
# same (TestLauncherSameAtEveryCommit).
release-windows: assets-pack conpty-pair
	@mkdir -p dist
	@set -eu; \
		stage=$$(mktemp -d dist/.pigeon-windows.XXXXXX); \
		trap 'rm -rf "$$stage"; rm -f rsrc_windows_*.syso internal/update/launcher-*.com' EXIT; \
		go run github.com/tc-hib/go-winres@v0.3.3 make --in build/windows/winres.json --arch amd64,arm64 --out rsrc \
			--file-version "$(PACKAGE_VERSION)" --product-version "$(PACKAGE_VERSION)"; \
		for arch in $(WINDOWS_ARCHES); do \
			echo "  windows/$$arch (app)"; \
			name=pigeon-windows-$$arch$(WINDOWS_EXE_SUFFIX).exe; \
			CGO_ENABLED=0 GOOS=windows GOARCH=$$arch go build -trimpath -buildvcs=false -ldflags="-s -w" -o internal/update/launcher-$$arch.com ./internal/update/launcher; \
			CGO_ENABLED=0 GOOS=windows GOARCH=$$arch go build -tags production,comlauncher,packedassets,conptypair,$(LEAN) -trimpath -ldflags="$(LDFLAGS) -H windowsgui $(WINDOWS_EXTRA_LDFLAGS)" -o "$$stage/$$name" .; \
			go run github.com/tc-hib/go-winres@v0.3.3 extract --dir "$$stage/$$arch" "$$stage/$$name"; \
			go run ./build/windows "$$stage/$$arch" "$(PACKAGE_VERSION)"; \
			mv -f "$$stage/$$name" "dist/$$name"; \
		done

# The single-file build keeps its own profile beside the executable even
# when it is run from Downloads or another Pigeon is already installed.
release-windows-portable: WINDOWS_EXTRA_LDFLAGS := -X github.com/yetone/magpie/internal/appdir.portableBuild=1
release-windows-portable: WINDOWS_EXE_SUFFIX := -portable
release-windows-portable: release-windows

package-windows:
	@command -v makensis >/dev/null || { echo 'NSIS (makensis) is required to build the Windows setup EXEs.' >&2; exit 1; }
	@set -eu; \
		set -- $(WINDOWS_ARCHES); \
		test "$$#" -gt 0 || { echo 'WINDOWS_ARCHES needs amd64, arm64, or both.' >&2; exit 1; }; \
		for arch do \
			case "$$arch" in amd64|arm64) ;; *) echo "Unsupported Windows architecture: $$arch" >&2; exit 1;; esac; \
		done
	@$(MAKE) --no-print-directory release-windows
	@set -eu; for arch in $(WINDOWS_ARCHES); do sh build/windows/package.sh "$(PACKAGE_VERSION)" "$$arch"; done

# The desktop app for Linux links GTK 3 and WebKitGTK 4.1 through cgo, so it
# is built natively, one arch per machine.
release-linux: assets-pack
	@mkdir -p dist
	@echo "  linux/$(shell go env GOARCH) (app)"
	@go build -tags "$(TAGS) packedassets $(LEAN)" -trimpath -ldflags="$(LDFLAGS)" -o dist/pigeon-linux-$(shell go env GOARCH) .

package-linux:
	@set -eu; \
		host=$$(go env GOHOSTOS)/$$(go env GOHOSTARCH); \
		target=$$(go env GOOS)/$$(go env GOARCH); \
		case "$$host:$$target" in linux/amd64:linux/amd64|linux/arm64:linux/arm64) ;; \
			*) echo 'Build the DEB in a native amd64 or arm64 Debian-family Linux environment.' >&2; exit 1;; esac; \
		test "$$(go env CGO_ENABLED)" = 1 || { echo 'CGO is required for the Linux desktop build.' >&2; exit 1; }; \
		for tool in dpkg-deb dpkg-shlibdeps readelf pkg-config; do \
			command -v "$$tool" >/dev/null || { echo "Required DEB build tool missing: $$tool" >&2; exit 1; }; \
		done
	@$(MAKE) --no-print-directory release-linux
	@sh build/linux/package-deb.sh "dist/pigeon-linux-$(shell go env GOARCH)" "$(PACKAGE_VERSION)" "$(shell go env GOARCH)"

clean:
	rm -rf pigeon pigeon.exe "$(MACOS_APP)" pigeon-dev pigeon-dev.new pigeon-dev-backend pigeon-dev-backend.new dist .overlay internal/gui/assets.zip rsrc_windows_*.syso internal/update/launcher-*.com internal/conptypair/amd64 internal/conptypair/arm64

# Development: the UI is served from internal/gui/assets and the window
# reloads itself when a file there is saved. With fswatch installed, the
# windows stay up and a Go change rebuilds and restarts only the backend
# behind them (build/dev.sh); without it, dev-once runs the app as one
# process. Uses its own ports so running desktop gateways can keep serving.
DEV_ADDR ?= 127.0.0.1:3546
DEV_UI ?= 127.0.0.1:3547
DEV_BACKEND ?= 127.0.0.1:3548
DEV_CONTROL ?= 127.0.0.1:3549
DEV_TAGS = dev $(filter gtk3,$(TAGS))
dev:
	@if command -v fswatch >/dev/null; then \
	  PIGEON_ADDR=$(DEV_ADDR) PIGEON_DEV_UI=$(DEV_UI) PIGEON_DEV_BACKEND=$(DEV_BACKEND) PIGEON_DEV_CONTROL=$(DEV_CONTROL) PIGEON_DEV_TAGS="$(DEV_TAGS) $(LEAN)" build/dev.sh; \
	else $(MAKE) --no-print-directory dev-once; fi

dev-once:
	@go build -tags "$(DEV_TAGS) $(LEAN)" -o pigeon-dev . && echo "  pigeon-dev · UI from internal/gui/assets, reload on save · gateway $(DEV_ADDR)"
	@PIGEON_ADDR=$(DEV_ADDR) PIGEON_DEV_UI=$(DEV_UI) ./pigeon-dev app
