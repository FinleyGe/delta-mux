package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/FinleyGe/delta-mux/internal/completion"
	"github.com/FinleyGe/delta-mux/internal/config"
	"github.com/FinleyGe/delta-mux/internal/daemon"
	"github.com/FinleyGe/delta-mux/internal/delta"
	"github.com/FinleyGe/delta-mux/internal/mux"
	"github.com/FinleyGe/delta-mux/internal/store"
	"github.com/FinleyGe/delta-mux/internal/tui"
)

var version = "0.1.0-dev"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "delta-mux: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return cmdUp(nil)
	}
	switch args[0] {
	case "up":
		return cmdUp(args[1:])
	case "tui":
		return cmdTUI(args[1:])
	case "daemon":
		return cmdDaemon(args[1:])
	case "new":
		return cmdNew(args[1:])
	case "fork":
		return cmdFork(args[1:])
	case "attach":
		return cmdAttach(args[1:])
	case "detach":
		return cmdDetach(args[1:])
	case "ls", "list":
		return cmdList(args[1:])
	case "diff":
		return cmdDiff(args[1:])
	case "merge":
		return cmdMerge(args[1:])
	case "unmount":
		return cmdUnmount(args[1:])
	case "archive":
		return cmdArchive(args[1:])
	case "unarchive":
		return cmdUnarchive(args[1:])
	case "open":
		return cmdOpen(args[1:])
	case "rename":
		return cmdRename(args[1:])
	case "adopt":
		return cmdAdopt(args[1:])
	case "session", "sessions":
		return cmdSession(args[1:])
	case "resume":
		return cmdResume(args[1:])
	case "config":
		return cmdConfig(args[1:])
	case "completion":
		return cmdCompletion(args[1:])
	case "__complete":
		return cmdComplete(args[1:], true)
	case "__completeNoDesc":
		return cmdComplete(args[1:], false)
	case "doctor":
		return cmdDoctor(args[1:])
	case "version", "--version", "-v":
		fmt.Printf("delta-mux %s (daemon api v%d)\n", version, daemon.DaemonAPIVersion)
		return nil
	case "help", "--help", "-h":
		printUsage()
		return nil
	default:
		printUsage()
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func printUsage() {
	fmt.Print(`delta-mux — Delta worktree manager & Zellij multiplexer

Usage:
  delta-mux                        Start/attach Zellij session (or open TUI if already inside Zellij)
  delta-mux up                     Same as bare delta-mux
  delta-mux tui [--close-on-select] Open Bubbletea worktree manager TUI
  delta-mux daemon                 Run foreground worktree mount supervisor daemon

Worktree commands (every item = 1 isolated Delta thread with 1+ attached repos):
  delta-mux new [--repo <path>]... [--name <name>] [--tag <tag>] [--preset <p>] [--rev <rev>] [--no-tab]
  delta-mux fork <target> [--name <name>] [--tag <tag>] [--prompt <text>] [--preset <p>] [--no-tab]
  delta-mux attach <target> [--repo <path>] [--rev <rev>]
  delta-mux detach <target> <repo-name-or-ref>
  delta-mux ls [--all] [--json]
  delta-mux diff <target>
  delta-mux merge <target>
  delta-mux unmount <target>       Close tab & stop local mount (keeps Delta thread active)
  delta-mux archive <target>       Archive & unmount (never deletes history)
  delta-mux unarchive <target>     Restore archived worktree & remount
  delta-mux open <target>          Open worktree thread in Delta Desktop
  delta-mux rename <target> <name|--auto> Rename worktree & sync Delta thread title (or restore auto)
  delta-mux adopt <thread-id> [--name <name>] [--tag <tag>] [--preset <p>]
  delta-mux resume <target> [--session <id>] [--agent <name>] [--last]
  delta-mux session list <target> [--agent <name>] [--json]
  delta-mux session record --node <id> --agent <name> --id <session-id> [--title <t>] [--dir <d>]
  delta-mux session pick --node <id> --agent <name> [--cwd <dir>]

Utility commands:
  delta-mux config show            Show active config, presets, and keybindings
  delta-mux config edit            Open config.toml in $VISUAL / $EDITOR
  delta-mux config init [--force]  Write starter config.toml
  delta-mux config path            Show config and data directory paths
  delta-mux completion <zsh|bash|fish> Generate shell completion script
  delta-mux doctor                 Check delta, zellij, config, and daemon health
  delta-mux version                Show version
`)
}

func selfExecutable() string {
	if p, err := os.Executable(); err == nil && p != "" {
		return p
	}
	return "delta-mux"
}

func ensureClient(ctx context.Context) (*daemon.IPCClient, config.Config, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, cfg, err
	}
	client, err := daemon.EnsureDaemon(ctx, config.DataDir(), selfExecutable())
	if err != nil {
		return nil, cfg, err
	}
	return client, cfg, nil
}

