package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/FinleyGe/delta-mux/internal/config"
	"github.com/FinleyGe/delta-mux/internal/delta"
	"github.com/FinleyGe/delta-mux/internal/handoff"
	"github.com/FinleyGe/delta-mux/internal/mux"
	"github.com/FinleyGe/delta-mux/internal/sessions"
	"github.com/FinleyGe/delta-mux/internal/store"
)

const mountReadyTimeout = 3 * time.Minute

type inflightMount struct {
	done   chan struct{}
	cancel context.CancelFunc
	info   delta.MountedThread
	err    error
}

// Server supervises Delta worktree mounts and serves the local Unix socket IPC API.
type Server struct {
	Version      string
	Store        *store.Store
	Config       config.Config
	Delta        *delta.Client
	Mux          mux.MuxDriver
	SessionPaths sessions.Paths

	mu                  sync.RWMutex
	muxLauncherDir      string
	configModTime       time.Time
	mounts              map[string]*delta.MountProcess
	mounting            map[string]*inflightMount
	mountErrs           map[string]string
	discoveredRepos     []RepoSuggestion
	discoveredReposTime time.Time

	syncMu              sync.Mutex
	treeChecked         map[string]bool
	parentThreadByChild map[string]string

	syncStateMu     sync.Mutex
	baseCtx         context.Context
	syncRunning     bool
	bgSyncQueued    bool
	lastSyncTime    time.Time
	initialSyncDone bool
	initialSyncCh   chan struct{}

	titleSyncMu   sync.Mutex
	titleSyncLast map[string]string

	httpServer *http.Server
	listener   net.Listener
	shutdownCh chan struct{}
}

// NewServer constructs a daemon Server.
func NewServer(version string, st *store.Store, cfg config.Config, deltaClient *delta.Client, drv mux.MuxDriver) *Server {
	return &Server{
		Version:             version,
		Store:               st,
		Config:              cfg,
		Delta:               deltaClient,
		Mux:                 drv,
		mounts:              make(map[string]*delta.MountProcess),
		mounting:            make(map[string]*inflightMount),
		mountErrs:           make(map[string]string),
		treeChecked:         make(map[string]bool),
		parentThreadByChild: make(map[string]string),
		initialSyncCh:       make(chan struct{}),
		shutdownCh:          make(chan struct{}),
		titleSyncLast:       make(map[string]string),
	}
}

// EnableConfigMuxReload allows the daemon to swap its MuxDriver in-memory whenever
// mux or session settings change in config.toml, without restarting active Delta mounts.
func (s *Server) EnableConfigMuxReload(launcherDir string) {
	s.mu.Lock()
	s.muxLauncherDir = strings.TrimSpace(launcherDir)
	if info, err := os.Stat(config.ConfigPath()); err == nil {
		s.configModTime = info.ModTime()
	}
	s.mu.Unlock()
}

func (s *Server) currentMux() mux.MuxDriver {
	s.mu.RLock()
	launcherDir := s.muxLauncherDir
	lastMod := s.configModTime
	drv := s.Mux
	s.mu.RUnlock()

	if launcherDir == "" {
		return drv
	}

	info, err := os.Stat(config.ConfigPath())
	if err != nil {
		return drv
	}
	if !info.ModTime().After(lastMod) {
		return drv
	}

	cfg, err := config.Load()
	if err != nil {
		return drv
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if !info.ModTime().After(s.configModTime) {
		return s.Mux
	}
	s.configModTime = info.ModTime()
	oldBackend := s.Config.EffectiveMux()
	oldSession := s.Config.EffectiveMuxSession()
	s.Config = cfg
	newBackend := cfg.EffectiveMux()
	newSession := cfg.EffectiveMuxSession()
	if newBackend != oldBackend || newSession != oldSession {
		if newDrv, dErr := mux.NewDriver(newBackend, newSession, s.muxLauncherDir); dErr == nil {
			s.Mux = newDrv
			log.Printf("reloaded mux driver: %s (session=%s)", newDrv.Name(), newDrv.Session())
		} else {
			log.Printf("skip mux driver reload: %v", dErr)
		}
	}
	return s.Mux
}

func (s *Server) noActiveSessionNotice() string {
	drv := s.currentMux()
	if drv != nil {
		switch drv.Name() {
		case mux.BackendHerdr:
			return "No active Herdr session — run `delta-mux` to attach and open workspaces."
		case mux.BackendHerdrApp:
			return "No active Herdr.app window — run `delta-mux` (or open Herdr.app) to open spaces."
		}
	}
	return "No active Zellij session — run `delta-mux` to attach and open tabs."
}

func (s *Server) daemonBaseContext() context.Context {
	s.syncStateMu.Lock()
	ctx := s.baseCtx
	s.syncStateMu.Unlock()
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

func (s *Server) syncThreadTitleAsync(threadID, title string) {
	threadID = strings.TrimSpace(threadID)
	title = strings.TrimSpace(title)
	if threadID == "" || title == "" || s.Delta == nil {
		return
	}
	s.titleSyncMu.Lock()
	if s.titleSyncLast[threadID] == title {
		s.titleSyncMu.Unlock()
		return
	}
	s.titleSyncLast[threadID] = title
	s.titleSyncMu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(s.daemonBaseContext(), 15*time.Second)
		defer cancel()
		if err := s.Delta.ThreadUpdateTitle(ctx, threadID, title); err != nil {
			s.titleSyncMu.Lock()
			if s.titleSyncLast[threadID] == title {
				delete(s.titleSyncLast, threadID)
			}
			s.titleSyncMu.Unlock()
		}
	}()
}

func (s *Server) syncNodeTabName(ctx context.Context, node *store.WorktreeNode) bool {
	if node == nil {
		return false
	}
	desired := uniqueTabNameForNode(s.Store, node.ID, node.RepoName, node.Name)
	if desired == "" || desired == node.TabName {
		return false
	}
	oldTabName := node.TabName
	oldTabID := node.TabID
	drv := s.currentMux()
	if drv == nil || (oldTabName == "" && oldTabID == "") {
		node.TabName = desired
		return true
	}
	tabCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	handle, err := drv.RenameTab(tabCtx, mux.TabHandle{Name: oldTabName, ID: oldTabID}, desired)
	if err != nil {
		if !s.isTabOpen(ctx, oldTabName) {
			node.TabName = desired
			node.TabID = ""
			return true
		}
		return false
	}
	node.TabName = desired
	if handle.ID != "" {
		node.TabID = handle.ID
	}
	return true
}

func (s *Server) markInitialSyncDone() {
	s.syncStateMu.Lock()
	if !s.initialSyncDone {
		s.initialSyncDone = true
		if s.initialSyncCh != nil {
			close(s.initialSyncCh)
		}
	}
	s.syncStateMu.Unlock()
}

func (s *Server) isInitialSyncDone() bool {
	s.syncStateMu.Lock()
	done := s.initialSyncDone
	s.syncStateMu.Unlock()
	return done
}

func (s *Server) isSyncRunning() bool {
	s.syncStateMu.Lock()
	running := s.syncRunning || s.bgSyncQueued
	s.syncStateMu.Unlock()
	return running
}

func (s *Server) triggerBackgroundSync() {
	if s.Delta == nil {
		return
	}
	s.syncStateMu.Lock()
	if s.syncRunning || s.bgSyncQueued || (!s.lastSyncTime.IsZero() && time.Since(s.lastSyncTime) < 30*time.Second) {
		s.syncStateMu.Unlock()
		return
	}
	s.bgSyncQueued = true
	parentCtx := s.baseCtx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	s.syncStateMu.Unlock()

	go func() {
		defer func() {
			s.syncStateMu.Lock()
			s.bgSyncQueued = false
			s.syncStateMu.Unlock()
		}()
		bgCtx, cancel := context.WithTimeout(parentCtx, 20*time.Second)
		defer cancel()
		if _, err := s.syncFromDelta(bgCtx, false); err != nil {
			log.Printf("background delta sync: %v", err)
		}
	}()
}

// Serve binds the Unix socket, starts background remounting of active nodes, and blocks until ctx is cancelled or shutdown is requested.
func (s *Server) Serve(ctx context.Context) error {
	dataDir := s.Store.DataDir()
	sockPath := store.SocketPath(dataDir)
	_ = os.Remove(sockPath)

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return fmt.Errorf("listen unix %s: %w", sockPath, err)
	}
	_ = os.Chmod(sockPath, 0o600)
	s.listener = ln

	myPID := os.Getpid()
	if err := writePIDFile(store.PIDPath(dataDir), myPID); err != nil {
		_ = ln.Close()
		return fmt.Errorf("write pid file: %w", err)
	}
	_ = mux.EnsureShims(store.ShimDir(dataDir))

	s.httpServer = &http.Server{
		Handler: s.routes(),
	}

	s.syncStateMu.Lock()
	s.baseCtx = ctx
	s.syncStateMu.Unlock()

	log.Printf("delta-mux daemon started pid=%d api=v%d data=%s", myPID, DaemonAPIVersion, dataDir)
	go s.remountActiveNodes(ctx)
	go func() {
		defer s.markInitialSyncDone()
		sCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		if _, err := s.syncFromDelta(sCtx, true); err != nil {
			log.Printf("initial delta sync: %v", err)
		}
	}()

	errCh := make(chan error, 1)
	go func() {
		if err := s.httpServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case <-ctx.Done():
	case <-s.shutdownCh:
	case err := <-errCh:
		s.cleanup(myPID)
		return err
	}

	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.httpServer.Shutdown(shutCtx)
	s.stopAllMounts()
	s.cleanup(myPID)
	return <-errCh
}

func (s *Server) cleanup(myPID int) {
	dataDir := s.Store.DataDir()
	if ReadPIDFile(store.PIDPath(dataDir)) == myPID {
		_ = os.Remove(store.PIDPath(dataDir))
		_ = os.Remove(store.SocketPath(dataDir))
	}
}

func (s *Server) stopAllMounts() {
	s.mu.Lock()
	procs := make([]*delta.MountProcess, 0, len(s.mounts))
	for id, mp := range s.mounts {
		procs = append(procs, mp)
		delete(s.mounts, id)
	}
	cancels := make([]context.CancelFunc, 0, len(s.mounting))
	for id, inf := range s.mounting {
		if inf.cancel != nil {
			cancels = append(cancels, inf.cancel)
		}
		delete(s.mounting, id)
	}
	s.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}

	var wg sync.WaitGroup
	for _, mp := range procs {
		wg.Add(1)
		go func(m *delta.MountProcess) {
			defer wg.Done()
			_ = m.Stop(8 * time.Second)
		}(mp)
	}
	wg.Wait()
}

func (s *Server) remountActiveNodes(ctx context.Context) {
	nodes := s.Store.List(false)
	sem := make(chan struct{}, 4)
	for _, n := range nodes {
		if n.ThreadID == "" {
			continue
		}
		// Only auto-remount nodes marked AutoMount (or legacy nodes created before Source was tracked).
		if !n.AutoMount && n.Source != "" {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case sem <- struct{}{}:
		}
		go func(node store.WorktreeNode) {
			defer func() { <-sem }()
			mCtx, cancel := context.WithTimeout(ctx, mountReadyTimeout)
			defer cancel()
			mt, err := s.ensureMounted(mCtx, node)
			if err != nil {
				log.Printf("remount %s (%s): %v", node.ID, node.Name, err)
				return
			}
			s.mu.RLock()
			cfg := s.Config
			s.mu.RUnlock()
			if cur, ok := s.Store.Get(node.ID); ok {
				if applyMountedInfo(&cur, mt, cfg) {
					if saved, uErr := s.Store.Upsert(cur); uErr == nil {
						cur = saved
					}
				}
				_ = s.syncNodeDirsFile(cur)
			}
		}(n)
	}
}

func (s *Server) routes() http.Handler {
	muxer := http.NewServeMux()
	muxer.HandleFunc("/health", s.handleHealth)
	muxer.HandleFunc("/api/state", s.handleState)
	muxer.HandleFunc("/api/config", s.handleConfig)
	muxer.HandleFunc("/api/sync", s.handleSync)
	muxer.HandleFunc("/api/worktrees", s.handleWorktrees)
	muxer.HandleFunc("/api/worktrees/", s.handleWorktreeAction)
	muxer.HandleFunc("/api/adopt", s.handleAdopt)
	muxer.HandleFunc("/api/shutdown", s.handleShutdown)
	return muxer
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	mountCount := len(s.mounts)
	s.mu.RUnlock()
	writeJSON(w, http.StatusOK, HealthResponse{
		OK:         true,
		PID:        os.Getpid(),
		APIVersion: DaemonAPIVersion,
		Version:    s.Version,
		Mounts:     mountCount,
	})
}

