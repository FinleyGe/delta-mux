package sessions

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/FinleyGe/delta-mux/internal/store"
)

func TestDiscoverAllAgentsAndMerge(t *testing.T) {
	tmp := t.TempDir()
	mountA := filepath.Join(tmp, "mounts", "repo-a")
	mountB := filepath.Join(tmp, "mounts", "repo-b")
	staleMount := filepath.Join(tmp, "mounts", "stale-repo")
	for _, d := range []string{mountA, mountB, staleMount} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// 1. agy history.jsonl + agy-delta session JSON + brain transcript
	agyHistory := filepath.Join(tmp, "agy-history.jsonl")
	tAgy1 := time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)
	tAgy2 := tAgy1.Add(15 * time.Minute)
	historyLines := "" +
		mustJSON(t, map[string]any{"display": "Fix oauth callback", "timestamp": tAgy1.UnixMilli(), "workspace": mountA, "conversationId": "agy-conv-1"}) + "\n" +
		mustJSON(t, map[string]any{"display": "continue", "timestamp": tAgy2.UnixMilli(), "workspace": mountA, "conversationId": "agy-conv-1"}) + "\n" +
		mustJSON(t, map[string]any{"display": "Stale mount chat", "timestamp": tAgy2.UnixMilli(), "workspace": staleMount, "conversationId": "agy-stale"}) + "\n"
	if err := os.WriteFile(agyHistory, []byte(historyLines), 0o644); err != nil {
		t.Fatal(err)
	}

	agyDeltaDir := filepath.Join(tmp, "agy-delta-sessions")
	brainDir := filepath.Join(tmp, "agy-brain")
	if err := os.MkdirAll(agyDeltaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	transcriptPath := filepath.Join(brainDir, "agy-conv-2", ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(transcriptPath), 0o755); err != nil {
		t.Fatal(err)
	}
	tAgyDelta := tAgy2.Add(5 * time.Minute)
	if err := os.WriteFile(transcriptPath, []byte(`{"type":"USER_INPUT","content":"<USER_REQUEST>\n实现多会话恢复\n</USER_REQUEST>\n<ADDITIONAL_METADATA>x</ADDITIONAL_METADATA>"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agyDeltaDir, "agy-conv-2.json"), []byte(mustJSON(t, map[string]any{
		"conversation_id":  "agy-conv-2",
		"checkout_dir":     mountA,
		"transcript_path":  transcriptPath,
		"last_activity_at": tAgyDelta.Format(time.RFC3339),
	})), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. claude ~/.claude/projects/<encoded>/<uuid>.jsonl
	claudeProjects := filepath.Join(tmp, "claude-projects")
	claudeDirA := filepath.Join(claudeProjects, EncodeClaudeProjectDir(mountA))
	if err := os.MkdirAll(claudeDirA, 0o755); err != nil {
		t.Fatal(err)
	}
	claudeFile := filepath.Join(claudeDirA, "11111111-1111-4111-8111-111111111111.jsonl")
	claudeContent := "" +
		`{"type":"user","sessionId":"11111111-1111-4111-8111-111111111111","cwd":` + mustJSON(t, mountA) + `,"timestamp":"2026-12-09T09:30:00Z","message":{"role":"user","content":"<delta-environment>env</delta-environment>\nRefactor token cache"}}` + "\n"
	if err := os.WriteFile(claudeFile, []byte(claudeContent), 0o644); err != nil {
		t.Fatal(err)
	}
	// Sidechain agent file should be ignored.
	if err := os.WriteFile(filepath.Join(claudeDirA, "agent-sub.jsonl"), []byte(claudeContent), 0o644); err != nil {
		t.Fatal(err)
	}

	// 3. codex sessions + session_index.jsonl
	codexSessions := filepath.Join(tmp, "codex", "sessions", "2026", "12", "09")
	if err := os.MkdirAll(codexSessions, 0o755); err != nil {
		t.Fatal(err)
	}
	codexRollout := filepath.Join(codexSessions, "rollout-2026-12-09-01a0-codex-1.jsonl")
	codexContent := mustJSON(t, map[string]any{
		"type": "session_meta",
		"payload": map[string]any{
			"id":        "01a0-codex-1",
			"cwd":       mountB,
			"timestamp": "2026-12-09T09:40:00Z",
		},
	}) + "\n"
	if err := os.WriteFile(codexRollout, []byte(codexContent), 0o644); err != nil {
		t.Fatal(err)
	}
	codexIndex := filepath.Join(tmp, "codex", "session_index.jsonl")
	if err := os.WriteFile(codexIndex, []byte(mustJSON(t, map[string]any{
		"id":          "01a0-codex-1",
		"thread_name": "Optimize SQLite query",
		"updated_at":  "2026-12-09T09:45:00Z",
	})+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 4. omp ~/.omp/agent/sessions/<encoded-cwd>/<ts>_<uuid>.jsonl
	ompSessionsRoot := filepath.Join(tmp, "omp", "sessions")
	ompDirA := filepath.Join(ompSessionsRoot, "--"+strings.TrimPrefix(strings.ReplaceAll(mountA, "/", "-"), "-")+"--")
	ompDirB := filepath.Join(ompSessionsRoot, "-mounts-repo-b")
	ompSubagentDir := filepath.Join(ompDirA, "2026-12-09T09-50-00-000Z_01a2-omp-1")
	for _, d := range []string{ompDirA, ompDirB, ompSubagentDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tOmpUpdated := time.Date(2026, 12, 9, 9, 55, 0, 0, time.UTC)
	ompFile1 := filepath.Join(ompDirA, "2026-12-09T09-50-00-000Z_01a2-omp-1.jsonl")
	ompContent1 := "" +
		mustJSON(t, map[string]any{"type": "title", "v": 1, "title": "Implement omp native support", "updatedAt": tOmpUpdated.Format(time.RFC3339)}) + "\n" +
		mustJSON(t, map[string]any{"type": "session", "version": 3, "id": "01a2-omp-1", "timestamp": "2026-12-09T09:50:00Z", "cwd": mountA}) + "\n"
	if err := os.WriteFile(ompFile1, []byte(ompContent1), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(ompFile1, tOmpUpdated.Add(-time.Minute), tOmpUpdated.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	ompFile2 := filepath.Join(ompDirB, "2026-12-09T09-52-00-000Z_01a2-omp-2.jsonl")
	ompContent2 := "" +
		mustJSON(t, map[string]any{"type": "title", "v": 1, "title": ""}) + "\n" +
		mustJSON(t, map[string]any{"type": "session", "version": 3, "id": "01a2-omp-2", "timestamp": "2026-12-09T09:52:00Z", "cwd": mountB}) + "\n" +
		mustJSON(t, map[string]any{"type": "message", "message": map[string]any{"role": "user", "content": []map[string]any{{"type": "text", "text": "Check omp multi-repo"}}}}) + "\n"
	if err := os.WriteFile(ompFile2, []byte(ompContent2), 0o644); err != nil {
		t.Fatal(err)
	}
	// Nested subagent transcript, dotfile lock, and stale mount must be ignored.
	if err := os.WriteFile(filepath.Join(ompSubagentDir, "SubAgent.jsonl"), []byte(ompContent1), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ompDirA, ".hidden.jsonl"), []byte(ompContent1), 0o644); err != nil {
		t.Fatal(err)
	}
	ompStale := filepath.Join(ompDirA, "2026-12-09T09-53-00-000Z_01a2-omp-stale.jsonl")
	if err := os.WriteFile(ompStale, []byte(mustJSON(t, map[string]any{"type": "session", "version": 3, "id": "01a2-omp-stale", "cwd": staleMount})+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	paths := Paths{
		AgyHistoryPath:     agyHistory,
		AgyBrainDir:        brainDir,
		AgyDeltaSessionDir: []string{agyDeltaDir},
		ClaudeProjectsDir:  claudeProjects,
		CodexSessionsDir:   filepath.Join(tmp, "codex", "sessions"),
		CodexIndexPath:     codexIndex,
		OmpSessionsDir:     ompSessionsRoot,
	}

	discovered := DiscoverForMountDirs(paths, []string{mountA, mountB})
	var flat []store.AgentSession
	for _, list := range discovered {
		flat = append(flat, list...)
	}

	// Include one recorded session on staleMount (must be filtered out) and one recorded custom agent on mountA.
	recorded := []store.AgentSession{
		{ID: "stale-rec", Agent: "agy", Title: "Old Mount", MountDir: staleMount, UpdatedAt: time.Now().UTC()},
		{ID: "custom-1", Agent: "myagent", Title: "Custom chat", MountDir: mountA, UpdatedAt: tAgy1.Add(1 * time.Minute)},
	}

	merged := MergeSessions(recorded, flat, []string{mountA, mountB}, "", "")
	if len(merged) != 7 {
		t.Fatalf("expected 7 active sessions (2 agy, 1 claude, 1 codex, 2 omp, 1 custom), got %d: %+v", len(merged), merged)
	}

	byID := make(map[string]store.AgentSession)
	for _, s := range merged {
		byID[s.ID] = s
	}
	if _, ok := byID["agy-stale"]; ok {
		t.Fatal("stale agy session should have been filtered out")
	}
	if _, ok := byID["stale-rec"]; ok {
		t.Fatal("stale recorded session should have been filtered out")
	}
	if _, ok := byID["01a2-omp-stale"]; ok {
		t.Fatal("stale omp session should have been filtered out")
	}
	if got := byID["agy-conv-1"]; got.Title != "Fix oauth callback" || !got.UpdatedAt.Equal(tAgy2) {
		t.Fatalf("unexpected agy-conv-1: %+v", got)
	}
	if got := byID["agy-conv-2"]; got.Title != "实现多会话恢复" {
		t.Fatalf("unexpected agy-conv-2 title: %+v", got)
	}
	if got := byID["11111111-1111-4111-8111-111111111111"]; got.Agent != "claude" || got.Title != "Refactor token cache" {
		t.Fatalf("unexpected claude session: %+v", got)
	}
	if got := byID["01a0-codex-1"]; got.Agent != "codex" || got.Title != "Optimize SQLite query" || got.MountDir != mountB {
		t.Fatalf("unexpected codex session: %+v", got)
	}
	if got := byID["01a2-omp-1"]; got.Agent != "omp" || got.Title != "Implement omp native support" || got.MountDir != mountA || !got.UpdatedAt.Equal(tOmpUpdated) {
		t.Fatalf("unexpected omp-1 session: %+v", got)
	}
	if got := byID["01a2-omp-2"]; got.Agent != "omp" || got.Title != "Check omp multi-repo" || got.MountDir != mountB {
		t.Fatalf("unexpected omp-2 session: %+v", got)
	}

	// Filter by agent + subdir cwd inside mountB.
	subB := filepath.Join(mountB, "pkg", "sub")
	if err := os.MkdirAll(subB, 0o755); err != nil {
		t.Fatal(err)
	}
	codexOnly := MergeSessions(recorded, flat, []string{mountA, mountB}, "codex", subB)
	if len(codexOnly) != 1 || codexOnly[0].ID != "01a0-codex-1" {
		t.Fatalf("expected 1 codex session for subdir of mountB, got %+v", codexOnly)
	}
	ompOnly := MergeSessions(recorded, flat, []string{mountA, mountB}, "omp", "")
	if len(ompOnly) != 2 {
		t.Fatalf("expected 2 omp sessions, got %+v", ompOnly)
	}
}

func TestDefaultPathsOmpEnvOverride(t *testing.T) {
	customDir := filepath.Join(t.TempDir(), "custom-omp-agent")
	t.Setenv("PI_CODING_AGENT_DIR", customDir)
	p := DefaultPaths()
	want := filepath.Join(customDir, "sessions")
	if p.OmpSessionsDir != want {
		t.Fatalf("OmpSessionsDir = %q, want %q", p.OmpSessionsDir, want)
	}
}

func TestCleanTitle(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"<USER_REQUEST>\nHello   world\n</USER_REQUEST>\n<ADDITIONAL_METADATA>ignored</ADDITIONAL_METADATA>", "Hello world"},
		{"<delta-environment>\nfoo\n</delta-environment>\nFix login bug", "Fix login bug"},
		{"<context ref=\"x\">abc</context>  修复报错", "修复报错"},
		{"   ", ""},
	}
	for _, tc := range cases {
		if got := CleanTitle(tc.in); got != tc.want {
			t.Fatalf("CleanTitle(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestPickBestTitle(t *testing.T) {
	t1 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(5 * time.Minute)
	t3 := t1.Add(10 * time.Minute)

	// Explicit title beats a newer non-explicit prompt title.
	got, ok := PickBestTitle([]store.AgentSession{
		{ID: "s1", Agent: "omp", Title: "Explicit OMP Title", ExplicitTitle: true, UpdatedAt: t1},
		{ID: "s2", Agent: "agy", Title: "Newer fallback prompt", ExplicitTitle: false, UpdatedAt: t3},
	})
	if !ok || got != "Explicit OMP Title" {
		t.Fatalf("PickBestTitle(explicit vs fallback) = (%q, %v), want (%q, true)", got, ok, "Explicit OMP Title")
	}

	// Among explicit titles, most recently updated wins.
	got, ok = PickBestTitle([]store.AgentSession{
		{ID: "s1", Agent: "omp", Title: "Older Explicit", ExplicitTitle: true, UpdatedAt: t1},
		{ID: "s2", Agent: "claude", Title: "Newer Explicit", ExplicitTitle: true, UpdatedAt: t2},
	})
	if !ok || got != "Newer Explicit" {
		t.Fatalf("PickBestTitle(two explicit) = (%q, %v), want (%q, true)", got, ok, "Newer Explicit")
	}

	// Among non-explicit titles, most recently updated wins.
	got, ok = PickBestTitle([]store.AgentSession{
		{ID: "s1", Agent: "agy", Title: "Older prompt", ExplicitTitle: false, UpdatedAt: t1},
		{ID: "s2", Agent: "codex", Title: "Newer prompt", ExplicitTitle: false, UpdatedAt: t2},
	})
	if !ok || got != "Newer prompt" {
		t.Fatalf("PickBestTitle(two fallback) = (%q, %v), want (%q, true)", got, ok, "Newer prompt")
	}

	if _, ok := PickBestTitle([]store.AgentSession{{ID: "empty", Title: "   "}}); ok {
		t.Fatal("expected PickBestTitle to ignore blank titles")
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
