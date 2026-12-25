# agent-wrapper (Go)

跨平台、零运行时依赖的单一静态二进制工具集，共用 `~/.agent_instances.toml` 与 `ai-info/provider-types.toml`：

| 二进制 | 用途 | 启用开关 / wire |
|---|---|---|
| `cld` | Claude Code 启动器 | `cld_enable = true` + `anthropic` |
| `cdx` | Codex CLI 启动器 | `codex_enable = true` + `responses` |
| `agp` | Antigravity 多账号切换 / 并发隔离 / `usage` / `statusline` | 独立账号 Vault |
| `agusage` | 统一查询实例与 `agp` 额度、余额与重置时间（表 / `--json` / `--yaml`） | `usage_enable = true` |
| `agent_server` | 无 Key 本地 LLM 网关与实例测速 Web UI（内嵌 Vite + React + TS） | 加载全部未全局禁用实例 |

> 所有工具共享 `global_disable = true`：实例一旦设置该字段，`cld`、`cdx`、`agusage`、`agent_server`（以及 `pi-toml-providers`）都会直接跳过校验与加载；`cld <name>` / `cdx <name>` 会显式拒绝执行而不会误回退到官方模式。

## 安装

```bash
mise use -g github:lrobot/agent-wrapper@0.3.0
cld --version
cdx --version
agp --version
agusage --version
agent_server --version
```

或从源码：

```bash
mise run install-local     # 构建 Web UI 并编译安装全部 5 个二进制到 ~/.local/bin
```

> 提示：若在多机 `mise` 配置中刚发布新版本就被 `minimum_release_age` 拦截，可用 `MISE_MINIMUM_RELEASE_AGE=0 mise install agent-wrapper@0.3.0` 安装或显式锁定版本号。

## 使用

```text
cld                        官方模式（api.anthropic.com）
cld <instance> [args...]   通过 <instance> 启动 Claude Code
cld --list                 列出 cld 可用的实例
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
version = 3

[defaults]
cld_skip_permissions = true

[instances.gzlangze]
type = "tm"
base_url = "https://token.gzlangze.cn"
secret_key_name = "gzlangze"
cld_enable = true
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

### 全局 [defaults]

实例文件顶层的 `[defaults]` 表承载跨实例的开关，目前只有两个权限相关键：

| 键 | 默认 | 作用 |
|---|---|---|
| `cld_skip_permissions` | false | cld 追加 `--dangerously-skip-permissions` |
| `cdx_bypass_approvals` | false | cdx 追加 `--dangerously-bypass-approvals-and-sandbox` |

### 实例可见性

`cld` **不看 `PI_PROFILE`**，也不做 profile 过滤。实例是否可以被 cld 启动，只看
该实例自己的字段：

```toml
[instances.gzlangze]
cld_enable = true    # 只有显式写 true 才对 cld 可见
```

**缺失即禁用。** 实例文件是和 Pi 共用的，cld 不继承任何默认值，避免共享配置时
把不该暴露的网关带进 launcher。

`cld --list` 只把启用的实例名打到 stdout（一行一个，可直接用于管道和补全），
其余原因（未设 `cld_enable`、缺 anthropic wire）打到 stderr：

```text
$ cld --list
gzlangze
wodelou
cld: skipping instance gemini: instances.gemini: cld requires the anthropic wire to be enabled
```

单条实例不可用不会连累整个文件。指定的名字已在配置中但未启用时，`cld` 会明确
报错而不是退回官方模式 —— 否则 `claude` 会忽略多余的位置参数，静默连上
`api.anthropic.com`。

### 环境变量

| 变量 | 用途 |
|---|---|
| `AGENT_INSTANCES_CONFIG` | 覆盖实例文件路径 |
| `AGENT_PROVIDER_TYPES` | 覆盖类型文件路径 |
| `AGENT_SECRET_SCRIPT` | 覆盖密钥脚本 |
| `CLD_CLAUDE_BIN` | 覆盖 claude 二进制（显式设置时不做镜像） |
| `CLD_NO_MIRROR` | 设为任意非空值则跳过 `cldbin` 镜像 |
| `CDX_CODEX_BIN` | 覆盖 codex 二进制（显式设置时不做镜像） |
| `CDX_NO_MIRROR` | 设为任意非空值则跳过 `cdxbin` 镜像 |
| `CDX_PROFILE_DIR` | 覆盖生成的 codex profile 目录 |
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

## cldbin 镜像
claude 的进程名会命中按名字匹配的代理规则。例如 Proxifier 里常见的这条会把
`claude` / `claude*` 全部推给 SOCKS5：

```xml
<Rule enabled="true">
    <Name>claude</Name>
    <Applications>claude;claude*</Applications>
    <Action type="Proxy">100</Action>
