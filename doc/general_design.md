# 概要设计方案

本项目旨在设计一种 go 语言集测覆盖率收集方案，能够方便的在分布式微服务系统中，收集总体的集成测试覆盖率。

参考：
1. Go 语言最新支持讲插桩的计数器直接嵌入可执行文件中：https://go.dev/doc/build-cover。
2. 以前官方没有该方案时，有 https://github.com/lyyyuna/goc 这个手动源码级插桩并分布式收集覆盖率的方案。

需要结合上面两种方案，基于最新的 Go 官方集测插桩方式，设计一种新的分布式覆盖率收集方式。大概思路如下：

假设我们的库名字叫 `github.com/gococo/gococo`。

原理是基于 https://pkg.go.dev/runtime/coverage 这个库，获取 `go build -cover` 二进制中的计数器。

一、用户使用这个方式：

```go
import _ "github.com/gococo/gococo"

func main() {}
```

在 main 包引入这个库，引入这个库后，gococo 就会像 prometheus 库一样，对外暴露一个 http 接口 "/gococo"。

二、用户使用 Go 语言官方的 `go build -cover` 的方式来进行编译。

gococo 所有的可配置参数来自于一些环境变量 `GOCOCO_xxx`，比如是否启用 GOCOCO, 暴露端口号, 暴露的端点路径等等。

三、设计一个中心服务。用户访问该中心服务时，中心服务区可以去各个微服务上暴露的 http 接口获取覆盖率，参考 https://pkg.go.dev/runtime/coverage 库提供的功能。整体类似于 prometheus 的方式。https://github.com/lyyyuna/goc 是推送的方式，这个我们不参考，但是 goc 提供的，合并覆盖率，清除覆盖率等等功能，gococo 也要实现。
