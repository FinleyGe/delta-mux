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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
)

type mockHerdrCall struct {
	Method string
	Params map[string]any
}

type mockHerdrServer struct {
	sockPath string
	ln       net.Listener

	mu                 sync.Mutex
	calls              []mockHerdrCall
	workspaces         map[string]*herdrWorkspaceInfo
	wsOrder            []string
	nextWS             int
	nextPane           int
	failLayoutApply    bool
	requireGroupClose  map[string]bool
	reportedMetadata   map[string]map[string]string
	renamedPanes       map[string]string
	sentInputs         map[string]string
	layoutApplyCmds    map[string][]string
}

func startMockHerdrServer(t *testing.T) *mockHerdrServer {
	t.Helper()
	// Keep Unix socket path short to stay well under macOS's 104-byte sun_path limit.
	sockDir, err := os.MkdirTemp("", "h")
	if err != nil {
		t.Fatalf("create temp dir for socket: %v", err)
	}
	sockPath := filepath.Join(sockDir, "s")
	if len(sockPath) > 98 {
		_ = os.RemoveAll(sockDir)
		sockDir, err = os.MkdirTemp("/tmp", "dmh")
		if err != nil {
			t.Fatalf("create short /tmp dir for socket: %v", err)
		}
		sockPath = filepath.Join(sockDir, "s")
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen mock herdr unix socket %s: %v", sockPath, err)
	}
	s := &mockHerdrServer{
		sockPath:          sockPath,
		ln:                ln,
		workspaces:        make(map[string]*herdrWorkspaceInfo),
		requireGroupClose: make(map[string]bool),
		reportedMetadata:  make(map[string]map[string]string),
		renamedPanes:      make(map[string]string),
		sentInputs:        make(map[string]string),
		layoutApplyCmds:   make(map[string][]string),
	}
	t.Cleanup(func() { _ = ln.Close() })

	go s.serve()
	return s
}

func (s *mockHerdrServer) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handleConn(conn)
	}
}

