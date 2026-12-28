package store

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// AttachedWorktree describes one repository worktree attached to a WorktreeNode's Delta thread.
type AttachedWorktree struct {
	RepoName    string `json:"repo_name"`
	RepoPath    string `json:"repo_path,omitempty"`
	WorktreeRef string `json:"worktree_ref"`
	MountDir    string `json:"mount_dir,omitempty"`
}

// NameSource values track whether a node's display name is auto-managed or user-set.
const (
	NameSourceAuto   = "auto"
	NameSourceManual = "manual"
)

// AgentSession records a resumable agent conversation created inside a mounted worktree directory.
type AgentSession struct {
	ID            string    `json:"id"`
	Agent         string    `json:"agent"`
	Title         string    `json:"title,omitempty"`
	ExplicitTitle bool      `json:"explicit_title,omitempty"`
	MountDir      string    `json:"mount_dir,omitempty"`
	CreatedAt     time.Time `json:"created_at,omitempty"`
	UpdatedAt     time.Time `json:"updated_at,omitempty"`
	Source        string    `json:"source,omitempty"`
}

// WorktreeNode represents one sidebar item in delta-mux.
// Every item maps 1:1 to a Delta thread and one or more isolated Delta worktree timelines.
// RepoName/RepoPath/WorktreeRef/MountDir mirror Worktrees[0] (the primary repository) for
// backward compatibility with existing state.json files.
type WorktreeNode struct {
	ID          string             `json:"id"`
	ParentID    string             `json:"parent_id,omitempty"`
	Name        string             `json:"name"`
	NameSource  string             `json:"name_source,omitempty"` // "auto" or "manual"
	RepoName    string             `json:"repo_name"`
	RepoPath    string             `json:"repo_path,omitempty"`
	Tag         string             `json:"tag,omitempty"`
	ThreadID    string             `json:"thread_id"`
	WorktreeRef string             `json:"worktree_ref"`
	OwnerID     string             `json:"owner_id"`
	MountDir    string             `json:"mount_dir,omitempty"`
	Worktrees      []AttachedWorktree `json:"worktrees,omitempty"`
	Sessions       []AgentSession     `json:"sessions,omitempty"`
	HiddenSessions []string           `json:"hidden_sessions,omitempty"`
	TabName        string             `json:"tab_name,omitempty"`
	TabID       string             `json:"tab_id,omitempty"`
	Preset      string             `json:"preset,omitempty"`
	HandoffFile string             `json:"handoff_file,omitempty"`
	Source      string             `json:"source,omitempty"`     // "local" (created/forked here) or "synced" (imported from Delta)
	AutoMount   bool               `json:"auto_mount,omitempty"` // true for active delta-mux worktrees; false for lazy on-demand synced worktrees
	Archived    bool               `json:"archived"`
	CreatedAt   time.Time          `json:"created_at"`
	UpdatedAt   time.Time          `json:"updated_at"`
}

// IsGenericName reports whether name is empty or a default placeholder title.
func IsGenericName(name string) bool {
	n := strings.TrimSpace(name)
	return n == "" ||
		strings.EqualFold(n, "New Thread") ||
		strings.EqualFold(n, "Fork") ||
		strings.EqualFold(n, "New conversation") ||
		strings.EqualFold(n, "Recorded conversation")
}

// EffectiveNameSource returns NameSource when explicitly set, or infers it for legacy nodes.
func (n WorktreeNode) EffectiveNameSource() string {
	switch strings.ToLower(strings.TrimSpace(n.NameSource)) {
	case NameSourceAuto:
		return NameSourceAuto
	case NameSourceManual:
		return NameSourceManual
	}
	if IsGenericName(n.Name) {
		return NameSourceAuto
	}
	return NameSourceManual
}
// EffectiveWorktrees returns all attached worktrees for this node.
// When Worktrees is empty (legacy single-repo nodes), it synthesizes a 1-element slice
// from RepoName/RepoPath/WorktreeRef/MountDir.
func (n WorktreeNode) EffectiveWorktrees() []AttachedWorktree {
	if len(n.Worktrees) > 0 {
		out := make([]AttachedWorktree, len(n.Worktrees))
		copy(out, n.Worktrees)
		return out
	}
	if n.RepoName == "" && n.RepoPath == "" && n.WorktreeRef == "" && n.MountDir == "" {
		return nil
	}
	return []AttachedWorktree{{
		RepoName:    n.RepoName,
		RepoPath:    n.RepoPath,
		WorktreeRef: n.WorktreeRef,
		MountDir:    n.MountDir,
	}}
}

