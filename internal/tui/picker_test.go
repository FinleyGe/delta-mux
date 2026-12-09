package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/FinleyGe/delta-mux/internal/store"
)

func TestSessionPickerModel(t *testing.T) {
	now := time.Now().UTC()
	sessions := []store.AgentSession{
		{ID: "agy-11111111", Agent: "agy", Title: "排查登录回调问题", MountDir: "/tmp/mnt/a", UpdatedAt: now.Add(-2 * time.Minute)},
		{ID: "agy-22222222", Agent: "agy", Title: "Refactor auth", MountDir: "/tmp/mnt/a", UpdatedAt: now.Add(-2 * time.Hour)},
	}

	// Move down and press Enter -> resumes second session.
	m := newSessionPickerModel(SessionPickerOptions{
		NodeName: "OAuth Auth",
		Agent:    "agy",
		Sessions: sessions,
	})
	v := m.View()
	if !strings.Contains(v, "排查登录回调问题") || !strings.Contains(v, "Start new agy session") {
		t.Fatalf("unexpected picker view:\n%s", v)
	}
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	m = updated.(sessionPickerModel)
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(sessionPickerModel)
	if m.result.Action != "resume" || m.result.SessionID != "agy-22222222" {
		t.Fatalf("expected resume agy-22222222, got %+v", m.result)
	}

	// Quick select '1' -> resumes first session immediately.
	m2 := newSessionPickerModel(SessionPickerOptions{NodeName: "OAuth", Agent: "agy", Sessions: sessions})
	updated, _ = m2.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}})
	m2 = updated.(sessionPickerModel)
	if m2.result.Action != "resume" || m2.result.SessionID != "agy-11111111" {
		t.Fatalf("expected quick-select 1 -> agy-11111111, got %+v", m2.result)
	}

	// Press 'n' -> new session.
	m3 := newSessionPickerModel(SessionPickerOptions{NodeName: "OAuth", Agent: "claude", Sessions: sessions})
	updated, _ = m3.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	m3 = updated.(sessionPickerModel)
	if m3.result.Action != "new" {
		t.Fatalf("expected action=new, got %+v", m3.result)
	}

	// Press Esc -> cancel.
	m4 := newSessionPickerModel(SessionPickerOptions{NodeName: "OAuth", Agent: "codex", Sessions: sessions})
	updated, _ = m4.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m4 = updated.(sessionPickerModel)
	if m4.result.Action != "cancel" {
		t.Fatalf("expected action=cancel, got %+v", m4.result)
	}
}