func (s *Server) handleShutdown(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	go func() {
		time.Sleep(50 * time.Millisecond)
		select {
		case <-s.shutdownCh:
		default:
			close(s.shutdownCh)
		}
	}()
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "GET required")
		return
	}
	if freshCfg, err := config.Load(); err == nil {
		s.mu.Lock()
		s.Config = freshCfg
		s.mu.Unlock()
	}

	ctx := r.Context()
	nodes := s.Store.List(true)
	if s.Delta != nil {
		if len(nodes) == 0 && !s.isInitialSyncDone() {
			s.syncStateMu.Lock()
			ch := s.initialSyncCh
			served := s.baseCtx != nil
			s.syncStateMu.Unlock()
			if served && ch != nil {
				waitTimer := time.NewTimer(8 * time.Second)
				select {
				case <-ch:
				case <-ctx.Done():
				case <-waitTimer.C:
				}
				waitTimer.Stop()
			} else {
				syncCtx, syncCancel := context.WithTimeout(ctx, 8*time.Second)
				if _, err := s.syncFromDelta(syncCtx, false); err != nil {
					log.Printf("delta sync during /api/state: %v", err)
				}
				syncCancel()
				s.markInitialSyncDone()
			}
			nodes = s.Store.List(true)
		} else {
			s.triggerBackgroundSync()
		}
	}

	openTabs := map[string]bool{}
	drv := s.currentMux()
	if drv != nil {
		tabCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		if tabs, err := drv.ListTabs(tabCtx); err == nil {
			for _, t := range tabs {
				openTabs[t] = true
			}
		}
		cancel()
	}

	views := make([]NodeView, len(nodes))
	var mountedDirs []string
	var wg sync.WaitGroup
	for i, n := range nodes {
		views[i] = s.buildNodeView(n, openTabs[n.TabName])
		if views[i].Mounted && !n.Archived {
			mountedDirs = append(mountedDirs, views[i].Node.AllMountDirs()...)
			wts := views[i].Node.EffectiveWorktrees()
			hasMountedDir := false
			for _, wt := range wts {
				if wt.MountDir != "" {
					hasMountedDir = true
					break
				}
			}
			if hasMountedDir {
				wg.Add(1)
				go func(idx int, attached []store.AttachedWorktree) {
					defer wg.Done()
					agg, perRepo := inspectMultiRepoGitSummary(ctx, attached)
					views[idx].Git = agg
					views[idx].RepoGit = perRepo
				}(i, wts)
			}
		}
	}
	var discoveredByDir map[string][]store.AgentSession
	if len(mountedDirs) > 0 {
		wg.Add(1)
		go func(dirs []string) {
			defer wg.Done()
			discoveredByDir = sessions.DiscoverForMountDirs(s.SessionPaths, dirs)
		}(mountedDirs)
	}
	wg.Wait()

	if len(discoveredByDir) > 0 || len(mountedDirs) > 0 {
		for i := range views {
			if !views[i].Mounted || views[i].Node.Archived {
				continue
			}
			dirs := views[i].Node.AllMountDirs()
			var disc []store.AgentSession
			for _, d := range dirs {
				disc = append(disc, discoveredByDir[d]...)
			}
			merged := views[i].Node.FilterHiddenSessions(sessions.MergeSessions(views[i].Node.Sessions, disc, dirs, "", ""))
			views[i].SessionCount = len(merged)
			if views[i].Node.EffectiveNameSource() == store.NameSourceAuto {
				if bestTitle, ok := sessions.PickBestTitle(merged); ok && bestTitle != views[i].Node.Name {
					if cur, exists := s.Store.Get(views[i].Node.ID); exists && cur.EffectiveNameSource() == store.NameSourceAuto {
						cur.Name = bestTitle
						cur.NameSource = store.NameSourceAuto
						s.syncNodeTabName(r.Context(), &cur)
						if updated, uErr := s.Store.Upsert(cur); uErr == nil {
							views[i].Node = updated
							s.syncThreadTitleAsync(updated.ThreadID, bestTitle)
						}
					}
				}
			}
			if desiredTab := uniqueTabNameForNode(s.Store, views[i].Node.ID, views[i].Node.RepoName, views[i].Node.Name); desiredTab != "" && desiredTab != views[i].Node.TabName {
				if cur, exists := s.Store.Get(views[i].Node.ID); exists && s.syncNodeTabName(r.Context(), &cur) {
					if updated, uErr := s.Store.Upsert(cur); uErr == nil {
						views[i].Node = updated
					}
				}
			}
		}
	}

	s.mu.RLock()
	cfg := s.Config
	s.mu.RUnlock()

	muxName := cfg.EffectiveMux()
	if drv != nil {
		muxName = drv.Name()
	}

	writeJSON(w, http.StatusOK, StateSnapshot{
		PID:               os.Getpid(),
		DataDir:           s.Store.DataDir(),
		ConfigPath:        config.ConfigPath(),
		MuxName:           muxName,
		MuxSession:        cfg.EffectiveMuxSession(),
		ZellijSession:     cfg.ZellijSession,
		DefaultPreset:     cfg.DefaultPreset,
		Theme:             cfg.Theme,
		ResumePolicy:      cfg.EffectiveResumePolicy(),
		Presets:           cfg.Presets,
		PresetOrder:       cfg.PresetNames(),
		Keybindings:       cfg.Keybindings.WithDefaults(),
		Repos:             s.discoverRepos(ctx, cfg),
		Nodes:             views,
		Syncing:           s.isSyncRunning(),
	})
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cfg, err := config.Load()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.mu.Lock()
		s.Config = cfg
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, ConfigResponse{
			ConfigPath: config.ConfigPath(),
			Config:     cfg,
		})

	case http.MethodPost:
		var req UpdateConfigRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("invalid json: %v", err))
			return
		}
		cfg, err := config.Load()
		if err != nil {
			s.mu.RLock()
			cfg = s.Config
			s.mu.RUnlock()
		}
		if cfg.Presets == nil {
			cfg.Presets = config.DefaultConfig().Presets
		}
		oldDefault := cfg.DefaultPreset

		for rawName, p := range req.Presets {
			name := strings.TrimSpace(rawName)
			if name == "" {
				continue
			}
			p.Description = strings.TrimSpace(p.Description)
			p.Command = strings.TrimSpace(p.Command)
			p.ForkCommand = strings.TrimSpace(p.ForkCommand)
			p.ResumeCommand = strings.TrimSpace(p.ResumeCommand)
			cfg.Presets[name] = p
		}
		if dp := strings.TrimSpace(req.DefaultPreset); dp != "" {
			if _, ok := cfg.Presets[dp]; !ok {
				writeErr(w, http.StatusBadRequest, fmt.Sprintf("unknown preset %q", dp))
				return
			}
			cfg.DefaultPreset = dp
		}
		theme := strings.ToLower(strings.TrimSpace(req.Theme))
		switch theme {
		case "", "auto", "light", "dark":
			cfg.Theme = theme
		default:
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("invalid theme %q (must be auto, light, or dark)", req.Theme))
			return
		}
		if rp := strings.ToLower(strings.TrimSpace(req.ResumePolicy)); rp != "" {
			switch rp {
			case "ask", "last", "new":
				cfg.ResumePolicy = rp
			default:
				writeErr(w, http.StatusBadRequest, fmt.Sprintf("invalid resume_policy %q (must be ask, last, or new)", req.ResumePolicy))
				return
			}
		}

		if err := config.Save(cfg); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.mu.Lock()
		s.Config = cfg
		s.mu.Unlock()

		// Update untouched lazy-synced worktrees that still used the previous default preset.
		if oldDefault != "" && cfg.DefaultPreset != "" && cfg.DefaultPreset != oldDefault {
			for _, n := range s.Store.List(false) {
				if n.Source == "synced" && !n.AutoMount && n.Preset == oldDefault {
					n.Preset = cfg.DefaultPreset
					_, _ = s.Store.Upsert(n)
				}
			}
		}

		writeJSON(w, http.StatusOK, ConfigResponse{
			ConfigPath: config.ConfigPath(),
			Config:     cfg,
		})

	default:
		writeErr(w, http.StatusMethodNotAllowed, "GET or POST required")
	}
}

func (s *Server) handleSync(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	synced, err := s.syncFromDelta(r.Context(), true)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, SyncResponse{
		Synced: synced,
		Total:  len(s.Store.List(false)),
	})
}

func (s *Server) handleWorktrees(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req CreateWorktreeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("invalid json: %v", err))
		return
	}
	resp, err := s.createRootWorktree(r.Context(), req)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleWorktreeAction(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/api/worktrees/")
	parts := strings.Split(trimmed, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		writeErr(w, http.StatusNotFound, "unknown worktree action route")
		return
	}
	id, action := parts[0], parts[1]

	switch action {
	case "fork":
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		var req ForkWorktreeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("invalid json: %v", err))
			return
		}
		resp, err := s.forkWorktree(r.Context(), id, req)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, resp)

	case "focus":
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		var req FocusWorktreeRequest
		if r.Body != nil {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
				writeErr(w, http.StatusBadRequest, fmt.Sprintf("invalid json: %v", err))
				return
			}
		}
		resp, err := s.focusWorktree(r.Context(), id, req)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, resp)

	case "sessions":
		switch r.Method {
		case http.MethodGet:
			resp, err := s.listNodeSessions(id, r.URL.Query().Get("agent"), r.URL.Query().Get("cwd"))
			if err != nil {
				writeErr(w, http.StatusNotFound, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, resp)
		case http.MethodPost:
			var req RecordSessionRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeErr(w, http.StatusBadRequest, fmt.Sprintf("invalid json: %v", err))
				return
			}
			sess, err := s.recordNodeSession(id, req)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "session": sess})
		case http.MethodDelete:
			var req HideSessionsRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeErr(w, http.StatusBadRequest, fmt.Sprintf("invalid json: %v", err))
				return
			}
			resp, err := s.hideNodeSessions(id, req)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, resp)
		default:
			writeErr(w, http.StatusMethodNotAllowed, "GET, POST, or DELETE required")
		}

	case "diff":
		if r.Method != http.MethodGet {
			writeErr(w, http.StatusMethodNotAllowed, "GET required")
			return
		}
		resp, err := s.diffWorktree(r.Context(), id)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, resp)

	case "merge":
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		resp, err := s.mergeWorktree(r.Context(), id)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, resp)

	case "unmount":
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		resp, err := s.unmountWorktree(r.Context(), id)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, resp)

	case "archive":
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		resp, err := s.archiveWorktree(r.Context(), id)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, resp)

	case "unarchive":
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		resp, err := s.unarchiveWorktree(r.Context(), id)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, resp)

	case "open":
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		node, ok := s.Store.Get(id)
		if !ok {
			writeErr(w, http.StatusNotFound, fmt.Sprintf("worktree %q not found", id))
			return
		}
		if err := s.Delta.Open(r.Context(), node.ThreadID); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "thread_id": node.ThreadID})

	case "tag":
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		var req TagRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("invalid json: %v", err))
			return
		}
		node, ok := s.Store.Get(id)
		if !ok {
			writeErr(w, http.StatusNotFound, fmt.Sprintf("worktree %q not found", id))
			return
		}
		node.Tag = strings.TrimSpace(req.Tag)
		updated, err := s.Store.Upsert(node)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, ActionNodeResponse{Node: s.buildNodeView(updated, false)})

	case "rename":
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		var req RenameRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("invalid json: %v", err))
			return
		}
		node, ok := s.Store.Get(id)
		if !ok {
			writeErr(w, http.StatusNotFound, fmt.Sprintf("worktree %q not found", id))
			return
		}
		notice := ""
		if req.Auto {
			node.NameSource = store.NameSourceAuto
			dirs := node.AllMountDirs()
			var disc []store.AgentSession
			if len(dirs) > 0 {
				discoveredMap := sessions.DiscoverForMountDirs(s.SessionPaths, dirs)
				for _, d := range dirs {
					disc = append(disc, discoveredMap[d]...)
				}
			}
			merged := node.FilterHiddenSessions(sessions.MergeSessions(node.Sessions, disc, dirs, "", ""))
			if bestTitle, found := sessions.PickBestTitle(merged); found {
				node.Name = bestTitle
				s.syncNodeTabName(r.Context(), &node)
			}
			updated, err := s.Store.Upsert(node)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			if s.Delta != nil && strings.TrimSpace(updated.ThreadID) != "" && !store.IsGenericName(updated.Name) {
				if err := s.Delta.ThreadUpdateTitle(r.Context(), updated.ThreadID, updated.Name); err != nil {
					notice = fmt.Sprintf("Switched to auto title locally, but Delta thread title sync failed: %v", err)
				} else {
					s.titleSyncMu.Lock()
					s.titleSyncLast[updated.ThreadID] = updated.Name
					s.titleSyncMu.Unlock()
				}
			}
			tabOpen := s.isTabOpen(r.Context(), updated.TabName)
			writeJSON(w, http.StatusOK, ActionNodeResponse{
				Node:   s.buildNodeView(updated, tabOpen),
				Notice: notice,
			})
			return
		}

		newName := strings.TrimSpace(req.Name)
		if newName == "" {
			writeErr(w, http.StatusBadRequest, "name is required (or pass auto=true)")
			return
		}
		node.Name = newName
		node.NameSource = store.NameSourceManual
		s.syncNodeTabName(r.Context(), &node)
		updated, err := s.Store.Upsert(node)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if s.Delta != nil && strings.TrimSpace(updated.ThreadID) != "" {
			if err := s.Delta.ThreadUpdateTitle(r.Context(), updated.ThreadID, newName); err != nil {
				notice = fmt.Sprintf("Renamed locally, but Delta thread title sync failed: %v", err)
			} else {
				s.titleSyncMu.Lock()
				s.titleSyncLast[updated.ThreadID] = newName
				s.titleSyncMu.Unlock()
			}
		}
		tabOpen := s.isTabOpen(r.Context(), updated.TabName)
		writeJSON(w, http.StatusOK, ActionNodeResponse{
			Node:   s.buildNodeView(updated, tabOpen),
			Notice: notice,
		})


	case "preset":
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		var req PresetRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("invalid json: %v", err))
			return
		}
		presetName := strings.TrimSpace(req.Preset)
		s.mu.RLock()
		_, validPreset := s.Config.Presets[presetName]
		s.mu.RUnlock()
		if presetName == "" || !validPreset {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("unknown preset %q", presetName))
			return
		}
		node, ok := s.Store.Get(id)
		if !ok {
			writeErr(w, http.StatusNotFound, fmt.Sprintf("worktree %q not found", id))
			return
		}
		node.Preset = presetName
		updated, err := s.Store.Upsert(node)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, ActionNodeResponse{Node: s.buildNodeView(updated, false)})

	case "attach":
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		var req AttachRepoRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("invalid json: %v", err))
			return
		}
		resp, err := s.attachRepo(r.Context(), id, req)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, resp)

	case "detach":
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		var req DetachRepoRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("invalid json: %v", err))
			return
		}
		resp, err := s.detachRepo(r.Context(), id, req)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, resp)

	case "pane":
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		var req OpenProjectPaneRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("invalid json: %v", err))
			return
		}
		resp, err := s.openProjectPane(r.Context(), id, req)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, resp)

	default:
		writeErr(w, http.StatusNotFound, fmt.Sprintf("unknown action %q", action))
	}
}

func (s *Server) handleAdopt(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req AdoptRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("invalid json: %v", err))
		return
	}
	resp, err := s.adoptThread(r.Context(), req)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) createRootWorktree(ctx context.Context, req CreateWorktreeRequest) (ActionNodeResponse, error) {
	rawPaths := make([]string, 0, 1+len(req.ExtraRepos))
	if strings.TrimSpace(req.RepoPath) != "" {
		rawPaths = append(rawPaths, req.RepoPath)
	}
	rawPaths = append(rawPaths, req.ExtraRepos...)
	if len(rawPaths) == 0 {
		return ActionNodeResponse{}, fmt.Errorf("repo_path is required")
	}

	s.mu.RLock()
	cfg := s.Config
	s.mu.RUnlock()

	type resolvedRepo struct {
		path string
		name string
		rc   config.RepoConfig
		has  bool
	}
	seenPaths := make(map[string]bool, len(rawPaths))
	repos := make([]resolvedRepo, 0, len(rawPaths))
	for _, rp := range rawPaths {
		p := config.ExpandHome(strings.TrimSpace(rp))
		if p == "" {
			continue
		}
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		p = filepath.Clean(p)
		if seenPaths[p] {
			continue
		}
		if runGitOutput(ctx, p, "--no-optional-locks", "rev-parse", "--git-dir") == "" {
			return ActionNodeResponse{}, fmt.Errorf("%q is not a git repository", p)
		}
		seenPaths[p] = true
		rName := filepath.Base(p)
		rc, hasRC := cfg.RepoForPath(p)
		if hasRC && rc.Name != "" {
			rName = rc.Name
		}
		repos = append(repos, resolvedRepo{path: p, name: rName, rc: rc, has: hasRC})
	}
	if len(repos) == 0 {
		return ActionNodeResponse{}, fmt.Errorf("repo_path is required")
	}

	primary := repos[0]
	rawName := strings.TrimSpace(req.Name)
	name := rawName
	if name == "" {
		name = "New Thread"
	}

	tag := strings.TrimSpace(req.Tag)
	if tag == "" && primary.has && primary.rc.DefaultTag != "" {
		tag = primary.rc.DefaultTag
	}
	presetName, _ := cfg.ResolvePreset(primary.path, req.Preset)

	createdWTs := make([]store.AttachedWorktree, 0, len(repos))
	for i, r := range repos {
		rev := ""
		if i == 0 {
			rev = req.Revision
		}
		wtRes, err := s.Delta.WorktreeCreate(ctx, r.path, rev)
		if err != nil {
			return ActionNodeResponse{}, fmt.Errorf("delta worktree create (%s): %w", r.name, err)
		}
		createdWTs = append(createdWTs, store.AttachedWorktree{
			RepoName:    r.name,
			RepoPath:    r.path,
			WorktreeRef: wtRes.Reference,
		})
	}

	thRes, err := s.Delta.ThreadCreate(ctx, rawName, cfg.DefaultVisibility, cfg.Organization)
	if err != nil {
		return ActionNodeResponse{}, fmt.Errorf("delta thread create: %w", err)
	}
	threadID := thRes.EffectiveThreadID()
	for _, wt := range createdWTs {
		if _, err := s.Delta.WorktreeAttach(ctx, wt.WorktreeRef, threadID); err != nil {
			return ActionNodeResponse{}, fmt.Errorf("delta worktree attach (%s): %w", wt.RepoName, err)
		}
	}

	nodeID := store.NewNodeID()
	nameSource := store.NameSourceManual
	if rawName == "" {
		nameSource = store.NameSourceAuto
	}
	node := store.WorktreeNode{
		ID:          nodeID,
		Name:        name,
		NameSource:  nameSource,
		RepoName:    primary.name,
		RepoPath:    primary.path,
		Tag:         tag,
		ThreadID:    threadID,
		WorktreeRef: createdWTs[0].WorktreeRef,
		Worktrees:   createdWTs,
		OwnerID:     "delta-mux-" + nodeID,
		TabName:     uniqueTabName(s.Store, primary.name, name),
		Preset:      presetName,
		Source:      "local",
		AutoMount:   true,
	}
	node.SyncPrimaryFromWorktrees()
	node, err = s.Store.Upsert(node)
	if err != nil {
		return ActionNodeResponse{}, err
	}

	mt, err := s.ensureMounted(ctx, node)
	if err != nil {
		return ActionNodeResponse{}, fmt.Errorf("mount worktree: %w", err)
	}
	applyMountedInfo(&node, mt, cfg)
	node, _ = s.Store.Upsert(node)

	tabOpened := false
	notice := ""
	if req.OpenTab {
		opened, updated, note := s.openNodeTab(ctx, node, false)
		tabOpened = opened
		node = updated
		notice = note
	}
	return ActionNodeResponse{
		Node:      s.buildNodeView(node, tabOpened),
		TabOpened: tabOpened,
		Notice:    notice,
	}, nil
}