// SyncPrimaryFromWorktrees keeps the legacy primary repo fields aligned with Worktrees[0].
func (n *WorktreeNode) SyncPrimaryFromWorktrees() {
	if len(n.Worktrees) == 0 {
		return
	}
	primary := n.Worktrees[0]
	if primary.RepoPath == "" && n.RepoPath != "" && (primary.RepoName == "" || strings.EqualFold(primary.RepoName, n.RepoName)) {
		primary.RepoPath = n.RepoPath
		n.Worktrees[0].RepoPath = n.RepoPath
	}
	if primary.RepoName != "" {
		n.RepoName = primary.RepoName
	}
	if primary.RepoPath != "" {
		n.RepoPath = primary.RepoPath
	}
	if primary.WorktreeRef != "" {
		n.WorktreeRef = primary.WorktreeRef
	}
	n.MountDir = primary.MountDir
}

// RepoNames returns deduplicated non-empty repository names attached to this node.
func (n WorktreeNode) RepoNames() []string {
	wts := n.EffectiveWorktrees()
	seen := make(map[string]bool, len(wts))
	out := make([]string, 0, len(wts))
	for _, wt := range wts {
		name := strings.TrimSpace(wt.RepoName)
		if name == "" && wt.RepoPath != "" {
			name = filepath.Base(wt.RepoPath)
		}
		if name == "" && wt.MountDir != "" {
			name = filepath.Base(wt.MountDir)
		}
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, name)
	}
	return out
}

// RepoSummary returns a compact display label like "agy-delta", "agy-delta + delta-mux",
// or "repo1 + repo2 +1".
func (n WorktreeNode) RepoSummary() string {
	names := n.RepoNames()
	switch len(names) {
	case 0:
		return n.RepoName
	case 1:
		return names[0]
	case 2:
		return names[0] + " + " + names[1]
	default:
		return fmt.Sprintf("%s + %s +%d", names[0], names[1], len(names)-2)
	}
}

// AllMountDirs returns all deduplicated non-empty mounted checkout paths, primary first.
func (n WorktreeNode) AllMountDirs() []string {
	wts := n.EffectiveWorktrees()
	seen := make(map[string]bool, len(wts)+1)
	out := make([]string, 0, len(wts)+1)
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		cleaned := filepath.Clean(dir)
		if seen[cleaned] {
			return
		}
		seen[cleaned] = true
		out = append(out, cleaned)
	}
	for _, wt := range wts {
		add(wt.MountDir)
	}
	add(n.MountDir)
	return out
}

// ExtraMountDirs returns all mounted checkout paths except the primary MountDir.
func (n WorktreeNode) ExtraMountDirs() []string {
	all := n.AllMountDirs()
	if len(all) <= 1 {
		return nil
	}
	primary := strings.TrimSpace(n.MountDir)
	if primary != "" {
		primary = filepath.Clean(primary)
	} else {
		primary = all[0]
	}
	out := make([]string, 0, len(all)-1)
	for _, d := range all {
		if d == primary {
			continue
		}
		out = append(out, d)
	}
	return out
}

type stateFile struct {
	Version int            `json:"version"`
	Nodes   []WorktreeNode `json:"nodes"`
}

// Store persists WorktreeNodes atomically in <dataDir>/state.json.
type Store struct {
	dataDir string
	mu      sync.RWMutex
	nodes   map[string]WorktreeNode
}

// DefaultMaxNodeSessions caps how many persisted agent sessions are kept per worktree node.
const DefaultMaxNodeSessions = 30

