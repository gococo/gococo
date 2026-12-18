# Phase 6 测试结果报告：CGO 多微服务 + 真实 `gococo mcp` 子进程全链路 E2E

- **测试时间**：2026-12-17
- **测试环境**：Linux (`linux/amd64`), Go `go1.27.1`, `CGO_ENABLED=1`
- **测试命令**：`go test -v -run TestE2ECGOMultiServiceAndMCPSubprocess ./internal/toolexec/...`
- **总体结论**：✅ **通过（PASS，11.87s）**

---

## 1. 验证场景（大型 CGO 多微服务编译与运行特征）

1. **Drop-in `GO` 包装模式**：通过环境变量 `GOCOCO_BUILD_FLOW=1`、`GOCOCO_BUILD_FLOW_PKG=cgosvc` 与 `GO=gococo`，零改动构建参数；同时验证 `gococo env GOVERSION` 原样透传。
2. **CGO + 编译标签 + `ldflags` + 编译器指令**：
   * `cgosvc/engine` 同时包含 `import "C"`（`cgo_math.go`）与纯 Go 业务文件（`compute.go`，含 `//go:nosplit` 函数）；
   * `svc-b` 使用 `-tags cgo_demo`、`-ldflags=-X main.Version=2.6-test` 与单文件入口 `./cmd/svcb/main.go`。
3. **多进程全链路**：启动真实 `gococo-server`、`svc-a`、`svc-b` 与 `gococo mcp` 四个独立进程，验证跨服务 `X-Test-ID` 透传、覆盖率合并、执行流汇总与 MCP stdio 协议交互。

---

## 2. 真实 `gococo mcp` 子进程输出摘录

### 2.1 `get_flow_summary`（`test_id=tc-cgo-fail`）
```text
TestID: tc-cgo-fail
FirstError: svc-b:cgosvc/engine.Compute -> "negative vector dim"
CallGraph:
  <root> -> svc-a:main.proxyHandler (count=1, max=350us)
  <root> -> svc-b:main.computeHandler (count=1, max=115us)
  svc-b:main.computeHandler -> svc-b:cgosvc/engine.Compute (count=1, max=67us)
```

### 2.2 `find_impacted_tests`（`symbol=Compute`）
```text
Impacted tests for "Compute" (2 matched):
- tc-cgo-fail: svc-b:cgosvc/engine.Compute, svc-b:main.computeHandler
- tc-cgo-ok: svc-b:cgosvc/engine.Compute, svc-b:main.computeHandler
```

### 2.3 `get_coverage_report`（双服务真实二进制覆盖率合并，含 CGO 文件）
```text
computeHandler	100.0%
proxyHandler	83.3%
NativeDouble	100.0%   (cgo_math.go)
fastGuard	100.0%   (//go:nosplit)
Compute		100.0%
total:		(statements) 92.6%

Statement Coverage: 25/27 (92.6%)
Uncovered Blocks:
  - cgosvc/cmd/svca/main.go:18.3,20.1 (2 stmts)
```
