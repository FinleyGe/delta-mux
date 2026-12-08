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
	"github.com/FinleyGe/delta-mux/internal/store"
)

type fakeMux struct {
	mu       sync.Mutex
	tabs     map[string]string
	closed   []string
	lastSpec mux.TabSpec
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
func (f *fakeMux) FocusTab(_ context.Context, _ mux.TabHandle) error { return nil }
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
  "thread show")
    echo '[{"id":"th_root","name":"OAuth","transcript":"USER: build oauth"}]'
    ;;
  "thread archive")
    echo '{"operation":"archived"}'
    ;;
  "thread mount")
    THREAD="$3"
    OWNER="$5"
    trap 'exit 0' TERM INT
    echo '{"operation":"mounted","thread_id":"'"$THREAD"'","owner":"'"$OWNER"'","directory":"` + mountRoot + `","worktrees":[{"reference":"wt-root#t=1.10","name":"FastGPT","directory":"` + repoMount + `","state":"active"}]}'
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
