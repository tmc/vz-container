//go:build linux

package main

import (
	"encoding/json"
	"testing"
)

func TestOCIProcessNoNewPrivileges(t *testing.T) {
	var proc OCIProcess
	if err := json.Unmarshal([]byte(`{"args":["/bin/sh"],"noNewPrivileges":true}`), &proc); err != nil {
		t.Fatal(err)
	}
	if !proc.NoNewPrivileges {
		t.Fatal("NoNewPrivileges = false, want true")
	}
}
