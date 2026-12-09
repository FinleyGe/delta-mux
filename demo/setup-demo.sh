#!/usr/bin/env bash
set -euo pipefail

MODE="tui"
case "${1:-}" in
  ""|--tui)
    MODE="tui"
    ;;
  --verify)
    MODE="verify"
    ;;
  -h|--help)
    cat <<'EOF'
Usage: ./demo/setup-demo.sh [--tui | --verify]

Spins up a completely isolated, sanitized delta-mux demo environment with mock
Delta CLI responses and temporary demo git repositories (demo-api, demo-web,
demo-sdk) so VHS recordings never touch or leak real user threads or repos.
EOF
    exit 0
    ;;
  *)
    echo "Unknown option: $1" >&2
    exit 2
    ;;
esac

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
DELTA_MUX_BIN="${DELTA_MUX_BIN:-$REPO_ROOT/bin/delta-mux}"

if [ ! -x "$DELTA_MUX_BIN" ]; then
  mkdir -p "$REPO_ROOT/bin"
  GOCACHE="${GOCACHE:-/tmp/go-build}" go build -o "$DELTA_MUX_BIN" "$REPO_ROOT/cmd/delta-mux"
fi

DEMO_ROOT="$(mktemp -d /tmp/delta-mux-demo.XXXXXX)"
DAEMON_PID=""

cleanup() {
  local pids=""
  if [ -n "$DAEMON_PID" ]; then
    pids="$DAEMON_PID"
  fi
  if [ -n "${DEMO_ROOT:-}" ] && [ -f "$DEMO_ROOT/data/daemon.pid" ]; then
    local file_pid
    file_pid="$(cat "$DEMO_ROOT/data/daemon.pid" 2>/dev/null || true)"
    if [ -n "$file_pid" ] && [ "$file_pid" != "$DAEMON_PID" ]; then
      pids="$pids $file_pid"
    fi
  fi
  for pid in $pids; do
    if kill -0 "$pid" 2>/dev/null; then
      kill "$pid" 2>/dev/null || true
      for _ in $(seq 1 20); do
        kill -0 "$pid" 2>/dev/null || break
        sleep 0.1
      done
      kill -9 "$pid" 2>/dev/null || true
      wait "$pid" 2>/dev/null || true
    fi
  done
  if [ -n "${DEMO_ROOT:-}" ]; then
    pkill -f "$DEMO_ROOT" 2>/dev/null || true
    rm -rf "$DEMO_ROOT"
  fi
}
trap cleanup EXIT INT TERM HUP

init_git_repo() {
  local dir="$1"
  local file="$2"
  local content="$3"
  mkdir -p "$(dirname "$dir/$file")"
  git -C "$dir" init -q -b main
  printf '%s\n' "$content" > "$dir/$file"
  git -C "$dir" add -A
  git -C "$dir" -c user.name="Demo User" -c user.email="demo@example.com" -c commit.gpgsign=false commit -q -m "initial commit"
}

mkdir -p "$DEMO_ROOT/repos" "$DEMO_ROOT/mounts" "$DEMO_ROOT/bin" "$DEMO_ROOT/data"

# 1. Seed three clean, self-contained demo repositories.
init_git_repo "$DEMO_ROOT/repos/demo-api" "internal/auth/pkce.go" 'package auth

func VerifyCodeChallenge(verifier, challenge string) bool {
	return verifier != "" && challenge != ""
}
'
mkdir -p "$DEMO_ROOT/repos/demo-api/internal/billing"
cat > "$DEMO_ROOT/repos/demo-api/internal/billing/webhook.go" <<'EOF'
package billing

func VerifySignature(payload []byte, sig string) bool {
	return len(payload) > 0 && sig != ""
}
EOF
git -C "$DEMO_ROOT/repos/demo-api" add -A
git -C "$DEMO_ROOT/repos/demo-api" -c user.name="Demo User" -c user.email="demo@example.com" -c commit.gpgsign=false commit -q -m "add billing webhook"

init_git_repo "$DEMO_ROOT/repos/demo-web" "src/pages/login.tsx" 'export function LoginPage() {
  return <main>Sign in</main>;
}
'

init_git_repo "$DEMO_ROOT/repos/demo-sdk" "pkg/cache/lru.go" 'package cache

type LRU struct{ Cap int }
'

# 2. Seed mounted worktree checkouts with realistic uncommitted changes.
MNT_OAUTH="$DEMO_ROOT/mounts/oauth-pkce"
MNT_PKCE_TESTS="$DEMO_ROOT/mounts/pkce-tests"
MNT_BILLING="$DEMO_ROOT/mounts/billing-webhooks"
MNT_CACHE="$DEMO_ROOT/mounts/edge-cache"

