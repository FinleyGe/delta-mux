package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	// By default, top-level Tag/Repo groups are expanded while subthread parents are collapsed.
	rows := BuildTreeRows(nodes, GroupByTag, map[string]bool{}, map[string]bool{}, "", false)

	// Expect groups: Feat (root1 collapsed, DescendantCount=1, GroupCount=2), Perf (1), Untagged (1) -> 3 headers + 3 roots = 6 rows.
	if len(rows) != 6 {
		t.Fatalf("expected 6 rows with subthreads collapsed by default, got %d: %+v", len(rows), rows)
	}
	if rows[0].Kind != RowGroup || rows[0].GroupKey != "Feat" || rows[0].GroupCount != 2 || rows[0].Collapsed {
		t.Fatalf("unexpected first group: %+v", rows[0])
	}
	if rows[1].View.Node.ID != "wt_root1" || rows[1].Depth != 0 || !rows[1].HasChildren || !rows[1].Collapsed || rows[1].DescendantCount != 1 {
		t.Fatalf("unexpected collapsed root1 row: %+v", rows[1])
	}
	// Untagged must be placed last.
	if rows[4].Kind != RowGroup || rows[4].GroupKey != "Untagged" {
		t.Fatalf("expected Untagged group last, got %+v", rows[4])
	}

	// Expanding wt_root1 reveals wt_child1 -> 7 rows.
	expandedRows := BuildTreeRows(nodes, GroupByTag, map[string]bool{}, map[string]bool{"wt_root1": true}, "", false)
	if len(expandedRows) != 7 {
		t.Fatalf("expected 7 rows with wt_root1 expanded, got %d: %+v", len(expandedRows), expandedRows)
	}
	if expandedRows[1].Collapsed || expandedRows[1].DescendantCount != 1 {
		t.Fatalf("unexpected expanded root1 row: %+v", expandedRows[1])
	}
	if expandedRows[2].View.Node.ID != "wt_child1" || expandedRows[2].Depth != 1 || expandedRows[2].TreePrefix != "└─ " {
		t.Fatalf("unexpected child1 row: %+v", expandedRows[2])
	}

	// Collapsing Feat hides its nodes.
	collapsedRows := BuildTreeRows(nodes, GroupByTag, map[string]bool{"Feat": true}, map[string]bool{}, "", false)
	if len(collapsedRows) != 5 {
		t.Fatalf("expected 5 rows with Feat collapsed, got %d", len(collapsedRows))
	}

	// Filtering for child auto-expands both collapsed group and collapsed parent.
	filtered := BuildTreeRows(nodes, GroupByTag, map[string]bool{"Feat": true}, map[string]bool{}, "pkce", false)
	if len(filtered) != 3 || filtered[2].View.Node.ID != "wt_child1" {
		t.Fatalf("expected group + parent + matching child, got %+v", filtered)
	}

	// Show archived includes wt_archived under wt_root1 when expanded (and counts it in DescendantCount when collapsed).
	withArchCollapsed := BuildTreeRows(nodes, GroupByTag, map[string]bool{}, map[string]bool{}, "", true)
	if withArchCollapsed[1].DescendantCount != 2 {
		t.Fatalf("expected DescendantCount=2 with archived shown, got %+v", withArchCollapsed[1])
	}
	withArch := BuildTreeRows(nodes, GroupByTag, map[string]bool{}, map[string]bool{"wt_root1": true}, "", true)
	if len(withArch) != 8 {
		t.Fatalf("expected 8 rows with archived shown and expanded, got %d", len(withArch))
	}

	// Grouping by Repo floats FastGPT (which has active tab + mount) ahead of inactive delta-mux and fastgpt-plugin.
	byRepo := BuildTreeRows(nodes, GroupByRepo, map[string]bool{}, map[string]bool{"wt_root1": true}, "", false)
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

	// Even with subthreads collapsed by default, mounted child's parent floats ahead of idle root.
	rowsCollapsed := BuildTreeRows(nodes, GroupByTag, map[string]bool{}, map[string]bool{}, "", false)
	if rowsCollapsed[0].Kind != RowGroup || rowsCollapsed[0].GroupKey != "Untagged" {
		t.Fatalf("expected active Untagged group first, got %+v", rowsCollapsed[0])
	}
	if rowsCollapsed[1].View.Node.ID != "wt_active_tab" ||
		rowsCollapsed[2].View.Node.ID != "wt_parent_with_mounted_child" ||
		rowsCollapsed[3].View.Node.ID != "wt_idle_untagged" {
		t.Fatalf("unexpected collapsed active-first order: %+v", rowsCollapsed)
	}

	rows := BuildTreeRows(nodes, GroupByTag, map[string]bool{}, map[string]bool{"wt_parent_with_mounted_child": true}, "", false)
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
	// Move from Primary Repository (0) to Extra Projects (1) with Down, toggle first extra (delta-mux) with Space.
	nm.update(tea.KeyMsg{Type: tea.KeyDown})
	if nm.focus != 1 {
		t.Fatalf("expected focus=1 (Extra Projects), got %d", nm.focus)
	}
	nm.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	extras := nm.selectedExtraRepos()
	if len(extras) != 1 || extras[0] != "/Volumes/Code/delta-mux" {
		t.Fatalf("expected delta-mux selected as extra repo, got %+v", extras)
	}
	// Selecting delta-mux as primary repo via Tab dropdown + Down + Enter must auto-remove it from selectedExtraRepos.
	nm.update(tea.KeyMsg{Type: tea.KeyShiftTab})
	nm.update(tea.KeyMsg{Type: tea.KeyTab})
	nm.update(tea.KeyMsg{Type: tea.KeyDown})
	nm.update(tea.KeyMsg{Type: tea.KeyEnter})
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
	filtered := BuildTreeRows([]daemon.NodeView{multiNode}, GroupByTag, map[string]bool{}, map[string]bool{}, "delta-mux", false)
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

	// Press 'e' to open unified Edit Worktree modal, then Shift+Tab + Enter to open Manage Projects sub-view.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	m = updated.(Model)
	if m.modal != modalEdit {
		t.Fatalf("expected modalEdit on 'e', got %v", m.modal)
	}
	vEdit := m.View()
	if !strings.Contains(vEdit, "Edit Worktree") || !strings.Contains(vEdit, "Manage attached projects (2 attached)") {
		t.Fatalf("expected Edit Worktree modal with Projects entry:\n%s", vEdit)
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyShiftTab})
	m = updated.(Model)
	if m.editModal.focus != 3 {
		t.Fatalf("expected Shift+Tab from Name to jump to Projects (focus=3), got %d", m.editModal.focus)
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(Model)
	if m.modal != modalProjects {
		t.Fatalf("expected modalProjects on Enter at Projects row, got %v", m.modal)
	}
	vProj := m.View()
	if !strings.Contains(vProj, "Manage Projects") || !strings.Contains(vProj, "FastGPT") {
		t.Fatalf("expected Manage Projects modal with unattached FastGPT candidate:\n%s", vProj)
	}

	// Multi-repo node opens Projects focused on Attached Projects (focus=0) so Enter opens a pane immediately.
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
	// Esc in Projects sub-view returns to Edit Worktree modal.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = updated.(Model)
	if m.modal != modalEdit {
		t.Fatalf("expected Esc from modalProjects to return to modalEdit, got %v", m.modal)
	}

	// Single-repo node opens Projects focused on Attach Repository (focus=1).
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

func TestTreeNavigationAndSubthreadFolding(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	// Two groups (both default expanded; subthreads default collapsed):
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
	m.width = 120
	m.height = 36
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

	// Top-level groups default expanded, subthreads default collapsed; initial load lands on root1.
	if got := curDesc(); got != "node:root1" {
		t.Fatalf("initial selection = %s, want node:root1", got)
	}
	if len(m.rows) != 5 {
		t.Fatalf("expected 5 initial rows (2 expanded groups + 3 roots), got %d: %+v", len(m.rows), m.rows)
	}
	vInit := ansiEscapeRe.ReplaceAllString(m.View(), "")
	if !strings.Contains(vInit, "▾ Feat (5)") || !strings.Contains(vInit, "▸ Plan team keys") || !strings.Contains(vInit, "(3)") {
		t.Fatalf("expected expanded group caret and collapsed subthread caret+count in view:\n%s", vInit)
	}

	// Linear top-to-bottom navigation with j/Down and k/Up across roots and groups.
	sendKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if got := curDesc(); got != "node:root2" {
		t.Fatalf("after j from root1 = %s, want node:root2", got)
	}
	sendKey(tea.KeyMsg{Type: tea.KeyDown})
	if got := curDesc(); got != "group:Perf" {
		t.Fatalf("after Down from root2 = %s, want group:Perf", got)
	}
	sendKey(tea.KeyMsg{Type: tea.KeyDown})
	if got := curDesc(); got != "node:perf1" {
		t.Fatalf("after Down from group:Perf = %s, want node:perf1", got)
	}
	// Clamped at bottom.
	sendKey(tea.KeyMsg{Type: tea.KeyDown})
	if got := curDesc(); got != "node:perf1" {
		t.Fatalf("after Down at bottom = %s, want node:perf1", got)
	}
	// Linear Up reaches group:Feat at index 0 and clamps.
	for i := 0; i < 4; i++ {
		sendKey(tea.KeyMsg{Type: tea.KeyUp})
	}
	if got := curDesc(); got != "group:Feat" {
		t.Fatalf("after Up to top = %s, want group:Feat", got)
	}
	sendKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
	if got := curDesc(); got != "group:Feat" {
		t.Fatalf("after k at top = %s, want group:Feat", got)
	}

	// Move down to root1, then first 'l' expands root1's subthreads (keeping cursor on root1; child1 stays collapsed).
	sendKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if got := curDesc(); got != "node:root1" {
		t.Fatalf("expected node:root1, got %s", got)
	}
	sendKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	if got := curDesc(); got != "node:root1" {
		t.Fatalf("after first l to expand root1 = %s, want node:root1", got)
	}
	if !m.expandedNodes["root1"] || m.expandedNodes["child1"] {
		t.Fatalf("expected only root1 expanded, got %+v", m.expandedNodes)
	}

	// Second 'l' enters first child (child1), then 'l' expands child1, then 'l' enters grand1.
	sendKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	if got := curDesc(); got != "node:child1" {
		t.Fatalf("after second l from root1 = %s, want node:child1", got)
	}
	sendKey(tea.KeyMsg{Type: tea.KeyRight})
	if got := curDesc(); got != "node:child1" || !m.expandedNodes["child1"] {
		t.Fatalf("after Right to expand child1 = %s, expanded=%v", got, m.expandedNodes["child1"])
	}
	sendKey(tea.KeyMsg{Type: tea.KeyRight})
	if got := curDesc(); got != "node:grand1" {
		t.Fatalf("after Right into grand1 = %s, want node:grand1", got)
	}

	// Linear Down from grand1 moves top-to-bottom through child2 -> root2 -> group:Perf -> node:perf1!
	sendKey(tea.KeyMsg{Type: tea.KeyDown})
	if got := curDesc(); got != "node:child2" {
		t.Fatalf("after Down from grand1 = %s, want node:child2", got)
	}
	sendKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if got := curDesc(); got != "node:root2" {
		t.Fatalf("after j from child2 = %s, want node:root2", got)
	}

	// Up returns to child2, then 'h' jumps to parent root1, then 'h' collapses root1, then 'h' jumps to group:Feat, then 'h' collapses group:Feat.
	sendKey(tea.KeyMsg{Type: tea.KeyUp})
	sendKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'h'}})
	if got := curDesc(); got != "node:root1" {
		t.Fatalf("after h from leaf child2 = %s, want node:root1", got)
	}
	sendKey(tea.KeyMsg{Type: tea.KeyLeft})
	if got := curDesc(); got != "node:root1" || m.expandedNodes["root1"] {
		t.Fatalf("after Left to collapse root1 = %s, expanded=%v", got, m.expandedNodes["root1"])
	}
	sendKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'h'}})
	if got := curDesc(); got != "group:Feat" {
		t.Fatalf("after h from collapsed root1 = %s, want group:Feat", got)
	}
	sendKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'h'}})
	if got := curDesc(); got != "group:Feat" || !m.collapsed["Feat"] {
		t.Fatalf("after h to collapse group:Feat = %s, collapsed=%v", got, m.collapsed["Feat"])
	}

	// Space toggles collapsed group open and toggles subthread node open/closed.
	sendKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	if m.collapsed["Feat"] {
		t.Fatal("expected Space to expand group:Feat")
	}
	sendKey(tea.KeyMsg{Type: tea.KeyDown})
	sendKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	if !m.expandedNodes["root1"] {
		t.Fatal("expected Space to expand root1 subthreads")
	}
	sendKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	if m.expandedNodes["root1"] {
		t.Fatal("expected second Space to collapse root1 subthreads")
	}

	// Explicit selection of a deeply nested node (e.g. after fork) auto-expands collapsed ancestors & group.
	m.collapsed["Feat"] = true
	delete(m.expandedNodes, "root1")
	delete(m.expandedNodes, "child1")
	m.rebuildRows("grand1")
	if got := curDesc(); got != "node:grand1" {
		t.Fatalf("after rebuildRows(grand1) = %s, want node:grand1", got)
	}
	if m.collapsed["Feat"] || !m.expandedNodes["root1"] || !m.expandedNodes["child1"] {
		t.Fatalf("expected rebuildRows(grand1) to expand Feat, root1, child1; collapsed=%v expanded=%v", m.collapsed, m.expandedNodes)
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

func TestGroupModePersistence(t *testing.T) {
	dir := t.TempDir()

	// Fresh TUI defaults to GroupByTag.
	m1 := New(Options{DataDir: dir})
	if m1.groupMode != GroupByTag {
		t.Fatalf("expected initial GroupByTag, got %v", m1.groupMode)
	}
	updated, _ := m1.Update(stateLoadedMsg{state: daemon.StateSnapshot{Nodes: sampleNodes()}})
	m1 = updated.(Model)

	// Toggle to Repo with 'g' and verify tui_prefs.json is written.
	updated, _ = m1.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'g'}})
	m1 = updated.(Model)
	if m1.groupMode != GroupByRepo {
		t.Fatalf("expected GroupByRepo after 'g', got %v", m1.groupMode)
	}
	prefsRaw, err := os.ReadFile(store.TUIPrefsPath(dir))
	if err != nil {
		t.Fatalf("expected tui_prefs.json to exist: %v", err)
	}
	if !strings.Contains(string(prefsRaw), `"repo"`) {
		t.Fatalf("expected repo in tui_prefs.json, got %s", string(prefsRaw))
	}

	// Reopening TUI restores GroupByRepo.
	m2 := New(Options{DataDir: dir})
	if m2.groupMode != GroupByRepo {
		t.Fatalf("expected reopened TUI to restore GroupByRepo, got %v", m2.groupMode)
	}
	updated, _ = m2.Update(stateLoadedMsg{state: daemon.StateSnapshot{Nodes: sampleNodes()}})
	m2 = updated.(Model)
	if len(m2.rows) == 0 || m2.rows[0].GroupKey != "FastGPT" {
		t.Fatalf("expected Repo grouping on reopen (FastGPT first), got %+v", m2.rows)
	}

	// Toggling back to Tag persists GroupByTag across reopen.
	updated, _ = m2.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'g'}})
	m2 = updated.(Model)
	if m2.groupMode != GroupByTag {
		t.Fatalf("expected GroupByTag after second 'g', got %v", m2.groupMode)
	}
	m3 := New(Options{DataDir: dir})
	if m3.groupMode != GroupByTag {
		t.Fatalf("expected reopened TUI to restore GroupByTag, got %v", m3.groupMode)
	}

	// Corrupt tui_prefs.json gracefully falls back to GroupByTag.
	if err := os.WriteFile(filepath.Join(dir, "tui_prefs.json"), []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	m4 := New(Options{DataDir: dir})
	if m4.groupMode != GroupByTag {
		t.Fatalf("expected fallback to GroupByTag on corrupt prefs, got %v", m4.groupMode)
	}
}

