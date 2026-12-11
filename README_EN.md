<div align="center">

<img src="build/appicon.png" width="96" height="96" alt="QingDB icon" />

# QingDB

A lightweight native desktop database client built with Wails v2, zero-CGO Go drivers, Vue 3, TypeScript, and CodeMirror 6.

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Go Version](https://img.shields.io/badge/Go-1.26+-00ADD8.svg)](go.mod)
[![Wails](https://img.shields.io/badge/Wails-v2.17-DF0000.svg)](https://wails.io)
[![CI](https://github.com/lsqingfeng/qingdb/actions/workflows/ci.yml/badge.svg)](https://github.com/lsqingfeng/qingdb/actions/workflows/ci.yml)

[简体中文](README.md) | **English**

</div>

---

## Overview

QingDB is designed for developers who want a fast, native workspace to inspect schemas, edit table rows, browse Redis keys, and run SQL without waiting on heavy JVM or Electron-based tools. Powered by the OS native WebView and pure-Go drivers, the macOS application bundle stays around **36 MB** with a typical runtime memory footprint of **~200 MB**.

## Screenshot

![QingDB Workspace & AI Preview](docs/screenshots/workspace-ai.png)

## Key Features

- **Multi-Engine Pure-Go Drivers (Zero CGO)**
  - **Dameng DM8** (`gitee.com/chunanyong/dm`) — works out of the box without installing vendor C libraries
  - **MySQL / TiDB** (`go-sql-driver/mysql`)
  - **PostgreSQL** (`jackc/pgx/v5`)
  - **SQLite** (`modernc.org/sqlite`)
  - **Redis** (`go-redis/v9`) — database switching (`db0~N`), `SCAN` pagination, String / Hash / List / Set / ZSet inspection & editing, and interactive command console
- **Built-in SSH Tunneling**: Connect to private-network databases and Redis servers using password or private key authentication
- **Navicat `.ncx` Import**: Parse and migrate saved database connections, encrypted passwords, SSH tunnels, and Redis profiles
- **AI Assistant Linked with the Main Workspace**
  - Works with **DeepSeek** (`deepseek-flash` / `deepseek-v4-pro`), **Qwen3** (`qwen-plus` / `qwen3-coder-plus` / `qwen3-max`), local **Ollama**, and any OpenAI-compatible API with `/models` discovery
  - Includes 7 read-only & workspace tools (`list_connections`, `list_schemas`, `list_tables`, `get_table_schema`, `run_readonly_sql`, `open_table_preview`, `open_query_in_workspace`)
  - Read-only enforcement: write statements, DDL, and multi-statement queries are held for explicit user confirmation in the workspace editor instead of executing automatically
- **Local Encryption & Zero Telemetry**: Connection secrets, SSH passphrases, and AI API keys are encrypted locally using **AES-256-GCM** (`0600` file permissions on Unix). No telemetry or usage tracking is collected.

## Development & Build

### Prerequisites

- Go `1.26+`
- Node.js `20+` & npm
- Wails CLI `v2.17.2`:
  ```bash
  go install github.com/wailsapp/wails/v2/cmd/wails@v2.17.2
  ```
- Linux system libraries (Ubuntu 22.04):
  ```bash
  sudo apt-get install -y libgtk-3-dev libwebkit2gtk-4.0-dev
  ```

### Commands

```bash
# Install frontend dependencies
npm --prefix frontend ci

# Run Go unit tests (zero CGO)
CGO_ENABLED=0 go test -count=1 ./...

# Typecheck and build the frontend
npm --prefix frontend run build

# Run frontend unit tests
node --test frontend/tests/*.test.mjs

# Start live-reload development mode
wails dev

# Build native executable/bundle into build/bin/
wails build -clean
```

## License

Released under the [MIT License](LICENSE).
