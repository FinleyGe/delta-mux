package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/FinleyGe/delta-mux/internal/config"
	"github.com/FinleyGe/delta-mux/internal/daemon"
)

type repoCandidateKind int

const (
	repoCandKnown repoCandidateKind = iota
	repoCandGitDir
	repoCandDir
)

type repoCandidate struct {
	Name string
	Path string
	Kind repoCandidateKind
	Repo *daemon.RepoSuggestion
}

type comboboxAction int

const (
	comboboxNone comboboxAction = iota
	comboboxMovePrev
	comboboxMoveNext
	comboboxSubmit
	comboboxCancel
)

type fsDirEntry struct {
	name  string
	path  string
	isGit bool
}

type repoCombobox struct {
	input      textinput.Model
	known      []daemon.RepoSuggestion
	pristine   bool
	open       bool
	candidates []repoCandidate
	cursor     int
	focused    bool
	maxVisible int

	cachedDir     string
	cachedEntries []fsDirEntry
}

func newRepoCombobox(repos []daemon.RepoSuggestion, placeholder string, width int, prefillFirst bool) repoCombobox {
	ti := textinput.New()
	ti.Placeholder = placeholder
	ti.CharLimit = 256
	ti.Width = width
	styleTextInput(&ti)

	cb := repoCombobox{
		input:      ti,
		known:      append([]daemon.RepoSuggestion(nil), repos...),
		maxVisible: 5,
	}
	if prefillFirst && len(repos) > 0 {
		cb.input.SetValue(repos[0].Path)
		cb.input.CursorEnd()
		cb.pristine = true
	}
	cb.refreshCandidates(false)
	return cb
}

func (c *repoCombobox) Value() string {
	return c.input.Value()
}

func (c *repoCombobox) CleanPath() string {
	v := strings.TrimSpace(c.input.Value())
	if v == "" {
		return ""
	}
	return filepath.Clean(config.ExpandHome(v))
}

func (c *repoCombobox) SetValue(v string) {
	c.input.SetValue(v)
	c.input.CursorEnd()
	c.pristine = false
	c.refreshCandidates(false)
}

func (c *repoCombobox) Focus() tea.Cmd {
	c.focused = true
	return c.input.Focus()
}

func (c *repoCombobox) Blur() {
	c.focused = false
	c.open = false
	c.input.Blur()
}

func (c *repoCombobox) IsOpen() bool {
	return c.open
}

func (c *repoCombobox) update(msg tea.KeyMsg) (comboboxAction, *daemon.RepoSuggestion, tea.Cmd) {
	key := msg.String()
	switch key {
	case "esc":
		if c.open {
			c.open = false
			return comboboxNone, nil, nil
		}
		return comboboxCancel, nil, nil

	case "up":
		if c.open && len(c.candidates) > 0 {
			if c.cursor > 0 {
				c.cursor--
				return comboboxNone, nil, nil
			}
			c.open = false
			return comboboxMovePrev, nil, nil
		}
		c.open = false
		return comboboxMovePrev, nil, nil

	case "down":
		if c.open && len(c.candidates) > 0 {
			if c.cursor < len(c.candidates)-1 {
				c.cursor++
				return comboboxNone, nil, nil
			}
			c.open = false
			return comboboxMoveNext, nil, nil
		}
		c.open = false
		return comboboxMoveNext, nil, nil

	case "ctrl+p":
		if c.open && len(c.candidates) > 0 {
			c.cursor = (c.cursor - 1 + len(c.candidates)) % len(c.candidates)
			return comboboxNone, nil, nil
		}
		return comboboxNone, nil, nil

	case "ctrl+n":
		if c.open && len(c.candidates) > 0 {
			c.cursor = (c.cursor + 1) % len(c.candidates)
			return comboboxNone, nil, nil
		}
		return comboboxNone, nil, nil

	case "tab":
		return c.handleTab()

	case "shift+tab":
		if c.open && len(c.candidates) > 1 {
			c.pristine = false
			c.cursor = (c.cursor - 1 + len(c.candidates)) % len(c.candidates)
			picked := c.fillCandidate(c.candidates[c.cursor], false)
			return comboboxNone, picked, nil
		}
		c.open = false
		return comboboxMovePrev, nil, nil

	case "enter":
		if c.open && len(c.candidates) > 0 && c.cursor >= 0 && c.cursor < len(c.candidates) {
			cand := c.candidates[c.cursor]
			picked := c.acceptCandidate(cand)
			return comboboxNone, picked, nil
		}
		return comboboxSubmit, nil, nil
	}

	// Editing keys clear pristine without wiping the prefilled value.
	isPrintable := msg.Type == tea.KeyRunes || msg.Type == tea.KeySpace
	if isPrintable && c.pristine {
		c.input.SetValue("")
		c.pristine = false
	} else if !isPrintable {
		c.pristine = false
	}

	prevVal := c.input.Value()
	var cmd tea.Cmd
	c.input, cmd = c.input.Update(msg)
	if c.input.Value() != prevVal {
		c.open = true
		c.refreshCandidates(false)
	}
	return comboboxNone, nil, cmd
}

