package mux

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/FinleyGe/delta-mux/internal/delta"
)

// HerdrAppDriver implements MuxDriver and AttachableDriver backed by the Herdr desktop app
// (`Herdr.app` / `herdr-app`) control Unix socket (`$HERDR_APP_HOME/herdr-app.sock`),
// mapping each Delta worktree 1:1 to a Herdr.app Space (Option A).
type HerdrAppDriver struct {
	BinPath     string
	AppHome     string // Optional HERDR_APP_HOME override (empty uses $HERDR_APP_HOME or ~/.config/herdr-app).
	LauncherDir string
	SocketPath  string // Optional explicit socket path (primarily for tests).
}

// FindHerdrApp locates the `herdr-app` binary.
func FindHerdrApp() (string, error) {
	if p, err := exec.LookPath("herdr-app"); err == nil {
		return p, nil
	}
	var candidates []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates,
			filepath.Join(home, ".local", "bin", "herdr-app"),
			filepath.Join(home, "Applications", "Herdr.app", "Contents", "MacOS", "Herdr"),
		)
	}
	candidates = append(candidates,
		"/Applications/Herdr.app/Contents/MacOS/Herdr",
		"/opt/homebrew/bin/herdr-app",
		"/usr/local/bin/herdr-app",
	)
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return c, nil
		}
	}
	return "", fmt.Errorf("herdr-app binary not found (install Herdr Desktop from https://herdr.dev)")
}

// NewHerdrAppDriver creates a HerdrAppDriver, resolving `herdr-app` if binPath is empty.
func NewHerdrAppDriver(binPath, appHome, launcherDir string) *HerdrAppDriver {
	if strings.TrimSpace(binPath) == "" {
		if found, err := FindHerdrApp(); err == nil {
			binPath = found
		}
	}
	return &HerdrAppDriver{
		BinPath:     binPath,
		AppHome:     strings.TrimSpace(appHome),
		LauncherDir: launcherDir,
	}
}

func (h *HerdrAppDriver) Name() string {
	return BackendHerdrApp
}

func (h *HerdrAppDriver) BinaryPath() string {
	return h.BinPath
}

func (h *HerdrAppDriver) Session() string {
	if s := strings.TrimSpace(h.AppHome); s != "" {
		return s
	}
	return "default"
}

func (h *HerdrAppDriver) Available() error {
	if h.BinPath == "" {
		p, err := FindHerdrApp()
		if err != nil {
			return err
		}
		h.BinPath = p
	}
	if _, err := os.Stat(h.BinPath); err != nil {
		return fmt.Errorf("herdr-app binary %q not accessible: %w", h.BinPath, err)
	}
	return nil
}

