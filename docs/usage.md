# Go Freehand 使用手册

[回到首页](../README.md) · [安全与隐私](../SECURITY.md)

## 给它一个项目

在要处理的项目根目录执行下面的命令，按实际位置替换二进制路径。

```bash
/path/to/go_freehand --workspace . -p '找出失败的 Go 测试，修复实现并再次运行测试。'
/path/to/go_freehand sessions
```

也可以用 `chat --workspace .` 或 `web --workspace .`。新会话将项目复制到自己的 `work/`，之后恢复会话沿用该副本。未指定 `--workspace` 时从空目录开始。项目根目录下的 `AGENTS.md` 会随提示交给模型，大小上限 64 KiB。

用打印的会话 ID 替换下方的 `ID`。在原始项目根目录检查补丁，确认后再应用。补丁以导入时的项目快照为基准，因此保留两个路径前缀，需要 `-p2`。

```bash
/path/to/go_freehand sessions diff ID -o changes.patch
git apply --check -p2 changes.patch
git apply --stat -p2 changes.patch
# 阅读 changes.patch，确认后执行
git apply -p2 changes.patch
```

导入会跳过符号链接、特殊文件和部分常见敏感文件或大型目录，包括 `.git`、`.freehand`、指定的会话存储目录、`.env` 和 `.env.*`、`.ssh`、`*.pem`、`*.key`、`node_modules` 和 `.venv`。详见 [ignore.go](../internal/harness/ignore.go)。**这份过滤清单无法识别所有敏感数据。** 只导入允许模型读取的目录。工作区导入和制作撤销点各自限制为 256 MiB、20,000 个条目。

### 自定义导入范围

在项目根目录创建 `.freehandignore`，为新会话添加排除规则。每行一条，允许空行及以 `#` 开始的注释。例如下面的文件排除任意深度的 `private` 目录和 CSV 文件，以及根目录下指定的子目录。

```text
private/
*.csv
testdata/customer/
AGENTS.md
```

不含斜杠的规则匹配任意层级的名称，带斜杠的规则相对项目根目录匹配。末尾的斜杠会被移除。支持 `*`、`?` 和字符集，不支持 `**`、`!` 反选或绝对路径。规则文件必须是 64 KiB 以内的普通文件。规则不能取消内置排除项，已导入的副本不会随源目录变化。

## 会话与中断

| 操作 | 命令 |
| --- | --- |
| 列出会话 | `./go_freehand sessions` 或 `./go_freehand --list` |
| 继续最近的真实会话 | `./go_freehand -c` 或 `./go_freehand --continue` |
| 恢复指定会话 | `./go_freehand --resume ID` |
| 继续中断或达到轮数上限的任务 | `./go_freehand --resume ID --retry` |
| 查看消息与工具输出 | `./go_freehand sessions show ID` |
| 导出问答 | `./go_freehand sessions export ID -o session.html` 或 `-o session.json` |
| 导出含命令与输出的完整对话 | `./go_freehand sessions --with-tools export ID -o session.json` |
| 撤销或重做最近一次任务 | `./go_freehand sessions undo ID` 或 `sessions redo ID` |
| 压缩后续请求中的旧上下文 | `./go_freehand sessions compact ID` |
| 分叉会话 | `./go_freehand sessions fork ID` |
| 汇总单个会话的用量 | `./go_freehand stats --resume ID` |

交互中用 `/help` 查看 `/new`、`/list`、`/resume ID`、`/model ID`、`/show`、`/status`、`/compact`、`/undo`、`/redo`、`/fork`、`/skills`、`/retry`、`/export 路径` 和 `/exit`。按 **Ctrl+C** 会取消当前模型请求或命令，随后可在同一会话继续输入。原版 `-live '任务'` 用法仍然有效。

* `--retry` 从磁盘里已保存的工具结果继续。中断时正在执行的命令可能已经写入文件，程序会标记完成情况未知，让模型先检查。直接提交新问题会保留已有文件，跳过前面未完成的对话。
* `/compact` 在后续请求中保留已完成任务的用户提问与最终回答，省略中间工具消息。当前未完成的任务保持原样。`/undo` 与 `/redo` 同步恢复对话和工作区文件，保留逐次恢复点。日志、历史用量和大输出文件不会回滚。
* 旧版实验目录缺少原始用户任务，按只读记录列出，可查看或导出。最近会话选择会跳过旧版实验、离线演示和空会话。
* 本机 Web 只监听 `127.0.0.1`。启动时生成含临时访问凭据的链接，请勿转发。任务运行期间页面自动刷新，可停止、继续、切换模型、导出 HTML 或下载工作区 ZIP。浏览器关闭后服务仍在终端运行，按 Ctrl+C 结束服务。

默认 HTML 和 JSON 导出保留问题、最终回答与会话基本信息，去掉工具明细、原始工作区路径、项目指令和恢复数据。`--with-tools` 只恢复导出中的工具与中间消息。用户输入和回答仍可能包含敏感信息，请在分享前检查实际内容。