func (c *repoCombobox) handleTab() (comboboxAction, *daemon.RepoSuggestion, tea.Cmd) {
	wasPristine := c.pristine
	c.pristine = false

	if !c.open {
		// When pristine, show all known repos so Tab opens the full picker instead of filtering to only the prefilled path.
		if wasPristine {
			c.candidates = c.allKnownCandidates()
			c.cursor = c.indexOfCurrentPath(c.candidates)
		} else {
			c.refreshCandidates(true)
		}
		c.open = true
		if len(c.candidates) == 0 {
			return comboboxNone, nil, nil
		}
		if len(c.candidates) == 1 {
			picked := c.acceptCandidate(c.candidates[0])
			return comboboxNone, picked, nil
		}
		if !wasPristine {
			if lcp := c.extendWithLCP(); lcp != "" {
				c.input.SetValue(lcp)
				c.input.CursorEnd()
				c.refreshCandidates(true)
			}
		}
		return comboboxNone, nil, nil
	}

	// Already open.
	if len(c.candidates) == 0 {
		c.refreshCandidates(true)
		if len(c.candidates) == 0 {
			return comboboxNone, nil, nil
		}
	}
	if c.cursor < 0 || c.cursor >= len(c.candidates) {
		c.cursor = 0
	}
	cur := c.candidates[c.cursor]
	expandedVal := config.ExpandHome(strings.TrimSpace(c.input.Value()))
	if expandedVal == cur.Path && len(c.candidates) > 1 {
		c.cursor = (c.cursor + 1) % len(c.candidates)
		picked := c.fillCandidate(c.candidates[c.cursor], false)
		return comboboxNone, picked, nil
	}
	picked := c.acceptCandidate(cur)
	return comboboxNone, picked, nil
}

func (c *repoCombobox) fillCandidate(cand repoCandidate, closeIfLeaf bool) *daemon.RepoSuggestion {
	val := cand.Path
	if cand.Kind == repoCandDir && !strings.HasSuffix(val, string(filepath.Separator)) {
		val += string(filepath.Separator)
	}
	c.input.SetValue(val)
	c.input.CursorEnd()
	c.pristine = false
	if closeIfLeaf && cand.Kind != repoCandDir {
		c.open = false
	}
	return cand.Repo
}

func (c *repoCombobox) acceptCandidate(cand repoCandidate) *daemon.RepoSuggestion {
	if cand.Kind == repoCandDir {
		c.fillCandidate(cand, false)
		c.open = true
		c.refreshCandidates(true)
		return nil
	}
	picked := c.fillCandidate(cand, true)
	return picked
}

func (c *repoCombobox) extendWithLCP() string {
	raw := strings.TrimSpace(c.input.Value())
	if raw == "" || len(c.candidates) < 2 {
		return ""
	}
	expanded := config.ExpandHome(raw)
	paths := make([]string, len(c.candidates))
	for i, cand := range c.candidates {
		paths[i] = cand.Path
	}
	lcp := longestCommonPrefix(paths)
	if len(lcp) > len(expanded) && strings.HasPrefix(strings.ToLower(lcp), strings.ToLower(expanded)) {
		return lcp
	}
	return ""
}

func (c *repoCombobox) indexOfCurrentPath(cands []repoCandidate) int {
	cur := c.CleanPath()
	if cur == "" {
		return 0
	}
	for i, cand := range cands {
		if filepath.Clean(cand.Path) == cur {
			return i
		}
	}
	return 0
}

func (c *repoCombobox) allKnownCandidates() []repoCandidate {
	out := make([]repoCandidate, 0, len(c.known))
	for i := range c.known {
		r := c.known[i]
		rCopy := r
		out = append(out, repoCandidate{
			Name: r.Name,
			Path: filepath.Clean(config.ExpandHome(r.Path)),
			Kind: repoCandKnown,
			Repo: &rCopy,
		})
	}
	return out
}

func (c *repoCombobox) refreshCandidates(forceFS bool) {
	raw := strings.TrimSpace(c.input.Value())
	qLower := strings.ToLower(raw)
	expanded := config.ExpandHome(raw)
	expLower := strings.ToLower(expanded)

	seen := make(map[string]bool)
	var prefixMatches, subMatches []repoCandidate

	for i := range c.known {
		r := c.known[i]
		rPath := filepath.Clean(config.ExpandHome(r.Path))
		rCopy := r
		cand := repoCandidate{
			Name: r.Name,
			Path: rPath,
			Kind: repoCandKnown,
			Repo: &rCopy,
		}
		if qLower == "" {
			prefixMatches = append(prefixMatches, cand)
			seen[rPath] = true
			continue
		}
		nameLower := strings.ToLower(r.Name)
		pathLower := strings.ToLower(rPath)
		if strings.HasPrefix(nameLower, qLower) || strings.HasPrefix(pathLower, expLower) {
			prefixMatches = append(prefixMatches, cand)
			seen[rPath] = true
		} else if strings.Contains(nameLower, qLower) || strings.Contains(pathLower, qLower) || strings.Contains(pathLower, expLower) {
			subMatches = append(subMatches, cand)
			seen[rPath] = true
		}
	}

	out := make([]repoCandidate, 0, len(prefixMatches)+len(subMatches)+8)
	out = append(out, prefixMatches...)
	out = append(out, subMatches...)

	if looksLikePath(raw) || (forceFS && len(out) == 0 && raw != "") {
		fsCands := c.fsCandidates(expanded, seen)
		out = append(out, fsCands...)
	}

	c.candidates = out
	if c.cursor >= len(c.candidates) {
		c.cursor = 0
	}
}

