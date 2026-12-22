.PHONY: build build-static test test-integration lint clean docker-build docker-build-redos8 schema-check

BINARY    := minio-manager
CMD_PATH  := ./cmd/$(BINARY)

VERSION   := $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
COMMIT    := $(shell git rev-parse --short HEAD 2>/dev/null || echo "none")
DATE      := $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS   := -s -w \
	-X main.version=$(VERSION) \
	-X main.commit=$(COMMIT) \
	-X main.date=$(DATE)

build:
	CGO_ENABLED=0 go build -ldflags="$(LDFLAGS)" -o bin/$(BINARY) $(CMD_PATH)

# Fully static, portable linux/amd64 build with no glibc/NSS dependency.
# CGO_ENABLED=0 + netgo/osusergo force pure-Go networking and user lookups, so
# the binary runs on any x86_64 Linux (incl. scratch/alpine/musl) regardless of
# the host's libc. -extldflags '-static' documents intent (no-op without cgo).
build-static:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
		-trimpath \
		-tags 'netgo osusergo' \
		-ldflags="$(LDFLAGS) -extldflags '-static'" \
		-o bin/$(BINARY)-linux-amd64 $(CMD_PATH)

test:
	go test -race -count=1 ./...

test-integration:
	go test -tags=integration -race -count=1 -timeout=240s ./tests/integration/...

lint:
	golangci-lint run ./...
	golangci-lint run --build-tags=integration ./tests/...

clean:
	rm -rf bin/

IMAGE ?= $(BINARY)
TAG ?= $(VERSION)
DOCKER_BUILD_ARGS = --build-arg "VERSION=$(VERSION)" --build-arg "COMMIT=$(COMMIT)" --build-arg "DATE=$(DATE)"

docker-build:
	docker build $(DOCKER_BUILD_ARGS) -f docker/Dockerfile.scratch -t "$(IMAGE):$(TAG)" .

docker-build-redos8:
	docker build $(DOCKER_BUILD_ARGS) -f docker/Dockerfile.redos8 -t "$(IMAGE):$(TAG)-redos8" .

schema-check:
	go test -count=1 -run '^TestSchemaFields$$' ./internal/config
	python3 scripts/check_schema.py
