export PATH := /opt/homebrew/bin:/usr/local/bin:$(PATH)

BINARY := macdr
ALIAS  := mdr
INSTALL_DIR := $(HOME)/.local/bin
GOCACHE_DIR ?= /tmp/macdr-gocache

.PHONY: all build test install clean

all: test build

build:
	GOCACHE=$(GOCACHE_DIR) go build -mod=vendor -trimpath -ldflags="-s -w" -o bin/$(BINARY) ./cmd/macdr

test:
	GOCACHE=$(GOCACHE_DIR) go test -v -race -mod=vendor ./...

install: build
	@mkdir -p $(INSTALL_DIR)
	cp -f bin/$(BINARY) $(INSTALL_DIR)/$(BINARY)
	chmod 755 $(INSTALL_DIR)/$(BINARY)
	ln -sf $(INSTALL_DIR)/$(BINARY) $(INSTALL_DIR)/$(ALIAS)
	@echo "✓ Installed $(INSTALL_DIR)/$(BINARY) (alias: $(ALIAS))"

clean:
	rm -rf bin/
