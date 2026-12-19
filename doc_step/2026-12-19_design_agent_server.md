# Design: `agent_server` — 本地 LLM 网关与实例测速 Web UI

Date: 2026-12-19
Project: `agent-wrapper` (`cmd/agent_server`, `internal/instances`)

## 1. 目标与边界

在 `agent-wrapper` 中新增第 5 个二进制 **`agent_server`**（随 `agent-wrapper` 一起跨平台编译、打包与发布），提供两个核心能力：

1. **统一无 Key 本地 LLM 网关（反向代理）**：读取 `~/.agent_instances.toml` 与 `provider-types.toml`（复用现有 `internal/instances` + `internal/secret`），对本地 JS/TS 工具和 SDK 隐藏真实 API Key，透明转发 `chat`、`responses`、`anthropic` 三种协议及 `/models` 查询，完整支持 SSE 流式透传与 CORS。
2. **实例测速与响应调试 Web UI**：使用 **Vite + TypeScript + React** 构建并经 `go:embed` 内嵌进单个静态二进制。支持列出所有实例、按 wire/type 筛选、单次/批量测速、流式响应预览、TTFB/TTFT/总耗时/吞吐量统计，测速历史保存在前端内存并支持导出 JSON。

### 明确不在本次范围内

- 不接入 `internal/usage` 的余额 / 5h / 7d 配额展示。
- 不做后端测速记录持久化（仅前端内存 + 导出 JSON）。
- 不做协议互相转换（如 OpenAI ↔ Anthropic 转译），保持透明直传。

---

## 2. 现有底座调整：`internal/instances`

当前 [`internal/instances/instances.go`](../internal/instances/instances.go) 存在三处需要补齐的能力：

1. **支持 `chat` wire 与纯 `chat` 实例**（如 `google_openai`）：
   - 在 `Instance` 结构体新增：
     - `ChatWire string`
     - `WireAuth map[Wire]string`（逐 wire 解析：`override.<wire>.auth` → 实例 `auth` → `provider_types.<type>.auth.<wire>` → 默认 `x-api-key` for `anthropic` / `bearer` for `chat`/`responses`）
     - `DiscoveryProxy string`（解析 `RawInstance.DiscoveryProxy`）
   - 新增 `LoadAllInstances(types *ProviderTypes) (*InstanceSet, error)`：允许加载仅支持 `chat` 的实例（不破坏 `cmd/cld/main_test.go` 对 `cld` 拒绝 `chatonly` 的现有测试契约）。
2. **`LoadInstances` 行为保持不变**：`cld` / `cdx` / `agusage` 零回归。

---

## 3. CLI 参数与运行安全

```text
agent_server [options]

  --host <addr>         监听地址（默认 127.0.0.1）
  --port <port>         监听端口（默认 8787）
  --token <secret>      可选访问令牌；绑定非 loopback 地址时强烈建议设置
                        （支持 env: AGENT_SERVER_TOKEN）
  --proxy <url>         全局默认代理（如 http://127.0.0.1:7890 或 socks5://...）
  --cors-origin <orig>  CORS Allow-Origin（默认 "*"，可限制为具体 origin）
  --no-reload           禁用 /api/reload 热重载
  --version             输出版本号
  --help                输出帮助
```

### 安全边界

- **API Key 绝不离开后端**：
  - `/api/instances` 仅返回 `name`、`type`、`wires`、`primary_wire`、`auth_modes`（`bearer`/`x-api-key`）、`models`（静态规则）、`has_secret`（布尔值）与 `secret_error`（不含任何 secret 值），**不返回 Key 或完整密钥原文**。
  - `/proxy/**` 在转发前**强制剥离**客户端发来的 `Authorization`、`x-api-key`、`Cookie`、`Proxy-Authorization` 等认证头，仅在后端注入上游真实 Key。
  - 若上游错误响应中回显了真实 API Key（少数异常网关会这样做），在响应错误文本里做简单脱敏替换（`***`）。
- **访问令牌（可选 `--token`）**：
  - 若配置了 `--token`，除 `GET /` 静态页面与 `OPTIONS` 预检外，所有 `/api/*` 与 `/proxy/*` 请求必须携带 `X-Agent-Server-Token: <token>` 或 `Authorization: Bearer <token>`（使用 `crypto/subtle.ConstantTimeCompare`）。
  - 注意：网关模式下客户端若带 `--token` 登录本地 `agent_server`，该 header 会被网关校验并在转发上游前剥离，绝不会泄漏给上游。
- **绑定非 loopback 地址无 `--token` 时**：启动日志打印醒目安全警告。

---

## 4. HTTP API 与透明网关路由

### 4.1 管理与元数据 API

