package sessions

import (
	"bufio"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/mattn/go-runewidth"

	"github.com/FinleyGe/delta-mux/internal/store"
)

// Paths locates the local session metadata files for agy, claude, codex, and omp.
// Leaving fields empty uses DefaultPaths() when calling DiscoverForMountDirs.
type Paths struct {
	AgyHistoryPath     string
	AgyBrainDir        string
	AgyDeltaSessionDir []string
	ClaudeProjectsDir  string
	CodexSessionsDir   string
	CodexIndexPath     string
	CodexHistoryPath   string
	OmpSessionsDir     string
}

// DefaultPaths returns the standard per-user session storage paths under $HOME.
func DefaultPaths() Paths {
	home, _ := os.UserHomeDir()
	ompAgentDir := filepath.Join(home, ".omp", "agent")
	if envDir := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR")); envDir != "" {
		if envDir == "~" {
			ompAgentDir = home
		} else if strings.HasPrefix(envDir, "~/") {
			ompAgentDir = filepath.Join(home, envDir[2:])
		} else {
			ompAgentDir = envDir
		}
	}
	return Paths{
		AgyHistoryPath: filepath.Join(home, ".gemini", "antigravity-cli", "history.jsonl"),
		AgyBrainDir:    filepath.Join(home, ".gemini", "antigravity-cli", "brain"),
		AgyDeltaSessionDir: []string{
			filepath.Join(home, ".gemini", "antigravity-cli", "plugin_data", "delta", "sessions"),
			filepath.Join(home, ".gemini", "antigravity", "plugin_data", "delta", "sessions"),
			filepath.Join(home, ".gemini", "antigravity-delta", "sessions"),
		},
		ClaudeProjectsDir: filepath.Join(home, ".claude", "projects"),
		CodexSessionsDir:  filepath.Join(home, ".codex", "sessions"),
		CodexIndexPath:    filepath.Join(home, ".codex", "session_index.jsonl"),
		CodexHistoryPath:  filepath.Join(home, ".codex", "history.jsonl"),
		OmpSessionsDir:    filepath.Join(ompAgentDir, "sessions"),
	}
}

func (p Paths) isZero() bool {
	return p.AgyHistoryPath == "" &&
		p.AgyBrainDir == "" &&
		len(p.AgyDeltaSessionDir) == 0 &&
		p.ClaudeProjectsDir == "" &&
		p.CodexSessionsDir == "" &&
		p.CodexIndexPath == "" &&
		p.CodexHistoryPath == "" &&
		p.OmpSessionsDir == ""
}

// CanonicalDir cleans dir and resolves symlinks when the directory exists.
func CanonicalDir(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	cleaned := filepath.Clean(dir)
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil && resolved != "" {
		return filepath.Clean(resolved)
	}
	return cleaned
}

// BuildDirSet builds a lookup mapping both cleaned and symlink-resolved forms of each active
// mount dir back to its canonical original path from dirs.
func BuildDirSet(dirs []string) map[string]string {
	out := make(map[string]string, len(dirs)*2)
	for _, d := range dirs {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		cleaned := filepath.Clean(d)
		if _, ok := out[cleaned]; !ok {
			out[cleaned] = cleaned
		}
		if resolved, err := filepath.EvalSymlinks(cleaned); err == nil && resolved != "" {
			r := filepath.Clean(resolved)
			if _, ok := out[r]; !ok {
				out[r] = cleaned
			}
		}
	}
	return out
}

// MatchMountDir reports whether candidate matches one of the active mount directories in dirSet.
func MatchMountDir(candidate string, dirSet map[string]string) (string, bool) {
	if len(dirSet) == 0 {
		return "", false
	}
	candidate = strings.TrimSpace(candidate)
	if candidate == "" {
		return "", false
	}
	cleaned := filepath.Clean(candidate)
	if orig, ok := dirSet[cleaned]; ok {
		return orig, true
	}
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil && resolved != "" {
		if orig, ok := dirSet[filepath.Clean(resolved)]; ok {
			return orig, true
		}
	}
	return "", false
}

