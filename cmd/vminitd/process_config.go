//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"google.golang.org/grpc/codes"
)

type parsedProcessConfig struct {
	Spec     ProcessSpec
	FullOCI  bool
	RootPath string
	Hostname string
}

type ociRootSpec struct {
	Path string `json:"path"`
}

func parseProcessConfig(data []byte) (parsedProcessConfig, error) {
	var cfg parsedProcessConfig
	if len(data) == 0 {
		return cfg, nil
	}

	var probe struct {
		Process  json.RawMessage `json:"process"`
		Root     json.RawMessage `json:"root"`
		Linux    json.RawMessage `json:"linux"`
		Hostname *string         `json:"hostname"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return cfg, fmt.Errorf("parse json: %w", err)
	}

	fullOCI := len(probe.Process) != 0 || len(probe.Root) != 0 || len(probe.Linux) != 0 || probe.Hostname != nil
	if !fullOCI {
		if err := json.Unmarshal(data, &cfg.Spec); err != nil {
			return cfg, fmt.Errorf("parse process spec: %w", err)
		}
		return cfg, nil
	}

	if len(probe.Process) == 0 {
		return cfg, processErrorf(codes.InvalidArgument, "runtime spec without process field present")
	}
	if len(probe.Root) == 0 {
		return cfg, processErrorf(codes.InvalidArgument, "runtime spec without root field present")
	}

	if err := json.Unmarshal(probe.Process, &cfg.Spec); err != nil {
		return cfg, fmt.Errorf("parse oci process: %w", err)
	}
	var root ociRootSpec
	if err := json.Unmarshal(probe.Root, &root); err != nil {
		return cfg, fmt.Errorf("parse oci root: %w", err)
	}
	if cfg.Spec.Cwd == "" {
		cfg.Spec.Cwd = "/"
	}
	cfg.FullOCI = true
	cfg.RootPath = root.Path
	if probe.Hostname != nil {
		cfg.Hostname = *probe.Hostname
	}
	return cfg, nil
}

func writeOCIHostname(rootPath, hostname string) error {
	if rootPath == "" || hostname == "" {
		return nil
	}
	etc := filepath.Join(rootPath, "etc")
	if err := os.MkdirAll(etc, 0755); err != nil {
		return fmt.Errorf("mkdir etc: %w", err)
	}
	if err := os.WriteFile(filepath.Join(etc, "hostname"), []byte(hostname), 0644); err != nil {
		return fmt.Errorf("write hostname: %w", err)
	}
	return nil
}
