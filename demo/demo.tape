# VHS tape script to render a clean, sanitized delta-mux terminal demo.
# Run via `make demo` (requires `vhs`: `brew install vhs`).

Output docs/demo.gif

Require bash

Set Shell "bash"
Set FontSize 15
Set Width 1280
Set Height 760
Set Padding 16
Set Framerate 30
Set Theme "Catppuccin Mocha"
Set WindowBar Colorful
Set BorderRadius 10
Set TypingSpeed 65ms

# Boot the isolated demo daemon + TUI off-camera (uses fake-delta + temp demo repos).
Hide
Type "./demo/setup-demo.sh --tui"
Enter
Sleep 2.5s
Show

# 1. Inspect multi-project root worktree (demo-api + demo-web) and live git status.
Sleep 2.2s

# 2. Open Manage Projects modal (attach/detach repos or open a project pane).
Type "P"
Sleep 2.2s
Escape
Sleep 800ms

# 3. Hierarchical navigation: drill down into child worktree `pkce-tests`.
Type "l"
Sleep 1.4s

# 4. Preview colored merge diff (`pkce-tests` -> `oauth-pkce`) with conflict indicator.
Type "d"
Sleep 2s
Type "j"
Sleep 350ms
Type "j"
Sleep 350ms
Type "j"
Sleep 1.2s
Escape
Sleep 800ms

# 5. Navigate sibling child (`token-refresh`) and step back up to parent (`oauth-pkce`).
Type "j"
Sleep 1.1s
Type "h"
Sleep 1.1s

# 6. Toggle grouping between Tag and Repo views.
Type "g"
Sleep 1.5s
Type "g"
Sleep 1s

# 7. Show New Root Worktree modal with multi-repo selection.
Type "n"
Sleep 2s
Escape
Sleep 700ms

# Exit cleanly off-camera so setup-demo.sh cleans up daemon & temp dir.
Hide
Type "q"
Sleep 500ms
