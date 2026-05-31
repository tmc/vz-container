package main

import (
	"os"
	"testing"
)

func TestGetenvResponseUnset(t *testing.T) {
	key := "VZ_CONTAINER_TEST_UNSET"
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}

	resp := getenvResponse(key)
	if resp.Value != nil {
		t.Fatalf("Value = %q, want nil", resp.GetValue())
	}
}

func TestGetenvResponseSet(t *testing.T) {
	key := "VZ_CONTAINER_TEST_SET"
	t.Setenv(key, "value")

	resp := getenvResponse(key)
	if resp.Value == nil {
		t.Fatalf("Value = nil, want set")
	}
	if got := resp.GetValue(); got != "value" {
		t.Fatalf("Value = %q, want value", got)
	}
}
