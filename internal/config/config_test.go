package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultAndLoadMissing(t *testing.T) {
	cfg, err := LoadFrom(filepath.Join(t.TempDir(), "nonexistent.toml"))
	if err != nil {
		t.Fatalf("LoadFrom missing returned error: %v", err)
	}
	if cfg.Mux != "zellij" {
		t.Fatalf("expected mux=zellij, got %q", cfg.Mux)
	}
	if cfg.DefaultPreset != "agy" {
		t.Fatalf("expected default_preset=agy, got %q", cfg.DefaultPreset)
	}
	if _, ok := cfg.Presets["agy"]; !ok {
		t.Fatal("expected agy preset")
	}
	if _, ok := cfg.Presets["claude"]; !ok {
		t.Fatal("expected claude preset")
	}
	if _, ok := cfg.Presets["shell"]; !ok {
		t.Fatal("expected shell preset")
	}
}

func TestLoadOverridesAndRepoPresetResolution(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	content := `
zellij_session = "work"
default_preset = "claude"

[[repos]]
path = "~/code/fastgpt"
default_preset = "custom"
default_tag = "Feat"

[presets.custom]
description = "Custom Agent"
command = "my-agent"
fork_command = "my-agent --handoff $WT_HANDOFF_FILE"
`
	if err := os.WriteFile(cfgPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadFrom(cfgPath)
	if err != nil {
		t.Fatalf("LoadFrom failed: %v", err)
	}
	if cfg.ZellijSession != "work" {
		t.Fatalf("expected session work, got %q", cfg.ZellijSession)
	}
	if len(cfg.Repos) != 1 || cfg.Repos[0].Name != "fastgpt" {
		t.Fatalf("unexpected repos: %+v", cfg.Repos)
	}

	home, _ := os.UserHomeDir()
	wantPath := filepath.Join(home, "code", "fastgpt")
	if cfg.Repos[0].Path != wantPath {
		t.Fatalf("expected expanded repo path %q, got %q", wantPath, cfg.Repos[0].Path)
	}

	// Repo default overrides global default when explicit preset is empty.
	name, preset := cfg.ResolvePreset(wantPath, "")
	if name != "custom" || preset.Command != "my-agent" {
		t.Fatalf("expected custom preset, got %q %+v", name, preset)
	}

	// Explicit preset overrides repo default.
	name, _ = cfg.ResolvePreset(wantPath, "agy")
	if name != "agy" {
		t.Fatalf("expected explicit agy preset, got %q", name)
	}

	// Unknown repo falls back to global default_preset.
	name, _ = cfg.ResolvePreset("/tmp/other", "")
	if name != "claude" {
		t.Fatalf("expected global claude preset, got %q", name)
	}
}

func TestWriteDefaultDoesNotClobber(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := WriteDefault(path, false); err != nil {
		t.Fatalf("WriteDefault failed: %v", err)
	}
	if _, err := LoadFrom(path); err != nil {
		t.Fatalf("default TOML failed to parse: %v", err)
	}
	if err := os.WriteFile(path, []byte(`zellij_session = "keep"`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteDefault(path, false); err != nil {
		t.Fatalf("second WriteDefault failed: %v", err)
	}
	cfg, err := LoadFrom(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ZellijSession != "keep" {
		t.Fatalf("expected existing file preserved, got %q", cfg.ZellijSession)
	}
}

func TestSaveAndLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg := DefaultConfig()
	cfg.DefaultPreset = "claude"
	cfg.Theme = "light"
	cfg.Presets["agy"] = PresetConfig{
		Description: "Antigravity Custom",
		Command:     "agy --fast",
		ForkCommand: `agy --fast -i "read $WT_HANDOFF_FILE"`,
	}
	cfg.Presets["shell"] = PresetConfig{
		Description: "Interactive Login Shell",
		Command:     "",
		ForkCommand: "",
	}
	cfg.Repos = []RepoConfig{
		{Name: "FastGPT", Path: "/Volumes/Code/FastGPT", DefaultTag: "Feat"},
	}

	if err := SaveTo(path, cfg); err != nil {
		t.Fatalf("SaveTo failed: %v", err)
	}
	loaded, err := LoadFrom(path)
	if err != nil {
		t.Fatalf("LoadFrom failed: %v", err)
	}
	if loaded.DefaultPreset != "claude" {
		t.Fatalf("expected default_preset=claude, got %q", loaded.DefaultPreset)
	}
	if loaded.Theme != "light" {
		t.Fatalf("expected theme=light, got %q", loaded.Theme)
	}
	if loaded.Presets["agy"].Command != "agy --fast" {
		t.Fatalf("expected custom agy command, got %q", loaded.Presets["agy"].Command)
	}
	if loaded.Presets["shell"].Command != "" {
		t.Fatalf("expected empty shell command, got %q", loaded.Presets["shell"].Command)
	}
	if len(loaded.Repos) != 1 || loaded.Repos[0].Name != "FastGPT" {
		t.Fatalf("unexpected repos: %+v", loaded.Repos)
	}

	// Invalid theme must be rejected.
	bad := cfg
	bad.Theme = "neon"
	if err := SaveTo(path, bad); err == nil {
		t.Fatal("expected error for invalid theme")
	}
}

func TestKeybindingsMergeAndMatching(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	content := `
[keybindings]
unmount = ["X", "ctrl+u"]
help = ["?", "h"]
settings = [","]

[zellij_keybindings]
toggle_tui = ["Alt t"]
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFrom(path)
	if err != nil {
		t.Fatalf("LoadFrom failed: %v", err)
	}

	// Custom bindings override defaults.
	if !MatchKey("X", cfg.Keybindings.Unmount) || !MatchKey("ctrl+u", cfg.Keybindings.Unmount) || MatchKey("x", cfg.Keybindings.Unmount) {
		t.Fatalf("unexpected unmount bindings: %+v", cfg.Keybindings.Unmount)
	}
	if !MatchKey("?", cfg.Keybindings.Help) || !MatchKey("h", cfg.Keybindings.Help) {
		t.Fatalf("unexpected help bindings: %+v", cfg.Keybindings.Help)
	}
	// Unspecified bindings fall back to defaults.
	if !MatchKey(" ", cfg.Keybindings.ToggleGroup) || !MatchKey("n", cfg.Keybindings.New) || !MatchKey("H", cfg.Keybindings.ShowArchived) || !MatchKey("P", cfg.Keybindings.Projects) {
		t.Fatalf("expected default bindings preserved: %+v", cfg.Keybindings)
	}
	if MatchKey("h", cfg.Keybindings.ShowArchived) {
		t.Fatal("case sensitivity failed: lowercase 'h' should not match uppercase 'H'")
	}
	// Zellij keybindings override toggle_tui while keeping other defaults.
	if len(cfg.ZellijKeybindings.ToggleTUI) != 1 || cfg.ZellijKeybindings.ToggleTUI[0] != "Alt t" {
		t.Fatalf("unexpected zellij toggle_tui: %+v", cfg.ZellijKeybindings.ToggleTUI)
	}
	if len(cfg.ZellijKeybindings.PrevTab) != 1 || cfg.ZellijKeybindings.PrevTab[0] != "Alt [" {
		t.Fatalf("expected default zellij prev_tab preserved: %+v", cfg.ZellijKeybindings.PrevTab)
	}
	// Round-trip save preserves custom keybindings.
	if err := SaveTo(path, cfg); err != nil {
		t.Fatalf("SaveTo failed: %v", err)
	}
	reloaded, err := LoadFrom(path)
	if err != nil {
		t.Fatalf("reload failed: %v", err)
	}
	if !MatchKey("ctrl+u", reloaded.Keybindings.Unmount) || reloaded.ZellijKeybindings.ToggleTUI[0] != "Alt t" {
		t.Fatalf("round-trip lost custom keybindings: %+v %+v", reloaded.Keybindings, reloaded.ZellijKeybindings)
	}
}
