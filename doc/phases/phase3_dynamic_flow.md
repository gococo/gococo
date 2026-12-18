# Phase 3 设计文档：动态执行流 AST 插桩与运行时追踪（`flow` 引擎）

## 1. 目标

在 Phase 2 打通 `-toolexec` 零侵入编译管线的基础上，Phase 3 实现完整的动态执行流追踪能力，通过 `gococo build --flow [--flow-pkg=<prefix>]` 在编译期对业务包自动插桩，运行时低开销捕获：
1. **确定性调用关系（谁调用了谁）**：包含普通函数、方法、匿名函数/闭包，以及通过 `interface` 动态分发的真实调用落点。
2. **跨 Goroutine 派生关系**：追踪 `go` 语句的父调用函数与异步调用边（`async: true`），并预留 `TestID` 跨协程透传。
3. **关键决策点（`err != nil` 捕获）**：在函数返回 `error` 的位置自动捕获非空错误文本及所在函数，为 AI Agent 排错提供第一现场。
4. **低开销与安全隔离**：原子动态开关（关闭时纳秒级短路）、有界事件缓冲（满时丢弃并计数，绝不阻塞主业务）、严格排除 `gococo` 自身包与标准库以杜绝递归与循环依赖。

---

## 2. 核心设计

### 2.1 确定性 `funcID` 与无锁并行编译
Go 构建系统会并行启动多个 `compile` 进程分别编译不同包。为避免跨进程共享全局自增 ID，采用确定性哈希：
```text
funcID = FNV-1a-32("<pkgPath>.<receiver>.<funcName>:<line>")   (若为 0 则置 1)
```
每个被插桩的包在编译期自动生成一个 `__gococo_flow_meta.go` 文件，在 `init()` 中调用 `__gococo_flow.RegisterFuncs(...)` 注册本包函数元数据表：
```go
type FuncMeta struct {
    ID       uint32 `json:"id"`
    Pkg      string `json:"pkg"`
    Receiver string `json:"receiver,omitempty"`
    Name     string `json:"name"`
    File     string `json:"file"`
    Line     int    `json:"line"`
}
```

### 2.2 AST 插桩规则（`internal/toolexec/instrument.go`）
仅对命中 `--flow-pkg` 前缀（未指定时默认仅 `main` 包）且不属于 `github.com/gococo/gococo` 的业务包进行 AST 改写：
1. **函数出入口（`ast.FuncDecl` & `ast.FuncLit`）**：
   跳过 `init` 与 `_` 函数，在函数体最前方插入：
   ```go
   __gococo_ts := __gococo_flow.Enter(<funcID>)
   defer __gococo_flow.Exit(<funcID>, __gococo_ts)
   ```
2. **错误返回探针（`CheckError`）**：
   若函数声明的最后一个返回值类型为 `error`，且 `return` 语句显式返回了与签名数量匹配的表达式（且最后一个表达式不是字面量 `nil`），将其改写为：
   ```go
   return ..., __gococo_flow.CheckError(<funcID>, <errExpr>)
   ```
   该改写不修改函数签名、不引入命名返回值遮蔽问题，100% 类型安全。
3. **跨协程派生（`ast.GoStmt`）**：
   对于无参调用 `go fn()` 或 `go func() { ... }()`，改写为：
   ```go
   go __gococo_flow.GoWrap(func() { fn() })()
   ```
   在调用协程捕获当前栈顶 `funcID` 与 `TestID`，传递给子协程并在子协程退出时清理影子栈。
4. **行号保真**：在改写后的文件开头保留 `//line <origPath>:1` 注释指令，确保堆栈与覆盖率行号准确。

### 2.3 `flow` 运行时引擎（`flow/`）
* **纯标准库实现**，零第三方依赖，可被 `toolexec` 无痛注入任何项目。
* **每协程影子栈**：通过零堆分配栈缓冲解析当前 `goid`，维护每个协程的调用栈 `[]frame`、`parentFuncID` 与 `testID`。
* **双视图存储**：
  * **聚合调用图（Edges）**：按 `(testID, callerID, calleeID, async)` 聚合调用次数、总耗时、最大耗时。
  * **有界事件流（Events）与错误流（Errors）**：固定上限环形缓冲（默认 4096 条事件、512 条错误），同时支持非阻塞订阅通道（为 Phase 4 SSE 推送提供底座）。
* **动态开关**：`flow.SetEnabled(bool)` 基于 `atomic.Bool`，默认受 `GOCOCO_FLOW_ENABLED` 控制（默认开启）。

---

## 3. 验证计划

1. **运行时单元测试（`flow/flow_test.go`）**：
   * 验证嵌套调用还原 `caller -> callee` 边与耗时统计；
   * 验证 `GoWrap` 跨协程捕获 `parent -> child` 异步边与 `TestID` 透传；
   * 验证 `CheckError` 捕获 `err != nil` 且忽略 `nil`；
   * 验证 `SetEnabled(false)` 关闭采集及 `Clear()` 重置数据但保留 `FuncMeta`。
2. **AST 插桩与 E2E 测试（`internal/toolexec/flow_e2e_test.go`）**：
   * 创建一个多包外部 Go 项目（含 `main` + `biz` 子包、接口动态调用、闭包、`go` 协程与 `err != nil` 返回）。
   * 使用 `gococo build --flow --flow-pkg=flowdemo` 编译并运行，验证真实进程中完整捕获跨包调用链、异步协程边与首次报错点。
