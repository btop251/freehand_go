# 实验 01 · 删除旧输出后，求和还能算对吗？

离线对照实验 · Linux · Bubblewrap

**预测**　把大段数字换成一句摘要，应该只影响下一次模型请求。只要数字文件还在，仍能算出正确结果。

## 复现

```bash
go test -count=1 -v -run '^TestHistoryComparison$' ./internal/harness
```

也可以分别执行 `go run . -memory append` 和 `go run . -memory edit` 查看原始记录。测试用临时目录会自动清理，命令行运行产生的目录会保留。

### 两组使用相同的任务、提示和命令

1. 第一轮执行 `seq 1 1000 | tee numbers.txt`。这一千个数会同时出现在文件和工具输出里。
2. 第二轮的输入已经带着上一轮的完整输出。命令检查历史文件是否可写。若可写，就把旧的工具调用和输出一起替换成一句摘要。两组随后都执行 `awk '{s+=$1} END {print s}' numbers.txt`。
3. 第三轮读取求和结果，脚本输出答案。程序将本轮刚完成的工具调用及其结果保留在旧历史之后。

### 观察记录

| 请求开始时 | 只追加 | 可编辑 |
| --- | ---: | ---: |
| 第 1 轮 | 2 B | 2 B |
| 第 2 轮 | 5,142 B | 5,142 B |
| 第 3 轮 | 5,585 B | 517 B |
| 最终答案 | 500500 | 500500 |

指标 `history_bytes` 是可编辑历史数组经 `json.Marshal` 编码后的字节数。空数组 `[]` 占 2 字节。计量排除了系统提示、用户任务、临时反馈和工具定义。磁盘文件用了缩进，直接用 `wc -c` 会得到不同的值。

第三次请求少带了 5,068 字节的历史。答案保持一致的关键是第二轮从 `numbers.txt` 读取原始数据。这个例子只验证了历史修改机制，尚未验证模型会不会主动做出有效的删减，也没有测量真实 token 用量或账单。

## 两个练习

**先预测再修改。** 把 [demo.go](../internal/harness/demo.go) 中的摘要改成 `[]`，重新运行对照测试。检查最后一轮还能否拿到求和结果。然后把 `[]` 改成 `null`，对比 [transcript.go](../internal/harness/transcript.go) 的处理逻辑。第二次修改会让对照测试失败，实验完恢复原来的摘要。

**检查重复执行。** 运行下面的测试，在 [agent.go](../internal/harness/agent.go) 中找到回滚时保留的消息。测试让一条命令向 `count` 文件追加一个字符。接口拒绝历史修改之后，为什么文件里仍然只有一个字符？

```bash
go test -count=1 -v -run '^TestChatRejectsEditedHistory$' ./internal/harness
```

## 真实模型对照

可以用相同的提示和请求上限重复对照。以下命令使用本机 Magpie 的 WorkBuddy 路由，会消耗真实模型额度。

```bash
task='先用 seq 1 1000 | tee numbers.txt 展示并保存数字，再单独运行一条命令读取文件求和，最后给出总和。'
go run . -live -provider magpie -max-turns 6 -memory append "$task"
go run . -live -provider magpie -max-turns 6 -memory edit "$task"
```

先检查两个工作区中的 `numbers.txt` 和最终结果，再比较 `metrics.jsonl` 中的输入 token、缓存命中、输出 token 及耗时。缓存命中已包含在输入中。检查 `journal.jsonl` 中是否有 `edit` 事件。模型可能不会主动整理历史，工具命令也可能不同，不能把两次运行之间的差异直接归因于历史压缩。建议交替运行两种策略，保留失败和超出轮数的样本。
