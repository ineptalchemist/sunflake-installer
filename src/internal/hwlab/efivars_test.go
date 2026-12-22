package hwlab

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// efiVars builds a fake efivars directory with the globals and a couple of
// boot entries, the way the firmware lays them out: 4 attribute bytes, then
// the variable's data.
func efiVars(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	global := "8be4df61-93ca-11d2-aa0d-00e098032b8c"
	// BootOrder: Boot0001, Boot0003.
	order := make([]byte, 4+4)
	binary.LittleEndian.PutUint16(order[4:], 1)
	binary.LittleEndian.PutUint16(order[6:], 3)
	// BootCurrent: 1.
	current := make([]byte, 4+2)
	binary.LittleEndian.PutUint16(current[4:], 1)
	files := map[string][]byte{
		"BootOrder-" + global:   order,
		"BootCurrent-" + global: current,
		"Boot0001-" + global:    bootEntry("Linux Boot Manager", `\EFI\systemd\systemd-bootx64.efi`),
		"Boot0003-" + global:    bootEntry("UEFI OS", `\EFI\BOOT\BOOTX64.EFI`),
		"Boot0000-" + global:    bootEntry("Windows Boot Manager", `\EFI\Microsoft\Boot\bootmgfw.efi`),
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// bootEntry encodes a Boot#### variable the way the firmware does:
// efivar attributes, LoadOption attributes, FilePathListLength, the UTF-16
// description, then the device path (hard-drive node, file-path node, end).
func bootEntry(desc, path string) []byte {
	var data []byte
	data = append(data, 0, 0, 0, 0) // efivar attributes (4 bytes)
	data = append(data, 1, 0, 0, 0) // LoadOptionAttributes: LOAD_OPTION_ACTIVE
	// The path list: hard-drive node (type 4, subtype 1, length 42), then
	// the file-path node (type 4, subtype 4), then the end node.
	hd := make([]byte, 42)
	hd[0], hd[1], hd[2], hd[3] = 0x04, 0x01, 0x2a, 0x00
	hd[4] = 1 // partition number
	filePath := utf16LE(path)
	length := 4 + len(filePath) + 2
	pathList := append([]byte{}, hd...)
	pathList = append(pathList, 0x04, 0x04, byte(length), byte(length>>8))
	pathList = append(pathList, filePath...)
	pathList = append(pathList, 0, 0)                   // the path's NUL
	pathList = append(pathList, 0x7f, 0xff, 0x04, 0x00) // end of the device path
	data = append(data, byte(len(pathList)), byte(len(pathList)>>8))
	for _, r := range desc {
		data = append(data, byte(r), 0)
	}
	data = append(data, 0, 0)
	data = append(data, pathList...)
	return data
}

// utf16LE encodes s as UTF-16LE (ASCII is enough for the fixtures).
func utf16LE(s string) []byte {
	var b []byte
	for _, r := range s {
		b = append(b, byte(r), byte(r>>8))
	}
	return b
}

func TestReadBootEntries(t *testing.T) {
	dir := efiVars(t)
	entries, err := ReadBootEntries(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("got %d entries, want 3", len(entries))
	}
	byNum := map[string]BootEntry{}
	for _, e := range entries {
		byNum[e.Number] = e
	}
	if e := byNum["0001"]; e.Description != "Linux Boot Manager" || e.Path != `\EFI\systemd\systemd-bootx64.efi` {
		t.Errorf("Boot0001 = %+v", e)
	}
	if e := byNum["0003"]; e.Description != "UEFI OS" || !e.Active {
		t.Errorf("Boot0003 = %+v", e)
	}
	order, current, next, err := ReadBootVars(dir)
	if err != nil {
		t.Fatal(err)
	}
	if order != "0001,0003" || current != "0001" || next != "" {
		t.Errorf("order=%q current=%q next=%q", order, current, next)
	}
}

func TestArmOneShot(t *testing.T) {
	dir := efiVars(t)
	// Arm Boot0003 as the next boot.
	if err := ArmOneShot(dir, "0003"); err != nil {
		t.Fatal(err)
	}
	_, _, next, err := ReadBootVars(dir)
	if err != nil {
		t.Fatal(err)
	}
	if next != "0003" {
		t.Errorf("BootNext = %q, want 0003", next)
	}
	// A one-shot entry that is not in the order is fine; one that does not
	// exist is a refusal.
	if err := ArmOneShot(dir, "0009"); err == nil {
		t.Error("armed a boot entry that does not exist")
	}
	// Disarm removes it.
	if err := DisarmOneShot(dir); err != nil {
		t.Fatal(err)
	}
	if _, _, next, _ := ReadBootVars(dir); next != "" {
		t.Errorf("BootNext = %q after disarm", next)
	}
}

func TestReadBootEntriesHandlesEmptyDir(t *testing.T) {
	entries, err := ReadBootEntries(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("entries = %v", entries)
	}
}
