package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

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
	if !strings.Contains(m.View(), "仅预览") {
		t.Fatalf("expected 仅预览 badge in menu view")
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

	// Quit path requires confirmation.
	mq := NewMenuModel(false)
	nq, _ := mq.Update(key("q"))
	mq = nq.(MenuModel)
	if !mq.ConfirmQuit || mq.Quitted {
		t.Fatalf("expected ConfirmQuit=true on first q")
	}
	nq, _ = mq.Update(key("enter"))
	mq = nq.(MenuModel)
	if !mq.Quitted || mq.Choice != ActionQuit {
		t.Fatalf("expected ActionQuit after confirming with enter")
	}
}

func TestMenuQuitConfirmation(t *testing.T) {
	// Only q, esc, and ctrl+c trigger inline confirmation instead of quitting.
	for _, k := range []string{"q", "esc", "ctrl+c"} {
		m := NewMenuModel(false)
		var msg tea.Msg = key(k)
		if k == "ctrl+c" {
			msg = tea.KeyMsg{Type: tea.KeyCtrlC}
		}
		nm, cmd := m.Update(msg)
		m = nm.(MenuModel)
		if cmd != nil || !m.ConfirmQuit || m.Quitted {
			t.Fatalf("key %q should trigger ConfirmQuit without quitting: confirm=%v quitted=%v", k, m.ConfirmQuit, m.Quitted)
		}
		if !strings.Contains(m.View(), "确认退出？") {
			t.Fatalf("expected confirmation prompt in view after %q:\n%s", k, m.View())
		}
	}

	// left and backspace on the main menu must NOT trigger ConfirmQuit or quit.
	for _, k := range []string{"left", "backspace"} {
		m := NewMenuModel(false)
		nm, cmd := m.Update(key(k))
		m = nm.(MenuModel)
		if cmd != nil || m.ConfirmQuit || m.Quitted {
			t.Fatalf("key %q on main menu must be ignored: confirm=%v quitted=%v", k, m.ConfirmQuit, m.Quitted)
		}
	}

	// Non-confirm keys (including n, N, esc, ctrl+c, down) cancel back to menu.
	for _, cancelKey := range []string{"n", "N", "esc", "ctrl+c", "down"} {
		m := NewMenuModel(false)
		nm, _ := m.Update(key("esc"))
		m = nm.(MenuModel)
		var msg tea.Msg = key(cancelKey)
		if cancelKey == "ctrl+c" {
			msg = tea.KeyMsg{Type: tea.KeyCtrlC}
		}
		nm, cmd := m.Update(msg)
		m = nm.(MenuModel)
		if cmd != nil || m.ConfirmQuit || m.Quitted {
			t.Fatalf("cancel key %q should dismiss ConfirmQuit: confirm=%v quitted=%v", cancelKey, m.ConfirmQuit, m.Quitted)
		}
	}

	// Confirm keys quit cleanly.
	for _, confirmKey := range []string{"y", "Y", "enter"} {
		m := NewMenuModel(false)
		nm, _ := m.Update(key("q"))
		m = nm.(MenuModel)
		nm, cmd := m.Update(key(confirmKey))
		m = nm.(MenuModel)
		if cmd == nil || !m.Quitted || m.Choice != ActionQuit {
			t.Fatalf("confirm key %q should quit: quitted=%v choice=%v", confirmKey, m.Quitted, m.Choice)
		}
	}
}

