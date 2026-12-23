# gococo

A zero-intrusion distributed Go **integration coverage + dynamic execution flow** platform built on Go's official `-cover` (`runtime/coverage`), `-toolexec` compiler proxy, an integrated **MCP Server**, and an **offline white-box analyzer** for AI Coding Agents and E2E testing.

## Highlights

- **Zero-Intrusion Build (`gococo build` & Drop-in `GO` Wrapper)**: Uses Go's native `go build -cover -covermode=atomic -toolexec` proxy to inject the runtime agent without touching user source code or `go.mod`. Fully compatible with `//go:embed`, `cgo` (`import "C"`, `//go:nosplit`, custom `-tags`/`-ldflags`/`-pgo`), `go.work`, generics, and Go's build cache. Supports `make GO=/path/to/gococo ...` drop-in usage via `GOCOCO_BUILD_*` env vars.
- **Native CGO Coverage (`--native-cov=gcov|llvm`)**: Online, zero-restart dump and reset of **C / C++ / Rust** coverage counters across the main binary and all loaded `.so` shared libraries via `dl_iterate_phdr` + `dlsym` (`GET /gococo/native`, `POST /gococo/native/clear`, plus unified `POST /gococo/clear`). Pure-Go (`CGO_ENABLED=0`) builds remain 100% dependency-free.
- **Standard Go Coverage (Pull & Push)**: Uses `runtime/coverage` binary data merged via `go tool covdata textfmt`, producing standard profiles compatible with `go tool cover -func` and `-html`. Works on official Go 1.20+ (no custom Go runtime required).
- **Dynamic Execution Flow (`--flow`)**: Compile-time AST instrumentation captures deterministic `caller -> callee` edges (including `interface` dynamic dispatch and closures), cross-goroutine `go` spawns (`async: true`), and exact `err != nil` return origins (`first_error`), with `--min-func-lines` filtering to suppress tiny getter/helper noise.
- **HTTP & gRPC Test Case Isolation**: Automatically extracts `X-Test-ID` from `*http.Request` handlers and `x-test-id` / W3C OTel `traceparent` from gRPC `context.Context` (pure Go stdlib, zero gRPC dependency), propagating across spawned goroutines.
- **High-Throughput Batched SSE & O(1) Ring Buffer**: Periodic + size-triggered batched SSE (`mode=batch&batch_size=1000&flush_ms=100`) with configurable channel buffering (`buf_size=131072`) for lossless streaming under heavy E2E load (`stream_dropped_events = 0`).
- **Offline White-Box Analyzer (`gococo analyze`)**: Cross-joins SSE event streams and coverage profiles to surface **tracing-blind & pprof-blind** signals: swallowed/double-wrapped errors, background context leakage, 0%-coverage feature blind spots, and `<25%` Hit-but-Bailed AI test-generation targets.
- **Built-in MCP Server (`gococo mcp`) & Agent Skill**: Zero-dependency stdio JSON-RPC 2.0 MCP server plus a bundled Agent Skill at [.agents/skills/gococo/SKILL.md](.agents/skills/gococo/SKILL.md).

---

## Quick Start

### 1. Build `gococo` CLI and Central Server

```bash
make build-cli build-server
# Or build a static CLI binary suitable for Linux build containers:
CGO_ENABLED=0 go build -o gococo ./cmd/gococo
```

### 2. Zero-Intrusion Build for Your Service

No changes to your project's source code or `go.mod` are required:

```bash
# Direct CLI usage
./gococo build \
  --flow \
  --flow-pkg=myorg/myrepo/internal/api \
  --min-func-lines=5 \
  -o myservice ./cmd/server

# Or drop-in Makefile replacement (zero Makefile edits)
GOCOCO_RUNTIME_DIR=/path/to/gococo \
GOCOCO_BUILD_FLOW=1 \
GOCOCO_BUILD_FLOW_PKG="myorg/myrepo/internal/api" \
GOCOCO_BUILD_MIN_FUNC_LINES=5 \
make build-go GO=/path/to/gococo/gococo
```

### 3. Run Central Server & Instrumented Service

```bash
# Terminal 1: Start central server
./gococo-server -addr :8080

# Terminal 2: Start your instrumented service
GOCOCO_PORT=6060 ./myservice

# Register service with central server
curl -X POST http://localhost:8080/api/services/register \
  -H "Content-Type: application/json" \
  -d '{"name":"myservice","url":"http://localhost:6060/gococo"}'
```

### 4. Run E2E Tests, Stream Batched SSE & Analyze Results

