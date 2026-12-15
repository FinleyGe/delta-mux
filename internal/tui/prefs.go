package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/FinleyGe/delta-mux/internal/config"
	"github.com/FinleyGe/delta-mux/internal/store"
)

const maxRecentRepos = 10

type tuiPrefs struct {
	GroupMode       string   `json:"group_mode,omitempty"`
	RecentRepoPaths []string `json:"recent_repo_paths,omitempty"`
}

func (p *tuiPrefs) recordRecentRepo(repoPath string) {
	cleaned := strings.TrimSpace(repoPath)
	if cleaned == "" {
		return
	}
	cleaned = filepath.Clean(config.ExpandHome(cleaned))
	out := make([]string, 0, maxRecentRepos)
	out = append(out, cleaned)
	for _, existing := range p.RecentRepoPaths {
		ec := strings.TrimSpace(existing)
		if ec == "" {
			continue
		}
		ec = filepath.Clean(config.ExpandHome(ec))
		if ec == cleaned {
			continue
		}
		out = append(out, ec)
		if len(out) >= maxRecentRepos {
			break
		}
	}
	p.RecentRepoPaths = out
}

func loadTUIPrefs(dataDir string) tuiPrefs {
	if dataDir == "" {
		return tuiPrefs{}
	}
	raw, err := os.ReadFile(store.TUIPrefsPath(dataDir))
	if err != nil {
		return tuiPrefs{}
	}
	var prefs tuiPrefs
	if err := json.Unmarshal(raw, &prefs); err != nil {
		return tuiPrefs{}
	}
	return prefs
}

func saveTUIPrefs(dataDir string, prefs tuiPrefs) error {
	if dataDir == "" {
		return nil
	}
	path := store.TUIPrefsPath(dataDir)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create tui prefs dir: %w", err)
	}
	data, err := json.MarshalIndent(prefs, "", "  ")
	if err != nil {
		return fmt.Errorf("encode tui prefs: %w", err)
	}
	data = append(data, '\n')

	tmp, err := os.CreateTemp(dir, ".tui_prefs-*.json")
	if err != nil {
		return fmt.Errorf("create temp tui prefs: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("write temp tui prefs: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		cleanup()
		return fmt.Errorf("chmod temp tui prefs: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close temp tui prefs: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("rename temp tui prefs: %w", err)
	}
	return nil
}
