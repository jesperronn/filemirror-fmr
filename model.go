package filemirror

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

// Configurable debounce duration for automatic scanning after typing stops
const scanDebounceDuration = 1250 * time.Millisecond

type mode int

const (
	modeSelect mode = iota
	modeConfirm
)

type inputFocus int

const (
	focusPath inputFocus = iota
	focusSearch
	focusList
)

type confirmFocus int

const (
	focusCopyButton confirmFocus = iota
	focusCancelButton
	focusGitEnabled
	focusBranchName
	focusCommitMsg
	focusPushToggle
)

type previewMode int

const (
	previewHidden previewMode = iota
	previewPlain
	previewDiff
)

type model struct {
	files         []FileInfo
	filteredFiles []FileInfo
	cursor        int
	darkBG        bool                // terminal background is dark; selects adaptive colors
	selected      map[string]FileInfo // marked targets by path, so filtering cannot move a mark
	sourceFile    *FileInfo
	searchInput   textinput.Model
	pathInput     textinput.Model
	err           error
	width         int
	height        int
	mode          mode
	viewport      int // for scrolling
	focus         inputFocus
	workDir       string      // current working directory
	previewScroll int         // scroll position in preview
	previewMode   previewMode // hidden, plain, or diff mode
	showHelp      bool        // whether to show help overlay

	// Git workflow fields (integrated into modeConfirm)
	gitEnabled      bool
	branchNameInput textinput.Model
	commitMsgInput  textarea.Model
	shouldPush      bool
	confirmFocus    confirmFocus
	gitRepos        map[string][]string // repo path -> list of changed files

	// Summary to print after exit
	exitSummary string

	// Debounce fields for automatic scanning
	lastSearchValue string // last search value we scanned for
	lastPathValue   string // last path value we scanned for
	debounceTimer   *time.Timer
}

type scanCompleteMsg struct {
	files []FileInfo
	err   error
}

type debounceScanMsg struct{}

func InitialModel(initialQuery, initialPath string) model {
	// Search input
	searchInput := textinput.New()
	searchInput.Placeholder = "Search pattern (e.g., *.go, config.json)..."
	searchInput.CharLimit = 156
	searchInput.SetWidth(50)
	searchInput.SetValue(initialQuery)

	// Path input
	pathInput := textinput.New()
	pathInput.Placeholder = "Working directory..."
	pathInput.CharLimit = 256
	pathInput.SetWidth(50)

	// Get current working directory or use provided path
	workDir := initialPath
	if workDir == "" {
		var err error
		workDir, err = os.Getwd()
		if err != nil {
			workDir = "."
		}
	}
	pathInput.SetValue(workDir)

	m := model{
		files:           []FileInfo{},
		filteredFiles:   []FileInfo{},
		cursor:          0,
		selected:        make(map[string]FileInfo),
		searchInput:     searchInput,
		pathInput:       pathInput,
		width:           80,
		height:          24,
		mode:            modeSelect,
		viewport:        0,
		focus:           focusList, // Start with file list focused
		workDir:         workDir,
		previewScroll:   0,
		previewMode:     previewPlain, // Start with plain view (can be changed to previewHidden)
		lastSearchValue: initialQuery,
		lastPathValue:   workDir,
	}

	return m
}

func (m model) Init() tea.Cmd {
	return tea.Batch(
		textinput.Blink,
		func() tea.Msg {
			files, err := scanFiles(m.workDir, m.searchInput.Value())
			return scanCompleteMsg{files: files, err: err}
		},
	)
}

// startDebounceTimer starts or restarts the debounce timer
func (m *model) startDebounceTimer() tea.Cmd {
	// Stop existing timer if any
	if m.debounceTimer != nil {
		m.debounceTimer.Stop()
	}

	return tea.Tick(scanDebounceDuration, func(t time.Time) tea.Msg {
		return debounceScanMsg{}
	})
}

