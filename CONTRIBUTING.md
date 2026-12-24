# 贡献指南

欢迎通过 Issue 说明复现步骤或使用场景。涉及安全与隐私的问题请先看 [SECURITY.md](SECURITY.md)。

## 开发环境

Linux、Go 1.22+、Git、Make、Bash 和 Bubblewrap。离线演示使用 `seq`、`tee` 和 `awk`。竞态检测需要 C 编译器和启用 cgo 的工具链。

```sh
make check      # 格式、go vet、测试和竞态检测
make smoke      # 静态构建并运行两种离线实验
make bench      # 可选，会话列表基准测试
```

不需要 Magpie 或模型密钥。测试使用临时项目和本地模拟服务。没有 Bubblewrap 时部分测试会跳过，请运行 `make smoke` 核实沙箱确实可用。

## 提交前检查

1. 将修改限制在一个可验证的行为内。协议变更请在 `internal/model` 加本机 HTTP 测试，执行与恢复逻辑请在 `internal/harness` 加测试。
2. 运行 `gofmt -w *.go internal` 和上面的检查。修改用户可见行为时同步 README 和命令行帮助。
3. 用 `git diff --cached --check` 和 `git diff --cached` 复核内容。检查提交作者姓名和邮箱，必要时配置仓库级别的匿名署名。请勿提交真实会话、补丁样本、聊天截图、配置密钥或本机绝对路径。
4. PR 请说明改动目的、验证方法和可能的兼容性影响。不要将需要真实付费模型的测试接入 CI。
