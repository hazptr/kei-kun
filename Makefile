# Developer entry points. CI runs the same targets (.github/workflows/ci.yml).

GOLANGCI_LINT_VERSION := v2.16.0
# golangci-lint must be built with at least the Go version it analyses, so build it with
# the toolchain go.mod asks for.
GO_TOOLCHAIN := $(shell awk '/^toolchain /{print $$2}' go.mod)
GOLANGCI_LINT := GOTOOLCHAIN=$(GO_TOOLCHAIN) go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
# sqlc (ADR 0005), built like golangci-lint. Without cgo it runs Postgres's parser as WebAssembly,
# so no C compiler is needed.
SQLC_VERSION := v1.31.1
SQLC := GOTOOLCHAIN=$(GO_TOOLCHAIN) CGO_ENABLED=0 go run github.com/sqlc-dev/sqlc/cmd/sqlc@$(SQLC_VERSION)
# tygo (ADR 0006 §12): the dashboard API's TypeScript types from the api.go files tygo.yaml
# lists, built like sqlc; no Node needed.
TYGO_VERSION := v0.2.21
TYGO := GOTOOLCHAIN=$(GO_TOOLCHAIN) go run github.com/gzuidhof/tygo@$(TYGO_VERSION)

# The image reader (ADR 0028) is a Go module of its own; its engine needs a Go experiment.
OCR := cd ocr && GOEXPERIMENT=simd GOTOOLCHAIN=$(GO_TOOLCHAIN)
OCR_LINT := $(OCR) go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

# pnpm in web/: the local one, else in a container at web/.node-version (scripts/web-pnpm).
WEB_PNPM := scripts/web-pnpm

IMAGE ?= kei-kun
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

.PHONY: all generate generate-check i18n-check fmt fmt-check vet lint lint-bot lint-ocr test test-bot test-ocr test-db \
	test-scale build docker docker-ocr ocr-models ocr-screens clean hooks help \
	web-install web-lint web-fmt web-test web-build dev-web

## all: Go lint, test and build, then the same for web/ (needs Node and pnpm)
all: lint test build web-lint web-test web-build

## generate: regenerate the query code (sqlc.yaml), the API's TypeScript types (tygo.yaml) and the message accessors (locales/en)
generate:
	$(SQLC) generate
	$(TYGO) generate
	go run ./cmd/i18ngen

## generate-check: fail, printing the diff, if the generated query code or TypeScript types are stale, or an api.go is missing from tygo.yaml; then i18n-check
generate-check:
	$(SQLC) diff
	@missing=0; for f in internal/*/api.go internal/github/*/api.go; do \
		pkg=$$(dirname "$$f"); \
		grep -qx "  - path: github.com/hazptr/kei-kun/$$pkg" tygo.yaml || \
			{ echo "generate-check: $$f has wire types but $$pkg is not in tygo.yaml" >&2; missing=1; }; \
	done; exit $$missing
	@tmp=$$(mktemp -d) && trap 'rm -rf "$$tmp"' EXIT && \
		sed 's|output_path: web/src/api/gen/|output_path: '"$$tmp"'/|' tygo.yaml >"$$tmp/tygo.yaml" && \
		$(TYGO) generate --config "$$tmp/tygo.yaml" && \
		rm "$$tmp/tygo.yaml" && \
		diff -ru --label web/src/api/gen web/src/api/gen "$$tmp" || \
		{ echo "generate-check: web/src/api/gen is stale; run 'make generate'" >&2; exit 1; }
	@$(MAKE) --no-print-directory i18n-check

## i18n-check: the message catalogs' checks (ADR 0007 §9): English metadata, translations against English, markup, length limits, stale message accessors and unused messages; prints each translation's coverage. Go only, no Node
i18n-check:
	go run ./cmd/i18ngen -check

## fmt: rewrite files with gofumpt and gci (the formatters in .golangci.yml)
fmt:
	$(GOLANGCI_LINT) fmt
	$(OCR_LINT) fmt --config ../.golangci.yml

