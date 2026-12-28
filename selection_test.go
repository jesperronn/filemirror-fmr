package filemirror

import (
	"os"
	"testing"

	tea "charm.land/bubbletea/v2"
)

var (
	keySpace = tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	keyDown  = tea.KeyPressMsg{Code: tea.KeyDown}
	keyEnter = tea.KeyPressMsg{Code: tea.KeyEnter}
	keyMark  = tea.KeyPressMsg{Code: 's', Text: "s"}
)

// selectionModel returns a model over the files src, b and c, each holding its
// own name, with the cursor on src.
func selectionModel(t *testing.T) *model {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)

	m := InitialModel("", dir)
	for _, name := range []string{"src", "b", "c"} {
		if err := os.WriteFile(name, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		m.files = append(m.files, FileInfo{Path: name})
	}
	m.filterFiles()
	return &m
}

func press(m *model, keys ...tea.KeyPressMsg) {
	for _, key := range keys {
		next, _ := m.Update(key)
		*m = *next.(*model)
	}
}

// copyAndCheck confirms the sync and compares the content of every file.
func copyAndCheck(t *testing.T, m *model, want map[string]string) {
	t.Helper()
	press(m, keyEnter) // to the confirm screen
	if m.mode != modeConfirm {
		t.Fatal("enter did not open the confirm screen")
	}
	press(m, keyEnter) // the copy button has focus
	for name, content := range want {
		got, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != content {
			t.Errorf("%s = %q, want %q", name, got, content)
		}
	}
}

func TestSpaceMarksTarget(t *testing.T) {
	m := selectionModel(t)
	press(m, keyMark, keyDown, keySpace)
	copyAndCheck(t, m, map[string]string{"b": "src", "c": "c"})
}

func TestUnmarkedTargetIsNotOverwritten(t *testing.T) {
	m := selectionModel(t)
	press(m, keyMark, keyDown, keySpace, keySpace, keyDown, keySpace)
	copyAndCheck(t, m, map[string]string{"b": "b", "c": "src"})
}

func TestUnmarkingOnlyTargetBlocksConfirm(t *testing.T) {
	m := selectionModel(t)
	press(m, keyMark, keyDown, keySpace, keySpace, keyEnter)
	if m.mode != modeSelect {
		t.Error("enter opened the confirm screen with no targets")
	}
}

func TestFilteringKeepsTheMarkedTarget(t *testing.T) {
	m := selectionModel(t)
	press(m, keyMark, keyDown, keySpace)
	m.searchInput.SetValue("c") // b is no longer listed
	m.filterFiles()
	copyAndCheck(t, m, map[string]string{"b": "src", "c": "c"})
}

func TestSourceIsNeverATarget(t *testing.T) {
	m := selectionModel(t)
	press(m, keySpace, keyMark, keySpace, keyDown, keySpace)
	if got := m.targets(); len(got) != 1 || got[0].Path != "b" {
		t.Errorf("targets = %v, want only b", got)
	}
}

func TestChangingDirectoryClearsSelection(t *testing.T) {
	m := selectionModel(t)
	press(m, keyMark, keyDown, keySpace)
	other := t.TempDir()
	m.pathInput.SetValue(other)
	press(m, tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
	if m.sourceFile != nil || len(m.selected) != 0 {
		t.Errorf("source = %v, selected = %v, want none after changing directory", m.sourceFile, m.selected)
	}
}

func TestSpaceTogglesConfirmCheckboxes(t *testing.T) {
	m := selectionModel(t)
	press(m, keyMark, keyDown, keySpace, keyEnter)
	m.confirmFocus = focusPushToggle
	press(m, keySpace)
	if !m.shouldPush {
		t.Error("space did not toggle the push checkbox")
	}
}
