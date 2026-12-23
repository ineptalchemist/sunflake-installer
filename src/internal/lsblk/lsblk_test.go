package lsblk

import (
	"strings"
	"testing"
)

func TestParseDisks(t *testing.T) {
	out := `{"blockdevices":[
	 {"name":"nvme0n1","size":500107862016,"model":"Samsung SSD 970","serial":"S466","tran":"nvme","type":"disk","rota":false,"mountpoints":[null],
	  "children":[
	   {"name":"nvme0n1p1","size":1073741824,"type":"part","fstype":"vfat","partlabel":"sunflake-tower-esp","mountpoints":["/boot"]},
	   {"name":"nvme0n1p2","size":884763262976,"type":"part","fstype":"crypto_LUKS","mountpoints":[],
	    "children":[{"name":"cryptroot","size":884746485760,"type":"crypt","fstype":"btrfs","mountpoints":["/","/nix"]}]}
	  ]},
	 {"name":"sda","size":1000204886016,"model":null,"serial":null,"tran":"usb","type":"disk","rota":true},
	 {"name":"sr0","size":912345678,"model":"QEMU_DVD-ROM","serial":"QM00001","tran":"sata","type":"rom","mountpoints":["/iso"]},
	 {"name":"loop0","size":123,"tran":"","type":"loop"}
	]}`
	disks, err := ParseDisks([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	if len(disks) != 4 {
		t.Fatalf("got %d disks, want 4", len(disks))
	}
	if disks[0].Name != "nvme0n1" || disks[0].Size != 500107862016 || disks[0].Tran != "nvme" || disks[0].Type != "disk" {
		t.Errorf("disk 0 = %+v", disks[0])
	}
	if disks[1].Model != "" || disks[1].Serial != "" {
		t.Errorf("null model/serial should decode empty: %+v", disks[1])
	}
	if disks[3].Type != "loop" || disks[3].Size != 123 {
		t.Errorf("disk 3 = %+v", disks[3])
	}
	if !disks[1].Rotational || disks[0].Rotational {
		t.Errorf("rotational flags = %t, %t; want false, true", disks[0].Rotational, disks[1].Rotational)
	}
	if len(disks[0].Mountpoints) != 0 {
		t.Errorf("a null mountpoint was kept: %q", disks[0].Mountpoints)
	}
	if got := strings.Join(disks[0].AllMountpoints(), ","); got != "/boot,/,/nix" {
		t.Errorf("AllMountpoints = %q", got)
	}
	if !disks[0].InUse() {
		t.Error("a partitioned disk is not InUse")
	}
	if disks[1].InUse() {
		t.Error("a blank disk is InUse")
	}
	if p := disks[0].Children; len(p) != 2 || p[0].FSType != "vfat" || p[0].PartLabel != "sunflake-tower-esp" || p[1].Children[0].Name != "cryptroot" {
		t.Errorf("children = %+v", disks[0].Children)
	}
	if got := strings.Join(disks[0].AllPartLabels(), ","); got != "sunflake-tower-esp" {
		t.Errorf("AllPartLabels = %q", got)
	}
	if _, err := ParseDisks([]byte("not json")); err == nil {
		t.Error("ParseDisks accepted invalid JSON")
	}
}

func TestParseMounts(t *testing.T) {
	out := `{"blockdevices":[
	 {"name":"nvme0n1","mountpoints":[null],"children":[
	   {"name":"nvme0n1p1","mountpoints":["/boot"]},
	   {"name":"nvme0n1p2","mountpoints":[null],"children":[
	     {"name":"cryptroot","mountpoints":["/","/nix"],"children":[
	       {"name":"vault","mountpoints":[null]}]}]}]}]}`
	mounts, err := ParseMounts([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(mounts, ",") != "/boot,/,/nix" {
		t.Errorf("mounts = %v", mounts)
	}
	mounts, err = ParseMounts([]byte(`{"blockdevices":[{"name":"sdb","mountpoints":[null]}]}`))
	if err != nil || len(mounts) != 0 {
		t.Errorf("blank disk: %v, %v", mounts, err)
	}
	if _, err := ParseMounts([]byte("")); err == nil {
		t.Error("ParseMounts accepted empty output")
	}
}

func TestParseSizeAndName(t *testing.T) {
	n, err := ParseSize([]byte("500107862016\n"))
	if err != nil || n != 500107862016 {
		t.Errorf("ParseSize = %d, %v", n, err)
	}
	if _, err := ParseSize([]byte("")); err == nil {
		t.Error("ParseSize accepted an empty size")
	}
	if got := ParseName([]byte("sdb\n")); got != "sdb" {
		t.Errorf("ParseName = %q", got)
	}
	if got := ParseName([]byte("\n")); got != "" {
		t.Errorf("ParseName of empty output = %q", got)
	}
}

func TestLabelAndGiB(t *testing.T) {
	d := Disk{Name: "nvme0n1", Size: 500107862016, Model: "Samsung SSD 970", Serial: "S466"}
	want := "/dev/nvme0n1  465.8 GiB  Samsung SSD 970  serial S466"
	if got := d.Label(); got != want {
		t.Errorf("Label() = %q, want %q", got, want)
	}
	if got := (Disk{Name: "sda", Size: 150 << 30}).Label(); got != "/dev/sda  150.0 GiB" {
		t.Errorf("Label() = %q", got)
	}
}
