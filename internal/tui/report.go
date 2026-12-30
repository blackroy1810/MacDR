package tui

import (
	"fmt"
	"os"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

const defaultReportHeight = 16

// ReportModel is an alt-screen scrollable viewer for rendered reports.
// When ConfirmPrompt is non-empty, it operates in single-key y/n confirmation
// mode (y/Y confirms; n/N/Esc/←/Backspace/q/Enter cancels back to the parent).
type ReportModel struct {
	Title         string
	Content       string
	ConfirmPrompt string
	Offset        int
	Height        int
	Width         int
	TermHeight    int
	Confirmed     bool
	Canceled      bool
	Done          bool
	Interrupted   bool
	ConfirmQuit   bool
	lines         []string
}

// NewReportModel constructs a scrollable alt-screen report model.
func NewReportModel(title, content, confirmPrompt string) ReportModel {
	trimmed := strings.Trim(content, "\n")
	m := ReportModel{
		Title:         title,
		Content:       trimmed,
		ConfirmPrompt: confirmPrompt,
		Height:        defaultReportHeight,
	}
	m.rewrap()
	return m
}

func (m *ReportModel) rewrap() {
	if m.Content == "" {
		m.lines = nil
		m.Offset = 0
		return
	}
	rendered := m.Content
	if m.Width > 4 {
		rendered = lipgloss.NewStyle().Width(m.Width - 2).Render(m.Content)
	}
	raw := strings.Split(rendered, "\n")
	for i := range raw {
		raw[i] = strings.TrimRight(raw[i], " ")
	}
	m.lines = raw
	if maxOff := m.maxOffset(); m.Offset > maxOff {
		m.Offset = maxOff
	}
	if m.Offset < 0 {
		m.Offset = 0
	}
}

func (m ReportModel) visibleHeight() int {
	if m.Height <= 0 {
		return defaultReportHeight
	}
	return m.Height
}

func (m ReportModel) maxOffset() int {
	maxOff := len(m.lines) - m.visibleHeight()
	if maxOff < 0 {
		return 0
	}
	return maxOff
}

func (m *ReportModel) scroll(delta int) {
	m.Offset += delta
	if maxOff := m.maxOffset(); m.Offset > maxOff {
		m.Offset = maxOff
	}
	if m.Offset < 0 {
		m.Offset = 0
	}
}

func (m ReportModel) Init() tea.Cmd { return nil }

func (m ReportModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.Width = msg.Width
		m.TermHeight = msg.Height
		reserved := 6
		if m.ConfirmPrompt != "" {
			reserved = 7
		}
		h := msg.Height - reserved
		if h < 4 {
			h = 4
		}
		m.Height = h
		m.rewrap()
		return m, tea.ClearScreen
	case tea.KeyMsg:
		if m.ConfirmQuit {
			switch msg.String() {
			case "y", "Y", "enter":
				m.Done = true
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
			m.scroll(-1)
		case "down", "j":
			m.scroll(1)
		case "pgdown", "ctrl+d":
			m.scroll(m.visibleHeight())
		case "pgup", "ctrl+u":
			m.scroll(-m.visibleHeight())
		case "g", "home":
			m.Offset = 0
		case "G", "end":
			m.Offset = m.maxOffset()
		case "ctrl+c":
			m.ConfirmQuit = true
			return m, nil
		default:
			if m.ConfirmPrompt != "" {
				switch msg.String() {
				case "y", "Y":
					m.Confirmed = true
					m.Done = true
					return m, tea.Quit
				case "n", "N", "esc", "left", "backspace", "q", "enter":
					m.Canceled = true
					m.Done = true
					return m, tea.Quit
				}
			} else {
				switch msg.String() {
				case "enter", "esc", "left", "backspace", "q", " ":
					m.Done = true
					return m, tea.Quit
				}
			}
		}
	}
	return m, nil
}

func (m ReportModel) View() string {
	var b strings.Builder
	if m.Title != "" {
		b.WriteString(titleStyle.Render(m.Title) + "\n\n")
	}

	page := m.visibleHeight()
	end := m.Offset + page
	if end > len(m.lines) {
		end = len(m.lines)
	}
	if len(m.lines) > 0 && m.Offset < end {
		for _, line := range m.lines[m.Offset:end] {
			b.WriteString(line + "\n")
		}
	}
	if len(m.lines) > page {
		b.WriteString("\n" + subtitleStyle.Render(fmt.Sprintf("第 %d–%d 行，共 %d 行  •  ↑/↓ 或 PgUp/PgDn (Fn+↑/↓) 滚动", m.Offset+1, end, len(m.lines))) + "\n")
	}

	if m.ConfirmQuit {
		b.WriteString("\n" + warnStyle.Render("确认退出？ [y/回车] 退出  [n/Esc] 取消") + "\n")
	} else if m.ConfirmPrompt != "" {
		b.WriteString("\n" + fmt.Sprintf("%s %s\n", m.ConfirmPrompt, helpStyle.Render("[y] 确认执行  [n/Esc/←] 返回主菜单 • ↑/↓: 滚动 • Ctrl+C: 退出")))
	} else {
		b.WriteString("\n" + helpStyle.Render("↑/↓ 或 j/k: 滚动 • PgUp/PgDn: 翻页 • 回车/Esc/←/q: 返回主菜单 • Ctrl+C: 退出") + "\n")
	}

	out := b.String()
	if m.TermHeight > 0 {
		nl := strings.Count(out, "\n")
		maxNewlines := m.TermHeight - 1
		if nl < maxNewlines {
			out += strings.Repeat("\n", maxNewlines-nl)
		}
	}
	return out
}

// RunReportViewer shows a rendered report in a clean scrollable alt-screen view.
func RunReportViewer(title, content string) error {
	if !IsTTY(os.Stdin) || !IsTTY(os.Stdout) {
		return nil
	}
	m := NewReportModel(title, content, "")
	p := tea.NewProgram(m, tea.WithAltScreen())
	final, err := p.Run()
	if err != nil {
		return err
	}
	if fm, ok := final.(ReportModel); ok && fm.Interrupted {
		return ErrInterrupted
	}
	return nil
}

// RunReportConfirm shows a rendered report in a scrollable alt-screen view with
// an inline single-key confirmation prompt at the bottom.
func RunReportConfirm(title, content, confirmPrompt string) (bool, error) {
	if !IsTTY(os.Stdin) || !IsTTY(os.Stdout) {
		return false, fmt.Errorf("交互式确认需要 TTY 终端")
	}
	m := NewReportModel(title, content, confirmPrompt)
	p := tea.NewProgram(m, tea.WithAltScreen())
	final, err := p.Run()
	if err != nil {
		return false, err
	}
	if fm, ok := final.(ReportModel); ok {
		if fm.Interrupted {
			return false, ErrInterrupted
		}
		return fm.Confirmed && !fm.Canceled, nil
	}
	return false, nil
}
