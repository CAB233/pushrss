GO ?= go
NUB ?= nub
BIN ?= bin/pushrss
LDFLAGS ?= -s -w

.PHONY: dev build-web build fmt-check fix-check test-go test-race test-web test verify e2e migrate backup

dev:
	@trap 'kill 0' INT TERM EXIT; \
	$(GO) run ./cmd/pushrss & \
	$(NUB) --cwd web run dev & \
	wait

build-web:
	$(NUB) --cwd web run build

build: build-web
	@mkdir -p $(dir $(BIN))
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags="$(LDFLAGS)" -o $(BIN) ./cmd/pushrss

fmt-check:
	@unformatted="$$(gofmt -l $$(find . -path ./node_modules -prune -o -path ./web/node_modules -prune -o -name '*.go' -print))"; \
	if [ -n "$$unformatted" ]; then \
		echo "Unformatted Go files:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi

fix-check:
	CGO_ENABLED=0 $(GO) fix -diff ./...

test-go:
	CGO_ENABLED=0 $(GO) vet ./...
	CGO_ENABLED=0 $(GO) test ./...

test-race:
	CGO_ENABLED=1 $(GO) test -race ./...

test-web:
	$(NUB) --cwd web run typecheck
	$(NUB) --cwd web run test

test: test-go test-web

verify: fmt-check fix-check test-go test-web build

e2e: build-web
	$(NUB) --cwd web run e2e

migrate:
	$(GO) run ./cmd/pushrss migrate

backup:
	$(GO) run ./cmd/pushrss backup $(BACKUP_PATH)