func TestArchiveConfirmShowsActiveChildCount(t *testing.T) {
	nodes := append(sampleNodes(),
		daemon.NodeView{
			Node: store.WorktreeNode{
				ID:       "wt_grandchild",
				ParentID: "wt_archived", // Active grandchild beneath an already-archived child.
				Name:     "Grandchild",
				RepoName: "FastGPT",
			},
		},
	)
	if got := activeDescendantCount(nodes, "wt_root1"); got != 2 {
		t.Fatalf("expected 2 active descendants (wt_child1 + wt_grandchild), got %d", got)
	}
	if got := activeDescendantCount(nodes, "wt_child1"); got != 0 {
		t.Fatalf("expected 0 active descendants for leaf wt_child1, got %d", got)
	}

	m := New(Options{DataDir: t.TempDir()})
	m.width = 100
	m.height = 30
	m.state = daemon.StateSnapshot{Nodes: nodes}

	// Parent with 2 active descendants shows cascade notice in modal.
	m.targetNode = nodes[0]
	m.modal = modalArchiveConfirm
	view := m.View()
	if !strings.Contains(view, "and 2 child worktrees?") || !strings.Contains(view, "archives 2 active child worktrees") {
		t.Fatalf("expected parent archive confirm modal to mention 2 child worktrees, got:\n%s", view)
	}

	// Leaf node shows standard single-node prompt.
	m.targetNode = nodes[1]
	viewLeaf := m.View()
	if strings.Contains(viewLeaf, "child worktree") {
		t.Fatalf("did not expect leaf archive confirm modal to mention child worktrees, got:\n%s", viewLeaf)
	}
}

