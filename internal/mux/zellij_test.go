package mux

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestZellijDriverActionsWithFakeBinary(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "zellij.log")
	fakeBin := filepath.Join(dir, "zellij")
	script := `#!/bin/sh
set -eu
echo "$*" >> "` + logFile + `"
if [ "$1" = "list-sessions" ]; then
  echo "delta-mux"
  exit 0
fi
if [ "$1" = "--session" ]; then
  shift 2
fi
if [ "$1" = "action" ]; then
  shift
fi
case "$1" in
  query-tab-names)
    echo "ExistingTab"
    ;;
  new-tab)
    echo "42"
    ;;
  go-to-tab-name|close-tab)
    exit 0
    ;;
esac
`
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	drv := NewZellijDriver(fakeBin, "delta-mux", filepath.Join(dir, "launchers"))
	ctx := context.Background()

	// Creating a brand-new tab invokes new-tab with launcher script and returns tab ID 42.
	handle, err := drv.EnsureTab(ctx, TabSpec{
		NodeID:  "wt_1",
		TabName: "FastGPT/OAuth",
		WorkDir: dir,
		Command: "agy",
		Env: map[string]string{
			"WT_DIR":       dir,
			"WT_THREAD_ID": "th_1",
		},
	})
	if err != nil {
		t.Fatalf("EnsureTab failed: %v", err)
	}
	if handle.ID != "42" || handle.Name != "FastGPT/OAuth" {
		t.Fatalf("unexpected handle: %+v", handle)
	}

	// Verify launcher script contents.
	launcherBytes, err := os.ReadFile(filepath.Join(dir, "launchers", "wt_1.sh"))
	if err != nil {
		t.Fatal(err)
	}
	launcher := string(launcherBytes)
	if !strings.Contains(launcher, "unset DELTA_CURRENT_THREAD_ID") || !strings.Contains(launcher, "export WT_THREAD_ID='th_1'") {
		t.Fatalf("unexpected launcher script:\n%s", launcher)
	}

	// Closing by tab ID passes --tab-id 42.
	if err := drv.CloseTab(ctx, handle); err != nil {
		t.Fatalf("CloseTab failed: %v", err)
	}
	logRaw, _ := os.ReadFile(logFile)
	if !strings.Contains(string(logRaw), "close-tab --tab-id 42") {
		t.Fatalf("expected close-tab --tab-id 42 in log:\n%s", string(logRaw))
	}
}