</Rule>
```

网关连接被这样接管通常不是想要的，所以 `cld` 在启动前把真实二进制镜像成
**同目录下的 `cldbin`**，再 exec 这个副本 —— 进程名变了，规则不再命中。

镜像优先用**硬链接**（同一 inode，不占额外磁盘），文件系统不支持时（跨设备、
FAT/exFAT）回退为全量复制。判定是否需要重建看 `os.SameFile`，因此 mise 升级
claude 后启动会重建一次。

目标路径：`claude` 所在目录的 `cldbin` → 回退 `~/.local/bin/cldbin`。
注意 mise 的安装目录在 `PATH` 里通常排在 `~/.local/bin` 之前，所以副本必须叫
`cldbin` 而不是 `cld`，否则会遮蔽 launcher 自己。

跳过镜像的两种方式：`CLD_NO_MIRROR=1`，或显式设置 `CLD_CLAUDE_BIN`。

两处目标都不可写时，Unix 上直接报错退出（宁可失败，也不让网关流量静默走代理），
Windows 上只警告并运行原始 `claude`。

## cdx（Codex CLI）

`cdx` 把同一个实例文件接到 Codex 上。可用的命令形状与 `cld` 一一对应：

```text
cdx                        官方模式（不注入实例，透传 codex）
cdx <instance> [args...]   通过 <instance> 启动 Codex
cdx --list                 列出 cdx 可用的实例
cdx <instance> _modelselect 从网关实时模型列表中多选 Codex /model 候选项
cdx completion <shell>     bash / zsh / pwsh 补全
cdx --version
```

### 只支持 responses wire

Codex 的 `wire_api` **只接受 `responses`**（实测 `chat` 与 `chat_completions` 都被
拒绝）。因此实例必须启用 responses，否则无法用于 cdx：

```toml
[instances.gzlangze]
type = "tm"
base_url = "https://token.gzlangze.cn"
secret_key_name = "gzlangze"
codex_enable = true                 # 对 cdx 可见
wires = [ "anthropic", "responses" ] # responses 必须在内
```

`codex_enable` 闸门先于所有校验执行：没写的实例完全静默，即使它的 `type` 根本
不支持 responses。写了的实例若缺 responses wire，会在 stderr 明确报错，因为它属于
真实配置问题。

### 配置怎么交给 codex

codex 原生支持 `-p <profile>`，把 `$CODEX_HOME/<profile>.config.toml` 叠加在基础
配置之上。cdx 为每个实例生成这样一份 overlay：

```toml
# ~/.codex/cdx-gzlangze.config.toml
# generated by cdx for instance "gzlangze" -- edits will be overwritten
model = "CMCC/deepseek-v4.1-flash-1017"
model_provider = "gzlangze"
model_catalog_json = "/absolute/path/to/.codex/cdx-gzlangze.catalog.json"

[model_providers.gzlangze]
name = "gzlangze"
wire_api = "responses"
base_url = "https://token.gzlangze.cn/api/v3"
env_key = "CDX_GZLANGZE_KEY"
requires_openai_auth = false
```

- 文件名固定带 `cdx-` 前缀，不碰你的 `~/.codex/config.toml`。
- 内容不变时不重写，避免每次启动都刷新 mtime。
- 密钥**不落盘**：`env_key` 只声明变量名，cdx 启动时把真实值放进
  `CDX_<INSTANCE>_KEY` 环境变量。

### 模型选择

在终端运行 `cdx <instance> _modelselect`，实时查询该实例网关的 `/models`。有 fzf 时用 Tab 标记、Enter 确认；没有 fzf 时输入编号，如 `3,1`。选择会替换该实例的候选列表，第一项是启动默认模型。取消或查询失败不会覆盖旧选择，也不会改用静态列表。

选择保存在 `~/.local/bin/cdx.<instance>.toml`，例如：

```toml
catalog = ["model-b", "model-a"]