func TestEditModalAndArchiveToggleAndSessionHide(t *testing.T) {
	nodes := sampleNodes()
	// Mark root1 as auto-titled so we verify editing only tag/preset does NOT flip renameChanged.
	nodes[0].Node.NameSource = store.NameSourceAuto

	em := initEditModal(nodes[0], []string{"agy", "claude", "shell"}, "agy")
	// Move to Tag (focus=1), type suffix, move to Preset (focus=2), cycle right to claude, hit Enter.
	em.update(tea.KeyMsg{Type: tea.KeyTab})
	if em.focus != 1 {
		t.Fatalf("expected focus=1 (Tag), got %d", em.focus)
	}
	em.tagInput.SetValue("Perf")
	em.update(tea.KeyMsg{Type: tea.KeyTab})
	if em.focus != 2 {
		t.Fatalf("expected focus=2 (Preset), got %d", em.focus)
	}
	em.update(tea.KeyMsg{Type: tea.KeyRight})
	saveAct, _ := em.update(tea.KeyMsg{Type: tea.KeyEnter})
	if saveAct.kind != editActionSave || saveAct.renameChanged || !saveAct.tagChanged || saveAct.newTag != "Perf" || !saveAct.presetChanged || saveAct.newPreset != "claude" {
		t.Fatalf("unexpected save action when editing tag+preset only: %+v", saveAct)
	}

	// Clearing Name requests auto-title restoration.
	emAuto := initEditModal(nodes[0], []string{"agy", "claude"}, "agy")
	emAuto.nameInput.SetValue("")
	autoAct, _ := emAuto.update(tea.KeyMsg{Type: tea.KeyEnter})
	if autoAct.kind != editActionSave || !autoAct.renameChanged || !autoAct.autoName {
		t.Fatalf("expected clearing Name to set renameChanged+autoName, got %+v", autoAct)
	}

	// Archived node only exposes Name and Tag (maxFocus=1).
	archivedNode := nodes[4]
	emArch := initEditModal(archivedNode, []string{"agy", "claude"}, "agy")
	if emArch.maxFocus() != 1 {
		t.Fatalf("expected archived node edit modal maxFocus=1, got %d", emArch.maxFocus())
	}

	// 'a' toggles archive/unarchive: on archived node triggers unarchive directly (busy=true, no confirm modal).
	m := New(Options{})
	m.width = 120
	m.height = 34
	updated, _ := m.Update(stateLoadedMsg{
		state: daemon.StateSnapshot{
			DefaultPreset: "agy",
			Presets:       config.DefaultConfig().Presets,
			PresetOrder:   []string{"agy", "claude", "shell"},
			Nodes:         nodes,
		},
	})
	m = updated.(Model)
	// Show archived, expand wt_root1, move to wt_archived, press 'a'.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'H'}})
	m = updated.(Model)
	m.expandedNodes["wt_root1"] = true
	m.rebuildRows("wt_archived")
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	m = updated.(Model)
	if !m.busy || !strings.Contains(m.busyLabel, "Unarchiving") || m.modal != modalNone {
		t.Fatalf("expected 'a' on archived node to start unarchiving directly, got busy=%v label=%q modal=%v", m.busy, m.busyLabel, m.modal)
	}

	// Resume modal: 'd' hides selected session, 'C' requires double-press confirmation, Esc cancels confirm first.
	sessions := []store.AgentSession{
		{ID: "s1", Agent: "omp", Title: "First"},
		{ID: "s2", Agent: "claude", Title: "Second"},
	}
	rm := initResumeModal(nodes[0], sessions, "omp", false)
	hideAct := rm.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	if hideAct.kind != resumeActionHide || hideAct.sessionID != "s1" || hideAct.agent != "omp" {
		t.Fatalf("expected resumeActionHide for s1, got %+v", hideAct)
	}
	// First 'C' arms confirmClear, Esc disarms without closing.
	armAct := rm.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'C'}})
	if armAct.kind != resumeActionNone || !rm.confirmClear {
		t.Fatalf("expected first 'C' to arm confirmClear, got act=%+v confirm=%v", armAct, rm.confirmClear)
	}
	if !strings.Contains(rm.view(), "Press C again") {
		t.Fatalf("expected clear confirmation hint in resume modal view:\n%s", rm.view())
	}
	cancelConfirm := rm.update(tea.KeyMsg{Type: tea.KeyEsc})
	if cancelConfirm.kind != resumeActionNone || rm.confirmClear {
		t.Fatalf("expected Esc to cancel confirmClear without closing, got act=%+v confirm=%v", cancelConfirm, rm.confirmClear)
	}
	// Double 'C' emits resumeActionClearAll.
	rm.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'C'}})
	clearAct := rm.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'C'}})
	if clearAct.kind != resumeActionClearAll {
		t.Fatalf("expected second 'C' to emit resumeActionClearAll, got %+v", clearAct)
	}
	// setSessions clamps cursor onto "[+] Start new session" when list shrinks to empty.
	rm.cursor = 1
	rm.setSessions(nil)
	if rm.cursor != 0 {
		t.Fatalf("expected cursor clamped to 0 when sessions cleared, got %d", rm.cursor)
	}
}

