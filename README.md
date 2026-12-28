# delta-mux

English | [简体中文](README.zh-CN.md)

[![CI](https://github.com/FinleyGe/delta-mux/actions/workflows/ci.yml/badge.svg)](https://github.com/FinleyGe/delta-mux/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/FinleyGe/delta-mux)](https://github.com/FinleyGe/delta-mux/releases)
[![Go](https://img.shields.io/badge/Go-1.24%2B-00ADD8?logo=go&logoColor=white)](https://go.dev)

A lightweight **Bubbletea TUI + Zellij / Herdr / Herdr.app** worktree manager for [Delta](https://delta.dev) — built for running parallel coding agents (`agy`, `claude`, `codex`, `omp`, or your shell) in isolated, multi-repo worktrees.

![delta-mux demo](docs/demo.gif)

Inspired by Delta's threads sidebar, with one strict rule: **every sidebar item is its own independent Delta worktree timeline** (`#t=<timeline>`), mounted locally by a background supervisor daemon and opened in a dedicated **Zellij tab** (default), **Herdr TUI workspace** (`mux = "herdr"`), or **Herdr.app Space** (`mux = "herdr-app"`).

## Features

- **1 Item = 1 Isolated Delta Worktree**: Root worktrees and forked subtrees (`delta thread fork --subthread`, never `--shared-worktrees`) each get their own isolated timeline and mounted checkout.
- **Multi-Project Worktrees with Zero Memorization**: Attach multiple repositories to a single thread (in `n` or `P`). Inside any tab, jump between mounted repos with plain `cd <repo>` (tab-local `CDPATH`), run `agy` / `claude` / `codex` / `omp` directly to auto-inject `--add-dir` for all other attached repos (live-updated on attach/detach), or press `P` → `Enter` in the TUI to open a tiled Zellij pane directly in that project.
- **Multi-Session Agent Resume (`agy`, `claude`, `codex`, `omp` + custom presets)**: Re-running bare `agy`, `claude`, `codex`, or `omp` inside a worktree tab — or reopening a closed tab / pressing `R` in the TUI — lets you pick from previous conversations created in the current mounted worktree (or start a fresh one). Configurable via `resume_policy` (`"ask"` / `"last"` / `"new"`) and `[presets.<name>].resume_command`.
- **Hierarchical Collapsible Tree Sidebar**: Grouped by **Tag** (`Feat`, `Perf`, `Untagged`) or **Repo** (toggle with `g`), with parent → child hierarchy navigation (`j/k` within the current level, `h/l` across parent/child levels), live multi-repo git dirty indicators, and fuzzy filtering (`/`).
- **Configurable Agent Presets & Auto Fork Handoff**: Define presets (`agy`, `claude`, `codex`, `omp`, `shell`, or custom scripts) and per-repo defaults in `~/.config/delta-mux/config.toml`. Forking automatically generates a `handoff.md` (parent thread summary + `git diff --stat` + subtask prompt) exposed via `$WT_HANDOFF_FILE`.
- **Diff Preview & Merge with Conflict Handoff**: Preview merges with `delta worktree diff --merge` inside a scrollable colored diff viewer (`d`), merge into parent (`m`), and on conflicts automatically copy a ready-to-paste conflict resolution prompt to your clipboard (`pbcopy`) and jump straight to the parent tab.
- **Safe Archive & Unmount (No Delete)**: Archiving (`a`) closes the Zellij tab, gracefully unmounts (`SIGTERM` so pending edits upload), and archives the Delta thread — automatically cascading to any active child threads — while preserving full history.

## Requirements

- [Delta CLI](https://delta.dev) (`delta` on `PATH` or `/Applications/Delta.app/Contents/MacOS/delta`)
- A supported terminal multiplexer:
  - [Zellij](https://zellij.dev) (`brew install zellij`) — default (`mux = "zellij"`)
  - [Herdr TUI](https://herdr.dev) (`brew install herdr`) — optional (`mux = "herdr"`, maps `1 worktree = 1 Herdr workspace`)
  - [Herdr.app](https://herdr.dev) (`herdr-app` + `herdr-core`) — optional (`mux = "herdr-app"`, maps `1 worktree = 1 Herdr.app space`)
- Go 1.24+ (only if installing with `go install` or building from source)

## Install

### Homebrew (macOS & Linux)

```bash
brew install FinleyGe/tap/delta-mux
delta-mux doctor
```

### GitHub Releases

Download a prebuilt archive for macOS (`arm64` / `amd64`) or Linux (`arm64` / `amd64`) from the [Releases](https://github.com/FinleyGe/delta-mux/releases) page, extract `delta-mux` onto your `PATH`, and run `delta-mux doctor`.

### Go Install

```bash
go install github.com/FinleyGe/delta-mux/cmd/delta-mux@latest
delta-mux doctor
```

### Build from Source

```bash
git clone https://github.com/FinleyGe/delta-mux.git
cd delta-mux
make install
delta-mux doctor
```

## Quick Start

```bash
# Start or attach the delta-mux Zellij session (or open the TUI if already inside Zellij)
delta-mux
```

### Inside the `delta-mux` TUI

| Key | Action |
| --- | --- |
| `j` / `k` / `↑` / `↓` | Move up / down through visible rows |
| `h` / `l` / `←` / `→` | Collapse or jump to parent / expand group or subthreads (or enter child) |
| `Space` | Collapse / expand selected group or subthread parent |
| `Enter` | Focus/open the selected worktree's Zellij tab (prompts to resume if closed & sessions exist) |
| `R` | Resume a previous agent session in this mounted worktree (`d` hides one, `C` clears list without deleting agent files) |
| `n` | Create a new root worktree (supports selecting multiple repositories) |
| `f` | Fork selected worktree into an isolated child + generate `handoff.md` |
| `e` | Edit worktree (rename / restore auto-title, tag/group, startup preset, and attached projects) |
| `d` | Preview merge diff (`child → parent`) or local git diff (`root`) |
| `m` | Merge forked child into parent (copies conflict prompt on conflicts) |
| `x` | Unmount selected worktree & close tab without archiving |
| `a` | Archive & unmount (also archives active child threads) — or unarchive when archived |
| `o` | Open worktree thread in Delta Desktop |
| `g` | Toggle grouping (`Tag` ↔ `Repo`, remembered across sessions) |
| `/` | Filter worktrees |
| `H` | Toggle showing archived worktrees |
| `r` | Sync & refresh status |
| `s` / `,` | Open Settings modal (edit default preset, startup commands, theme) |
| `?` | Show full keyboard shortcuts reference |
| `q` / `Esc` | Close TUI |

### Zellij Integration & Floating TUI Hotkey

`delta-mux` keeps your native `~/.config/zellij/config.kdl` **read-only** and preserves all of Zellij's built-in and custom keybindings. When attaching/starting the session, `delta-mux` generates a lightweight runtime overlay (`~/.local/share/delta-mux/zellij.runtime.kdl`) that injects only the floating TUI toggle hotkey:

- **Default hotkey**: `Ctrl + \` (toggles the floating `delta-mux` TUI from any pane).
- **Customize or disable**: set `toggle_tui_key` in `~/.config/delta-mux/config.toml` (e.g. `toggle_tui_key = "Ctrl Space"`, or `toggle_tui_key = ""` to disable auto-injection).
- **Zero duplicate injection**: if your native `config.kdl` already defines a `delta-mux` binding, `delta-mux` skips injection automatically.

Inside any pane, you can also run `delta-mux` directly to open the worktree manager TUI.

If you run coding agents (`agy`, `claude`, `codex`, `omp`) or terminal editors that use `Ctrl+p`, `Ctrl+o`, `Ctrl+b`, or `Ctrl+t`, we recommend enabling Zellij's **locked mode** by default in `~/.config/zellij/config.kdl` (press Zellij's default `Ctrl+g` anytime to toggle between `locked` and `normal` mode):

```kdl
// Avoid Ctrl+p/o/b/t shortcut conflicts with coding agents (agy / claude / codex / omp).
// Press Ctrl+g (Zellij default) to toggle between locked and normal mode.
// Note: delta-mux automatically injects the floating TUI hotkey (default: Ctrl \) on startup.
default_mode "locked"
```

Run `delta-mux doctor` anytime to inspect the floating hotkey status and check whether `default_mode "locked"` is active in your Zellij config.

### Herdr Backends (Optional: `herdr` TUI & `herdr-app` Desktop)

To switch from Zellij to **Herdr TUI** (`herdr`) or **Herdr Desktop** (`Herdr.app` / `herdr-app`), set `mux` in `~/.config/delta-mux/config.toml`:

```toml
# Option 1: Terminal Herdr TUI (1 worktree = 1 Herdr workspace)
mux = "herdr"
herdr_session = "delta-mux" # or "default" to use Herdr's default session
toggle_tui_key = "Ctrl \\"  # auto-normalized to "ctrl+backslash" for Herdr popup

# Option 2: Native Herdr.app desktop window (1 worktree = 1 Herdr.app space)
# mux = "herdr-app"
# herdr_app_home = "~/.config/herdr-app" # optional HERDR_APP_HOME override
```

- **Herdr TUI (`mux = "herdr"`)**: opens each Delta worktree as a Herdr workspace via Herdr's local Unix socket NDJSON API, keeps `~/.config/herdr/config.toml` read-only, and injects `toggle_tui_key` as a native modal `popup` via `HERDR_CONFIG_PATH`.
- **Herdr.app (`mux = "herdr-app"`)**: drives the open Herdr desktop window via `herdr-app.sock` (`space.new` / `space.select` / `space.rename` / `space.close` / `terminal.open`), leaving `~/.config/herdr-app/keys.json` untouched (run `delta-mux doctor` for a ready-to-paste global shortcut snippet).
- **Live Backend Reload**: editing `mux`, `herdr_session`, or `herdr_app_home` in `config.toml` takes effect automatically without restarting your active Delta mounts.

## CLI Reference

```bash
delta-mux                                                     # Start/attach Zellij session (or open TUI inside Zellij)
delta-mux new --repo ~/code/my-api --repo ~/code/my-web --name oauth-pkce --tag Feat
delta-mux fork oauth-pkce --name pkce-tests --prompt "Add RFC 7636 edge-case tests"
delta-mux attach oauth-pkce --repo ~/code/my-sdk              # Attach another repo to an existing worktree
delta-mux detach oauth-pkce my-sdk                            # Detach a non-primary repo
delta-mux ls [--all] [--json]                                 # List tracked worktrees and mount status
delta-mux diff pkce-tests                                     # Preview merge diff or local git diff
delta-mux merge pkce-tests                                    # Merge child worktree into parent
delta-mux unmount oauth-pkce                                  # Stop mount & close tab (keep Delta thread active)
delta-mux archive oauth-pkce                                  # Gracefully unmount & archive thread (+ child threads)

delta-mux unarchive oauth-pkce                                # Restore archived worktree & remount
delta-mux open oauth-pkce                                     # Open thread in Delta Desktop
delta-mux rename oauth-pkce "OAuth PKCE Flow"                 # Rename worktree & sync Delta thread title (or --auto)

delta-mux adopt <thread-id> [--name <name>] [--tag <tag>]     # Import an existing Delta thread
delta-mux resume oauth-pkce [--session <id>] [--agent <name>] # Resume a previous agent session
delta-mux session list oauth-pkce [--agent agy] [--json]      # List resumable sessions for a mounted worktree
delta-mux completion <zsh|bash|fish>                          # Generate shell completion script
delta-mux doctor                                              # Check delta, zellij, config, and daemon health
```

### Shell Completion

`delta-mux` ships dynamic shell completions for `zsh`, `bash`, and `fish` — completing subcommands, flags, worktree IDs (with name, parent, repo, and tag descriptions for `merge`, `diff`, `fork`, `attach`, `detach`, `unmount`, `archive`, `unarchive`, `open`, `resume`, `session`), attached repository names, agents, recorded session IDs, presets, and tags directly from local state:

```bash
# zsh (~/.zshrc)
source <(delta-mux completion zsh)

# bash (~/.bashrc or ~/.bash_profile)
source <(delta-mux completion bash)

# fish (save once to completions dir)
delta-mux completion fish > ~/.config/fish/completions/delta-mux.fish
```

## Configuration (`~/.config/delta-mux/config.toml`)

Press `s` (or `,`) inside the TUI to edit the default preset, per-preset startup commands, and theme, or run `delta-mux config show` / `delta-mux config edit` / `delta-mux config init`:

```toml
mux = "zellij" # "zellij" | "herdr" | "herdr-app"
zellij_session = "delta-mux"
# herdr_session = "delta-mux" # Used when mux = "herdr" (set "default" for Herdr's default session)
# herdr_app_home = "~/.config/herdr-app" # Optional override when mux = "herdr-app"
toggle_tui_key = "Ctrl \\" # Floating/popup TUI hotkey for Zellij or Herdr TUI (set "" to disable auto-injection)
default_preset = "agy"
resume_policy = "ask" # "ask" | "last" | "new"

[[repos]]
name = "my-api"
path = "~/code/my-api"
default_preset = "agy"
default_tag = "Feat"

[[repos]]
name = "my-web"
path = "~/code/my-web"
default_preset = "claude"
default_tag = "Feat"

[presets.agy]
description = "Antigravity CLI"
command = "agy"
fork_command = 'agy -i "Please read $WT_HANDOFF_FILE and continue the subtask described there."'
resume_command = "agy -r $WT_SESSION_ID"

[presets.claude]
description = "Claude Code CLI"
command = "claude"
fork_command = 'claude "Read $WT_HANDOFF_FILE and continue the subtask described there."'
resume_command = "claude -r $WT_SESSION_ID"

[presets.codex]
description = "OpenAI Codex CLI"
command = "codex"
fork_command = 'codex "Read $WT_HANDOFF_FILE and continue the subtask described there."'
resume_command = "codex resume $WT_SESSION_ID"

[presets.omp]
description = "Oh My Pi CLI"
command = "omp"
fork_command = 'omp "Read $WT_HANDOFF_FILE and continue the subtask described there."'
resume_command = "omp -r $WT_SESSION_ID"

[presets.shell]
description = "Interactive Login Shell"
command = ""
fork_command = ""

# All TUI shortcuts are customizable (run `delta-mux config show` to inspect all keys):
[keybindings]
focus = ["enter"]
resume = ["R"]
unmount = ["x"]
settings = ["s", ","]
help = ["?"]
```

## Environment Variables & `agy-delta` Integration

Every spawned worktree tab receives these environment variables (while `DELTA_CURRENT_THREAD_ID`, `DELTA_CLI_INTEGRATION`, and `DELTA_THREAD_TITLE` are explicitly unset and never re-exported):

| Variable | Description |
| --- | --- |
| `WT_DIR` | Primary mounted local checkout directory for this worktree |
| `WT_DIRS` | Colon-separated list of all mounted checkout directories attached to this worktree |
| `WT_EXTRA_DIRS` | Colon-separated list of non-primary mounted checkout directories |
| `WT_REPOS` | Comma-separated list of attached repository names |
| `WT_ADD_DIR_ARGS` | Ready-to-use `--add-dir '...'` arguments for extra attached repositories |
| `DELTA_MUX_DIRS_FILE` | Live newline-delimited list of mounted checkout directories read by the tab-local `agy` / `claude` shims |
| `WT_THREAD_ID` | Delta thread ID associated with this worktree |
| `WT_WORKTREE_REF` | Delta worktree reference (`<worktree>#t=<timeline>`) |
| `WT_REPO` | Repository display name |
| `WT_NAME` | Worktree / thread display name |
| `WT_TAG` | Sidebar group tag |
| `WT_PARENT_THREAD_ID` | Parent Delta thread ID (forked worktrees only) |
| `WT_PARENT_DIR` | Parent mounted checkout directory (forked worktrees only) |
| `WT_HANDOFF_FILE` | Path to generated `handoff.md` (forked worktrees only) |
| `DELTA_MUX_NODE_ID` | Internal `delta-mux` node ID |
| `DELTA_MUX_MANAGED_MOUNT` | Always `"1"` — signals that `delta-mux` already owns and supervises the `delta thread mount` process for this tab |

### Cooperation with `agy-delta`

`delta-mux` and `agy-delta` have a clean outer/inner boundary:

- **`delta-mux` (outer)**: owns isolated worktree timelines (`#t=<timeline>`), long-lived `delta thread mount` supervision, and Zellij tabs.
- **`agy-delta` (inner)**: owns Antigravity ↔ Delta conversation recording inside a running `agy` session.

When `agy` runs inside a `delta-mux` tab with `agy-delta` installed, `agy-delta` reads `WT_THREAD_ID` and `DELTA_MUX_MANAGED_MOUNT=1` to attach to the existing Delta thread and skip spawning a duplicate `delta thread mount`.

## Recording the Demo GIF

A self-contained, sanitized [VHS](https://github.com/charmbracelet/vhs) script is included under [`demo/`](demo/demo.tape). It uses temporary demo repositories (`demo-api`, `demo-web`, `demo-sdk`) and a mock `delta` CLI so recording never touches or exposes your real Delta threads:

```bash
brew install vhs
make demo   # renders docs/demo.gif
```