```bash
# Optional: collect all live events losslessly via batched SSE
curl -sN "http://localhost:6060/gococo/flow/stream?mode=batch&batch_size=1000&flush_ms=100&buf_size=131072" \
  | gzip -1 > /tmp/e2e_flow.sse.gz &

# Tag HTTP requests with X-Test-ID (or gRPC metadata with x-test-id / traceparent)
curl -H "X-Test-ID: tc-checkout-fail" http://localhost:8081/checkout?sku=out-of-stock

# Query compact AI diagnostic summary (format=text | mermaid | json)
curl "http://localhost:6060/gococo/flow/summary?test_id=tc-checkout-fail&format=text"

# Pull merged coverage profile
curl http://localhost:8080/api/coverage/merge > /tmp/coverage.txt
go tool cover -func=/tmp/coverage.txt

# Run offline white-box analyzer (tracing-blind errors + coverage blind spots)
./gococo analyze --sse /tmp/e2e_flow.sse.gz --cov /tmp/coverage.txt --pkg internal/
```

### 5. Native C / C++ / Rust Coverage (CGO, Optional)

Native CGO coverage is **disabled by default** (zero overhead on C/C++/Rust code, pure-Go `CGO_ENABLED=0` builds stay dependency-free). Enable it on demand with `--native-cov=gcov` (GCC) or `--native-cov=llvm` (Clang / Rust):

#### A. Inline C/C++ in CGO Packages (`import "C"`)

```bash
# Direct CLI (injects coverage + symbol retention flags automatically)
./gococo build --native-cov=gcov -o myservice ./cmd/server

# Drop-in Makefile wrapper
GOCOCO_RUNTIME_DIR=/path/to/gococo \
GOCOCO_BUILD_NATIVE_COV=gcov \
make build-go GO=/path/to/gococo/gococo
```

#### B. External Pre-Compiled `.so` Libraries (CMake / Makefile / Cargo)

Compile your external shared libraries with coverage and retain the dump/reset symbols so `gococo` can discover them across all loaded `.so` objects via `dl_iterate_phdr` + `dlsym`:

- **GCC (C / C++)**:
  ```bash
  # Compile flags
  --coverage -fprofile-abs-path -fprofile-update=atomic
  # Link flags (prevent static libgcov.a from stripping dump/reset symbols)
  --coverage -Wl,-u,__gcov_dump -Wl,-u,__gcov_reset
  ```
- **Clang (C / C++)**:
  ```bash
  # Compile flags
  -fprofile-instr-generate -fcoverage-mapping
  # Link flags
  -fprofile-instr-generate -Wl,-u,__llvm_profile_write_file -Wl,-u,__llvm_profile_reset_counters
  ```
- **Rust (`cdylib` / `staticlib`)**:
  ```bash
  RUSTFLAGS="-C instrument-coverage" cargo build
  ```

> **Performance tip**: On large C++ services, avoid instrumenting compute-heavy third-party SIMD/math libraries with GCC `-fprofile-update=atomic` (atomic counter increments inside tight loops can slow down hot paths significantly). Scope `--coverage` to your own C/C++ targets, or use Clang LLVM coverage (`--native-cov=llvm`).

#### C. Online Dump, Reset & Decoding (Zero Restart)

```bash
# 1. Start service with a writable native profile output directory
GOCOCO_PORT=6060 GCOV_PREFIX=/tmp/gcov-out ./myservice
# (For Clang/Rust: LLVM_PROFILE_FILE=/tmp/llvm-out/cov-%p.profraw)

# 2. Clear startup baseline (resets BOTH Go and C/C++/Rust counters)
curl -sf -X POST http://127.0.0.1:6060/gococo/clear
rm -rf /tmp/gcov-out/*

# 3. Run your E2E test suite...

# 4. Trigger online dump without stopping the service
curl -sf "http://127.0.0.1:6060/gococo/native?dir=/tmp/gcov-out" > /tmp/native_dump.json

# 5. Decode GCC .gcda + .gcno with matching gcov / lcov
cp -a /tmp/gcov-out/<build_dir>/. <build_dir>/
lcov --capture --directory <build_dir> --gcov-tool gcov --ignore-errors gcov,source --output-file native_e2e.info
lcov --summary native_e2e.info
# Optional: union E2E coverage with unit-test LCOV report
lcov -a native_ut.info -a native_e2e.info -o native_combined.info

# (For Clang/Rust: llvm-profdata merge -sparse /tmp/llvm-out/*.profraw -o cov.profdata && llvm-cov report ./libcore.so -instr-profile=cov.profdata)
```

### 6. Connect an AI Coding Agent via MCP

Configure your MCP client to run:

```bash
./gococo mcp --server http://127.0.0.1:8080
```

Available MCP tools:
- `list_services`
- `get_flow_summary` (`test_id`, `format`: `text` | `mermaid` | `json`)
- `get_coverage_report` (`work_dir`)
- `find_impacted_tests` (`symbol`)
- `reset_session`
- `toggle_flow` (`service_url`, `enabled`)

---

## API Reference

### Agent Endpoints (default `:6060/gococo`)