func TestHerdrPopupToggleQuitAndLabels(t *testing.T) {
	m := New(Options{
		DataDir:       t.TempDir(),
		CloseOnSelect: true,
		ToggleTUIKey:  `Ctrl \`,
	})
	m.width = 110
	m.height = 34
	updated, _ := m.Update(stateLoadedMsg{
		state: daemon.StateSnapshot{
			MuxName: "herdr",
			Nodes:   sampleNodes(),
		},
	})
	m = updated.(Model)

	// Active worktree detail renders Herdr workspace badge rather than Zellij tab.
	view := m.View()
	if !strings.Contains(view, "herdr workspace active") {
		t.Fatalf("expected 'herdr workspace active' in detail view, got:\n%s", view)
	}

	// Help modal shows Herdr tips when mux is herdr.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	m = updated.(Model)
	helpView := m.View()
	if !strings.Contains(helpView, "Herdr") || !strings.Contains(helpView, "1 worktree = 1 Herdr workspace") {
		t.Fatalf("expected Herdr section in help modal, got:\n%s", helpView)
	}

	// Pressing Ctrl+\ (matching ToggleTUIKey) quits cleanly even while a modal is open.
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlBackslash})
	if cmd == nil {
		t.Fatal("expected tea.Quit command on ToggleTUIKey press")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatalf("expected tea.QuitMsg on Ctrl+\\, got %T", cmd())
	}

	// Herdr.app backend renders space badge and Herdr.app help section.
	mApp := New(Options{DataDir: t.TempDir()})
	mApp.width = 110
	mApp.height = 34
	updated, _ = mApp.Update(stateLoadedMsg{
		state: daemon.StateSnapshot{
			MuxName: "herdr-app",
			Nodes:   sampleNodes(),
		},
	})
	mApp = updated.(Model)
	if v := mApp.View(); !strings.Contains(v, "herdr-app space active") {
		t.Fatalf("expected 'herdr-app space active' in detail view, got:\n%s", v)
	}
	updated, _ = mApp.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	mApp = updated.(Model)
	if hv := mApp.View(); !strings.Contains(hv, "Herdr.app") || !strings.Contains(hv, "1 worktree = 1 Herdr.app space") {
		t.Fatalf("expected Herdr.app section in help modal, got:\n%s", hv)
	}
}
