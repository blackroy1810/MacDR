package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"macdr/internal/macos"
	"macdr/internal/types"
)

const pickerPageSize = 14

// PickerModel is a live-filtering BubbleTea application picker.
type PickerModel struct {
	All      []macos.AppBundle
	Filtered []macos.AppBundle
	Filter   string
	Cursor   int
	Offset   int
	Selected *macos.AppBundle
	Canceled bool
	Height   int
}

// NewPickerModel creates an app picker over apps.
func NewPickerModel(apps []macos.AppBundle) PickerModel {
	copied := make([]macos.AppBundle, len(apps))
	copy(copied, apps)
	m := PickerModel{
		All:    copied,
		Height: pickerPageSize,
	}
	m.applyFilter()
	return m
}

func (m *PickerModel) applyFilter() {
	q := strings.ToLower(strings.TrimSpace(m.Filter))
	if q == "" {
		m.Filtered = append([]macos.AppBundle{}, m.All...)
	} else {
		var out []macos.AppBundle
		for _, a := range m.All {
			if strings.Contains(strings.ToLower(a.Name), q) ||
				strings.Contains(strings.ToLower(a.BundleID), q) ||
				strings.Contains(strings.ToLower(a.Path), q) {
				out = append(out, a)
			}
		}
		m.Filtered = out
	}
	if m.Cursor >= len(m.Filtered) {
		m.Cursor = len(m.Filtered) - 1
	}
	if m.Cursor < 0 {
		m.Cursor = 0
	}
	m.Offset = 0
}

func (m *PickerModel) ensureVisible() {
	page := m.Height
	if page <= 0 {
		page = pickerPageSize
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

func (m PickerModel) Init() tea.Cmd { return nil }

func (m PickerModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		if msg.Height > 8 {
			m.Height = msg.Height - 7
			if m.Height < 5 {
				m.Height = 5
			}
		}
		m.ensureVisible()
	case tea.KeyMsg:
		switch msg.Type {
		case tea.KeyUp, tea.KeyCtrlP:
			if m.Cursor > 0 {
				m.Cursor--
				m.ensureVisible()
			}
		case tea.KeyDown, tea.KeyCtrlN:
			if m.Cursor < len(m.Filtered)-1 {
				m.Cursor++
				m.ensureVisible()
			}
		case tea.KeyBackspace, tea.KeyCtrlH:
			if len(m.Filter) > 0 {
				runes := []rune(m.Filter)
				m.Filter = string(runes[:len(runes)-1])
				m.applyFilter()
			}
		case tea.KeyEnter:
			if m.Cursor >= 0 && m.Cursor < len(m.Filtered) {
				sel := m.Filtered[m.Cursor]
				m.Selected = &sel
			}
			return m, tea.Quit
		case tea.KeyEsc, tea.KeyCtrlC:
			m.Canceled = true
			return m, tea.Quit
		case tea.KeyRunes:
			m.Filter += string(msg.Runes)
			m.applyFilter()
		case tea.KeySpace:
			m.Filter += " "
			m.applyFilter()
		}
	}
	return m, nil
}

func (m PickerModel) View() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("macdr uninstall — Select Application") + "\n")
	b.WriteString(fmt.Sprintf("Filter: %s_\n\n", m.Filter))

	if len(m.Filtered) == 0 {
		b.WriteString(subtitleStyle.Render("  (no matching applications)") + "\n")
	} else {
		page := m.Height
		if page <= 0 {
			page = pickerPageSize
		}
		end := m.Offset + page
		if end > len(m.Filtered) {
			end = len(m.Filtered)
		}
		for i := m.Offset; i < end; i++ {
			a := m.Filtered[i]
			cursor := "  "
			name := a.Name
			if i == m.Cursor {
				cursor = cursorStyle.Render("▸ ")
				name = cursorStyle.Render(a.Name)
			}
			ver := ""
			if a.Version != "" {
				ver = " v" + a.Version
			}
			b.WriteString(fmt.Sprintf("%s%10s  %s%s\n", cursor, types.FormatBytesDecimal(a.Bytes), name, subtitleStyle.Render(ver)))
			if a.BundleID != "" && i == m.Cursor {
				b.WriteString("              " + subtitleStyle.Render(a.BundleID) + "\n")
			}
		}
		if len(m.Filtered) > page {
			b.WriteString(subtitleStyle.Render(fmt.Sprintf("\nShowing %d–%d of %d", m.Offset+1, end, len(m.Filtered))) + "\n")
		}
	}

	b.WriteString("\n" + helpStyle.Render("Type to filter • Backspace: erase • ↑/↓ (Ctrl+N/P): move • Enter: select • Esc: cancel") + "\n")
	return b.String()
}