// MatchMountDirOrSubdir finds the mount directory in mountDirs that equals or contains cwd.
func MatchMountDirOrSubdir(cwd string, mountDirs []string) (string, bool) {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" || len(mountDirs) == 0 {
		return "", false
	}
	dirSet := BuildDirSet(mountDirs)
	if orig, ok := MatchMountDir(cwd, dirSet); ok {
		return orig, true
	}
	candClean := filepath.Clean(cwd)
	candCanon := CanonicalDir(cwd)
	bestOrig := ""
	bestLen := -1
	for _, m := range mountDirs {
		mClean := filepath.Clean(strings.TrimSpace(m))
		if mClean == "" {
			continue
		}
		mCanon := CanonicalDir(mClean)
		if isSameOrSubdir(candClean, mClean) || isSameOrSubdir(candCanon, mCanon) {
			if len(mClean) > bestLen {
				bestLen = len(mClean)
				bestOrig = mClean
			}
		}
	}
	if bestOrig != "" {
		return bestOrig, true
	}
	return "", false
}

func isSameOrSubdir(path, root string) bool {
	if path == "" || root == "" {
		return false
	}
	if path == root {
		return true
	}
	sep := string(filepath.Separator)
	if !strings.HasSuffix(root, sep) {
		root += sep
	}
	return strings.HasPrefix(path, root)
}

// DiscoverForMountDirs scans local agy, claude, codex, and omp session metadata once for all
// supplied mountDirs and returns discovered sessions grouped by cleaned active mount dir.
func DiscoverForMountDirs(paths Paths, mountDirs []string) map[string][]store.AgentSession {
	if paths.isZero() {
		paths = DefaultPaths()
	}
	dirSet := BuildDirSet(mountDirs)
	result := make(map[string][]store.AgentSession, len(mountDirs))
	if len(dirSet) == 0 {
		return result
	}

	appendSess := func(s store.AgentSession) {
		if s.ID == "" || s.Agent == "" || s.MountDir == "" {
			return
		}
		result[s.MountDir] = append(result[s.MountDir], s)
	}

	for _, s := range discoverAgySessions(paths, dirSet) {
		appendSess(s)
	}
	for _, s := range discoverClaudeSessions(paths, dirSet) {
		appendSess(s)
	}
	for _, s := range discoverCodexSessions(paths, dirSet) {
		appendSess(s)
	}
	for _, s := range discoverOmpSessions(paths, dirSet) {
		appendSess(s)
	}

	return result
}

