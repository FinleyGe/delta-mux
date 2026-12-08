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
}
