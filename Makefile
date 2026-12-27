.DEFAULT_GOAL := help
GO ?= go
PREFIX ?= $(HOME)/.local
BINDIR ?= $(PREFIX)/bin

.PHONY: help build install uninstall clean check fmt-check vet test race bench arm64
help:
	@printf '%s\n' 'Local:' '  build       build ./trilark' '  install     install into $(BINDIR)' '  uninstall   remove installed binary' '  clean       remove local binaries' '' 'Verification:' '  check       gofmt, vet and test' '  race        run race tests' '  bench       benchmark synthetic data' '  arm64       cross-build for Linux/arm64'

build:
	$(GO) build -trimpath -o trilark ./cmd/trilark
install: build
	install -d "$(DESTDIR)$(BINDIR)"
	install -m 0755 trilark "$(DESTDIR)$(BINDIR)/trilark"
uninstall:
	rm -f "$(DESTDIR)$(BINDIR)/trilark"
clean:
	rm -f trilark build/trilark-linux-arm64
check: fmt-check vet test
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
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 $(GO) build -trimpath -o build/trilark-linux-arm64 ./cmd/trilark
