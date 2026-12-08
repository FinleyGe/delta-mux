package tui

import (
	"fmt"
	"os/exec"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/FinleyGe/delta-mux/internal/config"
	"github.com/FinleyGe/delta-mux/internal/daemon"
)

type activeModal int

const (
	modalNone activeModal = iota
	modalNew
	modalFork
	modalTag
	modalUnmountConfirm
	modalArchiveConfirm
	modalMergeConfirm
	modalMergeResult
	modalDiff
	modalSettings
	modalHelp
)

type newModalState struct {
	repos      []daemon.RepoSuggestion
	repoIdx    int
	presets    []string
	presetIdx  int
	focus      int // 0=repo, 1=name, 2=tag, 3=preset, 4=revision
	repoInput  textinput.Model
	nameInput  textinput.Model
	tagInput   textinput.Model
	revInput   textinput.Model
}

func initNewModal(repos []daemon.RepoSuggestion, presets []string, defaultPreset string) newModalState {
	ri := textinput.New()
	ri.Placeholder = "/path/to/git/repo"
	ri.CharLimit = 256
	ri.Width = 48
	styleTextInput(&ri)

	ni := textinput.New()
	ni.Placeholder = "e.g. feat-oauth-pkce"
	ni.CharLimit = 96
	ni.Width = 48
	styleTextInput(&ni)

	ti := textinput.New()
	ti.Placeholder = "e.g. Feat, Perf, Fix (optional)"
	ti.CharLimit = 48
	ti.Width = 48
	styleTextInput(&ti)

	rvi := textinput.New()
	rvi.Placeholder = "HEAD (optional git revision)"
	rvi.CharLimit = 64
	rvi.Width = 48
	styleTextInput(&rvi)

	if len(presets) == 0 {
		presets = []string{"agy", "claude", "shell"}
	}
	presetIdx := 0
	for i, p := range presets {
		if p == defaultPreset {
			presetIdx = i
			break
		}
	}

	st := newModalState{
		repos:     repos,
		repoIdx:   0,
		presets:   presets,
		presetIdx: presetIdx,
		focus:     1, // focus Name immediately if we already have a repo suggestion
		repoInput: ri,
		nameInput: ni,
		tagInput:  ti,
		revInput:  rvi,
	}
	if len(repos) > 0 {
		st.repoInput.SetValue(repos[0].Path)
		if repos[0].DefaultTag != "" {
			st.tagInput.SetValue(repos[0].DefaultTag)
		}
		if repos[0].DefaultPreset != "" {
			for i, p := range presets {
				if p == repos[0].DefaultPreset {
					st.presetIdx = i
					break
				}
			}
		}
		st.nameInput.Focus()
	} else {
		st.focus = 0
		st.repoInput.Focus()
	}
	return st
}

func (s *newModalState) applyFocus() {
	s.repoInput.Blur()
	s.nameInput.Blur()
	s.tagInput.Blur()
	s.revInput.Blur()
	switch s.focus {
	case 0:
		s.repoInput.Focus()
	case 1:
		s.nameInput.Focus()
	case 2:
		s.tagInput.Focus()
	case 4:
		s.revInput.Focus()
	}
}

func (s *newModalState) cycleRepo(delta int) {
	if len(s.repos) == 0 {
		return
	}
	s.repoIdx = (s.repoIdx + delta + len(s.repos)) % len(s.repos)
	r := s.repos[s.repoIdx]
	s.repoInput.SetValue(r.Path)
	if r.DefaultTag != "" && strings.TrimSpace(s.tagInput.Value()) == "" {
		s.tagInput.SetValue(r.DefaultTag)
	}
	if r.DefaultPreset != "" {
		for i, p := range s.presets {
			if p == r.DefaultPreset {
				s.presetIdx = i
				break
			}
		}
	}
}

func (s *newModalState) cyclePreset(delta int) {
	if len(s.presets) == 0 {
		return
	}
	s.presetIdx = (s.presetIdx + delta + len(s.presets)) % len(s.presets)
}