| 方法与路径 | 说明 |
|---|---|
| `GET /api/health` | 健康检查（返回 `status`、`version`、`instance_count`、`auth_required`、`has_global_proxy`） |
| `GET /api/instances` | 列出 `~/.agent_instances.toml` 中全部实例（含 `enabled` 与 `broken` 原因，脱敏） |
| `POST /api/reload` | 重新读取 `provider-types.toml` 与 `~/.agent_instances.toml`，清空内存 secret 缓存 |
| `GET /api/instances/{name}/models` | 后端代拉该实例的 `/models` 列表（注入 Key + 代理策略，支持 `?proxy=auto\|direct\|global`） |

### 4.2 统一无 Key 网关路由：`/proxy/{instance}/{wire}/{subpath...}`

设计目标：既给 Web UI 测速用，也能让本地其他 JS/TS 工具直接把 OpenAI / Anthropic SDK 的 `baseURL` 指向 `http://127.0.0.1:8787/proxy/{instance}/{wire}`。

| `{wire}` | 允许的上游基础 URL | 路径拼接规则（避免 `/v1/v1` 重复） | 注入认证头 |
|---|---|---|---|
| `chat` | `inst.ChatWire` | 若 `subpath` 为空默认 `chat/completions`；若上游 base 以 `/v1` 结尾且 `subpath` 以 `v1/` 开头，自动去重前导 `v1/` | `Authorization: Bearer <key>` |
| `responses` | `inst.ResponsesWire` | 若 `subpath` 为空默认 `responses`；同上自动去重 `v1/` | `Authorization: Bearer <key>` |
| `anthropic` | `inst.AnthropicWire` | 若 `subpath` 为空默认 `v1/messages`；若上游 base 以 `/v1` 结尾且 `subpath` 以 `v1/` 开头，自动去重 `v1/` | `x-api-key: <key>` 或 `Authorization: Bearer <key>`（按 `inst.WireAuth[anthropic]`），默认补齐 `anthropic-version: 2023-06-01`（若客户端未传） |

**任意 wire 也支持 `GET /proxy/{instance}/{wire}/models`（转到 `inst.ModelsURL` 或 `{wire_base}/models`）**，方便 SDK 列出模型。

### 4.3 流式透传与响应头

- 使用 `net/http` `Transport`（复用连接池，支持 `http://`、`https://`、`socks5://` 代理，`DisableCompression: false`）。
- 仅透传安全请求头：`Content-Type`、`Accept`、`anthropic-version`、`anthropic-beta`、`OpenAI-Beta`、`User-Agent` 等（跳过 hop-by-hop 头及认证头）。
- 对响应使用 `io.Copy` + 周期性/逐块 `http.Flusher.Flush()`（对 `text/event-stream` 每一块立即 Flush），**绝不在后端整包缓冲 SSE 流**，保证前端测得真实 TTFT。
- 追加响应头：`X-Agent-Server-Upstream-TTFB-Ms`（上游响应头到达耗时，便于 JS 精确区分后端建连与网络耗时）、`X-Agent-Server-Proxy-Mode`（`direct` / `global` / `instance`）。
- 处理 `OPTIONS` CORS 预检（允许 `Content-Type`、`Authorization`、`x-api-key`、`anthropic-version`、`anthropic-beta`、`X-Agent-Server-Token`、`X-Agent-Proxy-Mode`）。

### 4.4 代理策略（按请求可控，不开放任意 URL SSRF）

优先级（受 `X-Agent-Proxy-Mode` 或查询参数 `?proxy=` 控制）：

- `direct`：强制直连。
- `global`：使用启动参数 `--proxy`（若未设置则回退直连）。
- `auto`（默认）：对于 `models` 发现，优先 `inst.DiscoveryProxy` → `--proxy` → 直连；对于模型转发，优先 `--proxy` → `inst.UsageProxy` → `inst.DiscoveryProxy` → 直连。
- 前端 UI 提供「代理策略：自动 / 直连 / 全局代理」下拉开关。

> 不接受前端传入任意 proxy URL 字符串，避免非 loopback 部署时变成开放代理。

---

## 5. 目录结构与构建集成

