<p align="center"><img src="docs/assets/banner.svg" alt="Go Freehand — 轻量智能体运行环境" width="100%"></p>

<p align="center"><strong>一个用 Go 构建的轻量智能体运行环境</strong><br>
在独立工作区内运行命令、管理上下文，并把任务保存在本机。</p>

<p align="center"><a href="https://github.com/btop251/freehand_go/actions/workflows/ci.yml"><img src="https://github.com/btop251/freehand_go/actions/workflows/ci.yml/badge.svg" alt="CI"></a> &nbsp; <strong>Linux · Go 1.22+ · CLI + Web</strong></p>

一个只给模型提供 Bash 工具的编程助手。它在隔离的项目副本里读写代码、运行测试，最后生成可审阅的 Git 补丁。你可以在终端开始任务，在本机 Web 界面继续同一会话。

[使用手册](docs/usage.md) · [功能对照](docs/parity.md) · [历史压缩实验](docs/experiment-01.md) · [安全与隐私](SECURITY.md) · [贡献指南](CONTRIBUTING.md)

## 一分钟跑通

需要 Linux、Go 1.22 或更高版本、Bash、Git 和 [Bubblewrap](https://github.com/containers/bubblewrap)。系统需要允许创建用户命名空间。离线演示还会用到 `seq`、`tee` 和 `awk`。

```bash
git clone https://github.com/btop251/freehand_go.git
cd freehand_go
CGO_ENABLED=0 go build -trimpath -buildvcs=false -o go_freehand .
./go_freehand demo
```

预期输出为 **求和结果为 500500**。演示用脚本模拟模型决策，Bash 会实际生成文件并计算总和。整个过程无需账号或模型额度。也可以用 `make smoke` 在临时目录里自动验证两种历史策略。

## 接入真实模型

默认使用兼容 OpenAI Chat Completions 的接口。启动 Web 后点击“模型设置”，可以选择供应商、填写接口地址和 API Key，并输入或获取模型 ID。模型需要支持工具调用。设置保存在本机用户配置目录，密钥以仅当前用户可读的明文文件保存。

```bash
./go_freehand doctor
./go_freehand web        # 打开终端打印的本机地址，进入模型设置
./go_freehand chat       # 交互终端，使用已保存的设置
```

终端也可以通过 `OPENAI_API_KEY`、`OPENAI_MODEL`、`OPENAI_BASE_URL`、`--model`、`--api-base` 和配置文件设置。详见[使用手册](docs/usage.md#配置与脚本)。目前支持 OpenAI 兼容接口和 Magpie，尚不支持原版的 ChatGPT 账号登录与原生 Anthropic 等接口。

也可以显式使用本机 [Magpie](https://usemagpie.ai/docs/integrate)，在 Magpie 中启用 WorkBuddy 后执行。

```bash
./go_freehand models --provider magpie
./go_freehand --provider magpie -p '计算 1 到 100 的平方和。'
./go_freehand -c --model workbuddy/deepseek-v4-pro -p '用另一种方法核对。'
```

提交真实任务会消耗模型额度。单次执行用 `-p`，追加问题用 `-c`，指定会话用 `--resume ID`。默认的 Magpie 模型仅在显式选择 Magpie 后生效。

## 在副本中修复代码

```bash
./go_freehand --workspace ../my-project -p '找出失败的测试，修复实现并再跑一次测试。'
# 用上一步打印的会话 ID 替换 ID
./go_freehand sessions diff ID -o changes.patch
git -C ../my-project apply --check -p2 < changes.patch
```

程序不会自动把改动写回原项目。阅读补丁后按 [手册](docs/usage.md#给它一个项目) 应用。中断后可用 `--resume ID --retry` 继续，`/undo` 和 `/redo` 逐步恢复任务的消息和工作区文件。使用 `/fork` 或 `sessions fork ID` 可以复制会话及工作区。

> [!IMPORTANT]
> 模型命令自动执行。Bash 没有网络，宿主进程仍会把提示和工具结果发给模型。只导入可以交给该服务处理的文件，使用 [`.freehandignore`](docs/usage.md#自定义导入范围) 排除私有内容。请勿公开 `.freehand/`、完整事件日志或 Web 启动链接。

## 工作原理

```mermaid
flowchart LR
    CLI[终端] --> A[Go 执行循环]
    Web[本机 Web] --> A
    A <-->|流式响应与工具调用| M[模型网关或兼容接口]
    A -->|命令| B[Bubblewrap 内的 Bash]
    B -->|结果与历史修改| A
    A --> S[(本地会话与快照)]
    B --> W[项目副本]
```

| 模块 | 负责的行为 |
| --- | --- |
| [执行循环](internal/harness/agent.go) · [历史校验](internal/harness/transcript.go) | 保留本轮工具结果，校验历史编辑，接口拒绝时回滚 |
| [会话](internal/harness/session.go) · [工作区](internal/harness/workspace.go) | 写锁、断点恢复、撤销与补丁导出 |
| [Bash](internal/harness/bash.go) | 隔离命令、超时取消和大输出落盘 |
| [模型接入](internal/model/client.go) · [流式协议](internal/model/chat.go) | 网关发现、分段工具参数、重试与用量统计 |
| [CLI](main.go) · [终端](chat.go) · [Web](web.go) | 交互、脚本调用、事件输出、会话导出 |

项目受 [微软 FreeHand](https://github.com/microsoft/FreeHand) 启发，是独立的 Go 实现。HTML、CSS 和提示词嵌入同一个二进制。当前面向 Linux。ACP 支持文本会话的基础协议，项目技能支持 `.agents/skills` 中的 `SKILL.md`。MCP、图片输入、原生桌面端、Windows 和 macOS 尚未实现。

## 技能与编辑器

通过 `--workspace` 导入项目时，程序会发现项目中的 `.agents/skills/<技能名>/SKILL.md`，并将名称、说明和路径提供给模型。模型可以按需用 Bash 阅读完整文件。使用 `./go_freehand skills --workspace ../my-project` 查看技能。

`./go_freehand acp` 提供基于标准输入输出的 ACP 基础接口，支持创建与恢复会话、文本请求、文本流和取消。当前不支持图片、音频及客户端传入的 MCP 服务。

## 开发验证

```bash
make check   # gofmt、go vet、单元与集成测试、竞态检测
make smoke   # 构建并运行两组离线实验
make bench   # 会话列表性能
```

CI 只运行本地模拟接口与离线演示。要检查真实模型和 Bash 能否协作，运行 `./go_freehand check`，这会使用模型额度。
