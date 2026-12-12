# 设计：Go 版 cld 自动创建 cldbin 镜像

- 日期：2026-12-12
- 目标项目：`utilities/cld`（Go 重写版 launcher）
- 参照实现：`foundation/agent-tools/ts-lib/lib.ts` `resolveClaudeBinary()`（约 316-380 行）

## 1. 背景：`cldbin` 是什么、为什么存在

TS 版 cld 在启动前把真实的 `claude` 二进制镜像成**同目录下的 `cldbin`**，然后再
exec 这个副本。原因不是打包，而是绕过按**进程名**匹配的代理规则：

```xml
<!-- ~/Library/Containers/com.initex.proxifier.v3.macos/Data/Profiles/default.ppx -->
<Rule enabled="true">
    <Name>claude</Name>
    <Applications>claude;claude*</Applications>
    <Action type="Proxy">100</Action>   <!-- SOCKS5 127.0.0.1:7890 -->
</Rule>
```

claude 进程名命中该规则后会被强制走 SOCKS。把同一个可执行文件以 `cldbin`
命名启动，进程名变成 `cldbin`，规则不再命中，网关连接可以直连。

命名为 `cldbin` 而不是 `cld`，是因为 mise 的 claude 安装目录在 `PATH` 中排在
`~/.local/bin` 之前（实测第 8 位 vs 第 55 位），同名副本会遮蔽 launcher 本身。
该回归真实发生过，见 `~/.dotc/doc/design_cld_ts.md` §10.5。

## 2. 现状与缺口

对应 Go 代码：

| 位置 | 现状 |
|---|---|
| `launch.go:67` `ResolveClaudeBinary()` | 只解析路径：`CLD_CLAUDE_BIN` → `mise which claude` → `PATH` 扫描 |
| `main.go:115` `runOfficial()` | 直接 exec 原始 `claude`，无镜像 |
| `main.go:173` `runInstance()` | 同上 |

结论：Go 版丢失了 copy-trick。在装有 Proxifier 的机器上，`cld` 启动的 claude
会命中 `claude*` 规则被强制走 SOCKS，与 TS 版行为不一致。README 的
"与 TypeScript 版的差异" 表格也没有记录这一项。

## 3. 实测证据（决定方案前已完成）

| 探测 | 结果 |
|---|---|
| 进程名是否跟随文件名 | 复制/硬链接/软链接成 `cloned` / `hardlinked` / `symlinked` 后，`ps comm` 分别显示对应文件名。按名字匹配的规则不会命中。 |
| 镜像可否放在 claude 目录之外 | 可以。`/tmp` 下的副本运行正常（输出 `2.1.332 (Claude Code)`），不依赖自身所在目录。 |
| `cp -c`（APFS CoW）新路径首次运行 | 19 s / 32 s，之后 0.08 s（每次新 inode/路径都要重新评估签名） |
| 硬链接新路径首次运行 | 6.5 s，之后 0.08 s，**额外磁盘占用 0** |
| 软链接 | 可运行，进程名正确，零复制 |
| 现存磁盘现状 | `2.1.302` 533 MB + `2.1.332` 758 MB，每个版本目录里都有一份 `cldbin` 副本 |

**TS 版新鲜度判断已失效**：mise 下载的 `claude` 和生成的 `cldbin` 的 mtime 都是
**epoch 0**，因此 `srcStat.mtimeMs > stat(cldbin).mtimeMs` 恒为 false，镜像永远不会
在版本升级后刷新。硬链接方案用 `os.SameFile` 判断，不依赖 mtime，天然规避此问题。

## 4. 已确认的决策

| 决策点 | 选择 |
|---|---|
| 是否自动创建 | **是**，在 Go 版重新实现 |
| 机制 | **硬链接优先，失败回退全量复制** |
| 默认开启范围 | **mac/Linux 恒开**（与 TS 版一致），提供关闭开关 |
| 失败策略 | **先尝试回退目录**（`~/.local/bin`），仍失败则 Unix fatal；Windows 只警告（TS parity） |

## 5. 设计

### 5.1 新增文件与调用点

- 新增 `mirror.go`：`MirrorClaudeBinary(src string) (string, error)`
- 新增 `mirror_test.go`
- `main.go` 两个调用点改为：

```go
bin, err := ResolveClaudeBinary()
if err != nil { return err }
bin, err = MirrorClaudeBinary(bin)
if err != nil { return err }
```

`ResolveClaudeBinary()` 保持"只解析路径"的单一职责不变，镜像逻辑独立、可单独测试。

### 5.2 目标路径

