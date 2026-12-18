# 实时覆盖率推送功能

## 概述

本文档介绍如何使用 gococo 的实时覆盖率推送功能。该功能通过修改 Go 运行时，实现了覆盖率变化时的自动推送通知。

## 架构变更

### 原架构（拉取模式）

```
┌─────────────────┐
│  中央服务器      │  ← 主动拉取
│   (port 8080)   │
└────────┬────────┘
         │
         │ HTTP GET (定期轮询)
         │
    ┌────┴────┬─────────┐
    │         │         │
┌───▼───┐ ┌───▼───┐ ┌──▼──┐
│服务1  │ │服务2  │ │服务N│
└───────┘ └───────┘ └─────┘
```

### 新架构（推送模式）

```
┌─────────────────┐
│  中央服务器      │  ← 接收推送
│   (port 8080)   │     POST /api/coverage/push
└─────────────────┘
         ↑
         │ HTTP POST (覆盖率变化时)
         │
    ┌────┴────┬─────────┐
    │         │         │
┌───┴───┐ ┌───┴───┐ ┌──┴──┐
│服务1  │ │服务2  │ │服务N│
│监控器 │ │监控器 │ │监控器│
└───────┘ └───────┘ └─────┘
```

## Go Runtime 修改

### 新增文件

#### 1. `<custom-go-dir>/src/runtime/coverage/watcher.go`

核心功能：
- 后台 goroutine 定期检查覆盖率计数器变化
- 使用哈希算法快速检测变化
- 变化时写入配置的 `io.Writer`

关键 API：
```go
package coverage

// 设置覆盖率变化写入器
func SetChangeWriter(w io.Writer) error

// 配置检测间隔（默认 100ms）
func SetWatchInterval(d time.Duration)

// 获取当前检测间隔
func GetWatchInterval() time.Duration
```

#### 2. `<custom-go-dir>/src/internal/coverage/cfile/apis.go`

新增辅助函数：
```go
// 检查程序是否启用了覆盖率
func CoverageEnabled() bool

// 获取覆盖率计数器列表
func GetCovCounterList() []rtcov.CovCounterBlob
```

### 工作原理

1. **初始化**: 调用 `SetChangeWriter(w)` 启动后台监控 goroutine
2. **监控循环**: 每 100ms（可配置）计算所有计数器的哈希值
3. **变化检测**: 对比哈希值，如果不同则触发写入
4. **数据输出**: 调用 `WriteMeta()` 和 `WriteCounters()` 输出到 Writer

### 性能考量

- **CPU 开销**: 每个检测周期需要遍历所有计数器（~微秒级）
- **内存开销**: 后台 goroutine + 管道缓冲区（~KB级）
- **网络开销**: 仅在变化时推送，避免重复数据

## gococo 集成

### Agent 端新增组件

#### 1. `agent/pusher.go`

推送客户端，负责：
- 启动覆盖率监控
- 从管道读取覆盖率数据
- HTTP POST 推送到中央服务器

#### 2. `agent/config.go` 扩展

新增环境变量：
- `GOCOCO_PUSH_ENABLED`: 启用推送模式
- `GOCOCO_PUSH_SERVER`: 中央服务器 URL
- `GOCOCO_PUSH_INTERVAL`: 检测间隔（如 "100ms"）
- `GOCOCO_SERVICE_NAME`: 服务标识名称

### Server 端新增端点

#### `POST /api/coverage/push`

接收推送的覆盖率数据：

请求格式：
```json
{
  "service_name": "demo-service",
  "timestamp": "2025-01-14T10:00:00Z",
  "data": [覆盖率二进制数据]
}
```

响应格式：
```json
{
  "status": "success",
  "message": "Received coverage data from demo-service"
}
```

## 使用指南

### 1. 编译自定义 Go 工具链

```bash
cd <custom-go-dir>/src
./make.bash

# 将自定义 Go 加入 PATH
export PATH=<custom-go-dir>/bin:$PATH
```

### 2. 编译启用覆盖率的服务

```bash
go build -cover -covermode=atomic -o myservice main.go
```

### 3. 启动服务（推送模式）

```bash
export GOCOCO_PUSH_ENABLED=true
export GOCOCO_PUSH_SERVER=http://localhost:8080
export GOCOCO_SERVICE_NAME=my-service
export GOCOCO_PUSH_INTERVAL=100ms

./myservice
```

