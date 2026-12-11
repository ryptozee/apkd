VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -X main.version=$(VERSION)

.PHONY: help test test-race test-live vet lint vuln build run release-snapshot

help:          ## list targets
	@grep -E '^[a-zA-Z_-]+:.*## ' $(MAKEFILE_LIST) | \
		awk 'BEGIN {FS = ":.*## "}; {printf "  %-17s %s\n", $$1, $$2}'

test:          ## hermetic unit tests (no network)
	go test ./...

test-race:     ## hermetic unit tests with the race detector
	go test -race ./...

test-live:     ## tests against real Google Play (anonymous; no account needed; never in CI)
	APKD_LIVE=1 go test -tags live ./...

vet:           ## go vet
	go vet ./...

lint: vet      ## fail if any file needs gofmt, then go vet
	@out="$$(gofmt -l $$(go list -f '{{.Dir}}' ./...))"; if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

vuln:          ## check dependencies for known vulnerabilities
	go run golang.org/x/vuln/cmd/govulncheck@latest ./...

build:         ## build bin/apkd with VERSION injected
	go build -ldflags "$(LDFLAGS)" -o bin/apkd ./cmd/apkd

# Listens on 127.0.0.1:8080 by default. Pass flags with ARGS, e.g.
#   make run ARGS='-addr 127.0.0.1:9090 -keys-file keys.txt -rate 10'
# Every flag also has an APKD_* environment variable; see ./bin/apkd -h.
run: build     ## build and run the HTTP API (ARGS='...')
	./bin/apkd $(ARGS)

release-snapshot: ## local release build into dist/ (never publishes)
	goreleaser release --snapshot --clean
