# delta-mux

A lightweight **Bubbletea TUI + Zellij** Delta worktree manager.

Inspired by Delta's threads sidebar, with one strict rule: **every sidebar item is its own independent Delta worktree** (isolated `#t=<timeline>`), mounted locally by a background supervisor daemon and opened as a dedicated Zellij terminal tab where `agy`, `claude`, `codex`, or your shell run natively in that worktree directory.

## Features

- **1 Item = 1 Isolated Delta Worktree**: Root worktrees and forked subtrees (`delta thread fork --subthread`, never `--shared-worktrees`) each get their own isolated timeline and mounted checkout.
- **Delta-Style Collapsible Tree Sidebar**: Grouped by **Tag** (`Feat`, `Perf`, `Untagged`) or **Repo** (toggle with `g`), with parent → child indentation, live git dirty indicators, and fuzzy filtering (`/`).
- **Zero Keybind Conflicts in Agents**: Launches Zellij with a dedicated `default_mode "locked"` config (`~/.config/delta-mux/zellij.kdl`) so `Ctrl+p/o/b/t/g` pass straight through to `agy`, `claude`, and `vim`.
- **Configurable Agent Presets & Auto Fork Handoff**: Define presets (`agy`, `claude`, `shell`, custom scripts) and per-repo overrides in `~/.config/delta-mux/config.toml`. Forking automatically generates a `handoff.md` (parent thread summary + `git diff --stat` + subtask prompt) exposed via `$WT_HANDOFF_FILE`.
- **Diff Preview & Merge with Conflict Handoff**: Preview merges with `delta worktree diff --merge` inside a scrollable colored diff viewer (`d`), merge into parent (`m`), and on conflicts automatically copy a ready-to-paste conflict prompt to your clipboard (`pbcopy`) and jump straight to the parent tab.
- **Multi-Project Worktrees with Zero Memorization**: Attach multiple repositories to one thread (in `n` or `P`). Inside any tab, jump between mounted repos with plain `cd <repo>` (tab-local `CDPATH`), run `agy` / `claude` directly to auto-inject `--add-dir` for all other attached repos (live-updated on attach/detach), or press `P` → `Enter` in the TUI to open a tiled Zellij pane directly in that project.
- **Safe Archive & Unmount (No Delete)**: Archiving (`a`) closes the Zellij tab, gracefully unmounts (`SIGTERM` so pending edits upload), and archives the Delta thread while preserving full history.

## Requirements

- [Delta CLI](https://delta.dev) (`delta` on `PATH` or `/Applications/Delta.app/Contents/MacOS/delta`)
- [Zellij](https://zellij.dev) (`brew install zellij`)
- Go 1.24+ (to build from source)

## Install

```bash
make install
delta-mux doctor
```

## Quick Start

```bash
# Start or attach the delta-mux Zellij session
delta-mux
```

Inside the Zellij session (running in Ghostty / any terminal):

| Shortcut | Action |
| --- | --- |
| `Alt+w` or `Ctrl+\` | Open the floating `delta-mux` sidebar TUI |
| `Alt+[` / `Alt+]` | Switch to previous / next worktree tab |
| `Alt+g` | Temporarily unlock Zellij `normal` mode (`Esc` returns to `locked`) |

> **Ghostty on macOS tip**: add `macos-option-as-alt = true` (or `left`) to `~/.config/ghostty/config` so `Option+w` / `Option+[` / `Option+]` send `Alt`. `Ctrl+\` always works out of the box too.

### Inside the `delta-mux` TUI

| Key | Action |
| --- | --- |
| `j` / `k` / `↑` / `↓` | Move up / down within the current hierarchy level (groups, root worktrees, or child worktrees) |
| `h` / `l` / `←` / `→` | Go up to parent level (or collapse group) / expand & enter child level |
| `Enter` | Focus/open the selected worktree's Zellij tab (or toggle group) |
| `x` / `u` | Unmount selected worktree & close tab without archiving (or unarchive when archived) |
| `n` | Create a new root worktree |
| `f` | Fork selected worktree into an isolated child + generate `handoff.md` |
| `d` | Preview merge diff (`child → parent`) or local git diff (`root`) |
| `m` | Merge forked child into parent (copies conflict prompt on conflicts) |
| `a` | Archive & unmount (preserves Delta history) |
| `p` | Switch startup preset for the selected worktree |
| `P` | Manage / switch attached projects (`Enter` opens a project pane, `d` detaches, `Tab` attaches) |
| `s` / `,` | Open Settings modal (edit default preset, startup shell commands, theme) |
| `?` | Show full keyboard shortcuts reference (TUI + Zellij global) |
| `o` | Open worktree thread in Delta Desktop |
| `t` | Edit worktree tag/group |
| `g` | Toggle grouping (`Tag` ↔ `Repo`) |
| `/` | Filter worktrees |
| `H` | Toggle showing archived worktrees |
| `r` | Sync & refresh status |
| `q` / `Esc` | Close TUI |

## Configuration (`~/.config/delta-mux/config.toml`)

Press `s` (or `,`) inside the TUI to edit default preset, per-preset startup shell commands, and theme directly, or run `delta-mux config show` / `delta-mux config edit` / `delta-mux config init`:

```toml
mux = "zellij"
zellij_session = "delta-mux"
default_preset = "agy"

[[repos]]
name = "FastGPT"
path = "/Volumes/Code/FastGPT"
default_preset = "agy"
default_tag = "Feat"

[presets.agy]
description = "Antigravity CLI"
command = "agy"
fork_command = 'agy -i "Please read $WT_HANDOFF_FILE and continue the subtask described there."'

[presets.claude]
description = "Claude Code CLI"
command = "claude"
fork_command = 'claude "Read $WT_HANDOFF_FILE and continue the subtask described there."'

[presets.shell]
description = "Interactive Login Shell"
command = ""
fork_command = ""

# All TUI shortcuts are customizable (supports single or multiple keys):
[keybindings]
focus = ["enter"]
unmount = ["x"]
settings = ["s", ","]
help = ["?"]
# ... (run `delta-mux config show` to see all 21 keys)

# Global Zellij shortcuts (run `delta-mux config sync-zellij` to regenerate zellij.kdl):
[zellij_keybindings]
toggle_tui = ["Alt w", 'Ctrl \']
prev_tab = ["Alt ["]
next_tab = ["Alt ]"]
unlock_mode = ["Alt g"]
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
