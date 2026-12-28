package daemon

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/FinleyGe/delta-mux/internal/config"
	"github.com/FinleyGe/delta-mux/internal/delta"
	"github.com/FinleyGe/delta-mux/internal/mux"
	"github.com/FinleyGe/delta-mux/internal/sessions"
	"github.com/FinleyGe/delta-mux/internal/store"
)

type fakeMux struct {
	mu          sync.Mutex
	tabs        map[string]string
	closed      []string
	lastSpec    mux.TabSpec
	openedPanes []mux.PaneSpec
}

func newFakeMux() *fakeMux {
	return &fakeMux{tabs: make(map[string]string)}
}

func (f *fakeMux) Name() string     { return "fake" }
func (f *fakeMux) Available() error { return nil }
func (f *fakeMux) EnsureTab(_ context.Context, spec mux.TabSpec) (mux.TabHandle, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	copied := spec
	if spec.Env != nil {
		copied.Env = make(map[string]string, len(spec.Env))
		for k, v := range spec.Env {
			copied.Env[k] = v
		}
	}
	f.lastSpec = copied
	id := "tab-" + spec.NodeID
	f.tabs[spec.TabName] = id
	return mux.TabHandle{Name: spec.TabName, ID: id}, nil
}
func (f *fakeMux) lastTabSpec() mux.TabSpec {
	f.mu.Lock()
	defer f.mu.Unlock()
	copied := f.lastSpec
	if f.lastSpec.Env != nil {
		copied.Env = make(map[string]string, len(f.lastSpec.Env))
		for k, v := range f.lastSpec.Env {
			copied.Env[k] = v
		}
	}
	return copied
}
func (f *fakeMux) OpenPane(_ context.Context, spec mux.PaneSpec) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	copied := spec
	if spec.Env != nil {
		copied.Env = make(map[string]string, len(spec.Env))
		for k, v := range spec.Env {
			copied.Env[k] = v
		}
	}
	f.openedPanes = append(f.openedPanes, copied)
	return nil
}
func (f *fakeMux) getOpenedPanes() []mux.PaneSpec {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]mux.PaneSpec, len(f.openedPanes))
	copy(out, f.openedPanes)
	return out
}
func (f *fakeMux) FocusTab(_ context.Context, _ mux.TabHandle) error { return nil }
func (f *fakeMux) RenameTab(_ context.Context, h mux.TabHandle, newName string) (mux.TabHandle, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := h.ID
	if existingID, ok := f.tabs[h.Name]; ok {
		delete(f.tabs, h.Name)
		if id == "" {
			id = existingID
		}
		f.tabs[newName] = id
	}
	return mux.TabHandle{Name: newName, ID: id}, nil
}
func (f *fakeMux) CloseTab(_ context.Context, h mux.TabHandle) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.tabs, h.Name)
	f.closed = append(f.closed, h.Name)
	return nil
}
func (f *fakeMux) ListTabs(_ context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.tabs))
	for name := range f.tabs {
		out = append(out, name)
	}
	return out, nil
}

func writeFakeDaemonDelta(t *testing.T, mountRoot string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "delta")
	repoMount := filepath.Join(mountRoot, "FastGPT")
	if err := os.MkdirAll(repoMount, 0o755); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
set -eu
if [ "$1" = "open" ]; then
  exit 0
fi
if [ "$1" = "--json" ]; then
  shift
fi
case "$1 $2" in
  "org list")
    printf '%s\n' '{"operation":"listed","organizations":[{"id":"org_test","name":"Test Org","current":true}]}'
    ;;
  "worktree create")
    echo '{"operation":"created","reference":"wt-root#t=1.10"}'
    ;;
  "worktree attach")
    echo '{"operation":"attached"}'
    ;;
  "worktree list")
    if [ "${3:-}" = "--thread" ] && [ "${4:-}" = "th_child" ]; then
      echo '{"operation":"listed","worktrees":[{"reference":"wt-root#t=1.20","repository":"FastGPT","timeline":"1.20","directories":[]}],"managed_checkouts":[]}'
    else
      echo '{"operation":"listed","worktrees":[{"reference":"wt-root#t=1.10","repository":"FastGPT","timeline":"1.10","directories":[]}],"managed_checkouts":[]}'
    fi
    ;;
  "worktree diff")
    printf '%s\n' '{"operation":"diffed","source":"wt-root#t=1.20","destination":"wt-root#t=1.10","files":[{"path":"auth.go","renamed_from":null,"status":"modified","content":{"kind":"text","added":5,"deleted":2}}],"patch":"diff --git a/auth.go b/auth.go\n+pkce","conflicting_paths":["auth.go"]}'
    ;;
  "thread list")
    printf '%s\n' '[]'
    ;;
  "thread tree")
    printf '%s\n' '{"root_id":"th_root","root_name":"OAuth","threads":[],"next_cursor":null}'
    ;;
  "thread create")
    if echo "$*" | grep -q -- "--visibility" && ! echo "$*" | grep -q -- "--organization"; then
      echo 'error: --organization is required with --visibility' >&2
      exit 2
    fi
    echo '{"operation":"created","thread_id":"th_root"}'
    ;;
  "thread fork")
    echo '{"operation":"forked","thread_id":"th_child"}'
    ;;
  "thread merge")
    echo '{"operation":"merged","conflicting_paths":["auth.go"]}'
    ;;
  "thread send")
    echo '{"operation":"sent"}'
    ;;
  "thread show")
    echo '[{"id":"th_root","name":"OAuth","transcript":"USER: build oauth"}]'
    ;;
  "thread archive")
    echo '{"operation":"archived"}'
    ;;
  "thread mount")
    THREAD="$3"
    OWNER="$5"
    REF="wt-root#t=1.10"
    if [ "$THREAD" = "th_child" ]; then
      REF="wt-root#t=1.20"
    fi
    trap 'exit 0' TERM INT
    echo '{"operation":"mounted","thread_id":"'"$THREAD"'","owner":"'"$OWNER"'","directory":"` + mountRoot + `","worktrees":[{"reference":"'"$REF"'","name":"FastGPT","directory":"` + repoMount + `","state":"active"}]}'
    while true; do sleep 1; done
    ;;
  *)
    echo '{"error":{"code":"unknown","message":"unexpected: '"$*"'"}}'
    exit 1
    ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestDaemonFullWorktreeLifecycle(t *testing.T) {
	t.Setenv("DELTA_MUX_CONFIG", filepath.Join(t.TempDir(), "config.toml"))
	dataDir := t.TempDir()
	mountRoot := filepath.Join(t.TempDir(), "mnt")
	fakeDelta := writeFakeDaemonDelta(t, mountRoot)

	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	dc, err := delta.NewClient(fakeDelta)
	if err != nil {
		t.Fatal(err)
	}
	fm := newFakeMux()
	srv := NewServer("test", st, config.DefaultConfig(), dc, fm)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()

	client := NewIPCClient(store.SocketPath(dataDir))
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if hr, ok := client.Health(ctx); ok && hr.APIVersion == DaemonAPIVersion {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if hr, ok := client.Health(ctx); !ok || hr.APIVersion != DaemonAPIVersion {
		t.Fatalf("daemon not healthy: %+v %v", hr, ok)
	}

	// Prepare a real temporary git repo so repo validation succeeds.
	repoDir := filepath.Join(t.TempDir(), "FastGPT")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", repoDir).CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v: %s", err, string(out))
	}

	// 1. Create root worktree.
	var created ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees", CreateWorktreeRequest{
		RepoPath: repoDir,
		Name:     "OAuth Auth",
		Tag:      "Feat",
		Preset:   "agy",
		OpenTab:  true,
	}, &created); err != nil {
		t.Fatalf("create root failed: %v", err)
	}
	if !created.Node.Mounted || !created.TabOpened || created.Node.Node.WorktreeRef != "wt-root#t=1.10" {
		t.Fatalf("unexpected created response: %+v", created)
	}
	rootSpec := fm.lastTabSpec()
	wantRootEnv := map[string]string{
		"WT_DIR":                  created.Node.Node.MountDir,
		"WT_THREAD_ID":            "th_root",
		"WT_WORKTREE_REF":         "wt-root#t=1.10",
		"WT_REPO":                 "FastGPT",
		"WT_NAME":                 "OAuth Auth",
		"WT_TAG":                  "Feat",
		"DELTA_MUX_NODE_ID":       created.Node.Node.ID,
		"DELTA_MUX_MANAGED_MOUNT": "1",
	}
	for k, want := range wantRootEnv {
		if got := rootSpec.Env[k]; got != want {
			t.Fatalf("root tab env[%q] = %q, want %q (all=%v)", k, got, want, rootSpec.Env)
		}
	}
	for _, forbidden := range []string{"DELTA_CURRENT_THREAD_ID", "DELTA_CLI_INTEGRATION", "DELTA_THREAD_TITLE"} {
		if _, exists := rootSpec.Env[forbidden]; exists {
			t.Fatalf("root tab env unexpectedly contained %q: %v", forbidden, rootSpec.Env)
		}
	}

	// 1b. Creating a root worktree with empty name defaults to "New Thread".
	var defaultNamed ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees", CreateWorktreeRequest{
		RepoPath: repoDir,
		Name:     "",
		OpenTab:  false,
	}, &defaultNamed); err != nil {
		t.Fatalf("create root with empty name failed: %v", err)
	}
	if defaultNamed.Node.Node.Name != "New Thread" {
		t.Fatalf("expected default name 'New Thread', got %q", defaultNamed.Node.Node.Name)
	}

	// 2. Fork isolated child worktree + verify handoff.md.
	var forked ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+created.Node.Node.ID+"/fork", ForkWorktreeRequest{
		Name:    "Spike PKCE",
		Prompt:  "Add PKCE helper",
		OpenTab: true,
	}, &forked); err != nil {
		t.Fatalf("fork failed: %v", err)
	}
	if forked.Node.Node.ParentID != created.Node.Node.ID || forked.Node.Node.WorktreeRef != "wt-root#t=1.20" {
		t.Fatalf("unexpected forked node: %+v", forked)
	}
	if forked.Node.Node.HandoffFile == "" {
		t.Fatal("expected handoff file path on forked node")
	}
	handoffRaw, err := os.ReadFile(forked.Node.Node.HandoffFile)
	if err != nil || !strings.Contains(string(handoffRaw), "Add PKCE helper") || !strings.Contains(string(handoffRaw), "build oauth") {
		t.Fatalf("unexpected handoff content: err=%v content=%s", err, string(handoffRaw))
	}
	forkSpec := fm.lastTabSpec()
	wantForkEnv := map[string]string{
		"WT_DIR":                  forked.Node.Node.MountDir,
		"WT_THREAD_ID":            "th_child",
		"WT_WORKTREE_REF":         "wt-root#t=1.20",
		"WT_PARENT_THREAD_ID":     "th_root",
		"WT_HANDOFF_FILE":         forked.Node.Node.HandoffFile,
		"DELTA_MUX_NODE_ID":       forked.Node.Node.ID,
		"DELTA_MUX_MANAGED_MOUNT": "1",
	}
	for k, want := range wantForkEnv {
		if got := forkSpec.Env[k]; got != want {
			t.Fatalf("fork tab env[%q] = %q, want %q (all=%v)", k, got, want, forkSpec.Env)
		}
	}

	// 3. Diff preview child -> parent.
	var diffResp DiffResponse
	if err := client.GetJSON(ctx, "/api/worktrees/"+forked.Node.Node.ID+"/diff", &diffResp); err != nil {
		t.Fatalf("diff failed: %v", err)
	}
	if diffResp.Mode != "merge" || len(diffResp.Conflicts) != 1 || diffResp.Conflicts[0] != "auth.go" {
		t.Fatalf("unexpected diff response: %+v", diffResp)
	}

	// 4. Merge child -> parent and verify conflict prompt.
	var mergeResp MergeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+forked.Node.Node.ID+"/merge", nil, &mergeResp); err != nil {
		t.Fatalf("merge failed: %v", err)
	}
	if !mergeResp.Merged || len(mergeResp.Conflicts) != 1 || !strings.Contains(mergeResp.ConflictPrompt, "`auth.go`") {
		t.Fatalf("unexpected merge response: %+v", mergeResp)
	}

	// 4.5 Unmount root without archiving, verify tab closed & AutoMount=false, then remount via focus.
	var unmounted ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+created.Node.Node.ID+"/unmount", nil, &unmounted); err != nil {
		t.Fatalf("unmount failed: %v", err)
	}
	if unmounted.Node.Mounted || unmounted.Node.TabOpen || unmounted.Node.Node.Archived || unmounted.Node.Node.AutoMount {
		t.Fatalf("expected unmounted non-archived root: %+v", unmounted)
	}
	var refocused ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+created.Node.Node.ID+"/focus", nil, &refocused); err != nil {
		t.Fatalf("refocus after unmount failed: %v", err)
	}
	if !refocused.Node.Mounted || !refocused.TabOpened || !refocused.Node.Node.AutoMount {
		t.Fatalf("expected remounted root after focus: %+v", refocused)
	}

	// 4.6 Switch preset on node and update daemon config via /api/config.
	var presetUpdated ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+created.Node.Node.ID+"/preset", PresetRequest{Preset: "shell"}, &presetUpdated); err != nil {
		t.Fatalf("preset update failed: %v", err)
	}
	if presetUpdated.Node.Node.Preset != "shell" {
		t.Fatalf("expected preset=shell, got %q", presetUpdated.Node.Node.Preset)
	}
	var cfgResp ConfigResponse
	if err := client.PostJSON(ctx, "/api/config", UpdateConfigRequest{
		DefaultPreset: "claude",
		Theme:         "light",
		Presets: map[string]config.PresetConfig{
			"agy": {
				Description: "Antigravity CLI",
				Command:     "agy --custom",
				ForkCommand: `agy --custom -i "$WT_HANDOFF_FILE"`,
			},
		},
	}, &cfgResp); err != nil {
		t.Fatalf("POST /api/config failed: %v", err)
	}
	if cfgResp.Config.DefaultPreset != "claude" || cfgResp.Config.Theme != "light" || cfgResp.Config.Presets["agy"].Command != "agy --custom" {
		t.Fatalf("unexpected updated config: %+v", cfgResp)
	}
	var snapAfterCfg StateSnapshot
	if err := client.GetJSON(ctx, "/api/state", &snapAfterCfg); err != nil {
		t.Fatalf("GET /api/state failed: %v", err)
	}
	if snapAfterCfg.DefaultPreset != "claude" || snapAfterCfg.Theme != "light" || snapAfterCfg.ConfigPath == "" {
		t.Fatalf("expected state snapshot to reflect updated config: %+v", snapAfterCfg)
	}

	// 5. Archive & unmount child (verify tab closed and archived flag persisted).
	var archived ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+forked.Node.Node.ID+"/archive", nil, &archived); err != nil {
		t.Fatalf("archive failed: %v", err)
	}
	if !archived.Node.Node.Archived || archived.Node.Mounted {
		t.Fatalf("expected archived & unmounted child: %+v", archived)
	}

	// Shutdown daemon cleanly.
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("daemon exited with error: %v", err)
	}
}