func TestWriteLauncherScriptEnvContract(t *testing.T) {
	dir := t.TempDir()
	drv := NewZellijDriver("/bin/true", "delta-mux", filepath.Join(dir, "launchers"))

	scriptPath, err := drv.WriteLauncherScript(TabSpec{
		NodeID:  "wt_contract",
		TabName: "FastGPT/Contract",
		WorkDir: dir,
		Command: "agy",
		Env: map[string]string{
			"WT_DIR":                  dir,
			"WT_THREAD_ID":            "th_contract",
			"WT_WORKTREE_REF":         "wt-1#t=1.10",
			"WT_REPO":                 "FastGPT",
			"WT_NAME":                 "Contract",
			"WT_TAG":                  "Feat",
			"DELTA_MUX_NODE_ID":       "wt_contract",
			"DELTA_MUX_MANAGED_MOUNT": "1",
			// Blocked Delta scoping vars must never be exported even if passed in Env.
			"DELTA_CURRENT_THREAD_ID": "th_leaked",
			"DELTA_CLI_INTEGRATION":   "1",
			"DELTA_THREAD_TITLE":      "Leaked Title",
		},
	})
	if err != nil {
		t.Fatalf("WriteLauncherScript failed: %v", err)
	}
	raw, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatal(err)
	}
	script := string(raw)

	wantLines := []string{
		"unset DELTA_CURRENT_THREAD_ID DELTA_CLI_INTEGRATION DELTA_THREAD_TITLE",
		"export DELTA_MUX_MANAGED_MOUNT='1'",
		"export DELTA_MUX_NODE_ID='wt_contract'",
		"export WT_DIR='" + dir + "'",
		"export WT_NAME='Contract'",
		"export WT_REPO='FastGPT'",
		"export WT_TAG='Feat'",
		"export WT_THREAD_ID='th_contract'",
		"export WT_WORKTREE_REF='wt-1#t=1.10'",
	}
	for _, want := range wantLines {
		if !strings.Contains(script, want) {
			t.Fatalf("launcher script missing %q:\n%s", want, script)
		}
	}

	for _, forbidden := range []string{
		"export DELTA_CURRENT_THREAD_ID=",
		"export DELTA_CLI_INTEGRATION=",
		"export DELTA_THREAD_TITLE=",
	} {
		if strings.Contains(script, forbidden) {
			t.Fatalf("launcher script leaked %q:\n%s", forbidden, script)
		}
	}

	// Verify DeltaMuxBin export and scoped SkipResumePrompt (applies to initial cmd only, not trailing interactive shell).
	noResumePath, err := drv.WriteLauncherScript(TabSpec{
		NodeID:           "wt_no_resume",
		TabName:          "FastGPT/New",
		WorkDir:          dir,
		Command:          "agy",
		ShimDir:          filepath.Join(dir, "shims"),
		ShellInitDir:     filepath.Join(dir, "shell"),
		DeltaMuxBin:      "/usr/local/bin/delta-mux",
		SkipResumePrompt: true,
	})
	if err != nil {
		t.Fatalf("WriteLauncherScript SkipResumePrompt failed: %v", err)
	}
	noResumeRaw, _ := os.ReadFile(noResumePath)
	noResumeScript := string(noResumeRaw)
	if !strings.Contains(noResumeScript, "export DELTA_MUX_BIN='/usr/local/bin/delta-mux'") {
		t.Fatalf("expected DELTA_MUX_BIN export:\n%s", noResumeScript)
	}
	if strings.Contains(noResumeScript, "export DELTA_MUX_NO_RESUME=") {
		t.Fatalf("DELTA_MUX_NO_RESUME must NOT be exported to trailing shell:\n%s", noResumeScript)
	}
	if !strings.Contains(noResumeScript, "DELTA_MUX_NO_RESUME=1 ") {
		t.Fatalf("expected inline DELTA_MUX_NO_RESUME=1 on initial command:\n%s", noResumeScript)
	}
}

func TestAttachCommandDoesNotInjectConfig(t *testing.T) {
	dir := t.TempDir()
	fakeBin := filepath.Join(dir, "zellij")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	drv := NewZellijDriver(fakeBin, "delta-mux", filepath.Join(dir, "launchers"))
	cmd, err := drv.AttachCommand()
	if err != nil {
		t.Fatalf("AttachCommand failed: %v", err)
	}
	got := strings.Join(cmd.Args, " ")
	if strings.Contains(got, "--config") {
		t.Fatalf("AttachCommand must not inject --config, got: %s", got)
	}
	if !strings.HasSuffix(got, "attach -c delta-mux") {
		t.Fatalf("unexpected AttachCommand args: %s", got)
	}
}

func TestRecommendedZellijLockedConfigValidatesWithRealZellij(t *testing.T) {
	bin, err := FindZellij()
	if err != nil {
		t.Skip("zellij not installed")
	}
	cfgPath := filepath.Join(t.TempDir(), "config.kdl")
	if err := os.WriteFile(cfgPath, []byte(RecommendedZellijLockedConfig()), 0o644); err != nil {
		t.Fatalf("write recommended config failed: %v", err)
	}
	cmd := exec.Command(bin, "--config", cfgPath, "setup", "--check")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("real zellij rejected recommended config: %v\n%s", err, string(out))
	}
}