func (s *newModalState) update(msg tea.KeyMsg) (submit bool, cancel bool, cmd tea.Cmd) {
	switch msg.String() {
	case "esc":
		return false, true, nil
	case "tab", "down":
		s.focus = (s.focus + 1) % 5
		s.applyFocus()
		return false, false, nil
	case "shift+tab", "up":
		s.focus = (s.focus + 4) % 5
		s.applyFocus()
		return false, false, nil
	case "left":
		if s.focus == 3 {
			s.cyclePreset(-1)
			return false, false, nil
		}
		if s.focus == 0 && len(s.repos) > 1 {
			s.cycleRepo(-1)
			return false, false, nil
		}
	case "right":
		if s.focus == 3 {
			s.cyclePreset(1)
			return false, false, nil
		}
		if s.focus == 0 && len(s.repos) > 1 {
			s.cycleRepo(1)
			return false, false, nil
		}
	case "enter":
		if strings.TrimSpace(s.repoInput.Value()) != "" && strings.TrimSpace(s.nameInput.Value()) != "" {
			return true, false, nil
		}
		s.focus = (s.focus + 1) % 5
		s.applyFocus()
		return false, false, nil
	}

	switch s.focus {
	case 0:
		s.repoInput, cmd = s.repoInput.Update(msg)
	case 1:
		s.nameInput, cmd = s.nameInput.Update(msg)
	case 2:
		s.tagInput, cmd = s.tagInput.Update(msg)
	case 4:
		s.revInput, cmd = s.revInput.Update(msg)
	}
	return false, false, cmd
}

func (s newModalState) view() string {
	var b strings.Builder
	b.WriteString(styleModalTitle.Render("New Root Worktree"))
	b.WriteString("\n\n")

	repoHint := ""
	if len(s.repos) > 1 {
		repoHint = styleMuted.Render(fmt.Sprintf("  (←/→ cycle %d repos)", len(s.repos)))
	}
	b.WriteString(fieldLabel("Repository", s.focus == 0) + repoHint + "\n")
	b.WriteString("  " + s.repoInput.View() + "\n\n")

	b.WriteString(fieldLabel("Name", s.focus == 1) + "\n")
	b.WriteString("  " + s.nameInput.View() + "\n\n")

	b.WriteString(fieldLabel("Tag / Group", s.focus == 2) + "\n")
	b.WriteString("  " + s.tagInput.View() + "\n\n")

	b.WriteString(fieldLabel("Startup Preset", s.focus == 3) + styleMuted.Render("  (←/→ to switch)") + "\n")
	b.WriteString("  " + renderPresetPills(s.presets, s.presetIdx, s.focus == 3) + "\n\n")

	b.WriteString(fieldLabel("Base Revision", s.focus == 4) + "\n")
	b.WriteString("  " + s.revInput.View() + "\n\n")

	b.WriteString(styleMuted.Render("Tab/↑↓ switch field  ·  Enter create  ·  Esc cancel"))
	return styleModal.Render(b.String())
}

type forkModalState struct {
	parent      daemon.NodeView
	presets     []string
	presetIdx   int
	focus       int // 0=name, 1=prompt, 2=tag, 3=preset
	nameInput   textinput.Model
	promptInput textinput.Model
	tagInput    textinput.Model
}

func initForkModal(parent daemon.NodeView, presets []string, defaultPreset string) forkModalState {
	ni := textinput.New()
	ni.Placeholder = "e.g. spike-pkce"
	ni.CharLimit = 96
	ni.Width = 52
	styleTextInput(&ni)
	ni.Focus()

	pi := textinput.New()
	pi.Placeholder = "Subtask description written into handoff.md (optional)"
	pi.CharLimit = 400
	pi.Width = 52
	styleTextInput(&pi)

	ti := textinput.New()
	ti.Placeholder = "Tag (inherits parent)"
	ti.CharLimit = 48
	ti.Width = 52
	styleTextInput(&ti)
	ti.SetValue(parent.Node.Tag)

	if len(presets) == 0 {
		presets = []string{"agy", "claude", "shell"}
	}
	wantPreset := parent.Node.Preset
	if wantPreset == "" {
		wantPreset = defaultPreset
	}
	presetIdx := 0
	for i, p := range presets {
		if p == wantPreset {
			presetIdx = i
			break
		}
	}

	return forkModalState{
		parent:      parent,
		presets:     presets,
		presetIdx:   presetIdx,
		focus:       0,
		nameInput:   ni,
		promptInput: pi,
		tagInput:    ti,
	}
}

