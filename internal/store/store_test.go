package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStoreCRUDAndPersistence(t *testing.T) {
	dir := t.TempDir()
	if sp := SocketPath(dir); len(sp) >= 104 {
		t.Fatalf("socket path too long for macOS: %d (%s)", len(sp), sp)
	}

	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	root, err := s.Upsert(WorktreeNode{
		Name:        "OAuth Auth",
		RepoName:    "FastGPT",
		RepoPath:    "/Volumes/Code/FastGPT",
		Tag:         "Feat",
		ThreadID:    "thread_root_1",
		WorktreeRef: "uuid-1#t=1.1",
		TabName:     "FastGPT/OAuth Auth",
		Preset:      "agy",
	})
	if err != nil {
		t.Fatalf("Upsert root failed: %v", err)
	}
	if root.ID == "" || root.OwnerID == "" {
		t.Fatalf("expected generated ID and OwnerID, got %+v", root)
	}

	child, err := s.Upsert(WorktreeNode{
		ParentID:    root.ID,
		Name:        "Spike PKCE",
		RepoName:    "FastGPT",
		RepoPath:    "/Volumes/Code/FastGPT",
		Tag:         "Feat",
		ThreadID:    "thread_child_1",
		WorktreeRef: "uuid-1#t=1.2",
		TabName:     "FastGPT/Spike PKCE",
		Preset:      "agy",
	})
	if err != nil {
		t.Fatalf("Upsert child failed: %v", err)
	}

	// Reopen from disk.
	s2, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen failed: %v", err)
	}
	all := s2.List(true)
	if len(all) != 2 {
		t.Fatalf("expected 2 nodes, got %d", len(all))
	}
	if got, ok := s2.Get("thread_child_1"); !ok || got.ID != child.ID {
		t.Fatalf("lookup by thread ID failed: %+v %v", got, ok)
	}
	if got, ok := s2.Get("oauth auth"); !ok || got.ID != root.ID {
		t.Fatalf("case-insensitive lookup by name failed: %+v %v", got, ok)
	}

	if _, err := s2.SetArchived(child.ID, true); err != nil {
		t.Fatalf("SetArchived failed: %v", err)
	}
	active := s2.List(false)
	if len(active) != 1 || active[0].ID != root.ID {
		t.Fatalf("expected only root active, got %+v", active)
	}
	if kids := s2.ChildrenOf(root.ID, false); len(kids) != 0 {
		t.Fatalf("expected 0 active children, got %d", len(kids))
	}
	if kids := s2.ChildrenOf(root.ID, true); len(kids) != 1 {
		t.Fatalf("expected 1 total child, got %d", len(kids))
	}
}

