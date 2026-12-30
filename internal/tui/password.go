package tui

import (
	"errors"
	"fmt"
	"os"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"macdr/internal/macos"
)

// PasswordValidator verifies a user-supplied administrator password slice.
// Callers receive a transient slice that is cleared immediately after return.
type PasswordValidator func(password []byte) error

const (
	defaultMaxPasswordAttempts = 3
	maxDisplayedSudoItems      = 8
)

type passwordValidatedMsg struct {
	err error
}

// PasswordModel is an alt-screen masked password prompt for in-app sudo authentication.
type PasswordModel struct {
	Title         string
	Items         []string
	Attempts      int
	MaxAttempts   int
	ErrMsg        string
	Validating    bool
	Authenticated bool
	Canceled      bool
	Interrupted   bool
	ConfirmQuit   bool
	input         []rune
	validator     PasswordValidator
}

// NewPasswordModel creates a masked password prompt listing items requiring elevation.
func NewPasswordModel(title string, items []string, validator PasswordValidator) PasswordModel {
	copied := make([]string, len(items))
	copy(copied, items)
	return PasswordModel{
		Title:       title,
		Items:       copied,
		MaxAttempts: defaultMaxPasswordAttempts,
		validator:   validator,
	}
}

func (m *PasswordModel) clearInput() {
	for i := range m.input {
		m.input[i] = 0
	}
	m.input = nil
}

func (m PasswordModel) Init() tea.Cmd { return nil }

func (m PasswordModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case passwordValidatedMsg:
		m.Validating = false
		if msg.err == nil {
			m.Authenticated = true
			return m, tea.Quit
		}
		if errors.Is(msg.err, macos.ErrSudoTicketNotCached) {
			m.ErrMsg = "系统 sudoers 未启用凭据缓存（timestamp_timeout=0），请在终端使用 sudo mdr 运行"
			m.Attempts = m.MaxAttempts
			return m, nil
		}
		m.Attempts++
		if m.Attempts >= m.MaxAttempts {
			m.Canceled = true
			m.ErrMsg = "密码连续错误次数过多，已取消提权操作"
			return m, tea.Quit
		}
		m.ErrMsg = fmt.Sprintf("密码错误，请重试（剩余 %d 次）", m.MaxAttempts-m.Attempts)
		return m, nil
	case tea.KeyMsg:
		if m.ConfirmQuit {
			switch msg.String() {
			case "y", "Y", "enter":
				m.clearInput()
				m.Canceled = true
				m.Interrupted = true
				return m, tea.Quit
			default:
				m.ConfirmQuit = false
				return m, nil
			}
		}
		if m.Validating {
			if msg.Type == tea.KeyCtrlC {
				m.ConfirmQuit = true
			}
			return m, nil
		}
		switch msg.Type {
		case tea.KeyCtrlC:
			m.ConfirmQuit = true
			return m, nil
		case tea.KeyEsc, tea.KeyLeft:
			m.clearInput()
			m.Canceled = true
			return m, tea.Quit
		case tea.KeyBackspace, tea.KeyCtrlH:
			if len(m.input) > 0 {
				m.input[len(m.input)-1] = 0
				m.input = m.input[:len(m.input)-1]
				m.ErrMsg = ""
			}
		case tea.KeyEnter:
			if m.Attempts >= m.MaxAttempts {
				m.clearInput()
				m.Canceled = true
				return m, tea.Quit
			}
			if len(m.input) == 0 {
				m.ErrMsg = "请输入密码"
				return m, nil
			}
			pw := []byte(string(m.input))
			m.clearInput()
			if m.validator == nil {
				clear(pw)
				m.Authenticated = true
				return m, tea.Quit
			}
			m.Validating = true
			m.ErrMsg = ""
			v := m.validator
			return m, func() tea.Msg {
				defer clear(pw)
				return passwordValidatedMsg{err: v(pw)}
			}
		case tea.KeyRunes:
			if m.Attempts < m.MaxAttempts {
				m.input = append(m.input, msg.Runes...)
				m.ErrMsg = ""
			}
		case tea.KeySpace:
			if m.Attempts < m.MaxAttempts {
				m.input = append(m.input, ' ')
				m.ErrMsg = ""
			}
		}
	}
	return m, nil
}

func (m PasswordModel) View() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render(m.Title) + "\n\n")
	if len(m.Items) > 0 {
		b.WriteString(subtitleStyle.Render("以下操作需要管理员权限：") + "\n")
		limit := len(m.Items)
		if limit > maxDisplayedSudoItems {
			limit = maxDisplayedSudoItems
		}
		for i := 0; i < limit; i++ {
			b.WriteString("  • " + m.Items[i] + "\n")
		}
		if len(m.Items) > maxDisplayedSudoItems {
			b.WriteString(subtitleStyle.Render(fmt.Sprintf("  ... 等共 %d 项", len(m.Items))) + "\n")
		}
		b.WriteString("\n")
	}

	if m.Validating {
		b.WriteString(warnStyle.Render("正在验证管理员密码...") + "\n")
	} else {
		b.WriteString(fmt.Sprintf("请输入当前 macOS 账户密码: %s_\n", strings.Repeat("•", len(m.input))))
	}
	if m.ErrMsg != "" {
		b.WriteString(lockedStyle.Render(m.ErrMsg) + "\n")
	}
	if m.ConfirmQuit {
		b.WriteString("\n" + warnStyle.Render("确认退出？ [y/回车] 退出  [n/Esc] 取消") + "\n")
	} else {
		b.WriteString("\n" + helpStyle.Render("回车: 验证并继续 • Esc/←: 取消返回 • Ctrl+C: 退出") + "\n")
	}
	return b.String()
}

// RunPasswordPrompt launches the masked in-app sudo password prompt on a real TTY.
func RunPasswordPrompt(title string, items []string, validator PasswordValidator) (bool, error) {
	if !IsTTY(os.Stdin) || !IsTTY(os.Stdout) {
		return false, fmt.Errorf("密码输入需要交互式 TTY 终端")
	}
	m := NewPasswordModel(title, items, validator)
	p := tea.NewProgram(m, tea.WithAltScreen())
	final, err := p.Run()
	if err != nil {
		return false, err
	}
	if fm, ok := final.(PasswordModel); ok {
		if fm.Interrupted {
			return false, ErrInterrupted
		}
		if fm.Authenticated {
			return true, nil
		}
		if fm.ErrMsg != "" {
			return false, errors.New(fm.ErrMsg)
		}
	}
	return false, ErrCanceled
}
