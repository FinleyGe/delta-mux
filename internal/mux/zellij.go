package mux

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/FinleyGe/delta-mux/internal/config"
	"github.com/FinleyGe/delta-mux/internal/delta"
)

// ZellijDriver implements MuxDriver backed by Zellij CLI actions.
type ZellijDriver struct {
	BinPath     string
	SessionName string
	ConfigPath  string
	LauncherDir string
}

// FindZellij locates the zellij binary.
func FindZellij() (string, error) {
	if p, err := exec.LookPath("zellij"); err == nil {
		return p, nil
	}
	for _, c := range []string{"/opt/homebrew/bin/zellij", "/usr/local/bin/zellij"} {
		if info, err := os.Stat(c); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return c, nil
		}
	}
	return "", fmt.Errorf("zellij binary not found (install with `brew install zellij`)")
}

// NewZellijDriver creates a ZellijDriver, resolving zellij if binPath is empty.
func NewZellijDriver(binPath, sessionName, configPath, launcherDir string) *ZellijDriver {
	if strings.TrimSpace(binPath) == "" {
		if found, err := FindZellij(); err == nil {
			binPath = found
		}
	}
	if strings.TrimSpace(sessionName) == "" {
		sessionName = "delta-mux"
	}
	return &ZellijDriver{
		BinPath:     binPath,
		SessionName: sessionName,
		ConfigPath:  configPath,
		LauncherDir: launcherDir,
	}
}

func (z *ZellijDriver) Name() string {
	return "zellij"
}

func (z *ZellijDriver) Available() error {
	if z.BinPath == "" {
		p, err := FindZellij()
		if err != nil {
			return err
		}
		z.BinPath = p
	}
	if _, err := os.Stat(z.BinPath); err != nil {
		return fmt.Errorf("zellij binary %q not accessible: %w", z.BinPath, err)
	}
	return nil
}

// Version returns `zellij --version` output.
func (z *ZellijDriver) Version(ctx context.Context) (string, error) {
	if err := z.Available(); err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, z.BinPath, "--version")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("zellij --version: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func escapeKDL(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s
}

func formatKDLKeys(keys []string) string {
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		if t := strings.TrimSpace(k); t != "" {
			parts = append(parts, `"`+escapeKDL(t)+`"`)
		}
	}
	return strings.Join(parts, " ")
}

// RenderConfig produces a Zellij 0.46+ KDL v2 config using default keybindings.
func RenderConfig(deltaMuxBin string) string {
	return RenderConfigWithKeybinds(deltaMuxBin, config.DefaultZellijKeybindings())
}

