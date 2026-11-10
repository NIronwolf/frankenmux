SHELL := bash
VERSION := $(shell git describe --tags --always --dirty)
LDFLAGS := -X gitea.nironwolf.com/nironwolf/frankenmux/internal/buildinfo.Version=$(VERSION)

.PHONY: wipe fmt vet test build build-windows license licenses check
fmt:
	@files=$$(gofmt -l $$(find . -name '*.go' -not -path './local/*')); if [[ -n "$$files" ]]; then printf '%s\n' "$$files"; exit 1; fi
vet:
	go vet ./...
test:
	go test ./...
build:
	mkdir -p bin
	go build -ldflags '$(LDFLAGS)' -o bin/frankenmux ./cmd/frankenmux
wipe:
	mkdir -p bin
	CGO_ENABLED=1 go build -tags mpvgl -o bin/frankenmux-wipe ./cmd/frankenmux-wipe
build-windows:
	mkdir -p bin
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -ldflags '$(LDFLAGS)' -o bin/frankenmux.exe ./cmd/frankenmux
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -o bin/frankenmux-wipe.exe ./cmd/frankenmux-wipe
license:
	@while IFS= read -r -d '' file; do head -n 1 "$$file" | grep -Fxq '// SPDX-License-Identifier: GPL-3.0-or-later' || { printf 'Missing SPDX header: %s\n' "$$file"; exit 1; }; done < <(find . -name '*.go' -not -path './local/*' -print0)
licenses:
	@modules=$$(go list -m -f '{{if not .Main}}{{.Path}}{{end}}' all) || exit $$?; \
	if [[ -z "$$modules" ]]; then \
	  printf '%s\n' 'No third-party Go modules to audit'; \
	else \
	  go run github.com/google/go-licenses@v1.6.0 check --ignore=gitea.nironwolf.com/nironwolf/frankenmux --include_tests --allowed_licenses=MIT,BSD-2-Clause,BSD-3-Clause,Apache-2.0,MPL-2.0,ISC,LGPL-2.1-or-later,LGPL-3.0-only,LGPL-3.0-or-later,GPL-3.0-only,GPL-3.0-or-later ./...; \
	fi
check: fmt vet test build build-windows license licenses
