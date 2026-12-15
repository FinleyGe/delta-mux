package delta

import (
	"encoding/json"
	"fmt"
	"strings"
)

const (
	// MinContractVersion is the minimum Delta CLI thread contract supported.
	MinContractVersion = 8
	// MaxContractVersion is the maximum Delta CLI thread contract tested against.
	MaxContractVersion = 20
)

// Contract represents `delta --json thread contract`.
type Contract struct {
	Operation string `json:"operation"`
	Min       int    `json:"min"`
	Max       int    `json:"max"`
}

// ValidateContract ensures the installed Delta CLI is compatible.
func ValidateContract(c Contract) error {
	if c.Operation != "contract" || c.Min < 0 || c.Max < c.Min {
		return fmt.Errorf("unexpected thread contract payload: %+v", c)
	}
	if c.Max < MinContractVersion {
		return fmt.Errorf("installed Delta CLI contract max (%d) is older than supported min (%d); please update Delta", c.Max, MinContractVersion)
	}
	if c.Min > MaxContractVersion {
		return fmt.Errorf("installed Delta CLI contract min (%d) is newer than supported max (%d); please update delta-mux", c.Min, MaxContractVersion)
	}
	return nil
}

// CommandError mirrors Delta CLI's typed JSON error envelope.
type CommandError struct {
	Code         string `json:"code"`
	Reason       string `json:"reason,omitempty"`
	Message      string `json:"message"`
	Retryable    *bool  `json:"retryable,omitempty"`
	RetryAfterMs *int64 `json:"retry_after_ms,omitempty"`
}

func (e *CommandError) Error() string {
	if e == nil {
		return ""
	}
	label := e.Code
	if e.Reason != "" && e.Reason != e.Code {
		label = fmt.Sprintf("%s (%s)", e.Code, e.Reason)
	}
	if label == "" {
		return e.Message
	}
	return fmt.Sprintf("%s: %s", label, e.Message)
}

// WorktreeCreateResult represents `delta --json worktree create`.
type WorktreeCreateResult struct {
	Operation string `json:"operation,omitempty"`
	Reference string `json:"reference"`
}

// ThreadCreateResult represents `delta --json thread create`.
type ThreadCreateResult struct {
	Operation string `json:"operation,omitempty"`
	ThreadID  string `json:"thread_id"`
	ID        string `json:"id,omitempty"`
	Reference string `json:"reference,omitempty"`
}

// EffectiveThreadID returns whichever thread ID field Delta populated.
func (r ThreadCreateResult) EffectiveThreadID() string {
	if r.ThreadID != "" {
		return r.ThreadID
	}
	return r.ID
}

// ThreadForkResult represents `delta --json thread fork`.
type ThreadForkResult struct {
	Operation string `json:"operation,omitempty"`
	ThreadID  string `json:"thread_id"`
	ID        string `json:"id,omitempty"`
	Reference string `json:"reference,omitempty"`
}

// EffectiveThreadID returns whichever thread ID field Delta populated.
func (r ThreadForkResult) EffectiveThreadID() string {
	if r.ThreadID != "" {
		return r.ThreadID
	}
	return r.ID
}

// MountedWorktree represents one mounted repo entry in `delta --json thread mount`.
type MountedWorktree struct {
	Reference string `json:"reference"`
	Name      string `json:"name"`
	Directory string `json:"directory"`
	State     string `json:"state"`
}

// MountedThread represents the ready JSON line emitted by `delta --json thread mount`.
type MountedThread struct {
	Operation string            `json:"operation"`
	ThreadID  string            `json:"thread_id"`
	Owner     string            `json:"owner"`
	Directory string            `json:"directory"`
	Worktrees []MountedWorktree `json:"worktrees"`
}

// PrimaryWorktreeDir returns the mounted repository directory when available,
// falling back to the thread mount root directory.
func (m MountedThread) PrimaryWorktreeDir() string {
	for _, wt := range m.Worktrees {
		if strings.TrimSpace(wt.Directory) != "" {
			return wt.Directory
		}
	}
	return m.Directory
}

// WorktreeDirectory describes one checkout directory listed by `delta worktree list`.
type WorktreeDirectory struct {
	Directory string   `json:"directory"`
	State     string   `json:"state"`
	Error     *string  `json:"error"`
	Owners    []string `json:"owners"`
}

// WorktreeListEntry represents one item in `worktrees` from `delta --json worktree list`.
type WorktreeListEntry struct {
	WorktreeID  *string             `json:"worktree_id"`
	Reference   string              `json:"reference"`
	Repository  string              `json:"repository"`
	Timeline    string              `json:"timeline"`
	Directories []WorktreeDirectory `json:"directories"`
}

// ManagedCheckout represents one entry in `managed_checkouts` from `delta --json worktree list`.
type ManagedCheckout struct {
	Directory string  `json:"directory"`
	Reference string  `json:"reference"`
	ThreadID  *string `json:"thread_id"`
}

// WorktreeListResult represents `delta --json worktree list [--thread <id>]`.
type WorktreeListResult struct {
	Operation        string              `json:"operation"`
	Worktrees        []WorktreeListEntry `json:"worktrees"`
	ManagedCheckouts []ManagedCheckout   `json:"managed_checkouts"`
}