// shouldScanOnBlur checks if we need to scan when leaving a field
func (m *model) shouldScanOnBlur() bool {
	currentSearch := m.searchInput.Value()
	currentPath := m.pathInput.Value()
	return currentSearch != m.lastSearchValue || currentPath != m.lastPathValue
}

// triggerScanIfNeeded triggers a scan if field values have changed
func (m *model) triggerScanIfNeeded() tea.Cmd {
	if !m.shouldScanOnBlur() {
		return nil
	}

	// Clear previous errors first
	m.err = nil

	currentSearch := m.searchInput.Value()
	currentPath := m.pathInput.Value()

	// Update workDir if path changed
	if currentPath != m.lastPathValue {
		absPath, err := filepath.Abs(currentPath)
		if err != nil {
			m.err = fmt.Errorf("invalid path: %w", err)
			return nil
		}
		if err := os.Chdir(absPath); err != nil {
			m.err = fmt.Errorf("path does not exist: %s", absPath)
			return nil
		}
		m.setWorkDir(absPath)
	}

	// Update tracking values after successful path change
	m.lastSearchValue = currentSearch
	m.lastPathValue = currentPath

	return func() tea.Msg {
		files, err := scanFiles(m.workDir, currentSearch)
		return scanCompleteMsg{files: files, err: err}
	}
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.resizeInputs()
		m.adjustViewport()
		return m, nil

	case scanCompleteMsg:
		if msg.err != nil {
			m.err = msg.err
			return m, nil
		}
		m.files = msg.files
		m.filterFiles()
		return m, nil

	case debounceScanMsg:
		// Debounce timer fired - trigger scan if values have changed
		currentSearch := m.searchInput.Value()
		currentPath := m.pathInput.Value()

		if currentSearch != m.lastSearchValue || currentPath != m.lastPathValue {
			// Clear previous errors first
			m.err = nil

			// Update workDir if path changed
			if currentPath != m.lastPathValue {
				absPath, err := filepath.Abs(currentPath)
				if err != nil {
					m.err = fmt.Errorf("invalid path: %w", err)
					return m, nil
				}
				if err := os.Chdir(absPath); err != nil {
					m.err = fmt.Errorf("path does not exist: %s", absPath)
					return m, nil
				}
				m.setWorkDir(absPath)
			}

			// Update tracking values after successful path change
			m.lastSearchValue = currentSearch
			m.lastPathValue = currentPath

			return m, func() tea.Msg {
				files, err := scanFiles(m.workDir, currentSearch)
				return scanCompleteMsg{files: files, err: err}
			}
		}
		return m, nil

	case tea.KeyPressMsg:
		switch m.mode {
		case modeSelect:
			return m.updateSelect(msg)
		case modeConfirm:
			return m.updateConfirm(msg)
		}
	}

	return m, nil
}

