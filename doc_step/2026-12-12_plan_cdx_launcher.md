# 计划：cdx —— codex 的实例化启动器

- 日期：2026-12-12
- 设计文档：`doc_step/2026-12-12_design_cdx_launcher.md`
- 项目：`utilities/cld`
- 已确认：`env_key = CDX_<INSTANCE>_KEY`、profile 在 `~/.codex/cdx-<instance>.config.toml`、
  模型选择在 `~/.local/bin/cdx.<instance>.toml`

## 前置

- [ ] 基线全绿：`mise run check`（go vet + go test）
- [ ] 基线可执行：`mise run install-local`，确认 `cld --list` 与实例模式正常

## 阶段一：纯搬运重构（不加任何新功能）

原则：这一步只移动文件和改包名，不改任何逻辑。每步结束测试必须全绿。

### 1. 建立 internal 包骨架

- [ ] `internal/instances/` ← `config.go` + `config_test.go`
  - 包名 `instances`，导出 `LoadInstances`、`InstanceSet`、`SkippedInstance`、
    `Instance`、`ProviderTypes`、`LoadProviderTypes`、`InstancesPath`、
    `TypesCandidates`、`envOr`（如需跨包再导出）
- [ ] `internal/secret/` ← `secret.go`
  - 导出 `GetSecret`、`ResolveSecretScript`、`SecretResult`、`FindInPath`
- [ ] `internal/mirror/` ← `mirror.go` + `mirror_test.go`
  - 签名改为 `Mirror(src, name string) (string, error)`，`name` 为 `cldbin`/`cdxbin`
  - 环境变量保持 `CLD_NO_MIRROR`（cdx 另加 `CDX_NO_MIRROR`，由调用方决定传哪个）
- [ ] `internal/catalog/` ← `catalog.go`
- [ ] `internal/limits/` ← `http.go`
- [ ] `internal/modelconfig/` ← `modelconfig.go`
- [ ] `internal/picker/` ← `modelselect.go` 的 `pickModel`/`runFzf`/`promptLine`/
      `fetchLiveModels`/`staticModels`/`filterModels`/`matchesAny`/`globMatch`
- [ ] `internal/exec/` ← `exec_unix.go` + `exec_windows.go`
- [ ] `internal/paths/` ← `binDir`/`binDirs`/`exeName`/`findInPath`/`joinPath`
      （被多方共用，单独成包避免循环依赖）

### 2. 迁移 cld 到 cmd/cld

- [ ] `cmd/cld/main.go` ← 原 `main.go`（路由、`applyContextWindow`、
      `isClaudeModelID`、`reportInstance`、`modelConfigPath`）
- [ ] `cmd/cld/launch.go` ← 原 `launch.go`
- [ ] `cmd/cld/completion.go` ← 原 `completion.go`
- [ ] `cmd/cld/modelselect.go` ← 原 `modelselect.go` 的 `RunModelSelect` 与
      Claude 侧流程
- [ ] 所有 `cld_enable` 闸门逻辑留在 `cmd/cld`（`loadInstances` + `InstanceSet` 过滤）
- [ ] `internal/instances` 里删除 `Enabled` 门槛判断，改为**不判断**；`Instance`
      同时保留 `CldEnabled` 与 `CodexEnabled` 两个字段，由各自 cmd 决定

### 3. 保持行为不变

- [ ] `go vet ./...` 通过
- [ ] `go test ./...` 全绿（现有全部用例，只改 import 与包名）
- [ ] `mise run install-local` 后手工回归：
  - [ ] `cld --version`、`cld --list`、`cld gzlangze --version`
  - [ ] `cld aliplan --version` 报 `cld_enable is not set to true`
  - [ ] 补全脚本仍指向 `cld --list`
  - [ ] `cldbin` 镜像仍生效（`ls -li` 同 inode）
- [ ] 提交：`refactor: split cld into internal packages and cmd/cld`

## 阶段二：新增 codex 支持

### 4. instances 包扩展

- [ ] `rawInstance` 增加 `CodexEnable *bool  toml:"codex_enable"`
- [ ] `Instance` 增加 `CodexEnabled bool`
- [ ] `resolveInstance` 填入 `CldEnabled`/`CodexEnabled`
- [ ] 新增 `WiresResponses` 可用性判定辅助（或直接检查 `inst.Wires`）

