package config

import (
	"os"
	"path/filepath"
	"strings"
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
	if _, ok := cfg.Presets["codex"]; !ok {
		t.Fatal("expected codex preset")
	}
	if _, ok := cfg.Presets["omp"]; !ok {
		t.Fatal("expected omp preset")
	}
	if _, ok := cfg.Presets["shell"]; !ok {
		t.Fatal("expected shell preset")
	}
	if cfg.EffectiveResumePolicy() != "ask" {
		t.Fatalf("expected default resume_policy=ask, got %q", cfg.EffectiveResumePolicy())
	}
	if cfg.Presets["agy"].ResumeCommand == "" || cfg.Presets["claude"].ResumeCommand == "" || cfg.Presets["codex"].ResumeCommand == "" || cfg.Presets["omp"].ResumeCommand == "" {
		t.Fatalf("expected built-in resume commands, got %+v", cfg.Presets)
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
zellij_config_path = "~/.config/delta-mux/zellij.kdl"

[keybindings]
unmount = ["X", "ctrl+u"]
rename = ["E"]
tag = ["t"]
preset = ["p"]
projects = ["P"]
unarchive = ["u"]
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

	// Custom bindings override defaults, and legacy rename migrates to edit.
	if !MatchKey("X", cfg.Keybindings.Unmount) || !MatchKey("ctrl+u", cfg.Keybindings.Unmount) || MatchKey("x", cfg.Keybindings.Unmount) {
		t.Fatalf("unexpected unmount bindings: %+v", cfg.Keybindings.Unmount)
	}
	if !MatchKey("E", cfg.Keybindings.Edit) || MatchKey("e", cfg.Keybindings.Edit) {
		t.Fatalf("expected legacy rename=['E'] to migrate into Edit, got %+v", cfg.Keybindings.Edit)
	}
	if !MatchKey("?", cfg.Keybindings.Help) || !MatchKey("h", cfg.Keybindings.Help) {
		t.Fatalf("unexpected help bindings: %+v", cfg.Keybindings.Help)
	}
	// Unspecified bindings fall back to defaults.
	if !MatchKey(" ", cfg.Keybindings.ToggleGroup) || !MatchKey("n", cfg.Keybindings.New) || !MatchKey("H", cfg.Keybindings.ShowArchived) || !MatchKey("a", cfg.Keybindings.Archive) {
		t.Fatalf("expected default bindings preserved: %+v", cfg.Keybindings)
	}
	if MatchKey("h", cfg.Keybindings.ShowArchived) {
		t.Fatal("case sensitivity failed: lowercase 'h' should not match uppercase 'H'")
	}
	// Round-trip save preserves custom keybindings and drops removed/legacy config fields.
	if err := SaveTo(path, cfg); err != nil {
		t.Fatalf("SaveTo failed: %v", err)
	}
	rawSaved, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved config failed: %v", err)
	}
	savedStr := string(rawSaved)
	for _, legacyKey := range []string{"zellij_keybindings", "zellij_config_path", "\n  unarchive =", "\n  tag =", "\n  rename =", "\n  preset =", "\n  projects ="} {
		if strings.Contains(savedStr, legacyKey) {
			t.Fatalf("expected legacy field %q to be omitted on save, got:\n%s", legacyKey, savedStr)
		}
	}
	if !strings.Contains(savedStr, `edit = ["E"]`) {
		t.Fatalf("expected migrated edit binding in saved config, got:\n%s", savedStr)
	}
	reloaded, err := LoadFrom(path)
	if err != nil {
		t.Fatalf("reload failed: %v", err)
	}
	if !MatchKey("ctrl+u", reloaded.Keybindings.Unmount) {
		t.Fatalf("round-trip lost custom keybindings: %+v", reloaded.Keybindings)
	}
}

