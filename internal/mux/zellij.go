package mux

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/FinleyGe/delta-mux/internal/delta"
)

// ZellijDriver implements MuxDriver backed by Zellij CLI actions.
type ZellijDriver struct {
	BinPath     string
	SessionName string
	LauncherDir string
}

// FindZellij locates the zellij binary.
func FindZellij() (string, error) {
	if p, err := exec.LookPath("zellij"); err == nil {
		return p, nil
	}
	for _, c := range []string{"/opt/homebrew/bin/zellij", "/usr/local/bin/zellij"} {
		if info, err := os.Stat(c); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return c, nil
		}
	}
	return "", fmt.Errorf("zellij binary not found (install with `brew install zellij`)")
}

// NewZellijDriver creates a ZellijDriver, resolving zellij if binPath is empty.
func NewZellijDriver(binPath, sessionName, launcherDir string) *ZellijDriver {
	if strings.TrimSpace(binPath) == "" {
		if found, err := FindZellij(); err == nil {
			binPath = found
		}
	}
	if strings.TrimSpace(sessionName) == "" {
		sessionName = "delta-mux"
	}
	return &ZellijDriver{
		BinPath:     binPath,
		SessionName: sessionName,
		LauncherDir: launcherDir,
	}
}

func (z *ZellijDriver) Name() string {
	return "zellij"
}

func (z *ZellijDriver) Available() error {
	if z.BinPath == "" {
		p, err := FindZellij()
		if err != nil {
			return err
		}
		z.BinPath = p
	}
	if _, err := os.Stat(z.BinPath); err != nil {
		return fmt.Errorf("zellij binary %q not accessible: %w", z.BinPath, err)
	}
	return nil
}

// Version returns `zellij --version` output.
func (z *ZellijDriver) Version(ctx context.Context) (string, error) {
	if err := z.Available(); err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, z.BinPath, "--version")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("zellij --version: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// RecommendedZellijLockedConfig returns an optional Zellij config snippet enabling
// locked mode by default without clearing the user's existing Zellij keybindings.
// The floating delta-mux TUI hotkey itself is auto-injected via `toggle_tui_key` in config.toml.
func RecommendedZellijLockedConfig() string {
	return `// Avoid Ctrl+p/o/b/t shortcut conflicts with coding agents (agy / claude / codex / omp).
// Press Ctrl+g (Zellij default) to toggle between locked and normal mode.
// Note: delta-mux automatically injects the floating TUI hotkey (default: Ctrl \) on startup.
default_mode "locked"
`
}

// HasLockedDefaultMode reports whether a Zellij KDL config enables `default_mode "locked"`.
func HasLockedDefaultMode(content string) bool {
	for _, rawLine := range strings.Split(content, "\n") {
		line := rawLine
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = line[:idx]
		}
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) >= 2 && fields[0] == "default_mode" && (fields[1] == `"locked"` || fields[1] == "locked") {
			return true
		}
	}
	return false
}

// FindNativeZellijConfig locates the user's native Zellij config.kdl (read-only)
// using Zellij's standard precedence rules.
func FindNativeZellijConfig() (configPath string, content string, found bool) {
	var candidates []string
	if p := strings.TrimSpace(os.Getenv("ZELLIJ_CONFIG_FILE")); p != "" {
		candidates = append(candidates, p)
	}
	if dir := strings.TrimSpace(os.Getenv("ZELLIJ_CONFIG_DIR")); dir != "" {
		candidates = append(candidates, filepath.Join(dir, "config.kdl"))
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		candidates = append(candidates, filepath.Join(xdg, "zellij", "config.kdl"))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, ".config", "zellij", "config.kdl"))
		if runtime.GOOS == "darwin" {
			candidates = append(candidates, filepath.Join(home, "Library", "Application Support", "org.Zellij-Contributors.Zellij", "config.kdl"))
		}
	}
	for _, p := range candidates {
		raw, err := os.ReadFile(p)
		if err == nil {
			return p, string(raw), true
		}
	}
	return "", "", false
}

// DetectZellijLockedMode inspects the user's native Zellij config file (if present)
// and reports its path and whether `default_mode "locked"` is enabled.
func DetectZellijLockedMode() (configPath string, locked bool) {
	p, raw, ok := FindNativeZellijConfig()
	if !ok {
		return "", false
	}
	return p, HasLockedDefaultMode(raw)
}

