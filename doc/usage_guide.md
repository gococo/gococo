# gococo 使用指南

## 快速开始

### 1. 在您的服务中集成 gococo

在您的 main 包中导入 gococo:

```go
package main

import (
    _ "github.com/gococo/gococo"
)

func main() {
    // 您的应用代码
}
```

### 2. 使用覆盖率编译

使用 Go 官方的 `-cover` 标志编译您的服务:

```bash
go build -cover -o myservice
```

### 3. 运行服务

```bash
# 使用默认配置运行 (端口 6060, 端点 /gococo)
./myservice

# 或者通过环境变量配置
GOCOCO_PORT=6060 GOCOCO_ENDPOINT=/gococo ./myservice
```

服务启动后,会自动暴露覆盖率数据接口:
- `http://localhost:6060/gococo` - 获取覆盖率数据
- `http://localhost:6060/gococo/clear` - 清除覆盖率数据
- `http://localhost:6060/gococo/health` - 健康检查

## 中心服务器使用

### 启动中心服务器

```bash
# 使用 Makefile
make start-server

# 或直接运行
go run cmd/gococo-server/main.go -addr :8080
```

### 注册微服务

将您的微服务注册到中心服务器:

```bash
curl -X POST http://localhost:8080/api/services/register \
  -H "Content-Type: application/json" \
  -d '{
    "name": "user-service",
    "url": "http://localhost:6060/gococo"
  }'
```

### 查看已注册的服务

```bash
curl http://localhost:8080/api/services
```

### 收集覆盖率数据

```bash
# 从所有服务收集覆盖率
curl http://localhost:8080/api/coverage/collect

# 获取合并后的覆盖率文件
curl http://localhost:8080/api/coverage/merge > coverage.txt

# 生成 HTML 报告
go tool cover -html=coverage.txt -o coverage.html

# 查看函数级别的覆盖率
go tool cover -func=coverage.txt
```

### 清除覆盖率数据

```bash
# 清除所有服务的覆盖率计数器
curl -X POST http://localhost:8080/api/coverage/clear
```

## 配置选项

通过环境变量配置 gococo agent:

| 环境变量 | 说明 | 默认值 |
|---------|------|--------|
| `GOCOCO_ENABLED` | 是否启用 gococo | `true` |
| `GOCOCO_PORT` | HTTP 服务器端口 | `6060` |
| `GOCOCO_ENDPOINT` | HTTP 端点路径 | `/gococo` |
| `GOCOCO_HOST` | HTTP 服务器主机地址 | `0.0.0.0` |

示例:

```bash
export GOCOCO_ENABLED=true
export GOCOCO_PORT=6060
export GOCOCO_ENDPOINT=/gococo
export GOCOCO_HOST=0.0.0.0

./myservice
```

## 完整示例

### 场景: 微服务系统集成测试覆盖率收集

假设您有三个微服务: `user-service`, `order-service`, `payment-service`

#### 步骤 1: 修改服务代码

在每个服务的 main 包中添加:

```go
import _ "github.com/gococo/gococo"
```

#### 步骤 2: 编译服务

```bash
# 编译 user-service
cd user-service
go build -cover -o user-service
cd ..

# 编译 order-service
cd order-service
go build -cover -o order-service
cd ..

# 编译 payment-service
cd payment-service
go build -cover -o payment-service
cd ..
```

#### 步骤 3: 配置并启动服务

```bash
# 启动 user-service (覆盖率端口 6060)
GOCOCO_PORT=6060 ./user-service/user-service &

# 启动 order-service (覆盖率端口 6061)
GOCOCO_PORT=6061 ./order-service/order-service &

# 启动 payment-service (覆盖率端口 6062)
GOCOCO_PORT=6062 ./payment-service/payment-service &
```

#### 步骤 4: 启动中心服务器并注册服务

```bash
# 启动中心服务器
./gococo-server -addr :8080 &

# 注册服务
curl -X POST http://localhost:8080/api/services/register \
  -d '{"name":"user-service","url":"http://localhost:6060/gococo"}'

curl -X POST http://localhost:8080/api/services/register \
  -d '{"name":"order-service","url":"http://localhost:6061/gococo"}'

curl -X POST http://localhost:8080/api/services/register \
  -d '{"name":"payment-service","url":"http://localhost:6062/gococo"}'
```

#### 步骤 5: 执行集成测试

运行您的集成测试脚本,调用各个微服务的接口...

#### 步骤 6: 收集并分析覆盖率

```bash
# 收集并合并覆盖率数据
curl http://localhost:8080/api/coverage/merge > integration-coverage.txt

# 生成 HTML 报告
go tool cover -html=integration-coverage.txt -o integration-coverage.html

# 查看覆盖率摘要
go tool cover -func=integration-coverage.txt

# 清除覆盖率数据,准备下一轮测试
curl -X POST http://localhost:8080/api/coverage/clear
```

## API 参考

### Agent 端点

| 方法 | 路径 | 说明 |
|-----|------|------|
| GET | `/gococo` | 获取覆盖率数据 |
| POST | `/gococo/clear` | 清除覆盖率计数器 |
| GET | `/gococo/health` | 健康检查 |

### 中心服务器端点