func (s *Server) forkWorktree(ctx context.Context, parentRef string, req ForkWorktreeRequest) (ActionNodeResponse, error) {
	parent, ok := s.Store.Get(parentRef)
	if !ok {
		return ActionNodeResponse{}, fmt.Errorf("parent worktree %q not found", parentRef)
	}
	rawName := strings.TrimSpace(req.Name)
	name := rawName
	if name == "" {
		name = "Fork"
	}

	s.mu.RLock()
	cfg := s.Config
	s.mu.RUnlock()

	tag := strings.TrimSpace(req.Tag)
	if tag == "" {
		tag = parent.Tag
	}
	presetReq := strings.TrimSpace(req.Preset)
	if presetReq == "" {
		presetReq = parent.Preset
	}
	presetName, _ := cfg.ResolvePreset(parent.RepoPath, presetReq)

	forkStart := time.Now()
	// Fork as an isolated subthread (NEVER --shared-worktrees).
	forkRes, err := s.Delta.ThreadForkSubthread(ctx, parent.ThreadID, rawName)
	if err != nil {
		return ActionNodeResponse{}, fmt.Errorf("delta thread fork: %w", err)
	}
	forkElapsed := time.Since(forkStart)
	childThreadID := forkRes.EffectiveThreadID()

	// Preserve parent's repository ordering and local RepoPaths as a skeleton without copying parent
	// WorktreeRefs or MountDirs; ensureMounted will populate the child's newly forked refs and dirs
	// directly from `delta thread mount` without an extra Cloud-blocking `worktree list --thread`.
	parentWTs := parent.EffectiveWorktrees()
	childWorktrees := make([]store.AttachedWorktree, 0, len(parentWTs))
	for _, pw := range parentWTs {
		childWorktrees = append(childWorktrees, store.AttachedWorktree{
			RepoName: pw.RepoName,
			RepoPath: pw.RepoPath,
		})
	}

	nodeID := store.NewNodeID()
	nameSource := store.NameSourceManual
	if rawName == "" {
		nameSource = store.NameSourceAuto
	}
	child := store.WorktreeNode{
		ID:         nodeID,
		ParentID:   parent.ID,
		Name:       name,
		NameSource: nameSource,
		RepoName:   parent.RepoName,
		RepoPath:  parent.RepoPath,
		Tag:       tag,
		ThreadID:  childThreadID,
		Worktrees: childWorktrees,
		OwnerID:   "delta-mux-" + nodeID,
		TabName:   uniqueTabName(s.Store, parent.RepoName, name),
		Preset:    presetName,
		Source:    "local",
		AutoMount: true,
	}
	// Persist the child node immediately so a subsequent mount delay/retry never leaves an orphan thread.
	child, err = s.Store.Upsert(child)
	if err != nil {
		return ActionNodeResponse{}, err
	}

	mountStart := time.Now()
	mt, err := s.ensureMounted(ctx, child)
	mountElapsed := time.Since(mountStart)
	if err != nil {
		return ActionNodeResponse{}, fmt.Errorf("mount forked worktree: %w", err)
	}
	applyMountedInfo(&child, mt, cfg)

	// Fallback only if `delta thread mount` omitted worktree references.
	if child.WorktreeRef == "" {
		if childWT, wErr := s.Delta.WorktreeList(ctx, childThreadID); wErr == nil && len(childWT.Worktrees) > 0 {
			child.Worktrees = buildAttachedFromList(childWT.Worktrees, childWorktrees, cfg)
			child.SyncPrimaryFromWorktrees()
			applyMountedInfo(&child, mt, cfg)
		}
	}

	// Generate handoff.md combining parent summary, git snapshot, and subtask prompt.
	if handoffPath, hErr := handoff.Generate(ctx, handoff.GenerateOptions{
		HandoffDir: store.HandoffDir(s.Store.DataDir()),
		Parent:     parent,
		Child:      child,
		Prompt:     req.Prompt,
		Delta:      s.Delta,
	}); hErr == nil {
		child.HandoffFile = handoffPath
	}

	child, err = s.Store.Upsert(child)
	if err != nil {
		return ActionNodeResponse{}, err
	}

	tabOpened := false
	notice := ""
	if req.OpenTab {
		opened, updated, note := s.openNodeTab(ctx, child, true)
		tabOpened = opened
		child = updated
		notice = note
	}
	log.Printf("fork %s (%s) from %s: subthread=%s mount=%s total=%s repos=%d",
		child.ID, child.Name, parent.ID,
		forkElapsed.Round(time.Millisecond),
		mountElapsed.Round(time.Millisecond),
		time.Since(forkStart).Round(time.Millisecond),
		len(child.EffectiveWorktrees()),
	)
	return ActionNodeResponse{
		Node:      s.buildNodeView(child, tabOpened),
		TabOpened: tabOpened,
		Notice:    notice,
	}, nil
}

func (s *Server) attachRepo(ctx context.Context, ref string, req AttachRepoRequest) (ActionNodeResponse, error) {
	node, ok := s.Store.Get(ref)
	if !ok {
		return ActionNodeResponse{}, fmt.Errorf("worktree %q not found", ref)
	}
	if node.Archived {
		return ActionNodeResponse{}, fmt.Errorf("worktree %q is archived; unarchive it first", node.Name)
	}
	repoPath := config.ExpandHome(strings.TrimSpace(req.RepoPath))
	if repoPath == "" {
		return ActionNodeResponse{}, fmt.Errorf("repo_path is required")
	}
	if abs, err := filepath.Abs(repoPath); err == nil {
		repoPath = abs
	}
	repoPath = filepath.Clean(repoPath)
	if runGitOutput(ctx, repoPath, "--no-optional-locks", "rev-parse", "--git-dir") == "" {
		return ActionNodeResponse{}, fmt.Errorf("%q is not a git repository", repoPath)
	}

	s.mu.RLock()
	cfg := s.Config
	s.mu.RUnlock()

	repoName := filepath.Base(repoPath)
	if rc, ok := cfg.RepoForPath(repoPath); ok && rc.Name != "" {
		repoName = rc.Name
	}

	attached := node.EffectiveWorktrees()
	for _, wt := range attached {
		if wt.RepoPath != "" && filepath.Clean(wt.RepoPath) == repoPath {
			return ActionNodeResponse{}, fmt.Errorf("repository %q is already attached to %q", repoName, node.Name)
		}
		if wt.RepoName != "" && strings.EqualFold(wt.RepoName, repoName) {
			return ActionNodeResponse{}, fmt.Errorf("repository %q is already attached to %q", repoName, node.Name)
		}
	}

	wtRes, err := s.Delta.WorktreeCreate(ctx, repoPath, req.Revision)
	if err != nil {
		return ActionNodeResponse{}, fmt.Errorf("delta worktree create (%s): %w", repoName, err)
	}
	if _, err := s.Delta.WorktreeAttach(ctx, wtRes.Reference, node.ThreadID); err != nil {
		return ActionNodeResponse{}, fmt.Errorf("delta worktree attach (%s): %w", repoName, err)
	}

	attached = append(attached, store.AttachedWorktree{
		RepoName:    repoName,
		RepoPath:    repoPath,
		WorktreeRef: wtRes.Reference,
	})
	node.Worktrees = attached
	node.SyncPrimaryFromWorktrees()
	node, err = s.Store.Upsert(node)
	if err != nil {
		return ActionNodeResponse{}, err
	}

	if s.isMounted(node.ID) {
		s.stopMount(node.ID)
		mt, mErr := s.ensureMounted(ctx, node)
		if mErr != nil {
			return ActionNodeResponse{}, fmt.Errorf("attached %s, but remount failed: %w", repoName, mErr)
		}
		applyMountedInfo(&node, mt, cfg)
		node, _ = s.Store.Upsert(node)
	}
	_ = s.syncNodeDirsFile(node)

	tabOpen := s.isTabOpen(ctx, node.TabName)
	notice := fmt.Sprintf("Attached %s", repoName)
	if tabOpen {
		notice = fmt.Sprintf("Attached %s — press Enter in Projects to open a pane, or run agy/claude to pick it up automatically", repoName)
	}
	return ActionNodeResponse{
		Node:   s.buildNodeView(node, tabOpen),
		Notice: notice,
	}, nil
}

func (s *Server) detachRepo(ctx context.Context, ref string, req DetachRepoRequest) (ActionNodeResponse, error) {
	node, ok := s.Store.Get(ref)
	if !ok {
		return ActionNodeResponse{}, fmt.Errorf("worktree %q not found", ref)
	}
	if node.Archived {
		return ActionNodeResponse{}, fmt.Errorf("worktree %q is archived; unarchive it first", node.Name)
	}

	attached := node.EffectiveWorktrees()
	if len(attached) <= 1 {
		return ActionNodeResponse{}, fmt.Errorf("cannot detach the only repository on %q", node.Name)
	}

	wantRef := strings.TrimSpace(req.WorktreeRef)
	wantBase := delta.WorktreeBaseID(wantRef)
	wantName := strings.TrimSpace(req.RepoName)
	if wantRef == "" && wantName == "" {
		return ActionNodeResponse{}, fmt.Errorf("worktree_ref or repo_name is required")
	}

	matchIdx := -1
	for i, wt := range attached {
		if wantRef != "" && (wt.WorktreeRef == wantRef || (wantBase != "" && delta.WorktreeBaseID(wt.WorktreeRef) == wantBase)) {
			matchIdx = i
			break
		}
		if wantName != "" && strings.EqualFold(wt.RepoName, wantName) {
			matchIdx = i
			break
		}
	}
	if matchIdx < 0 {
		targetLabel := wantName
		if targetLabel == "" {
			targetLabel = wantRef
		}
		return ActionNodeResponse{}, fmt.Errorf("repository %q is not attached to %q", targetLabel, node.Name)
	}

	target := attached[matchIdx]
	targetRef := strings.TrimSpace(target.WorktreeRef)
	if targetRef == "" {
		if wl, err := s.Delta.WorktreeList(ctx, node.ThreadID); err == nil {
			targetRef = pickWorktreeRef(wl.Worktrees, target.RepoName)
		}
	}
	if targetRef == "" {
		return ActionNodeResponse{}, fmt.Errorf("could not resolve Delta worktree reference for %q", target.RepoName)
	}

	if _, err := s.Delta.WorktreeDetach(ctx, targetRef, node.ThreadID); err != nil {
		return ActionNodeResponse{}, fmt.Errorf("delta worktree detach (%s): %w", target.RepoName, err)
	}

	remaining := make([]store.AttachedWorktree, 0, len(attached)-1)
	remaining = append(remaining, attached[:matchIdx]...)
	remaining = append(remaining, attached[matchIdx+1:]...)
	node.Worktrees = remaining
	node.SyncPrimaryFromWorktrees()
	node, err := s.Store.Upsert(node)
	if err != nil {
		return ActionNodeResponse{}, err
	}

	s.mu.RLock()
	cfg := s.Config
	s.mu.RUnlock()

	if s.isMounted(node.ID) {
		s.stopMount(node.ID)
		mt, mErr := s.ensureMounted(ctx, node)
		if mErr != nil {
			return ActionNodeResponse{}, fmt.Errorf("detached %s, but remount failed: %w", target.RepoName, mErr)
		}
		applyMountedInfo(&node, mt, cfg)
		node, _ = s.Store.Upsert(node)
	}
	_ = s.syncNodeDirsFile(node)

	tabOpen := s.isTabOpen(ctx, node.TabName)
	notice := fmt.Sprintf("Detached %s", target.RepoName)
	if tabOpen {
		notice = fmt.Sprintf("Detached %s — new agy/claude runs will drop it automatically", target.RepoName)
	}
	return ActionNodeResponse{
		Node:   s.buildNodeView(node, tabOpen),
		Notice: notice,
	}, nil
}

func (s *Server) openProjectPane(ctx context.Context, ref string, req OpenProjectPaneRequest) (ActionNodeResponse, error) {
	node, ok := s.Store.Get(ref)
	if !ok {
		return ActionNodeResponse{}, fmt.Errorf("worktree %q not found", ref)
	}
	if node.Archived {
		return ActionNodeResponse{}, fmt.Errorf("worktree %q is archived; unarchive it first", node.Name)
	}
	drv := s.currentMux()
	if drv == nil {
		return ActionNodeResponse{}, fmt.Errorf("no terminal multiplexer configured")
	}

	mt, err := s.ensureMounted(ctx, node)
	if err != nil {
		return ActionNodeResponse{}, err
	}
	s.mu.RLock()
	cfg := s.Config
	s.mu.RUnlock()
	if applyMountedInfo(&node, mt, cfg) {
		if saved, uErr := s.Store.Upsert(node); uErr == nil {
			node = saved
		}
	}
	dirsFile := s.syncNodeDirsFile(node)

	attached := node.EffectiveWorktrees()
	wantRef := strings.TrimSpace(req.WorktreeRef)
	wantBase := delta.WorktreeBaseID(wantRef)
	wantName := strings.TrimSpace(req.RepoName)
	if wantRef == "" && wantName == "" {
		return ActionNodeResponse{}, fmt.Errorf("worktree_ref or repo_name is required")
	}

	matchIdx := -1
	for i, wt := range attached {
		if wantRef != "" && (wt.WorktreeRef == wantRef || (wantBase != "" && delta.WorktreeBaseID(wt.WorktreeRef) == wantBase)) {
			matchIdx = i
			break
		}
		if wantName != "" && strings.EqualFold(wt.RepoName, wantName) {
			matchIdx = i
			break
		}
	}
	if matchIdx < 0 {
		targetLabel := wantName
		if targetLabel == "" {
			targetLabel = wantRef
		}
		return ActionNodeResponse{}, fmt.Errorf("repository %q is not attached to %q", targetLabel, node.Name)
	}
	target := attached[matchIdx]
	if strings.TrimSpace(target.MountDir) == "" {
		return ActionNodeResponse{}, fmt.Errorf("repository %q is not currently mounted", target.RepoName)
	}

	tabOpen := s.isTabOpen(ctx, node.TabName)
	if !tabOpen {
		opened, updated, note := s.openNodeTab(ctx, node, false)
		node = updated
		if !opened {
			return ActionNodeResponse{
				Node:      s.buildNodeView(node, false),
				TabOpened: false,
				Notice:    note,
			}, nil
		}
		if matchIdx == 0 {
			return ActionNodeResponse{
				Node:      s.buildNodeView(node, true),
				TabOpened: true,
				Notice:    fmt.Sprintf("Opened %s tab", target.RepoName),
			}, nil
		}
	}

	allDirs := node.AllMountDirs()
	repoNames := node.RepoNames()
	env, _ := s.buildNodeEnv(node, cfg, dirsFile)
	dataDir := s.Store.DataDir()

	err = drv.OpenPane(ctx, mux.PaneSpec{
		NodeID:         node.ID,
		TabName:        node.TabName,
		TabID:          node.TabID,
		PaneName:       target.RepoName,
		WorkDir:        target.MountDir,
		Command:        "",
		Env:            env,
		CDPathDirs:     mux.CDPathParents(allDirs),
		ShimDir:        store.ShimDir(dataDir),
		ShellInitDir:   store.ShellInitDir(dataDir),
		DeltaMuxBin:    daemonSelfBin(),
		ProjectNames:   repoNames,
		CurrentProject: target.RepoName,
	})
	if err != nil {
		if errors.Is(err, mux.ErrNoActiveSession) {
			return ActionNodeResponse{
				Node:      s.buildNodeView(node, false),
				TabOpened: false,
				Notice:    s.noActiveSessionNotice(),
			}, nil
		}
		return ActionNodeResponse{}, fmt.Errorf("open pane for %s: %w", target.RepoName, err)
	}

	return ActionNodeResponse{
		Node:      s.buildNodeView(node, true),
		TabOpened: true,
		Notice:    fmt.Sprintf("Opened %s pane", target.RepoName),
	}, nil
}

