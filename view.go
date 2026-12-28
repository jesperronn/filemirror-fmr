package filemirror

import (
	"bytes"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	udiff "github.com/aymanbagabas/go-udiff"
	"github.com/charmbracelet/x/ansi"
)

// Sizes are in terminal cells. A box has a border and one cell of padding on
// each side, and lipgloss counts both as part of its width.
const (
	boxChrome   = 4
	sizeColumn  = 9
	dateColumn  = 16
	rowPrefix   = 5       // cursor, marker and a space
	previewMax  = 1 << 20 // larger files are not previewed
	maxErrLines = 4
)

var (
	colorAccent = lipgloss.Color("12")
	colorBorder = lipgloss.Color("240")
	colorGood   = lipgloss.Color("10")
	colorBad    = lipgloss.Color("9")
	colorTarget = lipgloss.Color("11")
	colorAdded  = lipgloss.Color("34")
)

func fg(c color.Color) lipgloss.Style { return lipgloss.NewStyle().Foreground(c) }

// clean makes text from a file or a command safe to draw on one line: tabs are
// expanded, and anything that would move the cursor or break the encoding is
// replaced.
func clean(s string) string {
	s = strings.ToValidUTF8(strings.TrimSuffix(s, "\r"), "·")
	s = strings.ReplaceAll(s, "\t", "    ")
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '·'
		}
		return r
	}, s)
}

// truncate cuts s to at most width cells.
func truncate(s string, width int) string {
	return ansi.Truncate(s, width, "...")
}

// truncatePath cuts a path from the left, so that the file name stays visible.
func truncatePath(path string, width int) string {
	if over := ansi.StringWidth(path) - width; over > 0 {
		return ansi.TruncateLeft(path, over+1, "…")
	}
	return path
}

func pad(s string, width int) string {
	return s + strings.Repeat(" ", maxInt(0, width-ansi.StringWidth(s)))
}

// box draws content in a border of the given outer width.
func box(content string, width int, focused bool) string {
	border := colorBorder
	if focused {
		border = colorAccent
	}
	return lipgloss.NewStyle().
		BorderStyle(lipgloss.RoundedBorder()).
		BorderForeground(border).
		Padding(0, 1).
		Width(width).
		Render(content)
}

// View implements tea.Model. Bubble Tea v2 takes alt-screen mode from the view.
func (m model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	return v
}

// adaptiveGray is the muted text color for the detected terminal background.
func (m model) adaptiveGray() color.Color {
	return lipgloss.LightDark(m.darkBG)(lipgloss.Color("#666666"), lipgloss.Color("#999999"))
}

func (m model) render() string {
	var screen string
	switch {
	case m.showHelp:
		screen = m.renderHelpOverlay()
	case m.mode == modeConfirm:
		screen = m.viewConfirm()
	default:
		screen = m.viewSelect()
	}

	// Last resort for terminals too small for the layout: never scroll them.
	lines := strings.Split(screen, "\n")
	lines = lines[:minInt(len(lines), maxInt(1, m.height))]
	for i := range lines {
		lines[i] = ansi.Truncate(lines[i], m.width, "")
	}
	return strings.Join(lines, "\n")
}

func (m model) hints() string {
	var label string
	var hints []string
	switch m.focus {
	case focusPath:
		label = "PATH"
		hints = []string{"Type to edit", "ENTER: reload & next", "TAB: next", "CTRL-C: quit", "CTRL-P: preview"}
	case focusSearch:
		label = "SEARCH"
		hints = []string{"Type pattern", "ENTER: reload & next", "TAB: next", "CTRL-C: quit", "CTRL-P: preview"}
	case focusList:
		label = "FILE LIST"
		hints = []string{"s: source", "SPACE: target"}
		if m.sourceFile != nil && len(m.selected) > 0 {
			hints = append(hints, "ENTER: confirm sync")
		}
		next := map[previewMode]string{previewHidden: "preview plain", previewPlain: "preview diff", previewDiff: "hide preview"}
		hints = append(hints, "?: help", "q: quit", "p: "+next[m.previewMode])
	}
	if m.previewMode != previewHidden {
		hints = append(hints, "CTRL-U/D: scroll preview")
	}
	return label + ": " + strings.Join(hints, " • ")
}

