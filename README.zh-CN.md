# delta-mux

[English](README.md) | 简体中文

[![CI](https://github.com/FinleyGe/delta-mux/actions/workflows/ci.yml/badge.svg)](https://github.com/FinleyGe/delta-mux/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/FinleyGe/delta-mux)](https://github.com/FinleyGe/delta-mux/releases)
[![Go](https://img.shields.io/badge/Go-1.24%2B-00ADD8?logo=go&logoColor=white)](https://go.dev)

轻量级 **Bubbletea TUI + Zellij / Herdr / Herdr.app** [Delta](https://delta.dev) Worktree 管理器 —— 为在终端里并行运行多个 Coding Agent（`agy`、`claude`、`codex`、`omp` 或原生 shell）打造，支持独立时间线与多仓库联合开发。

![delta-mux demo](docs/demo.gif)

灵感来自 Delta 的侧边栏，并严格遵循一条原则：**侧边栏中的每一个条目，都是一个独立的 Delta Worktree 时间线**（`#t=<timeline>`），由后台守护进程托管本地挂载，并在专属的 **Zellij Tab**（默认）、**Herdr TUI Workspace**（`mux = "herdr"`）或 **Herdr.app Space**（`mux = "herdr-app"`）中原生运行你的 Agent 或 Shell。

## 核心特性

- **1 条目 = 1 独立 Delta Worktree**：无论是根工作区还是 Fork 出来的子任务（`delta thread fork --subthread`，绝不使用 `--shared-worktrees`），每个条目都拥有独立的时间线与本地挂载目录，并行开发互不串改。
- **零记忆成本的多项目（Multi-Repo）Worktree**：一个任务可以同时挂载多个仓库（创建时 `n` 多选，或随时按 `P` 动态挂载/卸载）。在 Tab 内直接 `cd <仓库名>` 即可秒切目录（Tab 级 `CDPATH`）；直接运行 `agy` / `claude` / `codex` / `omp` 会通过 shim 自动为其余挂载仓库注入 `--add-dir`（增删仓库实时生效）；也可以在 TUI 中按 `P` → `Enter` 直接在目标项目目录中打开分屏 Pane。
- **多会话 Agent 恢复（`agy`、`claude`、`codex`、`omp` + 自定义预设）**：在工作区 Tab 内再次直接运行 `agy` / `claude` / `codex` / `omp`，或在 TUI 中重新打开已关闭的 Tab / 按 `R`，均可从当前挂载工作区的历史对话列表中选择恢复或开启新对话。支持通过 `resume_policy`（`"ask"` / `"last"` / `"new"`）和 `[presets.<name>].resume_command` 自定义扩展。
- **类 Delta 分层可折叠侧边栏**：支持按 **Tag**（`Feat`、`Perf`、`Untagged`）或 **Repo** 分组（`g` 切换），支持分层级导航（`j/k` 同级移动，`h/l` 进入/返回父子层级）、实时多仓库 Git 变更状态以及模糊搜索（`/`）。
- **可配置的 Agent 预设与自动 Fork Handoff**：在 `~/.config/delta-mux/config.toml` 中自定义启动预设（`agy`、`claude`、`codex`、`omp`、`shell` 或任意脚本）及仓库级默认配置。Fork 子工作区时自动生成 `handoff.md`（包含父线程摘要、`git diff --stat` 与子任务提示词），并通过 `$WT_HANDOFF_FILE` 传递给 Agent。
- **合并前彩色 Diff 预览与冲突自动交接**：按 `d` 在 TUI 内直接预览 `delta worktree diff --merge` 彩色差异；按 `m` 合并回父工作区，若出现冲突会自动将现成的冲突解决提示词复制到剪贴板（`pbcopy`）并跳转到父工作区 Tab。
- **安全归档与卸载（绝不删历史）**：按 `a` 归档时自动关闭 Zellij Tab、优雅卸载挂载（发送 `SIGTERM` 确保本地变更先上传同步），并归档 Delta 线程（归档父线程时同步一并归档所有活跃子线程），完整保留历史记录，随时可用 `u` 恢复。

## 环境要求

- [Delta CLI](https://delta.dev)（`PATH` 中存在 `delta` 或 `/Applications/Delta.app/Contents/MacOS/delta`）
- 任一支持的终端复用器：
  - [Zellij](https://zellij.dev)（`brew install zellij`）—— 默认后端（`mux = "zellij"`）
  - [Herdr TUI](https://herdr.dev)（`brew install herdr`）—— 可选后端（`mux = "herdr"`，`1 worktree = 1 Herdr workspace`）
  - [Herdr.app](https://herdr.dev)（`herdr-app` + `herdr-core`）—— 可选后端（`mux = "herdr-app"`，`1 worktree = 1 Herdr.app space`）
- Go 1.24+（仅在通过 `go install` 或源码编译时需要）

## 安装

### Homebrew（macOS / Linux）

```bash
brew install FinleyGe/tap/delta-mux
delta-mux doctor
```

### GitHub Releases 预编译二进制

前往 [Releases](https://github.com/FinleyGe/delta-mux/releases) 页面下载对应平台的压缩包（macOS / Linux，`arm64` / `amd64`），解压并将 `delta-mux` 放入 `PATH`，运行 `delta-mux doctor` 检查环境。

### Go Install

```bash
go install github.com/FinleyGe/delta-mux/cmd/delta-mux@latest
delta-mux doctor
```

### 从源码编译

```bash
git clone https://github.com/FinleyGe/delta-mux.git
cd delta-mux
make install
delta-mux doctor
```

## 快速开始

```bash
# 启动或附着到 delta-mux 的 Zellij 会话（若已在 Zellij 内则直接打开 TUI）
delta-mux
```

### TUI 快捷键

| 快捷键 | 功能 |
| --- | --- |
| `j` / `k` / `↑` / `↓` | 按当前可见列表从上到下移动光标 |
| `h` / `l` / `←` / `→` | 折叠当前节点或返回父级 / 展开分组或 subthread（或进入子级） |
| `Space` | 折叠 / 展开当前分组或 subthread 父节点 |
| `Enter` | 聚焦/打开所选工作区的 Zellij Tab（Tab 已关闭且有历史会话时提示选择恢复） |
| `R` | 选择并恢复当前已挂载工作区的历史 Agent 会话（支持 `d` 隐藏单条、`C` 清空列表，不删原文件） |
| `n` | 新建根工作区（支持同时勾选多个仓库） |
| `f` | Fork 当前工作区为独立子工作区，并自动生成 `handoff.md` |
| `e` | 编辑工作区（标题 / 恢复自动标题、Tag 分组、启动预设、已挂载多仓库项目管理） |
| `d` | 预览合并 Diff（子工作区 → 父工作区）或本地 Git Diff（根工作区） |
| `m` | 将子工作区合并回父工作区（有冲突时自动复制冲突解决提示词） |
| `x` | 仅卸载本地挂载并关闭 Tab（不归档） |
| `a` | 归档并优雅卸载（同时归档活跃子线程）；在已归档工作区上按 `a` 直接恢复 |
| `o` | 在 Delta Desktop 中打开对应线程 |
| `g` | 切换分组方式（`Tag` ↔ `Repo`，自动记住上次选择） |
| `/` | 模糊过滤工作区 |
| `H` | 切换显示/隐藏已归档工作区 |
| `r` | 手动同步并刷新状态 |
| `s` / `,` | 打开设置弹窗（修改默认预设、启动命令与明暗主题） |
| `?` | 查看完整快捷键帮助 |
| `q` / `Esc` | 关闭 TUI |

### Zellij 集成与悬浮窗快捷键

`delta-mux` 会**保持你本地原生 `~/.config/zellij/config.kdl` 只读不动**，完整保留所有 Zellij 原生及自定义快捷键。在启动或附着会话时，`delta-mux` 会生成一份轻量运行时叠加配置（`~/.local/share/delta-mux/zellij.runtime.kdl`），仅注入悬浮 TUI 呼出热键：

- **默认快捷键**：`Ctrl + \`（在任意窗格一键呼出/收起 `delta-mux` 悬浮 TUI）。
- **自定义或关闭**：可在 `~/.config/delta-mux/config.toml` 中设置 `toggle_tui_key`（例如 `toggle_tui_key = "Ctrl Space"`，或设为 `""` 关闭自动注入）。
- **不重复注入**：若你已在原生 `config.kdl` 中手动绑定过 `delta-mux`，启动时会自动跳过注入。

你也可以随时在任意终端窗格中直接运行 `delta-mux` 打开工作区管理 TUI。

如果你在终端里运行 `agy`、`claude`、`codex`、`omp` 或各类编辑器，建议在自己的 `~/.config/zellij/config.kdl` 中将 Zellij 默认模式设为 **locked**，避免 Zellij 自身的 `Ctrl+p/o/b/t` 快捷键和 Agent/编辑器冲突（需要切 Tab、分屏或滚动时，随时按 Zellij 默认的 `Ctrl+g` 在 `locked` 和 `normal` 模式之间切换）：

```kdl
// 避免 Ctrl+p/o/b/t 与 Coding Agent（agy / claude / codex / omp）快捷键冲突
// 随时按 Zellij 默认的 Ctrl+g 在 locked 与 normal 模式之间切换
// 注：delta-mux 启动时会自动注入悬浮窗呼出快捷键（默认 Ctrl \）
default_mode "locked"
```

也可以随时运行 `delta-mux doctor` 检查当前悬浮窗快捷键状态以及 Zellij 配置是否已开启 `default_mode "locked"`。

### Herdr 后端（可选：`herdr` 终端版与 `herdr-app` 桌面版）

如需将后端切换为 **Herdr TUI**（`herdr`）或 **Herdr 桌面版**（`Herdr.app` / `herdr-app`），在 `~/.config/delta-mux/config.toml` 中配置 `mux` 即可：

```toml
# 选项 1：终端版 Herdr TUI（1 worktree = 1 Herdr workspace）
mux = "herdr"
herdr_session = "delta-mux" # 或设为 "default" 以使用 Herdr 默认会话
toggle_tui_key = "Ctrl \\"  # 自动转换为 Herdr 弹窗快捷键 "ctrl+backslash"

# 选项 2：桌面版 Herdr.app（1 worktree = 1 Herdr.app space）
# mux = "herdr-app"
# herdr_app_home = "~/.config/herdr-app" # 可选，覆盖 HERDR_APP_HOME
```

- **Herdr TUI（`mux = "herdr"`）**：通过 Herdr 本地 Unix Socket NDJSON API 将每个 Delta 工作区映射为独立 Workspace；保持原生 `~/.config/herdr/config.toml` 只读不动，启动时经 `HERDR_CONFIG_PATH` 自动注入原生模态 `popup` 呼出快捷键。
- **Herdr.app（`mux = "herdr-app"`）**：通过 `herdr-app.sock` 驱动已打开的 Herdr 桌面窗口（`space.new` / `space.select` / `space.rename` / `space.close` / `terminal.open`），不修改 `~/.config/herdr-app/keys.json`（运行 `delta-mux doctor` 可获取可直接粘贴的全局快捷键片段）。
- **热切换后端**：修改 `config.toml` 中的 `mux`、`herdr_session` 或 `herdr_app_home` 会由守护进程自动热更新，无需重启或卸载已有的 Delta 挂载。

## 常用 CLI 命令

```bash
delta-mux                                                     # 启动/附着 Zellij 会话（会话内则直接打开 TUI）
delta-mux new --repo ~/code/my-api --repo ~/code/my-web --name oauth-pkce --tag Feat
delta-mux fork oauth-pkce --name pkce-tests --prompt "补充 RFC 7636 边界测试"
delta-mux attach oauth-pkce --repo ~/code/my-sdk              # 向已有工作区动态挂载额外仓库
delta-mux detach oauth-pkce my-sdk                            # 卸载非主仓库
delta-mux ls [--all] [--json]                                 # 查看所有工作区与挂载状态
delta-mux diff pkce-tests                                     # 预览合并或本地 Diff
delta-mux merge pkce-tests                                    # 合并子工作区到父工作区
delta-mux unmount oauth-pkce                                  # 停止挂载并关闭 Tab（保持 Delta 线程活跃）
delta-mux archive oauth-pkce                                  # 优雅卸载并归档线程（含子线程）
delta-mux unarchive oauth-pkce                                # 恢复已归档工作区并重新挂载
delta-mux open oauth-pkce                                     # 在 Delta Desktop 中打开线程
delta-mux rename oauth-pkce "OAuth PKCE Flow"                 # 重命名工作区并同步 Delta thread 标题（支持 --auto 恢复自动）
delta-mux adopt <thread-id> [--name <name>] [--tag <tag>]     # 接管已有的 Delta 线程
delta-mux resume oauth-pkce [--session <id>] [--agent <name>] # 恢复当前挂载工作区的历史会话
delta-mux session list oauth-pkce [--agent agy] [--json]      # 查看当前挂载工作区的可恢复会话列表
delta-mux completion <zsh|bash|fish>                          # 生成 Shell 命令行补全脚本
delta-mux doctor                                              # 检查 delta、zellij、配置与守护进程状态
```

### 命令行补全（Shell Completion）

`delta-mux` 内置 `zsh`、`bash` 和 `fish` 动态命令行补全，直接读取本地状态即可 Tab 补全子命令、参数选项、Worktree ID（`merge`、`diff`、`fork`、`attach`、`detach`、`unmount`、`archive`、`unarchive`、`open`、`resume`、`session` 等命令会附带名称、父节点、仓库与 Tag 说明）、已挂载仓库名、Agent 名称、已记录会话 ID、启动预设与 Tag：

```bash
# zsh（添加到 ~/.zshrc）
source <(delta-mux completion zsh)

# bash（添加到 ~/.bashrc 或 ~/.bash_profile）
source <(delta-mux completion bash)

# fish（写入补全目录即可生效）
delta-mux completion fish > ~/.config/fish/completions/delta-mux.fish
```

## 配置（`~/.config/delta-mux/config.toml`）

在 TUI 中按 `s`（或 `,`）可直接修改默认预设、各预设启动命令及主题；也可以通过 `delta-mux config show` / `delta-mux config edit` / `delta-mux config init` 管理：

```toml
mux = "zellij" # "zellij" | "herdr" | "herdr-app"
zellij_session = "delta-mux"
# herdr_session = "delta-mux" # 当 mux = "herdr" 时生效（设为 "default" 可连接 Herdr 默认会话）
# herdr_app_home = "~/.config/herdr-app" # 当 mux = "herdr-app" 时的可选目录覆盖
toggle_tui_key = "Ctrl \\" # Zellij 悬浮窗 / Herdr 弹窗快捷键（设为空 "" 可关闭自动注入）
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

# 所有 TUI 快捷键均可自定义（运行 `delta-mux config show` 查看全部键位）：
[keybindings]
focus = ["enter"]
resume = ["R"]
unmount = ["x"]
settings = ["s", ","]
help = ["?"]
```

## 环境变量与 `agy-delta` 协同

每个启动的工作区 Tab 都会自动注入以下环境变量（同时显式清理 `DELTA_CURRENT_THREAD_ID`、`DELTA_CLI_INTEGRATION`、`DELTA_THREAD_TITLE` 避免污染）：

| 变量名 | 说明 |
| --- | --- |
| `WT_DIR` | 当前工作区的主仓库本地挂载目录 |
| `WT_DIRS` | 当前工作区所有已挂载仓库目录（冒号分隔） |
| `WT_EXTRA_DIRS` | 除主仓库外其余挂载仓库目录（冒号分隔） |
| `WT_REPOS` | 所有已挂载仓库名称（逗号分隔） |
| `WT_ADD_DIR_ARGS` | 其余挂载仓库对应的 `--add-dir '...'` 参数串 |
| `DELTA_MUX_DIRS_FILE` | 实时更新的挂载目录清单文件，供 Tab 内 `agy` / `claude` shim 动态读取 |
| `WT_THREAD_ID` | 当前工作区关联的 Delta 线程 ID |
| `WT_WORKTREE_REF` | Delta Worktree 引用（`<worktree>#t=<timeline>`） |
| `WT_REPO` | 主仓库显示名称 |
| `WT_NAME` | 工作区 / 线程显示名称 |
| `WT_TAG` | 侧边栏分组标签 |
| `WT_PARENT_THREAD_ID` | 父工作区 Delta 线程 ID（仅 Fork 子工作区） |
| `WT_PARENT_DIR` | 父工作区本地挂载目录（仅 Fork 子工作区） |
| `WT_HANDOFF_FILE` | 自动生成的 `handoff.md` 路径（仅 Fork 子工作区） |
| `DELTA_MUX_NODE_ID` | `delta-mux` 内部节点 ID |
| `DELTA_MUX_MANAGED_MOUNT` | 固定为 `"1"` —— 标识当前 Tab 的 `delta thread mount` 已由 `delta-mux` 托管 |

### 与 `agy-delta` 的分工配合

`delta-mux` 与 `agy-delta` 拥有清晰的外层 / 内层边界：

- **`delta-mux`（外层）**：负责独立的 Worktree 时间线（`#t=<timeline>`）、常驻 `delta thread mount` 进程托管以及 Zellij Tab 调度。
- **`agy-delta`（内层）**：负责在运行中的 `agy` 会话内同步 Antigravity ↔ Delta 对话记录。

当在 `delta-mux` 的 Tab 中运行已安装 `agy-delta` 的 `agy` 时，`agy-delta` 会读取 `WT_THREAD_ID` 和 `DELTA_MUX_MANAGED_MOUNT=1`，直接附着到当前 Delta 线程并跳过重复挂载。

## 录制演示 GIF

仓库内已附带完全脱敏、隔离环境的 [VHS](https://github.com/charmbracelet/vhs) 录制脚本 [`demo/demo.tape`](demo/demo.tape)。脚本使用临时演示仓库（`demo-api`、`demo-web`、`demo-sdk`）和模拟的 `delta` CLI，绝不会触碰或暴露你的真实 Delta 线程与项目：

```bash
brew install vhs
make demo   # 自动渲染生成 docs/demo.gif
```