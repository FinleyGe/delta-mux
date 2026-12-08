package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/FinleyGe/delta-mux/internal/daemon"
	"github.com/FinleyGe/delta-mux/internal/mux"
	"github.com/FinleyGe/delta-mux/internal/store"
)

// PaneController abstracts the Zellij pane operations needed by FloatingGuard.
type PaneController interface {
	ListPanes(ctx context.Context) ([]mux.PaneInfo, error)
	ClosePane(ctx context.Context, paneID int) error
	ClosePaneDetached(ctx context.Context, paneID int) error
}

// GuardOptions configures singleton/toggle coordination for floating TUI invocations.
type GuardOptions struct {
	DataDir      string
	Session      string
	RawPaneID    string
	Panes        PaneController
	IgnoreSIGHUP bool

	// Optional test hooks (default to real OS operations when nil/zero).
	SelfPID      int
	IsPIDAlive   func(int) bool
	TerminatePID func(int)
}

type tuiInstanceRecord struct {
	PID       int       `json:"pid"`
	PaneID    int       `json:"pane_id"`
	Session   string    `json:"session,omitempty"`
	TabID     int       `json:"tab_id"`
	StartedAt time.Time `json:"started_at"`
}

// FloatingGuard holds ownership of the active floating TUI slot and ensures clean
// teardown of both the state record and the floating Zellij pane on exit.
type FloatingGuard struct {
	dataDir      string
	selfPID      int
	selfPaneID   int
	canCloseSelf bool
	ignoreSIGHUP bool
	panes        PaneController
	once         sync.Once
}

// AcquireFloatingGuard serializes floating TUI launches across rapid shortcut presses:
//   - If a live floating TUI is already open in the same tab, it terminates and closes
//     the existing instance plus any stale/held floating TUI panes, closes this pane,
//     and returns shouldRun=false (toggle-close).
//   - If a live floating TUI is open in a different tab, it terminates and closes the
//     old one, cleans up any stale/held floating TUI panes, records this instance, and
//     returns shouldRun=true (move to current tab).
//   - Otherwise, it cleans up any stale/held floating TUI panes, records this instance,
//     and returns shouldRun=true.
func AcquireFloatingGuard(ctx context.Context, opts GuardOptions) (*FloatingGuard, bool, error) {
	if opts.DataDir == "" {
		return nil, false, fmt.Errorf("tui guard data dir is empty")
	}
	if err := os.MkdirAll(opts.DataDir, 0o755); err != nil {
		return nil, false, fmt.Errorf("create data dir: %w", err)
	}

	selfPID := opts.SelfPID
	if selfPID <= 0 {
		selfPID = os.Getpid()
	}
	isAlive := opts.IsPIDAlive
	if isAlive == nil {
		isAlive = daemon.IsPIDAlive
	}
	terminate := opts.TerminatePID
	if terminate == nil {
		terminate = func(pid int) {
			terminateProcess(pid, isAlive)
		}
	}

	lockFile, err := acquireFileLock(store.TUILockPath(opts.DataDir))
	if err != nil {
		return nil, false, err
	}
	unlocked := false
	unlock := func() {
		if unlocked {
			return
		}
		unlocked = true
		releaseFileLock(lockFile)
	}
	defer unlock()

	selfPaneID, hasSelfPane := mux.ParsePaneID(opts.RawPaneID)
	if !hasSelfPane {
		selfPaneID = -1
	}

	selfTabID := -1
	selfIsFloating := false
	listOK := false
	var livePanes []mux.PaneInfo
	var stalePanes []mux.PaneInfo

	if opts.Panes != nil && hasSelfPane {
		listCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		panes, listErr := opts.Panes.ListPanes(listCtx)
		cancel()
		if listErr == nil {
			listOK = true
			for _, p := range panes {
				if !p.IsPlugin && p.ID == selfPaneID {
					selfTabID = p.TabID
					selfIsFloating = p.IsFloating
					continue
				}
				if !mux.IsFloatingTUIPane(p) {
					continue
				}
				if p.Exited || p.IsHeld {
					stalePanes = append(stalePanes, p)
				} else {
					livePanes = append(livePanes, p)
				}
			}
		}
	}

	statePath := store.TUIStatePath(opts.DataDir)
	prev, hasPrev := readInstanceRecord(statePath)
	prevAlive := hasPrev && prev.PID > 0 && prev.PID != selfPID && prev.Session == opts.Session && isAlive(prev.PID)
	prevTabID := -1
	if hasPrev {
		prevTabID = prev.TabID
	}
	if prevAlive && prev.PaneID >= 0 {
		for _, p := range livePanes {
			if p.ID == prev.PaneID {
				prevTabID = p.TabID
				break
			}
		}
	}

	sameTabExisting := false
	for _, p := range livePanes {
		if selfTabID >= 0 && p.TabID == selfTabID {
			sameTabExisting = true
			break
		}
	}
	if !sameTabExisting && prevAlive {
		if selfTabID < 0 || prevTabID < 0 || prevTabID == selfTabID {
			sameTabExisting = true
		}
	}

	// Never close a pane that Zellij explicitly reported as tiled (non-floating).
	canCloseSelf := hasSelfPane && ((listOK && selfIsFloating) || !listOK)

	closed := make(map[int]bool)
	closePaneOnce := func(id int) {
		if opts.Panes == nil || id < 0 || id == selfPaneID || closed[id] {
			return
		}
		closed[id] = true
		cctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = opts.Panes.ClosePane(cctx, id)
		cancel()
	}

	if sameTabExisting {
		if prevAlive {
			terminate(prev.PID)
		}
		for _, p := range livePanes {
			closePaneOnce(p.ID)
		}
		for _, p := range stalePanes {
			closePaneOnce(p.ID)
		}
		if prevAlive && prev.PaneID >= 0 {
			closePaneOnce(prev.PaneID)
		}
		_ = os.Remove(statePath)
		unlock()

		if canCloseSelf && opts.Panes != nil && selfPaneID >= 0 {
			closeSelfPane(opts.Panes, selfPaneID, opts.IgnoreSIGHUP)
		}
		return nil, false, nil
	}

	// Cross-tab move: shut down any live floating TUI open in another tab.
	if prevAlive {
		terminate(prev.PID)
	}
	for _, p := range livePanes {
		closePaneOnce(p.ID)
	}
	if prevAlive && prev.PaneID >= 0 {
		closePaneOnce(prev.PaneID)
	}

	// Always reap exited/held floating TUI panes (works around Zellij close_on_exit bug #4559).
	for _, p := range stalePanes {
		closePaneOnce(p.ID)
	}

	rec := tuiInstanceRecord{
		PID:       selfPID,
		PaneID:    selfPaneID,
		Session:   opts.Session,
		TabID:     selfTabID,
		StartedAt: time.Now().UTC(),
	}
	if err := writeInstanceRecord(statePath, rec); err != nil {
		return nil, false, err
	}

	return &FloatingGuard{
		dataDir:      opts.DataDir,
		selfPID:      selfPID,
		selfPaneID:   selfPaneID,
		canCloseSelf: canCloseSelf,
		ignoreSIGHUP: opts.IgnoreSIGHUP,
		panes:        opts.Panes,
	}, true, nil
}

