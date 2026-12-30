.PHONY: all build build-server build-cli build-web test dev-server dev-web install-cli docker-build release-snapshot clean

BINARY_DIR   := bin
VERSION      ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "0.1.0")
COMMIT       ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo "none")
BUILD_DATE   ?= $(shell date -u +"%Y-%m-%dT%H:%M:%SZ")
RELEASE_REPO ?= $(shell git remote get-url origin 2>/dev/null | sed -E 's|^git@github\.com:||; s|^https?://github\.com/||; s|\.git$$||')
LDFLAGS      := -s -w \
	-X aptask/internal/protocol.Version=$(VERSION) \
	-X aptask/internal/protocol.Commit=$(COMMIT) \
	-X aptask/internal/protocol.BuildDate=$(BUILD_DATE) \
	-X aptask/internal/protocol.ReleaseRepo=$(RELEASE_REPO)

all: build-web build-server build-cli

build: build-server build-cli

build-server:
	@mkdir -p $(BINARY_DIR)
	go build -trimpath -ldflags "$(LDFLAGS)" -o $(BINARY_DIR)/aptask-server ./cmd/server

build-cli:
	@mkdir -p $(BINARY_DIR)
	go build -trimpath -ldflags "$(LDFLAGS)" -o $(BINARY_DIR)/aptask ./cmd/aptask

build-web:
	cd web && npm run build

test:
	go vet ./...
	go test -race ./...

dev-server:
	go run ./cmd/server

dev-web:
	cd web && npm run dev

install-cli: build-cli
	mkdir -p $(HOME)/.local/bin
	cp $(BINARY_DIR)/aptask $(HOME)/.local/bin/aptask
	@echo "Installed aptask to $(HOME)/.local/bin/aptask"

docker-build:
	docker build \
		-f deploy/Dockerfile \
		--build-arg APTASK_VERSION=$(VERSION) \
		--build-arg APTASK_COMMIT=$(COMMIT) \
		--build-arg APTASK_BUILD_DATE=$(BUILD_DATE) \
		-t aptask-server:local .

release-snapshot:
	goreleaser release --snapshot --clean

clean:
	rm -rf $(BINARY_DIR) web/dist dist