// MergeSessions combines persisted node sessions with freshly discovered sessions,
// scoped strictly to activeMountDirs, with optional agent and cwd filters.
func MergeSessions(recorded, discovered []store.AgentSession, activeMountDirs []string, agentFilter, cwdFilter string) []store.AgentSession {
	dirSet := BuildDirSet(activeMountDirs)
	if len(dirSet) == 0 {
		return nil
	}
	wantAgent := strings.ToLower(strings.TrimSpace(agentFilter))
	wantMount := ""
	if strings.TrimSpace(cwdFilter) != "" {
		if m, ok := MatchMountDirOrSubdir(cwdFilter, activeMountDirs); ok {
			wantMount = m
		}
	}

	type key struct {
		agent string
		id    string
	}
	byKey := make(map[key]store.AgentSession)

	add := func(s store.AgentSession) {
		id := strings.TrimSpace(s.ID)
		agent := strings.ToLower(strings.TrimSpace(s.Agent))
		if id == "" || agent == "" {
			return
		}
		if wantAgent != "" && agent != wantAgent {
			return
		}
		matchedMount, ok := MatchMountDir(s.MountDir, dirSet)
		if !ok {
			return
		}
		if wantMount != "" && matchedMount != wantMount {
			return
		}
		s.ID = id
		s.Agent = agent
		s.MountDir = matchedMount
		s.Title = CleanTitle(s.Title)

		k := key{agent: agent, id: id}
		if existing, exists := byKey[k]; exists {
			if existing.Title == "" && s.Title != "" {
				existing.Title = s.Title
				existing.ExplicitTitle = s.ExplicitTitle
			} else if s.Title != "" && s.ExplicitTitle && !existing.ExplicitTitle {
				existing.Title = s.Title
				existing.ExplicitTitle = true
			} else if s.Title != "" && existing.Source == "recorded" && s.Source != "recorded" {
				existing.Title = s.Title
				existing.ExplicitTitle = s.ExplicitTitle
			}
			if !s.CreatedAt.IsZero() && (existing.CreatedAt.IsZero() || s.CreatedAt.Before(existing.CreatedAt)) {
				existing.CreatedAt = s.CreatedAt
			}
			if !s.UpdatedAt.IsZero() && (existing.UpdatedAt.IsZero() || s.UpdatedAt.After(existing.UpdatedAt)) {
				existing.UpdatedAt = s.UpdatedAt
			}
			if existing.Source == "" || (existing.Source == "recorded" && s.Source != "" && s.Source != "recorded") {
				existing.Source = s.Source
			}
			byKey[k] = existing
			return
		}
		byKey[k] = s
	}

	for _, s := range recorded {
		add(s)
	}
	for _, s := range discovered {
		add(s)
	}

	out := make([]store.AgentSession, 0, len(byKey))
	for _, s := range byKey {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		ti := out[i].UpdatedAt
		if ti.IsZero() {
			ti = out[i].CreatedAt
		}
		tj := out[j].UpdatedAt
		if tj.IsZero() {
			tj = out[j].CreatedAt
		}
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	if len(out) > store.DefaultMaxNodeSessions {
		out = out[:store.DefaultMaxNodeSessions]
	}
	return out
}

// PickBestTitle selects the best non-empty title from a node's sessions.
// Sessions with an explicit title (e.g. omp title, claude custom-title, codex session index)
// take precedence over fallback prompt titles; ties break by most recent UpdatedAt/CreatedAt.
func PickBestTitle(sessions []store.AgentSession) (string, bool) {
	var best store.AgentSession
	var bestTitle string
	found := false
	for _, s := range sessions {
		title := CleanTitle(s.Title)
		if title == "" {
			continue
		}
		if !found {
			best = s
			bestTitle = title
			found = true
			continue
		}
		if s.ExplicitTitle != best.ExplicitTitle {
			if s.ExplicitTitle {
				best = s
				bestTitle = title
			}
			continue
		}
		sTime := s.UpdatedAt
		if sTime.IsZero() {
			sTime = s.CreatedAt
		}
		bTime := best.UpdatedAt
		if bTime.IsZero() {
			bTime = best.CreatedAt
		}
		if sTime.After(bTime) {
			best = s
			bestTitle = title
		}
	}
	return bestTitle, found
}

// CleanTitle normalizes an extracted prompt/title to a single concise display line.
func CleanTitle(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Extract inside <USER_REQUEST>...</USER_REQUEST> when present (agy transcripts).
	if start := strings.Index(s, "<USER_REQUEST>"); start >= 0 {
		rest := s[start+len("<USER_REQUEST>"):]
		if end := strings.Index(rest, "</USER_REQUEST>"); end >= 0 {
			s = rest[:end]
		} else {
			s = rest
		}
	}
	// Strip leading XML/context wrapper blocks like <delta-environment>...</delta-environment>
	// or <environment_context>...</environment_context> or <context ...>...</context>.
	for _, tag := range []string{"delta-environment", "environment_context", "context", "system-reminder"} {
		openPrefix := "<" + tag
		closeTag := "</" + tag + ">"
		for {
			trimmed := strings.TrimSpace(s)
			if !strings.HasPrefix(trimmed, openPrefix) {
				break
			}
			end := strings.Index(trimmed, closeTag)
			if end < 0 {
				break
			}
			s = strings.TrimSpace(trimmed[end+len(closeTag):])
		}
	}
	// Collapse newlines and runs of whitespace.
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return ""
	}
	s = strings.Join(fields, " ")
	const maxCells = 72
	if runewidth.StringWidth(s) <= maxCells {
		return s
	}
	return runewidth.Truncate(s, maxCells, "…")
}

// --- agy discovery ---

type agyHistoryEntry struct {
	Display        string `json:"display"`
	Timestamp      int64  `json:"timestamp"`
	Workspace      string `json:"workspace"`
	ConversationID string `json:"conversationId"`
}

type agyDeltaSessionFile struct {
	ConversationID string    `json:"conversation_id"`
	CheckoutDir    string    `json:"checkout_dir"`
	TranscriptPath string    `json:"transcript_path"`
	LastActivityAt time.Time `json:"last_activity_at"`
	CreatedAt      time.Time `json:"created_at"`
}

