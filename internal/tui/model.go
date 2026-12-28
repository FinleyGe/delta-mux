package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"

	"github.com/FinleyGe/delta-mux/internal/config"
	"github.com/FinleyGe/delta-mux/internal/daemon"
	"github.com/FinleyGe/delta-mux/internal/mux"
)

// Options configures the Bubbletea TUI.
type Options struct {
	Client         *daemon.IPCClient
	DataDir        string
	CloseOnSelect  bool
	ToggleTUIKey   string
	Theme          string
	Context        context.Context
	CurrentNodeID  string
	CurrentTabID   string
	CurrentTabName string
}

// Model is the main Bubbletea state machine for delta-mux.
type Model struct {
	client         *daemon.IPCClient
	dataDir        string
	prefs          tuiPrefs
	closeOnSelect  bool
	toggleTUIKey   string
	initialNodeID  string
	initialTabID   string
	initialTabName string
	initialApplied bool

	width  int
	height int

	state        daemon.StateSnapshot
	rows         []TreeRow
	cursor       int
	scrollOffset int

	groupMode     GroupMode
	collapsed     map[string]bool
	expandedNodes map[string]bool
	showArchived  bool

	filtering   bool
	filterInput textinput.Model

	modal         activeModal
	newModal      newModalState
	forkModal     forkModalState
	editModal     editModalState
	projectsModal projectsModalState
	resumeModal   resumeModalState
	settingsModal settingsModalState
	targetNode    daemon.NodeView
	diffResp    daemon.DiffResponse
	diffVP      viewport.Model
	mergeResult daemon.MergeResponse
	copiedClip  bool

	busy           bool
	busyLabel      string
	loadErr        string
	syncPollActive bool
	spinner        spinner.Model
	toast          string
	toastErr       bool
	toastSeq       int
}

type stateLoadedMsg struct {
	state daemon.StateSnapshot
	err   error
}

type actionDoneMsg struct {
	toast           string
	err             error
	refresh         bool
	selectID        string
	closeOnDone     bool
	createdRepoPath string
}

type diffLoadedMsg struct {
	resp daemon.DiffResponse
	err  error
}

type mergeDoneMsg struct {
	resp daemon.MergeResponse
	err  error
}

type configSavedMsg struct {
	resp daemon.ConfigResponse
	err  error
}

type sessionsLoadedMsg struct {
	node              daemon.NodeView
	resp              daemon.SessionsResponse
	openPaneIfTabOpen bool
	autoFocusIfEmpty  bool
	err               error
}

type sessionsHiddenMsg struct {
	resp daemon.HideSessionsResponse
	all  bool
	err  error
}

type clearToastMsg struct {
	seq int
}

type bgSyncPollMsg struct{}

// New constructs a new TUI Model.
func New(opts Options) Model {
	ApplyTheme(opts.Theme)

	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = lipgloss.NewStyle().Foreground(colorAccent)

	fi := textinput.New()
	fi.Placeholder = "filter by name, repo, tag..."
	fi.CharLimit = 96
	fi.Width = 32
	styleTextInput(&fi)

	prefs := loadTUIPrefs(opts.DataDir)
	groupMode := GroupByTag
	if gm, ok := ParseGroupMode(prefs.GroupMode); ok {
		groupMode = gm
	}

	return Model{
		client:         opts.Client,
		dataDir:        opts.DataDir,
		prefs:          prefs,
		closeOnSelect:  opts.CloseOnSelect,
		toggleTUIKey:   strings.TrimSpace(opts.ToggleTUIKey),
		initialNodeID:  strings.TrimSpace(opts.CurrentNodeID),
		initialTabID:   strings.TrimSpace(opts.CurrentTabID),
		initialTabName: strings.TrimSpace(opts.CurrentTabName),
		groupMode:      groupMode,
		collapsed:      make(map[string]bool),
		expandedNodes:  make(map[string]bool),
		filterInput:    fi,
		spinner:        sp,
		busy:           true,
		busyLabel:      "Loading worktrees...",
	}
}

// Run launches the Bubbletea TUI program in alt-screen mode.
func Run(opts Options) error {
	m := New(opts)
	progOpts := []tea.ProgramOption{tea.WithAltScreen()}
	if opts.Context != nil {
		progOpts = append(progOpts, tea.WithContext(opts.Context))
	}
	p := tea.NewProgram(m, progOpts...)
	_, err := p.Run()
	if opts.Context != nil && opts.Context.Err() != nil && errors.Is(err, tea.ErrProgramKilled) {
		return nil
	}
	return err
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(m.spinner.Tick, m.fetchStateCmd())
}

