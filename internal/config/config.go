package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// RepoConfig describes a known repository and its optional per-repo defaults.
type RepoConfig struct {
	Name          string            `toml:"name" json:"name"`
	Path          string            `toml:"path" json:"path"`
	DefaultPreset string            `toml:"default_preset,omitempty" json:"default_preset,omitempty"`
	DefaultTag    string            `toml:"default_tag,omitempty" json:"default_tag,omitempty"`
	SetupCommand  string            `toml:"setup_command,omitempty" json:"setup_command,omitempty"`
	Env           map[string]string `toml:"env,omitempty" json:"env,omitempty"`
}

// PresetConfig defines an agent or shell startup script for worktree tabs.
type PresetConfig struct {
	Description string            `toml:"description,omitempty" json:"description,omitempty"`
	Command     string            `toml:"command,omitempty" json:"command,omitempty"`
	ForkCommand string            `toml:"fork_command,omitempty" json:"fork_command,omitempty"`
	Env         map[string]string `toml:"env,omitempty" json:"env,omitempty"`
}

// KeybindingsConfig defines customizable TUI main-view shortcuts.
// Each field accepts one or more key names (e.g. ["s", ","], ["space", "left", "right"], ["ctrl+r"]).
type KeybindingsConfig struct {
	Focus        []string `toml:"focus" json:"focus"`
	New          []string `toml:"new" json:"new"`
	Fork         []string `toml:"fork" json:"fork"`
	Diff         []string `toml:"diff" json:"diff"`
	Merge        []string `toml:"merge" json:"merge"`
	Unmount      []string `toml:"unmount" json:"unmount"`
	Archive      []string `toml:"archive" json:"archive"`
	Unarchive    []string `toml:"unarchive" json:"unarchive"`
	OpenDelta    []string `toml:"open_delta" json:"open_delta"`
	Tag          []string `toml:"tag" json:"tag"`
	Preset       []string `toml:"preset" json:"preset"`
	Projects     []string `toml:"projects" json:"projects"`
	Group        []string `toml:"group" json:"group"`
	Filter       []string `toml:"filter" json:"filter"`
	ShowArchived []string `toml:"show_archived" json:"show_archived"`
	Refresh      []string `toml:"refresh" json:"refresh"`
	Settings     []string `toml:"settings" json:"settings"`
	Help         []string `toml:"help" json:"help"`
	Up           []string `toml:"up" json:"up"`
	Down         []string `toml:"down" json:"down"`
	Left         []string `toml:"left" json:"left"`
	Right        []string `toml:"right" json:"right"`
	ToggleGroup  []string `toml:"toggle_group" json:"toggle_group"`
	Quit         []string `toml:"quit" json:"quit"`
}

// ZellijKeybindingsConfig defines customizable global Zellij shortcuts rendered into zellij.kdl.
// Uses Zellij key syntax such as "Alt w", "Ctrl \\", "Alt [", "Alt ]", "Alt g".
type ZellijKeybindingsConfig struct {
	ToggleTUI  []string `toml:"toggle_tui" json:"toggle_tui"`
	PrevTab    []string `toml:"prev_tab" json:"prev_tab"`
	NextTab    []string `toml:"next_tab" json:"next_tab"`
	UnlockMode []string `toml:"unlock_mode" json:"unlock_mode"`
}

// DefaultKeybindings returns the built-in TUI keybindings.
func DefaultKeybindings() KeybindingsConfig {
	return KeybindingsConfig{
		Focus:        []string{"enter"},
		New:          []string{"n"},
		Fork:         []string{"f"},
		Diff:         []string{"d"},
		Merge:        []string{"m"},
		Unmount:      []string{"x"},
		Archive:      []string{"a"},
		Unarchive:    []string{"u"},
		OpenDelta:    []string{"o"},
		Tag:          []string{"t"},
		Preset:       []string{"p"},
		Projects:     []string{"P"},
		Group:        []string{"g"},
		Filter:       []string{"/"},
		ShowArchived: []string{"H"},
		Refresh:      []string{"r"},
		Settings:     []string{"s", ","},
		Help:         []string{"?"},
		Up:           []string{"k", "up"},
		Down:         []string{"j", "down"},
		Left:         []string{"h", "left"},
		Right:        []string{"l", "right"},
		ToggleGroup:  []string{"space"},
		Quit:         []string{"q", "esc"},
	}
}

