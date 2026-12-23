---
name: gococo
description: >-
  Zero-intrusion Go & CGO (C/C++/Rust) white-box E2E testing, integration coverage,
  native gcov/llvm online dump, dynamic execution flow tracing, and offline diagnostic
  analysis using gococo. Use when instrumenting Go/CGO services without modifying source
  or go.mod, collecting C/C++/Rust coverage via `--native-cov=gcov|llvm` and
  `/gococo/native`, collecting batched SSE execution flows, isolating E2E tests via
  HTTP X-Test-ID or gRPC x-test-id/traceparent, running `gococo analyze` to find
  tracing-blind bugs and coverage blind spots, or connecting an AI agent via `gococo mcp`.
---

# gococo White-Box E2E & Execution Flow Skill

Use `gococo` to add **zero-intrusion integration coverage (`-cover`) and dynamic execution flow (`--flow`)** to any Go service (including CGO projects with custom `-tags`, `-ldflags`, `-pgo`, and `//go:embed`) without editing user source code or `go.mod`.

## When to Use `gococo` vs `pprof` / OTel Tracing

Do **not** use `gococo` to replace `pprof` for CPU flamegraphs or OTel Tracing for production latency profiling. Use `gococo` for **white-box signals that neither `pprof` nor OTel Tracing can see**:

1. **Tracing-blind internal errors (`err != nil`)**: Silent/swallowed errors inside `PASSED` tests, retry storms, and double-wrapped error strings.
2. **Exact statement coverage blind spots**: 0%-coverage feature files and `<25%` "Hit-but-Bailed" files (entered by tests, bailed out early) to guide AI E2E test generation.
3. **Deterministic per-test call graphs**: Exact `caller -> callee` edges (including `interface` dynamic dispatch and `go` spawns) isolated by HTTP `X-Test-ID` or gRPC `x-test-id` / W3C `traceparent`.
4. **Precision regression mapping**: Dynamic `test_id -> executed functions` (`test_impact`) to select impacted E2E tests for a code change.

---

## Step-by-Step Workflow

### 1. Build `gococo` CLI and `gococo-server`

```bash
# Static CLI binary (works inside Linux Docker builder containers too)
CGO_ENABLED=0 go build -o ./gococo ./cmd/gococo
go build -o ./gococo-server ./cmd/gococo-server
```

### 2. Zero-Intrusion Build of Target Go Service

**Direct CLI mode:**
```bash
./gococo build \
  --flow \
  --flow-pkg=myorg/myrepo/internal/api \
  --min-func-lines=5 \
  -o myservice ./cmd/server
```

**Drop-in `GO` wrapper mode for complex Makefiles (e.g., CGO projects):**
`gococo` passes non-`build`/`mcp`/`analyze` subcommands (`env`, `version`, `list`, etc.) straight through to `go`, so you can inject instrumentation with zero Makefile edits:
```bash
GOCOCO_RUNTIME_DIR=/path/to/gococo \
GOCOCO_BUILD_FLOW=1 \
GOCOCO_BUILD_FLOW_PKG="myorg/myrepo/internal/api,myorg/myrepo/internal/coord" \
GOCOCO_BUILD_MIN_FUNC_LINES=5 \
make build-go GO=/path/to/gococo
```

> **Tip**: Always set `--min-func-lines=5` (or `GOCOCO_BUILD_MIN_FUNC_LINES=5`) on large codebases to skip tiny 1-4 line helpers/getters and reduce runtime event volume by ~35-40%.

### 2b. Optional: Native C / C++ / Rust Coverage (CGO)

Native CGO coverage is **OFF by default** (zero C/C++ overhead). Turn it on when you also need line/function coverage for underlying C/C++/Rust code:

1. **Build external `.so` libs with coverage + symbol retention**:
   - **GCC (C/C++)**: compile with `--coverage -fprofile-abs-path -fprofile-update=atomic`, link with `--coverage -Wl,-u,__gcov_dump -Wl,-u,__gcov_reset`.
   - **Clang (C/C++)**: compile with `-fprofile-instr-generate -fcoverage-mapping`, link with `-fprofile-instr-generate -Wl,-u,__llvm_profile_write_file -Wl,-u,__llvm_profile_reset_counters`.
   - **Rust**: `RUSTFLAGS="-C instrument-coverage" cargo build`.
   - *Performance tip*: Scope GCC `-fprofile-update=atomic` to first-party C/C++ directories and exclude hot third-party SIMD/compute libraries (or prefer Clang `--native-cov=llvm`).
