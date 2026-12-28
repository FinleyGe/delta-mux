package mux

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/FinleyGe/delta-mux/internal/delta"
)

// HerdrDriver implements MuxDriver and AttachableDriver backed by Herdr's local Unix socket
// NDJSON API, mapping each Delta worktree 1:1 to a dedicated Herdr workspace (Option A).
type HerdrDriver struct {
	BinPath     string
	SessionName string
	LauncherDir string
	SocketPath  string // Optional explicit socket path (primarily for tests/overrides).

	reqSeq atomic.Uint64
}

// FindHerdr locates the herdr binary.
func FindHerdr() (string, error) {
	if p, err := exec.LookPath("herdr"); err == nil {
		return p, nil
	}
	candidates := []string{"/opt/homebrew/bin/herdr", "/usr/local/bin/herdr"}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append([]string{
			filepath.Join(home, ".local", "bin", "herdr"),
			filepath.Join(home, ".cargo", "bin", "herdr"),
		}, candidates...)
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return c, nil
		}
	}
	return "", fmt.Errorf("herdr binary not found (install with `brew install herdr` or `curl -fsSL https://herdr.dev/install.sh | sh`)")
}

// NewHerdrDriver creates a HerdrDriver, resolving herdr on PATH if binPath is empty.
func NewHerdrDriver(binPath, sessionName, launcherDir string) *HerdrDriver {
	if strings.TrimSpace(binPath) == "" {
		if found, err := FindHerdr(); err == nil {
			binPath = found
		}
	}
	if strings.TrimSpace(sessionName) == "" {
		sessionName = "delta-mux"
	}
	return &HerdrDriver{
		BinPath:     binPath,
		SessionName: sessionName,
		LauncherDir: launcherDir,
	}
}

func (h *HerdrDriver) Name() string {
	return BackendHerdr
}

func (h *HerdrDriver) BinaryPath() string {
	return h.BinPath
}

func (h *HerdrDriver) Session() string {
	return h.SessionName
}

func (h *HerdrDriver) Available() error {
	if h.BinPath == "" {
		p, err := FindHerdr()
		if err != nil {
			return err
		}
		h.BinPath = p
	}
	if _, err := os.Stat(h.BinPath); err != nil {
		return fmt.Errorf("herdr binary %q not accessible: %w", h.BinPath, err)
	}
	return nil
}

// Version returns `herdr --version` output.
func (h *HerdrDriver) Version(ctx context.Context) (string, error) {
	if err := h.Available(); err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, h.BinPath, "--version")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("herdr --version: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// HerdrConfigDir returns Herdr's native configuration directory (matching Herdr's config_dir()).
func HerdrConfigDir() string {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "herdr")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config", "herdr")
	}
	return filepath.Join(os.TempDir(), "herdr")
}

// HerdrSocketPath returns Herdr's local Unix socket path for sessionName.
func HerdrSocketPath(sessionName string) string {
	cfgDir := HerdrConfigDir()
	name := strings.TrimSpace(sessionName)
	if name == "" || name == "default" {
		return filepath.Join(cfgDir, "herdr.sock")
	}
	return filepath.Join(cfgDir, "sessions", name, "herdr.sock")
}

// ResolveSocketPath returns the Unix socket path targeted by this HerdrDriver.
func (h *HerdrDriver) ResolveSocketPath() string {
	if s := strings.TrimSpace(h.SocketPath); s != "" {
		return s
	}
	if envSock := strings.TrimSpace(os.Getenv("HERDR_SOCKET_PATH")); envSock != "" {
		envSess := strings.TrimSpace(os.Getenv("HERDR_SESSION"))
		targetSess := strings.TrimSpace(h.SessionName)
		if targetSess == "" ||
			envSess == targetSess ||
			(envSess == "" && targetSess == "default") {
			return envSock
		}
	}
	return HerdrSocketPath(h.SessionName)
}