func (m *model) updateSelect(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	// Handle input field updates FIRST when focused (before command keys)
	// This prevents keys like 's', 'k', 'j', etc. from being intercepted
	if m.focus == focusPath || m.focus == focusSearch {
		var cmd tea.Cmd
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "ctrl+p":
			// Cycle through preview modes (even when in input fields)
			m.previewMode = (m.previewMode + 1) % 3 // Cycle: hidden -> plain -> diff -> hidden
			m.previewScroll = 0
			return m, nil
		case "pgdown", "ctrl+d", "end":
			// Scroll preview down (works in any focus when preview is visible)
			// end key is fn+down on MacBook
			m.scrollPreview(10)
			return m, nil
		case "pgup", "ctrl+u", "home":
			// Scroll preview up (works in any focus when preview is visible)
			// home key is fn+up on MacBook
			m.scrollPreview(-10)
			return m, nil
		case "tab":
			// Handle tab to switch focus
			// Trigger scan when leaving path or search fields if values changed
			scanCmd := m.triggerScanIfNeeded()

			switch m.focus {
			case focusPath:
				m.focus = focusSearch
				m.pathInput.Blur()
				m.searchInput.Focus()
			case focusSearch:
				m.focus = focusList
				m.searchInput.Blur()
			}
			return m, scanCmd
		case "shift+tab":
			// Handle shift+tab to switch focus backwards
			// Trigger scan when leaving path or search fields if values changed
			scanCmd := m.triggerScanIfNeeded()

			switch m.focus {
			case focusPath:
				m.focus = focusList
				m.pathInput.Blur()
			case focusSearch:
				m.focus = focusPath
				m.searchInput.Blur()
				m.pathInput.Focus()
			}
			return m, scanCmd
		case "enter":
			// Enter triggers reload and moves to next field
			// Clear previous errors first
			m.err = nil

			newPath := m.pathInput.Value()
			absPath, err := filepath.Abs(newPath)
			if err != nil {
				m.err = fmt.Errorf("invalid path: %w", err)
				return m, nil
			}
			if err := os.Chdir(absPath); err != nil {
				m.err = fmt.Errorf("path does not exist: %s", absPath)
				return m, nil
			}
			m.setWorkDir(absPath)
			m.lastPathValue = newPath
			m.err = nil

			// Move to next field
			switch m.focus {
			case focusPath:
				m.focus = focusSearch
				m.pathInput.Blur()
				m.searchInput.Focus()
			case focusSearch:
				m.focus = focusList
				m.searchInput.Blur()
			}

			return m, func() tea.Msg {
				files, err := scanFiles(m.workDir, m.searchInput.Value())
				return scanCompleteMsg{files: files, err: err}
			}
		case "ctrl+r":
			// Reload files
			// Clear previous errors first
			m.err = nil

			newPath := m.pathInput.Value()
			absPath, err := filepath.Abs(newPath)
			if err != nil {
				m.err = fmt.Errorf("invalid path: %w", err)
				return m, nil
			}
			if err := os.Chdir(absPath); err != nil {
				m.err = fmt.Errorf("path does not exist: %s", absPath)
				return m, nil
			}
			m.setWorkDir(absPath)
			m.lastPathValue = newPath
			m.err = nil
			return m, func() tea.Msg {
				files, err := scanFiles(m.workDir, m.searchInput.Value())
				return scanCompleteMsg{files: files, err: err}
			}
		default:
			// Let the input handle all other keys (including typing)
			switch m.focus {
			case focusSearch:
				m.searchInput, cmd = m.searchInput.Update(msg)
				// Only filter in-memory while typing - don't scan filesystem
				m.filterFiles()
				// Start debounce timer for automatic scan after typing stops
				debounceCmd := m.startDebounceTimer()
				return m, tea.Batch(cmd, debounceCmd)
			case focusPath:
				m.pathInput, cmd = m.pathInput.Update(msg)
				// Start debounce timer for automatic scan after typing stops
				debounceCmd := m.startDebounceTimer()
				return m, tea.Batch(cmd, debounceCmd)
			}
		}
	}

	// Handle file list and other commands when NOT in input mode
	switch msg.String() {
	case "ctrl+c", "q":
		return m, tea.Quit

	case "?":
		// Toggle help overlay
		m.showHelp = !m.showHelp
		return m, nil

	case "esc":
		// Close help overlay if open
		if m.showHelp {
			m.showHelp = false
			return m, nil
		}

	case "tab":
		// Cycle focus forward: path -> search -> file list -> path
		// Trigger scan when leaving file list to enter path field (if values changed)
		var scanCmd tea.Cmd
		if m.focus == focusList {
			scanCmd = m.triggerScanIfNeeded()
		}

		switch m.focus {
		case focusPath:
			m.focus = focusSearch
			m.pathInput.Blur()
			m.searchInput.Focus()
		case focusSearch:
			m.focus = focusList
			m.searchInput.Blur()
		case focusList:
			m.focus = focusPath
			m.pathInput.Focus()
		}
		return m, scanCmd

	case "shift+tab":
		// Cycle focus backward: path <- search <- file list <- path
		// Trigger scan when leaving file list to enter search field (if values changed)
		var scanCmd tea.Cmd
		if m.focus == focusList {
			scanCmd = m.triggerScanIfNeeded()
		}

		switch m.focus {
		case focusPath:
			m.focus = focusList
			m.pathInput.Blur()
		case focusSearch:
			m.focus = focusPath
			m.searchInput.Blur()
			m.pathInput.Focus()
		case focusList:
			m.focus = focusSearch
			m.searchInput.Focus()
		}
		return m, scanCmd

	case "p", "ctrl+p":
		// Cycle through preview modes (works in any focus mode)
		m.previewMode = (m.previewMode + 1) % 3 // Cycle: hidden -> plain -> diff -> hidden
		m.previewScroll = 0
		return m, nil

	case "pgdown", "ctrl+d", "end":
		// Scroll preview down (works in any focus when preview is visible)
		// end key is fn+down on MacBook
		m.scrollPreview(10)
		return m, nil

	case "pgup", "ctrl+u", "home":
		// Scroll preview up (works in any focus when preview is visible)
		// home key is fn+up on MacBook
		m.scrollPreview(-10)
		return m, nil

	case "ctrl+r":
		// Reload: change to the path and rescan files
		// Clear previous errors first
		m.err = nil

		newPath := m.pathInput.Value()
		absPath, err := filepath.Abs(newPath)
		if err != nil {
			m.err = fmt.Errorf("invalid path: %w", err)
			return m, nil
		}

		if err := os.Chdir(absPath); err != nil {
			m.err = fmt.Errorf("path does not exist: %s", absPath)
			return m, nil
		}

		m.setWorkDir(absPath)
		m.lastPathValue = newPath
		m.err = nil

		// Rescan files in new directory
		return m, func() tea.Msg {
			files, err := scanFiles(m.workDir, m.searchInput.Value())
			return scanCompleteMsg{files: files, err: err}
		}

	case "up", "k":
		if m.focus == focusList {
			if m.cursor > 0 {
				m.cursor--
				m.previewScroll = 0
				m.adjustViewport()
			}
		}

	case "down", "j":
		if m.focus == focusList {
			if m.cursor < len(m.filteredFiles)-1 {
				m.cursor++
				m.previewScroll = 0
				m.adjustViewport()
			}
		}

	case "s":
		// Mark current file as source (when on file list)
		if m.focus == focusList && m.cursor < len(m.filteredFiles) {
			file := m.filteredFiles[m.cursor]
			m.sourceFile = &file
			delete(m.selected, file.Path) // the source is never its own target
		}

	case "space":
		// Toggle target selection (when on file list)
		if m.focus == focusList && m.cursor < len(m.filteredFiles) {
			file := m.filteredFiles[m.cursor]
			if _, marked := m.selected[file.Path]; marked {
				delete(m.selected, file.Path)
			} else if m.sourceFile == nil || m.sourceFile.Path != file.Path {
				m.selected[file.Path] = file
			}
		}

	case "enter":
		// Proceed to confirmation if we have source and targets
		if m.sourceFile != nil && len(m.selected) > 0 {
			m.mode = modeConfirm
			m.initGitWorkflow()
			m.resizeInputs()
		}
	}

	return m, nil
}