func TestChecklistToggleLockedCannotBeSelectedAndConfirmCancel(t *testing.T) {
	items := []ChecklistItem{
		{ID: "1", Label: "App.app", Badge: "TRASH", Bytes: 100_000, Selected: true},
		{ID: "2", Label: "Instrument Library", Badge: "PROTECTED", Bytes: 500_000, Selected: false, Locked: true, LockReason: "Logic Pro installed"},
		{ID: "3", Label: "Cache", Badge: "DIRECT", Bytes: 50_000, Selected: false},
	}
	m := NewChecklistModel("Test", "Subtitle", items)
	if !strings.Contains(m.View(), "已锁定") || !strings.Contains(m.View(), "Logic Pro installed") {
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

func TestPickerDuplicateNamesShowLocationHintsAndPath(t *testing.T) {
	apps := []macos.AppBundle{
		{
			Name:     "Loxone Config",
			BundleID: "com.codeweavers.CrossOverHelper.A",
			Path:     "/Users/demo/Applications/CrossOver/Loxone Config.app",
			Bytes:    350_000,
		},
		{
			Name:     "Loxone Config",
			BundleID: "com.codeweavers.CrossOverHelper.B",
			Path:     "/Users/demo/Applications/CrossOver/Loxone/LoxoneConfig/Loxone Config.app",
			Bytes:    300_000,
		},
		{
			Name:     "IDLE",
			BundleID: "org.python.IDLE",
			Path:     "/Applications/Python 3.14/IDLE.app",
			Bytes:    200_000,
		},
	}
	m := NewPickerModel(apps)
	view := m.View()
	if !strings.Contains(view, "~/Applications/CrossOver") {
		t.Fatalf("expected location hint for first duplicate app in view:\n%s", view)
	}
	if !strings.Contains(view, "~/Applications/CrossOver/Loxone/LoxoneConfig") {
		t.Fatalf("expected location hint for second duplicate app in view:\n%s", view)
	}
	if !strings.Contains(view, "/Users/demo/Applications/CrossOver/Loxone Config.app") {
		t.Fatalf("expected full path on highlighted row in view:\n%s", view)
	}
	// Unique app name should not get duplicate-name location hint.
	if strings.Contains(view, "(Python 3.14)") {
		t.Fatalf("did not expect duplicate location hint for unique app IDLE:\n%s", view)
	}
}

func TestPickerWrapsLongPathAndBundleIDWithinTerminalWidth(t *testing.T) {
	longID := "com.codeweavers.CrossOverHelper.3A72086B5FA91B9AD11506F19D76E057.3FC8E367A0C17C144301DC511C069A11"
	longPath := "/Users/demo/Applications/CrossOver/Loxone/LoxoneConfig/卸载Loxone Config.app"
	apps := []macos.AppBundle{
		{
			Name:     "卸载Loxone Config",
			BundleID: longID,
			Path:     longPath,
			Bytes:    389_100,
		},
	}

	for _, sz := range []struct {
		width  int
		height int
		split  bool
	}{
		{width: 100, height: 30, split: false},
		{width: 140, height: 30, split: true},
	} {
		m := NewPickerModel(apps)
		nm, cmd := m.Update(tea.WindowSizeMsg{Width: sz.width, Height: sz.height})
		if cmd == nil {
			t.Fatalf("%dx%d: expected tea.ClearScreen command on WindowSizeMsg", sz.width, sz.height)
		}
		m = nm.(PickerModel)
		view := m.View()
		lines := strings.Split(view, "\n")
		if len(lines) > sz.height {
			t.Fatalf("%dx%d: expected total lines <= %d, got %d", sz.width, sz.height, sz.height, len(lines))
		}

		var pathParts, idParts []string
		inPath, inID := false, false
		for _, line := range lines {
			if w := lipgloss.Width(line); w >= sz.width {
				t.Fatalf("%dx%d: line exceeds terminal width (<%d): width=%d line=%q", sz.width, sz.height, sz.width, w, line)
			}
			paneLine := line
			if sz.split {
				if idx := strings.Index(line, " │ "); idx >= 0 {
					paneLine = line[idx+len(" │ "):]
				} else {
					inPath, inID = false, false
					continue
				}
			}
			trimmed := strings.TrimSpace(paneLine)
			switch {
			case strings.HasPrefix(trimmed, "路径: "):
				inPath, inID = true, false
				pathParts = append(pathParts, strings.TrimPrefix(trimmed, "路径: "))
			case strings.HasPrefix(trimmed, "标识: "):
				inPath, inID = false, true
				idParts = append(idParts, strings.TrimPrefix(trimmed, "标识: "))
			case trimmed == "":
				inPath, inID = false, false
			case inPath && strings.HasPrefix(paneLine, "        "):
				pathParts = append(pathParts, trimmed)
			case inID && strings.HasPrefix(paneLine, "        "):
				idParts = append(idParts, trimmed)
			default:
				inPath, inID = false, false
			}
		}

		gotPath := strings.Join(pathParts, "")
		if gotPath != longPath {
			t.Fatalf("%dx%d: wrapped Path lost characters:\ngot:  %q\nwant: %q", sz.width, sz.height, gotPath, longPath)
		}
		gotID := strings.Join(idParts, "")
		if gotID != longID {
			t.Fatalf("%dx%d: wrapped ID lost characters:\ngot:  %q\nwant: %q", sz.width, sz.height, gotID, longID)
		}
	}
}

func TestSpaceTreeBackNavigatesToRootThenParentMenu(t *testing.T) {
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

	// Drill into child, press backspace -> returns to root WITHOUT quitting.
	m := NewSpaceTreeModel(context.Background(), rep, root, scanFn)
	nm, cmd := m.Update(key("enter"))
	m = nm.(SpaceTreeModel)
	nm, _ = m.Update(cmd())
	m = nm.(SpaceTreeModel)
	if m.CurrentDir != child {
		t.Fatalf("expected drilled into child, got %s", m.CurrentDir)
	}
	nm, cmd = m.Update(key("backspace"))
	m = nm.(SpaceTreeModel)
	nm, _ = m.Update(cmd())
	m = nm.(SpaceTreeModel)
	if m.CurrentDir != root || m.Quitted {
		t.Fatalf("expected back at root without quitting, got dir=%s quitted=%v", m.CurrentDir, m.Quitted)
	}

	// Already at root: backspace, left, h all return to parent menu (Quitted=true, Interrupted=false).
	for _, k := range []string{"backspace", "left", "h", "q", "esc"} {
		mt := m
		nm, cmd = mt.Update(key(k))
		mt = nm.(SpaceTreeModel)
		if cmd == nil || !mt.Quitted || mt.Interrupted {
			t.Fatalf("key %q at root should return to parent menu: cmd=%v quitted=%v interrupted=%v", k, cmd != nil, mt.Quitted, mt.Interrupted)
		}
	}

	// ctrl+c opens in-place quit confirmation without losing current directory.
	mc := m
	nm, cmd = mc.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	mc = nm.(SpaceTreeModel)
	if cmd != nil || !mc.ConfirmQuit || mc.Quitted || mc.Interrupted || !strings.Contains(mc.View(), "确认退出？") {
		t.Fatalf("space ctrl+c should show in-place quit confirm: confirm=%v quitted=%v interrupted=%v", mc.ConfirmQuit, mc.Quitted, mc.Interrupted)
	}
	nm, cmd = mc.Update(key("esc"))
	mc = nm.(SpaceTreeModel)
	if cmd != nil || mc.ConfirmQuit || mc.Quitted || mc.CurrentDir != root {
		t.Fatalf("canceling space quit confirm should keep current dir: dir=%s confirm=%v quitted=%v", mc.CurrentDir, mc.ConfirmQuit, mc.Quitted)
	}
	nm, _ = mc.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	mc = nm.(SpaceTreeModel)
	nm, cmd = mc.Update(key("enter"))
	mc = nm.(SpaceTreeModel)
	if cmd == nil || !mc.Quitted || !mc.Interrupted {
		t.Fatalf("confirming space quit should set Interrupted=true: quitted=%v interrupted=%v", mc.Quitted, mc.Interrupted)
	}
}

func TestChecklistAndPickerBackKeys(t *testing.T) {
	items := []ChecklistItem{{ID: "1", Label: "Item 1", Bytes: 100}}
	for _, k := range []string{"left", "backspace", "h"} {
		m := NewChecklistModel("Title", "Sub", items)
		nm, cmd := m.Update(key(k))
		m = nm.(ChecklistModel)
		if cmd == nil || !m.Canceled || m.ReturnToMenu || m.Interrupted {
			t.Fatalf("checklist key %q should go back 1 level: canceled=%v menu=%v interrupted=%v", k, m.Canceled, m.ReturnToMenu, m.Interrupted)
		}
	}
	for _, k := range []string{"q", "esc"} {
		m := NewChecklistModel("Title", "Sub", items)
		nm, cmd := m.Update(key(k))
		m = nm.(ChecklistModel)
		if cmd == nil || !m.Canceled || !m.ReturnToMenu || m.Interrupted {
			t.Fatalf("checklist key %q should return to main menu: canceled=%v menu=%v interrupted=%v", k, m.Canceled, m.ReturnToMenu, m.Interrupted)
		}
	}
	mc := NewChecklistModel("Title", "Sub", items)
	nm, cmd := mc.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	mc = nm.(ChecklistModel)
	if cmd != nil || !mc.ConfirmQuit || mc.Canceled || mc.Interrupted || !strings.Contains(mc.View(), "确认退出？") {
		t.Fatalf("checklist ctrl+c should confirm in-place: confirm=%v canceled=%v interrupted=%v", mc.ConfirmQuit, mc.Canceled, mc.Interrupted)
	}
	mc.Items[0].Selected = true
	nm, cmd = mc.Update(key("n"))
	mc = nm.(ChecklistModel)
	if cmd != nil || mc.ConfirmQuit || !mc.Items[0].Selected {
		t.Fatalf("canceling checklist quit confirm must preserve selection")
	}
	nm, _ = mc.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	mc = nm.(ChecklistModel)
	nm, cmd = mc.Update(key("y"))
	mc = nm.(ChecklistModel)
	if cmd == nil || !mc.Canceled || mc.ReturnToMenu || !mc.Interrupted {
		t.Fatalf("confirming checklist quit should set Interrupted=true: canceled=%v menu=%v interrupted=%v", mc.Canceled, mc.ReturnToMenu, mc.Interrupted)
	}

	apps := []macos.AppBundle{{Name: "Demo", Path: "/Applications/Demo.app", Bytes: 100}}
	// Non-empty filter: backspace erases filter without canceling.
	pm := NewPickerModel(apps)
	nm, _ = pm.Update(key("a"))
	pm = nm.(PickerModel)
	nm, _ = pm.Update(key("b"))
	pm = nm.(PickerModel)
	nm, cmd = pm.Update(key("backspace"))
	pm = nm.(PickerModel)
	if cmd != nil || pm.Canceled || pm.Filter != "a" {
		t.Fatalf("picker backspace with filter should erase rune: filter=%q canceled=%v", pm.Filter, pm.Canceled)
	}
	// Non-empty filter: left arrow returns to parent immediately.
	nm, cmd = pm.Update(key("left"))
	pm = nm.(PickerModel)
	if cmd == nil || !pm.Canceled || pm.Interrupted {
		t.Fatalf("picker left arrow should return to parent: canceled=%v interrupted=%v", pm.Canceled, pm.Interrupted)
	}
	// Empty filter: backspace returns to parent immediately.
	pe := NewPickerModel(apps)
	nm, cmd = pe.Update(key("backspace"))
	pe = nm.(PickerModel)
	if cmd == nil || !pe.Canceled || pe.Interrupted {
		t.Fatalf("picker backspace with empty filter should return to parent: canceled=%v interrupted=%v", pe.Canceled, pe.Interrupted)
	}
	// ctrl+c opens in-place quit confirmation without losing Filter.
	pc := NewPickerModel(apps)
	nm, _ = pc.Update(key("d"))
	pc = nm.(PickerModel)
	nm, cmd = pc.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	pc = nm.(PickerModel)
	if cmd != nil || !pc.ConfirmQuit || pc.Canceled || pc.Interrupted || !strings.Contains(pc.View(), "确认退出？") {
		t.Fatalf("picker ctrl+c should confirm in-place: confirm=%v canceled=%v interrupted=%v", pc.ConfirmQuit, pc.Canceled, pc.Interrupted)
	}
	nm, cmd = pc.Update(key("esc"))
	pc = nm.(PickerModel)
	if cmd != nil || pc.ConfirmQuit || pc.Filter != "d" {
		t.Fatalf("canceling picker quit confirm must keep filter: filter=%q confirm=%v", pc.Filter, pc.ConfirmQuit)
	}
	nm, _ = pc.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	pc = nm.(PickerModel)
	nm, cmd = pc.Update(key("enter"))
	pc = nm.(PickerModel)
	if cmd == nil || !pc.Canceled || !pc.Interrupted {
		t.Fatalf("confirming picker quit should set Interrupted=true: canceled=%v interrupted=%v", pc.Canceled, pc.Interrupted)
	}
}

func TestPickerSortBySizeDefaultAndToggle(t *testing.T) {
	apps := []macos.AppBundle{
		{Name: "AlphaSmall", Path: "/Applications/AlphaSmall.app", Bytes: 100},
		{Name: "ZetaLarge", Path: "/Applications/ZetaLarge.app", Bytes: 900},
		{Name: "CharlieTie", Path: "/Applications/CharlieTie.app", Bytes: 500},
		{Name: "BravoTie", Path: "/Applications/BravoTie.app", Bytes: 500},
	}
	m := NewPickerModel(apps)
	wantSize := []string{"ZetaLarge", "BravoTie", "CharlieTie", "AlphaSmall"}
	for i, w := range wantSize {
		if m.Filtered[i].Name != w {
			t.Fatalf("default order[%d]: got %q, want %q", i, m.Filtered[i].Name, w)
		}
	}
	if !strings.Contains(m.View(), "排序: 体积 ↓") {
		t.Fatalf("expected 排序: 体积 ↓ in view:\n%s", m.View())
	}

	// Toggle with Tab -> Name ↑.
	nm, _ := m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = nm.(PickerModel)
	if m.Sort != SortByNameAsc {
		t.Fatalf("expected SortByNameAsc after Tab")
	}
	wantName := []string{"AlphaSmall", "BravoTie", "CharlieTie", "ZetaLarge"}
	for i, w := range wantName {
		if m.Filtered[i].Name != w {
			t.Fatalf("name order[%d]: got %q, want %q", i, m.Filtered[i].Name, w)
		}
	}
	if !strings.Contains(m.View(), "排序: 名称 ↑") {
		t.Fatalf("expected 排序: 名称 ↑ in view:\n%s", m.View())
	}

	// Filtering preserves Name ↑ sort.
	nm, _ = m.Update(key("a"))
	m = nm.(PickerModel)
	if len(m.Filtered) < 2 || m.Filtered[0].Name != "AlphaSmall" {
		t.Fatalf("expected filtered list to stay alphabetical, got %+v", m.Filtered)
	}

	// Toggle back with Ctrl+S -> Size ↓.
	nm, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	m = nm.(PickerModel)
	if m.Sort != SortBySizeDesc {
		t.Fatalf("expected SortBySizeDesc after Ctrl+S")
	}
	if m.Filtered[0].Name != "ZetaLarge" {
		t.Fatalf("expected largest item first after Ctrl+S, got %q", m.Filtered[0].Name)
	}
}

func TestSpaceTreeSortToggleAndPersistAcrossDirs(t *testing.T) {
	root := t.TempDir()
	alpha := filepath.Join(root, "alpha")
	zeta := filepath.Join(root, "zeta")
	delta := filepath.Join(alpha, "delta")
	beta := filepath.Join(alpha, "beta")
	_ = os.MkdirAll(delta, 0o755)
	_ = os.MkdirAll(beta, 0o755)
	_ = os.MkdirAll(zeta, 0o755)

	rep := space.Report{
		APFS: macos.ComputeVolumeMetrics("/System/Volumes/Data", 1_000_000_000, 400_000_000, 500_000_000),
		TopDirs: []space.PathEntry{
			{Path: alpha, Bytes: 100_000_000, Exists: true},
			{Path: zeta, Bytes: 300_000_000, Exists: true},
		},
	}
	scanFn := func(_ context.Context, dir string) ([]space.PathEntry, error) {
		if dir == alpha {
			return []space.PathEntry{
				{Path: delta, Bytes: 50_000_000, Exists: true},
				{Path: beta, Bytes: 10_000_000, Exists: true},
			}, nil
		}
		return rep.TopDirs, nil
	}

	m := NewSpaceTreeModel(context.Background(), rep, root, scanFn)
	if m.Entries[0].Path != zeta || m.Entries[1].Path != alpha {
		t.Fatalf("expected default Size ↓ order (zeta, alpha), got %+v", m.Entries)
	}

	// Toggle to Name ↑.
	nm, _ := m.Update(key("s"))
	m = nm.(SpaceTreeModel)
	if m.Sort != SortByNameAsc || m.Entries[0].Path != alpha || !strings.Contains(m.View(), "排序: 名称 ↑") {
		t.Fatalf("expected Name ↑ order (alpha first) after s: sort=%v entries=%+v", m.Sort, m.Entries)
	}

	// Drill into alpha -> Name ↑ persists in loaded subdir (beta before delta).
	nm, cmd := m.Update(key("enter"))
	m = nm.(SpaceTreeModel)
	nm, _ = m.Update(cmd())
	m = nm.(SpaceTreeModel)
	if m.CurrentDir != alpha || m.Entries[0].Path != beta || m.Entries[1].Path != delta {
		t.Fatalf("expected Name ↑ persisted in subdir (beta, delta), got dir=%s entries=%+v", m.CurrentDir, m.Entries)
	}

	// Toggle back to Size ↓ (delta before beta).
	nm, _ = m.Update(key("s"))
	m = nm.(SpaceTreeModel)
	if m.Sort != SortBySizeDesc || m.Entries[0].Path != delta || m.Entries[1].Path != beta {
		t.Fatalf("expected Size ↓ order (delta, beta) after s, got %+v", m.Entries)
	}
}

func TestScrollableViewsPagination(t *testing.T) {
	const total = 35
	const page = 10

	// PickerModel pagination
	apps := make([]macos.AppBundle, total)
	for i := 0; i < total; i++ {
		apps[i] = macos.AppBundle{Name: "App", Path: filepath.Join("/Applications", strings.Repeat("a", i+1)+".app"), Bytes: uint64(total - i)}
	}
	pm := NewPickerModel(apps)
	pm.Height = page
	if v := pm.View(); !strings.Contains(v, "第 1–10 项，共 35 项") || !strings.Contains(v, "PgUp/PgDn") {
		t.Fatalf("expected pagination hint in picker view:\n%s", v)
	}
	nm, _ := pm.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	pm = nm.(PickerModel)
	if pm.Cursor != 10 || pm.Offset != 10 {
		t.Fatalf("picker PgDn: got cursor=%d offset=%d, want 10,10", pm.Cursor, pm.Offset)
	}
	nm, _ = pm.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
	pm = nm.(PickerModel)
	if pm.Cursor != 20 || pm.Offset != 20 {
		t.Fatalf("picker Ctrl+D: got cursor=%d offset=%d, want 20,20", pm.Cursor, pm.Offset)
	}
	nm, _ = pm.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	pm = nm.(PickerModel)
	nm, _ = pm.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	pm = nm.(PickerModel)
	if pm.Cursor != 34 || pm.Offset != 25 {
		t.Fatalf("picker PgDn clamp: got cursor=%d offset=%d, want 34,25", pm.Cursor, pm.Offset)
	}
	nm, _ = pm.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	pm = nm.(PickerModel)
	if pm.Cursor != 24 || pm.Offset != 15 {
		t.Fatalf("picker PgUp: got cursor=%d offset=%d, want 24,15", pm.Cursor, pm.Offset)
	}
	nm, _ = pm.Update(tea.KeyMsg{Type: tea.KeyCtrlU})
	pm = nm.(PickerModel)
	nm, _ = pm.Update(tea.KeyMsg{Type: tea.KeyCtrlU})
	pm = nm.(PickerModel)
	nm, _ = pm.Update(tea.KeyMsg{Type: tea.KeyCtrlU})
	pm = nm.(PickerModel)
	if pm.Cursor != 0 || pm.Offset != 0 {
		t.Fatalf("picker Ctrl+U clamp: got cursor=%d offset=%d, want 0,0", pm.Cursor, pm.Offset)
	}

	// SpaceTreeModel pagination
	entries := make([]space.PathEntry, total)
	for i := 0; i < total; i++ {
		entries[i] = space.PathEntry{Path: filepath.Join("/tmp", strings.Repeat("d", i+1)), Bytes: uint64(total - i)}
	}
	sm := NewSpaceTreeModel(context.Background(), space.Report{TopDirs: entries}, "/tmp", nil)
	sm.Height = page
	if v := sm.View(); !strings.Contains(v, "第 1–10 项，共 35 项") || !strings.Contains(v, "PgUp/PgDn") {
		t.Fatalf("expected pagination hint in space tree view:\n%s", v)
	}
	nm, _ = sm.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	sm = nm.(SpaceTreeModel)
	if sm.Cursor != 10 || sm.Offset != 10 {
		t.Fatalf("space PgDn: got cursor=%d offset=%d, want 10,10", sm.Cursor, sm.Offset)
	}
	nm, _ = sm.Update(tea.KeyMsg{Type: tea.KeyCtrlU})
	sm = nm.(SpaceTreeModel)
	if sm.Cursor != 0 || sm.Offset != 0 {
		t.Fatalf("space Ctrl+U: got cursor=%d offset=%d, want 0,0", sm.Cursor, sm.Offset)
	}

	// ChecklistModel pagination
	items := make([]ChecklistItem, total)
	for i := 0; i < total; i++ {
		items[i] = ChecklistItem{ID: string(rune('a' + i%26)), Label: "Item", Bytes: uint64(i)}
	}
	cm := NewChecklistModel("Title", "Sub", items)
	cm.Height = page
	if v := cm.View(); !strings.Contains(v, "第 1–10 项，共 35 项") || !strings.Contains(v, "PgUp/PgDn") {
		t.Fatalf("expected pagination hint in checklist view:\n%s", v)
	}
	nm, _ = cm.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
	cm = nm.(ChecklistModel)
	if cm.Cursor != 10 || cm.Offset != 10 {
		t.Fatalf("checklist Ctrl+D: got cursor=%d offset=%d, want 10,10", cm.Cursor, cm.Offset)
	}
	nm, _ = cm.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	cm = nm.(ChecklistModel)
	if cm.Cursor != 0 || cm.Offset != 0 {
		t.Fatalf("checklist PgUp: got cursor=%d offset=%d, want 0,0", cm.Cursor, cm.Offset)
	}
}

func TestConfirmModelSingleKeyAndQuitConfirm(t *testing.T) {
	// y and Y confirm immediately.
	for _, k := range []string{"y", "Y"} {
		m := NewConfirmModel("继续？")
		if v := m.View(); !strings.Contains(v, "继续？") || !strings.Contains(v, "[y] 确认") {
			t.Fatalf("unexpected initial ConfirmModel view: %q", v)
		}
		nm, cmd := m.Update(key(k))
		m = nm.(ConfirmModel)
		if cmd == nil || !m.Confirmed || m.Canceled || m.Interrupted {
			t.Fatalf("confirm key %q should confirm immediately: confirmed=%v canceled=%v interrupted=%v", k, m.Confirmed, m.Canceled, m.Interrupted)
		}
	}

	// n, N, esc, left, backspace, q, enter cancel immediately without extra Enter.
	for _, k := range []string{"n", "N", "esc", "left", "backspace", "q", "enter"} {
		m := NewConfirmModel("继续？")
		nm, cmd := m.Update(key(k))
		m = nm.(ConfirmModel)
		if cmd == nil || m.Confirmed || !m.Canceled || m.Interrupted {
			t.Fatalf("cancel key %q should cancel immediately: confirmed=%v canceled=%v interrupted=%v", k, m.Confirmed, m.Canceled, m.Interrupted)
		}
	}

	// ctrl+c opens in-place quit confirmation; canceling restores prompt.
	for _, cancelKey := range []string{"n", "esc"} {
		m := NewConfirmModel("继续？")
		nm, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
		m = nm.(ConfirmModel)
		if cmd != nil || !m.ConfirmQuit || m.Confirmed || m.Canceled || m.Interrupted || !strings.Contains(m.View(), "确认退出？") {
			t.Fatalf("ctrl+c should show in-place quit confirm: confirm=%v confirmed=%v canceled=%v interrupted=%v view=%q", m.ConfirmQuit, m.Confirmed, m.Canceled, m.Interrupted, m.View())
		}
		nm, cmd = m.Update(key(cancelKey))
		m = nm.(ConfirmModel)
		if cmd != nil || m.ConfirmQuit || m.Confirmed || m.Canceled || !strings.Contains(m.View(), "继续？") {
			t.Fatalf("cancel key %q should restore ConfirmModel prompt: confirm=%v view=%q", cancelKey, m.ConfirmQuit, m.View())
		}
	}

	// ctrl+c -> y or enter quits with Interrupted=true and Canceled=true.
	for _, confirmQuitKey := range []string{"y", "enter"} {
		m := NewConfirmModel("继续？")
		nm, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
		m = nm.(ConfirmModel)
		nm, cmd := m.Update(key(confirmQuitKey))
		m = nm.(ConfirmModel)
		if cmd == nil || !m.Interrupted || !m.Canceled || m.Confirmed {
			t.Fatalf("ctrl+c then %q should interrupt: confirmed=%v canceled=%v interrupted=%v", confirmQuitKey, m.Confirmed, m.Canceled, m.Interrupted)
		}
	}
}

func TestReturnPromptModelKeysAndQuitConfirm(t *testing.T) {
	// Navigation keys return immediately.
	for _, k := range []string{"enter", "esc", "left", "backspace", "q", " "} {
		m := NewReturnPromptModel()
		if v := m.View(); !strings.Contains(v, "返回主菜单") {
			t.Fatalf("unexpected initial ReturnPromptModel view: %q", v)
		}
		nm, cmd := m.Update(key(k))
		m = nm.(ReturnPromptModel)
		if cmd == nil || !m.Done || m.Interrupted {
			t.Fatalf("return key %q should finish immediately: done=%v interrupted=%v", k, m.Done, m.Interrupted)
		}
	}

	// ctrl+c opens in-place quit confirmation; canceling restores prompt.
	for _, cancelKey := range []string{"esc", "n"} {
		m := NewReturnPromptModel()
		nm, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
		m = nm.(ReturnPromptModel)
		if cmd != nil || !m.ConfirmQuit || m.Done || m.Interrupted || !strings.Contains(m.View(), "确认退出？") {
			t.Fatalf("ctrl+c should show in-place quit confirm: confirm=%v done=%v interrupted=%v view=%q", m.ConfirmQuit, m.Done, m.Interrupted, m.View())
		}
		nm, cmd = m.Update(key(cancelKey))
		m = nm.(ReturnPromptModel)
		if cmd != nil || m.ConfirmQuit || m.Done || !strings.Contains(m.View(), "返回主菜单") {
			t.Fatalf("cancel key %q should restore ReturnPromptModel prompt: confirm=%v view=%q", cancelKey, m.ConfirmQuit, m.View())
		}
	}

	// ctrl+c -> y or enter quits with Interrupted=true.
	for _, confirmQuitKey := range []string{"y", "enter"} {
		m := NewReturnPromptModel()
		nm, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
		m = nm.(ReturnPromptModel)
		nm, cmd := m.Update(key(confirmQuitKey))
		m = nm.(ReturnPromptModel)
		if cmd == nil || !m.Done || !m.Interrupted {
			t.Fatalf("ctrl+c then %q should interrupt: done=%v interrupted=%v", confirmQuitKey, m.Done, m.Interrupted)
		}
	}
}

func TestLoadingModelTickDoneCancelAndQuitConfirm(t *testing.T) {
	m := NewLoadingModel("macdr space — 空间分析", "正在扫描...")
	v := m.View()
	if !strings.Contains(v, "macdr space — 空间分析") || !strings.Contains(v, "正在扫描...") || !strings.Contains(v, spinnerFrames[0]) || !strings.Contains(v, "取消并返回") {
		t.Fatalf("unexpected initial LoadingModel view:\n%s", v)
	}

	// Tick advances frame and schedules next tick.
	nm, cmd := m.Update(loadingTickMsg(time.Now()))
	m = nm.(LoadingModel)
	if m.Frame != 1 || cmd == nil {
		t.Fatalf("expected frame=1 and non-nil tick cmd, got frame=%d cmd=%v", m.Frame, cmd != nil)
	}

	// Done sets Done and quits; subsequent tick stops ticking.
	nm, cmd = m.Update(loadingDoneMsg{err: nil})
	m = nm.(LoadingModel)
	if !m.Done || cmd == nil || m.TaskErr != nil {
		t.Fatalf("expected Done=true and quit cmd, got done=%v err=%v", m.Done, m.TaskErr)
	}
	nm, cmd = m.Update(loadingTickMsg(time.Now()))
	m = nm.(LoadingModel)
	if cmd != nil {
		t.Fatalf("expected no further tick cmd after Done")
	}

	// Done preserves task error.
	sampleErr := errors.New("boom")
	me := NewLoadingModel("title", "msg")
	nm, _ = me.Update(loadingDoneMsg{err: sampleErr})
	me = nm.(LoadingModel)
	if !errors.Is(me.TaskErr, sampleErr) {
		t.Fatalf("expected TaskErr=%v, got %v", sampleErr, me.TaskErr)
	}

	// Esc, left, backspace, q cancel and invoke cancelFn without Interrupted.
	for _, k := range []string{"esc", "left", "backspace", "q"} {
		canceled := false
		mc := NewLoadingModel("title", "msg")
		mc.cancelFn = func() { canceled = true }
		nm, cmd := mc.Update(key(k))
		mc = nm.(LoadingModel)
		if cmd == nil || !mc.Canceled || mc.Interrupted || !canceled {
			t.Fatalf("key %q should cancel task: canceled=%v interrupted=%v fnCalled=%v", k, mc.Canceled, mc.Interrupted, canceled)
		}
	}

	// ctrl+c opens in-place quit confirm without canceling task; n/esc dismisses back to spinner.
	for _, dismissKey := range []string{"n", "esc"} {
		canceled := false
		mq := NewLoadingModel("title", "msg")
		mq.cancelFn = func() { canceled = true }
		nm, cmd := mq.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
		mq = nm.(LoadingModel)
		if cmd != nil || !mq.ConfirmQuit || mq.Canceled || mq.Interrupted || canceled || !strings.Contains(mq.View(), "确认退出？") {
			t.Fatalf("ctrl+c should show in-place quit confirm: confirm=%v canceled=%v interrupted=%v fnCalled=%v view=%q", mq.ConfirmQuit, mq.Canceled, mq.Interrupted, canceled, mq.View())
		}
		nm, cmd = mq.Update(key(dismissKey))
		mq = nm.(LoadingModel)
		if cmd != nil || mq.ConfirmQuit || mq.Canceled || mq.Interrupted || canceled || !strings.Contains(mq.View(), "取消并返回") {
			t.Fatalf("dismiss key %q should restore loading view: confirm=%v view=%q", dismissKey, mq.ConfirmQuit, mq.View())
		}
	}

	// ctrl+c -> y/enter interrupts and calls cancelFn.
	for _, confirmKey := range []string{"y", "enter"} {
		canceled := false
		mq := NewLoadingModel("title", "msg")
		mq.cancelFn = func() { canceled = true }
		nm, _ := mq.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
		mq = nm.(LoadingModel)
		nm, cmd := mq.Update(key(confirmKey))
		mq = nm.(LoadingModel)
		if cmd == nil || !mq.Interrupted || !canceled {
			t.Fatalf("ctrl+c then %q should interrupt and cancel: interrupted=%v fnCalled=%v", confirmKey, mq.Interrupted, canceled)
		}
	}
}

func TestRunWithLoadingNonTTYPassthrough(t *testing.T) {
	val, err := RunWithLoading(context.Background(), "t", "m", func(_ context.Context) (int, error) {
		return 42, nil
	})
	if err != nil || val != 42 {
		t.Fatalf("expected (42, nil), got (%d, %v)", val, err)
	}

	wantErr := errors.New("task failed")
	val, err = RunWithLoading(context.Background(), "t", "m", func(_ context.Context) (int, error) {
		return 0, wantErr
	})
	if !errors.Is(err, wantErr) || val != 0 {
		t.Fatalf("expected (0, %v), got (%d, %v)", wantErr, val, err)
	}
}

func TestMenuModelRestoresInitialSelection(t *testing.T) {
	m := NewMenuModelWithSelection(false, ActionUninstall)
	if m.Cursor != 3 {
		t.Fatalf("expected cursor=3 (ActionUninstall), got %d", m.Cursor)
	}
	nm, cmd := m.Update(key("enter"))
	m = nm.(MenuModel)
	if cmd == nil || m.Choice != ActionUninstall {
		t.Fatalf("expected ActionUninstall on enter, got %v", m.Choice)
	}

	mq := NewMenuModelWithSelection(false, ActionQuit)
	if mq.Cursor != 0 {
		t.Fatalf("expected default cursor=0 for ActionQuit, got %d", mq.Cursor)
	}
}

func TestPickerModelPreservesStateAcrossReopen(t *testing.T) {
	apps := make([]macos.AppBundle, 25)
	for i := 0; i < 25; i++ {
		name := "App" + string(rune('A'+i))
		apps[i] = macos.AppBundle{
			Name:  name,
			Path:  filepath.Join("/Applications", name+".app"),
			Bytes: uint64((25 - i) * 1000),
		}
	}
	m := NewPickerModel(apps)
	// Switch sort to Name ↑, type filter "app", paginate down, and move cursor down.
	nm, _ := m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m = nm.(PickerModel)
	for _, r := range []string{"a", "p", "p"} {
		nm, _ = m.Update(key(r))
		m = nm.(PickerModel)
	}
	nm, _ = m.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	m = nm.(PickerModel)
	nm, _ = m.Update(key("down"))
	m = nm.(PickerModel)
	if m.Cursor == 0 || m.Offset == 0 {
		t.Fatalf("expected non-zero cursor and offset before reopen, got cursor=%d offset=%d", m.Cursor, m.Offset)
	}
	wantApp := m.Filtered[m.Cursor]
	st := m.State()

	reopened := NewPickerModelWithState(apps, st)
	if reopened.Filter != st.Filter || reopened.Sort != st.Sort || reopened.Cursor != st.Cursor || reopened.Offset != st.Offset {
		t.Fatalf("state mismatch on reopen: got=%+v want=%+v", reopened.State(), st)
	}
	if reopened.Filtered[reopened.Cursor].Path != wantApp.Path {
		t.Fatalf("selected app mismatch: got=%s want=%s", reopened.Filtered[reopened.Cursor].Path, wantApp.Path)
	}

	// Out-of-range cursor/offset clamps safely.
	clamped := NewPickerModelWithState(apps, PickerState{Cursor: 999, Offset: 999})
	if clamped.Cursor != len(clamped.Filtered)-1 || clamped.Offset != len(clamped.Filtered)-pickerPageSize {
		t.Fatalf("expected clamped cursor/offset, got cursor=%d offset=%d", clamped.Cursor, clamped.Offset)
	}
}

func TestSpaceTreePreservesCursorAndOffsetOnBack(t *testing.T) {
	root := t.TempDir()
	alpha := filepath.Join(root, "alpha")
	beta := filepath.Join(root, "beta")
	gamma := filepath.Join(root, "gamma")
	child := filepath.Join(gamma, "sub")
	for _, d := range []string{alpha, beta, gamma, child} {
		_ = os.MkdirAll(d, 0o755)
	}
	rootEntries := []space.PathEntry{
		{Path: alpha, Bytes: 100_000_000, Exists: true},
		{Path: beta, Bytes: 300_000_000, Exists: true},
		{Path: gamma, Bytes: 200_000_000, Exists: true},
	}
	rep := space.Report{
		APFS:    macos.ComputeVolumeMetrics("/System/Volumes/Data", 1_000_000_000, 400_000_000, 500_000_000),
		TopDirs: rootEntries,
	}
	scanFn := func(_ context.Context, dir string) ([]space.PathEntry, error) {
		if dir == gamma {
			return []space.PathEntry{{Path: child, Bytes: 50_000_000, Exists: true}}, nil
		}
		out := make([]space.PathEntry, len(rootEntries))
		copy(out, rootEntries)
		return out, nil
	}

	// Without toggling sort: default Size ↓ order is beta(0), gamma(1), alpha(2).
	m := NewSpaceTreeModel(context.Background(), rep, root, scanFn)
	nm, _ := m.Update(key("down"))
	m = nm.(SpaceTreeModel)
	if m.Cursor != 1 || m.Entries[m.Cursor].Path != gamma {
		t.Fatalf("expected cursor on gamma(1), got cursor=%d path=%s", m.Cursor, m.Entries[m.Cursor].Path)
	}
	nm, cmd := m.Update(key("enter"))
	m = nm.(SpaceTreeModel)
	nm, _ = m.Update(cmd())
	m = nm.(SpaceTreeModel)
	nm, cmd = m.Update(key("backspace"))
	m = nm.(SpaceTreeModel)
	nm, _ = m.Update(cmd())
	m = nm.(SpaceTreeModel)
	if m.CurrentDir != root || m.Cursor != 1 || m.Entries[m.Cursor].Path != gamma {
		t.Fatalf("expected back at root on gamma(1), got dir=%s cursor=%d path=%s", m.CurrentDir, m.Cursor, m.Entries[m.Cursor].Path)
	}

	// With sort toggle inside subdir: gamma moves to index 2 under Name ↑, yet cursor still lands on gamma.
	nm, cmd = m.Update(key("enter"))
	m = nm.(SpaceTreeModel)
	nm, _ = m.Update(cmd())
	m = nm.(SpaceTreeModel)
	nm, _ = m.Update(key("s"))
	m = nm.(SpaceTreeModel)
	nm, cmd = m.Update(key("backspace"))
	m = nm.(SpaceTreeModel)
	nm, _ = m.Update(cmd())
	m = nm.(SpaceTreeModel)
	if m.CurrentDir != root || m.Cursor != 2 || m.Entries[m.Cursor].Path != gamma {
		t.Fatalf("expected back at root on gamma(2) after sort toggle, got dir=%s cursor=%d path=%s", m.CurrentDir, m.Cursor, m.Entries[m.Cursor].Path)
	}
}

func TestPasswordModelMaskRetryCancelAndQuitConfirm(t *testing.T) {
	items := []string{"/Applications/Demo.app", "pkgutil --forget com.example.demo"}
	m := NewPasswordModel("需要管理员权限", items, func(pw []byte) error {
		if string(pw) == "secret" {
			return nil
		}
		return errors.New("bad password")
	})

	// Typing masks characters with bullets and never leaks plaintext.
	for _, r := range []string{"s", "e", "c", "r", "e", "t"} {
		nm, _ := m.Update(key(r))
		m = nm.(PasswordModel)
	}
	v := m.View()
	if strings.Contains(v, "secret") || !strings.Contains(v, "••••••") {
		t.Fatalf("expected masked password without plaintext leak, got:\n%s", v)
	}
	// Backspace removes one character.
	nm, _ := m.Update(key("backspace"))
	m = nm.(PasswordModel)
	if !strings.Contains(m.View(), "•••••_") || strings.Contains(m.View(), "••••••") {
		t.Fatalf("expected 5 bullets after backspace, got:\n%s", m.View())
	}

	// Empty submit shows inline validation error without incrementing attempts.
	me := NewPasswordModel("t", nil, nil)
	nm, cmd := me.Update(key("enter"))
	me = nm.(PasswordModel)
	if cmd != nil || me.Attempts != 0 || !strings.Contains(me.View(), "请输入密码") {
		t.Fatalf("expected empty password prompt error, attempts=%d view=%q", me.Attempts, me.View())
	}

	// Wrong password retries up to MaxAttempts and clears input each time.
	mw := NewPasswordModel("t", items, func(_ []byte) error {
		return errors.New("wrong")
	})
	for attempt := 1; attempt <= 3; attempt++ {
		nm, _ = mw.Update(key("x"))
		mw = nm.(PasswordModel)
		nm, cmd = mw.Update(key("enter"))
		mw = nm.(PasswordModel)
		if cmd == nil || !mw.Validating {
			t.Fatalf("attempt %d: expected async validation cmd", attempt)
		}
		nm, cmd = mw.Update(cmd())
		mw = nm.(PasswordModel)
		if mw.Validating {
			t.Fatalf("attempt %d: expected Validating=false after result", attempt)
		}
		if attempt < 3 {
			if mw.Canceled || mw.Attempts != attempt || !strings.Contains(mw.ErrMsg, "剩余") {
				t.Fatalf("attempt %d: unexpected state attempts=%d canceled=%v err=%q", attempt, mw.Attempts, mw.Canceled, mw.ErrMsg)
			}
		} else {
			if cmd == nil || !mw.Canceled || mw.Authenticated || mw.Attempts != 3 {
				t.Fatalf("attempt 3 should cancel: attempts=%d canceled=%v auth=%v", mw.Attempts, mw.Canceled, mw.Authenticated)
			}
		}
	}

	// ErrSudoTicketNotCached shows clear sudoers message.
	mn := NewPasswordModel("t", items, func(_ []byte) error {
		return macos.ErrSudoTicketNotCached
	})
	nm, _ = mn.Update(key("p"))
	mn = nm.(PasswordModel)
	nm, cmd = mn.Update(key("enter"))
	mn = nm.(PasswordModel)
	nm, _ = mn.Update(cmd())
	mn = nm.(PasswordModel)
	if !strings.Contains(mn.ErrMsg, "timestamp_timeout=0") || mn.Attempts != mn.MaxAttempts {
		t.Fatalf("expected sudoers non-cache message, got err=%q attempts=%d", mn.ErrMsg, mn.Attempts)
	}

	// Valid password authenticates and quits.
	mv := NewPasswordModel("t", items, func(pw []byte) error {
		if string(pw) != "ok" {
			return errors.New("bad")
		}
		return nil
	})
	nm, _ = mv.Update(key("o"))
	mv = nm.(PasswordModel)
	nm, _ = mv.Update(key("k"))
	mv = nm.(PasswordModel)
	nm, cmd = mv.Update(key("enter"))
	mv = nm.(PasswordModel)
	nm, cmd = mv.Update(cmd())
	mv = nm.(PasswordModel)
	if cmd == nil || !mv.Authenticated || mv.Canceled || mv.Interrupted {
		t.Fatalf("expected Authenticated=true, got auth=%v canceled=%v interrupted=%v", mv.Authenticated, mv.Canceled, mv.Interrupted)
	}

	// Esc and Left cancel cleanly without Interrupted.
	for _, k := range []string{"esc", "left"} {
		mc := NewPasswordModel("t", items, nil)
		nm, _ = mc.Update(key("a"))
		mc = nm.(PasswordModel)
		nm, cmd = mc.Update(key(k))
		mc = nm.(PasswordModel)
		if cmd == nil || !mc.Canceled || mc.Interrupted || len(mc.input) != 0 {
			t.Fatalf("key %q should cancel and clear input: canceled=%v interrupted=%v len=%d", k, mc.Canceled, mc.Interrupted, len(mc.input))
		}
	}

	// Ctrl+C confirms quit in-place; n/Esc dismisses; y/Enter interrupts.
	for _, dismiss := range []string{"n", "esc"} {
		mq := NewPasswordModel("t", items, nil)
		nm, cmd = mq.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
		mq = nm.(PasswordModel)
		if cmd != nil || !mq.ConfirmQuit || !strings.Contains(mq.View(), "确认退出？") {
			t.Fatalf("ctrl+c should show in-place quit confirm")
		}
		nm, cmd = mq.Update(key(dismiss))
		mq = nm.(PasswordModel)
		if cmd != nil || mq.ConfirmQuit || mq.Canceled {
			t.Fatalf("dismiss key %q should return to password prompt", dismiss)
		}
	}
	for _, confirm := range []string{"y", "enter"} {
		mq := NewPasswordModel("t", items, nil)
		nm, _ = mq.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
		mq = nm.(PasswordModel)
		nm, cmd = mq.Update(key(confirm))
		mq = nm.(PasswordModel)
		if cmd == nil || !mq.Interrupted || !mq.Canceled {
			t.Fatalf("ctrl+c then %q should interrupt", confirm)
		}
	}

	// Non-TTY RunPasswordPrompt fails closed.
	ok, err := RunPasswordPrompt("t", items, nil)
	if ok || err == nil {
		t.Fatalf("expected non-TTY RunPasswordPrompt to fail closed, got ok=%v err=%v", ok, err)
	}
}

func TestReportModelScrollReturnConfirmAndQuitConfirm(t *testing.T) {
	lines := make([]string, 40)
	for i := range lines {
		lines[i] = fmt.Sprintf("Line %02d: sample report content", i+1)
	}
	content := strings.Join(lines, "\n")

	m := NewReportModel("报告标题", content, "")
	m.Height = 10
	v := m.View()
	if !strings.Contains(v, "报告标题") || !strings.Contains(v, "Line 01:") || !strings.Contains(v, "第 1–10 行，共 40 行") {
		t.Fatalf("unexpected initial ReportModel view:\n%s", v)
	}

	nm, _ := m.Update(key("down"))
	m = nm.(ReportModel)
	nm, _ = m.Update(key("j"))
	m = nm.(ReportModel)
	if m.Offset != 2 {
		t.Fatalf("expected offset=2 after down/j, got %d", m.Offset)
	}
	nm, _ = m.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	m = nm.(ReportModel)
	if m.Offset != 12 {
		t.Fatalf("expected offset=12 after PgDn, got %d", m.Offset)
	}
	nm, _ = m.Update(key("G"))
	m = nm.(ReportModel)
	if m.Offset != 30 {
		t.Fatalf("expected offset=30 at end, got %d", m.Offset)
	}
	nm, _ = m.Update(key("up"))
	m = nm.(ReportModel)
	nm, _ = m.Update(key("k"))
	m = nm.(ReportModel)
	if m.Offset != 28 {
		t.Fatalf("expected offset=28 after up/k, got %d", m.Offset)
	}
	nm, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlU})
	m = nm.(ReportModel)
	if m.Offset != 18 {
		t.Fatalf("expected offset=18 after Ctrl+U, got %d", m.Offset)
	}
	nm, _ = m.Update(key("g"))
	m = nm.(ReportModel)
	if m.Offset != 0 {
		t.Fatalf("expected offset=0 at home, got %d", m.Offset)
	}

	// WindowSizeMsg clears screen and wraps long lines within width.
	mw := NewReportModel("Wrap", strings.Repeat("abcdefghij", 10), "")
	nm, cmd := mw.Update(tea.WindowSizeMsg{Width: 40, Height: 20})
	if cmd == nil {
		t.Fatalf("expected ClearScreen cmd on WindowSizeMsg")
	}
	mw = nm.(ReportModel)
	for _, line := range strings.Split(mw.View(), "\n") {
		if w := lipgloss.Width(line); w > 40 && !strings.Contains(line, "滚动") {
			t.Fatalf("report body line exceeds width 40: width=%d line=%q", w, line)
		}
	}

	// Return-only mode keys.
	for _, k := range []string{"enter", "esc", "left", "backspace", "q", " "} {
		mr := NewReportModel("t", "body", "")
		nm, cmd := mr.Update(key(k))
		mr = nm.(ReportModel)
		if cmd == nil || !mr.Done || mr.Interrupted {
			t.Fatalf("return key %q failed: done=%v interrupted=%v", k, mr.Done, mr.Interrupted)
		}
	}

	// Confirm mode keys.
	for _, k := range []string{"y", "Y"} {
		mc := NewReportModel("t", "body", "是否执行？")
		nm, cmd := mc.Update(key(k))
		mc = nm.(ReportModel)
		if cmd == nil || !mc.Confirmed || mc.Canceled || mc.Interrupted {
			t.Fatalf("confirm key %q failed: confirmed=%v canceled=%v interrupted=%v", k, mc.Confirmed, mc.Canceled, mc.Interrupted)
		}
	}
	for _, k := range []string{"n", "N", "esc", "left", "backspace", "q", "enter"} {
		mc := NewReportModel("t", "body", "是否执行？")
		nm, cmd := mc.Update(key(k))
		mc = nm.(ReportModel)
		if cmd == nil || mc.Confirmed || !mc.Canceled || mc.Interrupted {
			t.Fatalf("cancel key %q failed: confirmed=%v canceled=%v interrupted=%v", k, mc.Confirmed, mc.Canceled, mc.Interrupted)
		}
	}

	// Ctrl+C confirms quit in-place while preserving Offset on cancel.
	mq := NewReportModel("t", content, "是否执行？")
	mq.Height = 10
	nm, _ = mq.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
	mq = nm.(ReportModel)
	nm, cmd = mq.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	mq = nm.(ReportModel)
	if cmd != nil || !mq.ConfirmQuit || !strings.Contains(mq.View(), "确认退出？") {
		t.Fatalf("ctrl+c should show in-place quit confirm")
	}
	nm, cmd = mq.Update(key("esc"))
	mq = nm.(ReportModel)
	if cmd != nil || mq.ConfirmQuit || mq.Done || mq.Offset != 10 {
		t.Fatalf("dismissing quit confirm should preserve offset=10: offset=%d done=%v", mq.Offset, mq.Done)
	}
	nm, _ = mq.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	mq = nm.(ReportModel)
	nm, cmd = mq.Update(key("enter"))
	mq = nm.(ReportModel)
	if cmd == nil || !mq.Interrupted || !mq.Done {
		t.Fatalf("ctrl+c then enter should interrupt")
	}
}