func (s *forkModalState) applyFocus() {
	s.nameInput.Blur()
	s.promptInput.Blur()
	s.tagInput.Blur()
	switch s.focus {
	case 0:
		s.nameInput.Focus()
	case 1:
		s.promptInput.Focus()
	case 2:
		s.tagInput.Focus()
	}
}

func (s *forkModalState) update(msg tea.KeyMsg) (submit bool, cancel bool, cmd tea.Cmd) {
	switch msg.String() {
	case "esc":
		return false, true, nil
	case "tab", "down":
		s.focus = (s.focus + 1) % 4
		s.applyFocus()
		return false, false, nil
	case "shift+tab", "up":
		s.focus = (s.focus + 3) % 4
		s.applyFocus()
		return false, false, nil
	case "left":
		if s.focus == 3 && len(s.presets) > 0 {
			s.presetIdx = (s.presetIdx - 1 + len(s.presets)) % len(s.presets)
			return false, false, nil
		}
	case "right":
		if s.focus == 3 && len(s.presets) > 0 {
			s.presetIdx = (s.presetIdx + 1) % len(s.presets)
			return false, false, nil
		}
	case "enter":
		if strings.TrimSpace(s.nameInput.Value()) != "" {
			return true, false, nil
		}
		return false, false, nil
	}

	switch s.focus {
	case 0:
		s.nameInput, cmd = s.nameInput.Update(msg)
	case 1:
		s.promptInput, cmd = s.promptInput.Update(msg)
	case 2:
		s.tagInput, cmd = s.tagInput.Update(msg)
	}
	return false, false, cmd
}

func (s forkModalState) view() string {
	var b strings.Builder
	b.WriteString(styleModalTitle.Render("Fork Isolated Worktree"))
	b.WriteString("\n")
	b.WriteString(styleMuted.Render(fmt.Sprintf("Parent: %s (%s)", s.parent.Node.Name, s.parent.Node.RepoName)))
	b.WriteString("\n\n")

	b.WriteString(fieldLabel("Fork Name", s.focus == 0) + "\n")
	b.WriteString("  " + s.nameInput.View() + "\n\n")

	b.WriteString(fieldLabel("Subtask Handoff Prompt", s.focus == 1) + "\n")
	b.WriteString("  " + s.promptInput.View() + "\n\n")

	b.WriteString(fieldLabel("Tag / Group", s.focus == 2) + "\n")
	b.WriteString("  " + s.tagInput.View() + "\n\n")

	b.WriteString(fieldLabel("Startup Preset", s.focus == 3) + styleMuted.Render("  (←/→ to switch)") + "\n")
	b.WriteString("  " + renderPresetPills(s.presets, s.presetIdx, s.focus == 3) + "\n\n")

	b.WriteString(styleMuted.Render("Creates private isolated timeline + handoff.md  ·  Enter fork  ·  Esc cancel"))
	return styleModal.Render(b.String())
}

func fieldLabel(name string, focused bool) string {
	if focused {
		return styleKeyHint.Render("▸ " + name)
	}
	return styleLabel.Render("  " + name)
}

func renderPresetPills(presets []string, active int, focused bool) string {
	parts := make([]string, 0, len(presets))
	for i, p := range presets {
		if i == active {
			if focused {
				parts = append(parts, styleRowSelected.Render(" ["+p+"] "))
			} else {
				parts = append(parts, styleBadge.Render("["+p+"]"))
			}
		} else {
			parts = append(parts, styleMuted.Render(" "+p+" "))
		}
	}
	return strings.Join(parts, " ")
}

func copyToClipboard(text string) bool {
	cmd := exec.Command("pbcopy")
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run() == nil
}

type settingsModalState struct {
	configPath   string
	presets      []string
	defaultIdx   int
	editIdx      int
	draftPresets map[string]config.PresetConfig
	themes       []string
	themeIdx     int
	focus        int // 0=defaultPreset, 1=editPreset, 2=command, 3=forkCommand, 4=theme
	cmdInput     textinput.Model
	forkCmdInput textinput.Model
}