func (m *model) updateConfirm(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	// Handle textarea input when focused
	if m.confirmFocus == focusCommitMsg {
		var cmd tea.Cmd
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "esc":
			// Go back to selection mode
			m.mode = modeSelect
			return m, nil
		case "tab":
			// Move to next field
			m.confirmFocus = focusPushToggle
			m.commitMsgInput.Blur()
			return m, nil
		case "shift+tab":
			// Move to previous field
			m.confirmFocus = focusBranchName
			m.commitMsgInput.Blur()
			m.branchNameInput.Focus()
			return m, nil
		default:
			// Let textarea handle the input
			m.commitMsgInput, cmd = m.commitMsgInput.Update(msg)
			return m, cmd
		}
	}

	// Handle branch name input when focused
	if m.confirmFocus == focusBranchName {
		var cmd tea.Cmd
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "esc":
			m.mode = modeSelect
			return m, nil
		case "tab":
			m.confirmFocus = focusCommitMsg
			m.branchNameInput.Blur()
			m.commitMsgInput.Focus()
			return m, nil
		case "shift+tab":
			m.confirmFocus = focusGitEnabled
			m.branchNameInput.Blur()
			return m, nil
		case "enter":
			// Move to commit message
			m.confirmFocus = focusCommitMsg
			m.branchNameInput.Blur()
			m.commitMsgInput.Focus()
			return m, nil
		default:
			m.branchNameInput, cmd = m.branchNameInput.Update(msg)
			return m, cmd
		}
	}

	// Handle other keys
	switch msg.String() {
	case "ctrl+c", "q":
		return m, tea.Quit

	case "esc":
		// Go back to selection mode
		m.mode = modeSelect
		return m, nil

	case "ctrl+g":
		// Quick toggle git enabled
		m.gitEnabled = !m.gitEnabled
		return m, nil

	case "tab":
		// Cycle focus forward
		switch m.confirmFocus {
		case focusCopyButton:
			m.confirmFocus = focusCancelButton
		case focusCancelButton:
			if m.gitEnabled {
				m.confirmFocus = focusGitEnabled
			} else {
				// When git disabled, cycle back to copy button
				m.confirmFocus = focusCopyButton
			}
		case focusGitEnabled:
			m.confirmFocus = focusBranchName
			m.branchNameInput.Focus()
		case focusBranchName:
			m.confirmFocus = focusCommitMsg
			m.branchNameInput.Blur()
			m.commitMsgInput.Focus()
		case focusCommitMsg:
			m.confirmFocus = focusPushToggle
			m.commitMsgInput.Blur()
		case focusPushToggle:
			m.confirmFocus = focusCopyButton
		}
		return m, nil

	case "shift+tab":
		// Cycle focus backward
		switch m.confirmFocus {
		case focusCopyButton:
			if m.gitEnabled {
				m.confirmFocus = focusPushToggle
			} else {
				// When git disabled, cycle back to cancel button
				m.confirmFocus = focusCancelButton
			}
		case focusCancelButton:
			m.confirmFocus = focusCopyButton
		case focusGitEnabled:
			m.confirmFocus = focusCancelButton
		case focusBranchName:
			m.confirmFocus = focusGitEnabled
			m.branchNameInput.Blur()
		case focusCommitMsg:
			m.confirmFocus = focusBranchName
			m.commitMsgInput.Blur()
			m.branchNameInput.Focus()
		case focusPushToggle:
			m.confirmFocus = focusCommitMsg
			m.commitMsgInput.Focus()
		}
		return m, nil

	case "space":
		// Toggle checkboxes
		switch m.confirmFocus {
		case focusGitEnabled:
			m.gitEnabled = !m.gitEnabled
		case focusPushToggle:
			m.shouldPush = !m.shouldPush
		}
		return m, nil

	case "enter":
		// Execute on copy button or cancel button
		switch m.confirmFocus {
		case focusCopyButton:
			// Validate branch name if git is enabled
			if m.gitEnabled {
				branchName := m.branchNameInput.Value()
				if err := validateBranchName(branchName); err != nil {
					m.err = fmt.Errorf("invalid branch name: %w", err)
					return m, nil
				}
			}

			// Perform the copy operation
			err := m.copySourceToTargets()
			if err != nil {
				m.err = err
				return m, nil
			}

			// Generate summary
			m.exitSummary = m.generateExitSummary()

			// Perform git workflow if enabled
			if m.gitEnabled && len(m.gitRepos) > 0 {
				branchName := m.branchNameInput.Value()
				commitMsg := m.commitMsgInput.Value()

				successRepos, errors := performGitWorkflow(m.gitRepos, branchName, commitMsg, m.shouldPush)

				// Handle errors
				if len(errors) > 0 {
					errMsg := "Git workflow errors:\n"
					for _, err := range errors {
						errMsg += fmt.Sprintf("- %v\n", err)
					}
					if len(successRepos) > 0 {
						errMsg += fmt.Sprintf("\nSuccessfully committed to %d repositories", len(successRepos))
					}
					m.err = fmt.Errorf("%s", errMsg)
					return m, nil
				}

				// Add git info to summary
				m.exitSummary += m.generateGitSummary(successRepos, branchName)
			}

			return m, tea.Quit
		case focusCancelButton:
			// Cancel and go back to selection
			m.mode = modeSelect
			return m, nil
		}
		return m, nil
	}

	return m, nil
}

