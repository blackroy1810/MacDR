package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"macdr/internal/types"
)

const checklistPageSize = 14

// ChecklistItem represents a single selectable or locked row in ChecklistModel.
type ChecklistItem struct {
	ID         string
	Label      string
	Detail     string
	Badge      string
	Bytes      uint64
	Selected   bool
	Locked     bool
	LockReason string
}

// ChecklistModel is a scrollable multi-select BubbleTea checklist that strictly prevents toggling locked items.
type ChecklistModel struct {
	Title     string
	Subtitle  string
	Items     []ChecklistItem
	Cursor    int
	Offset    int
	Confirmed    bool
	Canceled     bool
	ReturnToMenu bool
	Interrupted  bool
	ConfirmQuit  bool
	Height       int
}

// NewChecklistModel creates a checklist model with an initial scrolling viewport.
func NewChecklistModel(title, subtitle string, items []ChecklistItem) ChecklistModel {
	copied := make([]ChecklistItem, len(items))
	copy(copied, items)
	return ChecklistModel{
		Title:    title,
		Subtitle: subtitle,
		Items:    copied,
		Height:   checklistPageSize,
	}
}

func (m ChecklistModel) Init() tea.Cmd { return nil }

func (m ChecklistModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		if msg.Height > 10 {
			m.Height = msg.Height - 8
			if m.Height < 5 {
				m.Height = 5
			}
		}
		m.ensureVisible()
	case tea.KeyMsg:
		if m.ConfirmQuit {
			switch msg.String() {
			case "y", "Y", "enter":
				m.Canceled = true
				m.Interrupted = true
				return m, tea.Quit
			default:
				m.ConfirmQuit = false
				return m, nil
			}
		}
		switch msg.String() {
		case "up", "k":
			if m.Cursor > 0 {
				m.Cursor--
				m.ensureVisible()
			}
		case "down", "j":
			if m.Cursor < len(m.Items)-1 {
				m.Cursor++
				m.ensureVisible()
			}
		case "pgdown", "ctrl+d":
			m.Cursor, m.Offset = pageMove(m.Cursor, m.Offset, len(m.Items), m.Height, 1)
		case "pgup", "ctrl+u":
			m.Cursor, m.Offset = pageMove(m.Cursor, m.Offset, len(m.Items), m.Height, -1)
		case " ":
			if m.Cursor >= 0 && m.Cursor < len(m.Items) {
				if !m.Items[m.Cursor].Locked {
					m.Items[m.Cursor].Selected = !m.Items[m.Cursor].Selected
				}
			}
		case "a":
			// Toggle all unlocked items: if any unlocked item is unselected, select all; else deselect all.
			anyUnselected := false
			for _, it := range m.Items {
				if !it.Locked && !it.Selected {
					anyUnselected = true
					break
				}
			}
			for i := range m.Items {
				if !m.Items[i].Locked {
					m.Items[i].Selected = anyUnselected
				}
			}
		case "enter":
			m.Confirmed = true
			return m, tea.Quit
		case "left", "backspace", "h":
			m.Canceled = true
			return m, tea.Quit
		case "q", "esc":
			m.Canceled = true
			m.ReturnToMenu = true
			return m, tea.Quit
		case "ctrl+c":
			m.ConfirmQuit = true
			return m, nil
		}
	}
	return m, nil
}

func (m *ChecklistModel) ensureVisible() {
	page := m.Height
	if page <= 0 {
		page = checklistPageSize
	}
	if m.Cursor < m.Offset {
		m.Offset = m.Cursor
	}
	if m.Cursor >= m.Offset+page {
		m.Offset = m.Cursor - page + 1
	}
	if m.Offset < 0 {
		m.Offset = 0
	}
}

// SelectedSummary returns the count and total bytes of selected (unlocked) items.
func (m ChecklistModel) SelectedSummary() (count int, total uint64) {
	for _, it := range m.Items {
		if it.Selected && !it.Locked {
			count++
			total += it.Bytes
		}
	}
	return count, total
}

func (m ChecklistModel) View() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render(m.Title) + "\n")
	if m.Subtitle != "" {
		b.WriteString(subtitleStyle.Render(m.Subtitle) + "\n")
	}
	selCount, selBytes := m.SelectedSummary()
	b.WriteString(fmt.Sprintf("已选: %d 项 • %s\n\n", selCount, types.FormatBytesDecimal(selBytes)))

	if len(m.Items) == 0 {
		b.WriteString(subtitleStyle.Render("  (无项目)") + "\n")
	} else {
		page := m.Height
		if page <= 0 {
			page = checklistPageSize
		}
		end := m.Offset + page
		if end > len(m.Items) {
			end = len(m.Items)
		}
		for i := m.Offset; i < end; i++ {
			it := m.Items[i]
			cursor := "  "
			if i == m.Cursor {
				cursor = cursorStyle.Render("▸ ")
			}
			var check string
			switch {
			case it.Locked:
				check = padRightWidth(lockedStyle.Render("[已锁定]"), 8)
			case it.Selected:
				check = padRightWidth(selectedStyle.Render("[x]"), 8)
			default:
				check = padRightWidth("[ ]", 8)
			}
			badge := ""
			if it.Badge != "" {
				disp := localizeChecklistBadge(it.Badge)
				switch it.Badge {
				case "PROTECTED":
					badge = padRightWidth(lockedStyle.Render(disp), 14)
				case "DIRECT", "DIRECT/SUDO":
					badge = padRightWidth(warnStyle.Render(disp), 14)
				default:
					badge = padRightWidth(selectedStyle.Render(disp), 14)
				}
			}
			sizeStr := types.FormatBytesDecimal(it.Bytes)
			line := fmt.Sprintf("%s%s %s %10s  %s", cursor, check, badge, sizeStr, it.Label)
			b.WriteString(line + "\n")
			if it.Locked && it.LockReason != "" {
				b.WriteString("              " + lockedStyle.Render("🔒 "+it.LockReason) + "\n")
			} else if it.Detail != "" && i == m.Cursor {
				b.WriteString("              " + subtitleStyle.Render(it.Detail) + "\n")
			}
		}
		if len(m.Items) > page {
			b.WriteString(subtitleStyle.Render(fmt.Sprintf("\n第 %d–%d 项，共 %d 项  •  PgUp/PgDn (Fn+↑/↓) 或 Ctrl+U/D: 翻页", m.Offset+1, end, len(m.Items))) + "\n")
		}
	}

	if m.ConfirmQuit {
		b.WriteString("\n" + warnStyle.Render("确认退出？ [y/回车] 退出  [n/Esc] 取消") + "\n")
	} else {
		b.WriteString("\n" + helpStyle.Render("↑/↓ 或 j/k: 移动 • 空格: 勾选 • a: 全选/取消 • 回车: 确认 • ←/Backspace: 返回上级 • q/Esc: 主菜单 • Ctrl+C: 退出") + "\n")
	}
	return b.String()
}

func localizeChecklistBadge(raw string) string {
	switch raw {
	case "TRASH":
		return "[废纸篓]"
	case "TRASH/SUDO":
		return "[废纸篓/SUDO]"
	case "DIRECT":
		return "[直删]"
	case "DIRECT/SUDO":
		return "[直删/SUDO]"
	case "BREW":
		return "[BREW]"
	case "BREW/SUDO":
		return "[BREW/SUDO]"
	case "PROTECTED":
		return "[已保护]"
	default:
		return "[" + raw + "]"
	}
}