// DefaultZellijKeybindings returns the built-in Zellij global keybindings.
func DefaultZellijKeybindings() ZellijKeybindingsConfig {
	return ZellijKeybindingsConfig{
		ToggleTUI:  []string{"Alt w", `Ctrl \`},
		PrevTab:    []string{"Alt ["},
		NextTab:    []string{"Alt ]"},
		UnlockMode: []string{"Alt g"},
	}
}

func mergeKeySlice(base, override []string) []string {
	cleaned := make([]string, 0, len(override))
	for _, k := range override {
		if k == " " {
			cleaned = append(cleaned, "space")
			continue
		}
		if t := strings.TrimSpace(k); t != "" {
			cleaned = append(cleaned, t)
		}
	}
	if len(cleaned) > 0 {
		return cleaned
	}
	return append([]string(nil), base...)
}

// WithDefaults fills any empty keybinding entries with their defaults.
func (k KeybindingsConfig) WithDefaults() KeybindingsConfig {
	d := DefaultKeybindings()
	return KeybindingsConfig{
		Focus:        mergeKeySlice(d.Focus, k.Focus),
		New:          mergeKeySlice(d.New, k.New),
		Fork:         mergeKeySlice(d.Fork, k.Fork),
		Diff:         mergeKeySlice(d.Diff, k.Diff),
		Merge:        mergeKeySlice(d.Merge, k.Merge),
		Unmount:      mergeKeySlice(d.Unmount, k.Unmount),
		Archive:      mergeKeySlice(d.Archive, k.Archive),
		Unarchive:    mergeKeySlice(d.Unarchive, k.Unarchive),
		OpenDelta:    mergeKeySlice(d.OpenDelta, k.OpenDelta),
		Tag:          mergeKeySlice(d.Tag, k.Tag),
		Preset:       mergeKeySlice(d.Preset, k.Preset),
		Projects:     mergeKeySlice(d.Projects, k.Projects),
		Group:        mergeKeySlice(d.Group, k.Group),
		Filter:       mergeKeySlice(d.Filter, k.Filter),
		ShowArchived: mergeKeySlice(d.ShowArchived, k.ShowArchived),
		Refresh:      mergeKeySlice(d.Refresh, k.Refresh),
		Settings:     mergeKeySlice(d.Settings, k.Settings),
		Help:         mergeKeySlice(d.Help, k.Help),
		Up:           mergeKeySlice(d.Up, k.Up),
		Down:         mergeKeySlice(d.Down, k.Down),
		Left:         mergeKeySlice(d.Left, k.Left),
		Right:        mergeKeySlice(d.Right, k.Right),
		ToggleGroup:  mergeKeySlice(d.ToggleGroup, k.ToggleGroup),
		Quit:         mergeKeySlice(d.Quit, k.Quit),
	}
}

// WithDefaults fills any empty Zellij keybinding entries with their defaults.
func (z ZellijKeybindingsConfig) WithDefaults() ZellijKeybindingsConfig {
	d := DefaultZellijKeybindings()
	return ZellijKeybindingsConfig{
		ToggleTUI:  mergeKeySlice(d.ToggleTUI, z.ToggleTUI),
		PrevTab:    mergeKeySlice(d.PrevTab, z.PrevTab),
		NextTab:    mergeKeySlice(d.NextTab, z.NextTab),
		UnlockMode: mergeKeySlice(d.UnlockMode, z.UnlockMode),
	}
}

// NormalizeKey normalizes a configured key name to Bubbletea's KeyMsg.String() format.
// Special keys and modifiers are case-insensitive; single printable characters preserve case (e.g. "H" vs "h").
func NormalizeKey(k string) string {
	if k == " " {
		return " "
	}
	trimmed := strings.TrimSpace(k)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	switch lower {
	case "space":
		return " "
	case "return", "enter":
		return "enter"
	case "escape", "esc":
		return "esc"
	case "tab", "shift+tab", "up", "down", "left", "right", "backspace", "delete", "home", "end", "pgup", "pgdown":
		return lower
	}
	if strings.HasPrefix(lower, "ctrl+") || strings.HasPrefix(lower, "alt+") {
		return lower
	}
	return trimmed
}

// MatchKey reports whether Bubbletea keyMsg matches any configured key in bindings.
func MatchKey(keyMsg string, bindings []string) bool {
	normMsg := NormalizeKey(keyMsg)
	if normMsg == "" {
		return false
	}
	for _, b := range bindings {
		if NormalizeKey(b) == normMsg {
			return true
		}
	}
	return false
}

// FormatKeyLabel formats a key name for display in TUI footers and the help modal.
func FormatKeyLabel(k string) string {
	if k == " " {
		return "Space"
	}
	trimmed := strings.TrimSpace(k)
	if trimmed == "" {
		return ""
	}
	switch strings.ToLower(trimmed) {
	case "space":
		return "Space"
	case "enter", "return":
		return "Enter"
	case "esc", "escape":
		return "Esc"
	case "tab":
		return "Tab"
	case "shift+tab":
		return "Shift+Tab"
	case "up":
		return "↑"
	case "down":
		return "↓"
	case "left":
		return "←"
	case "right":
		return "→"
	default:
		return trimmed
	}
}

// FormatKeys joins formatted key labels with " / ".
func FormatKeys(keys []string) string {
	seen := make(map[string]bool, len(keys))
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		lbl := FormatKeyLabel(k)
		if lbl == "" || seen[lbl] {
			continue
		}
		seen[lbl] = true
		out = append(out, lbl)
	}
	return strings.Join(out, " / ")
}

// PrimaryKey returns the first formatted key label from keys.
func PrimaryKey(keys []string) string {
	for _, k := range keys {
		if lbl := FormatKeyLabel(k); lbl != "" {
			return lbl
		}
	}
	return ""
}

// Config is the root configuration loaded from ~/.config/delta-mux/config.toml.
type Config struct {
	Mux               string                  `toml:"mux" json:"mux"`
	ZellijSession     string                  `toml:"zellij_session" json:"zellij_session"`
	ZellijConfigPath  string                  `toml:"zellij_config_path" json:"zellij_config_path"`
	DefaultPreset     string                  `toml:"default_preset" json:"default_preset"`
	DefaultVisibility string                  `toml:"default_visibility" json:"default_visibility"`
	Organization      string                  `toml:"organization,omitempty" json:"organization,omitempty"`
	Theme             string                  `toml:"theme,omitempty" json:"theme,omitempty"` // "auto", "light", or "dark"
	Repos             []RepoConfig            `toml:"repos" json:"repos"`
	Presets           map[string]PresetConfig `toml:"presets" json:"presets"`
	Keybindings       KeybindingsConfig       `toml:"keybindings" json:"keybindings"`
	ZellijKeybindings ZellijKeybindingsConfig `toml:"zellij_keybindings" json:"zellij_keybindings"`
}

// ConfigPath returns the active config.toml path.
func ConfigPath() string {
	if p := strings.TrimSpace(os.Getenv("DELTA_MUX_CONFIG")); p != "" {
		return ExpandHome(p)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "delta-mux", "config.toml")
}

// DataDir returns the active state/runtime data directory.
func DataDir() string {
	if p := strings.TrimSpace(os.Getenv("DELTA_MUX_DATA_DIR")); p != "" {
		return ExpandHome(p)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "delta-mux")
}

// DefaultZellijConfigPath returns the dedicated Zellij KDL config path.
func DefaultZellijConfigPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "delta-mux", "zellij.kdl")
}

// ExpandHome expands a leading ~ or ~/ using the current user's home directory.
func ExpandHome(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err == nil && home != "" {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

// DefaultConfig returns sensible defaults for delta-mux.
func DefaultConfig() Config {
	return Config{
		Mux:               "zellij",
		ZellijSession:     "delta-mux",
		ZellijConfigPath:  DefaultZellijConfigPath(),
		DefaultPreset:     "agy",
		DefaultVisibility: "private",
		Repos:             []RepoConfig{},
		Presets: map[string]PresetConfig{
			"agy": {
				Description: "Antigravity CLI",
				Command:     "agy",
				ForkCommand: `agy -i "Please read $WT_HANDOFF_FILE and continue the subtask described there."`,
			},
			"claude": {
				Description: "Claude Code CLI",
				Command:     "claude",
				ForkCommand: `claude "Read $WT_HANDOFF_FILE and continue the subtask described there."`,
			},
			"shell": {
				Description: "Interactive Login Shell",
				Command:     "",
				ForkCommand: "",
			},
		},
		Keybindings:       DefaultKeybindings(),
		ZellijKeybindings: DefaultZellijKeybindings(),
	}
}

// Load reads ConfigPath() if it exists and merges it with DefaultConfig().
func Load() (Config, error) {
	return LoadFrom(ConfigPath())
}

// LoadFrom reads a TOML config file at path and merges it over DefaultConfig().
func LoadFrom(path string) (Config, error) {
	cfg := DefaultConfig()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, fmt.Errorf("read config %s: %w", path, err)
	}

	var fileCfg Config
	if _, err := toml.Decode(string(data), &fileCfg); err != nil {
		return cfg, fmt.Errorf("parse config %s: %w", path, err)
	}

	if strings.TrimSpace(fileCfg.Mux) != "" {
		cfg.Mux = strings.TrimSpace(fileCfg.Mux)
	}
	if strings.TrimSpace(fileCfg.ZellijSession) != "" {
		cfg.ZellijSession = strings.TrimSpace(fileCfg.ZellijSession)
	}
	if strings.TrimSpace(fileCfg.ZellijConfigPath) != "" {
		cfg.ZellijConfigPath = ExpandHome(fileCfg.ZellijConfigPath)
	}
	if strings.TrimSpace(fileCfg.DefaultPreset) != "" {
		cfg.DefaultPreset = strings.TrimSpace(fileCfg.DefaultPreset)
	}
	if strings.TrimSpace(fileCfg.DefaultVisibility) != "" {
		cfg.DefaultVisibility = strings.TrimSpace(fileCfg.DefaultVisibility)
	}
	if strings.TrimSpace(fileCfg.Organization) != "" {
		cfg.Organization = strings.TrimSpace(fileCfg.Organization)
	}
	if strings.TrimSpace(fileCfg.Theme) != "" {
		cfg.Theme = strings.ToLower(strings.TrimSpace(fileCfg.Theme))
	}
	if len(fileCfg.Repos) > 0 {
		cfg.Repos = make([]RepoConfig, 0, len(fileCfg.Repos))
		for _, r := range fileCfg.Repos {
			r.Path = ExpandHome(r.Path)
			if r.Name == "" && r.Path != "" {
				r.Name = filepath.Base(r.Path)
			}
			cfg.Repos = append(cfg.Repos, r)
		}
	}
	for name, preset := range fileCfg.Presets {
		cfg.Presets[name] = preset
	}
	cfg.Keybindings = fileCfg.Keybindings.WithDefaults()
	cfg.ZellijKeybindings = fileCfg.ZellijKeybindings.WithDefaults()
	return cfg, nil
}

// PresetNames returns sorted preset names with DefaultPreset first.
func (c Config) PresetNames() []string {
	names := make([]string, 0, len(c.Presets))
	for name := range c.Presets {
		names = append(names, name)
	}
	sort.Strings(names)
	if c.DefaultPreset != "" {
		for i, n := range names {
			if n == c.DefaultPreset && i > 0 {
				copy(names[1:i+1], names[0:i])
				names[0] = n
				break
			}
		}
	}
	return names
}

// RepoForPath returns the matching RepoConfig if path matches a configured repo.
func (c Config) RepoForPath(repoPath string) (RepoConfig, bool) {
	cleaned := filepath.Clean(ExpandHome(repoPath))
	for _, r := range c.Repos {
		if filepath.Clean(ExpandHome(r.Path)) == cleaned {
			return r, true
		}
	}
	return RepoConfig{}, false
}

// ResolvePreset determines the preset name and definition for a worktree.
// Precedence: explicit presetName -> repo DefaultPreset -> Config.DefaultPreset -> "shell".
func (c Config) ResolvePreset(repoPath, presetName string) (string, PresetConfig) {
	candidates := []string{strings.TrimSpace(presetName)}
	if rc, ok := c.RepoForPath(repoPath); ok && rc.DefaultPreset != "" {
		candidates = append(candidates, rc.DefaultPreset)
	}
	candidates = append(candidates, c.DefaultPreset, "shell")

	for _, name := range candidates {
		if name == "" {
			continue
		}
		if p, ok := c.Presets[name]; ok {
			return name, p
		}
	}
	return "shell", PresetConfig{Description: "Interactive Login Shell"}
}

// DefaultTOML returns a documented starter config.toml.
func DefaultTOML() string {
	return `# delta-mux configuration
mux = "zellij"
zellij_session = "delta-mux"
default_preset = "agy"
default_visibility = "private"

# Optional favorite repositories shown first in the New Worktree modal:
# [[repos]]
# name = "FastGPT"
# path = "/Volumes/Code/FastGPT"
# default_preset = "agy"
# default_tag = "Feat"
# setup_command = ""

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

# Customize TUI shortcuts (any entry accepts one or more keys, e.g. ["s", ","], ["ctrl+u"]):
[keybindings]
focus = ["enter"]
unmount = ["x"]
new = ["n"]
fork = ["f"]
diff = ["d"]
merge = ["m"]
archive = ["a"]
unarchive = ["u"]
open_delta = ["o"]
tag = ["t"]
preset = ["p"]
projects = ["P"]
group = ["g"]
filter = ["/"]
show_archived = ["H"]
refresh = ["r"]
settings = ["s", ","]
help = ["?"]
up = ["k", "up"]
down = ["j", "down"]
left = ["h", "left"]
right = ["l", "right"]
toggle_group = ["space"]
quit = ["q", "esc"]

# Customize global Zellij shortcuts (run 'delta-mux config sync-zellij' to apply to zellij.kdl):
[zellij_keybindings]
toggle_tui = ["Alt w", 'Ctrl \']
prev_tab = ["Alt ["]
next_tab = ["Alt ]"]
unlock_mode = ["Alt g"]
`
}

// WriteDefault writes the starter config.toml if missing (or when overwrite is true).
func WriteDefault(path string, overwrite bool) error {
	path = ExpandHome(path)
	if !overwrite {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	return os.WriteFile(path, []byte(DefaultTOML()), 0o644)
}

// Save atomically persists cfg to ConfigPath().
func Save(cfg Config) error {
	return SaveTo(ConfigPath(), cfg)
}

// SaveTo validates and atomically persists cfg to the given TOML path.
func SaveTo(path string, cfg Config) error {
	path = ExpandHome(path)
	cfg.Mux = strings.TrimSpace(cfg.Mux)
	if cfg.Mux == "" {
		cfg.Mux = "zellij"
	}
	cfg.ZellijSession = strings.TrimSpace(cfg.ZellijSession)
	if cfg.ZellijSession == "" {
		cfg.ZellijSession = "delta-mux"
	}
	cfg.ZellijConfigPath = strings.TrimSpace(cfg.ZellijConfigPath)
	if cfg.ZellijConfigPath == "" {
		cfg.ZellijConfigPath = DefaultZellijConfigPath()
	}
	cfg.DefaultVisibility = strings.TrimSpace(cfg.DefaultVisibility)
	if cfg.DefaultVisibility == "" {
		cfg.DefaultVisibility = "private"
	}
	cfg.Organization = strings.TrimSpace(cfg.Organization)
	cfg.Theme = strings.ToLower(strings.TrimSpace(cfg.Theme))
	switch cfg.Theme {
	case "", "auto", "light", "dark":
	default:
		return fmt.Errorf("invalid theme %q (must be auto, light, or dark)", cfg.Theme)
	}
	if len(cfg.Presets) == 0 {
		cfg.Presets = DefaultConfig().Presets
	}
	cfg.DefaultPreset = strings.TrimSpace(cfg.DefaultPreset)
	if cfg.DefaultPreset == "" {
		if _, ok := cfg.Presets["agy"]; ok {
			cfg.DefaultPreset = "agy"
		} else {
			names := cfg.PresetNames()
			if len(names) > 0 {
				cfg.DefaultPreset = names[0]
			}
		}
	}
	if _, ok := cfg.Presets[cfg.DefaultPreset]; !ok {
		return fmt.Errorf("default_preset %q does not exist in presets", cfg.DefaultPreset)
	}
	cfg.Keybindings = cfg.Keybindings.WithDefaults()
	cfg.ZellijKeybindings = cfg.ZellijKeybindings.WithDefaults()

	var buf bytes.Buffer
	buf.WriteString("# delta-mux configuration\n")
	if err := toml.NewEncoder(&buf).Encode(cfg); err != nil {
		return fmt.Errorf("encode config toml: %w", err)
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".config-*.toml")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		cleanup()
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		cleanup()
		return fmt.Errorf("chmod temp config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close temp config: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("rename temp config: %w", err)
	}
	return nil
}