func (s *Server) listNodeSessions(ref, agentFilter, cwdFilter string) (SessionsResponse, error) {
	node, ok := s.Store.Get(ref)
	if !ok {
		return SessionsResponse{}, fmt.Errorf("worktree %q not found", ref)
	}
	s.mu.RLock()
	mp := s.mounts[node.ID]
	cfg := s.Config
	s.mu.RUnlock()

	mounted := mp != nil
	if mp != nil {
		applyMountedInfo(&node, mp.ReadyInfo(), cfg)
	}
	resp := SessionsResponse{
		NodeID:       node.ID,
		NodeName:     node.Name,
		Mounted:      mounted,
		ResumePolicy: cfg.EffectiveResumePolicy(),
	}
	if !mounted {
		return resp, nil
	}
	activeDirs := node.AllMountDirs()
	discoveredMap := sessions.DiscoverForMountDirs(s.SessionPaths, activeDirs)
	var discovered []store.AgentSession
	for _, d := range activeDirs {
		discovered = append(discovered, discoveredMap[d]...)
	}
	resp.Sessions = node.FilterHiddenSessions(sessions.MergeSessions(node.Sessions, discovered, activeDirs, agentFilter, cwdFilter))
	return resp, nil
}

func (s *Server) hideNodeSessions(ref string, req HideSessionsRequest) (HideSessionsResponse, error) {
	node, ok := s.Store.Get(ref)
	if !ok {
		return HideSessionsResponse{}, fmt.Errorf("worktree %q not found", ref)
	}
	var toHide []store.AgentSession
	if req.All {
		listed, err := s.listNodeSessions(node.ID, "", "")
		if err != nil {
			return HideSessionsResponse{}, err
		}
		toHide = append(toHide, listed.Sessions...)
	} else {
		sid := strings.TrimSpace(req.ID)
		agent := strings.ToLower(strings.TrimSpace(req.Agent))
		if sid == "" || agent == "" {
			return HideSessionsResponse{}, fmt.Errorf("session id and agent are required (or pass all=true)")
		}
		toHide = []store.AgentSession{{ID: sid, Agent: agent}}
	}
	_, hiddenCount, err := s.Store.HideSessions(node.ID, toHide)
	if err != nil {
		return HideSessionsResponse{}, err
	}
	refreshed, err := s.listNodeSessions(node.ID, "", "")
	if err != nil {
		return HideSessionsResponse{}, err
	}
	return HideSessionsResponse{
		Hidden:   hiddenCount,
		Sessions: refreshed.Sessions,
	}, nil
}

func (s *Server) recordNodeSession(ref string, req RecordSessionRequest) (store.AgentSession, error) {
	node, ok := s.Store.Get(ref)
	if !ok {
		return store.AgentSession{}, fmt.Errorf("worktree %q not found", ref)
	}
	s.mu.RLock()
	mp := s.mounts[node.ID]
	cfg := s.Config
	s.mu.RUnlock()
	if mp != nil {
		applyMountedInfo(&node, mp.ReadyInfo(), cfg)
	}

	mountDir := strings.TrimSpace(req.MountDir)
	if mountDir != "" {
		if matched, ok := sessions.MatchMountDirOrSubdir(mountDir, node.AllMountDirs()); ok {
			mountDir = matched
		} else {
			mountDir = filepath.Clean(mountDir)
		}
	} else {
		mountDir = node.MountDir
	}

	cleanTitle := sessions.CleanTitle(req.Title)
	sess := store.AgentSession{
		ID:            strings.TrimSpace(req.ID),
		Agent:         strings.ToLower(strings.TrimSpace(req.Agent)),
		Title:         cleanTitle,
		ExplicitTitle: cleanTitle != "",
		MountDir:      mountDir,
		UpdatedAt:     time.Now().UTC(),
		Source:        strings.TrimSpace(req.Source),
	}
	if sess.Source == "" {
		sess.Source = "recorded"
	}
	if _, err := s.Store.RecordSession(node.ID, sess); err != nil {
		return store.AgentSession{}, err
	}
	return sess, nil
}

func (s *Server) focusWorktree(ctx context.Context, ref string, req FocusWorktreeRequest) (ActionNodeResponse, error) {
	node, ok := s.Store.Get(ref)
	if !ok {
		return ActionNodeResponse{}, fmt.Errorf("worktree %q not found", ref)
	}
	if node.Archived {
		return ActionNodeResponse{}, fmt.Errorf("worktree %q is archived; unarchive it first", node.Name)
	}
	mt, err := s.ensureMounted(ctx, node)
	if err != nil {
		return ActionNodeResponse{}, fmt.Errorf("mount worktree: %w", err)
	}
	s.mu.RLock()
	cfg := s.Config
	s.mu.RUnlock()
	changed := applyMountedInfo(&node, mt, cfg)
	if changed || !node.AutoMount {
		node.AutoMount = true
		node, _ = s.Store.Upsert(node)
	}

	// Optional ResumeLast: pick the most recent resumable session on this mount.
	if req.ResumeLast && strings.TrimSpace(req.SessionID) == "" {
		if sessResp, sErr := s.listNodeSessions(node.ID, strings.TrimSpace(req.Agent), ""); sErr == nil && len(sessResp.Sessions) > 0 {
			chosen := sessResp.Sessions[0]
			if strings.TrimSpace(req.Agent) == "" && node.Preset != "" && node.Preset != "shell" {
				for _, cand := range sessResp.Sessions {
					if strings.EqualFold(cand.Agent, node.Preset) {
						chosen = cand
						break
					}
				}
			}
			req.SessionID = chosen.ID
			req.Agent = chosen.Agent
			req.MountDir = chosen.MountDir
		}
	}

	// Explicit session resume path.
	if sid := strings.TrimSpace(req.SessionID); sid != "" {
		agent := strings.ToLower(strings.TrimSpace(req.Agent))
		if agent == "" {
			agent = strings.ToLower(strings.TrimSpace(node.Preset))
		}
		resumeCmd, err := cfg.ResolveResumeCommand(agent, node.Preset, sid)
		if err != nil {
			return ActionNodeResponse{}, err
		}
		workDir := node.MountDir
		if md := strings.TrimSpace(req.MountDir); md != "" {
			if matched, ok := sessions.MatchMountDirOrSubdir(md, node.AllMountDirs()); ok {
				workDir = matched
			}
		}
		// Refresh session recency in store.
		if updatedNode, rErr := s.Store.RecordSession(node.ID, store.AgentSession{
			ID:        sid,
			Agent:     agent,
			MountDir:  workDir,
			UpdatedAt: time.Now().UTC(),
		}); rErr == nil {
			node = updatedNode
		}

		extraDirs := otherMountDirs(node.AllMountDirs(), workDir)
		resumeCmd = InjectExtraDirArgs(resumeCmd, extraDirs)

		tabOpen := s.isTabOpen(ctx, node.TabName)
		if drv := s.currentMux(); tabOpen && req.OpenPaneIfTabOpen && drv != nil {
			dirsFile := s.syncNodeDirsFile(node)
			env, _ := s.buildNodeEnv(node, cfg, dirsFile)
			env["WT_SESSION_ID"] = sid
			dataDir := s.Store.DataDir()
			paneName := agent
			if short := sid; len(short) > 8 {
				short = short[:8]
			}
			if paneName != "" {
				paneName = paneName + ":" + shortSessionToken(sid)
			} else {
				paneName = "resume"
			}
			if err := drv.OpenPane(ctx, mux.PaneSpec{
				NodeID:         node.ID,
				TabName:        node.TabName,
				TabID:          node.TabID,
				PaneName:       paneName,
				WorkDir:        workDir,
				Command:        resumeCmd,
				Env:            env,
				CDPathDirs:     mux.CDPathParents(node.AllMountDirs()),
				ShimDir:        store.ShimDir(dataDir),
				ShellInitDir:   store.ShellInitDir(dataDir),
				DeltaMuxBin:    daemonSelfBin(),
				ProjectNames:   node.RepoNames(),
				CurrentProject: filepath.Base(workDir),
			}); err != nil {
				if errors.Is(err, mux.ErrNoActiveSession) {
					return ActionNodeResponse{
						Node:      s.buildNodeView(node, false),
						TabOpened: false,
						Notice:    s.noActiveSessionNotice(),
					}, nil
				}
				return ActionNodeResponse{}, fmt.Errorf("open resume pane: %w", err)
			}
			return ActionNodeResponse{
				Node:      s.buildNodeView(node, true),
				TabOpened: true,
				Notice:    fmt.Sprintf("Resumed %s session %s in new pane", agent, shortSessionToken(sid)),
			}, nil
		}

		opened, updated, note := s.openNodeTabWithOptions(ctx, node, tabOpenOptions{
			OverrideCommand: resumeCmd,
			OverrideWorkDir: workDir,
			ExtraEnv:        map[string]string{"WT_SESSION_ID": sid},
		})
		if opened && note == "" {
			note = fmt.Sprintf("Resumed %s session %s", agent, shortSessionToken(sid))
		}
		return ActionNodeResponse{
			Node:      s.buildNodeView(updated, opened),
			TabOpened: opened,
			Notice:    note,
		}, nil
	}

	// Explicit new session path (skip in-tab resume prompt on this initial launch).
	if req.NewSession {
		tabOpen := s.isTabOpen(ctx, node.TabName)
		if drv := s.currentMux(); tabOpen && req.OpenPaneIfTabOpen && drv != nil {
			_, preset := cfg.ResolvePreset(node.RepoPath, node.Preset)
			cmdStr := InjectExtraDirArgs(preset.Command, node.ExtraMountDirs())
			dirsFile := s.syncNodeDirsFile(node)
			env, _ := s.buildNodeEnv(node, cfg, dirsFile)
			dataDir := s.Store.DataDir()
			paneName := node.Preset
			if paneName == "" {
				paneName = cfg.DefaultPreset
			}
			if paneName == "" {
				paneName = "session"
			}
			if err := drv.OpenPane(ctx, mux.PaneSpec{
				NodeID:           node.ID,
				TabName:          node.TabName,
				TabID:            node.TabID,
				PaneName:         paneName + ":new",
				WorkDir:          node.MountDir,
				Command:          cmdStr,
				Env:              env,
				CDPathDirs:       mux.CDPathParents(node.AllMountDirs()),
				ShimDir:          store.ShimDir(dataDir),
				ShellInitDir:     store.ShellInitDir(dataDir),
				DeltaMuxBin:      daemonSelfBin(),
				SkipResumePrompt: true,
				ProjectNames:     node.RepoNames(),
				CurrentProject:   node.RepoName,
			}); err != nil {
				if errors.Is(err, mux.ErrNoActiveSession) {
					return ActionNodeResponse{
						Node:      s.buildNodeView(node, false),
						TabOpened: false,
						Notice:    s.noActiveSessionNotice(),
					}, nil
				}
				return ActionNodeResponse{}, fmt.Errorf("open new session pane: %w", err)
			}
			return ActionNodeResponse{
				Node:      s.buildNodeView(node, true),
				TabOpened: true,
				Notice:    fmt.Sprintf("Started new %s session in new pane", paneName),
			}, nil
		}

		opened, updated, note := s.openNodeTabWithOptions(ctx, node, tabOpenOptions{
			IsFork:           node.ParentID != "" && node.HandoffFile != "",
			SkipResumePrompt: true,
		})
		return ActionNodeResponse{
			Node:      s.buildNodeView(updated, opened),
			TabOpened: opened,
			Notice:    note,
		}, nil
	}

	opened, updated, note := s.openNodeTab(ctx, node, node.ParentID != "" && node.HandoffFile != "")
	return ActionNodeResponse{
		Node:      s.buildNodeView(updated, opened),
		TabOpened: opened,
		Notice:    note,
	}, nil
}

