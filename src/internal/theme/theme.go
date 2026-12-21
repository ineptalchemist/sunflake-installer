// Package theme is the installer's look: a retro phosphor-green terminal
// theme built on lipgloss.
//
// It is presentation only, with no state of its own: the palette, the styles
// every screen shares, the ASCII banner and the box that frames a screen. The
// TUI decides what to show; this package decides how it looks.
//
// The palette is truecolor, and lipgloss downsamples it to whatever the
// terminal supports (256 or 16 colours), so a plain console still reads as
// green on black.
package theme

import "github.com/charmbracelet/lipgloss"

// The phosphor palette: a green-on-black CRT, with amber for warnings and a
// red that stays readable on black for errors.
const (
	// Background is the CRT's black, lifted a little from pure black.
	Background = "#0a0f0a"
	// Dim is the glow of unlit phosphor: separators, unselected options.
	Dim = "#1f4a1f"
	// Muted is text that matters less than the main line: hints, notes.
	Muted = "#4f8f4f"
	// Foreground is the normal phosphor green.
	Foreground = "#33ff66"
	// Bright is the hot centre of the beam: titles and the selected line.
	Bright = "#b6ffb6"
	// Warn is amber, for what will be destroyed or could go wrong.
	Warn = "#ffb000"
	// Error is a red that still reads on black.
	Error = "#ff4444"
	// Success is a finished step: a cooler green than the body text, so a
	// completed line reads as done rather than as another sentence.
	Success = "#5cffc4"
)

// The palette as lipgloss colours, for code that wants them directly.
var (
	ColorDim      = lipgloss.Color(Dim)
	ColorMuted    = lipgloss.Color(Muted)
	ColorText     = lipgloss.Color(Foreground)
	ColorBright   = lipgloss.Color(Bright)
	ColorWarn     = lipgloss.Color(Warn)
	ColorError    = lipgloss.Color(Error)
	ColorSuccess  = lipgloss.Color(Success)
	ColorBackdrop = lipgloss.Color(Background)
)

// The styles every screen shares. They are values: lipgloss styles are
// immutable, so a screen derives its own with .Width or .Margin and leaves
// these alone.
var (
	// Title is a screen's heading: bright and bold.
	Title = lipgloss.NewStyle().Foreground(ColorBright).Bold(true)
	// Subtitle is the line under a heading: which screen this is.
	Subtitle = lipgloss.NewStyle().Foreground(ColorMuted)
	// Text is ordinary body text.
	Text = lipgloss.NewStyle().Foreground(ColorText)
	// MutedStyle is secondary text: hints, notes, anything that recedes.
	MutedStyle = lipgloss.NewStyle().Foreground(ColorMuted)
	// DimStyle is nearly invisible: separators and unlit options.
	DimStyle = lipgloss.NewStyle().Foreground(ColorDim)
	// Selected is the line the cursor is on.
	Selected = lipgloss.NewStyle().Foreground(ColorBright).Bold(true)
	// ErrorStyle is a failure.
	ErrorStyle = lipgloss.NewStyle().Foreground(ColorError).Bold(true)
	// WarnStyle is something to read before going on.
	WarnStyle = lipgloss.NewStyle().Foreground(ColorWarn)
	// SuccessStyle is a finished thing.
	SuccessStyle = lipgloss.NewStyle().Foreground(ColorSuccess).Bold(true)
	// Key is a key's name in a hint line.
	Key = lipgloss.NewStyle().Foreground(ColorBright)
	// Hint is the rest of a hint line.
	Hint = lipgloss.NewStyle().Foreground(ColorMuted)

	// Box frames a screen. The border is the plain one: its line-drawing
	// characters are in every console font, where the rounded corners are
	// not.
	Box = lipgloss.NewStyle().
		Border(lipgloss.NormalBorder()).
		BorderForeground(ColorDim).
		Padding(0, 2)
	// BoxTitle is a box around the thing that matters now.
	BoxTitle = Box.BorderForeground(ColorMuted)
)
