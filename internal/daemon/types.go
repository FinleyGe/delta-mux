package daemon

import (
	"github.com/FinleyGe/delta-mux/internal/config"
	"github.com/FinleyGe/delta-mux/internal/delta"
	"github.com/FinleyGe/delta-mux/internal/store"
)

// DaemonAPIVersion is bumped whenever daemon IPC routes or schemas change incompatibly.
// Clients automatically replace stale daemons running an older API version.
const DaemonAPIVersion = 21

// HealthResponse is returned by GET /health.
type HealthResponse struct {
	OK         bool   `json:"ok"`
	PID        int    `json:"pid"`
	APIVersion int    `json:"api_version"`
	Version    string `json:"version,omitempty"`
	Mounts     int    `json:"mounts"`
}

// GitSummary summarizes local uncommitted git state in a mounted worktree directory.
type GitSummary struct {
	Branch       string   `json:"branch,omitempty"`
	Dirty        bool     `json:"dirty"`
	ChangedCount int      `json:"changed_count"`
	ChangedFiles []string `json:"changed_files,omitempty"`
}

// RepoGitSummary pairs one attached repository's name/mount path with its git status.
type RepoGitSummary struct {
	RepoName string     `json:"repo_name"`
	MountDir string     `json:"mount_dir,omitempty"`
	Git      GitSummary `json:"git"`
}

// NodeView enriches a persisted store.WorktreeNode with live mount, mux, and git status.
type NodeView struct {
	Node         store.WorktreeNode `json:"node"`
	Mounted      bool               `json:"mounted"`
	MountPID     int                `json:"mount_pid,omitempty"`
	MountError   string             `json:"mount_error,omitempty"`
	TabOpen      bool               `json:"tab_open"`
	SessionCount int                `json:"session_count,omitempty"`
	Git          GitSummary         `json:"git"`
	RepoGit      []RepoGitSummary   `json:"repo_git,omitempty"`
}

// RepoSuggestion represents a candidate local repository for creating a new worktree.
type RepoSuggestion struct {
	Name          string `json:"name"`
	Path          string `json:"path"`
	DefaultPreset string `json:"default_preset,omitempty"`
	DefaultTag    string `json:"default_tag,omitempty"`
	Configured    bool   `json:"configured"`
}

// StateSnapshot is returned by GET /api/state.
type StateSnapshot struct {
	PID               int                            `json:"pid"`
	DataDir           string                         `json:"data_dir"`
	ConfigPath        string                         `json:"config_path,omitempty"`
	MuxName           string                         `json:"mux_name"`
	MuxSession        string                         `json:"mux_session,omitempty"`
	ZellijSession     string                         `json:"zellij_session"`
	DefaultPreset     string                         `json:"default_preset"`
	Theme             string                         `json:"theme,omitempty"`
	ResumePolicy      string                         `json:"resume_policy,omitempty"`
	Presets           map[string]config.PresetConfig `json:"presets"`
	PresetOrder       []string                       `json:"preset_order"`
	Keybindings       config.KeybindingsConfig       `json:"keybindings"`
	Repos             []RepoSuggestion               `json:"repos"`
	Nodes             []NodeView                     `json:"nodes"`
	Syncing           bool                           `json:"syncing,omitempty"`
}

// CreateWorktreeRequest configures POST /api/worktrees.
type CreateWorktreeRequest struct {
	RepoPath   string   `json:"repo_path"`
	ExtraRepos []string `json:"extra_repos,omitempty"`
	Name       string   `json:"name"`
	Tag        string   `json:"tag,omitempty"`
	Revision   string   `json:"revision,omitempty"`
	Preset     string   `json:"preset,omitempty"`
	OpenTab    bool     `json:"open_tab"`
}

// AttachRepoRequest configures POST /api/worktrees/{id}/attach.
type AttachRepoRequest struct {
	RepoPath string `json:"repo_path"`
	Revision string `json:"revision,omitempty"`
}

// DetachRepoRequest configures POST /api/worktrees/{id}/detach.
type DetachRepoRequest struct {
	WorktreeRef string `json:"worktree_ref,omitempty"`
	RepoName    string `json:"repo_name,omitempty"`
}

// OpenProjectPaneRequest configures POST /api/worktrees/{id}/pane.
type OpenProjectPaneRequest struct {
	WorktreeRef string `json:"worktree_ref,omitempty"`
	RepoName    string `json:"repo_name,omitempty"`
}

// ForkWorktreeRequest configures POST /api/worktrees/{id}/fork.
type ForkWorktreeRequest struct {
	Name    string `json:"name"`
	Tag     string `json:"tag,omitempty"`
	Prompt  string `json:"prompt,omitempty"`
	Preset  string `json:"preset,omitempty"`
	OpenTab bool   `json:"open_tab"`
}

