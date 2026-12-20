# macdr Issues #1～#4 工程改造规格书（Spec）

本文档为 GitHub Issue `#1`、`#2`、`#3`、`#4` 的可执行改造规格。遵循 `AGENTS.md` 的 **One PR, One Change（每次 PR 只部署一个独立变更）** 原则，将 4 个 Issue 拆分为 4 个串行 PR，按依赖顺序依次交付。

## 执行顺序总览

| 顺序 | 关联 Issue | 建议分支名 | 核心目标 | 依赖关系 |
| :--- | :--- | :--- | :--- | :--- |
| **PR 1** | `Closes #2` | `fix/tui-root-navigation` | 交互模式主循环化：子视图/子目录返回不再退出程序 | 基础导航架构（最先合入） |
| **PR 2** | `Closes #1` | `feat/tui-quit-confirm` | 主菜单退出二次确认，保留 `Ctrl+C` 强制退出 | 依赖 PR 1 的主循环 |
| **PR 3** | `Closes #3` | `feat/sort-by-size` | 应用列表默认按体积降序，并支持在 Picker / SpaceTree 切换排序 | 独立逻辑 |
| **PR 4** | `Closes #4` | `feat/zh-cn-localization` | 交互界面与 CLI 文本全量汉化（保持 `--json` 契约不变） | 放在最后，避免前 3 个 PR 重复改文案 |

> **统一本地门禁**：每个 PR 提交前均须通过 `make test && make build`（含 `-race`）。

---

## PR 1：修复子目录/子视图返回后程序退出（Issue #2）

- **分支**：`fix/tui-root-navigation`
- **关联**：`Closes #2`
- **根因定位**：
  - `cmd/macdr/main.go` 中交互模式仅执行一次 `tui.RunMainMenu`，任一子模块（如 `space`、`doctor`、`clean`、`uninstall`）结束或按返回键后即直接 `return` 退出整个进程。
  - `internal/tui/space_tree.go` 退回起始根目录后，若用户继续按返回/退出键，流程直接结束进程而非回到主菜单。
- **拟改动文件**：
  - `cmd/macdr/main.go`
  - `internal/tui/space_tree.go`（确认退回根目录时的状态与提示）
  - `internal/tui/tui_test.go`
- **实现规格**：
  1. 在 `cmd/macdr/main.go` 的无参交互入口中引入主循环 `for`：
     - 每次循环调用 `tui.RunMainMenu()`。
     - 当用户选择某个子功能并执行完毕（或取消返回）后，**不退出进程**，而是继续下一次循环回到主菜单。
     - 仅当用户在主菜单明确触发退出（`MenuQuit` / 取消）或发生不可恢复错误时跳出循环并退出程序。
  2. 在 `SpaceTreeModel` 中：
     - 位于子目录时，按 `Backspace` / `←` / `h` 返回上一级目录，直至根目录（`rootPath`），**严禁退出程序**。
     - 已位于根目录时，按 `Backspace` / `←` / `h` 保持在根目录（可给出轻量状态提示），按 `q` / `Esc` 结束 Space Explorer 并**返回主菜单**（由主循环接管）。
     - 若通过 `mdr space --tui` 直接独立启动，按 `q` / `Esc` 正常退出子命令。
- **验收标准**：
  - [ ] 从 `mdr` 主菜单进入 Space Explorer → 进入多层子目录 → 连续按 `Backspace`/`←` 退回根目录，程序停留在根目录不退出。
  - [ ] 在 Space Explorer（或其他任意子视图）按 `q`/`Esc` 后返回主菜单，而非直接退出终端进程。
  - [ ] 单元测试覆盖 `SpaceTreeModel` 退回根目录边界行为，`make test && make build` 通过。

---

## PR 2：增加退出二次确认机制（Issue #1）

- **分支**：`feat/tui-quit-confirm`
- **关联**：`Closes #1`
- **根因定位**：
  - `internal/tui/menu.go` 中按下 `q` 或 `Esc` 立即返回 `tea.Quit`，容易误触退出。
- **拟改动文件**：
  - `internal/tui/menu.go`
  - `internal/tui/tui_test.go`
- **实现规格**：
  1. 在 `MenuModel` 中新增状态字段 `confirmQuit bool`。
  2. 在主菜单常规状态下按 `q` 或 `Esc`：不直接 `tea.Quit`，而是设置 `confirmQuit = true`，在底部渲染内联确认提示（如 `Confirm quit? [y/Enter] Yes  [n/Esc] Cancel`；PR 4 再统一汉化）。
  3. 在 `confirmQuit == true` 状态下：
     - 按 `y` / `Y` / `Enter`：确认退出，执行 `tea.Quit`。
     - 按 `n` / `N` / `Esc` / 其他非确认键：取消退出，恢复 `confirmQuit = false`。
  4. **强制退出通道**：任意视图下按 `Ctrl+C` 保持立即退出，不阻塞用户紧急中断。
  5. **子视图行为区分**：子视图（`Checklist`、`Picker`、`SpaceTree`）按 `Esc` 的语义是“返回上一级/取消当前操作”，不需要弹窗确认，避免操作繁琐。
