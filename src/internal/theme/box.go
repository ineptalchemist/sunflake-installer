package theme

import "strings"

// Boxed draws content inside a titled box. A width above 0 caps the box's
// outer width; 0 lets the content decide. The title is the box's first line,
// in the title style, so a screen can name itself without a separate heading.
func Boxed(title, content string, width int) string {
	style := Box
	if title != "" {
		style = BoxTitle
	}
	if width > 0 {
		// lipgloss's Width covers the content and the padding; the border is
		// drawn around it.
		style = style.Width(width - style.GetHorizontalBorderSize())
	}
	if title == "" {
		return style.Render(content)
	}
	return style.Render(Title.Render(title) + "\n" + content)
}

// Screen is a whole screen: the banner, a box with the screen's title and
// body, then the key hints. width is the terminal's; a zero or small width
// still renders (the tests have no terminal). The box is at most 100 columns
// wide so a wide terminal does not stretch a short line across it.
func Screen(title, body, hints string, width int) string {
	boxWidth := 0
	if width > 0 {
		boxWidth = min(width, 100)
	}
	parts := []string{BannerView(), Boxed(title, body, boxWidth)}
	if hints != "" {
		parts = append(parts, Hint.Render(hints))
	}
	return strings.Join(parts, "\n\n")
}