func (s *mockHerdrServer) handleConn(conn net.Conn) {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	line, err := reader.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return
	}
	var req struct {
		ID     string         `json:"id"`
		Method string         `json:"method"`
		Params map[string]any `json:"params"`
	}
	if err := json.Unmarshal(line, &req); err != nil {
		s.writeResp(conn, "", nil, &herdrAPIError{Code: "invalid_json", Message: err.Error()})
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, mockHerdrCall{Method: req.Method, Params: req.Params})

	switch req.Method {
	case "workspace.list":
		list := make([]herdrWorkspaceInfo, 0, len(s.wsOrder))
		for _, id := range s.wsOrder {
			if ws, ok := s.workspaces[id]; ok {
				list = append(list, *ws)
			}
		}
		s.writeResp(conn, req.ID, map[string]any{
			"type":       "workspace_list",
			"workspaces": list,
		}, nil)

	case "workspace.get":
		id, _ := req.Params["workspace_id"].(string)
		ws, ok := s.workspaces[id]
		if !ok {
			s.writeResp(conn, req.ID, nil, &herdrAPIError{Code: "workspace_not_found", Message: "not found"})
			return
		}
		s.writeResp(conn, req.ID, map[string]any{
			"type":      "workspace_info",
			"workspace": *ws,
		}, nil)

	case "workspace.create":
		s.nextWS++
		wsID := fmt.Sprintf("w%d", s.nextWS)
		tabID := wsID + ":t1"
		paneID := wsID + ":p1"
		label, _ := req.Params["label"].(string)
		for _, existing := range s.workspaces {
			existing.Focused = false
		}
		ws := &herdrWorkspaceInfo{
			WorkspaceID: wsID,
			Label:       label,
			Focused:     true,
			ActiveTabID: tabID,
		}
		s.workspaces[wsID] = ws
		s.wsOrder = append(s.wsOrder, wsID)
		s.writeResp(conn, req.ID, map[string]any{
			"type":      "workspace_created",
			"workspace": *ws,
			"tab": map[string]any{
				"tab_id":       tabID,
				"workspace_id": wsID,
				"label":        "main",
			},
			"root_pane": map[string]any{
				"pane_id":      paneID,
				"workspace_id": wsID,
				"tab_id":       tabID,
			},
		}, nil)

	case "workspace.focus":
		id, _ := req.Params["workspace_id"].(string)
		ws, ok := s.workspaces[id]
		if !ok {
			s.writeResp(conn, req.ID, nil, &herdrAPIError{Code: "workspace_not_found", Message: "not found"})
			return
		}
		for _, existing := range s.workspaces {
			existing.Focused = false
		}
		ws.Focused = true
		s.writeResp(conn, req.ID, map[string]any{
			"type":      "workspace_info",
			"workspace": *ws,
		}, nil)

	case "workspace.rename":
		id, _ := req.Params["workspace_id"].(string)
		label, _ := req.Params["label"].(string)
		ws, ok := s.workspaces[id]
		if !ok {
			s.writeResp(conn, req.ID, nil, &herdrAPIError{Code: "workspace_not_found", Message: "not found"})
			return
		}
		ws.Label = label
		s.writeResp(conn, req.ID, map[string]any{
			"type":      "workspace_info",
			"workspace": *ws,
		}, nil)

	case "workspace.report_metadata":
		id, _ := req.Params["workspace_id"].(string)
		if tokens, ok := req.Params["tokens"].(map[string]any); ok {
			m := make(map[string]string, len(tokens))
			for k, v := range tokens {
				if str, ok := v.(string); ok {
					m[k] = str
				}
			}
			s.reportedMetadata[id] = m
		}
		s.writeResp(conn, req.ID, map[string]any{"type": "ok"}, nil)

	case "workspace.close":
		id, _ := req.Params["workspace_id"].(string)
		if _, ok := s.workspaces[id]; !ok {
			s.writeResp(conn, req.ID, nil, &herdrAPIError{Code: "workspace_not_found", Message: "not found"})
			return
		}
		closeGroup, _ := req.Params["close_group"].(bool)
		if s.requireGroupClose[id] && !closeGroup {
			s.writeResp(conn, req.ID, nil, &herdrAPIError{Code: "workspace_group_close_required", Message: "group close required"})
			return
		}
		delete(s.workspaces, id)
		s.writeResp(conn, req.ID, map[string]any{"type": "ok"}, nil)

	case "layout.apply":
		if s.failLayoutApply {
			s.writeResp(conn, req.ID, nil, &herdrAPIError{Code: "unsupported", Message: "layout.apply disabled"})
			return
		}
		tabID, _ := req.Params["tab_id"].(string)
		if root, ok := req.Params["root"].(map[string]any); ok {
			if rawCmd, ok := root["command"].([]any); ok {
				cmd := make([]string, 0, len(rawCmd))
				for _, c := range rawCmd {
					if str, ok := c.(string); ok {
						cmd = append(cmd, str)
					}
				}
				s.layoutApplyCmds[tabID] = cmd
			}
		}
		s.writeResp(conn, req.ID, map[string]any{"type": "ok"}, nil)

	case "pane.split":
		wsID, _ := req.Params["workspace_id"].(string)
		ws, ok := s.workspaces[wsID]
		if !ok {
			s.writeResp(conn, req.ID, nil, &herdrAPIError{Code: "pane_not_found", Message: "workspace not found"})
			return
		}
		s.nextPane++
		paneID := fmt.Sprintf("%s:p%d", wsID, s.nextPane+1)
		s.writeResp(conn, req.ID, map[string]any{
			"type": "pane_info",
			"pane": map[string]any{
				"pane_id":      paneID,
				"workspace_id": wsID,
				"tab_id":       ws.ActiveTabID,
			},
		}, nil)

	case "pane.rename":
		paneID, _ := req.Params["pane_id"].(string)
		label, _ := req.Params["label"].(string)
		s.renamedPanes[paneID] = label
		s.writeResp(conn, req.ID, map[string]any{"type": "ok"}, nil)

	case "pane.send_input":
		paneID, _ := req.Params["pane_id"].(string)
		text, _ := req.Params["text"].(string)
		s.sentInputs[paneID] = text
		s.writeResp(conn, req.ID, map[string]any{"type": "ok"}, nil)

	default:
		s.writeResp(conn, req.ID, nil, &herdrAPIError{Code: "unknown_method", Message: req.Method})
	}
}

