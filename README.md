<div align="center">

<img src="build/appicon.png" width="96" height="96" alt="QingDB 图标" />

# QingDB 轻库

轻量级原生桌面数据库客户端，基于 Wails v2 + Go 零 CGO 驱动 + Vue 3 / TypeScript / CodeMirror 6 构建。

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Go Version](https://img.shields.io/badge/Go-1.26+-00ADD8.svg)](go.mod)
[![Wails](https://img.shields.io/badge/Wails-v2.17-DF0000.svg)](https://wails.io)
[![CI](https://github.com/lsqingfeng/qingdb/actions/workflows/ci.yml/badge.svg)](https://github.com/lsqingfeng/qingdb/actions/workflows/ci.yml)

**简体中文** | [English](README_EN.md)

</div>

---

## 为什么做 QingDB

日常联调国产数据库与常见开源库时，往往只想快点连上去查张表、跑段 SQL、改几条记录，不想等几十秒启动一个几百 MB 的重型客户端。QingDB 用系统原生 WebView 搭配纯 Go 驱动实现：打包后的 macOS 绿色包体约 **36 MB**，日常打开工作区内存占用控制在 **200 MB 左右**，冷启动即可使用。

## 界面预览

![QingDB 工作区与 AI 联动预览](docs/screenshots/workspace-ai.png)

## 核心特性

- **六大主流与国产数据源（零 CGO 纯 Go 驱动）**
  - **达梦 DM8**：基于 `gitee.com/chunanyong/dm` 纯 Go 连接，无需额外安装 C 客户端或配置环境变量
  - **MySQL / TiDB**：基于 `go-sql-driver/mysql`
  - **PostgreSQL**：基于 `jackc/pgx/v5`
  - **SQLite**：基于 `modernc.org/sqlite` 纯 Go 驱动
  - **Redis**：基于 `go-redis/v9`，支持多数据库切换（`db0~N`）、`SCAN` 分页检索、String / Hash / List / Set / ZSet 键值编辑与交互控制台
- **内置 SSH 隧道转发**：支持密码与私钥认证，直接穿墙访问内网数据库与 Redis 实例
- **Navicat `.ncx` 一键导入**：自动解析并迁移连接配置、数据库账号与加密密码、SSH 隧道及 Redis 连接
- **AI 对话与主工作区真联动**
  - 兼容 **DeepSeek**（`deepseek-flash` / `deepseek-v4-pro`）、**通义千问 Qwen3**（`qwen-plus` / `qwen3-coder-plus` / `qwen3-max`）、**本地 Ollama** 以及任意 OpenAI Compatible 接口，支持一键拉取 `/models`
  - 内置 7 个跨连接只读与工作区操作工具（`list_connections`、`list_schemas`、`list_tables`、`get_table_schema`、`run_readonly_sql`、`open_table_preview`、`open_query_in_workspace`）
  - 严格读写隔离：任何 `INSERT` / `UPDATE` / `DELETE` / DDL / 多语句执行均会被拦截并交由用户在主工作区二次确认，不自动改写数据
- **本地加密与零遥测**：连接密码、SSH 私钥口令与 AI API Key 均采用 **AES-256-GCM** 加密落盘（Unix 下配置文件权限 `0600`），不上传任何使用统计与遥测数据

## 开发与构建

### 环境要求

- Go `1.26+`
- Node.js `20+` 与 npm
- Wails CLI `v2.17.2`：
  ```bash
  go install github.com/wailsapp/wails/v2/cmd/wails@v2.17.2
  ```
- Linux 额外依赖（Ubuntu 22.04 示例）：
  ```bash
  sudo apt-get install -y libgtk-3-dev libwebkit2gtk-4.0-dev
  ```

### 常用命令

```bash
# 安装前端依赖
npm --prefix frontend ci

# 运行后端零 CGO 单元测试
CGO_ENABLED=0 go test -count=1 ./...

# 前端类型检查与构建
npm --prefix frontend run build

# 运行前端单元测试
node --test frontend/tests/*.test.mjs

# 本地热更新开发
wails dev

# 构建原生桌面安装包（输出至 build/bin/）
wails build -clean
```

## 开源协议

基于 [MIT License](LICENSE) 开源。