func (m Model) fetchStateCmd() tea.Cmd {
	c := m.client
	return func() tea.Msg {
		if c == nil {
			return stateLoadedMsg{err: fmt.Errorf("daemon client not initialized")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var snap daemon.StateSnapshot
		err := c.GetJSON(ctx, "/api/state", &snap)
		return stateLoadedMsg{state: snap, err: err}
	}
}

func (m *Model) expandAncestorsFor(nodeID string) {
	if nodeID == "" {
		return
	}
	if m.collapsed == nil {
		m.collapsed = make(map[string]bool)
	}
	if m.expandedNodes == nil {
		m.expandedNodes = make(map[string]bool)
	}
	byID := make(map[string]daemon.NodeView, len(m.state.Nodes))
	for _, nv := range m.state.Nodes {
		byID[nv.Node.ID] = nv
	}
	cur, ok := byID[nodeID]
	if !ok {
		return
	}
	visited := map[string]bool{nodeID: true}
	for cur.Node.ParentID != "" {
		pid := cur.Node.ParentID
		if visited[pid] {
			break
		}
		visited[pid] = true
		parent, ok := byID[pid]
		if !ok {
			break
		}
		if !m.showArchived && parent.Node.Archived {
			break
		}
		m.expandedNodes[pid] = true
		cur = parent
	}
	m.collapsed[groupKeyFor(cur, m.groupMode)] = false
}

func (m Model) resolveInitialNodeID() string {
	if m.initialNodeID != "" {
		for _, nv := range m.state.Nodes {
			if nv.Node.ID == m.initialNodeID || nv.Node.ThreadID == m.initialNodeID {
				return nv.Node.ID
			}
		}
	}
	// Zellij tab IDs are small session-scoped integers reused across sessions, so
	// closed/archived nodes may retain stale TabIDs. Prefer live TabOpen nodes and
	// TabName matches before falling back to bare TabID.
	if m.initialTabID != "" && m.initialTabName != "" {
		for _, nv := range m.state.Nodes {
			if nv.TabOpen && nv.Node.TabID == m.initialTabID && nv.Node.TabName == m.initialTabName {
				return nv.Node.ID
			}
		}
	}
	if m.initialTabName != "" {
		for _, nv := range m.state.Nodes {
			if nv.TabOpen && nv.Node.TabName == m.initialTabName {
				return nv.Node.ID
			}
		}
	}
	if m.initialTabID != "" {
		for _, nv := range m.state.Nodes {
			if nv.TabOpen && nv.Node.TabID == m.initialTabID {
				return nv.Node.ID
			}
		}
	}
	if m.initialTabName != "" {
		for _, nv := range m.state.Nodes {
			if !nv.Node.Archived && nv.Node.TabName == m.initialTabName {
				return nv.Node.ID
			}
		}
	}
	if m.initialTabID != "" {
		for _, nv := range m.state.Nodes {
			if !nv.Node.Archived && nv.Node.TabID == m.initialTabID {
				return nv.Node.ID
			}
		}
	}
	return ""
}

func (m *Model) rebuildRows(keepSelectID string) {
	selectedID := keepSelectID
	selectedGroupKey := ""
	if keepSelectID != "" {
		m.expandAncestorsFor(keepSelectID)
	} else if r, ok := m.selectedRow(); ok {
		if r.Kind == RowNode {
			selectedID = r.View.Node.ID
		} else if r.Kind == RowGroup {
			selectedGroupKey = r.GroupKey
		}
	}
	m.rows = BuildTreeRows(m.state.Nodes, m.groupMode, m.collapsed, m.expandedNodes, m.filterInput.Value(), m.showArchived)
	if len(m.rows) == 0 {
		m.cursor = 0
		m.scrollOffset = 0
		return
	}
	if selectedID != "" {
		for i, r := range m.rows {
			if r.Kind == RowNode && r.View.Node.ID == selectedID {
				m.cursor = i
				return
			}
		}
	}
	if selectedGroupKey != "" {
		for i, r := range m.rows {
			if r.Kind == RowGroup && r.GroupKey == selectedGroupKey {
				m.cursor = i
				return
			}
		}
	}
	if m.cursor >= len(m.rows) {
		m.cursor = len(m.rows) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
	// On initial load, land on the first worktree node rather than group header.
	if selectedID == "" && selectedGroupKey == "" && m.cursor == 0 && len(m.rows) > 1 && m.rows[0].Kind == RowGroup {
		m.cursor = 1
	}
}

func (m Model) selectedRow() (TreeRow, bool) {
	if m.cursor < 0 || m.cursor >= len(m.rows) {
		return TreeRow{}, false
	}
	return m.rows[m.cursor], true
}

func (m Model) selectedNode() (daemon.NodeView, bool) {
	r, ok := m.selectedRow()
	if !ok || r.Kind != RowNode {
		return daemon.NodeView{}, false
	}
	return r.View, true
}

func (m Model) keybindings() config.KeybindingsConfig {
	return m.state.Keybindings.WithDefaults()
}

func (m *Model) setToast(msg string, isErr bool) tea.Cmd {
	m.toastSeq++
	seq := m.toastSeq
	m.toast = msg
	m.toastErr = isErr
	dur := 4 * time.Second
	if isErr {
		dur = 10 * time.Second
	}
	return tea.Tick(dur, func(time.Time) tea.Msg {
		return clearToastMsg{seq: seq}
	})
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		if m.modal == modalDiff {
			m.resizeDiffViewport()
		}
		return m, nil

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case clearToastMsg:
		if msg.seq == m.toastSeq {
			m.toast = ""
			m.toastErr = false
		}
		return m, nil

	case stateLoadedMsg:
		m.busy = false
		m.busyLabel = ""
		if msg.err != nil {
			if len(m.rows) == 0 {
				m.loadErr = msg.err.Error()
			}
			return m, m.setToast(msg.err.Error(), true)
		}
		m.loadErr = ""
		m.state = msg.state
		keepID := ""
		if !m.initialApplied {
			m.initialApplied = true
			keepID = m.resolveInitialNodeID()
		}
		m.rebuildRows(keepID)
		if msg.state.Syncing && !m.syncPollActive {
			m.syncPollActive = true
			return m, tea.Tick(1500*time.Millisecond, func(time.Time) tea.Msg {
				return bgSyncPollMsg{}
			})
		}
		return m, nil

	case bgSyncPollMsg:
		m.syncPollActive = false
		if m.busy || m.modal != modalNone {
			return m, nil
		}
		return m, m.fetchStateCmd()

	case actionDoneMsg:
		m.busy = false
		m.busyLabel = ""
		if msg.err != nil {
			var cmds []tea.Cmd
			cmds = append(cmds, m.setToast(msg.err.Error(), true))
			if msg.refresh {
				if msg.selectID != "" {
					cmds = append(cmds, m.fetchStateAndSelectCmd(msg.selectID))
				} else {
					cmds = append(cmds, m.fetchStateCmd())
				}
			}
			return m, tea.Batch(cmds...)
		}
		if msg.createdRepoPath != "" {
			m.prefs.recordRecentRepo(msg.createdRepoPath)
			_ = saveTUIPrefs(m.dataDir, m.prefs)
		}
		if msg.closeOnDone && m.closeOnSelect {
			return m, tea.Quit
		}
		var cmds []tea.Cmd
		if msg.toast != "" {
			cmds = append(cmds, m.setToast(msg.toast, false))
		}
		if msg.refresh {
			if msg.selectID != "" {
				// Refresh state and move cursor to newly created/forked node.
				cmds = append(cmds, m.fetchStateAndSelectCmd(msg.selectID))
			} else {
				cmds = append(cmds, m.fetchStateCmd())
			}
		}
		return m, tea.Batch(cmds...)

	case selectAfterStateMsg:
		m.busy = false
		m.busyLabel = ""
		if msg.err != nil {
			return m, m.setToast(msg.err.Error(), true)
		}
		m.state = msg.state
		m.rebuildRows(msg.selectID)
		return m, nil

	case diffLoadedMsg:
		m.busy = false
		m.busyLabel = ""
		if msg.err != nil {
			return m, m.setToast("Diff failed: "+msg.err.Error(), true)
		}
		m.diffResp = msg.resp
		m.modal = modalDiff
		m.resizeDiffViewport()
		m.diffVP.SetContent(FormatDiffContent(msg.resp))
		m.diffVP.GotoTop()
		return m, nil

	case mergeDoneMsg:
		m.busy = false
		m.busyLabel = ""
		if msg.err != nil {
			m.modal = modalNone
			return m, m.setToast("Merge failed: "+msg.err.Error(), true)
		}
		m.mergeResult = msg.resp
		m.copiedClip = false
		if len(msg.resp.Conflicts) > 0 && msg.resp.ConflictPrompt != "" {
			m.copiedClip = copyToClipboard(msg.resp.ConflictPrompt)
		}
		m.modal = modalMergeResult
		return m, m.fetchStateCmd()

	case configSavedMsg:
		m.busy = false
		m.busyLabel = ""
		if msg.err != nil {
			return m, m.setToast("Save settings failed: "+msg.err.Error(), true)
		}
		ApplyTheme(msg.resp.Config.Theme)
		toast := fmt.Sprintf("Saved settings (%s)", filepath.Base(msg.resp.ConfigPath))
		if msg.resp.Config.Theme == "auto" {
			toast = "Saved settings (reopen TUI if switching back to auto theme)"
		}
		return m, tea.Batch(m.setToast(toast, false), m.fetchStateCmd())

	case sessionsLoadedMsg:
		m.busy = false
		m.busyLabel = ""
		if msg.err != nil {
			if msg.autoFocusIfEmpty {
				m.busy = true
				m.busyLabel = fmt.Sprintf("Opening %q...", msg.node.Node.Name)
				return m, tea.Batch(m.spinner.Tick, m.focusWorktreeCmd(msg.node.Node.ID, daemon.FocusWorktreeRequest{NewSession: true}, true))
			}
			return m, m.setToast("Load sessions failed: "+msg.err.Error(), true)
		}
		if msg.autoFocusIfEmpty && len(msg.resp.Sessions) == 0 {
			m.busy = true
			m.busyLabel = fmt.Sprintf("Opening %q...", msg.node.Node.Name)
			return m, tea.Batch(m.spinner.Tick, m.focusWorktreeCmd(msg.node.Node.ID, daemon.FocusWorktreeRequest{NewSession: true}, true))
		}
		presetName := msg.node.Node.Preset
		if presetName == "" {
			presetName = m.state.DefaultPreset
		}
		m.resumeModal = initResumeModal(msg.node, msg.resp.Sessions, presetName, msg.openPaneIfTabOpen)
		m.modal = modalResume
		return m, nil

	case sessionsHiddenMsg:
		m.busy = false
		m.busyLabel = ""
		if msg.err != nil {
			return m, m.setToast("Hide session failed: "+msg.err.Error(), true)
		}
		m.resumeModal.setSessions(msg.resp.Sessions)
		toast := "Hidden session"
		if msg.all {
			toast = fmt.Sprintf("Hidden %d session(s)", msg.resp.Hidden)
		}
		return m, tea.Batch(m.setToast(toast, false), m.fetchStateCmd())

	case tea.KeyMsg:
		if msg.String() == "ctrl+c" {
			return m, tea.Quit
		}
		if m.toggleTUIKey != "" && mux.MatchToggleKey(msg.String(), m.toggleTUIKey) {
			return m, tea.Quit
		}
		if m.busy {
			if msg.String() == "q" || msg.String() == "esc" {
				return m, tea.Quit
			}
			return m, nil
		}
		return m.handleKey(msg)
	}

	if m.modal == modalDiff {
		var cmd tea.Cmd
		m.diffVP, cmd = m.diffVP.Update(msg)
		return m, cmd
	}
	return m, nil
}

type selectAfterStateMsg struct {
	state    daemon.StateSnapshot
	selectID string
	err      error
}

func (m Model) fetchStateAndSelectCmd(selectID string) tea.Cmd {
	c := m.client
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var snap daemon.StateSnapshot
		err := c.GetJSON(ctx, "/api/state", &snap)
		return selectAfterStateMsg{state: snap, selectID: selectID, err: err}
	}
}

func (m *Model) resizeDiffViewport() {
	w := m.width - 6
	h := m.height - 6
	if w < 40 {
		w = 40
	}
	if h < 10 {
		h = 10
	}
	m.diffVP = viewport.New(w, h)
	m.diffVP.SetContent(FormatDiffContent(m.diffResp))
}

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// Active modals consume all keystrokes first.
	switch m.modal {
	case modalNew:
		submit, cancel, cmd := m.newModal.update(msg)
		if cancel {
			m.modal = modalNone
			return m, nil
		}
		if submit {
			req := daemon.CreateWorktreeRequest{
				RepoPath:   strings.TrimSpace(m.newModal.repoBox.Value()),
				ExtraRepos: m.newModal.selectedExtraRepos(),
				Name:       strings.TrimSpace(m.newModal.nameInput.Value()),
				Tag:        strings.TrimSpace(m.newModal.tagInput.Value()),
				Revision:   strings.TrimSpace(m.newModal.revInput.Value()),
				Preset:     m.newModal.presets[m.newModal.presetIdx],
				OpenTab:    true,
			}
			m.modal = modalNone
			m.busy = true
			displayName := req.Name
			if displayName == "" {
				displayName = "New Thread"
			}
			m.busyLabel = fmt.Sprintf("Creating %q...", displayName)
			return m, tea.Batch(m.spinner.Tick, m.createWorktreeCmd(req))
		}
		return m, cmd

	case modalEdit:
		action, cmd := m.editModal.update(msg)
		switch action.kind {
		case editActionClose:
			m.modal = modalNone
			return m, nil
		case editActionOpenProjects:
			m.projectsModal = initProjectsModal(m.editModal.node, m.mergedRepoSuggestions())
			m.modal = modalProjects
			return m, textinput.Blink
		case editActionSave:
			if !action.renameChanged && !action.tagChanged && !action.presetChanged {
				m.modal = modalNone
				return m, nil
			}
			nodeID := m.editModal.node.Node.ID
			m.modal = modalNone
			m.busy = true
			m.busyLabel = "Saving worktree..."
			return m, tea.Batch(m.spinner.Tick, m.saveWorktreeEditCmd(nodeID, action))
		}
		return m, cmd

	case modalProjects:
		action, cmd := m.projectsModal.update(msg)
		switch action.kind {
		case projectsActionClose:
			m.editModal.applyFocus()
			m.modal = modalEdit
			return m, textinput.Blink
		case projectsActionAttach:
			nodeID := m.projectsModal.node.Node.ID
			m.modal = modalNone
			m.busy = true
			m.busyLabel = fmt.Sprintf("Attaching %s...", filepath.Base(action.repoPath))
			return m, tea.Batch(m.spinner.Tick, m.attachRepoCmd(nodeID, action.repoPath))
		case projectsActionDetach:
			nodeID := m.projectsModal.node.Node.ID
			m.modal = modalNone
			m.busy = true
			m.busyLabel = fmt.Sprintf("Detaching %s...", action.repoName)
			return m, tea.Batch(m.spinner.Tick, m.detachRepoCmd(nodeID, action.worktreeRef, action.repoName))
		case projectsActionOpenPane:
			nodeID := m.projectsModal.node.Node.ID
			m.modal = modalNone
			m.busy = true
			m.busyLabel = fmt.Sprintf("Opening %s pane...", action.repoName)
			return m, tea.Batch(m.spinner.Tick, m.openProjectPaneCmd(nodeID, action.worktreeRef, action.repoName))
		}
		return m, cmd

	case modalResume:
		action := m.resumeModal.update(msg)
		switch action.kind {
		case resumeActionClose:
			m.modal = modalNone
			return m, nil
		case resumeActionResume:
			nodeID := m.resumeModal.node.Node.ID
			openPane := m.resumeModal.openPaneIfTabOpen
			m.modal = modalNone
			m.busy = true
			m.busyLabel = fmt.Sprintf("Resuming %s session...", action.agent)
			return m, tea.Batch(m.spinner.Tick, m.focusWorktreeCmd(nodeID, daemon.FocusWorktreeRequest{
				SessionID:         action.sessionID,
				Agent:             action.agent,
				MountDir:          action.mountDir,
				OpenPaneIfTabOpen: openPane,
			}, true))
		case resumeActionNew:
			nodeID := m.resumeModal.node.Node.ID
			nodeName := m.resumeModal.node.Node.Name
			openPane := m.resumeModal.openPaneIfTabOpen
			m.modal = modalNone
			m.busy = true
			m.busyLabel = fmt.Sprintf("Starting new session in %q...", nodeName)
			return m, tea.Batch(m.spinner.Tick, m.focusWorktreeCmd(nodeID, daemon.FocusWorktreeRequest{
				NewSession:        true,
				OpenPaneIfTabOpen: openPane,
			}, true))
		case resumeActionHide:
			nodeID := m.resumeModal.node.Node.ID
			m.busy = true
			m.busyLabel = "Hiding session..."
			return m, tea.Batch(m.spinner.Tick, m.hideSessionsCmd(nodeID, daemon.HideSessionsRequest{
				ID:    action.sessionID,
				Agent: action.agent,
			}, false))
		case resumeActionClearAll:
			nodeID := m.resumeModal.node.Node.ID
			m.busy = true
			m.busyLabel = "Hiding all sessions..."
			return m, tea.Batch(m.spinner.Tick, m.hideSessionsCmd(nodeID, daemon.HideSessionsRequest{
				All: true,
			}, true))
		}
		return m, nil

	case modalFork:
		submit, cancel, cmd := m.forkModal.update(msg)
		if cancel {
			m.modal = modalNone
			return m, nil
		}
		if submit {
			parentID := m.forkModal.parent.Node.ID
			req := daemon.ForkWorktreeRequest{
				Name:    strings.TrimSpace(m.forkModal.nameInput.Value()),
				Prompt:  strings.TrimSpace(m.forkModal.promptInput.Value()),
				Tag:     strings.TrimSpace(m.forkModal.tagInput.Value()),
				Preset:  m.forkModal.presets[m.forkModal.presetIdx],
				OpenTab: true,
			}
			m.modal = modalNone
			m.busy = true
			displayName := req.Name
			if displayName == "" {
				displayName = "Fork"
			}
			m.busyLabel = fmt.Sprintf("Forking %q...", displayName)
			return m, tea.Batch(m.spinner.Tick, m.forkWorktreeCmd(parentID, req))
		}
		return m, cmd

	case modalUnmountConfirm:
		switch msg.String() {
		case "y", "enter":
			node := m.targetNode.Node
			m.modal = modalNone
			m.busy = true
			m.busyLabel = fmt.Sprintf("Unmounting %q...", node.Name)
			return m, tea.Batch(m.spinner.Tick, m.unmountWorktreeCmd(node.ID))
		case "n", "esc", "q":
			m.modal = modalNone
			return m, nil
		}
		return m, nil

	case modalArchiveConfirm:
		switch msg.String() {
		case "y", "enter":
			node := m.targetNode.Node
			childCount := activeDescendantCount(m.state.Nodes, node.ID)
			m.modal = modalNone
			m.busy = true
			if childCount == 1 {
				m.busyLabel = fmt.Sprintf("Archiving & unmounting %q (+1 child)...", node.Name)
			} else if childCount > 1 {
				m.busyLabel = fmt.Sprintf("Archiving & unmounting %q (+%d children)...", node.Name, childCount)
			} else {
				m.busyLabel = fmt.Sprintf("Archiving & unmounting %q...", node.Name)
			}
			return m, tea.Batch(m.spinner.Tick, m.archiveWorktreeCmd(node.ID))
		case "n", "esc", "q":
			m.modal = modalNone
			return m, nil
		}
		return m, nil

	case modalMergeConfirm:
		switch msg.String() {
		case "y", "enter":
			node := m.targetNode.Node
			m.modal = modalNone
			m.busy = true
			m.busyLabel = fmt.Sprintf("Merging %q into parent...", node.Name)
			return m, tea.Batch(m.spinner.Tick, m.mergeWorktreeCmd(node.ID))
		case "n", "esc", "q":
			m.modal = modalNone
			return m, nil
		}
		return m, nil

	case modalMergeResult:
		switch msg.String() {
		case "enter":
			parentID := m.mergeResult.ParentID
			m.modal = modalNone
			if parentID != "" {
				m.busy = true
				m.busyLabel = fmt.Sprintf("Focusing parent %q...", m.mergeResult.ParentName)
				return m, tea.Batch(m.spinner.Tick, m.focusWorktreeCmd(parentID, daemon.FocusWorktreeRequest{}, true))
			}
			return m, nil
		case "a":
			if len(m.mergeResult.Conflicts) == 0 && m.mergeResult.ChildID != "" {
				childID := m.mergeResult.ChildID
				m.modal = modalNone
				m.busy = true
				m.busyLabel = fmt.Sprintf("Archiving merged child %q...", m.mergeResult.ChildName)
				return m, tea.Batch(m.spinner.Tick, m.archiveWorktreeCmd(childID))
			}
		case "esc", "q":
			m.modal = modalNone
			return m, nil
		}
		return m, nil

	case modalDiff:
		switch msg.String() {
		case "esc", "q":
			m.modal = modalNone
			return m, nil
		case "m":
			if m.diffResp.Mode == "merge" && m.diffResp.ChildID != "" {
				if nv, ok := m.selectedNode(); ok {
					m.targetNode = nv
					m.modal = modalMergeConfirm
					return m, nil
				}
			}
		}
		var cmd tea.Cmd
		m.diffVP, cmd = m.diffVP.Update(msg)
		return m, cmd

	case modalSettings:
		submit, cancel, cmd := m.settingsModal.update(msg)
		if cancel {
			m.modal = modalNone
			return m, nil
		}
		if submit {
			req := m.settingsModal.request()
			m.modal = modalNone
			m.busy = true
			m.busyLabel = "Saving settings..."
			return m, tea.Batch(m.spinner.Tick, m.saveConfigCmd(req))
		}
		return m, cmd

	case modalHelp:
		key := msg.String()
		kb := m.keybindings()
		if key == "esc" || key == "q" || config.MatchKey(key, kb.Help) || config.MatchKey(key, kb.Quit) {
			m.modal = modalNone
			return m, nil
		}
		if config.MatchKey(key, kb.Settings) {
			m.settingsModal = initSettingsModal(m.state)
			m.modal = modalSettings
			return m, textinput.Blink
		}
		return m, nil
	}

	// Filter input mode.
	if m.filtering {
		switch msg.String() {
		case "esc":
			m.filtering = false
			m.filterInput.Blur()
			m.filterInput.SetValue("")
			m.rebuildRows("")
			return m, nil
		case "enter":
			m.filtering = false
			m.filterInput.Blur()
			return m, nil
		default:
			var cmd tea.Cmd
			m.filterInput, cmd = m.filterInput.Update(msg)
			m.rebuildRows("")
			return m, cmd
		}
	}

	// Main tree keyboard shortcuts (all customizable via [keybindings] in config.toml).
	key := msg.String()
	kb := m.keybindings()
	switch {
	case config.MatchKey(key, kb.Quit):
		return m, tea.Quit

	case config.MatchKey(key, kb.Help):
		m.modal = modalHelp
		return m, nil

	case config.MatchKey(key, kb.Down):
		if m.cursor < len(m.rows)-1 {
			m.cursor++
		}
		return m, nil

	case config.MatchKey(key, kb.Up):
		if m.cursor > 0 {
			m.cursor--
		}
		return m, nil

	case config.MatchKey(key, kb.Right):
		r, ok := m.selectedRow()
		if !ok {
			return m, nil
		}
		if r.Kind == RowGroup && r.Collapsed {
			m.collapsed[r.GroupKey] = false
			m.rebuildRows("")
			return m, nil
		}
		if r.Kind == RowNode && r.HasChildren && r.Collapsed {
			m.expandedNodes[r.View.Node.ID] = true
			m.rebuildRows("")
			return m, nil
		}
		if childIdx, ok := FirstChildIndex(m.rows, m.cursor); ok {
			m.cursor = childIdx
		}
		return m, nil

	case config.MatchKey(key, kb.Left):
		r, ok := m.selectedRow()
		if !ok {
			return m, nil
		}
		if r.Kind == RowGroup && !r.Collapsed {
			m.collapsed[r.GroupKey] = true
			m.rebuildRows("")
			return m, nil
		}
		if r.Kind == RowNode && r.HasChildren && !r.Collapsed {
			delete(m.expandedNodes, r.View.Node.ID)
			m.rebuildRows("")
			return m, nil
		}
		if parentIdx, ok := ParentIndex(m.rows, m.cursor); ok {
			m.cursor = parentIdx
		}
		return m, nil

	case config.MatchKey(key, kb.ToggleGroup):
		r, ok := m.selectedRow()
		if !ok {
			return m, nil
		}
		if r.Kind == RowGroup {
			m.collapsed[r.GroupKey] = !m.collapsed[r.GroupKey]
			m.rebuildRows("")
		} else if r.Kind == RowNode && r.HasChildren {
			id := r.View.Node.ID
			if m.expandedNodes[id] {
				delete(m.expandedNodes, id)
			} else {
				m.expandedNodes[id] = true
			}
			m.rebuildRows("")
		}
		return m, nil

	case config.MatchKey(key, kb.Focus):
		r, ok := m.selectedRow()
		if !ok {
			return m, nil
		}
		if r.Kind == RowGroup {
			m.collapsed[r.GroupKey] = !m.collapsed[r.GroupKey]
			m.rebuildRows("")
			return m, nil
		}
		if r.View.Node.Archived {
			return m, m.setToast(fmt.Sprintf("Worktree is archived — press %q to unarchive first", config.PrimaryKey(kb.Archive)), true)
		}
		// If tab is already open or worktree is not yet mounted, focus/mount directly.
		if r.View.TabOpen || !r.View.Mounted {
			m.busy = true
			m.busyLabel = fmt.Sprintf("Opening %q...", r.View.Node.Name)
			return m, tea.Batch(m.spinner.Tick, m.focusWorktreeCmd(r.View.Node.ID, daemon.FocusWorktreeRequest{}, true))
		}
		// Mounted worktree with closed tab: respect resume_policy.
		policy := strings.ToLower(strings.TrimSpace(m.state.ResumePolicy))
		switch policy {
		case "new":
			m.busy = true
			m.busyLabel = fmt.Sprintf("Opening %q...", r.View.Node.Name)
			return m, tea.Batch(m.spinner.Tick, m.focusWorktreeCmd(r.View.Node.ID, daemon.FocusWorktreeRequest{NewSession: true}, true))
		case "last":
			m.busy = true
			m.busyLabel = fmt.Sprintf("Resuming %q...", r.View.Node.Name)
			return m, tea.Batch(m.spinner.Tick, m.focusWorktreeCmd(r.View.Node.ID, daemon.FocusWorktreeRequest{ResumeLast: true}, true))
		default: // "ask"
			m.busy = true
			m.busyLabel = fmt.Sprintf("Checking sessions for %q...", r.View.Node.Name)
			return m, tea.Batch(m.spinner.Tick, m.fetchSessionsCmd(r.View, false, true))
		}

	case config.MatchKey(key, kb.Resume):
		nv, ok := m.selectedNode()
		if !ok {
			return m, m.setToast("Select a worktree to resume a session", true)
		}
		if nv.Node.Archived {
			return m, m.setToast("Unarchive worktree before resuming sessions", true)
		}
		if !nv.Mounted {
			return m, m.setToast(fmt.Sprintf("Worktree is not mounted — press %s to mount first", config.PrimaryKey(kb.Focus)), true)
		}
		m.busy = true
		m.busyLabel = fmt.Sprintf("Loading sessions for %q...", nv.Node.Name)
		return m, tea.Batch(m.spinner.Tick, m.fetchSessionsCmd(nv, true, false))

	case config.MatchKey(key, kb.New):
		m.newModal = initNewModal(m.mergedRepoSuggestions(), m.state.PresetOrder, m.state.DefaultPreset)
		m.modal = modalNew
		return m, textinput.Blink

	case config.MatchKey(key, kb.Fork):
		nv, ok := m.selectedNode()
		if !ok {
			return m, m.setToast("Select a worktree to fork", true)
		}
		if nv.Node.Archived {
			return m, m.setToast("Unarchive worktree before forking", true)
		}
		m.forkModal = initForkModal(nv, m.state.PresetOrder, m.state.DefaultPreset)
		m.modal = modalFork
		return m, textinput.Blink

	case config.MatchKey(key, kb.Diff):
		nv, ok := m.selectedNode()
		if !ok {
			return m, m.setToast("Select a worktree to diff", true)
		}
		m.busy = true
		m.busyLabel = fmt.Sprintf("Computing diff for %q...", nv.Node.Name)
		return m, tea.Batch(m.spinner.Tick, m.diffWorktreeCmd(nv.Node.ID))

	case config.MatchKey(key, kb.Merge):
		nv, ok := m.selectedNode()
		if !ok {
			return m, m.setToast("Select a forked worktree to merge", true)
		}
		if nv.Node.ParentID == "" {
			return m, m.setToast("Root worktree has no parent to merge into", true)
		}
		if nv.Node.Archived {
			return m, m.setToast("Cannot merge an archived worktree", true)
		}
		m.targetNode = nv
		m.modal = modalMergeConfirm
		return m, nil

	case config.MatchKey(key, kb.Unmount):
		nv, ok := m.selectedNode()
		if !ok {
			return m, m.setToast("Select a worktree to unmount", true)
		}
		if !nv.Mounted && !nv.TabOpen {
			return m, m.setToast("Worktree is already unmounted", false)
		}
		m.targetNode = nv
		m.modal = modalUnmountConfirm
		return m, nil

	case config.MatchKey(key, kb.Archive):
		nv, ok := m.selectedNode()
		if !ok {
			return m, m.setToast("Select a worktree to archive or unarchive", true)
		}
		if nv.Node.Archived {
			m.busy = true
			m.busyLabel = fmt.Sprintf("Unarchiving %q...", nv.Node.Name)
			return m, tea.Batch(m.spinner.Tick, m.unarchiveWorktreeCmd(nv.Node.ID))
		}
		m.targetNode = nv
		m.modal = modalArchiveConfirm
		return m, nil

	case config.MatchKey(key, kb.Edit):
		nv, ok := m.selectedNode()
		if !ok {
			return m, m.setToast("Select a worktree to edit", true)
		}
		m.editModal = initEditModal(nv, m.state.PresetOrder, m.state.DefaultPreset)
		m.modal = modalEdit
		return m, textinput.Blink

	case config.MatchKey(key, kb.Settings):
		m.settingsModal = initSettingsModal(m.state)
		m.modal = modalSettings
		return m, textinput.Blink

	case config.MatchKey(key, kb.OpenDelta):
		nv, ok := m.selectedNode()
		if !ok {
			return m, nil
		}
		m.busy = true
		m.busyLabel = "Opening in Delta..."
		return m, tea.Batch(m.spinner.Tick, m.openInDeltaCmd(nv.Node.ID))

	case config.MatchKey(key, kb.Group):
		if m.groupMode == GroupByTag {
			m.groupMode = GroupByRepo
		} else {
			m.groupMode = GroupByTag
		}
		m.prefs.GroupMode = m.groupMode.Key()
		_ = saveTUIPrefs(m.dataDir, m.prefs)
		m.rebuildRows("")
		return m, m.setToast("Grouped by "+m.groupMode.Label(), false)

	case config.MatchKey(key, kb.Filter):
		m.filtering = true
		m.filterInput.Focus()
		return m, textinput.Blink

	case config.MatchKey(key, kb.ShowArchived):
		m.showArchived = !m.showArchived
		m.rebuildRows("")
		if m.showArchived {
			return m, m.setToast("Showing archived worktrees", false)
		}
		return m, m.setToast("Hiding archived worktrees", false)

	case config.MatchKey(key, kb.Refresh):
		m.busy = true
		m.busyLabel = "Syncing from Delta..."
		return m, tea.Batch(m.spinner.Tick, m.syncAndFetchStateCmd())
	}

	return m, nil
}

