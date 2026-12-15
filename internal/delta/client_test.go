package delta

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeFakeDelta(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	logFile := filepath.Join(dir, "invocations.log")
	bin := filepath.Join(dir, "delta")
	script := `#!/bin/sh
set -eu
echo "ENV_CUR=${DELTA_CURRENT_THREAD_ID:-} ARGS=$*" >> "` + logFile + `"

if [ "$1" = "open" ]; then
  exit 0
fi

if [ "$1" = "--json" ]; then
  shift
fi

case "$1 $2" in
  "org list")
    printf '%s\n' '{"operation":"listed","organizations":[{"id":"org_current","name":"Mine","current":true},{"id":"org_other","name":"Other","current":false}]}'
    ;;
  "thread contract")
    echo '{"operation":"contract","min":8,"max":14}'
    ;;
  "thread tree")
    if echo "$*" | grep -q -- "--cursor 1"; then
      printf '%s\n' '{"root_id":"th_root_1","root_name":"Root","threads":[{"id":"th_child_2","parent_id":"th_root_1","name":"Child 2","archived":false}],"next_cursor":null}'
    else
      printf '%s\n' '{"root_id":"th_root_1","root_name":"Root","threads":[{"id":"th_child_1","parent_id":"th_root_1","name":"Child 1","archived":false}],"next_cursor":1}'
    fi
    ;;
  "worktree create")
    echo '{"operation":"created","reference":"wt-uuid#t=1.100"}'
    ;;
  "worktree attach")
    echo '{"operation":"attached"}'
    ;;
  "worktree detach")
    echo '{"operation":"detached"}'
    ;;
  "worktree list")
    echo '{"operation":"listed","worktrees":[{"reference":"wt-uuid#t=1.200","repository":"FastGPT","timeline":"1.200","directories":[]}],"managed_checkouts":[]}'
    ;;
  "worktree diff")
    printf '%s\n' '{"operation":"diffed","source":"wt-uuid#t=1.200","destination":"wt-uuid#t=1.100","source_version":"v2","destination_version":"v1","files":[{"path":"a.go","renamed_from":null,"status":"modified","content":{"kind":"text","added":3,"deleted":1}}],"patch":"diff --git a/a.go b/a.go\n+hello","conflicting_paths":["a.go"],"kept_destination_git_state":false,"edits_left_in_source":[]}'
    ;;
  "thread create")
    printf '%s\n' '{"operation":"created","thread_id":"th_root_1"}'
    ;;
  "thread fork")
    printf '%s\n' '{"operation":"forked","thread_id":"th_child_1","reference":"delta://thread/th_child_1"}'
    ;;
  "thread merge")
    printf '%s\n' '{"operation":"merged","conflicting_paths":[]}'
    ;;
  "thread send")
    printf '%s\n' '{"operation":"sent"}'
    ;;
  "thread show")
    printf '%s\n' '[{"id":"th_root_1","name":"Root","transcript":"USER: hello\nAGENT: world"}]'
    ;;
  "thread archive")
    echo '{"operation":"archived"}'
    ;;
  "thread mount")
    trap 'exit 0' TERM INT
    echo '{"operation":"mounted","thread_id":"th_root_1","owner":"owner-1","directory":"/tmp/mount-root","worktrees":[{"reference":"wt-uuid#t=1.100","name":"FastGPT","directory":"/tmp/mount-root/FastGPT","state":"active"}]}'
    while true; do sleep 1; done
    ;;
  *)
    echo '{"error":{"code":"unknown_cmd","message":"unexpected args: '"$*"'"}}'
    exit 1
    ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, logFile
}

func TestClientCommandsAndEnvCleaning(t *testing.T) {
	bin, logFile := writeFakeDelta(t)
	t.Setenv("DELTA_CURRENT_THREAD_ID", "should-be-stripped")

	c, err := NewClient(bin)
	if err != nil {
		t.Fatalf("NewClient failed: %v", err)
	}
	ctx := context.Background()

	contract, err := c.Contract(ctx)
	if err != nil || ValidateContract(contract) != nil {
		t.Fatalf("Contract failed: %+v %v", contract, err)
	}

	wt, err := c.WorktreeCreate(ctx, "/Volumes/Code/FastGPT", "HEAD")
	if err != nil || wt.Reference != "wt-uuid#t=1.100" {
		t.Fatalf("WorktreeCreate failed: %+v %v", wt, err)
	}

	th, err := c.ThreadCreate(ctx, "Root", "private", "")
	if err != nil || th.EffectiveThreadID() != "th_root_1" {
		t.Fatalf("ThreadCreate failed: %+v %v", th, err)
	}

	tree, err := c.ThreadTreeAll(ctx, "th_root_1")
	if err != nil || len(tree.Threads) != 2 {
		t.Fatalf("ThreadTreeAll pagination failed: %+v %v", tree, err)
	}

	fork, err := c.ThreadForkSubthread(ctx, "th_root_1", "Child")
	if err != nil || fork.EffectiveThreadID() != "th_child_1" {
		t.Fatalf("ThreadForkSubthread failed: %+v %v", fork, err)
	}

	diff, err := c.WorktreeDiffMerge(ctx, "wt-uuid#t=1.200", "wt-uuid#t=1.100")
	if err != nil {
		t.Fatalf("WorktreeDiffMerge failed: %v", err)
	}
	if len(diff.Files) != 1 || len(diff.ConflictingPaths) != 1 || diff.Files[0].Content.Added != 3 {
		t.Fatalf("unexpected diff result: %+v", diff)
	}

	summary, err := c.ThreadShowSummarize(ctx, "th_root_1")
	if err != nil || !strings.Contains(summary.Transcript, "hello") {
		t.Fatalf("ThreadShowSummarize failed: %+v %v", summary, err)
	}

	if err := c.Open(ctx, "th_root_1"); err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	if _, err := c.WorktreeDetach(ctx, "wt-uuid#t=1.100", "th_root_1"); err != nil {
		t.Fatalf("WorktreeDetach failed: %v", err)
	}
	if got := WorktreeBaseID("wt-uuid#t=1.100"); got != "wt-uuid" {
		t.Fatalf("WorktreeBaseID = %q, want wt-uuid", got)
	}
	if got := WorktreeBaseID("wt-uuid"); got != "wt-uuid" {
		t.Fatalf("WorktreeBaseID bare = %q, want wt-uuid", got)
	}

	// Verify exact invocations and stripped DELTA_CURRENT_THREAD_ID.
	logBytes, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	logText := string(logBytes)
	if strings.Contains(logText, "should-be-stripped") {
		t.Fatalf("DELTA_CURRENT_THREAD_ID leaked into subprocess:\n%s", logText)
	}
	if !strings.Contains(logText, "ARGS=open delta://thread/th_root_1") {
		t.Fatalf("expected `open` without --json:\n%s", logText)
	}
	if !strings.Contains(logText, "ARGS=--json worktree diff --merge wt-uuid#t=1.200 wt-uuid#t=1.100") {
		t.Fatalf("unexpected worktree diff arg order:\n%s", logText)
	}
	if !strings.Contains(logText, "ARGS=--json thread create --title Root --organization org_current --visibility private") {
		t.Fatalf("expected ThreadCreate to auto-resolve --organization:\n%s", logText)
	}
	if strings.Contains(logText, "--shared-worktrees") {
		t.Fatalf("fork must never pass --shared-worktrees:\n%s", logText)
	}
}

func TestMountProcessLifecycle(t *testing.T) {
	bin, _ := writeFakeDelta(t)
	c, err := NewClient(bin)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	mp, err := c.StartThreadMount(ctx, "th_root_1", "owner-1", false)
	if err != nil {
		t.Fatalf("StartThreadMount failed: %v", err)
	}
	if got := mp.PrimaryWorktreeDir(); got != "/tmp/mount-root/FastGPT" {
		t.Fatalf("expected repo checkout dir, got %q", got)
	}
	if err := mp.Stop(3 * time.Second); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
}

func TestThreadUpdateTitle(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "title.log")
	script := filepath.Join(dir, "delta")
	body := `#!/bin/sh
echo "ARGS=$*" >> "` + logFile + `"
if [ "$1" = "--json" ]; then shift; fi
if [ "$1" = "thread" ] && [ "$2" = "status" ]; then
  printf '%s\n' '{"operation":"status","thread_id":"th_1","producer":{"source":"delta-mux","external_id":"title-sync-th_1","next_sequence":3}}'
  exit 0
fi
if [ "$1" = "thread" ] && [ "$2" = "append" ]; then
  STDIN_DATA="$(cat)"
  echo "STDIN=$STDIN_DATA" >> "` + logFile + `"
  printf '%s\n' '{"operation":"appended","thread_id":"th_1","sequence":3,"next_sequence":4,"disposition":"recorded","turn_sequence":null}'
  exit 0
fi
exit 1
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	c, err := NewClient(script)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.ThreadUpdateTitle(context.Background(), "th_1", "Auto Title"); err != nil {
		t.Fatalf("ThreadUpdateTitle failed: %v", err)
	}
	rawLog, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	logText := string(rawLog)
	if !strings.Contains(logText, "ARGS=--json thread status th_1 --source delta-mux --external-id title-sync-th_1") {
		t.Fatalf("expected thread status call:\n%s", logText)
	}
	if !strings.Contains(logText, "ARGS=--json thread append th_1 --source delta-mux --external-id title-sync-th_1 --acknowledge local") {
		t.Fatalf("expected thread append call:\n%s", logText)
	}
	if !strings.Contains(logText, `"sequence":3`) || !strings.Contains(logText, `"sessionUpdate":"session_info_update"`) || !strings.Contains(logText, `"title":"Auto Title"`) {
		t.Fatalf("unexpected append stdin payload:\n%s", logText)
	}
	if strings.Contains(logText, "turnSequence") {
		t.Fatalf("session_info_update must not include turnSequence:\n%s", logText)
	}
}