func TestWorktreeNodeMultiRepoHelpers(t *testing.T) {
	// Legacy single-repo node without Worktrees slice.
	legacy := WorktreeNode{
		RepoName:    "FastGPT",
		RepoPath:    "/Volumes/Code/FastGPT",
		WorktreeRef: "uuid-1#t=1.1",
		MountDir:    "/tmp/m1/FastGPT",
	}
	if wts := legacy.EffectiveWorktrees(); len(wts) != 1 || wts[0].RepoName != "FastGPT" || wts[0].MountDir != "/tmp/m1/FastGPT" {
		t.Fatalf("unexpected legacy EffectiveWorktrees: %+v", wts)
	}
	if legacy.RepoSummary() != "FastGPT" {
		t.Fatalf("unexpected legacy RepoSummary: %q", legacy.RepoSummary())
	}
	if extras := legacy.ExtraMountDirs(); len(extras) != 0 {
		t.Fatalf("expected no extra mount dirs for legacy node, got %+v", extras)
	}

	// Multi-repo node.
	multi := WorktreeNode{
		RepoName: "agy-delta",
		RepoPath: "/Volumes/Code/agy-delta",
		Worktrees: []AttachedWorktree{
			{RepoName: "agy-delta", WorktreeRef: "uuid-a#t=1.1", MountDir: "/tmp/a/agy-delta"},
			{RepoName: "delta-mux", RepoPath: "/Volumes/Code/delta-mux", WorktreeRef: "uuid-b#t=1.2", MountDir: "/tmp/b/delta-mux"},
			{RepoName: "FastGPT", RepoPath: "/Volumes/Code/FastGPT", WorktreeRef: "uuid-c#t=1.3", MountDir: "/tmp/c/FastGPT"},
		},
	}
	multi.SyncPrimaryFromWorktrees()
	if multi.WorktreeRef != "uuid-a#t=1.1" || multi.MountDir != "/tmp/a/agy-delta" || multi.Worktrees[0].RepoPath != "/Volumes/Code/agy-delta" {
		t.Fatalf("SyncPrimaryFromWorktrees failed: %+v", multi)
	}
	if got := multi.RepoSummary(); got != "agy-delta + delta-mux +1" {
		t.Fatalf("RepoSummary = %q, want %q", got, "agy-delta + delta-mux +1")
	}
	if dirs := multi.AllMountDirs(); len(dirs) != 3 || dirs[0] != "/tmp/a/agy-delta" || dirs[1] != "/tmp/b/delta-mux" {
		t.Fatalf("AllMountDirs = %+v", dirs)
	}
	if extras := multi.ExtraMountDirs(); len(extras) != 2 || extras[0] != "/tmp/b/delta-mux" || extras[1] != "/tmp/c/FastGPT" {
		t.Fatalf("ExtraMountDirs = %+v", extras)
	}

	// Two-repo summary.
	two := WorktreeNode{
		Worktrees: multi.Worktrees[:2],
	}
	if got := two.RepoSummary(); got != "agy-delta + delta-mux" {
		t.Fatalf("2-repo RepoSummary = %q", got)
	}
}

func TestLoadNodesReadOnlyAndFindNode(t *testing.T) {
	missingDir := filepath.Join(t.TempDir(), "nonexistent-data-dir")
	nodes, err := LoadNodesReadOnly(missingDir)
	if err != nil {
		t.Fatalf("LoadNodesReadOnly on missing dir failed: %v", err)
	}
	if len(nodes) != 0 {
		t.Fatalf("expected 0 nodes for missing dir, got %d", len(nodes))
	}
	if _, statErr := os.Stat(missingDir); !os.IsNotExist(statErr) {
		t.Fatalf("LoadNodesReadOnly must not create missing directory, stat err=%v", statErr)
	}

	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	archivedOld, err := s.Upsert(WorktreeNode{
		ID:       "wt_old",
		Name:     "oauth-pkce",
		ThreadID: "th_old",
		TabName:  "repo/oauth-pkce-old",
		Archived: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	activeNew, err := s.Upsert(WorktreeNode{
		ID:       "wt_new",
		Name:     "OAuth-PKCE",
		ThreadID: "th_new",
		TabName:  "repo/OAuth-PKCE",
		Archived: false,
	})
	if err != nil {
		t.Fatal(err)
	}

	loaded, err := LoadNodesReadOnly(dir)
	if err != nil {
		t.Fatalf("LoadNodesReadOnly failed: %v", err)
	}
	if len(loaded) != 2 {
		t.Fatalf("expected 2 loaded nodes, got %d", len(loaded))
	}

	if got, ok := FindNode(loaded, archivedOld.ID); !ok || got.ID != archivedOld.ID {
		t.Fatalf("FindNode by ID failed: %+v %v", got, ok)
	}
	if got, ok := FindNode(loaded, "th_new"); !ok || got.ID != activeNew.ID {
		t.Fatalf("FindNode by ThreadID failed: %+v %v", got, ok)
	}
	if got, ok := FindNode(loaded, "repo/oauth-pkce-old"); !ok || got.ID != archivedOld.ID {
		t.Fatalf("FindNode by TabName failed: %+v %v", got, ok)
	}
	if got, ok := FindNode(loaded, "oauth-pkce"); !ok || got.ID != activeNew.ID {
		t.Fatalf("FindNode by case-insensitive Name should prefer non-archived node, got: %+v %v", got, ok)
	}
	if _, ok := FindNode(loaded, "   "); ok {
		t.Fatal("expected empty ref lookup to fail")
	}
}