func (m Model) syncAndFetchStateCmd() tea.Cmd {
	c := m.client
	return func() tea.Msg {
		if c == nil {
			return stateLoadedMsg{err: fmt.Errorf("daemon client not initialized")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = c.PostJSON(ctx, "/api/sync", nil, nil)
		var snap daemon.StateSnapshot
		err := c.GetJSON(ctx, "/api/state", &snap)
		return stateLoadedMsg{state: snap, err: err}
	}
}

func (m Model) mergedRepoSuggestions() []daemon.RepoSuggestion {
	knownByPath := make(map[string]daemon.RepoSuggestion, len(m.state.Repos))
	for _, r := range m.state.Repos {
		cleaned := filepath.Clean(config.ExpandHome(strings.TrimSpace(r.Path)))
		if cleaned == "" {
			continue
		}
		rCopy := r
		rCopy.Path = cleaned
		knownByPath[cleaned] = rCopy
	}

	recentPaths := append([]string(nil), m.prefs.RecentRepoPaths...)
	if len(recentPaths) == 0 {
		// Fallback for first run: promote the most recently created root node's repo.
		var latest daemon.NodeView
		var hasLatest bool
		for _, nv := range m.state.Nodes {
			if nv.Node.ParentID != "" || strings.TrimSpace(nv.Node.RepoPath) == "" {
				continue
			}
			if !hasLatest || nv.Node.CreatedAt.After(latest.Node.CreatedAt) {
				latest = nv
				hasLatest = true
			}
		}
		if hasLatest {
			recentPaths = append(recentPaths, latest.Node.RepoPath)
		}
	}

	seen := make(map[string]bool, len(recentPaths)+len(m.state.Repos))
	out := make([]daemon.RepoSuggestion, 0, len(recentPaths)+len(m.state.Repos))

	for _, rp := range recentPaths {
		cleaned := filepath.Clean(config.ExpandHome(strings.TrimSpace(rp)))
		if cleaned == "" || seen[cleaned] {
			continue
		}
		if r, ok := knownByPath[cleaned]; ok {
			seen[cleaned] = true
			out = append(out, r)
			continue
		}
		if fi, err := os.Stat(cleaned); err == nil && fi.IsDir() {
			seen[cleaned] = true
			out = append(out, daemon.RepoSuggestion{
				Name: filepath.Base(cleaned),
				Path: cleaned,
			})
		}
	}

	for _, r := range m.state.Repos {
		cleaned := filepath.Clean(config.ExpandHome(strings.TrimSpace(r.Path)))
		if cleaned == "" || seen[cleaned] {
			continue
		}
		seen[cleaned] = true
		rCopy := r
		rCopy.Path = cleaned
		out = append(out, rCopy)
	}
	return out
}

func (m Model) createWorktreeCmd(req daemon.CreateWorktreeRequest) tea.Cmd {
	c := m.client
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
		defer cancel()
		var resp daemon.ActionNodeResponse
		if err := c.PostJSON(ctx, "/api/worktrees", req, &resp); err != nil {
			return actionDoneMsg{err: err}
		}
		toast := fmt.Sprintf("Created %q", resp.Node.Node.Name)
		if resp.Notice != "" {
			toast += " (" + resp.Notice + ")"
		}
		return actionDoneMsg{
			toast:           toast,
			refresh:         true,
			selectID:        resp.Node.Node.ID,
			closeOnDone:     resp.TabOpened,
			createdRepoPath: resp.Node.Node.RepoPath,
		}
	}
}

func (m Model) forkWorktreeCmd(parentID string, req daemon.ForkWorktreeRequest) tea.Cmd {
	c := m.client
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
		defer cancel()
		var resp daemon.ActionNodeResponse
		if err := c.PostJSON(ctx, "/api/worktrees/"+parentID+"/fork", req, &resp); err != nil {
			return actionDoneMsg{err: err}
		}
		toast := fmt.Sprintf("Forked %q", resp.Node.Node.Name)
		if resp.Notice != "" {
			toast += " (" + resp.Notice + ")"
		}
		return actionDoneMsg{
			toast:       toast,
			refresh:     true,
			selectID:    resp.Node.Node.ID,
			closeOnDone: resp.TabOpened,
		}
	}
}