func initSettingsModal(snap daemon.StateSnapshot) settingsModalState {
	presets := append([]string(nil), snap.PresetOrder...)
	if len(presets) == 0 {
		presets = []string{"agy", "claude", "shell"}
	}
	drafts := make(map[string]config.PresetConfig, len(presets))
	defaults := config.DefaultConfig().Presets
	for _, name := range presets {
		if p, ok := snap.Presets[name]; ok {
			drafts[name] = p
		} else if p, ok := defaults[name]; ok {
			drafts[name] = p
		} else {
			drafts[name] = config.PresetConfig{}
		}
	}

	defaultIdx := 0
	for i, name := range presets {
		if name == snap.DefaultPreset {
			defaultIdx = i
			break
		}
	}

	themes := []string{"auto", "light", "dark"}
	themeIdx := 0
	switch strings.ToLower(strings.TrimSpace(snap.Theme)) {
	case "light":
		themeIdx = 1
	case "dark":
		themeIdx = 2
	default:
		themeIdx = 0
	}

	ci := textinput.New()
	ci.Placeholder = "Empty = login $SHELL (e.g. agy, claude, zsh -l)"
	ci.CharLimit = 512
	ci.Width = 56
	styleTextInput(&ci)

	fci := textinput.New()
	fci.Placeholder = "Optional fork command using $WT_HANDOFF_FILE"
	fci.CharLimit = 512
	fci.Width = 56
	styleTextInput(&fci)

	cfgPath := snap.ConfigPath
	if cfgPath == "" {
		cfgPath = config.ConfigPath()
	}

	st := settingsModalState{
		configPath:   cfgPath,
		presets:      presets,
		defaultIdx:   defaultIdx,
		editIdx:      defaultIdx,
		draftPresets: drafts,
		themes:       themes,
		themeIdx:     themeIdx,
		focus:        0,
		cmdInput:     ci,
		forkCmdInput: fci,
	}
	st.loadCurrentPreset()
	return st
}

func (s *settingsModalState) commitCurrentPreset() {
	if len(s.presets) == 0 {
		return
	}
	name := s.presets[s.editIdx]
	p := s.draftPresets[name]
	p.Command = strings.TrimSpace(s.cmdInput.Value())
	p.ForkCommand = strings.TrimSpace(s.forkCmdInput.Value())
	s.draftPresets[name] = p
}

func (s *settingsModalState) loadCurrentPreset() {
	if len(s.presets) == 0 {
		return
	}
	p := s.draftPresets[s.presets[s.editIdx]]
	s.cmdInput.SetValue(p.Command)
	s.cmdInput.CursorEnd()
	s.forkCmdInput.SetValue(p.ForkCommand)
	s.forkCmdInput.CursorEnd()
}

func (s *settingsModalState) applyFocus() {
	s.cmdInput.Blur()
	s.forkCmdInput.Blur()
	switch s.focus {
	case 2:
		s.cmdInput.Focus()
	case 3:
		s.forkCmdInput.Focus()
	}
}

