# Phase 4 设计文档：实时 SSE 反馈、`X-Test-ID` 隔离与 AI Agent / E2E 闭环接口

## 1. 目标

在 Phase 3 完成动态执行流采集引擎后，Phase 4 面向 **「AI Agent 自动分析 + E2E 自动化测试」** 落地最后一公里能力：
1. **`X-Test-ID` 零侵入自动隔离**：自动从 HTTP 请求头提取 `X-Test-ID` 绑定到当前协程，并沿 `GoWrap` 透传到异步协程，将并发测试流量按单个 E2E 用例干净隔离。
2. **实时反馈通道（SSE）**：通过 `GET /gococo/flow/stream` 以 Server-Sent Events 实时推送函数调用与报错事件，支持按 `test_id` 过滤。
3. **动态开关与清理控制面**：提供 `POST /gococo/flow/toggle` 与 `POST /gococo/flow/clear`，支持测试期间随时启停与重置。
4. **AI Agent 友好的精简诊断视图与影响面映射**：
   * 提供精简摘要（`Summary`）：包含**首个报错源头（`first_error`）**、去重调用边、执行到的业务函数列表、Mermaid 调用图与低 Token 文本摘要；
   * 在 `CentralServer` 提供跨微服务执行流聚合与 **`TestID <-> 实际执行函数`** 精准回归影响面映射表。

---

## 2. 核心设计

### 2.1 零侵入 `X-Test-ID` 提取（AST HTTP Handler 探针）
在 `internal/toolexec/instrument.go` 插桩函数时，检测函数参数列表中是否存在 `*http.Request`（如 `http.HandlerFunc`、`ServeHTTP(w http.ResponseWriter, r *http.Request)` 等）。若命中且参数有具名标识符（如 `r`），则在 `Enter(funcID)` **之前**自动注入：
```go
if r != nil {
    if __gococo_tid := r.Header.Get("X-Test-ID"); __gococo_tid != "" {
        defer __gococo_flow.SetTestID(__gococo_tid)()
    }
}
```
无需重编 `net/http` 标准库，即可让 Handler 自身、下游所有同步调用及内部 `go` 派生的异步协程自动带上 `X-Test-ID`。同时 `flow.HTTPMiddleware` 供显式接入场景使用。

### 2.2 Agent 端新增 API（`agent/server.go`）
| 端点 | 方法 | 说明 |
| :--- | :--- | :--- |
| `/gococo/flow` | `GET` | 获取完整执行流快照（支持 `?test_id=...`） |
| `/gococo/flow/summary` | `GET` | 获取 AI 精简诊断报告（支持 `?test_id=...&format=json\|mermaid\|text`） |
| `/gococo/flow/stream` | `GET` | **SSE** 实时推送 `enter`/`exit`/`error` 事件流（支持 `?test_id=...`） |
| `/gococo/flow/toggle` | `POST` | 动态开关 `{"enabled": true\|false}` |
| `/gococo/flow/clear` | `POST` | 清空执行流记录（保留静态函数元数据） |

### 2.3 Central Server 端跨服务聚合 API（`server/`）
| 端点 | 方法 | 说明 |
| :--- | :--- | :--- |
| `/api/flow/collect` | `GET` | 并发拉取所有已注册服务的 `/flow` 快照（支持 `?test_id=...`） |
| `/api/flow/summary` | `GET` | 跨服务汇总：包含 `first_error`、全链路调用边、Mermaid 图及 `test_impact`（`test_id -> []func` 映射） |
| `/api/flow/clear` | `POST` | 批量清空所有已注册服务的执行流数据 |

---

## 3. 验证计划

1. **单元测试**：
   * `flow/format_test.go`：验证 `BuildSummary`（首个报错提取、Mermaid 生成、精简文本渲染）及 `HTTPMiddleware`。
2. **全链路 E2E 测试（`internal/toolexec/phase4_e2e_test.go`）**：
   * 对零侵入外部业务服务执行 `gococo build --flow --flow-pkg=e2edemo`。
   * 并发或顺序发送两个带不同 `X-Test-ID`（`tc-pass` 与 `tc-fail`）的 HTTP 请求，同时开启 `/gococo/flow/stream` SSE 订阅实时接收事件。
   * 验证：
     1. SSE 实时收到 `tc-fail` 的 `enter`/`error`/`exit` 事件；
     2. 按 `test_id=tc-pass` 与 `test_id=tc-fail` 查询完全隔离（`tc-pass` 无错误，`tc-fail` 精准定位 `first_error`）；
     3. `CentralServer` 的 `/api/flow/summary` 正确输出跨服务诊断报告与 `test_impact` 映射；
     4. `/gococo/flow/toggle` 关闭后不再记录新事件，`/gococo/flow/clear` 清空成功。