func TestDaemonAutoSyncFromDeltaLazyMount(t *testing.T) {
	t.Setenv("DELTA_MUX_CONFIG", filepath.Join(t.TempDir(), "config.toml"))
	dataDir := t.TempDir()
	mountRoot := filepath.Join(t.TempDir(), "mnt")
	repoDir := filepath.Join(t.TempDir(), "FastGPT")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", repoDir).CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v: %s", err, string(out))
	}
	repoMount := filepath.Join(mountRoot, "FastGPT")
	if err := os.MkdirAll(repoMount, 0o755); err != nil {
		t.Fatal(err)
	}

	bin := filepath.Join(t.TempDir(), "delta")
	checkoutRoot := filepath.Join(repoDir, ".delta", "worktrees", "abc123", "FastGPT")
	checkoutChild := filepath.Join(repoDir, ".delta", "worktrees", "def456", "FastGPT")
	script := `#!/bin/sh
set -eu
if [ "$1" = "--json" ]; then shift; fi
case "$1 $2" in
  "thread list")
    printf '%s\n' '[{"id":"th_sync_root","name":"Parent Feature","archived":false,"created_at_utc":"2026-12-07 10:00:00 UTC","generated_title":"Parent Gen"},{"id":"th_sync_child","name":"New Thread","archived":false,"created_at_utc":"2026-12-07 10:05:00 UTC","generated_title":"Child Spike"},{"id":"th_archived","name":"Old","archived":true,"created_at_utc":"2026-12-06 00:00:00 UTC","generated_title":"Old"}]'
    ;;
  "worktree list")
    printf '%s\n' '{"operation":"listed","worktrees":[],"managed_checkouts":[{"directory":"` + checkoutRoot + `","reference":"wt-1#t=1.1","thread_id":"th_sync_root"},{"directory":"` + checkoutChild + `","reference":"wt-1#t=1.2","thread_id":"th_sync_child"}]}'
    ;;
  "thread tree")
    printf '%s\n' '{"root_id":"th_sync_root","root_name":"Parent Feature","threads":[{"id":"th_sync_child","parent_id":"th_sync_root","name":"Child Spike","archived":false}],"next_cursor":null}'
    ;;
  "thread mount")
    THREAD="$3"
    OWNER="$5"
    trap 'exit 0' TERM INT
    printf '%s\n' '{"operation":"mounted","thread_id":"'"$THREAD"'","owner":"'"$OWNER"'","directory":"` + mountRoot + `","worktrees":[{"reference":"wt-1#t=1.1","name":"FastGPT","directory":"` + repoMount + `","state":"active"}]}'
    while true; do sleep 1; done
    ;;
  *)
    echo '{"error":{"code":"unknown","message":"unexpected: '"$*"'"}}'
    exit 1
    ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	dc, err := delta.NewClient(bin)
	if err != nil {
		t.Fatal(err)
	}
	fm := newFakeMux()
	srv := NewServer("test", st, config.DefaultConfig(), dc, fm)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()

	client := NewIPCClient(store.SocketPath(dataDir))
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if hr, ok := client.Health(ctx); ok && hr.APIVersion == DaemonAPIVersion {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}

	var snap StateSnapshot
	if err := client.GetJSON(ctx, "/api/state", &snap); err != nil {
		t.Fatalf("GET /api/state failed: %v", err)
	}
	if len(snap.Nodes) != 2 {
		t.Fatalf("expected 2 synced unarchived nodes, got %d: %+v", len(snap.Nodes), snap.Nodes)
	}
	var rootNV, childNV *NodeView
	for i := range snap.Nodes {
		nv := &snap.Nodes[i]
		if nv.Mounted {
			t.Fatalf("synced node %q should be lazy (not auto-mounted on sync)", nv.Node.Name)
		}
		if nv.Node.Source != "synced" || nv.Node.AutoMount {
			t.Fatalf("expected Source=synced AutoMount=false, got %+v", nv.Node)
		}
		if nv.Node.ThreadID == "th_sync_root" {
			rootNV = nv
		} else if nv.Node.ThreadID == "th_sync_child" {
			childNV = nv
		}
	}
	if rootNV == nil || childNV == nil {
		t.Fatalf("missing synced root or child: %+v", snap.Nodes)
	}
	if childNV.Node.ParentID != rootNV.Node.ID {
		t.Fatalf("expected child ParentID=%s, got %q", rootNV.Node.ID, childNV.Node.ParentID)
	}
	if childNV.Node.Name != "Child Spike" {
		t.Fatalf("expected generic 'New Thread' to fall back to generated_title 'Child Spike', got %q", childNV.Node.Name)
	}
	if len(snap.Repos) == 0 || snap.Repos[0].Path != repoDir {
		t.Fatalf("expected repo %q discovered from managed_checkouts, got %+v", repoDir, snap.Repos)
	}

	// Focusing a synced node mounts it on demand and enables AutoMount.
	var focused ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+rootNV.Node.ID+"/focus", nil, &focused); err != nil {
		t.Fatalf("focus synced node failed: %v", err)
	}
	if !focused.Node.Mounted || !focused.Node.Node.AutoMount {
		t.Fatalf("expected focused synced node to be mounted with AutoMount=true: %+v", focused)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("daemon exited with error: %v", err)
	}
}

func TestInjectExtraDirArgs(t *testing.T) {
	extra := []string{
		"/Users/finleyge/Library/Application Support/delta/worktrees/abc/delta-mux",
		"/Volumes/Code/FastGPT",
	}
	wantAgy := `agy --add-dir '/Users/finleyge/Library/Application Support/delta/worktrees/abc/delta-mux' --add-dir '/Volumes/Code/FastGPT'`
	if got := InjectExtraDirArgs("agy", extra); got != wantAgy {
		t.Fatalf("agy bare:\n got: %s\nwant: %s", got, wantAgy)
	}
	wantAgyFork := `agy --add-dir '/Users/finleyge/Library/Application Support/delta/worktrees/abc/delta-mux' --add-dir '/Volumes/Code/FastGPT' -i "Please read $WT_HANDOFF_FILE"`
	if got := InjectExtraDirArgs(`agy -i "Please read $WT_HANDOFF_FILE"`, extra); got != wantAgyFork {
		t.Fatalf("agy fork:\n got: %s\nwant: %s", got, wantAgyFork)
	}
	wantClaude := `claude --add-dir '/Users/finleyge/Library/Application Support/delta/worktrees/abc/delta-mux' --add-dir '/Volumes/Code/FastGPT'`
	if got := InjectExtraDirArgs("claude", extra); got != wantClaude {
		t.Fatalf("claude bare:\n got: %s\nwant: %s", got, wantClaude)
	}
	wantClaudeFork := `claude --add-dir '/Users/finleyge/Library/Application Support/delta/worktrees/abc/delta-mux' --add-dir '/Volumes/Code/FastGPT' -- "Read $WT_HANDOFF_FILE"`
	if got := InjectExtraDirArgs(`claude "Read $WT_HANDOFF_FILE"`, extra); got != wantClaudeFork {
		t.Fatalf("claude fork:\n got: %s\nwant: %s", got, wantClaudeFork)
	}
	wantClaudeFlag := `claude --add-dir '/Users/finleyge/Library/Application Support/delta/worktrees/abc/delta-mux' --add-dir '/Volumes/Code/FastGPT' -p "hi"`
	if got := InjectExtraDirArgs(`claude -p "hi"`, extra); got != wantClaudeFlag {
		t.Fatalf("claude flag:\n got: %s\nwant: %s", got, wantClaudeFlag)
	}
	wantCodex := `codex --add-dir '/Users/finleyge/Library/Application Support/delta/worktrees/abc/delta-mux' --add-dir '/Volumes/Code/FastGPT'`
	if got := InjectExtraDirArgs("codex", extra); got != wantCodex {
		t.Fatalf("codex bare:\n got: %s\nwant: %s", got, wantCodex)
	}
	wantCodexPrompt := `codex --add-dir '/Users/finleyge/Library/Application Support/delta/worktrees/abc/delta-mux' --add-dir '/Volumes/Code/FastGPT' "Read $WT_HANDOFF_FILE"`
	if got := InjectExtraDirArgs(`codex "Read $WT_HANDOFF_FILE"`, extra); got != wantCodexPrompt {
		t.Fatalf("codex prompt:\n got: %s\nwant: %s", got, wantCodexPrompt)
	}
	wantCodexResume := `codex resume --add-dir '/Users/finleyge/Library/Application Support/delta/worktrees/abc/delta-mux' --add-dir '/Volumes/Code/FastGPT' '01a0-id'`
	if got := InjectExtraDirArgs(`codex resume '01a0-id'`, extra); got != wantCodexResume {
		t.Fatalf("codex resume:\n got: %s\nwant: %s", got, wantCodexResume)
	}
	wantOmp := `omp --add-dir '/Users/finleyge/Library/Application Support/delta/worktrees/abc/delta-mux' --add-dir '/Volumes/Code/FastGPT'`
	if got := InjectExtraDirArgs("omp", extra); got != wantOmp {
		t.Fatalf("omp bare:\n got: %s\nwant: %s", got, wantOmp)
	}
	wantOmpPrompt := `omp --add-dir '/Users/finleyge/Library/Application Support/delta/worktrees/abc/delta-mux' --add-dir '/Volumes/Code/FastGPT' "Read $WT_HANDOFF_FILE"`
	if got := InjectExtraDirArgs(`omp "Read $WT_HANDOFF_FILE"`, extra); got != wantOmpPrompt {
		t.Fatalf("omp prompt:\n got: %s\nwant: %s", got, wantOmpPrompt)
	}
	wantOmpResume := `omp --add-dir '/Users/finleyge/Library/Application Support/delta/worktrees/abc/delta-mux' --add-dir '/Volumes/Code/FastGPT' -r '01a2-id'`
	if got := InjectExtraDirArgs(`omp -r '01a2-id'`, extra); got != wantOmpResume {
		t.Fatalf("omp resume:\n got: %s\nwant: %s", got, wantOmpResume)
	}
	wantEnvPrefix := `FOO=1 agy --add-dir '/Volumes/Code/FastGPT' --model pro`
	if got := InjectExtraDirArgs(`FOO=1 agy --model pro`, []string{"/Volumes/Code/FastGPT"}); got != wantEnvPrefix {
		t.Fatalf("env prefix:\n got: %s\nwant: %s", got, wantEnvPrefix)
	}
	// Already specifying --add-dir or $WT_ADD_DIR_ARGS is preserved untouched.
	if got := InjectExtraDirArgs(`agy $WT_ADD_DIR_ARGS`, extra); got != `agy $WT_ADD_DIR_ARGS` {
		t.Fatalf("explicit var modified: %s", got)
	}
	if got := InjectExtraDirArgs(`agy --add-dir /custom`, extra); got != `agy --add-dir /custom` {
		t.Fatalf("explicit --add-dir modified: %s", got)
	}
	// Non agy/claude binaries and empty extra dirs stay untouched.
	if got := InjectExtraDirArgs(`vim .`, extra); got != `vim .` {
		t.Fatalf("non-agent modified: %s", got)
	}
	if got := InjectExtraDirArgs(`agy`, nil); got != `agy` {
		t.Fatalf("nil extra modified: %s", got)
	}
}

func TestDaemonMultiProjectLifecycle(t *testing.T) {
	t.Setenv("DELTA_MUX_CONFIG", filepath.Join(t.TempDir(), "config.toml"))
	dataDir := t.TempDir()
	mountRoot := filepath.Join(t.TempDir(), "Application Support", "delta-mnt")
	repo1Dir := filepath.Join(t.TempDir(), "agy-delta")
	repo2Dir := filepath.Join(t.TempDir(), "delta-mux")
	repo3Dir := filepath.Join(t.TempDir(), "FastGPT")
	for _, d := range []string{repo1Dir, repo2Dir, repo3Dir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("git", "init", d).CombinedOutput(); err != nil {
			t.Fatalf("git init %s failed: %v: %s", d, err, string(out))
		}
	}
	mnt1 := filepath.Join(mountRoot, "agy-delta")
	mnt2 := filepath.Join(mountRoot, "delta-mux")
	mnt3 := filepath.Join(mountRoot, "FastGPT")
	for _, d := range []string{mnt1, mnt2, mnt3} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	stateFile := filepath.Join(t.TempDir(), "attached.txt")
	bin := filepath.Join(t.TempDir(), "delta")
	script := `#!/bin/sh
