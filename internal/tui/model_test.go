package tui

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"

	"github.com/FinleyGe/delta-mux/internal/config"
	"github.com/FinleyGe/delta-mux/internal/daemon"
	"github.com/FinleyGe/delta-mux/internal/delta"
	"github.com/FinleyGe/delta-mux/internal/store"
)

func sampleNodes() []daemon.NodeView {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	return []daemon.NodeView{
		{
			Node: store.WorktreeNode{
				ID:        "wt_root1",
				Name:      "OAuth Auth",
				RepoName:  "FastGPT",
				Tag:       "Feat",
				ThreadID:  "th_1",
				Preset:    "agy",
				CreatedAt: t0,
			},
			Mounted: true,
			TabOpen: true,
		},
		{
			Node: store.WorktreeNode{
				ID:        "wt_child1",
				ParentID:  "wt_root1",
				Name:      "Spike PKCE",
				RepoName:  "FastGPT",
				Tag:       "Feat",
				ThreadID:  "th_2",
				Preset:    "agy",
				CreatedAt: t0.Add(time.Minute),
			},
			Mounted: true,
		},
		{
			Node: store.WorktreeNode{
				ID:        "wt_root2",
				Name:      "Memory Loader",
				RepoName:  "fastgpt-plugin",
				Tag:       "Perf",
				ThreadID:  "th_3",
				Preset:    "claude",
				CreatedAt: t0.Add(2 * time.Minute),
			},
		},
		{
			Node: store.WorktreeNode{
				ID:        "wt_untagged",
				Name:      "Scratch Exp",
				RepoName:  "delta-mux",
				Tag:       "",
				ThreadID:  "th_4",
				CreatedAt: t0.Add(3 * time.Minute),
			},
		},
		{
			Node: store.WorktreeNode{
				ID:        "wt_archived",
				ParentID:  "wt_root1",
				Name:      "Old Spike",
				RepoName:  "FastGPT",
				Tag:       "Feat",
				ThreadID:  "th_5",
				Archived:  true,
				CreatedAt: t0.Add(4 * time.Minute),
			},
		},
	}
}

func TestBuildTreeRowsGroupingAndHierarchy(t *testing.T) {
	nodes := sampleNodes()
	rows := BuildTreeRows(nodes, GroupByTag, map[string]bool{}, "", false)

	// Expect groups: Feat (2: root1 + child1), Perf (1), Untagged (1) -> 3 headers + 4 nodes = 7 rows.
	if len(rows) != 7 {
		t.Fatalf("expected 7 rows, got %d: %+v", len(rows), rows)
	}
	if rows[0].Kind != RowGroup || rows[0].GroupKey != "Feat" || rows[0].GroupCount != 2 {
		t.Fatalf("unexpected first group: %+v", rows[0])
	}
	if rows[1].View.Node.ID != "wt_root1" || rows[1].Depth != 0 {
		t.Fatalf("unexpected root1 row: %+v", rows[1])
	}
	if rows[2].View.Node.ID != "wt_child1" || rows[2].Depth != 1 || rows[2].TreePrefix != "└─ " {
		t.Fatalf("unexpected child1 row: %+v", rows[2])
	}
	// Untagged must be placed last.
	if rows[5].Kind != RowGroup || rows[5].GroupKey != "Untagged" {
		t.Fatalf("expected Untagged group last, got %+v", rows[5])
	}

	// Collapsing Feat hides its 2 nodes.
	collapsedRows := BuildTreeRows(nodes, GroupByTag, map[string]bool{"Feat": true}, "", false)
	if len(collapsedRows) != 5 {
		t.Fatalf("expected 5 rows with Feat collapsed, got %d", len(collapsedRows))
	}

	// Filtering for child keeps parent + group visible.
	filtered := BuildTreeRows(nodes, GroupByTag, map[string]bool{"Feat": true}, "pkce", false)
	if len(filtered) != 3 || filtered[2].View.Node.ID != "wt_child1" {
		t.Fatalf("expected group + parent + matching child, got %+v", filtered)
	}

	// Show archived includes wt_archived under wt_root1.
	withArch := BuildTreeRows(nodes, GroupByTag, map[string]bool{}, "", true)
	if len(withArch) != 8 {
		t.Fatalf("expected 8 rows with archived shown, got %d", len(withArch))
	}

	// Grouping by Repo floats FastGPT (which has active tab + mount) ahead of inactive delta-mux and fastgpt-plugin.
	byRepo := BuildTreeRows(nodes, GroupByRepo, map[string]bool{}, "", false)
	if len(byRepo) != 7 || byRepo[0].GroupKey != "FastGPT" {
		t.Fatalf("unexpected repo grouping (expected active FastGPT first): %+v", byRepo)
	}
}

