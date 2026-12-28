package tui

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/FinleyGe/delta-mux/internal/config"
	"github.com/FinleyGe/delta-mux/internal/daemon"
	"github.com/FinleyGe/delta-mux/internal/store"
)

type activeModal int

const (
	modalNone activeModal = iota
	modalNew
	modalFork
	modalEdit
	modalProjects
	modalResume
	modalUnmountConfirm
	modalArchiveConfirm
	modalMergeConfirm
	modalMergeResult
	modalDiff
	modalSettings
	modalHelp
)

type newModalState struct {
	repos         []daemon.RepoSuggestion
	extraSelected map[string]bool
	extraCursor   int
	presets       []string
	presetIdx     int
	focus         int // 0=repo, 1=extraRepos, 2=name, 3=tag, 4=preset, 5=revision
	repoBox       repoCombobox
	nameInput     textinput.Model
	tagInput      textinput.Model
	revInput      textinput.Model
}

func initNewModal(repos []daemon.RepoSuggestion, presets []string, defaultPreset string) newModalState {
	rb := newRepoCombobox(repos, "/path/to/git/repo or filter...", 48, true)

	ni := textinput.New()
	ni.Placeholder = "New Thread (optional)"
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
		presets = []string{"agy", "claude", "codex", "omp", "shell"}
	}
	presetIdx := 0
	for i, p := range presets {
		if p == defaultPreset {
			presetIdx = i
			break
		}
	}

	st := newModalState{
		repos:         repos,
		extraSelected: make(map[string]bool),
		extraCursor:   0,
		presets:       presets,
		presetIdx:     presetIdx,
		focus:         2, // focus Name immediately if we already have a single repo suggestion
		repoBox:       rb,
		nameInput:     ni,
		tagInput:      ti,
		revInput:      rvi,
	}
	if len(repos) > 0 {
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
		if len(repos) > 1 {
			st.focus = 0
			st.repoBox.Focus()
		} else {
			st.focus = 2
			st.nameInput.Focus()
		}
	} else {
		st.focus = 0
		st.repoBox.Focus()
	}
	return st
}

func (s *newModalState) primaryPathClean() string {
	return s.repoBox.CleanPath()
}

func (s *newModalState) extraCandidates() []daemon.RepoSuggestion {
	primary := s.primaryPathClean()
	out := make([]daemon.RepoSuggestion, 0, len(s.repos))
	for _, r := range s.repos {
		if primary != "" && filepath.Clean(config.ExpandHome(r.Path)) == primary {
			continue
		}
		out = append(out, r)
	}
	return out
}

func (s *newModalState) selectedExtraRepos() []string {
	cands := s.extraCandidates()
	out := make([]string, 0, len(s.extraSelected))
	for _, r := range cands {
		if s.extraSelected[filepath.Clean(config.ExpandHome(r.Path))] {
			out = append(out, r.Path)
		}
	}
	return out
}

func (s *newModalState) applyFocus() {
	s.repoBox.Blur()
	s.nameInput.Blur()
	s.tagInput.Blur()
	s.revInput.Blur()
	switch s.focus {
	case 0:
		s.repoBox.Focus()
	case 2:
		s.nameInput.Focus()
	case 3:
		s.tagInput.Focus()
	case 5:
		s.revInput.Focus()
	}
}

func (s *newModalState) stepFocus(delta int) {
	hasExtras := len(s.extraCandidates()) > 0
	for i := 0; i < 6; i++ {
		s.focus = (s.focus + delta + 6) % 6
		if s.focus == 1 && !hasExtras {
			continue
		}
		break
	}
	if s.focus == 1 {
		cands := s.extraCandidates()
		if s.extraCursor >= len(cands) {
			s.extraCursor = 0
		}
	}
	s.applyFocus()
}