// FindNativeHerdrConfig locates the user's native Herdr config.toml (read-only),
// skipping excludePath (e.g. delta-mux's own runtime overlay).
func FindNativeHerdrConfig(excludePath string) (configPath string, content string, found bool) {
	excludeClean := ""
	if strings.TrimSpace(excludePath) != "" {
		excludeClean = filepath.Clean(excludePath)
	}
	var candidates []string
	if p := strings.TrimSpace(os.Getenv("HERDR_CONFIG_PATH")); p != "" {
		if excludeClean == "" || filepath.Clean(p) != excludeClean {
			candidates = append(candidates, p)
		}
	}
	candidates = append(candidates, filepath.Join(HerdrConfigDir(), "config.toml"))
	for _, p := range candidates {
		if excludeClean != "" && filepath.Clean(p) == excludeClean {
			continue
		}
		raw, err := os.ReadFile(p)
		if err == nil {
			return p, string(raw), true
		}
	}
	return "", "", false
}

// HasDeltaMuxHerdrKeybind reports whether content already defines an active (non-commented)
// delta-mux command binding in a Herdr config.toml.
func HasDeltaMuxHerdrKeybind(content string) bool {
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(stripTOMLComment(line))
		if trimmed == "" {
			continue
		}
		if strings.Contains(trimmed, "delta-mux") {
			return true
		}
	}
	return false
}

func hasTopLevelTOMLKey(content, key string) bool {
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(stripTOMLComment(rawLine))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") {
			// Reached the first table section; top-level keys only appear before tables.
			return false
		}
		if eq := strings.IndexByte(line, '='); eq > 0 {
			if strings.TrimSpace(line[:eq]) == key {
				return true
			}
		}
	}
	return false
}

func stripTOMLComment(line string) string {
	inSingle := false
	inDouble := false
	escaped := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if escaped {
			escaped = false
			continue
		}
		if inDouble {
			if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if ch == '\'' {
				inSingle = false
			}
			continue
		}
		switch ch {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '#':
			return line[:i]
		}
	}
	return line
}

// NormalizeHerdrKey converts either Zellij-style ("Ctrl \\", "Ctrl Space", "Alt t")
// or Herdr-style ("ctrl+backslash", "prefix+d") key strings into Herdr's canonical syntax.
func NormalizeHerdrKey(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if key == "" {
		return "", nil
	}
	if strings.ContainsAny(key, "\r\n") {
		return "", fmt.Errorf("invalid toggle_tui_key: must not contain newlines")
	}

	var tokens []string
	if strings.Contains(key, "+") && !strings.ContainsAny(key, " \t") {
		if strings.HasSuffix(key, "++") {
			head := strings.TrimSuffix(key, "++")
			if head != "" {
				tokens = append(tokens, strings.Split(head, "+")...)
			}
			tokens = append(tokens, "+")
		} else {
			tokens = strings.Split(key, "+")
		}
	} else {
		for _, field := range strings.Fields(key) {
			if field == "+" {
				tokens = append(tokens, "+")
				continue
			}
			if strings.Contains(field, "+") {
				tokens = append(tokens, strings.Split(field, "+")...)
			} else {
				tokens = append(tokens, field)
			}
		}
	}

	out := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		lower := strings.ToLower(tok)
		switch lower {
		case "control":
			out = append(out, "ctrl")
		case "ctrl", "alt", "shift", "cmd", "super", "prefix":
			out = append(out, lower)
		case `\`, "backslash":
			out = append(out, "backslash")
		case "-", "minus":
			out = append(out, "minus")
		case "+", "plus":
			out = append(out, "plus")
		case ",", "comma":
			out = append(out, "comma")
		case "`", "backtick":
			out = append(out, "backtick")
		case "space":
			out = append(out, "space")
		case "esc", "escape":
			out = append(out, "esc")
		case "enter", "return":
			out = append(out, "enter")
		case "tab":
			out = append(out, "tab")
		case "backspace":
			out = append(out, "backspace")
		default:
			out = append(out, lower)
		}
	}
	if len(out) == 0 {
		return "", nil
	}
	return strings.Join(out, "+"), nil
}

