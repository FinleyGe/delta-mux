package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/FinleyGe/delta-mux/internal/store"
)

// SessionPickerOptions configures the standalone interactive session picker used by shims and CLI.
type SessionPickerOptions struct {
	NodeName string
	Agent    string
	Theme    string
	Sessions []store.AgentSession
}

// SessionPickerResult holds the user's selection from the session picker.
type SessionPickerResult struct {
	Action    string // "resume", "new", or "cancel"
	SessionID string
	Agent     string
	MountDir  string
}

type sessionPickerModel struct {
	nodeName string
	agent    string
	sessions []store.AgentSession
	cursor   int // 0..len(sessions)-1 = existing sessions; len(sessions) = start new
	width    int
	height   int
	result   SessionPickerResult
	done     bool
}

func newSessionPickerModel(opts SessionPickerOptions) sessionPickerModel {
	return sessionPickerModel{
		nodeName: opts.NodeName,
		agent:    opts.Agent,
		sessions: opts.Sessions,
		cursor:   0,
		result:   SessionPickerResult{Action: "cancel"},
	}
}

func (m sessionPickerModel) Init() tea.Cmd { return nil }

func (m sessionPickerModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil
	case tea.KeyMsg:
		total := len(m.sessions) + 1 // extra row for "[+] Start new session"
		switch msg.String() {
		case "ctrl+c", "esc", "q":
			m.result = SessionPickerResult{Action: "cancel"}
			m.done = true
			return m, tea.Quit
		case "up", "k":
			if m.cursor > 0 {
				m.cursor--
			} else {
				m.cursor = total - 1
			}
			return m, nil
		case "down", "j":
			m.cursor = (m.cursor + 1) % total
			return m, nil
		case "n":
			m.result = SessionPickerResult{Action: "new", Agent: m.agent}
			m.done = true
			return m, tea.Quit
		case "enter":
			if m.cursor >= 0 && m.cursor < len(m.sessions) {
				s := m.sessions[m.cursor]
				m.result = SessionPickerResult{
					Action:    "resume",
					SessionID: s.ID,
					Agent:     s.Agent,
					MountDir:  s.MountDir,
				}
			} else {
				m.result = SessionPickerResult{Action: "new", Agent: m.agent}
			}
			m.done = true
			return m, tea.Quit
		default:
			key := msg.String()
			if len(key) == 1 && key[0] >= '1' && key[0] <= '9' {
				idx := int(key[0] - '1')
				if idx < len(m.sessions) {
					s := m.sessions[idx]
					m.result = SessionPickerResult{
						Action:    "resume",
						SessionID: s.ID,
						Agent:     s.Agent,
						MountDir:  s.MountDir,
					}
					m.done = true
					return m, tea.Quit
				}
			}
		}
	}
	return m, nil
}

func (m sessionPickerModel) View() string {
	box := renderSessionListBox(
		fmt.Sprintf("Resume %s Session", strings.ToUpper(m.agent)),
		m.nodeName,
		m.sessions,
		m.cursor,
		m.agent,
		false,
		"",
		"",
	)
	if m.width > 0 && m.height > 0 {
		return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, box)
	}
	return box
}

// RunSessionPicker displays an interactive Bubbletea session picker on /dev/tty so stdout
// remains clean for machine-readable output when invoked from shell shims.
func RunSessionPicker(opts SessionPickerOptions) (SessionPickerResult, error) {
	ApplyTheme(opts.Theme)
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return SessionPickerResult{Action: "new", Agent: opts.Agent}, err
	}
	defer tty.Close()

	m := newSessionPickerModel(opts)
	p := tea.NewProgram(m,
		tea.WithInput(tty),
		tea.WithOutput(tty),
		tea.WithAltScreen(),
	)
	finalModel, err := p.Run()
	if err != nil {
		return SessionPickerResult{Action: "cancel"}, err
	}
	if pm, ok := finalModel.(sessionPickerModel); ok {
		return pm.result, nil
	}
	return SessionPickerResult{Action: "cancel"}, nil
}