// ActionNodeResponse returns the updated NodeView plus optional non-fatal notice.
type ActionNodeResponse struct {
	Node                 NodeView   `json:"node"`
	ArchivedChildren     []NodeView `json:"archived_children,omitempty"`
	ArchivedSubthreadIDs []string   `json:"archived_subthread_ids,omitempty"`
	TabOpened            bool       `json:"tab_opened"`
	Notice               string     `json:"notice,omitempty"`
}


// DiffResponse is returned by GET /api/worktrees/{id}/diff.
type DiffResponse struct {
	Mode       string                   `json:"mode"` // "merge" or "local"
	ChildID    string                   `json:"child_id"`
	ChildName  string                   `json:"child_name"`
	ParentID   string                   `json:"parent_id,omitempty"`
	ParentName string                   `json:"parent_name,omitempty"`
	Files      []delta.DiffFile         `json:"files,omitempty"`
	Conflicts  []string                 `json:"conflicts,omitempty"`
	Patch      string                   `json:"patch"`
	RawDiff    *delta.WorktreeDiffResult `json:"raw_diff,omitempty"`
}

// MergeResponse is returned by POST /api/worktrees/{id}/merge.
type MergeResponse struct {
	Merged         bool     `json:"merged"`
	ChildID        string   `json:"child_id"`
	ChildName      string   `json:"child_name"`
	ParentID       string   `json:"parent_id"`
	ParentName     string   `json:"parent_name"`
	ParentMountDir string   `json:"parent_mount_dir,omitempty"`
	ParentTabName  string   `json:"parent_tab_name,omitempty"`
	Conflicts      []string `json:"conflicts,omitempty"`
	ConflictPrompt string   `json:"conflict_prompt,omitempty"`
	Notice         string   `json:"notice,omitempty"`
}

// TagRequest configures POST /api/worktrees/{id}/tag.
type TagRequest struct {
	Tag string `json:"tag"`
}

// RenameRequest configures POST /api/worktrees/{id}/rename.
type RenameRequest struct {
	Name string `json:"name,omitempty"`
	Auto bool   `json:"auto,omitempty"`
}


// PresetRequest configures POST /api/worktrees/{id}/preset.
type PresetRequest struct {
	Preset string `json:"preset"`
}

// ConfigResponse is returned by GET /api/config and POST /api/config.
type ConfigResponse struct {
	ConfigPath string        `json:"config_path"`
	Config     config.Config `json:"config"`
}

// UpdateConfigRequest configures POST /api/config.
type UpdateConfigRequest struct {
	DefaultPreset string                         `json:"default_preset,omitempty"`
	Theme         string                         `json:"theme,omitempty"`
	ResumePolicy  string                         `json:"resume_policy,omitempty"`
	Presets       map[string]config.PresetConfig `json:"presets,omitempty"`
}

// FocusWorktreeRequest configures POST /api/worktrees/{id}/focus (body is optional).
type FocusWorktreeRequest struct {
	SessionID         string `json:"session_id,omitempty"`
	Agent             string `json:"agent,omitempty"`
	MountDir          string `json:"mount_dir,omitempty"`
	NewSession        bool   `json:"new_session,omitempty"`
	ResumeLast        bool   `json:"resume_last,omitempty"`
	OpenPaneIfTabOpen bool   `json:"open_pane_if_tab_open,omitempty"`
}

// SessionsResponse is returned by GET /api/worktrees/{id}/sessions.
type SessionsResponse struct {
	NodeID       string               `json:"node_id"`
	NodeName     string               `json:"node_name"`
	Mounted      bool                 `json:"mounted"`
	ResumePolicy string               `json:"resume_policy"`
	Sessions     []store.AgentSession `json:"sessions"`
}

// RecordSessionRequest configures POST /api/worktrees/{id}/sessions.
type RecordSessionRequest struct {
	ID       string `json:"id"`
	Agent    string `json:"agent"`
	Title    string `json:"title,omitempty"`
	MountDir string `json:"mount_dir,omitempty"`
	Source   string `json:"source,omitempty"`
}

// HideSessionsRequest configures DELETE /api/worktrees/{id}/sessions.
// When All is true, all currently visible sessions for the worktree are logically hidden.
type HideSessionsRequest struct {
	ID    string `json:"id,omitempty"`
	Agent string `json:"agent,omitempty"`
	All   bool   `json:"all,omitempty"`
}

// HideSessionsResponse is returned by DELETE /api/worktrees/{id}/sessions.
type HideSessionsResponse struct {
	Hidden   int                  `json:"hidden"`
	Sessions []store.AgentSession `json:"sessions"`
}

// AdoptRequest configures POST /api/adopt.
type AdoptRequest struct {
	ThreadID string `json:"thread_id"`
	Name     string `json:"name,omitempty"`
	Tag      string `json:"tag,omitempty"`
	Preset   string `json:"preset,omitempty"`
	OpenTab  bool   `json:"open_tab"`
}

// SyncResponse is returned by POST /api/sync.
type SyncResponse struct {
	Synced int `json:"synced"`
	Total  int `json:"total"`
}
