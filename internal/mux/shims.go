package mux

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// CDPathParents returns unique parent directories of mountDirs in insertion order.
func CDPathParents(mountDirs []string) []string {
	seen := make(map[string]bool, len(mountDirs))
	out := make([]string, 0, len(mountDirs))
	for _, d := range mountDirs {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		parent := filepath.Dir(filepath.Clean(d))
		if parent == "" || parent == "." || seen[parent] {
			continue
		}
		seen[parent] = true
		out = append(out, parent)
	}
	return out
}

const agentShimScript = `#!/bin/sh
# Managed by delta-mux. Transparently injects --add-dir for all other mounted worktrees
# in the current delta-mux workspace, and prompts to resume previous sessions when invoked
# interactively with no arguments. Set DELTA_MUX_NO_SHIM=1 or DELTA_MUX_NO_RESUME=1 to bypass.
set -u

SELF_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
TOOL_NAME=$(basename -- "$0")

# Locate real binary by stripping this shim directory from PATH.
CLEAN_PATH=""
OLD_IFS=$IFS
IFS=:
set -f
for d in ${PATH:-}; do
  [ -z "$d" ] && continue
  d_clean=${d%/}
  [ "$d_clean" = "${SELF_DIR%/}" ] && continue
  if [ -z "$CLEAN_PATH" ]; then
    CLEAN_PATH=$d
  else
    CLEAN_PATH="$CLEAN_PATH:$d"
  fi
done
set +f
IFS=$OLD_IFS

REAL_BIN=$(PATH="$CLEAN_PATH" command -v "$TOOL_NAME" 2>/dev/null || true)
if [ -z "$REAL_BIN" ]; then
  printf '%s: command not found\n' "$TOOL_NAME" >&2
  exit 127
fi

if [ "${DELTA_MUX_NO_SHIM:-}" = "1" ]; then
  exec "$REAL_BIN" "$@"
fi

SKIP=0
for arg in "$@"; do
  case "$arg" in
    --add-dir|--add-dir=*)
      SKIP=1
      break
      ;;
  esac
done

if [ "$SKIP" = "0" ] && [ "$#" -gt 0 ]; then
  case "$1" in
    -h|--help|-v|-V|--version)
      SKIP=1
      ;;
  esac
fi

if [ "$SKIP" = "0" ] && [ "$#" -gt 0 ]; then
  case "$TOOL_NAME:$1" in
    agy:acp|agy:agent|agy:agents|agy:changelog|agy:conversations|agy:help|agy:install|agy:mcp|agy:mic-serve|agy:models|agy:plugin|agy:plugins|agy:remote-control|agy:update|agy:usage)
      SKIP=1
      ;;
    claude:agents|claude:attach|claude:auth|claude:auto-mode|claude:doctor|claude:gateway|claude:import|claude:install|claude:logs|claude:mcp|claude:plugin|claude:plugins|claude:purge|claude:respawn|claude:rm|claude:setup-token|claude:stop|claude:kill|claude:ultrareview|claude:update|claude:upgrade)
      SKIP=1
      ;;
    codex:agents|codex:app-server|codex:apply|codex:archive|codex:cloud|codex:completion|codex:debug|codex:delete|codex:exec|codex:features|codex:help|codex:login|codex:logout|codex:mcp|codex:mcp-server|codex:migrate-rollouts|codex:queue|codex:sandbox|codex:unarchive)
      SKIP=1
      ;;
    omp:acp|omp:agents|omp:anonymize|omp:auth|omp:auth-broker|omp:auth-gateway|omp:bash|omp:bench|omp:browser-relay|omp:cleanse|omp:clip|omp:collab|omp:commit|omp:completions|omp:compress|omp:config|omp:debug|omp:dry-balance|omp:find|omp:gallery|omp:gc|omp:git|omp:grep|omp:grievances|omp:help|omp:if-bench|omp:images|omp:install|omp:join|omp:login|omp:models|omp:mv|omp:play|omp:plugin|omp:predict|omp:ps|omp:read|omp:render|omp:render-system|omp:say|omp:search|omp:secrets|omp:session|omp:setup|omp:sh|omp:share|omp:shell|omp:size-bench|omp:skill|omp:spot|omp:ssh|omp:stats|omp:stream|omp:tiny-models|omp:token|omp:toks|omp:ttsr|omp:update|omp:usage|omp:wm-bench|omp:worktree|omp:zsh)
      SKIP=1
      ;;
  esac
fi

if [ "$SKIP" = "1" ]; then
  exec "$REAL_BIN" "$@"
fi

CUR_PWD=$(pwd 2>/dev/null || true)
CUR_PHYS=$(pwd -P 2>/dev/null || true)

# Interactive session resume picker when invoked bare inside a delta-mux worktree tab.
if [ "$#" -eq 0 ] && [ "${DELTA_MUX_NO_RESUME:-}" != "1" ] && [ -n "${DELTA_MUX_NODE_ID:-}" ]; then
  IS_TTY=0
  if [ "${DELTA_MUX_FORCE_TTY:-}" = "1" ]; then
    IS_TTY=1
  elif [ -t 0 ] && [ -t 1 ]; then
    IS_TTY=1
  fi
  if [ "$IS_TTY" = "1" ]; then
    DM_BIN=${DELTA_MUX_BIN:-}
    if [ -z "$DM_BIN" ]; then
      DM_BIN=$(PATH="$CLEAN_PATH" command -v delta-mux 2>/dev/null || true)
    fi
    if [ -n "$DM_BIN" ] && [ -x "$DM_BIN" ]; then
      PICK_OUT=$("$DM_BIN" session pick --node "$DELTA_MUX_NODE_ID" --agent "$TOOL_NAME" --cwd "$CUR_PWD" || true)
      PICK_ACTION=""
      PICK_ID=""
      if [ -n "$PICK_OUT" ]; then
        IFS=' ' read -r PICK_ACTION PICK_ID _ <<EOF
$PICK_OUT
EOF
      fi
      case "$PICK_ACTION" in
        cancel)
          exit 0
          ;;
        resume)
          if [ -n "$PICK_ID" ]; then
            case "$TOOL_NAME" in
              codex)
                set -- resume "$PICK_ID"
                ;;
              *)
                set -- -r "$PICK_ID"
                ;;
            esac
          fi
          ;;
        new)
          if [ "$TOOL_NAME" = "claude" ] && [ -n "$PICK_ID" ]; then
            set -- --session-id "$PICK_ID"
          fi
          ;;
      esac
    fi
  fi
fi

CODEX_SUB=""
if [ "$TOOL_NAME" = "codex" ] && [ "$#" -gt 0 ]; then
  case "$1" in
    resume|fork)
      CODEX_SUB=$1
      shift
      ;;
  esac
fi

DIRS_FILE=${DELTA_MUX_DIRS_FILE:-}
ORIG_N=$#
ADDED=0

if [ -n "$DIRS_FILE" ] && [ -r "$DIRS_FILE" ]; then
  while IFS= read -r dir || [ -n "$dir" ]; do
    [ -z "$dir" ] && continue
    [ -d "$dir" ] || continue
    [ "$dir" = "$CUR_PWD" ] && continue
    [ "$dir" = "$CUR_PHYS" ] && continue
    dir_phys=$(CDPATH= cd -- "$dir" 2>/dev/null && pwd -P || true)
    [ -n "$dir_phys" ] && [ "$dir_phys" = "$CUR_PHYS" ] && continue
    set -- "$@" --add-dir "$dir"
    ADDED=$((ADDED + 1))
  done < "$DIRS_FILE"
elif [ -n "${WT_DIRS:-}" ]; then
  OLD_IFS=$IFS
  IFS=:
  set -f
  for dir in $WT_DIRS; do
    IFS=$OLD_IFS
    set +f
    [ -z "$dir" ] && continue
    [ -d "$dir" ] || continue
    [ "$dir" = "$CUR_PWD" ] && continue
    [ "$dir" = "$CUR_PHYS" ] && continue
    dir_phys=$(CDPATH= cd -- "$dir" 2>/dev/null && pwd -P || true)
    [ -n "$dir_phys" ] && [ "$dir_phys" = "$CUR_PHYS" ] && continue
    set -- "$@" --add-dir "$dir"
    ADDED=$((ADDED + 1))
    IFS=:
    set -f
  done
  set +f
  IFS=$OLD_IFS
fi

if [ "$ADDED" -gt 0 ]; then
  if [ "$TOOL_NAME" = "claude" ] && [ "$ORIG_N" -gt 0 ]; then
    case "$1" in
      -*) ;;
      *) set -- "$@" -- ;;
    esac
  fi
  i=0
  while [ "$i" -lt "$ORIG_N" ]; do
    arg=$1
    shift
    set -- "$@" "$arg"
    i=$((i + 1))
  done
fi

if [ -n "$CODEX_SUB" ]; then
  set -- "$CODEX_SUB" "$@"
fi

exec "$REAL_BIN" "$@"
`