func discoverAgySessions(paths Paths, dirSet map[string]string) []store.AgentSession {
	byID := make(map[string]store.AgentSession)

	// Source 1: ~/.gemini/antigravity-cli/history.jsonl
	if paths.AgyHistoryPath != "" {
		if f, err := os.Open(paths.AgyHistoryPath); err == nil {
			sc := newLineScanner(f)
			for sc.Scan() {
				line := strings.TrimSpace(sc.Text())
				if line == "" {
					continue
				}
				var entry agyHistoryEntry
				if err := json.Unmarshal([]byte(line), &entry); err != nil {
					continue
				}
				id := strings.TrimSpace(entry.ConversationID)
				if id == "" {
					continue
				}
				mountDir, ok := MatchMountDir(entry.Workspace, dirSet)
				if !ok {
					continue
				}
				ts := time.UnixMilli(entry.Timestamp).UTC()
				if entry.Timestamp <= 0 {
					ts = time.Time{}
				}
				title := CleanTitle(entry.Display)
				if cur, exists := byID[id]; exists {
					if cur.Title == "" && title != "" {
						cur.Title = title
					}
					if !ts.IsZero() {
						if cur.CreatedAt.IsZero() || ts.Before(cur.CreatedAt) {
							cur.CreatedAt = ts
						}
						if cur.UpdatedAt.IsZero() || ts.After(cur.UpdatedAt) {
							cur.UpdatedAt = ts
						}
					}
					byID[id] = cur
				} else {
					byID[id] = store.AgentSession{
						ID:        id,
						Agent:     "agy",
						Title:     title,
						MountDir:  mountDir,
						CreatedAt: ts,
						UpdatedAt: ts,
						Source:    "agy",
					}
				}
			}
			_ = f.Close()
		}
	}

	// Source 2: agy-delta plugin session bindings (catches new sessions before first history entry).
	for _, sdir := range paths.AgyDeltaSessionDir {
		if sdir == "" {
			continue
		}
		entries, err := os.ReadDir(sdir)
		if err != nil {
			continue
		}
		for _, de := range entries {
			if de.IsDir() || !strings.HasSuffix(de.Name(), ".json") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(sdir, de.Name()))
			if err != nil {
				continue
			}
			var sf agyDeltaSessionFile
			if err := json.Unmarshal(raw, &sf); err != nil {
				continue
			}
			id := strings.TrimSpace(sf.ConversationID)
			if id == "" {
				continue
			}
			mountDir, ok := MatchMountDir(sf.CheckoutDir, dirSet)
			if !ok {
				continue
			}
			updatedAt := sf.LastActivityAt
			if updatedAt.IsZero() {
				if info, iErr := de.Info(); iErr == nil {
					updatedAt = info.ModTime().UTC()
				}
			}
			createdAt := sf.CreatedAt
			if createdAt.IsZero() {
				createdAt = updatedAt
			}
			cur, exists := byID[id]
			if !exists {
				title := extractAgyTranscriptTitle(sf.TranscriptPath, paths.AgyBrainDir, id)
				byID[id] = store.AgentSession{
					ID:        id,
					Agent:     "agy",
					Title:     title,
					MountDir:  mountDir,
					CreatedAt: createdAt,
					UpdatedAt: updatedAt,
					Source:    "agy-delta",
				}
				continue
			}
			if cur.Title == "" {
				cur.Title = extractAgyTranscriptTitle(sf.TranscriptPath, paths.AgyBrainDir, id)
			}
			if !updatedAt.IsZero() && updatedAt.After(cur.UpdatedAt) {
				cur.UpdatedAt = updatedAt
			}
			if !createdAt.IsZero() && (cur.CreatedAt.IsZero() || createdAt.Before(cur.CreatedAt)) {
				cur.CreatedAt = createdAt
			}
			byID[id] = cur
		}
	}

	out := make([]store.AgentSession, 0, len(byID))
	for _, s := range byID {
		out = append(out, s)
	}
	return out
}