// DiffFileContent describes line counts for a changed file.
type DiffFileContent struct {
	Kind    string `json:"kind"`
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
}

// DiffFile describes one changed file in `delta --json worktree diff --merge`.
type DiffFile struct {
	Path        string           `json:"path"`
	RenamedFrom *string          `json:"renamed_from"`
	Status      string           `json:"status"`
	Content     *DiffFileContent `json:"content"`
}

// WorktreeDiffResult matches `delta --json worktree diff --merge <source> <dest>`.
type WorktreeDiffResult struct {
	Operation               string     `json:"operation"`
	Source                  string     `json:"source"`
	Destination             string     `json:"destination"`
	SourceVersion           string     `json:"source_version"`
	DestinationVersion      string     `json:"destination_version"`
	Files                   []DiffFile `json:"files"`
	Patch                   string     `json:"patch"`
	ConflictingPaths        []string   `json:"conflicting_paths"`
	KeptDestinationGitState bool       `json:"kept_destination_git_state"`
	EditsLeftInSource       []any      `json:"edits_left_in_source"`
}

// ThreadShowEntry represents one item returned by `delta --json thread show --format summarize`.
type ThreadShowEntry struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Transcript string `json:"transcript"`
}

// ThreadListItem represents one entry returned by `delta --json thread list`.
type ThreadListItem struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Archived       bool   `json:"archived"`
	CreatedAtUTC   string `json:"created_at_utc"`
	GeneratedTitle string `json:"generated_title"`
	Summary        string `json:"summary"`
}

// ThreadTreeEntry represents one node in `delta --json thread tree`.
type ThreadTreeEntry struct {
	ID           string `json:"id"`
	ParentID     string `json:"parent_id"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	Archived     bool   `json:"archived"`
	AgentSpawned bool   `json:"agent_spawned"`
	Current      bool   `json:"current"`
}

// ThreadTreeResult represents `delta --json thread tree <threadID>`.
type ThreadTreeResult struct {
	RootID     string            `json:"root_id"`
	RootName   string            `json:"root_name"`
	CurrentID  *string           `json:"current_id"`
	Threads    []ThreadTreeEntry `json:"threads"`
	NextCursor *int              `json:"next_cursor"`
}

// Organization represents one organization returned by `delta --json org list`.
type Organization struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Current bool   `json:"current"`
}

// OrgListResult represents `delta --json org list`.
type OrgListResult struct {
	Operation     string         `json:"operation,omitempty"`
	Organizations []Organization `json:"organizations"`
}

// GenericResult holds arbitrary JSON maps for commands with flexible output.
type GenericResult map[string]any

// ThreadStatusProducer holds the producer sequence metadata returned by `delta --json thread status`.
type ThreadStatusProducer struct {
	Source       string `json:"source"`
	ExternalID   string `json:"external_id"`
	NextSequence int    `json:"next_sequence"`
}

// ThreadStatusResult represents `delta --json thread status <threadID> --source ... --external-id ...`.
type ThreadStatusResult struct {
	Operation string                `json:"operation,omitempty"`
	ThreadID  string                `json:"thread_id,omitempty"`
	Title     string                `json:"title,omitempty"`
	Producer  *ThreadStatusProducer `json:"producer,omitempty"`
}

// ThreadAppendReceipt represents one NDJSON receipt line returned by `delta --json thread append`.
type ThreadAppendReceipt struct {
	Operation    string `json:"operation,omitempty"`
	ThreadID     string `json:"thread_id,omitempty"`
	Sequence     int    `json:"sequence,omitempty"`
	NextSequence int    `json:"next_sequence,omitempty"`
	Disposition  string `json:"disposition,omitempty"`
	Status       string `json:"status,omitempty"`
	Duplicate    bool   `json:"duplicate,omitempty"`
}

// NormalizeOpenTarget converts a bare thread ID into a delta://thread/ URL.
func NormalizeOpenTarget(target string) string {
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}
	if strings.Contains(target, "://") {
		return target
	}
	return "delta://thread/" + target
}

// WorktreeBaseID extracts the base worktree UUID from a reference that may carry a `#t=<timeline>` suffix.
func WorktreeBaseID(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	if idx := strings.Index(ref, "#"); idx >= 0 {
		return strings.TrimSpace(ref[:idx])
	}
	return ref
}

func extractEnvelopeError(raw []byte) *CommandError {
	var env struct {
		Error *CommandError `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err == nil && env.Error != nil && env.Error.Code != "" {
		return env.Error
	}
	return nil
}

// SanitizeCLIError extracts Delta's structured JSON error when present.
func SanitizeCLIError(cmd string, stdout, stderr []byte, runErr error) error {
	lines := strings.Split(strings.TrimSpace(string(stdout)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		if ce := extractEnvelopeError([]byte(line)); ce != nil {
			return ce
		}
	}
	if ce := extractEnvelopeError(stdout); ce != nil {
		return ce
	}
	msg := strings.TrimSpace(string(stderr))
	if msg == "" {
		msg = strings.TrimSpace(string(stdout))
	}
	if msg == "" && runErr != nil {
		msg = runErr.Error()
	}
	return &CommandError{
		Code:    "process_failed",
		Message: fmt.Sprintf("%s failed: %s", cmd, msg),
	}
}