## 配置与脚本

程序自动读取用户配置目录下的 `go-freehand/config.json`，Linux 通常为 `~/.config/go-freehand/config.json`。也可通过 `--config` 显式指定 [config.example.json](../config.example.json)。命令行参数优先。恢复时沿用会话原有服务商、记忆策略和模型，可显式传 `--model` 换用同一服务商的其他模型。

```bash
./go_freehand --config config.example.json -p '写一个 Go 版本的单词计数器并自测。'
printf '%s\n' '只用一句话解释 goroutine。' | ./go_freehand -p -
./go_freehand --json -p '用 Bash 打印当前目录。' > events.jsonl
./go_freehand --stream=false -p '解释 Go 中 defer 的执行顺序。'
```

单次任务重定向标准输出时只写最终回答，活动记录写入标准错误。`--json` 输出逐行的 JSON 事件，包括会话 ID、流式片段、调用、结果、计量、错误与最终回答。脚本需要完整答案时读取 `type=final`，避免再拼一次 `delta`。

默认每次任务最多请求 32 轮，`--max-turns` 可改。每轮总超时 `--timeout 120` 秒，网络错误、408、429 和 5xx 在成功响应前按退避策略最多重试 `--retries 2` 次。已开始返回的流若中断，程序会停止并保留会话。每条 Bash 命令由模型指定 1 至 60 秒超时。

### 模型设置

运行 `./go_freehand web` 后，点击侧栏“模型设置”。选择 OpenAI 兼容接口或 Magpie，填写接口根地址、API Key 和模型 ID。保存连接后，可以通过“获取已保存连接的模型列表”从 `/models` 选择模型，服务不提供列表时可手动填写。回环地址的本地服务可不填 API Key。

Web 设置保存在用户配置目录下的 `go-freehand/connection.json`，密钥以明文保存，文件权限为 `0600`。页面不会再次显示密钥。留空保留现有密钥，勾选删除则移除。修改接口地址时需要重新输入密钥，程序不会自动把旧密钥发送给新地址。会话记录原接口地址，恢复时若地址不同需要切回原地址或新建会话。没有地址记录的旧直连会话需要使用原环境变量配置，或新建会话。

终端仍可使用环境变量及配置文件。`OPENAI_API_KEY` 和 `OPENAI_BASE_URL` 优先于 Web 保存的密钥和地址。模型优先级依次为命令行 `--model`、用户配置或 Web 保存的模型、`OPENAI_MODEL`。显式 `--config` 使用指定配置的供应商、模型和 `api_base`，已保存的密钥仅在地址一致时复用。Web 设置页会提示当前进程中生效的环境变量。未显式指定 `--config` 时，Web 保存的连接优先于自动读取配置文件里的供应商、模型和地址，其他参数仍来自配置文件。

```bash
# 密钥输入不回显，也不写入 shell 历史
read -rs -p 'API key> ' OPENAI_API_KEY && echo
export OPENAI_API_KEY
export OPENAI_MODEL='你的模型 ID'
./go_freehand --api-base https://api.openai.com/v1 -p '解释这段代码'
```

兼容接口只允许 HTTPS 或本机回环 HTTP，地址不能包含用户名、密码、查询参数或片段。Magpie 使用本机网关自己的凭据，显式传 `--provider magpie`。当前尚未实现 ChatGPT 账号登录或原生 Anthropic 等协议。

## 数据与执行边界

默认在当前目录 `.freehand/` 下存储会话，用 `--home 路径` 可更换存储位置。CLI 和 Web 共享文件，同一会话同一时间只允许一个执行者。

| 文件 | 用途 |
| --- | --- |
| `state.json` | 原始用户任务、已完成消息、当前进度、历史回退点及模型选择 |
| `transcript.json` | 当前任务的可编辑历史快照，`--memory append` 时只读 |
| `work/`、`base/` | 工作区文件、导入时的原始项目副本 |
| `outputs/` | 超过 8192 字节的工具输出，单次最多保存前 16 MiB |
| `metrics.jsonl` | 每轮成功请求的历史字节数、耗时、实际用量和费用估算 |
| `journal.jsonl` | 任务、命令、结果、回滚和错误事件，可能包含敏感内容 |
| `undo/`、`redo/`、`undo-history/`、`redo-history/` | 逐次任务的恢复点 |

缓存输入已包含在总输入内。`--input-price`、`--cached-price`、`--output-price` 按每百万 token 的美元价格计。所需价格或接口用量缺失时不估算金额，配置里的 `-1` 表示未知。

**命令自动执行。** 每次 Bash 都从 `/work` 启动，使用独立网络命名空间，不继承宿主机密钥或家目录。系统程序只读，`/tmp` 随命令结束清空，`/outputs` 只读。不能在线安装依赖，可预先在项目中准备依赖。缺少 `bwrap` 时禁止回退到宿主机执行。程序没有对 CPU、内存和整个磁盘实施硬配额，请只处理可信任务。模型服务会接收提示、用户输入、部分历史及工具回传的内容。
