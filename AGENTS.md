# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Non-Negotiable Rules

1. **Document sync**: `CLAUDE.md` and `AGENTS.md` must always have identical content. Whenever either file is updated for any reason (including this rule, commands, architecture, or deployment steps), immediately copy the exact same content to the other file. Never leave one stale or edit only one.
2. **Local deployment after every update**: after any code/runtime/help/SKILL change, rebuild and replace the local binary, service, and skill (see the next section). Overwrite the old installed skill with the new one ("以旧换新").
3. **CLI–Skill adaptation**: whenever CLI commands, flags, defaults, JSON output, exit codes, error codes, permissions, or recovery workflows change, review and update `skills/hs2-pilot/SKILL.md` in the same change. All affected examples and procedures must work against the updated CLI; regenerate the embedded skill with `make runtime` and replace the installed skill before completion. If a CLI change genuinely has no Agent-visible effect, record that conclusion in the change summary.
4. **No unauthorized branch creation**: never create a git branch without the user's explicit permission. Do not proactively create branches; work on the current branch unless the user explicitly asks for a new one.

## Project Overview

**hs2-pilot** is a macOS-only resident service, CLI, and Streamable HTTP MCP server for safely inspecting and controlling **Hammerspoon 2 (`hs2`)** windows. It supports window listing/focus, saved layouts and split/restore operations, offline `hammerspoon.d.ts` API search, isolated development-config reload, and agent notifications.

- **Hammerspoon 2 / `hs2` and TypeScript/JavaScript only.** Legacy `hs`, Lua, SSH desktops, and cross-Space/multi-display layouts are unsupported despite the repository path.
- Production is a single Go binary. Node, npm, TypeScript, and esbuild are build-time/indexing dependencies only.
- Security model: loopback-only HTTP (`127.0.0.1:17321` default), per-token scopes (`inspect`, `titles`, `layout`, `dev`, `notify`), feature flags, private file permissions (`0700` dirs / `0600` secrets), single-instance lock, and serialized tool execution.
- `hammerspoon2-mcp-development-plan.md` is the authoritative (Chinese) design/phase specification (P0–P5, acceptance gates, error codes, resource budgets). Current behavior is defined by code, `internal/cli/help.go`, and `skills/hs2-pilot/SKILL.md`.

## Local Deployment Rule — After Every Update

After completing **any** change (code, runtime bundle, help text, or `SKILL.md`), replace the local installation before reporting completion. Do not leave an old binary, old running service, or old installed skill in place.

1. **Verify and build**:
   ```bash
   make check && make build
   ```
   `make build` regenerates embedded assets and writes `./hs2-pilot` (current LaunchAgent path is `/Users/pittcat/Dev/lua/hs2-pilot/hs2-pilot`).
2. **Replace the installed binary and local service**: read `ProgramArguments[0]` from `~/Library/LaunchAgents/local.hs2-pilot.daemon.plist`. If the built binary's destination is not `./hs2-pilot`, atomically copy it there (`install -m 0755 ./hs2-pilot <installed-path>`). Then run `hs2-pilot service install` (if plist/LaunchAgent missing or changed) or `hs2-pilot service restart` (otherwise), and verify with `hs2-pilot service status --json` and `hs2-pilot health --json`. The running daemon must use the newly built binary; never leave the previous process serving.
3. **Replace-install the local skill (overwrite old with new)**:
   - Export/refresh the new embedded skill to the user skill directories: `~/.agents/skills/hs2-pilot/SKILL.md` and `~/.claude/skills/hs2-pilot/SKILL.md` (on this machine `~/.claude/skills` commonly symlinks shared skills to `../../.agents/skills/<name>`, e.g. link `~/.claude/skills/hs2-pilot -> ../../.agents/skills/hs2-pilot`; also update any other existing `hs2-pilot/SKILL.md` copy found under user skill dirs).
   - `hs2-pilot skill install --dir <parent>` refuses to overwrite an existing file whose content differs. For an explicit update ("以旧换新"), remove or back up only the old `hs2-pilot` skill file, then install from the newly built binary (`hs2-pilot skill install --dir ~/.agents/skills`, or write `hs2-pilot skill show` output to the target). Never touch unrelated skills or other files in those directories.
