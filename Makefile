SHELL := /bin/sh
GO ?= go
NPM ?= npm
DB_PATH ?= data/vending.sqlite
export VENDING_DB_PATH ?= $(DB_PATH)

.DEFAULT_GOAL := check

.PHONY: dev migrate seed test test-integration test-e2e lint build check
.PHONY: backend-build frontend-deps frontend-test go-lint frontend-lint typecheck test-race

dev: backend-build frontend-deps
	@bin/vending seed
	@set -eu; \
		bin/vending serve & backend_pid=$$!; \
		trap 'kill "$$backend_pid" 2>/dev/null || true; wait "$$backend_pid" 2>/dev/null || true' EXIT; \
		trap 'exit 130' INT; trap 'exit 143' TERM; \
		api_addr="$${VENDING_ADDR:-127.0.0.1:8080}"; \
		case "$$api_addr" in \
			:*) api_addr="127.0.0.1$$api_addr" ;; \
			0.0.0.0:*) api_addr="127.0.0.1:$${api_addr##*:}" ;; \
			'['::']':*) api_addr="[::1]:$${api_addr##*:}" ;; \
		esac; \
		api_url="http://$$api_addr"; retries=0; \
		until curl --fail --silent --max-time 1 "$$api_url/api/state" >/dev/null; do \
			kill -0 "$$backend_pid" 2>/dev/null && [ "$$retries" -lt 30 ] || \
				{ printf '%s\n' 'Vending API did not start.' >&2; exit 1; }; \
			retries=$$((retries + 1)); sleep 0.2; \
		done; \
		VITE_API_TARGET="$${VITE_API_TARGET:-$$api_url}" \
			$(NPM) --prefix frontend run dev -- --host 127.0.0.1 --strictPort

migrate: backend-build
	bin/vending migrate

seed: backend-build
	bin/vending seed

test: frontend-test
	cd backend && $(GO) test ./internal/... ./cmd/...

test-integration:
	cd backend && $(GO) test -count=1 ./tests/integration/...

test-e2e: frontend-deps
	$(NPM) --prefix frontend run test:e2e

lint: go-lint frontend-lint

build: backend-build frontend-deps
	$(NPM) --prefix frontend run build

check: lint test-race typecheck frontend-test build

backend-build:
	mkdir -p bin
	cd backend && $(GO) build -buildvcs=false -o ../bin/vending ./cmd/vending

frontend-deps: frontend/node_modules/.package-lock.json

frontend/node_modules/.package-lock.json: frontend/package.json frontend/package-lock.json
	$(NPM) --prefix frontend ci

frontend-test: frontend-deps
	$(NPM) --prefix frontend run test

go-lint:
	@cd backend && files="$$(gofmt -l .)"; if [ -n "$$files" ]; then printf '%s\n' "$$files"; exit 1; fi
	cd backend && $(GO) vet ./...

frontend-lint: frontend-deps
	$(NPM) --prefix frontend run lint

typecheck: frontend-deps
	$(NPM) --prefix frontend run typecheck

test-race:
	cd backend && $(GO) test -race ./...
