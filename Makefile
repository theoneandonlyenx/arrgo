.PHONY: all build build-frontend build-backend run dev start install-air clean help typecheck test verify repo-check check-toolchain

all: help

build: build-frontend build-backend

build-frontend:
	@echo "Building frontend"
	cd frontend && bun install --frozen-lockfile && bun run build

build-backend:
	@echo "Building backend"
	go build -o arrgo ./cmd/arrgo

typecheck:
	@echo "Type-checking frontend"
	cd frontend && bun install --frozen-lockfile && bun run typecheck
	@echo "Vetting backend"
	go vet ./...
	@test -z "$$(gofmt -l cmd internal tests)" || { echo "Run gofmt -w on:"; gofmt -l cmd internal tests; exit 1; }

test:
	@echo "Running tests"
	go test ./...
	cd frontend && bun test

check-toolchain: scripts/check-toolchain.sh
	./scripts/check-toolchain.sh

repo-check: scripts/check-repo-clean.sh
	./scripts/check-repo-clean.sh

verify:
	$(MAKE) check-toolchain
	$(MAKE) build
	$(MAKE) typecheck
	$(MAKE) test
	$(MAKE) repo-check
	@echo "Verify passed"

run:
	@echo "Starting ArrGo"
	./arrgo

dev:
	@if command -v air > /dev/null; then \
		air; \
	else \
		echo "Air is not installed, running without watch mode"; \
		$(MAKE) build-backend run; \
	fi

start: build run

install-air:
	@echo "Installing Air"
	go install github.com/air-verse/air@latest

clean:
	@echo "Cleaning up"
	rm -f arrgo
	rm -rf tmp internal/web/static

help:
	@echo "ArrGo Development Commands:"
	@echo "  make build          - Build both frontend and backend"
	@echo "  make build-frontend - Build frontend only"
	@echo "  make build-backend  - Build backend only"
	@echo "  make typecheck      - Type-check frontend (tsc), go vet and gofmt check"
	@echo "  make test           - Run the Go and frontend test suites"
	@echo "  make verify         - Clean-checkout gate: toolchain, build, typecheck, test, repo hygiene"
	@echo "  make dev            - Start backend with live reload"
	@echo "  make start          - Build everything and start it (static)"
	@echo "  make install-air    - Install the Air live-reload tool"
	@echo "  make clean          - Remove build binary, tmp, and frontend output"