// selectHeader is everything above the file list.
func (m model) selectHeader() string {
	parts := []string{
		fg(colorAccent).Bold(true).Render(truncate("FileMirror - File Synchronization Tool", m.width)),
		fg(m.adaptiveGray()).Render(truncate(m.hints(), m.width)),
	}

	input := func(label, view string, focused bool) string {
		return box(fg(colorAccent).Bold(focused).Render(label)+": "+view, m.width, focused)
	}
	parts = append(parts, input("PATH", m.pathInput.View(), m.focus == focusPath))
	if m.err != nil {
		parts = append(parts, fg(colorBad).Bold(true).Render(truncate("⚠  "+clean(m.err.Error()), m.width)))
	}
	parts = append(parts, input("SEARCH", m.searchInput.View(), m.focus == focusSearch))
	if m.sourceFile != nil {
		parts = append(parts, fg(colorGood).Bold(true).Render("Source: "+truncatePath(clean(m.sourceFile.Path), m.width-8)))
	}
	return strings.Join(parts, "\n")
}

// listRows is the number of files the list can show at the current size.
func (m model) listRows() int {
	// two border lines, the column titles and the count below the files
	return maxInt(1, m.height-lipgloss.Height(m.selectHeader())-4)
}

func (m model) viewSelect() string {
	header := m.selectHeader()
	rows := m.listRows()

	listWidth := m.width
	if m.previewMode != previewHidden {
		listWidth = m.width / 2
	}

	list := m.renderList(listWidth, rows)
	if m.previewMode != previewHidden {
		list = lipgloss.JoinHorizontal(lipgloss.Top, list, m.renderPreview())
	}
	return header + "\n" + list
}

func (m model) renderList(width, rows int) string {
	inner := width - boxChrome
	showSize := inner >= rowPrefix+12+1+sizeColumn
	showDate := inner >= rowPrefix+20+1+sizeColumn+1+dateColumn

	pathWidth := inner - rowPrefix
	if showSize {
		pathWidth -= 1 + sizeColumn
	}
	if showDate {
		pathWidth -= 1 + dateColumn
	}

	columns := func(prefix, path, size, date string) string {
		line := prefix + pad(path, pathWidth)
		if showSize {
			line += " " + pad(size, sizeColumn)
		}
		if showDate {
			line += " " + pad(date, dateColumn)
		}
		return truncate(line, inner)
	}

	focused := m.focus == focusList
	lines := []string{fg(colorAccent).Bold(focused).Render(columns("", pad("FILE LIST", rowPrefix), "SIZE", "MODIFIED"))}

	// the header can have grown since the last key press, so keep the cursor in view
	start := minInt(m.viewport, m.cursor)
	start = maxInt(start, m.cursor-rows+1)
	for i := start; i < start+rows; i++ {
		if i >= len(m.filteredFiles) {
			lines = append(lines, "")
			continue
		}
		file := m.filteredFiles[i]

		cursor, marker, style := " ", " ", lipgloss.NewStyle()
		if i == m.cursor {
			cursor, style = "▶", style.Background(colorBorder).Bold(true)
		}
		if _, ok := m.selected[file.Path]; ok {
			marker, style = "T", style.Foreground(colorTarget)
		}
		if m.sourceFile != nil && m.sourceFile.Path == file.Path {
			marker, style = "S", style.Foreground(colorGood)
		}

		lines = append(lines, style.Render(columns(
			cursor+"["+marker+"] ",
			truncatePath(clean(file.Path), pathWidth),
			formatSize(file.Size),
			file.Modified.Format("2006-01-02 15:04"),
		)))
	}

	count := fmt.Sprintf("Showing %d of %d files | Targets: %d", len(m.filteredFiles), len(m.files), len(m.selected))
	lines = append(lines, fg(colorBorder).Render(truncate(count, inner)))

	return box(strings.Join(lines, "\n"), width, focused)
}

