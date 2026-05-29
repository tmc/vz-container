// Package tarcopy writes and extracts uncompressed tar streams for directory
// copy operations.
package tarcopy

import (
	"archive/tar"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// WriteDir writes the contents of root to w as an uncompressed tar archive.
func WriteDir(w io.Writer, root string) error {
	tw := tar.NewWriter(w)
	defer tw.Close()

	return filepath.WalkDir(root, func(name string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name == root {
			return nil
		}

		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("stat %s: %w", name, err)
		}
		link := ""
		if info.Mode()&os.ModeSymlink != 0 {
			link, err = os.Readlink(name)
			if err != nil {
				return fmt.Errorf("readlink %s: %w", name, err)
			}
		}

		hdr, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return fmt.Errorf("tar header %s: %w", name, err)
		}
		rel, err := filepath.Rel(root, name)
		if err != nil {
			return fmt.Errorf("relative path %s: %w", name, err)
		}
		hdr.Name = filepath.ToSlash(rel)

		if err := tw.WriteHeader(hdr); err != nil {
			return fmt.Errorf("write header %s: %w", hdr.Name, err)
		}
		if !info.Mode().IsRegular() {
			return nil
		}

		f, err := os.Open(name)
		if err != nil {
			return fmt.Errorf("open %s: %w", name, err)
		}
		_, copyErr := io.Copy(tw, f)
		closeErr := f.Close()
		if copyErr != nil {
			return fmt.Errorf("copy %s: %w", name, copyErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close %s: %w", name, closeErr)
		}
		return nil
	})
}

// ExtractDir extracts an uncompressed tar archive from r into dir.
func ExtractDir(dir string, r io.Reader) error {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}

	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read header: %w", err)
		}

		name, err := cleanTarName(hdr.Name)
		if err != nil {
			return err
		}
		target := filepath.Join(dir, filepath.FromSlash(name))

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := mkdirAllNoSymlink(dir, name); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := mkdirAllNoSymlink(dir, path.Dir(name)); err != nil {
				return err
			}
			if err := refuseSymlink(target); err != nil {
				return err
			}
			if err := writeRegularFile(target, os.FileMode(hdr.Mode), tr); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if err := mkdirAllNoSymlink(dir, path.Dir(name)); err != nil {
				return err
			}
			if err := replaceSymlink(target, hdr.Linkname); err != nil {
				return err
			}
		case tar.TypeLink:
			linkName, err := cleanTarName(hdr.Linkname)
			if err != nil {
				return err
			}
			if err := mkdirAllNoSymlink(dir, path.Dir(name)); err != nil {
				return err
			}
			if err := refuseSymlink(target); err != nil {
				return err
			}
			if err := os.Link(filepath.Join(dir, filepath.FromSlash(linkName)), target); err != nil {
				return fmt.Errorf("link %s: %w", hdr.Name, err)
			}
		default:
			return fmt.Errorf("unsupported tar entry %s type %d", hdr.Name, hdr.Typeflag)
		}
	}
}

func cleanTarName(name string) (string, error) {
	if name == "" {
		return "", fmt.Errorf("empty tar entry name")
	}
	if strings.Contains(name, "\\") {
		return "", fmt.Errorf("invalid tar entry %q", name)
	}
	if path.IsAbs(name) {
		return "", fmt.Errorf("absolute tar entry %q", name)
	}
	clean := path.Clean(name)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("invalid tar entry %q", name)
	}
	return clean, nil
}

func mkdirAllNoSymlink(root, name string) error {
	if name == "." || name == "" {
		return nil
	}
	clean, err := cleanTarName(name)
	if err != nil {
		return err
	}
	current := root
	for _, elem := range strings.Split(clean, "/") {
		current = filepath.Join(current, elem)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			if err := os.Mkdir(current, 0755); err != nil && !os.IsExist(err) {
				return fmt.Errorf("mkdir %s: %w", current, err)
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("lstat %s: %w", current, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to follow symlink %s", current)
		}
		if !info.IsDir() {
			return fmt.Errorf("not a directory: %s", current)
		}
	}
	return nil
}

func refuseSymlink(name string) error {
	info, err := os.Lstat(name)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("lstat %s: %w", name, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to overwrite symlink %s", name)
	}
	return nil
}

func writeRegularFile(name string, mode os.FileMode, r io.Reader) error {
	if mode == 0 {
		mode = 0644
	}
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode.Perm())
	if err != nil {
		return fmt.Errorf("create %s: %w", name, err)
	}
	_, copyErr := io.Copy(f, r)
	closeErr := f.Close()
	if copyErr != nil {
		return fmt.Errorf("write %s: %w", name, copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close %s: %w", name, closeErr)
	}
	return nil
}

func replaceSymlink(name, target string) error {
	if err := os.Remove(name); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove %s: %w", name, err)
	}
	if err := os.Symlink(target, name); err != nil {
		return fmt.Errorf("symlink %s: %w", name, err)
	}
	return nil
}
