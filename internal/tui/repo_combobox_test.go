package tui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/FinleyGe/delta-mux/internal/config"
	"github.com/FinleyGe/delta-mux/internal/daemon"
	"github.com/FinleyGe/delta-mux/internal/store"
)

func TestRepoComboboxPristineTypeFilterAndSelect(t *testing.T) {
	repos := []daemon.RepoSuggestion{
		{Name: "agy-delta", Path: "/Volumes/Code/agy-delta", DefaultTag: "Core", DefaultPreset: "agy"},
		{Name: "delta-mux", Path: "/Volumes/Code/delta-mux", DefaultTag: "Mux", DefaultPreset: "omp"},
		{Name: "FastGPT", Path: "/Volumes/Code/FastGPT", DefaultTag: "App", DefaultPreset: "claude"},
	}

	cb := newRepoCombobox(repos, "/path/to/repo", 48, true)
	cb.Focus()
	if cb.Value() != "/Volumes/Code/agy-delta" || !cb.pristine {
		t.Fatalf("expected pristine prefill of first repo, got value=%q pristine=%v", cb.Value(), cb.pristine)
	}

	// First printable character replaces pristine default and opens dropdown.
	for _, r := range "fast" {
		act, _, _ := cb.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		if act != comboboxNone {
			t.Fatalf("unexpected action while typing: %v", act)
		}
	}
	if cb.Value() != "fast" || !cb.IsOpen() {
		t.Fatalf("expected value=fast and open=true, got value=%q open=%v", cb.Value(), cb.IsOpen())
	}
	if len(cb.candidates) != 1 || cb.candidates[0].Name != "FastGPT" {
		t.Fatalf("expected FastGPT as sole candidate, got %+v", cb.candidates)
	}

	// Enter confirms candidate and closes dropdown without submitting the modal.
	act, picked, _ := cb.update(tea.KeyMsg{Type: tea.KeyEnter})
	if act != comboboxNone || cb.IsOpen() {
		t.Fatalf("expected Enter in open dropdown to confirm & close, got act=%v open=%v", act, cb.IsOpen())
	}
	if cb.Value() != "/Volumes/Code/FastGPT" || picked == nil || picked.DefaultPreset != "claude" {
		t.Fatalf("expected FastGPT picked, got value=%q picked=%+v", cb.Value(), picked)
	}

	// Second Enter (dropdown closed) submits.
	act, _, _ = cb.update(tea.KeyMsg{Type: tea.KeyEnter})
	if act != comboboxSubmit {
		t.Fatalf("expected comboboxSubmit on Enter when closed, got %v", act)
	}
}

func TestRepoComboboxTabCompletionAndFilesystemDrilldown(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "workspace")
	repoA := filepath.Join(ws, "alpha-app")
	repoB := filepath.Join(ws, "alpha-cli")
	plainDir := filepath.Join(ws, "beta-dir")
	for _, d := range []string{filepath.Join(repoA, ".git"), filepath.Join(repoB, ".git"), plainDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	cb := newRepoCombobox(nil, "/path/to/repo", 48, false)
	cb.Focus()
	cb.SetValue(filepath.Join(ws, "al"))

	// Tab completes longest common prefix "alpha-" and opens candidate list.
	cb.update(tea.KeyMsg{Type: tea.KeyTab})
	wantLCP := filepath.Join(ws, "alpha-")
	if cb.Value() != wantLCP || !cb.IsOpen() {
		t.Fatalf("expected LCP %q and open=true, got value=%q open=%v", wantLCP, cb.Value(), cb.IsOpen())
	}
	if len(cb.candidates) != 2 || cb.candidates[0].Kind != repoCandGitDir {
		t.Fatalf("expected 2 git dir candidates, got %+v", cb.candidates)
	}

	// Second Tab accepts first candidate (alpha-app) and closes since it's a git repo.
	cb.update(tea.KeyMsg{Type: tea.KeyTab})
	if cb.Value() != repoA || cb.IsOpen() {
		t.Fatalf("expected %q accepted & closed, got value=%q open=%v", repoA, cb.Value(), cb.IsOpen())
	}

	// Plain directory drilldown: Tab appends trailing slash and stays open.
	cb.SetValue(filepath.Join(ws, "bet"))
	cb.update(tea.KeyMsg{Type: tea.KeyTab})
	wantDir := plainDir + string(filepath.Separator)
	if cb.Value() != wantDir || !cb.IsOpen() {
		t.Fatalf("expected plain dir drilldown %q with open=true, got value=%q open=%v", wantDir, cb.Value(), cb.IsOpen())
	}
}

