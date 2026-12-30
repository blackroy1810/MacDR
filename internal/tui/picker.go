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

// PickerState captures the interactive state of PickerModel so returning from
// a child view restores the user's filter, sort order, cursor, and scroll offset.
type PickerState struct {
	Filter string
	Sort   SortMode
	Cursor int
	Offset int
}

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
	return NewPickerModelWithState(apps, PickerState{Sort: SortBySizeDesc})
}

// NewPickerModelWithState creates an app picker restoring prior filter, sort,
// cursor position, and scroll offset (safely clamped to the filtered list).
func NewPickerModelWithState(apps []macos.AppBundle, state PickerState) PickerModel {
	copied := make([]macos.AppBundle, len(apps))
	copy(copied, apps)
	m := PickerModel{
		All:    copied,
		Filter: state.Filter,
		Sort:   state.Sort,
		Height: pickerPageSize,
	}
	m.applyFilter()
	if len(m.Filtered) > 0 {
		cur := state.Cursor
		if cur < 0 {
			cur = 0
		}
		if cur >= len(m.Filtered) {
			cur = len(m.Filtered) - 1
		}
		m.Cursor = cur
		off := state.Offset
		if off < 0 {
			off = 0
		}
		m.Offset = off
		m.ensureVisible()
	}
	return m
}

// State returns a snapshot of the picker's filter, sort mode, cursor, and offset.
func (m PickerModel) State() PickerState {
	return PickerState{
		Filter: m.Filter,
		Sort:   m.Sort,
		Cursor: m.Cursor,
		Offset: m.Offset,
	}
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
	maxOffset := len(m.Filtered) - page
	if maxOffset < 0 {
		maxOffset = 0
	}
	if m.Offset > maxOffset {
		m.Offset = maxOffset
	}
	if m.Offset < 0 {
		m.Offset = 0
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
		if msg.Width >= sideBySideMinWidth {
			m.Height = msg.Height - 9
			if m.Height < 4 {
				m.Height = 4
			}
		} else {
			m.Height = msg.Height - 14
			if m.Height < 3 {
				m.Height = 3
			}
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

	b.WriteString(titleStyle.Render("macdr uninstall — 选择要卸载的应用") + "\n")
	filterLine := fmt.Sprintf("筛选: %s_   •   排序: %s (Tab)", m.Filter, m.Sort.Label())
	if maxLineWidth > 0 {
		filterLine = truncateDisplayWidth(filterLine, maxLineWidth)
	}
	b.WriteString(filterLine + "\n\n")

	sideBySide := m.Width >= sideBySideMinWidth
	listW, detailW := computePaneWidths(maxLineWidth, sideBySide)

	var listLines []string
	var detailLines []string
	page := m.Height
	if page <= 0 {
		page = pickerPageSize
	}
	end := m.Offset + page
	if end > len(m.Filtered) {
		end = len(m.Filtered)
	}

	if len(m.Filtered) == 0 {
		listLines = append(listLines, subtitleStyle.Render("  (未匹配到应用)"))
	} else {
		nameCount := make(map[string]int, len(m.All))
		for _, a := range m.All {
			nameCount[strings.ToLower(a.Name)]++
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
			sizePart := fmt.Sprintf("%10s  ", types.FormatBytesDecimal(a.Bytes))
			if listW > 0 {
				baseW := 2 + lipgloss.Width(sizePart) + lipgloss.Width(a.Name) + lipgloss.Width(ver)
				if baseW+lipgloss.Width(locHint) > listW {
					rem := listW - baseW
					if rem > 4 {
						locHint = truncateDisplayWidth(locHint, rem)
					} else {
						locHint = ""
						if baseW > listW {
							ver = ""
							nameLimit := listW - 2 - lipgloss.Width(sizePart)
							if nameLimit < 4 {
								nameLimit = 4
							}
							namePlain := truncateDisplayWidth(a.Name, nameLimit)
							if i == m.Cursor {
								name = cursorStyle.Render(namePlain)
							} else {
								name = namePlain
							}
						}
					}
				}
			}
			row := fmt.Sprintf("%s%s%s%s%s", cursor, sizePart, name, subtitleStyle.Render(ver), subtitleStyle.Render(locHint))
			listLines = append(listLines, row)
		}

		if m.Cursor >= 0 && m.Cursor < len(m.Filtered) {
			cur := m.Filtered[m.Cursor]
			var fields []detailField
			if sideBySide {
				nameVal := cur.Name
				if cur.Version != "" {
					nameVal += " v" + cur.Version
				}
				fields = append(fields, detailField{Label: "名称: ", Value: nameVal, Style: cursorStyle})
			}
			fields = append(fields,
				detailField{Label: "路径: ", Value: cur.Path, Style: subtitleStyle},
				detailField{Label: "标识: ", Value: cur.BundleID, Style: subtitleStyle},
			)
			detailLines = renderDetailFields(fields, detailW)
		}
	}

	if sideBySide {
		rightLines := detailLines
		if len(rightLines) == 0 {
			rightLines = []string{subtitleStyle.Render("  (无匹配项)")}
		}
		cursorRow := m.Cursor - m.Offset
		if cursorRow < 0 {
			cursorRow = 0
		}
		for _, row := range joinSideBySide(listLines, rightLines, listW, cursorRow) {
			b.WriteString(row + "\n")
		}
		if len(m.Filtered) > page {
			showingLine := fmt.Sprintf("第 %d–%d 项，共 %d 项  •  PgUp/PgDn (Fn+↑/↓) 或 Ctrl+U/D: 翻页", m.Offset+1, end, len(m.Filtered))
			if maxLineWidth > 0 {
				showingLine = truncateDisplayWidth(showingLine, maxLineWidth)
			}
			b.WriteString("\n" + subtitleStyle.Render(showingLine) + "\n")
		}
	} else {
		for _, row := range listLines {
			b.WriteString(row + "\n")
		}
		if len(m.Filtered) > page {
			showingLine := fmt.Sprintf("第 %d–%d 项，共 %d 项  •  PgUp/PgDn (Fn+↑/↓) 或 Ctrl+U/D: 翻页", m.Offset+1, end, len(m.Filtered))
			if maxLineWidth > 0 {
				showingLine = truncateDisplayWidth(showingLine, maxLineWidth)
			}
			b.WriteString("\n" + subtitleStyle.Render(showingLine) + "\n")
		}
		if len(detailLines) > 0 {
			b.WriteString("\n" + renderBottomDetailSection("当前应用详情", detailLines, maxLineWidth))
		}
	}

	if m.ConfirmQuit {
		b.WriteString("\n" + warnStyle.Render("确认退出？ [y/回车] 退出  [n/Esc] 取消") + "\n")
	} else {
		helpText := "输入关键词筛选 • Backspace: 删字/返回 • ↑/↓: 移动 • Tab: 切换排序 • 回车: 选择 • ←/Esc: 主菜单 • Ctrl+C: 退出"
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
