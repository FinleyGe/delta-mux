package tui

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"

	"github.com/FinleyGe/delta-mux/internal/mux"
	"github.com/FinleyGe/delta-mux/internal/store"
)

type fakePaneController struct {
	mu             sync.Mutex
	panes          []mux.PaneInfo
	listErr        error
	closed         []int
	closedDetached []int
}

func (f *fakePaneController) ListPanes(ctx context.Context) ([]mux.PaneInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := make([]mux.PaneInfo, len(f.panes))
	copy(out, f.panes)
	return out, nil
}

func (f *fakePaneController) ClosePane(ctx context.Context, paneID int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = append(f.closed, paneID)
	return nil
}

func (f *fakePaneController) ClosePaneDetached(ctx context.Context, paneID int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closedDetached = append(f.closedDetached, paneID)
	return nil
}

func TestAcquireFloatingGuardFreshOpenAndRelease(t *testing.T) {
	dir := t.TempDir()
	ctrl := &fakePaneController{
		panes: []mux.PaneInfo{
			{ID: 1, IsFloating: true, Exited: true, IsHeld: true, TabID: 0, TerminalCommand: "/usr/local/bin/delta-mux tui --close-on-select"},
			{ID: 5, IsFloating: true, Exited: false, IsHeld: false, TabID: 0, TerminalCommand: "/usr/local/bin/delta-mux tui --close-on-select"},
			{ID: 2, IsFloating: false, Exited: false, TabID: 0, TerminalCommand: "/opt/homebrew/bin/fish"},
		},
	}

	guard, shouldRun, err := AcquireFloatingGuard(context.Background(), GuardOptions{
		DataDir:    dir,
		Session:    "delta-mux",
		RawPaneID:  "5",
		Panes:      ctrl,
		SelfPID:    1001,
		IsPIDAlive: func(int) bool { return false },
	})
	if err != nil {
		t.Fatalf("AcquireFloatingGuard failed: %v", err)
	}
	if !shouldRun || guard == nil {
		t.Fatalf("expected fresh open to run, got shouldRun=%v guard=%v", shouldRun, guard)
	}
	// Stale exited/held floating TUI pane 1 should have been reaped.
	if len(ctrl.closed) != 1 || ctrl.closed[0] != 1 {
		t.Fatalf("expected stale pane 1 closed, got %v", ctrl.closed)
	}
	rec, ok := readInstanceRecord(store.TUIStatePath(dir))
	if !ok || rec.PID != 1001 || rec.PaneID != 5 || rec.TabID != 0 {
		t.Fatalf("unexpected tui.json record: ok=%v rec=%+v", ok, rec)
	}

	// Releasing cleanly closes self floating pane and deletes tui.json.
	guard.Release(true)
	if _, err := os.Stat(store.TUIStatePath(dir)); !os.IsNotExist(err) {
		t.Fatalf("expected tui.json removed after Release, err=%v", err)
	}
	if len(ctrl.closedDetached) != 1 || ctrl.closedDetached[0] != 5 {
		t.Fatalf("expected self pane 5 closed detached, got %v", ctrl.closedDetached)
	}
}

