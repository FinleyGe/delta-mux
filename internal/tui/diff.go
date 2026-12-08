package tui

import (
	"fmt"
	"strings"

	"github.com/FinleyGe/delta-mux/internal/daemon"
)

// FormatDiffContent renders a structured colored diff summary + unified patch
// for display in the Bubbletea viewport.
func FormatDiffContent(resp daemon.DiffResponse) string {
	var b strings.Builder

	if resp.Mode == "merge" {
		b.WriteString(styleModalTitle.Render(fmt.Sprintf("Merge Preview: %s → %s", resp.ChildName, resp.ParentName)))
	} else {
		b.WriteString(styleModalTitle.Render(fmt.Sprintf("Local Uncommitted Diff: %s", resp.ChildName)))
	}
	b.WriteString("\n\n")

	if len(resp.Conflicts) > 0 {
		b.WriteString(styleError.Render(fmt.Sprintf("⚠ %d CONFLICT(S) PREDICTED ON MERGE:", len(resp.Conflicts))))
		b.WriteString("\n")
		for _, c := range resp.Conflicts {
			b.WriteString(styleDiffDel.Render("  ! " + c))
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}

	if len(resp.Files) > 0 {
		b.WriteString(styleLabel.Render(fmt.Sprintf("Changed Files (%d):", len(resp.Files))))
		b.WriteString("\n")
		for _, f := range resp.Files {
			badge := statusBadge(f.Status)
			stat := ""
			if f.Content != nil {
				stat = fmt.Sprintf(" %s %s",
					styleDiffAdd.Render(fmt.Sprintf("+%d", f.Content.Added)),
					styleDiffDel.Render(fmt.Sprintf("-%d", f.Content.Deleted)),
				)
			}
			line := fmt.Sprintf("  %s %s%s", badge, f.Path, stat)
			if f.RenamedFrom != nil && *f.RenamedFrom != "" {
				line += styleMuted.Render(" (from " + *f.RenamedFrom + ")")
			}
			b.WriteString(line + "\n")
		}
		b.WriteString("\n")
	}

	patch := strings.TrimSpace(resp.Patch)
	if patch == "" {
		b.WriteString(styleMuted.Render("No text diff changes detected."))
		return b.String()
	}

	b.WriteString(styleLabel.Render("Patch:"))
	b.WriteString("\n")
	for _, line := range strings.Split(patch, "\n") {
		b.WriteString(colorizeDiffLine(line) + "\n")
	}
	return b.String()
}

func statusBadge(status string) string {
	switch strings.ToLower(status) {
	case "added":
		return styleDiffAdd.Render("A")
	case "deleted", "removed":
		return styleDiffDel.Render("D")
	case "renamed":
		return styleWarn.Render("R")
	default:
		return styleBadge.Render("M")
	}
}

func colorizeDiffLine(line string) string {
	switch {
	case strings.HasPrefix(line, "diff --git "), strings.HasPrefix(line, "index "), strings.HasPrefix(line, "--- "), strings.HasPrefix(line, "+++ "):
		return styleDiffHeader.Render(line)
	case strings.HasPrefix(line, "@@ "):
		return styleDiffHunk.Render(line)
	case strings.HasPrefix(line, "+"):
		return styleDiffAdd.Render(line)
	case strings.HasPrefix(line, "-"):
		return styleDiffDel.Render(line)
	default:
		return styleRowNormal.Render(line)
	}
}