// setWorkDir changes the directory that paths are relative to. Marks from the old
// directory are dropped: the same relative path would name another file.
func (m *model) setWorkDir(dir string) {
	if dir == m.workDir {
		return
	}
	m.workDir = dir
	m.sourceFile = nil
	m.selected = make(map[string]FileInfo)
}

// targets returns the marked files in path order.
func (m *model) targets() []FileInfo {
	targets := make([]FileInfo, 0, len(m.selected))
	for _, file := range m.selected {
		targets = append(targets, file)
	}
	slices.SortFunc(targets, func(a, b FileInfo) int { return strings.Compare(a.Path, b.Path) })
	return targets
}

func (m *model) filterFiles() {
	query := strings.ToLower(m.searchInput.Value())
	if query == "" {
		m.filteredFiles = m.files
		m.resetCursorIfNeeded()
		return
	}

	m.filteredFiles = []FileInfo{}
	for _, file := range m.files {
		if matchesFilePattern(file.Path, query) {
			m.filteredFiles = append(m.filteredFiles, file)
		}
	}

	m.resetCursorIfNeeded()
}

func (m *model) resetCursorIfNeeded() {
	// Reset cursor if out of bounds
	if m.cursor >= len(m.filteredFiles) {
		m.cursor = maxInt(0, len(m.filteredFiles)-1)
	}
	m.adjustViewport()
}

