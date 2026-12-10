package completion

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/FinleyGe/delta-mux/internal/config"
	"github.com/FinleyGe/delta-mux/internal/store"
)

func sampleCompletionContext(t *testing.T) Context {
	t.Helper()
	t0 := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	cfg := config.DefaultConfig()
	cfg.DefaultPreset = "agy"
	cfg.Presets["codex"] = config.PresetConfig{
		Description: "OpenAI Codex CLI",
		Command:     "codex",
	}
	cfg.Repos = []config.RepoConfig{
		{Name: "my-api", Path: "/tmp/repos/my-api", DefaultTag: "Feat"},
		{Name: "my-web", Path: "/tmp/repos/my-web", DefaultTag: "Perf"},
		{Name: "my-sdk", Path: "/tmp/repos/my-sdk", DefaultTag: "Chore"},
	}

	nodes := []store.WorktreeNode{
		{
			ID:        "wt_root01",
			Name:      "oauth-pkce",
			RepoName:  "my-api",
			RepoPath:  "/tmp/repos/my-api",
			Tag:       "Feat",
			AutoMount: true,
			Worktrees: []store.AttachedWorktree{
				{RepoName: "my-api", RepoPath: "/tmp/repos/my-api", WorktreeRef: "wt-api#t=1.10"},
				{RepoName: "my-web", RepoPath: "/tmp/repos/my-web", WorktreeRef: "wt-web#t=1.10"},
			},
			Sessions: []store.AgentSession{
				{ID: "agy-sess-1", Agent: "agy", Title: "OAuth PKCE flow"},
				{ID: "claude-sess-2", Agent: "claude", Title: "Write tests"},
			},
			UpdatedAt: t0.Add(1 * time.Minute),
			CreatedAt: t0,
		},
		{
			ID:        "wt_child_unmounted",
			ParentID:  "wt_root01",
			Name:      "token-refresh",
			RepoName:  "my-api",
			RepoPath:  "/tmp/repos/my-api",
			Tag:       "Feat",
			AutoMount: false,
			UpdatedAt: t0.Add(10 * time.Minute),
			CreatedAt: t0.Add(2 * time.Minute),
		},
		{
			ID:        "wt_child_mounted",
			ParentID:  "wt_root01",
			Name:      "pkce-tests",
			RepoName:  "my-api",
			RepoPath:  "/tmp/repos/my-api",
			Tag:       "Feat",
			AutoMount: true,
			Worktrees: []store.AttachedWorktree{
				{RepoName: "my-api", RepoPath: "/tmp/repos/my-api", WorktreeRef: "wt-api#t=1.20"},
				{RepoName: "my-web", RepoPath: "/tmp/repos/my-web", WorktreeRef: "wt-web#t=1.20"},
			},
			UpdatedAt: t0.Add(5 * time.Minute),
			CreatedAt: t0.Add(3 * time.Minute),
		},
		{
			ID:        "wt_child_newer",
			ParentID:  "wt_root01",
			Name:      "pkce-docs",
			RepoName:  "my-api",
			RepoPath:  "/tmp/repos/my-api",
			Tag:       "Docs",
			AutoMount: true,
			UpdatedAt: t0.Add(8 * time.Minute),
			CreatedAt: t0.Add(4 * time.Minute),
		},
		{
			ID:        "wt_child_orphan",
			ParentID:  "wt_missing_parent",
			Name:      "orphan-child",
			RepoName:  "my-sdk",
			RepoPath:  "/tmp/repos/my-sdk",
			AutoMount: true,
			UpdatedAt: t0.Add(12 * time.Minute),
			CreatedAt: t0.Add(5 * time.Minute),
		},
		{
			ID:        "wt_child_archived",
			ParentID:  "wt_root01",
			Name:      "old-spike",
			RepoName:  "my-api",
			RepoPath:  "/tmp/repos/my-api",
			Tag:       "Spike",
			Archived:  true,
			AutoMount: false,
			UpdatedAt: t0.Add(20 * time.Minute),
			CreatedAt: t0.Add(6 * time.Minute),
		},
		{
			ID:        "wt_arch_root",
			Name:      "legacy-work",
			RepoName:  "my-sdk",
			RepoPath:  "/tmp/repos/my-sdk",
			Archived:  true,
			UpdatedAt: t0.Add(15 * time.Minute),
			CreatedAt: t0.Add(1 * time.Minute),
		},
	}

	return Context{Config: cfg, Nodes: nodes}
}

