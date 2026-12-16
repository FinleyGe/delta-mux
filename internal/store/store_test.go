package store

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"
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

func TestRecordSessionPersistenceAndOrdering(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	node, err := s.Upsert(WorktreeNode{
		Name:     "Resume Test",
		RepoName: "delta-mux",
		ThreadID: "th_resume_1",
		MountDir: "/tmp/mnt/delta-mux",
	})
	if err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	t1 := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(5 * time.Minute)
	t3 := t1.Add(10 * time.Minute)

	if _, err := s.RecordSession(node.ID, AgentSession{
		ID:        "sess-1",
		Agent:     "AGY",
		Title:     "First chat",
		MountDir:  "/tmp/mnt/delta-mux/",
		CreatedAt: t1,
		UpdatedAt: t1,
	}); err != nil {
		t.Fatalf("RecordSession 1: %v", err)
	}
	if _, err := s.RecordSession(node.ThreadID, AgentSession{
		ID:        "sess-2",
		Agent:     "claude",
		Title:     "Second chat",
		MountDir:  "/tmp/mnt/delta-mux",
		CreatedAt: t2,
		UpdatedAt: t2,
	}); err != nil {
		t.Fatalf("RecordSession 2: %v", err)
	}
	// Touch sess-1 with newer timestamp and empty title -> should preserve existing title & earliest CreatedAt.
	updated, err := s.RecordSession(node.ID, AgentSession{
		ID:        "sess-1",
		Agent:     "agy",
		UpdatedAt: t3,
	})
	if err != nil {
		t.Fatalf("RecordSession touch: %v", err)
	}
	if len(updated.Sessions) != 2 {
		t.Fatalf("expected 2 deduplicated sessions, got %+v", updated.Sessions)
	}
	if updated.Sessions[0].ID != "sess-1" || updated.Sessions[0].Title != "First chat" || !updated.Sessions[0].CreatedAt.Equal(t1) || !updated.Sessions[0].UpdatedAt.Equal(t3) {
		t.Fatalf("unexpected top session after touch: %+v", updated.Sessions[0])
	}
	if updated.Sessions[0].MountDir != "/tmp/mnt/delta-mux" {
		t.Fatalf("expected cleaned MountDir, got %q", updated.Sessions[0].MountDir)
	}

	// Verify persistence round-trip.
	s2, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got, ok := s2.Get(node.ID)
	if !ok || len(got.Sessions) != 2 || got.Sessions[0].ID != "sess-1" {
		t.Fatalf("persisted sessions mismatch: %+v", got.Sessions)
	}

	// Verify trimming cap.
	var capNode WorktreeNode
	for i := 0; i < 40; i++ {
		capNode.RecordSession(AgentSession{
			ID:        fmt.Sprintf("s-%02d", i),
			Agent:     "codex",
			UpdatedAt: t1.Add(time.Duration(i) * time.Minute),
		}, 10)
	}
	if len(capNode.Sessions) != 10 || capNode.Sessions[0].ID != "s-39" || capNode.Sessions[9].ID != "s-30" {
		t.Fatalf("unexpected capped sessions: len=%d first=%v last=%v", len(capNode.Sessions), capNode.Sessions[0].ID, capNode.Sessions[len(capNode.Sessions)-1].ID)
	}

	// Verify logical session hiding filters both recorded and discovered sessions and persists across reopen.
	updatedAfterHide, hiddenCount, err := s2.HideSessions(node.ID, []AgentSession{
		{ID: "sess-1", Agent: "agy"},
		{ID: "disc-9", Agent: "omp"},
	})
	if err != nil {
		t.Fatalf("HideSessions failed: %v", err)
	}
	if hiddenCount != 2 {
		t.Fatalf("expected 2 hidden sessions, got %d", hiddenCount)
	}
	if len(updatedAfterHide.Sessions) != 1 || updatedAfterHide.Sessions[0].ID != "sess-2" {
		t.Fatalf("expected sess-1 removed from recorded Sessions, got %+v", updatedAfterHide.Sessions)
	}
	filtered := updatedAfterHide.FilterHiddenSessions([]AgentSession{
		{ID: "sess-1", Agent: "agy"},
		{ID: "sess-2", Agent: "claude"},
		{ID: "disc-9", Agent: "omp"},
	})
	if len(filtered) != 1 || filtered[0].ID != "sess-2" {
		t.Fatalf("expected only sess-2 visible after FilterHiddenSessions, got %+v", filtered)
	}

	// Recording a previously hidden session explicitly un-hides it.
	unhidden, err := s2.RecordSession(node.ID, AgentSession{ID: "disc-9", Agent: "omp", Title: "Back"})
	if err != nil {
		t.Fatalf("RecordSession unhide failed: %v", err)
	}
	filtered2 := unhidden.FilterHiddenSessions([]AgentSession{
		{ID: "sess-1", Agent: "agy"},
		{ID: "disc-9", Agent: "omp"},
	})
	if len(filtered2) != 1 || filtered2[0].ID != "disc-9" {
		t.Fatalf("expected disc-9 un-hidden after RecordSession, got %+v", filtered2)
	}
}

func TestNewUUIDv4(t *testing.T) {
	re := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	u1 := NewUUIDv4()
	u2 := NewUUIDv4()
	if !re.MatchString(u1) || !re.MatchString(u2) {
		t.Fatalf("invalid UUIDv4 format: %q / %q", u1, u2)
	}
	if u1 == u2 {
		t.Fatalf("expected unique UUIDs, got duplicate %q", u1)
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
