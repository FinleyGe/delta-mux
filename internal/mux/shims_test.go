package mux

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCDPathParents(t *testing.T) {
	got := CDPathParents([]string{
		"/Volumes/Code/agy-delta/.delta/worktrees/a/agy-delta",
		"/Users/test/Library/Application Support/delta/worktrees/b/delta-mux",
		"/Volumes/Code/agy-delta/.delta/worktrees/a/other-sub",
		"",
	})
	want := []string{
		"/Volumes/Code/agy-delta/.delta/worktrees/a",
		"/Users/test/Library/Application Support/delta/worktrees/b",
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("CDPathParents = %#v, want %#v", got, want)
	}
}

func TestEnsureShimsExecution(t *testing.T) {
	root := t.TempDir()
	shimDir := filepath.Join(root, "shims")
	realBinDir := filepath.Join(root, "realbin")
	if err := os.MkdirAll(realBinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := EnsureShims(shimDir); err != nil {
		t.Fatalf("EnsureShims failed: %v", err)
	}

	// Fake agy and claude binaries that echo their binary name and each arg on its own line.
	fakeTool := `#!/bin/sh
printf 'BIN=%s\n' "$(basename "$0")"
for a in "$@"; do
  printf 'ARG=%s\n' "$a"
done
`
	for _, name := range []string{"agy", "claude", "codex", "omp"} {
		if err := os.WriteFile(filepath.Join(realBinDir, name), []byte(fakeTool), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Create 3 mock mounted worktree directories including one with spaces (like macOS Application Support).
	dir1 := filepath.Join(root, "m1", "agy-delta")
	dir2 := filepath.Join(root, "Library", "Application Support", "delta", "delta-mux")
	dir3 := filepath.Join(root, "m3", "FastGPT")
	for _, d := range []string{dir1, dir2, dir3} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	dirsFile := filepath.Join(root, "wt_1.dirs")
	if err := os.WriteFile(dirsFile, []byte(dir1+"\n"+dir2+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	runShim := func(tool, cwd string, extraEnv []string, args ...string) string {
		t.Helper()
		cmd := exec.Command(filepath.Join(shimDir, tool), args...)
		cmd.Dir = cwd
		basePath := shimDir + ":" + realBinDir + ":/usr/bin:/bin"
		env := []string{
			"PATH=" + basePath,
			"HOME=" + root,
		}
		env = append(env, extraEnv...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("shim %s %v failed: %v\n%s", tool, args, err, string(out))
		}
		return string(out)
	}

	// 1. Standing in primary dir1: agy gets --add-dir dir2 (with spaces intact) before user args.
	out := runShim("agy", dir1, []string{"DELTA_MUX_DIRS_FILE=" + dirsFile}, "-i", "read 'my file'")
	want := strings.Join([]string{
		"BIN=agy",
		"ARG=--add-dir",
		"ARG=" + dir2,
		"ARG=-i",
		"ARG=read 'my file'",
	}, "\n") + "\n"
	if out != want {
		t.Fatalf("agy from dir1:\n got:\n%s\nwant:\n%s", out, want)
	}

	// 2. Standing in secondary dir2: agy gets --add-dir dir1 (skips current dir2!).
	out = runShim("agy", dir2, []string{"DELTA_MUX_DIRS_FILE=" + dirsFile})
	want = strings.Join([]string{
		"BIN=agy",
		"ARG=--add-dir",
		"ARG=" + dir1,
	}, "\n") + "\n"
	if out != want {
		t.Fatalf("agy from dir2:\n got:\n%s\nwant:\n%s", out, want)
	}

	// 3. Live update to dirsFile (attach dir3) is immediately picked up.
	if err := os.WriteFile(dirsFile, []byte(dir1+"\n"+dir2+"\n"+dir3+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out = runShim("agy", dir1, []string{"DELTA_MUX_DIRS_FILE=" + dirsFile})
	if !strings.Contains(out, "ARG="+dir2+"\n") || !strings.Contains(out, "ARG="+dir3+"\n") || strings.Contains(out, "ARG="+dir1+"\n") {
		t.Fatalf("expected dir2 and dir3 (not dir1) after live attach:\n%s", out)
	}

	// 4. claude positional prompt gets `--` separator; flag invocation does not.
	out = runShim("claude", dir1, []string{"DELTA_MUX_DIRS_FILE=" + dirsFile}, "fix 'the bug'")
	wantClaudePos := strings.Join([]string{
		"BIN=claude",
		"ARG=--add-dir",
		"ARG=" + dir2,
		"ARG=--add-dir",
		"ARG=" + dir3,
		"ARG=--",
		"ARG=fix 'the bug'",
	}, "\n") + "\n"
	if out != wantClaudePos {
		t.Fatalf("claude positional:\n got:\n%s\nwant:\n%s", out, wantClaudePos)
	}
	out = runShim("claude", dir1, []string{"DELTA_MUX_DIRS_FILE=" + dirsFile}, "-p", "hi")
	if strings.Contains(out, "ARG=--\n") {
		t.Fatalf("claude with flag should not insert --:\n%s", out)
	}

	// 5. Subcommands, help/version, explicit --add-dir, and DELTA_MUX_NO_SHIM=1 pass through untouched.
	passthroughCases := []struct {
		tool string
		env  []string
		args []string
	}{
		{"agy", []string{"DELTA_MUX_DIRS_FILE=" + dirsFile}, []string{"--help"}},
		{"agy", []string{"DELTA_MUX_DIRS_FILE=" + dirsFile}, []string{"mcp", "list"}},
		{"agy", []string{"DELTA_MUX_DIRS_FILE=" + dirsFile}, []string{"--add-dir", "/custom"}},
		{"claude", []string{"DELTA_MUX_DIRS_FILE=" + dirsFile}, []string{"auth", "status"}},
		{"agy", []string{"DELTA_MUX_DIRS_FILE=" + dirsFile, "DELTA_MUX_NO_SHIM=1"}, []string{"-i", "hi"}},
	}
	for _, tc := range passthroughCases {
		got := runShim(tc.tool, dir1, tc.env, tc.args...)
		if strings.Contains(got, dir2) || strings.Contains(got, dir3) {
			t.Fatalf("expected passthrough for %s %v, got:\n%s", tc.tool, tc.args, got)
		}
	}

	// 6. Fallback to WT_DIRS when DELTA_MUX_DIRS_FILE is not set.
	out = runShim("agy", dir1, []string{"WT_DIRS=" + dir1 + ":" + dir2})
	if !strings.Contains(out, "ARG="+dir2+"\n") || strings.Contains(out, "ARG="+dir1+"\n") {
		t.Fatalf("expected WT_DIRS fallback to inject dir2 only:\n%s", out)
	}

	// 7. codex shim: bare prompt gets --add-dir before prompt; `codex resume <id>` gets --add-dir after `resume`; `codex login` bypasses.
	out = runShim("codex", dir1, []string{"DELTA_MUX_DIRS_FILE=" + dirsFile}, "fix bug")
	wantCodexPrompt := strings.Join([]string{
		"BIN=codex",
		"ARG=--add-dir",
		"ARG=" + dir2,
		"ARG=--add-dir",
		"ARG=" + dir3,
		"ARG=fix bug",
	}, "\n") + "\n"
	if out != wantCodexPrompt {
		t.Fatalf("codex prompt:\n got:\n%s\nwant:\n%s", out, wantCodexPrompt)
	}
	out = runShim("codex", dir1, []string{"DELTA_MUX_DIRS_FILE=" + dirsFile}, "resume", "01a0-sess")
	wantCodexResume := strings.Join([]string{
		"BIN=codex",
		"ARG=resume",
		"ARG=--add-dir",
		"ARG=" + dir2,
		"ARG=--add-dir",
		"ARG=" + dir3,
		"ARG=01a0-sess",
	}, "\n") + "\n"
	if out != wantCodexResume {
		t.Fatalf("codex resume:\n got:\n%s\nwant:\n%s", out, wantCodexResume)
	}
	out = runShim("codex", dir1, []string{"DELTA_MUX_DIRS_FILE=" + dirsFile}, "login")
	if strings.Contains(out, "--add-dir") {
		t.Fatalf("codex login should bypass --add-dir:\n%s", out)
	}

	// 7b. omp shim: bare prompt gets --add-dir before prompt (without `--`); subcommands and `-V` pass through.
	out = runShim("omp", dir1, []string{"DELTA_MUX_DIRS_FILE=" + dirsFile}, "fix bug")
	wantOmpPrompt := strings.Join([]string{
		"BIN=omp",
		"ARG=--add-dir",
		"ARG=" + dir2,
		"ARG=--add-dir",
		"ARG=" + dir3,
		"ARG=fix bug",
	}, "\n") + "\n"
	if out != wantOmpPrompt {
		t.Fatalf("omp prompt:\n got:\n%s\nwant:\n%s", out, wantOmpPrompt)
	}
	for _, args := range [][]string{{"models"}, {"session", "lease"}, {"-V"}, {"--add-dir", "/custom"}} {
		out = runShim("omp", dir1, []string{"DELTA_MUX_DIRS_FILE=" + dirsFile}, args...)
		if strings.Contains(out, dir2) || strings.Contains(out, dir3) {
			t.Fatalf("omp %v should bypass --add-dir:\n%s", args, out)
		}
	}

	// 8. Interactive resume picker hook via DELTA_MUX_BIN + DELTA_MUX_FORCE_TTY=1.
	fakeDM := filepath.Join(root, "fake-delta-mux")
	fakeDMScript := `#!/bin/sh
printf '%s\n' "${FAKE_PICK_RESULT:-new}"
`
	if err := os.WriteFile(fakeDM, []byte(fakeDMScript), 0o755); err != nil {
		t.Fatal(err)
	}

	// agy resume pick
	out = runShim("agy", dir1, []string{
		"DELTA_MUX_DIRS_FILE=" + dirsFile,
		"DELTA_MUX_NODE_ID=wt_1",
		"DELTA_MUX_BIN=" + fakeDM,
		"DELTA_MUX_FORCE_TTY=1",
		"FAKE_PICK_RESULT=resume agy-conv-42",
	})
	wantAgyResume := strings.Join([]string{
		"BIN=agy",
		"ARG=--add-dir",
		"ARG=" + dir2,
		"ARG=--add-dir",
		"ARG=" + dir3,
		"ARG=-r",
		"ARG=agy-conv-42",
	}, "\n") + "\n"
	if out != wantAgyResume {
		t.Fatalf("agy resume pick:\n got:\n%s\nwant:\n%s", out, wantAgyResume)
	}

	// claude new with pre-registered UUID
	out = runShim("claude", dir1, []string{
		"DELTA_MUX_DIRS_FILE=" + dirsFile,
		"DELTA_MUX_NODE_ID=wt_1",
		"DELTA_MUX_BIN=" + fakeDM,
		"DELTA_MUX_FORCE_TTY=1",
		"FAKE_PICK_RESULT=new 11111111-2222-4333-8444-555555555555",
	})
	if !strings.Contains(out, "ARG=--session-id\nARG=11111111-2222-4333-8444-555555555555\n") {
		t.Fatalf("claude new session-id pick failed:\n%s", out)
	}

	// codex resume pick inserts --add-dir after `resume`
	out = runShim("codex", dir1, []string{
		"DELTA_MUX_DIRS_FILE=" + dirsFile,
		"DELTA_MUX_NODE_ID=wt_1",
		"DELTA_MUX_BIN=" + fakeDM,
		"DELTA_MUX_FORCE_TTY=1",
		"FAKE_PICK_RESULT=resume codex-99",
	})
	wantCodexPick := strings.Join([]string{
		"BIN=codex",
		"ARG=resume",
		"ARG=--add-dir",
		"ARG=" + dir2,
		"ARG=--add-dir",
		"ARG=" + dir3,
		"ARG=codex-99",
	}, "\n") + "\n"
	if out != wantCodexPick {
		t.Fatalf("codex resume pick:\n got:\n%s\nwant:\n%s", out, wantCodexPick)
	}

	// omp resume pick passes --add-dir and -r <id>
	out = runShim("omp", dir1, []string{
		"DELTA_MUX_DIRS_FILE=" + dirsFile,
		"DELTA_MUX_NODE_ID=wt_1",
		"DELTA_MUX_BIN=" + fakeDM,
		"DELTA_MUX_FORCE_TTY=1",
		"FAKE_PICK_RESULT=resume 01a2-omp-1",
	})
	wantOmpPick := strings.Join([]string{
		"BIN=omp",
		"ARG=--add-dir",
		"ARG=" + dir2,
		"ARG=--add-dir",
		"ARG=" + dir3,
		"ARG=-r",
		"ARG=01a2-omp-1",
	}, "\n") + "\n"
	if out != wantOmpPick {
		t.Fatalf("omp resume pick:\n got:\n%s\nwant:\n%s", out, wantOmpPick)
	}

	// cancel exits cleanly without invoking real binary
	out = runShim("agy", dir1, []string{
		"DELTA_MUX_DIRS_FILE=" + dirsFile,
		"DELTA_MUX_NODE_ID=wt_1",
		"DELTA_MUX_BIN=" + fakeDM,
		"DELTA_MUX_FORCE_TTY=1",
		"FAKE_PICK_RESULT=cancel",
	})
	if out != "" {
		t.Fatalf("expected empty output on cancel, got:\n%s", out)
	}

	// DELTA_MUX_NO_RESUME=1 skips picker even in TTY
	out = runShim("agy", dir1, []string{
		"DELTA_MUX_DIRS_FILE=" + dirsFile,
		"DELTA_MUX_NODE_ID=wt_1",
		"DELTA_MUX_BIN=" + fakeDM,
		"DELTA_MUX_FORCE_TTY=1",
		"DELTA_MUX_NO_RESUME=1",
		"FAKE_PICK_RESULT=cancel",
	})
	if !strings.Contains(out, "BIN=agy\n") {
		t.Fatalf("expected DELTA_MUX_NO_RESUME=1 to bypass picker:\n%s", out)
	}
}

func TestEnsureShellInit(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shell")
	zshDir, bashrc, err := EnsureShellInit(dir)
	if err != nil {
		t.Fatalf("EnsureShellInit failed: %v", err)
	}
	for _, f := range []string{".zshenv", ".zprofile", ".zshrc", ".zlogin"} {
		raw, err := os.ReadFile(filepath.Join(zshDir, f))
		if err != nil {
			t.Fatalf("missing zsh wrapper %s: %v", f, err)
		}
		if !strings.Contains(string(raw), "DELTA_MUX_ORIG_ZDOTDIR") {
			t.Fatalf("unexpected %s contents:\n%s", f, string(raw))
		}
	}
	rawBash, err := os.ReadFile(bashrc)
	if err != nil {
		t.Fatalf("missing bashrc wrapper: %v", err)
	}
	if !strings.Contains(string(rawBash), "DELTA_MUX_SHIM_DIR") {
		t.Fatalf("unexpected bashrc wrapper:\n%s", string(rawBash))
	}
}