func (s *mockHerdrServer) writeResp(conn net.Conn, id string, result any, apiErr *herdrAPIError) {
	payload := map[string]any{"id": id}
	if apiErr != nil {
		payload["error"] = apiErr
	} else {
		payload["result"] = result
	}
	b, _ := json.Marshal(payload)
	b = append(b, '\n')
	_, _ = conn.Write(b)
}

func TestHerdrDriverWorkspaceLifecycle(t *testing.T) {
	srv := startMockHerdrServer(t)
	dir := t.TempDir()
	drv := NewHerdrDriver("/bin/true", "delta-mux", filepath.Join(dir, "launchers"))
	drv.SocketPath = srv.sockPath

	ctx := context.Background()

	// 1. EnsureTab creates a new Herdr workspace, replaces its initial tab via layout.apply,
	//    and reports Delta metadata tokens.
	handle, err := drv.EnsureTab(ctx, TabSpec{
		NodeID:         "wt_1",
		TabName:        "FastGPT/OAuth",
		WorkDir:        dir,
		Command:        "agy",
		CurrentProject: "FastGPT",
		Env: map[string]string{
			"WT_DIR":       dir,
			"WT_TAG":       "Feat",
			"WT_REPOS":     "FastGPT,sdk",
			"WT_THREAD_ID": "th_1",
		},
	})
	if err != nil {
		t.Fatalf("EnsureTab failed: %v", err)
	}
	if handle.ID != "w1" || handle.Name != "FastGPT/OAuth" {
		t.Fatalf("unexpected handle: %+v", handle)
	}

	launcherPath := filepath.Join(dir, "launchers", "wt_1.sh")
	rawLauncher, err := os.ReadFile(launcherPath)
	if err != nil {
		t.Fatalf("expected launcher script at %s: %v", launcherPath, err)
	}
	if !strings.Contains(string(rawLauncher), "export WT_THREAD_ID='th_1'") {
		t.Fatalf("unexpected launcher contents:\n%s", string(rawLauncher))
	}

	srv.mu.Lock()
	applyCmd := srv.layoutApplyCmds["w1:t1"]
	meta := srv.reportedMetadata["w1"]
	srv.mu.Unlock()
	if len(applyCmd) != 1 || applyCmd[0] != launcherPath {
		t.Fatalf("expected layout.apply command [%s], got %v", launcherPath, applyCmd)
	}
	if meta["delta_tag"] != "Feat" || meta["delta_repos"] != "FastGPT,sdk" || meta["delta_thread"] != "th_1" {
		t.Fatalf("unexpected reported metadata: %+v", meta)
	}

	// 2. ListTabs & WorkspaceLabelByID reflect the open workspace.
	tabs, err := drv.ListTabs(ctx)
	if err != nil || len(tabs) != 1 || tabs[0] != "FastGPT/OAuth" {
		t.Fatalf("ListTabs = (%v, %v), want [FastGPT/OAuth]", tabs, err)
	}
	lbl, err := drv.WorkspaceLabelByID(ctx, "w1")
	if err != nil || lbl != "FastGPT/OAuth" {
		t.Fatalf("WorkspaceLabelByID = (%q, %v), want FastGPT/OAuth", lbl, err)
	}

	// 3. Second EnsureTab on the same worktree focuses existing workspace instead of creating a duplicate.
	handle2, err := drv.EnsureTab(ctx, TabSpec{
		NodeID:  "wt_1",
		TabName: "FastGPT/OAuth",
		TabID:   "w1",
		WorkDir: dir,
	})
	if err != nil {
		t.Fatalf("second EnsureTab failed: %v", err)
	}
	if handle2.ID != "w1" {
		t.Fatalf("expected reused workspace w1, got %+v", handle2)
	}
	if tabs, _ := drv.ListTabs(ctx); len(tabs) != 1 {
		t.Fatalf("expected still 1 workspace, got %v", tabs)
	}

	// 4. OpenPane splits right inside w1, renames the new pane, and execs the pane launcher.
	if err := drv.OpenPane(ctx, PaneSpec{
		NodeID:         "wt_1",
		TabName:        "FastGPT/OAuth",
		TabID:          "w1",
		PaneName:       "sdk",
		WorkDir:        dir,
		CurrentProject: "sdk",
		ProjectNames:   []string{"FastGPT", "sdk"},
	}); err != nil {
		t.Fatalf("OpenPane failed: %v", err)
	}
	paneLauncher := filepath.Join(dir, "launchers", "wt_1-pane-sdk.sh")
	srv.mu.Lock()
	gotPaneName := srv.renamedPanes["w1:p2"]
	gotInput := srv.sentInputs["w1:p2"]
	srv.mu.Unlock()
	if gotPaneName != "sdk" {
		t.Fatalf("expected pane rename to sdk, got %q", gotPaneName)
	}
	if gotInput != "exec "+shellQuote(paneLauncher) {
		t.Fatalf("expected pane.send_input exec launcher, got %q", gotInput)
	}

	// 5. RenameTab updates workspace label in-place (including stale ID fallback).
	renamed, err := drv.RenameTab(ctx, TabHandle{Name: "FastGPT/OAuth", ID: "stale-id"}, "FastGPT/OAuth-PKCE")
	if err != nil {
		t.Fatalf("RenameTab failed: %v", err)
	}
	if renamed.ID != "w1" || renamed.Name != "FastGPT/OAuth-PKCE" {
		t.Fatalf("unexpected RenameTab handle: %+v", renamed)
	}
	if tabs, _ := drv.ListTabs(ctx); len(tabs) != 1 || tabs[0] != "FastGPT/OAuth-PKCE" {
		t.Fatalf("expected renamed workspace label, got %v", tabs)
	}

	// 6. CloseTab handles workspace_group_close_required by retrying with close_group=true.
	srv.mu.Lock()
	srv.requireGroupClose["w1"] = true
	srv.mu.Unlock()
	if err := drv.CloseTab(ctx, renamed); err != nil {
		t.Fatalf("CloseTab failed: %v", err)
	}
	if tabs, _ := drv.ListTabs(ctx); len(tabs) != 0 {
		t.Fatalf("expected 0 workspaces after close, got %v", tabs)
	}
	// Closing an already closed workspace is a no-op.
	if err := drv.CloseTab(ctx, renamed); err != nil {
		t.Fatalf("second CloseTab should be idempotent, got %v", err)
	}
}