func (s *settingsModalState) update(msg tea.KeyMsg) (submit bool, cancel bool, cmd tea.Cmd) {
	switch msg.String() {
	case "esc":
		return false, true, nil
	case "ctrl+s", "enter":
		s.commitCurrentPreset()
		return true, false, nil
	case "tab", "down":
		s.focus = (s.focus + 1) % 5
		s.applyFocus()
		return false, false, nil
	case "shift+tab", "up":
		s.focus = (s.focus + 4) % 5
		s.applyFocus()
		return false, false, nil
	case "left":
		switch s.focus {
		case 0:
			if len(s.presets) > 0 {
				s.commitCurrentPreset()
				s.defaultIdx = (s.defaultIdx - 1 + len(s.presets)) % len(s.presets)
				s.editIdx = s.defaultIdx
				s.loadCurrentPreset()
			}
			return false, false, nil
		case 1:
			if len(s.presets) > 0 {
				s.commitCurrentPreset()
				s.editIdx = (s.editIdx - 1 + len(s.presets)) % len(s.presets)
				s.loadCurrentPreset()
			}
			return false, false, nil
		case 4:
			s.themeIdx = (s.themeIdx - 1 + len(s.themes)) % len(s.themes)
			return false, false, nil
		}
	case "right":
		switch s.focus {
		case 0:
			if len(s.presets) > 0 {
				s.commitCurrentPreset()
				s.defaultIdx = (s.defaultIdx + 1) % len(s.presets)
				s.editIdx = s.defaultIdx
				s.loadCurrentPreset()
			}
			return false, false, nil
		case 1:
			if len(s.presets) > 0 {
				s.commitCurrentPreset()
				s.editIdx = (s.editIdx + 1) % len(s.presets)
				s.loadCurrentPreset()
			}
			return false, false, nil
		case 4:
			s.themeIdx = (s.themeIdx + 1) % len(s.themes)
			return false, false, nil
		}
	}

	switch s.focus {
	case 2:
		s.cmdInput, cmd = s.cmdInput.Update(msg)
	case 3:
		s.forkCmdInput, cmd = s.forkCmdInput.Update(msg)
	}
	return false, false, cmd
}

func (s *settingsModalState) request() daemon.UpdateConfigRequest {
	s.commitCurrentPreset()
	presetsCopy := make(map[string]config.PresetConfig, len(s.draftPresets))
	for k, v := range s.draftPresets {
		presetsCopy[k] = v
	}
	dp := ""
	if len(s.presets) > 0 {
		dp = s.presets[s.defaultIdx]
	}
	return daemon.UpdateConfigRequest{
		DefaultPreset: dp,
		Theme:         s.themes[s.themeIdx],
		Presets:       presetsCopy,
	}
}

func (s settingsModalState) view() string {
	var b strings.Builder
	b.WriteString(styleModalTitle.Render("Settings — Startup Shell & Theme"))
	b.WriteString("\n")
	b.WriteString(styleMuted.Render("Config: " + s.configPath))
	b.WriteString("\n\n")

	b.WriteString(fieldLabel("Default Preset", s.focus == 0) + styleMuted.Render("  (←/→ switch, used for new/synced worktrees)") + "\n")
	b.WriteString("  " + renderPresetPills(s.presets, s.defaultIdx, s.focus == 0) + "\n\n")

	editName := ""
	editDesc := ""
	if len(s.presets) > 0 {
		editName = s.presets[s.editIdx]
		editDesc = s.draftPresets[editName].Description
	}
	descHint := "  (←/→ choose preset to edit)"
	if editDesc != "" {
		descHint = fmt.Sprintf("  (←/→ switch · %s)", editDesc)
	}
	b.WriteString(fieldLabel("Edit Preset Commands", s.focus == 1) + styleMuted.Render(descHint) + "\n")
	b.WriteString("  " + renderPresetPills(s.presets, s.editIdx, s.focus == 1) + "\n\n")

	b.WriteString(fieldLabel(fmt.Sprintf("Startup Command [%s]", editName), s.focus == 2) + "\n")
	b.WriteString("  " + s.cmdInput.View() + "\n\n")

	b.WriteString(fieldLabel(fmt.Sprintf("Fork Startup Command [%s]", editName), s.focus == 3) + "\n")
	b.WriteString("  " + s.forkCmdInput.View() + "\n\n")

	b.WriteString(fieldLabel("Theme", s.focus == 4) + styleMuted.Render("  (←/→ to switch)") + "\n")
	b.WriteString("  " + renderPresetPills(s.themes, s.themeIdx, s.focus == 4) + "\n\n")

	b.WriteString(styleSubtle.Render("Vars: $WT_DIR  $WT_HANDOFF_FILE  $WT_THREAD_ID  $WT_REPO  $WT_NAME") + "\n")
	b.WriteString(styleMuted.Render("Tab/↑↓ move  ·  ←/→ switch  ·  Enter/Ctrl+S save  ·  Esc cancel"))
	return styleModal.Render(b.String())
}