mkdir -p "$MNT_OAUTH" "$MNT_PKCE_TESTS" "$MNT_BILLING" "$MNT_CACHE"
cp -R "$DEMO_ROOT/repos/demo-api" "$MNT_OAUTH/demo-api"
cp -R "$DEMO_ROOT/repos/demo-web" "$MNT_OAUTH/demo-web"
cp -R "$DEMO_ROOT/repos/demo-api" "$MNT_PKCE_TESTS/demo-api"
cp -R "$DEMO_ROOT/repos/demo-web" "$MNT_PKCE_TESTS/demo-web"
cp -R "$DEMO_ROOT/repos/demo-api" "$MNT_BILLING/demo-api"
cp -R "$DEMO_ROOT/repos/demo-sdk" "$MNT_CACHE/demo-sdk"

cat >> "$MNT_OAUTH/demo-api/internal/auth/pkce.go" <<'EOF'

// ChallengeMethodS256 enforces SHA-256 PKCE challenges.
const ChallengeMethodS256 = "S256"
EOF
cat > "$MNT_OAUTH/demo-api/internal/auth/pkce_test.go" <<'EOF'
package auth

import "testing"

func TestVerifyCodeChallenge(t *testing.T) {}
EOF
cat >> "$MNT_OAUTH/demo-web/src/pages/login.tsx" <<'EOF'
// Attach PKCE code_challenge to OAuth authorize URL
EOF

cat >> "$MNT_PKCE_TESTS/demo-api/internal/auth/pkce.go" <<'EOF'

func ChallengeS256(verifier string) string {
	return "s256:" + verifier
}
EOF
cat > "$MNT_PKCE_TESTS/demo-api/internal/auth/pkce_edge_test.go" <<'EOF'
package auth

import "testing"

func TestPKCEEdgeCases(t *testing.T) {}
EOF

cat >> "$MNT_BILLING/demo-api/internal/billing/webhook.go" <<'EOF'
// Enforce 5-minute replay tolerance window
EOF

cat >> "$MNT_CACHE/demo-sdk/pkg/cache/lru.go" <<'EOF'
// Pre-warm hot shard keys on boot
EOF

# 3. Write an isolated fake `delta` CLI returning deterministic sanitized JSON.
FAKE_DELTA="$DEMO_ROOT/bin/fake-delta"
cat > "$FAKE_DELTA" <<EOF
#!/usr/bin/env bash
set -euo pipefail

if [ "\${1:-}" = "open" ]; then
  exit 0
fi
if [ "\${1:-}" = "--json" ]; then
  shift
fi