// MergeHerdrToggleTUIKeybind merges a popup delta-mux TUI hotkey into nativeContent
// without mutating the user's native ~/.config/herdr/config.toml.
func MergeHerdrToggleTUIKeybind(nativeContent, key, deltaMuxBin string) (merged string, injected bool, err error) {
	herdrKey, err := NormalizeHerdrKey(key)
	if err != nil {
		return nativeContent, false, err
	}
	if herdrKey == "" {
		return nativeContent, false, nil
	}
	if HasDeltaMuxHerdrKeybind(nativeContent) {
		return nativeContent, false, nil
	}
	bin := strings.TrimSpace(deltaMuxBin)
	if bin == "" {
		bin = "delta-mux"
	}

	popupCmd := fmt.Sprintf("%s tui --close-on-select", shellQuote(bin))
	block := fmt.Sprintf(
		"# Managed by delta-mux (runtime overlay; native ~/.config/herdr/config.toml is never modified)\n"+
			"[[keys.command]]\n"+
			"key = %s\n"+
			"type = \"popup\"\n"+
			"command = %s\n"+
			"description = \"Toggle delta-mux worktree manager\"\n"+
			"width = \"85%%\"\n"+
			"height = \"85%%\"\n",
		strconv.Quote(herdrKey),
		strconv.Quote(popupCmd),
	)

	var b strings.Builder
	if !hasTopLevelTOMLKey(nativeContent, "onboarding") {
		b.WriteString("onboarding = false\n")
		if strings.TrimSpace(nativeContent) != "" {
			b.WriteString("\n")
		}
	}
	if strings.TrimSpace(nativeContent) != "" {
		b.WriteString(strings.TrimRight(nativeContent, "\r\n"))
		b.WriteString("\n\n")
	}
	b.WriteString(block)
	return b.String(), true, nil
}

