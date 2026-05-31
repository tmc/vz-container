package main

import (
	"sort"
	"strings"
)

func containerIDsFromState(processKeys, cgroupIDs []string) []string {
	seen := make(map[string]bool, len(processKeys)+len(cgroupIDs))
	for _, id := range cgroupIDs {
		if id != "" {
			seen[id] = true
		}
	}
	for _, key := range processKeys {
		id, _, ok := strings.Cut(key, "/")
		if ok && id != "" {
			seen[id] = true
		}
	}

	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