func (m Model) focusWorktreeCmd(id string, req daemon.FocusWorktreeRequest, closeAfter bool) tea.Cmd {
	c := m.client
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
		defer cancel()
		var resp daemon.ActionNodeResponse
		if err := c.PostJSON(ctx, "/api/worktrees/"+id+"/focus", req, &resp); err != nil {
			return actionDoneMsg{err: err}
		}
		if !resp.TabOpened && resp.Notice != "" {
			return actionDoneMsg{
				err:      fmt.Errorf("%s", resp.Notice),
				refresh:  true,
				selectID: id,
			}
		}
		toast := fmt.Sprintf("Focused %q", resp.Node.Node.Name)
		if resp.Notice != "" {
			toast = resp.Notice
		}
		return actionDoneMsg{
			toast:       toast,
			refresh:     true,
			selectID:    id,
			closeOnDone: closeAfter && resp.TabOpened,
		}
	}
}

func (m Model) fetchSessionsCmd(nv daemon.NodeView, openPaneIfTabOpen bool, autoFocusIfEmpty bool) tea.Cmd {
	c := m.client
	return func() tea.Msg {
		if c == nil {
			return sessionsLoadedMsg{node: nv, openPaneIfTabOpen: openPaneIfTabOpen, autoFocusIfEmpty: autoFocusIfEmpty, err: fmt.Errorf("daemon client not initialized")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var resp daemon.SessionsResponse
		err := c.GetJSON(ctx, "/api/worktrees/"+nv.Node.ID+"/sessions", &resp)
		return sessionsLoadedMsg{
			node:              nv,
			resp:              resp,
			openPaneIfTabOpen: openPaneIfTabOpen,
			autoFocusIfEmpty:  autoFocusIfEmpty,
			err:               err,
		}
	}
}

func (m Model) diffWorktreeCmd(id string) tea.Cmd {
	c := m.client
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		var resp daemon.DiffResponse
		err := c.GetJSON(ctx, "/api/worktrees/"+id+"/diff", &resp)
		return diffLoadedMsg{resp: resp, err: err}
	}
}

func (m Model) mergeWorktreeCmd(id string) tea.Cmd {
	c := m.client
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
		defer cancel()
		var resp daemon.MergeResponse
		err := c.PostJSON(ctx, "/api/worktrees/"+id+"/merge", nil, &resp)
		return mergeDoneMsg{resp: resp, err: err}
	}
}

