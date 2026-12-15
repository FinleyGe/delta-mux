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

func TestMergeToggleTUIKeybind(t *testing.T) {
	// 1. Empty native config appends keybinds { shared { ... } } without clear-defaults.
	merged, injected, err := MergeToggleTUIKeybind("", `Ctrl \`, "/usr/local/bin/delta-mux")
	if err != nil || !injected {
		t.Fatalf("empty config merge = (%v, %v), want (true, nil)", injected, err)
	}
	if strings.Contains(merged, "clear-defaults") {
		t.Fatalf("merged config must not add clear-defaults:\n%s", merged)
	}
	if !strings.Contains(merged, `bind "Ctrl \\"`) || !strings.Contains(merged, `Run "/usr/local/bin/delta-mux" "tui" "--close-on-select"`) {
		t.Fatalf("merged config missing hotkey binding:\n%s", merged)
	}

	// 2. Commented-out keybinds in default Zellij config appends a new active keybinds block.
	commented := `// default_mode "locked"
// keybinds {
//     normal {
//         bind "Alt y" { NewTab; }
//     }
// }
theme "catppuccin-mocha"
`
	merged2, injected2, err := MergeToggleTUIKeybind(commented, `Ctrl \`, "delta-mux")
	if err != nil || !injected2 {
		t.Fatalf("commented config merge = (%v, %v)", injected2, err)
	}
	if strings.Count(merged2, "\nkeybinds {") != 1 {
		t.Fatalf("expected 1 active keybinds block appended:\n%s", merged2)
	}

	// 3. Existing active keybinds block inserts shared inside it (only 1 top-level keybinds block).
	existing := `keybinds {
    normal {
        bind "Alt y" { NewTab; }
    }
}
`
	merged3, injected3, err := MergeToggleTUIKeybind(existing, `Ctrl \`, "delta-mux")
	if err != nil || !injected3 {
		t.Fatalf("existing keybinds merge = (%v, %v)", injected3, err)
	}
	if strings.Count(merged3, "keybinds") != 1 {
		t.Fatalf("expected single top-level keybinds block, got:\n%s", merged3)
	}
	if !strings.Contains(merged3, `bind "Alt y" { NewTab; }`) || !strings.Contains(merged3, `bind "Ctrl \\"`) {
		t.Fatalf("expected both existing and injected bindings:\n%s", merged3)
	}

	// 4. Existing preset="unlock-first" and clear-defaults=true preserve header and inject inside.
	for _, hdr := range []string{`keybinds preset="unlock-first" {`, `keybinds clear-defaults=true {`} {
		src := hdr + "\n    normal {\n        bind \"Ctrl g\" { SwitchToMode \"locked\"; }\n    }\n}\n"
		out, inj, err := MergeToggleTUIKeybind(src, `Ctrl \`, "delta-mux")
		if err != nil || !inj {
			t.Fatalf("%s merge = (%v, %v)", hdr, inj, err)
		}
		if !strings.Contains(out, hdr) || strings.Count(out, "keybinds") != 1 || !strings.Contains(out, `bind "Ctrl \\"`) {
			t.Fatalf("%s unexpected merged output:\n%s", hdr, out)
		}
	}

	// 5. Slashdash /- keybinds, block comments /* keybinds */, and braces inside strings are handled accurately.
	tricky := `/* keybinds { normal { bind "x" { Quit; } } } */
/- keybinds {
    normal {
        bind "x" { Quit; }
    }
}
keybinds {
    normal {
        bind "{" { NewPane; }
    }
}
`
	merged5, injected5, err := MergeToggleTUIKeybind(tricky, `Ctrl \`, "delta-mux")
	if err != nil || !injected5 {
		t.Fatalf("tricky config merge = (%v, %v)", injected5, err)
	}
	// Must have injected inside the real keybinds block, right before its closing '}', not into the slashdashed one.
	idxReal := strings.Index(merged5, `bind "{"`)
	idxInjected := strings.Index(merged5, `bind "Ctrl \\"`)
	if idxReal < 0 || idxInjected < idxReal {
		t.Fatalf("injected into wrong block (idxReal=%d idxInjected=%d):\n%s", idxReal, idxInjected, merged5)
	}

	// 6. Active delta-mux binding in keybinds skips injection; commented delta-mux still injects.
	alreadyBound := `keybinds {
    shared {
        bind "Alt w" { Run "delta-mux" "tui" "--close-on-select"; }
    }
}
`
	outAlready, injAlready, err := MergeToggleTUIKeybind(alreadyBound, `Ctrl \`, "delta-mux")
	if err != nil || injAlready || outAlready != alreadyBound {
		t.Fatalf("expected existing delta-mux binding to skip injection: inj=%v err=%v", injAlready, err)
	}

	commentedDM := `// Run "delta-mux" "tui"
keybinds {
    // Run "delta-mux" "tui"
    normal {
        bind "Alt y" { NewTab; }
    }
}
`
	outCommentedDM, injCommentedDM, err := MergeToggleTUIKeybind(commentedDM, `Ctrl \`, "delta-mux")
	if err != nil || !injCommentedDM || !strings.Contains(outCommentedDM, `bind "Ctrl \\"`) {
		t.Fatalf("commented delta-mux should still inject: inj=%v err=%v\n%s", injCommentedDM, err, outCommentedDM)
	}

	// 7. Empty key skips; newline in key returns error.
	if outEmpty, injEmpty, err := MergeToggleTUIKeybind(existing, "   ", "delta-mux"); err != nil || injEmpty || outEmpty != existing {
		t.Fatalf("empty key should skip injection: inj=%v err=%v", injEmpty, err)
	}
	if _, _, err := MergeToggleTUIKeybind(existing, "Ctrl a\nb", "delta-mux"); err == nil {
		t.Fatal("expected error for newline in key")
	}
}

func TestMergedRuntimeZellijConfigValidatesWithRealZellij(t *testing.T) {
	bin, err := FindZellij()
	if err != nil {
		t.Skip("zellij not installed")
	}
	cases := []struct {
		name string
		src  string
		dm   string
	}{
		{name: "empty", src: "", dm: "delta-mux"},
		{
			name: "existing normal keybinds",
			src:  "theme \"default\"\nkeybinds {\n    normal {\n        bind \"Alt y\" { NewTab; }\n    }\n}\n",
			dm:   "/usr/local/bin/delta-mux",
		},
		{
			name: "unlock-first preset",
			src:  "keybinds preset=\"unlock-first\" {\n    normal {\n        bind \"Alt y\" { NewTab; }\n    }\n}\n",
			dm:   "delta-mux",
		},
		{
			name: "clear-defaults",
			src:  "keybinds clear-defaults=true {\n    normal {\n        bind \"Ctrl g\" { SwitchToMode \"locked\"; }\n    }\n}\n",
			dm:   "delta-mux",
		},
		{
			name: "path with spaces",
			src:  "",
			dm:   "/Users/Test User/Library/Application Support/delta-mux/delta-mux",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			merged, injected, err := MergeToggleTUIKeybind(tc.src, `Ctrl \`, tc.dm)
			if err != nil || !injected {
				t.Fatalf("MergeToggleTUIKeybind failed: injected=%v err=%v", injected, err)
			}
			cfgPath := filepath.Join(t.TempDir(), "runtime.kdl")
			if err := os.WriteFile(cfgPath, []byte(merged), 0o644); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(bin, "--config", cfgPath, "setup", "--check")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("real zellij rejected merged config:\n%s\nerr=%v\nout=%s", merged, err, string(out))
			}
		})
	}
}

func TestAttachCommandWithOptionsRuntimeOverlay(t *testing.T) {
	dir := t.TempDir()
	fakeBin := filepath.Join(dir, "zellij")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	nativePath := filepath.Join(dir, "native-config.kdl")
	nativeOrig := "default_mode \"locked\"\n"
	if err := os.WriteFile(nativePath, []byte(nativeOrig), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ZELLIJ_CONFIG_FILE", nativePath)

	runtimePath := filepath.Join(dir, "data", "zellij.runtime.kdl")
	drv := NewZellijDriver(fakeBin, "delta-mux", filepath.Join(dir, "launchers"))

	// 1. Injects --config <runtimePath> and leaves native config.kdl untouched.
	cmd, err := drv.AttachCommandWithOptions(AttachOptions{
		ToggleTUIKey:      `Ctrl \`,
		DeltaMuxBin:       "/usr/local/bin/delta-mux",
		RuntimeConfigPath: runtimePath,
	})
	if err != nil {
		t.Fatalf("AttachCommandWithOptions failed: %v", err)
	}
	gotArgs := strings.Join(cmd.Args, " ")
	wantSuffix := "--config " + runtimePath + " attach -c delta-mux"
	if !strings.HasSuffix(gotArgs, wantSuffix) {
		t.Fatalf("unexpected AttachCommandWithOptions args:\ngot:  %s\nwant suffix: %s", gotArgs, wantSuffix)
	}
	nativeAfter, err := os.ReadFile(nativePath)
	if err != nil || string(nativeAfter) != nativeOrig {
		t.Fatalf("native config.kdl must remain unmodified, got %q (err=%v)", string(nativeAfter), err)
	}
	runtimeRaw, err := os.ReadFile(runtimePath)
	if err != nil {
		t.Fatalf("expected runtime config written at %s: %v", runtimePath, err)
	}
	if !strings.Contains(string(runtimeRaw), `default_mode "locked"`) || !strings.Contains(string(runtimeRaw), `bind "Ctrl \\"`) {
		t.Fatalf("unexpected runtime config contents:\n%s", string(runtimeRaw))
	}

	// 2. Disabled ToggleTUIKey does not inject --config.
	cmdDisabled, err := drv.AttachCommandWithOptions(AttachOptions{
		ToggleTUIKey:      "",
		DeltaMuxBin:       "/usr/local/bin/delta-mux",
		RuntimeConfigPath: runtimePath,
	})
	if err != nil {
		t.Fatalf("AttachCommandWithOptions disabled failed: %v", err)
	}
	if strings.Contains(strings.Join(cmdDisabled.Args, " "), "--config") {
		t.Fatalf("disabled ToggleTUIKey must not inject --config, got: %v", cmdDisabled.Args)
	}

	// 3. Native config with existing delta-mux binding skips --config.
	if err := os.WriteFile(nativePath, []byte("keybinds {\n    shared {\n        bind \"Alt w\" { Run \"delta-mux\" \"tui\"; }\n    }\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmdExisting, err := drv.AttachCommandWithOptions(AttachOptions{
		ToggleTUIKey:      `Ctrl \`,
		DeltaMuxBin:       "/usr/local/bin/delta-mux",
		RuntimeConfigPath: runtimePath,
	})
	if err != nil {
		t.Fatalf("AttachCommandWithOptions existing failed: %v", err)
	}
	if strings.Contains(strings.Join(cmdExisting.Args, " "), "--config") {
		t.Fatalf("native delta-mux binding must skip --config, got: %v", cmdExisting.Args)
	}
}

func TestZellijDriverRenameTab(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "zellij.log")
	fakeBin := filepath.Join(dir, "zellij")
	script := `#!/bin/sh
set -eu
echo "$*" >> "` + logFile + `"
case "$*" in
  *"list-sessions"*)
    printf '%s\n' 'delta-mux'
    ;;
  *"list-panes --json"*)
    printf '%s\n' '[{"id":1,"tab_id":42,"tab_name":"delta-mux/New Thread","title":"zsh"}]'
    ;;
  *"rename-tab --tab-id"*)
    ;;
esac
`
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	drv := NewZellijDriver(fakeBin, "delta-mux", dir)

	// 1. When handle.ID is empty, resolves tab_id via list-panes --json without stealing focus.
	h, err := drv.RenameTab(context.Background(), TabHandle{Name: "delta-mux/New Thread"}, "delta-mux/Auto Title")
	if err != nil {
		t.Fatalf("RenameTab (resolve by name) failed: %v", err)
	}
	if h.ID != "42" || h.Name != "delta-mux/Auto Title" {
		t.Fatalf("unexpected handle: %+v", h)
	}

	// 2. When handle.ID is known, renames directly by --tab-id.
	h2, err := drv.RenameTab(context.Background(), TabHandle{Name: "delta-mux/Auto Title", ID: "42"}, "delta-mux/Manual Title")
	if err != nil {
		t.Fatalf("RenameTab (by ID) failed: %v", err)
	}
	if h2.ID != "42" || h2.Name != "delta-mux/Manual Title" {
		t.Fatalf("unexpected handle2: %+v", h2)
	}

	raw, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	logText := string(raw)
	if !strings.Contains(logText, "action rename-tab --tab-id 42 delta-mux/Auto Title") {
		t.Fatalf("expected rename-tab for Auto Title:\n%s", logText)
	}
	if !strings.Contains(logText, "action rename-tab --tab-id 42 delta-mux/Manual Title") {
		t.Fatalf("expected rename-tab for Manual Title:\n%s", logText)
	}
}