// RecordSession upserts sess into n.Sessions, preserving earlier CreatedAt and richer metadata,
// sorting newest-first by UpdatedAt, and trimming to maxSessions.
func (n *WorktreeNode) RecordSession(sess AgentSession, maxSessions int) bool {
	sess.ID = strings.TrimSpace(sess.ID)
	sess.Agent = strings.ToLower(strings.TrimSpace(sess.Agent))
	sess.Title = strings.TrimSpace(sess.Title)
	sess.Source = strings.TrimSpace(sess.Source)
	if dir := strings.TrimSpace(sess.MountDir); dir != "" {
		sess.MountDir = filepath.Clean(dir)
	}
	if sess.ID == "" || sess.Agent == "" {
		return false
	}
	now := time.Now().UTC()
	if sess.UpdatedAt.IsZero() {
		sess.UpdatedAt = now
	}
	if sess.CreatedAt.IsZero() {
		sess.CreatedAt = sess.UpdatedAt
	}
	if sess.Source == "" {
		sess.Source = "recorded"
	}

	// Recording/resuming a session explicitly un-hides it if it was previously hidden.
	if key := SessionKey(sess.Agent, sess.ID); key != "" && len(n.HiddenSessions) > 0 {
		kept := n.HiddenSessions[:0]
		for _, hk := range n.HiddenSessions {
			if hk != key {
				kept = append(kept, hk)
			}
		}
		if len(kept) == 0 {
			n.HiddenSessions = nil
		} else {
			n.HiddenSessions = kept
		}
	}

	found := false
	for i := range n.Sessions {
		cur := &n.Sessions[i]
		if cur.ID == sess.ID && strings.EqualFold(cur.Agent, sess.Agent) {
			if sess.Title != "" {
				cur.Title = sess.Title
			}
			if sess.MountDir != "" {
				cur.MountDir = sess.MountDir
			}
			if !cur.CreatedAt.IsZero() && (sess.CreatedAt.IsZero() || cur.CreatedAt.Before(sess.CreatedAt)) {
				// keep earliest CreatedAt
			} else if !sess.CreatedAt.IsZero() {
				cur.CreatedAt = sess.CreatedAt
			}
			if sess.UpdatedAt.After(cur.UpdatedAt) || cur.UpdatedAt.IsZero() {
				cur.UpdatedAt = sess.UpdatedAt
			}
			if sess.Source != "" && (cur.Source == "" || cur.Source == "recorded") {
				cur.Source = sess.Source
			}
			found = true
			break
		}
	}
	if !found {
		n.Sessions = append(n.Sessions, sess)
	}

	sort.Slice(n.Sessions, func(i, j int) bool {
		ti := n.Sessions[i].UpdatedAt
		if ti.IsZero() {
			ti = n.Sessions[i].CreatedAt
		}
		tj := n.Sessions[j].UpdatedAt
		if tj.IsZero() {
			tj = n.Sessions[j].CreatedAt
		}
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		if !n.Sessions[i].CreatedAt.Equal(n.Sessions[j].CreatedAt) {
			return n.Sessions[i].CreatedAt.After(n.Sessions[j].CreatedAt)
		}
		return n.Sessions[i].ID < n.Sessions[j].ID
	})

	if maxSessions <= 0 {
		maxSessions = DefaultMaxNodeSessions
	}
	if len(n.Sessions) > maxSessions {
		n.Sessions = n.Sessions[:maxSessions]
	}
	return true
}

// SessionKey returns the canonical lookup key "<agent>:<id>" for a session, or "" if incomplete.
func SessionKey(agent, id string) string {
	a := strings.ToLower(strings.TrimSpace(agent))
	sid := strings.TrimSpace(id)
	if a == "" || sid == "" {
		return ""
	}
	return a + ":" + sid
}

// FilterHiddenSessions returns sessions not listed in n.HiddenSessions.
func (n WorktreeNode) FilterHiddenSessions(list []AgentSession) []AgentSession {
	if len(n.HiddenSessions) == 0 || len(list) == 0 {
		return list
	}
	hidden := make(map[string]struct{}, len(n.HiddenSessions))
	for _, k := range n.HiddenSessions {
		if k != "" {
			hidden[k] = struct{}{}
		}
	}
	out := make([]AgentSession, 0, len(list))
	for _, s := range list {
		if _, skip := hidden[SessionKey(s.Agent, s.ID)]; skip {
			continue
		}
		out = append(out, s)
	}
	return out
}

