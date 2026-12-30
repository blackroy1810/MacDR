package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

const sideBySideMinWidth = 120

type detailField struct {
	Label string
	Value string
	Style lipgloss.Style
}

func computePaneWidths(maxLineWidth int, sideBySide bool) (listW, detailW int) {
	if maxLineWidth <= 0 {
		return 0, 80
	}
	if !sideBySide {
		return maxLineWidth, maxLineWidth
	}
	avail := maxLineWidth - 3 // reserve " │ "
	if avail < 60 {
		return maxLineWidth, maxLineWidth
	}
	listW = avail * 58 / 100
	if listW < 54 {
		listW = 54
	}
	detailW = avail - listW
	if detailW < 34 {
		detailW = 34
		listW = avail - detailW
	}
	return listW, detailW
}

func renderDetailFields(fields []detailField, paneWidth int) []string {
	const (
		prefixIndent = "  "
		contIndent   = "        " // matches "  " + 6-col CJK label ("路径: ")
	)
	wrapW := paneWidth - 8
	if wrapW < 16 {
		wrapW = 16
	}
	var lines []string
	for _, f := range fields {
		if strings.TrimSpace(f.Value) == "" {
			continue
		}
		parts := wrapDisplayWidth(f.Value, wrapW)
		for i, part := range parts {
			if i == 0 {
				lines = append(lines, prefixIndent+f.Style.Render(f.Label+part))
			} else {
				lines = append(lines, contIndent+f.Style.Render(part))
			}
		}
	}
	return lines
}

func joinSideBySide(leftLines, rightLines []string, leftWidth, cursorRow int) []string {
	rows := len(leftLines)
	if len(rightLines) > rows {
		rows = len(rightLines)
	}
	startRow := cursorRow
	if startRow+len(rightLines) > rows {
		startRow = rows - len(rightLines)
	}
	if startRow < 0 {
		startRow = 0
	}
	sep := subtitleStyle.Render(" │ ")
	out := make([]string, 0, rows)
	for i := 0; i < rows; i++ {
		left := ""
		if i < len(leftLines) {
			left = leftLines[i]
		}
		right := ""
		if ri := i - startRow; ri >= 0 && ri < len(rightLines) {
			right = rightLines[ri]
		}
		out = append(out, padRightWidth(left, leftWidth)+sep+right)
	}
	return out
}

func renderBottomDetailSection(detailTitle string, detailLines []string, width int) string {
	divW := width
	if divW <= 0 {
		divW = 60
	}
	prefix := "─── " + detailTitle + " "
	fill := divW - lipgloss.Width(prefix)
	if fill < 3 {
		fill = 3
	}
	var b strings.Builder
	b.WriteString(subtitleStyle.Render(prefix+strings.Repeat("─", fill)) + "\n")
	for _, line := range detailLines {
		b.WriteString(line + "\n")
	}
	return b.String()
}