func TestPickerAndChecklistZeroLayoutShiftOnCursorMove(t *testing.T) {
	findRow := func(lines []string, needle string, split bool) int {
		for i, line := range lines {
			left := line
			if split {
				if idx := strings.Index(line, " │ "); idx >= 0 {
					left = line[:idx]
				} else {
					continue
				}
			} else if strings.HasPrefix(strings.TrimSpace(line), "─── ") {
				break
			}
			if strings.Contains(left, needle) {
				return i
			}
		}
		return -1
	}

	apps := []macos.AppBundle{
		{Name: "AppA", BundleID: "com.example.a", Path: "/Applications/AppA.app", Bytes: 4000},
		{Name: "AppB", BundleID: "com.example.b", Path: "/Applications/AppB.app", Bytes: 3000},
		{Name: "AppC", BundleID: "com.example.c", Path: "/Applications/AppC.app", Bytes: 2000},
		{Name: "AppD", BundleID: "com.example.d", Path: "/Applications/AppD.app", Bytes: 1000},
	}
	for _, sz := range []struct {
		width, height int
		split         bool
	}{
		{94, 26, false},
		{140, 30, true},
	} {
		pm := NewPickerModel(apps)
		nm, _ := pm.Update(tea.WindowSizeMsg{Width: sz.width, Height: sz.height})
		pm = nm.(PickerModel)
		v0 := pm.View()
		if sz.split && !strings.Contains(v0, " │ ") {
			t.Fatalf("picker %dx%d expected side-by-side separator │", sz.width, sz.height)
		}
		if !sz.split && !strings.Contains(v0, "─── 当前应用详情 ") {
			t.Fatalf("picker %dx%d expected bottom detail divider", sz.width, sz.height)
		}
		lines0 := strings.Split(v0, "\n")
		baseA := findRow(lines0, "AppA", sz.split)
		baseB := findRow(lines0, "AppB", sz.split)
		baseC := findRow(lines0, "AppC", sz.split)
		if baseA < 0 || baseB != baseA+1 || baseC != baseA+2 {
			t.Fatalf("picker %dx%d rows not contiguous single-line: A=%d B=%d C=%d", sz.width, sz.height, baseA, baseB, baseC)
		}
		for step := 1; step <= 2; step++ {
			nm, _ = pm.Update(key("down"))
			pm = nm.(PickerModel)
			v := pm.View()
			lines := strings.Split(v, "\n")
			for _, line := range lines {
				if w := lipgloss.Width(line); w >= sz.width {
					t.Fatalf("picker %dx%d line too wide (%d): %q", sz.width, sz.height, w, line)
				}
			}
			if findRow(lines, "AppA", sz.split) != baseA ||
				findRow(lines, "AppB", sz.split) != baseB ||
				findRow(lines, "AppC", sz.split) != baseC {
				t.Fatalf("picker %dx%d row shifted on cursor=%d", sz.width, sz.height, pm.Cursor)
			}
			if !strings.Contains(v, apps[step].BundleID) {
				t.Fatalf("picker %dx%d detail pane missing %s on cursor=%d", sz.width, sz.height, apps[step].BundleID, pm.Cursor)
			}
		}
	}

	items := []ChecklistItem{
		{ID: "1", Label: "ItemOne.app", Detail: "app bundle detail one", Badge: "TRASH", Bytes: 4000, Selected: true},
		{ID: "2", Label: "SharedLib", Badge: "PROTECTED", Bytes: 3000, Locked: true, LockReason: "Logic Pro installed"},
		{ID: "3", Label: "ItemThree.plist", Detail: "preferences detail three", Badge: "DIRECT", Bytes: 2000},
		{ID: "4", Label: "ItemFour.cache", Detail: "cache detail four", Badge: "DIRECT", Bytes: 1000},
	}
	for _, sz := range []struct {
		width, height int
		split         bool
	}{
		{94, 26, false},
		{140, 30, true},
	} {
		cm := NewChecklistModel("清单标题", "副标题", items)
		nm, _ := cm.Update(tea.WindowSizeMsg{Width: sz.width, Height: sz.height})
		cm = nm.(ChecklistModel)
		v0 := cm.View()
		if sz.split && !strings.Contains(v0, " │ ") {
			t.Fatalf("checklist %dx%d expected side-by-side separator │", sz.width, sz.height)
		}
		if !sz.split && !strings.Contains(v0, "─── 当前项详情 ") {
			t.Fatalf("checklist %dx%d expected bottom detail divider", sz.width, sz.height)
		}
		lines0 := strings.Split(v0, "\n")
		base1 := findRow(lines0, "ItemOne.app", sz.split)
		base2 := findRow(lines0, "SharedLib", sz.split)
		base3 := findRow(lines0, "ItemThree.plist", sz.split)
		if base1 < 0 || base2 != base1+1 || base3 != base1+2 {
			t.Fatalf("checklist %dx%d rows not contiguous single-line: 1=%d 2=%d 3=%d", sz.width, sz.height, base1, base2, base3)
		}
		wantDetail := []string{"app bundle detail one", "Logic Pro installed", "preferences detail three"}
		for step := 1; step <= 2; step++ {
			nm, _ = cm.Update(key("down"))
			cm = nm.(ChecklistModel)
			v := cm.View()
			lines := strings.Split(v, "\n")
			for _, line := range lines {
				if w := lipgloss.Width(line); w >= sz.width {
					t.Fatalf("checklist %dx%d line too wide (%d): %q", sz.width, sz.height, w, line)
				}
			}
			if findRow(lines, "ItemOne.app", sz.split) != base1 ||
				findRow(lines, "SharedLib", sz.split) != base2 ||
				findRow(lines, "ItemThree.plist", sz.split) != base3 {
				t.Fatalf("checklist %dx%d row shifted on cursor=%d", sz.width, sz.height, cm.Cursor)
			}
			if !strings.Contains(v, wantDetail[step]) {
				t.Fatalf("checklist %dx%d detail pane missing %q on cursor=%d", sz.width, sz.height, wantDetail[step], cm.Cursor)
			}
		}
	}
}

