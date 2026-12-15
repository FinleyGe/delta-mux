package delta

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// Client wraps invocations to the `delta` CLI binary.
type Client struct {
	BinPath string
	Env     []string
}

// CleanEnv strips Delta thread-scoping environment variables that would otherwise
// cause `delta thread show` or `delta thread list` to scope or exclude the caller thread.
func CleanEnv(environ []string) []string {
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		if strings.HasPrefix(kv, "DELTA_CURRENT_THREAD_ID=") ||
			strings.HasPrefix(kv, "DELTA_CLI_INTEGRATION=") ||
			strings.HasPrefix(kv, "DELTA_THREAD_TITLE=") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// FindBinary locates the `delta` executable.
func FindBinary() (string, error) {
	if envBin := strings.TrimSpace(os.Getenv("DELTA_BIN")); envBin != "" {
		if info, err := os.Stat(envBin); err == nil && !info.IsDir() {
			return envBin, nil
		}
		return "", fmt.Errorf("DELTA_BIN %q is not a valid file", envBin)
	}
	if p, err := exec.LookPath("delta"); err == nil {
		return p, nil
	}
	home, _ := os.UserHomeDir()
	candidates := []string{
		"/Applications/Delta.app/Contents/MacOS/delta",
		filepath.Join(home, ".local", "bin", "delta"),
		"/opt/homebrew/bin/delta",
		"/usr/local/bin/delta",
	}
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if info, err := os.Stat(c); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return c, nil
		}
	}
	return "", fmt.Errorf("delta CLI binary not found (checked DELTA_BIN, PATH, /Applications/Delta.app, ~/.local/bin, /opt/homebrew/bin)")
}

// NewClient constructs a Client using FindBinary when binPath is empty.
func NewClient(binPath string) (*Client, error) {
	if strings.TrimSpace(binPath) == "" {
		var err error
		binPath, err = FindBinary()
		if err != nil {
			return nil, err
		}
	}
	return &Client{BinPath: binPath}, nil
}

func (c *Client) effectiveEnv() []string {
	base := CleanEnv(os.Environ())
	if len(c.Env) > 0 {
		base = append(base, c.Env...)
	}
	return base
}

func (c *Client) run(ctx context.Context, dir string, args ...string) ([]byte, []byte, error) {
	return c.runWithStdin(ctx, dir, nil, args...)
}

