package handoff

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/FinleyGe/delta-mux/internal/delta"
	"github.com/FinleyGe/delta-mux/internal/store"
)

const maxTranscriptChars = 4000

// GenerateOptions describes inputs for generating a fork handoff markdown file.
type GenerateOptions struct {
	HandoffDir string
	Parent     store.WorktreeNode
	Child      store.WorktreeNode
	Prompt     string
	Delta      *delta.Client
}

// Generate writes <HandoffDir>/<Child.ID>.md containing parent metadata, optional user prompt,
// parent git working tree summary, and best-effort parent Delta thread summary.
func Generate(ctx context.Context, opts GenerateOptions) (string, error) {
	if err := os.MkdirAll(opts.HandoffDir, 0o755); err != nil {
		return "", fmt.Errorf("create handoff dir: %w", err)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "# Worktree Fork Handoff: %s\n\n", opts.Child.Name)
	b.WriteString("## Worktree Metadata\n\n")
	childWTs := opts.Child.EffectiveWorktrees()
	if len(childWTs) > 1 {
		fmt.Fprintf(&b, "- **Repositories (%d)**: `%s`\n", len(childWTs), opts.Child.RepoSummary())
	} else {
		fmt.Fprintf(&b, "- **Repository**: `%s`\n", opts.Child.RepoName)
	}
	fmt.Fprintf(&b, "- **Parent Worktree**: `%s` (`%s`)\n", opts.Parent.Name, opts.Parent.ThreadID)
	fmt.Fprintf(&b, "- **Child Worktree**: `%s` (`%s`)\n", opts.Child.Name, opts.Child.ThreadID)
	if len(childWTs) > 1 {
		b.WriteString("- **Attached Worktrees**:\n")
		for _, wt := range childWTs {
			line := fmt.Sprintf("  - `%s`", wt.RepoName)
			if wt.WorktreeRef != "" {
				line += fmt.Sprintf(" (ref `%s`)", wt.WorktreeRef)
			}
			if wt.MountDir != "" {
				line += fmt.Sprintf(" → `%s`", wt.MountDir)
			}
			b.WriteString(line + "\n")
		}
	} else {
		if opts.Child.WorktreeRef != "" {
			fmt.Fprintf(&b, "- **Isolated Timeline Ref**: `%s`\n", opts.Child.WorktreeRef)
		}
		if opts.Child.MountDir != "" {
			fmt.Fprintf(&b, "- **Mount Directory**: `%s`\n", opts.Child.MountDir)
		}
	}
	fmt.Fprintf(&b, "- **Forked At**: %s\n\n", time.Now().UTC().Format(time.RFC3339))

	if prompt := strings.TrimSpace(opts.Prompt); prompt != "" {
		b.WriteString("## Subtask Goal\n\n")
		b.WriteString(prompt)
		b.WriteString("\n\n")
	}

	parentWTs := opts.Parent.EffectiveWorktrees()
	type snapEntry struct {
		repo     string
		status   string
		diffStat string
	}
	var snaps []snapEntry
	for _, wt := range parentWTs {
		if wt.MountDir == "" {
			continue
		}
		if status, diffStat := gitContext(ctx, wt.MountDir); status != "" || diffStat != "" {
			snaps = append(snaps, snapEntry{repo: wt.RepoName, status: status, diffStat: diffStat})
		}
	}
	if len(snaps) > 0 {
		b.WriteString("## Parent Working Tree Snapshot\n\n")
		for _, sn := range snaps {
			if len(parentWTs) > 1 && sn.repo != "" {
				fmt.Fprintf(&b, "### %s\n\n", sn.repo)
			}
			if sn.status != "" {
				b.WriteString("```text\n")
				b.WriteString(sn.status)
				b.WriteString("\n```\n\n")
			}
			if sn.diffStat != "" {
				b.WriteString("```text\n")
				b.WriteString(sn.diffStat)
				b.WriteString("\n```\n\n")
			}
		}
	}

	if opts.Delta != nil && opts.Parent.ThreadID != "" {
		sumCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		entry, err := opts.Delta.ThreadShowSummarize(sumCtx, opts.Parent.ThreadID)
		cancel()
		if err == nil {
			transcript := strings.TrimSpace(entry.Transcript)
			if transcript != "" {
				if len(transcript) > maxTranscriptChars {
					transcript = transcript[:maxTranscriptChars] + "\n\n... (truncated; run `delta thread show " + opts.Parent.ThreadID + " --format summarize` for full transcript)"
				}
				b.WriteString("## Parent Thread Context\n\n")
				b.WriteString(transcript)
				b.WriteString("\n")
			}
		}
	}

	outPath := filepath.Join(opts.HandoffDir, opts.Child.ID+".md")
	if err := os.WriteFile(outPath, []byte(b.String()), 0o644); err != nil {
		return "", fmt.Errorf("write handoff file: %w", err)
	}
	return outPath, nil
}

func gitContext(ctx context.Context, dir string) (string, string) {
	gCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	status := runGit(gCtx, dir, "--no-optional-locks", "status", "--short")
	diffStat := runGit(gCtx, dir, "--no-optional-locks", "diff", "--stat")
	return status, diffStat
}

func runGit(ctx context.Context, dir string, args ...string) string {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return ""
	}
	return strings.TrimSpace(out.String())
}

// BuildConflictPrompt constructs a concise ready-to-paste conflict resolution prompt
// for the agent running in the parent worktree tab.
func BuildConflictPrompt(child, parent store.WorktreeNode, conflicts []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "I merged forked worktree %q (%s) into %q (%s) and Delta wrote conflict markers in the following files:\n\n",
		child.Name, child.ThreadID, parent.Name, parent.ThreadID)
	for _, p := range conflicts {
		fmt.Fprintf(&b, "- `%s`\n", p)
	}
	b.WriteString("\nPlease inspect the conflict markers (`<<<<<<<`, `=======`, `>>>>>>>`) in each listed file, preserve the intended changes from both worktrees cleanly, and run the relevant checks/tests to verify.")
	return b.String()
}

// BuildMergeMessage constructs the cross-thread notice sent to the parent thread
// after merging a forked child worktree.
func BuildMergeMessage(child, parent store.WorktreeNode, files []string, conflicts []string) string {
	if len(conflicts) > 0 {
		return BuildConflictPrompt(child, parent, conflicts)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Merged forked worktree %q (%s) into %q (%s).",
		child.Name, child.ThreadID, parent.Name, parent.ThreadID)
	if len(files) > 0 {
		b.WriteString("\n\nChanged files:\n")
		const maxFiles = 30
		for i, f := range files {
			if i >= maxFiles {
				fmt.Fprintf(&b, "- ... and %d more file(s)\n", len(files)-maxFiles)
				break
			}
			fmt.Fprintf(&b, "- `%s`\n", f)
		}
	}
	return b.String()
}