func TestBuildTreeRowsActiveMountedFirst(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	nodes := []daemon.NodeView{
		{
			// Newer unmounted root in named tag group.
			Node: store.WorktreeNode{
				ID:        "wt_idle_named",
				Name:      "Idle Feat",
				RepoName:  "FastGPT",
				Tag:       "Feat",
				CreatedAt: t0.Add(10 * time.Minute),
			},
		},
		{
			// Newer unmounted root in Untagged.
			Node: store.WorktreeNode{
				ID:        "wt_idle_untagged",
				Name:      "Idle Untagged",
				RepoName:  "FastGPT",
				Tag:       "",
				CreatedAt: t0.Add(9 * time.Minute),
			},
		},
		{
			// Older unmounted root in Untagged whose child is mounted.
			Node: store.WorktreeNode{
				ID:        "wt_parent_with_mounted_child",
				Name:      "Parent",
				RepoName:  "agy-delta",
				Tag:       "",
				CreatedAt: t0.Add(1 * time.Minute),
			},
		},
		{
			Node: store.WorktreeNode{
				ID:        "wt_mounted_child",
				ParentID:  "wt_parent_with_mounted_child",
				Name:      "Mounted Child",
				RepoName:  "agy-delta",
				Tag:       "",
				CreatedAt: t0.Add(2 * time.Minute),
			},
			Mounted: true,
		},
		{
			// Oldest root in Untagged, but has an active Zellij tab.
			Node: store.WorktreeNode{
				ID:        "wt_active_tab",
				Name:      "Active Tab",
				RepoName:  "delta-mux",
				Tag:       "",
				CreatedAt: t0,
			},
			Mounted: true,
			TabOpen: true,
		},
	}

	rows := BuildTreeRows(nodes, GroupByTag, map[string]bool{}, "", false)
	// Untagged contains active/mounted items so it must float ahead of inactive Feat group.
	if rows[0].Kind != RowGroup || rows[0].GroupKey != "Untagged" {
		t.Fatalf("expected active Untagged group first, got %+v", rows[0])
	}
	// Within Untagged: TabOpen (wt_active_tab) -> Mounted subtree (wt_parent_with_mounted_child + child) -> Idle (wt_idle_untagged).
	if rows[1].View.Node.ID != "wt_active_tab" {
		t.Fatalf("expected wt_active_tab first in group, got %+v", rows[1])
	}
	if rows[2].View.Node.ID != "wt_parent_with_mounted_child" || rows[3].View.Node.ID != "wt_mounted_child" {
		t.Fatalf("expected mounted child's parent subtree second, got %+v, %+v", rows[2], rows[3])
	}
	if rows[4].View.Node.ID != "wt_idle_untagged" {
		t.Fatalf("expected idle root last in group, got %+v", rows[4])
	}
	if rows[5].Kind != RowGroup || rows[5].GroupKey != "Feat" {
		t.Fatalf("expected inactive Feat group after active Untagged, got %+v", rows[5])
	}
}

func TestFormatDiffContent(t *testing.T) {
	out := FormatDiffContent(daemon.DiffResponse{
		Mode:       "merge",
		ChildName:  "Spike PKCE",
		ParentName: "OAuth Auth",
		Conflicts:  []string{"pkg/auth.go"},
		Files: []delta.DiffFile{
			{Path: "pkg/auth.go", Status: "modified", Content: &delta.DiffFileContent{Kind: "text", Added: 4, Deleted: 1}},
		},
		Patch: "diff --git a/pkg/auth.go b/pkg/auth.go\n@@ -1,2 +1,5 @@\n+pkce()",
	})
	if !strings.Contains(out, "CONFLICT") || !strings.Contains(out, "pkg/auth.go") || !strings.Contains(out, "+pkce()") {
		t.Fatalf("unexpected formatted diff:\n%s", out)
	}
}

