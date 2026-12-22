package hwlab

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf16"
)

// The UEFI global variable GUID, under which BootOrder, BootNext, BootCurrent
// and the Boot#### entries live.
const efiGlobalGUID = "8be4df61-93ca-11d2-aa0d-00e098032b8c"

// BootEntry is one UEFI boot option, read from efivars.
type BootEntry struct {
	Number      string // "0001"
	Description string // "Linux Boot Manager"
	Path        string // the EFI application path, from the device path
	Active      bool
}

// Name is the entry as the firmware menu shows it: "Boot0001 Linux Boot Manager".
func (e BootEntry) Name() string { return "Boot" + e.Number + " " + e.Description }

// ReadBootEntries reads every Boot#### variable in the efivars directory.
// The directory is /sys/firmware/efi/efivars on a real machine and a fake in
// the tests; the layout (4 attribute bytes, then the data) is the same.
func ReadBootEntries(dir string) ([]BootEntry, error) {
	names, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var entries []BootEntry
	for _, n := range names {
		name := n.Name()
		if !strings.HasPrefix(name, "Boot") || !strings.HasSuffix(name, "-"+efiGlobalGUID) {
			continue
		}
		number := strings.TrimSuffix(strings.TrimPrefix(name, "Boot"), "-"+efiGlobalGUID)
		if len(number) != 4 || strings.Trim(number, "0123456789abcdefABCDEF") != "" {
			continue // BootOrder, BootNext, BootCurrent have no number
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue // a variable can vanish between readdir and read
		}
		e := ParseBootEntry(number, data)
		entries = append(entries, e)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Number < entries[j].Number })
	return entries, nil
}

// ParseBootEntry decodes a Boot#### variable's data (attributes included).
func ParseBootEntry(number string, data []byte) BootEntry {
	e := BootEntry{Number: number}
	if len(data) <= 4 {
		return e
	}
	data = data[4:] // drop the efivar attributes
	if len(data) < 4 {
		return e
	}
	e.Active = binary.LittleEndian.Uint32(data)&1 != 0
	// EFI_LOAD_OPTION: Attributes (4), FilePathListLength (2), Description
	// (NUL-terminated UTF-16), then FilePathList (that many bytes, ending
	// with the 4-byte end node 7f ff 04 00). The order is the spec's, and
	// the real efivars confirm it.
	option := data[4:] // the efivar attributes are already dropped
	if len(option) < 2 {
		return e
	}
	pathLen := int(binary.LittleEndian.Uint16(option))
	after := option[2:]
	desc, consumed := utf16StringN(after)
	e.Description = desc
	path := after[consumed:]
	// The path list is the last pathLen bytes of the option; the
	// description sits between the length field and it.
	if pathLen > 0 && pathLen <= len(path) {
		path = path[len(path)-pathLen:]
	}
	e.Path = devicePathFile(path)
	return e
}

// devicePathFile finds the file-path node (type 4) in a device path and
// returns the UTF-16 path it carries.
func devicePathFile(path []byte) string {
	for i := 0; i+3 < len(path); {
		typ, sub := path[i], path[i+1]
		length := int(binary.LittleEndian.Uint16(path[i+2:]))
		if length < 4 || i+length > len(path) {
			return ""
		}
		if typ == 4 && sub == 4 {
			return utf16String(path[i+4 : i+length])
		}
		i += length
	}
	return ""
}

// utf16String decodes a NUL-terminated UTF-16LE string.
func utf16String(b []byte) string {
	s, _ := utf16StringN(b)
	return s
}

// utf16StringN decodes a NUL-terminated UTF-16LE string and returns the bytes
// it consumed, terminator included.
func utf16StringN(b []byte) (string, int) {
	var units []uint16
	for i := 0; i+1 < len(b); i += 2 {
		u := binary.LittleEndian.Uint16(b[i:])
		if u == 0 {
			return string(utf16.Decode(units)), i + 2
		}
		units = append(units, u)
	}
	return string(utf16.Decode(units)), len(b) &^ 1
}

// ReadBootVars reads BootOrder, BootCurrent and BootNext as comma-joined
// hex numbers ("" when the variable is absent).
func ReadBootVars(dir string) (order, current, next string, err error) {
	read := func(name string) ([]uint16, error) {
		data, err := os.ReadFile(filepath.Join(dir, name+"-"+efiGlobalGUID))
		if os.IsNotExist(err) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if len(data) < 4 {
			return nil, nil
		}
		data = data[4:]
		var nums []uint16
		for i := 0; i+1 < len(data); i += 2 {
			nums = append(nums, binary.LittleEndian.Uint16(data[i:]))
		}
		return nums, nil
	}
	join := func(nums []uint16) string {
		parts := make([]string, len(nums))
		for i, n := range nums {
			parts[i] = fmt.Sprintf("%04x", n)
		}
		return strings.Join(parts, ",")
	}
	var nums []uint16
	if nums, err = read("BootOrder"); err != nil {
		return "", "", "", err
	}
	order = join(nums)
	if nums, err = read("BootCurrent"); err != nil {
		return "", "", "", err
	}
	current = join(nums)
	if nums, err = read("BootNext"); err != nil {
		return "", "", "", err
	}
	next = join(nums)
	return order, current, next, nil
}

// ArmOneShot sets BootNext to the entry number ("0003"): the firmware boots
// it once and then falls back to BootOrder. The entry must exist. On a real
// machine this needs root and the efivarfs not read-only; the tests use a
// fake directory.
func ArmOneShot(dir, number string) error {
	entries, err := ReadBootEntries(dir)
	if err != nil {
		return err
	}
	found := false
	for _, e := range entries {
		if e.Number == number {
			found = true
		}
	}
	if !found {
		return fmt.Errorf("there is no Boot%s entry to arm", number)
	}
	var n uint16
	if _, err := fmt.Sscanf(number, "%04x", &n); err != nil {
		return fmt.Errorf("boot entry %q: %w", number, err)
	}
	data := make([]byte, 6)
	// Attributes: NON_VOLATILE | BOOTSERVICE_ACCESS | RUNTIME_ACCESS.
	binary.LittleEndian.PutUint32(data, 0x7)
	binary.LittleEndian.PutUint16(data[4:], n)
	return writeEFIVar(dir, "BootNext", data)
}

// DisarmOneShot removes BootNext.
func DisarmOneShot(dir string) error {
	err := os.Remove(filepath.Join(dir, "BootNext-"+efiGlobalGUID))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// writeEFIVar writes a variable the way efivarfs wants it: attributes, then
// the data. A variable that exists is immutable and must be removed first.
func writeEFIVar(dir, name string, data []byte) error {
	path := filepath.Join(dir, name+"-"+efiGlobalGUID)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("removing the old %s: %w", name, err)
	}
	return os.WriteFile(path, data, 0o644)
}
