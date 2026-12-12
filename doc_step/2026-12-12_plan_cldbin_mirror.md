# 计划：Go 版 cld 自动创建 cldbin 镜像

- 日期：2026-12-12
- 设计文档：`doc_step/2026-12-12_design_cldbin_mirror.md`
- 项目：`utilities/cld`

## 前置

- [ ] 阅读 `doc_step/2026-12-12_design_cldbin_mirror.md`（§8 两点已确认：
      `CLD_NO_MIRROR=1`、`CLD_CLAUDE_BIN` 显式设置时不镜像）
- [ ] 基线：`cd utilities/cld && mise run check`（go vet + go test）全绿

## 步骤

### 1. 新增 `mirror.go`

- [ ] `MirrorClaudeBinary(src string) (string, error)`
- [ ] 包级可替换钩子：`linkFn = os.Link`、`copyFn = copyFile`
- [ ] 目标解析：`dir(src)/cldbin<ext>` → 回退 `~/.local/bin/cldbin<ext>`
- [ ] 刷新判定：`os.SameFile(stat(src), stat(dst))`，不使用 mtime
- [ ] 构建：`tmp = dst + ".tmp-" + pid` → `linkFn` → 失败 `copyFn` + chmod →
      `os.Rename` 原子替换
- [ ] Windows 分支：rename 前 `os.Remove(dst)`，并清理 `cldbin*.tmp-*` 残料
- [ ] 开关：`CLD_NO_MIRROR=1` 跳过并返回原始路径
- [ ] 开关：`CLD_CLAUDE_BIN` 非空时跳过并返回原始路径
- [ ] 失败链：两处目标都不可用时，Unix 返回错误 / Windows 返回原路径 + stderr 警告
- [ ] 错误信息含可操作提示（目标路径、失败原因、`CLD_NO_MIRROR` 提示）

### 2. 接入 `main.go`

- [ ] `runOfficial()`：`ResolveClaudeBinary()` 后接 `MirrorClaudeBinary()`
- [ ] `runInstance()`：同上
- [ ] 不改变 `ResolveClaudeBinary()` 现有职责与测试

### 3. 新增 `mirror_test.go`

- [ ] `CLD_NO_MIRROR` 跳过
- [ ] `CLD_CLAUDE_BIN` 已设置时跳过
- [ ] 首次镜像 / 幂等重复调用（inode 不变）
- [ ] 源替换后内容更新
- [ ] `linkFn` 强制失败 → 复制回退，内容与权限位一致
- [ ] 主目录不可写 → 落到回退目录（权限受限环境 skip）
- [ ] 两处都不可用 → 返回错误（仅在非 Windows 且非 root 下断言）
- [ ] 并发两个 goroutine → 无残料、结果有效

### 4. 验证

- [ ] `go vet ./...`
- [ ] `go test ./...`
- [ ] `mise run install-local` 后手工验证：
  - [ ] 删除 `~/.local/share/mise/installs/claude-code/latest/cldbin`，
        运行 `cld --version`，确认 `cldbin` 被重新生成且为硬链接
        （`ls -li` 两个条目 inode 相同）
  - [ ] `ps` 观察运行中进程名为 `cldbin`
  - [ ] `CLD_NO_MIRROR=1 cld --version` 不产生镜像，进程名为 `claude`
  - [ ] `cld <instance> --version` 实例模式同样生效
- [ ] 确认 `~/.local/bin/cld` 与之前行为兼容（官方模式、实例模式、`_instances`）

### 5. 文档

- [ ] `README.md` 增加"cldbin 镜像"小节：原理、Proxifier 规则示例、
      `CLD_NO_MIRROR`、硬链接 vs 复制、失败行为
- [ ] `README.md` "与 TypeScript 版的差异"表补一行：copy-trick 已对齐，
      且新鲜度判断从 mtime 改为 `SameFile`
- [ ] `launch.go` 的 `ResolveClaudeBinary()` 注释补一句"镜像在 mirror.go"

### 6. 收尾

- [ ] `git status` 确认只改动预期文件（`mirror.go`、`mirror_test.go`、
      `main.go`、`README.md`、`launch.go` 注释、`doc_step/` 两文档）
- [ ] 不提交；留给用户 review

## 风险与回退

| 风险 | 处理 |
|---|---|
| 硬链接在某些文件系统不可用 | 已设计为回退复制，属预期分支 |
| `os.Rename` 覆盖失败（Windows） | 先删后 rename + 残料清理 |
| 镜像目录被 mise 升级清空 | 下次启动自动重建，代价是一次 6.5 s 首启 |
| 用户不想开启 | `CLD_NO_MIRROR=1` 立即生效，无需重装 |
| 整体回退 | 仅涉及新增文件 + 两处调用点，`git checkout main.go launch.go` 即可复原 |