### 5. cdx profile 生成

- [ ] `cmd/cdx/profile.go`
- [ ] `profileName(instance) string` → `"cdx-" + instance`
- [ ] `profilePath(instance) string` → `~/.codex/<profileName>.config.toml`
- [ ] `envKeyName(instance) string` → `"CDX_" + upper(replace(instance, "-", "_")) + "_KEY"`
- [ ] `renderProfile(inst, model) string` 生成 TOML
- [ ] `writeProfileIfChanged(path, content)`：内容相同不写，避免改 mtime
- [ ] 实例名合法性校验：只允许 `[a-z0-9_-]`，否则报错

### 6. cdx 主流程

- [ ] `cmd/cdx/main.go`
- [ ] 路由：`--version` / `--help` / `--list` / `completion` /
      `<instance>` / `<instance> _modelselect`
- [ ] `ResolveCodexBinary()`：`mise which codex` → PATH 回退 → `CDX_CODEX_BIN` 覆盖
- [ ] 闸门：`codex_enable == true`；闸门之后校验 responses wire，缺失则报错
- [ ] 启动：镜像成 `cdxbin` → 生成 profile → `CDX_<NAME>_KEY=<secret>` →
      `exec cdxbin -p cdx-<instance> [args...]`
- [ ] 不追加任何默认参数（尤其不自动加
      `--dangerously-bypass-approvals-and-sandbox`）
- [ ] `--list`：只输出启用且支持 responses 的实例；被跳过的按 cld 语义处理
      （未启用静默，启用但缺 wire 报 stderr）
- [ ] `reportInstance`：打印 instance / wire base_url / model / profile 路径

### 7. cdx 模型选择

- [ ] `cmd/cdx/modelselect.go`：单个 `model` 槽位
- [ ] 持久化到 `~/.local/bin/cdx.<instance>.toml`
- [ ] `[models] model = "..."`、`[context] "<id>" = <window>`
- [ ] 首次启动无配置文件时自动进入选择
- [ ] `_modelselect` 强制重选并保存
- [ ] 回退：无选择时用实例 models 里第一个可见项

### 8. cdx 补全

- [ ] `cmd/cdx/completion.go`：bash/zsh/pwsh，调 `cdx --list`
- [ ] `scripts/install-completion.sh` 同时生成 `cld` 与 `cdx` 两份

### 9. 测试

- [ ] `internal/instances`：`codex_enable` 三态、闸门前置（未启用 + 非法 type 静默）、
      启用但缺 responses 报错
- [ ] `internal/mirror`：参数化 `cldbin`/`cdxbin`
- [ ] `cmd/cdx`：`envKeyName`、`profileName`、`renderProfile` 字段完整性、
      profile 幂等写入、模型选择读写、`--list` 过滤
- [ ] 真实环境验证（用 `cmcc` 或 `gzlangze`）：
  - [ ] `cdx --list` 只出 3 个实例（gzlangze/wodelou/cmcc 需先加 codex_enable）
  - [ ] `codex -p cdx-gzlangze` 能读到生成的 profile（`codex doctor` 检查）
  - [ ] 进程名为 `cdxbin`（`ps` 观察）

## 阶段三：文档与收尾

- [ ] `README.md`：新增 cdx 章节（与 cld 并列），说明 wire 限制、
      codex_enable、profile 机制、安全差异（不自动跳过沙箱）
- [ ] `mise.toml`：`install-local` 同时构建两个二进制
- [ ] `scripts/build.sh`：六平台产物同时输出 `cld-*` 与 `cdx-*`
- [ ] 提交：`feat: add cdx launcher for codex`

## 风险与回退

| 风险 | 处理 |
|---|---|
| 重构期间行为漂移 | 阶段一纯搬运，测试全绿才进阶段二；单独提交便于回滚 |
| `-p` 分层实际行为与文档不符 | 实现后立刻用真实实例跑 `codex doctor` 验证，不符则退回 `-c` 内联方案 |
| codex 升级改 `wire_api` 取值 | 生成前校验，报错信息列出实测支持的取值 |
| 实例名含特殊字符 | 生成前校验 `[a-z0-9_-]`，否则拒绝并提示 |
| 用户不想让 cdx 碰 `~/.codex` | profile 文件名固定带 `cdx-` 前缀，可用 `CDX_PROFILE_DIR` 覆盖 |
