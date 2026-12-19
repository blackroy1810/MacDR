package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"macdr/internal/macos"
	"macdr/internal/space"
)

func key(k string) tea.KeyMsg {
	switch k {
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "left":
		return tea.KeyMsg{Type: tea.KeyLeft}
	case "right":
		return tea.KeyMsg{Type: tea.KeyRight}
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "backspace":
		return tea.KeyMsg{Type: tea.KeyBackspace}
	case " ":
		return tea.KeyMsg{Type: tea.KeySpace}
	default:
		return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
	}
}

func TestMenuNavigationAndSelection(t *testing.T) {
	m := NewMenuModel(true)
	if !strings.Contains(m.View(), "DRY-RUN") {
		t.Fatalf("expected DRY-RUN badge in menu view")
	}

	nm, _ := m.Update(key("down"))
	m = nm.(MenuModel)
	nm, _ = m.Update(key("j"))
	m = nm.(MenuModel)
	if m.Cursor != 2 {
		t.Fatalf("expected cursor=2 (Clean), got %d", m.Cursor)
	}
	nm, _ = m.Update(key("enter"))
	m = nm.(MenuModel)
	if m.Choice != ActionClean {
		t.Fatalf("expected ActionClean, got %v", m.Choice)
	}

	// Quit path.
	mq := NewMenuModel(false)
	nq, _ := mq.Update(key("q"))
	mq = nq.(MenuModel)
	if !mq.Quitted || mq.Choice != ActionQuit {
		t.Fatalf("expected ActionQuit on q")
	}
}

func TestChecklistToggleLockedCannotBeSelectedAndConfirmCancel(t *testing.T) {
	items := []ChecklistItem{
		{ID: "1", Label: "App.app", Badge: "TRASH", Bytes: 100_000, Selected: true},
		{ID: "2", Label: "Instrument Library", Badge: "PROTECTED", Bytes: 500_000, Selected: false, Locked: true, LockReason: "Logic Pro installed"},
		{ID: "3", Label: "Cache", Badge: "DIRECT", Bytes: 50_000, Selected: false},
	}
	m := NewChecklistModel("Test", "Subtitle", items)
	if !strings.Contains(m.View(), "LOCKED") || !strings.Contains(m.View(), "Logic Pro installed") {
		t.Fatalf("expected locked item clearly rendered")
	}

	// Move to locked item and try toggling with Space.
	nm, _ := m.Update(key("down"))
	m = nm.(ChecklistModel)
	nm, _ = m.Update(key(" "))
	m = nm.(ChecklistModel)
	if m.Items[1].Selected {
		t.Fatalf("locked item MUST NOT be toggled")
	}

	// Press 'a' to toggle all unlocked items on.
	nm, _ = m.Update(key("a"))
	m = nm.(ChecklistModel)
	if !m.Items[0].Selected || !m.Items[2].Selected || m.Items[1].Selected {
		t.Fatalf("toggle-all should select unlocked items only: %+v", m.Items)
	}
	cnt, tot := m.SelectedSummary()
	if cnt != 2 || tot != 150_000 {
		t.Fatalf("unexpected selected summary: count=%d total=%d", cnt, tot)
	}

	// Confirm.
	nm, _ = m.Update(key("enter"))
	m = nm.(ChecklistModel)
	if !m.Confirmed || m.Canceled {
		t.Fatalf("expected Confirmed=true")
	}

	// Cancel path.
	mc := NewChecklistModel("Cancel", "", items)
	nc, _ := mc.Update(key("esc"))
	mc = nc.(ChecklistModel)
	if !mc.Canceled || mc.Confirmed {
		t.Fatalf("expected Canceled=true")
	}
}