| 方法 | 路径 | 说明 |
|-----|------|------|
| GET | `/api/services` | 列出所有注册的服务 |
| POST | `/api/services/register` | 注册新服务 |
| POST | `/api/services/unregister` | 注销服务 |
| GET | `/api/coverage/collect` | 从所有服务收集覆盖率 |
| GET | `/api/coverage/merge` | 获取合并后的覆盖率文件 |
| POST | `/api/coverage/clear` | 清除所有服务的覆盖率 |
| GET | `/health` | 服务器健康检查 |

## 最佳实践

### 1. 持续集成中的使用

在 CI/CD 流程中集成覆盖率收集:

```yaml
# .gitlab-ci.yml 示例
integration-test:
  stage: test
  script:
    # 启动所有服务
    - ./start-services.sh

    # 运行集成测试
    - ./run-integration-tests.sh

    # 收集覆盖率
    - curl http://localhost:8080/api/coverage/merge > coverage.txt

    # 生成报告
    - go tool cover -html=coverage.txt -o coverage.html
  artifacts:
    paths:
      - coverage.html
      - coverage.txt
```

### 2. 定期清除覆盖率数据

在长时间运行的服务中,建议定期清除覆盖率数据:

```bash
# 使用 cron 定时任务
0 0 * * * curl -X POST http://localhost:8080/api/coverage/clear
```

### 3. 监控覆盖率端点健康状态

定期检查服务的覆盖率端点是否正常:

```bash
# 健康检查脚本
for service in service1 service2 service3; do
  curl -f http://localhost:${PORT}/gococo/health || echo "$service health check failed"
done
```

### 4. Docker 环境中使用

Dockerfile 示例:

```dockerfile
FROM golang:1.21 AS builder

WORKDIR /app
COPY . .

# 使用 -cover 编译
RUN go build -cover -o myservice

FROM debian:bookworm-slim
COPY --from=builder /app/myservice /usr/local/bin/

# 暴露服务端口和覆盖率端口
EXPOSE 8080 6060

# 设置环境变量
ENV GOCOCO_ENABLED=true
ENV GOCOCO_PORT=6060

CMD ["myservice"]
```

docker-compose.yml 示例:

```yaml
version: '3'
services:
  gococo-server:
    build: ./gococo-server
    ports:
      - "8080:8080"

  service1:
    build: ./service1
    ports:
      - "8081:8081"
      - "6060:6060"
    environment:
      - GOCOCO_ENABLED=true
      - GOCOCO_PORT=6060

  service2:
    build: ./service2
    ports:
      - "8082:8082"
      - "6061:6060"
    environment:
      - GOCOCO_ENABLED=true
      - GOCOCO_PORT=6060
```

## 故障排查

### 问题: 服务启动时没有看到 gococo 日志

**解决方案:**
1. 检查 `GOCOCO_ENABLED` 环境变量是否设置为 `true`
2. 确认服务是使用 `go build -cover` 编译的
3. 检查导入语句: `import _ "github.com/gococo/gococo"`

### 问题: 无法获取覆盖率数据

**解决方案:**
1. 确认服务使用 `-cover` 标志编译
2. 检查端口是否被占用
3. 查看服务日志中是否有错误信息
4. 尝试访问健康检查端点: `curl http://localhost:6060/gococo/health`

### 问题: 合并覆盖率时出错

**解决方案:**
1. 确认所有服务使用相同版本的 Go 编译
2. 检查覆盖率模式是否一致 (set/count/atomic)
3. 确保服务都已经执行过代码 (有覆盖率数据)

### 问题: 覆盖率数据为空

**解决方案:**
1. 确认已经执行了测试或调用了服务接口
2. 检查是否使用了 `-cover` 标志编译
3. 尝试清除并重新收集覆盖率数据

## 进阶用法

### 自定义覆盖率处理

如果需要自定义覆盖率数据处理,可以直接使用 agent 包:

```go
package main

import (
    "log"

    "github.com/gococo/gococo/agent"
)

func main() {
    // 获取覆盖率数据
    data, err := agent.GetCoverageData()
    if err != nil {
        log.Fatal(err)
    }

    // 自定义处理
    // ...

    // 清除覆盖率
    if err := agent.ClearCoverageData(); err != nil {
        log.Fatal(err)
    }
}
```

### 程序化管理中心服务器

```go
package main

import (
    "log"

    "github.com/gococo/gococo/server"
)

func main() {
    srv := server.NewHTTPServer()
    central := srv.GetCentralServer()

    // 注册服务
    central.RegisterService("service1", "http://localhost:6060/gococo")

    // 收集覆盖率
    coverage, err := central.CollectAllCoverage()
    if err != nil {
        log.Fatal(err)
    }

    // 处理覆盖率数据
    // ...
}
```

## 性能考虑

1. **覆盖率收集的开销**: 使用 `-cover` 编译会增加一定的运行时开销 (通常 <10%)
2. **存储**: 覆盖率数据会占用一定内存,长时间运行建议定期清除
3. **网络**: 中心服务器并发收集多个服务的覆盖率,网络带宽需要考虑
4. **生产环境**: 建议只在测试环境启用覆盖率收集,生产环境可设置 `GOCOCO_ENABLED=false`
