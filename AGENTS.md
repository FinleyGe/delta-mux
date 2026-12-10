# AGENTS.md

Project guidelines for coding agents working in `delta-mux`.

## Project Overview

`delta-mux` is a Go CLI, Bubbletea TUI, background mount daemon, and Zellij multiplexer for managing isolated Delta worktrees (`1 item = 1 Delta thread` with one or more attached Git repositories).

## Mandatory Rule: CLI & Shell Completion Sync

Whenever you add, remove, rename, or modify **any** CLI surface in `cmd/delta-mux/main.go`—including:

- top-level commands or command aliases in `run()`
- nested subcommands (such as `config <subcmd>`, `session <subcmd>`, or any new multi-level command)
- flags (`flag.NewFlagSet(...)`), flag repeatability, flag value types, or `args[1:]` flag-after-positional parsing
- positional arguments or target filtering semantics
- supported shells in `internal/completion/scripts.go`

you **MUST** load and follow [`.agents/skills/cli-completion-sync/SKILL.md`](.agents/skills/cli-completion-sync/SKILL.md) and update `internal/completion/`, its tests, and CLI documentation (`printUsage()`, `README.md`, `README.zh-CN.md`) in the **same change**.

Do not leave completion updates as a follow-up task. `cmd/delta-mux/completion_parity_test.go` automatically verifies CLI-to-completion parity on every `go test ./...` run.

## Repository Map

- `cmd/delta-mux/` — CLI entrypoint (`main.go`), CLI tests (`main_test.go`), and CLI-vs-completion AST parity tests (`completion_parity_test.go`)
- `internal/completion/` — Dynamic completion engine (`completion.go`), zsh/bash/fish script templates (`scripts.go`), and tests (`completion_test.go`)
- `internal/daemon/` — Mount supervisor daemon, HTTP-over-Unix-socket IPC, and Delta thread sync
- `internal/tui/` — Bubbletea sidebar TUI, modals, tree navigation, and floating-pane guard
- `internal/config/` — `config.toml` schema, presets, themes, and TUI keybindings
- `internal/store/` — Local worktree node store (`state.json`) and path helpers
- `internal/sessions/` — Agent session discovery (`agy`, `claude`, `codex`, `omp`) for mounted worktrees
- `internal/mux/` — Terminal multiplexer driver (Zellij) and multi-project shell shims
- `internal/delta/` — `delta` CLI wrapper and foreground mount process manager

## Verification

Before finishing any code change, run:

```sh
GOCACHE=/tmp/go-build go vet ./...
GOCACHE=/tmp/go-build go test -race -count=1 ./...
```
