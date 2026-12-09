---
name: cli-completion-sync
description: >-
  Synchronize delta-mux CLI commands, subcommands, aliases, flags, and positional
  arguments with dynamic shell completions (zsh, bash, fish), parity tests, and
  CLI documentation. Use whenever adding, removing, renaming, or modifying any
  CLI command, subcommand, flag, or argument in cmd/delta-mux/main.go.
---

# CLI & Shell Completion Sync

Keep `delta-mux`'s dynamic shell completions (`__complete` / `__completeNoDesc` and `completion <zsh|bash|fish>`) strictly synchronized with the CLI implementation in `cmd/delta-mux/main.go`.

## When to Apply

Follow this workflow whenever a change touches any of the following:

- Adding, removing, or renaming a top-level command or alias in `run()` (`cmd/delta-mux/main.go`)
- Adding, removing, or renaming a nested subcommand (e.g. `cmdConfig` or a new subcommand tree)
- Adding, removing, or renaming a flag in any `flag.NewFlagSet(...)`, or changing whether it is boolean, repeatable, or parsed after the first positional argument (`fs.Parse(args[1:])`)
- Changing positional arguments or which worktree/repo targets a command accepts
- Adding or removing a supported shell in `internal/completion/scripts.go`

## Source-of-Truth ↔ Completion File Map

| Concern | Source of Truth | Must Stay in Sync With |
| --- | --- | --- |
| Top-level commands & aliases | `run()` in `cmd/delta-mux/main.go` | `rootCommands` & alias mapping in `Complete()` (`internal/completion/completion.go`) |
| Nested subcommands | `cmdConfig()`, `cmdSession()` (and any other subcommand dispatcher) in `cmd/delta-mux/main.go` | `configSubcommands`, `sessionSubcommands`, and `switch cmdName` routing in `Complete()` (`internal/completion/completion.go`) |
| Flags & positional args | `cmd*()` handlers & `flag.NewFlagSet(...)` in `cmd/delta-mux/main.go` | `cmdSpec.flags`, `cmdSpec.positionals`, `cmdSpec.flagsAfterFirstPos`, and `completeArg()` (`internal/completion/completion.go`) |
| Supported shells & directives | `SupportedShells()` / `Script()` in `internal/completion/scripts.go` | `completionShellCandidates` in `internal/completion/completion.go` |
| CLI usage & docs | `printUsage()` in `cmd/delta-mux/main.go` | `README.md`, `README.zh-CN.md` |
| Automated parity guard | `cmd/delta-mux/completion_parity_test.go` | `internal/completion/completion_test.go`, `cmd/delta-mux/main_test.go` |

## Step-by-Step Sync Checklist

### 1. Top-Level Commands & Aliases

- Update `rootCommands` in `internal/completion/completion.go` for every user-facing command added, removed, or renamed in `run()`.
- Keep descriptions concise, imperative, and non-empty (they are shown directly in `zsh` and `fish` completion menus).
- Do **not** add internal plumbing commands (`__complete`, `__completeNoDesc`) or flag aliases (`-h`, `--help`, `-v`, `--version`) to `rootCommands`.
- If adding a command alias (like `list` → `ls`), normalize it in `Complete()` (`internal/completion/completion.go`) and update `expectedCLIAliases` in `cmd/delta-mux/completion_parity_test.go`.

### 2. Nested Subcommands

- For `config <subcmd>` changes, update `configSubcommands` in `internal/completion/completion.go`.
- For a brand-new multi-level command (e.g. `delta-mux <cmd> <subcmd>`):
  1. Define `<cmd>Subcommands` in `internal/completion/completion.go`.
  2. Add a `case "<cmd>":` branch in `Complete()` to complete subcommands when `len(rest) == 0` and dispatch to `completeSpec(*sub, rest[1:], toComplete, ctx)` otherwise.
  3. Name any subcommand `FlagSet` in `cmd/delta-mux/main.go` using the full space-separated command path (e.g. `flag.NewFlagSet("config init", flag.ContinueOnError)`) so `completion_parity_test.go` maps it automatically.
  4. Extend `cmd/delta-mux/completion_parity_test.go` to check the new subcommand group as well.

### 3. Flags (`flagSpec`)

For every flag registered via `flag.NewFlagSet(...)`:

- Add, update, or remove the matching `flagSpec` in `cmdSpec.flags` in `internal/completion/completion.go`.
- Choose the exact `argKind`:
  - `argBool` — boolean flag (does not consume the next argument)
  - `argFreeText` — free-form string value (e.g. `--name`, `--rev`, `--prompt`)
  - `argRepoPath` — local Git repo directory (suggests configured repos + sets `DirectiveFilterDirs`)
  - `argAttachRepo` — repo directory not yet attached to `positional[0]`
  - `argDetachRepo` — attached repo name belonging to `positional[0]`
  - `argPreset` — configured startup preset from `config.toml`
  - `argAgent` — configured non-shell agent name from `config.toml` presets
  - `argSessionID` — recorded session IDs belonging to `positional[0]`
  - `argTag` — known tags from config repos and tracked worktrees
- Set `repeatable: true` for repeatable `flag.Var` slice flags (e.g. `new --repo`).
- Set `flagsAfterFirstPos: true` whenever the command consumes `args[0]` as a positional target before calling `fs.Parse(args[1:])` (Go's stdlib `flag` package stops parsing flags at the first non-flag argument, so suggesting flags before the target would produce invalid invocations).

### 4. Positional Arguments (`positionals`)

- Keep `cmdSpec.positionals` aligned with the handler's expected positional arguments.
- Pick the narrowest target filter so completions stay relevant:
  - `argActiveTarget` — non-archived worktrees (`fork`, `attach`, `archive`)
  - `argDiffTarget` — non-archived worktrees with parent arrow info (`diff`)
  - `argMergeTarget` — non-archived forked child worktrees whose parent exists (`merge`)
  - `argDetachTarget` — non-archived multi-repo worktrees with `> 1` attached repo (`detach`)
  - `argUnmountTarget` — non-archived `AutoMount` worktrees (`unmount`)
  - `argArchivedTarget` — archived worktrees only (`unarchive`)
  - `argAnyTarget` — all worktrees, active first (`open`)
  - `argAttachRepo` / `argDetachRepo` / `argFreeText` — secondary positional arguments
- Remember `LoadContext()` is strictly read-only and must never spawn the daemon or create directories.

### 5. Shell Scripts (Only When Protocol or Shells Change)

- Only edit `internal/completion/scripts.go` if adding/removing a shell or changing completion directive bitmasks (`Directive*`).
- If changing supported shells, update both `SupportedShells()` / `Script()` / `UsageText()` in `scripts.go` and `completionShellCandidates` in `completion.go`.

### 6. Usage & Documentation

- Update `printUsage()` in `cmd/delta-mux/main.go`.
- Update the CLI Reference (and Shell Completion section if applicable) in both `README.md` and `README.zh-CN.md`.

## Verification

1. Add or update unit tests in `internal/completion/completion_test.go` covering the new/changed command, subcommand, flags (including `--flag=` inline form if value-taking), and positional completions.
2. Run static analysis and the full test suite (which executes `cmd/delta-mux/completion_parity_test.go`):
   ```sh
   GOCACHE=/tmp/go-build go vet ./...
   GOCACHE=/tmp/go-build go test -race -count=1 ./...
   ```
3. Optional quick smoke check of live completion output:
   ```sh
   GOCACHE=/tmp/go-build go run ./cmd/delta-mux __complete <cmd> ""
   GOCACHE=/tmp/go-build go run ./cmd/delta-mux __completeNoDesc <cmd> ""
   ```
