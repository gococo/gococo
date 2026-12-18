# Real-Time Coverage Push Demo

This demo shows how to use gococo's real-time coverage push feature.

## Architecture

```
┌─────────────────┐
│  Central Server │  ← Receives coverage pushes
│   (port 8080)   │     POST /api/coverage/push
└─────────────────┘
         ↑
         │ HTTP POST (on coverage change)
         │
    ┌────┴────┐
    │         │
┌───┴───┐     │
│Service│     │
│ :8081 │     │
│Watcher├─────┘ (detects changes every 100ms)
└───────┘
```

## Setup

### 1. Build with Modified Go Runtime

First, ensure you're using the modified Go toolchain:

```bash
export PATH=<custom-go-dir>/bin:$PATH
```

### 2. Build the Service

```bash
cd examples/push_demo/service
go build -cover -covermode=atomic -o service main.go
```

### 3. Start the Central Server

In terminal 1:
```bash
cd ../../..
go run cmd/gococo-server/main.go
```

### 4. Start the Service with Push Mode

In terminal 2:
```bash
export GOCOCO_PUSH_ENABLED=true
export GOCOCO_PUSH_SERVER=http://localhost:8080
export GOCOCO_SERVICE_NAME=demo-service
export GOCOCO_PUSH_INTERVAL=100ms
./service
```

### 5. Trigger Coverage Changes

In terminal 3:
```bash
# Call different endpoints to trigger code execution
curl http://localhost:8081/api/test1
sleep 1
curl http://localhost:8081/api/test2
sleep 1
curl http://localhost:8081/api/test3
```

## What Happens

1. Service starts and initializes coverage watcher
2. Watcher checks coverage counters every 100ms
3. When you call an endpoint (test1, test2, test3), coverage counters change
4. Within 100ms, watcher detects the change
5. Coverage data is immediately pushed to central server
6. Central server logs the received coverage data

## Environment Variables

### Service Configuration

- `GOCOCO_PUSH_ENABLED`: Enable push mode (default: false)
- `GOCOCO_PUSH_SERVER`: Central server URL (required if push enabled)
- `GOCOCO_SERVICE_NAME`: Service identifier (required if push enabled)
- `GOCOCO_PUSH_INTERVAL`: Coverage check interval (default: 100ms)

### Pull Mode (Still Available)

- `GOCOCO_ENABLED`: Enable gococo agent (default: true)
- `GOCOCO_PORT`: Agent HTTP port (default: 6060)
- `GOCOCO_ENDPOINT`: Agent endpoint path (default: /gococo)

## Observing Real-Time Push

Watch the central server logs - you should see:

```
[gococo-server] received coverage push from demo-service at 2025-01-14T10:00:00Z (1234 bytes)
[gococo-server] received coverage push from demo-service at 2025-01-14T10:00:05Z (1456 bytes)
[gococo-server] received coverage push from demo-service at 2025-01-14T10:00:10Z (1567 bytes)
```

Each line represents a real-time coverage update pushed automatically when the service executes new code.

## Benefits

- **Zero Latency**: Coverage data pushed within 100ms of code execution
- **No Polling**: Central server doesn't need to periodically pull from services
- **Scalable**: Services independently push when they have changes
- **Backward Compatible**: Pull mode still works if you don't enable push