4. **Keep docs synced**: if `CLAUDE.md` or `AGENTS.md` changed, copy the identical content to the other file.

## Build, Check, and Test

Requires Go 1.27+ (module `hs2-pilot`, `go 1.27.5`) and Node.js for runtime builds/tests. Real GUI/E2E tests additionally require Hammerspoon 2, `hs2`, an interactive macOS session, Accessibility permission, and sometimes tmux/apps used by the scripts.

```bash
make runtime     # npm ci --no-audit --no-fund && node tools/build-runtime.mjs (tsc --noEmit, bundle, update internal/assets)
make check       # runtime --check + node --test protocol fixtures + go vet ./... + go test ./...
make build       # make runtime, then go build -trimpath -o hs2-pilot ./cmd/hs2-pilot
make test        # alias for make check
make clean       # remove build/ and hs2-pilot
```

Focused checks:

```bash
# Type-check TS only (tsconfig has an explicit files[] list)
node_modules/.bin/tsc --noEmit -p tsconfig.json

# Runtime protocol fixtures only
node --test runtime/test/protocol.test.mjs
node --test --test-name-pattern="protocol fixture" runtime/test/protocol.test.mjs

# Go unit tests (single package / single test)
go test ./...
go vet ./...
go test ./internal/layout -run TestName -v
```

GUI / hardware-dependent tests (these talk to the live service and real HS2; never substitute mocks as real-machine evidence):

```bash
make test-mac       # tests/p0_probe.py, tests/p1_e2e.py
make test-workflow  # tests/p2_e2e.py, p3_e2e.py, p4_e2e.py, p5_e2e.py
make test-memory    # builds build/memrunner, runs tests/run-memory.sh (daemon must be running)
make test-release   # tests/release_e2e.py (clean binary-only release checks)
make test-script-dev # tests/script_dev_e2e.py (real HS2 script-dev loop + scenarios + soak gates; restores daily config)
```

E2E helpers are built by `make e2e-helpers` (`build/e2ehelper`, `build/memrunner` via `go build`, and `build/testwindows`, `build/axprobe` via `xcrun swiftc -warnings-as-errors`); `test-mac`, `test-workflow`, `test-memory`, and `test-release` depend on it. `make test-workflow` runs `tests/run_workflow.py` over P2, P2-preview (`tests/preview_e2e.py`), P3, P4, and P5; statuses are only `pass` or `fail` (no BLOCKED special case), and it exits 0 iff every step exits 0. P5 uses zero-client isolated tmux plus the resident module's `invokeCallbackForTest` (real HTTP callback and focus readback) with no banner click or `pty.fork` gate; `preview_e2e.py` tests `layout preview` `status/open/exit` + `layout restore` directly without Neovim. `make check` runs asset drift check + Node fixtures + `go vet` + `go test` without touching live HS2; `make build` depends on `runtime` (`npm ci` + bundling). Some scripts hard-code machine-specific paths/apps (Kaku, Chrome, tmux); inspect both exit codes and `results.json`.

### Generated assets rule

`internal/assets/pilot.js`, `manifest.json`, `SKILL.md`, `notify-module.js`, and `templates.json` are **generated** by `tools/build-runtime.mjs` from `runtime/src/`, `skills/hs2-pilot/SKILL.md`, `examples/templates/`, and `runtime/types/hammerspoon.d.ts` (templates are type-checked against `hammerspoon.d.ts` and API symbols cross-checked at build time). Never hand-edit them — edit the source and run `make runtime`. `make check` fails if embedded assets are stale. `skills/hs2-pilot/SKILL.md` is the source copied into `internal/assets/SKILL.md`. `runtime/types/hammerspoon.d.ts` is the local declaration baseline (recorded in manifest); change only intentionally and rebuild.

## Architecture