func TestModelKeyTransitions(t *testing.T) {
	m := New(Options{})
	updated, _ := m.Update(stateLoadedMsg{
		state: daemon.StateSnapshot{
			ConfigPath:    "/tmp/test-config.toml",
			DefaultPreset: "agy",
			Theme:         "auto",
			Presets:       config.DefaultConfig().Presets,
			PresetOrder:   []string{"agy", "claude", "shell"},
			Nodes:         sampleNodes(),
		},
	})
	m = updated.(Model)
	if m.busy {
		t.Fatal("expected busy=false after stateLoadedMsg")
	}

	// Pressing 'g' toggles grouping to Repo.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'g'}})
	m = updated.(Model)
	if m.groupMode != GroupByRepo {
		t.Fatalf("expected GroupByRepo after 'g', got %v", m.groupMode)
	}

	// Pressing 'n' with repos allows immediate Enter to create a default "New Thread" without typing a name.
	m.state.Repos = []daemon.RepoSuggestion{{Name: "FastGPT", Path: "/Volumes/Code/FastGPT"}}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	m = updated.(Model)
	if m.modal != modalNew {
		t.Fatalf("expected modalNew, got %v", m.modal)
	}
	submit, cancel, _ := m.newModal.update(tea.KeyMsg{Type: tea.KeyEnter})
	if !submit || cancel {
		t.Fatalf("expected Enter with empty name to submit New modal, got submit=%v cancel=%v", submit, cancel)
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = updated.(Model)
	if m.modal != modalNone {
		t.Fatalf("expected modalNone after esc, got %v", m.modal)
	}

	// Pressing 'x' on mounted root opens Unmount confirm modal; 'esc' closes it.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	m = updated.(Model)
	if m.modal != modalUnmountConfirm {
		t.Fatalf("expected modalUnmountConfirm on mounted node, got %v", m.modal)
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = updated.(Model)
	if m.modal != modalNone {
		t.Fatalf("expected modalNone after esc from unmount modal, got %v", m.modal)
	}

	// Pressing 's' opens Settings modal, renders startup shell command fields, and 'esc' closes it.
	m.width = 120
	m.height = 36
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	m = updated.(Model)
	if m.modal != modalSettings {
		t.Fatalf("expected modalSettings after 's', got %v", m.modal)
	}
	vSettings := m.View()
	if !strings.Contains(vSettings, "Settings") || !strings.Contains(vSettings, "Startup Command") {
		t.Fatalf("expected Settings modal content, got:\n%s", vSettings)
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = updated.(Model)
	if m.modal != modalNone {
		t.Fatalf("expected modalNone after esc from settings, got %v", m.modal)
	}

	// Render view to verify no panic at standard size and startup command shows in detail pane.
	v := m.View()
	if !strings.Contains(v, "delta-mux") || !strings.Contains(v, "OAuth Auth") || !strings.Contains(v, "Startup:") {
		t.Fatalf("expected main UI output with Startup command, got:\n%s", v)
	}

	// Verify error banner renders visibly below header.
	m.setToast("delta thread create: missing org", true)
	vErr := m.View()
	if !strings.Contains(vErr, "missing org") {
		t.Fatalf("expected error banner in view, got:\n%s", vErr)
	}

	// Pressing '?' opens Help modal and shows shortcuts, pressing '?' again closes it.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	m = updated.(Model)
	if m.modal != modalHelp {
		t.Fatalf("expected modalHelp after '?', got %v", m.modal)
	}
	vHelp := m.View()
	if !strings.Contains(vHelp, "Keyboard Shortcuts") || !strings.Contains(vHelp, "Worktree Actions") || !strings.Contains(vHelp, `default_mode "locked"`) {
		t.Fatalf("expected shortcuts help modal content, got:\n%s", vHelp)
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	m = updated.(Model)
	if m.modal != modalNone {
		t.Fatalf("expected modalNone after second '?', got %v", m.modal)
	}
}

func TestCustomKeybindingsFromConfig(t *testing.T) {
	kb := config.DefaultKeybindings()
	kb.Group = []string{"G"}
	kb.Help = []string{"F1", "?"}
	kb.Unmount = []string{"X"}

	m := New(Options{})
	m.width = 120
	m.height = 34
	updated, _ := m.Update(stateLoadedMsg{
		state: daemon.StateSnapshot{
			ConfigPath:    "/tmp/custom.toml",
			DefaultPreset: "agy",
			Presets:       config.DefaultConfig().Presets,
			PresetOrder:   []string{"agy", "claude", "shell"},
			Keybindings:   kb,
			Nodes:         sampleNodes(),
		},
	})
	m = updated.(Model)

	// Old default 'g' should NOT toggle group when remapped to 'G'.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'g'}})
	m = updated.(Model)
	if m.groupMode != GroupByTag {
		t.Fatalf("expected 'g' to be ignored when Group is remapped to 'G', got %v", m.groupMode)
	}

	// Remapped 'G' toggles group to Repo.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'G'}})
	m = updated.(Model)
	if m.groupMode != GroupByRepo {
		t.Fatalf("expected GroupByRepo after custom 'G', got %v", m.groupMode)
	}

	// Remapped 'X' opens unmount confirm modal; footer displays custom 'X unmount'.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'X'}})
	m = updated.(Model)
	if m.modal != modalUnmountConfirm {
		t.Fatalf("expected modalUnmountConfirm after custom 'X', got %v", m.modal)
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = updated.(Model)
	if !strings.Contains(m.View(), "X unmount") {
		t.Fatalf("expected footer to reflect custom unmount binding 'X', got:\n%s", m.View())
	}
}

func TestCJKWidthAndHeightClamping(t *testing.T) {
	// CJK string "插件内存加载" has 6 runes but 12 terminal display cells.
	padded := padOrTrim("插件内存加载", 16)
	if got := runewidth.StringWidth(padded); got != 16 {
		t.Fatalf("expected display width 16 for CJK string, got %d (%q)", got, padded)
	}
	trimmed := padOrTrim("这是一个很长的中文工作区标题用于测试截断对齐", 14)
	if got := runewidth.StringWidth(trimmed); got != 14 {
		t.Fatalf("expected truncated CJK width 14, got %d (%q)", got, trimmed)
	}

	// Verify View() height stays within m.height even with CJK titles and 25 changed files.
	files := make([]string, 25)
	for i := range files {
		files[i] = fmt.Sprintf("M internal/pkg/file_%02d.go", i)
	}
	m := New(Options{})
	m.width = 110
	m.height = 28
	updated, _ := m.Update(stateLoadedMsg{
		state: daemon.StateSnapshot{
			Nodes: []daemon.NodeView{
				{
					Node: store.WorktreeNode{
						ID:       "wt_cjk",
						Name:     "插件内存加载与多仓库隔离测试",
						RepoName: "fastgpt-plugin",
						ThreadID: "th_cjk",
						MountDir: "/tmp/mnt/fastgpt-plugin",
						TabName:  "fastgpt-plugin/插件内存加载",
					},
					Mounted: true,
					Git: daemon.GitSummary{
						Branch:       "main",
						Dirty:        true,
						ChangedCount: len(files),
						ChangedFiles: files,
					},
				},
			},
		},
	})
	m = updated.(Model)
	v := m.View()
	lines := strings.Split(v, "\n")
	if len(lines) > m.height {
		t.Fatalf("View() overflowed terminal height: got %d lines, max %d\n%s", len(lines), m.height, v)
	}
	if !strings.Contains(lines[0], "delta-mux") {
		t.Fatalf("expected header bar on line 0, got: %q", lines[0])
	}
}

func TestMultiProjectUIAndModals(t *testing.T) {
	repos := []daemon.RepoSuggestion{
		{Name: "agy-delta", Path: "/Volumes/Code/agy-delta"},
		{Name: "delta-mux", Path: "/Volumes/Code/delta-mux"},
		{Name: "FastGPT", Path: "/Volumes/Code/FastGPT"},
	}

	// 1. Multi-repo selection in New Root Worktree modal.
	nm := initNewModal(repos, []string{"agy", "claude", "shell"}, "agy")
	// Move from Primary Repository (0) to Extra Projects (1), toggle first extra (delta-mux) with Space.
	nm.update(tea.KeyMsg{Type: tea.KeyTab})
	if nm.focus != 1 {
		t.Fatalf("expected focus=1 (Extra Projects), got %d", nm.focus)
	}
	nm.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	extras := nm.selectedExtraRepos()
	if len(extras) != 1 || extras[0] != "/Volumes/Code/delta-mux" {
		t.Fatalf("expected delta-mux selected as extra repo, got %+v", extras)
	}
	// Cycling primary repo onto delta-mux must auto-remove it from selectedExtraRepos.
	nm.update(tea.KeyMsg{Type: tea.KeyShiftTab})
	nm.update(tea.KeyMsg{Type: tea.KeyRight})
	if got := nm.selectedExtraRepos(); len(got) != 0 {
		t.Fatalf("expected primary repo removed from extras, got %+v", got)
	}

	// 2. Multi-repo node rendering, filtering by secondary repo, and Manage Projects modal.
	multiNode := daemon.NodeView{
		Node: store.WorktreeNode{
			ID:        "wt_multi",
			Name:      "Cross Repo Work",
			RepoName:  "agy-delta",
			RepoPath:  "/Volumes/Code/agy-delta",
			Tag:       "Feat",
			ThreadID:  "th_multi",
			MountDir:  "/tmp/m1/agy-delta",
			Preset:    "agy",
			Worktrees: []store.AttachedWorktree{
				{RepoName: "agy-delta", RepoPath: "/Volumes/Code/agy-delta", WorktreeRef: "u1#t=1.1", MountDir: "/tmp/m1/agy-delta"},
				{RepoName: "delta-mux", RepoPath: "/Volumes/Code/delta-mux", WorktreeRef: "u2#t=1.2", MountDir: "/tmp/m2/delta-mux"},
			},
		},
		Mounted: true,
		RepoGit: []daemon.RepoGitSummary{
			{RepoName: "agy-delta", MountDir: "/tmp/m1/agy-delta", Git: daemon.GitSummary{Branch: "main"}},
			{RepoName: "delta-mux", MountDir: "/tmp/m2/delta-mux", Git: daemon.GitSummary{Branch: "feat/multi"}},
		},
	}

	// Filter by secondary repo name "delta-mux" must match.
	filtered := BuildTreeRows([]daemon.NodeView{multiNode}, GroupByTag, map[string]bool{}, "delta-mux", false)
	if len(filtered) != 2 || filtered[1].View.Node.ID != "wt_multi" {
		t.Fatalf("expected filter by secondary repo to match wt_multi, got %+v", filtered)
	}

	m := New(Options{})
	m.width = 120
	m.height = 36
	updated, _ := m.Update(stateLoadedMsg{
		state: daemon.StateSnapshot{
			DefaultPreset: "agy",
			Presets:       config.DefaultConfig().Presets,
			PresetOrder:   []string{"agy", "claude", "shell"},
			Repos:         repos,
			Nodes:         []daemon.NodeView{multiNode},
		},
	})
	m = updated.(Model)
	v := m.View()
	if !strings.Contains(v, "agy-delta + delta-mux") || !strings.Contains(v, "2 attached") {
		t.Fatalf("expected multi-repo subtitle and detail list in view:\n%s", v)
	}

	// Press 'P' to open Manage Projects modal.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'P'}})
	m = updated.(Model)
	if m.modal != modalProjects {
		t.Fatalf("expected modalProjects on 'P', got %v", m.modal)
	}
	vProj := m.View()
	if !strings.Contains(vProj, "Manage Projects") || !strings.Contains(vProj, "FastGPT") {
		t.Fatalf("expected Manage Projects modal with unattached FastGPT candidate:\n%s", vProj)
	}

	// Multi-repo node opens 'P' focused on Attached Projects (focus=0) so Enter opens a pane immediately.
	if m.projectsModal.focus != 0 {
		t.Fatalf("expected multi-repo projects modal to default to focus=0, got %d", m.projectsModal.focus)
	}
	m.projectsModal.update(tea.KeyMsg{Type: tea.KeyDown})
	openAct, _ := m.projectsModal.update(tea.KeyMsg{Type: tea.KeyEnter})
	if openAct.kind != projectsActionOpenPane || openAct.repoName != "delta-mux" {
		t.Fatalf("expected open-pane action for delta-mux on Enter, got %+v", openAct)
	}
	act, _ := m.projectsModal.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	if act.kind != projectsActionDetach || act.repoName != "delta-mux" {
		t.Fatalf("expected detach action for delta-mux, got %+v", act)
	}
	// Tab switches to Attach Repository input (focus=1) where Enter attaches FastGPT.
	m.projectsModal.update(tea.KeyMsg{Type: tea.KeyTab})
	attachAct, _ := m.projectsModal.update(tea.KeyMsg{Type: tea.KeyEnter})
	if attachAct.kind != projectsActionAttach || attachAct.repoPath != "/Volumes/Code/FastGPT" {
		t.Fatalf("expected attach action for FastGPT, got %+v", attachAct)
	}

	// Single-repo node opens 'P' focused on Attach Repository (focus=1).
	singleNode := daemon.NodeView{
		Node: store.WorktreeNode{
			ID:       "wt_single",
			Name:     "Solo",
			RepoName: "agy-delta",
			RepoPath: "/Volumes/Code/agy-delta",
		},
	}
	pmSingle := initProjectsModal(singleNode, repos)
	if pmSingle.focus != 1 {
		t.Fatalf("expected single-repo projects modal to default to focus=1, got %d", pmSingle.focus)
	}
}

func TestHierarchicalTreeNavigation(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	// Two groups:
	//   Feat:
	//     root1 ("Plan team keys")
	//       child1 ("Team keys child 1")
	//         grand1 ("Standards violation")
	//       child2 ("Team keys child 2")
	//     root2 ("OAuth Auth")
	//   Perf:
	//     perf1 ("Memory Load")
	nodes := []daemon.NodeView{
		{Node: store.WorktreeNode{ID: "root1", Name: "Plan team keys", RepoName: "FastGPT", Tag: "Feat", CreatedAt: t0.Add(4 * time.Minute)}},
		{Node: store.WorktreeNode{ID: "child1", ParentID: "root1", Name: "Team keys child 1", RepoName: "FastGPT", Tag: "Feat", CreatedAt: t0.Add(3 * time.Minute)}},
		{Node: store.WorktreeNode{ID: "grand1", ParentID: "child1", Name: "Standards violation", RepoName: "FastGPT", Tag: "Feat", CreatedAt: t0.Add(2 * time.Minute)}},
		{Node: store.WorktreeNode{ID: "child2", ParentID: "root1", Name: "Team keys child 2", RepoName: "FastGPT", Tag: "Feat", CreatedAt: t0.Add(1 * time.Minute)}},
		{Node: store.WorktreeNode{ID: "root2", Name: "OAuth Auth", RepoName: "FastGPT", Tag: "Feat", CreatedAt: t0}},
		{Node: store.WorktreeNode{ID: "perf1", Name: "Memory Load", RepoName: "FastGPT", Tag: "Perf", CreatedAt: t0}},
	}

	m := New(Options{})
	updated, _ := m.Update(stateLoadedMsg{state: daemon.StateSnapshot{Nodes: nodes}})
	m = updated.(Model)

	sendKey := func(msg tea.KeyMsg) {
		u, _ := m.Update(msg)
		m = u.(Model)
	}
	curDesc := func() string {
		r, ok := m.selectedRow()
		if !ok {
			return "<none>"
		}
		if r.Kind == RowGroup {
			return "group:" + r.GroupKey
		}
		return "node:" + r.View.Node.ID
	}

	// Initial load lands on first root worktree (root1).
	if got := curDesc(); got != "node:root1" {
		t.Fatalf("initial selection = %s, want node:root1", got)
	}

	// 'j' / Down moves to sibling root2, skipping child1, grand1, child2!
	sendKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if got := curDesc(); got != "node:root2" {
		t.Fatalf("after j from root1 = %s, want node:root2", got)
	}
	// Another Down stays on root2 (boundary of Feat group's root level).
	sendKey(tea.KeyMsg{Type: tea.KeyDown})
	if got := curDesc(); got != "node:root2" {
		t.Fatalf("after Down at last sibling = %s, want node:root2", got)
	}
	// 'k' / Up returns to root1.
	sendKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
	if got := curDesc(); got != "node:root1" {
		t.Fatalf("after k from root2 = %s, want node:root1", got)
	}

	// 'l' drills into root1's first child (child1).
	sendKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	if got := curDesc(); got != "node:child1" {
		t.Fatalf("after l from root1 = %s, want node:child1", got)
	}
	// 'j' at depth 1 skips grand1 and lands on sibling child2!
	sendKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if got := curDesc(); got != "node:child2" {
		t.Fatalf("after j from child1 = %s, want node:child2", got)
	}
	// Right arrow on leaf child2 is a no-op.
	sendKey(tea.KeyMsg{Type: tea.KeyRight})
	if got := curDesc(); got != "node:child2" {
		t.Fatalf("after Right on leaf child2 = %s, want node:child2", got)
	}
	// Up returns to child1, then Right arrow drills into grand1 (depth 2).
	sendKey(tea.KeyMsg{Type: tea.KeyUp})
	sendKey(tea.KeyMsg{Type: tea.KeyRight})
	if got := curDesc(); got != "node:grand1" {
		t.Fatalf("after Right from child1 = %s, want node:grand1", got)
	}

	// 'h' climbs grand1 -> child1 -> root1 -> group:Feat.
	sendKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'h'}})
	if got := curDesc(); got != "node:child1" {
		t.Fatalf("after h from grand1 = %s, want node:child1", got)
	}
	sendKey(tea.KeyMsg{Type: tea.KeyLeft})
	if got := curDesc(); got != "node:root1" {
		t.Fatalf("after Left from child1 = %s, want node:root1", got)
	}
	sendKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'h'}})
	if got := curDesc(); got != "group:Feat" {
		t.Fatalf("after h from root1 = %s, want group:Feat", got)
	}

	// At group level, 'j' jumps directly from group:Feat to group:Perf!
	sendKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if got := curDesc(); got != "group:Perf" {
		t.Fatalf("after j from group:Feat = %s, want group:Perf", got)
	}
	// 'k' returns to group:Feat; 'h' collapses group:Feat while keeping cursor on group:Feat.
	sendKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
	sendKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'h'}})
	if got := curDesc(); got != "group:Feat" {
		t.Fatalf("after h to collapse group:Feat = %s, want group:Feat", got)
	}
	if !m.collapsed["Feat"] {
		t.Fatal("expected Feat group to be collapsed after h on expanded group")
	}

	// 'l' on collapsed group:Feat expands it and enters its first child (root1).
	sendKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	if m.collapsed["Feat"] {
		t.Fatal("expected Feat group to expand on l")
	}
	if got := curDesc(); got != "node:root1" {
		t.Fatalf("after l on collapsed group:Feat = %s, want node:root1", got)
	}
}