func extractAgyTranscriptTitle(transcriptPath, brainDir, convID string) string {
	candidates := make([]string, 0, 2)
	if strings.TrimSpace(transcriptPath) != "" {
		candidates = append(candidates, transcriptPath)
	}
	if brainDir != "" && convID != "" {
		candidates = append(candidates, filepath.Join(brainDir, convID, ".system_generated", "logs", "transcript.jsonl"))
	}
	for _, p := range candidates {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		sc := newLineScanner(f)
		for i := 0; i < 10 && sc.Scan(); i++ {
			var step struct {
				Type    string `json:"type"`
				Content string `json:"content"`
			}
			if err := json.Unmarshal(sc.Bytes(), &step); err != nil {
				continue
			}
			if step.Type == "USER_INPUT" && strings.TrimSpace(step.Content) != "" {
				_ = f.Close()
				return CleanTitle(step.Content)
			}
		}
		_ = f.Close()
	}
	return ""
}

// --- claude discovery ---

// EncodeClaudeProjectDir encodes a filesystem path into Claude Code's ~/.claude/projects/<dir> format.
func EncodeClaudeProjectDir(dir string) string {
	dir = filepath.Clean(strings.TrimSpace(dir))
	if dir == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(dir))
	for _, r := range dir {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

func discoverClaudeSessions(paths Paths, dirSet map[string]string) []store.AgentSession {
	if paths.ClaudeProjectsDir == "" {
		return nil
	}
	seenProjectDirs := make(map[string]bool)
	var out []store.AgentSession

	for candidateDir, origMount := range dirSet {
		encoded := EncodeClaudeProjectDir(candidateDir)
		if encoded == "" || seenProjectDirs[encoded] {
			continue
		}
		seenProjectDirs[encoded] = true
		projDir := filepath.Join(paths.ClaudeProjectsDir, encoded)
		entries, err := os.ReadDir(projDir)
		if err != nil {
			continue
		}
		for _, de := range entries {
			if de.IsDir() || !strings.HasSuffix(de.Name(), ".jsonl") {
				continue
			}
			if strings.HasPrefix(de.Name(), "agent-") {
				continue
			}
			fp := filepath.Join(projDir, de.Name())
			sess, ok := parseClaudeSessionFile(fp, de, origMount, dirSet)
			if ok {
				out = append(out, sess)
			}
		}
	}
	return out
}

func parseClaudeSessionFile(fp string, de fs.DirEntry, defaultMount string, dirSet map[string]string) (store.AgentSession, bool) {
	f, err := os.Open(fp)
	if err != nil {
		return store.AgentSession{}, false
	}
	defer f.Close()

	fallbackID := strings.TrimSuffix(de.Name(), ".jsonl")
	var sessionID string
	var customTitle string
	var firstUserTitle string
	var cwd string
	var createdAt time.Time

	sc := newLineScanner(f)
	for i := 0; i < 64 && sc.Scan(); i++ {
		var row struct {
			Type        string          `json:"type"`
			SessionID   string          `json:"sessionId"`
			CWD         string          `json:"cwd"`
			Timestamp   string          `json:"timestamp"`
			IsMeta      bool            `json:"isMeta"`
			IsSidechain bool            `json:"isSidechain"`
			CustomTitle string          `json:"customTitle"`
			Message     json.RawMessage `json:"message"`
		}
		if err := json.Unmarshal(sc.Bytes(), &row); err != nil {
			continue
		}
		if row.IsSidechain {
			continue
		}
		if sessionID == "" && strings.TrimSpace(row.SessionID) != "" {
			sessionID = strings.TrimSpace(row.SessionID)
		}
		if cwd == "" && strings.TrimSpace(row.CWD) != "" {
			cwd = strings.TrimSpace(row.CWD)
		}
		if createdAt.IsZero() && row.Timestamp != "" {
			if t, pErr := time.Parse(time.RFC3339Nano, row.Timestamp); pErr == nil {
				createdAt = t.UTC()
			}
		}
		if row.Type == "custom-title" && strings.TrimSpace(row.CustomTitle) != "" {
			customTitle = strings.TrimSpace(row.CustomTitle)
		}
		if firstUserTitle == "" && row.Type == "user" && !row.IsMeta && len(row.Message) > 0 {
			if txt := extractClaudeMessageText(row.Message); txt != "" {
				firstUserTitle = txt
			}
		}
	}

	if sessionID == "" {
		sessionID = fallbackID
	}
	mountDir := defaultMount
	if cwd != "" {
		if matched, ok := MatchMountDir(cwd, dirSet); ok {
			mountDir = matched
		} else {
			return store.AgentSession{}, false
		}
	}
	var updatedAt time.Time
	if info, err := de.Info(); err == nil {
		updatedAt = info.ModTime().UTC()
	}
	if createdAt.IsZero() {
		createdAt = updatedAt
	}
	explicitTitle := customTitle != ""
	title := customTitle
	if title == "" {
		title = firstUserTitle
	}
	return store.AgentSession{
		ID:            sessionID,
		Agent:         "claude",
		Title:         CleanTitle(title),
		ExplicitTitle: explicitTitle,
		MountDir:      mountDir,
		CreatedAt:     createdAt,
		UpdatedAt:     updatedAt,
		Source:        "claude",
	}, true
}

func extractClaudeMessageText(raw json.RawMessage) string {
	var msg struct {
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil || len(msg.Content) == 0 {
		return ""
	}
	var asStr string
	if err := json.Unmarshal(msg.Content, &asStr); err == nil {
		return CleanTitle(asStr)
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(msg.Content, &blocks); err == nil {
		for _, b := range blocks {
			if (b.Type == "" || b.Type == "text") && strings.TrimSpace(b.Text) != "" {
				if cleaned := CleanTitle(b.Text); cleaned != "" {
					return cleaned
				}
			}
		}
	}
	return ""
}

// --- codex discovery ---

type codexRolloutMatch struct {
	id        string
	mountDir  string
	filePath  string
	createdAt time.Time
	updatedAt time.Time
}

func discoverCodexSessions(paths Paths, dirSet map[string]string) []store.AgentSession {
	if paths.CodexSessionsDir == "" {
		return nil
	}
	var matches []codexRolloutMatch

	_ = filepath.WalkDir(paths.CodexSessionsDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		id, cwd, createdAt, ok := readCodexSessionMetaLine(path)
		if !ok {
			return nil
		}
		mountDir, matched := MatchMountDir(cwd, dirSet)
		if !matched {
			return nil
		}
		var updatedAt time.Time
		if info, iErr := d.Info(); iErr == nil {
			updatedAt = info.ModTime().UTC()
		}
		if createdAt.IsZero() {
			createdAt = updatedAt
		}
		matches = append(matches, codexRolloutMatch{
			id:        id,
			mountDir:  mountDir,
			filePath:  path,
			createdAt: createdAt,
			updatedAt: updatedAt,
		})
		return nil
	})

	if len(matches) == 0 {
		return nil
	}

	// Only load index/history title maps when at least one rollout matched our active mount dirs.
	indexTitles, indexUpdated := loadCodexSessionIndex(paths.CodexIndexPath)
	historyTitles := loadCodexHistoryTitles(paths.CodexHistoryPath)

	out := make([]store.AgentSession, 0, len(matches))
	for _, m := range matches {
		title := indexTitles[m.id]
		explicitTitle := strings.TrimSpace(title) != ""
		if title == "" {
			title = historyTitles[m.id]
		}
		if title == "" {
			title = extractCodexRolloutUserTitle(m.filePath)
		}
		updatedAt := m.updatedAt
		if it, ok := indexUpdated[m.id]; ok && it.After(updatedAt) {
			updatedAt = it
		}
		out = append(out, store.AgentSession{
			ID:            m.id,
			Agent:         "codex",
			Title:         CleanTitle(title),
			ExplicitTitle: explicitTitle,
			MountDir:      m.mountDir,
			CreatedAt:     m.createdAt,
			UpdatedAt:     updatedAt,
			Source:        "codex",
		})
	}
	return out
}

func readCodexSessionMetaLine(path string) (id string, cwd string, createdAt time.Time, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", time.Time{}, false
	}
	defer f.Close()

	r := bufio.NewReaderSize(f, 64*1024)
	line, err := r.ReadBytes('\n')
	if err != nil && err != io.EOF {
		return "", "", time.Time{}, false
	}
	var meta struct {
		Type    string `json:"type"`
		Payload struct {
			ID        string `json:"id"`
			SessionID string `json:"session_id"`
			CWD       string `json:"cwd"`
			Timestamp string `json:"timestamp"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(line, &meta); err != nil || meta.Type != "session_meta" {
		return "", "", time.Time{}, false
	}
	id = strings.TrimSpace(meta.Payload.ID)
	if id == "" {
		id = strings.TrimSpace(meta.Payload.SessionID)
	}
	cwd = strings.TrimSpace(meta.Payload.CWD)
	if id == "" || cwd == "" {
		return "", "", time.Time{}, false
	}
	if meta.Payload.Timestamp != "" {
		if t, pErr := time.Parse(time.RFC3339Nano, meta.Payload.Timestamp); pErr == nil {
			createdAt = t.UTC()
		}
	}
	return id, cwd, createdAt, true
}

func loadCodexSessionIndex(path string) (map[string]string, map[string]time.Time) {
	titles := make(map[string]string)
	updated := make(map[string]time.Time)
	if path == "" {
		return titles, updated
	}
	f, err := os.Open(path)
	if err != nil {
		return titles, updated
	}
	defer f.Close()

	sc := newLineScanner(f)
	for sc.Scan() {
		var row struct {
			ID         string `json:"id"`
			ThreadName string `json:"thread_name"`
			UpdatedAt  string `json:"updated_at"`
		}
		if err := json.Unmarshal(sc.Bytes(), &row); err != nil {
			continue
		}
		id := strings.TrimSpace(row.ID)
		if id == "" {
			continue
		}
		if name := CleanTitle(row.ThreadName); name != "" {
			titles[id] = name
		}
		if row.UpdatedAt != "" {
			if t, pErr := time.Parse(time.RFC3339Nano, row.UpdatedAt); pErr == nil {
				updated[id] = t.UTC()
			}
		}
	}
	return titles, updated
}

func loadCodexHistoryTitles(path string) map[string]string {
	titles := make(map[string]string)
	if path == "" {
		return titles
	}
	f, err := os.Open(path)
	if err != nil {
		return titles
	}
	defer f.Close()

	sc := newLineScanner(f)
	for sc.Scan() {
		var row struct {
			SessionID string `json:"session_id"`
			Text      string `json:"text"`
		}
		if err := json.Unmarshal(sc.Bytes(), &row); err != nil {
			continue
		}
		id := strings.TrimSpace(row.SessionID)
		if id == "" || titles[id] != "" {
			continue
		}
		if t := CleanTitle(row.Text); t != "" {
			titles[id] = t
		}
	}
	return titles
}

func extractCodexRolloutUserTitle(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	sc := newLineScanner(f)
	for i := 0; i < 32 && sc.Scan(); i++ {
		var row struct {
			Type    string `json:"type"`
			Payload struct {
				Type    string `json:"type"`
				Role    string `json:"role"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"payload"`
		}
		if err := json.Unmarshal(sc.Bytes(), &row); err != nil {
			continue
		}
		if row.Type != "response_item" || row.Payload.Role != "user" {
			continue
		}
		for _, c := range row.Payload.Content {
			if cleaned := CleanTitle(c.Text); cleaned != "" {
				return cleaned
			}
		}
	}
	return ""
}

// --- omp discovery ---

func discoverOmpSessions(paths Paths, dirSet map[string]string) []store.AgentSession {
	if paths.OmpSessionsDir == "" {
		return nil
	}
	projDirs, err := os.ReadDir(paths.OmpSessionsDir)
	if err != nil {
		return nil
	}
	var out []store.AgentSession
	for _, proj := range projDirs {
		if !proj.IsDir() {
			continue
		}
		projPath := filepath.Join(paths.OmpSessionsDir, proj.Name())
		entries, err := os.ReadDir(projPath)
		if err != nil {
			continue
		}
		// Only scan direct *.jsonl session files; nested subdirs hold subagent transcripts.
		for _, de := range entries {
			if de.IsDir() || strings.HasPrefix(de.Name(), ".") || !strings.HasSuffix(de.Name(), ".jsonl") {
				continue
			}
			if sess, ok := parseOmpSessionFile(filepath.Join(projPath, de.Name()), de, dirSet); ok {
				out = append(out, sess)
			}
		}
	}
	return out
}

func parseOmpSessionFile(fp string, de fs.DirEntry, dirSet map[string]string) (store.AgentSession, bool) {
	f, err := os.Open(fp)
	if err != nil {
		return store.AgentSession{}, false
	}
	defer f.Close()

	var (
		sessionID         string
		cwd               string
		headerTitle       string
		latestTitleChange string
		sessionInfoName   string
		firstUserTitle    string
		createdAt         time.Time
		titleUpdatedAt    time.Time
		sawSession        bool
	)

	type ompRow struct {
		Type      string          `json:"type"`
		ID        string          `json:"id"`
		CWD       string          `json:"cwd"`
		Title     string          `json:"title"`
		Name      string          `json:"name"`
		Timestamp string          `json:"timestamp"`
		UpdatedAt string          `json:"updatedAt"`
		Message   json.RawMessage `json:"message"`
	}

	sc := newLineScanner(f)
	linesRead := 0
	for ; linesRead < 4 && sc.Scan(); linesRead++ {
		var row ompRow
		if err := json.Unmarshal(sc.Bytes(), &row); err != nil {
			continue
		}
		switch row.Type {
		case "title":
			if t := strings.TrimSpace(row.Title); t != "" {
				headerTitle = t
			}
			if row.UpdatedAt != "" {
				if t, pErr := time.Parse(time.RFC3339Nano, row.UpdatedAt); pErr == nil {
					titleUpdatedAt = t.UTC()
				}
			}
		case "session":
			sawSession = true
			if id := strings.TrimSpace(row.ID); id != "" {
				sessionID = id
			}
			if c := strings.TrimSpace(row.CWD); c != "" {
				cwd = c
			}
			if headerTitle == "" {
				if t := strings.TrimSpace(row.Title); t != "" {
					headerTitle = t
				}
			}
			if row.Timestamp != "" {
				if t, pErr := time.Parse(time.RFC3339Nano, row.Timestamp); pErr == nil {
					createdAt = t.UTC()
				}
			}
		}
		if sawSession {
			linesRead++
			break
		}
	}

	mountDir, matched := MatchMountDir(cwd, dirSet)
	if !matched {
		return store.AgentSession{}, false
	}

	if headerTitle == "" {
		for ; linesRead < 64 && sc.Scan(); linesRead++ {
			var row ompRow
			if err := json.Unmarshal(sc.Bytes(), &row); err != nil {
				continue
			}
			switch row.Type {
			case "title_change":
				if t := strings.TrimSpace(row.Title); t != "" {
					latestTitleChange = t
				}
			case "session_info":
				if n := strings.TrimSpace(row.Name); n != "" {
					sessionInfoName = n
				}
			case "message":
				if firstUserTitle == "" && len(row.Message) > 0 {
					var msgHeader struct {
						Role string `json:"role"`
					}
					if json.Unmarshal(row.Message, &msgHeader) == nil && msgHeader.Role == "user" {
						if txt := extractClaudeMessageText(row.Message); txt != "" {
							firstUserTitle = txt
						}
					}
				}
			}
		}
	}

	if sessionID == "" {
		base := strings.TrimSuffix(de.Name(), ".jsonl")
		if idx := strings.LastIndexByte(base, '_'); idx >= 0 {
			base = base[idx+1:]
		}
		sessionID = strings.TrimSpace(base)
		if sessionID == "" {
			return store.AgentSession{}, false
		}
	}

	var updatedAt time.Time
	if info, err := de.Info(); err == nil {
		updatedAt = info.ModTime().UTC()
	}
	if !titleUpdatedAt.IsZero() && titleUpdatedAt.After(updatedAt) {
		updatedAt = titleUpdatedAt
	}
	if createdAt.IsZero() {
		createdAt = updatedAt
	}

	title := headerTitle
	if title == "" {
		title = latestTitleChange
	}
	if title == "" {
		title = sessionInfoName
	}
	explicitTitle := strings.TrimSpace(title) != ""
	if title == "" {
		title = firstUserTitle
	}

	return store.AgentSession{
		ID:            sessionID,
		Agent:         "omp",
		Title:         CleanTitle(title),
		ExplicitTitle: explicitTitle,
		MountDir:      mountDir,
		CreatedAt:     createdAt,
		UpdatedAt:     updatedAt,
		Source:        "omp",
	}, true
}

func newLineScanner(r io.Reader) *bufio.Scanner {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	return sc
}