func valuesOf(res Result) []string {
	out := make([]string, len(res.Candidates))
	for i, c := range res.Candidates {
		out[i] = c.Value
	}
	return out
}

func TestCompleteRootCommands(t *testing.T) {
	ctx := sampleCompletionContext(t)

	all := Complete([]string{""}, ctx)
	if all.Directive != DirectiveNoFileComp|DirectiveKeepOrder {
		t.Fatalf("unexpected directive: %d", all.Directive)
	}
	vals := valuesOf(all)
	if len(vals) < 15 || vals[0] != "up" {
		t.Fatalf("unexpected root command list: %v", vals)
	}
	foundCompletion := false
	for _, v := range vals {
		if v == "completion" {
			foundCompletion = true
		}
		if strings.HasPrefix(v, "__") {
			t.Fatalf("internal command %q should not appear in completion", v)
		}
	}
	if !foundCompletion {
		t.Fatalf("expected 'completion' in root commands: %v", vals)
	}

	pref := Complete([]string{"me"}, ctx)
	if !reflect.DeepEqual(valuesOf(pref), []string{"merge"}) {
		t.Fatalf("expected [merge], got %v", valuesOf(pref))
	}
}

func TestCompleteWorktreeTargets(t *testing.T) {
	ctx := sampleCompletionContext(t)

	// merge: only active forked children with existing parent; mounted first, then UpdatedAt desc.
	mergeRes := Complete([]string{"merge", ""}, ctx)
	wantMerge := []string{"wt_child_newer", "wt_child_mounted", "wt_child_unmounted"}
	if !reflect.DeepEqual(valuesOf(mergeRes), wantMerge) {
		t.Fatalf("merge candidates = %v, want %v", valuesOf(mergeRes), wantMerge)
	}
	if mergeRes.Candidates[1].Description != "pkce-tests -> oauth-pkce [my-api + my-web] (Feat)" {
		t.Fatalf("unexpected merge description: %q", mergeRes.Candidates[1].Description)
	}
	if mergeRes.Directive != DirectiveNoFileComp|DirectiveKeepOrder {
		t.Fatalf("unexpected merge directive: %d", mergeRes.Directive)
	}

	// Already satisfied single-arg command returns empty + NoFileComp.
	mergeDone := Complete([]string{"merge", "wt_child_mounted", ""}, ctx)
	if len(mergeDone.Candidates) != 0 || mergeDone.Directive != DirectiveNoFileComp {
		t.Fatalf("expected empty + NoFileComp after merge target, got %+v", mergeDone)
	}

	// diff: all active nodes; shows -> parent when parent exists.
	diffRes := Complete([]string{"diff", ""}, ctx)
	wantDiff := []string{"wt_child_orphan", "wt_child_newer", "wt_child_mounted", "wt_root01", "wt_child_unmounted"}
	if !reflect.DeepEqual(valuesOf(diffRes), wantDiff) {
		t.Fatalf("diff candidates = %v, want %v", valuesOf(diffRes), wantDiff)
	}
	if diffRes.Candidates[1].Description != "pkce-docs -> oauth-pkce [my-api] (Docs)" {
		t.Fatalf("unexpected diff description for child: %q", diffRes.Candidates[1].Description)
	}
	if diffRes.Candidates[3].Description != "oauth-pkce [my-api + my-web] (Feat)" {
		t.Fatalf("unexpected diff description for root: %q", diffRes.Candidates[3].Description)
	}

	// fork / attach / archive: active nodes.
	for _, sub := range []string{"fork", "attach", "archive"} {
		res := Complete([]string{sub, "wt_root"}, ctx)
		if !reflect.DeepEqual(valuesOf(res), []string{"wt_root01"}) {
			t.Fatalf("%s prefix candidates = %v, want [wt_root01]", sub, valuesOf(res))
		}
	}

	// detach positional 0: only active multi-repo nodes.
	detachRes := Complete([]string{"detach", ""}, ctx)
	wantDetach := []string{"wt_child_mounted", "wt_root01"}
	if !reflect.DeepEqual(valuesOf(detachRes), wantDetach) {
		t.Fatalf("detach candidates = %v, want %v", valuesOf(detachRes), wantDetach)
	}

	// unmount: only active AutoMount nodes.
	unmountRes := Complete([]string{"unmount", ""}, ctx)
	wantUnmount := []string{"wt_child_orphan", "wt_child_newer", "wt_child_mounted", "wt_root01"}
	if !reflect.DeepEqual(valuesOf(unmountRes), wantUnmount) {
		t.Fatalf("unmount candidates = %v, want %v", valuesOf(unmountRes), wantUnmount)
	}

	// unarchive: only archived nodes.
	unarchiveRes := Complete([]string{"unarchive", ""}, ctx)
	wantUnarchive := []string{"wt_child_archived", "wt_arch_root"}
	if !reflect.DeepEqual(valuesOf(unarchiveRes), wantUnarchive) {
		t.Fatalf("unarchive candidates = %v, want %v", valuesOf(unarchiveRes), wantUnarchive)
	}
	if !strings.Contains(unarchiveRes.Candidates[0].Description, "(archived)") {
		t.Fatalf("expected (archived) in description, got %q", unarchiveRes.Candidates[0].Description)
	}

	// open: active first, then archived.
	openRes := Complete([]string{"open", ""}, ctx)
	wantOpen := []string{"wt_child_orphan", "wt_child_newer", "wt_child_mounted", "wt_root01", "wt_child_unmounted", "wt_child_archived", "wt_arch_root"}
	if !reflect.DeepEqual(valuesOf(openRes), wantOpen) {
		t.Fatalf("open candidates = %v, want %v", valuesOf(openRes), wantOpen)
	}

	// Name fallback when prefix does not match any ID (no clutter for "" or "wt_").
	if res := Complete([]string{"merge", "wt_"}, ctx); len(res.Candidates) != 3 {
		t.Fatalf("expected 3 ID matches for wt_, got %v", valuesOf(res))
	}
	nameRes := Complete([]string{"merge", "pkce-"}, ctx)
	if !reflect.DeepEqual(valuesOf(nameRes), []string{"pkce-docs", "pkce-tests"}) {
		t.Fatalf("name fallback = %v, want [pkce-docs pkce-tests]", valuesOf(nameRes))
	}
	if nameRes.Candidates[0].Description != "wt_child_newer [my-api]" {
		t.Fatalf("unexpected name fallback desc: %q", nameRes.Candidates[0].Description)
	}
}