func cmdUp(args []string) error {
	fs := flag.NewFlagSet("up", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	_ = config.WriteDefault(config.ConfigPath(), false)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	client, err := daemon.EnsureDaemon(ctx, config.DataDir(), selfExecutable())
	cancel()
	if err != nil {
		return err
	}

	// If already inside a Zellij session, open the TUI directly instead of nesting Zellij.
	if os.Getenv("ZELLIJ") != "" {
		return tui.Run(tui.Options{Client: client, DataDir: config.DataDir(), Theme: cfg.Theme})
	}

	drv := mux.NewZellijDriver("", cfg.ZellijSession, store.LauncherDir(config.DataDir()))
	toggleKey := cfg.EffectiveToggleTUIKey()
	attachCmd, err := drv.AttachCommandWithOptions(mux.AttachOptions{
		ToggleTUIKey:      toggleKey,
		DeltaMuxBin:       selfExecutable(),
		RuntimeConfigPath: store.ZellijRuntimeConfigPath(config.DataDir()),
	})
	if err != nil {
		return err
	}
	attachCmd.Stdin = os.Stdin
	attachCmd.Stdout = os.Stdout
	attachCmd.Stderr = os.Stderr
	if toggleKey != "" {
		fmt.Fprintf(os.Stderr, "Attaching Zellij session %q (press %s to toggle floating TUI, or run `delta-mux` in any pane)...\n", cfg.ZellijSession, toggleKey)
	} else {
		fmt.Fprintf(os.Stderr, "Attaching Zellij session %q (run `delta-mux` in any pane to open the TUI; run `delta-mux doctor` for optional Zellij locked-mode tips)...\n", cfg.ZellijSession)
	}
	return attachCmd.Run()
}

func cmdTUI(args []string) error {
	fs := flag.NewFlagSet("tui", flag.ContinueOnError)
	closeOnSelect := fs.Bool("close-on-select", false, "exit TUI after switching to a worktree tab")
	if err := fs.Parse(args); err != nil {
		return err
	}

	sigCtx, stopSig := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopSig()

	cfg, err := config.Load()
	if err != nil {
		return err
	}

	var guard *tui.FloatingGuard
	closeSelf := false
	if *closeOnSelect {
		session := strings.TrimSpace(os.Getenv("ZELLIJ_SESSION_NAME"))
		if session == "" {
			session = cfg.ZellijSession
		}
		rawPaneID := strings.TrimSpace(os.Getenv("ZELLIJ_PANE_ID"))
		var paneCtrl tui.PaneController
		if rawPaneID != "" {
			paneCtrl = mux.NewZellijDriver("", session, store.LauncherDir(config.DataDir()))
		}
		var shouldRun bool
		guard, shouldRun, err = tui.AcquireFloatingGuard(sigCtx, tui.GuardOptions{
			DataDir:      config.DataDir(),
			Session:      session,
			RawPaneID:    rawPaneID,
			Panes:        paneCtrl,
			IgnoreSIGHUP: true,
		})
		if err != nil {
			return err
		}
		if !shouldRun {
			return nil
		}
		defer func() {
			guard.Release(closeSelf)
		}()
	}

	ctx, cancel := context.WithTimeout(sigCtx, 20*time.Second)
	client, err := daemon.EnsureDaemon(ctx, config.DataDir(), selfExecutable())
	cancel()
	if err != nil {
		if sigCtx.Err() != nil {
			closeSelf = true
			return nil
		}
		return err
	}

	currentNodeID, currentTabID, currentTabName := detectCurrentTabForTUI(sigCtx, cfg.ZellijSession)
	err = tui.Run(tui.Options{
		Client:         client,
		DataDir:        config.DataDir(),
		CloseOnSelect:  *closeOnSelect,
		Theme:          cfg.Theme,
		Context:        sigCtx,
		CurrentNodeID:  currentNodeID,
		CurrentTabID:   currentTabID,
		CurrentTabName: currentTabName,
	})
	if err == nil {
		closeSelf = true
	}
	return err
}

func cmdDaemon(args []string) error {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	st, err := store.Open(config.DataDir())
	if err != nil {
		return err
	}
	deltaClient, err := delta.NewClient("")
	if err != nil {
		return err
	}
	drv := mux.NewZellijDriver("", cfg.ZellijSession, store.LauncherDir(config.DataDir()))
	srv := daemon.NewServer(version, st, cfg, deltaClient, drv)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return srv.Serve(ctx)
}

type stringSliceFlag []string

func (s *stringSliceFlag) String() string {
	return strings.Join(*s, ",")
}

func (s *stringSliceFlag) Set(v string) error {
	if trimmed := strings.TrimSpace(v); trimmed != "" {
		*s = append(*s, trimmed)
	}
	return nil
}

func cmdNew(args []string) error {
	fs := flag.NewFlagSet("new", flag.ContinueOnError)
	var repos stringSliceFlag
	fs.Var(&repos, "repo", "path to local git repository (repeatable; defaults to current directory)")
	name := fs.String("name", "", "worktree name (optional, defaults to New Thread)")
	tag := fs.String("tag", "", "optional tag/group (e.g. Feat, Perf)")
	preset := fs.String("preset", "", "startup preset (e.g. agy, claude, codex, omp, shell)")
	rev := fs.String("rev", "", "optional git revision for primary repo (defaults to HEAD)")
	noTab := fs.Bool("no-tab", false, "do not open a Zellij tab")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(repos) == 0 {
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		repos = append(repos, cwd)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	client, _, err := ensureClient(ctx)
	if err != nil {
		return err
	}
	var resp daemon.ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees", daemon.CreateWorktreeRequest{
		RepoPath:   repos[0],
		ExtraRepos: repos[1:],
		Name:       strings.TrimSpace(*name),
		Tag:        strings.TrimSpace(*tag),
		Revision:   strings.TrimSpace(*rev),
		Preset:     strings.TrimSpace(*preset),
		OpenTab:    !*noTab,
	}, &resp); err != nil {
		return err
	}
	printNodeAction("Created", resp)
	return nil
}

