package main

import "strings"

func networkStatsInterface(name string) bool {
	return strings.HasPrefix(name, "eth")
}