func (m Model) unmountWorktreeCmd(id string) tea.Cmd {
	c := m.client
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		var resp daemon.ActionNodeResponse
		if err := c.PostJSON(ctx, "/api/worktrees/"+id+"/unmount", nil, &resp); err != nil {
			return actionDoneMsg{err: err}
		}
		return actionDoneMsg{
			toast:    fmt.Sprintf("Unmounted %q", resp.Node.Node.Name),
			refresh:  true,
			selectID: id,
		}
	}
}

func activeDescendantCount(nodes []daemon.NodeView, rootID string) int {
	if rootID == "" || len(nodes) == 0 {
		return 0
	}
	childrenByParent := make(map[string][]daemon.NodeView)
	for _, nv := range nodes {
		if nv.Node.ParentID != "" {
			childrenByParent[nv.Node.ParentID] = append(childrenByParent[nv.Node.ParentID], nv)
		}
	}
	visited := map[string]bool{rootID: true}
	count := 0
	var walk func(parentID string)
	walk = func(parentID string) {
		for _, ch := range childrenByParent[parentID] {
			if visited[ch.Node.ID] {
				continue
			}
			visited[ch.Node.ID] = true
			if !ch.Node.Archived {
				count++
			}
			walk(ch.Node.ID)
		}
	}
	walk(rootID)
	return count
}

func (m Model) archiveWorktreeCmd(id string) tea.Cmd {
	c := m.client
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		var resp daemon.ActionNodeResponse
		if err := c.PostJSON(ctx, "/api/worktrees/"+id+"/archive", nil, &resp); err != nil {
			return actionDoneMsg{err: err}
		}
		totalChildren := len(resp.ArchivedChildren) + len(resp.ArchivedSubthreadIDs)
		toast := fmt.Sprintf("Archived & unmounted %q", resp.Node.Node.Name)
		if totalChildren == 1 {
			toast += " (+1 child)"
		} else if totalChildren > 1 {
			toast += fmt.Sprintf(" (+%d children)", totalChildren)
		}
		if resp.Notice != "" {
			toast += " (" + resp.Notice + ")"
		}
		return actionDoneMsg{toast: toast, refresh: true}
	}
}

func (m Model) unarchiveWorktreeCmd(id string) tea.Cmd {
	c := m.client
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
		defer cancel()
		var resp daemon.ActionNodeResponse
		if err := c.PostJSON(ctx, "/api/worktrees/"+id+"/unarchive", nil, &resp); err != nil {
			return actionDoneMsg{err: err}
		}
		return actionDoneMsg{
			toast:    fmt.Sprintf("Unarchived %q", resp.Node.Node.Name),
			refresh:  true,
			selectID: id,
		}
	}
}

func (m Model) openInDeltaCmd(id string) tea.Cmd {
	c := m.client
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := c.PostJSON(ctx, "/api/worktrees/"+id+"/open", nil, nil); err != nil {
			return actionDoneMsg{err: err}
		}
		return actionDoneMsg{toast: "Opened in Delta Desktop"}
	}
}

