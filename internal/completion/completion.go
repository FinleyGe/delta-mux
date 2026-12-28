package completion

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/FinleyGe/delta-mux/internal/config"
	"github.com/FinleyGe/delta-mux/internal/store"
)

// Cobra-compatible completion directives understood by the generated shell scripts.
const (
	DirectiveDefault       = 0
	DirectiveError         = 1
	DirectiveNoSpace       = 2
	DirectiveNoFileComp    = 4
	DirectiveFilterFileExt = 8
	DirectiveFilterDirs    = 16
	DirectiveKeepOrder     = 32
)

// Candidate represents a single completion suggestion with an optional description.
type Candidate struct {
	Value       string
	Description string
}

// Result holds completion candidates and shell behavior directives.
type Result struct {
	Candidates []Candidate
	Directive  int
}

// Context provides read-only configuration and worktree state for completion.
type Context struct {
	Config config.Config
	Nodes  []store.WorktreeNode
}

// LoadContext loads config and persisted worktree nodes in read-only mode
// without spawning the daemon or creating missing directories.
func LoadContext() Context {
	cfg, err := config.Load()
	if err != nil {
		cfg = config.DefaultConfig()
	}
	nodes, err := store.LoadNodesReadOnly(config.DataDir())
	if err != nil {
		nodes = nil
	}
	return Context{
		Config: cfg,
		Nodes:  nodes,
	}
}

// FormatResult formats completion candidates and trailing directive line using the
// `value\tdescription` protocol.
func FormatResult(res Result, includeDesc bool) string {
	var b strings.Builder
	for _, c := range res.Candidates {
		val := sanitizeProtocolField(c.Value)
		if val == "" {
			continue
		}
		if includeDesc {
			desc := strings.TrimSpace(sanitizeProtocolField(c.Description))
			if desc != "" {
				b.WriteString(val)
				b.WriteByte('\t')
				b.WriteString(desc)
				b.WriteByte('\n')
				continue
			}
		}
		b.WriteString(val)
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, ":%d\n", res.Directive)
	return b.String()
}