func cmdAttach(args []string) error {
	target, rest, ok := resolveTargetArg(args)
	if !ok {
		return fmt.Errorf("usage: delta-mux attach [<target>] [--repo <path>] [--rev <rev>]")
	}
	fs := flag.NewFlagSet("attach", flag.ContinueOnError)
	repo := fs.String("repo", "", "path to local git repository to attach (defaults to current directory)")
	rev := fs.String("rev", "", "optional git revision (defaults to HEAD)")
	if err := fs.Parse(rest); err != nil {
		return err
	}
	repoPath := strings.TrimSpace(*repo)
	if repoPath == "" {
		if fs.NArg() > 0 {
			repoPath = strings.TrimSpace(fs.Arg(0))
		} else {
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			repoPath = cwd
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	client, _, err := ensureClient(ctx)
	if err != nil {
		return err
	}
	var resp daemon.ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+target+"/attach", daemon.AttachRepoRequest{
		RepoPath: repoPath,
		Revision: strings.TrimSpace(*rev),
	}, &resp); err != nil {
		return err
	}
	printNodeAction("Updated", resp)
	return nil
}

func cmdDetach(args []string) error {
	target, rest, ok := resolveTargetArg(args)
	if !ok {
		return fmt.Errorf("usage: delta-mux detach [<target>] <repo-name-or-ref>")
	}
	fs := flag.NewFlagSet("detach", flag.ContinueOnError)
	repo := fs.String("repo", "", "attached repository name or worktree ref to detach")
	if err := fs.Parse(rest); err != nil {
		return err
	}
	spec := strings.TrimSpace(*repo)
	if spec == "" && fs.NArg() > 0 {
		spec = strings.TrimSpace(fs.Arg(0))
	}
	if spec == "" {
		return fmt.Errorf("usage: delta-mux detach <target> <repo-name-or-ref>")
	}

	req := daemon.DetachRepoRequest{RepoName: spec}
	if strings.Contains(spec, "#t=") || len(spec) >= 32 {
		req = daemon.DetachRepoRequest{WorktreeRef: spec, RepoName: spec}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	client, _, err := ensureClient(ctx)
	if err != nil {
		return err
	}
	var resp daemon.ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+target+"/detach", req, &resp); err != nil {
		return err
	}
	printNodeAction("Updated", resp)
	return nil
}

func currentTabTarget() string {
	if id := strings.TrimSpace(os.Getenv("DELTA_MUX_NODE_ID")); id != "" {
		return id
	}
	return strings.TrimSpace(os.Getenv("WT_THREAD_ID"))
}

func resolveTargetArg(args []string) (target string, rest []string, ok bool) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		if cur := currentTabTarget(); cur != "" {
			return cur, args, true
		}
		return "", args, false
	}
	if args[0] == "." {
		if cur := currentTabTarget(); cur != "" {
			return cur, args[1:], true
		}
		return "", args[1:], false
	}
	return args[0], args[1:], true
}

func detectCurrentTabForTUI(ctx context.Context, defaultSession string) (nodeID, tabID, tabName string) {
	if cur := currentTabTarget(); cur != "" {
		return cur, "", ""
	}
	rawPaneID := strings.TrimSpace(os.Getenv("ZELLIJ_PANE_ID"))
	if rawPaneID == "" {
		return "", "", ""
	}
	paneID, ok := mux.ParsePaneID(rawPaneID)
	if !ok {
		return "", "", ""
	}
	session := strings.TrimSpace(os.Getenv("ZELLIJ_SESSION_NAME"))
	if session == "" {
		session = defaultSession
	}
	drv := mux.NewZellijDriver("", session, store.LauncherDir(config.DataDir()))
	pCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	panes, err := drv.ListPanes(pCtx)
	if err != nil {
		return "", "", ""
	}
	for _, p := range panes {
		if p.ID == paneID && !p.IsPlugin {
			tid := ""
			if p.TabID >= 0 {
				tid = fmt.Sprintf("%d", p.TabID)
			}
			return "", tid, strings.TrimSpace(p.TabName)
		}
	}
	return "", "", ""
}

func cmdFork(args []string) error {
	target, rest, ok := resolveTargetArg(args)
	if !ok {
		return fmt.Errorf("usage: delta-mux fork [<target>] [--name <name>] [--tag <tag>] [--prompt <text>] [--preset <p>]")
	}
	fs := flag.NewFlagSet("fork", flag.ContinueOnError)
	name := fs.String("name", "", "forked worktree name (optional, defaults to Fork)")
	tag := fs.String("tag", "", "optional tag (inherits parent by default)")
	prompt := fs.String("prompt", "", "subtask handoff prompt written into handoff.md")
	preset := fs.String("preset", "", "startup preset")
	noTab := fs.Bool("no-tab", false, "do not open a Zellij tab")
	if err := fs.Parse(rest); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	client, _, err := ensureClient(ctx)
	if err != nil {
		return err
	}
	var resp daemon.ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+target+"/fork", daemon.ForkWorktreeRequest{
		Name:    strings.TrimSpace(*name),
		Tag:     strings.TrimSpace(*tag),
		Prompt:  strings.TrimSpace(*prompt),
		Preset:  strings.TrimSpace(*preset),
		OpenTab: !*noTab,
	}, &resp); err != nil {
		return err
	}
	printNodeAction("Forked", resp)
	if resp.Node.Node.HandoffFile != "" {
		fmt.Printf("  handoff: %s\n", resp.Node.Node.HandoffFile)
	}
	return nil
}