func TestCompleteDetachAndAttachRepos(t *testing.T) {
	ctx := sampleCompletionContext(t)

	// detach positional 1 by ID and by Name.
	detByID := Complete([]string{"detach", "wt_root01", ""}, ctx)
	if !reflect.DeepEqual(valuesOf(detByID), []string{"my-api", "my-web"}) {
		t.Fatalf("detach positional 1 = %v, want [my-api my-web]", valuesOf(detByID))
	}
	if detByID.Candidates[0].Description != "[primary] wt-api#t=1.10" {
		t.Fatalf("unexpected primary repo desc: %q", detByID.Candidates[0].Description)
	}

	detByName := Complete([]string{"detach", "oauth-pkce", "--repo", "my-w"}, ctx)
	if !reflect.DeepEqual(valuesOf(detByName), []string{"my-web"}) {
		t.Fatalf("detach --repo by name = %v, want [my-web]", valuesOf(detByName))
	}

	// attach excludes already attached repos (my-api, my-web) and offers my-sdk + FilterDirs.
	attPos1 := Complete([]string{"attach", "wt_root01", ""}, ctx)
	if !reflect.DeepEqual(valuesOf(attPos1), []string{"/tmp/repos/my-sdk"}) {
		t.Fatalf("attach positional 1 = %v, want [/tmp/repos/my-sdk]", valuesOf(attPos1))
	}
	if attPos1.Directive != DirectiveFilterDirs|DirectiveKeepOrder {
		t.Fatalf("expected FilterDirs|KeepOrder, got %d", attPos1.Directive)
	}

	attFlag := Complete([]string{"attach", "wt_root01", "--repo", ""}, ctx)
	if !reflect.DeepEqual(valuesOf(attFlag), []string{"/tmp/repos/my-sdk"}) {
		t.Fatalf("attach --repo = %v, want [/tmp/repos/my-sdk]", valuesOf(attFlag))
	}
}

