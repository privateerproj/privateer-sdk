.PHONY: all build quick test test-race testcov test-cov tidy bench fuzz
.DEFAULT_GOAL := all

all: tidy build test
quick: build
testcov: test-cov

tidy:
	@echo "  >  Tidying go.mod ..."
	go mod tidy

build:
	@echo "  >  Building ..."
	go build ./...

test:
	@echo "  >  Validating code..."
	go vet ./...
	go clean -testcache
	go test ./...

test-race:
	@echo "  >  Validating code (race detector)..."
	go vet ./...
	go clean -testcache
	go test -race ./...

test-cov:
	@echo "Running tests and generating coverage output"
	@go test ./... -coverprofile coverage.out -covermode count
	@echo "Current test coverage : $$(go tool cover -func=coverage.out | grep total | grep -Eo '[0-9]+\.[0-9]+') %"

bench:
	@echo "  >  Running benchmarks ..."
	go test -bench=. -benchmem -run=^$$ ./...

# Run every fuzz target for FUZZTIME each (default 30s). FUZZ narrows the run
# to targets matching a regular expression, e.g. make fuzz FUZZ=Catalog FUZZTIME=5m
FUZZTIME ?= 30s
fuzz:
	@echo "  >  Fuzzing (FUZZTIME=$(FUZZTIME)) ..."
	FUZZTIME=$(FUZZTIME) FUZZ="$(FUZZ)" ./scripts/fuzz.sh