func TestResumeConfigMigrationAndResolution(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	// Legacy config defining [presets.agy] without resume_command.
	legacy := `
resume_policy = "last"

[presets.agy]
description = "Antigravity CLI"
command = "agy --fast"

[presets.omp]
description = "Oh My Pi CLI"
command = "omp --model opus"

[presets.myagent]
description = "Custom Agent"
command = "myagent"
resume_command = "myagent --continue-id $WT_SESSION_ID"
`
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFrom(path)
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if cfg.EffectiveResumePolicy() != "last" {
		t.Fatalf("expected resume_policy=last, got %q", cfg.EffectiveResumePolicy())
	}
	// Built-in agy and omp resume_command should be inherited when omitted in legacy config.
	if cfg.Presets["agy"].ResumeCommand != "agy -r $WT_SESSION_ID" {
		t.Fatalf("expected inherited agy resume_command, got %q", cfg.Presets["agy"].ResumeCommand)
	}
	if cfg.Presets["omp"].ResumeCommand != "omp -r $WT_SESSION_ID" {
		t.Fatalf("expected inherited omp resume_command, got %q", cfg.Presets["omp"].ResumeCommand)
	}
	if !MatchKey("R", cfg.Keybindings.Resume) {
		t.Fatalf("expected default resume keybinding R, got %+v", cfg.Keybindings.Resume)
	}

	gotAgy, err := cfg.ResolveResumeCommand("agy", "agy", "abc-123")
	if err != nil || gotAgy != "agy -r 'abc-123'" {
		t.Fatalf("ResolveResumeCommand agy = (%q, %v)", gotAgy, err)
	}
	gotCodex, err := cfg.ResolveResumeCommand("codex", "shell", "01a0-xyz")
	if err != nil || gotCodex != "codex resume '01a0-xyz'" {
		t.Fatalf("ResolveResumeCommand codex = (%q, %v)", gotCodex, err)
	}
	gotOmp, err := cfg.ResolveResumeCommand("omp", "shell", "01a2-xyz")
	if err != nil || gotOmp != "omp -r '01a2-xyz'" {
		t.Fatalf("ResolveResumeCommand omp = (%q, %v)", gotOmp, err)
	}
	gotCustom, err := cfg.ResolveResumeCommand("myagent", "myagent", "sess-99")
	if err != nil || gotCustom != "myagent --continue-id 'sess-99'" {
		t.Fatalf("ResolveResumeCommand custom = (%q, %v)", gotCustom, err)
	}
	if _, err := cfg.ResolveResumeCommand("unknown-agent", "shell", "sess-1"); err == nil {
		t.Fatal("expected error for unknown agent without resume_command")
	}

	bad := cfg
	bad.ResumePolicy = "invalid"
	if err := SaveTo(path, bad); err == nil {
		t.Fatal("expected error saving invalid resume_policy")
	}
}