// EnsureShims creates tab-local wrapper shims for agy, claude, codex, and omp in shimDir.
func EnsureShims(shimDir string) error {
	if strings.TrimSpace(shimDir) == "" {
		return nil
	}
	if err := os.MkdirAll(shimDir, 0o755); err != nil {
		return fmt.Errorf("create shim dir: %w", err)
	}
	for _, name := range []string{"agy", "claude", "codex", "omp"} {
		p := filepath.Join(shimDir, name)
		if err := os.WriteFile(p, []byte(agentShimScript), 0o755); err != nil {
			return fmt.Errorf("write %s shim: %w", name, err)
		}
	}
	return nil
}

const zshEnvWrapper = `# Managed by delta-mux.
[ -f "${DELTA_MUX_ORIG_ZDOTDIR:-$HOME}/.zshenv" ] && source "${DELTA_MUX_ORIG_ZDOTDIR:-$HOME}/.zshenv"
`

const zshProfileWrapper = `# Managed by delta-mux.
[ -f "${DELTA_MUX_ORIG_ZDOTDIR:-$HOME}/.zprofile" ] && source "${DELTA_MUX_ORIG_ZDOTDIR:-$HOME}/.zprofile"
`

const zshRCWrapper = `# Managed by delta-mux.
_dm_orig="${DELTA_MUX_ORIG_ZDOTDIR:-$HOME}"
[ -f "$_dm_orig/.zshrc" ] && source "$_dm_orig/.zshrc"
[ -n "${DELTA_MUX_SHIM_DIR:-}" ] && export PATH="$DELTA_MUX_SHIM_DIR:$PATH"
unset _dm_orig
`

