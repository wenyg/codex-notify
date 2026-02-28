# codex-notify

English version: [README.md](README.md)

`codex-notify` 是一个本地运行的 Codex CLI 包装器，用来把 Codex 的稳定输出通过邮件发到手机，并把你对邮件的回复继续接回同一个 Codex 会话。

它适合这样的使用方式：

- 你在电脑上启动 Codex
- Codex 完成一轮输出，或者需要你继续给下一轮指令
- 你暂时不在电脑前
- 手机收到 Gmail 通知邮件
- 你直接回复这封邮件
- 回复内容会作为同一个 Codex 会话的下一轮 prompt

当前版本已经实现了这条基本链路。

## 功能

- 对 `codex` 命令自动使用 `codex exec --json`
- 只提取最终的 agent message，不再解析 TUI 思考过程
- 收到邮件回复后用 `codex exec resume` 继续同一个 Codex thread
- 使用本地 SQLite 保存会话、输出、通知和回信状态
- 通过 Gmail SMTP 发邮件
- 通过 Gmail IMAP 轮询回信
- 根据邮件线程头和 `session_id` 路由回信
- 支持多个并发会话，每个会话一个 `codex-notify run` 进程
- 对非 `codex` 命令保留旧的 PTY fallback 路径

## 当前范围

已实现：

- 本地 CLI 包装
- Gmail SMTP + IMAP
- 单会话单进程运行
- 会话列表和日志查看
- 基础的邮件正文清洗和线程匹配

暂未实现：

- 集中的后台 daemon
- Codex Web 或其他非 CLI 来源
- 附件处理
- HTML 指令解析
- 提醒和升级通知

## 依赖要求

- Go 1.24+
- 已开启 IMAP 的 Gmail 账号
- Gmail App Password
- 本地已安装 Codex CLI

## 配置

先准备配置文件：

```bash
mkdir -p ~/.config/codex-notify
cp config.example.toml ~/.config/codex-notify/config.toml
```

设置 Gmail App Password：

```bash
export CODEX_NOTIFY_GMAIL_APP_PASSWORD='your-app-password'
```

示例配置：

```toml
state_dir = "~/.codex-notify"

[mail]
enabled = true
from_name = "Codex Notify"
from_address = "sender-account@gmail.com"
to_address = "phone-inbox@example.com"
username = "sender-account@gmail.com"
password_env = "CODEX_NOTIFY_GMAIL_APP_PASSWORD"
smtp_host = "smtp.gmail.com"
smtp_port = 587
imap_host = "imap.gmail.com"
imap_port = 993
inbox = "INBOX"
authorized_senders = ["phone-inbox@example.com"]
poll_interval = "20s"

[session]
idle_threshold = "4s"
excerpt_lines = 12
title_prefix = "Codex"
```

邮箱字段说明：

- `mail.username` 和 `mail.from_address` 一般填 `codex-notify` 实际登录并轮询 IMAP 的 Gmail 账号
- `mail.to_address` 填你手机上收通知的另一个邮箱
- `mail.authorized_senders` 里要包含你手机回复时使用的邮箱地址
- `mail.from_address` 和 `mail.to_address` 必须不同

## 构建

```bash
go build ./cmd/codex-notify
```

## 用法

连通性检查：

```bash
./codex-notify doctor
```

启动一个 Codex 会话：

```bash
./codex-notify run -- codex "Review this repo and propose a plan"
```

带标题启动：

```bash
./codex-notify run --title "API review" -- codex -C /path/to/repo "Review the API surface and suggest changes"
```

查看最近会话：

```bash
./codex-notify sessions
```

查看某个会话的最近输出：

```bash
./codex-notify logs --session sess-123abc
```

## 推荐使用方式

对于 `codex` 命令，`codex-notify` 现在会自动走 non-interactive 模式，不需要 `--no-alt-screen`。

例如：

```bash
./codex-notify run -- codex -C /path/to/repo "Inspect the README and tell me what should change"
```

首轮 prompt 必须作为命令参数传入，或者通过管道 stdin 提供。之后每一封邮件回复都会变成同一个 Codex thread 的下一轮输入。

不要使用 `--ephemeral`，因为 `resume` 依赖 Codex 自己持久化会话状态。

如果你要同时跑多个会话，就启动多个 `codex-notify run` 进程。每个进程维护自己的 `session_id` 和邮件线程。

## 回信路由

每封通知邮件里都会带上：

- 稳定的 `session_id`
- 每个会话独有的 `reply token`
- 最近一轮的最终输出

只有满足下面条件的回信才会被接受：

- 发件人在 `authorized_senders` 中
- 邮件线程或正文中的 `session_id` 能匹配当前会话
- 当前会话仍然在运行

系统只会使用你新写的正文；引用历史会被剥离。然后用 `codex exec resume` 把回复送进下一轮。

## 状态文件

默认情况下，工具会把状态放在配置目录下：

- 配置文件：`~/.config/codex-notify/config.toml`
- SQLite 数据库：`~/.config/codex-notify/state.db`

如果设置了 `state_dir`，数据库会存成 `state_dir/state.db`。

## 注意事项

- 对 `codex` 命令，当前实现已经不再依赖 TUI 解析，而是直接使用 `exec / resume`
- 对非 `codex` 命令，仍然保留旧的 PTY 检测路径
- Gmail 轮询是周期性的，所以端到端延迟通常等于轮询周期加邮件投递时间
- `doctor` 会真实发一封测试邮件到 `mail.to_address`
- 当前版本只针对纯文本邮件回复做了优化

## 开发

运行测试：

```bash
go test ./...
```