var ansiEscapeRe = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)

func TestEmptyLoadingAndErrorStates(t *testing.T) {
	// 1. Initial busy state renders Loading instead of "No worktrees yet."
	m := New(Options{})
	m.width = 110
	m.height = 30
	vLoading := ansiEscapeRe.ReplaceAllString(m.View(), "")
	if !strings.Contains(vLoading, "Loading worktrees...") {
		t.Fatalf("expected loading state in initial View(), got:\n%s", vLoading)
	}
	if strings.Contains(vLoading, "No worktrees yet.") {
		t.Fatalf("initial loading state should not render 'No worktrees yet.':\n%s", vLoading)
	}

	// 2. Load failure on empty state shows persistent retry prompt even after toast clears.
	updated, _ := m.Update(stateLoadedMsg{err: errors.New("GET /api/state: context deadline exceeded")})
	m = updated.(Model)
	updated, _ = m.Update(clearToastMsg{seq: m.toastSeq})
	m = updated.(Model)
	vErr := ansiEscapeRe.ReplaceAllString(m.View(), "")
	if !strings.Contains(vErr, "Failed to load worktrees.") || !strings.Contains(vErr, "to retry") {
		t.Fatalf("expected persistent error state after toast clear, got:\n%s", vErr)
	}
	if strings.Contains(vErr, "No worktrees yet.") {
		t.Fatalf("error state should not fall back to 'No worktrees yet.':\n%s", vErr)
	}

	// 3. Truly empty state renders cleanly without Lipgloss multi-space line drift.
	updated, _ = m.Update(stateLoadedMsg{state: daemon.StateSnapshot{}})
	m = updated.(Model)
	vEmpty := ansiEscapeRe.ReplaceAllString(m.View(), "")
	if !strings.Contains(vEmpty, "No worktrees yet.") {
		t.Fatalf("expected empty message when loaded with 0 nodes, got:\n%s", vEmpty)
	}
	for _, line := range strings.Split(vEmpty, "\n") {
		if strings.Contains(line, "to sync existing worktrees from Delta") {
			idx := strings.Index(line, "r to sync existing worktrees from Delta")
			if idx < 0 {
				t.Fatalf("missing sync hint line: %q", line)
			}
			// Inside the left border ("│   r to sync..."), leading prefix before 'r' should be small (<8 chars),
			// not padded by ~27 spaces from a newline inside styleMuted.Render.
			if idx > 8 {
				t.Fatalf("sync hint line appears over-indented (idx=%d): %q", idx, line)
			}
		}
	}

	// 4. Syncing flag in snapshot schedules a background poll and displays header badge without blocking.
	updated, cmd := m.Update(stateLoadedMsg{state: daemon.StateSnapshot{Syncing: true, Nodes: sampleNodes()}})
	m = updated.(Model)
	if cmd == nil || !m.syncPollActive {
		t.Fatalf("expected background sync poll scheduled when Syncing=true")
	}
	vSyncing := ansiEscapeRe.ReplaceAllString(m.View(), "")
	if !strings.Contains(vSyncing, "Syncing Delta...") {
		t.Fatalf("expected 'Syncing Delta...' badge in header when Syncing=true, got:\n%s", vSyncing)
	}
}