func TestCompleteFlagsInlineAndSubcommands(t *testing.T) {
	ctx := sampleCompletionContext(t)

	// new: --repo is repeatable, --preset is non-repeatable.
	newFlags := Complete([]string{"new", "--preset", "agy", "--repo", "/tmp/repos/my-api", "-"}, ctx)
	vals := valuesOf(newFlags)
	if !contains(vals, "--repo") {
		t.Fatalf("expected repeatable --repo still suggested, got %v", vals)
	}
	if contains(vals, "--preset") {
		t.Fatalf("expected already-seen --preset omitted, got %v", vals)
	}

	// Inline --preset= and -preset=.
	inlineEq := Complete([]string{"new", "--preset=a"}, ctx)
	if !reflect.DeepEqual(valuesOf(inlineEq), []string{"--preset=agy"}) {
		t.Fatalf("inline --preset=a = %v, want [--preset=agy]", valuesOf(inlineEq))
	}
	singleDashEq := Complete([]string{"new", "-preset=c"}, ctx)
	if !reflect.DeepEqual(valuesOf(singleDashEq), []string{"-preset=claude", "-preset=codex"}) {
		t.Fatalf("inline -preset=c = %v, want [-preset=claude -preset=codex]", valuesOf(singleDashEq))
	}

	// Inline --tag=.
	tagEq := Complete([]string{"new", "--tag=f"}, ctx)
	if !reflect.DeepEqual(valuesOf(tagEq), []string{"--tag=Feat"}) {
		t.Fatalf("inline --tag=f = %v, want [--tag=Feat]", valuesOf(tagEq))
	}

	// End-of-flags `--` stops flag suggestions.
	afterDD := Complete([]string{"new", "--", "-"}, ctx)
	if len(afterDD.Candidates) != 0 || afterDD.Directive != DirectiveNoFileComp {
		t.Fatalf("expected no flags after `--`, got %+v", afterDD)
	}

	// fork flags appear only after first positional.
	forkFirst := Complete([]string{"fork", "-"}, ctx)
	if len(forkFirst.Candidates) != 0 {
		t.Fatalf("expected no flag suggestions before fork <target>, got %+v", forkFirst)
	}
	forkAfter := Complete([]string{"fork", "wt_root01", ""}, ctx)
	if !contains(valuesOf(forkAfter), "--prompt") || !contains(valuesOf(forkAfter), "--preset") {
		t.Fatalf("expected fork flags after target, got %v", valuesOf(forkAfter))
	}

	// ls / list flags.
	for _, cmd := range []string{"ls", "list"} {
		res := Complete([]string{cmd, ""}, ctx)
		if !reflect.DeepEqual(valuesOf(res), []string{"--all", "--json"}) {
			t.Fatalf("%s flags = %v, want [--all --json]", cmd, valuesOf(res))
		}
	}

	// tui and adopt flags.
	tuiRes := Complete([]string{"tui", "--"}, ctx)
	if !reflect.DeepEqual(valuesOf(tuiRes), []string{"--close-on-select"}) {
		t.Fatalf("tui flags = %v", valuesOf(tuiRes))
	}
	adoptRes := Complete([]string{"adopt", "th_123", "--p"}, ctx)
	if !reflect.DeepEqual(valuesOf(adoptRes), []string{"--preset"}) {
		t.Fatalf("adopt flags = %v", valuesOf(adoptRes))
	}

	// resume & session subcommands, flags, agents, and recorded session IDs.
	resTargets := Complete([]string{"resume", ""}, ctx)
	if !contains(valuesOf(resTargets), "wt_root01") || contains(valuesOf(resTargets), "wt_child_unmounted") {
		t.Fatalf("resume targets = %v, want mounted worktrees only", valuesOf(resTargets))
	}
	resFlags := Complete([]string{"resume", "wt_root01", "-"}, ctx)
	if !reflect.DeepEqual(valuesOf(resFlags), []string{"--session", "--agent", "--last"}) {
		t.Fatalf("resume flags = %v, want [--session --agent --last]", valuesOf(resFlags))
	}
	resSessions := Complete([]string{"resume", "wt_root01", "--session", ""}, ctx)
	if !reflect.DeepEqual(valuesOf(resSessions), []string{"agy-sess-1", "claude-sess-2"}) {
		t.Fatalf("resume --session = %v, want [agy-sess-1 claude-sess-2]", valuesOf(resSessions))
	}
	resAgents := Complete([]string{"resume", "wt_root01", "--agent", ""}, ctx)
	if contains(valuesOf(resAgents), "shell") || !contains(valuesOf(resAgents), "agy") || !contains(valuesOf(resAgents), "codex") || !contains(valuesOf(resAgents), "omp") {
		t.Fatalf("resume --agent = %v, want non-shell agents", valuesOf(resAgents))
	}
	sessSub := Complete([]string{"session", ""}, ctx)
	if !reflect.DeepEqual(valuesOf(sessSub), []string{"list", "record", "pick"}) {
		t.Fatalf("session subcommands = %v, want [list record pick]", valuesOf(sessSub))
	}
	sessListFlags := Complete([]string{"sessions", "ls", "wt_root01", "-"}, ctx)
	if !reflect.DeepEqual(valuesOf(sessListFlags), []string{"--agent", "--json"}) {
		t.Fatalf("sessions ls flags = %v, want [--agent --json]", valuesOf(sessListFlags))
	}

	// config subcommands and config init --force.
	cfgSub := Complete([]string{"config", ""}, ctx)
	if !reflect.DeepEqual(valuesOf(cfgSub), []string{"show", "edit", "init", "path"}) {
		t.Fatalf("config subcommands = %v", valuesOf(cfgSub))
	}
	cfgInit := Complete([]string{"config", "init", ""}, ctx)
	if !reflect.DeepEqual(valuesOf(cfgInit), []string{"--force"}) {
		t.Fatalf("config init flags = %v", valuesOf(cfgInit))
	}
	cfgInitDone := Complete([]string{"config", "init", "--force", ""}, ctx)
	if len(cfgInitDone.Candidates) != 0 {
		t.Fatalf("expected empty after --force, got %+v", cfgInitDone)
	}

	// completion shells.
	compSub := Complete([]string{"completion", ""}, ctx)
	if !reflect.DeepEqual(valuesOf(compSub), []string{"zsh", "bash", "fish"}) {
		t.Fatalf("completion shells = %v", valuesOf(compSub))
	}
}