case "\${1:-} \${2:-}" in
  "org list")
    printf '%s\n' '{"operation":"listed","organizations":[{"id":"org_demo","name":"Demo Workspace","current":true}]}'
    ;;
  "thread list")
    printf '%s\n' '[]'
    ;;
  "thread tree")
    printf '%s\n' '{"root_id":"th_oauth","root_name":"oauth-pkce","threads":[],"next_cursor":null}'
    ;;
  "worktree list")
    printf '%s\n' '{"operation":"listed","worktrees":[{"reference":"wt-api#t=1.10","repository":"demo-api","timeline":"1.10","directories":[]},{"reference":"wt-web#t=1.10","repository":"demo-web","timeline":"1.10","directories":[]},{"reference":"wt-sdk#t=1.10","repository":"demo-sdk","timeline":"1.10","directories":[]}],"managed_checkouts":[]}'
    ;;
  "worktree diff")
    if printf '%s' "\$*" | grep -q "wt-web"; then
      cat <<'JSON'
{"operation":"diffed","source":"wt-web#t=1.20","destination":"wt-web#t=1.10","files":[{"path":"src/pages/login.tsx","renamed_from":null,"status":"modified","content":{"kind":"text","added":6,"deleted":1}}],"patch":"diff --git a/src/pages/login.tsx b/src/pages/login.tsx\nindex 1a4c9e2..7b8f0d1 100644\n--- a/src/pages/login.tsx\n+++ b/src/pages/login.tsx\n@@ -1,3 +1,8 @@\n+import { createCodeChallenge } from \"../lib/pkce\";\n+\n export function LoginPage() {\n-  return <main>Sign in</main>;\n+  const handleSignIn = async () => {\n+    const challenge = await createCodeChallenge();\n+    window.location.assign(\"/oauth/authorize?code_challenge=\" + challenge);\n+  };\n+  return <main><button onClick={handleSignIn}>Sign in</button></main>;\n }\n","conflicting_paths":[]}
JSON
    else
      cat <<'JSON'
{"operation":"diffed","source":"wt-api#t=1.20","destination":"wt-api#t=1.10","files":[{"path":"internal/auth/pkce.go","renamed_from":null,"status":"modified","content":{"kind":"text","added":11,"deleted":2}},{"path":"internal/auth/pkce_edge_test.go","renamed_from":null,"status":"added","content":{"kind":"text","added":18,"deleted":0}}],"patch":"diff --git a/internal/auth/pkce.go b/internal/auth/pkce.go\nindex 82a10f4..d94f3c1 100644\n--- a/internal/auth/pkce.go\n+++ b/internal/auth/pkce.go\n@@ -1,6 +1,15 @@\n package auth\n \n-func VerifyCodeChallenge(verifier, challenge string) bool {\n-\treturn verifier != \"\" && challenge != \"\"\n+import (\n+\t\"crypto/sha256\"\n+\t\"encoding/base64\"\n+)\n+\n+func ChallengeS256(verifier string) string {\n+\tsum := sha256.Sum256([]byte(verifier))\n+\treturn base64.RawURLEncoding.EncodeToString(sum[:])\n+}\n+\n+func VerifyCodeChallenge(verifier, challenge string) bool {\n+\treturn verifier != \"\" && ChallengeS256(verifier) == challenge\n }\ndiff --git a/internal/auth/pkce_edge_test.go b/internal/auth/pkce_edge_test.go\nnew file mode 100644\n--- /dev/null\n+++ b/internal/auth/pkce_edge_test.go\n@@ -0,0 +1,10 @@\n+package auth\n+\n+import \"testing\"\n+\n+func TestChallengeS256RFC7636(t *testing.T) {\n+\tgot := ChallengeS256(\"dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk\")\n+\tif got != \"E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM\" {\n+\t\tt.Fatalf(\"unexpected S256 challenge: %s\", got)\n+\t}\n+}\n","conflicting_paths":["internal/auth/pkce.go"]}
JSON
    fi
    ;;
  "worktree create")
    printf '%s\n' '{"operation":"created","reference":"wt-demo#t=2.10"}'
    ;;
  "worktree attach")
    printf '%s\n' '{"operation":"attached"}'
    ;;
  "worktree detach")
    printf '%s\n' '{"operation":"detached"}'
    ;;
  "thread create")
    printf '%s\n' '{"operation":"created","thread_id":"th_new"}'
    ;;
  "thread fork")
    printf '%s\n' '{"operation":"forked","thread_id":"th_fork"}'
    ;;
  "thread merge")
    printf '%s\n' '{"operation":"merged","conflicting_paths":[]}'
    ;;
  "thread show")
    printf '%s\n' '[{"id":"th_oauth","name":"oauth-pkce","transcript":"USER: Implement OAuth 2.0 PKCE across API and web"}]'
    ;;
  "thread archive")
    printf '%s\n' '{"operation":"archived"}'
    ;;
  "thread mount")
    THREAD="\${3:-}"
    OWNER="\${5:-demo}"
    trap 'exit 0' TERM INT
    case "\$THREAD" in
      th_oauth)
        printf '%s\n' '{"operation":"mounted","thread_id":"th_oauth","owner":"'"\$OWNER"'","directory":"$MNT_OAUTH","worktrees":[{"reference":"wt-api#t=1.10","name":"demo-api","directory":"$MNT_OAUTH/demo-api","state":"active"},{"reference":"wt-web#t=1.10","name":"demo-web","directory":"$MNT_OAUTH/demo-web","state":"active"}]}'
        ;;
      th_pkce_tests)
        printf '%s\n' '{"operation":"mounted","thread_id":"th_pkce_tests","owner":"'"\$OWNER"'","directory":"$MNT_PKCE_TESTS","worktrees":[{"reference":"wt-api#t=1.20","name":"demo-api","directory":"$MNT_PKCE_TESTS/demo-api","state":"active"},{"reference":"wt-web#t=1.20","name":"demo-web","directory":"$MNT_PKCE_TESTS/demo-web","state":"active"}]}'
        ;;
      th_billing)
        printf '%s\n' '{"operation":"mounted","thread_id":"th_billing","owner":"'"\$OWNER"'","directory":"$MNT_BILLING","worktrees":[{"reference":"wt-api#t=1.30","name":"demo-api","directory":"$MNT_BILLING/demo-api","state":"active"}]}'
        ;;
      th_cache)
        printf '%s\n' '{"operation":"mounted","thread_id":"th_cache","owner":"'"\$OWNER"'","directory":"$MNT_CACHE","worktrees":[{"reference":"wt-sdk#t=1.10","name":"demo-sdk","directory":"$MNT_CACHE/demo-sdk","state":"active"}]}'
        ;;
      *)
        printf '%s\n' '{"operation":"mounted","thread_id":"'"\$THREAD"'","owner":"'"\$OWNER"'","directory":"$MNT_OAUTH","worktrees":[{"reference":"wt-api#t=1.99","name":"demo-api","directory":"$MNT_OAUTH/demo-api","state":"active"}]}'
        ;;
    esac
    while true; do sleep 1; done
    ;;
  *)
    printf '{"error":{"code":"unknown","message":"unexpected fake-delta args: %s"}}\n' "\$*"
    exit 1
    ;;
