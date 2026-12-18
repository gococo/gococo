# Phase 5 设计文档：面向 AI Coding Agent 的 `gococo mcp` Server

## 1. 目标

在 Phase 1~4 打通「零侵入编译 + 分布式覆盖率 + 动态执行流 + `X-Test-ID` 隔离」后，Phase 5 将这些运行时能力直接封装为标准 **Model Context Protocol (MCP)** 服务（`gococo mcp`），让任意支持 MCP 的 AI Coding Agent 能够在 E2E 自动化测试中实现**白盒诊断闭环**：
1. **零外部依赖**：纯 Go 标准库实现 MCP JSON-RPC 2.0 over stdio 协议，复用单二进制 `cmd/gococo`。
2. **失败自动归因**：通过 `get_flow_summary` 直接获取单次失败用例的 `first_error` 与精简调用链，大幅压缩上下文 Token。
3. **覆盖率缺口分析**：通过 `get_coverage_report` 获取合并覆盖率，支持结合 `go tool cover -func` 或直接解析未覆盖语句块，辅助 AI 针对性补写 E2E 用例。
4. **精准回归筛选**：通过 `find_impacted_tests` 按改动函数/包名反查 `test_impact` 映射表，定位受影响的 `test_id` 列表。
5. **会话控制**：通过 `reset_session` 一键清空覆盖率与执行流，通过 `toggle_flow` 动态启停采集。

---

## 2. 协议与工具定义

### 2.1 启动方式
```bash
gococo mcp --server http://127.0.0.1:8080
```
* 使用标准输入/输出（newline-delimited JSON-RPC 2.0）通信，协议版本 `2024-11-05`。
* 支持标准方法：`initialize`、`notifications/initialized`、`ping`、`tools/list`、`tools/call`。

### 2.2 暴露的 6 个 MCP 工具

| 工具名 | 参数 | 功能说明 |
| :--- | :--- | :--- |
| `list_services` | 无 | 查询 `GET /api/services`，列出已注册微服务及状态 |
| `get_flow_summary` | `test_id`（可选）, `format`（`text`/`mermaid`/`json`） | 查询 `GET /api/flow/summary`，输出 AI 友好的精简诊断报告（首个报错点、调用图、Mermaid） |
| `get_coverage_report` | `work_dir`（可选） | 拉取 `GET /api/coverage/merge`，统计语句覆盖率并列出未覆盖块；若提供 `work_dir` 则额外调用 `go tool cover -func` |
| `find_impacted_tests` | `symbol`（必填） | 在 `test_impact` 映射中按函数/包关键字反查受影响的 `test_id` 列表 |
| `reset_session` | 无 | 调用 `POST /api/coverage/clear` 与 `POST /api/flow/clear`，重置测试会话 |
| `toggle_flow` | `service_url`（必填）, `enabled`（必填） | 调用 `<service_url>/flow/toggle` 动态启停指定服务的执行流追踪 |

---

## 3. 验证计划

1. **MCP 协议与工具单元测试（`internal/mcp/server_test.go`）**：
   * 模拟完整 MCP stdio 会话：`initialize` -> `notifications/initialized` -> `tools/list` -> 依次调用 6 个工具。
   * 对接真实 `server.HTTPServer` 与零侵入 `gococo build --flow` 编译的真实业务服务，端到端验证：
     * `list_services` 返回服务列表；
     * `get_flow_summary` 返回精简 `FirstError` 与调用链；
     * `find_impacted_tests` 按 `CheckStock` 反查到 `tc-fail` 与 `tc-pass`；
     * `get_coverage_report` 返回准确语句覆盖率与未覆盖块；
     * `reset_session` 清空覆盖率与执行流。
