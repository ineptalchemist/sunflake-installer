package engine

import (
	"fmt"
	"strings"

	"sunflake/installer/internal/hosts"
)

// NixString renders s as a Nix double-quoted string, or refuses what it cannot
// express: control characters other than the escapable ones, and `${`, which
// starts an antiquotation that no escape can neutralise inside double quotes.
func NixString(s string) (string, error) {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '$':
			if i+1 < len(s) && s[i+1] == '{' {
				return "", fmt.Errorf("Nix string cannot contain ${")
			}
			b.WriteByte(c)
		default:
			if c < 0x20 || c == 0x7f {
				return "", fmt.Errorf("Nix string cannot contain control character 0x%02x", c)
			}
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String(), nil
}

// DiskWrapper is the whole content of /run/sunflake/disk.nix. disko imports
// the file and reads `disko.devices`; the wrapper sets the device and a
// passwordFile for every LUKS partition. wrapperPath is where the wrapper
// lives on the medium; hostDisko is written as a Nix path literal.
func DiskWrapper(wrapperPath, device, diskoConfig string) (string, error) {
	// The device is validated first so that it cannot carry a Nix injection
	// in even if a caller skipped the pre-flight.
	if !plainDevice(device) {
		return "", fmt.Errorf("device %q is not a plain /dev/ path", device)
	}
	if !hosts.SafeRelativePath(diskoConfig) {
		return "", fmt.Errorf("diskoConfig %q is not a path relative to the flake root", diskoConfig)
	}
	if !hosts.SafeRelativePath(strings.TrimPrefix(wrapperPath, "/")) {
		return "", fmt.Errorf("wrapper path %q is not a plain absolute path", wrapperPath)
	}
	quoted, err := NixString(device)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("import %s { device = %s; hostDisko = /iso/sunflake/%s; }\n",
		wrapperPath, quoted, diskoConfig), nil
}

// plainDevice reports whether disk is a plain /dev/ path: the shape the
// pattern allows, and no `..` to walk out of /dev with.
func plainDevice(disk string) bool {
	if !devicePattern.MatchString(disk) {
		return false
	}
	for _, part := range strings.Split(disk, "/") {
		if part == ".." {
			return false
		}
	}
	return true
}
