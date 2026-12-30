package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// MenuAction identifies the workflow selected from the main interactive menu.
type MenuAction int

const (
	ActionQuit MenuAction = iota
	ActionDoctor
	ActionSpace
	ActionClean
	ActionUninstall
	ActionOrphans
)

type menuEntry struct {
	action MenuAction
	label  string
	desc   string
}

var defaultMenuEntries = []menuEntry{
	{ActionDoctor, "基线体检", "检查 6 项 macOS 系统基线（遥测、Time Machine、Spotlight、电源、PIM、杂项）"},
	{ActionSpace, "空间分析", "查看 APFS 四维容量、SSD 健康、本地快照并交互式浏览目录"},
	{ActionClean, "分级清理", "预览并清理包管理器、AI/桌面缓存及陈旧项目构建产物"},
	{ActionUninstall, "应用卸载", "五信号深度卸载，支持 TeamID 与共享依赖双重保护"},
	{ActionOrphans, "孤儿残留", "扫描 ~/Library 中已卸载应用的残留文件"},
}

const menuLogoMinWidth = 56

var (
	logoTop        = lipgloss.NewStyle().Foreground(lipgloss.Color("45"))
	logoTopWhiteBg = lipgloss.NewStyle().Foreground(lipgloss.Color("45")).Background(lipgloss.Color("255"))
	logoTopDarkBg  = lipgloss.NewStyle().Foreground(lipgloss.Color("45")).Background(lipgloss.Color("235"))
	logoMid        = lipgloss.NewStyle().Foreground(lipgloss.Color("39"))
	logoMidDarkBg  = lipgloss.NewStyle().Foreground(lipgloss.Color("39")).Background(lipgloss.Color("235"))
	logoMidWhiteBg = lipgloss.NewStyle().Foreground(lipgloss.Color("39")).Background(lipgloss.Color("255"))
	logoBot        = lipgloss.NewStyle().Foreground(lipgloss.Color("33"))
	logoBotWhiteBg = lipgloss.NewStyle().Foreground(lipgloss.Color("33")).Background(lipgloss.Color("255"))
)

// MenuModel is the BubbleTea model for the root interactive command menu.
type MenuModel struct {
	DryRun      bool
	Cursor      int
	Width       int
	Choice      MenuAction
	Quitted     bool
	ConfirmQuit bool
	entries     []menuEntry
}

// NewMenuModel constructs the root menu model.
func NewMenuModel(dryRun bool) MenuModel {
	return MenuModel{
		DryRun:  dryRun,
		entries: defaultMenuEntries,
		Choice:  ActionQuit,
	}
}

// NewMenuModelWithSelection constructs the root menu model with the cursor
// positioned on initial if it matches a menu entry.
func NewMenuModelWithSelection(dryRun bool, initial MenuAction) MenuModel {
	m := NewMenuModel(dryRun)
	for i, e := range m.entries {
		if e.action == initial {
			m.Cursor = i
			break
		}
	}
	return m
}

func (m MenuModel) Init() tea.Cmd { return nil }

func (m MenuModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if ws, ok := msg.(tea.WindowSizeMsg); ok {
		m.Width = ws.Width
		return m, nil
	}
	if km, ok := msg.(tea.KeyMsg); ok {
		if m.ConfirmQuit {
			switch km.String() {
			case "y", "Y", "enter":
				m.Choice = ActionQuit
				m.Quitted = true
				return m, tea.Quit
			default:
				m.ConfirmQuit = false
				return m, nil
			}
		}
		switch km.String() {
		case "up", "k":
			if m.Cursor > 0 {
				m.Cursor--
			}
		case "down", "j":
			if m.Cursor < len(m.entries)-1 {
				m.Cursor++
			}
		case "enter":
			if m.Cursor >= 0 && m.Cursor < len(m.entries) {
				m.Choice = m.entries[m.Cursor].action
			}
			return m, tea.Quit
		case "q", "esc", "ctrl+c":
			m.ConfirmQuit = true
			return m, nil
		}
	}
	return m, nil
}

func renderMenuBanner(dryRun bool, width int) string {
	title := titleStyle.Render("macdr") + " · macOS 工作站维护"
	subtitle := subtitleStyle.Render("APFS · 基线 · 清理 · 卸载")
	if width > 0 && width < menuLogoMinWidth {
		if dryRun {
			title += " " + warnStyle.Render("[仅预览]")
		}
		return title + "\n" + subtitle
	}
	if dryRun {
		title += "  " + warnStyle.Render("[仅预览]")
	}
	lines := []string{
		logoTop.Render("▀▄▄█") + logoTopWhiteBg.Render("▀") + logoTopDarkBg.Render("▀▀") + logoTop.Render("█    ▄▄ "),
		logoMid.Render(" ███") + logoMidDarkBg.Render("▄▄▄") + logoMid.Render("▀") + logoMidWhiteBg.Render("▀") + logoMid.Render("▀") + logoMidWhiteBg.Render("▀") + logoMid.Render("▀") + logoMidWhiteBg.Render("▀") + logoMid.Render("▀") + logoMidWhiteBg.Render("▀") + "   " + title,
		logoMid.Render(" ████          ") + "   " + subtitle,
		logoBot.Render(" ▀███▄▄") + logoBotWhiteBg.Render("▄") + logoBot.Render("▄") + logoBotWhiteBg.Render("▄") + logoBot.Render("▄") + logoBotWhiteBg.Render("▄") + logoBot.Render("▄") + logoBotWhiteBg.Render("▄") + logoBot.Render(" "),
		logoBot.Render("   ▀▀▀▀▀▀▀▀▀▀  "),
	}
	return strings.Join(lines, "\n")
}

func (m MenuModel) View() string {
	var b strings.Builder
	b.WriteString(renderMenuBanner(m.DryRun, m.Width) + "\n\n")

	for i, e := range m.entries {
		prefix := "  "
		label := e.label
		if i == m.Cursor {
			prefix = cursorStyle.Render("▸ ")
			label = cursorStyle.Render(e.label)
		}
		b.WriteString(prefix + label + "\n")
		b.WriteString("    " + subtitleStyle.Render(e.desc) + "\n")
	}

	if m.ConfirmQuit {
		b.WriteString("\n" + warnStyle.Render("确认退出？ [y/回车] 退出  [n/Esc] 取消") + "\n")
	} else {
		b.WriteString("\n" + helpStyle.Render("↑/↓ 或 j/k: 移动 • 回车: 进入 • q/Esc/Ctrl+C: 退出") + "\n")
	}
	return b.String()
}
