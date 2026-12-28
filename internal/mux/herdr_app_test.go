package mux

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type mockHerdrAppServer struct {
	sockPath string
	ln       net.Listener

	mu           sync.Mutex
	spaces       map[string]*herdrAppSpace
	spaceOrder   []string
	nextSpace    int
	nextPane     int
	spaceNewArgv map[string][]string
	openArgv     map[string][]string
	renamedPanes map[string]string
	closedConfirmed map[string]bool
}

func startMockHerdrAppServer(t *testing.T) *mockHerdrAppServer {
	t.Helper()
	sockDir, err := os.MkdirTemp("", "a")
	if err != nil {
		t.Fatalf("create temp dir for socket: %v", err)
	}
	sockPath := filepath.Join(sockDir, "s")
	if len(sockPath) > 98 {
		_ = os.RemoveAll(sockDir)
		sockDir, err = os.MkdirTemp("/tmp", "dma")
		if err != nil {
			t.Fatalf("create short /tmp dir for socket: %v", err)
		}
		sockPath = filepath.Join(sockDir, "s")
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen mock herdr-app unix socket %s: %v", sockPath, err)
	}
	s := &mockHerdrAppServer{
		sockPath:        sockPath,
		ln:              ln,
		spaces:          make(map[string]*herdrAppSpace),
		spaceNewArgv:    make(map[string][]string),
		openArgv:        make(map[string][]string),
		renamedPanes:    make(map[string]string),
		closedConfirmed: make(map[string]bool),
	}
	t.Cleanup(func() { _ = ln.Close() })

	go s.serve()
	return s
}

func (s *mockHerdrAppServer) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handleConn(conn)
	}
}

func (s *mockHerdrAppServer) handleConn(conn net.Conn) {
	defer conn.Close()
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return
	}
	var req map[string]any
	if err := json.Unmarshal(line, &req); err != nil {
		s.writeJSON(conn, map[string]any{"error": err.Error()})
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := req["ls"]; ok {
		list := make([]herdrAppSpace, 0, len(s.spaceOrder))
		for _, id := range s.spaceOrder {
			if sp, exists := s.spaces[id]; exists {
				list = append(list, *sp)
			}
		}
		s.writeJSON(conn, map[string]any{"spaces": list})
		return
	}

	doCmd, _ := req["do"].(string)
	args, _ := req["args"].(map[string]any)

	switch doCmd {
	case "space.new":
		s.nextSpace++
		spID := fmt.Sprintf("s%d", s.nextSpace)
		tabID := fmt.Sprintf("tab%d", s.nextSpace)
		termAddr := fmt.Sprintf("t%d", s.nextSpace)
		paneID := fmt.Sprintf("p%d", s.nextSpace)
		name, _ := args["name"].(string)
		folder, _ := args["folder"].(string)
		tabName, _ := args["tab"].(string)
		if rawArgv, ok := args["argv"].([]any); ok {
			argv := make([]string, 0, len(rawArgv))
			for _, a := range rawArgv {
				if str, ok := a.(string); ok {
					argv = append(argv, str)
				}
			}
			s.spaceNewArgv[spID] = argv
		}
		for _, existing := range s.spaces {
			existing.Active = false
		}
		sp := &herdrAppSpace{
			ID:     spID,
			Name:   name,
			Folder: folder,
			Active: true,
			Tabs: []herdrAppTab{
				{
					ID:     tabID,
					Name:   tabName,
					Active: true,
					Terminals: []herdrAppTerminal{
						{Terminal: termAddr, Pane: paneID, Status: "idle"},
					},
				},
			},
		}
		s.spaces[spID] = sp
		s.spaceOrder = append(s.spaceOrder, spID)
		s.writeJSON(conn, map[string]any{
			"space":    spID,
			"tab":      tabID,
			"terminal": termAddr,
		})

	case "space.select":
		id, _ := args["id"].(string)
		sp, ok := s.spaces[id]
		if !ok {
			s.writeJSON(conn, map[string]any{"error": "space not found"})
			return
		}
		for _, existing := range s.spaces {
			existing.Active = false
		}
		sp.Active = true
		s.writeJSON(conn, map[string]any{"ok": true})

	case "space.rename":
		id, _ := args["id"].(string)
		name, _ := args["name"].(string)
		sp, ok := s.spaces[id]
		if !ok {
			s.writeJSON(conn, map[string]any{"error": "space not found"})
			return
		}
		sp.Name = name
		s.writeJSON(conn, map[string]any{"ok": true})

	case "space.close":
		id, _ := args["id"].(string)
		if _, ok := s.spaces[id]; !ok {
			s.writeJSON(conn, map[string]any{"error": "space not found"})
			return
		}
		confirmed, _ := args["confirmed"].(bool)
		s.closedConfirmed[id] = confirmed
		delete(s.spaces, id)
		s.writeJSON(conn, map[string]any{"ok": true})

	case "terminal.open":
		s.nextPane++
		paneID := fmt.Sprintf("p_open_%d", s.nextPane)
		termAddr := fmt.Sprintf("t_open_%d", s.nextPane)
		if rawArgv, ok := args["argv"].([]any); ok {
			argv := make([]string, 0, len(rawArgv))
			for _, a := range rawArgv {
				if str, ok := a.(string); ok {
					argv = append(argv, str)
				}
			}
			s.openArgv[paneID] = argv
		}
		s.writeJSON(conn, map[string]any{
			"pane":     paneID,
			"terminal": termAddr,
		})

	case "pane.rename":
		paneID, _ := args["pane"].(string)
		name, _ := args["name"].(string)
		s.renamedPanes[paneID] = name
		s.writeJSON(conn, map[string]any{"ok": true})

	default:
		s.writeJSON(conn, map[string]any{"error": "unknown command: " + doCmd})
	}
}