// previewContent returns the title and the lines of the preview for the file
// under the cursor.
func (m model) previewContent() (title string, lines []string, isDiff bool, err error) {
	current := m.filteredFiles[m.cursor]
	text, ok, err := m.readPreview(current.Path)
	if err != nil {
		return "", nil, false, fmt.Errorf("Error reading file: %w", err)
	}

	title = "Preview (plain): " + current.Path
	if !ok {
		return title, []string{text}, false, nil
	}

	if m.previewMode == previewDiff && m.sourceFile != nil {
		source, sourceOK, err := m.readPreview(m.sourceFile.Path)
		if err != nil {
			return "", nil, false, fmt.Errorf("Error reading source file: %w", err)
		}
		title = fmt.Sprintf("Preview (diff): %s → %s", m.sourceFile.Path, current.Path)
		if !sourceOK {
			return title, []string{"source: " + source}, false, nil
		}
		return title, m.generateDiff(source, text), true, nil
	}

	return title, strings.Split(strings.TrimSuffix(text, "\n"), "\n"), false, nil
}

// readPreview returns a file's text, or ok=false and a note saying why it is
// not shown.
func (m model) readPreview(path string) (text string, ok bool, err error) {
	full := filepath.Join(m.workDir, path)
	info, err := os.Stat(full)
	if err != nil {
		return "", false, err
	}
	if info.Size() > previewMax {
		return fmt.Sprintf("(too large to preview, %s)", formatSize(info.Size())), false, nil
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return "", false, err
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return fmt.Sprintf("(binary file, %s)", formatSize(info.Size())), false, nil
	}
	return string(data), true, nil
}

// scrollPreview moves the preview by delta lines, stopping at either end.
func (m *model) scrollPreview(delta int) {
	if m.previewMode == previewHidden || m.cursor >= len(m.filteredFiles) {
		return
	}
	_, lines, _, err := m.previewContent()
	if err != nil {
		return
	}
	last := maxInt(0, len(lines)-m.previewRows())
	m.previewScroll = maxInt(0, minInt(m.previewScroll+delta, last))
}

// previewRows is the number of lines between the preview's title and footer,
// which makes it as tall as the file list.
func (m model) previewRows() int { return m.listRows() + 2 }

func (m model) previewWidth() int { return m.width - m.width/2 }

// previewFrame draws lines to the right of a vertical rule.
func (m model) previewFrame(lines []string) string {
	rule := fg(colorBorder).Render("│")
	for i := range lines {
		lines[i] = rule + " " + lines[i]
	}
	return strings.Join(lines, "\n")
}

// renderPreview renders the file preview panel
func (m model) renderPreview() string {
	if len(m.filteredFiles) == 0 || m.cursor >= len(m.filteredFiles) {
		return m.renderEmptyPreview()
	}

	title, lines, isDiff, err := m.previewContent()
	if err != nil {
		return m.renderPreviewError(err.Error())
	}

	width := m.previewWidth() - 2
	rows := m.previewRows()
	start := maxInt(0, minInt(m.previewScroll, len(lines)-rows))
	end := minInt(start+rows, len(lines))

	out := []string{fg(colorAccent).Bold(true).Render(truncate(clean(title), width))}
	for i := start; i < start+rows; i++ {
		var line string
		if i < end {
			line = truncate(clean(lines[i]), width)
			if isDiff && line != "" {
				switch line[0] {
				case '+':
					line = fg(colorAdded).Render(line)
				case '-':
					line = fg(colorBad).Render(line)
				case '@':
					line = fg(colorAccent).Render(line)
				}
			}
		}
		out = append(out, line)
	}

	footer := fmt.Sprintf("[%d lines]", len(lines))
	if len(lines) > rows {
		footer = fmt.Sprintf("[%d-%d of %d lines] CTRL-U/D to scroll", start+1, end, len(lines))
	}
	out = append(out, fg(colorBorder).Render(truncate(footer, width)))

	return m.previewFrame(out)
}

func (m model) renderEmptyPreview() string {
	return m.previewFrame([]string{"", fg(colorBorder).Render("No file selected")})
}

func (m model) renderPreviewError(errMsg string) string {
	wrapped := ansi.Wrap(clean(errMsg), maxInt(1, m.previewWidth()-2), "")
	return m.previewFrame(strings.Split(fg(colorBad).Render(wrapped), "\n"))
}

