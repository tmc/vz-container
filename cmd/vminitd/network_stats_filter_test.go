package main

import "testing"

func TestNetworkStatsInterface(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		{name: "eth0", want: true},
		{name: "eth10", want: true},
		{name: "lo"},
		{name: "enp0s1"},
		{name: "docker0"},
		{name: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := networkStatsInterface(tt.name); got != tt.want {
				t.Fatalf("networkStatsInterface(%q) = %v, want %v", tt.name, got, tt.want)
			}
		})
	}
}