func TestFormatSanitizationAndMissingFiles(t *testing.T) {
	res := Result{
		Candidates: []Candidate{
			{Value: "wt_1", Description: "feat\twith\nnewlines\r\n"},
		},
		Directive: DirectiveNoFileComp | DirectiveKeepOrder,
	}
	formatted := FormatResult(res, true)
	if formatted != "wt_1\tfeat with newlines\n:36\n" {
		t.Fatalf("unexpected formatted output: %q", formatted)
	}
	noDesc := FormatResult(res, false)
	if noDesc != "wt_1\n:36\n" {
		t.Fatalf("unexpected noDesc output: %q", noDesc)
	}

	missingRoot := t.TempDir()
	missingData := filepath.Join(missingRoot, "missing-data")
	missingCfg := filepath.Join(missingRoot, "missing-config", "config.toml")
	t.Setenv("DELTA_MUX_DATA_DIR", missingData)
	t.Setenv("DELTA_MUX_CONFIG", missingCfg)

	ctx := LoadContext()
	if len(ctx.Nodes) != 0 {
		t.Fatalf("expected 0 nodes when state.json missing, got %d", len(ctx.Nodes))
	}
	if len(ctx.Config.PresetNames()) == 0 {
		t.Fatal("expected default presets when config.toml missing")
	}
	if _, err := os.Stat(missingData); !os.IsNotExist(err) {
		t.Fatalf("LoadContext must not create missing data dir, err=%v", err)
	}
}

