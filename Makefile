# WellBoard Makefile.
#
# Docker Go toolchain; cross-build caches live under .build/.

GO_IMAGE ?= golang:1.23-alpine

# Single source of truth for the release version (scripts/cross-compile.sh,
# the packaging scripts and packaging/openwrt/Makefile read the same file).
VERSION := $(shell cat VERSION)

GO_DOCKER := docker run --rm -v $(CURDIR):/app -w /app \
  -e GOFLAGS=-mod=readonly \
  -e CGO_ENABLED=0 \
  -e GOCACHE=/tmp/gocache \
  -e GOPATH=/tmp/gopath \
  $(GO_IMAGE)

.PHONY: build test vet fmt lint run clean cross verify-versions manifest

build:
	$(GO_DOCKER) go build -ldflags "-X main.version=$(VERSION)" -o wellboard ./cmd/wellboard-v0

test:
	$(GO_DOCKER) go test ./...

vet:
	$(GO_DOCKER) go vet ./...

fmt:
	$(GO_DOCKER) gofmt -l -w $(shell git ls-files "*.go")

# lint: fail if any .go file is not gofmt-clean, then go vet.
# golangci-lint is deferred (needs a custom image); see docs/DECISIONS.md (D4).
lint:
	$(GO_DOCKER) sh -c 'files=$$(gofmt -l $(shell git ls-files "*.go")); if [ -n "$$files" ]; then echo "gofmt: files need formatting (run: make fmt)"; echo "$$files"; exit 1; fi'
	$(GO_DOCKER) go vet ./...

run:
	$(GO_DOCKER) go run -ldflags "-X main.version=$(VERSION)" ./cmd/wellboard-v0 serve

verify-versions:
	@grep -Ex '[0-9]+[.][0-9]+[.][0-9]+' VERSION
	@test $$(wc -l < VERSION) -eq 1
	@grep -Fxq 'PKG_VERSION:=$$(strip $$(shell cat $$(CURDIR)/../../../VERSION))' packaging/openwrt/luci-app-wellboard/Makefile
	@grep -Fxq 'PKG_VERSION:=$$(strip $$(shell cat $$(CURDIR)/../../VERSION))' packaging/openwrt/Makefile
	@grep -Fq 'echo "PKG_VERSION=$$(cat VERSION)" >> "$$GITHUB_ENV"' .github/workflows/build-matrix.yml
	@! grep -Eq '^[[:space:]]*PKG_VERSION:' .github/workflows/build-matrix.yml

cross: verify-versions
	GO_IMAGE=$(GO_IMAGE) ./scripts/cross-compile.sh

manifest: cross
	. ./scripts/targets.sh; python3 scripts/manifest.py $$ARCHES

clean:
	rm -f wellboard cmd/wellboard/wellboard
	rm -rf .build dist
