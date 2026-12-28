package mux

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// WriteLauncherScript creates an executable shell launcher for a worktree tab or workspace
// so env vars, cwd, optional setup command, shims, and agent command run cleanly without keystroke races.
func WriteLauncherScript(launcherDir, fileBase string, spec TabSpec) (string, error) {
	if strings.TrimSpace(fileBase) == "" {
		fileBase = "tab"
	}
	if err := os.MkdirAll(launcherDir, 0o755); err != nil {
		return "", fmt.Errorf("create launcher dir: %w", err)
	}

	var zshDir, bashrcPath string
	if strings.TrimSpace(spec.ShimDir) != "" {
		if err := EnsureShims(spec.ShimDir); err != nil {
			return "", err
		}
		shellInitDir := strings.TrimSpace(spec.ShellInitDir)
		if shellInitDir == "" {
			shellInitDir = filepath.Join(filepath.Dir(spec.ShimDir), "shell")
		}
		var err error
		zshDir, bashrcPath, err = EnsureShellInit(shellInitDir)
		if err != nil {
			return "", err
		}
	}

	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	b.WriteString("unset DELTA_CURRENT_THREAD_ID DELTA_CLI_INTEGRATION DELTA_THREAD_TITLE\n")

	keys := make([]string, 0, len(spec.Env))
	for k := range spec.Env {
		if isBlockedDeltaEnvKey(k) {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "export %s=%s\n", k, shellQuote(spec.Env[k]))
	}
	if cdPath := formatCDPath(spec.CDPathDirs); cdPath != "" {
		fmt.Fprintf(&b, "export CDPATH=%s\n", shellQuote(cdPath))
	}
	if shimDir := strings.TrimSpace(spec.ShimDir); shimDir != "" {
		fmt.Fprintf(&b, "export DELTA_MUX_SHIM_DIR=%s\n", shellQuote(shimDir))
		b.WriteString("export PATH=\"$DELTA_MUX_SHIM_DIR:$PATH\"\n")
	}
	if dmBin := strings.TrimSpace(spec.DeltaMuxBin); dmBin != "" {
		fmt.Fprintf(&b, "export DELTA_MUX_BIN=%s\n", shellQuote(dmBin))
	}
	if spec.WorkDir != "" {
		fmt.Fprintf(&b, "cd %s || exit 1\n", shellQuote(spec.WorkDir))
	}
	if setup := strings.TrimSpace(spec.SetupCommand); setup != "" {
		fmt.Fprintf(&b, "%s\n", setup)
	}

	cmd := strings.TrimSpace(spec.Command)
	if cmd == "" && len(spec.ProjectNames) > 1 {
		if banner := formatMultiProjectBanner(spec.ProjectNames, spec.CurrentProject); banner != "" {
			fmt.Fprintf(&b, "printf '%%s\\n' %s\n", shellQuote(banner))
		}
	}

	noResumePrefix := ""
	if spec.SkipResumePrompt {
		noResumePrefix = "DELTA_MUX_NO_RESUME=1 "
	}

	b.WriteString("USER_SHELL=\"${SHELL:-/bin/zsh}\"\n")
	if strings.TrimSpace(spec.ShimDir) == "" {
		if cmd != "" {
			// Execute preset command through user's login shell so PATH / aliases / env work,
			// then drop into an interactive shell if the agent exits.
			fmt.Fprintf(&b, "%s\"$USER_SHELL\" -lc %s\n", noResumePrefix, shellQuote(cmd))
			b.WriteString("exec \"$USER_SHELL\" -l\n")
		} else {
			b.WriteString("exec \"$USER_SHELL\" -l\n")
		}
	} else {
		b.WriteString("SHELL_NAME=\"$(basename \"$USER_SHELL\")\"\n")
		if cmd != "" {
			b.WriteString("case \"$SHELL_NAME\" in\n")
			b.WriteString("  fish)\n")
			fmt.Fprintf(&b, "    %s\"$USER_SHELL\" -l -C 'set -gx PATH \"$DELTA_MUX_SHIM_DIR\" $PATH' -c %s\n", noResumePrefix, shellQuote(cmd))
			b.WriteString("    ;;\n")
			b.WriteString("  zsh)\n")
			fmt.Fprintf(&b, "    %sDELTA_MUX_ORIG_ZDOTDIR=\"${ZDOTDIR:-}\" ZDOTDIR=%s \"$USER_SHELL\" -lc %s\n", noResumePrefix, shellQuote(zshDir), shellQuote(cmd))
			b.WriteString("    ;;\n")
			b.WriteString("  *)\n")
			fmt.Fprintf(&b, "    %s\"$USER_SHELL\" -lc %s\n", noResumePrefix, shellQuote(cmd))
			b.WriteString("    ;;\n")
			b.WriteString("esac\n")
		}
		b.WriteString("case \"$SHELL_NAME\" in\n")
		b.WriteString("  fish)\n")
		b.WriteString("    exec \"$USER_SHELL\" -l -C 'set -gx PATH \"$DELTA_MUX_SHIM_DIR\" $PATH'\n")
		b.WriteString("    ;;\n")
		b.WriteString("  zsh)\n")
		b.WriteString("    export DELTA_MUX_ORIG_ZDOTDIR=\"${ZDOTDIR:-}\"\n")
		fmt.Fprintf(&b, "    export ZDOTDIR=%s\n", shellQuote(zshDir))
		b.WriteString("    exec \"$USER_SHELL\" -l\n")
		b.WriteString("    ;;\n")
		b.WriteString("  bash)\n")
		fmt.Fprintf(&b, "    exec \"$USER_SHELL\" --rcfile %s -i\n", shellQuote(bashrcPath))
		b.WriteString("    ;;\n")
		b.WriteString("  *)\n")
		b.WriteString("    exec \"$USER_SHELL\" -l\n")
		b.WriteString("    ;;\n")
		b.WriteString("esac\n")
	}

	scriptPath := filepath.Join(launcherDir, fileBase+".sh")
	if err := os.WriteFile(scriptPath, []byte(b.String()), 0o755); err != nil {
		return "", fmt.Errorf("write launcher script: %w", err)
	}
	return scriptPath, nil
}

func formatCDPath(dirs []string) string {
	seen := make(map[string]bool, len(dirs))
	parts := []string{"."}
	for _, d := range dirs {
		d = strings.TrimSpace(d)
		if d == "" || d == "." || seen[d] {
			continue
		}
		seen[d] = true
		parts = append(parts, d)
	}
	if len(parts) <= 1 {
		return ""
	}
	return strings.Join(parts, ":")
}

func formatMultiProjectBanner(projects []string, current string) string {
	if len(projects) <= 1 {
		return ""
	}
	parts := make([]string, 0, len(projects))
	cur := strings.TrimSpace(current)
	for _, p := range projects {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if cur != "" && strings.EqualFold(p, cur) {
			parts = append(parts, p+" (here)")
		} else {
			parts = append(parts, p)
		}
	}
	if len(parts) <= 1 {
		return ""
	}
	return fmt.Sprintf("[delta-mux] Projects: %s  ·  cd <name>  ·  agy/claude/codex/omp auto --add-dir", strings.Join(parts, ", "))
}

func sanitizeScriptToken(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "pane"
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "pane"
	}
	return out
}

func isBlockedDeltaEnvKey(k string) bool {
	switch k {
	case "DELTA_CURRENT_THREAD_ID", "DELTA_CLI_INTEGRATION", "DELTA_THREAD_TITLE":
		return true
	default:
		return false
	}
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
