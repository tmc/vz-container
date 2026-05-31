package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func writeSysctls(root string, settings map[string]string) error {
	for key, value := range settings {
		name := strings.ReplaceAll(key, ".", string(filepath.Separator))
		path := filepath.Join(root, name)
		if err := writeSysctl(path, value); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
	}
	return nil
}

func writeSysctl(path, value string) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	_, writeErr := io.WriteString(f, value)
	closeErr := f.Close()
	if writeErr != nil {
		return fmt.Errorf("write: %w", writeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close: %w", closeErr)
	}
	return nil
}
