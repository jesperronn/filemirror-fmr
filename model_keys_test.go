package filemirror

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

// TestModelKeyPressAndView covers the Bubble Tea v2 key and view path that the
// other model tests do not reach: key presses move the cursor, Ctrl+C quits,
// and the view requests alternate-screen mode.
func TestModelKeyPressAndView(t *testing.T) {
	m := InitialModel("", t.TempDir())
	m.files = []FileInfo{{Path: "a"}, {Path: "b"}, {Path: "c"}}
	m.filteredFiles = m.files
	m.cursor = 0
	m.mode = modeSelect

	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	nm, ok := next.(*model)
	if !ok {
		t.Fatalf("Update returned %T, want *model", next)
	}
	if nm.cursor != 1 {
		t.Errorf("cursor after down key = %d, want 1", nm.cursor)
	}

	if _, cmd := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}); cmd == nil {
		t.Error("ctrl+c returned no command, want tea.Quit")
	}

	v := nm.View()
	if !v.AltScreen {
		t.Error("View did not request alternate-screen mode")
	}
	if v.Content == "" {
		t.Error("View returned empty content")
	}
}