func renderSessionListBox(title, subtitle string, sessions []store.AgentSession, cursor int, newAgentLabel string, showAgentBadge bool, notice string, footerHint string) string {
	var b strings.Builder
	b.WriteString(styleModalTitle.Render(title))
	b.WriteString("\n")
	if strings.TrimSpace(subtitle) != "" {
		b.WriteString(styleMuted.Render(subtitle))
		b.WriteString("\n")
	}
	b.WriteString("\n")

	multiDir := hasMultipleMountDirs(sessions)

	if len(sessions) == 0 {
		b.WriteString(styleMuted.Render("  No previous sessions found for this active mount.") + "\n\n")
	} else {
		maxShow := len(sessions)
		if maxShow > 12 {
			maxShow = 12
		}
		start := 0
		if cursor >= maxShow && cursor < len(sessions) {
			start = cursor - maxShow + 1
		}
		end := start + maxShow
		if end > len(sessions) {
			end = len(sessions)
		}

		for i := start; i < end; i++ {
			s := sessions[i]
			num := "  "
			if i < 9 {
				num = fmt.Sprintf("%d.", i+1)
			}
			label := strings.TrimSpace(s.Title)
			if label == "" {
				label = "(untitled session)"
			}
			metaParts := []string{}
			if showAgentBadge && s.Agent != "" {
				metaParts = append(metaParts, "["+s.Agent+"]")
			}
			if multiDir && s.MountDir != "" {
				metaParts = append(metaParts, filepath.Base(s.MountDir))
			}
			ts := s.UpdatedAt
			if ts.IsZero() {
				ts = s.CreatedAt
			}
			if rel := formatRelativeTime(ts); rel != "" {
				metaParts = append(metaParts, rel)
			}
			shortID := s.ID
			if len(shortID) > 8 {
				shortID = shortID[:8]
			}
			metaParts = append(metaParts, shortID)
			meta := strings.Join(metaParts, " · ")

			prefix := fmt.Sprintf(" %s ", num)
			if showAgentBadge && s.Agent != "" {
				// Show compact agent badge upfront as well as metadata on right.
				metaParts = metaParts[1:]
				meta = strings.Join(metaParts, " · ")
				prefix = fmt.Sprintf(" %s [%-6s] ", num, s.Agent)
			}

			titleBudget := 44
			if !showAgentBadge {
				titleBudget = 50
			}
			lineText := fmt.Sprintf("%s%s  %s", prefix, padOrTrim(label, titleBudget), meta)
			if i == cursor {
				b.WriteString(styleRowSelected.Render(padOrTrim(lineText, 82)) + "\n")
			} else {
				b.WriteString(styleRowNormal.Render(padOrTrim(lineText, 82)) + "\n")
			}
		}
		if len(sessions) > maxShow {
			b.WriteString(styleSubtle.Render(fmt.Sprintf("  ... %d total sessions", len(sessions))) + "\n")
		}
		b.WriteString("\n")
	}

	newLabel := "[+] Start new session"
	if strings.TrimSpace(newAgentLabel) != "" {
		newLabel = fmt.Sprintf("[+] Start new %s session", newAgentLabel)
	}
	if cursor == len(sessions) {
		b.WriteString(styleRowSelected.Render(padOrTrim("  "+newLabel, 82)) + "\n")
	} else {
		b.WriteString(styleKeyHint.Render("  "+newLabel) + "\n")
	}

	if strings.TrimSpace(notice) != "" {
		b.WriteString("\n" + styleWarn.Render("  "+notice) + "\n")
	}
	b.WriteString("\n")
	if strings.TrimSpace(footerHint) == "" {
		footerHint = "↑/↓ or j/k move  ·  1-9 quick select  ·  Enter confirm  ·  n new  ·  Esc cancel"
	}
	b.WriteString(styleMuted.Render(footerHint))
	return styleModal.Render(b.String())
}

func hasMultipleMountDirs(sessions []store.AgentSession) bool {
	first := ""
	for _, s := range sessions {
		d := strings.TrimSpace(s.MountDir)
		if d == "" {
			continue
		}
		if first == "" {
			first = d
		} else if d != first {
			return true
		}
	}
	return false
}

func formatRelativeTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	default:
		return t.Local().Format("Jan 2")
	}
}