// AttachOptions configures runtime Zellij session attachment and optional non-invasive
// floating TUI hotkey injection.
type AttachOptions struct {
	ToggleTUIKey      string
	DeltaMuxBin       string
	RuntimeConfigPath string
}

// AttachCommand builds the interactive command to attach or create the Zellij session
// using the user's native Zellij configuration.
func (z *ZellijDriver) AttachCommand() (*exec.Cmd, error) {
	return z.AttachCommandWithOptions(AttachOptions{})
}

// AttachCommandWithOptions builds the interactive command to attach or create the Zellij
// session, optionally generating a runtime overlay config that injects the floating TUI
// toggle hotkey without modifying the user's native config.kdl.
func (z *ZellijDriver) AttachCommandWithOptions(opts AttachOptions) (*exec.Cmd, error) {
	if err := z.Available(); err != nil {
		return nil, err
	}
	var args []string
	if strings.TrimSpace(opts.ToggleTUIKey) != "" && strings.TrimSpace(opts.RuntimeConfigPath) != "" {
		writtenPath, injected, err := WriteRuntimeZellijConfig(opts.RuntimeConfigPath, opts.ToggleTUIKey, opts.DeltaMuxBin)
		if err != nil {
			return nil, err
		}
		if injected && writtenPath != "" {
			args = append(args, "--config", writtenPath)
		}
	}
	args = append(args, "attach", "-c", z.SessionName)
	cmd := exec.Command(z.BinPath, args...)
	cmd.Env = z.zellijEnv()
	return cmd, nil
}