func (s *newModalState) applyRepoSelection(r *daemon.RepoSuggestion) {
	if primary := s.primaryPathClean(); primary != "" {
		delete(s.extraSelected, primary)
		if cands := s.extraCandidates(); s.extraCursor >= len(cands) && len(cands) > 0 {
			s.extraCursor = len(cands) - 1
		}
	}
	if r == nil {
		return
	}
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
	if s.focus == 0 {
		act, picked, c := s.repoBox.update(msg)
		s.applyRepoSelection(picked)
		switch act {
		case comboboxCancel:
			return false, true, nil
		case comboboxMovePrev:
			s.stepFocus(-1)
			return false, false, nil
		case comboboxMoveNext:
			s.stepFocus(1)
			return false, false, nil
		case comboboxSubmit:
			if strings.TrimSpace(s.repoBox.Value()) != "" {
				return true, false, nil
			}
			return false, false, nil
		}
		return false, false, c
	}

	switch msg.String() {
	case "esc":
		return false, true, nil
	case "tab", "down":
		s.stepFocus(1)
		return false, false, nil
	case "shift+tab", "up":
		s.stepFocus(-1)
		return false, false, nil
	case "left":
		switch s.focus {
		case 1:
			if cands := s.extraCandidates(); len(cands) > 0 {
				s.extraCursor = (s.extraCursor - 1 + len(cands)) % len(cands)
				return false, false, nil
			}
		case 4:
			s.cyclePreset(-1)
			return false, false, nil
		}
	case "right":
		switch s.focus {
		case 1:
			if cands := s.extraCandidates(); len(cands) > 0 {
				s.extraCursor = (s.extraCursor + 1) % len(cands)
				return false, false, nil
			}
		case 4:
			s.cyclePreset(1)
			return false, false, nil
		}
	case " ":
		if s.focus == 1 {
			cands := s.extraCandidates()
			if s.extraCursor >= 0 && s.extraCursor < len(cands) {
				key := filepath.Clean(config.ExpandHome(cands[s.extraCursor].Path))
				if s.extraSelected[key] {
					delete(s.extraSelected, key)
				} else {
					s.extraSelected[key] = true
				}
			}
			return false, false, nil
		}
	case "enter":
		if strings.TrimSpace(s.repoBox.Value()) != "" {
			return true, false, nil
		}
		s.focus = 0
		s.applyFocus()
		return false, false, nil
	}

	switch s.focus {
	case 2:
		s.nameInput, cmd = s.nameInput.Update(msg)
	case 3:
		s.tagInput, cmd = s.tagInput.Update(msg)
	case 5:
		s.revInput, cmd = s.revInput.Update(msg)
	}
	return false, false, cmd
}

func (s newModalState) view() string {
	var b strings.Builder
	b.WriteString(styleModalTitle.Render("New Root Worktree"))
	b.WriteString("\n\n")

	repoHint := styleMuted.Render("  (type to filter · Tab complete · ↑/↓ pick)")
	if s.focus != 0 {
		repoHint = ""
	}
	b.WriteString(fieldLabel("Primary Repository", s.focus == 0) + repoHint + "\n")
	b.WriteString(s.repoBox.view(s.focus == 0) + "\n\n")

	if cands := s.extraCandidates(); len(cands) > 0 {
		selCount := len(s.selectedExtraRepos())
		extraHint := "  (←/→ move · Space toggle)"
		if selCount > 0 {
			extraHint = fmt.Sprintf("  (%d selected · Space toggle)", selCount)
		}
		b.WriteString(fieldLabel("Extra Projects", s.focus == 1) + styleMuted.Render(extraHint) + "\n")
		b.WriteString("  " + renderExtraRepoPills(cands, s.extraSelected, s.extraCursor, s.focus == 1) + "\n\n")
	}

	b.WriteString(fieldLabel("Name", s.focus == 2) + "\n")
	b.WriteString("  " + s.nameInput.View() + "\n\n")

	b.WriteString(fieldLabel("Tag / Group", s.focus == 3) + "\n")
	b.WriteString("  " + s.tagInput.View() + "\n\n")

	b.WriteString(fieldLabel("Startup Preset", s.focus == 4) + styleMuted.Render("  (←/→ to switch)") + "\n")
	b.WriteString("  " + renderPresetPills(s.presets, s.presetIdx, s.focus == 4) + "\n\n")

	b.WriteString(fieldLabel("Base Revision", s.focus == 5) + "\n")
	b.WriteString("  " + s.revInput.View() + "\n\n")

	b.WriteString(styleMuted.Render("Tab complete/next  ·  ↑/↓ pick/field  ·  Enter confirm/create  ·  Esc cancel"))
	return styleModal.Render(b.String())
}

func renderExtraRepoPills(cands []daemon.RepoSuggestion, selected map[string]bool, cursor int, focused bool) string {
	const maxWidth = 54
	var lines []string
	var curLine []string
	curW := 0
	for i, r := range cands {
		key := filepath.Clean(config.ExpandHome(r.Path))
		checked := selected[key]
		mark := "[ ]"
		if checked {
			mark = "[✓]"
		}
		label := mark + " " + r.Name
		var pill string
		if focused && i == cursor {
			pill = styleRowSelected.Render(" " + label + " ")
		} else if checked {
			pill = styleBadge.Render(label)
		} else {
			pill = styleMuted.Render(label)
		}
		pw := lipgloss.Width(pill) + 1
		if curW > 0 && curW+pw > maxWidth {
			lines = append(lines, strings.Join(curLine, " "))
			curLine = nil
			curW = 0
		}
		curLine = append(curLine, pill)
		curW += pw
	}
	if len(curLine) > 0 {
		lines = append(lines, strings.Join(curLine, " "))
	}
	return strings.Join(lines, "\n  ")
}