// Release removes this instance's state record (only if still owned by this PID)
// and, when closeSelf is true, closes its floating Zellij pane to prevent held zombies.
func (g *FloatingGuard) Release(closeSelf bool) {
	if g == nil {
		return
	}
	g.once.Do(func() {
		lockFile, err := acquireFileLock(store.TUILockPath(g.dataDir))
		if err == nil {
			statePath := store.TUIStatePath(g.dataDir)
			if cur, ok := readInstanceRecord(statePath); ok && cur.PID == g.selfPID {
				_ = os.Remove(statePath)
			}
			releaseFileLock(lockFile)
		}
		if closeSelf && g.canCloseSelf && g.panes != nil && g.selfPaneID >= 0 {
			closeSelfPane(g.panes, g.selfPaneID, g.ignoreSIGHUP)
		}
	})
}

func closeSelfPane(panes PaneController, paneID int, ignoreSIGHUP bool) {
	if ignoreSIGHUP {
		signal.Ignore(syscall.SIGHUP)
	}
	cctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = panes.ClosePaneDetached(cctx, paneID)
}

func acquireFileLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock %s: %w", path, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("acquire lock %s: %w", path, err)
	}
	return f, nil
}

func releaseFileLock(f *os.File) {
	if f == nil {
		return
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = f.Close()
}

func readInstanceRecord(path string) (tuiInstanceRecord, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return tuiInstanceRecord{}, false
	}
	var rec tuiInstanceRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return tuiInstanceRecord{}, false
	}
	return rec, true
}

func writeInstanceRecord(path string, rec tuiInstanceRecord) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d.tmp", path, rec.PID)
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return fmt.Errorf("write tui state temp: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("commit tui state: %w", err)
	}
	return nil
}

func terminateProcess(pid int, isAlive func(int) bool) {
	if pid <= 0 || pid == os.Getpid() {
		return
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
	deadline := time.Now().Add(400 * time.Millisecond)
	for time.Now().Before(deadline) {
		if !isAlive(pid) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	killDeadline := time.Now().Add(100 * time.Millisecond)
	for time.Now().Before(killDeadline) {
		if !isAlive(pid) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
}