func (m Model) saveWorktreeEditCmd(id string, action editAction) tea.Cmd {
	c := m.client
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()

		var updatedParts []string
		var renameNotice string
		var finalName string

		if action.renameChanged {
			var resp daemon.ActionNodeResponse
			if err := c.PostJSON(ctx, "/api/worktrees/"+id+"/rename", daemon.RenameRequest{
				Name: action.newName,
				Auto: action.autoName,
			}, &resp); err != nil {
				return actionDoneMsg{err: err}
			}
			finalName = resp.Node.Node.Name
			renameNotice = resp.Notice
			if action.autoName {
				updatedParts = append(updatedParts, "auto title")
			} else {
				updatedParts = append(updatedParts, "name")
			}
		}
		if action.tagChanged {
			if err := c.PostJSON(ctx, "/api/worktrees/"+id+"/tag", daemon.TagRequest{Tag: action.newTag}, nil); err != nil {
				return actionDoneMsg{err: err}
			}
			updatedParts = append(updatedParts, "tag")
		}
		if action.presetChanged {
			if err := c.PostJSON(ctx, "/api/worktrees/"+id+"/preset", daemon.PresetRequest{Preset: action.newPreset}, nil); err != nil {
				return actionDoneMsg{err: err}
			}
			updatedParts = append(updatedParts, "preset")
		}

		toast := "Updated worktree"
		switch {
		case renameNotice != "":
			toast = renameNotice
		case len(updatedParts) == 1 && action.renameChanged:
			if action.autoName {
				toast = fmt.Sprintf("Auto title enabled (%q)", finalName)
			} else {
				toast = fmt.Sprintf("Renamed to %q", finalName)
			}
		case len(updatedParts) == 1 && action.tagChanged:
			toast = "Updated tag"
		case len(updatedParts) == 1 && action.presetChanged:
			toast = fmt.Sprintf("Preset set to %q", action.newPreset)
		case len(updatedParts) > 1:
			toast = "Updated " + strings.Join(updatedParts, ", ")
		}
		return actionDoneMsg{toast: toast, refresh: true, selectID: id}
	}
}

func (m Model) hideSessionsCmd(id string, req daemon.HideSessionsRequest, all bool) tea.Cmd {
	c := m.client
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var resp daemon.HideSessionsResponse
		if err := c.DeleteJSON(ctx, "/api/worktrees/"+id+"/sessions", req, &resp); err != nil {
			return sessionsHiddenMsg{err: err, all: all}
		}
		return sessionsHiddenMsg{resp: resp, all: all}
	}
}

func (m Model) attachRepoCmd(id, repoPath string) tea.Cmd {
	c := m.client
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
		defer cancel()
		var resp daemon.ActionNodeResponse
		if err := c.PostJSON(ctx, "/api/worktrees/"+id+"/attach", daemon.AttachRepoRequest{RepoPath: repoPath}, &resp); err != nil {
			return actionDoneMsg{err: err}
		}
		toast := resp.Notice
		if toast == "" {
			toast = fmt.Sprintf("Attached %s", filepath.Base(repoPath))
		}
		return actionDoneMsg{toast: toast, refresh: true, selectID: id}
	}
}

func (m Model) detachRepoCmd(id, worktreeRef, repoName string) tea.Cmd {
	c := m.client
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		var resp daemon.ActionNodeResponse
		if err := c.PostJSON(ctx, "/api/worktrees/"+id+"/detach", daemon.DetachRepoRequest{
			WorktreeRef: worktreeRef,
			RepoName:    repoName,
		}, &resp); err != nil {
			return actionDoneMsg{err: err}
		}
		toast := resp.Notice
		if toast == "" {
			toast = fmt.Sprintf("Detached %s", repoName)
		}
		return actionDoneMsg{toast: toast, refresh: true, selectID: id}
	}
}

func (m Model) openProjectPaneCmd(id, worktreeRef, repoName string) tea.Cmd {
	c := m.client
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
		defer cancel()
		var resp daemon.ActionNodeResponse
		if err := c.PostJSON(ctx, "/api/worktrees/"+id+"/pane", daemon.OpenProjectPaneRequest{
			WorktreeRef: worktreeRef,
			RepoName:    repoName,
		}, &resp); err != nil {
			return actionDoneMsg{err: err}
		}
		toast := resp.Notice
		if toast == "" {
			toast = fmt.Sprintf("Opened %s pane", repoName)
		}
		return actionDoneMsg{toast: toast, refresh: true, selectID: id, closeOnDone: resp.TabOpened}
	}
}

func (m Model) saveConfigCmd(req daemon.UpdateConfigRequest) tea.Cmd {
	c := m.client
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var resp daemon.ConfigResponse
		err := c.PostJSON(ctx, "/api/config", req, &resp)
		return configSavedMsg{resp: resp, err: err}
	}
}

// View renders the full TUI layout.
func (m Model) View() string {
	w := m.width
	h := m.height
	if w <= 0 {
		w = 110
	}
	if h <= 0 {
		h = 34
	}

	// Full-screen diff viewport modal.
	if m.modal == modalDiff {
		footer := styleMuted.Render("↑/↓/PgUp/PgDn scroll")
		if m.diffResp.Mode == "merge" {
			footer += styleMuted.Render("  ·  ") + styleKeyHint.Render("m") + styleKeyDesc.Render(" merge into parent")
		}
		footer += styleMuted.Render("  ·  ") + styleKeyHint.Render("Esc/q") + styleKeyDesc.Render(" back")
		box := stylePaneFocused.Width(w - 2).Height(h - 3).Render(m.diffVP.View())
		return box + "\n " + footer
	}

	// Centered modal dialogs.
	switch m.modal {
	case modalNew:
		return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, m.newModal.view())
	case modalFork:
		return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, m.forkModal.view())
	case modalEdit:
		return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, m.editModal.view())
	case modalProjects:
		return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, m.projectsModal.view())
	case modalResume:
		return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, m.resumeModal.view())

	case modalUnmountConfirm:
		muxUnit := "Zellij tab"
		switch m.state.MuxName {
		case mux.BackendHerdr:
			muxUnit = "Herdr workspace"
		case mux.BackendHerdrApp:
			muxUnit = "Herdr.app space"
		}
		body := styleModalTitle.Render("Unmount Worktree") + "\n\n" +
			fmt.Sprintf("Unmount %q (%s)?\n\n", m.targetNode.Node.Name, m.targetNode.Node.RepoName) +
			styleMuted.Render(fmt.Sprintf("• Closes its %s (if open) and stops delta thread mount\n• Pending local edits are flushed to Delta before unmounting\n• Does NOT archive the Delta thread — press Enter anytime to remount", muxUnit)) + "\n\n" +
			styleKeyHint.Render("y / Enter") + styleKeyDesc.Render(" unmount   ") +
			styleKeyHint.Render("n / Esc") + styleKeyDesc.Render(" cancel")
		return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, styleModal.Render(body))
	case modalArchiveConfirm:
		muxUnit := "Zellij tab"
		childUnit := "tab"
		childUnits := "tabs"
		switch m.state.MuxName {
		case mux.BackendHerdr:
			muxUnit = "Herdr workspace"
			childUnit = "workspace"
			childUnits = "workspaces"
		case mux.BackendHerdrApp:
			muxUnit = "Herdr.app space"
			childUnit = "space"
			childUnits = "spaces"
		}
		childCount := activeDescendantCount(m.state.Nodes, m.targetNode.Node.ID)
		promptLine := fmt.Sprintf("Archive %q (%s)?", m.targetNode.Node.Name, m.targetNode.Node.RepoName)
		extraNote := ""
		if childCount == 1 {
			promptLine = fmt.Sprintf("Archive %q (%s) and 1 child worktree?", m.targetNode.Node.Name, m.targetNode.Node.RepoName)
			extraNote = fmt.Sprintf("\n• Also closes %s, unmounts, and archives 1 active child worktree", childUnit)
		} else if childCount > 1 {
			promptLine = fmt.Sprintf("Archive %q (%s) and %d child worktrees?", m.targetNode.Node.Name, m.targetNode.Node.RepoName, childCount)
			extraNote = fmt.Sprintf("\n• Also closes %s, unmounts, and archives %d active child worktrees", childUnits, childCount)
		}
		kb := m.keybindings()
		body := styleModalTitle.Render("Archive & Unmount Worktree") + "\n\n" +
			promptLine + "\n\n" +
			styleMuted.Render(fmt.Sprintf("• Closes its %s and unmounts local checkout\n• Archives its Delta thread (worktree history is NEVER deleted)%s\n• Press '%s' + '%s' anytime to restore", muxUnit, extraNote, config.PrimaryKey(kb.ShowArchived), config.PrimaryKey(kb.Archive))) + "\n\n" +
			styleKeyHint.Render("y / Enter") + styleKeyDesc.Render(" archive   ") +
			styleKeyHint.Render("n / Esc") + styleKeyDesc.Render(" cancel")
		return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, styleModal.Render(body))

	case modalMergeConfirm:
		parentName := m.parentNameFor(m.targetNode.Node.ParentID)
		body := styleModalTitle.Render("Merge Forked Worktree") + "\n\n" +
			fmt.Sprintf("Merge %q → %q?\n\n", m.targetNode.Node.Name, parentName) +
			styleMuted.Render("Delta will apply changes into the parent worktree.\nAny text conflicts will be written with conflict markers\nand a conflict prompt will be copied to your clipboard.") + "\n\n" +
			styleKeyHint.Render("y / Enter") + styleKeyDesc.Render(" merge   ") +
			styleKeyHint.Render("n / Esc") + styleKeyDesc.Render(" cancel")
		return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, styleModal.Render(body))
	case modalMergeResult:
		return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, m.renderMergeResultModal())
	case modalSettings:
		return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, m.settingsModal.view())
	case modalHelp:
		return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, renderHelpModal(m.state, w-4, h-2))
	}

	// Top header bar.
	activeCount := 0
	mountedCount := 0
	for _, nv := range m.state.Nodes {
		if !nv.Node.Archived {
			activeCount++
			if nv.Mounted {
				mountedCount++
			}
		}
	}
	headerLeft := styleHeader.Render("delta-mux") +
		styleMuted.Render(fmt.Sprintf(" %d worktrees · %d mounted · group:%s", activeCount, mountedCount, m.groupMode.Label()))
	if m.showArchived {
		headerLeft += styleWarn.Render(" · +archived")
	}
	headerRight := ""
	if m.busy {
		headerRight = m.spinner.View() + " " + styleBadge.Render(m.busyLabel)
	} else if m.toast != "" && !m.toastErr {
		headerRight = styleSuccess.Render("✓ " + m.toast)
	} else if m.state.Syncing {
		headerRight = m.spinner.View() + " " + styleMuted.Render("Syncing Delta...")
	}
	gap := w - lipgloss.Width(headerLeft) - lipgloss.Width(headerRight) - 2
	if gap < 1 {
		gap = 1
	}
	topBar := headerLeft + strings.Repeat(" ", gap) + headerRight

	// Dedicated full-width error banner so long CLI errors are never clipped off-screen.
	errHeight := 0
	errBanner := ""
	if m.toastErr && m.toast != "" {
		msg := strings.ReplaceAll(strings.TrimSpace(m.toast), "\n", " ")
		errBanner = styleErrBanner.Render("✗ " + padOrTrim(msg, max(20, w-4)))
		errHeight = 1
	}

	// Optional filter bar.
	filterHeight := 0
	filterBar := ""
	if m.filtering || strings.TrimSpace(m.filterInput.Value()) != "" {
		filterBar = "  " + styleBadge.Render("/") + " " + m.filterInput.View()
		filterHeight = 1
	}

	bodyHeight := h - 4 - filterHeight - errHeight
	if bodyHeight < 8 {
		bodyHeight = 8
	}

	var body string
	if w < 86 {
		// Narrow layout: tree pane only.
		body = m.renderTreePane(w-2, bodyHeight)
	} else {
		leftW := (w * 46) / 100
		if leftW < 36 {
			leftW = 36
		}
		rightW := w - leftW - 4
		if rightW < 32 {
			rightW = 32
		}
		leftPane := m.renderTreePane(leftW, bodyHeight)
		rightPane := m.renderDetailPane(rightW, bodyHeight)
		body = lipgloss.JoinHorizontal(lipgloss.Top, leftPane, " ", rightPane)
	}

	footer := m.renderFooter(w)
	sections := []string{topBar}
	if errBanner != "" {
		sections = append(sections, errBanner)
	}
	if filterBar != "" {
		sections = append(sections, filterBar)
	}
	sections = append(sections, body, footer)
	return strings.Join(sections, "\n")
}

