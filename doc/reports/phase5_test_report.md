# Phase 5 测试结果报告：`gococo mcp` Server（AI Agent 运行时诊断闭环）

- **测试时间**：2026-12-17
- **测试环境**：Linux (`linux/amd64`), Go `go1.27.1`（纯标准库，零第三方依赖）
- **测试命令**：`go vet ./... && go test -v ./internal/mcp/...`
- **总体结论**：✅ **全部通过（PASS）**

---

## 1. 测试用例明细

| 包 | 用例名称 | 验证内容 | 耗时 | 结果 |
| :--- | :--- | :--- | :--- | :--- |
| `internal/mcp` | `TestMCPStdioHandshakeAndAllTools` | 完整 MCP JSON-RPC 2.0 stdio 会话：`initialize` 握手 → `notifications/initialized`（无响应） → `tools/list`（6 个工具） → 依次调用 `list_services`、`get_flow_summary`、`find_impacted_tests`、`toggle_flow`、`reset_session`、`get_coverage_report` | 0.008s | ✅ PASS |

---

## 2. MCP 工具真实输出摘录

### 2.1 `get_flow_summary`（低 Token 诊断视图）
```text
TestID: tc-pay-fail
FirstError: shop-svc:shop/pay.Charge -> "card declined"
CallGraph:
  <root> -> shop-svc:shop.CheckoutHandler (count=1, max=61us)
  shop-svc:shop.CheckoutHandler -> shop-svc:shop/pay.Charge (count=1, max=32us)
```

### 2.2 `find_impacted_tests`（精准回归筛选）
```text
Impacted tests for "Charge" (1 matched):
- tc-pay-fail: shop-svc:shop/pay.Charge
```

### 2.3 `get_coverage_report`（覆盖率缺口定位）
```text
Statement Coverage: 3/5 (60.0%)
Uncovered Blocks:
  - shop/pay.go:47.1,50.2 (2 stmts)
```