func TestHasLockedDefaultMode(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want bool
	}{
		{name: "active", in: "default_mode \"locked\"\n", want: true},
		{name: "commented", in: "// default_mode \"locked\"\n", want: false},
		{name: "inline comment", in: "  default_mode \"locked\" // avoid conflicts\n", want: true},
		{name: "normal mode", in: "default_mode \"normal\"\n", want: false},
		{name: "empty", in: "", want: false},
	}
	for _, tc := range cases {
		if got := HasLockedDefaultMode(tc.in); got != tc.want {
			t.Fatalf("%s: HasLockedDefaultMode = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestNormalizeZellijEnvFixesNestedTmpDir(t *testing.T) {
	sysTmp := t.TempDir()
	nested := filepath.Join(sysTmp, "delta-terminal-ephemeral")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	got := normalizeZellijEnv([]string{"HOME=/Users/test", "TMPDIR=" + nested, "TMP=" + nested}, sysTmp)
	var foundTmp string
	for _, kv := range got {
		if strings.HasPrefix(kv, "TMPDIR=") {
			foundTmp = strings.TrimPrefix(kv, "TMPDIR=")
		}
	}
	if foundTmp != sysTmp {
		t.Fatalf("expected TMPDIR normalized to %q, got %q (env=%v)", sysTmp, foundTmp, got)
	}
}

func TestParsePaneID(t *testing.T) {
	cases := []struct {
		in     string
		wantID int
		wantOK bool
	}{
		{"0", 0, true},
		{"3", 3, true},
		{"terminal_12", 12, true},
		{"  terminal_7 ", 7, true},
		{"plugin_2", 0, false},
		{"-1", 0, false},
		{"", 0, false},
		{"abc", 0, false},
	}
	for _, tc := range cases {
		id, ok := ParsePaneID(tc.in)
		if ok != tc.wantOK || id != tc.wantID {
			t.Fatalf("ParsePaneID(%q) = (%d, %v), want (%d, %v)", tc.in, id, ok, tc.wantID, tc.wantOK)
		}
	}
}

func TestIsFloatingTUIPane(t *testing.T) {
	cases := []struct {
		name string
		pane PaneInfo
		want bool
	}{
		{
			name: "floating delta-mux tui command",
			pane: PaneInfo{ID: 1, IsFloating: true, TerminalCommand: "/Users/test/.local/bin/delta-mux tui --close-on-select"},
			want: true,
		},
		{
			name: "floating custom title with tui terminal_command",
			pane: PaneInfo{ID: 2, IsFloating: true, Title: "delta-mux", TerminalCommand: "delta-mux tui --close-on-select"},
			want: true,
		},
		{
			name: "floating fallback title match",
			pane: PaneInfo{ID: 3, IsFloating: true, Title: "/opt/bin/delta-mux tui"},
			want: true,
		},
		{
			name: "tiled delta-mux tui ignored",
			pane: PaneInfo{ID: 4, IsFloating: false, TerminalCommand: "/Users/test/.local/bin/delta-mux tui --close-on-select"},
			want: false,
		},
		{
			name: "floating fish shell ignored",
			pane: PaneInfo{ID: 5, IsFloating: true, TerminalCommand: "/opt/homebrew/bin/fish"},
			want: false,
		},
		{
			name: "floating plugin ignored",
			pane: PaneInfo{ID: 6, IsFloating: true, IsPlugin: true, Title: "delta-mux tui"},
			want: false,
		},
	}
	for _, tc := range cases {
		if got := IsFloatingTUIPane(tc.pane); got != tc.want {
			t.Fatalf("%s: IsFloatingTUIPane = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestZellijDriverListAndClosePanes(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "zellij.log")
	fakeBin := filepath.Join(dir, "zellij")
	script := `#!/bin/sh
set -eu
echo "$*" >> "` + logFile + `"
if [ "$1" = "list-sessions" ]; then
  printf 'delta-mux\n'
  exit 0
fi
if [ "$1" = "--session" ]; then
  shift 2
fi
if [ "$1" = "action" ]; then
  shift
fi
case "$1" in
  list-panes)
    printf '[{"id":1,"is_plugin":false,"is_floating":true,"exited":true,"is_held":true,"terminal_command":"/usr/local/bin/delta-mux tui --close-on-select","tab_id":0,"tab_name":"Tab #1"},{"id":2,"is_plugin":false,"is_floating":false,"exited":false,"is_held":false,"terminal_command":"/bin/zsh","tab_id":1,"tab_name":"work"}]\n'
    ;;
  close-pane)
    exit 0
    ;;
esac
`
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	drv := NewZellijDriver(fakeBin, "delta-mux", filepath.Join(dir, "launchers"))
	ctx := context.Background()

	panes, err := drv.ListPanes(ctx)
	if err != nil {
		t.Fatalf("ListPanes failed: %v", err)
	}
	if len(panes) != 2 {
		t.Fatalf("expected 2 panes, got %d", len(panes))
	}
	if !IsFloatingTUIPane(panes[0]) || !panes[0].Exited || !panes[0].IsHeld {
		t.Fatalf("unexpected pane[0]: %+v", panes[0])
	}
	if IsFloatingTUIPane(panes[1]) {
		t.Fatalf("pane[1] should not be classified as floating TUI: %+v", panes[1])
	}

	if err := drv.ClosePane(ctx, 1); err != nil {
		t.Fatalf("ClosePane failed: %v", err)
	}
	if err := drv.ClosePaneDetached(ctx, 7); err != nil {
		t.Fatalf("ClosePaneDetached failed: %v", err)
	}

	logRaw, _ := os.ReadFile(logFile)
	logStr := string(logRaw)
	if !strings.Contains(logStr, "close-pane --pane-id terminal_1") {
		t.Fatalf("expected ClosePane call for terminal_1 in log:\n%s", logStr)
	}
	if !strings.Contains(logStr, "close-pane --pane-id terminal_7") {
		t.Fatalf("expected ClosePaneDetached call for terminal_7 in log:\n%s", logStr)
	}
}

func TestWriteLauncherScriptMultiProjectUX(t *testing.T) {
	dir := t.TempDir()
	shimDir := filepath.Join(dir, "shims")
	shellDir := filepath.Join(dir, "shell")
	drv := NewZellijDriver("/bin/true", "delta-mux", filepath.Join(dir, "launchers"))

	scriptPath, err := drv.WriteLauncherScript(TabSpec{
		NodeID:         "wt_multi",
		TabName:        "agy-delta/Work",
		WorkDir:        "/Volumes/Code/agy-delta/.delta/worktrees/a/agy-delta",
		Command:        "",
		Env:            map[string]string{"DELTA_MUX_DIRS_FILE": filepath.Join(dir, "env", "wt_multi.dirs")},
		CDPathDirs:     []string{"/Volumes/Code/agy-delta/.delta/worktrees/a", "/Users/test/Library/Application Support/delta/worktrees/b"},
		ShimDir:        shimDir,
		ShellInitDir:   shellDir,
		ProjectNames:   []string{"agy-delta", "delta-mux"},
		CurrentProject: "agy-delta",
	})
	if err != nil {
		t.Fatalf("WriteLauncherScript failed: %v", err)
	}
	raw, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatal(err)
	}
	script := string(raw)
	for _, want := range []string{
		"export CDPATH='.:/Volumes/Code/agy-delta/.delta/worktrees/a:/Users/test/Library/Application Support/delta/worktrees/b'",
		"export DELTA_MUX_SHIM_DIR='" + shimDir + "'",
		"set -gx PATH \"$DELTA_MUX_SHIM_DIR\" $PATH",
		"export ZDOTDIR='",
		"--rcfile '",
		"[delta-mux] Projects: agy-delta (here), delta-mux",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("launcher script missing %q:\n%s", want, script)
		}
	}

	// Single-project shell tab must not print the multi-project banner.
	singlePath, err := drv.WriteLauncherScript(TabSpec{
		NodeID:         "wt_single",
		WorkDir:        dir,
		ShimDir:        shimDir,
		ShellInitDir:   shellDir,
		ProjectNames:   []string{"agy-delta"},
		CurrentProject: "agy-delta",
	})
	if err != nil {
		t.Fatalf("single WriteLauncherScript failed: %v", err)
	}
	singleRaw, _ := os.ReadFile(singlePath)
	if strings.Contains(string(singleRaw), "[delta-mux] Projects:") {
		t.Fatalf("single-project tab should not print multi-project banner:\n%s", string(singleRaw))
	}
}

func TestOpenPaneWithFakeBinaryAndStaleTabIDFallback(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "zellij.log")
	fakeBin := filepath.Join(dir, "zellij")
	script := `#!/bin/sh
set -eu
echo "$*" >> "` + logFile + `"
if [ "$1" = "list-sessions" ]; then
  echo "delta-mux"
  exit 0
fi
if [ "$1" = "--session" ]; then
  shift 2
fi
if [ "$1" = "action" ]; then
  shift
fi
case "$1" in
  go-to-tab-name)
    exit 0
    ;;
  new-pane)
    for a in "$@"; do
      if [ "$a" = "stale-99" ]; then
        echo "tab not found" >&2
        exit 1
      fi
    done
    echo "terminal_9"
    exit 0
    ;;
esac
`
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	launchDir := filepath.Join(dir, "launchers")
	drv := NewZellijDriver(fakeBin, "delta-mux", launchDir)
	ctx := context.Background()

	// Pre-write main tab launcher to verify OpenPane does not overwrite it.
	tabLauncher, err := drv.WriteLauncherScript(TabSpec{NodeID: "wt_1", WorkDir: dir, Command: "agy"})
	if err != nil {
		t.Fatal(err)
	}

	paneDir := filepath.Join(dir, "delta-mux")
	if err := os.MkdirAll(paneDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := drv.OpenPane(ctx, PaneSpec{
		NodeID:         "wt_1",
		TabName:        "agy-delta/Work",
		TabID:          "stale-99",
		PaneName:       "delta-mux",
		WorkDir:        paneDir,
		ShimDir:        filepath.Join(dir, "shims"),
		ShellInitDir:   filepath.Join(dir, "shell"),
		CDPathDirs:     []string{dir},
		ProjectNames:   []string{"agy-delta", "delta-mux"},
		CurrentProject: "delta-mux",
	}); err != nil {
		t.Fatalf("OpenPane failed: %v", err)
	}

	// Main tab launcher must remain untouched.
	tabRaw, _ := os.ReadFile(tabLauncher)
	if !strings.Contains(string(tabRaw), "'agy'") {
		t.Fatalf("tab launcher was unexpectedly overwritten:\n%s", string(tabRaw))
	}
	// Pane launcher must exist and mark delta-mux (here).
	paneRaw, err := os.ReadFile(filepath.Join(launchDir, "wt_1-pane-delta-mux.sh"))
	if err != nil {
		t.Fatalf("expected pane launcher file: %v", err)
	}
	if !strings.Contains(string(paneRaw), "delta-mux (here)") {
		t.Fatalf("expected delta-mux (here) in pane launcher:\n%s", string(paneRaw))
	}

	logRaw, _ := os.ReadFile(logFile)
	logStr := string(logRaw)
	if !strings.Contains(logStr, "go-to-tab-name agy-delta/Work") {
		t.Fatalf("expected go-to-tab-name before new-pane:\n%s", logStr)
	}
	if !strings.Contains(logStr, "new-pane --close-on-exit --name delta-mux --cwd "+paneDir+" --tab-id stale-99") {
		t.Fatalf("expected first attempt with --tab-id:\n%s", logStr)
	}
	if !strings.Contains(logStr, "new-pane --close-on-exit --name delta-mux --cwd "+paneDir+" -- ") {
		t.Fatalf("expected fallback retry without --tab-id:\n%s", logStr)
	}
}
