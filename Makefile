VERSION ?= 0.24.1
LDFLAGS := -s -w -X github.com/continuum-dev/continuum/internal/core.Version=$(VERSION)
PLATFORMS := darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64 windows/arm64

.PHONY: build test integration real-agents dist vet docs clean

HOST := $(shell go env GOOS)-$(shell go env GOARCH)
HOST_EXT := $(shell go env GOEXE)
# Binaries go under $TMPDIR, outside the checkout (it may sit in a synced
# folder). Without TMPDIR they go in ./dist, never a shared /tmp another user
# could write to. DIST_DIR=dist builds into ./dist.
DIST_DIR ?= $(if $(strip $(TMPDIR)),$(patsubst %/,%,$(strip $(TMPDIR)))/project-builds/continuum/dist,dist)

# Builds $(DIST_DIR)/continuum-<os>-<arch> for this computer (and links ./continuum when DIST_DIR=dist).
build:
	@mkdir -p "$(DIST_DIR)"
	go build -trimpath -ldflags '$(LDFLAGS)' -o "$(DIST_DIR)/continuum-$(HOST)$(HOST_EXT)" ./cmd/continuum
	@if [ "$(DIST_DIR)" = "dist" ]; then ln -sfn "dist/continuum-$(HOST)$(HOST_EXT)" continuum; fi
	@echo "$(DIST_DIR)/continuum-$(HOST)$(HOST_EXT)"

test:
	go test ./...

vet:
	GOOS=darwin go vet ./...
	GOOS=linux go vet ./...
	GOOS=windows go vet ./...
	GOOS=freebsd go vet ./...

docs:
	scripts/gen-docs.sh

integration:
	scripts/integration-test.sh

real-agents:
	go test -tags realagents ./internal/deliver -run Real -v -count=1

dist:
	@mkdir -p "$(DIST_DIR)"
	@for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; ext=; [ $$os = windows ] && ext=.exe; \
		echo "$(DIST_DIR)/continuum-$$os-$$arch$$ext"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags '$(LDFLAGS)' -o "$(DIST_DIR)/continuum-$$os-$$arch$$ext" ./cmd/continuum || exit 1; \
	done
	@if [ "$(DIST_DIR)" = "dist" ]; then ln -sfn "dist/continuum-$(HOST)$(HOST_EXT)" continuum; fi

clean:
	@for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; ext=; [ $$os = windows ] && ext=.exe; \
		rm -f "$(DIST_DIR)/continuum-$$os-$$arch$$ext" || exit 1; \
	done
	@rm -f "$(DIST_DIR)/SHA256SUMS"
	@if [ "$(DIST_DIR)" = "dist" ] && [ -L continuum ]; then rm -f continuum; fi
	@rmdir "$(DIST_DIR)" 2>/dev/null || true