func (s *mockHerdrAppServer) writeJSON(conn net.Conn, payload any) {
	b, _ := json.Marshal(payload)
	b = append(b, '\n')
	_, _ = conn.Write(b)
}

func TestHerdrAppDriverSpaceLifecycle(t *testing.T) {
	srv := startMockHerdrAppServer(t)
	dir := t.TempDir()
	drv := NewHerdrAppDriver("/bin/true", "", filepath.Join(dir, "launchers"))
	drv.SocketPath = srv.sockPath

	ctx := context.Background()

	// 1. EnsureTab creates a new Herdr.app space directly passing launcher script in argv.
	handle, err := drv.EnsureTab(ctx, TabSpec{
		NodeID:         "wt_app1",
		TabName:        "FastGPT/AppSpace",
		WorkDir:        dir,
		Command:        "agy",
		CurrentProject: "FastGPT",
		Env: map[string]string{
			"WT_DIR":       dir,
			"WT_THREAD_ID": "th_app1",
		},
	})
	if err != nil {
		t.Fatalf("EnsureTab failed: %v", err)
	}
	if handle.ID != "s1" || handle.Name != "FastGPT/AppSpace" {
		t.Fatalf("unexpected handle: %+v", handle)
	}
	launcher := filepath.Join(dir, "launchers", "wt_app1.sh")
	srv.mu.Lock()
	gotArgv := srv.spaceNewArgv["s1"]
	srv.mu.Unlock()
	if len(gotArgv) != 1 || gotArgv[0] != launcher {
		t.Fatalf("expected space.new argv [%s], got %v", launcher, gotArgv)
	}

	// 2. ListTabs & SpaceForTerminal resolve the open space.
	tabs, err := drv.ListTabs(ctx)
	if err != nil || len(tabs) != 1 || tabs[0] != "FastGPT/AppSpace" {
		t.Fatalf("ListTabs = (%v, %v)", tabs, err)
	}
	spID, spName, ok := drv.SpaceForTerminal(ctx, "t1")
	if !ok || spID != "s1" || spName != "FastGPT/AppSpace" {
		t.Fatalf("SpaceForTerminal(t1) = (%q, %q, %v)", spID, spName, ok)
	}

	// 3. Second EnsureTab focuses existing space without creating a duplicate.
	handle2, err := drv.EnsureTab(ctx, TabSpec{
		NodeID:  "wt_app1",
		TabName: "FastGPT/AppSpace",
		TabID:   "s1",
		WorkDir: dir,
	})
	if err != nil || handle2.ID != "s1" {
		t.Fatalf("second EnsureTab = (%+v, %v)", handle2, err)
	}
	if tabs, _ := drv.ListTabs(ctx); len(tabs) != 1 {
		t.Fatalf("expected still 1 space, got %v", tabs)
	}

	// 4. OpenPane selects space and calls terminal.open with right split + launcher argv + pane rename.
	if err := drv.OpenPane(ctx, PaneSpec{
		NodeID:         "wt_app1",
		TabName:        "FastGPT/AppSpace",
		TabID:          "s1",
		PaneName:       "sdk",
		WorkDir:        dir,
		CurrentProject: "sdk",
	}); err != nil {
		t.Fatalf("OpenPane failed: %v", err)
	}
	paneLauncher := filepath.Join(dir, "launchers", "wt_app1-pane-sdk.sh")
	srv.mu.Lock()
	openArgv := srv.openArgv["p_open_1"]
	paneName := srv.renamedPanes["p_open_1"]
	srv.mu.Unlock()
	if len(openArgv) != 1 || openArgv[0] != paneLauncher {
		t.Fatalf("expected terminal.open argv [%s], got %v", paneLauncher, openArgv)
	}
	if paneName != "sdk" {
		t.Fatalf("expected pane rename to sdk, got %q", paneName)
	}

	// 5. RenameTab updates space name (with stale ID fallback).
	renamed, err := drv.RenameTab(ctx, TabHandle{Name: "FastGPT/AppSpace", ID: "stale"}, "FastGPT/Renamed")
	if err != nil || renamed.ID != "s1" || renamed.Name != "FastGPT/Renamed" {
		t.Fatalf("RenameTab = (%+v, %v)", renamed, err)
	}

	// 6. CloseTab sends confirmed=true and is idempotent.
	if err := drv.CloseTab(ctx, renamed); err != nil {
		t.Fatalf("CloseTab failed: %v", err)
	}
	srv.mu.Lock()
	confirmed := srv.closedConfirmed["s1"]
	srv.mu.Unlock()
	if !confirmed {
		t.Fatal("expected space.close to pass confirmed=true")
	}
	if err := drv.CloseTab(ctx, renamed); err != nil {
		t.Fatalf("second CloseTab should be idempotent, got %v", err)
	}
}

