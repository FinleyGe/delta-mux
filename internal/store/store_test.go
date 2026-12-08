package store

import (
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