func cmdList(args []string) error {
	fs := flag.NewFlagSet("ls", flag.ContinueOnError)
	showAll := fs.Bool("all", false, "include archived worktrees")
	asJSON := fs.Bool("json", false, "print JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client, _, err := ensureClient(ctx)
	if err != nil {
		return err
	}
	var snap daemon.StateSnapshot
	if err := client.GetJSON(ctx, "/api/state", &snap); err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(snap)
	}

	count := 0
	for _, nv := range snap.Nodes {
		if !*showAll && nv.Node.Archived {
			continue
		}
		count++
		status := "unmounted"
		if nv.Node.Archived {
			status = "archived"
		} else if nv.Mounted {
			status = "mounted"
			if nv.Git.Dirty {
				status = fmt.Sprintf("mounted (%d dirty)", nv.Git.ChangedCount)
			}
		}
		tag := nv.Node.Tag
		if tag == "" {
			tag = "Untagged"
		}
		prefix := ""
		if nv.Node.ParentID != "" {
			prefix = "└─ "
		}
		fmt.Printf("%-12s %s%-26s %-22s %-10s %s\n",
			nv.Node.ID, prefix, nv.Node.Name, nv.Node.RepoSummary(), tag, status)
	}
	if count == 0 {
		fmt.Println("No worktrees tracked yet. Run `delta-mux` or `delta-mux new --repo <path> --name <name>`.")
	}
	return nil
}

func cmdDiff(args []string) error {
	target, _, ok := resolveTargetArg(args)
	if !ok {
		return fmt.Errorf("usage: delta-mux diff [<id-or-name>]")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	client, _, err := ensureClient(ctx)
	if err != nil {
		return err
	}
	var resp daemon.DiffResponse
	if err := client.GetJSON(ctx, "/api/worktrees/"+target+"/diff", &resp); err != nil {
		return err
	}
	if resp.Mode == "merge" {
		fmt.Printf("Merge Preview: %s -> %s\n", resp.ChildName, resp.ParentName)
	} else {
		fmt.Printf("Local Diff: %s\n", resp.ChildName)
	}
	if len(resp.Conflicts) > 0 {
		fmt.Printf("Conflicts (%d):\n", len(resp.Conflicts))
		for _, c := range resp.Conflicts {
			fmt.Printf("  ! %s\n", c)
		}
	}
	for _, f := range resp.Files {
		added, deleted := 0, 0
		if f.Content != nil {
			added, deleted = f.Content.Added, f.Content.Deleted
		}
		fmt.Printf("  %-8s %s (+%d -%d)\n", f.Status, f.Path, added, deleted)
	}
	if strings.TrimSpace(resp.Patch) != "" {
		fmt.Println()
		fmt.Println(resp.Patch)
	}
	return nil
}

func cmdMerge(args []string) error {
	target, _, ok := resolveTargetArg(args)
	if !ok {
		return fmt.Errorf("usage: delta-mux merge [<id-or-name>]")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	client, _, err := ensureClient(ctx)
	if err != nil {
		return err
	}
	var resp daemon.MergeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+target+"/merge", nil, &resp); err != nil {
		return err
	}
	fmt.Println(resp.Notice)
	if len(resp.Conflicts) > 0 {
		fmt.Println("\nConflicting files:")
		for _, c := range resp.Conflicts {
			fmt.Printf("  ! %s\n", c)
		}
		fmt.Println("\nSuggested agent conflict-resolution prompt:")
		fmt.Println(resp.ConflictPrompt)
	}
	return nil
}

func cmdUnmount(args []string) error {
	target, _, ok := resolveTargetArg(args)
	if !ok {
		return fmt.Errorf("usage: delta-mux unmount [<id-or-name>]")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	client, _, err := ensureClient(ctx)
	if err != nil {
		return err
	}
	var resp daemon.ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+target+"/unmount", nil, &resp); err != nil {
		return err
	}
	fmt.Printf("Unmounted %q (%s) (Delta thread kept active; press Enter to remount)\n", resp.Node.Node.Name, resp.Node.Node.ID)
	return nil
}

func cmdArchive(args []string) error {
	target, _, ok := resolveTargetArg(args)
	if !ok {
		return fmt.Errorf("usage: delta-mux archive [<id-or-name>]")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	client, _, err := ensureClient(ctx)
	if err != nil {
		return err
	}
	var resp daemon.ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+target+"/archive", nil, &resp); err != nil {
		return err
	}
	fmt.Printf("Archived & unmounted %q (%s)\n", resp.Node.Node.Name, resp.Node.Node.ID)
	for _, child := range resp.ArchivedChildren {
		fmt.Printf("  archived child %q (%s)\n", child.Node.Name, child.Node.ID)
	}
	for _, tid := range resp.ArchivedSubthreadIDs {
		fmt.Printf("  archived subthread %s\n", tid)
	}
	if resp.Notice != "" {
		fmt.Printf("  note: %s\n", resp.Notice)
	}

	return nil
}

func cmdUnarchive(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: delta-mux unarchive <id-or-name>")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	client, _, err := ensureClient(ctx)
	if err != nil {
		return err
	}
	var resp daemon.ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+args[0]+"/unarchive", nil, &resp); err != nil {
		return err
	}
	fmt.Printf("Unarchived %q (%s) -> %s\n", resp.Node.Node.Name, resp.Node.Node.ID, resp.Node.Node.MountDir)
	return nil
}

