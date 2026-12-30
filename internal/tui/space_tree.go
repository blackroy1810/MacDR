package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"macdr/internal/space"
	"macdr/internal/types"
)

const (
	spacePageSize = 14
	barWidth      = 16
)

// ScanDirFn loads depth-1 entries inside dir for interactive drill-down.
type ScanDirFn func(ctx context.Context, dir string) ([]space.PathEntry, error)

type dirLoadedMsg struct {
	dir           string
	entries       []space.PathEntry
	restorePath   string
	restoreOffset int
	err           error
}

type spaceNavFrame struct {
	dir          string
	selectedPath string
	offset       int
}

// SpaceTreeModel is an interactive BubbleTea APFS storage & directory drill-down browser.
type SpaceTreeModel struct {
	Ctx         context.Context
	Report      space.Report
	RootDir     string
	CurrentDir  string
	Entries     []space.PathEntry
	Cursor      int
	Offset      int
	Height      int
	Sort        SortMode
	Loading     bool
	Err         string
	Quitted     bool
	Interrupted bool
	ConfirmQuit bool
	ScanFn      ScanDirFn
	history     []spaceNavFrame
}

// NewSpaceTreeModel creates a space explorer initialized at rootDir with rep.TopDirs.
func NewSpaceTreeModel(ctx context.Context, rep space.Report, rootDir string, scanFn ScanDirFn) SpaceTreeModel {
	if ctx == nil {
		ctx = context.Background()
	}
	entries := make([]space.PathEntry, len(rep.TopDirs))
	copy(entries, rep.TopDirs)
	sortSpaceEntries(entries, SortBySizeDesc)
	cleanRoot := filepath.Clean(rootDir)
	return SpaceTreeModel{
		Ctx:        ctx,
		Report:     rep,
		RootDir:    cleanRoot,
		CurrentDir: cleanRoot,
		Entries:    entries,
		Height:     spacePageSize,
		Sort:       SortBySizeDesc,
		ScanFn:     scanFn,
	}
}

func (m SpaceTreeModel) Init() tea.Cmd { return nil }

func (m SpaceTreeModel) loadDirCmd(dir, restorePath string, restoreOffset int) tea.Cmd {
	scan := m.ScanFn
	ctx := m.Ctx
	return func() tea.Msg {
		if scan == nil {
			return dirLoadedMsg{dir: dir, err: fmt.Errorf("未配置目录扫描器")}
		}
		entries, err := scan(ctx, dir)
		return dirLoadedMsg{
			dir:           dir,
			entries:       entries,
			restorePath:   restorePath,
			restoreOffset: restoreOffset,
			err:           err,
		}
	}
}

func (m SpaceTreeModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		if msg.Height > 12 {
			m.Height = msg.Height - 10
			if m.Height < 5 {
				m.Height = 5
			}
		}
		m.ensureVisible()
	case dirLoadedMsg:
		m.Loading = false
		if msg.err != nil {
			m.Err = msg.err.Error()
			return m, nil
		}
		m.Err = ""
		m.CurrentDir = filepath.Clean(msg.dir)
		sortSpaceEntries(msg.entries, m.Sort)
		m.Entries = msg.entries
		m.Cursor = 0
		m.Offset = 0
		if msg.restorePath != "" {
			want := filepath.Clean(msg.restorePath)
			for i, e := range m.Entries {
				if filepath.Clean(e.Path) == want {
					m.Cursor = i
					m.Offset = msg.restoreOffset
					m.ensureVisible()
					break
				}
			}
		}
	case tea.KeyMsg:
		if m.ConfirmQuit {
			switch msg.String() {
			case "y", "Y", "enter":
				m.Quitted = true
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
			if m.Cursor < len(m.Entries)-1 {
				m.Cursor++
				m.ensureVisible()
			}
		case "pgdown", "ctrl+d":
			m.Cursor, m.Offset = pageMove(m.Cursor, m.Offset, len(m.Entries), m.Height, 1)
		case "pgup", "ctrl+u":
			m.Cursor, m.Offset = pageMove(m.Cursor, m.Offset, len(m.Entries), m.Height, -1)
		case "enter", "right", "l":
			if m.Loading || m.Cursor < 0 || m.Cursor >= len(m.Entries) {
				return m, nil
			}
			target := m.Entries[m.Cursor].Path
			fi, err := os.Stat(target)
			if err != nil || !fi.IsDir() {
				return m, nil
			}
			m.history = append(m.history, spaceNavFrame{
				dir:          m.CurrentDir,
				selectedPath: target,
				offset:       m.Offset,
			})
			m.Loading = true
			return m, m.loadDirCmd(target, "", 0)
		case "backspace", "left", "h":
			if m.Loading {
				return m, nil
			}
			if m.RootDir != "" && filepath.Clean(m.CurrentDir) == filepath.Clean(m.RootDir) {
				m.history = nil
				m.Quitted = true
				return m, tea.Quit
			}
			var parent, restorePath string
			var restoreOffset int
			if len(m.history) > 0 {
				frame := m.history[len(m.history)-1]
				m.history = m.history[:len(m.history)-1]
				parent = frame.dir
				restorePath = frame.selectedPath
				restoreOffset = frame.offset
			} else {
				p := filepath.Dir(m.CurrentDir)
				if p == m.CurrentDir {
					m.Quitted = true
					return m, tea.Quit
				}
				parent = p
				restorePath = m.CurrentDir
			}
			m.Loading = true
			return m, m.loadDirCmd(parent, restorePath, restoreOffset)
		case "s":
			m.Sort = m.Sort.Toggle()
			sortSpaceEntries(m.Entries, m.Sort)
			m.Cursor = 0
			m.Offset = 0
		case "q", "esc":
			m.Quitted = true
			return m, tea.Quit
		case "ctrl+c":
			m.ConfirmQuit = true
			return m, nil
		}
	}
	return m, nil
}

