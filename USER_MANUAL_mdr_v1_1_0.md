# macdr (`mdr`) v1.1.0 使用说明

`macdr`（命令别名 `mdr`）是一款专为个人 macOS 工作站设计的维护工具，基于 Go 与 BubbleTea 交互式终端界面（TUI）构建。它集成了 **APFS 空间分析、工作站基线体检、三层递进清理、5 信号应用深度卸载与孤儿残留扫描** 五大核心能力，并以“高安全门控、废纸篓优先、零副作用预览”为设计原则。

---

## 1. 安装与初始化

### 1.1 编译与安装

在项目根目录下执行：

```bash
# 运行全部单元测试（含 -race 竞态检测）
make test

# 仅本地编译
make build

# 编译并安装 macdr 及 mdr 软链至 ~/.local/bin
make install
```

> **提示**：请确保 `~/.local/bin` 已加入你的 Shell `PATH` 环境变量（如 `~/.zshrc` 中添加 `export PATH="$HOME/.local/bin:$PATH"`）。

### 1.2 初始化配置

默认配置文件路径为 `~/.config/macdr/config.yaml`（可通过环境变量 `$MACDR_CONFIG` 或全局参数 `--config` 覆盖）。

```bash
# 生成默认配置文件
mdr config init

# 查看当前生效的配置（含内置安全基线合并结果）
mdr config show

# 以 JSON 格式输出配置
mdr config show --json
```

---

## 2. 全局参数与交互模式（TUI）

### 2.1 全局标志

以下参数适用于所有子命令：

| 参数 | 说明 |
| :--- | :--- |
| `--dry-run` | **零变更预览模式**。严格保证不删除任何文件、不执行任何会修改系统状态的命令。 |
| `--json` | 输出标准化的缩进 JSON（统一 `Envelope` 格式，`schema_version: "1.0"`），无 ANSI 颜色转义字符，且不会启动 TUI。 |
| `--config <path>` | 指定自定义 YAML 配置文件路径。 |

### 2.2 交互式主菜单（TUI）

在支持 TTY 的终端中直接运行 `macdr` 或 `mdr`（不带子命令），将启动 BubbleTea 主菜单，可直接进入以下 5 个模块：

1. **Baseline Doctor** — 6 域工作站基线审计
2. **Space Explorer** — APFS 空间指标与交互式目录层级下钻
3. **Tiered Cleanup** — 预览 → 确认 → 执行三层清理
4. **App Uninstaller** — 可搜索的应用选择器 → 带保护锁的 5 信号卸载清单
5. **Orphan Scanner** — 扫描 `~/Library` 残留文件 → 手动勾选清理

> 在非 TTY 环境（如管道、脚本、CI）或携带 `--json` 时，`mdr` 会自动降级为帮助信息或确定性文本输出。

### 2.3 TUI 快捷键速查

| 视图 | 快捷键 |
| :--- | :--- |
| **主菜单（Main Menu）** | `↑`/`↓` 或 `j`/`k` 移动 • `Enter` 确认 • `q`/`Esc` 退出 |
| **多选清单（Checklist）** | `↑`/`↓` 或 `j`/`k` 移动 • `Space` 勾选/取消（锁定项不可操作） • `a` 全选/反选未锁定项 • `Enter` 确认 • `q`/`Esc` 取消 |
| **应用选择器（App Picker）** | 直接输入关键词过滤 • `Backspace` 删除字符 • `↑`/`↓`（或 `Ctrl+N`/`Ctrl+P`）移动 • `Enter` 选中 • `Esc` 取消 |
| **空间浏览器（Space Explorer）** | `↑`/`↓` 或 `j`/`k` 移动 • `Enter`/`→`/`l` 进入子目录 • `Backspace`/`←`/`h` 返回上级 • `q`/`Esc` 退出 |

---

## 3. 核心命令详解

### 3.1 磁盘空间与 SSD 健康（`space`）

用于排查 APFS 磁盘占用、Swap 使用、SSD SMART 健康状态、本地快照以及大体积目录。

