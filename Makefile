# `build` makes the static `whodis` binary (the contract checker), `install` copies that already built binary to
# ~/.local/bin (it never builds), `uninstall` removes it, `clean` removes the build.

BIN    := whodis
PREFIX ?= $(HOME)/.local
BINDIR := $(PREFIX)/bin

build:
	CGO_ENABLED=0 go build -trimpath -o $(BIN) ./cmd/whodis

install:
	@if [ ! -f $(BIN) ]; then \
		echo "no ./$(BIN) to install: run make build on the build machine first" >&2; \
		exit 1; \
	fi
	install -Dm755 $(BIN) $(BINDIR)/$(BIN)
	@echo "installed $(BINDIR)/$(BIN)"

uninstall:
	rm -f $(BINDIR)/$(BIN)
	@echo "removed $(BINDIR)/$(BIN)"

clean:
	rm -f $(BIN)

test:
	go vet ./...
	go test ./...

.PHONY: build install uninstall clean test