func (c *repoCombobox) fsCandidates(expanded string, seen map[string]bool) []repoCandidate {
	if expanded == "" {
		return nil
	}
	var dir, prefix string
	if strings.HasSuffix(expanded, string(filepath.Separator)) {
		dir = filepath.Clean(expanded)
		prefix = ""
	} else {
		dir = filepath.Dir(expanded)
		prefix = filepath.Base(expanded)
	}

	entries := c.readDirCached(dir)
	if len(entries) == 0 {
		return nil
	}

	prefixLower := strings.ToLower(prefix)
	showHidden := strings.HasPrefix(prefix, ".")
	var gitCands, dirCands []repoCandidate
	for _, e := range entries {
		if !showHidden && strings.HasPrefix(e.name, ".") {
			continue
		}
		if prefixLower != "" && !strings.HasPrefix(strings.ToLower(e.name), prefixLower) {
			continue
		}
		if seen[e.path] {
			continue
		}
		seen[e.path] = true
		if e.isGit {
			gitCands = append(gitCands, repoCandidate{
				Name: e.name,
				Path: e.path,
				Kind: repoCandGitDir,
			})
		} else {
			dirCands = append(dirCands, repoCandidate{
				Name: e.name + "/",
				Path: e.path,
				Kind: repoCandDir,
			})
		}
	}
	return append(gitCands, dirCands...)
}

func (c *repoCombobox) readDirCached(dir string) []fsDirEntry {
	if c.cachedDir == dir {
		return c.cachedEntries
	}
	des, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	entries := make([]fsDirEntry, 0, len(des))
	for _, de := range des {
		if !de.IsDir() {
			continue
		}
		full := filepath.Join(dir, de.Name())
		_, gitErr := os.Stat(filepath.Join(full, ".git"))
		entries = append(entries, fsDirEntry{
			name:  de.Name(),
			path:  full,
			isGit: gitErr == nil,
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		return strings.ToLower(entries[i].name) < strings.ToLower(entries[j].name)
	})
	c.cachedDir = dir
	c.cachedEntries = entries
	return entries
}

func (c repoCombobox) view(focused bool) string {
	var b strings.Builder
	b.WriteString("  " + c.input.View())
	if !focused || !c.open {
		return b.String()
	}

	b.WriteString("\n")
	if len(c.candidates) == 0 {
		b.WriteString("  " + styleMuted.Render("  (no matching projects or directories)"))
		return b.String()
	}

	maxShow := c.maxVisible
	if maxShow <= 0 {
		maxShow = 5
	}
	start := 0
	if c.cursor >= maxShow {
		start = c.cursor - maxShow + 1
	}
	end := start + maxShow
	if end > len(c.candidates) {
		end = len(c.candidates)
	}

	for i := start; i < end; i++ {
		cand := c.candidates[i]
		badge := "[known]"
		switch cand.Kind {
		case repoCandGitDir:
			badge = "[git]"
		case repoCandDir:
			badge = "[dir]"
		}
		shortPath := shortenHome(cand.Path)
		prefix := "  "
		if i == c.cursor {
			prefix = "▸ "
		}
		line := fmt.Sprintf("%s%-16s %s %s", prefix, padOrTrim(cand.Name, 16), padOrTrim(shortPath, 30), badge)
		if i == c.cursor {
			b.WriteString("  " + styleRowSelected.Render(padOrTrim(line, 56)) + "\n")
		} else {
			b.WriteString("  " + styleRowNormal.Render(padOrTrim(line, 56)) + "\n")
		}
	}
	if len(c.candidates) > maxShow {
		b.WriteString("  " + styleSubtle.Render(fmt.Sprintf("  %d/%d matches (↑/↓ or Tab)", c.cursor+1, len(c.candidates))))
	}
	return strings.TrimRight(b.String(), "\n")
}

func looksLikePath(s string) bool {
	if s == "" {
		return false
	}
	return strings.HasPrefix(s, "/") ||
		strings.HasPrefix(s, "~") ||
		strings.HasPrefix(s, ".") ||
		strings.Contains(s, string(filepath.Separator))
}

func longestCommonPrefix(items []string) string {
	if len(items) == 0 {
		return ""
	}
	prefix := items[0]
	for _, s := range items[1:] {
		i := 0
		for i < len(prefix) && i < len(s) && prefix[i] == s[i] {
			i++
		}
		prefix = prefix[:i]
		if prefix == "" {
			return ""
		}
	}
	return prefix
}

func shortenHome(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+string(filepath.Separator)) {
		return "~" + p[len(home):]
	}
	return p
}