- **验收标准**：
  - [ ] 主菜单按一次 `q` 或 `Esc` 弹出确认提示，程序不退出。
  - [ ] 确认态下按 `n` 或 `Esc` 返回主菜单；按 `y` 或 `Enter` 正常退出。
  - [ ] 任意界面按 `Ctrl+C` 立即退出。
  - [ ] 新增 `MenuModel` 退出确认状态机单元测试，`make test && make build` 通过。

---

## PR 3：按文件大小排序与排序切换（Issue #3）

- **分支**：`feat/sort-by-size`
- **关联**：`Closes #3`
- **根因定位**：
  - `internal/macos/apps.go` 的 `DiscoverApps` 按名称字母排序，`internal/uninstall/uninstall.go` 的 `ListInstalledApps` 计算体积后未按体积重排，导致 `PickerModel` 默认按字母表展示。
  - `SpaceTreeModel` 虽默认按体积降序，但用户无法切换为按名称排序。
- **拟改动文件**：
  - `internal/uninstall/uninstall.go`
  - `internal/tui/picker.go`
  - `internal/tui/space_tree.go`
  - `internal/tui/tui_test.go`
- **实现规格**：
  1. 定义统一的排序模式（如 `SortBySizeDesc` 默认、`SortByNameAsc`）。
  2. **`PickerModel`（应用选择器）**：
     - 默认按体积降序排列（体积相同按名称升序稳定排序）。
     - 绑定 `Ctrl+S`（或 `Tab`，避免与输入字母搜索冲突）在“体积降序 / 名称升序”之间切换，过滤搜索结果同步遵循当前排序模式。
     - 标题栏或底部帮助栏明确显示当前排序状态（如 `Sort: Size ↓ (Ctrl+S)`）。
  3. **`SpaceTreeModel`（空间浏览器）**：
     - 保持默认按体积降序。
     - 绑定 `s` 键在“体积降序 / 名称升序”之间切换，并实时重排当前目录条目，状态栏显示当前排序模式。
- **验收标准**：
  - [ ] `mdr uninstall` 打开应用列表时，默认按体积从大到小排列。
  - [ ] 在 `PickerModel` 中按 `Ctrl+S` 可切换体积/名称排序，且不影响关键词搜索输入。
  - [ ] 在 `SpaceTreeModel` 中按 `s` 可切换体积/名称排序，进入/返回目录后保持所选排序模式。
  - [ ] 单元测试覆盖排序稳定性与切换逻辑，`make test && make build` 通过。

---

## PR 4：界面与 CLI 文案汉化（Issue #4）

- **分支**：`feat/zh-cn-localization`
- **关联**：`Closes #4`
- **根因定位**：
  - `internal/tui/*.go`、`internal/ui/render.go`、`cmd/macdr/*.go` 中的提示、菜单、表格表头与帮助文案全部硬编码为英文。
- **拟改动文件**：
  - `internal/tui/menu.go`、`space_tree.go`、`checklist.go`、`picker.go`、`tui.go`
  - `internal/ui/render.go`
  - `cmd/macdr/*.go`
  - 对应测试文件（`internal/ui/render_test.go`、`internal/tui/tui_test.go` 等）
- **实现规格**：
  1. **全量汉化面向用户的可读文案**：
     - TUI 主菜单项、副标题、快捷键提示、退出确认提示、排序状态提示。
     - `space`、`doctor`、`clean`、`uninstall`、`config` 的终端表格表头、摘要信息、交互确认提示（HITL）与帮助文档。
  2. **严格守住契约红线**：
     - `--json` 输出的 `Envelope` 及所有 `data` JSON 字段名、状态枚举值（如 `PASS`/`WARN`/`FAIL`/`SKIP` 等机器可读字段）**保持英文不变**，不破坏外部脚本解析。
     - 命令行子命令与标志名（`space`、`doctor`、`clean`、`uninstall`、`--dry-run`、`--json`、`--purge` 等）保持英文不变。
  3. **中文终端宽度兼容**：
     - 使用 LipGloss / `runewidth` 友好方式处理中英文混排对齐，避免表格列错位或截断乱码。
- **验收标准**：
  - [ ] 交互式主菜单及 4 个 TUI 视图全部为清晰、自然的简体中文，无中英混杂的半成品文案。
  - [ ] `mdr --help` 及各子命令 `--help` 输出中文说明。
  - [ ] 所有 `--json` 输出结构与字段名与改造前完全一致。
  - [ ] 人工在真实 macOS 终端核对表格对齐与中文显示效果；`make test && make build` 全部通过。