# codex-notify

中文说明见 [README.zh-CN.md](README.zh-CN.md)。

`codex-notify` is a local wrapper for Codex CLI sessions that sends stable Codex updates by email and resumes the session with your email replies.

It is built for the workflow described below:

- you run Codex from your laptop
- Codex produces an important update or pauses for a decision, confirmation, or free-text reply
- you are away from the keyboard
- you receive a Gmail email on your phone
- you reply from the phone mail client
- the reply becomes the next prompt in the same Codex session

This repo currently implements the first working version of that loop.

## What it does

- runs `codex exec --json` for Codex commands and captures only the final agent message
- resumes the same Codex session with `codex exec resume` when a reply email arrives
- stores session state in local SQLite
- sends notification emails through Gmail SMTP
- polls Gmail IMAP for replies from authorized senders
- routes replies back to the right session using thread headers and session IDs
- supports multiple concurrent sessions by running multiple `codex-notify run` processes
- keeps the older PTY-based wrapper only as a fallback for non-Codex commands

## Current scope

Implemented:

- local CLI wrapping
- Gmail SMTP + IMAP
- one long-lived process per session
- local session listing and log inspection
- basic reply cleaning and thread matching

Not implemented yet:

- a separate background daemon that manages all sessions centrally
- support for Codex Web or non-CLI sources
- attachment handling
- HTML command parsing
- reminder / escalation emails

## Requirements

- Go 1.24+
- a Gmail account with IMAP enabled
- a Gmail app password
- Codex CLI installed locally

## Configuration

Copy the example config:

```bash
mkdir -p ~/.config/codex-notify
cp config.example.toml ~/.config/codex-notify/config.toml
```

Set your Gmail app password:

```bash
export CODEX_NOTIFY_GMAIL_APP_PASSWORD='your-app-password'
```

Example config:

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

Address roles:

- `mail.username` and `mail.from_address` should usually be the Gmail account that `codex-notify` logs into and polls over IMAP
- `mail.to_address` should be a different mailbox that you read on your phone
- `mail.authorized_senders` should include the address you will reply from on the phone
- `mail.from_address` and `mail.to_address` must be different

## Build

```bash
go build ./cmd/codex-notify
```

## Usage

Connectivity check:

```bash
./codex-notify doctor
```

Run a Codex session through the wrapper:

```bash
./codex-notify run -- codex "Review this repo and propose a plan"
```

Run a titled session:

```bash
./codex-notify run --title "API review" -- codex -C /path/to/repo "Review the API surface and suggest changes"
```

List recent sessions:

```bash
./codex-notify sessions
```

Show recent output for one session:

```bash
./codex-notify logs --session sess-123abc
```

## Recommended way to use it with Codex

For Codex commands, `codex-notify` now runs Codex in non-interactive mode automatically. You do not need `--no-alt-screen`.

Example:

```bash
./codex-notify run -- codex -C /path/to/repo "Inspect the README and tell me what should change"
```

The first prompt must be passed as an argument or piped on stdin. After that, every email reply becomes the next turn in the same Codex thread.

Do not use `--ephemeral`; resume depends on Codex persisting its own session state.

If you want multiple active sessions, run multiple wrapper processes. Each process keeps its own session ID and email thread.

## How reply routing works

Each notification email includes:

- a stable session ID
- a per-session reply token
- the latest stable final output

Incoming replies are accepted only when:

- the sender is in `authorized_senders`
- the reply matches the notification thread or the session ID
- the session is still running

Only the new text you wrote is used. Quoted history is stripped, and the reply is sent with `codex exec resume`.

## State files

By default the tool stores state under your config directory:

- config: `~/.config/codex-notify/config.toml`
- sqlite db: `~/.config/codex-notify/state.db`

If you set `state_dir`, the SQLite database is stored there as `state.db`.

## Notes and limitations

- Codex commands now avoid TUI parsing by using non-interactive `exec` / `resume`
- non-Codex commands still use the older PTY-based detection path
- Gmail polling is periodic, so end-to-end latency is typically the polling interval plus delivery time
- `doctor` sends a real test email to `mail.to_address`
- this version is optimized for plain-text email replies

## Development

Run tests:

```bash
go test ./...
```