func TestAcquireFloatingGuardToggleCloseSameTab(t *testing.T) {
	dir := t.TempDir()
	alive := map[int]bool{1001: true}
	var terminated []int

	// First instance opens in Tab 0, pane 5.
	ctrl1 := &fakePaneController{
		panes: []mux.PaneInfo{
			{ID: 5, IsFloating: true, TabID: 0, TerminalCommand: "/usr/local/bin/delta-mux tui --close-on-select"},
		},
	}
	guard1, shouldRun, err := AcquireFloatingGuard(context.Background(), GuardOptions{
		DataDir:    dir,
		Session:    "delta-mux",
		RawPaneID:  "terminal_5",
		Panes:      ctrl1,
		SelfPID:    1001,
		IsPIDAlive: func(pid int) bool { return alive[pid] },
	})
	if err != nil || !shouldRun || guard1 == nil {
		t.Fatalf("first open failed: err=%v shouldRun=%v", err, shouldRun)
	}

	// Second shortcut press in SAME Tab 0 spawns pane 6 -> should toggle-close pane 5 + pane 6.
	ctrl2 := &fakePaneController{
		panes: []mux.PaneInfo{
			{ID: 1, IsFloating: true, Exited: true, IsHeld: true, TabID: 0, TerminalCommand: "/usr/local/bin/delta-mux tui --close-on-select"},
			{ID: 5, IsFloating: true, Exited: false, TabID: 0, TerminalCommand: "/usr/local/bin/delta-mux tui --close-on-select"},
			{ID: 6, IsFloating: true, Exited: false, TabID: 0, TerminalCommand: "/usr/local/bin/delta-mux tui --close-on-select"},
		},
	}
	guard2, shouldRun, err := AcquireFloatingGuard(context.Background(), GuardOptions{
		DataDir:    dir,
		Session:    "delta-mux",
		RawPaneID:  "6",
		Panes:      ctrl2,
		SelfPID:    1002,
		IsPIDAlive: func(pid int) bool { return alive[pid] },
		TerminatePID: func(pid int) {
			terminated = append(terminated, pid)
			alive[pid] = false
		},
	})
	if err != nil {
		t.Fatalf("second press failed: %v", err)
	}
	if shouldRun || guard2 != nil {
		t.Fatalf("expected toggle-close (shouldRun=false), got shouldRun=%v guard=%v", shouldRun, guard2)
	}
	if len(terminated) != 1 || terminated[0] != 1001 {
		t.Fatalf("expected PID 1001 terminated, got %v", terminated)
	}
	// Both live pane 5 and stale pane 1 should be closed; self pane 6 closed detached.
	closedSet := map[int]bool{}
	for _, id := range ctrl2.closed {
		closedSet[id] = true
	}
	if !closedSet[5] || !closedSet[1] || closedSet[6] {
		t.Fatalf("unexpected closed panes: %v", ctrl2.closed)
	}
	if len(ctrl2.closedDetached) != 1 || ctrl2.closedDetached[0] != 6 {
		t.Fatalf("expected self pane 6 closed detached, got %v", ctrl2.closedDetached)
	}
	if _, err := os.Stat(store.TUIStatePath(dir)); !os.IsNotExist(err) {
		t.Fatalf("expected tui.json cleared after toggle-close, err=%v", err)
	}
}