type projectsActionKind int

const (
	projectsActionNone projectsActionKind = iota
	projectsActionClose
	projectsActionAttach
	projectsActionDetach
	projectsActionOpenPane
)

type projectsAction struct {
	kind        projectsActionKind
	repoPath    string
	worktreeRef string
	repoName    string
}

type projectsModalState struct {
	node         daemon.NodeView
	attached     []store.AttachedWorktree
	focus        int // 0=attached list, 1=attach input
	attachedIdx  int
	repoBox      repoCombobox
	inlineNotice string
}

func initProjectsModal(nv daemon.NodeView, allRepos []daemon.RepoSuggestion) projectsModalState {
	attached := nv.Node.EffectiveWorktrees()
	attachedPaths := make(map[string]bool, len(attached))
	attachedNames := make(map[string]bool, len(attached))
	for _, wt := range attached {
		if wt.RepoPath != "" {
			attachedPaths[filepath.Clean(config.ExpandHome(wt.RepoPath))] = true
		}
		if wt.RepoName != "" {
			attachedNames[strings.ToLower(wt.RepoName)] = true
		}
	}

	cands := make([]daemon.RepoSuggestion, 0, len(allRepos))
	for _, r := range allRepos {
		cleaned := filepath.Clean(config.ExpandHome(r.Path))
		if attachedPaths[cleaned] || attachedNames[strings.ToLower(r.Name)] {
			continue
		}
		cands = append(cands, r)
	}

	rb := newRepoCombobox(cands, "/path/to/git/repo to attach", 50, true)

	focus := 1
	if len(attached) > 1 {
		focus = 0
	}
	st := projectsModalState{
		node:     nv,
		attached: attached,
		focus:    focus,
		repoBox:  rb,
	}
	st.applyFocus()
	return st
}

func (s *projectsModalState) applyFocus() {
	if s.focus == 1 {
		s.repoBox.Focus()
	} else {
		s.repoBox.Blur()
	}
}

func (s *projectsModalState) update(msg tea.KeyMsg) (projectsAction, tea.Cmd) {
	if s.focus == 1 {
		act, _, cmd := s.repoBox.update(msg)
		switch act {
		case comboboxCancel:
			return projectsAction{kind: projectsActionClose}, nil
		case comboboxMovePrev, comboboxMoveNext:
			s.focus = 0
			s.inlineNotice = ""
			s.applyFocus()
			return projectsAction{kind: projectsActionNone}, nil
		case comboboxSubmit:
			rp := strings.TrimSpace(s.repoBox.Value())
			if rp == "" {
				s.inlineNotice = "Enter a local git repository path to attach."
				return projectsAction{kind: projectsActionNone}, nil
			}
			return projectsAction{
				kind:     projectsActionAttach,
				repoPath: rp,
			}, nil
		}
		return projectsAction{kind: projectsActionNone}, cmd
	}

	key := msg.String()
	switch key {
	case "esc", "q":
		return projectsAction{kind: projectsActionClose}, nil
	case "tab", "shift+tab":
		s.focus = 1
		s.inlineNotice = ""
		s.applyFocus()
		return projectsAction{kind: projectsActionNone}, nil
	case "up", "k":
		if s.attachedIdx > 0 {
			s.attachedIdx--
		}
		return projectsAction{kind: projectsActionNone}, nil
	case "down", "j":
		if s.attachedIdx < len(s.attached)-1 {
			s.attachedIdx++
		}
		return projectsAction{kind: projectsActionNone}, nil
	case "enter":
		if s.attachedIdx >= 0 && s.attachedIdx < len(s.attached) {
			target := s.attached[s.attachedIdx]
			return projectsAction{
				kind:        projectsActionOpenPane,
				worktreeRef: target.WorktreeRef,
				repoName:    target.RepoName,
			}, nil
		}
		return projectsAction{kind: projectsActionNone}, nil
	case "d", "x", "backspace", "delete":
		if len(s.attached) <= 1 {
			s.inlineNotice = "Cannot detach the only repository on this worktree."
			return projectsAction{kind: projectsActionNone}, nil
		}
		if s.attachedIdx >= 0 && s.attachedIdx < len(s.attached) {
			target := s.attached[s.attachedIdx]
			return projectsAction{
				kind:        projectsActionDetach,
				worktreeRef: target.WorktreeRef,
				repoName:    target.RepoName,
			}, nil
		}
	}
	return projectsAction{kind: projectsActionNone}, nil
}

