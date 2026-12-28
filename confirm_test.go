package filemirror

import (
	"bytes"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

var keyQ = tea.KeyPressMsg{Code: 'q', Text: "q"}

func TestQIsTypedIntoConfirmTextFields(t *testing.T) {
	m := selectionModel(t)
	press(m, keyMark, keyDown, keySpace, keyEnter)

	for name, field := range map[string]struct {
		focus confirmFocus
		value func() string
	}{
		"branch name":    {focusBranchName, func() string { return m.branchNameInput.Value() }},
		"commit message": {focusCommitMsg, func() string { return m.commitMsgInput.Value() }},
	} {
		m.confirmFocus = field.focus
		m.branchNameInput.Blur()
		m.commitMsgInput.Blur()
		if field.focus == focusBranchName {
			m.branchNameInput.Focus()
		} else {
			m.commitMsgInput.Focus()
		}

		_, cmd := m.updateConfirm(keyQ)

		if cmd != nil {
			if _, quit := cmd().(tea.QuitMsg); quit {
				t.Errorf("%s: q quit the program", name)
			}
		}
		if !strings.Contains(field.value(), "q") {
			t.Errorf("%s = %q, want it to contain q", name, field.value())
		}
	}
}

func TestQQuitsFromConfirmButtons(t *testing.T) {
	m := selectionModel(t)
	press(m, keyMark, keyDown, keySpace, keyEnter)

	_, cmd := m.Update(keyQ)

	if cmd == nil {
		t.Fatal("q on the copy button returned no command, want quit")
	}
	if _, quit := cmd().(tea.QuitMsg); !quit {
		t.Error("q on the copy button did not quit")
	}
}

func TestSummaryIsPrintedAfterSync(t *testing.T) {
	m := selectionModel(t)
	press(m, keyMark, keyDown, keySpace, keyEnter)

	// The program ends with whatever Update returned last: a pointer after a
	// key press, a value after any other message.
	afterKey, _ := m.Update(keyEnter)
	afterResize, _ := afterKey.Update(tea.WindowSizeMsg{Width: 80, Height: 24})

	for name, final := range map[string]tea.Model{"after a key": afterKey, "after a resize": afterResize} {
		var out bytes.Buffer
		printSummary(&out, final)
		if !strings.Contains(out.String(), "Copied to 1 target") {
			t.Errorf("%s: summary = %q", name, out.String())
		}
	}
}