### Request flow

```
Agent --Streamable HTTP /mcp--> Go daemon (internal/server + daemon)
Agent --CLI subcommand-------> internal/client (MCP client) --> same daemon
Daemon -> internal/queue (serial, max 16) -> internal/policy scope check
       -> internal/bridge -> exec hs2 --no-prompt, one-line JS expression
       -> embedded pilot.js runs inside HS2 -> single-line JSON response
```

- `cmd/hs2-pilot/main.go` → `internal/cli.Main` only.
- `internal/cli`: command parsing, global flags `--config-dir`, `--token-file`, `--json`. Business commands (`window`, `screen`, `layout`, `health`, `api search/inspect`, `dev reload/status/diagnostics`, `notify ...`) load config/token and call the daemon via `internal/client`. Local-only commands (`config`, `token`, `service`, `doctor`, `skill`, `mcp config`, `api index`, `dev setup/build`, `notify module`) run without the daemon. Exit codes: 0 success, 2 invalid arguments, 1 other/operational failure; JSON errors include `code`, `message`, optional `recovery`/`details`.
- `internal/server/http.go`: stateless Streamable HTTP MCP handler (`/mcp`), `/healthz`, plus `/v1/events` and `/v1/notify/clicked`. Security middleware enforces IPv4 loopback Host, Origin allowlist, Bearer token → `config.ResolvePrincipal` (SHA-256 lookup), and per-route scope. Tool schemas and annotations are static in `toolSpecs()`; `isReadOnlyTool` drives annotations. Servers are cached per principal/scope set.
- `internal/server/app.go`: `RunTool` checks `policy.CanCall` then submits to the scheduler; `runToolInner` implements every tool, validating args with strict `decodeArgs`, and calls `Bridge.Call` (or `layout.Manager`, `apiindex.Reader`, `devcfg.Manager`, `notify.Manager`). Tool responses wrap data with `ok`/`requestId`; failures become `CallToolResult{IsError: true, StructuredContent: {code,message,recovery,details,outcomeUnknown}}`.
- `internal/queue`: single worker executes jobs serially; capacity 16; overload → `BUSY`; canceled queued/active requests are not executed. Panics become `INTERNAL_ERROR`.
- `internal/bridge/bridge.go`: wraps `pilot.js` into `(function(){<pilot.js>;return __hs2Pilot.run(JSON.parse(<string literal>),<bundleId>);})()` and feeds it to `hs2 --no-prompt` on stdin, no shell. Limits: request 64 KiB, output 1 MiB, read timeout 3 s, write timeout 5 s. Parses stdout lines, requires exactly one response matching `requestId`, `protocolVersion`, and `bundleId`; stray/wrong-ID/malformed lines are protocol errors. Write ops (`windows.applyFrames`, `window.focus`, `preview.bridge`, `notify.enqueue`, `config.reload`) report `outcomeUnknown` on timeout.
- `internal/protocol/protocol.go` and `runtime/src/protocol.ts`: mirrored request validation (version=1, requestId regex, allowed op fields, strict unknown-field rejection, finite numeric bounds). Both must stay in sync with shared examples in `protocol/fixtures.json`, tested by `internal/protocol/protocol_test.go` and `runtime/test/protocol.test.mjs`. `protocol.DecodeStrict` rejects unknown fields and trailing JSON.
- `runtime/src/main.ts` dispatches ops; `windows.ts` wraps HS2 APIs and returns plain JSON (`windowJSON`, `listWindows`, `listScreens`, `inspectWindows`, `focusWindow`, `applyFrames`, `splitRects`, `previewBridge`, `healthData`). `notify-module.ts` is a separate resident CommonJS module (`globalThis.__hs2PilotNotify`) whose notification callback POSTs `/v1/notify/clicked`. Runtime sources are ES modules with named exports, `PilotError(code, message, recovery)`, and no Node globals (`types: []`); HS2 ambient globals come from `runtime/types/hammerspoon.d.ts`.
- `internal/assets/assets.go` embeds generated assets. `internal/daemon/run.go` verifies embedded `pilot.js` SHA-256 equals `manifest.bundleId`, acquires the per-user `flock` single-instance lock (`~/Library/Caches/hs2-pilot/service.lock`), listens on loopback, serves, and shuts down on signal.
- `internal/config/config.go`: config/credentials in `~/Library/Application Support/hs2-pilot` (override `HS2_PILOT_CONFIG_DIR` or `--config-dir`); `config.json`, `credentials.json` (token SHA-256 only), `credentials/<name>.token` (0600 raw token), permissions enforced (dirs 0700, files 0600), atomic writes. `DiscoverHS2` requires basename `hs2` and verifies `--version`. Default `config init` creates `inspect`, `layout`, `titles` tokens; feature flags default off (`layoutEnabled`, `devEnabled`, `notifyEnabled`, `previewEnabled`) and are read at service startup, so changes require a restart.
- `internal/policy/policy.go`: authoritative tool→scope mapping (`toolScope`). Scopes: `inspect`, `titles`, `layout`, `dev`, `notify`. CLI cannot elevate; hidden tools are omitted from `tools/list` and rejected by `CanCall`.
- `internal/layout`: per-principal snapshots (`snapshots/<principal>/<id>.json`, 0600, 24 h expiry, atomic, history). `Manager.Save/Split/Restore` implement pending-snapshot append with cached browser candidates, strict window identity/state/screen/Space/topology conflict checks, `ComputeSplit` geometry, rollback on split failure/conflict, idempotent restore, focus restoration and readback verification. Uses `windows.inspect`, `windows.applyFrames`, `window.focus`, `window.focused`, `window.list`, `screen.list`. Persistent state is JSON only (no database); in-memory state lives in `App`, `Queue`, and feature managers.
- `internal/devcfg`: isolated test-config build/reload/dev-loop. `build.go` is the shared Builder (`Manager.Build` -> `hs2_dev_build`, CLI `dev build` via MCP queue, server-generated `buildId`, fixed `tools/build-config.mjs`, `entry` relative `.ts` inside `devProjectDir`, 60s timeout, structured `details.diagnostics`, `deployed:false`); `devBuildCommand` config field is never executed and `dev setup` clears it. `Manager.Test` (`hs2_dev_test`) runs fixed scenarios and pure Node unit tests in `<devProjectDir>/test` inside the serial queue (must call Manager methods directly, never `App.RunTool` which would deadlock the queue). `versions.go` stores verified bundles in `<devTestConfigDir>/versions/` (cap 5, active/previous protected). `diagnose.go`/`evidence.go` implement read-only `diagnose` and redacted `diagnostics/<runId>` bundles; `capabilities.go` handles `hs2_capabilities`, embedded `templates.json` and create-only scaffold. `bootstrap.go` generates a test `init.js` (starts `hs.ipc.start()` then requires `bundle.js`); `manager.go` validates paths/no symlinks/refuses daily config dirs, runs `node --check` on candidate, atomically swaps active bundle (backing up prev), triggers `config.reload`, polls `dev.status` for new runtimeId/expected buildId/ready (15 s), verifies a real window query, and restores prev from disk on failure. Failure codes distinguish `SYNTAX_CHECK_FAILED`, `RUNTIME_INIT_FAILED`, `BUILD_ID_MISMATCH`, `IPC_UNREACHABLE`, `RELOAD_TIMEOUT`.
- `internal/apiindex`: reads the JSON index produced offline by `tools/index-api.mjs` (TypeScript Compiler API over local `hammerspoon.d.ts`); search/inspect are offline and report `stale` when d.ts hash changed. Public tool permissions never change on reindex.
- `internal/notify`: event endpoint with dedup (7 days, 4096 cap), validates event fields and tmux server allowlist, checks terminal window exists/PID, enqueues HS2 notification through resident module, records local history (max 200 items); click handler verifies shared secret, re-validates tmux session/window/pane/client mapping and window PID before focusing.
- `internal/doctor`: offline diagnostics distinguishing missing config, bad hs2 path, app not running, IPC disabled/unavailable, Accessibility permission, service offline, and auth mismatch.
- `internal/service`: LaunchAgent plist (`~/Library/LaunchAgents/local.hs2-pilot.daemon.plist`, label `local.hs2-pilot.daemon`) and `launchctl` install/start/stop/restart/uninstall/status.