// RenderConfigWithKeybinds produces a Zellij 0.46+ KDL v2 config using locked-by-default mode
// and customizable global keybindings from config.toml.
func RenderConfigWithKeybinds(deltaMuxBin string, kb config.ZellijKeybindingsConfig) string {
	kb = kb.WithDefaults()
	bin := strings.TrimSpace(deltaMuxBin)
	if bin == "" {
		bin = "delta-mux"
	}
	escapedBin := escapeKDL(bin)

	var toggleBlocks strings.Builder
	for _, k := range kb.ToggleTUI {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		fmt.Fprintf(&toggleBlocks, `        bind "%s" {
            Run "%s" "tui" "--close-on-select" {
                floating true
                close_on_exit true
                x "6%%"
                y "6%%"
                width "88%%"
                height "88%%"
            }
        }
`, escapeKDL(k), escapedBin)
	}

	prevKeys := formatKDLKeys(kb.PrevTab)
	nextKeys := formatKDLKeys(kb.NextTab)
	unlockKeys := formatKDLKeys(kb.UnlockMode)
	normalReturnKeys := `"Esc"`
	if unlockKeys != "" {
		normalReturnKeys += " " + unlockKeys
	}

	return fmt.Sprintf(`// Managed by delta-mux. Edit [zellij_keybindings] in config.toml and run 'delta-mux config sync-zellij'.
// default_mode "locked" keeps all agent/editor shortcuts (Ctrl+p/o/b/t/g) conflict-free.
default_mode "locked"

keybinds clear-defaults=true {
    locked {
%s        bind %s { GoToPreviousTab; }
        bind %s { GoToNextTab; }
        bind %s { SwitchToMode "normal"; }
    }
    normal {
        bind %s { SwitchToMode "locked"; }
        bind %s { GoToPreviousTab; }
        bind %s { GoToNextTab; }
        bind "n" { NewTab; SwitchToMode "locked"; }
        bind "x" { CloseTab; SwitchToMode "locked"; }
        bind "d" { Detach; }
        bind "q" { Quit; }
        bind "h" "Left" { MoveFocus "left"; }
        bind "j" "Down" { MoveFocus "down"; }
        bind "k" "Up" { MoveFocus "up"; }
        bind "l" "Right" { MoveFocus "right"; }
        bind "s" { NewPane "down"; SwitchToMode "locked"; }
        bind "v" { NewPane "right"; SwitchToMode "locked"; }
        bind "f" { ToggleFloatingPanes; SwitchToMode "locked"; }
        bind "[" { SwitchToMode "scroll"; }
    }
    scroll {
        bind "Esc" "q" { SwitchToMode "locked"; }
        bind "j" "Down" { ScrollDown; }
        bind "k" "Up" { ScrollUp; }
        bind "Ctrl d" { HalfPageScrollDown; }
        bind "Ctrl u" { HalfPageScrollUp; }
        bind "g" { ScrollToTop; }
        bind "G" { ScrollToBottom; }
        bind "/" { SwitchToMode "entersearch"; SearchInput 0; }
    }
    entersearch {
        bind "Esc" { SwitchToMode "scroll"; }
        bind "Enter" { SwitchToMode "search"; }
    }
    search {
        bind "Esc" "q" { SwitchToMode "locked"; }
        bind "n" { Search "down"; }
        bind "N" { Search "up"; }
    }
}
`, toggleBlocks.String(), prevKeys, nextKeys, unlockKeys, normalReturnKeys, prevKeys, nextKeys)
}

// EnsureConfigFile writes zellij.kdl with default keybindings if missing (or when overwrite is true).
func EnsureConfigFile(path, deltaMuxBin string, overwrite bool) error {
	return EnsureConfigFileWithKeybinds(path, deltaMuxBin, config.DefaultZellijKeybindings(), overwrite)
}

// EnsureConfigFileWithKeybinds writes zellij.kdl using kb if missing (or when overwrite is true).
func EnsureConfigFileWithKeybinds(path, deltaMuxBin string, kb config.ZellijKeybindingsConfig, overwrite bool) error {
	if !overwrite {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create zellij config dir: %w", err)
	}
	return os.WriteFile(path, []byte(RenderConfigWithKeybinds(deltaMuxBin, kb)), 0o644)
}