### 4. 启动中央服务器

```bash
go run cmd/gococo-server/main.go
```

### 5. 观察实时推送

服务器日志将显示：
```
[gococo-server] received coverage push from my-service at 2025-01-14T10:00:00Z (1234 bytes)
```

## 配置参数详解

| 环境变量 | 默认值 | 说明 |
|---------|--------|------|
| `GOCOCO_ENABLED` | `true` | 启用 gococo agent |
| `GOCOCO_PUSH_ENABLED` | `false` | 启用推送模式 |
| `GOCOCO_PUSH_SERVER` | - | 中央服务器 URL（推送模式必需） |
| `GOCOCO_SERVICE_NAME` | - | 服务名称（推送模式必需） |
| `GOCOCO_PUSH_INTERVAL` | `100ms` | 覆盖率检测间隔 |
| `GOCOCO_PORT` | `6060` | 拉取模式端口（仍然可用） |
| `GOCOCO_ENDPOINT` | `/gococo` | 拉取模式端点 |

## 兼容性

- ✅ **向后兼容**: 拉取模式仍然可用
- ✅ **混合模式**: 可同时启用拉取和推送
- ✅ **标准 Go**: 使用标准 Go 编译的服务不受影响
- ⚠️ **需要自定义 Go**: 推送功能需要修改过的 Go 运行时

## 优势对比

| 特性 | 拉取模式 | 推送模式 |
|-----|---------|---------|
| 延迟 | 取决于轮询间隔（秒级） | ~100ms |
| 服务器负载 | 需要定期轮询所有服务 | 仅在变化时接收 |
| 网络流量 | 固定轮询开销 | 按需推送 |
| 实现复杂度 | 简单 | 需要修改 Go runtime |
| 部署要求 | 标准 Go | 自定义 Go |

## 最佳实践

### 开发环境
- 使用较短的检测间隔（50-100ms）获得最佳实时性
- 启用详细日志观察推送行为

### 生产环境
- 使用较长的检测间隔（500ms-1s）降低 CPU 开销
- 考虑在中央服务器实现数据持久化
- 监控推送失败并实现重试机制

### 混合部署
```bash
# 关键服务使用推送模式（实时性要求高）
export GOCOCO_PUSH_ENABLED=true

# 辅助服务使用拉取模式（降低复杂度）
export GOCOCO_PUSH_ENABLED=false
```

## 故障排查

### 问题：服务启动失败 "coverage not enabled"

**原因**: 未使用 `-cover` 编译

**解决**:
```bash
go build -cover -covermode=atomic -o service main.go
```

### 问题：推送无反应

**检查**:
1. 确认使用自定义 Go 工具链：`which go`
2. 确认环境变量设置：`echo $GOCOCO_PUSH_ENABLED`
3. 查看服务日志是否有错误

### 问题：推送频率过高

**原因**: 检测间隔过短

**解决**:
```bash
export GOCOCO_PUSH_INTERVAL=500ms  # 增加到 500ms
```

## 未来改进方向

1. **增量推送**: 仅推送变化的计数器，而非完整数据
2. **批量推送**: 累积多个变化后批量推送
3. **压缩传输**: 使用 gzip 压缩覆盖率数据
4. **WebSocket**: 使用持久连接替代 HTTP POST
5. **编译器插桩**: 在编译器层面插入变化回调（零延迟）

## 技术细节

### 哈希计算

使用 FNV-1a 哈希算法：
```go
h := fnv.New64a()
for _, blob := range counterList {
    countersPtr := uintptr(unsafe.Pointer(blob.Counters))
    counterBytes := unsafe.Slice((*byte)(unsafe.Pointer(countersPtr)), blob.Len*4)
    h.Write(counterBytes)
}
return h.Sum64()
```

### 线程安全

- 使用 `sync.RWMutex` 保护共享状态
- Writer 设置和访问使用锁保护
- 后台 goroutine 使用 channel 安全停止

### 数据格式

推送的数据包含：
1. Coverage Meta（元数据，描述代码结构）
2. Coverage Counters（计数器值，记录执行次数）

格式与 `go tool cover` 兼容。

## 参考资料

- [Go Coverage Internals](https://go.dev/blog/cover)
- [runtime/coverage 包文档](https://pkg.go.dev/runtime/coverage)
- [gococo 原始设计文档](general_design.md)
