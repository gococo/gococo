# Phase 2 测试结果报告：`-toolexec` 编译期代理与零侵入自动注入

- **测试时间**：2026-12-17
- **测试环境**：Linux (`linux/amd64`), Go `go1.27.1`
- **测试命令**：`go test -v ./internal/toolexec/...`
- **总体结论**：✅ **全部通过（PASS）**

---

## 1. 测试用例明细

| 用例名称 | 验证内容 | 耗时 | 结果 |
| :--- | :--- | :--- | :--- |
| `TestParseToolArgs` | 解析 `compile`/`link` 的 `-p`、`-importcfg`、`-V=full` 及 `.go` 文件参数 | 0.00s | ✅ PASS |
| `TestAugmentImportCfgPreservesExisting` | 验证 `importcfg` 增量注入：保留并绝不覆盖原有 `packagefile`，仅追加缺失的运行时包 | 0.00s | ✅ PASS |
| `TestE2EZeroIntrusionBuildWithEmbed` | 对无 `gococo` 依赖且含 `//go:embed` 的全新外部 Go 项目执行 `gococo build`，验证零侵入自动注入、在线覆盖率采集、`go tool cover -func` 解析及二次构建缓存加速 | 1.12s | ✅ PASS |

---

## 2. E2E 核心验证结果

1. **`go.mod` 零污染**：构建前后 `cleanproj/go.mod` 字节级一致，无任何依赖写入。
2. **`//go:embed` 原生兼容**：访问业务接口 `/hello?name=gococo` 正确返回嵌入文件内容 `embedded-ok:gococo`。
3. **自动注入 Agent 生效**：未手动 import `gococo`，进程启动后自动监听 `GOCOCO_PORT` 并通过 `/gococo` 返回合法二进制覆盖率，经 `CentralServer` 合并后 `go tool cover -func` 输出：
   ```text
   cleanproj/main.go:13:	greet		66.7%
   cleanproj/main.go:20:	main		100.0%
   total:			(statements)	83.3%
   ```
4. **Go 编译缓存生效**：二次执行 `gococo build` 仅耗时 **168.8ms**。

---

## 3. 实施过程中发现并修复的问题

* **发现**：`runtime/coverage.WriteCounters` 要求目标二进制必须以 `-covermode=atomic` 编译，默认的 `-covermode=set` 会在运行时报错 `WriteCounters invoked for program built with -covermode=set`。
* **修复**：在 `cmd/gococo/main.go` 中，若用户未显式指定 `-covermode`，`gococo build` 自动附加 `-covermode=atomic`。
