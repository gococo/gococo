# Phase 2 设计文档：`-toolexec` 编译期代理与零侵入自动注入

## 1. 目标

在 Phase 1 修通官方 `runtime/coverage` 底座后，用户仍需在业务代码中手动添加 `import _ "github.com/gococo/gococo"` 并修改 `go.mod`。

Phase 2 实现统一的 CLI 工具 `gococo`（`cmd/gococo`），提供 `gococo build` 命令，基于 Go 原生 `go build -cover -toolexec=...` 实现：
1. **零代码侵入、零 `go.mod` 污染**：被测项目无需修改源码、无需在 `go.mod` 中引入 `gococo`。
2. **100% 兼容 Go 现代工程特性**：天然支持 `//go:embed`、`cgo`、`go.work`、泛型与 `internal` 包（不拷贝源码目录）。
3. **复用 Go 原生编译缓存**：正确响应 `-V=full` 版本查询，将 `gococo` 版本与插桩配置哈希拼入工具版本签名。
4. **为 Phase 3 动态执行流插桩预留扩展点**：在 `compile` 阶段建立包过滤与源码改写管线，并保证 `//line` 行号保真。

---

## 2. 核心架构

```text
用户执行: gococo build -o app ./cmd/server
            │
            ├─ 1. 预编译 gococo 运行时包 (go list -export -deps)
            │     生成 runtime-importcfg.json (ImportPath -> .a 归档路径)
            │
            └─ 2. 调用: go build -cover -toolexec="<gococo-bin> __toolexec" -o app ./cmd/server
                     │
                     ├─ [compile -V=full]  ──► 透传并在输出末尾附加 gococo=<cfgHash>（启用 build cache）
                     ├─ [compile -p main]  ──►
                     │     a. 在临时目录生成 __gococo_inject.go (import _ "github.com/gococo/gococo")
                     │     b. 将缺失的 packagefile 追加到 -importcfg 副本
                     │     c. 将 __gococo_inject.go 加入编译参数执行真实 compile
                     ├─ [compile 其他包]   ──► 直接透传（Phase 3 将在此挂载业务包 AST 插桩）
                     └─ [link]             ──► 将运行时及其传递依赖缺失的 packagefile 追加到 -importcfg 副本，执行真实 link
```

---

## 3. 关键技术细节

### 3.1 单二进制双角色设计
`cmd/gococo` 同时承担前端 CLI（`gococo build`）与 `-toolexec` 代理（`gococo __toolexec <tool> <args...>`）两个角色。`gococo build` 通过 `os.Executable()` 获取自身绝对路径传给 `-toolexec`，避免额外的 PATH 配置与版本错配。

### 3.2 `importcfg` 动态注入（零 `go.mod` 污染）
1. `gococo build` 在调用用户项目的 `go build` 之前，先在 `gococo` 运行时模块目录执行：
   ```bash
   go list -export -deps -f '{{.ImportPath}}={{.Export}}' github.com/gococo/gococo
   ```
   获取 `github.com/gococo/gococo`、`github.com/gococo/gococo/agent` 以及它们所依赖的标准库包（如 `runtime/coverage`、`net/http` 等）的 `.a` 归档路径映射表，写入临时文件并通过环境变量 `GOCOCO_TOOLEXXEC_CFG` 传递给子进程。
2. 拦截 `compile`（`-p main`）和 `link` 时，解析原始 `-importcfg` 中已存在的 `packagefile` 键集合，**仅追加原始 `importcfg` 中缺失的条目**到临时副本，绝不覆盖被测项目自身的包或标准库版本。

### 3.3 编译缓存兼容（`-V=full`）
Go 的构建系统会调用 `<toolexec> <tool> -V=full` 计算构建缓存键。`__toolexec` 检测到 `-V=full` 时，执行真实工具并在其标准输出末尾附加 `gococo=<configHash>`。当插桩配置不变时，二次构建直接命中 Go 原生缓存。

---

## 4. 验证计划

1. **单元测试（`internal/toolexec`）**：
   * `compile` 参数解析（`-p`、`-importcfg`、`-V=full`、`.go` 文件列表）。
   * `importcfg` 合并逻辑（不覆盖已有条目、正确追加缺失条目）。
2. **端到端测试（E2E）**：
   * 创建一个**完全干净的外部 Go 项目**（`go.mod` 中无任何 `gococo` 依赖），包含 `//go:embed` 静态资源与 HTTP 接口。
   * 使用 `gococo build -o app .` 编译。
   * 启动编译产物，验证：
     1. `//go:embed` 内容正常返回（证明不破坏官方特性）；
     2. 未手动 import `gococo`，但 `http://127.0.0.1:<port>/gococo` 自动生效并返回合法二进制覆盖率；
     3. 经 `CentralServer` 合并后 `go tool cover -func` 准确统计覆盖率。
   * 验证二次构建命中 Go 编译缓存且 `go.mod` 未被修改。