func TestToggleTUIKeyDefaultsAndDisableRoundTrip(t *testing.T) {
	// 1. Default value is Ctrl \.
	def := DefaultConfig()
	if def.ToggleTUIKey != `Ctrl \` || def.EffectiveToggleTUIKey() != `Ctrl \` {
		t.Fatalf("expected default ToggleTUIKey=%q, got %q", `Ctrl \`, def.ToggleTUIKey)
	}

	// DefaultTOML parses cleanly and preserves Ctrl \.
	defPath := filepath.Join(t.TempDir(), "default.toml")
	if err := WriteDefault(defPath, true); err != nil {
		t.Fatalf("WriteDefault failed: %v", err)
	}
	loadedDef, err := LoadFrom(defPath)
	if err != nil {
		t.Fatalf("LoadFrom default.toml failed: %v", err)
	}
	if loadedDef.EffectiveToggleTUIKey() != `Ctrl \` {
		t.Fatalf("DefaultTOML toggle_tui_key = %q, want %q", loadedDef.EffectiveToggleTUIKey(), `Ctrl \`)
	}

	// 2. Legacy config.toml without toggle_tui_key inherits default.
	legacyPath := filepath.Join(t.TempDir(), "legacy.toml")
	if err := os.WriteFile(legacyPath, []byte("default_preset = \"agy\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	legacyCfg, err := LoadFrom(legacyPath)
	if err != nil {
		t.Fatalf("LoadFrom legacy failed: %v", err)
	}
	if legacyCfg.EffectiveToggleTUIKey() != `Ctrl \` {
		t.Fatalf("legacy config should inherit default toggle_tui_key, got %q", legacyCfg.EffectiveToggleTUIKey())
	}

	// 3. Explicit toggle_tui_key = "" disables auto-injection and survives SaveTo + LoadFrom round-trip.
	disabledPath := filepath.Join(t.TempDir(), "disabled.toml")
	if err := os.WriteFile(disabledPath, []byte("toggle_tui_key = \"\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	disabledCfg, err := LoadFrom(disabledPath)
	if err != nil {
		t.Fatalf("LoadFrom disabled failed: %v", err)
	}
	if disabledCfg.EffectiveToggleTUIKey() != "" {
		t.Fatalf("expected disabled toggle_tui_key == \"\", got %q", disabledCfg.EffectiveToggleTUIKey())
	}
	if err := SaveTo(disabledPath, disabledCfg); err != nil {
		t.Fatalf("SaveTo disabled failed: %v", err)
	}
	reloadedDisabled, err := LoadFrom(disabledPath)
	if err != nil {
		t.Fatalf("reload disabled failed: %v", err)
	}
	if reloadedDisabled.EffectiveToggleTUIKey() != "" {
		t.Fatalf("disabled toggle_tui_key must survive SaveTo round-trip, got %q", reloadedDisabled.EffectiveToggleTUIKey())
	}

	// 4. "off", "none", "disabled" resolve to "".
	for _, alias := range []string{"off", "NONE", " Disabled "} {
		c := DefaultConfig()
		c.ToggleTUIKey = alias
		if c.EffectiveToggleTUIKey() != "" {
			t.Fatalf("expected alias %q to resolve to empty, got %q", alias, c.EffectiveToggleTUIKey())
		}
	}

	// 5. Custom key round-trips cleanly.
	customPath := filepath.Join(t.TempDir(), "custom.toml")
	customCfg := DefaultConfig()
	customCfg.ToggleTUIKey = "Ctrl Space"
	if err := SaveTo(customPath, customCfg); err != nil {
		t.Fatalf("SaveTo custom failed: %v", err)
	}
	reloadedCustom, err := LoadFrom(customPath)
	if err != nil {
		t.Fatalf("LoadFrom custom failed: %v", err)
	}
	if reloadedCustom.EffectiveToggleTUIKey() != "Ctrl Space" {
		t.Fatalf("expected custom toggle_tui_key %q, got %q", "Ctrl Space", reloadedCustom.EffectiveToggleTUIKey())
	}

	// 6. Invalid key containing newline is rejected.
	bad := DefaultConfig()
	bad.ToggleTUIKey = "Ctrl a\nbind"
	if err := SaveTo(customPath, bad); err == nil {
		t.Fatal("expected error saving toggle_tui_key with newline")
	}
}

func TestMuxBackendAndHerdrSessionConfig(t *testing.T) {
	def := DefaultConfig()
	if def.EffectiveMux() != MuxZellij {
		t.Fatalf("expected default mux=zellij, got %q", def.EffectiveMux())
	}
	if def.EffectiveMuxSession() != "delta-mux" {
		t.Fatalf("expected default mux session=delta-mux, got %q", def.EffectiveMuxSession())
	}

	path := filepath.Join(t.TempDir(), "herdr.toml")
	content := `
mux = "Herdr"
herdr_session = "agents"
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFrom(path)
	if err != nil {
		t.Fatalf("LoadFrom herdr.toml failed: %v", err)
	}
	if cfg.EffectiveMux() != MuxHerdr {
		t.Fatalf("expected EffectiveMux=herdr, got %q", cfg.EffectiveMux())
	}
	if cfg.EffectiveHerdrSession() != "agents" || cfg.EffectiveMuxSession() != "agents" {
		t.Fatalf("expected herdr session=agents, got herdr=%q mux=%q", cfg.EffectiveHerdrSession(), cfg.EffectiveMuxSession())
	}

	if err := SaveTo(path, cfg); err != nil {
		t.Fatalf("SaveTo herdr config failed: %v", err)
	}
	reloaded, err := LoadFrom(path)
	if err != nil {
		t.Fatalf("reload herdr config failed: %v", err)
	}
	if reloaded.EffectiveMux() != MuxHerdr || reloaded.EffectiveHerdrSession() != "agents" {
		t.Fatalf("round-trip lost herdr settings: %+v", reloaded)
	}

	// herdr-app backend and herdr_app_home round-trip cleanly.
	appCfg := cfg
	appCfg.Mux = MuxHerdrApp
	appCfg.HerdrAppHome = "~/custom-herdr-app"
	if err := SaveTo(path, appCfg); err != nil {
		t.Fatalf("SaveTo herdr-app config failed: %v", err)
	}
	reloadedApp, err := LoadFrom(path)
	if err != nil {
		t.Fatalf("reload herdr-app config failed: %v", err)
	}
	home, _ := os.UserHomeDir()
	wantAppHome := filepath.Join(home, "custom-herdr-app")
	if reloadedApp.EffectiveMux() != MuxHerdrApp || reloadedApp.EffectiveHerdrAppHome() != wantAppHome || reloadedApp.EffectiveMuxSession() != wantAppHome {
		t.Fatalf("unexpected herdr-app config: %+v", reloadedApp)
	}

	bad := cfg
	bad.Mux = "screen"
	if err := SaveTo(path, bad); err == nil {
		t.Fatal("expected error saving invalid mux backend")
	}
}
