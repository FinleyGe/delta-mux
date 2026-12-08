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

// WorktreeNode represents one sidebar item in delta-mux.
// Every item maps 1:1 to a Delta thread and its isolated Delta worktree timeline.
type WorktreeNode struct {
	ID          string    `json:"id"`
	ParentID    string    `json:"parent_id,omitempty"`
	Name        string    `json:"name"`
	RepoName    string    `json:"repo_name"`
	RepoPath    string    `json:"repo_path,omitempty"`
	Tag         string    `json:"tag,omitempty"`
	ThreadID    string    `json:"thread_id"`
	WorktreeRef string    `json:"worktree_ref"`
	OwnerID     string    `json:"owner_id"`
	MountDir    string    `json:"mount_dir,omitempty"`
	TabName     string    `json:"tab_name,omitempty"`
	TabID       string    `json:"tab_id,omitempty"`
	Preset      string    `json:"preset,omitempty"`
	HandoffFile string    `json:"handoff_file,omitempty"`
	Source      string    `json:"source,omitempty"`     // "local" (created/forked here) or "synced" (imported from Delta)
	AutoMount   bool      `json:"auto_mount,omitempty"` // true for active delta-mux worktrees; false for lazy on-demand synced worktrees
	Archived    bool      `json:"archived"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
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

// NewNodeID returns a short unique identifier like "wt_a1b2c3d4".
func NewNodeID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return "wt_" + hex.EncodeToString(b[:])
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

// LogPath returns the daemon log file path.
func LogPath(dataDir string) string {
	return filepath.Join(dataDir, "daemon.log")
}

// HandoffDir returns the directory storing generated fork handoff markdown files.
func HandoffDir(dataDir string) string {
	return filepath.Join(dataDir, "handoffs")
}

// LauncherDir returns the directory storing generated Zellij tab launcher scripts.
func LauncherDir(dataDir string) string {
	return filepath.Join(dataDir, "launchers")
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
