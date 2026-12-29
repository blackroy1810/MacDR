package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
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
	{ActionDoctor, "Baseline Doctor", "Audit 6 macOS baselines (telemetry, Time Machine, Spotlight, power, PIM, misc)"},
	{ActionSpace, "Space Explorer", "Inspect APFS 4-metric ledger, SMART health, snapshots & browse directories"},
	{ActionClean, "Tiered Cleanup", "Preview and clean package managers, AI/desktop caches & stale projects"},
	{ActionUninstall, "App Uninstaller", "5-signal clean removal with TeamID & shared-guard protection"},
	{ActionOrphans, "Orphan Scanner", "Scan ~/Library for leftover files from previously removed apps"},
}

// MenuModel is the BubbleTea model for the root interactive command menu.
type MenuModel struct {
	DryRun      bool
	Cursor      int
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

func (m MenuModel) Init() tea.Cmd { return nil }

func (m MenuModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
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

func (m MenuModel) View() string {
	var b strings.Builder
	header := "macdr (mdr) — macOS Workstation Governance"
	if m.DryRun {
		header += " [DRY-RUN]"
	}
	b.WriteString(titleStyle.Render(header) + "\n")
	b.WriteString(subtitleStyle.Render("Select a workflow to launch:") + "\n\n")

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
		b.WriteString("\n" + warnStyle.Render("Confirm quit? [y/Enter] Yes  [n/Esc] Cancel") + "\n")
	} else {
		b.WriteString("\n" + helpStyle.Render("↑/↓ or j/k: navigate • Enter: select • q/Esc/Ctrl+C: quit") + "\n")
	}
	return b.String()
}
