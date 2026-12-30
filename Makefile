.PHONY: all build build-server build-cli build-web dev-server dev-web install-cli clean

BINARY_DIR := bin

all: build-web build-server build-cli

build: build-server build-cli

build-server:
	@mkdir -p $(BINARY_DIR)
	go build -o $(BINARY_DIR)/aptask-server ./cmd/server

build-cli:
	@mkdir -p $(BINARY_DIR)
	go build -o $(BINARY_DIR)/aptask ./cmd/aptask

build-web:
	cd web && npm run build

dev-server:
	go run ./cmd/server

dev-web:
	cd web && npm run dev

install-cli: build-cli
	mkdir -p $(HOME)/.local/bin
	cp $(BINARY_DIR)/aptask $(HOME)/.local/bin/aptask
	@echo "Installed aptask to $(HOME)/.local/bin/aptask"

clean:
	rm -rf $(BINARY_DIR) web/dist