func (m Model) renderTreePane(paneW, paneH int) string {
	innerW := paneW - 4
	innerH := paneH - 2
	if innerW < 20 {
		innerW = 20
	}
	if innerH < 4 {
		innerH = 4
	}

	if len(m.rows) == 0 {
		var empty string
		switch {
		case m.busy:
			label := strings.TrimSpace(m.busyLabel)
			if label == "" {
				label = "Loading worktrees..."
			}
			empty = "\n  " + m.spinner.View() + " " + styleMuted.Render(label)
		case m.loadErr != "":
			errText := strings.ReplaceAll(strings.TrimSpace(m.loadErr), "\n", " ")
			empty = "\n" +
				styleError.Render("  Failed to load worktrees.") + "\n\n" +
				styleMuted.Render("  "+padOrTrim(errText, max(20, innerW-2))) + "\n\n" +
				"  Press " + styleKeyHint.Render("r") + styleMuted.Render(" to retry.")
		case strings.TrimSpace(m.filterInput.Value()) != "":
			empty = "\n" +
				styleMuted.Render("  No matching worktrees.") + "\n\n" +
				"  Press " + styleKeyHint.Render("Esc") + styleMuted.Render(" to clear filter.")
		default:
			empty = "\n" +
				styleMuted.Render("  No worktrees yet.") + "\n\n" +
				"  Press " + styleKeyHint.Render("n") + styleMuted.Render(" to create a root worktree,") + "\n" +
				"  " + styleKeyHint.Render("r") + styleMuted.Render(" to sync existing worktrees from Delta,") + "\n" +
				styleMuted.Render("  or run `delta-mux adopt <thread-id>`.")
		}
		return stylePaneFocused.Width(paneW).Height(paneH).Render(empty)
	}

	// Render each row (group headers take 1 line; root nodes take 2 lines with `repo · tag` subtitle; child nodes take 1 line).
	type renderedItem struct {
		lines []string
	}
	items := make([]renderedItem, len(m.rows))
	cursorLineStart := 0
	cursorLineEnd := 0
	totalLines := 0

	for i, r := range m.rows {
		selected := i == m.cursor
		var itemLines []string
		if r.Kind == RowGroup {
			caret := "▾"
			if r.Collapsed {
				caret = "▸"
			}
			txt := fmt.Sprintf("%s %s (%d)", caret, r.GroupKey, r.GroupCount)
			txt = padOrTrim(txt, innerW)
			if selected {
				itemLines = []string{styleGroupHeaderSelected.Render(txt)}
			} else {
				itemLines = []string{styleGroupHeader.Render(txt)}
			}
		} else {
			nv := r.View
			dot := m.nodeStatusDot(nv)
			prefix := r.TreePrefix
			if r.HasChildren {
				if r.Collapsed {
					prefix += "▸ "
				} else {
					prefix += "▾ "
				}
			} else if r.Depth == 0 {
				prefix += "  "
			}
			title := nv.Node.Name
			if nv.Node.Archived {
				title += " [archived]"
			}
			countSuffix := ""
			countW := 0
			if r.HasChildren && r.DescendantCount > 0 {
				countSuffix = fmt.Sprintf(" (%d)", r.DescendantCount)
				countW = runewidth.StringWidth(countSuffix)
			}
			line1Plain := prefix + title
			avail := innerW - 3 - countW
			if avail < 10 {
				countSuffix = ""
				avail = max(10, innerW-3)
			}
			line1Trimmed := padOrTrim(line1Plain, avail)
			var rowLine string
			switch {
			case selected:
				rowLine = styleRowSelected.Render(line1Trimmed+countSuffix) + " " + dot
			case nv.Node.Archived:
				rowLine = styleRowArchived.Render(line1Trimmed+countSuffix) + " " + dot
			default:
				rowLine = styleRowNormal.Render(line1Trimmed) + styleSubtle.Render(countSuffix) + " " + dot
			}
			itemLines = append(itemLines, rowLine)

			// Delta-style subtitle on root items: `repo(s) · tag · preset`
			if r.Depth == 0 {
				subParts := []string{nv.Node.RepoSummary()}
				if nv.Node.Tag != "" {
					subParts = append(subParts, nv.Node.Tag)
				}
				if nv.Node.Preset != "" {
					subParts = append(subParts, nv.Node.Preset)
				}
				sub := "  " + strings.Join(subParts, " · ")
				itemLines = append(itemLines, styleSubtle.Render(padOrTrim(sub, innerW)))
			}
		}
		if i == m.cursor {
			cursorLineStart = totalLines
			cursorLineEnd = totalLines + len(itemLines)
		}
		totalLines += len(itemLines)
		items[i] = renderedItem{lines: itemLines}
	}

	allLines := make([]string, 0, totalLines)
	for _, it := range items {
		allLines = append(allLines, it.lines...)
	}

	start := 0
	if cursorLineEnd > innerH {
		start = cursorLineEnd - innerH
	}
	if cursorLineStart < start {
		start = cursorLineStart
	}
	end := start + innerH
	if end > len(allLines) {
		end = len(allLines)
	}
	visible := strings.Join(allLines[start:end], "\n")
	return stylePaneFocused.Width(paneW).Height(paneH).Render(visible)
}