const zshLoginWrapper = `# Managed by delta-mux.
_dm_orig="${DELTA_MUX_ORIG_ZDOTDIR:-$HOME}"
[ -f "$_dm_orig/.zlogin" ] && source "$_dm_orig/.zlogin"
if [ -n "${DELTA_MUX_ORIG_ZDOTDIR:-}" ]; then
  export ZDOTDIR="$DELTA_MUX_ORIG_ZDOTDIR"
else
  unset ZDOTDIR
fi
[ -n "${DELTA_MUX_SHIM_DIR:-}" ] && export PATH="$DELTA_MUX_SHIM_DIR:$PATH"
unset _dm_orig DELTA_MUX_ORIG_ZDOTDIR
`

const bashRCWrapper = `# Managed by delta-mux.
[ -f /etc/profile ] && . /etc/profile
if [ -f "$HOME/.bash_profile" ]; then
  . "$HOME/.bash_profile"
elif [ -f "$HOME/.bash_login" ]; then
  . "$HOME/.bash_login"
elif [ -f "$HOME/.profile" ]; then
  . "$HOME/.profile"
fi
[ -f "$HOME/.bashrc" ] && . "$HOME/.bashrc"
[ -n "${DELTA_MUX_SHIM_DIR:-}" ] && export PATH="$DELTA_MUX_SHIM_DIR:$PATH"
`

// EnsureShellInit writes lightweight, non-invasive zsh and bash rc wrappers that keep
// DELTA_MUX_SHIM_DIR at the front of PATH without touching user dotfiles.
func EnsureShellInit(shellInitDir string) (zshDir string, bashrcPath string, err error) {
	if strings.TrimSpace(shellInitDir) == "" {
		return "", "", nil
	}
	zshDir = filepath.Join(shellInitDir, "zsh")
	if err := os.MkdirAll(zshDir, 0o755); err != nil {
		return "", "", fmt.Errorf("create zsh init dir: %w", err)
	}
	zshFiles := map[string]string{
		".zshenv":   zshEnvWrapper,
		".zprofile": zshProfileWrapper,
		".zshrc":    zshRCWrapper,
		".zlogin":   zshLoginWrapper,
	}
	for name, content := range zshFiles {
		if err := os.WriteFile(filepath.Join(zshDir, name), []byte(content), 0o644); err != nil {
			return "", "", fmt.Errorf("write %s: %w", name, err)
		}
	}
	bashrcPath = filepath.Join(shellInitDir, "bashrc")
	if err := os.WriteFile(bashrcPath, []byte(bashRCWrapper), 0o644); err != nil {
		return "", "", fmt.Errorf("write bashrc wrapper: %w", err)
	}
	return zshDir, bashrcPath, nil
}