// ValidateConfig runs `zellij --config <path> setup --check`.
func (z *ZellijDriver) ValidateConfig(ctx context.Context, path string) error {
	if err := z.Available(); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, z.BinPath, "--config", path, "setup", "--check")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("zellij config check failed: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// AttachCommand builds the interactive command to attach or create the Zellij session.
func (z *ZellijDriver) AttachCommand() (*exec.Cmd, error) {
	if err := z.Available(); err != nil {
		return nil, err
	}
	args := []string{}
	if z.ConfigPath != "" {
		args = append(args, "--config", z.ConfigPath)
	}
	args = append(args, "attach", "-c", z.SessionName)
	cmd := exec.Command(z.BinPath, args...)
	cmd.Env = z.zellijEnv()
	return cmd, nil
}

// WriteLauncherScript creates an executable shell launcher for a worktree tab so env vars,
// cwd, optional setup command, and agent command run cleanly without keystroke races.
func (z *ZellijDriver) WriteLauncherScript(spec TabSpec) (string, error) {
	if err := os.MkdirAll(z.LauncherDir, 0o755); err != nil {
		return "", fmt.Errorf("create launcher dir: %w", err)
	}
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	b.WriteString("unset DELTA_CURRENT_THREAD_ID DELTA_CLI_INTEGRATION DELTA_THREAD_TITLE\n")

	keys := make([]string, 0, len(spec.Env))
	for k := range spec.Env {
		if isBlockedDeltaEnvKey(k) {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "export %s=%s\n", k, shellQuote(spec.Env[k]))
	}
	if spec.WorkDir != "" {
		fmt.Fprintf(&b, "cd %s || exit 1\n", shellQuote(spec.WorkDir))
	}
	if setup := strings.TrimSpace(spec.SetupCommand); setup != "" {
		fmt.Fprintf(&b, "%s\n", setup)
	}
	if cmd := strings.TrimSpace(spec.Command); cmd != "" {
		// Execute preset command through user's login shell so PATH / aliases / env work,
		// then drop into an interactive shell if the agent exits.
		b.WriteString("USER_SHELL=\"${SHELL:-/bin/zsh}\"\n")
		fmt.Fprintf(&b, "\"$USER_SHELL\" -lc %s\n", shellQuote(cmd))
		b.WriteString("exec \"$USER_SHELL\" -l\n")
	} else {
		b.WriteString("exec \"${SHELL:-/bin/zsh}\" -l\n")
	}

	name := spec.NodeID
	if name == "" {
		name = "tab"
	}
	scriptPath := filepath.Join(z.LauncherDir, name+".sh")
	if err := os.WriteFile(scriptPath, []byte(b.String()), 0o755); err != nil {
		return "", fmt.Errorf("write launcher script: %w", err)
	}
	return scriptPath, nil
}

func isBlockedDeltaEnvKey(k string) bool {
	switch k {
	case "DELTA_CURRENT_THREAD_ID", "DELTA_CLI_INTEGRATION", "DELTA_THREAD_TITLE":
		return true
	default:
		return false
	}
}

var (
	darwinTmpOnce sync.Once
	darwinTmpDir  string
)

func canonicalDarwinTempDir() string {
	darwinTmpOnce.Do(func() {
		if runtime.GOOS != "darwin" {
			return
		}
		if out, err := exec.Command("getconf", "DARWIN_USER_TEMP_DIR").Output(); err == nil {
			darwinTmpDir = strings.TrimSpace(string(out))
		}
	})
	return darwinTmpDir
}

// zellijEnv returns a clean environment for invoking zellij CLI actions.
// On macOS, Zellij stores session IPC sockets under $TMPDIR/zellij-<uid>/. If the daemon was
// started with a transient/nested TMPDIR, this restores the canonical macOS user temp dir so
// Zellij session discovery and `action new-tab` always target the user's live session.
func (z *ZellijDriver) zellijEnv() []string {
	return normalizeZellijEnv(delta.CleanEnv(os.Environ()), canonicalDarwinTempDir())
}

func normalizeZellijEnv(environ []string, sysTmp string) []string {
	if sysTmp == "" {
		return environ
	}
	var hasSocketDir bool
	var curTmp string
	for _, kv := range environ {
		if strings.HasPrefix(kv, "ZELLIJ_SOCKET_DIR=") && strings.TrimPrefix(kv, "ZELLIJ_SOCKET_DIR=") != "" {
			hasSocketDir = true
		}
		if strings.HasPrefix(kv, "TMPDIR=") {
			curTmp = strings.TrimPrefix(kv, "TMPDIR=")
		}
	}
	if hasSocketDir {
		return environ
	}
	sysClean := filepath.Clean(sysTmp)
	needFix := curTmp == ""
	if !needFix {
		curClean := filepath.Clean(curTmp)
		if _, err := os.Stat(curClean); err != nil {
			needFix = true
		} else if curClean != sysClean && strings.HasPrefix(curClean, sysClean+string(filepath.Separator)) {
			needFix = true
		}
	}
	if !needFix {
		return environ
	}
	out := make([]string, 0, len(environ)+3)
	for _, kv := range environ {
		if strings.HasPrefix(kv, "TMPDIR=") || strings.HasPrefix(kv, "TMP=") || strings.HasPrefix(kv, "TEMP=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "TMPDIR="+sysTmp, "TMP="+sysTmp, "TEMP="+sysTmp)
}

func (z *ZellijDriver) sessionActive(ctx context.Context) (bool, error) {
	if err := z.Available(); err != nil {
		return false, err
	}
	cmd := exec.CommandContext(ctx, z.BinPath, "list-sessions", "--short", "--no-formatting")
	cmd.Env = z.zellijEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		// Zellij exits non-zero when no sessions exist on some versions.
		txt := strings.ToLower(string(out))
		if strings.Contains(txt, "no active") || strings.TrimSpace(txt) == "" {
			return false, nil
		}
		return false, nil
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.TrimSpace(line) == z.SessionName {
			return true, nil
		}
	}
	return false, nil
}

func (z *ZellijDriver) runAction(ctx context.Context, actionArgs ...string) (string, error) {
	if err := z.Available(); err != nil {
		return "", err
	}
	active, err := z.sessionActive(ctx)
	if err != nil {
		return "", err
	}
	if !active {
		return "", ErrNoActiveSession
	}
	args := append([]string{"--session", z.SessionName, "action"}, actionArgs...)
	cmd := exec.CommandContext(ctx, z.BinPath, args...)
	cmd.Env = z.zellijEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return "", fmt.Errorf("zellij action %s: %w (%s)", strings.Join(actionArgs, " "), err, msg)
	}
	return strings.TrimSpace(stdout.String()), nil
}

// ListTabs returns the currently open tab names in the configured Zellij session.
func (z *ZellijDriver) ListTabs(ctx context.Context) ([]string, error) {
	out, err := z.runAction(ctx, "query-tab-names")
	if err != nil {
		return nil, err
	}
	if out == "" {
		return nil, nil
	}
	var tabs []string
	for _, line := range strings.Split(out, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			tabs = append(tabs, t)
		}
	}
	return tabs, nil
}

