SHELL := bash
VERSION := $(shell git describe --tags --always --dirty)
LDFLAGS := -X gitea.nironwolf.com/nironwolf/frankenmux/internal/buildinfo.Version=$(VERSION)

.PHONY: app wipe install-desktop uninstall-desktop app-windows-cross app-imgui-windows-cross fmt vet test cross-build license licenses check
fmt:
	@files=$$(gofmt -l $$(find . -name '*.go' -not -path './local/*')); if [[ -n "$$files" ]]; then printf '%s\n' "$$files"; exit 1; fi
vet:
	go vet ./...
test:
	go test ./...
# imgui adds the buttons (Dear ImGui). Without it the player works by its keys alone.
APP_TAGS := mpvgl imgui
# On Linux it links GLFW with our patch (scripts/glfw.sh), so that dragging works on Wayland.
# CGO_LDFLAGS is there for Go's build cache, which does not notice what pkg-config finds.
app:
	@mkdir -p bin; \
	if [[ $$(uname) == Linux ]]; then \
	  prefix=$$(scripts/glfw.sh) || exit $$?; \
	  export PKG_CONFIG_PATH="$$prefix/lib/pkgconfig:$$PKG_CONFIG_PATH" CGO_LDFLAGS="-O2 -g -L$$prefix/lib"; \
	fi; \
	CGO_ENABLED=1 go build -tags '$(APP_TAGS)' -ldflags '$(LDFLAGS)' -o bin/frankenmux ./cmd/frankenmux
# The old name of the target.
wipe: app
# Offer the program, where it is now, under "Open with" for videos (Linux, this user only).
# It is never made the default player.
install-desktop:
	scripts/open-with.sh install bin/frankenmux
uninstall-desktop:
	scripts/open-with.sh remove
# Cross-compile the native Windows renderer (tags mpvgl, cgo) on Linux with mingw-w64
# GCC/G++ and MSYS2 UCRT64 mpv/GLFW import libraries. This catches Windows-only compile and
# link errors. It runs nothing: Windows tests still only run on the Windows laptop.
# Needs x86_64-w64-mingw32-gcc and -g++, pkg-config, curl, zstd (see docs/build.md).
WINDOWS_CC ?= x86_64-w64-mingw32-gcc
WINDOWS_CXX ?= x86_64-w64-mingw32-g++
app-windows-cross:
	@command -v $(WINDOWS_CC) >/dev/null || { echo '$(WINDOWS_CC) not found (install mingw-w64 GCC)' >&2; exit 1; }
	@command -v $(WINDOWS_CXX) >/dev/null || { echo '$(WINDOWS_CXX) not found (install mingw-w64 G++)' >&2; exit 1; }
	@prefix=$$(scripts/windows-cross-deps.sh) || exit $$?; \
	export GOOS=windows GOARCH=amd64 CGO_ENABLED=1 CC=$(WINDOWS_CC) CXX=$(WINDOWS_CXX) \
	  PKG_CONFIG_PATH="$$prefix/lib/pkgconfig" PKG_CONFIG_LIBDIR="$$prefix/lib/pkgconfig" \
	  CGO_LDFLAGS_ALLOW='-l:cimgui\.a'; \
	mkdir -p bin && \
	go build -tags '$(APP_TAGS)' -ldflags '$(LDFLAGS)' -o bin/frankenmux-cross.exe ./cmd/frankenmux && \
	go build -tags '$(APP_TAGS) optimus' -ldflags '$(LDFLAGS)' -o bin/frankenmux-cross-nvidia.exe ./cmd/frankenmux && \
	go vet -tags mpvgl ./... && \
	go vet -tags '$(APP_TAGS)' ./... && \
	go test -tags '$(APP_TAGS)' -run '^$$' -exec /bin/true ./... && \
	for src in input_queue refresh_policy defer_policy swap_stats; do \
	  $(WINDOWS_CC) -std=c99 -Wall -Wextra -Werror -Iinternal/render -c internal/render/testdata/$$src.c -o bin/$$src-cross.o || exit $$?; \
	done
# The ImGui spike with its sample panels and detached windows (docs/spikes/imgui.md).
app-imgui-windows-cross:
	@prefix=$$(scripts/windows-cross-deps.sh) || exit $$?; \
	export GOOS=windows GOARCH=amd64 CGO_ENABLED=1 CC=$(WINDOWS_CC) CXX=$(WINDOWS_CXX) \
	  PKG_CONFIG_PATH="$$prefix/lib/pkgconfig" PKG_CONFIG_LIBDIR="$$prefix/lib/pkgconfig" \
	  CGO_LDFLAGS_ALLOW='-l:cimgui\.a'; \
	mkdir -p bin && \
	go build -tags 'mpvgl imgui imguispike' -o bin/frankenmux-imgui-cross.exe ./cmd/frankenmux
# Everything that compiles without cgo, for both systems. It writes no program: without
# cgo there is no renderer (`make app` builds the real one).
cross-build:
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./...
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./...
# Every Go file has its header, and every font in the program its license text beside it.
license:
	@while IFS= read -r -d '' file; do head -n 1 "$$file" | grep -Fxq '// SPDX-License-Identifier: GPL-3.0-or-later' || { printf 'Missing SPDX header: %s\n' "$$file"; exit 1; }; done < <(find . -name '*.go' -not -path './local/*' -print0)
	@for font in internal/render/fonts/*.ttf; do \
	  case "$$font" in */Grenze-*) text=Grenze-OFL.txt;; */NationalPark-*) text=NationalPark-OFL.txt;; */routed-gothic.ttf) text=RoutedGothic-OFL.md;; \
	    *) printf 'Font of unknown license: %s\n' "$$font"; exit 1;; esac; \
	  grep -Fq 'SIL Open Font License, Version 1.1' "internal/render/fonts/$$text" || { printf 'Missing license text of %s\n' "$$font"; exit 1; }; \
	done
# go-licenses cannot classify modernc.org/mathutil v1.7.1: its LICENSE is BSD-3-Clause
# text under a non-standard header (checked by hand, see THIRD_PARTY.md). The
# exception is pinned to that exact module and version. Any other version fails
# here, so a new mathutil is audited again instead of being waved through.
MATHUTIL_AUDITED := v1.7.1
licenses:
	@modules=$$(go list -m -f '{{if not .Main}}{{.Path}}{{end}}' all) || exit $$?; \
	if [[ -z "$$modules" ]]; then \
	  printf '%s\n' 'No third-party Go modules to audit'; \
	else \
	  ignore=(); \
	  if go list -m modernc.org/mathutil >/dev/null 2>&1; then \
	    v=$$(go list -m -f '{{.Version}}' modernc.org/mathutil); \
	    if [[ "$$v" != "$(MATHUTIL_AUDITED)" ]]; then \
	      printf 'modernc.org/mathutil is %s; only %s was audited by hand. Audit its LICENSE, then update MATHUTIL_AUDITED and THIRD_PARTY.md.\n' "$$v" "$(MATHUTIL_AUDITED)"; \
	      exit 1; \
	    fi; \
	    ignore=(--ignore=modernc.org/mathutil); \
	  fi; \
	  go run github.com/google/go-licenses@v1.6.0 check --ignore=gitea.nironwolf.com/nironwolf/frankenmux "$${ignore[@]}" --include_tests --allowed_licenses=MIT,BSD-2-Clause,BSD-3-Clause,Apache-2.0,MPL-2.0,ISC,LGPL-2.1-or-later,LGPL-3.0-only,LGPL-3.0-or-later,GPL-3.0-only,GPL-3.0-or-later ./...; \
	fi
check: fmt vet test cross-build license licenses
