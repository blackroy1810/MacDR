package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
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
		return "Name ↑"
	}
	return "Size ↓"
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
	return RunMainMenuWithQuitConfirm(dryRun, false)
}

// RunMainMenuWithQuitConfirm launches the interactive main menu, optionally starting
// with the inline quit confirmation prompt active (e.g. after Ctrl+C in a sub-view).
func RunMainMenuWithQuitConfirm(dryRun, confirmQuit bool) (MenuAction, error) {
	if !IsTTY(os.Stdin) || !IsTTY(os.Stdout) {
		return ActionQuit, fmt.Errorf("interactive menu requires a TTY")
	}
	m := NewMenuModel(dryRun)
	m.ConfirmQuit = confirmQuit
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

// RunChecklist launches an interactive scrollable checklist and returns the updated items,
// whether the user confirmed (Enter), and any error.
func RunChecklist(title, subtitle string, items []ChecklistItem) ([]ChecklistItem, bool, error) {
	if !IsTTY(os.Stdin) || !IsTTY(os.Stdout) {
		return items, false, fmt.Errorf("interactive checklist requires a TTY")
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
	if !IsTTY(os.Stdin) || !IsTTY(os.Stdout) {
		return nil, fmt.Errorf("interactive app picker requires a TTY")
	}
	m := NewPickerModel(apps)
	p := tea.NewProgram(m, tea.WithAltScreen())
	final, err := p.Run()
	if err != nil {
		return nil, err
	}
	if fm, ok := final.(PickerModel); ok {
		if fm.Interrupted {
			return nil, ErrInterrupted
		}
		return fm.Selected, nil
	}
	return nil, nil
}

// RunSpaceTree launches the interactive APFS disk space explorer.
func RunSpaceTree(ctx context.Context, rep space.Report, rootDir string, scanFn ScanDirFn) error {
	if !IsTTY(os.Stdin) || !IsTTY(os.Stdout) {
		return fmt.Errorf("interactive space explorer requires a TTY")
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