func TestHerdrAppDriverNoWindowAndHelpers(t *testing.T) {
	drv := NewHerdrAppDriver("/bin/true", "", t.TempDir())
	drv.SocketPath = filepath.Join(t.TempDir(), "missing.sock")
	if _, err := drv.ListTabs(context.Background()); !errors.Is(err, ErrNoActiveSession) {
		t.Fatalf("expected ErrNoActiveSession, got %v", err)
	}

	ak, err := NormalizeHerdrAppKey(`Ctrl \`)
	if err != nil || ak != `ctrl-\` {
		t.Fatalf("NormalizeHerdrAppKey = (%q, %v), want ctrl-\\", ak, err)
	}
	snip := RecommendedHerdrAppKeybindSnippet(`Ctrl \`, "/usr/local/bin/delta-mux")
	if !strings.Contains(snip, `"ctrl-\\"`) || !strings.Contains(snip, `"terminal.open"`) || !strings.Contains(snip, `/usr/local/bin/delta-mux`) {
		t.Fatalf("unexpected keys.json snippet: %s", snip)
	}

	// NewDriver("herdr-app") + ActiveBackendFromEnv(HC_TERMINAL_ID).
	d, err := NewDriver(BackendHerdrApp, "/custom/home", t.TempDir())
	if err != nil || d.Name() != BackendHerdrApp || d.Session() != "/custom/home" {
		t.Fatalf("NewDriver herdr-app = (%v, %v)", d, err)
	}
	t.Setenv("HERDR_ENV", "")
	t.Setenv("HERDR_WORKSPACE_ID", "")
	t.Setenv("HERDR_ACTIVE_WORKSPACE_ID", "")
	t.Setenv("ZELLIJ", "")
	t.Setenv("HC_TERMINAL_ID", "t7")
	if got := ActiveBackendFromEnv(); got != BackendHerdrApp {
		t.Fatalf("expected herdr-app backend for HC_TERMINAL_ID, got %q", got)
	}
}
