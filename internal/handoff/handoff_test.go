package handoff

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/FinleyGe/delta-mux/internal/store"
)

func TestGenerateAndConflictPrompt(t *testing.T) {
	dir := t.TempDir()
	parent := store.WorktreeNode{
		ID:       "wt_parent",
		Name:     "OAuth Auth",
		RepoName: "FastGPT",
		ThreadID: "th_parent",
	}
	child := store.WorktreeNode{
		ID:          "wt_child",
		ParentID:    "wt_parent",
		Name:        "Spike PKCE",
		RepoName:    "FastGPT",
		ThreadID:    "th_child",
		WorktreeRef: "uuid#t=1.2",
		MountDir:    "/tmp/mount/FastGPT",
	}

	path, err := Generate(context.Background(), GenerateOptions{
		HandoffDir: filepath.Join(dir, "handoffs"),
		Parent:     parent,
		Child:      child,
		Prompt:     "Implement PKCE code_verifier generation and unit tests.",
	})
	if err != nil {
		t.Fatalf("Generate failed: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, "Spike PKCE") || !strings.Contains(text, "PKCE code_verifier") {
		t.Fatalf("unexpected handoff content:\n%s", text)
	}

	cp := BuildConflictPrompt(child, parent, []string{"pkg/auth/pkce.go", "pkg/auth/handler.go"})
	if !strings.Contains(cp, "`pkg/auth/pkce.go`") || !strings.Contains(cp, "<<<<<<<") {
		t.Fatalf("unexpected conflict prompt:\n%s", cp)
	}

	// Multi-repo handoff lists all attached worktrees.
	multiChild := child
	multiChild.ID = "wt_child_multi"
	multiChild.Worktrees = []store.AttachedWorktree{
		{RepoName: "agy-delta", WorktreeRef: "u1#t=1.2", MountDir: "/tmp/m1/agy-delta"},
		{RepoName: "delta-mux", WorktreeRef: "u2#t=1.3", MountDir: "/tmp/m2/delta-mux"},
	}
	mPath, err := Generate(context.Background(), GenerateOptions{
		HandoffDir: filepath.Join(dir, "handoffs"),
		Parent:     parent,
		Child:      multiChild,
		Prompt:     "Cross-repo sync",
	})
	if err != nil {
		t.Fatalf("multi Generate failed: %v", err)
	}
	mRaw, err := os.ReadFile(mPath)
	if err != nil {
		t.Fatal(err)
	}
	mText := string(mRaw)
	if !strings.Contains(mText, "agy-delta + delta-mux") || !strings.Contains(mText, "/tmp/m2/delta-mux") {
		t.Fatalf("expected both repos in multi-repo handoff:\n%s", mText)
	}
}