esac
EOF
chmod +x "$FAKE_DELTA"

# 4. Write isolated config.toml and pre-seeded state.json.
cat > "$DEMO_ROOT/config.toml" <<EOF
mux = "zellij"
zellij_session = "delta-mux-demo"
default_preset = "agy"
theme = "dark"

[[repos]]
name = "demo-api"
path = "$DEMO_ROOT/repos/demo-api"
default_preset = "agy"
default_tag = "Feat"

[[repos]]
name = "demo-web"
path = "$DEMO_ROOT/repos/demo-web"
default_preset = "claude"
default_tag = "Feat"

[[repos]]
name = "demo-sdk"
path = "$DEMO_ROOT/repos/demo-sdk"
default_preset = "agy"
default_tag = "Perf"

[presets.agy]
description = "Antigravity CLI"
command = "agy"
fork_command = 'agy -i "Please read \$WT_HANDOFF_FILE and continue."'

[presets.claude]
description = "Claude Code CLI"
command = "claude"
fork_command = 'claude "Read \$WT_HANDOFF_FILE and continue."'

[presets.shell]
description = "Interactive Login Shell"
command = ""
fork_command = ""
EOF

cat > "$DEMO_ROOT/data/state.json" <<EOF
{
  "version": 1,
  "nodes": [
    {
      "id": "wt_oauth01",
      "name": "oauth-pkce",
      "repo_name": "demo-api",
      "repo_path": "$DEMO_ROOT/repos/demo-api",
      "tag": "Feat",
      "thread_id": "th_oauth",
      "worktree_ref": "wt-api#t=1.10",
      "owner_id": "dm-wt_oauth01",
      "mount_dir": "$MNT_OAUTH/demo-api",
      "worktrees": [
        {
          "repo_name": "demo-api",
          "repo_path": "$DEMO_ROOT/repos/demo-api",
          "worktree_ref": "wt-api#t=1.10",
          "mount_dir": "$MNT_OAUTH/demo-api"
        },
        {
          "repo_name": "demo-web",
          "repo_path": "$DEMO_ROOT/repos/demo-web",
          "worktree_ref": "wt-web#t=1.10",
          "mount_dir": "$MNT_OAUTH/demo-web"
        }
      ],
      "tab_name": "demo-api/oauth-pkce",
      "preset": "agy",
      "source": "local",
      "auto_mount": true,
      "archived": false,
      "created_at": "2026-12-08T10:00:00Z",
      "updated_at": "2026-12-08T10:30:00Z"
    },
    {
      "id": "wt_pkcetst",
      "parent_id": "wt_oauth01",
      "name": "pkce-tests",
      "repo_name": "demo-api",
      "repo_path": "$DEMO_ROOT/repos/demo-api",
      "tag": "Feat",
      "thread_id": "th_pkce_tests",
      "worktree_ref": "wt-api#t=1.20",
      "owner_id": "dm-wt_pkcetst",
      "mount_dir": "$MNT_PKCE_TESTS/demo-api",
      "worktrees": [
        {
          "repo_name": "demo-api",
          "repo_path": "$DEMO_ROOT/repos/demo-api",
          "worktree_ref": "wt-api#t=1.20",
          "mount_dir": "$MNT_PKCE_TESTS/demo-api"
        },
        {
          "repo_name": "demo-web",
          "repo_path": "$DEMO_ROOT/repos/demo-web",
          "worktree_ref": "wt-web#t=1.20",
          "mount_dir": "$MNT_PKCE_TESTS/demo-web"
        }
      ],
      "tab_name": "demo-api/pkce-tests",
      "preset": "claude",
      "source": "local",
      "auto_mount": true,
      "archived": false,
      "created_at": "2026-12-08T10:15:00Z",
      "updated_at": "2026-12-08T10:28:00Z"
    },
    {
      "id": "wt_refresh",
      "parent_id": "wt_oauth01",
      "name": "token-refresh",
      "repo_name": "demo-api",
      "repo_path": "$DEMO_ROOT/repos/demo-api",
      "tag": "Feat",
      "thread_id": "th_refresh",
      "worktree_ref": "wt-api#t=1.25",
      "owner_id": "dm-wt_refresh",
      "worktrees": [
        {
          "repo_name": "demo-api",
          "repo_path": "$DEMO_ROOT/repos/demo-api",
          "worktree_ref": "wt-api#t=1.25"
        }
      ],
      "preset": "agy",
      "source": "local",
      "auto_mount": false,
      "archived": false,
      "created_at": "2026-12-08T10:10:00Z",
      "updated_at": "2026-12-08T10:12:00Z"
    },
    {
      "id": "wt_billing",
      "name": "billing-webhooks",
      "repo_name": "demo-api",
      "repo_path": "$DEMO_ROOT/repos/demo-api",
      "tag": "Feat",
      "thread_id": "th_billing",
      "worktree_ref": "wt-api#t=1.30",
      "owner_id": "dm-wt_billing",
      "mount_dir": "$MNT_BILLING/demo-api",
      "worktrees": [
        {
          "repo_name": "demo-api",
          "repo_path": "$DEMO_ROOT/repos/demo-api",
          "worktree_ref": "wt-api#t=1.30",
          "mount_dir": "$MNT_BILLING/demo-api"
        }
      ],
      "tab_name": "demo-api/billing-webhooks",
      "preset": "claude",
      "source": "local",
      "auto_mount": true,
      "archived": false,
      "created_at": "2026-12-08T09:40:00Z",
      "updated_at": "2026-12-08T10:20:00Z"
    },
    {
      "id": "wt_cache01",
      "name": "edge-cache",
      "repo_name": "demo-sdk",
      "repo_path": "$DEMO_ROOT/repos/demo-sdk",
      "tag": "Perf",
      "thread_id": "th_cache",
      "worktree_ref": "wt-sdk#t=1.10",
      "owner_id": "dm-wt_cache01",
      "mount_dir": "$MNT_CACHE/demo-sdk",
      "worktrees": [
        {
          "repo_name": "demo-sdk",
          "repo_path": "$DEMO_ROOT/repos/demo-sdk",
          "worktree_ref": "wt-sdk#t=1.10",
          "mount_dir": "$MNT_CACHE/demo-sdk"
        }
      ],
      "tab_name": "demo-sdk/edge-cache",
      "preset": "agy",
      "source": "local",
      "auto_mount": true,
      "archived": false,
      "created_at": "2026-12-08T09:00:00Z",
      "updated_at": "2026-12-08T10:15:00Z"
    }
  ]
}
EOF

