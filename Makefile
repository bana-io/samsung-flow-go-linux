CC ?= gcc
CXX ?= g++
GO ?= go
BINDIR ?= bin

.PHONY: all build test lint fmt-check clean

all: lint test build

build:
	@mkdir -p $(BINDIR)
	CC="$(CC)" CXX="$(CXX)" $(GO) build ./...
	@if [ -d ./cmd/samsung-flowd ]; then CC="$(CC)" CXX="$(CXX)" $(GO) build -o $(BINDIR)/samsung-flowd ./cmd/samsung-flowd; fi
	@if [ -d ./cmd/samsung-flow ]; then CC="$(CC)" CXX="$(CXX)" $(GO) build -o $(BINDIR)/samsung-flow ./cmd/samsung-flow; fi

test:
	CC="$(CC)" CXX="$(CXX)" $(GO) test -race -count=1 ./...

lint: fmt-check
	CC="$(CC)" CXX="$(CXX)" $(GO) vet ./...

fmt-check:
	@unformatted=$$(gofmt -l .); \
	if [ -n "$$unformatted" ]; then \
		echo "Unformatted Go files:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi

clean:
	rm -rf $(BINDIR)