```bash
# 查看 APFS 容量、Swap、SMART 健康、本地快照、关注目录及大目录排行
mdr space

# 启动交互式目录层级下钻浏览器
mdr space --tui

# 扫描指定目录下的一级子项占用
mdr space ~/Downloads

# 输出占用前 30 的条目（JSON 格式）
mdr space --top 30 --json
```

---

### 3.2 工作站基线体检与修复（`doctor`）

对 macOS 工作站进行 6 个维度的基线审计，并支持人工逐项确认（HITL）后执行修复。

```bash
# 运行基线体检
mdr doctor

# 预览可修复项的修复动作（零改动）
mdr doctor --fix --dry-run

# 对 WARN/FAIL 项进行人工逐项确认修复
mdr doctor --fix

# 以 JSON 格式输出体检报告
mdr doctor --json
```

**审计的 6 个维度：**
1. **`telemetry`**：检查 `/etc/hosts` 中的 IPv4/IPv6 屏蔽规则、`dscacheutil` 解析结果以及必须放行名单（`must-allow`）。
2. **`timemachine`**：检查是否关闭自动备份（`AutoBackup == false`）、跨用户必选排除项以及本地 APFS 快照。
3. **`spotlight`**：检查 `VolumeConfiguration.plist` 排除配置（若无读取权限则优雅标记为 `SKIP`）。
4. **`power`**：检查 `pmset -g custom` 电源适配器配置（`powernap=0`、`womp=0`）与 `pmset -g assertions` 唤醒锁。
5. **`write_pim`**：检查近 7 天 `.diag` 写入异常峰值、AddressBook `.abcdi` 泄漏，以及只读检查 `Accounts4.sqlite`（无完全磁盘访问权限时优雅 `SKIP`，绝不自动修改）。
6. **`misc`**：检查系统设置小红点标记（`com.apple.systempreferences.plist`）与 `adb server` 状态。

---

### 3.3 三层递进清理（`clean`）

按风险与范围分为三层，默认清理 Tier 1 与 Tier 2，Tier 3 需显式开启。

```bash
# 预览默认清理计划（推荐先执行）
mdr clean --dry-run

# 清理默认包管理器 + Go 与 uv 缓存
mdr clean --go --uv

# 扫描并清理超过 30 天未活跃的项目构建产物（需交互确认）
mdr clean --projects --stale-days 30

# 非交互确认执行项目构建产物清理
mdr clean --projects --yes

# JSON 预览输出
mdr clean --dry-run --json
```

**三层清理范围：**
* **Tier 1（包管理器缓存）**：`brew`、`conda`、`pip`/`pip3`、`npm`（执行前会检查 `~/.npm` 是否存在 root 属主文件），可选附加 `--go` 和 `--uv`。
* **Tier 2（AI 与桌面应用缓存）**：Cursor ShipIt、Codex 临时安装目录、过大的 Gemini 任务日志、Claude Desktop 缓存（仅在 `Claude` 进程停止时执行）。大体积虚拟机/录屏目录仅作为只读建议报告，**绝不删除**。
* **Tier 3（`--projects` 过期构建产物）**：识别闲置项目中的 `node_modules`、`.venv`、`target`、`dist`、`.next` 等目录；会校验项目标记文件（如 `package.json`、`Cargo.toml`、`pyvenv.cfg`），并通过 `git ls-files` 严格跳过 Git 追踪文件（失败关闭）。

---

### 3.4 5 信号深度卸载与孤儿残留扫描（`uninstall`）

#### 应用卸载

```bash
# 启动交互式搜索选择器（TTY 环境）
mdr uninstall

# 预览指定应用的完整 5 信号卸载计划（零改动）
mdr uninstall Cursor --dry-run

# 交互式清单确认卸载（默认移入废纸篓）
mdr uninstall Cursor

# 永久删除（跳过废纸篓；系统域文件依然受保护不会永久删除）
mdr uninstall Cursor --purge

# 只读输出 JSON 卸载计划（附加 --yes 方可执行）
mdr uninstall Cursor --json
```