### Key directories

| Path | Responsibility |
|---|---|
| `cmd/hs2-pilot/` | Thin binary entry point. |
| `internal/cli/` | Command parsing, help (`help.go`), local admin commands, composition root (`admin.go:setupAppComponents`). |
| `internal/server/` | MCP tool specs, HTTP middleware/routes, `App.RunTool` dispatch, feature gates. |
| `internal/policy/` | Tool-to-scope mapping (`policy.go`). |
| `internal/queue/` | Single-worker serialized scheduler. |
| `internal/bridge/`, `internal/protocol/` | HS2 subprocess transport and shared strict protocol definitions/errors. |
| `internal/config/` | Config/credential persistence, permissions, token resolution, `hs2` discovery. |
| `internal/layout/` | Snapshot store, geometry, split/restore, conflict and rollback logic. |
| `internal/devcfg/`, `internal/apiindex/`, `internal/notify/`, `internal/doctor/` | Dev config lifecycle, offline API lookup, notification lifecycle, diagnostics. |
| `internal/service/`, `internal/daemon/` | LaunchAgent handling and resident service lifecycle/locking. |
| `internal/assets/` | Generated embedded assets. Do not edit directly. |
| `runtime/src/`, `runtime/types/` | TypeScript executed inside HS2 and ambient declarations. |
| `runtime/test/` | Node protocol/runtime tests. |
| `protocol/fixtures.json` | Shared Go/TS protocol contract fixtures. |
| `tools/` | `build-runtime.mjs`, `build-config.mjs`, `index-api.mjs`. |
| `skills/hs2-pilot/SKILL.md` | Source agent/operator guide copied into embedded assets. |
| `tests/` | Real-macOS Python E2E/memory scripts and Go/Swift helper sources. |
| `examples/` | Example Codex hook and isolated test-config bundle. |
| `artifacts/` | Historical E2E evidence (`results.json`, `trace.jsonl`, environment data). |
| `hammerspoon2-mcp-development-plan.md` | Design, P0–P5 gates, security/validation rules, memory budgets, regression cases. |

