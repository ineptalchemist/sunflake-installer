package engine

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// copyTree copies src to dst recursively, keeping every file's mode and
// adding the owner's write bit: the installer medium is read-only, and the
// copies are edited (hardware config) or handed to a user (repository).
// dst must not exist.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		out := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			mode := info.Mode().Perm() | 0o700
			if err := os.MkdirAll(out, mode); err != nil {
				return err
			}
			return os.Chmod(out, mode)
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(target, out)
		case info.Mode().IsRegular():
			mode := info.Mode().Perm() | 0o600
			if err := copyFile(path, out, mode); err != nil {
				return err
			}
			return nil
		default:
			return fmt.Errorf("%s: not a regular file, directory or link", path)
		}
	})
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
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
	return os.Chmod(dst, mode)
}

// replaceTree removes dst and copies src there, so a second attempt never
// sees files left by the first.
func replaceTree(src, dst string) error {
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return copyTree(src, dst)
}

// writeFile writes content to path with exactly mode, creating parents with
// dirMode. An existing file is truncated and re-chmodded: os.WriteFile alone
// would keep an older, wider mode.
func writeFile(path, content string, mode, dirMode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Chmod(mode); err != nil {
		return err
	}
	_, err = io.WriteString(f, content)
	return err
}

// writeSecret is writeFile for a passphrase: owner-only, and no trailing
// newline, so the passphrase is exactly what was typed whether or not the
// reader strips one.
func writeSecret(path, secret string) error {
	if strings.ContainsAny(secret, "\r\n") {
		return fmt.Errorf("%s: a secret must be a single line", path)
	}
	return writeFile(path, secret, 0o600, 0o700)
}

// chownRoot makes path root's. The installer runs as root, so its files
// already are, and this only matters if something else created them first.
// A process that is not root cannot give a file to root (EPERM, or EINVAL
// inside a user namespace); that is not treated as an error, because such a
// process is not doing a real install.
func chownRoot(path string) error {
	if err := os.Chown(path, 0, 0); err != nil && !errors.Is(err, fs.ErrPermission) && !errors.Is(err, syscall.EINVAL) {
		return err
	}
	return nil
}
