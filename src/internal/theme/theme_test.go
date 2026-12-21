package theme

import (
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
)

// hexOf is a style's foreground as a lipgloss colour string.
func hexOf(t *testing.T, s lipgloss.Style) string {
	t.Helper()
	c, ok := s.GetForeground().(lipgloss.Color)
	if !ok {
		t.Fatalf("foreground is %T, want a lipgloss.Color", s.GetForeground())
	}
	return strings.ToLower(string(c))
}

// rgb splits a #rrggbb colour into its channels.
func rgb(t *testing.T, hex string) (r, g, b int) {
	t.Helper()
	if len(hex) != 7 || hex[0] != '#' {
		t.Fatalf("%q is not a #rrggbb colour", hex)
	}
	for i, dst := range []*int{&r, &g, &b} {
		n, err := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
		if err != nil {
			t.Fatalf("%q: %v", hex, err)
		}
		*dst = int(n)
	}
	return r, g, b
}

func TestPaletteIsPhosphorGreen(t *testing.T) {
	// The readable text is green: green is the strongest channel.
	for _, hex := range []string{Foreground, Bright, Success, Muted} {
		r, g, b := rgb(t, hex)
		if g <= r || g <= b {
			t.Errorf("%s is not green-dominant (r=%d g=%d b=%d)", hex, r, g, b)
		}
	}
	// The backdrop is nearly black.
	r, g, b := rgb(t, Background)
	if max(r, g, b) > 32 {
		t.Errorf("the background %s is not dark (r=%d g=%d b=%d)", Background, r, g, b)
	}
	// Every colour is distinct enough to tell apart.
	seen := map[string]string{}
	for _, c := range []struct{ name, hex string }{
		{"Background", Background}, {"Dim", Dim}, {"Muted", Muted}, {"Foreground", Foreground},
		{"Bright", Bright}, {"Warn", Warn}, {"Error", Error}, {"Success", Success},
	} {
		if other, ok := seen[c.hex]; ok {
			t.Errorf("%s and %s are the same colour (%s)", c.name, other, c.hex)
		}
		seen[c.hex] = c.name
	}
	// Warn and Error are the two the person must not confuse.
	if Warn == Error {
		t.Error("warnings and errors are the same colour")
	}
}

func TestStylesCarryThePalette(t *testing.T) {
	cases := []struct {
		name  string
		style lipgloss.Style
		want  string
	}{
		{"Title", Title, Bright},
		{"Text", Text, Foreground},
		{"Muted", MutedStyle, Muted},
		{"Dim", DimStyle, Dim},
		{"Selected", Selected, Bright},
		{"Error", ErrorStyle, Error},
		{"Warn", WarnStyle, Warn},
		{"Success", SuccessStyle, Success},
		{"Key", Key, Bright},
		{"Hint", Hint, Muted},
	}
	for _, c := range cases {
		if got := hexOf(t, c.style); got != strings.ToLower(c.want) {
			t.Errorf("%s foreground = %s, want %s", c.name, got, c.want)
		}
	}
	if !Title.GetBold() || !Selected.GetBold() {
		t.Error("titles and the selected line should be bold")
	}
	if !ErrorStyle.GetBold() {
		t.Error("the error style should be bold")
	}
	if !Box.GetBorderTop() || !BoxTitle.GetBorderTop() {
		t.Error("boxes should have a border")
	}
}

func TestBanner(t *testing.T) {
	lines := strings.Split(strings.Trim(Banner, "\n"), "\n")
	if len(lines) != 5 {
		t.Fatalf("the banner is %d rows, want 5", len(lines))
	}
	for i, line := range lines {
		if len(line) != 53 {
			t.Errorf("banner row %d is %d columns, want 53 (every row the same width)", i, len(line))
		}
	}
	// The wordmark is drawn, not spelled: no plain "SUNFLAKE" in it.
	if strings.Contains(Banner, "SUNFLAKE") {
		t.Error("the banner is the plain word, not a wordmark")
	}
	// The view is the banner without its blank ends.
	view := BannerView()
	if strings.HasPrefix(view, "\n") || strings.HasSuffix(view, "\n") {
		t.Error("BannerView keeps the banner's blank ends")
	}
	if n := strings.Count(view, "\n"); n != len(lines)-1 {
		t.Errorf("BannerView has %d lines, want %d", n+1, len(lines))
	}
	if !strings.Contains(strings.Split(view, "\n")[1], "| __|") {
		t.Errorf("BannerView lost the first row: %q", view)
	}
}

func TestBoxed(t *testing.T) {
	box := Boxed("Host", "tower-amd\nsecond line", 40)
	if !strings.Contains(box, "Host") || !strings.Contains(box, "tower-amd") || !strings.Contains(box, "second line") {
		t.Errorf("the box lost its title or content:\n%s", box)
	}
	for _, line := range strings.Split(box, "\n") {
		if n := lipgloss.Width(line); n != 40 {
			t.Errorf("a box line is %d columns wide, want 40: %q", n, line)
		}
	}
	// Without a width the box hugs its content.
	if hugged := Boxed("", "x", 0); lipgloss.Width(hugged) > 10 {
		t.Errorf("an unsized box is %d columns wide: %q", lipgloss.Width(hugged), hugged)
	}
	// An empty title leaves no stray blank line.
	if strings.Contains(Boxed("", "x", 20), "\n\n") {
		t.Errorf("an untitled box has a blank line: %q", Boxed("", "x", 20))
	}
}

func TestScreen(t *testing.T) {
	screen := Screen("Network", "cache.nixos.org answers", "Enter moves on", 80)
	// Banner, box, hints: the banner first, the hints last.
	iBanner := strings.Index(screen, "| __|")
	iTitle := strings.Index(screen, "Network")
	iBody := strings.Index(screen, "cache.nixos.org answers")
	iHints := strings.Index(screen, "Enter moves on")
	if !(iBanner >= 0 && iBanner < iTitle && iTitle < iBody && iBody < iHints) {
		t.Errorf("screen order is wrong (banner %d, title %d, body %d, hints %d):\n%s",
			iBanner, iTitle, iBody, iHints, screen)
	}
	// The box is capped at 100 columns: a wide terminal does not stretch it.
	for _, line := range strings.Split(Screen("Network", "x", "", 500), "\n") {
		if lipgloss.Width(line) > 100 {
			t.Errorf("a line is %d columns wide on a 500-column terminal: %q", lipgloss.Width(line), line)
		}
	}
	// No hints, no trailing blank line.
	if strings.HasSuffix(Screen("T", "b", "", 80), "\n") {
		t.Error("a screen without hints ends in a blank line")
	}
	// A zero width (no terminal size yet) still renders everything.
	if small := Screen("T", "body", "hint", 0); !strings.Contains(small, "body") || !strings.Contains(small, "hint") {
		t.Errorf("a zero-width screen lost its content: %q", small)
	}
}