- `GET /gococo` — Binary coverage snapshot (`meta` + `counters`)
- `GET /gococo/native?dir=...` — Online dump of C/C++/Rust `.gcda` / `.profraw` coverage via `dl_iterate_phdr` + `dlsym`
- `POST /gococo/clear` — Clear Go + native C/C++/Rust coverage counters
- `POST /gococo/native/clear` — Clear native C/C++/Rust coverage counters only
- `GET /gococo/health` — Health check & flow status
- `GET /gococo/flow?test_id=...` — Execution flow JSON snapshot (`edges`, `events`, `errors`, `evicted_events`, `stream_dropped_events`)
- `GET /gococo/flow/summary?test_id=...&format=json|mermaid|text` — Compact diagnostic summary
- `GET /gococo/flow/stream?test_id=...&mode=batch&batch_size=512&flush_ms=100&buf_size=65536` — Periodic + batched SSE stream
- `POST /gococo/flow/toggle` — `{"enabled": true|false}` dynamic toggle
- `POST /gococo/flow/clear` — Clear execution flow records

### Central Server Endpoints (default `:8080`)

- `GET /api/services` | `POST /api/services/register` | `POST /api/services/unregister`
- `GET /api/coverage/collect` | `GET /api/coverage/merge` | `POST /api/coverage/clear` | `POST /api/coverage/push`
- `GET /api/flow/collect?test_id=...` | `GET /api/flow/summary?test_id=...` | `POST /api/flow/clear`
- `GET /health`

---

## Configuration (Environment Variables)

### Runtime Agent (`GOCOCO_*`)

| Variable | Description | Default |
| --- | --- | --- |
| `GOCOCO_ENABLED` | Enable/disable gococo agent | `true` |
| `GOCOCO_HOST` | Agent HTTP bind host | `0.0.0.0` |
| `GOCOCO_PORT` | Agent HTTP bind port | `6060` |
| `GOCOCO_ENDPOINT` | Agent HTTP base path | `/gococo` |
| `GOCOCO_FLOW_ENABLED` | Initial dynamic flow recording state | `true` |
| `GOCOCO_PUSH_ENABLED` | Enable standard-Go polling push mode | `false` |
| `GOCOCO_PUSH_SERVER` | Central server URL for push mode | — |
| `GOCOCO_PUSH_INTERVAL` | Polling interval for push mode | `100ms` |
| `GOCOCO_SERVICE_NAME` | Service identifier for push mode | `service-<port>` |

### Compile-Time Wrapper (`GOCOCO_BUILD_*` for Drop-in `GO=gococo`)

| Variable | Description | Default |
| --- | --- | --- |
| `GOCOCO_RUNTIME_DIR` | Path to gococo module root | auto-detected |
| `GOCOCO_BUILD_FLOW` | Enable `--flow` instrumentation (`1`/`true`) | `false` |
| `GOCOCO_BUILD_FLOW_PKG` | Comma-separated package prefixes to instrument | `main` |
| `GOCOCO_BUILD_MIN_FUNC_LINES` | Skip instrumenting functions shorter than N lines | `0` |
| `GOCOCO_BUILD_NATIVE_COV` | Inject CGO native coverage flags (`gcov` or `llvm`) | — |
| `GOCOCO_NATIVE_COV_DIR` | Runtime directory scanned by `/gococo/native` for `.gcda`/`.profraw` | `GCOV_PREFIX` / cwd |

---

## AI Agent Skill

This repository ships a ready-to-use Agent Skill at [.agents/skills/gococo/SKILL.md](.agents/skills/gococo/SKILL.md) teaching AI coding agents how to build Go/CGO services with `gococo`, stream batched SSE events, run `gococo analyze`, and diagnose E2E runs via `gococo mcp`.

## Phase Design Docs & Test Reports

- **Phase 1 (Standard Go Coverage Foundation)**: [Design](doc/phases/phase1_coverage_foundation.md) | [Test Report](doc/reports/phase1_test_report.md)
- **Phase 2 (`-toolexec` Zero-Intrusion Build)**: [Design](doc/phases/phase2_toolexec_injection.md) | [Test Report](doc/reports/phase2_test_report.md)
- **Phase 3 (Dynamic Execution Flow Engine)**: [Design](doc/phases/phase3_dynamic_flow.md) | [Test Report](doc/reports/phase3_test_report.md)
- **Phase 4 (Realtime SSE, `X-Test-ID` & AI/E2E APIs)**: [Design](doc/phases/phase4_realtime_ai_e2e.md) | [Test Report](doc/reports/phase4_test_report.md)
- **Phase 5 (`gococo mcp` Server for AI Agents)**: [Design](doc/phases/phase5_mcp_ai_agent.md) | [Test Report](doc/reports/phase5_test_report.md)
- **Phase 6 (CGO Multi-Service & MCP Subprocess E2E)**: [Test Report](doc/reports/phase6_cgo_mcp_e2e_report.md)
- **Phase 7 (Native CGO C/C++/Rust Online Coverage)**: [Design](doc/phases/phase7_native_cgo_coverage.md) | [Test Report](doc/reports/phase7_native_cgo_coverage_report.md)

## Requirements

- Go 1.20 or later (`runtime/coverage`, `go tool covdata`, `-toolexec`)

## License

MIT License