// HideSessions logically hides the given sessions on this node and removes matching entries from n.Sessions.
// Returns the number of newly hidden sessions.
func (n *WorktreeNode) HideSessions(items []AgentSession) int {
	if len(items) == 0 {
		return 0
	}
	hidden := make(map[string]struct{}, len(n.HiddenSessions)+len(items))
	for _, k := range n.HiddenSessions {
		if k != "" {
			hidden[k] = struct{}{}
		}
	}
	added := 0
	for _, it := range items {
		k := SessionKey(it.Agent, it.ID)
		if k == "" {
			continue
		}
		if _, exists := hidden[k]; !exists {
			hidden[k] = struct{}{}
			n.HiddenSessions = append(n.HiddenSessions, k)
			added++
		}
	}
	removedRecorded := 0
	if len(n.Sessions) > 0 {
		kept := n.Sessions[:0]
		for _, s := range n.Sessions {
			if _, skip := hidden[SessionKey(s.Agent, s.ID)]; skip {
				removedRecorded++
				continue
			}
			kept = append(kept, s)
		}
		if len(kept) == 0 {
			n.Sessions = nil
		} else {
			n.Sessions = kept
		}
	}
	if added == 0 && removedRecorded > 0 {
		return removedRecorded
	}
	return added
}

// NewNodeID returns a short unique identifier like "wt_a1b2c3d4".
func NewNodeID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return "wt_" + hex.EncodeToString(b[:])
}

// NewUUIDv4 returns a random RFC 4122 version 4 UUID string.
func NewUUIDv4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// SocketPath returns a short macOS-safe Unix domain socket path (<104 bytes) derived from dataDir.
func SocketPath(dataDir string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(dataDir)))
	return fmt.Sprintf("/tmp/delta-mux-%x.sock", sum[:4])
}

// PIDPath returns the daemon PID file path.
func PIDPath(dataDir string) string {
	return filepath.Join(dataDir, "daemon.pid")
}

// LockPath returns the daemon startup lock file path.
func LockPath(dataDir string) string {
	return filepath.Join(dataDir, "daemon.lock")
}

// TUILockPath returns the lock file path serializing floating TUI open/toggle operations.
func TUILockPath(dataDir string) string {
	return filepath.Join(dataDir, "tui.lock")
}

// TUIStatePath returns the JSON state file tracking the active floating TUI instance.
func TUIStatePath(dataDir string) string {
	return filepath.Join(dataDir, "tui.json")
}

// TUIPrefsPath returns the JSON file storing persistent TUI view preferences (e.g. last group mode).
func TUIPrefsPath(dataDir string) string {
	return filepath.Join(dataDir, "tui_prefs.json")
}

// LogPath returns the daemon log file path.
func LogPath(dataDir string) string {
	return filepath.Join(dataDir, "daemon.log")
}

// HandoffDir returns the directory storing generated fork handoff markdown files.
func HandoffDir(dataDir string) string {
	return filepath.Join(dataDir, "handoffs")
}

// LauncherDir returns the directory storing generated worktree launcher scripts.
func LauncherDir(dataDir string) string {
	return filepath.Join(dataDir, "launchers")
}

// ZellijRuntimeConfigPath returns the runtime-merged Zellij config file path
// generated on startup when delta-mux injects the floating TUI toggle hotkey.
func ZellijRuntimeConfigPath(dataDir string) string {
	return filepath.Join(dataDir, "zellij.runtime.kdl")
}

// HerdrRuntimeConfigPath returns the runtime-merged Herdr config file path
// generated on startup when delta-mux injects the popup TUI toggle hotkey.
func HerdrRuntimeConfigPath(dataDir string) string {
	return filepath.Join(dataDir, "herdr.runtime.toml")
}

// ShimDir returns the directory storing tab-local wrapper shims (e.g. agy, claude).
func ShimDir(dataDir string) string {
	return filepath.Join(dataDir, "shims")
}

// ShellInitDir returns the directory storing tab-local shell init helpers (zsh/bash).
func ShellInitDir(dataDir string) string {
	return filepath.Join(dataDir, "shell")
}