func (m Model) renderDetailPane(paneW, paneH int) string {
	innerW := paneW - 4
	if innerW < 24 {
		innerW = 24
	}
	r, ok := m.selectedRow()
	if !ok {
		return stylePane.Width(paneW).Height(paneH).Render(styleMuted.Render("Select a worktree to inspect details."))
	}
	if r.Kind == RowGroup {
		content := styleModalTitle.Render(r.GroupKey) + "\n\n" +
			styleMuted.Render(fmt.Sprintf("%d worktree(s) in this group.\n\nPress → / l to expand, ← / h to collapse, or Space / Enter to toggle.", r.GroupCount))
		return stylePane.Width(paneW).Height(paneH).Render(content)
	}

	nv := r.View
	n := nv.Node
	var b strings.Builder

	b.WriteString(styleModalTitle.Render(padOrTrim(n.Name, innerW)))
	b.WriteString("\n")
	kindLabel := "Root Worktree"
	if n.ParentID != "" {
		kindLabel = "Forked Child → " + m.parentNameFor(n.ParentID)
	}
	b.WriteString(styleMuted.Render(kindLabel))
	b.WriteString("\n\n")

	writeKV := func(k, v string) {
		if strings.TrimSpace(v) == "" {
			return
		}
		b.WriteString(styleLabel.Render(fmt.Sprintf("%-11s", k+":")) + " " + styleRowNormal.Render(padOrTrim(v, innerW-12)) + "\n")
	}

	kb := m.keybindings()
	wts := n.EffectiveWorktrees()
	if len(wts) <= 1 {
		writeKV("Repo", fmt.Sprintf("%s  (%s edit)", n.RepoName, config.PrimaryKey(kb.Edit)))
	} else {
		writeKV("Projects", fmt.Sprintf("%d attached  (%s edit)", len(wts), config.PrimaryKey(kb.Edit)))
		branchByDir := make(map[string]string, len(nv.RepoGit))
		for _, rg := range nv.RepoGit {
			if rg.MountDir != "" && rg.Git.Branch != "" {
				branchByDir[rg.MountDir] = rg.Git.Branch
			}
		}
		for i, wt := range wts {
			tag := ""
			if i == 0 {
				tag = "*"
			}
			info := wt.RepoName + tag
			if br := branchByDir[wt.MountDir]; br != "" {
				info += " [" + br + "]"
			}
			if wt.MountDir != "" {
				info += "  " + wt.MountDir
			}
			b.WriteString("  " + styleMuted.Render("• ") + styleRowNormal.Render(padOrTrim(info, innerW-4)) + "\n")
		}
	}
	tagLabel := n.Tag
	if tagLabel == "" {
		tagLabel = "Untagged"
	}
	writeKV("Tag", tagLabel)
	presetName := n.Preset
	if presetName == "" {
		presetName = m.state.DefaultPreset
	}
	if presetName == "" {
		presetName = "shell"
	}
	writeKV("Preset", fmt.Sprintf("%s  (%s edit · %s settings)", presetName, config.PrimaryKey(kb.Edit), config.PrimaryKey(kb.Settings)))
	cmdDisplay := "(interactive login $SHELL)"
	if pCfg, ok := m.state.Presets[presetName]; ok {
		cmdStr := strings.TrimSpace(pCfg.Command)
		if n.ParentID != "" && n.HandoffFile != "" && strings.TrimSpace(pCfg.ForkCommand) != "" {
			cmdStr = strings.TrimSpace(pCfg.ForkCommand)
		}
		if cmdStr != "" {
			cmdDisplay = cmdStr
		}
	}
	writeKV("Startup", cmdDisplay)
	writeKV("Thread", n.ThreadID)
	if len(wts) <= 1 {
		writeKV("Timeline", n.WorktreeRef)
		writeKV("Mount", n.MountDir)
	}
	writeKV("Tab", n.TabName)
	if r.HasChildren && r.DescendantCount > 0 {
		state := "expanded"
		if r.Collapsed {
			state = "collapsed"
		}
		writeKV("Subthreads", fmt.Sprintf("%d (%s · %s / ←→ toggle)", r.DescendantCount, state, config.PrimaryKey(kb.ToggleGroup)))
	}
	if nv.Mounted && nv.SessionCount > 0 {
		writeKV("Sessions", fmt.Sprintf("%d resumable (%s resume)", nv.SessionCount, config.PrimaryKey(kb.Resume)))
	}
	if n.HandoffFile != "" {
		writeKV("Handoff", n.HandoffFile)
	}

	// Status badges.
	b.WriteString("\n")
	var statusBadges []string
	if n.Archived {
		statusBadges = append(statusBadges, styleWarn.Render("ARCHIVED"))
	} else if nv.Mounted {
		statusBadges = append(statusBadges, styleSuccess.Render("● mounted"))
	} else if nv.MountError != "" {
		statusBadges = append(statusBadges, styleError.Render("! mount error"))
	} else if n.Source == "synced" {
		statusBadges = append(statusBadges, styleMuted.Render("○ synced (Enter to mount)"))
	} else {
		statusBadges = append(statusBadges, styleMuted.Render("○ unmounted"))
	}
	if nv.TabOpen {
		switch m.state.MuxName {
		case mux.BackendHerdr:
			statusBadges = append(statusBadges, styleBadge.Render("● herdr workspace active"))
		case mux.BackendHerdrApp:
			statusBadges = append(statusBadges, styleBadge.Render("● herdr-app space active"))
		default:
			statusBadges = append(statusBadges, styleBadge.Render("● zellij tab active"))
		}
	} else {
		switch m.state.MuxName {
		case mux.BackendHerdr:
			statusBadges = append(statusBadges, styleMuted.Render("○ workspace closed"))
		case mux.BackendHerdrApp:
			statusBadges = append(statusBadges, styleMuted.Render("○ space closed"))
		default:
			statusBadges = append(statusBadges, styleMuted.Render("○ tab closed"))
		}
	}
	if nv.Git.Branch != "" {
		statusBadges = append(statusBadges, styleMuted.Render("git:"+nv.Git.Branch))
	}
	b.WriteString(strings.Join(statusBadges, "   ") + "\n")

	if nv.MountError != "" {
		b.WriteString("\n" + styleError.Render("Mount error: "+padOrTrim(nv.MountError, innerW-13)) + "\n")
	}

	// Git changes list.
	b.WriteString("\n")
	if nv.Git.Dirty {
		b.WriteString(styleLabel.Render(fmt.Sprintf("Local Changes (%d):", nv.Git.ChangedCount)) + "\n")
		usedLines := strings.Count(b.String(), "\n")
		maxFiles := paneH - usedLines - 2
		if maxFiles < 1 {
			maxFiles = 1
		}
		for i, f := range nv.Git.ChangedFiles {
			if i >= maxFiles {
				remaining := nv.Git.ChangedCount - maxFiles
				if remaining > 0 {
					b.WriteString(styleMuted.Render(fmt.Sprintf("  ... and %d more", remaining)) + "\n")
				}
				break
			}
			b.WriteString("  " + styleWarn.Render(padOrTrim(f, innerW-4)) + "\n")
		}
	} else if nv.Mounted {
		b.WriteString(styleMuted.Render("Working tree clean."))
	}

	content := clampLines(strings.TrimRight(b.String(), "\n"), paneH)
	return stylePane.Width(paneW).Height(paneH).Render(content)
}

func (m Model) renderMergeResultModal() string {
	res := m.mergeResult
	var b strings.Builder
	if len(res.Conflicts) == 0 {
		b.WriteString(styleSuccess.Render("✓ Merge Succeeded"))
		b.WriteString("\n\n")
		b.WriteString(fmt.Sprintf("Merged %q into %q with no conflicts.\n\n", res.ChildName, res.ParentName))
		b.WriteString(styleKeyHint.Render("Enter") + styleKeyDesc.Render(" jump to parent tab   "))
		b.WriteString(styleKeyHint.Render("a") + styleKeyDesc.Render(" archive child   "))
		b.WriteString(styleKeyHint.Render("Esc") + styleKeyDesc.Render(" close"))
	} else {
		b.WriteString(styleError.Render(fmt.Sprintf("⚠ Merged with %d Conflict(s)", len(res.Conflicts))))
		b.WriteString("\n\n")
		b.WriteString(fmt.Sprintf("Delta wrote conflict markers into parent %q:\n", res.ParentName))
		for _, c := range res.Conflicts {
			b.WriteString(styleDiffDel.Render("  ! "+c) + "\n")
		}
		b.WriteString("\n")
		if m.copiedClip {
			b.WriteString(styleSuccess.Render("✓ Conflict resolution prompt copied to clipboard (Cmd+V in parent agent).") + "\n\n")
		}
		b.WriteString(styleKeyHint.Render("Enter") + styleKeyDesc.Render(" jump to parent tab now   "))
		b.WriteString(styleKeyHint.Render("Esc") + styleKeyDesc.Render(" close"))
	}
	return styleModal.Render(b.String())
}

func (m Model) renderFooter(w int) string {
	kb := m.keybindings()
	hints := []struct{ k, d string }{
		{config.PrimaryKey(kb.Focus), "focus"},
		{config.PrimaryKey(kb.Resume), "resume"},
		{config.PrimaryKey(kb.Unmount), "unmount"},
		{config.PrimaryKey(kb.New), "new"},
		{config.PrimaryKey(kb.Fork), "fork"},
		{config.PrimaryKey(kb.Edit), "edit"},
		{config.PrimaryKey(kb.Diff), "diff"},
		{config.PrimaryKey(kb.Merge), "merge"},
		{config.PrimaryKey(kb.Archive), "archive"},
		{config.PrimaryKey(kb.Settings), "settings"},
		{config.PrimaryKey(kb.Help), "help"},
		{config.PrimaryKey(kb.Quit), "quit"},
	}
	parts := make([]string, 0, len(hints))
	for _, h := range hints {
		parts = append(parts, styleKeyHint.Render(h.k)+" "+styleKeyDesc.Render(h.d))
	}
	line := " " + strings.Join(parts, styleSubtle.Render(" · "))
	if lipgloss.Width(line) > w {
		return padOrTrim(line, w)
	}
	return line
}

func (m Model) nodeStatusDot(nv daemon.NodeView) string {
	if nv.Node.Archived {
		return styleDotIdle.Render("○")
	}
	if nv.MountError != "" {
		return styleDotError.Render("!")
	}
	if nv.Git.Dirty {
		return styleDotDirty.Render("●")
	}
	if nv.TabOpen || nv.Mounted {
		return styleDotActive.Render("●")
	}
	return styleDotIdle.Render("○")
}

func (m Model) parentNameFor(parentID string) string {
	for _, nv := range m.state.Nodes {
		if nv.Node.ID == parentID {
			return nv.Node.Name
		}
	}
	return parentID
}

func clampLines(s string, maxLines int) string {
	if maxLines <= 0 {
		return ""
	}
	lines := strings.Split(s, "\n")
	if len(lines) <= maxLines {
		return s
	}
	return strings.Join(lines[:maxLines], "\n")
}

func padOrTrim(s string, width int) string {
	if width <= 0 {
		return ""
	}
	w := runewidth.StringWidth(s)
	if w > width {
		if width <= 1 {
			return runewidth.Truncate(s, width, "")
		}
		truncated := runewidth.Truncate(s, width, "…")
		tw := runewidth.StringWidth(truncated)
		if tw < width {
			return truncated + strings.Repeat(" ", width-tw)
		}
		return truncated
	}
	if w < width {
		return s + strings.Repeat(" ", width-w)
	}
	return s
}
