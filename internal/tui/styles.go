package tui

import (
	"os"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/lipgloss"
)

// ApplyTheme applies an explicit theme override ("light" or "dark") from config or DELTA_MUX_THEME.
// When empty or "auto", Lipgloss detects the terminal background automatically via OSC 11 / COLORFGBG.
func ApplyTheme(theme string) {
	t := strings.ToLower(strings.TrimSpace(theme))
	if env := strings.ToLower(strings.TrimSpace(os.Getenv("DELTA_MUX_THEME"))); env != "" {
		t = env
	}
	switch t {
	case "light":
		lipgloss.SetHasDarkBackground(false)
	case "dark":
		lipgloss.SetHasDarkBackground(true)
	}
}

func styleTextInput(ti *textinput.Model) {
	ti.PromptStyle = lipgloss.NewStyle().Foreground(colorAccent).Bold(true)
	ti.TextStyle = lipgloss.NewStyle().Foreground(colorText)
	ti.PlaceholderStyle = lipgloss.NewStyle().Foreground(colorSubtle)
	ti.Cursor.Style = lipgloss.NewStyle().Foreground(colorAccent)
}

var (
	colorBgSelected  = lipgloss.AdaptiveColor{Light: "#DBEAFE", Dark: "#222B3A"}
	colorBorder      = lipgloss.AdaptiveColor{Light: "#CBD5E1", Dark: "#2A3140"}
	colorBorderFocus = lipgloss.AdaptiveColor{Light: "#2563EB", Dark: "#5B9CF6"}
	colorText        = lipgloss.AdaptiveColor{Light: "#0F172A", Dark: "#E5E9F0"}
	colorMuted       = lipgloss.AdaptiveColor{Light: "#475569", Dark: "#8B95A8"}
	colorSubtle      = lipgloss.AdaptiveColor{Light: "#64748B", Dark: "#5A647A"}
	colorAccent      = lipgloss.AdaptiveColor{Light: "#1D4ED8", Dark: "#5B9CF6"}
	colorGreen       = lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#4ADE80"}
	colorRed         = lipgloss.AdaptiveColor{Light: "#DC2626", Dark: "#F87171"}
	colorAmber       = lipgloss.AdaptiveColor{Light: "#B45309", Dark: "#FBBF24"}
	colorCyan        = lipgloss.AdaptiveColor{Light: "#0369A1", Dark: "#38BDF8"}

	styleHeader = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorText).
			Padding(0, 1)

	styleBadge = lipgloss.NewStyle().
			Foreground(colorAccent).
			Bold(true)

	styleMuted = lipgloss.NewStyle().
			Foreground(colorMuted)

	styleSubtle = lipgloss.NewStyle().
			Foreground(colorSubtle)

	styleGroupHeader = lipgloss.NewStyle().
				Foreground(colorMuted).
				Bold(true)

	styleGroupHeaderSelected = lipgloss.NewStyle().
					Foreground(colorText).
					Background(colorBgSelected).
					Bold(true)

	styleRowNormal = lipgloss.NewStyle().
			Foreground(colorText)

	styleRowSelected = lipgloss.NewStyle().
				Foreground(colorText).
				Background(colorBgSelected).
				Bold(true)

	styleRowArchived = lipgloss.NewStyle().
				Foreground(colorSubtle)

	styleDotActive = lipgloss.NewStyle().Foreground(colorAccent)
	styleDotDirty  = lipgloss.NewStyle().Foreground(colorAmber)
	styleDotIdle   = lipgloss.NewStyle().Foreground(colorSubtle)
	styleDotError  = lipgloss.NewStyle().Foreground(colorRed).Bold(true)

	stylePane = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colorBorder).
			Foreground(colorText).
			Padding(0, 1)

	stylePaneFocused = lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(colorBorderFocus).
				Foreground(colorText).
				Padding(0, 1)

	styleModal = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colorBorderFocus).
			Foreground(colorText).
			Padding(1, 2)

	styleModalTitle = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorAccent)

	styleLabel = lipgloss.NewStyle().
			Foreground(colorMuted).
			Bold(true)

	styleSuccess   = lipgloss.NewStyle().Foreground(colorGreen).Bold(true)
	styleError     = lipgloss.NewStyle().Foreground(colorRed).Bold(true)
	styleErrBanner = lipgloss.NewStyle().Foreground(colorRed).Bold(true).Padding(0, 1)
	styleWarn      = lipgloss.NewStyle().Foreground(colorAmber).Bold(true)

	styleDiffAdd    = lipgloss.NewStyle().Foreground(colorGreen)
	styleDiffDel    = lipgloss.NewStyle().Foreground(colorRed)
	styleDiffHunk   = lipgloss.NewStyle().Foreground(colorCyan)
	styleDiffHeader = lipgloss.NewStyle().Foreground(colorText).Bold(true)

	styleKeyHint = lipgloss.NewStyle().Foreground(colorAccent).Bold(true)
	styleKeyDesc = lipgloss.NewStyle().Foreground(colorMuted)
)