func cmdOpen(args []string) error {
	target, _, ok := resolveTargetArg(args)
	if !ok {
		return fmt.Errorf("usage: delta-mux open [<id-or-name>]")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client, _, err := ensureClient(ctx)
	if err != nil {
		return err
	}
	if err := client.PostJSON(ctx, "/api/worktrees/"+target+"/open", nil, nil); err != nil {
		return err
	}
	fmt.Println("Opened in Delta Desktop.")
	return nil
}

func cmdRename(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: delta-mux rename [<id-or-name>] <new-title|--auto>")
	}
	var target string
	var rest []string
	switch {
	case strings.HasPrefix(args[0], "-"):
		cur := currentTabTarget()
		if cur == "" {
			return fmt.Errorf("usage: delta-mux rename <id-or-name> <new-title|--auto>")
		}
		target, rest = cur, args
	case args[0] == ".":
		cur := currentTabTarget()
		if cur == "" || len(args) < 2 {
			return fmt.Errorf("usage: delta-mux rename <id-or-name> <new-title|--auto>")
		}
		target, rest = cur, args[1:]
	case len(args) == 1:
		cur := currentTabTarget()
		if cur == "" {
			return fmt.Errorf("usage: delta-mux rename <id-or-name> <new-title|--auto>")
		}
		target, rest = cur, args
	default:
		target, rest = args[0], args[1:]
	}
	fs := flag.NewFlagSet("rename", flag.ContinueOnError)
	auto := fs.Bool("auto", false, "restore automatic title syncing from agent sessions")
	if err := fs.Parse(rest); err != nil {
		return err
	}
	req := daemon.RenameRequest{Auto: *auto}
	if !*auto {
		newName := strings.TrimSpace(strings.Join(fs.Args(), " "))
		if newName == "" {
			return fmt.Errorf("usage: delta-mux rename <id-or-name> <new-title|--auto>")
		}
		req.Name = newName
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client, _, err := ensureClient(ctx)
	if err != nil {
		return err
	}
	var resp daemon.ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+target+"/rename", req, &resp); err != nil {
		return err
	}
	if *auto {
		fmt.Printf("Restored auto title for %s -> %q\n", resp.Node.Node.ID, resp.Node.Node.Name)
	} else {
		fmt.Printf("Renamed %s -> %q\n", resp.Node.Node.ID, resp.Node.Node.Name)
	}
	if resp.Notice != "" {
		fmt.Fprintf(os.Stderr, "Note: %s\n", resp.Notice)
	}
	return nil
}


func cmdAdopt(args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("usage: delta-mux adopt <thread-id> [--name <name>] [--tag <tag>] [--preset <p>]")
	}
	threadID := args[0]
	fs := flag.NewFlagSet("adopt", flag.ContinueOnError)
	name := fs.String("name", "", "display name")
	tag := fs.String("tag", "", "optional tag")
	preset := fs.String("preset", "", "startup preset")
	noTab := fs.Bool("no-tab", false, "do not open a Zellij tab")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	client, _, err := ensureClient(ctx)
	if err != nil {
		return err
	}
	var resp daemon.ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/adopt", daemon.AdoptRequest{
		ThreadID: threadID,
		Name:     strings.TrimSpace(*name),
		Tag:      strings.TrimSpace(*tag),
		Preset:   strings.TrimSpace(*preset),
		OpenTab:  !*noTab,
	}, &resp); err != nil {
		return err
	}
	printNodeAction("Adopted", resp)
	return nil
}

func cmdConfig(args []string) error {
	if len(args) == 0 || args[0] == "path" {
		fmt.Printf("config.toml : %s\n", config.ConfigPath())
		fmt.Printf("data dir    : %s\n", config.DataDir())
		fmt.Printf("socket      : %s\n", store.SocketPath(config.DataDir()))
		return nil
	}
	if args[0] == "show" {
		cfg, err := config.Load()
		if err != nil {
			return err
		}
		theme := cfg.Theme
		if theme == "" {
			theme = "auto"
		}
		fmt.Printf("config.toml    : %s\n", config.ConfigPath())
		fmt.Printf("default_preset : %s\n", cfg.DefaultPreset)
		fmt.Printf("resume_policy  : %s\n", cfg.EffectiveResumePolicy())
		fmt.Printf("theme          : %s\n", theme)
		fmt.Printf("zellij_session : %s\n", cfg.ZellijSession)
		if tk := cfg.EffectiveToggleTUIKey(); tk != "" {
			fmt.Printf("toggle_tui_key : %s (auto-injected into Zellij on startup)\n\n", tk)
		} else {
			fmt.Printf("toggle_tui_key : (disabled)\n\n")
		}
		fmt.Println("Presets (startup shell commands):")
		for _, name := range cfg.PresetNames() {
			p := cfg.Presets[name]
			marker := " "
			if name == cfg.DefaultPreset {
				marker = "*"
			}
			cmdStr := p.Command
			if strings.TrimSpace(cmdStr) == "" {
				cmdStr = "(interactive login $SHELL)"
			}
			fmt.Printf("  %s %-10s command       : %s\n", marker, name, cmdStr)
			if strings.TrimSpace(p.ForkCommand) != "" {
				fmt.Printf("               fork_command  : %s\n", p.ForkCommand)
			}
			if strings.TrimSpace(p.ResumeCommand) != "" {
				fmt.Printf("               resume_command: %s\n", p.ResumeCommand)
			}
		}
		kb := cfg.Keybindings.WithDefaults()
		fmt.Println("\nTUI Keybindings ([keybindings] in config.toml):")
		for _, row := range []struct {
			name string
			keys []string
		}{
			{"focus", kb.Focus},
			{"resume", kb.Resume},
			{"unmount", kb.Unmount},
			{"new", kb.New},
			{"fork", kb.Fork},
			{"diff", kb.Diff},
			{"merge", kb.Merge},
			{"archive", kb.Archive},
			{"unarchive", kb.Unarchive},
			{"open_delta", kb.OpenDelta},
			{"tag", kb.Tag},
			{"preset", kb.Preset},
			{"projects", kb.Projects},
			{"group", kb.Group},
			{"filter", kb.Filter},
			{"show_archived", kb.ShowArchived},
			{"refresh", kb.Refresh},
			{"settings", kb.Settings},
			{"help", kb.Help},
			{"up", kb.Up},
			{"down", kb.Down},
			{"left", kb.Left},
			{"right", kb.Right},
			{"toggle_group", kb.ToggleGroup},
			{"quit", kb.Quit},
		} {
			fmt.Printf("  %-15s %s\n", row.name, config.FormatKeys(row.keys))
		}
		fmt.Println("\nZellij: preserves your native Zellij config & keybindings; auto-injects toggle_tui_key via runtime overlay on startup (set toggle_tui_key = \"\" to disable).")
		return nil
	}
	if args[0] == "edit" {
		cfgPath := config.ConfigPath()
		if err := config.WriteDefault(cfgPath, false); err != nil {
			return err
		}
		editor := strings.TrimSpace(os.Getenv("VISUAL"))
		if editor == "" {
			editor = strings.TrimSpace(os.Getenv("EDITOR"))
		}
		if editor == "" {
			editor = "vi"
		}
		fields := strings.Fields(editor)
		cmd := exec.Command(fields[0], append(fields[1:], cfgPath)...)
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()
	}
	if args[0] == "init" {
		fs := flag.NewFlagSet("config init", flag.ContinueOnError)
		force := fs.Bool("force", false, "overwrite existing config.toml")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if err := config.WriteDefault(config.ConfigPath(), *force); err != nil {
			return err
		}
		fmt.Printf("Initialized:\n  %s\n", config.ConfigPath())
		return nil
	}
	return fmt.Errorf("usage: delta-mux config [show | edit | init [--force] | path]")
}