[context]
"model-b" = 128000
```

运行 `cdx <instance>` 后，输入 `/model` 即可在选中的模型之间切换。普通启动复用保存的列表，不重新查询网关；首次无配置时才进入多选。旧 `[models] model = "..."` 自动作为单项列表使用。生成的目录与 profile 放在同一目录，不修改全局 Codex 配置或 cc-switch 的模型目录。

### 权限参数由 [defaults] 控制

两个 launcher 都**不再硬编码**危险参数，改由实例文件的顶层 `[defaults]` 表决定：

```toml
version = 3

[defaults]
cld_skip_permissions = true    # cld 追加 --dangerously-skip-permissions
cdx_bypass_approvals = false   # cdx 追加 --dangerously-bypass-approvals-and-sandbox
```

两个键**都默认关闭**，且互相独立。之所以不合并成一个键：cdx 的
`--dangerously-bypass-approvals-and-sandbox` **会连沙箱一起跳过**，危害明显大于
cld 的 `--dangerously-skip-permissions`，不应该因为开了一个就顺带开另一个。

键缺失等同 false，`cld_skip_permissions = false` 与不写效果相同。

### cdxbin 镜像

和 `cldbin` 同理：Proxifier 也有一条 `<Applications>codex;codex*</Applications>`
规则，所以 cdx 启动前把 codex 镜像成 `cdxbin` 再 exec。硬链接优先，规则不再命中。
`CDX_NO_MIRROR` 与 `CDX_CODEX_BIN` 都可跳过镜像。

## 构建与测试

```bash
mise run check          # go vet + go test
mise run build 0.1.0    # 六平台产物到 dist/
mise run release 0.1.0  # 构建 + tag + 推送 + gh release create
mise run install-local  # 编译本机 + 安装 + 重新生成补全
```

### 补全脚本

补全文件里嵌的是 `<launcher> --list`，属于生成物。升级后如果只换了二进制、
没重生成这些文件，补全仍会调用已删除的旧子命令而静默失效。所以
`install-local` 会顺带跑：

```bash
./scripts/install-completion.sh
```

默认写入 `~/.local/share/bash-completion/completions/cld` 和
`/usr/local/share/zsh/site-functions/_cld`；`/usr/local` 不可写时 zsh 改落到
`~/.zsh/completions/_cld`。可用 `CLD_BIN`、`BASH_COMPLETION_DIR`、
`ZSH_COMPLETION_DIR` 覆盖。

资产命名 `<launcher>-<os>-<arch>[.exe]`（`cld-*` 与 `cdx-*` 各一套），正是 mise
`github:` 后端自动打分的格式。

## 与 TypeScript 版的差异

| 项 | 说明 |
|---|---|
| 实例格式 | 只读 v3；v2 需要先转换 |
| `providers.toml` | 不再读取，端点由类型派生 |
| 配置文件格式 | 模型选择从 YAML 改为 TOML，首次自动迁移 |
| `yq` | 不再需要 |
| `cldbin` 镜像 | 已对齐；但重建判定从比较 mtime（mise 安装的二进制 mtime 恒为 0，实际从不刷新）改为 `os.SameFile` |
| 镜像机制 | TS 版固定全量复制；Go 版优先硬链接 |
| 实例解析 | 单条实例不可用时跳过并在 stderr 说明，不再整体失败（TS 版本来就不校验 wire） |
| 可见性 | TS 版用 `PI_PROFILE` 过滤；Go 版改为实例自声明的 `cld_enable = true`（cdx 用 `codex_enable`） |
| 列表命令 | `_instances` 改为 `--list` |
| 行为 | `--list` 输出正确的实例名（TS 版在 v3 下会输出字段名） |
| cdx | TS 版没有对应物；`responses` wire 与 codex profile 机制是新增能力 |

## 目录结构

```text
cmd/cld/             Claude launcher：路由、ANTHROPIC_* 注入、context window 编码
cmd/cdx/             Codex launcher：路由、codex profile 生成
internal/instances/  实例文件与 provider types 解析（launcher 中立）
internal/secret/     密钥读取（secret.sh / secret.ps1）
internal/mirror/     进程名镜像（cldbin / cdxbin 共用）
internal/catalog/    models.dev 能力查询
internal/limits/     /models 探测与限额解析
internal/picker/     交互式模型选择器
internal/modelconfig/ 每实例的模型选择持久化
internal/paths/      用户 bin 目录、PATH 查找、平台后缀
internal/execx/      进程替换
```

`internal/instances` 不认识任一 launcher：可见性由调用方以谓词传入，闸门在该包
里先于任何校验执行。
