package mux

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Supported multiplexer backend names.
const (
	BackendZellij   = "zellij"
	BackendHerdr    = "herdr"
	BackendHerdrApp = "herdr-app"
)

// ErrNoActiveSession indicates the multiplexer binary is installed,
// but no interactive session is currently running to host worktrees.
var ErrNoActiveSession = errors.New("no active multiplexer session")

// AttachOptions configures runtime multiplexer session attachment and optional
// non-invasive floating/popup TUI hotkey injection.
type AttachOptions struct {
	ToggleTUIKey      string
	DeltaMuxBin       string
	RuntimeConfigPath string
}

// TabSpec describes a worktree terminal tab (Zellij) or workspace (Herdr) to open or focus.
type TabSpec struct {
	NodeID           string
	TabName          string
	TabID            string
	WorkDir          string
	Command          string
	SetupCommand     string
	Env              map[string]string
	CDPathDirs       []string
	ShimDir          string
	ShellInitDir     string
	DeltaMuxBin      string
	SkipResumePrompt bool
	ProjectNames     []string
	CurrentProject   string
}

// PaneSpec describes a new tiled pane to open inside an existing worktree tab/workspace.
type PaneSpec struct {
	NodeID           string
	TabName          string
	TabID            string
	PaneName         string
	WorkDir          string
	Command          string
	Env              map[string]string
	CDPathDirs       []string
	ShimDir          string
	ShellInitDir     string
	DeltaMuxBin      string
	SkipResumePrompt bool
	ProjectNames     []string
	CurrentProject   string
}

// TabHandle identifies a multiplexer tab (Zellij) or workspace (Herdr).
type TabHandle struct {
	Name string
	ID   string
}

// MuxDriver abstracts terminal multiplexers (Zellij and Herdr).
type MuxDriver interface {
	Name() string
	Available() error
	EnsureTab(ctx context.Context, spec TabSpec) (TabHandle, error)
	OpenPane(ctx context.Context, spec PaneSpec) error
	FocusTab(ctx context.Context, handle TabHandle) error
	RenameTab(ctx context.Context, handle TabHandle, newName string) (TabHandle, error)
	CloseTab(ctx context.Context, handle TabHandle) error

	ListTabs(ctx context.Context) ([]string, error)
}

// AttachableDriver extends MuxDriver with interactive session attachment and diagnostics.
type AttachableDriver interface {
	MuxDriver
	Version(ctx context.Context) (string, error)
	BinaryPath() string
	Session() string
	AttachCommandWithOptions(opts AttachOptions) (*exec.Cmd, error)
}

// NewDriver constructs the configured multiplexer driver ("zellij", "herdr", or "herdr-app").
func NewDriver(backend, sessionName, launcherDir string) (AttachableDriver, error) {
	switch strings.ToLower(strings.TrimSpace(backend)) {
	case "", BackendZellij:
		return NewZellijDriver("", sessionName, launcherDir), nil
	case BackendHerdr:
		return NewHerdrDriver("", sessionName, launcherDir), nil
	case BackendHerdrApp:
		return NewHerdrAppDriver("", sessionName, launcherDir), nil
	default:
		return nil, fmt.Errorf("unsupported mux backend %q (supported: %s, %s, %s)", backend, BackendZellij, BackendHerdr, BackendHerdrApp)
	}
}

// ActiveBackendFromEnv returns the multiplexer currently hosting this process,
// or "" when running outside any supported multiplexer.
func ActiveBackendFromEnv() string {
	if strings.TrimSpace(os.Getenv("HERDR_ENV")) == "1" ||
		strings.TrimSpace(os.Getenv("HERDR_ACTIVE_WORKSPACE_ID")) != "" ||
		strings.TrimSpace(os.Getenv("HERDR_WORKSPACE_ID")) != "" {
		return BackendHerdr
	}
	if strings.TrimSpace(os.Getenv("ZELLIJ")) != "" {
		return BackendZellij
	}
	if strings.TrimSpace(os.Getenv("HC_TERMINAL_ID")) != "" {
		return BackendHerdrApp
	}
	return ""
}

// MatchToggleKey reports whether a Bubbletea KeyMsg string (e.g. "ctrl+\\")
// matches the configured toggle_tui_key (e.g. "Ctrl \\" or "ctrl+backslash").
// Prefix-chords (e.g. "prefix+g") never match a single keypress.
func MatchToggleKey(keyMsg, toggleTUIKey string) bool {
	herdrKey, err := NormalizeHerdrKey(toggleTUIKey)
	if err != nil || herdrKey == "" || strings.HasPrefix(herdrKey, "prefix+") {
		return false
	}
	got := strings.ToLower(strings.TrimSpace(keyMsg))
	if got == "" {
		return false
	}
	parts := strings.Split(herdrKey, "+")
	last := parts[len(parts)-1]
	prefix := strings.Join(parts[:len(parts)-1], "+")

	var keyCandidates []string
	switch last {
	case "backslash":
		keyCandidates = []string{`\`}
	case "minus":
		keyCandidates = []string{"-"}
	case "plus":
		keyCandidates = []string{"+"}
	case "comma":
		keyCandidates = []string{","}
	case "backtick":
		keyCandidates = []string{"`"}
	case "space":
		if prefix == "ctrl" {
			return got == "ctrl+@" || got == "ctrl+space" || got == "ctrl+ "
		}
		keyCandidates = []string{" ", "space"}
	default:
		keyCandidates = []string{last}
	}
	for _, cand := range keyCandidates {
		want := cand
		if prefix != "" {
			want = prefix + "+" + cand
		}
		if got == want {
			return true
		}
	}
	return false
}