func cmdCompletion(args []string) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, completion.UsageText())
		return fmt.Errorf("usage: delta-mux completion <zsh|bash|fish>")
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Print(completion.UsageText())
		return nil
	}
	script, err := completion.Script(args[0])
	if err != nil {
		fmt.Fprint(os.Stderr, completion.UsageText())
		return err
	}
	fmt.Print(script)
	return nil
}

func cmdComplete(args []string, includeDesc bool) error {
	ctx := completion.LoadContext()
	res := completion.Complete(args, ctx)
	fmt.Print(completion.FormatResult(res, includeDesc))
	return nil
}

func cmdDoctor(args []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	okAll := true
	check := func(label string, ok bool, detail string) {
		icon := "✓"
		if !ok {
			icon = "✗"
			okAll = false
		}
		fmt.Printf("  %s %-16s %s\n", icon, label, detail)
	}

	fmt.Printf("delta-mux doctor (%s)\n\n", version)

	// 1. Config
	cfg, cfgErr := config.Load()
	if cfgErr != nil {
		check("config.toml", false, cfgErr.Error())
	} else {
		check("config.toml", true, fmt.Sprintf("%s (default_preset=%s, presets=%d)", config.ConfigPath(), cfg.DefaultPreset, len(cfg.Presets)))
	}

	// 2. Delta CLI + contract
	deltaClient, dErr := delta.NewClient("")
	if dErr != nil {
		check("delta CLI", false, dErr.Error())
	} else {
		contract, cErr := deltaClient.Contract(ctx)
		if cErr != nil {
			check("delta CLI", false, fmt.Sprintf("%s (contract error: %v)", deltaClient.BinPath, cErr))
		} else if vErr := delta.ValidateContract(contract); vErr != nil {
			check("delta CLI", false, vErr.Error())
		} else {
			check("delta CLI", true, fmt.Sprintf("%s (contract v%d..v%d)", deltaClient.BinPath, contract.Min, contract.Max))
		}
	}

	// 3. Zellij
	drv := mux.NewZellijDriver("", cfg.ZellijSession, store.LauncherDir(config.DataDir()))
	if ver, err := drv.Version(ctx); err != nil {
		check("zellij", false, err.Error())
	} else {
		check("zellij", true, fmt.Sprintf("%s (%s)", ver, drv.BinPath))
	}

	// 4. Daemon health
	client, err := daemon.EnsureDaemon(ctx, config.DataDir(), selfExecutable())
	if err != nil {
		check("mount daemon", false, err.Error())
	} else if hr, ok := client.Health(ctx); !ok {
		check("mount daemon", false, "health check failed")
	} else {
		check("mount daemon", true, fmt.Sprintf("pid=%d api=v%d active_mounts=%d sock=%s", hr.PID, hr.APIVersion, hr.Mounts, store.SocketPath(config.DataDir())))
	}

	// 5. Floating TUI hotkey status + optional Zellij locked-mode hint
	nativeCfgPath, nativeCfgContent, nativeFound := mux.FindNativeZellijConfig()
	toggleKey := cfg.EffectiveToggleTUIKey()
	switch {
	case nativeFound && mux.HasDeltaMuxKeybind(nativeCfgContent):
		fmt.Printf("  ✓ %-16s custom binding detected in %s (auto-injection skipped)\n", "floating hotkey", nativeCfgPath)
	case toggleKey != "":
		fmt.Printf("  ✓ %-16s %s (auto-injected via runtime overlay on startup; native Zellij keybinds untouched)\n", "floating hotkey", toggleKey)
	default:
		fmt.Printf("  i %-16s auto-injection disabled (toggle_tui_key = \"\")\n", "floating hotkey")
	}

	if nativeFound && mux.HasLockedDefaultMode(nativeCfgContent) {
		fmt.Printf("  ✓ %-16s default_mode \"locked\" detected (%s)\n", "zellij mode", nativeCfgPath)
	} else {
		targetHint := "~/.config/zellij/config.kdl"
		if nativeCfgPath != "" {
			targetHint = nativeCfgPath
		}
		fmt.Printf("  i %-16s delta-mux preserves all native Zellij keybindings.\n", "zellij tip")
		fmt.Printf("    %-16s To avoid Ctrl+p/o/b/t conflicts with coding agents, consider adding `default_mode \"locked\"`\n", "")
		fmt.Printf("    %-16s to %s (press Ctrl+g anytime to toggle locked/normal mode):\n\n", "", targetHint)
		for _, line := range strings.Split(strings.TrimRight(mux.RecommendedZellijLockedConfig(), "\n"), "\n") {
			fmt.Printf("      %s\n", line)
		}
		fmt.Println()
	}

	if !okAll {
		return fmt.Errorf("one or more checks failed")
	}
	return nil
}