func (s projectsModalState) view() string {
	var b strings.Builder
	b.WriteString(styleModalTitle.Render("Manage Projects"))
	b.WriteString("\n")
	b.WriteString(styleMuted.Render(fmt.Sprintf("Worktree: %s (%d attached)", s.node.Node.Name, len(s.attached))))
	b.WriteString("\n\n")

	b.WriteString(fieldLabel("Attached Projects", s.focus == 0) + styleMuted.Render("  (↑/↓ select · Enter open pane · d detach)") + "\n")
	for i, wt := range s.attached {
		role := ""
		if i == 0 {
			role = " [primary]"
		}
		loc := wt.MountDir
		if loc == "" {
			loc = wt.RepoPath
		}
		if loc == "" {
			loc = wt.WorktreeRef
		}
		line := fmt.Sprintf("  %s%s", wt.RepoName, role)
		if loc != "" {
			line += "  " + padOrTrim(loc, 36)
		}
		if s.focus == 0 && i == s.attachedIdx {
			b.WriteString("  " + styleRowSelected.Render(padOrTrim(line, 56)) + "\n")
		} else {
			b.WriteString("  " + styleRowNormal.Render(padOrTrim(line, 56)) + "\n")
		}
	}
	b.WriteString("\n")

	candHint := styleMuted.Render("  (type to filter · Tab complete · ↑/↓ pick)")
	if s.focus != 1 {
		candHint = ""
	}
	b.WriteString(fieldLabel("Attach Repository", s.focus == 1) + candHint + "\n")
	b.WriteString(s.repoBox.view(s.focus == 1) + "\n")

	if s.inlineNotice != "" {
		b.WriteString("\n" + styleWarn.Render("  "+s.inlineNotice) + "\n")
	}
	b.WriteString("\n")
	b.WriteString(styleMuted.Render("Tab complete/switch  ·  ↑/↓ pick/section  ·  Enter open/attach  ·  d detach  ·  Esc back"))
	return styleModal.Render(b.String())
}

type editActionKind int

const (
	editActionNone editActionKind = iota
	editActionClose
	editActionSave
	editActionOpenProjects
)

type editAction struct {
	kind          editActionKind
	renameChanged bool
	newName       string
	autoName      bool
	tagChanged    bool
	newTag        string
	presetChanged bool
	newPreset     string
}

type editModalState struct {
	node           daemon.NodeView
	origName       string
	origNameSource string
	origTag        string
	origPreset     string
	presets        []string
	presetIdx      int
	focus          int // 0=name, 1=tag, 2=preset, 3=projects (archived: 0=name, 1=tag)
	nameInput      textinput.Model
	tagInput       textinput.Model
}

func initEditModal(nv daemon.NodeView, presets []string, defaultPreset string) editModalState {
	ni := textinput.New()
	ni.Placeholder = "Auto title (leave empty)"
	ni.CharLimit = 120
	ni.Width = 48
	styleTextInput(&ni)
	ni.SetValue(nv.Node.Name)
	ni.CursorEnd()

	ti := textinput.New()
	ti.Placeholder = "e.g. Feat, Perf (empty = Untagged)"
	ti.CharLimit = 48
	ti.Width = 48
	styleTextInput(&ti)
	ti.SetValue(nv.Node.Tag)
	ti.CursorEnd()

	presetList := append([]string(nil), presets...)
	if len(presetList) == 0 {
		presetList = []string{"agy", "claude", "codex", "omp", "shell"}
	}
	wantPreset := strings.TrimSpace(nv.Node.Preset)
	if wantPreset == "" {
		wantPreset = strings.TrimSpace(defaultPreset)
	}
	presetIdx := 0
	for i, p := range presetList {
		if p == wantPreset {
			presetIdx = i
			break
		}
	}
	origPreset := presetList[presetIdx]

	st := editModalState{
		node:           nv,
		origName:       strings.TrimSpace(nv.Node.Name),
		origNameSource: nv.Node.EffectiveNameSource(),
		origTag:        strings.TrimSpace(nv.Node.Tag),
		origPreset:     origPreset,
		presets:        presetList,
		presetIdx:      presetIdx,
		focus:          0,
		nameInput:      ni,
		tagInput:       ti,
	}
	st.applyFocus()
	return st
}

func (s editModalState) maxFocus() int {
	if s.node.Node.Archived {
		return 1
	}
	return 3
}

func (s *editModalState) applyFocus() {
	s.nameInput.Blur()
	s.tagInput.Blur()
	switch s.focus {
	case 0:
		s.nameInput.Focus()
	case 1:
		s.tagInput.Focus()
	}
}