set -eu
STATE_FILE="` + stateFile + `"
if [ "$1" = "--json" ]; then shift; fi
case "$1 $2" in
  "org list")
    printf '%s\n' '{"operation":"listed","organizations":[{"id":"org_test","name":"Test","current":true}]}'
    ;;
  "worktree create")
    REPO_BASE=$(basename "$3")
    case "$REPO_BASE" in
      agy-delta) echo '{"operation":"created","reference":"uuid-1#t=1.1"}' ;;
      delta-mux) echo '{"operation":"created","reference":"uuid-2#t=1.2"}' ;;
      FastGPT)   echo '{"operation":"created","reference":"uuid-3#t=1.3"}' ;;
      *)         echo '{"operation":"created","reference":"uuid-x#t=1.9"}' ;;
    esac
    ;;
  "worktree attach")
    REF="$3"
    echo "$REF" >> "$STATE_FILE"
    echo '{"operation":"attached"}'
    ;;
  "worktree detach")
    REF="$3"
    if [ -f "$STATE_FILE" ]; then
      grep -v -F "$REF" "$STATE_FILE" > "${STATE_FILE}.tmp" || true
      mv "${STATE_FILE}.tmp" "$STATE_FILE"
    fi
    echo '{"operation":"detached"}'
    ;;
  "thread create")
    echo '{"operation":"created","thread_id":"th_multi"}'
    ;;
  "thread list")
    echo '[]'
    ;;
  "worktree list")
    echo '{"operation":"listed","worktrees":[],"managed_checkouts":[]}'
    ;;
  "thread mount")
    THREAD="$3"
    OWNER="$5"
    trap 'exit 0' TERM INT
    WTS=""
    add_wt() {
      if [ -n "$WTS" ]; then WTS="${WTS},"; fi
      WTS="${WTS}$1"
    }
    if [ -f "$STATE_FILE" ]; then
      if grep -q "uuid-1" "$STATE_FILE"; then add_wt '{"reference":"uuid-1#t=1.1","name":"agy-delta","directory":"` + mnt1 + `","state":"active"}'; fi
      if grep -q "uuid-2" "$STATE_FILE"; then add_wt '{"reference":"uuid-2#t=1.2","name":"delta-mux","directory":"` + mnt2 + `","state":"active"}'; fi
      if grep -q "uuid-3" "$STATE_FILE"; then add_wt '{"reference":"uuid-3#t=1.3","name":"FastGPT","directory":"` + mnt3 + `","state":"active"}'; fi
    fi
    printf '{"operation":"mounted","thread_id":"%s","owner":"%s","directory":"%s","worktrees":[%s]}\n' "$THREAD" "$OWNER" "` + mountRoot + `" "$WTS"
    while true; do sleep 1; done
    ;;
  *)
    echo '{"error":{"code":"unknown","message":"unexpected: '"$*"'"}}'
    exit 1
    ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	dc, err := delta.NewClient(bin)
	if err != nil {
		t.Fatal(err)
	}
	fm := newFakeMux()
	srv := NewServer("test", st, config.DefaultConfig(), dc, fm)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()

	client := NewIPCClient(store.SocketPath(dataDir))
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if hr, ok := client.Health(ctx); ok && hr.APIVersion == DaemonAPIVersion {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}

	// 1. Create multi-repo worktree with 2 repos (path contains spaces in mountRoot).
	var created ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees", CreateWorktreeRequest{
		RepoPath:   repo1Dir,
		ExtraRepos: []string{repo2Dir},
		Name:       "Multi Project",
		Preset:     "agy",
		OpenTab:    true,
	}, &created); err != nil {
		t.Fatalf("create multi-repo failed: %v", err)
	}
	if len(created.Node.Node.Worktrees) != 2 {
		t.Fatalf("expected 2 attached worktrees, got %+v", created.Node.Node.Worktrees)
	}
	if created.Node.Node.RepoSummary() != "agy-delta + delta-mux" {
		t.Fatalf("unexpected RepoSummary: %q", created.Node.Node.RepoSummary())
	}
	spec := fm.lastTabSpec()
	wantCmd := "agy --add-dir '" + mnt2 + "'"
	if spec.Command != wantCmd {
		t.Fatalf("tab command = %q, want %q", spec.Command, wantCmd)
	}
	if spec.Env["WT_REPOS"] != "agy-delta,delta-mux" {
		t.Fatalf("WT_REPOS = %q, want agy-delta,delta-mux", spec.Env["WT_REPOS"])
	}
	if spec.Env["WT_DIRS"] != mnt1+":"+mnt2 {
		t.Fatalf("WT_DIRS = %q, want %q", spec.Env["WT_DIRS"], mnt1+":"+mnt2)
	}
	dirsFile := spec.Env["DELTA_MUX_DIRS_FILE"]
	if dirsFile == "" {
		t.Fatal("expected DELTA_MUX_DIRS_FILE in tab env")
	}
	rawDirs, err := os.ReadFile(dirsFile)
	if err != nil {
		t.Fatalf("read dirs file: %v", err)
	}
	if string(rawDirs) != mnt1+"\n"+mnt2+"\n" {
		t.Fatalf("initial dirs file = %q, want %q", string(rawDirs), mnt1+"\n"+mnt2+"\n")
	}
	if spec.ShimDir == "" || len(spec.CDPathDirs) == 0 {
		t.Fatalf("expected ShimDir and CDPathDirs populated on TabSpec: %+v", spec)
	}

	// 2. Attach a 3rd repo dynamically -> remounts, updates live .dirs file, and surfaces notice.
	var attached ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+created.Node.Node.ID+"/attach", AttachRepoRequest{
		RepoPath: repo3Dir,
	}, &attached); err != nil {
		t.Fatalf("attach 3rd repo failed: %v", err)
	}
	if len(attached.Node.Node.Worktrees) != 3 {
		t.Fatalf("expected 3 attached worktrees, got %+v", attached.Node.Node.Worktrees)
	}
	if !strings.Contains(attached.Notice, "open a pane") {
		t.Fatalf("expected open-pane / shim notice on attach while tab open, got %q", attached.Notice)
	}
	rawDirs, err = os.ReadFile(dirsFile)
	if err != nil {
		t.Fatalf("read dirs file after attach: %v", err)
	}
	if string(rawDirs) != mnt1+"\n"+mnt2+"\n"+mnt3+"\n" {
		t.Fatalf("dirs file after attach = %q, want 3 dirs", string(rawDirs))
	}

	// 2b. Open a project pane for the newly attached 3rd repo while tab is open.
	var paneResp ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+created.Node.Node.ID+"/pane", OpenProjectPaneRequest{
		RepoName: "FastGPT",
	}, &paneResp); err != nil {
		t.Fatalf("open project pane failed: %v", err)
	}
	if !paneResp.TabOpened {
		t.Fatalf("expected TabOpened=true for open project pane, got %+v", paneResp)
	}
	panes := fm.getOpenedPanes()
	if len(panes) != 1 || panes[0].PaneName != "FastGPT" || panes[0].WorkDir != mnt3 || panes[0].Env["DELTA_MUX_DIRS_FILE"] != dirsFile {
		t.Fatalf("unexpected opened panes: %+v", panes)
	}

	// 2c. When tab is closed: opening pane for primary opens tab without duplicate pane;
	// opening pane for secondary opens tab + secondary pane.
	_ = fm.CloseTab(ctx, mux.TabHandle{Name: created.Node.Node.TabName})
	if err := client.PostJSON(ctx, "/api/worktrees/"+created.Node.Node.ID+"/pane", OpenProjectPaneRequest{
		RepoName: "agy-delta",
	}, &paneResp); err != nil {
		t.Fatalf("open primary pane when tab closed failed: %v", err)
	}
	if len(fm.getOpenedPanes()) != 1 {
		t.Fatalf("opening primary when tab closed should not spawn extra pane, got %d panes", len(fm.getOpenedPanes()))
	}
	_ = fm.CloseTab(ctx, mux.TabHandle{Name: created.Node.Node.TabName})
	if err := client.PostJSON(ctx, "/api/worktrees/"+created.Node.Node.ID+"/pane", OpenProjectPaneRequest{
		RepoName: "delta-mux",
	}, &paneResp); err != nil {
		t.Fatalf("open secondary pane when tab closed failed: %v", err)
	}
	if got := fm.getOpenedPanes(); len(got) != 2 || got[1].PaneName != "delta-mux" || got[1].WorkDir != mnt2 {
		t.Fatalf("expected secondary pane opened after reopening tab, got %+v", got)
	}

	// 3. Duplicate attach must fail cleanly.
	if err := client.PostJSON(ctx, "/api/worktrees/"+created.Node.Node.ID+"/attach", AttachRepoRequest{
		RepoPath: repo3Dir,
	}, nil); err == nil {
		t.Fatal("expected duplicate attach to fail")
	}

	// 4. Detach 2 repos leaving 1 (verifying live .dirs updates), then verify detaching the sole remaining repo is rejected.
	var det1 ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+created.Node.Node.ID+"/detach", DetachRepoRequest{
		RepoName: "FastGPT",
	}, &det1); err != nil {
		t.Fatalf("detach FastGPT failed: %v", err)
	}
	if len(det1.Node.Node.Worktrees) != 2 {
		t.Fatalf("expected 2 worktrees after detach, got %+v", det1.Node.Node.Worktrees)
	}
	rawDirs, _ = os.ReadFile(dirsFile)
	if string(rawDirs) != mnt1+"\n"+mnt2+"\n" {
		t.Fatalf("dirs file after detach FastGPT = %q", string(rawDirs))
	}
	var det2 ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+created.Node.Node.ID+"/detach", DetachRepoRequest{
		RepoName: "delta-mux",
	}, &det2); err != nil {
		t.Fatalf("detach delta-mux failed: %v", err)
	}
	if len(det2.Node.Node.Worktrees) != 1 || det2.Node.Node.RepoName != "agy-delta" {
		t.Fatalf("expected only agy-delta remaining, got %+v", det2.Node.Node)
	}
	if err := client.PostJSON(ctx, "/api/worktrees/"+created.Node.Node.ID+"/detach", DetachRepoRequest{
		RepoName: "agy-delta",
	}, nil); err == nil {
		t.Fatal("expected detaching sole remaining repo to fail")
	}

	// 5. Archiving cleans up the node's .dirs file.
	if err := client.PostJSON(ctx, "/api/worktrees/"+created.Node.Node.ID+"/archive", map[string]any{}, nil); err != nil {
		t.Fatalf("archive failed: %v", err)
	}
	if _, err := os.Stat(dirsFile); !os.IsNotExist(err) {
		t.Fatalf("expected dirs file removed on archive, stat err=%v", err)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("daemon exited with error: %v", err)
	}
}

