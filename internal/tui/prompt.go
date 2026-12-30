package tui

import (
	"fmt"
	"io"
	"os"

	tea "github.com/charmbracelet/bubbletea"
)

// ConfirmModel is an inline (non-alt-screen) single-key y/n confirmation prompt.
type ConfirmModel struct {
	Prompt      string
	Confirmed   bool
	Canceled    bool
	Interrupted bool
	ConfirmQuit bool
}

// NewConfirmModel constructs an inline single-key confirmation prompt.
func NewConfirmModel(prompt string) ConfirmModel {
	return ConfirmModel{Prompt: prompt}
}

func (m ConfirmModel) Init() tea.Cmd { return nil }

func (m ConfirmModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if km, ok := msg.(tea.KeyMsg); ok {
		if m.ConfirmQuit {
			switch km.String() {
			case "y", "Y", "enter":
				m.Canceled = true
				m.Interrupted = true
				return m, tea.Quit
			default:
				m.ConfirmQuit = false
				return m, nil
			}
		}
		switch km.String() {
		case "y", "Y":
			m.Confirmed = true
			return m, tea.Quit
		case "n", "N", "esc", "left", "backspace", "q", "enter":
			m.Canceled = true
			return m, tea.Quit
		case "ctrl+c":
			m.ConfirmQuit = true
			return m, nil
		}
	}
	return m, nil
}

func (m ConfirmModel) View() string {
	if m.Confirmed || m.Canceled {
		return ""
	}
	if m.ConfirmQuit {
		return warnStyle.Render("确认退出？ [y/回车] 退出  [n/Esc] 取消")
	}
	return fmt.Sprintf("%s %s", m.Prompt, helpStyle.Render("[y] 确认  [n/Esc/←] 返回上级"))
}

// RunConfirm runs an inline single-key confirmation prompt without entering alt-screen
// so previously rendered output stays visible above the prompt.
func RunConfirm(prompt string, out io.Writer) (bool, error) {
	if out == nil {
		out = os.Stderr
	}
	if !IsTTY(os.Stdin) {
		return false, fmt.Errorf("交互式确认需要 TTY 终端")
	}
	if f, ok := out.(*os.File); ok {
		if !IsTTY(f) {
			return false, fmt.Errorf("交互式确认需要 TTY 终端")
		}
	} else if !IsTTY(os.Stdout) {
		return false, fmt.Errorf("交互式确认需要 TTY 终端")
	}
	p := tea.NewProgram(NewConfirmModel(prompt), tea.WithOutput(out))
	final, err := p.Run()
	if err != nil {
		return false, err
	}
	if fm, ok := final.(ConfirmModel); ok {
		if fm.Interrupted {
			return false, ErrInterrupted
		}
		return fm.Confirmed && !fm.Canceled, nil
	}
	return false, nil
}

// ReturnPromptModel is an inline (non-alt-screen) prompt that waits for a single
// navigation key to return to the main menu, with in-place Ctrl+C exit confirmation.
type ReturnPromptModel struct {
	Done        bool
	Interrupted bool
	ConfirmQuit bool
}

// NewReturnPromptModel constructs an inline return-to-menu prompt.
func NewReturnPromptModel() ReturnPromptModel {
	return ReturnPromptModel{}
}

func (m ReturnPromptModel) Init() tea.Cmd { return nil }

func (m ReturnPromptModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if km, ok := msg.(tea.KeyMsg); ok {
		if m.ConfirmQuit {
			switch km.String() {
			case "y", "Y", "enter":
				m.Done = true
				m.Interrupted = true
				return m, tea.Quit
			default:
				m.ConfirmQuit = false
				return m, nil
			}
		}
		switch km.String() {
		case "enter", "esc", "left", "backspace", "q", " ":
			m.Done = true
			return m, tea.Quit
		case "ctrl+c":
			m.ConfirmQuit = true
			return m, nil
		}
	}
	return m, nil
}

func (m ReturnPromptModel) View() string {
	if m.Done {
		return ""
	}
	if m.ConfirmQuit {
		return "\n" + warnStyle.Render("确认退出？ [y/回车] 退出  [n/Esc] 取消")
	}
	return "\n" + helpStyle.Render("按 回车 / Esc / ← / q 返回主菜单（Ctrl+C 退出）")
}

// RunWaitReturn waits inline for a single return key without entering alt-screen.
func RunWaitReturn(out io.Writer) error {
	if out == nil {
		out = os.Stderr
	}
	if !IsTTY(os.Stdin) {
		return nil
	}
	if f, ok := out.(*os.File); ok && !IsTTY(f) {
		return nil
	}
	p := tea.NewProgram(NewReturnPromptModel(), tea.WithOutput(out))
	final, err := p.Run()
	if err != nil {
		return err
	}
	if fm, ok := final.(ReturnPromptModel); ok && fm.Interrupted {
		return ErrInterrupted
	}
	return nil
}