export DELTA_MUX_CONFIG="$DEMO_ROOT/config.toml"
export DELTA_MUX_DATA_DIR="$DEMO_ROOT/data"
export DELTA_BIN="$FAKE_DELTA"
export DELTA_MUX_THEME="dark"

# 5. Start the isolated daemon and wait for its PID file before polling via CLI
# so EnsureDaemon never races to spawn a second detached daemon.
"$DELTA_MUX_BIN" daemon >"$DEMO_ROOT/daemon.log" 2>&1 &
DAEMON_PID=$!

for _ in $(seq 1 40); do
  if [ -f "$DEMO_ROOT/data/daemon.pid" ]; then
    break
  fi
  sleep 0.05
done

READY=0
for _ in $(seq 1 60); do
  if OUT="$("$DELTA_MUX_BIN" ls --json 2>/dev/null)" && echo "$OUT" | grep -q '"mounted": true'; then
    if echo "$OUT" | grep -q '"name": "oauth-pkce"' && echo "$OUT" | grep -q '"name": "pkce-tests"'; then
      READY=1
      break
    fi
  fi
  sleep 0.15
done

if [ "$READY" -ne 1 ]; then
  echo "Demo daemon failed to mount worktrees in time. Log:" >&2
  cat "$DEMO_ROOT/daemon.log" >&2 || true
  exit 1
fi

if [ "$MODE" = "verify" ]; then
  echo "=== delta-mux ls ==="
  "$DELTA_MUX_BIN" ls
  echo "=== delta-mux diff pkce-tests ==="
  "$DELTA_MUX_BIN" diff pkce-tests
  exit 0
fi

# Interactive TUI mode (invoked inside VHS demo.tape).
"$DELTA_MUX_BIN" tui
