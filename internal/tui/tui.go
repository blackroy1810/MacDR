package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"unsafe"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"macdr/internal/macos"
	"macdr/internal/space"
)

var (
	titleStyle    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("39"))
	subtitleStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
	cursorStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("212"))
	selectedStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("42"))
	lockedStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("196"))
	warnStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	barFillStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("39"))
	barEmptyStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("238"))
	helpStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("244"))
)

// ErrInterrupted is returned when the user presses Ctrl+C inside a sub-view
// to request an immediate process exit instead of returning to the main menu.
var ErrInterrupted = errors.New("interrupted")

// ErrReturnToMenu is returned when the user presses q or Esc inside a nested
// sub-view to jump straight back to the main menu.
var ErrReturnToMenu = errors.New("return to main menu")

// SortMode controls item ordering in interactive list views.
type SortMode int

const (
	SortBySizeDesc SortMode = iota
	SortByNameAsc
)

// Label returns a concise display label for the sort mode.
func (s SortMode) Label() string {
	if s == SortByNameAsc {
		return "名称 ↑"
	}
	return "体积 ↓"
}

// padRightWidth pads s with ASCII spaces until its terminal display width reaches width.
func padRightWidth(s string, width int) string {
	w := lipgloss.Width(s)
	if w >= width {
		return s
	}
	return s + strings.Repeat(" ", width-w)
}

// Toggle switches between SortBySizeDesc and SortByNameAsc.
func (s SortMode) Toggle() SortMode {
	if s == SortByNameAsc {
		return SortBySizeDesc
	}
	return SortByNameAsc
}

// IsTTY reports whether f refers to a real interactive terminal (rejecting /dev/null and pipes).
func IsTTY(f *os.File) bool {
	if f == nil {
		return false
	}
	var termios syscall.Termios
	_, _, errno := syscall.Syscall6(
		syscall.SYS_IOCTL,
		f.Fd(),
		uintptr(syscall.TIOCGETA),
		uintptr(unsafe.Pointer(&termios)),
		0, 0, 0,
	)
	return errno == 0
}

// RunMainMenu launches the interactive main menu and returns the chosen action.
func RunMainMenu(dryRun bool) (MenuAction, error) {
	return RunMainMenuWithSelection(dryRun, ActionQuit)
}

// RunMainMenuWithSelection launches the interactive main menu with the cursor
// initially positioned on initial if present.
func RunMainMenuWithSelection(dryRun bool, initial MenuAction) (MenuAction, error) {
	if !IsTTY(os.Stdin) || !IsTTY(os.Stdout) {
		return ActionQuit, fmt.Errorf("交互式主菜单需要 TTY 终端")
	}
	m := NewMenuModelWithSelection(dryRun, initial)
	p := tea.NewProgram(m, tea.WithAltScreen())
	final, err := p.Run()
	if err != nil {
		return ActionQuit, err
	}
	if fm, ok := final.(MenuModel); ok {
		return fm.Choice, nil
	}
	return ActionQuit, nil
}

// pageMove advances cursor and viewport offset by dir * pageSize, keeping both clamped
// and ensuring cursor remains visible within [offset, offset+pageSize-1].
func pageMove(cursor, offset, total, pageSize, dir int) (int, int) {
	if total <= 0 {
		return 0, 0
	}
	if pageSize <= 0 {
		pageSize = 14
	}
	maxOffset := total - pageSize
	if maxOffset < 0 {
		maxOffset = 0
	}
	cursor += dir * pageSize
	if cursor < 0 {
		cursor = 0
	}
	if cursor >= total {
		cursor = total - 1
	}
	offset += dir * pageSize
	if offset < 0 {
		offset = 0
	}
	if offset > maxOffset {
		offset = maxOffset
	}
	if cursor < offset {
		offset = cursor
	}
	if cursor >= offset+pageSize {
		offset = cursor - pageSize + 1
	}
	return cursor, offset
}

// RunChecklist launches an interactive scrollable checklist and returns the updated items,
// whether the user confirmed (Enter), and any error.
func RunChecklist(title, subtitle string, items []ChecklistItem) ([]ChecklistItem, bool, error) {
	if !IsTTY(os.Stdin) || !IsTTY(os.Stdout) {
		return items, false, fmt.Errorf("交互式勾选项需要 TTY 终端")
	}
	m := NewChecklistModel(title, subtitle, items)
	p := tea.NewProgram(m, tea.WithAltScreen())
	final, err := p.Run()
	if err != nil {
		return items, false, err
	}
	if fm, ok := final.(ChecklistModel); ok {
		if fm.Interrupted {
			return items, false, ErrInterrupted
		}
		if fm.ReturnToMenu {
			return items, false, ErrReturnToMenu
		}
		if fm.Confirmed && !fm.Canceled {
			return fm.Items, true, nil
		}
		return fm.Items, false, nil
	}
	return items, false, nil
}

// RunAppPicker launches the searchable application picker and returns the selected AppBundle (or nil if canceled).
func RunAppPicker(apps []macos.AppBundle) (*macos.AppBundle, error) {
	sel, _, err := RunAppPickerWithState(apps, PickerState{})
	return sel, err
}

// RunAppPickerWithState launches the searchable application picker restoring state
// and returns the selected AppBundle plus the picker state for restoring on return.
func RunAppPickerWithState(apps []macos.AppBundle, state PickerState) (*macos.AppBundle, PickerState, error) {
	if !IsTTY(os.Stdin) || !IsTTY(os.Stdout) {
		return nil, state, fmt.Errorf("交互式应用选择器需要 TTY 终端")
	}
	m := NewPickerModelWithState(apps, state)
	p := tea.NewProgram(m, tea.WithAltScreen())
	final, err := p.Run()
	if err != nil {
		return nil, state, err
	}
	if fm, ok := final.(PickerModel); ok {
		if fm.Interrupted {
			return nil, fm.State(), ErrInterrupted
		}
		return fm.Selected, fm.State(), nil
	}
	return nil, state, nil
}

// RunSpaceTree launches the interactive APFS disk space explorer.
func RunSpaceTree(ctx context.Context, rep space.Report, rootDir string, scanFn ScanDirFn) error {
	if !IsTTY(os.Stdin) || !IsTTY(os.Stdout) {
		return fmt.Errorf("交互式空间浏览器需要 TTY 终端")
	}
	m := NewSpaceTreeModel(ctx, rep, rootDir, scanFn)
	p := tea.NewProgram(m, tea.WithAltScreen())
	final, err := p.Run()
	if err != nil {
		return err
	}
	if fm, ok := final.(SpaceTreeModel); ok && fm.Interrupted {
		return ErrInterrupted
	}
	return nil
}
