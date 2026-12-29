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
	dir     string
	entries []space.PathEntry
	err     error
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
	history     []string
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

func (m SpaceTreeModel) loadDirCmd(dir string) tea.Cmd {
	scan := m.ScanFn
	ctx := m.Ctx
	return func() tea.Msg {
		if scan == nil {
			return dirLoadedMsg{dir: dir, err: fmt.Errorf("directory scanner not configured")}
		}
		entries, err := scan(ctx, dir)
		return dirLoadedMsg{dir: dir, entries: entries, err: err}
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
			m.history = append(m.history, m.CurrentDir)
			m.Loading = true
			return m, m.loadDirCmd(target)
		case "backspace", "left", "h":
			if m.Loading {
				return m, nil
			}
			if m.RootDir != "" && filepath.Clean(m.CurrentDir) == filepath.Clean(m.RootDir) {
				m.history = nil
				m.Quitted = true
				return m, tea.Quit
			}
			var parent string
			if len(m.history) > 0 {
				parent = m.history[len(m.history)-1]
				m.history = m.history[:len(m.history)-1]
			} else {
				p := filepath.Dir(m.CurrentDir)
				if p == m.CurrentDir {
					m.Quitted = true
					return m, tea.Quit
				}
				parent = p
			}
			m.Loading = true
			return m, m.loadDirCmd(parent)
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
	b.WriteString(titleStyle.Render("macdr space — Interactive APFS Explorer") + "\n")

	apfs := m.Report.APFS
	b.WriteString(fmt.Sprintf("APFS  Total: %s | Used: %s | Avail: %s | Free(df): %s | Purgeable: %s\n",
		types.FormatBytesDecimal(apfs.TotalBytes),
		types.FormatBytesDecimal(apfs.SystemUsedBytes),
		types.FormatBytesDecimal(apfs.SystemAvailableBytes),
		types.FormatBytesDecimal(apfs.DFPhysicalFreeBytes),
		types.FormatBytesDecimal(apfs.PurgeableBytes)))

	smartSummary := "n/a"
	if m.Report.SMART.Available {
		smartSummary = fmt.Sprintf("%s (wear %d%%, %d°C)", m.Report.SMART.OverallHealth, m.Report.SMART.PercentageUsed, m.Report.SMART.TemperatureC)
	}
	snapSummary := fmt.Sprintf("%d", m.Report.Snapshots.Count)
	if m.Report.SnapshotWarning {
		snapSummary = warnStyle.Render(snapSummary + " ⚠")
	}
	b.WriteString(fmt.Sprintf("Swap: %s used | SMART: %s | Snapshots: %s\n",
		types.FormatBytesDecimal(m.Report.Swap.UsedBytes), smartSummary, snapSummary))

	b.WriteString("\n" + subtitleStyle.Render(fmt.Sprintf("Dir: %s   •   Sort: %s (s)", m.CurrentDir, m.Sort.Label())) + "\n")
	if m.Loading {
		b.WriteString(warnStyle.Render("Loading directory...") + "\n")
	}
	if m.Err != "" {
		b.WriteString(lockedStyle.Render("Error: "+m.Err) + "\n")
	}

	if len(m.Entries) == 0 {
		b.WriteString(subtitleStyle.Render("  (empty directory)") + "\n")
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
			b.WriteString(subtitleStyle.Render(fmt.Sprintf("\nShowing %d–%d of %d  •  PgUp/PgDn (Fn+↑/↓) or Ctrl+U/D: page", m.Offset+1, end, len(m.Entries))) + "\n")
		}
	}

	if m.ConfirmQuit {
		b.WriteString("\n" + warnStyle.Render("Confirm quit? [y/Enter] Yes  [n/Esc] Cancel") + "\n")
	} else {
		b.WriteString("\n" + helpStyle.Render("↑/↓ or j/k: move • Enter/→/l: drill in • ←/Backspace: back • s: sort • q/Esc: main menu • Ctrl+C: exit") + "\n")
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