// Version returns `herdr-app --version` output.
func (h *HerdrAppDriver) Version(ctx context.Context) (string, error) {
	if err := h.Available(); err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, h.BinPath, "--version")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("herdr-app --version: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// HerdrAppHomeDir returns the active Herdr.app home directory.
func HerdrAppHomeDir(override string) string {
	if p := strings.TrimSpace(override); p != "" {
		return p
	}
	if p := strings.TrimSpace(os.Getenv("HERDR_APP_HOME")); p != "" {
		return p
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config", "herdr-app")
	}
	return filepath.Join(os.TempDir(), "herdr-app")
}

// HerdrAppSocketPath returns the Herdr.app control Unix socket path (`<home>/herdr-app.sock`).
func HerdrAppSocketPath(appHome string) string {
	return filepath.Join(HerdrAppHomeDir(appHome), "herdr-app.sock")
}

// ResolveSocketPath returns the Unix socket path targeted by this HerdrAppDriver.
func (h *HerdrAppDriver) ResolveSocketPath() string {
	if s := strings.TrimSpace(h.SocketPath); s != "" {
		return s
	}
	return HerdrAppSocketPath(h.AppHome)
}

// FindNativeHerdrAppKeys reads `<appHome>/keys.json` (read-only) if present.
func FindNativeHerdrAppKeys(appHome string) (keysPath string, content string, found bool) {
	p := filepath.Join(HerdrAppHomeDir(appHome), "keys.json")
	raw, err := os.ReadFile(p)
	if err != nil {
		return p, "", false
	}
	return p, string(raw), true
}

// HasDeltaMuxHerdrAppKeybind reports whether a Herdr.app `keys.json` already binds a delta-mux command.
func HasDeltaMuxHerdrAppKeybind(content string) bool {
	return strings.Contains(content, "delta-mux")
}

// NormalizeHerdrAppKey converts a configured hotkey (e.g. "Ctrl \\") into Herdr.app's `keys.json` syntax (e.g. "ctrl-\\").
func NormalizeHerdrAppKey(raw string) (string, error) {
	herdrKey, err := NormalizeHerdrKey(raw)
	if err != nil || herdrKey == "" {
		return herdrKey, err
	}
	parts := strings.Split(herdrKey, "+")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		switch p {
		case "prefix":
			continue
		case "backslash":
			out = append(out, `\`)
		case "minus":
			out = append(out, "-")
		case "plus":
			out = append(out, "+")
		case "comma":
			out = append(out, ",")
		case "backtick":
			out = append(out, "`")
		default:
			out = append(out, p)
		}
	}
	return strings.Join(out, "-"), nil
}

// RecommendedHerdrAppKeybindSnippet returns a snippet users can add under "global" in ~/.config/herdr-app/keys.json
// to open the delta-mux TUI from any Herdr.app tab.
func RecommendedHerdrAppKeybindSnippet(toggleKey, deltaMuxBin string) string {
	k, err := NormalizeHerdrAppKey(toggleKey)
	if err != nil || k == "" {
		k = `ctrl-\`
	}
	bin := strings.TrimSpace(deltaMuxBin)
	if bin == "" {
		bin = "delta-mux"
	}
	entry := map[string]any{
		"command": "terminal.open",
		"args": map[string]any{
			"place": "tab",
			"name":  "delta-mux",
			"argv":  []string{bin, "tui", "--close-on-select"},
		},
	}
	raw, _ := json.Marshal(entry)
	keyJSON, _ := json.Marshal(k)
	return fmt.Sprintf("%s: %s", string(keyJSON), string(raw))
}

// AttachCommandWithOptions builds the command to open or raise the Herdr desktop app window.
func (h *HerdrAppDriver) AttachCommandWithOptions(_ AttachOptions) (*exec.Cmd, error) {
	if err := h.Available(); err != nil {
		return nil, err
	}
	cmd := exec.Command(h.BinPath)
	env := delta.CleanEnv(os.Environ())
	if home := strings.TrimSpace(h.AppHome); home != "" {
		env = setEnvVar(env, "HERDR_APP_HOME", home)
	}
	cmd.Env = env
	return cmd, nil
}

// --- Herdr.app Unix Socket JSON client ---

type herdrAppTerminal struct {
	Terminal string `json:"terminal"`
	Pane     string `json:"pane"`
	Status   string `json:"status"`
}

type herdrAppTab struct {
	ID        string             `json:"id"`
	Name      string             `json:"name"`
	Active    bool               `json:"active"`
	Settled   bool               `json:"settled"`
	Terminals []herdrAppTerminal `json:"terminals"`
}

type herdrAppSpace struct {
	ID      string        `json:"id"`
	Name    string        `json:"name"`
	Folder  string        `json:"folder"`
	Machine *string       `json:"machine"`
	Active  bool          `json:"active"`
	Tabs    []herdrAppTab `json:"tabs"`
}

type herdrAppWorld struct {
	Spaces []herdrAppSpace `json:"spaces"`
}

func (h *HerdrAppDriver) call(ctx context.Context, req map[string]any, defaultTimeout time.Duration, out any) error {
	sockPath := h.ResolveSocketPath()
	if sockPath == "" {
		return ErrNoActiveSession
	}
	if _, err := os.Stat(sockPath); err != nil {
		if os.IsNotExist(err) {
			return ErrNoActiveSession
		}
		return fmt.Errorf("stat herdr-app socket %s: %w", sockPath, err)
	}

	if ctx == nil {
		ctx = context.Background()
	}
	if defaultTimeout <= 0 {
		defaultTimeout = 5 * time.Second
	}
	deadline, hasDeadline := ctx.Deadline()
	if !hasDeadline {
		deadline = time.Now().Add(defaultTimeout)
	}

	dialer := &net.Dialer{Deadline: deadline}
	conn, err := dialer.DialContext(ctx, "unix", sockPath)
	if err != nil {
		if isHerdrNoSessionErr(err) {
			return ErrNoActiveSession
		}
		return fmt.Errorf("connect herdr-app socket %s: %w", sockPath, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(deadline)

	payload, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("marshal herdr-app request: %w", err)
	}
	payload = append(payload, '\n')
	if _, err := conn.Write(payload); err != nil {
		return fmt.Errorf("write herdr-app request: %w", err)
	}

	reader := bufio.NewReader(conn)
	line, err := reader.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return fmt.Errorf("read herdr-app response: %w", err)
	}

	var errCheck struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(line, &errCheck) == nil && strings.TrimSpace(errCheck.Error) != "" {
		return fmt.Errorf("herdr-app: %s", strings.TrimSpace(errCheck.Error))
	}
	if out != nil && len(line) > 0 {
		if err := json.Unmarshal(line, out); err != nil {
			return fmt.Errorf("decode herdr-app response: %w", err)
		}
	}
	return nil
}

func (h *HerdrAppDriver) doCommand(ctx context.Context, command string, args map[string]any, timeout time.Duration, out any) error {
	req := map[string]any{"do": command}
	if args != nil {
		req["args"] = args
	} else {
		req["args"] = map[string]any{}
	}
	return h.call(ctx, req, timeout, out)
}

func (h *HerdrAppDriver) listSpaces(ctx context.Context) ([]herdrAppSpace, error) {
	var world herdrAppWorld
	if err := h.call(ctx, map[string]any{"ls": true}, 5*time.Second, &world); err != nil {
		return nil, err
	}
	return world.Spaces, nil
}

func findAppSpace(spaces []herdrAppSpace, id, name string) (herdrAppSpace, bool) {
	id = strings.TrimSpace(id)
	name = strings.TrimSpace(name)
	if id != "" {
		for _, sp := range spaces {
			if sp.ID == id {
				return sp, true
			}
		}
	}
	if name != "" {
		for _, sp := range spaces {
			if sp.Name == name {
				return sp, true
			}
		}
	}
	return herdrAppSpace{}, false
}

// SpaceForTerminal resolves the Herdr.app space ID and name containing terminalAddr ($HC_TERMINAL_ID).
func (h *HerdrAppDriver) SpaceForTerminal(ctx context.Context, terminalAddr string) (spaceID, spaceName string, ok bool) {
	terminalAddr = strings.TrimSpace(terminalAddr)
	if terminalAddr == "" {
		return "", "", false
	}
	spaces, err := h.listSpaces(ctx)
	if err != nil {
		return "", "", false
	}
	for _, sp := range spaces {
		for _, tab := range sp.Tabs {
			for _, term := range tab.Terminals {
				if term.Terminal == terminalAddr {
					return sp.ID, sp.Name, true
				}
			}
		}
	}
	return "", "", false
}

// ListTabs returns the names of all currently open Herdr.app spaces.
func (h *HerdrAppDriver) ListTabs(ctx context.Context) ([]string, error) {
	spaces, err := h.listSpaces(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(spaces))
	for _, sp := range spaces {
		if name := strings.TrimSpace(sp.Name); name != "" {
			out = append(out, name)
		}
	}
	return out, nil
}

// FocusTab selects the Herdr.app space identified by handle.
func (h *HerdrAppDriver) FocusTab(ctx context.Context, handle TabHandle) error {
	id := strings.TrimSpace(handle.ID)
	if id != "" {
		err := h.doCommand(ctx, "space.select", map[string]any{"id": id}, 5*time.Second, nil)
		if err == nil {
			return nil
		}
		if strings.TrimSpace(handle.Name) == "" {
			return err
		}
	}
	if strings.TrimSpace(handle.Name) == "" {
		return fmt.Errorf("space name is empty")
	}
	spaces, err := h.listSpaces(ctx)
	if err != nil {
		return err
	}
	sp, ok := findAppSpace(spaces, "", handle.Name)
	if !ok {
		return fmt.Errorf("herdr-app space %q not found", handle.Name)
	}
	return h.doCommand(ctx, "space.select", map[string]any{"id": sp.ID}, 5*time.Second, nil)
}

// RenameTab renames an open Herdr.app space without stealing focus.
// If no matching open space exists, returns newName without error.
func (h *HerdrAppDriver) RenameTab(ctx context.Context, handle TabHandle, newName string) (TabHandle, error) {
	newName = strings.TrimSpace(newName)
	if newName == "" {
		return handle, fmt.Errorf("new space name is empty")
	}
	if handle.Name == newName {
		return handle, nil
	}

	spaces, err := h.listSpaces(ctx)
	if err != nil {
		return handle, err
	}
	sp, ok := findAppSpace(spaces, handle.ID, handle.Name)
	if !ok {
		return TabHandle{Name: newName}, nil
	}
	if err := h.doCommand(ctx, "space.rename", map[string]any{
		"id":   sp.ID,
		"name": newName,
	}, 5*time.Second, nil); err != nil {
		return handle, err
	}
	return TabHandle{Name: newName, ID: sp.ID}, nil
}

// EnsureTab focuses an existing Herdr.app space for this worktree, or creates a new Space
// running the worktree launcher script directly via `space.new` argv.
func (h *HerdrAppDriver) EnsureTab(ctx context.Context, spec TabSpec) (TabHandle, error) {
	spaces, err := h.listSpaces(ctx)
	if err != nil {
		return TabHandle{Name: spec.TabName}, err
	}
	if sp, ok := findAppSpace(spaces, spec.TabID, spec.TabName); ok {
		if err := h.doCommand(ctx, "space.select", map[string]any{"id": sp.ID}, 5*time.Second, nil); err != nil {
			return TabHandle{Name: spec.TabName, ID: sp.ID}, err
		}
		return TabHandle{Name: spec.TabName, ID: sp.ID}, nil
	}

	baseName := strings.TrimSpace(spec.NodeID)
	if baseName == "" {
		baseName = "tab"
	}
	launcher, err := WriteLauncherScript(h.LauncherDir, baseName, spec)
	if err != nil {
		return TabHandle{}, err
	}

	tabLabel := strings.TrimSpace(spec.CurrentProject)
	if tabLabel == "" {
		tabLabel = "main"
	}
	args := map[string]any{
		"name":  spec.TabName,
		"tab":   tabLabel,
		"argv":  []string{launcher},
		"focus": true,
	}
	if wd := strings.TrimSpace(spec.WorkDir); wd != "" {
		args["folder"] = wd
	}
	var created struct {
		Space    string `json:"space"`
		Tab      string `json:"tab"`
		Terminal string `json:"terminal"`
	}
	if err := h.doCommand(ctx, "space.new", args, 45*time.Second, &created); err != nil {
		return TabHandle{Name: spec.TabName}, err
	}
	return TabHandle{Name: spec.TabName, ID: strings.TrimSpace(created.Space)}, nil
}

// OpenPane focuses the target Herdr.app space and opens a split pane on the right
// running the worktree pane launcher script directly via `terminal.open` argv.
func (h *HerdrAppDriver) OpenPane(ctx context.Context, spec PaneSpec) error {
	spaces, err := h.listSpaces(ctx)
	if err != nil {
		return err
	}
	sp, ok := findAppSpace(spaces, spec.TabID, spec.TabName)
	if !ok {
		return fmt.Errorf("herdr-app space %q not found", spec.TabName)
	}
	if err := h.doCommand(ctx, "space.select", map[string]any{"id": sp.ID}, 5*time.Second, nil); err != nil {
		return err
	}

	nodePart := sanitizeScriptToken(spec.NodeID)
	panePart := sanitizeScriptToken(spec.PaneName)
	launcher, err := WriteLauncherScript(h.LauncherDir, nodePart+"-pane-"+panePart, TabSpec{
		NodeID:           spec.NodeID,
		TabName:          spec.TabName,
		TabID:            sp.ID,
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

	args := map[string]any{
		"place": "right",
		"argv":  []string{launcher},
	}
	if wd := strings.TrimSpace(spec.WorkDir); wd != "" {
		args["folder"] = wd
	}
	if paneName := strings.TrimSpace(spec.PaneName); paneName != "" {
		args["name"] = paneName
	}
	var opened struct {
		Pane     string `json:"pane"`
		Terminal string `json:"terminal"`
	}
	if err := h.doCommand(ctx, "terminal.open", args, 45*time.Second, &opened); err != nil {
		return err
	}
	if paneID := strings.TrimSpace(opened.Pane); paneID != "" && strings.TrimSpace(spec.PaneName) != "" {
		_ = h.doCommand(ctx, "pane.rename", map[string]any{
			"pane": paneID,
			"name": strings.TrimSpace(spec.PaneName),
		}, 5*time.Second, nil)
	}
	return nil
}

// CloseTab closes the Herdr.app space matching handle with confirmed=true (idempotent if already closed).
func (h *HerdrAppDriver) CloseTab(ctx context.Context, handle TabHandle) error {
	spaces, err := h.listSpaces(ctx)
	if err != nil {
		return err
	}
	sp, ok := findAppSpace(spaces, handle.ID, handle.Name)
	if !ok {
		return nil
	}
	return h.doCommand(ctx, "space.close", map[string]any{
		"id":        sp.ID,
		"confirmed": true,
	}, 5*time.Second, nil)
}
