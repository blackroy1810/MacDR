package tui

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"macdr/internal/macos"
	"macdr/internal/types"
)

const pickerPageSize = 14

// PickerModel is a live-filtering BubbleTea application picker.
type PickerModel struct {
	All        []macos.AppBundle
	Filtered   []macos.AppBundle
	Filter     string
	Cursor     int
	Offset     int
	Selected    *macos.AppBundle
	Canceled    bool
	Interrupted bool
	ConfirmQuit bool
	Sort        SortMode
	Height      int
	Width      int
	TermHeight int
}

// NewPickerModel creates an app picker over apps.
func NewPickerModel(apps []macos.AppBundle) PickerModel {
	copied := make([]macos.AppBundle, len(apps))
	copy(copied, apps)
	m := PickerModel{
		All:    copied,
		Sort:   SortBySizeDesc,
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
	sortApps(m.Filtered, m.Sort)
	if m.Cursor >= len(m.Filtered) {
		m.Cursor = len(m.Filtered) - 1
	}
	if m.Cursor < 0 {
		m.Cursor = 0
	}
	m.Offset = 0
}

func sortApps(apps []macos.AppBundle, mode SortMode) {
	sort.SliceStable(apps, func(i, j int) bool {
		if mode == SortByNameAsc {
			ni, nj := strings.ToLower(apps[i].Name), strings.ToLower(apps[j].Name)
			if ni != nj {
				return ni < nj
			}
			if apps[i].Bytes != apps[j].Bytes {
				return apps[i].Bytes > apps[j].Bytes
			}
			return apps[i].Path < apps[j].Path
		}
		if apps[i].Bytes != apps[j].Bytes {
			return apps[i].Bytes > apps[j].Bytes
		}
		ni, nj := strings.ToLower(apps[i].Name), strings.ToLower(apps[j].Name)
		if ni != nj {
			return ni < nj
		}
		return apps[i].Path < apps[j].Path
	})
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
		m.Width = msg.Width
		m.TermHeight = msg.Height
		if msg.Height > 14 {
			m.Height = msg.Height - 12
		} else if msg.Height > 6 {
			m.Height = msg.Height - 5
		}
		if m.Height < 3 {
			m.Height = 3
		}
		m.ensureVisible()
		return m, tea.ClearScreen
	case tea.KeyMsg:
		if m.ConfirmQuit {
			switch msg.Type {
			case tea.KeyEnter:
				m.Canceled = true
				m.Interrupted = true
				return m, tea.Quit
			default:
				if msg.String() == "y" || msg.String() == "Y" {
					m.Canceled = true
					m.Interrupted = true
					return m, tea.Quit
				}
				m.ConfirmQuit = false
				return m, nil
			}
		}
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
		case tea.KeyPgDown, tea.KeyCtrlD:
			m.Cursor, m.Offset = pageMove(m.Cursor, m.Offset, len(m.Filtered), m.Height, 1)
		case tea.KeyPgUp, tea.KeyCtrlU:
			m.Cursor, m.Offset = pageMove(m.Cursor, m.Offset, len(m.Filtered), m.Height, -1)
		case tea.KeyTab, tea.KeyCtrlS:
			m.Sort = m.Sort.Toggle()
			m.Cursor = 0
			m.Offset = 0
			m.applyFilter()
		case tea.KeyLeft:
			m.Canceled = true
			return m, tea.Quit
		case tea.KeyBackspace, tea.KeyCtrlH:
			if len(m.Filter) > 0 {
				runes := []rune(m.Filter)
				m.Filter = string(runes[:len(runes)-1])
				m.applyFilter()
			} else {
				m.Canceled = true
				return m, tea.Quit
			}
		case tea.KeyEnter:
			if m.Cursor >= 0 && m.Cursor < len(m.Filtered) {
				sel := m.Filtered[m.Cursor]
				m.Selected = &sel
			}
			return m, tea.Quit
		case tea.KeyEsc:
			m.Canceled = true
			return m, tea.Quit
		case tea.KeyCtrlC:
			m.ConfirmQuit = true
			return m, nil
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
	maxLineWidth := 0
	if m.Width > 0 {
		maxLineWidth = m.Width - 4
		if maxLineWidth < 40 {
			maxLineWidth = m.Width - 1
		}
		if maxLineWidth < 20 {
			maxLineWidth = 20
		}
	}

	b.WriteString(titleStyle.Render("macdr uninstall — Select Application") + "\n")
	filterLine := fmt.Sprintf("Filter: %s_   •   Sort: %s (Tab)", m.Filter, m.Sort.Label())
	if maxLineWidth > 0 {
		filterLine = truncateDisplayWidth(filterLine, maxLineWidth)
	}
	b.WriteString(filterLine + "\n\n")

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
		nameCount := make(map[string]int, len(m.All))
		for _, a := range m.All {
			nameCount[strings.ToLower(a.Name)]++
		}
		detailWrapWidth := 80
		if maxLineWidth > 0 {
			detailWrapWidth = maxLineWidth - 20
			if detailWrapWidth < 20 {
				detailWrapWidth = 20
			}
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
			locHint := ""
			if nameCount[strings.ToLower(a.Name)] > 1 {
				locHint = " (" + pickerLocationHint(a.Path) + ")"
			}
			if maxLineWidth > 0 {
				sizePart := fmt.Sprintf("%10s  ", types.FormatBytesDecimal(a.Bytes))
				baseW := 2 + lipgloss.Width(sizePart) + lipgloss.Width(a.Name) + lipgloss.Width(ver)
				if baseW+lipgloss.Width(locHint) > maxLineWidth {
					rem := maxLineWidth - baseW
					if rem > 4 {
						locHint = truncateDisplayWidth(locHint, rem)
					} else {
						locHint = ""
						if baseW > maxLineWidth {
							ver = ""
							namePlain := truncateDisplayWidth(a.Name, maxLineWidth-2-lipgloss.Width(sizePart))
							if i == m.Cursor {
								name = cursorStyle.Render(namePlain)
							} else {
								name = namePlain
							}
						}
					}
				}
			}
			b.WriteString(fmt.Sprintf("%s%10s  %s%s%s\n", cursor, types.FormatBytesDecimal(a.Bytes), name, subtitleStyle.Render(ver), subtitleStyle.Render(locHint)))
			if i == m.Cursor {
				const detailPrefixIndent = "              "
				const detailContIndent = "                    "
				if a.Path != "" {
					wrappedPath := wrapDisplayWidth(a.Path, detailWrapWidth)
					for j, line := range wrappedPath {
						if j == 0 {
							b.WriteString(detailPrefixIndent + subtitleStyle.Render("Path: "+line) + "\n")
						} else {
							b.WriteString(detailContIndent + subtitleStyle.Render(line) + "\n")
						}
					}
				}
				if a.BundleID != "" {
					wrappedID := wrapDisplayWidth(a.BundleID, detailWrapWidth)
					for j, line := range wrappedID {
						if j == 0 {
							b.WriteString(detailPrefixIndent + subtitleStyle.Render("ID:   "+line) + "\n")
						} else {
							b.WriteString(detailContIndent + subtitleStyle.Render(line) + "\n")
						}
					}
				}
			}
		}
		if len(m.Filtered) > page {
			showingLine := fmt.Sprintf("Showing %d–%d of %d  •  PgUp/PgDn (Fn+↑/↓) or Ctrl+U/D: page", m.Offset+1, end, len(m.Filtered))
			if maxLineWidth > 0 {
				showingLine = truncateDisplayWidth(showingLine, maxLineWidth)
			}
			b.WriteString("\n" + subtitleStyle.Render(showingLine) + "\n")
		}
	}

	if m.ConfirmQuit {
		b.WriteString("\n" + warnStyle.Render("Confirm quit? [y/Enter] Yes  [n/Esc] Cancel") + "\n")
	} else {
		helpText := "Type to filter • Backspace: erase/back • ↑/↓: move • Tab: sort • Enter: select • ←/Esc: main menu • Ctrl+C: exit"
		helpLines := []string{helpText}
		if maxLineWidth > 0 {
			helpLines = wrapDisplayWidth(helpText, maxLineWidth)
		}
		b.WriteString("\n")
		for _, hl := range helpLines {
			b.WriteString(helpStyle.Render(hl) + "\n")
		}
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

func wrapDisplayWidth(s string, maxWidth int) []string {
	if maxWidth <= 0 || lipgloss.Width(s) <= maxWidth {
		return []string{s}
	}
	var lines []string
	var cur strings.Builder
	curW := 0
	for _, r := range s {
		rw := lipgloss.Width(string(r))
		if curW > 0 && curW+rw > maxWidth {
			lines = append(lines, cur.String())
			cur.Reset()
			curW = 0
		}
		cur.WriteRune(r)
		curW += rw
	}
	if cur.Len() > 0 {
		lines = append(lines, cur.String())
	}
	if len(lines) == 0 {
		return []string{""}
	}
	return lines
}

func truncateDisplayWidth(s string, maxWidth int) string {
	if maxWidth <= 0 || lipgloss.Width(s) <= maxWidth {
		return s
	}
	if maxWidth <= 1 {
		return "."
	}
	target := maxWidth - 1
	var b strings.Builder
	w := 0
	for _, r := range s {
		rw := lipgloss.Width(string(r))
		if w+rw > target {
			break
		}
		b.WriteRune(r)
		w += rw
	}
	return b.String() + "…"
}

func pickerLocationHint(appPath string) string {
	clean := filepath.Clean(appPath)
	parent := filepath.Dir(clean)
	if strings.HasPrefix(clean, "/Applications/") {
		rel, err := filepath.Rel("/Applications", parent)
		if err == nil {
			if rel == "." {
				return "/Applications"
			}
			return rel
		}
	}
	const marker = "/Applications/"
	if idx := strings.Index(clean, marker); idx >= 0 {
		root := clean[:idx+len("/Applications")]
		rel, err := filepath.Rel(root, parent)
		if err == nil {
			if rel == "." {
				return "~/Applications"
			}
			return "~/Applications/" + rel
		}
	}
	return parent
}