2. **Build Go binary with `--native-cov=gcov` (or `llvm`)**:
   ```bash
   GOCOCO_RUNTIME_DIR=/path/to/gococo \
   GOCOCO_BUILD_NATIVE_COV=gcov \
   make build-go GO=/path/to/gococo/gococo
   ```
3. **Run, clear startup baseline, dump online & decode (no restart)**:
   ```bash
   # Start with writable output directory
   GOCOCO_PORT=6060 GCOV_PREFIX=/tmp/gcov-out ./myservice

   # Reset Go + native counters before E2E tests
   curl -sf -X POST http://127.0.0.1:6060/gococo/clear && rm -rf /tmp/gcov-out/*

   # After E2E tests, trigger online dump via dl_iterate_phdr + dlsym
   curl -sf "http://127.0.0.1:6060/gococo/native?dir=/tmp/gcov-out" > /tmp/native_dump.json

   # Decode with matching gcov/lcov (ensure gcov version matches GCC build compiler)
   cp -a /tmp/gcov-out/<build_dir>/. <build_dir>/
   lcov --capture --directory <build_dir> --gcov-tool gcov --ignore-errors gcov,source -o native_e2e.info
   lcov --summary native_e2e.info
   ```

### 3. Run Service, Register & Clear Baseline

```bash
# Start central server
./gococo-server -addr 127.0.0.1:8080

# Start instrumented service (exposes :6060/gococo automatically)
GOCOCO_PORT=6060 GOCOCO_HOST=0.0.0.0 ./myservice

# Register service
curl -sf -X POST http://127.0.0.1:8080/api/services/register \
  -H "Content-Type: application/json" \
  -d '{"name":"myservice","url":"http://127.0.0.1:6060/gococo"}'

# Clear startup coverage & flow before running E2E tests
curl -sf -X POST http://127.0.0.1:8080/api/coverage/clear
curl -sf -X POST http://127.0.0.1:8080/api/flow/clear
```

### 4. Collect All Events Losslessly with Batched SSE (Optional for Full Trace)

For high-throughput E2E suites, stream batched SSE directly to gzip (zero drops even at millions of events):

```bash
curl -sN "http://127.0.0.1:6060/gococo/flow/stream?mode=batch&batch_size=1000&flush_ms=100&buf_size=131072" \
  | gzip -1 > /tmp/e2e_flow.sse.gz
```

Tag E2E requests to isolate individual test cases:
- **HTTP**: header `X-Test-ID: <test-name>`
- **gRPC**: incoming metadata `x-test-id: <test-name>` (or automatic fallback to W3C OTel `traceparent` TraceID)

### 5. Run Offline White-Box Analysis (`gococo analyze`)

After E2E tests finish, pull merged coverage and run `gococo analyze`:

```bash
curl -sf http://127.0.0.1:8080/api/coverage/merge -o /tmp/e2e_coverage.txt

./gococo analyze \
  --sse /tmp/e2e_flow.sse.gz \
  --cov /tmp/e2e_coverage.txt \
  --pkg internal/ \
  --format markdown
```

Use `--format json` when feeding results directly into automated CI gates or AI Agent prompts.

### 6. Live AI Agent Integration (`gococo mcp`)

Register `gococo mcp` in your MCP client configuration:
```json
{
  "mcpServers": {
    "gococo": {
      "command": "/path/to/gococo",
      "args": ["mcp", "--server", "http://127.0.0.1:8080"]
    }
  }
}
```

Available MCP tools:
- `list_services` — list registered services
- `get_flow_summary` — compact call graph + `FirstError` + Mermaid for a `test_id`
- `get_coverage_report` — statement coverage % + uncovered blocks (plus `go tool cover -func` if `work_dir` is given)
- `find_impacted_tests` — reverse-lookup `test_id`s that executed a modified symbol
- `reset_session` — clear coverage and flow across all services
- `toggle_flow` — dynamically enable/disable flow tracing on an agent