// resizeInputs fits the text fields to the boxes that hold them.
func (m *model) resizeInputs() {
	// prompt "> " and the cursor cell, after the label inside the box
	m.pathInput.SetWidth(maxInt(10, m.width-boxChrome-len("PATH: ")-3))
	m.pathInput.SetCursor(m.pathInput.Position())
	m.searchInput.SetWidth(maxInt(10, m.width-boxChrome-len("SEARCH: ")-3))
	m.searchInput.SetCursor(m.searchInput.Position())

	if m.mode == modeConfirm {
		inside := m.gitPanelWidth() - boxChrome - boxChrome
		m.branchNameInput.SetWidth(maxInt(10, inside-3))
		m.branchNameInput.SetCursor(m.branchNameInput.Position())
		m.commitMsgInput.SetWidth(maxInt(10, inside))
	}
}

func (m model) gitPanelWidth() int { return m.width - m.width/3 }

func (m model) viewConfirm() string {
	title := fg(colorAccent).Bold(true).Render(truncate("FileMirror - Confirm Copy & Git Workflow", m.width))
	hints := fg(m.adaptiveGray()).Render(truncate("TAB: next field • ENTER: confirm • ESC: cancel • CTRL-G: toggle git • q: quit", m.width))
	context := truncate(clean(fmt.Sprintf("PATH: %s  SEARCH: %s", m.workDir, m.searchInput.Value())), m.width)
	source := ""
	if m.sourceFile != nil {
		source = fg(colorGood).Bold(true).Render("Source: " + truncatePath(clean(m.sourceFile.Path), m.width-8))
	}

	// lines left for the two panels, inside their borders
	rows := maxInt(1, m.height-4-2)
	panels := lipgloss.JoinHorizontal(lipgloss.Top,
		box(m.syncList(m.width/3-boxChrome, rows), m.width/3, false),
		box(m.gitPanel(m.gitPanelWidth()-boxChrome, rows), m.gitPanelWidth(), false),
	)

	return strings.Join([]string{title, hints, context, source, panels}, "\n")
}

// syncList shows what will be copied where, in exactly rows lines.
func (m model) syncList(width, rows int) string {
	targets := m.targets()
	lines := make([]string, 0, len(targets)+rows)
	lines = append(lines, fg(colorAccent).Bold(true).Render("FILES TO SYNC"))
	if m.sourceFile != nil {
		lines = append(lines, "Source:", "▶ "+truncatePath(clean(m.sourceFile.Path), width-2), "  "+formatSize(m.sourceFile.Size))
	}

	lines = append(lines, fmt.Sprintf("Targets (%d):", len(targets)))
	for i, file := range targets {
		if len(lines) == rows-1 && len(targets)-i > 1 {
			lines = append(lines, fmt.Sprintf("… and %d more", len(targets)-i))
			break
		}
		lines = append(lines, "→ "+truncatePath(clean(file.Path), width-2))
	}

	for len(lines) < rows {
		lines = append(lines, "")
	}
	return strings.Join(lines[:rows], "\n")
}