## fmt-check: fail, printing the diff, if any file is not formatted
fmt-check:
	$(GOLANGCI_LINT) fmt --diff

## vet: go vet
vet:
	go vet ./...

## lint: lint-bot and lint-ocr
lint: lint-bot lint-ocr

## lint-bot: fmt-check, go vet, golangci-lint (.golangci.yml, docs/code-standard.md) and the module's own passes (cmd/handlercheck, as a go vet tool)
lint-bot: fmt-check vet
	$(GOLANGCI_LINT) run
	go build -o bin/handlercheck ./cmd/handlercheck
	go vet -vettool=$(CURDIR)/bin/handlercheck ./...

## lint-ocr: format check, go vet and golangci-lint on the image reader's module (ocr/)
lint-ocr:
	$(OCR_LINT) fmt --diff --config ../.golangci.yml
	$(OCR) go vet ./...
	$(OCR_LINT) run --config ../.golangci.yml

## test: test-bot and test-ocr
test: test-bot test-ocr

## test-bot: unit tests with the race detector; database tests skip
test-bot:
	go test -race ./...

## test-ocr: the image reader's tests: what it finds on the test screens, hostile files, its worst-case memory; needs AVX2 on amd64. The race detector runs on all but the engine, whose tests it makes minutes long
test-ocr: ocr-models
	$(OCR) go test -count=1 ./...
	$(OCR) go test -race -count=1 ./internal/imagefile ./internal/server

## ocr-models: the image reader's models into ocr/models, by checksum (ocr/models.sh)
ocr-models:
	ocr/models.sh ocr/models

## ocr-screens: render the image reader's test screens anew (Docker)
ocr-screens:
	ocr/internal/engine/testdata/screens.sh

## test-db: every test, including database integration tests, against a throwaway Postgres container (the version compose runs)
test-db:
	scripts/test-db.sh -race -count=1 ./...

## test-scale: the scale tests (TestScale*: list plans on tables seeded to production size, ADR 0013 §15.4; the host's queue bounds on a simulated clock, ADR 0014 G9) against a throwaway Postgres container; slow
test-scale:
	KEIKUN_TEST_SCALE=1 scripts/test-db.sh -count=1 -p 1 -timeout=60m -run='^TestScale' -v ./...

## build: the binary at ./kei-kun
build:
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -o kei-kun ./cmd/kei-kun

## docker: the production image
docker:
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE):$(VERSION) -t $(IMAGE):latest .

## docker-ocr: the image reader's production image
docker-ocr:
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE)-ocr:$(VERSION) -t $(IMAGE)-ocr:latest ocr

## web-install: install web/'s dependencies from the lockfile (pnpm at package.json's packageManager)
web-install:
	$(WEB_PNPM) install --frozen-lockfile

## web-lint: Biome (format, imports, lint) and tsc --noEmit on web/
web-lint:
	$(WEB_PNPM) run lint

## web-fmt: rewrite web/ files with Biome (format, import order, safe fixes)
web-fmt:
	$(WEB_PNPM) run fmt

## web-test: Vitest
web-test:
	$(WEB_PNPM) run test

## web-build: the SPA into web/dist
web-build:
	$(WEB_PNPM) run build

## dev-web: Vite dev server on 127.0.0.1:5173, /api, /auth, /favicon.png and /privacy proxied to the bot on 127.0.0.1:8080
dev-web:
	$(WEB_PNPM) run dev

## hooks: use scripts/hooks (pre-commit: format and lint staged Go and web/ files)
hooks:
	git config core.hooksPath scripts/hooks
	@echo "hooks installed: $$(git config core.hooksPath)"

## clean: remove the built binaries (./kei-kun, bin/) and web/dist
clean:
	rm -f kei-kun
	rm -rf bin
	rm -rf web/dist

## help: list targets
help:
	@grep -E '^## ' $(MAKEFILE_LIST) | sed 's/^## //'