func (s editModalState) buildSaveAction() editAction {
	newName := strings.TrimSpace(s.nameInput.Value())
	renameChanged := false
	autoName := false
	if newName == "" {
		if s.origName != "" || s.origNameSource != store.NameSourceAuto {
			renameChanged = true
			autoName = true
		}
	} else if newName != s.origName {
		renameChanged = true
	}

	newTag := strings.TrimSpace(s.tagInput.Value())
	tagChanged := newTag != s.origTag

	newPreset := ""
	presetChanged := false
	if !s.node.Node.Archived && len(s.presets) > 0 {
		newPreset = s.presets[s.presetIdx]
		presetChanged = newPreset != s.origPreset
	}

	return editAction{
		kind:          editActionSave,
		renameChanged: renameChanged,
		newName:       newName,
		autoName:      autoName,
		tagChanged:    tagChanged,
		newTag:        newTag,
		presetChanged: presetChanged,
		newPreset:     newPreset,
	}
}

func (s *editModalState) update(msg tea.KeyMsg) (editAction, tea.Cmd) {
	var cmd tea.Cmd
	count := s.maxFocus() + 1
	switch msg.String() {
	case "esc":
		return editAction{kind: editActionClose}, nil
	case "tab", "down":
		s.focus = (s.focus + 1) % count
		s.applyFocus()
		return editAction{}, nil
	case "shift+tab", "up":
		s.focus = (s.focus - 1 + count) % count
		s.applyFocus()
		return editAction{}, nil
	case "left":
		if s.focus == 2 && len(s.presets) > 0 {
			s.presetIdx = (s.presetIdx - 1 + len(s.presets)) % len(s.presets)
			return editAction{}, nil
		}
	case "right":
		if s.focus == 2 && len(s.presets) > 0 {
			s.presetIdx = (s.presetIdx + 1) % len(s.presets)
			return editAction{}, nil
		}
	case " ":
		if s.focus == 3 {
			return editAction{kind: editActionOpenProjects}, nil
		}
	case "ctrl+s":
		return s.buildSaveAction(), nil
	case "enter":
		if s.focus == 3 {
			return editAction{kind: editActionOpenProjects}, nil
		}
		return s.buildSaveAction(), nil
	}

	switch s.focus {
	case 0:
		s.nameInput, cmd = s.nameInput.Update(msg)
	case 1:
		s.tagInput, cmd = s.tagInput.Update(msg)
	}
	return editAction{}, cmd
}

