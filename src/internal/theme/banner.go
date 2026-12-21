package theme

import "strings"

// Banner is the SUNFLAKE wordmark, drawn in big ASCII letters. It is five
// rows tall and 53 columns wide, so it fits above a screen on the 80-column
// console the installer runs on.
const Banner = "" +
	" ___   _   _   _  _   ___   _      _      _  __  ___ \n" +
	"/ __| | | | | | \\| | | __| | |    /_\\    | |/ / | __|\n" +
	"\\__ \\ | |_| | | .` | | _|  | |__ / _ \\   | ' /  | _| \n" +
	"|___/  \\___/  |_|\\_| |_|   |____ /_/ \\_\\ | . \\  |___|\n" +
	"                                         |_|\\_\\      \n"

// BannerView is the banner in the theme's bright green, without the leading
// and trailing blank lines.
func BannerView() string {
	return Title.Render(strings.Trim(Banner, "\n"))
}

// Tagline is the one line under the banner on the splash screen.
const Tagline = "a dendritic NixOS, grown from one seed"