func printNodeAction(verb string, resp daemon.ActionNodeResponse) {
	n := resp.Node.Node
	fmt.Printf("%s %q (%s)\n", verb, n.Name, n.ID)
	wts := n.EffectiveWorktrees()
	if len(wts) > 1 {
		fmt.Printf("  repos   : %s (%d)\n", n.RepoSummary(), len(wts))
		fmt.Printf("  thread  : %s\n", n.ThreadID)
		for i, wt := range wts {
			role := ""
			if i == 0 {
				role = " [primary]"
			}
			loc := wt.MountDir
			if loc == "" {
				loc = wt.WorktreeRef
			}
			fmt.Printf("  project : %s%s -> %s\n", wt.RepoName, role, loc)
		}
	} else {
		fmt.Printf("  repo    : %s\n", n.RepoName)
		fmt.Printf("  thread  : %s\n", n.ThreadID)
		if n.WorktreeRef != "" {
			fmt.Printf("  ref     : %s\n", n.WorktreeRef)
		}
		if n.MountDir != "" {
			fmt.Printf("  mount   : %s\n", n.MountDir)
		}
	}
	if resp.Notice != "" {
		fmt.Printf("  note    : %s\n", resp.Notice)
	}
}

func cmdSession(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: delta-mux session <list | record | pick> [flags]")
	}
	switch args[0] {
	case "list", "ls":
		return cmdSessionList(args[1:])
	case "record":
		return cmdSessionRecord(args[1:])
	case "pick":
		return cmdSessionPick(args[1:])
	default:
		return fmt.Errorf("unknown session subcommand %q (expected list, record, or pick)", args[0])
	}
}

func cmdSessionList(args []string) error {
	target, rest, ok := resolveTargetArg(args)
	if !ok {
		return fmt.Errorf("usage: delta-mux session list [<target>] [--agent <name>] [--json]")
	}
	fs := flag.NewFlagSet("session list", flag.ContinueOnError)
	agent := fs.String("agent", "", "filter by agent (agy, claude, codex, omp, ...)")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(rest); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client, _, err := ensureClient(ctx)
	if err != nil {
		return err
	}
	path := "/api/worktrees/" + url.PathEscape(target) + "/sessions"
	if a := strings.TrimSpace(*agent); a != "" {
		path += "?agent=" + url.QueryEscape(a)
	}
	var resp daemon.SessionsResponse
	if err := client.GetJSON(ctx, path, &resp); err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(resp)
	}
	if !resp.Mounted {
		fmt.Printf("%s is not currently mounted.\n", resp.NodeName)
		return nil
	}
	if len(resp.Sessions) == 0 {
		fmt.Printf("No resumable sessions found for %s (%s).\n", resp.NodeName, resp.NodeID)
		return nil
	}
	for _, s := range resp.Sessions {
		ts := s.UpdatedAt
		if ts.IsZero() {
			ts = s.CreatedAt
		}
		tsStr := ""
		if !ts.IsZero() {
			tsStr = ts.Local().Format("2006-01-02 15:04")
		}
		title := s.Title
		if title == "" {
			title = "(untitled)"
		}
		fmt.Printf("%-8s %-38s %-16s %s\n", s.Agent, s.ID, tsStr, title)
	}
	return nil
}

