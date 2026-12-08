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
	NodeID       string
	TabName      string
	TabID        string
	WorkDir      string
	Command      string
	SetupCommand string
	Env          map[string]string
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
	FocusTab(ctx context.Context, handle TabHandle) error
	CloseTab(ctx context.Context, handle TabHandle) error
	ListTabs(ctx context.Context) ([]string, error)
}