// NodeEnvDir returns the directory storing per-node dynamic environment state files.
func NodeEnvDir(dataDir string) string {
	return filepath.Join(dataDir, "env")
}

// NodeDirsFile returns the newline-delimited list of mounted worktree dirs for a node.
func NodeDirsFile(dataDir, nodeID string) string {
	return filepath.Join(NodeEnvDir(dataDir), nodeID+".dirs")
}

// Open initializes the data directory and loads existing state.json if present.
func Open(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create data dir %s: %w", dataDir, err)
	}
	s := &Store{
		dataDir: dataDir,
		nodes:   make(map[string]WorktreeNode),
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

// DataDir returns the backing data directory.
func (s *Store) DataDir() string {
	return s.dataDir
}

func (s *Store) statePath() string {
	return filepath.Join(s.dataDir, "state.json")
}

// LoadNodesReadOnly reads persisted WorktreeNodes from <dataDir>/state.json without creating directories or modifying disk.
func LoadNodesReadOnly(dataDir string) ([]WorktreeNode, error) {
	raw, err := os.ReadFile(filepath.Join(dataDir, "state.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read state.json: %w", err)
	}
	var sf stateFile
	if err := json.Unmarshal(raw, &sf); err != nil {
		return nil, fmt.Errorf("decode state.json: %w", err)
	}
	out := make([]WorktreeNode, 0, len(sf.Nodes))
	for _, n := range sf.Nodes {
		if n.ID != "" {
			out = append(out, n)
		}
	}
	return out, nil
}

// FindNode looks up a node in nodes by exact ID, exact ThreadID or TabName, or case-insensitive Name (preferring non-archived).
func FindNode(nodes []WorktreeNode, ref string) (WorktreeNode, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return WorktreeNode{}, false
	}
	for _, n := range nodes {
		if n.ID == ref {
			return n, true
		}
	}
	for _, n := range nodes {
		if n.ThreadID == ref || n.TabName == ref {
			return n, true
		}
	}
	lower := strings.ToLower(ref)
	var matched *WorktreeNode
	for i := range nodes {
		n := &nodes[i]
		if strings.ToLower(n.Name) == lower {
			if matched != nil && !n.Archived && matched.Archived {
				matched = n
			} else if matched == nil {
				matched = n
			}
		}
	}
	if matched != nil {
		return *matched, true
	}
	return WorktreeNode{}, false
}

func (s *Store) load() error {
	raw, err := os.ReadFile(s.statePath())
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read state.json: %w", err)
	}
	var sf stateFile
	if err := json.Unmarshal(raw, &sf); err != nil {
		return fmt.Errorf("decode state.json: %w", err)
	}
	for _, n := range sf.Nodes {
		if n.ID != "" {
			s.nodes[n.ID] = n
		}
	}
	return nil
}

func (s *Store) saveLocked() error {
	list := make([]WorktreeNode, 0, len(s.nodes))
	for _, n := range s.nodes {
		list = append(list, n)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].ID < list[j].ID
		}
		return list[i].CreatedAt.Before(list[j].CreatedAt)
	})
	sf := stateFile{
		Version: 1,
		Nodes:   list,
	}
	raw, err := json.MarshalIndent(sf, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal state.json: %w", err)
	}
	tmp, err := os.CreateTemp(s.dataDir, "state-*.json.tmp")
	if err != nil {
		return fmt.Errorf("create temp state file: %w", err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("write temp state file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close temp state file: %w", err)
	}
	if err := os.Rename(tmpPath, s.statePath()); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("rename state.json: %w", err)
	}
	return nil
}

// List returns nodes sorted by CreatedAt ascending.
func (s *Store) List(includeArchived bool) []WorktreeNode {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]WorktreeNode, 0, len(s.nodes))
	for _, n := range s.nodes {
		if !includeArchived && n.Archived {
			continue
		}
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out
}