func shortSessionToken(id string) string {
	id = strings.TrimSpace(id)
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func otherMountDirs(allDirs []string, currentDir string) []string {
	curClean := filepath.Clean(strings.TrimSpace(currentDir))
	curCanon := sessions.CanonicalDir(currentDir)
	out := make([]string, 0, len(allDirs))
	for _, d := range allDirs {
		dc := filepath.Clean(strings.TrimSpace(d))
		if dc == "" || dc == curClean {
			continue
		}
		if curCanon != "" && sessions.CanonicalDir(dc) == curCanon {
			continue
		}
		out = append(out, dc)
	}
	return out
}

func daemonSelfBin() string {
	if p, err := os.Executable(); err == nil && strings.TrimSpace(p) != "" {
		return p
	}
	return "delta-mux"
}

func (s *Server) diffWorktree(ctx context.Context, ref string) (DiffResponse, error) {
	node, ok := s.Store.Get(ref)
	if !ok {
		return DiffResponse{}, fmt.Errorf("worktree %q not found", ref)
	}

	// Child worktree -> preview Delta merge into parent worktree across all shared repos.
	if node.ParentID != "" {
		parent, pOK := s.Store.Get(node.ParentID)
		if pOK {
			pairs := s.matchParentChildWorktrees(ctx, node, parent)
			if len(pairs) == 1 {
				diffRes, err := s.Delta.WorktreeDiffMerge(ctx, pairs[0].childRef, pairs[0].parentRef)
				if err != nil {
					return DiffResponse{}, err
				}
				return DiffResponse{
					Mode:       "merge",
					ChildID:    node.ID,
					ChildName:  node.Name,
					ParentID:   parent.ID,
					ParentName: parent.Name,
					Files:      diffRes.Files,
					Conflicts:  diffRes.ConflictingPaths,
					Patch:      diffRes.Patch,
					RawDiff:    &diffRes,
				}, nil
			}
			if len(pairs) > 1 {
				var allFiles []delta.DiffFile
				var allConflicts []string
				var patchBuf strings.Builder
				for _, pair := range pairs {
					diffRes, err := s.Delta.WorktreeDiffMerge(ctx, pair.childRef, pair.parentRef)
					if err != nil {
						return DiffResponse{}, fmt.Errorf("diff %s: %w", pair.repoName, err)
					}
					for _, f := range diffRes.Files {
						f.Path = pair.repoName + "/" + f.Path
						if f.RenamedFrom != nil && *f.RenamedFrom != "" {
							rf := pair.repoName + "/" + *f.RenamedFrom
							f.RenamedFrom = &rf
						}
						allFiles = append(allFiles, f)
					}
					for _, c := range diffRes.ConflictingPaths {
						allConflicts = append(allConflicts, pair.repoName+"/"+c)
					}
					if p := strings.TrimSpace(diffRes.Patch); p != "" {
						if patchBuf.Len() > 0 {
							patchBuf.WriteString("\n\n")
						}
						fmt.Fprintf(&patchBuf, "# === Repository: %s ===\n%s", pair.repoName, p)
					}
				}
				return DiffResponse{
					Mode:       "merge",
					ChildID:    node.ID,
					ChildName:  node.Name,
					ParentID:   parent.ID,
					ParentName: parent.Name,
					Files:      allFiles,
					Conflicts:  allConflicts,
					Patch:      strings.TrimSpace(patchBuf.String()),
				}, nil
			}
		}
	}

	// Root worktree (or no parent ref) -> local git diff across all mounted directories.
	mt, err := s.ensureMounted(ctx, node)
	if err != nil {
		return DiffResponse{}, err
	}
	s.mu.RLock()
	cfg := s.Config
	s.mu.RUnlock()
	if applyMountedInfo(&node, mt, cfg) {
		node, _ = s.Store.Upsert(node)
	}

	attached := node.EffectiveWorktrees()
	var mounted []store.AttachedWorktree
	for _, wt := range attached {
		if wt.MountDir != "" {
			mounted = append(mounted, wt)
		}
	}
	if len(mounted) == 0 && node.MountDir != "" {
		mounted = []store.AttachedWorktree{{RepoName: node.RepoName, MountDir: node.MountDir}}
	}

	var patch strings.Builder
	for _, wt := range mounted {
		statusOut := runGitOutput(ctx, wt.MountDir, "--no-optional-locks", "status", "--short")
		diffOut := runGitOutput(ctx, wt.MountDir, "--no-optional-locks", "diff")
		if len(mounted) > 1 {
			if statusOut == "" && diffOut == "" {
				continue
			}
			if patch.Len() > 0 {
				patch.WriteString("\n\n")
			}
			fmt.Fprintf(&patch, "# === Repository: %s (%s) ===\n", wt.RepoName, wt.MountDir)
		}
		if statusOut != "" {
			patch.WriteString("# git status --short\n")
			patch.WriteString(statusOut)
			patch.WriteString("\n\n")
		}
		patch.WriteString(diffOut)
	}
	return DiffResponse{
		Mode:      "local",
		ChildID:   node.ID,
		ChildName: node.Name,
		Patch:     strings.TrimSpace(patch.String()),
	}, nil
}

type mergePairPlan struct {
	pair    worktreeRefPair
	preDiff delta.WorktreeDiffResult
	changed bool
}

func (s *Server) mergeWorktree(ctx context.Context, ref string) (MergeResponse, error) {
	mergeStart := time.Now()
	child, ok := s.Store.Get(ref)
	if !ok {
		return MergeResponse{}, fmt.Errorf("worktree %q not found", ref)
	}
	if child.ParentID == "" {
		return MergeResponse{}, fmt.Errorf("worktree %q is a root worktree and has no parent to merge into", child.Name)
	}
	parent, ok := s.Store.Get(child.ParentID)
	if !ok {
		return MergeResponse{}, fmt.Errorf("parent worktree %q not found", child.ParentID)
	}

	// Ensure parent is mounted so merged edits and conflict markers materialize directly in parent's checkouts.
	mt, err := s.ensureMounted(ctx, parent)
	if err != nil {
		return MergeResponse{}, fmt.Errorf("mount parent worktree %q: %w", parent.Name, err)
	}
	s.mu.RLock()
	cfg := s.Config
	s.mu.RUnlock()
	if applyMountedInfo(&parent, mt, cfg) {
		parent, _ = s.Store.Upsert(parent)
	}
	parentDir := parent.MountDir

	pairs := s.matchParentChildWorktrees(ctx, child, parent)
	if len(pairs) == 0 {
		return MergeResponse{}, fmt.Errorf("cannot merge %q into %q: no matching attached repositories found%s", child.Name, parent.Name, formatChildMountHint(child))
	}

	// Pre-flight check: verify shared lineage and capture pre-merge diff/destination versions per repo.
	plans := make([]mergePairPlan, 0, len(pairs))
	anyChanges := false
	totalPreFiles := 0
	for _, pair := range pairs {
		preDiff, dErr := s.Delta.WorktreeDiffMerge(ctx, pair.childRef, pair.parentRef)
		if dErr != nil {
			if isNoCommonLineageErr(dErr) {
				return MergeResponse{}, fmt.Errorf("cannot merge %s into %q: Delta timelines have no common lineage (nothing was merged; %v)%s", pair.repoName, parent.Name, dErr, formatChildMountHint(child))
			}
			return MergeResponse{}, fmt.Errorf("pre-merge check failed for %s (nothing was merged): %w%s", pair.repoName, dErr, formatChildMountHint(child))
		}
		changed := hasDiffChanges(preDiff)
		if changed {
			anyChanges = true
		}
		totalPreFiles += len(preDiff.Files)
		plans = append(plans, mergePairPlan{
			pair:    pair,
			preDiff: preDiff,
			changed: changed,
		})
	}

	res, err := s.Delta.ThreadMerge(ctx, child.ThreadID, parent.ThreadID)
	if err != nil {
		return MergeResponse{}, fmt.Errorf("delta thread merge: %w", err)
	}

	conflictSet := map[string]struct{}{}
	addResultConflicts(res, "", false, conflictSet)
	collectParentGitConflicts(ctx, parent, conflictSet)

	// Verify `delta thread merge` actually applied changes; Delta can exit 0 while silently
	// skipping repositories whose parent attachment was replaced. Fall back to `delta worktree merge`
	// when needed, and fail loudly if the destination still shows no progress.
	multiRepo := len(plans) > 1
	fallbackCount := 0
	if anyChanges {
		var skippedRepos []string
		for _, pl := range plans {
			if !pl.changed {
				continue
			}
			if repoHasConflict(pl.pair.repoName, pl.preDiff, conflictSet, multiRepo) {
				continue
			}
			postDiff, pErr := s.Delta.WorktreeDiffMerge(ctx, pl.pair.childRef, pl.pair.parentRef)
			if pErr != nil {
				return MergeResponse{}, fmt.Errorf("post-merge verification failed for %s: %w%s", pl.pair.repoName, pErr, formatChildMountHint(child))
			}
			if !diffLooksUnchanged(pl.preDiff, postDiff) {
				continue
			}

			log.Printf("merge %s (%s) -> %s: thread merge skipped %s (destination_version unchanged); falling back to worktree merge", child.ID, child.Name, parent.ID, pl.pair.repoName)
			wmRes, wmErr := s.Delta.WorktreeMerge(ctx, pl.pair.childRef, pl.pair.parentRef)
			if wmErr != nil {
				return MergeResponse{}, fmt.Errorf("delta thread merge silently skipped %s and direct worktree merge failed: %w%s", pl.pair.repoName, wmErr, formatChildMountHint(child))
			}
			fallbackCount++
			addResultConflicts(wmRes, pl.pair.repoName, multiRepo, conflictSet)
			collectParentGitConflicts(ctx, parent, conflictSet)

			if repoHasConflict(pl.pair.repoName, pl.preDiff, conflictSet, multiRepo) {
				continue
			}
			verifyDiff, vErr := s.Delta.WorktreeDiffMerge(ctx, pl.pair.childRef, pl.pair.parentRef)
			if vErr != nil {
				return MergeResponse{}, fmt.Errorf("post-fallback merge verification failed for %s: %w%s", pl.pair.repoName, vErr, formatChildMountHint(child))
			}
			if diffLooksUnchanged(pl.preDiff, verifyDiff) {
				skippedRepos = append(skippedRepos, pl.pair.repoName)
			}
		}
		if len(skippedRepos) > 0 {
			return MergeResponse{}, fmt.Errorf("merge did not apply changes for %s into %q (parent timeline unchanged; Delta silently skipped merge)%s", strings.Join(skippedRepos, ", "), parent.Name, formatChildMountHint(child))
		}
	}

	conflicts := make([]string, 0, len(conflictSet))
	for p := range conflictSet {
		conflicts = append(conflicts, p)
	}
	sort.Strings(conflicts)

	resp := MergeResponse{
		Merged:         true,
		ChildID:        child.ID,
		ChildName:      child.Name,
		ParentID:       parent.ID,
		ParentName:     parent.Name,
		ParentMountDir: parentDir,
		ParentTabName:  parent.TabName,
		Conflicts:      conflicts,
	}
	switch {
	case len(conflicts) > 0:
		resp.ConflictPrompt = handoff.BuildConflictPrompt(child, parent, conflicts)
		resp.Notice = fmt.Sprintf("Merged with %d conflict(s) written into %s", len(conflicts), parent.Name)
	case !anyChanges:
		resp.Notice = fmt.Sprintf("Already up to date — no changes to merge from %s into %s", child.Name, parent.Name)
	case fallbackCount > 0:
		resp.Notice = fmt.Sprintf("Cleanly merged %s into %s (via direct worktree merge fallback)", child.Name, parent.Name)
	default:
		resp.Notice = fmt.Sprintf("Cleanly merged %s into %s", child.Name, parent.Name)
	}
	if (anyChanges || len(conflicts) > 0) && child.ThreadID != "" && parent.ThreadID != "" {
		var mergedFiles []string
		seenFiles := map[string]struct{}{}
		for _, pl := range plans {
			for _, f := range pl.preDiff.Files {
				p := strings.TrimSpace(f.Path)
				if p == "" {
					continue
				}
				if multiRepo && pl.pair.repoName != "" {
					p = pl.pair.repoName + "/" + p
				}
				if _, ok := seenFiles[p]; !ok {
					seenFiles[p] = struct{}{}
					mergedFiles = append(mergedFiles, p)
				}
			}
		}
		sort.Strings(mergedFiles)
		msg := handoff.BuildMergeMessage(child, parent, mergedFiles, conflicts)
		sendCtx, sendCancel := context.WithTimeout(ctx, 10*time.Second)
		if _, sendErr := s.Delta.ThreadSend(sendCtx, child.ThreadID, parent.ThreadID, msg); sendErr != nil {
			log.Printf("merge %s (%s) -> %s: notify parent thread failed (non-fatal): %v", child.ID, child.Name, parent.ID, sendErr)
		}
		sendCancel()
	}
	log.Printf("merge %s (%s) -> %s (%s): repos=%d pre_files=%d conflicts=%d fallback=%d elapsed=%s",
		child.ID, child.Name, parent.ID, parent.Name, len(plans), totalPreFiles, len(conflicts), fallbackCount, time.Since(mergeStart).Round(time.Millisecond))
	return resp, nil
}

func hasDiffChanges(d delta.WorktreeDiffResult) bool {
	return len(d.Files) > 0 || strings.TrimSpace(d.Patch) != "" || len(d.ConflictingPaths) > 0
}

func diffLooksUnchanged(pre, post delta.WorktreeDiffResult) bool {
	if !hasDiffChanges(post) {
		return false
	}
	preVer := strings.TrimSpace(pre.DestinationVersion)
	postVer := strings.TrimSpace(post.DestinationVersion)
	if preVer != "" && postVer != "" {
		return preVer == postVer
	}
	if strings.TrimSpace(pre.Patch) != strings.TrimSpace(post.Patch) || len(pre.Files) != len(post.Files) {
		return false
	}
	for i := range pre.Files {
		if pre.Files[i].Path != post.Files[i].Path || pre.Files[i].Status != post.Files[i].Status {
			return false
		}
	}
	return true
}

func repoHasConflict(repoName string, preDiff delta.WorktreeDiffResult, conflictSet map[string]struct{}, multiRepo bool) bool {
	if len(conflictSet) == 0 {
		return false
	}
	if !multiRepo {
		return true
	}
	prefix := strings.ToLower(strings.TrimSpace(repoName)) + "/"
	if prefix != "/" {
		for c := range conflictSet {
			if strings.HasPrefix(strings.ToLower(c), prefix) {
				return true
			}
		}
	}
	for _, cp := range preDiff.ConflictingPaths {
		if _, ok := conflictSet[cp]; ok {
			return true
		}
	}
	return false
}

func addResultConflicts(res delta.GenericResult, repoName string, multiRepo bool, conflictSet map[string]struct{}) {
	for _, key := range []string{"conflicting_paths", "conflicts"} {
		for _, p := range extractStringList(res, key) {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if multiRepo && repoName != "" && !strings.HasPrefix(p, repoName+"/") {
				conflictSet[repoName+"/"+p] = struct{}{}
			} else {
				conflictSet[p] = struct{}{}
			}
		}
	}
}

func collectParentGitConflicts(ctx context.Context, parent store.WorktreeNode, conflictSet map[string]struct{}) {
	parentWTs := parent.EffectiveWorktrees()
	multiParent := len(parentWTs) > 1
	for _, wt := range parentWTs {
		if wt.MountDir == "" {
			continue
		}
		unmerged := runGitOutput(ctx, wt.MountDir, "--no-optional-locks", "diff", "--name-only", "--diff-filter=U")
		for _, line := range strings.Split(unmerged, "\n") {
			if p := strings.TrimSpace(line); p != "" {
				if multiParent && wt.RepoName != "" {
					conflictSet[wt.RepoName+"/"+p] = struct{}{}
				} else {
					conflictSet[p] = struct{}{}
				}
			}
		}
	}
}

func formatChildMountHint(child store.WorktreeNode) string {
	seen := make(map[string]bool)
	var dirs []string
	for _, wt := range child.EffectiveWorktrees() {
		d := strings.TrimSpace(wt.MountDir)
		if d != "" && !seen[d] {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	if len(dirs) == 0 {
		if d := strings.TrimSpace(child.MountDir); d != "" {
			dirs = append(dirs, d)
		}
	}
	if len(dirs) == 0 {
		return ""
	}
	return fmt.Sprintf(" (child checkout: %s)", strings.Join(dirs, ", "))
}

func isNoCommonLineageErr(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "no common lineage")
}

func (s *Server) unmountWorktree(ctx context.Context, ref string) (ActionNodeResponse, error) {
	node, ok := s.Store.Get(ref)
	if !ok {
		return ActionNodeResponse{}, fmt.Errorf("worktree %q not found", ref)
	}
	if drv := s.currentMux(); drv != nil && (node.TabName != "" || node.TabID != "") {
		_ = drv.CloseTab(ctx, mux.TabHandle{Name: node.TabName, ID: node.TabID})
	}
	s.stopMount(node.ID)

	node.AutoMount = false
	node.TabID = ""
	updated, err := s.Store.Upsert(node)
	if err != nil {
		return ActionNodeResponse{}, err
	}
	return ActionNodeResponse{
		Node: s.buildNodeView(updated, false),
	}, nil
}

// collectLocalDescendants returns all unarchived descendant nodes of rootID in post-order
// (deepest descendants first), traversing through archived intermediates as well.
func collectLocalDescendants(allNodes []store.WorktreeNode, rootID string) []store.WorktreeNode {
	childrenByParent := make(map[string][]store.WorktreeNode)
	for _, n := range allNodes {
		if n.ParentID != "" {
			childrenByParent[n.ParentID] = append(childrenByParent[n.ParentID], n)
		}
	}
	visited := map[string]bool{rootID: true}
	var out []store.WorktreeNode
	var walk func(parentID string)
	walk = func(parentID string) {
		for _, ch := range childrenByParent[parentID] {
			if visited[ch.ID] {
				continue
			}
			visited[ch.ID] = true
			walk(ch.ID)
			if !ch.Archived {
				out = append(out, ch)
			}
		}
	}
	walk(rootID)
	return out
}

// collectDeltaDescendantThreads returns descendant entries of rootThreadID from a ThreadTreeResult
// in post-order (deepest descendants first), traversing strictly downward via ParentID.
func collectDeltaDescendantThreads(tree delta.ThreadTreeResult, rootThreadID string) []delta.ThreadTreeEntry {
	if rootThreadID == "" || len(tree.Threads) == 0 {
		return nil
	}
	childrenByParent := make(map[string][]delta.ThreadTreeEntry)
	for _, entry := range tree.Threads {
		if entry.ID == "" || entry.ParentID == "" {
			continue
		}
		childrenByParent[entry.ParentID] = append(childrenByParent[entry.ParentID], entry)
	}
	visited := map[string]bool{rootThreadID: true}
	var out []delta.ThreadTreeEntry
	var walk func(parentTID string)
	walk = func(parentTID string) {
		for _, ch := range childrenByParent[parentTID] {
			if visited[ch.ID] {
				continue
			}
			visited[ch.ID] = true
			walk(ch.ID)
			out = append(out, ch)
		}
	}
	walk(rootThreadID)
	return out
}

func (s *Server) archiveWorktree(ctx context.Context, ref string) (ActionNodeResponse, error) {
	node, ok := s.Store.Get(ref)
	if !ok {
		return ActionNodeResponse{}, fmt.Errorf("worktree %q not found", ref)
	}

	allNodes := s.Store.List(true)
	byThreadID := make(map[string]store.WorktreeNode, len(allNodes))
	for _, n := range allNodes {
		if n.ThreadID != "" {
			if prev, exists := byThreadID[n.ThreadID]; !exists || (prev.Archived && !n.Archived) {
				byThreadID[n.ThreadID] = n
			}
		}
	}

	localDescendants := collectLocalDescendants(allNodes, node.ID)
	seenNodeIDs := map[string]bool{node.ID: true}
	seenThreadIDs := map[string]bool{}
	if node.ThreadID != "" {
		seenThreadIDs[node.ThreadID] = true
	}
	for _, d := range localDescendants {
		seenNodeIDs[d.ID] = true
		if d.ThreadID != "" {
			seenThreadIDs[d.ThreadID] = true
		}
	}

	var remoteSubthreadIDs []string
	if s.Delta != nil && node.ThreadID != "" {
		treeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		tree, err := s.Delta.ThreadTreeAll(treeCtx, node.ThreadID)
		cancel()
		if err == nil {
			for _, entry := range collectDeltaDescendantThreads(tree, node.ThreadID) {
				if localNode, exists := byThreadID[entry.ID]; exists {
					if !seenNodeIDs[localNode.ID] {
						// Include any unvisited local descendants beneath this node first.
						for _, sub := range collectLocalDescendants(allNodes, localNode.ID) {
							if !seenNodeIDs[sub.ID] {
								seenNodeIDs[sub.ID] = true
								if sub.ThreadID != "" {
									seenThreadIDs[sub.ThreadID] = true
								}
								localDescendants = append(localDescendants, sub)
							}
						}
						seenNodeIDs[localNode.ID] = true
						if !localNode.Archived {
							seenThreadIDs[entry.ID] = true
							localDescendants = append(localDescendants, localNode)
							continue
						}
					}
					// If already archived locally but still unarchived in Delta, archive on Delta too.
					if localNode.Archived && !entry.Archived && !seenThreadIDs[entry.ID] {
						seenThreadIDs[entry.ID] = true
						remoteSubthreadIDs = append(remoteSubthreadIDs, entry.ID)
					}
					continue
				}
				if !entry.Archived && !seenThreadIDs[entry.ID] {
					seenThreadIDs[entry.ID] = true
					remoteSubthreadIDs = append(remoteSubthreadIDs, entry.ID)
				}
			}
		}
	}

	nodesToArchive := make([]store.WorktreeNode, 0, len(localDescendants)+1)
	nodesToArchive = append(nodesToArchive, localDescendants...)
	nodesToArchive = append(nodesToArchive, node)

	// 1. Close open multiplexer tabs/workspaces sequentially.
	if drv := s.currentMux(); drv != nil {
		for _, n := range nodesToArchive {
			if n.TabName != "" || n.TabID != "" {
				_ = drv.CloseTab(ctx, mux.TabHandle{Name: n.TabName, ID: n.TabID})
			}
		}
	}

	// 2. Gracefully stop mounts in parallel so pending edits flush before archiving,
	// and remove per-node .dirs files.
	dataDir := s.Store.DataDir()
	var stopWG sync.WaitGroup
	for _, n := range nodesToArchive {
		stopWG.Add(1)
		go func(nodeID string) {
			defer stopWG.Done()
			s.stopMount(nodeID)
			_ = os.Remove(store.NodeDirsFile(dataDir, nodeID))
		}(n.ID)
	}
	stopWG.Wait()

	// 3. Archive Delta threads and persist archived state (descendants deepest-first, then target).
	var notices []string
	archivedChildren := make([]NodeView, 0, len(localDescendants))
	for _, child := range localDescendants {
		if s.Delta != nil && child.ThreadID != "" {
			if _, err := s.Delta.ThreadArchive(ctx, child.ThreadID); err != nil {
				notices = append(notices, fmt.Sprintf("%s: %v", child.Name, err))
			}
		}
		child.AutoMount = false
		child.Archived = true
		child.TabID = ""
		updatedChild, err := s.Store.Upsert(child)
		if err != nil {
			return ActionNodeResponse{}, err
		}
		archivedChildren = append(archivedChildren, s.buildNodeView(updatedChild, false))
	}

	archivedSubthreads := make([]string, 0, len(remoteSubthreadIDs))
	if s.Delta != nil {
		for _, tid := range remoteSubthreadIDs {
			if _, err := s.Delta.ThreadArchive(ctx, tid); err != nil {
				notices = append(notices, fmt.Sprintf("%s: %v", tid, err))
				continue
			}
			archivedSubthreads = append(archivedSubthreads, tid)
		}
	}

	if s.Delta != nil && node.ThreadID != "" {
		if _, err := s.Delta.ThreadArchive(ctx, node.ThreadID); err != nil {
			if len(localDescendants) == 0 && len(remoteSubthreadIDs) == 0 {
				notices = append(notices, err.Error())
			} else {
				notices = append(notices, fmt.Sprintf("%s: %v", node.Name, err))
			}
		}
	}
	node.AutoMount = false
	node.Archived = true
	node.TabID = ""
	updated, err := s.Store.Upsert(node)
	if err != nil {
		return ActionNodeResponse{}, err
	}

	var notice string
	if len(notices) > 0 {
		notice = "unmounted locally; delta thread archive note: " + strings.Join(notices, "; ")
	}
	return ActionNodeResponse{
		Node:                 s.buildNodeView(updated, false),
		ArchivedChildren:     archivedChildren,
		ArchivedSubthreadIDs: archivedSubthreads,
		Notice:               notice,
	}, nil
}


func (s *Server) unarchiveWorktree(ctx context.Context, ref string) (ActionNodeResponse, error) {
	node, ok := s.Store.Get(ref)
	if !ok {
		return ActionNodeResponse{}, fmt.Errorf("worktree %q not found", ref)
	}
	if node.ThreadID != "" {
		_, _ = s.Delta.ThreadUnarchive(ctx, node.ThreadID)
	}
	node.Archived = false
	node.AutoMount = true
	updated, err := s.Store.Upsert(node)
	if err != nil {
		return ActionNodeResponse{}, err
	}
	if mt, err := s.ensureMounted(ctx, updated); err == nil {
		s.mu.RLock()
		cfg := s.Config
		s.mu.RUnlock()
		if applyMountedInfo(&updated, mt, cfg) {
			updated, _ = s.Store.Upsert(updated)
		}
	}
	return ActionNodeResponse{Node: s.buildNodeView(updated, false)}, nil
}

func (s *Server) adoptThread(ctx context.Context, req AdoptRequest) (ActionNodeResponse, error) {
	threadID := strings.TrimSpace(req.ThreadID)
	if threadID == "" {
		return ActionNodeResponse{}, fmt.Errorf("thread_id is required")
	}
	if existing, ok := s.Store.Get(threadID); ok {
		return s.focusWorktree(ctx, existing.ID, FocusWorktreeRequest{})
	}

	wl, err := s.Delta.WorktreeList(ctx, threadID)
	if err != nil {
		return ActionNodeResponse{}, fmt.Errorf("list thread worktrees: %w", err)
	}
	if len(wl.Worktrees) == 0 {
		return ActionNodeResponse{}, fmt.Errorf("thread %q has no attached Delta worktrees", threadID)
	}

	s.mu.RLock()
	cfg := s.Config
	s.mu.RUnlock()

	attached := buildAttachedFromList(wl.Worktrees, nil, cfg)
	repoName := attached[0].RepoName
	if repoName == "" {
		repoName = "worktree"
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = repoName + "-" + shortSuffix(threadID)
	}

	presetName, _ := cfg.ResolvePreset(attached[0].RepoPath, req.Preset)

	nodeID := store.NewNodeID()
	node := store.WorktreeNode{
		ID:          nodeID,
		Name:        name,
		RepoName:    repoName,
		RepoPath:    attached[0].RepoPath,
		Tag:         strings.TrimSpace(req.Tag),
		ThreadID:    threadID,
		WorktreeRef: attached[0].WorktreeRef,
		Worktrees:   attached,
		OwnerID:     "delta-mux-" + nodeID,
		TabName:     uniqueTabName(s.Store, repoName, name),
		Preset:      presetName,
		Source:      "local",
		AutoMount:   true,
	}
	node.SyncPrimaryFromWorktrees()
	node, err = s.Store.Upsert(node)
	if err != nil {
		return ActionNodeResponse{}, err
	}
	mt, err := s.ensureMounted(ctx, node)
	if err != nil {
		return ActionNodeResponse{}, err
	}
	applyMountedInfo(&node, mt, cfg)
	node, _ = s.Store.Upsert(node)

	tabOpened := false
	notice := ""
	if req.OpenTab {
		opened, updated, note := s.openNodeTab(ctx, node, false)
		tabOpened = opened
		node = updated
		notice = note
	}
	return ActionNodeResponse{
		Node:      s.buildNodeView(node, tabOpened),
		TabOpened: tabOpened,
		Notice:    notice,
	}, nil
}

func (s *Server) isMounted(nodeID string) bool {
	s.mu.RLock()
	_, ok := s.mounts[nodeID]
	s.mu.RUnlock()
	return ok
}

func (s *Server) isTabOpen(ctx context.Context, tabName string) bool {
	drv := s.currentMux()
	if drv == nil || tabName == "" {
		return false
	}
	tabCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	tabs, err := drv.ListTabs(tabCtx)
	if err != nil {
		return false
	}
	for _, t := range tabs {
		if t == tabName {
			return true
		}
	}
	return false
}

func (s *Server) ensureMounted(ctx context.Context, node store.WorktreeNode) (delta.MountedThread, error) {
	if err := ctx.Err(); err != nil {
		return delta.MountedThread{}, err
	}

	s.mu.Lock()
	if mp, ok := s.mounts[node.ID]; ok {
		info := mp.ReadyInfo()
		s.mu.Unlock()
		return info, nil
	}
	if inf, ok := s.mounting[node.ID]; ok {
		s.mu.Unlock()
		select {
		case <-inf.done:
			return inf.info, inf.err
		case <-ctx.Done():
			return delta.MountedThread{}, ctx.Err()
		}
	}

	owner := node.OwnerID
	if owner == "" {
		owner = "delta-mux-" + node.ID
	}
	baseCtx := s.daemonBaseContext()
	mountCtx, cancel := context.WithTimeout(baseCtx, mountReadyTimeout)
	inf := &inflightMount{
		done:   make(chan struct{}),
		cancel: cancel,
	}
	s.mounting[node.ID] = inf
	s.mu.Unlock()

	go func(n store.WorktreeNode, ownerID string, flight *inflightMount, mCtx context.Context, mCancel context.CancelFunc) {
		mountStart := time.Now()
		defer close(flight.done)
		defer mCancel()

		mp, err := s.Delta.StartThreadMount(mCtx, n.ThreadID, ownerID, false)
		elapsed := time.Since(mountStart).Round(time.Millisecond)
		if err != nil {
			log.Printf("mount %s (%s): failed after %s: %v", n.ID, n.Name, elapsed, err)
			s.mu.Lock()
			if s.mounting[n.ID] == flight {
				delete(s.mounting, n.ID)
				s.mountErrs[n.ID] = err.Error()
			}
			s.mu.Unlock()
			flight.err = err
			return
		}

		s.mu.Lock()
		if s.mounting[n.ID] != flight {
			s.mu.Unlock()
			go func() { _ = mp.Stop(2 * time.Second) }()
			flight.err = context.Canceled
			return
		}
		delete(s.mounting, n.ID)
		s.mounts[n.ID] = mp
		delete(s.mountErrs, n.ID)
		info := mp.ReadyInfo()
		s.mu.Unlock()

		log.Printf("mount %s (%s): ready with %d worktree(s) in %s", n.ID, n.Name, len(info.Worktrees), elapsed)
		flight.info = info

		go func(id string, proc *delta.MountProcess) {
			exitErr := <-proc.Done()
			s.mu.Lock()
			if cur, ok := s.mounts[id]; ok && cur == proc {
				delete(s.mounts, id)
				if exitErr != nil {
					s.mountErrs[id] = exitErr.Error()
				}
			}
			s.mu.Unlock()
		}(n.ID, mp)
	}(node, owner, inf, mountCtx, cancel)

	select {
	case <-inf.done:
		return inf.info, inf.err
	case <-ctx.Done():
		return delta.MountedThread{}, ctx.Err()
	}
}

func (s *Server) stopMount(nodeID string) {
	s.mu.Lock()
	mp := s.mounts[nodeID]
	delete(s.mounts, nodeID)
	delete(s.mountErrs, nodeID)
	var cancelMount context.CancelFunc
	if inf, ok := s.mounting[nodeID]; ok {
		cancelMount = inf.cancel
		delete(s.mounting, nodeID)
	}
	s.mu.Unlock()
	if cancelMount != nil {
		cancelMount()
	}
	if mp != nil {
		_ = mp.Stop(10 * time.Second)
	}
}

func (s *Server) syncNodeDirsFile(node store.WorktreeNode) string {
	dataDir := s.Store.DataDir()
	path := store.NodeDirsFile(dataDir, node.ID)
	if err := os.MkdirAll(store.NodeEnvDir(dataDir), 0o755); err != nil {
		return path
	}
	dirs := node.AllMountDirs()
	var content string
	if len(dirs) > 0 {
		content = strings.Join(dirs, "\n") + "\n"
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o644); err == nil {
		if err := os.Rename(tmp, path); err == nil {
			return path
		}
		_ = os.Remove(tmp)
	}
	_ = os.WriteFile(path, []byte(content), 0o644)
	return path
}

func (s *Server) buildNodeEnv(node store.WorktreeNode, cfg config.Config, dirsFile string) (map[string]string, string) {
	_, preset := cfg.ResolvePreset(node.RepoPath, node.Preset)
	allDirs := node.AllMountDirs()
	extraDirs := node.ExtraMountDirs()
	repoNames := node.RepoNames()
	addDirArgs := buildAddDirArgs(extraDirs)

	env := map[string]string{
		"WT_DIR":                  node.MountDir,
		"WT_DIRS":                 strings.Join(allDirs, ":"),
		"WT_EXTRA_DIRS":           strings.Join(extraDirs, ":"),
		"WT_REPOS":                strings.Join(repoNames, ","),
		"WT_ADD_DIR_ARGS":         addDirArgs,
		"WT_THREAD_ID":            node.ThreadID,
		"WT_WORKTREE_REF":         node.WorktreeRef,
		"WT_REPO":                 node.RepoName,
		"WT_NAME":                 node.Name,
		"WT_TAG":                  node.Tag,
		"DELTA_MUX_NODE_ID":       node.ID,
		"DELTA_MUX_MANAGED_MOUNT": "1",
		"DELTA_MUX_DIRS_FILE":     dirsFile,
	}
	if node.ParentID != "" {
		if parent, ok := s.Store.Get(node.ParentID); ok {
			env["WT_PARENT_THREAD_ID"] = parent.ThreadID
			env["WT_PARENT_DIR"] = parent.MountDir
		}
	}
	if node.HandoffFile != "" {
		env["WT_HANDOFF_FILE"] = node.HandoffFile
	}
	var setupParts []string
	if rc, ok := cfg.RepoForPath(node.RepoPath); ok {
		if sc := strings.TrimSpace(rc.SetupCommand); sc != "" {
			setupParts = append(setupParts, sc)
		}
		for k, v := range rc.Env {
			env[k] = v
		}
	}
	for i, wt := range node.EffectiveWorktrees() {
		if i == 0 || wt.RepoPath == "" || wt.MountDir == "" {
			continue
		}
		if rc, ok := cfg.RepoForPath(wt.RepoPath); ok {
			if sc := strings.TrimSpace(rc.SetupCommand); sc != "" {
				setupParts = append(setupParts, fmt.Sprintf("(cd %s && %s)", shellSingleQuote(wt.MountDir), sc))
			}
		}
	}
	for k, v := range preset.Env {
		env[k] = v
	}
	return env, strings.Join(setupParts, "\n")
}

type tabOpenOptions struct {
	IsFork           bool
	OverrideCommand  string
	OverrideWorkDir  string
	SkipResumePrompt bool
	ExtraEnv         map[string]string
}

func (s *Server) openNodeTab(ctx context.Context, node store.WorktreeNode, isFork bool) (bool, store.WorktreeNode, string) {
	return s.openNodeTabWithOptions(ctx, node, tabOpenOptions{IsFork: isFork})
}

func (s *Server) openNodeTabWithOptions(ctx context.Context, node store.WorktreeNode, opts tabOpenOptions) (bool, store.WorktreeNode, string) {
	drv := s.currentMux()
	if drv == nil {
		return false, node, ""
	}
	s.mu.RLock()
	cfg := s.Config
	s.mu.RUnlock()

	_, preset := cfg.ResolvePreset(node.RepoPath, node.Preset)
	workDir := node.MountDir
	if strings.TrimSpace(opts.OverrideWorkDir) != "" {
		workDir = strings.TrimSpace(opts.OverrideWorkDir)
	}

	allDirs := node.AllMountDirs()
	extraDirs := otherMountDirs(allDirs, workDir)
	repoNames := node.RepoNames()

	cmdStr := preset.Command
	if opts.IsFork && strings.TrimSpace(preset.ForkCommand) != "" && node.HandoffFile != "" {
		cmdStr = preset.ForkCommand
	}
	if strings.TrimSpace(opts.OverrideCommand) != "" {
		cmdStr = opts.OverrideCommand
	} else {
		cmdStr = InjectExtraDirArgs(cmdStr, extraDirs)
	}

	dirsFile := s.syncNodeDirsFile(node)
	env, setupCmd := s.buildNodeEnv(node, cfg, dirsFile)
	for k, v := range opts.ExtraEnv {
		env[k] = v
	}
	dataDir := s.Store.DataDir()

	currentProj := node.RepoName
	if workDir != "" && workDir != node.MountDir {
		currentProj = filepath.Base(workDir)
	}

	handle, err := drv.EnsureTab(ctx, mux.TabSpec{
		NodeID:           node.ID,
		TabName:          node.TabName,
		TabID:            node.TabID,
		WorkDir:          workDir,
		Command:          cmdStr,
		SetupCommand:     setupCmd,
		Env:              env,
		CDPathDirs:       mux.CDPathParents(allDirs),
		ShimDir:          store.ShimDir(dataDir),
		ShellInitDir:     store.ShellInitDir(dataDir),
		DeltaMuxBin:      daemonSelfBin(),
		SkipResumePrompt: opts.SkipResumePrompt,
		ProjectNames:     repoNames,
		CurrentProject:   currentProj,
	})
	if err != nil {
		if errors.Is(err, mux.ErrNoActiveSession) {
			return false, node, s.noActiveSessionNotice()
		}
		return false, node, fmt.Sprintf("tab open warning: %v", err)
	}
	if handle.ID != "" && handle.ID != node.TabID {
		node.TabID = handle.ID
		if saved, uErr := s.Store.Upsert(node); uErr == nil {
			node = saved
		}
	}
	return true, node, ""
}

func (s *Server) buildNodeView(node store.WorktreeNode, tabOpen bool) NodeView {
	s.mu.RLock()
	mp := s.mounts[node.ID]
	mountErr := s.mountErrs[node.ID]
	cfg := s.Config
	s.mu.RUnlock()

	view := NodeView{
		Node:       node,
		Mounted:    mp != nil,
		MountError: mountErr,
		TabOpen:    tabOpen,
	}
	if mp != nil {
		view.MountPID = mp.PID()
		applyMountedInfo(&view.Node, mp.ReadyInfo(), cfg)
	}
	return view
}

func (s *Server) resolveWorktreeRef(ctx context.Context, node store.WorktreeNode) string {
	if node.WorktreeRef != "" {
		return node.WorktreeRef
	}
	if wl, err := s.Delta.WorktreeList(ctx, node.ThreadID); err == nil {
		ref := pickWorktreeRef(wl.Worktrees, node.RepoName)
		if ref != "" {
			node.WorktreeRef = ref
			_, _ = s.Store.Upsert(node)
			return ref
		}
	}
	return ""
}

func extractDiscoveredRepos(wl delta.WorktreeListResult) []RepoSuggestion {
	seen := map[string]bool{}
	discovered := make([]RepoSuggestion, 0, 8)
	addRepo := func(p, name string) {
		p = filepath.Clean(p)
		if p == "" || seen[p] || strings.Contains(p, "/.delta/worktrees/") || strings.Contains(p, "/.claude/worktrees/") {
			return
		}
		if _, err := os.Stat(filepath.Join(p, ".git")); err != nil {
			return
		}
		seen[p] = true
		if name == "" {
			name = filepath.Base(p)
		}
		discovered = append(discovered, RepoSuggestion{Name: name, Path: p})
	}
	for _, wt := range wl.Worktrees {
		for _, d := range wt.Directories {
			addRepo(d.Directory, wt.Repository)
		}
	}
	for _, mc := range wl.ManagedCheckouts {
		if inferred := inferLocalRepoPath(mc.Directory); inferred != "" {
			addRepo(inferred, filepath.Base(inferred))
		}
	}
	sort.Slice(discovered, func(i, j int) bool {
		return strings.ToLower(discovered[i].Name) < strings.ToLower(discovered[j].Name)
	})
	return discovered
}

func (s *Server) cacheDiscoveredRepos(wl delta.WorktreeListResult) {
	discovered := extractDiscoveredRepos(wl)
	s.mu.Lock()
	s.discoveredRepos = discovered
	s.discoveredReposTime = time.Now()
	s.mu.Unlock()
}

func (s *Server) discoverRepos(ctx context.Context, cfg config.Config) []RepoSuggestion {
	seen := map[string]bool{}
	out := make([]RepoSuggestion, 0, len(cfg.Repos)+8)
	for _, r := range cfg.Repos {
		cleaned := filepath.Clean(config.ExpandHome(r.Path))
		if cleaned == "" || seen[cleaned] {
			continue
		}
		seen[cleaned] = true
		out = append(out, RepoSuggestion{
			Name:          r.Name,
			Path:          cleaned,
			DefaultPreset: r.DefaultPreset,
			DefaultTag:    r.DefaultTag,
			Configured:    true,
		})
	}

	s.mu.RLock()
	hasCache := !s.discoveredReposTime.IsZero()
	cached := append([]RepoSuggestion(nil), s.discoveredRepos...)
	s.mu.RUnlock()

	if !hasCache && s.Delta != nil && !s.isSyncRunning() {
		lCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		if wl, err := s.Delta.WorktreeList(lCtx, ""); err == nil {
			s.cacheDiscoveredRepos(wl)
			s.mu.RLock()
			cached = append([]RepoSuggestion(nil), s.discoveredRepos...)
			s.mu.RUnlock()
		}
		cancel()
	}

	for _, r := range cached {
		if r.Path == "" || seen[r.Path] {
			continue
		}
		seen[r.Path] = true
		out = append(out, r)
	}
	return out
}

func pickWorktreeRef(list []delta.WorktreeListEntry, repoName string) string {
	for _, wt := range list {
		if repoName != "" && strings.EqualFold(wt.Repository, repoName) && wt.Reference != "" {
			return wt.Reference
		}
	}
	for _, wt := range list {
		if wt.Reference != "" {
			return wt.Reference
		}
	}
	return ""
}

func uniqueTabName(st *store.Store, repoName, name string) string {
	return uniqueTabNameForNode(st, "", repoName, name)
}

func uniqueTabNameForNode(st *store.Store, selfID, repoName, name string) string {
	base := strings.TrimSpace(name)
	if base == "" {
		return ""
	}
	if repoName != "" {
		base = repoName + "/" + base
	}
	isTaken := func(candidate string) bool {
		if existing, exists := st.Get(candidate); exists && existing.ID != selfID {
			return true
		}
		return false
	}
	if !isTaken(base) {
		return base
	}
	for i := 2; i < 100; i++ {
		candidate := fmt.Sprintf("%s-%d", base, i)
		if !isTaken(candidate) {
			return candidate
		}
	}
	return base + "-" + store.NewNodeID()
}

func inspectGitSummary(ctx context.Context, dir string) GitSummary {
	gCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()

	branch := runGitOutput(gCtx, dir, "--no-optional-locks", "rev-parse", "--abbrev-ref", "HEAD")
	porcelain := runGitOutput(gCtx, dir, "--no-optional-locks", "status", "--porcelain")
	if porcelain == "" {
		return GitSummary{Branch: branch}
	}
	lines := strings.Split(porcelain, "\n")
	files := make([]string, 0, min(len(lines), 30))
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		if len(files) < 30 {
			files = append(files, l)
		}
	}
	return GitSummary{
		Branch:       branch,
		Dirty:        len(files) > 0,
		ChangedCount: len(lines),
		ChangedFiles: files,
	}
}

func runGitOutput(ctx context.Context, dir string, args ...string) string {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return ""
	}
	return strings.TrimSpace(out.String())
}