// FocusTab switches the Zellij session to handle.Name.
func (z *ZellijDriver) FocusTab(ctx context.Context, handle TabHandle) error {
	if strings.TrimSpace(handle.Name) == "" {
		return fmt.Errorf("tab name is empty")
	}
	_, err := z.runAction(ctx, "go-to-tab-name", handle.Name)
	return err
}

// EnsureTab focuses the worktree tab if already open, or spawns a new Zellij tab running the launcher script.
func (z *ZellijDriver) EnsureTab(ctx context.Context, spec TabSpec) (TabHandle, error) {
	tabs, err := z.ListTabs(ctx)
	if err != nil {
		return TabHandle{Name: spec.TabName}, err
	}
	for _, t := range tabs {
		if t == spec.TabName {
			if err := z.FocusTab(ctx, TabHandle{Name: spec.TabName, ID: spec.TabID}); err != nil {
				return TabHandle{Name: spec.TabName, ID: spec.TabID}, err
			}
			return TabHandle{Name: spec.TabName, ID: spec.TabID}, nil
		}
	}

	launcher, err := z.WriteLauncherScript(spec)
	if err != nil {
		return TabHandle{}, err
	}
	args := []string{"new-tab", "--name", spec.TabName}
	if spec.WorkDir != "" {
		args = append(args, "--cwd", spec.WorkDir)
	}
	args = append(args, "--", launcher)
	out, err := z.runAction(ctx, args...)
	if err != nil {
		return TabHandle{Name: spec.TabName}, err
	}
	tabID := strings.TrimSpace(out)
	if _, convErr := strconv.Atoi(tabID); convErr != nil {
		tabID = ""
	}
	return TabHandle{Name: spec.TabName, ID: tabID}, nil
}

