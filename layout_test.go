package filemirror

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

var screenSizes = []tea.WindowSizeMsg{{Width: 80, Height: 24}, {Width: 120, Height: 32}, {Width: 200, Height: 50}}

// layoutModel returns a model over files that are awkward to draw: long names,
// wide characters, tabs, control characters, a binary file and more files than
// fit on a screen.
func layoutModel(t *testing.T, size tea.WindowSizeMsg) *model {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)

	contents := map[string]string{
		"a-tabs.yaml":  "server:\n\tport: 8080\n\tname: \"" + strings.Repeat("æøå 漢字 ", 30) + "\"\n",
		"b-binary.bin": "\x00\x1b[2J\x07binary",
		"c-escape.txt": "one\x1b[2Jtwo\rthree\x07\n",
		"deeply/nested/directory/with-a-very-long-name/configuration-for-production.yaml": "x: 1\n",
	}
	for i := range 40 {
		contents[fmt.Sprintf("file-%02d.txt", i)] = strings.Repeat("line\n", 100)
	}

	m := InitialModel("", dir)
	names := []string{"a-tabs.yaml", "b-binary.bin", "c-escape.txt", "deeply/nested/directory/with-a-very-long-name/configuration-for-production.yaml"}
	for i := range 40 {
		names = append(names, fmt.Sprintf("file-%02d.txt", i))
	}
	for _, name := range names {
		if err := os.MkdirAll(filepath.Dir(name), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(contents[name]), 0o600); err != nil {
			t.Fatal(err)
		}
		m.files = append(m.files, FileInfo{Path: name, Size: int64(len(contents[name])), Modified: time.Unix(0, 0)})
	}
	m.filterFiles()
	next, _ := m.Update(size)
	out, ok := next.(model)
	if !ok {
		t.Fatalf("Update returned %T", next)
	}
	return &out
}

// checkFrame verifies that the screen fits the terminal and returns it as plain text.
func checkFrame(t *testing.T, m *model, name string) string {
	t.Helper()
	frame := m.View().Content
	if !utf8.ValidString(frame) {
		t.Errorf("%s: frame is not valid UTF-8", name)
	}
	plain := ansi.Strip(frame)
	lines := strings.Split(plain, "\n")
	if len(lines) > m.height {
		t.Errorf("%s: %d lines on a %d line terminal", name, len(lines), m.height)
	}
	for i, line := range lines {
		if w := ansi.StringWidth(line); w > m.width {
			t.Errorf("%s: line %d is %d wide on a %d wide terminal: %q", name, i, w, m.width, line)
			break
		}
		if strings.IndexFunc(line, unicode.IsControl) >= 0 {
			t.Errorf("%s: line %d has control characters: %q", name, i, line)
			break
		}
	}
	return plain
}

func TestSelectScreenFits(t *testing.T) {
	for _, size := range screenSizes {
		for cursor := range 5 {
			for _, preview := range []previewMode{previewHidden, previewPlain, previewDiff} {
				name := fmt.Sprintf("%dx%d cursor %d preview %d", size.Width, size.Height, cursor, preview)
				m := layoutModel(t, size)
				press(m, keyMark)
				for range cursor {
					press(m, keyDown)
				}
				m.previewMode = preview
				plain := checkFrame(t, m, name)

				// one row per file, each with its size on the same row
				rows := 0
				for _, line := range strings.Split(plain, "\n") {
					if strings.Contains(line, "[ ]") || strings.Contains(line, "[S]") {
						rows++
						if !strings.Contains(line, " B ") && !strings.Contains(line, " KB ") {
							t.Errorf("%s: file row without its size: %q", name, line)
						}
					}
				}
				if rows == 0 || !strings.Contains(plain, "Showing 44 of 44 files") || !strings.Contains(plain, "╰") {
					t.Errorf("%s: list is cut off (%d rows):\n%s", name, rows, plain)
				}
			}
		}
	}
}

func TestCursorStaysVisible(t *testing.T) {
	for _, size := range screenSizes {
		m := layoutModel(t, size)
		for i := range len(m.filteredFiles) {
			if i > 0 {
				press(m, keyDown)
			}
			if !strings.Contains(ansi.Strip(m.View().Content), "▶[") {
				t.Fatalf("%dx%d: cursor on row %d is off screen", size.Width, size.Height, i)
			}
		}
	}
}

func TestConfirmScreenFits(t *testing.T) {
	for _, size := range screenSizes {
		name := fmt.Sprintf("%dx%d", size.Width, size.Height)
		m := layoutModel(t, size)
		press(m, keyMark)
		for range 30 {
			press(m, keyDown, keySpace)
		}
		press(m, keyEnter)
		m.gitEnabled = true
		m.gitRepos = map[string][]string{"/repos/one": nil, "/repos/two": nil}
		for _, err := range []error{nil, fmt.Errorf("Git workflow errors:\n- %s\n- second\n- third", strings.Repeat("long ", 60))} {
			m.err = err
			plain := checkFrame(t, m, name)
			for _, want := range []string{"Copy & Commit", "Cancel", "Branch Name", "Commit Message", "Push to origin", "Targets (30)"} {
				if !strings.Contains(plain, want) {
					t.Errorf("%s: %q is not on screen:\n%s", name, want, plain)
				}
			}
		}
	}
}

func TestHelpFits(t *testing.T) {
	for _, size := range screenSizes {
		m := layoutModel(t, size)
		m.showHelp = true
		plain := checkFrame(t, m, "help")
		if !strings.Contains(plain, "close this help") {
			t.Errorf("%dx%d: help is cut off:\n%s", size.Width, size.Height, plain)
		}
	}
}

func TestPreviewScrollStopsAtTheEnd(t *testing.T) {
	m := layoutModel(t, screenSizes[0])
	for range 10 {
		press(m, keyDown) // a 100 line file
	}
	pageDown := tea.KeyPressMsg{Code: tea.KeyPgDown}
	for range 50 {
		press(m, pageDown)
	}
	end := m.previewScroll
	press(m, tea.KeyPressMsg{Code: tea.KeyPgUp})
	if m.previewScroll >= end || end > 100 {
		t.Errorf("scroll went from %d to %d", end, m.previewScroll)
	}
	press(m, keyDown)
	if m.previewScroll != 0 {
		t.Errorf("scroll = %d on the next file, want 0", m.previewScroll)
	}
}
