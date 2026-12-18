# gococo

A zero-intrusion distributed Go **integration coverage + dynamic execution flow** platform built on Go's official `-cover` (`runtime/coverage`), `-toolexec` compiler proxy, and an integrated **MCP Server** for AI Coding Agents and E2E testing.

## Highlights

- **Zero-Intrusion Build (`gococo build`)**: Uses Go's native `go build -cover -covermode=atomic -toolexec` proxy to inject the runtime agent without touching user source code or `go.mod`. Fully compatible with `//go:embed`, `cgo`, `go.work`, generics, and Go's build cache.
- **Standard Go Coverage (Pull & Push)**: Uses `runtime/coverage` binary data merged via `go tool covdata textfmt`, producing standard profiles compatible with `go tool cover -func` and `-html`. Works on official Go 1.20+ (no custom Go runtime required).
- **Dynamic Execution Flow (`--flow`)**: Compile-time AST instrumentation captures deterministic `caller -> callee` edges (including `interface` dynamic dispatch and closures), cross-goroutine `go` spawns (`async: true`), and exact `err != nil` return origins (`first_error`).
- **E2E Test Case Isolation (`X-Test-ID`)**: Automatically extracts `X-Test-ID` from `*http.Request` handlers and propagates it across spawned goroutines.
- **Real-time SSE & AI-Ready APIs**: Stream live events via `GET /gococo/flow/stream`, query compact diagnostic summaries / Mermaid diagrams, and export `test_impact` (`test_id -> executed functions`) for precision regression testing.
- **Built-in MCP Server (`gococo mcp`)**: Zero-dependency stdio JSON-RPC 2.0 MCP server so AI Coding Agents can diagnose E2E failures, locate coverage gaps, and select impacted tests directly.

---

## Quick Start

### 1. Build `gococo` CLI and Central Server

```bash
make build-cli build-server
```

### 2. Zero-Intrusion Build for Your Service

No changes to your project's source code or `go.mod` are required:

```bash
# Coverage + dynamic execution flow for your module packages
./gococo build --flow --flow-pkg=myorg/myrepo -o myservice ./cmd/server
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

### 4. Run E2E Requests with `X-Test-ID` & Inspect Results

```bash
# Tag E2E requests with X-Test-ID
curl -H "X-Test-ID: tc-checkout-fail" http://localhost:8081/checkout?sku=out-of-stock

# Stream real-time execution flow (SSE)
curl -N "http://localhost:6060/gococo/flow/stream?test_id=tc-checkout-fail"

# Get AI-compact diagnostic summary (or format=mermaid / json)
curl "http://localhost:6060/gococo/flow/summary?test_id=tc-checkout-fail&format=text"

# Get cross-service flow summary & test_impact mapping
curl "http://localhost:8080/api/flow/summary"

# Get merged coverage profile
curl http://localhost:8080/api/coverage/merge > coverage.txt
go tool cover -func=coverage.txt
```

### 5. Connect an AI Coding Agent via MCP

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
- `POST /gococo/clear` — Clear coverage counters
- `GET /gococo/health` — Health check & flow status
- `GET /gococo/flow?test_id=...` — Execution flow JSON snapshot
- `GET /gococo/flow/summary?test_id=...&format=json|mermaid|text` — Compact diagnostic summary
- `GET /gococo/flow/stream?test_id=...` — Real-time SSE event stream
- `POST /gococo/flow/toggle` — `{"enabled": true|false}` dynamic toggle
- `POST /gococo/flow/clear` — Clear execution flow records

### Central Server Endpoints (default `:8080`)

- `GET /api/services` | `POST /api/services/register` | `POST /api/services/unregister`
- `GET /api/coverage/collect` | `GET /api/coverage/merge` | `POST /api/coverage/clear` | `POST /api/coverage/push`
- `GET /api/flow/collect?test_id=...` | `GET /api/flow/summary?test_id=...` | `POST /api/flow/clear`
- `GET /health`

---

## Configuration (Environment Variables)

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

---

## Phase Design Docs & Test Reports

- **Phase 1 (Standard Go Coverage Foundation)**: [Design](doc/phases/phase1_coverage_foundation.md) | [Test Report](doc/reports/phase1_test_report.md)
- **Phase 2 (`-toolexec` Zero-Intrusion Build)**: [Design](doc/phases/phase2_toolexec_injection.md) | [Test Report](doc/reports/phase2_test_report.md)
- **Phase 3 (Dynamic Execution Flow Engine)**: [Design](doc/phases/phase3_dynamic_flow.md) | [Test Report](doc/reports/phase3_test_report.md)
- **Phase 4 (Realtime SSE, `X-Test-ID` & AI/E2E APIs)**: [Design](doc/phases/phase4_realtime_ai_e2e.md) | [Test Report](doc/reports/phase4_test_report.md)
- **Phase 5 (`gococo mcp` Server for AI Agents)**: [Design](doc/phases/phase5_mcp_ai_agent.md) | [Test Report](doc/reports/phase5_test_report.md)

## Requirements

- Go 1.20 or later (`runtime/coverage`, `go tool covdata`, `-toolexec`)

## License

MIT License
