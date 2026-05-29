package tarcopy

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteExtractDir(t *testing.T) {
	src := t.TempDir()
	if err := os.Mkdir(filepath.Join(src, "sub"), 0755); err != nil {
		t.Fatalf("Mkdir sub: %v", err)
	}
	if err := os.WriteFile(filepath.Join(src, "sub", "file.txt"), []byte("hello"), 0640); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.Symlink("sub/file.txt", filepath.Join(src, "link")); err != nil {
		t.Fatalf("Symlink: %v", err)
	}

	var buf bytes.Buffer
	if err := WriteDir(&buf, src); err != nil {
		t.Fatalf("WriteDir: %v", err)
	}

	dst := t.TempDir()
	if err := ExtractDir(dst, &buf); err != nil {
		t.Fatalf("ExtractDir: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dst, "sub", "file.txt"))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(data) != "hello" {
		t.Fatalf("file data = %q, want hello", data)
	}
	link, err := os.Readlink(filepath.Join(dst, "link"))
	if err != nil {
		t.Fatalf("Readlink: %v", err)
	}
	if link != "sub/file.txt" {
		t.Fatalf("link = %q, want sub/file.txt", link)
	}
}

func TestExtractDirRejectsTraversal(t *testing.T) {
	tests := []struct {
		name string
		hdr  *tar.Header
	}{
		{
			name: "absolute name",
			hdr:  &tar.Header{Name: "/tmp/file", Typeflag: tar.TypeReg},
		},
		{
			name: "dot dot",
			hdr:  &tar.Header{Name: "../file", Typeflag: tar.TypeReg},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			tw := tar.NewWriter(&buf)
			if err := tw.WriteHeader(tt.hdr); err != nil {
				t.Fatalf("WriteHeader: %v", err)
			}
			if err := tw.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}

			if err := ExtractDir(t.TempDir(), &buf); err == nil {
				t.Fatalf("ExtractDir succeeded, want error")
			}
		})
	}
}

func TestExtractDirRejectsSymlinkAncestor(t *testing.T) {
	t.Run("existing", func(t *testing.T) {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		if err := tw.WriteHeader(&tar.Header{Name: "dir/file", Typeflag: tar.TypeReg, Mode: 0644, Size: 4}); err != nil {
			t.Fatalf("WriteHeader: %v", err)
		}
		if _, err := tw.Write([]byte("data")); err != nil {
			t.Fatalf("Write: %v", err)
		}
		if err := tw.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}

		dst := t.TempDir()
		if err := os.Symlink(t.TempDir(), filepath.Join(dst, "dir")); err != nil {
			t.Fatalf("Symlink: %v", err)
		}
		if err := ExtractDir(dst, &buf); err == nil {
			t.Fatalf("ExtractDir succeeded, want error")
		}
	})

	t.Run("archive", func(t *testing.T) {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		if err := tw.WriteHeader(&tar.Header{Name: "dir", Linkname: t.TempDir(), Typeflag: tar.TypeSymlink}); err != nil {
			t.Fatalf("WriteHeader symlink: %v", err)
		}
		if err := tw.WriteHeader(&tar.Header{Name: "dir/file", Typeflag: tar.TypeReg, Mode: 0644, Size: 4}); err != nil {
			t.Fatalf("WriteHeader file: %v", err)
		}
		if _, err := tw.Write([]byte("data")); err != nil {
			t.Fatalf("Write: %v", err)
		}
		if err := tw.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}

		if err := ExtractDir(t.TempDir(), &buf); err == nil {
			t.Fatalf("ExtractDir succeeded, want error")
		}
	})
}

func TestExtractDirKeepsSymlinkTarget(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Name: "link", Linkname: "/tmp/file", Typeflag: tar.TypeSymlink}); err != nil {
		t.Fatalf("WriteHeader: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	dst := t.TempDir()
	if err := ExtractDir(dst, &buf); err != nil {
		t.Fatalf("ExtractDir: %v", err)
	}
	link, err := os.Readlink(filepath.Join(dst, "link"))
	if err != nil {
		t.Fatalf("Readlink: %v", err)
	}
	if link != "/tmp/file" {
		t.Fatalf("link = %q, want /tmp/file", link)
	}
}
