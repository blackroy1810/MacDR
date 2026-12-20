# macdr (`mdr`) — 开发与协作规范

本文件（`AGENTS.md`）是 `MacDR` 仓库面向所有人类开发者与 AI 编程助手（Claude、Gemini、Codex、GitHub Copilot、Cursor 等）的**唯一权威规范真相源**。若仓库中存在 `CLAUDE.md`、`GEMINI.md`、`.github/copilot-instructions.md`，它们仅为轻量入口指针；维护规范时只修改本文件，禁止在入口文件中重复维护正文。

## 项目简介

个人 macOS 工作站维护工具（Go + BubbleTea TUI），提供 APFS 空间分析（`space`）、6 域基线体检（`doctor`）、三层递进清理（`clean`）、5 信号应用深度卸载与孤儿残留扫描（`uninstall`）。

- 仓库地址：`https://github.com/blackroy1810/MacDR`

## 设计理念与演进原则

本项目的核心准则是**大道至简**与**技术美学**，所有需求评估、方案设计与代码审阅须共同遵守：

- **聚焦不变的本质**：macOS 版本会迭代、具体软件会更替，但“看清空间去向 → 守住系统基线 → 安全无误删地清理与卸载”的本质不变。不做脱离维护本质的炫技功能或复杂插件体系。
- **极简克制，拒绝堆砌**：只保留真正高频、高价值的能力与交互控件；不引入花哨主题、冗余配置项或增加认知负担的装饰性功能。
- **优先“看不见的功力”**：把精力集中在安全门控（`safety.Gate`）、失败关闭（Fail-Closed）、原生废纸篓保护、零改动预览（`--dry-run`）、零运行时依赖与流畅的终端交互——能由底层自动做对、自动防呆的，绝不把风险甩给用户。
- **单一职责（One PR, One Change）**：每次 PR 只解决一个明确的问题、只部署一个独立变更，保持提交历史清晰、可随时安全回滚。

## 仓库结构

- `cmd/macdr/`：CLI 入口与各子命令编排（`main.go`、`space.go`、`doctor.go`、`clean.go`、`uninstall.go`、`config.go`、`prompt.go`）。
- `internal/tui/`：BubbleTea 交互式界面组件（`menu.go`、`space_tree.go`、`checklist.go`、`picker.go`、`tui.go`）。
- `internal/ui/`：非 TUI 终端渲染与表格输出（`render.go`）。
- `internal/safety/`：统一文件操作安全门控（`safety.go`）与 macOS 原生 Finder 废纸篓桥接（`trash_darwin.go`）。
- `internal/macos/`：APFS 查询、应用发现与系统探针（`apfs_darwin.go`、`apps.go`、`probes.go`、`runner.go`）。
- `internal/space/`、`internal/doctor/`、`internal/clean/`、`internal/uninstall/`：四大核心业务域实现与单元测试。
- `internal/config/`：YAML 配置加载与不可擦除安全基线合并。
- `vendor/`：Go 离线依赖目录（`Makefile` 使用 `-mod=vendor` 构建）。
- `README.md` / `USER_MANUAL_mdr_v1_1_0.md`：项目说明与中文使用手册。

## 常用命令

```bash
make test                 # 运行全部单元测试（含 -race 竞态检测，使用 -mod=vendor）
make build                # 本地编译输出至 bin/macdr
make install              # 编译并安装 macdr 及 mdr 软链至 ~/.local/bin
make test && make build   # 标准本地门禁
```

## 红线规则

1. **安全门控与契约红线**
   - 所有文件删除与移动操作**必须**经由 `internal/safety.Gate.Execute(...)` 执行，严禁在业务代码中绕过门控直接调用 `os.Remove` / `os.RemoveAll`。
   - `--dry-run` 必须严格保证零文件变更、零 mutating 系统命令执行。
   - `--json` 输出的 `Envelope`（`schema_version: "1.0"`）字段名与状态枚举属于自动化契约，**严禁随界面汉化或文案调整而改动**；`--json` 模式下严禁启动 BubbleTea 或输出 ANSI 转义字符。

2. **构建产物与脏文件红线**
   - 不提交 `bin/`、`.worktrees/`、临时调试文件及任何 AI 工具本地私有目录（`.claude/`、`.gemini/`、`.codex/`、`.aider*`）。
   - `vendor/` 随仓库维护；新增第三方依赖须经过讨论并同步更新 `go.mod`、`go.sum`、`vendor/`。

