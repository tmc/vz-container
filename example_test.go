package main

import (
	"archive/tar"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
)

func ExampleRootfsBuilder_UnpackLayerReader() {
	var layer bytes.Buffer
	tw := tar.NewWriter(&layer)
	_ = tw.WriteHeader(&tar.Header{
		Name: "etc/hostname",
		Mode: 0644,
		Size: int64(len("guest\n")),
	})
	_, _ = tw.Write([]byte("guest\n"))
	_ = tw.Close()

	b, err := NewRootfsBuilder()
	if err != nil {
		fmt.Println(err)
		return
	}
	defer b.Close()

	if err := b.UnpackLayerReader(&layer, false); err != nil {
		fmt.Println(err)
		return
	}
	data, err := os.ReadFile(filepath.Join(b.RootfsPath(), "etc", "hostname"))
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Print(string(data))

	// Output:
	// guest
}
