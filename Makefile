.DEFAULT_GOAL := help
GO ?= go
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS ?= -s -w -X main.version=$(VERSION)
export LDFLAGS
PREFIX ?= $(HOME)/.local
BINDIR ?= $(PREFIX)/bin
BUILD = $(GO) build -trimpath -ldflags "$$LDFLAGS"

.PHONY: help build install uninstall clean check fmt-check vet test race bench arm64 dist
help:
	@printf '%s\n' 'Local:' '  build       build ./trilark' '  install     install into $(BINDIR)' '  uninstall   remove installed binary' '  clean       remove build output' '' 'Verification:' '  check       check formatting, installer, vet and tests' '  race        run race tests' '  bench       benchmark synthetic data' '' 'Packaging:' '  arm64       cross-build for Linux/arm64' '  dist        build release files in build/dist without publishing'

build:
	CGO_ENABLED=0 $(BUILD) -o trilark ./cmd/trilark
install: build
	install -d "$(DESTDIR)$(BINDIR)"
	install -m 0755 trilark "$(DESTDIR)$(BINDIR)/trilark"
uninstall:
	rm -f "$(DESTDIR)$(BINDIR)/trilark"
clean:
	rm -f trilark build/trilark-linux-arm64
	rm -rf build/dist
check: fmt-check vet test
	sh -n install.sh
	sh install_test.sh
fmt-check:
	@files=$$(gofmt -l *.go cmd/trilark/*.go) && { test -z "$$files" || { echo "Run gofmt on $$files"; exit 1; }; }
vet:
	$(GO) vet ./...
test:
	$(GO) test ./...
race:
	$(GO) test -race ./...
bench:
	$(GO) test -run '^$$' -bench . -benchmem .
arm64:
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 $(BUILD) -o build/trilark-linux-arm64 ./cmd/trilark

dist:
	mkdir -p build/dist
	set -e; for target in linux/amd64 linux/arm64 darwin/arm64; do \
		os=$${target%/*}; arch=$${target#*/}; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(BUILD) -o "build/dist/trilark-$$os-$$arch" ./cmd/trilark; \
	done
	cd build/dist && { \
		if command -v sha256sum >/dev/null; then set -- sha256sum; else set -- shasum -a 256; fi; \
		"$$@" trilark-darwin-arm64 trilark-linux-amd64 trilark-linux-arm64 > checksums.txt; \
	}
	cp install.sh LICENSE NOTICE build/dist/