3. **隐私与零硬编码 PII 红线**
   - 严禁在源码、注释、日志、测试、Issue 或 PR 中硬编码个人路径、用户名、Token、密钥或真实主机隐私信息；路径必须动态解析（`sudo` 下遵循 `SUDO_USER`）或通过 YAML 配置。

4. **分支保护与合并红线**
   - 任何模型均**严禁直推 `main`、严禁 `git push --force`、严禁擅自执行 `gh pr merge` 或通过工具自动合并 PR**（合并权仅归人工）。

5. **改动与提交规范**
   - **改动前先说明**：修改文件前，先向用户说明拟改动的文件、原因及影响范围，获同意后再改（若关联 Issue/Spec 已明确方案并获授权开工，遇待定项须先确认）。
   - **单一职责（One PR, One Change）**：一个分支、一个 PR 只部署一个独立变更；分支命名使用 `fix/...`、`feat/...`、`chore/...`、`docs/...`；提交说明用中文或规范 Conventional Commits，一句话说清改了什么。
   - **本地门禁必跑**：改动完成后必须执行 `make test && make build` 确认全部通过（含 `-race`）。

## 自动化测试盲区与人工验证

Go 单元测试覆盖了核心逻辑与部分 TUI 状态机，但无法完全替代真实 macOS 终端与系统环境：

- 涉及 **TUI 交互、快捷键、导航流、中文排版宽度** 的改动：须由人工在真实 TTY 终端中运行 `bin/macdr` 实测按键行为与终端渲染。
- 涉及 **文件删除/废纸篓/系统修复** 的改动：须先用 `--dry-run` 验证计划，再在安全目录或非关键项上实测。

## 标准开发工作流

单模型开发必须严格按以下顺序执行：

1. **同步基准**：开工前执行 `git status` 确认工作区干净；执行 `git switch main && git pull --ff-only` 同步最新基准后，再切新分支（`git switch -c <type>/<topic>`）。严禁直接在 `main` 上提交。
2. **修改与本地门禁**：完成单一变更后，必须执行 `make test && make build` 确认全部通过。
3. **人工审查点**：停止操作，向用户汇报改动文件、测试结果与关键 diff，等待用户审阅及真机终端实测。
4. **精准提交与提 PR**：获用户确认后，按具体文件路径执行 `git add <file1> <file2>`（**严禁使用 `git add -A` 或 `git add .`**），检查 `git diff --cached` 确认无多余文件，再执行 `git commit` → `git push -u origin <branch>` → 创建 PR（关联 `Closes #<issue>`）。
5. **等待与收尾**：等待人工在 GitHub 完成 Squash merge 后，本地执行 `git switch main && git pull --ff-only && git branch -D <branch>` 清理旧分支。

## 多 LLM 协同规范

### 1. 并行对比模式（多模型同时实现，择优合入）

- **工作树隔离**：严禁多个模型在同一工作目录并发编辑或构建。统一使用 `git worktree` 隔离，目录固定位于 `.worktrees/<task>-<model>`：
  ```bash
  git fetch origin main
  git worktree add -b <type>/<topic>-<model> .worktrees/<task>-<model> origin/main
  ```
- **分支与 PR 命名**：分支采用 `<type>/<topic>-<model>`；PR 标题可标注 `[<Model>]`。
- **清理工作树**：PR 合并或废弃后执行 `git worktree remove .worktrees/<task>-<model>` 与 `git branch -D <branch>`。

### 2. 串行接力模式（按阶段接力协作）

- **Issue / Spec 为权威真相源**：禁止依赖单个会话记忆口头交接，统一以 GitHub Issue 或 Spec 文档为准。
- **四个标准交接停靠点**：
  1. **方案停靠点**：调研代码并补齐技术方案、拟改动文件清单与待定项，停止并等待用户拍板。
  2. **编码与首次校验停靠点**：基于最新 `main` 建分支按 Spec 编码，运行 `make test && make build` 全绿后停止，等待人工审阅 diff 与终端实测；获确认后精准提交并开 PR。
  3. **终审停靠点**：对照 Spec 验收标准与本文件红线审阅 PR diff；若需返工，改完重跑门禁并再次交由人工确认。
  4. **人工合并停靠点**：**仅由人工在 GitHub 执行 Squash merge**，随后清理分支与 worktree。