// gitPanel shows the git settings and the buttons, in exactly rows lines where
// the terminal allows it.
func (m model) gitPanel(width, rows int) string {
	focusable := func(focus confirmFocus, text string) string {
		style := lipgloss.NewStyle()
		if m.confirmFocus == focus {
			style = style.Background(colorBorder).Bold(true)
		}
		return style.Render(truncate(text, width))
	}
	checkbox := func(on bool) string {
		if on {
			return "[✓]"
		}
		return "[ ]"
	}
	label := func(focus confirmFocus, text string) string {
		return fg(colorAccent).Bold(m.confirmFocus == focus).Render(text)
	}

	errLines := make([]string, 0, maxErrLines)
	if m.err != nil {
		for _, line := range strings.Split(m.err.Error(), "\n") {
			errLines = append(errLines, strings.Split(ansi.Wrap(clean(line), width, ""), "\n")...)
		}
		if len(errLines) > maxErrLines {
			errLines = append(errLines[:maxErrLines-1], "…")
		}
		for i := range errLines {
			errLines[i] = fg(colorBad).Bold(true).Render(errLines[i])
		}
	}

	lines := []string{
		fg(colorAccent).Bold(true).Render("Git Workflow Configuration"),
		focusable(focusGitEnabled, checkbox(m.gitEnabled)+" Create git commit"),
	}

	if m.gitEnabled {
		repos := fg(colorBad).Render("✗ No git repositories detected")
		if len(m.gitRepos) > 0 {
			names := make([]string, 0, len(m.gitRepos))
			for repo := range m.gitRepos {
				names = append(names, filepath.Base(repo))
			}
			slices.Sort(names)
			repos = fg(colorGood).Render(truncate(fmt.Sprintf("✓ %d git repos detected: %s", len(names), clean(strings.Join(names, ", "))), width))
		}

		// the commit message takes the height the other fields leave free:
		// 2 lines above, 9 around it and 3 for the buttons
		m.commitMsgInput.SetHeight(maxInt(1, minInt(8, rows-14-len(errLines))))

		lines = append(lines, label(focusBranchName, "Branch Name:"))
		lines = append(lines, strings.Split(box(m.branchNameInput.View(), width, m.confirmFocus == focusBranchName), "\n")...)
		lines = append(lines, label(focusCommitMsg, "Commit Message:"))
		lines = append(lines, strings.Split(box(m.commitMsgInput.View(), width, m.confirmFocus == focusCommitMsg), "\n")...)
		lines = append(lines, focusable(focusPushToggle, checkbox(m.shouldPush)+" Push to origin after commit"), repos)
	}
	lines = append(lines, errLines...)

	button := func(focus confirmFocus, text string, style lipgloss.Style) string {
		if m.confirmFocus == focus {
			style = style.Background(colorBorder).Bold(true)
		}
		return style.Border(lipgloss.RoundedBorder()).Padding(0, 2).Render(text)
	}
	copyText := "Copy files"
	if m.gitEnabled {
		copyText = "Copy & Commit"
	}
	buttons := lipgloss.JoinHorizontal(lipgloss.Center,
		button(focusCopyButton, copyText, fg(colorGood)), "  ",
		button(focusCancelButton, "Cancel", lipgloss.NewStyle()),
	)
	lines = append(lines, strings.Split(lipgloss.PlaceHorizontal(width, lipgloss.Center, buttons), "\n")...)

	for len(lines) < rows {
		lines = append(lines, "")
	}
	return strings.Join(lines, "\n")
}

// generateDiff compares a target with the source line by line. Lines only in the
// source start with "-", lines only in the target with "+".
func (m model) generateDiff(source, target string) []string {
	withNewline := func(s string) string {
		if s != "" && !strings.HasSuffix(s, "\n") {
			return s + "\n"
		}
		return s
	}
	header := fmt.Sprintf("@@ Source: %s → Target @@", m.sourceFile.Path)
	before, after := withNewline(source), withNewline(target)

	if before == after {
		same := strings.Split(strings.TrimSuffix(after, "\n"), "\n")
		lines := make([]string, 0, len(same)+2)
		lines = append(lines, header)
		for _, line := range same {
			lines = append(lines, " "+line)
		}
		if source != target {
			lines = append(lines, "(only the final newline differs)")
		}
		return lines
	}

	// enough context to show the whole file as a single hunk
	context := strings.Count(before, "\n") + strings.Count(after, "\n")
	unified, err := udiff.ToUnified("source", "target", before, udiff.Lines(before, after), context)
	if err != nil {
		return []string{header, "cannot compare: " + err.Error()}
	}
	// the first three lines are the two file names and the hunk position
	body := strings.Split(strings.TrimSuffix(unified, "\n"), "\n")
	return append([]string{header}, body[minInt(3, len(body)):]...)
}

const helpContent = `KEYBOARD SHORTCUTS

FILE LIST
  ↑/↓ or k/j      Move
  s               Mark as SOURCE
  SPACE           Toggle as TARGET
  ENTER           Confirm (needs source and targets)

ANYWHERE
  TAB / Shift+TAB Path → Search → File list
  p / CTRL-P      Preview: hidden → plain → diff
  CTRL-U / CTRL-D Scroll preview (or PgUp / PgDn)
  CTRL-R          Reload files
  q / CTRL-C      Quit (CTRL-C while typing)

CONFIRM SCREEN
  SPACE           Toggle checkboxes
  CTRL-G          Toggle git workflow
  ESC             Back to the file list

Press ESC or ? to close this help`

// renderHelpOverlay renders the help modal overlay
func (m model) renderHelpOverlay() string {
	width := minInt(m.width, 64)
	modal := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(colorAccent).
		Padding(0, 2).
		Width(width).
		Render(fg(colorAccent).Bold(true).Render("FILEMIRROR HELP") + "\n" + helpContent)

	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, modal)
}