func extractStringList(m delta.GenericResult, key string) []string {
	if m == nil {
		return nil
	}
	raw, ok := m[key]
	if !ok || raw == nil {
		return nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, v := range arr {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

func shortSuffix(s string) string {
	if len(s) <= 6 {
		return s
	}
	return s[len(s)-6:]
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	if code >= 500 {
		log.Printf("http %d: %s", code, msg)
	}
	writeJSON(w, code, map[string]string{"error": msg})
}

// syncFromDelta imports unarchived Delta threads that have attached worktrees into the local store
// with Source="synced" and AutoMount=false (lazy on-demand mount), reconstructing parent/child
// relationships via `delta --json thread tree`.
func (s *Server) syncFromDelta(ctx context.Context, force bool) (int, error) {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()

	if s.Delta == nil {
		return 0, nil
	}

	s.syncStateMu.Lock()
	if !force && !s.lastSyncTime.IsZero() && time.Since(s.lastSyncTime) < 30*time.Second {
		s.syncStateMu.Unlock()
		return 0, nil
	}
	s.syncRunning = true
	s.syncStateMu.Unlock()
	defer func() {
		s.syncStateMu.Lock()
		s.syncRunning = false
		s.syncStateMu.Unlock()
	}()

	// Fetch threads and worktrees concurrently to halve CLI round-trip overhead.
	var (
		threads    []delta.ThreadListItem
		threadsErr error
		wl         delta.WorktreeListResult
		wlErr      error
		listWG     sync.WaitGroup
	)
	listWG.Add(2)
	go func() {
		defer listWG.Done()
		threads, threadsErr = s.Delta.ThreadList(ctx)
	}()
	go func() {
		defer listWG.Done()
		wl, wlErr = s.Delta.WorktreeList(ctx, "")
	}()
	listWG.Wait()
	if threadsErr != nil {
		return 0, fmt.Errorf("delta thread list: %w", threadsErr)
	}
	if wlErr != nil {
		return 0, fmt.Errorf("delta worktree list: %w", wlErr)
	}

	// Warm repo suggestions cache directly from WorktreeList so /api/state never needs a second call.
	s.cacheDiscoveredRepos(wl)

	s.mu.RLock()
	cfg := s.Config
	s.mu.RUnlock()

	threadByID := make(map[string]delta.ThreadListItem, len(threads))
	for _, t := range threads {
		if t.ID != "" {
			threadByID[t.ID] = t
		}
	}

	checkoutsByThread := make(map[string][]delta.ManagedCheckout)
	for _, mc := range wl.ManagedCheckouts {
		if mc.ThreadID != nil && *mc.ThreadID != "" {
			tid := *mc.ThreadID
			checkoutsByThread[tid] = append(checkoutsByThread[tid], mc)
		}
	}

	activeThreads := make([]delta.ThreadListItem, 0, len(threads))
	for _, t := range threads {
		if t.Archived || t.ID == "" {
			continue
		}
		if len(checkoutsByThread[t.ID]) == 0 {
			continue
		}
		activeThreads = append(activeThreads, t)
	}

	// Reconstruct parent/child links via cached + deduplicated `delta thread tree` queries.
	// Delta thread lineage is immutable, so threads already checked in a previous sync are skipped.
	if s.treeChecked == nil {
		s.treeChecked = make(map[string]bool)
	}
	if s.parentThreadByChild == nil {
		s.parentThreadByChild = make(map[string]string)
	}

	var treeMu sync.Mutex
	visitedThreads := make(map[string]bool, len(activeThreads))

	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
treeLoop:
	for _, t := range activeThreads {
		treeMu.Lock()
		alreadySeen := s.treeChecked[t.ID] || visitedThreads[t.ID]
		if !alreadySeen {
			visitedThreads[t.ID] = true
		}
		treeMu.Unlock()
		if alreadySeen {
			continue
		}

		select {
		case <-ctx.Done():
			break treeLoop
		case sem <- struct{}{}:
		}
		wg.Add(1)
		go func(tid string) {
			defer wg.Done()
			defer func() { <-sem }()
			tCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			tree, tErr := s.Delta.ThreadTreeAll(tCtx, tid)
			if tErr != nil {
				return
			}
			treeMu.Lock()
			s.treeChecked[tid] = true
			if tree.RootID != "" {
				visitedThreads[tree.RootID] = true
				s.treeChecked[tree.RootID] = true
			}
			for _, entry := range tree.Threads {
				if entry.ID != "" {
					visitedThreads[entry.ID] = true
					s.treeChecked[entry.ID] = true
					if entry.ParentID != "" {
						s.parentThreadByChild[entry.ID] = entry.ParentID
					}
				}
			}
			treeMu.Unlock()
		}(t.ID)
	}
	wg.Wait()

	// Pass 1: Upsert active synced threads while preserving local customizations.
	nodeIDByThread := make(map[string]string, len(activeThreads))
	syncedCount := 0
	for _, t := range activeThreads {
		syncedWTs := buildAttachedFromCheckouts(checkoutsByThread[t.ID], cfg)
		if len(syncedWTs) == 0 {
			continue
		}
		primary := syncedWTs[0]
		repoName := primary.RepoName
		repoPath := primary.RepoPath
		displayName := syncedThreadDisplayName(t, repoName)
		createdAt := parseDeltaUTC(t.CreatedAtUTC)

		if existing, ok := s.Store.Get(t.ID); ok {
			changed := false
			mergedWTs := mergeSyncedWorktrees(existing.EffectiveWorktrees(), syncedWTs, s.isMounted(existing.ID))
			if !attachedWorktreesEqual(existing.Worktrees, mergedWTs) {
				existing.Worktrees = mergedWTs
				existing.SyncPrimaryFromWorktrees()
				changed = true
			}
			if existing.WorktreeRef == "" && primary.WorktreeRef != "" {
				existing.WorktreeRef = primary.WorktreeRef
				changed = true
			}
			if existing.RepoPath == "" && repoPath != "" {
				existing.RepoPath = repoPath
				changed = true
			}
			if existing.RepoName == "" && repoName != "" {
				existing.RepoName = repoName
				changed = true
			}
			if existing.EffectiveNameSource() == store.NameSourceAuto &&
				!store.IsGenericName(displayName) && existing.Name != displayName {
				existing.Name = displayName
				s.syncNodeTabName(ctx, &existing)
				changed = true
			}

			if existing.Source == "synced" && existing.Archived {
				existing.Archived = false
				changed = true
			}
			if changed {
				if updated, uErr := s.Store.Upsert(existing); uErr == nil {
					existing = updated
				}
			}
			nodeIDByThread[t.ID] = existing.ID
			continue
		}

		presetName, _ := cfg.ResolvePreset(repoPath, "")
		tag := ""
		if rc, ok := cfg.RepoForPath(repoPath); ok && rc.DefaultTag != "" {
			tag = rc.DefaultTag
		}
		syncedNameSource := store.NameSourceManual
		if store.IsGenericName(t.Name) {
			syncedNameSource = store.NameSourceAuto
		}
		nodeID := store.NewNodeID()
		node := store.WorktreeNode{
			ID:          nodeID,
			Name:        displayName,
			NameSource:  syncedNameSource,
			RepoName:    repoName,
			RepoPath:    repoPath,
			Tag:         tag,
			ThreadID:    t.ID,
			WorktreeRef: primary.WorktreeRef,
			Worktrees:   syncedWTs,
			OwnerID:     "delta-mux-" + nodeID,
			TabName:     uniqueTabName(s.Store, repoName, displayName),
			Preset:      presetName,
			Source:      "synced",
			AutoMount:   false,
			Archived:    false,
			CreatedAt:   createdAt,
		}
		node.SyncPrimaryFromWorktrees()
		if saved, uErr := s.Store.Upsert(node); uErr == nil {
			nodeIDByThread[t.ID] = saved.ID
			syncedCount++
		}
	}

	// Pass 2: Wire parent/child relationships among active nodes.
	for _, t := range activeThreads {
		childNodeID := nodeIDByThread[t.ID]
		parentTID := s.parentThreadByChild[t.ID]
		if childNodeID == "" || parentTID == "" {
			continue
		}
		parentNodeID := nodeIDByThread[parentTID]
		if parentNodeID == "" || parentNodeID == childNodeID {
			continue
		}
		if childNode, ok := s.Store.Get(childNodeID); ok && childNode.ParentID != parentNodeID {
			childNode.ParentID = parentNodeID
			_, _ = s.Store.Upsert(childNode)
		}
	}

	// Pass 3: Mirror external archive transitions from Delta for synced nodes.
	for _, existing := range s.Store.List(false) {
		if existing.Source != "synced" || existing.ThreadID == "" {
			continue
		}
		if th, ok := threadByID[existing.ThreadID]; ok && th.Archived {
			s.stopMount(existing.ID)
			existing.Archived = true
			existing.AutoMount = false
			_, _ = s.Store.Upsert(existing)
		}
	}

	s.syncStateMu.Lock()
	s.lastSyncTime = time.Now()
	s.syncStateMu.Unlock()
	return syncedCount, nil
}

func pickPrimaryCheckout(mcs []delta.ManagedCheckout, cfg config.Config) delta.ManagedCheckout {
	if len(mcs) == 0 {
		return delta.ManagedCheckout{}
	}
	if len(cfg.Repos) > 0 {
		for _, mc := range mcs {
			repoPath := inferLocalRepoPath(mc.Directory)
			if repoPath != "" {
				if _, ok := cfg.RepoForPath(repoPath); ok {
					return mc
				}
			}
			base := filepath.Base(mc.Directory)
			for _, r := range cfg.Repos {
				if strings.EqualFold(r.Name, base) {
					return mc
				}
			}
		}
	}
	return mcs[0]
}

func inferLocalRepoPath(checkoutDir string) string {
	const marker = "/.delta/worktrees/"
	idx := strings.Index(checkoutDir, marker)
	if idx <= 0 {
		return ""
	}
	candidate := filepath.Clean(checkoutDir[:idx])
	if _, err := os.Stat(filepath.Join(candidate, ".git")); err != nil {
		return ""
	}
	return candidate
}

func syncedThreadDisplayName(t delta.ThreadListItem, repoName string) string {
	name := strings.TrimSpace(t.Name)
	gen := strings.TrimSpace(t.GeneratedTitle)
	generic := name == "" || strings.EqualFold(name, "New Thread") || strings.EqualFold(name, "New conversation") || strings.EqualFold(name, "Recorded conversation")
	if !generic {
		return name
	}
	if gen != "" {
		return gen
	}
	if name != "" {
		return name
	}
	return repoName + "-" + shortSuffix(t.ID)
}

func parseDeltaUTC(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Now().UTC()
	}
	for _, layout := range []string{"2006-01-02 15:04:05 UTC", time.RFC3339} {
		if ts, err := time.Parse(layout, raw); err == nil {
			return ts.UTC()
		}
	}
	return time.Now().UTC()
}

type worktreeRefPair struct {
	repoName  string
	childRef  string
	parentRef string
}

func (s *Server) resolveAttachedWorktrees(ctx context.Context, node store.WorktreeNode) []store.AttachedWorktree {
	attached := node.EffectiveWorktrees()
	missingRef := len(attached) == 0
	for _, wt := range attached {
		if strings.TrimSpace(wt.WorktreeRef) == "" {
			missingRef = true
			break
		}
	}
	if missingRef && s.Delta != nil && node.ThreadID != "" {
		if wl, err := s.Delta.WorktreeList(ctx, node.ThreadID); err == nil && len(wl.Worktrees) > 0 {
			s.mu.RLock()
			cfg := s.Config
			s.mu.RUnlock()
			attached = buildAttachedFromList(wl.Worktrees, attached, cfg)
		}
	}
	return attached
}

func (s *Server) matchParentChildWorktrees(ctx context.Context, child, parent store.WorktreeNode) []worktreeRefPair {
	childWTs := s.resolveAttachedWorktrees(ctx, child)
	parentWTs := s.resolveAttachedWorktrees(ctx, parent)
	if len(childWTs) == 0 || len(parentWTs) == 0 {
		cRef := s.resolveWorktreeRef(ctx, child)
		pRef := s.resolveWorktreeRef(ctx, parent)
		if cRef != "" && pRef != "" {
			return []worktreeRefPair{{repoName: child.RepoName, childRef: cRef, parentRef: pRef}}
		}
		return nil
	}

	usedParent := make(map[int]bool, len(parentWTs))
	pairs := make([]worktreeRefPair, 0, len(childWTs))
	for _, cw := range childWTs {
		if cw.WorktreeRef == "" {
			continue
		}
		cBase := delta.WorktreeBaseID(cw.WorktreeRef)
		matchedIdx := -1
		// First pass: match by shared worktree base UUID.
		if cBase != "" {
			for j, pw := range parentWTs {
				if usedParent[j] || pw.WorktreeRef == "" {
					continue
				}
				if delta.WorktreeBaseID(pw.WorktreeRef) == cBase {
					matchedIdx = j
					break
				}
			}
		}
		// Second pass: match by repository name.
		if matchedIdx < 0 && cw.RepoName != "" {
			for j, pw := range parentWTs {
				if usedParent[j] || pw.WorktreeRef == "" {
					continue
				}
				if strings.EqualFold(pw.RepoName, cw.RepoName) {
					matchedIdx = j
					break
				}
			}
		}
		if matchedIdx >= 0 {
			usedParent[matchedIdx] = true
			rName := cw.RepoName
			if rName == "" {
				rName = parentWTs[matchedIdx].RepoName
			}
			pairs = append(pairs, worktreeRefPair{
				repoName:  rName,
				childRef:  cw.WorktreeRef,
				parentRef: parentWTs[matchedIdx].WorktreeRef,
			})
		}
	}
	return pairs
}

func findConfiguredRepoPathByName(cfg config.Config, name string) string {
	if name == "" {
		return ""
	}
	for _, r := range cfg.Repos {
		if strings.EqualFold(r.Name, name) && strings.TrimSpace(r.Path) != "" {
			return filepath.Clean(config.ExpandHome(r.Path))
		}
	}
	return ""
}

func buildAttachedFromList(list []delta.WorktreeListEntry, existing []store.AttachedWorktree, cfg config.Config) []store.AttachedWorktree {
	out := make([]store.AttachedWorktree, 0, len(list))
	seen := make(map[string]bool, len(list))
	for _, wt := range list {
		ref := strings.TrimSpace(wt.Reference)
		base := delta.WorktreeBaseID(ref)
		key := base
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(wt.Repository))
		}
		if key != "" && seen[key] {
			continue
		}
		if key != "" {
			seen[key] = true
		}
		repoName := strings.TrimSpace(wt.Repository)
		var repoPath, mountDir string
		for _, ex := range existing {
			if (base != "" && delta.WorktreeBaseID(ex.WorktreeRef) == base) ||
				(repoName != "" && strings.EqualFold(ex.RepoName, repoName)) {
				if repoPath == "" {
					repoPath = ex.RepoPath
				}
				if mountDir == "" {
					mountDir = ex.MountDir
				}
				if repoName == "" {
					repoName = ex.RepoName
				}
				break
			}
		}
		if repoPath == "" {
			for _, d := range wt.Directories {
				if inferred := inferLocalRepoPath(d.Directory); inferred != "" {
					repoPath = inferred
					break
				}
			}
		}
		if repoPath == "" {
			repoPath = findConfiguredRepoPathByName(cfg, repoName)
		}
		if repoName == "" {
			repoName = "worktree"
		}
		out = append(out, store.AttachedWorktree{
			RepoName:    repoName,
			RepoPath:    repoPath,
			WorktreeRef: ref,
			MountDir:    mountDir,
		})
	}
	return reorderPrimaryFirst(out, existing)
}