func (m *SpaceTreeModel) ensureVisible() {
	page := m.Height
	if page <= 0 {
		page = spacePageSize
	}
	maxOffset := len(m.Entries) - page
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

func (m SpaceTreeModel) View() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("macdr space — APFS 交互式空间浏览器") + "\n")

	apfs := m.Report.APFS
	b.WriteString(fmt.Sprintf("APFS  总计: %s | 已用: %s | 可用: %s | 空闲(df): %s | 可清除: %s\n",
		types.FormatBytesDecimal(apfs.TotalBytes),
		types.FormatBytesDecimal(apfs.SystemUsedBytes),
		types.FormatBytesDecimal(apfs.SystemAvailableBytes),
		types.FormatBytesDecimal(apfs.DFPhysicalFreeBytes),
		types.FormatBytesDecimal(apfs.PurgeableBytes)))

	smartSummary := "不可用"
	if m.Report.SMART.Available {
		smartSummary = fmt.Sprintf("%s (损耗 %d%%, %d°C)", m.Report.SMART.OverallHealth, m.Report.SMART.PercentageUsed, m.Report.SMART.TemperatureC)
	}
	snapSummary := fmt.Sprintf("%d", m.Report.Snapshots.Count)
	if m.Report.SnapshotWarning {
		snapSummary = warnStyle.Render(snapSummary + " ⚠")
	}
	b.WriteString(fmt.Sprintf("交换分区: 已用 %s | SSD 健康: %s | 本地快照: %s\n",
		types.FormatBytesDecimal(m.Report.Swap.UsedBytes), smartSummary, snapSummary))

	b.WriteString("\n" + subtitleStyle.Render(fmt.Sprintf("目录: %s   •   排序: %s (s)", m.CurrentDir, m.Sort.Label())) + "\n")
	if m.Loading {
		b.WriteString(warnStyle.Render("正在扫描目录...") + "\n")
	}
	if m.Err != "" {
		b.WriteString(lockedStyle.Render("错误: "+m.Err) + "\n")
	}

	if len(m.Entries) == 0 {
		b.WriteString(subtitleStyle.Render("  (空目录)") + "\n")
	} else {
		var maxBytes uint64 = 1
		for _, e := range m.Entries {
			if e.Bytes > maxBytes {
				maxBytes = e.Bytes
			}
		}
		page := m.Height
		if page <= 0 {
			page = spacePageSize
		}
		end := m.Offset + page
		if end > len(m.Entries) {
			end = len(m.Entries)
		}
		for i := m.Offset; i < end; i++ {
			e := m.Entries[i]
			cursor := "  "
			name := filepath.Base(e.Path)
			if fi, err := os.Stat(e.Path); err == nil && fi.IsDir() {
				name += "/"
			}
			if i == m.Cursor {
				cursor = cursorStyle.Render("▸ ")
				name = cursorStyle.Render(name)
			}
			bar := renderBar(e.Bytes, maxBytes, barWidth)
			b.WriteString(fmt.Sprintf("%s%s %10s  %s\n", cursor, bar, types.FormatBytesDecimal(e.Bytes), name))
		}
		if len(m.Entries) > page {
			b.WriteString(subtitleStyle.Render(fmt.Sprintf("\n第 %d–%d 项，共 %d 项  •  PgUp/PgDn (Fn+↑/↓) 或 Ctrl+U/D: 翻页", m.Offset+1, end, len(m.Entries))) + "\n")
		}
	}

	if m.ConfirmQuit {
		b.WriteString("\n" + warnStyle.Render("确认退出？ [y/回车] 退出  [n/Esc] 取消") + "\n")
	} else {
		b.WriteString("\n" + helpStyle.Render("↑/↓ 或 j/k: 移动 • 回车/→/l: 进入 • ←/Backspace: 返回上级 • s: 切换排序 • q/Esc: 主菜单 • Ctrl+C: 退出") + "\n")
	}
	return b.String()
}

func renderBar(val, maxVal uint64, width int) string {
	if maxVal == 0 {
		maxVal = 1
	}
	filled := int(float64(val) / float64(maxVal) * float64(width))
	if filled > width {
		filled = width
	}
	if val > 0 && filled == 0 {
		filled = 1
	}
	return barFillStyle.Render(strings.Repeat("█", filled)) + barEmptyStyle.Render(strings.Repeat("░", width-filled))
}

func sortSpaceEntries(entries []space.PathEntry, mode SortMode) {
	sort.SliceStable(entries, func(i, j int) bool {
		if mode == SortByNameAsc {
			ni, nj := strings.ToLower(filepath.Base(entries[i].Path)), strings.ToLower(filepath.Base(entries[j].Path))
			if ni != nj {
				return ni < nj
			}
			if entries[i].Bytes != entries[j].Bytes {
				return entries[i].Bytes > entries[j].Bytes
			}
			return entries[i].Path < entries[j].Path
		}
		if entries[i].Bytes != entries[j].Bytes {
			return entries[i].Bytes > entries[j].Bytes
		}
		ni, nj := strings.ToLower(filepath.Base(entries[i].Path)), strings.ToLower(filepath.Base(entries[j].Path))
		if ni != nj {
			return ni < nj
		}
		return entries[i].Path < entries[j].Path
	})
}