// CloseTab closes the tab by ID when known, otherwise focuses by name and closes it.
func (z *ZellijDriver) CloseTab(ctx context.Context, handle TabHandle) error {
	tabs, err := z.ListTabs(ctx)
	if err != nil {
		return err
	}
	exists := false
	for _, t := range tabs {
		if t == handle.Name {
			exists = true
			break
		}
	}
	if !exists && handle.ID == "" {
		return nil
	}
	if handle.ID != "" {
		if _, err := z.runAction(ctx, "close-tab", "--tab-id", handle.ID); err == nil {
			return nil
		}
	}
	if !exists {
		return nil
	}
	if err := z.FocusTab(ctx, handle); err != nil {
		return err
	}
	_, err = z.runAction(ctx, "close-tab")
	return err
}

// PaneInfo describes one pane returned by `zellij action list-panes --json`.
type PaneInfo struct {
	ID              int    `json:"id"`
	IsPlugin        bool   `json:"is_plugin"`
	IsFocused       bool   `json:"is_focused"`
	IsFloating      bool   `json:"is_floating"`
	Exited          bool   `json:"exited"`
	IsHeld          bool   `json:"is_held"`
	Title           string `json:"title"`
	TerminalCommand string `json:"terminal_command"`
	TabID           int    `json:"tab_id"`
	TabName         string `json:"tab_name"`
}

// ParsePaneID parses a Zellij terminal pane ID such as "3" or "terminal_3".
// Plugin pane IDs (e.g. "plugin_2") and negative/invalid values return (0, false).
func ParsePaneID(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasPrefix(s, "plugin_") {
		return 0, false
	}
	s = strings.TrimPrefix(s, "terminal_")
	id, err := strconv.Atoi(s)
	if err != nil || id < 0 {
		return 0, false
	}
	return id, true
}

// IsFloatingTUIPane reports whether p is a floating terminal pane running `delta-mux tui`.
func IsFloatingTUIPane(p PaneInfo) bool {
	if p.IsPlugin || !p.IsFloating {
		return false
	}
	return containsTUICommand(p.TerminalCommand) || containsTUICommand(p.Title)
}

func containsTUICommand(s string) bool {
	fields := strings.Fields(strings.TrimSpace(s))
	if len(fields) < 2 {
		return false
	}
	seenBin := false
	for _, tok := range fields {
		clean := strings.Trim(tok, `"'`)
		if !seenBin {
			if filepath.Base(clean) == "delta-mux" {
				seenBin = true
			}
			continue
		}
		if clean == "tui" {
			return true
		}
	}
	return false
}

// ListPanes returns all panes in the configured Zellij session via `action list-panes --json`.
func (z *ZellijDriver) ListPanes(ctx context.Context) ([]PaneInfo, error) {
	out, err := z.runAction(ctx, "list-panes", "--json")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(out) == "" {
		return nil, nil
	}
	var panes []PaneInfo
	if err := json.Unmarshal([]byte(out), &panes); err != nil {
		return nil, fmt.Errorf("parse zellij list-panes json: %w", err)
	}
	return panes, nil
}

// ClosePane closes a specific terminal pane by ID (never touching the focused pane implicitly).
func (z *ZellijDriver) ClosePane(ctx context.Context, paneID int) error {
	if paneID < 0 {
		return fmt.Errorf("invalid pane id: %d", paneID)
	}
	_, err := z.runAction(ctx, "close-pane", "--pane-id", fmt.Sprintf("terminal_%d", paneID))
	return err
}

// ClosePaneDetached closes a specific terminal pane from a detached session (Setsid) so that
// closing the caller's own floating pane is not interrupted by SIGHUP on the pane's PTY group.
func (z *ZellijDriver) ClosePaneDetached(ctx context.Context, paneID int) error {
	if paneID < 0 {
		return fmt.Errorf("invalid pane id: %d", paneID)
	}
	if err := z.Available(); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, z.BinPath, "--session", z.SessionName, "action", "close-pane", "--pane-id", fmt.Sprintf("terminal_%d", paneID))
	cmd.Env = z.zellijEnv()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("zellij close-pane terminal_%d: %w (%s)", paneID, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