func TestSideBySideDetailAlignsWithCursorAndClampsAtBottom(t *testing.T) {
	splitLines := func(view string) []struct{ left, right string } {
		var out []struct{ left, right string }
		for _, line := range strings.Split(view, "\n") {
			if idx := strings.Index(line, " │ "); idx >= 0 {
				out = append(out, struct{ left, right string }{
					left:  line[:idx],
					right: line[idx+len(" │ "):],
				})
			}
		}
		return out
	}

	// Picker: 12 apps on 140x30 (all 12 visible).
	apps := make([]macos.AppBundle, 12)
	for i := range apps {
		name := fmt.Sprintf("App%02d", i)
		apps[i] = macos.AppBundle{
			Name:     name,
			BundleID: fmt.Sprintf("com.example.app%02d", i),
			Path:     fmt.Sprintf("/Applications/%s.app", name),
			Bytes:    uint64((12 - i) * 1000),
		}
	}
	pm := NewPickerModel(apps)
	nm, _ := pm.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	pm = nm.(PickerModel)
	for i := 0; i < 5; i++ {
		nm, _ = pm.Update(key("down"))
		pm = nm.(PickerModel)
	}
	rows := splitLines(pm.View())
	if len(rows) != 12 {
		t.Fatalf("expected 12 side-by-side rows in picker, got %d", len(rows))
	}
	if !strings.Contains(rows[5].left, "App05") || !strings.Contains(rows[5].right, "名称: App05") {
		t.Fatalf("expected right detail aligned on cursor row 5, got left=%q right=%q", rows[5].left, rows[5].right)
	}
	for i := 0; i < 6; i++ {
		nm, _ = pm.Update(key("down"))
		pm = nm.(PickerModel)
	}
	rows = splitLines(pm.View())
	if len(rows) != 12 {
		t.Fatalf("expected picker rows to stay 12 at bottom, got %d", len(rows))
	}
	lastRight := -1
	for i, r := range rows {
		if strings.TrimSpace(r.right) != "" {
			lastRight = i
		}
	}
	if lastRight != 11 || !strings.Contains(rows[11].right, "com.example.app11") {
		t.Fatalf("expected picker detail clamped to bottom row 11, lastRight=%d row11=%q", lastRight, rows[11].right)
	}

	// Checklist: 12 items on 140x30.
	items := make([]ChecklistItem, 12)
	for i := range items {
		items[i] = ChecklistItem{
			ID:     fmt.Sprintf("%d", i),
			Label:  fmt.Sprintf("Item%02d", i),
			Detail: fmt.Sprintf("detail-%02d", i),
			Badge:  "TRASH",
			Bytes:  uint64((12 - i) * 1000),
		}
	}
	cm := NewChecklistModel("标题", "副标题", items)
	nm, _ = cm.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	cm = nm.(ChecklistModel)
	for i := 0; i < 6; i++ {
		nm, _ = cm.Update(key("down"))
		cm = nm.(ChecklistModel)
	}
	crows := splitLines(cm.View())
	if len(crows) != 12 {
		t.Fatalf("expected 12 side-by-side rows in checklist, got %d", len(crows))
	}
	if !strings.Contains(crows[6].left, "Item06") || !strings.Contains(crows[6].right, "路径: Item06") {
		t.Fatalf("expected checklist detail aligned on cursor row 6, got left=%q right=%q", crows[6].left, crows[6].right)
	}
	for i := 0; i < 5; i++ {
		nm, _ = cm.Update(key("down"))
		cm = nm.(ChecklistModel)
	}
	crows = splitLines(cm.View())
	if len(crows) != 12 {
		t.Fatalf("expected checklist rows to stay 12 at bottom, got %d", len(crows))
	}
	lastRight = -1
	for i, r := range crows {
		if strings.TrimSpace(r.right) != "" {
			lastRight = i
		}
	}
	if lastRight != 11 || !strings.Contains(crows[11].right, "detail-11") {
		t.Fatalf("expected checklist detail clamped to bottom row 11, lastRight=%d row11=%q", lastRight, crows[11].right)
	}
}