// WriteRuntimeZellijConfig reads the user's native Zellij config (if any), merges the
// delta-mux floating TUI hotkey via MergeToggleTUIKeybind, and atomically writes the
// result to runtimePath when injection occurs.
func WriteRuntimeZellijConfig(runtimePath, key, deltaMuxBin string) (writtenPath string, injected bool, err error) {
	_, nativeContent, _ := FindNativeZellijConfig()
	merged, injected, err := MergeToggleTUIKeybind(nativeContent, key, deltaMuxBin)
	if err != nil || !injected {
		return "", injected, err
	}

	dir := filepath.Dir(runtimePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", false, fmt.Errorf("create runtime zellij config dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".zellij-runtime-*.kdl")
	if err != nil {
		return "", false, fmt.Errorf("create temp runtime zellij config: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if _, err := tmp.WriteString(merged); err != nil {
		cleanup()
		return "", false, fmt.Errorf("write runtime zellij config: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		cleanup()
		return "", false, fmt.Errorf("chmod runtime zellij config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", false, fmt.Errorf("close runtime zellij config: %w", err)
	}
	if err := os.Rename(tmpPath, runtimePath); err != nil {
		_ = os.Remove(tmpPath)
		return "", false, fmt.Errorf("rename runtime zellij config: %w", err)
	}
	return runtimePath, true, nil
}

// HasDeltaMuxKeybind reports whether content already defines an active (non-commented)
// delta-mux binding inside its top-level keybinds block.
func HasDeltaMuxKeybind(content string) bool {
	openBrace, closeBrace, ok := findFirstKeybindsBlock(content)
	if !ok {
		return false
	}
	stripped := stripKDLComments(content[openBrace+1 : closeBrace])
	return strings.Contains(stripped, "delta-mux")
}

// MergeToggleTUIKeybind merges a floating delta-mux TUI hotkey into nativeContent without
// overwriting existing Zellij keybindings or adding clear-defaults.
func MergeToggleTUIKeybind(nativeContent, key, deltaMuxBin string) (merged string, injected bool, err error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nativeContent, false, nil
	}
	if strings.ContainsAny(key, "\r\n") {
		return "", false, fmt.Errorf("toggle_tui_key must not contain newlines")
	}
	bin := strings.TrimSpace(deltaMuxBin)
	if bin == "" {
		bin = "delta-mux"
	}
	if HasDeltaMuxKeybind(nativeContent) {
		return nativeContent, false, nil
	}

	sharedLines := []string{
		`// Injected by delta-mux (configure toggle_tui_key in ~/.config/delta-mux/config.toml; set "" to disable)`,
		`shared {`,
		fmt.Sprintf(`    bind %s {`, kdlQuote(key)),
		fmt.Sprintf(`        Run %s "tui" "--close-on-select" {`, kdlQuote(bin)),
		`            floating true`,
		`            close_on_exit true`,
		`            x "6%"`,
		`            y "6%"`,
		`            width "88%"`,
		`            height "88%"`,
		`        }`,
		`    }`,
		`}`,
	}
	var indented strings.Builder
	for i, line := range sharedLines {
		if i > 0 {
			indented.WriteByte('\n')
		}
		indented.WriteString("    ")
		indented.WriteString(line)
	}
	indentedShared := indented.String()

	if _, closeBrace, ok := findFirstKeybindsBlock(nativeContent); ok {
		prefix := nativeContent[:closeBrace]
		suffix := nativeContent[closeBrace:]
		lastNL := strings.LastIndexByte(prefix, '\n')
		trailingLine := prefix[lastNL+1:]
		if lastNL >= 0 && strings.TrimSpace(trailingLine) == "" {
			return nativeContent[:lastNL+1] + indentedShared + "\n" + trailingLine + suffix, true, nil
		}
		return prefix + "\n" + indentedShared + "\n" + suffix, true, nil
	}

	var out strings.Builder
	out.WriteString(nativeContent)
	if nativeContent != "" {
		if !strings.HasSuffix(nativeContent, "\n") {
			out.WriteByte('\n')
		}
		if !strings.HasSuffix(nativeContent, "\n\n") {
			out.WriteByte('\n')
		}
	}
	out.WriteString("keybinds {\n")
	out.WriteString(indentedShared)
	out.WriteString("\n}\n")
	return out.String(), true, nil
}

func kdlQuote(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// skipKDLString advances past a quoted string ("...") or raw string (r"...", r#"..."#, #"..."#).
// Returns (endIndex, true) if src[i:] starts a string literal, or (i, false) otherwise.
func skipKDLString(src string, i int) (int, bool) {
	n := len(src)
	if i >= n {
		return i, false
	}
	if src[i] == '"' {
		j := i + 1
		for j < n {
			if src[j] == '\\' {
				j += 2
				continue
			}
			if src[j] == '"' {
				return j + 1, true
			}
			j++
		}
		return n, true
	}

	// Raw string: optional 'r' (not preceded by identifier char), one or more '#' (or zero if 'r' present), then '"'.
	if src[i] == 'r' || src[i] == '#' {
		if src[i] == 'r' && i > 0 && isKDLIdentContinue(src[i-1]) {
			return i, false
		}
		j := i
		if src[j] == 'r' {
			j++
		}
		hashes := 0
		for j < n && src[j] == '#' {
			hashes++
			j++
		}
		if (src[i] == 'r' || hashes > 0) && j < n && src[j] == '"' {
			j++ // past opening quote
			for j < n {
				if src[j] == '"' {
					k := j + 1
					matched := 0
					for matched < hashes && k < n && src[k] == '#' {
						matched++
						k++
					}
					if matched == hashes {
						return k, true
					}
				}
				j++
			}
			return n, true
		}
	}
	return i, false
}

// skipKDLComment advances past //...\n or nested /*...*/ comments.
func skipKDLComment(src string, i int) (int, bool) {
	n := len(src)
	if i+1 >= n || src[i] != '/' {
		return i, false
	}
	if src[i+1] == '/' {
		j := i + 2
		for j < n && src[j] != '\n' {
			j++
		}
		return j, true
	}
	if src[i+1] == '*' {
		depth := 1
		j := i + 2
		for j < n && depth > 0 {
			if j+1 < n && src[j] == '/' && src[j+1] == '*' {
				depth++
				j += 2
				continue
			}
			if j+1 < n && src[j] == '*' && src[j+1] == '/' {
				depth--
				j += 2
				continue
			}
			j++
		}
		return j, true
	}
	return i, false
}

func stripKDLComments(src string) string {
	var b strings.Builder
	b.Grow(len(src))
	for i := 0; i < len(src); {
		if next, ok := skipKDLString(src, i); ok {
			b.WriteString(src[i:next])
			i = next
			continue
		}
		if next, ok := skipKDLComment(src, i); ok {
			// Preserve newline boundary for // comments so adjacent lines stay separated.
			i = next
			continue
		}
		b.WriteByte(src[i])
		i++
	}
	return b.String()
}

func isKDLIdentContinue(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-'
}

func findFirstKeybindsBlock(src string) (openBrace, closeBrace int, ok bool) {
	n := len(src)
	depth := 0
	slashdash := false
	slashdashSeenToken := false
	atNodeStart := true
	lineCont := false
	inKeybindsHeader := false

	for i := 0; i < n; {
		if next, isStr := skipKDLString(src, i); isStr {
			lineCont = false
			atNodeStart = false
			if slashdash {
				slashdashSeenToken = true
			}
			i = next
			continue
		}
		if next, isCmt := skipKDLComment(src, i); isCmt {
			i = next
			continue
		}

		c := src[i]
		if depth == 0 {
			if c == '/' && i+1 < n && src[i+1] == '-' {
				slashdash = true
				slashdashSeenToken = false
				inKeybindsHeader = false
				lineCont = false
				i += 2
				continue
			}
			if c == '\\' {
				lineCont = true
				i++
				continue
			}
			if c == '\n' || c == '\r' || c == ';' {
				if c == ';' || !lineCont {
					if !slashdash || slashdashSeenToken || c == ';' {
						slashdash = false
						slashdashSeenToken = false
					}
					inKeybindsHeader = false
					atNodeStart = true
				}
				if c == '\n' {
					lineCont = false
				}
				i++
				continue
			}
			if c == ' ' || c == '\t' {
				i++
				continue
			}
			lineCont = false

			if c == '{' {
				if inKeybindsHeader && !slashdash {
					openBrace = i
					// Scan to matching '}'
					bDepth := 1
					j := i + 1
					for j < n && bDepth > 0 {
						if next, isStr := skipKDLString(src, j); isStr {
							j = next
							continue
						}
						if next, isCmt := skipKDLComment(src, j); isCmt {
							j = next
							continue
						}
						if src[j] == '{' {
							bDepth++
						} else if src[j] == '}' {
							bDepth--
							if bDepth == 0 {
								return openBrace, j, true
							}
						}
						j++
					}
					return 0, 0, false
				}
				if slashdash {
					slashdashSeenToken = true
				}
				atNodeStart = false
				depth++
				i++
				continue
			}

			if atNodeStart && !slashdash && strings.HasPrefix(src[i:], "keybinds") {
				end := i + len("keybinds")
				nextOK := end == n || !isKDLIdentContinue(src[end])
				if nextOK {
					inKeybindsHeader = true
					atNodeStart = false
					i = end
					continue
				}
			}

			if slashdash {
				slashdashSeenToken = true
			}
			atNodeStart = false
			i++
			continue
		}

		// depth > 0 (inside a non-keybinds block, or a slashdashed block)
		if c == '{' {
			depth++
		} else if c == '}' {
			depth--
			if depth == 0 {
				slashdash = false
				slashdashSeenToken = false
				atNodeStart = true
			}
		}
		i++
	}

	return 0, 0, false
}

// WriteLauncherScript creates an executable shell launcher for a worktree tab so env vars,
// cwd, optional setup command, and agent command run cleanly without keystroke races.
func (z *ZellijDriver) WriteLauncherScript(spec TabSpec) (string, error) {
	name := strings.TrimSpace(spec.NodeID)
	if name == "" {
		name = "tab"
	}
	return z.writeLauncherScript(name, spec)
}

func (z *ZellijDriver) writeLauncherScript(fileBase string, spec TabSpec) (string, error) {
	if err := os.MkdirAll(z.LauncherDir, 0o755); err != nil {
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

	scriptPath := filepath.Join(z.LauncherDir, fileBase+".sh")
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

var (
	darwinTmpOnce sync.Once
	darwinTmpDir  string
)

func canonicalDarwinTempDir() string {
	darwinTmpOnce.Do(func() {
		if runtime.GOOS != "darwin" {
			return
		}
		if out, err := exec.Command("getconf", "DARWIN_USER_TEMP_DIR").Output(); err == nil {
			darwinTmpDir = strings.TrimSpace(string(out))
		}
	})
	return darwinTmpDir
}

// zellijEnv returns a clean environment for invoking zellij CLI actions.
// On macOS, Zellij stores session IPC sockets under $TMPDIR/zellij-<uid>/. If the daemon was
// started with a transient/nested TMPDIR, this restores the canonical macOS user temp dir so
// Zellij session discovery and `action new-tab` always target the user's live session.
func (z *ZellijDriver) zellijEnv() []string {
	return normalizeZellijEnv(delta.CleanEnv(os.Environ()), canonicalDarwinTempDir())
}

func normalizeZellijEnv(environ []string, sysTmp string) []string {
	if sysTmp == "" {
		return environ
	}
	var hasSocketDir bool
	var curTmp string
	for _, kv := range environ {
		if strings.HasPrefix(kv, "ZELLIJ_SOCKET_DIR=") && strings.TrimPrefix(kv, "ZELLIJ_SOCKET_DIR=") != "" {
			hasSocketDir = true
		}
		if strings.HasPrefix(kv, "TMPDIR=") {
			curTmp = strings.TrimPrefix(kv, "TMPDIR=")
		}
	}
	if hasSocketDir {
		return environ
	}
	sysClean := filepath.Clean(sysTmp)
	needFix := curTmp == ""
	if !needFix {
		curClean := filepath.Clean(curTmp)
		if _, err := os.Stat(curClean); err != nil {
			needFix = true
		} else if curClean != sysClean && strings.HasPrefix(curClean, sysClean+string(filepath.Separator)) {
			needFix = true
		}
	}
	if !needFix {
		return environ
	}
	out := make([]string, 0, len(environ)+3)
	for _, kv := range environ {
		if strings.HasPrefix(kv, "TMPDIR=") || strings.HasPrefix(kv, "TMP=") || strings.HasPrefix(kv, "TEMP=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "TMPDIR="+sysTmp, "TMP="+sysTmp, "TEMP="+sysTmp)
}

func (z *ZellijDriver) sessionActive(ctx context.Context) (bool, error) {
	if err := z.Available(); err != nil {
		return false, err
	}
	cmd := exec.CommandContext(ctx, z.BinPath, "list-sessions", "--short", "--no-formatting")
	cmd.Env = z.zellijEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		// Zellij exits non-zero when no sessions exist on some versions.
		txt := strings.ToLower(string(out))
		if strings.Contains(txt, "no active") || strings.TrimSpace(txt) == "" {
			return false, nil
		}
		return false, nil
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.TrimSpace(line) == z.SessionName {
			return true, nil
		}
	}
	return false, nil
}

func (z *ZellijDriver) runAction(ctx context.Context, actionArgs ...string) (string, error) {
	if err := z.Available(); err != nil {
		return "", err
	}
	active, err := z.sessionActive(ctx)
	if err != nil {
		return "", err
	}
	if !active {
		return "", ErrNoActiveSession
	}
	args := append([]string{"--session", z.SessionName, "action"}, actionArgs...)
	cmd := exec.CommandContext(ctx, z.BinPath, args...)
	cmd.Env = z.zellijEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return "", fmt.Errorf("zellij action %s: %w (%s)", strings.Join(actionArgs, " "), err, msg)
	}
	return strings.TrimSpace(stdout.String()), nil
}

// ListTabs returns the currently open tab names in the configured Zellij session.
func (z *ZellijDriver) ListTabs(ctx context.Context) ([]string, error) {
	out, err := z.runAction(ctx, "query-tab-names")
	if err != nil {
		return nil, err
	}
	if out == "" {
		return nil, nil
	}
	var tabs []string
	for _, line := range strings.Split(out, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			tabs = append(tabs, t)
		}
	}
	return tabs, nil
}

// FocusTab switches the Zellij session to handle.Name.
func (z *ZellijDriver) FocusTab(ctx context.Context, handle TabHandle) error {
	if strings.TrimSpace(handle.Name) == "" {
		return fmt.Errorf("tab name is empty")
	}
	_, err := z.runAction(ctx, "go-to-tab-name", handle.Name)
	return err
}

// RenameTab renames an open Zellij tab by tab ID without stealing focus.
// When handle.ID is empty or stale, it resolves the tab ID from `list-panes --json`
// matching handle.Name. If no matching open tab exists, it returns newName without error.
func (z *ZellijDriver) RenameTab(ctx context.Context, handle TabHandle, newName string) (TabHandle, error) {
	newName = strings.TrimSpace(newName)
	if newName == "" {
		return handle, fmt.Errorf("new tab name is empty")
	}
	if handle.Name == newName {
		return handle, nil
	}
	resolveByName := func() string {
		if strings.TrimSpace(handle.Name) == "" {
			return ""
		}
		panes, err := z.ListPanes(ctx)
		if err != nil {
			return ""
		}
		for _, p := range panes {
			if p.TabName == handle.Name && p.TabID >= 0 {
				return strconv.Itoa(p.TabID)
			}
		}
		return ""
	}

	tabID := strings.TrimSpace(handle.ID)
	if tabID == "" {
		tabID = resolveByName()
	}
	if tabID == "" {
		return TabHandle{Name: newName}, nil
	}
	if _, err := z.runAction(ctx, "rename-tab", "--tab-id", tabID, newName); err != nil {
		if retryID := resolveByName(); retryID != "" && retryID != tabID {
			if _, retryErr := z.runAction(ctx, "rename-tab", "--tab-id", retryID, newName); retryErr == nil {
				return TabHandle{Name: newName, ID: retryID}, nil
			}
		}
		return handle, err
	}
	return TabHandle{Name: newName, ID: tabID}, nil
}


// EnsureTab focuses the worktree tab if already open, or spawns a new Zellij tab running the launcher script.
func (z *ZellijDriver) EnsureTab(ctx context.Context, spec TabSpec) (TabHandle, error) {
	tabs, err := z.ListTabs(ctx)
	if err != nil {
		return TabHandle{Name: spec.TabName}, err
	}
	for _, t := range tabs {
		if t == spec.TabName {
			if err := z.FocusTab(ctx, TabHandle{Name: spec.TabName, ID: spec.TabID}); err != nil {
				return TabHandle{Name: spec.TabName, ID: spec.TabID}, err
			}
			return TabHandle{Name: spec.TabName, ID: spec.TabID}, nil
		}
	}

	launcher, err := z.WriteLauncherScript(spec)
	if err != nil {
		return TabHandle{}, err
	}
	args := []string{"new-tab", "--name", spec.TabName}
	if spec.WorkDir != "" {
		args = append(args, "--cwd", spec.WorkDir)
	}
	args = append(args, "--", launcher)
	out, err := z.runAction(ctx, args...)
	if err != nil {
		return TabHandle{Name: spec.TabName}, err
	}
	tabID := strings.TrimSpace(out)
	if _, convErr := strconv.Atoi(tabID); convErr != nil {
		tabID = ""
	}
	return TabHandle{Name: spec.TabName, ID: tabID}, nil
}

// OpenPane focuses the target worktree tab and opens a new tiled pane inside it running
// a launcher script rooted at spec.WorkDir with the worktree's full env, CDPATH, and shims.
func (z *ZellijDriver) OpenPane(ctx context.Context, spec PaneSpec) error {
	if strings.TrimSpace(spec.TabName) != "" {
		if err := z.FocusTab(ctx, TabHandle{Name: spec.TabName, ID: spec.TabID}); err != nil {
			return err
		}
	}

	nodePart := sanitizeScriptToken(spec.NodeID)
	panePart := sanitizeScriptToken(spec.PaneName)
	launcher, err := z.writeLauncherScript(nodePart+"-pane-"+panePart, TabSpec{
		NodeID:           spec.NodeID,
		TabName:          spec.TabName,
		TabID:            spec.TabID,
		WorkDir:          spec.WorkDir,
		Command:          spec.Command,
		Env:              spec.Env,
		CDPathDirs:       spec.CDPathDirs,
		ShimDir:          spec.ShimDir,
		ShellInitDir:     spec.ShellInitDir,
		DeltaMuxBin:      spec.DeltaMuxBin,
		SkipResumePrompt: spec.SkipResumePrompt,
		ProjectNames:     spec.ProjectNames,
		CurrentProject:   spec.CurrentProject,
	})
	if err != nil {
		return err
	}

	buildArgs := func(includeTabID bool) []string {
		args := []string{"new-pane", "--close-on-exit"}
		if name := strings.TrimSpace(spec.PaneName); name != "" {
			args = append(args, "--name", name)
		}
		if wd := strings.TrimSpace(spec.WorkDir); wd != "" {
			args = append(args, "--cwd", wd)
		}
		if includeTabID && strings.TrimSpace(spec.TabID) != "" {
			args = append(args, "--tab-id", strings.TrimSpace(spec.TabID))
		}
		args = append(args, "--", launcher)
		return args
	}

	if _, err := z.runAction(ctx, buildArgs(true)...); err != nil {
		if strings.TrimSpace(spec.TabID) != "" {
			if _, retryErr := z.runAction(ctx, buildArgs(false)...); retryErr == nil {
				return nil
			}
		}
		return err
	}
	return nil
}

// CloseTab closes the tab by ID when known, otherwise focuses by name and closes it.
func (z *ZellijDriver) CloseTab(ctx context.Context, handle TabHandle) error {
	tabs, err := z.ListTabs(ctx)
	if err != nil {
		return err
	}
	exists := false
	for _, t := range tabs {
		if t == handle.Name {
			exists = true
			break
		}
	}
	if !exists && handle.ID == "" {
		return nil
	}
	if handle.ID != "" {
		if _, err := z.runAction(ctx, "close-tab", "--tab-id", handle.ID); err == nil {
			return nil
		}
	}
	if !exists {
		return nil
	}
	if err := z.FocusTab(ctx, handle); err != nil {
		return err
	}
	_, err = z.runAction(ctx, "close-tab")
	return err
}

// PaneInfo describes one pane returned by `zellij action list-panes --json`.
type PaneInfo struct {
	ID              int    `json:"id"`
	IsPlugin        bool   `json:"is_plugin"`
	IsFocused       bool   `json:"is_focused"`
	IsFloating      bool   `json:"is_floating"`
	Exited          bool   `json:"exited"`
	IsHeld          bool   `json:"is_held"`
	Title           string `json:"title"`
	TerminalCommand string `json:"terminal_command"`
	TabID           int    `json:"tab_id"`
	TabName         string `json:"tab_name"`
}

// ParsePaneID parses a Zellij terminal pane ID such as "3" or "terminal_3".
// Plugin pane IDs (e.g. "plugin_2") and negative/invalid values return (0, false).
func ParsePaneID(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasPrefix(s, "plugin_") {
		return 0, false
	}
	s = strings.TrimPrefix(s, "terminal_")
	id, err := strconv.Atoi(s)
	if err != nil || id < 0 {
		return 0, false
	}
	return id, true
}

// IsFloatingTUIPane reports whether p is a floating terminal pane running `delta-mux tui`.
func IsFloatingTUIPane(p PaneInfo) bool {
	if p.IsPlugin || !p.IsFloating {
		return false
	}
	return containsTUICommand(p.TerminalCommand) || containsTUICommand(p.Title)
}

func containsTUICommand(s string) bool {
	fields := strings.Fields(strings.TrimSpace(s))
	if len(fields) < 2 {
		return false
	}
	seenBin := false
	for _, tok := range fields {
		clean := strings.Trim(tok, `"'`)
		if !seenBin {
			if filepath.Base(clean) == "delta-mux" {
				seenBin = true
			}
			continue
		}
		if clean == "tui" {
			return true
		}
	}
	return false
}

// ListPanes returns all panes in the configured Zellij session via `action list-panes --json`.
func (z *ZellijDriver) ListPanes(ctx context.Context) ([]PaneInfo, error) {
	out, err := z.runAction(ctx, "list-panes", "--json")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(out) == "" {
		return nil, nil
	}
	var panes []PaneInfo
	if err := json.Unmarshal([]byte(out), &panes); err != nil {
		return nil, fmt.Errorf("parse zellij list-panes json: %w", err)
	}
	return panes, nil
}

// ClosePane closes a specific terminal pane by ID (never touching the focused pane implicitly).
func (z *ZellijDriver) ClosePane(ctx context.Context, paneID int) error {
	if paneID < 0 {
		return fmt.Errorf("invalid pane id: %d", paneID)
	}
	_, err := z.runAction(ctx, "close-pane", "--pane-id", fmt.Sprintf("terminal_%d", paneID))
	return err
}

// ClosePaneDetached closes a specific terminal pane from a detached session (Setsid) so that
// closing the caller's own floating pane is not interrupted by SIGHUP on the pane's PTY group.
func (z *ZellijDriver) ClosePaneDetached(ctx context.Context, paneID int) error {
	if paneID < 0 {
		return fmt.Errorf("invalid pane id: %d", paneID)
	}
	if err := z.Available(); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, z.BinPath, "--session", z.SessionName, "action", "close-pane", "--pane-id", fmt.Sprintf("terminal_%d", paneID))
	cmd.Env = z.zellijEnv()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("zellij close-pane terminal_%d: %w (%s)", paneID, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