```text
agent-wrapper/
├── internal/
│   ├── instances/
│   │   ├── instances.go          # 新增 ChatWire / WireAuth / DiscoveryProxy / LoadAllInstances
│   │   └── instances_test.go     # 增加 chat-only 与逐 wire auth / 继承测试
│   └── gateway/
│       ├── gateway.go            # HTTP 路由、CORS、token 鉴权、透明反向代理、SSE Flush、代理选择
│       ├── redact.go             # 错误脱敏与安全头过滤
│       └── gateway_test.go       # httptest mock 上游测试（chat/responses/anthropic/SSE/去重/Key隐藏/CORS/Token）
├── cmd/
│   └── agent_server/
│       ├── main.go               # flag 解析、启动日志、优雅退出（SIGINT/SIGTERM）
│       ├── static.go             # //go:embed all:web/dist 及 SPA fallback
│       └── web/                  # Vite + TypeScript + React 前端（pnpm 管理）
│           ├── package.json
│           ├── pnpm-lock.yaml
│           ├── tsconfig.json
│           ├── vite.config.ts
│           ├── index.html
│           └── src/
│               ├── main.tsx
│               ├── App.tsx
│               ├── api.ts        # /api 与 /proxy 调用、SSE 解析与测速计时器
│               ├── types.ts
│               ├── styles.css
│               └── components/
│                   ├── InstanceList.tsx
│                   ├── TesterPanel.tsx
│                   └── HistoryTable.tsx
├── mise.toml                     # 新增 build-web 任务，install-local 含 agent_server
└── scripts/
    ├── build.sh                  # 先构建一次 web/dist，再交叉编译 5 个二进制（含 agent_server）
    └── release.sh                # 更新发布说明（含 agent_server）
```

### `web/dist` 策略

- 将 `cmd/agent_server/web/node_modules/` 加入 `.gitignore`。
- `cmd/agent_server/web/dist/` **保留提交**（或随每次 UI 变更由 `pnpm build` 更新），好处是任何人执行 `go test ./...` / `go build ./cmd/agent_server` 都不强依赖 Node/pnpm；`scripts/build.sh` 与 `mise run install-local` 仍会先执行 `pnpm build` 确保嵌入式前端是最新的。

---

## 6. 前端 Web UI 功能设计（Vite + TypeScript + React）

1. **顶部栏**：
   - 服务状态（实例数、是否有全局代理）、配置「Reload」按钮、代理模式开关（`auto` / `direct` / `global`）、可选 Token 输入框（仅存 `sessionStorage`）。
2. **左侧实例列表**：
   - 展示全部 `~/.agent_instances.toml` 实例：`name`、`type`、支持 wire 徽章（`chat` / `responses` / `anthropic`）、密钥状态（已就绪 / 缺失 / 解析失败）。
   - 支持搜索框与按 wire / type 过滤、多选勾选（用于批量测速）。
3. **右侧测速与调试面板**：
   - **单次测试**：
     - 选择目标实例与 wire（自动展示本地网关 URL `http://.../proxy/{name}/{wire}/...`，一键复制供其他 JS/TS 工具直接复用，含 `curl` / `fetch` 示例）。
     - 模型选择：支持手动输入、静态配置模型快捷选择、以及「拉取 `/models`」动态下拉。
     - 请求参数：Prompt、System Prompt（可选）、Stream 开关（默认开启，测 TTFT）、`max_tokens`（默认 `64` 便于快速测速）、Temperature（可选）、自定义 JSON 覆盖开关（高级调试模式）。
     - 指标卡片：**HTTP 状态码、TTFB（后端头耗时）、TTFT（首 token 耗时）、总耗时、输出 token 数 & 吞吐量（tok/s，上游返回 usage 时计算）**。
     - 实时流式输出区 + 原始 JSON / SSE 事件折叠查看器。
   - **批量测速**：
     - 对勾选的实例 × 选定 wire 并发发送轻量测速请求（可配置并发数与超时时间），结果实时填入对比表，按 TTFT / 总耗时排序。
4. **测速历史（内存）**：
   - 保留当前会话全部测试记录（状态、实例、wire、模型、代理模式、TTFB、TTFT、总耗时、tok/s、错误摘要）。
   - 支持按耗时排序、清空、以及一键 **导出 JSON**。

---

## 7. 验证计划

1. **Go 单元测试**（`go vet ./... && go test ./...`）：
   - `internal/instances`：`chat` wire、`WireAuth` 逐 wire 解析、`DiscoveryProxy`、`LoadAllInstances` 与现有 `LoadInstances` 兼容性。
   - `internal/gateway`：
     - `chat` / `responses` / `anthropic` 三协议透明转发与 `/v1/` 路径去重。
     - 客户端伪造 `Authorization`/`x-api-key` 被剥离，真实 Key 被正确注入且不泄漏在 `/api/instances` 与错误响应中。
     - SSE 流式分块到达（断言后端及时 Flush，不在上游结束前阻塞）。
     - CORS 预检、`--token` 鉴权（含 401 与合法放行）、代理模式切换、`POST /api/reload`。
2. **前端构建与类型检查**：
   - `cd cmd/agent_server/web && pnpm install && pnpm typecheck && pnpm build`。
3. **本机实测**：
   - `mise run install-local` 安装 `agent_server` 到 `~/.local/bin/agent_server`。
   - 启动 `agent_server`，验证：
     - `GET /api/instances` 列出全部实例且不含任何 API Key；
     - Web UI 静态资源正常加载；
     - 通过本地无 Key `/proxy/{instance}/{wire}/...` 调用真实模型（流式与非流式）并确认耗时指标准确。
