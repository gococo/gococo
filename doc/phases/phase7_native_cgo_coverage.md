# Phase 7 设计文档：CGO 跨语言覆盖率采集（C / C++ / Rust）

## 1. 目标

在 Phase 1~6 实现 Go 覆盖率、动态执行流、批量 SSE、MCP 与离线分析后，Phase 7 将 `gococo` 的在线覆盖率控制面扩展到 **CGO 调用的 C / C++ / Rust 代码**，实现**不杀进程在线拉取与在线清零**：
1. **纯 Go 零侵入**：通过 Go build tag（`linux && cgo` vs `!linux || !cgo`）隔离，纯 Go / `CGO_ENABLED=0` 项目不引入任何 CGO 或系统库依赖。
2. **双后端统一支持**：
   * **GCC `gcov`**（`__gcov_dump` / `__gcov_reset`）：适配 Linux 默认 GCC 工具链与 CMake C++ 项目；
   * **LLVM Source-Based Coverage**（`__llvm_profile_write_file` / `__llvm_profile_reset_counters` / `__llvm_profile_set_filename`）：一套标准同时覆盖 **Clang C/C++** 与 **Rust（`RUSTFLAGS="-C instrument-coverage"`）**。
3. **支持主程序 + 多个 `.so` 动态库**：使用 `dl_iterate_phdr` + `dlopen(path, RTLD_LAZY | RTLD_NOLOAD)` + `dlsym` 遍历进程地址空间中所有已加载的共享库，对函数指针去重后逐一调用 dump / reset，避免仅刷到第一个 `.so` 的坑。
4. **一键编译体验**：`gococo build --native-cov=gcov|llvm`（环境变量 `GOCOCO_BUILD_NATIVE_COV`）自动注入 `CGO_CFLAGS` / `CGO_CXXFLAGS` / `CGO_LDFLAGS`（含 `-Wl,--export-dynamic` 确保主程序符号可被 `dlsym` 发现）。

---

## 2. 架构设计

```text
gococo build --native-cov=gcov|llvm --flow -o app ./cmd/server
   │
   ├─ gcov 模式：自动追加 CGO_CFLAGS/CXXFLAGS="--coverage -fprofile-update=atomic"
   │                      CGO_LDFLAGS="--coverage -Wl,--export-dynamic"
   └─ llvm 模式：自动追加 CGO_CFLAGS/CXXFLAGS="-fprofile-instr-generate -fcoverage-mapping"
                          CGO_LDFLAGS="-fprofile-instr-generate -Wl,--export-dynamic"

运行期 Agent 控制面 (agent/server.go):
   ├── GET  /gococo              ──► Go runtime/coverage (WriteMeta + WriteCounters)
   ├── GET  /gococo/native       ──► 遍历 dl_iterate_phdr + dlsym：
   │                                   - LLVM: 写临时 .profraw 并打包返回
   │                                   - gcov: 调 __gcov_dump()，扫描并返回 .gcda 文件
   ├── POST /gococo/native/clear ──► 仅清零 C/C++/Rust 计数器
   └── POST /gococo/clear        ──► 同时清零 Go + C/C++/Rust 计数器
```

---

## 3. 验证计划

1. **编译与兼容性测试**：
   * 验证 `CGO_ENABLED=0 go build ./cmd/gococo`（纯 Go 静态编译）无任何报错；
   * 验证 `CGO_ENABLED=1 go test ./agent/...` 正常编译并测试 `/gococo/native` 端点。
2. **真实 CGO + C 共享库端到端测试（`internal/toolexec/native_cov_e2e_test.go`）**：
   * 创建一个外部项目，包含一个独立编译的 C 共享库 `libcalc.so`（用 `gcc --coverage -fprofile-update=atomic -shared -fPIC` 编译，含两个分支 `calc_branch(x)`）和一个 Go HTTP 服务通过 CGO 调用该 C 库；
   * 使用 `gococo build --native-cov=gcov` 零侵入编译 Go 服务并启动；
   * 发起 HTTP 请求触发正数分支 → 调用 `GET /gococo/native` → 验证不杀进程在线 dump 出 `.gcda` 并通过 `gcov` 验证 C 源码正数分支命中、负数分支为 `#####`；
   * 调用 `POST /gococo/clear` 在线清零 → 再次 dump → 验证 C 计数器归零！