func TestHerdrDriverLayoutApplyFallbackAndNoSession(t *testing.T) {
	// Missing socket returns ErrNoActiveSession.
	noSessDrv := NewHerdrDriver("/bin/true", "delta-mux", t.TempDir())
	noSessDrv.SocketPath = filepath.Join(t.TempDir(), "missing.sock")
	if _, err := noSessDrv.ListTabs(context.Background()); !errors.Is(err, ErrNoActiveSession) {
		t.Fatalf("expected ErrNoActiveSession for missing socket, got %v", err)
	}

	// When layout.apply fails, EnsureTab falls back to pane.send_input on root_pane.
	srv := startMockHerdrServer(t)
	srv.mu.Lock()
	srv.failLayoutApply = true
	srv.mu.Unlock()

	dir := t.TempDir()
	drv := NewHerdrDriver("/bin/true", "delta-mux", filepath.Join(dir, "launchers"))
	drv.SocketPath = srv.sockPath

	handle, err := drv.EnsureTab(context.Background(), TabSpec{
		NodeID:  "wt_fb",
		TabName: "Repo/Fallback",
		WorkDir: dir,
	})
	if err != nil {
		t.Fatalf("EnsureTab fallback failed: %v", err)
	}
	if handle.ID != "w1" {
		t.Fatalf("unexpected handle: %+v", handle)
	}
	launcher := filepath.Join(dir, "launchers", "wt_fb.sh")
	srv.mu.Lock()
	got := srv.sentInputs["w1:p1"]
	srv.mu.Unlock()
	if got != "exec "+shellQuote(launcher) {
		t.Fatalf("expected fallback pane.send_input exec launcher, got %q", got)
	}
}