func (s editModalState) view() string {
	var b strings.Builder
	b.WriteString(styleModalTitle.Render("Edit Worktree"))
	b.WriteString("\n")
	b.WriteString(styleMuted.Render(fmt.Sprintf("%s  ·  title:%s", s.node.Node.RepoSummary(), s.origNameSource)))
	b.WriteString("\n\n")

	b.WriteString(fieldLabel("Name", s.focus == 0) + styleMuted.Render("  (empty = restore auto title)") + "\n")
	b.WriteString("  " + s.nameInput.View() + "\n\n")

	b.WriteString(fieldLabel("Tag / Group", s.focus == 1) + styleMuted.Render("  (empty = Untagged)") + "\n")
	b.WriteString("  " + s.tagInput.View() + "\n\n")

	if !s.node.Node.Archived {
		b.WriteString(fieldLabel("Startup Preset", s.focus == 2) + styleMuted.Render("  (←/→ to switch)") + "\n")
		b.WriteString("  " + renderPresetPills(s.presets, s.presetIdx, s.focus == 2) + "\n\n")

		attachedCount := len(s.node.Node.EffectiveWorktrees())
		projLabel := fmt.Sprintf("Manage attached projects (%d attached) →", attachedCount)
		b.WriteString(fieldLabel("Projects", s.focus == 3) + styleMuted.Render("  (Enter to attach / detach / open pane)") + "\n")
		if s.focus == 3 {
			b.WriteString("  " + styleRowSelected.Render(" "+projLabel+" ") + "\n\n")
		} else {
			b.WriteString("  " + styleKeyHint.Render(" "+projLabel+" ") + "\n\n")
		}
		b.WriteString(styleMuted.Render("Tab/↑↓ move  ·  ←/→ preset  ·  Enter save / manage projects  ·  Esc cancel"))
	} else {
		b.WriteString(styleMuted.Render("Tab/↑↓ move  ·  Enter save  ·  Esc cancel"))
	}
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
	ni.Placeholder = "Fork (optional)"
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
		presets = []string{"agy", "claude", "codex", "omp", "shell"}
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
		return true, false, nil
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
	b.WriteString(styleMuted.Render(fmt.Sprintf("Parent: %s (%s)", s.parent.Node.Name, s.parent.Node.RepoSummary())))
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

type resumeActionKind int

const (
	resumeActionNone resumeActionKind = iota
	resumeActionClose
	resumeActionResume
	resumeActionNew
	resumeActionHide
	resumeActionClearAll
)

type resumeAction struct {
	kind      resumeActionKind
	sessionID string
	agent     string
	mountDir  string
}

type resumeModalState struct {
	node              daemon.NodeView
	sessions          []store.AgentSession
	cursor            int
	openPaneIfTabOpen bool
	presetName        string
	confirmClear      bool
}

func initResumeModal(nv daemon.NodeView, sessions []store.AgentSession, presetName string, openPaneIfTabOpen bool) resumeModalState {
	if strings.TrimSpace(presetName) == "" {
		presetName = nv.Node.Preset
	}
	return resumeModalState{
		node:              nv,
		sessions:          sessions,
		cursor:            0,
		openPaneIfTabOpen: openPaneIfTabOpen,
		presetName:        presetName,
	}
}

func (s *resumeModalState) setSessions(list []store.AgentSession) {
	s.sessions = list
	s.confirmClear = false
	if s.cursor > len(s.sessions) {
		s.cursor = len(s.sessions)
	}
	if s.cursor < 0 {
		s.cursor = 0
	}
}

func (s *resumeModalState) update(msg tea.KeyMsg) resumeAction {
	total := len(s.sessions) + 1
	key := msg.String()
	if key != "C" && key != "esc" {
		s.confirmClear = false
	}
	switch key {
	case "esc":
		if s.confirmClear {
			s.confirmClear = false
			return resumeAction{}
		}
		return resumeAction{kind: resumeActionClose}
	case "q":
		return resumeAction{kind: resumeActionClose}
	case "up", "k":
		if s.cursor > 0 {
			s.cursor--
		} else {
			s.cursor = total - 1
		}
		return resumeAction{}
	case "down", "j":
		s.cursor = (s.cursor + 1) % total
		return resumeAction{}
	case "n":
		return resumeAction{kind: resumeActionNew}
	case "d", "backspace", "delete":
		if s.cursor >= 0 && s.cursor < len(s.sessions) {
			sess := s.sessions[s.cursor]
			return resumeAction{
				kind:      resumeActionHide,
				sessionID: sess.ID,
				agent:     sess.Agent,
			}
		}
		return resumeAction{}
	case "C":
		if len(s.sessions) == 0 {
			return resumeAction{}
		}
		if s.confirmClear {
			s.confirmClear = false
			return resumeAction{kind: resumeActionClearAll}
		}
		s.confirmClear = true
		return resumeAction{}
	case "enter":
		if s.cursor >= 0 && s.cursor < len(s.sessions) {
			sess := s.sessions[s.cursor]
			return resumeAction{
				kind:      resumeActionResume,
				sessionID: sess.ID,
				agent:     sess.Agent,
				mountDir:  sess.MountDir,
			}
		}
		return resumeAction{kind: resumeActionNew}
	default:
		if len(key) == 1 && key[0] >= '1' && key[0] <= '9' {
			idx := int(key[0] - '1')
			if idx < len(s.sessions) {
				sess := s.sessions[idx]
				return resumeAction{
					kind:      resumeActionResume,
					sessionID: sess.ID,
					agent:     sess.Agent,
					mountDir:  sess.MountDir,
				}
			}
		}
	}
	return resumeAction{}
}

func (s resumeModalState) view() string {
	subtitle := fmt.Sprintf("Worktree: %s (%s)", s.node.Node.Name, s.node.Node.RepoSummary())
	if s.node.TabOpen && s.openPaneIfTabOpen {
		subtitle += "  ·  opens in a new pane"
	}
	notice := ""
	if s.confirmClear {
		notice = fmt.Sprintf("Press C again to hide all %d session(s) from this list (Esc cancels; agent files on disk are kept)", len(s.sessions))
	}
	footer := "↑/↓ move  ·  Enter start new  ·  n new  ·  Esc cancel"
	if len(s.sessions) > 0 {
		footer = "↑/↓ move  ·  1-9 select  ·  Enter confirm  ·  n new  ·  d hide  ·  C clear  ·  Esc cancel"
	}
	return renderSessionListBox(
		"Resume Agent Session",
		subtitle,
		s.sessions,
		s.cursor,
		s.presetName,
		true,
		notice,
		footer,
	)
}

type settingsModalState struct {
	configPath      string
	presets         []string
	defaultIdx      int
	editIdx         int
	draftPresets    map[string]config.PresetConfig
	resumePolicies  []string
	resumePolicyIdx int
	themes          []string
	themeIdx        int
	focus           int // 0=defaultPreset, 1=editPreset, 2=command, 3=forkCommand, 4=resumeCommand, 5=resumePolicy, 6=theme
	cmdInput        textinput.Model
	forkCmdInput    textinput.Model
	resumeCmdInput  textinput.Model
}

func initSettingsModal(snap daemon.StateSnapshot) settingsModalState {
	presets := append([]string(nil), snap.PresetOrder...)
	if len(presets) == 0 {
		presets = []string{"agy", "claude", "codex", "omp", "shell"}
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

	resumePolicies := []string{"ask", "last", "new"}
	resumePolicyIdx := 0
	switch strings.ToLower(strings.TrimSpace(snap.ResumePolicy)) {
	case "last":
		resumePolicyIdx = 1
	case "new":
		resumePolicyIdx = 2
	default:
		resumePolicyIdx = 0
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
	ci.Placeholder = "Empty = login $SHELL (e.g. agy, claude, codex, omp)"
	ci.CharLimit = 512
	ci.Width = 56
	styleTextInput(&ci)

	fci := textinput.New()
	fci.Placeholder = "Optional fork command using $WT_HANDOFF_FILE"
	fci.CharLimit = 512
	fci.Width = 56
	styleTextInput(&fci)

	rci := textinput.New()
	rci.Placeholder = "Optional resume command using $WT_SESSION_ID"
	rci.CharLimit = 512
	rci.Width = 56
	styleTextInput(&rci)

	cfgPath := snap.ConfigPath
	if cfgPath == "" {
		cfgPath = config.ConfigPath()
	}

	st := settingsModalState{
		configPath:      cfgPath,
		presets:         presets,
		defaultIdx:      defaultIdx,
		editIdx:         defaultIdx,
		draftPresets:    drafts,
		resumePolicies:  resumePolicies,
		resumePolicyIdx: resumePolicyIdx,
		themes:          themes,
		themeIdx:        themeIdx,
		focus:           0,
		cmdInput:        ci,
		forkCmdInput:    fci,
		resumeCmdInput:  rci,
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
	p.ResumeCommand = strings.TrimSpace(s.resumeCmdInput.Value())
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
	s.resumeCmdInput.SetValue(p.ResumeCommand)
	s.resumeCmdInput.CursorEnd()
}

func (s *settingsModalState) applyFocus() {
	s.cmdInput.Blur()
	s.forkCmdInput.Blur()
	s.resumeCmdInput.Blur()
	switch s.focus {
	case 2:
		s.cmdInput.Focus()
	case 3:
		s.forkCmdInput.Focus()
	case 4:
		s.resumeCmdInput.Focus()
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
		s.focus = (s.focus + 1) % 7
		s.applyFocus()
		return false, false, nil
	case "shift+tab", "up":
		s.focus = (s.focus + 6) % 7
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
		case 5:
			s.resumePolicyIdx = (s.resumePolicyIdx - 1 + len(s.resumePolicies)) % len(s.resumePolicies)
			return false, false, nil
		case 6:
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
		case 5:
			s.resumePolicyIdx = (s.resumePolicyIdx + 1) % len(s.resumePolicies)
			return false, false, nil
		case 6:
			s.themeIdx = (s.themeIdx + 1) % len(s.themes)
			return false, false, nil
		}
	}

	switch s.focus {
	case 2:
		s.cmdInput, cmd = s.cmdInput.Update(msg)
	case 3:
		s.forkCmdInput, cmd = s.forkCmdInput.Update(msg)
	case 4:
		s.resumeCmdInput, cmd = s.resumeCmdInput.Update(msg)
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
		ResumePolicy:  s.resumePolicies[s.resumePolicyIdx],
		Presets:       presetsCopy,
	}
}

func (s settingsModalState) view() string {
	var b strings.Builder
	b.WriteString(styleModalTitle.Render("Settings — Startup Shell, Resume & Theme"))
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
	b.WriteString("  " + s.cmdInput.View() + "\n")

	b.WriteString(fieldLabel(fmt.Sprintf("Fork Startup Command [%s]", editName), s.focus == 3) + "\n")
	b.WriteString("  " + s.forkCmdInput.View() + "\n")

	b.WriteString(fieldLabel(fmt.Sprintf("Resume Command [%s]", editName), s.focus == 4) + "\n")
	b.WriteString("  " + s.resumeCmdInput.View() + "\n\n")

	b.WriteString(fieldLabel("Resume Policy", s.focus == 5) + styleMuted.Render("  (←/→ ask / last / new)") + "\n")
	b.WriteString("  " + renderPresetPills(s.resumePolicies, s.resumePolicyIdx, s.focus == 5) + "\n\n")

	b.WriteString(fieldLabel("Theme", s.focus == 6) + styleMuted.Render("  (←/→ to switch)") + "\n")
	b.WriteString("  " + renderPresetPills(s.themes, s.themeIdx, s.focus == 6) + "\n\n")

	b.WriteString(styleSubtle.Render("Vars: $WT_DIR  $WT_DIRS  $WT_ADD_DIR_ARGS  $WT_HANDOFF_FILE  $WT_SESSION_ID") + "\n")
	b.WriteString(styleMuted.Render("Tab/↑↓ move  ·  ←/→ switch  ·  Enter/Ctrl+S save  ·  Esc cancel"))
	return styleModal.Render(b.String())
}

func renderHelpModal(snap daemon.StateSnapshot, maxW, maxH int) string {
	kb := snap.Keybindings.WithDefaults()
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
		{config.FormatKeys(kb.Resume), "Resume previous agent session"},
		{config.FormatKeys(kb.Unmount), "Unmount & close tab (keep thread)"},
		{config.FormatKeys(kb.New), "New root worktree"},
		{config.FormatKeys(kb.Fork), "Fork isolated child + handoff"},
		{config.FormatKeys(kb.Diff), "Preview merge / local diff"},
		{config.FormatKeys(kb.Merge), "Merge forked child into parent"},
		{config.FormatKeys(kb.Archive), "Archive / unarchive worktree (no delete)"},
		{config.FormatKeys(kb.Edit), "Edit worktree (name, tag, preset, projects)"},
		{config.FormatKeys(kb.OpenDelta), "Open thread in Delta Desktop"},
	}

	navItems := []bindItem{
		{config.FormatKeys(kb.Up) + ", " + config.FormatKeys(kb.Down), "Move up / down"},
		{config.FormatKeys(kb.Left) + ", " + config.FormatKeys(kb.Right), "Collapse or parent / expand or child"},
		{config.FormatKeys(kb.ToggleGroup), "Collapse / expand group or subthreads"},
		{config.FormatKeys(kb.Group), "Toggle grouping (Tag ↔ Repo)"},
		{config.FormatKeys(kb.Filter), "Filter worktrees"},
		{config.FormatKeys(kb.ShowArchived), "Show / hide archived"},
		{config.FormatKeys(kb.Refresh), "Sync from Delta & refresh"},
		{config.FormatKeys(kb.Settings), "Open Settings (shell & theme)"},
		{config.FormatKeys(kb.Help), "Show / hide this shortcut help"},
		{config.FormatKeys(kb.Quit), "Close TUI"},
	}

	var muxSection string
	switch snap.MuxName {
	case "herdr":
		herdrItems := []bindItem{
			{"delta-mux", "Open TUI from any pane"},
			{"prefix+q", "Detach Herdr (keep agents running)"},
			{"prefix+b / g", "Toggle sidebar / goto picker"},
		}
		muxSection = renderSection("Herdr", herdrItems, 16) + "\n" +
			styleMuted.Render("  1 worktree = 1 Herdr workspace (configure mux in config.toml)") + "\n" +
			styleSubtle.Render("  (run 'delta-mux doctor' to inspect Herdr popup hotkey)")
	case "herdr-app":
		appItems := []bindItem{
			{"delta-mux", "Open TUI from any terminal"},
			{"Cmd+P / Cmd+B", "Quick picker / toggle sidebar"},
			{"Cmd+D / Cmd+T", "Split pane / new tab in space"},
		}
		muxSection = renderSection("Herdr.app", appItems, 16) + "\n" +
			styleMuted.Render("  1 worktree = 1 Herdr.app space (configure mux in config.toml)") + "\n" +
			styleSubtle.Render("  (run 'delta-mux doctor' for ~/.config/herdr-app/keys.json tip)")
	default:
		zellijItems := []bindItem{
			{"delta-mux", "Open TUI from any pane"},
			{"Ctrl+g", "Toggle Zellij locked/normal mode"},
		}
		muxSection = renderSection("Zellij", zellijItems, 16) + "\n" +
			styleMuted.Render(`  Tip: set default_mode "locked" in ~/.config/zellij/config.kdl`) + "\n" +
			styleSubtle.Render("  (run 'delta-mux doctor' for optional KDL snippet)")
	}

	leftCol := renderSection("Worktree Actions", worktreeItems, 13)
	rightCol := renderSection("Navigation & View", navItems, 16) + "\n\n" + muxSection

	var body string
	if maxW >= 96 {
		body = lipgloss.JoinHorizontal(lipgloss.Top, leftCol, "   ", rightCol)
	} else {
		body = leftCol + "\n\n" + rightCol
	}

	var out strings.Builder
	out.WriteString(styleModalTitle.Render("Keyboard Shortcuts") + "\n")
	out.WriteString(styleMuted.Render("Customize in "+cfgPath+" ([keybindings])") + "\n\n")
	out.WriteString(body + "\n\n")
	out.WriteString(styleSubtle.Render("CLI: delta-mux config edit  ·  delta-mux config show  ·  delta-mux doctor") + "\n")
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
