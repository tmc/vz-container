package tarcopy

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
)

func Example() {
	src, err := os.MkdirTemp("", "tarcopy-src-*")
	if err != nil {
		fmt.Println(err)
		return
	}
	defer os.RemoveAll(src)
	if err := os.WriteFile(filepath.Join(src, "hello.txt"), []byte("hello\n"), 0644); err != nil {
		fmt.Println(err)
		return
	}

	var archive bytes.Buffer
	if err := WriteDir(&archive, src); err != nil {
		fmt.Println(err)
		return
	}

	dst, err := os.MkdirTemp("", "tarcopy-dst-*")
	if err != nil {
		fmt.Println(err)
		return
	}
	defer os.RemoveAll(dst)
	if err := ExtractDir(dst, &archive); err != nil {
		fmt.Println(err)
		return
	}

	data, err := os.ReadFile(filepath.Join(dst, "hello.txt"))
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Print(string(data))

	// Output:
	// hello
}