### Development tools

- `tools/build-runtime.mjs`: runs `tsc --noEmit`, esbuild bundles `runtime/src/main.ts` as minified single-line IIFE (`globalName: __hs2Pilot`, target es2020), computes `bundleId = sha256(pilot.js)`, writes manifest/assets, also builds `notify-module.js`. `--check` verifies embedded outputs match sources.
- `tools/build-config.mjs`: builds isolated test-config TypeScript bundles with `--build-id`, first runs strict `tsc --noEmit` type checking then syntax-checks via `node --check`, and atomically replaces output only when both pass (type/compile failure leaves prior candidate and running bundle untouched).
- `tools/index-api.mjs`: parses `hammerspoon.d.ts` with the TypeScript compiler API, emits symbol index, candidate/needsReview schemas (manual whitelist), and diff against previous index.
- `examples/test-config/src/bundle.ts`: sample P4 business bundle; `examples/agent-hook/codex-notify.py`: example Codex hook posting to `/v1/events`.
- `skills/hs2-pilot/SKILL.md`: user-facing agent guide, embedded into binary and exported by `hs2-pilot skill show` / `skill install`.

## Code Conventions & Common Patterns

- **Go layout:** one lowercase package per concern under `internal/`; constructors (`NewApp`, `NewManager`, `NewScheduler`, `bridge.New`) wire dependencies. Tests live beside implementation as `*_test.go` in the same package.
- **Dependency injection:** consumers declare small interfaces or injectable function fields (`layout.Caller`, `bridge.Runner`, `notify.SubmitFunc`, `notify.TmuxRunner`, server `APIReader`/`DevController`/`NotifyService`). `internal/cli/admin.go:setupAppComponents` wires real components; tests inject fakes without touching a live `hs2`.
- **Errors:** use `protocol.E(code, message, recovery)` / `*protocol.CodedError` and `*bridge.CallError` with `OutcomeUnknown` where applicable. MCP errors return `isError: true` with structured `{ok:false, code, message, recovery, details}`. CLI exit codes: `0` success, `2` argument/request errors, `1` otherwise.
- **Strict validation:** `protocol.DecodeStrict` rejects unknown fields and trailing JSON. Validation is duplicated intentionally in Go (`internal/protocol`) and TypeScript (`runtime/src/protocol.ts`); reject non-finite numbers, oversized payloads, and shell/eval injection fields. Do not weaken server-side scope checks based on client/CLI arguments.
- **TypeScript runtime:** strict, `noEmit`, `types: []`, explicit `tsconfig.json` `files[]` list — add any new source file there. Access HS2 through ambient globals. `typescript` is pinned at 5.9.3; esbuild at 0.28.2.
- **Tooling:** no CI, linter, formatter, or coverage config; static gates are `go vet ./...`, strict `tsc --noEmit`, and `tools/build-runtime.mjs --check`.