func TestResumeModalAndSmartEnterAndSettings(t *testing.T) {
	now := time.Now().UTC()
	sessions := []store.AgentSession{
		{ID: "agy-aaaa1111", Agent: "agy", Title: "实现 session resume 交互", MountDir: "/tmp/m/a", UpdatedAt: now.Add(-3 * time.Minute)},
		{ID: "codex-bbbb2222", Agent: "codex", Title: "Add codex shim", MountDir: "/tmp/m/a", UpdatedAt: now.Add(-1 * time.Hour)},
	}

	// 1. Resume modal selection, quick select, new, and view rendering.
	nv := daemon.NodeView{
		Node: store.WorktreeNode{
			ID:       "wt_res",
			Name:     "Resume Feature",
			RepoName: "delta-mux",
			Preset:   "agy",
			MountDir: "/tmp/m/a",
		},
		Mounted:      true,
		TabOpen:      false,
		SessionCount: len(sessions),
	}
	rm := initResumeModal(nv, sessions, "agy", true)
	v := rm.view()
	if !strings.Contains(v, "Resume Agent Session") || !strings.Contains(v, "实现 session resume 交互") || !strings.Contains(v, "[codex") {
		t.Fatalf("unexpected resume modal view:\n%s", v)
	}
	rm.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	act := rm.update(tea.KeyMsg{Type: tea.KeyEnter})
	if act.kind != resumeActionResume || act.sessionID != "codex-bbbb2222" || act.agent != "codex" {
		t.Fatalf("expected resume codex-bbbb2222, got %+v", act)
	}
	if actNew := rm.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}}); actNew.kind != resumeActionNew {
		t.Fatalf("expected resumeActionNew on 'n', got %+v", actNew)
	}
	if actQuick := rm.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}}); actQuick.kind != resumeActionResume || actQuick.sessionID != "agy-aaaa1111" {
		t.Fatalf("expected quick-select 1 -> agy-aaaa1111, got %+v", actQuick)
	}

	// 2. Model integration: Detail pane shows Sessions count, 'R' on unmounted node shows toast,
	// 'R' on mounted node triggers session fetch, and sessionsLoadedMsg opens modalResume.
	unmountedNV := nv
	unmountedNV.Node.ID = "wt_unm"
	unmountedNV.Node.Name = "Unmounted"
	unmountedNV.Mounted = false
	unmountedNV.SessionCount = 0

	m := New(Options{})
	m.width = 120
	m.height = 36
	updated, _ := m.Update(stateLoadedMsg{
		state: daemon.StateSnapshot{
			DefaultPreset: "agy",
			ResumePolicy:  "ask",
			Presets:       config.DefaultConfig().Presets,
			PresetOrder:   []string{"agy", "claude", "codex", "shell"},
			Nodes:         []daemon.NodeView{nv, unmountedNV},
		},
	})
	m = updated.(Model)
	detailView := m.View()
	if !strings.Contains(detailView, "2 resumable") || !strings.Contains(detailView, "R resume") {
		t.Fatalf("expected session count in detail pane and R resume in footer:\n%s", detailView)
	}

	// Smart Enter on mounted + closed tab with resume_policy=ask triggers session check (busy=true).
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(Model)
	if !m.busy || !strings.Contains(m.busyLabel, "Checking sessions") || cmd == nil {
		t.Fatalf("expected smart Enter to check sessions, got busy=%v label=%q", m.busy, m.busyLabel)
	}
	// Receiving sessionsLoadedMsg with sessions opens modalResume.
	updated, _ = m.Update(sessionsLoadedMsg{
		node:             nv,
		resp:             daemon.SessionsResponse{NodeID: nv.Node.ID, NodeName: nv.Node.Name, Mounted: true, Sessions: sessions},
		autoFocusIfEmpty: true,
	})
	m = updated.(Model)
	if m.modal != modalResume {
		t.Fatalf("expected modalResume after sessionsLoadedMsg with sessions, got %v", m.modal)
	}
	// Esc closes modalResume.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = updated.(Model)
	if m.modal != modalNone {
		t.Fatalf("expected modalNone after Esc, got %v", m.modal)
	}

	// Receiving sessionsLoadedMsg with 0 sessions and autoFocusIfEmpty=true falls straight through to Opening.
	updated, _ = m.Update(sessionsLoadedMsg{
		node:             nv,
		resp:             daemon.SessionsResponse{NodeID: nv.Node.ID, NodeName: nv.Node.Name, Mounted: true, Sessions: nil},
		autoFocusIfEmpty: true,
	})
	m = updated.(Model)
	if m.modal != modalNone || !m.busy || !strings.Contains(m.busyLabel, "Opening") {
		t.Fatalf("expected auto-focus when 0 sessions, got modal=%v busy=%v label=%q", m.modal, m.busy, m.busyLabel)
	}
	m.busy = false

	// Pressing 'R' on unmounted node shows toast without crashing.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	m = updated.(Model)
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'R'}})
	m = updated.(Model)
	if !m.toastErr || !strings.Contains(m.toast, "not mounted") {
		t.Fatalf("expected not-mounted toast on 'R', got err=%v toast=%q", m.toastErr, m.toast)
	}

	// 3. Settings modal preserves ResumeCommand and ResumePolicy.
	sm := initSettingsModal(m.state)
	// Navigate to focus=4 (Resume Command) -> focus=5 (Resume Policy) and cycle ask -> last.
	for i := 0; i < 5; i++ {
		sm.update(tea.KeyMsg{Type: tea.KeyTab})
	}
	if sm.focus != 5 {
		t.Fatalf("expected focus=5 (Resume Policy), got %d", sm.focus)
	}
	sm.update(tea.KeyMsg{Type: tea.KeyRight})
	req := sm.request()
	if req.ResumePolicy != "last" {
		t.Fatalf("expected ResumePolicy=last, got %q", req.ResumePolicy)
	}
	if req.Presets["agy"].ResumeCommand != "agy -r $WT_SESSION_ID" {
		t.Fatalf("expected agy ResumeCommand preserved, got %q", req.Presets["agy"].ResumeCommand)
	}
	if sv := sm.view(); !strings.Contains(sv, "Resume Command") || !strings.Contains(sv, "Resume Policy") {
		t.Fatalf("expected Resume Command & Resume Policy in settings view:\n%s", sv)
	}
}
