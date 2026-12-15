package mux

import (
	"context"
	"errors"
)

// ErrNoActiveSession indicates the multiplexer binary is installed,
// but no interactive session is currently running to host tabs.
var ErrNoActiveSession = errors.New("no active multiplexer session")

// TabSpec describes a worktree terminal tab to open or focus.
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

// PaneSpec describes a new tiled pane to open inside an existing worktree tab.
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

// TabHandle identifies a multiplexer tab.
type TabHandle struct {
	Name string
	ID   string
}

// MuxDriver abstracts terminal multiplexers (Zellij today, cmux or others later).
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
