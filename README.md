# cld (Go)

`cld` 用配置好的网关启动 Claude Code：从实例文件挑实例、取密钥、注入
`ANTHROPIC_*`，然后 exec 真正的 `claude`。这是原 TypeScript 版的 Go 重写：
同样的命令行、同样的行为，但**一个静态二进制、零运行时依赖、三平台通用**。

## 为什么重写

| | TypeScript 版 | Go 版 |
|---|---|---|
| 运行时依赖 | Bun 编译产物 + `yq` 子进程 | 无 |
| 配置解析 | 每次调用 `yq`（约 50 ms/次） | 进程内 TOML |
| Windows | bash 依赖，取密钥困难 | 原生 `secret.ps1` 调用 |
| 安装 | 手工构建 | `mise use -g github:lrobot/cld` |
| 实例格式 | v2 + 独立的 providers.toml | 直接读 v3（type + base_url） |

解析逻辑与 `pi-exts/pi-yaml-providers` 共用同一套语义：类型定义来自
`lrobot/ai-info` 的 `provider-types.toml`，端点由 `{base}` 与
`{anthropic_base}` 派生。

## 安装

```bash
mise use -g github:lrobot/cld@0.1.0
cld --version
```

或从源码：

```bash
mise run install-local     # 只编译本机并覆盖 ~/.local/bin/cld
```

## 使用

```text
cld                        官方模式（api.anthropic.com）
cld <instance> [args...]   通过 <instance> 启动 Claude Code
cld _instances             列出当前 profile 的实例
cld <instance> _modelselect 交互选择模型并保存
cld completion <shell>     bash / zsh / pwsh 补全
cld --version
```

实例之后的参数原样传给 `claude`：

```bash
cld gzlangze -p "解释这段代码"
cld gzlangze --resume
```

## 配置

### 实例文件

`~/.agent_instances.toml`（`version = 3`）：

```toml
[instances.gzlangze]
type = "tm"
base_url = "https://token.gzlangze.cn"
secret_key_name = "gzlangze"
pi_profile = ["default"]
wires = ["anthropic", "chat", "responses"]

[instances.gzlangze.models."cmcc-dsv41017-free"]
model_catalog = "deepseek/deepseek-v4.1-flash"
```

`cld` 只使用 `anthropic` wire，因此该 wire 必须启用。

`model_catalog` 只影响**能力与限额查询**，不改变发给网关的模型 ID。

### 类型文件

`provider-types.toml` 来自 `lrobot/ai-info`。查找顺序：

1. `AGENT_PROVIDER_TYPES`
2. `${XDG_CACHE_HOME:-~/.cache}/ai-info/provider-types.toml`
3. `AGENT_PROVIDER_TYPES` 未设且以上均缺失时直接报错

同步：

```bash
# 在 agent-tools 仓库中
mise run sync-ai-info
```

### 模型选择文件

`~/.local/bin/cld.<instance>.toml`，首次启动时自动生成：

```toml
[models]
  ANTHROPIC_MODEL = "cmcc-dsv41017-free"

[context]
  "cmcc-dsv41017-free" = 1048576
```

旧的 `cld.<instance>.yaml` 会在首次读取时自动迁移（原文件保留但不再读取）。

### 环境变量

| 变量 | 用途 |
|---|---|
| `PI_PROFILE` | 选择 profile（默认 `default`） |
| `AGENT_INSTANCES_CONFIG` | 覆盖实例文件路径 |
| `AGENT_PROVIDER_TYPES` | 覆盖类型文件路径 |
| `AGENT_SECRET_SCRIPT` | 覆盖密钥脚本 |
| `CLD_CLAUDE_BIN` | 覆盖 claude 二进制 |
| `AGENT_CATALOG_URL` | 覆盖 models.dev 地址 |

## 密钥

沿用同一套约定：调用 `secret.sh` / `secret.ps1` / `secret.cmd`，
参数 `get <name>`，从 stdout 读取。

查找顺序：`AGENT_SECRET_SCRIPT` → `~/.local/bin` → `~/.ssh` → `~`。
Windows 优先 `.ps1`，因为 Windows 上没有可靠的 bash（`System32\bash.exe` 是
WSL，看不到原生路径）。

## 上下文窗口

Claude 对无法识别的模型 ID 一律假设 200K。`cld` 用两种方式纠正：

| 窗口 | 处理 |
|---|---|
| ≥ 1M | 在模型 ID 后加 `[1m]`（客户端选择器，claude 发请求前会剥掉） |
| < 1M | 导出 `CLAUDE_CODE_MAX_CONTEXT_TOKENS` |
| claude 自带的 ID | 不干预 |

窗口来源优先级：实例 `context_window` 覆盖 → `/models` 实时值 → `model_catalog`
指向的 models.dev 条目 → `model_limits.toml` 默认值。

## 构建与测试

```bash
mise run check          # go vet + go test
mise run build 0.1.0    # 六平台产物到 dist/
mise run release 0.1.0  # 构建 + tag + 推送 + gh release create
```

资产命名 `cld-<os>-<arch>[.exe]`，正是 mise `github:` 后端自动打分的格式。

## 与 TypeScript 版的差异

| 项 | 说明 |
|---|---|
| 实例格式 | 只读 v3；v2 需要先转换 |
| `providers.toml` | 不再读取，端点由类型派生 |
| 配置文件格式 | 模型选择从 YAML 改为 TOML，首次自动迁移 |
| `yq` | 不再需要 |
| 行为 | `_instances` 输出正确的实例名（TS 版在 v3 下会输出字段名） |