// WriteRuntimeHerdrConfig reads the user's native Herdr config (if any), merges the
// delta-mux popup TUI hotkey via MergeHerdrToggleTUIKeybind, and atomically writes
// the result to runtimePath when injection occurs.
func WriteRuntimeHerdrConfig(runtimePath, key, deltaMuxBin string) (writtenPath string, injected bool, err error) {
	_, nativeContent, _ := FindNativeHerdrConfig(runtimePath)
	merged, injected, err := MergeHerdrToggleTUIKeybind(nativeContent, key, deltaMuxBin)
	if err != nil || !injected {
		return "", injected, err
	}

	dir := filepath.Dir(runtimePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", false, fmt.Errorf("create runtime herdr config dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".herdr-runtime-*.toml")
	if err != nil {
		return "", false, fmt.Errorf("create temp runtime herdr config: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if _, err := tmp.WriteString(merged); err != nil {
		cleanup()
		return "", false, fmt.Errorf("write runtime herdr config: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		cleanup()
		return "", false, fmt.Errorf("chmod runtime herdr config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", false, fmt.Errorf("close runtime herdr config: %w", err)
	}
	if err := os.Rename(tmpPath, runtimePath); err != nil {
		_ = os.Remove(tmpPath)
		return "", false, fmt.Errorf("rename runtime herdr config: %w", err)
	}
	return runtimePath, true, nil
}

// AttachCommandWithOptions builds the interactive command to attach or start the Herdr session,
// optionally passing a runtime overlay via HERDR_CONFIG_PATH that injects the popup TUI hotkey.
func (h *HerdrDriver) AttachCommandWithOptions(opts AttachOptions) (*exec.Cmd, error) {
	if err := h.Available(); err != nil {
		return nil, err
	}
	var args []string
	if sess := strings.TrimSpace(h.SessionName); sess != "" && sess != "default" {
		args = append(args, "--session", sess)
	}

	env := delta.CleanEnv(os.Environ())
	if strings.TrimSpace(opts.ToggleTUIKey) != "" && strings.TrimSpace(opts.RuntimeConfigPath) != "" {
		writtenPath, injected, err := WriteRuntimeHerdrConfig(opts.RuntimeConfigPath, opts.ToggleTUIKey, opts.DeltaMuxBin)
		if err != nil {
			return nil, err
		}
		if injected && writtenPath != "" {
			env = setEnvVar(env, "HERDR_CONFIG_PATH", writtenPath)
		}
	}

	cmd := exec.Command(h.BinPath, args...)
	cmd.Env = env
	return cmd, nil
}

func setEnvVar(environ []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(environ)+1)
	replaced := false
	for _, kv := range environ {
		if strings.HasPrefix(kv, prefix) {
			if !replaced {
				out = append(out, prefix+value)
				replaced = true
			}
			continue
		}
		out = append(out, kv)
	}
	if !replaced {
		out = append(out, prefix+value)
	}
	return out
}

// --- Herdr Unix Socket NDJSON RPC client ---

type herdrRequest struct {
	ID     string `json:"id"`
	Method string `json:"method"`
	Params any    `json:"params"`
}

type herdrResponse struct {
	ID     string          `json:"id"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *herdrAPIError  `json:"error,omitempty"`
}

type herdrAPIError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *herdrAPIError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code != "" && e.Message != "" {
		return fmt.Sprintf("herdr %s: %s", e.Code, e.Message)
	}
	if e.Message != "" {
		return "herdr: " + e.Message
	}
	return "herdr error: " + e.Code
}

type herdrWorkspaceInfo struct {
	WorkspaceID string `json:"workspace_id"`
	Label       string `json:"label"`
	Focused     bool   `json:"focused"`
	ActiveTabID string `json:"active_tab_id"`
}

type herdrTabInfo struct {
	TabID       string `json:"tab_id"`
	WorkspaceID string `json:"workspace_id"`
	Label       string `json:"label"`
}

type herdrPaneInfo struct {
	PaneID      string `json:"pane_id"`
	WorkspaceID string `json:"workspace_id"`
	TabID       string `json:"tab_id"`
	Label       string `json:"label,omitempty"`
}

func (h *HerdrDriver) call(ctx context.Context, method string, params any, resultOut any) error {
	sockPath := h.ResolveSocketPath()
	if sockPath == "" {
		return ErrNoActiveSession
	}
	if _, err := os.Stat(sockPath); err != nil {
		if os.IsNotExist(err) {
			return ErrNoActiveSession
		}
		return fmt.Errorf("stat herdr socket %s: %w", sockPath, err)
	}

	if ctx == nil {
		ctx = context.Background()
	}
	deadline, hasDeadline := ctx.Deadline()
	if !hasDeadline {
		deadline = time.Now().Add(3 * time.Second)
	}

	dialer := &net.Dialer{Deadline: deadline}
	conn, err := dialer.DialContext(ctx, "unix", sockPath)
	if err != nil {
		if isHerdrNoSessionErr(err) {
			return ErrNoActiveSession
		}
		return fmt.Errorf("connect herdr socket %s: %w", sockPath, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(deadline)

	if params == nil {
		params = struct{}{}
	}
	reqID := fmt.Sprintf("dm_%d", h.reqSeq.Add(1))
	payload, err := json.Marshal(herdrRequest{
		ID:     reqID,
		Method: method,
		Params: params,
	})
	if err != nil {
		return fmt.Errorf("marshal herdr %s: %w", method, err)
	}
	payload = append(payload, '\n')
	if _, err := conn.Write(payload); err != nil {
		return fmt.Errorf("write herdr %s: %w", method, err)
	}

	reader := bufio.NewReader(conn)
	line, err := reader.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return fmt.Errorf("read herdr %s response: %w", method, err)
	}

	var resp herdrResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		return fmt.Errorf("decode herdr %s response: %w", method, err)
	}
	if resp.Error != nil {
		return resp.Error
	}
	if resultOut != nil && len(resp.Result) > 0 {
		if err := json.Unmarshal(resp.Result, resultOut); err != nil {
			return fmt.Errorf("decode herdr %s result: %w", method, err)
		}
	}
	return nil
}

func isHerdrNoSessionErr(err error) bool {
	if err == nil {
		return false
	}
	if os.IsNotExist(err) || errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such file or directory") || strings.Contains(msg, "connection refused")
}

func isHerdrErrorCode(err error, codes ...string) bool {
	var apiErr *herdrAPIError
	if !errors.As(err, &apiErr) {
		return false
	}
	for _, c := range codes {
		if apiErr.Code == c {
			return true
		}
	}
	return false
}

func (h *HerdrDriver) listWorkspaces(ctx context.Context) ([]herdrWorkspaceInfo, error) {
	var res struct {
		Workspaces []herdrWorkspaceInfo `json:"workspaces"`
	}
	if err := h.call(ctx, "workspace.list", struct{}{}, &res); err != nil {
		return nil, err
	}
	return res.Workspaces, nil
}

func findWorkspace(workspaces []herdrWorkspaceInfo, id, label string) (herdrWorkspaceInfo, bool) {
	id = strings.TrimSpace(id)
	label = strings.TrimSpace(label)
	if id != "" {
		for _, ws := range workspaces {
			if ws.WorkspaceID == id {
				return ws, true
			}
		}
	}
	if label != "" {
		for _, ws := range workspaces {
			if ws.Label == label {
				return ws, true
			}
		}
	}
	return herdrWorkspaceInfo{}, false
}

// WorkspaceLabelByID resolves the current label for workspaceID from the running Herdr server.
func (h *HerdrDriver) WorkspaceLabelByID(ctx context.Context, workspaceID string) (string, error) {
	workspaceID = strings.TrimSpace(workspaceID)
	if workspaceID == "" {
		return "", nil
	}
	var res struct {
		Workspace herdrWorkspaceInfo `json:"workspace"`
	}
	if err := h.call(ctx, "workspace.get", map[string]string{"workspace_id": workspaceID}, &res); err != nil {
		return "", err
	}
	return strings.TrimSpace(res.Workspace.Label), nil
}

// ListTabs returns the labels of all currently open Herdr workspaces.
func (h *HerdrDriver) ListTabs(ctx context.Context) ([]string, error) {
	workspaces, err := h.listWorkspaces(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(workspaces))
	for _, ws := range workspaces {
		if lbl := strings.TrimSpace(ws.Label); lbl != "" {
			out = append(out, lbl)
		}
	}
	return out, nil
}

// FocusTab switches the Herdr session to the workspace identified by handle.
func (h *HerdrDriver) FocusTab(ctx context.Context, handle TabHandle) error {
	id := strings.TrimSpace(handle.ID)
	if id != "" {
		err := h.call(ctx, "workspace.focus", map[string]string{"workspace_id": id}, nil)
		if err == nil || !isHerdrErrorCode(err, "workspace_not_found", "not_found") {
			return err
		}
	}
	if strings.TrimSpace(handle.Name) == "" {
		return fmt.Errorf("workspace name is empty")
	}
	workspaces, err := h.listWorkspaces(ctx)
	if err != nil {
		return err
	}
	ws, ok := findWorkspace(workspaces, "", handle.Name)
	if !ok {
		return fmt.Errorf("herdr workspace %q not found", handle.Name)
	}
	return h.call(ctx, "workspace.focus", map[string]string{"workspace_id": ws.WorkspaceID}, nil)
}

// RenameTab renames an open Herdr workspace without stealing focus.
// If no matching open workspace exists, returns newName without error.
func (h *HerdrDriver) RenameTab(ctx context.Context, handle TabHandle, newName string) (TabHandle, error) {
	newName = strings.TrimSpace(newName)
	if newName == "" {
		return handle, fmt.Errorf("new workspace name is empty")
	}
	if handle.Name == newName {
		return handle, nil
	}

	resolveByName := func() string {
		if strings.TrimSpace(handle.Name) == "" {
			return ""
		}
		workspaces, err := h.listWorkspaces(ctx)
		if err != nil {
			return ""
		}
		if ws, ok := findWorkspace(workspaces, "", handle.Name); ok {
			return ws.WorkspaceID
		}
		return ""
	}

	wsID := strings.TrimSpace(handle.ID)
	if wsID == "" {
		wsID = resolveByName()
	}
	if wsID == "" {
		return TabHandle{Name: newName}, nil
	}
	err := h.call(ctx, "workspace.rename", map[string]string{
		"workspace_id": wsID,
		"label":        newName,
	}, nil)
	if err != nil {
		if retryID := resolveByName(); retryID != "" && retryID != wsID {
			if retryErr := h.call(ctx, "workspace.rename", map[string]string{
				"workspace_id": retryID,
				"label":        newName,
			}, nil); retryErr == nil {
				return TabHandle{Name: newName, ID: retryID}, nil
			}
		}
		return handle, err
	}
	return TabHandle{Name: newName, ID: wsID}, nil
}

// EnsureTab focuses an existing Herdr workspace for this worktree, or creates a new Herdr workspace
// and replaces its initial tab via `layout.apply` so the launcher script starts with zero keystroke race.
func (h *HerdrDriver) EnsureTab(ctx context.Context, spec TabSpec) (TabHandle, error) {
	workspaces, err := h.listWorkspaces(ctx)
	if err != nil {
		return TabHandle{Name: spec.TabName}, err
	}
	if ws, ok := findWorkspace(workspaces, spec.TabID, spec.TabName); ok {
		if err := h.call(ctx, "workspace.focus", map[string]string{"workspace_id": ws.WorkspaceID}, nil); err != nil {
			return TabHandle{Name: spec.TabName, ID: ws.WorkspaceID}, err
		}
		return TabHandle{Name: spec.TabName, ID: ws.WorkspaceID}, nil
	}

	baseName := strings.TrimSpace(spec.NodeID)
	if baseName == "" {
		baseName = "tab"
	}
	launcher, err := WriteLauncherScript(h.LauncherDir, baseName, spec)
	if err != nil {
		return TabHandle{}, err
	}

	createParams := map[string]any{
		"label": spec.TabName,
		"focus": true,
	}
	if wd := strings.TrimSpace(spec.WorkDir); wd != "" {
		createParams["cwd"] = wd
	}
	var created struct {
		Workspace herdrWorkspaceInfo `json:"workspace"`
		Tab       herdrTabInfo       `json:"tab"`
		RootPane  herdrPaneInfo      `json:"root_pane"`
	}
	if err := h.call(ctx, "workspace.create", createParams, &created); err != nil {
		return TabHandle{Name: spec.TabName}, err
	}

	wsID := created.Workspace.WorkspaceID
	tabLabel := strings.TrimSpace(spec.CurrentProject)
	if tabLabel == "" {
		tabLabel = "main"
	}

	paneNode := map[string]any{
		"type":    "pane",
		"label":   tabLabel,
		"command": []string{launcher},
	}
	if wd := strings.TrimSpace(spec.WorkDir); wd != "" {
		paneNode["cwd"] = wd
	}
	applyParams := map[string]any{
		"tab_id":    created.Tab.TabID,
		"tab_label": tabLabel,
		"focus":     true,
		"root":      paneNode,
	}
	if applyErr := h.call(ctx, "layout.apply", applyParams, nil); applyErr != nil {
		// Fallback for older Herdr servers without tab-replacing layout.apply.
		if created.RootPane.PaneID == "" {
			return TabHandle{Name: spec.TabName, ID: wsID}, applyErr
		}
		if sendErr := h.call(ctx, "pane.send_input", map[string]any{
			"pane_id": created.RootPane.PaneID,
			"text":    "exec " + shellQuote(launcher),
			"keys":    []string{"Enter"},
		}, nil); sendErr != nil {
			return TabHandle{Name: spec.TabName, ID: wsID}, applyErr
		}
	}

	h.reportWorkspaceMetadata(ctx, wsID, spec)
	return TabHandle{Name: spec.TabName, ID: wsID}, nil
}

func (h *HerdrDriver) reportWorkspaceMetadata(ctx context.Context, workspaceID string, spec TabSpec) {
	if workspaceID == "" || len(spec.Env) == 0 {
		return
	}
	tokens := make(map[string]string)
	if tag := strings.TrimSpace(spec.Env["WT_TAG"]); tag != "" {
		tokens["delta_tag"] = tag
	}
	if repos := strings.TrimSpace(spec.Env["WT_REPOS"]); repos != "" {
		tokens["delta_repos"] = repos
	}
	if tid := strings.TrimSpace(spec.Env["WT_THREAD_ID"]); tid != "" {
		tokens["delta_thread"] = tid
	}
	if len(tokens) == 0 {
		return
	}
	_ = h.call(ctx, "workspace.report_metadata", map[string]any{
		"workspace_id": workspaceID,
		"source":       "delta-mux",
		"tokens":       tokens,
	}, nil)
}

// OpenPane focuses the target worktree workspace, splits its active pane right,
// and executes the worktree pane launcher script inside the new pane.
func (h *HerdrDriver) OpenPane(ctx context.Context, spec PaneSpec) error {
	workspaces, err := h.listWorkspaces(ctx)
	if err != nil {
		return err
	}
	ws, ok := findWorkspace(workspaces, spec.TabID, spec.TabName)
	if !ok {
		return fmt.Errorf("herdr workspace %q not found", spec.TabName)
	}
	if err := h.call(ctx, "workspace.focus", map[string]string{"workspace_id": ws.WorkspaceID}, nil); err != nil {
		return err
	}

	nodePart := sanitizeScriptToken(spec.NodeID)
	panePart := sanitizeScriptToken(spec.PaneName)
	launcher, err := WriteLauncherScript(h.LauncherDir, nodePart+"-pane-"+panePart, TabSpec{
		NodeID:           spec.NodeID,
		TabName:          spec.TabName,
		TabID:            ws.WorkspaceID,
		WorkDir:          spec.WorkDir,
		Command:          spec.Command,
		Env:              spec.Env,
		CDPathDirs:       spec.CDPathDirs,
		ShimDir:          spec.ShimDir,
		ShellInitDir:     spec.ShellInitDir,
		DeltaMuxBin:      spec.DeltaMuxBin,
		SkipResumePrompt: spec.SkipResumePrompt,
		ProjectNames:     spec.ProjectNames,
		CurrentProject:   spec.CurrentProject,
	})
	if err != nil {
		return err
	}

	splitParams := map[string]any{
		"workspace_id": ws.WorkspaceID,
		"direction":    "right",
		"focus":        true,
	}
	if wd := strings.TrimSpace(spec.WorkDir); wd != "" {
		splitParams["cwd"] = wd
	}
	var splitRes struct {
		Pane herdrPaneInfo `json:"pane"`
	}
	if err := h.call(ctx, "pane.split", splitParams, &splitRes); err != nil {
		return err
	}
	paneID := strings.TrimSpace(splitRes.Pane.PaneID)
	if paneID == "" {
		return fmt.Errorf("herdr pane.split returned empty pane_id")
	}
	if paneName := strings.TrimSpace(spec.PaneName); paneName != "" {
		_ = h.call(ctx, "pane.rename", map[string]string{
			"pane_id": paneID,
			"label":   paneName,
		}, nil)
	}
	return h.call(ctx, "pane.send_input", map[string]any{
		"pane_id": paneID,
		"text":    "exec " + shellQuote(launcher),
		"keys":    []string{"Enter"},
	}, nil)
}

// CloseTab closes the Herdr workspace matching handle (idempotent if already closed).
func (h *HerdrDriver) CloseTab(ctx context.Context, handle TabHandle) error {
	workspaces, err := h.listWorkspaces(ctx)
	if err != nil {
		return err
	}
	ws, ok := findWorkspace(workspaces, handle.ID, handle.Name)
	if !ok {
		return nil
	}
	err = h.call(ctx, "workspace.close", map[string]any{
		"workspace_id": ws.WorkspaceID,
	}, nil)
	if err != nil && isHerdrErrorCode(err, "workspace_group_close_required") {
		return h.call(ctx, "workspace.close", map[string]any{
			"workspace_id": ws.WorkspaceID,
			"close_group":  true,
		}, nil)
	}
	return err
}