func (c *Client) runWithStdin(ctx context.Context, dir string, stdin []byte, args ...string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, c.BinPath, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = c.effectiveEnv()
	if len(stdin) > 0 {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil && err != nil {
		return stdout.Bytes(), stderr.Bytes(), &CommandError{
			Code:    "timeout",
			Message: fmt.Sprintf("delta %s timed out or cancelled: %v", strings.Join(args, " "), ctx.Err()),
		}
	}
	if err != nil {
		return stdout.Bytes(), stderr.Bytes(), SanitizeCLIError("delta "+strings.Join(args, " "), stdout.Bytes(), stderr.Bytes(), err)
	}
	return stdout.Bytes(), stderr.Bytes(), nil
}

func (c *Client) runJSON(ctx context.Context, dir string, args ...string) ([]byte, []byte, error) {
	return c.runJSONWithStdin(ctx, dir, nil, args...)
}

func (c *Client) runJSONWithStdin(ctx context.Context, dir string, stdin []byte, args ...string) ([]byte, []byte, error) {
	fullArgs := append([]string{"--json"}, args...)
	stdout, stderr, err := c.runWithStdin(ctx, dir, stdin, fullArgs...)
	if err != nil {
		return stdout, stderr, err
	}
	if ce := extractEnvelopeError(stdout); ce != nil {
		return stdout, stderr, ce
	}
	return stdout, stderr, nil
}

// Contract runs `delta --json thread contract`.
func (c *Client) Contract(ctx context.Context) (Contract, error) {
	out, _, err := c.runJSON(ctx, "", "thread", "contract")
	if err != nil {
		return Contract{}, err
	}
	var res Contract
	if err := json.Unmarshal(bytes.TrimSpace(out), &res); err != nil {
		return Contract{}, fmt.Errorf("decode thread contract: %w", err)
	}
	return res, nil
}

// WorktreeCreate runs `delta --json worktree create <repoDir> [revision]`.
func (c *Client) WorktreeCreate(ctx context.Context, repoDir, revision string) (WorktreeCreateResult, error) {
	args := []string{"worktree", "create", repoDir}
	if strings.TrimSpace(revision) != "" {
		args = append(args, strings.TrimSpace(revision))
	}
	out, _, err := c.runJSON(ctx, "", args...)
	if err != nil {
		return WorktreeCreateResult{}, err
	}
	var res WorktreeCreateResult
	if err := json.Unmarshal(bytes.TrimSpace(out), &res); err != nil {
		return WorktreeCreateResult{}, fmt.Errorf("decode worktree create: %w", err)
	}
	if res.Reference == "" {
		return WorktreeCreateResult{}, fmt.Errorf("worktree create returned empty reference")
	}
	return res, nil
}

// WorktreeAttach runs `delta --json worktree attach <reference> --thread <threadID>`.
func (c *Client) WorktreeAttach(ctx context.Context, reference, threadID string) (GenericResult, error) {
	out, _, err := c.runJSON(ctx, "", "worktree", "attach", reference, "--thread", threadID)
	if err != nil {
		return nil, err
	}
	return decodeGenericOrEmpty(out), nil
}

// WorktreeDetach runs `delta --json worktree detach <reference> --thread <threadID>`.
func (c *Client) WorktreeDetach(ctx context.Context, reference, threadID string) (GenericResult, error) {
	out, _, err := c.runJSON(ctx, "", "worktree", "detach", reference, "--thread", threadID)
	if err != nil {
		return nil, err
	}
	return decodeGenericOrEmpty(out), nil
}

// WorktreeList runs `delta --json worktree list [--thread <threadID>]`.
func (c *Client) WorktreeList(ctx context.Context, threadID string) (WorktreeListResult, error) {
	args := []string{"worktree", "list"}
	if strings.TrimSpace(threadID) != "" {
		args = append(args, "--thread", strings.TrimSpace(threadID))
	}
	out, _, err := c.runJSON(ctx, "", args...)
	if err != nil {
		return WorktreeListResult{}, err
	}
	var res WorktreeListResult
	if err := json.Unmarshal(bytes.TrimSpace(out), &res); err != nil {
		return WorktreeListResult{}, fmt.Errorf("decode worktree list: %w", err)
	}
	return res, nil
}

// WorktreeDiffMerge runs `delta --json worktree diff --merge <sourceRef> <destRef>`.
// Note: `--merge` takes the source (child) ref, positional arg is the destination (parent) ref.
func (c *Client) WorktreeDiffMerge(ctx context.Context, sourceRef, destRef string) (WorktreeDiffResult, error) {
	out, _, err := c.runJSON(ctx, "", "worktree", "diff", "--merge", sourceRef, destRef)
	if err != nil {
		return WorktreeDiffResult{}, err
	}
	var res WorktreeDiffResult
	if err := json.Unmarshal(bytes.TrimSpace(out), &res); err != nil {
		return WorktreeDiffResult{}, fmt.Errorf("decode worktree diff: %w", err)
	}
	return res, nil
}

// WorktreeMerge runs `delta --json worktree merge <sourceRef> --into <destRef>`.
func (c *Client) WorktreeMerge(ctx context.Context, sourceRef, destRef string) (GenericResult, error) {
	out, _, err := c.runJSON(ctx, "", "worktree", "merge", sourceRef, "--into", destRef)
	if err != nil {
		return nil, err
	}
	return decodeGenericOrEmpty(out), nil
}

// OrgList runs `delta --json org list`.
func (c *Client) OrgList(ctx context.Context) (OrgListResult, error) {
	out, _, err := c.runJSON(ctx, "", "org", "list")
	if err != nil {
		return OrgListResult{}, err
	}
	var res OrgListResult
	if err := json.Unmarshal(bytes.TrimSpace(out), &res); err != nil {
		return OrgListResult{}, fmt.Errorf("decode org list: %w", err)
	}
	return res, nil
}

// CurrentOrgID returns the currently active Delta organization ID, falling back to the first organization.
func (c *Client) CurrentOrgID(ctx context.Context) (string, error) {
	res, err := c.OrgList(ctx)
	if err != nil {
		return "", err
	}
	for _, org := range res.Organizations {
		if org.Current && strings.TrimSpace(org.ID) != "" {
			return strings.TrimSpace(org.ID), nil
		}
	}
	for _, org := range res.Organizations {
		if strings.TrimSpace(org.ID) != "" {
			return strings.TrimSpace(org.ID), nil
		}
	}
	return "", nil
}

// ThreadCreate runs `delta --json thread create --title <title> [--organization <org> --visibility <vis>]`.
// Delta CLI requires `--organization` whenever `--visibility` is supplied, so when visibility is set
// and organization is empty, CurrentOrgID is resolved automatically.
func (c *Client) ThreadCreate(ctx context.Context, title, visibility, organization string) (ThreadCreateResult, error) {
	args := []string{"thread", "create"}
	if strings.TrimSpace(title) != "" {
		args = append(args, "--title", strings.TrimSpace(title))
	}
	vis := strings.TrimSpace(visibility)
	org := strings.TrimSpace(organization)
	if vis != "" {
		if org == "" {
			if resolved, err := c.CurrentOrgID(ctx); err == nil && resolved != "" {
				org = resolved
			}
		}
		if org != "" {
			args = append(args, "--organization", org, "--visibility", vis)
		}
	} else if org != "" {
		args = append(args, "--organization", org)
	}
	out, _, err := c.runJSON(ctx, "", args...)
	if err != nil {
		return ThreadCreateResult{}, err
	}
	var res ThreadCreateResult
	if err := json.Unmarshal(bytes.TrimSpace(out), &res); err != nil {
		return ThreadCreateResult{}, fmt.Errorf("decode thread create: %w", err)
	}
	if res.EffectiveThreadID() == "" {
		return ThreadCreateResult{}, fmt.Errorf("thread create returned empty thread_id")
	}
	return res, nil
}

// ThreadForkSubthread runs `delta --json thread fork --subthread --name <name> <parentThreadID>`.
// Explicitly NEVER passes `--shared-worktrees` so each worktree item gets its own isolated timeline.
func (c *Client) ThreadForkSubthread(ctx context.Context, parentThreadID, name string) (ThreadForkResult, error) {
	args := []string{"thread", "fork", "--subthread"}
	if strings.TrimSpace(name) != "" {
		args = append(args, "--name", strings.TrimSpace(name))
	}
	args = append(args, parentThreadID)
	out, _, err := c.runJSON(ctx, "", args...)
	if err != nil {
		return ThreadForkResult{}, err
	}
	var res ThreadForkResult
	if err := json.Unmarshal(bytes.TrimSpace(out), &res); err != nil {
		return ThreadForkResult{}, fmt.Errorf("decode thread fork: %w", err)
	}
	if res.EffectiveThreadID() == "" {
		return ThreadForkResult{}, fmt.Errorf("thread fork returned empty thread_id")
	}
	return res, nil
}

// ThreadMerge runs `delta --json thread merge --into <destThreadID> <sourceThreadID>`.
func (c *Client) ThreadMerge(ctx context.Context, sourceThreadID, destThreadID string) (GenericResult, error) {
	out, _, err := c.runJSON(ctx, "", "thread", "merge", "--into", destThreadID, sourceThreadID)
	if err != nil {
		return nil, err
	}
	return decodeGenericOrEmpty(out), nil
}

// ThreadSend runs `delta --json thread send [--from <fromThreadID>] <toThreadID> <message>`.
func (c *Client) ThreadSend(ctx context.Context, fromThreadID, toThreadID, message string) (GenericResult, error) {
	args := []string{"thread", "send"}
	if strings.TrimSpace(fromThreadID) != "" {
		args = append(args, "--from", fromThreadID)
	}
	args = append(args, toThreadID, message)
	out, _, err := c.runJSON(ctx, "", args...)
	if err != nil {
		return nil, err
	}
	return decodeGenericOrEmpty(out), nil
}

// ThreadArchive runs `delta --json thread archive <threadID>`.
func (c *Client) ThreadArchive(ctx context.Context, threadID string) (GenericResult, error) {
	out, _, err := c.runJSON(ctx, "", "thread", "archive", threadID)
	if err != nil {
		return nil, err
	}
	return decodeGenericOrEmpty(out), nil
}

// ThreadUnarchive runs `delta --json thread unarchive <threadID>`.
func (c *Client) ThreadUnarchive(ctx context.Context, threadID string) (GenericResult, error) {
	out, _, err := c.runJSON(ctx, "", "thread", "unarchive", threadID)
	if err != nil {
		return nil, err
	}
	return decodeGenericOrEmpty(out), nil
}

// ThreadUpdateTitle updates a Delta thread's title by appending a session-scoped
// `session_info_update` schema-1 record via `delta --json thread status` and `delta --json thread append`.
func (c *Client) ThreadUpdateTitle(ctx context.Context, threadID, title string) error {
	threadID = strings.TrimSpace(threadID)
	title = strings.TrimSpace(title)
	if threadID == "" || title == "" {
		return fmt.Errorf("thread_id and title are required")
	}
	const source = "delta-mux"
	externalID := "title-sync-" + threadID

	statusOut, _, err := c.runJSON(ctx, "", "thread", "status", threadID, "--source", source, "--external-id", externalID)
	if err != nil {
		return err
	}
	var st ThreadStatusResult
	if err := json.Unmarshal(bytes.TrimSpace(statusOut), &st); err != nil {
		return fmt.Errorf("decode thread status: %w", err)
	}
	nextSeq := 1
	if st.Producer != nil && st.Producer.NextSequence >= 1 {
		nextSeq = st.Producer.NextSequence
	}

	record := map[string]any{
		"schemaVersion": 1,
		"sequence":      nextSeq,
		"update": map[string]any{
			"sessionUpdate": "session_info_update",
			"title":         title,
		},
	}
	payload, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("encode session_info_update: %w", err)
	}
	payload = append(payload, '\n')

	appendOut, _, err := c.runJSONWithStdin(ctx, "", payload, "thread", "append", threadID,
		"--source", source, "--external-id", externalID, "--acknowledge", "local")
	if err != nil {
		return err
	}
	line := bytes.TrimSpace(appendOut)
	if idx := bytes.IndexByte(line, '\n'); idx >= 0 {
		line = bytes.TrimSpace(line[:idx])
	}
	if len(line) > 0 {
		var receipt ThreadAppendReceipt
		if err := json.Unmarshal(line, &receipt); err == nil {
			disp := receipt.Disposition
			if disp == "" {
				disp = receipt.Status
			}
			if disp != "" && disp != "recorded" && disp != "duplicate" {
				return fmt.Errorf("delta thread append unexpected disposition %q", disp)
			}
		}
	}
	return nil
}