func TestLastCreatedRepoPersistedAsDefault(t *testing.T) {
	dataDir := t.TempDir()
	manualDir := t.TempDir()

	repos := []daemon.RepoSuggestion{
		{Name: "agy-delta", Path: "/Volumes/Code/agy-delta", DefaultTag: "Core", DefaultPreset: "agy"},
		{Name: "delta-mux", Path: "/Volumes/Code/delta-mux", DefaultTag: "Mux", DefaultPreset: "omp"},
	}

	m := New(Options{DataDir: dataDir})
	m.state = daemon.StateSnapshot{
		DefaultPreset: "agy",
		Presets:       config.DefaultConfig().Presets,
		PresetOrder:   []string{"agy", "claude", "omp", "shell"},
		Repos:         repos,
	}

	// Simulate successful worktree creation on delta-mux.
	updated, _ := m.Update(actionDoneMsg{
		toast:           "Created",
		createdRepoPath: "/Volumes/Code/delta-mux",
	})
	m = updated.(Model)

	// Reload a fresh Model from the same dataDir: delta-mux must be the default in New modal.
	m2 := New(Options{DataDir: dataDir})
	updated, _ = m2.Update(stateLoadedMsg{state: m.state})
	m2 = updated.(Model)
	updated, _ = m2.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	m2 = updated.(Model)
	if m2.modal != modalNew {
		t.Fatalf("expected modalNew, got %v", m2.modal)
	}
	if m2.newModal.repoBox.Value() != "/Volumes/Code/delta-mux" {
		t.Fatalf("expected last-created repo /Volumes/Code/delta-mux as default, got %q", m2.newModal.repoBox.Value())
	}
	if m2.newModal.presets[m2.newModal.presetIdx] != "omp" {
		t.Fatalf("expected default preset omp from delta-mux, got %q", m2.newModal.presets[m2.newModal.presetIdx])
	}

	// Manually-typed repo path (not in state.Repos) should also be remembered and injected at top.
	updated, _ = m2.Update(actionDoneMsg{
		toast:           "Created",
		createdRepoPath: manualDir,
	})
	m2 = updated.(Model)
	merged := m2.mergedRepoSuggestions()
	if len(merged) == 0 || merged[0].Path != filepath.Clean(manualDir) {
		t.Fatalf("expected manual repo %q promoted to index 0, got %+v", manualDir, merged)
	}

	// Fallback when prefs has no recent repos: most recently created root node's repo wins.
	freshDir := t.TempDir()
	m3 := New(Options{DataDir: freshDir})
	t0 := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	m3.state = daemon.StateSnapshot{
		Repos: repos,
		Nodes: []daemon.NodeView{
			{Node: store.WorktreeNode{ID: "n1", RepoPath: "/Volumes/Code/agy-delta", CreatedAt: t0}},
			{Node: store.WorktreeNode{ID: "n2", RepoPath: "/Volumes/Code/delta-mux", CreatedAt: t0.Add(time.Hour)}},
		},
	}
	mergedFallback := m3.mergedRepoSuggestions()
	if len(mergedFallback) == 0 || mergedFallback[0].Path != "/Volumes/Code/delta-mux" {
		t.Fatalf("expected most recently created root node repo /Volumes/Code/delta-mux, got %+v", mergedFallback)
	}
}

func TestResolveInitialNodeIDSkipsStaleTabID(t *testing.T) {
	m := New(Options{
		CurrentTabID:   "5",
		CurrentTabName: "delta-mux/current-work",
	})
	m.state = daemon.StateSnapshot{
		Nodes: []daemon.NodeView{
			{
				Node:    store.WorktreeNode{ID: "wt_stale", Name: "Old Session", TabID: "5", TabName: "other/old"},
				TabOpen: false,
			},
			{
				Node:    store.WorktreeNode{ID: "wt_live", Name: "Current Work", TabID: "5", TabName: "delta-mux/current-work"},
				TabOpen: true,
			},
		},
	}
	if got := m.resolveInitialNodeID(); got != "wt_live" {
		t.Fatalf("expected wt_live, got %q", got)
	}
}