func cmdSessionRecord(args []string) error {
	fs := flag.NewFlagSet("session record", flag.ContinueOnError)
	node := fs.String("node", strings.TrimSpace(os.Getenv("DELTA_MUX_NODE_ID")), "worktree node id or name")
	agent := fs.String("agent", "", "agent name (agy, claude, codex, omp, ...)")
	id := fs.String("id", "", "session ID")
	title := fs.String("title", "", "optional display title")
	dir := fs.String("dir", "", "mounted directory path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*node) == "" || strings.TrimSpace(*agent) == "" || strings.TrimSpace(*id) == "" {
		return fmt.Errorf("usage: delta-mux session record --node <id> --agent <name> --id <session-id> [--title <t>] [--dir <d>]")
	}
	mountDir := strings.TrimSpace(*dir)
	if mountDir == "" {
		mountDir, _ = os.Getwd()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, _, err := ensureClient(ctx)
	if err != nil {
		return err
	}
	return client.PostJSON(ctx, "/api/worktrees/"+url.PathEscape(strings.TrimSpace(*node))+"/sessions", daemon.RecordSessionRequest{
		ID:       strings.TrimSpace(*id),
		Agent:    strings.TrimSpace(*agent),
		Title:    strings.TrimSpace(*title),
		MountDir: mountDir,
		Source:   "recorded",
	}, nil)
}

// cmdSessionPick is invoked by tab-local agent shims (agy/claude/codex/omp) when run bare in a TTY.
// It prints one machine-readable line to stdout:
//   - "resume <session-id>"
//   - "new" or "new <pre-generated-uuid>" (for claude)
//   - "cancel"
// On any daemon/IPC failure it fails open by printing "new".
func cmdSessionPick(args []string) error {
	fs := flag.NewFlagSet("session pick", flag.ContinueOnError)
	node := fs.String("node", strings.TrimSpace(os.Getenv("DELTA_MUX_NODE_ID")), "worktree node id")
	agent := fs.String("agent", "", "agent name (agy, claude, codex, omp)")
	cwd := fs.String("cwd", "", "current working directory")
	if err := fs.Parse(args); err != nil {
		fmt.Println("new")
		return nil
	}
	nodeID := strings.TrimSpace(*node)
	agentName := strings.ToLower(strings.TrimSpace(*agent))
	curDir := strings.TrimSpace(*cwd)
	if curDir == "" {
		curDir, _ = os.Getwd()
	}
	if nodeID == "" || agentName == "" {
		fmt.Println("new")
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	client, cfg, err := ensureClient(ctx)
	if err != nil {
		fmt.Println("new")
		return nil
	}

	q := url.Values{}
	q.Set("agent", agentName)
	if curDir != "" {
		q.Set("cwd", curDir)
	}
	var resp daemon.SessionsResponse
	if err := client.GetJSON(ctx, "/api/worktrees/"+url.PathEscape(nodeID)+"/sessions?"+q.Encode(), &resp); err != nil {
		fmt.Println("new")
		return nil
	}

	startNew := func() {
		if agentName == "claude" {
			uid := store.NewUUIDv4()
			rCtx, rCancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = client.PostJSON(rCtx, "/api/worktrees/"+url.PathEscape(nodeID)+"/sessions", daemon.RecordSessionRequest{
				ID:       uid,
				Agent:    "claude",
				MountDir: curDir,
				Source:   "recorded",
			}, nil)
			rCancel()
			fmt.Printf("new %s\n", uid)
			return
		}
		fmt.Println("new")
	}

	touchSession := func(s store.AgentSession) {
		rCtx, rCancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = client.PostJSON(rCtx, "/api/worktrees/"+url.PathEscape(nodeID)+"/sessions", daemon.RecordSessionRequest{
			ID:       s.ID,
			Agent:    s.Agent,
			Title:    s.Title,
			MountDir: s.MountDir,
			Source:   s.Source,
		}, nil)
		rCancel()
	}

	policy := strings.ToLower(strings.TrimSpace(resp.ResumePolicy))
	if policy == "" {
		policy = cfg.EffectiveResumePolicy()
	}
	if policy == "new" || !resp.Mounted || len(resp.Sessions) == 0 {
		startNew()
		return nil
	}
	if policy == "last" {
		chosen := resp.Sessions[0]
		touchSession(chosen)
		short := chosen.ID
		if len(short) > 8 {
			short = short[:8]
		}
		if chosen.Title != "" {
			fmt.Fprintf(os.Stderr, "[delta-mux] Resuming %s session %q (%s)\n", agentName, chosen.Title, short)
		} else {
			fmt.Fprintf(os.Stderr, "[delta-mux] Resuming %s session %s\n", agentName, short)
		}
		fmt.Printf("resume %s\n", chosen.ID)
		return nil
	}

	res, err := tui.RunSessionPicker(tui.SessionPickerOptions{
		NodeName: resp.NodeName,
		Agent:    agentName,
		Theme:    cfg.Theme,
		Sessions: resp.Sessions,
	})
	if err != nil {
		startNew()
		return nil
	}
	switch res.Action {
	case "cancel":
		fmt.Println("cancel")
	case "resume":
		if strings.TrimSpace(res.SessionID) != "" {
			for _, s := range resp.Sessions {
				if s.ID == res.SessionID {
					touchSession(s)
					break
				}
			}
			fmt.Printf("resume %s\n", res.SessionID)
			return nil
		}
		startNew()
	default:
		startNew()
	}
	return nil
}

func cmdResume(args []string) error {
	target, rest, ok := resolveTargetArg(args)
	if !ok {
		return fmt.Errorf("usage: delta-mux resume [<target>] [--session <id>] [--agent <name>] [--last]")
	}
	fs := flag.NewFlagSet("resume", flag.ContinueOnError)
	sessionID := fs.String("session", "", "explicit session ID to resume")
	agent := fs.String("agent", "", "agent name (agy, claude, codex, omp, ...)")
	last := fs.Bool("last", false, "resume the most recent session without prompting")
	if err := fs.Parse(rest); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	client, cfg, err := ensureClient(ctx)
	if err != nil {
		return err
	}

	req := daemon.FocusWorktreeRequest{
		SessionID:         strings.TrimSpace(*sessionID),
		Agent:             strings.TrimSpace(*agent),
		ResumeLast:        *last,
		OpenPaneIfTabOpen: true,
	}

	if req.SessionID == "" && !req.ResumeLast {
		q := url.Values{}
		if req.Agent != "" {
			q.Set("agent", req.Agent)
		}
		path := "/api/worktrees/" + url.PathEscape(target) + "/sessions"
		if encoded := q.Encode(); encoded != "" {
			path += "?" + encoded
		}
		var sessResp daemon.SessionsResponse
		if err := client.GetJSON(ctx, path, &sessResp); err != nil {
			return err
		}
		if !sessResp.Mounted {
			return fmt.Errorf("worktree %q is not currently mounted", sessResp.NodeName)
		}
		if len(sessResp.Sessions) == 0 {
			return fmt.Errorf("no resumable sessions found for %q", sessResp.NodeName)
		}
		pickAgent := req.Agent
		if pickAgent == "" {
			pickAgent = sessResp.Sessions[0].Agent
		}
		res, err := tui.RunSessionPicker(tui.SessionPickerOptions{
			NodeName: sessResp.NodeName,
			Agent:    pickAgent,
			Theme:    cfg.Theme,
			Sessions: sessResp.Sessions,
		})
		if err != nil {
			return err
		}
		switch res.Action {
		case "cancel":
			return nil
		case "new":
			req.NewSession = true
		case "resume":
			req.SessionID = res.SessionID
			req.Agent = res.Agent
			req.MountDir = res.MountDir
		}
	}

	var resp daemon.ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+url.PathEscape(target)+"/focus", req, &resp); err != nil {
		return err
	}
	printNodeAction("Resumed", resp)
	return nil
}
