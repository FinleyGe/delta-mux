package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/FinleyGe/delta-mux/internal/config"
	"github.com/FinleyGe/delta-mux/internal/store"
)

func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() {
		os.Stdout = oldStdout
	}()

	runErr := fn()
	_ = w.Close()

	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	_ = r.Close()
	return buf.String(), runErr
}

func TestRunCompletionAndCompleteCommands(t *testing.T) {
	for _, sh := range []string{"zsh", "bash", "fish"} {
		out, err := captureStdout(t, func() error {
			return run([]string{"completion", sh})
		})
		if err != nil {
			t.Fatalf("completion %s failed: %v", sh, err)
		}
		if strings.TrimSpace(out) == "" {
			t.Fatalf("completion %s returned empty script", sh)
		}
	}

	if out, err := captureStdout(t, func() error {
		return run([]string{"completion", "--help"})
	}); err != nil || !strings.Contains(out, "delta-mux completion <zsh|bash|fish>") {
		t.Fatalf("completion --help unexpected: out=%q err=%v", out, err)
	}

	if _, err := captureStdout(t, func() error {
		return run([]string{"completion", "tcsh"})
	}); err == nil {
		t.Fatal("expected error for unsupported shell tcsh")
	}

	dataDir := t.TempDir()
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	if err := config.WriteDefault(cfgPath, true); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	root, err := st.Upsert(store.WorktreeNode{
		ID:        "wt_parent",
		Name:      "parent-feat",
		RepoName:  "my-api",
		AutoMount: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Upsert(store.WorktreeNode{
		ID:        "wt_child1",
		ParentID:  root.ID,
		Name:      "child-fix",
		RepoName:  "my-api",
		Tag:       "Feat",
		AutoMount: true,
	}); err != nil {
		t.Fatal(err)
	}

	t.Setenv("DELTA_MUX_DATA_DIR", dataDir)
	t.Setenv("DELTA_MUX_CONFIG", cfgPath)

	withDesc, err := captureStdout(t, func() error {
		return run([]string{"__complete", "merge", ""})
	})
	if err != nil {
		t.Fatalf("__complete merge failed: %v", err)
	}
	wantWithDesc := "wt_child1\tchild-fix -> parent-feat [my-api] (Feat)\n:36\n"
	if withDesc != wantWithDesc {
		t.Fatalf("__complete merge = %q, want %q", withDesc, wantWithDesc)
	}

	noDesc, err := captureStdout(t, func() error {
		return run([]string{"__completeNoDesc", "merge", ""})
	})
	if err != nil {
		t.Fatalf("__completeNoDesc merge failed: %v", err)
	}
	wantNoDesc := "wt_child1\n:36\n"
	if noDesc != wantNoDesc {
		t.Fatalf("__completeNoDesc merge = %q, want %q", noDesc, wantNoDesc)
	}
}
