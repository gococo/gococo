# Phase 7 测试结果报告：CGO 跨语言覆盖率采集（C / C++ / Rust）

- **测试时间**：2026-12-22
- **测试环境**：Linux (`linux/amd64`), Go `go1.27.1`, GCC `11.4.0`, `gcov 11.4.0`
- **测试命令**：`go vet ./... && CGO_ENABLED=0 go build ./cmd/gococo && go test -v -run TestE2ENativeCGOCoverageDumpAndReset ./internal/toolexec/...`
- **总体结论**：✅ **全部通过（PASS，4.89s）**

---

## 1. 测试用例明细

| 验证项 | 内容 | 结果 |
| :--- | :--- | :---: |
| 纯 Go 静态编译兼容性 | `CGO_ENABLED=0 go build ./cmd/gococo`（通过 `//go:build !linux \|\| !cgo` 隔离 stub） | ✅ PASS |
| 真实 CGO + C `.so` 在线拉取与清零 | `TestE2ENativeCGOCoverageDumpAndReset`：编译 `libcalc.so`（`gcc --coverage -fprofile-update=atomic -shared -fPIC -Wl,-u,__gcov_dump -Wl,-u,__gcov_reset`），再用 `gococo build --native-cov=gcov` 零侵入编译 Go HTTP 服务 | ✅ PASS (4.89s) |

---

## 2. E2E 真实输出摘录（进程不退出，在线 Dump + 在线清零）

1. **触发正数分支 `GET /calc?x=21` → 在线拉取 `GET /gococo/native`**：
   ```text
   Online native dump: backends=[gcov] dumpedCount=1 files=1
   File 'calc.c'
   Lines executed:75.00% of 4
           1:    1:int calc_branch(int x) {
           1:    2:    if (x > 0) {
           1:    3:        return x * 2;
           -:    4:    }
       #####:    5:    return -x;
           -:    6:}
   ```
2. **在线清零 `POST /gococo/clear`**：
   ```json
   {"message":"Coverage data cleared","native_backends":["gcov"],"native_reset":1,"status":"success"}
   ```
   清零后删除旧 `.gcda` 再次在线 dump，`calc.c` 第 3 行计数器准确归零为 `#####`。

---

## 3. 实施过程中发现的关键工程细节

* **静态 `libgcov.a` 符号按需链接问题**：在 GCC 11+ 下，如果 `.so` 或主程序没有显式引用 `__gcov_dump` / `__gcov_reset`，链接器不会从 `libgcov.a` 中拉入这两个符号，`dlsym` 会返回 `NULL`。
* **解法**：链接阶段追加 `-Wl,-u,__gcov_dump -Wl,-u,__gcov_reset -Wl,--export-dynamic`（LLVM 路线同理追加 `-Wl,-u,__llvm_profile_write_file -Wl,-u,__llvm_profile_reset_counters -Wl,--export-dynamic`）。`gococo build --native-cov=gcov|llvm` 已自动注入这些参数。