// ThreadShowSummarize runs `delta --json thread show <threadID> --format summarize`.
// Handles both JSON array (`[]ThreadShowEntry`) and single object payloads.
func (c *Client) ThreadShowSummarize(ctx context.Context, threadID string) (ThreadShowEntry, error) {
	out, _, err := c.runJSON(ctx, "", "thread", "show", threadID, "--format", "summarize")
	if err != nil {
		return ThreadShowEntry{}, err
	}
	trimmed := bytes.TrimSpace(out)
	if len(trimmed) == 0 {
		return ThreadShowEntry{}, nil
	}
	if trimmed[0] == '[' {
		var list []ThreadShowEntry
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return ThreadShowEntry{}, fmt.Errorf("decode thread show array: %w", err)
		}
		if len(list) == 0 {
			return ThreadShowEntry{}, nil
		}
		return list[0], nil
	}
	var entry ThreadShowEntry
	if err := json.Unmarshal(trimmed, &entry); err != nil {
		return ThreadShowEntry{}, fmt.Errorf("decode thread show object: %w", err)
	}
	return entry, nil
}

// ThreadList runs `delta --json thread list`.
func (c *Client) ThreadList(ctx context.Context) ([]ThreadListItem, error) {
	out, _, err := c.runJSON(ctx, "", "thread", "list")
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(out)
	if len(trimmed) == 0 {
		return nil, nil
	}
	var list []ThreadListItem
	if err := json.Unmarshal(trimmed, &list); err == nil {
		return list, nil
	}
	var wrapped struct {
		Threads []ThreadListItem `json:"threads"`
	}
	if err := json.Unmarshal(trimmed, &wrapped); err != nil {
		return nil, fmt.Errorf("decode thread list: %w", err)
	}
	return wrapped.Threads, nil
}