func TestShellScriptsSyntaxAndEndToEnd(t *testing.T) {
	if _, err := Script("powershell"); err == nil {
		t.Fatal("expected error for unsupported shell")
	}

	// Validate syntax with each available shell.
	for _, sh := range SupportedShells() {
		script, err := Script(sh)
		if err != nil {
			t.Fatalf("Script(%s) failed: %v", sh, err)
		}
		bin, err := exec.LookPath(sh)
		if err != nil {
			continue
		}
		scriptPath := filepath.Join(t.TempDir(), "comp."+sh)
		if err := os.WriteFile(scriptPath, []byte(script), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(bin, "-n", scriptPath)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s -n failed: %v\n%s", sh, err, string(out))
		}
	}

	// Build real delta-mux binary for end-to-end fish and bash completion checks.
	binDir := t.TempDir()
	binPath := filepath.Join(binDir, "delta-mux")
	buildCmd := exec.Command("go", "build", "-o", binPath, "../../cmd/delta-mux")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build delta-mux failed: %v\n%s", err, string(out))
	}

	dataDir := t.TempDir()
	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	root, err := st.Upsert(store.WorktreeNode{
		ID:        "wt_root01",
		Name:      "oauth-pkce",
		RepoName:  "my-api",
		RepoPath:  "/tmp/repos/my-api",
		Tag:       "Feat",
		AutoMount: true,
		Worktrees: []store.AttachedWorktree{
			{RepoName: "my-api", RepoPath: "/tmp/repos/my-api", WorktreeRef: "wt-api#t=1.10"},
			{RepoName: "my-web", RepoPath: "/tmp/repos/my-web", WorktreeRef: "wt-web#t=1.10"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Upsert(store.WorktreeNode{
		ID:        "wt_pkcetst",
		ParentID:  root.ID,
		Name:      "pkce-tests",
		RepoName:  "my-api",
		RepoPath:  "/tmp/repos/my-api",
		Tag:       "Feat",
		AutoMount: true,
	}); err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	if err := config.WriteDefault(cfgPath, true); err != nil {
		t.Fatal(err)
	}

	env := append(os.Environ(),
		"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"DELTA_MUX_DATA_DIR="+dataDir,
		"DELTA_MUX_CONFIG="+cfgPath,
	)

	// Fish end-to-end test.
	if fishBin, err := exec.LookPath("fish"); err == nil {
		fishHome := t.TempDir()
		fishScript, _ := Script("fish")
		fishCmd := exec.Command(fishBin, "-c", fishScript+`
echo "===MERGE==="
complete -C "delta-mux merge "
echo "===DETACH==="
complete -C "delta-mux detach wt_root01 "
echo "===PRESET==="
complete -C "delta-mux new --preset "
`)
		fishCmd.Env = append(env, "HOME="+fishHome)
		out, err := fishCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("fish completion e2e failed: %v\n%s", err, string(out))
		}
		got := string(out)
		if !strings.Contains(got, "wt_pkcetst\tpkce-tests -> oauth-pkce [my-api] (Feat)") {
			t.Fatalf("fish merge completion missing expected ID/description:\n%s", got)
		}
		if !strings.Contains(got, "my-web\twt-web#t=1.10") {
			t.Fatalf("fish detach completion missing my-web:\n%s", got)
		}
		if !strings.Contains(got, "agy\tAntigravity CLI") || !strings.Contains(got, "claude\tClaude Code CLI") || !strings.Contains(got, "omp\tOh My Pi CLI") {
			t.Fatalf("fish preset completion missing expected presets:\n%s", got)
		}
	}

	// Bash end-to-end test.
	if bashBin, err := exec.LookPath("bash"); err == nil {
		bashScript, _ := Script("bash")
		bashCmd := exec.Command(bashBin, "-c", bashScript+`
echo "===MERGE==="
COMP_WORDS=(delta-mux merge "")
COMP_CWORD=2
__delta_mux_complete
printf '%s\n' "${COMPREPLY[@]}"
echo "===PRESET_EQ_A==="
COMP_WORDS=(delta-mux new --preset = a)
COMP_CWORD=4
__delta_mux_complete
printf '%s\n' "${COMPREPLY[@]}"
echo "===PRESET_EQ==="
COMP_WORDS=(delta-mux new --preset =)
COMP_CWORD=3
__delta_mux_complete
printf '%s\n' "${COMPREPLY[@]}"
echo "===DETACH==="
COMP_WORDS=(delta-mux detach wt_root01 "")
COMP_CWORD=3
__delta_mux_complete
printf '%s\n' "${COMPREPLY[@]}"
`)
		bashCmd.Env = env
		out, err := bashCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("bash completion e2e failed: %v\n%s", err, string(out))
		}
		got := string(out)
		if !strings.Contains(got, "===MERGE===\nwt_pkcetst\n") {
			t.Fatalf("bash merge completion unexpected:\n%s", got)
		}
		if !strings.Contains(got, "===PRESET_EQ_A===\nagy\n") {
			t.Fatalf("bash --preset=a completion unexpected:\n%s", got)
		}
		if !strings.Contains(got, "===PRESET_EQ===\n=agy\n=claude\n=codex\n=omp\n=shell\n") {
			t.Fatalf("bash --preset= completion unexpected:\n%s", got)
		}
		if !strings.Contains(got, "===DETACH===\nmy-api\nmy-web\n") {
			t.Fatalf("bash detach completion unexpected:\n%s", got)
		}
	}
}

func contains(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}