func TestHandleStateNonBlockingAndTreeCache(t *testing.T) {
	t.Setenv("DELTA_MUX_CONFIG", filepath.Join(t.TempDir(), "config.toml"))
	dataDir := t.TempDir()
	repoDir := filepath.Join(t.TempDir(), "fastrepo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", repoDir).CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v: %s", err, string(out))
	}

	treeLog := filepath.Join(t.TempDir(), "tree_calls.log")
	bin := filepath.Join(t.TempDir(), "delta")
	script := `#!/bin/sh
set -eu
if [ "$1" = "--json" ]; then shift; fi
case "$1 $2" in
  "thread list")
    sleep 0.6
    printf '%s\n' '[
      {"id":"th_existing","name":"Existing Root","archived":false,"created_at_utc":"2026-12-08 01:00:00 UTC"},
      {"id":"th_new_child","name":"New Child","archived":false,"created_at_utc":"2026-12-08 02:00:00 UTC"}
    ]'
    ;;
  "worktree list")
    printf '%s\n' '{"operation":"listed","worktrees":[],"managed_checkouts":[
      {"worktree_id":"wt-1","directory":"` + repoDir + `/.delta/worktrees/a/fastrepo","thread_id":"th_existing","timeline":"1.1"},
      {"worktree_id":"wt-2","directory":"` + repoDir + `/.delta/worktrees/b/fastrepo","thread_id":"th_new_child","timeline":"1.2"}
    ]}'
    ;;
  "thread tree")
    echo "$3" >> "` + treeLog + `"
    printf '%s\n' '{"root_id":"th_existing","threads":[{"id":"th_existing","parent_id":""},{"id":"th_new_child","parent_id":"th_existing"}]}'
    ;;
  *)
    echo "{}"
    ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	// Pre-populate store with one existing node so /api/state must serve immediately
	// without blocking on the 600ms delta thread list.
	if _, err := st.Upsert(store.WorktreeNode{
		ID:       "wt_existing",
		Name:     "Existing Root",
		RepoName: "fastrepo",
		RepoPath: repoDir,
		ThreadID: "th_existing",
		Source:   "synced",
	}); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	srv := NewServer("test", st, cfg, &delta.Client{BinPath: bin}, &fakeMux{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()

	client := NewIPCClient(store.SocketPath(dataDir))
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := client.Health(ctx); ok {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// 1. /api/state returns immediately (<400ms) even while the 600ms initial delta sync is running.
	start := time.Now()
	var snap StateSnapshot
	if err := client.GetJSON(ctx, "/api/state", &snap); err != nil {
		t.Fatalf("GET /api/state failed: %v", err)
	}
	elapsed := time.Since(start)
	if elapsed > 400*time.Millisecond {
		t.Fatalf("expected non-blocking /api/state (<400ms), took %v", elapsed)
	}
	if len(snap.Nodes) < 1 {
		t.Fatalf("expected pre-populated local node immediately, got %d nodes", len(snap.Nodes))
	}

	// 2. Wait for background sync to complete and verify the new child node is synced & parent-linked.
	syncDeadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(syncDeadline) {
		if err := client.GetJSON(ctx, "/api/state", &snap); err == nil && len(snap.Nodes) == 2 && !snap.Syncing {
			break
		}
		time.Sleep(80 * time.Millisecond)
	}
	if len(snap.Nodes) != 2 {
		t.Fatalf("expected 2 nodes after background sync, got %d", len(snap.Nodes))
	}
	var childFound bool
	for _, nv := range snap.Nodes {
		if nv.Node.ThreadID == "th_new_child" {
			childFound = true
			if nv.Node.ParentID != "wt_existing" {
				t.Fatalf("expected child ParentID=wt_existing, got %q", nv.Node.ParentID)
			}
		}
	}
	if !childFound {
		t.Fatalf("expected th_new_child after background sync: %+v", snap.Nodes)
	}

	rawBefore, err := os.ReadFile(treeLog)
	if err != nil {
		t.Fatalf("read tree call log: %v", err)
	}
	callsBefore := len(strings.Split(strings.TrimSpace(string(rawBefore)), "\n"))
	if callsBefore == 0 {
		t.Fatal("expected at least 1 thread tree call on initial sync")
	}

	// 3. A forced repeat sync must NOT re-query `delta thread tree` for already-checked threads.
	if err := client.PostJSON(ctx, "/api/sync", nil, nil); err != nil {
		t.Fatalf("POST /api/sync failed: %v", err)
	}
	rawAfter, err := os.ReadFile(treeLog)
	if err != nil {
		t.Fatalf("read tree call log after repeat sync: %v", err)
	}
	callsAfter := len(strings.Split(strings.TrimSpace(string(rawAfter)), "\n"))
	if callsAfter != callsBefore {
		t.Fatalf("expected cached lineage to skip thread tree on repeat sync: before=%d after=%d", callsBefore, callsAfter)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("daemon exited with error: %v", err)
	}
}

func TestDaemonSessionsAndResumeFocus(t *testing.T) {
	t.Setenv("DELTA_MUX_CONFIG", filepath.Join(t.TempDir(), "config.toml"))
	dataDir := t.TempDir()
	mountRoot := filepath.Join(t.TempDir(), "mounts")
	repoDir := filepath.Join(t.TempDir(), "demo-repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", repoDir).CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v: %s", err, string(out))
	}
	fakeDelta := writeFakeDaemonDelta(t, mountRoot)
	dc, err := delta.NewClient(fakeDelta)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	fm := newFakeMux()
	cfg := config.DefaultConfig()
	srv := NewServer("test", st, cfg, dc, fm)
	sessionTmp := t.TempDir()
	srv.SessionPaths = sessions.Paths{
		AgyHistoryPath:    filepath.Join(sessionTmp, "agy-history.jsonl"),
		ClaudeProjectsDir: filepath.Join(sessionTmp, "claude"),
		CodexSessionsDir:  filepath.Join(sessionTmp, "codex"),
		OmpSessionsDir:    filepath.Join(sessionTmp, "omp"),
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()

	client := NewIPCClient(store.SocketPath(dataDir))
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, ok := client.Health(ctx); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("daemon failed to become healthy")
		}
		time.Sleep(25 * time.Millisecond)
	}

	var created ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees", CreateWorktreeRequest{
		RepoPath: repoDir,
		Name:     "resume-demo",
		Preset:   "agy",
		OpenTab:  true,
	}, &created); err != nil {
		t.Fatalf("create worktree: %v", err)
	}
	nodeID := created.Node.Node.ID
	mountDir := created.Node.Node.MountDir

	// Write a discovered agy session in the active mount dir.
	agyLine := `{"display":"Investigate resume flow","timestamp":1796800000000,"workspace":"` + mountDir + `","conversationId":"agy-disc-1"}` + "\n"
	if err := os.WriteFile(srv.SessionPaths.AgyHistoryPath, []byte(agyLine), 0o644); err != nil {
		t.Fatal(err)
	}

	// Write a discovered omp session in the active mount dir.
	ompProjDir := filepath.Join(srv.SessionPaths.OmpSessionsDir, "-demo-repo")
	if err := os.MkdirAll(ompProjDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ompFile := filepath.Join(ompProjDir, "2026-12-09T10-00-00-000Z_omp-disc-1.jsonl")
	ompLines := `{"type":"title","v":1,"title":"Inspect omp session","updatedAt":"2026-12-09T10:05:00Z"}` + "\n" +
		`{"type":"session","version":3,"id":"omp-disc-1","timestamp":"2026-12-09T10:00:00Z","cwd":"` + mountDir + `"}` + "\n"
	if err := os.WriteFile(ompFile, []byte(ompLines), 0o644); err != nil {
		t.Fatal(err)
	}

	// Record a claude session via POST /api/worktrees/{id}/sessions, plus a stale-mount session that must be filtered out.
	if err := client.PostJSON(ctx, "/api/worktrees/"+nodeID+"/sessions", RecordSessionRequest{
		ID:       "claude-rec-1",
		Agent:    "claude",
		Title:    "Write unit tests",
		MountDir: mountDir,
	}, nil); err != nil {
		t.Fatalf("record active session: %v", err)
	}
	if err := client.PostJSON(ctx, "/api/worktrees/"+nodeID+"/sessions", RecordSessionRequest{
		ID:       "stale-old-1",
		Agent:    "agy",
		Title:    "Stale mount",
		MountDir: "/tmp/some-old-unmounted-dir",
	}, nil); err != nil {
		t.Fatalf("record stale session: %v", err)
	}

	// GET /api/worktrees/{id}/sessions returns only the 3 active sessions (2 discovered + 1 recorded).
	var sessResp SessionsResponse
	if err := client.GetJSON(ctx, "/api/worktrees/"+nodeID+"/sessions", &sessResp); err != nil {
		t.Fatalf("get sessions: %v", err)
	}
	if !sessResp.Mounted || len(sessResp.Sessions) != 3 {
		t.Fatalf("expected 3 active sessions, got %+v", sessResp)
	}

	// Filter by ?agent=agy and ?agent=omp
	var agyOnly SessionsResponse
	if err := client.GetJSON(ctx, "/api/worktrees/"+nodeID+"/sessions?agent=agy", &agyOnly); err != nil {
		t.Fatalf("get agy sessions: %v", err)
	}
	if len(agyOnly.Sessions) != 1 || agyOnly.Sessions[0].ID != "agy-disc-1" {
		t.Fatalf("expected 1 agy session, got %+v", agyOnly.Sessions)
	}
	var ompOnly SessionsResponse
	if err := client.GetJSON(ctx, "/api/worktrees/"+nodeID+"/sessions?agent=omp", &ompOnly); err != nil {
		t.Fatalf("get omp sessions: %v", err)
	}
	if len(ompOnly.Sessions) != 1 || ompOnly.Sessions[0].ID != "omp-disc-1" {
		t.Fatalf("expected 1 omp session, got %+v", ompOnly.Sessions)
	}

	// StateSnapshot reports SessionCount = 3 and ResumePolicy = "ask".
	var snap StateSnapshot
	if err := client.GetJSON(ctx, "/api/state", &snap); err != nil {
		t.Fatalf("get state: %v", err)
	}
	if snap.ResumePolicy != "ask" {
		t.Fatalf("expected ResumePolicy=ask, got %q", snap.ResumePolicy)
	}
	if len(snap.Nodes) != 1 || snap.Nodes[0].SessionCount != 3 {
		t.Fatalf("expected SessionCount=3 on node, got %+v", snap.Nodes)
	}

	// Focus with SessionID while tab is OPEN + OpenPaneIfTabOpen -> opens a new pane running resume command.
	var resumePaneResp ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+nodeID+"/focus", FocusWorktreeRequest{
		SessionID:         "claude-rec-1",
		Agent:             "claude",
		OpenPaneIfTabOpen: true,
	}, &resumePaneResp); err != nil {
		t.Fatalf("focus resume pane: %v", err)
	}
	panes := fm.getOpenedPanes()
	if len(panes) != 1 || panes[0].Command != "claude -r 'claude-rec-1'" || panes[0].Env["WT_SESSION_ID"] != "claude-rec-1" {
		t.Fatalf("unexpected resume pane spec: %+v", panes)
	}

	// Close tab, then focus with SessionID -> EnsureTab runs resume command.
	_ = fm.CloseTab(ctx, mux.TabHandle{Name: created.Node.Node.TabName})
	var resumeTabResp ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+nodeID+"/focus", FocusWorktreeRequest{
		SessionID: "agy-disc-1",
		Agent:     "agy",
	}, &resumeTabResp); err != nil {
		t.Fatalf("focus resume tab: %v", err)
	}
	spec := fm.lastTabSpec()
	if spec.Command != "agy -r 'agy-disc-1'" || spec.Env["WT_SESSION_ID"] != "agy-disc-1" {
		t.Fatalf("unexpected resume tab spec: %+v", spec)
	}

	// Close tab, then focus with omp SessionID -> EnsureTab runs `omp -r '<id>'`.
	_ = fm.CloseTab(ctx, mux.TabHandle{Name: created.Node.Node.TabName})
	var ompTabResp ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+nodeID+"/focus", FocusWorktreeRequest{
		SessionID: "omp-disc-1",
		Agent:     "omp",
	}, &ompTabResp); err != nil {
		t.Fatalf("focus omp resume tab: %v", err)
	}
	spec = fm.lastTabSpec()
	if spec.Command != "omp -r 'omp-disc-1'" || spec.Env["WT_SESSION_ID"] != "omp-disc-1" {
		t.Fatalf("unexpected omp resume tab spec: %+v", spec)
	}

	// Close tab, then focus with NewSession=true -> EnsureTab sets SkipResumePrompt=true.
	_ = fm.CloseTab(ctx, mux.TabHandle{Name: created.Node.Node.TabName})
	var newTabResp ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+nodeID+"/focus", FocusWorktreeRequest{
		NewSession: true,
	}, &newTabResp); err != nil {
		t.Fatalf("focus new session tab: %v", err)
	}
	spec = fm.lastTabSpec()
	if !spec.SkipResumePrompt {
		t.Fatalf("expected SkipResumePrompt=true on NewSession focus, got %+v", spec)
	}

	// DELETE /api/worktrees/{id}/sessions logically hides one discovered session without deleting files on disk.
	var hideOne HideSessionsResponse
	if err := client.DeleteJSON(ctx, "/api/worktrees/"+nodeID+"/sessions", HideSessionsRequest{
		ID:    "agy-disc-1",
		Agent: "agy",
	}, &hideOne); err != nil {
		t.Fatalf("hide single session: %v", err)
	}
	if hideOne.Hidden != 1 || len(hideOne.Sessions) != 2 {
		t.Fatalf("expected 1 hidden and 2 remaining sessions, got %+v", hideOne)
	}
	for _, s := range hideOne.Sessions {
		if s.ID == "agy-disc-1" {
			t.Fatalf("agy-disc-1 should be excluded after hide: %+v", hideOne.Sessions)
		}
	}
	// /api/state SessionCount reflects the hidden session.
	var snapAfterHide StateSnapshot
	if err := client.GetJSON(ctx, "/api/state", &snapAfterHide); err != nil {
		t.Fatalf("get state after hide: %v", err)
	}
	if len(snapAfterHide.Nodes) != 1 || snapAfterHide.Nodes[0].SessionCount != 2 {
		t.Fatalf("expected SessionCount=2 after hiding 1 session, got %+v", snapAfterHide.Nodes)
	}

	// DELETE /api/worktrees/{id}/sessions with all=true hides all remaining sessions.
	var hideAll HideSessionsResponse
	if err := client.DeleteJSON(ctx, "/api/worktrees/"+nodeID+"/sessions", HideSessionsRequest{
		All: true,
	}, &hideAll); err != nil {
		t.Fatalf("hide all sessions: %v", err)
	}
	if hideAll.Hidden != 2 || len(hideAll.Sessions) != 0 {
		t.Fatalf("expected 2 hidden and 0 remaining sessions, got %+v", hideAll)
	}
	var listedEmpty SessionsResponse
	if err := client.GetJSON(ctx, "/api/worktrees/"+nodeID+"/sessions", &listedEmpty); err != nil {
		t.Fatalf("list sessions after clear: %v", err)
	}
	if len(listedEmpty.Sessions) != 0 {
		t.Fatalf("expected 0 sessions after clear, got %+v", listedEmpty.Sessions)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("daemon exited with error: %v", err)
	}
}

func TestForkSkipsWorktreeListAndMountDeduplicatesInflight(t *testing.T) {
	t.Setenv("DELTA_MUX_CONFIG", filepath.Join(t.TempDir(), "config.toml"))
	dataDir := t.TempDir()
	mountRoot := filepath.Join(t.TempDir(), "mnt")
	mnt1 := filepath.Join(mountRoot, "FastGPT")
	mnt2 := filepath.Join(mountRoot, "fastgpt-pro")
	for _, d := range []string{mnt1, mnt2} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mountLog := filepath.Join(t.TempDir(), "mount.log")

	bin := filepath.Join(t.TempDir(), "delta")
	script := `#!/bin/sh
