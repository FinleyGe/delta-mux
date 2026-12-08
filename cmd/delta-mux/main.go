package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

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
	case "adopt":
		return cmdAdopt(args[1:])
	case "config":
		return cmdConfig(args[1:])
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
  delta-mux adopt <thread-id> [--name <name>] [--tag <tag>] [--preset <p>]

Utility commands:
  delta-mux config show            Show active config, presets, and keybindings
  delta-mux config edit            Open config.toml in $VISUAL / $EDITOR
  delta-mux config sync-zellij     Regenerate zellij.kdl from [zellij_keybindings]
  delta-mux config init [--force]  Write starter config.toml and zellij.kdl
  delta-mux config path            Show config, zellij.kdl, and data directory paths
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
	if err := mux.EnsureConfigFileWithKeybinds(cfg.ZellijConfigPath, selfExecutable(), cfg.ZellijKeybindings, false); err != nil {
		return fmt.Errorf("ensure zellij config: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	client, err := daemon.EnsureDaemon(ctx, config.DataDir(), selfExecutable())
	cancel()
	if err != nil {
		return err
	}

	// If already inside a Zellij session, open the TUI directly instead of nesting Zellij.
	if os.Getenv("ZELLIJ") != "" {
		return tui.Run(tui.Options{Client: client, Theme: cfg.Theme})
	}

	drv := mux.NewZellijDriver("", cfg.ZellijSession, cfg.ZellijConfigPath, store.LauncherDir(config.DataDir()))
	attachCmd, err := drv.AttachCommand()
	if err != nil {
		return err
	}
	attachCmd.Stdin = os.Stdin
	attachCmd.Stdout = os.Stdout
	attachCmd.Stderr = os.Stderr
	fmt.Fprintf(os.Stderr, "Attaching Zellij session %q (Alt+w or Ctrl+\\ opens delta-mux sidebar; Alt+[/] switches tabs)...\n", cfg.ZellijSession)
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
			paneCtrl = mux.NewZellijDriver("", session, cfg.ZellijConfigPath, store.LauncherDir(config.DataDir()))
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

	ctx, cancel := context.WithTimeout(sigCtx, 10*time.Second)
	client, err := daemon.EnsureDaemon(ctx, config.DataDir(), selfExecutable())
	cancel()
	if err != nil {
		if sigCtx.Err() != nil {
			closeSelf = true
			return nil
		}
		return err
	}

	err = tui.Run(tui.Options{
		Client:        client,
		CloseOnSelect: *closeOnSelect,
		Theme:         cfg.Theme,
		Context:       sigCtx,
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
	drv := mux.NewZellijDriver("", cfg.ZellijSession, cfg.ZellijConfigPath, store.LauncherDir(config.DataDir()))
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
	preset := fs.String("preset", "", "startup preset (e.g. agy, claude, shell)")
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

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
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
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("usage: delta-mux attach <target> [--repo <path>] [--rev <rev>]")
	}
	target := args[0]
	fs := flag.NewFlagSet("attach", flag.ContinueOnError)
	repo := fs.String("repo", "", "path to local git repository to attach (defaults to current directory)")
	rev := fs.String("rev", "", "optional git revision (defaults to HEAD)")
	if err := fs.Parse(args[1:]); err != nil {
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

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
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
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("usage: delta-mux detach <target> <repo-name-or-ref>")
	}
	target := args[0]
	fs := flag.NewFlagSet("detach", flag.ContinueOnError)
	repo := fs.String("repo", "", "attached repository name or worktree ref to detach")
	if err := fs.Parse(args[1:]); err != nil {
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

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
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

func cmdFork(args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("usage: delta-mux fork <target> --name <name> [--tag <tag>] [--prompt <text>] [--preset <p>]")
	}
	target := args[0]
	fs := flag.NewFlagSet("fork", flag.ContinueOnError)
	name := fs.String("name", "", "forked worktree name (optional, defaults to Fork)")
	tag := fs.String("tag", "", "optional tag (inherits parent by default)")
	prompt := fs.String("prompt", "", "subtask handoff prompt written into handoff.md")
	preset := fs.String("preset", "", "startup preset")
	noTab := fs.Bool("no-tab", false, "do not open a Zellij tab")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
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
	if len(args) == 0 {
		return fmt.Errorf("usage: delta-mux diff <id-or-name>")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, _, err := ensureClient(ctx)
	if err != nil {
		return err
	}
	var resp daemon.DiffResponse
	if err := client.GetJSON(ctx, "/api/worktrees/"+args[0]+"/diff", &resp); err != nil {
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
	if len(args) == 0 {
		return fmt.Errorf("usage: delta-mux merge <id-or-name>")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	client, _, err := ensureClient(ctx)
	if err != nil {
		return err
	}
	var resp daemon.MergeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+args[0]+"/merge", nil, &resp); err != nil {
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
	if len(args) == 0 {
		return fmt.Errorf("usage: delta-mux unmount <id-or-name>")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, _, err := ensureClient(ctx)
	if err != nil {
		return err
	}
	var resp daemon.ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+args[0]+"/unmount", nil, &resp); err != nil {
		return err
	}
	fmt.Printf("Unmounted %q (%s) (Delta thread kept active; press Enter to remount)\n", resp.Node.Node.Name, resp.Node.Node.ID)
	return nil
}

func cmdArchive(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: delta-mux archive <id-or-name>")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, _, err := ensureClient(ctx)
	if err != nil {
		return err
	}
	var resp daemon.ActionNodeResponse
	if err := client.PostJSON(ctx, "/api/worktrees/"+args[0]+"/archive", nil, &resp); err != nil {
		return err
	}
	fmt.Printf("Archived & unmounted %q (%s)\n", resp.Node.Node.Name, resp.Node.Node.ID)
	if resp.Notice != "" {
		fmt.Printf("  note: %s\n", resp.Notice)
	}
	return nil
}

func cmdUnarchive(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: delta-mux unarchive <id-or-name>")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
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
	if len(args) == 0 {
		return fmt.Errorf("usage: delta-mux open <id-or-name>")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client, _, err := ensureClient(ctx)
	if err != nil {
		return err
	}
	if err := client.PostJSON(ctx, "/api/worktrees/"+args[0]+"/open", nil, nil); err != nil {
		return err
	}
	fmt.Println("Opened in Delta Desktop.")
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
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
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
		cfg, _ := config.Load()
		fmt.Printf("config.toml : %s\n", config.ConfigPath())
		fmt.Printf("zellij.kdl  : %s\n", cfg.ZellijConfigPath)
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
		fmt.Printf("theme          : %s\n", theme)
		fmt.Printf("zellij_session : %s\n\n", cfg.ZellijSession)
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
			fmt.Printf("  %s %-10s command     : %s\n", marker, name, cmdStr)
			if strings.TrimSpace(p.ForkCommand) != "" {
				fmt.Printf("               fork_command: %s\n", p.ForkCommand)
			}
		}
		kb := cfg.Keybindings.WithDefaults()
		zkb := cfg.ZellijKeybindings.WithDefaults()
		fmt.Println("\nTUI Keybindings ([keybindings] in config.toml):")
		for _, row := range []struct {
			name string
			keys []string
		}{
			{"focus", kb.Focus},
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
		fmt.Println("\nZellij Global Keybindings ([zellij_keybindings] -> zellij.kdl):")
		fmt.Printf("  %-15s %s\n", "toggle_tui", config.FormatKeys(zkb.ToggleTUI))
		fmt.Printf("  %-15s %s\n", "prev_tab", config.FormatKeys(zkb.PrevTab))
		fmt.Printf("  %-15s %s\n", "next_tab", config.FormatKeys(zkb.NextTab))
		fmt.Printf("  %-15s %s\n", "unlock_mode", config.FormatKeys(zkb.UnlockMode))
		return nil
	}
	if args[0] == "sync-zellij" {
		cfg, err := config.Load()
		if err != nil {
			return err
		}
		if err := mux.EnsureConfigFileWithKeybinds(cfg.ZellijConfigPath, selfExecutable(), cfg.ZellijKeybindings, true); err != nil {
			return err
		}
		drv := mux.NewZellijDriver("", cfg.ZellijSession, cfg.ZellijConfigPath, store.LauncherDir(config.DataDir()))
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := drv.ValidateConfig(ctx, cfg.ZellijConfigPath); err != nil {
			return fmt.Errorf("wrote %s, but zellij validation failed: %w", cfg.ZellijConfigPath, err)
		}
		fmt.Printf("Updated and validated %s from [zellij_keybindings].\n", cfg.ZellijConfigPath)
		fmt.Println("Note: restart/reattach Zellij session for new Zellij global keybinds to take effect.")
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
		force := fs.Bool("force", false, "overwrite existing config.toml and zellij.kdl")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if err := config.WriteDefault(config.ConfigPath(), *force); err != nil {
			return err
		}
		cfg, err := config.Load()
		if err != nil {
			return err
		}
		if err := mux.EnsureConfigFileWithKeybinds(cfg.ZellijConfigPath, selfExecutable(), cfg.ZellijKeybindings, *force); err != nil {
			return err
		}
		fmt.Printf("Initialized:\n  %s\n  %s\n", config.ConfigPath(), cfg.ZellijConfigPath)
		return nil
	}
	return fmt.Errorf("usage: delta-mux config [show | edit | sync-zellij | init [--force] | path]")
}

func cmdDoctor(args []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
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

	// 3. Zellij + KDL validation
	drv := mux.NewZellijDriver("", cfg.ZellijSession, cfg.ZellijConfigPath, store.LauncherDir(config.DataDir()))
	if ver, err := drv.Version(ctx); err != nil {
		check("zellij", false, err.Error())
	} else {
		check("zellij", true, fmt.Sprintf("%s (%s)", ver, drv.BinPath))
		if err := mux.EnsureConfigFile(cfg.ZellijConfigPath, selfExecutable(), false); err != nil {
			check("zellij.kdl", false, err.Error())
		} else if err := drv.ValidateConfig(ctx, cfg.ZellijConfigPath); err != nil {
			check("zellij.kdl", false, err.Error())
		} else {
			check("zellij.kdl", true, fmt.Sprintf("%s (valid)", cfg.ZellijConfigPath))
		}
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

	// 5. Ghostty Option-as-Alt hint (informational only)
	home, _ := os.UserHomeDir()
	ghosttyCfgPaths := []string{
		filepath.Join(home, "Library", "Application Support", "com.mitchellh.ghostty", "config"),
		filepath.Join(home, ".config", "ghostty", "config"),
	}
	hasOptionAsAlt := false
	foundGhosttyCfg := ""
	for _, p := range ghosttyCfgPaths {
		if raw, err := os.ReadFile(p); err == nil {
			foundGhosttyCfg = p
			if strings.Contains(string(raw), "macos-option-as-alt") {
				hasOptionAsAlt = true
			}
			break
		}
	}
	if hasOptionAsAlt {
		fmt.Printf("  ✓ %-16s macos-option-as-alt detected (%s)\n", "ghostty hint", foundGhosttyCfg)
	} else {
		fmt.Printf("  i %-16s Tip: add `macos-option-as-alt = true` to Ghostty config for Option+w (Ctrl+\\ always works too)\n", "ghostty hint")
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