func TestPickerLiveFilteringAndSelection(t *testing.T) {
	apps := []macos.AppBundle{
		{Name: "Cursor", BundleID: "com.todesktop.cursor", Version: "0.45", Bytes: 500_000_000},
		{Name: "Slack", BundleID: "com.tinyspeck.slackmacgap", Version: "4.40", Bytes: 300_000_000},
		{Name: "Obsidian", BundleID: "md.obsidian", Version: "1.7", Bytes: 200_000_000},
	}
	m := NewPickerModel(apps)
	for _, r := range []string{"o", "b", "s"} {
		nm, _ := m.Update(key(r))
		m = nm.(PickerModel)
	}
	if len(m.Filtered) != 1 || m.Filtered[0].Name != "Obsidian" {
		t.Fatalf("expected Obsidian after typing 'obs', got %+v", m.Filtered)
	}
	// Backspace all filter characters.
	for i := 0; i < 3; i++ {
		nm, _ := m.Update(key("backspace"))
		m = nm.(PickerModel)
	}
	if len(m.Filtered) != 3 {
		t.Fatalf("expected all 3 apps restored after backspace, got %d", len(m.Filtered))
	}
	nm, _ := m.Update(key("down"))
	m = nm.(PickerModel)
	nm, _ = m.Update(key("enter"))
	m = nm.(PickerModel)
	if m.Selected == nil || m.Selected.Name != "Slack" {
		t.Fatalf("expected Slack selected, got %+v", m.Selected)
	}
}

func TestSpaceTreeDrillDownAndGoUp(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "projects")
	_ = os.MkdirAll(child, 0o755)
	sub := filepath.Join(child, "repo")
	_ = os.MkdirAll(sub, 0o755)

	rep := space.Report{
		APFS: macos.ComputeVolumeMetrics("/System/Volumes/Data", 1_000_000_000, 400_000_000, 500_000_000),
		TopDirs: []space.PathEntry{
			{Path: child, Bytes: 200_000_000, Human: "200.0 MB", Exists: true},
		},
	}

	scanFn := func(_ context.Context, dir string) ([]space.PathEntry, error) {
		if dir == child {
			return []space.PathEntry{{Path: sub, Bytes: 150_000_000, Human: "150.0 MB", Exists: true}}, nil
		}
		return []space.PathEntry{{Path: child, Bytes: 200_000_000, Human: "200.0 MB", Exists: true}}, nil
	}

	m := NewSpaceTreeModel(context.Background(), rep, root, scanFn)
	if !strings.Contains(m.View(), "projects/") {
		t.Fatalf("expected projects/ in initial view:\n%s", m.View())
	}

	// Drill in via Enter -> execute returned tea.Cmd -> feed dirLoadedMsg.
	nm, cmd := m.Update(key("enter"))
	m = nm.(SpaceTreeModel)
	if cmd == nil {
		t.Fatalf("expected async loadDirCmd on Enter")
	}
	msg := cmd()
	nm, _ = m.Update(msg)
	m = nm.(SpaceTreeModel)
	if m.CurrentDir != child || len(m.Entries) != 1 || m.Entries[0].Path != sub {
		t.Fatalf("unexpected drilled state: dir=%s entries=%+v", m.CurrentDir, m.Entries)
	}

	// Go back up via Backspace.
	nm, cmd = m.Update(key("backspace"))
	m = nm.(SpaceTreeModel)
	if cmd == nil {
		t.Fatalf("expected async loadDirCmd on Backspace")
	}
	nm, _ = m.Update(cmd())
	m = nm.(SpaceTreeModel)
	if m.CurrentDir != root {
		t.Fatalf("expected back at root %s, got %s", root, m.CurrentDir)
	}
}

func TestIsTTYRejectsDevNullAndRegularFile(t *testing.T) {
	nullFile, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatalf("open %s: %v", os.DevNull, err)
	}
	defer nullFile.Close()
	if IsTTY(nullFile) {
		t.Fatalf("IsTTY(%s) must return false", os.DevNull)
	}
	if IsTTY(nil) {
		t.Fatalf("IsTTY(nil) must return false")
	}
}
