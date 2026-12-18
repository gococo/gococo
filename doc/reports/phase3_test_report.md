# Phase 3 测试结果报告：动态执行流 AST 插桩与运行时追踪

- **测试时间**：2026-12-17
- **测试环境**：Linux (`linux/amd64`), Go `go1.27.1`
- **测试命令**：`go vet ./... && go test -v ./flow/... ./internal/toolexec/...`
- **总体结论**：✅ **全部通过（PASS）**

---

## 1. 测试用例明细

| 包 | 用例名称 | 验证内容 | 耗时 | 结果 |
| :--- | :--- | :--- | :--- | :--- |
| `flow` | `TestFlowCallGraphAsyncAndErrors` | 同步调用边、`GoWrap` 跨协程异步边与 `TestID` 透传、`CheckError` 错误捕获、多 `TestID` 隔离、`SetEnabled(false)` 动态开关 | 0.00s | ✅ PASS |
| `internal/toolexec` | `TestE2EDynamicFlowInstrumentation` | 对全新外部多包项目（`main` + `flowdemo/biz`）执行 `gococo build --flow --flow-pkg=flowdemo`，验证跨包调用、接口动态分发、`go` 协程派生、`err != nil` 捕获 | 9.73s | ✅ PASS |
| `internal/toolexec` | Phase 2 回归用例 | `TestParseToolArgs`、`TestAugmentImportCfgPreservesExisting`、`TestE2EZeroIntrusionBuildWithEmbed` | 10.69s | ✅ PASS |

---

## 2. E2E 真实捕获的执行流输出

向零侵入插桩编译的外部服务 `flowdemo` 发送 `GET /order?amount=-5` 后，`/gococo/flow` 返回的动态调用边与错误事件：

```text
edge: <root> -> main.main (async=false count=1)
edge: <root> -> main.handleOrder (async=false count=1)
edge: main.handleOrder -> flowdemo/biz.ProcessOrder (async=false count=1)
edge: flowdemo/biz.ProcessOrder -> flowdemo/biz.(*OrderValidator).Validate (async=false count=1)
edge: flowdemo/biz.ProcessOrder -> flowdemo/biz.func$1 (async=true count=1)
edge: flowdemo/biz.func$1 -> flowdemo/biz.AuditAsync (async=false count=1)

error: flowdemo/biz.(*OrderValidator).Validate -> "amount must be positive"
error: flowdemo/biz.ProcessOrder -> "amount must be positive"
```

关键验证点全部达成：
1. **接口动态分发**：`ProcessOrder(v Validator, ...)` 通过接口调用，真实落点 `(*OrderValidator).Validate` 被准确捕获。
2. **跨协程派生**：`go func() { AuditAsync() }()` 被自动改写，准确记录 `ProcessOrder -> func$1 (async=true) -> AuditAsync`。
3. **错误源头追踪**：按时序首先捕获源头函数 `(*OrderValidator).Validate` 返回 `"amount must be positive"`，随后捕获上层 `ProcessOrder` 透传该错误。