func renderHelpModal(snap daemon.StateSnapshot, maxW, maxH int) string {
	kb := snap.Keybindings.WithDefaults()
	zkb := snap.ZellijKeybindings.WithDefaults()
	cfgPath := snap.ConfigPath
	if cfgPath == "" {
		cfgPath = config.ConfigPath()
	}

	type bindItem struct {
		keys string
		desc string
	}
	renderSection := func(title string, items []bindItem, keyW int) string {
		var sb strings.Builder
		sb.WriteString(styleBadge.Render(title) + "\n")
		for _, it := range items {
			sb.WriteString("  " + styleKeyHint.Render(padOrTrim(it.keys, keyW)) + " " + styleRowNormal.Render(it.desc) + "\n")
		}
		return strings.TrimRight(sb.String(), "\n")
	}

	worktreeItems := []bindItem{
		{config.FormatKeys(kb.Focus), "Focus / open worktree tab"},
		{config.FormatKeys(kb.Unmount), "Unmount & close tab (keep thread)"},
		{config.FormatKeys(kb.New), "New root worktree"},
		{config.FormatKeys(kb.Fork), "Fork isolated child + handoff"},
		{config.FormatKeys(kb.Diff), "Preview merge / local diff"},
		{config.FormatKeys(kb.Merge), "Merge forked child into parent"},
		{config.FormatKeys(kb.Archive), "Archive & unmount (no delete)"},
		{config.FormatKeys(kb.Unarchive), "Unarchive (or unmount active)"},
		{config.FormatKeys(kb.OpenDelta), "Open thread in Delta Desktop"},
		{config.FormatKeys(kb.Tag), "Edit tag / group"},
		{config.FormatKeys(kb.Preset), "Switch worktree startup preset"},
	}

	navItems := []bindItem{
		{config.FormatKeys(kb.Up) + ", " + config.FormatKeys(kb.Down), "Move selection up / down"},
		{config.FormatKeys(kb.ToggleGroup), "Collapse / expand group"},
		{config.FormatKeys(kb.Group), "Toggle grouping (Tag ↔ Repo)"},
		{config.FormatKeys(kb.Filter), "Filter worktrees"},
		{config.FormatKeys(kb.ShowArchived), "Show / hide archived"},
		{config.FormatKeys(kb.Refresh), "Sync from Delta & refresh"},
		{config.FormatKeys(kb.Settings), "Open Settings (shell & theme)"},
		{config.FormatKeys(kb.Help), "Show / hide this shortcut help"},
		{config.FormatKeys(kb.Quit), "Close TUI"},
	}

	zellijItems := []bindItem{
		{config.FormatKeys(zkb.ToggleTUI), "Toggle floating TUI"},
		{config.FormatKeys(zkb.PrevTab) + " / " + config.FormatKeys(zkb.NextTab), "Previous / next tab"},
		{config.FormatKeys(zkb.UnlockMode), "Unlock Zellij normal mode"},
	}

	leftCol := renderSection("Worktree Actions", worktreeItems, 13)
	rightCol := renderSection("Navigation & View", navItems, 16) + "\n\n" +
		renderSection("Zellij Global", zellijItems, 16)

	var body string
	if maxW >= 96 {
		body = lipgloss.JoinHorizontal(lipgloss.Top, leftCol, "   ", rightCol)
	} else {
		body = leftCol + "\n\n" + rightCol
	}

	var out strings.Builder
	out.WriteString(styleModalTitle.Render("Keyboard Shortcuts") + "\n")
	out.WriteString(styleMuted.Render("Customize in "+cfgPath+" ([keybindings] & [zellij_keybindings])") + "\n\n")
	out.WriteString(body + "\n\n")
	out.WriteString(styleSubtle.Render("CLI: delta-mux config edit  ·  delta-mux config sync-zellij") + "\n")
	out.WriteString(
		styleKeyHint.Render(config.PrimaryKey(kb.Help)+" / Esc") + styleKeyDesc.Render(" close   ") +
			styleKeyHint.Render(config.PrimaryKey(kb.Settings)) + styleKeyDesc.Render(" open settings"),
	)

	content := out.String()
	if maxH > 6 {
		content = clampLines(content, maxH-4)
	}
	return styleModal.Render(content)
}