func TestNormalizeHerdrKeyAndMatchToggleKey(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		btMatch string
	}{
		{`Ctrl \`, "ctrl+backslash", `ctrl+\`},
		{`ctrl+backslash`, "ctrl+backslash", `ctrl+\`},
		{`Ctrl Space`, "ctrl+space", "ctrl+@"},
		{`Alt t`, "alt+t", "alt+t"},
		{`Ctrl Shift P`, "ctrl+shift+p", "ctrl+shift+p"},
		{`prefix+d`, "prefix+d", ""},
		{`Ctrl -`, "ctrl+minus", "ctrl+-"},
	}
	for _, tc := range cases {
		got, err := NormalizeHerdrKey(tc.in)
		if err != nil {
			t.Fatalf("NormalizeHerdrKey(%q) error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("NormalizeHerdrKey(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if tc.btMatch != "" {
			if !MatchToggleKey(tc.btMatch, tc.in) {
				t.Fatalf("expected MatchToggleKey(%q, %q) == true", tc.btMatch, tc.in)
			}
		} else if MatchToggleKey("d", tc.in) {
			t.Fatalf("prefix binding %q should not match single key", tc.in)
		}
	}
	if _, err := NormalizeHerdrKey("Ctrl a\nbad"); err == nil {
		t.Fatal("expected error for newline in toggle key")
	}
}

func TestMergeHerdrToggleTUIKeybindAndAttachCommand(t *testing.T) {
	// 1. Empty native config gets onboarding=false and valid TOML [[keys.command]] popup block.
	merged, injected, err := MergeHerdrToggleTUIKeybind("", `Ctrl \`, "/usr/local/bin/delta-mux")
	if err != nil || !injected {
		t.Fatalf("MergeHerdrToggleTUIKeybind empty = (injected=%v, err=%v)", injected, err)
	}
	var parsed map[string]any
	if _, err := toml.Decode(merged, &parsed); err != nil {
		t.Fatalf("merged TOML invalid: %v\n%s", err, merged)
	}
	if parsed["onboarding"] != false {
		t.Fatalf("expected onboarding=false, got %v", parsed["onboarding"])
	}
	if !strings.Contains(merged, `key = "ctrl+backslash"`) || !strings.Contains(merged, `type = "popup"`) {
		t.Fatalf("unexpected merged herdr config:\n%s", merged)
	}

	// 2. Preserves existing user [keys] table and respects existing onboarding setting.
	native := "onboarding = true\n\n[keys]\nprefix = \"ctrl+a\"\n"
	merged2, injected2, err := MergeHerdrToggleTUIKeybind(native, "Alt g", "/opt/bin/delta-mux")
	if err != nil || !injected2 {
		t.Fatalf("MergeHerdrToggleTUIKeybind native = (injected=%v, err=%v)", injected2, err)
	}
	var parsed2 map[string]any
	if _, err := toml.Decode(merged2, &parsed2); err != nil {
		t.Fatalf("merged2 TOML invalid: %v\n%s", err, merged2)
	}
	if parsed2["onboarding"] != true {
		t.Fatalf("expected existing onboarding=true preserved, got %v", parsed2["onboarding"])
	}

	// 3. Skips injection when user already configured a delta-mux binding.
	alreadyBound := "[[keys.command]]\nkey = \"prefix+w\"\ntype = \"popup\"\ncommand = \"delta-mux tui --close-on-select\"\n"
	_, injected3, err := MergeHerdrToggleTUIKeybind(alreadyBound, `Ctrl \`, "/opt/bin/delta-mux")
	if err != nil || injected3 {
		t.Fatalf("expected skip when delta-mux already bound, got injected=%v err=%v", injected3, err)
	}

	// 4. AttachCommandWithOptions sets --session and HERDR_CONFIG_PATH cleanly.
	tmp := t.TempDir()
	fakeBin := filepath.Join(tmp, "herdr")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "xdg"))
	t.Setenv("HERDR_CONFIG_PATH", "")

	runtimePath := filepath.Join(tmp, "herdr.runtime.toml")
	drv := NewHerdrDriver(fakeBin, "work", filepath.Join(tmp, "launchers"))
	cmd, err := drv.AttachCommandWithOptions(AttachOptions{
		ToggleTUIKey:      `Ctrl \`,
		DeltaMuxBin:       "/opt/bin/delta-mux",
		RuntimeConfigPath: runtimePath,
	})
	if err != nil {
		t.Fatalf("AttachCommandWithOptions failed: %v", err)
	}
	if len(cmd.Args) != 3 || cmd.Args[1] != "--session" || cmd.Args[2] != "work" {
		t.Fatalf("unexpected herdr attach args: %v", cmd.Args)
	}
	foundCfgEnv := false
	for _, kv := range cmd.Env {
		if kv == "HERDR_CONFIG_PATH="+runtimePath {
			foundCfgEnv = true
			break
		}
	}
	if !foundCfgEnv {
		t.Fatalf("expected HERDR_CONFIG_PATH=%s in cmd.Env", runtimePath)
	}

	// Default session omits --session flag.
	defDrv := NewHerdrDriver(fakeBin, "default", filepath.Join(tmp, "launchers"))
	defCmd, err := defDrv.AttachCommandWithOptions(AttachOptions{})
	if err != nil {
		t.Fatalf("default AttachCommandWithOptions failed: %v", err)
	}
	if len(defCmd.Args) != 1 {
		t.Fatalf("expected bare herdr for default session, got args: %v", defCmd.Args)
	}
}

func TestNewDriverAndActiveBackendFromEnv(t *testing.T) {
	d1, err := NewDriver("", "s1", t.TempDir())
	if err != nil || d1.Name() != BackendZellij {
		t.Fatalf("NewDriver empty = (%v, %v), want zellij", d1, err)
	}
	d2, err := NewDriver("herdr", "s2", t.TempDir())
	if err != nil || d2.Name() != BackendHerdr || d2.Session() != "s2" {
		t.Fatalf("NewDriver herdr = (%v, %v)", d2, err)
	}
	if _, err := NewDriver("tmux", "s3", t.TempDir()); err == nil {
		t.Fatal("expected error for unsupported mux backend")
	}

	t.Setenv("HERDR_ENV", "")
	t.Setenv("HERDR_WORKSPACE_ID", "")
	t.Setenv("HERDR_ACTIVE_WORKSPACE_ID", "")
	t.Setenv("ZELLIJ", "")
	if got := ActiveBackendFromEnv(); got != "" {
		t.Fatalf("expected empty backend outside mux, got %q", got)
	}
	t.Setenv("ZELLIJ", "0")
	if got := ActiveBackendFromEnv(); got != BackendZellij {
		t.Fatalf("expected zellij backend, got %q", got)
	}
	t.Setenv("HERDR_ENV", "1")
	if got := ActiveBackendFromEnv(); got != BackendHerdr {
		t.Fatalf("expected herdr backend when HERDR_ENV=1, got %q", got)
	}
}

func TestHerdrDriverLiveServer(t *testing.T) {
	if os.Getenv("DELTA_MUX_LIVE_HERDR_TEST") != "1" {
		t.Skip("set DELTA_MUX_LIVE_HERDR_TEST=1 to run against a real local herdr server")
	}
	bin, err := FindHerdr()
	if err != nil {
		t.Skipf("herdr not installed: %v", err)
	}

	base, err := os.MkdirTemp("/tmp", "dm-he2e-")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })

	xdgDir := filepath.Join(base, "xdg")
	workDir := filepath.Join(base, "work")
	launcherDir := filepath.Join(base, "launchers")
	for _, d := range []string{xdgDir, workDir, launcherDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Verify WriteRuntimeHerdrConfig output passes real `herdr config check`.
	runtimeCfg := filepath.Join(base, "herdr.runtime.toml")
	t.Setenv("XDG_CONFIG_HOME", xdgDir)
	t.Setenv("HERDR_CONFIG_PATH", "")
	written, injected, err := WriteRuntimeHerdrConfig(runtimeCfg, `Ctrl \`, "/usr/local/bin/delta-mux")
	if err != nil || !injected || written != runtimeCfg {
		t.Fatalf("WriteRuntimeHerdrConfig = (%q, %v, %v)", written, injected, err)
	}
	checkCmd := exec.Command(bin, "config", "check")
	checkCmd.Env = setEnvVar(os.Environ(), "HERDR_CONFIG_PATH", runtimeCfg)
	if out, err := checkCmd.CombinedOutput(); err != nil {
		t.Fatalf("herdr config check failed: %v\n%s", err, string(out))
	}

	// 2. Start isolated headless herdr server.
	srvCmd := exec.Command(bin, "--session", "e2e", "server")
	srvCmd.Env = setEnvVar(setEnvVar(os.Environ(), "XDG_CONFIG_HOME", xdgDir), "HERDR_CONFIG_PATH", runtimeCfg)
	if err := srvCmd.Start(); err != nil {
		t.Fatalf("start herdr server: %v", err)
	}
	t.Cleanup(func() {
		stop := exec.Command(bin, "--session", "e2e", "server", "stop")
		stop.Env = setEnvVar(os.Environ(), "XDG_CONFIG_HOME", xdgDir)
		_ = stop.Run()
		_ = srvCmd.Process.Kill()
		_ = srvCmd.Wait()
	})

	sock := filepath.Join(xdgDir, "herdr", "sessions", "e2e", "herdr.sock")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(sock); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := os.Stat(sock); err != nil {
		t.Fatalf("herdr socket did not appear at %s", sock)
	}

	drv := NewHerdrDriver(bin, "e2e", launcherDir)
	drv.SocketPath = sock
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// 3. EnsureTab -> creates workspace, applies launcher layout, reports metadata.
	h, err := drv.EnsureTab(ctx, TabSpec{
		NodeID:         "wt_live1",
		TabName:        "delta-mux/live-e2e",
		WorkDir:        workDir,
		CurrentProject: "delta-mux",
		Env: map[string]string{
			"WT_DIR":       workDir,
			"WT_TAG":       "Feat",
			"WT_REPOS":     "delta-mux",
			"WT_THREAD_ID": "th_live1",
		},
	})
	if err != nil {
		t.Fatalf("EnsureTab live failed: %v", err)
	}
	if h.ID == "" {
		t.Fatalf("expected non-empty workspace ID, got %+v", h)
	}

	// 4. ListTabs & WorkspaceLabelByID.
	tabs, err := drv.ListTabs(ctx)
	if err != nil {
		t.Fatalf("ListTabs live failed: %v", err)
	}
	found := false
	for _, tab := range tabs {
		if tab == "delta-mux/live-e2e" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected delta-mux/live-e2e in live ListTabs, got %v", tabs)
	}
	if lbl, err := drv.WorkspaceLabelByID(ctx, h.ID); err != nil || lbl != "delta-mux/live-e2e" {
		t.Fatalf("WorkspaceLabelByID live = (%q, %v)", lbl, err)
	}

	// 5. OpenPane -> split right + rename + exec pane launcher.
	if err := drv.OpenPane(ctx, PaneSpec{
		NodeID:         "wt_live1",
		TabName:        h.Name,
		TabID:          h.ID,
		PaneName:       "extra-repo",
		WorkDir:        workDir,
		CurrentProject: "extra-repo",
	}); err != nil {
		t.Fatalf("OpenPane live failed: %v", err)
	}

	// 6. RenameTab & CloseTab.
	h2, err := drv.RenameTab(ctx, h, "delta-mux/live-renamed")
	if err != nil || h2.Name != "delta-mux/live-renamed" {
		t.Fatalf("RenameTab live = (%+v, %v)", h2, err)
	}
	if err := drv.CloseTab(ctx, h2); err != nil {
		t.Fatalf("CloseTab live failed: %v", err)
	}
}