func TestAcquireFloatingGuardMoveAcrossTabsAndOwnerSafeRelease(t *testing.T) {
	dir := t.TempDir()
	alive := map[int]bool{2001: true}
	var terminated []int

	// First instance opens in Tab 0, pane 5.
	ctrl1 := &fakePaneController{
		panes: []mux.PaneInfo{
			{ID: 5, IsFloating: true, TabID: 0, TerminalCommand: "/usr/local/bin/delta-mux tui --close-on-select"},
		},
	}
	guard1, shouldRun, err := AcquireFloatingGuard(context.Background(), GuardOptions{
		DataDir:    dir,
		Session:    "delta-mux",
		RawPaneID:  "5",
		Panes:      ctrl1,
		SelfPID:    2001,
		IsPIDAlive: func(pid int) bool { return alive[pid] },
	})
	if err != nil || !shouldRun {
		t.Fatalf("first open failed: err=%v shouldRun=%v", err, shouldRun)
	}

	// Second press in Tab 1 (pane 8) -> kills Tab 0 instance and opens in Tab 1.
	ctrl2 := &fakePaneController{
		panes: []mux.PaneInfo{
			{ID: 5, IsFloating: true, TabID: 0, TerminalCommand: "/usr/local/bin/delta-mux tui --close-on-select"},
			{ID: 8, IsFloating: true, TabID: 1, TerminalCommand: "/usr/local/bin/delta-mux tui --close-on-select"},
		},
	}
	guard2, shouldRun, err := AcquireFloatingGuard(context.Background(), GuardOptions{
		DataDir:    dir,
		Session:    "delta-mux",
		RawPaneID:  "8",
		Panes:      ctrl2,
		SelfPID:    2002,
		IsPIDAlive: func(pid int) bool { return alive[pid] },
		TerminatePID: func(pid int) {
			terminated = append(terminated, pid)
			alive[pid] = false
		},
	})
	if err != nil || !shouldRun || guard2 == nil {
		t.Fatalf("cross-tab move expected shouldRun=true, got err=%v shouldRun=%v", err, shouldRun)
	}
	if len(terminated) != 1 || terminated[0] != 2001 {
		t.Fatalf("expected PID 2001 terminated, got %v", terminated)
	}
	if len(ctrl2.closed) != 1 || ctrl2.closed[0] != 5 {
		t.Fatalf("expected old pane 5 closed, got %v", ctrl2.closed)
	}
	if len(ctrl2.closedDetached) != 0 {
		t.Fatalf("expected new pane 8 NOT closed, got %v", ctrl2.closedDetached)
	}

	// Old guard's delayed Release must NOT wipe out guard2's tui.json record.
	guard1.Release(false)
	rec, ok := readInstanceRecord(store.TUIStatePath(dir))
	if !ok || rec.PID != 2002 || rec.PaneID != 8 || rec.TabID != 1 {
		t.Fatalf("old guard Release clobbered new tui.json: ok=%v rec=%+v", ok, rec)
	}

	guard2.Release(true)
	if _, err := os.Stat(store.TUIStatePath(dir)); !os.IsNotExist(err) {
		t.Fatalf("expected tui.json removed after guard2 Release, err=%v", err)
	}
}

func TestAcquireFloatingGuardNeverClosesTiledPane(t *testing.T) {
	dir := t.TempDir()
	ctrl := &fakePaneController{
		panes: []mux.PaneInfo{
			{ID: 9, IsFloating: false, TabID: 0, TerminalCommand: "/usr/local/bin/delta-mux tui --close-on-select"},
		},
	}
	guard, shouldRun, err := AcquireFloatingGuard(context.Background(), GuardOptions{
		DataDir:    dir,
		Session:    "delta-mux",
		RawPaneID:  "9",
		Panes:      ctrl,
		SelfPID:    3001,
		IsPIDAlive: func(int) bool { return false },
	})
	if err != nil || !shouldRun {
		t.Fatalf("expected tiled open to run, err=%v shouldRun=%v", err, shouldRun)
	}
	guard.Release(true)
	if len(ctrl.closedDetached) != 0 {
		t.Fatalf("tiled pane must never be closed, got closedDetached=%v", ctrl.closedDetached)
	}
}

func TestAcquireFloatingGuardConcurrentSerialization(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	alive := map[int]bool{}

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		pid := 4000 + i
		paneID := 10 + i
		wg.Add(1)
		go func(pid, paneID int) {
			defer wg.Done()
			ctrl := &fakePaneController{
				panes: []mux.PaneInfo{
					{ID: paneID, IsFloating: true, TabID: 0, TerminalCommand: "delta-mux tui --close-on-select"},
				},
			}
			mu.Lock()
			alive[pid] = true
			mu.Unlock()
			_, _, err := AcquireFloatingGuard(context.Background(), GuardOptions{
				DataDir:   dir,
				Session:   "delta-mux",
				RawPaneID: fmt.Sprintf("terminal_%d", paneID),
				Panes:     ctrl,
				SelfPID:   pid,
				IsPIDAlive: func(p int) bool {
					mu.Lock()
					defer mu.Unlock()
					return alive[p]
				},
				TerminatePID: func(p int) {
					mu.Lock()
					defer mu.Unlock()
					alive[p] = false
				},
			})
			if err != nil {
				errs <- err
			}
		}(pid, paneID)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent AcquireFloatingGuard error: %v", err)
	}
}
