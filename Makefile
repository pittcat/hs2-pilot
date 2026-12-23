SHELL := /bin/bash
GO ?= go
NODE ?= node
PYTHON ?= python3
BIN ?= hs2-pilot

.PHONY: all runtime e2e-helpers check build test test-mac test-workflow test-memory test-release test-script-dev clean

all: build

# Install locked TS build dependencies and bundle a single-line IIFE + manifest + SKILL.md into internal/assets.
runtime:
	npm ci --no-audit --no-fund
	$(NODE) tools/build-runtime.mjs

# Build hermetic and real-machine test helpers (no Node needed at runtime by the daemon).
e2e-helpers:
	mkdir -p build
	$(GO) build -o build/e2ehelper ./tests/e2ehelper
	$(GO) build -o build/memrunner ./tests/memrunner
	xcrun swiftc -warnings-as-errors tests/windows/main.swift -o build/testwindows
	xcrun swiftc -warnings-as-errors tests/axprobe/main.swift -o build/axprobe

# Verify embedded artifacts match sources, run TS tests, shared fixtures, go vet and Go tests (hermetic, no live HS2).
check:
	$(NODE) tools/build-runtime.mjs --check
	$(NODE) --test runtime/test/protocol.test.mjs
	$(GO) vet ./...
	$(GO) test ./...

build: runtime
	$(GO) build -trimpath -o $(BIN) ./cmd/hs2-pilot

test: check

# Requires real HS2, hs2, Accessibility permission and interactive GUI session.
test-mac: build e2e-helpers
	$(PYTHON) tests/p0_probe.py artifacts/test-mac-p0
	$(PYTHON) tests/p1_e2e.py artifacts/test-mac-p1

test-workflow: build e2e-helpers
	$(PYTHON) tests/run_workflow.py

test-memory: build e2e-helpers
	IDLE_SEC=$${IDLE_SEC:-300} SHARE_SEC=$${SHARE_SEC:-60} ROUND_IDLE_SEC=$${ROUND_IDLE_SEC:-20} bash tests/run-memory.sh

# Only the final binary is exercised for T18, T21 and T25 in a clean environment without Node/source.
test-release: build e2e-helpers
	$(PYTHON) tests/release_e2e.py

# Real HS2 script-dev loop acceptance: build/diagnostics/inventory/events/rollback/scenarios/soak/cancel/cleanup (writes artifacts/script-dev/).
test-script-dev: build e2e-helpers
	$(PYTHON) tests/script_dev_e2e.py artifacts/script-dev-release

clean:
	rm -rf build hs2-pilot
