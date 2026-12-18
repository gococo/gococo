# Phase 1 设计文档：夯实标准 Go 覆盖率底座

## 1. 目标与背景

当前 `gococo` 仓库存在以下阻塞性问题，导致无法在官方标准 Go 环境下正常构建与端到端运行：
1. **强依赖魔改 Go Runtime**：`agent/pusher.go` 直接调用了非标准 API `runtime/coverage.SetChangeWriter` 等，在官方 Go 1.20+ 工具链下无法编译。
2. **覆盖率格式不匹配**：`agent/coverage.go` 调用 `coverage.WriteMeta` + `coverage.WriteCounters` 输出的是 Go 1.20+ 二进制格式，而 `server/merge.go` 仅支持解析传统文本格式（`mode: set`）。
3. **推送端未闭环**：`POST /api/coverage/push` 仅打印日志，未持久化或参与聚合。
4. **根目录包冲突**：根目录同时存在 `package gococo`（`init.go`）与 `package main`（`test_watcher.go`），导致 `go test ./...` 失败。

Phase 1 的目标是在**100% 兼容官方标准 Go 工具链**的前提下，彻底修通 Pull/Push 两种模式的采集、存储、合并与清空闭环，并建立自动化单测与 E2E 测试。

---

## 2. 架构与数据结构设计

### 2.1 统一覆盖率传输协议（`CoverageData`）

Agent 与 Server 之间通过 JSON 传输结构化覆盖率数据，同时兼容 Go 1.20+ 二进制格式与传统文本格式：

```go
type CoverageData struct {
    // Go 1.20+ 官方 runtime/coverage 二进制数据（JSON 中自动 Base64 编码）
    Meta     []byte `json:"meta,omitempty"`
    Counters []byte `json:"counters,omitempty"`
    // 兼容传统文本格式（如单元测试或旧版工具输出）
    Profile  string `json:"Profile,omitempty"`
}
```

### 2.2 标准 Go 实时推送器（`agent/pusher.go`）

不再依赖自定义 Go Runtime，在用户态使用标准 `runtime/coverage` 实现变化检测与推送：
1. 后台 goroutine 按 `GOCOCO_PUSH_INTERVAL` 周期性调用 `coverage.WriteCounters(&buf)`。
2. 使用 `hash/fnv`（FNV-1a 64-bit）计算计数器字节流哈希。
3. 仅当哈希值发生变化（且程序确实以 `-cover` 编译）时，读取 `Meta`（缓存一次即可，元信息在进程生命周期内不变）和最新 `Counters`，以 JSON 推送至 `POST /api/coverage/push`。
4. 支持通过 `Stop()` 安全退出后台 goroutine。

### 2.3 Server 端二进制覆盖率合并（`server/merge.go`）

`MergeCoverageProfiles` 自动识别输入类型：
* **二进制数据路径（`len(Meta) > 0 && len(Counters) > 0`）**：
  1. 为每个服务创建独立临时目录，写入 `covmeta.<hash>` 与 `covcounters.<hash>.<pid>.<ts>`。
  2. 调用官方工具 `go tool covdata textfmt -i=<dir1,dir2,...> -o=<merged.txt>`，自动完成跨服务、跨实例的无损合并与文本格式转换。
  3. 输出标准 Go coverage profile，可直接被 `go tool cover -func` / `-html` 消费。
* **文本数据路径（`Profile != ""`）**：保留原有的逐行聚合逻辑；若同时存在二进制与文本数据，先将二进制转为文本后再统一合并。

### 2.4 Push 数据存储与聚合

`CentralServer` 新增 `pushed map[string]*CoverageResponse` 缓存：
* `POST /api/coverage/push` 校验并保存最新快照，同时记录服务活跃时间。
* `GET /api/coverage/collect` 与 `GET /api/coverage/merge` 自动合并 Pull 拉取结果与 Push 上报结果。

---

## 3. 验证计划

1. **单元测试**：
   * `agent` 包：配置加载、HTTP 端点（`/gococo`, `/gococo/clear`, `/gococo/health`）、Pusher 哈希去重与推送逻辑。
   * `server` 包：服务注册管理、文本合并、二进制 `covdata` 合并、Push 接收与合并。
2. **端到端集成测试（E2E）**：
   * 使用官方 `go build -cover` 编译真实带 `gococo` Agent 的测试服务。
   * 启动 `CentralServer` 与测试服务，验证 Pull 采集 -> 发起业务请求 -> 合并覆盖率 -> `go tool cover -func` 验证覆盖率提升 -> `Clear` 清空 -> 验证计数器归零。
   * 验证 Push 模式自动上报并被 `CentralServer` 合并输出。