func buildAttachedFromCheckouts(mcs []delta.ManagedCheckout, cfg config.Config) []store.AttachedWorktree {
	if len(mcs) == 0 {
		return nil
	}
	primaryMC := pickPrimaryCheckout(mcs, cfg)
	ordered := make([]delta.ManagedCheckout, 0, len(mcs))
	ordered = append(ordered, primaryMC)
	for _, mc := range mcs {
		if mc.Reference == primaryMC.Reference && mc.Directory == primaryMC.Directory {
			continue
		}
		ordered = append(ordered, mc)
	}

	out := make([]store.AttachedWorktree, 0, len(ordered))
	seen := make(map[string]bool, len(ordered))
	for _, mc := range ordered {
		ref := strings.TrimSpace(mc.Reference)
		base := delta.WorktreeBaseID(ref)
		repoName := filepath.Base(mc.Directory)
		if repoName == "" || repoName == "." || repoName == "/" {
			repoName = "worktree"
		}
		key := base
		if key == "" {
			key = strings.ToLower(repoName)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		repoPath := inferLocalRepoPath(mc.Directory)
		if repoPath == "" {
			repoPath = findConfiguredRepoPathByName(cfg, repoName)
		}
		out = append(out, store.AttachedWorktree{
			RepoName:    repoName,
			RepoPath:    repoPath,
			WorktreeRef: ref,
		})
	}
	return out
}

func mergeMountedWorktrees(existing []store.AttachedWorktree, mt delta.MountedThread, cfg config.Config) []store.AttachedWorktree {
	if len(mt.Worktrees) == 0 {
		out := make([]store.AttachedWorktree, len(existing))
		copy(out, existing)
		if mt.Directory != "" {
			if len(out) == 0 {
				out = append(out, store.AttachedWorktree{
					RepoName: filepath.Base(mt.Directory),
					MountDir: mt.Directory,
				})
			} else if out[0].MountDir == "" {
				out[0].MountDir = mt.Directory
			}
		}
		return out
	}

	out := make([]store.AttachedWorktree, 0, len(mt.Worktrees))
	for _, mw := range mt.Worktrees {
		ref := strings.TrimSpace(mw.Reference)
		base := delta.WorktreeBaseID(ref)
		dir := strings.TrimSpace(mw.Directory)
		name := strings.TrimSpace(mw.Name)
		if name == "" && dir != "" {
			name = filepath.Base(dir)
		}
		var repoPath string
		for _, ex := range existing {
			if (base != "" && delta.WorktreeBaseID(ex.WorktreeRef) == base) ||
				(name != "" && strings.EqualFold(ex.RepoName, name)) {
				repoPath = ex.RepoPath
				if ex.WorktreeRef != "" && (ref == "" || base == "" || delta.WorktreeBaseID(ex.WorktreeRef) == base) {
					ref = ex.WorktreeRef
				}
				if name == "" {
					name = ex.RepoName
				}
				break
			}
		}
		if repoPath == "" && dir != "" {
			repoPath = inferLocalRepoPath(dir)
		}
		if repoPath == "" {
			repoPath = findConfiguredRepoPathByName(cfg, name)
		}
		if name == "" {
			name = "worktree"
		}
		out = append(out, store.AttachedWorktree{
			RepoName:    name,
			RepoPath:    repoPath,
			WorktreeRef: ref,
			MountDir:    dir,
		})
	}
	return reorderPrimaryFirst(out, existing)
}

func mergeSyncedWorktrees(existing []store.AttachedWorktree, synced []store.AttachedWorktree, isMounted bool) []store.AttachedWorktree {
	if len(synced) == 0 {
		return existing
	}
	out := make([]store.AttachedWorktree, 0, len(synced))
	for _, sw := range synced {
		sBase := delta.WorktreeBaseID(sw.WorktreeRef)
		entry := sw
		for _, ex := range existing {
			if (sBase != "" && delta.WorktreeBaseID(ex.WorktreeRef) == sBase) ||
				(sw.RepoName != "" && strings.EqualFold(ex.RepoName, sw.RepoName)) {
				if entry.RepoPath == "" {
					entry.RepoPath = ex.RepoPath
				}
				if isMounted && ex.MountDir != "" {
					entry.MountDir = ex.MountDir
				}
				break
			}
		}
		out = append(out, entry)
	}
	return reorderPrimaryFirst(out, existing)
}

func reorderPrimaryFirst(list []store.AttachedWorktree, existing []store.AttachedWorktree) []store.AttachedWorktree {
	if len(list) <= 1 || len(existing) == 0 {
		return list
	}
	primary := existing[0]
	pBase := delta.WorktreeBaseID(primary.WorktreeRef)
	matchIdx := -1
	for i, wt := range list {
		if pBase != "" && delta.WorktreeBaseID(wt.WorktreeRef) == pBase {
			matchIdx = i
			break
		}
	}
	if matchIdx < 0 && primary.RepoName != "" {
		for i, wt := range list {
			if strings.EqualFold(wt.RepoName, primary.RepoName) {
				matchIdx = i
				break
			}
		}
	}
	if matchIdx > 0 {
		picked := list[matchIdx]
		copy(list[1:matchIdx+1], list[0:matchIdx])
		list[0] = picked
	}
	return list
}

func applyMountedInfo(node *store.WorktreeNode, mt delta.MountedThread, cfg config.Config) bool {
	if node == nil {
		return false
	}
	merged := mergeMountedWorktrees(node.EffectiveWorktrees(), mt, cfg)
	if len(merged) == 0 {
		if dir := mt.PrimaryWorktreeDir(); dir != "" && dir != node.MountDir {
			node.MountDir = dir
			return true
		}
		return false
	}
	prev := node.Worktrees
	prevDir := node.MountDir
	prevRef := node.WorktreeRef
	node.Worktrees = merged
	node.SyncPrimaryFromWorktrees()
	return !attachedWorktreesEqual(prev, node.Worktrees) || prevDir != node.MountDir || prevRef != node.WorktreeRef
}

func attachedWorktreesEqual(a, b []store.AttachedWorktree) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func inspectMultiRepoGitSummary(ctx context.Context, attached []store.AttachedWorktree) (GitSummary, []RepoGitSummary) {
	if len(attached) == 0 {
		return GitSummary{}, nil
	}
	perRepo := make([]RepoGitSummary, 0, len(attached))
	var agg GitSummary
	multi := len(attached) > 1
	for i, wt := range attached {
		if wt.MountDir == "" {
			continue
		}
		gs := inspectGitSummary(ctx, wt.MountDir)
		perRepo = append(perRepo, RepoGitSummary{
			RepoName: wt.RepoName,
			MountDir: wt.MountDir,
			Git:      gs,
		})
		if i == 0 || agg.Branch == "" {
			agg.Branch = gs.Branch
		}
		if gs.Dirty {
			agg.Dirty = true
			agg.ChangedCount += gs.ChangedCount
			for _, f := range gs.ChangedFiles {
				if len(agg.ChangedFiles) >= 30 {
					break
				}
				if multi && wt.RepoName != "" {
					agg.ChangedFiles = append(agg.ChangedFiles, fmt.Sprintf("[%s] %s", wt.RepoName, f))
				} else {
					agg.ChangedFiles = append(agg.ChangedFiles, f)
				}
			}
		}
	}
	return agg, perRepo
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func buildAddDirArgs(extraDirs []string) string {
	if len(extraDirs) == 0 {
		return ""
	}
	parts := make([]string, 0, len(extraDirs))
	for _, dir := range extraDirs {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		parts = append(parts, "--add-dir "+shellSingleQuote(dir))
	}
	return strings.Join(parts, " ")
}

// InjectExtraDirArgs injects `--add-dir <dir>` arguments into `agy`, `claude`, `codex`, and `omp` startup commands
// when a worktree has extra attached repositories mounted. Commands that already specify `--add-dir`
// or reference $WT_ADD_DIR_ARGS / $WT_EXTRA_DIRS / $WT_DIRS are left untouched.
func InjectExtraDirArgs(cmdStr string, extraDirs []string) string {
	trimmed := strings.TrimSpace(cmdStr)
	if trimmed == "" || len(extraDirs) == 0 {
		return cmdStr
	}
	if strings.Contains(trimmed, "--add-dir") ||
		strings.Contains(trimmed, "WT_ADD_DIR_ARGS") ||
		strings.Contains(trimmed, "WT_EXTRA_DIRS") ||
		strings.Contains(trimmed, "WT_DIRS") {
		return cmdStr
	}

	addArgs := buildAddDirArgs(extraDirs)
	if addArgs == "" {
		return cmdStr
	}

	// Scan optional leading KEY=VAL env prefixes to find the command binary token.
	idx := 0
	n := len(trimmed)
	for idx < n {
		for idx < n && (trimmed[idx] == ' ' || trimmed[idx] == '\t') {
			idx++
		}
		start := idx
		for idx < n && trimmed[idx] != ' ' && trimmed[idx] != '\t' {
			idx++
		}
		tok := trimmed[start:idx]
		if tok == "" {
			return cmdStr
		}
		if eq := strings.IndexByte(tok, '='); eq > 0 && isShellIdent(tok[:eq]) {
			continue
		}
		// tok is the binary token.
		base := filepath.Base(tok)
		if base != "agy" && base != "claude" && base != "codex" && base != "omp" {
			return cmdStr
		}
		prefix := trimmed[:idx]
		rest := strings.TrimSpace(trimmed[idx:])
		if rest == "" {
			return prefix + " " + addArgs
		}
		// Codex subcommands `resume` / `fork` accept `--add-dir` after the subcommand name.
		if base == "codex" {
			for _, sub := range []string{"resume", "fork"} {
				if rest == sub {
					return prefix + " " + sub + " " + addArgs
				}
				if strings.HasPrefix(rest, sub+" ") || strings.HasPrefix(rest, sub+"\t") {
					tail := strings.TrimSpace(rest[len(sub):])
					return prefix + " " + sub + " " + addArgs + " " + tail
				}
			}
		}
		// Claude's `--add-dir <directories...>` is variadic; insert `--` before a positional prompt
		// so Commander does not treat the prompt string as an additional directory.
		if base == "claude" && !strings.HasPrefix(rest, "-") {
			return prefix + " " + addArgs + " -- " + rest
		}
		return prefix + " " + addArgs + " " + rest
	}
	return cmdStr
}

func isShellIdent(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLetter {
			return false
		}
		if !isLetter && !isDigit {
			return false
		}
	}
	return true
}
