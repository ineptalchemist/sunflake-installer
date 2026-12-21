package tui

import (
	"github.com/charmbracelet/huh"
	"github.com/charmbracelet/lipgloss"

	"sunflake/installer/internal/theme"
)

// formTheme is the huh theme the installer's forms wear: the same phosphor
// palette as the screens around them, with the focused field marked by a
// green bar rather than huh's default thick border. It lives here, not in
// theme, because theme is lipgloss only.
func formTheme() *huh.Theme {
	t := huh.ThemeBase()

	t.Focused.Base = t.Focused.Base.BorderStyle(lipgloss.ThickBorder()).BorderForeground(theme.ColorMuted)
	t.Focused.Card = t.Focused.Base
	t.Focused.Title = theme.Title
	t.Focused.NoteTitle = theme.Title.MarginBottom(1)
	t.Focused.Description = theme.MutedStyle
	t.Focused.ErrorIndicator = lipgloss.NewStyle().SetString(" *").Foreground(theme.ColorError)
	t.Focused.ErrorMessage = lipgloss.NewStyle().Foreground(theme.ColorError)
	t.Focused.SelectSelector = lipgloss.NewStyle().SetString("> ").Foreground(theme.ColorBright).Bold(true)
	t.Focused.NextIndicator = lipgloss.NewStyle().MarginLeft(1).SetString("->").Foreground(theme.ColorMuted)
	t.Focused.PrevIndicator = lipgloss.NewStyle().MarginRight(1).SetString("<-").Foreground(theme.ColorMuted)
	t.Focused.Option = theme.Text
	t.Focused.MultiSelectSelector = t.Focused.SelectSelector
	t.Focused.SelectedOption = theme.Selected
	t.Focused.SelectedPrefix = lipgloss.NewStyle().SetString("[x] ").Foreground(theme.ColorSuccess)
	t.Focused.UnselectedPrefix = lipgloss.NewStyle().SetString("[ ] ").Foreground(theme.ColorDim)
	t.Focused.UnselectedOption = theme.MutedStyle
	t.Focused.FocusedButton = lipgloss.NewStyle().Foreground(theme.ColorBackdrop).Background(theme.ColorBright).Bold(true)
	t.Focused.BlurredButton = lipgloss.NewStyle().Foreground(theme.ColorMuted)
	t.Focused.Next = t.Focused.FocusedButton
	t.Focused.TextInput.Cursor = lipgloss.NewStyle().Foreground(theme.ColorBright)
	t.Focused.TextInput.Placeholder = theme.DimStyle
	t.Focused.TextInput.Prompt = lipgloss.NewStyle().Foreground(theme.ColorText)

	t.Blurred = t.Focused
	t.Blurred.Base = t.Focused.Base.BorderStyle(lipgloss.HiddenBorder())
	t.Blurred.Card = t.Blurred.Base
	t.Blurred.NextIndicator = lipgloss.NewStyle()
	t.Blurred.PrevIndicator = lipgloss.NewStyle()

	t.Group.Title = theme.Title
	t.Group.Description = theme.MutedStyle
	return t
}
