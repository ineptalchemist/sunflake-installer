package hwlab

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// The results filesystem on the scratch disk is how a run survives a reboot:
// the installer medium and the running system's /var are not where a booted
// test image can leave a log. A small vfat filesystem on sdb (provisioned by
// `provision-results`) is mounted read-write and every run mirrors its record
// and its scanned artifacts there under <run-id>/.

// ResultsLabel is the filesystem label of the results area. FAT labels are
// at most 11 characters.
const ResultsLabel = "sunflake-hw"

// ResultsDisk resolves the scratch disk, which is the only place results may
// live. It never falls back to another disk.
func ResultsDisk(inv []Disk) (Disk, error) {
	d, err := Resolve(inv, RoleScratch)
	if err != nil {
		return Disk{}, fmt.Errorf("no results disk: %w", err)
	}
	if reasons := CheckForRole(d, RoleScratch); len(reasons) > 0 {
		return Disk{}, fmt.Errorf("the scratch disk is not usable: %s", strings.Join(reasons, "; "))
	}
	return d, nil
}

// MirrorResults copies a run's record and artifacts to the results
// filesystem mounted at mount, under <run-id>/. Every artifact is scanned
// first: a secret anywhere stops the mirror with nothing copied, so the
// results area never holds one.
func MirrorResults(stateDir, mount, runID string, secrets []string) error {
	info, err := os.Stat(mount)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("the results mount %s is not a directory", mount)
	}
	// The results area is never the running system's tree.
	if mount == "/" || strings.HasPrefix(mount, "/boot") || strings.HasPrefix(mount, "/nix") {
		return fmt.Errorf("%s is the running system, not the results disk", mount)
	}
	src := filepath.Join(stateDir, "runs", runID)
	if reasons := ScanDir(src, secrets); len(reasons) > 0 {
		return fmt.Errorf("refusing to mirror %s:\n  %s", runID, strings.Join(reasons, "\n  "))
	}
	dst := filepath.Join(mount, runID)
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	// The record is saved as run.json; it is the one file a later reader
	// needs first.
	record, err := LoadRun(RunPath(stateDir, runID))
	if err != nil {
		return err
	}
	recordJSON, err := marshalRun(record)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dst, "run.json"), recordJSON, 0o644); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if err := copyFile(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// copyFile copies a regular file, mode included, through a temp file and a
// rename so a reader never sees half of it.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}
