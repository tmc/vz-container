package main

import (
	"reflect"
	"testing"
)

func TestContainerIDsFromState(t *testing.T) {
	got := containerIDsFromState(
		[]string{
			"ctr-b/init",
			"ctr-a/exec1",
			"ctr-a/exec2",
			"malformed",
			"/missing-container",
		},
		[]string{
			"ctr-c",
			"ctr-b",
			"",
		},
	)
	want := []string{"ctr-a", "ctr-b", "ctr-c"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("containerIDsFromState = %#v, want %#v", got, want)
	}
}