set -eu
if [ "$1" = "--json" ]; then
  shift
fi
case "$1 $2" in
  "worktree list")
    if [ "${3:-}" = "--thread" ] && [ "${4:-}" = "th_child" ]; then
      echo '{"error":{"code":"unexpected","message":"fork must not call worktree list --thread th_child"}}'
      exit 1
    fi
    echo '{"operation":"listed","worktrees":[],"managed_checkouts":[]}'
    ;;
  "thread list")
    echo '[]'
    ;;
  "thread fork")
    echo '{"operation":"forked","thread_id":"th_child"}'
    ;;
  "thread show")
    echo '[{"id":"th_parent","name":"Parent","transcript":"USER: build multi-repo"}]'
    ;;
  "thread mount")
    THREAD="$3"
    OWNER="$5"
    echo "mount $THREAD" >> "` + mountLog + `"
    sleep 0.3
    trap 'exit 0' TERM INT
    printf '{"operation":"mounted","thread_id":"%s","owner":"%s","directory":"%s","worktrees":[{"reference":"wt-2#t=2.20","name":"fastgpt-pro","directory":"%s","state":"active"},{"reference":"wt-1#t=1.20","name":"FastGPT","directory":"%s","state":"active"}]}\n' "$THREAD" "$OWNER" "` + mountRoot + `" "` + mnt2 + `" "` + mnt1 + `"
    while true; do sleep 1; done
    ;;
  *)
    echo "{}"
    ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	parent, err := st.Upsert(store.WorktreeNode{
		ID:          "wt_parent",
		Name:        "Parent Multi",
		RepoName:    "FastGPT",
		RepoPath:    "/Volumes/Code/FastGPT",
		ThreadID:    "th_parent",
		WorktreeRef: "wt-1#t=1.10",
		Worktrees: []store.AttachedWorktree{
			{RepoName: "FastGPT", RepoPath: "/Volumes/Code/FastGPT", WorktreeRef: "wt-1#t=1.10"},
			{RepoName: "fastgpt-pro", RepoPath: "/Volumes/Code/FastGPT/pro", WorktreeRef: "wt-2#t=2.10"},
		},
		TabName: "FastGPT/Parent Multi",
		Preset:  "shell",
		Source:  "local",
	})
	if err != nil {
		t.Fatal(err)
	}

	dc, err := delta.NewClient(bin)
	if err != nil {
		t.Fatal(err)
	}
	fm := newFakeMux()
	srv := NewServer("test", st, config.DefaultConfig(), dc, fm)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()

	client := NewIPCClient(store.SocketPath(dataDir))
	if client.HTTP.Timeout != 0 {
		t.Fatalf("expected IPCClient HTTP.Timeout=0 (controlled by request ctx), got %v", client.HTTP.Timeout)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if hr, ok := client.Health(ctx); ok && hr.APIVersion == DaemonAPIVersion {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("daemon failed to become healthy")
		}
		time.Sleep(20 * time.Millisecond)
	}

	// 1. Fork succeeds without calling `worktree list --thread th_child`, preserves primary order and RepoPaths,
	//    and adopts the child's newly forked refs from `thread mount`.
	var forked ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+parent.ID+"/fork", ForkWorktreeRequest{
		Name:    "Child Multi",
		OpenTab: false,
	}, &forked); err != nil {
		t.Fatalf("fork failed: %v", err)
	}
	child := forked.Node.Node
	if child.WorktreeRef != "wt-1#t=1.20" || len(child.Worktrees) != 2 {
		t.Fatalf("unexpected child worktrees after fork: ref=%q worktrees=%+v", child.WorktreeRef, child.Worktrees)
	}
	if child.Worktrees[0].RepoName != "FastGPT" || child.Worktrees[0].RepoPath != "/Volumes/Code/FastGPT" || child.Worktrees[0].WorktreeRef != "wt-1#t=1.20" || child.Worktrees[0].MountDir != mnt1 {
		t.Fatalf("primary child worktree mismatch: %+v", child.Worktrees[0])
	}
	if child.Worktrees[1].RepoName != "fastgpt-pro" || child.Worktrees[1].RepoPath != "/Volumes/Code/FastGPT/pro" || child.Worktrees[1].WorktreeRef != "wt-2#t=2.20" || child.Worktrees[1].MountDir != mnt2 {
		t.Fatalf("secondary child worktree mismatch: %+v", child.Worktrees[1])
	}

	// 2. Unmount child, clear mount log, and fire two concurrent focus calls:
	//    caller 1 times out at 100ms, caller 2 waits 5s and succeeds with only 1 `thread mount` process spawned.
	if err := client.PostJSON(ctx, "/api/worktrees/"+child.ID+"/unmount", nil, nil); err != nil {
		t.Fatalf("unmount child failed: %v", err)
	}
	if err := os.WriteFile(mountLog, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	errCh1 := make(chan error, 1)
	errCh2 := make(chan error, 1)
	go func() {
		shortCtx, shortCancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer shortCancel()
		errCh1 <- client.PostJSON(shortCtx, "/api/worktrees/"+child.ID+"/focus", FocusWorktreeRequest{}, nil)
	}()
	go func() {
		longCtx, longCancel := context.WithTimeout(ctx, 5*time.Second)
		defer longCancel()
		var resp ActionNodeResponse
		errCh2 <- client.PostJSON(longCtx, "/api/worktrees/"+child.ID+"/focus", FocusWorktreeRequest{}, &resp)
	}()

	if err1 := <-errCh1; err1 == nil {
		t.Fatal("expected short-timeout focus caller 1 to fail with timeout")
	}
	if err2 := <-errCh2; err2 != nil {
		t.Fatalf("expected long-timeout focus caller 2 to succeed despite caller 1 cancellation: %v", err2)
	}

	logRaw, err := os.ReadFile(mountLog)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Fields(strings.TrimSpace(string(logRaw)))
	mountCount := strings.Count(string(logRaw), "mount th_child")
	if mountCount != 1 {
		t.Fatalf("expected exactly 1 in-flight thread mount invocation, got %d (fields=%v, raw=%q)", mountCount, lines, string(logRaw))
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("daemon exited with error: %v", err)
	}
}