// ThreadTree runs `delta --json thread tree [--cursor <cursor>] <threadID>`.
func (c *Client) ThreadTree(ctx context.Context, threadID string, cursor int) (ThreadTreeResult, error) {
	args := []string{"thread", "tree"}
	if cursor > 0 {
		args = append(args, "--cursor", strconv.Itoa(cursor))
	}
	if strings.TrimSpace(threadID) != "" {
		args = append(args, strings.TrimSpace(threadID))
	}
	out, _, err := c.runJSON(ctx, "", args...)
	if err != nil {
		return ThreadTreeResult{}, err
	}
	var res ThreadTreeResult
	if err := json.Unmarshal(bytes.TrimSpace(out), &res); err != nil {
		return ThreadTreeResult{}, fmt.Errorf("decode thread tree: %w", err)
	}
	return res, nil
}

// ThreadTreeAll fetches all pages of `delta --json thread tree <threadID>` (capped at 20 pages).
func (c *Client) ThreadTreeAll(ctx context.Context, threadID string) (ThreadTreeResult, error) {
	const maxPages = 20
	var combined ThreadTreeResult
	cursor := 0
	for page := 0; page < maxPages; page++ {
		res, err := c.ThreadTree(ctx, threadID, cursor)
		if err != nil {
			if page > 0 {
				return combined, nil
			}
			return ThreadTreeResult{}, err
		}
		if page == 0 {
			combined = res
		} else {
			combined.Threads = append(combined.Threads, res.Threads...)
			combined.NextCursor = res.NextCursor
		}
		if res.NextCursor == nil || *res.NextCursor <= cursor {
			break
		}
		cursor = *res.NextCursor
	}
	return combined, nil
}

// Open runs `delta open <target>` WITHOUT `--json` (Delta rejects `--json` on `open`).
func (c *Client) Open(ctx context.Context, target string) error {
	normalized := NormalizeOpenTarget(target)
	if normalized == "" {
		return fmt.Errorf("open target is empty")
	}
	_, _, err := c.run(ctx, "", "open", normalized)
	return err
}

func decodeGenericOrEmpty(out []byte) GenericResult {
	trimmed := bytes.TrimSpace(out)
	if len(trimmed) == 0 {
		return GenericResult{"ok": true}
	}
	var res GenericResult
	if err := json.Unmarshal(trimmed, &res); err != nil {
		return GenericResult{"raw": string(trimmed)}
	}
	return res
}
