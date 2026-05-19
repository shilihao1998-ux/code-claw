# go-tiny-claw

TestHarness Agent 是一个本地 Agent Harness，用于编排代码实现、Java Maven 单测执行、失败修复和结果校验。

## 本地启动

1. 安装 Go。

```bash
go version
```

2. 准备本地配置。

```bash
cp config/app.example.json config/app.json
```

编辑 `config/app.json`，填入模型 API Key、JDK、Maven、本地仓库、日志目录和允许访问的项目根目录。

3. 启动 Web Console。

```bash
go run ./cmd/claw -web
```

默认访问：

```text
http://127.0.0.1:18080
```

## 其他启动方式

终端聊天模式：

```bash
go run ./cmd/claw -chat
```

单次执行：

```bash
go run ./cmd/claw -prompt "帮我运行某个 Java Maven 接口单测"
```

从文件读取任务：

```bash
go run ./cmd/claw -prompt-file /path/to/prompt.txt
```

## 配置说明

`config/app.json` 是本地私有配置，已被 `.gitignore` 忽略，不要提交真实 Key。

常用字段：

- `agent.provider`: 当前大脑模型，支持 `minimax` 或 `deepseek`。
- `maven.path`: Maven 命令路径，例如 `mvn` 或 `/opt/homebrew/bin/mvn`。
- `java.home`: JDK 路径。
- `project.allowedRoots`: 允许 Agent 读写的业务项目根目录。
- `repair.maxAttempts`: 自动修复最大次数。
- `workflow.implementation.maxTurns`: 代码实现阶段最大工具调用轮次。

## 验证

```bash
go test ./...
```