// Get looks up a node by exact ID, exact ThreadID, exact TabName, or unique case-insensitive Name.
func (s *Store) Get(ref string) (WorktreeNode, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return WorktreeNode{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	if n, ok := s.nodes[ref]; ok {
		return n, true
	}
	for _, n := range s.nodes {
		if n.ThreadID == ref || n.TabName == ref {
			return n, true
		}
	}
	lower := strings.ToLower(ref)
	var matched *WorktreeNode
	for _, n := range s.nodes {
		if strings.ToLower(n.Name) == lower {
			if matched != nil && !n.Archived && matched.Archived {
				copyN := n
				matched = &copyN
			} else if matched == nil {
				copyN := n
				matched = &copyN
			}
		}
	}
	if matched != nil {
		return *matched, true
	}
	return WorktreeNode{}, false
}

// Upsert inserts or updates a node and persists state.json atomically.
func (s *Store) Upsert(n WorktreeNode) (WorktreeNode, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	if n.ID == "" {
		n.ID = NewNodeID()
	}
	if n.OwnerID == "" {
		n.OwnerID = "delta-mux-" + n.ID
	}
	if existing, ok := s.nodes[n.ID]; ok {
		if n.CreatedAt.IsZero() {
			n.CreatedAt = existing.CreatedAt
		}
	} else if n.CreatedAt.IsZero() {
		n.CreatedAt = now
	}
	n.UpdatedAt = now
	s.nodes[n.ID] = n
	if err := s.saveLocked(); err != nil {
		return WorktreeNode{}, err
	}
	return n, nil
}

// SetArchived marks a node archived or unarchived (delta-mux never destructively deletes nodes).
func (s *Store) SetArchived(id string, archived bool) (WorktreeNode, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, ok := s.nodes[id]
	if !ok {
		return WorktreeNode{}, fmt.Errorf("worktree %q not found", id)
	}
	n.Archived = archived
	n.UpdatedAt = time.Now().UTC()
	s.nodes[id] = n
	if err := s.saveLocked(); err != nil {
		return WorktreeNode{}, err
	}
	return n, nil
}

func (s *Store) resolveIDLocked(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	if _, ok := s.nodes[ref]; ok {
		return ref
	}
	for id, n := range s.nodes {
		if n.ThreadID == ref || n.TabName == ref {
			return id
		}
	}
	lower := strings.ToLower(ref)
	var targetID string
	for id, n := range s.nodes {
		if strings.ToLower(n.Name) == lower {
			targetID = id
			if !n.Archived {
				break
			}
		}
	}
	return targetID
}

// RecordSession records or refreshes an AgentSession on the node identified by ref.
func (s *Store) RecordSession(ref string, sess AgentSession) (WorktreeNode, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return WorktreeNode{}, fmt.Errorf("worktree reference is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	targetID := s.resolveIDLocked(ref)
	if targetID == "" {
		return WorktreeNode{}, fmt.Errorf("worktree %q not found", ref)
	}
	n := s.nodes[targetID]
	if !n.RecordSession(sess, DefaultMaxNodeSessions) {
		return WorktreeNode{}, fmt.Errorf("session id and agent are required")
	}
	n.UpdatedAt = time.Now().UTC()
	s.nodes[targetID] = n
	if err := s.saveLocked(); err != nil {
		return WorktreeNode{}, err
	}
	return n, nil
}

// HideSessions logically hides the given sessions on the node identified by ref.
func (s *Store) HideSessions(ref string, items []AgentSession) (WorktreeNode, int, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return WorktreeNode{}, 0, fmt.Errorf("worktree reference is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	targetID := s.resolveIDLocked(ref)
	if targetID == "" {
		return WorktreeNode{}, 0, fmt.Errorf("worktree %q not found", ref)
	}
	n := s.nodes[targetID]
	hidden := n.HideSessions(items)
	if hidden == 0 {
		return n, 0, nil
	}
	n.UpdatedAt = time.Now().UTC()
	s.nodes[targetID] = n
	if err := s.saveLocked(); err != nil {
		return WorktreeNode{}, 0, err
	}
	return n, hidden, nil
}

// ChildrenOf returns direct children of parentID.
func (s *Store) ChildrenOf(parentID string, includeArchived bool) []WorktreeNode {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []WorktreeNode
	for _, n := range s.nodes {
		if n.ParentID != parentID {
			continue
		}
		if !includeArchived && n.Archived {
			continue
		}
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out
}