**5 信号识别与防误删机制：**
1. **`Info.plist` 证据匹配**：扫描 `~/Library/*` 与 `/Library/Application Support/*`，支持最长 BundleID 前缀同族保护（例如卸载 `Chrome` 不会误伤 `Chrome Canary`）。
2. **`codesign` TeamID 引用计数（Fail-Closed）**：当同开发者其他应用仍在机或 `codesign` 校验失败时，自动保护共享的 `Group Containers/<TeamID>.*`。
3. **Homebrew Cask 与安全 `pkgutil` 收据**：Cask 安装的应用委托 `brew uninstall --cask` 处理；`pkgutil` 仅识别严格归属且深度 $\ge 3$ 的目录，绝不触碰 `/Library/Audio`、`/usr/local/bin` 等共享父目录，且 `pkg_file` 条目默认不勾选。
4. **运行进程、LaunchAgents/Daemons 与 CLI 软链**：删除数据前先通过 `osascript` 优雅退出应用；严格边界匹配 Launchd 任务，并在删除用户 plist 前执行 `launchctl bootout`。
5. **`shared_guards` 双重保护锁**：例如卸载 Logic Pro 时自动锁定 GarageBand 共享的 `Instrument Library` 与 `Apple Loops`，在 UI 与底层门控中双重禁止删除。

#### 孤儿残留扫描（`--orphans`）

```bash
# 交互式扫描 ~/Library 下的孤儿残留（默认全部不勾选，移入废纸篓）
mdr uninstall --orphans

# 预览孤儿扫描结果（JSON）
mdr uninstall --orphans --dry-run --json

# 非交互式定向清理（必须通过 --select 显式指定路径，拒绝盲目 --yes 批量删除）
mdr uninstall --orphans --select ~/Library/Caches/com.example.old --yes
```

---

## 4. 安全模型与权限说明

* **统一安全门控（`safety.Gate`）**：所有文件删除与移动操作必须经过 `internal/safety.Gate.Execute(...)` 校验。系统根目录、共享结构目录（`/Library/Audio*`、`/Library/Frameworks`、`/usr/local/*`、`/opt/homebrew/*`）、钥匙串、SSH/GPG 目录、符号链接逃逸及 TOCTOU 父目录变更均会被硬性拦截。
* **废纸篓优先（Trash-First）**：普通用户运行时，默认调用 macOS 原生 Finder 废纸篓 API（`NSFileManager trashItemAtURL`），支持在废纸篓中右键“放回原处”。系统域产物即使指定 `--purge` 也不会被永久删除。
* **内置安全基线不可擦除**：用户自定义 YAML 配置会与内置的 `OrphanIgnoreNames`、`TelemetryMustAllowHosts`、`SharedGuards` 进行并集合并，不会因局部配置导致安全规则失效。
* **权限与 `sudo` 行为**：
  * 未授予终端“完全磁盘访问权限（Full Disk Access）”时，涉及受保护数据库（如 `Accounts4.sqlite`）或 Spotlight 配置的检查会优雅降级为 `SKIP`，不会中断整体流程。
  * 在 `sudo` 下运行时，会优先通过 `SUDO_USER` 动态解析真实用户的家目录，避免误操作 `/var/root`。

---

## 5. JSON 输出契约（自动化集成）

所有支持 `--json` 的命令均返回统一的 `Envelope` 结构，便于配合 `jq` 或监控脚本解析：

```json
{
  "schema_version": "1.0",
  "command": "uninstall",
  "generated_at": "2026-12-19T23:55:00+01:00",
  "dry_run": true,
  "host_os": "darwin/arm64",
  "data": {}
}
```

---

## 6. 日常维护推荐工作流

| 场景 | 推荐命令 |
| :--- | :--- |
| **每周例行体检** | `mdr doctor` → 若有异常则 `mdr doctor --fix --dry-run` → `mdr doctor --fix` |
| **磁盘空间告急** | `mdr space --tui` 定位大目录 → `mdr clean --dry-run` → `mdr clean` |
| **清理闲置项目依赖** | `mdr clean --projects --stale-days 30 --dry-run` → 确认无误后去掉 `--dry-run` |
| **彻底卸载软件** | `mdr uninstall`（交互选择并核对清单）→ 定期执行 `mdr uninstall --orphans` |