## Change Checklists

- **Adding/changing a CLI command**: update parsing and `internal/cli/help.go`, tests, and `skills/hs2-pilot/SKILL.md` together. Check every affected command example, flag, default, JSON field, exit/error code, token/scope requirement, and recovery step against the real CLI output. Run `make runtime` to regenerate the embedded skill, then replace the installed skill as required above.
- **Adding/changing an MCP tool**: update `policy.toolScope`, `server.toolSpecs()` (`http.go`, schema + annotations), `App.runToolInner` (`app.go`, validation + dispatch), and corresponding CLI wiring/help in `internal/cli` if user-callable, plus `SKILL.md` and tests. Keep permissions static and dual-checked (list + execution).
- **Adding/changing a protocol op**: update Go `internal/protocol` (`opFields` + `validateArgs`), TS `runtime/src/protocol.ts` (`OPS` + `validateArgs`), `runtime/src/main.ts` dispatch, `bridge.IsWriteOp` if it writes (currently includes `dev.scenario`), and `protocol/fixtures.json`; run both fixture suites. Then `make runtime`.
- **Changing TS runtime**: edit `runtime/src/*.ts`, update `runtime/types/hammerspoon.d.ts` only if needed, add any new file to `tsconfig.json` `files[]`, then `make runtime && make check`. Do not edit `internal/assets/*` manually.
- **Extending config**: update struct fields, defaults in `config.Init`, validation, help text in `internal/cli/help.go`, and tests.
- **Persistence:** write JSON atomically with private permissions (`config.AtomicWrite`); scope snapshots, histories, and dedup state by principal where applicable. All transient state must stay under the config dir or `~/Library/Application Support/hs2-pilot/`.

## Constraints and Conventions

- Never allow arbitrary code execution through MCP or CLI arguments: no shell invocation, no caller-supplied commands, no arbitrary file writes. All HS2 calls go through the fixed op table with JSON data passed as string literals (escape line breaks/U+2028/U+2029).
- Never log, print, or place tokens in URLs/CLI flags/help. Token files must be 0600. Snapshots are isolated per principal; cross-identity access must fail.
- Do not silently adopt legacy `hs`/Lua or replace windows by title. Write outcomes that are unknown must report `outcomeUnknown`/`OUTCOME_UNKNOWN` and require readback, never blind retries.
- P4/P5 tests mutate the user's test HS2 config location and launchd service; they restore state in `finally`. Never overwrite the daily `init.js`.
- GUI E2E claims require real `hs2`/Hammerspoon 2 runs; report failures/BLOCKED honestly with artifacts under `artifacts/<run>/` (`environment.json`, `results.json`, traces, geometry evidence, REPORT when required).