func sanitizeProtocolField(s string) string {
	s = strings.ReplaceAll(s, "\t", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return s
}

type argKind int

const (
	argFreeText argKind = iota
	argBool
	argActiveTarget
	argDiffTarget
	argMergeTarget
	argDetachTarget
	argUnmountTarget
	argArchivedTarget
	argAnyTarget
	argRepoPath
	argAttachRepo
	argDetachRepo
	argPreset
	argAgent
	argSessionID
	argTag
)

type flagSpec struct {
	name        string
	argKind     argKind
	repeatable  bool
	description string
}

type cmdSpec struct {
	name               string
	description        string
	positionals        []argKind
	flags              []flagSpec
	flagsAfterFirstPos bool
}

var rootCommands = []cmdSpec{
	{name: "up", description: "Start or attach mux session (or open TUI inside Zellij/Herdr/Herdr.app)"},
	{
		name:        "tui",
		description: "Open Bubbletea worktree manager TUI",
		flags: []flagSpec{
			{name: "close-on-select", argKind: argBool, description: "Exit TUI after switching to a worktree tab"},
		},
	},
	{name: "daemon", description: "Run foreground worktree mount supervisor daemon"},
	{
		name:        "new",
		description: "Create a new root worktree",
		flags: []flagSpec{
			{name: "repo", argKind: argRepoPath, repeatable: true, description: "Path to local git repository (repeatable)"},
			{name: "name", argKind: argFreeText, description: "Worktree name"},
			{name: "tag", argKind: argTag, description: "Tag or group (e.g. Feat, Perf)"},
			{name: "preset", argKind: argPreset, description: "Startup preset"},
			{name: "rev", argKind: argFreeText, description: "Base git revision (defaults to HEAD)"},
			{name: "no-tab", argKind: argBool, description: "Do not open a multiplexer tab/workspace"},
		},
	},
	{
		name:               "fork",
		description:        "Fork a worktree into an isolated child thread",
		positionals:        []argKind{argActiveTarget},
		flagsAfterFirstPos: true,
		flags: []flagSpec{
			{name: "name", argKind: argFreeText, description: "Forked worktree name"},
			{name: "tag", argKind: argTag, description: "Optional tag (inherits parent by default)"},
			{name: "prompt", argKind: argFreeText, description: "Subtask handoff prompt"},
			{name: "preset", argKind: argPreset, description: "Startup preset"},
			{name: "no-tab", argKind: argBool, description: "Do not open a multiplexer tab/workspace"},
		},
	},
	{
		name:               "attach",
		description:        "Attach another repository to an existing worktree",
		positionals:        []argKind{argActiveTarget, argAttachRepo},
		flagsAfterFirstPos: true,
		flags: []flagSpec{
			{name: "repo", argKind: argAttachRepo, description: "Path to local git repository to attach"},
			{name: "rev", argKind: argFreeText, description: "Optional git revision (defaults to HEAD)"},
		},
	},
	{
		name:               "detach",
		description:        "Detach a non-primary repository from a worktree",
		positionals:        []argKind{argDetachTarget, argDetachRepo},
		flagsAfterFirstPos: true,
		flags: []flagSpec{
			{name: "repo", argKind: argDetachRepo, description: "Attached repository name or worktree ref"},
		},
	},
	{
		name:        "ls",
		description: "List tracked worktrees and mount status",
		flags: []flagSpec{
			{name: "all", argKind: argBool, description: "Include archived worktrees"},
			{name: "json", argKind: argBool, description: "Print JSON output"},
		},
	},
	{name: "diff", description: "Preview merge diff or local git diff", positionals: []argKind{argDiffTarget}},
	{name: "merge", description: "Merge forked child worktree into parent", positionals: []argKind{argMergeTarget}},
	{name: "unmount", description: "Close tab and stop local mount", positionals: []argKind{argUnmountTarget}},
	{name: "archive", description: "Archive and unmount worktree", positionals: []argKind{argActiveTarget}},
	{name: "unarchive", description: "Restore archived worktree and remount", positionals: []argKind{argArchivedTarget}},
	{name: "open", description: "Open worktree thread in Delta Desktop", positionals: []argKind{argAnyTarget}},
	{
		name:               "rename",
		description:        "Rename worktree and sync Delta thread title",
		positionals:        []argKind{argAnyTarget, argFreeText},
		flagsAfterFirstPos: true,
		flags: []flagSpec{
			{name: "auto", argKind: argBool, description: "Restore automatic title syncing from agent sessions"},
		},
	},

	{
		name:               "adopt",
		description:        "Import an existing Delta thread",
		positionals:        []argKind{argFreeText},
		flagsAfterFirstPos: true,
		flags: []flagSpec{
			{name: "name", argKind: argFreeText, description: "Display name"},
			{name: "tag", argKind: argTag, description: "Optional tag"},
			{name: "preset", argKind: argPreset, description: "Startup preset"},
			{name: "no-tab", argKind: argBool, description: "Do not open a multiplexer tab/workspace"},
		},
	},
	{
		name:               "resume",
		description:        "Resume a previous agent session in a mounted worktree",
		positionals:        []argKind{argUnmountTarget},
		flagsAfterFirstPos: true,
		flags: []flagSpec{
			{name: "session", argKind: argSessionID, description: "Explicit session ID to resume"},
			{name: "agent", argKind: argAgent, description: "Agent name (agy, claude, codex, omp, ...)"},
			{name: "last", argKind: argBool, description: "Resume the most recent session without prompting"},
		},
	},
	{name: "session", description: "List, record, or pick resumable agent sessions"},
	{name: "config", description: "Inspect, edit, or initialize configuration"},
	{name: "completion", description: "Generate shell completion script"},
	{name: "doctor", description: "Check delta, mux (zellij/herdr/herdr-app), config, and daemon health"},
	{name: "version", description: "Show version"},
	{name: "help", description: "Show CLI usage help"},
}

var sessionSubcommands = []cmdSpec{
	{
		name:               "list",
		description:        "List resumable sessions for a mounted worktree",
		positionals:        []argKind{argUnmountTarget},
		flagsAfterFirstPos: true,
		flags: []flagSpec{
			{name: "agent", argKind: argAgent, description: "Filter by agent (agy, claude, codex, omp, ...)"},
			{name: "json", argKind: argBool, description: "Print JSON output"},
		},
	},
	{
		name:        "record",
		description: "Record an agent session on a worktree node",
		flags: []flagSpec{
			{name: "node", argKind: argActiveTarget, description: "Worktree node ID or name"},
			{name: "agent", argKind: argAgent, description: "Agent name (agy, claude, codex, omp, ...)"},
			{name: "id", argKind: argFreeText, description: "Session ID"},
			{name: "title", argKind: argFreeText, description: "Optional display title"},
			{name: "dir", argKind: argRepoPath, description: "Mounted directory path"},
		},
	},
	{
		name:        "pick",
		description: "Interactively pick or start an agent session (used by shims)",
		flags: []flagSpec{
			{name: "node", argKind: argActiveTarget, description: "Worktree node ID"},
			{name: "agent", argKind: argAgent, description: "Agent name (agy, claude, codex, omp)"},
			{name: "cwd", argKind: argRepoPath, description: "Current working directory"},
		},
	},
}

var configSubcommands = []cmdSpec{
	{name: "show", description: "Show active config, presets, and keybindings"},
	{name: "edit", description: "Open config.toml in $VISUAL / $EDITOR"},
	{
		name:        "init",
		description: "Write starter config.toml",
		flags: []flagSpec{
			{name: "force", argKind: argBool, description: "Overwrite existing config.toml"},
		},
	},
	{name: "path", description: "Show config and data directory paths"},
}

var completionShellCandidates = []Candidate{
	{Value: "zsh", Description: "Generate zsh completion script"},
	{Value: "bash", Description: "Generate bash completion script"},
	{Value: "fish", Description: "Generate fish completion script"},
}

// Complete computes completion candidates and directives for the given command-line args
// (excluding the `delta-mux` binary name), where the final element is the word being completed.
func Complete(args []string, ctx Context) Result {
	var prevArgs []string
	toComplete := ""
	if len(args) > 0 {
		prevArgs = args[:len(args)-1]
		toComplete = args[len(args)-1]
	}

	if len(prevArgs) == 0 {
		return completeCommands(rootCommands, toComplete)
	}

	cmdName := prevArgs[0]
	if cmdName == "list" {
		cmdName = "ls"
	}
	rest := prevArgs[1:]

	switch cmdName {
	case "session", "sessions":
		if len(rest) == 0 {
			return completeCommands(sessionSubcommands, toComplete)
		}
		subName := rest[0]
		if subName == "ls" {
			subName = "list"
		}
		if sub := findCmdSpec(sessionSubcommands, subName); sub != nil {
			return completeSpec(*sub, rest[1:], toComplete, ctx)
		}
		return Result{Directive: DirectiveNoFileComp}

	case "config":
		if len(rest) == 0 {
			return completeCommands(configSubcommands, toComplete)
		}
		if sub := findCmdSpec(configSubcommands, rest[0]); sub != nil {
			return completeSpec(*sub, rest[1:], toComplete, ctx)
		}
		return Result{Directive: DirectiveNoFileComp}

	case "completion":
		if len(rest) == 0 {
			return filterCandidates(completionShellCandidates, toComplete, false, DirectiveNoFileComp|DirectiveKeepOrder)
		}
		return Result{Directive: DirectiveNoFileComp}
	}

	spec := findCmdSpec(rootCommands, cmdName)
	if spec == nil {
		return Result{Directive: DirectiveNoFileComp}
	}
	return completeSpec(*spec, rest, toComplete, ctx)
}

func findCmdSpec(specs []cmdSpec, name string) *cmdSpec {
	for i := range specs {
		if specs[i].name == name {
			return &specs[i]
		}
	}
	return nil
}

func findFlagSpec(flags []flagSpec, name string) *flagSpec {
	for i := range flags {
		if flags[i].name == name {
			return &flags[i]
		}
	}
	return nil
}

func trimFlagPrefix(tok string) (string, bool) {
	if strings.HasPrefix(tok, "--") {
		return tok[2:], true
	}
	if strings.HasPrefix(tok, "-") {
		return tok[1:], true
	}
	return "", false
}

func completeCommands(specs []cmdSpec, toComplete string) Result {
	out := make([]Candidate, 0, len(specs))
	for _, s := range specs {
		if strings.HasPrefix(s.name, toComplete) {
			out = append(out, Candidate{Value: s.name, Description: s.description})
		}
	}
	return Result{
		Candidates: out,
		Directive:  DirectiveNoFileComp | DirectiveKeepOrder,
	}
}

func filterCandidates(all []Candidate, prefix string, caseInsensitive bool, directive int) Result {
	out := make([]Candidate, 0, len(all))
	lowerPrefix := strings.ToLower(prefix)
	for _, c := range all {
		if caseInsensitive {
			if strings.HasPrefix(strings.ToLower(c.Value), lowerPrefix) {
				out = append(out, c)
			}
		} else if strings.HasPrefix(c.Value, prefix) {
			out = append(out, c)
		}
	}
	return Result{
		Candidates: out,
		Directive:  directive,
	}
}

func completeSpec(spec cmdSpec, rest []string, toComplete string, ctx Context) Result {
	seenFlags := make(map[string]bool)
	var positional []string
	var expectingFlag *flagSpec
	afterDoubleDash := false

	for _, tok := range rest {
		if expectingFlag != nil {
			expectingFlag = nil
			continue
		}
		if !afterDoubleDash && tok == "--" {
			afterDoubleDash = true
			continue
		}
		if !afterDoubleDash && strings.HasPrefix(tok, "-") && tok != "-" {
			raw, _ := trimFlagPrefix(tok)
			if eqIdx := strings.IndexByte(raw, '='); eqIdx >= 0 {
				flagName := raw[:eqIdx]
				if f := findFlagSpec(spec.flags, flagName); f != nil {
					seenFlags[f.name] = true
				}
			} else if f := findFlagSpec(spec.flags, raw); f != nil {
				seenFlags[f.name] = true
				if f.argKind != argBool {
					expectingFlag = f
				}
			}
			continue
		}
		positional = append(positional, tok)
	}

	targetRef := ""
	if len(positional) > 0 {
		targetRef = positional[0]
	}

	if expectingFlag != nil {
		return completeArg(expectingFlag.argKind, targetRef, toComplete, ctx)
	}

	if !afterDoubleDash && strings.HasPrefix(toComplete, "-") {
		if eqIdx := strings.IndexByte(toComplete, '='); eqIdx >= 0 {
			lhs := toComplete[:eqIdx]
			rhs := toComplete[eqIdx+1:]
			if raw, ok := trimFlagPrefix(lhs); ok {
				if f := findFlagSpec(spec.flags, raw); f != nil && f.argKind != argBool {
					res := completeArg(f.argKind, targetRef, rhs, ctx)
					for i := range res.Candidates {
						res.Candidates[i].Value = lhs + "=" + res.Candidates[i].Value
					}
					return res
				}
			}
			return Result{Directive: DirectiveNoFileComp}
		}
	}

	canSuggestFlags := !afterDoubleDash && len(spec.flags) > 0 && (!spec.flagsAfterFirstPos || len(positional) >= 1)
	if canSuggestFlags && (strings.HasPrefix(toComplete, "-") || (len(positional) >= len(spec.positionals) && toComplete == "")) {
		out := make([]Candidate, 0, len(spec.flags))
		for _, f := range spec.flags {
			if !f.repeatable && seenFlags[f.name] {
				continue
			}
			flagOpt := "--" + f.name
			if toComplete == "-" || strings.HasPrefix(flagOpt, toComplete) {
				out = append(out, Candidate{Value: flagOpt, Description: f.description})
			}
		}
		return Result{
			Candidates: out,
			Directive:  DirectiveNoFileComp | DirectiveKeepOrder,
		}
	}

	if len(positional) < len(spec.positionals) {
		return completeArg(spec.positionals[len(positional)], targetRef, toComplete, ctx)
	}

	return Result{Directive: DirectiveNoFileComp}
}

func completeArg(kind argKind, targetRef, toComplete string, ctx Context) Result {
	switch kind {
	case argActiveTarget, argDiffTarget, argMergeTarget, argDetachTarget, argUnmountTarget, argArchivedTarget, argAnyTarget:
		return completeWorktreeTargets(kind, toComplete, ctx.Nodes)
	case argPreset:
		return completePresets(toComplete, ctx.Config)
	case argAgent:
		return completeAgents(toComplete, ctx.Config)
	case argSessionID:
		return completeSessions(targetRef, toComplete, ctx.Nodes)
	case argTag:
		return completeTags(toComplete, ctx)
	case argRepoPath:
		return completeRepoPaths("", toComplete, ctx)
	case argAttachRepo:
		return completeRepoPaths(targetRef, toComplete, ctx)
	case argDetachRepo:
		return completeDetachRepos(targetRef, toComplete, ctx)
	default:
		return Result{Directive: DirectiveNoFileComp}
	}
}

func completeWorktreeTargets(kind argKind, toComplete string, nodes []store.WorktreeNode) Result {
	byID := make(map[string]store.WorktreeNode, len(nodes))
	for _, n := range nodes {
		if n.ID != "" {
			byID[n.ID] = n
		}
	}

	filtered := make([]store.WorktreeNode, 0, len(nodes))
	for _, n := range nodes {
		switch kind {
		case argMergeTarget:
			if n.Archived || n.ParentID == "" {
				continue
			}
			if _, ok := byID[n.ParentID]; !ok {
				continue
			}
		case argActiveTarget, argDiffTarget:
			if n.Archived {
				continue
			}
		case argDetachTarget:
			if n.Archived || len(n.EffectiveWorktrees()) <= 1 {
				continue
			}
		case argUnmountTarget:
			if n.Archived || !n.AutoMount {
				continue
			}
		case argArchivedTarget:
			if !n.Archived {
				continue
			}
		case argAnyTarget:
			// include all nodes
		}
		filtered = append(filtered, n)
	}

	sort.Slice(filtered, func(i, j int) bool {
		a, b := filtered[i], filtered[j]
		if a.Archived != b.Archived {
			return !a.Archived
		}
		if a.AutoMount != b.AutoMount {
			return a.AutoMount
		}
		if !a.UpdatedAt.Equal(b.UpdatedAt) {
			return a.UpdatedAt.After(b.UpdatedAt)
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.After(b.CreatedAt)
		}
		return a.ID < b.ID
	})

	out := make([]Candidate, 0, len(filtered))
	for _, n := range filtered {
		if strings.HasPrefix(n.ID, toComplete) {
			out = append(out, Candidate{
				Value:       n.ID,
				Description: formatNodeDescription(kind, n, byID),
			})
		}
	}

	if len(out) == 0 && toComplete != "" {
		lowerPrefix := strings.ToLower(toComplete)
		for _, n := range filtered {
			if n.Name == "" || strings.ContainsAny(n.Name, " \t\r\n") {
				continue
			}
			if strings.HasPrefix(strings.ToLower(n.Name), lowerPrefix) {
				desc := n.ID
				if summary := strings.TrimSpace(n.RepoSummary()); summary != "" {
					desc += " [" + summary + "]"
				}
				out = append(out, Candidate{
					Value:       n.Name,
					Description: desc,
				})
			}
		}
	}

	return Result{
		Candidates: out,
		Directive:  DirectiveNoFileComp | DirectiveKeepOrder,
	}
}

func formatNodeDescription(kind argKind, n store.WorktreeNode, byID map[string]store.WorktreeNode) string {
	var b strings.Builder
	name := strings.TrimSpace(n.Name)
	if name == "" {
		name = n.ID
	}
	b.WriteString(name)

	if kind == argMergeTarget || kind == argDiffTarget {
		if parent, ok := byID[n.ParentID]; ok {
			parentName := strings.TrimSpace(parent.Name)
			if parentName == "" {
				parentName = parent.ID
			}
			b.WriteString(" -> ")
			b.WriteString(parentName)
		}
	}

	if summary := strings.TrimSpace(n.RepoSummary()); summary != "" {
		b.WriteString(" [")
		b.WriteString(summary)
		b.WriteByte(']')
	}
	if tag := strings.TrimSpace(n.Tag); tag != "" {
		b.WriteString(" (")
		b.WriteString(tag)
		b.WriteByte(')')
	}
	if n.Archived {
		b.WriteString(" (archived)")
	}
	return b.String()
}

func completePresets(toComplete string, cfg config.Config) Result {
	names := cfg.PresetNames()
	out := make([]Candidate, 0, len(names))
	for _, name := range names {
		if !strings.HasPrefix(name, toComplete) {
			continue
		}
		p := cfg.Presets[name]
		desc := strings.TrimSpace(p.Description)
		if desc == "" {
			desc = strings.TrimSpace(p.Command)
		}
		if desc == "" {
			desc = "Interactive Login Shell"
		}
		out = append(out, Candidate{Value: name, Description: desc})
	}
	return Result{
		Candidates: out,
		Directive:  DirectiveNoFileComp | DirectiveKeepOrder,
	}
}

func completeAgents(toComplete string, cfg config.Config) Result {
	names := cfg.PresetNames()
	out := make([]Candidate, 0, len(names))
	for _, name := range names {
		p := cfg.Presets[name]
		if strings.EqualFold(name, "shell") && strings.TrimSpace(p.Command) == "" && strings.TrimSpace(p.ResumeCommand) == "" {
			continue
		}
		if !strings.HasPrefix(name, toComplete) {
			continue
		}
		desc := strings.TrimSpace(p.Description)
		if desc == "" {
			desc = strings.TrimSpace(p.Command)
		}
		out = append(out, Candidate{Value: name, Description: desc})
	}
	return Result{
		Candidates: out,
		Directive:  DirectiveNoFileComp | DirectiveKeepOrder,
	}
}

func completeSessions(targetRef, toComplete string, nodes []store.WorktreeNode) Result {
	if targetRef == "" {
		return Result{Directive: DirectiveNoFileComp}
	}
	node, ok := store.FindNode(nodes, targetRef)
	if !ok || len(node.Sessions) == 0 {
		return Result{Directive: DirectiveNoFileComp}
	}
	out := make([]Candidate, 0, len(node.Sessions))
	for _, s := range node.Sessions {
		if s.ID == "" || !strings.HasPrefix(s.ID, toComplete) {
			continue
		}
		desc := s.Agent
		if t := strings.TrimSpace(s.Title); t != "" {
			if desc != "" {
				desc = "[" + desc + "] " + t
			} else {
				desc = t
			}
		}
		out = append(out, Candidate{Value: s.ID, Description: desc})
	}
	return Result{
		Candidates: out,
		Directive:  DirectiveNoFileComp | DirectiveKeepOrder,
	}
}

func completeTags(toComplete string, ctx Context) Result {
	seen := make(map[string]string)
	add := func(raw string) {
		t := strings.TrimSpace(raw)
		if t == "" {
			return
		}
		key := strings.ToLower(t)
		if _, ok := seen[key]; !ok {
			seen[key] = t
		}
	}
	for _, r := range ctx.Config.Repos {
		add(r.DefaultTag)
	}
	for _, n := range ctx.Nodes {
		add(n.Tag)
	}

	tags := make([]string, 0, len(seen))
	for _, t := range seen {
		tags = append(tags, t)
	}
	sort.Slice(tags, func(i, j int) bool {
		li, lj := strings.ToLower(tags[i]), strings.ToLower(tags[j])
		if li != lj {
			return li < lj
		}
		return tags[i] < tags[j]
	})

	lowerPrefix := strings.ToLower(toComplete)
	out := make([]Candidate, 0, len(tags))
	for _, t := range tags {
		if strings.HasPrefix(strings.ToLower(t), lowerPrefix) {
			out = append(out, Candidate{Value: t})
		}
	}
	return Result{
		Candidates: out,
		Directive:  DirectiveNoFileComp | DirectiveKeepOrder,
	}
}

func completeRepoPaths(targetRef, toComplete string, ctx Context) Result {
	attachedPaths := make(map[string]bool)
	attachedNames := make(map[string]bool)
	if targetRef != "" {
		if node, ok := store.FindNode(ctx.Nodes, targetRef); ok {
			for _, wt := range node.EffectiveWorktrees() {
				if p := strings.TrimSpace(wt.RepoPath); p != "" {
					cleaned := filepath.Clean(config.ExpandHome(p))
					attachedPaths[cleaned] = true
					attachedNames[strings.ToLower(filepath.Base(cleaned))] = true
				}
				if name := strings.TrimSpace(wt.RepoName); name != "" {
					attachedNames[strings.ToLower(name)] = true
				}
			}
		}
	}

	seenPaths := make(map[string]bool)
	out := make([]Candidate, 0, len(ctx.Config.Repos))
	for _, r := range ctx.Config.Repos {
		expanded := strings.TrimSpace(config.ExpandHome(r.Path))
		if expanded == "" {
			continue
		}
		cleaned := filepath.Clean(expanded)
		if seenPaths[cleaned] {
			continue
		}
		seenPaths[cleaned] = true

		if attachedPaths[cleaned] {
			continue
		}
		if r.Name != "" && attachedNames[strings.ToLower(r.Name)] {
			continue
		}
		if attachedNames[strings.ToLower(filepath.Base(cleaned))] {
			continue
		}

		if strings.HasPrefix(cleaned, toComplete) {
			desc := strings.TrimSpace(r.Name)
			if desc == "" {
				desc = filepath.Base(cleaned)
			}
			out = append(out, Candidate{Value: cleaned, Description: desc})
		}
	}
	return Result{
		Candidates: out,
		Directive:  DirectiveFilterDirs | DirectiveKeepOrder,
	}
}

func completeDetachRepos(targetRef, toComplete string, ctx Context) Result {
	node, ok := store.FindNode(ctx.Nodes, targetRef)
	if !ok {
		return Result{Directive: DirectiveNoFileComp}
	}

	wts := node.EffectiveWorktrees()
	seen := make(map[string]bool, len(wts))
	lowerPrefix := strings.ToLower(toComplete)
	out := make([]Candidate, 0, len(wts))
	for i, wt := range wts {
		name := strings.TrimSpace(wt.RepoName)
		if name == "" && wt.RepoPath != "" {
			name = filepath.Base(wt.RepoPath)
		}
		if name == "" && wt.MountDir != "" {
			name = filepath.Base(wt.MountDir)
		}
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if seen[key] {
			continue
		}
		seen[key] = true

		if !strings.HasPrefix(key, lowerPrefix) {
			continue
		}

		ref := strings.TrimSpace(wt.WorktreeRef)
		desc := ref
		if i == 0 {
			if desc != "" {
				desc = "[primary] " + desc
			} else {
				desc = "[primary]"
			}
		}
		out = append(out, Candidate{Value: name, Description: desc})
	}

	return Result{
		Candidates: out,
		Directive:  DirectiveNoFileComp | DirectiveKeepOrder,
	}
}