// matchesFilePattern checks if a file path matches a pattern
// Supports both glob patterns (*.go) and substring matching
func matchesFilePattern(filePath, pattern string) bool {
	pattern = strings.ToLower(pattern)
	filePath = strings.ToLower(filePath)

	// Extract just the filename from the path for glob matching
	filename := filepath.Base(filePath)

	// If pattern contains *, use glob matching on filename
	if strings.Contains(pattern, "*") {
		matched, err := filepath.Match(pattern, filename)
		if err == nil && matched {
			return true
		}
		// Also try matching against full path for patterns like "src/*.go"
		matched, err = filepath.Match(pattern, filePath)
		return err == nil && matched
	}

	// Otherwise, simple substring match on full path
	return strings.Contains(filePath, pattern)
}

func (m *model) adjustViewport() {
	maxVisible := m.listRows()

	if m.cursor < m.viewport {
		m.viewport = m.cursor
	} else if m.cursor >= m.viewport+maxVisible {
		m.viewport = m.cursor - maxVisible + 1
	}
}

// summary is what to print once the program has ended; empty if nothing was synced.
func (m model) summary() string {
	return m.exitSummary
}

func (m *model) copySourceToTargets() error {
	if m.sourceFile == nil {
		return fmt.Errorf("no source file selected")
	}

	for _, target := range m.targets() {
		if err := copyFile(m.sourceFile.Path, target.Path); err != nil {
			return fmt.Errorf("failed to copy to %s: %w", target.Path, err)
		}
	}

	return nil
}