0. `CLD_CLAUDE_BIN` 显式设置时**不镜像**：调用方已明确指定要执行的二进制，
   尊重该选择，直接返回 `src`（该变量本身就是逃生口）。
1. 首选 `filepath.Dir(claude) + "/cldbin<ext>"`（与 claude 同目录，TS parity）
2. 回退 `~/.local/bin/cldbin<ext>`（已在 `PATH` 上，实测可在任意目录运行）

### 5.3 刷新判定（核心修正点）

```
if CLD_NO_MIRROR 为真                        -> 返回 src，不做任何事
if SameFile(stat(src), stat(dst))            -> 已是正确硬链接，直接返回 dst
else                                          -> 重建（见 5.4）
```

- `os.SameFile` 同时覆盖"目标不存在"（stat 失败）与"目标指向旧 inode"两种情况，
  不依赖 mtime，规避 §3 记录的 TS bug。
- mise 升级 claude 通常是替换文件（新 inode），此时 `SameFile` 为 false，会正确重建。

### 5.4 构建镜像（原子 + 并发安全）

```
tmp := dst + ".tmp-" + pid
1) 尝试 os.Link(src, tmp)            // 硬链接，零磁盘占用
2) 失败（EXDEV / EPERM / EMLINK / 只读 / 不支持）→ copyFile(src, tmp) + chmod(src mode)
3) os.Rename(tmp, dst)                // 原子替换
4) 失败则清理 tmp，落入 §5.5 回退
```

- 用临时名 + rename，避免两个 cld 进程同时启动时互相删对方的半成品。
- Windows 上 `os.Rename` 覆盖已存在文件会失败：先 `os.Remove(dst)` 再 rename，
  并清理遗留的 `cldbin*.tmp-*`（与 `cld-ts/build.ts` 处理 `cld.exe.old-*` 同一思路）。
- 硬链接失败是"回退到复制"，不是错误，属预期分支。

### 5.5 失败与回退链

```
dir(claude)/cldbin  →  ~/.local/bin/cldbin  →  fatal(unix) / warn(windows)
```

- 主目录只读（如某些 Nix/system 安装）时自动落到 `~/.local/bin`，不算失败。
- 两处都失败：
  - Unix：返回错误，`main.go` 打印后 `exit 1`（网关流量被代理接管是安全问题，
    不能静默继续）
  - Windows：stderr 警告 + 返回原始 `claude` 继续运行（与 TS 一致，Windows 上
    Clash Verge 是否按进程名匹配未验证）

### 5.6 开关与环境变量

| 变量 | 语义 |
|---|---|
| `CLD_NO_MIRROR=1` | 完全跳过镜像，直接 exec 原始 claude（逃生口；stderr 明示） |
| `CLD_CLAUDE_BIN` | 已有变量。显式设置时**不镜像**，直接执行该路径 |

两个开关都不新增 `CLD_MIRROR_DIR`：回退位置固定，减少一个需要文档化的配置面。

### 5.7 可测试性

把 `os.Link` / `copyFile` 抽成包级变量 `linkFn` / `copyFn`，测试里替换为失败版本，
即可覆盖"跨设备回退复制"分支，不需要真实的只读目录或分区。

## 6. 测试计划

| 用例 | 断言 |
|---|---|
| `CLD_NO_MIRROR=1` | 返回原路径，目标文件不产生 |
| `CLD_CLAUDE_BIN` 已设置 | 返回原路径，不产生镜像 |
| 首次镜像 | `cldbin` 存在，`SameFile(claude, cldbin)` 为真 |
| 重复调用 | 幂等，不重建（不改变 inode） |
| 源被替换（新 inode，内容不同） | `cldbin` 内容随之更新 |
| `linkFn` 强制失败 | 走复制分支，内容一致、权限位与源一致 |
| 主目录不可写（临时目录 chmod 0500） | 落到回退目录；Windows/root 下 skip |
| 两处都不可写 | 返回错误且错误信息含可操作提示 |
| 并发（两个 goroutine） | 最终只有一个有效 `cldbin`，无残料 |

## 7. 文档与发布影响

- `README.md` 增加"cldbin 镜像"小节（原理、Proxifier 规则、`CLD_NO_MIRROR`），
  并在"与 TypeScript 版的差异"表补一行说明本项已对齐。
- 不改变 CLI 形状、不新增子命令，对 mise 安装的二进制无影响。

## 8. 已确认的两点（2026-12-12）

1. 开关命名：**`CLD_NO_MIRROR=1`**（负向，默认开启）。
2. **`CLD_CLAUDE_BIN` 显式指定时不镜像**：该变量已是人工逃生口，直接执行指定路径。