func TestMergeDetectsBrokenLineageAndSilentSkip(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	modeFile := filepath.Join(tmp, "mode")
	callLog := filepath.Join(tmp, "calls.log")
	mergedMarker := filepath.Join(tmp, "worktree_merged")
	parentMount := filepath.Join(tmp, "mnt-parent")
	childMount := filepath.Join(tmp, "mnt-child")
	for _, dir := range []string{parentMount, childMount} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	bin := filepath.Join(tmp, "delta")
	script := `#!/bin/sh
set -eu
if [ "${1:-}" = "--json" ]; then
  shift
fi
echo "$*" >> "` + callLog + `"
MODE=$(cat "` + modeFile + `" 2>/dev/null || echo "uptodate")
case "$1 $2" in
  "worktree diff")
    case "$MODE" in
      lineage)
        echo '{"error":{"code":"worktree_merge_failed","message":"timeline TimelineId(a.1) and timeline TimelineId(b.2) have no common lineage","retryable":false}}' >&2
        exit 1
        ;;
      fallback)
        if [ -f "` + mergedMarker + `" ]; then
          printf '%s\n' '{"operation":"diffed","source":"wt#t=2","destination":"wt#t=1","destination_version":"ver.2","files":[],"patch":"","conflicting_paths":[]}'
        else
          printf '%s\n' '{"operation":"diffed","source":"wt#t=2","destination":"wt#t=1","destination_version":"ver.1","files":[{"path":"ui.go","renamed_from":null,"status":"modified","content":{"kind":"text","added":3,"deleted":1}}],"patch":"diff --git a/ui.go b/ui.go\n+ui","conflicting_paths":[]}'
        fi
        ;;
      stuck)
        printf '%s\n' '{"operation":"diffed","source":"wt#t=2","destination":"wt#t=1","destination_version":"ver.1","files":[{"path":"ui.go","renamed_from":null,"status":"modified","content":{"kind":"text","added":3,"deleted":1}}],"patch":"diff --git a/ui.go b/ui.go\n+ui","conflicting_paths":[]}'
        ;;
      uptodate)
        printf '%s\n' '{"operation":"diffed","source":"wt#t=2","destination":"wt#t=1","destination_version":"ver.2","files":[],"patch":"","conflicting_paths":[]}'
        ;;
      *)
        exit 1
        ;;
    esac
    ;;
  "worktree merge")
    if [ "$MODE" = "fallback" ]; then
      touch "` + mergedMarker + `"
      echo '{"operation":"merged","merged_version":"ver.2"}'
    else
      echo '{"operation":"merged"}'
    fi
    ;;
  "thread merge")
    echo '{"operation":"merged"}'
    ;;
  "thread mount")
    THREAD="$3"
    OWNER="$5"
    trap 'exit 0' TERM INT
    echo '{"operation":"mounted","thread_id":"'"$THREAD"'","owner":"'"$OWNER"'","directory":"` + parentMount + `","worktrees":[{"reference":"wt-1#t=1","name":"delta-mux","directory":"` + parentMount + `","state":"active"}]}'
    while true; do sleep 1; done
    ;;
  *)
    echo '{"error":{"code":"unknown","message":"unexpected: '"$*"'"}}'
    exit 1
    ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	parent, err := st.Upsert(store.WorktreeNode{
		ID:          "wt_parent",
		Name:        "parent",
		RepoName:    "delta-mux",
		ThreadID:    "th_parent",
		WorktreeRef: "wt-1#t=1",
		Worktrees: []store.AttachedWorktree{
			{RepoName: "delta-mux", WorktreeRef: "wt-1#t=1", MountDir: parentMount},
		},
		TabName: "delta-mux/parent",
		Preset:  "shell",
		Source:  "local",
	})
	if err != nil {
		t.Fatal(err)
	}
	child, err := st.Upsert(store.WorktreeNode{
		ID:          "wt_child",
		ParentID:    parent.ID,
		Name:        "child",
		RepoName:    "delta-mux",
		ThreadID:    "th_child",
		WorktreeRef: "wt-1#t=2",
		MountDir:    childMount,
		Worktrees: []store.AttachedWorktree{
			{RepoName: "delta-mux", WorktreeRef: "wt-1#t=2", MountDir: childMount},
		},
		TabName: "delta-mux/child",
		Preset:  "shell",
		Source:  "local",
	})
	if err != nil {
		t.Fatal(err)
	}

	dc, err := delta.NewClient(bin)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer("test", st, config.DefaultConfig(), dc, newFakeMux())
	defer srv.stopAllMounts()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	resetCase := func(mode string) {
		t.Helper()
		_ = os.Remove(mergedMarker)
		if err := os.WriteFile(callLog, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(modeFile, []byte(mode), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Broken lineage fails before `thread merge` and mentions child checkout path.
	resetCase("lineage")
	if _, err := srv.mergeWorktree(ctx, child.ID); err == nil {
		t.Fatal("expected broken lineage error, got nil")
	} else if !strings.Contains(err.Error(), "no common lineage") ||
		!strings.Contains(err.Error(), "nothing was merged") ||
		!strings.Contains(err.Error(), childMount) {
		t.Fatalf("unexpected broken lineage error: %v", err)
	}
	callsRaw, _ := os.ReadFile(callLog)
	if strings.Contains(string(callsRaw), "thread merge") {
		t.Fatalf("expected thread merge not to run on broken lineage, calls=%q", string(callsRaw))
	}

	// 2. Silent skip by `thread merge` is detected and recovered via `worktree merge` fallback.
	resetCase("fallback")
	resp, err := srv.mergeWorktree(ctx, child.ID)
	if err != nil {
		t.Fatalf("expected fallback merge to succeed, got %v", err)
	}
	if !resp.Merged || !strings.Contains(resp.Notice, "fallback") {
		t.Fatalf("unexpected fallback merge response: %+v", resp)
	}
	callsRaw, _ = os.ReadFile(callLog)
	if !strings.Contains(string(callsRaw), "thread merge") || !strings.Contains(string(callsRaw), "worktree merge") {
		t.Fatalf("expected both thread merge and worktree merge calls, calls=%q", string(callsRaw))
	}

	// 3. Silent skip where fallback also leaves parent timeline unchanged fails loudly instead of false-positive.
	resetCase("stuck")
	if _, err := srv.mergeWorktree(ctx, child.ID); err == nil {
		t.Fatal("expected error when parent timeline remains unchanged, got nil")
	} else if !strings.Contains(err.Error(), "parent timeline unchanged") || !strings.Contains(err.Error(), childMount) {
		t.Fatalf("unexpected unchanged-parent error: %v", err)
	}

	// 4. Already up to date succeeds without invoking `worktree merge`.
	resetCase("uptodate")
	resp, err = srv.mergeWorktree(ctx, child.ID)
	if err != nil {
		t.Fatalf("expected up-to-date merge to succeed, got %v", err)
	}
	if !resp.Merged || !strings.Contains(resp.Notice, "Already up to date") {
		t.Fatalf("unexpected up-to-date merge response: %+v", resp)
	}
	callsRaw, _ = os.ReadFile(callLog)
	if strings.Contains(string(callsRaw), "worktree merge") {
		t.Fatalf("expected no worktree merge fallback when already up to date, calls=%q", string(callsRaw))
	}
}

func TestArchiveParentCascadesToDescendants(t *testing.T) {
	t.Setenv("DELTA_MUX_CONFIG", filepath.Join(t.TempDir(), "config.toml"))
	dataDir := t.TempDir()
	mountRoot := filepath.Join(t.TempDir(), "mnt")
	if err := os.MkdirAll(mountRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	archiveLog := filepath.Join(t.TempDir(), "archive.log")
	archivedState := filepath.Join(t.TempDir(), "archived.state")
	bin := filepath.Join(t.TempDir(), "delta")
	script := `#!/bin/sh
set -eu
if [ "$1" = "--json" ]; then shift; fi
CMD="$1 ${2:-}"
is_arch() {
  if [ -f "` + archivedState + `" ] && grep -qx "$1" "` + archivedState + `"; then
    echo "true"
  else
    echo "false"
  fi
}
case "$CMD" in
  "thread tree")
    printf '{"root_id":"th_root","root_name":"Root","threads":[{"id":"th_root","parent_id":"","name":"Root","archived":%s},{"id":"th_c1","parent_id":"th_root","name":"Child 1","archived":%s},{"id":"th_gc1","parent_id":"th_c1","name":"Grandchild 1","archived":%s},{"id":"th_c2","parent_id":"th_root","name":"Child 2","archived":true},{"id":"th_gc2","parent_id":"th_c2","name":"Grandchild 2","archived":%s},{"id":"th_c3","parent_id":"th_root","name":"Child 3","archived":%s},{"id":"th_remote_sub","parent_id":"th_root","name":"Remote Sub","archived":%s},{"id":"th_remote_arch","parent_id":"th_root","name":"Remote Archived","archived":true}],"next_cursor":null}\n' \
      "$(is_arch th_root)" "$(is_arch th_c1)" "$(is_arch th_gc1)" "$(is_arch th_gc2)" "$(is_arch th_c3)" "$(is_arch th_remote_sub)"
    ;;
  "thread archive")
    echo "$3" >> "` + archiveLog + `"
    if [ "$3" = "th_fail_child" ]; then
      echo '{"error":{"code":"err","message":"simulated remote failure"}}' >&2
      exit 1
    fi
    echo "$3" >> "` + archivedState + `"
    echo '{"operation":"archived"}'
    ;;
  "thread mount")
    THREAD="$3"
    OWNER="$5"
    trap 'exit 0' TERM INT
    echo '{"operation":"mounted","thread_id":"'"$THREAD"'","owner":"'"$OWNER"'","directory":"` + mountRoot + `","worktrees":[{"reference":"wt#t=1","name":"repo","directory":"` + mountRoot + `","state":"active"}]}'
    while true; do sleep 1; done
    ;;
  *)
    echo '{"error":{"code":"unknown","message":"unexpected: '"$*"'"}}' >&2
    exit 1
    ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	dc, err := delta.NewClient(bin)
	if err != nil {
		t.Fatal(err)
	}
	fm := newFakeMux()
	srv := NewServer("test", st, config.DefaultConfig(), dc, fm)
	defer srv.stopAllMounts()

	mustUpsert := func(n store.WorktreeNode) store.WorktreeNode {
		t.Helper()
		saved, err := st.Upsert(n)
		if err != nil {
			t.Fatal(err)
		}
		if !saved.Archived {
			if err := os.MkdirAll(store.NodeEnvDir(dataDir), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(store.NodeDirsFile(dataDir, saved.ID), []byte(mountRoot+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			fm.tabs[saved.TabName] = "tab-" + saved.ID
		}
		return saved
	}

	root := mustUpsert(store.WorktreeNode{ID: "n_root", Name: "Root", RepoName: "repo", ThreadID: "th_root", TabName: "repo/root", AutoMount: true})
	c1 := mustUpsert(store.WorktreeNode{ID: "n_c1", ParentID: root.ID, Name: "Child 1", RepoName: "repo", ThreadID: "th_c1", TabName: "repo/c1", AutoMount: true})
	gc1 := mustUpsert(store.WorktreeNode{ID: "n_gc1", ParentID: c1.ID, Name: "Grandchild 1", RepoName: "repo", ThreadID: "th_gc1", TabName: "repo/gc1", AutoMount: true})
	c2 := mustUpsert(store.WorktreeNode{ID: "n_c2", ParentID: root.ID, Name: "Child 2", RepoName: "repo", ThreadID: "th_c2", TabName: "repo/c2", Archived: true})
	gc2 := mustUpsert(store.WorktreeNode{ID: "n_gc2", ParentID: c2.ID, Name: "Grandchild 2", RepoName: "repo", ThreadID: "th_gc2", TabName: "repo/gc2", AutoMount: true})
	// c3 has no local ParentID yet, but Delta's thread tree links th_c3 -> th_root.
	c3 := mustUpsert(store.WorktreeNode{ID: "n_c3", Name: "Child 3", RepoName: "repo", ThreadID: "th_c3", TabName: "repo/c3", AutoMount: true})
	other := mustUpsert(store.WorktreeNode{ID: "n_other", Name: "Other Root", RepoName: "repo", ThreadID: "th_other", TabName: "repo/other", AutoMount: true})

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Mount root, c1, gc1, and c3 so we verify mounts stop on cascade archive.
	for _, n := range []store.WorktreeNode{root, c1, gc1, c3} {
		if _, err := srv.ensureMounted(ctx, n); err != nil {
			t.Fatalf("mount %s failed: %v", n.ID, err)
		}
	}

	// 1. Archiving branch c1 cascades to gc1 ONLY (never touches parent root, siblings, or unrelated nodes).
	respBranch, err := srv.archiveWorktree(ctx, c1.ID)
	if err != nil {
		t.Fatalf("archive c1 failed: %v", err)
	}
	if !respBranch.Node.Node.Archived || len(respBranch.ArchivedChildren) != 1 || respBranch.ArchivedChildren[0].Node.ID != gc1.ID {
		t.Fatalf("unexpected branch archive response: %+v", respBranch)
	}
	if len(respBranch.ArchivedSubthreadIDs) != 0 {
		t.Fatalf("expected no remote subthreads for c1, got %v", respBranch.ArchivedSubthreadIDs)
	}
	if srv.isMounted(c1.ID) || srv.isMounted(gc1.ID) {
		t.Fatal("expected c1 and gc1 mounts to be stopped")
	}
	if !srv.isMounted(root.ID) || !srv.isMounted(c3.ID) {
		t.Fatal("expected root and sibling c3 to remain mounted")
	}
	if gotRoot, _ := st.Get(root.ID); gotRoot.Archived {
		t.Fatal("parent root must not be archived when archiving child c1")
	}
	if gotGC2, _ := st.Get(gc2.ID); gotGC2.Archived {
		t.Fatal("cousin gc2 must not be archived when archiving c1")
	}
	if _, err := os.Stat(store.NodeDirsFile(dataDir, gc1.ID)); !os.IsNotExist(err) {
		t.Fatalf("expected gc1 dirs file removed, err=%v", err)
	}
	branchLogRaw, _ := os.ReadFile(archiveLog)
	branchOrder := strings.Fields(string(branchLogRaw))
	if len(branchOrder) != 2 || branchOrder[0] != "th_gc1" || branchOrder[1] != "th_c1" {
		t.Fatalf("expected post-order archive [th_gc1 th_c1], got %v", branchOrder)
	}

	// 2. Archiving root cascades to gc2 (through archived intermediate c2), c3 (discovered via Delta thread tree),
	// and th_remote_sub (Delta-only unarchived subthread), while skipping already-archived c1/gc1/c2/th_remote_arch
	// and leaving unrelated other untouched.
	if err := os.WriteFile(archiveLog, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	respRoot, err := srv.archiveWorktree(ctx, root.ID)
	if err != nil {
		t.Fatalf("archive root failed: %v", err)
	}
	if !respRoot.Node.Node.Archived || respRoot.Node.Mounted {
		t.Fatalf("expected archived & unmounted root: %+v", respRoot)
	}
	archivedChildIDs := make(map[string]bool, len(respRoot.ArchivedChildren))
	for _, ch := range respRoot.ArchivedChildren {
		archivedChildIDs[ch.Node.ID] = true
		if !ch.Node.Archived || ch.Node.AutoMount {
			t.Fatalf("expected archived child view: %+v", ch)
		}
	}
	if len(archivedChildIDs) != 2 || !archivedChildIDs[gc2.ID] || !archivedChildIDs[c3.ID] {
		t.Fatalf("expected archived children [n_gc2, n_c3], got %+v", respRoot.ArchivedChildren)
	}
	if len(respRoot.ArchivedSubthreadIDs) != 1 || respRoot.ArchivedSubthreadIDs[0] != "th_remote_sub" {
		t.Fatalf("expected ArchivedSubthreadIDs=[th_remote_sub], got %v", respRoot.ArchivedSubthreadIDs)
	}
	if srv.isMounted(root.ID) || srv.isMounted(c3.ID) {
		t.Fatal("expected root and c3 mounts to be stopped")
	}
	if gotOther, _ := st.Get(other.ID); gotOther.Archived {
		t.Fatal("unrelated other root must remain unarchived")
	}
	for _, closedName := range []string{"repo/root", "repo/c1", "repo/gc1", "repo/gc2", "repo/c3"} {
		if _, open := fm.tabs[closedName]; open {
			t.Fatalf("expected tab %q to be closed", closedName)
		}
	}
	if _, open := fm.tabs["repo/other"]; !open {
		t.Fatal("expected unrelated tab repo/other to remain open")
	}
	rootLogRaw, _ := os.ReadFile(archiveLog)
	rootOrder := strings.Fields(string(rootLogRaw))
	// Expected: gc2, c3, th_remote_sub archived before th_root; already-archived c1/gc1/c2/th_remote_arch skipped.
	if len(rootOrder) != 4 || rootOrder[len(rootOrder)-1] != "th_root" {
		t.Fatalf("expected 4 Delta archive calls ending with th_root, got %v", rootOrder)
	}
	seenRootArchived := map[string]bool{}
	for _, tid := range rootOrder {
		seenRootArchived[tid] = true
	}
	for _, want := range []string{"th_gc2", "th_c3", "th_remote_sub", "th_root"} {
		if !seenRootArchived[want] {
			t.Fatalf("expected %q to be archived in Delta, got %v", want, rootOrder)
		}
	}
	for _, unwanted := range []string{"th_c1", "th_gc1", "th_c2", "th_remote_arch", "th_other"} {
		if seenRootArchived[unwanted] {
			t.Fatalf("did not expect %q to be archived on root cascade, got %v", unwanted, rootOrder)
		}
	}

	// 3. Partial Delta failure on a child still archives locally, continues to parent, and reports notice.
	failParent := mustUpsert(store.WorktreeNode{ID: "n_fp", Name: "Fail Parent", RepoName: "repo", ThreadID: "th_fp", TabName: "repo/fp"})
	failChild := mustUpsert(store.WorktreeNode{ID: "n_fc", ParentID: failParent.ID, Name: "Fail Child", RepoName: "repo", ThreadID: "th_fail_child", TabName: "repo/fc"})
	respPartial, err := srv.archiveWorktree(ctx, failParent.ID)
	if err != nil {
		t.Fatalf("partial archive should not fail locally: %v", err)
	}
	if !respPartial.Node.Node.Archived {
		t.Fatal("expected failParent archived locally")
	}
	if gotFC, _ := st.Get(failChild.ID); !gotFC.Archived {
		t.Fatal("expected failChild archived locally despite Delta error")
	}
	if !strings.Contains(respPartial.Notice, "Fail Child") {
		t.Fatalf("expected notice to mention failed child, got %q", respPartial.Notice)
	}
}

func TestCollectLocalDescendantsCycleSafe(t *testing.T) {
	nodes := []store.WorktreeNode{
		{ID: "a", ParentID: "b"},
		{ID: "b", ParentID: "a"},
		{ID: "c", ParentID: "b"},
	}
	got := collectLocalDescendants(nodes, "a")
	if len(got) != 2 || got[0].ID != "c" || got[1].ID != "b" {
		t.Fatalf("expected cycle-safe post-order [c b], got %+v", got)
	}
}

func TestDaemonDynamicMuxReload(t *testing.T) {
	dataDir := t.TempDir()
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	t.Setenv("DELTA_MUX_CONFIG", cfgPath)

	cfg := config.DefaultConfig()
	if err := config.SaveTo(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	launcherDir := store.LauncherDir(dataDir)
	initialDrv := mux.NewZellijDriver("/bin/true", cfg.ZellijSession, launcherDir)
	srv := NewServer("test", st, cfg, nil, initialDrv)
	srv.EnableConfigMuxReload(launcherDir)

	if srv.currentMux().Name() != mux.BackendZellij {
		t.Fatalf("expected initial mux=zellij, got %q", srv.currentMux().Name())
	}
	if !strings.Contains(srv.noActiveSessionNotice(), "Zellij") {
		t.Fatalf("expected Zellij notice, got %q", srv.noActiveSessionNotice())
	}

	// Update config.toml to switch backend to Herdr and bump mtime so reload triggers immediately.
	cfg.Mux = config.MuxHerdr
	cfg.HerdrSession = "agents"
	if err := config.SaveTo(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(cfgPath, future, future); err != nil {
		t.Fatal(err)
	}

	reloaded := srv.currentMux()
	if reloaded.Name() != mux.BackendHerdr {
		t.Fatalf("expected reloaded mux=herdr, got %q", reloaded.Name())
	}
	if hd, ok := reloaded.(*mux.HerdrDriver); !ok || hd.Session() != "agents" {
		t.Fatalf("expected HerdrDriver with session=agents, got %T (%v)", reloaded, reloaded)
	}
	if !strings.Contains(srv.noActiveSessionNotice(), "Herdr") {
		t.Fatalf("expected Herdr notice after reload, got %q", srv.noActiveSessionNotice())
	}

	// Switch backend to Herdr.app and verify hot reload again.
	cfg.Mux = config.MuxHerdrApp
	if err := config.SaveTo(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	future2 := future.Add(2 * time.Second)
	if err := os.Chtimes(cfgPath, future2, future2); err != nil {
		t.Fatal(err)
	}
	reloadedApp := srv.currentMux()
	if reloadedApp.Name() != mux.BackendHerdrApp {
		t.Fatalf("expected reloaded mux=herdr-app, got %q", reloadedApp.Name())
	}
	if !strings.Contains(srv.noActiveSessionNotice(), "Herdr.app") {
		t.Fatalf("expected Herdr.app notice after reload, got %q", srv.noActiveSessionNotice())
	}
}