// initGitWorkflow initializes git workflow fields when entering confirm mode
func (m *model) initGitWorkflow() {
	// Initialize branch name input
	m.branchNameInput = textinput.New()
	m.branchNameInput.Placeholder = "Branch name..."
	m.branchNameInput.CharLimit = 100
	m.branchNameInput.SetWidth(50)

	// Generate default branch name from source filename
	sourceName := "filesync"
	if m.sourceFile != nil {
		sourceName = normalizeBranchName(m.sourceFile.Path)
	}
	m.branchNameInput.SetValue(fmt.Sprintf("chore/filesync-%s", sourceName))

	// Initialize commit message textarea
	m.commitMsgInput = textarea.New()
	m.commitMsgInput.Placeholder = "Commit message..."
	m.commitMsgInput.CharLimit = 1000
	m.commitMsgInput.SetWidth(50)
	m.commitMsgInput.SetHeight(5)

	// Generate default commit message
	targetFiles := make([]string, 0, len(m.selected))
	for _, file := range m.targets() {
		targetFiles = append(targetFiles, file.Path)
	}

	commitMsg := fmt.Sprintf("chore: Sync %s from source\n\nSynchronized from %s\nTarget files:\n",
		filepath.Base(m.sourceFile.Path),
		m.sourceFile.Path)
	for _, target := range targetFiles {
		commitMsg += fmt.Sprintf("- %s\n", target)
	}
	m.commitMsgInput.SetValue(commitMsg)

	// Detect git repos for target files using extracted function
	targetPaths := make([]string, 0, len(m.selected))
	for _, file := range m.targets() {
		targetPaths = append(targetPaths, filepath.Join(m.workDir, file.Path))
	}

	m.gitRepos = groupFilesByRepo(targetPaths)

	// Enable git by default if we have git repos
	m.gitEnabled = len(m.gitRepos) > 0
	m.shouldPush = false             // Safer default
	m.confirmFocus = focusCopyButton // Start on copy button
}

// generateExitSummary creates a summary of files copied
func (m *model) generateExitSummary() string {
	var summary strings.Builder
	summary.WriteString("\nFile sync completed successfully!\n\n")
	fmt.Fprintf(&summary, "Source: %s\n", m.sourceFile.Path)
	fmt.Fprintf(&summary, "\nCopied to %d target(s):\n", len(m.selected))

	for _, file := range m.targets() {
		fmt.Fprintf(&summary, "  - %s\n", file.Path)
	}

	return summary.String()
}

// generateGitSummary creates a summary of git operations
func (m *model) generateGitSummary(repos []string, branchName string) string {
	var summary strings.Builder
	summary.WriteString("\nGit Workflow Summary:\n")
	fmt.Fprintf(&summary, "\n✓ Successfully committed to %d repository(ies):\n", len(repos))
	for _, repo := range repos {
		fmt.Fprintf(&summary, "  - %s\n", repo)
	}
	fmt.Fprintf(&summary, "\nBranch: %s\n", branchName)
	if m.shouldPush {
		summary.WriteString("Push: YES (pushed to origin)\n")
	} else {
		summary.WriteString("Push: NO (you can push manually later)\n")
	}
	summary.WriteString("\nNext steps:\n")
	summary.WriteString("  - Review commits: git log -1 (in each repository)\n")
	if !m.shouldPush {
		fmt.Fprintf(&summary, "  - Push to remote: git push -u origin %s\n", branchName)
		summary.WriteString("  - Create pull requests on GitHub/GitLab\n")
	}
	return summary.String()
}

func formatSize(size int64) string {
	const unit = 1024
	if size < unit {
		return fmt.Sprintf("%d B", size)
	}
	div, exp := int64(unit), 0
	for n := size / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(size)/float64(div), "KMGTPE"[exp])
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