func TestMenuLogoBannerAndNarrowFallback(t *testing.T) {
	// Default width (0), 80x24, and 94x26 all render the 5-row pixel logo.
	for _, sz := range []struct {
		width, height int
	}{
		{0, 0},
		{80, 24},
		{94, 26},
	} {
		m := NewMenuModel(true)
		if sz.width > 0 {
			nm, _ := m.Update(tea.WindowSizeMsg{Width: sz.width, Height: sz.height})
			m = nm.(MenuModel)
		}
		v := m.View()
		for _, want := range []string{"▀▄▄█", "▀▀▀▀▀▀▀▀▀▀", "macdr · macOS 工作站维护", "APFS · 基线 · 清理 · 卸载", "[仅预览]"} {
			if !strings.Contains(v, want) {
				t.Fatalf("%dx%d: expected %q in menu view:\n%s", sz.width, sz.height, want, v)
			}
		}
		lines := strings.Split(v, "\n")
		if len(lines) < 5 {
			t.Fatalf("%dx%d: expected at least 5 banner lines, got %d", sz.width, sz.height, len(lines))
		}
		// Check graphic column alignment: rows 1, 4, 5 are 15 cells wide;
		// rows 2 and 3 align right-hand text at column 18.
		for _, idx := range []int{0, 3, 4} {
			if w := lipgloss.Width(lines[idx]); w != 15 {
				t.Fatalf("%dx%d: banner row %d width=%d, want 15: %q", sz.width, sz.height, idx+1, w, lines[idx])
			}
		}
		if col := lipgloss.Width(lines[1][:strings.Index(lines[1], "macdr")]); col != 18 {
			t.Fatalf("%dx%d: row 2 right text starts at col %d, want 18", sz.width, sz.height, col)
		}
		if col := lipgloss.Width(lines[2][:strings.Index(lines[2], "APFS")]); col != 18 {
			t.Fatalf("%dx%d: row 3 right text starts at col %d, want 18", sz.width, sz.height, col)
		}
		if sz.width > 0 {
			if len(lines) > sz.height {
				t.Fatalf("%dx%d: total lines %d exceed terminal height %d", sz.width, sz.height, len(lines), sz.height)
			}
			for _, line := range lines {
				if w := lipgloss.Width(line); w >= sz.width {
					t.Fatalf("%dx%d: line width %d >= %d: %q", sz.width, sz.height, w, sz.width, line)
				}
			}
		}
	}

	// Non-dry-run hides [仅预览] badge.
	if v := NewMenuModel(false).View(); strings.Contains(v, "[仅预览]") {
		t.Fatalf("did not expect [仅预览] badge when DryRun=false:\n%s", v)
	}

	// Narrow terminal falls back cleanly to compact 2-line header without logo.
	mn := NewMenuModel(true)
	nm, _ := mn.Update(tea.WindowSizeMsg{Width: 48, Height: 24})
	mn = nm.(MenuModel)
	vn := mn.View()
	if strings.Contains(vn, "▀▀▀▀▀▀▀▀▀▀") || strings.Contains(vn, "▀▄▄█") {
		t.Fatalf("narrow terminal should omit pixel logo:\n%s", vn)
	}
	for _, want := range []string{"macdr", "APFS", "[仅预览]"} {
		if !strings.Contains(vn, want) {
			t.Fatalf("narrow terminal missing %q:\n%s", want, vn)
		}
	}
	nlines := strings.Split(vn, "\n")
	if w := lipgloss.Width(nlines[0]); w >= 48 {
		t.Fatalf("narrow header line 1 width %d >= 48: %q", w, nlines[0])
	}
	if w := lipgloss.Width(nlines[1]); w >= 48 {
		t.Fatalf("narrow header line 2 width %d >= 48: %q", w, nlines[1])
	}
}
