package tui

import (
	tea "github.com/charmbracelet/bubbletea"
)

// EnsureBubbleTeaLinked anchors the vendored bubbletea module before full TUI views are built.
var _ tea.Model
